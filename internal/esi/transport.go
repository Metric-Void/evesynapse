package esi

import (
	"crypto/tls"
	"net"
	"net/http"
	"time"

	"evesynapse/internal/netguard"
)

// esiDialer is the connection dialer under every production ESI
// request: a short dial timeout so a dead route fails fast, a 30s
// keep-alive so pooled connections stay warm between cycles, and the
// kernel's unacknowledged-data limit (netguard) so a connection whose
// path died is closed in seconds, not left to retransmit for minutes.
func esiDialer() *net.Dialer {
	return netguard.Dialer(5 * time.Second)
}

// newESITransport builds the tuned transport under every production
// ESI client: a real idle pool, HTTP/2 where offered, and short
// handshake and header waits. The overall request deadline is the
// client's, not the transport's, so the shared client and the bulk
// client ride the same transport tuning at different deadlines.
//
// HTTP/2 multiplexes every small call onto one connection, so a dead
// one fails them all until it closes. The health checks (netguard)
// ping a connection that has gone quiet and close it when the ping
// goes unanswered, so the next call dials a fresh one.
func newESITransport() *http.Transport {
	return &http.Transport{
		HTTP2:                 netguard.HTTP2(),
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           esiDialer().DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   128,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// NewHTTPClient builds the HTTP client production ESI requests ride.
// A bare http.Client with no Transport gives esi.evetech.net Go's
// default of two idle connections per host, and the worker's
// parallel fetches queue behind each other. This client is ESI's
// own (not the SSO/JWKS client), tuned the way the
// swarm peer client is: a real idle pool, HTTP/2 where offered, and
// short handshake and header waits under the same 10s overall
// request timeout the worker's pacing assumes. The login/SSO client
// is untouched, and nothing here changes how responses are read
// (the error budget and 420/429 handling live in the caller).
func NewHTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: newESITransport()}
}

// bulkRequestTimeout is the overall deadline for a bulk read
// (FetchRawLong): a whole-region market page is a few hundred KB
// before compression, and a slow route can stretch one well past the
// shared client's 10s fast failure. Small calls keep the 10s
// deadline; only the bulk read gets this one.
const bulkRequestTimeout = 45 * time.Second

// bulkMaxConns caps the bulk client's connections to ESI. It is a
// safety cap, not a budget: ESI limits by its token bucket and error
// limit and paces each connection, so connections only buy speed. The
// real peak stays under 50: the hubs and the global market at up to
// six pages each, one outer region's read, contracts and the
// guide-price read. Market history has its own pool
// (NewHistoryHTTPClient).
const bulkMaxConns = 64

// NewBulkHTTPClient builds the HTTP client bulk ESI reads ride: the
// tuned transport of NewHTTPClient on HTTP/1.1 with a pool of up to
// bulkMaxConns connections, and the long bulk deadline
// (bulkRequestTimeout) in place of the 10s one. ESI paces each
// connection on its own (measured from the app host: 30 whole-book
// pages over one HTTP/2 connection took 17s together, 29 of them
// past 10s; over a pool, 2 to 3s with none past 10s), so parallel
// pages need parallel connections. Bulk reads on their own
// connections also stop starving the shared client's small calls.
func NewBulkHTTPClient() *http.Client {
	transport := newESITransport()
	// HTTP/1.1, one connection per request in flight: ESI paces
	// each connection on its own, and over HTTP/2 every bulk page
	// shares one connection's pace. An empty TLSNextProto keeps
	// the transport off HTTP/2 even where the server offers it.
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	transport.MaxConnsPerHost = bulkMaxConns
	transport.MaxIdleConnsPerHost = bulkMaxConns
	return &http.Client{Timeout: bulkRequestTimeout, Transport: transport}
}

// historyRequestTimeout is the deadline for one market history read:
// about 45 KB of JSON (8 KB gzipped), a second or less when ESI is
// well.
const historyRequestTimeout = 20 * time.Second

// NewHistoryHTTPClient builds the HTTP client market history reads
// ride: the tuned transport on HTTP/1.1 with a pool of up to conns
// connections of its own. ESI paces each connection, so the history
// walk's parallel reads need parallel connections, and on their own
// pool they never slow the region sweeps' pages or the shared
// client's small calls.
func NewHistoryHTTPClient(conns int) *http.Client {
	transport := newESITransport()
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	transport.MaxConnsPerHost = conns
	transport.MaxIdleConnsPerHost = conns
	return &http.Client{Timeout: historyRequestTimeout, Transport: transport}
}
