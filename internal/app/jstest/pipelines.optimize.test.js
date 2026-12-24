// Tests for the Pipelines job header Optimize action and its preview /
// apply dialog in ../static/pipelines.js: form posts, loading and error
// states, missing pricing warnings, exact vs best-found wording, change
// rows, cancel, duplicate-apply protection and the post-apply refresh.
"use strict";
const fs = require("node:fs");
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
    this.name = "";
    this.hidden = false;
    this.style = {};
    this._text = "";
    this._listeners = {};
    this.type = "";
    this.value = "";
    this.disabled = false;
    this.checked = false;
    this.focused = false;
    this.isConnected = true;
    this.classList = {
      add: (c) => {
        if (String(this.className).split(/\s+/).indexOf(c) < 0) {
          this.className = (this.className + " " + c).trim();
        }
      },
      remove: (c) => {
        this.className = String(this.className).split(/\s+/).filter((x) => x && x !== c).join(" ");
      },
      contains: (c) => String(this.className).split(/\s+/).indexOf(c) >= 0,
    };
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
    for (const child of this.children) child.parentNode = null;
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
    if (k === "name") return this.name || null;
    return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null;
  }
  hasAttribute(k) {
    if (k === "class") return this.className !== "";
    if (k === "id") return this.id !== "";
    return Object.prototype.hasOwnProperty.call(this.attrs, k);
  }
  removeAttribute(k) {
    delete this.attrs[k];
    if (k === "hidden") this.hidden = false;
    if (k === "disabled") this.disabled = false;
    if (k === "class") this.className = "";
    if (k === "id") this.id = "";
  }
  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }
  append(...nodes) { for (const node of nodes) this.appendChild(node); }
  removeChild(child) {
    const i = this.children.indexOf(child);
    if (i >= 0) this.children.splice(i, 1);
    child.parentNode = null;
    return child;
  }
  replaceChildren(...nodes) {
    for (const child of this.children) child.parentNode = null;
    this.children = [];
    this._text = "";
    for (const node of nodes) this.appendChild(node);
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  replaceWith(node) {
    if (!this.parentNode) return;
    const parent = this.parentNode;
    const at = parent.children.indexOf(this);
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = parent;
    parent.children.splice(at, 1, node);
    this.parentNode = null;
  }
  contains(node) {
    for (let n = node; n; n = n.parentNode) if (n === this) return true;
    return false;
  }
  matches(selector) {
    return String(selector).split(",").some((part) => this._matchOne(part.trim()));
  }
  _matchOne(part) {
    const tag = part.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tag && this.tagName !== tag[1].toUpperCase()) return false;
    for (const cls of part.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
      if (String(this.className).split(/\s+/).indexOf(cls[1]) < 0) return false;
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
    for (let n = this; n && n.tagName; n = n.parentNode) {
      if (n.matches && n.matches(selector)) return n;
    }
    return null;
  }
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
    this.body.parentNode = this.documentElement;
    this.activeElement = null;
    this.dispatched = [];
  }
  addEventListener(type, fn) {
    (this._listeners[type] = this._listeners[type] || []).push({ fn });
  }
  dispatchEvent(event) {
    this.dispatched.push(event.type);
    for (const entry of this._listeners[event.type] || []) entry.fn(event);
    return true;
  }
  createElement(tag) { return new Node(tag, this); }
  querySelector(selector) { return this.documentElement.querySelector(selector); }
  querySelectorAll(selector) { return this.documentElement.querySelectorAll(selector); }
  fire(type, event) {
    const ev = Object.assign({
      type,
      target: null,
      submitter: null,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
    }, event || {});
    for (const entry of this._listeners[type] || []) entry.fn(ev);
    return ev;
  }
}

class StubFormData {
  constructor(form) {
    this.pairs = [];
    if (!form) return;
    for (const control of form.querySelectorAll("input, select, textarea")) {
      if (!control.name || control.disabled) continue;
      if (control.type === "checkbox" && !control.checked) continue;
      this.pairs.push([control.name, control.value]);
    }
  }
  get(name) {
    const hit = this.pairs.find((pair) => pair[0] === name);
    return hit ? hit[1] : null;
  }
  set(name, value) {
    const hit = this.pairs.find((pair) => pair[0] === name);
    if (hit) hit[1] = String(value);
    else this.pairs.push([name, String(value)]);
  }
  append(name, value) { this.pairs.push([String(name), String(value)]); }
  [Symbol.iterator]() { return this.pairs[Symbol.iterator](); }
}

function field(name, value, attrs) {
  const input = new Node("input", null);
  input.setAttribute("type", (attrs && attrs.type) || "hidden");
  input.setAttribute("name", name);
  input.setAttribute("value", value === undefined ? "" : String(value));
  input.value = value === undefined ? "" : String(value);
  Object.keys(attrs || {}).forEach((key) => {
    if (key === "type") return;
    input.setAttribute(key, attrs[key]);
  });
  return input;
}

function button(attrs, text) {
  const el = new Node("button", null);
  el.setAttribute("type", "button");
  Object.keys(attrs || {}).forEach((key) => el.setAttribute(key, attrs[key]));
  if (el.type === "submit" && !el.attrs.disabled) el.disabled = false;
  el.textContent = text || "";
  return el;
}

function optimizeDoc(opts) {
  opts = opts || {};
  const doc = new Doc();
  const page = new Node("div", null);
  page.className = "l-page pipeline-page";
  doc.body.appendChild(page);

  const header = new Node("section", null);
  header.setAttribute("class", "l-panel pipeline-job-header");
  header.setAttribute("data-pipeline-job-header", "");
  const previewForm = new Node("form", null);
  previewForm.setAttribute("method", "post");
  previewForm.setAttribute("action", "/industry/pipelines/optimize");
  previewForm.setAttribute("class", "pipeline-optimize-form");
  previewForm.setAttribute("data-pipeline-optimize-form", "");
  previewForm.append(
    field("job", opts.job || "7"),
    field("revision", opts.revision || "42"),
    field("action", "preview")
  );
  const openButton = button({ type: "submit", class: "btn btn-quiet pipeline-optimize-btn", "data-pipeline-optimize-open": "" }, "Optimize");
  previewForm.appendChild(openButton);
  header.appendChild(previewForm);
  page.appendChild(header);

  const dialog = new Node("div", null);
  dialog.setAttribute("class", "modal-backdrop");
  dialog.setAttribute("id", "pipeline-optimize-modal");
  dialog.setAttribute("data-pipeline-optimize-dialog", "");
  dialog.hidden = true;
  const modal = new Node("div", null);
  modal.setAttribute("class", "modal pipeline-optimize-modal");
  modal.setAttribute("role", "dialog");
  modal.setAttribute("aria-modal", "true");
  const head = new Node("div", null);
  head.setAttribute("class", "modal-head");
  const title = new Node("h2", null);
  title.textContent = "Optimize Fleet hulls";
  const close = button({ class: "modal-close", "data-pipeline-optimize-close": "", "aria-label": "Close" }, "×");
  head.append(title, close);
  const applyForm = new Node("form", null);
  applyForm.setAttribute("method", "post");
  applyForm.setAttribute("action", "/industry/pipelines/optimize");
  applyForm.setAttribute("class", "pipeline-optimize-apply");
  applyForm.setAttribute("data-pipeline-optimize-apply", "");
  applyForm.append(
    field("job", opts.job || "7"),
    field("revision", opts.revision || "42"),
    field("action", "apply"),
    field("token", "", { "data-pipeline-optimize-token": "" })
  );
  const progress = new Node("p", null);
  progress.setAttribute("data-pipeline-optimize-progress", "");
  progress.textContent = "Finding the best Make or Buy choices…";
  const error = new Node("p", null);
  error.setAttribute("data-pipeline-optimize-error", "");
  error.hidden = true;
  const warning = new Node("p", null);
  warning.setAttribute("data-pipeline-optimize-warning", "");
  warning.hidden = true;
  const figures = new Node("dl", null);
  figures.setAttribute("data-pipeline-optimize-figures", "");
  figures.hidden = true;
  const current = new Node("dd", null);
  current.setAttribute("data-pipeline-optimize-current", "");
  const optimized = new Node("dd", null);
  optimized.setAttribute("data-pipeline-optimize-optimized", "");
  const savings = new Node("dd", null);
  savings.setAttribute("data-pipeline-optimize-savings", "");
  figures.append(current, optimized, savings);
  const mode = new Node("p", null);
  mode.setAttribute("data-pipeline-optimize-mode", "");
  mode.hidden = true;
  const changesWrap = new Node("div", null);
  changesWrap.setAttribute("data-pipeline-optimize-changes-wrap", "");
  changesWrap.hidden = true;
  const table = new Node("table", null);
  const tbody = new Node("tbody", null);
  tbody.setAttribute("data-pipeline-optimize-changes", "");
  table.appendChild(tbody);
  changesWrap.appendChild(table);
  const empty = new Node("p", null);
  empty.setAttribute("data-pipeline-optimize-empty", "");
  empty.hidden = true;
  const actions = new Node("div", null);
  actions.setAttribute("class", "pipeline-optimize-actions");
  const cancel = button({ class: "btn btn-quiet", "data-pipeline-optimize-cancel": "" }, "Cancel");
  const apply = button({ type: "submit", class: "btn", "data-pipeline-optimize-apply-btn": "", disabled: "" }, "Apply changes");
  apply.disabled = true;
  actions.append(cancel, apply);
  applyForm.append(progress, error, warning, figures, mode, changesWrap, empty, actions);
  modal.append(head, applyForm);
  dialog.appendChild(modal);
  page.appendChild(dialog);

  return {
    doc, header, previewForm, openButton, dialog, close, applyForm, progress,
    error, warning, figures, current, optimized, savings, mode, changesWrap,
    tbody, empty, cancel, apply, title
  };
}

async function loadOptimizer(fixture, opts) {
  opts = opts || {};
  const net = { requests: [], confirmCalls: [], confirmAnswer: true };
  const location = { href: "https://eve.test/industry/pipelines/?job=7&view=plan", origin: "https://eve.test" };
  const win = {
    location,
    addEventListener() {},
    confirm(message) { net.confirmCalls.push(message); return !!net.confirmAnswer; },
    history: { replaceState() {}, pushState() {} },
  };
  global.document = fixture.doc;
  global.window = win;
  global.location = location;
  global.FormData = StubFormData;
  global.CustomEvent = function (type) { this.type = type; };
  global.DOMParser = class {
    parseFromString() { return opts.next || fixture.doc; }
  };
  global.fetch = function (url, init) {
    const request = { url: String(url), init: init || {}, resolve: null, reject: null };
    request.promise = new Promise((resolve, reject) => {
      request.resolve = resolve;
      request.reject = reject;
    });
    net.requests.push(request);
    return request.promise;
  };
  const script = require.resolve("../static/pipelines.js");
  delete require.cache[script];
  require(script);
  return net;
}

function flush() {
  return new Promise((resolve) => setImmediate(() => setImmediate(resolve)));
}

function jsonResponse(data, ok) {
  return {
    ok: ok !== false,
    redirected: false,
    status: ok === false ? 400 : 200,
    headers: { get(name) { return String(name).toLowerCase() === "content-type" ? "application/json" : null; } },
    json() { return Promise.resolve(data); },
    text() { return Promise.resolve(JSON.stringify(data)); },
  };
}

function htmlResponse(body) {
  return {
    ok: true,
    redirected: false,
    headers: { get(name) { return String(name).toLowerCase() === "content-type" ? "text/html" : null; } },
    text() { return Promise.resolve(body || "<html></html>"); },
  };
}

function bodyOf(request) {
  return new URLSearchParams(request.init.body.toString());
}

test("the template renders the job-header Optimize form and accessible preview dialog", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  for (const needle of [
    'data-pipeline-optimize-form action="/industry/pipelines/optimize"',
    'name="job" value="{{.Selected.ID}}"',
    "data-pipeline-optimize-dialog",
    'role="dialog" aria-modal="true" aria-labelledby="pipeline-optimize-title"',
    "data-pipeline-optimize-token",
    "data-pipeline-optimize-apply",
    "data-pipeline-optimize-cancel",
    "data-pipeline-optimize-close",
    "data-pipeline-optimize-progress",
    "data-pipeline-optimize-warning",
    "data-pipeline-optimize-error",
    "data-pipeline-optimize-figures",
    "data-pipeline-optimize-changes",
  ]) {
    assert.ok(template.includes(needle), "template includes " + needle);
  }
  assert.ok(template.includes('value="preview"'), "preview form posts action=preview");
  assert.ok(template.includes('value="apply"'), "apply form posts action=apply");
  assert.ok(css.includes(".pipeline-optimize-modal"), "the modal has its own styles");
  assert.ok(css.includes("@media (max-width: 480px)"), "the dialog and figures adapt to narrow screens");
  assert.ok(css.includes(".pipeline-optimize-changes-wrap { overflow: auto;"), "long change tables scroll inside the dialog");
});

test("Optimize posts a preview, shows progress, best-found figures, missing pricing and changes, then Apply refreshes", async function () {
  const fixture = optimizeDoc();
  const net = await loadOptimizer(fixture);
  fixture.doc.fire("submit", { target: fixture.previewForm, submitter: fixture.openButton });
  assert.equal(net.requests.length, 1);
  assert.equal(net.requests[0].url, "/industry/pipelines/optimize");
  assert.equal(net.requests[0].init.method, "POST");
  assert.ok(net.requests[0].init.signal, "preview carries an AbortSignal for early cancel");
  const previewBody = bodyOf(net.requests[0]);
  assert.equal(previewBody.get("job"), "7");
  assert.equal(previewBody.get("revision"), "42");
  assert.equal(previewBody.get("action"), "preview");
  assert.equal(fixture.dialog.hidden, false, "the dialog opens while the preview loads");
  assert.equal(fixture.progress.textContent, "Finding the best Make or Buy choices…");
  assert.equal(fixture.apply.disabled, true, "Apply waits for a preview token");

  net.requests[0].resolve(jsonResponse({
    current: "1,000.00 ISK",
    optimized: "800.00 ISK",
    savings: "200.00 ISK",
    exact: false,
    warning: "Missing pricing for Tritanium; used stored estimates.",
    token: "tok-1",
    error: "",
    changes: [
      { name: "Rifter", from: "Buy", to: "Make" },
      { name: "Tritanium", from: "Make", to: "Buy" },
    ],
  }));
  await flush();
  assert.equal(fixture.progress.hidden, true, "progress goes away once the answer arrives");
  assert.equal(fixture.current.textContent, "1,000.00 ISK");
  assert.equal(fixture.optimized.textContent, "800.00 ISK");
  assert.equal(fixture.savings.textContent, "200.00 ISK");
  assert.equal(fixture.figures.hidden, false);
  assert.match(fixture.mode.textContent, /Best found/);
  assert.equal(fixture.warning.hidden, false);
  assert.match(fixture.warning.textContent, /Missing pricing/);
  assert.equal(fixture.error.hidden, true);
  assert.equal(fixture.changesWrap.hidden, false);
  const rows = fixture.tbody.querySelectorAll("tr");
  assert.equal(rows.length, 2);
  assert.equal(rows[0].querySelectorAll("td")[0].textContent, "Rifter");
  assert.equal(rows[0].querySelectorAll("td")[1].textContent, "Buy");
  assert.equal(rows[0].querySelectorAll("td")[2].textContent, "Make");
  assert.equal(rows[1].querySelectorAll("td")[0].textContent, "Tritanium");
  assert.equal(fixture.empty.hidden, true);
  assert.equal(fixture.apply.disabled, false, "a token enables Apply");
  assert.equal(fixture.dialog.querySelector("[data-pipeline-optimize-token]").value, "tok-1");

  fixture.doc.fire("submit", { target: fixture.applyForm, submitter: fixture.apply });
  assert.equal(net.requests.length, 2);
  assert.equal(net.requests[1].init.method, "POST");
  assert.equal(net.requests[1].init.signal, undefined, "an in-flight apply is not abortable");
  const applyBody = bodyOf(net.requests[1]);
  assert.equal(applyBody.get("job"), "7");
  assert.equal(applyBody.get("revision"), "42");
  assert.equal(applyBody.get("action"), "apply");
  assert.equal(applyBody.get("token"), "tok-1");
  assert.equal(fixture.progress.textContent, "Applying changes…");
  assert.equal(fixture.cancel.disabled, true, "Cancel waits while applying");
  // A second submit while applying is ignored, not posted twice.
  fixture.doc.fire("submit", { target: fixture.applyForm, submitter: fixture.apply });
  assert.equal(net.requests.length, 2);

  const next = new Doc();
  const nextHeader = new Node("section", null);
  nextHeader.setAttribute("data-pipeline-job-header", "");
  const nextForm = new Node("form", null);
  nextForm.setAttribute("data-pipeline-optimize-form", "");
  nextForm.append(field("job", "7"), field("revision", "43"), field("action", "preview"));
  nextHeader.appendChild(nextForm);
  next.body.appendChild(nextHeader);
  global.DOMParser = class {
    parseFromString() { return next; }
  };
  net.requests[1].resolve(jsonResponse({ ok: true }));
  await flush();
  assert.equal(fixture.dialog.hidden, true, "the dialog closes on success");
  assert.equal(net.requests.length, 3, "success reads the page back instead of reloading");
  assert.equal(net.requests[2].url, "https://eve.test/industry/pipelines/?job=7&view=plan");
  assert.equal(net.requests[2].init.method, undefined, "the read-back is a GET");
  net.requests[2].resolve(htmlResponse("<html></html>"));
  await flush();
  const refreshedForm = fixture.doc.querySelector("[data-pipeline-optimize-form]");
  assert.equal(refreshedForm.querySelector('input[name="revision"]').value, "43",
    "the refreshed header carries the new revision");
  assert.ok(fixture.doc.dispatched.includes("evesynapse:content-mutated"),
    "the apply tells the shell to drop cached pages");
  assert.equal(fixture.dialog.querySelector('input[name="revision"]').value, "43",
    "the hidden apply form follows the refreshed revision too");
  // A later preview from the refreshed header uses the new revision,
  // not the revision the page was first rendered with.
  fixture.doc.fire("submit", { target: refreshedForm, submitter: refreshedForm.querySelector("[data-pipeline-optimize-open]") });
  assert.equal(net.requests.length, 4);
  assert.equal(bodyOf(net.requests[3]).get("revision"), "43");
  assert.equal(bodyOf(net.requests[3]).get("action"), "preview");
});

test("exact previews say Exact result and no changes disables nothing when a token exists", async function () {
  const fixture = optimizeDoc();
  const net = await loadOptimizer(fixture);
  fixture.doc.fire("submit", { target: fixture.previewForm, submitter: fixture.openButton });
  net.requests[0].resolve(jsonResponse({
    current: "10 ISK", optimized: "10 ISK", savings: "0 ISK", exact: true,
    changes: [], token: "tok-exact", warning: "", error: "",
  }));
  await flush();
  assert.equal(fixture.mode.textContent, "Exact result");
  assert.equal(fixture.mode.hidden, false);
  assert.equal(fixture.changesWrap.hidden, true);
  assert.equal(fixture.empty.hidden, false);
  assert.equal(fixture.apply.disabled, false);
});

test("an optimizer error shows the message and keeps Apply disabled", async function () {
  const fixture = optimizeDoc();
  const net = await loadOptimizer(fixture);
  fixture.doc.fire("submit", { target: fixture.previewForm, submitter: fixture.openButton });
  net.requests[0].resolve(jsonResponse({ error: "The job changed. Reload and try again." }));
  await flush();
  assert.equal(fixture.error.hidden, false);
  assert.match(fixture.error.textContent, /The job changed/);
  assert.equal(fixture.figures.hidden, true);
  assert.equal(fixture.apply.disabled, true);
  assert.equal(fixture.progress.hidden, true);
});

test("Cancel closes the dialog, restores focus and ignores a late preview answer", async function () {
  const fixture = optimizeDoc();
  const net = await loadOptimizer(fixture);
  fixture.doc.fire("submit", { target: fixture.previewForm, submitter: fixture.openButton });
  assert.equal(fixture.close.focused, true, "focus moves into the dialog first");
  fixture.doc.fire("click", { target: fixture.cancel });
  assert.equal(fixture.dialog.hidden, true);
  assert.ok(net.requests[0].init.signal && net.requests[0].init.signal.aborted === true,
    "Cancel aborts the pending preview search");
  assert.equal(fixture.openButton.focused, true, "focus returns to the Optimize button");
  net.requests[0].resolve(jsonResponse({
    current: "10 ISK", optimized: "5 ISK", savings: "5 ISK", exact: true,
    changes: [{ name: "Rifter", from: "Buy", to: "Make" }], token: "late", error: "",
  }));
  await flush();
  assert.equal(fixture.dialog.hidden, true, "a closed dialog stays closed");
  assert.equal(net.requests.length, 1, "closing does not post Apply");
});

test("Escape closes the preview dialog and a refused Apply error stays in the dialog", async function () {
  const fixture = optimizeDoc();
  const net = await loadOptimizer(fixture);
  fixture.doc.fire("submit", { target: fixture.previewForm, submitter: fixture.openButton });
  net.requests[0].resolve(jsonResponse({
    current: "10 ISK", optimized: "5 ISK", savings: "5 ISK", exact: true,
    changes: [{ name: "Rifter", from: "Buy", to: "Make" }], token: "tok-1", error: "",
  }));
  await flush();
  fixture.doc.fire("submit", { target: fixture.applyForm, submitter: fixture.apply });
  net.requests[1].resolve(jsonResponse({ error: "Preview expired." }, false));
  await flush();
  assert.equal(fixture.dialog.hidden, false);
  assert.equal(fixture.error.hidden, false);
  assert.match(fixture.error.textContent, /Preview expired/);
  assert.equal(fixture.cancel.disabled, false);
  assert.equal(fixture.apply.disabled, false, "a token can be retried or cancelled");
  const ev = fixture.doc.fire("keydown", { key: "Escape" });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(fixture.dialog.hidden, true);
});
