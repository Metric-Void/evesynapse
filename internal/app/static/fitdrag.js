// fitdrag.js -- the ship workbench's pointer drag and drop, moved out
// of fit.js. It runs after fit.js and reads the editor's shared state
// and helpers through window.FitBench, which fit.js publishes only
// when the page has an editor.
(function () {
  var B = window.FitBench;
  if (!B) return;

  // --- pointer drag and drop --------------------------------------
  // In-game behavior, on mouse AND touch: a tap shows the tooltip or
  // adds the row; a drag moves things. Sources: ring slots, rack,
  // bay and cargo rows, Browse rows and module search rows. What a
  // drop does is dropAction's call; a drop that would replace or
  // remove a module it was not asked to is never one (my ruling,
  // 2026-11-10: on a filled slot, swap places if they can,
  // otherwise nothing happens).
  //
  // Pointer Events, not HTML5 drag-and-drop: mobile browsers never
  // fire dragstart/dragover/drop for touch. One controller serves
  // mouse and touch; on touch a long press starts a drag too.
  var DRAG_PX = 12;
  var LONG_PRESS_MS = 450;
  var eatNextClick = false; // the synthetic click after a drag-source pointerup
  var rackFams = { high: 1, medium: 1, low: 1, rig: 1, subsystem: 1 };
  var bayFams = { drone: 1, fighter: 1 };
  var famWords = { high: "high slots", medium: "mid slots", low: "low slots", rig: "rig slots", subsystem: "subsystem slots", drone: "the drone bay", fighter: "the fighter bay", cargo: "the cargo hold" };
  function dragSourceAt(ev) {
    var t = ev.target;
    if (!t || !t.closest) return null;
    // A row's name is its details link on a click, and still a
    // handle to drag the row by.
    var byName = t.closest(".fit-chip > .fit-chip-main > .fit-chip-name");
    if (!byName && t.closest("[data-fit-info], .fit-tip")) return null;
    var row = t.closest(".fit-vslot.filled, [data-fit-pick]");
    if (row) return row;
    // A rack, bay or cargo row drags from anywhere but its own
    // controls (steppers, count field).
    if (!byName && t.closest("button, input, select, textarea, a")) return null;
    return t.closest(".fit-group .fit-chip[data-fit-rowtype]");
  }
  // sourceOf describes what is being dragged: where it comes from
  // ("fit" on the hull or in a bay, "cargo" carried in the hold,
  // "new" from a list) and the family it belongs to.
  function sourceOf(el) {
    var id = parseInt(el.getAttribute("data-fit-vslot") || el.getAttribute("data-fit-pick") || el.getAttribute("data-fit-rowtype") || "0", 10) || 0;
    if (!id) return null;
    if (el.hasAttribute("data-fit-vslot")) {
      return { typeID: id, origin: "fit", family: el.getAttribute("data-v-family") || "", kind: "" };
    }
    if (el.hasAttribute("data-fit-pick")) {
      var kind = el.getAttribute("data-kind") || "cargo";
      return { typeID: id, origin: "new", family: kind === "charge" ? "" : kind, kind: kind };
    }
    if (el.hasAttribute("data-fit-cargo")) {
      return { typeID: id, origin: "cargo", family: el.getAttribute("data-fit-home") || "", kind: "" };
    }
    var g = el.closest(".fit-group");
    var fam = g ? g.getAttribute("data-fit-group") || "" : "";
    return { typeID: id, origin: fam === "cargo" ? "hold" : "fit", family: fam, kind: "" };
  }
  // targetAt reads what is under the pointer: a slot (ring circle,
  // rack row, empty-slot button) of a family, a group (rack, bay,
  // cargo hold), the ring's own face, or off the fit,
  // which is everywhere else, the Browse list and the rest of the
  // workbench included: like the game, a module dragged off the
  // fit comes off.
  function targetAt(x, y) {
    var el = document.elementFromPoint ? document.elementFromPoint(x, y) : null;
    if (!el || !el.closest) return { off: true };
    var wb = B.workbench();
    var slot = el.closest(".fit-vslot");
    if (slot) {
      var filled = slot.classList.contains("filled");
      return {
        el: slot, slot: true, family: slot.getAttribute("data-v-family") || "", filled: filled,
        typeID: filled ? parseInt(slot.getAttribute("data-fit-vslot") || "0", 10) || 0 : 0,
        index: parseInt(slot.getAttribute("data-v-index") || "-1", 10)
      };
    }
    var group = el.closest(".fit-group[data-fit-group]");
    if (group && wb && wb.contains(group)) {
      var fam = group.getAttribute("data-fit-group") || "";
      var chip = el.closest(".fit-chip[data-fit-rowtype]");
      if (rackFams[fam] && chip) {
        return { el: chip, slot: true, family: fam, filled: true, typeID: parseInt(chip.getAttribute("data-fit-rowtype"), 10) || 0, index: -1 };
      }
      var empty = el.closest(".fit-slot-empty");
      if (rackFams[fam] && empty) return { el: empty, slot: true, family: fam, filled: false, typeID: 0, index: -1 };
      return { el: group, group: true, family: fam };
    }
    // The ring's corner buttons: the cargo hold's takes what the
    // hold takes, closed or open; the others take nothing.
    var corner = wb && wb.contains(el) ? el.closest(".fit-vcorner") : null;
    if (corner) return cornerTarget(corner);
    // The ring's face, inside its circle: a new module lands in its
    // own rack there; a short drag of a fitted one that ends on it
    // changes nothing. The square around the circle takes nothing.
    var face = wb && wb.contains(el) ? el.closest(".fit-visual") : null;
    if (face) return inRing(face, x, y) ? { el: face, ring: true } : { el: face, none: true };
    return { off: true };
  }
  // The closed cargo and drone windows take drops on their corner
  // buttons; the drone one takes fighters too (one window holds both).
  function cornerTarget(corner) {
    var win = corner.getAttribute("popovertarget");
    if (win === "fit-win-cargo") return { el: corner, group: true, family: "cargo" };
    if (win === "fit-win-drone") return { el: corner, group: true, family: "drone", bays: true };
    return { el: corner, none: true };
  }
  function inRing(face, x, y) {
    var r = face.getBoundingClientRect();
    var rad = Math.min(r.width, r.height) / 2;
    var dx = x - (r.left + r.width / 2), dy = y - (r.top + r.height / 2);
    return dx * dx + dy * dy <= rad * rad;
  }
  // dropAction decides what a drop of d on t does: { act } to do
  // it, or { why } saying why not ("" when there is nothing to
  // say). copy is Ctrl held: a fitted module dropped on an empty
  // slot of its rack is copied there.
  var entryKinds = { ship: 1, fit: 1, public: 1, implant: 1 };
  function dropAction(d, t, copy) {
    var id = d.typeID;
    if (t.off) {
      if (d.origin === "fit" || d.origin === "hold") return { act: function () { B.decItem(id); }, why: "Release to remove" };
      if (d.origin === "cargo") return { act: function () { B.decItem(id, true); }, why: "Release to remove" };
      return { why: "" };
    }
    if (t.none) return { why: "" };
    // A hull, a fit or an implant from the explorer is not fitted to
    // a slot: dropped on the ring it does what a tap does.
    if (entryKinds[d.kind]) {
      if (!t.ring) return { why: "" };
      return { act: function () { B.pickRow(id, d.kind, "", d.el._fitRow); } };
    }
    if (t.ring) return ringDrop(d);
    if (d.kind === "charge") {
      if (t.slot && t.filled) return { act: function () { loadChargeOn(id, t); } };
      if (t.group && t.family === "cargo") return { act: function () { B.addItem(id, 1, "cargo", true); } };
      return { why: "Drop it on a module that loads it" };
    }
    var fam = t.bays && d.family === "fighter" ? "fighter" : t.family;
    if (t.group && fam === "cargo") {
      if (d.origin === "fit") return { act: function () { B.moveToCargo(id); } };
      if (d.origin === "new") return { act: function () { B.addItem(id, 1, "cargo", true); } };
      return { why: "" };
    }
    if (d.origin === "hold") return { why: "" };
    if (!d.family || d.family !== fam) {
      if (d.family && d.family !== "cargo") return { why: "Goes in " + famWords[d.family] };
      return { why: "Goes in the cargo hold" };
    }
    if (d.origin !== "fit" && B.restrictionFor(id)) return { why: "Only fits " + B.restrictionFor(id) };
    if (bayFams[fam]) {
      if (d.origin === "new") return { act: function () { B.addItem(id, 1, fam); } };
      if (d.origin === "cargo") return { act: function () { B.moveFromCargo(id, fam); } };
      return { why: "" };
    }
    // A rack: its slots and its group.
    if (d.origin === "new") {
      if (t.slot && t.filled) return { why: "Drop on an empty slot" };
      var full = B.roomIn(fam);
      if (full) return { why: full };
      return { act: function () { if (!B.checkRestricted(id, "", fam)) B.addItem(id, 1, fam); } };
    }
    if (d.origin === "cargo") {
      if (t.slot && t.filled) return { act: function () { B.swapWithCargo(id, t.typeID, fam); } };
      var room = B.roomIn(fam);
      if (room) return { why: room };
      return { act: function () { B.moveFromCargo(id, fam); } };
    }
    // d.origin === "fit": along its own rack.
    if (t.slot && t.filled) {
      if (t.typeID === id) return { why: "" };
      return { act: function () { B.swapFitted(id, t.typeID); } };
    }
    if (copy) {
      var none = B.roomIn(fam);
      if (none) return { why: none };
      return { act: function () { B.addItem(id, 1, fam); } };
    }
    if (t.index >= 0) return { act: function () { B.pendingFlash = { type: "slot", id: id }; moveItemTo(id, fam, t.index); } };
    return { why: "" };
  }
  // ringDrop is a drop on the ring's face: a module or drone from a
  // list, or one carried in the hold, goes to its own rack or bay
  // (the first free slot); a charge loads into every weapon that
  // takes it. Fitted modules stay where they are.
  function ringDrop(d) {
    var id = d.typeID;
    if (d.origin === "fit" || d.origin === "hold") return { why: "" };
    if (d.kind === "charge") {
      if (d.origin !== "new") return { why: "" };
      return { act: function () { B.pickCharge({ id: id }); } };
    }
    var fam = d.family;
    if (!rackFams[fam] && !bayFams[fam]) return { why: "Goes in the cargo hold" };
    if (d.origin !== "fit" && B.restrictionFor(id)) return { why: "Only fits " + B.restrictionFor(id) };
    if (rackFams[fam]) {
      var full = B.roomIn(fam);
      if (full) return { why: full };
    }
    if (d.origin === "cargo") return { act: function () { B.moveFromCargo(id, fam); } };
    return { act: function () { if (!B.checkRestricted(id, "", fam)) B.addItem(id, 1, fam); } };
  }
  // loadChargeOn checks the charge against the weapon under it (the
  // picker's charge list for that weapon) and loads it, or flashes
  // the slot when the weapon cannot take it.
  function loadChargeOn(chargeID, t) {
    var weaponID = t.typeID;
    if (!(weaponID > 0)) return;
    fetch("/fittings/picker.json?family=charge&weapon=" + weaponID, {
      headers: { "Accept": "application/json" }
    }).then(function (resp) {
      return resp.ok ? resp.json() : [];
    }).then(function (charges) {
      var ok = (charges || []).some(function (ch) { return ch.id === chargeID; });
      // Onto a ring slot of a type showing a row per module, the
      // charge loads that one module; otherwise every module.
      var ord = t.el && t.el.getAttribute ? parseInt(t.el.getAttribute("data-v-ordinal"), 10) : NaN;
      if (ok && ord >= 0 && B.splitShown(String(weaponID))) { B.setChargeAt(String(weaponID), ord, chargeID); return; }
      if (ok) { B.setCharge(String(weaponID), chargeID); return; }
      var el = B.editor.querySelector('.fit-vslot[data-fit-vslot="' + weaponID + '"]') || t.el;
      if (!el) return;
      el.classList.add("fit-invalid");
      setTimeout(function () { el.classList.remove("fit-invalid"); }, 1000);
    }).catch(function () {});
  }
  // The ghost carries the module's icon, name and fitting cost, and
  // says why the spot under it will not take it.
  function costOf(d) {
    var el = d.el;
    var cpu = el.getAttribute("data-tip-cpu") || el.getAttribute("data-cpu") || "";
    var pg = el.getAttribute("data-tip-pg") || el.getAttribute("data-pg") || "";
    if (!cpu && !pg) {
      var v = B.editor.querySelector('.fit-vslot[data-fit-vslot="' + d.typeID + '"]');
      if (v) { cpu = v.getAttribute("data-tip-cpu") || ""; pg = v.getAttribute("data-tip-pg") || ""; }
    }
    var parts = [];
    if (cpu && cpu !== "0") parts.push(cpu.replace(/\s*tf$/, "") + " tf");
    if (pg && pg !== "0") parts.push(pg.replace(/\s*MW$/, "") + " MW");
    return parts.join(" · ");
  }
  function dragGhost(d) {
    var g = document.createElement("div");
    g.className = "fit-drag-ghost";
    var img = d.el.querySelector("img");
    if (img) {
      var c = document.createElement("img");
      c.src = img.src;
      c.alt = "";
      c.draggable = false;
      g.appendChild(c);
    }
    var txt = document.createElement("span");
    txt.className = "fit-ghost-text";
    var nm = document.createElement("span");
    nm.className = "fit-ghost-name";
    nm.textContent = B.typeNameOf(d.typeID) !== "a module" ? B.typeNameOf(d.typeID)
      : (d.el._fitRow && d.el._fitRow.name) || d.el.getAttribute("data-tip-name") || "";
    txt.appendChild(nm);
    var cost = costOf(d);
    if (cost) {
      var cs = document.createElement("span");
      cs.className = "fit-ghost-cost";
      cs.textContent = cost;
      txt.appendChild(cs);
    }
    var why = document.createElement("span");
    why.className = "fit-ghost-why";
    why.hidden = true;
    txt.appendChild(why);
    g.appendChild(txt);
    // A manual popover, so it rides above the cargo and charge
    // windows (they are in the top layer too, opened before it).
    g.setAttribute("popover", "manual");
    document.body.appendChild(g);
    if (g.showPopover) { try { g.showPopover(); } catch (e) { /* drawn in place */ } }
    d.ghostWhy = why;
    return g;
  }
  function moveGhost(d, x, y) {
    if (!d.ghost) return;
    d.ghost.style.left = (x - 22) + "px";
    d.ghost.style.top = (y - 22) + "px";
  }
  var dropCandidates = ".fit-vslot, .fit-visual, .fit-vcorner, .fit-group[data-fit-group], .fit-slots .fit-chip[data-fit-rowtype], .fit-slot-empty";
  function clearDragMarks() {
    var marks = B.editor.querySelectorAll(".drop-ok, .drop-dim, .drop-over");
    for (var i = 0; i < marks.length; i++) {
      marks[i].classList.remove("drop-ok");
      marks[i].classList.remove("drop-dim");
      marks[i].classList.remove("drop-over");
    }
  }
  // Valid targets light, the rest dim; the target under the pointer
  // is marked on top.
  function highlightForDrag(d) {
    clearDragMarks();
    var wb = B.workbench();
    if (!wb) return;
    var els = wb.querySelectorAll(dropCandidates);
    for (var i = 0; i < els.length; i++) {
      var t = elementTarget(els[i]);
      var a = t ? dropAction(d, t, false) : { why: "" };
      // The ring's face holds the slots: it only ever lights up.
      if (t && t.ring && !a.act) continue;
      els[i].classList.add(a.act ? "drop-ok" : "drop-dim");
    }
  }
  // elementTarget is targetAt for one element.
  function elementTarget(el) {
    if (el.classList.contains("fit-visual")) return { el: el, ring: true };
    if (el.classList.contains("fit-vcorner")) {
      var ct = cornerTarget(el);
      return ct.none ? null : ct;
    }
    if (el.classList.contains("fit-vslot")) {
      var filled = el.classList.contains("filled");
      return { el: el, slot: true, family: el.getAttribute("data-v-family") || "", filled: filled,
        typeID: filled ? parseInt(el.getAttribute("data-fit-vslot") || "0", 10) || 0 : 0,
        index: parseInt(el.getAttribute("data-v-index") || "-1", 10) };
    }
    var g = el.closest(".fit-group[data-fit-group]");
    var fam = g ? g.getAttribute("data-fit-group") || "" : "";
    if (el.classList.contains("fit-chip") && rackFams[fam]) {
      return { el: el, slot: true, family: fam, filled: true, typeID: parseInt(el.getAttribute("data-fit-rowtype"), 10) || 0, index: -1 };
    }
    if (el.classList.contains("fit-slot-empty") && rackFams[fam]) {
      return { el: el, slot: true, family: fam, filled: false, typeID: 0, index: -1 };
    }
    if (el.classList.contains("fit-group")) return { el: el, group: true, family: fam };
    return null;
  }
  function dragClass(on) {
    var root = document.documentElement;
    if (root) root.classList.toggle("fit-dragging", on);
  }
  function startPointerDrag(ev, d) {
    if (d.lp) { clearTimeout(d.lp); d.lp = null; }
    var src = sourceOf(d.el);
    if (!src) { B.dragState = null; return; }
    for (var k in src) d[k] = src[k];
    d.active = true;
    B.closeTip();
    B.endPreview();
    // A mouse press that turned into a drag must not leave text
    // selected behind it.
    if (window.getSelection) { try { window.getSelection().removeAllRanges(); } catch (e) { /* not critical */ } }
    dragClass(true);
    try { d.el.setPointerCapture(ev.pointerId); } catch (e) { /* not critical */ }
    d.ghost = dragGhost(d);
    moveGhost(d, ev.clientX, ev.clientY);
    d.el.classList.add("drag-src");
    // A drag out of the module search: its list stops covering the
    // workbench (it stays in the page, it holds the pointer).
    d.list = d.el.closest(".suggest");
    if (d.list) d.list.classList.add("fit-list-dragging");
    highlightForDrag(d);
    movePointerDrag(ev, d);
  }
  function movePointerDrag(ev, d) {
    moveGhost(d, ev.clientX, ev.clientY);
    var t = targetAt(ev.clientX, ev.clientY);
    var a = dropAction(d, t, !!(ev.ctrlKey || ev.metaKey));
    if (d.overEl && d.overEl !== t.el) d.overEl.classList.remove("drop-over");
    d.overEl = t.el || null;
    if (d.overEl && a.act) d.overEl.classList.add("drop-over");
    if (d.ghostWhy) {
      d.ghostWhy.textContent = a.why || "";
      d.ghostWhy.hidden = !a.why;
    }
    if (d.ghost) d.ghost.classList.toggle("fit-ghost-off", !a.act);
  }
  function endPointerDrag(ev, d) {
    if (d.ghost && d.ghost.parentNode) d.ghost.parentNode.removeChild(d.ghost);
    d.el.classList.remove("drag-src");
    clearDragMarks();
    if (d.list) { d.list.classList.remove("fit-list-dragging"); B.modSearch.close(); }
    dragClass(false);
    eatNextClick = true;
    var t = targetAt(ev.clientX, ev.clientY);
    var a = dropAction(d, t, !!(ev.ctrlKey || ev.metaKey));
    if (a.act) {
      a.act();
      if (d.origin === "new" && B.phoneOn() && B.fitView === "browse") B.setFitView("racks");
    }
  }
  // A tap (press without a drag): a ring slot toggles its tooltip,
  // its ammo badge jumps to the charge picker, a Browse row adds
  // its item. Rack rows and search rows keep their own click.
  function tapDragSource(ev, d) {
    var ammo = ev.target && ev.target.closest ? ev.target.closest("[data-fit-ammo]") : null;
    if (ammo) { B.jumpToCharge(ammo.getAttribute("data-fit-ammo"), parseInt(ammo.getAttribute("data-fit-ammo-index"), 10)); return; }
    if (d.el.hasAttribute("data-fit-vslot")) {
      if (ev.pointerType !== "touch" && d.el.hasAttribute("data-tip-states")) {
        B.closeTip();
        B.queueStateClick(d.el, ev);
        return;
      }
      B.toggleTip(d.el);
      return;
    }
    var it = d.el._fitRow || {};
    B.pickRow(parseInt(d.el.getAttribute("data-fit-pick"), 10) || 0, d.el.getAttribute("data-kind") || "", it.name || "", it);
  }
  // Rack rows and module search rows answer taps with their own
  // click handlers; the controller only takes their drags.
  function ownsTap(el) {
    return !el.hasAttribute("data-fit-vslot") && !el.classList.contains("fbt-row");
  }
  B.editor.addEventListener("pointerdown", function (ev) {
    if (ev.button !== undefined && ev.button > 0) return;
    if (B.dragState) return;
    var t = dragSourceAt(ev);
    if (!t) return;
    var d = {
      el: t, typeID: 0, x0: ev.clientX, y0: ev.clientY, pid: ev.pointerId,
      active: false, ghost: null, lp: null,
      // Rows live in scrolling lists (and the page): a mostly
      // vertical swipe on one is a scroll, not a drag.
      mayScroll: !t.hasAttribute("data-fit-vslot")
    };
    if (ev.pointerType === "touch") {
      d.lp = setTimeout(function () {
        d.lp = null;
        if (B.dragState === d && !d.active) {
          d.mayScroll = false;
          startPointerDrag({ pointerId: d.pid, clientX: d.x0, clientY: d.y0 }, d);
        }
      }, LONG_PRESS_MS);
    }
    B.dragState = d;
  });
  B.editor.addEventListener("pointermove", function (ev) {
    var d = B.dragState;
    if (!d || ev.pointerId !== d.pid) return;
    var dx = ev.clientX - d.x0, dy = ev.clientY - d.y0;
    if (!d.active) {
      if (Math.sqrt(dx * dx + dy * dy) < DRAG_PX) return;
      if (d.mayScroll && Math.abs(dy) > Math.abs(dx) * 1.4) {
        if (d.lp) clearTimeout(d.lp);
        B.dragState = null;
        return;
      }
      startPointerDrag(ev, d);
      return;
    }
    movePointerDrag(ev, d);
  });
  // Once a touch drag runs, the page must not scroll under it.
  B.editor.addEventListener("touchmove", function (ev) {
    if (B.dragState && B.dragState.active) ev.preventDefault();
  }, { passive: false });
  function releasePointerDrag(ev) {
    var d = B.dragState;
    if (!d || ev.pointerId !== d.pid) return;
    B.dragState = null;
    if (d.lp) clearTimeout(d.lp);
    if (d.active) { endPointerDrag(ev, d); return; }
    if (ownsTap(d.el)) return;
    // Eat the synthetic click after pointerup so a tap never
    // double-fires (show-then-dismiss). A fresh press clears it,
    // so a cancelled click can't eat a later real one.
    eatNextClick = true;
    tapDragSource(ev, d);
  }
  B.editor.addEventListener("pointerup", releasePointerDrag);
  B.editor.addEventListener("pointercancel", function (ev) {
    var d = B.dragState;
    if (!d || ev.pointerId !== d.pid) return;
    B.dragState = null;
    if (d.lp) clearTimeout(d.lp);
    if (d.active) {
      if (d.ghost && d.ghost.parentNode) d.ghost.parentNode.removeChild(d.ghost);
      d.el.classList.remove("drag-src");
      if (d.list) d.list.classList.remove("fit-list-dragging");
      dragClass(false);
      clearDragMarks();
    }
  });
  // A real drag ends in a click; eat exactly that one so taps and
  // drags never double-fire. Clicks inside the tooltip itself
  // (its close button) always pass through. Any fresh press
  // clears the flag first.
  B.editor.addEventListener("pointerdown", function () { eatNextClick = false; }, true);
  B.editor.addEventListener("click", function (ev) {
    if (eatNextClick) {
      eatNextClick = false;
      if (ev.target && ev.target.closest && ev.target.closest(".fit-tip")) return;
      ev.stopPropagation();
      ev.preventDefault();
    }
  }, true);
  // A long press must never pop the context menu mid-drag. A
  // right-click on a fitted module opens its tooltip instead, with
  // the state buttons, the way the in-game module menu does.
  B.editor.addEventListener("contextmenu", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest(".fit-vslot, [data-fit-pick], .fit-chip[data-fit-rowtype]") : null;
    if (!t) return;
    ev.preventDefault();
    if (ev.target.closest("input, select, textarea")) return;
    var mod = t.closest(".fit-vslot.filled, .fit-chip[data-tip-name]");
    if (mod && !B.phoneOn()) { B.cancelStateClick(); B.showTip(mod, { x: ev.clientX, y: ev.clientY }); }
  });
  // A double-click on a fitted module opens its details, like Show
  // Info in game; the single click it starts with is held back
  // (queueStateClick) so it never also switches the module.
  B.editor.addEventListener("dblclick", function (ev) {
    var t = ev.target;
    if (!t || !t.closest) return;
    if (t.closest(".fit-tip, button:not(.fit-vslot), input, select, textarea, a, [data-fit-info]")) return;
    var mod = t.closest(".fit-vslot.filled, .fit-chip[data-fit-rowtype]");
    if (!mod || B.phoneOn()) return;
    B.cancelStateClick();
    B.closeTip();
    var id = mod.getAttribute("data-fit-vslot") || mod.getAttribute("data-fit-rowtype");
    if (id && window.FitSheet) window.FitSheet.open(id, mod);
  });
  // Delete or Backspace on a focused fitted slot or rack row
  // removes one, like its minus button.
  B.editor.addEventListener("keydown", function (ev) {
    if (ev.key !== "Delete" && ev.key !== "Backspace") return;
    var t = ev.target;
    if (!t || !t.closest || t.closest("input, select, textarea")) return;
    var el = t.closest(".fit-vslot.filled, .fit-chip[data-fit-rowtype]");
    if (!el) return;
    ev.preventDefault();
    var id = parseInt(el.getAttribute("data-fit-vslot") || el.getAttribute("data-fit-rowtype") || "0", 10) || 0;
    if (id) B.decItem(id, B.inCargo(el));
  });

  // moveItemTo relocates one instance of typeID within its slot
  // family to doc-order position idx (counting only that
  // family's items). Dropping on an occupied slot swaps the two
  // modules; on an empty slot it moves there (or to the end of
  // the family when the slot is beyond the last item).
  function moveItemTo(typeID, fam, idx) {
    var famIdx = [];
    for (var i = 0; i < B.state.items.length; i++) {
      if (B.state.items[i].cargo) continue;
      if ((B.familyOfType(B.state.items[i].typeId) || "") === fam) famIdx.push(i);
    }
    var fromPos = -1;
    for (var p = 0; p < famIdx.length; p++) {
      if (B.state.items[famIdx[p]].typeId === typeID) { fromPos = p; break; }
    }
    if (fromPos < 0) return;
    // Clamp the target into the family's item range; an empty
    // slot beyond the last item means "end of family".
    if (idx > famIdx.length) idx = famIdx.length;
    if (idx === fromPos || (idx === famIdx.length && fromPos === famIdx.length - 1)) return;
    var items = B.state.items.slice();
    var moving = items.splice(famIdx[fromPos], 1)[0];
    // Recompute family positions after removal, then insert at
    // the target position (which may now be the end).
    var after = [];
    for (var j = 0; j < items.length; j++) {
      if (items[j].cargo) continue;
      if ((B.familyOfType(items[j].typeId) || "") === fam) after.push(j);
    }
    var at = idx < after.length ? after[idx] : items.length;
    items.splice(at, 0, moving);
    B.setItems(items);
  }
})();
