# EveSynapse front end

How the browser side of EveSynapse works, for anyone changing it.
The short version: the server renders finished HTML, JavaScript
only ever *enhances* it, and there is no build step. If you are
looking for the framework, this document is it, the conventions
below are the framework, and the test suite enforces the load-
bearing ones.

## The model

- **Server-rendered, always.** Go templates produce complete
  pages. With JavaScript disabled the site still works: the nav
  is `<details>`-driven, forms submit, panels are simply
  unfolded. Every script is progressive enhancement, never a
  requirement.
- **No framework, no bundler, no TypeScript, no npm.** This is
  deliberate and settled (my ruling): the deploy artifact is
  one Go binary with the assets embedded, and nothing in the
  deploy path may depend on a Node toolchain or a package
  registry. CI runs Node only to execute the JS tests.
- **Precompute at ingest, never at render** applies to the front
  end too: pages read stored results and ship them as HTML or as
  a JSON payload. Client code formats and interacts; it does not
  go back to the server for data the render already had.

## The files (internal/app/static/)

- `boot.js`, a plain script in `<head>`, not deferred, so a saved
  theme/nav state applies before first paint. Dependency-free and
  tiny on purpose: every byte here delays first paint.
- `swap.js`, the persistent shell. Intercepts navigation,
  fetches the next page, replaces `#main-content`, and fires the
  lifecycle events below. The sidebar, top bar and shell survive
  across pages.
- `app.js`, shell behavior that binds once (quick jump, search
  suggestions, the modal implementation, the content-ready bus
  itself) plus the generic widget kit.
- Per-surface files, loaded only where they belong (base.html
  gates them on section/page): `fit.js` (fitting; its drag and
  drop is `fitdrag.js` and its save, share and EFT buttons are
  `fitsave.js`, which load after it and reach the editor's state and
  helpers only through `window.FitBench`, so a name they need is
  added there, and a jstest checks every name they read is
  published), `fitholo.js`
  (the hull hologram in the fitting ring: WebGL 2 over the server's
  line still, meshes and stills baked offline (format in
  `internal/holo`) and served
  from the binary at `/holo/`; fit.js calls `FitHolo.refresh` after
  a re-simulate), `plan.js`
  (build planner), `pi.js` (PI planner), `push.js` (notification
  settings), `home.js` (the home grid: placement, list fitting,
  Customize, the fleet filter, the Briefing pager), `map.js` (the universe map: a canvas drawn from the
  stored, content-hashed payload at `/map/universe.json`, its
  colors read from `map.css` tokens and the legend's `.sec-N`
  swatches), and the surface files split out of app.js. A page
  script gated to one page loads after the shell's first
  `content-ready`, so it runs once for the document as it stands
  and subscribes with `onReady` for later swaps (`plan.js` and
  `map.js` show the shape).
- `sw.js`, the service worker.
- CSS: `layout.css` (the layout framework: where page regions go
  and how they collapse; see "Layout" below), `style.css` (the
  core; it is at the practical size ceiling,
  so a feature with substantial styles gets its own file, linked
  in base.html after `plan.css`, see `plan.css`,
  `tradeideas.css`), `bg.css` (wallpaper). There is one theme, the
  dark one; the faction colour schemes (`html[data-scheme]`) and the
  colour-blind modes (`html[data-vision]`) re-tone its tokens.
- Every asset URL carries `?v={{.AssetVersion}}`. Cache-busting
  depends on it; never link a static file without it.

## The swap lifecycle (the part that bites)

Navigation does not reload the page. swap.js fires, in order:

1. `evesynapse:content-will-swap` on document, teardown time.
2. `#main-content` is replaced.
3. `evesynapse:content-ready` on document, with `detail.root` set
   to the new fragment.

Rules that follow from this:

- **Widgets subscribe, they don't run at parse time.** Use
  `EveSynapseContent.onReady(fn)`; `fn(root)` runs once for the
  first paint and again for every swap, with the fresh fragment
  as `root`. Initialize only what's inside `root`.
- **Initializers must be idempotent and root-scoped.** Running
  twice over the same markup must be harmless; query inside
  `root`, never the whole document, for widget elements.
- **Element bindings are safe; global ones are on you.** Listeners
  on elements inside the fragment die with it. Anything bound to
  `document`/`window`, and every timer, must be guarded against
  double-binding or torn down on `content-will-swap` (the
  countdown ticker and the page-sync loop are the worked
  examples in app.js).
- **Shell code binds once and never re-runs**, if it needs to
  react to new content (the modal closer, the character-selector
  pruner), it listens for the lifecycle events itself.
- A dialog open inside content being swapped out closes with it.
- **The swapper never strands a page without its assets.** A
  swap adopts the incoming page's stylesheet and any page
  scripts the shell hasn't loaded (in document order, against
  the swapped-in content, before content-ready), and prunes the
  stylesheet again when a later page doesn't carry it. Only an
  asset that fails to load falls back to a full navigation,
  plus the pages whose JS holds state (the fitting simulator
  and saved fits always load whole regardless). That's what
  makes per-surface files safe: gate the file in base.html and
  the swap brings it along.

## The common pieces

Everything below already exists. Use these; don't build a
second one. Markup contracts are the whole API, if you change
one side, the other side and its tests change in the same
commit.

### Modal

One implementation behind every pop-up (add-module, fit picker,
planner dialogs, quick jump). Markup: a `.modal-backdrop`
wrapping a `.modal`, rendered hidden. Drive it through
`EveSynapseModal`:

- `open(el, {onClose, focus})`, shows the backdrop in the
  browser's top layer (manual popover, so the blur covers top
  bar and sidebar), captures focus and moves it in.
  `focus: false` opts out.
- `close(el)`, `isOpen(el)`, close returns focus to whatever
  had it; `onClose` runs on every close, however it came.
- Backdrop click, any `[data-close-modal]` inside, or Escape
  closes the topmost. Dialogs inside swapped-out content close
  with the swap.

A window with no backdrop (the fitting modelers, manual popovers)
closes on a click outside it and stops that click, so a missed
close never also presses what lies behind. On touch screens
`.modal-close` is a 2.75rem tap target (phone.css, touch band).

### Share dialog

One dialog for passing a card image on: `templates/sharecard.html`
(`{{template "sharecard" .}}` with a `module.ShareCard`). It shows
the card's preview, loaded only when the dialog first opens, with
the link's full address in a read-only box with its Copy URL button,
then Copy image, Download and the device's own share sheet (the
copy image and share buttons show only where the browser supports
them). Any element with `data-share-card="{id}"` opens
it through `EveSynapseModal`; an opener may carry
`data-share-image`, `data-share-link`, `data-share-download` and
`data-share-name` to point the dialog at another card (the
fitting tool does, once a fit has a page). The address box is
filled from the link when the dialog opens or is pointed at another
card, and hidden while it has none.
Card routes answer
`?download=1` with an attachment disposition.

### Tabs

A strategy/tabbed block is a `[data-tabs]` container whose
tablist renders `hidden` and whose panels, `role="tabpanel"`,
each with an `id`, each tab a `role="tab"` button with
`aria-controls` naming its panel and `id="<panel>-tab"`, all
render stacked under their own headings. That's the no-JS page.
JS unhides the list, shows one panel at a time, and adds
`.tabs-on` to the container so CSS can drop the per-panel
headings. Arrow keys move along the list; a URL hash naming a
panel, or anything inside one, opens it. The trade-ideas page and
home module are the worked example.

**Link tabs** split one page into tabs that can be shared. Build a
`*pageTabs` with `buildPageTabs` (core_pagetabs.go): the tabs in
order, each present only when it has something to show, the first
being the page's default. Render the bar with
`{{template "ui-tabbar" $tabs}}` (sectiontabs.html) and each panel
as `{{with $tabs.Panel "key"}}<div {{template "ui-tabpanel" .}}>…</div>{{end}}`.
Each tab is a link to `?tab=<key>` (the first has no parameter), the
server renders every panel and hides all but the chosen one, so the
page works with JS off and a shared link opens on its tab. app.js
switches panels in place with no reload and writes the tab's address
into the location bar. A page with one tab renders no bar and plain
panels. Links that page a section inside a tab, or change its chart
range, should name the tab or let the server infer it (the item
page's `layoutTabs` does both). The bar is `.l-tabbar` (style.css):
display-face capitals over a hairline, the shown tab underlined in
the accent, scrolling sideways when it overflows. The fitting tool's
Fit / Browse tabs wear the same class. The item page
(`itemTypeDetail.layoutTabs`, items_tabs.go) is the worked example:
its Overview leads with what that kind of item is looked up for.

### Expanders (More / Less)

One mechanism for every summary/detail pair: the detail block
carries `data-wmore`, its control carries `data-expand` naming
the block's id. Table rows that own a detail row render their
control server-side and use the same switch. Without JS every
detail block renders open. Home widgets do not use it: a card is
exactly its cells, so it has Expand instead (below).

### Collapsible sections

A section marked `data-fold="closed"` starts folded; fold
buttons are added per node by app.js, so fresh swapped content
folds the same way. Fold at the smallest sensible unit on the
page, not around whole pages.

### Section tabs (the sub-nav)

A page's section tabs are `{{template "sectiontabs" .}}` in its
`pagetabs` block. base.html renders that block inside the sub-nav
bar (`.subnav`), first in main, so it docks under the top bar and
rides with it. The bar carries the section's category navigation
on one row: the groups as inverted folder tabs hanging from the top
bar's edge, then the active group's pages. It renders the current
section's links from `sectionNav` (nav.go), the same list the
sidebar menus render from, and appears only on the section's own
pages. Never hand-write a tab strip in a page body. When tabs stop
fitting their row, app.js folds the ones that don't fit into the
strip's More disclosure: the fit is measured, the active tab never
folds, and widening restores.

In the phone band (max-width: 45rem) the shell navigates from a
fixed bottom bar instead: Home, the `bottomBarSlots` sections
(nav.go) and a Sections button opening a sheet with every section,
its groups, the character switcher and the account actions, all
derived from the same `sectionNav`. The sub-nav keeps one row
there: the group tabs step aside and the page tabs swipe sideways.
The bar and sheet live in the shell (base.html); app.js re-marks
their active section after each swap.

### Search boxes

Every search box is the same autocomplete widget over one
suggestion endpoint. Markup: a form whose input carries
`role="combobox"`, `aria-controls` naming a
`<ul class="suggest" role="listbox" hidden>` beside it. The
surface's JS calls `attachSuggest(input, list, endpoint,
onPick)`: the box names its feed (items, pilots, types, ..., a
pool of the one endpoint) and what a pick does (navigate, fill
a hidden id, add a row). Binding is idempotent and returns a
small handle (`{ close, fetch }`). Results arrive with no row
preselected, so `Enter` submits the typed query unless the user
moves into the list with `ArrowDown`/`ArrowUp` or picks a row
with the pointer; closing cancels any pending timer or in-flight
fetch. Without JS, or without a feed, the plain form submits
exactly as before.

### Quick jump

Ctrl+K opens the palette, a modal over two sources: pages,
from `quickJumpPages` in app.js (which must mirror `sectionNav`
exactly; `TestQuickJumpPagesMatchNav` enforces it), and
entities (Pages / Characters / Items / Corporations /
Alliances / Pilots) from the search endpoint, each kind with
its own target URL. Adding a page to the palette is the nav
recipe under "Adding things".

### Buttons and forms

- `.btn` is the button; `.btn-quiet` is the low-key variant,
  `.btn-danger` the destructive one. Disabled is the native
  attribute / `aria-disabled`.
- A button that navigates carries `data-href="/path"` (same-
  site paths only), CSP allows no inline handlers, so there is
  no `onclick`, ever.
- A form that needs a confirm carries `data-confirm="…"`; the
  ask happens before submit, and the form still works without
  JS as a plain submit.
- A filter control that should apply immediately carries
  `data-autosubmit`; its form keeps its submit button for
  no-JS readers.

### Pending names (live regions)

Pages render cache-only, so a name the app hasn't resolved yet
renders as a live region that fills itself in: the view sets a
`Pending` flag, and the template renders

```html
<span data-live-region data-poll-url="/labels/corporation-fragment?id={{.ID}}"
      data-poll-state="pending"><span class="loading-pulse"></span> Loading name…</span>
```

instead of the name. The fragment endpoints exist per kind
(character / corporation / alliance / place); a settled miss
stops polling and leaves the plain `#<id>` text. A whole page
still loading uses the same mechanism on a wrapper with the
page's own fragment URL. Once resolved, names render through
the link helpers (`charLink`, `corpLink`, …), a resolved name
is a link to its page, never bare text.

### Countdowns

Any element with `data-finish="<RFC3339>"` counts down to that
moment. The server renders the static remainder as the text,
that's the no-JS fallback and the pre-JS paint, and one shared
ticker updates all of them, stopping on will-swap and starting
on content-ready. Each tick reads every countdown in the document,
so a fragment swapped in alone joins the same ticker.

### Tables with a filter box

An `<input data-table-filter="<table id>" data-row-class="<row
class>" data-header-class="<header class>">` filters its table
client-side: rows carry a `data-search` attribute, rows whose
text misses hide, and category headers with no visible rows
hide with them (`data-header-class` is optional). The industry
pages are the worked example. This is a convenience over an
already-rendered table, never a substitute for the bounded-
read rule on big data.

### Sortable tables

Every table under `#main-content` with a `<thead>` sorts client-side on
header click via `app.js` (clicking again reverses between `ascending`
and `descending`, setting `aria-sort` on the active `<th>` so
`style.css` renders `▲`/`▼`). Cells may carry `data-sort="<raw>"` to
sort on an unformatted number; `data-sort-barrier` marks group-header
rows that never move and bound sorting to each segment; `data-nosort`
opts a table out (used when sorting must happen server-side across
paginated rows, as on Assets and Contract Search, where the server sets
`aria-sort` on the active `<th>` and toggles `asc`/`desc` links).

### Clickable table rows

A `<tr>` carrying `data-row-sel` and `data-sel="<href>"` (or
`.amx-trow[data-sel]`) routes clicks anywhere on the row through its
matching `<a href>` link (`initMatrixRows` in `app.js`, styled by
`layout.css`), ignoring clicks on interactive controls (`a`, `button`,
`input`, `select`, `details`, `summary`) and active text selections.
Spread Scanner, Industry Jobs, Assets, and the LP Store use it.

### Pagination (`pager`)

Reusable pagination controls live in `templates/pager.html`
(`{{template "pager" .}}` with a `*module.PageNav` from
`module/pager.go`, styled by `.l-pager` in `layout.css`; inside
package app it is `pageNav`/`buildPageNav`, and module pages call
`module.BuildPageNav`, with `module.PageWindow` for the slice bounds): first (`«`), previous (`‹`),
`Page X of Y`, next (`›`), and last (`»`). Links carrying
`data-land-target="<id>"` tell `swap.js` to swap the new page in place
without a full reload and scroll straight to `#<id>` cleanly below any
sticky pane bar (Assets is the worked example).

To swap only one part of the page instead (a feed under its own
filters), give the part an `id` and `data-frag-root`, serve the part
from a fragment endpoint, and call `WithFragments(fragFor)` on the
`*pageNav`: each link then carries `data-frag-url`, and `app.js`
fetches it and replaces the `[data-frag-root]` element with the same
`id` from the response, keeping the address bar on the plain link,
which still loads the whole page with JS off. The Trends change feed
(`trends-changes`, `/market/trends/changes-fragment`) is the worked
example.

A form inside a `[data-frag-root]` that carries `data-frag-submit`
saves the same way: `app.js` posts it through fetch on submit, or half
a second after a field changes, and swaps the root with the same `id`
from the page the post redirects to. Without JS the form posts and the
page reloads. The basket page's quantity editor (`#bk-page`,
`/market/baskets/{id}/qty`) is the worked example.

### Dynamic chart range switching

Price-history range pills inside `.history-body .viz-ranges` carry
`data-no-swap`, `data-history-fragment="<fragment url>"`, and
`data-range="<key>"`. `app.js` intercepts clicks, fetches
`/market/history-fragment`, replaces only the enclosing `.history-body`
in place, updates `?range=` with `history.replaceState`, and fires
`evesynapse:content-ready` (`part: true`). Without JS, the plain `href`
still navigates to the page with `?range=`.

### Items and attributes (`ui-item`, `ui-attr-row`, `ui-resists`, `ui-item-stats`)

One look for an EVE item and its attributes on every page:
`templates/item_components.html` renders views from
`internal/itemsheet/ui.go` with the classes in
`static/item_primitives.css` (linked on every page right after
style.css). New item markup uses these; existing pages move to them
page by page, and the `fit-tip-*` rules stay until the last caller
has moved. The resist bars are SVG geometry, so they draw with JS
off.

- **`{{template "ui-item" .}}`** takes an `itemsheet.ItemRef`: icon
  (through `eveimg`, `loading="lazy"`, falling back to
  `/static/img/item.svg`), name (linked when `Href` is set), sub-line,
  quantity and tier pip. A template builds one with `itemRef` and
  chained options:
  `{{template "ui-item" (((itemRef .TypeID .Name).Sized "sm").ItemPage.Count .Qty)}}`.
  Options: `Sized` (`xs` 16px, `sm` 24px, `md` 28px default for
  table rows, `lg` 56px for inspector heads), `Link href`, `ItemPage`
  (the in-app item page), `Stepped "in"` (the link is a console level
  step, `data-l-step`), `Trunc` (one
  line with an ellipsis in a table cell or drawer), `Plain` (no icon),
  `Render` (the 3D render), `Count n` ("x5" after the name),
  `CountFirst n` ("5 x" before it), `WithSub`, `Tier key` (the pip:
  `itemsheet.MetaTier(group).Key`: t2, t3, storyline, faction,
  officer, deadspace, abyssal, or bpc). Classes: `.itm`,
  `.itm--{xs,sm,md,lg}`, `.itm--trunc`, `.itm--noicon`, `.itm-pic`,
  `.itm-icon`, `.itm-meta.meta-<tier>`, `.itm-name`, `.itm-qty`,
  `.itm-sub`.
- **`{{template "ui-attr-row" .}}`** takes an `itemsheet.AttrRow`:
  the kind's glyph and colour, label, value (linked when `Link` is
  set), and under a changed value its base and change, `good` or
  `bad`; a row with `Resists` draws as a resist row. Classes:
  `.attr-list` (`.attr-list--full` at the data size), `.attr-row`,
  `.attr-g`, `.attr-k`, `.attr-v`, `.attr-base`.
- **`{{template "ui-resists" .}}`** takes an `itemsheet.ResistsView`
  (rows, and `Full` for item sheets and fitting): each layer with its
  four cells filled to their figures in the vision scheme's damage
  colours. Full is the headed grid the item page's Defense and the
  fitting workbench's Defense panel show (`FitStatsView.TankView`); a
  row's `Fig` puts the workbench's `data-fit-fig` hook on its layer.
  The full grid takes its host's text size. Classes: `.attr-resists` (`--full`), `.attr-res`,
  `.attr-rc.res-<em|th|kin|exp>`, `.attr-rbar` (an SVG bar sized in its viewBox).
- **`{{template "ui-rolls" .}}`** takes an `itemsheet.RollsView`: a
  mutated (abyssal) item's rolls, each an `AttrRow` with its glyph,
  short roll name (`itemsheet.RollLabel`, the names the contract roll
  filters use), value, change and good or bad. Compact
  (`Rolled.Compact`, `Rolled.Changed`) has no bars, for appraisal lines,
  item rows and tooltips; full (`Rolled.Full`, `Rolled.DerivedView`)
  adds where each roll landed in its mutaplasmid's band, as a figure
  and an SVG bar filled with the `roll-bar-grad` gradient (base.html).
  Build the view with `itemsheet.LoadRolled(ctx, queries, items,
  name)`: stored `abyssal_items` rows in, `*itemsheet.Rolled` by item
  id out (rolls, derived figures, score), each source module's sheet
  read once. One parser (`ParseRolls`, `ParsePercentiles`,
  `ParseDerived`) and one score text (`ScoreText` "84 / 100",
  `ScoreTag` "Roll 84/100") serve every page. Classes: `.attr-rolls`
  (`--full`), `.attr-delta`, `.attr-pos`, `.attr-rollbar`.
- **`{{template "ui-item-stats" .}}`** takes an
  `itemsheet.ItemStatsView`: the inspectors' stats block (slot, slot
  counts, resists, top rows), built by `app.buildItemBasicStats(ctx,
  typeID)` or `app.buildItemBasicStatsWithValues(ctx, typeID,
  overlay)` (items_sheet.go), which read the stored item sheet and
  can overlay an item's rolled values (`(*itemsheet.Sheet).WithValues`).
  The Assets inspector shows it; the item page's Defense grid and
  attribute sections are `ui-resists` (full) and `ui-attr-row` in an
  `attr-list--lined`.

### Figure kinds (`k-*` and `#fg-*`)

A fitting figure (DPS, optimal, tracking, CPU, shield HP and so on)
carries a kind: one word that picks its glyph and its colour. A kind
looks the same everywhere: the workbench and its tooltips, the search
and Browse rows, the charge rows, the item sheet and the inspectors.

- **Kinds:** `shield`, `armor`, `structure`, `bonus`, `capacitor`,
  `targeting`, `navigation`, `weapon`, `drones`, `fitting`,
  `miscellaneous`, `cpu`, `powergrid`, `calibration`, `optimal`,
  `falloff`, `tracking`, `repair`, `shieldboost`, `time` (cycle,
  reload and delay times), `heat` (heat damage, overload bonuses),
  `skill` (required skill levels, attribute modifiers), `ewar`
  (electronic warfare strengths and resistances), `charge` (charge
  size, groups, charges per cycle), `meta` (tech and meta level),
  `restrict` (where an item may be used or fitted), `mining`.
- **Colour:** the class `k-<kind>` sets `--k` from the `--k-<kind>`
  token (item_primitives.css). Everything inside reads `var(--k)`: the glyph's
  stroke, and the value where the markup tints it (a 70% mix of `--k`
  into `--text`). A `good` or `bad` class on a value wins with its
  status colour.
- **Glyph:** the symbol `#fg-<kind>` in base.html, drawn as
  `<svg class="fit-g" viewBox="0 0 16 16" aria-hidden="true"><use href="#fg-<kind>"/></svg>`:
  `{{template "fit-g" "<kind>"}}` in the workbench templates,
  `FitTipUI.glyph(kind)` in JS (class `fit-tip-g`, the same rule).
- **Damage types:** `#fg-em`, `#fg-thermal`, `#fg-kinetic` and
  `#fg-explosive` are glyphs, not kinds: they wear the resist colours
  (`res-em`, `res-th`, `res-kin`, `res-exp`). `fitview.FitDamageShares`
  turns a `fit.DamageMix` into the types dealt, in game order, each
  with its glyph, class, share and DPS. The `fit-dmg-mix` partial
  draws one in a line (glyph, bold share, DPS in brackets, a slash
  between types); the range chart's legend draws the same line in JS
  (`mixLine` in fitrange.js) from each weapon group's `mix`.
- **Where a kind comes from:** the server, never a template's own
  pick, and always the one registry in `internal/itemsheet/kinds.go`.
  A fitted figure's is `itemsheet.KindForLabel(label)` (the tooltip
  rows' `FitTipLine.Kind`). An item sheet row's is
  `itemsheet.RowKind(section, row)`: the attribute's own
  (`KindForAttribute`), else its label's, else its attribute
  category's (`categoryKinds`: EWar, heat, mining and the like, which
  the sheet files under Miscellaneous), else its section's, which
  the sheet, its tooltip rows (`sheetTopRows`) and the inspectors'
  stats all read; `FittingCostKind` picks out CPU, powergrid and
  calibration. A new kind of figure gets its label in `labelKinds` or
  its attribute in `attributeKinds` there; a new kind also needs its
  `Kind*` constant, `--k-*` token and `.k-*` rule
  (item_primitives.css) and `fg-*` symbol. Resist kinds are
  `itemsheet.ResistKinds`, meta tiers `itemsheet.MetaTier`.
- **The markups that wear one:**
  - Tooltip rows: `.fit-tip-line.k-<kind>` (glyph, `.fit-tip-k`
    label, `.fit-tip-v` value), from `FitTipUI`, which also gives
    them the shared `attr-row`, `attr-k`, `attr-v`, `attr-res` and
    `attr-rc` classes.
  - Inspector and item sheet rows: `.attr-row.k-<kind>` (glyph,
    `.attr-k` label, `.attr-v` value), from `ui-attr-row`.
  - Rack row figures: `.fit-fig.k-<kind>` (glyph, label, `<b>`
    value), the `fit-chip-sub` partial.
  - Search, Browse and charge rows: `.sug-fact.k-<kind>` (glyph,
    text), `factEl` in fit.js. A bare figure is `.sug-fig`: the value
    in the kind's colour, its label in the title, a slash between
    figures (`chargeFigs`).
  - Panels and the item sheet's attribute lists: the row carries
    `k-<kind>` and its `dt` leads with the glyph; the item sheet
    tints the `dd` value.
- **Charge rows:** a weapon's ammunition search and charge drawer
  list each charge with what it does in the fit, in place of a tier
  and a price: `POST /fittings/charge-stats/?weapon=` with the
  editor's fit (`fitview.FitChargeStats`, the engine run once per
  charge through `LoadFitRun`, the workbench's own setup) gives the
  DPS of every fitted weapon that takes the charge (a pick loads it
  into all of them, `setCharge`), and the picked weapon's reach
  (optimal plus falloff, or flight range) and tracking or explosion
  radius. fit.js asks once
  per weapon and fit state (`chargeStats`) and filters as you type.

### Copy buttons

Any button with `data-copy` copies text, through one delegated
handler in app.js (never write a second clipboard handler: two
document-level ones fight over every copy button on the site,
since a swap never unloads a script). What it copies:
`data-copy-text="…"`, else the text of the element whose id is in
`data-copy-from`, else the full address of `data-copy-url` (a path
on this site). The label flips to "Copied" for a moment, or to
`data-copied-label` when the button names its own, and the button
carries `.copied` meanwhile.

```html
<button type="button" class="btn small" data-copy data-copy-from="ap-multisell">Copy multi-sell list</button>
<button type="button" class="cs-copy" data-copy data-copy-text="{{.Link}}" data-copied-label="✓" aria-label="Copy contract link">⧉</button>
```

### Small wiring attributes

Delegated in app.js, so swapped pages need nothing:

| Attribute | What it does |
|---|---|
| `data-confirm="Question?"` on a form | asks before the form submits |
| `data-autosubmit` on a control | submits its form when it changes (the form's button stays for readers without JavaScript) |
| `data-href="/path"` on a button | goes to that same-site path on click (no inline handlers under the CSP) |
| `data-open-modal="<id>"` on a button | opens that dialog through `EveSynapseModal` |
| `data-row-sel` + `data-sel="/path"` on a `tr` | clicking anywhere in the row activates its matching link |
| `data-land-target="<id>"` on an `a` | after a `swap.js` swap, scrolls cleanly to `#<id>` below sticky pane bars |
| `data-history-fragment="<url>"` on `.viz-ranges a` | swaps `.history-body` in place without reloading or leaving the page |
| `data-local-time="<RFC3339>"` | the browser writes in the reader's own local time for that moment (the element stays hidden without JS) |
| `data-finish="<RFC3339>"` | a countdown (see Countdowns); only for times, never for anything else |

Attribute names belong to one helper each. A page that needs an
endpoint or a setting on an element uses its own name for it
(`data-finish-url`, `data-begin`), never a helper's.

### Price hovers

A figure wrapped in `.spark-hover` with a server-rendered hidden
`.spark-pop` (sparkline.go) shows the pop in one fixed layer on
hover or focus, so a scrolling table never clips it; a pop naming
`data-layer` dresses the layer in that class. Use it for a price
that has history; see the price hover ruling in the dev notes for
when it replaces an inline sparkline column.

A price note (why the price is what it is: no real market and what
the value rests on, an NPC seeded price, a book walk, the hub's stray
orders) never widens a cell. `module.PriceNoted(fig, card, note)` is
the one renderer: a small `*` after the figure (`.price-note`) opens
the note in the same layer, under the sparkline when `card` has one
(`.spark-note`); with JS off the note rides as the title. The words
come from the pricing engine (`pricing.ValueNote`, `pricing.BookNote`),
never from a page.

### Chart hover columns

A chart in a `.pchart` with `data-chart-scrub` gets the shared
tooltip: full-height `rect.cdot` hit columns carrying `data-date`
and JSON `data-tip-rows`, and a `.ctip` the shared code fills (the
home kit's `w-chart` and the Profit charts are the worked examples).
Don't write a chart tooltip of your own.

### Live feeds

`window.esLive` is the shared live-feed treatment (killboard,
market item page, public contracts): `stream` opens a page's event
stream, `mark` gives a row that streamed in `.is-live` (it glows
in and fades back once it has been seen in a visible tab), `flash`
marks a value that changed in place (`.live-changed`, `data-dir`
up or down), `pill` drives the `[data-live-pill]` stream state, and
`retime` keeps `time[data-live-ago]` ages current. A new live page
uses it rather than its own stream or glow.

A page whose render differs per viewer, or is too big to send in
an event, takes an event that only says something changed and
fetches its own render: the fragment endpoint gets the revision the
page holds and answers 204 when it is still current. The Sector
HMAP (`sweep`), the fleet Composition tab (`fleet`, with `read` for
a read that found nothing new) and the admin Overview and System
tabs (`sample`, admin_live.go) work this way.

### First-run cards

A small card that drops from a control the first time it matters
(the notification card under the bell, the Customize hint and the
Customize exit card under the home bar) uses the
`.notify-prompt` card: `.notify-prompt-title`, `.notify-prompt-sub`,
`.notify-prompt-actions`, a `.notify-prompt-close` button, and the
`is-open` class for its drop. Each card is shown once per account
(shown is seen, whatever the reader does with it), remembered on the
account so it follows the person, and two cards that would show on
the same view queue one behind the other: the second renders hidden
and drops when the first closes.

### Home widgets

A widget is one declaration and one template file:

- `internal/app/homew_<id>.go` calls `registerHomeWidget` from
  `init()` with a `homeWidgetDef`: id, title, description,
  category, manifest feature, the module it requires (if any),
  the page it links to, its default size, its forms with the
  sizes that draw each one, the snapshot kinds its builder reads
  (`Needs`), its options, and the builder. The sizes the forms
  list are exactly the sizes the widget may take; a stored size
  outside them snaps to one of them. The types, the registry and
  the size rules are in `home_widget_kit.go`.
- `internal/app/templates/widgets/<id>.html` defines one body per
  form, `w-<id>-<form>`. Its data is the card view (`.Size`,
  `.Form`, `.Cap`, `.Customize`, `.ViewerChars`) with the
  builder's value as `.Data`. Element ids come from
  `{{.Uid "name"}}`, never a fixed id: a page may hold more than
  one body.

Nothing else names the widget: the catalog, the size picker's
bounds, the snapshot read (one batched query for the union of the
visible widgets' `Needs`) and the card shell all come from the
declaration. `templates/widgets/_card.html` is the one shell,
`<section class="card w-card" data-widget data-key data-gw
data-gh data-sizes …>` with an `<h3>` title (a link to the
widget's page outside Customize), the Expand button, and a
`.card-body` holding the rendered bodies, plus `data-size-names`
(JSON: each size to its form and the size picker's sentence),
`data-href` and `data-href-name` (the page and its menu name, for
"3 more on the Jobs page"). Bodies render from stored data only.
Data that can have nothing to say implements `Quiet() bool`, and
a quiet card is left off the home outside Customize. Customize
(drag, resize, remove, add) is layered over the plain customize
forms, never a replacement for them.

**Forms.** A size draws the form that lists it, and a template
picks parts, never sizes: the builder is told which forms this
render draws (`in.Draws("large")`) and skips data no drawn form
shows. When every size of the drawn form is two or more columns
wide and the widget has a one-column size, the card also renders
that one-column form (at the nearest height) into `NarrowBody`;
home.css shows it in place of the wide body when the card is
under 30rem wide, which is a phone. Options are declared with the
widget and drawn by Customize's settings sheet (see "Defining a
home widget").

**Kit parts** (`templates/widgets/_kit.html`; Go types in
home_widget_kit.go and home_widget_chart.go; styles in home.css).
A form's body is one `<div class="w-body {{.BodyClass}}">`, a
column of parts:

- `w-lead` (`wLead`): the hero figure, short ("4.6B ISK"), the
  whole figure as its title, its change with direction and
  whether up is good news (`.w-good`, `.w-bad`).
- `w-tiles` (`[]wTile`): stat tiles on `.l-stat` that wrap by
  width; where rows are fixed a second row of tiles is not drawn.
- `w-chart` (`*wChart`): a line or stacked area chart that fills
  the room the other parts leave. Built by `wLineChart` and
  `wStackedChart` from at most a year of days (a long series keeps
  every nth day): data units on an SVG with
  `preserveAspectRatio="none"`, lines that keep 2px through
  `vector-effect`, a legend for two or more series, value labels
  in a gutter (hidden on a chart under 6rem tall), dates placed by
  `geo "l"`, hover columns for the shared chart tooltip
  (`data-date`, `data-tip-rows`), and a visually hidden table twin
  (`w-twin`). Where rows are fixed a chart claims more than half
  its body, so a later part that no longer fits is not drawn.
- `w-spark`: the same line with no labels, filling its slot.
- `w-bars` and `w-barspark` (`wBarChart`): one bar per day above or
  below a zero line (gains in `--kept`, losses in `--lost`), with
  the chart's ticks, hover columns and table twin; the spark form
  draws the bars alone.
- `w-segbar` (`wSegments`): one whole split into up to six parts,
  a thin bar with each part's name and figure under it.
- `w-rank` (`wRankedBars`): ranked bars, largest first; it fits
  its card like any list.
- `w-meters`: name, figure and bar rows (`.Name`, `.Pct`, `.Text`,
  `.Tone`).
- `w-note`: the muted as-of or provenance line, left out on a card
  under 12rem tall. `w-empty` (`wEmpty`): one sentence and the next
  step, centred.
- Lists: any list marked `data-w-fit` (its children are its rows)
  fits its card; rows past the server's cap carry `data-w-over`.
  home.js writes the "3 more on the Jobs page" line after it
  (`.w-more`). When a card has no room, the row lowest on the card
  goes first: stacked lists give up rows the last list first, and
  lists side by side give up rows in turn.

Arrangement, the same for every widget: `.w-split` puts the first
part (or a `.w-side`) beside the rest when the card is much wider
than tall (a size container's aspect ratio, so cards that take
their content's height stack); `.w-head` sets the lead beside its
tiles (on one line where rows are fixed: tiles that do not fit
beside the lead are not drawn); `.w-cols` sets the chart beside a side list. Series colours
are `--w-s1` to `--w-s4` (`.w-s1` on a mark), one categorical
order checked for colour-blind separation on the card surface;
text never takes them.

**Expand.** Each card's heading has an Expand button (shown by
home.js): it opens the widget's largest form in the shared modal,
fetched from the one-card route with `view=expand` into a box the
form fills. A legacy widget's detail blocks (`data-w-detail`) and
its rows past the cap show only there. Without JavaScript the
title links to the widget's page.

One card renders alone at `GET /home/widget/{key}` (signed in, own
home only, `Cache-Control: no-store`): at its stored size, at `w`
and `h` when the widget declares that size, or with `view=expand`
at its largest. It reads only that widget's `Needs`, answers 204
when the widget has nothing to show, and never moves the
Briefing's "since you last looked" mark. Customize swaps a card
for this render after each resize, each add and each settings save; the old card
stays, dimmed, until the new one lands. home.js then dispatches
`evesynapse:content-ready` with `detail.root` set to the card and
`detail.part` set, so every `onReady` initializer runs over the
card alone. A listener that restarts page-level work (the page
sync poller) skips events marked `part`.

A card's `{key}` is its layout key: the widget id, or `id#2` to
`id#4` for a copy. Every widget with a scope option may stand on the
home more than once (`Multi`), each copy with its own settings,
stored under its key. `GET /home/widgets` renders every card the
same way, for the live refresh: outside Customize home.js fetches it
every five minutes while the page is in view and no dialog is open,
and swaps each card whose markup changed and whose size still
matches. In Customize every arrangement change can be undone and
redone (Undo and Redo in the home bar; Ctrl+Z, and Ctrl+Shift+Z or
Ctrl+Y): each saved change records the arrangement it replaced, and
undo saves one back whole (`action=arrange`, `key:WxH` pairs in
order). Fill gaps saves the sizes that close the grid's holes
(`action=sizes`).

### Defining a home widget

A widget is two files, and nothing else names it: the catalog, the
size picker, the snapshot read, the card shell, Customize and the
settings sheet all come from the declaration. Add its rules to
home.css when it needs any, and add it to a preset only if it
belongs there.

1. `internal/app/homew_<id>.go`: the declaration and the builder.
2. `internal/app/templates/widgets/<id>.html`: one body per form.

Net Worth (`homew_networth.go`, `templates/widgets/networth.html`)
is the worked example:

```go
func init() {
	registerHomeWidget(homeWidgetDef{
		ID: widgetNetWorth, Title: "Net Worth", Category: wcatMoney, Feature: "networth", Href: "/wallet/",
		Description: "Wallets, assets and buy-order escrow across your characters, and how the total has moved.",
		Default:     wSize{1, 2},
		Forms: []homeWidgetForm{
			{Name: "small", Sizes: "1x1", Says: "The total, its 7-day change and a 30-day line."},
			{Name: "wide", Sizes: "2x1 3x1", Says: "The total beside its chart."},
			{Name: "tall", Sizes: "1x2 1x3", Says: "The total, how it splits, and its chart."},
			{Name: "medium", Sizes: "2x2 2x3", Says: "Wallets, assets and escrow over a chart with dates and values."},
			{Name: "large", Sizes: "3x2 3x3", Says: "Adds the split by character or by location."},
		},
		Needs: []string{esi.SnapWallet, esi.SnapAssets, esi.SnapOrders},
		Options: []widgetOption{optScope(),
			optChoice("range", "History", "30", "30:30 days", "90:90 days", "365:A year"),
			optChoice("split", "Split by", "chars", "chars:Character", "places:Location")},
		Build: buildNetWorthWidget,
	})
}
```

**The declaration.** `registerHomeWidget` is called from `init()`
with a `homeWidgetDef` (types in `home_widget_kit.go`):

| Field | What it is |
|---|---|
| `ID` | Stored in every account's layout: never rename one. A const beside the others (`widgetNetWorth`). |
| `Title`, `Description` | The card's title; the one plain sentence in Add a widget. |
| `Category` | One of the `wcat*` constants; the catalog groups by it. |
| `Feature` | The manifest feature whose scopes power it (module_manifest.go). |
| `Requires` | A module id that must be built in, or `""` for a core widget. A widget whose module is left out drops out quietly, so code and tests must also pass in a `core_only` build. |
| `Href` | The page with all of it: the title links there, and "3 more on the Wallet page" names it. |
| `Default` | The size a new card takes; must be one of the forms' sizes. |
| `Forms` | The looks, each with the sizes that draw it (below). The sizes listed are exactly the sizes the widget may take. |
| `Needs` | The snapshot kinds the builder reads (`esi.Snap*`, `needPlanetLayouts`). The home reads the union of the visible widgets' needs in one batched query. |
| `Options` | The settings sheet's fields (below). |
| `Multi` | May stand on the home more than once, each copy with its own settings. Set for you on every widget with a scope option. |
| `Build` | `func(ctx, app, in *widgetInput) any`: the data the forms draw. |

Each `homeWidgetForm` is:

| Field | What it is |
|---|---|
| `Name` | `small`, `wide`, `tall`, `medium` or `large`: the template's suffix and the size picker's name. |
| `Sizes` | `"2x1 3x1"`: W columns (1 to 3) by H rows (1 to 4). A size belongs to one form only. |
| `Says` | One plain sentence for the size picker: what this form shows. |
| `Grow` | The one exception to "a card is exactly its cells": the card is as tall as what it draws. Only for a band or a roster whose length is the point (the Briefing and At a Glance bands, the Fleet Overview tables). |
| `GrowRows` | With `Grow`, the rows its scrolling list shows before it scrolls inside. |

`registerHomeWidget` panics on a duplicate id, a malformed size, a
size in two forms, a default outside the forms, `GrowRows` without
`Grow`, and an option whose default is not one of its choices:
declarations are code, and every test run loads them.

**Forms and sizes.**
- Name each form by what it shows. Every size must show something
  its neighbours do not (more rows, a chart, a breakdown); if two
  sizes would look alike, leave one out.
- Give the widget a one-column size where it can have one: a phone
  draws that form in place of a wide one (the card's `NarrowBody`).
- A stored size the widget no longer declares snaps to the nearest
  one it does, so sizes can be removed without breaking layouts.

**The builder.**
- Read stored data only, never ESI or another service at render.
  Every query is bounded, with filters, sorts and limits in SQL;
  anything bigger is precomputed at ingest into a stored table.
- Build only what this render draws: `in.Draws("large")` says
  whether a form is drawn (the card's form, and the phone body's).
- Take shared facts from `in.Shared` (net worth, queue ends, fleets,
  market tables...), computed once per render for every widget. A
  fact two widgets show gets a getter there, not a second query.
- `in.Chars` and `in.Bundles` are already narrowed to the scope
  option, and `in.Opts.Get(key)` reads an option, already checked
  against the account. Never read an option from the request.
- Return one value for every form. Give it a `wEmpty` (one sentence
  and the next step) for the nothing-yet case, and a `Quiet() bool`
  method when a card with nothing to say should leave the home
  outside Customize.
- Prices follow the price rules everywhere else on the site. Kill
  values on the home are EveSynapse's own stored appraisal
  (`value_ours`) or a gap that says how many kills are unpriced.

**The templates.** One `{{define "w-<id>-<form>"}}` per form, each
a single `<div class="w-body {{.BodyClass}}">` holding kit parts
(`templates/widgets/_kit.html`: `w-lead`, `w-tiles`, `w-chart`,
`w-spark`, `w-bars`, `w-segbar`, `w-rank`, `w-meters`, `w-note`,
`w-empty`; listed under Home widgets above) and the widget's own
markup. The data is the card view, with the builder's value as
`.Data`.
- No size checks: a template picks parts, never sizes. Anything
  that depends on room is home.css's job (below).
- No fixed ids: `{{.Uid "name"}}` (a page can hold a card, its phone
  body and its Expand view at once). No inline `style=` and no
  inline scripts.
- Links to pilots go through `charLink` with `.ViewerChars`, items
  through `itemLink`, places through `placeLink`.
- Lists: mark a list `data-w-fit` and home.js shows the whole rows
  that fit, then "N more" linking to `Href`; rows past the server's
  cap (`.Cap`) carry `data-w-over` so the list holds without
  JavaScript. A list that scrolls inside the card instead is
  `data-w-scroll`, with its rows marked `data-w-row` when the form
  grows.
- Copy is plain English, sentence case, no em dashes.

**Styling.** Most widgets need no CSS of their own: the kit parts
fill their box. A widget that does gets a block in home.css under
its own heading, with classes named for it (`training-*`, `fl-*`).
- Read the card, never the window: `@container widget (...)`. The
  card is the container, so its own width or height decides, at any
  window size and in any column. No media queries.
- Table columns a narrow card has no room for carry `opt` (hidden
  under 34rem) or `opt2` (under 24rem).
- A column that should fold into its neighbour on a narrow card,
  rather than vanish, is drawn twice: once as its own cell and once
  inside the neighbour, and the widget's rules show one of the two
  by the card's width. Training Horizon's level pips have their own
  column from 32rem and follow the skill's name below that.
- A column of names that must never widen the table takes the width
  the others leave (`max-width: 0` and a share of the width on the
  cell) and ends a long name in an ellipsis, the full name in the
  title.
- Sizes and families come only from the type tokens (`--fs-*`,
  `--font-*`); colours from the theme tokens, statuses from `--v-*`,
  chart series from `--w-s1` to `--w-s4`.

**Options.** Declared, never drawn by the widget: `optScope()`
(all characters, one, or a tag), `optCorp()`, `optChoice(key,
label, default, "value:Label", ...)`, `optToggle(key, label, on)`
and `optMulti(key, label, defaults, max, ...)`, with `withHint` for
a sentence under the field. Customize draws the settings sheet from
them, stores the values per layout key and checks them against the
account; the card's title names the scope.

**Before it ships.**
- `TestHomeWidgetDeclarationsHoldTheirContract` checks the
  declaration, its options, and that every form has its template.
- Run the home tests, and `go test -tags core_only -run '^TestHome'`
  when the widget requires a module.
- Look at every size in the sealed rig at several widths: no
  overflow, a chart at two rows or more is at least 40% of the body,
  the phone body at 390px, and Expand.
- Grep the tests for every template and stylesheet the change
  touches, and run each test that names them.

### Character selector

Pages scoped to one pilot render the `charselector` partial
(templates/charselector.html) with the viewer's character
list: a filterable dropdown of `?character=` links. Picking
one reloads the page under that character, and the page's
section links carry the parameter from there. Character-
scoped pages take the selected character from the shared page
data, don't parse the parameter or build a second picker.

The selector's script is shared by every picker on its markup
(`.charselector[data-charselector]`): typing filters the options by
`data-name` and `data-tags`, ArrowDown moves from the box into the
list, the arrow keys move between the options still showing, and
Escape returns to the box.

Without JavaScript the box cannot open, so every picker on this
markup (`charselector`, `corpselector`, `ownerselector`, and the
Assets scope `charselectormulti`) carries a `<noscript>` disclosure,
`details.selector-nojs`, naming the current choice and listing every
option as a plain link; the box and its chevron hide
(`html:not(.js)`). A new picker on the markup carries the same
fallback.

### Select lists

Write a plain single-choice `<select>` with a label; never build a
dropdown of your own. app.js ("Select lists") gives every one, on
every page and in markup a script builds, the selector's styled list
in place of the browser's popup: one delegated handler, nothing to
wire. The select stays the control. Its box, label, form field and
value are untouched; a pick sets the value and fires `input` and
`change`, so `data-autosubmit` and a script's change handler work as
before, and a script that sets `.value` or rebuilds the options needs
nothing more (the list is built from the options on each open). The
list sits beside the select in the top layer (`popover="auto"`,
placed under it, or over it when there is more room), so a window
around the select stays open and no overflow clips it. Optgroups
show as Label-role headings. Eight or more choices get a box that
filters them; Enter there takes the first match. Keys: Enter, Space,
F4 or Alt+Down open it, the arrows, Home and End move, Escape closes
it back to the select, a letter jumps in a short list.

The closed select wears the selector's accent chevron
(`select:not([multiple]):not([size])` in style.css). The chevron and
the select's right padding are marked important, so a page sheet's
`background` or `padding` shorthand cannot wipe the arrow; a page
sets only the select's colours, border and other sides. Touch screens
keep the system picker; `data-native` on a select keeps the browser's
popup for that one. Multiple and sized selects are left alone.
Without JavaScript the select is the browser's own, so the fallback
is free.

### Region picker

Every page that picks a market region renders the `regionselector`
partial (templates/fitbrowser.html) with a `module.RegionPicker`,
built by `app.regionPicks(ctx, ids, current, href)`: the trade hubs
first ("Trade hub, Jita", found by "hub" or the system's name), then
every other region by name ("No public orders" on one whose last
sweep found none). Each page passes its own list:
`app.marketAllRegions(ctx)` where every region is offered,
`marketHubRegionIDs()` where only the hubs are. Modules get the same
through `Deps.MarketAllRegions`, `Deps.RegionPicks` and
`Deps.MarketRegions`. It sits with the page's other filters: in the
filter panel, inside a `.region-pick` with a `.field-label` caption
saying what the region is for ("Region", "Pricing region"), beside
the controls it works with. Only where it is the page's one control
and its own heading says what it picks does it take the page head's
`.l-head-pick`.

Without JavaScript the box cannot open, so the partial carries its
own fallback in `<noscript>`, and the box and its chevron hide
(`html:not(.js)`): in link mode a disclosure (`details.selector-nojs`)
listing the options as plain links, in field mode a plain `<select>`
under the field's name, placed before the hidden field so its value
is the one the form sends (every handler reads a parameter's first
value).

Two modes on the selector's markup:

- **Link mode** (no `Field`): each option is a link. Use it on a
  page that only switches what it shows; the link keeps the page's
  other parameters and replaces the region.

  ```go
  view.RegionPicker = module.RegionPicker{Picks: app.regionPicks(ctx, app.marketAllRegions(ctx), regionID,
  	func(id int64) string { return "/market/restock/?region=" + strconv.FormatInt(id, 10) })}
  ```

- **Field mode** (`Field` set): each option is a button that fills
  the hidden `<input name="{Field}">` the partial renders inside the
  page's form, so text the reader typed into the form is kept. Put
  the partial inside the form (or give the form its submit); the
  field fires `change`, so `data-autosubmit` on the form's controls
  works as for any field.

  ```go
  view.RegionPicker = module.RegionPicker{Field: "region", Value: regionID,
  	Picks: app.regionPicks(ctx, marketHubRegionIDs(), regionID, nil)}
  ```

```html
<form method="get" action="/market/scanner/" class="l-panel mk-filters">
  <div class="region-pick"><span class="field-label">Region</span>{{template "regionselector" .RegionPicker}}</div>
  <input type="hidden" name="region" value="{{.RegionID}}">
  …the page's other filters…
</form>
```

Two pickers that belong together (a route's two ends, the trade
finder's Buy in and Sell in) are two such fields in the same filter
panel. Give each its own `Label` so screen readers can tell them
apart.

Outside the market (the killboard, its leaderboards, sov, search) a
page keeps the region list and names it already offers, wormhole
regions included, and builds the picker with `namedRegionPicker`
(`killOptRegionPicker` for a killboard option list): field mode
with `Submit` set, so a pick submits the page's filter form with
every other field kept, and the page's own "no region" wording
("Anywhere", "All regions") as the first option, which empties the
field.

### Auto-refresh pages

A page that refreshes itself sets `data-autorefresh` on the
body (the page data's AutoRefresh flag) and ships a
`<noscript>` meta-refresh doing the same. The JS reload waits
out typing in a field and hidden tabs, never runs for
reduced-motion readers, and dies on swap-away, swaps *onto*
an auto-refresh page fall back to a full load, so the chain
only ever starts on first paint. Sync is the worked example.

### Tables

A data table with a header row fits its box at every width with
nothing extra. app.js measures each one, and re-measures whenever
its box changes width (the window, the sidebar, a pane beside it):
a table whose columns fit stays a table, and a table that would
scroll sideways reads as cards. Each row becomes a card, its first
cell the title and every other cell a figure under its column's
label. The labels are copied from the header row (`data-label`), so
no template carries them twice, and a sortable table keeps a Sort
picker that drives the header-click sort. A table's wrapper never
grows past its container, so the measure is always honest. Levers
on the markup:

- `class="opt"` on a header cell keeps that column off the
  cards (the same low-priority mark the home modules use).
- `class="card-title"` on a header cell makes that column the
  card's title in place of the first cell (Killmails titles each
  card with the victim's ship, not the time). A cell with nothing
  in it stays off its card.
- `class="card-figure"` on a header cell makes that column the
  card's headline figure: unlabelled, on the title's line at the
  right edge (a basket item's worth).
- `class="cards-strip"` on the table runs a card's few short
  figures as one even strip under the title line instead of two-up
  (basket items: qty, share, change, effect).
- Action-only cells (a Pin, move arrows) gather on the card's
  bottom row, the last at the right edge. A table's shrink-to-fit
  cell (`width: 1%`) is reset on cards, so it never collapses.
- The Sort picker sits inside the table's wrapper, so a table laid
  out in a grid keeps its place.
- `data-cards="on"` forces cards; `data-cards="off"` keeps a
  table that scrolls sideways inside its own wrapper (on phones its
  text columns wrap). Use "off" only for grids whose point is
  comparing columns: order books, price history, the calendar.
- Key/value tables (`th` + `td` rows, no header row) wrap their
  values on phones on their own.
- A highlighted row (`tr.yours`) takes the theme's selection
  paint, the pinned first cell included; as a card the highlight is
  the card's own.
- A row marks itself with an edge (ready to build, a loss, an
  order outbid) by setting `--row-edge` (a colour) and
  `--row-edge-w` (a width) on the `tr`, never a box-shadow of its
  own: the edge rides the first cell in a table and the card's side
  as cards, so it never lands beside a control.

KPI tiles (`.kpis` > `.kpi`) wrap as many across as fit, each at
least `--kpi-min` wide (13rem); tiles on a
short last row grow to fill it, so a lone tile never leaves a hole.
For two across, set the tiles' `flex-basis: 40%`, not an exact half.
A live-updated part of a tile sits in `.kpi-live` (`display: contents`,
so its lines stay the tile's own flex items): the live feed swaps that
span's markup by its `data-kpi` name and leaves the tile's other lines.

Grid cells (`.l-grid` with `.s3`/`.s4`): in the six-track band a
half cell left alone on its row takes the whole row.

### Phone sheets

A block of secondary controls (filters, options) that should
step aside on a phone carries `data-sheet` (with an `id` and a
`data-sheet-title`), and its trigger is a button with
`data-sheet-open="<id>"` rendered `hidden`. Off the phone band
the block renders inline and the trigger stays hidden. In the
band, app.js turns the block into a bottom sheet in the top
layer (an auto popover). It stays in place in the DOM, so a
sheet of form fields still submits with its form. JS adds the
sheet's head and close button. Anything inside marked
`.sheet-only` shows only in sheet mode, and a `.sheet-foot`
rides the sheet's bottom edge: put the submit there. Contract
search's filters are the worked example. The character picker
(`[data-checkselector]`) builds its own sheet, titled from its
`data-title`: a picker needs no sheet markup.

Labelled forms on phones (a `<label>` wrapping its caption and
field) share rows two-up with the submit under them; the rule holds
in a page's column layout too, where every field takes the full
width. Don't override it per form.

### Phone and touch styles

`phone.css` is the touch and phone layer. base.html links it
last behind a media attribute, so mouse desktops never block on
it. It is split into bands (touch, phone, short landscape),
each with its own query. Shared phone treatment goes there, in
the band it belongs to. A page with substantial phone styles
keeps them in its own sheet inside the same 45rem query.
Sticky in-page bars offset from `--l-top` (or `--sticky-top` on a
page without a sub-nav), never a literal header height. On short landscape screens the top bar scrolls
away, and the token follows it.

### Geometry through classes

CSP forbids inline `style`, and the page must lay out with
JavaScript off, so a server-rendered element's numbers ride
classes from the `geo` template function (ui_geometry.go) that
geo.css turns back into the value, one class per digit, to a
tenth: `{{geo "w" .Pct}}` (width, %, held to 0 to 100), `"h"`
(height, %, same), `"l"` / `"t"` (left / top, %), `"r"`
(rotation, deg, the element centred on its left/top point).
Put it in the element's `class` attribute, beside its other
classes. The value is any Go number or numeric string. If a
number describes an element, it goes through `geo`, never a
style attribute or a script.

Markup that script builds writes the same classes: plan.js
carries a `geo(prop, v)` twin of the template function. Nothing
sets geometry from data attributes any more.

### Tooltips

Shell controls (nav, top bar) use `data-tip="…"`, CSS-only,
positioned by the shell's styles. Rich content tooltips (fit
modules, market chart points) are surface code (fit.js, the
chart code in app.js) with their own anchoring rules; don't
stretch `data-tip` into one of those.

Item tooltips build and place through `FitTipUI` (fittip.js). A
ring slot's opens beside the slot, outward from the ring. A list
row's (rack chips, cargo) opens at the pointer: pass the opening
event's `{ x: clientX, y: clientY }` to `FitTipUI.place`, which
flips it left of or above the pointer near an edge. Opened from
the keyboard it sits beside the row.

Any other element with `data-tip-hover` plus the tooltip's fields
(`data-tip-name`, `data-tip-sub`, `data-tip-lines` as
`label|value|good-or-bad` rows joined by `;`, optional
`data-tip-note`) gets the same tooltip on mouse hover, at the
pointer, from fittip.js's shared wiring; gate fittip.js in base.html
for its page. Touch taps still follow the element's link. Keep a
`title` on it as the fallback without JS: the wiring holds it back
while the tooltip shows. Rows without a glyph kind drop the glyph
column. The Sector HMAP's tiles are the worked example.

### Chain map

`templates/chain_map.html` (`{{template "chain-map" .}}`) and
`static/chainmap.css` render multi-stage production and reaction
chains on the server so both the Reaction Planner and the Build
Planner share one card layout, stage spine and no-JS fallback.
Pass a `chainmap.Map` (`internal/app/chainmap`): stages sit left
to right (target first) on wide containers and stack vertically
under `@container page (max-width: 46rem)`. Setting `Interactive`
adds `data-cmap-node`, `data-cmap-feeds` and `data-cmap-uses`
for click-path highlighting.

### ISK figures

One compact form for ISK everywhere: two decimals, a no-break space,
then the unit ("312.40 M", "1.27 B", "940.00 K"; the space is U+00A0
so the unit never wraps away from its number), a whole number under
1,000, and a figure that rounds up to a whole unit takes that unit
(999,996 is "1.00 M"). Changes carry their sign ("+820.50 M",
"-1.74 B"). Share cards draw the no-break space as a plain space
(not every card font has the glyph).

- Go: `humanize.ISKCompact` and `humanize.ISKCompactSigned`; inside
  package app, `iskCompact` and `iskCompactSigned`.
- JS: `EveSynapseContent.iskCompact(v)` in app.js, the same rules
  (pinned by jstest/isk.test.js against the Go cases). Don't write
  a local formatter in a page script.
- Exact figures (tooltips, the full line under a hero number) use
  `esi.FormatISK`. Chart axis ticks drop trailing zeros ("15B",
  "12.5B"); they label a scale, not a figure.

## Layout

`layout.css` owns where a page's regions go and how they collapse.
A page composes from its parts; its own sheet styles what the
content looks like, never where it goes or when it stacks. That
is the whole rule, and `TestFrameworkPageSheetsMeasureTheirOwnSpace`
holds it for every page on the framework.

### Three rules

1. **Measure the space you have, not the window.** A framework page
   wraps its content in `.l-page`, and the console measures itself.
   Both are size containers. Use the parts below, or a container
   query (`@container page (…)` or `@container console (…)`), when
   something must change with width. Never a window-width
   `@media` in a page sheet: the sidebar opens, collapses and hides,
   so the window says nothing about the page's room.
2. **Collapse into something usable.** Fitting is not enough. When a
   page runs out of room it shows fewer things, never a longer
   stack of everything: one level of a console at a time, the
   pane's search and filters at its top, an obvious way back.
3. **Nothing fixed inside a page.** A size container is the
   containing block for fixed children. Overlays inside `.l-page`
   use the console drawer or the top layer (the modal, the sheets).

### The frame

- The top bar, the sidebar and the bottom bar are the shell
  (base.html). They are glass.
- The sub-nav (`.subnav`) docks under the top bar: the section's
  tabs (see "Section tabs"). Glass.
- The page body is solid (`--surface-page`): dense text and tables
  sit on an opaque ground. Glass is for the frame and for things
  that float (menus, sheets, drawers).
- In-page sticky bars park on `--l-top` (under the top bar and the
  sub-nav), never on a literal height.

### Tokens

- Spacing: `--space-1` to `--space-6` and `--gutter`, each fluid
  between a floor and a ceiling. Use them for gaps and padding
  instead of fixed rem values that jump at breakpoints.
- Surfaces: `--surface-page` (the body), `--surface-pane` (a
  console), `--surface-float` (drawers, bars, anything over
  content), `--surface-inset` (a box inside a pane), `--hairline`.
- Selection: `--sel-bg`, `--sel-edge` and `--sel-row`, all from the
  theme's accent, so every scheme highlights in its own colour. Never a fixed colour for "selected".
- Accent: anything in the theme's colour names `var(--accent)`,
  and a wash, edge or glow mixes it to strength with
  `color-mix(in srgb, var(--accent) N%, transparent)`. Never a
  literal ember (`#ff6a1a`, `rgba(255, 106, 26, …)`): a scheme
  cannot reach it, so it stays orange on every scheme. bg.css
  re-tints only the few rules whose default is a lighter or darker
  ember than the accent.
- Hologram: `--holo`, `--holo-hi` and `--holo-lo` (bg.css), the
  fitting hologram's glow, line and shadow colours, by default the
  scheme's ring colours. fitholo.js reads them resolved from its
  canvas and again when `<html>` changes scheme, so a scheme
  re-tones the hologram by setting these three.
- `--tap`: the smallest touch target (2.75rem).
- Depth: `--lift` and `--focus-wash` (layout.css). `--lift` is a
  light drop shadow for the tinted inset boxes (`.l-panel`,
  `.l-stat`, `.kpi`), lighter than a card's because the boxes already
  contrast with the page; a new tile class adds `box-shadow:
  var(--lift)`. `--focus-wash` is the killboard hero's corner light,
  used only by `.l-focus` (Page parts).

### Type roles

Type is information. Each attribute says one thing everywhere, so a
reader learns it once and reads every page by it:

- **Face** says what kind of text it is. Rajdhani capitals
  (`--font-display`) are the interface talking: titles, labels,
  column headers, buttons, tabs, chips, badges. Eve Sans Neue
  (`--font-body`) is the data and the sentences: names, places,
  values, descriptions. The figure face (`--font-num`) is a figure
  that stands on its own: a KPI value, a total, a count in a chip.
  Prose (`.prose`) explains.
- **Size** says rank. One step per level, never a one-off.
- **Weight** says emphasis or state, never decoration. Regular is
  the norm; bold marks a group or category row, a total, unread or
  new, or the one figure a panel exists to show. A list entry's
  name is never bold: its color already marks it.
- **Color** says what the text does. Gold (`--gold`) opens
  something. `--text` is plain data, `--text-bright` the name of a
  row that does not link. `--muted` is secondary (sub-lines, units,
  timestamps). Status colors (`--v-*`, `--kept`, `--danger`) carry
  a state and nothing else. Section titles take the heading gold.

| Role | Face | Size | Weight | Color |
| --- | --- | --- | --- | --- |
| Page title (h1) | display caps | `--fs-4xl` | `--fw-display-strong` | `--text` |
| Panel title (h2) | display caps | `--fs-xl` | `--fw-display` | heading gold |
| Card or pane title (h3, `.l-pane-title`) | display caps | `--fs-md` | `--fw-display` | heading gold |
| Kicker (a sub-section inside a panel) | display caps | `--fs-xs` | `--fw-display` | `--sch-hi`, `--muted` without a scheme |
| Label (field label, filter group, legend) | display caps | `--fs-2xs` | `--fw-display` | `--muted-2` |
| Column header (`thead th`) | display caps | `--fs-2xs` | `--fw-display` | `--text-bright` |
| Stat label (over a tile figure) | display caps | `--fs-xs` | `--fw-display` | `--muted-2` |
| Button, tab | display caps | `--fs-xs` | `--fw-display` | as its rule |
| Chip (a filter control) | display caps | `--fs-2xs` | `--fw-display` | `--muted`, on: `--text-bright` |
| Badge (a status word) | display caps | `--fs-2xs` | `--fw-display` | its tone |
| Security status | figure face in a pill | `--fs-2xs` | `--fw-num` | `.sec-N` |
| Data (cells, list rows, row headers) | body | `--fs-sm` | 400 | gold if it links, else `--text` |
| Sub-line (under a name) | body | `--fs-xs` | 400 | `--muted` |
| Figure (tile value, total) | figure face | by its tile | `--fw-num` | `--text` |
| Hint (under a control) | body | `--fs-xs` | 400 | `--muted` |

#### Weights per platform

Each desktop system draws the same font weight differently, so the
display and figure faces take their weights from tokens, and style.css
evens out the rest from a mark on `<html>`. boot.js sets it before
first paint: `data-os="windows"` or `data-os="linux"`. macOS, phones
and anything else get no mark and the defaults.

| Token | Used for | Default | Windows |
| --- | --- | --- | --- |
| `--fw-display` | the display face in every role above that names it | 600 | 500 |
| `--fw-display-strong` | a bold display face, such as the page title | 700 | 600 |
| `--fw-num` | the figure face | 600 | 500 |
| `--fw-num-strong` | a bold figure, such as a total | 700 | 500 |

- Windows draws a weight heavier, so the tokens step lighter there
  (`:root[data-os="windows"]`): one weight, and two for
  `--fw-num-strong` (below).
- The figure face covers digits, comma and period only, with files
  at 400, 500 and 600. Under `--fw-num-strong` the digits draw from
  the 600 file and the letters and signs around them ("B", "ISK",
  "%") from Eve Sans Neue at 700. On Windows it is 500, so the
  digits step down like every other figure; the letters go two
  steps.
- A figure or label one step lighter than its role (a unit inside a
  bold figure) takes `calc(var(--fw-num) - 100)` or
  `calc(var(--fw-display) - 100)`, so it steps down on Windows too.
- Linux (Chromium) snaps glyphs to the pixel grid, which reads thin
  and jagged at these sizes, so `:root[data-os="linux"] body` sets
  `text-rendering: geometricPrecision` and draws the true outlines,
  as macOS does.
- `body` sets `font-synthesis: none`. The browser never fakes a
  weight; it draws the nearest real file instead, because a faked
  weight is what makes text look bloated on Windows.
- `-webkit-font-smoothing` stays `auto`. Thinning text on macOS only
  widens the gap with Windows.

Never write a literal 500, 600 or 700 for the display or figure face:
name the token. Body text (Eve Sans) is not tokenized.

In style.css each role is one rule under "Type roles", and a class
takes a role by joining that rule's selector list. A page sheet
gives a member its shape, spacing and tone, never its face, size,
weight, case or letter spacing.

### Arrangement patterns

Each arranges its children from the space it has, with custom
properties as knobs and no media queries:

- `.l-stack`: a column with one gap (`--l-gap`).
- `.l-cluster`: a wrapping row of controls or chips; `.l-push`
  sends one to the far end.
- `.l-switcher`: side by side while each child gets `--l-min`,
  all stacked once one would not. Never a ragged split.
- `.l-sidebar`: a side of `--l-side` beside a main that wraps under
  when it would drop below `--l-main-min`. `.l-sidebar--end` puts
  the side on the right.

### Page parts

- `.l-page`: the page's container. Everything below measures it.
- `.l-head`: the page head under the title. `.l-head-pick` holds
  the page's character or scope picker, `.l-head-sum` is the
  one-line summary, `.l-head-act` holds the scope control and the
  primary action at the far end.
- `.l-tiles`: a row of stat tiles that steps 4, 2, 1 (or 3, 1, or
  6, 3, 1). It counts its own tiles, so conditional tiles need
  nothing extra, and a row never splits 3 and 1.
  `.l-tiles--cards` is the same row for detail cards (a heading
  over rows of keys and values): one to a row until the page is
  34rem wide, because a pair of them on a phone breaks figures.
- `.l-grid`: the 12-track grid (Home's widget grid, generalized).
  Cells take `.s3` to `.s9` (full width otherwise); under 52rem it
  is 6 tracks with every cell at least half, under 34rem one
  column.
- `.l-panel`: the standard solid block on the page. A block that
  stands on its own in the page body is raised: hairline edge, a
  top highlight and the lift. That holds for the older `.card`,
  `.foldable`, `.panel` and `.searchpanel` too (style.css, "A block
  standing on its own"). A block inside another one flattens to a
  cell, with no shadow and no highlight, because the outer block
  carries the depth. Nest a block only when it really sits in
  another; a lone section is never drawn as an inner cell.
- `.l-focus`: the page's focus, the block at the top that holds what
  the page is about (the item page's name and picture, the market
  item's head, the fitting tool's ship bar). Once per page, never
  lower down: it adds the accent corner wash, an accent top edge and
  the card shadow. Add it beside the block's own classes; the wash
  is a pseudo-element, so the block's own background stays. The
  block is its own layer, so while something in it has focus or a
  search list is open it comes forward (z-index 20, zero
  specificity), and its lists draw over the blocks below.
- `.l-root`: page content that belongs to the top level (summary
  cards, overview tables, banners). On a narrow page it steps
  aside once the reader goes below the console's top level (the
  directory, or the list when the console has no directory), so
  the deeper screen starts under the page head.

### The home grid

The home is a grid of widget cards on its own sheet, `home.css`,
inside `.l-page`, so it measures the page and never the window.

- **Columns** come from the page's width: three when the page is
  at least 60rem wide, two from 36rem, one below. A card takes
  `gw1`-`gw3` columns and `gh1`-`gh4` rows (its stored size); with
  two columns a width of 3 draws as 2, and with one every card is
  full width. `--home-cols` on the grid carries the count to
  home.js.
- **Rows**: with two or three columns every row is `--w-row` tall,
  growing with the page, and a card is exactly its cells. Cards are
  size containers there (`container: widget / size`), so their parts
  can read the box. Below 36rem rows are auto and cards are only
  inline-size containers: a size container with an auto height
  collapses to nothing. The one exception is a form declared with
  `Grow` (the Briefing and At a Glance bands, the Fleet Overview tables): its card
  is as tall as what it draws, home.js writes the grid's row tracks
  so the rows it spans take that height (`homeRowTracks`; a row it
  shares with another card keeps at least `--w-row`), and with
  `GrowRows` its scrolling list (`data-w-scroll`, rows marked
  `data-w-row`) shows that many rows, then scrolls inside.
- **Placement**: home.js writes each card's `grid-column` and
  `grid-row` through the CSSOM. `homePack` puts each card at the
  first free spot at or after the card before it, so cards keep
  their order and a hole stays until the reader fills it; on a grid
  narrower than three columns `homeFillGaps` then closes a hole
  beside a card by widening it, or under one by lengthening it, only
  to a size the card declares. In Customize the holes show as "Add
  a widget" cells: the widget picked there goes into that hole, at
  the largest size it allows that the hole holds. It runs on load,
  on content-ready, when the grid changes width, and inside every
  Customize change. Without JavaScript the span classes and row
  placement lay the grid out.
- **Dragging** reads intent from where the pointer rests: the middle
  of another card swaps the two (each keeps its size), its edges put
  the card beside it, an empty cell puts it there (`homeInsertAt`
  finds the place in the order that moves the other cards least).
  Held still a moment, the card fits the space instead: a swap
  trades sizes, a move into a space takes the largest size the free
  cells hold (`homeFitSpace`). The slot says which and fills a bar
  while the hold counts. Each intent is laid out from the order the
  drag started with (`homeReorder`), so passing over cards leaves no
  trail, and the drop saves order and sizes in one call.
- **Fitting** (fixed rows): a list marked `data-w-fit` (its
  children are its rows) shows the whole rows that fit, and a line
  after it says how many more there are, linking to the card's
  `data-href`. When the card still does not fit, its parts after the
  first are not drawn, the last first: a card never shows a part cut
  in half; in a kit body the parts are the `.w-body`'s children.
  `homeFitCount` is the pure count. Where cards take their
  content's height (auto rows, one column) the server's cap
  (`data-w-over`) holds, with the same line.

### The console

The master-detail page: a directory, a main pane and an inspector.
Assets and the Character overview are the worked examples.

```html
<div class="l-console" data-depth="1" data-land-top>
  <div class="l-panes">
    <nav class="l-pane l-pane--dir">
      <div class="l-pane-bar"><h2 class="l-pane-title">…</h2> …filter…</div>
      … entries, each <a … data-l-step="in"> …
    </nav>
    <section class="l-pane l-pane--main">
      <div class="l-pane-bar"><a class="l-back" data-l-step="out" href="…">Directory</a> …search…</div>
      …
    </section>
    <aside class="l-pane l-pane--insp">…</aside>
    <a class="l-scrim" href="…close…" aria-label="Close" tabindex="-1"></a>
  </div>
</div>
```

- **Depth comes from the URL.** The page renders `data-depth`: 0
  with nothing picked (the directory is the reader's place), 1 with
  a directory entry open, 2 with a row open in the inspector. The
  server already knows this from the query; no script decides it.
- **The console shows as many panes as fit, always the deepest.**
  70rem and up: all three side by side (the inspector's column
  opens with it). 46 to 70rem: directory and main, and an open
  inspector is a drawer over the main pane with a scrim that closes
  it. Under 46rem: one pane, the reader's own level.
- **Every pane has a bar.** `.l-pane-bar` is its top: sticky, and
  the home of the pane's search and filters, so they stay at the
  top in every form. `.l-back` in the bar returns one level; it
  shows only while the pane it returns to is off screen, so it is
  the native back control on a phone and invisible on a desktop.
  `.l-close` closes a drawer.
- **Level links carry `data-l-step`** (`in` or `out`). With one
  pane showing they land at the console's top like a new screen;
  side by side they keep the reader's place (swap.js).
- **An ambient inspector** (`data-insp="ambient"` on the console)
  is one that shows a default detail before anything is picked. It
  takes the third column in the wide form and stays out of the way
  in the others until a pick opens it.
- **An inspector over the list** (`data-insp="over"` on the console)
  is for a main pane that needs the whole width, like the Trends
  ranking table. The drawer form holds up to 120rem, so opening an
  item never squeezes or hides the list's columns; only from 120rem,
  where both fit, does the inspector sit beside it.
- **Escape closes an open drawer** (app.js), the same as its close
  link, while the drawer shows and the reader is not typing or in a
  dialog.
- Column widths are the page's: set `--l-dir` and `--l-insp` on
  its `.l-panes`.
- Without JS every level is a plain link and the server renders
  the right one.

### Checking a page

A page is done when it is right at every width, not at three.
Sweep it from 320 to 1600px in 20px steps, with the sidebar open,
collapsed and hidden: zero page-level sideways overflow, zero
panels or tables painting outside their box. Then walk it on a
phone width as a reader would: the first screen answers the page's
question, every pick opens a screen that starts at its top, back
returns, and search is where the thumb expects it.

## Components are Go partials

Reusable UI is a shared template with a documented data shape,
rendered by the server, `templates/fit_workbench.html` is the
model (the simulator and the read-only public copies render the
same markup). The shared set lives in `pageSharedTemplates`
(core_pages.go), currently 29 files: base, wordmark, notifybell,
balancechart, walletflow, charselector, fitbrowser, fit_workbench,
locked, sectiontabs, historysection, abyssalhowto, contractcards,
contractlist, reportcard, mapview, themepicker, noticebanners,
yourorders, reqicons, itemsheet, item_components, sharecard,
fleetboard, fleetparts, pager, sectorheat, reactions_parts,
chain_map.
Before building a new pattern, check whether a partial already
does it; before changing a partial, check every page that
renders it.

Two registries are single sources of truth, and tests hold them
to it:

- **Navigation:** `sectionNav` in nav.go drives the sidebar menus
  AND the section tab strip. The quick-jump palette in app.js
  (`quickJumpPages`) must carry the same labels,
  `TestQuickJumpPagesMatchNav` fails otherwise.
- **Home widgets:** one declaration per widget (`homew_<id>.go`,
  on the registry in home_widget_kit.go) defines its id, title,
  sizes and forms, data needs, and the module it requires; its
  manifest feature names the scopes that power it. A widget's
  bodies are `w-<id>-<form>` templates in templates/widgets; its
  data comes from stored sources.

## Server → JS contracts

- Data reaches JS as `data-*` attributes for small facts and as a
  JSON payload for structured state (the planner). The contract
  lives on the Go DTO: invariants are written there (planner
  payload lists are never null, they are coerced in
  `planFinishPreset`, because Go nil slices marshal to `null`
  and plan.js dereferences them) and mirrored in the JS, which
  normalizes defensively in one place (`setPayload`).
- Mirror each payload's shape as a JSDoc `@typedef` in the JS
  file that consumes it. Editors light up, no toolchain needed.
- When a contract changes, the Go DTO comment, the typedef and
  the tests change in the same commit.

## Adding things

- **A nav item:** add the entry to `sectionNav` (nav.go) and the
  matching line to `quickJumpPages` (app.js), same label, Title
  Case. The parity test checks you.
- **A page:** template in `templates/`, route + section wiring,
  and if it needs its own JS, a per-surface file gated in
  base.html on the section or NavPage. No executable inline
  scripts in templates, CSP serves scripts from 'self' plus a
  per-request nonce, and no template uses one; the single
  inline pattern is a `<script type="application/json">` data
  block (the planner's `plan-data`), which is data, not code.
- **A JS widget:** a banner section in the surface's file (the
  `// --- Name ---` banners are the table of contents), an
  `onReady` subscription scoped to `root`, teardown on
  will-swap for anything global, and a node test in
  `internal/app/jstest/` if it carries logic worth pinning,
  the pipeline's JS step names its files explicitly, so add new
  test files to `.github/workflows/heavy-gates.yml` and
  `.gitlab-ci.yml` too.
- **A home widget:** follow "Defining a home widget" (under Home
  widgets above): one declaration, one template file, and its own
  rules in home.css when it needs any.

## Testing

Mirror CI exactly before pushing: `make assets`, `gofmt -l cmd
internal`, `go vet ./...`, `go test ./...`, and the node list
from the workflow. Tests ship in the same commit as the behavior
change, every historical CI failure here was tests lagging the
code, never the reverse. While iterating, run the affected
package only; run the full gate once, on the final tree.

## Don'ts

- No bundler, TypeScript, or npm dependency for the shipped
  front end (see "The model"). Native language features only.
- No new global namespace. The existing surface is
  `window.EveSynapseContent`, `window.EveSynapseModal`,
  `window.esLive`, `window.FitHolo`, `window.FitTipUI`,
  `window.EveSynapseSheets`, `window.EveSynapseHitLabel`, and
  `window.EveSynapseChainMap` (plus `window.FitBench` for the
  fitting editor); extend those patterns rather than minting
  another.
- No document-level listener or timer without a will-swap
  teardown or a bind-once guard.
- No fetching at render what ingest could have stored.
- No inline event handlers or executable inline scripts in
  templates (JSON data blocks are the one exception).
- No second implementation of anything in "The common pieces".
