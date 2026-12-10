// Capacitor over time: the chart behind the Capacitor panel's Details
// button. The server simulates every figure (fitview.FitCap): the
// stats block carries them in data-fit-cap, a time axis and, per way
// of flying the fit (with its capacitor boosters, on recharge alone),
// the lowest and highest level in each slice of time. This file only
// draws, in the damage-at-range chart's popover look; fit.js calls
// FitCap.refresh() after each re-simulate.
var FitCap = (function () {
  var SVGNS = "http://www.w3.org/2000/svg";
  var dlg = null, body = null, opener = null, data = null, at = 0, runKey = "";

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function svg(tag, attrs) {
    var e = document.createElementNS(SVGNS, tag);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  }
  function pct(v) { return (Math.round(v * 10) / 10).toLocaleString() + "%"; }
  function secs(v) {
    v = Math.round(v);
    if (v < 60) return v + "s";
    var s = v % 60;
    return Math.floor(v / 60) + "m " + (s < 10 ? "0" : "") + s + "s";
  }

  function build() {
    dlg = el("dialog", "fit-range fit-cap");
    dlg.setAttribute("popover", "manual");
    dlg.setAttribute("aria-labelledby", "fit-cap-title");
    var head = el("div", "fit-info-head");
    var close = el("button", "modal-close", "\u00d7");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", function () { hide(true); });
    var names = el("div", "fit-info-names");
    var h = el("h2", null, "Capacitor over time");
    h.id = "fit-cap-title";
    names.appendChild(h);
    names.appendChild(el("span", "fit-info-sub", "From full, every module cycling without a break"));
    head.appendChild(names);
    head.appendChild(close);
    body = el("div", "fit-range-body");
    dlg.appendChild(head);
    dlg.appendChild(body);
    document.body.appendChild(dlg);
    if (window.ResizeObserver) new ResizeObserver(function () { if (isOpen()) render(); }).observe(body);
  }

  function isOpen() { return !!dlg && dlg.matches(":popover-open"); }
  function hide(refocus) {
    if (!isOpen()) return;
    dlg.hidePopover();
    if (refocus !== false && opener && opener.isConnected && opener.focus) {
      try { opener.focus({ preventScroll: true }); } catch (e) {}
    }
    opener = null;
  }
  function outside(box, ev) {
    var t = ev.target;
    if (!t || !box) return false;
    if (t === box) {
      if (typeof ev.clientX !== "number" || !box.getBoundingClientRect) return false;
      var r = box.getBoundingClientRect();
      if (!r.width && !r.height) return false;
      return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
    }
    return !box.contains(t);
  }
  function read() {
    var stats = document.querySelector(".fit-stats[data-fit-cap]");
    if (!stats) return null;
    try { return JSON.parse(stats.getAttribute("data-fit-cap")); } catch (e) { return null; }
  }
  // run is the run on show: the one picked, else the first (with the
  // boosters, when the fit has any).
  function run() {
    for (var i = 0; i < data.runs.length; i++) if (data.runs[i].key === runKey) return data.runs[i];
    return data.runs[0];
  }
  function open(from) {
    data = read();
    if (!data || !data.runs || !data.runs.length) return;
    if (!dlg) build();
    if (!dlg.showPopover) return;
    opener = from || document.activeElement;
    runKey = data.runs[0].key;
    at = data.t.length - 1;
    if (!isOpen()) dlg.showPopover();
    render();
    var first = body.querySelector(".fit-range-svg");
    if (first) try { first.focus({ preventScroll: true }); } catch (e) {}
  }
  function refresh() {
    if (!isOpen()) return;
    data = read();
    if (!data || !data.runs || !data.runs.length) { hide(); return; }
    at = Math.min(at, data.t.length - 1);
    render();
  }

  var TIME_STEPS = [5, 10, 15, 30, 60, 120, 300, 600];
  function timeStep(span) {
    for (var i = 0; i < TIME_STEPS.length; i++) if (span / 4 <= TIME_STEPS[i]) return TIME_STEPS[i];
    return 600;
  }

  function summary(r) {
    if (r.key === "recharge") {
      var i90 = -1;
      for (var i = 0; i < r.lo.length; i++) if (r.lo[i] >= 90) { i90 = i; break; }
      return "Nothing on the fit uses capacitor. From empty it recharges past 90% after " + (i90 >= 0 ? secs(data.t[i90]) : secs(data.end)) + ".";
    }
    if (!r.stable) return "Not stable: after " + secs(r.dryAt) + " a module first finds too little capacitor to start its cycle.";
    return "Holds: settles around " + pct(r.settle) + ", lowest " + pct(r.lowest) + ".";
  }

  function render() {
    body.textContent = "";
    var r = run();
    if (data.runs.length > 1) {
      var pick = el("div", "fit-range-targets fit-cap-picks");
      pick.setAttribute("role", "group");
      pick.setAttribute("aria-label", "How the capacitor is fed");
      data.runs.forEach(function (x) {
        var b = el("button", "fit-range-target", x.label);
        b.type = "button";
        b.setAttribute("aria-pressed", x.key === r.key ? "true" : "false");
        b.addEventListener("click", function () { runKey = x.key; render(); });
        pick.appendChild(b);
      });
      body.appendChild(pick);
    }
    body.appendChild(el("p", "fit-ramp-sum" + (r.stable ? "" : " fit-over"), summary(r)));
    var readout = el("p", "fit-range-readout");
    readout.setAttribute("aria-live", "polite");
    body.appendChild(readout);
    var plot = el("div", "fit-range-plot");
    body.appendChild(plot);
    body.appendChild(el("p", "fit-cap-note", "Capacity " + Math.round(data.capacity).toLocaleString() + " GJ. Recharge is fastest at 25% (" +
      (Math.round(data.peak * 10) / 10).toLocaleString() + " GJ/s), the dashed line."));
    draw(r, plot, readout);
  }

  function draw(r, plot, readout) {
    var W = Math.max(body.clientWidth - 8, 260), H = W < 520 ? 200 : 260;
    var L = 44, R = 14, T = 12, B = 30;
    var n = data.t.length;
    function X(t) { return L + (W - L - R) * t / data.end; }
    function Y(v) { return T + (H - T - B) * (1 - v / 100); }
    var root = svg("svg", { viewBox: "0 0 " + W + " " + H, width: W, height: H, "class": "fit-range-svg", role: "img", tabindex: "0",
      "aria-label": "Capacitor percent, 0 to " + secs(data.end) + ". Arrow keys move the reading." });
    for (var v = 0; v <= 100; v += 25) {
      root.appendChild(svg("line", { x1: L, x2: W - R, y1: Y(v), y2: Y(v), "class": v === 25 ? "fit-cap-peak" : "fit-range-grid" }));
      var ty = svg("text", { x: L - 6, y: Y(v) + 4, "class": "fit-range-tick", "text-anchor": "end" });
      ty.textContent = v + "%";
      root.appendChild(ty);
    }
    var xStep = timeStep(data.end);
    for (var s = 0; s <= data.end + 1e-9; s += xStep) {
      var last = s + xStep > data.end + 1e-9;
      var tx = svg("text", { x: X(s), y: H - 10, "class": "fit-range-tick", "text-anchor": s === 0 ? "start" : (last ? "end" : "middle") });
      tx.textContent = s === 0 ? "0 s" : secs(s);
      root.appendChild(tx);
    }
    // The band: each slice's highest level left to right, then its
    // lowest back, so the swing of cycling modules reads as a width.
    var top = [], bottom = [];
    for (var i = 0; i < n; i++) {
      var t0 = i === 0 ? 0 : data.t[i - 1];
      top.push(X(t0).toFixed(1) + "," + Y(r.hi[i]).toFixed(1), X(data.t[i]).toFixed(1) + "," + Y(r.hi[i]).toFixed(1));
      bottom.unshift(X(data.t[i]).toFixed(1) + "," + Y(r.lo[i]).toFixed(1), X(t0).toFixed(1) + "," + Y(r.lo[i]).toFixed(1));
    }
    root.appendChild(svg("polygon", { points: top.concat(bottom).join(" "), "class": "fit-cap-band" }));
    if (!r.stable && r.dryAt > 0) {
      root.appendChild(svg("line", { x1: X(r.dryAt), x2: X(r.dryAt), y1: T, y2: H - B, "class": "fit-ramp-full fit-cap-dry" }));
    }
    var cross = svg("line", { y1: T, y2: H - B, "class": "fit-range-cross" });
    root.appendChild(cross);
    var hit = svg("rect", { x: L, y: T, width: W - L - R, height: H - T - B, "class": "fit-range-hit" });
    root.appendChild(hit);
    function place(i) {
      var x = X(data.t[i]);
      cross.setAttribute("x1", x);
      cross.setAttribute("x2", x);
      readout.textContent = "";
      readout.appendChild(el("span", "fit-range-at", "At " + secs(data.t[i])));
      var item = el("span", "fit-range-val");
      item.appendChild(el("b", null, r.lo[i] === r.hi[i] ? pct(r.lo[i]) : pct(r.lo[i]) + " to " + pct(r.hi[i])));
      item.appendChild(document.createTextNode(" capacitor"));
      readout.appendChild(item);
    }
    function move(i) { at = i; place(i); }
    hit.addEventListener("pointermove", function (ev) {
      var box = root.getBoundingClientRect();
      var px = (ev.clientX - box.left) / box.width * W;
      var t = (px - L) / (W - L - R) * data.end;
      move(Math.max(0, Math.min(n - 1, Math.round(t / data.end * n) - 1)));
    });
    root.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowRight" || ev.key === "ArrowLeft") {
        ev.preventDefault();
        move(Math.max(0, Math.min(n - 1, at + (ev.key === "ArrowRight" ? 1 : -1))));
      }
    });
    plot.appendChild(root);
    place(Math.min(at, n - 1));
  }

  document.addEventListener("click", function (ev) {
    if (!isOpen()) return;
    if (ev.target && ev.target.closest && ev.target.closest("[data-fit-cap-open]")) return;
    // A tap outside only closes the window: it never also presses
    // what lies behind it (a missed close on a touch screen).
    if (outside(dlg, ev)) {
      hide(false);
      ev.preventDefault();
      ev.stopPropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-fit-cap-open]") : null;
    if (!t) return;
    ev.preventDefault();
    open(t);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen()) hide(true);
  });
  return { open: open, refresh: refresh, close: hide };
})();
