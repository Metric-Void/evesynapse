/* EveSynapse: Reaction Planner interactive helpers.
   Wired through EveSynapseContent.onReady so soft swaps stay idempotent.
   1. Chain map card click highlights its ancestors (feeds) and descendants (uses).
   2. Job schedule List | Timeline switch toggles without reloading.
   3. Settings modal Mode select toggles Runs vs Window (days) inputs. */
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

    function clear() {
      map.classList.remove("cmap-focus");
      nodes.forEach(function (el) {
        el.classList.remove("cmap-active", "cmap-rel");
      });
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
      map.classList.add("cmap-focus");
      nodes.forEach(function (el) {
        var nid = el.getAttribute("data-cmap-node");
        el.classList.toggle("cmap-active", nid === id);
        el.classList.toggle("cmap-rel", nid !== id && !!rel[nid]);
      });
    });

    function onKey(ev) {
      if (ev.key === "Escape" && map.classList.contains("cmap-focus")) {
        clear();
      }
    }
    document.addEventListener("keydown", onKey);
    document.addEventListener("evesynapse:content-will-swap", function teardown() {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("evesynapse:content-will-swap", teardown);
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
