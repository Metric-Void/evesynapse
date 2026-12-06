// Sector HMAP: the filter box dims the map's tiles that miss what is
// typed, as it hides the table's rows (the shared data-table-filter
// does the table). Without JavaScript the box submits and the server
// filters both. Wired on load and on every content swap, once per box.
//
// Live: while the page is open it listens to /market/stream/heat for
// its region, with the usual Live pill. Each time a hub sweep rewrites
// the region's tiles the page fetches its own render again and swaps
// the summary, the map and table, and the open item in place. The
// table keeps its sort, the filter is applied again, and tiles and
// rows whose estimated value moved flash up or down.
(function () {
  "use strict";
  if (window.esHeatmap) return;
  window.esHeatmap = true;

  function filterBox() {
    return document.querySelector("input[data-hm-filter]");
  }

  // Both maps: the landscape one and the portrait one phones see. The
  // tiles are looked up each time, as a live refresh replaces them.
  function applyFilter() {
    var box = filterBox();
    if (!box) return;
    var q = box.value.trim().toLowerCase();
    document.querySelectorAll(".hm-map .hm-tile").forEach(function (t) {
      var hay = (t.getAttribute("data-search") || "").toLowerCase();
      t.classList.toggle("hm-dim", q !== "" && hay.indexOf(q) === -1);
    });
  }

  // The estimated values on screen, keyed by where each sits (wide
  // map, tall map, table) and its type.
  function values() {
    var out = {};
    var body = document.getElementById("hm-body");
    if (!body) return out;
    body.querySelectorAll("[data-type-id][data-v]").forEach(function (el) {
      var where = el.closest(".hm-map--tall") ? "t" : el.closest(".hm-map") ? "w" : "r";
      out[where + el.getAttribute("data-type-id")] = { v: parseFloat(el.getAttribute("data-v")), el: el };
    });
    return out;
  }

  function flashMoved(before) {
    if (!window.esLive) return;
    var after = values();
    Object.keys(after).forEach(function (k) {
      var was = before[k], now = after[k];
      if (!was || !(was.v > 0) || !(now.v > 0) || was.v === now.v) return;
      window.esLive.flash(now.el, now.v > was.v ? "up" : "down");
    });
  }

  // The table keeps its element (the shared filter holds it) and takes
  // the fresh rows, then its sort is applied again.
  function swapTable(cur, next) {
    var oldTable = cur.querySelector("#hm-table");
    var newTable = next.querySelector("#hm-table");
    if (!oldTable || !newTable || !newTable.tBodies[0]) return null;
    var sorted = oldTable.querySelector("thead th[aria-sort]");
    var sort = sorted ? { col: sorted.cellIndex, dir: sorted.getAttribute("aria-sort") } : null;
    if (oldTable.tBodies[0]) oldTable.replaceChild(newTable.tBodies[0], oldTable.tBodies[0]);
    else oldTable.appendChild(newTable.tBodies[0]);
    newTable.parentNode.replaceChild(oldTable, newTable);
    return sort;
  }

  function resort(sort) {
    var table = document.getElementById("hm-table");
    if (!sort || !table) return;
    var th = table.tHead && table.tHead.rows[0] ? table.tHead.rows[0].cells[sort.col] : null;
    if (!th) return;
    Array.prototype.forEach.call(th.parentNode.cells, function (c) { c.removeAttribute("aria-sort"); });
    for (var n = 0; n < 2 && th.getAttribute("aria-sort") !== sort.dir; n++) th.click();
  }

  var busy = false, again = false;
  function refresh() {
    if (!window.fetch || !window.DOMParser) return;
    if (busy) { again = true; return; }
    busy = true;
    window.fetch(window.location.pathname + window.location.search, {
      credentials: "same-origin",
      headers: { "X-Requested-With": "fetch" }
    }).then(function (resp) {
      if (!resp.ok) throw new Error("status " + resp.status);
      return resp.text();
    }).then(function (html) {
      var doc = new window.DOMParser().parseFromString(html, "text/html");
      var before = values();
      var focused = document.activeElement && document.activeElement.closest ? document.activeElement.closest("#hm-body [data-type-id]") : null;
      var focusKey = focused ? (focused.closest(".hm-map--tall") ? ".hm-map--tall " : focused.closest(".hm-map") ? ".hm-map--wide " : "#hm-table ") + '[data-type-id="' + focused.getAttribute("data-type-id") + '"]' : "";
      var sort = null;
      ["hm-sum", "hm-body", "hm-insp"].forEach(function (id) {
        var cur = document.getElementById(id), next = doc.getElementById(id);
        if (!cur || !next) return;
        next = document.importNode(next, true);
        if (id === "hm-body") sort = swapTable(cur, next);
        cur.parentNode.replaceChild(next, cur);
      });
      resort(sort);
      var box = filterBox();
      if (box && box.value) box.dispatchEvent(new Event("input", { bubbles: true }));
      else applyFilter();
      flashMoved(before);
      if (focusKey) {
        var back = document.querySelector(focusKey);
        if (back && back.focus) back.focus({ preventScroll: true });
      }
      var root = document.getElementById("hm-body");
      if (root) document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: root, part: true } }));
    }).catch(function () {
      // A failed refresh is not news: the next sweep tries again.
    }).then(function () {
      busy = false;
      if (again) { again = false; refresh(); }
    });
  }

  var source = null, sourceURL = "";
  function closeLive() {
    if (source) source.close();
    source = null;
    sourceURL = "";
  }
  function openLive() {
    var root = document.querySelector("[data-hm-live]");
    if (!root || !window.esLive) { closeLive(); return; }
    var url = "/market/stream/heat?region=" + encodeURIComponent(root.getAttribute("data-region-id") || "");
    if (source && sourceURL === url) return;
    closeLive();
    sourceURL = url;
    source = window.esLive.stream(url, root.querySelector("[data-live-pill]"), { sweep: refresh });
  }

  function init() {
    var box = filterBox();
    if (box && !box.dataset.hmWired) {
      box.dataset.hmWired = "1";
      box.addEventListener("input", applyFilter);
    }
    applyFilter();
    openLive();
  }
  init();
  document.addEventListener("evesynapse:content-ready", init);
  document.addEventListener("evesynapse:content-will-swap", closeLive);
})();
