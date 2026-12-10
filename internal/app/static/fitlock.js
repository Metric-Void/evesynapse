// Time to lock: the chart behind the Lock range glance tile. The
// stats block carries the fit's scan resolution, signature and typical
// targets in data-fit-lock (fitview.FitLock); lock times follow the
// game's formula, 40000 / (scan resolution * asinh(signature)^2)
// seconds. Three ways to read it: typical targets, a ship type's own
// signature from the static data (/fittings/ship-stats.json, which
// also gives its scan resolution, so the reverse lock reads too), or
// a custom signature. fit.js hands over the ship search
// (FitLock.source) and calls FitLock.refresh() after each re-simulate.
var FitLock = (function () {
  var SVGNS = "http://www.w3.org/2000/svg";
  var SIG_MIN = 10, SIG_MAX = 30000, SAMPLES = 160;
  var dlg = null, body = null, opener = null, data = null;
  var mode = "typical", ship = null, custom = 100, at = -1, hand = null;
  var shipInput = null, shipList = null, customInput = null, shipNote = null;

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
  function lockSecs(scanRes, sig) {
    var a = Math.asinh(Math.max(sig, 1));
    return 40000 / (scanRes * a * a);
  }
  function secs(v) {
    if (v < 10) return (Math.round(v * 10) / 10).toLocaleString() + " s";
    if (v < 60) return Math.round(v) + " s";
    v = Math.round(v);
    var s = v % 60;
    return Math.floor(v / 60) + "m " + (s < 10 ? "0" : "") + s + "s";
  }
  function metres(v) { return Math.round(v).toLocaleString() + " m"; }

  function build() {
    dlg = el("dialog", "fit-range fit-lock");
    dlg.setAttribute("popover", "manual");
    dlg.setAttribute("aria-labelledby", "fit-lock-title");
    var head = el("div", "fit-info-head");
    var close = el("button", "modal-close", "×");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", function () { hide(true); });
    var names = el("div", "fit-info-names");
    var h = el("h2", null, "Time to lock");
    h.id = "fit-lock-title";
    names.appendChild(h);
    names.appendChild(el("span", "fit-info-sub fit-lock-sub"));
    head.appendChild(names);
    head.appendChild(close);
    body = el("div", "fit-range-body");
    dlg.appendChild(head);
    dlg.appendChild(body);
    document.body.appendChild(dlg);
    buildForms();
    if (window.ResizeObserver) new ResizeObserver(function () { if (isOpen()) drawOnly(); }).observe(body);
  }

  // The two forms live across renders so the ship search keeps its
  // wiring and a typed value survives a re-simulate.
  var shipForm = null, customForm = null;
  function buildForms() {
    shipForm = el("div", "fit-range-custom fit-lock-form");
    var f = el("label", "fit-range-field");
    f.appendChild(el("span", null, "Ship"));
    var wrap = el("span", "searchwrap");
    shipInput = el("input");
    shipInput.type = "search";
    shipInput.placeholder = "Search ships";
    shipInput.autocomplete = "off";
    shipInput.setAttribute("aria-autocomplete", "list");
    shipList = el("ul", "suggest");
    shipList.setAttribute("role", "listbox");
    shipList.hidden = true;
    wrap.appendChild(shipInput);
    wrap.appendChild(shipList);
    f.appendChild(wrap);
    shipForm.appendChild(f);
    shipNote = el("p", "fit-range-hint");
    shipForm.appendChild(shipNote);
    wireShips();

    customForm = el("div", "fit-range-custom fit-lock-form");
    var c = el("label", "fit-range-field");
    c.appendChild(el("span", null, "Signature (m)"));
    customInput = el("input");
    customInput.type = "number";
    customInput.min = "1";
    customInput.max = String(SIG_MAX);
    customInput.step = "1";
    customInput.inputMode = "numeric";
    customInput.value = String(custom);
    customInput.addEventListener("input", function () {
      var v = parseFloat(customInput.value);
      if (v > 0) { custom = Math.min(v, SIG_MAX); at = -1; update(); }
    });
    c.appendChild(customInput);
    customForm.appendChild(c);
  }
  function wireShips() {
    if (!hand || !hand.ships || !shipInput || shipInput._fitSug) return;
    shipInput._fitSug = hand.ships(shipInput, shipList, pickShip);
  }
  function pickShip(it) {
    if (shipInput._fitSug) shipInput._fitSug.close();
    shipInput.value = it.name;
    shipNote.textContent = "Loading " + it.name + "…";
    fetch("/fittings/ship-stats.json?ship=" + encodeURIComponent(it.id), { headers: { "Accept": "application/json" } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (s) {
        ship = s && s.sig > 0 ? s : null;
        shipNote.textContent = ship ? "" : "That ship's signature is not in the static data.";
        at = -1;
        update();
      })
      .catch(function () { ship = null; shipNote.textContent = "Could not load that ship."; update(); });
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
    // The ship suggestions sit inside the dialog; anything else is out.
    return !box.contains(t);
  }
  function read() {
    var stats = document.querySelector(".fit-stats[data-fit-lock]");
    if (!stats) return null;
    try { return JSON.parse(stats.getAttribute("data-fit-lock")); } catch (e) { return null; }
  }
  function open(from) {
    data = read();
    if (!data || !(data.scanRes > 0)) return;
    if (!dlg) build();
    if (!dlg.showPopover) return;
    opener = from || document.activeElement;
    at = -1;
    if (!isOpen()) dlg.showPopover();
    render();
    var first = body.querySelector(".fit-range-target[aria-pressed=true]");
    if (first) try { first.focus({ preventScroll: true }); } catch (e) {}
  }
  function refresh() {
    if (!isOpen()) return;
    data = read();
    if (!data || !(data.scanRes > 0)) { hide(); return; }
    update();
  }

  // marks are the signatures the chart points out for the mode.
  function marks() {
    if (mode === "ship") return ship ? [{ label: ship.name, sig: ship.sig }] : [];
    if (mode === "custom") return [{ label: "Custom", sig: custom }];
    return data.targets || [];
  }
  function summary() {
    var r = data.scanRes;
    if (mode === "ship") {
      if (!ship) return "Pick a ship to see how long this fit takes to lock it, and how long it takes to lock this fit.";
      var a = /^[aeiou]/i.test(ship.name) ? "an" : "a";
      var out = "Locks " + a + " " + ship.name + " (" + metres(ship.sig) + ") in " + secs(lockSecs(r, ship.sig)) + ".";
      if (ship.scanRes > 0 && data.sig > 0) {
        out += " " + a.charAt(0).toUpperCase() + a.slice(1) + " " + ship.name + " locks this fit (" + metres(data.sig) + ") in " + secs(lockSecs(ship.scanRes, data.sig)) +
          " at its own scan resolution, " + Math.round(ship.scanRes).toLocaleString() + " mm, before skills and modules.";
      }
      return out;
    }
    if (mode === "custom") return "Locks a " + metres(custom) + " signature in " + secs(lockSecs(r, custom)) + ".";
    var t = data.targets || [];
    var fr = t.filter(function (x) { return x.label === "Frigate"; })[0];
    var bs = t.filter(function (x) { return x.label === "Battleship"; })[0];
    if (!fr || !bs) return "";
    return "Locks a frigate in " + secs(lockSecs(r, fr.sig)) + " and a battleship in " + secs(lockSecs(r, bs.sig)) + ".";
  }

  var plot = null, readout = null, sumEl = null, tableEl = null;
  // update refreshes what the figures change (the subtitle, summary,
  // table and chart) and leaves the forms in place, so a field being
  // typed in keeps its focus.
  function update() {
    if (!dlg || !isOpen() || !sumEl) return;
    dlg.querySelector(".fit-lock-sub").textContent = subtitle();
    sumEl.textContent = summary();
    if (tableEl) {
      var t = table();
      tableEl.replaceWith(t);
      tableEl = t;
    }
    drawOnly();
  }
  function subtitle() {
    return "Scan resolution " + Math.round(data.scanRes).toLocaleString() +
      " mm, lock range " + (Math.round(data.range / 100) / 10).toLocaleString() + " km";
  }
  function render() {
    wireShips();
    body.textContent = "";
    dlg.querySelector(".fit-lock-sub").textContent = subtitle();
    var pick = el("div", "fit-range-targets");
    pick.setAttribute("role", "group");
    pick.setAttribute("aria-label", "What to lock");
    [["typical", "Typical targets"], ["ship", "A ship"], ["custom", "Custom signature"]].forEach(function (m) {
      var b = el("button", "fit-range-target", m[1]);
      b.type = "button";
      b.setAttribute("aria-pressed", m[0] === mode ? "true" : "false");
      b.addEventListener("click", function () {
        mode = m[0];
        at = -1;
        render();
        if (mode === "ship" && shipInput) shipInput.focus();
        if (mode === "custom" && customInput) customInput.focus();
      });
      pick.appendChild(b);
    });
    body.appendChild(pick);
    if (mode === "ship") body.appendChild(shipForm);
    if (mode === "custom") body.appendChild(customForm);
    sumEl = el("p", "fit-ramp-sum", summary());
    body.appendChild(sumEl);
    readout = el("p", "fit-range-readout");
    readout.setAttribute("aria-live", "polite");
    body.appendChild(readout);
    plot = el("div", "fit-range-plot");
    body.appendChild(plot);
    tableEl = mode === "typical" ? table() : null;
    if (tableEl) body.appendChild(tableEl);
    drawOnly();
  }
  function table() {
    var t = el("table", "fit-range-table fit-lock-table");
    var hr = el("tr");
    ["Target", "Signature", "Time to lock"].forEach(function (h) { var th = el("th", null, h); th.scope = "col"; hr.appendChild(th); });
    var thead = el("thead");
    thead.appendChild(hr);
    t.appendChild(thead);
    var tb = el("tbody");
    (data.targets || []).forEach(function (x) {
      var tr = el("tr");
      tr.appendChild(el("td", null, x.label));
      tr.appendChild(el("td", null, metres(x.sig)));
      tr.appendChild(el("td", null, secs(lockSecs(data.scanRes, x.sig))));
      tb.appendChild(tr);
    });
    t.appendChild(tb);
    return t;
  }

  var Y_STEPS = [0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600];
  function yStep(span) {
    for (var i = 0; i < Y_STEPS.length; i++) if (span / 4 <= Y_STEPS[i]) return Y_STEPS[i];
    return 600;
  }

  function drawOnly() {
    if (!plot) return;
    plot.textContent = "";
    var W = Math.max(body.clientWidth - 8, 260), H = W < 520 ? 200 : 260;
    var L = 48, R = 14, T = 14, B = 30;
    var lo = Math.log10(SIG_MIN), hi = Math.log10(SIG_MAX);
    var r = data.scanRes;
    var top = lockSecs(r, SIG_MIN);
    var step = yStep(top);
    var yMax = Math.ceil(top / step) * step;
    function X(sig) { return L + (W - L - R) * (Math.log10(sig) - lo) / (hi - lo); }
    function Y(v) { return T + (H - T - B) * (1 - v / yMax); }
    var root = svg("svg", { viewBox: "0 0 " + W + " " + H, width: W, height: H, "class": "fit-range-svg", role: "img", tabindex: "0",
      "aria-label": "Time to lock against signature, " + SIG_MIN + " to " + SIG_MAX.toLocaleString() + " m. Arrow keys move the reading." });
    for (var v = 0; v <= yMax + 1e-9; v += step) {
      root.appendChild(svg("line", { x1: L, x2: W - R, y1: Y(v), y2: Y(v), "class": "fit-range-grid" }));
      var ty = svg("text", { x: L - 6, y: Y(v) + 4, "class": "fit-range-tick", "text-anchor": "end" });
      ty.textContent = v === 0 ? "0 s" : secs(v);
      root.appendChild(ty);
    }
    var ticks = W < 520 ? [10, 100, 1000, 10000] : [10, 30, 100, 300, 1000, 3000, 10000, 30000];
    ticks.forEach(function (s, i) {
      var tx = svg("text", { x: X(s), y: H - 10, "class": "fit-range-tick", "text-anchor": i === 0 ? "start" : (s === SIG_MAX ? "end" : "middle") });
      tx.textContent = metres(s);
      root.appendChild(tx);
    });
    var sigs = [], pts = [];
    for (var i = 0; i < SAMPLES; i++) {
      var sg = Math.pow(10, lo + (hi - lo) * i / (SAMPLES - 1));
      sigs.push(sg);
      pts.push(X(sg).toFixed(1) + "," + Y(lockSecs(r, sg)).toFixed(1));
    }
    root.appendChild(svg("polyline", { points: pts.join(" "), "class": "fit-range-line fit-lock-line" }));
    // Neighbouring labels alternate above and below the curve so close
    // signatures (capsule and frigate) stay readable.
    marks().forEach(function (m, k) {
      if (!(m.sig >= SIG_MIN && m.sig <= SIG_MAX)) return;
      var x = X(m.sig), y = Y(lockSecs(r, m.sig));
      root.appendChild(svg("circle", { cx: x, cy: y, r: 3.5, "class": "fit-lock-dot" }));
      var lb = svg("text", { x: x + 5, y: k % 2 ? y + 15 : y - 7, "class": "fit-range-tick fit-lock-label" });
      lb.textContent = m.label;
      root.appendChild(lb);
    });
    var cross = svg("line", { y1: T, y2: H - B, "class": "fit-range-cross" });
    root.appendChild(cross);
    var hit = svg("rect", { x: L, y: T, width: W - L - R, height: H - T - B, "class": "fit-range-hit" });
    root.appendChild(hit);
    // The reading follows a signature, not a sample: a mark reads at
    // its own value, the pointer and arrow keys at the curve's samples.
    function place(sig) {
      var x = X(sig);
      cross.setAttribute("x1", x);
      cross.setAttribute("x2", x);
      readout.textContent = "";
      readout.appendChild(el("span", "fit-range-at", "At " + metres(sig) + " signature"));
      var item = el("span", "fit-range-val");
      item.appendChild(document.createTextNode("locks in "));
      item.appendChild(el("b", null, secs(lockSecs(r, sig))));
      readout.appendChild(item);
    }
    function nearest(sig) {
      var t = (Math.log10(sig) - lo) / (hi - lo);
      return Math.max(0, Math.min(SAMPLES - 1, Math.round(t * (SAMPLES - 1))));
    }
    function move(i) { at = sigs[i]; place(at); }
    hit.addEventListener("pointermove", function (ev) {
      var box = root.getBoundingClientRect();
      var px = (ev.clientX - box.left) / box.width * W;
      var t = (px - L) / (W - L - R);
      move(Math.max(0, Math.min(SAMPLES - 1, Math.round(t * (SAMPLES - 1)))));
    });
    root.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowRight" || ev.key === "ArrowLeft") {
        ev.preventDefault();
        move(Math.max(0, Math.min(SAMPLES - 1, nearest(at) + (ev.key === "ArrowRight" ? 1 : -1))));
      }
    });
    plot.appendChild(root);
    if (!(at > 0)) {
      var m = marks();
      at = m.length ? m[Math.min(1, m.length - 1)].sig : 100;
    }
    at = Math.max(SIG_MIN, Math.min(SIG_MAX, at));
    place(at);
  }

  // source takes fit.js's ship search: ships(input, list, pick) wires a
  // suggester on the input and calls pick with the chosen row.
  function source(s) { hand = s; wireShips(); }

  document.addEventListener("click", function (ev) {
    if (!isOpen()) return;
    if (ev.target && ev.target.closest && ev.target.closest("[data-fit-lock-open]")) return;
    // A tap outside only closes the window: it never also presses
    // what lies behind it (a missed close on a touch screen).
    if (outside(dlg, ev)) {
      hide(false);
      ev.preventDefault();
      ev.stopPropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-fit-lock-open]") : null;
    if (!t) return;
    ev.preventDefault();
    open(t);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen()) hide(true);
  });
  return { open: open, refresh: refresh, close: hide, source: source };
})();
