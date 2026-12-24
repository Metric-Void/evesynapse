// pipelines.js, the Pipelines editor's client side: the target cards
// (add, remove, pick from search), the plan's manual progress
// and job note, the breakdown's make/buy and overrides, and the
// filter boxes.
//
// Every action is a real form: this script only posts the form the
// reader already submitted and swaps the view's panel and the queue
// summary in from the answer, so a save never reloads the whole page
// and the markup works unchanged with JavaScript off.
(function () {
  "use strict";

  var SECONDS = "data-pipeline-seconds";
  var BOUND = "data-pipeline-bound";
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

  function confirmLeave(message) {
    if (typeof window === "undefined" || typeof window.confirm !== "function") return false;
    return !!window.confirm(message || UNSAVED_PROMPT);
  }

  function each(list, fn) {
    Array.prototype.forEach.call(list || [], fn);
  }

  // The line table's own seconds figure, written in the reader's
  // words. The server's plain seconds stay in the markup for a reader
  // without JavaScript.
  function humanSeconds(total) {
    var seconds = Math.max(0, Math.round(Number(total) || 0));
    if (!seconds) return "instant";
    var units = [[86400, "d"], [3600, "h"], [60, "m"], [1, "s"]];
    var parts = [];
    for (var i = 0; i < units.length && parts.length < 2; i++) {
      var value = Math.floor(seconds / units[i][0]);
      if (!value) continue;
      parts.push(value + " " + units[i][1]);
      seconds -= value * units[i][0];
    }
    return parts.join(" ");
  }

  function initDurations(root) {
    each(root.querySelectorAll("[" + SECONDS + "]"), function (el) {
      el.textContent = humanSeconds(el.getAttribute(SECONDS));
    });
  }

  // --- Breakdown source detail disclosures --------------------
  // Each made Sources row carries a chevron button controlling its hidden
  // detail rows. The server renders those rows and their override editor
  // visible for no-JS readers; script hides them and wires the toggle.
  function sourceDetailRows(button) {
    var ids = String((button && button.getAttribute("aria-controls")) || "").split(/\s+/);
    var rows = [];
    ids.forEach(function (id) {
      if (!id) return;
      var row = breakdownTargetByID(id);
      if (row) rows.push(row);
    });
    return rows;
  }

  function sourceDetailQuery(button) {
    var panel = button && button.closest ? button.closest("[data-pipeline-panel]") : null;
    var box = panel ? panel.querySelector("[data-pipeline-filter]") : null;
    return box ? box.value.trim().toLowerCase() : "";
  }

  function applySourceDetailVisibility(button, expanded, filterAware) {
    var query = filterAware ? sourceDetailQuery(button) : "";
    var sourceRow = button && button.closest ? button.closest("tr") : null;
    var sourceHidden = !!(sourceRow && sourceRow.hidden);
    each(sourceDetailRows(button), function (row) {
      var text = (row.getAttribute("data-search") || "").toLowerCase();
      row.hidden = !expanded || sourceHidden || (!!query && text.indexOf(query) < 0);
    });
  }

  function setSourceToggle(button, expanded, filterAware) {
    if (!button) return;
    button.setAttribute("aria-expanded", expanded ? "true" : "false");
    var label = button.getAttribute("data-pipeline-source-label") || "";
    var text = (expanded ? "Hide" : "Show") + " details" + (label ? " for " + label : "");
    button.setAttribute("aria-label", text);
    button.setAttribute("title", text);
    applySourceDetailVisibility(button, expanded, filterAware);
  }

  function initSourceToggles(root) {
    each(root.querySelectorAll("[data-pipeline-source-toggle]"), function (button) {
      if (button.getAttribute(BOUND)) return;
      button.setAttribute(BOUND, "1");
      setElementHidden(button, false);
      each(sourceDetailRows(button), function (row) {
        row.setAttribute("data-pipeline-source-collapsible", "1");
      });
      setSourceToggle(button, button.getAttribute("aria-expanded") === "true", false);
    });
  }

  function syncSourceDetailVisibility(scope, query) {
    each(scope.querySelectorAll("[data-pipeline-source-toggle]"), function (button) {
      var expanded = button.getAttribute("aria-expanded") === "true";
      var sourceRow = button.closest ? button.closest("tr") : null;
      var sourceHidden = !!(sourceRow && sourceRow.hidden);
      each(sourceDetailRows(button), function (row) {
        var text = (row.getAttribute("data-search") || "").toLowerCase();
        row.hidden = !expanded || sourceHidden || (!!query && text.indexOf(query) < 0);
      });
    });
  }

  // --- filter boxes --------------------------------------------
  // A box filters the rows of the scope it sits in: rows carry
  // data-search and the box hides the rows that miss.
  function applyFilter(box, scope) {
    var query = box.value.trim().toLowerCase();
    // Group headings are not results: they carry no data-search and go
    // with their lines.
    each(scope.querySelectorAll("[data-search]"), function (row) {
      if (row.getAttribute("data-pipeline-source-collapsible")) return;
      var text = (row.getAttribute("data-search") || "").toLowerCase();
      row.hidden = !!query && text.indexOf(query) < 0;
    });
    each(scope.querySelectorAll("[data-pipeline-group]"), function (group) {
      var any = false;
      each(group.querySelectorAll("[data-search]"), function (row) {
        if (!row.hidden) any = true;
      });
      group.hidden = !!query && !any;
      // A filter reveals matching lines in a folded group without
      // changing the reader's folded state; clearing it restores the fold.
      if (query && !group.hidden) group.setAttribute("data-pipeline-group-filter-open", "1");
      else group.removeAttribute("data-pipeline-group-filter-open");
      syncGroupToggle(group);
    });
    syncSourceDetailVisibility(scope, query);
    // The Plans section is not a result row: hide it when a filter leaves
    // none of its plans visible, so it never shows a bare heading.
    each(scope.querySelectorAll(".pipeline-plans"), function (section) {
      if (!query) {
        section.hidden = false;
        return;
      }
      var rows = section.querySelectorAll("[data-search]");
      var any = false;
      each(rows, function (row) { if (!row.hidden) any = true; });
      section.hidden = rows.length > 0 && !any;
    });
    var shown = 0;
    each(scope.querySelectorAll("[data-search]"), function (row) {
      if (row.getAttribute("data-pipeline-source-collapsible")) return;
      if (!row.hidden) shown++;
    });
    // A filter that hides everything says so, rather than leaving an
    // empty table reading as an empty plan.
    var none = scope.querySelector("[data-pipeline-filter-none]");
    if (none) none.hidden = !query || shown > 0;
  }

  function wireFilter(box) {
    if (!box || box.getAttribute(BOUND)) return;
    var scope = box.closest("[data-pipeline-filter-scope]");
    if (!scope) return;
    box.setAttribute(BOUND, "1");
    box.addEventListener("input", function () { applyFilter(box, scope); });
  }

  function initFilters(root) {
    each(root.querySelectorAll("[data-pipeline-filter]"), wireFilter);
  }

  // --- Purchase column sorting ---------------------------------
  // Each column title is a button and every semantic table cell
  // carries the raw value in data-sort: formatted ISK, shares and
  // volumes sort by their numbers, missing values stay last in both
  // directions, and ties keep the server order. The current direction
  // is exposed with aria-sort on the th.
  var PURCHASE_SORT_COLUMNS = {
    item: "text", gross: "number", onhand: "number",
    net: "number", unit: "number", total: "number", remaining: "number",
    volume: "number", share: "number"
  };

  function purchaseSortCell(row, key) {
    return row.querySelector('[data-pipeline-purchase-cell="' + key + '"]');
  }

  function purchaseSortKey(row, key, kind) {
    var cell = purchaseSortCell(row, key);
    var raw = cell ? (cell.getAttribute("data-sort") || "").trim() : "";
    if (!raw) return { missing: true, num: 0, text: "" };
    if (kind === "text") return { missing: false, num: 0, text: raw.toLowerCase() };
    var num = Number(raw);
    if (!isFinite(num)) return { missing: true, num: 0, text: "" };
    return { missing: false, num: num, text: "" };
  }

  function purchaseRows(list) {
    var rows = [];
    each(list.children || [], function (node) {
      if (node && node.classList && node.classList.contains("pipeline-purchase-row")) rows.push(node);
    });
    return rows;
  }

  function applyPurchaseSort(list, key, dir) {
    var kind = PURCHASE_SORT_COLUMNS[key];
    if (!kind) return;
    var entries = purchaseRows(list).map(function (row, index) {
      return { row: row, index: index, key: purchaseSortKey(row, key, kind) };
    });
    entries.sort(function (a, b) {
      var ka = a.key, kb = b.key;
      if (ka.missing || kb.missing) {
        if (ka.missing !== kb.missing) return ka.missing ? 1 : -1;
        return a.index - b.index;
      }
      var compare;
      if (kind === "text") compare = ka.text < kb.text ? -1 : ka.text > kb.text ? 1 : 0;
      else compare = ka.num - kb.num;
      return (compare * dir) || (a.index - b.index);
    });
    entries.forEach(function (entry) { list.appendChild(entry.row); });
  }

  function setPurchaseSortHeader(head, key, dir) {
    each(head.querySelectorAll("[data-pipeline-purchase-sort-col]"), function (cell) {
      if (cell.getAttribute("data-pipeline-purchase-sort-col") === key) {
        cell.setAttribute("aria-sort", dir === 1 ? "ascending" : "descending");
      } else {
        cell.removeAttribute("aria-sort");
      }
    });
  }

  function wirePurchaseSort(root) {
    each(root.querySelectorAll("[data-pipeline-purchase-sort]"), function (button) {
      if (button.getAttribute(BOUND)) return;
      button.setAttribute(BOUND, "1");
      button.addEventListener("click", function () {
        var key = button.getAttribute("data-pipeline-purchase-sort");
        if (!PURCHASE_SORT_COLUMNS[key]) return;
        var table = button.closest(".pipeline-purchase-table");
        var head = table && table.querySelector("thead");
        var list = table && table.querySelector("tbody");
        if (!head || !list) return;
        var cell = button.closest("[data-pipeline-purchase-sort-col]");
        var dir = cell && cell.getAttribute("aria-sort") === "ascending" ? -1 : 1;
        applyPurchaseSort(list, key, dir);
        setPurchaseSortHeader(head, key, dir);
      });
    });
  }

  // --- Preparation column sorting ------------------------------
  // One table lists an item at each consuming site. Every header is a
  // button; numeric columns sort by their raw values and text columns
  // alphabetically. Empty cells stay last in both directions and ties keep
  // the server's item/site order.
  var PREP_SORT_COLUMNS = {
    item: "text", site: "text", needed: "number",
    stockhere: "number", stockelsewhere: "number", tobuy: "number",
    tomake: "number", status: "text"
  };

  function prepSortKey(row, key, kind) {
    var cell = row.querySelector('[data-pipeline-prep-cell="' + key + '"]');
    if (!cell) return { missing: true, num: 0, text: "" };
    var raw = (cell.getAttribute("data-sort") || "").trim();
    if (!raw) return { missing: true, num: 0, text: "" };
    if (kind === "text") return { missing: false, num: 0, text: raw.toLowerCase() };
    var num = Number(raw);
    if (!isFinite(num)) return { missing: true, num: 0, text: "" };
    return { missing: false, num: num, text: "" };
  }

  function applyPreparationSort(body, key, dir) {
    var kind = PREP_SORT_COLUMNS[key];
    if (!kind || !body) return;
    var rows = [];
    each(body.querySelectorAll("tr.pipeline-preparation-row"), function (row) { rows.push(row); });
    var entries = rows.map(function (row, index) {
      return { row: row, index: index, key: prepSortKey(row, key, kind) };
    });
    entries.sort(function (a, b) {
      var ka = a.key, kb = b.key;
      if (ka.missing || kb.missing) {
        if (ka.missing !== kb.missing) return ka.missing ? 1 : -1;
        return a.index - b.index;
      }
      var compare;
      if (kind === "text") compare = ka.text < kb.text ? -1 : ka.text > kb.text ? 1 : 0;
      else compare = ka.num - kb.num;
      return (compare * dir) || (a.index - b.index);
    });
    entries.forEach(function (entry) { body.appendChild(entry.row); });
  }

  function setPreparationSortHeader(head, key, dir) {
    each(head.querySelectorAll("[data-pipeline-prep-sort-col]"), function (cell) {
      if (cell.getAttribute("data-pipeline-prep-sort-col") === key) {
        cell.setAttribute("aria-sort", dir === 1 ? "ascending" : "descending");
      } else {
        cell.removeAttribute("aria-sort");
      }
    });
  }

  function wirePreparationSort(root) {
    each(root.querySelectorAll("[data-pipeline-prep-sort]"), function (button) {
      if (button.getAttribute(BOUND)) return;
      button.setAttribute(BOUND, "1");
      button.addEventListener("click", function () {
        var key = button.getAttribute("data-pipeline-prep-sort");
        if (!PREP_SORT_COLUMNS[key]) return;
        var table = button.closest(".pipeline-preparation-table");
        var head = table && table.querySelector("thead");
        var body = table && table.querySelector("tbody");
        if (!head || !body) return;
        var cell = button.closest("[data-pipeline-prep-sort-col]");
        var dir = cell && cell.getAttribute("aria-sort") === "ascending" ? -1 : 1;
        applyPreparationSort(body, key, dir);
        setPreparationSortHeader(head, key, dir);
      });
    });
  }

  // A save swaps the panel in under the reader's fingers: keep the
  // filter they typed, so the new rows are shown the same way.
  function filterValues() {
    var kept = {};
    each(document.querySelectorAll("[data-pipeline-filter]"), function (box) {
      kept[box.getAttribute("data-pipeline-filter")] = box.value;
    });
    return kept;
  }

  function keepFilters(kept) {
    each(document.querySelectorAll("[data-pipeline-filter]"), function (box) {
      var name = box.getAttribute("data-pipeline-filter");
      if (Object.prototype.hasOwnProperty.call(kept, name) && box.value !== kept[name]) box.value = kept[name];
      // Re-apply even when the query was unchanged: a save swaps rows
      // in under the retained filter, and a value check alone would
      // leave the new rows unfiltered.
      if (box.getAttribute(BOUND)) applyFilter(box, box.closest("[data-pipeline-filter-scope]") || box.parentNode);
    });
  }

  // The queue panel folds on phones so the job workspace stays at the
  // top of the screen; the control and its state are keyboard-native.
  function setQueueCollapsed(button, queue, collapsed) {
    if (collapsed) queue.setAttribute("data-pipeline-queue-collapsed", "1");
    else queue.removeAttribute("data-pipeline-queue-collapsed");
    if (button) {
      button.setAttribute("aria-expanded", collapsed ? "false" : "true");
      button.textContent = collapsed ? "Expand queue" : "Collapse queue";
    }
  }

  function wireQueueToggle(root) {
    each(root.querySelectorAll("[data-pipeline-queue-toggle]"), function (button) {
      if (button.getAttribute(BOUND)) return;
      var queue = button.closest(".pipeline-queue");
      if (!queue) return;
      button.setAttribute(BOUND, "1");
      setQueueCollapsed(button, queue, queue.getAttribute("data-pipeline-queue-collapsed") === "1");
      button.addEventListener("click", function () {
        setQueueCollapsed(button, queue, queue.getAttribute("data-pipeline-queue-collapsed") !== "1");
      });
    });
  }

  // --- Production queue ordering --------------------------------
  // Queued cards reorder by dragging the card (links included, action
  // buttons excluded) or through the grip on touch screens. A mouse or
  // pen press must move vertically past the threshold first. Disarm
  // native dragging during the press so jitter doesn't swallow clicks. The
  // server takes the dragged job's final 1-based position among all
  // queued jobs, so a filtered list keeps hidden jobs in place.
  // Alt+ArrowUp/Down and Alt+Home/End move a focused card the same way.
  // Saved plans stay unordered. Moves/deletes ask before discarding
  // staged choices.
  var QUEUE_DRAG_THRESHOLD = 6;
  var queueDrag = null;
  var queuePress = null;
  var queueSuppressClick = false;
  var queueClickTimer = 0;
  var queueScrollTimer = 0;
  var queueScrollDir = 0;

  function queuedCards(list) {
    if (!list) return [];
    var cards = [];
    each(list.children || [], function (node) {
      if (node && node.matches && node.matches("[data-pipeline-queue-item]")) cards.push(node);
    });
    return cards;
  }

  function nodeInQueueList(node, list) {
    if (!node || !list) return false;
    if (node === list) return true;
    if (node.closest) return node.closest(".pipeline-queue-jobs") === list;
    for (var cur = node; cur; cur = cur.parentNode) {
      if (cur === list) return true;
    }
    return false;
  }

  function queueRect(node) {
    if (node && typeof node.getBoundingClientRect === "function") return node.getBoundingClientRect();
    return { top: 0, bottom: 0 };
  }

  function clearQueueDropIndicators(list) {
    each(queuedCards(list), function (item) {
      item.classList.remove("is-drop-before");
      item.classList.remove("is-drop-after");
    });
  }

  function stopQueueAutoScroll() {
    queueScrollDir = 0;
    if (queueScrollTimer) {
      clearTimeout(queueScrollTimer);
      queueScrollTimer = 0;
    }
  }

  function setQueueAutoScroll(clientY) {
    if (typeof window === "undefined") return;
    var height = window.innerHeight || 0;
    if (!height) { stopQueueAutoScroll(); return; }
    var dir = clientY < 48 ? -1 : (clientY > height - 48 ? 1 : 0);
    if (!dir) { stopQueueAutoScroll(); return; }
    queueScrollDir = dir;
    if (queueScrollTimer) return;
    var tick = function () {
      queueScrollTimer = 0;
      if (!queueDrag || !queueScrollDir) return;
      if (typeof window.scrollBy === "function") window.scrollBy(0, queueScrollDir * 24);
      else {
        var root = document.scrollingElement || document.documentElement || document.body;
        if (root) root.scrollTop = (root.scrollTop || 0) + queueScrollDir * 24;
      }
      queueScrollTimer = setTimeout(tick, 16);
    };
    tick();
  }

  function queuePlacement(items, dragged, ref, after) {
    if (!ref) return null;
    var remaining = [];
    each(items, function (item) { if (item !== dragged) remaining.push(item); });
    var at = remaining.indexOf(ref);
    if (at < 0) return null;
    if (after) at += 1;
    var order = remaining.slice();
    order.splice(at, 0, dragged);
    var index = order.indexOf(dragged);
    return {
      ref: ref, after: !!after, order: order, index: index, position: index + 1,
      changed: index !== items.indexOf(dragged)
    };
  }

  function queueDropPlacement(list, dragged, clientY) {
    var items = queuedCards(list);
    var candidates = [];
    each(items, function (item) {
      if (item !== dragged && !item.hidden) candidates.push(item);
    });
    if (!candidates.length) return null;
    var before = null;
    var after = null;
    for (var i = 0; i < candidates.length; i++) {
      var rect = queueRect(candidates[i]);
      var mid = (rect.top + rect.bottom) / 2;
      if (clientY < mid) { before = candidates[i]; break; }
      after = candidates[i];
    }
    if (before) return queuePlacement(items, dragged, before, false);
    return queuePlacement(items, dragged, after, true);
  }

  function queueKeyboardPlacement(list, card, key) {
    var items = queuedCards(list);
    var visible = [];
    each(items, function (item) { if (!item.hidden) visible.push(item); });
    var at = visible.indexOf(card);
    if (at < 0) return null;
    var ref = null;
    var after = false;
    if (key === "ArrowUp") {
      if (at <= 0) return null;
      ref = visible[at - 1];
    } else if (key === "ArrowDown") {
      if (at >= visible.length - 1) return null;
      ref = visible[at + 1];
      after = true;
    } else if (key === "Home") {
      if (at <= 0) return null;
      ref = visible[0];
    } else if (key === "End") {
      if (at >= visible.length - 1) return null;
      ref = visible[visible.length - 1];
      after = true;
    } else return null;
    return queuePlacement(items, card, ref, after);
  }

  function updateQueueDrag(clientY) {
    if (!queueDrag) return;
    var placement = queueDropPlacement(queueDrag.list, queueDrag.card, clientY);
    queueDrag.placement = placement;
    clearQueueDropIndicators(queueDrag.list);
    if (!placement || !placement.changed) return;
    placement.ref.classList.add(placement.after ? "is-drop-after" : "is-drop-before");
  }

  function queueDragBlocked(target) {
    if (!target || !target.closest) return true;
    if (target.closest(".pipeline-job-actions") ||
        target.closest("input, select, textarea")) return true;
    return !!(target.closest("button") && !target.closest("[data-pipeline-queue-grip]"));
  }

  function restoreQueueCardDraggable(card) {
    if (!card || !card.setAttribute) return;
    if (card.closest && card.closest(".pipeline-queue-jobs")) card.setAttribute("draggable", "true");
  }

  function suppressQueueClick() {
    queueSuppressClick = true;
    if (queueClickTimer) {
      clearTimeout(queueClickTimer);
      queueClickTimer = 0;
    }
    if (typeof setTimeout !== "function") return;
    queueClickTimer = setTimeout(function () {
      queueClickTimer = 0;
      queueSuppressClick = false;
    }, 0);
  }

  function cleanupQueueDrag() {
    stopQueueAutoScroll();
    if (queueDrag) {
      clearQueueDropIndicators(queueDrag.list);
      if (queueDrag.card && queueDrag.card.classList) queueDrag.card.classList.remove("is-dragging");
      restoreQueueCardDraggable(queueDrag.card);
      queueDrag = null;
    }
    if (queuePress) {
      if (queuePress.card && queuePress.card.classList) queuePress.card.classList.remove("is-dragging");
      restoreQueueCardDraggable(queuePress.card);
      queuePress = null;
    }
  }

  function queueField(card, name) {
    if (!card) return "";
    return fieldValue(card, name);
  }

  function confirmQueueChange() {
    if (leaveApproved || !hasUnsaved()) return true;
    if (!confirmLeave("You have unsaved make/buy changes. Discard them?")) return false;
    leaveApproved = true;
    return true;
  }

  function submitReorder(card, position) {
    if (!card || !position) return false;
    if (!confirmQueueChange()) return false;
    var jobID = card.getAttribute("data-pipeline-job-id") || queueField(card, "job_id");
    if (!jobID) return false;
    var fields = [
      ["revision", queueField(card, "revision")],
      ["job_id", jobID],
      ["action", "reorder"],
      ["position", String(position)],
      ["view", queueField(card, "view")],
      ["group_mode", queueField(card, "group_mode")],
      ["plan_sort", queueField(card, "plan_sort")]
    ];
    var selected = queueField(card, "selected_id");
    if (selected && selected !== "0") fields.push(["selected_id", selected]);
    var form = document.createElement("form");
    form.setAttribute("method", "post");
    form.setAttribute("action", currentHref());
    form.setAttribute("data-pipeline-reorder-form", "");
    form.hidden = true;
    each(fields, function (pair) {
      var input = document.createElement("input");
      input.setAttribute("type", "hidden");
      input.setAttribute("name", pair[0]);
      input.setAttribute("value", pair[1]);
      form.appendChild(input);
    });
    var host = document.body || document.documentElement || document;
    if (host && host.appendChild) host.appendChild(form);
    if (typeof form.submit === "function") form.submit();
    else if (typeof form.dispatchEvent === "function") {
      try { form.dispatchEvent({ type: "submit", target: form, bubbles: true, cancelable: true }); } catch (error) { /* tests */ }
    }
    return true;
  }

  function startQueueDrag(card, kind, event) {
    cleanupQueueDrag();
    var list = card.closest(".pipeline-queue-jobs");
    if (!list) return false;
    var items = queuedCards(list);
    queueDrag = { kind: kind, card: card, list: list, originalIndex: items.indexOf(card), placement: null };
    card.classList.add("is-dragging");
    if (kind === "drag" && event && event.dataTransfer) {
      try { event.dataTransfer.effectAllowed = "move"; } catch (error) { /* ignore */ }
      try { event.dataTransfer.setData("text/plain", card.getAttribute("data-pipeline-job-id") || ""); } catch (error) { /* ignore */ }
    }
    return true;
  }

  function finishQueueDrag(submit) {
    var active = queueDrag;
    if (!active) return false;
    var placement = submit ? active.placement : null;
    cleanupQueueDrag();
    if (placement && placement.changed) return submitReorder(active.card, placement.position);
    return false;
  }

  document.addEventListener("dragstart", function (event) {
    var target = event.target;
    if (!target || !target.closest) return;
    var card = target.closest("[data-pipeline-queue-item]");
    if (!card) return;
    if (queueDragBlocked(target)) {
      if (event.preventDefault) event.preventDefault();
      return;
    }
    if (!startQueueDrag(card, "drag", event) && event.preventDefault) event.preventDefault();
  });

  document.addEventListener("dragover", function (event) {
    if (!queueDrag || queueDrag.kind !== "drag") return;
    if (!nodeInQueueList(event.target, queueDrag.list)) {
      clearQueueDropIndicators(queueDrag.list);
      queueDrag.placement = null;
      stopQueueAutoScroll();
      return;
    }
    if (event.preventDefault) event.preventDefault();
    if (event.dataTransfer) { try { event.dataTransfer.dropEffect = "move"; } catch (error) { /* ignore */ } }
    updateQueueDrag(event.clientY);
    setQueueAutoScroll(event.clientY);
  });

  document.addEventListener("dragenter", function (event) {
    if (!queueDrag || queueDrag.kind !== "drag") return;
    if (!nodeInQueueList(event.target, queueDrag.list)) return;
    if (event.preventDefault) event.preventDefault();
  });

  document.addEventListener("dragleave", function (event) {
    if (!queueDrag || queueDrag.kind !== "drag") return;
    if (event.relatedTarget && !nodeInQueueList(event.relatedTarget, queueDrag.list)) {
      clearQueueDropIndicators(queueDrag.list);
      queueDrag.placement = null;
      stopQueueAutoScroll();
    }
  });

  document.addEventListener("drop", function (event) {
    if (!queueDrag || queueDrag.kind !== "drag") return;
    if (!nodeInQueueList(event.target, queueDrag.list)) return;
    if (event.preventDefault) event.preventDefault();
    updateQueueDrag(event.clientY);
    finishQueueDrag(true);
  });

  document.addEventListener("dragend", function () {
    if (!queueDrag || queueDrag.kind !== "drag") return;
    cleanupQueueDrag();
  });

  document.addEventListener("pointerdown", function (event) {
    if (!event || !event.target || !event.target.closest) return;
    if (event.button !== undefined && event.button !== 0) return;
    var target = event.target;
    var card = target.closest("[data-pipeline-queue-item]");
    if (!card) return;
    if (queueDrag) return;
    var list = card.closest(".pipeline-queue-jobs");
    if (!list) return;
    if (queuePress) {
      restoreQueueCardDraggable(queuePress.card);
      queuePress = null;
    }
    queueSuppressClick = false;
    if (queueClickTimer) {
      clearTimeout(queueClickTimer);
      queueClickTimer = 0;
    }
    var touch = event.pointerType === "touch";
    var grip = target.closest("[data-pipeline-queue-grip]");
    var eligible = touch ? !!grip : !queueDragBlocked(target);
    card.setAttribute("draggable", "false");
    queuePress = {
      pointerId: event.pointerId, card: card, list: list,
      startY: Number(event.clientY) || 0,
      eligible: eligible,
    };
  });

  document.addEventListener("pointermove", function (event) {
    if (!event) return;
    // A mouse release outside the window can bypass document.pointerup.
    if (event.pointerType === "mouse" && event.buttons === 0 &&
        ((queuePress && event.pointerId === queuePress.pointerId) ||
         (queueDrag && queueDrag.kind === "pointer" && event.pointerId === queueDrag.pointerId))) {
      cleanupQueueDrag();
      return;
    }
    if (queueDrag && queueDrag.kind === "pointer" && event.pointerId === queueDrag.pointerId) {
      if (event.preventDefault) event.preventDefault();
      updateQueueDrag(event.clientY);
      setQueueAutoScroll(event.clientY);
      return;
    }
    if (!queuePress || event.pointerId !== queuePress.pointerId) return;
    if (!queuePress.eligible) return;
    var y = Number(event.clientY) || 0;
    if (Math.abs(y - queuePress.startY) < QUEUE_DRAG_THRESHOLD) return;
    var press = queuePress;
    queuePress = null;
    var list = press.list;
    var card = press.card;
    var items = queuedCards(list);
    queueDrag = { kind: "pointer", pointerId: press.pointerId, card: card, list: list, originalIndex: items.indexOf(card), placement: null };
    card.classList.add("is-dragging");
    if (event.preventDefault) event.preventDefault();
    updateQueueDrag(y);
    setQueueAutoScroll(y);
  });

  function endQueuePointer(event, submit) {
    if (!event) return;
    if (queueDrag && queueDrag.kind === "pointer" && event.pointerId === queueDrag.pointerId) {
      if (event.preventDefault) event.preventDefault();
      if (submit) {
        suppressQueueClick();
        finishQueueDrag(event.pointerType !== "mouse" || nodeInQueueList(event.target, queueDrag.list));
      } else {
        cleanupQueueDrag();
      }
      return;
    }
    if (queuePress && event.pointerId === queuePress.pointerId) {
      restoreQueueCardDraggable(queuePress.card);
      queuePress = null;
    }
  }

  document.addEventListener("pointerup", function (event) { endQueuePointer(event, true); });
  document.addEventListener("pointercancel", function (event) { endQueuePointer(event, false); });

  // A drag that ends over a link can still produce a click; swallow that
  // one click so releasing a reorder never opens the job by accident.
  document.addEventListener("click", function (event) {
    if (!queueSuppressClick) return;
    queueSuppressClick = false;
    if (queueClickTimer) {
      clearTimeout(queueClickTimer);
      queueClickTimer = 0;
    }
    if (event.preventDefault) event.preventDefault();
    if (event.stopPropagation) event.stopPropagation();
    if (event.stopImmediatePropagation) event.stopImmediatePropagation();
  }, true);

  document.addEventListener("keydown", function (event) {
    if (!event || !event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    var key = event.key;
    if (key !== "ArrowUp" && key !== "ArrowDown" && key !== "Home" && key !== "End") return;
    var target = event.target;
    if (!target || !target.closest) return;
    if (target.closest("input, select, textarea")) return;
    var card = target.closest("[data-pipeline-queue-item]");
    if (!card) return;
    if (target.closest(".pipeline-job-actions")) return;
    var list = card.closest(".pipeline-queue-jobs");
    if (!list) return;
    if (event.preventDefault) event.preventDefault();
    var placement = queueKeyboardPlacement(list, card, key);
    if (!placement || !placement.changed) return;
    submitReorder(card, placement.position);
  });

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("blur", function () {
      if (queueDrag || queuePress) cleanupQueueDrag();
    });
  }

  function initQueueSorting(root) {
    cleanupQueueDrag();
    each(root.querySelectorAll("[data-pipeline-queue-grip]"), function (grip) {
      grip.removeAttribute("hidden");
    });
    each(root.querySelectorAll("[data-pipeline-queue-item]"), function (card) {
      card.setAttribute("draggable", "true");
      each(card.querySelectorAll("a, img, button, input, select, textarea"), function (element) {
        if (element.hasAttribute && element.hasAttribute("data-pipeline-queue-grip")) return;
        element.setAttribute("draggable", "false");
      });
    });
  }

  // --- collapsible Plan groups ---------------------------------
  // Each group header carries a real button: Enter, Space and touch
  // toggle the group. The folded state lives on the group and is never
  // rewritten by filters, so a filter that reveals matching lines does
  // not lose where the reader folded the group. A save swap restores
  // the same folded state by the group's stable key.
  function syncGroupToggle(group) {
    if (!group) return;
    var toggle = group.querySelector("[data-pipeline-group-toggle]");
    if (!toggle) return;
    var collapsed = group.getAttribute("data-pipeline-group-collapsed") === "1";
    var revealed = group.getAttribute("data-pipeline-group-filter-open") === "1";
    var hiddenLines = collapsed && !revealed;
    toggle.setAttribute("aria-expanded", hiddenLines ? "false" : "true");
    var nameNode = group.querySelector(".pipeline-group-name");
    var name = nameNode && nameNode.textContent ? String(nameNode.textContent).trim() : "";
    if (name) toggle.setAttribute("title", (hiddenLines ? "Expand " : "Collapse ") + name);
  }

  function setGroupCollapsed(group, collapsed) {
    if (!group) return;
    if (collapsed) group.setAttribute("data-pipeline-group-collapsed", "1");
    else group.removeAttribute("data-pipeline-group-collapsed");
    syncGroupToggle(group);
  }

  function wireGroupToggles(root) {
    each(root.querySelectorAll("[data-pipeline-group-toggle]"), function (toggle) {
      if (toggle.getAttribute(BOUND)) return;
      var group = toggle.closest("[data-pipeline-group]");
      if (!group) return;
      toggle.setAttribute(BOUND, "1");
      syncGroupToggle(group);
      toggle.addEventListener("click", function (event) {
        if (event && event.preventDefault) event.preventDefault();
        var collapsed = group.getAttribute("data-pipeline-group-collapsed") === "1";
        var revealed = group.getAttribute("data-pipeline-group-filter-open") === "1";
        var hiddenLines = collapsed && !revealed;
        group.removeAttribute("data-pipeline-group-filter-open");
        setGroupCollapsed(group, !hiddenLines);
      });
    });
  }

  function groupCollapseState(root) {
    var state = {};
    each(root.querySelectorAll("[data-pipeline-group]"), function (group) {
      var key = group.getAttribute("data-pipeline-group-key") || group.id || "";
      if (!key) return;
      state[key] = group.getAttribute("data-pipeline-group-collapsed") === "1";
    });
    return state;
  }

  function restoreGroupCollapsed(root, state) {
    if (!root) return;
    each(root.querySelectorAll("[data-pipeline-group]"), function (group) {
      var key = group.getAttribute("data-pipeline-group-key") || group.id || "";
      if (!Object.prototype.hasOwnProperty.call(state, key)) return;
      if (state[key]) group.setAttribute("data-pipeline-group-collapsed", "1");
      else group.removeAttribute("data-pipeline-group-collapsed");
      syncGroupToggle(group);
    });
  }

  // --- target cards -------------------------------------------
  function rowsOf(container) {
    return Array.prototype.filter.call(container.querySelectorAll("[data-pipeline-target]"), function (row) {
      return !row.hidden;
    });
  }

  function refreshMoves(container) {
    var rows = rowsOf(container);
    rows.forEach(function (row, index) {
      var up = row.querySelector('[data-pipeline-move="up"]');
      var down = row.querySelector('[data-pipeline-move="down"]');
      if (up) up.disabled = index === 0;
      if (down) down.disabled = index === rows.length - 1;
    });
  }

  function updateEmpty(container) {
    var message = container.parentNode.querySelector("[data-pipeline-empty]");
    if (!message) return;
    message.hidden = rowsOf(container).some(function (row) {
      return !!row.querySelector('[name="product_id"]').value;
    });
  }

  // applyKind keeps the card honest about what a recipe kind may set:
  // only a blueprint takes material and time efficiency, and a formula
  // posts blanks so the copied default stands.
  function applyKind(row, kind) {
    var fixed = kind !== "blueprint";
    var noSite = kind === "planetary";
    row.setAttribute("data-target-kind", kind);
    each(row.querySelectorAll("[data-target-efficiency]"), function (label) { label.hidden = fixed; });
    var note = row.querySelector("[data-target-fixed]");
    if (note) note.hidden = !fixed;
    var site = row.querySelector('[name="target_facility"]');
    if (site && site.parentNode) site.parentNode.hidden = noSite;
    var noSiteNote = row.querySelector("[data-target-nofacility]");
    if (noSiteNote) noSiteNote.hidden = !noSite;
    ["target_me", "target_te"].forEach(function (name) {
      var input = row.querySelector('[name="' + name + '"]');
      if (!input) return;
      if (fixed) input.value = "";
      input.readOnly = fixed;
    });
  }

  // Invention controls only appear for a recipe that can be invented.
  function applyInventable(row, inventable) {
    row.setAttribute("data-target-inventable", String(!!inventable));
    applyTargetScience(row);
  }

  // --- science ------------------------------------------------
  // A card's science mode decides whether anything is invented at all:
  // Automatic, Invent and Copy plan science, while Existing copies skip
  // it. Skipping is not the same as choosing No decryptor: the mode
  // hides the decryptor and origin but keeps what was chosen, so
  // switching back restores it, and the note says which of the two is
  // in force. Nothing here saves: these are choices for the card's own
  // Save changes, like every other field on it.
  function chosenCanCopy(select) {
    if (!select) return null;
    var options = select.querySelectorAll("option");
    for (var i = 0; i < options.length; i++) {
      if (options[i].value !== select.value) continue;
      var flag = options[i].getAttribute("data-can-copy");
      if (flag === "true") return true;
      if (flag === "false") return false;
      return null;
    }
    return null;
  }

  // Copy needs a source original that can be copied; an origin that
  // cannot is offered, but the option says so rather than pretending.
  function gateCopyOption(select, canCopy) {
    if (!select) return;
    each(select.querySelectorAll("option"), function (option) {
      if (option.value === "copy") option.disabled = canCopy === false;
    });
  }

  function setNote(note, text) {
    if (!note) return;
    note.textContent = text || "";
    note.hidden = !text;
  }

  function scienceText(mode, canCopy) {
    if (mode === "existing") {
      return "Invention is skipped: the copies you already have are used. The decryptor and origin you chose are kept and used again if you switch back.";
    }
    if (mode === "copy" && canCopy === false) {
      return "This origin cannot be copied. Pick Copy only with an origin that can, or use Invent.";
    }
    if (mode === "copy" && canCopy === null) {
      return "Whether this origin can be copied is not confirmed here; the plan says so when it is not.";
    }
    if (mode === "copy") {
      return "The source original is copied first, and each copy is then invented.";
    }
    if (mode === "invent") {
      return "Every attempt uses the input BPC runs or the relic; nothing is copied first.";
    }
    return "Automatic invents when exactly one origin applies. Choosing No decryptor still invents.";
  }

  // Only an origin that actually offers more than one source, or a saved
  // explicit origin, needs a choice on the compact card. The select still
  // stays in the form when hidden, so its value is never discarded.
  function originNeedsChoice(select) {
    if (!select) return false;
    if (select.value !== "") return true;
    var choices = 0;
    each(select.querySelectorAll("option"), function (option) {
      if (!option.disabled) choices++;
    });
    return choices > 2;
  }

  function applyTargetScience(row) {
    if (!row || !row.querySelector) return;
    var inventable = row.getAttribute("data-target-inventable") === "true";
    var unknown = row.getAttribute("data-target-science-unknown") === "true";
    var mode = fieldValue(row, "target_science_mode");
    var inventing = mode !== "existing";
    var decryptor = row.querySelector("[data-target-decryptor]");
    var origin = row.querySelector("[data-target-origin]");
    var science = row.querySelector("[data-target-science]");
    var originSelect = row.querySelector('[name="target_origin"]');
    var originNeeded = inventable && originNeedsChoice(originSelect);
    var scienceNeeded = inventable && (mode !== "" || originNeeded);
    if (origin) origin.hidden = !inventable || !inventing || !originNeeded;
    if (science) science.hidden = !inventable || !scienceNeeded;
    if (decryptor) decryptor.hidden = !inventable || !inventing;
    var canCopy = chosenCanCopy(originSelect);
    gateCopyOption(row.querySelector('[name="target_science_mode"]'), canCopy);
    var noteText = "";
    if (unknown) {
      noteText = "Invention options for this recipe are not known yet; they load when the job is saved.";
    } else if (inventable && mode !== "") {
      noteText = scienceText(mode, canCopy);
    }
    setNote(row.querySelector("[data-target-science-note]"), noteText);
    var context = row.querySelector("[data-pipeline-card-science]");
    if (context) {
      context.hidden = !unknown && (!inventable || !(originNeeded || scienceNeeded || !!noteText));
    }
  }

  // An override carries the same choice for one step. It is a draft
  // like the override's other fields: nothing is saved until the
  // reader presses Save override.
  function applyOverrideScience(form) {
    if (!form || !form.querySelector) return;
    var inventable = form.getAttribute("data-override-inventable") === "true";
    var mode = fieldValue(form, "science_mode");
    var inventing = mode !== "existing";
    var decryptor = form.querySelector("[data-override-decryptor]");
    var origin = form.querySelector("[data-override-origin]");
    if (decryptor) decryptor.hidden = !inventable || !inventing;
    if (origin) origin.hidden = !inventable || !inventing;
    var canCopy = chosenCanCopy(form.querySelector('[name="origin"]'));
    gateCopyOption(form.querySelector('[name="science_mode"]'), canCopy);
    setNote(form.querySelector("[data-override-science-note]"), inventable ? scienceText(mode, canCopy) : "");
  }

  // --- a recipe typed by hand ---------------------------------
  // A card whose recipe was typed rather than picked has no invention
  // options until the server says what that recipe is. The old
  // recipe's decryptor, origin and mode are stale the moment the recipe
  // changes, so they go at once; only an exact match on kind, product
  // and recipe from the local search fills them back in. The search
  // takes the numeric product type ID first, so that is what is asked
  // for. An answer for a recipe the reader has already moved on from is
  // dropped, and the fields they typed are never rewritten.
  function recipeOf(row) {
    return {
      product: fieldValue(row, "product_id"),
      recipe: fieldValue(row, "recipe_id"),
      kind: fieldValue(row, "recipe_kind") || "blueprint",
    };
  }

  function clearScienceChoices(row) {
    ["target_decryptor", "target_origin", "target_science_mode"].forEach(function (name) {
      var select = row.querySelector('[name="' + name + '"]');
      if (select) select.value = "";
    });
  }

  function setOrigins(row, origins) {
    var select = row.querySelector('[name="target_origin"]');
    if (!select) return;
    select.replaceChildren();
    var copied = document.createElement("option");
    copied.value = "";
    copied.textContent = "Copied default";
    select.appendChild(copied);
    (origins || []).forEach(function (origin) {
      var option = document.createElement("option");
      option.value = String(origin.ID);
      option.textContent = origin.Name;
      if (origin.CanCopy !== undefined && origin.CanCopy !== null) {
        option.setAttribute("data-can-copy", String(origin.CanCopy));
      }
      select.appendChild(option);
    });
    select.value = "";
  }

  function markScienceUnknown(row) {
    row.setAttribute("data-target-science-unknown", "true");
    applyInventable(row, false);
    clearScienceChoices(row);
    applyTargetScience(row);
  }

  function applyRecipeMatch(row, match) {
    if (match) row.removeAttribute("data-target-science-unknown");
    applyInventable(row, !!(match && match.Inventable));
    setOrigins(row, match ? match.Origins : []);
    if (!match || !match.Inventable) clearScienceChoices(row);
    applyTargetScience(row);
  }

  function exactMatch(matches, wanted) {
    for (var i = 0; i < (matches || []).length; i++) {
      var match = matches[i];
      if (match.Kind !== wanted.kind) continue;
      if (String(match.ProductID) !== wanted.product) continue;
      if (String(match.RecipeID) !== wanted.recipe) continue;
      return match;
    }
    return null;
  }

  // An answer already rendered on the page is the same local data and
  // costs no request.
  function matchOnPage(wanted) {
    var found = null;
    each(document.querySelectorAll("[data-pipeline-pick]"), function (pick) {
      if (found) return;
      if (String(pick.dataset.recipe) !== wanted.recipe || pick.dataset.kind !== wanted.kind) return;
      if (String(pick.dataset.product) !== wanted.product) return;
      found = {
        ProductID: pick.dataset.product,
        RecipeID: pick.dataset.recipe,
        Kind: pick.dataset.kind,
        Inventable: pick.dataset.inventable === "true",
        Origins: pickOrigins(pick),
      };
    });
    return found;
  }

  function lookupRecipe(row) {
    var wanted = recipeOf(row);
    row.lookupToken = (row.lookupToken || 0) + 1;
    var mine = row.lookupToken;
    // Without both numbers there is nothing to ask about, and nothing
    // that could be an exact answer.
    if (!wanted.recipe || !wanted.product) {
      markScienceUnknown(row);
      return;
    }
    // Only a blueprint can be invented, so a formula or a schematic
    // needs no answer at all.
    if (wanted.kind !== "blueprint") {
      applyRecipeMatch(row, { Inventable: false, Origins: [] });
      return;
    }
    var local = matchOnPage(wanted);
    if (local) {
      applyRecipeMatch(row, local);
      return;
    }
    markScienceUnknown(row);
    var job = fieldValue(row.closest("form"), "job_id");
    fetch("/industry/pipelines/search?q=" + encodeURIComponent(wanted.product) +
      (job ? "&job=" + encodeURIComponent(job) : ""), { headers: { "Accept": "application/json" } })
      .then(function (response) {
        if (!response.ok) throw new Error("lookup failed");
        return response.json();
      })
      .then(function (matches) {
        if (mine !== row.lookupToken || !row.parentNode) return;
        var now = recipeOf(row);
        if (now.recipe !== wanted.recipe || now.kind !== wanted.kind || now.product !== wanted.product) return;
        var match = exactMatch(matches, wanted);
        if (match) applyRecipeMatch(row, match);
      })
      .catch(function () {
        if (mine === row.lookupToken && row.parentNode) markScienceUnknown(row);
      });
  }

  // A science row's link points at whatever sets it. The step key
  // decides: a target step goes to that target's own card, so two
  // targets of the same product never share a link, and an intermediate
  // goes to the override for that step rather than to an unrelated card
  // in the editor. From the Plan, where no override is on screen, it
  // goes to that step in the Breakdown.
  function breakdownURL(stepKey) {
    try {
      var url = new URL(location.href);
      if (url.origin !== location.origin) return location.href;
      url.searchParams.set("view", "breakdown");
      url.hash = stepKey ? "pipeline-step-key-" + stepKey : "";
      return url.href;
    } catch (error) {
      return location.href;
    }
  }

  function initScienceLinks(root) {
    each(root.querySelectorAll("[data-science-edit]"), function (link) {
      var stepKey = link.getAttribute("data-step-key") || "";
      if (stepKey.indexOf("target:") === 0) {
        var wanted = "pipeline-target-" + stepKey.slice("target:".length);
        var card = null;
        each(document.querySelectorAll("[data-pipeline-target], [data-pipeline-card]"), function (row) {
          if (!card && row.id === wanted) card = row;
        });
        if (card) link.setAttribute("href", "#" + card.id);
        return;
      }
      var override = null;
      each(document.querySelectorAll("[data-override-step]"), function (form) {
        if (!override && form.id && form.getAttribute("data-override-step") === stepKey) override = form;
      });
      if (override) {
        link.setAttribute("href", "#" + override.id);
        return;
      }
      link.setAttribute("href", breakdownURL(stepKey));
    });
  }

  function initScience(root) {
    each(root.querySelectorAll(".pipeline-override"), applyOverrideScience);
    initScienceLinks(root);
  }

  function clearRow(row) {
    ["product_id", "recipe_id", "target_id", "target_me", "target_te"].forEach(function (name) {
      var input = row.querySelector('[name="' + name + '"]');
      if (input) input.value = "";
    });
    row.querySelector('[name="recipe_kind"]').value = "blueprint";
    applyInventable(row, false);
    row.querySelector('[name="runs"]').value = "1";
    row.querySelector('[name="lines"]').value = "1";
    ["target_facility", "target_decryptor", "target_origin", "target_science_mode"].forEach(function (name) {
      var select = row.querySelector('[name="' + name + '"]');
      if (select) select.value = "";
    });
    // A cloned card is a new target: it must not answer to the saved
    // card's identity or be found as the product it used to hold.
    row.removeAttribute("id");
    row.removeAttribute("data-target-product");
    row.removeAttribute("data-target-recipe");
    row.removeAttribute("data-target-science-unknown");
    row.lookupToken = 0;
    applyKind(row, "blueprint");
    row.querySelector("[data-target-decryptor]").hidden = true;
    applyTargetScience(row);
    var summary = row.querySelector("[data-target-invention-summary]");
    if (summary) summary.remove();
    row.querySelector("[data-target-name]").textContent = "Product";
    row.querySelector("[data-target-icon]").hidden = true;
  }

  function blankRow(container) {
    return Array.prototype.find.call(container.querySelectorAll("[data-pipeline-target]"), function (row) {
      return !row.querySelector('[name="product_id"]').value && !row.querySelector('[name="recipe_id"]').value;
    });
  }

  // A cloned card is a new target, never a copy of a saved one, or
  // the save would move the original.
  function addRow(container) {
    var first = container.querySelector("[data-pipeline-target]");
    if (!first || container.children.length >= 100) return null;
    var row = first.cloneNode(true);
    clearRow(row);
    container.appendChild(row);
    row.hidden = false;
    return row;
  }

  function initTargets(root) {
    var containers = [];
    if (root && root.matches && root.matches("[data-pipeline-targets]")) containers.push(root);
    each(root.querySelectorAll("[data-pipeline-targets]"), function (container) {
      if (containers.indexOf(container) < 0) containers.push(container);
    });
    each(containers, function (container) {
      if (container.getAttribute(BOUND)) return;
      container.setAttribute(BOUND, "1");
      each(container.querySelectorAll("[data-pipeline-target]"), function (row) {
        if (!row.querySelector('[name="product_id"]').value && !row.querySelector('[name="recipe_id"]').value) row.hidden = true;
        applyKind(row, row.querySelector('[name="recipe_kind"]').value || "blueprint");
        applyInventable(row, row.getAttribute("data-target-inventable") === "true");
        applyTargetScience(row);
      });
      each(container.querySelectorAll("[data-pipeline-moves]"), function (moves) { moves.hidden = false; });
      refreshMoves(container);
      updateEmpty(container);
    });
  }

  // --- target product cards -----------------------------------
  // The selected job's compact cards edit runs and lines and save the
  // whole target list through the existing update action. Each card
  // carries hidden recipe and advanced settings, so after any other
  // save the card panel is refreshed from the answer while the
  // reader's unsaved runs/lines drafts and job note are kept. That
  // refresh is what stops a later card save from posting an old site
  // or decryptor over the newer one.
  function formatCardCount(n) {
    return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  }

  function cardFigures(card) {
    var runsInput = card.querySelector('[name="runs"]');
    var linesInput = card.querySelector('[name="lines"]');
    var runs = Number(fieldValue(card, "runs"));
    var lines = Number(fieldValue(card, "lines"));
    var valid = isFinite(runs) && isFinite(lines) && runs > 0 && lines > 0 &&
      Math.floor(runs) === runs && Math.floor(lines) === lines;
    var result = { valid: valid, runs: runs, lines: lines, total: 0, split: "", remainder: 0, unchanged: false };
    if (!valid) return result;
    var savedRuns = Number(serverValue(runsInput));
    var savedLines = Number(serverValue(linesInput));
    var remainder = Number(card.getAttribute("data-pipeline-card-remainder")) || 0;
    if (!isFinite(remainder) || remainder < 0 || remainder >= runs) remainder = 0;
    result.remainder = remainder;
    // The server keeps a shorter final line only while runs and lines
    // stay exactly as rendered. Editing either is an explicit new split,
    // which the card says before it is saved.
    result.unchanged = savedRuns === runs && savedLines === lines;
    if (remainder > 0 && result.unchanged) {
      var full = lines - 1;
      var base = full > 0 ? runs * full : 0;
      result.total = base + remainder;
      result.split = full > 0 ? full + " × " + runs + " + " + remainder : String(remainder);
    } else {
      result.total = runs * lines;
      result.split = lines + " × " + runs;
    }
    if (!isFinite(result.total) || result.total > 9007199254740991) {
      result.valid = false;
      result.total = 0;
    }
    return result;
  }

  function syncCardTotal(card) {
    var total = card.querySelector("[data-pipeline-card-total]");
    if (total) {
      var figures = cardFigures(card);
      total.textContent = figures.valid && figures.total > 0 ? "(x" + formatCardCount(figures.total) + ")" : "(—)";
    }
    var split = card.querySelector("[data-pipeline-card-split]");
    if (!split) return;
    var current = cardFigures(card);
    var text = split.querySelector("[data-pipeline-card-split-text]");
    var note = split.querySelector("[data-pipeline-card-split-note]");
    if (!current.valid) {
      if (text) text.textContent = "Enter whole runs and lines";
      if (note) note.textContent = "";
      split.classList.remove("is-changed");
      return;
    }
    if (current.remainder > 0 && current.unchanged) {
      if (text) text.textContent = "Split " + current.split + " · " + formatCardCount(current.total) + " total";
      if (note) note.textContent = "Changing runs or lines evens this split.";
      split.classList.remove("is-changed");
    } else {
      if (text) text.textContent = "Even split " + current.split + " · " + formatCardCount(current.total) + " total";
      if (note) note.textContent = current.remainder > 0 ? "Unsaved change: saving clears the remainder split." : "";
      split.classList.add("is-changed");
    }
  }

  function optionText(select) {
    var text = "";
    each(select.querySelectorAll("option"), function (option) {
      if (option.value === select.value) text = option.textContent || option.value;
    });
    return text || select.value || "";
  }

  function setElementHidden(element, hidden) {
    if (!element) return;
    if (hidden) element.setAttribute("hidden", "");
    else element.removeAttribute("hidden");
    element.hidden = !!hidden;
  }

  function syncCardMenuIcon(menu) {
    if (!menu) return;
    var type = menu.getAttribute("data-pipeline-card-menu");
    if (type !== "site" && type !== "decryptor") return;
    var select = menu.querySelector("[data-pipeline-card-menu-select]");
    var img = menu.querySelector("[data-pipeline-card-menu-img]");
    var fallback = menu.querySelector("[data-pipeline-card-menu-fallback]");
    if (!select || !img || !fallback) return;
    var id = "";
    if (type === "site") {
      if (select.value === "" || select.value === "0") {
        // Copied default and Automatic both show the resolved site the
        // server computed for this target.
        id = select.getAttribute("data-copied-icon") || "";
      } else {
        // Each saved site option carries its own structure type. When
        // an option has no hull metadata, fall back to the generic site
        // icon rather than leaving the previous site's icon in place.
        var chosen = null;
        each(select.querySelectorAll("option"), function (option) {
          if (option.value === select.value) chosen = option;
        });
        id = chosen ? (chosen.getAttribute("data-hull-id") || "") : "";
      }
    } else {
      var copied = select.getAttribute("data-copied-icon") || "";
      id = select.value === "" ? copied : (select.value === "0" ? "" : select.value);
    }
    if (/^[1-9][0-9]*$/.test(String(id || ""))) {
      img.setAttribute("src", "https://images.evetech.net/types/" + encodeURIComponent(String(id)) + "/icon?size=32");
      setElementHidden(img, false);
      setElementHidden(fallback, true);
    } else {
      setElementHidden(img, true);
      setElementHidden(fallback, false);
    }
  }

  function selectedCardMenuOption(select) {
    var chosen = null;
    each(select.querySelectorAll("option"), function (option) {
      if (option.value === select.value) chosen = option;
    });
    return chosen;
  }

  function cardMenuSelectionText(select) {
    var text = optionText(select);
    var initial = select.getAttribute("data-initial-value");
    var resolved = select.getAttribute("data-resolved-name") || "";
    // The server resolved name belongs only to the selection the page
    // rendered: Copied default and Automatic can share one hull with
    // several sites. An unsaved switch to another option is never given
    // a guessed resolved name.
    if (initial !== null && select.value === initial && resolved &&
      resolved !== "No site applies" && resolved !== "No decryptor" &&
      (text === "Copied default" || text === "Automatic")) {
      return text + " · " + resolved;
    }
    return text;
  }

  // Icon hovers name the concise resolved structure/decryptor and its own
  // server-resolved bonuses. Pending changes use only the chosen option's
  // supplied tooltip, never another facility's numbers.
  function cardMenuTooltip(select) {
    var text = cardMenuSelectionText(select);
    var initial = select.getAttribute("data-initial-value");
    var resolved = select.getAttribute("data-resolved-name") || "";
    var resolvedTooltip = select.getAttribute("data-resolved-tooltip") || "";
    var defaultSelection = text === "Copied default" || text === "Automatic" || text === "No decryptor";
    var inheritedSelection = text.indexOf("Copied default · ") === 0 || text.indexOf("Automatic · ") === 0;
    if (initial !== null && select.value === initial && resolved && (defaultSelection || inheritedSelection)) {
      if (resolvedTooltip) return resolvedTooltip;
      return resolved;
    }
    var chosen = selectedCardMenuOption(select);
    var optionTip = chosen ? chosen.getAttribute("data-tooltip") : "";
    if (optionTip) return optionTip;
    return text;
  }

  function syncCardMenu(menu) {
    if (!menu) return;
    var select = menu.querySelector("[data-pipeline-card-menu-select]");
    if (!select) return;
    var text = cardMenuSelectionText(select);
    var tooltip = cardMenuTooltip(select);
    menu.setAttribute("title", tooltip);
    select.setAttribute("title", tooltip);
    var base = select.getAttribute("data-pipeline-card-menu-label") || "";
    if (base) select.setAttribute("aria-label", base + ": " + text);
    syncCardMenuIcon(menu);
  }

  function refreshCards(container) {
    if (!container) return;
    var cards = container.querySelectorAll("[data-pipeline-card]");
    var single = cards.length <= 1;
    each(cards, function (card) {
      syncCardTotal(card);
      each(card.querySelectorAll("[data-pipeline-card-menu]"), syncCardMenu);
      each(card.querySelectorAll("[data-pipeline-card-remove]"), function (button) {
        button.disabled = single;
        if (single) button.setAttribute("aria-disabled", "true");
        else button.removeAttribute("aria-disabled");
      });
    });
  }

  function setCardsStatus(surface, text, tone) {
    if (!surface) return;
    var status = surface.querySelector("[data-pipeline-cards-status]");
    if (!status) return;
    status.textContent = text || "";
    status.className = "pipeline-cards-status" + (tone ? " " + tone : "");
  }

  function cardKey(card) {
    var id = card.getAttribute("data-pipeline-card-id") || "";
    if (id) return "id:" + id;
    return "new:" + fieldValue(card, "product_id") + ":" + fieldValue(card, "recipe_kind") + ":" + fieldValue(card, "recipe_id");
  }

  // cardDrafts holds every card field and job-setting the reader changed
  // and has not saved, keyed by target identity and field name. Selects
  // (site, decryptor, origin, science mode) are drafts too.
  function cardDrafts() {
    var kept = {};
    var form = document.querySelector("[data-pipeline-cards-form]");
    if (!form) return kept;
    each(form.querySelectorAll("[data-pipeline-card]"), function (card) {
      var key = cardKey(card);
      each(card.querySelectorAll("input, select, textarea"), function (field) {
        if (!field.name || field.type === "hidden" || field.disabled) return;
        if (field.value === serverValue(field)) return;
        kept[key + "|" + field.name] = field.value;
      });
    });
    var settings = form.querySelector("[data-pipeline-job-settings]");
    if (settings) {
      each(settings.querySelectorAll("input, select"), function (field) {
        if (!field.name || field.disabled) return;
        if (field.value === serverValue(field)) return;
        kept["job|" + field.name] = field.value;
      });
    }
    return kept;
  }

  function applyCardDrafts(kept) {
    if (!kept) return;
    var form = document.querySelector("[data-pipeline-cards-form]");
    if (!form) return;
    each(form.querySelectorAll("[data-pipeline-card]"), function (card) {
      var key = cardKey(card);
      var changed = false;
      each(card.querySelectorAll("input, select, textarea"), function (field) {
        if (!field.name || field.type === "hidden" || field.disabled) return;
        var draftKey = key + "|" + field.name;
        if (Object.prototype.hasOwnProperty.call(kept, draftKey)) {
          field.value = kept[draftKey];
          changed = true;
        }
      });
      if (changed) {
        initCard(card);
        syncCardTotal(card);
        each(card.querySelectorAll("[data-pipeline-card-menu]"), syncCardMenu);
      }
    });
    var settings = form.querySelector("[data-pipeline-job-settings]");
    if (settings) {
      each(settings.querySelectorAll("input, select"), function (field) {
        if (!field.name || field.disabled) return;
        var draftKey = "job|" + field.name;
        if (Object.prototype.hasOwnProperty.call(kept, draftKey)) field.value = kept[draftKey];
      });
    }
  }

  function refreshCardPanel(doc, preserveDrafts) {
    adopt("[data-pipeline-job-header]", doc);
    var kept = preserveDrafts ? cardDrafts() : null;
    adopt("[data-pipeline-cards-panel]", doc);
    if (preserveDrafts) applyCardDrafts(kept);
  }

  // A Plan popup or another AJAX save can change a target's runs, lines
  // or efficiency. The bottom editor must follow those server values and
  // their defaults, or a later Settings -> Save changes would post the
  // old numbers with the new revision and silently reverse the popup.
  // Only fields the reader has not edited follow the answer; every
  // other editor draft is left as the reader typed it.
  function setSyncedField(current, freshField) {
    if (current.tagName === "SELECT") {
      var wanted = freshField.value;
      var found = false;
      each(current.querySelectorAll("option"), function (option) {
        if (option.value === wanted) {
          found = true;
          option.setAttribute("selected", "");
        } else {
          option.removeAttribute("selected");
        }
      });
      if (found) current.value = wanted;
      return;
    }
    current.value = freshField.value;
    current.setAttribute("value", freshField.value);
  }

  function syncEditorTargets(doc) {
    var freshContainer = doc.querySelector("[data-pipeline-targets]");
    var currentContainer = document.querySelector("[data-pipeline-targets]");
    if (!freshContainer || !currentContainer) return;
    var freshRows = {};
    each(freshContainer.querySelectorAll("[data-pipeline-target]"), function (row) {
      var key = row.getAttribute("id") || fieldValue(row, "target_id");
      if (key) freshRows[key] = row;
    });
    each(currentContainer.querySelectorAll("[data-pipeline-target]"), function (row) {
      var key = row.getAttribute("id") || fieldValue(row, "target_id");
      var fresh = key ? freshRows[key] : null;
      if (!fresh) return;
      each(fresh.querySelectorAll("input, select, textarea"), function (freshField) {
        if (!freshField.name || freshField.type === "hidden" || freshField.disabled) return;
        var current = row.querySelector('[name="' + freshField.name + '"]');
        if (!current || current.disabled || current.type === "hidden") return;
        var oldServer = serverValue(current);
        var newServer = serverValue(freshField);
        if (oldServer === newServer) return;
        if (current.value !== oldServer) return;
        setSyncedField(current, freshField);
      });
    });
  }

  function focusCardRuns(product) {
    var container = document.querySelector("[data-pipeline-cards]");
    if (!container) return;
    var found = null;
    each(container.querySelectorAll("[data-pipeline-card]"), function (card) {
      if (card.getAttribute("data-pipeline-card-product") === String(product)) found = card;
    });
    if (!found || !found.querySelector('[name="runs"]')) return;
    found.querySelector('[name="runs"]').focus();
  }

  function focusCardSave() {
    var button = document.querySelector("[data-pipeline-cards-save]");
    if (button && !button.disabled && button.focus) button.focus();
  }

  function cardKindLabel(kind) {
    if (kind === "blueprint") return "Blueprint";
    if (kind === "reaction") return "Reaction";
    if (kind === "planetary") return "Planetary";
    return kind || "Recipe";
  }

  function wireCardSearch(form) {
    if (!form || form.getAttribute(BOUND)) return;
    var input = form.querySelector('[name="q"]');
    var results = form.querySelector("[data-pipeline-card-results]");
    if (!input || !results) return;
    form.setAttribute(BOUND, "1");
    var sequence = 0;
    var reset = function () {
      sequence++;
      results.replaceChildren();
      results.hidden = true;
    };
    input.addEventListener("input", function () {
      if (input.value.trim().length < 2) reset();
    });
    form.addEventListener("submit", function (event) {
      if (event && event.preventDefault) event.preventDefault();
      var query = input.value.trim();
      if (query.length < 2 || query.length > 120) {
        reset();
        return;
      }
      var mine = ++sequence;
      var job = fieldValue(form, "job");
      results.hidden = false;
      results.textContent = "Searching…";
      fetch("/industry/pipelines/search?q=" + encodeURIComponent(query) +
        (job ? "&job=" + encodeURIComponent(job) : ""), { headers: { "Accept": "application/json" } })
        .then(function (response) {
          if (!response.ok) throw new Error("search failed");
          return response.json();
        })
        .then(function (matches) {
          if (mine !== sequence) return;
          results.replaceChildren();
          if (!matches || !matches.length) {
            results.textContent = "No matching recipes found.";
            return;
          }
          matches.forEach(function (match) {
            var row = document.createElement("div");
            var label = document.createElement("span");
            var name = document.createElement("strong");
            var detail = document.createElement("small");
            var button = document.createElement("button");
            name.textContent = match.Name;
            detail.textContent = cardKindLabel(match.Kind);
            label.append(name, detail);
            button.type = "button";
            button.className = "btn btn-quiet";
            button.textContent = "Add";
            button.setAttribute("aria-label", "Add " + match.Name);
            button.dataset.pipelineCardPick = "";
            button.dataset.product = String(match.ProductID);
            button.dataset.kind = match.Kind;
            button.dataset.recipe = String(match.RecipeID);
            button.dataset.name = match.Name;
            row.append(label, button);
            results.appendChild(row);
          });
        })
        .catch(function () {
          if (mine === sequence) results.textContent = "Could not search recipes. Try again.";
        });
    });
  }

  function initCard(card) {
    applyKind(card, fieldValue(card, "recipe_kind") || "blueprint");
    applyInventable(card, card.getAttribute("data-target-inventable") === "true");
    applyTargetScience(card);
  }

  function initCards(root) {
    var containers = [];
    if (root && root.matches && root.matches("[data-pipeline-cards]")) containers.push(root);
    each(root.querySelectorAll("[data-pipeline-cards]"), function (container) {
      if (containers.indexOf(container) < 0) containers.push(container);
    });
    each(containers, function (container) {
      each(container.querySelectorAll("[data-pipeline-card]"), initCard);
      refreshCards(container);
    });
    each(root.querySelectorAll("[data-pipeline-card-search]"), wireCardSearch);
  }

  function addCard(pick) {
    var panel = pick.closest ? pick.closest("[data-pipeline-cards-panel]") : null;
    var form = panel ? panel.querySelector("[data-pipeline-cards-form]") : null;
    if (!form) return;
    var pairs = [
      ["target_id", ""], ["product_id", pick.dataset.product], ["recipe_kind", pick.dataset.kind],
      ["recipe_id", pick.dataset.recipe], ["runs", "1"], ["lines", "1"],
      ["target_me", ""], ["target_te", ""], ["target_facility", ""], ["target_decryptor", ""],
      ["target_origin", ""], ["target_science_mode", ""],
    ];
    var queued = save(form, {
      control: pick, action: "update", extraFields: pairs, savedMessage: "Target added.",
      afterSave: function () { focusCardRuns(pick.dataset.product); },
    });
    if (!queued) setCardsStatus(panel, "Another save is in progress. Try again.", "is-error");
  }

  function restoreCard(container, card, next) {
    if (!card) return;
    if (next && next.parentNode === container) container.insertBefore(card, next);
    else container.appendChild(card);
  }

  function removeCard(button) {
    var card = button.closest("[data-pipeline-card]");
    var container = button.closest("[data-pipeline-cards]");
    var panel = button.closest("[data-pipeline-cards-panel]");
    var form = panel ? panel.querySelector("[data-pipeline-cards-form]") : null;
    if (!card || !container || !form) return;
    var cards = Array.prototype.slice.call(container.children);
    if (cards.length <= 1) {
      setCardsStatus(panel, "A job needs at least one target.", "is-error");
      return;
    }
    var at = cards.indexOf(card);
    var next = at >= 0 ? cards[at + 1] || null : null;
    card.remove();
    refreshCards(container);
    var queued = save(form, {
      control: button, action: "update", savedMessage: "Target removed.",
      afterSave: function () { focusCardSave(); },
      onError: function () { restoreCard(container, card, next); refreshCards(container); },
    });
    if (!queued) {
      restoreCard(container, card, next);
      refreshCards(container);
      setCardsStatus(panel, "Another save is in progress. Try again.", "is-error");
    }
  }

  function moveRow(container, row, direction, button) {
    var rows = rowsOf(container);
    var index = rows.indexOf(row);
    var next = index + direction;
    if (index < 0 || next < 0 || next >= rows.length) return;
    if (direction < 0) container.insertBefore(row, rows[next]);
    else container.insertBefore(rows[next], row);
    refreshMoves(container);
    // Moving a card takes the focus with it, and the button pressed
    // is disabled once the card reaches its end: hand the focus to
    // the control on that card that still works.
    var focus = button;
    if (focus && focus.disabled) focus = row.querySelector(direction < 0 ? '[data-pipeline-move="down"]' : '[data-pipeline-move="up"]');
    if (focus && focus.disabled) focus = row.querySelector("[data-pipeline-remove]");
    if (focus && focus.focus) focus.focus();
  }

  // --- drafts, keys and focus ----------------------------------
  // A save swaps the whole panel in, so a field the reader typed into
  // and has not saved would be thrown away with the old rows. Drafts
  // are held for one save only, from the panel on screen at that
  // moment, and are keyed by the field's own stable identity, never by
  // row position: nothing outlives the panel it was typed in.
  // A panel swap re-renders every disclosure open: what the reader
  // folded or unfolded is restored by its stable key.
  function disclosureState(root) {
    var state = {};
    each(root.querySelectorAll("[data-pipeline-disclosure]"), function (item) {
      state[item.getAttribute("data-pipeline-disclosure")] = !!item.open;
    });
    each(root.querySelectorAll("[data-pipeline-source-toggle]"), function (button) {
      var key = button.getAttribute("aria-controls") || "";
      if (key) state["source-toggle:" + key] = button.getAttribute("aria-expanded") === "true";
    });
    return state;
  }

  function restoreDisclosures(root, state) {
    if (!root || !state) return;
    each(root.querySelectorAll("[data-pipeline-disclosure]"), function (item) {
      var key = item.getAttribute("data-pipeline-disclosure");
      if (Object.prototype.hasOwnProperty.call(state, key)) item.open = state[key];
    });
    each(root.querySelectorAll("[data-pipeline-source-toggle]"), function (button) {
      var key = "source-toggle:" + (button.getAttribute("aria-controls") || "");
      if (!Object.prototype.hasOwnProperty.call(state, key)) return;
      setSourceToggle(button, state[key], true);
    });
  }

  function fieldValue(root, name) {
    if (!root) return "";
    var field = root.querySelector('[name="' + name + '"]');
    return field ? field.value : "";
  }

  function lineKey(form) {
    if (!form) return "";
    return ["step_key", "line_key", "signature"].map(function (name) {
      return fieldValue(form, name);
    }).join("\u241F");
  }

  function formKey(form) {
    if (!form) return "";
    if (form.matches("[data-pipeline-line]")) return lineKey(form);
    return form.getAttribute("data-pipeline-form-key") || "";
  }

  // serverValue is what the render put in the field, so a field the
  // reader has not changed is not carried over: only unsaved edits
  // are preserved.
  function serverValue(input) {
    if (!input) return "";
    if (input.tagName === "SELECT") {
      var options = input.querySelectorAll("option");
      for (var i = 0; i < options.length; i++) {
        if (options[i].hasAttribute("selected")) return options[i].value;
      }
      return options.length ? options[0].value : "";
    }
    if (typeof input.defaultValue === "string") return input.defaultValue;
    return input.getAttribute("value") || "";
  }

  function unsavedDrafts(root) {
    var kept = {};
    each(root.querySelectorAll("[data-pipeline-draft]"), function (input) {
      if (input.value === serverValue(input)) return;
      kept[input.getAttribute("data-pipeline-draft-key")] = input.value;
    });
    return kept;
  }

  function applyDrafts(root, kept) {
    each(root.querySelectorAll("[data-pipeline-draft]"), function (input) {
      var key = input.getAttribute("data-pipeline-draft-key");
      if (Object.prototype.hasOwnProperty.call(kept, key)) input.value = kept[key];
    });
  }

  // Several pickers can share one product: two targets of the same
  // product each carry a site of their own. A form key alone then does
  // not say which one was used, so the control's place among the forms
  // that share the key is noted with it.
  function formIndex(form) {
    var key = formKey(form);
    var index = 0;
    var found = -1;
    var forms = document.querySelectorAll("[data-pipeline-save]");
    for (var i = 0; i < forms.length; i++) {
      if (formKey(forms[i]) !== key) continue;
      if (forms[i] === form) { found = index; break; }
      index++;
    }
    return found;
  }

  // focusSpec notes what the reader pressed, by identity rather than
  // by node, so the control can be found again in the swapped-in
  // panel.
  function focusSpec(form, control) {
    if (!control) return null;
    return {
      form: formKey(form), index: formIndex(form), name: control.name || "", value: control.value || "",
      id: control.id || "", unnamed: !control.name, field: control.tagName !== "BUTTON",
      tipSource: form && form.pipelineTipSource ? String(form.pipelineTipSource) : "",
    };
  }

  function restoreFocus(spec) {
    if (!spec) return;
    if (spec.tipSource) {
      var anchor = null;
      each(document.querySelectorAll("[data-pipeline-plan-tip-trigger]"), function (candidate) {
        if (!anchor && candidate.getAttribute("aria-describedby") === spec.tipSource) anchor = candidate;
      });
      if (anchor && !anchor.disabled && anchor.focus) {
        anchor.focus();
        return;
      }
    }
    var matches = [];
    each(document.querySelectorAll("[data-pipeline-save]"), function (candidate) {
      if (formKey(candidate) === spec.form) matches.push(candidate);
    });
    var form = matches[spec.index] || matches[0];
    if (!form) return;
    var target = null;
    // A control the page gives a stable id (a card's field or Save
    // button) is found again by that id, since several cards share
    // the same field names.
    if (spec.id) {
      each(form.querySelectorAll('[id="' + spec.id + '"]'), function (field) {
        if (!target && field.type !== "hidden") target = field;
      });
    }
    // A choice that saves itself (a site) is not a button: the
    // control that was used is found by its own name first.
    if (!target && spec.field && spec.name) {
      each(form.querySelectorAll("select, input, textarea"), function (field) {
        if (!target && field.name === spec.name && field.type !== "hidden") target = field;
      });
    }
    if (!target) {
      each(form.querySelectorAll("button"), function (button) {
        if (target) return;
        if (spec.unnamed ? !button.name : (button.name === spec.name && button.value === spec.value)) target = button;
      });
    }
    // An action that no longer applies (a started line has no Start)
    // hands over to the action that does, so the line keeps a control.
    if (!target) {
      each(form.querySelectorAll("button"), function (button) {
        if (!target && !button.disabled) target = button;
      });
    }
    if (!target) {
      each(form.querySelectorAll("input, select, textarea"), function (field) {
        if (!target && field.type !== "hidden" && !field.disabled) target = field;
      });
    }
    if (target && !target.disabled && target.focus) target.focus();
  }

  // A panel swap rebuilds the rows under the reader: the place they
  // had scrolled to is kept, so a save never moves the page.
  function scrollPosition() {
    try { return window.scrollY || window.pageYOffset || 0; } catch (error) { return 0; }
  }

  function restoreScroll(y) {
    try {
      if (typeof window.scrollTo === "function") window.scrollTo(0, y);
    } catch (error) { /* the browser keeps its own place */ }
  }

  // setChoice moves a select to a value the server has just saved,
  // adding the option when the list on screen does not carry it. The
  // rendered selection is moved with it, so a later refused save puts
  // the control back to what was last saved rather than to what the
  // page first drew.
  function setChoice(select, value) {
    var wanted = String(value);
    var match = null;
    each(select.querySelectorAll("option"), function (option) {
      if (option.value === wanted) match = option;
      option.removeAttribute("selected");
    });
    if (!match) {
      match = document.createElement("option");
      match.value = wanted;
      match.textContent = wanted === "0" ? "Automatic" : "Saved site #" + wanted;
      select.appendChild(match);
    }
    match.setAttribute("selected", "");
    select.value = wanted;
  }

  // A placeholder (a product whose sites are mixed across its targets,
  // or whose site is no longer available) is shown, never chosen and
  // never written into another field: only Automatic and a saved
  // facility's ID are sites.
  function isSiteValue(value) {
    return /^(0|[1-9][0-9]*)$/.test(String(value));
  }

  // A site chosen in a picker is the whole job's site for that
  // product, so every field that would post a site for it has to say
  // what was saved: the override in the panel that came back, and the
  // target card in the editor, which a panel swap never touches. A
  // site the reader had typed for that product before the save is
  // dropped rather than painted back over the change just saved, so
  // nothing they later save silently reverts it.
  function applySite(site, drafts) {
    if (!isSiteValue(site.value)) return;
    each(document.querySelectorAll(".pipeline-override"), function (form) {
      if (fieldValue(form, "product_id") !== site.product) return;
      var select = form.querySelector('[name="facility"]');
      if (!select) return;
      delete drafts[select.getAttribute("data-pipeline-draft-key")];
      setChoice(select, site.value);
    });
    each(document.querySelectorAll("[data-pipeline-target]"), function (row) {
      if (fieldValue(row, "product_id") !== site.product) return;
      var select = row.querySelector('[name="target_facility"]');
      if (select) setChoice(select, site.value);
    });
    each(document.querySelectorAll("[data-pipeline-card]"), function (card) {
      if (fieldValue(card, "product_id") !== site.product) return;
      var select = card.querySelector('[name="target_facility"]');
      if (!select) return;
      var wanted = String(site.value);
      var match = null;
      each(select.querySelectorAll("option"), function (option) {
        if (option.value === wanted) match = option;
        option.removeAttribute("selected");
      });
      if (!match) {
        match = document.createElement("option");
        match.value = wanted;
        match.textContent = wanted === "0" ? "Automatic" : "Saved site";
        select.appendChild(match);
      }
      match.setAttribute("selected", "");
      select.value = wanted;
      syncCardMenu(select.closest("[data-pipeline-card-menu]"));
    });
  }

  // The queue revision is a 64-bit number, so it is compared and
  // stepped as a decimal string: never as a Number, which is lossy
  // past 2^53.
  function revisionPlusOne(text) {
    var digits = String(text === null || text === undefined ? "" : text).trim().split("");
    if (!digits.length || digits.some(function (d) { return d < "0" || d > "9"; })) return null;
    var carry = 1;
    for (var i = digits.length - 1; i >= 0 && carry; i--) {
      var n = digits[i].charCodeAt(0) - 48 + carry;
      if (n > 9) { n -= 10; carry = 1; } else { carry = 0; }
      digits[i] = String(n);
    }
    if (carry) digits.unshift("1");
    return digits.join("");
  }

  // The page to read back, named for the job it belongs to and only
  // ever same-origin: a saved ID is untrusted input.
  function jobURL(jobID) {
    try {
      var url = new URL(location.href);
      if (url.origin !== location.origin) return location.href;
      if (jobID) url.searchParams.set("job", jobID);
      url.hash = "";
      return url.href;
    } catch (error) {
      return location.href;
    }
  }

  // --- source choices, staged until Save ------------------------
  // Make/Buy and recipe edits are drafts: nothing is recalculated or
  // posted when they change. A source row is unsaved when its current
  // choice differs from the one the server rendered, so reverting every
  // control clears the warning without a request. One POST saves every
  // changed row together as repeated "choice" values.
  function recipeParts(value) {
    var text = String(value || "");
    var at = text.indexOf(":");
    if (at < 0) return { kind: text || "blueprint", id: "" };
    return { kind: text.slice(0, at), id: text.slice(at + 1) };
  }

  function sourceChoice(form) {
    var product = fieldValue(form, "product_id");
    var box = form.querySelector("[data-pipeline-make]");
    if (!box || !box.checked) return product + ":buy";
    var recipe = recipeParts(fieldValue(form, "recipe"));
    return product + ":make:" + recipe.kind + ":" + recipe.id;
  }

  function updateSourceLabel(form) {
    var box = form.querySelector("[data-pipeline-make]");
    var label = form.querySelector("[data-pipeline-make-label]");
    if (box && label) label.textContent = box.checked ? "Make" : "Buy";
  }

  function wireSource(form) {
    if (!form || form.getAttribute(BOUND)) return;
    form.setAttribute(BOUND, "1");
    form.pipelineBaseChoice = sourceChoice(form);
    updateSourceLabel(form);
  }

  function initSources(root) {
    each(root.querySelectorAll("[data-pipeline-source]"), wireSource);
    syncUnsaved();
  }

  function stagedChoices() {
    var choices = [];
    each(document.querySelectorAll("[data-pipeline-source]"), function (form) {
      if (typeof form.pipelineBaseChoice !== "string") return;
      var now = sourceChoice(form);
      if (now !== form.pipelineBaseChoice) choices.push(now);
    });
    return choices;
  }

  function hasUnsaved() {
    return stagedChoices().length > 0;
  }

  function buildUnsavedStripe() {
    var stripe = document.createElement("div");
    stripe.setAttribute("data-pipeline-unsaved", "");
    stripe.className = "pipeline-unsaved";
    stripe.setAttribute("role", "region");
    stripe.setAttribute("aria-label", "Unsaved changes");
    stripe.hidden = true;
    var text = document.createElement("span");
    text.className = "pipeline-unsaved-text";
    text.textContent = UNSAVED_TEXT;
    var button = document.createElement("button");
    button.type = "button";
    button.className = "btn btn-quiet";
    button.setAttribute("data-pipeline-unsaved-save", "");
    button.textContent = "Save";
    stripe.appendChild(text);
    stripe.appendChild(button);
    var host = document.body || document.documentElement || document;
    if (host && host.appendChild) host.appendChild(stripe);
    return stripe;
  }

  function showUnsaved(show) {
    var stripe = document.querySelector("[data-pipeline-unsaved]");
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

  function syncUnsaved() {
    var dirty = hasUnsaved();
    showUnsaved(dirty);
    return dirty;
  }

  function saveStagedChoices() {
    var choices = stagedChoices();
    if (!choices.length) {
      syncUnsaved();
      return;
    }
    var form = null;
    each(document.querySelectorAll("[data-pipeline-source]"), function (candidate) {
      if (form || typeof candidate.pipelineBaseChoice !== "string") return;
      if (sourceChoice(candidate) !== candidate.pipelineBaseChoice) form = candidate;
    });
    if (!form) return;
    var panel = form.closest("[data-pipeline-panel]");
    if (!panel || panel.getAttribute("aria-busy") === "true") return;
    var fields = [
      ["revision", fieldValue(form, "revision")],
      ["job_id", fieldValue(form, "job_id")],
      ["view", fieldValue(form, "view")],
    ];
    choices.forEach(function (choice) { fields.push(["choice", choice]); });
    save(form, {
      action: "save_choices",
      fields: fields,
      control: document.querySelector("[data-pipeline-unsaved-save]"),
      choicesSave: true,
    });
  }

  // --- saving --------------------------------------------------
  function clearPlanError(panel) {
    var notice = panel && panel.querySelector("[data-pipeline-error]");
    if (notice) notice.remove();
  }

  function planError(panel, message) {
    var notice = panel.querySelector("[data-pipeline-error]");
    if (!notice) {
      notice = document.createElement("p");
      notice.setAttribute("role", "alert");
      notice.className = "err";
      notice.setAttribute("data-pipeline-error", "");
      panel.insertBefore(notice, panel.firstChild);
    }
    notice.textContent = message;
  }

  // adopt swaps one region of the fetched page in for the live one.
  // DOMParser reads a noscript body as markup; those blocks are for a
  // non-JavaScript load only.
  function adopt(selector, doc) {
    var updated = doc.querySelector(selector);
    var current = document.querySelector(selector);
    if (!updated || !current) return;
    each(updated.querySelectorAll("noscript"), function (element) { element.remove(); });
    current.replaceWith(updated);
    init(updated);
  }

  function syncRevision(doc, captured) {
    // Adopting a region moves it out of the parsed answer, so the caller
    // captures the fresh revision field before any swap happens.
    var fresh = captured !== undefined ? captured : doc.querySelector('input[name="revision"]');
    if (!fresh) return;
    each(document.querySelectorAll('input[name="revision"]'), function (input) { input.value = fresh.value; });
  }

  function busy(panel, on) {
    if (on) panel.setAttribute("aria-busy", "true");
    else panel.removeAttribute("aria-busy");
    each(panel.querySelectorAll("input, select, button, textarea"), function (item) { item.disabled = on; });
  }

  function setFormBusy(form, on) {
    if (!form) return;
    if (on) form.setAttribute("aria-busy", "true");
    else if (form.removeAttribute) form.removeAttribute("aria-busy");
    each(form.querySelectorAll("input, select, button, textarea"), function (item) { item.disabled = on; });
  }

  // Some views (Purchase and Preparation, or a Breakdown with a plan
  // error) render no form in their panel, so the job and revision are
  // read from the always-rendered cards form when the panel lacks them.
  function answerState(doc, panel) {
    var cards = doc.querySelector("[data-pipeline-cards-form]");
    return {
      jobID: fieldValue(panel, "job_id") || fieldValue(cards, "job_id"),
      revision: fieldValue(panel, "revision") || fieldValue(cards, "revision"),
    };
  }

  // The answer to a save belongs to the panel it was sent from. If the
  // reader has moved on, or the queue moved on while it was in flight,
  // nothing is swapped in and no revision field is synced: the reader
  // is told to reload rather than shown a page that is not theirs.
  function checkAnswer(doc, panel, jobID, expected) {
    if (document.querySelector("[data-pipeline-panel]") !== panel) {
      throw new Error("That answer was for a page you have left. Reload to see the current view.");
    }
    var fresh = doc.querySelector("[data-pipeline-panel]");
    if (!fresh) throw new Error("The updated view could not be loaded. Reload the page.");
    var state = answerState(doc, fresh);
    if (jobID && state.jobID !== jobID) {
      throw new Error("That answer was for another job. Reload the page and try again.");
    }
    if (expected === null || state.revision !== expected) {
      throw new Error("The queue changed while that was saving. Reload the page and try again.");
    }
    return fresh;
  }

  // A save changes server state without navigating. swap.js keeps
  // fetched pages for a minute and prefetches on hover, so a copy of
  // this page taken before the save (the tabs, a queue job, the
  // reapply token) would otherwise be painted back over the saved
  // one, carrying the old revision. The shell's own event tells it
  // to forget them.
  function mutated() {
    if (typeof CustomEvent === "undefined" || !document.dispatchEvent) return;
    document.dispatchEvent(new CustomEvent("evesynapse:content-mutated"));
  }

  // A POST that redirects answers with the page itself, so the panel
  // is read from that answer and no second request is made.
  function pageBody(response) {
    if (!response.ok) throw new Error("The change could not be saved. The queue may have changed; reload and try again.");
    var type = response.headers && response.headers.get ? response.headers.get("Content-Type") || "" : "";
    if (type.indexOf("text/html") === 0 || response.redirected) return response.text();
    return null;
  }

  // --- lightweight Plan progress responses ---------------------
  // A Start, Finish or Reset on one Plan line posts progress_response=1.
  // The answer carries the committed mark and the server-rendered display
  // variants for each status, so the row, its group and the queue summary
  // update in place without fetching the whole page. Older servers answer
  // with HTML and keep the existing read-back path.
  function progressStatusLabel(status) {
    if (status === "started") return "Started";
    if (status === "finished") return "Finished";
    return "Not started";
  }

  function progressStateLabel(state) {
    switch (state) {
    case "actionable": return "Actionable";
    case "blocked": return "Blocked";
    case "running": return "Running";
    case "finished": return "Finished";
    case "covered": return "Covered";
    default: return state || "";
    }
  }

  function progressSearchStatus(status) {
    if (status === "finished") return "finished";
    if (status === "started") return "started running";
    return "not started";
  }

  // The answer carries the revision as a decimal string so it can be
  // compared exactly beyond Number.MAX_SAFE_INTEGER.
  function parseProgressAnswer(text) {
    var data;
    try { data = JSON.parse(String(text === null || text === undefined ? "" : text)); } catch (error) { return null; }
    if (!data || typeof data !== "object") return null;
    return data;
  }

  function progressVariant(row, status) {
    var nodes = row.querySelectorAll("[data-pipeline-variant]");
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].getAttribute("data-pipeline-variant") !== status) continue;
      return {
        state: nodes[i].getAttribute("data-state") || "",
        tone: nodes[i].getAttribute("data-tone") || "neutral",
        text: nodes[i].getAttribute("data-text") || "",
      };
    }
    return null;
  }

  // Matches geoClass("w", percent) so the meter keeps sizing without an
  // inline style (CSP forbids style attributes).
  function geoWidthClasses(percent) {
    var f = Number(percent);
    if (!isFinite(f)) return "gw";
    var tenths = Math.round(Math.abs(f) * 10);
    if (tenths > 9999) tenths = 9999;
    var classes = ["gw"];
    if (f < 0 && tenths > 0) classes.push("gw-n");
    each([["h", Math.floor(tenths / 1000)], ["t", Math.floor(tenths / 100) % 10],
      ["u", Math.floor(tenths / 10) % 10], ["d", tenths % 10]], function (entry) {
      if (entry[1] > 0) classes.push("gw-" + entry[0] + entry[1]);
    });
    return classes.join(" ");
  }

  function setGeoWidth(el, percent) {
    if (!el) return;
    var kept = String(el.className || "").split(/\s+/).filter(function (cls) {
      return cls && !/^gw(-|$)/.test(cls);
    });
    kept.push(geoWidthClasses(percent));
    el.className = kept.join(" ");
  }

  function roundedPercent(part, whole) {
    if (whole <= 0 || part <= 0) return 0;
    if (part >= whole) return 100;
    return Math.round(100 * part / whole);
  }

  function planProgress(rows) {
    var summary = { total: rows.length, finished: 0, started: 0, percent: 0 };
    var totalWeight = 0, finishedWeight = 0;
    each(rows, function (row) {
      var status = row.getAttribute("data-pipeline-status") || "not_started";
      var weight = Number(row.getAttribute("data-pipeline-weight")) || 0;
      totalWeight += weight;
      if (status === "started") summary.started++;
      else if (status === "finished") {
        summary.finished++;
        finishedWeight += weight;
      }
    });
    if (totalWeight > 0) summary.percent = roundedPercent(finishedWeight, totalWeight);
    else summary.percent = roundedPercent(summary.finished, summary.total);
    return summary;
  }

  function setPlanMeter(meter, summary) {
    if (!meter) return;
    var fill = meter.querySelector(".pipeline-meter-fill") || meter.querySelector(".pipeline-group-meter-fill");
    if (fill) setGeoWidth(fill, summary.percent);
    var steps = summary.total === 1 ? "step" : "steps";
    meter.setAttribute("aria-label", summary.finished + " of " + summary.total + " " + steps +
      " finished, " + summary.percent + " percent of the work done");
  }

  function planJobItem(jobID) {
    var items = document.querySelectorAll("[data-pipeline-job-id]");
    for (var i = 0; i < items.length; i++) {
      if (items[i].getAttribute("data-pipeline-job-id") === String(jobID)) return items[i];
    }
    return null;
  }

  function updateSidebarProgress(jobID, summary) {
    var item = planJobItem(jobID);
    if (!item) return;
    setPlanMeter(item.querySelector(".pipeline-meter"), summary);
    var text = item.querySelector(".pipeline-progress-text");
    if (!text) return;
    var steps = summary.total === 1 ? "step" : "steps";
    text.textContent = summary.finished + " / " + summary.total + " " + steps + " · " +
      summary.percent + "% of work" + (summary.started ? " · " + summary.started + " running" : "");
  }

  function updatePlanTiles(root, summary) {
    function tileValue(name, value) {
      var tile = root.querySelector('[data-pipeline-tile="' + name + '"]');
      var valueEl = tile ? tile.querySelector(".l-stat-value") : null;
      if (valueEl) valueEl.textContent = value;
    }
    tileValue("percent", summary.percent + "%");
    tileValue("finished", String(summary.finished));
    tileValue("started", String(summary.started));
  }

  var PROGRESS_FACT_ORDER = ["Manual status", "Plan", "State", "Stock", "Finish", "Supply", "Started", "Finished"];

  function factDiv(dl, label) {
    var divs = dl.querySelectorAll("div");
    for (var i = 0; i < divs.length; i++) {
      var dt = divs[i].querySelector("dt");
      if (dt && String(dt.textContent || "").trim() === label) return divs[i];
    }
    return null;
  }

  function ensureFact(dl, label) {
    var div = factDiv(dl, label);
    if (div) return div;
    div = document.createElement("div");
    var dt = document.createElement("dt");
    dt.textContent = label;
    div.appendChild(dt);
    div.appendChild(document.createElement("dd"));
    var order = PROGRESS_FACT_ORDER.indexOf(label);
    var before = null;
    var children = dl.children || [];
    for (var i = 0; i < children.length; i++) {
      var dtc = children[i].querySelector ? children[i].querySelector("dt") : null;
      var idx = dtc ? PROGRESS_FACT_ORDER.indexOf(String(dtc.textContent || "").trim()) : -1;
      if (order >= 0 && idx > order) { before = children[i]; break; }
    }
    if (before && dl.insertBefore) dl.insertBefore(div, before);
    else dl.appendChild(div);
    return div;
  }

  function setFactText(dl, label, value) {
    var div = factDiv(dl, label);
    var text = value === null || value === undefined ? "" : String(value);
    if (!text) {
      if (div && div.remove) div.remove();
      return;
    }
    div = ensureFact(dl, label);
    var dd = div.querySelector("dd");
    if (!dd) { dd = document.createElement("dd"); div.appendChild(dd); }
    dd.textContent = text;
  }

  function localTimeText(iso) {
    var date = new Date(iso);
    if (isNaN(date.getTime())) return String(iso);
    try {
      return date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) + " local";
    } catch (error) {
      return date.toLocaleString() + " local";
    }
  }

  function setFactTime(dl, label, iso) {
    var div = factDiv(dl, label);
    if (!iso) {
      if (div && div.remove) div.remove();
      return;
    }
    div = ensureFact(dl, label);
    var dd = div.querySelector("dd");
    if (!dd) { dd = document.createElement("dd"); div.appendChild(dd); }
    if (dd.replaceChildren) dd.replaceChildren();
    else dd.textContent = "";
    var time = document.createElement("time");
    time.setAttribute("datetime", String(iso));
    time.setAttribute("data-local-time", String(iso));
    time.textContent = localTimeText(iso);
    if (time.classList) time.classList.add("on");
    dd.appendChild(time);
  }

  function rebuildLineActions(form, status, displayName) {
    var actions = form.querySelector(".pipeline-line-actions");
    if (!actions) return false;
    var specs = [];
    if (status === "not_started") specs.push(["start", "Start"]);
    if (status !== "finished") specs.push(["finish", "Finish"]);
    if (status !== "not_started") specs.push(["reset", "Reset"]);
    if (actions.replaceChildren) actions.replaceChildren();
    else while (actions.firstChild) actions.removeChild(actions.firstChild);
    each(specs, function (spec) {
      var button = document.createElement("button");
      button.className = "btn btn-quiet";
      button.setAttribute("name", "line_action");
      button.setAttribute("value", spec[0]);
      button.setAttribute("aria-label", spec[1] + " " + displayName);
      button.textContent = spec[1];
      actions.appendChild(button);
    });
    return true;
  }

  function applyLineStatus(row, form, status, variant, data) {
    var displayName = row.getAttribute("data-pipeline-display-name") || "";
    var statusLabel = progressStatusLabel(status);
    row.setAttribute("data-pipeline-status", status);
    row.setAttribute("data-pipeline-line-state", variant.state || "");
    row.setAttribute("data-pipeline-tone", variant.tone || "neutral");
    var base = row.getAttribute("data-pipeline-search-base");
    if (base !== null) {
      row.setAttribute("data-search", base + " " + progressSearchStatus(status) + " " + (variant.state || ""));
    }
    var statusCell = row.querySelector(".pipeline-line-status");
    var statusButton = statusCell ? statusCell.querySelector(".pipeline-plan-status") : null;
    if (!statusButton) statusButton = row.querySelector(".pipeline-plan-status");
    if (statusButton) {
      statusButton.className = "pipeline-status is-" + status + " pipeline-plan-status";
      statusButton.textContent = statusLabel;
      statusButton.setAttribute("aria-label", statusLabel + " status for " + displayName);
    }
    var tip = null;
    var tips = row.querySelectorAll(".pipeline-plan-tip-content");
    for (var i = 0; i < tips.length && !tip; i++) {
      if (tips[i].querySelector(".pipeline-plan-status-facts")) tip = tips[i];
    }
    var dl = tip ? tip.querySelector(".pipeline-plan-status-facts") : null;
    if (!dl) {
      // An open tooltip has moved its content into the shared panel.
      var panels = document.querySelectorAll(".pipeline-plan-tip");
      for (var i = 0; i < panels.length && !dl; i++) {
        dl = panels[i].querySelector(".pipeline-plan-status-facts");
      }
    }
    if (dl) {
      setFactText(dl, "Manual status", statusLabel);
      setFactText(dl, "Plan", variant.text || "");
      setFactText(dl, "State", progressStateLabel(variant.state));
      var shortened = row.getAttribute("data-pipeline-shortened") === "1";
      var covered = row.getAttribute("data-pipeline-covered") === "1";
      var supply = "";
      if (shortened) supply = "Shortened: supply shortens this step";
      else if (covered && variant.state !== "covered") supply = "Covered: selected stock or incoming supply covers this step";
      setFactText(dl, "Supply", supply);
      setFactTime(dl, "Started", data.started_at);
      setFactTime(dl, "Finished", data.finished_at);
    }
    if (!rebuildLineActions(form, status, displayName)) return false;
  }

  // matches queueStateRank in the server's Plan sort
  function planStateRank(state, sortMode) {
    if (state === sortMode) return 0;
    switch (state) {
    case "actionable": return 1;
    case "blocked": return 2;
    case "running": return 3;
    case "covered": return 4;
    case "finished": return 5;
    default: return 6;
    }
  }

  function sortPlanGroup(group, sortMode) {
    if (sortMode !== "actionable" && sortMode !== "blocked" && sortMode !== "running" && sortMode !== "finished") return;
    var rows = group.querySelectorAll("tr.pipeline-line[data-pipeline-status]");
    if (rows.length < 2) return;
    var entries = [];
    each(rows, function (row, index) {
      entries.push({
        row: row, index: index,
        rank: planStateRank(row.getAttribute("data-pipeline-line-state") || "", sortMode),
      });
    });
    entries.sort(function (a, b) { return (a.rank - b.rank) || (a.index - b.index); });
    each(entries, function (entry) { group.appendChild(entry.row); });
  }

  function updatePlanGroup(group, sortMode) {
    var rows = group.querySelectorAll("tr.pipeline-line[data-pipeline-status]");
    if (!rows.length) return;
    var summary = planProgress(rows);
    setPlanMeter(group.querySelector(".pipeline-group-meter"), summary);
    var progressText = group.querySelector(".pipeline-group-progress-text");
    if (progressText) progressText.textContent = summary.finished + "/" + summary.total + " · " + summary.percent + "%";
    var counts = {};
    each(rows, function (row) {
      var state = row.getAttribute("data-pipeline-line-state") || "";
      counts[state] = (counts[state] || 0) + 1;
    });
    var parts = [];
    each(["actionable", "blocked", "running", "covered", "finished"], function (state) {
      if (counts[state]) parts.push(counts[state] + " " + state);
    });
    var summaryEl = group.querySelector(".pipeline-group-summary");
    if (summaryEl) summaryEl.textContent = parts.join(" · ");
    var finishable = 0;
    each(rows, function (row) {
      if (row.getAttribute("data-pipeline-finish-eligible") === "1" &&
          row.getAttribute("data-pipeline-status") !== "finished") finishable++;
    });
    var finishButton = group.querySelector("[data-pipeline-group-finish-count]");
    if (finishButton) finishButton.textContent = "Finish stock-covered steps" + (finishable ? " (" + finishable + ")" : "");
    sortPlanGroup(group, sortMode);
  }

  function applyLineProgressAnswer(text, form, panel, expected, jobID) {
    var data = parseProgressAnswer(text);
    if (!data) return false;
    if (expected === null || expected === undefined || String(data.revision) !== String(expected)) return false;
    if (String(data.job_id) !== String(fieldValue(form, "job_id"))) return false;
    if (String(data.step_key || "") !== fieldValue(form, "step_key")) return false;
    var status = String(data.status || "");
    if (status !== "not_started" && status !== "started" && status !== "finished") return false;
    var row = form.closest ? form.closest("tr.pipeline-line") : null;
    if (!row || !panel || row.closest("[data-pipeline-panel]") !== panel) return false;
    var variant = progressVariant(row, status);
    if (!variant) return false;
    if (!form.querySelector(".pipeline-line-actions")) return false;
    if (applyLineStatus(row, form, status, variant, data) === false) return false;
    syncRevision(null, { value: String(data.revision) });
    var sortMode = fieldValue(form, "plan_sort");
    var group = row.closest ? row.closest("[data-pipeline-group]") : null;
    if (group) updatePlanGroup(group, sortMode);
    var rows = panel.querySelectorAll("tr.pipeline-line[data-pipeline-status]");
    var summary = planProgress(rows);
    updatePlanTiles(panel, summary);
    updateSidebarProgress(jobID || fieldValue(form, "job_id"), summary);
    return true;
  }

  function save(form, options) {
    options = options || {};
    var tip = form.closest(".pipeline-plan-tip");
    var cardsForm = !!(form.matches && form.matches("[data-pipeline-cards-form]"));
    var lineForm = !!(form.matches && form.matches("[data-pipeline-line]"));
    var cardsPanel = cardsForm ? form.closest("[data-pipeline-cards-panel]") : null;
    var panel = cardsForm ? document.querySelector("[data-pipeline-panel]") : (form.closest("[data-pipeline-panel]") || (tip ? document.querySelector("[data-pipeline-panel]") : null));
    if (!panel || panel.getAttribute("aria-busy") === "true") return false;
    if (cardsPanel && cardsPanel.getAttribute("aria-busy") === "true") return false;
    // Another panel save swaps the whole breakdown in, so it would drop
    // staged source choices: ask first, and leave the drafts alone when
    // the reader declines.
    if (!options.choicesSave && hasUnsaved()) {
      if (!confirmLeave("You have unsaved make/buy changes. Discard them?")) return false;
    }
    var control = options.control || options.submitter || null;
    var body;
    if (options.fields) {
      body = new FormData();
      each(options.fields, function (pair) {
        if (body.append) body.append(pair[0], pair[1]);
        else body.set(pair[0], pair[1]);
      });
    } else {
      body = new FormData(form);
    }
    if (options.extraFields) {
      each(options.extraFields, function (pair) {
        if (body.append) body.append(pair[0], pair[1]);
        else body.set(pair[0], pair[1]);
      });
    }
    if (options.action) body.set("action", options.action);
    else if (options.submitter && options.submitter.name) body.set(options.submitter.name, options.submitter.value);
    if (lineForm && !options.fields) {
      if (body.append) body.append("progress_response", "1");
      else body.set("progress_response", "1");
    }
    var kept = filterValues();
    var disclosures = disclosureState(panel);
    var cardDisclosures = cardsPanel ? disclosureState(cardsPanel) : null;
    var groupCollapses = groupCollapseState(panel);
    // The fields the reader typed and has not saved are theirs until
    // they save them; an explicit save of this form makes the server's
    // copy the one that is shown.
    var drafts = unsavedDrafts(panel);
    var savedKeys = [];
    each(form.querySelectorAll("[data-pipeline-draft]"), function (input) {
      savedKeys.push(input.getAttribute("data-pipeline-draft-key"));
    });
    var jobID = fieldValue(form, "job_id");
    var expected = revisionPlusOne(fieldValue(form, "revision"));
    var spec = focusSpec(form, control);
    var scrolled = scrollPosition();
    clearPlanError(panel);
    if (cardsPanel) clearPlanError(cardsPanel);
    busy(panel, true);
    if (cardsPanel) busy(cardsPanel, true);
    if (tip) setFormBusy(form, true);
    fetch(form.getAttribute("action") || location.href, {
      method: "POST",
      body: new URLSearchParams(body),
      credentials: "same-origin",
      cache: "no-store",
      headers: {"Accept": "application/json"}
    })
      .then(function (response) {
        // Anything already fetched by the shell predates this save,
        // whatever becomes of the read-back below.
        if (response.ok) mutated();
        if (lineForm && response.ok) {
          var type = response.headers && response.headers.get ? response.headers.get("Content-Type") || "" : "";
          if (type.indexOf("application/json") === 0) {
            return response.text().then(function (text) {
              if (document.querySelector("[data-pipeline-panel]") !== panel) {
                throw new Error("That answer was for a page you have left. Reload to see the current view.");
              }
              try {
                if (applyLineProgressAnswer(text, form, panel, expected, jobID)) return {progressApplied: true};
              } catch (applyError) {
                // Fall through to the HTML read-back when the answer
                // cannot be applied to the markup on screen.
              }
              // A malformed or non-applicable JSON answer falls back to
              // reading the panel, just like an older HTML answer.
              return null;
            });
          }
        }
        return pageBody(response);
      })
      .then(function (result) {
        if (result && result.progressApplied) {
          busy(panel, false);
          if (cardsPanel && cardsPanel.parentNode) busy(cardsPanel, false);
          if (tip && form.parentNode) setFormBusy(form, false);
          keepFilters(kept);
          applyDrafts(document, drafts);
          restoreFocus(spec);
          restoreScroll(scrolled);
          syncUnsaved();
          return null;
        }
        if (result !== null) return result;
        return fetch(jobURL(jobID), {credentials: "same-origin", cache: "no-store", headers: {"Accept": "text/html"}})
          .then(function (response) {
            if (!response.ok) throw new Error("The change was saved, but the view could not be reloaded. Reload the page.");
            return response.text();
          });
      })
      .then(function (html) {
        if (html === null) return;
        var doc = new DOMParser().parseFromString(html, "text/html");
        var freshRevision = doc.querySelector('input[name="revision"]');
        checkAnswer(doc, panel, jobID, expected);
        savedKeys.forEach(function (key) { delete drafts[key]; });
        adopt("[data-pipeline-panel]", doc);
        adopt("[data-pipeline-jobs]", doc);
        // The header summary and the card panel carry values that other
        // saves change too: site choices, invention settings, recipe
        // overrides and the job's profit figures. Refresh them from the
        // same answer while keeping unsaved card runs/lines edits; the
        // fresh hidden settings then stop a later card save from
        // posting an old site or decryptor over the saved one. A card
        // save itself replaces the cards without preserving its own
        // submitted edits as drafts.
        refreshCardPanel(doc, !cardsForm);
        restoreDisclosures(document.querySelector("[data-pipeline-cards-panel]"), cardDisclosures);
        if (cardsForm) adopt("[data-pipeline-targets]", doc);
        else syncEditorTargets(doc);
        syncRevision(doc, freshRevision);
        if (options.site) applySite(options.site, drafts);
        restoreGroupCollapsed(document.querySelector("[data-pipeline-panel]"), groupCollapses);
        keepFilters(kept);
        applyDrafts(document, drafts);
        restoreDisclosures(document.querySelector("[data-pipeline-panel]"), disclosures);
        if (cardsForm) setCardsStatus(document.querySelector("[data-pipeline-cards-panel]"), options.savedMessage || "Targets saved.", "is-saved");
        restoreFocus(spec);
        restoreScroll(scrolled);
        syncUnsaved();
        if (options.afterSave) options.afterSave(doc);
      })
      .catch(function (error) {
        // The panel may already be the swapped-in one; the reader is
        // told either way, on whatever is on screen. Only the panel
        // this save disabled is re-enabled.
        var live = (panel.parentNode ? panel : document.querySelector("[data-pipeline-panel]")) || panel;
        if (live === panel) busy(panel, false);
        if (cardsPanel && cardsPanel.parentNode) busy(cardsPanel, false);
        if (tip && form.parentNode) setFormBusy(form, false);
        if (options.revert && options.revert.parentNode) options.revert.checked = !options.revert.checked;
        // A choice that saves itself shows what is actually stored
        // when the save is refused, never the choice that was refused.
        if (options.restore !== undefined && control && control.parentNode) setChoice(control, options.restore);
        var errorHost = live;
        if (cardsForm) errorHost = (cardsPanel && cardsPanel.parentNode) ? cardsPanel : (document.querySelector("[data-pipeline-cards-panel]") || live);
        planError(errorHost, error.message);
        if (options.onError) options.onError(error.message);
        syncUnsaved();
        if (control && control.parentNode && !control.disabled && control.focus) control.focus();
      });
    return true;
  }

  // --- delegated behaviour, bound once -------------------------
  function targetRowFor(control) {
    if (!control || !control.closest) return null;
    return control.closest("[data-pipeline-target]") || control.closest("[data-pipeline-card]");
  }

  document.addEventListener("input", function (event) {
    var control = event.target;
    if (!control.matches) return;
    var cardFormControl = control.closest ? control.closest("[data-pipeline-cards-form]") : null;
    if (cardFormControl) {
      var cardControl = control.closest("[data-pipeline-card]");
      if (cardControl) syncCardTotal(cardControl);
      setCardsStatus(control.closest("[data-pipeline-cards-panel]"), "Unsaved changes", "");
      return;
    }
    if (!control.matches("[data-pipeline-draft]")) return;
    // Last failure's advice is stale once the reader starts again.
    clearPlanError(control.closest("[data-pipeline-panel]"));
  });

  document.addEventListener("change", function (event) {
    var control = event.target;
    if (!control.matches) return;
    if (control.closest && control.closest("[data-pipeline-cards-form]")) {
      setCardsStatus(control.closest("[data-pipeline-cards-panel]"), "Unsaved changes", "");
    }
    if (control.matches("[data-pipeline-card-menu-select]")) {
      syncCardMenu(control.closest("[data-pipeline-card-menu]"));
      return;
    }
    // Science choices only reshape the card or the override; they are
    // saved with the form the reader submits, never on their own.
    if (control.matches('[name="product_id"], [name="recipe_id"], [name="recipe_kind"]')) {
      var typed = targetRowFor(control);
      if (typed) {
        applyKind(typed, fieldValue(typed, "recipe_kind") || "blueprint");
        lookupRecipe(typed);
      }
      return;
    }
    if (control.matches('[name="target_science_mode"], [name="target_origin"]')) {
      var card = targetRowFor(control);
      if (card) applyTargetScience(card);
      return;
    }
    if (control.matches('[name="science_mode"], [name="origin"]')) {
      var override = control.closest(".pipeline-override");
      if (override) applyOverrideScience(override);
      return;
    }
    // A site is saved the moment it is chosen: it is the whole job's
    // site for that product, not a draft of one form. A placeholder
    // (mixed or unavailable) is not a choice and cannot be saved.
    if (control.matches("[data-pipeline-site-select]")) {
      var siteForm = control.closest("[data-pipeline-site]");
      if (!siteForm || !isSiteValue(control.value)) return;
      if (!save(siteForm, {
        control: control,
        restore: serverValue(control),
        site: { product: fieldValue(siteForm, "product_id"), value: control.value },
      })) setChoice(control, serverValue(control));
      return;
    }
    if (!control.matches("[data-pipeline-make], [data-pipeline-recipe]")) return;
    var sourceForm = control.closest("[data-pipeline-source]");
    if (!sourceForm) return;
    if (control.matches("[data-pipeline-make]")) updateSourceLabel(sourceForm);
    syncUnsaved();
  });

  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form.matches || !form.matches("[data-pipeline-save]")) return;
    var submitter = event.submitter || document.activeElement;
    event.preventDefault();
    // A form whose action is a hidden field has an unnamed button: the
    // control is still what gets the focus back.
    save(form, {control: submitter, submitter: submitter && submitter.name ? submitter : null});
  });

  // Reapply defaults asks with the browser's native confirm and then posts
  // the form directly: no preview page and no AJAX swap. Ticking clear is a
  // separate confirmation because it removes manual overrides and choices.
  function reapplyMessage(form) {
    var clear = form.querySelector ? form.querySelector('input[name="clear_overrides"]') : null;
    if (clear && clear.checked) {
      return form.getAttribute("data-pipeline-reapply-clear") ||
        "Reapply the saved default settings and clear this job's manual overrides and Make or Buy choices?";
    }
    return form.getAttribute("data-pipeline-reapply") ||
      "Reapply the saved default settings to this job?";
  }

  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form.matches || !form.matches("[data-pipeline-reapply]")) return;
    if (event.defaultPrevented) return;
    var message = reapplyMessage(form);
    if (hasUnsaved()) message += " Unsaved changes on this page will be discarded.";
    if (!confirmLeave(message)) {
      event.preventDefault();
      return;
    }
    leaveApproved = true;
  });

  // Sidebar delete/move/enqueue forms post natively and reload the page,
  // so they ask before discarding staged make/buy choices too. The
  // global data-confirm handler has already run in the capture phase;
  // a declined delete is left alone via defaultPrevented.
  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form || !form.matches || !form.matches("[data-pipeline-queue-form]")) return;
    if (event.defaultPrevented) return;
    if (!confirmQueueChange()) event.preventDefault();
  });

  document.addEventListener("click", function (event) {
    var target = event.target;
    if (!target.closest) return;
    var scienceLink = target.closest("[data-science-edit]");
    if (scienceLink) {
      var scienceHref = scienceLink.getAttribute("href") || "";
      if (scienceHref.indexOf("#pipeline-target-") === 0) {
        var scienceCard = scienceHref.slice(1);
        each(document.querySelectorAll("[data-pipeline-card]"), function (item) {
          if (item.id !== scienceCard) return;
          var advanced = item.querySelector("details");
          if (advanced) advanced.open = true;
        });
      }
    }
    if (target.closest("[data-pipeline-unsaved-save]")) {
      if (event.preventDefault) event.preventDefault();
      saveStagedChoices();
      return;
    }
    var cardAdd = target.closest("[data-pipeline-card-add]");
    if (cardAdd) {
      var cardPanel = cardAdd.closest("[data-pipeline-cards-panel]");
      var cardSearch = cardPanel ? cardPanel.querySelector("[data-pipeline-card-search]") : null;
      if (!cardSearch) return;
      if (event.preventDefault) event.preventDefault();
      cardSearch.hidden = false;
      cardAdd.setAttribute("aria-expanded", "true");
      var cardFind = cardSearch.querySelector('[name="q"]');
      if (cardFind && cardFind.focus) cardFind.focus();
      return;
    }
    var cardCancel = target.closest("[data-pipeline-card-add-cancel]");
    if (cardCancel) {
      var cancelSearch = cardCancel.closest("[data-pipeline-card-search]");
      var cancelPanel = cardCancel.closest("[data-pipeline-cards-panel]");
      var addAnchor = cancelPanel ? cancelPanel.querySelector("[data-pipeline-card-add]") : null;
      if (addAnchor) addAnchor.setAttribute("aria-expanded", "false");
      if (cancelSearch) {
        cancelSearch.hidden = true;
        var cancelInput = cancelSearch.querySelector('[name="q"]');
        if (cancelInput) cancelInput.value = "";
        var cancelResults = cancelSearch.querySelector("[data-pipeline-card-results]");
        if (cancelResults) {
          cancelResults.replaceChildren();
          cancelResults.hidden = true;
        }
      }
      if (addAnchor && addAnchor.focus) addAnchor.focus();
      return;
    }
    var sourceToggle = target.closest("[data-pipeline-source-toggle]");
    if (sourceToggle) {
      if (event.preventDefault) event.preventDefault();
      setSourceToggle(sourceToggle, sourceToggle.getAttribute("aria-expanded") !== "true", false);
      return;
    }
    var cardRemove = target.closest("[data-pipeline-card-remove]");
    if (cardRemove) {
      removeCard(cardRemove);
      return;
    }
    var cardPick = target.closest("[data-pipeline-card-pick]");
    if (cardPick) {
      addCard(cardPick);
      return;
    }
    var add = target.closest("[data-pipeline-add]");
    if (add) {
      var addContainer = add.closest("form").querySelector("[data-pipeline-targets]");
      var added = blankRow(addContainer) || addRow(addContainer);
      if (added) {
        added.hidden = false;
        added.querySelector("details").open = true;
        added.querySelector('[name="product_id"]').focus();
        refreshMoves(addContainer);
        updateEmpty(addContainer);
      }
      return;
    }
    var move = target.closest("[data-pipeline-move]");
    if (move) {
      var moveContainer = move.closest("[data-pipeline-targets]");
      moveRow(moveContainer, move.closest("[data-pipeline-target]"), move.getAttribute("data-pipeline-move") === "up" ? -1 : 1, move);
      return;
    }
    var remove = target.closest("[data-pipeline-remove]");
    if (remove) {
      var removeContainer = remove.closest("[data-pipeline-targets]");
      var removed = remove.closest("[data-pipeline-target]");
      if (removeContainer.children.length > 1) removed.remove();
      else {
        clearRow(removed);
        removed.hidden = true;
      }
      refreshMoves(removeContainer);
      updateEmpty(removeContainer);
      return;
    }
    var pick = target.closest("[data-pipeline-pick]");
    if (pick) {
      var pickContainer = document.querySelector("[data-pipeline-targets]");
      var selected = blankRow(pickContainer) || addRow(pickContainer);
      if (!selected) return;
      selected.hidden = false;
      selected.querySelector('[name="product_id"]').value = pick.dataset.product;
      selected.querySelector('[name="recipe_id"]').value = pick.dataset.recipe;
      selected.querySelector('[name="recipe_kind"]').value = pick.dataset.kind;
      selected.querySelector('[name="target_id"]').value = "";
      applyKind(selected, pick.dataset.kind);
      applyInventable(selected, pick.dataset.inventable === "true");
      selected.querySelector("[data-target-name]").textContent = pick.dataset.name;
      // A fresh card starts from the copied settings; whatever the
      // reader types afterwards is theirs.
      if (Number(pick.dataset.maxRuns) > 0) selected.querySelector("[data-target-runs]").value = pick.dataset.maxRuns;
      selected.setAttribute("data-target-product", pick.dataset.product);
      selected.setAttribute("data-target-recipe", pick.dataset.recipe);
      selected.removeAttribute("data-target-science-unknown");
      selected.lookupToken = (selected.lookupToken || 0) + 1;
      var origins = selected.querySelector('[name="target_origin"]');
      var choices = pickOrigins(pick);
      if (origins && choices) {
        origins.replaceChildren();
        var copied = document.createElement("option");
        copied.value = "";
        copied.textContent = "Copied default";
        origins.appendChild(copied);
        choices.forEach(function (origin) {
          var option = document.createElement("option");
          option.value = String(origin.ID);
          option.textContent = origin.Name;
          // Whether the source can be copied decides whether Copy is
          // offered, so it rides along with the origin itself.
          if (origin.CanCopy !== undefined && origin.CanCopy !== null) {
            option.setAttribute("data-can-copy", String(origin.CanCopy));
          }
          origins.appendChild(option);
        });
        origins.value = "";
      }
      applyTargetScience(selected);
      var icon = selected.querySelector("[data-target-icon]");
      icon.src = "https://images.evetech.net/types/" + encodeURIComponent(pick.dataset.product) + "/icon?size=32";
      icon.hidden = false;
      refreshMoves(pickContainer);
      updateEmpty(pickContainer);
      selected.querySelector('[name="runs"]').focus();
    }
  });

  // A search answer is either built here (its origins ride in a data
  // attribute) or rendered by the server, which lists them beside the
  // button. Either way an origin says whether it can be copied.
  function pickOrigins(pick) {
    if (pick.dataset && pick.dataset.origins) {
      try { return JSON.parse(pick.dataset.origins); } catch (error) { return []; }
    }
    var list = pick.parentNode && pick.parentNode.querySelector("[data-pipeline-pick-origins]");
    if (!list) return [];
    return Array.prototype.map.call(list.children, function (item) {
      return {
        ID: item.getAttribute("data-id"),
        Name: item.getAttribute("data-name"),
        CanCopy: item.getAttribute("data-can-copy"),
      };
    });
  }

  // The search box asks the recipe endpoint and rebuilds its own
  // results; the plain form still submits for a reader without
  // JavaScript.
  function wireSearch(root) {
    var search = root.querySelector("[data-pipeline-search]");
    var results = root.querySelector("[data-pipeline-results]");
    if (!search || !results || search.getAttribute(BOUND)) return;
    search.setAttribute(BOUND, "1");
    var sequence = 0;
    // A query too short to search must not leave the last answer on
    // screen: the results it lists are for a product name that is no
    // longer in the box.
    var reset = function () {
      sequence++;
      results.replaceChildren();
      results.hidden = true;
    };
    search.addEventListener("input", function () {
      if (search.querySelector('[name="find"]').value.trim().length < 2) reset();
    });
    search.addEventListener("submit", function (event) {
      event.preventDefault();
      var query = search.querySelector('[name="find"]').value.trim();
      if (query.length < 2 || query.length > 120) {
        reset();
        return;
      }
      var mine = ++sequence;
      var job = search.querySelector('[name="job"]');
      results.hidden = false;
      results.textContent = "Searching…";
      fetch("/industry/pipelines/search?q=" + encodeURIComponent(query) +
        (job && job.value ? "&job=" + encodeURIComponent(job.value) : ""), {headers: {"Accept": "application/json"}})
        .then(function (response) {
          if (!response.ok) throw new Error("search failed");
          return response.json();
        })
        .then(function (matches) {
          if (mine !== sequence) return;
          results.replaceChildren();
          if (!matches.length) {
            results.textContent = "No matching recipes found.";
            return;
          }
          matches.forEach(function (match) {
            var row = document.createElement("div");
            var label = document.createElement("span");
            var name = document.createElement("strong");
            var detail = document.createElement("small");
            var button = document.createElement("button");
            name.textContent = match.Name;
            detail.textContent = match.Kind + " · recipe #" + match.RecipeID;
            label.append(name, detail);
            button.type = "button";
            button.className = "btn btn-quiet";
            button.textContent = "Add";
            button.dataset.pipelinePick = "";
            button.dataset.product = match.ProductID;
            button.dataset.kind = match.Kind;
            button.dataset.recipe = match.RecipeID;
            button.dataset.name = match.Name;
            button.dataset.inventable = String(match.Inventable);
            button.dataset.maxRuns = String(match.MaxRuns || 0);
            button.dataset.origins = JSON.stringify(match.Origins || []);
            row.append(label, button);
            results.appendChild(row);
          });
        })
        .catch(function () {
          if (mine === sequence) results.textContent = "Could not search recipes. Try again.";
        });
    });
  }

  // --- group finish --------------------------------------------
  // The group header carries a button and a disclosure menu; a
  // right-click on any step in the group opens the same action at
  // the pointer. Every path submits one of the real forms, so the
  // action works with JavaScript off and from the keyboard.
  var contextMenu = null;

  function hideContextMenu() {
    if (contextMenu && contextMenu.parentNode) contextMenu.parentNode.removeChild(contextMenu);
    contextMenu = null;
  }

  function submitGroupFinish(form) {
    if (!form) return;
    if (typeof form.requestSubmit === "function") form.requestSubmit();
    else if (typeof form.submit === "function") form.submit();
  }

  function showGroupContextMenu(event, group) {
    if (!group) return;
    if (event && event.preventDefault) event.preventDefault();
    hideContextMenu();
    var form = group.querySelector("[data-pipeline-group-finish]");
    if (!form) return;
    var menu = document.createElement("div");
    menu.className = "pipeline-context-menu";
    menu.setAttribute("role", "menu");
    var label = group.querySelector(".pipeline-group-name");
    var button = document.createElement("button");
    button.type = "button";
    button.className = "btn btn-quiet";
    button.setAttribute("role", "menuitem");
    button.textContent = "Finish stock-covered steps" + (label && label.textContent ? " · " + label.textContent : "");
    button.addEventListener("click", function (clickEvent) {
      if (clickEvent && clickEvent.preventDefault) clickEvent.preventDefault();
      hideContextMenu();
      submitGroupFinish(form);
    });
    menu.appendChild(button);
    var host = document.body || document.documentElement || document;
    if (!host || !host.appendChild) return;
    host.appendChild(menu);
    contextMenu = menu;
    var x = event && typeof event.clientX === "number" ? event.clientX : 0;
    var y = event && typeof event.clientY === "number" ? event.clientY : 0;
    if (menu.style) {
      menu.style.left = Math.max(4, x) + "px";
      menu.style.top = Math.max(4, y) + "px";
    }
  }

  document.addEventListener("contextmenu", function (event) {
    var target = event.target;
    if (!target || !target.closest) return;
    var group = target.closest("[data-pipeline-group]");
    if (!group) return;
    showGroupContextMenu(event, group);
  });
  document.addEventListener("click", function (event) {
    if (!contextMenu) return;
    var target = event.target;
    if (contextMenu !== target && !(contextMenu.contains && contextMenu.contains(target))) hideContextMenu();
  });
  document.addEventListener("keydown", function (event) {
    if (event && event.key === "Escape") hideContextMenu();
  });

  // Links handled by the persistent shell and full loads alike ask
  // before leaving with staged source choices. A modified click, a
  // download or a new tab does not leave this document; a same-document
  // hash jump keeps the page and its drafts. Once the reader confirms,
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
    var url;
    try { url = new URL(href, location.href); } catch (error) { return; }
    if (url.protocol !== "http:" && url.protocol !== "https:") return;
    if (sameDocument(url.href, location.href)) return;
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
    // swap.js listens to popstate too and Breakdown is not one of its
    // denied paths, so Back/Forward would swap the page and drop staged
    // choices. This capture listener runs first: Cancel stops the shell
    // and restores the history entry to the page still on screen;
    // confirming lets the shell continue once, with no second prompt.
    window.addEventListener("popstate", function (event) {
      if (leaveApproved || !hasUnsaved()) return;
      if (sameDocument(location.href, pageHref)) return;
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

  // --- Breakdown tree jumps ------------------------------------
  // Collapsed ancestors hide real descendants, so a hash jump (input
  // link, shared-batch link, science link or deep link) opens every
  // enclosing card and target branch. A shared batch canonical in an
  // earlier branch is therefore revealed when linked from a later branch.
  function breakdownTargetByID(id) {
    if (!id) return null;
    var found = null;
    if (document.getElementById) found = document.getElementById(id);
    if (!found) {
      each(document.querySelectorAll("[id]"), function (node) {
        if (!found && node.id === id) found = node;
      });
    }
    return found;
  }

  function revealBreakdownTarget(target) {
    if (!target) return false;
    var planGroup = target.closest ? target.closest("[data-pipeline-group]") : null;
    if (planGroup) {
      planGroup.removeAttribute("data-pipeline-group-filter-open");
      setGroupCollapsed(planGroup, false);
    }
    // The jump anchor can sit on the step list item or its anchor span,
    // just outside the step card details it belongs to. Open that card
    // first, then every enclosing card/target branch.
    var owner = target;
    while (owner && owner !== document) {
      if (owner.tagName && String(owner.tagName).toUpperCase() === "LI" &&
          owner.classList && owner.classList.contains("pipeline-step")) {
        each(owner.children || [], function (child) {
          if (child.tagName && String(child.tagName).toUpperCase() === "DETAILS" &&
              child.classList && child.classList.contains("pipeline-step-card")) {
            child.open = true;
          }
        });
        break;
      }
      owner = owner.parentNode;
    }
    var node = target;
    while (node && node !== document) {
      if (node.tagName && String(node.tagName).toUpperCase() === "DETAILS") node.open = true;
      if (node.hidden) node.hidden = false;
      node = node.parentNode;
    }
    return true;
  }

  function revealBreakdownHash() {
    var raw = "";
    try { raw = String(location.hash || ""); } catch (error) { raw = ""; }
    if (!raw) {
      try {
        var href = String(location.href || "");
        var at = href.indexOf("#");
        if (at >= 0) raw = href.slice(at);
      } catch (error) { raw = ""; }
    }
    if (!raw || raw.charAt(0) !== "#") return false;
    var encoded = raw.slice(1);
    var decoded = encoded;
    try { decoded = decodeURIComponent(encoded); } catch (error) { /* keep raw */ }
    var target = breakdownTargetByID(decoded);
    if (!target && encoded !== decoded) target = breakdownTargetByID(encoded);
    if (!target) return false;
    revealBreakdownTarget(target);
    if (target.scrollIntoView) {
      try { target.scrollIntoView({ block: "start" }); } catch (error) {
        try { target.scrollIntoView(); } catch (ignored) { /* no scrolling here */ }
      }
    }
    return true;
  }

  document.addEventListener("click", function (event) {
    var target = event && event.target;
    if (!target || !target.closest) return;
    var link = target.closest("a[href]");
    if (!link) return;
    var href = link.getAttribute("href") || "";
    if (href.indexOf("#pipeline-step") !== 0 && href.indexOf("#pipeline-plan-key-") !== 0) return;
    var id = href.slice(1);
    try { id = decodeURIComponent(id); } catch (error) { /* keep raw */ }
    revealBreakdownTarget(breakdownTargetByID(id));
  });

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("hashchange", revealBreakdownHash);
  }

  // --- job optimizer preview and apply ---------------------------
  // The job header button posts the existing job and revision to the
  // optimizer. A preview answers with the current and optimized costs,
  // the Make or Buy changes and an opaque token; Apply posts that token
  // back and then refreshes the page regions the optimizer can change.
  var optimizeState = {
    seq: 0,
    token: "",
    open: false,
    applying: false,
    opener: null,
    abort: null
  };

  function optimizeDialog() {
    return document.querySelector ? document.querySelector("[data-pipeline-optimize-dialog]") : null;
  }

  function optimizeShow(el, visible) {
    setElementHidden(el, !visible);
  }

  function optimizeSetDisabled(button, disabled) {
    if (!button) return;
    button.disabled = !!disabled;
    if (disabled) button.setAttribute("disabled", "");
    else button.removeAttribute("disabled");
  }

  function optimizeSetText(root, selector, text) {
    var el = root && root.querySelector ? root.querySelector(selector) : null;
    if (el) el.textContent = text === null || text === undefined ? "" : String(text);
    return el;
  }

  function optimizeSyncIdentity(form) {
    var source = form || document.querySelector("[data-pipeline-optimize-form]");
    var dialog = optimizeDialog();
    if (!source || !dialog) return;
    var job = fieldValue(source, "job");
    var revision = fieldValue(source, "revision");
    each(dialog.querySelectorAll('input[name="job"]'), function (input) {
      if (job) input.value = job;
    });
    each(dialog.querySelectorAll('input[name="revision"]'), function (input) {
      if (revision) input.value = revision;
    });
  }

  function optimizeSetPhase(dialog, phase, message) {
    var progress = dialog.querySelector("[data-pipeline-optimize-progress]");
    if (progress) {
      progress.textContent = message || "";
      optimizeShow(progress, !!message);
    }
    if (phase === "loading" || phase === "applying") {
      dialog.setAttribute("aria-busy", "true");
    } else {
      dialog.removeAttribute("aria-busy");
    }
  }

  function optimizeClearResult(dialog) {
    optimizeSetText(dialog, "[data-pipeline-optimize-current]", "");
    optimizeSetText(dialog, "[data-pipeline-optimize-optimized]", "");
    optimizeSetText(dialog, "[data-pipeline-optimize-savings]", "");
    optimizeSetText(dialog, "[data-pipeline-optimize-mode]", "");
    optimizeSetText(dialog, "[data-pipeline-optimize-warning]", "");
    optimizeSetText(dialog, "[data-pipeline-optimize-error]", "");
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-figures]"), false);
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-mode]"), false);
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-warning]"), false);
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-error]"), false);
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-changes-wrap]"), false);
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-empty]"), false);
    var tbody = dialog.querySelector("[data-pipeline-optimize-changes]");
    if (tbody && tbody.replaceChildren) tbody.replaceChildren();
    else if (tbody) {
      while (tbody.firstChild) tbody.removeChild(tbody.firstChild);
    }
    optimizeState.token = "";
    var token = dialog.querySelector("[data-pipeline-optimize-token]");
    if (token) token.value = "";
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-apply-btn]"), true);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-cancel]"), false);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-close]"), false);
  }

  function optimizeOpenDialog(dialog, opener) {
    if (!dialog) return;
    optimizeState.open = true;
    optimizeState.opener = opener || (document.activeElement || null);
    optimizeState.applying = false;
    optimizeShow(dialog, true);
    if (document.documentElement && document.documentElement.classList) {
      document.documentElement.classList.add("modal-open");
    }
    var close = dialog.querySelector("[data-pipeline-optimize-close]");
    if (close && close.focus) close.focus();
  }

  function optimizeCloseDialog(restoreFocus) {
    var dialog = optimizeDialog();
    if (!dialog) return;
    if (optimizeState.abort) {
      try { optimizeState.abort.abort(); } catch (error) { /* already settled */ }
      optimizeState.abort = null;
    }
    optimizeState.seq++;
    optimizeState.open = false;
    optimizeState.applying = false;
    optimizeState.token = "";
    optimizeShow(dialog, false);
    dialog.removeAttribute("aria-busy");
    if (document.documentElement && document.documentElement.classList) {
      document.documentElement.classList.remove("modal-open");
    }
    var opener = optimizeState.opener;
    optimizeState.opener = null;
    if (restoreFocus !== false && opener && opener.focus) opener.focus();
  }

  function optimizeReadJSON(response) {
    var unreadable = new Error("The optimizer returned an unreadable answer. Try again.");
    if (response && typeof response.json === "function") {
      return Promise.resolve(response.json()).then(function (data) {
        if (!data || typeof data !== "object") throw unreadable;
        return data;
      }, function () {
        throw unreadable;
      });
    }
    return Promise.reject(unreadable);
  }

  function optimizeShowPreview(dialog, data) {
    var payload = data || {};
    var error = String(payload.error || "").trim();
    var warning = String(payload.warning || "").trim();
    optimizeSetPhase(dialog, "idle", "");
    var errorEl = optimizeSetText(dialog, "[data-pipeline-optimize-error]", error);
    if (errorEl) optimizeShow(errorEl, !!error);
    var warningEl = optimizeSetText(dialog, "[data-pipeline-optimize-warning]", warning);
    if (warningEl) optimizeShow(warningEl, !!warning);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-cancel]"), false);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-close]"), false);
    optimizeState.token = error ? "" : String(payload.token || "");
    var token = dialog.querySelector("[data-pipeline-optimize-token]");
    if (token) token.value = optimizeState.token;
    if (error) {
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-figures]"), false);
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-mode]"), false);
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-changes-wrap]"), false);
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-empty]"), false);
      optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-apply-btn]"), true);
      return;
    }
    optimizeSetText(dialog, "[data-pipeline-optimize-current]", payload.current || "—");
    optimizeSetText(dialog, "[data-pipeline-optimize-optimized]", payload.optimized || "—");
    optimizeSetText(dialog, "[data-pipeline-optimize-savings]", payload.savings || "—");
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-figures]"), true);
    var mode = optimizeSetText(dialog, "[data-pipeline-optimize-mode]",
      payload.exact ? "Exact result" : "Best found (not proven optimal)");
    if (mode) optimizeShow(mode, true);
    var tbody = dialog.querySelector("[data-pipeline-optimize-changes]");
    if (tbody) {
      if (tbody.replaceChildren) tbody.replaceChildren();
      else {
        while (tbody.firstChild) tbody.removeChild(tbody.firstChild);
      }
      var changes = payload.changes && payload.changes.length ? payload.changes : [];
      each(changes, function (change) {
        var row = document.createElement("tr");
        var name = document.createElement("td");
        var from = document.createElement("td");
        var to = document.createElement("td");
        name.textContent = change && change.name !== undefined ? String(change.name) : "";
        from.textContent = change && change.from !== undefined ? String(change.from) : "—";
        to.textContent = change && change.to !== undefined ? String(change.to) : "—";
        row.appendChild(name);
        row.appendChild(from);
        row.appendChild(to);
        tbody.appendChild(row);
      });
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-changes-wrap]"), changes.length > 0);
      optimizeShow(dialog.querySelector("[data-pipeline-optimize-empty]"), changes.length === 0);
    }
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-apply-btn]"), !optimizeState.token);
  }

  function optimizePreview(form, submitter) {
    var dialog = optimizeDialog();
    if (!dialog) return;
    optimizeSyncIdentity(form);
    var opener = submitter || form.querySelector("[data-pipeline-optimize-open]") || (document.activeElement || null);
    optimizeOpenDialog(dialog, opener);
    if (optimizeState.abort) {
      try { optimizeState.abort.abort(); } catch (error) { /* already settled */ }
    }
    var seq = ++optimizeState.seq;
    var controller = null;
    if (typeof AbortController !== "undefined") {
      controller = new AbortController();
      optimizeState.abort = controller;
    }
    optimizeClearResult(dialog);
    optimizeSetPhase(dialog, "loading", "Finding the best Make or Buy choices…");
    var body = new FormData(form);
    body.set("action", "preview");
    body.set("token", "");
    var action = form.getAttribute("action") || "/industry/pipelines/optimize";
    var init = {
      method: "POST",
      body: new URLSearchParams(body),
      credentials: "same-origin",
      cache: "no-store",
      headers: { "Accept": "application/json" }
    };
    if (controller) init.signal = controller.signal;
    fetch(action, init)
      .then(function (response) {
        return optimizeReadJSON(response).then(function (payload) {
          if (seq !== optimizeState.seq) return;
          if (controller && optimizeState.abort !== controller) return;
          optimizeState.abort = null;
          if (!response.ok && !payload.error) {
            payload.error = "The optimizer could not read this job. Try again.";
          }
          optimizeShowPreview(dialog, payload);
        });
      })
      .catch(function (error) {
        if (seq !== optimizeState.seq) return;
        if (error && error.name === "AbortError") return;
        optimizeState.abort = null;
        optimizeShowPreview(dialog, { error: error && error.message ? error.message : "Could not optimize this plan. Try again." });
      });
  }

  function optimizeApplyError(dialog, message) {
    optimizeSetPhase(dialog, "idle", "");
    var errorEl = optimizeSetText(dialog, "[data-pipeline-optimize-error]", message);
    if (errorEl) optimizeShow(errorEl, true);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-cancel]"), false);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-close]"), false);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-apply-btn]"), !optimizeState.token);
  }

  function optimizeRefresh(jobID) {
    var panel = document.querySelector("[data-pipeline-panel]");
    var cardsPanel = document.querySelector("[data-pipeline-cards-panel]");
    var kept = filterValues();
    var disclosures = panel ? disclosureState(panel) : null;
    var cardDisclosures = cardsPanel ? disclosureState(cardsPanel) : null;
    var groupCollapses = panel ? groupCollapseState(panel) : null;
    var scrolled = scrollPosition();
    function fallbackReload() {
      try {
        if (typeof window !== "undefined" && window.location && typeof window.location.reload === "function") {
          window.location.reload();
        } else if (typeof window !== "undefined" && window.location) {
          window.location.href = window.location.href;
        }
      } catch (error) { /* the applied state is already on the server */ }
    }
    if (typeof fetch !== "function" || typeof DOMParser === "undefined") {
      fallbackReload();
      return;
    }
    fetch(jobURL(jobID), {
      credentials: "same-origin",
      cache: "no-store",
      headers: { "Accept": "text/html" }
    })
      .then(function (response) {
        if (response.ok === false) throw new Error("reload");
        return response.text();
      })
      .then(function (html) {
        var doc = new DOMParser().parseFromString(html, "text/html");
        var freshRevision = doc.querySelector('input[name="revision"]');
        adopt("[data-pipeline-job-header]", doc);
        adopt("[data-pipeline-cards-panel]", doc);
        adopt("[data-pipeline-panel]", doc);
        adopt("[data-pipeline-jobs]", doc);
        syncRevision(doc, freshRevision);
        mutated();
        restoreGroupCollapsed(document.querySelector("[data-pipeline-panel]"), groupCollapses);
        keepFilters(kept);
        restoreDisclosures(document.querySelector("[data-pipeline-panel]"), disclosures);
        restoreDisclosures(document.querySelector("[data-pipeline-cards-panel]"), cardDisclosures);
        restoreScroll(scrolled);
        optimizeSyncIdentity();
        setCardsStatus(document.querySelector("[data-pipeline-cards-panel]"), "Plan optimized.", "is-saved");
      })
      .catch(function () {
        fallbackReload();
      });
  }

  function optimizeApply(form, submitter) {
    var dialog = optimizeDialog();
    if (!dialog || optimizeState.applying) return;
    var tokenInput = dialog.querySelector("[data-pipeline-optimize-token]");
    var token = optimizeState.token || (tokenInput ? tokenInput.value : "");
    if (!token) {
      optimizeApplyError(dialog, "Preview the plan again before applying.");
      return;
    }
    if (hasUnsaved() && !confirmLeave("You have unsaved make/buy changes. Discard them?")) return;
    var headerForm = document.querySelector("[data-pipeline-optimize-form]");
    if (headerForm) optimizeSyncIdentity(headerForm);
    var jobID = headerForm ? fieldValue(headerForm, "job") : fieldValue(form, "job");
    var revision = headerForm ? fieldValue(headerForm, "revision") : fieldValue(form, "revision");
    optimizeState.applying = true;
    // An apply is never aborted once sent: its fetch carries no signal.
    if (optimizeState.abort) {
      try { optimizeState.abort.abort(); } catch (error) { /* already settled */ }
      optimizeState.abort = null;
    }
    var seq = ++optimizeState.seq;
    if (tokenInput) tokenInput.value = token;
    optimizeSetPhase(dialog, "applying", "Applying changes…");
    optimizeShow(dialog.querySelector("[data-pipeline-optimize-error]"), false);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-cancel]"), true);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-close]"), true);
    optimizeSetDisabled(dialog.querySelector("[data-pipeline-optimize-apply-btn]"), true);
    var body = new FormData(form);
    body.set("action", "apply");
    body.set("token", token);
    if (jobID) body.set("job", jobID);
    if (revision) body.set("revision", revision);
    var action = form.getAttribute("action") || "/industry/pipelines/optimize";
    fetch(action, {
      method: "POST",
      body: new URLSearchParams(body),
      credentials: "same-origin",
      cache: "no-store",
      headers: { "Accept": "application/json" }
    })
      .then(function (response) {
        return optimizeReadJSON(response).then(function (payload) {
          if (seq !== optimizeState.seq) return;
          optimizeState.abort = null;
          if (response.ok === false || !payload.ok) {
            optimizeState.applying = false;
            optimizeApplyError(dialog, payload.error || "The changes could not be applied. Try again.");
            return;
          }
          optimizeState.applying = false;
          optimizeCloseDialog(false);
          mutated();
          optimizeRefresh(jobID);
        });
      })
      .catch(function (error) {
        if (seq !== optimizeState.seq) return;
        if (error && error.name === "AbortError") return;
        optimizeState.abort = null;
        optimizeState.applying = false;
        optimizeApplyError(dialog, error && error.message ? error.message : "The changes could not be applied. Try again.");
      });
  }

  function optimizeFocusable(dialog) {
    var nodes = dialog && dialog.querySelectorAll ? dialog.querySelectorAll("button, input, select, textarea, a[href]") : [];
    var out = [];
    each(nodes, function (node) {
      if (node.disabled || node.type === "hidden" || node.hidden) return;
      var parent = node;
      while (parent && parent !== dialog) {
        if (parent.hidden) return;
        parent = parent.parentNode;
      }
      out.push(node);
    });
    return out;
  }

  document.addEventListener("click", function (event) {
    if (!optimizeState.open) return;
    var dialog = optimizeDialog();
    if (!dialog) return;
    var target = event && event.target;
    var close = target && target.closest ? target.closest("[data-pipeline-optimize-close], [data-pipeline-optimize-cancel]") : null;
    if (close) {
      if (optimizeState.applying) return;
      optimizeCloseDialog(true);
      return;
    }
    if (target === dialog) {
      if (optimizeState.applying) return;
      optimizeCloseDialog(true);
    }
  });

  document.addEventListener("keydown", function (event) {
    if (!optimizeState.open) return;
    var dialog = optimizeDialog();
    if (!dialog) return;
    if (event.key === "Escape" || event.key === "Esc") {
      if (optimizeState.applying) return;
      if (event.preventDefault) event.preventDefault();
      optimizeCloseDialog(true);
      return;
    }
    if (event.key !== "Tab") return;
    var focusables = optimizeFocusable(dialog);
    if (!focusables.length) return;
    var active = document.activeElement;
    var first = focusables[0];
    var last = focusables[focusables.length - 1];
    if (!active || active === dialog) {
      if (event.preventDefault) event.preventDefault();
      (event.shiftKey ? last : first).focus();
    } else if (event.shiftKey && active === first) {
      if (event.preventDefault) event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && active === last) {
      if (event.preventDefault) event.preventDefault();
      first.focus();
    }
  });

  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!form || !form.matches) return;
    if (form.matches("[data-pipeline-optimize-form]")) {
      event.preventDefault();
      optimizePreview(form, event.submitter || null);
      return;
    }
    if (form.matches("[data-pipeline-optimize-apply]")) {
      event.preventDefault();
      optimizeApply(form, event.submitter || null);
    }
  });

  function init(root) {
    hideContextMenu();
    pageHref = currentHref();
    leaveApproved = false;
    initDurations(root);
    initSourceToggles(root);
    initFilters(root);
    wireGroupToggles(root);
    wirePurchaseSort(root);
    wirePreparationSort(root);
    wireQueueToggle(root);
    initQueueSorting(root);
    initTargets(root);
    initCards(root);
    initScience(root);
    wireSearch(root);
    initSources(root);
    revealBreakdownHash();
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

// --- Plan product and stock tooltips -------------------------------
// The Plan product cell shows only its icon, name and any saved note;
// the Status cell carries the terse state indicator. Hovering, focusing
// or tapping the product or stock quantity opens one shared fixed
// panel with that trigger's hidden content (conversion facts,
// ingredients/blockers or the stock breakdown by location). The panel
// lives on body, so the table's scroll wrapper cannot clip it, and it
// is clamped to the viewport.
// Escape, tapping outside, the close button or a scroll dismisses it. An
// AJAX panel swap removes the trigger, which closes any panel left open.
(function () {
  "use strict";
  if (typeof document === "undefined" || !document.addEventListener) return;

  var TRIGGER = "[data-pipeline-plan-tip-trigger]";
  var active = null;
  var panel = null;
  var panelBody = null;
  var panelClose = null;
  var hideTimer = 0;
  var suppressHoverUntil = 0;
  var openSource = null;
  var moved = false;
  var suppressFocusOpen = false;
  var HOVER_DELAY = 140;
  var INTERACTIVE_HOVER_DELAY = 360;

  function now() { return new Date().getTime(); }
  function clearHide() {
    if (hideTimer) {
      clearTimeout(hideTimer);
      hideTimer = 0;
    }
  }
  function scheduleHide(delay) {
    clearHide();
    hideTimer = setTimeout(function () {
      hideTimer = 0;
      hide();
    }, delay || 140);
  }
  function triggerFrom(node) {
    return node && node.closest ? node.closest(TRIGGER) : null;
  }
  function panelOpen() {
    return !!(panel && !panel.hidden);
  }
  function inPanel(node) {
    return !!(panel && node && (node === panel || (panel.contains && panel.contains(node))));
  }

  function ensurePanel() {
    if (panel && panel.parentNode) return panel;
    panel = document.createElement("div");
    panel.className = "pipeline-plan-tip";
    panel.setAttribute("role", "tooltip");
    panel.hidden = true;
    panelClose = document.createElement("button");
    panelClose.type = "button";
    panelClose.className = "pipeline-plan-tip-close";
    panelClose.setAttribute("aria-label", "Close tooltip");
    panelClose.textContent = "\u00d7";
    panelBody = document.createElement("div");
    panelBody.className = "pipeline-plan-tip-body";
    panel.appendChild(panelClose);
    panel.appendChild(panelBody);
    var host = document.body || document.documentElement;
    if (host && host.appendChild) host.appendChild(panel);
    return panel;
  }

  // The panel owns the live content while it is open. Moving the source's
  // children instead of cloning keeps one set of form controls in the
  // document (no duplicated inputs or ids), and returning them on close
  // restores the hidden source for the next open.
  function restoreContent() {
    if (!moved || !panelBody) {
      moved = false;
      openSource = null;
      return;
    }
    var keep = !!(openSource && openSource.isConnected !== false);
    if (keep && panelBody.querySelectorAll) {
      var forms = panelBody.querySelectorAll("form");
      for (var i = 0; i < forms.length; i++) {
        if (forms[i].reset) {
          try { forms[i].reset(); } catch (error) { /* keep moving */ }
        }
      }
    }
    while (panelBody.firstChild) {
      var node = panelBody.firstChild;
      if (keep && openSource.appendChild) openSource.appendChild(node);
      else panelBody.removeChild(node);
    }
    moved = false;
    openSource = null;
  }

  function panelHasForm() {
    return !!(panelBody && panelBody.querySelector && panelBody.querySelector("form"));
  }

  function firstFocusable() {
    if (!panel || !panel.querySelectorAll) return null;
    var nodes = panel.querySelectorAll("button, input, select, textarea, a[href]");
    for (var i = 0; i < nodes.length; i++) {
      var node = nodes[i];
      if (node.disabled || node.type === "hidden") continue;
      return node;
    }
    return null;
  }

  function setPanelMode(interactive) {
    if (!panel || !panel.setAttribute) return;
    panel.setAttribute("role", interactive ? "dialog" : "tooltip");
    if (interactive) {
      panel.setAttribute("aria-modal", "false");
      var title = panelBody && panelBody.querySelector ? panelBody.querySelector(".pipeline-plan-tip-title") : null;
      if (title && title.textContent) panel.setAttribute("aria-label", String(title.textContent).trim());
    } else {
      if (panel.removeAttribute) {
        panel.removeAttribute("aria-modal");
        panel.removeAttribute("aria-label");
      }
    }
  }

  // Large Plan pages ship tooltip lists as compact JSON in
  // <script type="application/json" data-pipeline-tip-kind="...">.
  // Hydrating on open rebuilds the same semantic elements with DOM
  // textContent (never innerHTML) and drops the visually-hidden plain
  // text fallback once the list is there. Small pages keep their
  // rendered list markup untouched.
  function groupDigits(value) {
    var text = String(value === null || value === undefined ? "" : value);
    if (!/^-?\d+$/.test(text)) return text;
    var negative = text.charAt(0) === "-";
    if (negative) text = text.slice(1);
    var out = "";
    for (var i = 0; i < text.length; i++) {
      if (i > 0 && (text.length - i) % 3 === 0) out += ",";
      out += text.charAt(i);
    }
    return negative ? "-" + out : out;
  }

  function tipElement(tag, className, text) {
    var el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined && text !== null) el.textContent = String(text);
    return el;
  }

  function tipSpace() {
    if (document.createTextNode) return document.createTextNode(" ");
    return tipElement("span", "", " ");
  }

  function tipBuildLocations(list) {
    var ul = tipElement("ul", "pipeline-plan-stock-list");
    if (!list || !list.length) {
      ul.appendChild(tipElement("li", "muted", "None"));
      return ul;
    }
    for (var i = 0; i < list.length; i++) {
      var item = list[i] || {};
      var li = document.createElement("li");
      li.appendChild(tipElement("span", "", item.location));
      li.appendChild(tipSpace());
      li.appendChild(tipElement("span", "pipeline-step-qty", groupDigits(item.quantity)));
      ul.appendChild(li);
    }
    return ul;
  }

  function tipBuildInputs(items) {
    var ul = tipElement("ul", "pipeline-step-inputs pipeline-plan-tip-inputs");
    ul.setAttribute("aria-label", "Inputs");
    for (var i = 0; i < items.length; i++) {
      var item = items[i] || {};
      var li = document.createElement("li");
      var img = document.createElement("img");
      img.setAttribute("src", "https://images.evetech.net/types/" + encodeURIComponent(String(item.productID)) + "/icon?size=32");
      img.setAttribute("width", "20");
      img.setAttribute("height", "20");
      img.setAttribute("alt", "");
      img.setAttribute("loading", "lazy");
      li.appendChild(img);
      li.appendChild(tipElement("span", "", item.name));
      li.appendChild(tipSpace());
      li.appendChild(tipElement("span", "pipeline-step-qty", groupDigits(item.quantity)));
      if (item.liveKnown) {
        li.appendChild(tipSpace());
        li.appendChild(tipElement("small", "", "left " + groupDigits(item.liveQuantity)));
      }
      li.appendChild(tipSpace());
      var producer;
      if (item.made) {
        if (item.producerKey) {
          producer = tipElement("a", "", "made in this plan");
          producer.setAttribute("href", "#pipeline-plan-key-" + encodeURIComponent(String(item.producerKey)));
        } else {
          producer = tipElement("span", "", "made in this plan");
        }
      } else {
        producer = tipElement("span", "pipeline-step-buy", "buy");
      }
      li.appendChild(producer);
      ul.appendChild(li);
    }
    return ul;
  }

  function tipBuildBlockers(blockers) {
    var ul = tipElement("ul", "pipeline-line-blockers");
    ul.setAttribute("role", "note");
    ul.setAttribute("aria-label", "Blockers");
    for (var i = 0; i < blockers.length; i++) {
      ul.appendChild(tipElement("li", "", blockers[i]));
    }
    return ul;
  }

  function tipPartsText(parts, separator, runs) {
    var out = [];
    for (var i = 0; i < (parts || []).length; i++) {
      var part = parts[i] || {};
      var count = Number(part.count);
      var text = "";
      if (count > 1) text += groupDigits(part.count) + (runs ? "*" : " × ");
      text += groupDigits(part.quantity);
      out.push(text);
    }
    return out.join(separator);
  }

  function tipBuildConsumers(consumers) {
    var ul = tipElement("ul", "pipeline-step-inputs pipeline-plan-tip-inputs pipeline-plan-runs-consumers");
    ul.setAttribute("aria-label", "Downstream consumers");
    for (var i = 0; i < consumers.length; i++) {
      var consumer = consumers[i] || {};
      var li = document.createElement("li");
      li.appendChild(tipElement("span", "pipeline-plan-runs-consumer-name", consumer.name));
      li.appendChild(tipSpace());
      li.appendChild(tipElement("span", "pipeline-step-qty", groupDigits(consumer.quantity)));
      if (consumer.lineParts && consumer.lineParts.length) {
        li.appendChild(tipSpace());
        li.appendChild(tipElement("small", "pipeline-plan-runs-lines",
          "material per line " + tipPartsText(consumer.lineParts, " + ", false)));
      }
      if (consumer.runParts && consumer.runParts.length) {
        li.appendChild(tipSpace());
        li.appendChild(tipElement("small", "pipeline-plan-runs-lines pipeline-plan-runs-consumer-runs",
          "gross runs per line " + tipPartsText(consumer.runParts, "+", true)));
      }
      ul.appendChild(li);
    }
    return ul;
  }

  function tipBuildStock(data) {
    var wrap = tipElement("span", "pipeline-plan-stock-breakdown");
    wrap.appendChild(tipElement("span", "pipeline-plan-stock-heading", "Selected on-hand · " + groupDigits(data.onHand)));
    var onHand = tipBuildLocations(data.onHandLocations);
    onHand.setAttribute("aria-label", "Selected on-hand by location");
    wrap.appendChild(onHand);
    wrap.appendChild(tipElement("span", "pipeline-plan-stock-heading", "Selected incoming (unfinished ESI output) · " + groupDigits(data.incoming)));
    var incoming = tipBuildLocations(data.incomingLocations);
    incoming.setAttribute("aria-label", "Selected incoming by location");
    wrap.appendChild(incoming);
    return wrap;
  }

  function tipBuildPilots(data) {
    var ul = tipElement("ul", "pipeline-time-pilots");
    ul.setAttribute("aria-label", "Qualified pilots for " + String(data.label || ""));
    var list = data.pilots || [];
    for (var i = 0; i < list.length; i++) {
      var pilot = list[i] || {};
      var li = tipElement("li", "pipeline-time-pilot-row");
      li.appendChild(tipElement("strong", "pipeline-time-pilot", pilot.name));
      var facts = tipElement("span", "pipeline-time-facts");
      if (pilot.duration) facts.appendChild(tipElement("span", "pipeline-time-fact", pilot.duration));
      if (pilot.slots) facts.appendChild(tipElement("span", "pipeline-time-fact", pilot.slots));
      li.appendChild(facts);
      ul.appendChild(li);
    }
    return ul;
  }

  function tipRemoveFallback(container, kind) {
    if (!container || !container.querySelectorAll) return;
    var fallbacks = container.querySelectorAll("[data-pipeline-tip-fallback]");
    for (var i = fallbacks.length - 1; i >= 0; i--) {
      var fallback = fallbacks[i];
      if (fallback.getAttribute("data-pipeline-tip-fallback") !== kind) continue;
      if (fallback.parentNode) fallback.parentNode.removeChild(fallback);
    }
  }

  function hydrateCompactTip(container) {
    if (!container || !container.querySelectorAll) return;
    var scripts = container.querySelectorAll("script[data-pipeline-tip-kind]");
    for (var i = 0; i < scripts.length; i++) {
      var script = scripts[i];
      var kind = script.getAttribute("data-pipeline-tip-kind");
      var data;
      try {
        data = JSON.parse(String(script.textContent || ""));
      } catch (error) {
        continue;
      }
      var node = null;
      if (kind === "inputs" && Array.isArray(data)) node = tipBuildInputs(data);
      else if (kind === "blockers" && Array.isArray(data)) node = tipBuildBlockers(data);
      else if (kind === "consumers" && Array.isArray(data)) node = tipBuildConsumers(data);
      else if (kind === "stock" && data && typeof data === "object") node = tipBuildStock(data);
      else if (kind === "pilots" && data && Array.isArray(data.pilots)) node = tipBuildPilots(data);
      if (!node || !script.parentNode) continue;
      script.parentNode.insertBefore(node, script);
      script.parentNode.removeChild(script);
      tipRemoveFallback(container, kind);
    }
  }

  function fillPanel(trigger) {
    var id = trigger.getAttribute("aria-describedby");
    var source = id && document.getElementById ? document.getElementById(id) : null;
    var tip = ensurePanel();
    if (!panelBody) return false;
    restoreContent();
    while (panelBody.firstChild) panelBody.removeChild(panelBody.firstChild);
    if (!source) return false;
    openSource = source;
    moved = true;
    while (source.firstChild) panelBody.appendChild(source.firstChild);
    hydrateCompactTip(panelBody);
    if (panelBody.querySelectorAll) {
      var forms = panelBody.querySelectorAll("form");
      for (var i = 0; i < forms.length; i++) forms[i].pipelineTipSource = id;
    }
    if (panel && panel.classList) {
      if (panelBody.querySelector && (panelBody.querySelector(".pipeline-purchase-consumers") || panelBody.querySelector(".pipeline-purchase-breakdown"))) {
        panel.classList.add("pipeline-plan-tip-wide");
      } else {
        panel.classList.remove("pipeline-plan-tip-wide");
      }
    }
    setPanelMode(panelHasForm());
    return !!tip;
  }

  function place(trigger) {
    if (!panel || !trigger || !trigger.getBoundingClientRect) return;
    var margin = 8;
    var gap = 6;
    var rect = trigger.getBoundingClientRect();
    var root = document.documentElement;
    var vw = (typeof window !== "undefined" && window.innerWidth) || (root && root.clientWidth) || 0;
    var vh = (typeof window !== "undefined" && window.innerHeight) || (root && root.clientHeight) || 0;
    var box = panel.getBoundingClientRect ? panel.getBoundingClientRect() : { width: 0, height: 0 };
    var width = box.width || panel.offsetWidth || 0;
    var height = box.height || panel.offsetHeight || 0;
    var left = rect.left;
    var top = rect.bottom + gap;
    var belowFits = !vh || top + height <= vh - margin;
    var aboveTop = rect.top - gap - height;
    var aboveFits = aboveTop >= margin;
    if (!belowFits) {
      if (aboveFits) {
        top = aboveTop;
      } else {
        // Neither vertical side fits without covering the trigger: use the
        // roomier horizontal side when it avoids the trigger altogether.
        var rightEdge = rect.right !== undefined ? rect.right : rect.left + (rect.width || 0);
        var sideTop = rect.top;
        if (vh) {
          if (sideTop + height > vh - margin) sideTop = vh - margin - height;
          if (sideTop < margin) sideTop = margin;
        }
        if (vw && rightEdge + gap + width <= vw - margin) {
          left = rightEdge + gap;
          top = sideTop;
        } else if (rect.left - gap - width >= margin) {
          left = rect.left - gap - width;
          top = sideTop;
        } else {
          top = vh ? Math.max(margin, vh - margin - height) : margin;
        }
      }
    }
    if (width && vw && left + width > vw - margin) left = vw - margin - width;
    if (left < margin) left = margin;
    if (panel.style) {
      panel.style.left = Math.round(Math.max(0, left)) + "px";
      panel.style.top = Math.round(Math.max(0, top)) + "px";
    }
  }

  function open(trigger) {
    if (!trigger) return;
    clearHide();
    if (active === trigger && panelOpen()) {
      place(trigger);
      return;
    }
    if (active && active !== trigger && active.removeAttribute) active.removeAttribute("aria-expanded");
    if (!fillPanel(trigger)) {
      hide();
      return;
    }
    active = trigger;
    panel.hidden = false;
    if (panelHasForm() && trigger.setAttribute) trigger.setAttribute("aria-expanded", "true");
    place(trigger);
  }

  function hide() {
    clearHide();
    restoreContent();
    if (panel) panel.hidden = true;
    if (active && active.removeAttribute) active.removeAttribute("aria-expanded");
    active = null;
  }

  function returnFocus(trigger) {
    if (!trigger || !trigger.focus) return;
    suppressFocusOpen = true;
    try { trigger.focus(); } finally { suppressFocusOpen = false; }
  }

  function focusIn(node) {
    var el = document.activeElement;
    return !!(el && node && (el === node || (node.contains && node.contains(el))));
  }

  function focusHeld() {
    return panelOpen() && (focusIn(panel) || (active && document.activeElement === active));
  }

  function hoverDelay() {
    return panelHasForm() ? INTERACTIVE_HOVER_DELAY : HOVER_DELAY;
  }

  document.addEventListener("pointerdown", function (event) {
    var type = (event && event.pointerType) || "mouse";
    if (type !== "mouse") suppressHoverUntil = now() + 700;
    if (!active) return;
    var target = event && event.target;
    if (!triggerFrom(target) && !inPanel(target)) hide();
  }, true);

  document.addEventListener("mouseover", function (event) {
    if (now() < suppressHoverUntil) return;
    var target = event && event.target;
    if (inPanel(target)) {
      clearHide();
      return;
    }
    var trigger = triggerFrom(target);
    if (trigger) open(trigger);
  });

  document.addEventListener("mouseout", function (event) {
    if (now() < suppressHoverUntil || !active) return;
    var target = event && event.target;
    var related = event && event.relatedTarget;
    var trigger = triggerFrom(target);
    if (trigger && trigger === active) {
      if (related && ((trigger.contains && trigger.contains(related)) || inPanel(related))) return;
      if (focusHeld()) return;
      scheduleHide(hoverDelay());
    } else if (inPanel(target) && !inPanel(related)) {
      if (focusHeld()) return;
      scheduleHide(hoverDelay());
    }
  });

  document.addEventListener("focusin", function (event) {
    var target = event && event.target;
    var trigger = triggerFrom(target);
    if (trigger) {
      if (suppressFocusOpen || now() < suppressHoverUntil) return;
      open(trigger);
      return;
    }
    if (inPanel(target)) {
      clearHide();
      return;
    }
    if (active) hide();
  });

  document.addEventListener("focusout", function (event) {
    if (!active) return;
    var target = event && event.target;
    var related = event && event.relatedTarget;
    var trigger = triggerFrom(target);
    if (trigger === active) {
      if (related && ((trigger.contains && trigger.contains(related)) || inPanel(related))) return;
      hide();
    } else if (inPanel(target)) {
      if (inPanel(related) || (related && triggerFrom(related) === active)) return;
      hide();
    }
  });

  document.addEventListener("click", function (event) {
    var target = event && event.target;
    var trigger = triggerFrom(target);
    if (trigger) {
      // Purchase triggers sit inside table cells/menus; open or close the
      // shared tooltip without following any enclosing control.
      if (event && event.preventDefault) event.preventDefault();
      if (active === trigger && panelOpen()) hide();
      else open(trigger);
      return;
    }
    if (inPanel(target)) {
      if (panelClose && (target === panelClose || (panelClose.contains && panelClose.contains(target)))) {
        var prior = active;
        hide();
        returnFocus(prior);
        return;
      }
      if (target && target.closest && target.closest("a")) hide();
      return;
    }
    if (active) hide();
  });

  document.addEventListener("keydown", function (event) {
    if (!active) return;
    var key = event && event.key;
    if (key === "Tab" && panelOpen() && panelHasForm()) {
      var first = firstFocusable();
      if (first) {
        var current = document.activeElement;
        if (current === active && !event.shiftKey) {
          if (event.preventDefault) event.preventDefault();
          if (first.focus) first.focus();
          return;
        }
        if (event.shiftKey && current === first) {
          if (event.preventDefault) event.preventDefault();
          if (active.focus) active.focus();
          return;
        }
      }
    }
    if (key !== "Escape" && key !== "Esc") return;
    var focusWasPanel = inPanel(document.activeElement);
    var prior = active;
    if (focusWasPanel && event.preventDefault) event.preventDefault();
    hide();
    if (focusWasPanel) returnFocus(prior);
  });

  document.addEventListener("scroll", function (event) {
    if (!active) return;
    if (event && inPanel(event.target)) return;
    hide();
  }, true);

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("resize", function () {
      if (active) hide();
    });
  }

  if (typeof MutationObserver !== "undefined" && document.documentElement) {
    try {
      new MutationObserver(function () {
        if (active && active.isConnected === false) hide();
      }).observe(document.documentElement, { childList: true, subtree: true });
    } catch (error) { /* environment without MutationObserver */ }
  }

  if (typeof window !== "undefined" && window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(function () {
      if (active && active.isConnected === false) hide();
    });
  }
}());
