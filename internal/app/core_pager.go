package app

import "evesynapse/internal/app/module"

// pageNav is the shared "pager" partial's view model; it lives in the
// module package so module pages build it too (module.BuildPageNav).
type pageNav = module.PageNav

// buildPageNav is module.BuildPageNav.
func buildPageNav(page, pages, total int, landTarget string, hrefFor func(int) string) *pageNav {
	return module.BuildPageNav(page, pages, total, landTarget, hrefFor)
}

// pageParam is module.PageParam.
func pageParam(page int) string { return module.PageParam(page) }
