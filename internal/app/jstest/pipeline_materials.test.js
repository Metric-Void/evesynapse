// Tests for the Materials pricing editor in ../static/pipeline_materials.js:
// staged inline edits, source switching, multiple autocomplete additions,
// staged removals and undo, the single Save all batch post, validation and
// stale-error draft preservation, keyboard controls, the unsaved warning and
// its navigation guard.
"use strict";
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const assert = require("node:assert/strict");

function hasClass(el, cls) {
  return String(el.className || "").split(/\s+/).indexOf(cls) >= 0;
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

class El {
  constructor(tag, attrs) {
    this.tagName = String(tag || "div").toUpperCase();
    this.className = "";
    this.id = "";
    this.children = [];
    this.parentNode = null;
    this.attrs = {};
    this._text = "";
    this.hidden = false;
    this.value = "";
    this.checked = false;
    this.disabled = false;
    this.required = false;
    this.focused = false;
    this.type = "";
    this._listeners = {};
    const self = this;
    this.classList = {
      add(k) { if (!hasClass(self, k)) self.className = (self.className + " " + k).trim(); },
      remove(k) { self.className = self.className.split(/\s+/).filter(function (x) { return x && x !== k; }).join(" "); },
      contains(k) { return hasClass(self, k); },
    };
    if (attrs) {
      Object.keys(attrs).forEach(function (k) { self.setAttribute(k, attrs[k]); });
    }
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === "class") this.className = String(v);
    if (k === "id") this.id = String(v);
    if (k === "value") { this.value = String(v); this.attrs[k] = String(v); }
    if (k === "type") this.type = String(v);
    if (k === "hidden") this.hidden = true;
    if (k === "checked") this.checked = true;
    if (k === "disabled") this.disabled = true;
    if (k === "required") this.required = true;
  }
  getAttribute(k) {
    if (k === "class") return this.className;
    if (k === "id") return this.id;
    return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null;
  }
  hasAttribute(k) {
    if (k === "class") return this.className !== "";
    return Object.prototype.hasOwnProperty.call(this.attrs, k);
  }
  removeAttribute(k) {
    delete this.attrs[k];
    if (k === "class") this.className = "";
    if (k === "hidden") this.hidden = false;
    if (k === "disabled") this.disabled = false;
  }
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
  get firstChild() { return this.children[0] || null; }
  focus() { this.focused = true; }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  append(...nodes) { for (const node of nodes) this.appendChild(node); }
  insertBefore(node, ref) {
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    const at = ref ? this.children.indexOf(ref) : -1;
    if (at < 0) this.children.push(node);
    else this.children.splice(at, 0, node);
    return node;
  }
  removeChild(child) {
    const at = this.children.indexOf(child);
    if (at >= 0) this.children.splice(at, 1);
    child.parentNode = null;
    return child;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  replaceChild(fresh, old) {
    const at = this.children.indexOf(old);
    if (at < 0) return old;
    if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
    fresh.parentNode = this;
    old.parentNode = null;
    this.children.splice(at, 1, fresh);
    return old;
  }
  replaceWith(node) {
    if (this.parentNode) this.parentNode.replaceChild(node, this);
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

class CustomEventStub {
  constructor(type, init) {
    this.type = type;
    this.detail = init && init.detail;
    this.defaultPrevented = false;
  }
  preventDefault() { this.defaultPrevented = true; }
}

class Doc extends El {
  constructor() {
    super("document");
    this.readyState = "complete";
    this.body = new El("body");
    this.body.parentNode = this;
    this.children.push(this.body);
    this.documentElement = this.body;
    this.createElement = function (tag) { return new El(tag); };
    this.createTextNode = function (text) { return new TextNode(text); };
  }
  dispatchEvent(event) {
    event.target = this;
    for (const entry of (this._listeners && this._listeners[event.type]) || []) entry.fn(event);
    return !event.defaultPrevented;
  }
}

function dispatch(target, type, init) {
  const event = {
    type: type,
    target: target,
    button: 0,
    defaultPrevented: false,
    propagationStopped: false,
    preventDefault() { this.defaultPrevented = true; },
    stopImmediatePropagation() { this.propagationStopped = true; },
  };
  Object.assign(event, init || {});
  const path = [];
  for (let cur = target; cur; cur = cur.parentNode) path.push(cur);
  for (const node of path.slice(1).reverse()) {
    for (const entry of (node._listeners && node._listeners[type]) || []) {
      if (entry.capture) entry.fn(event);
      if (event.propagationStopped) return event;
    }
  }
  for (const entry of (target._listeners && target._listeners[type]) || []) {
    if (entry.capture) entry.fn(event);
    if (event.propagationStopped) return event;
  }
  for (const entry of (target._listeners && target._listeners[type]) || []) {
    if (!entry.capture) entry.fn(event);
    if (event.propagationStopped) return event;
  }
  for (const node of path.slice(1)) {
    for (const entry of (node._listeners && node._listeners[type]) || []) {
      if (!entry.capture) entry.fn(event);
      if (event.propagationStopped) return event;
    }
  }
  return event;
}

function change(el, value, type) {
  if (value !== undefined) el.value = String(value);
  dispatch(el, type || "change");
}

function click(el, init) {
  return dispatch(el, "click", Object.assign({ button: 0 }, init || {}));
}

async function settle() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
  await new Promise((resolve) => setTimeout(resolve, 0));
}

// --- fixtures -------------------------------------------------

function makeSelect(attrs, options, value) {
  const box = new El("select", attrs);
  (options || []).forEach((entry) => {
    const option = new El("option", { value: String(entry[0]) });
    option.textContent = entry[1];
    box.appendChild(option);
  });
  box.value = value === undefined ? "" : String(value);
  return box;
}

function materialRowFixture(opts) {
  opts = opts || {};
  const index = opts.index === undefined ? 0 : opts.index;
  const typeId = opts.typeId === undefined ? (opts.default ? 0 : 34) : opts.typeId;
  const name = opts.default ? "Default" : (opts.name || "Tritanium");
  const saved = opts.saved === undefined ? true : !!opts.saved;
  const source = opts.source || "sell";
  const prefix = "row." + index + ".";
  const row = new El("tr", {
    class: "mat-row" + (opts.default ? " mat-default" : "") + (saved ? "" : " mat-new"),
    "data-mat-row": "",
    "data-mat-index": String(index),
    "data-mat-prefix": prefix,
    "data-mat-type-id": String(typeId),
    "data-mat-name": name,
    "data-mat-saved": saved ? "1" : "0",
    "data-mat-default": opts.default ? "1" : "0",
  });
  if (opts.removed) row.setAttribute("data-mat-removed", "1");
  const nameCell = new El("th", { scope: "row", class: "mat-name-cell" });
  nameCell.appendChild(new El("input", {
    type: "hidden", name: prefix + "type_id", value: String(typeId), "data-mat-field": "type_id",
  }));
  const nameSpan = new El("span", { class: "mat-name" });
  nameSpan.textContent = name;
  nameCell.appendChild(nameSpan);
  row.appendChild(nameCell);

  const sourceCell = new El("td", { class: "mat-source-cell" });
  sourceCell.appendChild(makeSelect({ name: prefix + "source", "data-mat-field": "source" }, [
    ["sell", "Jita Sell"], ["buy", "Jita Buy"], ["estimated", "Estimated Price"], ["fixed", "Fixed Price"],
  ], source));
  row.appendChild(sourceCell);

  const fixedCell = new El("td", { class: "mat-fixed-cell" });
  fixedCell.appendChild(new El("input", {
    type: "number", name: prefix + "fixed", "data-mat-field": "fixed",
    value: opts.fixed === undefined ? "" : String(opts.fixed),
  }));
  row.appendChild(fixedCell);

  const percentCell = new El("td", { class: "mat-percent-cell" });
  percentCell.appendChild(new El("input", {
    type: "number", name: prefix + "percentage", "data-mat-field": "percentage",
    value: opts.percentage === undefined ? "100" : String(opts.percentage),
  }));
  row.appendChild(percentCell);

  const courierCell = new El("td", { class: "mat-courier" });
  const label = new El("label");
  const courier = new El("input", {
    type: "checkbox", name: prefix + "courier", value: "1",
    "data-mat-field": "courier", "aria-label": "Courier fee for " + name,
  });
  courier.checked = !!opts.courier;
  if (opts.courier) courier.setAttribute("checked", "");
  label.appendChild(courier);
  label.appendChild(new TextNode(" Courier"));
  courierCell.appendChild(label);
  row.appendChild(courierCell);

  const actions = new El("td", { class: "mat-actions" });
  if (!opts.default) {
    const remove = new El("button", {
      type: "button", class: "mat-remove", "data-mat-remove": "",
      title: opts.removed ? "Undo removal of " + name : "Remove " + name + " override",
      "aria-label": opts.removed ? "Undo removal of " + name : "Remove " + name + " override",
    });
    remove.textContent = opts.removed ? "Undo" : "×";
    actions.appendChild(remove);
  }
  row.appendChild(actions);
  return row;
}

function pageFixture(opts) {
  opts = opts || {};
  const root = new El("div", { class: "l-page mat-page", "data-mat-root": "" });
  const panel = new El("section", { class: "l-panel" });
  let notice = null;
  if (opts.notice) {
    notice = new El("p", { role: "alert", class: "err", "data-mat-notice": "" });
    notice.textContent = opts.notice;
    panel.appendChild(notice);
  }
  const addForm = new El("form", {
    method: "post", action: "/industry/pipelines/materials/", class: "mat-add", "data-mat-add": "",
  });
  addForm.appendChild(new El("input", { type: "hidden", name: "action", value: "add" }));
  const searchInput = new El("input", {
    type: "search", name: "material", id: "mat-search", "data-mat-search": "",
    "data-suggest": "/market/suggest", "data-suggest-target": "mat-type-id",
  });
  const typeInput = new El("input", { type: "hidden", name: "type_id", id: "mat-type-id", "data-mat-type-input": "" });
  const searchError = new El("p", { class: "err mat-search-error", "data-mat-search-error": "", role: "alert", hidden: "" });
  addForm.appendChild(searchInput);
  addForm.appendChild(typeInput);
  addForm.appendChild(new El("button", { type: "submit", class: "btn btn-quiet" }));
  addForm.appendChild(searchError);
  panel.appendChild(addForm);

  const form = new El("form", {
    method: "post", action: "/industry/pipelines/materials/", class: "mat-form", "data-mat-form": "",
  });
  form.appendChild(new El("input", { type: "hidden", name: "action", value: "batch" }));
  form.appendChild(new El("input", { type: "hidden", name: "revision", value: String(opts.revision === undefined ? 1 : opts.revision) }));
  const tbody = new El("tbody", { "data-mat-rows": "" });
  (opts.rows || []).forEach((row) => tbody.appendChild(row));
  form.appendChild(tbody);
  panel.appendChild(form);
  const live = new El("span", { class: "visually-hidden", role: "status", "data-mat-live": "" });
  panel.appendChild(live);
  root.appendChild(panel);

  return {
    root: root, panel: panel, addForm: addForm, searchInput: searchInput, typeInput: typeInput,
    searchError: searchError, form: form, tbody: tbody, live: live, notice: notice,
  };
}

function install(opts) {
  opts = opts || {};
  const doc = new Doc();
  const fixture = pageFixture(opts);
  doc.body.appendChild(fixture.root);
  const windowListeners = {};
  const confirms = [];
  const replaced = [];
  const location = {
    href: opts.href || "https://example.test/industry/pipelines/materials/",
    pathname: "/industry/pipelines/materials/",
  };
  const history = {
    replaceState(state, title, url) { replaced.push({ state: state, title: title, url: url }); },
  };
  const window = {
    addEventListener(type, fn, capture) {
      (windowListeners[type] = windowListeners[type] || []).push({ fn: fn, capture: !!capture });
    },
    confirm(message) { confirms.push(message); return opts.confirm === undefined ? true : !!opts.confirm; },
    scrollY: 12,
    location: location,
    history: history,
  };
  const calls = [];
  const fetchStub = opts.fetch || function () { throw new Error("unexpected fetch"); };
  global.window = window;
  global.location = location;
  global.document = doc;
  global.CustomEvent = CustomEventStub;
  global.URL = URL;
  global.URLSearchParams = URLSearchParams;
  global.DOMParser = class {
    constructor() {
      this.parseFromString = function (html) {
        return {
          querySelector: function (sel) {
            if (opts.parse) return opts.parse(html, sel);
            if (sel === "[data-mat-root]" && opts.fresh) return opts.fresh.root;
            return null;
          },
        };
      };
    }
  };
  global.fetch = function (url, init) {
    calls.push({ url: String(url), init: init || {} });
    return Promise.resolve(fetchStub(url, init));
  };
  const script = require.resolve("../static/pipeline_materials.js");
  delete require.cache[script];
  require(script);

  return {
    doc: doc, window: window, location: location, history: history, windowListeners: windowListeners,
    fixture: fixture, root: fixture.root, calls: calls, confirms: confirms, replaced: replaced,
    fireWindow(type, event) {
      for (const entry of windowListeners[type] || []) entry.fn(event);
    },
  };
}

function response(body, opts) {
  opts = opts || {};
  return {
    ok: opts.ok === undefined ? true : !!opts.ok,
    status: opts.status === undefined ? 200 : opts.status,
    text() { return Promise.resolve(typeof body === "string" ? body : JSON.stringify(body)); },
  };
}

function stripe(doc) { return doc.querySelector("[data-pipeline-unsaved]"); }
function stripeButton(doc) { return doc.querySelector("[data-pipeline-unsaved-save]"); }
function warningVisible(doc) { const el = stripe(doc); return !!el && !el.hidden; }
function rows(root) { return root.querySelectorAll("[data-mat-row]"); }
function removeButton(row) { return row.querySelector("[data-mat-remove]"); }
function addFromSearch(env, typeId, name) {
  env.fixture.searchInput.value = name;
  env.fixture.typeInput.value = String(typeId);
  return dispatch(env.fixture.addForm, "submit");
}
function serialized(init) {
  const out = {};
  if (!init.body) return out;
  for (const [key, value] of init.body.entries()) out[key] = value;
  return out;
}

// --- tests ----------------------------------------------------

test("init captures baselines, syncs fixed-price controls, and hides the warning", function () {
  const dflt = materialRowFixture({ index: 0, default: true, source: "sell" });
  const sellRow = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", source: "sell" });
  const fixedRow = materialRowFixture({ index: 2, typeId: 35, name: "Pyerite", source: "fixed", fixed: 7.5, percentage: 105 });
  const env = install({ rows: [dflt, sellRow, fixedRow], revision: 3 });
  const f = env.fixture;
  assert.equal(warningVisible(env.doc), false);
  assert.equal(stripe(env.doc), null, "no stripe exists until something is dirty");
  assert.equal(dflt.querySelector('[data-mat-field="fixed"]').disabled, true);
  assert.equal(dflt.querySelector('[data-mat-field="fixed"]').required, false);
  assert.equal(fixedRow.querySelector('[data-mat-field="fixed"]').disabled, false);
  assert.equal(fixedRow.querySelector('[data-mat-field="fixed"]').required, true);
  assert.equal(sellRow.getAttribute("data-mat-dirty"), "0");
  assert.equal(fixedRow.getAttribute("data-mat-dirty"), "0");
  assert.equal(f.searchError.hidden, true);
});

test("rows sort by ascending numeric type ID with Default first, and staged additions insert in order without showing IDs", function () {
  const dflt = materialRowFixture({ index: 3, default: true, source: "sell" });
  const big = materialRowFixture({ index: 2, typeId: "9007199254740993", name: "Huge B" });
  const trit = materialRowFixture({ index: 0, typeId: 34, name: "Tritanium" });
  const pyerite = materialRowFixture({ index: 1, typeId: 35, name: "Pyerite" });
  const gas = materialRowFixture({ index: 4, typeId: 30377, name: "Fullerite-C320" });
  const env = install({ rows: [big, pyerite, trit, dflt, gas] });
  const f = env.fixture;
  const ids = () => rows(f.root).map((row) => row.getAttribute("data-mat-type-id"));
  assert.deepEqual(ids(), ["0", "34", "35", "30377", "9007199254740993"],
    "server-rendered rows (including error drafts) are default first, then numeric type ID");
  assert.equal(f.tbody.children[0], dflt, "Default stays pinned at the top of the ledger");
  assert.equal(trit.querySelector(".mat-name").textContent, "Tritanium");
  assert.equal(/[0-9]/.test(trit.querySelector(".mat-name").textContent), false, "the type ID is not shown");
  assert.equal(rows(f.root)[4].getAttribute("data-mat-prefix"), "row.2.", "sorting preserves the posted row prefix");

  // A staged addition between existing overrides lands at its numeric slot.
  addFromSearch(env, "100", "Staged Middle");
  assert.deepEqual(ids(), ["0", "34", "35", "100", "30377", "9007199254740993"]);
  addFromSearch(env, "9", "Staged Low");
  assert.deepEqual(ids(), ["0", "9", "34", "35", "100", "30377", "9007199254740993"]);
  addFromSearch(env, "9007199254740992", "Huge A");
  assert.deepEqual(ids(), ["0", "9", "34", "35", "100", "30377", "9007199254740992", "9007199254740993"],
    "large opaque IDs compare numerically without losing precision");
  const staged = rows(f.root).find((row) => row.getAttribute("data-mat-type-id") === "100");
  assert.equal(staged.getAttribute("data-mat-type-id"), "100");
  assert.equal(staged.querySelector(".itm-name").textContent, "Staged Middle");
  assert.equal(staged.getAttribute("data-mat-prefix"), "row.5.");
});

test("inline edits mark rows dirty, switching sources toggles fixed price, reverting clears the warning", function () {
  const row = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", source: "sell", percentage: 100 });
  const env = install({ rows: [materialRowFixture({ index: 0, default: true }), row] });
  const source = row.querySelector('[data-mat-field="source"]');
  const fixed = row.querySelector('[data-mat-field="fixed"]');
  const percent = row.querySelector('[data-mat-field="percentage"]');
  const courier = row.querySelector('[data-mat-field="courier"]');

  change(source, "fixed");
  assert.equal(row.getAttribute("data-mat-dirty"), "1");
  assert.equal(fixed.disabled, false);
  assert.equal(fixed.required, true);
  assert.equal(warningVisible(env.doc), true);
  assert.equal(stripe(env.doc).classList.contains("is-visible"), true);
  assert.equal(stripeButton(env.doc).textContent, "Save all");

  change(fixed, "12.5", "input");
  assert.equal(row.getAttribute("data-mat-dirty"), "1");
  change(source, "estimated");
  assert.equal(fixed.disabled, true);
  assert.equal(fixed.required, false);
  assert.equal(row.getAttribute("data-mat-dirty"), "1", "source still differs from baseline");
  change(source, "sell");
  assert.equal(row.getAttribute("data-mat-dirty"), "0");
  assert.equal(fixed.disabled, true);
  assert.equal(warningVisible(env.doc), false, "reverted source is clean even with a retained hidden fixed value");

  change(percent, "105", "input");
  assert.equal(row.getAttribute("data-mat-dirty"), "1");
  change(percent, "100", "input");
  assert.equal(row.getAttribute("data-mat-dirty"), "0");
  courier.checked = true;
  dispatch(courier, "change");
  assert.equal(row.getAttribute("data-mat-dirty"), "1");
  courier.checked = false;
  dispatch(courier, "change");
  assert.equal(row.getAttribute("data-mat-dirty"), "0");
  assert.equal(warningVisible(env.doc), false);
});

test("staged edits and source switches survive adding multiple autocomplete overrides, removing and undo", function () {
  const dflt = materialRowFixture({ index: 0, default: true, source: "sell", percentage: 100 });
  const trit = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", source: "sell", percentage: 100 });
  const env = install({ rows: [dflt, trit] });
  const f = env.fixture;

  // Switch the default source and edit it before adding overrides.
  const defaultSource = dflt.querySelector('[data-mat-field="source"]');
  change(defaultSource, "fixed");
  change(dflt.querySelector('[data-mat-field="fixed"]'), "5", "input");
  change(dflt.querySelector('[data-mat-field="percentage"]'), "105", "input");
  const defaultCourier = dflt.querySelector('[data-mat-field="courier"]');
  defaultCourier.checked = true;
  dispatch(defaultCourier, "change");

  // Edit an existing override too.
  change(trit.querySelector('[data-mat-field="source"]'), "estimated");
  change(trit.querySelector('[data-mat-field="percentage"]'), "90", "input");

  // Add two overrides through the search box without leaving the page.
  assert.equal(addFromSearch(env, "35", "Pyerite").defaultPrevented, true);
  assert.equal(addFromSearch(env, "36", "Mexallon").defaultPrevented, true);
  assert.equal(env.calls.length, 0, "autocomplete additions do not post or reload");
  assert.equal(rows(f.root).length, 4);
  const pyerite = rows(f.root)[2];
  const mexallon = rows(f.root)[3];
  assert.equal(pyerite.getAttribute("data-mat-saved"), "0");
  assert.equal(pyerite.getAttribute("data-mat-type-id"), "35");
  assert.equal(pyerite.getAttribute("data-mat-prefix"), "row.2.");
  assert.equal(pyerite.querySelector('[data-mat-field="source"]').value, "fixed", "new override copies the pending default source");
  assert.equal(pyerite.querySelector('[data-mat-field="fixed"]').value, "5");
  assert.equal(pyerite.querySelector('[data-mat-field="fixed"]').disabled, false);
  assert.equal(pyerite.querySelector('[data-mat-field="percentage"]').value, "105");
  assert.equal(pyerite.querySelector('[data-mat-field="courier"]').checked, true);
  assert.equal(pyerite.querySelector(".itm-icon").getAttribute("src"), "https://images.evetech.net/types/35/icon?size=32");
  assert.equal(pyerite.querySelector('[data-mat-field="source"]').focused, true, "focus moves to the new row");
  assert.equal(mexallon.getAttribute("data-mat-prefix"), "row.3.");
  assert.equal(f.searchInput.value, "");
  assert.equal(f.typeInput.value, "");
  assert.equal(dflt.querySelector('[data-mat-field="percentage"]').value, "105", "pending default edit preserved");
  assert.equal(trit.querySelector('[data-mat-field="percentage"]').value, "90", "pending override edit preserved");
  assert.equal(warningVisible(env.doc), true);

  // Adding an existing type does not duplicate it.
  addFromSearch(env, "35", "Pyerite");
  assert.equal(rows(f.root).length, 4);

  // Staged removal of a saved override can be undone.
  const tritRemove = removeButton(trit);
  click(tritRemove);
  assert.equal(trit.getAttribute("data-mat-removed"), "1");
  assert.equal(tritRemove.textContent, "Undo");
  assert.equal(trit.querySelector('[data-mat-field="percentage"]').disabled, true);
  assert.ok(trit.querySelector("[data-mat-remove-field]"));
  assert.equal(trit.querySelector('[data-mat-field="type_id"]').disabled, false);
  click(tritRemove);
  assert.equal(trit.hasAttribute("data-mat-removed"), false);
  assert.equal(tritRemove.textContent, "×");
  assert.equal(trit.querySelector('[data-mat-field="percentage"]').disabled, false);
  assert.equal(trit.querySelector("[data-mat-remove-field]"), null);
  assert.equal(trit.querySelector('[data-mat-field="percentage"]').value, "90");

  // Removing a just-added row drops it, keeping other drafts.
  click(removeButton(pyerite));
  assert.equal(rows(f.root).length, 3);
  assert.equal(dflt.querySelector('[data-mat-field="percentage"]').value, "105");
  assert.equal(mexallon.getAttribute("data-mat-type-id"), "36");

  // Clicking outside the table or clearing the search keeps every draft.
  click(env.doc.body);
  assert.equal(rows(f.root).length, 3);
  assert.equal(dflt.querySelector('[data-mat-field="percentage"]').value, "105");
  assert.equal(warningVisible(env.doc), true);

  // A search submit without a picked suggestion shows an inline error and
  // leaves the staged table alone; Escape clears the error.
  f.searchInput.value = "Not Picked";
  f.typeInput.value = "";
  dispatch(f.addForm, "submit");
  assert.equal(rows(f.root).length, 3);
  assert.equal(f.searchError.hidden, false);
  assert.match(f.searchError.textContent, /Choose a material/);
  dispatch(f.searchInput, "keydown", { key: "Escape" });
  assert.equal(f.searchError.hidden, true);
  assert.equal(dflt.querySelector('[data-mat-field="percentage"]').value, "105");

  // Keyboard Enter on a remove button stages removal.
  dispatch(removeButton(trit), "keydown", { key: "Enter" });
  assert.equal(trit.getAttribute("data-mat-removed"), "1");
  dispatch(removeButton(trit), "keydown", { key: " " });
  assert.equal(trit.hasAttribute("data-mat-removed"), false);
});

test("Save all posts only changed rows as one batch and swaps in the fresh table", async function () {
  const row0 = materialRowFixture({ index: 0, default: true, source: "sell", percentage: 100 });
  const row1 = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", source: "sell", percentage: 100 });
  const row2 = materialRowFixture({ index: 2, typeId: 35, name: "Pyerite", source: "buy", percentage: 95 });
  const row3 = materialRowFixture({ index: 3, typeId: 36, name: "Mexallon", source: "estimated", percentage: 88 });
  const fresh = pageFixture({ rows: [materialRowFixture({ index: 0, default: true })], revision: 5 });
  const env = install({
    rows: [row0, row1, row2, row3],
    revision: 4,
    fresh: fresh,
    fetch: function () { return response("<html>fresh</html>"); },
  });
  const f = env.fixture;

  change(row1.querySelector('[data-mat-field="source"]'), "fixed");
  change(row1.querySelector('[data-mat-field="fixed"]'), "0", "input");
  change(row1.querySelector('[data-mat-field="percentage"]'), "105", "input");
  click(removeButton(row2));
  addFromSearch(env, "30377", "Fullerite-C320");
  // row0 and row3 are unchanged and must be omitted.

  click(stripeButton(env.doc));
  assert.equal(env.root.inert, true, "pending save blocks the table");
  assert.equal(env.root.hasAttribute("inert"), true);
  await settle();
  assert.equal(env.calls.length, 1);
  assert.equal(fresh.root.hasAttribute("inert"), false, "fresh table is interactive");
  const call = env.calls[0];
  assert.equal(call.url, "/industry/pipelines/materials/");
  assert.equal(call.init.method, "POST");
  const body = serialized(call.init);
  assert.equal(body.action, "batch");
  assert.equal(body.revision, "4");
  assert.equal(body["row.0.type_id"], undefined, "unchanged default is omitted");
  assert.equal(body["row.3.type_id"], undefined, "unchanged override is omitted");
  assert.equal(body["row.1.type_id"], "34");
  assert.equal(body["row.1.source"], "fixed");
  assert.equal(body["row.1.fixed"], "0");
  assert.equal(body["row.1.percentage"], "105");
  assert.equal(body["row.1.courier"], undefined);
  assert.equal(body["row.2.type_id"], "35");
  assert.equal(body["row.2.remove"], "1");
  assert.equal(body["row.2.source"], undefined);
  assert.equal(body["row.2.percentage"], undefined);
  assert.equal(body["row.4.type_id"], "30377");
  assert.equal(body["row.4.source"], "sell");
  assert.equal(body["row.4.percentage"], "100");
  assert.equal(body["row.4.remove"], undefined);
  assert.equal(body["row.4.fixed"], undefined, "non-fixed disabled fixed field is not posted");

  assert.equal(env.root.parentNode, null, "old root was replaced");
  assert.equal(env.doc.body.children.includes(fresh.root), true);
  assert.equal(warningVisible(env.doc), false, "fresh table starts clean");
  assert.equal(rows(fresh.root)[0].getAttribute("data-mat-dirty"), "0");
});

test("a refused or stale batch preserves staged drafts and shows the server notice", async function () {
  const row = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", source: "sell", percentage: 100 });
  const fresh = pageFixture({ rows: [materialRowFixture({ index: 0, default: true })], revision: 9 });
  let noticeText = "Material settings changed. Review them and try again.";
  const env = install({
    rows: [materialRowFixture({ index: 0, default: true }), row],
    notice: "Previous notice",
    parse: function (html, sel) {
      if (sel === "[data-mat-notice]") {
        const notice = new El("p", { class: "err" });
        notice.textContent = noticeText;
        return notice;
      }
      if (sel === "[data-mat-root]") return fresh.root;
      return null;
    },
    fetch: function () { return response("<html>error</html>", { ok: false, status: 409 }); },
  });
  const f = env.fixture;
  change(row.querySelector('[data-mat-field="percentage"]'), "90", "input");
  const originalWarning = f.panel.querySelector("[data-mat-notice]");
  click(stripeButton(env.doc));
  await settle();
  assert.equal(env.calls.length, 1);
  assert.equal(rows(f.root)[1], row, "same table and row stay mounted");
  assert.equal(row.querySelector('[data-mat-field="percentage"]').value, "90", "draft edit preserved");
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(stripeButton(env.doc).disabled, false);
  assert.equal(f.panel.querySelector("[data-mat-notice]"), originalWarning, "existing notice is reused");
  assert.match(originalWarning.textContent, /changed/);
  assert.equal(f.root.querySelector("[data-mat-error]"), null);
  assert.equal(fresh.root.parentNode, null, "error response table is not swapped in");

  noticeText = "Check the material types, price sources, fixed prices and percentages.";
  env.calls.length = 0;
  click(stripeButton(env.doc));
  await settle();
  assert.match(originalWarning.textContent, /Check the material types/);
  assert.equal(row.querySelector('[data-mat-field="percentage"]').value, "90");
});

test("a network failure keeps drafts dirty and shows an alert", async function () {
  const row = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", percentage: 100 });
  const env = install({
    rows: [materialRowFixture({ index: 0, default: true }), row],
    fetch: function () { return Promise.reject(new Error("offline")); },
  });
  const f = env.fixture;
  change(row.querySelector('[data-mat-field="percentage"]'), "91", "input");
  click(stripeButton(env.doc));
  await settle();
  assert.equal(f.root.querySelector(".err").textContent, "offline");
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(row.getAttribute("data-mat-dirty"), "1");
  assert.equal(row.querySelector('[data-mat-field="percentage"]').value, "91");
});

test("the navigation guard asks before leaving dirty drafts, can be cancelled, and ignores modified clicks", function () {
  const row = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium" });
  const env = install({ rows: [materialRowFixture({ index: 0, default: true }), row], confirm: false });
  const f = env.fixture;
  const link = new El("a", { href: "/industry/pipelines/" });
  f.panel.appendChild(link);
  let clicks = 0;
  link.click = function () { clicks++; };

  assert.equal(click(link).defaultPrevented, false, "clean page leaves links alone");
  change(row.querySelector('[data-mat-field="percentage"]'), "3", "input");
  let event = click(link);
  assert.equal(event.defaultPrevented, true);
  assert.equal(clicks, 0);
  assert.equal(env.confirms.length, 1);
  assert.match(env.confirms[0], /unsaved changes/i);

  const other = new El("a", { href: "/market/" });
  f.panel.appendChild(other);
  assert.equal(click(other, { metaKey: true }).defaultPrevented, false);
  assert.equal(click(other, { target: "_blank" }).defaultPrevented, false);
  assert.equal(click(other, { button: 1 }).defaultPrevented, false);
  const download = new El("a", { href: "/x.csv", download: "" });
  f.panel.appendChild(download);
  assert.equal(click(download).defaultPrevented, false);
  const hash = new El("a", { href: "#top" });
  f.panel.appendChild(hash);
  assert.equal(click(hash).defaultPrevented, false);
  assert.equal(env.confirms.length, 1);

  // Clicking outside the table or cancelling a prompt keeps edits intact.
  click(env.doc.body);
  assert.equal(row.querySelector('[data-mat-field="percentage"]').value, "3");
  assert.equal(warningVisible(env.doc), true);

  const env2 = install({ rows: [materialRowFixture({ index: 1, typeId: 34 })], confirm: true });
  const row2 = rows(env2.root)[0];
  const link2 = new El("a", { href: "/industry/pipelines/" });
  env2.fixture.panel.appendChild(link2);
  let clicks2 = 0;
  link2.click = function () { clicks2++; };
  change(row2.querySelector('[data-mat-field="percentage"]'), "3", "input");
  event = click(link2);
  assert.equal(event.defaultPrevented, true);
  assert.equal(clicks2, 1, "confirmed leave proceeds");
  assert.equal(env2.confirms.length, 1, "only one prompt");
});

test("beforeunload and popstate guard dirty drafts", function () {
  const row = materialRowFixture({ index: 1, typeId: 34 });
  const env = install({ rows: [materialRowFixture({ index: 0, default: true }), row], confirm: false });
  change(row.querySelector('[data-mat-field="percentage"]'), "3", "input");

  let unload = { defaultPrevented: false, returnValue: undefined, preventDefault() { this.defaultPrevented = true; } };
  env.fireWindow("beforeunload", unload);
  assert.equal(unload.defaultPrevented, true);
  assert.equal(unload.returnValue, "");

  env.location.href = "https://example.test/industry/pipelines/";
  let stopped = false;
  const pop = { stopImmediatePropagation() { stopped = true; } };
  env.fireWindow("popstate", pop);
  assert.equal(stopped, true);
  assert.equal(env.replaced.length, 1);
  assert.equal(env.replaced[0].url, "https://example.test/industry/pipelines/materials/");

  const clean = install({ rows: [materialRowFixture({ index: 0, default: true })] });
  let cleanUnload = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  clean.fireWindow("beforeunload", cleanUnload);
  assert.equal(cleanUnload.defaultPrevented, false);
});

test("a swap clears the warning and leaving the page deactivates the guard", function () {
  const first = materialRowFixture({ index: 1, typeId: 34 });
  const env = install({ rows: [materialRowFixture({ index: 0, default: true }), first] });
  change(first.querySelector('[data-mat-field="percentage"]'), "6", "input");
  assert.equal(warningVisible(env.doc), true);

  env.root.remove();
  const nextFixture = pageFixture({ rows: [materialRowFixture({ index: 0, default: true }), materialRowFixture({ index: 1, typeId: 35, percentage: 88 })], revision: 2 });
  env.doc.body.appendChild(nextFixture.root);
  env.doc.dispatchEvent(new CustomEventStub("evesynapse:content-ready", { detail: { root: env.doc.body } }));
  assert.equal(warningVisible(env.doc), false);

  change(rows(nextFixture.root)[1].querySelector('[data-mat-field="percentage"]'), "89", "input");
  assert.equal(warningVisible(env.doc), true);

  nextFixture.root.remove();
  const other = new El("div", { class: "l-page" });
  const otherLink = new El("a", { href: "/market/" });
  other.appendChild(otherLink);
  env.doc.body.appendChild(other);
  env.doc.dispatchEvent(new CustomEventStub("evesynapse:content-ready", { detail: { root: other } }));
  assert.equal(stripe(env.doc).hidden, true);
  assert.equal(click(otherLink).defaultPrevented, false);
});

test("the template and base wiring describe one batch form, type icons, visually-hidden text and compact controls", function () {
  const tpl = fs.readFileSync(path.resolve(__dirname, "../templates/pipeline_materials.html"), "utf8");
  const css = fs.readFileSync(path.resolve(__dirname, "../static/pipeline_materials.css"), "utf8");
  const base = fs.readFileSync(path.resolve(__dirname, "../templates/base.html"), "utf8");
  assert.match(tpl, /data-mat-root/);
  assert.match(tpl, /data-mat-form/);
  assert.match(tpl, /name="action" value="batch"/);
  assert.match(tpl, /data-mat-add/);
  assert.match(tpl, /data-suggest="\/market\/suggest"/);
  assert.match(tpl, /data-mat-remove/);
  assert.match(tpl, /class="mat-remove"[^>]*aria-label="\{\{if \.Removed\}\}Undo removal of \{\{\.Name\}\}\{\{else\}\}Remove \{\{\.Name\}\} override\{\{end\}\}"/);
  assert.match(tpl, /images\.evetech\.net\/types\/\{\{\.TypeID\}\}\/icon\?size=32/);
  assert.match(tpl, /class="visually-hidden"/);
  assert.equal(tpl.includes("sr-only"), false, "page uses the shared .visually-hidden class");
  assert.equal(tpl.includes("form=\""), false, "rows are not separate forms");
  assert.equal(tpl.includes("Remove override</button>"), false, "the remove control is compact ×/Undo");
  assert.match(css, /table-layout: fixed/);
  assert.match(css, /\.mat-table th:nth-child\(2\)/);
  assert.match(css, /\.pipeline-unsaved/);
  assert.match(css, /\.mat-remove/);
  assert.match(base, /pipeline_materials\.css\?v=\{\{\.AssetVersion\}\}/);
  assert.match(base, /pipeline_materials\.js\?v=\{\{\.AssetVersion\}\}/);
});

test("an in-flight save blocks edits and later interaction is restored after failure", async function () {
  const row = materialRowFixture({ index: 1, typeId: 34, name: "Tritanium", percentage: 100 });
  let resolveFetch;
  const env = install({
    rows: [materialRowFixture({ index: 0, default: true }), row],
    fetch: function () {
      return new Promise(function (resolve) { resolveFetch = resolve; });
    },
  });
  const f = env.fixture;
  change(row.querySelector('[data-mat-field="percentage"]'), "90", "input");
  click(stripeButton(env.doc));
  assert.equal(env.root.inert, true);
  assert.equal(env.root.getAttribute("aria-busy"), "true");
  assert.equal(env.root.hasAttribute("inert"), true);

  // While in flight, adding, removing and editing controls are ignored.
  f.searchInput.value = "Pyerite";
  f.typeInput.value = "35";
  dispatch(f.addForm, "submit");
  assert.equal(rows(f.root).length, 2, "no row is added while saving");
  click(removeButton(row));
  assert.equal(row.hasAttribute("data-mat-removed"), false, "removal is ignored while saving");
  await Promise.resolve();
  await Promise.resolve();
  resolveFetch(response("<html>error</html>", { ok: false, status: 400 }));
  await settle();
  assert.equal(env.root.inert, false, "failure restores interaction");
  assert.equal(env.root.hasAttribute("inert"), false);
  assert.equal(env.root.getAttribute("aria-busy"), null);
  assert.equal(row.querySelector('[data-mat-field="percentage"]').value, "90", "the in-flight edit did not leak into the draft");
  assert.equal(warningVisible(env.doc), true);
  assert.equal(stripeButton(env.doc).disabled, false);

  // Controls work again after the failed save.
  click(removeButton(row));
  assert.equal(row.getAttribute("data-mat-removed"), "1");
  f.searchInput.value = "Pyerite";
  f.typeInput.value = "35";
  dispatch(f.addForm, "submit");
  assert.equal(rows(f.root).length, 3, "search additions work again after restore");
});
