// Tests for the My Structures facility dialog in ../static/structure_rigs.js:
// the dialog close controls and the Add New / Edit links that have to bring
// it back, the exact rig slot selector (None, a draft that is never a
// selection, the exact-fit box that follows the slots) and the industry
// service choices that are refreshed for the hull and system.
//
// The shipped script runs against a small DOM stub, the pattern the other
// suites here use; the fixture mirrors the markup
// templates/industry_structures.html renders. Assertions are on what the
// reader sees and on what the form would post, never on the script's text.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");

function hasClass(el, cls) {
  return String(el.className || "").split(/\s+/).indexOf(cls) >= 0;
}

function camel(name) {
  return name.replace(/-([a-z])/g, function (_m, c) { return c.toUpperCase(); });
}

class TextNode {
  constructor(text) {
    this.tagName = "#TEXT";
    this._text = String(text);
    this.parentNode = null;
    this.children = [];
  }
  get textContent() { return this._text; }
  set textContent(v) { this._text = String(v); }
  matches() { return false; }
  closest() { return null; }
}

class Fragment {
  constructor() {
    this.children = [];
    this.parentNode = null;
    this.isFragment = true;
  }
  get childNodes() { return this.children; }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  removeChild(child) {
    const at = this.children.indexOf(child);
    if (at >= 0) this.children.splice(at, 1);
    child.parentNode = null;
    return child;
  }
}

class El {
  constructor(tag, attrs) {
    this.tagName = String(tag || "div").toUpperCase();
    this.className = "";
    this.id = "";
    this.children = [];
    this.parentNode = null;
    this.attrs = {};
    this.dataset = {};
    this._text = "";
    this.hidden = false;
    this.value = "";
    this.checked = false;
    this.disabled = false;
    this.type = "";
    this.target = "";
    this.isConnected = true;
    this.selectedAll = 0;
    this._listeners = {};
    const self = this;
    this.classList = {
      add(k) { if (!hasClass(self, k)) self.className = (self.className + " " + k).trim(); },
      remove(k) { self.className = self.className.split(/\s+/).filter(function (x) { return x && x !== k; }).join(" "); },
      contains(k) { return hasClass(self, k); },
      toggle(k, force) {
        const want = force === undefined ? !hasClass(self, k) : !!force;
        if (want) this.add(k); else this.remove(k);
        return want;
      },
    };
    if (attrs) {
      Object.keys(attrs).forEach(function (k) { self.setAttribute(k, attrs[k]); });
    }
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === "class") this.className = String(v);
    if (k === "id") this.id = String(v);
    if (k === "value") this.value = String(v);
    if (k === "type") this.type = String(v);
    if (k === "target") this.target = String(v);
    if (k === "hidden") this.hidden = true;
    if (k === "checked") this.checked = true;
    if (k === "disabled") this.disabled = true;
    if (k.indexOf("data-") === 0) this.dataset[camel(k.slice(5))] = String(v);
  }
  getAttribute(k) {
    if (k === "class") return this.className;
    if (k === "id") return this.id;
    return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null;
  }
  hasAttribute(k) {
    if (k === "class") return this.className !== "";
    if (k === "id") return this.id !== "";
    return Object.prototype.hasOwnProperty.call(this.attrs, k);
  }
  removeAttribute(k) {
    delete this.attrs[k];
    if (k === "class") this.className = "";
    if (k === "id") this.id = "";
    if (k === "hidden") this.hidden = false;
  }
  get href() { return this.attrs.href || ""; }
  // A real DOM reflects these properties onto attributes, and the script
  // builds its rows by assigning them.
  get name() { return this.attrs.name || ""; }
  set name(v) { this.attrs.name = String(v); }
  get textContent() {
    let out = this._text;
    for (const child of this.children) out += child.textContent;
    return out;
  }
  set textContent(v) {
    for (const child of this.children) child.parentNode = null;
    this.children = [];
    this._text = String(v === null || v === undefined ? "" : v);
  }
  getBoundingClientRect() { return { left: 0, top: 0, right: 800, bottom: 600 }; }
  select() { this.selectedAll++; }
  focus() { this.focused = true; }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  removeChild(child) {
    const at = this.children.indexOf(child);
    if (at >= 0) this.children.splice(at, 1);
    child.parentNode = null;
    return child;
  }
  replaceChildren(...nodes) {
    for (const child of this.children) child.parentNode = null;
    this.children = [];
    for (const node of nodes) {
      if (!node) continue;
      if (node.isFragment) {
        for (const child of node.children.slice()) this.appendChild(child);
        node.children = [];
      } else {
        this.appendChild(node);
      }
    }
  }
  addEventListener(type, fn, capture) {
    (this._listeners[type] = this._listeners[type] || []).push({ fn: fn, capture: !!capture });
  }
  matches(sel) {
    return String(sel).split(",").some((part) => this._matchOne(part.trim()));
  }
  _matchOne(part) {
    const tag = part.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tag && this.tagName !== tag[1].toUpperCase()) return false;
    for (const cls of part.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
      if (!hasClass(this, cls[1])) return false;
    }
    for (const attr of part.matchAll(/\[([^\]=]+)(?:="([^"]*)")?\]/g)) {
      if (!this.hasAttribute(attr[1])) return false;
      if (attr[2] !== undefined && this.getAttribute(attr[1]) !== attr[2]) return false;
    }
    return true;
  }
  closest(sel) {
    for (let cur = this; cur; cur = cur.parentNode) {
      if (cur.matches && cur.matches(sel)) return cur;
    }
    return null;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  querySelectorAll(sel) {
    const out = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (child.matches && child.matches(sel)) out.push(child);
        walk(child);
      }
    };
    walk(this);
    return out;
  }
}

class DialogEl extends El {
  constructor(attrs) {
    super("dialog", attrs);
    this.open = false;
  }
  showModal() {
    this.open = true;
    this.setAttribute("open", "");
  }
  close() {
    this.open = false;
    this.removeAttribute("open");
  }
}

class Doc extends El {
  constructor() {
    super("document");
    this.createElement = function (tag) { return new El(tag); };
    this.createTextNode = function (text) { return new TextNode(text); };
    this.createDocumentFragment = function () { return new Fragment(); };
  }
}

// Capture first on the ancestors, then the target, then bubble: the
// reopen links are handled in capture, before anything else sees the click.
function dispatch(target, type, init) {
  const event = {
    type: type,
    target: target,
    button: 0,
    metaKey: false,
    ctrlKey: false,
    shiftKey: false,
    altKey: false,
    clientX: 0,
    clientY: 0,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
  };
  Object.assign(event, init || {});
  const path = [];
  for (let cur = target; cur; cur = cur.parentNode) path.push(cur);
  const fire = (node, capture) => {
    const listeners = (node._listeners && node._listeners[type]) || [];
    for (const entry of listeners) {
      if (entry.capture === capture) entry.fn(event);
    }
  };
  for (const node of path.slice(1).reverse()) fire(node, true);
  fire(target, true);
  fire(target, false);
  for (const node of path.slice(1)) fire(node, false);
  return event;
}

function makeSlot(index, slot) {
  slot = slot || {};
  const group = new El("div", { class: "st-rig-row st-f-wide", "data-rig-slot": "" });
  const search = new El("div", { class: "st-rig", "data-rig-search": "" });
  search.hidden = true; // the server hides it; the script is the enhancement
  const combo = new El("div", { class: "st-rig-combo" });
  const box = new El("input", {
    id: "st-rig-q-" + index,
    class: "st-rig-query",
    type: "text",
    "data-rig-query": "",
    role: "combobox",
    "aria-expanded": "false",
    "aria-controls": "st-rig-list-" + index,
  });
  box.value = slot.name || "";
  const list = new El("ul", {
    id: "st-rig-list-" + index,
    class: "suggest st-rig-list",
    role: "listbox",
    "data-rig-results": "",
  });
  list.hidden = true;
  const fam = new El("small", { class: "st-rig-fam", "data-rig-families": "" });
  fam.textContent = slot.families || "";
  fam.hidden = !slot.families;
  combo.appendChild(box);
  combo.appendChild(list);
  search.appendChild(combo);
  search.appendChild(fam);
  const idLabel = new El("label", { class: "st-rig-id", "data-rig-id-control": "" });
  const idInput = new El("input", { type: "number", name: "rig_slot" });
  idInput.value = slot.id ? String(slot.id) : "";
  idLabel.appendChild(idInput);
  const current = new El("span", { "data-rig-current": "" });
  current.textContent = slot.name || "None";
  group.appendChild(search);
  group.appendChild(idLabel);
  group.appendChild(current);
  return { group: group, search: search, box: box, list: list, fam: fam, idLabel: idLabel, idInput: idInput, current: current };
}

function makeServiceRow(option) {
  const row = new El("div", { class: "st-service" });
  const label = new El("label", { class: "st-check" });
  const input = new El("input", { type: "checkbox", name: "service", value: String(option.id) });
  input.checked = !!option.checked;
  input.disabled = !!option.disabled;
  label.appendChild(input);
  label.appendChild(new TextNode(" " + option.name));
  row.appendChild(label);
  if (option.warning) {
    const warning = new El("small", { class: "field-hint st-sub" });
    warning.textContent = option.warning;
    row.appendChild(warning);
  }
  return row;
}

const DEFAULT_SERVICES = [
  { id: "1", name: "Manufacturing", checked: true },
  { id: "2", name: "Research", checked: true },
];

// The page as templates/industry_structures.html renders it: the Add New
// and Edit links, and one server-rendered open dialog with the facility
// form inside.
function buildPage(doc, opts) {
  const page = new El("div", { class: "l-page st" });
  doc.appendChild(page);

  const addLink = new El("a", {
    class: "btn st-add",
    href: "/industry/structures/?new=1#st-form",
    "data-no-swap": "",
    "data-st-reopen": "",
  });
  addLink.textContent = "Add New";
  const editLink = new El("a", {
    class: "btn btn-quiet small",
    href: "/industry/structures/?edit=42#st-form",
    "data-no-swap": "",
    "data-st-reopen": "",
  });
  editLink.textContent = "Edit";
  const plainLink = new El("a", { href: "/industry/structures/?new=1#st-form" });
  plainLink.textContent = "Plain";
  const otherQueryLink = new El("a", {
    href: "/industry/structures/?new=2#st-form",
    "data-no-swap": "",
    "data-st-reopen": "",
  });
  otherQueryLink.textContent = "Another facility";
  const otherPageLink = new El("a", {
    href: "/industry/structures/archived#st-form",
    "data-no-swap": "",
    "data-st-reopen": "",
  });
  otherPageLink.textContent = "Another page";
  const downloadLink = new El("a", {
    href: "/industry/structures/?new=1#st-form",
    "data-st-reopen": "",
    download: "",
  });
  const blankLink = new El("a", {
    href: "/industry/structures/?new=1#st-form",
    "data-st-reopen": "",
    target: "_blank",
  });
  [addLink, editLink, plainLink, otherQueryLink, otherPageLink, downloadLink, blankLink]
    .forEach(function (link) { page.appendChild(link); });

  const dialog = new DialogEl({ id: "st-form", class: "st-dialog", "data-st-dialog": "", open: "" });
  dialog.open = true;
  page.appendChild(dialog);
  const closeButton = new El("button", { type: "button", class: "modal-close", "data-st-close": "" });
  closeButton.textContent = "×";
  dialog.appendChild(closeButton);

  const form = new El("form", {
    method: "post",
    action: "/industry/structures/",
    class: "st-form",
    "data-structure-rigs": "",
    "data-hull": "35825",
  });
  dialog.appendChild(form);

  const system = new El("input", { id: "st-system", type: "text", name: "system" });
  system.value = opts.system || "Jita";
  const hull = new El("select", { id: "st-hull", name: "hull" });
  hull.value = opts.hull || "35825";
  form.appendChild(system);
  form.appendChild(hull);

  const exact = new El("input", { type: "checkbox", name: "exact_fit", value: "1", "data-exact-fit": "" });
  exact.checked = !!opts.exact;
  const note = new El("p", { class: "st-note st-f-wide", "data-exact-note": "" });
  note.hidden = true;
  form.appendChild(exact);
  form.appendChild(note);

  const slots = (opts.slots || [{ id: 0, name: "", families: "" }]).map(function (slot, index) {
    const built = makeSlot(index, slot);
    form.appendChild(built.group);
    return built;
  });

  const list = new El("div", { class: "st-service-list st-f-wide", "data-service-list": "" });
  (opts.services || DEFAULT_SERVICES).forEach(function (option) {
    list.appendChild(makeServiceRow(option));
  });
  const status = new El("p", { class: "st-note st-f-wide", role: "status", "data-service-status": "" });
  status.hidden = true;
  const error = new El("p", { class: "st-note neg st-f-wide", role: "alert", "data-service-error": "" });
  error.hidden = true;
  form.appendChild(list);
  form.appendChild(status);
  form.appendChild(error);

  const cancelLink = new El("a", { class: "btn btn-quiet", href: "/industry/structures/", "data-st-close": "" });
  cancelLink.textContent = "Cancel";
  form.appendChild(cancelLink);

  return {
    page: page,
    dialog: dialog,
    closeButton: closeButton,
    cancelLink: cancelLink,
    form: form,
    system: system,
    hull: hull,
    exact: exact,
    note: note,
    slots: slots,
    list: list,
    status: status,
    error: error,
    addLink: addLink,
    editLink: editLink,
    plainLink: plainLink,
    otherQueryLink: otherQueryLink,
    otherPageLink: otherPageLink,
    downloadLink: downloadLink,
    blankLink: blankLink,
  };
}

// Each install is a fresh document and window, so the script's own
// once-per-document guards start clean.
function install(opts) {
  opts = opts || {};
  const doc = new Doc();
  const built = buildPage(doc, opts);

  const timers = { seq: 1, pending: new Map() };
  const net = { requests: [] };
  const search = opts.search === undefined ? "?new=1" : opts.search;
  const location = {
    pathname: "/industry/structures/",
    search: search,
    href: "https://eve.test/industry/structures/" + search,
    reloads: 0,
    reload() { this.reloads++; },
  };

  global.document = doc;
  global.window = {
    location: location,
    setTimeout(fn, ms) {
      const id = timers.seq++;
      timers.pending.set(id, { fn: fn, ms: ms });
      return id;
    },
    clearTimeout(id) { timers.pending.delete(id); },
  };
  global.fetch = function (url, init) {
    const request = { url: url, init: init, resolve: null, reject: null };
    request.promise = new Promise(function (resolve, reject) {
      request.resolve = resolve;
      request.reject = reject;
    });
    net.requests.push(request);
    return request.promise;
  };

  const path = require.resolve("../static/structure_rigs.js");
  delete require.cache[path];
  require(path);

  return Object.assign(built, {
    doc: doc,
    net: net,
    location: location,
    // The script debounces with window.setTimeout; run what is queued.
    runTimers() {
      const queued = Array.from(timers.pending.entries())
        .sort(function (a, b) { return a[1].ms - b[1].ms || a[0] - b[0]; });
      timers.pending.clear();
      for (const entry of queued) entry[1].fn();
    },
  });
}

function flush() {
  return new Promise(function (resolve) { setImmediate(function () { setImmediate(resolve); }); });
}

function answer(request, payload) {
  request.resolve({ ok: true, json() { return Promise.resolve(payload); } });
}

function failRequest(request) {
  request.resolve({ ok: false, status: 500, json() { return Promise.resolve(null); } });
}

function optionNames(list) {
  return list.children.map(function (row) {
    return row.children[0] ? row.children[0].textContent : row.textContent;
  });
}

function serviceState(list) {
  return list.querySelectorAll('input[name="service"]').map(function (input) {
    return { value: input.value, checked: input.checked, disabled: input.disabled };
  });
}

test("closing the dialog and clicking the same Add New link brings it back", function () {
  const env = install({ search: "?new=1" });
  assert.equal(env.dialog.open, true, "the server-rendered dialog is open");
  dispatch(env.closeButton, "click");
  assert.equal(env.dialog.open, false, "the close control closes it");

  const event = dispatch(env.addLink, "click");
  assert.equal(event.defaultPrevented, true, "the same-document link is handled here");
  assert.equal(env.location.reloads, 1, "the page reloads so the dialog is rendered open again");
});

test("Cancel closes the dialog without navigating, and the same Edit link reopens it", function () {
  const env = install({ search: "?edit=42" });
  const cancelled = dispatch(env.cancelLink, "click");
  assert.equal(cancelled.defaultPrevented, true, "Cancel is a link, but it closes in place");
  assert.equal(env.dialog.open, false, "the dialog is closed");
  assert.equal(env.location.reloads, 0, "Cancel does not reload or navigate");

  const reopened = dispatch(env.editLink, "click");
  assert.equal(reopened.defaultPrevented, true);
  assert.equal(env.location.reloads, 1, "the Edit link for this facility reloads the page");
});

test("unrelated and modified clicks are left to the browser", function () {
  const env = install({ search: "?new=1" });
  const cases = [
    ["a link without the reopen hook", env.plainLink, {}],
    ["a reopen link for another query", env.otherQueryLink, {}],
    ["a reopen link for another page", env.otherPageLink, {}],
    ["a download link", env.downloadLink, {}],
    ["a link opening a new tab", env.blankLink, {}],
    ["a meta click", env.addLink, { metaKey: true }],
    ["a ctrl click", env.addLink, { ctrlKey: true }],
    ["a shift click", env.addLink, { shiftKey: true }],
    ["an alt click", env.addLink, { altKey: true }],
    ["a middle-button click", env.addLink, { button: 1 }],
  ];
  for (const entry of cases) {
    const event = dispatch(entry[1], "click", entry[2]);
    assert.equal(event.defaultPrevented, false, entry[0] + " navigates normally");
  }

  // A click something else already handled is not touched again.
  dispatch(env.addLink, "click", { defaultPrevented: true });
  assert.equal(env.location.reloads, 0, "an already handled click does not reload");
});

test("a pick sets the slot, and a click on the already focused selector reopens None", async function () {
  const env = install({ slots: [{ id: 0, name: "", families: "" }], exact: false });
  const slot = env.slots[0];
  assert.equal(slot.search.hidden, false, "the searchable selector is shown");
  assert.equal(slot.idLabel.hidden, true, "the type ID fallback is hidden once the selector is live");

  dispatch(slot.box, "focus");
  assert.equal(slot.list.hidden, false, "focusing opens the list");
  assert.deepEqual(optionNames(slot.list), ["None"], "None is there without typing");

  slot.box.value = "Tatara";
  dispatch(slot.box, "input");
  env.runTimers();
  assert.equal(env.net.requests.length, 1, "typing searches");
  const url = new URL(env.net.requests[0].url, "https://eve.test");
  assert.equal(url.pathname, "/industry/structures/rigs/search");
  assert.equal(url.searchParams.get("hull"), "35825", "the search is for the selected hull");
  assert.equal(url.searchParams.get("q"), "Tatara");

  answer(env.net.requests[0], [
    { TypeID: 35825, Name: "Tatara Rig", Families: "Manufacturing, Research" },
  ]);
  await flush();
  assert.deepEqual(optionNames(slot.list), ["None", "Tatara Rig"], "None stays first");
  assert.equal(slot.list.children[1].children[1].textContent, "Manufacturing, Research",
    "the option carries the families it applies to");

  dispatch(slot.list.children[1], "mousedown");
  assert.equal(slot.idInput.value, "35825", "the pick is what the form would post");
  assert.equal(slot.box.value, "Tatara Rig", "the box shows the rig");
  assert.equal(slot.current.textContent, "Tatara Rig");
  assert.equal(slot.fam.hidden, false);
  assert.equal(slot.fam.textContent, "Manufacturing, Research");
  assert.equal(slot.list.hidden, true, "the list closes on a pick");

  // The box kept focus, so no focus event comes with this click.
  dispatch(slot.box, "click");
  assert.equal(slot.list.hidden, false, "the click reopens the list");
  assert.deepEqual(optionNames(slot.list), ["None"], "with None, so the slot can be emptied");
  assert.equal(slot.box.getAttribute("aria-expanded"), "true");
  assert.equal(slot.idInput.value, "35825", "reopening does not touch the saved slot");

  // An open list is never dismissed by a click, and a draft is left alone.
  dispatch(slot.box, "click");
  assert.equal(slot.list.hidden, false, "a click on an open list leaves it open");
  slot.box.value = "draft";
  dispatch(slot.box, "input");
  dispatch(slot.box, "click");
  assert.equal(slot.list.hidden, false, "a draft does not close the open list");
  assert.equal(slot.idInput.value, "35825");
});

test("None clears the slot but leaves the exact fit as it was", function () {
  const env = install({
    slots: [{ id: 35825, name: "Tatara Rig", families: "Manufacturing" }],
    exact: true,
  });
  const slot = env.slots[0];
  dispatch(slot.box, "focus");
  assert.deepEqual(optionNames(slot.list), ["None"]);

  dispatch(slot.list.children[0], "mousedown");
  assert.equal(slot.idInput.value, "", "the slot posts as empty");
  assert.equal(slot.box.value, "", "the box falls back to the None placeholder");
  assert.equal(slot.current.textContent, "None");
  assert.equal(hasClass(slot.current, "st-rig-set"), false);
  assert.equal(slot.fam.hidden, true, "no families for an empty slot");
  assert.equal(env.exact.checked, true, "emptying a slot leaves the box as it was");
  assert.equal(env.note.hidden, true, "and says nothing about a refusal");
  assert.equal(slot.list.hidden, true);
});

test("a filled slot forces the exact fit, and unticking it is refused", async function () {
  const env = install({ slots: [{ id: 0, name: "", families: "" }], exact: false });
  const slot = env.slots[0];
  dispatch(slot.box, "focus");
  slot.box.value = "Tatara";
  dispatch(slot.box, "input");
  env.runTimers();
  answer(env.net.requests[0], [{ TypeID: 35825, Name: "Tatara Rig", Families: "Manufacturing" }]);
  await flush();
  dispatch(slot.list.children[1], "mousedown");

  assert.equal(slot.idInput.value, "35825");
  assert.equal(env.exact.checked, true, "a filled slot always saves as an exact fit");
  assert.equal(env.note.hidden, false, "the reader is told why the box came back");
  assert.equal(env.exact.disabled, false, "the field stays enabled, so the form posts what is on screen");

  env.exact.checked = false;
  dispatch(env.exact, "change");
  assert.equal(env.exact.checked, true, "unticking with a slot filled is refused");
  assert.equal(env.note.hidden, false);
});

test("a draft is never a selection: blur and Escape put the saved rig back", async function () {
  const env = install({
    slots: [{ id: 35825, name: "Tatara Rig", families: "Manufacturing" }],
    exact: true,
  });
  const slot = env.slots[0];

  dispatch(slot.box, "focus");
  slot.box.value = "zzz draft";
  dispatch(slot.box, "input");
  env.runTimers();
  answer(env.net.requests[0], []);
  await flush();
  assert.equal(slot.idInput.value, "35825", "an unconfirmed search never changes the saved slot");
  assert.match(slot.list.textContent, /No matching rigs/, "the empty answer is reported");

  dispatch(slot.box, "blur");
  assert.equal(slot.box.value, "Tatara Rig", "blurring restores the selection");
  assert.equal(slot.list.hidden, true);
  assert.equal(slot.idInput.value, "35825");
  assert.equal(slot.current.textContent, "Tatara Rig");

  dispatch(slot.box, "focus");
  slot.box.value = "another draft";
  dispatch(slot.box, "input");
  const escape = dispatch(slot.box, "keydown", { key: "Escape" });
  assert.equal(escape.defaultPrevented, true);
  assert.equal(slot.box.value, "Tatara Rig", "Escape restores the selection");
  assert.equal(slot.list.hidden, true);
  assert.equal(slot.idInput.value, "35825");

  // A search still in flight when the box is left cannot reopen the list.
  slot.box.value = "late draft";
  dispatch(slot.box, "input");
  env.runTimers();
  dispatch(slot.box, "blur");
  answer(env.net.requests[env.net.requests.length - 1], [{ TypeID: 999, Name: "Late Rig", Families: "" }]);
  await flush();
  assert.equal(slot.list.hidden, true, "the stale answer is dropped");
  assert.equal(slot.idInput.value, "35825");
  assert.equal(slot.box.value, "Tatara Rig");
});

test("a stale service answer does not replace the choices for a newer hull and system", async function () {
  const env = install();
  env.hull.value = "35826";
  dispatch(env.hull, "change");
  assert.equal(env.net.requests.length, 1, "the hull change asks for new choices");

  env.system.value = "  Amarr  ";
  dispatch(env.system, "input");
  env.runTimers();
  assert.equal(env.net.requests.length, 2, "the system change asks again");
  const newest = new URL(env.net.requests[1].url, "https://eve.test");
  assert.equal(newest.pathname, "/industry/structures/services/options");
  assert.equal(newest.searchParams.get("hull"), "35826");
  assert.equal(newest.searchParams.get("system"), "Amarr");

  answer(env.net.requests[1], [
    { ID: "1", Name: "Manufacturing" },
    { ID: "3", Name: "Reactions", Selected: true },
  ]);
  await flush();
  const current = serviceState(env.list);
  assert.deepEqual(current, [
    { value: "1", checked: true, disabled: false },
    { value: "3", checked: true, disabled: false },
  ], "a choice that is still valid is kept, and the server's own selection is applied");
  assert.match(env.status.textContent, /Research/, "the choice that is gone is named");
  assert.match(env.status.textContent, /not saved/);
  assert.equal(env.status.hidden, false);
  assert.equal(env.error.hidden, true);

  answer(env.net.requests[0], [{ ID: "9", Name: "Stale Service", Selected: true }]);
  await flush();
  assert.deepEqual(serviceState(env.list), current, "the stale answer changes nothing");
  assert.equal(env.status.textContent.indexOf("Research") >= 0, true);
  assert.equal(env.error.hidden, true);
});

test("a failed service refresh leaves the choices exactly as they were", async function () {
  const env = install();
  const rows = env.list.children.slice();
  // The reader unticks Research before changing the hull.
  env.list.querySelectorAll('input[name="service"]')[1].checked = false;
  const ticked = serviceState(env.list);
  assert.deepEqual(ticked, [
    { value: "1", checked: true, disabled: false },
    { value: "2", checked: false, disabled: false },
  ]);

  env.hull.value = "35826";
  dispatch(env.hull, "change");
  assert.equal(env.list.getAttribute("aria-busy"), "true");
  failRequest(env.net.requests[0]);
  await flush();

  assert.deepEqual(serviceState(env.list), ticked, "every choice, ticked or not, survives");
  assert.deepEqual(env.list.children, rows, "the rendered rows are the same ones");
  assert.equal(env.list.hasAttribute("aria-busy"), false);
  assert.equal(env.status.hidden, true);
  assert.equal(env.error.hidden, false);
  assert.match(env.error.textContent, /could not be refreshed/);
  assert.match(env.error.textContent, /current choices are unchanged/);
});
