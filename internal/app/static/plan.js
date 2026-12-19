// plan.js, the build planner's client side. It reads the plan
// data the page carries (#plan-data; ?format=json when absent),
// renders the four tabs, and recomputes on make/buy toggles without
// a round trip.
//
// This file mirrors server formulas, on purpose, so a toggle
// recomputes live. Each mirror names its Go twin, and a change to
// either side must change both:
//   decide/compute      buildplanner/payload.go planRollup (buyNode, add)
//                       and planFinishPreset (value, profit, margin)
//   schedule            planSchedule
//   renderHeader        planHeaderLines and planVerdictLine
//   iskC, dur           iskCompactCents, humanDuration
// Per-node figures (costs, fees, times) are the server's, never
// recomputed here. The payload carries the server's preset totals;
// presets are checked against them exactly (integer cents, whole
// seconds) and any mismatch locks the page to server totals with a
// visible flag, so a drifted mirror shows server truth instead of
// an invented number.
//
// Markup rules (CSP): no inline styles or handlers anywhere.
// Geometry rides geo classes (geo.css); all listeners attach here.

(function () {
"use strict";

// geo: the classes that size or place an element (geo.css), the
// same as the server's geo template function (ui_geometry.go): prop
// is w or h (percent, held to 0 to 100 by the sheet), l or t
// (percent), or r (degrees); v is kept to a tenth.
function geo(prop, v) {
  var n = Number(v);
  if (!isFinite(n) || prop.length !== 1 || "whltr".indexOf(prop) < 0) return "";
  var t = Math.min(Math.round(Math.abs(n) * 10), 9999);
  var b = "g" + prop, out = b;
  if (n < 0 && t > 0) out += " " + b + "-n";
  [["h", 1000], ["t", 100], ["u", 10], ["d", 1]].forEach(function (p) {
    var d = Math.floor(t / p[1]) % 10;
    if (d) out += " " + b + "-" + p[0] + d;
  });
  return out;
}

// The plan section is looked up on every init, never kept from the
// first run: the script loads with any planner page, including the
// search page that has no plan, and an in-page swap replaces #plan.
var section = null;

function $(id) { return document.getElementById(id); }

// --- formatting (mirrors Go: iskCompactCents, humanDuration) ---
function iskC(cents) {
  var v = cents / 100;
  if (window.EveSynapseContent && window.EveSynapseContent.iskCompact) {
    return window.EveSynapseContent.iskCompact(v) + " ISK";
  }
  return (v < 0 ? "-" : "") + Math.abs(v).toFixed(2) + " ISK";
}

function intF(n) { return n.toLocaleString("en-US"); }

function dur(sec) {
  if (sec < 60) return "<1m";
  var days = Math.floor(sec / 86400);
  var hours = Math.floor((sec % 86400) / 3600);
  var mins = Math.floor((sec % 3600) / 60);
  if (days > 0) return days + "d " + hours + "h";
  if (hours > 0) return hours + "h " + mins + "m";
  return mins + "m";
}

function esc(s) {
  return String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;")
    .replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
}

// --- state ---
var P = null;             // payload
var preset = "optimized";  // optimized | full | buycomp
var overrides = {};       // path -> true (buy) | false (build)
var collapsed = {};       // path -> true
var pathAnc = {};         // paths on the selected node's ancestor chain
var pathDesc = {};        // paths under the selected node
var revealPath = null;    // a card to scroll into view after this render
// The columnar map needs width; in a narrow plan the tree keeps the
// classic indented card stack instead. The measure is the plan's
// own box, not the window (the layout framework's first rule): the
// sidebar opening or closing changes the room the map has.
var LIST_BELOW_REM = 60;
function remPx() {
  try {
    return parseFloat(window.getComputedStyle(document.documentElement).fontSize) || 16;
  } catch (e) { return 16; }
}
function listMode() {
  var box = section || (typeof document !== "undefined" && document.getElementById ? document.getElementById("plan") : null);
  var w = box ? box.clientWidth : 0;
  if (typeof w === "number" && w > 0) return w < LIST_BELOW_REM * remPx();
  // Not laid out (a test, a hidden tab): fall back to the window.
  return !!(typeof window !== "undefined" && window.matchMedia &&
    window.matchMedia("(max-width: " + LIST_BELOW_REM + "rem)").matches);
}
var selected = "0";       // path
var custom = null;        // the server's totals for the current overrides
var customSeq = 0;        // drops a stale answer when overrides change fast
var judgeDocWired = false; // one outside-click closer for every reboot

function planURL() {
  var sp = new URLSearchParams(window.location.search);
  sp.set("format", "json");
  return window.location.pathname + "?" + sp.toString();
}

// Assign stable index paths (root "0", kids "0.0"...) for masks.
function assignPaths(node, path) {
  node.path = path;
  (node.kids || []).forEach(function (k, i) { assignPaths(k, path + "." + i); });
}

function findNode(path) {
  var parts = path.split(".").slice(1).map(Number);
  var n = P.root;
  for (var i = 0; i < parts.length; i++) {
    n = (n.kids || [])[parts[i]];
    if (!n) return null;
  }
  return n;
}

// --- decisions for display: which way each node goes under the
// current mask (mirrors Go planRollup.buyNode). Every figure comes
// from the server (planTotalsFor); this page does no money math. ---
function decide(n, isRoot, mask) {
  if (n.short <= 0) return "have";
  if (!n.build) return "buy";
  if (mask.overrides.hasOwnProperty(n.path))
    return mask.overrides[n.path] ? "buy" : "build";
  if (mask.preset === "full") return "build";
  if (mask.preset === "buycomp") return isRoot ? "build" : "buy";
  // optimized
  return (n.deltaOn && n.delta < 0 && n.known) ? "buy" : "build";
}

// --- current view: the server's preset totals, or its custom totals
// for the reader's overrides (refreshCustom) ---
function serverTotals(name) {
  return name === "full" ? P.full : name === "buycomp" ? P.buyComp : P.optimized;
}

function currentMask() { return { preset: preset, overrides: overrides }; }

function hasOverrides() {
  for (var k in overrides) if (overrides.hasOwnProperty(k)) return true;
  return false;
}

function currentTotals() {
  if (!hasOverrides()) return serverTotals(preset);
  return custom || serverTotals(preset);
}

// refreshCustom asks the server for the totals under the reader's
// overrides (?pmask=&ov=, buildplanner planMaskFromQuery) and renders
// them: the server is the one compute path. Until the answer lands the
// page keeps showing what it had.
function refreshCustom() {
  var seq = ++customSeq;
  if (!hasOverrides()) { custom = null; renderAll(); return; }
  var ov = [];
  for (var k in overrides) if (overrides.hasOwnProperty(k)) ov.push(k + ":" + (overrides[k] ? "b" : "m"));
  var url = planURL() + "&pmask=" + encodeURIComponent(preset) + "&ov=" + encodeURIComponent(ov.join(","));
  var flag = $("plan-serverflag");
  if (flag) flag.hidden = false;
  fetch(url, { headers: { Accept: "application/json" } }).then(function (r) {
    if (!r.ok) throw new Error("plan data unavailable");
    return r.json();
  }).then(function (payload) {
    if (seq !== customSeq || !payload || !payload.custom) return;
    custom = normalizeTotals(payload.custom);
    if (flag) flag.hidden = true;
    renderAll();
  }).catch(function () {
    if (seq === customSeq && flag) flag.hidden = true;
  });
}

// Server structs name it valueKnown; the renderers read known.
function normalizeTotals(t) {
  t.known = !!t.valueKnown;
  if (!t.shopping) t.shopping = [];
  if (!t.jobs) t.jobs = [];
  return t;
}

// --- header ---
function setText(id, s) { var el = $(id); if (el) el.textContent = s; }

function renderHeader(t) {
  var landedSub = "materials";
  if (t.feesKnown && t.fees > 0) landedSub = "materials + fees";
  else if (!t.feesKnown) landedSub = "materials (fees unknown)";
  setText("plan-landed", t.complete ? iskC(t.landed) : "partial");
  setText("plan-landed-sub", t.complete ? landedSub : landedSub + " · some prices missing");
  setText("plan-value", t.known ? iskC(t.value) : "—");
  var marginCls = "";
  if (t.profKnown) {
    setText("plan-margin", (t.profit > 0 ? "+" : "") + iskC(t.profit));
    marginCls = t.profit > 0 ? "pos" : t.profit < 0 ? "neg" : "";
    var sub = "";
    if (t.value > 0) sub = t.marginPct.toFixed(1) + "% of market value";
    if (t.elapsed > 0) {
      sub += (sub ? " · " : "") + iskC(t.perHour) + "/hour";
    }
    setText("plan-margin-sub", sub);
  } else {
    setText("plan-margin", "—");
    setText("plan-margin-sub", "needs full prices");
  }
  // The tile keeps its own class; the margin colour rides beside it.
  [["plan-margin", "l-stat-value"], ["plan-margin-sub", "l-stat-sub"]].forEach(function (pair) {
    var el = $(pair[0]);
    if (el) el.className = pair[1] + (marginCls ? " " + marginCls : "");
  });
  // Mirrors Go planVerdictLine. A scenario that buys the finished
  // product states no saving: it says to buy, and why when the
  // market price is what decided it (a manual override may buy a
  // product that is cheaper to build).
  var verdict = $("plan-verdict");
  if (verdict) {
    if (t.rootBought) {
      verdict.textContent = (P.root.deltaOn && P.root.delta < 0) ?
        "Buy it on the market: building costs more" :
        "This scenario buys the finished product outright";
      verdict.className = "plan-verdict buy";
      verdict.hidden = false;
    } else if (t.known && t.profKnown) {
      verdict.textContent = t.profit >= 0 ? "Building saves " + iskC(t.profit) : "Buying saves " + iskC(-t.profit);
      verdict.className = "plan-verdict " + (t.profit >= 0 ? "build" : "buy");
      verdict.hidden = false;
    } else {
      verdict.hidden = true;
    }
  }
  setText("plan-elapsed", dur(t.elapsed));
  setText("plan-elapsed-sub", "critical path · " + P.slots + " slots");
}

// --- tabs and presets ---
function showTab(name) {
  ["tree", "time", "buy", "cost"].forEach(function (n) {
    var panel = $("plan-tab-" + n);
    if (panel) panel.hidden = n !== name;
  });
  section.querySelectorAll("[data-plan-tab]").forEach(function (btn) {
    var on = btn.getAttribute("data-plan-tab") === name;
    btn.setAttribute("aria-selected", on ? "true" : "false");
    if (on) btn.setAttribute("data-active", "1");
    else btn.removeAttribute("data-active");
  });
  if (name === "tree" && window.EveSynapseChainMap) {
    var cols = document.querySelector("#plan-map .plan-map-cols");
    if (cols) {
      requestAnimationFrame(function () {
        window.EveSynapseChainMap.draw(cols, {
          stageSel: ".plan-stage",
          nodeSel: ".plan-node[data-path]",
          idAttr: "data-path",
          parentAttr: "data-parent",
          scrollSel: ".plan-stage-cards",
          isHi: function (pid, cid, pEl, cEl) {
            if (selected === "0") return false;
            var pOn = pEl.classList.contains("plan-onpath") || pEl.classList.contains("plan-sel");
            var cOn = cEl.classList.contains("plan-onpath") || cEl.classList.contains("plan-sel");
            return pOn && cOn;
          },
        });
      });
    }
  }
}

function setPreset(name) {
  preset = name;
  overrides = {};
  syncPresetButtons();
  renderAll();
}

// --- decision map ---
// Bottleneck: a built branch whose own job runs long, over six
// hours or over a sixth of the current elapsed time.
function bottleneck(n, elapsed) {
  if (!n.build || n.short <= 0) return false;
  return n.timeSec >= 6 * 3600 || (elapsed > 0 && n.timeSec >= elapsed / 6);
}

function nodeClass(n, mask, elapsed) {
  var d = decide(n, n.path === "0", mask);
  var cls = "plan-node";
  if (d === "have") cls += " plan-have";
  else if (d === "buy" || !n.build) cls += " plan-buy";
  else cls += " plan-build";
  if (d === "build" && bottleneck(n, elapsed)) cls += " plan-risk";
  if (n.path === selected) cls += " plan-sel";
  return cls;
}

function nodeTitle(n) {
  var parts = [n.name];
  if (n.build && n.short > 0) {
    parts.push("build " + iskC(n.materials) + " + " + iskC(n.job) + " fees");
    parts.push(n.runs + " runs · " + dur(n.timeSec));
    parts.push(n.reaction ? "reaction formula" : "ME" + n.me + "/TE" + n.te + " (" + n.meSrc + ")");
    if (n.deltaOn) parts.push(n.delta >= 0 ? "building saves " + iskC(n.delta) : "buying saves " + iskC(-n.delta));
    if (n.saveKnown && n.save > 0 && n.me < 10)
      parts.push("research to ME10 saves " + iskC(n.save));
  } else if (n.short > 0) {
    parts.push("buy " + intF(n.short) + (n.known ? " × " + iskC(n.unit) : ""));
  } else {
    parts.push("covered by stock");
  }
  return parts.join(" · ");
}

function nodeCost(n, mask) {
  var d = decide(n, n.path === "0", mask);
  if (d === "have") return 0;
  var buying = !n.build || d === "buy";
  if (buying && n.build) return n.known ? n.buy : n.materials;
  return n.build ? n.buildCost : n.materials;
}

// Hidden descendants under a collapsed branch: the +N label.
function subtreeSize(n) {
  var c = 0;
  (n.kids || []).forEach(function (k) { c += 1 + subtreeSize(k); });
  return c;
}

function reactionPlanLink(n, text) {
  if (!P || !P.rxEnabled) return "";
  var href = "/industry/reactions/plan/?target=" + encodeURIComponent(n.id);
  if (n.runs && n.runs > 0) href += "&mode=runs&runs=" + encodeURIComponent(n.runs);
  if (P.rxFac) href += "&fac=" + encodeURIComponent(P.rxFac);
  if (P.market && /^\d+$/.test(String(P.market))) href += "&region=" + encodeURIComponent(P.market);
  var cls = "plan-origin-link plan-rx-link";
  var title = "Open chain in Reaction Planner";
  if (P.rxSlotsKnown) {
    if (P.rxSlotsFree > 0) {
      cls += " plan-rx-free";
      title = P.rxSlotsFree + " of " + P.rxSlotsTotal + " reaction slots free: open chain in Reaction Planner";
    } else {
      cls += " plan-rx-full";
      title = "All " + P.rxSlotsTotal + " reaction slots in use: open chain in Reaction Planner";
    }
  }
  return '<a class="' + cls + '" href="' + href + '" title="' + esc(title) + '">' + esc(text) + "</a>";
}

function nodeCard(n, mask, elapsed, maxCost, parentPath) {
  var d = decide(n, n.path === "0", mask);
  var buying = !n.build || d === "buy";
  var label = d === "have" ? "HAVE" : buying ? "BUY" : n.reaction ? "REACT" : "BUILD";
  var cost = nodeCost(n, mask);
  var pct = maxCost > 0 ? Math.round(cost / maxCost * 1000) / 10 : 0;
  var fold = "";
  // The root card is the tree itself, so collapsing it underneath
  // itself is meaningless. A fold button on the root would be dead.
  if (n.path !== "0" && n.build && n.short > 0 && (n.kids || []).length) {
    fold = ' <button type="button" class="plan-fold" data-plan-fold="' + esc(n.path) +
      '" aria-label="' + (collapsed[n.path] ? "expand" : "collapse") + " " + esc(n.name) + '">' +
      (collapsed[n.path] ? "+" + subtreeSize(n) : "–") + "</button>";
  }
  // Decision-map card: the face carries the verdict (state chip,
  // bottleneck flag, cost, and the branch's own facts), and the
  // proportional bar runs the card's full width under the text,
  // scaled against the rest of its stage and colored by the
  // decision. Depth reads from the stage column the card sits in.
  var risk = d === "build" && bottleneck(n, elapsed);
  var meta = "";
  if (d === "have") {
    meta = "<small>covered by stock</small>";
  } else if (n.build && n.short > 0) {
    meta = "<small>" + n.runs + " runs · " + dur(n.timeSec) +
      (n.deltaOn ? " · " + (n.delta >= 0 ? "building saves " : "buying saves ") + iskC(Math.abs(n.delta)) : "") + "</small>";
  } else if (n.short > 0 && n.known) {
    meta = "<small>" + intF(n.short) + " × " + iskC(n.unit) + "</small>";
  }
  // Origin line: where an unbuildable node comes from, or a direct link
  // into the Reaction Planner for reaction nodes.
  var origin = "";
  if (!n.build && n.origin === "pi") {
    origin = '<div class="plan-origin">Planetary interaction' +
      (n.originTier ? " · " + esc(n.originTier) : "") +
      ' <a class="plan-origin-link" href="/industry/pi/?product=' +
      encodeURIComponent(n.name) + '">Plan it in the PI planner</a></div>';
  } else if (n.reaction) {
    var rxLink = reactionPlanLink(n, "Reaction Planner");
    if (rxLink) origin = '<div class="plan-origin">' + rxLink + "</div>";
  } else if (!n.build && n.origin === "reaction") {
    var rxBuyLink = reactionPlanLink(n, "Open in Reaction Planner");
    origin = '<div class="plan-origin">Reaction product' + (rxBuyLink ? " " + rxBuyLink : "") + "</div>";
  }
  var bar = "";
  if (d !== "have") {
    bar = '<div class="plan-bar"><div class="plan-fill' +
      (risk ? " plan-risk" : buying ? " plan-buy" : "") +
      " " + geo("w", pct) + '"></div></div>';
  }
  var cls = nodeClass(n, mask, elapsed);
  if (pathAnc[n.path] || pathDesc[n.path]) cls += " plan-onpath";
  // Depth reads from the layout, never from padding inside the
  // card: the stage column in map mode, the indented card box
  // (the .plan-kids wrapper) in list mode.
  return '<div class="' + cls + '" data-path="' + esc(n.path) +
    (parentPath != null ? '" data-parent="' + esc(parentPath) : "") +
    '" title="' + esc(nodeTitle(n)) + '" role="button" tabindex="0">' +
    '<div class="plan-node-main">' +
    '<div class="plan-node-top"><strong>' + esc(n.name) + "</strong>" +
    '<span class="plan-chips">' +
    (n.build && n.short > 0 && n.path !== "0"
      ? '<button type="button" class="plan-chip plan-chipbtn" data-plan-toggle="' + esc(n.path) +
        '" aria-label="Toggle ' + esc(n.name) + ' between build and buy">' + esc(label) + "</button>"
      : '<span class="plan-chip">' + esc(label) + "</span>") +
    (risk ? '<span class="plan-flag">BOTTLENECK</span>' : "") + fold + "</span></div>" +
    '<div class="plan-node-meta"><span class="plan-cost">' + iskC(cost) + "</span> " + meta + "</div>" +
    origin + bar + "</div></div>";
}

// Only the root starts expanded: every branch with children
// starts collapsed, and the global buttons flip the whole map.
function defaultCollapse() {
  collapsed = {};
  (function walk(n) {
    (n.kids || []).forEach(function (k) {
      if ((k.kids || []).length) collapsed[k.path] = true;
      walk(k);
    });
  })(P.root);
}

function setAllCollapsed(on) {
  if (!P) return;
  if (on) defaultCollapse();
  else collapsed = {};
  renderMap(currentTotals());
}

// The decision map is columnar, like the approved mockup: one
// stage column per depth, the root stage on the left, inputs on
// the right. Past the components, a column follows the selection:
// it holds the children of the selected node's own branch at that
// depth, never every expanded branch at once, so a deep column
// lists one thing's inputs. A node shows when its parent is
// expanded and on the selection path; bars scale against the
// most expensive card in their stage.

function computePathSets() {
  pathAnc = {};
  pathDesc = {};
  if (!selected || !P) return;
  var parts = selected.split(".");
  for (var i = 1; i < parts.length; i++) pathAnc[parts.slice(0, i).join(".")] = true;
  var sel = findNode(selected);
  if (sel) (function walk(n) {
    (n.kids || []).forEach(function (k) { pathDesc[k.path] = true; walk(k); });
  })(sel);
}

// The narrow-screen renderer: one row per node, children as
// siblings under their parent, depth from the content indent,
// bars scaled against siblings. Same cards, same wiring.
function renderNodeList(n, mask, elapsed, maxCost) {
  var kidsHTML = "";
  var kids = n.kids || [];
  if (kids.length && !collapsed[n.path]) {
    var m = 0;
    kids.forEach(function (k) { m = Math.max(m, nodeCost(k, mask)); });
    kidsHTML = '<div class="plan-kids">' + kids.map(function (k) {
      return renderNodeList(k, mask, elapsed, m || 1);
    }).join("") + "</div>";
  }
  return nodeCard(n, mask, elapsed, maxCost, null) + kidsHTML;
}

// A re-render rebuilds the map DOM, which would otherwise reset
// every stage's scroll position to the top on each click. The
// scroll offsets are captured before the swap and restored after,
// so selecting a card never moves the map under the reader.
function captureScroll(host) {
  var s = { x: 0, tops: {} };
  var cols = host.querySelector(".plan-map-cols");
  if (cols) s.x = cols.scrollLeft || 0;
  host.querySelectorAll(".plan-stage-cards").forEach(function (el) {
    var stage = el.parentElement;
    if (stage) s.tops[stage.getAttribute("data-depth")] = el.scrollTop || 0;
  });
  return s;
}

function restoreScroll(host, s) {
  var cols = host.querySelector(".plan-map-cols");
  if (cols) cols.scrollLeft = s.x;
  host.querySelectorAll(".plan-stage-cards").forEach(function (el) {
    var stage = el.parentElement;
    var top = stage ? s.tops[stage.getAttribute("data-depth")] : 0;
    if (top) el.scrollTop = top;
  });
}

function renderMap(t) {
  var host = $("plan-map");
  if (!host || !P) return;
  var mask = currentMask();
  var root = P.root;
  computePathSets();
  var saved = captureScroll(host);
  if (listMode()) {
    host.innerHTML = renderNodeList(root, mask, t.elapsed, root.buildCost || 1);
    wireMap(host);
    finishRender(host, saved);
    return;
  }
  var stages = [];
  (function walk(n, parent) {
    var d = n.depth || 0;
    (stages[d] = stages[d] || []).push({ n: n, parent: parent });
    if (collapsed[n.path]) return;
    if (n.path !== "0" && n.path !== selected && !pathAnc[n.path]) return;
    (n.kids || []).forEach(function (k) { walk(k, n); });
  })(root, null);
  var html = '<div class="plan-map-cols">';
  stages.forEach(function (list, depth) {
    if (!list || !list.length) return;
    var max = 0;
    list.forEach(function (e) { max = Math.max(max, nodeCost(e.n, mask)); });
    html += '<section class="plan-stage' + (list.length > 10 ? " plan-stage-dense" : "") +
      '" data-depth="' + depth + '"><div class="plan-stage-cards">' +
      list.map(function (e) { return nodeCard(e.n, mask, t.elapsed, max || 1, e.parent ? e.parent.path : null); }).join("") +
      "</div></section>";
  });
  html += "</div>";
  host.innerHTML = html;
  wireMap(host);
  finishRender(host, saved);
  var cols = host.querySelector(".plan-map-cols");
  if (cols && window.EveSynapseChainMap) {
    var drawPlanWires = function () {
      window.EveSynapseChainMap.draw(cols, {
        stageSel: ".plan-stage",
        nodeSel: ".plan-node[data-path]",
        idAttr: "data-path",
        parentAttr: "data-parent",
        scrollSel: ".plan-stage-cards",
        isHi: function (pid, cid, pEl, cEl) {
          if (selected === "0") return false;
          var pOn = pEl.classList.contains("plan-onpath") || pEl.classList.contains("plan-sel");
          var cOn = cEl.classList.contains("plan-onpath") || cEl.classList.contains("plan-sel");
          return pOn && cOn;
        },
      });
    };
    window.EveSynapseChainMap.bindAutoRedraw(cols, drawPlanWires, ".plan-stage-cards");
  }
}

// Opening a branch selects it, so the column after it fills with
// that branch's children at once (deeper columns follow the
// selection). The inspector follows too.
function expandSelects(path) {
  if (listMode() || path === selected) return;
  selected = path;
  renderInspector(currentTotals());
}

// After either renderer: restore the reader's scroll position,
// then honor a pending reveal (expanding a branch scrolls its
// card into view on purpose).
function finishRender(host, saved) {
  restoreScroll(host, saved);
}

// Event wiring shared by the column map and the narrow-screen
// list: fold buttons, chip toggles, select, fold on double-click.
function wireMap(host) {
  host.querySelectorAll("[data-plan-fold]").forEach(function (btn) {
    btn.addEventListener("click", function (ev) {
      ev.stopPropagation();
      var path = btn.getAttribute("data-plan-fold");
      if (collapsed[path]) {
        delete collapsed[path];
        expandSelects(path);
      } else collapsed[path] = true;
      revealPath = path;
      renderMap(currentTotals());
    });
  });
  host.querySelectorAll("[data-plan-toggle]").forEach(function (btn) {
    btn.addEventListener("click", function (ev) {
      ev.stopPropagation();
      var path = btn.getAttribute("data-plan-toggle");
      var n = findNode(path);
      if (!n) return;
      overrides[path] = decide(n, false, currentMask()) !== "buy";
      refreshCustom();
    });
  });
  host.querySelectorAll(".plan-node").forEach(function (el) {
    function pick(ev) {
      if (ev && ev.target && ev.target.closest && ev.target.closest("a")) return;
      // Rows are siblings, so the closest card is always this
      // row's own; the guard below keeps that true if markup
      // ever nests again.
      var t = ev && ev.target && ev.target.closest ? ev.target.closest("[data-path]") : el;
      if (t && t !== el) return;
      selected = el.getAttribute("data-path");
      renderMap(currentTotals());
      renderInspector(currentTotals());
      openInspectorSheet();
    }
    el.addEventListener("click", pick);
    el.addEventListener("dblclick", function (ev) {
      // Double-click toggles the branch open/closed; a single
      // click only selects. The fold button does the same for
      // anyone who prefers it.
      var t = ev && ev.target && ev.target.closest ? ev.target.closest("[data-path]") : el;
      if (t && t !== el) return;
      var n = findNode(el.getAttribute("data-path"));
      if (!n || n.path === "0" || !(n.kids || []).length) return;
      if (collapsed[n.path]) {
        delete collapsed[n.path];
        expandSelects(n.path);
      } else collapsed[n.path] = true;
      revealPath = n.path;
      renderMap(currentTotals());
    });
    el.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); pick(ev); }
    });
  });
  if (revealPath) {
    var target = host.querySelector('[data-path="' + revealPath + '"]');
    revealPath = null;
    if (target && target.scrollIntoView) target.scrollIntoView({ block: "nearest", inline: "nearest" });
  }
}

// --- inspector ---
// On a phone the inspector is a bottom sheet (the shell's phone
// sheets): a pick opens it where the reader is, instead of updating
// a pane far below the tree. Off the phone band its trigger stays
// hidden and the inspector sits beside or under the tree.
function openInspectorSheet() {
  var trigger = document.querySelector ? document.querySelector('[data-sheet-open="plan-insp-sheet"]') : null;
  if (trigger && !trigger.hidden && trigger.click) trigger.click();
}

function renderInspector(t) {
  var host = $("plan-inspector");
  if (!host) return;
  var n = findNode(selected) || P.root;
  var mask = currentMask();
  var d = decide(n, n.path === "0", mask);
  var html = "<h4>Node inspector</h4>";
  html += "<p><strong>" + esc(n.name) + "</strong><br><small>" +
    esc(n.path === "0" ? "final assembly" : "depth " + n.depth) + "</small></p>";
  if (n.build && n.short > 0 && n.path !== "0") {
    var buying = d === "buy";
    html += '<div class="plan-pick" role="group" aria-label="Make or buy">' +
      '<button type="button" data-plan-make="build"' + (buying ? "" : ' data-active="1"') + ">Build</button>" +
      '<button type="button" data-plan-make="buy"' + (buying ? ' data-active="1"' : "") + ">Buy</button></div>";
  }
  var rows = [];
  if (n.build && n.short > 0) {
    rows.push(["Branch cost", iskC(n.materials)]);
    rows.push(["Fees", n.jobKnown ? iskC(n.job) : "unknown"]);
    rows.push(["Duration", dur(n.timeSec)]);
    if (n.reaction) rows.push(["Formula", "Reaction: runs in the plan's refinery, no ME or TE"]);
    else rows.push(["Blueprint", "ME" + n.me + " / TE" + n.te + " (" + esc(n.meSrc) + ")"]);
    // A reaction formula cannot be researched: no opportunity row.
    if (!n.reaction && n.saveKnown && n.save > 0 && n.me < 10)
      rows.push(["Blueprint opportunity", "Research to ME10 saves " + iskC(n.save) + " on this build."]);
    else if (!n.reaction && n.me >= 10)
      rows.push(["Blueprint opportunity", "Already at ME10: nothing left to research here."]);
    if (n.deltaOn)
      rows.push(["Buy vs build", n.delta >= 0 ? "Building saves " + iskC(n.delta) : "Buying saves " + iskC(-n.delta)]);
  } else if (n.short > 0) {
    rows.push(["To buy", intF(n.short) + (n.known ? " × " + iskC(n.unit) + " = " + iskC(n.materials) : " · no price data")]);
  } else {
    rows.push(["Stock", "Covered by stock on hand."]);
  }
  html += '<table class="stat-table"><tbody>' + rows.map(function (r) {
    return "<tr><td>" + esc(r[0]) + "</td><td>" + esc(r[1]) + "</td></tr>";
  }).join("") + "</tbody></table>";
  if ((n.reaction || n.origin === "reaction") && P && P.rxEnabled) {
    html += '<p class="plan-rx-insp">' + reactionPlanLink(n, "Open chain in Reaction Planner") + "</p>";
  }
  host.innerHTML = html;
  host.querySelectorAll("[data-plan-make]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      overrides[n.path] = btn.getAttribute("data-plan-make") === "buy";
      refreshCustom();
    });
  });
}

// --- timeline ---
function renderGantt(t) {
  var host = $("plan-gantt");
  if (!host) return;
  if (!t.jobs.length) {
    host.innerHTML = "<p><small>No build jobs under this scenario: everything is bought or on hand.</small></p>";
    return;
  }
  var span = t.elapsed > 0 ? t.elapsed : 1;
  var weeks = Math.max(1, Math.ceil(t.elapsed / 604800));
  var head = '<div class="plan-weeks">';
  for (var w = 1; w <= Math.min(weeks, 26); w++) head += "<span>Week " + w + "</span>";
  head += "</div>";
  var rows = t.jobs.map(function (j) {
    var left = Math.round(j.start / span * 1000) / 10;
    var width = Math.max(Math.round((j.end - j.start) / span * 1000) / 10, j.end > j.start ? 0.5 : 0);
    return '<div class="plan-grow"><span class="plan-gname">' + esc(j.name) + "</span>" +
      '<div class="plan-gtrack"><div class="plan-gbar' + (j.critical ? " plan-crit" : "") +
      " " + geo("l", left) + " " + geo("w", width) +
      '" title="' + esc(j.name + " · " + dur(j.end - j.start) + (j.reaction ? " · reaction slot" : "") + (j.critical ? " · critical path" : "")) + '">' +
      "<small>" + esc(j.name) + "</small></div></div></div>";
  }).join("");
  // Reaction jobs queue on their own slots: count each pool apart.
  var busy = {}, rxBusy = {};
  t.jobs.forEach(function (j) { (j.reaction ? rxBusy : busy)[j.slot] = true; });
  var rxLine = Object.keys(rxBusy).length ?
    " · Busy reaction slots " + Object.keys(rxBusy).length + " / " + (P.rxSlots || 1) : "";
  host.innerHTML = head + rows +
    "<p><small>Earliest completion " + esc(dur(t.elapsed)) +
    " · Busy manufacturing slots " + Object.keys(busy).length + " / " + P.slots + rxLine + "</small></p>";
}

// --- buy list and hub split ---
function renderBuy(t) {
  // The list and the hub split are separate elements: a page
  // without one still gets the other.
  var list = $("plan-buylist"), hub = $("plan-hubsplit");
  if (list) renderBuyList(list, t);
  if (hub) renderHubSplit(hub, t);
  var copy = $("plan-copy");
  if (copy) copy.addEventListener("click", copyMultibuy);
}

function renderBuyList(list, t) {
  if (!t.shopping.length) {
    // Empty for two honest reasons: stock covers everything, or
    // the scenario buys the finished product outright (the root
    // is deliberately never a shopping line).
    var rootBought = P.root.short > 0 && decide(P.root, true, currentMask()) === "buy";
    list.innerHTML = "<p><small>" + (rootBought ?
      "This scenario buys the finished product outright; see the header verdict." :
      "Nothing to buy: stock covers the plan.") + "</small></p>";
  } else {
    var total = t.materials;
    var rows = t.shopping.map(function (L) {
      return "<tr><td><strong>" + esc(L.name) + "</strong></td>" +
        '<td class="num">' + intF(L.qty) + "</td>" +
        '<td class="num">' + (L.known ? iskC(L.unit) : "—") + "</td>" +
        '<td class="num">' + (L.known ? iskC(L.cost) : "no price data") + "</td></tr>";
    }).join("");
    list.innerHTML = '<table class="plan-buytable"><thead><tr><th>Item</th>' +
      '<th class="num">Qty</th><th class="num">Unit</th><th class="num">Total</th></tr></thead>' +
      "<tbody>" + rows + "</tbody>" +
      '<tfoot><tr><td colspan="3">Total</td><td class="num">' + iskC(total) + "</td></tr></tfoot></table>" +
      (t.complete ? "" : "<p><small>" + t.unpriced + " line(s) have no price data and are not in the total.</small></p>") +
      '<p><button type="button" id="plan-copy">Copy multibuy list</button></p>';
  }
}

function renderHubSplit(hub, t) {
  var html = "<h4>Hub split</h4>";
  if (t.splitKnown) {
    html += "<p><small>" + P.marketName + " buy " + t.buyPctRound + "% · " +
      "Local stock " + t.stockPctRound + "%</small></p>";
    html += '<div class="plan-bar"><div class="plan-fill plan-buy ' +
      geo("w", t.buyPct) + '"></div></div>';
  } else {
    html += "<p><small>No priced value to split yet.</small></p>";
  }
  hub.innerHTML = html;
}

function copyMultibuy() {
  var t = currentTotals();
  var lines = t.shopping.filter(function (L) { return L.known; })
    .map(function (L) { return L.name + " x" + L.qty; });
  var text = lines.join("\n");
  function done(btn, s) {
    if (btn) btn.textContent = s;
  }
  var btn = $("plan-copy");
  if (window.EveSynapseContent && window.EveSynapseContent.copyText) {
    window.EveSynapseContent.copyText(text, function () { done(btn, "Copied"); }, function () { done(btn, "Copy failed"); });
  } else if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(function () { done(btn, "Copied"); }, function () { done(btn, "Copy failed"); });
  } else {
    done(btn, "Copy failed");
  }
}

// --- waterfall ---
function renderFall(t) {
  var host = $("plan-fall");
  if (!host) return;
  var bought = t.bought;
  var added = t.built;
  var fees = t.feesKnown ? t.fees : 0;
  var segs = [
    { name: "Purchased inputs", value: bought, cls: "plan-buy" },
    { name: "Build materials", value: added, cls: "plan-build" },
    { name: "Installation + logistics", value: fees,
      cls: "plan-fee", unknown: !t.feesKnown }
  ];
  var base = bought + added + fees;
  var scale = (t.known && t.value > base ? t.value : base) || 1;
  var html = "";
  var at = 0;
  segs.forEach(function (s) {
    var left = Math.round(at / scale * 1000) / 10;
    var width = Math.round(s.value / scale * 1000) / 10;
    html += '<div class="plan-frow"><span class="plan-fname">' + esc(s.name) + "</span>" +
      '<div class="plan-ftrack"><div class="plan-fbar ' + s.cls +
      " " + geo("l", left) + " " + geo("w", width) + '"></div></div>' +
      "<span>" + (s.unknown ? "unknown" : iskC(s.value)) + "</span></div>";
    at += s.value;
  });
  if (t.profKnown) {
    var left = Math.round(at / scale * 1000) / 10;
    var width = Math.max(Math.round(t.profit / scale * 1000) / 10, 0);
    html += '<div class="plan-frow"><span class="plan-fname">Market margin</span>' +
      '<div class="plan-ftrack"><div class="plan-fbar plan-crit ' +
      geo("l", left) + " " + geo("w", width) + '"></div></div>' +
      "<span>" + (t.profit > 0 ? "+" : "") + iskC(t.profit) + "</span></div>";
  } else {
    html += "<p><small>Margin needs full prices.</small></p>";
  }
  if (!t.complete) html += "<p><small>Partial: " + t.unpriced + " line(s) lack prices.</small></p>";
  host.innerHTML = html;
}

// --- render all and init ---
// One view's failure writes its own panel a note instead of
// blanking the views after it: a capital tree that breaks one
// renderer still shows the rest on first load.
function renderView(id, fn) {
  try {
    fn();
  } catch (e) {
    var el = $(id);
    if (el) el.innerHTML = "<p><small>This view failed to render; the others are current.</small></p>";
  }
}

function renderAll() {
  var t = currentTotals();
  renderHeader(t);
  renderView("plan-map", function () { renderMap(t); });
  renderView("plan-inspector", function () { renderInspector(t); });
  renderView("plan-gantt", function () { renderGantt(t); });
  renderView("plan-buylist", function () { renderBuy(t); });
  renderView("plan-fall", function () { renderFall(t); });
}

function fail(note) {
  ["plan-map", "plan-gantt", "plan-buylist", "plan-fall"].forEach(function (id) {
    var el = $(id);
    if (el) el.innerHTML = "<p><small>" + esc(note) + "</small></p>";
  });
}

function setPayload(payload) {
  P = payload;
  if (!P || !P.root) throw new Error("empty plan");
  assignPaths(P.root, "0");
  // Normalize once so every renderer reads one shape.
  ["full", "optimized", "buyComp"].forEach(function (k) {
    if (P[k]) normalizeTotals(P[k]);
  });
  // A fresh tree invalidates view state; the preset choice
  // survives, its buttons re-synced below.
  overrides = {};
  selected = "0";
  custom = null;
  customSeq++;
  defaultCollapse();
  renderAll();
}

// The page carries its own plan data (#plan-data): the server
// builds it for the header figures anyway, so asking for it again
// would compute the whole plan a second time. The fetch remains
// only for a page that came without the block.
function embeddedPayload() {
  var el = $("plan-data");
  var raw = el && el.textContent;
  if (!raw) return null;
  try { return JSON.parse(raw); } catch (e) { return null; }
}

function loadJSON() {
  var embedded = embeddedPayload();
  if (embedded) {
    return new Promise(function (resolve) { setPayload(embedded); resolve(); });
  }
  return fetch(planURL(), { headers: { Accept: "application/json" } }).then(function (r) {
    if (!r.ok) throw new Error("plan data unavailable");
    return r.json();
  }).then(setPayload);
}

function syncPresetButtons() {
  section.querySelectorAll("[data-plan-preset]").forEach(function (btn) {
    var on = btn.getAttribute("data-plan-preset") === preset;
    btn.setAttribute("aria-pressed", on ? "true" : "false");
    if (on) btn.setAttribute("data-active", "1");
    else btn.removeAttribute("data-active");
  });
}

// The ME and settings dialogs are shared modals (app.js
// EveSynapseModal): it owns the backdrop click, Escape and giving
// the focus back to the toggle.
function wireModal(tog, modal, closeBtn) {
  if (!tog || !modal) return;
  tog.addEventListener("click", function () {
    window.EveSynapseModal.open(modal, { focus: false });
    if (closeBtn) closeBtn.focus({ preventScroll: true });
  });
  if (closeBtn) closeBtn.addEventListener("click", function () { window.EveSynapseModal.close(modal); });
}
function wireME() {
  wireModal($("me-toggle"), $("me-modal"), $("me-close"));
  var apply = $("me-apply"), setall = $("me-setall");
  if (apply && setall) apply.addEventListener("click", function () {
    var v = parseInt(setall.value, 10);
    if (isNaN(v)) return;
    v = Math.max(0, Math.min(10, v));
    document.querySelectorAll('#me-fields input[name^="me_"]').forEach(function (el) { el.value = v; });
  });
}

function wirePlanSettings() {
  var modal = $("plan-settings-modal");
  wireModal($("plan-settings-toggle"), modal, $("plan-settings-close"));
  // A saved structure sets the build system, rigs and tax, so the
  // server renders those fields locked; picking another structure
  // unlocks them at once rather than after a recalculation.
  var pick = modal && modal.querySelector('select[name="structure"]');
  if (pick && !pick.dataset.savedWired) {
    pick.dataset.savedWired = "1";
    pick.addEventListener("change", function () { syncFacilityFields(modal, pick); });
  }
}

// A facility pick owns the build system, rigs and tax. The Rigs field
// shows the tier select (open for picks that set no rigs), the
// product-specific line for an exact saved facility, or a neutral
// "set by this facility" until a recalculation renders the truth.
function syncFacilityFields(modal, pick) {
  var saved = pick.value.indexOf("s:") === 0 || pick.value.indexOf("c:") === 0;
  ["system", "rig", "ftax"].forEach(function (name) {
    var el = modal.querySelector('[name="' + name + '"]');
    if (el) el.disabled = saved;
  });
  var cell = modal.querySelector(".plan-rigcell");
  // The select keeps its legacy markup: found by name and form owner.
  var sel = modal.querySelector('[name="rig"][form="plan-form"]');
  var exact = cell && cell.querySelector(".plan-rigexact");
  var pending = cell && cell.querySelector(".plan-rigpending");
  if (!sel || !exact || !pending) return;
  // The note names the facility the server rendered; only that pick's
  // own note stands.
  var own = pick.value === cell.getAttribute("data-rig-key");
  var state = "legacy";
  if (saved && !own) state = "pending";
  else if (saved && cell.getAttribute("data-rig-fit") === "exact") state = "exact";
  var note = modal.querySelector(".plan-setwide");
  if (note) note.hidden = !saved || !own;
  sel.hidden = state !== "legacy";
  exact.hidden = state !== "exact";
  pending.hidden = state !== "pending";
}

// Recalculate without a page reload: the server re-renders the
// whole plan region (header, tabs, static list, verdict) and the
// client reboots its interactive state on top. Anything fails,
// the form submits natively and the server render stands alone.
// That fallback is itself a submission through this listener:
// the flag lets exactly one pass untouched, so the native submit
// keeps its submitter (a judge pick rides on it; a bare
// form.submit() would silently drop the pick).
var recalcNativePass = false;
function onRecalc(ev) {
  if (recalcNativePass) {
    recalcNativePass = false;
    return;
  }
  ev.preventDefault();
  var form = document.getElementById("plan-form");
  if (!form) return;
  var sp = new URLSearchParams(new FormData(form));
  // new FormData never carries buttons, so a judge pick (a
  // submit button with the scope as its value) must come from
  // the submitter; without it the pick would silently re-apply
  // the current scope.
  var sub = ev.submitter;
  if (sub && sub.name) sp.set(sub.name, sub.value);
  sp.delete("format");
  var url = window.location.pathname + "?" + sp.toString();
  var cur = "tree";
  section.querySelectorAll("[data-plan-tab]").forEach(function (b) {
    if (b.getAttribute("aria-selected") === "true") cur = b.getAttribute("data-plan-tab");
  });
  fetch(url, { headers: { Accept: "text/html" } }).then(function (r) {
    if (!r.ok) throw new Error("recalc unavailable");
    return r.text();
  }).then(function (html) {
    var doc = new DOMParser().parseFromString(html, "text/html");
    var fresh = doc.getElementById("plan-wrap");
    var host = document.getElementById("plan-wrap");
    if (!fresh || !host) throw new Error("recalc unavailable");
    host.innerHTML = fresh.innerHTML;
    // The shell parked the outgoing dialogs at body level (the
    // settings one may still be open over the fresh plan). Close
    // and remove the parked pair: the swap brought fresh copies,
    // and the parked controls carry pre-submit values while
    // staying tied to this form by their form attribute.
    ["plan-settings-modal", "me-modal"].forEach(function (id) {
      var parked = document.querySelector("body > #" + id);
      if (!parked) return;
      if (window.EveSynapseModal) window.EveSynapseModal.close(parked);
      parked.remove();
    });
    window.history.replaceState(null, "", url);
    var csv = document.getElementById("csv-export");
    if (csv) {
      csv.setAttribute("href", url + (url.indexOf("?") === -1 ? "?" : "&") + "format=csv");
    }
    section = document.getElementById("plan");
    if (!section) throw new Error("recalc unavailable");
    wireStatic();
    return loadJSON();
  }).then(function () {
    showTab(cur);
    var btn = document.querySelector('#plan-form button[type="submit"]');
    if (btn) btn.focus({ preventScroll: true });
  }).catch(function () {
    var f = document.getElementById("plan-form");
    if (!f) return;
    recalcNativePass = true;
    if (f.requestSubmit && sub) f.requestSubmit(sub);
    else if (f.requestSubmit) f.requestSubmit();
    else f.submit();
  });
}

function wireStatic() {
  section.querySelectorAll("[data-plan-preset]").forEach(function (btn) {
    btn.addEventListener("click", function () { setPreset(btn.getAttribute("data-plan-preset")); });
  });
  syncPresetButtons();
  section.querySelectorAll("[data-plan-tab]").forEach(function (btn) {
    btn.addEventListener("click", function () { showTab(btn.getAttribute("data-plan-tab")); });
  });
  section.querySelectorAll("[data-plan-expand-all]").forEach(function (btn) {
    btn.addEventListener("click", function () { setAllCollapsed(false); });
  });
  section.querySelectorAll("[data-plan-collapse-all]").forEach(function (btn) {
    btn.addEventListener("click", function () { setAllCollapsed(true); });
  });
  var form = document.getElementById("plan-form");
  if (form) form.addEventListener("submit", onRecalc);
  wireME();
  wirePlanSettings();
  wireJudge();
  wirePlaces();
}

// Place pickers (build system, market region): fetched
// autocomplete in the same shape as the judge picker, type to
// search, click to fill. The system box submits the picked NAME
// (the server resolves names as before); the market box fills
// a hidden field with the region id, "guide" for the pinned
// The Forge row. Focusing a box that still holds the rendered
// value selects it and lists only the pinned row, so typing
// replaces it instead of searching for it.
var placeClosers = [];
var placeOutsideBound = false;

function wirePlaces() {
  placeClosers = [];
  if (!placeOutsideBound) {
    placeOutsideBound = true;
    document.addEventListener("click", function (ev) {
      placeClosers.forEach(function (c) { c(ev.target); });
    });
  }
  wirePlace("system-q", "system-suggest", "system", null, function (item, input) {
    input.value = item.name;
  });
  wirePlace("plan-market-q", "plan-market-suggest", "region",
    { id: "guide", name: "The Forge", label: "The Forge best sell" },
    function (item, input) {
      input.value = item.id === "guide" ? "" : item.name;
      input.placeholder = item.id === "guide" ? "The Forge" : "Search regions";
      var hidden = document.getElementById("market-value");
      if (hidden) hidden.value = item.id;
    });
}

function wirePlace(inputID, listID, kind, pinned, onPick) {
  var input = document.getElementById(inputID), list = document.getElementById(listID);
  if (!input || !list) return;
  var seq = 0, timer = null;
  function close() {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
  }
  function render(items) {
    list.textContent = "";
    var any = false;
    if (pinned) {
      any = true;
      list.appendChild(option(pinned));
    }
    (items || []).forEach(function (item) {
      any = true;
      list.appendChild(option(item));
    });
    list.hidden = !any;
    input.setAttribute("aria-expanded", any ? "true" : "false");
  }
  function option(item) {
    var b = document.createElement("button");
    b.type = "button";
    b.className = "charselector-option";
    b.textContent = item.label ? item.name + " · " + item.label : item.name;
    b.addEventListener("click", function () {
      onPick(item, input);
      close();
    });
    return b;
  }
  function search() {
    var q = input.value.trim();
    if (q.length < 2) {
      render([]);
      return;
    }
    var mine = ++seq;
    fetch("/planner/suggest?kind=" + kind + "&q=" + encodeURIComponent(q), { headers: { Accept: "application/json" } })
      .then(function (r) { return r.json(); })
      .then(function (items) { if (mine === seq) render(items); })
      .catch(function () { if (mine === seq) render([]); });
  }
  input.addEventListener("focus", function () {
    if (input.value === input.defaultValue) {
      input.select();
      render([]);
      return;
    }
    render([]);
    search();
  });
  input.addEventListener("input", function () {
    if (timer) clearTimeout(timer);
    timer = setTimeout(search, 150);
  });
  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") { close(); input.blur(); }
  });
  placeClosers.push(function (target) {
    if (!input.parentElement.contains(target)) close();
  });
}

// Judge-as picker: the same filterable dropdown as the
// character selectors elsewhere. Picks are submit buttons,
// so choosing one flows through the normal recalculate path
// (dynamic, or native without JS); typing only filters.
function wireJudge() {
  var input = document.getElementById("judge-q"), list = document.getElementById("judge-suggest");
  if (!input || !list) return;
  var current = input.getAttribute("data-judge-current") || "";
  function filter() {
    var q = input.value.toLowerCase().trim();
    list.querySelectorAll("[data-judge-pick]").forEach(function (b) {
      var t = (b.textContent || "").toLowerCase();
      b.hidden = !!q && t.indexOf(q) === -1;
    });
  }
  input.addEventListener("focus", function () {
    input.value = "";
    filter();
    list.hidden = false;
    input.setAttribute("aria-expanded", "true");
  });
  input.addEventListener("input", function () {
    filter();
    list.hidden = false;
  });
  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") {
      list.hidden = true;
      input.setAttribute("aria-expanded", "false");
      input.blur();
      if (!input.value && current) input.value = current;
    }
  });
  // One document listener for every reboot: it always reads
  // the live DOM, so swapped-in pickers keep working.
  if (!judgeDocWired) {
    judgeDocWired = true;
    document.addEventListener("click", function (ev) {
      var live = document.getElementById("judge-q"), liveList = document.getElementById("judge-suggest");
      if (!live || !liveList) return;
      if (!live.parentElement.contains(ev.target)) {
        liveList.hidden = true;
        live.setAttribute("aria-expanded", "false");
        var cur = live.getAttribute("data-judge-current") || "";
        if (!live.value && cur) live.value = cur;
      }
    });
  }
}

// Re-lay the tree when the plan's box crosses the list threshold.
// One observer per plan section; a swap brings a new section.
var sizeWatched = null;
var lastListMode = null;
function watchSize() {
  if (sizeWatched === section || typeof ResizeObserver === "undefined") return;
  sizeWatched = section;
  lastListMode = listMode();
  new ResizeObserver(function () {
    var now = listMode();
    if (now === lastListMode) return;
    lastListMode = now;
    if (P) renderMap(currentTotals());
  }).observe(section);
}
function init() {
  section = document.getElementById("plan");
  if (!section) return;
  wireStatic();
  watchSize();
  loadJSON().catch(function () {
    fail("The interactive views need the plan data; the figures above are current.");
  });
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}

// After an in-page swap the script is not re-run, so reboot
// against the swapped-in DOM whenever the new page carries a
// plan. This listener is registered whatever the first page was:
// the search page has no plan, and picking a product from it is
// the swap that brings the first one in. Per-plan state resets first: the header figures on the
// fresh page describe the default preset, not the last plan's.
document.addEventListener("evesynapse:content-ready", function () {
  if (!document.getElementById("plan-wrap")) return;
  preset = "optimized";
  overrides = {};
  selected = "0";
  init();
});

})();
