// pipeline_materials.js — the Materials pricing editor.
//
// The page is one ledger of the Default rule and its per-material overrides.
// Edits, staged additions from the type search and staged removals stay in the
// table until the single Save all button in the left-edge warning stripe is
// used. The request carries only changed rows as one action=batch post; the
// server preserves drafts on validation errors and reloads the table after a
// successful save. Keys and type IDs are opaque strings: a 64-bit EVE type ID
// never goes near a number. All markup is built with createElement/textContent.
(function () {
  "use strict";

  if (typeof window !== "undefined" && window.EveSynapseMaterials) return;
  if (typeof window !== "undefined") window.EveSynapseMaterials = true;

  var UNSAVED_TEXT = "Warning: Unsaved changes";
  var UNSAVED_PROMPT = "You have unsaved changes. Leave without saving?";
  var ROOT_SEL = "[data-mat-root]";
  var ROW_SEL = "[data-mat-row]";
  var BOUND = "data-mat-bound";
  var FIELDS = ["source", "fixed", "percentage", "courier"];
  var SAVE_ERROR = "Could not save these changes. Check the material types, price sources, fixed prices and percentages.";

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
        else if (key === "checked") { if (value) { el.checked = true; el.setAttribute("checked", ""); } }
        else if (key === "disabled") { if (value) { el.disabled = true; el.setAttribute("disabled", ""); } }
        else el.setAttribute(key, String(value));
      });
    }
    if (text !== undefined && text !== null) el.textContent = String(text);
    return el;
  }

  function text(value) {
    return document.createTextNode ? document.createTextNode(String(value)) : value;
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
    var label = make("span", { class: "pipeline-unsaved-text" }, UNSAVED_TEXT);
    var button = make("button", {
      type: "button",
      class: "btn btn-quiet",
      "data-pipeline-unsaved-save": "",
    }, "Save all");
    button.addEventListener("click", function (event) {
      if (event && event.preventDefault) event.preventDefault();
      if (activeState && typeof activeState.save === "function") activeState.save();
    });
    el.appendChild(label);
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

  // --- rows and staged state -----------------------------------

  function fieldControl(row, field) {
    return row && row.querySelector ? row.querySelector('[data-mat-field="' + field + '"]') : null;
  }

  function fieldValue(row, field) {
    var control = fieldControl(row, field);
    if (!control) return "";
    return control.value === undefined || control.value === null ? "" : String(control.value);
  }

  function readRowValues(row) {
    var source = fieldValue(row, "source");
    var fixedControl = fieldControl(row, "fixed");
    var fixed = source === "fixed" ? (fixedControl && fixedControl.value !== undefined && fixedControl.value !== null ? String(fixedControl.value) : "") : "";
    var courierControl = fieldControl(row, "courier");
    return {
      source: source,
      fixed: fixed,
      percentage: fieldValue(row, "percentage"),
      courier: courierControl && courierControl.checked ? "1" : "0",
    };
  }

  function captureBaseline(row) {
    row._matBaseline = readRowValues(row);
  }

  function rowDirty(row) {
    if (!row) return false;
    if (attr(row, "data-mat-removed") === "1") return true;
    if (attr(row, "data-mat-saved") === "0") return true;
    if (!row._matBaseline) return true;
    var now = readRowValues(row);
    for (var i = 0; i < FIELDS.length; i++) {
      if (now[FIELDS[i]] !== row._matBaseline[FIELDS[i]]) return true;
    }
    return false;
  }

  function stateRows(state) {
    return state && state.tbody ? state.tbody.querySelectorAll(ROW_SEL) : [];
  }

  function compareTypeIds(left, right) {
    var a = String(left === undefined || left === null ? "" : left);
    var b = String(right === undefined || right === null ? "" : right);
    var aNumeric = /^[0-9]+$/.test(a);
    var bNumeric = /^[0-9]+$/.test(b);
    if (aNumeric && bNumeric) {
      a = a.replace(/^0+/, "") || "0";
      b = b.replace(/^0+/, "") || "0";
      if (a.length !== b.length) return a.length - b.length;
      if (a < b) return -1;
      if (a > b) return 1;
      return 0;
    }
    if (aNumeric !== bNumeric) return aNumeric ? -1 : 1;
    if (a < b) return -1;
    if (a > b) return 1;
    return 0;
  }

  function sortRows(state) {
    if (!state || !state.tbody) return;
    var list = Array.prototype.slice.call(stateRows(state));
    if (list.length < 2) return;
    list.sort(function (left, right) {
      var leftDefault = attr(left, "data-mat-default", "0") === "1";
      var rightDefault = attr(right, "data-mat-default", "0") === "1";
      if (leftDefault !== rightDefault) return leftDefault ? -1 : 1;
      return compareTypeIds(attr(left, "data-mat-type-id", ""), attr(right, "data-mat-type-id", ""));
    });
    var current = state.tbody.children;
    var changed = !current;
    if (!changed) {
      for (var i = 0; i < list.length; i++) {
        if (current[i] !== list[i]) { changed = true; break; }
      }
    }
    if (!changed) return;
    each(list, function (row) {
      if (state.tbody.appendChild) state.tbody.appendChild(row);
    });
  }

  function stateHasUnsaved(state) {
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      if (rowDirty(rows[i])) return true;
    }
    return false;
  }

  function findRowByTypeId(state, typeId) {
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      if (attr(rows[i], "data-mat-type-id", "") === String(typeId)) return rows[i];
    }
    return null;
  }

  function announce(state, message) {
    if (state && state.live) state.live.textContent = message;
  }

  function showSearchError(state, message) {
    if (!state || !state.searchError) return;
    state.searchError.textContent = message;
    state.searchError.hidden = false;
    if (state.searchError.removeAttribute) state.searchError.removeAttribute("hidden");
    if (state.searchInput) state.searchInput.setAttribute("aria-invalid", "true");
  }

  function clearSearchError(state) {
    if (!state || !state.searchError) return;
    state.searchError.textContent = "";
    state.searchError.hidden = true;
    state.searchError.setAttribute("hidden", "");
    if (state.searchInput) state.searchInput.removeAttribute("aria-invalid");
  }

  // --- building controls ---------------------------------------

  function hiddenField(prefix, field, value) {
    return make("input", {
      type: "hidden",
      name: prefix + field,
      "data-mat-field": field,
      value: value === undefined || value === null ? "" : String(value),
    });
  }

  function buildSelect(name, label, options, value) {
    var select = make("select", {
      name: name,
      "data-mat-field": "source",
      "aria-label": label,
      required: "required",
    });
    var wanted = value === undefined || value === null ? "" : String(value);
    each(options || [], function (entry) {
      var option = make("option", { value: entry.value }, entry.label);
      if (String(entry.value) === wanted) option.selected = true;
      select.appendChild(option);
    });
    select.value = wanted;
    return select;
  }

  function numberInput(name, field, label, value, required) {
    var input = make("input", {
      type: "number",
      name: name,
      "data-mat-field": field,
      "aria-label": label,
      min: "0",
      step: "any",
      inputmode: "decimal",
      value: value === undefined || value === null ? "" : String(value),
    });
    if (required) {
      input.required = true;
      input.setAttribute("required", "");
    }
    return input;
  }

  function setRemoveButton(button, undo, label) {
    if (!button) return;
    button.textContent = undo ? "Undo" : "×";
    var title = undo ? "Undo removal of " + label : "Remove " + label + " override";
    button.setAttribute("title", title);
    button.setAttribute("aria-label", title);
  }

  function buildNameCell(spec, prefix) {
    var cell = make("th", { scope: "row", class: "mat-name-cell" });
    cell.appendChild(hiddenField(prefix, "type_id", spec.typeId));
    if (spec.isDefault) {
      cell.appendChild(make("span", { class: "mat-name" }, "Default"));
      cell.appendChild(make("small", { class: "mat-sub" }, "Used when no override matches"));
      return cell;
    }
    var item = make("span", { class: "itm itm--sm" });
    var pic = make("span", { class: "itm-pic" });
    pic.appendChild(make("img", {
      class: "itm-icon",
      src: "https://images.evetech.net/types/" + spec.typeId + "/icon?size=32",
      alt: "",
      width: "28",
      height: "28",
      loading: "lazy",
    }));
    var body = make("span", { class: "itm-body" });
    var line = make("span", { class: "itm-line" });
    line.appendChild(make("span", { class: "itm-name" }, spec.name || "Material"));
    body.appendChild(line);
    if (!spec.saved) body.appendChild(make("span", { class: "itm-sub" }, "New override · not saved"));
    item.appendChild(pic);
    item.appendChild(body);
    cell.appendChild(item);
    return cell;
  }

  function buildRow(spec, state) {
    var index = spec.index;
    var prefix = "row." + index + ".";
    var label = spec.name || "Default";
    var cls = "mat-row" + (spec.isDefault ? " mat-default" : "") + (spec.saved ? "" : " mat-new");
    var attrs = {
      class: cls,
      "data-mat-row": "",
      "data-mat-index": String(index),
      "data-mat-prefix": prefix,
      "data-mat-type-id": String(spec.typeId),
      "data-mat-name": label,
      "data-mat-saved": spec.saved ? "1" : "0",
      "data-mat-default": spec.isDefault ? "1" : "0",
    };
    if (spec.removed) attrs["data-mat-removed"] = "1";
    var row = make("tr", attrs);
    row.appendChild(buildNameCell(spec, prefix));

    var sourceCell = make("td", { class: "mat-source-cell" });
    sourceCell.appendChild(buildSelect(prefix + "source", "Price source for " + label, [
      { value: "sell", label: "Jita Sell" },
      { value: "buy", label: "Jita Buy" },
      { value: "estimated", label: "Estimated Price" },
      { value: "fixed", label: "Fixed Price" },
    ], spec.defaults.source));
    row.appendChild(sourceCell);

    var fixedCell = make("td", { class: "mat-fixed-cell" });
    var fixedInput = numberInput(prefix + "fixed", "fixed", "Fixed price per unit for " + label, spec.defaults.fixed, spec.defaults.source === "fixed");
    fixedInput.placeholder = spec.defaults.source === "fixed" ? "ISK per unit" : "—";
    fixedCell.appendChild(fixedInput);
    row.appendChild(fixedCell);

    var percentCell = make("td", { class: "mat-percent-cell" });
    percentCell.appendChild(numberInput(prefix + "percentage", "percentage", "Price percentage for " + label, spec.defaults.percentage, true));
    row.appendChild(percentCell);

    var courierCell = make("td", { class: "mat-courier" });
    var courierLabel = make("label");
    var courier = make("input", {
      type: "checkbox",
      name: prefix + "courier",
      value: "1",
      "data-mat-field": "courier",
      "aria-label": "Courier fee for " + label,
      checked: spec.defaults.courier === "1" || spec.defaults.courier === true,
    });
    courierLabel.appendChild(courier);
    courierLabel.appendChild(text(" Courier"));
    courierCell.appendChild(courierLabel);
    row.appendChild(courierCell);

    var actions = make("td", { class: "mat-actions" });
    if (!spec.isDefault) {
      var remove = make("button", {
        type: "button",
        class: "mat-remove",
        "data-mat-remove": "",
      });
      setRemoveButton(remove, false, label);
      actions.appendChild(remove);
    }
    row.appendChild(actions);
    return row;
  }

  // --- staged mutations ----------------------------------------

  function focusControl(row) {
    if (!row) return;
    var control = fieldControl(row, "source");
    if (control && control.focus) {
      try { control.focus(); } catch (error) { /* focus is optional */ }
    }
  }

  function syncRowSource(row) {
    if (!row) return;
    var select = fieldControl(row, "source");
    var fixed = fieldControl(row, "fixed");
    if (!select || !fixed) return;
    if (attr(row, "data-mat-removed") === "1") return;
    var isFixed = String(select.value || "") === "fixed";
    fixed.disabled = !isFixed;
    fixed.required = isFixed;
    fixed.placeholder = isFixed ? "ISK per unit" : "—";
  }

  function disableEditable(row) {
    each(row.querySelectorAll("[data-mat-field]"), function (control) {
      if (String(control.type || "").toLowerCase() === "hidden") return;
      control.disabled = true;
    });
  }

  function enableEditable(row) {
    each(row.querySelectorAll("[data-mat-field]"), function (control) {
      if (String(control.type || "").toLowerCase() === "hidden") return;
      control.disabled = false;
    });
    syncRowSource(row);
  }

  function insertRow(state, row) {
    if (state && state.tbody && state.tbody.appendChild) state.tbody.appendChild(row);
    sortRows(state);
  }

  function clearSearch(state) {
    if (state.searchInput) {
      state.searchInput.value = "";
      state.searchInput.removeAttribute("aria-invalid");
    }
    if (state.typeInput) state.typeInput.value = "";
    clearSearchError(state);
  }

  function defaultValues(state) {
    var rows = stateRows(state);
    for (var i = 0; i < rows.length; i++) {
      if (attr(rows[i], "data-mat-default", "0") === "1") return readRowValues(rows[i]);
    }
    return rows.length ? readRowValues(rows[0]) : { source: "sell", fixed: "", percentage: "100", courier: "0" };
  }

  function handleAdd(state) {
    var input = state.searchInput;
    var typeId = state.typeInput ? String(state.typeInput.value || "").trim() : "";
    var name = input ? String(input.value || "").trim() : "";
    if (!typeId || !/^[0-9]+$/.test(typeId) || typeId === "0") {
      showSearchError(state, "Choose a material from the suggestions.");
      announce(state, "Choose a material from the suggestions.");
      if (input && input.focus) {
        try { input.focus(); } catch (error) { /* optional */ }
      }
      return;
    }
    var existing = findRowByTypeId(state, typeId);
    if (existing) {
      var existingLabel = attr(existing, "data-mat-name", "") || "This material";
      if (attr(existing, "data-mat-removed", "0") === "1" && attr(existing, "data-mat-saved", "0") === "1") {
        var removeButton = existing.querySelector("[data-mat-remove]");
        if (removeButton) handleRemove(state, removeButton);
        announce(state, "Restored " + existingLabel + " override.");
      } else {
        announce(state, existingLabel + " is already in the table.");
      }
      focusControl(existing);
      clearSearch(state);
      return;
    }
    var defaults = defaultValues(state);
    var spec = {
      index: state.nextIndex++,
      typeId: typeId,
      name: name || "Material",
      isDefault: false,
      saved: false,
      removed: false,
      defaults: defaults,
    };
    var row = buildRow(spec, state);
    insertRow(state, row);
    syncRowSource(row);
    syncState(state);
    announce(state, "Added " + (name || "material") + " override.");
    clearSearch(state);
    focusControl(row);
  }

  function handleRemove(state, button) {
    if (!button) return;
    var row = button.closest ? button.closest(ROW_SEL) : null;
    if (!row) return;
    var label = attr(row, "data-mat-name", "") || "override";
    if (attr(row, "data-mat-saved", "0") === "0") {
      if (row.parentNode) row.parentNode.removeChild(row);
      syncState(state);
      announce(state, "Removed " + label + ".");
      if (state.searchInput && state.searchInput.focus) {
        try { state.searchInput.focus(); } catch (error) { /* optional */ }
      }
      return;
    }
    var removed = attr(row, "data-mat-removed", "0") === "1";
    if (removed) {
      var field = row.querySelector("[data-mat-remove-field]");
      if (field && field.parentNode) field.parentNode.removeChild(field);
      if (row.removeAttribute) row.removeAttribute("data-mat-removed");
      enableEditable(row);
      setRemoveButton(button, false, label);
      syncState(state);
      announce(state, "Restored " + label + ".");
      return;
    }
    var prefix = attr(row, "data-mat-prefix", "") || ("row." + attr(row, "data-mat-index", "0") + ".");
    var hidden = make("input", {
      type: "hidden",
      name: prefix + "remove",
      "data-mat-remove-field": "",
      value: "1",
    });
    row.appendChild(hidden);
    row.setAttribute("data-mat-removed", "1");
    disableEditable(row);
    setRemoveButton(button, true, label);
    syncState(state);
    announce(state, label + " will be removed on Save all.");
  }

  // --- saving --------------------------------------------------

  function serializeChanges(state) {
    var params = new URLSearchParams();
    params.append("action", "batch");
    var revision = state.form.querySelector('input[name="revision"]');
    params.append("revision", revision && revision.value !== undefined && revision.value !== null ? String(revision.value) : "");
    each(stateRows(state), function (row) {
      if (!rowDirty(row)) return;
      var prefix = attr(row, "data-mat-prefix", "") || ("row." + attr(row, "data-mat-index", "0") + ".");
      var typeControl = fieldControl(row, "type_id");
      var typeValue = typeControl && typeControl.value !== undefined && typeControl.value !== null
        ? String(typeControl.value) : attr(row, "data-mat-type-id", "");
      params.append(prefix + "type_id", typeValue);
      if (attr(row, "data-mat-removed", "0") === "1") {
        params.append(prefix + "remove", "1");
        return;
      }
      each(FIELDS, function (field) {
        var control = fieldControl(row, field);
        if (!control || control.disabled) return;
        var type = String(control.type || "").toLowerCase();
        if (type === "checkbox") {
          if (control.checked) params.append(control.name || (prefix + field), control.value === undefined || control.value === null ? "1" : String(control.value));
          return;
        }
        params.append(control.name || (prefix + field), control.value === undefined || control.value === null ? "" : String(control.value));
      });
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
    var notice = doc.querySelector("[data-mat-notice]");
    if (!notice && typeof doc.querySelectorAll === "function") {
      each(doc.querySelectorAll(".err"), function (candidate) {
        if (notice) return;
        if (candidate.getAttribute && candidate.getAttribute("data-mat-search-error") !== null) return;
        notice = candidate;
      });
    }
    if (!notice) notice = doc.querySelector(".err");
    return notice ? String(notice.textContent || "").trim() : "";
  }

  function clearSaveError(state) {
    var error = state.root.querySelector("[data-mat-error]");
    if (error && error.parentNode) error.parentNode.removeChild(error);
  }

  function showSaveError(state, message) {
    var notice = state.root.querySelector("[data-mat-error], [data-mat-notice]");
    if (!notice) {
      notice = make("p", { role: "alert", class: "err", "data-mat-error": "" });
      var panel = state.root.querySelector(".l-panel") || state.root;
      if (panel.insertBefore && panel.firstChild) panel.insertBefore(notice, panel.firstChild);
      else panel.appendChild(notice);
    }
    notice.textContent = message;
    if (notice.removeAttribute) notice.removeAttribute("hidden");
  }

  function setRootBusy(rootEl, busy) {
    if (!rootEl) return;
    rootEl.inert = !!busy;
    if (busy) {
      if (rootEl.setAttribute) {
        rootEl.setAttribute("inert", "");
        rootEl.setAttribute("aria-busy", "true");
      }
    } else if (rootEl.removeAttribute) {
      rootEl.removeAttribute("inert");
      rootEl.removeAttribute("aria-busy");
    }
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
    var body = serializeChanges(state);
    var url = (form && form.getAttribute && form.getAttribute("action")) || "/industry/pipelines/materials/";
    state.saving = true;
    setRootBusy(state.root, true);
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
        try {
          if (typeof CustomEvent === "function" && document.dispatchEvent) {
            document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: fresh, part: true } }));
          }
        } catch (error) { /* optional */ }
        return true;
      })
      .catch(function (error) {
        state.saving = false;
        if (replaced) return false;
        var message = (error && error.message) || SAVE_ERROR;
        setRootBusy(rootEl, false);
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
    return !!(el && el.closest && el.closest("[data-mat-form]") === form);
  }

  function syncState(state) {
    if (!state) return;
    each(stateRows(state), function (row) {
      if (attr(row, "data-mat-removed", "0") !== "1") syncRowSource(row);
      row.setAttribute("data-mat-dirty", rowDirty(row) ? "1" : "0");
    });
    if (state === activeState) syncUnsaved();
  }

  function initState(rootEl) {
    var form = rootEl.querySelector("[data-mat-form]");
    var tbody = rootEl.querySelector("[data-mat-rows]");
    if (!form || !tbody) return null;
    var state = {
      root: rootEl,
      form: form,
      tbody: tbody,
      addForm: rootEl.querySelector("[data-mat-add]"),
      searchInput: rootEl.querySelector("[data-mat-search]"),
      typeInput: rootEl.querySelector("[data-mat-type-input]"),
      searchError: rootEl.querySelector("[data-mat-search-error]"),
      live: rootEl.querySelector("[data-mat-live]"),
      nextIndex: 0,
      saving: false,
      save: function () { return saveState(state); },
    };
    sortRows(state);
    each(stateRows(state), function (row) {
      var index = parseInt(attr(row, "data-mat-index", "0"), 10);
      if (!isNaN(index) && index >= state.nextIndex) state.nextIndex = index + 1;
      if (attr(row, "data-mat-removed", "0") === "1") disableEditable(row);
      else syncRowSource(row);
      if (attr(row, "data-mat-saved", "0") === "1") captureBaseline(row);
    });
    rootEl.addEventListener("input", function (event) {
      if (state.saving) return;
      var target = event && event.target;
      if (!target || !target.closest) return;
      if (state.searchInput && target === state.searchInput) clearSearchError(state);
      if (withinForm(form, target)) syncState(state);
    });
    rootEl.addEventListener("change", function (event) {
      if (state.saving) return;
      var target = event && event.target;
      if (!target || !target.closest) return;
      if (withinForm(form, target)) syncState(state);
    });
    rootEl.addEventListener("keydown", function (event) {
      if (state.saving) return;
      var target = event && event.target;
      if (!target) return;
      var key = event.key || "";
      if ((key === "Escape" || key === "Esc") && target === state.searchInput) {
        clearSearchError(state);
        return;
      }
      if ((key === "Enter" || key === " " || key === "Spacebar") && target.closest) {
        var removeBtn = target.closest("[data-mat-remove]");
        if (removeBtn && withinRoot(rootEl, removeBtn)) {
          if (event.preventDefault) event.preventDefault();
          handleRemove(state, removeBtn);
        }
      }
    });
    rootEl.addEventListener("submit", function (event) {
      var target = event && event.target;
      if (state.saving) {
        if (event.preventDefault) event.preventDefault();
        return;
      }
      if (state.addForm && target === state.addForm) {
        if (event.preventDefault) event.preventDefault();
        handleAdd(state);
        return;
      }
      if (target === form) {
        if (event.preventDefault) event.preventDefault();
        saveState(state);
      }
    });
    rootEl.addEventListener("click", function (event) {
      if (state.saving) {
        if (event.preventDefault) event.preventDefault();
        return;
      }
      var target = event && event.target;
      if (!target || !target.closest) return;
      var removeBtn = target.closest("[data-mat-remove]");
      if (removeBtn && withinRoot(rootEl, removeBtn)) {
        if (event.preventDefault) event.preventDefault();
        handleRemove(state, removeBtn);
      }
    });
    rootEl.setAttribute(BOUND, "1");
    rootEl._matState = state;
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
    var state = rootEl._matState || null;
    if (!state) state = initState(rootEl);
    if (!state) return null;
    activeState = state;
    leaveApproved = false;
    pageHref = currentHref();
    syncState(state);
    return state;
  }

  // The persistent shell asks before leaving with staged edits. Modified
  // clicks, downloads, new tabs and same-document hash jumps are left alone.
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

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
  document.addEventListener("evesynapse:content-ready", function (event) {
    init((event && event.detail && event.detail.root) || document);
  });
}());
