/* EveSynapse: shared SVG tree-wire overlay for both Reaction Planner (.cmap)
   and Build Planner (.plan-map-cols). Draws orthogonal L-angle connectors
   between each parent card and the child cards it directly feeds, routing
   skip-stage links cleanly below intervening columns (hidden until focused). */
(function () {
  "use strict";

  var SVG_NS = "http://www.w3.org/2000/svg";

  function parseIDs(raw) {
    if (!raw) return [];
    return raw.split(",").map(function (s) { return s.trim(); }).filter(Boolean);
  }

  function roundedPath(rawPts, maxRad) {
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

  function cardVisibleInScroll(el, stageScrollSel) {
    if (!stageScrollSel) return true;
    var sc = el.closest(stageScrollSel);
    if (!sc) return true;
    var sr = sc.getBoundingClientRect();
    var er = el.getBoundingClientRect();
    var cy = er.top + er.height / 2;
    return cy >= sr.top + 2 && cy <= sr.bottom - 2;
  }

  function ensureSVG(container) {
    var svg = container.querySelector(":scope > svg.cmap-wires");
    if (!svg) {
      svg = document.createElementNS(SVG_NS, "svg");
      svg.setAttribute("class", "cmap-wires");
      svg.setAttribute("aria-hidden", "true");
      container.insertBefore(svg, container.firstChild);
    }
    return svg;
  }

  function draw(container, opts) {
    if (!container) return;
    var o = opts || {};
    var stageSel = o.stageSel || ".cmap-stage";
    var nodeSel = o.nodeSel || "[data-cmap-node]";
    var idAttr = o.idAttr || "data-cmap-node";
    var parentAttr = o.parentAttr || "data-cmap-feeds";
    var scrollSel = o.scrollSel || "";
    var isHi = typeof o.isHi === "function" ? o.isHi : null;

    var svg = ensureSVG(container);
    while (svg.firstChild) svg.removeChild(svg.firstChild);

    var stages = Array.prototype.slice.call(container.querySelectorAll(stageSel));
    if (stages.length < 2) {
      container.classList.remove("cmap-wired", "cmap-has-skip");
      return;
    }
    var r0 = stages[0].getBoundingClientRect();
    var r1 = stages[1].getBoundingClientRect();
    if (r1.left < r0.right - 2) {
      container.classList.remove("cmap-wired", "cmap-has-skip");
      return;
    }
    container.classList.add("cmap-wired");

    var mr = container.getBoundingClientRect();
    var sx = container.scrollLeft || 0;
    var sy = container.scrollTop || 0;
    var w = Math.max(1, Math.round(container.scrollWidth || mr.width));
    var h = Math.max(1, Math.round(container.scrollHeight || mr.height));
    svg.setAttribute("width", String(w));
    svg.setAttribute("height", String(h));
    svg.setAttribute("viewBox", "0 0 " + w + " " + h);

    var nodes = Array.prototype.slice.call(container.querySelectorAll(nodeSel));
    var byID = {};
    nodes.forEach(function (el) { byID[el.getAttribute(idAttr)] = el; });

    var stageGeom = {};
    stages.forEach(function (st) {
      var d = parseInt(st.getAttribute("data-depth"), 10);
      if (isNaN(d)) return;
      var sr = st.getBoundingClientRect();
      var bottom = sr.bottom - mr.top + sy;
      var stNodes = st.querySelectorAll(nodeSel);
      for (var i = 0; i < stNodes.length; i++) {
        var nr = stNodes[i].getBoundingClientRect();
        var nb = nr.bottom - mr.top + sy;
        if (nb > bottom) bottom = nb;
      }
      stageGeom[d] = { left: sr.left - mr.left + sx, right: sr.right - mr.left + sx, bottom: bottom };
    });

    var outTrunks = {};
    var skipTrunks = {};
    var skipParents = [];
    var edges = [];

    nodes.forEach(function (child) {
      var cid = child.getAttribute(idAttr);
      var cStage = child.closest(stageSel);
      var cDepth = cStage ? parseInt(cStage.getAttribute("data-depth"), 10) : -1;
      parseIDs(child.getAttribute(parentAttr)).forEach(function (pid) {
        var parent = byID[pid];
        if (!parent) return;
        var pStage = parent.closest(stageSel);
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

    container.classList.toggle("cmap-has-skip", skipParents.length > 0);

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

    var hiEls = [];
    var childDotDrawn = {};
    edges.forEach(function (e) {
      if (!cardVisibleInScroll(e.parent, scrollSel) || !cardVisibleInScroll(e.child, scrollSel)) return;
      var pr = e.parent.getBoundingClientRect();
      var cr = e.child.getBoundingClientRect();
      var x1 = pr.right - mr.left + sx;
      var y1 = pr.top - mr.top + sy + pr.height / 2;
      var x2 = cr.left - mr.left + sx;
      var y2 = cr.top - mr.top + sy + cr.height / 2;
      if (x2 <= x1 + 4) return;

      var pts;
      if (!e.skip) {
        var midX = gapTrunkX(e.pDepth, "out", e.pid);
        pts = [[x1, y1], [midX, y1], [midX, y2], [x2, y2]];
      } else {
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
          pts = [[x1, y1], [xB, y1], [xB, y2], [x2, y2]];
        } else {
          pts = [[x1, y1], [xA, y1], [xA, routeY], [xB, routeY], [xB, y2], [x2, y2]];
        }
      }

      var hi = isHi ? !!isHi(e.pid, e.cid, e.parent, e.child) : false;
      var path = document.createElementNS(SVG_NS, "path");
      var cls = "cmap-wire" + (e.skip ? " cmap-wire-skip" : "") + (hi ? " cmap-wire-hi" : "");
      path.setAttribute("class", cls);
      path.setAttribute("d", roundedPath(pts, 6));
      path.setAttribute("data-wire-p", e.pid);
      path.setAttribute("data-wire-c", e.cid);
      svg.appendChild(path);
      if (hi) hiEls.push(path);

      var dotKey = e.pid + ":" + e.cid;
      if (!childDotDrawn[dotKey]) {
        childDotDrawn[dotKey] = true;
        var dot = document.createElementNS(SVG_NS, "circle");
        var dcls = "cmap-wire-dot" + (e.skip ? " cmap-wire-skip" : "") + (hi ? " cmap-wire-hi" : "");
        dot.setAttribute("class", dcls);
        dot.setAttribute("cx", x2.toFixed(1));
        dot.setAttribute("cy", y2.toFixed(1));
        dot.setAttribute("r", "2.6");
        dot.setAttribute("data-wire-p", e.pid);
        dot.setAttribute("data-wire-c", e.cid);
        svg.appendChild(dot);
        if (hi) hiEls.push(dot);
      }
    });

    for (var j = 0; j < hiEls.length; j++) {
      svg.appendChild(hiEls[j]);
    }
  }

  function applyHighlight(container, isHi) {
    if (!container) return;
    var svg = container.querySelector(":scope > svg.cmap-wires");
    if (!svg) return;
    var wires = Array.prototype.slice.call(svg.querySelectorAll("[data-wire-p]"));
    var hiEls = [];
    for (var i = 0; i < wires.length; i++) {
      var el = wires[i];
      var hi = !!(isHi && isHi(el.getAttribute("data-wire-p"), el.getAttribute("data-wire-c")));
      el.classList.toggle("cmap-wire-hi", hi);
      if (hi) hiEls.push(el);
    }
    for (var j = 0; j < hiEls.length; j++) {
      svg.appendChild(hiEls[j]);
    }
  }

  function bindAutoRedraw(container, drawFn, scrollSel) {
    if (!container || container.dataset.cmapScrollBound) return;
    container.dataset.cmapScrollBound = "1";
    var raf = 0;
    function sched() {
      if (raf) return;
      raf = requestAnimationFrame(function () {
        raf = 0;
        drawFn();
      });
    }
    container.addEventListener("scroll", sched, { passive: true });
    if (scrollSel) {
      container.querySelectorAll(scrollSel).forEach(function (sc) {
        sc.addEventListener("scroll", sched, { passive: true });
      });
    }
    if (window.ResizeObserver) {
      var ro = new ResizeObserver(sched);
      ro.observe(container);
    }
    window.addEventListener("resize", sched);
    sched();
  }

  window.EveSynapseChainMap = {
    draw: draw,
    applyHighlight: applyHighlight,
    bindAutoRedraw: bindAutoRedraw,
  };
})();
