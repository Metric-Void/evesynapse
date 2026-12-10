// Damage at range: the chart behind the workbench's DPS sparkline.
// The server works out every figure (fitview.FitRange): the stats
// block carries them in data-fit-range, a distance axis and, per
// target, the total and each weapon group's damage per second.
// This file only draws. The chart is a manual popover in the top
// layer, built once and kept on the body, so a re-simulate that
// replaces the stats block leaves it open; fit.js calls
// FitRange.refresh() after each one to redraw from the fresh data.
// The Custom target (the damage modeler) is the one exception to the
// stats block: where the editor can post the fit (fit.js hands over
// its payload through FitRange.source), the visitor's target goes to
// /fittings/damage/ and the server answers with its curve.
var FitRange = (function () {
  var SVGNS = "http://www.w3.org/2000/svg";
  var dlg = null, plot = null, readout = null, legend = null, table = null, picks = null, opener = null;
  var data = null, target = "any", at = 0;
  // The custom target: its fields, the server's answer for them, the
  // fit payload source, and the request bookkeeping.
  var form = null, hpRow = null, topBtn = null, source = null, customData = null, customSeq = 0, customTimer = 0;
  var custom = { sig: 130, speed: 250, heading: 90, selfSpeed: 0, selfHeading: 0, hp: 4700, dist: 0 };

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
  function fmt(v) { return v >= 100 ? Math.round(v).toLocaleString() : (Math.round(v * 10) / 10).toLocaleString(); }
  function km(v) { return (Math.round(v * 10) / 10).toLocaleString() + " km"; }

  function build() {
    dlg = el("dialog", "fit-range");
    dlg.setAttribute("popover", "manual");
    dlg.setAttribute("aria-labelledby", "fit-range-title");
    var head = el("div", "fit-info-head");
    var close = el("button", "modal-close", "\u00d7");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    close.addEventListener("click", function () { hide(true); });
    var names = el("div", "fit-info-names");
    var h = el("h2", null, "Damage at range");
    h.id = "fit-range-title";
    names.appendChild(h);
    names.appendChild(el("span", "fit-info-sub", "Expected damage per second by distance from your ship"));
    head.appendChild(names);
    head.appendChild(close);
    picks = el("div", "fit-range-targets");
    picks.setAttribute("role", "group");
    picks.setAttribute("aria-label", "Target");
    buildForm();
    readout = el("p", "fit-range-readout");
    readout.setAttribute("aria-live", "polite");
    plot = el("div", "fit-range-plot");
    legend = el("ul", "fit-range-legend");
    var details = el("details", "fit-range-tablewrap");
    details.appendChild(el("summary", null, "Table"));
    table = el("table", "fit-range-table");
    details.appendChild(table);
    var body = el("div", "fit-range-body");
    body.appendChild(picks);
    body.appendChild(form);
    body.appendChild(readout);
    body.appendChild(plot);
    body.appendChild(legend);
    body.appendChild(details);
    dlg.appendChild(head);
    dlg.appendChild(body);
    document.body.appendChild(dlg);
    if (window.ResizeObserver) new ResizeObserver(function () { if (isOpen()) draw(); }).observe(plot);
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
  function outside(el, ev) {
    var t = ev.target;
    if (!t || !el) return false;
    if (t === el) {
      if (typeof ev.clientX !== "number" || typeof ev.clientY !== "number" || !el.getBoundingClientRect) return false;
      var r = el.getBoundingClientRect();
      if (!r.width && !r.height) return false;
      return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
    }
    if (el.contains) return !el.contains(t);
    return !(t.closest && t.closest(".fit-range"));
  }

  function read() {
    var stats = document.querySelector(".fit-stats[data-fit-range]");
    if (!stats) return null;
    try { return JSON.parse(stats.getAttribute("data-fit-range")); } catch (e) { return null; }
  }

  function open(from) {
    data = read();
    if (!data) return;
    if (!dlg) build();
    if (!dlg.showPopover) return;
    opener = from || document.activeElement;
    if (!isOpen()) dlg.showPopover();
    render();
    var first = picks.querySelector("[aria-pressed=true]");
    if (first) try { first.focus({ preventScroll: true }); } catch (e) {}
  }

  // A fresh simulation: redraw from its data, or close when the
  // fit no longer does any damage.
  function refresh() {
    if (!isOpen()) return;
    data = read();
    if (!data) { hide(); return; }
    render();
    if (target === "custom") fetchCustom();
  }

  // ax is the distance axis in use: the custom answer carries its
  // own (the presets' plus the typed distance).
  function ax() { return target === "custom" && customData ? customData : data; }
  function rawCurves() {
    if (target === "custom") return customData ? customData.curves.custom : data.curves.any;
    return (data.curves && data.curves[target]) || data.curves.any;
  }
  // off holds the weapon groups switched out of the chart, by label;
  // it outlives a fresh simulation while the group is still there.
  var off = {};
  function isOff(i) { var g = ax().groups[i - 1]; return i > 0 && !!g && !!off[g.label]; }
  // curves is the chart's lines with the switched-off groups left out
  // of the total (the total is the groups' sum).
  function curves() {
    var c = rawCurves();
    if (c.length <= 2) return c;
    var total = c[0].map(function (_, x) {
      var t = 0;
      for (var g = 1; g < c.length; g++) if (!isOff(g)) t += c[g][x];
      return Math.round(t * 10) / 10;
    });
    return [total].concat(c.slice(1));
  }

  function render() {
    if (target === "custom" ? !source : !data.curves[target]) target = "any";
    picks.textContent = "";
    var opts = data.targets.slice();
    if (source) opts.push({ key: "custom", label: "Custom", note: customNote() });
    opts.forEach(function (t) {
      var b = el("button", "fit-range-target");
      b.type = "button";
      b.setAttribute("aria-pressed", t.key === target ? "true" : "false");
      b.setAttribute("data-key", t.key);
      b.appendChild(el("b", null, t.label));
      b.appendChild(el("small", null, t.note));
      b.addEventListener("click", function () { pick(t.key); });
      picks.appendChild(b);
    });
    form.hidden = target !== "custom";
    hpRow.hidden = !data.breacher;
    topBtn.textContent = "Top speed " + Math.round(data.speed || 0).toLocaleString();
    topBtn.hidden = !(data.speed > 0);
    if (at >= ax().km.length) at = 0;
    legendRows();
    tableRows();
    draw();
  }

  // The custom target's form: built once and only shown or hidden,
  // so a redraw never takes the focus out of a field.
  var status = null, edited = false;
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
    i.value = custom[name];
    l.appendChild(i);
    return l;
  }
  function buildForm() {
    form = el("form", "fit-range-custom");
    form.hidden = true;
    var them = el("fieldset");
    them.appendChild(el("legend", null, "Target"));
    them.appendChild(field("sig", "Signature (m)", 1, 100000, 1));
    them.appendChild(field("speed", "Speed (m/s)", 0, 100000, 1));
    them.appendChild(field("heading", "Heading (°)", -180, 180, 5));
    hpRow = field("hp", "Hit points", 0, 1000000000, 100);
    them.appendChild(hpRow);
    var me = el("fieldset");
    me.appendChild(el("legend", null, "Your ship"));
    var speed = field("selfSpeed", "Speed (m/s)", 0, 100000, 1);
    topBtn = el("button", "btn btn-quiet fit-range-top");
    topBtn.type = "button";
    topBtn.addEventListener("click", function () {
      form.elements.selfSpeed.value = Math.round(data.speed || 0);
      changed(form.elements.selfSpeed);
    });
    speed.appendChild(topBtn);
    me.appendChild(speed);
    me.appendChild(field("selfHeading", "Heading (°)", -180, 180, 5));
    me.appendChild(field("dist", "Reading at (km)", 0, 300, 0.5));
    form.appendChild(them);
    form.appendChild(me);
    form.appendChild(el("p", "fit-range-hint", "Headings run from your line of fire: the target flies away at 0°, across at 90° and at you at 180°. You fly at the target at 0°."));
    status = el("p", "fit-range-hint");
    status.setAttribute("aria-live", "polite");
    form.appendChild(status);
    form.addEventListener("submit", function (ev) { ev.preventDefault(); fetchCustom(); });
    form.addEventListener("input", function (ev) { changed(ev.target); });
  }
  function changed(input) {
    var v = parseFloat(input.value);
    if (!input.name || !isFinite(v)) return;
    custom[input.name] = v;
    edited = true;
    var note = picks.querySelector("[data-key=custom] small");
    if (note) note.textContent = customNote();
    window.clearTimeout(customTimer);
    customTimer = window.setTimeout(fetchCustom, 250);
  }
  function customNote() {
    var n = function (v) { return Math.round(v).toLocaleString(); };
    var s = n(custom.sig) + " m signature, " + n(custom.speed) + " m/s at " + n(custom.heading) + "°";
    if (custom.selfSpeed > 0) s += ", you at " + n(custom.selfSpeed) + " m/s";
    return s;
  }
  // pick switches target. The first switch to Custom starts from the
  // preset in view, so the custom curve begins where the chart was.
  function pick(key) {
    if (key === "custom" && target !== "custom") {
      var from = null;
      data.targets.forEach(function (t) { if (t.key === target && t.target) from = t.target; });
      if (from && !edited) {
        ["sig", "speed", "heading", "hp"].forEach(function (k) {
          custom[k] = from[k] || 0;
          form.elements[k].value = custom[k];
        });
      }
      target = key;
      render();
      fetchCustom();
      return;
    }
    target = key;
    render();
  }
  function fetchCustom() {
    if (!source || target !== "custom") return;
    var payload = source();
    if (!payload) return;
    payload.target = {
      sig: custom.sig, speed: custom.speed, heading: custom.heading,
      selfSpeed: custom.selfSpeed, selfHeading: custom.selfHeading, hp: custom.hp, at: custom.dist
    };
    var seq = ++customSeq;
    fetch("/fittings/damage/", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Accept": "application/json" },
      body: JSON.stringify(payload)
    }).then(function (resp) {
      return resp.ok ? resp.json() : null;
    }).then(function (res) {
      if (seq !== customSeq || !isOpen() || target !== "custom") return;
      if (!res || !res.curves || !res.curves.custom) {
        status.textContent = "That target's damage couldn't be worked out. Change a figure to try again.";
        return;
      }
      status.textContent = "";
      customData = res;
      at = custom.dist > 0 ? nearest(custom.dist) : Math.min(at, res.km.length - 1);
      legendRows();
      tableRows();
      draw();
    }).catch(function () {
      if (seq === customSeq) status.textContent = "That target's damage couldn't be worked out. Change a figure to try again.";
    });
  }

  function series() {
    var out = [{ label: "Total", reach: "", cls: "fr-total" }];
    ax().groups.forEach(function (g, i) { out.push({ label: g.label, reach: g.reach, mix: g.mix, cls: "fr-s" + (i + 1) }); });
    return out;
  }

  function lineKey(cls) {
    var k = svg("svg", { "class": "fit-range-key", viewBox: "0 0 16 4", "aria-hidden": "true" });
    k.appendChild(svg("line", { x1: 0, y1: 2, x2: 16, y2: 2, "class": cls }));
    return k;
  }

  // mixLine is a weapon group's damage by type, as the stats block's
  // fit-dmg-mix line draws it: glyph, share, DPS.
  function mixLine(mix) {
    var line = el("span", "fit-dmg-mix");
    line.appendChild(el("span", "visually-hidden", "Damage by type: "));
    mix.forEach(function (d, i) {
      if (i) {
        var sep = el("span", "fit-dmg-sep", "/");
        sep.setAttribute("aria-hidden", "true");
        line.appendChild(sep);
      }
      var part = el("span", "fit-dmg " + d["class"]);
      part.title = d.label;
      var g = svg("svg", { "class": "fit-g", viewBox: "0 0 16 16", "aria-hidden": "true" });
      g.appendChild(svg("use", { href: "#fg-" + d.kind }));
      part.appendChild(g);
      part.appendChild(el("span", "visually-hidden", d.label));
      part.appendChild(document.createTextNode(" "));
      part.appendChild(el("b", null, d.pct));
      part.appendChild(document.createTextNode(" "));
      part.appendChild(el("span", "fit-dmg-dps", "(" + d.dps + ")"));
      line.appendChild(part);
    });
    return line;
  }

  // legendRows: the total, then a tile per weapon group, each with a
  // switch that takes it out of the chart (one group has none: its
  // line is the total).
  function legendRows() {
    legend.textContent = "";
    var rows = series(), one = rows.length === 2;
    rows.forEach(function (s, i) {
      if (one && i === 0) return;
      var li = el("li", i === 0 ? "fit-range-total" : "fit-range-wpn");
      var head = el(i === 0 || one ? "span" : "label", "fit-range-wpn-head");
      if (i > 0 && !one) {
        var box = el("input");
        box.type = "checkbox";
        box.checked = !isOff(i);
        box.setAttribute("aria-label", "Count " + s.label + " in the chart");
        box.addEventListener("change", function () {
          off[ax().groups[i - 1].label] = !box.checked;
          li.classList.toggle("is-off", !box.checked);
          draw();
          tableRows();
        });
        head.appendChild(box);
        li.classList.toggle("is-off", isOff(i));
      }
      head.appendChild(lineKey(s.cls));
      head.appendChild(el("span", "fit-range-name", i === 0 && !one ? "Total of the weapons on" : s.label));
      li.appendChild(head);
      if (s.reach) li.appendChild(el("small", null, s.reach));
      if (s.mix && s.mix.length) li.appendChild(mixLine(s.mix));
      legend.appendChild(li);
    });
  }

  function tableRows() {
    table.textContent = "";
    var rows = series(), c = curves();
    var thead = el("thead"), tr = el("tr");
    tr.appendChild(el("th", null, "Distance"));
    rows.forEach(function (s, i) { if (!isOff(i)) tr.appendChild(el("th", null, s.label)); });
    thead.appendChild(tr);
    table.appendChild(thead);
    var tbody = el("tbody");
    var step = ax().end / 10;
    for (var t = 0; t <= 10; t++) {
      var i = nearest(t * step);
      var r = el("tr");
      r.appendChild(el("td", null, km(ax().km[i])));
      c.forEach(function (line, g) { if (!isOff(g)) r.appendChild(el("td", null, fmt(line[i]))); });
      tbody.appendChild(r);
    }
    table.appendChild(tbody);
  }

  function nearest(k) {
    var xs = ax().km, best = 0;
    for (var i = 1; i < xs.length; i++) {
      if (Math.abs(xs[i] - k) < Math.abs(xs[best] - k)) best = i;
    }
    return best;
  }

  // niceStep rounds a span's quarter up to 1, 2, 2.5 or 5 times a
  // power of ten, for gridlines.
  function niceStep(span) {
    var raw = span / 4, p = Math.pow(10, Math.floor(Math.log10(raw)));
    var ms = [1, 2, 2.5, 5, 10];
    for (var i = 0; i < ms.length; i++) if (raw <= ms[i] * p) return ms[i] * p;
    return 10 * p;
  }

  function draw() {
    plot.textContent = "";
    var W = Math.max(plot.clientWidth, 260), H = W < 520 ? 220 : 300;
    var L = 48, R = 14, T = 12, B = 30;
    var c = curves(), A = ax();
    // One scale for every target, so switching target shows what
    // the fit loses rather than rescaling it away.
    var peak = 0;
    data.curves.any[0].forEach(function (v) { peak = Math.max(peak, v); });
    var yStep = niceStep(peak || 1), yMax = Math.ceil((peak || 1) / yStep) * yStep;
    function X(k) { return L + (W - L - R) * k / A.end; }
    function Y(v) { return T + (H - T - B) * (1 - v / yMax); }
    var root = svg("svg", { viewBox: "0 0 " + W + " " + H, width: W, height: H, "class": "fit-range-svg", role: "img", tabindex: "0",
      "aria-label": "Damage per second by distance, 0 to " + km(A.end) + ". Arrow keys move the reading." });
    for (var v = 0; v <= yMax + 1e-9; v += yStep) {
      root.appendChild(svg("line", { x1: L, x2: W - R, y1: Y(v), y2: Y(v), "class": "fit-range-grid" }));
      var ty = svg("text", { x: L - 6, y: Y(v) + 4, "class": "fit-range-tick", "text-anchor": "end" });
      ty.textContent = fmt(v);
      root.appendChild(ty);
    }
    var xStep = niceStep(A.end);
    for (var k = 0; k <= A.end + 1e-9; k += xStep) {
      var tx = svg("text", { x: X(k), y: H - 10, "class": "fit-range-tick", "text-anchor": k === 0 ? "start" : "middle" });
      tx.textContent = (Math.round(k * 10) / 10) + (k === 0 ? " km" : "");
      root.appendChild(tx);
    }
    // Weapon lines first, the total on top.
    var rows = series();
    for (var s = c.length - 1; s >= 0; s--) {
      if (s > 0 && c.length === 2) continue; // one group: draw only the total
      if (isOff(s)) continue;
      var pts = A.km.map(function (km, i) { return X(km).toFixed(1) + "," + Y(c[s][i]).toFixed(1); }).join(" ");
      root.appendChild(svg("polyline", { points: pts, "class": "fit-range-line " + rows[s].cls }));
    }
    var cross = svg("line", { y1: T, y2: H - B, "class": "fit-range-cross" });
    root.appendChild(cross);
    var hit = svg("rect", { x: L, y: T, width: W - L - R, height: H - T - B, "class": "fit-range-hit" });
    root.appendChild(hit);
    function place(i) {
      at = i;
      var x = X(A.km[i]);
      cross.setAttribute("x1", x);
      cross.setAttribute("x2", x);
      // The custom form's distance follows the reading.
      if (target === "custom" && form.elements.dist !== document.activeElement) {
        custom.dist = A.km[i];
        form.elements.dist.value = Math.round(A.km[i] * 10) / 10;
      }
      reading();
    }
    hit.addEventListener("pointermove", function (ev) {
      var box = root.getBoundingClientRect();
      var k = (ev.clientX - box.left) / box.width * W;
      place(nearest((k - L) / (W - L - R) * A.end));
    });
    root.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowRight" || ev.key === "ArrowLeft") {
        ev.preventDefault();
        place(Math.max(0, Math.min(A.km.length - 1, at + (ev.key === "ArrowRight" ? 1 : -1))));
      }
    });
    plot.appendChild(root);
    place(at);
  }

  // The readout: every line's value at the crosshair, values first.
  function reading() {
    var c = curves(), rows = series();
    readout.textContent = "";
    readout.appendChild(el("span", "fit-range-at", "At " + km(ax().km[at])));
    rows.forEach(function (s, i) {
      if (i > 0 && c.length === 2) return;
      if (isOff(i)) return;
      var item = el("span", "fit-range-val");
      item.appendChild(lineKey(s.cls));
      item.appendChild(el("b", null, fmt(c[i][at])));
      item.appendChild(document.createTextNode(" " + s.label));
      readout.appendChild(item);
    });
  }

  document.addEventListener("click", function (ev) {
    if (!isOpen()) return;
    if (ev.target && ev.target.closest && ev.target.closest("[data-fit-range-open]")) return;
    // A tap outside only closes the window: it never also presses
    // what lies behind it (a missed close on a touch screen).
    if (outside(dlg, ev)) {
      hide(false);
      ev.preventDefault();
      ev.stopPropagation();
    }
  }, true);
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-fit-range-open]") : null;
    if (!t) return;
    ev.preventDefault();
    open(t);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && isOpen()) hide(true);
  });
  return { open: open, refresh: refresh, close: hide, source: function (fn) { source = fn; } };
})();
