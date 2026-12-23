// pipeline_blueprints.js — the Blueprints defaults editor.
//
// The page is one table of saved exact-recipe and group defaults. Each
// saved row is edited in place; search stages new recipe rows and the
// group buttons stage new scope rows; the compact × control stages a
// deletion (and becomes Undo). Nothing is posted until the single Save button in the
// left-edge warning stripe is used, which sends the whole change set
// as action=batch. The stripe and navigation guard match the Pipelines
// Make/Buy staging.
//
// Keys and field values are opaque strings: an EVE type ID is 64 bits
// and must never go near a number. All markup is built with
// createElement/textContent, never innerHTML.
(function () {
  "use strict";

  if (typeof window !== "undefined" && window.EveSynapseBlueprintsDefaults) return;
  if (typeof window !== "undefined") window.EveSynapseBlueprintsDefaults = true;

  var UNSAVED_TEXT = "Warning: Unsaved changes";
  var UNSAVED_PROMPT = "You have unsaved changes. Leave without saving?";
  var ROOT_SEL = "[data-bp-root]";
  var ROW_SEL = "[data-bp-row]";
  var BOUND = "data-bp-bound";
  var FIELDS = ["make", "me", "te", "max_runs", "facility", "origin", "decryptor"];
  var SEARCH_ERROR = "Could not search blueprints.";
  var SAVE_ERROR = "Could not save these settings. Check the values, site eligibility and try again.";

  var activeState = null;
  var leaveApproved = false;
  var pageHref = "";
  var stripe = null;

  function each(list, fn) {
    Array.prototype.forEach.call(list || [], fn);
  }

  function currentHref() {
    try { return location.href; } catch (error) { return ""; }
  }

  function sameDocument(a, b) {
    try {
      var ua = new URL(a, currentHref());
      var ub = new URL(b, currentHref());
      return ua.origin === ub.origin && ua.pathname === ub.pathname && ua.search === ub.search;
    } catch (error) {
      return false;
    }
  }

  function confirmLeave(message) {
    if (typeof window === "undefined" || typeof window.confirm !== "function") return false;
    return !!window.confirm(message || UNSAVED_PROMPT);
  }

  function scrollPosition() {
    try { return typeof window !== "undefined" ? (window.scrollY || 0) : 0; } catch (error) { return 0; }
  }

  function attr(el, name, fallback) {
    if (!el || !el.getAttribute) return fallback || "";
    var value = el.getAttribute(name);
    return value === null || value === undefined ? (fallback || "") : String(value);
  }

  function make(tag, attrs, text) {
    var el = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (key) {
        var value = attrs[key];
        if (key === "className") el.className = String(value);
        else if (key === "value") { el.setAttribute("value", String(value)); el.value = String(value); }
        else if (key === "disabled") { if (value) el.disabled = true; }
        else el.setAttribute(key, String(value));
      });
    }
    if (text !== undefined && text !== null) el.textContent = String(text);
    return el;
  }

  function showNode(el) {
    if (!el) return;
    el.hidden = false;
    if (el.removeAttribute) el.removeAttribute("hidden");
  }

  // --- warning stripe and navigation guard ----------------------

  function buildUnsavedStripe() {
    var el = make("div", {
      "data-pipeline-unsaved": "",
      class: "pipeline-unsaved",
      role: "region",
      "aria-label": "Unsaved changes",
      hidden: "",
    });
    el.hidden = true;
    var text = make("span", { class: "pipeline-unsaved-text" }, UNSAVED_TEXT);
    var button = make("button", {
      type: "button",
      class: "btn btn-quiet",
      "data-pipeline-unsaved-save": "",
    }, "Save");
    button.addEventListener("click", function (event) {
      if (event && event.preventDefault) event.preventDefault();
      if (activeState && typeof activeState.save === "function") activeState.save();
    });
    el.appendChild(text);
    el.appendChild(button);
    var host = document.body || document.documentElement || document;
    if (host && host.appendChild) host.appendChild(el);
    return el;
  }

  function showUnsaved(show) {
    if (!stripe && !show) return;
    if (!stripe) stripe = buildUnsavedStripe();
    if (show) {
      var wasHidden = !!stripe.hidden;
      stripe.hidden = false;
      stripe.removeAttribute("aria-hidden");
      if (wasHidden && stripe.offsetWidth !== undefined) { void stripe.offsetWidth; }
      if (stripe.classList) stripe.classList.add("is-visible");
    } else {
      stripe.hidden = true;
      stripe.setAttribute("aria-hidden", "true");
      if (stripe.classList) stripe.classList.remove("is-visible");
    }
  }

  function activeDirty() {
    return !!(activeState && stateHasUnsaved(activeState));
  }

  function syncUnsaved() {
    var dirty = activeDirty();
    showUnsaved(dirty);
    var button = stripe && stripe.querySelector ? stripe.querySelector("[data-pipeline-unsaved-save]") : null;
    if (button) button.disabled = !!(activeState && activeState.saving);
    return dirty;
  }

  // --- row state ------------------------------------------------

  function fieldControl(row, field) {
    return row.querySelector('[data-bp-field="' + field + '"]');
  }

  function fieldValue(row, field) {
    var control = fieldControl(row, field);
    if (!control) return "";
    return control.value === undefined || control.value === null ? "" : String(control.value);
  }

  function readRowValues(row) {
    var out = {};
    each(FIELDS, function (field) { out[field] = fieldValue(row, field); });
    return out;
  }

  function captureBaseline(row) {
    row._bpBaseline = readRowValues(row);
  }

  function rowDirty(row) {
    if (!row) return false;
    if (attr(row, "data-bp-removed") === "1") return true;
    if (attr(row, "data-bp-saved") === "0") return true;
    if (!row._bpBaseline) return true;
    var now = readRowValues(row);
    for (var i = 0; i < FIELDS.length; i++) {
      if (now[FIELDS[i]] !== row._bpBaseline[FIELDS[i]]) return true;
    }
    return false;
  }

  function stateRows(state) {
    return state && state.tbody ? state.tbody.querySelectorAll(ROW_SEL) : [];
  }

  function stateHasUnsaved(state) {
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      if (rowDirty(rows[i])) return true;
    }
    return false;
  }

  function exactExists(state, kind, recipeId) {
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      var row = rows[i];
      if (attr(row, "data-bp-scope", "") !== "") continue;
      if (attr(row, "data-bp-kind", "") !== String(kind)) continue;
      if (attr(row, "data-bp-recipe-id", "") === String(recipeId)) return true;
    }
    return false;
  }

  function scopeExists(state, key) {
    if (!key) return false;
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      if (attr(rows[i], "data-bp-scope", "") === String(key)) return true;
    }
    return false;
  }

  function announce(state, message) {
    if (state && state.live) state.live.textContent = message;
  }

  // --- building controls ---------------------------------------

  function hiddenField(prefix, field, value) {
    return make("input", {
      type: "hidden",
      name: prefix + field,
      "data-bp-field": field,
      value: value === undefined || value === null ? "" : String(value),
    });
  }

  function buildSelect(name, field, label, options, value, extraClass) {
    var select = make("select", {
      class: "bp-select" + (extraClass ? " " + extraClass : ""),
      name: name,
      "data-bp-field": field,
      "aria-label": label,
    });
    var wanted = value === undefined || value === null ? "" : String(value);
    each(options || [], function (entry) {
      var option = make("option", { value: entry.value }, entry.label);
      if (entry.title) option.setAttribute("title", entry.title);
      if (String(entry.value) === wanted) option.selected = true;
      select.appendChild(option);
    });
    select.value = wanted;
    return select;
  }

  function buildNumber(name, field, label, value, min, max) {
    var attrs = {
      type: "number",
      class: "bp-num",
      name: name,
      "data-bp-field": field,
      "aria-label": label,
      min: String(min),
      step: "1",
      inputmode: "numeric",
      value: String(value),
      required: "required",
    };
    if (max !== undefined && max !== null) attrs.max = String(max);
    return make("input", attrs);
  }

  function buildFixedEfficiency() {
    var fixed = make("span", { class: "bp-fixed", title: "Fixed at 0 for reaction formulas" }, "0 / 0");
    var wrap = make("span", { class: "bp-pair" });
    wrap.appendChild(fixed);
    return wrap;
  }

  function facilityOptions(state, kind) {
    if (kind === "reaction") {
      return (state.facilities.reaction || []).slice();
    }
    if (kind === "blueprint") {
      return (state.facilities.manufacturing || []).slice();
    }
    var out = [];
    each(state.facilities.manufacturing || [], function (entry) {
      out.push({ value: entry.value, label: entry.label + " · Manufacturing" });
    });
    each(state.facilities.reaction || [], function (entry) {
      out.push({ value: entry.value, label: entry.label + " · Reactions" });
    });
    return out;
  }

  function decryptorOptions(state) {
    var out = [{ value: "", label: "No decryptor" }];
    each(state.decryptors || [], function (entry) {
      if (entry.value !== "") out.push(entry);
    });
    return out;
  }

  function buildInventionCell(row, spec, state, kind, scoped, label, namePrefix) {
    var cell = make("td", { class: "bp-inv-cell" });
    var originValue = spec.defaults.origin === undefined || spec.defaults.origin === null ? "" : String(spec.defaults.origin);
    var decryptorValue = spec.defaults.decryptor === undefined || spec.defaults.decryptor === null ? "" : String(spec.defaults.decryptor);
    if (!scoped && kind === "blueprint" && spec.inventable) {
      var wrap = make("span", { class: "bp-inv" });
      var origins = [{ value: "", label: "No origin" }];
      each(spec.origins || [], function (origin) {
        origins.push({ value: String(origin.id), label: origin.name || "Origin" });
      });
      wrap.appendChild(buildSelect(namePrefix + "origin", "origin", "Invention origin for " + label, origins, originValue));
      wrap.appendChild(buildSelect(namePrefix + "decryptor", "decryptor", "Decryptor for " + label, decryptorOptions(state), decryptorValue));
      cell.appendChild(wrap);
    } else if (scoped && kind !== "reaction") {
      var scopedWrap = make("span", { class: "bp-inv" });
      scopedWrap.appendChild(make("span", { class: "muted bp-any-origin" }, "Any origin"));
      scopedWrap.appendChild(hiddenField(namePrefix, "origin", originValue));
      scopedWrap.appendChild(buildSelect(namePrefix + "decryptor", "decryptor", "Decryptor for " + label, decryptorOptions(state), decryptorValue));
      cell.appendChild(scopedWrap);
    } else {
      var text = "—";
      if (!scoped && kind === "blueprint") text = "Not invented";
      cell.appendChild(make("span", { class: "muted" }, text));
      cell.appendChild(hiddenField(namePrefix, "origin", originValue));
      cell.appendChild(hiddenField(namePrefix, "decryptor", decryptorValue));
    }
    return cell;
  }

  function setRemoveButton(button, undo, label) {
    if (!button) return;
    button.textContent = undo ? "Undo" : "×";
    var text = undo ? "Undo removal of " + label : "Remove " + label + " default";
    button.setAttribute("title", text);
    button.setAttribute("aria-label", text);
  }

  function positiveTypeId(value) {
    var text = value === undefined || value === null ? "" : String(value);
    return /^[1-9][0-9]*$/.test(text) ? text : "";
  }

  function blueprintPic(typeId, extraClass) {
    var id = positiveTypeId(typeId);
    if (!id) return null;
    var pic = make("span", { class: "itm-pic" + (extraClass ? " " + extraClass : "") });
    pic.appendChild(make("img", {
      class: "itm-icon",
      src: "https://images.evetech.net/types/" + id + "/bp?size=64",
      alt: "",
      width: "24",
      height: "24",
      loading: "lazy",
      "data-fallback-src": "/static/img/item.svg",
    }));
    return pic;
  }

  function buildNameCell(spec) {
    var cell = make("td", { class: "bp-name-cell" });
    if (spec.scope) {
      cell.appendChild(make("span", { class: "bp-scope-name" }, spec.scopeName || "Group default"));
      var subText = "Group default";
      if (spec.kind === "") subText += " · all recipes";
      else if (spec.kind === "blueprint") subText += " · blueprints";
      else subText += " · reactions";
      cell.appendChild(make("small", { class: "bp-row-sub" }, subText));
      cell.appendChild(make("span", { class: "bp-badge" }, "New"));
      return cell;
    }
    var item = make("span", { class: "itm itm--sm" });
    var pic = blueprintPic(spec.recipeId);
    if (pic) item.appendChild(pic);
    var body = make("span", { class: "itm-body" });
    var line = make("span", { class: "itm-line" });
    line.appendChild(make("a", { class: "itm-name", href: "/items/type/" + spec.recipeId + "/" }, spec.recipeName || "Blueprint"));
    body.appendChild(line);
    var kindWord = spec.kind === "reaction" ? "Reaction formula" : "Blueprint";
    body.appendChild(make("span", { class: "itm-sub" }, kindWord + " · #" + spec.recipeId));
    item.appendChild(body);
    cell.appendChild(item);
    cell.appendChild(make("span", { class: "bp-badge" }, "New"));
    return cell;
  }

  function buildRow(spec, state) {
    var index = spec.index;
    var prefix = "row." + index + ".";
    var scope = spec.scope || "";
    var scoped = scope !== "";
    var kind = spec.kind || "";
    var label = scoped ? (spec.scopeName || "Group default") : (spec.recipeName || "default");
    var recipeId = spec.recipeId === undefined || spec.recipeId === null ? "0" : String(spec.recipeId);
    var row = make("tr", {
      class: "bp-row",
      "data-bp-row": "",
      "data-bp-index": String(index),
      "data-bp-saved": "0",
      "data-bp-scope": scope,
      "data-bp-kind": kind,
      "data-bp-recipe-id": scoped ? "0" : recipeId,
      "data-bp-recipe-name": spec.recipeName || "",
      "data-bp-product-name": spec.productName || "",
      "data-bp-scope-name": spec.scopeName || "",
      "data-bp-inventable": spec.inventable ? "1" : "0",
      "data-bp-key": scoped ? "scope:" + scope : kind + ":" + recipeId,
      "data-bp-label": label,
    });
    row.appendChild(hiddenField(prefix, "scope", scope));
    row.appendChild(hiddenField(prefix, "kind", kind));
    row.appendChild(hiddenField(prefix, "recipe_id", scoped ? "0" : recipeId));
    row.appendChild(hiddenField(prefix, "settings_token", spec.token || ""));

    row.appendChild(buildNameCell(spec));

    var productCell = make("td", { class: "bp-product-cell" });
    if (scoped) productCell.appendChild(make("span", { class: "muted" }, "—"));
    else productCell.textContent = spec.productName || "";
    row.appendChild(productCell);

    var makeCell = make("td", { class: "bp-make-cell" });
    makeCell.appendChild(buildSelect(prefix + "make", "make", "Make or buy for " + label, [
      { value: "make", label: "Make" },
      { value: "buy", label: "Buy" },
    ], spec.defaults.make === undefined ? "make" : spec.defaults.make));
    row.appendChild(makeCell);

    var effCell = make("td", { class: "bp-eff-cell" });
    if (kind === "reaction") {
      effCell.appendChild(buildFixedEfficiency());
      effCell.appendChild(hiddenField(prefix, "me", "0"));
      effCell.appendChild(hiddenField(prefix, "te", "0"));
    } else {
      var pair = make("span", { class: "bp-pair" });
      pair.appendChild(buildNumber(prefix + "me", "me", "Material efficiency for " + label, spec.defaults.me, 0, 10));
      pair.appendChild(make("span", { class: "bp-sep", "aria-hidden": "true" }, "/"));
      pair.appendChild(buildNumber(prefix + "te", "te", "Time efficiency for " + label, spec.defaults.te, 0, 20));
      effCell.appendChild(pair);
    }
    row.appendChild(effCell);

    var runsCell = make("td", { class: "bp-runs-cell" });
    runsCell.appendChild(buildNumber(prefix + "max_runs", "max_runs", "Maximum runs per line for " + label, spec.defaults.max_runs, 1, null));
    row.appendChild(runsCell);

    var siteCell = make("td", { class: "bp-site-cell" });
    var sites = [{ value: "", label: "Automatic" }].concat(facilityOptions(state, kind));
    siteCell.appendChild(buildSelect(prefix + "facility", "facility", "Site for " + label, sites, spec.defaults.facility, "bp-select-wide"));
    row.appendChild(siteCell);

    row.appendChild(buildInventionCell(row, spec, state, kind, scoped, label, prefix));

    var actions = make("td", { class: "bp-actions-cell" });
    var remove = make("button", {
      type: "button",
      class: "bp-remove",
      "data-bp-remove": "",
      name: prefix + "remove",
      value: "1",
    });
    setRemoveButton(remove, false, label);
    actions.appendChild(remove);
    row.appendChild(actions);
    return row;
  }

  // --- staged mutations ----------------------------------------

  function ensureEmptyRow(state) {
    var rows = stateRows(state);
    var empty = state.tbody.querySelector("[data-bp-empty]");
    if (rows.length === 0) {
      if (!empty) {
        var tr = make("tr", { class: "bp-empty-row", "data-bp-empty": "" });
        var td = make("td", { colspan: "8", class: "muted" }, "No defaults yet. Search for a blueprint or formula, or add a group default.");
        tr.appendChild(td);
        state.tbody.appendChild(tr);
      }
    } else if (empty && empty.parentNode) {
      empty.parentNode.removeChild(empty);
    }
  }

  function insertRow(state, row) {
    var empty = state.tbody.querySelector("[data-bp-empty]");
    if (empty && empty.parentNode) empty.parentNode.removeChild(empty);
    state.tbody.appendChild(row);
  }

  function focusControl(row) {
    if (!row) return;
    var control = fieldControl(row, "make");
    if (control && control.focus) {
      try { control.focus(); } catch (error) { /* focus is optional */ }
    }
  }

  function addMatchRow(state, match) {
    if (!match || match.saved) return;
    if (exactExists(state, match.kind, match.recipe_id)) return;
    var spec = {
      index: state.nextIndex++,
      scope: "",
      kind: match.kind,
      recipeId: String(match.recipe_id),
      recipeName: match.recipe_name || "",
      productName: match.product_name || "",
      inventable: !!match.inventable,
      origins: match.origins || [],
      token: match.token || state.newToken || "",
      defaults: { make: "make", me: 0, te: 0, max_runs: 1, facility: "", origin: "", decryptor: "" },
    };
    var row = buildRow(spec, state);
    insertRow(state, row);
    syncState(state);
    announce(state, "Added " + (match.product_name || match.recipe_name || "default") + ".");
    focusControl(row);
  }

  function addScopeRow(state, meta) {
    if (!meta || scopeExists(state, meta.key)) return;
    var spec = {
      index: state.nextIndex++,
      scope: meta.key,
      scopeName: meta.name || "Group default",
      kind: meta.kind || "",
      recipeId: "0",
      recipeName: "",
      productName: "",
      inventable: false,
      origins: [],
      token: state.newToken || "",
      defaults: { make: "make", me: 0, te: 0, max_runs: 1, facility: "", origin: "", decryptor: "" },
    };
    var row = buildRow(spec, state);
    insertRow(state, row);
    syncState(state);
    announce(state, "Added " + spec.scopeName + " group default.");
    focusControl(row);
  }

  function disableEditable(row) {
    each(row.querySelectorAll("[data-bp-field]"), function (control) {
      if (String(control.type || "").toLowerCase() === "hidden") return;
      control.disabled = true;
    });
  }

  function enableEditable(row) {
    each(row.querySelectorAll("[data-bp-field]"), function (control) {
      if (String(control.type || "").toLowerCase() === "hidden") return;
      control.disabled = false;
    });
  }

  function handleRemove(state, button) {
    if (!button) return;
    var row = button.closest ? button.closest(ROW_SEL) : null;
    if (!row) return;
    var label = attr(row, "data-bp-label", "") || "default";
    if (attr(row, "data-bp-saved", "0") === "0") {
      if (row.parentNode) row.parentNode.removeChild(row);
      ensureEmptyRow(state);
      syncState(state);
      announce(state, "Removed " + label + ".");
      if (state.searchInput && state.searchInput.focus) {
        try { state.searchInput.focus(); } catch (error) { /* optional */ }
      }
      return;
    }
    var removed = attr(row, "data-bp-removed", "0") === "1";
    if (removed) {
      var field = row.querySelector("[data-bp-remove-field]");
      if (field && field.parentNode) field.parentNode.removeChild(field);
      if (row.removeAttribute) row.removeAttribute("data-bp-removed");
      enableEditable(row);
      setRemoveButton(button, false, label);
      syncState(state);
      announce(state, "Restored " + label + ".");
      return;
    }
    var index = attr(row, "data-bp-index", "0");
    var hidden = make("input", {
      type: "hidden",
      name: "row." + index + ".remove",
      "data-bp-remove-field": "",
      value: "1",
    });
    row.appendChild(hidden);
    row.setAttribute("data-bp-removed", "1");
    disableEditable(row);
    setRemoveButton(button, true, label);
    syncState(state);
    announce(state, label + " will be removed on Save.");
  }

  // --- search --------------------------------------------------

  function readOptions(select) {
    var out = [];
    if (!select) return out;
    each(select.querySelectorAll("option"), function (option) {
      var raw = attr(option, "value", "");
      if (raw === "" && option.value !== undefined && option.value !== null) raw = String(option.value);
      out.push({ value: raw, label: String(option.textContent || raw) });
    });
    return out;
  }

  function searchURL(form, query) {
    var action = form && form.getAttribute ? (form.getAttribute("action") || "") : "";
    if (!action) action = (typeof location !== "undefined" && location.pathname) ? location.pathname : "/industry/blueprints/";
    var sep = action.indexOf("?") >= 0 ? "&" : "?";
    return action + sep + "find=" + encodeURIComponent(query) + "&format=json";
  }

  function showResultsError(state, message) {
    if (!state.results) return;
    state.results.textContent = "";
    state.results.hidden = false;
    if (state.results.removeAttribute) state.results.removeAttribute("hidden");
    if (state.results.removeAttribute) state.results.removeAttribute("aria-busy");
    state.results.appendChild(make("p", { role: "alert", class: "err" }, message));
  }

  function refreshMatchButtons(state) {
    each(state.root.querySelectorAll("[data-bp-add-match]"), function (button) {
      var match = button._bpMatch;
      if (!match) return;
      var present = !!match.saved || exactExists(state, match.kind, match.recipe_id);
      button.disabled = present;
      button.textContent = present ? "Added" : "Add";
      button.setAttribute("aria-label", (present ? "Added default for " : "Add default for ") +
        (match.product_name || match.recipe_name || "recipe"));
    });
  }

  function refreshAddButtons(state) {
    each(state.scopeButtons, function (button) {
      var key = attr(button, "data-scope-key", "");
      var name = attr(button, "data-scope-name", "") || String(button.textContent || "").trim();
      var present = scopeExists(state, key);
      button.disabled = present;
      button.setAttribute("aria-label", (present ? "Added " : "Add ") + (name || "group") + " group default");
      if (present) button.setAttribute("title", "Already added");
      else if (button.removeAttribute) button.removeAttribute("title");
    });
  }

  function renderResults(state) {
    var results = state.results;
    if (!results) return;
    results.textContent = "";
    results.hidden = false;
    if (results.removeAttribute) {
      results.removeAttribute("hidden");
      results.removeAttribute("aria-busy");
    }
    var matches = state.matches || [];
    if (!matches.length) {
      results.appendChild(make("p", { class: "muted bp-no-matches" }, "No published blueprint or formula matches that search."));
      return;
    }
    var groups = [
      { kind: "blueprint", label: "Blueprints" },
      { kind: "reaction", label: "Reaction formulas" },
      { kind: "", label: "Other" },
    ];
    var placed = {};
    each(groups, function (group) {
      var items = [];
      each(matches, function (match, index) {
        if (placed[index]) return;
        var kind = match.kind === "reaction" ? "reaction" : (match.kind === "blueprint" ? "blueprint" : "");
        if (kind !== group.kind) return;
        placed[index] = true;
        items.push(match);
      });
      if (!items.length) return;
      var wrap = make("div", { class: "bp-match-group" });
      wrap.appendChild(make("h3", { class: "bp-match-head" }, group.label));
      var list = make("ul", { class: "bp-matches" });
      each(items, function (match) {
        var li = make("li", { class: "bp-match" });
        var main = make("span", { class: "bp-match-main" });
        var pic = blueprintPic(match.recipe_id, "bp-match-pic");
        if (pic) main.appendChild(pic);
        var text = make("span", { class: "bp-match-text" });
        text.appendChild(make("span", { class: "bp-match-product" }, match.product_name || "Unknown product"));
        var kindWord = match.kind === "reaction" ? "Reaction formula" : "Blueprint";
        text.appendChild(make("span", { class: "bp-match-recipe" }, (match.recipe_name || kindWord) + " · " + kindWord + " #" + match.recipe_id));
        if (match.inventable) text.appendChild(make("span", { class: "bp-badge" }, "Inventable"));
        main.appendChild(text);
        li.appendChild(main);
        var button = make("button", {
          type: "button",
          class: "btn btn-quiet bp-add-match",
          "data-bp-add-match": "",
        }, "Add");
        button._bpMatch = match;
        li.appendChild(button);
        list.appendChild(li);
      });
      wrap.appendChild(list);
      results.appendChild(wrap);
    });
    refreshMatchButtons(state);
  }

  function runSearch(state) {
    var input = state.searchInput;
    if (!input) return;
    var query = String(input.value || "").trim();
    if (query.length < 2 || query.length > 120) {
      state.matches = [];
      showResultsError(state, "Enter 2–120 characters.");
      announce(state, "Enter 2 to 120 characters to search.");
      if (input.focus) {
        try { input.focus(); } catch (error) { /* optional */ }
      }
      return;
    }
    var seq = ++state.searchSeq;
    if (state.results) {
      state.results.hidden = false;
      if (state.results.removeAttribute) state.results.removeAttribute("hidden");
      state.results.setAttribute("aria-busy", "true");
      state.results.textContent = "";
      state.results.appendChild(make("p", { class: "muted bp-no-matches" }, "Searching…"));
    }
    announce(state, "Searching.");
    Promise.resolve()
      .then(function () {
        return fetch(searchURL(state.searchForm, query), {
          credentials: "same-origin",
          cache: "no-store",
          headers: { "Accept": "application/json" },
        });
      })
      .then(function (response) {
        return response.json().then(function (payload) {
          if (!response.ok) throw new Error((payload && payload.error) || SEARCH_ERROR);
          return payload;
        }, function () {
          throw new Error(SEARCH_ERROR);
        });
      })
      .then(function (payload) {
        if (seq !== state.searchSeq) return;
        state.matches = (payload && payload.matches) || [];
        if (payload && payload.new_token) state.newToken = payload.new_token;
        renderResults(state);
        announce(state, state.matches.length ? state.matches.length + (state.matches.length === 1 ? " result." : " results.") : "No matches.");
      })
      .catch(function (error) {
        if (seq !== state.searchSeq) return;
        state.matches = [];
        var message = (error && error.message) || SEARCH_ERROR;
        showResultsError(state, message);
        announce(state, message);
      });
  }

  // --- saving --------------------------------------------------

  function serializeForm(form) {
    var params = new URLSearchParams();
    each(form.querySelectorAll("input, select, textarea"), function (control) {
      if (!control.name || control.disabled) return;
      var tag = String(control.tagName || "").toUpperCase();
      if (tag === "BUTTON") return;
      var type = String(control.type || "").toLowerCase();
      if (type === "checkbox" || type === "radio") {
        if (!control.checked) return;
      }
      if (type === "button" || type === "submit" || type === "reset" || type === "file") return;
      var value = control.value === undefined || control.value === null ? "" : String(control.value);
      params.append(control.name, value);
    });
    return params;
  }

  function mutate() {
    try {
      if (typeof CustomEvent === "function" && document.dispatchEvent) {
        document.dispatchEvent(new CustomEvent("evesynapse:content-mutated"));
      }
    } catch (error) { /* optional */ }
  }

  function parseDocument(html) {
    if (typeof DOMParser !== "function") return null;
    try { return new DOMParser().parseFromString(html, "text/html"); } catch (error) { return null; }
  }

  function extractNotice(html) {
    var doc = parseDocument(html);
    if (!doc) return "";
    var notice = doc.querySelector("[data-bp-notice], .err");
    return notice ? String(notice.textContent || "").trim() : "";
  }

  function clearSaveError(state) {
    var error = state.root.querySelector("[data-bp-error]");
    if (error && error.parentNode) error.parentNode.removeChild(error);
  }

  function showSaveError(state, message) {
    var notice = state.root.querySelector("[data-bp-error], [data-bp-notice]");
    if (!notice) {
      notice = make("p", { role: "alert", class: "err", "data-bp-error": "" });
      var panel = state.root.querySelector(".bp-panel") || state.root;
      if (panel.insertBefore && panel.firstChild) panel.insertBefore(notice, panel.firstChild);
      else panel.appendChild(notice);
    }
    notice.textContent = message;
    if (notice.removeAttribute) notice.removeAttribute("hidden");
  }

  function saveState(state) {
    if (!state || state.saving) return false;
    if (!stateHasUnsaved(state)) {
      syncState(state);
      return false;
    }
    var form = state.form;
    if (form && typeof form.checkValidity === "function" && !form.checkValidity()) {
      if (typeof form.reportValidity === "function") form.reportValidity();
      return false;
    }
    clearSaveError(state);
    var body = serializeForm(form);
    var url = (form && form.getAttribute && form.getAttribute("action")) || "/industry/blueprints/";
    state.saving = true;
    if (state.root.setAttribute) state.root.setAttribute("aria-busy", "true");
    var saveButton = stripe && stripe.querySelector ? stripe.querySelector("[data-pipeline-unsaved-save]") : null;
    if (saveButton) saveButton.disabled = true;
    announce(state, "Saving…");
    var rootEl = state.root;
    var replaced = false;
    return Promise.resolve()
      .then(function () {
        return fetch(url, {
          method: "POST",
          body: body,
          credentials: "same-origin",
          cache: "no-store",
          headers: { "Accept": "text/html" },
        });
      })
      .then(function (response) {
        return response.text().then(function (html) {
          return { response: response, html: html };
        });
      })
      .then(function (result) {
        var response = result.response;
        var html = result.html;
        if (!response.ok) {
          var message = extractNotice(html) || SAVE_ERROR;
          throw new Error(message);
        }
        mutate();
        var doc = parseDocument(html);
        var fresh = doc ? doc.querySelector(ROOT_SEL) : null;
        if (!fresh) throw new Error("Saved, but the updated table could not be shown. Reload the page.");
        if (rootEl.parentNode && rootEl.parentNode.replaceChild) rootEl.parentNode.replaceChild(fresh, rootEl);
        else if (rootEl.replaceWith) rootEl.replaceWith(fresh);
        replaced = true;
        state.saving = false;
        var newState = init(fresh);
        if (newState) announce(newState, "Saved.");
        return true;
      })
      .catch(function (error) {
        state.saving = false;
        if (replaced) return false;
        var message = (error && error.message) || SAVE_ERROR;
        if (rootEl.removeAttribute) rootEl.removeAttribute("aria-busy");
        if (state === activeState) {
          if (saveButton) saveButton.disabled = false;
          syncState(state);
        }
        showSaveError(state, message);
        announce(state, message);
        return false;
      });
  }

  // --- wiring --------------------------------------------------

  function withinRoot(rootEl, el) {
    return !!(el && el.closest && el.closest(ROOT_SEL) === rootEl);
  }

  function withinForm(form, el) {
    return !!(el && el.closest && el.closest("[data-bp-form]") === form);
  }

  function syncState(state) {
    if (!state) return;
    ensureEmptyRow(state);
    each(stateRows(state), function (row) {
      row.setAttribute("data-bp-dirty", rowDirty(row) ? "1" : "0");
    });
    refreshAddButtons(state);
    refreshMatchButtons(state);
    if (state === activeState) syncUnsaved();
  }

  function initState(rootEl) {
    var form = rootEl.querySelector("[data-bp-form]");
    var tbody = rootEl.querySelector("[data-bp-rows]");
    if (!form || !tbody) return null;
    var state = {
      root: rootEl,
      form: form,
      tbody: tbody,
      searchForm: rootEl.querySelector("[data-bp-search-form]"),
      searchInput: rootEl.querySelector("[data-bp-search-input]"),
      results: rootEl.querySelector("[data-bp-results]"),
      addBox: rootEl.querySelector("[data-bp-add]"),
      scopeButtons: Array.prototype.slice.call(rootEl.querySelectorAll("[data-bp-add-scope]")),
      live: rootEl.querySelector("[data-bp-live]"),
      matches: [],
      newToken: attr(rootEl, "data-bp-new-token", ""),
      searchSeq: 0,
      nextIndex: 0,
      saving: false,
      save: function () { return saveState(state); },
    };
    var rows = stateRows(state);
    each(rows, function (row) {
      var index = parseInt(attr(row, "data-bp-index", "0"), 10);
      if (!isNaN(index) && index >= state.nextIndex) state.nextIndex = index + 1;
      if (attr(row, "data-bp-saved", "0") === "1") captureBaseline(row);
    });
    state.facilities = {
      manufacturing: readOptions(rootEl.querySelector('[data-bp-fac-source="manufacturing"]')),
      reaction: readOptions(rootEl.querySelector('[data-bp-fac-source="reaction"]')),
    };
    state.decryptors = readOptions(rootEl.querySelector("[data-bp-decryptor-source]"));
    if (state.addBox) showNode(state.addBox);

    rootEl.addEventListener("input", function (event) {
      var target = event && event.target;
      if (!target || !target.closest) return;
      if (withinForm(form, target)) syncState(state);
    });
    rootEl.addEventListener("change", function (event) {
      var target = event && event.target;
      if (!target || !target.closest) return;
      if (withinForm(form, target)) syncState(state);
    });
    rootEl.addEventListener("submit", function (event) {
      var target = event && event.target;
      if (state.searchForm && target === state.searchForm) {
        if (event.preventDefault) event.preventDefault();
        runSearch(state);
        return;
      }
      if (target === form) {
        if (event.preventDefault) event.preventDefault();
        saveState(state);
      }
    });
    rootEl.addEventListener("click", function (event) {
      var target = event && event.target;
      if (!target || !target.closest) return;
      var removeBtn = target.closest("[data-bp-remove]");
      if (removeBtn && withinRoot(rootEl, removeBtn)) {
        if (event.preventDefault) event.preventDefault();
        handleRemove(state, removeBtn);
        return;
      }
      var scopeBtn = target.closest("[data-bp-add-scope]");
      if (scopeBtn && withinRoot(rootEl, scopeBtn)) {
        if (event.preventDefault) event.preventDefault();
        if (scopeBtn.disabled) return;
        addScopeRow(state, {
          key: attr(scopeBtn, "data-scope-key", ""),
          kind: attr(scopeBtn, "data-scope-kind", ""),
          name: attr(scopeBtn, "data-scope-name", ""),
        });
        return;
      }
      var matchBtn = target.closest("[data-bp-add-match]");
      if (matchBtn && withinRoot(rootEl, matchBtn)) {
        if (event.preventDefault) event.preventDefault();
        if (matchBtn.disabled) return;
        addMatchRow(state, matchBtn._bpMatch);
      }
    });
    rootEl.setAttribute(BOUND, "1");
    rootEl._bpState = state;
    return state;
  }

  function init(root) {
    if (!root || !root.querySelectorAll) return null;
    var roots = [];
    if (root.matches && root.matches(ROOT_SEL)) roots.push(root);
    each(root.querySelectorAll(ROOT_SEL), function (el) { roots.push(el); });
    if (!roots.length) {
      activeState = null;
      showUnsaved(false);
      leaveApproved = false;
      pageHref = currentHref();
      return null;
    }
    var rootEl = roots[0];
    var state = rootEl._bpState || null;
    if (!state) state = initState(rootEl);
    if (!state) return null;
    activeState = state;
    leaveApproved = false;
    pageHref = currentHref();
    syncState(state);
    return state;
  }

  // The persistent shell asks before leaving with staged edits. A
  // modified click, a download or a new tab does not leave this
  // document; a same-document hash jump keeps the page and its drafts.
  // Once confirmed the link is clicked again with leaveApproved set, so
  // neither the shell nor beforeunload asks a second time.
  document.addEventListener("click", function (event) {
    if (!event || !event.target || !event.target.closest) return;
    var link = event.target.closest("a[href]");
    if (!link) return;
    if (event.defaultPrevented) return;
    if (event.button !== undefined && event.button !== 0) return;
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    if (link.hasAttribute("download")) return;
    var target = link.getAttribute("target");
    if (target && target !== "_self") return;
    var href = link.getAttribute("href") || "";
    if (!href) return;
    var url;
    try { url = new URL(href, location.href); } catch (error) { return; }
    if (url.protocol !== "http:" && url.protocol !== "https:") return;
    if (sameDocument(url.href, location.href)) return;
    if (leaveApproved || !activeDirty()) return;
    event.preventDefault();
    if (!confirmLeave(UNSAVED_PROMPT)) return;
    leaveApproved = true;
    if (typeof link.click === "function") link.click();
    else if (window.location && typeof window.location.assign === "function") window.location.assign(url.href);
  }, true);

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("beforeunload", function (event) {
      if (leaveApproved || !activeDirty()) return;
      if (event) {
        event.preventDefault();
        event.returnValue = "";
      }
      return "";
    });
    window.addEventListener("popstate", function (event) {
      if (leaveApproved || !activeDirty()) return;
      if (sameDocument(location.href, pageHref)) return;
      if (!confirmLeave(UNSAVED_PROMPT)) {
        if (event && typeof event.stopImmediatePropagation === "function") event.stopImmediatePropagation();
        try {
          if (window.history && typeof window.history.replaceState === "function" && pageHref) {
            window.history.replaceState({ esSwap: 1, scroll: scrollPosition() }, "", pageHref);
          }
        } catch (error) { /* the page still shows */ }
        return;
      }
      leaveApproved = true;
    }, true);
  }

  // Run for the document as it stands (including a swap-adopted script
  // loaded after the first paint), then for every swap's content-ready.
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
  document.addEventListener("evesynapse:content-ready", function (event) {
    init((event && event.detail && event.detail.root) || document);
  });
}());
