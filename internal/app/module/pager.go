package module

import "strconv"

// PageNav is the view model for the shared "pager" partial
// (templates/pager.html, layout.css .l-pager). Pages is the total
// page count (>= 1); the partial renders only when Pages > 1.
type PageNav struct {
	Page       int
	Pages      int
	Total      int
	FirstHref  string
	PrevHref   string
	NextHref   string
	LastHref   string
	LandTarget string // optional DOM id for swap.js scroll landing
	// Optional fragment URLs (WithFragments): with them each link swaps
	// only the enclosing [data-frag-root] from its fragment (app.js);
	// the plain hrefs stay for JS off.
	FirstFrag, PrevFrag, NextFrag, LastFrag string
}

// WithFragments gives each link of a pager a fragment URL (fragFor(p)
// for page p), so app.js swaps only the enclosing [data-frag-root]
// element. A nil pager stays nil.
func (n *PageNav) WithFragments(fragFor func(int) string) *PageNav {
	if n == nil {
		return nil
	}
	if n.FirstHref != "" {
		n.FirstFrag, n.PrevFrag = fragFor(1), fragFor(n.Page-1)
	}
	if n.NextHref != "" {
		n.NextFrag, n.LastFrag = fragFor(n.Page+1), fragFor(n.Pages)
	}
	return n
}

// BuildPageNav clamps page into [1, pages] and builds the first,
// previous, next, and last page URLs using hrefFor(p). Returns nil
// when there is at most one page.
func BuildPageNav(page, pages, total int, landTarget string, hrefFor func(int) string) *PageNav {
	if pages <= 1 {
		return nil
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	nav := &PageNav{
		Page:       page,
		Pages:      pages,
		Total:      total,
		LandTarget: landTarget,
	}
	if page > 1 {
		nav.FirstHref = hrefFor(1)
		nav.PrevHref = hrefFor(page - 1)
	}
	if page < pages {
		nav.NextHref = hrefFor(page + 1)
		nav.LastHref = hrefFor(pages)
	}
	return nav
}

// PageParam formats a 1-based page number for a query string,
// returning "" for page 1 so the first page stays canonical.
func PageParam(page int) string {
	if page <= 1 {
		return ""
	}
	return strconv.Itoa(page)
}

// PageWindow is the slice bounds of page (1-based, clamped) over total
// rows shown per rows to a page, and the page count (at least 1).
func PageWindow(page, total, per int) (lo, hi, pages int) {
	pages = (total + per - 1) / per
	if pages < 1 {
		pages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	lo = (page - 1) * per
	hi = min(lo+per, total)
	return lo, hi, pages
}
