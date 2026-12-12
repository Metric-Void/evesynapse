package app

// The live feeds: Server-Sent Events streams that push new kills and
// market stat-pack updates to the browser as they arrive, so the
// pages stay current without a reload. The hubs are in-process and
// bounded: a slow or dead browser never blocks ingestion or the
// worker, because every publish is a non-blocking send and a full
// subscriber channel drops the event instead of stalling the
// publisher. The killboard and the market item page keep their
// server-rendered first paint; the streams only add rows and values
// after load.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// maxLiveFeedSubscribers caps concurrent SSE connections per hub.
// Past the cap a new stream is refused with 503, never queued.
const maxLiveFeedSubscribers = 200

// liveFeedChanCap bounds how many unpublished events one subscriber
// may lag behind. A subscriber that falls further behind drops
// events; its page still renders, it just misses a live row.
const liveFeedChanCap = 32

// liveFeedHeartbeat is how often the stream writes a comment line
// so an idle connection stays open through proxies and a dead one
// is noticed by the failed write.
const liveFeedHeartbeat = 30 * time.Second

// liveFeedRetry tells the browser how long to wait before it
// reconnects after a dropped stream.
const liveFeedRetry = 5 * time.Second

// maxLiveFeedPerIP is a generous per-IP cap on concurrent SSE streams
// per hub so one host cannot exhaust all global subscriber slots.
const maxLiveFeedPerIP = 20

// maxMarketBookWorkers bounds concurrent publishMarketBook goroutines.
const maxMarketBookWorkers = 8

// killLiveSub is one kill-stream subscriber: its channel and the
// scope it asked for. An empty kind streams every public kill.
type killLiveSub struct {
	ch   chan []byte
	ip   string
	kind string // "", "system", "region", "ship", "character", "corporation", "alliance"
	id   int64
	big  bool
	solo bool
	// filter is the page's filters beyond its scope (nil for none);
	// minValue a value step above zero, which waits for the price
	// like big does.
	filter   *killStreamFilter
	minValue float64
}

// killLiveHub is the kill feed's fan-out: one publish per new kill,
// fanned out to the subscribers whose scope matches, never blocking.
type killLiveHub struct {
	mu   sync.Mutex
	subs map[*killLiveSub]struct{}
	byIP map[string]int
	// statsDirty holds the entity boards with an open stream whose
	// stored stats a kill fold changed since the last stats event;
	// lastStats is the last global stats frame sent, so an unchanged
	// headline is not sent again.
	statsDirty map[killEntityRef]bool
	lastStats  []byte
}

func (h *killLiveHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *killLiveHub) subscribe(kind string, id int64, big, solo bool, filter *killStreamFilter) (*killLiveSub, bool) {
	return h.subscribeFrom("", kind, id, big, solo, filter)
}

func (h *killLiveHub) subscribeFrom(ip, kind string, id int64, big, solo bool, filter *killStreamFilter) (*killLiveSub, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= maxLiveFeedSubscribers {
		return nil, false
	}
	if ip != "" && h.byIP[ip] >= maxLiveFeedPerIP {
		return nil, false
	}
	if h.subs == nil {
		h.subs = make(map[*killLiveSub]struct{})
	}
	sub := &killLiveSub{ch: make(chan []byte, liveFeedChanCap), ip: ip, kind: kind, id: id, big: big, solo: solo, filter: filter}
	if filter != nil {
		sub.minValue = filter.f.minValue()
	}
	h.subs[sub] = struct{}{}
	if ip != "" {
		if h.byIP == nil {
			h.byIP = make(map[string]int)
		}
		h.byIP[ip]++
	}
	return sub, true
}

func (h *killLiveHub) unsubscribe(sub *killLiveSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[sub]; !ok {
		return
	}
	delete(h.subs, sub)
	if sub.ip != "" {
		if n := h.byIP[sub.ip] - 1; n <= 0 {
			delete(h.byIP, sub.ip)
		} else {
			h.byIP[sub.ip] = n
		}
	}
}

// killMatchesScope reports whether kill k belongs on a stream scoped
// to kind/id with the big and solo narrowings. The value test reads
// the kill's own appraisal when present; an unpriced kill never
// matches a big-only stream.
func killMatchesScope(k db.Kill, kind string, id int64, big, solo bool) bool {
	if solo && !k.Solo {
		return false
	}
	if big && (!k.ValueOurs.Valid || k.ValueOurs.Float64 < killBigValue) {
		return false
	}
	switch kind {
	case "":
		return true
	case "system":
		return k.SystemID == id
	case "region":
		return k.RegionID == id
	case "ship":
		return k.ShipTypeID == id
	case "character":
		return k.VictimCharacterID == id || k.FbCharacterID == id
	case "corporation":
		return k.VictimCorporationID == id || k.FbCorporationID == id
	case "alliance":
		return k.VictimAllianceID == id || k.FbAllianceID == id
	}
	return false
}

// killPriceLiveEvent is the payload of a kill-price event: the value
// that landed on a kill already streamed, so the row's value cell
// fills in without a reload.
type killPriceLiveEvent struct {
	ID    int64  `json:"id"`
	Value string `json:"value"` // short ISK, "" while unpriced
	Big   bool   `json:"big"`
}

// sseFrame renders one complete SSE event: the event line, the data
// line, and the blank line that ends the event.
func sseFrame(event string, payload []byte) []byte {
	frame := make([]byte, 0, len(event)+len(payload)+16)
	frame = append(frame, []byte("event:"+event+"\n")...)
	frame = append(frame, []byte("data:")...)
	frame = append(frame, payload...)
	frame = append(frame, []byte("\n\n")...)
	return frame
}

// publishKill fans one new kill out to the subscribers whose scope
// matches and who do not narrow to big kills. A big-only stream
// learns about a kill at price time, when its value is known
// (publishKillPriced): at insert time the kill is still unpriced,
// so no big determination exists yet. The row is serialized once;
// a subscriber whose channel is full drops the event instead of
// blocking the publisher.
func (h *killLiveHub) publishKill(row killRow, k db.Kill) {
	payload, err := json.Marshal(row)
	if err != nil {
		logging.Errorf("live feed: marshal kill %d: %v", row.ID, err)
		return
	}
	h.mu.Lock()
	subs := make([]*killLiveSub, 0, len(h.subs))
	for sub := range h.subs {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	frame := sseFrame("kill", payload)
	for _, sub := range subs {
		if sub.big || sub.minValue > 0 {
			continue
		}
		if !killMatchesScope(k, sub.kind, sub.id, false, sub.solo) || !sub.filter.matches(k) {
			continue
		}
		select {
		case sub.ch <- frame:
		default:
		}
	}
}

// publishKillPriced runs when a kill's appraisal lands. Subscribers
// that already saw the kill get its value; big-only subscribers get
// the whole kill, but only when the appraisal makes it big. A
// subscriber that never saw the kill (it connected after the kill
// streamed) ignores the price event: its page never rendered that
// row.
func (h *killLiveHub) publishKillPriced(row killRow, k db.Kill, value string, big bool) {
	pricePayload, err := json.Marshal(killPriceLiveEvent{ID: k.KillmailID, Value: value, Big: big})
	if err != nil {
		return
	}
	h.mu.Lock()
	subs := make([]*killLiveSub, 0, len(h.subs))
	for sub := range h.subs {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	priceFrame := sseFrame("kill-price", pricePayload)
	var killFrame []byte
	valued := k.ValueOurs.Valid && k.ValueOurs.Float64 > 0
	if big || valued {
		killPayload, err := json.Marshal(row)
		if err != nil {
			logging.Errorf("live feed: marshal priced kill %d: %v", row.ID, err)
		} else {
			killFrame = sseFrame("kill", killPayload)
		}
	}
	for _, sub := range subs {
		// Sov fight streams take every price: a row they never
		// showed ignores it.
		if sub.kind == "fights" || sub.kind == "fight" {
			select {
			case sub.ch <- priceFrame:
			default:
			}
			continue
		}
		if sub.big || sub.minValue > 0 {
			if killFrame != nil && (!sub.big || big) && k.ValueOurs.Float64 >= sub.minValue &&
				killMatchesScope(k, sub.kind, sub.id, sub.big, sub.solo) && sub.filter.matches(k) {
				select {
				case sub.ch <- killFrame:
				default:
				}
			}
			continue
		}
		if !killMatchesScope(k, sub.kind, sub.id, false, sub.solo) || !sub.filter.matches(k) {
			continue
		}
		select {
		case sub.ch <- priceFrame:
		default:
		}
	}
}

// killFightLiveEvent is the payload of a fight-kill event: a kill
// that landed in one or more sov fights, with the defender's side in
// each.
type killFightLiveEvent struct {
	Kill   killRow           `json:"kill"`
	Fights []sovFightKillRef `json:"fights"`
}

// publishFightKill streams a kill filed into sov fights: the sov
// tracker's streams ("fights") get it with its fights, and a
// killboard scoped to one of those fights ("fight") gets the plain
// kill event its list adds.
func (h *killLiveHub) publishFightKill(row killRow, refs []sovFightKillRef) {
	fightPayload, err := json.Marshal(killFightLiveEvent{Kill: row, Fights: refs})
	if err != nil {
		logging.Errorf("live feed: marshal fight kill %d: %v", row.ID, err)
		return
	}
	killPayload, err := json.Marshal(row)
	if err != nil {
		return
	}
	h.mu.Lock()
	subs := make([]*killLiveSub, 0, len(h.subs))
	for sub := range h.subs {
		if sub.kind == "fights" || sub.kind == "fight" {
			subs = append(subs, sub)
		}
	}
	h.mu.Unlock()
	fightFrame, killFrame := sseFrame("fight-kill", fightPayload), sseFrame("kill", killPayload)
	for _, sub := range subs {
		frame := fightFrame
		if sub.kind == "fight" {
			frame = nil
			for _, r := range refs {
				if r.Campaign == sub.id {
					frame = killFrame
				}
			}
			if frame == nil {
				continue
			}
		}
		select {
		case sub.ch <- frame:
		default:
		}
	}
}

// noteEntityStats marks an entity's board for a stats event when a
// stream is open on it. A kill fold calls it for every entity whose
// stored stats it changed; with no stream open it costs a lock and
// a scan of the open subscribers.
func (h *killLiveHub) noteEntityStats(kind string, id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if sub.kind == kind && sub.id == id {
			if h.statsDirty == nil {
				h.statsDirty = make(map[killEntityRef]bool)
			}
			h.statsDirty[killEntityRef{kind, id}] = true
			return
		}
	}
}

// statsTargets reports whether any open stream shows New Eden's
// headline, and takes the entity boards marked since the last call.
func (h *killLiveHub) statsTargets() (global bool, entities []killEntityRef) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if !killStatsEntity(sub.kind) {
			global = true
			break
		}
	}
	for e := range h.statsDirty {
		entities = append(entities, e)
	}
	h.statsDirty = nil
	if !global {
		h.lastStats = nil
	}
	return global, entities
}

// publishStats sends one stats frame to the streams showing that
// headline: an entity board's own streams, or for the zero ref the
// streams on New Eden (the whole frame) and on a system, region or
// hull (bandOnly: the band, without New Eden's rail). A global
// frame equal to the last one sent is skipped.
func (h *killLiveHub) publishStats(e killEntityRef, frame, bandOnly []byte) {
	h.mu.Lock()
	if e.kind == "" {
		if bytes.Equal(frame, h.lastStats) {
			h.mu.Unlock()
			return
		}
		h.lastStats = frame
	}
	type send struct {
		sub   *killLiveSub
		frame []byte
	}
	var sends []send
	for sub := range h.subs {
		switch {
		case e.kind == "" && sub.kind == "":
			sends = append(sends, send{sub, frame})
		case e.kind == "" && !killStatsEntity(sub.kind):
			if bandOnly != nil {
				sends = append(sends, send{sub, bandOnly})
			}
		case e.kind != "" && sub.kind == e.kind && sub.id == e.id:
			sends = append(sends, send{sub, frame})
		}
	}
	h.mu.Unlock()
	for _, s := range sends {
		select {
		case s.sub.ch <- s.frame:
		default:
		}
	}
}

// killStatsLiveEvent is the payload of a stats event: the board's
// headline band and leaders rail, rendered through the page's own
// defines, so the browser swaps them in whole.
type killStatsLiveEvent struct {
	Stats string `json:"stats"`
	Side  string `json:"side"`
}

// publishKillboardStats runs at the end of the worker's killboard
// pass, after the headline refresh and the pricing folds: open
// streams on New Eden's headline get it fresh (the hour and day
// windows move even without a new kill), and each entity board a
// fold changed gets its own. It reads the stored rows the page
// reads and renders only for headlines a stream is watching.
func (app *Application) publishKillboardStats(ctx context.Context) {
	global, entities := app.killLive.statsTargets()
	if !global && len(entities) == 0 {
		return
	}
	names := app.newKillNames(ctx)
	send := func(e killEntityRef) {
		v := &killboardView{ScopeKind: e.kind, ScopeID: e.id, LeadersHref: killLeadersScopeHref(e.kind, e.id)}
		if e.kind != "" {
			v.ScopeName = names.scopeName(e.kind, e.id)
		}
		v.Stats, v.Top = app.killboardBoardStats(ctx, names, e.kind, e.id, v.ScopeName)
		stats, err := executeFragment("killboard.html", "kb-stats", v)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return
		}
		side, err := executeFragment("killboard.html", "kb-side", v)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return
		}
		payload, err := json.Marshal(killStatsLiveEvent{Stats: stats.String(), Side: side.String()})
		if err != nil {
			return
		}
		// A system, region or hull board shows New Eden's band
		// beside a rail of its own: it takes the band alone.
		var bandOnly []byte
		if e.kind == "" {
			if p, err := json.Marshal(killStatsLiveEvent{Stats: stats.String()}); err == nil {
				bandOnly = sseFrame("stats", p)
			}
		}
		app.killLive.publishStats(e, sseFrame("stats", payload), bandOnly)
	}
	if global {
		send(killEntityRef{})
	}
	for _, e := range entities {
		send(e)
	}
}

// marketLiveKey is one market stream's subscription: one type in one
// region.
type marketLiveKey struct {
	regionID int64
	typeID   int64
}

// marketLiveSub is one market-stream subscriber.
type marketLiveSub struct {
	ch  chan []byte
	ip  string
	key marketLiveKey
}

// marketLiveHub is the stat-pack fan-out, indexed by (region, type)
// so a region refresh only wakes the subscribers watching one of its
// types.
type marketLiveHub struct {
	mu           sync.Mutex
	byKey        map[marketLiveKey]map[*marketLiveSub]struct{}
	byIP         map[string]int
	bookPending  map[marketLiveKey]bool
	bookInFlight map[marketLiveKey]bool
	bookWorkers  int
}

func (h *marketLiveHub) subscribe(regionID, typeID int64) (*marketLiveSub, bool) {
	return h.subscribeFrom("", regionID, typeID)
}

func (h *marketLiveHub) subscribeFrom(ip string, regionID, typeID int64) (*marketLiveSub, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.countLocked() >= maxLiveFeedSubscribers {
		return nil, false
	}
	if ip != "" && h.byIP[ip] >= maxLiveFeedPerIP {
		return nil, false
	}
	if h.byKey == nil {
		h.byKey = make(map[marketLiveKey]map[*marketLiveSub]struct{})
	}
	key := marketLiveKey{regionID: regionID, typeID: typeID}
	sub := &marketLiveSub{ch: make(chan []byte, liveFeedChanCap), ip: ip, key: key}
	if h.byKey[key] == nil {
		h.byKey[key] = make(map[*marketLiveSub]struct{})
	}
	h.byKey[key][sub] = struct{}{}
	if ip != "" {
		if h.byIP == nil {
			h.byIP = make(map[string]int)
		}
		h.byIP[ip]++
	}
	return sub, true
}

func (h *marketLiveHub) countLocked() int {
	n := 0
	for _, subs := range h.byKey {
		n += len(subs)
	}
	return n
}

func (h *marketLiveHub) unsubscribe(sub *marketLiveSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs, ok := h.byKey[sub.key]
	if !ok {
		return
	}
	if _, present := subs[sub]; !present {
		return
	}
	delete(subs, sub)
	if len(subs) == 0 {
		delete(h.byKey, sub.key)
	}
	if sub.ip != "" {
		if n := h.byIP[sub.ip] - 1; n <= 0 {
			delete(h.byIP, sub.ip)
		} else {
			h.byIP[sub.ip] = n
		}
	}
}

// hasSubscriber reports whether any stream is watching this
// (region, type), so a region refresh only formats events someone
// is waiting for.
func (h *marketLiveHub) hasSubscriber(regionID, typeID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.byKey[marketLiveKey{regionID: regionID, typeID: typeID}]) > 0
}

// publish sends one stat-pack update to the subscribers watching
// this (region, type). A full channel drops the event instead of
// blocking the refresh.
func (h *marketLiveHub) publish(regionID, typeID int64, payload []byte) {
	h.mu.Lock()
	subs := make([]*marketLiveSub, 0, len(h.byKey[marketLiveKey{regionID: regionID, typeID: typeID}]))
	for sub := range h.byKey[marketLiveKey{regionID: regionID, typeID: typeID}] {
		subs = append(subs, sub)
	}
	h.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.ch <- payload:
		default:
		}
	}
}

// serveSSE writes a stream of pre-framed events to w until the
// client disconnects or a write fails. Each event is already a
// complete SSE frame (an "event:" line plus its "data:" lines and
// the blank line); the loop only frames the heartbeat comments.
// Compression is off for the stream: a compressor would buffer a
// trickle that must arrive as it is written.
// refuseStreamNavigation turns away a stream address opened as a page
// (typed into the address bar or followed as a link): the browser would
// print the raw events and never finish loading. A page's EventSource
// always asks for text/event-stream and is never a navigation. True when
// the request was answered here.
func refuseStreamNavigation(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Mode") != "navigate" && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "This address is a live data stream for a page on this site, not a page itself.", http.StatusNotAcceptable)
	return true
}

func serveSSE(w http.ResponseWriter, r *http.Request, ch <-chan []byte) {
	if refuseStreamNavigation(w, r) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported here.", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set("No-Gzip-Compression", "true")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "retry: %d\n\n", liveFeedRetry.Milliseconds())
	flusher.Flush()

	// The server's WriteTimeout bounds a whole response, which would
	// cut every stream at that mark. Each write instead gets its own
	// deadline, two heartbeats out, so a live stream stays open and a
	// browser that stops reading is still dropped.
	rc := http.NewResponseController(w)
	extend := func() { _ = rc.SetWriteDeadline(time.Now().Add(2 * liveFeedHeartbeat)) }
	extend()

	ctx := r.Context()
	beat := time.NewTicker(liveFeedHeartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			extend()
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case frame, ok := <-ch:
			if !ok {
				return
			}
			extend()
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// killStreamScope reads the killboard's scope and narrowings from a
// stream request's query, the same way handleKillboard reads them
// from the page's.
func killStreamScope(r *http.Request) (kind string, id int64, big, solo bool, f killFilter) {
	kind, id, big, solo, f = parseKillQuery(r.URL.Query())
	return kind, id, big, solo, f
}

// handleKillStream is GET /intel/kills/stream: the killboard's live
// feed. It is read-only and public like the page, and the global bot
// guard applies to it as to every route. In low-RAM mode the ring
// is off, so there is nothing to stream and the endpoint says so
// with 503 instead of holding an empty connection open.
func (app *Application) handleKillStream(w http.ResponseWriter, r *http.Request) {
	if app.cfg.lowRAMMode {
		http.Error(w, "Live kills are off while the server runs in low-memory mode.", http.StatusServiceUnavailable)
		return
	}
	kind, id, big, solo, f := killStreamScope(r)
	// The sov tracker's stream: every kill filed into a sov fight.
	if r.URL.Query().Get("fights") == "1" {
		kind, id, big, solo, f = "fights", 0, false, false, killFilter{}
	}
	var filter *killStreamFilter
	if f.filtering() {
		filter = &killStreamFilter{f: f, kind: kind, id: id, sde: app.killSDE(r.Context())}
	}
	sub, ok := app.killLive.subscribeFrom(clientAddr(r), kind, id, big, solo, filter)
	if !ok {
		http.Error(w, "Too many live feeds are open right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	defer app.killLive.unsubscribe(sub)
	serveSSE(w, r, sub.ch)
}

// handleMarketStream is GET /market/stream: one type's stat-pack
// updates in one region, for the market item page. The stream only
// carries rows a region refresh just wrote; the page's first paint
// is still the server render. In low-RAM mode the stat-pack
// snapshot is off, so there is nothing to stream.
func (app *Application) handleMarketStream(w http.ResponseWriter, r *http.Request) {
	if app.cfg.lowRAMMode {
		http.Error(w, "Live prices are off while the server runs in low-memory mode.", http.StatusServiceUnavailable)
		return
	}
	qs := r.URL.Query()
	regionID, err := strconv.ParseInt(qs.Get("region"), 10, 64)
	if err != nil || regionID <= 0 {
		http.Error(w, "A region is required.", http.StatusBadRequest)
		return
	}
	typeID, err := strconv.ParseInt(qs.Get("type"), 10, 64)
	if err != nil || typeID <= 0 {
		http.Error(w, "A type is required.", http.StatusBadRequest)
		return
	}
	sub, ok := app.marketLive.subscribeFrom(clientAddr(r), regionID, typeID)
	if !ok {
		http.Error(w, "Too many live feeds are open right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	defer app.marketLive.unsubscribe(sub)
	serveSSE(w, r, sub.ch)
}

// heatLiveSub is one Sector HMAP stream subscriber: its channel and
// the hub region it watches.
type heatLiveSub struct {
	ch       chan []byte
	ip       string
	regionID int64
}

// heatLiveHub fans a hub sweep's "tiles rewritten" signal out to the
// Sector HMAP pages open on that region. The event carries only the
// region and the sweep time: the page fetches its own render again,
// so the tiles have one render path.
type heatLiveHub struct {
	mu   sync.Mutex
	subs map[*heatLiveSub]struct{}
	byIP map[string]int
}

func (h *heatLiveHub) subscribe(regionID int64) (*heatLiveSub, bool) {
	return h.subscribeFrom("", regionID)
}

func (h *heatLiveHub) subscribeFrom(ip string, regionID int64) (*heatLiveSub, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= maxLiveFeedSubscribers {
		return nil, false
	}
	if ip != "" && h.byIP[ip] >= maxLiveFeedPerIP {
		return nil, false
	}
	if h.subs == nil {
		h.subs = make(map[*heatLiveSub]struct{})
	}
	sub := &heatLiveSub{ch: make(chan []byte, liveFeedChanCap), ip: ip, regionID: regionID}
	h.subs[sub] = struct{}{}
	if ip != "" {
		if h.byIP == nil {
			h.byIP = make(map[string]int)
		}
		h.byIP[ip]++
	}
	return sub, true
}

func (h *heatLiveHub) unsubscribe(sub *heatLiveSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[sub]; !ok {
		return
	}
	delete(h.subs, sub)
	if sub.ip != "" {
		if n := h.byIP[sub.ip] - 1; n <= 0 {
			delete(h.byIP, sub.ip)
		} else {
			h.byIP[sub.ip] = n
		}
	}
}

// publish sends one sweep event to the streams on regionID. A full
// channel drops the event instead of blocking the sweep.
func (h *heatLiveHub) publish(regionID int64, at time.Time) {
	h.mu.Lock()
	var subs []*heatLiveSub
	for sub := range h.subs {
		if sub.regionID == regionID {
			subs = append(subs, sub)
		}
	}
	h.mu.Unlock()
	if len(subs) == 0 {
		return
	}
	payload, err := json.Marshal(struct {
		RegionID int64  `json:"region"`
		At       string `json:"at"`
	}{regionID, at.UTC().Format(time.RFC3339)})
	if err != nil {
		return
	}
	frame := []byte("event: sweep\ndata: " + string(payload) + "\n\n")
	for _, sub := range subs {
		select {
		case sub.ch <- frame:
		default:
		}
	}
}

// handleHeatStream is GET /market/stream/heat: a hub region's Sector
// HMAP sweeps, one event each time a sweep rewrites the region's
// tiles, for the heatmap page to fetch its view again.
func (app *Application) handleHeatStream(w http.ResponseWriter, r *http.Request) {
	regionID, err := strconv.ParseInt(r.URL.Query().Get("region"), 10, 64)
	if err != nil || regionID <= 0 {
		http.Error(w, "A region is required.", http.StatusBadRequest)
		return
	}
	sub, ok := app.heatLive.subscribeFrom(clientAddr(r), regionID)
	if !ok {
		http.Error(w, "Too many live feeds are open right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	defer app.heatLive.unsubscribe(sub)
	serveSSE(w, r, sub.ch)
}

// publishMarketStatRow fans one refreshed stat row out to the streams
// watching its (region, type) as one book event (publishMarketBook):
// every live figure on the item page (best orders, depth,
// the estimated value, the order book summary, the region row and the
// book rows) comes from the engine through the page's own templates,
// so there is one live render path. It does nothing when no
// subscriber waits, so a region refresh with no viewers costs nothing.
func (app *Application) publishMarketStatRow(row db.MarketRegionStat) {
	h := &app.marketLive
	key := marketLiveKey{regionID: row.RegionID, typeID: row.TypeID}
	h.mu.Lock()
	if len(h.byKey[key]) == 0 {
		h.mu.Unlock()
		return
	}
	if h.bookPending == nil {
		h.bookPending = make(map[marketLiveKey]bool)
	}
	h.bookPending[key] = true
	spawn := false
	if h.bookWorkers < maxMarketBookWorkers {
		h.bookWorkers++
		spawn = true
	}
	h.mu.Unlock()
	if spawn {
		go app.drainMarketBooks()
	}
}

func (app *Application) drainMarketBooks() {
	h := &app.marketLive
	for {
		h.mu.Lock()
		var next marketLiveKey
		found := false
		for k := range h.bookPending {
			if h.bookInFlight[k] {
				continue
			}
			delete(h.bookPending, k)
			if h.bookInFlight == nil {
				h.bookInFlight = make(map[marketLiveKey]bool)
			}
			h.bookInFlight[k] = true
			next = k
			found = true
			break
		}
		if !found {
			h.bookWorkers--
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()

		app.publishMarketBook(next.regionID, next.typeID)

		h.mu.Lock()
		delete(h.bookInFlight, next)
		h.mu.Unlock()
	}
}

// marketBookEvent is the payload of a book event: the stored top
// of the book the region sweep just wrote, as the item page renders
// it. Rows carry their match key and raw price so the browser can
// slot new orders in, update changed ones and drop filled ones
// within the window the sweep covers; Best* are the new best prices
// and KPIs the top figures' inner markup by data-kpi name.
type marketBookEvent struct {
	TypeID   int64             `json:"type"`
	RegionID int64             `json:"region"`
	BestSell float64           `json:"bestSell"`
	BestBuy  float64           `json:"bestBuy"`
	Sells    []marketBookRow   `json:"sells"`
	Buys     []marketBookRow   `json:"buys"`
	KPIs     map[string]string `json:"kpis"`
	At       string            `json:"at,omitempty"` // RFC 3339 time of the sweep the book came from
}

// marketBookRow is one rendered order book row.
type marketBookRow struct {
	Key   string  `json:"key"`
	Price float64 `json:"price"`
	HTML  string  `json:"html"`
}

// marketBookTimeout bounds one book render for the stream.
const marketBookTimeout = 10 * time.Second

// publishMarketBook renders the item page's top figures and stored
// book for one (region, type) a stream is watching, through the
// page's own template defines, and sends them as one book event.
// It reads stored data only (the anonymous item view: the sweep's
// stored book and stats, never ESI) and runs only when a subscriber
// waits, so the cost is bounded by the open streams.
func (app *Application) publishMarketBook(regionID, typeID int64) {
	if !app.marketLive.hasSubscriber(regionID, typeID) {
		return
	}
	parent := app.workerCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, marketBookTimeout)
	defer cancel()
	item, err := app.loadMarketItem(ctx, typeID, regionID, true, nil)
	if err != nil || item == nil || item.BookPending {
		return
	}
	ev := marketBookEvent{
		TypeID: typeID, RegionID: regionID,
		BestSell: item.BestSellRaw, BestBuy: item.BestBuyRaw,
		KPIs: map[string]string{},
	}
	if !item.BookSweptAt.IsZero() {
		ev.At = item.BookSweptAt.UTC().Format(time.RFC3339)
	}
	render := func(define string, data any) (string, bool) {
		buf, err := executeFragment("market.html", define, data)
		if err != nil {
			logging.Errorf("live feed: %v", err)
			return "", false
		}
		return buf.String(), true
	}
	for _, rows := range []struct {
		src []marketOrderRow
		dst *[]marketBookRow
	}{
		{append(append([]marketOrderRow(nil), item.Sells...), item.MoreSells...), &ev.Sells},
		{append(append([]marketOrderRow(nil), item.Buys...), item.MoreBuys...), &ev.Buys},
	} {
		for _, row := range rows.src {
			html, ok := render("mkt-book-row", row)
			if !ok {
				return
			}
			*rows.dst = append(*rows.dst, marketBookRow{Key: row.Key, Price: row.PriceRaw, HTML: html})
		}
	}
	// The order book summary panel reads the stat pack, which the
	// stored item view does not carry: attach it as the page does.
	app.attachStatPack(ctx, item, nil)
	for name, define := range map[string]string{
		"best-sell": "mkt-kpi-best-sell", "best-buy": "mkt-kpi-best-buy", "value": "mkt-kpi-value",
		"sell-pane": "mkt-pane-sell", "buy-pane": "mkt-pane-buy", "stat-box": "mkt-stat-box",
	} {
		html, ok := render(define, item)
		if !ok {
			return
		}
		ev.KPIs[name] = html
	}
	// The regions table's row for this region, from the same engine
	// figures as the full render.
	app.attachRegionStats(ctx, item)
	for _, row := range item.RegionStats {
		if row.Active {
			if html, ok := render("mkt-region-cells", row); ok {
				ev.KPIs["region"] = html
			}
			break
		}
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		logging.Errorf("live feed: marshal book for type %d: %v", typeID, err)
		return
	}
	app.marketLive.publish(regionID, typeID, sseFrame("book", payload))
}

// broadcastHub is a named feed's fan-out (module.LiveFeed): every
// subscriber gets every event, bounded like the kill and market
// hubs.
type broadcastHub struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func (h *broadcastHub) subscribe() (chan []byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= maxLiveFeedSubscribers {
		return nil, false
	}
	if h.subs == nil {
		h.subs = make(map[chan []byte]struct{})
	}
	ch := make(chan []byte, liveFeedChanCap)
	h.subs[ch] = struct{}{}
	return ch, true
}

func (h *broadcastHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, ch)
}

// Subscribers is how many streams are open on the feed.
func (h *broadcastHub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Publish sends one event to every open stream; a full channel drops
// the event instead of blocking the publisher.
func (h *broadcastHub) Publish(event string, payload []byte) {
	frame := sseFrame(event, payload)
	h.mu.Lock()
	subs := make([]chan []byte, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	h.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- frame:
		default:
		}
	}
}

// Serve holds one stream open until the browser leaves.
func (h *broadcastHub) Serve(w http.ResponseWriter, r *http.Request, onOpen func()) {
	if refuseStreamNavigation(w, r) {
		return
	}
	ch, ok := h.subscribe()
	if !ok {
		http.Error(w, "Too many live feeds are open right now. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	defer h.unsubscribe(ch)
	if onOpen != nil {
		onOpen()
	}
	serveSSE(w, r, ch)
}

// LiveFeed returns the named broadcast feed, creating it on first
// use (module.Deps).
func (app *Application) LiveFeed(name string) module.LiveFeed {
	h, _ := app.liveFeeds.LoadOrStore(name, &broadcastHub{})
	return h.(*broadcastHub)
}

// ExecuteFragment renders one named template of a page into a
// string (module.Deps).
func (app *Application) ExecuteFragment(page, define string, data any) (string, error) {
	buf, err := executeFragment(page, define, data)
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}
