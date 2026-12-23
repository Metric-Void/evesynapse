// Tests for the Blueprints defaults page script in
// ../static/pipeline_blueprints.js: inline editing, staged removals and
// undo, group additions without a search, JSON search staging several
// additions, the single batch save, the left-edge unsaved warning and
// its navigation guard, and shell swaps.
//
// The shipped script runs against a small DOM stub; fixtures mirror the
// markup templates/pipeline_blueprints.html renders. Assertions are on
// what the reader sees and on what the form would post, never on the
// script's text.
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
    this.selected = false;
    this.type = "";
    this.focused = false;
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
    if (k === "value") this.value = String(v);
    if (k === "type") this.type = String(v);
    if (k === "hidden") this.hidden = true;
    if (k === "checked") this.checked = true;
    if (k === "disabled") this.disabled = true;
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

function removeButton(row) {
  return row.querySelector("[data-bp-remove]");
}

function warningVisible(doc) {
  const el = stripe(doc);
  return !!el && !el.hidden;
}

async function settle() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
  await new Promise((resolve) => setTimeout(resolve, 0));
}

// --- fixtures -------------------------------------------------

const FACILITIES = {
  manufacturing: [["691", "Raitaru"], ["692", "Sotiyo"]],
  reaction: [["701", "Tatara"], ["702", "Athanor"]],
};
const DECRYPTORS = [["34201", "Accelerant"], ["34202", "Attainment"]];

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

function hidden(name, field, value) {
  return new El("input", { type: "hidden", name: name, value: String(value === undefined ? "" : value), "data-bp-field": field });
}

function numberInput(name, field, value, opts) {
  return new El("input", Object.assign({
    type: "number", class: "bp-num", name: name, value: String(value),
    "data-bp-field": field, "aria-label": "field " + field,
  }, opts || {}));
}

function rowFixture(opts) {
  opts = opts || {};
  const index = opts.index === undefined ? 0 : opts.index;
  const scope = opts.scope || "";
  const scoped = scope !== "";
  const kind = opts.kind || "blueprint";
  const recipeId = scoped ? "0" : String(opts.recipeId || 91001);
  const label = scoped ? (opts.scopeName || "Group") : (opts.recipeName || "Rifter Blueprint");
  const row = new El("tr", {
    class: "bp-row",
    "data-bp-row": "",
    "data-bp-index": String(index),
    "data-bp-saved": opts.saved === undefined ? "1" : String(opts.saved ? "1" : "0"),
    "data-bp-scope": scope,
    "data-bp-kind": kind,
    "data-bp-recipe-id": recipeId,
    "data-bp-recipe-name": opts.recipeName || "",
    "data-bp-product-name": opts.productName || "",
    "data-bp-scope-name": opts.scopeName || "",
    "data-bp-inventable": opts.inventable ? "1" : "0",
    "data-bp-label": label,
  });
  const prefix = "row." + index + ".";
  row.appendChild(hidden(prefix + "scope", "scope", scope));
  row.appendChild(hidden(prefix + "kind", "kind", kind));
  row.appendChild(hidden(prefix + "recipe_id", "recipe_id", recipeId));
  row.appendChild(hidden(prefix + "settings_token", "settings_token", opts.token || "tok-" + index));

  const nameCell = new El("td", { class: "bp-name-cell" });
  nameCell.textContent = label;
  row.appendChild(nameCell);
  const productCell = new El("td", { class: "bp-product-cell" });
  productCell.textContent = scoped ? "—" : (opts.productName || "Rifter");
  row.appendChild(productCell);

  const makeCell = new El("td", { class: "bp-make-cell" });
  makeCell.appendChild(makeSelect({ class: "bp-select", name: prefix + "make", "data-bp-field": "make" }, [["make", "Make"], ["buy", "Buy"]], opts.make || "make"));
  row.appendChild(makeCell);

  const effCell = new El("td", { class: "bp-eff-cell" });
  if (kind === "reaction") {
    const fixed = new El("span", { class: "bp-fixed" });
    fixed.textContent = "0 / 0";
    effCell.appendChild(fixed);
    effCell.appendChild(hidden(prefix + "me", "me", "0"));
    effCell.appendChild(hidden(prefix + "te", "te", "0"));
  } else {
    effCell.appendChild(numberInput(prefix + "me", "me", opts.me === undefined ? 0 : opts.me, { min: "0", max: "10" }));
    effCell.appendChild(numberInput(prefix + "te", "te", opts.te === undefined ? 0 : opts.te, { min: "0", max: "20" }));
  }
  row.appendChild(effCell);

  const runsCell = new El("td", { class: "bp-runs-cell" });
  runsCell.appendChild(numberInput(prefix + "max_runs", "max_runs", opts.maxRuns === undefined ? 1 : opts.maxRuns, { min: "1" }));
  row.appendChild(runsCell);

  const siteCell = new El("td", { class: "bp-site-cell" });
  const activity = kind === "reaction" ? "reaction" : "manufacturing";
  const sites = [["", "Automatic"]].concat(FACILITIES[activity] || []);
  siteCell.appendChild(makeSelect({ class: "bp-select", name: prefix + "facility", "data-bp-field": "facility" }, sites, opts.facility || ""));
  row.appendChild(siteCell);

  const invCell = new El("td", { class: "bp-inv-cell" });
  if (!scoped && kind === "blueprint" && opts.inventable) {
    const origin = makeSelect({ class: "bp-select", name: prefix + "origin", "data-bp-field": "origin" },
      [["", "No origin"]].concat(opts.origins || [["93001", "Origin Blueprint A"]]), opts.origin || "");
    const dec = makeSelect({ class: "bp-select", name: prefix + "decryptor", "data-bp-field": "decryptor" },
      [["", "No decryptor"]].concat(DECRYPTORS), opts.decryptor || "");
    invCell.append(origin, dec);
  } else if (scoped && kind !== "reaction") {
    invCell.appendChild(makeSelect({ class: "bp-select", name: prefix + "decryptor", "data-bp-field": "decryptor" },
      [["", "No decryptor"]].concat(DECRYPTORS), opts.decryptor || ""));
    invCell.appendChild(hidden(prefix + "origin", "origin", opts.origin || ""));
  } else {
    const note = new El("span", { class: "muted" });
    note.textContent = "—";
    invCell.appendChild(note);
    invCell.appendChild(hidden(prefix + "origin", "origin", ""));
    invCell.appendChild(hidden(prefix + "decryptor", "decryptor", ""));
  }
  row.appendChild(invCell);

  const actions = new El("td", { class: "bp-actions-cell" });
  const remove = new El("button", {
    type: "button", class: "bp-remove", "data-bp-remove": "",
    name: prefix + "remove", value: "1",
    title: "Remove " + label + " default", "aria-label": "Remove " + label + " default",
  });
  remove.textContent = "×";
  actions.appendChild(remove);
  row.appendChild(actions);
  return row;
}

function pageFixture(opts) {
  opts = opts || {};
  const root = new El("div", { class: "l-page bp-defaults-page", "data-bp-root": "", "data-bp-new-token": opts.newToken || "new-token" });
  if (opts.notice) {
    const notice = new El("p", { role: "alert", class: "err", "data-bp-notice": "" });
    notice.textContent = opts.notice;
    root.appendChild(notice);
  }
  const panel = new El("section", { class: "l-panel bp-panel" });
  const searchForm = new El("form", { class: "bp-search", method: "get", action: "/industry/blueprints/", "data-bp-search-form": "" });
  const searchInput = new El("input", { type: "search", name: "find", "data-bp-search-input": "" });
  searchInput.value = opts.search || "";
  const searchButton = new El("button", { type: "submit", class: "btn btn-quiet" });
  searchButton.textContent = "Search";
  searchForm.append(searchInput, searchButton);
  panel.appendChild(searchForm);

  const addBox = new El("div", { class: "bp-add", "data-bp-add": "", hidden: "" });
  const scopes = new El("div", { class: "bp-scopes", "data-bp-scopes": "" });
  (opts.scopes || [
    ["all", "", "All blueprints and formulas"],
    ["unrefined_reaction", "reaction", "Unrefined reactions"],
    ["basic_reaction", "reaction", "Basic reactions"],
    ["advanced_reaction", "reaction", "Advanced reactions"],
    ["manufacturing", "blueprint", "Other manufacturing"],
  ]).forEach((entry) => {
    const button = new El("button", {
      type: "button", class: "btn btn-quiet bp-scope-btn", "data-bp-add-scope": "",
      "data-scope-key": entry[0], "data-scope-kind": entry[1], "data-scope-name": entry[2],
    });
    button.textContent = entry[2];
    scopes.appendChild(button);
  });
  addBox.appendChild(scopes);
  panel.appendChild(addBox);

  const results = new El("div", { class: "bp-results", "data-bp-results": "", hidden: "" });
  panel.appendChild(results);
  const live = new El("span", { class: "sr-only", "data-bp-live": "", role: "status" });
  panel.appendChild(live);

  const form = new El("form", { method: "post", action: "/industry/blueprints/", class: "bp-form", "data-bp-form": "" });
  form.appendChild(new El("input", { type: "hidden", name: "action", value: "batch" }));
  const tbody = new El("tbody", { "data-bp-rows": "" });
  const rows = opts.rows || [];
  rows.forEach((row) => tbody.appendChild(row));
  if (opts.empty && rows.length === 0) {
    const emptyRow = new El("tr", { class: "bp-empty-row", "data-bp-empty": "" });
    const td = new El("td", { colspan: "8" });
    td.textContent = "No defaults yet.";
    emptyRow.appendChild(td);
    tbody.appendChild(emptyRow);
  }
  form.appendChild(tbody);
  panel.appendChild(form);
  root.appendChild(panel);

  const facMfg = new El("select", { hidden: "", "data-bp-fac-source": "manufacturing" });
  FACILITIES.manufacturing.forEach((entry) => facMfg.appendChild(new El("option", { value: entry[0] })));
  facMfg.children.forEach((option, at) => { option.textContent = FACILITIES.manufacturing[at][1]; });
  const facReaction = new El("select", { hidden: "", "data-bp-fac-source": "reaction" });
  FACILITIES.reaction.forEach((entry) => facReaction.appendChild(new El("option", { value: entry[0] })));
  facReaction.children.forEach((option, at) => { option.textContent = FACILITIES.reaction[at][1]; });
  const decSource = new El("select", { hidden: "", "data-bp-decryptor-source": "" });
  DECRYPTORS.forEach((entry) => {
    const option = new El("option", { value: entry[0] });
    option.textContent = entry[1];
    decSource.appendChild(option);
  });
  root.append(facMfg, facReaction, decSource);

  return {
    root: root, panel: panel, searchForm: searchForm, searchInput: searchInput, searchButton: searchButton,
    addBox: addBox, scopeButtons: scopes.children.slice(), results: results, live: live,
    form: form, tbody: tbody,
  };
}

function install(opts) {
  opts = opts || {};
  const doc = new Doc();
  const fixture = pageFixture(opts);
  doc.body.appendChild(fixture.root);
  const ready = [];
  const windowListeners = {};
  const confirms = [];
  const replaced = [];
  const location = {
    href: opts.href || "https://example.test/industry/blueprints/",
    pathname: "/industry/blueprints/",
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
        return { querySelector: function (sel) { return opts.parse ? opts.parse(html, sel) : null; } };
      };
    }
  };
  global.fetch = function (url, init) {
    calls.push({ url: String(url), init: init || {} });
    return Promise.resolve(fetchStub(url, init));
  };

  const script = require.resolve("../static/pipeline_blueprints.js");
  delete require.cache[script];
  require(script);

  return {
    doc: doc, window: window, location: location, history: history, windowListeners: windowListeners,
    fixture: fixture, root: fixture.root, calls: calls, confirms: confirms, replaced: replaced,
    fireWindow(type, event) {
      for (const entry of windowListeners[type] || []) entry.fn(event);
    },
    ready: ready,
  };
}

function response(body, opts) {
  opts = opts || {};
  return {
    ok: opts.ok === undefined ? true : !!opts.ok,
    status: opts.status === undefined ? 200 : opts.status,
    redirected: !!opts.redirected,
    text() { return Promise.resolve(typeof body === "string" ? body : JSON.stringify(body)); },
    json() { return Promise.resolve(body); },
  };
}

function stripeButton(doc) {
  return doc.querySelector("[data-pipeline-unsaved-save]");
}
function stripe(doc) {
  return doc.querySelector("[data-pipeline-unsaved]");
}
function rows(root) {
  return root.querySelectorAll("[data-bp-row]");
}
function serialized(init) {
  const body = init.body;
  if (!body) return {};
  const out = {};
  for (const [key, value] of body.entries()) out[key] = value;
  return out;
}

// --- tests ----------------------------------------------------

test("init shows the group buttons, disables scopes already saved, and hides the warning", function () {
  const saved = rowFixture({ index: 0, scope: "basic_reaction", scopeName: "Basic reactions", kind: "reaction" });
  const env = install({ rows: [saved], empty: false });
  const f = env.fixture;

  assert.equal(f.addBox.hidden, false, "group defaults appear once the script runs");
  const basic = f.scopeButtons.find((b) => b.getAttribute("data-scope-key") === "basic_reaction");
  const advanced = f.scopeButtons.find((b) => b.getAttribute("data-scope-key") === "advanced_reaction");
  assert.equal(basic.disabled, true, "a saved scope cannot be added twice");
  assert.equal(advanced.disabled, false);
  assert.equal(warningVisible(env.doc), false, "nothing is dirty yet");
  assert.equal(saved.getAttribute("data-bp-dirty"), "0");
});

test("inline edits mark the row dirty, and reverting clears the warning", function () {
  const row = rowFixture({ index: 0, inventable: true });
  const env = install({ rows: [row] });
  const me = row.querySelector('[data-bp-field="me"]');
  const te = row.querySelector('[data-bp-field="te"]');
  const maxRuns = row.querySelector('[data-bp-field="max_runs"]');
  const make = row.querySelector('[data-bp-field="make"]');
  const facility = row.querySelector('[data-bp-field="facility"]');
  const origin = row.querySelector('[data-bp-field="origin"]');
  const decryptor = row.querySelector('[data-bp-field="decryptor"]');

  change(me, "10", "input");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(stripe(env.doc).classList.contains("is-visible"), true);

  change(me, "0", "input");
  assert.equal(row.getAttribute("data-bp-dirty"), "0");
  assert.equal(stripe(env.doc).hidden, true, "matching the server value is not a change");

  change(te, "20", "input");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(te, "0", "input");
  change(maxRuns, "5", "input");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(maxRuns, "1", "input");
  change(make, "buy");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(make, "make");
  change(facility, "691");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(facility, "");
  change(origin, "93001");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(origin, "");
  change(decryptor, "34201");
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  change(decryptor, "");
  assert.equal(row.getAttribute("data-bp-dirty"), "0");
  assert.equal(stripe(env.doc).hidden, true);
});

test("removing a saved row stages the removal and Undo restores it", function () {
  const row = rowFixture({ index: 0, inventable: true, maxRuns: 4 });
  const env = install({ rows: [row] });
  const remove = removeButton(row);
  assert.equal(remove.textContent, "×");
  assert.equal(remove.getAttribute("title"), "Remove Rifter Blueprint default");
  assert.equal(remove.getAttribute("aria-label"), "Remove Rifter Blueprint default");
  assert.equal(remove.className, "bp-remove");

  click(remove);
  assert.equal(row.getAttribute("data-bp-removed"), "1");
  assert.equal(remove.textContent, "Undo");
  assert.equal(remove.getAttribute("title"), "Undo removal of Rifter Blueprint");
  assert.equal(remove.getAttribute("aria-label"), "Undo removal of Rifter Blueprint");
  const removeField = row.querySelector("[data-bp-remove-field]");
  assert.ok(removeField, "a hidden remove field carries the staged deletion");
  assert.equal(removeField.name, "row.0.remove");
  assert.equal(row.querySelector('[data-bp-field="max_runs"]').disabled, true, "removed rows freeze their values");
  assert.equal(row.querySelector('[data-bp-field="settings_token"]').disabled, false, "hidden fields still post");
  assert.equal(stripe(env.doc).hidden, false);

  click(remove);
  assert.equal(row.getAttribute("data-bp-removed"), null);
  assert.equal(remove.textContent, "×");
  assert.equal(remove.getAttribute("title"), "Remove Rifter Blueprint default");
  assert.equal(remove.getAttribute("aria-label"), "Remove Rifter Blueprint default");
  assert.equal(row.querySelector("[data-bp-remove-field]"), null);
  assert.equal(row.querySelector('[data-bp-field="max_runs"]').disabled, false);
  assert.equal(row.getAttribute("data-bp-dirty"), "0");
  assert.equal(stripe(env.doc).hidden, true);
});

test("a group default can be staged without any search request and carries NewToken", function () {
  const env = install({ empty: true, newToken: "absent-token" });
  const f = env.fixture;
  const advanced = f.scopeButtons.find((b) => b.getAttribute("data-scope-key") === "advanced_reaction");

  click(advanced);
  assert.equal(env.calls.length, 0, "group additions never ask the network");
  const added = rows(f.root);
  assert.equal(added.length, 1);
  const row = added[0];
  assert.equal(row.getAttribute("data-bp-saved"), "0");
  assert.equal(row.getAttribute("data-bp-scope"), "advanced_reaction");
  assert.equal(row.getAttribute("data-bp-kind"), "reaction");
  assert.equal(row.querySelector('[data-bp-field="scope"]').value, "advanced_reaction");
  assert.equal(row.querySelector('[data-bp-field="kind"]').value, "reaction");
  assert.equal(row.querySelector('[data-bp-field="recipe_id"]').value, "0");
  assert.equal(row.querySelector('[data-bp-field="settings_token"]').value, "absent-token");
  assert.equal(row.querySelector('[data-bp-field="me"]').value, "0");
  assert.equal(row.querySelector('[data-bp-field="te"]').value, "0");
  assert.equal(row.querySelector('[data-bp-field="origin"]').value, "");
  assert.equal(row.querySelector('[data-bp-field="decryptor"]').value, "");
  assert.equal(row.querySelector('[data-bp-field="make"]').value, "make");
  assert.equal(row.querySelector('[data-bp-field="max_runs"]').value, "1");
  assert.equal(f.tbody.querySelector("[data-bp-empty]"), null, "the empty message goes away");
  assert.equal(advanced.disabled, true);
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
  assert.equal(row.querySelector(".itm-icon"), null, "group defaults never show a type icon");
  const sites = row.querySelector('[data-bp-field="facility"]').querySelectorAll("option").map((o) => o.value);
  assert.deepEqual(sites, ["", "701", "702"], "a reaction group offers reaction sites only");
  assert.equal(row.querySelector('[data-bp-field="origin"]').tagName, "INPUT");
  assert.equal(row.querySelector('[data-bp-field="origin"]').type, "hidden");
  assert.equal(row.querySelector('[data-bp-field="decryptor"]').tagName, "INPUT");
  assert.equal(row.querySelector('[data-bp-field="decryptor"]').type, "hidden");
  const stagedRemove = removeButton(row);
  assert.equal(stagedRemove.textContent, "×");
  assert.equal(stagedRemove.className, "bp-remove");
  assert.equal(stagedRemove.getAttribute("title"), "Remove Advanced reactions default");
  assert.equal(stagedRemove.getAttribute("aria-label"), "Remove Advanced reactions default");

  click(removeButton(row));
  assert.equal(rows(f.root).length, 0);
  assert.ok(f.tbody.querySelector("[data-bp-empty]"), "the empty message returns");
  assert.equal(advanced.disabled, false, "the group can be added again");
  assert.equal(stripe(env.doc).hidden, true);
});

test("a mixed catch-all group offers both site activities and a decryptor choice", function () {
  const env = install({ empty: true, newToken: "absent-token" });
  const f = env.fixture;
  const all = f.scopeButtons.find((b) => b.getAttribute("data-scope-key") === "all");
  click(all);
  const row = rows(f.root)[0];
  assert.equal(row.getAttribute("data-bp-kind"), "");
  const sites = row.querySelector('[data-bp-field="facility"]').querySelectorAll("option").map((o) => o.textContent);
  assert.deepEqual(sites, ["Automatic", "Raitaru · Manufacturing", "Sotiyo · Manufacturing", "Tatara · Reactions", "Athanor · Reactions"]);
  const decryptor = row.querySelector('[data-bp-field="decryptor"]');
  assert.equal(decryptor.tagName, "SELECT");
  assert.equal(decryptor.querySelectorAll("option").length, 3);
  const origin = row.querySelector('[data-bp-field="origin"]');
  assert.equal(origin.type, "hidden");
  assert.equal(row.querySelector('[data-bp-field="me"]').tagName, "INPUT");
  assert.equal(row.querySelector('[data-bp-field="me"]').type, "number");
});

test("search stages several additions without reloading and groups by kind", async function () {
  const payload = {
    query: "rat",
    new_token: "search-new-token",
    matches: [
      { recipe_id: 691, kind: "blueprint", product_id: 587, product_name: "Rifter", recipe_name: "Rifter Blueprint", inventable: true, origins: [{ id: 93001, name: "Origin Blueprint A", can_copy: true }], saved: false, token: "search-new-token" },
      { recipe_id: 692, kind: "blueprint", product_id: 588, product_name: "Rupture", recipe_name: "Rupture Blueprint", inventable: false, origins: [], saved: false, token: "search-new-token" },
      { recipe_id: 91002, kind: "reaction", product_id: 92002, product_name: "Reaction Product", recipe_name: "Reaction Formula", inventable: false, origins: [], saved: false, token: "search-new-token" },
      { recipe_id: 91003, kind: "reaction", product_id: 92003, product_name: "Saved Product", recipe_name: "Saved Formula", inventable: false, origins: [], saved: true, token: "saved-token" },
    ],
  };
  const env = install({
    empty: true,
    fetch: function (url) {
      assert.match(url, /find=rat/);
      assert.match(url, /format=json/);
      return response(payload);
    },
  });
  const f = env.fixture;
  f.searchInput.value = "rat";
  const submit = dispatch(f.searchForm, "submit");
  assert.equal(submit.defaultPrevented, true, "the search form never reloads the page");
  await settle();

  const headings = f.results.querySelectorAll(".bp-match-head").map((el) => el.textContent);
  assert.deepEqual(headings, ["Blueprints", "Reaction formulas"]);
  const matchRows = f.results.querySelectorAll(".bp-match");
  assert.equal(matchRows.length, 4);
  const matchIcons = matchRows.map((row) => row.querySelector(".itm-icon"));
  assert.ok(matchIcons.every(Boolean), "each search result carries a blueprint or formula icon");
  assert.equal(matchIcons[0].getAttribute("src"), "https://images.evetech.net/types/691/bp?size=64");
  assert.equal(matchIcons[1].getAttribute("src"), "https://images.evetech.net/types/692/bp?size=64");
  assert.equal(matchIcons[2].getAttribute("src"), "https://images.evetech.net/types/91002/bp?size=64",
    "a reaction formula uses its formula type ID, not the product ID");
  assert.equal(matchIcons[3].getAttribute("src"), "https://images.evetech.net/types/91003/bp?size=64");
  assert.equal(matchIcons[0].getAttribute("data-fallback-src"), "/static/img/item.svg");
  assert.equal(matchIcons.some((icon) => /\/types\/(587|588|92002|92003)\//.test(icon.getAttribute("src"))), false,
    "search result icons never use the product type ID");
  const buttons = f.results.querySelectorAll("[data-bp-add-match]");
  assert.equal(buttons.length, 4);
  const [rifterAdd, ruptureAdd, reactionAdd, savedAdd] = buttons;
  assert.equal(savedAdd.disabled, true, "an already saved recipe cannot be added again");
  assert.equal(savedAdd.textContent, "Added");
  assert.equal(rifterAdd.disabled, false);

  click(rifterAdd);
  click(ruptureAdd);
  click(reactionAdd);
  assert.equal(rows(f.root).length, 3, "several additions stage together");
  assert.equal(env.calls.length, 1, "adding rows does not refetch the search");
  assert.equal(rifterAdd.disabled, true);
  assert.equal(rifterAdd.textContent, "Added");
  assert.equal(f.results.hidden, false, "results stay open for more additions");

  const [blueprintRow, ruptureRow, reactionRow] = rows(f.root);
  assert.equal(blueprintRow.getAttribute("data-bp-saved"), "0");
  assert.equal(blueprintRow.getAttribute("data-bp-kind"), "blueprint");
  assert.equal(blueprintRow.getAttribute("data-bp-recipe-id"), "691");
  const blueprintIcon = blueprintRow.querySelector(".itm-icon");
  assert.ok(blueprintIcon, "a staged blueprint row carries its blueprint icon");
  assert.equal(blueprintIcon.getAttribute("src"), "https://images.evetech.net/types/691/bp?size=64");
  assert.equal(blueprintIcon.getAttribute("data-fallback-src"), "/static/img/item.svg");
  assert.equal(blueprintRow.querySelector('[data-bp-field="settings_token"]').value, "search-new-token");
  const origin = blueprintRow.querySelector('[data-bp-field="origin"]');
  assert.equal(origin.tagName, "SELECT");
  assert.deepEqual(origin.querySelectorAll("option").map((o) => o.value), ["", "93001"]);
  assert.equal(blueprintRow.querySelector('[data-bp-field="decryptor"]').querySelectorAll("option").length, 3);
  assert.equal(ruptureRow.getAttribute("data-bp-recipe-id"), "692");
  assert.equal(ruptureRow.querySelector('[data-bp-field="origin"]').type, "hidden");
  assert.equal(ruptureRow.querySelector('[data-bp-field="decryptor"]').type, "hidden");

  // Reaction match row: fixed ME/TE and no invention fields.
  assert.equal(reactionRow.getAttribute("data-bp-kind"), "reaction");
  const reactionIcon = reactionRow.querySelector(".itm-icon");
  assert.ok(reactionIcon, "a staged reaction formula row carries its formula icon");
  assert.equal(reactionIcon.getAttribute("src"), "https://images.evetech.net/types/91002/bp?size=64");
  assert.equal(reactionRow.querySelector('[data-bp-field="me"]').value, "0");
  assert.equal(reactionRow.querySelector('[data-bp-field="te"]').value, "0");
  assert.equal(reactionRow.querySelector('[data-bp-field="me"]').type, "hidden");
  assert.equal(reactionRow.querySelector('[data-bp-field="origin"]').type, "hidden");
  assert.equal(reactionRow.querySelector('[data-bp-field="decryptor"]').type, "hidden");
  assert.deepEqual(
    reactionRow.querySelector('[data-bp-field="facility"]').querySelectorAll("option").map((o) => o.value),
    ["", "701", "702"]);

  click(rifterAdd);
  assert.equal(rows(f.root).length, 3, "a disabled Add does not duplicate a row");

  // A saved match is refused even when clicked programmatically.
  click(savedAdd);
  assert.equal(rows(f.root).length, 3, "a saved match is refused");

  // Removing a staged row re-enables its Add button.
  click(removeButton(blueprintRow));
  assert.equal(rows(f.root).length, 2);
  assert.equal(rifterAdd.disabled, false);
  assert.equal(rifterAdd.textContent, "Add");
});

test("search validates length and shows JSON/network errors without a reload", async function () {
  const env = install({
    empty: true,
    fetch: function () { return response({ error: "Enter 2–120 characters." }, { ok: false, status: 400 }); },
  });
  const f = env.fixture;
  f.searchInput.value = "a";
  dispatch(f.searchForm, "submit");
  await settle();
  assert.equal(env.calls.length, 0, "a short term never asks the server");
  assert.equal(f.results.hidden, false);
  assert.ok(f.results.querySelector(".err"));

  f.searchInput.value = "ab";
  dispatch(f.searchForm, "submit");
  await settle();
  assert.equal(env.calls.length, 1);
  assert.equal(f.results.querySelector(".err").textContent, "Enter 2–120 characters.");

  const env2 = install({
    empty: true,
    fetch: function () { return response({ matches: [] }); },
  });
  env2.fixture.searchInput.value = "nothing";
  dispatch(env2.fixture.searchForm, "submit");
  await settle();
  assert.match(env2.fixture.results.textContent, /No published blueprint or formula/);
});

test("Save posts one indexed batch with edits, additions and staged removals", async function () {
  const row0 = rowFixture({ index: 0, recipeId: 91001, recipeName: "Invented Blueprint", productName: "Invented Product", kind: "blueprint", inventable: true, me: 2, te: 3, maxRuns: 4, make: "make", facility: "691", origin: "93001", decryptor: "34201" });
  const row1 = rowFixture({ index: 1, recipeId: 91002, recipeName: "Reaction Formula", productName: "Reaction Product", kind: "reaction", make: "buy", maxRuns: 2 });
  const freshRow = rowFixture({ index: 0, recipeId: 691, recipeName: "Rifter Blueprint", productName: "Rifter", kind: "blueprint", maxRuns: 9 });
  const fresh = pageFixture({ rows: [freshRow] });
  const envWithParse = install({
    rows: [row0, row1],
    newToken: "absent-token",
    parse: function (html, sel) {
      if (sel === "[data-bp-root]") return fresh.root;
      return null;
    },
    fetch: function () {
      return response("<html>fresh</html>", { ok: true, status: 200, redirected: true });
    },
  });
  const f = envWithParse.fixture;
  const currentRows = rows(f.root);
  // Edit row 0 with several controls, stage removal of row 1, add a group default.
  change(currentRows[0].querySelector('[data-bp-field="me"]'), "10", "input");
  change(currentRows[0].querySelector('[data-bp-field="make"]'), "buy");
  change(currentRows[0].querySelector('[data-bp-field="facility"]'), "", "change");
  change(currentRows[0].querySelector('[data-bp-field="origin"]'), "93001");
  click(removeButton(currentRows[1]));
  const basic = f.scopeButtons.find((b) => b.getAttribute("data-scope-key") === "basic_reaction");
  click(basic);
  const addedScope = rows(f.root)[2];
  assert.equal(addedScope.getAttribute("data-bp-scope"), "basic_reaction");

  const saveButton = stripeButton(envWithParse.doc);
  assert.ok(saveButton);
  assert.equal(stripe(envWithParse.doc).hidden, false);
  click(saveButton);
  await settle();

  assert.equal(envWithParse.calls.length, 1);
  const call = envWithParse.calls[0];
  assert.equal(call.url, "/industry/blueprints/");
  assert.equal(call.init.method, "POST");
  const body = serialized(call.init);
  assert.equal(body.action, "batch");
  assert.equal(body.page, undefined);
  assert.equal(body["row.0.scope"], "");
  assert.equal(body["row.0.kind"], "blueprint");
  assert.equal(body["row.0.recipe_id"], "91001");
  assert.equal(body["row.0.settings_token"], "tok-0");
  assert.equal(body["row.0.make"], "buy");
  assert.equal(body["row.0.me"], "10");
  assert.equal(body["row.0.te"], "3");
  assert.equal(body["row.0.max_runs"], "4");
  assert.equal(body["row.0.facility"], "");
  assert.equal(body["row.0.origin"], "93001");
  assert.equal(body["row.0.decryptor"], "34201");
  assert.equal(body["row.1.kind"], "reaction");
  assert.equal(body["row.1.recipe_id"], "91002");
  assert.equal(body["row.1.settings_token"], "tok-1");
  assert.equal(body["row.1.remove"], "1");
  assert.equal(body["row.1.make"], undefined, "a removed row omits editable values");
  assert.equal(body["row.2.scope"], "basic_reaction");
  assert.equal(body["row.2.kind"], "reaction");
  assert.equal(body["row.2.recipe_id"], "0");
  assert.equal(body["row.2.settings_token"], "absent-token");
  assert.equal(body["row.2.me"], "0");
  assert.equal(body["row.2.te"], "0");
  assert.equal(body["row.2.make"], "make");
  assert.equal(body["row.2.max_runs"], "1");
  assert.equal(body["row.2.remove"], undefined, "a live row has no remove field");

  assert.equal(stripe(envWithParse.doc).hidden, true, "a successful save clears the warning");
  assert.equal(envWithParse.root.parentNode, null, "the old root is replaced");
  assert.equal(envWithParse.doc.body.children.includes(fresh.root), true);
  assert.equal(rows(fresh.root).length, 1);
  assert.equal(rows(fresh.root)[0].getAttribute("data-bp-dirty"), "0");
});

test("a refused batch keeps the staged edits and shows the server notice", async function () {
  const row = rowFixture({ index: 0, recipeId: 91001, recipeName: "Invented Blueprint", productName: "Invented Product" });
  const env = install({
    rows: [row],
    notice: "Previous notice",
    parse: function (html, sel) {
      if (sel === "[data-bp-notice], .err") {
        const notice = new El("p", { class: "err" });
        notice.textContent = "Settings conflict: these settings changed in another tab. Review them and try again.";
        return notice;
      }
      return null;
    },
    fetch: function () { return response("<html>error</html>", { ok: false, status: 400 }); },
  });
  const f = env.fixture;
  change(row.querySelector('[data-bp-field="max_runs"]'), "9", "input");
  click(stripeButton(env.doc));
  await settle();

  assert.equal(env.calls.length, 1);
  assert.equal(rows(f.root)[0], row, "the table and its staged edit stay on screen");
  assert.equal(row.querySelector('[data-bp-field="max_runs"]').value, "9");
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(stripeButton(env.doc).disabled, false);
  assert.match(f.root.querySelector(".err").textContent, /another tab/);
  assert.equal(f.root.querySelector("[data-bp-error]"), null, "the server notice element is reused when present");
});

test("a network failure shows a generic alert and keeps the row dirty", async function () {
  const row = rowFixture({ index: 0 });
  const env = install({
    rows: [row],
    fetch: function () { return Promise.reject(new Error("offline")); },
  });
  const f = env.fixture;
  change(row.querySelector('[data-bp-field="max_runs"]'), "7", "input");
  click(stripeButton(env.doc));
  await settle();
  assert.equal(f.root.querySelector(".err").textContent, "offline");
  assert.equal(stripe(env.doc).hidden, false);
  assert.equal(row.getAttribute("data-bp-dirty"), "1");
});

test("the navigation guard asks before leaving with dirty rows and can be cancelled", function () {
  const row = rowFixture({ index: 0 });
  const env = install({ rows: [row], confirm: false });
  const f = env.fixture;
  const link = new El("a", { href: "/industry/pipelines/" });
  f.panel.appendChild(link);
  let clicks = 0;
  link.click = function () { clicks++; };

  // Nothing staged yet: the link is left alone.
  let event = click(link);
  assert.equal(event.defaultPrevented, false);
  assert.equal(clicks, 0);

  change(row.querySelector('[data-bp-field="max_runs"]'), "3", "input");
  event = click(link);
  assert.equal(event.defaultPrevented, true, "dirty navigation is intercepted");
  assert.equal(clicks, 0, "cancelling stays on the page");
  assert.equal(env.confirms.length, 1);
  assert.match(env.confirms[0], /unsaved changes/i);

  // Modified clicks, new tabs, downloads and hash links are never guarded.
  const other = new El("a", { href: "/market/" });
  f.panel.appendChild(other);
  assert.equal(click(other, { metaKey: true }).defaultPrevented, false);
  assert.equal(click(other, { target: "_blank" }).defaultPrevented, false);
  assert.equal(click(other, { button: 1 }).defaultPrevented, false);
  const hash = new El("a", { href: "#pipeline" });
  f.panel.appendChild(hash);
  assert.equal(click(hash).defaultPrevented, false);
  assert.equal(env.confirms.length, 1);

  // Confirming lets the link click again with no second prompt.
  const env2 = install({ rows: [rowFixture({ index: 0 })], confirm: true });
  const row2 = rows(env2.root)[0];
  const link2 = new El("a", { href: "/industry/pipelines/" });
  env2.fixture.panel.appendChild(link2);
  let clicks2 = 0;
  link2.click = function () { clicks2++; };
  change(row2.querySelector('[data-bp-field="max_runs"]'), "3", "input");
  event = click(link2);
  assert.equal(event.defaultPrevented, true);
  assert.equal(clicks2, 1, "the approved click proceeds");
  assert.equal(env2.confirms.length, 1, "only one prompt");
});

test("beforeunload and popstate guard dirty changes", function () {
  const row = rowFixture({ index: 0 });
  const env = install({ rows: [row], confirm: false });
  change(row.querySelector('[data-bp-field="max_runs"]'), "3", "input");

  let unload = { defaultPrevented: false, returnValue: undefined, preventDefault() { this.defaultPrevented = true; } };
  env.fireWindow("beforeunload", unload);
  assert.equal(unload.defaultPrevented, true);
  assert.equal(unload.returnValue, "");

  env.location.href = "https://example.test/industry/pipelines/";
  let stopped = false;
  const pop = { stopImmediatePropagation() { stopped = true; } };
  env.fireWindow("popstate", pop);
  assert.equal(stopped, true, "cancelling Back stops the shell's swap");
  assert.equal(env.replaced.length, 1);
  assert.equal(env.replaced[0].url, "https://example.test/industry/blueprints/");

  // Clean page: no beforeunload prompt.
  const clean = install({ rows: [rowFixture({ index: 0 })] });
  let cleanUnload = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  clean.fireWindow("beforeunload", cleanUnload);
  assert.equal(cleanUnload.defaultPrevented, false);
});

test("a swap brings a new table up and leaving the page clears the guard", function () {
  const first = rowFixture({ index: 0 });
  const env = install({ rows: [first] });
  change(first.querySelector('[data-bp-field="max_runs"]'), "6", "input");
  assert.equal(stripe(env.doc).hidden, false);

  env.root.remove();
  const nextFixture = pageFixture({ rows: [rowFixture({ index: 0, maxRuns: 8 })] });
  env.doc.body.appendChild(nextFixture.root);
  env.doc.dispatchEvent(new CustomEventStub("evesynapse:content-ready", { detail: { root: env.doc.body } }));
  assert.equal(stripe(env.doc).hidden, true, "the fresh page starts clean");
  assert.equal(rows(nextFixture.root)[0].getAttribute("data-bp-dirty"), "0");

  change(rows(nextFixture.root)[0].querySelector('[data-bp-field="max_runs"]'), "9", "input");
  assert.equal(stripe(env.doc).hidden, false);

  // Swapping to a page without blueprints deactivates the warning and guard.
  nextFixture.root.remove();
  const other = new El("div", { class: "l-page" });
  const otherLink = new El("a", { href: "/market/" });
  other.appendChild(otherLink);
  env.doc.body.appendChild(other);
  env.doc.dispatchEvent(new CustomEventStub("evesynapse:content-ready", { detail: { root: other } }));
  assert.equal(stripe(env.doc).hidden, true);
  const event = click(otherLink);
  assert.equal(event.defaultPrevented, false, "another page has no blueprints drafts to protect");
});

test("the template is a real page form with base-sheet and base-script wiring", function () {
  const tpl = fs.readFileSync(path.resolve(__dirname, "../templates/pipeline_blueprints.html"), "utf8");
  const base = fs.readFileSync(path.resolve(__dirname, "../templates/base.html"), "utf8");
  assert.match(tpl, /data-bp-root/);
  assert.match(tpl, /data-bp-new-token="\{\{\.NewToken\}\}"/);
  assert.match(tpl, /data-bp-form/);
  assert.match(tpl, /name="action" value="batch"/);
  assert.match(tpl, /data-bp-add-scope/);
  assert.match(tpl, /data-bp-remove/);
  assert.match(tpl, /class="bp-remove"[^>]*title="Remove \{\{\$label\}\} default"[^>]*aria-label="Remove \{\{\$label\}\} default">×<\/button>/);
  assert.equal(tpl.includes(">Remove<"), false, "the remove control is only a compact ×");
  assert.equal(tpl.includes("Edit defaults"), false, "there is no separate edit form");
  assert.equal(tpl.includes("<link rel=\"stylesheet\""), false, "the page sheet is gated in base.html");
  assert.match(base, /NavPage "pipeline_blueprints\.html".*pipeline_blueprints\.css/);
  assert.match(base, /NavPage "pipeline_blueprints\.html".*pipeline_blueprints\.js/);
});

test("staged blueprint additions keep blueprint icons and reject missing type IDs", async function () {
  const payload = {
    query: "edge",
    new_token: "search-new-token",
    matches: [
      { recipe_id: "0", kind: "blueprint", product_id: 1, product_name: "Broken", recipe_name: "Broken Blueprint", inventable: false, origins: [], saved: false, token: "search-new-token" },
      { recipe_id: 691, kind: "blueprint", product_id: 587, product_name: "Rifter", recipe_name: "Rifter Blueprint", inventable: false, origins: [], saved: false, token: "search-new-token" },
    ],
  };
  const env = install({ empty: true, fetch: function () { return response(payload); } });
  const f = env.fixture;
  f.searchInput.value = "edge";
  dispatch(f.searchForm, "submit");
  await settle();
  const matchRows = f.results.querySelectorAll(".bp-match");
  assert.equal(matchRows[0].querySelector(".itm-icon"), null, "an invalid recipe ID never gets a type 0 icon");
  click(f.results.querySelectorAll("[data-bp-add-match]")[1]);
  const row = rows(f.root)[0];
  assert.equal(row.querySelector(".itm-icon").getAttribute("src"), "https://images.evetech.net/types/691/bp?size=64");
  assert.equal(row.querySelector(".itm-icon").getAttribute("data-fallback-src"), "/static/img/item.svg");
});
