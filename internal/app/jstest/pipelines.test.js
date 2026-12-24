// Tests for the Pipelines page script in ../static/pipelines.js: the
// plan's manual progress and job note, the breakdown's make/buy and
// overrides, the target cards, and the filter boxes.
//
// The shipped script runs against a small DOM stub, the pattern the
// other suites here use; the fixture mirrors the markup
// templates/pipelines.html renders. Assertions are on what the reader
// sees and on what the form would post, never on the script's text.
"use strict";
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const assert = require("node:assert/strict");

function hasClass(el, cls) {
  return String(el.className || "").split(/\s+/).indexOf(cls) >= 0;
}

function camel(name) {
  return name.replace(/-([a-z])/g, function (_m, c) { return c.toUpperCase(); });
}

function kebab(name) {
  return String(name).replace(/[A-Z]/g, function (c) { return "-" + c.toLowerCase(); });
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
    this.readOnly = false;
    this.type = "";
    this.open = false;
    this.dispatched = [];
    this._listeners = {};
    const self = this;
    // dataset is a view of the data-* attributes, as it is in a browser:
    // script-built controls set it and are found by attribute selector.
    this.dataset = new Proxy({}, {
      get: function (_t, key) { return self.attrs["data-" + kebab(key)]; },
      set: function (_t, key, value) { self.attrs["data-" + kebab(key)] = String(value); return true; },
      has: function (_t, key) { return Object.prototype.hasOwnProperty.call(self.attrs, "data-" + kebab(key)); },
    });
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
    if (k.indexOf("data-") === 0) this.dataset[camel(k.slice(5))] = String(v);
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
  }
  replaceChildren(...nodes) {
    for (const child of this.children) child.parentNode = null;
    this.children = [];
    this._text = "";
    for (const node of nodes) this.appendChild(node);
  }
  get name() { return this.attrs.name || ""; }
  set name(v) { this.attrs.name = String(v); }
  // As in a browser: what the render put in the attribute, which a
  // later .value assignment does not change.
  get defaultValue() {
    return Object.prototype.hasOwnProperty.call(this.attrs, "value") ? this.attrs.value : "";
  }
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
  submit() { this.submitted = true; }
  getBoundingClientRect() { return this._rect || { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; }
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
  // Records what the script told the shell, and runs the listeners
  // swap.js-style code would have bound for it.
  dispatchEvent(event) {
    this.dispatched.push(event.type);
    for (const entry of (this._listeners && this._listeners[event.type]) || []) entry.fn(event);
    return true;
  }
  replaceWith(node) {
    if (!this.parentNode) return;
    const parent = this.parentNode;
    const at = parent.children.indexOf(this);
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = parent;
    parent.children.splice(at, 1, node);
    this.parentNode = null;
  }
  cloneNode(deep) {
    const copy = new El(this.tagName);
    copy.className = this.className;
    copy.id = this.id;
    copy.attrs = Object.assign({}, this.attrs);
    copy.hidden = this.hidden;
    copy.value = this.value;
    copy.checked = this.checked;
    copy.disabled = this.disabled;
    copy.readOnly = this.readOnly;
    copy.type = this.type;
    copy.open = this.open;
    copy._text = this._text;
    if (deep) for (const child of this.children) copy.appendChild(child.cloneNode(true));
    return copy;
  }
  addEventListener(type, fn, capture) {
    (this._listeners[type] = this._listeners[type] || []).push({ fn: fn, capture: !!capture });
  }
  matches(sel) {
    return String(sel).split(",").some(function (part) { return this._matchOne(part.trim()); }, this);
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
    this.createElement = function (tag) { return new El(tag); };
    this.createTextNode = function (text) { return new TextNode(text); };
  }
}

// A FormData over a stub form: every named control the form holds,
// unchecked boxes and disabled controls left out, as the browser's is.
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
    const hit = this.pairs.find(function (pair) { return pair[0] === name; });
    return hit ? hit[1] : null;
  }
  set(name, value) {
    const hit = this.pairs.find(function (pair) { return pair[0] === name; });
    if (hit) hit[1] = String(value);
    else this.pairs.push([name, String(value)]);
  }
  append(name, value) {
    this.pairs.push([String(name), String(value)]);
  }
  getAll(name) {
    return this.pairs.filter(function (pair) { return pair[0] === name; }).map(function (pair) { return pair[1]; });
  }
  [Symbol.iterator]() { return this.pairs[Symbol.iterator](); }
}

function dispatch(target, type, init) {
  const event = {
    type: type,
    target: target,
    submitter: null,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
  };
  Object.assign(event, init || {});
  const path = [];
  for (let cur = target; cur; cur = cur.parentNode) path.push(cur);
  for (const node of path.slice(1).reverse()) {
    for (const entry of (node._listeners && node._listeners[type]) || []) if (entry.capture) entry.fn(event);
  }
  for (const entry of (target._listeners && target._listeners[type]) || []) if (entry.capture) entry.fn(event);
  for (const entry of (target._listeners && target._listeners[type]) || []) if (!entry.capture) entry.fn(event);
  for (const node of path.slice(1)) {
    for (const entry of (node._listeners && node._listeners[type]) || []) if (!entry.capture) entry.fn(event);
  }
  return event;
}

function field(name, value, attrs) {
  const input = new El("input", Object.assign({ name: name, value: value === undefined ? "" : String(value) }, attrs || {}));
  input.name = name;
  return input;
}

function select(name, value, options) {
  const box = new El("select", { name: name });
  (options || [["", "Copied default"]]).forEach(function (entry) {
    const option = new El("option");
    option.value = String(entry[0]);
    option.textContent = entry[1];
    if (String(entry[0]) === String(value === undefined ? "" : value)) option.setAttribute("selected", "");
    if (entry[2] !== undefined && entry[2] !== null && entry[2] !== "") option.setAttribute("data-hull-id", String(entry[2]));
    if (entry[3] !== undefined && entry[3] !== null) {
      if (typeof entry[3] === "object") {
        Object.keys(entry[3]).forEach(function (key) { option.setAttribute(key, String(entry[3][key])); });
      } else {
        option.setAttribute("data-tooltip", String(entry[3]));
      }
    }
    box.appendChild(option);
  });
  box.value = String(value === undefined ? "" : value);
  return box;
}

function targetCard(opts) {
  opts = opts || {};
  const row = new El("fieldset", {
    class: "pipeline-target", "data-pipeline-target": "", "data-target-kind": opts.kind || "blueprint",
    "data-target-inventable": String(!!opts.inventable),
    "data-target-product": opts.product || "", "data-target-recipe": opts.recipe || "",
  });
  if (opts.id) row.setAttribute("id", "pipeline-target-" + opts.id);
  const legend = new El("legend");
  const icon = new El("img", { "data-target-icon": "" });
  icon.hidden = !opts.product;
  const name = new El("span", { "data-target-name": "" });
  name.textContent = opts.name || "Product";
  legend.append(icon, name);

  const id = field("target_id", opts.id || "");
  const runs = field("runs", opts.runs || "1", { type: "number", "data-target-runs": "" });
  const lines = field("lines", opts.lines || "1", { type: "number" });

  const meLabel = new El("label", { "data-target-efficiency": "" });
  meLabel.append(field("target_me", opts.me || "", { type: "number" }));
  const teLabel = new El("label", { "data-target-efficiency": "" });
  teLabel.append(field("target_te", opts.te || "", { type: "number" }));
  const fixedNote = new El("p", { class: "muted pipeline-target-fixed", "data-target-fixed": "" });
  fixedNote.hidden = true;

  const facilityLabel = new El("label");
  const facility = select("target_facility", opts.facility || "", [["", "Copied default"], ["0", "Automatic"], ["42", "Raitaru"]]);
  facilityLabel.appendChild(facility);
  const noSiteNote = new El("p", { class: "muted", "data-target-nofacility": "" });
  noSiteNote.hidden = true;
  const decryptorLabel = new El("label", { "data-target-decryptor": "" });
  decryptorLabel.hidden = !opts.inventable;
  const decryptor = select("target_decryptor", opts.decryptor || "", [["", "Copied default"], ["0", "No decryptor"], ["34201", "Accelerant"]]);
  decryptorLabel.appendChild(decryptor);
  const originLabel = new El("label", { "data-target-origin": "" });
  originLabel.hidden = !opts.inventable;
  const origin = new El("select", { name: "target_origin" });
  const copied = new El("option");
  copied.value = "";
  copied.textContent = "Copied default";
  origin.appendChild(copied);
  (opts.origins || [{ ID: "30752", Name: "Intact Relic", CanCopy: true }]).forEach(function (entry) {
    const option = new El("option");
    option.value = String(entry.ID);
    option.textContent = entry.Name;
    if (entry.CanCopy !== undefined) option.setAttribute("data-can-copy", String(entry.CanCopy));
    origin.appendChild(option);
  });
  origin.value = opts.origin || "";
  originLabel.appendChild(origin);

  const scienceLabel = new El("label", { "data-target-science": "" });
  scienceLabel.hidden = !opts.inventable;
  const science = select("target_science_mode", opts.scienceMode || "", [
    ["", "Automatic (invent when unambiguous)"],
    ["existing", "Already have copies"],
    ["invent", "Invent from input BPC runs or relic"],
    ["copy", "Copy the source original, then invent"],
  ]);
  scienceLabel.appendChild(science);
  const scienceNote = new El("p", { class: "muted pipeline-science-note", "data-target-science-note": "", hidden: "" });

  const tools = new El("div", { class: "pipeline-target-tools" });
  const moves = new El("span", { class: "pipeline-target-moves", "data-pipeline-moves": "", hidden: "" });
  const up = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-move": "up" });
  const down = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-move": "down" });
  moves.append(up, down);
  const remove = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-remove": "" });
  tools.append(moves, remove);

  const details = new El("details", { class: "pipeline-target-recipe" });
  const product = field("product_id", opts.product || "", { type: "number" });
  const kind = select("recipe_kind", opts.kind || "blueprint");
  const recipe = field("recipe_id", opts.recipe || "", { type: "number" });
  details.append(product, kind, recipe);

  row.append(legend, id, runs, lines, meLabel, teLabel, fixedNote, facilityLabel, noSiteNote,
    decryptorLabel, originLabel, scienceLabel, scienceNote, tools, details);
  return {
    row: row, product: product, recipe: recipe, id: id, runs: runs, meLabel: meLabel, teLabel: teLabel,
    fixedNote: fixedNote, facility: facility, facilityLabel: facilityLabel, noSiteNote: noSiteNote,
    kind: kind, decryptor: decryptor, decryptorLabel: decryptorLabel, originLabel: originLabel, origin: origin,
    scienceLabel: scienceLabel, science: science, scienceNote: scienceNote,
    up: up, down: down, remove: remove, details: details,
  };
}

// One compact target product card, as the header template renders it:
// visible runs, lines and small ME/TE overrides, hidden immutable recipe
// identity, the committed total beside the title, site and decryptor icon
// menus, conditional science choices and the remove control.
function cardArticle(opts) {
  opts = opts || {};
  const cardID = opts.id || "draft";
  const name = opts.name || "Product";
  const kind = opts.kind || "blueprint";
  const fixed = kind !== "blueprint";
  const attrs = {
    class: "pipeline-card", "data-pipeline-card": "",
    "data-pipeline-card-id": opts.id || "",
    "data-pipeline-card-product": opts.product || "",
    "data-pipeline-card-remainder": String(opts.remainder || 0),
    "data-target-kind": kind,
    "data-target-inventable": String(!!opts.inventable),
    "data-target-product": opts.product || "",
    "data-target-recipe": opts.recipe || "",
  };
  if (opts.id) attrs.id = "pipeline-target-" + opts.id;
  const card = new El("article", attrs);
  const targetId = field("target_id", opts.id || "");
  const product = field("product_id", opts.product || "", { type: "hidden", id: "pipeline-card-product-" + cardID });
  const recipeKind = field("recipe_kind", kind, { type: "hidden", id: "pipeline-card-kind-" + cardID });
  const recipe = field("recipe_id", opts.recipe || "", { type: "hidden", id: "pipeline-card-recipe-" + cardID });
  card.append(targetId, product, recipeKind, recipe);

  const header = new El("div", { class: "pipeline-card-head" });
  const heading = new El("div", { class: "pipeline-card-heading" });
  const title = new El("h4", { class: "pipeline-card-name", id: "pipeline-card-title-" + cardID });
  title.textContent = name;
  const total = new El("span", { class: "pipeline-card-total", "data-pipeline-card-total": "" });
  total.textContent = "(x" + (opts.total || "1") + ")";
  heading.append(title, total);
  if (kind !== "blueprint") {
    const pill = new El("span", { class: "pipeline-card-kind" });
    pill.textContent = kind === "reaction" ? "Reaction" : "Planetary";
    heading.appendChild(pill);
  }
  const actions = new El("span", { class: "pipeline-card-actions" });
  const remove = new El("button", { type: "button", class: "btn btn-quiet pipeline-card-remove", "data-pipeline-card-remove": "", "aria-label": "Remove " + name });
  header.append(heading, actions);

  const runs = field("runs", opts.runs || "1", { type: "number", id: "pipeline-card-runs-" + cardID, "data-pipeline-card-runs": "" });
  const lines = field("lines", opts.lines || "1", { type: "number", id: "pipeline-card-lines-" + cardID, "data-pipeline-card-lines": "" });
  const meInput = field("target_me", fixed ? "" : (opts.me || ""), {
    type: "number", id: "pipeline-card-me-" + cardID,
    placeholder: opts.mePlaceholder || "—", "aria-label": "Material efficiency override for " + name,
  });
  const teInput = field("target_te", fixed ? "" : (opts.te || ""), {
    type: "number", id: "pipeline-card-te-" + cardID,
    placeholder: opts.tePlaceholder || "—", "aria-label": "Time efficiency override for " + name,
  });
  const meLabel = new El("label", { class: "pipeline-card-field pipeline-card-field-compact", "data-target-efficiency": "", for: "pipeline-card-me-" + cardID });
  meLabel.hidden = fixed;
  meLabel.append(new TextNode("ME %"), meInput);
  const teLabel = new El("label", { class: "pipeline-card-field pipeline-card-field-compact", "data-target-efficiency": "", for: "pipeline-card-te-" + cardID });
  teLabel.hidden = fixed;
  teLabel.append(new TextNode("TE %"), teInput);
  const fields = new El("div", { class: "pipeline-card-fields" });
  fields.append(runs, lines, meLabel, teLabel);
  const siteMenu = new El("label", {
    class: "pipeline-card-menu", "data-pipeline-card-menu": "site",
    title: opts.siteTooltip || opts.siteText || "Copied default",
  });
  if (kind === "planetary") siteMenu.hidden = true;
  const siteIcon = new El("span", { class: "pipeline-card-menu-icon", "data-pipeline-card-menu-icon": "" });
  const siteImg = new El("img", { "data-pipeline-card-menu-img": "" });
  if (Number(opts.hullID) > 0) {
    siteImg.setAttribute("src", "https://images.evetech.net/types/" + opts.hullID + "/icon?size=32");
    siteImg.hidden = false;
  } else {
    siteImg.hidden = true;
  }
  const siteFallback = new El("svg", { class: "pipeline-card-menu-fallback", "data-pipeline-card-menu-fallback": "" });
  siteFallback.hidden = Number(opts.hullID) > 0;
  siteIcon.append(siteImg, siteFallback);
  const siteOptions = opts.siteOptions || [["", "Copied default"], ["0", "Automatic"], ["42", "Raitaru", 35825], ["43", "Azbel", 35826], ["44", "Unknown Site"]];
  const facility = select("target_facility", opts.facility === undefined ? "" : opts.facility, siteOptions);
  facility.setAttribute("id", "pipeline-card-facility-" + cardID);
  facility.setAttribute("data-pipeline-card-menu-select", "");
  facility.setAttribute("data-copied-icon", String(opts.hullID || 0));
  facility.setAttribute("data-initial-value", opts.facility === undefined ? "" : String(opts.facility));
  facility.setAttribute("data-resolved-name", opts.siteResolvedName || "");
  facility.setAttribute("data-resolved-tooltip", opts.siteResolvedTooltip || "");
  facility.setAttribute("data-pipeline-card-menu-label", "Production site for " + name);
  facility.setAttribute("title", opts.siteTooltip || opts.siteText || "Copied default");
  siteMenu.append(siteIcon, facility);

  const decryptorMenu = new El("label", {
    class: "pipeline-card-menu", "data-pipeline-card-menu": "decryptor", "data-target-decryptor": "",
    title: opts.decryptorTooltip || opts.decryptorText || "Copied default",
  });
  if (!opts.inventable) decryptorMenu.hidden = true;
  const decryptorIcon = new El("span", { class: "pipeline-card-menu-icon", "data-pipeline-card-menu-icon": "" });
  const decryptorImg = new El("img", { "data-pipeline-card-menu-img": "" });
  if (Number(opts.decryptorID) > 0) {
    decryptorImg.setAttribute("src", "https://images.evetech.net/types/" + opts.decryptorID + "/icon?size=32");
    decryptorImg.hidden = false;
  } else {
    decryptorImg.hidden = true;
  }
  const decryptorFallback = new El("svg", { class: "pipeline-card-menu-fallback", "data-pipeline-card-menu-fallback": "" });
  decryptorFallback.hidden = Number(opts.decryptorID) > 0;
  decryptorIcon.append(decryptorImg, decryptorFallback);
  const decryptorOptions = opts.decryptorOptions || [["", "Copied default"], ["0", "No decryptor"], ["34201", "Accelerant"]];
  const decryptor = select("target_decryptor", opts.decryptor === undefined ? "" : opts.decryptor, decryptorOptions);
  decryptor.setAttribute("id", "pipeline-card-decryptor-" + cardID);
  decryptor.setAttribute("data-pipeline-card-menu-select", "");
  decryptor.setAttribute("data-copied-icon", String(opts.decryptorID || 0));
  decryptor.setAttribute("data-initial-value", opts.decryptor === undefined ? "" : String(opts.decryptor));
  decryptor.setAttribute("data-resolved-name", opts.decryptorName || "");
  decryptor.setAttribute("data-resolved-tooltip", opts.decryptorResolvedTooltip || "");
  decryptor.setAttribute("data-pipeline-card-menu-label", "Invention decryptor for " + name);
  decryptor.setAttribute("title", opts.decryptorTooltip || opts.decryptorText || "Copied default");
  decryptorMenu.append(decryptorIcon, decryptor);

  const originLabel = new El("label", { class: "pipeline-card-science-field", "data-target-origin": "" });
  originLabel.hidden = !opts.inventable;
  const origin = select("target_origin", opts.origin || "", opts.originOptions || [["", "Copied default"], ["30752", "Intact Relic"]]);
  origin.setAttribute("id", "pipeline-card-origin-" + cardID);
  originLabel.append(new TextNode("Origin"), origin);
  const scienceLabel = new El("label", { class: "pipeline-card-science-field", "data-target-science": "" });
  scienceLabel.hidden = !opts.inventable;
  const science = select("target_science_mode", opts.scienceMode || "", [
    ["", "Automatic (invent when unambiguous)"],
    ["existing", "Already have copies"],
    ["invent", "Invent from input BPC runs or relic"],
    ["copy", "Copy the source original, then invent"],
  ]);
  science.setAttribute("id", "pipeline-card-science-" + cardID);
  scienceLabel.append(new TextNode("Science"), science);
  const scienceNote = new El("p", { class: "muted pipeline-science-note", "data-target-science-note": "", hidden: "" });
  const scienceContext = new El("div", { class: "pipeline-card-science", "data-pipeline-card-science": "" });
  if (!opts.inventable) scienceContext.hidden = true;
  scienceContext.append(originLabel, scienceLabel, scienceNote);
  actions.append(siteMenu, decryptorMenu, remove);

  let split = null, splitText = null, splitNote = null;
  if (Number(opts.remainder) > 0) {
    split = new El("p", { class: "pipeline-card-split", "data-pipeline-card-split": "" });
    splitText = new El("span", { "data-pipeline-card-split-text": "" });
    splitNote = new El("span", { class: "pipeline-card-split-note", "data-pipeline-card-split-note": "" });
    splitText.textContent = opts.splitText || "";
    splitNote.textContent = opts.splitNote || "Changing runs or lines evens this split.";
    split.append(splitText, splitNote);
  }

  card.append(header, fields, scienceContext);
  if (split) card.appendChild(split);

  return {
    card: card, targetId: targetId, runs: runs, lines: lines, total: total, me: meInput, te: teInput,
    meLabel: meLabel, teLabel: teLabel, facility: facility, decryptor: decryptor,
    origin: origin, science: science, scienceNote: scienceNote, product: product, kind: recipeKind, recipe: recipe,
    siteMenu: siteMenu, siteImg: siteImg, siteFallback: siteFallback, decryptorMenu: decryptorMenu, decryptorImg: decryptorImg, decryptorFallback: decryptorFallback,
    scienceContext: scienceContext, remove: remove, split: split, splitText: splitText, splitNote: splitNote,
  };
}

function jobHeaderFixture(opts) {
  opts = opts || {};
  const section = new El("section", { class: "l-panel pipeline-job-header", "data-pipeline-job-header": "" });
  const title = new El("h2");
  title.textContent = opts.name || "Fleet hulls";
  section.appendChild(title);
  let profit = null;
  if (opts.profitMissing) {
    const missing = new El("p", { class: "pipeline-profit-missing muted", "data-pipeline-profit-missing": "", role: "status" });
    missing.textContent = opts.profitMissing;
    section.appendChild(missing);
    profit = missing;
  } else {
    const figures = opts.profit || { cost: "1,000.00 ISK", value: "1,500.00 ISK", profit: "500.00 ISK", rate: "50.00%", loss: false };
    const dl = new El("dl", { class: "pipeline-profit" + (figures.loss ? " is-loss" : ""), "data-pipeline-profit": "" });
    [["Cost", figures.cost, "pipeline-profit-cost"], ["Value", figures.value, "pipeline-profit-value"],
      ["Profit", figures.profit, "pipeline-profit-profit"], ["Rate", figures.rate, "pipeline-profit-rate"]].forEach(function (entry) {
      const item = new El("div", { class: "pipeline-profit-item " + entry[2] });
      const dt = new El("dt");
      dt.textContent = entry[0];
      const dd = new El("dd");
      dd.textContent = entry[1] + (entry[0] === "Rate" && figures.loss ? " Loss" : "");
      item.append(dt, dd);
      dl.appendChild(item);
    });
    section.appendChild(dl);
    profit = dl;
  }
  return { section: section, profit: profit };
}

function cardsPanelFixture(opts) {
  opts = opts || {};
  const revision = opts.revision || "5";
  const jobID = opts.jobID || "1";
  const view = opts.view || "plan";
  const section = new El("section", { class: "l-panel pipeline-cards-panel", "data-pipeline-cards-panel": "" });
  const add = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-card-add": "", "aria-controls": "pipeline-card-search", "aria-expanded": "false" });
  add.textContent = "+ Add product";
  const reapplyForm = new El("form", {
    method: "post", class: "pipeline-reapply",
    "data-pipeline-reapply": "Reapply the saved default settings to this job? Manual overrides and Make or Buy choices are kept unless you tick Clear overrides & choices.",
    "data-pipeline-reapply-clear": "Reapply the saved default settings and clear this job's manual overrides and Make or Buy choices?",
    action: "/industry/pipelines/?job=" + jobID + "&view=" + view,
  });
  reapplyForm.append(field("revision", revision), field("job_id", jobID), field("view", view), field("action", "reapply"), field("token", "defaults-token"));
  const reapplyClear = field("clear_overrides", "1", { type: "checkbox" });
  const reapplyButton = new El("button", { type: "submit", class: "btn btn-quiet" });
  reapplyButton.textContent = "Reapply defaults";
  reapplyForm.append(reapplyClear, reapplyButton);
  const form = new El("form", {
    method: "post", class: "pipeline-cards-form", id: "pipeline-cards-form",
    "data-pipeline-save": "", "data-pipeline-cards-form": "", "data-pipeline-form-key": "cards",
    action: "/industry/pipelines/?job=" + jobID + "&view=" + view,
  });
  form.append(field("revision", revision), field("job_id", jobID), field("view", view), field("action", "update"));
  if (view === "plan") form.append(field("group_mode", "grouped"), field("plan_sort", ""));
  const jobSettings = new El("details", { class: "pipeline-job-settings", "data-pipeline-job-settings": "", "data-pipeline-disclosure": "job-settings" });
  const jobSummary = new El("summary");
  jobSummary.textContent = "Job settings";
  const jobName = field("name", opts.name || "Fleet hulls", { id: "pipeline-job-name", maxlength: "80" });
  const jobMode = select("mode", opts.mode || "build_new", [["build_new", "Build new"], ["stock_target", "Reach stock target"]]);
  jobMode.setAttribute("id", "pipeline-job-mode");
  const jobFields = new El("div", { class: "pipeline-job-settings-fields" });
  jobFields.append(jobName, jobMode);
  jobSettings.append(jobSummary, jobFields);
  form.appendChild(jobSettings);
  const grid = new El("div", { class: "pipeline-cards", "data-pipeline-cards": "" });
  const rows = opts.cards || [
    { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6", facility: "42", inventable: true, decryptorID: "34201", decryptor: "" },
    { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
  ];
  const cards = rows.map(function (row) {
    const built = cardArticle(row);
    grid.appendChild(built.card);
    return built;
  });
  form.appendChild(grid);
  const save = new El("button", { type: "submit", class: "btn", id: "pipeline-cards-save", "data-pipeline-cards-save": "" });
  save.textContent = "Save targets";
  const status = new El("span", { class: "pipeline-cards-status", "data-pipeline-cards-status": "", role: "status", "aria-live": "polite" });
  form.append(save, status);
  const search = new El("form", { method: "get", class: "pipeline-card-search", id: "pipeline-card-search", "data-pipeline-card-search": "", hidden: "" });
  search.hidden = true;
  search.appendChild(field("job", jobID));
  const input = field("q", "", { type: "search", id: "pipeline-card-find", minlength: "2", maxlength: "120" });
  input.name = "q";
  const searchButton = new El("button", { type: "submit", class: "btn btn-quiet" });
  searchButton.textContent = "Search";
  const cancel = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-card-add-cancel": "" });
  cancel.textContent = "Cancel";
  search.append(input, searchButton, cancel);
  const results = new El("div", { class: "pipeline-card-results", "data-pipeline-card-results": "", "aria-live": "polite", hidden: "" });
  results.hidden = true;
  search.appendChild(results);
  section.append(reapplyForm, add, form, search);
  return {
    section: section, form: form, grid: grid, cards: cards, save: save, status: status,
    add: add, addCancel: cancel, search: search, input: input, searchButton: searchButton, searchResults: results,
    jobSettings: jobSettings, jobName: jobName, jobMode: jobMode,
    reapplyForm: reapplyForm, reapplyClear: reapplyClear, reapplyButton: reapplyButton,
  };
}

// One site picker, as the shared template renders it: a form of its
// own that posts the whole job's site for one product. A product whose
// sites cannot be reduced to one renders a placeholder that is shown
// and cannot be picked.
function sitePicker(opts) {
  const form = new El("form", {
    method: "post", class: "pipeline-site-picker",
    "data-pipeline-save": "", "data-pipeline-site": "",
    "data-pipeline-form-key": "site:" + opts.product,
  });
  form.append(
    field("revision", opts.revision),
    field("job_id", opts.jobID),
    field("view", opts.view || "plan"),
    field("product_id", opts.product),
    field("action", "site")
  );
  const box = select("facility", opts.selected === undefined ? "0" : opts.selected,
    [["0", "Automatic"]].concat(opts.options || [["42", "Raitaru"]]));
  if (opts.placeholder) {
    const held = new El("option", { value: opts.placeholder[0], selected: "", disabled: "" });
    held.value = opts.placeholder[0];
    held.textContent = opts.placeholder[1];
    box.insertBefore(held, box.children[0]);
    box.value = opts.placeholder[0];
  }
  box.setAttribute("data-pipeline-site-select", "");
  form.appendChild(box);
  return { form: form, select: box };
}

// One Breakdown Sources row's staged choice controls, shaped like the
// template: a compact Make/Buy checkbox and the recipe picker.
function sourceForm(opts) {
  const form = new El("form", {
    method: "post", class: "pipeline-source",
    "data-pipeline-save": "", "data-pipeline-source": "", "data-pipeline-form-key": "source:" + opts.product,
  });
  form.append(
    field("revision", opts.revision),
    field("job_id", opts.jobID),
    field("view", opts.view || "breakdown"),
    field("product_id", opts.product)
  );
  const recipe = select("recipe", opts.recipe || "blueprint:91002", opts.recipes || [
    ["blueprint:91002", "blueprint #91002"],
    ["reaction:91003", "reaction #91003"],
  ]);
  recipe.setAttribute("data-pipeline-recipe", "");
  const make = new El("input", { type: "checkbox", "data-pipeline-make": "" });
  make.type = "checkbox";
  make.checked = !!opts.made;
  const label = new El("span", { "data-pipeline-make-label": "" });
  label.textContent = make.checked ? "Make" : "Buy";
  form.append(make, label, recipe);
  return { form: form, make: make, label: label, recipe: recipe };
}

function lineRow(opts) {
  const statusLabel = opts.status === "started" ? "Started" : (opts.status === "finished" ? "Finished" : "Not started");
  const stateLabel = function (state) {
    if (state === "actionable") return "Actionable";
    if (state === "blocked") return "Blocked";
    if (state === "running") return "Running";
    if (state === "finished") return "Finished";
    if (state === "covered") return "Covered";
    return state || "";
  };
  const defaultVariants = {
    not_started: {
      state: opts.covered ? "covered" : "actionable",
      tone: opts.covered ? "fits" : "startable-all",
      text: opts.covered ? "Covered · no remaining runs" : "Runs remaining · can start all runs",
    },
    started: { state: "running", tone: "started-short", text: "Started · runs remaining" },
    finished: { state: "finished", tone: "finished-short", text: "Finished · runs remaining" },
  };
  const variants = Object.assign({}, defaultVariants, opts.variants || {});
  const initialVariant = variants[opts.status] || variants.not_started;
  const statusSearch = opts.status === "finished" ? "finished" : (opts.status === "started" ? "started running" : "not started");
  const baseSearch = opts.name + " " + (opts.site || "");
  const row = new El("tr", { class: "pipeline-line" });
  row.setAttribute("data-pipeline-line-state", initialVariant.state);
  row.setAttribute("data-pipeline-tone", initialVariant.tone);
  row.setAttribute("data-pipeline-status", opts.status);
  row.setAttribute("data-pipeline-step-key", opts.stepKey);
  row.setAttribute("data-pipeline-display-name", opts.name);
  row.setAttribute("data-pipeline-weight", String(opts.weight === undefined ? opts.seconds : opts.weight));
  row.setAttribute("data-pipeline-finish-eligible", opts.finishEligible ? "1" : "0");
  row.setAttribute("data-pipeline-covered", opts.covered ? "1" : "0");
  row.setAttribute("data-pipeline-shortened", opts.shortened ? "1" : "0");
  row.setAttribute("data-pipeline-search-base", baseSearch);
  row.setAttribute("data-search", baseSearch + " " + statusSearch + " " + initialVariant.state);
  const name = new El("td");
  const label = new El("span", { class: "pipeline-line-name" });
  label.textContent = opts.name;
  name.appendChild(label);
  const seconds = new El("td");
  const figure = new El("span", { "data-pipeline-seconds": String(opts.seconds) });
  figure.textContent = opts.seconds + " s";
  seconds.appendChild(figure);
  const siteCell = new El("td");
  const site = sitePicker({
    product: opts.product, revision: opts.revision, jobID: opts.jobID, view: "plan",
    selected: opts.siteSelected === undefined ? "0" : opts.siteSelected,
  });
  siteCell.appendChild(site.form);
  const status = new El("td", { class: "pipeline-line-status" });
  const statusButton = new El("button", {
    type: "button", class: "pipeline-status is-" + opts.status + " pipeline-plan-status",
    "data-pipeline-plan-tip-trigger": "", "aria-describedby": "pipeline-plan-status-tip-" + opts.stepKey,
    "aria-label": statusLabel + " status for " + opts.name,
  });
  statusButton.textContent = statusLabel;
  const statusTip = new El("span", {
    class: "pipeline-plan-tip-content", id: "pipeline-plan-status-tip-" + opts.stepKey, hidden: "",
  });
  const tipTitle = new El("strong", { class: "pipeline-plan-tip-title" });
  tipTitle.textContent = "Status for " + opts.name;
  const statusFacts = new El("dl", { class: "pipeline-step-facts pipeline-plan-status-facts" });
  const addFact = function (factLabel, value) {
    const div = new El("div");
    const dt = new El("dt");
    dt.textContent = factLabel;
    const dd = new El("dd");
    dd.textContent = value;
    div.append(dt, dd);
    statusFacts.appendChild(div);
    return div;
  };
  addFact("Manual status", statusLabel);
  if (initialVariant.text) addFact("Plan", initialVariant.text);
  if (initialVariant.state) addFact("State", stateLabel(initialVariant.state));
  if (opts.shortened) addFact("Supply", "Shortened: supply shortens this step");
  else if (opts.covered && initialVariant.state !== "covered") addFact("Supply", "Covered: selected stock or incoming supply covers this step");
  if (opts.startedAt) {
    const div = addFact("Started", "");
    const dd = div.children[1];
    const time = new El("time", { datetime: opts.startedAt, "data-local-time": opts.startedAt });
    time.textContent = opts.startedAt;
    dd.replaceChildren(time);
  }
  if (opts.finishedAt) {
    const div = addFact("Finished", "");
    const dd = div.children[1];
    const time = new El("time", { datetime: opts.finishedAt, "data-local-time": opts.finishedAt });
    time.textContent = opts.finishedAt;
    dd.replaceChildren(time);
  }
  statusTip.append(tipTitle, statusFacts);
  status.append(statusButton, statusTip);
  const actions = new El("td");
  const form = new El("form", {
    method: "post", class: "pipeline-line-form",
    "data-pipeline-save": "", "data-pipeline-line": "",
  });
  form.append(
    field("revision", opts.revision),
    field("job_id", opts.jobID),
    field("view", "plan"),
    field("action", "line"),
    field("group_mode", opts.groupMode || "grouped"),
    field("plan_sort", opts.planSort || ""),
    field("step_key", opts.stepKey),
    field("line_key", opts.lineKey),
    field("signature", opts.signature || "sig")
  );
  const buttons = new El("span", { class: "pipeline-line-actions" });
  const start = new El("button", { name: "line_action", value: "start" });
  const finish = new El("button", { name: "line_action", value: "finish" });
  const reset = new El("button", { name: "line_action", value: "reset" });
  buttons.append(start, finish, reset);
  form.appendChild(buttons);
  actions.appendChild(form);
  const variantsMeta = new El("span", {
    class: "pipeline-progress-variants", "data-pipeline-progress-variants": "", hidden: "",
  });
  Object.keys(variants).forEach(function (key) {
    variantsMeta.appendChild(new El("span", {
      "data-pipeline-variant": key,
      "data-state": variants[key].state,
      "data-tone": variants[key].tone,
      "data-text": variants[key].text,
    }));
  });
  actions.appendChild(variantsMeta);
  row.append(name, seconds, siteCell, status, actions);
  return {
    row: row, form: form, start: start, finish: finish, reset: reset, figure: figure, site: site,
    statusButton: statusButton, statusTip: statusTip, statusFacts: statusFacts, variants: variantsMeta,
  };
}

function buildPage(doc, opts) {
  opts = opts || {};
  const revision = opts.revision || "5";
  const jobID = opts.jobID || "1";
  const page = new El("div", { class: "l-page pipeline-page" });
  doc.appendChild(page);

  const queue = new El("aside", { class: "l-panel pipeline-queue", "data-pipeline-filter-scope": "" });
  const queueToggle = new El("button", {
    type: "button", class: "btn btn-quiet pipeline-queue-toggle",
    "data-pipeline-queue-toggle": "", "aria-expanded": "true", "aria-controls": "pipeline-queue-body",
  });
  queueToggle.textContent = "Collapse queue";
  queue.appendChild(queueToggle);
  const queueBody = new El("div", { class: "pipeline-queue-body", id: "pipeline-queue-body", "data-pipeline-queue-body": "" });
  queue.appendChild(queueBody);
  const queueFilter = new El("input", { type: "search", "data-pipeline-filter": "queue" });
  queueFilter.value = "";
  queueBody.appendChild(queueFilter);
  const queueNames = opts.queue || ["Fleet hulls", "Capital parts"];
  function jobItem(name, index, saved) {
    const jobID = String(index + 1);
    const item = new El("li", {
      class: "pipeline-job" + (saved ? " pipeline-job-saved" : " pipeline-job-queued"),
    });
    item.setAttribute("data-search", name + " build new");
    item.setAttribute("data-pipeline-job-id", jobID);
    let grip = null;
    if (!saved) {
      item.setAttribute("data-pipeline-queue-item", "");
      item.setAttribute("data-pipeline-job-name", name);
      grip = new El("button", {
        type: "button", class: "pipeline-job-grip", "data-pipeline-queue-grip": "",
        "aria-label": "Reorder " + name, hidden: "",
      });
      item.appendChild(grip);
    }
    const link = new El("a", { href: "/industry/pipelines/?job=" + jobID });
    const strong = new El("strong");
    strong.textContent = name;
    link.appendChild(strong);
    const meter = new El("span", { class: "pipeline-meter", role: "img" });
    const meterFill = new El("span", { class: "pipeline-meter-fill gw" });
    meter.appendChild(meterFill);
    const progressText = new El("small", { class: "pipeline-progress-text" });
    progressText.textContent = "0 / 1 step · 0% of work";
    link.append(meter, progressText);
    item.appendChild(link);
    item._meter = meter;
    item._meterFill = meterFill;
    item._progressText = progressText;
    const actions = new El("div", { class: "pipeline-job-actions" });
    const moveForm = new El("form", {
      method: "post", class: "pipeline-job-move", "data-pipeline-queue-form": "",
    });
    moveForm.append(
      field("revision", revision),
      field("job_id", jobID),
      field("view", "plan"),
      field("group_mode", "merged"),
      field("plan_sort", "actionable")
    );
    const moveButton = new El("button", {
      class: "btn btn-quiet pipeline-move-btn", name: "action", value: saved ? "enqueue" : "save_plan",
    });
    moveButton.textContent = saved ? "Add to Production Queue" : "Move to Plans";
    moveForm.appendChild(moveButton);
    const deleteForm = new El("form", {
      method: "post", class: "pipeline-job-delete", "data-pipeline-queue-form": "",
      "data-confirm": "Delete " + name + "?",
    });
    deleteForm.append(
      field("revision", revision),
      field("job_id", jobID),
      field("action", "delete"),
      field("view", "plan"),
      field("group_mode", "merged"),
      field("plan_sort", "actionable")
    );
    if ((opts.jobID || "1") !== "0") deleteForm.appendChild(field("selected_id", opts.jobID || "1"));
    const deleteButton = new El("button", {
      type: "submit", class: "btn btn-quiet btn-danger pipeline-delete-btn",
    });
    deleteButton.textContent = "Delete";
    deleteForm.appendChild(deleteButton);
    actions.append(moveForm, deleteForm);
    item.appendChild(actions);
    item._grip = grip;
    item._link = link;
    item._moveForm = moveForm;
    item._moveButton = moveButton;
    item._deleteForm = deleteForm;
    item._deleteButton = deleteButton;
    return item;
  }
  let list, queueNone, jobLists = null, plansList = null;
  if (opts.plans) {
    jobLists = new El("div", { class: "pipeline-job-lists", "data-pipeline-jobs": "" });
    list = new El("ol", { class: "pipeline-jobs pipeline-queue-jobs" });
    queueNames.forEach(function (name, index) { list.appendChild(jobItem(name, index, false)); });
    jobLists.appendChild(list);
    plansList = new El("ol", { class: "pipeline-jobs pipeline-plan-jobs" });
    opts.plans.forEach(function (name, index) { plansList.appendChild(jobItem(name, queueNames.length + index, true)); });
    const section = new El("section", { class: "pipeline-plans" });
    section.appendChild(plansList);
    jobLists.appendChild(section);
    queueNone = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    jobLists.appendChild(queueNone);
    queueBody.appendChild(jobLists);
  } else {
    list = new El("ol", { class: "pipeline-jobs pipeline-queue-jobs", "data-pipeline-jobs": "" });
    queueNames.forEach(function (name, index) { list.appendChild(jobItem(name, index, false)); });
    queueBody.appendChild(list);
    queueNone = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    queueBody.appendChild(queueNone);
  }
  page.appendChild(queue);

  const header = jobHeaderFixture(opts);
  page.appendChild(header.section);
  const cardsFixture = cardsPanelFixture(Object.assign({
    revision: revision, jobID: jobID, view: opts.view || "plan", name: opts.name || "Fleet hulls",
  }, opts.cardsPanel || {}));
  page.appendChild(cardsFixture.section);

  const panel = new El("section", {
    class: opts.view === "breakdown" ? "l-panel pipeline-breakdown" : (opts.view === "purchase" ? "l-panel pipeline-purchase" : (opts.view === "preparation" ? "l-panel pipeline-preparation" : "l-panel pipeline-plan")),
    "data-pipeline-panel": "", "data-pipeline-filter-scope": "",
  });
  const filter = new El("input", { type: "search", "data-pipeline-filter": opts.view === "breakdown" ? "steps" : (opts.view === "purchase" ? "purchases" : (opts.view === "preparation" ? "preparation" : "lines")) });
  filter.value = "";
  panel.appendChild(filter);

  const built = {
    page: page, queue: queue, queueToggle: queueToggle, queueBody: queueBody,
    queueFilter: queueFilter, list: list, queueNone: queueNone, jobLists: jobLists, plansList: plansList,
    jobHeader: header.section, profit: header.profit,
    cardsPanel: cardsFixture.section, cardsForm: cardsFixture.form, cardGrid: cardsFixture.grid,
    cardItems: cardsFixture.cards, cardSave: cardsFixture.save, cardStatus: cardsFixture.status,
    cardAdd: cardsFixture.add, cardAddCancel: cardsFixture.addCancel, cardSearch: cardsFixture.search,
    cardSearchInput: cardsFixture.input, cardSearchButton: cardsFixture.searchButton,
    reapplyForm: cardsFixture.reapplyForm, reapplyClear: cardsFixture.reapplyClear, reapplyButton: cardsFixture.reapplyButton,
    cardSearchResults: cardsFixture.searchResults,
    jobSettings: cardsFixture.jobSettings, jobName: cardsFixture.jobName, jobMode: cardsFixture.jobMode,
    panel: panel, filter: filter, revision: revision, jobID: jobID,
  };

  if (opts.view === "breakdown") {
    const step = new El("li", { class: "pipeline-step" });
    step.setAttribute("data-search", "Example component blueprint make");
    const card = new El("details", { class: "pipeline-step-card", "data-pipeline-disclosure": "step:mid:93001" });
    card.open = true;
    const overrides = new El("details", { class: "pipeline-overrides", "data-pipeline-disclosure": "overrides:mid:93001" });
    overrides.open = false;
    const override = new El("form", {
      method: "post", class: "pipeline-override", id: "pipeline-override-93001",
      "data-pipeline-save": "", "data-pipeline-form-key": "override:93001",
      "data-override-step": "intermediate:93001", "data-override-inventable": "true",
    });
    override.append(
      field("revision", revision),
      field("job_id", jobID),
      field("view", "breakdown"),
      field("action", "override"),
      field("target_id", "0"),
      field("product_id", "93001")
    );
    const me = field("me", "", { type: "number", "data-pipeline-draft": "", "data-pipeline-draft-key": "override:93001:me" });
    const te = field("te", "", { type: "number", "data-pipeline-draft": "", "data-pipeline-draft-key": "override:93001:te" });
    const maxRuns = field("max_runs", "", { type: "number", "data-pipeline-draft": "", "data-pipeline-draft-key": "override:93001:max_runs" });
    const draft = { "data-pipeline-draft": "" };
    const facility = select("facility", "", [["", "Copied default"], ["0", "Automatic"], ["42", "Raitaru"]]);
    facility.setAttribute("data-pipeline-draft", "");
    facility.setAttribute("data-pipeline-draft-key", "override:93001:facility");
    const decryptor = select("decryptor", "", [["", "Copied default"], ["0", "No decryptor"]]);
    decryptor.setAttribute("data-pipeline-draft", "");
    decryptor.setAttribute("data-pipeline-draft-key", "override:93001:decryptor");
    const decryptorLabel = new El("label", { "data-override-decryptor": "" });
    decryptorLabel.appendChild(decryptor);
    const origin = new El("select", { name: "origin" });
    const originCopied = new El("option");
    originCopied.value = "";
    originCopied.textContent = "Copied default";
    origin.appendChild(originCopied);
    const relic = new El("option");
    relic.value = "30752";
    relic.textContent = "Intact Relic";
    relic.setAttribute("data-can-copy", "true");
    origin.appendChild(relic);
    const wreck = new El("option");
    wreck.value = "30754";
    wreck.textContent = "Wrecked Relic";
    wreck.setAttribute("data-can-copy", "false");
    origin.appendChild(wreck);
    origin.value = "";
    origin.setAttribute("data-pipeline-draft", "");
    origin.setAttribute("data-pipeline-draft-key", "override:93001:origin");
    const originLabel = new El("label", { "data-override-origin": "" });
    originLabel.appendChild(origin);
    const scienceLabel = new El("label", { "data-override-science": "" });
    const science = select("science_mode", "", [
      ["", "Automatic (invent when unambiguous)"],
      ["existing", "Already have copies"],
      ["invent", "Invent from input BPC runs or relic"],
      ["copy", "Copy the source original, then invent"],
    ]);
    science.setAttribute("data-pipeline-draft", "");
    science.setAttribute("data-pipeline-draft-key", "override:93001:science_mode");
    scienceLabel.appendChild(science);
    const scienceNote = new El("p", { class: "muted pipeline-science-note", "data-override-science-note": "", hidden: "" });
    const save = new El("button", { class: "btn btn-quiet" });
    override.append(me, te, maxRuns, facility, decryptorLabel, originLabel, scienceLabel, scienceNote, save);
    const sourceParts = sourceForm({ product: "93001", revision: revision, jobID: jobID, made: !!opts.made });
    const source = sourceParts.form;
    card.open = false;
    card.appendChild(override);
    overrides.appendChild(source);
    card.appendChild(overrides);
    // The Sources table carries the picker and its detail disclosure row.
    const sourceRow = new El("tr", { id: "pipeline-source-93001", "data-search": "Example component blueprint make" });
    const productCell = new El("td");
    const sourceToggle = new El("button", {
      type: "button", class: "pipeline-source-toggle", "data-pipeline-source-toggle": "",
      "data-pipeline-source-label": "Example component", "aria-expanded": "false",
      "aria-controls": "pipeline-source-detail-93001", "aria-label": "Show details for Example component",
      title: "Show details for Example component", hidden: "",
    });
    sourceToggle.hidden = true;
    productCell.appendChild(sourceToggle);
    sourceRow.appendChild(productCell);
    const siteCell = new El("td");
    const site = sitePicker({ product: "93001", revision: revision, jobID: jobID, view: "breakdown", selected: "0" });
    siteCell.appendChild(site.form);
    sourceRow.appendChild(siteCell);
    const extraSource = opts.multiSource
      ? sourceForm({ product: "93002", revision: revision, jobID: jobID, made: true })
      : null;
    if (extraSource) sourceRow.appendChild(extraSource.form);
    const sourceDetail = new El("tr", {
      class: "pipeline-source-detail", id: "pipeline-source-detail-93001",
      "data-pipeline-source-detail": "93001", "data-search": "Example component blueprint make",
    });
    const detailCell = new El("td", { colspan: "8" });
    detailCell.appendChild(card);
    sourceDetail.appendChild(detailCell);
    const none = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    panel.append(sourceRow, sourceDetail, none);
    Object.assign(built, {
      sourceRow: sourceRow, sourceDetail: sourceDetail, sourceToggle: sourceToggle,
      card: card, overrides: overrides, override: override, me: me, te: te, maxRuns: maxRuns, facility: facility,
      decryptor: decryptor, origin: origin, overrideSave: save,
      decryptorLabel: decryptorLabel, originLabel: originLabel, scienceLabel: scienceLabel,
      science: science, scienceNote: scienceNote,
      source: source, make: sourceParts.make, makeLabel: sourceParts.label, recipe: sourceParts.recipe,
      sourceParts: sourceParts, extraSource: extraSource, panelNone: none, site: site,
    });
  } else if (opts.view === "purchase") {
    const columns = [
      ["item", "Item"], ["gross", "Gross no-stock"], ["onhand", "On hand"],
      ["net", "Net / buy"], ["unit", "Unit cost"],
      ["total", "Total cost (gross)"], ["remaining", "Remaining spend"],
      ["share", "Cost share"], ["volume", "Volume"],
    ];
    const purchaseScroll = new El("div", { class: "tw pipeline-purchase-scroll" });
    const purchaseTable = new El("table", {
      class: "mk-table pipeline-purchase-table", "data-nosort": "", "data-cards": "off",
    });
    const purchaseHead = new El("thead");
    const purchaseHeadRow = new El("tr");
    const purchaseHeaders = {};
    columns.forEach(function (entry) {
      const header = new El("th", { scope: "col", "data-pipeline-purchase-sort-col": entry[0] });
      const button = new El("button", { type: "button", class: "pipeline-purchase-sort", "data-pipeline-purchase-sort": entry[0] });
      button.textContent = entry[1];
      header.appendChild(button);
      purchaseHeadRow.appendChild(header);
      purchaseHeaders[entry[0]] = header;
    });
    purchaseHead.appendChild(purchaseHeadRow);
    const purchaseList = new El("tbody");
    const purchaseRows = [];
    const rows = opts.purchaseRows || [
      {
        id: "34", name: "Tritanium", search: "Tritanium Rifter",
        cells: {
          gross: { sort: "100", text: "100" }, onhand: { sort: "20", text: "20" },
          net: { sort: "70", text: "70" }, unit: { sort: "5", text: "5.00 ISK" }, total: { sort: "350", text: "350.00 ISK" },
          remaining: { sort: "350", text: "350.00 ISK" },
          volume: { sort: "0.7", text: "0.7 m³" }, share: { sort: "2.9", text: "2.9%" },
        },
      },
      {
        id: "35", name: "Pyerite", search: "Pyerite Rifter",
        cells: {
          gross: { sort: "50", text: "50" }, onhand: { sort: "", text: "—" },
          net: { sort: "0", text: "0" }, unit: { sort: "2", text: "2.00 ISK" }, total: { sort: "0", text: "0.00 ISK" },
          remaining: { sort: "0", text: "0.00 ISK" },
          volume: { sort: "0", text: "0 m³" }, share: { sort: "0", text: "0.0%" },
        },
      },
      {
        id: "36", name: "Mexallon", search: "Mexallon Rifter",
        cells: {
          gross: { sort: "40", text: "40" }, onhand: { sort: "10", text: "10" },
          net: { sort: "10", text: "10" }, unit: { sort: "10", text: "10.00 ISK" }, total: { sort: "100", text: "100.00 ISK" },
          remaining: { sort: "100", text: "100.00 ISK" },
          volume: { sort: "0.1", text: "0.1 m³" }, share: { sort: "0.8", text: "0.8%" },
        },
      },
      {
        id: "37", name: "Datacore A", search: "Datacore A Rifter",
        cells: {
          gross: { sort: "120", text: "120" }, onhand: { sort: "", text: "—" },
          net: { sort: "25", text: "25" }, unit: { sort: "", text: "Unavailable" }, total: { sort: "", text: "Unavailable" },
          remaining: { sort: "", text: "Unavailable" },
          volume: { sort: "", text: "—" }, share: { sort: "", text: "—" },
        },
      },
    ];
    rows.forEach(function (row) {
      const item = new El("tr", {
        class: "pipeline-purchase-row",
        "data-pipeline-purchase-type": row.id,
        "data-search": row.search || row.name,
      });
      columns.forEach(function (entry) {
        const key = entry[0];
        const value = key === "item" ? { sort: row.name, text: row.name } : (row.cells[key] || { sort: "", text: "—" });
        const cls = key === "item" ? "" : "pipeline-purchase-num pipeline-line-runs";
        const cellAttrs = { "data-pipeline-purchase-cell": key };
        if (cls) cellAttrs.class = cls;
        if (value.sort !== undefined && value.sort !== null && value.sort !== "") cellAttrs["data-sort"] = String(value.sort);
        const cell = new El("td", cellAttrs);
        if (key === "item") {
          const name = new El("div", { class: "pipeline-purchase-name" });
          const trigger = new El("button", {
            type: "button", class: "pipeline-plan-product pipeline-purchase-name-trigger",
            "data-pipeline-plan-tip-trigger": "", "aria-describedby": "pipeline-purchase-tip-" + row.id,
          });
          trigger.textContent = value.text;
          const tip = new El("div", {
            class: "pipeline-plan-tip-content pipeline-purchase-tip-content",
            id: "pipeline-purchase-tip-" + row.id, hidden: "",
          });
          const tipTitle = new El("strong", { class: "pipeline-plan-tip-title" });
          tipTitle.textContent = value.text;
          const tipLead = new El("span", { class: "pipeline-purchase-tip-lead" });
          tipLead.textContent = "Gross " + (row.cells.gross ? row.cells.gross.text : "") + " → net " + (row.cells.net ? row.cells.net.text : "");
          const tipTable = new El("table", { class: "mk-table pipeline-purchase-consumers" });
          tip.append(tipTitle, tipLead, tipTable);
          const costTip = new El("div", {
            class: "pipeline-plan-tip-content pipeline-purchase-cost-tip",
            id: "pipeline-purchase-cost-tip-" + row.id, hidden: "",
          });
          const costTitle = new El("strong", { class: "pipeline-plan-tip-title" });
          costTitle.textContent = value.text + " · unit cost";
          const costMeta = new El("p", { class: "pipeline-purchase-tip-meta" });
          costMeta.textContent = "Price age 30 minutes ago";
          const costTable = new El("table", { class: "mk-table pipeline-purchase-consumers pipeline-purchase-breakdown" });
          costTip.append(costTitle, costMeta, costTable);
          name.appendChild(trigger);
          cell.append(name, tip, costTip);
        } else if (key === "unit") {
          const unitTrigger = new El("button", {
            type: "button", class: "pipeline-purchase-unit",
            "data-pipeline-plan-tip-trigger": "", "aria-describedby": "pipeline-purchase-cost-tip-" + row.id,
          });
          unitTrigger.textContent = value.text;
          cell.appendChild(unitTrigger);
        } else {
          cell.textContent = value.text;
        }
        item.appendChild(cell);
      });
      purchaseList.appendChild(item);
      purchaseRows.push(item);
    });
    purchaseTable.append(purchaseHead, purchaseList);
    purchaseScroll.appendChild(purchaseTable);
    const none = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    panel.append(purchaseScroll, none);
    Object.assign(built, {
      purchaseTable: purchaseTable, purchaseHead: purchaseHead, purchaseHeaders: purchaseHeaders,
      purchaseScroll: purchaseScroll, purchaseList: purchaseList, purchaseRows: purchaseRows, panelNone: none,
    });
  } else if (opts.view === "preparation") {
    const columns = [
      ["item", "Item"], ["site", "Consuming site"],
      ["needed", "Needed"], ["stockhere", "Stock here"], ["stockelsewhere", "Stock elsewhere / inbound"],
      ["tobuy", "To buy"], ["tomake", "To make"], ["status", "Status"],
    ];
    const prepScroll = new El("div", { class: "tw pipeline-preparation-scroll" });
    const prepTable = new El("table", { class: "mk-table pipeline-preparation-table", "data-nosort": "", "data-cards": "off" });
    const prepHead = new El("thead");
    const prepHeadRow = new El("tr");
    const prepHeaders = {};
    columns.forEach(function (entry) {
      const header = new El("th", { scope: "col", "data-pipeline-prep-sort-col": entry[0] });
      const button = new El("button", { type: "button", class: "pipeline-prep-sort", "data-pipeline-prep-sort": entry[0] });
      button.textContent = entry[1];
      header.appendChild(button);
      prepHeadRow.appendChild(header);
      prepHeaders[entry[0]] = header;
    });
    prepHead.appendChild(prepHeadRow);
    const prepBody = new El("tbody");
    const prepRows = [];
    const defaults = [
      { id: "trit", item: "Tritanium", site: "Factory", search: "Tritanium Factory Station X",
        cells: { item: "Tritanium", site: "Factory", needed: "100", stockhere: "0", stockelsewhere: "100", tobuy: "0", tomake: "0", status: "Transfer 100" } },
      { id: "pye", item: "Pyerite", site: "Factory", search: "Pyerite Factory Station X",
        cells: { item: "Pyerite", site: "Factory", needed: "20", stockhere: "0", stockelsewhere: "20", tobuy: "0", tomake: "0", status: "Transfer 20" } },
      { id: "mega", item: "Megacyte", site: "Station A", search: "Megacyte Station A Station X",
        cells: { item: "Megacyte", site: "Station A", needed: "5", stockhere: "0", stockelsewhere: "5", tobuy: "0", tomake: "0", status: "Transfer 5" } },
      { id: "noc", item: "Nocxium", site: "Factory", search: "Nocxium Factory inbound",
        cells: { item: "Nocxium", site: "Factory", needed: "50", stockhere: "0", stockelsewhere: "50", tobuy: "50", tomake: "0", status: "Shortage: buy 50" } },
    ];
    const rows = opts.prepRows || defaults;
    rows.forEach(function (row) {
      const tr = new El("tr", { class: "pipeline-preparation-row", "data-pipeline-prep-row": "", "data-search": row.search || row.item });
      columns.forEach(function (entry) {
        const key = entry[0];
        const cellAttrs = { "data-pipeline-prep-cell": key };
        if (key === "needed" || key === "stockhere" || key === "stockelsewhere" || key === "tobuy" || key === "tomake") {
          const raw = row.sortValues && row.sortValues[key] !== undefined ? row.sortValues[key] : row.cells[key];
          cellAttrs["data-sort"] = String(raw === "—" ? (row.sortValues && row.sortValues[key]) || "" : raw);
        } else if (key === "item" || key === "site") {
          cellAttrs["data-sort"] = row.cells[key];
        } else if (key === "status" && row.statusSort) {
          cellAttrs["data-sort"] = row.statusSort;
        } else if (key === "status" && row.cells.status && row.cells.status !== "—") {
          cellAttrs["data-sort"] = row.cells.status;
        }
        const td = new El("td", cellAttrs);
        td.textContent = row.cells[key];
        tr.appendChild(td);
      });
      prepBody.appendChild(tr);
      prepRows.push(tr);
    });
    prepTable.append(prepHead, prepBody);
    prepScroll.appendChild(prepTable);
    const none = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    panel.append(prepScroll, none);
    Object.assign(built, {
      prepScroll: prepScroll, prepTable: prepTable, prepHead: prepHead, prepHeadRow: prepHeadRow,
      prepHeaders: prepHeaders, prepBody: prepBody, prepRows: prepRows, panelNone: none,
    });
  } else {
    const first = lineRow({ name: "Rifter", status: opts.firstStatus || "not_started", seconds: 3600, product: "587", stepKey: "root:587", lineKey: "step", revision: revision, jobID: jobID, groupMode: opts.planGroup || "grouped", planSort: opts.planSort || "", finishEligible: opts.firstFinishEligible === undefined ? true : opts.firstFinishEligible, covered: !!opts.firstCovered, shortened: !!opts.firstShortened, startedAt: opts.firstStartedAt, finishedAt: opts.firstFinishedAt });
    const second = lineRow({ name: "Jaguar", status: opts.secondStatus || "started", seconds: 5400, product: "11400", stepKey: "root:11400", lineKey: "step", revision: revision, jobID: jobID, site: "Jita", groupMode: opts.planGroup || "grouped", planSort: opts.planSort || "", finishEligible: opts.secondFinishEligible === undefined ? false : opts.secondFinishEligible, covered: !!opts.secondCovered, shortened: !!opts.secondShortened, startedAt: opts.secondStartedAt, finishedAt: opts.secondFinishedAt });
    const note = new El("form", {
      method: "post", class: "pipeline-job-note",
      "data-pipeline-save": "", "data-pipeline-form-key": "job-note",
    });
    note.append(
      field("revision", revision),
      field("job_id", jobID),
      field("view", "plan"),
      field("action", "job_note")
    );
    const noteBox = new El("textarea", {
      name: "job_note", "data-pipeline-draft": "", "data-pipeline-draft-key": "job-note", value: opts.jobNote || "",
    });
    noteBox.name = "job_note";
    const noteButton = new El("button", { class: "btn btn-quiet" });
    note.append(noteBox, noteButton);
    const none = new El("p", { class: "muted pipeline-filter-none", "data-pipeline-filter-none": "", hidden: "" });
    // The page renders the Plan table as one tbody per group, each
    // with its own header row, and each line searching under its
    // group's name.
    const table = new El("table", { class: "mk-table pipeline-lines" });
    const geoWidth = function (percent) {
      const tenths = Math.min(9999, Math.round(Math.abs(percent) * 10));
      const classes = ["gw"];
      if (tenths >= 1000) classes.push("gw-h" + Math.floor(tenths / 1000));
      if (Math.floor(tenths / 100) % 10) classes.push("gw-t" + (Math.floor(tenths / 100) % 10));
      if (Math.floor(tenths / 10) % 10) classes.push("gw-u" + (Math.floor(tenths / 10) % 10));
      if (tenths % 10) classes.push("gw-d" + (tenths % 10));
      return classes.join(" ");
    };
    const group = function (label, rows) {
      const key = label.toLowerCase().replace(/\s+/g, "_");
      const body = new El("tbody", { class: "pipeline-group", "data-pipeline-group": "", "data-pipeline-group-key": key, id: "pipeline-group-" + key });
      const head = new El("tr", { class: "pipeline-group-head", "data-pipeline-group-head": "", "data-pipeline-group-key": key });
      const th = new El("th", { scope: "rowgroup", colspan: "7" });
      const toggle = new El("button", {
        type: "button", class: "pipeline-group-toggle", "data-pipeline-group-toggle": "",
        "aria-expanded": "true", "aria-controls": "pipeline-group-" + key,
      });
      const caret = new El("span", { class: "pipeline-group-caret", "aria-hidden": "true" });
      caret.textContent = "▸";
      const name = new El("span", { class: "pipeline-group-name" });
      name.textContent = label;
      toggle.append(caret, name);
      th.appendChild(toggle);
      const count = new El("span", { class: "pipeline-group-count" });
      count.textContent = rows.length + (rows.length === 1 ? " step" : " steps");
      th.appendChild(count);
      const summaryEl = new El("span", { class: "pipeline-group-summary" });
      th.appendChild(summaryEl);
      const progressSpan = new El("span", { class: "pipeline-group-progress" });
      const meter = new El("span", { class: "pipeline-group-meter", role: "img" });
      const meterFill = new El("span", { class: "pipeline-group-meter-fill gw" });
      meter.appendChild(meterFill);
      const progressText = new El("span", { class: "pipeline-group-progress-text" });
      progressSpan.append(meter, progressText);
      th.appendChild(progressSpan);
      const finishButton = new El("button", {
        class: "btn btn-quiet", name: "finish_group", value: "1", "data-pipeline-group-finish-count": "",
      });
      finishButton.textContent = "Finish stock-covered steps";
      th.appendChild(finishButton);
      head.appendChild(th);
      body.appendChild(head);
      rows.forEach(function (row) {
        row.setAttribute("data-search", (row.getAttribute("data-search") || "") + " " + label);
        body.appendChild(row);
      });
      let totalWeight = 0, finishedWeight = 0, finished = 0;
      const counts = {};
      rows.forEach(function (row) {
        const status = row.getAttribute("data-pipeline-status");
        const weight = Number(row.getAttribute("data-pipeline-weight")) || 0;
        totalWeight += weight;
        if (status === "finished") { finished++; finishedWeight += weight; }
        const state = row.getAttribute("data-pipeline-line-state") || "";
        counts[state] = (counts[state] || 0) + 1;
      });
      const percent = totalWeight > 0
        ? (finishedWeight <= 0 ? 0 : (finishedWeight >= totalWeight ? 100 : Math.round(100 * finishedWeight / totalWeight)))
        : (finished <= 0 ? 0 : (finished >= rows.length ? 100 : Math.round(100 * finished / rows.length)));
      meterFill.className = "pipeline-group-meter-fill " + geoWidth(percent);
      meter.setAttribute("aria-label", finished + " of " + rows.length + " " + (rows.length === 1 ? "step" : "steps") +
        " finished, " + percent + " percent of the work done");
      progressText.textContent = finished + "/" + rows.length + " · " + percent + "%";
      const parts = [];
      ["actionable", "blocked", "running", "covered", "finished"].forEach(function (state) {
        if (counts[state]) parts.push(counts[state] + " " + state);
      });
      summaryEl.textContent = parts.join(" · ");
      let finishable = 0;
      rows.forEach(function (row) {
        if (row.getAttribute("data-pipeline-finish-eligible") === "1" && row.getAttribute("data-pipeline-status") !== "finished") finishable++;
      });
      finishButton.textContent = "Finish stock-covered steps" + (finishable ? " (" + finishable + ")" : "");
      table.appendChild(body);
      return body;
    };
    const allRows = [first.row, second.row];
    group("Final assembly", [first.row]);
    group("Intermediates", [second.row]);
    let totalWeight = 0, finishedWeight = 0, finishedCount = 0, startedCount = 0;
    allRows.forEach(function (row) {
      const status = row.getAttribute("data-pipeline-status");
      const weight = Number(row.getAttribute("data-pipeline-weight")) || 0;
      totalWeight += weight;
      if (status === "started") startedCount++;
      if (status === "finished") { finishedCount++; finishedWeight += weight; }
    });
    const totalPercent = totalWeight > 0
      ? (finishedWeight <= 0 ? 0 : (finishedWeight >= totalWeight ? 100 : Math.round(100 * finishedWeight / totalWeight)))
      : (finishedCount <= 0 ? 0 : (finishedCount >= allRows.length ? 100 : Math.round(100 * finishedCount / allRows.length)));
    const tiles = new El("div", { class: "l-tiles pipeline-tiles" });
    const addTile = function (name, label, value, sub) {
      const tile = new El("div", { class: "l-stat", "data-pipeline-tile": name });
      const labelEl = new El("span", { class: "l-stat-label" });
      labelEl.textContent = label;
      const valueEl = new El("span", { class: "l-stat-value" });
      valueEl.textContent = value;
      const subEl = new El("span", { class: "l-stat-sub" });
      subEl.textContent = sub;
      tile.append(labelEl, valueEl, subEl);
      tiles.appendChild(tile);
      return tile;
    };
    addTile("percent", "Work done", totalPercent + "%", "Time-weighted across " + allRows.length + " steps");
    addTile("finished", "Finished", String(finishedCount), "of " + allRows.length + " steps");
    addTile("started", "Running", String(startedCount), "started, not finished");
    panel.append(tiles, table, note, none);
    Object.assign(built, {
      first: first, second: second, note: note, noteBox: noteBox, noteButton: noteButton, panelNone: none,
      groups: Array.prototype.slice.call(table.children), tiles: tiles,
    });
  }
  page.appendChild(panel);

  if (opts.scienceLink) {
    const link = new El("a", {
      class: "pipeline-science-edit", href: "#pipeline-targets", "data-science-edit": "",
      "data-step-key": opts.scienceLink.stepKey,
      "data-product": opts.scienceLink.product, "data-recipe": opts.scienceLink.recipe,
    });
    panel.appendChild(link);
    built.scienceLink = link;
  }

  const editor = new El("section", { class: "l-panel pipeline-editor" });
  const add = new El("button", { type: "button", class: "btn btn-quiet", "data-pipeline-add": "" });
  const empty = new El("p", { class: "muted", "data-pipeline-empty": "" });
  const container = new El("div", { class: "pipeline-targets", "data-pipeline-targets": "" });
  const cards = (opts.cards || [
    { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", inventable: true },
    { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1" },
  ]).map(function (card) {
    const card2 = targetCard(card);
    container.appendChild(card2.row);
    return card2;
  });
  const form = new El("form", { method: "post", class: "pipeline-form" });
  form.append(add, empty, container);
  const search = new El("form", { method: "get", class: "pipeline-search", "data-pipeline-search": "" });
  search.appendChild(field("job", ""));
  search.appendChild(field("find", ""));
  const results = new El("div", { class: "pipeline-results", "data-pipeline-results": "" });
  results.hidden = true;
  editor.append(search, results, form);
  page.appendChild(editor);

  Object.assign(built, {
    container: container, cards: cards, add: add, empty: empty, search: search, results: results,
  });
  return built;
}

function install(opts) {
  opts = opts || {};
  const doc = new Doc();
  const built = buildPage(doc, opts);
  const net = { requests: [], confirmCalls: [], confirmAnswer: opts.confirmAnswer === undefined ? true : !!opts.confirmAnswer, replaceStates: [], listeners: {} };
  const location = { href: "https://eve.test/industry/pipelines/?job=1&view=" + (opts.view || "plan"), origin: "https://eve.test" };
  const win = {
    location: location,
    addEventListener(type, fn, capture) {
      (net.listeners[type] = net.listeners[type] || []).push({ fn: fn, capture: !!capture });
    },
    confirm(message) {
      net.confirmCalls.push(message);
      return !!net.confirmAnswer;
    },
    history: {
      replaceState(state, title, url) {
        net.replaceStates.push({ state: state, title: title, url: url });
        try { location.href = new URL(String(url), location.href).href; } catch (error) { /* keep the stub URL */ }
      },
      pushState(state, title, url) {
        net.replaceStates.push({ state: state, title: title, url: url, push: true });
        try { location.href = new URL(String(url), location.href).href; } catch (error) { /* keep the stub URL */ }
      },
    },
  };

  global.document = doc;
  global.window = win;
  global.location = location;
  global.FormData = StubFormData;
  if (typeof global.CustomEvent === "undefined") {
    global.CustomEvent = function (type, init) { this.type = type; this.detail = init && init.detail; };
  }
  global.DOMParser = class {
    parseFromString() { return opts.next || doc; }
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

  const path = require.resolve("../static/pipelines.js");
  delete require.cache[path];
  require(path);

  return Object.assign(built, { doc: doc, net: net, window: win });
}

function fireWindow(env, type, init) {
  const event = Object.assign({
    type: type,
    defaultPrevented: false,
    stopped: false,
    preventDefault() { this.defaultPrevented = true; },
    stopImmediatePropagation() { this.stopped = true; },
  }, init || {});
  const list = (env.net.listeners[type] || []).slice();
  list.sort(function (a, b) {
    if (a.capture === b.capture) return 0;
    return a.capture ? -1 : 1;
  });
  for (const entry of list) {
    if (event.stopped) break;
    entry.fn(event);
  }
  return event;
}

function flush() {
  return new Promise(function (resolve) { setImmediate(function () { setImmediate(resolve); }); });
}

function okResponse(body, ctype) {
  return {
    ok: true,
    redirected: false,
    headers: {
      get(name) { return String(name).toLowerCase() === "content-type" ? (ctype || "text/html") : null; },
    },
    text() { return Promise.resolve(body || ""); },
    json() { return Promise.resolve(body); },
  };
}

function failResponse() {
  return { ok: false, status: 400, text() { return Promise.resolve(""); } };
}

function bodyOf(request) {
  return new URLSearchParams(request.init.body.toString());
}

function values(root) {
  return root.querySelectorAll('input[name="revision"]').map(function (input) { return input.value; });
}

test("the plan's own figures are written in the reader's words", function () {
  const env = install();
  assert.equal(env.first.figure.textContent, "1 h", "a one-hour line reads as an hour");
  assert.equal(env.second.figure.textContent, "1 h 30 m", "half an hour is not dropped");
});

test("each filter box hides the rows that miss and says so when nothing is left", function () {
  const env = install();
  env.queueFilter.value = "nothing here";
  dispatch(env.queueFilter, "input");
  assert.equal(env.queueNone.hidden, false, "an empty queue list is not an empty queue");
  env.queueFilter.value = "fleet";
  dispatch(env.queueFilter, "input");
  assert.equal(env.queueNone.hidden, true);

  env.filter.value = "jaguar";
  dispatch(env.filter, "input");
  assert.deepEqual([env.first.row.hidden, env.second.row.hidden], [true, false]);
  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.equal(env.panelNone.hidden, false, "an empty plan list is not an empty plan");
});

test("the mobile queue toggle collapses and expands with keyboard-native state", function () {
  const env = install();
  assert.equal(env.queueToggle.getAttribute("aria-expanded"), "true");
  assert.equal(env.queueToggle.textContent, "Collapse queue");
  dispatch(env.queueToggle, "click");
  assert.equal(env.queue.getAttribute("data-pipeline-queue-collapsed"), "1");
  assert.equal(env.queueToggle.getAttribute("aria-expanded"), "false");
  assert.equal(env.queueToggle.textContent, "Expand queue");
  dispatch(env.queueToggle, "click");
  assert.equal(env.queue.hasAttribute("data-pipeline-queue-collapsed"), false);
  assert.equal(env.queueToggle.getAttribute("aria-expanded"), "true");
  assert.equal(env.queueToggle.textContent, "Collapse queue");
  assert.equal(env.queueToggle.getAttribute("aria-controls"), "pipeline-queue-body");
});

test("manual Start, Finish and Reset AJAX swaps keep Plan group, sort and filter", async function () {
  for (const action of [
    { name: "start", key: "start" },
    { name: "finish", key: "finish" },
    { name: "reset", key: "reset" },
  ]) {
    const next = new Doc();
    const fresh = buildPage(next, { revision: "6", planGroup: "merged", planSort: "actionable" });
    const env = install({ next: next, planGroup: "merged", planSort: "actionable" });
    env.filter.value = "jaguar";
    dispatch(env.filter, "input");
    assert.equal(env.first.row.hidden, true, action.name + ": the filter hides the non-matching row");

    const button = env.first[action.key];
    dispatch(env.first.form, "submit", { submitter: button });
    const posted = bodyOf(env.net.requests[0]);
    assert.equal(posted.get("action"), "line", action.name + ": a manual line action");
    assert.equal(posted.get("line_action"), action.name);
    assert.equal(posted.get("group_mode"), "merged", action.name + ": group is posted");
    assert.equal(posted.get("plan_sort"), "actionable", action.name + ": sort is posted");

    env.net.requests[0].resolve(okResponse("<html></html>"));
    await flush();

    assert.equal(document.querySelector("[data-pipeline-panel]"), fresh.panel,
      action.name + ": the updated panel preserves its rendered group and sort");
    assert.equal(env.filter.value, "jaguar", action.name + ": the filter text stays");
    assert.equal(fresh.first.row.hidden, true, action.name + ": the filter applies to the swapped rows");
    assert.equal(fresh.second.row.hidden, false);
    const hidden = fresh.first.form.querySelectorAll("input").filter(function (el) {
      return el.name === "group_mode" || el.name === "plan_sort";
    });
    assert.deepEqual(hidden.map(function (el) { return el.value; }), ["merged", "actionable"],
      action.name + ": the swapped line form still posts group and sort");
  }
});

test("a save keeps the queue filter applied to the swapped rows and the panel position", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const env = install({ next: next });
  env.queueFilter.value = "fleet";
  dispatch(env.queueFilter, "input");
  assert.equal(env.list.children[1].hidden, true, "the old queue is filtered");

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const swapped = document.querySelector("[data-pipeline-jobs]");
  assert.equal(swapped, fresh.list, "the queue list is swapped in");
  assert.equal(swapped.children[0].hidden, false);
  assert.equal(swapped.children[1].hidden, true, "the retained filter still hides non-matching swapped rows");
  assert.equal(env.queueFilter.value, "fleet");
  assert.equal(document.querySelector("[data-pipeline-panel]"), fresh.panel, "the panel stays in place");
});

test("saved plans share the queue filter and a panel save swaps both sections", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6", plans: ["Rifter reserve"] });
  const env = install({ next: next, plans: ["Rifter reserve"] });
  env.queueFilter.value = "reserve";
  dispatch(env.queueFilter, "input");
  assert.equal(env.list.children[0].hidden, true, "queued jobs that miss the filter are hidden");
  assert.equal(env.list.children[1].hidden, true);
  assert.equal(env.plansList.children[0].hidden, false, "a matching saved plan stays visible");
  assert.equal(env.queueNone.hidden, true);
  assert.equal(env.doc.querySelector(".pipeline-plans").hidden, false, "the Plans section stays for its match");

  env.queueFilter.value = "capital";
  dispatch(env.queueFilter, "input");
  assert.equal(env.list.children[0].hidden, true);
  assert.equal(env.list.children[1].hidden, false, "queued matches still show");
  assert.equal(env.plansList.children[0].hidden, true, "saved plans that miss are hidden too");
  assert.equal(env.doc.querySelector(".pipeline-plans").hidden, true, "an unmatched Plans section hides with its rows");
  assert.equal(env.queueNone.hidden, true);

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const swapped = document.querySelector("[data-pipeline-jobs]");
  assert.equal(swapped, fresh.jobLists, "the queue and plans sections swap together");
  assert.equal(document.querySelector(".pipeline-plan-jobs"), fresh.plansList, "the saved plans list is the fresh one");
  assert.equal(fresh.list.children[0].hidden, true);
  assert.equal(fresh.list.children[1].hidden, false, "the retained filter applies to the swapped queue rows");
  assert.equal(fresh.plansList.children[0].hidden, true, "and to the swapped saved plans");
  assert.equal(fresh.jobLists.querySelector(".pipeline-plans").hidden, true, "the swapped Plans section hides while empty under the filter");
  assert.equal(env.queueFilter.value, "capital");
});

test("the breakdown filters its sources while collapsed details stay hidden", function () {
  const env = install({ view: "breakdown" });
  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, true);
  assert.equal(env.sourceDetail.hidden, true);
  assert.equal(env.panelNone.hidden, false);
  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, false);
  assert.equal(env.sourceDetail.hidden, true, "clearing the filter does not open collapsed details");
});

test("Breakdown source details start hidden behind an accessible disclosure button", function () {
  const env = install({ view: "breakdown" });
  assert.equal(env.sourceToggle.hidden, false, "script reveals the disclosure control");
  assert.equal(env.sourceToggle.getAttribute("aria-expanded"), "false");
  assert.equal(env.sourceToggle.getAttribute("aria-controls"), "pipeline-source-detail-93001");
  assert.equal(env.sourceToggle.getAttribute("aria-label"), "Show details for Example component");
  assert.equal(env.sourceDetail.hidden, true, "the detail row is hidden by default");
  assert.equal(env.sourceDetail.getAttribute("data-pipeline-source-collapsible"), "1");
  assert.ok(env.sourceDetail.querySelector(".pipeline-override"), "the override editor stays in the hidden details");

  dispatch(env.sourceToggle, "click");
  assert.equal(env.sourceToggle.getAttribute("aria-expanded"), "true");
  assert.equal(env.sourceToggle.getAttribute("aria-label"), "Hide details for Example component");
  assert.equal(env.sourceToggle.getAttribute("title"), "Hide details for Example component");
  assert.equal(env.sourceDetail.hidden, false, "the detail row opens on demand");

  dispatch(env.sourceToggle, "click");
  assert.equal(env.sourceToggle.getAttribute("aria-expanded"), "false");
  assert.equal(env.sourceDetail.hidden, true);
});

test("Breakdown template renders the source disclosure hidden for no-JS access", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const buttonStart = template.indexOf('<button type="button" class="pipeline-source-toggle"');
  assert.ok(buttonStart >= 0, "the Sources product cell carries a disclosure button");
  const buttonEnd = template.indexOf("</button>", buttonStart);
  const button = template.slice(buttonStart, buttonEnd);
  for (const attr of ["data-pipeline-source-toggle", 'aria-expanded="false"', "aria-controls=", "pipeline-source-chevron", "hidden"]) {
    assert.ok(button.includes(attr), "the disclosure button carries " + attr);
  }
  assert.ok(!button.includes("▸"), "the decorative arrow is CSS content so the source name text is unchanged");
  assert.ok(css.includes('.pipeline-source-chevron::before { content: "▸"; }'),
    "the decorative arrow is drawn by CSS, not button text");
  const detailStart = template.indexOf('<tr class="pipeline-source-detail"');
  assert.ok(detailStart >= 0, "the detail row is rendered in the Sources table");
  const detailTag = template.slice(detailStart, template.indexOf(">", detailStart));
  assert.ok(detailTag.includes('id="pipeline-source-detail-{{$i}}"'), "the detail row has a stable target id");
  assert.ok(!detailTag.includes(" hidden"), "the server keeps detail rows visible without JavaScript");
  assert.ok(css.includes(".pipeline-source-toggle[hidden]") && css.includes(".pipeline-source-detail[hidden]"),
    "hidden rows and buttons stay out of layout");
  assert.ok(css.includes('.pipeline-source-toggle[aria-expanded="true"] .pipeline-source-chevron'),
    "the chevron reflects the expanded state");
});

test("Breakdown filtering keeps collapsed details hidden and restores expanded details", function () {
  const env = install({ view: "breakdown" });
  env.filter.value = "example";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, false);
  assert.equal(env.sourceDetail.hidden, true, "a matching row does not open its collapsed details");

  dispatch(env.sourceToggle, "click");
  assert.equal(env.sourceDetail.hidden, false, "the reader can reveal details while filtering");

  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, true);
  assert.equal(env.sourceDetail.hidden, true, "hidden Sources rows take their details with them");
  assert.equal(env.panelNone.hidden, false);

  env.filter.value = "example";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, false);
  assert.equal(env.sourceDetail.hidden, false, "expanded details return with their matching row");

  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(env.sourceRow.hidden, false);
  assert.equal(env.sourceDetail.hidden, false);

  dispatch(env.sourceToggle, "click");
  assert.equal(env.sourceDetail.hidden, true, "collapsing works after filtering");
});

test("a Breakdown panel swap keeps an expanded source detail open and its toggle working", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  const env = install({ view: "breakdown", next: next });

  dispatch(env.sourceToggle, "click");
  assert.equal(env.sourceDetail.hidden, false);
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(fresh.sourceToggle.hidden, false, "the swapped panel reveals its disclosure button");
  assert.equal(fresh.sourceToggle.getAttribute("aria-expanded"), "true", "expanded state survives the swap");
  assert.equal(fresh.sourceDetail.hidden, false, "the swapped detail row stays open");
  dispatch(fresh.sourceToggle, "click");
  assert.equal(fresh.sourceDetail.hidden, true, "the swapped toggle still collapses");
  dispatch(fresh.sourceToggle, "click");
  assert.equal(fresh.sourceDetail.hidden, false, "and expands again");
});

test("Make/Buy and recipe changes are staged without posting or recalculating", function () {
  const env = install({ view: "breakdown" });
  assert.equal(document.querySelector("[data-pipeline-unsaved]"), null, "nothing is staged yet");
  assert.equal(env.makeLabel.textContent, "Buy", "an unchecked box reads Buy");

  env.make.checked = true;
  dispatch(env.make, "change");
  assert.equal(env.net.requests.length, 0, "toggling a make/buy choice does not post on its own");
  assert.equal(env.panel.getAttribute("aria-busy"), null, "and the panel is not recalculated");
  assert.equal(env.makeLabel.textContent, "Make", "a checked box reads Make");

  const stripe = document.querySelector("[data-pipeline-unsaved]");
  assert.ok(stripe, "the unsaved warning stripe appears");
  assert.equal(stripe.hidden, false);
  assert.equal(stripe.querySelector("span").textContent, "Warning: Unsaved changes",
    "the stripe carries the exact warning text");
  assert.equal(stripe.querySelector("[data-pipeline-unsaved-save]").textContent, "Save");
  assert.equal(stripe.classList.contains("is-visible"), true, "it slides in from the left");

  env.recipe.value = "reaction:91003";
  dispatch(env.recipe, "change");
  assert.equal(env.net.requests.length, 0, "changing the recipe does not post on its own");
  assert.equal(stripe.hidden, false, "the stripe stays while a choice differs");

  env.recipe.value = "blueprint:91002";
  dispatch(env.recipe, "change");
  assert.equal(stripe.hidden, false, "reverting the recipe alone leaves the make change staged");
  env.make.checked = false;
  dispatch(env.make, "change");
  assert.equal(env.makeLabel.textContent, "Buy");
  assert.equal(stripe.hidden, true, "reverting every choice hides the warning");
  assert.equal(stripe.classList.contains("is-visible"), false);
  assert.equal(env.net.requests.length, 0, "reverting never talks to the server");
});

test("Save posts every staged choice in one request and swaps the panel in", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6", multiSource: true });
  fresh.panel.setAttribute("data-fresh", "1");
  const env = install({ view: "breakdown", next: next, multiSource: true });

  env.make.checked = true;
  dispatch(env.make, "change");
  env.recipe.value = "reaction:91003";
  dispatch(env.recipe, "change");
  env.extraSource.make.checked = false;
  dispatch(env.extraSource.make, "change");
  assert.equal(env.extraSource.label.textContent, "Buy");
  assert.equal(env.net.requests.length, 0, "both rows are still drafts");

  const saveButton = document.querySelector("[data-pipeline-unsaved-save]");
  dispatch(saveButton, "click");
  assert.equal(env.net.requests.length, 1, "saving stages into one POST");
  assert.equal(env.net.confirmCalls.length, 0, "the reader's own Save is not treated as leaving");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "save_choices");
  assert.equal(posted.get("revision"), "5");
  assert.equal(posted.get("job_id"), "1");
  assert.equal(posted.get("view"), "breakdown");
  assert.deepEqual(posted.getAll("choice"), [
    "93002:buy",
    "93001:make:reaction:91003",
  ], "unchanged rows are left out and every changed row is repeated as choice in document order");
  assert.equal(posted.get("product_id"), null, "the save carries choices, not one row's form fields");
  assert.equal(env.panel.getAttribute("aria-busy"), "true", "the panel waits for the answer");

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-panel]").getAttribute("data-fresh"), "1",
    "the breakdown is the freshly rendered one");
  assert.equal(document.querySelector("[data-pipeline-jobs]"), fresh.list,
    "the queue summary beside it is swapped in too");
  assert.equal(document.querySelector('input[name="revision"]').value, "6",
    "every revision field on the page carries the new document's value");
  assert.equal(document.querySelector("[data-pipeline-unsaved]").hidden, true,
    "the warning disappears once the saved panel lands");
  assert.deepEqual(env.doc.dispatched, ["evesynapse:content-mutated"],
    "a navigation back to a page fetched before this save must not restore the old revision");
});

test("a refused save keeps every staged choice and warns", async function () {
  const env = install({ view: "breakdown" });
  env.make.checked = true;
  dispatch(env.make, "change");
  env.recipe.value = "reaction:91003";
  dispatch(env.recipe, "change");
  const saveButton = document.querySelector("[data-pipeline-unsaved-save]");
  dispatch(saveButton, "click");
  env.net.requests[0].resolve(failResponse());
  await flush();

  assert.equal(env.panel.hasAttribute("aria-busy"), false);
  assert.equal(env.make.disabled, false, "the form can be used again");
  assert.equal(env.make.checked, true, "the staged Make choice is retained");
  assert.equal(env.recipe.value, "reaction:91003", "the staged recipe is retained");
  assert.equal(env.makeLabel.textContent, "Make");
  const stripe = document.querySelector("[data-pipeline-unsaved]");
  assert.equal(stripe.hidden, false, "the warning stays up after a failure");
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /could not be saved/);
  assert.deepEqual(env.doc.dispatched, [], "a refused save changes nothing on the server");
});

test("another panel save asks before discarding staged source choices", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  const env = install({ view: "breakdown", next: next });
  env.make.checked = true;
  dispatch(env.make, "change");
  const stripe = document.querySelector("[data-pipeline-unsaved]");
  assert.equal(stripe.hidden, false);

  env.net.confirmAnswer = false;
  dispatch(env.override, "submit", { submitter: env.overrideSave });
  assert.equal(env.net.confirmCalls.length, 1, "the other panel save asks first");
  assert.equal(env.net.requests.length, 0, "declining leaves the save unsent");
  assert.equal(env.make.checked, true, "and the staged choice untouched");
  assert.equal(stripe.hidden, false);

  env.net.confirmAnswer = true;
  dispatch(env.override, "submit", { submitter: env.overrideSave });
  assert.equal(env.net.confirmCalls.length, 2);
  assert.equal(env.net.requests.length, 1);
  assert.equal(bodyOf(env.net.requests[0]).get("action"), "override");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();
  assert.equal(document.querySelector("[data-pipeline-unsaved]").hidden, true,
    "once the other save swaps the panel in, there is nothing staged left");
});

test("a site picker cancels back to its saved site when staged choices keep it", function () {
  const env = install({ view: "breakdown" });
  env.make.checked = true;
  dispatch(env.make, "change");
  env.net.confirmAnswer = false;
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  assert.equal(env.net.confirmCalls.length, 1);
  assert.equal(env.net.requests.length, 0);
  assert.equal(env.site.select.value, "0", "the refused picker returns to what is stored");
  assert.equal(env.make.checked, true, "and the staged choice is still there");
});

test("internal navigation and browser Back ask before dropping staged choices", function () {
  const env = install({ view: "breakdown" });
  env.make.checked = true;
  dispatch(env.make, "change");
  const link = new El("a", { href: "/industry/pipelines/?job=1&view=plan" });
  let clicks = 0;
  link.click = function () {
    clicks += 1;
    dispatch(link, "click", { button: 0 });
  };
  env.panel.appendChild(link);

  env.net.confirmAnswer = false;
  const blocked = dispatch(link, "click", { button: 0 });
  assert.equal(blocked.defaultPrevented, true, "the shell navigation is stopped for the prompt");
  assert.equal(env.net.confirmCalls.length, 1);
  assert.equal(clicks, 0, "declining keeps the reader on the page with their drafts");

  const hash = new El("a", { href: "#pipeline-steps" });
  dispatch(hash, "click", { button: 0 });
  assert.equal(env.net.confirmCalls.length, 1, "a same-document hash jump is not leaving");

  env.net.confirmAnswer = true;
  dispatch(link, "click", { button: 0 });
  assert.equal(env.net.confirmCalls.length, 2, "confirming asks exactly once");
  assert.equal(clicks, 1, "the confirmed click proceeds");
  const unload = fireWindow(env, "beforeunload", {});
  assert.equal(unload.defaultPrevented, false, "after confirming, unload does not ask a second time");

  // Browser Back/Forward: swap.js listens to popstate and Breakdown is
  // not one of its excluded paths, so the capture guard must run first.
  const historyEnv = install({ view: "breakdown" });
  historyEnv.make.checked = true;
  dispatch(historyEnv.make, "change");
  let swapRan = false;
  historyEnv.window.addEventListener("popstate", function () { swapRan = true; }, false);
  const before = historyEnv.window.location.href;
  historyEnv.window.location.href = "https://eve.test/industry/pipelines/?job=1&view=plan";
  historyEnv.net.confirmAnswer = false;
  const back = fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 1, "Back asks before swapping away");
  assert.equal(back.stopped, true, "Cancel stops the shell's popstate handler");
  assert.equal(swapRan, false);
  assert.equal(historyEnv.net.replaceStates.length, 1, "the cancelled history entry is restored");
  assert.equal(historyEnv.net.replaceStates[0].url, before);
  assert.equal(historyEnv.window.location.href, before, "the address is the page still on screen");

  historyEnv.window.location.href = "https://eve.test/industry/pipelines/?job=1&view=plan";
  historyEnv.net.confirmAnswer = true;
  fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 2);
  assert.equal(swapRan, true, "confirming lets the shell swap the page");
  fireWindow(historyEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(historyEnv.net.confirmCalls.length, 2, "a confirmed leave does not prompt again");

  const hashEnv = install({ view: "breakdown" });
  hashEnv.make.checked = true;
  dispatch(hashEnv.make, "change");
  hashEnv.window.location.href = "https://eve.test/industry/pipelines/?job=1&view=breakdown#pipeline-steps";
  fireWindow(hashEnv, "popstate", { state: { esSwap: 1, scroll: 0 } });
  assert.equal(hashEnv.net.confirmCalls.length, 0, "a same-document hash history move does not prompt");
});

test("external unload warns only while source choices are staged", function () {
  const env = install({ view: "breakdown" });
  assert.equal(fireWindow(env, "beforeunload", {}).defaultPrevented, false, "a clean page unloads quietly");
  env.make.checked = true;
  dispatch(env.make, "change");
  const unload = fireWindow(env, "beforeunload", {});
  assert.equal(unload.defaultPrevented, true);
  assert.equal(unload.returnValue, "", "the browser's own unload prompt is armed");
});

test("the Breakdown Sources controls stay compact and JavaScript-off friendly", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const start = template.indexOf('<h4 class="pipeline-sub-head" id="pipeline-sources">');
  const end = template.indexOf('<div class="tw">', start);
  const sources = template.slice(start, end);
  const options = template.slice(template.indexOf("{{if .Options}}"), template.indexOf("{{else if .Final}}"));
  assert.ok(sources.includes("Choose which ingredients to make or buy"), "the Sources intro is still the Breakdown's");
  assert.ok(!template.includes("Reset choice"), "the reset choice button is gone");
  assert.ok(!template.includes('value="reset_choice"'));
  assert.ok(!template.includes("(unchecked: buy)"), "the unchecked hint is gone");
  assert.ok(options.includes("data-pipeline-make-label"), "the checkbox label has a live text target");
  assert.ok(options.includes("{{if .Made}}Make{{else}}Buy{{end}}"),
    "without JavaScript the compact label shows the saved choice");
  assert.ok(!options.includes("<small>({{.ChoiceSource}})</small>"),
    "the verbose choice source is not shown beside the checkbox");
  assert.ok(options.includes('title="{{.ChoiceSource}}"'), "it is kept as a title instead");
  assert.ok(options.includes("<noscript>") && options.includes('value="make"') && options.includes('value="buy"'),
    "the Make/Buy buttons still work with JavaScript off");
});

test("an override posts every value, blanks included", function () {
  const env = install({ view: "breakdown" });
  env.me.value = "8";
  env.maxRuns.value = "4";
  env.facility.value = "0";
  dispatch(env.override, "submit", { submitter: env.overrideSave });
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "override");
  assert.equal(posted.get("target_id"), "0");
  assert.equal(posted.get("product_id"), "93001");
  assert.equal(posted.get("me"), "8");
  assert.equal(posted.get("te"), "", "a blank resets to the copied default");
  assert.equal(posted.get("max_runs"), "4");
  assert.equal(posted.get("facility"), "0", "facility 0 is automatic");
  assert.equal(posted.get("decryptor"), "");
  assert.equal(posted.get("origin"), "");
});

test("a line action posts the saved keys and the pressed button", function () {
  const env = install();
  const event = dispatch(env.first.form, "submit", { submitter: env.first.finish });
  assert.equal(event.defaultPrevented, true, "the form is posted here, not by the browser");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "line");
  assert.equal(posted.get("job_id"), "1");
  assert.equal(posted.get("step_key"), "root:587");
  assert.equal(posted.get("line_key"), "step");
  assert.equal(posted.get("signature"), "sig");
  assert.equal(posted.get("revision"), "5");
  assert.equal(posted.get("line_action"), "finish", "the button that was pressed decides the action");
  assert.equal(posted.get("progress_response"), "1", "Plan line actions ask for the lightweight progress answer");
  assert.equal(posted.get("note"), null, "a line carries no note of its own");
});

function progressFact(dl, label) {
  const divs = dl.querySelectorAll("div");
  for (const div of divs) {
    const dt = div.querySelector("dt");
    if (dt && dt.textContent.trim() === label) return div.querySelector("dd");
  }
  return null;
}

function progressPayload(overrides) {
  const base = {
    revision: "6",
    job_id: "1",
    step_key: "root:587",
    status: "finished",
    started_at: "2026-09-12T09:00:00Z",
    finished_at: "2026-09-12T10:00:00Z",
  };
  return JSON.stringify(Object.assign(base, overrides || {}));
}

function tileValueText(panel, name) {
  const tile = panel.querySelector('[data-pipeline-tile="' + name + '"]');
  return tile ? tile.querySelector(".l-stat-value").textContent : null;
}

test("a successful line action applies its JSON progress answer in place", async function () {
  const env = install({ planSort: "actionable" });
  env.filter.value = "finished";
  dispatch(env.filter, "input");
  assert.equal(env.first.row.hidden, true, "nothing finished matches the filter yet");
  assert.equal(env.panelNone.hidden, false);

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse(progressPayload(), "application/json"));
  await flush();

  assert.equal(env.net.requests.length, 1, "the answer is applied without a second read-back request");
  assert.deepEqual(env.doc.dispatched, ["evesynapse:content-mutated"], "fetched pages are invalidated");
  assert.equal(document.querySelector("[data-pipeline-panel]"), env.panel, "the panel is not swapped");
  assert.equal(env.panel.getAttribute("aria-busy"), null, "the panel is usable again");
  assert.ok(values(env.doc).length > 0 && values(env.doc).every(function (value) { return value === "6"; }),
    "every form carries the new revision");

  assert.equal(env.first.row.getAttribute("data-pipeline-status"), "finished");
  assert.equal(env.first.row.getAttribute("data-pipeline-line-state"), "finished");
  assert.equal(env.first.row.getAttribute("data-pipeline-tone"), "finished-short");
  assert.match(env.first.row.getAttribute("data-search"), /finished/);
  assert.doesNotMatch(env.first.row.getAttribute("data-search"), /not started/);
  assert.equal(env.first.row.hidden, false, "the active filter sees the updated search text");
  assert.equal(env.groups[0].hidden, false);
  assert.equal(env.panelNone.hidden, true);

  assert.equal(env.first.statusButton.className, "pipeline-status is-finished pipeline-plan-status");
  assert.equal(env.first.statusButton.textContent, "Finished");
  assert.equal(env.first.statusButton.getAttribute("aria-label"), "Finished status for Rifter");
  assert.equal(progressFact(env.first.statusFacts, "Manual status").textContent, "Finished");
  assert.equal(progressFact(env.first.statusFacts, "Plan").textContent, "Finished · runs remaining");
  assert.equal(progressFact(env.first.statusFacts, "State").textContent, "Finished");
  const started = progressFact(env.first.statusFacts, "Started").querySelector("time");
  assert.equal(started.getAttribute("datetime"), "2026-09-12T09:00:00Z");
  assert.equal(started.getAttribute("data-local-time"), "2026-09-12T09:00:00Z");
  const finished = progressFact(env.first.statusFacts, "Finished").querySelector("time");
  assert.equal(finished.getAttribute("datetime"), "2026-09-12T10:00:00Z");

  const buttons = env.first.form.querySelectorAll('button[name="line_action"]');
  assert.deepEqual(buttons.map(function (button) { return button.value; }), ["reset"],
    "only Reset remains on a finished row");
  assert.equal(buttons[0].getAttribute("aria-label"), "Reset Rifter");
  assert.equal(buttons[0].focused, true, "focus moves to the remaining action");

  const group = env.groups[0];
  assert.equal(group.querySelector(".pipeline-group-progress-text").textContent, "1/1 · 100%");
  assert.equal(group.querySelector(".pipeline-group-summary").textContent, "1 finished");
  assert.match(group.querySelector(".pipeline-group-meter-fill").className, /gw-h1/);
  assert.equal(group.querySelector(".pipeline-group-meter").getAttribute("aria-label"),
    "1 of 1 step finished, 100 percent of the work done");
  assert.equal(group.querySelector("[data-pipeline-group-finish-count]").textContent,
    "Finish stock-covered steps", "the finished step is no longer finishable");

  const tiles = {
    percent: tileValueText(env.panel, "percent"),
    finished: tileValueText(env.panel, "finished"),
    started: tileValueText(env.panel, "started"),
  };
  assert.deepEqual(tiles, { percent: "40%", finished: "1", started: "1" },
    "tiles use the time-weighted progress across the plan");

  const jobItem = env.list.children[0];
  assert.equal(jobItem._progressText.textContent, "1 / 2 steps · 40% of work · 1 running");
  assert.equal(jobItem._meterFill.className, "pipeline-meter-fill gw gw-t4");
  assert.equal(jobItem._meter.getAttribute("aria-label"), "1 of 2 steps finished, 40 percent of the work done");
});

test("a successful Reset clears status, buttons, tooltip facts and timestamps in place", async function () {
  const env = install({
    firstStatus: "finished",
    firstStartedAt: "2026-09-12T09:00:00Z",
    firstFinishedAt: "2026-09-12T10:00:00Z",
  });
  assert.equal(progressFact(env.first.statusFacts, "Finished").querySelector("time").getAttribute("datetime"),
    "2026-09-12T10:00:00Z");

  dispatch(env.first.form, "submit", { submitter: env.first.reset });
  env.net.requests[0].resolve(okResponse(progressPayload({
    status: "not_started", started_at: null, finished_at: null,
  }), "application/json"));
  await flush();

  assert.equal(env.net.requests.length, 1);
  assert.equal(env.first.row.getAttribute("data-pipeline-status"), "not_started");
  assert.equal(env.first.row.getAttribute("data-pipeline-line-state"), "actionable");
  assert.equal(env.first.row.getAttribute("data-pipeline-tone"), "startable-all");
  assert.equal(env.first.statusButton.textContent, "Not started");
  assert.equal(env.first.statusButton.className, "pipeline-status is-not_started pipeline-plan-status");
  assert.equal(progressFact(env.first.statusFacts, "Manual status").textContent, "Not started");
  assert.equal(progressFact(env.first.statusFacts, "Plan").textContent, "Runs remaining · can start all runs");
  assert.equal(progressFact(env.first.statusFacts, "State").textContent, "Actionable");
  assert.equal(progressFact(env.first.statusFacts, "Started"), null, "reset removes the started timestamp");
  assert.equal(progressFact(env.first.statusFacts, "Finished"), null, "reset removes the finished timestamp");
  const buttons = env.first.form.querySelectorAll('button[name="line_action"]');
  assert.deepEqual(buttons.map(function (button) { return button.value; }), ["start", "finish"]);
  assert.equal(buttons[0].focused, true, "focus lands on the Start action");
  assert.equal(env.groups[0].querySelector(".pipeline-group-progress-text").textContent, "0/1 · 0%");
  assert.equal(env.groups[0].querySelector(".pipeline-group-summary").textContent, "1 actionable");
  assert.equal(env.groups[0].querySelector("[data-pipeline-group-finish-count]").textContent,
    "Finish stock-covered steps (1)", "the reset step is finishable again");
  assert.equal(tileValueText(env.panel, "started"), "1");
  assert.equal(env.list.children[0]._progressText.textContent, "0 / 2 steps · 0% of work · 1 running");
});

test("a covered step's Supply tooltip fact follows its manual status", async function () {
  const env = install({
    firstStatus: "started",
    firstCovered: true,
    firstStartedAt: "2026-09-12T09:00:00Z",
  });
  const supplyText = "Covered: selected stock or incoming supply covers this step";
  assert.equal(progressFact(env.first.statusFacts, "Supply").textContent, supplyText,
    "a started covered step explains its coverage");

  dispatch(env.first.form, "submit", { submitter: env.first.reset });
  env.net.requests[0].resolve(okResponse(progressPayload({
    status: "not_started", started_at: null, finished_at: null,
  }), "application/json"));
  await flush();
  assert.equal(env.first.row.getAttribute("data-pipeline-line-state"), "covered");
  assert.equal(progressFact(env.first.statusFacts, "Supply"), null,
    "resetting to a covered not-started step removes the Supply fact");

  let start = env.first.form.querySelector('button[name="line_action"]');
  assert.equal(start.value, "start");
  dispatch(env.first.form, "submit", { submitter: start });
  env.net.requests[1].resolve(okResponse(progressPayload({
    revision: "7", status: "started", started_at: "2026-09-12T09:05:00Z", finished_at: null,
  }), "application/json"));
  await flush();
  assert.equal(progressFact(env.first.statusFacts, "Supply").textContent, supplyText,
    "starting the covered step brings the Supply fact back");

  const finish = env.first.form.querySelector('button[name="line_action"][value="finish"]');
  dispatch(env.first.form, "submit", { submitter: finish });
  env.net.requests[2].resolve(okResponse(progressPayload({
    revision: "8", status: "finished", started_at: "2026-09-12T09:05:00Z", finished_at: "2026-09-12T10:05:00Z",
  }), "application/json"));
  await flush();
  assert.equal(progressFact(env.first.statusFacts, "Supply").textContent, supplyText,
    "finishing the covered step keeps the Supply fact");
});

test("a successful line action re-sorts its group for the active Plan sort", async function () {
  const env = install({ planSort: "actionable" });
  env.groups[0].appendChild(env.second.row);
  const before = env.groups[0].querySelectorAll("tr.pipeline-line[data-pipeline-status]");
  assert.deepEqual(before, [env.first.row, env.second.row], "actionable ranks before running");

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse(progressPayload(), "application/json"));
  await flush();

  const after = env.groups[0].querySelectorAll("tr.pipeline-line[data-pipeline-status]");
  assert.deepEqual(after, [env.second.row, env.first.row],
    "the finished row moves below the still-running one");
});

test("a successful line action leaves other groups' progress and order alone", async function () {
  const env = install({ planSort: "actionable" });
  const third = lineRow({
    name: "Third", status: "not_started", seconds: 100, product: "999",
    stepKey: "root:999", lineKey: "step", revision: "5", jobID: "1",
    groupMode: "grouped", planSort: "actionable",
  });
  const fourth = lineRow({
    name: "Fourth", status: "started", seconds: 100, product: "998",
    stepKey: "root:998", lineKey: "step", revision: "5", jobID: "1",
    groupMode: "grouped", planSort: "actionable",
  });
  const other = env.groups[1];
  other.appendChild(fourth.row);
  other.appendChild(third.row);
  const beforeSummary = other.querySelector(".pipeline-group-summary").textContent;
  const beforeProgress = other.querySelector(".pipeline-group-progress-text").textContent;

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse(progressPayload(), "application/json"));
  await flush();

  assert.equal(other.querySelector(".pipeline-group-summary").textContent, beforeSummary,
    "another group's state counts are not recomputed");
  assert.equal(other.querySelector(".pipeline-group-progress-text").textContent, beforeProgress,
    "another group's progress is not recomputed");
  assert.deepEqual(other.querySelectorAll("tr.pipeline-line[data-pipeline-status]"),
    [env.second.row, fourth.row, third.row], "another group's row order is not sorted again");
});

test("a JSON progress answer beyond the safe integer range keeps its revision exact", async function () {
  const big = "9007199254740993";
  const env = install({ revision: big });
  dispatch(env.first.form, "submit", { submitter: env.first.start });
  assert.equal(bodyOf(env.net.requests[0]).get("revision"), big);
  env.net.requests[0].resolve(okResponse(
    '{"revision":"9007199254740994","job_id":"1","step_key":"root:587","status":"started","started_at":"2026-09-12T09:00:00Z","finished_at":null}',
    "application/json"));
  await flush();

  assert.equal(env.net.requests.length, 1, "the exact revision answer is applied in place");
  assert.ok(values(env.doc).length > 0 && values(env.doc).every(function (value) { return value === "9007199254740994"; }));
  assert.equal(env.first.row.getAttribute("data-pipeline-status"), "started");
  const buttons = env.first.form.querySelectorAll('button[name="line_action"]');
  assert.deepEqual(buttons.map(function (button) { return button.value; }), ["finish", "reset"]);
  assert.equal(buttons[0].focused, true);
});

test("a JSON progress answer that cannot be applied falls back to the HTML read-back", async function () {
  const cases = [
    { name: "malformed JSON", body: "{", mutate: function () {} },
    { name: "wrong revision", body: progressPayload({ revision: "7" }), mutate: function () {} },
    { name: "wrong job", body: progressPayload({ job_id: "2" }), mutate: function () {} },
    { name: "wrong step", body: progressPayload({ step_key: "root:11400" }), mutate: function () {} },
    { name: "unknown status", body: progressPayload({ status: "bogus" }), mutate: function () {} },
    {
      name: "missing variant metadata",
      body: progressPayload(),
      mutate: function (env) {
        const node = env.first.row.querySelector('[data-pipeline-variant="finished"]');
        if (node) node.remove();
      },
    },
  ];
  for (const testCase of cases) {
    const next = new Doc();
    const fresh = buildPage(next, { revision: "6" });
    const env = install({ next: next });
    testCase.mutate(env);
    dispatch(env.first.form, "submit", { submitter: env.first.finish });
    env.net.requests[0].resolve(okResponse(testCase.body, "application/json"));
    await flush();
    assert.equal(env.net.requests.length, 2, testCase.name + ": falls back to one read-back GET");
    assert.match(env.net.requests[1].url, /\/industry\/pipelines\/\?job=1/, testCase.name + ": reads the job page");
    env.net.requests[1].resolve(okResponse("<html></html>", "text/html"));
    await flush();
    assert.equal(document.querySelector("[data-pipeline-panel]"), fresh.panel,
      testCase.name + ": the HTML answer is swapped in");
    assert.equal(document.querySelector("[data-pipeline-error]"), null, testCase.name + ": no false error");
  }
});

test("the job note is saved with the job and the saved copy is what shows", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6", jobNote: "stored by the server" });
  const env = install({ next: next });

  env.noteBox.value = "typed";
  dispatch(env.noteBox, "input");
  const event = dispatch(env.note, "submit", { submitter: env.noteButton });
  assert.equal(event.defaultPrevented, true);
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "job_note");
  assert.equal(posted.get("job_note"), "typed");

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();
  assert.equal(fresh.noteBox.value, "stored by the server",
    "an explicitly saved note is not overwritten by the draft it was typed into");
  assert.equal(fresh.noteButton.focused, true, "the focus returns to the control that was pressed");
});

test("an unsaved field survives a swap, and an untouched one takes the server's value", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  fresh.me.value = "server me";
  fresh.te.value = "server te";
  const env = install({ view: "breakdown", next: next });

  env.me.value = "typed me";
  dispatch(env.me, "input");
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const fields = document.querySelectorAll("[data-pipeline-draft]");
  assert.equal(fields[0].value, "typed me", "the field the reader changed is not thrown away");
  assert.equal(fields[1].value, "server te", "the one they left alone shows what the server rendered");
});

test("an override choice survives a swap, and an untouched one takes the server's", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  fresh.decryptor.value = "0"; // what the server renders for the one the reader left alone
  const env = install({ view: "breakdown", next: next });

  env.facility.value = "42";
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const sided = document.querySelectorAll("[data-pipeline-draft]");
  const facility = sided.filter(function (el) { return el.name === "facility"; })[0];
  const decryptor = sided.filter(function (el) { return el.name === "decryptor"; })[0];
  assert.equal(facility.value, "42", "a choice the reader made is not thrown away with the old rows");
  assert.equal(decryptor.value, "0", "and the one they left alone shows what the server rendered");
});

test("a pick for a recipe that cannot be invented shows no invention controls", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true }] });
  const pick = new El("button", {
    type: "button",
    "data-pipeline-pick": "",
    "data-product": "92001",
    "data-kind": "blueprint",
    "data-recipe": "91003",
    "data-name": "Plain blueprint",
    "data-inventable": "false",
    "data-max-runs": "0",
  });
  env.page.appendChild(pick);
  dispatch(pick, "click");

  const added = env.container.children[1];
  assert.equal(added.querySelector("[data-target-decryptor]").hidden, true, "no decryptor for a recipe that cannot be invented");
  assert.equal(added.querySelector("[data-target-origin]").hidden, true, "and no origin either");
  assert.equal(added.querySelector('[name="runs"]').value, "1", "a cap of zero leaves the card's own runs alone");
});

test("a pick that has no production site says so instead of offering one", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter" }] });
  const pick = new El("button", {
    type: "button",
    "data-pipeline-pick": "",
    "data-product": "2268",
    "data-kind": "planetary",
    "data-recipe": "65",
    "data-name": "Superconductors",
    "data-inventable": "false",
  });
  env.page.appendChild(pick);
  dispatch(pick, "click");

  const added = env.container.children[1];
  assert.equal(added.querySelector('[name="target_facility"]').parentNode.hidden, true, "no site to choose");
  assert.equal(added.querySelector("[data-target-nofacility]").hidden, false, "and the card says why");
});

test("a server-rendered match carries its origins beside the button", function () {
  const env = install();
  const list = new El("ul", { class: "pipeline-pick-origins", "data-pipeline-pick-origins": "", hidden: "" });
  const relic = new El("li", { "data-id": "30752", "data-name": "Intact Relic" });
  list.appendChild(relic);
  const holder = new El("div");
  const pick = new El("button", {
    type: "button",
    "data-pipeline-pick": "",
    "data-product": "11400",
    "data-kind": "blueprint",
    "data-recipe": "11401",
    "data-name": "Jaguar",
    "data-inventable": "true",
    "data-max-runs": "12",
  });
  holder.append(pick, list);
  env.page.appendChild(holder);

  dispatch(pick, "click");
  const added = env.container.children[2];
  assert.equal(added.querySelector('[name="target_origin"]').children.length, 2);
  assert.equal(added.querySelector('[name="target_origin"]').children[1].value, "30752");
  assert.equal(added.querySelector('[name="runs"]').value, "12");
});

test("a save that cannot be re-read is reported and the plan comes back", async function () {
  const env = install();
  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("{}", "application/json"));
  await flush();
  env.net.requests[1].resolve(failResponse());
  await flush();
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /could not be reloaded/);
  assert.equal(env.panel.hasAttribute("aria-busy"), false, "the reader is not locked out of the page");
  assert.equal(env.first.finish.disabled, false, "the controls come back");
});

test("the last failure's advice goes once the reader starts again", async function () {
  const env = install();
  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(failResponse());
  await flush();
  assert.ok(env.panel.querySelector("[data-pipeline-error]"), "the refusal is shown");

  env.noteBox.value = "typed again";
  dispatch(env.noteBox, "input");
  assert.equal(env.panel.querySelector("[data-pipeline-error]"), null,
    "advice about the last attempt is gone once the reader moves on");
});

test("an answer that arrives after the reader moved to another job changes nothing", async function () {
  const next = new Doc();
  buildPage(next, { revision: "6" });
  const env = install({ next: next });
  env.noteBox.value = "typed on this job";
  dispatch(env.noteBox, "input");
  dispatch(env.first.form, "submit", { submitter: env.first.finish });

  // The reader opens another job while that is still in flight. Its
  // panel has the very same line keys.
  const other = new Doc();
  const elsewhere = buildPage(other, { jobID: "2", revision: "6" });
  env.panel.replaceWith(elsewhere.panel);
  const queue = document.querySelector("[data-pipeline-jobs]");
  const revisions = values(document);

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-panel]"), elsewhere.panel, "the other job's view is left alone");
  assert.equal(document.querySelector("[data-pipeline-jobs]"), queue, "and so is its queue");
  assert.deepEqual(values(document), revisions, "no revision field is synced past the page the reader is on");
  assert.equal(elsewhere.noteBox.value, "", "a draft typed on one job never lands on another");
  assert.match(elsewhere.panel.querySelector("[data-pipeline-error]").textContent, /left|reload/i,
    "the reader is told to reload");
  assert.equal(elsewhere.panel.hasAttribute("aria-busy"), false, "a panel this save never disabled is not touched");
});

test("an answer for a queue that moved on changes nothing", async function () {
  const next = new Doc();
  buildPage(next, { revision: "7" }); // one more edit than this save expected
  const env = install({ next: next });
  const revisions = values(document);

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-panel]"), env.panel, "the view on screen stands");
  assert.deepEqual(values(document), revisions, "and no stale revision is written into the forms");
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /queue changed.*reload/i);
});

test("an answer for another job is refused", async function () {
  const next = new Doc();
  buildPage(next, { revision: "6", jobID: "2" });
  const env = install({ next: next });

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-panel]"), env.panel, "the view on screen stands");
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /another job.*reload/i);
});

test("target add and remove answers are accepted on views whose panel carries no job fields", async function () {
  for (const view of ["purchase", "preparation"]) {
    for (const action of ["remove", "add"]) {
      const next = new Doc();
      buildPage(next, {
        view: view,
        revision: "6",
        cardsPanel: {
          revision: "6",
          view: view,
          cards: action === "remove"
            ? [{ id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" }]
            : [
              { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6" },
              { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
              { id: "79", product: "92001", recipe: "91001", name: "Added product", runs: "1", lines: "1", total: "1" },
            ],
        },
      });
      const freshPanel = next.querySelector("[data-pipeline-panel]");
      assert.equal(freshPanel.querySelector('[name="job_id"]'), null, view + ": fixture panel has no job field");
      assert.equal(freshPanel.querySelector('[name="revision"]'), null, view + ": fixture panel has no revision field");
      const env = install({ view: view, next: next });
      if (action === "remove") {
        dispatch(env.cardItems[0].remove, "click");
      } else {
        const pick = new El("button", {
          type: "button", "data-pipeline-card-pick": "", "data-product": "92001",
          "data-kind": "blueprint", "data-recipe": "91001", "data-name": "Added product",
        });
        env.cardSearchResults.appendChild(pick);
        dispatch(pick, "click");
      }
      assert.equal(bodyOf(env.net.requests[0]).get("action"), "update");
      env.net.requests[0].resolve(okResponse("<html></html>"));
      await flush();
      assert.equal(document.querySelector("[data-pipeline-panel]"), freshPanel,
        view + " " + action + ": the same job's answer is swapped in");
      assert.equal(document.querySelector("[data-pipeline-error]"), null,
        view + " " + action + ": no false refusal");
    }
  }
});

test("mismatched job and revision answers are still refused on views without panel job fields", async function () {
  for (const view of ["purchase", "preparation"]) {
    const otherJob = new Doc();
    buildPage(otherJob, { view: view, revision: "6", jobID: "2" });
    const wrongJob = install({ view: view, next: otherJob });
    dispatch(wrongJob.cardItems[0].remove, "click");
    wrongJob.net.requests[0].resolve(okResponse("<html></html>"));
    await flush();
    assert.equal(document.querySelector("[data-pipeline-panel]"), wrongJob.panel, view + ": another job's view stands");
    assert.match(wrongJob.cardsPanel.querySelector("[data-pipeline-error]").textContent, /another job.*reload/i);

    const staleQueue = new Doc();
    buildPage(staleQueue, { view: view, revision: "7" });
    const movedOn = install({ view: view, next: staleQueue });
    dispatch(movedOn.cardItems[0].remove, "click");
    movedOn.net.requests[0].resolve(okResponse("<html></html>"));
    await flush();
    assert.equal(document.querySelector("[data-pipeline-panel]"), movedOn.panel, view + ": a stale queue's view stands");
    assert.match(movedOn.cardsPanel.querySelector("[data-pipeline-error]").textContent, /queue changed.*reload/i);
  }
});

test("a revision beyond the safe integer range is compared exactly", async function () {
  const big = "9007199254740993";
  const next = new Doc();
  buildPage(next, { revision: "9007199254740994" });
  const env = install({ next: next });
  document.querySelectorAll('input[name="revision"]').forEach(function (input) { input.value = big; });

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  assert.equal(bodyOf(env.net.requests[0]).get("revision"), big);
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(env.panel.parentNode, null, "the one-step answer is accepted and swapped in");
  assert.equal(document.querySelector('input[name="revision"]').value, "9007199254740994",
    "the revision is carried as it was written, not rounded");
});

test("moving a target changes the order the form posts and keeps the focus on that card", function () {
  const env = install();
  assert.deepEqual(env.container.children.map(function (row) { return row.querySelector('[name="product_id"]').value; }),
    ["587", "11400"]);
  assert.equal(env.cards[0].up.disabled, true, "the first target cannot move up");

  dispatch(env.cards[1].up, "click");
  assert.deepEqual(env.container.children.map(function (row) { return row.querySelector('[name="product_id"]').value; }),
    ["11400", "587"], "the cards are reordered in the document, which is the order the form posts");
  assert.deepEqual(env.container.children.map(function (row) { return row.querySelector('[name="target_id"]').value; }),
    ["78", "77"], "each saved id stays with its own target");
  assert.equal(env.cards[1].up.disabled, true, "the card is at the top, so its up control is spent");
  assert.equal(env.cards[1].down.focused, true,
    "the focus goes to the control on that card that still works, not to nothing");
});

test("a picked product fills a blank card, takes the copied cap and never carries an id", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter" }, {}] });
  assert.equal(env.cards[1].row.hidden, true, "a card with no product is not shown");

  const pick = new El("button", {
    type: "button",
    "data-pipeline-pick": "",
    "data-product": "11400",
    "data-kind": "blueprint",
    "data-recipe": "11401",
    "data-name": "Jaguar",
    "data-inventable": "true",
    "data-max-runs": "12",
    "data-origins": JSON.stringify([{ ID: 30752, Name: "Intact Relic" }]),
  });
  env.page.appendChild(pick);
  dispatch(pick, "click");

  assert.equal(env.cards[1].row.hidden, false);
  assert.equal(env.cards[1].product.value, "11400");
  assert.equal(env.cards[1].recipe.value, "11401");
  assert.equal(env.cards[1].id.value, "", "a new target is added, not an existing one moved");
  assert.equal(env.cards[1].runs.value, "12", "the copied maximum runs initialises a new card");
  assert.equal(env.cards[1].origin.children.length, 2, "the card offers the recipe's own origins");
  assert.equal(env.cards[1].origin.children[1].value, "30752");
  assert.equal(env.container.children.length, 2, "a blank card is filled before another is made");
  assert.equal(env.empty.hidden, true, "the empty-state line goes once a product is chosen");
});

test("a picked formula locks the efficiencies a formula does not take", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", me: "10", te: "20" }] });
  const pick = new El("button", {
    type: "button",
    "data-pipeline-pick": "",
    "data-product": "92001",
    "data-kind": "reaction",
    "data-recipe": "91002",
    "data-name": "Test Reaction Product",
    "data-inventable": "false",
  });
  env.page.appendChild(pick);
  dispatch(pick, "click");

  const added = env.container.children[1];
  assert.equal(added.querySelector('[name="recipe_kind"]').value, "reaction");
  assert.equal(added.querySelector('[name="target_me"]').value, "", "a formula posts no material efficiency");
  assert.equal(added.querySelector('[name="target_me"]').readOnly, true);
  assert.equal(added.querySelector('[name="target_te"]').readOnly, true);
  assert.equal(added.querySelector("[data-target-efficiency]").hidden, true);
  assert.equal(added.querySelector("[data-target-fixed]").hidden, false, "and says why");
});

test("adding a card clones the fields but not the saved identity", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3" }] });
  dispatch(env.add, "click");
  assert.equal(env.container.children.length, 2);
  const added = env.container.children[1];
  assert.equal(added.querySelector('[name="target_id"]').value, "");
  assert.equal(added.querySelector('[name="product_id"]').value, "");
  assert.equal(added.querySelector('[name="recipe_id"]').value, "");
  assert.equal(added.querySelector('[name="runs"]').value, "1", "a new card starts from the defaults");
  assert.equal(added.querySelector('[name="target_facility"]').value, "");
  assert.equal(added.querySelector('[name="target_origin"]').value, "");
  assert.equal(added.hidden, false);
  assert.equal(added.querySelector("details").open, true, "the fields to fill are open");
});

test("removing the last card's product clears its saved id", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter" }] });
  dispatch(env.cards[0].remove, "click");
  const row = env.container.children[0];
  assert.equal(env.container.children.length, 1, "the only card stays, emptied");
  assert.equal(row.hidden, true);
  assert.equal(row.querySelector('[name="product_id"]').value, "");
  assert.equal(row.querySelector('[name="target_id"]').value, "");
  assert.equal(env.empty.hidden, false, "the empty-state line comes back");
});

test("the search asks for this job's recipes", async function () {
  const env = install();
  const job = env.search.querySelector('[name="job"]');
  job.value = "1";
  env.search.querySelector('[name="find"]').value = "rifter";
  const event = dispatch(env.search, "submit");
  assert.equal(event.defaultPrevented, true, "the search runs here, not as a page load");
  assert.match(env.net.requests[0].url, /^\/industry\/pipelines\/search\?q=rifter&job=1$/);

  env.net.requests[0].resolve({
    ok: true,
    json() {
      return Promise.resolve([{
        ProductID: 587, Name: "Rifter", Kind: "blueprint", RecipeID: 691, Inventable: true,
        MaxRuns: 6, Origins: [{ ID: 30752, Name: "Intact Relic" }],
      }]);
    },
  });
  await flush();

  const pick = env.results.querySelector("[data-pipeline-pick]");
  assert.ok(pick, "the match can be added");
  assert.equal(pick.dataset.maxRuns, "6");
  assert.deepEqual(JSON.parse(pick.dataset.origins), [{ ID: 30752, Name: "Intact Relic" }]);
});

test("shortening the query below the minimum clears the results and drops a late answer", async function () {
  const env = install();
  const find = env.search.querySelector('[name="find"]');
  find.value = "rifter";
  dispatch(env.search, "submit");
  const pending = env.net.requests[0];

  find.value = "r";
  dispatch(find, "input");
  assert.equal(env.results.hidden, true, "results for a query that is no longer typed are not left up");
  assert.equal(env.results.children.length, 0);

  pending.resolve({
    ok: true,
    json() { return Promise.resolve([{ ProductID: 587, Name: "Rifter", Kind: "blueprint", RecipeID: 691, Inventable: true }]); },
  });
  await flush();
  assert.equal(env.results.querySelector("[data-pipeline-pick]"), null,
    "an answer for the abandoned query does not come back");

  find.value = "x";
  dispatch(env.search, "submit");
  assert.equal(env.net.requests.length, 1, "a query under the minimum is not searched");
  assert.equal(env.results.hidden, true);
});

test("a line whose action no longer applies keeps the focus on one that does", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  fresh.first.start.remove();
  const env = install({ next: next });

  dispatch(env.first.form, "submit", { submitter: env.first.start });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(fresh.first.start.parentNode, null, "the pressed control is gone from the new plan");
  assert.equal(fresh.first.finish.focused, true,
    "so the focus goes to the action on that line that still exists");
});

test("a Make box that belongs to no source form changes nothing", function () {
  const env = install();
  const stray = new El("input", { type: "checkbox", "data-pipeline-make": "" });
  stray.type = "checkbox";
  env.page.appendChild(stray);
  stray.checked = true;
  assert.doesNotThrow(function () { dispatch(stray, "change"); });
  assert.equal(env.net.requests.length, 0, "there is no form to save");
});

test("folded and unfolded cards are restored after a panel swap", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  const env = install({ view: "breakdown", next: next });

  env.card.open = false;
  env.overrides.open = true;

  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(fresh.card.open, false, "a card the reader folded stays folded");
  assert.equal(fresh.overrides.open, true, "and one they opened stays open");
});

test("every hook the script reaches for is rendered by the page template", function () {
  const script = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.js"), "utf8");
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const pattern = new RegExp('(?:querySelectorAll|querySelector|matches|closest)\\(\\s*"([^"]+)"', "g");
  const selectors = new Set();
  let found;
  while ((found = pattern.exec(script))) selectors.add(found[1]);

  // Written by the script itself, so the page never renders them.
  const scriptOwned = new Set([
    "data-pipeline-error", "data-pipeline-bound",
    "data-pipeline-unsaved", "data-pipeline-unsaved-save",
    "data-pipeline-card-pick",
  ]);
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
  assert.deepEqual(Array.from(new Set(missing)), [],
    "the script looks for markup the template does not render");
});

test("a successful save tells the shell its fetched pages are stale", async function () {
  const next = new Doc();
  buildPage(next, { view: "breakdown", revision: "6" });
  const env = install({ view: "breakdown", next: next });

  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  assert.deepEqual(env.doc.dispatched, [], "nothing has changed yet");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.deepEqual(env.doc.dispatched, ["evesynapse:content-mutated"],
    "a navigation back to a page fetched before this save must not restore the old revision");
});

test("a save that changed the server but could not be re-read still invalidates", async function () {
  const env = install();
  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("{}", "application/json"));
  await flush();
  env.net.requests[1].resolve(failResponse());
  await flush();

  assert.deepEqual(env.doc.dispatched, ["evesynapse:content-mutated"]);
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /could not be reloaded/);
});

test("a save the server refused leaves the shell's fetched pages alone", async function () {
  const env = install();
  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(failResponse());
  await flush();

  assert.deepEqual(env.doc.dispatched, [], "nothing changed, so nothing cached is wrong");
});

test("a group whose lines all miss is hidden with them", function () {
  const env = install();
  env.filter.value = "jaguar";
  dispatch(env.filter, "input");
  assert.equal(env.groups[0].hidden, true, "no heading is left over an empty group");
  assert.equal(env.groups[1].hidden, false, "the group that still has a line stands");
  assert.equal(env.panelNone.hidden, true, "and the table is not reported empty");
});

test("matching by product keeps that line's group heading", function () {
  const env = install();
  env.filter.value = "jaguar";
  dispatch(env.filter, "input");
  assert.equal(env.groups[0].hidden, true, "the group with no matching line goes");
  assert.equal(env.groups[1].hidden, false, "the heading stays with its matching line");
  assert.deepEqual(env.groups.map(function (group) { return group.children[0].hidden; }), [false, false],
    "a heading is never filtered out on its own account");
});

test("a group name is searchable, and finds its lines", function () {
  const env = install();
  env.filter.value = "intermediates";
  dispatch(env.filter, "input");
  assert.deepEqual([env.first.row.hidden, env.second.row.hidden], [true, false],
    "searching the group's name shows that group's lines");
  assert.equal(env.groups[0].hidden, true);
  assert.equal(env.groups[1].hidden, false);

  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.deepEqual([env.groups[0].hidden, env.groups[1].hidden], [true, true]);
  assert.equal(env.panelNone.hidden, false, "an empty table is not an empty plan");
});

test("group headings and group rows are what the page renders", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  for (const needle of ["data-pipeline-group", "data-pipeline-group-head", 'scope="rowgroup"', "pipeline-group-count",
    "data-pipeline-group-toggle", 'aria-controls="pipeline-group-{{.Coordinate}}"', "{{with .Progress}}"]) {
    assert.ok(template.includes(needle), "the Plan table renders " + needle);
  }
  assert.ok(template.includes("cycles"), "planetary lines are counted in cycles");
});

test("Plan group headers fold and unfold with keyboard-native state", function () {
  const env = install();
  const group = env.groups[0];
  const toggle = group.querySelector("[data-pipeline-group-toggle]");
  assert.ok(toggle, "the group header carries a real button");
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  assert.equal(toggle.getAttribute("aria-controls"), group.id);
  dispatch(toggle, "click");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1");
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  assert.match(toggle.getAttribute("title"), /^Expand /);
  dispatch(toggle, "click");
  assert.equal(group.hasAttribute("data-pipeline-group-collapsed"), false);
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  assert.match(toggle.getAttribute("title"), /^Collapse /);
});

test("folded Plan groups hide lines in table and cards-on layouts", function () {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  assert.ok(css.includes(".pipeline-group[data-pipeline-group-collapsed]:not([data-pipeline-group-filter-open]) > tr.pipeline-line"),
    "the table rule hides folded lines");
  assert.ok(css.includes("#main-content table.pipeline-lines.cards-on > tbody.pipeline-group[data-pipeline-group-collapsed]:not([data-pipeline-group-filter-open]) > tr.pipeline-line:not([hidden])"),
    "the cards-on rule hides folded lines at mobile and desktop widths");
  assert.ok(css.includes("#main-content table.pipeline-lines.cards-on > tbody.pipeline-group[hidden]"),
    "a filtered-out group stays hidden in cards-on mode");
  assert.ok(css.includes("display: none !important;"), "the fold overrides framework card display");
  for (const rule of [
    "@container page (min-width: 60rem) and (max-width: 75rem)",
    ".pipeline-workspace { grid-template-columns: 230px minmax(0, 1fr); gap: 10px; }",
    ".pipeline-plan { padding-inline: 10px; }",
    ".pipeline-lines .pipeline-line-runs small,",
    ".pipeline-lines .pipeline-plan-stock { font-size: var(--fs-xs); }",
    ".pipeline-lines th:first-child,\n  .pipeline-lines td:first-child { min-width: 11rem; }",
  ]) {
    assert.ok(css.includes(rule), "intermediate desktop sizing contains " + rule);
  }
});

test("a folded group stays folded through filters and its matches are revealed", function () {
  const env = install();
  const group = env.groups[1];
  const toggle = group.querySelector("[data-pipeline-group-toggle]");
  dispatch(toggle, "click");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1");

  env.filter.value = "jaguar";
  dispatch(env.filter, "input");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1", "the fold is not rewritten by the filter");
  assert.equal(group.getAttribute("data-pipeline-group-filter-open"), "1", "the filter reveals matching lines");
  assert.equal(toggle.getAttribute("aria-expanded"), "true", "revealed lines are announced as open");
  assert.equal(env.second.row.hidden, false);

  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(group.hasAttribute("data-pipeline-group-filter-open"), false);
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1", "clearing the filter restores the fold");
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  assert.equal(env.second.row.hidden, false);
});

test("a panel save keeps each group folded and a filter active", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const env = install({ next: next });
  const toggle = env.groups[1].querySelector("[data-pipeline-group-toggle]");
  dispatch(toggle, "click");
  env.filter.value = "jaguar";
  dispatch(env.filter, "input");

  dispatch(env.first.form, "submit", { submitter: env.first.finish });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const swapped = document.querySelector("[data-pipeline-panel]");
  assert.equal(swapped, fresh.panel);
  const group = fresh.groups[1];
  const freshToggle = group.querySelector("[data-pipeline-group-toggle]");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1", "the swapped group stays folded");
  assert.equal(group.getAttribute("data-pipeline-group-filter-open"), "1", "the retained filter still reveals it");
  assert.equal(freshToggle.getAttribute("aria-expanded"), "true");
  fresh.filter.value = "";
  dispatch(fresh.filter, "input");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1");
  assert.equal(freshToggle.getAttribute("aria-expanded"), "false");
});

test("a Plan dependency jump opens a folded group and reveals its target", function () {
  const env = install();
  const group = env.groups[0];
  const toggle = group.querySelector("[data-pipeline-group-toggle]");
  dispatch(toggle, "click");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1");

  const target = new El("span", { class: "pipeline-anchor", id: "pipeline-plan-key-intermediate:93001" });
  target.hidden = true;
  env.first.row.children[0].appendChild(target);
  const link = new El("a", { href: "#pipeline-plan-key-intermediate%3a93001" });
  env.page.appendChild(link);
  dispatch(link, "click");
  assert.equal(group.hasAttribute("data-pipeline-group-collapsed"), false, "the dependency jump unfolds the group");
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
  assert.equal(target.hidden, false, "the jumped-to line is no longer hidden");

  dispatch(toggle, "click");
  assert.equal(group.getAttribute("data-pipeline-group-collapsed"), "1");
  env.window.location.hash = "#pipeline-plan-key-intermediate%3a93001";
  fireWindow(env, "hashchange", {});
  assert.equal(group.hasAttribute("data-pipeline-group-collapsed"), false, "a deep link unfolds its group too");
  assert.equal(toggle.getAttribute("aria-expanded"), "true");
});

// --- science ---------------------------------------------------

test("a recipe that cannot be invented offers no science mode at all", function () {
  const env = install({ cards: [{ id: "78", product: "11400", recipe: "11401", name: "Jaguar", inventable: false }] });
  assert.equal(env.cards[0].scienceLabel.hidden, true, "no science choice for a recipe that cannot be invented");
  assert.equal(env.cards[0].scienceNote.hidden, true, "and nothing to explain");
});

test("choosing existing copies hides the decryptor and origin but keeps what was chosen", function () {
  const env = install({
    cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true, decryptor: "34201", origin: "30752" }],
  });
  const card = env.cards[0];
  assert.equal(card.decryptorLabel.hidden, false, "an automatic target shows its decryptor");
  card.science.value = "existing";
  dispatch(card.science, "change");

  assert.equal(card.decryptorLabel.hidden, true, "nothing is invented, so there is no decryptor to choose");
  assert.equal(card.originLabel.hidden, true, "and no origin either");
  assert.equal(card.decryptor.value, "34201", "the choice is kept, not thrown away");
  assert.equal(card.origin.value, "30752");
  assert.equal(card.scienceNote.hidden, false);
  assert.match(card.scienceNote.textContent, /skipped/);
  assert.equal(env.net.requests.length, 0, "choosing a mode does not save on its own");

  const posted = new StubFormData(card.row.closest("form") || env.container.parentNode);
  assert.equal(posted.get("target_decryptor"), "34201", "a hidden choice is still posted, so switching back restores it");
  assert.equal(posted.get("target_science_mode"), "existing");
});

test("no decryptor is not the same as skipping invention", function () {
  const env = install({
    cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true, decryptor: "0" }],
  });
  const card = env.cards[0];
  card.science.value = "invent";
  dispatch(card.science, "change");
  assert.equal(card.decryptorLabel.hidden, false, "the attempt still runs, so the decryptor is still a choice");
  assert.equal(card.decryptor.value, "0", "and No decryptor is one of them");
  assert.match(card.scienceNote.textContent, /input BPC runs or the relic/);
});

test("copy is only offered for an origin that can be copied", function () {
  const env = install({
    cards: [{
      id: "77", product: "29984", recipe: "29985", name: "Tengu", inventable: true, origin: "30754",
      origins: [{ ID: "30752", Name: "Intact Relic", CanCopy: true }, { ID: "30754", Name: "Wrecked Relic", CanCopy: false }],
    }],
  });
  const card = env.cards[0];
  const copyOption = Array.prototype.find.call(card.science.children, function (option) { return option.value === "copy"; });
  assert.equal(copyOption.disabled, true, "the wrecked relic cannot be copied");
  card.science.value = "copy";
  dispatch(card.science, "change");
  assert.match(card.scienceNote.textContent, /cannot be copied/);

  card.origin.value = "30752";
  dispatch(card.origin, "change");
  assert.equal(copyOption.disabled, false, "an intact relic can be copied, so the mode opens up");
  assert.doesNotMatch(card.scienceNote.textContent, /cannot be copied/, "and the warning goes");
  assert.match(card.scienceNote.textContent, /copied first/);
});

test("an override's science choice reshapes it and saves nothing", function () {
  const env = install({ view: "breakdown" });
  assert.equal(env.decryptorLabel.hidden, false);
  env.science.value = "existing";
  dispatch(env.science, "change");
  assert.equal(env.decryptorLabel.hidden, true);
  assert.equal(env.originLabel.hidden, true);
  assert.equal(env.decryptor.value, "", "the override's own choice is kept");
  assert.match(env.scienceNote.textContent, /skipped/);
  assert.equal(env.net.requests.length, 0, "an override is saved by its own button, not by choosing");

  env.origin.value = "30754";
  dispatch(env.origin, "change");
  const copyOption = Array.prototype.find.call(env.science.children, function (option) { return option.value === "copy"; });
  assert.equal(copyOption.disabled, true, "the override's origin decides whether Copy is offered");
});

test("a pick carries each origin's copy ability onto the new card", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter" }] });
  const pick = new El("button", {
    type: "button", "data-pipeline-pick": "", "data-product": "29984", "data-kind": "blueprint",
    "data-recipe": "29985", "data-name": "Tengu", "data-inventable": "true",
    "data-origins": JSON.stringify([{ ID: 30752, Name: "Intact Relic", CanCopy: true }, { ID: 30754, Name: "Wrecked Relic", CanCopy: false }]),
  });
  env.page.appendChild(pick);
  dispatch(pick, "click");

  const added = env.container.children[1];
  const origin = added.querySelector('[name="target_origin"]');
  assert.equal(origin.children[1].getAttribute("data-can-copy"), "true");
  assert.equal(origin.children[2].getAttribute("data-can-copy"), "false");
  assert.equal(added.querySelector("[data-target-science]").hidden, false, "an inventable pick offers the science mode");
  assert.equal(added.getAttribute("data-target-product"), "29984", "the card can be found by the science rows");
});

test("a science row points at the target card its own step key names", function () {
  const env = install({
    cards: [
      { id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true },
      { id: "78", product: "587", recipe: "691", name: "Rifter", inventable: true },
    ],
    scienceLink: { stepKey: "target:78", product: "587", recipe: "691" },
  });
  assert.equal(env.scienceLink.getAttribute("href"), "#pipeline-target-78",
    "two targets of the same product are told apart by the step key");
});

test("a science row for an intermediate points at that step's override", function () {
  const env = install({ view: "breakdown", scienceLink: { stepKey: "intermediate:93001", product: "93001", recipe: "91002" } });
  assert.equal(env.scienceLink.getAttribute("href"), "#pipeline-override-93001");
});

test("from the Plan, an intermediate's science row goes to that step in the Breakdown", function () {
  const env = install({ scienceLink: { stepKey: "intermediate:93001", product: "93001", recipe: "91002" } });
  assert.equal(env.scienceLink.getAttribute("href"),
    "https://eve.test/industry/pipelines/?job=1&view=breakdown#pipeline-step-key-intermediate:93001");
});

test("a science row for a target with no card on screen keeps the plain fallback", function () {
  const env = install({ scienceLink: { stepKey: "target:404", product: "587", recipe: "691" } });
  assert.equal(env.scienceLink.getAttribute("href"), "#pipeline-targets");
});

// --- one row per step -----------------------------------------

test("a step is one row with one status and one set of actions", function () {
  const env = install();
  const rows = document.querySelectorAll(".pipeline-line");
  assert.equal(rows.length, 2, "one row per step, with nothing folded under it");
  assert.equal(document.querySelectorAll("[data-pipeline-batch], [data-pipeline-batch-children], [data-pipeline-batch-toggle]").length, 0,
    "there is nothing to expand and no line rows of its own");
  assert.equal(env.first.row.querySelectorAll("[data-pipeline-line]").length, 1, "the whole step has one progress form");
  assert.equal(env.first.form.querySelectorAll('button[name="line_action"]').length, 3,
    "and one Start, Finish and Reset for the step");
  assert.equal(env.first.row.querySelectorAll("[data-pipeline-site]").length, 1,
    "the step's site is chosen in its own cell, not in the progress form");
});

test("a step's actions post the step's own keys", function () {
  const env = install();
  dispatch(env.first.form, "submit", { submitter: env.first.start });
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "line");
  assert.equal(posted.get("step_key"), "root:587");
  assert.equal(posted.get("line_key"), "step", "the whole step is marked, not a slot of it");
  assert.equal(posted.get("line_action"), "start");
});

// --- one site per product, for the whole job ---------------------

test("choosing a site saves the whole job's site for that product at once", function () {
  const env = install();
  env.first.site.select.value = "42";
  dispatch(env.first.site.select, "change");

  assert.equal(env.net.requests.length, 1, "the choice is saved as soon as it is made");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "site");
  assert.equal(posted.get("product_id"), "587", "the product the site belongs to");
  assert.equal(posted.get("facility"), "42", "a positive ID is the saved facility itself");
  assert.equal(posted.get("job_id"), "1");
  assert.equal(posted.get("revision"), "5");
  assert.equal(posted.get("view"), "plan", "the view the reader is on is what is saved");
  assert.equal(env.panel.getAttribute("aria-busy"), "true", "the panel waits for the answer");
});

test("Automatic posts facility 0 rather than an empty field", function () {
  const env = install({ view: "breakdown" });
  env.site.select.value = "0";
  dispatch(env.site.select, "change");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "site");
  assert.equal(posted.get("product_id"), "93001");
  assert.equal(posted.get("facility"), "0");
  assert.equal(posted.get("view"), "breakdown");
});

test("a refused site save shows what is stored, not the choice that was refused", async function () {
  const env = install();
  env.first.site.select.value = "42";
  dispatch(env.first.site.select, "change");
  env.net.requests[0].resolve(failResponse());
  await flush();

  assert.equal(env.first.site.select.value, "0", "the control goes back to the site that is actually saved");
  assert.equal(env.first.site.select.disabled, false, "and the reader can choose again");
  assert.match(env.panel.querySelector("[data-pipeline-error]").textContent, /could not be saved/);
});

test("a saved site reaches the override and the target card, and a stale draft never comes back", async function () {
  const next = new Doc();
  const cards = [{ id: "77", product: "93001", recipe: "91002", name: "Example component" }];
  const fresh = buildPage(next, { view: "breakdown", revision: "6", cards: cards });
  const env = install({ view: "breakdown", next: next, cards: cards });

  // A site typed into the override for that product and never saved.
  env.facility.value = "0";
  dispatch(env.facility, "input");
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const override = document.querySelector(".pipeline-override");
  assert.equal(override.querySelector('[name="facility"]').value, "42",
    "the override says what was saved, not the site typed before the save");
  assert.equal(fresh.override.querySelector('[name="product_id"]').value, "93001",
    "the step it belongs to is the product that was saved");
  const card = document.querySelector("[data-pipeline-target]");
  assert.equal(card.querySelector('[name="target_facility"]').value, "42",
    "the editor's card for that product follows the saved site, so saving it cannot revert the choice");
});

test("a site save leaves the other unsaved fields alone", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  const env = install({ view: "breakdown", next: next });

  env.me.value = "7";
  dispatch(env.me, "input");
  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const drafts = document.querySelectorAll("[data-pipeline-draft]");
  const me = drafts.filter(function (el) { return el.name === "me"; })[0];
  assert.equal(me.value, "7", "an unsaved field of another kind is still the reader's");
  assert.equal(fresh.me.value, "7");
});

test("a site that is not in the list on screen is still selectable after the save", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { view: "breakdown", revision: "6" });
  // The override's own list no longer carries the saved site.
  fresh.facility.querySelectorAll("option").forEach(function (option) {
    if (option.value === "42") option.remove();
  });
  const env = install({ view: "breakdown", next: next });

  env.site.select.value = "42";
  dispatch(env.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const facility = document.querySelector(".pipeline-override").querySelector('[name="facility"]');
  assert.equal(facility.value, "42", "the saved site is shown rather than silently dropped");
  assert.match(facility.querySelectorAll("option")[facility.querySelectorAll("option").length - 1].textContent, /Saved site #42/);
});

test("the focus stays on the site that was used after the panel is swapped in", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const env = install({ next: next });

  env.first.site.select.value = "42";
  dispatch(env.first.site.select, "change");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(fresh.first.site.select.focused, true, "the control the reader used keeps the focus");
});

test("two targets of one product keep their own site control", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const env = install({ next: next });
  // A second target of the same product: its picker shares the product
  // and the form key, and is told apart by its place in the document.
  const twin = sitePicker({ product: "587", revision: "5", jobID: "1", view: "plan", selected: "0" });
  env.panel.appendChild(twin.form);
  const freshTwin = sitePicker({ product: "587", revision: "6", jobID: "1", view: "plan", selected: "0" });
  fresh.panel.appendChild(freshTwin.form);

  twin.select.value = "42";
  dispatch(twin.select, "change");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("product_id"), "587", "the product is what is saved, for either target");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(freshTwin.select.focused, true, "the focus goes back to the target that was used");
  assert.equal(fresh.first.site.select.focused, undefined, "and not to the other target of that product");
});

test("a mixed or unavailable placeholder is shown, but is never a choice", function () {
  const env = install();
  const mixed = sitePicker({
    product: "587", revision: "5", jobID: "1", view: "plan",
    selected: "mixed", placeholder: ["mixed", "Mixed sites"],
  });
  env.panel.appendChild(mixed.form);

  mixed.select.value = "mixed";
  dispatch(mixed.select, "change");
  assert.equal(env.net.requests.length, 0, "the placeholder cannot be saved");

  mixed.select.value = "0";
  dispatch(mixed.select, "change");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "site");
  assert.equal(posted.get("facility"), "0", "Automatic is still offered, and is a real site");
});

test("a refused save puts the placeholder back rather than inventing a site", async function () {
  const env = install();
  const gone = sitePicker({
    product: "587", revision: "5", jobID: "1", view: "plan",
    selected: "unavailable", placeholder: ["unavailable", "Unavailable site"],
  });
  env.panel.appendChild(gone.form);

  gone.select.value = "42";
  dispatch(gone.select, "change");
  env.net.requests[0].resolve(failResponse());
  await flush();

  assert.equal(gone.select.value, "unavailable", "what is stored is what is shown");
  assert.equal(gone.select.querySelectorAll("option").length, 3, "and no site is invented for it");
});

test("the Plan's Site cell and the Breakdown's Sources column share one picker", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  assert.ok(template.includes('{{define "pipeline-site-picker"}}'), "the picker is defined once");
  assert.equal((template.match(/{{template "pipeline-site-picker" \.}}/g) || []).length, 2,
    "and used by both the Plan's Site cell and the Sources table's Site column");
  for (const needle of [
    "data-pipeline-site", "data-pipeline-site-select", 'name="facility"', 'value="site"',
    'name="product_id"', "Automatic", "Runs at {{.Resolved}}", "Needs review",
    "Saved site #{{$selected}}", "Save site", "<th>Site</th>",
  ]) {
    assert.ok(template.includes(needle), "the picker renders " + needle);
  }
  assert.ok(template.includes("{{if and $pinned (not $known)}}"),
    "a saved site the list no longer carries stays visible");
  // A product whose sites are mixed across its targets, or whose site
  // is gone, shows a placeholder that cannot be picked again, and is
  // never dressed up as a saved site.
  assert.ok(template.includes('{{$mixed := eq $selected "mixed"}}'));
  assert.ok(template.includes('{{$unavailable := eq $selected "unavailable"}}'));
  assert.ok(template.includes('<option value="mixed" selected disabled>Mixed sites</option>'));
  assert.ok(template.includes('<option value="unavailable" selected disabled>Unavailable site</option>'));
  assert.ok(!template.includes("Saved site #mixed"), "a placeholder is not written as a saved site");
  assert.ok(!template.includes("Saved site #unavailable"));
});

test("the breakdown speaks of one override for the whole job only", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  for (const gone of ["Inside target", "Overrides (", "pipeline-override-scope"]) {
    assert.ok(!template.includes(gone), "the page no longer says " + gone);
  }
  assert.ok(template.includes("<summary class=\"pipeline-step-head\">Override</summary>"));
  assert.ok(template.includes('<input type="hidden" name="target_id" value="0">'),
    "the one override is the whole job's");
});

// --- what the page renders -------------------------------------

test("the purchase view, the step rows and the science sections are what the page renders", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  for (const needle of [
    "view=purchase", 'data-pipeline-filter="purchases"', "pipeline-purchase-total",
    "configured price source", "{{.QuoteTitle}}", "{{.Source}}", "Unavailable",
    "pipeline-purchase-summary", "Gross no-stock", "Net / buy", "Price age",
    "pipeline-purchase-table", 'scope="col"', "Remaining spend", "pipeline-purchase-remaining",
    "data-pipeline-purchase-sort", "pipeline-purchase-net",
    "data-pipeline-plan-tip-trigger", "pipeline-purchase-tip-reasons", "pipeline-plan-tip-content",
    "<th>Runs</th>", "{{.Split}}", "lines × runs + remainder", "don't indicate material readiness",
    "pipeline-line-run-sub", "needed</small>", "startable</small>", "pipeline-tone-help", "Row colors",
    "target_science_mode", 'name="science_mode"', "data-science-edit", "data-can-copy", "pipeline-science-row",
  ]) {
    assert.ok(template.includes(needle), "the page renders " + needle);
  }
  for (const gone of ["data-pipeline-batch", "pipeline-batch-children", "pipeline-batch-lines", "data-pipeline-batch-toggle", ".Batches", "Why reduced", "pipeline-purchase-why"]) {
    assert.ok(!template.includes(gone), "the page no longer renders " + gone);
  }
});

test("the plan never claims to track production lines", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  for (const gone of ["Line {{", ".Number", "Each line is set below", "Show the"]) {
    assert.ok(!plan.includes(gone), "the plan no longer says " + gone);
  }
  assert.ok(plan.includes("Runs: lines × runs + remainder."));
  assert.ok(plan.includes("Needed is total gross product units needed; startable is runs that can start now."));
  assert.ok(plan.includes("Gross totals exclude inventory and don't indicate material readiness."));
  assert.ok(plan.includes("Left to make and Stock apply selected hangar stock and incoming ESI output in queue order; they never change your manual marks."));
  assert.ok(!plan.includes("Suggested split"), "the Runs column no longer uses the old heading");
  assert.ok(plan.includes("<th>Runs</th>"), "the split column is named Runs");
  assert.ok(plan.includes('<span class="pipeline-line-run-sub"><small>{{battleNum .Need}} needed</small>'),
    "row subtitles start with gross needed units");
  assert.ok(plan.includes('<small>{{battleNum .StartableRuns}} startable</small></span>'),
    "startable runs follow in their own unbroken label");
  for (const gone of ["0 left to make", " left to make · gross ", " runs total"]) {
    assert.ok(!plan.includes(gone), "the verbose Runs subtitle is gone: " + gone);
  }
  assert.ok(!plan.includes("supply lines"), "the caption no longer names removed Plan supply lines");
  assert.ok(!plan.includes("suggested: count × runs, + remainder"), "the legend is not repeated on every row");
  assert.ok(!plan.includes("gross, before stock"), "nor is the gross note");
  assert.ok(!plan.includes("pipeline-line-target") && !plan.includes("{{.TargetID}}"),
    "Plan rows no longer dump a target ID label");
  assert.ok(plan.includes("<small>cycles</small>"), "planetary work still reads in cycles");
});

test("the Plan Runs cell opens one shared downstream tooltip from its split and needed quantity", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(plan.includes('<td class="pipeline-line-runs"{{if .RunTooltip}} data-sort="{{if .ResidualSplit}}{{.ResidualSplit}}{{else}}{{.Split}}{{end}}"{{end}}>'),
    "the Runs quantity keeps a clean sort value separate from hidden tooltip markup");
  assert.ok(plan.includes('class="pipeline-plan-runs" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-runs-tip-{{.StepKey}}"'),
    "the main split and needed quantity share one accessible trigger");
  assert.ok(plan.includes('id="pipeline-plan-runs-tip-{{.StepKey}}" hidden') && plan.includes('class="pipeline-plan-tip-content"'),
    "the shared tooltip reuses the Plan hidden content source");
  assert.ok(plan.includes("Final target demand · {{battleNum .Need}} needed"),
    "final roots identify their gross target demand");
  assert.ok(plan.includes("Gross needed downstream · {{battleNum .Need}}"),
    "intermediate rows explain the gross demand behind the needed quantity");
  assert.ok(plan.includes("own live split · ") &&
    plan.includes("{{battleNum $part.Quantity}} {{if eq $part.Quantity 1}}run{{else}}runs{{end}} per line") &&
    plan.includes("pipeline-plan-runs-own") && plan.includes("0 runs remaining"),
    "the hovered row's own live split expands into lines and runs per line and names zero remaining");
  assert.ok(plan.includes('pipeline-plan-runs-consumers"') &&
    plan.includes('class="pipeline-step-qty">{{battleNum .Quantity}}</span>') &&
    plan.includes('class="pipeline-plan-runs-lines">material per line ') &&
    plan.includes('pipeline-plan-runs-consumer-runs">gross runs per line '),
    "named consumers distinguish material per line from gross runs per line");
  assert.ok(plan.includes('pipeline-plan-tip-needed-at">Needed at {{.NeededAt}}') &&
    !plan.includes("needed at {{.DestinationName}}"),
    "one shared destination mention lives in the product tooltip only");
  assert.ok(plan.includes('pipeline-plan-tip-efficiency">Effective ME {{battleNum .ME}}% · TE {{battleNum .TE}}%'),
    "applicable blueprint steps expose effective ME and TE in the product tooltip");
  assert.ok(plan.includes('<small>{{battleNum .StartableRuns}} startable</small></span>'),
    "startable keeps its plain unbroken label");
  assert.ok(css.includes(".pipeline-plan-runs {") && css.includes(".pipeline-plan-runs-main"),
    "the Runs trigger resets button chrome and signals hover without shifting the cell");
  assert.ok(css.includes(".pipeline-plan-tip .pipeline-plan-runs-own") &&
    css.includes(".pipeline-plan-tip .pipeline-plan-tip-efficiency"),
    "own live splits and product efficiency lines stay compact block facts");
});

test("the mobile queue collapses with keyboard controls and preserves view settings on moves", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const start = template.indexOf('<aside class="l-panel pipeline-queue"');
  const queue = template.slice(start, template.indexOf("</aside>", start));
  assert.ok(queue.includes('data-pipeline-queue-toggle'), "the queue has a collapse control");
  assert.ok(queue.includes('aria-controls="pipeline-queue-body"') && queue.includes('aria-expanded="true"'),
    "the toggle names the queue body and starts expanded");
  assert.ok(queue.includes('class="pipeline-queue-body" id="pipeline-queue-body"'), "the queue body is focusable by its toggle");
  assert.ok(queue.includes('name="view" value="{{$.View}}"'), "moving or deleting keeps the current view");
  assert.ok(queue.includes('name="group_mode" value="{{$.PlanGroup}}"') && queue.includes('name="plan_sort" value="{{$.PlanSort}}"'),
    "moving or deleting keeps the Plan group and sort");
  assert.ok(queue.includes('Filter jobs in the queue'), "the queue filter stays with its accessible label");
  assert.ok(css.includes(".pipeline-queue-toggle { display: none; }"), "the collapse control is phone-only");
  assert.ok(css.includes("html.js .pipeline-queue-toggle { display: inline-flex; }"));
  assert.ok(css.includes(".pipeline-queue[data-pipeline-queue-collapsed] .pipeline-queue-body { display: none; }"));
  assert.ok(css.includes(".pipeline-line, .pipeline-anchor, #pipeline-plan, .pipeline-group { scroll-margin-top: 60px; }"),
    "dependency and plan jump links clear the top bar");
});

test("the sidebar separates the production queue from unordered saved plans", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const start = template.indexOf('<aside class="l-panel pipeline-queue"');
  const queue = template.slice(start, template.indexOf("</aside>", start));
  assert.ok(queue.includes('class="pipeline-job-lists" data-pipeline-jobs'),
    "both sections ride one AJAX-swapped container");
  assert.ok(queue.includes('<h2>Production queue</h2>') && queue.includes('<h3 id="pipeline-plans-heading">Plans</h3>'));
  assert.ok(queue.indexOf("pipeline-queue-jobs") < queue.indexOf('<section class="pipeline-plans"'),
    "Plans sits below the production queue");
  assert.ok(queue.includes("Saved plans share the remaining stock and reserve nothing."));
  assert.ok(queue.includes("Drag a card to reorder") && queue.includes("Alt+↑/↓") && queue.includes("Alt+Home/End"),
    "the queue hint names dragging and the keyboard alternative");
  assert.ok(queue.includes('aria-describedby="pipeline-queue-sort-hint"'),
    "the queue list is described by its reorder hint");
  assert.ok(queue.includes("data-pipeline-queue-grip") && queue.includes('aria-label="Reorder {{$job.Name}}"'),
    "each queued card has a clear grip with an accessible name");
  for (const oldOrder of ["pipeline-order", 'value="top"', 'value="up"', 'value="down"', 'value="bottom"']) {
    assert.ok(!queue.includes(oldOrder), "the old move buttons are gone: " + oldOrder);
  }
  const plansStart = queue.indexOf('<section class="pipeline-plans"');
  const plans = queue.slice(plansStart, queue.indexOf("</section>", plansStart));
  assert.ok(plans.includes('value="enqueue"') && plans.includes("Add to Production Queue"),
    "a saved plan can be appended to the production queue");
  assert.ok(plans.includes('data-confirm="Delete {{$job.Name}}?') &&
    plans.includes('class="btn btn-quiet btn-danger pipeline-delete-btn"'),
    "a saved plan has an explicit Delete button with a confirmation naming the job");
  assert.ok(plans.indexOf('value="enqueue"') < plans.indexOf("pipeline-job-delete"),
    "Delete sits beside Add to Production Queue");
  assert.ok(!plans.includes("data-pipeline-queue-item") && !plans.includes("data-pipeline-queue-grip") &&
    !plans.includes("draggable"), "saved plans stay unordered and are not drag sources");
  const queuedStart = queue.indexOf('<ol class="pipeline-jobs pipeline-queue-jobs"');
  const queued = queue.slice(queuedStart, queue.indexOf("</ol>", queuedStart));
  assert.ok(queued.includes("data-pipeline-queue-item") && queued.includes("data-pipeline-queue-grip") &&
    queued.includes("Move to Plans") && queued.includes('value="save_plan"'),
    "queued jobs are draggable cards that can move to Plans");
  assert.ok(queued.includes('data-confirm="Delete {{$job.Name}}?') &&
    queued.includes('class="btn btn-quiet btn-danger pipeline-delete-btn"'),
    "a queued card has an explicit Delete button beside Move to Plans");
  assert.ok(queued.indexOf('value="save_plan"') < queued.indexOf("pipeline-job-delete"),
    "Delete sits beside Move to Plans");
  assert.ok(queued.includes('name="selected_id" value="{{$.Selected.ID}}"'),
    "card actions carry the optional selected job for the redirect");
  assert.ok(queued.includes("data-search=") && queued.includes("{{$job.Name}}"),
    "cards still carry their filter text");
  assert.ok(queue.includes("pipeline-empty-queue") && queue.includes("pipeline-empty-plans"),
    "each section has its own empty state");
  assert.ok(css.includes(".pipeline-plans {"), "the Plans section has its own separator styles");
  assert.ok(css.includes(".pipeline-job > a { flex: 1 0 100%;") && css.includes(".pipeline-job-actions { flex: 1 0 100%;"),
    "job text takes the full sidebar width and compact actions sit underneath");
  assert.ok(css.includes(".pipeline-job-move { flex: 1 1 0;") && css.includes(".pipeline-job-delete .btn { height: 100%;"),
    "move and delete actions share one compact row without squeezing each other");
  assert.ok(css.includes(".pipeline-move-btn { width: 100%;"), "the move action wraps inside its share of the row");
  assert.ok(css.includes(".pipeline-job-grip {") && css.includes(".pipeline-job-grip[hidden] { display: none; }") &&
    css.includes("touch-action: none;"), "the grip is visible and touch-friendly");
  assert.ok(css.includes(".pipeline-job.is-drop-before::before") && css.includes(".pipeline-job.is-dragging"),
    "dragging and insertion feedback have clear styles");
});

test("the Plan row tones have a compact legend disclosure, accessible text and stacking subtitles", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  for (const tone of ["finished-fits", "finished-short", "fits", "started-short", "startable-all", "startable-split", "neutral"]) {
    assert.ok(plan.includes('data-pipeline-tone="' + tone + '"'), "the legend key covers " + tone);
    assert.ok(css.includes('data-pipeline-tone="' + tone + '"'), "the CSS tone exists for " + tone);
  }
  assert.ok(plan.includes('<details class="pipeline-tone-help" data-pipeline-disclosure="plan:row-colors">'),
    "the legend is a native accessible disclosure");
  assert.ok(plan.includes('<summary class="pipeline-tone-summary">Row colors</summary>'),
    "the collapsed disclosure is labeled Row colors");
  assert.ok(!plan.includes('<details class="pipeline-tone-help" data-pipeline-disclosure="plan:row-colors" open>'),
    "the disclosure starts collapsed");
  assert.ok(plan.includes("Orange: at least one full split"),
    "orange says a complete split can start, not any startable run");
  assert.ok(plan.includes("Neutral: unknown or no complete split"),
    "neutral includes partial startability with no complete split");
  assert.ok(css.includes(".pipeline-status.pipeline-plan-status { appearance: none; -webkit-appearance: none; background: transparent;"),
    "the status label is a compact focusable button without default chrome");
  assert.ok(plan.includes("Each step's shared ingredients are counted independently for startability."),
    "help explains shared ingredients are counted independently");
  assert.ok(plan.includes('data-pipeline-tone="{{if .PlanTone}}{{.PlanTone}}{{else}}neutral{{end}}"'),
    "each row carries its tone");
  assert.ok(plan.includes('{{if .PlanToneText}}<div><dt>Plan</dt><dd>{{.PlanToneText}}</dd></div>{{end}}'),
    "the status tooltip explains the row tone without relying on color");
  assert.ok(!plan.includes("pipeline-line-run-dot") && css.includes(".pipeline-lines .pipeline-line-runs .pipeline-line-run-sub { display: flex; flex-wrap: wrap; align-items: baseline; gap: 0 .25rem;"),
    "needed and startable wrap with gap only, with no leading dot");
  assert.ok(css.includes(".pipeline-lines tbody tr.pipeline-line[data-pipeline-tone]:not([data-pipeline-tone=\"neutral\"]):not([data-pipeline-tone=\"\"]) > td:first-child"),
    "the sticky first cell is painted with its row tone");
  assert.ok(css.includes("#main-content table.pipeline-lines.cards-on > tbody > tr.pipeline-line[data-pipeline-tone]"),
    "responsive cards carry the row tone");
  assert.ok(css.includes("color-mix(in srgb, var(--pipeline-tone) 16%, var(--panel"),
    "row tints mix against the panel token so dark and light themes stay readable");
  assert.ok(css.includes(".pipeline-lines .pipeline-line-runs .pipeline-line-run-sub { display: flex; flex-wrap: wrap;"),
    "the two quantities stack at their natural break when the Runs column is narrow");
  assert.ok(css.includes(".pipeline-lines .pipeline-line-runs .pipeline-line-run-sub small { display: inline-block; margin-top: 0; white-space: nowrap; }"),
    "each quantity and label stays unbroken");
  assert.ok(css.includes(".pipeline-tone-help > summary {") && css.includes(".pipeline-tone-help[open] > summary::before"),
    "the Row colors disclosure is styled compactly");
});

test("a science row carries no status and no progress control", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const row = template.slice(template.indexOf('{{define "pipeline-science-row"}}'), template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(row.length > 0, "the science row is defined");
  assert.ok(!row.includes("line_action"), "nothing here is started, finished or reset");
  assert.ok(!row.includes("pipeline-status"), "and it shows no status");
  assert.ok(row.includes("Estimate"), "it says what it is");
  assert.ok(row.includes("{{if or (ne .EffectiveME .ME) (ne .EffectiveTE .TE)}}"),
    "a manufacturing override shows only when it differs from the invented copy");
  assert.ok(!row.includes("Manufacturing override: uncomment"), "the temporary note is gone");
});

test("a science row keeps its warning in the summary, before anything is expanded", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const row = template.slice(template.indexOf('{{define "pipeline-science-row"}}'), template.indexOf('{{define "pipeline-plan-lines"}}'));
  const summary = row.slice(row.indexOf("<summary>"), row.indexOf("</summary>"));
  assert.ok(summary.includes("pipeline-science-warning"), "an unresolved step says so without being opened");
});

test("a science row names the multiplier honestly and leaves out what a relic has no use for", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const row = template.slice(template.indexOf('{{define "pipeline-science-row"}}'), template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(row.includes('decryptor ×{{printf "%.2f" .ProbabilityMultiplier}}'), "the multiplier is the decryptor's");
  assert.ok(row.includes("skills ×1 (no pilot)"), "and no skill bonus is claimed");
  assert.ok(!row.includes("decryptor multiplier applied"), "which is not dressed up as a skill bonus");
  assert.ok(row.includes("{{if not .Relic}}<div><dt>Source runs used</dt>"), "a relic has no source runs to show");
  assert.ok(row.includes("{{if not .Relic}}<div><dt>Copy constraint</dt>"), "and nothing to copy");
  assert.ok(row.includes("one relic per attempt"), "what it does cost is said");
  assert.ok(row.includes("{{else}}Unavailable{{end}} inventing"), "an unknown time is not written as zero");
});

test("the purchase view separates market multibuy from science estimates and non-market inputs", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const start = template.indexOf('id="pipeline-purchase"');
  const purchase = template.slice(start, template.indexOf("</section>", start));
  assert.ok(purchase.includes("Copy only the remaining market purchases. Unit costs use each material's configured price source, percentage and courier inclusion"),
    "the intro says what the list is for and names the configured source once");
  assert.ok(purchase.includes("Total cost is gross and includes stock; it includes enabled courier charges on all required materials, including stock. Transfers between configured structures are free."),
    "the intro explains gross courier and free configured-structure transfers");
  assert.equal((purchase.match(/as of/g) || []).length, 0, "and the time is not written twice");
  assert.ok(purchase.includes('data-copy data-copy-from="pipeline-purchase-multibuy"'),
    "the view has a multibuy copy button");
  assert.ok(purchase.includes("{{$p.CopyText}}"), "the copied text is rendered separately");
  assert.ok(purchase.includes('<table class="mk-table pipeline-purchase-table" data-nosort data-cards="off">'),
    "Purchase is a semantic table");
  assert.ok(purchase.includes('<tr class="pipeline-purchase-row" data-pipeline-purchase-type="{{.TypeID}}" data-search="{{.SearchText}}">'),
    "each semantic row carries its stable purchase type and search text");
  for (const cell of ["item", "gross", "onhand", "net", "unit", "total", "remaining", "share", "volume"]) {
    assert.ok(purchase.includes('data-pipeline-purchase-cell="' + cell + '"'), "Purchase cell " + cell + " stays addressable");
  }
  for (const gone of ["incoming", "age"]) {
    assert.ok(!purchase.includes('data-pipeline-purchase-sort-col="' + gone + '"'), "Purchase header " + gone + " is gone");
    assert.ok(!purchase.includes('data-pipeline-purchase-sort="' + gone + '"'), "Purchase sort hook " + gone + " is gone");
    assert.ok(!purchase.includes('data-pipeline-purchase-cell="' + gone + '"'), "Purchase cell " + gone + " is gone");
  }
  assert.ok(purchase.indexOf('data-pipeline-purchase-cell="share"') < purchase.indexOf('data-pipeline-purchase-cell="volume"'),
    "Purchase cells follow the agreed column order");
  assert.ok(!purchase.includes('<details class="pipeline-purchase-item"') && !purchase.includes("<summary class=\"pipeline-purchase-row\">"),
    "collapsible purchase rows are gone");
  assert.ok(purchase.includes('class="pipeline-plan-product pipeline-purchase-name-trigger" data-pipeline-plan-tip-trigger aria-describedby="pipeline-purchase-tip-{{.TypeID}}" aria-label="{{.Name}} · show consumers, destinations and reductions"'),
    "the material name is a focusable shared-tooltip trigger for consumers and reductions");
  assert.ok(purchase.includes('class="pipeline-plan-tip-content pipeline-purchase-tip-content" id="pipeline-purchase-tip-{{.TypeID}}" hidden>'),
    "row drill-down lives in the shared hidden tooltip source");
  assert.ok(purchase.includes("pipeline-purchase-consumers") && purchase.includes("Consumers"),
    "the material tooltip lists consumers and destinations");
  assert.ok(purchase.includes('class="pipeline-purchase-unit" data-pipeline-plan-tip-trigger aria-describedby="pipeline-purchase-cost-tip-{{.TypeID}}"'),
    "Unit cost is its own shared-tooltip trigger");
  assert.ok(purchase.includes('class="pipeline-plan-tip-content pipeline-purchase-cost-tip" id="pipeline-purchase-cost-tip-{{.TypeID}}" hidden>'),
    "pricing detail lives in a separate hidden shared-tooltip source");
  assert.ok(purchase.includes("Gross cost by destination") && purchase.includes("Remaining cost by destination") &&
    purchase.includes('{{template "pipeline-purchase-breakdown-rows" .GrossBreakdown}}') &&
    purchase.includes('{{template "pipeline-purchase-breakdown-rows" .Breakdown}}') &&
    purchase.includes("(ne .Net .GrossNoStock)") && purchase.includes("(not .GrossBreakdown)"),
    "the unit cost tooltip reuses one breakdown template for gross and non-identical remaining cost");
  assert.ok(purchase.includes('data-pipeline-purchase-cell="onhand"{{if .OnHand}} data-sort="{{.OnHand}}"{{end}}'),
    "On hand keeps its raw sort value");
  assert.ok(purchase.includes('{{if gt .Incoming 0}}<span class="pipeline-purchase-incoming" title="Incoming production" aria-label="Incoming production +{{battleNum .Incoming}}">+{{battleNum .Incoming}}</span>{{end}}'),
    "On hand shows positive incoming on a muted second line with + prefix and an accessible description");
  assert.equal((template.match(/class="mk-table pipeline-purchase-consumers pipeline-purchase-breakdown"/g) || []).length, 1,
    "gross and remaining breakdown markup is not duplicated");
  const breakdownTemplate = template.slice(template.indexOf('{{define "pipeline-purchase-breakdown-rows"}}'));
  assert.ok(breakdownTemplate.includes("Buy qty") && breakdownTemplate.includes("Source"),
    "breakdown rows show destination, buy quantity, source and age");
  assert.ok(breakdownTemplate.includes("BaseUnitPrice") && breakdownTemplate.includes("CourierUnitPrice") &&
    breakdownTemplate.includes("CourierIncluded") && breakdownTemplate.includes(" courier</small>") &&
    breakdownTemplate.includes("Courier off"), "the tooltip splits base and courier unit cost or says courier is off");
  assert.ok(purchase.includes("pipeline-purchase-tip-source") && purchase.includes("{{.PriceSource}}") && purchase.includes("{{.PriceIssue}}"),
    "the unit cost tooltip states the configured source and any pricing issue");
  assert.ok(purchase.includes("pipeline-purchase-tip-meta") && purchase.includes('{{.QuoteAge}}') && purchase.includes('{{.QuoteTitle}}'),
    "the unit cost tooltip states the price age and quote title");
  assert.ok(purchase.includes('data-pipeline-purchase-cell="remaining" data-sort="{{.RemainingPriceSort}}"'),
    "remaining spend sorts by the backend raw value with blanks last");
  assert.ok(purchase.includes("pipeline-purchase-net") && purchase.includes("data-pipeline-plan-tip-trigger") &&
    purchase.includes("pipeline-purchase-tip-reasons"), "the Net purchase number keeps the reductions tooltip");
  assert.ok(purchase.includes("is-estimate"), "science estimates are distinguished from market buys");
  assert.ok(purchase.includes("Non-market inputs"), "non-market inputs are listed apart from market buys");
  assert.ok(css.includes(".pipeline-purchase-table {") && css.includes(".pipeline-purchase-row[hidden] { display: none; }") &&
    css.includes(".pipeline-purchase-table td:first-child { min-width: 12rem; }"),
    "Purchase table CSS keeps cells compact and hidden filtered rows displayless");
  assert.ok(css.includes(".pipeline-plan-tip.pipeline-plan-tip-wide { width: min(58rem, calc(100vw - 2rem)); }"),
    "Purchase tooltips with tables get the wide panel capped to the viewport");
  assert.ok(css.includes("td.pipeline-line-runs { text-align: right; white-space: nowrap; overflow-wrap: normal; }") &&
    css.includes(".pipeline-purchase-courier { display: block;"), "numeric tooltip cells stay aligned without overflowing");
  assert.ok(css.includes(".pipeline-purchase-incoming { display: block; color: var(--muted);"),
    "incoming is a muted second line under On hand");
  assert.ok(css.includes(".pipeline-purchase-consumers td { overflow-wrap: break-word; word-break: normal; }"),
    "tooltip text wraps only when needed instead of splitting short words");
});

function purchaseOrder(env) {
  return Array.prototype.map.call(env.purchaseList.children, function (row) {
    return String(row.getAttribute("data-pipeline-purchase-type"));
  });
}

function clickPurchaseHeader(env, key) {
  const button = env.purchaseHeaders[key].querySelector("button");
  dispatch(button, "click");
}

test("Purchase column titles sort numerics by raw value, names alphabetically, keep missing last and toggle direction", function () {
  const env = install({ view: "purchase" });
  assert.deepEqual(purchaseOrder(env), ["34", "35", "36", "37"], "server order before any sort");
  assert.equal(env.purchaseHeaders.gross.getAttribute("aria-sort"), null);

  clickPurchaseHeader(env, "item");
  assert.equal(env.purchaseHeaders.item.getAttribute("aria-sort"), "ascending");
  assert.deepEqual(purchaseOrder(env), ["37", "36", "35", "34"], "names sort alphabetically");
  clickPurchaseHeader(env, "item");
  assert.equal(env.purchaseHeaders.item.getAttribute("aria-sort"), "descending");
  assert.deepEqual(purchaseOrder(env), ["34", "35", "36", "37"], "second click reverses");

  clickPurchaseHeader(env, "unit");
  assert.equal(env.purchaseHeaders.item.getAttribute("aria-sort"), null, "only the active column keeps aria-sort");
  assert.equal(env.purchaseHeaders.unit.getAttribute("aria-sort"), "ascending");
  assert.deepEqual(purchaseOrder(env), ["35", "34", "36", "37"],
    "Unit cost sorts by raw 2, 5, 10 rather than formatted ISK text, missing last");
  clickPurchaseHeader(env, "unit");
  assert.equal(env.purchaseHeaders.unit.getAttribute("aria-sort"), "descending");
  assert.deepEqual(purchaseOrder(env), ["36", "34", "35", "37"], "descending keeps missing last");

  clickPurchaseHeader(env, "share");
  assert.deepEqual(purchaseOrder(env), ["35", "36", "34", "37"], "Cost share sorts numerically, missing last");
  clickPurchaseHeader(env, "onhand");
  assert.deepEqual(purchaseOrder(env), ["36", "34", "35", "37"], "missing On hand cells stay last ascending");
  clickPurchaseHeader(env, "onhand");
  assert.deepEqual(purchaseOrder(env), ["34", "36", "35", "37"], "missing On hand cells stay last descending");
  clickPurchaseHeader(env, "volume");
  assert.deepEqual(purchaseOrder(env), ["35", "36", "34", "37"], "Volume sorts numerically, missing last");
  clickPurchaseHeader(env, "total");
  assert.deepEqual(purchaseOrder(env), ["35", "36", "34", "37"], "Total cost sorts numerically, missing last");
  clickPurchaseHeader(env, "remaining");
  assert.deepEqual(purchaseOrder(env), ["35", "36", "34", "37"], "Remaining spend sorts by raw value, missing last");
  clickPurchaseHeader(env, "remaining");
  assert.deepEqual(purchaseOrder(env), ["34", "36", "35", "37"], "Remaining spend reverses and keeps missing last");
  clickPurchaseHeader(env, "net");
  assert.deepEqual(purchaseOrder(env), ["35", "36", "37", "34"], "Net / buy sorts numerically");
  clickPurchaseHeader(env, "gross");
  assert.deepEqual(purchaseOrder(env), ["36", "35", "34", "37"], "Gross no-stock sorts numerically");
});

test("Purchase sorting keeps the filter and row tooltip sources intact", function () {
  const env = install({ view: "purchase" });
  const byID = {};
  env.purchaseRows.forEach(function (row) {
    byID[String(row.getAttribute("data-pipeline-purchase-type"))] = row;
  });
  env.filter.value = "mex";
  dispatch(env.filter, "input");
  assert.equal(byID["36"].hidden, false);
  assert.equal(byID["34"].hidden, true);
  assert.equal(byID["35"].hidden, true);
  assert.equal(byID["37"].hidden, true);
  clickPurchaseHeader(env, "item");
  assert.deepEqual(purchaseOrder(env), ["37", "36", "35", "34"]);
  assert.equal(byID["36"].hidden, false, "the matching row stays visible after sorting");
  assert.equal(byID["34"].hidden, true, "a filtered row stays hidden after sorting");
  assert.ok(byID["36"].querySelector("#pipeline-purchase-tip-36"), "each row keeps its hidden tooltip source through sorting");
  assert.ok(byID["36"].querySelector('[data-pipeline-purchase-cell="remaining"]'),
    "remaining spend stays a sortable semantic cell");
  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(byID["34"].hidden, false, "clearing the filter shows all sorted rows again");
});

test("Purchase material names open the shared body-level tooltip by click or keyboard focus", function () {
  const env = install({ view: "purchase" });
  env.doc.body = env.doc;
  env.doc.documentElement = env.doc;
  env.doc.getElementById = function (id) { return env.doc.querySelector('[id="' + id + '"]'); };
  const row = env.purchaseRows[0];
  const trigger = row.querySelector("[data-pipeline-plan-tip-trigger]");
  const sourceID = trigger.getAttribute("aria-describedby");
  const sourceSelector = '[id="' + sourceID + '"]';
  assert.ok(sourceID && row.querySelector(sourceSelector), "the trigger names its hidden source");
  const click = dispatch(trigger, "click");
  assert.equal(click.defaultPrevented, true, "the trigger click does not follow an enclosing control");
  const panel = env.doc.querySelector(".pipeline-plan-tip");
  assert.ok(panel, "the shared tooltip panel is mounted on the document body");
  assert.equal(panel.hidden, false);
  assert.equal(panel.getAttribute("role"), "tooltip");
  assert.ok(panel.classList.contains("pipeline-plan-tip-wide"), "Purchase content gives the shared panel its wide treatment");
  assert.ok(panel.querySelector(".pipeline-purchase-tip-lead"), "the hidden row content moves into the panel");
  env.window.innerWidth = 1472;
  env.window.innerHeight = 823;
  trigger.getBoundingClientRect = function () {
    return { left: 300, right: 460, top: 400, bottom: 430, width: 160, height: 30 };
  };
  panel.getBoundingClientRect = function () { return { width: 928, height: 450 }; };
  panel.style = {};
  dispatch(trigger, "mouseover");
  assert.equal(panel.style.left, "466px", "when neither above nor below fits, the wide tooltip takes the open side beside the trigger");
  assert.equal(panel.style.top, "365px", "the side placement still clamps to the viewport");
  dispatch(env.doc, "keydown", { key: "Escape" });
  assert.equal(panel.hidden, true, "Escape closes the tooltip");
  assert.ok(row.querySelector(sourceSelector), "closing returns the hidden source to the row");
  dispatch(trigger, "focusin");
  assert.equal(panel.hidden, false, "keyboard focus opens the same tooltip");
  dispatch(trigger, "click");
  assert.equal(panel.hidden, true, "a second tap or click closes it");
});

test("Purchase Unit cost opens its own shared pricing tooltip without leaking the name tooltip", function () {
  const env = install({ view: "purchase" });
  env.doc.body = env.doc;
  env.doc.documentElement = env.doc;
  env.doc.getElementById = function (id) { return env.doc.querySelector('[id="' + id + '"]'); };
  const row = env.purchaseRows[0];
  const unitTrigger = row.querySelector(".pipeline-purchase-unit");
  assert.ok(unitTrigger, "the Unit cost cell is a shared-tooltip trigger");
  assert.equal(unitTrigger.getAttribute("aria-describedby"), "pipeline-purchase-cost-tip-34");
  assert.ok(row.querySelector('[id="pipeline-purchase-cost-tip-34"]'), "the pricing source is in the row");
  const click = dispatch(unitTrigger, "click");
  assert.equal(click.defaultPrevented, true, "the unit cost click does not follow an enclosing control");
  const panel = env.doc.querySelector(".pipeline-plan-tip");
  assert.ok(panel && panel.hidden === false, "Unit cost opens the shared body-level panel");
  assert.equal(panel.getAttribute("role"), "tooltip");
  assert.ok(panel.classList.contains("pipeline-plan-tip-wide"), "pricing breakdown content gets the wide panel");
  assert.match(panel.textContent, /Price age 30 minutes ago/, "the pricing ttl shows the quote age");
  assert.ok(panel.querySelector(".pipeline-purchase-breakdown"), "the pricing breakdown moves into the panel");
  assert.doesNotMatch(panel.textContent, /Gross 100 → net 70/, "name tooltip content does not leak into the cost tooltip");
  dispatch(env.doc, "keydown", { key: "Escape" });
  assert.equal(panel.hidden, true, "Escape closes the pricing tooltip");
  assert.ok(row.querySelector('[id="pipeline-purchase-cost-tip-34"]'), "closing returns the pricing source to the row");
  const nameTrigger = row.querySelector(".pipeline-purchase-name-trigger");
  dispatch(nameTrigger, "click");
  assert.equal(panel.hidden, false);
  assert.match(panel.textContent, /Gross 100 → net 70/, "the name trigger still opens its consumer tooltip");
  assert.doesNotMatch(panel.textContent, /Price age/, "pricing detail stays out of the name tooltip");
});

function prepOrder(env) {
  return Array.prototype.map.call(env.prepBody.children, function (row) {
    const item = row.querySelector('[data-pipeline-prep-cell="item"]').textContent;
    const site = row.querySelector('[data-pipeline-prep-cell="site"]').textContent;
    return item + "|" + site;
  });
}

function clickPrepHeader(env, key) {
  const button = env.prepHeaders[key].querySelector("button");
  dispatch(button, "click");
}

test("Preparation lists one row per item and destination with its conditions", function () {
  const env = install({ view: "preparation" });
  assert.deepEqual(prepOrder(env), [
    "Tritanium|Factory",
    "Pyerite|Factory",
    "Megacyte|Station A",
    "Nocxium|Factory",
  ], "server order before any sort");
  assert.equal(env.prepHeaders.item.getAttribute("aria-sort"), null);
  assert.equal(env.prepHeaders.transfers, undefined, "there is no From sort header");
  assert.equal(env.prepBody.children[0].querySelector('[data-pipeline-prep-cell="status"]').textContent, "Transfer 100",
    "the row shows its aggregate transfer condition");
});

test("Preparation every header sorts, numeric columns use raw values and text columns sort alphabetically", function () {
  const env = install({ view: "preparation" });
  assert.deepEqual(Object.keys(env.prepHeaders),
    ["item", "site", "needed", "stockhere", "stockelsewhere", "tobuy", "tomake", "status"],
    "every table column has a sort header with Consuming site beside Item");

  clickPrepHeader(env, "needed");
  assert.equal(env.prepHeaders.needed.getAttribute("aria-sort"), "ascending");
  assert.equal(env.prepHeaders.item.getAttribute("aria-sort"), null, "only the active column keeps aria-sort");
  assert.deepEqual(prepOrder(env), [
    "Megacyte|Station A",
    "Pyerite|Factory",
    "Nocxium|Factory",
    "Tritanium|Factory",
  ], "Needed sorts by raw number");
  clickPrepHeader(env, "needed");
  assert.equal(env.prepHeaders.needed.getAttribute("aria-sort"), "descending");
  assert.deepEqual(prepOrder(env), [
    "Tritanium|Factory",
    "Nocxium|Factory",
    "Pyerite|Factory",
    "Megacyte|Station A",
  ], "descending reverses the numeric order");

  clickPrepHeader(env, "stockelsewhere");
  assert.deepEqual(prepOrder(env), [
    "Megacyte|Station A",
    "Pyerite|Factory",
    "Nocxium|Factory",
    "Tritanium|Factory",
  ], "Elsewhere / inbound uses the combined raw sort value");
  clickPrepHeader(env, "stockelsewhere");
  assert.deepEqual(prepOrder(env), [
    "Tritanium|Factory",
    "Nocxium|Factory",
    "Pyerite|Factory",
    "Megacyte|Station A",
  ]);

  clickPrepHeader(env, "item");
  assert.equal(env.prepHeaders.item.getAttribute("aria-sort"), "ascending");
  assert.equal(env.prepHeaders.stockelsewhere.getAttribute("aria-sort"), null);
  assert.deepEqual(prepOrder(env), [
    "Megacyte|Station A",
    "Nocxium|Factory",
    "Pyerite|Factory",
    "Tritanium|Factory",
  ], "Item sorts alphabetically");

  clickPrepHeader(env, "site");
  assert.deepEqual(prepOrder(env), [
    "Nocxium|Factory",
    "Pyerite|Factory",
    "Tritanium|Factory",
    "Megacyte|Station A",
  ], "Consuming site sorts alphabetically and ties keep the current row order");

  for (const key of ["stockhere", "tobuy", "tomake", "status"]) {
    clickPrepHeader(env, key);
    assert.equal(env.prepHeaders[key].getAttribute("aria-sort"), "ascending", key + " header is clickable");
    assert.equal(env.prepBody.children.length, 4, key + " sorting keeps every row");
  }
});

test("Preparation sorting keeps filter visibility and the filter keeps sorted rows", function () {
  const env = install({ view: "preparation" });
  clickPrepHeader(env, "needed");
  const target = env.prepRows.filter(function (row) {
    return row.querySelector('[data-pipeline-prep-cell="item"]').textContent === "Megacyte";
  })[0];
  env.filter.value = "station a";
  dispatch(env.filter, "input");
  assert.equal(target.hidden, false, "the sorted row matches its destination");
  env.prepRows.forEach(function (row) {
    if (row !== target) assert.equal(row.hidden, true, "other rows are filtered out");
  });
  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.equal(env.panelNone.hidden, false, "an empty filter says so");
  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(env.panelNone.hidden, true);
  assert.equal(prepOrder(env)[0], "Megacyte|Station A", "the sorted order survives clearing the filter");
});

test("Preparation is one compact table with mobile-reachable sort headers and the shared tooltip hook", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const start = template.indexOf('id="pipeline-preparation"');
  const prep = template.slice(start, template.indexOf("</section>", start));
  for (const heading of ["Item", "Consuming site", "Needed", "Stock here", "Stock elsewhere / inbound", "To buy", "To make", "Status"]) {
    assert.ok(prep.includes(">" + heading + "</button>"), "Preparation renders the " + heading + " header button");
  }
  const itemAt = prep.indexOf('data-pipeline-prep-sort-col="item"');
  const siteAt = prep.indexOf('data-pipeline-prep-sort-col="site"');
  assert.ok(itemAt >= 0 && siteAt > itemAt,
    "Consuming site sits immediately after Item");
  assert.ok(!prep.includes('data-pipeline-prep-sort="transfers"') && !prep.includes('data-pipeline-prep-cell="transfers"'),
    "Preparation has no From column");
  assert.equal((prep.match(/data-pipeline-prep-cell="item"/g) || []).length, 1,
    "a row renders one item cell");
  for (const key of ["item", "site", "needed", "stockhere", "stockelsewhere", "tobuy", "tomake", "status"]) {
    assert.ok(prep.includes('data-pipeline-prep-sort="' + key + '"'), "the " + key + " header sorts");
    assert.ok(prep.includes('data-pipeline-prep-sort-col="' + key + '"'), "the " + key + " header carries aria-sort");
  }
  for (const gone of ["$row.Primary", "$row.HasTransfer", "$row.Transfer", "$row.Sort", "is-continuation"]) {
    assert.ok(!prep.includes(gone), "Preparation no longer uses " + gone);
  }
  assert.ok(!css.includes(".pipeline-prep-route") && !css.includes(".pipeline-prep-origin") && !css.includes("is-continuation"),
    "route-only styling is gone");
  assert.ok(prep.includes('class="mk-table pipeline-preparation-table"') && prep.includes('data-cards="off"'),
    "Preparation is one table that opts out of responsive cards");
  assert.ok(prep.includes('data-pipeline-plan-tip-trigger') && prep.includes('pipeline-plan-tip-content'),
    "the combined elsewhere / inbound cell reuses the shared Plan tooltip");
  assert.ok(prep.includes('aria-label="Stock elsewhere by location"') && prep.includes('aria-label="Inbound by source, ETA and conversion"'),
    "the tooltip carries locations, source, ETA and conversion accessibly");
  for (const gone of ['class="pipeline-prep-item"', "pipeline-prep-items", "Earlier jobs", "EarlierJobs"]) {
    assert.ok(!prep.includes(gone), "Preparation no longer renders " + gone);
  }
  assert.ok(css.includes(".pipeline-preparation-scroll") && css.includes("overflow-x: auto") && css.includes("max-width: 100%"),
    "the table wrapper scrolls instead of widening the viewport");
  assert.ok(css.includes(".tw.pipeline-preparation-scroll > table.pipeline-preparation-table { width: 100%; min-width: 38rem;"),
    "a compact table keeps readable columns");
  assert.ok(css.includes("#main-content table.pipeline-preparation-table.cards-on { display: table;") &&
    css.includes("#main-content table.pipeline-preparation-table.cards-on > thead { display: table-header-group; }"),
    "the framework card mode cannot hide the table header");
  assert.ok(css.includes(".pipeline-prep-sort::after") && css.includes(".pipeline-prep-sort { min-height: 1.75rem; }"),
    "sort arrows reserve space without shifting and headers stay touch-height on phones");
});

// --- a recipe typed by hand ------------------------------------

test("typing another recipe drops the old recipe's invention choices at once", function () {
  const env = install({
    cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true, decryptor: "34201", origin: "30752", scienceMode: "invent" }],
  });
  const card = env.cards[0];
  card.recipe.value = "11401";
  dispatch(card.recipe, "change");

  assert.equal(card.decryptorLabel.hidden, true, "the new recipe's options are not known yet");
  assert.equal(card.originLabel.hidden, true);
  assert.equal(card.scienceLabel.hidden, true);
  assert.equal(card.decryptor.value, "", "the old recipe's decryptor is stale, so it goes");
  assert.equal(card.origin.value, "");
  assert.equal(card.science.value, "");
  assert.match(card.scienceNote.textContent, /not known yet/);
  assert.equal(card.recipe.value, "11401", "what the reader typed is left alone");
});

test("a formula or a schematic typed by hand is never invented and asks nothing", function () {
  const env = install({
    cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true, decryptor: "34201" }],
  });
  const card = env.cards[0];
  card.kind.value = "reaction";
  dispatch(card.kind, "change");

  assert.equal(card.decryptorLabel.hidden, true);
  assert.equal(card.decryptor.value, "");
  assert.equal(env.net.requests.length, 0, "only a blueprint can be invented, so nothing is asked");
});

test("an exact match from the local search fills the card's options", async function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true }] });
  const card = env.cards[0];
  card.product.value = "11400";
  card.recipe.value = "11401";
  dispatch(card.recipe, "change");
  assert.equal(env.net.requests.length, 1, "the local search is asked for that product");
  assert.match(env.net.requests[0].url, /\/industry\/pipelines\/search\?q=11400/,
    "the numeric product type ID is what the search is asked for");

  env.net.requests[0].resolve(okResponse([
    { ProductID: 11400, Name: "Jaguar", Kind: "blueprint", RecipeID: 11401, Inventable: true,
      Origins: [{ ID: 30752, Name: "Intact Relic", CanCopy: true }, { ID: 30754, Name: "Wrecked Relic", CanCopy: false }] },
  ], "application/json"));
  await flush();

  assert.equal(card.decryptorLabel.hidden, false, "an exact match brings the controls back");
  assert.equal(card.scienceLabel.hidden, false);
  assert.equal(card.origin.children.length, 3);
  assert.equal(card.origin.children[1].getAttribute("data-can-copy"), "true");
  assert.equal(card.scienceNote.textContent.indexOf("not known yet"), -1);
  assert.equal(card.product.value, "11400", "the fields the reader typed are untouched");
  assert.equal(card.recipe.value, "11401");
});

test("an answer that is not an exact match leaves the card without stale controls", async function () {
  // The product and kind match; only the recipe differs, which is not an answer
  // about the recipe the reader typed.
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true, decryptor: "34201" }] });
  const card = env.cards[0];
  card.product.value = "11400";
  card.recipe.value = "11401";
  dispatch(card.recipe, "change");

  env.net.requests[0].resolve(okResponse([
    { ProductID: 11400, Name: "Jaguar", Kind: "blueprint", RecipeID: 99999, Inventable: true, Origins: [] },
  ], "application/json"));
  await flush();

  assert.equal(card.decryptorLabel.hidden, true, "a near miss is not an answer about this recipe");
  assert.equal(card.decryptor.value, "");
  assert.match(card.scienceNote.textContent, /not known yet/);
});

test("an answer for a recipe the reader has already moved on from is dropped", async function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true }] });
  const card = env.cards[0];
  card.product.value = "11400";
  card.recipe.value = "11401";
  dispatch(card.recipe, "change");
  card.recipe.value = "11402";
  dispatch(card.recipe, "change");
  assert.equal(env.net.requests.length, 2);

  env.net.requests[0].resolve(okResponse([
    { ProductID: 11400, Name: "Jaguar", Kind: "blueprint", RecipeID: 11401, Inventable: true, Origins: [] },
  ], "application/json"));
  await flush();
  assert.equal(card.decryptorLabel.hidden, true, "the first answer is for a recipe they left");

  env.net.requests[1].resolve(okResponse([
    { ProductID: 11400, Name: "Jaguar", Kind: "blueprint", RecipeID: 11402, Inventable: true, Origins: [] },
  ], "application/json"));
  await flush();
  assert.equal(card.decryptorLabel.hidden, false, "and the answer for the recipe they are on applies");
});

test("an answer already on the page fills the card without a request", function () {
  const env = install({ cards: [{ id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true }] });
  const pick = new El("button", {
    type: "button", "data-pipeline-pick": "", "data-product": "11400", "data-kind": "blueprint",
    "data-recipe": "11401", "data-name": "Jaguar", "data-inventable": "true",
    "data-origins": JSON.stringify([{ ID: 30752, Name: "Intact Relic", CanCopy: true }]),
  });
  env.page.appendChild(pick);

  const card = env.cards[0];
  card.product.value = "11400";
  card.recipe.value = "11401";
  dispatch(card.recipe, "change");

  assert.equal(env.net.requests.length, 0, "the page already carries this recipe");
  assert.equal(card.decryptorLabel.hidden, false);
  assert.equal(card.origin.children.length, 2);
});

test("a group right-click offers the finish action", function () {
  const env = install();
  const group = env.doc.createElement("tbody");
  group.setAttribute("data-pipeline-group", "");
  group.setAttribute("data-pipeline-group-key", "components");
  const head = env.doc.createElement("tr");
  const name = env.doc.createElement("span");
  name.className = "pipeline-group-name";
  name.textContent = "Components";
  head.appendChild(name);
  const form = env.doc.createElement("form");
  form.setAttribute("data-pipeline-group-finish", "");
  form.setAttribute("data-pipeline-group-key", "components");
  let submitted = false;
  form.submit = function () { submitted = true; };
  head.appendChild(form);
  const row = env.doc.createElement("tr");
  row.setAttribute("class", "pipeline-line");
  group.appendChild(head);
  group.appendChild(row);
  env.doc.appendChild(group);
  dispatch(row, "contextmenu", { clientX: 12, clientY: 24 });
  const menu = env.doc.querySelector(".pipeline-context-menu");
  assert.ok(menu, "the context menu opens at the pointer");
  const button = menu.querySelector('button[role="menuitem"]');
  assert.ok(button.textContent.includes("Finish stock-covered steps"), "the finish action is named");
  assert.ok(button.textContent.includes("Components"), "the group is named too");
  dispatch(button, "click");
  assert.equal(submitted, true, "the group's real form is submitted");
  assert.equal(env.doc.querySelector(".pipeline-context-menu"), null, "the menu closes after the action");
});

test("the Plan template keeps its group finish controls accessible", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(plan.includes("Finish stock-covered steps"), "the group button is visible without a menu");
  assert.ok(plan.includes('class="pipeline-group-menu"'), "there is a menu for keyboard and touch");
  assert.ok(plan.includes('name="action" value="finish_covered"'), "the action posts the group finish");
  assert.ok(plan.includes('name="group" value="{{.Coordinate}}"'), "it posts the stable group coordinate");
  assert.ok(plan.includes("group=merged"), "merged display is a real link");
  assert.ok(plan.includes("sort=actionable") && plan.includes("sort=blocked") && plan.includes("sort=running") && plan.includes("sort=finished"),
    "the Plan can sort by every state");
});

test("the Plan Stock column replaces Gross output and keeps its breakdown tooltip separate", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(plan.includes("<th>Stock</th>"), "the Plan has a Stock column");
  assert.ok(!plan.includes("<th>Gross output</th>"), "the Plan no longer has a Gross output column");
  assert.ok(plan.includes('class="pipeline-plan-stock"'), "the stock quantity is a tooltip trigger");
  assert.ok(plan.includes('aria-describedby="pipeline-plan-stock-tip-{{.StepKey}}"'), "the stock trigger names its own hidden content");
  assert.ok(plan.includes(">({{battleNum .Stock.OnHand}}/{{battleNum .Stock.Incoming}})</button>"), "stock shows exactly (on-hand/incoming)");
  assert.ok(plan.includes("Selected on-hand"), "on-hand pools are labelled");
  assert.ok(plan.includes("Selected incoming (unfinished ESI output)"), "incoming pools are labelled");
  assert.ok(template.includes("<dt>Gross output</dt>"), "Breakdown gross output is unchanged");
});

test("the Plan product cell is compact and removes job, provenance, allocation and target dumps", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  for (const gone of [
    "pipeline-line-jobs", "pipeline-line-provenance", "pipeline-line-facts", "pipeline-line-target",
    "ESI job #", "installer", "Supply used", "Requested {{battleNum .Requested}}",
    "allocated stock", "allocated incoming", "batch excess", "left in pool",
    'class="pipeline-conversion"', 'data-pipeline-disclosure="conversion:', "target {{.TargetID}}",
  ]) {
    assert.ok(!plan.includes(gone), "Plan no longer renders " + gone);
  }
  assert.ok(plan.includes('{{if or .Inputs .Blockers .Conversion .Efficiency .NeededAt}}'),
    "conversion, efficiency or a shared destination still gives the product a tooltip trigger");
  assert.ok(plan.includes("{{with .Conversion}}<dl class=\"pipeline-conversion-facts\">"),
    "conversion facts live directly in the hidden product tooltip");
  const productCellEnd = '{{if .Note}}<small class="pipeline-line-note-text">Saved note: {{.Note}}</small>{{end}}</td>';
  assert.ok(plan.includes(productCellEnd), "the product cell ends with only the icon, name and saved note");
  const statusAt = plan.indexOf('class="pipeline-status is-{{.Status}} pipeline-plan-status"');
  assert.ok(statusAt > plan.indexOf(productCellEnd),
    "the compact manual status label lives in the Status cell, not under the product name");
  assert.ok(plan.includes('type="button" class="pipeline-status is-{{.Status}} pipeline-plan-status" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-status-tip-{{.StepKey}}"'),
    "the manual status is a focusable shared-tooltip trigger");
  assert.ok(plan.includes('<strong class="pipeline-plan-tip-title">Status for {{.DisplayName}}</strong>'));
  assert.ok(plan.includes('<dl class="pipeline-step-facts pipeline-plan-status-facts">'),
    "secondary facts and timestamps live in the hidden status tooltip");
  assert.ok(plan.includes("<dt>Manual status</dt>") && plan.includes("<dt>State</dt>"),
    "the tooltip carries manual status and secondary state");
  assert.ok(plan.includes("<dt>Started</dt>") && plan.includes("<dt>Finished</dt>") &&
    plan.includes('data-local-time="{{.StartedAt.Format "2006-01-02T15:04:05Z07:00"}}"') &&
    plan.includes('data-local-time="{{.FinishedAt.Format "2006-01-02T15:04:05Z07:00"}}"'),
    "timestamps keep their local-time semantics inside the tooltip");
  assert.ok(!plan.includes("pipeline-badge") && !plan.includes("pipeline-state") && !plan.includes("pipeline-line-status-visible"),
    "the row has no visible duplicate state/covered badges or secondary state text");
});

test("the Marks needing review panel stays gone while plan notes remain read-only", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  for (const gone of ["Marks needing review", "Progress marks needing review", "pipeline-review", ".Obsolete"]) {
    assert.ok(!template.includes(gone), "the Plan no longer renders " + gone);
  }
  assert.ok(!css.includes("pipeline-review"), "the review panel styles are removed");
  assert.ok(template.includes('{{if .Note}}<small class="pipeline-line-note-text">Saved note: {{.Note}}</small>{{end}}'),
    "matching plan lines still show their saved note as read-only text");
  assert.ok(template.includes('data-pipeline-draft-key="job-note"'), "the job note is untouched");
});

test("the Plan table is sized for the 1280px workspace without touching global styles", function () {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  assert.ok(css.includes(".pipeline-workspace { display: grid; grid-template-columns: clamp(240px, 24%, 300px) minmax(0, 1fr);"),
    "the queue track leaves the Plan enough width at 1280px");
  assert.ok(css.includes(".pipeline-queue-head { flex-wrap: wrap; }"), "the queue header can wrap");
  assert.ok(css.includes(".pipeline-lines th, .pipeline-lines td { padding: .3rem 5px; }"),
    "Plan cells use compact horizontal padding");
  assert.ok(css.includes(".pipeline-lines thead th {") && css.includes("white-space: normal; overflow-wrap: normal; word-break: normal;"),
    "the Suggested split header wraps only on its space");
  assert.ok(css.includes(".pipeline-lines .pipeline-line-runs small { white-space: nowrap; }"),
    "left-to-make figures stay on one line");
  assert.ok(css.includes(".pipeline-lines th:first-child, .pipeline-lines td:first-child { min-width: 12rem; }"),
    "the product column keeps a readable minimum");
  assert.ok(css.includes(".pipeline-lines th:nth-child(5), .pipeline-lines td:nth-child(5) { min-width: 7rem; }") &&
    css.includes(".pipeline-lines .pipeline-site-picker, .pipeline-lines .pipeline-site-picker select { min-width: 7rem; }"),
    "the Site dropdown keeps a useful minimum");
  assert.ok(css.includes(".pipeline-lines .pipeline-line-actions .btn { padding-left: .33rem; padding-right: .33rem; }"),
    "Plan Progress buttons stay whole and compact");
  assert.ok(css.includes(".pipeline-plan { min-width: 0; }"), "the Plan panel cannot push the viewport wide");
});

test("the Plan progress column shrinks to its action buttons without a fixed minimum", function () {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  assert.ok(!css.includes("min-width: 16rem"), "the old wide action-form minimum is gone");
  assert.ok(css.includes(".pipeline-line-form { display: inline-flex; flex-wrap: nowrap; align-items: center; gap: .35rem; min-width: 0; }"));
  assert.ok(css.includes(".pipeline-line-actions { display: inline-flex; flex-wrap: nowrap; gap: .25rem; }"));
  assert.ok(css.includes(".pipeline-line-progress { width: 1%; white-space: nowrap; }"));
  assert.ok(template.includes('<th class="pipeline-line-progress">Progress</th>'));
  assert.ok(template.includes('<td class="pipeline-line-progress"><form method="post" class="pipeline-line-form"'));
});

test("Breakdown filtering keeps matching Sources rows and their detail rows visible", function () {
  const env = install({ view: "breakdown" });
  const sourceMatch = new El("tr", { id: "pipeline-source-1", "data-search": "Parent item Child widget" });
  const detailMatch = new El("tr", { class: "pipeline-source-detail", "data-search": "Parent item Child widget" });
  const sourceOther = new El("tr", { id: "pipeline-source-2", "data-search": "Other item" });
  const detailOther = new El("tr", { class: "pipeline-source-detail", "data-search": "Other item" });
  env.panel.append(sourceMatch, detailMatch, sourceOther, detailOther);

  env.filter.value = "child widget";
  dispatch(env.filter, "input");
  assert.equal(sourceMatch.hidden, false, "the matching Sources row stays visible");
  assert.equal(detailMatch.hidden, false, "its matching details row stays visible");
  assert.equal(sourceOther.hidden, true, "a non-matching Sources row is hidden");
  assert.equal(detailOther.hidden, true, "its details row is hidden with it");
  assert.equal(env.panelNone.hidden, true);

  env.filter.value = "nothing here";
  dispatch(env.filter, "input");
  assert.equal(sourceMatch.hidden, true);
  assert.equal(detailMatch.hidden, true);
  assert.equal(env.panelNone.hidden, false);

  env.filter.value = "";
  dispatch(env.filter, "input");
  assert.equal(sourceMatch.hidden, false, "clearing the filter restores the rows");
  assert.equal(detailMatch.hidden, false);
  assert.equal(env.panelNone.hidden, true);
});

test("Breakdown links and hashes open collapsed step detail rows", function () {
  const env = install({ view: "breakdown" });
  const row = new El("tr", { class: "pipeline-source-detail" });
  const cell = new El("td");
  const sharedDetails = new El("details", { class: "pipeline-step-card", id: "pipeline-step-2", "data-pipeline-disclosure": "step:shared" });
  sharedDetails.open = false;
  const anchor = new El("span", { class: "pipeline-anchor", id: "pipeline-step-key-target:1" });
  sharedDetails.appendChild(anchor);
  cell.appendChild(sharedDetails);
  row.appendChild(cell);
  env.panel.appendChild(row);

  const link = new El("a", { href: "#pipeline-step-2" });
  env.panel.appendChild(link);
  dispatch(link, "click");
  assert.equal(sharedDetails.open, true, "jumping opens the collapsed step details row");

  sharedDetails.open = false;
  env.window.location.hash = "#pipeline-step-key-target%3a1";
  fireWindow(env, "hashchange", {});
  assert.equal(sharedDetails.open, true, "a percent-encoded hash opens the collapsed step details row");
});

test("the Plan Runs tooltip edits runs and blueprint efficiency as a real server-posted form", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  const editAt = plan.indexOf('class="pipeline-plan-run-edit"');
  assert.ok(editAt >= 0, "the Runs tooltip carries the editor form");
  const formStart = plan.lastIndexOf("<form", editAt);
  const formEnd = plan.indexOf("</form>", editAt);
  assert.ok(formStart >= 0 && formEnd > formStart);
  assert.ok(plan.lastIndexOf("<form", editAt) === formStart, "the editor form does not nest inside another form");
  assert.ok(plan.lastIndexOf("<td", editAt) > plan.lastIndexOf("</td>", editAt), "the editor form sits in the Runs cell");
  const form = plan.slice(formStart, formEnd + "</form>".length);
  for (const want of [
    "data-pipeline-save", "data-pipeline-run-edit", 'data-pipeline-form-key="run-edit:{{$line.StepKey}}"',
    'action="/industry/pipelines/?job={{$.Selected.ID}}&amp;view=plan"',
    'name="revision" value="{{$.Revision}}"', 'name="job_id" value="{{$.Selected.ID}}"',
    'name="view" value="plan"', 'name="action" value="edit_plan_step"',
    'name="product_id" value="{{.ProductID}}"', 'name="target_id" value="{{printf "%d" .TargetID}}"',
    'name="group_mode" value="{{$.PlanGroup}}"', 'name="plan_sort" value="{{$.PlanSort}}"',
    'name="runs_per_line" min="1" step="1" value="{{.RunsPerLine}}"',
    "{{if .CanEfficiency}}", 'name="me" min="0" max="10" step="1" value="{{.ME}}"',
    'name="te" min="0" max="20" step="1" value="{{.TE}}"',
    "{{if not .CanEfficiency}}", 'type="hidden" name="me" value="{{.ME}}"', 'type="hidden" name="te" value="{{.TE}}"',
    'name="reset" value="1"', "formnovalidate",
  ]) {
    assert.ok(form.includes(want), "Plan Runs editor form missing " + want);
  }
  assert.ok(formEnd < plan.indexOf("pipeline-plan-runs-consumers", editAt),
    "the downstream breakdown stays beside the editor");
  assert.ok(!form.includes("data-pipeline-draft"), "the editor does not stage client-side drafts");
  assert.ok(!form.includes("data-pipeline-make"), "the editor does not recalculate make/buy choices");

  for (const want of [
    ".pipeline-plan-run-edit {", ".pipeline-plan-run-edit-fields {",
    "grid-template-columns: repeat(3, minmax(0, 1fr))",
    ".pipeline-plan-run-edit-fields input:focus-visible",
    ".pipeline-plan-tip .pipeline-plan-run-edit-actions .btn",
    ".pipeline-plan-tip .pipeline-plan-run-edit + .pipeline-plan-runs-consumers",
  ]) {
    assert.ok(css.includes(want), "Plan Runs editor CSS missing " + want);
  }
});

function tooltipEditorForm(env) {
  const tip = new El("div", { class: "pipeline-plan-tip" });
  const body = new El("div", { class: "pipeline-plan-tip-body" });
  const form = new El("form", {
    method: "post", class: "pipeline-plan-run-edit",
    "data-pipeline-save": "", "data-pipeline-run-edit": "",
    "data-pipeline-form-key": "run-edit:root:587",
    action: "/industry/pipelines/?job=1&view=plan",
  });
  form.pipelineTipSource = "pipeline-plan-runs-tip-root:587";
  const fields = [
    field("revision", "5"), field("job_id", "1"), field("view", "plan"),
    field("action", "edit_plan_step"), field("product_id", "587"), field("target_id", "0"),
    field("runs_per_line", "4", { type: "number" }),
    field("me", "8", { type: "number" }),
    field("te", "12", { type: "number" }),
  ];
  fields.forEach(function (input) { form.appendChild(input); });
  const save = new El("button", { type: "submit", class: "btn" });
  save.textContent = "Save";
  const reset = new El("button", { type: "submit", class: "btn btn-quiet", name: "reset", value: "1" });
  reset.name = "reset";
  reset.value = "1";
  form.append(save, reset);
  body.appendChild(form);
  tip.appendChild(body);
  env.doc.appendChild(tip);
  return { tip: tip, form: form, fields: fields, save: save, reset: reset };
}

test("a Plan Runs tooltip form saves from the body-level panel and restores focus to the updated Runs trigger", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const freshTrigger = new El("button", {
    type: "button", class: "pipeline-plan-runs",
    "data-pipeline-plan-tip-trigger": "", "aria-describedby": "pipeline-plan-runs-tip-root:587",
  });
  fresh.panel.appendChild(freshTrigger);
  const env = install({ next: next });
  const editor = tooltipEditorForm(env);

  dispatch(editor.form, "submit", { submitter: editor.save });
  assert.equal(env.net.requests.length, 1, "the body-level tooltip form still posts through the panel saver");
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "edit_plan_step");
  assert.equal(posted.get("product_id"), "587");
  assert.equal(posted.get("target_id"), "0", "an intermediate step posts target_id 0");
  assert.equal(posted.get("runs_per_line"), "4");
  assert.equal(posted.get("me"), "8");
  assert.equal(posted.get("te"), "12");
  assert.equal(posted.get("reset"), null, "Save does not send reset");
  assert.equal(editor.save.disabled, true, "the tooltip controls are disabled while saving");

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-panel]"), fresh.panel, "the Plan panel is swapped in");
  assert.equal(freshTrigger.focused, true, "focus returns to the row's new Runs trigger");
});

test("a Plan Runs tooltip Reset posts reset=1 with the normal job identity", function () {
  const env = install();
  const editor = tooltipEditorForm(env);
  dispatch(editor.form, "submit", { submitter: editor.reset });
  assert.equal(env.net.requests.length, 1);
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "edit_plan_step");
  assert.equal(posted.get("reset"), "1");
  assert.equal(posted.get("revision"), "5");
  assert.equal(posted.get("job_id"), "1");
  assert.equal(posted.get("product_id"), "587");
});

// --- target product cards and the top summary -----------------

test("target cards save runs and lines with every target's settings through update", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6", jobNote: "Server note",
    cardsPanel: {
      revision: "6", cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "4", lines: "3", total: "12", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
    cards: [
      { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "4", lines: "3", inventable: true },
      { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1" },
    ],
  });
  const env = install({ next: next, jobNote: "Server note" });
  env.noteBox.value = "Keep me";
  dispatch(env.noteBox, "input");
  env.cardItems[0].runs.value = "4";
  dispatch(env.cardItems[0].runs, "input");
  assert.equal(env.cardItems[0].total.textContent, "(x12)", "the total follows the edited runs");
  assert.equal(env.cardStatus.textContent, "Unsaved changes");

  dispatch(env.cardsForm, "submit", { submitter: env.cardSave });
  assert.equal(env.net.requests.length, 1);
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "update");
  assert.equal(posted.get("job_id"), "1");
  assert.equal(posted.get("name"), "Fleet hulls");
  assert.equal(posted.get("mode"), "build_new");
  assert.deepEqual(posted.getAll("target_id"), ["77", "78"]);
  assert.deepEqual(posted.getAll("product_id"), ["587", "11400"]);
  assert.deepEqual(posted.getAll("recipe_kind"), ["blueprint", "blueprint"]);
  assert.deepEqual(posted.getAll("recipe_id"), ["691", "11401"]);
  assert.deepEqual(posted.getAll("runs"), ["4", "1"]);
  assert.deepEqual(posted.getAll("lines"), ["3", "1"]);
  assert.deepEqual(posted.getAll("target_me"), ["", ""]);
  assert.deepEqual(posted.getAll("target_te"), ["", ""]);
  assert.deepEqual(posted.getAll("target_facility"), ["42", ""]);
  assert.deepEqual(posted.getAll("target_decryptor"), ["", ""]);
  assert.deepEqual(posted.getAll("target_origin"), ["", ""]);
  assert.deepEqual(posted.getAll("target_science_mode"), ["", ""]);
  assert.equal(posted.get("remainder_runs"), null, "the card form does not post an unsupported remainder field");

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const livePanel = document.querySelector("[data-pipeline-cards-panel]");
  assert.notEqual(livePanel, env.cardsPanel, "the card panel is swapped in from the answer");
  assert.ok(values(document).every(function (value) { return value === "6"; }), "every revision field follows the saved queue");
  assert.equal(document.querySelector("[data-pipeline-cards-status]").textContent, "Targets saved.");
  assert.equal(document.querySelector('[id="pipeline-card-runs-77"]').value, "4");
  assert.equal(document.querySelector('[id="pipeline-target-77"]').querySelector('[name="runs"]').value, "4",
    "the job editor target row follows the saved card too");
  assert.equal(document.querySelector('[name="job_note"]').value, "Keep me",
    "an unsaved job note survives a card save");
});

test("a site save refreshes the profit header and card settings while keeping card drafts and job note", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6", jobNote: "",
    profit: { cost: "2,000.00 ISK", value: "2,500.00 ISK", profit: "500.00 ISK", rate: "25.00%", loss: false },
    cardsPanel: {
      revision: "6", cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const env = install({
    next: next, jobNote: "",
    profit: { cost: "1,000.00 ISK", value: "1,500.00 ISK", profit: "500.00 ISK", rate: "50.00%", loss: false },
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6", facility: "", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  env.cardItems[0].runs.value = "9";
  dispatch(env.cardItems[0].runs, "input");
  env.noteBox.value = "Remember me";
  dispatch(env.noteBox, "input");

  env.first.site.select.value = "42";
  dispatch(env.first.site.select, "change");
  assert.equal(env.net.requests.length, 1);
  assert.equal(bodyOf(env.net.requests[0]).get("action"), "site");

  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const profit = document.querySelector("[data-pipeline-profit]");
  assert.ok(profit, "the refreshed header carries its summary");
  assert.ok(profit.textContent.includes("2,000.00 ISK"), "cost is refreshed from the answer");
  assert.ok(profit.textContent.includes("2,500.00 ISK"), "value is refreshed from the answer");
  assert.ok(profit.textContent.includes("500.00 ISK"), "profit is refreshed from the answer");
  assert.ok(profit.textContent.includes("25.00%"), "rate is refreshed from the answer");
  assert.ok(!profit.textContent.includes("1,000.00 ISK"), "the old cost is gone");
  assert.equal(env.jobHeader.parentNode, null, "the old job header is replaced");

  const liveForm = document.querySelector("[data-pipeline-cards-form]");
  assert.notEqual(liveForm, env.cardsForm, "the card panel is refreshed from the same answer");
  const liveRifter = document.querySelector('[data-pipeline-card-id="77"]');
  assert.equal(liveRifter.querySelector('[name="runs"]').value, "9", "the unsaved runs draft survives");
  assert.equal(liveRifter.querySelector('[name="target_facility"]').value, "42",
    "the hidden site is refreshed so the next card save cannot post the old site");
  assert.equal(document.querySelector('[name="job_note"]').value, "Remember me",
    "the unsaved job note survives the panel swap");

  const nextSave = document.querySelector("[data-pipeline-cards-save]");
  dispatch(liveForm, "submit", { submitter: nextSave });
  assert.equal(env.net.requests.length, 2);
  const cardPosted = bodyOf(env.net.requests[1]);
  assert.equal(cardPosted.get("action"), "update");
  assert.equal(cardPosted.get("revision"), "6");
  assert.deepEqual(cardPosted.getAll("runs"), ["9", "1"]);
  assert.deepEqual(cardPosted.getAll("target_facility"), ["42", ""],
    "the subsequent card save posts the refreshed site, not the stale one");
});

test("a Plan popup save refreshes card splits and profit while keeping another card draft and job note", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6", jobNote: "",
    profit: { cost: "1,200.00 ISK", value: "1,800.00 ISK", profit: "600.00 ISK", rate: "50.00%", loss: false },
    cardsPanel: {
      revision: "6", cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "6", lines: "4", remainder: "2", total: "20",
          splitText: "Split 3 × 6 + 2 · 20 total", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const env = install({ next: next, jobNote: "" });
  env.cardItems[1].runs.value = "7";
  dispatch(env.cardItems[1].runs, "input");
  env.noteBox.value = "Keep note";
  dispatch(env.noteBox, "input");
  const editor = tooltipEditorForm(env);
  dispatch(editor.form, "submit", { submitter: editor.save });
  assert.equal(env.net.requests.length, 1);
  assert.equal(bodyOf(env.net.requests[0]).get("action"), "edit_plan_step");
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();
  const liveProfit = document.querySelector("[data-pipeline-profit]");
  assert.ok(liveProfit && liveProfit.textContent.includes("1,200.00 ISK"), "profit header refreshes from the popup save answer");
  const liveRifter = document.querySelector('[data-pipeline-card-id="77"]');
  assert.equal(liveRifter.querySelector("[data-pipeline-card-total]").textContent, "(x20)");
  assert.equal(liveRifter.querySelector("[data-pipeline-card-split-text]").textContent, "Split 3 × 6 + 2 · 20 total");
  assert.equal(document.querySelector('[data-pipeline-card-id="78"]').querySelector('[name="runs"]').value, "7",
    "the other card's unsaved runs draft survives the refresh");
  assert.equal(document.querySelector('[name="job_note"]').value, "Keep note",
    "the unsaved job note survives the popup swap");
});

test("a Plan popup save syncs the bottom editor target row and defaults without touching unrelated drafts", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6",
    cardsPanel: {
      revision: "6", cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "6", lines: "4", remainder: "2", total: "20",
          splitText: "Split 3 × 6 + 2 · 20 total", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
    cards: [
      { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "6", lines: "4", me: "8", te: "12", inventable: true },
      { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1" },
    ],
  });
  const env = install({ next: next });
  const editorRifter = env.cards[0].row;
  const editorJaguar = env.cards[1].row;
  assert.ok(editorRifter && editorJaguar, "the fixture renders both job editor target rows");
  const dirtyTE = editorRifter.querySelector('[name="target_te"]');
  dirtyTE.value = "3";
  const dirtyJaguarRuns = editorJaguar.querySelector('[name="runs"]');
  dirtyJaguarRuns.value = "8";

  const editor = tooltipEditorForm(env);
  dispatch(editor.form, "submit", { submitter: editor.save });
  assert.equal(env.net.requests.length, 1);
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const runs = editorRifter.querySelector('[name="runs"]');
  const lines = editorRifter.querySelector('[name="lines"]');
  const me = editorRifter.querySelector('[name="target_me"]');
  assert.equal(runs.value, "6", "the editor runs follow the popup resplit");
  assert.equal(runs.defaultValue, "6", "and the default follows, so a later Save changes posts the new runs");
  assert.equal(lines.value, "4", "the editor lines follow the popup resplit");
  assert.equal(lines.defaultValue, "4");
  assert.equal(me.value, "8", "the editor efficiency follows the popup save");
  assert.equal(me.defaultValue, "8");
  assert.equal(dirtyTE.value, "3", "a dirty efficiency draft on the same row is kept");
  assert.equal(dirtyTE.defaultValue, "", "and its default is not rewritten under the draft");
  assert.equal(dirtyJaguarRuns.value, "8", "an unrelated editor draft is kept");
  assert.ok(values(document).every(function (value) { return value === "6"; }), "revision fields follow the saved queue");
});

test("a card shows its remainder split, keeps it on other saves, and makes an explicit change clear", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "6", lines: "4", remainder: "2", total: "20",
          splitText: "Split 3 × 6 + 2 · 20 total", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.total.textContent, "(x20)", "the card shows the committed total including the shorter final line");
  assert.equal(rifter.splitText.textContent, "Split 3 × 6 + 2 · 20 total");
  assert.equal(rifter.splitNote.textContent, "Changing runs or lines evens this split.");

  // Editing another card leaves this split alone.
  env.cardItems[1].runs.value = "3";
  dispatch(env.cardItems[1].runs, "input");
  assert.equal(rifter.total.textContent, "(x20)");
  assert.equal(rifter.splitText.textContent, "Split 3 × 6 + 2 · 20 total");
  assert.equal(env.cardItems[1].total.textContent, "(x3)");

  // Changing the line count is an explicit new split.
  rifter.lines.value = "5";
  dispatch(rifter.lines, "input");
  assert.equal(rifter.total.textContent, "(x30)", "the preview follows the new even split");
  assert.equal(rifter.splitText.textContent, "Even split 5 × 6 · 30 total");
  assert.equal(rifter.splitNote.textContent, "Unsaved change: saving clears the remainder split.");
  assert.ok(rifter.split.classList.contains("is-changed"));

  // Putting the saved lines back restores the saved remainder preview.
  rifter.lines.value = "4";
  dispatch(rifter.lines, "input");
  assert.equal(rifter.total.textContent, "(x20)");
  assert.equal(rifter.splitText.textContent, "Split 3 × 6 + 2 · 20 total");
  assert.equal(rifter.splitNote.textContent, "Changing runs or lines evens this split.");
  assert.equal(rifter.split.classList.contains("is-changed"), false);

  // Changing runs per line is also an explicit new split.
  rifter.runs.value = "5";
  dispatch(rifter.runs, "input");
  assert.equal(rifter.total.textContent, "(x20)");
  assert.equal(rifter.splitText.textContent, "Even split 4 × 5 · 20 total");
  assert.ok(rifter.split.classList.contains("is-changed"));

  // Back to the saved figures: saving another card keeps this target's
  // runs/lines unchanged and posts no unsupported remainder field.
  rifter.runs.value = "6";
  dispatch(rifter.runs, "input");
  dispatch(env.cardsForm, "submit", { submitter: env.cardSave });
  assert.equal(env.net.requests.length, 1);
  const posted = bodyOf(env.net.requests[0]);
  assert.deepEqual(posted.getAll("runs"), ["6", "3"]);
  assert.deepEqual(posted.getAll("lines"), ["4", "1"]);
  assert.equal(posted.get("remainder_runs"), null);
  assert.equal(rifter.total.textContent, "(x20)");
  assert.equal(rifter.splitText.textContent, "Split 3 × 6 + 2 · 20 total");
});

test("the target card template renders the remainder split and the job summary fields", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  for (const needle of [
    '{{define "pipeline-profit-summary"}}', "{{.Cost}}", "{{.Value}}", "{{.Profit}}", "{{.Rate}}",
    "{{if .Loss}}", "{{.Missing}}", ".RemainderRuns", "TotalRunsWithRemainder", "RunsSplit",
    "data-pipeline-card-remainder", "data-pipeline-card-split-text", "data-pipeline-card-split-note",
    "data-pipeline-cards-panel", "data-pipeline-cards-form", "data-pipeline-card-remove",
    "pipeline-profit-help", "manufacturing, reaction or invention installation fees when available",
    "Excludes market taxes, other freight, BPC costs, copying fees and unavailable invention installation fees.",
    "customs and courier settings in My structures",
    "{{if .Missing}}<p class=\"pipeline-profit-missing", "{{if .Cost}}{{.Cost}}{{else}}—{{end}}",
    'data-pipeline-card-menu="site"', 'data-pipeline-card-menu="decryptor"',
    "data-pipeline-card-menu-select", "data-pipeline-card-menu-fallback", "data-pipeline-job-settings",
    'placeholder="{{if $target.Card.ME}}', "Card.HullID", "Card.DecryptorID", "Card.Sites",
    'data-hull-id="{{.HullID}}"', 'data-copied-icon="{{$target.Card.HullID}}"',
    'form="pipeline-delete-form"', 'id="pipeline-delete-form"', "pipeline-delete-external", 'data-confirm="Delete ',
  ]) {
    assert.ok(template.includes(needle), "the page renders " + needle);
  }
  for (const focusRule of [
    ".pipeline-card-menu:focus-within { outline: 2px solid var(--accent); outline-offset: 2px; }",
    ".pipeline-card-actions .btn:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }",
    ".pipeline-job-settings > summary:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px;",
    ".pipeline-card-science-field select:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }",
  ]) {
    assert.ok(css.includes(focusRule), "icon and disclosure controls show a visible Tab focus ring: " + focusRule);
  }
  assert.ok(!template.includes('Settings<span class="sr-only">'), "the card settings control does not leak screen-reader text");
  assert.ok(css.includes(".pipeline-cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 18.5rem), 1fr));"),
    "the cards lay out in a responsive grid");
  assert.ok(css.includes(".pipeline-card-split.is-changed"), "an explicit new split is visually called out");
});

test("removing a target card posts the remaining targets, restores a refused removal and swaps on success", async function () {
  const env = install();
  dispatch(env.cardItems[0].remove, "click");
  assert.equal(env.net.requests.length, 1);
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "update");
  assert.deepEqual(posted.getAll("target_id"), ["78"], "only the remaining target is posted");
  assert.equal(env.cardGrid.children.length, 1);
  env.net.requests[0].resolve(failResponse());
  await flush();
  assert.equal(env.cardGrid.children.length, 2, "a refused removal puts the card back");
  assert.equal(env.cardGrid.children[0], env.cardItems[0].card, "in its original place");

  const next = new Doc();
  buildPage(next, {
    revision: "6",
    cardsPanel: {
      revision: "6", cards: [
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const successEnv = install({ next: next });
  dispatch(successEnv.cardItems[0].remove, "click");
  successEnv.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();
  assert.equal(document.querySelectorAll("[data-pipeline-card]").length, 1);
  assert.equal(document.querySelector("[data-pipeline-card]").getAttribute("data-pipeline-card-id"), "78");
  assert.equal(document.querySelector("[data-pipeline-cards-status]").textContent, "Target removed.");

  const single = install({ cardsPanel: { cards: [
    { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6" },
  ] } });
  assert.equal(single.cardItems[0].remove.disabled, true, "the last target cannot be removed");
});

test("quick add searches from the cards panel and posts a new target through update", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6",
    cardsPanel: {
      revision: "6", cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6", facility: "42", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
        { id: "79", product: "92001", recipe: "91001", name: "Example", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const env = install({ next: next });
  dispatch(env.cardAdd, "click");
  assert.equal(env.cardSearch.hidden, false, "the card search opens");
  env.cardSearchInput.value = "Example";
  dispatch(env.cardSearch, "submit");
  assert.equal(env.net.requests.length, 1);
  assert.match(env.net.requests[0].url, /\/industry\/pipelines\/search\?q=Example&job=1$/);
  env.net.requests[0].resolve(okResponse([{ ProductID: 92001, Name: "Example", Kind: "blueprint", RecipeID: 91001, Inventable: true, MaxRuns: 10 }]));
  await flush();
  const pick = env.cardSearchResults.querySelector("[data-pipeline-card-pick]");
  assert.ok(pick, "the matching recipe can be added");
  assert.equal(pick.dataset.product, "92001");
  assert.equal(pick.dataset.kind, "blueprint");
  assert.equal(pick.dataset.recipe, "91001");

  dispatch(pick, "click");
  assert.equal(env.net.requests.length, 2);
  const posted = bodyOf(env.net.requests[1]);
  assert.equal(posted.get("action"), "update");
  assert.deepEqual(posted.getAll("product_id"), ["587", "11400", "92001"]);
  assert.deepEqual(posted.getAll("recipe_kind"), ["blueprint", "blueprint", "blueprint"]);
  assert.deepEqual(posted.getAll("recipe_id"), ["691", "11401", "91001"]);
  assert.deepEqual(posted.getAll("target_id"), ["77", "78", ""]);
  assert.deepEqual(posted.getAll("runs"), ["2", "1", "1"]);
  assert.deepEqual(posted.getAll("lines"), ["3", "1", "1"]);
  assert.deepEqual(posted.getAll("target_me"), ["", "", ""]);
  assert.deepEqual(posted.getAll("target_facility"), ["42", "", ""]);

  env.net.requests[1].resolve(okResponse("<html></html>"));
  await flush();
  const added = document.querySelector('[data-pipeline-card-product="92001"]');
  assert.ok(added, "the added product card is rendered");
  assert.equal(added.querySelector('[name="runs"]').focused, true, "focus lands on the new card's runs");
  assert.equal(document.querySelector("[data-pipeline-cards-status]").textContent, "Target added.");
});

test("card menus and overrides post site, decryptor, ME/TE, origin and science through update", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6", facility: "42", inventable: true, decryptorID: "34201" },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.me.getAttribute("placeholder"), "—", "ME placeholder comes from the effective value");
  assert.equal(rifter.facility.closest("[data-pipeline-card-menu]").getAttribute("title"), "Raitaru");
  assert.equal(rifter.decryptorImg.hidden, false, "the selected decryptor icon is shown");
  assert.equal(rifter.decryptorFallback.hidden, true);

  rifter.me.value = "8";
  dispatch(rifter.me, "input");
  rifter.te.value = "12";
  dispatch(rifter.te, "input");
  rifter.facility.value = "0";
  dispatch(rifter.facility, "change");
  assert.equal(env.cardStatus.textContent, "Unsaved changes");
  assert.equal(rifter.facility.closest("[data-pipeline-card-menu]").getAttribute("title"), "Automatic");
  assert.equal(rifter.facility.getAttribute("aria-label"), "Production site for Rifter: Automatic");
  rifter.decryptor.value = "0";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorImg.hidden, true, "no decryptor shows the fallback icon, not the old decryptor icon");
  assert.equal(rifter.decryptorFallback.hidden, false);
  assert.equal(rifter.decryptor.closest("[data-pipeline-card-menu]").getAttribute("title"), "No decryptor");
  rifter.origin.value = "30752";
  dispatch(rifter.origin, "change");
  rifter.science.value = "invent";
  dispatch(rifter.science, "change");
  assert.equal(rifter.decryptor.closest("[data-pipeline-card-menu]").hidden, false, "inventing keeps the decryptor control");

  dispatch(env.cardsForm, "submit", { submitter: env.cardSave });
  const posted = bodyOf(env.net.requests[0]);
  assert.equal(posted.get("action"), "update");
  assert.equal(posted.get("name"), "Fleet hulls", "job name comes from the compact job settings");
  assert.equal(posted.get("mode"), "build_new", "job mode comes from the compact job settings");
  assert.deepEqual(posted.getAll("target_id"), ["77", "78"]);
  assert.deepEqual(posted.getAll("runs"), ["2", "1"]);
  assert.deepEqual(posted.getAll("lines"), ["3", "1"]);
  assert.deepEqual(posted.getAll("target_me"), ["8", ""]);
  assert.deepEqual(posted.getAll("target_te"), ["12", ""]);
  assert.deepEqual(posted.getAll("target_facility"), ["0", ""]);
  assert.deepEqual(posted.getAll("target_decryptor"), ["0", ""]);
  assert.deepEqual(posted.getAll("target_origin"), ["30752", ""]);
  assert.deepEqual(posted.getAll("target_science_mode"), ["invent", ""]);
  assert.deepEqual(posted.getAll("product_id"), ["587", "11400"]);
  assert.deepEqual(posted.getAll("recipe_kind"), ["blueprint", "blueprint"]);
  assert.deepEqual(posted.getAll("recipe_id"), ["691", "11401"]);
});

test("card select and job-setting drafts survive another save while undrafted settings refresh from the answer", async function () {
  const next = new Doc();
  buildPage(next, {
    revision: "6",
    cardsPanel: {
      revision: "6", name: "Server renamed", mode: "build_new",
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "42", inventable: true, decryptor: "", origin: "", scienceMode: "" },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const env = install({
    next: next,
    cardsPanel: {
      name: "Fleet hulls", mode: "build_new",
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "", inventable: true, decryptor: "", origin: "", scienceMode: "" },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  rifter.decryptor.value = "34201";
  dispatch(rifter.decryptor, "change");
  rifter.me.value = "7";
  dispatch(rifter.me, "input");
  rifter.origin.value = "30752";
  dispatch(rifter.origin, "change");
  env.jobName.value = "My draft job";
  dispatch(env.jobName, "input");
  env.jobMode.value = "stock_target";
  dispatch(env.jobMode, "change");

  const editor = tooltipEditorForm(env);
  dispatch(editor.form, "submit", { submitter: editor.save });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  const liveRifter = document.querySelector('[data-pipeline-card-id="77"]');
  assert.equal(liveRifter.querySelector('[name="target_facility"]').value, "42",
    "an undrafted site takes the fresh server value, never the stale one");
  assert.equal(liveRifter.querySelector('[name="target_decryptor"]').value, "34201",
    "the unsaved decryptor draft survives the AJAX refresh");
  assert.equal(liveRifter.querySelector('[name="target_me"]').value, "7", "the unsaved ME draft survives");
  assert.equal(liveRifter.querySelector('[name="target_origin"]').value, "30752", "the unsaved origin draft survives");
  assert.equal(document.querySelector('[id="pipeline-job-name"]').value, "My draft job", "the unsaved job name survives");
  assert.equal(document.querySelector('[id="pipeline-job-mode"]').value, "stock_target", "the unsaved job mode survives");
  const decryptorMenu = liveRifter.querySelector('[data-pipeline-card-menu="decryptor"]');
  assert.equal(decryptorMenu.getAttribute("title"), "Accelerant", "the refreshed card names the drafted selection");

  const liveForm = document.querySelector("[data-pipeline-cards-form]");
  dispatch(liveForm, "submit", { submitter: document.querySelector("[data-pipeline-cards-save]") });
  const posted = bodyOf(env.net.requests[1]);
  assert.equal(posted.get("name"), "My draft job");
  assert.equal(posted.get("mode"), "stock_target");
  assert.deepEqual(posted.getAll("target_facility"), ["42", ""], "the next card save posts the fresh site");
  assert.deepEqual(posted.getAll("target_decryptor"), ["34201", ""]);
  assert.deepEqual(posted.getAll("target_me"), ["7", ""]);
  assert.deepEqual(posted.getAll("target_origin"), ["30752", ""]);
});

test("target cards have no reorder arrows and keep their shown order on save", function () {
  const env = install();
  assert.equal(document.querySelectorAll("[data-pipeline-card-move]").length, 0, "cards carry no reorder arrows");
  assert.equal(env.cardItems[0].card.querySelectorAll("button").length, 1,
    "a card has only its remove button in the header actions");
  dispatch(env.cardsForm, "submit", { submitter: env.cardSave });
  const posted = bodyOf(env.net.requests[0]);
  assert.deepEqual(posted.getAll("target_id"), ["77", "78"], "the rendered order is posted unchanged");
  assert.deepEqual(posted.getAll("product_id"), ["587", "11400"]);
});

test("Reapply defaults asks for native confirmation and cancel posts nothing", function () {
  const env = install({ confirmAnswer: false });
  const event = dispatch(env.reapplyForm, "submit", { submitter: env.reapplyButton });
  assert.equal(env.net.confirmCalls.length, 1, "the native confirm is shown once");
  assert.match(env.net.confirmCalls[0], /Reapply the saved default settings to this job/);
  assert.match(env.net.confirmCalls[0], /kept unless you tick Clear overrides/);
  assert.equal(event.defaultPrevented, true, "Cancel prevents the direct form POST");
  assert.equal(env.net.requests.length, 0, "Cancel sends nothing");
});

test("Reapply defaults posts directly after confirmation and confirms clearing overrides", function () {
  const env = install({ confirmAnswer: true });
  let event = dispatch(env.reapplyForm, "submit", { submitter: env.reapplyButton });
  assert.equal(event.defaultPrevented, false, "OK lets the direct form POST continue");
  assert.equal(env.net.confirmCalls.length, 1);
  assert.match(env.net.confirmCalls[0], /kept unless you tick Clear overrides/);
  assert.equal(env.net.requests.length, 0, "reapply is a normal page POST, not an AJAX save");

  env.net.confirmCalls.length = 0;
  env.reapplyClear.checked = true;
  event = dispatch(env.reapplyForm, "submit", { submitter: env.reapplyButton });
  assert.equal(event.defaultPrevented, false);
  assert.equal(env.net.confirmCalls.length, 1);
  assert.match(env.net.confirmCalls[0], /clear this job's manual overrides and Make or Buy choices/i,
    "clearing overrides has explicit confirmation wording");
});

test("the new-job actions put Create plan beside Create job and keep Create job the Enter default", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const start = template.indexOf('<div class="pipeline-actions">');
  assert.ok(start >= 0, "the new job form has actions");
  const actions = template.slice(start, template.indexOf("</div>", start));
  const createPos = actions.indexOf("Create job");
  const planPos = actions.indexOf('name="action" value="create_plan"');
  assert.ok(createPos >= 0 && planPos > createPos, "Create plan sits immediately after Create job");
  assert.ok(actions.includes("{{if not .Selected.ID}}<button class=\"btn btn-quiet\" type=\"submit\" name=\"action\" value=\"create_plan\">Create plan</button>{{end}}"),
    "Create plan exists only on the new form");
  assert.equal((template.match(/value="create_plan"/g) || []).length, 1, "only one Create plan control is rendered");
  assert.ok(actions.slice(0, planPos).includes(">Create job</button>") || actions.slice(0, planPos).includes("Save changes"),
    "Create job remains the first submit button for Enter");
  assert.ok(css.includes(".pipeline-actions { display: flex;"), "the actions sit beside each other");
});

test("the card template carries the single-source controls and keeps the new-job editor behind its condition", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  for (const needle of [
    'name="target_facility"', 'name="target_decryptor"', 'name="target_me"', 'name="target_te"',
    'name="target_origin"', 'name="target_science_mode"', 'name="product_id"', 'name="recipe_kind"', 'name="recipe_id"',
    "data-pipeline-card-total", "data-pipeline-card-science", "data-pipeline-job-settings",
    "data-pipeline-reapply=", 'name="clear_overrides"', 'name="action" value="reapply"', 'name="token"',
    "{{if not .Selected.ID}}", "New job", "Enter a target manually",
  ]) {
    assert.ok(template.includes(needle), "the page renders " + needle);
  }
  for (const gone of ["pipeline-reapply-preview", "preview=1", "Reapply copied defaults"]) {
    assert.ok(!template.includes(gone), "the page no longer renders the giant preview: " + gone);
  }
  assert.ok(!template.includes("data-pipeline-card-move"), "the target cards render no reorder arrows");
  assert.ok(!template.includes("pipeline-card-advanced"), "the old Advanced details block is gone");
  assert.ok(!template.includes("pipeline-card-move"), "the old move control styles are gone");
  assert.ok(css.includes(".pipeline-card-field-compact"), "ME/TE boxes are smaller");
  assert.ok(css.includes(".pipeline-card-science-field"), "science choices sit in a compact condition row");
  assert.ok(!template.includes("Card.HullID") || template.includes("pipeline-card-menu-fallback"),
    "facility and decryptor icon menus carry a non-emoji SVG fallback");
  assert.ok(css.includes(".pipeline-card-menu-select {") && css.includes("opacity: 0;"),
    "the icon menus overlay a native select for keyboard and no-JS use");
});

test("changing the site menu shows that option's structure icon and never leaves the old one behind", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "42", hullID: "35825", siteText: "Raitaru", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.siteImg.hidden, false);
  assert.equal(rifter.siteImg.getAttribute("src"), "https://images.evetech.net/types/35825/icon?size=32");
  assert.equal(rifter.siteFallback.hidden, true);

  rifter.facility.value = "43";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Azbel");
  assert.equal(rifter.siteImg.getAttribute("src"), "https://images.evetech.net/types/35826/icon?size=32",
    "the chosen saved site uses its own hull type icon");
  assert.equal(rifter.siteFallback.hidden, true);

  rifter.facility.value = "44";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Unknown Site");
  assert.equal(rifter.siteImg.hidden, true, "an option without hull metadata does not keep the previous structure icon");
  assert.equal(rifter.siteFallback.hidden, false, "it shows the generic site icon until saved");

  rifter.facility.value = "0";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Automatic");
  assert.equal(rifter.siteImg.hidden, false);
  assert.equal(rifter.siteImg.getAttribute("src"), "https://images.evetech.net/types/35825/icon?size=32",
    "Automatic returns to the server-resolved structure icon");
  assert.equal(rifter.siteFallback.hidden, true);

  rifter.facility.value = "";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Copied default");
  assert.equal(rifter.siteImg.getAttribute("src"), "https://images.evetech.net/types/35825/icon?size=32");
  assert.equal(rifter.siteFallback.hidden, true);
});

test("Delete job lives inside Job settings and submits its separate confirmed form", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const settingsStart = template.indexOf('class="pipeline-job-settings"');
  const settingsEnd = template.indexOf("</details>", settingsStart);
  const settings = template.slice(settingsStart, settingsEnd);
  assert.ok(settings.includes('form="pipeline-delete-form"'), "the Delete job button sits in Job settings");
  assert.ok(settings.includes(">Delete job</button>"));
  const deleteForm = template.slice(template.indexOf('id="pipeline-delete-form"'));
  const deleteFormEnd = deleteForm.indexOf("</form>");
  const formMarkup = deleteForm.slice(0, deleteFormEnd);
  assert.ok(formMarkup.includes("data-confirm=\"Delete "), "the separate delete form keeps its confirmation");
  assert.ok(formMarkup.includes('name="revision"') && formMarkup.includes('name="job_id"'));
  assert.ok(formMarkup.includes('name="action" value="delete"'), "the external delete form submits the delete action");
  assert.ok(!formMarkup.includes("</button>"), "the external delete form has no button stacked under Save targets");
  const cardsFormStart = template.indexOf('id="pipeline-cards-form"');
  const cardsFormEnd = template.indexOf("</form>", cardsFormStart);
  assert.ok(!template.slice(cardsFormStart, cardsFormEnd).includes('id="pipeline-delete-form"'),
    "the delete form is not nested inside the card form");
});

test("unchanged copied and automatic menu selections keep the resolved facility and decryptor names", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "", siteResolvedName: "QA12 Jita Factory", hullID: "35825", inventable: true,
          decryptor: "", decryptorName: "Accelerant Decryptor", decryptorID: "34201" },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.siteMenu.getAttribute("title"), "QA12 Jita Factory",
    "the initial copied site hover names only the resolved facility even when another site shares its hull");
  assert.equal(rifter.facility.getAttribute("aria-label"), "Production site for Rifter: Copied default · QA12 Jita Factory");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant Decryptor",
    "the inherited decryptor hover names only the resolved decryptor");
  assert.equal(rifter.decryptor.getAttribute("aria-label"), "Invention decryptor for Rifter: Copied default · Accelerant Decryptor");

  rifter.facility.value = "0";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Automatic",
    "an unsaved switch to Automatic does not guess the resolved site");
  assert.equal(rifter.facility.getAttribute("aria-label"), "Production site for Rifter: Automatic");
  rifter.facility.value = "";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "QA12 Jita Factory",
    "returning to the rendered default restores its resolved name");

  rifter.decryptor.value = "34201";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant");
  rifter.decryptor.value = "";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant Decryptor");
});

test("a card shows origin and science choices only when the recipe needs them", function () {
  const single = install({
    cardsPanel: {
      cards: [{
        id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true,
        originOptions: [["", "Copied default"], ["30752", "Intact Relic"]],
      }],
    },
  });
  const singleCard = single.cardItems[0];
  assert.equal(singleCard.scienceContext.hidden, true, "a single automatic origin needs no science row");
  assert.equal(singleCard.origin.parentNode.hidden, true, "and the origin select stays hidden but posted");
  assert.equal(singleCard.origin.value, "");

  const multi = install({
    cardsPanel: {
      cards: [{
        id: "77", product: "587", recipe: "691", name: "Rifter", inventable: true,
        originOptions: [["", "Copied default"], ["30752", "Intact Relic"], ["30754", "Wrecked Relic"]],
      }],
    },
  });
  const multiCard = multi.cardItems[0];
  assert.equal(multiCard.scienceContext.hidden, false, "multiple origins expose the science row");
  assert.equal(multiCard.origin.parentNode.hidden, false, "the origin choice is available");
  assert.equal(multiCard.science.parentNode.hidden, false, "the science mode is available");
  assert.equal(multiCard.origin.children.length, 3, "all origins remain choices");
});

test("an automatic site keeps its resolved facility name and icon on initial render", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "0", siteResolvedName: "Beta Raitaru", hullID: "35825", inventable: true },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.siteMenu.getAttribute("title"), "Beta Raitaru");
  assert.equal(rifter.facility.getAttribute("aria-label"), "Production site for Rifter: Automatic · Beta Raitaru");
  assert.equal(rifter.siteImg.getAttribute("src"), "https://images.evetech.net/types/35825/icon?size=32");
});

test("target card icon hovers name the concise structure plus its own bonuses and never leak pending bonuses", function () {
  const env = install({
    cardsPanel: {
      cards: [
        { id: "77", product: "587", recipe: "691", name: "Rifter", runs: "2", lines: "3", total: "6",
          facility: "", siteResolvedName: "Alpha Raitaru", siteResolvedTooltip: "Alpha Raitaru · TE 15% · ME 1%",
          hullID: "35825", inventable: true,
          siteOptions: [
            ["", "Copied default"], ["0", "Automatic"],
            ["42", "Raitaru", 35825, "Raitaru · TE 15% · ME 2.98%"],
            ["43", "Azbel", 35826, "Azbel · TE 15% · ME 2.98%"],
            ["44", "Unknown Site"],
          ],
          decryptor: "", decryptorName: "Accelerant Decryptor", decryptorID: "34201",
          decryptorResolvedTooltip: "Accelerant Decryptor · runs +1 · TE +10% · ME +2%",
          decryptorOptions: [
            ["", "Copied default"], ["0", "No decryptor", null, "No decryptor"],
            ["34201", "Accelerant Decryptor", null, "Accelerant Decryptor · runs +1 · TE +10% · ME +2%"],
          ] },
        { id: "78", product: "11400", recipe: "11401", name: "Jaguar", runs: "1", lines: "1", total: "1" },
      ],
    },
  });
  const rifter = env.cardItems[0];
  assert.equal(rifter.siteMenu.getAttribute("title"), "Alpha Raitaru · TE 15% · ME 1%");
  assert.equal(rifter.facility.getAttribute("title"), "Alpha Raitaru · TE 15% · ME 1%");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant Decryptor · runs +1 · TE +10% · ME +2%");
  assert.equal(rifter.decryptor.getAttribute("title"), "Accelerant Decryptor · runs +1 · TE +10% · ME +2%");

  rifter.facility.value = "43";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Azbel · TE 15% · ME 2.98%",
    "a chosen site option carries only that option's own product bonuses");
  rifter.facility.value = "0";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Automatic",
    "a pending Automatic choice never shows another facility's bonuses");
  rifter.facility.value = "44";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Unknown Site",
    "an option without resolved multipliers stays name only");
  rifter.facility.value = "";
  dispatch(rifter.facility, "change");
  assert.equal(rifter.siteMenu.getAttribute("title"), "Alpha Raitaru · TE 15% · ME 1%",
    "returning to the rendered default restores the resolved structure tooltip");

  rifter.decryptor.value = "34201";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant Decryptor · runs +1 · TE +10% · ME +2%",
    "a chosen decryptor option carries its runs, TE and ME bonuses");
  rifter.decryptor.value = "0";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "No decryptor");
  rifter.decryptor.value = "";
  dispatch(rifter.decryptor, "change");
  assert.equal(rifter.decryptorMenu.getAttribute("title"), "Accelerant Decryptor · runs +1 · TE +10% · ME +2%");
});

test("Plan production and invention Time cells use the shared pilot-preview tooltip", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "pipelines.css"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  const invention = template.slice(template.indexOf('{{define "pipeline-invention-ops"}}'), template.indexOf('{{define "pipeline-science-row"}}'));
  assert.ok(plan.includes('class="pipeline-plan-time" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-time-tip-{{.StepKey}}"'),
    "production Time is a focusable shared-tooltip trigger");
  assert.ok(plan.includes('<span data-pipeline-seconds="{{.ResidualSeconds}}">{{.ResidualSeconds}} s</span>') &&
    plan.includes('data-sort="{{.ResidualSeconds}}"') &&
    plan.includes('id="pipeline-plan-time-tip-{{.StepKey}}" hidden'),
    "the visible seconds keep their formatting and numeric sort value next to the hidden preview");
  assert.ok(plan.includes(".PilotPreview.Pilots") && plan.includes(".PilotPreview.Note") && plan.includes("Pilot time data unavailable") &&
    plan.includes("pipeline-time-pilot-row") && plan.includes("pipeline-time-fact") &&
    plan.includes("pipeline-time-note visually-hidden"),
    "production Time lists one compact line per qualified pilot and keeps verbose notes visually hidden");
  assert.ok(!plan.includes("remaining slots by activity"),
    "production Time does not advertise every slot activity in its hover");
  assert.ok(invention.includes('class="pipeline-plan-time" data-pipeline-plan-tip-trigger aria-describedby="pipeline-invention-time-tip-{{.Key}}"'),
    "invention Time uses the same shared tooltip");
  assert.ok(invention.includes("{{if .PilotPreview.Pilots}}") && invention.includes("pipeline-time-pilot-row") &&
    invention.includes('{{if and .Chance (ne .Chance "Unavailable")'),
    "invention Time shows pilot durations and task slots, plus numeric chance only when present");
  assert.ok(invention.includes("$siteShared") && invention.includes('class="pipeline-group-site pipeline-group-site-tip"') &&
    invention.includes('id="pipeline-invention-site-tip" hidden') && invention.includes("{{if $siteExplanation}}"),
    "a shared invention site appears once in the group header with its explanation tooltip");
  assert.ok(css.includes(".pipeline-plan-time {") && css.includes(".pipeline-plan-time:focus-visible") &&
    css.includes(".pipeline-group-site-tip:focus-visible"),
    "time and site triggers reset button chrome and keep focus visible");
  assert.ok(css.includes(".pipeline-time-pilot-row") && css.includes(".pipeline-time-pilots") &&
    css.includes(".pipeline-time-facts") && css.includes("flex-wrap: nowrap") && css.includes("text-overflow: ellipsis"),
    "pilot previews stay on one compact desktop line per pilot without widening the table");
});

test("Plan covered Time dash opens pilot preview only for non-planetary rows with preview data", function () {
  const template = fs.readFileSync(path.join(__dirname, "..", "templates", "pipelines.html"), "utf8");
  const plan = template.slice(template.indexOf('{{define "pipeline-plan-lines"}}'));
  assert.ok(plan.includes('{{else if and (not $planetary) (or .PilotPreview.Pilots .PilotPreview.Note)}} data-sort="-"{{end}}'),
    "covered non-planetary preview rows keep a dash sort value");
  assert.ok(plan.includes('aria-label="No remaining live runs for {{if .Name}}{{.Name}}{{else}}{{.DisplayName}}{{end}} · show pilot time preview"><span class="muted">-</span></button>'),
    "the covered dash stays visible but becomes a focusable pilot-preview trigger");
  assert.ok(plan.includes("No remaining live runs · pilot preview shows gross operation time"),
    "the covered tooltip does not present gross pilot durations as active work");
  assert.ok(plan.includes('data-sort="{{.ResidualSeconds}}"') && plan.includes('<span data-pipeline-seconds="{{.ResidualSeconds}}">'),
    "live rows keep their numeric sort value and active seconds");
  assert.ok(plan.includes('{{else}}<span class="muted" title="No remaining live runs">-</span>{{end}}</td>'),
    "preview-less and planetary rows keep the plain dash");
});

function inputValue(root, name) {
  const input = root.querySelector('input[name="' + name + '"]');
  return input ? input.value : null;
}

function setQueueRects(items, tops) {
  items.forEach(function (item, index) {
    item._rect = { top: tops[index], bottom: tops[index] + 40, left: 0, right: 100, width: 100, height: 40 };
  });
}

function reorderForms(env) {
  return env.doc.querySelectorAll("[data-pipeline-reorder-form]");
}

function dragDataTransfer() {
  return {
    data: {},
    setData(type, value) { this.data[type] = String(value); },
  };
}

test("dragging a queued card from its link posts action=reorder with final position and view fields", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts", "Rifter line"] });
  const [first, second, third] = env.list.children;
  setQueueRects([first, second, third], [0, 50, 100]);
  assert.equal(first._grip.hidden, false, "the grip is revealed for queued cards");
  assert.equal(first.getAttribute("draggable"), "true", "the card is a drag source");
  assert.equal(first._link.getAttribute("draggable"), "false", "the link lets the card drag instead of dragging its URL");

  const transfer = dragDataTransfer();
  const start = dispatch(first._link, "dragstart", { dataTransfer: transfer });
  assert.equal(start.defaultPrevented, false);
  assert.equal(first.classList.contains("is-dragging"), true);
  assert.equal(transfer.data["text/plain"], "1", "the dragged job is named in the drag data");

  const over = dispatch(second, "dragover", { clientY: 80, dataTransfer: transfer });
  assert.equal(over.defaultPrevented, true, "the queue accepts the drop");
  assert.equal(third.classList.contains("is-drop-before"), true, "the insertion line shows below the second card");

  const drop = dispatch(second, "drop", { clientY: 80 });
  assert.equal(drop.defaultPrevented, true);
  assert.equal(first.classList.contains("is-dragging"), false, "the drag ends");
  assert.equal(third.classList.contains("is-drop-before"), false, "the insertion line clears");

  const forms = reorderForms(env);
  assert.equal(forms.length, 1);
  const form = forms[0];
  assert.equal(form.submitted, true, "the native form posts and redirects");
  assert.equal(form.getAttribute("method"), "post");
  assert.equal(form.getAttribute("action"), "https://eve.test/industry/pipelines/?job=1&view=plan");
  assert.equal(inputValue(form, "revision"), "5");
  assert.equal(inputValue(form, "job_id"), "1");
  assert.equal(inputValue(form, "action"), "reorder");
  assert.equal(inputValue(form, "position"), "2");
  assert.equal(inputValue(form, "view"), "plan");
  assert.equal(inputValue(form, "group_mode"), "merged");
  assert.equal(inputValue(form, "plan_sort"), "actionable");
  assert.equal(inputValue(form, "selected_id"), "1");
});

test("action buttons do not start a drag and dropping in place posts nothing", function () {
  const env = install();
  setQueueRects(env.list.children, [0, 50]);
  const [first, second] = env.list.children;
  const transfer = dragDataTransfer();
  const blocked = dispatch(first._moveButton, "dragstart", { dataTransfer: transfer });
  assert.equal(blocked.defaultPrevented, true, "the move button is not a drag handle");
  assert.equal(first.classList.contains("is-dragging"), false);

  dispatch(first._link, "dragstart", { dataTransfer: transfer });
  dispatch(second, "dragover", { clientY: 20, dataTransfer: transfer });
  assert.equal(second.classList.contains("is-drop-before"), false,
    "dropping back above the first card shows no insertion line");
  dispatch(second, "drop", { clientY: 20 });
  assert.equal(reorderForms(env).length, 0, "a no-op drop does not post");
  assert.equal(first.classList.contains("is-dragging"), false);
});

test("a jittery mouse click on a queued card link is not mistaken for a drag", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);

  dispatch(first._link, "pointerdown", { pointerType: "mouse", pointerId: 1, button: 0, clientX: 10, clientY: 10 });
  assert.equal(first.getAttribute("draggable"), "false", "native drag is disarmed during the press");
  const moved = dispatch(first._link, "pointermove", { pointerType: "mouse", pointerId: 1, clientX: 17, clientY: 14 });
  assert.equal(moved.defaultPrevented, false, "a click's jitter does not start a drag");
  assert.equal(first.classList.contains("is-dragging"), false);
  assert.equal(second.classList.contains("is-drop-after"), false);
  dispatch(first._link, "pointerup", { pointerType: "mouse", pointerId: 1, clientX: 11, clientY: 14 });
  assert.equal(first.getAttribute("draggable"), "true", "the card is draggable again after the press");

  const click = dispatch(first._link, "click", {});
  assert.equal(click.defaultPrevented, false, "the link click is left alone");
  assert.equal(reorderForms(env).length, 0, "a click posts no reorder");
});

test("a mouse drag past the threshold reorders from a card link and swallows its trailing click", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);

  dispatch(first._link, "pointerdown", { pointerType: "mouse", pointerId: 2, button: 0, clientX: 10, clientY: 10 });
  const started = dispatch(first._link, "pointermove", { pointerType: "mouse", pointerId: 2, clientX: 10, clientY: 20 });
  assert.equal(started.defaultPrevented, true, "a real drag takes over the pointer");
  assert.equal(first.classList.contains("is-dragging"), true);
  dispatch(first._link, "pointermove", { pointerType: "mouse", pointerId: 2, clientX: 10, clientY: 80 });
  assert.equal(second.classList.contains("is-drop-after"), true, "the drop target shows below the second card");
  dispatch(first._link, "pointerup", { pointerType: "mouse", pointerId: 2, clientX: 10, clientY: 80 });

  const forms = reorderForms(env);
  assert.equal(forms.length, 1);
  assert.equal(inputValue(forms[0], "job_id"), "1");
  assert.equal(inputValue(forms[0], "position"), "2");
  assert.equal(first.getAttribute("draggable"), "true");
  assert.equal(first.classList.contains("is-dragging"), false);

  const click = dispatch(first._link, "click", {});
  assert.equal(click.defaultPrevented, true, "releasing a drag over the link does not navigate");
});

test("a mouse drag released outside the queue does not reorder", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);
  dispatch(first._link, "pointerdown", { pointerType: "mouse", pointerId: 1, clientY: 10 });
  dispatch(second._link, "pointermove", { pointerType: "mouse", pointerId: 1, buttons: 1, clientY: 80 });
  assert.ok(second.classList.contains("is-drop-after"));
  dispatch(env.list.parentNode, "pointerup", { pointerType: "mouse", pointerId: 1, clientY: 80 });
  assert.equal(reorderForms(env).length, 0);
  assert.equal(first.classList.contains("is-dragging"), false);
});

test("queue action controls do not begin a pointer drag", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);

  dispatch(first._moveButton, "pointerdown", { pointerType: "mouse", pointerId: 3, button: 0, clientX: 10, clientY: 10 });
  dispatch(first._moveButton, "pointermove", { pointerType: "mouse", pointerId: 3, clientX: 10, clientY: 80 });
  assert.equal(first.classList.contains("is-dragging"), false);
  assert.equal(second.classList.contains("is-drop-after"), false);
  dispatch(first._moveButton, "pointerup", { pointerType: "mouse", pointerId: 3, clientX: 10, clientY: 80 });
  assert.equal(reorderForms(env).length, 0);
  assert.equal(first.getAttribute("draggable"), "true", "an action press restores the card afterwards");
});

test("Alt+arrows and Alt+Home/End move a focused queued card", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts", "Rifter line"] });
  const [first, second, third] = env.list.children;

  const down = dispatch(first._link, "keydown", { altKey: true, key: "ArrowDown" });
  assert.equal(down.defaultPrevented, true);
  let forms = reorderForms(env);
  assert.equal(forms.length, 1);
  assert.equal(inputValue(forms[0], "job_id"), "1");
  assert.equal(inputValue(forms[0], "position"), "2");
  assert.equal(inputValue(forms[0], "action"), "reorder");

  const home = dispatch(third._link, "keydown", { altKey: true, key: "Home" });
  assert.equal(home.defaultPrevented, true);
  forms = reorderForms(env);
  assert.equal(forms.length, 2);
  assert.equal(inputValue(forms[1], "job_id"), "3");
  assert.equal(inputValue(forms[1], "position"), "1");

  const end = dispatch(first._link, "keydown", { altKey: true, key: "End" });
  assert.equal(end.defaultPrevented, true);
  forms = reorderForms(env);
  assert.equal(forms.length, 3);
  assert.equal(inputValue(forms[2], "job_id"), "1");
  assert.equal(inputValue(forms[2], "position"), "3");

  // At the boundary the key is consumed but nothing is posted.
  const up = dispatch(first._grip, "keydown", { altKey: true, key: "ArrowUp" });
  assert.equal(up.defaultPrevented, true);
  assert.equal(reorderForms(env).length, 3, "moving the top card up is a no-op");

  // Keys inside the action row do not reorder.
  const actionKey = dispatch(first._deleteButton, "keydown", { altKey: true, key: "ArrowDown" });
  assert.equal(actionKey.defaultPrevented, false);
  assert.equal(reorderForms(env).length, 3);

  // Without Alt the arrows keep their normal meaning.
  const plain = dispatch(first._link, "keydown", { key: "ArrowDown" });
  assert.equal(plain.defaultPrevented, false);
  assert.equal(reorderForms(env).length, 3);
});

test("dragging in a filtered queue keeps hidden jobs in place and posts the full-queue position", function () {
  const env = install({ queue: ["Alpha fleet", "Beta parts", "Gamma fleet"] });
  const [first, hidden, third] = env.list.children;
  setQueueRects([first, hidden, third], [0, 50, 100]);
  env.queueFilter.value = "fleet";
  dispatch(env.queueFilter, "input");
  assert.deepEqual([first.hidden, hidden.hidden, third.hidden], [false, true, false]);

  const transfer = dragDataTransfer();
  dispatch(first._link, "dragstart", { dataTransfer: transfer });
  dispatch(third, "dragover", { clientY: 130, dataTransfer: transfer });
  assert.equal(third.classList.contains("is-drop-after"), true);
  dispatch(third, "drop", { clientY: 130 });

  const forms = reorderForms(env);
  assert.equal(forms.length, 1);
  assert.equal(inputValue(forms[0], "job_id"), "1");
  assert.equal(inputValue(forms[0], "position"), "3", "A moves after forced-hidden B and visible C");
  assert.equal(hidden.hidden, true, "the filter still hides the untouched card");
});

test("touch drag from the grip shows insertion feedback and posts the drop", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);
  const grip = first._grip;

  dispatch(grip, "pointerdown", { pointerType: "touch", pointerId: 9, clientY: 20 });
  assert.equal(first.classList.contains("is-dragging"), false, "a tap alone does not drag");
  dispatch(grip, "pointermove", { pointerType: "touch", pointerId: 9, clientY: 80 });
  assert.equal(first.classList.contains("is-dragging"), true);
  assert.equal(second.classList.contains("is-drop-after"), true);
  dispatch(grip, "pointerup", { pointerType: "touch", pointerId: 9, clientY: 80 });

  const forms = reorderForms(env);
  assert.equal(forms.length, 1);
  assert.equal(inputValue(forms[0], "job_id"), "1");
  assert.equal(inputValue(forms[0], "position"), "2");
  assert.equal(first.classList.contains("is-dragging"), false);
  assert.equal(second.classList.contains("is-drop-after"), false);

  // Cancelling a touch drag leaves the queue untouched.
  const cancelEnv = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [cFirst, cSecond] = cancelEnv.list.children;
  setQueueRects([cFirst, cSecond], [0, 50]);
  dispatch(cFirst._grip, "pointerdown", { pointerType: "touch", pointerId: 3, clientY: 20 });
  dispatch(cFirst._grip, "pointermove", { pointerType: "touch", pointerId: 3, clientY: 80 });
  assert.equal(cSecond.classList.contains("is-drop-after"), true);
  dispatch(cFirst._grip, "pointercancel", { pointerType: "touch", pointerId: 3, clientY: 80 });
  assert.equal(reorderForms(cancelEnv).length, 0);
  assert.equal(cFirst.classList.contains("is-dragging"), false);
  assert.equal(cSecond.classList.contains("is-drop-after"), false);
});

test("dragging near the viewport edge autoscrolls and stops when the drag ends", function () {
  const env = install({ queue: ["Fleet hulls", "Capital parts"] });
  const [first, second] = env.list.children;
  setQueueRects([first, second], [0, 50]);
  env.window.innerHeight = 600;
  const scrolls = [];
  env.window.scrollBy = function (x, y) { scrolls.push([x, y]); };

  const transfer = dragDataTransfer();
  dispatch(first._link, "dragstart", { dataTransfer: transfer });
  dispatch(second, "dragover", { clientY: 10, dataTransfer: transfer });
  assert.deepEqual(scrolls[0], [0, -24], "dragging near the top scrolls up");
  dispatch(second, "dragover", { clientY: 590, dataTransfer: transfer });
  dispatch(second, "dragend", {});
  assert.equal(first.classList.contains("is-dragging"), false);
  assert.equal(second.classList.contains("is-drop-before"), false);
});

test("queue moves, deletes and reorders ask before discarding staged make/buy choices", function () {
  const env = install({ view: "breakdown" });
  env.make.checked = true;
  dispatch(env.make, "change");
  const form = env.list.children[0]._moveForm;

  env.net.confirmAnswer = false;
  const declined = dispatch(form, "submit", { submitter: env.list.children[0]._moveButton });
  assert.equal(declined.defaultPrevented, true, "declining keeps the reader on the page");
  assert.equal(env.net.confirmCalls.length, 1);

  env.net.confirmAnswer = true;
  const accepted = dispatch(env.list.children[0]._deleteForm, "submit", { submitter: env.list.children[0]._deleteButton });
  assert.equal(accepted.defaultPrevented, false, "confirming lets the native delete proceed");
  assert.equal(env.net.confirmCalls.length, 2);

  const orderEnv = install({ view: "breakdown" });
  orderEnv.make.checked = true;
  dispatch(orderEnv.make, "change");
  orderEnv.net.confirmAnswer = false;
  dispatch(orderEnv.list.children[0]._link, "keydown", { altKey: true, key: "ArrowDown" });
  assert.equal(orderEnv.net.confirmCalls.length, 1);
  assert.equal(reorderForms(orderEnv).length, 0, "a cancelled reorder posts nothing");

  orderEnv.net.confirmAnswer = true;
  dispatch(orderEnv.list.children[0]._link, "keydown", { altKey: true, key: "ArrowDown" });
  assert.equal(orderEnv.net.confirmCalls.length, 2);
  assert.equal(reorderForms(orderEnv).length, 1, "a confirmed reorder posts");
});

test("an AJAX queue swap keeps grips, drag attributes and keyboard reorder working", async function () {
  const next = new Doc();
  const fresh = buildPage(next, { revision: "6" });
  const env = install({ next: next });
  assert.equal(env.list.children[0]._grip.hidden, false);
  env.list.children[0]._grip.setAttribute("hidden", "");

  dispatch(env.first.form, "submit", { submitter: env.first.start });
  env.net.requests[0].resolve(okResponse("<html></html>"));
  await flush();

  assert.equal(document.querySelector("[data-pipeline-jobs]"), fresh.list);
  const card = fresh.list.children[0];
  assert.equal(card._grip.hidden, false, "the swapped queue reveals its grip");
  assert.equal(card.getAttribute("draggable"), "true");
  assert.equal(card._link.getAttribute("draggable"), "false");

  dispatch(card._link, "keydown", { altKey: true, key: "ArrowDown" });
  const forms = reorderForms(env);
  assert.equal(forms.length, 1);
  assert.equal(inputValue(forms[0], "revision"), "6");
  assert.equal(inputValue(forms[0], "position"), "2");
});
