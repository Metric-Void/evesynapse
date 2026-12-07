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

    var SVG_NS = "http://www.w3.org/2000/svg";
    var nodes = Array.prototype.slice.call(map.querySelectorAll("[data-cmap-node]"));
    var byID = {};
    nodes.forEach(function (el) { byID[el.getAttribute("data-cmap-node")] = el; });

    var svg = document.createElementNS(SVG_NS, "svg");
    svg.setAttribute("class", "cmap-wires");
    svg.setAttribute("aria-hidden", "true");
    map.insertBefore(svg, map.firstChild);

    var activeRel = null;

    function applyWireHighlight() {
      var wires = Array.prototype.slice.call(svg.querySelectorAll("[data-wire-p]"));
      var hiEls = [];
      for (var i = 0; i < wires.length; i++) {
        var el = wires[i];
        var hi = !!(activeRel && activeRel[el.getAttribute("data-wire-p")] && activeRel[el.getAttribute("data-wire-c")]);
        el.classList.toggle("cmap-wire-hi", hi);
        if (hi) hiEls.push(el);
      }
      // Raise highlighted wires above dimmed wires so gold paths stay crisp.
      for (var j = 0; j < hiEls.length; j++) {
        svg.appendChild(hiEls[j]);
      }
    }

    function roundedPath(rawPts, maxRad) {
      // Collapse consecutive duplicates and collinear middle points.
      var pts = [];
      for (var i = 0; i < rawPts.length; i++) {
        var p = rawPts[i];
        if (pts.length) {
          var prev = pts[pts.length - 1];
          if (Math.hypot(p[0] - prev[0], p[1] - prev[1]) < 0.8) continue;
        }
        pts.push(p);
      }
      var clean = [];
      for (var k = 0; k < pts.length; k++) {
        if (clean.length >= 2) {
          var a = clean[clean.length - 2];
          var b = clean[clean.length - 1];
          var c = pts[k];
          var sameX = Math.abs(a[0] - b[0]) < 0.8 && Math.abs(b[0] - c[0]) < 0.8;
          var sameY = Math.abs(a[1] - b[1]) < 0.8 && Math.abs(b[1] - c[1]) < 0.8;
          if (sameX || sameY) {
            clean[clean.length - 1] = c;
            continue;
          }
        }
        clean.push(pts[k]);
      }
      if (clean.length < 2) return "";
      var out = "M " + clean[0][0].toFixed(1) + " " + clean[0][1].toFixed(1);
      for (var m = 1; m < clean.length - 1; m++) {
        var p0 = clean[m - 1];
        var p1 = clean[m];
        var p2 = clean[m + 1];
        var d1 = Math.hypot(p1[0] - p0[0], p1[1] - p0[1]);
        var d2 = Math.hypot(p2[0] - p1[0], p2[1] - p1[1]);
        var r = Math.min(maxRad, d1 / 2, d2 / 2);
        var ax = p1[0] - ((p1[0] - p0[0]) / d1) * r;
        var ay = p1[1] - ((p1[1] - p0[1]) / d1) * r;
        var bx = p1[0] + ((p2[0] - p1[0]) / d2) * r;
        var by = p1[1] + ((p2[1] - p1[1]) / d2) * r;
        out += " L " + ax.toFixed(1) + " " + ay.toFixed(1) +
          " Q " + p1[0].toFixed(1) + " " + p1[1].toFixed(1) + " " + bx.toFixed(1) + " " + by.toFixed(1);
      }
      var last = clean[clean.length - 1];
      out += " L " + last[0].toFixed(1) + " " + last[1].toFixed(1);
      return out;
    }

    function drawWires() {
      while (svg.firstChild) svg.removeChild(svg.firstChild);
      var stages = Array.prototype.slice.call(map.querySelectorAll(".cmap-stage"));
      if (stages.length < 2) {
        map.classList.remove("cmap-wired", "cmap-has-skip");
        return;
      }
      var r0 = stages[0].getBoundingClientRect();
      var r1 = stages[1].getBoundingClientRect();
      // Stacked vertically on narrow containers: no horizontal wires.
      if (r1.left < r0.right - 2) {
        map.classList.remove("cmap-wired", "cmap-has-skip");
        return;
      }
      map.classList.add("cmap-wired");

      var mr = map.getBoundingClientRect();
      var w = Math.max(1, Math.round(mr.width));
      var h = Math.max(1, Math.round(mr.height));
      svg.setAttribute("viewBox", "0 0 " + w + " " + h);

      // Measure each stage column's horizontal bounds and lowest card bottom
      // so skip-stage wires route cleanly below intervening cards.
      var stageGeom = {};
      stages.forEach(function (st) {
        var d = parseInt(st.getAttribute("data-depth"), 10);
        if (isNaN(d)) return;
        var sr = st.getBoundingClientRect();
        var bottom = sr.bottom - mr.top;
        var stNodes = st.querySelectorAll("[data-cmap-node]");
        for (var i = 0; i < stNodes.length; i++) {
          var nr = stNodes[i].getBoundingClientRect();
          if (nr.bottom - mr.top > bottom) bottom = nr.bottom - mr.top;
        }
        stageGeom[d] = { left: sr.left - mr.left, right: sr.right - mr.left, bottom: bottom };
      });

      // Collect edges and register vertical trunk slots in each inter-stage gap.
      var outTrunks = {};
      var skipTrunks = {};
      var skipParents = [];
      var edges = [];
      nodes.forEach(function (child) {
        var cid = child.getAttribute("data-cmap-node");
        var cStage = child.closest(".cmap-stage");
        var cDepth = cStage ? parseInt(cStage.getAttribute("data-depth"), 10) : -1;
        parseIDs(child.getAttribute("data-cmap-feeds")).forEach(function (pid) {
          var parent = byID[pid];
          if (!parent) return;
          var pStage = parent.closest(".cmap-stage");
          var pDepth = pStage ? parseInt(pStage.getAttribute("data-depth"), 10) : -1;
          if (pDepth < 0 || cDepth <= pDepth) return;
          var skip = cDepth > pDepth + 1;
          edges.push({ pid: pid, cid: cid, parent: parent, child: child, pDepth: pDepth, cDepth: cDepth, skip: skip });

          if (!outTrunks[pDepth]) outTrunks[pDepth] = [];
          if (outTrunks[pDepth].indexOf(pid) === -1) outTrunks[pDepth].push(pid);

          if (skip) {
            var enterGap = cDepth - 1;
            if (!skipTrunks[enterGap]) skipTrunks[enterGap] = [];
            if (skipTrunks[enterGap].indexOf(pid) === -1) skipTrunks[enterGap].push(pid);
            if (skipParents.indexOf(pid) === -1) skipParents.push(pid);
          }
        });
      });

      map.classList.toggle("cmap-has-skip", skipParents.length > 0);

      // Sort trunk lists top-to-bottom by parent Y for clean non-crossing stems.
      function sortByTop(list) {
        list.sort(function (a, b) {
          var ea = byID[a], eb = byID[b];
          if (!ea || !eb) return 0;
          return ea.getBoundingClientRect().top - eb.getBoundingClientRect().top;
        });
      }
      Object.keys(outTrunks).forEach(function (g) { sortByTop(outTrunks[g]); });
      Object.keys(skipTrunks).forEach(function (g) { sortByTop(skipTrunks[g]); });
      sortByTop(skipParents);

      function gapTrunkX(gapDepth, kind, pid) {
        var gL = stageGeom[gapDepth];
        var gR = stageGeom[gapDepth + 1];
        if (!gL || !gR) return 0;
        var outs = outTrunks[gapDepth] || [];
        var skips = skipTrunks[gapDepth] || [];
        var total = outs.length + skips.length;
        var idx = kind === "out" ? outs.indexOf(pid) : outs.length + skips.indexOf(pid);
        if (idx < 0) idx = 0;
        var span = gR.left - gL.right;
        if (total <= 1) return gL.right + span * 0.5;
        var pad = Math.min(7, span * 0.2);
        return gL.right + pad + ((span - pad * 2) * idx) / (total - 1);
      }

      var childDotDrawn = {};
      edges.forEach(function (e) {
        var pr = e.parent.getBoundingClientRect();
        var cr = e.child.getBoundingClientRect();
        var x1 = pr.right - mr.left;
        var y1 = pr.top - mr.top + pr.height / 2;
        var x2 = cr.left - mr.left;
        var y2 = cr.top - mr.top + cr.height / 2;
        if (x2 <= x1 + 4) return;

        var pts;
        if (!e.skip) {
          var midX = gapTrunkX(e.pDepth, "out", e.pid);
          pts = [[x1, y1], [midX, y1], [midX, y2], [x2, y2]];
        } else {
          // Route skip-stage edges cleanly around intervening stages via the bottom channel.
          var interBottom = 0;
          for (var d = e.pDepth + 1; d < e.cDepth; d++) {
            if (stageGeom[d] && stageGeom[d].bottom > interBottom) {
              interBottom = stageGeom[d].bottom;
            }
          }
          var xA = gapTrunkX(e.pDepth, "out", e.pid);
          var xB = gapTrunkX(e.cDepth - 1, "skip", e.pid);
          var lane = skipParents.indexOf(e.pid);
          var routeY = interBottom + 12 + (lane >= 0 ? lane * 7 : 0);
          if (y1 > interBottom + 10) {
            // Parent already sits below every intervening card: go straight to entry gap.
            pts = [[x1, y1], [xB, y1], [xB, y2], [x2, y2]];
          } else {
            pts = [[x1, y1], [xA, y1], [xA, routeY], [xB, routeY], [xB, y2], [x2, y2]];
          }
        }

        var path = document.createElementNS(SVG_NS, "path");
        path.setAttribute("class", e.skip ? "cmap-wire cmap-wire-skip" : "cmap-wire");
        path.setAttribute("d", roundedPath(pts, 6));
        path.setAttribute("data-wire-p", e.pid);
        path.setAttribute("data-wire-c", e.cid);
        svg.appendChild(path);

        var dotKey = e.pid + ":" + e.cid;
        if (!childDotDrawn[dotKey]) {
          childDotDrawn[dotKey] = true;
          var dot = document.createElementNS(SVG_NS, "circle");
          dot.setAttribute("class", e.skip ? "cmap-wire-dot cmap-wire-skip" : "cmap-wire-dot");
          dot.setAttribute("cx", x2.toFixed(1));
          dot.setAttribute("cy", y2.toFixed(1));
          dot.setAttribute("r", "2.6");
          dot.setAttribute("data-wire-p", e.pid);
          dot.setAttribute("data-wire-c", e.cid);
          svg.appendChild(dot);
        }
      });

      applyWireHighlight();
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

    var ro = null;
    if (window.ResizeObserver) {
      ro = new ResizeObserver(function () { drawWires(); });
      ro.observe(map);
    }
    window.addEventListener("resize", drawWires);
    requestAnimationFrame(drawWires);

    document.addEventListener("evesynapse:content-will-swap", function teardown() {
      document.removeEventListener("keydown", onKey);
      window.removeEventListener("resize", drawWires);
      if (ro) ro.disconnect();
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
