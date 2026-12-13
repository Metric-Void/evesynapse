# Changelog

All notable changes to EveSynapse are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v1.0.9.7] - 2026-12-13

Automated build of EveSynapse v1.0.9.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Fix the trends filter test and the Windows pidfile build by @miko in #887
* Link items to contracts and killboard pages by @miko in #886
* Restyle the fitting glance cards by @miko in #885
* Fix fighter tube counts in the fitting workbench by @miko in #884
* Add a trade fee character selector by @miko in #883
* Rank trends by volatility-normalized moves and clean up the page by @miko in #882
* Discover schema steps from the directory and add a baseline fast path by @miko in #881
* Harden auth, swarm, and self-update boundaries by @miko in #880
* Remove dead assets and split style.css by surface by @miko in #879
* Cache views once per key and bound the value-moves refresh by @miko in #878
* Paint the starfield when stars only is on by @miko in #877

## [v1.0.9.6]

Automated build of EveSynapse v1.0.9.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Track the unconstrained estimated value for trends and the market API by @miko in #876

## [v1.0.9.5]

Automated build of EveSynapse v1.0.9.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Fix the fitting drawer placement and fighter controls by @miko in #875

## [v1.0.9.4]

Automated build of EveSynapse v1.0.9.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Add the 3D simulation modal and fighter and drone controls by @miko in #874
* Update the share card to the current wordmark by @miko in #873

## [v1.0.9.3]

Automated build of EveSynapse v1.0.9.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Add a page for each rolled abyssal item by @natemsz in #872
* Keep a year of each rolled item's estimated value by @natemsz in #871
* Label the contract's ask and our estimate plainly by @natemsz in #869
* Redesign the contract page around its side column by @natemsz in #868
* Keep a contract's price and details beside its items on a wide page by @natemsz in #867
* Missing skills as a skill book button in the fitting tool's corner by @natemsz in #866
* Show the manufacturing use count on the market item header by @natemsz in #865
* One link box in every share dialog, and no Reddit share by @natemsz in #864
* Keyboard undo and redo, and type to search, in the fitting tool by @natemsz in #863

### 🐛 Bug Fixes
* Alert on a watched price once a week per direction by @natemsz in #870
* Show an item's physical facts and description in the details drawer by @natemsz in #862
* Show an item page tab only when it has rows, and drop sheet filler by @natemsz in #861

## [v1.0.9.2]

Automated build of EveSynapse v1.0.9.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Split item pages into tabs led by what each kind of item is looked up for by @natemsz in #860
* Make the admin Overview and System tabs live pages and date the admin charts by @natemsz in #858
* Show the fit's damage by type and open the Charges window taller by @natemsz in #857
* Give the fitting tool's cargo hold a combat Browse tree and search by @natemsz in #853
* Open a colony in the PI Planner from My Colonies and show each card's game template by @natemsz in #852
* Page the wallet journal and transactions and add a 24 hour range by @natemsz in #851

### 🐛 Bug Fixes
* Refuse a live stream address opened as a page by @natemsz in #859
* Make the fleet Composition tab a live page on the shared stream by @natemsz in #856
* Stop a tap outside a fitting modeler from pressing what lies behind it by @natemsz in #855
* Make the PI colony layout optimizer land on the same layout every time by @natemsz in #854
* Raise standalone panels, show a labelled Stats button, and tidy the fitting layout by @natemsz in #850

## [v1.0.9.1]

Automated build of EveSynapse v1.0.9.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Put a public fit's rating in one row and end the workbench browser at the stats panel by @natemsz in #848

### 🧰 Maintenance & Dependencies
* Make the doctrine fit filter and sort checks match the current links by @natemsz in #849

## [v1.0.9.0]

Automated build of EveSynapse v1.0.9.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Rework the fitting workbench around the explorer and add fit sharing by @natemsz in #847

### 🐛 Bug Fixes
* Fix the fitting tool's back button, searches, drag to cargo, tooltips and widths by @natemsz in #846

## [v1.0.8.9]

Automated build of EveSynapse v1.0.8.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Run fleet remote repairs in the tank under fire by @natemsz in #843
* Give the page's focus block the killboard glow and tiles a lift by @natemsz in #842
* Show the hull, its fighters and its specialty bays in the info drawer by @natemsz in #841
* Open every select's choices in the styled list, filterable when long by @natemsz in #840
* Chart time to lock from the Lock range tile by @natemsz in #838
* Model fleet effects acting on a fit, friendly and hostile by @natemsz in #837
* Chart the tank under fire, repairs running on the capacitor by @natemsz in #836
* Let the slots column grow to the stats' width in wide full screen by @natemsz in #835
* Model damage against a custom target in Damage at range by @natemsz in #834
* Chart the capacitor over time from the Capacitor panel by @natemsz in #832
* Put fit details where people look by @natemsz in #831
* Fit more of the fitting tool on one screen by @natemsz in #830
* Size and place server markup with classes so pages lay out with JS off by @natemsz in #829
* Fitting hologram: the hull in the ring, drawn from an embedded bake by @natemsz in #828
* Update Go to 1.27.5 and refresh dependencies by @miko in #824

### 🐛 Bug Fixes
* Draw the accent from the theme token instead of fixed ember values by @natemsz in #845
* Make the 3D ship switch a settings row that saves on click, demo included by @natemsz in #833
* Cut the kill leaderboard, movers ranking and abyssal probe read costs by @natemsz in #826
* Fix slow pilot kill lookups, a contract deadlock and query hot spots by @natemsz in #825

### 🧰 Maintenance & Dependencies
* Move the fitting tool's drag and drop and save buttons out of fit.js by @natemsz in #844

## [v1.0.8.8]

Automated build of EveSynapse v1.0.8.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Fold history candidates into daily walk, suppress bot wants, and fix ledger/prompt/card errors by @miko in #823

### Other Changes
* Fold history candidates into daily walk, suppress bot wants, and fix ledger/prompt/card errors by @natemsz in #822

## [v1.0.8.7]

Automated build of EveSynapse v1.0.8.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Fix history lane pacing loop and timeout retries by @natemsz in #821

## [v1.0.8.6]

Automated build of EveSynapse v1.0.8.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Cut startup database work, remove finished killboard repairs, and cap service memory by @natemsz in #820

## [v1.0.8.5]

Automated build of EveSynapse v1.0.8.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Stop chart axis ticks from looping without end on a rounding-sized span by @natemsz in #819

## [v1.0.8.4]

Automated build of EveSynapse v1.0.8.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Move the market browse instructions under the heatmap by @natemsz in #818
* Group Trade Ideas by proven strategies with full market data and card layout by @natemsz in #817
* Add alliance membership enforcement, public tools lockdown, and fixed-table market summary by @natemsz in #816
* Overhaul the admin pages with Usage, System and Audit tabs and an Admin nav menu by @natemsz in #814

### 🐛 Bug Fixes
* Fix pilot employment history tie-breaking and stale ESI reconciliation by @natemsz in #815
* Pace market history lane smoothly instead of bursting and aborting by @natemsz in #813
* Eliminate recurring ESI 403 and 404 loops across workers by @natemsz in #812
* Filter unused corporation ESI routes from degraded status by @natemsz in #811
* Keep standing watch alerts quiet until price settles back inside threshold by @natemsz in #810
* Filter notifications by type and link multi-item alerts to filtered list by @natemsz in #809
* Show trend verdict and value changes on market item KPIs by @natemsz in #808
* Show global PLEX market best buy and best sell on item page by @natemsz in #805
* Exclude CCP-only and Jove regions from market by @natemsz in #804

## [v1.0.8.3]

Automated build of EveSynapse v1.0.8.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Write a heap profile automatically when heap use crosses the memory limit by @natemsz in #792

## [v1.0.8.2]

Automated build of EveSynapse v1.0.8.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Modernize structure, search, characters, notifications and auth pages (1.0.8.2) by @natemsz in #791

### 🧰 Maintenance & Dependencies
* Update Go modules by @renovate in #790
* Update Gradle to v9.9.3 by @renovate in #789

## [v1.0.8.1]

Automated build of EveSynapse v1.0.8.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Add Gemini as a Trade Ideas model by @natemsz in #788
* Modernize solar system, station and region pages with stored market, industry and stargate data by @natemsz in #787
* Item page views for structures, skills, abyssals and LP store offers by @natemsz in #786
* Add industry recipes, reprocessing and PI panels and improve item page layout by @natemsz in #785
* Promote My Structures to core Industry and share bonuses across Build Planner and Profit by @natemsz in #784

## [v1.0.8.0]

Automated build of EveSynapse v1.0.8.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Reactions in the Build Planner, Industry Jobs, Industry Profit and market pages by @natemsz in #783
* Reactions: screener, chain planner and saved structures by @natemsz in #782
* Attribute glyphs for time, heat, skill, EWar, charges, meta level, restrictions and mining by @natemsz in #780
* Unified item UI, abyssal phase: one rolls model and the ui-rolls partial on contracts, Assets and appraisal lines by @natemsz in #779
* Unified item UI, phase 4 batch 1: market and trade item rows on ui-item by @natemsz in #778
* Unified item UI, phase 3: item page, Assets inspector and fitting workbench on the shared attribute partials by @natemsz in #777
* Unified item UI, phase 1 and 2: attribute kind registry, shared item views, primitives and partials by @natemsz in #776
* Sector HMAP: theme-neutral key, numeric sorts, tile tooltips, PLEX everywhere, hide settings, live refresh by @natemsz in #775

### 🐛 Bug Fixes
* Fitting: no missing-bonus note for effects that act only on the target by @natemsz in #781

## [v1.0.7.6]

Automated build of EveSynapse v1.0.7.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Sector HMAP: a hub's market as a heatmap of sectors, with a share card and the market browser's opening view by @natemsz in #773
* Trend vs value judges the gap against each item's volatility band by @natemsz in #771

### 🐛 Bug Fixes
* Sector HMAP on phones and in narrow columns; a space before the unit in compact ISK figures by @natemsz in #774

### 🧰 Maintenance & Dependencies
* Drop the retired book typicals, raw order averages and old mover figures by @natemsz in #772

## [v1.0.7.5]

Automated build of EveSynapse v1.0.7.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Trends: inspector drawer over the full table; trend vs value against VWAP (7d) by @natemsz in #766
* Appraisal: four basis totals with an in-place basis switch by @natemsz in #765
* Spread Scanner: Hub Station Only on hub-scoped bests; Trade Ideas carry true value by @natemsz in #764

### 🐛 Bug Fixes
* Sum daily profit in a fixed order so a refold lands on the same figures by @natemsz in #770
* Bounded share card draws and market history memory by @natemsz in #769
* Canonical trading labels for depth-weighted prices and history by @natemsz in #768
* Book anchors read the engine; spread backfill for joke bids by @natemsz in #767

## [v1.0.7.4]

Automated build of EveSynapse v1.0.7.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Pilot recent kills walk the pilot's own attacker index by @natemsz in #763

## [v1.0.7.3]

Automated build of EveSynapse v1.0.7.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Fix red main tests: negative cache window and corp asset name seeds by @miko in #762
* Uses standard trading labels and pairs VWAP momentum with the estimated value by @natemsz in #760
* Gives chart series their own colors and shows the moving-average trend on Trends by @natemsz in #759
* Edits basket quantities in place by @natemsz in #757
* Charts value over time for items with little trade history by @natemsz in #756
* Triggers price changes on stored moving averages and guards joke bids by @natemsz in #755
* Keeps true value evidence and records a daily true value history by @natemsz in #754
* Merges derived market and kill leader tables instead of rebuilding them by @natemsz in #753

### 🐛 Bug Fixes
* Batches background worker reads and skips unchanged snapshots by @natemsz in #761
* Retires typical prices and raw averages from every reader by @natemsz in #758

## [v1.0.7.2]

Automated build of EveSynapse v1.0.7.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Mark the SDE topology snapshot fresh when it builds by @miko in #752

## [v1.0.7.1]

Automated build of EveSynapse v1.0.7.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Adds executable hub prices to the engine and holds Mark inside the live spread by @natemsz in #743

### 🐛 Bug Fixes
* Keeps unchanged own prices fresh while the region's sweep runs by @natemsz in #751
* Prices industry tools on the engine and computes the planner on the server by @natemsz in #750
* Values assets, kills and SRP at the estimated value by @natemsz in #749
* Prices items with no real market at their true value everywhere by @natemsz in #748
* Prices appraisals and contract deals on cost to buy by @natemsz in #747
* Prices the trading tools from real best orders by @natemsz in #746
* Ranks and shows market moves on the estimated value and serializes item price maintenance with the sweeps by @natemsz in #745
* Prices the market pages from the engine's executable figures and guards every price reader by @natemsz in #744

## [v1.0.7.0]

Automated build of EveSynapse v1.0.7.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Gates contract deals on pricing evidence and retires legacy blueprint median tables by @natemsz in #741
* Add unified blueprint pricing engine and GetBlueprintPrices read path by @natemsz in #736
* Add blueprint observation corpus ingest and SDE blueprint activity times by @natemsz in #733
* Add player structure notices and contract search item autocomplete by @natemsz in #730
* Prices every surface from one stored ItemPrice (Buy, Sell, Mark) by @natemsz in #713

### 🐛 Bug Fixes
* Holds the true value pass until The Forge's market prices exist by @natemsz in #742
* Expects the contract sweep to leave courier item lists unasked by @natemsz in #740
* Stops spending ESI errors on courier and refused contract item lists by @natemsz in #739
* Prices true values' build inputs from the unified ItemPrice by @natemsz in #738
* Cuts the Assets page's per-view work and the fold's rewrites by @natemsz in #737
* Prices contract-only items from true value evidence, sales first by @natemsz in #735
* Writes only the stored book orders that changed by @natemsz in #734
* Counts ESI calls per route and answer and remembers IDs ESI names nothing for by @natemsz in #732
* Reads abyssal links during the appraisal and keeps junk IDs off ESI by @natemsz in #731
* Fix full contract page layout and contract text sizes by @natemsz in #729
* Fix Assets search suggest vs instant filter conflict and honor scope by @natemsz in #728
* Show per-item abyssal stats and family links in Assets inspector by @natemsz in #727
* Fix Trade Ideas widget tab re-fit, column row cap, and brief clamp by @natemsz in #726
* Fix outer regions sweep freshness age and modal row wrapping by @natemsz in #725
* Link asset search hits inside ships to the ship inspector by @natemsz in #724
* Price abyssal assets by item ID and store per-item asset rows by @natemsz in #723
* Keeps every saved appraisal and adds keyset paging by @natemsz in #722
* Split appraisal sample pastes and support EFT blueprint copies and abyssal tiers by @natemsz in #721
* Strip abyssal tier prefixes and queue unknown item links for dogma fetch by @natemsz in #720
* Persist contract-only prices from single-item public asks by @natemsz in #719
* Skips buy orders out of range of the hub station in buy walks by @natemsz in #718
* Prices copies at unpriced run counts from nearby run counts by @natemsz in #717
* Keeps copy medians when listings leave or thin out by @natemsz in #716
* Reads net worth from stored asset values and fixes Mark follow-ups by @natemsz in #715
* Plans the sweep's narrowed refreshes for their type list by @natemsz in #714

## [v1.0.6.2]

Automated build of EveSynapse v1.0.6.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Rebuilds a region's ranked movers at most once per 5 min from the history lane by @natemsz in #712
* Reads each item's sold-per-day window by key instead of scanning the region's history by @natemsz in #711
* Gives the boot load of market history its own statement timeout by @natemsz in #710
* Trims the typical to orders near an anchor and flags far sides by @natemsz in #709
* Bounds the market item view's cost by the rows it shows by @natemsz in #708
* Stop unknown /pilot/ IDs from queueing unbounded work by @natemsz in #706
* Times the character pass by part and adds an admin-only profiler by @natemsz in #705

## [v1.0.6.1]

Automated build of EveSynapse v1.0.6.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Reads the held book in place on the market item page by @natemsz in #702
* Bump download-artifact, verify the AWS CLI download, and scope release permissions by @miko in #700

### 🐛 Bug Fixes
* Saves the basket card with one button by @natemsz in #704
* Gives sweep tokens back as each page lands by @natemsz in #703
* Prices baskets in the house order by @natemsz in #701

### 🧰 Maintenance & Dependencies
* Update Gradle to v9.9.3 by @renovate in #698

## [v1.0.6.0]

Automated build of EveSynapse v1.0.6.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Prices cost and sale tools by walking the order book by @natemsz in #695
* Prices the trading tools at best buy and best sell by @natemsz in #693
* Values items at recent trades kept inside today's book by @natemsz in #692
* Prices fits and planners in the house order by @natemsz in #691
* Gives each price figure one definition per label by @natemsz in #690
* Serves held order books at any age and stores 25 orders per side by @natemsz in #688
* Reads a viewed item's book live and lets outer regions start in any window by @natemsz in #687

### 🐛 Bug Fixes
* Bases job fees on the adjusted price and batches the profit drift read by @natemsz in #696
* Seeds best sells in the house-order test fixtures by @natemsz in #694
* Walks the history of items with recent trades and no open orders by @natemsz in #689
* Stamps each region sweep once and keeps the stat pack's stamps current by @natemsz in #686
* Prices buy-mode appraisals and industry recipes per side by @natemsz in #685
* Serializes ranked movers rebuilds and keeps them to the hubs by @natemsz in #684
* Shows each charge's DPS, reach and tracking in the ammo search and charge drawer by @natemsz in #683

### 🧰 Maintenance & Dependencies
* Words market figures and pricing notes the way they work now by @natemsz in #697

## [v1.0.5.0]

Automated build of EveSynapse v1.0.5.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Read market history from memory in the sweeps and the waited-on pass, and build Universe and Trade hubs history in memory by @natemsz in #680
* Use the region picker on the killboard, kill leaderboards, sov and search, with a fallback without JavaScript by @natemsz in #678
* Add Universe and Trade hubs: combined market regions built from the swept books by @natemsz in #677
* Backfill a year of market history and keep every swept pair's history current by @natemsz in #676
* Pick the region on every market page from one region picker by @natemsz in #675
* Sweep every region's market beside the hub pass by @natemsz in #674
* Price the planner's region from swept stats and fix its Build system and Market boxes by @natemsz in #671
* Count Breacher pod damage in DPS and damage at range by @natemsz in #668
* Disclose Ranvia in the privacy policy by @natemsz in #667
* Refresh the ESI status modal and sidebar dot live by @miko in #657
* Give batch transactions their own statement timeouts and start the service after PostgreSQL by @miko in #656

### 🐛 Bug Fixes
* Takes every display and figure weight in the page sheets from the platform tokens by @natemsz in #682
* Takes chip and page title weights from the platform tokens and documents weights per platform by @natemsz in #681
* Rework market history: keep it in memory for 400 days, store only changed days, ask ESI only what it can answer, read it on its own connections, and stop the hub confirmation deadlock by @natemsz in #679
* Clear the demo profit ledger in the seed's wipe and compare it row by row by @natemsz in #673
* Warm a corporation's contract items from one character at a time by @natemsz in #666
* Fix the Assets station filter, keep search suggestions, wrap the license text by @natemsz in #665

### 🧰 Maintenance & Dependencies
* Keep the stat pack to the hubs, prune daily stats at 400 days, and let region stats update in place by @natemsz in #672
* Split the market region name lookup from the hub test by @natemsz in #670

## [v1.0.4.1]

Automated build of EveSynapse v1.0.4.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Use entity-first primary keys in kill stats rebuild tables by @natemsz in #655

### 🐛 Bug Fixes
* Fix station leaderboard ranking, assets sorting/pagination, and market/UI polish by @natemsz in #654
* Clear statement_timeout inside schema migration transactions by @natemsz in #653

## [v1.0.4.0]

Automated build of EveSynapse v1.0.4.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Cache abyssal models, widen appraisal cadence, and optimize hot queries by @natemsz in #650
* Fix item margin, appraisal depth, multi-sell floor, and restock hub by @natemsz in #649
* Precompute band-filtered station leaderboard totals and rank in SQL with LIMIT by @natemsz in #648
* Apply shared ISK and trade-count floors across baskets, browse, scanner, and trade finder by @natemsz in #647
* Precompute ranked movers from market history and align change feed and watchlist moves by @natemsz in #645

### 🐛 Bug Fixes
* Filter automated changelog-update entries from release notes and /changelog/ by @natemsz in #652
* Apply tradefees broker fee and sales tax in LP Store, beaten orders, and Trade Ideas, and fix numeric Orders tie-break by @natemsz in #646

### Other Changes
* Align robots.txt wildcard allow list with public routes and sitemap by @natemsz in #651
* Precompute volume-confirmed market mover metrics and filter Trends and Market Movers by ISK and trade count by @natemsz in #643

## [v1.0.3.1]

Automated build of EveSynapse v1.0.3.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Build the Android app on GitHub runners and use Gradle 9.9.2 in both jobs by @miko in #644
* Drop the floating title on the footer pages and point source links at Forgejo by @miko in #639

### 🧰 Maintenance & Dependencies
* Share snapshot, pricing, skill, search, cookie and swarm helpers, and value holdings in the appraisal order by @natemsz in #638

### Other Changes
* Add changelog version explorer and consolidated minor view by @natemsz in #642
* Stamp release changelog notes before building binaries by @natemsz in #641
* Add a confirmed delete control for saved fits on My Loadouts by @natemsz in #640
* Bound Muse Wonder reasoning effort and raise its Trade Ideas token cap by @natemsz in #637

## [v1.0.3.0]

Automated build of EveSynapse v1.0.3.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🧰 Maintenance & Dependencies
* Upgrade ranvia.io/go to v0.6.0 by @natemsz in #635
* Share ISK formatting, passkey refusals, token pairs and the snapshot fetch by @natemsz in #630

## [v1.0.2.14]

Automated build of EveSynapse v1.0.2.14. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Refresh Trade Ideas with one ask: the page's, and show a smaller amount of it on home by @miko in #633
* Work out doctrine fit search text and d-scan rows when they are stored, not on each page view by @natemsz in #626

### 🐛 Bug Fixes
* Fix the bugs the cleanup audit found, move render-time work to ingest, and make Customize easier to find and leave by @natemsz in #625

### 🧰 Maintenance & Dependencies
* Hold tests to the project's test rules and cover two swarm gaps by @natemsz in #629
* Import SDE uploads as JSON Lines only and test the JSON Lines parser by @natemsz in #628
* Remove dead code: unused exports and queries, the light theme, and unused CSS by @natemsz in #627

## [v1.0.2.13]

Automated build of EveSynapse v1.0.2.13. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Raise the Trade Ideas module token cap so the answer fits by @miko in #631

## [v1.0.2.12]

Automated build of EveSynapse v1.0.2.12. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Bump version to 1.0.2.12 in internal/app/version.txt by @miko in #623
* Queue the Customize hint one by one behind the notification prompt by @miko in #622

## [v1.0.2.11]

Automated build of EveSynapse v1.0.2.11. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Queue the Customize hint with the notification prompt by @miko in #620

## [v1.0.2.10]

Automated build of EveSynapse v1.0.2.10. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Show the Customize hint to the demo account once per login by @miko in #618

## [v1.0.2.9]

Automated build of EveSynapse v1.0.2.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Show a one-time hint under the Customize button by @natemsz in #616

## [v1.0.2.8]

Automated build of EveSynapse v1.0.2.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Hide add-a-widget notes for modules not on the home by @natemsz in #614

## [v1.0.2.7]

Automated build of EveSynapse v1.0.2.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Read the sweep verification stamp for own-row freshness by @natemsz in #612

## [v1.0.2.6]

Automated build of EveSynapse v1.0.2.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🐛 Bug Fixes
* Give Training Horizon's level pips their own column on wide cards, and document how to define a home widget by @natemsz in #610

## [v1.0.2.5]

Automated build of EveSynapse v1.0.2.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Read drag intent in Customize, add undo and redo, and let the glance band and fleet table grow with their content by @natemsz in #607

### 🐛 Bug Fixes
* Let the Briefing band grow with its alert cards so no card is cut off by @natemsz in #608

## [v1.0.2.4]

Automated build of EveSynapse v1.0.2.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### 🚀 Features
* Show only our own kill values on the home, add four At a Glance figures, and fix core-only presets and empty Trade Ideas tabs by @natemsz in #603
* Add the Doctrine Readiness home widget and the fold behind it by @natemsz in #602
* Store gate camps per system and show them in Radar by @natemsz in #601
* Add the Radar home widget by @natemsz in #600
* Let home widgets have copies, undo a remove, fill gaps and refresh live by @natemsz in #599
* Add the Loyalty Points, Market Movers and Sovereignty home widgets by @natemsz in #598
* Add the Clones and Fatigue, Mail and Contracts home widgets by @natemsz in #597
* Add the Kills and Losses and Ship Replacement home widgets by @natemsz in #596
* Add the Coming Up and Fleets home widgets by @natemsz in #595
* Lay the home out in fixed rows by default, and set widget defaults and presets for the forms by @natemsz in #594
* Give the Briefing a form for each size and two new topics by @natemsz in #593
* Give the market and corporation widgets a form for each size by @natemsz in #592
* Give Industry, Production Lines and Planetary Industry a form for each size by @natemsz in #591
* Give At a Glance, Training Horizon and Fleet Overview a form for each size by @natemsz in #590
* Give Wallet Flow and Profit Pulse a form for each size by @natemsz in #589
* Give home widgets a settings sheet with a character scope by @natemsz in #588
* Build home widgets from kit parts, open them with Expand, and rebuild Net Worth on the kit by @natemsz in #587
* Lay the home grid out from the page's width, with fixed rows on request by @natemsz in #586
* Render one home card alone and size cards by their declared forms by @natemsz in #585
* Declare each home widget once by @natemsz in #584

### 🐛 Bug Fixes
* Pin both At a Glance sparklines as drawn only when they have points by @natemsz in #605
* Bring every home widget back to the live release's functionality, at the size the reader picked by @natemsz in #604

### Other Changes
* Upgrade ranvia.io/go to v0.5.0 by @natemsz in #583
* Align older chip, pill, button, and card corner radii to the radius tokens by @natemsz in #582
* Stretch page containers to full width in mobile view by @natemsz in #581
* Keep character Save buttons on a single line by @natemsz in #580
* Move live highlight bar onto contract cards on narrow screens by @natemsz in #579
* Expand killboard search bar to full width on narrow screens by @natemsz in #578

## [v1.0.2.1]

Automated build of EveSynapse v1.0.2.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, use the [EveSynapse Installer](https://natems.dev/EveSynapse/evesynapse-installer/releases/latest) (recommended) and see the [Installation guide](https://natems.dev/EveSynapse/evesynapse/wiki/Installation).

## What's Changed

### Other Changes
* Backfill changelog through v1.0.2.0 and automate changelog updates on release by @natemsz in #575
* Remove 0.2.0 substring check from TestVersionFileAndFooter by @natemsz in #574
* Remove in-tree installer and point releases and docs at evesynapse-installer by @natemsz in #573
* Merge one account into another and remove the emptied one after 30 days by @natemsz in #572
* Keep table scroll position on card layout swaps and polish asset scope controls by @natemsz in #571
* Give floating Overview KPI and briefing cards full glass backgrounds by @natemsz in #570

## [v1.0.2.0]

Automated build of EveSynapse v1.0.2.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Read factions, schematics, planets and constellations from the static data by @natemsz in #568
* Import static data from CCP's SDE API by @natemsz in #567
* Invite a fleet's pilots from EveSynapse by @natemsz in #564
* Let a fleet ask what signing up takes: nothing, an EVE sign-in or its permissions by @natemsz in #563
* Show a live fleet's pilots as a list with class chips by @natemsz in #562
* Tidy the fleet pages and give demo pilots real portraits by @natemsz in #561
* Give the fleet battle explorer the battle report's hover cards and moment chart by @natemsz in #560
* Draw fleet battles from killmails where no log covers them by @natemsz in #559

### 🐛 Bug Fixes
* Draw chart axis labels at one size however wide the chart is by @natemsz in #566
* Give fleet battle reports built before the explorer one by @natemsz in #558

### Other Changes
* Add interior nebula wallpapers, Starfield-only switch, and UI polish by @natemsz in #569
* Account for re-link-only fleet invite scope in scope tests by @natemsz in #565

## [v1.0.1.9]

Automated build of EveSynapse v1.0.1.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Open fleet battle reports as a zoomable explorer by @natemsz in #557

### 🐛 Bug Fixes
* Keep the community member columns in place when Manage opens by @natemsz in #556

## [v1.0.1.8]

Automated build of EveSynapse v1.0.1.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Rework fleet pages: tabs, dialogs, planner preview, example fleet by @natemsz in #555

### 🧰 Maintenance & Dependencies
* Update dependency ubuntu to v26 by @renovate in #554
* Update Go modules by @renovate in #553

## [v1.0.1.7]

Automated build of EveSynapse v1.0.1.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Polish Fleets: live overview, fleet structure, log upload, menus by @natemsz in #552

## [v1.0.1.6]

Automated build of EveSynapse v1.0.1.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Add Fleets and Communities to the landing page by @natemsz in #550

### 🧰 Maintenance & Dependencies
* Bump version to 1.0.1.6 by @natemsz in #551

## [v1.0.1.5]

Automated build of EveSynapse v1.0.1.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Add a sample wormhole fleet group to the demo by @natemsz in #548
* Add fleet battle reports, points and leaderboards by @natemsz in #547
* Prepare battle logs for merged fleet reports by @natemsz in #546
* Add ship replacement for alliances and communities by @natemsz in #545
* Show live fleet details only to pilots in the fleet by @natemsz in #544
* Add the live fleet view with composition, roles and tags by @natemsz in #543
* Add doctrines for alliances and communities by @natemsz in #541
* Add Fleets with owners, access rules and share links by @natemsz in #540

### 🐛 Bug Fixes
* Fix the bugs left open by the fleet build by @natemsz in #549
* Show the current module count on the landing page by @natemsz in #542

## [v1.0.1.4]

Automated build of EveSynapse v1.0.1.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🐛 Bug Fixes
* Define the font roles in the core stylesheet by @natemsz in #538

### 🧰 Maintenance & Dependencies
* Bump version to 1.0.1.4 by @natemsz in #539

## [v1.0.1.3]

Automated build of EveSynapse v1.0.1.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Add communities and sign-in for pilots without an account by @natemsz in #536
* Resolve owner programme access through one permission check by @natemsz in #532

### 🐛 Bug Fixes
* Keep the killboard restore and retention prune inside the statement timeout by @natemsz in #534
* Wait for all twenty release files before the GitHub copy by @natemsz in #531

### 🧰 Maintenance & Dependencies
* Bump version to 1.0.1.3 by @natemsz in #537
* Move detailed docs to the wiki and add a data flow chart by @natemsz in #535
* Publish releases as eight files with one signed latest.json by @natemsz in #533

## [v1.0.1.2]

Automated build of EveSynapse v1.0.1.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Publish one signed latest.json for every platform by @natemsz in #529
* Load wallpapers and landing media from an asset CDN by @natemsz in #528

### 🧰 Maintenance & Dependencies
* Bump version to 1.0.1.2 by @natemsz in #530

## [v1.0.1.1]

Automated build of EveSynapse v1.0.1.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Wire per-scheme wallpapers into the full and muted tiers by @miko in #523

### 🐛 Bug Fixes
* Remove the per-scheme wallpapers by @natemsz in #527

### 🧰 Maintenance & Dependencies
* Update Ranvia loader to 0.4.3 by @natemsz in #526

## [v1.0.1.0]

Automated build of EveSynapse v1.0.1.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🐛 Bug Fixes
* Keep market sweeps moving through rate limits and restarts by @natemsz in #525

### Other Changes
* Separate nav header colors per scheme and expand color-blind mode coverage by @natemsz in #522

## [v1.0.0.9]

Automated build of EveSynapse v1.0.0.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Merge one account into another and remove the emptied one after 30 days by @natemsz in #517
* Ask before moving a character between accounts or creating an account by @natemsz in #516

### 🐛 Bug Fixes
* Pin the nav menu item weight to the display weight token by @natemsz in #521
* Stop structure and contract item lookups from spending ESI's error budget by @natemsz in #520
* Close outbound connections whose network path went dead by @natemsz in #519
* Center skill level numerals, scheme menu colors, EVE color tags in titles, even overview card type by @natemsz in #518

## [v1.0.0.8]

Automated build of EveSynapse v1.0.0.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Update Ranvia loader to 0.4.2 by @miko in #515

## [v1.0.0.7]

Automated build of EveSynapse v1.0.0.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🐛 Bug Fixes
* Compress responses after the Ranvia guard by @natemsz in #514

## [v1.0.0.6]

Automated build of EveSynapse v1.0.0.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### Other Changes
* remove custom checks in place of Ranvia handled changes by @natemsz in #512

## [v1.0.0.5]

Automated build of EveSynapse v1.0.0.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Update Ranvia loader to v0.4.0 by @miko in #511
* Give every field name the label look; regular field values and scheme-colored titles by @natemsz in #510

## [v1.0.0.4]

Automated build of EveSynapse v1.0.0.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Give each kind of text one look and even out rendering across platforms by @natemsz in #509
* Show the killboard security status as a pill by @miko in #508
* Set row-label th to regular weight by @miko in #507
* Test against the runner's preinstalled PostgreSQL by @miko in #506

## [v1.0.0.3]

Automated build of EveSynapse v1.0.0.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Re-hint Eve Sans Neue and JetBrains Mono for Windows by @miko in #505

## [v1.0.0.2]

Automated build of EveSynapse v1.0.0.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Keep SemiBold for menu, chip, and contract tabs by @miko in #504

## [v1.0.0.1]

Automated build of EveSynapse v1.0.0.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
If this is your first install, download installer and run it.

## What's Changed

### 🚀 Features
* Stop faking font weights and thinning text on macOS by @miko in #503
* Fix fresh installs and RHEL localhost auth in setup.sh by @miko in #502
* Use the body face for numerals in tables by @miko in #501
* Use weight 500 for Synapse Numerals values by @miko in #500
* Use weight 500 for Rajdhani SemiBold text by @miko in #499
* Give the PI planner notes breathing room by @miko in #498
* Use Eve Sans Neue for the map font by @miko in #497
* Serve responsive gallery thumbnails, full size in the modal by @miko in #496
* Teach the self-updater Windows and macOS, and ship those builds by @miko in #495

## [v1.0.0.0]

Automated build of EveSynapse v1.0.0.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Interactive installer: required steps, autodetected values, review table, embedded setup, cross-platform builds by @miko in #494

## [v0.8.8.7]

Automated build of EveSynapse v0.8.8.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* fix/firefox-passkey-qr-fallback by @natemsz in #493

## [v0.8.8.6]

Automated build of EveSynapse v0.8.8.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add interactive installer with spinning bolt and review screen by @miko in #492

### Other Changes
* Use one action for local and QR factor sign-in by @natemsz in #491

## [v0.8.8.5]

Automated build of EveSynapse v0.8.8.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* fix/firefox-passkey-qr-fallback by @natemsz in #489
* Note Ferron in the stack and show the bolt banner on install by @miko in #488
* Rank killboard leaders one board and scope at a time by @miko in #487

## [v0.8.8.4]

Automated build of EveSynapse v0.8.8.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Update Ranvia loader to v0.3.4 by @miko in #486
* Let the gallery ambient glow overflow the stage by @miko in #485

## [v0.8.8.2]

Automated build of EveSynapse v0.8.8.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Replace gallery screenshots and add 23 new stills by @miko in #484
* Update Ranvia loader to v0.3.3 by @miko in #483

## [v0.8.8.1]

Automated build of EveSynapse v0.8.8.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Retry the gallery ambient clip and rebuild the map layers clip by @miko in #482

## [v0.8.8.0]

Automated build of EveSynapse v0.8.8.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Fade the gallery ambient glow out smoothly at its edges by @miko in #481

## [v0.8.7.9]

Automated build of EveSynapse v0.8.7.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Replace the landing schemes video with ten schemes and update the free-to-use wording by @miko in #480

## [v0.8.7.8]

Automated build of EveSynapse v0.8.7.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Send credentials with the web app manifest by @natemsz in #478
* Fix notification links switching the active character and topbar name mismatch by @natemsz in #477

### Other Changes
* Close fitting inspector on outside click and bind crawler cache to claim by @natemsz in #479

## [v0.8.7.7]

Automated build of EveSynapse v0.8.7.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Character: show active title, corp title, and achievement score on pilot card by @natemsz in #476
* Changelog: add the missing sections for v0.8.6.8 through v0.8.7.6 by @miko in #475

## [v0.8.7.6]

Automated build of EveSynapse v0.8.7.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Bot guard: Ranvia loader 0.3.1 by @natemsz in #474
* Brand: bespoke synapse wordmark by @natemsz in #473

## [v0.8.7.5]

Automated build of EveSynapse v0.8.7.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Landing gallery: add the map layers video by @miko in #470

## [v0.8.7.4]

Automated build of EveSynapse v0.8.7.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🧰 Maintenance & Dependencies
* Bot guard: Ranvia loader 0.3.0 by @natemsz in #469

## [v0.8.7.3]

Automated build of EveSynapse v0.8.7.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Share dialog: stabilize top-layer rendering, desktop share, and Samsung controls by @natemsz in #468

## [v0.8.7.2]

Automated build of EveSynapse v0.8.7.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Bot guard: Ranvia through its public Go loader by @natemsz in #467

### Other Changes
* Share dialog: stabilize modal controls and theme pilot cards by @natemsz in #466

## [v0.8.7.1]

Automated build of EveSynapse v0.8.7.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Bot guard: engine hook, verified search crawlers, stable secret by @natemsz in #465
* Share dialog: give the shared card file a plain name with no spaces by @miko in #464
* Changelog: truncate list so its not one large list by @miko in #463

## [v0.8.7.0]

Automated build of EveSynapse v0.8.7.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Share dialog: hand phones a ready image for Copy image and Share by @natemsz in #462

## [v0.8.6.9]

Automated build of EveSynapse v0.8.6.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Changelog page: render CHANGELOG.md at /changelog/ by @miko in #460

### 🐛 Bug Fixes
* Map 3D: follow new kills keeps the kill centred by @natemsz in #461

## [v0.8.6.8]

Automated build of EveSynapse v0.8.6.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Map 3D: turn slowly when left alone by @natemsz in #455
* Map 3D: depth cues, a selection focus, fewer names by @natemsz in #454
* Map 3D: Ansiblex zones as labelled spheres by @natemsz in #453
* Share cards: a large pilot sheet, fit cards in glance tiles, one share dialog by @natemsz in #451
* Changelog: fill in the missing sections for v0.8.3.2 through v0.8.6.7 by @miko in #450
* Kills: Share button copies the kill's link by @natemsz in #449
* Map: copy a route as text for chat; jump stops offer stand-ins by @natemsz in #447
* Release build: keep the published notes on already-published runs by @miko in #446

### 🐛 Bug Fixes
* Map 3D: names move smoothly and hold their places while the view turns by @natemsz in #459
* Map heat layers: ranked scale, a wider ramp, batched drawing by @natemsz in #458
* Map 3D: fade by nearness, gently; keep New Eden in view by @natemsz in #457
* Map 3D: land on the view under reduced motion by @natemsz in #456
* Map: Ansiblex zones shaded in both 2D frames; alliance bridges drawn by @natemsz in #452
* Fitter: the implant solver combines implants across slots by @natemsz in #448

## [v0.8.6.7]

Automated build of EveSynapse v0.8.6.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Fitter: fly a fit inside a doctrine's boosts and a system's effects by @natemsz in #445
* Fitter: modules of one type can load different charges by @natemsz in #444
* Fitting: spool-up DPS and remote repair over time by @natemsz in #442
* Landing gallery: add live kills, live kills in 3D and 3D jump planner videos by @miko in #440

### 🐛 Bug Fixes
* Fitter: load a charge only where it fits by @natemsz in #443

## [v0.8.6.6]

Automated build of EveSynapse v0.8.6.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Workbench stats: glance tiles and section header bands by @natemsz in #439
* Map live kills: hover summaries, stronger arrival rings, and a follow mode by @natemsz in #438

### 🐛 Bug Fixes
* Fitter: model charges in ancillary repairers, boosters and every charge-taking module by @natemsz in #437

## [v0.8.6.5]

Automated build of EveSynapse v0.8.6.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Bump pgx to v5.13.0 and golang.org/x/crypto to v0.59.0 by @miko in #436
* Sov tracker: the kills fought in each contest by @natemsz in #434
* Killboard: search filters and leaderboards by @natemsz in #433
* Map: Live kills layer with a summary card per kill by @natemsz in #432
* Map: 3D view on true star positions with the jump route's range sphere by @natemsz in #431
* Pilot share block, public profile preview, more detailed pilot card by @miko in #430
* Admin analytics: label the unmatched route group as Bot traffic by @miko in #428
* Sov tracker: name the previous holder of a claim taken after a drop by @miko in #427
* Market card: price history sparkline by @miko in #426

### 🐛 Bug Fixes
* Pilot activity: fold every profiled pilot on a kill, and mend the kills profiles missed by @natemsz in #435

## [v0.8.6.4]

Automated build of EveSynapse v0.8.6.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Map mini icon: sit right of the security chip and cover kill, workbench, scan and character system links by @miko in #424
* Map Zones layer: Ansiblex cost zones around an alliance capital by @natemsz in #423

## [v0.8.6.3]

Automated build of EveSynapse v0.8.6.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Summary cards for fits, items, market, organizations, battle reports and sovereignty by @natemsz in #422
* Summary cards for system, region and map pages by @natemsz in #421

## [v0.8.6.2]

Automated build of EveSynapse v0.8.6.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Summary cards for pilot and kill pages by @natemsz in #420
* README: list the guiding principles by @miko in #417
* Map mini icon: small-size constellation beside system names, linking to the map by @miko in #416
* Pilot activity: fold live stream kills into profiles regardless of the backfill switch by @miko in #415
* Landing gallery: sovereignty tracker video by @miko in #414
* CI: run the heavy gates on branch pushes only, not on release tags by @miko in #413

## [v0.8.6.1]

Automated build of EveSynapse v0.8.6.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Sidebar: render the Intel section groups with group glyphs by @miko in #412

## [v0.8.6.0]

Automated build of EveSynapse v0.8.6.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add the sovereignty tracker to Intel and its marks to the map by @natemsz in #411
* Group the Intel section's pages into Killboard, Live intel and Territory by @natemsz in #410

### 🐛 Bug Fixes
* Put the pilot, corporation and alliance pages on the layout framework and read EVE bio markup by @natemsz in #409

## [v0.8.5.0]

Automated build of EveSynapse v0.8.5.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Landing gallery: Market Trends and Market page videos replace their stills by @miko in #407

### 🐛 Bug Fixes
* Keep the landing Tools menu in the viewport, list every public tool on the landing page and in the sitemap, and gate the intel channel list by @natemsz in #408

## [v0.8.4.9]

Automated build of EveSynapse v0.8.4.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Restore missing attacker counts from the daily killmail archives by @natemsz in #406

## [v0.8.4.8]

Automated build of EveSynapse v0.8.4.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Put the logo and wordmark on the share card by @natemsz in #403

### 🐛 Bug Fixes
* Keep the killmail chart labels in their panel and stop the PI planner row overlapping by @natemsz in #405
* Run the kill stats rebuild now instead of after the attacker restore by @natemsz in #404

## [v0.8.4.7]

Automated build of EveSynapse v0.8.4.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Let link-preview fetchers read shared pages and share images by @natemsz in #401

### Other Changes
* Clear gopls hints and apply go fix modernizers by @natemsz in #402

## [v0.8.4.6]

Automated build of EveSynapse v0.8.4.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Release mirror: pin the R2 region, keep built files on re-runs by @miko in #399

### 🐛 Bug Fixes
* PI planner: buy what only full planets supply; readable ice links; reachable colony tools by @natemsz in #400

## [v0.8.4.5]

Automated build of EveSynapse v0.8.4.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Front page site name structured data and share card by @natemsz in #398

### Other Changes
* Comments: eliminate schizophrenic comments for clarity. by @natemsz in #397

## [v0.8.4.4]

Automated build of EveSynapse v0.8.4.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* PI planner: whole-number cuts and confirmed range narrowing in the solver by @natemsz in #396
* PI planner: reliable solver, layout optimizer, pinch zoom, visible buy options by @natemsz in #395

## [v0.8.4.3]

Automated build of EveSynapse v0.8.4.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Release mirror: run when the release exists, install the AWS CLI with sudo by @miko in #394

## [v0.8.4.2]

Automated build of EveSynapse v0.8.4.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Landing gallery: new fitting workbench video, add the PI planner video by @miko in #393

## [v0.8.4.1]

Automated build of EveSynapse v0.8.4.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* PI planner: buy only what the planets cannot make by @natemsz in #392
* PI colony view: surface fixed to the planet, per-type textures, command center jump by @natemsz in #390

### 🐛 Bug Fixes
* PI planner: changed colonies fit without their removed structures; new colonies sized per pilot skill by @natemsz in #391

## [v0.8.4.0]

Automated build of EveSynapse v0.8.4.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* PI planner: colony optimizer, colony view and game templates by @natemsz in #389
* Price at build cost when nothing else can, asterisked by @miko in #388

## [v0.8.3.2]

Automated build of EveSynapse v0.8.3.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Workbench: EFT copy and import as buttons, more phone summary by @natemsz in #387
* Workbench: ask before leaving a fit with unsaved changes by @natemsz in #385
* Killboard: open a lost fitting in the workbench by @natemsz in #384
* Point the release mirror at the releases bucket layout by @miko in #383
* Fitting: fighter abilities, launch report and full fighter damage by @natemsz in #382
* Fill in the missing changelog sections for v0.7.0.6 through v0.8.3.1 by @miko in #381
* Settings: color-blind modes for every scheme by @natemsz in #379

### 🐛 Bug Fixes
* Fitting: targeted modules can be active and overheated by @natemsz in #386
* Demo: keep the theme in the browser by @natemsz in #380

## [v0.8.3.1]

Automated build of EveSynapse v0.8.3.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Search: read misspelled item, system and region names by @natemsz in #378
* Fitting: Compare tab in the item details drawer by @natemsz in #377
* Fitting: fighter speed and propulsion abilities by @natemsz in #375
* Market search lists the best match first by @natemsz in #374
* TRUST_CF_CONNECTING_IP setting for the Cloudflare visitor header by @natemsz in #373
* Admin: memory breakdown bar by @natemsz in #370
* Fitting: distinct module states and in-game click actions by @natemsz in #368

### 🐛 Bug Fixes
* Phone bar: the current section shows a white glyph by @natemsz in #376
* Swarm: one row per instance key; storm builds learned from GitHub by @natemsz in #371
* Watch list: 30-day move falls back to traded history by @natemsz in #367
* Market item page: drop the order book sweep notice by @natemsz in #366

### Other Changes
* Tests: drop TestFittingPhoneViews by @natemsz in #372
* Killboard: bounded alliance board and list backfill reads by @natemsz in #369

## [v0.8.3.0]

Automated build of EveSynapse v0.8.3.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Set a Go memory limit by default and show what memory holds on the admin page by @natemsz in #364
* Read the stored sold-per-day figure in the hub sweep instead of rescanning history by @natemsz in #363
* Sweep each market hub once per ESI window (5 minutes) by @natemsz in #353
* Ship Workbench: command bursts and fleet boosts by @natemsz in #351
* Fit engine: logistics, mining, bombs, doomsdays and active self modules by @natemsz in #350
* Ship Workbench: damage at range chart with target presets by @natemsz in #349

### 🐛 Bug Fixes
* Run the live age tick only while a page shows a live age by @natemsz in #365
* Move a counted kill's ISK when it is priced again by @natemsz in #361
* Count kill stats once through a pending queue and rebuild them from complete rows by @natemsz in #360
* Restore pruned kill attacker rows from ESI, zKillboard as fallback by @natemsz in #359
* Keep kill data two years and prune only kills counted into the stats by @natemsz in #358
* Pills and running text in table cells keep the body face's digits by @natemsz in #357
* Watch list alerts open the watched item's market page by @natemsz in #356
* Orders: tabs and the beaten filter share one toolbar row by @natemsz in #355
* Contract search: highlight at most five new contracts at once by @natemsz in #354
* Market item page: tidy top bar at mid widths, live sweep ages by @natemsz in #352
* Fit engine: propulsion mass and signature, pre-multiply stacking, target and cap limits by @natemsz in #348
* Learn release builds from Forgejo, with the mirror as fallback by @natemsz in #347
* Harden the shared cache: key-certified IDs, signed pulls, bounded membership, probation by @natemsz in #346

### Other Changes
* Drop the killboard indexes no query reads by @natemsz in #362

## [v0.8.2.0]

Automated build of EveSynapse v0.8.2.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Serve the contract search roll catalog as a cached file by @natemsz in #343
* Tidy the fitting workbench: one-line head, compact racks, figure glyphs by @natemsz in #338

### 🐛 Bug Fixes
* Rewire push settings after page swaps; share the live feeds' seen store by @natemsz in #340
* Fix workbench drag, tooltip and state bugs; one kind filter for search and Browse by @natemsz in #339

### Other Changes
* Clarity: plainer punctuation in the README and changelog by @natemsz in #345
* Build the ship render image address in one place by @natemsz in #344
* Take test-only code out of the release binaries by @natemsz in #342
* Drop absence pins and one-off CSS pins from the tests by @natemsz in #341

## [v0.8.1.2]

Automated build of EveSynapse v0.8.1.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add a Browse tab to the workbench and real drop rules for drag by @natemsz in #334
* Show what each fitting edit changes by @natemsz in #332
* Show item details in fitting tooltips, an info drawer and search rows by @natemsz in #331
* Build and test with Go 1.27.4 by @miko in #330
* Fold the public ship page into the item page by @natemsz in #329
* Show item stats on the item page by @natemsz in #328

### 🐛 Bug Fixes
* Limit subsystems to one per kind and refuse hull-restricted modules before they land by @natemsz in #333

## [v0.8.1.1]

Automated build of EveSynapse v0.8.1.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Import attribute display data, units, ship bonuses and variations, and build item sheets by @natemsz in #327
* Keep slow reads out of the contract search, market item and Home renders by @natemsz in #322
* Simulate carrier fighters in the fitting workbench by @natemsz in #318

### 🐛 Bug Fixes
* Make the slot picker's rows add their module by @natemsz in #326
* Keep the swept contract header when a peer supplies the item list by @natemsz in #325
* Ask the image server only for pictures it has and remove unused queries and functions by @natemsz in #323
* Put the kill page's item details link under the ship on phones by @natemsz in #321
* Hold a pending second factor on every route by @natemsz in #320
* Skip structure-only modifiers when computing a ship fit by @natemsz in #319

### Other Changes
* Style and readability audit of copy, comments and docs by @natemsz in #324

## [v0.8.1.0]

Automated build of EveSynapse v0.8.1.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Log the external referrer on entry pages by @miko in #315
* Highlight at most five new kills on the killboard by @natemsz in #312
* Narrow the word space in Eve Sans Neue text by @natemsz in #310
* Add a 192px favicon that reads clearly in a circular crop by @miko in #309

### 🐛 Bug Fixes
* Model ancillary repair paste, the Reactive Armor Hardener, disintegrator spool-up and Breacher pods by @natemsz in #317
* Train every published skill in All V and load all skill dogma for pilots by @natemsz in #316
* Apply hull and skill bonuses to missiles and drone damage skills by @natemsz in #314
* Fix chart labels and leftover type inconsistencies by @natemsz in #313
* Stack the Character and Corporation detail cards on narrow pages by @natemsz in #311

## [v0.8.0.9]

Automated build of EveSynapse v0.8.0.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add an uploaded SDE override on the admin Sync page by @natemsz in #308
* Refresh the killboard's headline and leaders from its live stream by @natemsz in #306
* Recompute true values from cached contract evidence and write only changed rows by @natemsz in #305
* Build releases on GitHub runners and publish to Forgejo by @miko in #304

### 🐛 Bug Fixes
* Fix fitting accuracy for chained modifiers, reactivation delays and group limits by @natemsz in #307

### Other Changes
* Update Node.js to v26 by @renovate in #281
* Update Go modules by @renovate in #280

## [v0.8.0.8]

Automated build of EveSynapse v0.8.0.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Take true-value contract evidence from the stored corpus only by @natemsz in #303
* Sweep hubs on their own lane, share corporation and route fetches, fetch pages conditionally by @natemsz in #302
* Show live contract asks beside unpriced items by @natemsz in #299

### 🐛 Bug Fixes
* Value SRP losses and Foresight hangars at our own prices by @natemsz in #301
* Keep CCP's published prices out of true-value evidence by @natemsz in #300

## [v0.8.0.7]

Automated build of EveSynapse v0.8.0.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Keep the built files even when publishing fails by @miko in #295
* Resume a draft release and retry failed asset uploads by @miko in #293
* Log slow database queries by @natemsz in #289
* Add live feeds for kills, market item pages and public contracts by @miko in #287
* Collapse concurrent identical ESI GETs and cache ETag answers by @miko in #285

### 🐛 Bug Fixes
* Read sovereignty and corporation fields from their 2026-11-01 shapes by @natemsz in #291
* Fix pane padding rules browsers dropped and reuse appraisal sample counts by @natemsz in #290
* Turn off the bot guard on the dev server by @natemsz in #288
* Hide nav-only inspector bars at wide widths by @natemsz in #286
* Theme topbar hairline dividers per color scheme by @natemsz in #284
* Price barter cost and improved originals correctly by @natemsz in #283

### Other Changes
* Read every freshness surface from one cadence table by @natemsz in #292

## [v0.8.0.5]

Automated build of EveSynapse v0.8.0.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Label the killboard columns, widen the asset scope, simplify the top search by @natemsz in #282

## [v0.8.0.4]

Automated build of EveSynapse v0.8.0.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Refine layout headers, topbar character switcher, connected page column, and UI bug fixes by @natemsz in #279

## [v0.8.0.3]

Automated build of EveSynapse v0.8.0.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Use FindCtx for session stores that require a context by @natemsz in #278

## [v0.8.0.2]

Automated build of EveSynapse v0.8.0.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Bot guard: HTML-only fingerprints and sequential ID sweep detection by @natemsz in #276
* Decode and encode app JSON with goccy outside the signing paths by @natemsz in #274
* Generate sqlc against pgx and run queries on the pool by @natemsz in #273
* Store kill details with zstd, read gzip rows by magic bytes by @natemsz in #272
* Serve precompressed brotli for text statics by @natemsz in #271
* docs(changelog): backfill v0.7.1.0 through v0.8.0.0 by @miko in #270
* Serve gzip through klauspost gzhttp at the same level by @natemsz in #269

### 🐛 Bug Fixes
* Fix kill feed backfill timing out every minute by @natemsz in #277

### Other Changes
* Document the pgx, compression, JSON and PostgreSQL changes by @natemsz in #275

## [v0.8.0.1]

Automated build of EveSynapse v0.8.0.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Precompute killboard and contract corpus statistics at ingest by @natemsz in #268
* Redesign character overview cards with ship art, clean location hierarchy, and total SP by @natemsz in #267

### Other Changes
* selfupdate, pidfile: fall back to systemd and proc process detection when pidfile is absent by @natemsz in #266

## [v0.8.0.0]

Automated build of EveSynapse v0.8.0.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Block botnet traffic using protocol and client hint behavioral fingerprinting by @natemsz in #265

## [v0.7.9.8]

Automated build of EveSynapse v0.7.9.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Materialize entity kill involvement lookups to prevent incremental sort planner trap by @natemsz in #264

## [v0.7.9.7]

Automated build of EveSynapse v0.7.9.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add roll sliders with real ranges and meta marks to abyssal search by @natemsz in #263

### Other Changes
* feat/dominion-v3-default-theme by @natemsz in #262

## [v0.7.9.6]

Automated build of EveSynapse v0.7.9.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Optimize ListBlueprintCopyMedianCandidates query plan by @natemsz in #261

## [v0.7.9.5]

Automated build of EveSynapse v0.7.9.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Refine Minmatar v3 borders and panel tones by @natemsz in #260

## [v0.7.9.4]

Automated build of EveSynapse v0.7.9.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Fix market tests for net-of-fees margins and sessionless contexts by @miko in #258
* Use klauspost/compress for gzip by @miko in #256
* Add v3 Minmatar theme, remove demo briefing cards, and make notification cards swipeable by @miko in #255
* Show market spreads net of broker fees and sales tax by @miko in #254
* Retry the AWS CLI download in the release mirror job by @miko in #253

### Other Changes
* Pin market scanner tests and harden sqlc freshness gate by @natemsz in #259
* Block automated AI scrapers and update robots.txt by @natemsz in #257

## [v0.7.9.3]

Automated build of EveSynapse v0.7.9.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Fix recent kills showing pricing and link kill items to the market by @miko in #252
* Read table data at --fs-sm, keeping pills and loadout chips at their size by @miko in #236

## [v0.7.9.2]

Automated build of EveSynapse v0.7.9.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Smooth the market history chart and add area fill and 7-day average by @miko in #250
* Hold shared core surfaces and recent kills in memory and serve from RAM by @natemsz in #249

### Other Changes
* Document LOW_RAM_MODE in README and .env.example by @natemsz in #251

## [v0.7.9.1]

Automated build of EveSynapse v0.7.9.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Hold market stat pack in memory and serve from RAM by @natemsz in #248
* Read killboard listings and stats from zKillboard live instead of the local involvement table by @miko in #245
* Build the search index at worker startup and keep it resident by @miko in #244

### Other Changes
* Use the partial entity indexes on kill reads and index kill ingest time by @natemsz in #247

## [v0.7.9.0]

Automated build of EveSynapse v0.7.9.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Backfill kill history only for registered users by @miko in #241
* Keep full kill details for one year, then metadata only by @miko in #240

### Other Changes
* Replace adjusted price card on market item page with house appraisal value by @natemsz in #243
* Use native .l-seg security tabs and right-hand watchlist inspector on market item page by @natemsz in #242

## [v0.7.8.9]

Automated build of EveSynapse v0.7.8.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add LOW_RAM_MODE flag and document every env var in .env.example by @miko in #237

### Other Changes
* Tune scheme text neutrals, secondary highlights, and panel surface contrast by @natemsz in #239
* Lay out the market item details page in a responsive 3-tier grid with order book filtering by @natemsz in #238

## [v0.7.8.8]

Automated build of EveSynapse v0.7.8.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Add the owner's screenshots to the landing page gallery by @miko in #235
* Store demo pilot records in the envelope the pilot page reads and seed pilot activity profiles by @miko in #234
* List the shipped features the landing page was missing by @miko in #233
* Let long API strings wrap inside the settings card by @miko in #232
* Show the entity's record in the killmail page tiles, with an all-time and 30-day scope swap by @miko in #231
* Add a prepared runner image with the release tools preinstalled by @miko in #230

## [v0.7.8.7]

Automated build of EveSynapse v0.7.8.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Walk pre-permanence pilot profiles once more to restore their pruned involvement by @miko in #229
* Show profile-backed pilots their all-time solo kills and ISK destroyed by @miko in #228

## [v0.7.8.6]

Automated build of EveSynapse v0.7.8.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Keep priced kill values credited permanently through a slim involvement record by @miko in #227
* Park the fitting module search below the sub-nav when it sticks by @miko in #226

## [v0.7.8.5]

Automated build of EveSynapse v0.7.8.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Page the killmail pages past their first 50 rows by @miko in #225
* Store kills past the retention cutoff in post-prune shape at ingest by @miko in #224
* Lay out icon suggestion rows with a gap and text centered on the icon by @miko in #223

## [v0.7.8.4]

Automated build of EveSynapse v0.7.8.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Show scoped stats on character, corporation and alliance killboards by @miko in #222
* Resolve killboard entity names when a board or kill page is viewed by @miko in #221
* Set the chip and chip on font size to the 2xs step by @miko in #220
* Remove two stray closing braces from style.css by @miko in #219

## [v0.7.8.2]

Automated build of EveSynapse v0.7.8.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Serve search from an in-memory index by @miko in #218
* Add a name search to the killboard by @miko in #217
* Backfill pilot and corporation kill history from zKillboard into the kills store by @miko in #216
* Replace the industry glyph with a mallet and anvil by @miko in #215
* Draw the rail nav icons from the shared glyph sprite by @miko in #214

## [v0.7.8.1]

Automated build of EveSynapse v0.7.8.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Gives admin page notes the prose treatment and moves the admin pages into the prose sweep by @miko in #213
* Shows the victim and the final blow pilot with their portraits and organisations in killboard rows by @miko in #212
* Adds a killboard link to corporation and alliance profiles by @miko in #211
* Always shows the item quantity in the Assets inspector by @miko in #209
* Replaces the map, intel, install and sign out nav glyphs with cleaner drawings by @miko in #208
* Sets pill tabs to the 2xs type size by @miko in #207
* Marks the admin pages intro and explainer lines as prose by @miko in #206

## [v0.7.7.7]

Automated build of EveSynapse v0.7.7.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Gives the Ship Workbench a state-aware head: doors only until a ship is picked, fit details folded behind the toggle at every width by @miko in #205
* Marks explanatory blocks as prose across the site and sets open prose in Rajdhani Medium by @miko in #204
* Loads admin.css on the ESI Details tab, grids its per-family section, and moves the Admin tabs to the shared sub-nav bar by @miko in #203
* Give prose a readable treatment and mark it on the Appraisal, Intel Channels and Swarm Cache pages by @miko in #202

## [v0.7.7.6]

Automated build of EveSynapse v0.7.7.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Batches the swarm history apply onto the existing unnest upsert by @miko in #201

## [v0.7.7.5]

Automated build of EveSynapse v0.7.7.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Applies the demo seed daily price drift to holdings instead of net worth by @miko in #200
* Swaps the hot decode sites in internal/app to goccy/go-json by @miko in #199
* Swaps the ESI client's JSON codec to goccy/go-json by @miko in #198
* Adds the Admin ESI Details tab with the right-now strip, worker backlog tiles, and the per-family ESI section by @miko in #197
* Reads CCP's per-route health from /meta/status into the ESI status verdicts by @miko in #196
* Pins the ESI compatibility date on every client request by @miko in #195

## [v0.7.7.4]

Automated build of EveSynapse v0.7.7.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Refreshes the Tranquility status snapshot on its own minute ticker, off the worker cycle by @miko in #194
* Add battle reports to the demo account seed by @miko in #193
* Adds EVE Online status and service health links to the data freshness modal by @miko in #192

## [v0.7.7.3]

Automated build of EveSynapse v0.7.7.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Fills the demo account with realistic data across pages by @natemsz in #191

## [v0.7.7.2]

Automated build of EveSynapse v0.7.7.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Moves card, form, KPI and picker layout fixes into the shared layer by @natemsz in #190

## [v0.7.7.1]

Automated build of EveSynapse v0.7.7.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Slims the README to the project description, the AI disclosure, and the internals by @miko in #188
* Breaks the Swarm Cache trust section into paragraphs by @miko in #187

### 🐛 Bug Fixes
* Fixes My Loadouts source filters and layout on phones and narrow widths by @natemsz in #189

## [v0.7.7.0]

Automated build of EveSynapse v0.7.7.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Rebuilds My Orders and My Contracts from the new mockups and adds Corporation Contracts by @natemsz in #184
* Reads battle reports from game logs: upload, paste and Axon by @natemsz in #183

### 🐛 Bug Fixes
* Keeps the test harness and embedded Postgres out of the release binary by @natemsz in #185
* Closes the tab bypass in redirect checks and drops dead code by @natemsz in #182
* Folds the sub-nav's tabs into More after a page swap by @natemsz in #181

### Other Changes
* Maps the app's layers, modules and their dependencies in the README by @natemsz in #186

## [v0.7.6.3]

Automated build of EveSynapse v0.7.6.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Completes region sweeps at the end of a shrinking book by @natemsz in #180

## [v0.7.6.2]

Automated build of EveSynapse v0.7.6.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Adds battle reports from Axon's game log fights by @natemsz in #179

## [v0.7.6.1]

Automated build of EveSynapse v0.7.6.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Rebuilds the phone menu as drill-down screens and polishes phone layouts by @natemsz in #178

### 🐛 Bug Fixes
* Reads bulk ESI pages over parallel connections, backs off failed region sweeps and shrinks the page window after a failure by @natemsz in #176

## [v0.7.6.0]

Automated build of EveSynapse v0.7.6.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Stores basket figures where basket values are written by @natemsz in #175
* Marks which blueprints can be built now, for one character or the whole account by @natemsz in #174
* Stores each item's 30-day price line at sweep time and shows it as a hover on listed prices by @natemsz in #173
* Restores legible type sizes, sets UI labels in Rajdhani and puts consoles on the panel glass by @natemsz in #171
* Moves the Map onto the layout framework and removes the overflow clip by @natemsz in #170
* Moves the Tools category onto the layout framework by @natemsz in #167

## [v0.7.5.1]

Automated build of EveSynapse v0.7.5.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Re-stamps the swept font sizes onto the current type scale by @natemsz in #169
* Adds a Repository section naming the main home and the mirrors by @miko in #168

## [v0.7.5.0]

Automated build of EveSynapse v0.7.5.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Moves the Fitting category onto the layout framework by @natemsz in #166
* Moves the Intel category onto the layout framework with a design pass and one reading face by @natemsz in #165
* Raises the page container's opacity so consoles read as part of the page by @natemsz in #164
* Aligns the Item details button right on the market item page by @natemsz in #163
* Holds the briefing decks to one row with an animated pager by @natemsz in #162
* Builds the Spread Scanner from its new mockups by @natemsz in #161
* Moves the Corporation category onto the layout framework, mirroring the Pilot pages by @natemsz in #160
* Sizes inspector amounts relative to their tile and extends the type-scale sweep to the framework sheets by @natemsz in #159
* Brightens the Specialized specs tabs on Contracts by @natemsz in #158
* Raises the small end of the type scale by @natemsz in #157

## [v0.7.4.0]

Automated build of EveSynapse v0.7.4.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Sets the footer in Eve Sans Neue and names Fenris Creations in the legal line by @miko in #156
* Closes the loose ends: bounded Blueprints read, small-account briefing collapse, wallet ranges, and the type scale by @natemsz in #155
* Moves the Market category onto the layout framework, with LP Store, Trends and Baskets built from their mockups by @natemsz in #154
* Builds PI Planner from its mockup and moves the Build Planner onto the framework, closing out Industry by @natemsz in #153
* Adds Copy for EVE and the finish time to Skill Plans, and closes out the Pilots category by @natemsz in #152
* Builds Wallet from its mockup by @natemsz in #151
* Builds Killmails from its mockup and moves the kill page onto the framework by @natemsz in #150

## [v0.7.3.22]

Automated build of EveSynapse v0.7.3.22. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Builds Blueprints from its mockup: product-group directory, library tiles, kind filters, and a blueprint inspector by @natemsz in #148
* Builds Contacts' mockup additions by @natemsz in #147
* Builds Calendar's mockup additions and moves the op pages onto the framework by @natemsz in #146
* Builds Mail's mockup additions and moves Compose onto the framework by @natemsz in #145
* Rebuilds My Colonies from its mockup and brings Mining Ledger to main by @natemsz in #144
* Rebuilds Mining Ledger from its mockup on the layout framework by @natemsz in #142
* Rebuilds My Jobs from its mockup on the layout framework by @natemsz in #141

### Other Changes
* Anchors the demo seed idempotency check to one captured time by @miko in #149
* Replaces the Saira Semi Condensed UI face with Eve Sans Neue by @miko in #143
* Moves the sub-nav bar into the page shell, spans it the full width beside the sidebar, and holds it in place during swaps by @miko in #140

## [v0.7.3.21]

Automated build of EveSynapse v0.7.3.21. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Moves Blueprints onto the layout framework by @natemsz in #139
* Moves Contacts onto the layout framework by @natemsz in #138
* Moves Calendar onto the layout framework with the month beside its events by @natemsz in #137
* Moves Mail onto the layout framework as mailboxes, list and reader by @natemsz in #136
* Moves Wallet onto the layout framework with the ledgers behind a segmented switch by @natemsz in #134
* Moves Killmails onto the layout framework and lets a column title table cards by @natemsz in #132
* Moves Skill Plans onto the layout framework and adds the training timeline by @natemsz in #131
* Adds the layout framework and moves Assets and the Character overview onto it by @natemsz in #130

### 🐛 Bug Fixes
* Rewrites em dashes out of prose copy and fixes the extractor count verb by @natemsz in #129

### Other Changes
* Reads Killmails values from the killboard stored prices by @miko in #135
* Prices kills only with EveSynapse's own appraisal by @miko in #133

## [v0.7.3.19]

Automated build of EveSynapse v0.7.3.19. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Provisions the database a dev .env names and unexpires the postgres account by @miko in #128

## [v0.7.3.18]

Automated build of EveSynapse v0.7.3.18. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Takes the home widget tables off the shared scroll-table treatment: no pinned first column and no filled headers by @miko in #126
* Gives setup.sh --build and --build-dev modes, ships it on the releases of all three forges, and points the install docs at it by @miko in #125
* Adds the contribution rules to the AI use disclosure by @miko in #124
* Refreshes the README for the current app by @miko in #119

## [v0.7.3.17]

Automated build of EveSynapse v0.7.3.17. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Lets long skill names truncate in their cell so the name, the mastered tag and the level pips stop overlapping by @miko in #123
* Paints the pinned first column of scrollable tables so columns scrolling under it stop showing through by @miko in #122

## [v0.7.3.16]

Automated build of EveSynapse v0.7.3.16. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Keeps the console panes usable in the tablet band and keeps the assets view in place when a ship or stack opens by @miko in #121

## [v0.7.3.15]

Automated build of EveSynapse v0.7.3.15. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Lands character surface switches at the top of the sheet window by @miko in #120
* Keeps Assets selections in place and routes matrix row clicks through the name link by @miko in #118

## [v0.7.3.14]

Automated build of EveSynapse v0.7.3.14. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🐛 Bug Fixes
* Wires Assets matrix row clicks on load and on content swaps by @natemsz in #117
* Keeps the Customize resize preview faithful to the saved home by @natemsz in #116

### Other Changes
* Unifies the skill level squares, lands Assets place switches at the top, caps the station directory by @miko in #115
* Puts the briefing first in the default home layout by @miko in #114

## [v0.7.3.13]

Automated build of EveSynapse v0.7.3.13. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### 🚀 Features
* Serves per-playstyle default home layouts by @natemsz in #113

## [v0.7.3.12]

Automated build of EveSynapse v0.7.3.12. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* On phones, Assets and the character sheet show their directory first and the picked place or skill group alone by @miko in #112

## [v0.7.3.11]

Automated build of EveSynapse v0.7.3.11. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Home resize: the grip frame starts over the module it resizes by @miko in #111

## [v0.7.3.10]

Automated build of EveSynapse v0.7.3.10. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Gives three column pages a shared console class by @miko in #110

## [v0.7.3.9]

Automated build of EveSynapse v0.7.3.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Pads the character console inside its border by @miko in #109

## [v0.7.3.8]

Automated build of EveSynapse v0.7.3.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Gives the character sheet console the frosted glass pane the Assets console uses by @miko in #108

## [v0.7.3.7]

Automated build of EveSynapse v0.7.3.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Moves the gate camp watched systems behind a button and modal, trims the undercut digest row to its frequency dropdown, and stacks the notification rows cleanly on phones by @miko in #107

## [v0.7.3.6]

Automated build of EveSynapse v0.7.3.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Pins the mid-view inspector sheets to the screen, gives the Assets matrix readable columns, and makes the character scope selector apply live by @miko in #106

## [v0.7.3.5]

Automated build of EveSynapse v0.7.3.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Polishes the character sheet and Assets headers, spacing, and controls by @miko in #105

## [v0.7.3.4]

Automated build of EveSynapse v0.7.3.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Keeps the table fill on the header row only by @miko in #104
* Removes the hard offset text shadows by @miko in #103

## [v0.7.3.3]

Automated build of EveSynapse v0.7.3.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Paints the remaining surfaces with the shared theme fills, drops the redundant page wrappers and lets muted scheme glass read through by @miko in #101

## [v0.7.3.2]

Automated build of EveSynapse v0.7.3.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Size home modules inside their floor and ceiling, and backfill the grid by @natemsz in #100

## [v0.7.3.1]

Automated build of EveSynapse v0.7.3.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Fixes broken item icons for skins and blueprints by @miko in #99
* Compact Assets entries and remove singleton and location flag displays by @miko in #98
* Sub-category tabs take the category tab font; Assets head sits tighter to its console by @miko in #97
* Keeps the character scope panel open while the selection is edited by @miko in #96
* Sizes the trained banner to its content by @miko in #95
* Gives the Assets console shell and inspector sheet the site established glass fill by @miko in #94
* Paints the Overview cards, strips and inspector sheet with the site established fills by @miko in #93
* Assets: two-pane console with an overlay inspector at middle widths by @miko in #92
* Gives the Pilot Overview a middle-width layout by @miko in #91
* Links the footer name to the Forgejo organization and the version to its release, drops the commit segment, and prints the binary hash in full by @miko in #90
* Pins blueprint category labels during horizontal table scroll by @miko in #89
* Centers filter chip labels vertically in their pills by @miko in #88
* Adds the Intel watch home widget and the watched systems modal by @miko in #84
* Pins blueprints as production lines and adds the Production Lines home widget by @miko in #83
* Gives every notification kind its own notification and briefing card switches by @natemsz in #81
* Adds a Competition column to My Orders from station heat by @miko in #76
* Links take the theme's secondary tone, one shade lighter on highlight and on the card titles by @miko in #74
* Update https://code.forgejo.org/forgejo/upload-artifact action to v5 by @renovate in #69

## [v0.7.3.0]

Automated build of EveSynapse v0.7.3.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Redesigns the Pilot Overview as a three-pane workspace by @miko in #87
* Shows the running build's commit and binary hash in the footer by @miko in #86
* Rebuilds the Assets page as a three-pane matrix by @miko in #85
* Add the Profit pulse home widget by @miko in #82
* Marks beaten orders inline in the Open orders table by @miko in #79
* Adds a sell list to the appraisal tool, priced to undercut the cheapest sale order by @miko in #78
* Re-anchors the fit tooltip onto the swapped workbench's real slot positions by @miko in #77
* The updater check reads out the mirror with the forges by @miko in #59
* Opens the rail Settings menu upward and gives the phone sheet the settings sections by @miko in #56
* Filters long tables live as you type by @miko in #55

## [v0.7.2.2]

Automated build of EveSynapse v0.7.2.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Installs Node in the Android workflow so its actions can run by @miko in #73
* Migrate Renovate config by @renovate in #72
* Update module github.com/fergusstrange/embedded-postgres to v2 by @renovate in #70
* Update https://code.forgejo.org/forgejo/download-artifact action to v7 by @renovate in #68
* Update Gradle to v9 by @renovate in #67
* Update Go modules by @renovate in #62

## [v0.7.2.1]

Automated build of EveSynapse v0.7.2.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Titles the waterfall in plain English by @miko in #54
* Paints the waterfall gross bar in the theme ink, clear of the recycled slate by @miko in #53
* Paints pinned first table cells with the solid panel by @miko in #52
* Mutes the home Industry and Market widget empty states and links each to its next step by @miko in #51
* Shows the Not explained breakdown as a tooltip instead of an expander by @miko in #50
* Scopes the profit plot height to plot SVGs so figure info tips keep their size by @miko in #49
* Keeps the reader's place when a link only changes the page's own query by @miko in #48
* Draws the info glyph as a filled chip with the italic i in negative space by @miko in #47
* Pins a chart tooltip on a plain tap so tapping off the chart dismisses it by @miko in #46
* Replaces the swap crossfade with a live height glide and staggered draw-in by @miko in #45

## [v0.7.2.0]

Automated build of EveSynapse v0.7.2.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Rebuilds the Profit page around realized profit, capital flow and coverage by @miko in #44

## [v0.7.1.2]

Automated build of EveSynapse v0.7.1.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Labels the Profit charts, adds a day and week breakdown, and rebuilds the demo profit data by @miko in #43
* Puts the briefing dismiss control in the card head beside the alert count by @miko in #42
* Sizes briefing decks by the decks that fit a row at every module width by @miko in #41
* Adds the category header to rail flyouts and keeps group rules from collapsing by @miko in #40
* Pools the theme accent as a glow at the base of the KPI and briefing cards by @miko in #39

## [v0.7.1.1]

Automated build of EveSynapse v0.7.1.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Time-boxes contract appraisal and keeps it off long region sweeps by @miko in #38
* Hides the briefing module while nothing applies by @miko in #37
* Raises the dark theme danger tone to a readable contrast by @miko in #36
* Names each rail flyout with its category and keeps one overlay at a time by @miko in #35
* Moves the LP requirement total into the item tooltip and marks quantities with an x by @miko in #33
* Draws a stepped guide line along the market category tree by @miko in #32
* Keeps Market as one sidebar section with grouped subcategories and group icons by @miko in #31
* Pools the theme accent as a glow at the base of the KPI and briefing cards by @miko in #30
* Renders ISK figures in the house money format on the home KPIs and fleet table by @miko in #29
* Publishes the GitHub release from GitHub Actions instead of the Forgejo pipeline by @miko in #28

## [v0.7.1.0]

Automated build of EveSynapse v0.7.1.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed

### Other Changes
* Reorganizes the market navigation, fixes the demo profit charts and the LP store table by @miko in #27

## [v0.7.0.10]

Automated build of EveSynapse v0.7.0.10. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* The updater walks its sources in the order EVESYNAPSE_UPDATE_PROVIDER lists them and says which sources it checked; with nothing set it walks GitHub, GitLab and Forgejo
### Other Changes
* The release workflow creates the GitHub and GitLab releases from the same build, so every forge carries the same release
* The README and the env example document the updater's provider order

## [v0.7.0.9]

Automated build of EveSynapse v0.7.0.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Briefing card text gets the full row on phones
* The check gates and the release gate run on GitHub runners, and the release tag is signed with the release key before publishing

## [v0.7.0.8]

Automated build of EveSynapse v0.7.0.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Profit charts: a running total by character, fees with their share of the take, and a cost of goods sold chart
* The updater reads the project's own Forgejo first: with no source named it walks Forgejo, GitLab and GitHub and takes the newest genuine release, with the CDN mirror as the last resort, and EVESYNAPSE_UPDATE_PROVIDER can name one or more sources to walk in order
### Other Changes
* Your-orders pages show only the page's item, or a basket's items on basket pages
* The landing page's section headlines carry the ember gradient again
* The project's code, CI and releases live on its own Forgejo at natems.dev; signed releases publish there and mirror to the CDN

## [v0.7.0.7]

Automated build of EveSynapse v0.7.0.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* The sidebar ESI status button is themed, its dot pings like the ESI pill, the freshness modal drops the Intel row, and the status tooltip is worded by state

## [v0.7.0.6]

Automated build of EveSynapse v0.7.0.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add an ESI status dot to the sidebar with a data freshness modal
* Give the basket page the real item editor instead of a text box, with an Add button for similar items
* Show each basket's 1-day and 7-day change on the basket list
* Add hover sparklines to watchlist averages, with a visualizations switch
* Seed a foldable trading history for the demo, its profit ledger folded at seed time
### Other Changes
* Split the market nav bucket into Browse, Find Trades, Baskets & Restock, and LP & Contracts groups
* Add API and Security jump links to the sidebar Settings menu
* Give the LP store filters the boxed panel treatment the contracts search uses
* Give the wallet balance the same card padding as the sections below it
* Give every notification kind flyout wording so no badge row renders as a bare count
* Move chart line, dot, band and legend colors onto the theme tokens
* Set nav menu items in Rajdhani Medium, capitals only on group labels
* Set market tree type to 0.8rem and widen the browse sidebar
* Add the missing market category glyphs
* Fix basket edit and builder going dead after in-app navigation
* Intel reader fixes from synthetic reports, and the tagger runtime

## [v0.7.0.5]

Automated build of EveSynapse v0.7.0.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add market groups to the basket editor search with bulk add
* Replace the profit owner pills with the searchable character picker
* Profit fallbacks: LP drops that mixed two offers are solved by the LP store payment, a job's output can be tied to an open sell order, and the blueprint page shows the item lost on killmails
* Count invention and contract sales in profit per blueprint: the SDE import keeps invention rows, inventions consume their datacores and charge their T2 blueprint's runs, and completed item exchange contracts take their items out of stock at their share of the price
### Other Changes
* Profit page: charts two to a row on wide screens, the site's chart tip and axis labels on every chart, and an income donut beside the activity table
* Fold briefing decks at the midpoint with one painted card per deck
* Market tree: a type ladder, a working indent and a branches-first order
* Set dropdown menu items in Rajdhani Regular at 0.03em letter spacing
* Check for SDE updates daily instead of weekly

## [v0.7.0.4]

Automated build of EveSynapse v0.7.0.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Drop the stale fresh-assertion flag from the API key creation form by @natemsz in https://github.com/natemsz/evesynapse/pull/821
### Other Changes
* Profit charts polish: LP income in the activity list, a margin line that shows covered sales, phone heights by @natemsz in https://github.com/natemsz/evesynapse/pull/822

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.7.0.3...v0.7.0.4

## [v0.7.0.3]

Automated build of EveSynapse v0.7.0.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add the order book chart set behind the book_depth visualization switch by @natemsz in https://github.com/natemsz/evesynapse/pull/817
### Other Changes
* Profit per blueprint: realized, at the time, and at today's prices by @natemsz in https://github.com/natemsz/evesynapse/pull/814
* Profit from LP stores: inferred purchases with confidence tiers, LP income and net LP beside ISK by @natemsz in https://github.com/natemsz/evesynapse/pull/816
* Profit page charts: daily net, activity split, fees, per character, rolling margin by @natemsz in https://github.com/natemsz/evesynapse/pull/818
* Intel reader: stop reading scouts' words as pilots by @natemsz in https://github.com/natemsz/evesynapse/pull/819

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.7.0.2...v0.7.0.3

## [v0.7.0.2]

Automated build of EveSynapse v0.7.0.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Market browser opens on the tree alone, unfolds categories in place, sorts by column header by @natemsz in https://github.com/natemsz/evesynapse/pull/803
* Baskets build and edit in place without a page load by @natemsz in https://github.com/natemsz/evesynapse/pull/805
* Notification links view without switching the acting character; briefing stacks with dismissals by @natemsz in https://github.com/natemsz/evesynapse/pull/795
* Market category glyphs for Blueprints, Skills and Trade Goods by @natemsz in https://github.com/natemsz/evesynapse/pull/810
* LP store: range filters, find-stores by item, coloured ISK per LP, CSV/JSON exports by @natemsz in https://github.com/natemsz/evesynapse/pull/809
* Watch list search finds baskets; a basket can be watched as a whole by @natemsz in https://github.com/natemsz/evesynapse/pull/808
* Price history chart layers, ranges and visualization switches by @natemsz in https://github.com/natemsz/evesynapse/pull/812
### 🐛 Bug Fixes
* Landing notices clear the fixed header; footer links to Service Health by @natemsz in https://github.com/natemsz/evesynapse/pull/804
* API key creation no longer asks for a fresh security-key assertion by @natemsz in https://github.com/natemsz/evesynapse/pull/807
* Solid heading text; gradient text only on the landing hero by @natemsz in https://github.com/natemsz/evesynapse/pull/811
### Other Changes
* Profit per item: pooled trading P&L with paired tax, tied broker fees and typed gaps by @natemsz in https://github.com/natemsz/evesynapse/pull/813

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.7.0.1...v0.7.0.2

## [v0.7.0.1]

Automated build of EveSynapse v0.7.0.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
## [v0.6.1.9]

Automated build of EveSynapse v0.6.1.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
## [v0.6.1.8]

Automated build of EveSynapse v0.6.1.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Stops the abyssal scoring pass on shutdown instead of logging every item by @natemsz in https://github.com/natemsz/evesynapse/pull/783

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.6...v0.6.1.8
## [v0.6.1.7]

Automated build of EveSynapse v0.6.1.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Ship Advanced Market Tools, the market API, admin notifications, and the service status summary at 0.7.0.1 by @natemsz in https://github.com/natemsz/evesynapse/pull/801
* Stores the market stat pack on each region stat row by @natemsz in https://github.com/natemsz/evesynapse/pull/788
* Adds a public service status summary at /status.json by @natemsz in https://github.com/natemsz/evesynapse/pull/798
* Admin global notices with sanitized posts and rate-limited publishing by @natemsz in https://github.com/natemsz/evesynapse/pull/800
### 🧰 Maintenance & Dependencies
* Bumps version to 0.7.0.0 by @natemsz in https://github.com/natemsz/evesynapse/pull/796

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.9...v0.7.0.1
* Make nav group labels read as headings in nav menus by @natemsz in https://github.com/natemsz/evesynapse/pull/786
### Other Changes
* Reads a system typed into a local list as the system, and files an Axon paste as the pilot at the keyboard by @natemsz in https://github.com/natemsz/evesynapse/pull/785
* Search: names resolve as you stop typing, Enter opens every kind of result with filters by @natemsz in https://github.com/natemsz/evesynapse/pull/787

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.8...v0.6.1.9
* Add swipe stepping to the landing gallery by @natemsz in https://github.com/natemsz/evesynapse/pull/768
* Sizes nav glyphs in rem with explicit dimensions and shortens the swap transition by @natemsz in https://github.com/natemsz/evesynapse/pull/774
* Bakes the muted backdrop grade into muted twins of the wallpaper tiers by @natemsz in https://github.com/natemsz/evesynapse/pull/775
### Other Changes
* Settles a 403 on a contract exit probe instead of asking again every cycle by @natemsz in https://github.com/natemsz/evesynapse/pull/769
* Settles 403 and 422 as dead in the shared market fetch classifier by @natemsz in https://github.com/natemsz/evesynapse/pull/770
* Splits a rejected corp asset-names batch down to the bad item by @natemsz in https://github.com/natemsz/evesynapse/pull/771
* Keeps character and type name misses across restarts by @natemsz in https://github.com/natemsz/evesynapse/pull/772
* Moves the host sampler's disk read into a Linux and macOS file so the app builds on Windows by @natemsz in https://github.com/natemsz/evesynapse/pull/773
* Stamps the intel token test's chat lines with the current time by @natemsz in https://github.com/natemsz/evesynapse/pull/781
* Reuses the Forge liquid-core ranking for an hour by @natemsz in https://github.com/natemsz/evesynapse/pull/777
* Asks each side of an entity's killboard for its own page through its own index by @natemsz in https://github.com/natemsz/evesynapse/pull/778
* Has the urgent drain serve only history wants from a page open now by @natemsz in https://github.com/natemsz/evesynapse/pull/779
* Refetches market history once ESI has published a new day by @natemsz in https://github.com/natemsz/evesynapse/pull/780

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.5...v0.6.1.7

## [v0.6.1.5]

Automated build of EveSynapse v0.6.1.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Give the two factor page a centered prompt layout by @natemsz in https://github.com/natemsz/evesynapse/pull/765
### 🐛 Bug Fixes
* Settle bids for no longer public contracts as dead by @natemsz in https://github.com/natemsz/evesynapse/pull/764
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.4...v0.6.1.5

## [v0.6.1.4]

Automated build of EveSynapse v0.6.1.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fail shut when the second-factor arming reads fail by @natemsz in https://github.com/natemsz/evesynapse/pull/762
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.3...v0.6.1.4

## [v0.6.1.3]

Automated build of EveSynapse v0.6.1.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).
## [v0.6.1.2]

Automated build of EveSynapse v0.6.1.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add the landing gallery by @natemsz in https://github.com/natemsz/evesynapse/pull/758
### 🐛 Bug Fixes
* Fix the briefing filter spacing on narrow screens by @natemsz in https://github.com/natemsz/evesynapse/pull/759

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.2...v0.6.1.3
* Moves the Sync page into the Admin page as a tab by @natemsz in https://github.com/natemsz/evesynapse/pull/755
* Add WebAuthn two-factor authentication by @natemsz in https://github.com/natemsz/evesynapse/pull/757
### 🐛 Bug Fixes
* Fix the market history freshness read in admin analytics by @natemsz in https://github.com/natemsz/evesynapse/pull/756

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.1...v0.6.1.2
* Add the admin analytics page by @natemsz in https://github.com/natemsz/evesynapse/pull/753
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.1.0...v0.6.1.1

## [v0.6.1.0]

Automated build of EveSynapse v0.6.1.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Axon site panel: window controls in the site's top bar, in the active theme by @natemsz in https://github.com/natemsz/evesynapse/pull/751

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.9...v0.6.1.0

## [v0.6.0.9]

Automated build of EveSynapse v0.6.0.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Workbench map: zoom to the open thread, improved projection, every thread marked by @natemsz in https://github.com/natemsz/evesynapse/pull/747
* Return to the page asked for after sign-in by @natemsz in https://github.com/natemsz/evesynapse/pull/748
* Axon intel API: threads, feed, and report breakdown for Axon's own windows by @natemsz in https://github.com/natemsz/evesynapse/pull/749

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.8...v0.6.0.9

## [v0.6.0.8]

Automated build of EveSynapse v0.6.0.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Re-wire the intel workbench on swapped-in pages by @natemsz in https://github.com/natemsz/evesynapse/pull/745
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.7...v0.6.0.8

## [v0.6.0.7]

Automated build of EveSynapse v0.6.0.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.6...v0.6.0.7

## [v0.6.0.6]

Automated build of EveSynapse v0.6.0.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Restores the first page with its modals when a swap returns to it by @natemsz in https://github.com/natemsz/evesynapse/pull/742
### Other Changes
* Finds a type's corpus contracts from the item type index before sorting them by @natemsz in https://github.com/natemsz/evesynapse/pull/739
* Keep departed public contracts on record (schema 096) by @natemsz in https://github.com/natemsz/evesynapse/pull/741

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.5...v0.6.0.6

## [v0.6.0.5]

Automated build of EveSynapse v0.6.0.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Files the intel feed page under the intel section so it renders the section tab strip by @natemsz in https://github.com/natemsz/evesynapse/pull/736
### Other Changes
* Intel workbench dashboard, onto main (#726 merged into the threads branch instead) by @natemsz in https://github.com/natemsz/evesynapse/pull/737
* Stores market history in one statement per pair by @natemsz in https://github.com/natemsz/evesynapse/pull/733
* Reads region book pages a window at a time by @natemsz in https://github.com/natemsz/evesynapse/pull/734
* Reads contract items and bids a window at a time, stores list pages in one statement by @natemsz in https://github.com/natemsz/evesynapse/pull/735
* Reads and writes the order lifecycle ledger in one statement each by @natemsz in https://github.com/natemsz/evesynapse/pull/738

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.4...v0.6.0.5

## [v0.6.0.4]

Automated build of EveSynapse v0.6.0.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Sign-up theme step and Axon offer, landing frost on the header flyouts, Customize Theme modal by @natemsz in https://github.com/natemsz/evesynapse/pull/728
### 🐛 Bug Fixes
* Themes the wordmark for the Servant Sisters of EVE scheme by @natemsz in https://github.com/natemsz/evesynapse/pull/727
### Other Changes
* Keep chat shorthand and place words out of pilot readings; ask the model about doubtful ones by @natemsz in https://github.com/natemsz/evesynapse/pull/723
* Axon preview endpoint and send overrides for kind and system by @natemsz in https://github.com/natemsz/evesynapse/pull/724
* Intel threads: link report groups across neighbouring systems by @natemsz in https://github.com/natemsz/evesynapse/pull/725
* Gives every flyout the bell's glass, tinted by the colour scheme by @natemsz in https://github.com/natemsz/evesynapse/pull/730
* Moves the theme and Axon steps to after the first character is added by @natemsz in https://github.com/natemsz/evesynapse/pull/731

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.2...v0.6.0.4

## [v0.6.0.2]

Automated build of EveSynapse v0.6.0.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Files a d-scan under its celestials' system when the named system is only a gate destination by @natemsz in https://github.com/natemsz/evesynapse/pull/720
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.1...v0.6.0.2

## [v0.6.0.1]

Automated build of EveSynapse v0.6.0.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Adds the Servant Sisters of EVE colour scheme by @natemsz in https://github.com/natemsz/evesynapse/pull/718
### 🐛 Bug Fixes
* Brightens the Triglavian core red and separates the Caldari and Triglavian glows by @natemsz in https://github.com/natemsz/evesynapse/pull/717
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.6.0.0...v0.6.0.1

## [v0.6.0.0]

Automated build of EveSynapse v0.6.0.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Mirrors the minimalistic glow to the left side shape and bumps version to v0.6.0.0 by @natemsz in https://github.com/natemsz/evesynapse/pull/715
### 🐛 Bug Fixes
* Tier buttons keep their capitals in the selected state by @natemsz in https://github.com/natemsz/evesynapse/pull/700
* Prunes intel retention daily and stops re-asking for unresolvable kill names every minute by @natemsz in https://github.com/natemsz/evesynapse/pull/701
* Skips the pilot orbit walk for characters whose snapshots have not moved by @natemsz in https://github.com/natemsz/evesynapse/pull/703
* Weighs gang candidates with two batched reads instead of two per candidate by @natemsz in https://github.com/natemsz/evesynapse/pull/704
* Trims the live intel feed to one page and gates its tick on visibility by @natemsz in https://github.com/natemsz/evesynapse/pull/705
* Reads faction names from the global snapshot instead of fetching per pilot by @natemsz in https://github.com/natemsz/evesynapse/pull/706
* Parses each stored scan once for the duplicate checks by @natemsz in https://github.com/natemsz/evesynapse/pull/707
* Skips the 90-day aggregates a pilot profile replaces by @natemsz in https://github.com/natemsz/evesynapse/pull/708
* Prices kill lines once at ingest and reads the stored prices on renders by @natemsz in https://github.com/natemsz/evesynapse/pull/709
* Derives a group composite once per input change instead of rebuilding per report by @natemsz in https://github.com/natemsz/evesynapse/pull/710
* Resolves composite fleet-link names in one query per kind by @natemsz in https://github.com/natemsz/evesynapse/pull/711
* Checks mail and calendar snapshot existence in one query per batch by @natemsz in https://github.com/natemsz/evesynapse/pull/712
* Sorts and bounds the workbench dossier read in SQL by @natemsz in https://github.com/natemsz/evesynapse/pull/713
* Batches the demo seed type resolution and multi-row inserts by @natemsz in https://github.com/natemsz/evesynapse/pull/714
* Remembers war detail state between cycles instead of re-reading every payload by @natemsz in https://github.com/natemsz/evesynapse/pull/702
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.11...v0.6.0.0

## [v0.5.9.11]

Automated build of EveSynapse v0.5.9.11. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Checks for a pilot profile before opening the fold transaction by @natemsz in https://github.com/natemsz/evesynapse/pull/697
* Retries a kill whose ingest fails instead of skipping it, and coalesces the killfeed cursor write by @natemsz in https://github.com/natemsz/evesynapse/pull/695
* Compares the map layers fingerprint before building the layers by @natemsz in https://github.com/natemsz/evesynapse/pull/698
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.10...v0.5.9.11

## [v0.5.9.10]

Automated build of EveSynapse v0.5.9.10. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Warming cycle: skip repeat work, rest failing swarm pulls, split phase timing by @natemsz in https://github.com/natemsz/evesynapse/pull/684
* Float the briefing cards like At a Glance by @natemsz in https://github.com/natemsz/evesynapse/pull/693
### 🐛 Bug Fixes
* Files its heartbeat with warming peers so their directories can verify its signed pulls by @natemsz in https://github.com/natemsz/evesynapse/pull/688
* Resolves warming-cycle type names from the swarm before spending ESI by @natemsz in https://github.com/natemsz/evesynapse/pull/689
* Counts residue attempts with backoff and a dead-letter, captures the reader child stderr, splits its budgets, and reads identical report text once by @natemsz in https://github.com/natemsz/evesynapse/pull/690
* Stops the shell swapping the pre-save home page back over a saved layout by @natemsz in https://github.com/natemsz/evesynapse/pull/691
* Keeps intel reports pending when a bulk lookup fails transiently by @natemsz in https://github.com/natemsz/evesynapse/pull/694
### 🧰 Maintenance & Dependencies
* Bump github.com/tdewolff/minify/v2 from 2.24.22 to 2.24.23 by @dependabot[bot] in https://github.com/natemsz/evesynapse/pull/692
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.9...v0.5.9.10

## [v0.5.9.9]

Automated build of EveSynapse v0.5.9.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Anchor the backdrop glow at the top-right corner and size it off the viewport by @natemsz in https://github.com/natemsz/evesynapse/pull/685
* Replace the theme directions with a single saved-preferences note by @natemsz in https://github.com/natemsz/evesynapse/pull/686

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.8...v0.5.9.9

## [v0.5.9.8]

Automated build of EveSynapse v0.5.9.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Restore the backdrop glow, put chrome borders and card links on the scheme colour, re-hue the map glow, unbar the killboard labels, and make the Settings gear navigate by @natemsz in https://github.com/natemsz/evesynapse/pull/682
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.7...v0.5.9.8

## [v0.5.9.7]

Automated build of EveSynapse v0.5.9.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Buttons take flat frosted glass, panel headings carry no scheme gradient, and the Settings gear gains a flyout menu by @natemsz in https://github.com/natemsz/evesynapse/pull/679
* Theme is an account setting, rendered on signed-in loads by @natemsz in https://github.com/natemsz/evesynapse/pull/680
### Other Changes
* Plan fetches by per-kind scope and settle ESI refusals once per character and kind by @natemsz in https://github.com/natemsz/evesynapse/pull/678

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.6...v0.5.9.7

## [v0.5.9.6]

Automated build of EveSynapse v0.5.9.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Schemes repaint borders, the wordmark, glyphs and charts; Settings tabs survive history navigation by @natemsz in https://github.com/natemsz/evesynapse/pull/676

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.5...v0.5.9.6
## [v0.5.9.5]

Automated build of EveSynapse v0.5.9.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add the tabbed Settings page with colour schemes by @natemsz in https://github.com/natemsz/evesynapse/pull/674
### 🐛 Bug Fixes
* Honor the Axon lines API's batch speaker by @natemsz in https://github.com/natemsz/evesynapse/pull/673
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.4...v0.5.9.5

## [v0.5.9.4]

Automated build of EveSynapse v0.5.9.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Read near-miss system names as locations wherever a line speaks of a place by @natemsz in https://github.com/natemsz/evesynapse/pull/670
* Store no-system roster lines on the pilots EVE verifies by @natemsz in https://github.com/natemsz/evesynapse/pull/671
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.3...v0.5.9.4

## [v0.5.9.3]

Automated build of EveSynapse v0.5.9.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add the residue corpus builder by @natemsz in https://github.com/natemsz/evesynapse/pull/668
### 🐛 Bug Fixes
* File gate readings under both systems and read loose gate phrasings by @natemsz in https://github.com/natemsz/evesynapse/pull/667
### Other Changes
* Resolve a name-less channel line's system from its speaker first; link workbench pilot names to their pilot pages by @natemsz in https://github.com/natemsz/evesynapse/pull/666

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.2...v0.5.9.3

## [v0.5.9.2]

Automated build of EveSynapse v0.5.9.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Cycle the page backdrop from the Theme button: Nebula, Muted, Ember glow by @natemsz in https://github.com/natemsz/evesynapse/pull/664

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.1...v0.5.9.2

## [v0.5.9.1]

Automated build of EveSynapse v0.5.9.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Restore the landing bar glass, hoist the Tools panel, glass the hero buttons, sweep the residue backlog by @natemsz in https://github.com/natemsz/evesynapse/pull/662

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.9.0...v0.5.9.1

## [v0.5.9.0]

Automated build of EveSynapse v0.5.9.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Intel: residue step reads the leftover spans of settled reports with a local reader by @natemsz in https://github.com/natemsz/evesynapse/pull/658
### Other Changes
* Landing menu: frost on its own backdrop-filter, bar glass on its own layer, thinner panel edge by @natemsz in https://github.com/natemsz/evesynapse/pull/659

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.8.3...v0.5.9.0

## [v0.5.8.3]

Automated build of EveSynapse v0.5.8.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Intel analyzer: read scan-shaped text as rows, set name columns aside by @natemsz in https://github.com/natemsz/evesynapse/pull/655
* Warming: stop junk ESI calls, settle definitive 404s as dead by @natemsz in https://github.com/natemsz/evesynapse/pull/656
### Other Changes
* Landing nav: headline tools as direct links by @natemsz in https://github.com/natemsz/evesynapse/pull/651
* Gate camps name their gate: celestial attribution and recurring crew by @natemsz in https://github.com/natemsz/evesynapse/pull/652
* Landing: categorized Tools dropdown and full-width top bar by @natemsz in https://github.com/natemsz/evesynapse/pull/654

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.8.2...v0.5.8.3

## [v0.5.8.2]

Automated build of EveSynapse v0.5.8.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Pilot activity profiles from kill data by @natemsz in https://github.com/natemsz/evesynapse/pull/648
### Other Changes
* Intel channels: report groups, stored composites, residue capture by @natemsz in https://github.com/natemsz/evesynapse/pull/646
* Landing: hero lowered toward the planet, Tools opens public tools, top bar wears the liquid glass (demo) by @natemsz in https://github.com/natemsz/evesynapse/pull/647
* Intel fusion P2: tracked gangs, confidence decay, likely ships from profiles by @natemsz in https://github.com/natemsz/evesynapse/pull/649

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.8.1...v0.5.8.2

## [v0.5.8.1]

Automated build of EveSynapse v0.5.8.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Workbench: fix snapshot head floating over the page, widen box spacing by @natemsz in https://github.com/natemsz/evesynapse/pull/644

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.8.0...v0.5.8.1

## [v0.5.8.0]

Automated build of EveSynapse v0.5.8.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Intel Workbench: the per-report page (scan door built, inactive) by @natemsz in https://github.com/natemsz/evesynapse/pull/642
### 🐛 Bug Fixes
* Landing: restore hero geometry after the companion block move by @natemsz in https://github.com/natemsz/evesynapse/pull/640
* Intel: rescue fused rosters on the chat-lines path, backfill stored reports by @natemsz in https://github.com/natemsz/evesynapse/pull/641
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.9...v0.5.8.0

## [v0.5.7.9]

Automated build of EveSynapse v0.5.7.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Landing: move the companion block to the top of the hero by @natemsz in https://github.com/natemsz/evesynapse/pull/638
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.8...v0.5.7.9

## [v0.5.7.8]

Automated build of EveSynapse v0.5.7.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Intel feed: standing-split bar, linked hulls and gates, system doors by @natemsz in https://github.com/natemsz/evesynapse/pull/633
### 🐛 Bug Fixes
* Landing: adopt the owner's reference copy; restore his apart, trust and playstyles wording by @natemsz in https://github.com/natemsz/evesynapse/pull/634
* Landing: remove the What sets us apart section by @natemsz in https://github.com/natemsz/evesynapse/pull/635
* Intel: read fused and spaced local rosters as rosters; dedupe by pilot set; poster-location system fallback; scan page head fix by @natemsz in https://github.com/natemsz/evesynapse/pull/636
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.7...v0.5.7.8

## [v0.5.7.7]

Automated build of EveSynapse v0.5.7.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* D-scan parity step 3: groups, compare, OG previews, system correction, hull pricing by @natemsz in https://github.com/natemsz/evesynapse/pull/631
### 🐛 Bug Fixes
* Intel parser: things are not pilots; scan pastes classified; report headlines synthesized by @natemsz in https://github.com/natemsz/evesynapse/pull/630
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.6...v0.5.7.7

## [v0.5.7.6]

Automated build of EveSynapse v0.5.7.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Intel feed page, bare hostile counts in chat parsing, skipped lines named to the poster by @natemsz in https://github.com/natemsz/evesynapse/pull/624
* Landing page: simple structure, three doors, factual differentiators by @natemsz in https://github.com/natemsz/evesynapse/pull/625
* D-scan parity step 1: the reading itself by @natemsz in https://github.com/natemsz/evesynapse/pull/626
* Pilot page: intel section moves to a right rail when the pilot has intel by @natemsz in https://github.com/natemsz/evesynapse/pull/628
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.5...v0.5.7.6

## [v0.5.7.5]

Automated build of EveSynapse v0.5.7.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Landing: one display for the module copy by @natemsz in https://github.com/natemsz/evesynapse/pull/615
* Report a bug page by @natemsz in https://github.com/natemsz/evesynapse/pull/617
* System page: recent kills, gate camp flag, intel reports, map link by @natemsz in https://github.com/natemsz/evesynapse/pull/622
### 🐛 Bug Fixes
* Map: territory outline and region view follow the projection setting by @natemsz in https://github.com/natemsz/evesynapse/pull/614
* Planner: recalculate works again; dialog controls keep their form by @natemsz in https://github.com/natemsz/evesynapse/pull/616
* Harden /healthz, pairing and the Axon API; link kills in-app by @natemsz in https://github.com/natemsz/evesynapse/pull/618
* Gate camps: ship kills only; composition counts distinct pilots by @natemsz in https://github.com/natemsz/evesynapse/pull/619
* True values: price contract-only types from contract evidence, never from build cost by @natemsz in https://github.com/natemsz/evesynapse/pull/620
* Landing hero: headline alone beside the planet, support copy drops to the dark band by @natemsz in https://github.com/natemsz/evesynapse/pull/621
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.4...v0.5.7.5

## [v0.5.7.4]

Automated build of EveSynapse v0.5.7.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Map: the improved projection is the SDE authored 2D layout, and the default view by @natemsz in https://github.com/natemsz/evesynapse/pull/609
### 🐛 Bug Fixes
* Learn the swarm release library from GitHub releases by @natemsz in https://github.com/natemsz/evesynapse/pull/610
* Landing: repin copy assertions to the current page text by @natemsz in https://github.com/natemsz/evesynapse/pull/612
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.3...v0.5.7.4

## [v0.5.7.3]

Automated build of EveSynapse v0.5.7.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Landing starfield: bake the star scatter into a static tile by @natemsz in https://github.com/natemsz/evesynapse/pull/605
* Landing: header pill flush to the top of the viewport by @natemsz in https://github.com/natemsz/evesynapse/pull/607
### 🐛 Bug Fixes
* Map: zoom-tier label discipline for the tactical projection by @natemsz in https://github.com/natemsz/evesynapse/pull/606
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.2...v0.5.7.3

## [v0.5.7.2]

Automated build of EveSynapse v0.5.7.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Landing follow-ups: smoother fade, shorter Intel and reference, white eyebrows, terser copy, new screenshots by @natemsz in https://github.com/natemsz/evesynapse/pull/603
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.1...v0.5.7.2

## [v0.5.7.1]

Automated build of EveSynapse v0.5.7.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Landing: ember redesign (planet band, floating header, gradient headlines, public tools modal) by @natemsz in https://github.com/natemsz/evesynapse/pull/601
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.7.0...v0.5.7.1

## [v0.5.7.0]

Automated build of EveSynapse v0.5.7.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* feat:Map: Improved Projection, a precomputed relaxed universe layout by @natemsz in https://github.com/natemsz/evesynapse/pull/599
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.9...v0.5.7.0

## [v0.5.6.9]

Automated build of EveSynapse v0.5.6.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Map: names stop flickering while zooming by @natemsz in https://github.com/natemsz/evesynapse/pull/596
* Map: smooth sov territory (painted once, moved as a picture) by @natemsz in https://github.com/natemsz/evesynapse/pull/597

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.8...v0.5.6.9

## [v0.5.6.8]

Automated build of EveSynapse v0.5.6.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* D-scan: full glass treatment for the scan surfaces by @natemsz in https://github.com/natemsz/evesynapse/pull/580
* Killboard: complete the glass treatment on every panel surface by @natemsz in https://github.com/natemsz/evesynapse/pull/581
* Landing: name the shipped intel tools in the inventory; stage the intel route capture by @natemsz in https://github.com/natemsz/evesynapse/pull/587
* Landing: tools inventory up top, tabbed feature explorer by @natemsz in https://github.com/natemsz/evesynapse/pull/592
### 🐛 Bug Fixes
* Menus: full capitals instead of small caps by @natemsz in https://github.com/natemsz/evesynapse/pull/579
* Rename the demo pilot to Sable Iversen by @natemsz in https://github.com/natemsz/evesynapse/pull/582
* Demo notice: link your characters for full functionality by @natemsz in https://github.com/natemsz/evesynapse/pull/590
* Tab navigation at 12px, weight 500, regular letter spacing by @natemsz in https://github.com/natemsz/evesynapse/pull/593
### 🧰 Maintenance & Dependencies
* Plainer wording across the app text by @natemsz in https://github.com/natemsz/evesynapse/pull/584
### Other Changes
* Map: no more blank map after going back or switching characters by @natemsz in https://github.com/natemsz/evesynapse/pull/583
* Map: kills and gate camp reports on the system card by @natemsz in https://github.com/natemsz/evesynapse/pull/585
* Map: crisp sov borders, contiguous holdings fill in, faster builds by @natemsz in https://github.com/natemsz/evesynapse/pull/586
* Intel channels: corp and alliance channels, shared by the same rules as Discord roles by @natemsz in https://github.com/natemsz/evesynapse/pull/588
* Map: routes don't avoid systems just because of intel by @natemsz in https://github.com/natemsz/evesynapse/pull/589
* Intel: understand each report (pilots, ships, gate, kind, friend or foe) by @natemsz in https://github.com/natemsz/evesynapse/pull/591

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.7...v0.5.6.8

## [v0.5.6.7]

Automated build of EveSynapse v0.5.6.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Stacked page cards keep the standard section gap by @natemsz in https://github.com/natemsz/evesynapse/pull/576
### Other Changes
* Map: sov territory builds faster and never mid-gesture by @natemsz in https://github.com/natemsz/evesynapse/pull/577

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.6...v0.5.6.7

## [v0.5.6.6]

Automated build of EveSynapse v0.5.6.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Typography foundation: small-caps Rajdhani menus, Inter prose role, bold pass by @natemsz in https://github.com/natemsz/evesynapse/pull/572
### Other Changes
* Map: re-route visibly, fly to the route, pick the system with something on it by @natemsz in https://github.com/natemsz/evesynapse/pull/573
* Map: merged territory, shareable views, flat buttons, clearer type by @natemsz in https://github.com/natemsz/evesynapse/pull/574

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.5...v0.5.6.6

## [v0.5.6.5]

Automated build of EveSynapse v0.5.6.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Map: Data menu no longer cut off on the right by @natemsz in https://github.com/natemsz/evesynapse/pull/570

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.4...v0.5.6.5

## [v0.5.6.4]

Automated build of EveSynapse v0.5.6.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Map: Data menu no longer cut off, pins readable over any layer by @natemsz in https://github.com/natemsz/evesynapse/pull/565
* Intel channels: clearer Axon setup, site styling, nav renames by @natemsz in https://github.com/natemsz/evesynapse/pull/566
* Axon links open the app, not a browser page by @natemsz in https://github.com/natemsz/evesynapse/pull/567
* Map: Intel off really looks off; heat layers give the map back by @natemsz in https://github.com/natemsz/evesynapse/pull/568

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.2...v0.5.6.4

## [v0.5.6.3]

Automated build of EveSynapse v0.5.6.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Map: mousewheel zooms, never pans by @natemsz in https://github.com/natemsz/evesynapse/pull/559
* Link running Axon from Intel, rename Log watcher to EveSynapse Axon by @natemsz in https://github.com/natemsz/evesynapse/pull/561
* Pilot watch: validate the return path with safeLocalNext by @natemsz in https://github.com/natemsz/evesynapse/pull/562
* Axon: one-file installer downloads, no install scripts by @natemsz in https://github.com/natemsz/evesynapse/pull/563

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.1...v0.5.6.3

## [v0.5.6.1]

Automated build of EveSynapse v0.5.6.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix: gate the Sync page link to admins so testers don't hit a dead end by @natemsz in https://github.com/natemsz/evesynapse/pull/557
### Other Changes
* Map: full-screen brand watermark and a screenshot button by @natemsz in https://github.com/natemsz/evesynapse/pull/554
* Map: Data layers (your pilots, fleet, clones, orders, industry, structures, assets, PvP, mining, posts) by @natemsz in https://github.com/natemsz/evesynapse/pull/555
* Map: jump planner (SDE ranges, your skills, fatigue) and Ansiblex bridges in routing by @natemsz in https://github.com/natemsz/evesynapse/pull/556
* Intel: hostile pilot tracking (pilot activity, known hostiles per channel, watched pilots on the map) by @natemsz in https://github.com/natemsz/evesynapse/pull/558

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.6.0...v0.5.6.1

## [v0.5.6.0]

Automated build of EveSynapse v0.5.6.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Demo account: shared test-drive pilot with seeded data and write safeguards by @natemsz in https://github.com/natemsz/evesynapse/pull/547
### Other Changes
* Fix: swapped pages keep their stylesheets and scripts; swap covers the remaining pages by @natemsz in https://github.com/natemsz/evesynapse/pull/548
* Map: sov territory view, layer scale, full screen; popover and card agree by @natemsz in https://github.com/natemsz/evesynapse/pull/549
* Intel: scan tool -- d-scan, local, fleet and probe pastes, on the map card by @natemsz in https://github.com/natemsz/evesynapse/pull/550
* Intel channels: owned, granted streams of intel reports, on the map by @natemsz in https://github.com/natemsz/evesynapse/pull/551
* Intel channels: posting tokens and API for the desktop log watcher by @natemsz in https://github.com/natemsz/evesynapse/pull/552

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.5.4...v0.5.6.0

## [v0.5.5.4]

Automated build of EveSynapse v0.5.5.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Place pages: our map links, activity stats and sovereignty by @natemsz in https://github.com/natemsz/evesynapse/pull/543
* Landing: map, killboard and route planner join the showcase by @natemsz in https://github.com/natemsz/evesynapse/pull/544
### 🐛 Bug Fixes
* Fix: abyssal roll sliders activate on family selection by @natemsz in https://github.com/natemsz/evesynapse/pull/545
**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.5.3...v0.5.5.4

## [v0.5.5.3]

Automated build of EveSynapse v0.5.5.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix: footer sits 0.5px above the phone bottom bar by @natemsz in https://github.com/natemsz/evesynapse/pull/537
### Other Changes
* Map: steady labels while zooming; zoom in never exits a region by @natemsz in https://github.com/natemsz/evesynapse/pull/536
* Killboard ingest: zKillboard R2Z2 stream + our characters' kills, priced by our appraisal by @natemsz in https://github.com/natemsz/evesynapse/pull/539
* Map: threat layer + smart routing with ESI waypoint send by @natemsz in https://github.com/natemsz/evesynapse/pull/541

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.5.2...v0.5.5.3

## [v0.5.5.2]

Automated build of EveSynapse v0.5.5.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Feat: footer as dark black glass, star tile removed by @natemsz in https://github.com/natemsz/evesynapse/pull/534
### 🐛 Bug Fixes
* Fix: restore glass blur on touch devices by @natemsz in https://github.com/natemsz/evesynapse/pull/533
## New Contributors
* @github-actions[bot] made their first contribution in https://github.com/natemsz/evesynapse/pull/532

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.5.1...v0.5.5.2

## [v0.5.5.1]

Automated build of EveSynapse v0.5.5.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Feature: abyssal roll-attribute sliders in contract search by @natemsz in https://github.com/natemsz/evesynapse/pull/528
### 🧰 Maintenance & Dependencies
* Fix: changelog automation by @natemsz in https://github.com/natemsz/evesynapse/pull/529
* Chore: backfill CHANGELOG.md from published release notes by @natemsz in https://github.com/natemsz/evesynapse/pull/530
### Other Changes
* Map: click a region name for tactical; zoom entry becomes a preference by @natemsz in https://github.com/natemsz/evesynapse/pull/531

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.5.0...v0.5.5.1

## [v0.5.5.0]

Automated build of EveSynapse v0.5.5.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix: Argon re-attack residuals (1.1, 1.8c, 2.8e, 3.2.2, 4.1c, 4.2) by @natemsz in https://github.com/natemsz/evesynapse/pull/525
### Other Changes
* Universe map: New Eden top-down with tactical region views by @natemsz in https://github.com/natemsz/evesynapse/pull/526
* Map: smooth zoom, touchpad gestures, full keyboard by @natemsz in https://github.com/natemsz/evesynapse/pull/527

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.8...v0.5.5.0

## [v0.5.4.8]

Automated build of EveSynapse v0.5.4.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix: footer star tile, lossless by @natemsz in https://github.com/natemsz/evesynapse/pull/523
### Other Changes
* Abyssal: rolled attributes only (display, scoring, features); drones size by bandwidth by @natemsz in https://github.com/natemsz/evesynapse/pull/524

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.7...v0.5.4.8

## [v0.5.4.7]

Automated build of EveSynapse v0.5.4.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Abyssal ladder: bound both ends, close the top with the perfect roll by @natemsz in https://github.com/natemsz/evesynapse/pull/522

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.6...v0.5.4.7

## [v0.5.4.6]

Automated build of EveSynapse v0.5.4.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix: restore pre-#518 page sizing (grid shell), glass blur back to 24px by @natemsz in https://github.com/natemsz/evesynapse/pull/520
* Fix: footer star tile rebuilt stars-only, 1024px lossless WebP by @natemsz in https://github.com/natemsz/evesynapse/pull/521
### Other Changes
* Abyssal learned correction, confirmed contract sales, per-path recreation cost by @natemsz in https://github.com/natemsz/evesynapse/pull/519

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.5...v0.5.4.6

## [v0.5.4.5]

Automated build of EveSynapse v0.5.4.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Landing copy pass: hidden try-it button, dashboard, trust, free-forever by @natemsz in https://github.com/natemsz/evesynapse/pull/516
### 🐛 Bug Fixes
* Phone sheet: cap the character grid, never scroll by @natemsz in https://github.com/natemsz/evesynapse/pull/517
* Sticky footer for the app shell; star-tile footer background by @natemsz in https://github.com/natemsz/evesynapse/pull/518

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.4...v0.5.4.5

## [v0.5.4.4]

Automated build of EveSynapse v0.5.4.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Contracts: abyssal valuation, drawer stats, contract page rebuilt from drawer cards by @natemsz in https://github.com/natemsz/evesynapse/pull/515

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.3...v0.5.4.4

## [v0.5.4.3]

Automated build of EveSynapse v0.5.4.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### Other Changes
* Mobile pass 4: native phone layer, table cards, phone sheets by @natemsz in https://github.com/natemsz/evesynapse/pull/514

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.2...v0.5.4.3

## [v0.5.4.2]

Automated build of EveSynapse v0.5.4.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Mobile pass 3: phone bottom bar, sections sheet, More wrapper guard by @natemsz in https://github.com/natemsz/evesynapse/pull/512
* Fitting tool: phone top declutter, module search behind the tab bar toggle by @natemsz in https://github.com/natemsz/evesynapse/pull/513

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.1...v0.5.4.2

## [v0.5.4.1]

Automated build of EveSynapse v0.5.4.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Mobile pass 2: appraisal phone treatment, home KPI compact figures by @natemsz in https://github.com/natemsz/evesynapse/pull/505
* Landing: add the sync load-test stat by @natemsz in https://github.com/natemsz/evesynapse/pull/506
* Mobile pass 2: contract results as cards at phone widths by @natemsz in https://github.com/natemsz/evesynapse/pull/509
* Mobile pass 2: section tab priority overflow (More disclosure) by @natemsz in https://github.com/natemsz/evesynapse/pull/510
* Fitting tool: phone layout (Slot Racks / Resists & Cap / Radial) by @natemsz in https://github.com/natemsz/evesynapse/pull/511
### 🐛 Bug Fixes
* Landing: remove the star layers (Firefox ghosting fix) by @natemsz in https://github.com/natemsz/evesynapse/pull/507
* My Loadouts preview: keep the panel inside the viewport left edge by @natemsz in https://github.com/natemsz/evesynapse/pull/508
### 🧰 Maintenance & Dependencies
* Sync-side drain harness (TestSyncDrain) by @natemsz in https://github.com/natemsz/evesynapse/pull/504

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.4.0...v0.5.4.1

## [v0.5.4.0]

Automated build of EveSynapse v0.5.4.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Mobile pass 1: intermediate widths, responsive primitives, contract search pilot by @natemsz in https://github.com/natemsz/evesynapse/pull/502
### 🐛 Bug Fixes
* ocikms: do not send x-content-sha256 on bodyless requests by @natemsz in https://github.com/natemsz/evesynapse/pull/503

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.9...v0.5.4.0

## [v0.5.3.9]

Automated build of EveSynapse v0.5.3.9. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* KMS phase 2: working credentials from a secrets service, memory only by @natemsz in https://github.com/natemsz/evesynapse/pull/498
* Character sheet: skills trained since last visit banner by @natemsz in https://github.com/natemsz/evesynapse/pull/499
* My Loadouts: Modules and cargo preview popover by @natemsz in https://github.com/natemsz/evesynapse/pull/500
### 🐛 Bug Fixes
* Landing copy pass: direct hero, slogans removed, load-tested stat by @natemsz in https://github.com/natemsz/evesynapse/pull/497
### 🧰 Maintenance & Dependencies
* chore(deps): bump actions/checkout from 4 to 7 by @dependabot[bot] in https://github.com/natemsz/evesynapse/pull/493
* chore(deps): bump github.com/go-chi/chi/v5 from 5.3.2 to 5.5.0 by @dependabot[bot] in https://github.com/natemsz/evesynapse/pull/494
* chore(deps): bump peter-evans/create-pull-request from 6 to 8 by @dependabot[bot] in https://github.com/natemsz/evesynapse/pull/495
* Document the KMS cutover in the README by @natemsz in https://github.com/natemsz/evesynapse/pull/496
* CSS delivery: minified stylesheets at serve time by @natemsz in https://github.com/natemsz/evesynapse/pull/501

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.8...v0.5.3.9

## [v0.5.3.8]

Automated build of EveSynapse v0.5.3.8. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix the OCI federation exchange to the real protocol by @natemsz in https://github.com/natemsz/evesynapse/pull/492

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.7...v0.5.3.8

## [v0.5.3.7]

Automated build of EveSynapse v0.5.3.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix the OCI tenancy parse for the real instance certificate shape by @natemsz in https://github.com/natemsz/evesynapse/pull/491

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.6...v0.5.3.7

## [v0.5.3.6]

Automated build of EveSynapse v0.5.3.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Add PKCE to the Discord OAuth flow by @natemsz in https://github.com/natemsz/evesynapse/pull/487
* Token key providers: env, KMS unwrap endpoint, or none (plus setup guidance) by @natemsz in https://github.com/natemsz/evesynapse/pull/488
* Add the OCI KMS token key provider by @natemsz in https://github.com/natemsz/evesynapse/pull/490
### 🐛 Bug Fixes
* Landing: restore the mockup's darkening, glass, and background treatment by @natemsz in https://github.com/natemsz/evesynapse/pull/489

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.5...v0.5.3.6

## [v0.5.3.5]

Automated build of EveSynapse v0.5.3.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Option to fully revoke a character's token on unlink by @natemsz in https://github.com/natemsz/evesynapse/pull/484
* Landing restructure: trust and playstyles up top, alternating feature sections by @natemsz in https://github.com/natemsz/evesynapse/pull/485
* Add PKCE to the EVE SSO flow by @natemsz in https://github.com/natemsz/evesynapse/pull/486

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.4...v0.5.3.5

## [v0.5.3.4]

Automated build of EveSynapse v0.5.3.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Appraisal: readable how-to-paste instructions instead of the fine-print block by @natemsz in https://github.com/natemsz/evesynapse/pull/478
* Landing backdrop re-encode, SVG wordmark, single-family footer by @natemsz in https://github.com/natemsz/evesynapse/pull/481
### 🐛 Bug Fixes
* Price global-market types (PLEX) from the global market book by @natemsz in https://github.com/natemsz/evesynapse/pull/479
* Price global-market types in fit valuation and the tradefinder by @natemsz in https://github.com/natemsz/evesynapse/pull/482
### 🧰 Maintenance & Dependencies
* Trim the CSP: no Cloudflare hosts, no nonce by @natemsz in https://github.com/natemsz/evesynapse/pull/480
* Regenerate sqlc output and guard it in CI by @natemsz in https://github.com/natemsz/evesynapse/pull/483

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.3...v0.5.3.4

## [v0.5.3.3]

Automated build of EveSynapse v0.5.3.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Fix empty hub console on appraisal share and error pages by @natemsz in https://github.com/natemsz/evesynapse/pull/477

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.2...v0.5.3.3

## [v0.5.3.2]

Automated build of EveSynapse v0.5.3.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* Contract search: matched-item pinning, sortable headers, location filters, sweep telemetry by @natemsz in https://github.com/natemsz/evesynapse/pull/473
* Appraisal page: split workbench layout by @natemsz in https://github.com/natemsz/evesynapse/pull/475
### 🧰 Maintenance & Dependencies
* Landing screenshots at display size by @natemsz in https://github.com/natemsz/evesynapse/pull/474
* Static cache: wallpaper URLs carry content-hash tokens (immutable caching) by @natemsz in https://github.com/natemsz/evesynapse/pull/476

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.1...v0.5.3.2

## [v0.5.3.1]

Automated build of EveSynapse v0.5.3.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🚀 Features
* feat(appraisal): user-selectable pricing basis (hub, mode, percent) by @natemsz in https://github.com/natemsz/evesynapse/pull/458
* feat(appraisal): reprocessing value and volume by @natemsz in https://github.com/natemsz/evesynapse/pull/459
* feat(fitting): anonymous fit sharing by link by @natemsz in https://github.com/natemsz/evesynapse/pull/460
* feat(appraisal): moon-scan valuation by @natemsz in https://github.com/natemsz/evesynapse/pull/461
* feat(appraisal): exclusion list (list A minus list B) by @natemsz in https://github.com/natemsz/evesynapse/pull/462
* feat(appraisal): quantity multiplier by @natemsz in https://github.com/natemsz/evesynapse/pull/463
* feat(appraisal): multi-sell export format by @natemsz in https://github.com/natemsz/evesynapse/pull/465
* feat(appraisal): hub-comparison strip by @natemsz in https://github.com/natemsz/evesynapse/pull/466
* Appraisal parity batch (consolidated stack #457-#467) by @natemsz in https://github.com/natemsz/evesynapse/pull/471
### 🐛 Bug Fixes
* fix(appraisal): reject empty pastes, store anonymous appraisals, add delete and expiry by @natemsz in https://github.com/natemsz/evesynapse/pull/457
* Landing: live alerts, priced fit showcase, full public tools list, accessibility fixes by @natemsz in https://github.com/natemsz/evesynapse/pull/472

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.3.0...v0.5.3.1

## [v0.5.3.0]

Automated build of EveSynapse v0.5.3.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Balance chart: readable text at every placement by @natemsz in https://github.com/natemsz/evesynapse/pull/464
* Contract results: "And N more items" toggles the row drawer by @natemsz in https://github.com/natemsz/evesynapse/pull/468
* Roll position label: below-median rolls say Bottom, not Top by @natemsz in https://github.com/natemsz/evesynapse/pull/470
### 🧰 Maintenance & Dependencies
* docs(appraisal): state EFT, blueprint-copy and mutated-item appraisal plainly by @natemsz in https://github.com/natemsz/evesynapse/pull/456

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.2.14...v0.5.3.0

## [v0.5.2.14]

Automated build of EveSynapse v0.5.2.14. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## What's Changed
### 🐛 Bug Fixes
* Contract search polish: plainer labels, 5-line contents cap, type scale and chip fixes by @natemsz in https://github.com/natemsz/evesynapse/pull/451
* Restore the page-body top border on two-tier (grouped) nav pages by @natemsz in https://github.com/natemsz/evesynapse/pull/452
* Abyssal probe queue: mutable types only, newest first by @natemsz in https://github.com/natemsz/evesynapse/pull/453
### 🧰 Maintenance & Dependencies
* docs(changelog): backfill releases v0.5.2.10 through v0.5.2.12 by @natemsz in https://github.com/natemsz/evesynapse/pull/454
* Fix the changelog automation: it never fires for bot-published releases by @natemsz in https://github.com/natemsz/evesynapse/pull/455

**Full Changelog**: https://github.com/natemsz/evesynapse/compare/v0.5.2.13...v0.5.2.14

## [v0.5.2.13]

### Added
- Automated build of EveSynapse v0.5.2.13. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #450: Contract search: results as the five-column table with inline appraisal/telemetry drawers.

### Fixed
- No changes recorded for this release window.

## [v0.5.2.12]

### Added
- Automated build of EveSynapse v0.5.2.12. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #448: Swarm: signed pull auth (dual-accept) + public contracts as a swarm kind.
- PR #449: Admin: peer Build column, a release-library lookup of a peer's binary SHA claim.

## [v0.5.2.11]

### Added
- Automated build of EveSynapse v0.5.2.11. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #446: Nav: rename corporation Orders to My Orders.
- PR #447: Add release-notes category config (.github/release.yml).

## [v0.5.2.10]

### Added
- Automated build of EveSynapse v0.5.2.10. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

## [v0.5.2.7]

### Added
- Automated build of EveSynapse v0.5.2.7. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #431: Appraisal: price the wanted side of item exchanges.
- PR #430: Contract search: drawer grid, title, colors, hunts, item icons, swap re-wiring, spread phrasing.

### Fixed
- Appraisal logic now prices the wanted side of item exchanges and gates deal ratio on full wanted coverage.
- Contract search UI fixes for drawers, row expansion, item icons, and spread phrasing.

## [v0.5.2.6]

### Added
- Automated build of EveSynapse v0.5.2.6. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #429: Contract search structure pass.
- PR #428: Contracts search: drop duplicate in-panel title, add section tabs.
- PR #427: Home: header alignment and finishing, glance flush edges, dropdown menu treatment.

### Fixed
- Contract search structure and navigation updates.
- Home page header alignment, glance card spacing, and dropdown treatment.

## [v0.5.2.5]

### Added
- Automated build of EveSynapse v0.5.2.5. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #426: Contracts: open surfaces, shared control styling, humanized attribute labels.
- PR #425: bg-calm tiers re-derived from restored master.

### Fixed
- Contract surface styling and attribute label readability.
- Rebuilt background asset tiers for the calm interior theme.

## [v0.5.2.4]

### Added
- Automated build of EveSynapse v0.5.2.4. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #424: Contract search redesign: filter tiers, rich rows, inline expansion.

### Fixed
- Contract search redesign and new inline expansion behavior.

## [v0.5.2.3]

### Added
- Automated build of EveSynapse v0.5.2.3. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #423: Review fixes: briefing filters in the header row, separator under the fleet search row.

### Fixed
- Briefing filter placement and fleet search separator styling.

## [v0.5.2.2]

### Added
- Automated build of EveSynapse v0.5.2.2. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #422: Home design pass: compact header, floating KPI band, solid warm glass, fleet header tags, calm interior sky.

### Fixed
- Home page visual treatment, glass styling, background, and fleet header improvements.

## [v0.5.2.1]

### Added
- Automated build of EveSynapse v0.5.2.1. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #421: Argon audit remainder: record name search, leaderboard batching, home shared fetches, region-pills blur.
- PR #420: Argon audit pickup 6: conditional page stylesheets, public-fits count fold.
- PR #419: Mail: Inbox, Sent and All views.

### Fixed
- Search, home fetch, mail box behavior, and stylesheet loading fixes.

## [v0.5.2.0]

### Added
- Automated build of EveSynapse v0.5.2.0. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #418: Bound fit quantities, fix module picker icons, normalize Home watchlist regions.
- PR #417: Schema 059: the audit's missing indexes.
- PR #416: Argon audit pickup 5: Discord re-claim clears previous owner's rules (1.8e).
- PR #414: Pickup 3: N+1 fixes (audit 3.2) and page-wants sweep (3.3.2).
- PR #412: Argon audit pickup 1: verified security, bug and performance fixes.
- PR #411: Appraisal tool (/market/appraise/).
- PR #409: Abyssal appraisal: scoring, stored estimates, contract surface (schema 057).
- PR #408: Cleanup/remove home tree.
- PR #407: Fitting: module row name shows the tooltip instead of removing; stepper in a fixed right-side cluster.
- PR #406: Form controls: glass treatment for inputs, selects and textareas.
- PR #405: Intel: Faction Warfare systems table gains a Region column, region-major order.
- PR #404: Contract search: appraisal core, public search + detail, View in game.
- PR #403: Structure page: persist context from name lookups.
- PR #402: Fit card rim and divider; Corporation sidebar mirrors tab groups.

### Fixed
- Multiple UI, schema, appraisal, and performance fixes across the app.

## [v0.5.1.24]

### Added
- Automated build of EveSynapse v0.5.1.24. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- No merged pull requests in the interval since v0.5.1.23.

### Fixed
- No changes recorded for this release window.

## [v0.5.1.23]

### Added
- Automated build of EveSynapse v0.5.1.23. Update with: evesynapse -update -arm64 (or -x86, -amd64, -x64 on Intel/AMD computers).

### Changed
- PR #399: Notification settings: Save button right-aligned on its row.
- PR #397: Home: briefing cards at mockup scale, big display titles (rebuilt onto current main).
- PR #396: Notification settings: Channels and Types sections, one Discord switch, browser panel back at the bottom.
- PR #393: Guide-average removal sweep: every remaining consumer on the house price order.
- PR #392: Market: Fuzzwork fallback prices under our own sweeps.
- PR #391: Glass: fleet summary strip transparent, glass tint a touch lighter, blur 42px.
- PR #389: Split the Industry page into Blueprints, My Jobs and Mining Ledger.
- PR #390: Market: hub region sweeps every 30 minutes, not hourly.
- PR #385: Item browser: published-only filter that prunes the tree in place.
- PR #384: Notifications: a first-run prompt under the bell, with channel switches.
- PR #383: Fix: a hover prefetch no longer re-pins the acting character.
- PR #382: Tabs: scroll-strip rail below 1313px + Corporation grouped into four clusters.

### Fixed
- UI polishing, data sweep logic, market fallback pricing, and page navigation refinements.
