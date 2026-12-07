package appraise

// The appraisal flow: parse a paste, resolve its names against
// the item database, price the lines through core's appraisal
// seam, and shape the snapshot every surface renders from,
// the fresh result, a saved appraisal, and the shared view are
// the same snapshot, so a shared page can never drift from
// what its owner saw. Stored reads only: pricing is the core's
// batched stored-table pass, and name resolution is two batched
// lookups however long the list.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/fitview"
	"evesynapse/internal/itemsheet"
	"evesynapse/internal/logging"
)

// priceFreshAge mirrors the appraisal core's own fresh
// window for a swept price: past it, the line's as-of is
// shown with its age (the floor rule, a stale own row still
// speaks, and says how old it is).
const priceFreshAge = 3 * time.Hour

// maxPasteBytes caps the posted paste itself, well past what
// the line cap can hold.
const maxPasteBytes = 512 << 10

// suggestionCap bounds the nearest-name lookups for unresolved
// lines: one search per unresolved line would turn a bad paste
// into a query fan-out.
const suggestionCap = 10

// sellUndercutMinHouseRatio guards the "Sell these items" undercut
// list against bait or typo listings: if the hub station's cheapest
// sell order sits below 50% of the item's estimated value at this hub
// (the true value without one), the item is skipped with an
// explanation instead of telling the player to undercut a trap order.
const sellUndercutMinHouseRatio = 0.5

// --- the snapshot ----------------------------------------------------------

// snapLine is one priced (or honestly unpriced) line of a
// snapshot, display-complete: the page renders it verbatim.
type snapLine struct {
	TypeID     int64     `json:"type_id"`
	Name       string    `json:"name"`
	Qty        int64     `json:"qty"`
	UnitPrice  float64   `json:"unit_price"`
	LineValue  float64   `json:"line_value"`
	Tier       string    `json:"tier"`
	AsOf       time.Time `json:"as_of"`
	Priced     bool      `json:"priced"`
	Note       string    `json:"note,omitempty"`
	UnitVolume float64   `json:"unit_volume"`
	LineVolume float64   `json:"line_volume"`
	// The line's pricing identity, kept so a stored snapshot
	// can be re-priced line-faithfully (the hub-comparison
	// strip): a copy re-prices as a copy or not at all, an
	// improved original from its research median, an abyssal
	// line from its item's estimate. Snapshots stored before
	// these fields existed leave them zero.
	ItemID int64 `json:"item_id,omitempty"`
	Copy   bool  `json:"copy,omitempty"`
	Runs   int64 `json:"runs,omitempty"`
	ME     int64 `json:"me,omitempty"`
	TE     int64 `json:"te,omitempty"`
	// SourceRegion is the region whose swept book spoke for
	// the line's price when it was not the pricing
	// basis's region -- the global market's book for a
	// global-market type. It words the line's provenance;
	// zero means the basis region's own book (or a
	// basis-independent tier) spoke.
	SourceRegion int64 `json:"source_region,omitempty"`
	// AskNote words the live contract asks behind an unpriced
	// line when the snapshot was taken, with the warning that
	// they are not a price. Never counted in any total.
	AskNote string `json:"ask_note,omitempty"`
	// Modes holds the line under every pricing basis (appraisalModes),
	// priced when the snapshot was taken, so the page can switch basis
	// without a reprice. Snapshots stored before it leave it empty.
	Modes map[string]snapMode `json:"modes,omitempty"`
	// RollsPending marks a linked mutated item whose rolls were still
	// being read when the snapshot was saved: it shows its base item's
	// price until they land, then its own (fillPendingRolls, on view).
	RollsPending bool `json:"rolls_pending,omitempty"`
}

// snapUnresolved is one pasted line no name candidate could
// resolve, kept verbatim with the reason and, where the item
// database offers one, the nearest real name.
type snapUnresolved struct {
	Text       string `json:"text"`
	Qty        int64  `json:"qty"`
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion,omitempty"`
}

// snapshot is one appraisal, exactly as computed.
type snapshot struct {
	Basis       snapshotBasis    `json:"basis"`
	ExcludeText string           `json:"exclude_text,omitempty"`
	Multiplier  int64            `json:"multiplier,omitempty"`
	Lines       []snapLine       `json:"lines"`
	Unresolved  []snapUnresolved `json:"unresolved,omitempty"`
	Bad         []string         `json:"bad,omitempty"`
	Notes       []string         `json:"notes,omitempty"`
	TotalValue  float64          `json:"total_value"`
	TotalVolume float64          `json:"total_volume"`
	PricedLines int              `json:"priced_lines"`
	TotalLines  int              `json:"total_lines"`
	// ModeTotals is the total under every pricing basis
	// (appraisalModes), beside TotalValue under the chosen one.
	ModeTotals map[string]float64 `json:"mode_totals,omitempty"`
	// HubTotals is the hub strip under every basis: the lines' total
	// at each market hub at 100%, priced with the lines so the page
	// never prices on view. Snapshots stored before it price the
	// strip live at Cost to buy (liveHubTotals).
	HubTotals map[string]map[int64]float64 `json:"hub_totals,omitempty"`
}

// snapMode is one line under one pricing basis.
type snapMode struct {
	Unit   float64 `json:"unit"`
	Value  float64 `json:"value"`
	Tier   string  `json:"tier"`
	Priced bool    `json:"priced"`
}

// appraisalModes are the four pricing bases, in the page's order.
var appraisalModes = []string{module.AppraisalModeSell, module.AppraisalModeBuy, module.AppraisalModeSplit, module.AppraisalModeMark}

// resolvedLine is a paste line after name resolution, before
// aggregation and pricing.
type resolvedLine struct {
	TypeID      int64
	Name        string // the type's canonical name
	Qty         int64
	AbyssalBase bool
	// ItemID is the unique item a showinfo item link named,
	// set only when the abyssal corpus holds a stored
	// estimate for it: the line then prices from that
	// estimate through the core, and Abyssal is the corpus
	// row the line's note words its range and basis from.
	ItemID     int64
	Abyssal    *db.AbyssalItem
	LinkMiss   bool // link named an item whose rolls are not on record
	LinkQueued bool // link was queued (or is already pending) for a dogma fetch
	NoEstimate bool // link named a recorded item with no estimate yet
	Facts      pasteLine
}

// parseMultiplier reads the quantity multiplier, clamped to
// a sane range: at least 1, at most 1000.
func parseMultiplier(raw string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "×")), 10, 64)
	if err != nil || n < 1 {
		return 1
	}
	if n > 1000 {
		return 1000
	}
	return n
}

// computeAppraisal runs the whole flow over one paste under
// a pricing basis, which the snapshot records. A non-empty
// exclude paste subtracts its items and quantities from the
// result (list A minus list B), and a multiplier above one
// appraises that many copies of what remains.
func (app *page) computeAppraisal(ctx context.Context, input string, basis pricingBasis, exclude string, multiplier int64) (*snapshot, error) {
	if multiplier < 1 {
		multiplier = 1
	}
	snap := &snapshot{Basis: basis.snapshot(), ExcludeText: exclude, Multiplier: multiplier}
	var resolved []resolvedLine
	if moon, ok := moonScanLines(input); ok {
		parsed := parsePaste(moon)
		lines, unresolved, err := app.resolveList(ctx, parsed, false)
		if err != nil {
			return nil, err
		}
		resolved = lines
		snap.Unresolved = unresolved
		snap.Bad = parsed.Bad
		snap.Notes = append(snap.Notes, "Moon survey: each ore is appraised at its survey share of 10,000 units, so the total is the value of 10,000 units of this moon's ore at the selected basis.")
	} else if first, ok := firstContentLine(input); ok && fitview.EftHeaderRe.MatchString(first) {
		lines, unresolved, notes, err := app.resolveEFT(ctx, input)
		if err != nil {
			return nil, err
		}
		resolved = lines
		snap.Unresolved = unresolved
		snap.Notes = notes
	} else {
		parsed := parsePaste(input)
		lines, unresolved, err := app.resolveList(ctx, parsed, true)
		if err != nil {
			return nil, err
		}
		resolved = lines
		snap.Unresolved = unresolved
		snap.Bad = parsed.Bad
		if parsed.Truncated {
			snap.Notes = append(snap.Notes, fmt.Sprintf("Only the first %s lines were appraised.", esi.FormatInt(maxPasteLines)))
		}
	}
	if len(resolved) == 0 && len(snap.Unresolved) == 0 && len(snap.Bad) == 0 {
		snap.Notes = append(snap.Notes, "Nothing in that paste could be read as an item list.")
	}

	agg := aggregateLines(resolved)
	if multiplier > 1 {
		for i := range agg {
			agg[i].Qty *= multiplier
		}
		snap.Notes = append(snap.Notes, fmt.Sprintf("Quantities multiplied ×%s.", esi.FormatInt(multiplier)))
	}
	if strings.TrimSpace(exclude) != "" {
		var notes []string
		var err error
		agg, notes, err = app.subtractExclusions(ctx, agg, exclude)
		if err != nil {
			return nil, err
		}
		snap.Notes = append(snap.Notes, notes...)
	}
	priceLines := make([]module.AppraisalLine, 0, len(agg))
	for _, ln := range agg {
		pl := module.AppraisalLine{TypeID: ln.TypeID, Quantity: ln.Qty, ItemID: ln.ItemID, Included: true}
		if ln.Facts.HasFacts {
			// Blueprint facts ride to the core for copies and researched
			// originals alike. Copies without explicit ME/TE pass -1/-1 so
			// GetBlueprintPrices resolves pooled copy medians directly.
			if ln.Facts.Copy {
				pl.BlueprintCopy = true
				pl.Runs = ln.Facts.Runs
				if !ln.Facts.HasME && !ln.Facts.HasTE {
					pl.MaterialEfficiency = -1
					pl.TimeEfficiency = -1
				} else {
					pl.MaterialEfficiency = ln.Facts.ME
					pl.TimeEfficiency = ln.Facts.TE
				}
			} else {
				pl.MaterialEfficiency = ln.Facts.ME
				pl.TimeEfficiency = ln.Facts.TE
			}
		}
		priceLines = append(priceLines, pl)
	}
	var res module.Appraisal
	// Every basis is priced now, the chosen one first, so the page
	// switches between them without a reprice; a basis that fails
	// to price is left out of the switch, never of the result.
	byMode := map[string]module.Appraisal{}
	if len(priceLines) > 0 {
		var err error
		res, err = app.deps.AppraiseLinesWithBasis(ctx, priceLines, basis.toModule())
		if err != nil {
			return nil, err
		}
		chosen := basis.Mode
		if chosen == "" {
			chosen = module.AppraisalModeSell
		}
		byMode[chosen] = res
		for _, m := range appraisalModes {
			if _, done := byMode[m]; done {
				continue
			}
			other := basis
			other.Mode = m
			if alt, err := app.deps.AppraiseLinesWithBasis(ctx, priceLines, other.toModule()); err == nil {
				byMode[m] = alt
			}
		}
		snap.HubTotals = app.hubTotalsByMode(ctx, priceLines)
	}
	// Unit volumes from the SDE physics rows, in one batched
	// read: the line and total volumes ride the snapshot.
	volumes := map[int64]float64{}
	{
		var typeIDs []int64
		seenVol := map[int64]bool{}
		for _, ln := range agg {
			if !seenVol[ln.TypeID] {
				seenVol[ln.TypeID] = true
				typeIDs = append(typeIDs, ln.TypeID)
			}
		}
		if len(typeIDs) > 0 {
			rows, err := app.queries.ListSDETypePhysicsByIDs(ctx, typeIDs)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				volumes[row.TypeID] = row.Volume
			}
		}
	}
	for i, ln := range agg {
		sl := snapLine{TypeID: ln.TypeID, Name: ln.Name, Qty: ln.Qty, Tier: module.AppraisalTierUnpriced, Note: ln.Note}
		sl.ItemID = ln.ItemID
		sl.RollsPending = ln.RollsPending
		if ln.Facts.HasFacts {
			if ln.Facts.Copy {
				sl.Copy = true
				sl.Runs = ln.Facts.Runs
				if !ln.Facts.HasME && !ln.Facts.HasTE {
					sl.ME = -1
					sl.TE = -1
				} else {
					sl.ME = ln.Facts.ME
					sl.TE = ln.Facts.TE
				}
			} else {
				// An improved original keeps its research level so a stored
				// snapshot re-prices it through GetBlueprintPrices.
				sl.ME = ln.Facts.ME
				sl.TE = ln.Facts.TE
			}
		}
		sl.UnitVolume = volumes[ln.TypeID]
		sl.LineVolume = sl.UnitVolume * float64(ln.Qty)
		snap.TotalVolume += sl.LineVolume
		if i < len(res.Lines) {
			al := res.Lines[i]
			sl.UnitPrice, sl.LineValue, sl.Tier, sl.AsOf, sl.Priced = al.UnitPrice, al.LineValue, al.Tier, al.AsOf, al.Priced
			sl.SourceRegion = al.SourceRegionID
			for m, alt := range byMode {
				if i < len(alt.Lines) {
					if sl.Modes == nil {
						sl.Modes = make(map[string]snapMode, len(byMode))
					}
					ml := alt.Lines[i]
					sl.Modes[m] = snapMode{Unit: ml.UnitPrice, Value: ml.LineValue, Tier: ml.Tier, Priced: ml.Priced}
					if ml.Priced {
						if snap.ModeTotals == nil {
							snap.ModeTotals = make(map[string]float64, len(byMode))
						}
						snap.ModeTotals[m] += ml.LineValue
					}
				}
			}
			// Blueprint and contract estimates carry their plain-English
			// provenance note from the pricing engine.
			if sl.Priced && al.EstimateBasis != "" {
				switch sl.Tier {
				case module.AppraisalTierCopyMedian,
					module.AppraisalTierCopyRunsEstimate,
					module.AppraisalTierResearchMedian,
					module.AppraisalTierBlueprintFormula,
					module.AppraisalTierEstimate:
					if sl.Note != "" {
						sl.Note += " · " + al.EstimateBasis
					} else {
						sl.Note = al.EstimateBasis
					}
				}
			}
			if al.DepthNote != "" {
				if sl.Note != "" {
					sl.Note += " · " + al.DepthNote
				} else {
					sl.Note = al.DepthNote
				}
			}
		}
		if !sl.Priced && !sl.Copy {
			if asks, ok := app.deps.AskEvidence(ctx, ln.TypeID); ok {
				sl.AskNote = asks.Note()
			}
		}
		if sl.Priced {
			snap.PricedLines++
			snap.TotalValue += sl.LineValue
		}
		snap.Lines = append(snap.Lines, sl)
	}
	snap.TotalLines = len(snap.Lines) + len(snap.Unresolved) + len(snap.Bad)
	return snap, nil
}

// firstContentLine is the paste's first non-empty line, the
// EFT detection point.
func firstContentLine(input string) (string, bool) {
	for raw := range strings.SplitSeq(input, "\n") {
		if line := strings.TrimSpace(raw); line != "" {
			return line, true
		}
	}
	return "", false
}

// resolveList resolves a parsed line list against the item
// database in one batched lookup.
func (app *page) resolveList(ctx context.Context, parsed pasteResult, queueWants bool) ([]resolvedLine, []snapUnresolved, error) {
	lowers := map[string]bool{}
	for _, pl := range parsed.Lines {
		for _, c := range pl.Candidates {
			lowers[strings.ToLower(c.Name)] = true
		}
	}
	byLower := map[string]db.ListSDETypesByLowerNamesRow{}
	byTypeID := map[int64]db.ListSDETypesByLowerNamesRow{}
	if len(lowers) > 0 {
		names := make([]string, 0, len(lowers))
		for n := range lowers {
			names = append(names, n)
		}
		rows, err := app.queries.ListSDETypesByLowerNames(ctx, names)
		if err != nil {
			return nil, nil, fmt.Errorf("appraisal: resolve names: %w", err)
		}
		for _, row := range rows {
			byLower[strings.ToLower(row.Name)] = row
			byTypeID[row.TypeID] = row
		}
	}
	// The abyssal corpus rows behind any item links, in one
	// batched read: a linked line prices its own item when
	// the corpus holds an estimate for it.
	corpus := map[int64]*db.AbyssalItem{}
	var itemIDs []int64
	for _, pl := range parsed.Lines {
		if pl.LinkItemID > 0 {
			itemIDs = append(itemIDs, pl.LinkItemID)
		}
	}
	if len(itemIDs) > 0 {
		rows, err := app.queries.ListAbyssalItemsByIDs(ctx, itemIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("appraisal: abyssal items: %w", err)
		}
		for i := range rows {
			corpus[rows[i].ItemID] = &rows[i]
		}
	}
	// Any item link that misses the corpus resolves its base
	// from LinkTypeID through abyssal_mappings (one batched
	// read), never from the link text alone.
	missedTypes := map[int64]bool{}
	for _, pl := range parsed.Lines {
		if pl.LinkItemID > 0 && corpus[pl.LinkItemID] == nil && pl.LinkTypeID > 0 {
			missedTypes[pl.LinkTypeID] = true
		}
	}
	byResulting := map[int64][]abyssalBaseOption{}
	byApplicable := map[int64]string{}
	isApplicable := map[int64]bool{}
	if len(missedTypes) > 0 {
		typeIDs := make([]int64, 0, len(missedTypes))
		for tid := range missedTypes {
			typeIDs = append(typeIDs, tid)
		}
		mappings, err := app.queries.ListAbyssalMappingsByTypes(ctx, typeIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("appraisal: abyssal mappings: %w", err)
		}
		for _, m := range mappings {
			if missedTypes[m.ResultingTypeID] {
				byResulting[m.ResultingTypeID] = append(byResulting[m.ResultingTypeID], abyssalBaseOption{
					TypeID: m.ApplicableTypeID, Name: m.ApplicableName,
				})
			}
			if missedTypes[m.ApplicableTypeID] {
				isApplicable[m.ApplicableTypeID] = true
				if m.ApplicableName != "" {
					byApplicable[m.ApplicableTypeID] = m.ApplicableName
				}
			}
		}
	}
	var queued map[int64]bool
	if queueWants && len(byResulting) > 0 {
		seenWant := map[int64]bool{}
		var wantCands []module.AbyssalWant
		for _, pl := range parsed.Lines {
			if pl.LinkItemID <= 0 || corpus[pl.LinkItemID] != nil {
				continue
			}
			if len(byResulting[pl.LinkTypeID]) == 0 || seenWant[pl.LinkItemID] {
				continue
			}
			seenWant[pl.LinkItemID] = true
			wantCands = append(wantCands, module.AbyssalWant{ItemID: pl.LinkItemID, TypeID: pl.LinkTypeID})
		}
		if len(wantCands) > 0 {
			// Read what we can now (one ESI call each, within the
			// requester's allowance), so the saved appraisal prices
			// them; queue the rest, which the result fills in live.
			read := app.deps.ReadAbyssalItems(ctx, wantCands, appraisalSubmitWait)
			var scoredIDs []int64
			for id, scored := range read {
				if scored {
					scoredIDs = append(scoredIDs, id)
				}
			}
			if len(scoredIDs) > 0 {
				rows, err := app.queries.ListAbyssalItemsByIDs(ctx, scoredIDs)
				if err != nil {
					return nil, nil, fmt.Errorf("appraisal: abyssal items read now: %w", err)
				}
				for i := range rows {
					corpus[rows[i].ItemID] = &rows[i]
				}
			}
			var rest []module.AbyssalWant
			for _, w := range wantCands {
				if _, ok := read[w.ItemID]; !ok {
					rest = append(rest, w)
				}
			}
			queued = app.queueAbyssalWants(ctx, rest)
			// Read but still scoring: the line waits like a queued
			// one and fills in live when the score lands.
			for id, scored := range read {
				if !scored {
					queued[id] = true
				}
			}
		}
	}
	findHit := func(pl pasteLine) (*db.ListSDETypesByLowerNamesRow, nameCandidate) {
		for _, c := range pl.Candidates {
			if row, ok := byLower[strings.ToLower(c.Name)]; ok {
				row := row
				return &row, c
			}
		}
		return nil, nameCandidate{}
	}
	canonName := func(typeID int64, fallback string) string {
		if row, ok := byTypeID[typeID]; ok && row.Name != "" {
			return row.Name
		}
		if n := app.deps.TypeName(ctx, typeID); n != "" && !strings.HasPrefix(n, "Type #") {
			return n
		}
		return fallback
	}
	var resolved []resolvedLine
	var unresolved []snapUnresolved
	for _, pl := range parsed.Lines {
		if pl.LinkItemID > 0 {
			rl, u := resolveLinked(
				pl, corpus[pl.LinkItemID],
				byResulting[pl.LinkTypeID], byApplicable[pl.LinkTypeID], isApplicable[pl.LinkTypeID],
				queued[pl.LinkItemID], findHit, canonName,
			)
			if u != nil {
				unresolved = append(unresolved, *u)
			} else {
				resolved = append(resolved, rl)
			}
			continue
		}
		hit, hitCand := findHit(pl)
		if hit == nil {
			u := snapUnresolved{Text: pl.Candidates[0].Name, Qty: pl.Candidates[0].Qty,
				Reason: "That name is not in the item database."}
			if _, isMutated := mutationBase(pl.Candidates[0].Name); isMutated {
				u.Reason = "This mutated item's base item could not be named."
			}
			unresolved = append(unresolved, u)
			continue
		}
		resolved = append(resolved, resolvedLine{
			TypeID: hit.TypeID, Name: hit.Name, Qty: hitCand.Qty,
			AbyssalBase: hitCand.AbyssalBase, Facts: pl,
		})
	}
	// Nearest-name suggestions for the first few unresolved.
	for i := range unresolved {
		if i >= suggestionCap {
			break
		}
		unresolved[i].Suggestion = app.suggestName(ctx, unresolved[i].Text)
	}
	return resolved, unresolved, nil
}

// resolveLinked resolves one showinfo item-link line, and
// the abyssal corpus decides how: an item with a stored
// estimate prices from that estimate, its item id rides to
// the appraisal core, which reads the same stored figure the
// contract pages show; a recorded item with no estimate yet
// prices its known source (base) type exactly; an item the
// corpus has never seen falls back to name resolution
// against its base, flagged so the line says its rolls are
// not on record. Exactly one return is meaningful: a nil
// unresolved means the line resolved.
const (
	abyssalWantSourceAppraisal = "appraisal"
	abyssalWantPendingState    = "pending"
	// appraisalSubmitWait is how long a paste waits to read and score
	// unknown abyssal links before saving; what is not done by then
	// fills in live, where appraisalLiveWait applies.
	appraisalSubmitWait = 3 * time.Second
	appraisalLiveWait   = 15 * time.Second
)

type abyssalBaseOption struct {
	TypeID int64
	Name   string
}

// queueAbyssalWants queues unknown mutated items from an appraisal paste
// for the worker's dogma fetch under source "appraisal", for the signed-in
// account (or a signed-out paste) within the queue's limits. Returns item
// IDs that are now pending (newly queued or already waiting).
func (app *page) queueAbyssalWants(ctx context.Context, cands []module.AbyssalWant) map[int64]bool {
	return app.deps.QueueAbyssalWants(ctx, abyssalWantSourceAppraisal, app.deps.UserID(ctx), cands)
}

func resolveLinked(pl pasteLine, row *db.AbyssalItem,
	resultingBases []abyssalBaseOption, applicableName string, isApplicable bool, linkQueued bool,
	findHit func(pasteLine) (*db.ListSDETypesByLowerNamesRow, nameCandidate),
	canonName func(int64, string) string) (resolvedLine, *snapUnresolved) {
	if row != nil && row.EstValue.Valid {
		ab := *row
		return resolvedLine{
			TypeID: row.TypeID, Name: canonName(row.TypeID, pl.LinkName), Qty: 1,
			ItemID: row.ItemID, Abyssal: &ab, Facts: pl,
		}, nil
	}
	if row != nil {
		return resolvedLine{
			TypeID: row.SourceTypeID, Name: canonName(row.SourceTypeID, pl.LinkName), Qty: 1,
			NoEstimate: true, Facts: pl,
		}, nil
	}
	if len(resultingBases) > 0 {
		base := resultingBases[0]
		if hit, _ := findHit(pl); hit != nil {
			for _, opt := range resultingBases {
				if opt.TypeID == hit.TypeID {
					base = opt
					break
				}
			}
		}
		return resolvedLine{
			TypeID: base.TypeID, Name: canonName(base.TypeID, base.Name), Qty: 1,
			// The item's own id rides along, so the saved line can find
			// its rolls when they land (fillPendingRolls).
			ItemID:      pl.LinkItemID,
			AbyssalBase: true, LinkMiss: true, LinkQueued: linkQueued, Facts: pl,
		}, nil
	}
	if isApplicable {
		return resolvedLine{
			TypeID: pl.LinkTypeID, Name: canonName(pl.LinkTypeID, applicableName), Qty: 1,
			AbyssalBase: true, LinkMiss: true, Facts: pl,
		}, nil
	}
	text := pl.LinkName
	if text == "" {
		text = strings.TrimSpace(pl.Raw)
	}
	return resolvedLine{}, &snapUnresolved{Text: text, Qty: 1,
		Reason: "This item's rolls are not in our records, and its base item could not be named."}
}

// suggestName finds the nearest real type name to a missed
// one: a substring search, preferring a name that starts with
// the text, then the shortest container. "" when nothing is
// close.
func (app *page) suggestName(ctx context.Context, name string) string {
	esc := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(name)
	rows, err := app.queries.SearchSDETypes(ctx, "%"+esc+"%")
	if err == nil && len(rows) == 0 {
		// Nothing contains the text: try it with its misspellings
		// fixed. It stays a suggestion; the line is never priced
		// as the corrected item.
		if fix, ok := app.deps.CorrectSearch(name); ok {
			name = fix
			esc = strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(fix)
			rows, err = app.queries.SearchSDETypes(ctx, "%"+esc+"%")
		}
	}
	if err != nil || len(rows) == 0 {
		return ""
	}
	best := ""
	for _, row := range rows {
		if strings.EqualFold(row.Name, name) {
			continue
		}
		if best == "" || len(row.Name) < len(best) {
			best = row.Name
		}
	}
	return best
}

// resolveEFT prices a pasted fit through the fitting tool's
// own EFT parser: the ship, every fitted item, the loaded
// charges and the cargo and drones the export lists.
func (app *page) resolveEFT(ctx context.Context, input string) ([]resolvedLine, []snapUnresolved, []string, error) {
	doc, notes := app.deps.FitBuilder().ParseEFT(ctx, input)
	var resolved []resolvedLine
	add := func(typeID, qty int64) {
		if typeID > 0 && qty > 0 {
			resolved = append(resolved, resolvedLine{TypeID: typeID, Name: app.deps.TypeName(ctx, typeID), Qty: qty})
		}
	}
	add(doc.ShipTypeID, 1)
	for _, it := range doc.Items {
		if it.TypeID <= 0 || it.Qty <= 0 {
			continue
		}
		rl := resolvedLine{
			TypeID:      it.TypeID,
			Name:        app.deps.TypeName(ctx, it.TypeID),
			Qty:         int64(it.Qty),
			AbyssalBase: it.AbyssalBase,
		}
		if bp := it.Blueprint; bp != nil {
			rl.Facts = pasteLine{
				HasFacts: true,
				Copy:     bp.Copy,
				HasME:    bp.HasME,
				ME:       bp.ME,
				HasTE:    bp.HasTE,
				TE:       bp.TE,
				HasRuns:  bp.HasRuns,
				Runs:     bp.Runs,
			}
		}
		resolved = append(resolved, rl)
	}
	chargeQty := map[int64]int64{}
	for _, p := range doc.LoadedChargePairs() {
		chargeQty[p.Charge]++
	}
	for chargeID, n := range chargeQty {
		add(chargeID, n)
	}
	var unresolved []snapUnresolved
	var kept []string
	for _, note := range notes {
		switch {
		case strings.HasPrefix(note, "Couldn't place: "):
			unresolved = append(unresolved, snapUnresolved{
				Text: strings.TrimPrefix(note, "Couldn't place: "), Qty: 1,
				Reason: "That name is not in the item database.",
			})
		case strings.HasPrefix(note, "Couldn't find a ship called "):
			name := strings.Trim(strings.TrimPrefix(note, "Couldn't find a ship called "), "\".")
			unresolved = append(unresolved, snapUnresolved{
				Text: name, Qty: 1, Reason: "That ship name is not in the item database.",
			})
		case strings.HasSuffix(note, fitview.AbyssalBaseNoteSuffix):
			// The line already says it is priced as its base item.
		default:
			kept = append(kept, note)
		}
	}
	return resolved, unresolved, kept, nil
}

// aggLine is a resolved line after same-type aggregation.
type aggLine struct {
	TypeID int64
	ItemID int64 // a unique item's id; unique lines never merge across items
	Name   string
	Qty    int64
	Note   string
	// Facts are the line's parsed blueprint facts, carried
	// so a copy line reaches the appraisal core AS a copy:
	// without them it would price at its original's figure.
	Facts pasteLine
	// RollsPending: a linked mutated item whose rolls are still being
	// read; the saved line fills in when they land.
	RollsPending bool
}

// aggregateLines merges same-type lines that carry the same
// facts (two stacks of one mineral become one line; two
// different blueprint copies never do), keeping first-seen
// order. A line priced from one unique item's rolls carries
// that item's id in its key, so two different mutated items
// of one type stay two lines.
func aggregateLines(resolved []resolvedLine) []aggLine {
	var out []aggLine
	seen := map[string]int{}
	for _, ln := range resolved {
		note := lineNote(ln)
		key := fmt.Sprintf("%d|%d|%s", ln.TypeID, ln.ItemID, note)
		if i, ok := seen[key]; ok {
			out[i].Qty += ln.Qty
			continue
		}
		seen[key] = len(out)
		out = append(out, aggLine{TypeID: ln.TypeID, ItemID: ln.ItemID, Name: ln.Name, Qty: ln.Qty, Note: note, Facts: ln.Facts, RollsPending: ln.LinkMiss && ln.LinkQueued})
	}
	return out
}

// subtractExclusions removes an exclusion paste's quantities
// from the aggregated lines, by type: what remains is the
// appraisal. Lines reduced to zero go away; exclusion lines
// that cannot be read are reported, never silently applied.
func (app *page) subtractExclusions(ctx context.Context, agg []aggLine, exclude string) ([]aggLine, []string, error) {
	parsed := parsePaste(exclude)
	resolved, unresolved, err := app.resolveList(ctx, parsed, false)
	if err != nil {
		return nil, nil, err
	}
	sub := map[int64]int64{}
	for _, ln := range aggregateLines(resolved) {
		sub[ln.TypeID] += ln.Qty
	}
	var notes []string
	if len(unresolved) > 0 || len(parsed.Bad) > 0 {
		notes = append(notes, fmt.Sprintf("%d exclusion line(s) could not be read and were ignored.", len(unresolved)+len(parsed.Bad)))
	}
	var removed int64
	out := make([]aggLine, 0, len(agg))
	for _, ln := range agg {
		if n, ok := sub[ln.TypeID]; ok && n > 0 {
			if n >= ln.Qty {
				removed += ln.Qty
				delete(sub, ln.TypeID)
				continue
			}
			removed += n
			ln.Qty -= n
			delete(sub, ln.TypeID)
		}
		out = append(out, ln)
	}
	if removed > 0 {
		notes = append(notes, fmt.Sprintf("Excluded %s unit(s) from the second list.", esi.FormatInt(removed)))
	} else if len(notes) == 0 {
		notes = append(notes, "Nothing in the second list matched the first.")
	}
	return out, notes, nil
}

// abyssalEstimateNote words a stored abyssal estimate's
// range and basis for one appraised line, in the same words
// the contract pages use for the same stored figure.
func abyssalEstimateNote(ab *db.AbyssalItem) string {
	basis := ""
	switch ab.EstBasis {
	case "ladder":
		basis = "placed on its module ladder"
	case "corpus":
		if ab.EstScope == "module" {
			basis = fmt.Sprintf("from %d listings of this module", ab.EstComps)
		} else {
			basis = fmt.Sprintf("from %d listings of similar modules", ab.EstComps)
		}
	case "curve":
		basis = "score curve (few listings)"
	case "prior":
		basis = "base module price and rolls only"
	}
	if ab.EstLow.Valid && ab.EstHigh.Valid {
		rng := fmt.Sprintf("likely %s to %s", esi.FormatISK(ab.EstLow.Float64), esi.FormatISK(ab.EstHigh.Float64))
		if basis != "" {
			return rng + " · " + basis
		}
		return rng
	}
	return basis
}

// lineNote words a line's special facts: blueprint facts the
// paste carried (or, for a bare blueprint name, that it prices
// as an original), and the mutated-item labels, a linked
// item priced from its stored estimate carries the estimate's
// range and basis; a mutation priced without its rolls
// prices the base item and says why.
func lineNote(ln resolvedLine) string {
	var parts []string
	f := ln.Facts
	switch {
	case f.HasFacts:
		kind := "BPO"
		if f.Copy {
			kind = "BPC"
		}
		note := kind
		if f.HasME {
			note += fmt.Sprintf(" · ME %d", f.ME)
		}
		if f.HasTE {
			note += fmt.Sprintf(" · TE %d", f.TE)
		}
		if f.HasRuns && f.Runs > 0 {
			note += fmt.Sprintf(" · %d runs", f.Runs)
		}
		parts = append(parts, note)
	case strings.HasSuffix(ln.Name, " Blueprint"):
		parts = append(parts, "Blueprint, priced as an original")
	}
	switch {
	case ln.Abyssal != nil:
		if note := abyssalEstimateNote(ln.Abyssal); note != "" {
			parts = append(parts, note)
		}
	case ln.NoEstimate:
		parts = append(parts, "Base item price: we hold this item's rolls but have no estimate for it yet")
	case ln.LinkMiss && ln.LinkQueued:
		parts = append(parts, "Base item price for now: reading this item's rolls")
	case ln.LinkMiss:
		parts = append(parts, "Base item price: this item's rolls are not in our records")
	case ln.AbyssalBase:
		parts = append(parts, "Base item price: this mutated item was pasted without its link, so its own rolls were not priced")
	default:
		if _, mutated := mutationBase(ln.Name); mutated {
			parts = append(parts, "Base item price: this mutated item was pasted without its link, so its own rolls were not priced")
		}
	}
	return strings.Join(parts, " · ")
}

// --- display ---------------------------------------------------------------

// resultLine is one display row of a rendered snapshot.
type resultLine struct {
	TypeID    int64
	Name      string
	Qty       string
	UnitPrice string
	// UnitFig is UnitPrice with the line's price note (Note) behind one
	// glyph in the price hover (module.PriceNoted): the note never widens
	// the row.
	UnitFig   template.HTML
	LineValue string
	TierLabel string
	AskNote   string // live contract asks behind an unpriced line, with the warning
	Note      string
	AsOf      string
	Priced    bool
	UnitVol   string // unit volume in m³, "" when unknown
	LineVol   string // line volume in m³, "" when unknown
	SharePct  int    // line value as a % of the largest line's, for the row's bar
	// The line under each basis, for the page's basis switch (empty on
	// snapshots stored before every basis was priced). Fixed marks a
	// line whose price is the same under every basis (an estimate, an
	// abyssal, copy or blueprint price); without the per-basis figures
	// it reads from the line's tier.
	Sell, Buy, Split, Mark modeFig
	Fixed                  bool
	// Rolls are a mutated item's rolls in compact form, loaded when
	// the result is shown (rollsLineCap lines at most).
	Rolls itemsheet.RollsView
}

// modeFig is one line's figures under one basis, formatted.
type modeFig struct {
	Unit, Value, Tier string // "" when unpriced under that basis
}

// basisCard is one pricing basis's total on the summary cards.
type basisCard struct {
	Mode   string
	Label  string
	Value  string // "" when the basis priced nothing
	Raw    string // ungrouped, for copy actions
	Text   string // the basis worded for the coverage line
	Active bool   // the basis the result was priced under
}

// resultView is a snapshot shaped for the template.
type resultView struct {
	Lines      []resultLine
	Unresolved []snapUnresolved
	Bad        []string
	Notes      []string
	TotalValue string
	TotalVol   string // total volume in m³, "" when unknown
	ISKPerM3   string // total value per m³, "" without a volume
	Priced     int
	Total      int
	TierMix    string
	BasisText  string // the pricing basis, worded for the page
	// The workbench cards' shaping of the same snapshot
	// figures: no new numbers, only presentation.
	BasisLabel  string // "The Forge • Worth"
	TotalRaw    string // the total ungrouped, for copy actions
	CoverageSub string // the coverage card's sub-line
	Multisell   string // "<TypeName> <Price>" lines at this basis, for copying
	// The sell list: the priced lines one tick under the
	// cheapest sale order at the basis hub's station right now,
	// for pasting into the client's MultiSell window as new
	// orders.
	SellItems        string
	SellItemsStation string   // the hub station's name, for the sell list's label
	SellItemsNone    string   // priced items with no sale order to undercut there, comma-joined
	SellItemsSkipped []string // priced items skipped because the cheapest sell sits far below house price

	// LiveURL is the fragment a stored result polls while RollsPending:
	// some line is still reading its mutated item's rolls.
	LiveURL      string
	RollsPending bool

	HubStrip []hubTotal
	// HubStripLabel heads the strip in the basis it shows
	// ("Cost to buy at each hub:").
	HubStripLabel string
	// Cards are the four basis totals; HasModes is set when every line
	// carries its figures under every basis, so the page can switch.
	Cards      []basisCard
	HasModes   bool
	Basis      pricingBasis
	Hubs       module.RegionPicker // hub choices for the reprice form
	RepriceURL string              // where the reprice form posts, when offered
	Created    string              // "Oct 17, 2026, 6:52 PM" for a stored snapshot
	Shared     bool                // rendered from a share link
	OwnID      int64               // the signed-in owner's appraisal id, when it is theirs
	ShareURL   string
	CanDelete  bool   // the viewer created this appraisal and may delete it
	DeleteURL  string // where the delete form posts, when CanDelete
}

// appraiseView is the page body.
type appraiseView struct {
	Result        *resultView
	Reprocess     *reprocessView
	Saved         []savedRow
	SavedTotal    int64
	SavedNewerURL string
	SavedOlderURL string
	SignedIn      bool
	Input         string
	Basis         pricingBasis
	Hubs          module.RegionPicker
}

// savedRow is one entry of the owner's appraisal list.
type savedRow struct {
	ID       int64
	Created  string
	Total    string
	Priced   int64
	TotalLn  int64
	ShareURL string
	Anon     bool   // an anonymous appraisal, opened by its share link
	Basis    string // "The Forge • Worth", from the stored snapshot
	Failed   bool   // totalled 0.00: a paste that priced nothing
}

// tickDown returns the highest valid market price below best.
// Order prices carry at most four significant figures, so the
// step below a price grows with the price: 0.01 under 6.40,
// 0.1 under 123.40, 100 under 1,000,000 (999,900). A best that
// is not itself on the grid (a legacy order) rounds down to the
// grid first. ok is false when no valid price sits below best.
func tickDown(best float64) (under float64, ok bool) {
	if best <= 0.01 {
		return 0, false
	}
	mag := 1.0
	for best/mag >= 10 {
		mag *= 10
	}
	tick := mag / 1000
	if tick < 0.01 {
		tick = 0.01
	}
	if floored := math.Floor(best/tick+1e-9) * tick; floored < best {
		return math.Round(floored*100) / 100, floored > 0
	}
	// best sits on the grid: step one tick down, with the finer
	// tick of the decade below when best is a power of ten.
	if best == mag {
		tick = mag / 10000
		if tick < 0.01 {
			tick = 0.01
		}
	}
	under = math.Round((best-tick)*100) / 100
	return under, under > 0
}

func (app *page) buildResult(ctx context.Context, snap *snapshot) *resultView {
	v := &resultView{
		Unresolved: snap.Unresolved, Bad: snap.Bad, Notes: snap.Notes,
		TotalValue: esi.FormatISK(snap.TotalValue),
		Priced:     snap.PricedLines, Total: snap.TotalLines,
	}
	if snap.TotalVolume > 0 {
		v.TotalVol = formatVolume(snap.TotalVolume)
		if snap.TotalValue > 0 {
			v.ISKPerM3 = esi.FormatISK(snap.TotalValue / snap.TotalVolume)
		}
	}
	basis := snap.Basis.basis()
	if basis.HubName == "" {
		if name, ok := app.deps.MarketHubName(basis.RegionID); ok {
			basis.HubName = name
		}
	}
	v.Basis = basis
	// A priced line whose book is not the basis hub's (the
	// global market's, for a global-market type) changes what
	// the result may claim: the basis sentence gains the
	// global-market sentence, and the coverage and tier words
	// below never credit the hub for the global book's lines.
	globalPriced := false
	for _, ln := range snap.Lines {
		if ln.Priced && ln.SourceRegion != 0 && ln.SourceRegion != basis.RegionID {
			globalPriced = true
			break
		}
	}
	basisText := func(b pricingBasis) string {
		t := b.basisText()
		if globalPriced {
			t += " PLEX lines are priced from the global PLEX market, the one market PLEX trades on."
		}
		return t
	}
	v.BasisText = basisText(basis)
	v.BasisLabel = basis.label()
	chosen := basis.Mode
	if chosen == "" {
		chosen = module.AppraisalModeSell
	}
	v.HasModes = len(snap.ModeTotals) > 0
	for _, m := range appraisalModes {
		other := basis
		other.Mode = m
		c := basisCard{Mode: m, Label: basisModeLong(m), Text: basisText(other), Active: m == chosen}
		total, ok := snap.ModeTotals[m]
		if m == chosen {
			total, ok = snap.TotalValue, true
		}
		if ok && total > 0 {
			c.Value = esi.FormatISK(total)
			c.Raw = strconv.FormatFloat(total, 'f', 2, 64)
		}
		v.Cards = append(v.Cards, c)
	}
	v.TotalRaw = strconv.FormatFloat(snap.TotalValue, 'f', 2, 64)
	switch {
	case snap.TotalLines > 0 && snap.PricedLines == snap.TotalLines:
		allSwept := true
		for _, ln := range snap.Lines {
			if ln.Priced && !module.IsHubTier(ln.Tier) {
				allSwept = false
			}
		}
		if allSwept && globalPriced {
			v.CoverageSub = "100% from our own sweeps"
		} else if allSwept {
			v.CoverageSub = "100% from our sweep of " + basis.HubName
		} else {
			v.CoverageSub = "100% priced"
		}
	case snap.TotalLines > 0:
		if n := snap.TotalLines - snap.PricedLines; n == 1 {
			v.CoverageSub = "1 unpriced line"
		} else {
			v.CoverageSub = fmt.Sprintf("%d unpriced lines", n)
		}
	}
	v.Hubs = app.hubOptions(ctx, basis.RegionID)
	var ms []string
	for _, ln := range snap.Lines {
		if ln.Priced {
			ms = append(ms, fmt.Sprintf("%s %s", ln.Name, strconv.FormatFloat(ln.UnitPrice, 'f', 2, 64)))
		}
	}
	v.Multisell = strings.Join(ms, "\n")
	// Sell these items: the priced lines one tick under the
	// cheapest sale order at the basis hub's station right now,
	// ready to paste into the client's MultiSell window, which
	// lists them as new orders. The prices are the station's
	// own swept bests, read live rather than from the snapshot:
	// the list is for selling now. An item with no sale order
	// there has no price to undercut and is named, not listed.
	if stationID, ok := app.deps.MarketHubStation(basis.RegionID); ok {
		if name, ok := app.deps.CachedPlaceName(ctx, stationID); ok && name != "" {
			v.SellItemsStation = name
		} else {
			v.SellItemsStation = "the hub station"
		}
		seen := make(map[int64]bool)
		var typeIDs []int64
		for _, ln := range snap.Lines {
			if ln.Priced && !seen[ln.TypeID] {
				seen[ln.TypeID] = true
				typeIDs = append(typeIDs, ln.TypeID)
			}
		}
		if len(typeIDs) > 0 {
			rows, err := app.queries.ListMarketStationBestsByTypes(ctx, db.ListMarketStationBestsByTypesParams{
				LocationID: stationID, Column2: typeIDs,
			})
			if err != nil {
				logging.Errorf("appraisal: station bests: %v", err)
			} else {
				bests := make(map[int64]float64, len(rows))
				for _, r := range rows {
					bests[r.TypeID] = r.BestSell
				}
				// The undercut guard's yardstick is the engine's value
				// (Mark), else the stored true value: never the line's
				// selected basis price, which in Cost to buy is the best
				// sell itself and would disarm the guard.
				type housePrice struct {
					price float64
					label string
				}
				houses := make(map[int64]housePrice, len(typeIDs))
				if prices, err := app.deps.GetItemPrices(ctx, basis.RegionID, typeIDs); err != nil {
					logging.Errorf("appraisal: values for undercut guard: %v", err)
				} else {
					for id, ip := range prices {
						if ip.Mark > 0 {
							houses[id] = housePrice{price: ip.Mark, label: "estimated value"}
						}
					}
				}
				if len(houses) < len(typeIDs) {
					estimates := app.deps.TrueValues(ctx)
					for _, id := range typeIDs {
						if _, ok := houses[id]; !ok {
							if est := estimates[id]; est > 0 {
								houses[id] = housePrice{price: est, label: "estimated value"}
							}
						}
					}
				}
				var sell, none, skipped []string
				for _, ln := range snap.Lines {
					if !ln.Priced {
						continue
					}
					best, ok := bests[ln.TypeID]
					under, underOK := tickDown(best)
					if !ok || !underOK {
						none = append(none, ln.Name)
						continue
					}
					if hp, hasHouse := houses[ln.TypeID]; hasHouse && hp.price > 0 && best < hp.price*sellUndercutMinHouseRatio {
						belowPct := math.Round((1 - best/hp.price) * 100)
						skipped = append(skipped, fmt.Sprintf("%s: skipped because the cheapest sell order (%s ISK) is %.0f%% below the %s ISK %s",
							ln.Name, esi.FormatISK(best), belowPct, esi.FormatISK(hp.price), hp.label))
						continue
					}
					sell = append(sell, fmt.Sprintf("%s %s", ln.Name, strconv.FormatFloat(under, 'f', 2, 64)))
				}
				v.SellItems = strings.Join(sell, "\n")
				v.SellItemsNone = strings.Join(none, ", ")
				v.SellItemsSkipped = skipped
			}
		}
	}
	maxLine := 0.0
	for _, ln := range snap.Lines {
		if ln.LineValue > maxLine {
			maxLine = ln.LineValue
		}
	}
	rolled, moreRolls := app.lineRolls(ctx, snap.Lines)
	if moreRolls {
		v.Notes = append(v.Notes, fmt.Sprintf("Rolls are shown for the first %d mutated items.", rollsLineCap))
	}
	counts := map[string]int{}
	globalCounts := map[string]int{}
	for _, ln := range snap.Lines {
		rl := resultLine{
			TypeID: ln.TypeID, Name: ln.Name, Qty: esi.FormatInt(ln.Qty),
			TierLabel: tierLabelForLine(ln.Tier, basis, ln.SourceRegion), AskNote: ln.AskNote, Note: ln.Note, Priced: ln.Priced,
		}
		if ln.UnitVolume > 0 {
			rl.UnitVol = formatVolume(ln.UnitVolume)
			rl.LineVol = formatVolume(ln.LineVolume)
		}
		if len(ln.Modes) > 0 {
			fig := func(m string) modeFig {
				mm, ok := ln.Modes[m]
				if !ok || !mm.Priced {
					return modeFig{}
				}
				return modeFig{Unit: esi.FormatISK(mm.Unit), Value: esi.FormatISK(mm.Value),
					Tier: tierLabelForLine(mm.Tier, basis, ln.SourceRegion)}
			}
			rl.Sell, rl.Buy, rl.Split, rl.Mark = fig(module.AppraisalModeSell), fig(module.AppraisalModeBuy), fig(module.AppraisalModeSplit), fig(module.AppraisalModeMark)
			same := func(a, b modeFig) bool { return a.Unit == b.Unit && a.Value == b.Value }
			rl.Fixed = ln.Priced && same(rl.Sell, rl.Buy) && same(rl.Buy, rl.Split) && same(rl.Split, rl.Mark)
		} else {
			rl.Fixed = ln.Priced && modeIndependentTier(ln.Tier)
		}
		if ln.Priced {
			counts[ln.Tier]++
			if ln.SourceRegion != 0 && ln.SourceRegion != basis.RegionID {
				globalCounts[ln.Tier]++
			}
			rl.UnitPrice = esi.FormatISK(ln.UnitPrice)
			rl.UnitFig = module.PriceNoted(rl.UnitPrice, "", ln.Note)
			rl.LineValue = esi.FormatISK(ln.LineValue)
			if maxLine > 0 {
				share := max(int(math.Round(100*ln.LineValue/maxLine)), 3)
				rl.SharePct = share
			}
			if !ln.AsOf.IsZero() {
				rl.AsOf = ln.AsOf.Format("Jan 2, 3:04 PM")
				if (module.IsHubTier(ln.Tier) || ln.Tier == module.AppraisalTierBuyDepth || ln.Tier == module.AppraisalTierSellDepth ||
					ln.Tier == module.AppraisalTierEstimate ||
					ln.Tier == module.AppraisalTierCopyMedian || ln.Tier == module.AppraisalTierCopyRunsEstimate ||
					ln.Tier == module.AppraisalTierResearchMedian || ln.Tier == module.AppraisalTierBlueprintFormula) && time.Since(ln.AsOf) > priceFreshAge {
					rl.AsOf += " (" + app.deps.AgeText(ln.AsOf) + ")"
				}
			}
		}
		if ln.ItemID > 0 {
			rl.Rolls = rolled[ln.ItemID].Compact()
		}
		v.Lines = append(v.Lines, rl)
	}
	var parts []string
	for _, tier := range []string{module.AppraisalTierWorth, module.AppraisalTierFillBuy, module.AppraisalTierFillSell, module.AppraisalTierRetiredTypical, module.AppraisalTierRetiredTypicalBuy, module.AppraisalTierRetiredTypicalSplit, module.AppraisalTierRetiredTypicalSplitSell, module.AppraisalTierRetiredTypicalSplitBuy, module.AppraisalTierBuyDepth, module.AppraisalTierSellDepth, module.AppraisalTierEstimate, module.AppraisalTierAbyssal, module.AppraisalTierCopyMedian, module.AppraisalTierCopyRunsEstimate, module.AppraisalTierResearchMedian, module.AppraisalTierBlueprintFormula, module.AppraisalTierOwnSplit, module.AppraisalTierFallback, module.AppraisalTierOwnFallbackSplit} {
		if n := counts[tier] - globalCounts[tier]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d × %s", n, tierLabelWithBasis(tier, basis)))
		}
		if n := globalCounts[tier]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d × %s", n, tierLabelForLine(tier, basis, app.deps.GlobalMarketRegion())))
		}
	}
	v.TierMix = strings.Join(parts, ", ")
	return v
}

// lineRolls loads the rolls of the result's mutated lines: those that
// name an item whose rolls have landed, the first rollsLineCap of them.
// more reports that further such lines were left without a block.
func (app *page) lineRolls(ctx context.Context, lines []snapLine) (rolled map[int64]*itemsheet.Rolled, more bool) {
	var ids []int64
	seen := map[int64]bool{}
	for _, ln := range lines {
		if ln.ItemID <= 0 || ln.RollsPending || seen[ln.ItemID] {
			continue
		}
		if len(ids) == rollsLineCap {
			more = true
			break
		}
		seen[ln.ItemID] = true
		ids = append(ids, ln.ItemID)
	}
	if len(ids) == 0 {
		return nil, false
	}
	rows, err := app.queries.ListAbyssalItemsByIDs(ctx, ids)
	if err != nil {
		logging.Errorf("appraisal: line rolls: %v", err)
		return nil, false
	}
	return itemsheet.LoadRolled(ctx, app.queries, rows, nil), more
}

// --- storage ---------------------------------------------------------------

// errNoItemLines is the refusal to store an appraisal whose
// paste resolved to no item lines at all: prose, a URL, or
// comment-only text is not an appraisal, and nothing is
// written for it.
var errNoItemLines = errors.New("appraisal: paste contained no recognised item lines")

// snapshotHasItemLines reports whether a snapshot carries at
// least one resolved item line.
func snapshotHasItemLines(snap *snapshot) bool {
	return snap != nil && len(snap.Lines) > 0
}

// appraisalKeyHash marks saves of the same appraisal (paste text plus
// pricing basis: region, mode, percent, multiplier and exclusions), so
// dated versions of one appraisal can be grouped later.
func appraisalKeyHash(input string, snap *snapshot) string {
	mult := snap.Multiplier
	if mult < 1 {
		mult = 1
	}
	h := sha256.New()
	fmt.Fprintf(h, "v2\x00%d\x00%s\x00%.4f\x00%d\x00%s\x00%s",
		snap.Basis.RegionID, snap.Basis.Mode, snap.Basis.Percent,
		mult, snap.ExcludeText, input)
	return hex.EncodeToString(h.Sum(nil))
}

func newShareToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// saveAppraisal stores one computed appraisal for its owner
// and returns the row id and its share token. A snapshot with
// no resolved item lines is refused here as well as in the
// handler, so no caller can store an empty appraisal.
func (app *page) saveAppraisal(ctx context.Context, userID int64, anonymous bool, input string, snap *snapshot) (int64, string, error) {
	if !snapshotHasItemLines(snap) {
		return 0, "", errNoItemLines
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return 0, "", err
	}
	// Every save is its own row, a repeat save included: an earlier
	// appraisal and its share link keep the prices they were made at.
	hash := appraisalKeyHash(input, snap)
	token, err := newShareToken()
	if err != nil {
		return 0, "", err
	}
	id, err := app.queries.InsertUserAppraisal(ctx, db.InsertUserAppraisalParams{
		UserID: userID, InputText: input, InputHash: hash, ShareToken: token,
		Snapshot: raw, TotalValue: snap.TotalValue,
		PricedLines: int64(snap.PricedLines), TotalLines: int64(snap.TotalLines),
		IsAnonymous: anonymous,
	})
	return id, token, err
}

// hubTotal is one cell of the hub-comparison strip: the
// appraisal's total at one hub.
type hubTotal struct {
	Hub      string
	RegionID int64
	Total    string
	Delta    string // signed % against The Forge's total, "" for The Forge itself
	Current  bool   // the appraisal's own hub
	BtnClass string // the pill's full class list: "ap-hub", or "ap-hub on" when Current
	// The pill under each basis, for the page's basis switch (empty
	// when the strip was priced live at Cost to buy only).
	Sell, Buy, Split, Mark hubFig
}

// hubFig is one hub pill's total and delta under one basis.
type hubFig struct {
	Total, Delta string
}

// attachHubStrip attaches the hub-comparison strip to a rendered
// result: the snapshot's stored totals under every basis, or for a
// snapshot stored before those, its lines priced live at every hub's
// Cost to buy (liveHubTotals).
func (app *page) attachHubStrip(ctx context.Context, snap *snapshot, v *resultView) {
	if snap == nil || len(snap.Lines) == 0 {
		return
	}
	basis := snap.Basis.basis()
	options := app.deps.MarketRegions()
	totals := snap.HubTotals
	if len(totals) == 0 {
		raws, ok := app.liveHubTotals(ctx, snap, options)
		if !ok {
			return
		}
		totals = map[string]map[int64]float64{module.AppraisalModeSell: raws}
	}
	shown := basis.Mode
	if _, ok := totals[shown]; !ok {
		shown = module.AppraisalModeSell
	}
	v.HubStripLabel = basisModeLong(shown) + " at each hub:"
	// Each pill also carries its delta against The Forge's
	// total, so the comparison reads at a glance; The Forge
	// itself is the baseline and carries none.
	def := app.deps.DefaultMarketRegion()
	fig := func(mode string, regionID int64) hubFig {
		byHub, ok := totals[mode]
		if !ok {
			return hubFig{}
		}
		raw, base := byHub[regionID], byHub[def]
		f := hubFig{Total: esi.FormatISK(raw)}
		if regionID != def && base > 0 && raw > 0 {
			f.Delta = fmt.Sprintf("%+.1f%%", 100*(raw-base)/base)
		}
		return f
	}
	for _, opt := range options {
		cur := fig(shown, opt.ID)
		ht := hubTotal{
			Hub: opt.Name, RegionID: opt.ID, Total: cur.Total, Delta: cur.Delta,
			Current: opt.ID == basis.RegionID, BtnClass: "ap-hub",
		}
		if ht.Current {
			ht.BtnClass = "ap-hub on"
		}
		if len(snap.HubTotals) > 0 {
			ht.Sell, ht.Buy = fig(module.AppraisalModeSell, opt.ID), fig(module.AppraisalModeBuy, opt.ID)
			ht.Split, ht.Mark = fig(module.AppraisalModeSplit, opt.ID), fig(module.AppraisalModeMark, opt.ID)
		}
		v.HubStrip = append(v.HubStrip, ht)
	}
}

// hubTotalsByMode prices an appraisal's lines at every market hub
// under every basis, at 100%, when the appraisal is made: the hub
// strip's figures, stored on the snapshot. A basis that fails at
// any hub is left out (the strip then cannot switch to it).
func (app *page) hubTotalsByMode(ctx context.Context, lines []module.AppraisalLine) map[string]map[int64]float64 {
	options := app.deps.MarketRegions()
	out := make(map[string]map[int64]float64, len(appraisalModes))
	for _, m := range appraisalModes {
		byHub := make(map[int64]float64, len(options))
		for _, opt := range options {
			res, err := app.deps.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{RegionID: opt.ID, Mode: m, Percent: 100})
			if err != nil {
				logging.Errorf("appraisal: hub strip %s %d: %v", m, opt.ID, err)
				byHub = nil
				break
			}
			byHub[opt.ID] = res.OfferedValue
		}
		if byHub != nil {
			out[m] = byHub
		}
	}
	return out
}

// liveHubTotals prices a stored snapshot's lines at every hub's Cost
// to buy, for a snapshot stored before the strip was priced with it.
// Lines re-price with their pricing identity intact: a copy counts
// its copy median (or nothing), an improved original its research
// median, an abyssal line its item estimate, never the original
// type's market price.
func (app *page) liveHubTotals(ctx context.Context, snap *snapshot, options []module.RegionOption) (map[int64]float64, bool) {
	lines := make([]module.AppraisalLine, 0, len(snap.Lines))
	var fixed float64
	for _, ln := range snap.Lines {
		// Snapshots stored before the line facts were kept
		// cannot re-price their copy and abyssal lines (the
		// core needs the copy's runs, the item's id); those
		// tiers are basis-independent, so the snapshot's own
		// value stands at every hub.
		if !ln.Copy && ln.ItemID == 0 &&
			(ln.Tier == module.AppraisalTierCopyMedian || ln.Tier == module.AppraisalTierCopyRunsEstimate ||
				(ln.Tier == module.AppraisalTierBlueprintFormula && ln.ME == 0 && ln.TE == 0) ||
				ln.Tier == module.AppraisalTierAbyssal) {
			fixed += ln.LineValue
			continue
		}
		lines = append(lines, module.AppraisalLine{
			TypeID: ln.TypeID, Quantity: ln.Qty, ItemID: ln.ItemID, Included: true,
			BlueprintCopy: ln.Copy, Runs: ln.Runs,
			MaterialEfficiency: ln.ME, TimeEfficiency: ln.TE,
		})
	}
	raws := make(map[int64]float64, len(options))
	for _, opt := range options {
		res, err := app.deps.AppraiseLinesWithBasis(ctx, lines, module.AppraisalBasis{
			RegionID: opt.ID, Mode: module.AppraisalModeSell, Percent: 100,
		})
		if err != nil {
			logging.Errorf("appraisal: hub strip %d: %v", opt.ID, err)
			return nil, false
		}
		raws[opt.ID] = res.OfferedValue + fixed
	}
	return raws, true
}

// modeIndependentTier reports a tier priced the same under every
// basis: contract estimates, abyssal, copy and blueprint prices.
func modeIndependentTier(tier string) bool {
	switch tier {
	case module.AppraisalTierEstimate, module.AppraisalTierAbyssal,
		module.AppraisalTierCopyMedian, module.AppraisalTierCopyRunsEstimate,
		module.AppraisalTierResearchMedian, module.AppraisalTierBlueprintFormula:
		return true
	}
	return false
}

// storedSnapshot decodes a stored row's snapshot.
func storedSnapshot(row db.UserAppraisal) *snapshot {
	var snap snapshot
	if err := json.Unmarshal(row.Snapshot, &snap); err != nil {
		return nil
	}
	return &snap
}

// storedResult rebuilds a stored row's result view: the
// snapshot renders verbatim, never repriced.
// appraisalLiveURL is the fragment a stored result polls while its
// lines read their rolls (handleAppraiseLive).
func appraisalLiveURL(row db.UserAppraisal) string {
	return "/market/appraise/s/" + row.ShareToken + "/live"
}

// fillPendingRolls prices the lines of a stored snapshot whose mutated
// items were still reading their rolls when it was saved, from what has
// been stored since: a database read, never an ESI call. Lines priced
// when saved never change. It reports whether any line still waits.
func (app *page) fillPendingRolls(ctx context.Context, snap *snapshot) bool {
	var ids []int64
	for _, l := range snap.Lines {
		if l.RollsPending && l.ItemID > 0 {
			ids = append(ids, l.ItemID)
		}
	}
	if len(ids) == 0 {
		return false
	}
	items := map[int64]*db.AbyssalItem{}
	if rows, err := app.queries.ListAbyssalItemsByIDs(ctx, ids); err == nil {
		for i := range rows {
			items[rows[i].ItemID] = &rows[i]
		}
	} else {
		logging.Errorf("appraisal: pending rolls: %v", err)
		return true
	}
	waiting := map[int64]bool{}
	if rows, err := app.queries.ListAbyssalWantsByItems(ctx, ids); err == nil {
		for _, w := range rows {
			if w.State == abyssalWantPendingState {
				waiting[w.ItemID] = true
			}
		}
	}
	still := false
	for i := range snap.Lines {
		l := &snap.Lines[i]
		if !l.RollsPending || l.ItemID <= 0 {
			continue
		}
		ab := items[l.ItemID]
		switch {
		case ab != nil && ab.EstValue.Valid && ab.EstValue.Float64 > 0:
			old, wasPriced := l.LineValue, l.Priced
			l.UnitPrice = ab.EstValue.Float64
			l.LineValue = l.UnitPrice * float64(l.Qty)
			l.Tier = module.AppraisalTierAbyssal
			if ab.ScoredAt.Valid {
				l.AsOf = ab.ScoredAt.Time
			}
			l.Note = abyssalEstimateNote(ab)
			l.Priced = true
			if wasPriced {
				snap.TotalValue += l.LineValue - old
			} else {
				snap.TotalValue += l.LineValue
				snap.PricedLines++
			}
			l.RollsPending = false
		case waiting[l.ItemID] || (ab != nil && !ab.ScoredAt.Valid):
			still = true
		case ab != nil:
			l.RollsPending = false
			l.Note = "Base item price: we hold this item's rolls but have no estimate for it yet"
		default:
			l.RollsPending = false
			l.Note = "Base item price: this item's rolls could not be read"
		}
	}
	return still
}

func (app *page) storedResult(ctx context.Context, row db.UserAppraisal) (*resultView, error) {
	var snap snapshot
	if err := json.Unmarshal(row.Snapshot, &snap); err != nil {
		return nil, err
	}
	pending := app.fillPendingRolls(ctx, &snap)
	v := app.buildResult(ctx, &snap)
	v.Created = row.CreatedAt.Format("Jan 2, 2006, 3:04 PM")
	if pending {
		v.RollsPending = true
		v.LiveURL = appraisalLiveURL(row)
	}
	return v, nil
}

// savedBasisText words a stored row's pricing basis for the
// saved table ("The Forge • Worth"), from the snapshot
// the list query already read, no extra read. Snapshots
// stored before the basis was kept have none to show.
func (app *page) savedBasisText(ctx context.Context, row db.UserAppraisal) string {
	snap := storedSnapshot(row)
	if snap == nil || snap.Basis.RegionID == 0 {
		return ""
	}
	b := snap.Basis.basis()
	if b.HubName == "" {
		if name, ok := app.deps.MarketHubName(b.RegionID); ok {
			b.HubName = name
		}
	}
	text := b.label()
	if b.Percent != 0 && b.Percent != 100 {
		text += " · " + strconv.FormatFloat(b.Percent, 'f', -1, 64) + "%"
	}
	return text
}

const savedPageSize = 20

// rollsLineCap bounds how many mutated lines of one result get their
// rolls block, so a large paste costs a fixed number of queries.
const rollsLineCap = 25

func savedPageURL(activeID int64, param string, cursorID int64) string {
	v := url.Values{}
	if activeID > 0 {
		v.Set("a", strconv.FormatInt(activeID, 10))
	}
	v.Set(param, strconv.FormatInt(cursorID, 10))
	return "/market/appraise/?" + v.Encode()
}

func (app *page) savedListPage(ctx context.Context, userID, beforeID, afterID, activeID int64) ([]savedRow, int64, string, string) {
	total, err := app.queries.CountUserAppraisals(ctx, userID)
	if err != nil {
		logging.Errorf("appraisal: count saved: %v", err)
		return nil, 0, "", ""
	}
	if total == 0 {
		return nil, 0, "", ""
	}
	var (
		rows     []db.UserAppraisal
		hasNewer bool
		hasOlder bool
	)
	loadFirst := func() error {
		beforeID, afterID = 0, 0
		r, err := app.queries.ListUserAppraisals(ctx, db.ListUserAppraisalsParams{
			UserID: userID, Limit: savedPageSize + 1,
		})
		if err != nil {
			return err
		}
		if len(r) > savedPageSize {
			hasOlder = true
			r = r[:savedPageSize]
		}
		rows = r
		return nil
	}
	switch {
	case beforeID > 0:
		r, err := app.queries.ListUserAppraisalsBefore(ctx, db.ListUserAppraisalsBeforeParams{
			UserID: userID, BeforeID: beforeID, RowLimit: savedPageSize + 1,
		})
		if err != nil {
			logging.Errorf("appraisal: list saved before %d: %v", beforeID, err)
			return nil, total, "", ""
		}
		if len(r) == 0 {
			if err := loadFirst(); err != nil {
				logging.Errorf("appraisal: list saved: %v", err)
				return nil, total, "", ""
			}
		} else {
			if len(r) > savedPageSize {
				hasOlder = true
				r = r[:savedPageSize]
			}
			rows = r
			hasNewer, _ = app.queries.HasNewerUserAppraisal(ctx, db.HasNewerUserAppraisalParams{
				UserID: userID, AfterID: rows[0].ID,
			})
		}
	case afterID > 0:
		r, err := app.queries.ListUserAppraisalsAfter(ctx, db.ListUserAppraisalsAfterParams{
			UserID: userID, AfterID: afterID, RowLimit: savedPageSize + 1,
		})
		if err != nil {
			logging.Errorf("appraisal: list saved after %d: %v", afterID, err)
			return nil, total, "", ""
		}
		if len(r) <= savedPageSize {
			if err := loadFirst(); err != nil {
				logging.Errorf("appraisal: list saved: %v", err)
				return nil, total, "", ""
			}
		} else {
			hasNewer = true
			r = r[:savedPageSize]
			for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
				r[i], r[j] = r[j], r[i]
			}
			rows = r
			hasOlder, _ = app.queries.HasOlderUserAppraisal(ctx, db.HasOlderUserAppraisalParams{
				UserID: userID, BeforeID: rows[len(rows)-1].ID,
			})
		}
	default:
		if err := loadFirst(); err != nil {
			logging.Errorf("appraisal: list saved: %v", err)
			return nil, total, "", ""
		}
	}
	out := make([]savedRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, savedRow{
			ID: row.ID, Created: row.CreatedAt.Format("Jan 2, 2006, 3:04 PM"),
			Total: esi.FormatISK(row.TotalValue), Priced: row.PricedLines, TotalLn: row.TotalLines,
			ShareURL: "/market/appraise/s/" + row.ShareToken + "/",
			Basis:    app.savedBasisText(ctx, row), Failed: row.TotalValue == 0,
		})
	}
	var newerURL, olderURL string
	if len(rows) > 0 {
		if hasNewer {
			newerURL = savedPageURL(activeID, "after", rows[0].ID)
		}
		if hasOlder {
			olderURL = savedPageURL(activeID, "before", rows[len(rows)-1].ID)
		}
	}
	return out, total, newerURL, olderURL
}

// anonSavedList shapes the cookie's anonymous appraisals in
// cookie order (newest first), skipping tokens whose rows are
// gone.
func (app *page) anonSavedList(ctx context.Context, tokens []string) []savedRow {
	if len(tokens) == 0 {
		return nil
	}
	rows, err := app.queries.ListUserAppraisalsByShareTokens(ctx, tokens)
	if err != nil {
		logging.Errorf("appraisal: list anonymous saved: %v", err)
		return nil
	}
	byToken := make(map[string]db.UserAppraisal, len(rows))
	for _, row := range rows {
		if row.IsAnonymous {
			byToken[row.ShareToken] = row
		}
	}
	out := make([]savedRow, 0, len(tokens))
	for _, tok := range tokens {
		row, ok := byToken[tok]
		if !ok {
			continue
		}
		out = append(out, savedRow{
			ID: row.ID, Created: row.CreatedAt.Format("Jan 2, 2006, 3:04 PM"),
			Total: esi.FormatISK(row.TotalValue), Priced: row.PricedLines, TotalLn: row.TotalLines,
			ShareURL: "/market/appraise/s/" + row.ShareToken + "/", Anon: true,
			Basis: app.savedBasisText(ctx, row), Failed: row.TotalValue == 0,
		})
	}
	return out
}

// --- handlers --------------------------------------------------------------

// consoleView builds the page body with the paste console
// populated, the basis in its controls and the hub choices
// for its select, so every rendering of the tool (the form
// page, a shared snapshot, an error) offers a working console
// for the next appraisal, not just the form page itself.
func (app *page) consoleView(ctx context.Context, data *PageData, basis pricingBasis) *appraiseView {
	return &appraiseView{
		SignedIn: data.LoggedIn,
		Basis:    basis,
		Hubs:     app.hubOptions(ctx, basis.RegionID),
	}
}

// handleAppraisePage renders the tool: the paste form, the
// owner's saved appraisals, and ?a=<id>'s stored result.
func (app *page) handleAppraisePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	userID := app.deps.UserID(ctx)
	basis := app.basisFromValues(ctx, app.rememberedBasis(ctx, r, userID), r.URL.Query())
	view := app.consoleView(ctx, data, basis)
	if userID > 0 {
		var activeID, beforeID, afterID int64
		if raw := r.URL.Query().Get("a"); raw != "" {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				activeID = id
				if row, err := app.queries.GetUserAppraisal(ctx, db.GetUserAppraisalParams{ID: id, UserID: userID}); err == nil {
					if res, err := app.storedResult(ctx, row); err == nil {
						app.decorateOwnResult(ctx, res, row)
						view.Result = res
					}
				}
			}
			if view.Result == nil {
				data.Error = "That appraisal could not be found."
				activeID = 0
			}
		}
		if raw := r.URL.Query().Get("before"); raw != "" {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				beforeID = id
			}
		} else if raw := r.URL.Query().Get("after"); raw != "" {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				afterID = id
			}
		}
		view.Saved, view.SavedTotal, view.SavedNewerURL, view.SavedOlderURL = app.savedListPage(ctx, userID, beforeID, afterID, activeID)
	} else {
		view.Saved = app.anonSavedList(ctx, app.anonHistory().Tokens(ctx, r))
		view.SavedTotal = int64(len(view.Saved))
	}
	data.Appraise = view
	app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
}

// handleAppraiseSubmit computes one paste. A paste that
// resolves to no item lines is rejected with an error and
// nothing is stored. Otherwise the appraisal is saved, for
// a signed-in user under their account, for an anonymous
// visitor under the anonymous owner with its token remembered
// in the history cookie, and the page redirects to the
// stored snapshot, so a reload shows what was saved.
func (app *page) handleAppraiseSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, maxPasteBytes)
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	input := r.FormValue("items")
	userID := app.deps.UserID(ctx)
	if strings.TrimSpace(input) == "" {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	basis := app.basisFromValues(ctx, app.rememberedBasis(ctx, r, userID), r.Form)
	snap, err := app.computeAppraisal(ctx, input, basis, r.FormValue("exclude"), parseMultiplier(r.FormValue("multiplier")))
	if err != nil {
		logging.Errorf("appraisal: compute: %v", err)
		data := &PageData{ShellData: app.deps.PublicShell(ctx)}
		data.Error = "That appraisal could not be run. Please try again."
		view := app.consoleView(ctx, data, basis)
		view.Input = input
		data.Appraise = view
		app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
		return
	}
	if !snapshotHasItemLines(snap) {
		data := &PageData{ShellData: app.deps.PublicShell(ctx)}
		data.Error = "Nothing in that paste could be read as an item list, so no appraisal was saved. Paste at least one item, one per line."
		view := app.consoleView(ctx, data, basis)
		view.Input = input
		if userID > 0 {
			view.Saved, view.SavedTotal, view.SavedNewerURL, view.SavedOlderURL = app.savedListPage(ctx, userID, 0, 0, 0)
		} else {
			view.Saved = app.anonSavedList(ctx, app.anonHistory().Tokens(ctx, r))
			view.SavedTotal = int64(len(view.Saved))
		}
		data.Appraise = view
		app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
		return
	}
	if userID > 0 {
		id, _, err := app.saveAppraisal(ctx, userID, false, input, snap)
		if err != nil {
			logging.Errorf("appraisal: save: %v", err)
			data := &PageData{ShellData: app.deps.PublicShell(ctx)}
			data.Error = "Your appraisal was priced, but it could not be saved."
			view := app.consoleView(ctx, data, basis)
			view.Input = input
			view.Result = app.buildResult(ctx, snap)
			data.Appraise = view
			app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
			return
		}
		app.rememberBasis(ctx, w, r, userID, basis)
		http.Redirect(w, r, "/market/appraise/?a="+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	ownerID, err := app.anonymousOwnerID(ctx)
	if err != nil {
		logging.Errorf("appraisal: anonymous owner: %v", err)
		data := &PageData{ShellData: app.deps.PublicShell(ctx)}
		data.Error = "Your appraisal was priced, but it could not be saved."
		view := app.consoleView(ctx, data, basis)
		view.Input = input
		view.Result = app.buildResult(ctx, snap)
		data.Appraise = view
		app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
		return
	}
	_, token, err := app.saveAppraisal(ctx, ownerID, true, input, snap)
	if err != nil {
		logging.Errorf("appraisal: anonymous save: %v", err)
		data := &PageData{ShellData: app.deps.PublicShell(ctx)}
		data.Error = "Your appraisal was priced, but it could not be saved."
		view := app.consoleView(ctx, data, basis)
		view.Input = input
		view.Result = app.buildResult(ctx, snap)
		data.Appraise = view
		app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
		return
	}
	app.rememberBasis(ctx, w, r, 0, basis)
	app.anonHistory().Remember(ctx, w, r, token)
	http.Redirect(w, r, "/market/appraise/s/"+token+"/", http.StatusSeeOther)
}

// handleAppraiseShare renders one saved snapshot read-only
// from its share token: stored values verbatim, no recompute.
// Viewing an anonymous appraisal refreshes its last-viewed
// time, which is what its 180-day expiry counts from. Its
// creator (account owner, or the history-cookie holder for an
// anonymous appraisal) also gets the delete control.
// decorateOwnResult shapes a stored result for its owner's view
// (?a=<id>): the hub strip, its links and delete.
func (app *page) decorateOwnResult(ctx context.Context, res *resultView, row db.UserAppraisal) {
	app.attachHubStrip(ctx, storedSnapshot(row), res)
	res.OwnID = row.ID
	res.ShareURL = "/market/appraise/s/" + row.ShareToken + "/"
	res.RepriceURL = "/market/appraise/" + strconv.FormatInt(row.ID, 10) + "/reprice"
	res.CanDelete = true
	res.DeleteURL = "/market/appraise/" + strconv.FormatInt(row.ID, 10) + "/delete"
	if res.LiveURL != "" {
		res.LiveURL += "?view=own"
	}
}

// decorateSharedResult shapes a stored result for the share link's
// view: the hub strip, the token links, and delete for whoever may.
func (app *page) decorateSharedResult(ctx context.Context, r *http.Request, res *resultView, row db.UserAppraisal, userID int64) {
	app.attachHubStrip(ctx, storedSnapshot(row), res)
	res.Shared = true
	res.ShareURL = "/market/appraise/s/" + row.ShareToken + "/"
	res.RepriceURL = "/market/appraise/s/" + row.ShareToken + "/reprice"
	switch {
	case row.IsAnonymous:
		if app.anonHistory().Has(ctx, r, row.ShareToken) {
			res.CanDelete = true
			res.DeleteURL = "/market/appraise/s/" + row.ShareToken + "/delete"
		}
	case userID > 0 && row.UserID == userID:
		res.CanDelete = true
		res.DeleteURL = "/market/appraise/" + strconv.FormatInt(row.ID, 10) + "/delete"
	}
}

// handleAppraiseLive serves GET /market/appraise/s/{token}/live: the
// stored result panel, for a page whose lines are still reading their
// mutated items' rolls. Its live region polls this until no line waits
// (data-poll-state turns "done"), shaped like the page it came from.
func (app *page) handleAppraiseLive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	row, err := app.queries.GetUserAppraisalByShareToken(ctx, chi.URLParam(r, "token"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Lines still waiting on rolls nobody has read yet: read them now,
	// with the longer live wait, rather than leave them to the queue.
	if snap := storedSnapshot(row); snap != nil {
		var ids []int64
		for _, l := range snap.Lines {
			if l.RollsPending && l.ItemID > 0 {
				ids = append(ids, l.ItemID)
			}
		}
		if len(ids) > 0 {
			if rows, err := app.queries.ListAbyssalWantsByItems(ctx, ids); err == nil {
				var wants []module.AbyssalWant
				for _, w := range rows {
					if w.State == abyssalWantPendingState {
						wants = append(wants, module.AbyssalWant{ItemID: w.ItemID, TypeID: w.TypeID})
					}
				}
				if len(wants) > 0 {
					app.deps.ReadAbyssalItems(ctx, wants, appraisalLiveWait)
				}
			}
		}
	}
	res, err := app.storedResult(ctx, row)
	if err != nil {
		logging.Errorf("appraisal: live snapshot: %v", err)
		http.Error(w, "That appraisal could not be read.", http.StatusInternalServerError)
		return
	}
	if res.LiveURL == "" {
		res.LiveURL = appraisalLiveURL(row) // settled: renders data-poll-state="done"
	}
	userID := app.deps.UserID(ctx)
	if r.URL.Query().Get("view") == "own" && userID > 0 && row.UserID == userID && !row.IsAnonymous {
		app.decorateOwnResult(ctx, res, row)
	} else {
		app.decorateSharedResult(ctx, r, res, row, userID)
	}
	app.deps.RenderFragment(w, "market_appraise.html", "ap-result", &appraiseView{Result: res})
}

func (app *page) handleAppraiseShare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)}
	userID := app.deps.UserID(ctx)
	basis := app.basisFromValues(ctx, app.rememberedBasis(ctx, r, userID), r.URL.Query())
	token := chi.URLParam(r, "token")
	row, err := app.queries.GetUserAppraisalByShareToken(ctx, token)
	if err != nil {
		data.Error = "That shared appraisal could not be found."
		data.Appraise = app.consoleView(ctx, data, basis)
		app.deps.Render(ctx, w, http.StatusNotFound, "market_appraise.html", data)
		return
	}
	res, err := app.storedResult(ctx, row)
	if err != nil {
		logging.Errorf("appraisal: share snapshot: %v", err)
		data.Error = "That shared appraisal could not be read."
		data.Appraise = app.consoleView(ctx, data, basis)
		app.deps.Render(ctx, w, http.StatusInternalServerError, "market_appraise.html", data)
		return
	}
	app.decorateSharedResult(ctx, r, res, row, userID)
	if row.IsAnonymous {
		if err := app.queries.TouchUserAppraisalByToken(ctx, token); err != nil {
			logging.Errorf("appraisal: touch %s: %v", token, err)
		}
	}
	view := app.consoleView(ctx, data, app.storedBasis(ctx, row))
	view.Result = res
	data.Appraise = view
	app.deps.Render(ctx, w, http.StatusOK, "market_appraise.html", data)
}

// handleAppraiseDelete deletes one of the signed-in owner's
// appraisals. Its share link 404s from then on.
func (app *page) handleAppraiseDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 || userID <= 0 {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	if _, err := app.queries.DeleteUserAppraisal(ctx, db.DeleteUserAppraisalParams{ID: id, UserID: userID}); err != nil {
		logging.Errorf("appraisal: delete %d: %v", id, err)
	}
	http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
}

// handleAppraiseDeleteAnon deletes an anonymous appraisal for
// the history-cookie holder who created it.
func (app *page) handleAppraiseDeleteAnon(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := chi.URLParam(r, "token")
	if app.anonHistory().Has(ctx, r, token) {
		if _, err := app.queries.DeleteAnonymousAppraisalByToken(ctx, token); err != nil {
			logging.Errorf("appraisal: delete anonymous: %v", err)
		}
		app.anonHistory().Forget(ctx, w, r, token)
	}
	http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
}

// storedBasis reads a stored row's recorded basis, default
// when its snapshot predates basis recording.
func (app *page) storedBasis(ctx context.Context, row db.UserAppraisal) pricingBasis {
	var snap snapshot
	if err := json.Unmarshal(row.Snapshot, &snap); err == nil {
		b := snap.Basis.basis()
		if b.HubName == "" {
			if name, ok := app.deps.MarketHubName(b.RegionID); ok {
				b.HubName = name
			}
		}
		if b.RegionID != 0 {
			return b
		}
	}
	return app.defaultBasis(ctx)
}

// storedExclude reads a stored row's recorded exclusion
// paste, empty when it had none.
func (app *page) storedExclude(row db.UserAppraisal) string {
	var snap snapshot
	if err := json.Unmarshal(row.Snapshot, &snap); err == nil {
		return snap.ExcludeText
	}
	return ""
}

// storedMultiplier reads a stored row's recorded quantity
// multiplier, 1 when it had none.
func (app *page) storedMultiplier(row db.UserAppraisal) int64 {
	var snap snapshot
	if err := json.Unmarshal(row.Snapshot, &snap); err == nil && snap.Multiplier > 1 {
		return snap.Multiplier
	}
	return 1
}

// handleAppraiseReprice re-runs one of the owner's saved
// pastes at current prices, under the basis the form carries
// (the stored basis when it carries none): a new appraisal
// beside the old one, which is never mutated.
func (app *page) handleAppraiseReprice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.deps.UserID(ctx)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 || userID <= 0 {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	row, err := app.queries.GetUserAppraisal(ctx, db.GetUserAppraisalParams{ID: id, UserID: userID})
	if err != nil {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	basis := app.basisFromValues(ctx, app.storedBasis(ctx, row), r.Form)
	snap, err := app.computeAppraisal(ctx, row.InputText, basis, app.storedExclude(row), app.storedMultiplier(row))
	if err != nil {
		logging.Errorf("appraisal: reprice %d: %v", id, err)
		http.Redirect(w, r, "/market/appraise/?a="+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	newID, _, err := app.saveAppraisal(ctx, userID, false, row.InputText, snap)
	if err != nil {
		logging.Errorf("appraisal: reprice save %d: %v", id, err)
		http.Redirect(w, r, "/market/appraise/?a="+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}
	app.rememberBasis(ctx, w, r, userID, basis)
	http.Redirect(w, r, "/market/appraise/?a="+strconv.FormatInt(newID, 10), http.StatusSeeOther)
}

// handleAppraiseRepriceToken re-runs a shared appraisal's
// paste under the form's basis as a new appraisal owned by
// whoever asked (their account, or the anonymous owner with
// the history cookie updated). The original is never mutated.
func (app *page) handleAppraiseRepriceToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := chi.URLParam(r, "token")
	row, err := app.queries.GetUserAppraisalByShareToken(ctx, token)
	if err != nil {
		http.Redirect(w, r, "/market/appraise/", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	basis := app.basisFromValues(ctx, app.storedBasis(ctx, row), r.Form)
	snap, err := app.computeAppraisal(ctx, row.InputText, basis, app.storedExclude(row), app.storedMultiplier(row))
	if err != nil {
		logging.Errorf("appraisal: reprice share: %v", err)
		http.Redirect(w, r, "/market/appraise/s/"+token+"/", http.StatusSeeOther)
		return
	}
	userID := app.deps.UserID(ctx)
	if userID > 0 {
		newID, _, err := app.saveAppraisal(ctx, userID, false, row.InputText, snap)
		if err != nil {
			logging.Errorf("appraisal: reprice share save: %v", err)
			http.Redirect(w, r, "/market/appraise/s/"+token+"/", http.StatusSeeOther)
			return
		}
		app.rememberBasis(ctx, w, r, userID, basis)
		http.Redirect(w, r, "/market/appraise/?a="+strconv.FormatInt(newID, 10), http.StatusSeeOther)
		return
	}
	ownerID, err := app.anonymousOwnerID(ctx)
	if err != nil {
		http.Redirect(w, r, "/market/appraise/s/"+token+"/", http.StatusSeeOther)
		return
	}
	_, newToken, err := app.saveAppraisal(ctx, ownerID, true, row.InputText, snap)
	if err != nil {
		logging.Errorf("appraisal: reprice share save: %v", err)
		http.Redirect(w, r, "/market/appraise/s/"+token+"/", http.StatusSeeOther)
		return
	}
	app.rememberBasis(ctx, w, r, 0, basis)
	app.anonHistory().Remember(ctx, w, r, newToken)
	http.Redirect(w, r, "/market/appraise/s/"+newToken+"/", http.StatusSeeOther)
}
