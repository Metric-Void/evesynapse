// Tests for the Plan product ingredients tooltip appended to
// ../static/pipelines.js: hover, keyboard focus, touch tap, dismissal,
// viewport clamping and AJAX replacements.
"use strict";
const path = require("node:path");
const test = require("node:test");
const assert = require("node:assert/strict");

class Node {
  constructor(tag, doc) {
    this.tagName = String(tag || "div").toUpperCase();
    this.ownerDocument = doc;
    this.attrs = {};
    this.children = [];
    this.parentNode = null;
    this.className = "";
    this.id = "";
    this.hidden = false;
    this.style = {};
    this._text = "";
    this._listeners = {};
    this.type = "";
    this.value = "";
    this.disabled = false;
    this.isConnected = true;
    this.rect = { left: 100, top: 100, right: 130, bottom: 128, width: 30, height: 28 };
    this.width = 0;
    this.height = 0;
    this.focused = false;
  }
  get firstChild() { return this.children[0] || null; }
  get childNodes() { return this.children; }
  get textContent() {
    let out = this._text;
    for (const child of this.children) out += child.textContent;
    return out;
  }
  set textContent(v) {
    this._text = String(v === null || v === undefined ? "" : v);
    this.children = [];
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === "id") this.id = String(v);
    if (k === "class") this.className = String(v);
    if (k === "hidden") this.hidden = true;
    if (k === "value") this.value = String(v);
    if (k === "type") this.type = String(v);
    if (k === "name") this.name = String(v);
    if (k === "disabled") this.disabled = true;
  }
  getAttribute(k) {
    if (k === "id") return this.id || null;
    if (k === "class") return this.className || null;
    return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null;
  }
  hasAttribute(k) {
    if (k === "class") return this.className !== "";
    return Object.prototype.hasOwnProperty.call(this.attrs, k);
  }
  removeAttribute(k) {
    delete this.attrs[k];
    if (k === "class") this.className = "";
    if (k === "id") this.id = "";
    if (k === "hidden") this.hidden = false;
  }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    child.isConnected = this.isConnected;
    this.children.push(child);
    return child;
  }
  removeChild(child) {
    const i = this.children.indexOf(child);
    if (i >= 0) this.children.splice(i, 1);
    child.parentNode = null;
    child.isConnected = false;
    return child;
  }
  contains(node) {
    for (let n = node; n; n = n.parentNode) if (n === this) return true;
    return false;
  }
  cloneNode(deep) {
    const copy = new Node(this.tagName, this.ownerDocument);
    copy.attrs = Object.assign({}, this.attrs);
    copy.className = this.className;
    copy.id = this.id;
    copy.hidden = this.hidden;
    copy.type = this.type;
    copy.value = this.value;
    copy.disabled = this.disabled;
    copy._text = this._text;
    copy.rect = Object.assign({}, this.rect);
    copy.width = this.width;
    copy.height = this.height;
    if (deep) for (const child of this.children) copy.appendChild(child.cloneNode(true));
    return copy;
  }
  reset() {
    const walk = (node) => {
      for (const child of node.children) {
        if (child.tagName === "INPUT") {
          child.value = Object.prototype.hasOwnProperty.call(child.attrs, "value") ? child.attrs.value : "";
        }
        walk(child);
      }
    };
    walk(this);
  }
  matches(selector) {
    return String(selector).split(",").some(function (part) { return this._matchOne(part.trim()); }, this);
  }
  _matchOne(part) {
    const tag = part.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tag && this.tagName !== tag[1].toUpperCase()) return false;
    for (const cls of part.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
      if (String(this.className || "").split(/\s+/).indexOf(cls[1]) < 0) return false;
    }
    for (const attr of part.matchAll(/\[([^\]=]+)(?:="([^"]*)")?\]/g)) {
      if (!this.hasAttribute(attr[1])) return false;
      if (attr[2] !== undefined && this.getAttribute(attr[1]) !== attr[2]) return false;
    }
    return true;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  querySelectorAll(selector) {
    const out = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (child.tagName && child.matches && child.matches(selector)) out.push(child);
        walk(child);
      }
    };
    walk(this);
    return out;
  }
  closest(selector) {
    for (let n = this; n && n.tagName; n = n.parentNode) if (n.matches(selector)) return n;
    return null;
  }
  getBoundingClientRect() { return Object.assign({}, this.rect); }
  focus() {
    if (this.ownerDocument) this.ownerDocument.activeElement = this;
    this.focused = true;
  }
}

class Doc {
  constructor() {
    this.readyState = "loading";
    this._listeners = {};
    this.documentElement = new Node("html", this);
    this.body = new Node("body", this);
    this.documentElement.appendChild(this.body);
    this.activeElement = null;
  }
  addEventListener(type, fn, capture) {
    (this._listeners[type] = this._listeners[type] || []).push({ fn, capture: !!capture });
  }
  createElement(tag) { return new Node(tag, this); }
  querySelector(selector) { return this.documentElement.querySelector(selector); }
  querySelectorAll(selector) { return this.documentElement.querySelectorAll(selector); }
  getElementById(id) {
    const walk = (node) => {
      if (node.id === id) return node;
      for (const child of node.children) {
        const found = walk(child);
        if (found) return found;
      }
      return null;
    };
    return walk(this.documentElement);
  }
  fire(type, event) {
    for (const entry of this._listeners[type] || []) entry.fn(event);
  }
}

function install() {
  const doc = new Doc();
  const winListeners = {};
  const observers = [];
  global.document = doc;
  global.window = {
    location: { href: "https://eve.test/industry/pipelines/?job=1&view=plan", origin: "https://eve.test" },
    innerWidth: 1000,
    innerHeight: 600,
    addEventListener(type, fn) { (winListeners[type] = winListeners[type] || []).push(fn); },
  };
  global.location = global.window.location;
  global.MutationObserver = class {
    constructor(fn) { this.fn = fn; observers.push(this); }
    observe() {}
  };

  const script = require.resolve("../static/pipelines.js");
  delete require.cache[script];
  require(script);

  const trigger = new Node("button", doc);
  trigger.setAttribute("data-pipeline-plan-tip-trigger", "");
  trigger.setAttribute("aria-describedby", "pipeline-plan-tip-key");
  const source = new Node("span", doc);
  source.setAttribute("id", "pipeline-plan-tip-key");
  source.setAttribute("class", "pipeline-plan-tip-content");
  source.hidden = true;
  const title = new Node("strong", doc);
  title.className = "pipeline-plan-tip-title";
  title.textContent = "Module";
  const list = new Node("ul", doc);
  list.className = "pipeline-step-inputs pipeline-plan-tip-inputs";
  const item = new Node("li", doc);
  item.textContent = "Tritanium 100 left 40";
  list.appendChild(item);
  const blockers = new Node("ul", doc);
  blockers.className = "pipeline-line-blockers";
  const blocker = new Node("li", doc);
  blocker.textContent = "Tritanium: buy 40";
  blockers.appendChild(blocker);
  source.appendChild(title);
  source.appendChild(list);
  source.appendChild(blockers);
  const row = new Node("tr", doc);
  const cell = new Node("td", doc);
  cell.appendChild(trigger);
  cell.appendChild(source);
  row.appendChild(cell);
  doc.body.appendChild(row);

  function event(type, props) {
    return Object.assign({ type: type, target: doc.body, relatedTarget: null, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } }, props || {});
  }
  function dispatchOn(target, type, props) {
    const ev = event(type, Object.assign({ target: target }, props || {}));
    doc.fire(type, ev);
    return ev;
  }
  function panel() { return doc.body.children.find(function (n) { return String(n.className).indexOf("pipeline-plan-tip") >= 0 && n.tagName === "DIV"; }); }

  return { doc, window: global.window, trigger, source, row, panel, dispatchOn, event, observers, winListeners };
}

test("focus opens the tooltip with the hidden inputs and blockers, clamped to the viewport", function () {
  const env = install();
  env.trigger.rect = { left: 900, top: 100, right: 930, bottom: 128, width: 30, height: 28 };
  env.doc.activeElement = env.trigger;
  env.dispatchOn(env.trigger, "focusin");
  const tip = env.panel();
  assert.ok(tip, "a fixed panel is appended to body");
  assert.equal(tip.hidden, false);
  assert.equal(tip.getAttribute("role"), "tooltip");
  assert.match(tip.textContent, /Tritanium 100 left 40/);
  assert.match(tip.textContent, /Tritanium: buy 40/);
  // A panel 300 wide near the right edge is pulled inside the viewport.
  tip.width = 300;
  tip.height = 200;
  tip.rect = { left: 0, top: 0, right: 300, bottom: 200, width: 300, height: 200 };
  env.dispatchOn(env.trigger, "focusin");
  assert.equal(tip.style.left, "692px");
  assert.equal(tip.style.top, "134px");
});

test("flipping above and Escape dismissal work for keyboard focus", function () {
  const env = install();
  env.trigger.rect = { left: 100, top: 520, right: 130, bottom: 548, width: 30, height: 28 };
  env.doc.activeElement = env.trigger;
  env.dispatchOn(env.trigger, "focusin");
  const tip = env.panel();
  tip.width = 300;
  tip.height = 200;
  tip.rect = { left: 0, top: 0, right: 300, bottom: 200, width: 300, height: 200 };
  env.dispatchOn(env.trigger, "focusin");
  assert.equal(tip.style.top, "314px", "panel flips above the trigger near the bottom edge");
  env.dispatchOn(env.trigger, "keydown", { key: "Escape" });
  assert.equal(tip.hidden, true, "Escape dismisses the tooltip");
  assert.equal(env.doc.activeElement, env.trigger, "focus stays on the trigger");
});

test("touch tap toggles the tooltip and outside tap dismisses it", function () {
  const env = install();
  env.dispatchOn(env.trigger, "pointerdown", { pointerType: "touch" });
  env.doc.activeElement = env.trigger;
  env.dispatchOn(env.trigger, "focusin", { target: env.trigger });
  const tip = env.panel();
  assert.ok(!tip || tip.hidden, "touch focus itself does not open the panel before the tap");
  env.dispatchOn(env.trigger, "click");
  assert.ok(env.panel() && env.panel().hidden === false);
  env.dispatchOn(env.trigger, "click");
  assert.equal(env.panel().hidden, true, "second tap closes");
  env.dispatchOn(env.trigger, "click");
  assert.equal(env.panel().hidden, false);
  env.dispatchOn(env.row, "pointerdown", { pointerType: "touch" });
  assert.equal(env.panel().hidden, true, "tapping elsewhere dismisses");
});

test("clicking a trigger inside a summary prevents the row toggle default while toggling the tooltip", function () {
  const env = install();
  const first = env.dispatchOn(env.trigger, "click");
  assert.equal(first.defaultPrevented, true, "the summary must not toggle while the tooltip opens");
  assert.equal(env.panel().hidden, false, "the shared tooltip opens");
  const second = env.dispatchOn(env.trigger, "click");
  assert.equal(second.defaultPrevented, true);
  assert.equal(env.panel().hidden, true, "a second tap closes the tooltip");
});

test("hover opens, scrolling closes, and a removed trigger closes via the observer", function () {
  const env = install();
  env.dispatchOn(env.trigger, "mouseover");
  assert.equal(env.panel().hidden, false);
  env.dispatchOn(env.row, "scroll");
  assert.equal(env.panel().hidden, true, "scrolling the table dismisses the panel");
  env.dispatchOn(env.trigger, "mouseover");
  assert.equal(env.panel().hidden, false);
  env.row.removeChild(env.trigger.parentNode);
  env.trigger.isConnected = false;
  for (const observer of env.observers) observer.fn();
  assert.equal(env.panel().hidden, true, "AJAX replacement closes the stale panel");
});

test("a replaced trigger in the new panel opens the same shared panel", function () {
  const env = install();
  env.dispatchOn(env.trigger, "mouseover");
  const tip = env.panel();
  const fresh = new Node("button", env.doc);
  fresh.setAttribute("data-pipeline-plan-tip-trigger", "");
  fresh.setAttribute("aria-describedby", "pipeline-plan-tip-key");
  env.dispatchOn(fresh, "click");
  assert.equal(env.panel(), tip, "one shared panel is reused across swaps");
  assert.equal(tip.hidden, false);
});

test("stock and ingredient triggers share one panel without leaking content", function () {
  const env = install();
  const stockTrigger = new Node("button", env.doc);
  stockTrigger.setAttribute("data-pipeline-plan-tip-trigger", "");
  stockTrigger.setAttribute("aria-describedby", "pipeline-plan-stock-tip-key");
  const stockSource = new Node("span", env.doc);
  stockSource.setAttribute("id", "pipeline-plan-stock-tip-key");
  stockSource.setAttribute("class", "pipeline-plan-tip-content");
  stockSource.hidden = true;
  const stockTitle = new Node("strong", env.doc);
  stockTitle.className = "pipeline-plan-tip-title";
  stockTitle.textContent = "Module stock";
  const heading = new Node("span", env.doc);
  heading.className = "pipeline-plan-stock-heading";
  heading.textContent = "Selected on-hand · 70";
  const location = new Node("li", env.doc);
  location.textContent = "Home Raitaru 70";
  const list = new Node("ul", env.doc);
  list.className = "pipeline-plan-stock-list";
  list.appendChild(location);
  stockSource.appendChild(stockTitle);
  stockSource.appendChild(heading);
  stockSource.appendChild(list);
  const stockRow = new Node("tr", env.doc);
  const stockCell = new Node("td", env.doc);
  stockCell.appendChild(stockTrigger);
  stockCell.appendChild(stockSource);
  stockRow.appendChild(stockCell);
  env.doc.body.appendChild(stockRow);

  env.dispatchOn(env.trigger, "mouseover");
  const tip = env.panel();
  assert.ok(tip && tip.hidden === false, "hover opens the shared panel");
  assert.match(tip.textContent, /Tritanium 100 left 40/);
  assert.doesNotMatch(tip.textContent, /Selected on-hand/);

  env.dispatchOn(stockTrigger, "mouseover");
  assert.equal(env.panel(), tip, "the same fixed panel is reused");
  assert.match(tip.textContent, /Selected on-hand · 70/);
  assert.match(tip.textContent, /Home Raitaru 70/);
  assert.doesNotMatch(tip.textContent, /Tritanium/);
  assert.doesNotMatch(tip.textContent, /buy 40/);

  env.dispatchOn(env.trigger, "focusin");
  assert.match(tip.textContent, /Tritanium 100 left 40/, "focusing the ingredient trigger swaps the content back");
  assert.doesNotMatch(tip.textContent, /Selected on-hand/);
  env.dispatchOn(stockTrigger, "focusin");
  assert.match(tip.textContent, /Selected on-hand · 70/, "focusing the stock trigger shows only stock");
  assert.doesNotMatch(tip.textContent, /Tritanium/);
});

test("a conversion-only product trigger opens its facts on hover, keyboard focus and touch without a disclosure", function () {
  const env = install();
  const trigger = new Node("button", env.doc);
  trigger.setAttribute("data-pipeline-plan-tip-trigger", "");
  trigger.setAttribute("aria-describedby", "pipeline-plan-tip-conversion-key");
  const source = new Node("span", env.doc);
  source.setAttribute("id", "pipeline-plan-tip-conversion-key");
  source.setAttribute("class", "pipeline-plan-tip-content");
  source.hidden = true;
  const title = new Node("strong", env.doc);
  title.className = "pipeline-plan-tip-title";
  title.textContent = "Unrefined Neo Mercurite";
  const facts = new Node("dl", env.doc);
  facts.className = "pipeline-conversion-facts";
  const fact = new Node("div", env.doc);
  fact.textContent = "Projected output 200 Neo Mercurite at 55% scrap efficiency";
  facts.appendChild(fact);
  source.appendChild(title);
  source.appendChild(facts);
  const row = new Node("div", env.doc);
  row.className = "conversion-only-row";
  row.appendChild(trigger);
  row.appendChild(source);
  env.doc.body.appendChild(row);

  env.dispatchOn(trigger, "mouseover");
  let tip = env.panel();
  assert.ok(tip && tip.hidden === false, "hover opens the conversion facts");
  assert.match(tip.textContent, /Projected output 200 Neo Mercurite at 55% scrap efficiency/);

  env.doc.activeElement = trigger;
  env.dispatchOn(trigger, "focusin");
  tip = env.panel();
  assert.equal(tip.hidden, false, "keyboard focus opens the conversion facts");
  assert.match(tip.textContent, /Projected output 200 Neo Mercurite/);
  env.dispatchOn(trigger, "keydown", { key: "Escape" });
  assert.equal(tip.hidden, true, "Escape closes the conversion tooltip");

  env.dispatchOn(row, "pointerdown", { pointerType: "touch" });
  env.dispatchOn(trigger, "click");
  tip = env.panel();
  assert.equal(tip.hidden, false, "touch tap opens the conversion facts");
  assert.match(tip.textContent, /Projected output 200 Neo Mercurite/);
  env.dispatchOn(trigger, "click");
  assert.equal(tip.hidden, true, "a second tap closes it");
});

function wait(ms) {
  return new Promise(function (resolve) { setTimeout(resolve, ms); });
}

function editorTrigger(env, opts) {
  opts = opts || {};
  const id = opts.id || "pipeline-plan-runs-tip-root:587";
  const trigger = new Node("button", env.doc);
  trigger.setAttribute("type", "button");
  trigger.setAttribute("data-pipeline-plan-tip-trigger", "");
  trigger.setAttribute("aria-describedby", id);
  const source = new Node("span", env.doc);
  source.setAttribute("id", id);
  source.setAttribute("class", "pipeline-plan-tip-content");
  source.hidden = true;
  const title = new Node("strong", env.doc);
  title.setAttribute("class", "pipeline-plan-tip-title");
  title.textContent = "Rifter";
  const form = new Node("form", env.doc);
  form.setAttribute("method", "post");
  form.setAttribute("class", "pipeline-plan-run-edit");
  form.setAttribute("data-pipeline-save", "");
  form.setAttribute("data-pipeline-run-edit", "");
  form.setAttribute("data-pipeline-form-key", "run-edit:root:587");
  form.setAttribute("action", "/industry/pipelines/?job=1&view=plan");
  const values = { product_id: "587", target_id: "0", runs_per_line: "4", me: "7", te: "11" };
  const inputs = {};
  ["product_id", "target_id", "runs_per_line", "me", "te"].forEach(function (name) {
    const input = new Node("input", env.doc);
    input.setAttribute("name", name);
    input.setAttribute("type", name === "product_id" || name === "target_id" ? "hidden" : "number");
    input.setAttribute("value", values[name]);
    input.value = values[name];
    form.appendChild(input);
    inputs[name] = input;
  });
  const save = new Node("button", env.doc);
  save.setAttribute("type", "submit");
  save.setAttribute("class", "btn");
  save.textContent = "Save";
  const reset = new Node("button", env.doc);
  reset.setAttribute("type", "submit");
  reset.setAttribute("class", "btn btn-quiet");
  reset.setAttribute("name", "reset");
  reset.setAttribute("value", "1");
  reset.textContent = "Reset";
  form.appendChild(save);
  form.appendChild(reset);
  source.appendChild(title);
  source.appendChild(form);
  const row = new Node("tr", env.doc);
  const cell = new Node("td", env.doc);
  cell.appendChild(trigger);
  cell.appendChild(source);
  row.appendChild(cell);
  env.doc.body.appendChild(row);
  return { trigger: trigger, source: source, form: form, inputs: inputs, save: save, reset: reset, row: row };
}

test("interactive Plan Runs popover moves one live form, survives pointer travel and focus, and dismisses cleanly", async function () {
  const env = install();
  const editor = editorTrigger(env);
  env.dispatchOn(editor.trigger, "mouseover");
  const tip = env.panel();
  assert.ok(tip && tip.hidden === false, "hover opens the shared popover");
  assert.equal(tip.getAttribute("role"), "dialog", "an interactive popover is a non-modal dialog");
  assert.equal(tip.getAttribute("aria-label"), "Rifter");
  assert.equal(editor.form.parentNode, tip.children.find(function (n) { return String(n.className).indexOf("pipeline-plan-tip-body") >= 0; }),
    "the form is moved into the fixed panel");
  assert.equal(editor.source.children.length, 0, "the hidden source no longer holds a second active form");
  assert.equal(env.doc.querySelectorAll('input[name="runs_per_line"]').length, 1, "there is one active runs input");

  env.dispatchOn(editor.trigger, "mouseout", { relatedTarget: editor.row });
  env.dispatchOn(tip, "mouseover");
  await wait(400);
  assert.equal(tip.hidden, false, "moving the pointer from the trigger into the panel keeps it open");

  env.doc.activeElement = editor.inputs.runs_per_line;
  env.dispatchOn(editor.inputs.runs_per_line, "focusin");
  env.dispatchOn(tip, "mouseout", { relatedTarget: editor.row });
  await wait(400);
  assert.equal(tip.hidden, false, "focus inside the form holds the popover open when the pointer leaves");
  assert.equal(env.doc.activeElement, editor.inputs.runs_per_line, "typing focus is not lost");

  env.dispatchOn(editor.inputs.runs_per_line, "keydown", { key: "Escape" });
  assert.equal(tip.hidden, true, "Escape dismisses the popover");
  assert.equal(env.doc.activeElement, editor.trigger, "focus returns to the Runs trigger");
  assert.equal(editor.form.parentNode, editor.source, "the form is returned to its hidden source");
  assert.equal(env.doc.querySelectorAll('input[name="runs_per_line"]').length, 1, "still one active runs input after close");
});

test("keyboard Tab enters the interactive popover and Shift+Tab returns to the trigger", function () {
  const env = install();
  const editor = editorTrigger(env);
  env.doc.activeElement = editor.trigger;
  env.dispatchOn(editor.trigger, "focusin");
  const tip = env.panel();
  assert.equal(tip.hidden, false);
  assert.equal(editor.trigger.getAttribute("aria-expanded"), "true", "the trigger advertises the open popover");
  const tab = env.dispatchOn(editor.trigger, "keydown", { key: "Tab", shiftKey: false });
  assert.equal(tab.defaultPrevented, true, "Tab is handled from the trigger");
  assert.equal(env.doc.activeElement.tagName, "BUTTON", "focus enters the popover's first control");
  assert.equal(env.doc.activeElement.className, "pipeline-plan-tip-close");
  const back = env.dispatchOn(env.doc.activeElement, "keydown", { key: "Tab", shiftKey: true });
  assert.equal(back.defaultPrevented, true);
  assert.equal(env.doc.activeElement, editor.trigger, "Shift+Tab returns to the trigger");
});

test("touch tap opens the interactive popover and an inside tap does not dismiss it", function () {
  const env = install();
  const editor = editorTrigger(env);
  env.dispatchOn(editor.trigger, "pointerdown", { pointerType: "touch" });
  env.doc.activeElement = editor.trigger;
  env.dispatchOn(editor.trigger, "focusin");
  assert.ok(!env.panel() || env.panel().hidden, "touch focus does not open before the tap");
  env.dispatchOn(editor.trigger, "click");
  const tip = env.panel();
  assert.ok(tip && tip.hidden === false, "tap opens the editor popover");
  assert.equal(tip.getAttribute("role"), "dialog");
  env.dispatchOn(editor.inputs.runs_per_line, "click");
  assert.equal(tip.hidden, false, "tapping a field inside the popover keeps it open");
  env.dispatchOn(editor.row, "pointerdown", { pointerType: "touch" });
  assert.equal(tip.hidden, true, "tapping outside dismisses it");
  assert.equal(editor.form.parentNode, editor.source, "the form returns to the source on dismissal");
});
