// Tests for the Pipeline Hangars page script in
// ../static/pipeline_hangars.js: the trees' rules, exclusions and
// mixed parents, the corporation matrix, the all/none buttons, the
// search box, and the ids that must never become numbers.
//
// The shipped script runs against a small DOM stub, the pattern the
// other suites here use; the fixtures mirror the markup the page
// template renders. Assertions are on what the reader sees and on
// what the form would post, never on the script's text.
"use strict";
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const assert = require("node:assert/strict");

function hasClass(el, cls) {
  return String(el.className || "").split(/\s+/).indexOf(cls) >= 0;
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
    this.indeterminate = false;
    this.type = "";
    this.open = false;
    this._listeners = {};
    const self = this;
    this.classList = {
      add(k) { if (!hasClass(self, k)) self.className = (self.className + " " + k).trim(); },
      remove(k) { self.className = self.className.split(/\s+/).filter(function (x) { return x && x !== k; }).join(" "); },
      contains(k) { return hasClass(self, k); },
    };
    if (attrs) {
      Object.keys(attrs).forEach((k) => this.setAttribute(k, attrs[k]));
    }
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
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === "class") this.className = String(v);
    if (k === "id") this.id = String(v);
    if (k === "value") this.value = String(v);
    if (k === "type") this.type = String(v);
    if (k === "hidden") this.hidden = true;
    if (k === "checked") this.checked = true;
    if (k === "disabled") this.disabled = true;
    if (k === "open") this.open = true;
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
    if (k === "hidden") this.hidden = false;
  }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  append(...nodes) { for (const node of nodes) this.appendChild(node); }
  removeChild(child) {
    const at = this.children.indexOf(child);
    if (at >= 0) this.children.splice(at, 1);
    child.parentNode = null;
    return child;
  }
  remove() {
    if (this.parentNode) this.parentNode.removeChild(this);
  }
  submit() {
    const doc = this.ownerDocument || global.document;
    if (doc) {
      if (!doc.submittedForms) doc.submittedForms = [];
      doc.submittedForms.push(this);
    }
  }
  addEventListener(type, fn) {
    (this._listeners[type] = this._listeners[type] || []).push(fn);
  }
  listenerCount(type) { return (this._listeners[type] || []).length; }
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

class Doc extends El {
  constructor() {
    super("document");
    this.readyState = "complete";
    this.submittedForms = [];
  }
  createElement(tag) {
    const el = new El(tag);
    el.ownerDocument = this;
    return el;
  }
}

// A click on a box: the browser has already moved the checkmark, and
// the script hears about it afterwards.
function tick(input, on) {
  input.checked = on === undefined ? !input.checked : !!on;
  dispatch(input, "change");
}

function press(button) {
  dispatch(button, "click");
}

function dispatch(target, type, init) {
  const event = { type: type, target: target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  Object.assign(event, init || {});
  for (let cur = target; cur; cur = cur.parentNode) {
    for (const fn of (cur._listeners && cur._listeners[type]) || []) fn(event);
  }
  return event;
}

// What the form would post: every named control it holds, unchecked
// boxes and disabled controls left out, as the browser's FormData is.
function posted(form) {
  const pairs = [];
  for (const control of form.querySelectorAll("input, select, textarea")) {
    if (!control.name || control.disabled) continue;
    if (control.type === "checkbox" && !control.checked) continue;
    pairs.push(control.name + "=" + control.value);
  }
  return pairs;
}

function included(form) {
  return posted(form).filter((pair) => pair.indexOf("included_node=") === 0)
    .map((pair) => pair.slice("included_node=".length)).sort();
}

// --- fixtures -------------------------------------------------

// One tree row, as the template renders it: a flat row carrying its
// key, its parent's key and its depth, the box that is this node's
// own field, and the hidden field that says the node was on the page.
function node(opts) {
  const row = new El("div", {
    class: "hangar-node",
    "data-hangar-node": "",
    "data-node-key": opts.key,
    "data-parent-key": opts.parent || "",
    "data-depth": String(opts.depth || 0),
  });
  if (opts.leaf) row.setAttribute("data-node-leaf", "");
  if (opts.partial) row.setAttribute("data-node-partial", "");
  if (opts.dormant) row.setAttribute("data-node-dormant", "");
  const label = new El("label");
  const input = new El("input", {
    type: "checkbox",
    "data-hangar-check": "",
    name: "included_node",
    value: opts.value === undefined ? opts.key : opts.value,
  });
  input.checked = !!opts.checked;
  input.disabled = !!opts.disabled;
  const name = new El("span", { class: "hangar-node-label", "data-node-label": "" });
  name.textContent = opts.name || opts.key;
  label.append(input, name);
  row.appendChild(label);
  if (opts.detail) {
    const detail = new El("span", { class: "hangar-node-detail", "data-node-detail": "" });
    detail.textContent = opts.detail;
    row.appendChild(detail);
  }
  if (!opts.disabled) {
    row.appendChild(new El("input", { type: "hidden", name: "visible_node", value: opts.key }));
  }
  row.input = input;
  return row;
}

function scope(opts) {
  opts = opts || {};
  const el = new El("section", { class: "hangar-scope", "data-hangar-scope": "" });
  const tools = new El("div", { class: "hangar-tools", "data-hangar-tools": "" });
  const search = new El("input", { type: "search", "data-hangar-search": "", "aria-label": "Filter hangars" });
  search.value = opts.query || "";
  const all = new El("button", { type: "button", class: "btn btn-quiet", "data-hangar-all": "", "aria-label": "Select all" });
  all.textContent = "All";
  const none = new El("button", { type: "button", class: "btn btn-quiet", "data-hangar-none": "", "aria-label": "Clear all" });
  none.textContent = "None";
  if (opts.target) {
    all.setAttribute("data-hangar-target", opts.target);
    none.setAttribute("data-hangar-target", opts.target);
  }
  const status = new El("span", { class: "hangar-status", "data-hangar-status": "", "aria-live": "polite" });
  tools.append(search, all, none, status);
  // The tools do nothing without the script, so the page renders them
  // hidden.
  [tools, search, all, none].forEach((control) => { control.hidden = true; });
  const empty = new El("p", { class: "hangar-empty", "data-hangar-empty": "" });
  empty.textContent = "No matches.";
  empty.hidden = true;
  el.appendChild(tools);
  (opts.rows || []).forEach((row) => el.appendChild(row));
  if (opts.matrix) {
    const wrap = new El("div", { class: "tw", "data-hangar-matrix-wrap": "" });
    wrap.hidden = true;
    wrap.appendChild(opts.matrix);
    el.appendChild(wrap);
    el.matrixWrap = wrap;
  }
  el.appendChild(empty);
  if (opts.meta) {
    el.appendChild(new El("input", { type: "hidden", name: "revision", value: opts.meta.revision || "4" }));
    el.appendChild(new El("input", { type: "hidden", name: "owner_kind", value: opts.meta.kind || "character" }));
    el.appendChild(new El("input", { type: "hidden", name: "owner_id", value: String(opts.meta.id || "1") }));
    el.appendChild(new El("input", { type: "hidden", name: "source", value: opts.meta.source || "assets" }));
  }
  let clear = null;
  if (opts.clear) {
    clear = new El("button", {
      type: "submit", class: "btn btn-quiet", name: "clear", value: "1",
      "aria-pressed": "false", "data-confirm": opts.clearMessage || "Clear saved?",
    });
    clear.textContent = "Clear saved";
    el.appendChild(clear);
  }
  return { el: el, search: search, all: all, none: none, status: status, empty: empty, tools: tools, clear: clear };
}

// A character or corporation owner section, as the template renders it:
// native details, collapsed until opened, holding the owner's scopes.
function ownerDetails(...entries) {
  const el = new El("details", { class: "l-panel hangar-owner", "data-hangar-owner": "" });
  const summary = new El("summary", { class: "hangar-owner-summary" });
  el.appendChild(summary);
  entries.forEach((entry) => el.appendChild(entry.el || entry));
  el.summary = summary;
  return el;
}

function form(...scopes) {
  const el = new El("form", { method: "post" });
  scopes.forEach((entry) => el.appendChild(entry.el || entry));
  return el;
}

// Personal stock: site (cell root) > branch, one leaf per container.
function stockTree(opts) {
  opts = opts || {};
  const cell = node({ key: "60003760:0", depth: 0, name: "Jita IV - Moon 4", detail: "Hangar", checked: opts.cell });
  const rows = [cell];
  const leaves = [];
  (opts.branches || [["Hangar", "branch:60003760:1"], ["Cargo", "branch:60003760:2"]]).forEach((branch, at) => {
    const leaf = node({
      key: branch[1],
      parent: cell.getAttribute("data-node-key"),
      depth: 1,
      leaf: true,
      name: branch[0],
      checked: opts.checked ? opts.checked.includes(branch[1]) : false,
      disabled: opts.disabled ? opts.disabled.includes(branch[1]) : false,
    });
    rows.push(leaf);
    leaves.push(leaf);
  });
  return { cell: cell, rows: rows, leaves: leaves };
}

// Incoming jobs: owner > installer > facility/output > job.
function jobTree() {
  const owner = node({ key: "owner:98000001", depth: 0, name: "Corp" });
  const installer = node({ key: "installer:9007199254740993", parent: "owner:98000001", depth: 1, name: "Pilot #9007199254740993", checked: true });
  const output = node({ key: "output:9007199254740993:1035464608946:34", parent: "installer:9007199254740993", depth: 2, name: "Tritanium", detail: "Raitaru", checked: true });
  const first = node({ key: "job:17", parent: "output:9007199254740993:1035464608946:34", depth: 3, leaf: true, name: "Rifter", detail: "active · ends 12:04", checked: true });
  const second = node({ key: "job:18", parent: "output:9007199254740993:1035464608946:34", depth: 3, leaf: true, name: "Jaguar", detail: "paused" });
  return { owner: owner, installer: installer, output: output, jobs: [first, second], rows: [owner, installer, output, first, second] };
}

// Corporation hangars: a site x division matrix. The row and column
// heads are switches over the cells and carry no name; a cell may
// stand for a node of the tree beside it, by key.
function matrix(opts) {
  opts = opts || {};
  const table = new El("table", { class: "hangar-matrix", "data-hangar-matrix": "" });
  const head = new El("tr");
  head.appendChild(new El("th", { scope: "col" }));
  const cols = [];
  ["Production", "Research"].forEach((name, at) => {
    const th = new El("th", { scope: "col" });
    const box = new El("input", { type: "checkbox", "data-matrix-col": String(at + 1), "aria-label": "All " + name });
    th.appendChild(box);
    head.appendChild(th);
    cols.push(box);
  });
  table.appendChild(head);
  const rows = [];
  const cells = [];
  [["Jita", "60003760"], ["Amarr", "60008494"]].forEach((site) => {
    const tr = new El("tr", { "data-hangar-matrix-row": "" });
    const th = new El("th", { scope: "row" });
    const rowBox = new El("input", { type: "checkbox", "data-matrix-row": site[1], "aria-label": "All divisions at " + site[0] });
    const label = new El("span", { "data-node-label": "" });
    label.textContent = site[0];
    th.append(rowBox, label);
    tr.appendChild(th);
    const rowCells = [];
    [1, 2].forEach((division) => {
      const td = new El("td");
      const key = site[1] + ":" + division;
      const attrs = { type: "checkbox", "data-hangar-cell": "", "data-cell-row": site[1], "data-cell-col": String(division) };
      if (opts.keys && opts.keys.includes(key)) attrs["data-node-key"] = key;
      if (opts.fields) {
        attrs.name = "included_node";
        attrs.value = key;
      }
      const cell = new El("input", attrs);
      if (opts.disabled && opts.disabled.includes(key)) cell.disabled = true;
      td.appendChild(cell);
      tr.appendChild(td);
      rowCells.push(cell);
      cells.push(cell);
    });
    table.appendChild(tr);
    rows.push({ tr: tr, box: rowBox, cells: rowCells });
  });
  return { table: table, rows: rows, cols: cols, cells: cells };
}

function install(root, options) {
  options = options || {};
  const doc = new Doc();
  const page = form(root);
  doc.appendChild(page);
  const ready = [];
  const net = {
    confirmCalls: [],
    confirmAnswer: options.confirmAnswer === undefined ? true : !!options.confirmAnswer,
    replaceStates: [],
    listeners: {},
  };
  const location = { href: options.href || "https://eve.test/industry/hangars/", origin: "https://eve.test" };
  const win = {
    EveSynapseContent: { onReady(fn) { ready.push(fn); } },
    scrollY: 0,
    confirm(message) {
      net.confirmCalls.push(message);
      return net.confirmAnswer;
    },
    location: location,
    history: {
      replaceState(state, title, url) {
        net.replaceStates.push({ state: state, title: title, url: url });
        try { location.href = new URL(String(url), location.href).href; } catch (error) { /* keep the stub URL */ }
      },
    },
    addEventListener(type, fn) {
      (net.listeners[type] = net.listeners[type] || []).push(fn);
    },
  };
  global.window = win;
  global.location = location;
  global.document = doc;
  // Nothing on this page may ask the network, least of all ESI.
  global.fetch = function () { throw new Error("the hangars page must not fetch"); };
  global.XMLHttpRequest = function () { throw new Error("the hangars page must not fetch"); };

  const script = require.resolve("../static/pipeline_hangars.js");
  delete require.cache[script];
  require(script);

  return { doc: doc, page: page, ready: ready, window: win, net: net };
}

function fireWindow(env, type, init) {
  const event = { type: type, defaultPrevented: false, stopped: false,
    preventDefault() { this.defaultPrevented = true; },
    stopImmediatePropagation() { this.stopped = true; } };
  Object.assign(event, init || {});
  for (const fn of (env.net.listeners[type] || [])) {
    fn(event);
    if (event.stopped) break;
  }
  return event;
}

// What the page's batch form would post, as name -> repeated values.
function batchPosted(form) {
  const out = {};
  for (const pair of posted(form)) {
    const at = pair.indexOf("=");
    const name = pair.slice(0, at);
    const value = pair.slice(at + 1);
    (out[name] = out[name] || []).push(value);
  }
  return out;
}

function state(row) { return row.getAttribute("data-node-state"); }

// --- trees ---------------------------------------------------

test("a branch with some leaves ticked shows mixed and is not itself a saved rule", function () {
  const tree = stockTree({ checked: ["branch:60003760:1"] });
  const env = install(scope({ rows: tree.rows }));

  assert.equal(tree.cell.input.indeterminate, true, "the branch reads as partly chosen");
  assert.equal(tree.cell.input.checked, false, "a branch is never ticked by its leaves");
  assert.equal(state(tree.cell), "some");
  assert.deepEqual(included(env.page), ["branch:60003760:1"], "only the leaf the reader chose posts");
});

test("leaves all ticked one by one never become a rule", function () {
  const tree = stockTree({ checked: ["branch:60003760:1", "branch:60003760:2"] });
  const env = install(scope({ rows: tree.rows }));

  assert.equal(tree.cell.input.checked, false, "the reader never chose the branch itself");
  assert.equal(tree.cell.input.indeterminate, true);
  assert.equal(state(tree.cell), "all");
  assert.deepEqual(included(env.page), ["branch:60003760:1", "branch:60003760:2"]);
});

test("ticking a branch saves its rule and brings in every leaf under it", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));

  tick(tree.cell.input, true);

  assert.equal(tree.cell.input.checked, true);
  assert.equal(tree.cell.input.indeterminate, false);
  assert.equal(state(tree.cell), "rule");
  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, true]);
  assert.deepEqual(included(env.page), ["60003760:0", "branch:60003760:1", "branch:60003760:2"]);
});

test("a leaf switched off under a rule is an exclusion, and the rule shows mixed", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  tick(tree.cell.input, true);

  tick(tree.leaves[1].input, false);

  assert.equal(tree.cell.input.checked, true, "the rule still covers what arrives later");
  assert.equal(tree.cell.input.indeterminate, true, "and says something under it is left out");
  assert.equal(state(tree.cell), "rule");
  assert.equal(state(tree.leaves[1]), "excluded");
  assert.deepEqual(included(env.page), ["60003760:0", "branch:60003760:1"]);
});

test("turning a rule off keeps the leaves the reader chose and drops the ones it brought in", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  tick(tree.leaves[0].input, true);
  tick(tree.cell.input, true);
  assert.equal(tree.leaves[1].input.checked, true);

  tick(tree.cell.input, false);

  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, false],
    "the leaf ticked by hand stays, the one the rule brought in goes");
  assert.deepEqual(included(env.page), ["branch:60003760:1"]);
});

test("an exclusion outlasts the rule being switched off and on again", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  tick(tree.cell.input, true);
  tick(tree.leaves[1].input, false);

  tick(tree.cell.input, false);
  tick(tree.cell.input, true);

  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, false],
    "the leaf the reader switched off is still off");
  assert.equal(state(tree.leaves[1]), "excluded");
});

test("a branch that shows what it inherits has no choice of its own", function () {
  // As the server renders it: the installer rule is on, and the group
  // and the job under it are on because of it. One job is switched off.
  const tree = jobTree();
  const env = install(scope({ rows: tree.rows }));

  assert.equal(tree.output.input.checked, true);
  assert.equal(state(tree.output), "inherited");
  assert.equal(state(tree.installer), "rule");
  assert.equal(state(tree.jobs[0]), "on");
  assert.equal(state(tree.jobs[1]), "excluded");
  assert.deepEqual(included(env.page), [
    "installer:9007199254740993", "job:17", "output:9007199254740993:1035464608946:34",
  ], "nothing under a rule is posted as an exclusion by accident");

  tick(tree.installer.input, false);
  assert.deepEqual([tree.output.input.checked, tree.jobs[0].input.checked, tree.jobs[1].input.checked],
    [false, false, false], "switching the installer off takes what it carried with it");
  assert.deepEqual(included(env.page), []);
});

test("a branch the reader switches off under a rule stays off when the rule comes and goes", function () {
  const tree = jobTree();
  const env = install(scope({ rows: tree.rows }));

  tick(tree.output.input, false);
  assert.equal(state(tree.output), "excluded");
  assert.deepEqual(tree.jobs.map((job) => job.input.checked), [false, false]);

  tick(tree.installer.input, false);
  tick(tree.installer.input, true);
  assert.equal(tree.output.input.checked, false, "the reader's exclusion is their own");
  assert.deepEqual(tree.jobs.map((job) => job.input.checked), [false, false]);
});

test("an unchecked branch with something ticked under it is never turned into a rule", function () {
  // The backend keeps only the differences from the branch above, so a
  // group left out under a rule that is on is an exclusion, whatever
  // is ticked beneath it.
  const owner = node({ key: "owner:1", depth: 0, name: "Pilot", checked: true });
  const group = node({ key: "output:1:2:3", parent: "owner:1", depth: 1, name: "Rifter", partial: true });
  const job = node({ key: "job:9", parent: "output:1:2:3", depth: 2, leaf: true, name: "Rifter", checked: true });
  const env = install(scope({ rows: [owner, group, job] }));

  assert.equal(group.input.checked, false, "the group is not promoted to a rule of its own");
  assert.equal(state(group), "excluded");
  assert.equal(group.input.indeterminate, true, "and shows mixed, which is only a look");
  assert.equal(job.input.checked, true, "the job the reader ticked is their own");
  assert.deepEqual(included(env.page), ["job:9", "owner:1"],
    "no future sibling of that job is included by this save");

  tick(owner.input, false);
  tick(owner.input, true);
  assert.equal(group.input.checked, false, "and it stays an exclusion");
  assert.equal(job.input.checked, true);
});

test("a save and a reload keep only what differs from the branch above", function () {
  // First visit: nothing is saved. The reader switches the owner on,
  // which is a rule, and saves.
  const fresh = stockTree();
  const first = install(scope({ rows: fresh.rows }));
  tick(fresh.cell.input, true);
  assert.deepEqual(included(first.page), ["60003760:0", "branch:60003760:1", "branch:60003760:2"]);

  // The backend keeps the rule and the differences from it, so the
  // reload shows the cell and both branches on.
  const reloaded = stockTree({ cell: true, checked: ["branch:60003760:1", "branch:60003760:2"] });
  const second = install(scope({ rows: reloaded.rows }));

  assert.equal(state(reloaded.cell), "rule");
  assert.equal(state(reloaded.leaves[0]), "on");
  assert.deepEqual(included(second.page), ["60003760:0", "branch:60003760:1", "branch:60003760:2"]);

  // Switching the rule off now takes the branches with it: nothing of
  // them was the reader's own.
  tick(reloaded.cell.input, false);
  assert.deepEqual(included(second.page), []);
  assert.equal(state(reloaded.cell), "off");
});

test("a leaf without access is never ticked and never blocks the branch", function () {
  const tree = stockTree({ disabled: ["branch:60003760:2"] });
  const env = install(scope({ rows: tree.rows }));

  tick(tree.cell.input, true);

  assert.equal(tree.leaves[0].input.checked, true);
  assert.equal(tree.leaves[1].input.checked, false, "a hangar the reader cannot read stays out");
  assert.equal(tree.cell.input.indeterminate, false, "the one that can be read is the whole branch here");
  assert.deepEqual(included(env.page), ["60003760:0", "branch:60003760:1"]);

  tick(tree.cell.input, false);
  tick(tree.leaves[0].input, true);
  assert.equal(state(tree.cell), "all");
});

// --- all / none ----------------------------------------------

test("the tools appear with the script and keep the names the page gave them", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));

  assert.equal(env.page.querySelector("[data-hangar-tools]").hidden, false);
  assert.equal(env.page.querySelector("[data-hangar-search]").hidden, false);
  assert.equal(env.page.querySelector("[data-hangar-all]").textContent, "All");
  assert.equal(env.page.querySelector("[data-hangar-all]").getAttribute("aria-label"), "Select all");
  assert.equal(env.page.querySelector("[data-hangar-none]").getAttribute("aria-label"), "Clear all");
  assert.equal(env.page.querySelector("[data-hangar-all]").getAttribute("type"), "button");
});

test("All turns on each top branch's rule and clears the exclusions under it", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  tick(tree.cell.input, true);
  tick(tree.leaves[1].input, false);

  press(env.page.querySelector("[data-hangar-all]"));

  assert.equal(tree.cell.input.checked, true, "what arrives later is covered too");
  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, true]);
  assert.deepEqual(included(env.page), ["60003760:0", "branch:60003760:1", "branch:60003760:2"]);

  press(env.page.querySelector("[data-hangar-none]"));
  assert.deepEqual(included(env.page), []);
  assert.equal(tree.cell.input.indeterminate, false);
  assert.equal(state(tree.cell), "off");
});

test("a button that names a branch works on that branch alone", function () {
  const owner = node({ key: "owner:1", depth: 0, name: "Corp" });
  const first = node({ key: "installer:1", parent: "owner:1", depth: 1, name: "Pilot" });
  const second = node({ key: "installer:2", parent: "owner:1", depth: 1, name: "Other" });
  const leafA = node({ key: "job:1", parent: "installer:1", depth: 2, leaf: true, name: "Rifter" });
  const leafB = node({ key: "job:2", parent: "installer:2", depth: 2, leaf: true, name: "Jaguar" });
  const env = install(scope({ rows: [owner, first, second, leafA, leafB], target: "installer:2" }));

  press(env.page.querySelector("[data-hangar-all]"));

  assert.equal(second.input.checked, true);
  assert.equal(first.input.checked, false, "the other installer is untouched");
  assert.equal(owner.input.checked, false);
  assert.deepEqual(included(env.page), ["installer:2", "job:2"]);
});

// --- matrix --------------------------------------------------

test("the matrix heads switch their cells and show a mixed state", function () {
  const grid = matrix();
  const env = install(scope({ matrix: grid.table }));

  tick(grid.rows[0].cells[0], true);
  assert.equal(grid.rows[0].box.indeterminate, true, "the site's row is partly chosen");
  assert.equal(grid.rows[0].box.checked, false);
  assert.equal(grid.cols[0].indeterminate, true, "so is that division's column");
  assert.equal(grid.rows[1].box.indeterminate, false);

  tick(grid.rows[0].box, true);
  assert.deepEqual(grid.rows[0].cells.map((cell) => cell.checked), [true, true]);
  assert.equal(grid.rows[1].cells[0].checked, false, "another site is untouched");
  assert.equal(grid.cols[0].checked, false);
  assert.equal(grid.cols[0].indeterminate, true);

  tick(grid.cols[1], true);
  assert.deepEqual(grid.cells.map((cell) => cell.checked), [true, true, false, true]);
  assert.equal(grid.rows[1].box.indeterminate, true);
});

test("only the matrix cells post; the heads are switches, not fields", function () {
  const grid = matrix({ fields: true });
  const env = install(scope({ matrix: grid.table }));
  tick(grid.rows[1].box, true);

  assert.deepEqual(included(env.page), ["60008494:1", "60008494:2"]);
  for (const head of grid.rows.map((row) => row.box).concat(grid.cols)) {
    assert.equal(head.name, "", "a head carries no field name");
  }
});

test("a matrix cell and the tree row of the same key move together", function () {
  const cell = node({ key: "60003760:1", depth: 0, name: "Jita", detail: "Division 1" });
  const branch = node({ key: "branch:60003760:7", parent: "60003760:1", depth: 1, leaf: true, name: "Container" });
  const grid = matrix({ keys: ["60003760:1", "60003760:2"] });
  const env = install(scope({ rows: [cell, branch], matrix: grid.table }));
  const mirror = grid.cells[0];
  assert.equal(mirror.getAttribute("data-node-key"), "60003760:1");

  tick(mirror, true);
  assert.equal(cell.input.checked, true, "the tree row follows the grid");
  assert.equal(branch.input.checked, true, "and so does what hangs under it");

  tick(branch.input, false);
  assert.equal(mirror.checked, true, "the rule stands");
  assert.equal(mirror.indeterminate, true, "with something under it switched off");
  assert.equal(grid.rows[0].box.indeterminate, true);

  tick(cell.input, false);
  assert.equal(mirror.checked, false, "and the grid follows the tree row");
});

test("the matrix appears with the script and the cell roots it shows are drawn once", function () {
  const cell = node({ key: "60003760:1", depth: 0, name: "Jita", detail: "Division 1" });
  const branch = node({ key: "branch:60003760:7", parent: "60003760:1", depth: 1, leaf: true, name: "Container" });
  const grid = matrix({ keys: ["60003760:1", "60003760:2"] });
  const scopeEl = scope({ rows: [cell, branch], matrix: grid.table });
  const env = install(scopeEl);

  assert.equal(scopeEl.el.matrixWrap.hidden, false, "the matrix only works with the script, so it waits for it");
  assert.equal(cell.getAttribute("data-node-redundant"), "1", "the root the matrix shows is not drawn twice");
  assert.equal(branch.getAttribute("data-node-redundant"), null);

  tick(grid.cells[0], true);
  assert.deepEqual(included(env.page), ["60003760:1", "branch:60003760:7"],
    "the hidden row keeps its fields, so the save is the same as it looks");

  const search = env.page.querySelector("[data-hangar-search]");
  search.value = "container";
  dispatch(search, "input");
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "2 of 3",
    "the row the matrix stands for is not counted twice: one branch and two sites");
});

test("All and None work the matrix's cells", function () {
  const grid = matrix({ fields: true });
  const env = install(scope({ matrix: grid.table }));

  press(env.page.querySelector("[data-hangar-all]"));
  assert.deepEqual(grid.cells.map((cell) => cell.checked), [true, true, true, true]);
  assert.equal(grid.cols[0].checked, true);

  press(env.page.querySelector("[data-hangar-none]"));
  assert.deepEqual(grid.cells.map((cell) => cell.checked), [false, false, false, false]);
  assert.equal(grid.rows[0].box.indeterminate, false);
  assert.deepEqual(included(env.page), []);
});

test("a matrix cell with nothing behind it is never switched", function () {
  const grid = matrix({ fields: true, disabled: ["60008494:2"] });
  const env = install(scope({ matrix: grid.table }));

  press(env.page.querySelector("[data-hangar-all]"));
  assert.deepEqual(grid.cells.map((cell) => cell.checked), [true, true, true, false]);
  assert.equal(grid.rows[1].box.checked, true, "the row is whole without the cell that cannot be read");
});

// --- search --------------------------------------------------

test("the search box hides the rows that miss and keeps the branch of a match", function () {
  const tree = jobTree();
  const env = install(scope({ rows: tree.rows }));
  const search = env.page.querySelector("[data-hangar-search]");

  search.value = "jaguar";
  dispatch(search, "input");

  assert.deepEqual(tree.rows.map((row) => row.hidden), [false, false, false, true, false],
    "the owners of the match stay, the job that misses goes");
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "4 of 5");
  assert.equal(env.page.querySelector("[data-hangar-empty]").hidden, true);

  search.value = "paused";
  dispatch(search, "input");
  assert.deepEqual(tree.rows.map((row) => row.hidden), [false, false, false, true, false],
    "a detail line is searched as well as a name");

  search.value = "nothing here";
  dispatch(search, "input");
  assert.deepEqual(tree.rows.map((row) => row.hidden), [true, true, true, true, true]);
  assert.equal(env.page.querySelector("[data-hangar-empty]").hidden, false, "an empty result says so");
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "0 of 5");

  search.value = "";
  dispatch(search, "input");
  assert.deepEqual(tree.rows.map((row) => row.hidden), [false, false, false, false, false]);
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "");
});

test("a search the server answered with is applied as the page arrives", function () {
  const tree = jobTree();
  const env = install(scope({ rows: tree.rows, query: "jaguar" }));

  assert.deepEqual(tree.rows.map((row) => row.hidden), [false, false, false, true, false]);
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "4 of 5");
});

test("a hidden row keeps its state and still posts", function () {
  const tree = stockTree({ checked: ["branch:60003760:1"] });
  const env = install(scope({ rows: tree.rows }));
  const search = env.page.querySelector("[data-hangar-search]");

  search.value = "cargo";
  dispatch(search, "input");
  assert.equal(tree.leaves[0].hidden, true);

  assert.deepEqual(included(env.page), ["branch:60003760:1"], "filtering never changes what is saved");
  assert.equal(state(tree.cell), "some");
});

test("Enter in the search box filters and never saves the form", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  const search = env.page.querySelector("[data-hangar-search]");
  search.value = "cargo";

  const event = dispatch(search, "keydown", { key: "Enter" });
  assert.equal(event.defaultPrevented, true, "the form is not submitted from the search box");

  const other = dispatch(tree.cell.input, "keydown", { key: "Enter" });
  assert.equal(other.defaultPrevented, false, "a box in the tree keeps its own keys");
});

test("the search box filters the matrix's sites", function () {
  const grid = matrix({ fields: true });
  const env = install(scope({ matrix: grid.table }));
  const search = env.page.querySelector("[data-hangar-search]");

  search.value = "amarr";
  dispatch(search, "input");
  assert.deepEqual(grid.rows.map((row) => row.tr.hidden), [true, false]);
  assert.equal(env.page.querySelector("[data-hangar-status]").textContent, "1 of 2");
});

test("a matrix site stays while something under it matches", function () {
  const cell = node({ key: "60003760:1", depth: 0, name: "Jita", detail: "Division 1" });
  const branch = node({ key: "branch:60003760:7", parent: "60003760:1", depth: 1, leaf: true, name: "Container" });
  const grid = matrix({ keys: ["60003760:1", "60003760:2"] });
  const env = install(scope({ rows: [cell, branch], matrix: grid.table }));
  const search = env.page.querySelector("[data-hangar-search]");

  search.value = "container";
  dispatch(search, "input");
  assert.deepEqual(grid.rows.map((row) => row.tr.hidden), [false, true],
    "the site of the match stays, the other goes");

  search.value = "amarr";
  dispatch(search, "input");
  assert.deepEqual(grid.rows.map((row) => row.tr.hidden), [true, false]);
});

test("All and None are for the whole owner, even while a search is on", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  const search = env.page.querySelector("[data-hangar-search]");
  search.value = "cargo";
  dispatch(search, "input");
  assert.equal(tree.leaves[0].hidden, true);

  press(env.page.querySelector("[data-hangar-all]"));
  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, true],
    "the row the search hid is chosen too");

  press(env.page.querySelector("[data-hangar-none]"));
  assert.deepEqual(included(env.page), []);
});

test("the tools stay hidden where there is nothing to choose", function () {
  // Nothing the reader may tick: a scope of nodes without access, and
  // a matrix whose every cell is out of reach.
  const locked = node({ key: "branch:60003760:1", depth: 0, leaf: true, name: "Container", disabled: true });
  const grid = matrix({ disabled: ["60003760:1", "60003760:2", "60008494:1", "60008494:2"] });
  const env = install(scope({ rows: [locked], matrix: grid.table }));

  assert.equal(env.page.querySelector("[data-hangar-tools]").hidden, true);
  assert.equal(env.page.querySelector("[data-hangar-all]").hidden, true);
  assert.equal(env.page.querySelector("[data-hangar-none]").hidden, true);
  assert.equal(env.page.querySelector("[data-hangar-search]").hidden, true);
  assert.equal(env.page.querySelector("[data-hangar-matrix-wrap]").hidden, false,
    "the matrix still shows what the reader has and has not got");
});

// --- ids, scopes and the shell --------------------------------

test("keys and field values are carried through as the strings they are", function () {
  // An EVE id past 2^53: as a number it would come back a different id.
  const big = "9007199254740993";
  const owner = node({ key: "owner:" + big, depth: 0, name: "Pilot" });
  const leaf = node({ key: "job:" + big, parent: "owner:" + big, depth: 1, leaf: true, name: "Rifter" });
  const env = install(scope({ rows: [owner, leaf] }));

  press(env.page.querySelector("[data-hangar-all]"));
  assert.equal(owner.getAttribute("data-node-key"), "owner:" + big);
  assert.equal(owner.input.value, "owner:" + big);
  assert.deepEqual(included(env.page), ["job:" + big, "owner:" + big]);

  const search = env.page.querySelector("[data-hangar-search]");
  search.value = big;
  dispatch(search, "input");
  assert.equal(leaf.hidden, false, "the id is searched for as text");
  assert.equal(state(owner), "rule");
});

test("the script asks nothing of the network and never turns a key into a number", function () {
  const source = fs.readFileSync(path.join(__dirname, "..", "static", "pipeline_hangars.js"), "utf8");
  assert.doesNotMatch(source, /\bfetch\s*\(|XMLHttpRequest|sendBeacon|EventSource|WebSocket/,
    "the page reads stored data; it never calls out, least of all to ESI");
  assert.doesNotMatch(source, /\bNumber\s*\(|parseInt|parseFloat/,
    "an id is a string all the way through");
  assert.doesNotMatch(source, /\.style\b|setAttribute\(\s*"style"/, "CSP allows no inline style");
});

test("every hook the script reaches for is rendered by the page template", function () {
  const script = fs.readFileSync(path.join(__dirname, "..", "static", "pipeline_hangars.js"), "utf8");
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipeline_hangars.html"), "utf8");
  // Every selector the script names, whether in a constant or inline.
  const selectors = new Set();
  for (const found of script.matchAll(/"(\[[^"]*)"/g)) selectors.add(found[1]);
  assert.ok(selectors.size >= 15, "the script names the hooks it looks for (" + selectors.size + " found)");

  // Written by the script itself, or read as a variable rather than a
  // literal selector, so the page never renders them.
  const scriptOwned = new Set(["data-hangar-bound", "data-node-key", "data-node-redundant", "data-hangar-unsaved"]);
  const missing = [];
  for (const selector of selectors) {
    for (const part of selector.split(",")) {
      const bits = part.trim();
      for (const attr of bits.matchAll(/\[([^\]=]+)(?:="([^"]*)")?\]/g)) {
        if (scriptOwned.has(attr[1])) continue;
        if (attr[1] === "name") {
          if (!template.includes('name="' + attr[2] + '"')) missing.push(bits + " (name=" + attr[2] + ")");
        } else if (!template.includes(attr[1])) {
          missing.push(bits + " (" + attr[1] + ")");
        }
      }
      for (const cls of bits.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
        if (!template.includes(cls[1])) missing.push(bits + " (." + cls[1] + ")");
      }
    }
  }
  assert.deepEqual(missing, [], "the script looks for markup the page does not render");

  // And the other way: the fields the form posts are the ones the
  // server reads.
  for (const field of ["included_node", "visible_node", "revision", "owner_kind", "owner_id", "source", "clear"]) {
    assert.ok(template.includes('name="' + field + '"'), "the form posts " + field);
  }
});

test("the page carries no inline code", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipeline_hangars.html"), "utf8");
  assert.doesNotMatch(template, /\sstyle\s*=/i, "CSP allows no style attribute");
  assert.doesNotMatch(template, /\son[a-z]+\s*=/i, "CSP allows no inline handler");
  assert.doesNotMatch(template, /<script\b(?![^>]*\bsrc=)/i, "the page runs no inline script");
});

test("running over the same markup twice binds once", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows }));
  const scopeEl = env.page.querySelector("[data-hangar-scope]");
  assert.equal(scopeEl.listenerCount("change"), 1);

  env.ready.forEach((fn) => fn(env.doc));

  assert.equal(scopeEl.listenerCount("change"), 1, "a second pass adds nothing");
  tick(tree.cell.input, true);
  assert.deepEqual(tree.leaves.map((leaf) => leaf.input.checked), [true, true]);
});

test("a swap brings the new scope up and leaves the old one alone", function () {
  const first = stockTree();
  const env = install(scope({ rows: first.rows }));
  tick(first.cell.input, true);

  const second = stockTree();
  const fresh = new El("div");
  fresh.appendChild(form(scope({ rows: second.rows })));
  env.ready.forEach((fn) => fn(fresh));

  assert.equal(second.cell.input.indeterminate, false, "the new content is wired");
  assert.equal(second.leaves[0].input.checked, false);
  tick(second.cell.input, true);
  assert.deepEqual(second.leaves.map((leaf) => leaf.input.checked), [true, true]);
  assert.equal(first.cell.input.checked, true, "the page that was swapped out is untouched");
});

test("a scope nested in another one keeps its own selections", function () {
  const stock = stockTree();
  const jobs = jobTree();
  const outer = scope({ rows: stock.rows });
  outer.el.appendChild(scope({ rows: jobs.rows }).el);
  const env = install(outer);

  press(outer.all);

  assert.deepEqual(stock.leaves.map((leaf) => leaf.input.checked), [true, true]);
  assert.equal(state(stock.cell), "rule", "the outer All saved the top branch's rule");
  assert.equal(jobs.installer.input.checked, true, "the job scope keeps the rule it was saved with");
  assert.deepEqual(jobs.jobs.map((job) => job.input.checked), [true, false],
    "an outer All never reaches into the scope inside it");
  assert.equal(state(jobs.jobs[1]), "excluded");

  tick(jobs.jobs[0].input, false);
  assert.equal(state(jobs.installer), "rule");
  assert.equal(state(jobs.jobs[0]), "excluded");
  assert.equal(state(stock.cell), "rule", "the outer scope heard nothing of it");
});

// --- owner folding -------------------------------------------

test("owner sections fold with native details and open on a matching search", function () {
  const tree = jobTree();
  const sh = scope({ rows: tree.rows });
  const owner = ownerDetails(sh);
  const env = install(owner);

  assert.equal(owner.open, false, "an owner starts folded");
  const search = env.page.querySelector("[data-hangar-search]");
  search.value = "jaguar";
  dispatch(search, "input");
  assert.equal(owner.open, true, "a matching search opens the owner");
  assert.equal(tree.jobs[1].hidden, false, "and the matching row is shown");

  search.value = "nothing here";
  dispatch(search, "input");
  assert.equal(owner.open, true, "a miss never folds an owner the reader already opened");

  search.value = "";
  dispatch(search, "input");
  assert.equal(owner.open, false, "clearing the search restores the fold");
});

test("a server search opens only the owner with matching rows", function () {
  const matched = ownerDetails(scope({ rows: jobTree().rows, query: "jaguar" }));
  const missed = ownerDetails(scope({ rows: stockTree().rows, query: "jaguar" }));
  const wrap = new El("div");
  wrap.append(matched, missed);
  install(wrap);

  assert.equal(matched.open, true, "the owner holding the match opens");
  assert.equal(missed.open, false, "an owner with no match stays folded");
});

test("one owner's matching scope opens the owner while its other scope misses", function () {
  const owner = ownerDetails(
    scope({ rows: stockTree().rows, query: "jaguar" }),
    scope({ rows: jobTree().rows, query: "jaguar" })
  );
  install(owner);
  assert.equal(owner.open, true, "the matching job scope opens the shared owner section");
});

// --- one unsaved warning and one batch save ------------------

test("changes show one left unsaved popup and Save posts one batch for changed owners and sources", function () {
  const assets = stockTree({ disabled: ["branch:60003760:2"] });
  const jobs = jobTree();
  const charAssets = scope({ rows: assets.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } });
  const charJobs = scope({ rows: jobs.rows, meta: { kind: "character", id: "42", source: "jobs", revision: "7" } });
  const corpAssets = scope({ rows: stockTree().rows, meta: { kind: "corporation", id: "90000010", source: "assets", revision: "7" } });
  const wrap = new El("div");
  wrap.append(ownerDetails(charAssets, charJobs), ownerDetails(corpAssets));
  const env = install(wrap);

  assert.equal(env.doc.querySelector("[data-hangar-unsaved]"), null, "nothing is staged yet");

  tick(assets.cell.input, true);
  tick(jobs.jobs[1].input, true);

  const stripe = env.doc.querySelector("[data-hangar-unsaved]");
  assert.ok(stripe, "the unsaved warning popup appears");
  assert.equal(stripe.hidden, false);
  assert.equal(env.doc.querySelectorAll("[data-hangar-unsaved]").length, 1, "there is only one popup");
  assert.equal(stripe.querySelector("span").textContent, "Warning: Unsaved changes");
  assert.equal(stripe.querySelector("[data-hangar-unsaved-save]").textContent, "Save");
  assert.equal(stripe.classList.contains("is-visible"), true, "it slides in from the left");
  assert.equal(env.doc.submittedForms.length, 0, "editing alone never posts");

  press(stripe.querySelector("[data-hangar-unsaved-save]"));
  assert.equal(env.doc.submittedForms.length, 1, "Save posts every changed owner and source in one form");
  const form = env.doc.submittedForms[0];
  assert.equal(form.method, "post");
  const body = batchPosted(form);
  assert.deepEqual(body.action, ["batch"]);
  assert.deepEqual(body.revision, ["7"]);
  assert.deepEqual(body["character.42.assets"], ["1"]);
  assert.deepEqual(body["character.42.jobs"], ["1"]);
  assert.equal(body["corporation.90000010.assets"], undefined, "an untouched owner is left out of the batch");
  assert.equal(body["corporation.90000010.visible_node"], undefined);
  assert.equal(body["character.42.clear_assets"], undefined);
  assert.equal(body["character.42.clear_jobs"], undefined);

  const visible = body["character.42.visible_node"] || [];
  const included = body["character.42.included_node"] || [];
  assert.ok(visible.includes("60003760:0") && visible.includes("branch:60003760:1"),
    "the asset tree posts its rendered nodes, including the disabled branch's sibling");
  assert.ok(visible.includes("owner:98000001") && visible.includes("job:18"),
    "the job tree posts its rendered nodes under the same owner prefix");
  assert.ok(included.includes("60003760:0") && included.includes("branch:60003760:1"),
    "checked asset nodes post as included");
  assert.ok(included.includes("installer:9007199254740993") && included.includes("job:18"),
    "checked job nodes post as included");
  assert.ok(!visible.includes("branch:60003760:2"), "a disabled node is never submitted as visible");
  assert.ok(!included.includes("branch:60003760:2"), "a disabled node is never submitted as included");
  assert.equal(body.visible_node, undefined, "no unprefixed per-owner field is posted");
  assert.equal(body.included_node, undefined);

  const unload = fireWindow(env, "beforeunload", {});
  assert.equal(unload.defaultPrevented, false, "the reader's own Save does not warn on unload");
});

test("reverting every change hides the warning without asking the server", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } }));
  tick(tree.cell.input, true);
  const stripe = env.doc.querySelector("[data-hangar-unsaved]");
  assert.equal(stripe.hidden, false);

  tick(tree.cell.input, false);
  assert.equal(stripe.hidden, true, "back at the server's state hides the warning");
  assert.equal(stripe.classList.contains("is-visible"), false);
  assert.equal(env.doc.submittedForms.length, 0);
  assert.equal(env.net.confirmCalls.length, 0);
});

test("Clear saved stages a clear for the single Save, and a selection edit cancels it", function () {
  const tree = stockTree({ checked: ["branch:60003760:1"] });
  const sh = scope({
    rows: tree.rows, clear: true, clearMessage: "Clear saved hangars?",
    meta: { kind: "character", id: "42", source: "assets", revision: "7" },
  });
  const env = install(ownerDetails(sh));

  env.net.confirmAnswer = false;
  press(sh.clear);
  assert.equal(env.net.confirmCalls.length, 1, "staging a clear asks first");
  assert.equal(env.net.confirmCalls[0], "Clear saved hangars?");
  assert.equal(sh.clear.getAttribute("aria-pressed"), "false", "declining leaves the clear unstaged");
  assert.equal(env.doc.querySelector("[data-hangar-unsaved]"), null);

  env.net.confirmAnswer = true;
  press(sh.clear);
  assert.equal(sh.clear.getAttribute("aria-pressed"), "true");
  let stripe = env.doc.querySelector("[data-hangar-unsaved]");
  assert.ok(stripe && stripe.hidden === false, "the clear shows as unsaved");

  press(sh.clear);
  assert.equal(sh.clear.getAttribute("aria-pressed"), "false", "clicking again unstages the clear");
  assert.equal(stripe.hidden, true);

  press(sh.clear);
  press(stripe.querySelector("[data-hangar-unsaved-save]"));
  assert.equal(env.doc.submittedForms.length, 1);
  const body = batchPosted(env.doc.submittedForms[0]);
  assert.deepEqual(body["character.42.assets"], ["1"]);
  assert.deepEqual(body["character.42.clear_assets"], ["1"]);
  assert.equal(body["character.42.visible_node"], undefined, "clear takes precedence over selections");
  assert.equal(body["character.42.included_node"], undefined);
  assert.equal(body["character.42.clear_jobs"], undefined);

  // A fresh page: Clear staged, then a checkbox edit cancels the clear and saves the selection.
  const tree2 = stockTree({ checked: ["branch:60003760:1"] });
  const sh2 = scope({
    rows: tree2.rows, clear: true, clearMessage: "Clear saved hangars?",
    meta: { kind: "character", id: "42", source: "assets", revision: "7" },
  });
  const env2 = install(ownerDetails(sh2));
  press(sh2.clear);
  assert.equal(sh2.clear.getAttribute("aria-pressed"), "true");
  tick(tree2.leaves[1].input, true);
  assert.equal(sh2.clear.getAttribute("aria-pressed"), "false", "editing a box cancels the staged clear");
  const stripe2 = env2.doc.querySelector("[data-hangar-unsaved]");
  assert.equal(stripe2.hidden, false);
  press(stripe2.querySelector("[data-hangar-unsaved-save]"));
  const body2 = batchPosted(env2.doc.submittedForms[0]);
  assert.equal(body2["character.42.clear_assets"], undefined);
  assert.deepEqual(body2["character.42.included_node"].sort(), ["branch:60003760:1", "branch:60003760:2"]);
});

test("Clear saved job sources stages clear_jobs with the jobs marker", function () {
  const sh = scope({
    rows: jobTree().rows, clear: true,
    meta: { kind: "corporation", id: "90000010", source: "jobs", revision: "9" },
  });
  const env = install(ownerDetails(sh));
  press(sh.clear);
  press(env.doc.querySelector("[data-hangar-unsaved-save]"));
  const body = batchPosted(env.doc.submittedForms[0]);
  assert.deepEqual(body["corporation.90000010.jobs"], ["1"]);
  assert.deepEqual(body["corporation.90000010.clear_jobs"], ["1"]);
  assert.equal(body["corporation.90000010.clear_assets"], undefined);
});

// --- unsaved navigation guard --------------------------------

test("internal navigation and browser Back ask before dropping unsaved selections", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } }));
  tick(tree.cell.input, true);

  const link = new El("a", { href: "/industry/pipelines/" });
  let clicks = 0;
  link.click = function () {
    clicks += 1;
    dispatch(link, "click", { button: 0 });
  };
  env.page.appendChild(link);

  env.net.confirmAnswer = false;
  const blocked = dispatch(link, "click", { button: 0 });
  assert.equal(blocked.defaultPrevented, true, "the shell navigation is stopped for the prompt");
  assert.equal(env.net.confirmCalls.length, 1);
  assert.equal(clicks, 0, "declining keeps the reader on the page with their edits");

  const hash = new El("a", { href: "#hangar-summary" });
  env.page.appendChild(hash);
  dispatch(hash, "click", { button: 0 });
  assert.equal(env.net.confirmCalls.length, 1, "a same-document hash jump is not leaving");

  env.net.confirmAnswer = true;
  dispatch(link, "click", { button: 0 });
  assert.equal(env.net.confirmCalls.length, 2, "confirming asks exactly once");
  assert.equal(clicks, 1, "the confirmed click proceeds");
  const unload = fireWindow(env, "beforeunload", {});
  assert.equal(unload.defaultPrevented, false, "after confirming, unload does not ask a second time");

  // Browser Back/Forward: swap.js listens to popstate, so the capture
  // guard must run first and restore the entry when the reader cancels.
  const hTree = stockTree();
  const historyEnv = install(scope({ rows: hTree.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } }));
  tick(hTree.cell.input, true);
  let swapRan = false;
  historyEnv.window.addEventListener("popstate", function () { swapRan = true; });
  const before = historyEnv.window.location.href;
  historyEnv.window.location.href = "https://eve.test/industry/pipelines/?job=1";
  historyEnv.net.confirmAnswer = false;
  const back = fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 1, "Back asks before swapping away");
  assert.equal(back.stopped, true, "Cancel stops the shell's popstate handler");
  assert.equal(swapRan, false);
  assert.equal(historyEnv.net.replaceStates.length, 1, "the cancelled history entry is restored");
  assert.equal(historyEnv.net.replaceStates[0].url, before);
  assert.equal(historyEnv.window.location.href, before, "the address is the page still on screen");

  historyEnv.window.location.href = "https://eve.test/industry/pipelines/?job=1";
  historyEnv.net.confirmAnswer = true;
  fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 2);
  assert.equal(swapRan, true, "confirming lets the shell swap the page");
  fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 2, "a confirmed leave does not prompt again");

  const hashTree = stockTree();
  const hashEnv = install(scope({ rows: hashTree.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } }));
  tick(hashTree.cell.input, true);
  hashEnv.window.location.href = "https://eve.test/industry/hangars/#hangar-summary";
  fireWindow(hashEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(hashEnv.net.confirmCalls.length, 0, "a same-document hash history move does not prompt");
});

test("external unload warns only while selections are unsaved", function () {
  const tree = stockTree();
  const env = install(scope({ rows: tree.rows, meta: { kind: "character", id: "42", source: "assets", revision: "7" } }));
  assert.equal(fireWindow(env, "beforeunload", {}).defaultPrevented, false, "a clean page unloads quietly");
  tick(tree.cell.input, true);
  const unload = fireWindow(env, "beforeunload", {});
  assert.equal(unload.defaultPrevented, true);
  assert.equal(unload.returnValue, "", "the browser's own unload prompt is armed");
  tick(tree.cell.input, false);
  assert.equal(fireWindow(env, "beforeunload", {}).defaultPrevented, false, "reverting clears the unload prompt");
});

// --- template shape ------------------------------------------

test("the template folds owners with native details and keeps per-scope saving without JavaScript", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipeline_hangars.html"), "utf8");
  assert.ok(template.includes('<details class="l-panel hangar-owner" data-hangar-owner>'),
    "each owner section is a native details element");
  assert.ok(template.includes('<summary class="hangar-owner-summary">'),
    "each owner section carries a summary heading");
  assert.doesNotMatch(template, /<details[^>]*data-hangar-owner[^>]*\bopen\b/,
    "owners start collapsed; search opens matching ones");
  assert.ok(template.includes('<button class="btn hangar-nojs">Save '),
    "the per-scope Save buttons stay in the form for no-JS use");
  assert.ok(template.includes('name="clear" value="1"'),
    "the per-scope Clear buttons stay in the form for no-JS use");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipeline_hangars.css"), "utf8");
  assert.ok(css.includes("html.js .hangar-nojs { display: none; }"),
    "the script hides the per-scope Save buttons in favour of the one popup");
});
