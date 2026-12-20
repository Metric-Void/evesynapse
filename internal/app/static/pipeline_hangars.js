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
  }

  // --- wiring --------------------------------------------------

  function initScope(scope) {
    if (scope.getAttribute(BOUND)) return;
    scope.setAttribute(BOUND, "1");
    var tree = readTree(scope);
    var matrix = readMatrix(scope, tree);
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
      var node = tree ? tree.byInput.get(target) : null;
      if (node) {
        if (!node.disabled) node.choice = target.checked ? "on" : "off";
        settle(tree);
        refreshTree(tree);
        refreshMatrix(matrix);
        return;
      }
      if (!matrix) return;
      if (target.hasAttribute("data-matrix-row")) {
        setMatrixAxis(matrix, "row", target.getAttribute("data-matrix-row") || "", target.checked);
      } else if (target.hasAttribute("data-matrix-col")) {
        setMatrixAxis(matrix, "col", target.getAttribute("data-matrix-col") || "", target.checked);
      } else if (!target.hasAttribute("data-hangar-cell")) {
        return;
      }
      if (tree) settle(tree);
      refreshTree(tree);
      refreshMatrix(matrix);
    });

    scope.addEventListener("click", function (event) {
      var target = event.target;
      var button = target && target.closest ? target.closest(ALL + ", " + NONE) : null;
      if (!button || !own(scope, button)) return;
      event.preventDefault();
      var on = button.hasAttribute("data-hangar-all");
      var targetKey = button.getAttribute("data-hangar-target") || "";
      if (tree) setTree(tree, on, targetKey);
      if (matrix && !targetKey) setMatrix(matrix, on, tree);
      if (tree) settle(tree);
      refreshTree(tree);
      refreshMatrix(matrix);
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

  function init(root) {
    if (!root || !root.querySelectorAll) return;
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
