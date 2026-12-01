package app

import (
	"net/http"
	"net/http/pprof"

	"github.com/go-chi/chi/v5"
)

// The Go profiler, for admins only: mounted inside the /admin group,
// behind requireAdmin, at /admin/debug/pprof/. Reading a profile
// changes nothing; it is how a slow worker phase is looked into on the
// live instance.
//
// pprof.Index only serves a named profile when the path starts with
// /debug/pprof/, so under /admin each profile gets its own route. The
// index's links are relative, so they land on these routes. Importing
// net/http/pprof also registers it on http.DefaultServeMux; nothing
// serves that mux (NewHTTPServer takes the app's router), so those
// registrations are never reachable.
func mountAdminPprof(r chi.Router) {
	r.Get("/debug/pprof/", pprof.Index)
	r.Get("/debug/pprof/cmdline", pprof.Cmdline)
	r.Get("/debug/pprof/profile", pprof.Profile)
	r.Get("/debug/pprof/symbol", pprof.Symbol)
	r.Post("/debug/pprof/symbol", pprof.Symbol)
	r.Get("/debug/pprof/trace", pprof.Trace)
	r.Get("/debug/pprof/{name}", func(w http.ResponseWriter, req *http.Request) {
		pprof.Handler(chi.URLParam(req, "name")).ServeHTTP(w, req)
	})
}
