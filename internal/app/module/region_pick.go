package module

import (
	"net/http"
	"net/url"
	"strconv"
)

// RegionHref is a region picker's link builder in link mode: each
// option links to the request's own path and query with param set to
// the option's region and any page number dropped, so the page keeps
// its other choices when the region changes.
func RegionHref(r *http.Request, param string) func(regionID int64) string {
	return RegionQueryHref(r.URL.Path, r.URL.Query(), param)
}

// RegionQueryHref is RegionHref for a page that holds its path and
// query rather than the request.
func RegionQueryHref(path string, query url.Values, param string) func(regionID int64) string {
	q := make(url.Values, len(query))
	for k, vs := range query {
		if k != "page" {
			q[k] = vs
		}
	}
	return func(regionID int64) string {
		v := make(url.Values, len(q)+1)
		for k, vs := range q {
			v[k] = vs
		}
		v.Set(param, strconv.FormatInt(regionID, 10))
		return path + "?" + v.Encode()
	}
}
