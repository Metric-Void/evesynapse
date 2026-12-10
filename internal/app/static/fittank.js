// Tank under fire: the chart behind the EHP tile and the Defense
// panel's Details button. The server simulates every figure
// (fitview.FitTank): shield, armor and hull under a steady stream of
// damage, the repairers running on the capacitor beside every other
// cycling module, so a fit whose capacitor runs dry loses its repairs.
// The stats block carries the starting run (an even mix at the fit's
// own damage) in data-fit-tank. Any other damage (an ammunition type,
// a saved fit, a custom mix, another damage figure) is posted to
// /fittings/tank/ where the editor can post the fit (fit.js hands over
// its payload and its search boxes through FitTank.source). Read-only
// copies keep the even mix. fit.js calls FitTank.refresh() after each
// re-simulate.
var FitTank = (function () {
  var SVGNS = "http://www.w3.org/2000/svg";
  var LAYERS = ["shield", "armor", "hull"];
  var dlg = null, body = null, picks = null, form = null, status = null, sum = null, readout = null, plot = null, rows = null, opener = null;
  var data = null, base = null, at = 0, src = null, seq = 0, timer = 0;
  // pick is what the visitor asked for: the damage's source and its
  // details, and the incoming damage (0: the default).
  var pick = { source: "omni", ammo: 0, ammoName: "", fit: 0, fitName: "", mix: { em: 25, th: 25, kin: 25, exp: 25 }, dps: 0 };
  var fields = {};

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
  function num(v) { return Math.round(v).toLocaleString(); }
  function one(v) { return (Math.round(v * 10) / 10).toLocaleString(); }
  function secs(v) {
    v = Math.round(v);
    if (v < 60) return v + "s";
    var s = v % 60;
    return Math.floor(v / 60) + "m " + (s < 10 ? "0" : "") + s + "s";
  }

  function field(name, label, min, max, step) {
    var l = el("label", "fit-range-field");
    l.appendChild(el("span", null, label));
    var i = el("input");
    i.type = "number";
    i.name = name;
    i.min = min;
    i.max = max;
    i.step = step;
    i.inputMode = "decimal";
    l.appendChild(i);
    fields[name] = l;
    return l;
  }
  // search is a labelled search box for the editor's suggester.
  function search(name, label, placeholder) {
    var l = el("label", "fit-range-field fit-tank-search");
    l.appendChild(el("span", null, label));
    var wrap = el("span", "searchwrap");
    var i = el("input");
    i.type = "text";
    i.name = name;
    i.placeholder = placeholder;
    i.autocomplete = "off";
    i.setAttribute("role", "combobox");
    i.setAttribute("aria-expanded", "false");
    i.setAttribute("aria-autocomplete", "list");
    var list = el("ul", "suggest");
    list.id = "fit-tank-" + name + "-suggest";
    list.setAttribute("role", "listbox");
    list.hidden = true;
    i.setAttribute("aria-controls", list.id);
    wrap.appendChild(i);
    wrap.appendChild(list);
    l.appendChild(wrap);
    fields[name] = l;
    return l;
  }

  function build() {
    dlg = el("dialog", "fit-range fit-tank");
    dlg.setAttribute("popover", "manual");
    dlg.setAttribute("aria-labelledby", "fit-tank-title");
    var head = el("div", "fit-info-head");
    var close = el("button", "modal-close", "×");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", function () { hide(true); });
    var names = el("div", "fit-info-names");
    var h = el("h2", null, "Tank under fire");
    h.id = "fit-tank-title";
    names.appendChild(h);
    names.appendChild(el("span", "fit-info-sub", "From full, under a steady stream of damage, repairs running on the capacitor"));
    head.appendChild(names);
    head.appendChild(close);
    picks = el("div", "fit-range-targets");
    picks.setAttribute("role", "group");
    picks.setAttribute("aria-label", "Incoming damage");
    buildForm();
    sum = el("div", "fit-tank-sum");
    readout = el("p", "fit-range-readout");
    readout.setAttribute("aria-live", "polite");
    plot = el("div", "fit-range-plot");
    rows = el("table", "fit-range-table fit-tank-layers");
    body = el("div", "fit-range-body");
    body.appendChild(picks);
    body.appendChild(form);
    body.appendChild(sum);
    body.appendChild(readout);
    body.appendChild(plot);
    body.appendChild(rows);
    dlg.appendChild(head);
    dlg.appendChild(body);
    document.body.appendChild(dlg);
    if (window.ResizeObserver) new ResizeObserver(function () { if (isOpen()) draw(); }).observe(plot);
  }

  // The form is built once and only shown or hidden in parts, so a
  // redraw never takes the focus out of a field.
  function buildForm() {
    form = el("form", "fit-range-custom");
    var incoming = el("fieldset");
    incoming.appendChild(el("legend", null, "Incoming"));
    incoming.appendChild(field("dps", "Damage per second", 0, 1000000, 10));
    incoming.appendChild(search("ammo", "Ammunition", "Search charges"));
    incoming.appendChild(search("fit", "Saved or public fit", "Search fits"));
    var mix = el("fieldset", "fit-tank-mix");
    mix.appendChild(el("legend", null, "Damage types (%)"));
    mix.appendChild(field("em", "EM", 0, 100, 1));
    mix.appendChild(field("th", "Thermal", 0, 100, 1));
    mix.appendChild(field("kin", "Kinetic", 0, 100, 1));
    mix.appendChild(field("exp", "Explosive", 0, 100, 1));
    form.appendChild(incoming);
    form.appendChild(mix);
    status = el("p", "fit-range-hint");
    status.setAttribute("aria-live", "polite");
    form.appendChild(status);
    ["em", "th", "kin", "exp"].forEach(function (k) { fields[k].querySelector("input").value = pick.mix[k]; });
    form.addEventListener("submit", function (ev) { ev.preventDefault(); fetchRun(); });
    form.addEventListener("input", function (ev) {
      var t = ev.target, v = parseFloat(t.value);
      if (t.name === "dps") {
        pick.dps = isFinite(v) && v > 0 ? v : 0;
      } else if (t.name in pick.mix) {
        pick.mix[t.name] = isFinite(v) && v > 0 ? v : 0;
      } else {
        return;
      }
      later();
    });
  }
  function later() {
    window.clearTimeout(timer);
    timer = window.setTimeout(fetchRun, 250);
  }
  // wire hands the search boxes to the editor's suggester once.
  function wire() {
    if (!src || form.dataset.wired) return;
    form.dataset.wired = "1";
    var ammo = fields.ammo.querySelector("input"), fit = fields.fit.querySelector("input");
    if (src.ammo) src.ammo(ammo, fields.ammo.querySelector(".suggest"), function (id, name) {
      pick.ammo = id;
      pick.ammoName = name;
      ammo.value = name;
      fetchRun();
    });
    if (src.fits) src.fits(fit, fields.fit.querySelector(".suggest"), function (id, name) {
      pick.fit = id;
      pick.fitName = name;
      fit.value = name;
      fetchRun();
    });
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
    var stats = document.querySelector(".fit-stats[data-fit-tank]");
    if (!stats) return null;
    try { return JSON.parse(stats.getAttribute("data-fit-tank")); } catch (e) { return null; }
  }
  // asked is true when the visitor's pick differs from the stats
  // block's starting run, which then needs the server.
  function asked() { return !!src && (pick.source !== "omni" || pick.dps > 0); }

  function open(from) {
    base = read();
    if (!base || !base.layers) return;
    if (!dlg) build();
    if (!dlg.showPopover) return;
    wire();
    opener = from || document.activeElement;
    if (!asked()) data = base;
    at = 0;
    if (!isOpen()) dlg.showPopover();
    render();
    if (asked()) fetchRun();
    var first = picks.querySelector("[aria-pressed=true]");
    if (first) try { first.focus({ preventScroll: true }); } catch (e) {}
  }
  function refresh() {
    if (!isOpen()) return;
    base = read();
    if (!base || !base.layers) { hide(); return; }
    if (asked()) { fetchRun(); return; }
    data = base;
    render();
  }

  // fetchRun asks the server for the pick, when it needs one; a pick
  // still missing its ammunition or fit waits for it.
  function fetchRun() {
    if (!asked()) { data = base; status.textContent = ""; render(); return; }
    // A pick still missing its charge or fit shows no chart rather
    // than the last one, which was for other damage.
    if ((pick.source === "ammo" && !pick.ammo) || (pick.source === "fit" && !pick.fit)) {
      data = null;
      status.textContent = pick.source === "ammo" ? "Search for a charge to see its damage." : "Search for a fit to see its damage.";
      render();
      return;
    }
    var payload = src.payload ? src.payload() : null;
    if (!payload) return;
    payload.tank = { source: pick.source, ammo: pick.ammo, fit: pick.fit, dps: pick.dps, mix: pick.mix };
    var n = ++seq;
    fetch("/fittings/tank/", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Accept": "application/json" },
      body: JSON.stringify(payload)
    }).then(function (resp) {
      return resp.ok ? resp.json() : null;
    }).then(function (res) {
      if (n !== seq || !isOpen()) return;
      if (!res || res.error || !res.layers) {
        data = null;
        render();
        status.textContent = (res && res.error) || "That damage couldn't be worked out. Change a figure to try again.";
        return;
      }
      status.textContent = "";
      data = res;
      render();
    }).catch(function () {
      if (n === seq) status.textContent = "That damage couldn't be worked out. Change a figure to try again.";
    });
  }

  function mixNote(m) {
    var parts = [];
    [["em", "EM"], ["th", "thermal"], ["kin", "kinetic"], ["exp", "explosive"]].forEach(function (p) {
      if (m[p[0]] > 0) parts.push(Math.round(m[p[0]]) + "% " + p[1]);
    });
    return parts.join(", ");
  }
  function choices() {
    var out = [{ key: "omni", label: "Omni", note: "An even mix of all four types" }];
    if (src) {
      if (src.ammo) out.push({ key: "ammo", label: "Ammunition", note: pick.ammoName || "One charge's damage types" });
      if (src.fits) out.push({ key: "fit", label: "Another fit", note: pick.fitName || "A saved or public fit's damage" });
      out.push({ key: "custom", label: "Custom", note: mixNote(pick.mix) || "Your own mix" });
    }
    return out;
  }

  function render() {
    picks.textContent = "";
    choices().forEach(function (c) {
      var b = el("button", "fit-range-target");
      b.type = "button";
      b.setAttribute("aria-pressed", c.key === pick.source ? "true" : "false");
      b.appendChild(el("b", null, c.label));
      b.appendChild(el("small", null, c.note));
      b.addEventListener("click", function () {
        if (pick.source === c.key) return;
        pick.source = c.key;
        render();
        fetchRun();
        var box = c.key === "ammo" || c.key === "fit" ? fields[c.key].querySelector("input") : null;
        if (box && !box.value) try { box.focus({ preventScroll: true }); } catch (e) {}
      });
      picks.appendChild(b);
    });
    form.hidden = !src;
    fields.ammo.hidden = pick.source !== "ammo";
    fields.fit.hidden = pick.source !== "fit";
    form.querySelector(".fit-tank-mix").hidden = pick.source !== "custom";
    var dps = fields.dps.querySelector("input");
    dps.placeholder = num(pick.source === "fit" && data && data.source === "fit" ? data.dps : (base ? base.dps : 0));
    fields.dps.querySelector("span").textContent = pick.dps > 0 ? "Damage per second" : (pick.source === "fit" ? "Damage per second (the fit's own)" : "Damage per second (your fit's own)");
    summary();
    layerRows();
    draw();
  }

  function summary() {
    sum.textContent = "";
    if (!data) return;
    var line = el("p", "fit-ramp-sum");
    var what = num(data.dps) + " damage a second" + (data.name ? " from " + data.name : "") + " (" + mixNote(data.mix) + ")";
    if (data.breakAt > 0) {
      line.classList.add("fit-over");
      line.textContent = "Breaks after " + secs(data.breakAt) + " under " + what + ".";
    } else {
      line.textContent = "Holds under " + what + ": it dips to " + one(data.settle) + "% of its effective hit points.";
    }
    sum.appendChild(line);
    if (data.capDryAt > 0) {
      var cap = el("p", "fit-ramp-sum fit-over", "The capacitor runs too low for a repairer after " + secs(data.capDryAt) + "; from then the repairs only run as the capacitor allows.");
      sum.appendChild(cap);
    }
    // Fleet effects' remote repairers, in the figures and the run.
    var fleet = data.layers.filter(function (l) { return l.remote > 0; }).map(function (l) {
      return one(l.remote) + " EHP/s to the " + l.label.toLowerCase();
    });
    if (fleet.length) {
      var last = fleet.pop();
      sum.appendChild(el("p", "fit-ramp-sum", "Fleet repairs add " + (fleet.length ? fleet.join(", ") + " and " : "") + last + "."));
    }
  }

  function layerRows() {
    rows.textContent = "";
    if (!data) return;
    var head = el("tr");
    ["Layer", "Effective HP", "Repair at best", "Repair on capacitor", "Broke"].forEach(function (h, i) {
      var th = el("th", null, h);
      th.scope = "col";
      if (i) th.className = "num";
      head.appendChild(th);
    });
    var thead = el("thead");
    thead.appendChild(head);
    rows.appendChild(thead);
    var tb = el("tbody");
    data.layers.forEach(function (l) {
      var tr = el("tr");
      var th = el("th", "k-" + (l.key === "hull" ? "structure" : l.key), l.label);
      th.scope = "row";
      tr.appendChild(th);
      tr.appendChild(el("td", "num", num(l.ehp)));
      tr.appendChild(el("td", "num", l.tank > 0 ? one(l.tank) + " EHP/s" : "-"));
      var held = el("td", "num", l.tank > 0 ? one(l.held) + " EHP/s" : "-");
      if (l.tank > 0 && l.held < l.tank * 0.995) held.classList.add("fit-over");
      tr.appendChild(held);
      tr.appendChild(el("td", "num", l.brokeAt > 0 ? secs(l.brokeAt) : "Held"));
      tb.appendChild(tr);
    });
    rows.appendChild(tb);
  }

  var TIME_STEPS = [5, 10, 15, 30, 60, 120, 300, 600];
  function timeStep(span) {
    for (var i = 0; i < TIME_STEPS.length; i++) if (span / 4 <= TIME_STEPS[i]) return TIME_STEPS[i];
    return 600;
  }
  function niceStep(span) {
    var raw = span / 4, mag = Math.pow(10, Math.floor(Math.log10(raw || 1)));
    var f = raw / mag;
    return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10) * mag;
  }
  function short(v) {
    if (v >= 1e6) return one(v / 1e6) + "M";
    if (v >= 1e4) return Math.round(v / 1e3) + "k";
    return num(v);
  }

  // draw stacks the layers, hull at the bottom and shield on top, in
  // effective hit points, with the capacitor as a line on its own
  // 0 to 100% scale at the right.
  function draw() {
    plot.textContent = "";
    if (!data || !data.t || !data.t.length) { readout.textContent = ""; return; }
    var W = Math.max(plot.clientWidth || body.clientWidth - 8, 260), H = W < 520 ? 210 : 270;
    var cap = data.cap && data.cap.length ? data.cap : null;
    var L = 48, R = cap ? 40 : 14, T = 12, B = 30;
    var n = data.t.length, end = data.end || 1;
    var total = data.layers.reduce(function (a, l) { return a + l.ehp; }, 0) || 1;
    var yStep = niceStep(total), yMax = Math.ceil(total / yStep) * yStep;
    function X(t) { return L + (W - L - R) * t / end; }
    function Y(v) { return T + (H - T - B) * (1 - v / yMax); }
    function C(v) { return T + (H - T - B) * (1 - v / 100); }
    var root = svg("svg", { viewBox: "0 0 " + W + " " + H, width: W, height: H, "class": "fit-range-svg", role: "img", tabindex: "0",
      "aria-label": "Effective hit points left in shield, armor and hull, 0 to " + secs(end) + (cap ? ", with the capacitor percent" : "") + ". Arrow keys move the reading." });
    for (var v = 0; v <= yMax + 1e-9; v += yStep) {
      root.appendChild(svg("line", { x1: L, x2: W - R, y1: Y(v), y2: Y(v), "class": "fit-range-grid" }));
      var ty = svg("text", { x: L - 6, y: Y(v) + 4, "class": "fit-range-tick", "text-anchor": "end" });
      ty.textContent = short(v);
      root.appendChild(ty);
    }
    if (cap) {
      for (var c = 0; c <= 100; c += 50) {
        var tc = svg("text", { x: W - R + 6, y: C(c) + 4, "class": "fit-range-tick fit-tank-captick" });
        tc.textContent = c + "%";
        root.appendChild(tc);
      }
    }
    var xStep = timeStep(end);
    for (var s = 0; s <= end + 1e-9; s += xStep) {
      var last = s + xStep > end + 1e-9;
      var tx = svg("text", { x: X(s), y: H - 10, "class": "fit-range-tick", "text-anchor": s === 0 ? "start" : (last ? "end" : "middle") });
      tx.textContent = s === 0 ? "0 s" : secs(s);
      root.appendChild(tx);
    }
    // Stacked areas: each layer's band runs from the layers under it
    // to its own top.
    var under = new Array(n).fill(0);
    [2, 1, 0].forEach(function (li) {
      var left = data.left[li];
      if (!data.layers[li].ehp) return;
      var top = [], bottom = [];
      for (var i = 0; i < n; i++) {
        var x = X(data.t[i]).toFixed(1);
        top.push(x + "," + Y(under[i] + left[i]).toFixed(1));
        bottom.unshift(x + "," + Y(under[i]).toFixed(1));
      }
      root.appendChild(svg("polygon", { points: top.concat(bottom).join(" "), "class": "fit-tank-area fit-tank-" + LAYERS[li] }));
      root.appendChild(svg("polyline", { points: top.join(" "), "class": "fit-tank-edge fit-tank-" + LAYERS[li] }));
      for (var j = 0; j < n; j++) under[j] += left[j];
    });
    if (cap) {
      root.appendChild(svg("polyline", { points: data.t.map(function (t, i) { return X(t).toFixed(1) + "," + C(cap[i]).toFixed(1); }).join(" "), "class": "fit-tank-cap" }));
    }
    if (data.capDryAt > 0 && data.capDryAt <= end) {
      root.appendChild(svg("line", { x1: X(data.capDryAt), x2: X(data.capDryAt), y1: T, y2: H - B, "class": "fit-ramp-full fit-cap-dry" }));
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
      data.layers.forEach(function (l, li) {
        if (!l.ehp) return;
        var item = el("span", "fit-range-val");
        item.appendChild(el("i", "fit-tank-key fit-tank-" + LAYERS[li]));
        item.appendChild(el("b", null, num(data.left[li][i])));
        item.appendChild(document.createTextNode(" " + l.label.toLowerCase()));
        readout.appendChild(item);
      });
      if (cap) {
        var c = el("span", "fit-range-val");
        c.appendChild(el("i", "fit-tank-key fit-tank-capkey"));
        c.appendChild(el("b", null, one(cap[i]) + "%"));
        c.appendChild(document.createTextNode(" capacitor"));
        readout.appendChild(c);
      }
    }
    function move(i) { at = i; place(i); }
    hit.addEventListener("pointermove", function (ev) {
      var box = root.getBoundingClientRect();
      var px = (ev.clientX - box.left) / box.width * W;
      var t = (px - L) / (W - L - R) * end;
      move(Math.max(0, Math.min(n - 1, Math.round(t / end * (n - 1)))));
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
    if (ev.target && ev.target.closest && ev.target.closest("[data-fit-tank-open]")) return;
    // A tap outside only closes the window: it never also presses
    // what lies behind it (a missed close on a touch screen).
    if (outside(dlg, ev)) {
      hide(false);
      ev.preventDefault();
      ev.stopPropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-fit-tank-open]") : null;
    if (!t) return;
    ev.preventDefault();
    open(t);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen()) hide(true);
  });
  // source is fit.js's hand-over: the fit payload and the search
  // boxes for charges and fits (fits only when signed in).
  return { open: open, refresh: refresh, close: hide, source: function (s) { src = s; } };
})();
