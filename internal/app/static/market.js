// Market browser: the category tree lives in the page and never
// re-renders. Opening a category fetches just its children from
// /market/browse-children and unfolds them in place with a short
// height animation; picking a category, paging, sorting and
// filtering swap only the item list from /market/browse-fragment.
// The address bar follows picks, so a view is shareable; Back is
// left to the page swap (swap.js), which restores the full page
// for the URL. Listeners sit on the document and bind once, so
// they serve the list however often it is swapped in.
(function () {
  "use strict";
  if (window.esMarketBrowse) return;
  window.esMarketBrowse = true;

  var pending = null;

  // onePane reports whether the console shows one pane at a time
  // (the narrow layout), where the tree is the reader's whole
  // screen and a category tap must not swap it away.
  function onePane(con) {
    return !!con && con.clientWidth < 46 * parseFloat(getComputedStyle(document.documentElement).fontSize);
  }

  // addAllRow gives an open category, as its first child, a row
  // that opens the category's whole item list. On a narrow page a
  // tap on a category name only unfolds it, so this row is how its
  // list opens there; side by side the name itself opens the list
  // and market.css hides the row.
  function addAllRow(li) {
    var ul = li.querySelector(":scope > ul.mb-children");
    var link = li.querySelector(":scope > .mb-row > a[data-browse-link]");
    if (!ul || !link || ul.querySelector(":scope > .mb-all")) return;
    var name = link.querySelector(".market-group-name");
    var row = document.createElement("li");
    row.className = "mb-node mb-all";
    row.innerHTML = '<span class="mb-row"><span class="mb-toggle-none"></span><a data-browse-link></a></span>';
    var a = row.querySelector("a");
    a.href = link.href;
    a.textContent = "All items in " + (name ? name.textContent : link.textContent).trim();
    ul.insertBefore(row, ul.firstChild);
  }

  function addAllRows() {
    var open = document.querySelectorAll(".mb-tree .mb-node.open");
    for (var i = 0; i < open.length; i++) addAllRow(open[i]);
  }

  function markChosen(groupID) {
    var root = document.querySelector("[data-browse-root]");
    if (!root) return;
    var prev = root.querySelectorAll(".mb-node.chosen");
    for (var i = 0; i < prev.length; i++) {
      prev[i].classList.remove("chosen");
      var a = prev[i].querySelector("a[data-browse-link]");
      if (a) a.removeAttribute("aria-current");
    }
    if (!groupID) return;
    var li = root.querySelector('.mb-node[data-group="' + groupID + '"]');
    if (li) {
      li.classList.add("chosen");
      var link = li.querySelector("a[data-browse-link]");
      if (link) link.setAttribute("aria-current", "true");
    }
  }

  function loadItems(href, push) {
    var url = new URL(href, location.href);
    var box = document.querySelector("[data-browse-items]");
    if (!box || url.pathname !== "/market/" || url.searchParams.has("type")) {
      location.assign(url.href);
      return;
    }
    if (pending) pending.abort();
    pending = new AbortController();
    box.setAttribute("aria-busy", "true");
    fetch("/market/browse-fragment" + url.search, { signal: pending.signal, credentials: "same-origin" })
      .then(function (r) {
        if (!r.ok) throw new Error("status " + r.status);
        return r.text();
      })
      .then(function (html) {
        var active = document.activeElement;
        var field = active && box.contains(active) && active.name ? active.name : "";
        box.innerHTML = html;
        if (field) {
          var again = box.querySelector('form[data-browse-form] [name="' + field + '"]');
          if (again) again.focus({ preventScroll: true });
        }
        markChosen(url.searchParams.get("group"));
        syncChrome(url);
        // The console's level follows the list: a pick (or a name
        // search) opens the items, and where only one pane shows
        // they land at the console's top like a new screen.
        var con = box.closest(".l-console");
        if (con) {
          var depth = box.querySelector("[data-awaiting-pick]") ? "0" : "1";
          var moved = con.getAttribute("data-depth") !== depth;
          con.setAttribute("data-depth", depth);
          if (moved && onePane(con)) {
            con.scrollIntoView({ block: "start" });
          }
        }
        if (push === "replace") history.replaceState({ esSwap: 1, scroll: window.scrollY }, "", url.pathname + url.search);
        else if (push) history.pushState({ esSwap: 1, scroll: window.scrollY }, "", url.pathname + url.search);
        // The swapped list is new content: the shared widgets (the
        // table's phone cards, its sort) set it up as they do a page,
        // once the URL names the new list.
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: box } }));
      })
      .catch(function (err) {
        if (err && err.name === "AbortError") return;
        location.assign(url.href);
      })
      .then(function () { box.removeAttribute("aria-busy"); });
  }

  // syncChrome mirrors the list's state into the static row
  // above the browser (the filter form's hidden fields and
  // volume box, the search box), which never re-renders.
  function setHidden(form, name, value) {
    var el = form.querySelector('input[type="hidden"][name="' + name + '"]');
    if (!value) {
      if (el) el.remove();
      return;
    }
    if (!el) {
      el = document.createElement("input");
      el.type = "hidden";
      el.name = name;
      form.appendChild(el);
    }
    el.value = value;
  }

  function syncChrome(url) {
    var form = document.querySelector("form[data-browse-form]");
    if (form) {
      setHidden(form, "group", url.searchParams.get("group"));
      setHidden(form, "region", url.searchParams.get("region"));
      setHidden(form, "sort", url.searchParams.get("sort"));
      setHidden(form, "bq", url.searchParams.get("bq"));
      setHidden(form, "floors", url.searchParams.get("floors"));
      var mv = form.querySelector('[name="minvol"]');
      if (mv && document.activeElement !== mv) mv.value = url.searchParams.get("minvol") || "";
    }
    var q = document.querySelector("#market-q");
    if (q && document.activeElement !== q) q.value = url.searchParams.get("bq") || "";
    var reg = document.querySelector("#market-region");
    var region = url.searchParams.get("region");
    if (reg && region) reg.value = region;
  }

  // drawGuides traces the tree's contour as one stroked SVG
  // path: down beside each visible row, stepping right 16px
  // per ancestor list, with a rounded turn wherever the path
  // enters or leaves an open branch. It redraws from whatever
  // rows are visible, so a closed branch leaves no dip behind
  // and a fetched level gains one as it unfolds.
  function drawGuides() {
    var nav = document.querySelector(".mb-tree");
    if (!nav) return;
    var svg = nav.querySelector(".mb-guides");
    var path = svg ? svg.querySelector("path") : null;
    if (!svg || !path) return;
    var navR = nav.getBoundingClientRect();
    // The guides are vertical lines along the left edge: the tree's
    // visible width is enough, and its scroll width would count the
    // svg itself, which then never shrinks back.
    svg.setAttribute("width", nav.clientWidth);
    svg.setAttribute("height", nav.scrollHeight);
    svg.setAttribute("viewBox", "0 0 " + nav.clientWidth + " " + nav.scrollHeight);
    var stops = [];
    var rows = nav.querySelectorAll(".mb-row");
    for (var i = 0; i < rows.length; i++) {
      var rr = rows[i].getBoundingClientRect();
      if (rr.height === 0) continue;
      var depth = 0, el = rows[i].parentElement;
      while (el && el !== nav) {
        if (el.tagName === "UL") depth++;
        el = el.parentElement;
      }
      stops.push({
        x: 0.5 + (depth - 1) * 16,
        top: rr.top - navR.top + nav.scrollTop,
        bottom: rr.bottom - navR.top + nav.scrollTop
      });
    }
    if (!stops.length) {
      path.setAttribute("d", "");
      return;
    }
    var R = 5, d = "M " + stops[0].x + " " + stops[0].top;
    var cx = stops[0].x, cy = stops[0].top;
    for (var i = 0; i < stops.length; i++) {
      var s = stops[i], next = stops[i + 1];
      var endY = s.bottom;
      if (next && next.x !== s.x) endY = (s.bottom + next.top) / 2 - R;
      if (endY > cy) { d += " L " + cx + " " + endY; cy = endY; }
      if (next && next.x !== s.x) {
        var sy = (s.bottom + next.top) / 2, dir = next.x > cx ? 1 : -1;
        d += " Q " + cx + " " + sy + " " + (cx + dir * R) + " " + sy;
        d += " L " + (next.x - dir * R) + " " + sy;
        d += " Q " + next.x + " " + sy + " " + next.x + " " + (sy + R);
        cx = next.x; cy = sy + R;
      }
    }
    path.setAttribute("d", d);
  }

  // slide unfolds or folds one tree level: a 130ms height
  // animation, nothing else on the page moves.
  function slide(ul, opening, li) {
    var btn = li.querySelector(":scope > .mb-row [data-browse-toggle]");
    if (btn) btn.setAttribute("aria-expanded", opening ? "true" : "false");
    if (opening) {
      li.classList.add("open");
      addAllRow(li);
    }
    if (!ul.animate) {
      ul.hidden = !opening;
      if (!opening) li.classList.remove("open");
      drawGuides();
      return;
    }
    if (opening) ul.hidden = false;
    var from = opening ? "0px" : ul.scrollHeight + "px";
    var to = opening ? ul.scrollHeight + "px" : "0px";
    var anim = ul.animate([{ height: from }, { height: to }], { duration: 130, easing: "ease-out" });
    (function track() {
      drawGuides();
      if (anim.playState === "running") requestAnimationFrame(track);
    })();
    anim.finished.then(function () {
      if (!opening) {
        ul.hidden = true;
        li.classList.remove("open");
      }
      drawGuides();
    }, function () {});
  }

  function toggleNode(btn) {
    var li = btn.closest(".mb-node");
    if (!li) return;
    var ul = li.querySelector(":scope > ul.mb-children");
    if (li.classList.contains("open")) {
      if (ul) slide(ul, false, li);
      else {
        li.classList.remove("open");
        btn.setAttribute("aria-expanded", "false");
      }
      return;
    }
    if (ul) {
      slide(ul, true, li);
      return;
    }
    var link = li.querySelector("a[data-browse-link]");
    var region = "";
    if (link) region = new URL(link.href).searchParams.get("region") || "";
    btn.disabled = true;
    fetch("/market/browse-children?group=" + encodeURIComponent(li.getAttribute("data-group")) + "&region=" + encodeURIComponent(region), { credentials: "same-origin" })
      .then(function (r) {
        if (!r.ok) throw new Error("status " + r.status);
        return r.text();
      })
      .then(function (html) {
        var holder = document.createElement("div");
        holder.innerHTML = html;
        var fresh = holder.querySelector("ul.mb-children");
        if (!fresh) return;
        fresh.hidden = true;
        li.appendChild(fresh);
        slide(fresh, true, li);
      })
      .catch(function () { /* the level simply stays closed */ })
      .then(function () { btn.disabled = false; });
  }

  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-browse-toggle]");
    if (btn) {
      e.preventDefault();
      toggleNode(btn);
      return;
    }
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    // Narrow, the list's back link returns to the tree as the reader
    // left it (open branches and all) instead of loading a fresh,
    // folded one.
    var back = e.target.closest(".mb-console .l-back");
    if (back && onePane(back.closest(".l-console"))) {
      e.preventDefault();
      e.stopPropagation();
      var bq = new URLSearchParams(location.search);
      var keep = new URLSearchParams();
      ["region", "sort", "floors"].forEach(function (k) { if (bq.get(k)) keep.set(k, bq.get(k)); });
      var qs = keep.toString();
      loadItems("/market/" + (qs ? "?" + qs : ""), true);
      return;
    }
    var a = e.target.closest("a[data-browse-link]");
    if (!a) return;
    e.preventDefault();
    e.stopPropagation();
    var li = a.closest(".mb-node");
    var tgl = li && !li.classList.contains("mb-all") ? li.querySelector(":scope > .mb-row [data-browse-toggle]") : null;
    if (tgl && a.closest(".mb-tree") && onePane(a.closest(".l-console"))) {
      // Narrow, a category with subcategories unfolds or folds in
      // place; its "All items" row opens the list.
      toggleNode(tgl);
      return;
    }
    if (tgl && !li.classList.contains("open")) toggleNode(tgl);
    loadItems(a.href, true);
  }, true);

  document.addEventListener("submit", function (e) {
    var sf = e.target.closest("#market-search");
    if (sf) {
      // On the browser page the search filters the list in
      // place, keeping the category, sort and volume state;
      // anywhere else the form submits as it always has.
      if (!document.querySelector("[data-browse-items]")) return;
      e.preventDefault();
      e.stopPropagation();
      var params = new URLSearchParams(location.search);
      var input = sf.querySelector('[name="q"]');
      var q = input ? input.value.trim() : "";
      if (q) params.set("bq", q);
      else params.delete("bq");
      params.delete("q");
      params.delete("page");
      loadItems("/market/?" + params.toString(), true);
      return;
    }
    var form = e.target.closest("form[data-browse-form]");
    if (!form) return;
    e.preventDefault();
    e.stopPropagation();
    var params = new URLSearchParams(new FormData(form));
    params.forEach(function (v, k) { if (v === "") params.delete(k); });
    var mode = form.dataset.live === "1" ? "replace" : true;
    delete form.dataset.live;
    loadItems("/market/?" + params.toString(), mode);
  }, true);

  document.addEventListener("evesynapse:content-ready", function () {
    addAllRows();
    drawGuides();
  });
  addAllRows();
  window.addEventListener("resize", drawGuides);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(drawGuides);
  drawGuides();

  // The volume field applies after a short pause in typing.
  var typing = null;
  document.addEventListener("input", function (e) {
    var form = e.target.closest("form[data-browse-form]");
    if (!form || e.target.name !== "minvol") return;
    clearTimeout(typing);
    typing = setTimeout(function () { form.dataset.live = "1"; form.requestSubmit(); }, 350);
  });

  // ---- Order Book Explorer filters (security band + station/system) ----
  // Each book pane holds ten entries and scrolls the rest: the box
  // is sized from its own header plus its first ten visible rows,
  // so both sides hold ten however their rows wrap. Without
  // script the panes simply grow to their full lists.
  function sizeOrderBookPanes() {
    // The lock is page-wide on purpose: both sides share one
    // height, so every re-run measures the pair.
    var panes = document.querySelectorAll(".mkt-book-pane > .tw");
    // Both sides share one height, the taller side's ten, so a
    // thin book never sits lopsided next to a full one.
    var heights = [];
    for (var i = 0; i < panes.length; i++) {
      var wrap = panes[i];
      var table = wrap.querySelector("table");
      if (!table) continue;
      var height = 0;
      var head = table.querySelector("thead");
      if (head) height += head.getBoundingClientRect().height;
      var shown = 0;
      var rows = table.querySelectorAll("tbody tr");
      for (var r = 0; r < rows.length && shown < 10; r++) {
        if (rows[r].hidden) continue;
        height += rows[r].getBoundingClientRect().height;
        shown++;
      }
      if (shown) {
        height += wrap.offsetHeight - wrap.clientHeight;
        heights.push(Math.ceil(height));
      }
    }
    if (!heights.length) return;
    var locked = Math.max.apply(null, heights) + "px";
    for (var j = 0; j < panes.length; j++) {
      // Skip a pane already at this lock: setting it again only
      // churns layout observers for no new information.
      if (panes[j].style.maxHeight === locked && panes[j].style.minHeight === locked) continue;
      panes[j].style.minHeight = locked;
      panes[j].style.maxHeight = locked;
    }
  }

  function applyOrderBookFilters() {
    var explorer = document.getElementById("mkt-order-book");
    if (!explorer) return;
    var activeBtn = document.querySelector('[data-sec-filter][aria-selected="true"]');
    var sec = activeBtn ? activeBtn.getAttribute("data-sec-filter") : "all";
    var searchInput = document.querySelector("[data-book-filter]");
    var q = searchInput ? searchInput.value.trim().toLowerCase() : "";

    explorer.querySelectorAll("tr[data-sec-band]").forEach(function (tr) {
      var rowSec = tr.getAttribute("data-sec-band") || "all";
      var rowLoc = (tr.getAttribute("data-loc-text") || "").toLowerCase();
      var secMatch = sec === "all" || rowSec === sec;
      var locMatch = !q || rowLoc.indexOf(q) >= 0;
      tr.hidden = !(secMatch && locMatch);
    });
    sizeOrderBookPanes(explorer);
  }

  function setWatchlistOpen(open) {
    var con = document.querySelector(".mkt-console");
    if (!con) return;
    con.setAttribute("data-depth", open ? "2" : "1");
    var btn = document.querySelector("[data-watchlist-open]");
    if (btn) btn.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) {
      var wl = document.getElementById("market-watchlist");
      if (wl) {
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: wl } }));
      }
    }
  }

  function syncWatchlistHash() {
    if (location.hash === "#market-watchlist") {
      setWatchlistOpen(true);
    }
  }

  document.addEventListener("click", function (e) {
    var secBtn = e.target.closest("[data-sec-filter]");
    if (secBtn) {
      e.preventDefault();
      document.querySelectorAll("[data-sec-filter]").forEach(function (b) {
        b.setAttribute("aria-selected", b === secBtn ? "true" : "false");
      });
      applyOrderBookFilters();
      return;
    }
    var wlOpen = e.target.closest("[data-watchlist-open]");
    if (wlOpen) {
      var con = document.querySelector(".mkt-console");
      if (con) {
        e.preventDefault();
        setWatchlistOpen(con.getAttribute("data-depth") !== "2");
      }
      return;
    }
    var wlClose = e.target.closest("[data-watchlist-close]");
    if (wlClose) {
      e.preventDefault();
      setWatchlistOpen(false);
      if (location.hash === "#market-watchlist" && history.replaceState) {
        history.replaceState(history.state, "", location.pathname + location.search);
      }
      return;
    }
  });

  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      var con = document.querySelector(".mkt-console");
      if (con && con.getAttribute("data-depth") === "2") {
        setWatchlistOpen(false);
      }
    }
  });

  document.addEventListener("evesynapse:content-ready", syncWatchlistHash);
  syncWatchlistHash();

  document.addEventListener("input", function (e) {
    if (e.target.matches("[data-book-filter]")) {
      applyOrderBookFilters();
    }
  });

  sizeOrderBookPanes();
  document.addEventListener("evesynapse:content-ready", function () {
    sizeOrderBookPanes();
  });
  var paneResize = null;
  window.addEventListener("resize", function () {
    clearTimeout(paneResize);
    paneResize = setTimeout(sizeOrderBookPanes, 150);
  });
  window.addEventListener("load", sizeOrderBookPanes);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(sizeOrderBookPanes);
  // Row heights settle after the first measure (webfonts arrive,
  // the sidebar lands, wrapping changes): watch the tables and
  // re-lock whenever their height moves. Setting the lock never
  // moves a table, it only clips its box, and the value guard
  // above absorbs the one extra pass a new scrollbar causes.
  if ("ResizeObserver" in window) {
    var paneWatch = new ResizeObserver(function () { sizeOrderBookPanes(); });
    document.querySelectorAll(".mkt-book-pane > .tw table").forEach(function (t) { paneWatch.observe(t); });
  }
  // ---- Live market (the item page's stream) ----
  // On an item page the console carries the type and region; a
  // stream to /market/stream keeps the page current as region
  // sweeps land. A "market" event refreshes the statistics table
  // and the region strip; a "book" event carries the sweep's stored
  // top of the book and the best-price figures, rendered by the
  // server from the page's own templates. Within the window the
  // sweep covers (best price to the worst stored order), new orders
  // slot in by price and stay highlighted until seen, changed ones
  // flash, and filled ones drop out; deeper rows the page loaded
  // stay as they are. Changed figures along the top flash, tinted
  // by direction. A side with no orders keeps the row the server
  // rendered: its next load shows "No orders".
  var liveSource = null;
  var liveURL = "";

  function closeLiveMarket() {
    if (liveSource) {
      liveSource.close();
      liveSource = null;
      liveURL = "";
    }
  }

  function liveRoot(ev) {
    var root = document.querySelector("[data-market-live]");
    if (!root || !ev || ev.type == null) return null;
    if (String(ev.type) !== root.getAttribute("data-type-id")) return null;
    if (String(ev.region) !== root.getAttribute("data-region-id")) return null;
    return root;
  }

  // setLive writes a value into a cell and flashes it when it moved.
  function setLive(cell, text) {
    if (!cell || text == null || cell.textContent === text) return;
    cell.textContent = text;
    window.esLive.flash(cell, "");
  }

  function applyMarketEvent(ev) {
    if (!liveRoot(ev)) return;
    var fields = ["typical", "average", "best", "far", "edge", "dev", "orders", "volume"];
    ["sell", "buy"].forEach(function (side) {
      var row = document.querySelector('[data-live-side="' + side + '"]');
      if (!row || !ev[side] || ev[side].orders === "0") return;
      fields.forEach(function (f) {
        setLive(row.querySelector('[data-live-field="' + f + '"]'), ev[side][f]);
      });
    });
  }

  // applyKPIs swaps in the best-price figures that changed and
  // flashes their value, up or down.
  function applyKPIs(root, kpis) {
    Object.keys(kpis || {}).forEach(function (name) {
      var card = root.querySelector('[data-kpi="' + name + '"]');
      if (!card) return;
      var holder = document.createElement("div");
      holder.innerHTML = kpis[name];
      if (holder.textContent.replace(/\s+/g, " ").trim() === card.textContent.replace(/\s+/g, " ").trim()) return;
      var oldV = card.querySelector("[data-raw]");
      var was = oldV ? +oldV.getAttribute("data-raw") : 0;
      card.innerHTML = kpis[name];
      var v = card.querySelector("[data-raw]");
      if (!v) return;
      var now = +v.getAttribute("data-raw");
      window.esLive.flash(v, was && now ? (now > was ? "up" : now < was ? "down" : "") : "");
    });
  }

  function rowFrom(html) {
    var holder = document.createElement("tbody");
    holder.innerHTML = html;
    return holder.firstElementChild;
  }

  // applyBookSide merges one side's streamed rows into its table. The
  // server renders every row in the window, its "vs best" cell
  // included, so a kept row takes that cell from its streamed copy:
  // the page works nothing out itself.
  function applyBookSide(side, rows) {
    var body = document.querySelector('[data-book-rows="' + side + '"]');
    if (!body || !rows || !rows.length) return;
    var isBuy = side === "buy";
    var worse = function (a, b) { return isBuy ? a < b : a > b; };
    var edge = rows[rows.length - 1].price;
    var incoming = {};
    rows.forEach(function (r) { incoming[r.key] = r; });
    body.querySelectorAll("tr:not([data-ok])").forEach(function (tr) { tr.remove(); });
    var have = {};
    body.querySelectorAll("tr[data-ok]").forEach(function (tr) {
      var key = tr.getAttribute("data-ok");
      var price = +tr.getAttribute("data-price");
      if (!incoming[key] && !worse(price, edge)) {
        window.esLive.drop(tr);
        tr.remove();
        return;
      }
      have[key] = tr;
    });
    rows.forEach(function (r) {
      var next = rowFrom(r.html);
      if (!next) return;
      var cur = have[r.key];
      if (cur) {
        var oldVs = cur.querySelector(".mkt-col-vs"), newVs = next.querySelector(".mkt-col-vs");
        if (oldVs && newVs) oldVs.textContent = newVs.textContent;
        var oldVol = cur.children[2], newVol = next.children[2];
        if (oldVol && newVol && oldVol.textContent !== newVol.textContent) {
          var was = +oldVol.textContent.replace(/[^0-9.]/g, ""), now = +newVol.textContent.replace(/[^0-9.]/g, "");
          oldVol.textContent = newVol.textContent;
          window.esLive.flash(oldVol, now > was ? "up" : now < was ? "down" : "");
        }
        return;
      }
      var after = null;
      var trs = body.querySelectorAll("tr[data-ok]");
      for (var i = 0; i < trs.length; i++) {
        if (worse(+trs[i].getAttribute("data-price"), r.price)) {
          after = trs[i];
          break;
        }
      }
      body.insertBefore(next, after);
      window.esLive.mark(next);
    });
  }

  function applyBookEvent(ev) {
    var root = liveRoot(ev);
    if (!root) return;
    applyKPIs(root, ev.kpis);
    document.querySelectorAll("[data-book-swept]").forEach(function (el) { window.esLive.retime(el, ev.at); });
    applyBookSide("sell", ev.sells);
    applyBookSide("buy", ev.buys);
    applyOrderBookFilters();
  }

  function openLiveMarket() {
    var root = document.querySelector("[data-market-live]");
    if (!root) {
      closeLiveMarket();
      return;
    }
    var url = "/market/stream?region=" + encodeURIComponent(root.getAttribute("data-region-id")) +
      "&type=" + encodeURIComponent(root.getAttribute("data-type-id"));
    if (liveSource && liveURL === url) return;
    closeLiveMarket();
    liveURL = url;
    liveSource = window.esLive.stream(url, document.querySelector("#mkt-order-book [data-live-pill]"), {
      market: applyMarketEvent,
      book: applyBookEvent
    });
  }

  document.addEventListener("evesynapse:content-ready", openLiveMarket);
  document.addEventListener("evesynapse:content-will-swap", closeLiveMarket);
  openLiveMarket();
})();
