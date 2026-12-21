// pipeline_hangars.js, the Pipeline Hangars page's client side: the
// selection trees (site > branch, and owner > installer > facility >
// job), the corporation site x division matrix, their all/none
// buttons and their search boxes.
//
// Every choice is a form field the server rendered, so the page saves
// unchanged with JavaScript off; this script only moves checkmarks
// between those fields and derives what the parents show.
//
// Each node keeps the reader's own choice (on, off, or none) and
// takes everything else from the branch above it:
//
//   - a parent's box is its own rule: everything under that branch,
//     now and as new hangars or jobs arrive;
//   - a leaf's box is that one hangar or job;
//   - a node with no choice of its own follows the branch it is in;
//   - a node switched off under a branch that is on is an exclusion,
//     and stays one while the branch's rule stands.
//
// A parent is never ticked because its leaves are, and a rule that
// is switched off leaves individually chosen leaves as they were.
//
// Keys and field values are opaque strings, carried through untouched:
// an EVE ID is 64 bits and must never go near a number. Nothing here
// asks the network, and nothing asks ESI.
(function () {
  "use strict";

  var BOUND = "data-hangar-bound";
  var SCOPE = "[data-hangar-scope]";
  var NODE = "[data-hangar-node]";
  var CHECK = "[data-hangar-check]";
  var KEYED = "input[data-node-key]";
  var CELL = "[data-hangar-cell]";
  var ROW_TOGGLE = "[data-matrix-row]";
  var COL_TOGGLE = "[data-matrix-col]";
  var MATRIX = "[data-hangar-matrix]";
  var MATRIX_WRAP = "[data-hangar-matrix-wrap]";
  var MATRIX_ROW = "[data-hangar-matrix-row]";
  var SEARCH = "[data-hangar-search]";
  var ALL = "[data-hangar-all]";
  var NONE = "[data-hangar-none]";
  var TOOLS = "[data-hangar-tools]";
  var STATUS = "[data-hangar-status]";
  var EMPTY = "[data-hangar-empty]";
  var OWNER = "[data-hangar-owner]";
  var UNSAVED = "[data-hangar-unsaved]";
  var UNSAVED_TEXT = "Warning: Unsaved changes";
  var UNSAVED_PROMPT = "You have unsaved changes. Leave without saving?";
  var leaveApproved = false;
  var pageHref = "";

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

  function scrollPosition() {
    try { return window.scrollY || 0; } catch (error) { return 0; }
  }

  function confirmLeave(message) {
    if (typeof window === "undefined" || typeof window.confirm !== "function") return false;
    return !!window.confirm(message || UNSAVED_PROMPT);
  }

  function each(list, fn) {
    Array.prototype.forEach.call(list || [], fn);
  }

  // Only what belongs to this scope: an owner's panel may hold a stock
  // scope with a job scope of its own inside it.
  function own(scope, el) {
    return !!el && (!el.closest || el.closest(SCOPE) === scope);
  }

  function within(scope, selector) {
    var out = [];
    each(scope.querySelectorAll(selector), function (el) {
      if (own(scope, el)) out.push(el);
    });
    return out;
  }

  function first(scope, selector) {
    return within(scope, selector)[0] || null;
  }

  // --- trees ---------------------------------------------------

  // The rows are flat and in the order the server wrote them, parents
  // first. A matrix cell carries the key of the node it stands for, so
  // the grid and the tree move together.
  function readTree(scope) {
    var nodes = [];
    var byKey = {};
    var byInput = new Map();
    each(within(scope, NODE), function (row) {
      var key = row.getAttribute("data-node-key");
      if (!key || byKey[key]) return;
      var input = row.querySelector(CHECK);
      if (!input) return;
      var node = {
        key: key,
        parentKey: row.getAttribute("data-parent-key") || "",
        row: row,
        input: input,
        inputs: [input],
        leaf: row.hasAttribute("data-node-leaf"),
        disabled: input.disabled,
        parent: null,
        children: [],
        leaves: [],
        choice: null,
        on: input.checked,
        redundant: false,
      };
      byKey[key] = node;
      byInput.set(input, node);
      nodes.push(node);
    });
    if (!nodes.length) return null;
    each(within(scope, KEYED), function (input) {
      var node = byKey[input.getAttribute("data-node-key")];
      if (!node || node.inputs.indexOf(input) >= 0) return;
      node.inputs.push(input);
      byInput.set(input, node);
    });
    each(nodes, function (node) {
      var parent = node.parentKey ? byKey[node.parentKey] : null;
      if (!parent || parent === node || isAncestor(node, parent)) return;
      node.parent = parent;
      parent.children.push(node);
    });
    each(nodes, function (node) {
      node.leaves = node.leaf ? [node] : descendantLeaves(node);
    });
    return { nodes: nodes, byKey: byKey, byInput: byInput };
  }

  function isAncestor(node, candidate) {
    for (var up = candidate.parent; up; up = up.parent) {
      if (up === node) return true;
    }
    return false;
  }

  function subtree(node) {
    var out = [];
    var seen = {};
    var stack = [node];
    while (stack.length) {
      var next = stack.shift();
      if (seen[next.key]) continue;
      seen[next.key] = true;
      out.push(next);
      stack = stack.concat(next.children);
    }
    return out;
  }

  function descendantLeaves(node) {
    return subtree(node).filter(function (entry) { return entry.leaf; });
  }

  function ancestorOn(node) {
    for (var up = node.parent; up; up = up.parent) {
      if (up.on) return true;
    }
    return false;
  }

  // The page as the server rendered it: every box is the node's
  // effective state, and the backend keeps only the differences from
  // what the branch above gives. So a node that shows what it inherits
  // has no choice of its own, and switching the branch off takes it
  // with it. A node that shows something else is the reader's: an
  // inclusion where the branch is off, an exclusion where it is on.
  // Nothing is promoted, so no future sibling is ever included by a
  // save the reader did not ask for.
  function seed(tree) {
    each(tree.nodes, function (node) {
      var inherited = node.parent ? node.parent.on : false;
      var rendered = node.input.checked;
      if (node.disabled || rendered === inherited) {
        node.choice = null;
      } else {
        node.choice = rendered ? "on" : "off";
      }
      node.on = node.disabled ? rendered
        : node.choice === "on" ? true
        : node.choice === "off" ? false
        : inherited;
    });
  }

  // Every box follows from the choices, parents first, so one pass
  // settles a whole branch. A node without access keeps what it was
  // rendered with and is never written.
  function settle(tree) {
    each(tree.nodes, function (node) {
      var inherited = node.parent ? node.parent.on : false;
      if (node.disabled) {
        node.on = node.input.checked;
      } else if (node.choice === "on") {
        node.on = true;
      } else if (node.choice === "off") {
        node.on = false;
      } else {
        node.on = inherited;
      }
      each(node.inputs, function (input) {
        if (!input.disabled) input.checked = node.on;
      });
    });
  }

  function setState(node, state) {
    node.row.setAttribute("data-node-state", state);
  }

  function setIndeterminate(node, mixed) {
    each(node.inputs, function (input) { input.indeterminate = mixed; });
  }

  // A parent that is on shows a dash while something under it is
  // switched off; a parent that is off shows a dash while something
  // under it is ticked. It is never ticked by its leaves alone.
  function refreshNode(node) {
    if (node.leaf) {
      setState(node, node.on ? "on" : (ancestorOn(node) ? "excluded" : "off"));
      return;
    }
    var total = 0;
    var on = 0;
    each(node.leaves, function (leaf) {
      if (leaf.disabled) return;
      total++;
      if (leaf.on) on++;
    });
    var state;
    var mixed;
    if (node.on) {
      state = node.choice === "on" ? "rule" : "inherited";
      mixed = on < total;
    } else if (ancestorOn(node)) {
      state = "excluded";
      mixed = on > 0;
    } else if (!on) {
      state = "off";
      mixed = false;
    } else {
      state = on === total ? "all" : "some";
      mixed = true;
    }
    setIndeterminate(node, mixed);
    setState(node, state);
  }

  function refreshTree(tree) {
    if (!tree) return;
    each(tree.nodes, refreshNode);
  }

  function setChoice(node, on) {
    if (!node || node.disabled) return;
    node.choice = on ? "on" : "off";
  }

  // All switches on the rule of each top branch, so what arrives later
  // is covered too, and clears the exclusions under it; none takes
  // every choice back. A button may name a branch
  // (data-hangar-target) to work on that one alone.
  function setTree(tree, on, targetKey) {
    var named = targetKey ? tree.byKey[targetKey] : null;
    if (targetKey && !named) return;
    var range = named ? subtree(named) : tree.nodes;
    each(range, function (node) {
      if (!node.disabled) node.choice = null;
    });
    if (!on) return;
    each(named ? [named] : tree.nodes.filter(function (node) { return !node.parent; }), function (node) {
      setChoice(node, true);
    });
  }

  // --- matrix --------------------------------------------------

  function readMatrix(scope, tree) {
    var table = first(scope, MATRIX);
    if (!table) return null;
    var cells = [];
    each(table.querySelectorAll(CELL), function (input) {
      cells.push({
        input: input,
        row: input.getAttribute("data-cell-row") || "",
        col: input.getAttribute("data-cell-col") || "",
        node: tree ? tree.byInput.get(input) || null : null,
      });
    });
    if (!cells.length) return null;
    var rows = [];
    var cols = [];
    each(table.querySelectorAll(ROW_TOGGLE), function (input) {
      rows.push({ input: input, key: input.getAttribute("data-matrix-row") || "" });
    });
    each(table.querySelectorAll(COL_TOGGLE), function (input) {
      cols.push({ input: input, key: input.getAttribute("data-matrix-col") || "" });
    });
    return { table: table, cells: cells, rows: rows, cols: cols };
  }

  // The row and column heads are switches over cells, not fields of
  // their own: the server renders them without a name, so what posts
  // is always the nodes themselves.
  function summarize(toggle, cells, axis) {
    var total = 0;
    var on = 0;
    each(cells, function (cell) {
      if (cell[axis] !== toggle.key || cell.input.disabled) return;
      total++;
      if (cell.input.checked) on++;
    });
    toggle.input.indeterminate = !!total && on > 0 && on < total;
    toggle.input.checked = !!total && on === total;
  }

  function refreshMatrix(matrix) {
    if (!matrix) return;
    each(matrix.rows, function (toggle) { summarize(toggle, matrix.cells, "row"); });
    each(matrix.cols, function (toggle) { summarize(toggle, matrix.cells, "col"); });
  }

  function setCell(cell, on) {
    if (cell.input.disabled) return;
    if (cell.node) setChoice(cell.node, on);
    else cell.input.checked = on;
  }

  // The tree's own all/none already covers the cells that stand for
  // its nodes; what is left are the cells with no node of their own.
  function setMatrix(matrix, on, tree) {
    each(matrix.cells, function (cell) {
      if (tree && cell.node) return;
      setCell(cell, on);
    });
  }

  function setMatrixAxis(matrix, axis, key, on) {
    each(matrix.cells, function (cell) {
      if (cell[axis] === key) setCell(cell, on);
    });
  }

  // --- search --------------------------------------------------

  // What a row is searched by: what it says, and the ids it carries,
  // so a hangar or job can be found by its number as well as its name.
  function rowText(row) {
    var parts = [];
    var label = row.querySelector("[data-node-label]");
    var detail = row.querySelector("[data-node-detail]");
    if (label) parts.push(label.textContent || "");
    if (detail) parts.push(detail.textContent || "");
    parts.push(row.getAttribute("data-node-key") || "");
    each(row.querySelectorAll("input"), function (input) {
      parts.push(input.value || "");
    });
    if (!label && !detail) parts.push(row.textContent || "");
    return parts.join(" ");
  }

  // An owner folds with native details. A search that finds anything
  // inside opens the owner so the match is visible; clearing the search
  // restores the fold the reader had before. A search with no match
  // never folds an owner the reader already has open.
  function syncOwnerSearch(scope) {
    var owner = scope && scope.closest ? scope.closest(OWNER) : null;
    if (!owner) return;
    var anyQuery = false;
    var anyShown = false;
    each(owner.querySelectorAll(SCOPE), function (other) {
      var box = first(other, SEARCH);
      var query = box ? String(box.value || "").trim() : "";
      if (!query) return;
      anyQuery = true;
      if (other.hangarShown > 0) anyShown = true;
    });
    if (anyQuery) {
      if (owner.hangarOpenBeforeSearch === undefined) owner.hangarOpenBeforeSearch = !!owner.open;
      if (anyShown) owner.open = true;
    } else if (owner.hangarOpenBeforeSearch !== undefined) {
      owner.open = owner.hangarOpenBeforeSearch;
      owner.hangarOpenBeforeSearch = undefined;
    }
  }

  // Filtering only hides rows: a hidden row keeps its state and still
  // posts. A branch stays while anything under it matches, and a
  // matrix row stays while a node it stands for is showing.
  function applyFilter(scope, tree, matrix) {
    var box = first(scope, SEARCH);
    var query = box ? String(box.value || "").trim().toLowerCase() : "";
    var total = 0;
    var shown = 0;
    var visible = {};
    if (tree) {
      each(tree.nodes.slice().reverse(), function (node) {
        var ownHit = !query || rowText(node.row).toLowerCase().indexOf(query) >= 0;
        visible[node.key] = ownHit || node.children.some(function (child) { return visible[child.key]; });
      });
      each(tree.nodes, function (node) {
        node.row.hidden = !visible[node.key];
        // A row the matrix already shows is not counted twice.
        if (node.redundant) return;
        total++;
        if (visible[node.key]) shown++;
      });
    }
    if (matrix) {
      each(within(scope, MATRIX_ROW), function (row) {
        total++;
        var hit = !query || rowText(row).toLowerCase().indexOf(query) >= 0;
        if (!hit && query && tree) {
          each(matrix.cells, function (cell) {
            if (hit || !cell.node || !cell.input.closest) return;
            if (cell.input.closest(MATRIX_ROW) !== row) return;
            if (visible[cell.node.key]) hit = true;
          });
        }
        row.hidden = !hit;
        if (hit) shown++;
      });
    }
    var status = first(scope, STATUS);
    if (status) status.textContent = query ? shown + " of " + total : "";
    var empty = first(scope, EMPTY);
    if (empty) empty.hidden = !(query && !shown);
    scope.hangarShown = shown;
    syncOwnerSearch(scope);
  }

  // --- unsaved state -------------------------------------------

  // What each scope's included fields currently post; the page is clean
  // while every scope still matches what the server rendered. A clear
  // action staged on a scope is an edit of its own.
  function scopeState(scope) {
    var parts = [];
    each(within(scope, CHECK + ", " + CELL), function (input) {
      if (input.name !== "included_node" || input.disabled) return;
      parts.push((input.checked ? "1:" : "0:") + String(input.value || ""));
    });
    parts.sort();
    return parts.join("\u0000");
  }

  function hasUnsaved() {
    var dirty = false;
    each(document.querySelectorAll(SCOPE), function (scope) {
      if (dirty) return;
      if (scope.hangarClear) dirty = true;
      if (typeof scope.hangarBaseState !== "string") return;
      if (scopeState(scope) !== scope.hangarBaseState) dirty = true;
    });
    return dirty;
  }

  function buildUnsaved() {
    var stripe = document.createElement("div");
    stripe.setAttribute("data-hangar-unsaved", "");
    stripe.className = "hangar-unsaved";
    stripe.setAttribute("role", "region");
    stripe.setAttribute("aria-label", "Unsaved changes");
    stripe.hidden = true;
    var text = document.createElement("span");
    text.className = "hangar-unsaved-text";
    text.textContent = UNSAVED_TEXT;
    var button = document.createElement("button");
    button.type = "button";
    button.className = "btn btn-quiet";
    button.setAttribute("data-hangar-unsaved-save", "");
    button.textContent = "Save";
    button.addEventListener("click", function (event) {
      if (event) event.preventDefault();
      saveAll();
    });
    stripe.appendChild(text);
    stripe.appendChild(button);
    var host = document.body || document.documentElement || document;
    if (host && host.appendChild) host.appendChild(stripe);
    return stripe;
  }

  function showUnsaved(show) {
    var stripe = document.querySelector(UNSAVED);
    if (!stripe && !show) return;
    if (!stripe) stripe = buildUnsaved();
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

  function syncUnsaved() {
    var dirty = hasUnsaved();
    showUnsaved(dirty);
    return dirty;
  }

  function field(scope, name) {
    var value = "";
    each(within(scope, "input"), function (input) {
      if (value === "" && input.name === name) value = String(input.value || "");
    });
    return value;
  }

  function clearButtonOf(scope) {
    var found = null;
    each(within(scope, "button"), function (button) {
      if (!found && button.name === "clear") found = button;
    });
    return found;
  }

  function setScopeClear(scope, on) {
    scope.hangarClear = !!on;
    var button = clearButtonOf(scope);
    if (button) button.setAttribute("aria-pressed", on ? "true" : "false");
  }

  // --- saving, one atomic batch for every changed owner and source ---
  //
  // The contract prefixes every per-owner field with kind.ID.; a changed
  // scope also posts its assets/jobs marker. A staged clear posts its
  // explicit clear_assets/clear_jobs flag and leaves selections out
  // (clear takes precedence). Unchanged scopes post nothing.
  function batchFields() {
    var revision = "";
    var entries = [];
    each(document.querySelectorAll(SCOPE), function (scope) {
      if (!scope || typeof scope.hangarBaseState !== "string") return;
      if (!revision) revision = field(scope, "revision");
      var changed = !!scope.hangarClear || scopeState(scope) !== scope.hangarBaseState;
      if (!changed) return;
      var kind = field(scope, "owner_kind");
      var id = field(scope, "owner_id");
      if (!kind || !id) return;
      var source = field(scope, "source") === "jobs" ? "jobs" : "assets";
      var prefix = kind + "." + id + ".";
      entries.push([prefix + source, "1"]);
      if (scope.hangarClear) {
        entries.push([prefix + (source === "jobs" ? "clear_jobs" : "clear_assets"), "1"]);
        return;
      }
      each(within(scope, "input"), function (input) {
        if (input.disabled) return;
        if (input.name === "visible_node") entries.push([prefix + "visible_node", String(input.value || "")]);
      });
      each(within(scope, "input"), function (input) {
        if (input.disabled || input.name !== "included_node" || !input.checked) return;
        entries.push([prefix + "included_node", String(input.value || "")]);
      });
    });
    if (!entries.length || !revision) return [];
    var fields = [["action", "batch"], ["revision", revision]];
    each(entries, function (pair) { fields.push(pair); });
    return fields;
  }

  function submitBatch(fields) {
    if (!fields || !fields.length) return false;
    leaveApproved = true;
    var form = document.createElement("form");
    form.method = "post";
    form.hidden = true;
    each(fields, function (pair) {
      var input = document.createElement("input");
      input.type = "hidden";
      input.name = pair[0];
      input.value = pair[1];
      form.appendChild(input);
    });
    var host = document.body || document.documentElement || document;
    if (host && host.appendChild) host.appendChild(form);
    if (typeof form.submit === "function") form.submit();
    else if (typeof form.requestSubmit === "function") form.requestSubmit();
    return true;
  }

  function saveAll() {
    var fields = batchFields();
    if (!fields.length) {
      syncUnsaved();
      return false;
    }
    return submitBatch(fields);
  }

  // --- wiring --------------------------------------------------

  function initScope(scope) {
    if (scope.getAttribute(BOUND)) return;
    scope.setAttribute(BOUND, "1");
    var tree = readTree(scope);
    var matrix = readMatrix(scope, tree);
    scope.hangarBaseState = scopeState(scope);
    if (!tree && !matrix) return;
    if (tree) {
      seed(tree);
      settle(tree);
    }

    // The matrix only works with this script, so the page renders it
    // hidden; and once it is up, the cell roots it already shows are
    // drawn once. Those rows keep their fields, so what posts is
    // unchanged.
    var selectable = false;
    each(matrix ? matrix.cells : [], function (cell) {
      if (cell.node) {
        cell.node.redundant = true;
        cell.node.row.setAttribute("data-node-redundant", "1");
      }
      if (!cell.input.disabled) selectable = true;
    });
    if (tree) {
      each(tree.nodes, function (node) {
        if (!node.disabled) selectable = true;
      });
    }
    each(within(scope, MATRIX_WRAP), function (el) { el.hidden = false; });

    refreshTree(tree);
    refreshMatrix(matrix);
    applyFilter(scope, tree, matrix);
    scope.hangarBaseState = scopeState(scope);
    syncUnsaved();

    // The tools do nothing without this script, so the server renders
    // them hidden and they appear here, and only where there is
    // something to choose.
    if (selectable) {
      each(within(scope, TOOLS + ", " + SEARCH + ", " + ALL + ", " + NONE), function (el) {
        el.hidden = false;
      });
    }

    scope.addEventListener("change", function (event) {
      var target = event.target;
      if (!target || !target.getAttribute || !own(scope, target)) return;
      if (scope.hangarClear) setScopeClear(scope, false);
      var node = tree ? tree.byInput.get(target) : null;
      if (node) {
        if (!node.disabled) node.choice = target.checked ? "on" : "off";
        settle(tree);
        refreshTree(tree);
        refreshMatrix(matrix);
        syncUnsaved();
        return;
      }
      if (!matrix) {
        syncUnsaved();
        return;
      }
      if (target.hasAttribute("data-matrix-row")) {
        setMatrixAxis(matrix, "row", target.getAttribute("data-matrix-row") || "", target.checked);
      } else if (target.hasAttribute("data-matrix-col")) {
        setMatrixAxis(matrix, "col", target.getAttribute("data-matrix-col") || "", target.checked);
      } else if (!target.hasAttribute("data-hangar-cell")) {
        syncUnsaved();
        return;
      }
      if (tree) settle(tree);
      refreshTree(tree);
      refreshMatrix(matrix);
      syncUnsaved();
    });

    scope.addEventListener("click", function (event) {
      var target = event.target;
      var clearButton = target && target.closest ? target.closest("button") : null;
      if (clearButton && own(scope, clearButton) && clearButton.name === "clear") {
        event.preventDefault();
        var clearing = !scope.hangarClear;
        if (clearing) {
          var message = clearButton.getAttribute("data-confirm") || "";
          if (message && !confirmLeave(message)) return;
        }
        setScopeClear(scope, clearing);
        syncUnsaved();
        return;
      }
      var button = target && target.closest ? target.closest(ALL + ", " + NONE) : null;
      if (!button || !own(scope, button)) return;
      event.preventDefault();
      if (scope.hangarClear) setScopeClear(scope, false);
      var on = button.hasAttribute("data-hangar-all");
      var targetKey = button.getAttribute("data-hangar-target") || "";
      if (tree) setTree(tree, on, targetKey);
      if (matrix && !targetKey) setMatrix(matrix, on, tree);
      if (tree) settle(tree);
      refreshTree(tree);
      refreshMatrix(matrix);
      syncUnsaved();
    });

    scope.addEventListener("input", function (event) {
      var target = event.target;
      if (!target || !target.hasAttribute || !own(scope, target)) return;
      if (!target.hasAttribute("data-hangar-search")) return;
      applyFilter(scope, tree, matrix);
    });

    // Enter in the search box filters; it never saves the form.
    scope.addEventListener("keydown", function (event) {
      var target = event.target;
      if (!target || !target.hasAttribute || !own(scope, target)) return;
      if (event.key !== "Enter" || !target.hasAttribute("data-hangar-search")) return;
      event.preventDefault();
    });
  }

  // Links handled by the persistent shell and full loads alike ask
  // before leaving with unsaved selections. A modified click, a
  // download or a new tab does not leave this document; a same-document
  // hash jump keeps the page and its edits. Once the reader confirms,
  // the link is clicked again with leaveApproved set, so neither the
  // shell nor beforeunload asks a second time.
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
    var here = currentHref();
    var url;
    try { url = new URL(href, here); } catch (error) { return; }
    if (url.protocol !== "http:" && url.protocol !== "https:") return;
    if (sameDocument(url.href, here)) return;
    if (leaveApproved || !hasUnsaved()) return;
    event.preventDefault();
    if (!confirmLeave()) return;
    leaveApproved = true;
    if (typeof link.click === "function") link.click();
    else if (window.location && typeof window.location.assign === "function") window.location.assign(url.href);
  }, true);

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("beforeunload", function (event) {
      if (leaveApproved || !hasUnsaved()) return;
      if (event) {
        event.preventDefault();
        event.returnValue = "";
      }
      return "";
    });
    // swap.js listens to popstate too, so Back/Forward could swap the
    // page and drop unsaved selections. This capture listener runs
    // first: Cancel stops the shell and restores the history entry to
    // the page still on screen; confirming lets the shell continue once.
    window.addEventListener("popstate", function (event) {
      if (leaveApproved || !hasUnsaved()) return;
      if (sameDocument(currentHref(), pageHref)) return;
      if (!confirmLeave()) {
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

  function init(root) {
    if (!root || !root.querySelectorAll) return;
    pageHref = currentHref();
    leaveApproved = false;
    var scopes = Array.prototype.slice.call(root.querySelectorAll(SCOPE));
    if (root.matches && root.matches(SCOPE)) scopes.unshift(root);
    each(scopes, initScope);
  }

  // Run for the document as it stands, then for every swap that
  // brings the page back.
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(init);
  }
}());
