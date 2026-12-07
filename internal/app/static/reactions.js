/* EveSynapse: Reaction Planner interactive helpers.
   Wired through EveSynapseContent.onReady so soft swaps stay idempotent.
   1. Chain map wires (via shared EveSynapseChainMap) + card click highlighting.
   2. Plan view tabs (Reaction chain | Schedule | Shopping list | Running jobs).
   3. Job schedule List | Timeline switch toggles without reloading.
   4. Settings modal Mode select toggles Runs vs Window (days) inputs. */
(function () {
  "use strict";

  function parseIDs(raw) {
    if (!raw) return [];
    return raw.split(",").map(function (s) { return s.trim(); }).filter(Boolean);
  }

  function wireMap(root) {
    var map = root.querySelector("[data-cmap-interactive]");
    if (!map || map.dataset.rxBound) return;
    map.dataset.rxBound = "1";

    var nodes = Array.prototype.slice.call(map.querySelectorAll("[data-cmap-node]"));
    var byID = {};
    nodes.forEach(function (el) { byID[el.getAttribute("data-cmap-node")] = el; });
    var activeRel = null;

    function isHi(pid, cid) {
      return !!(activeRel && activeRel[pid] && activeRel[cid]);
    }

    function draw() {
      if (!window.EveSynapseChainMap) return;
      window.EveSynapseChainMap.draw(map, { isHi: isHi });
    }

    function applyWireHighlight() {
      if (!window.EveSynapseChainMap) return;
      window.EveSynapseChainMap.applyHighlight(map, isHi);
    }

    function clear() {
      activeRel = null;
      map.classList.remove("cmap-focus");
      nodes.forEach(function (el) {
        el.classList.remove("cmap-active", "cmap-rel");
      });
      applyWireHighlight();
    }

    function walk(startID, attr, out) {
      var queue = [startID];
      while (queue.length) {
        var cur = queue.shift();
        var el = byID[cur];
        if (!el) continue;
        parseIDs(el.getAttribute(attr)).forEach(function (nxt) {
          if (!out[nxt]) {
            out[nxt] = true;
            queue.push(nxt);
          }
        });
      }
    }

    map.addEventListener("click", function (ev) {
      if (ev.target.closest("a, button, input, select")) return;
      var card = ev.target.closest("[data-cmap-node]");
      if (!card) {
        clear();
        return;
      }
      if (card.classList.contains("cmap-active")) {
        clear();
        return;
      }
      var id = card.getAttribute("data-cmap-node");
      var rel = {};
      rel[id] = true;
      walk(id, "data-cmap-feeds", rel);
      walk(id, "data-cmap-uses", rel);
      activeRel = rel;
      map.classList.add("cmap-focus");
      nodes.forEach(function (el) {
        var nid = el.getAttribute("data-cmap-node");
        el.classList.toggle("cmap-active", nid === id);
        el.classList.toggle("cmap-rel", nid !== id && !!rel[nid]);
      });
      applyWireHighlight();
    });

    function onKey(ev) {
      if (ev.key === "Escape" && map.classList.contains("cmap-focus")) {
        clear();
      }
    }
    document.addEventListener("keydown", onKey);

    if (window.EveSynapseChainMap) {
      window.EveSynapseChainMap.bindAutoRedraw(map, draw, "");
    }
    map._rxRedraw = draw;

    document.addEventListener("evesynapse:content-will-swap", function teardown() {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("evesynapse:content-will-swap", teardown);
    });
  }

  function wireTabs(root) {
    var box = root.querySelector("[data-rx-tabs-root]");
    if (!box || box.dataset.rxBound) return;
    box.dataset.rxBound = "1";
    var tabs = Array.prototype.slice.call(box.querySelectorAll("[data-rx-tab]"));
    var panes = Array.prototype.slice.call(box.querySelectorAll("[data-rx-pane]"));
    if (!tabs.length || !panes.length) return;

    tabs.forEach(function (tab) {
      tab.addEventListener("click", function (ev) {
        if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return;
        ev.preventDefault();
        var want = tab.getAttribute("data-rx-tab");
        tabs.forEach(function (t) {
          var on = t.getAttribute("data-rx-tab") === want;
          t.setAttribute("aria-selected", on ? "true" : "false");
          if (on) t.setAttribute("data-active", "1");
          else t.removeAttribute("data-active");
        });
        panes.forEach(function (p) {
          p.hidden = p.getAttribute("data-rx-pane") !== want;
        });
        var formTab = document.querySelector('#rx-plan-form input[name="tab"]');
        if (formTab) formTab.value = want === "chain" ? "" : want;
        var href = tab.getAttribute("href");
        if (href && window.history && window.history.replaceState) {
          window.history.replaceState(null, "", href);
        }
        if (want === "chain") {
          var map = box.querySelector("[data-cmap-interactive]");
          if (map && typeof map._rxRedraw === "function") {
            requestAnimationFrame(map._rxRedraw);
          }
        }
      });
    });
  }

  function wireSchedule(root) {
    var box = root.querySelector("[data-rx-sched-root]");
    if (!box || box.dataset.rxBound) return;
    box.dataset.rxBound = "1";
    var tabs = Array.prototype.slice.call(box.querySelectorAll("[data-rx-sched-tab]"));
    var panes = Array.prototype.slice.call(box.querySelectorAll("[data-rx-sched-pane]"));
    if (!tabs.length || !panes.length) return;

    tabs.forEach(function (tab) {
      tab.addEventListener("click", function (ev) {
        ev.preventDefault();
        var want = tab.getAttribute("data-rx-sched-tab");
        tabs.forEach(function (t) {
          var on = t.getAttribute("data-rx-sched-tab") === want;
          t.classList.toggle("on", on);
          t.setAttribute("aria-selected", on ? "true" : "false");
        });
        panes.forEach(function (p) {
          p.hidden = p.getAttribute("data-rx-sched-pane") !== want;
        });
      });
    });
  }

  function wireMode(root) {
    var sels = root.querySelectorAll("[data-rx-mode]");
    sels.forEach(function (sel) {
      if (sel.dataset.rxBound) return;
      sel.dataset.rxBound = "1";
      var wrap = sel.closest(".rx-setgrid");
      if (!wrap) return;
      function sync() {
        var m = sel.value === "runs" ? "runs" : "fill";
        wrap.querySelectorAll("[data-rx-mode-for]").forEach(function (el) {
          el.hidden = el.getAttribute("data-rx-mode-for") !== m;
        });
      }
      sel.addEventListener("change", sync);
      sync();
    });
  }

  function init(root) {
    if (!root) return;
    wireMap(root);
    wireTabs(root);
    wireSchedule(root);
    wireMode(root);
  }

  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(init);
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
})();
