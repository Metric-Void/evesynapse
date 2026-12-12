// Skill Templates & Skill Check page enhancements. Everything here
// only adds behaviour: every edit is a plain form the browser can
// post without JavaScript (the page then reloads with the outcome as
// a flash); with JavaScript the same forms post through fetch and
// the rows fragment swaps in place, rows drag to reorder with a live
// dependency-aware insertion line, hovering a row lights up what it
// needs, the import/export dialogs open, and the search boxes
// suggest. Every list-event binds on the editor section (delegated):
// an edit swaps the whole rows block, and listeners bound to the old
// rows would vanish with it — that is why dragging once used to stop
// working after any edit.
(function () {
  "use strict";

  // --- A compact suggest box, same feed and shape as the app's ----
  function attachSuggest(input, list, urlFor, onPick) {
    if (!input || !list || !window.fetch) return;
    if (input.dataset.suggestBound) return;
    input.dataset.suggestBound = "1";
    var items = [], sel = -1, timer = null, seq = 0;

    function close() {
      seq++;
      if (timer) window.clearTimeout(timer);
      timer = null;
      list.hidden = true;
      list.innerHTML = "";
      items = [];
      sel = -1;
      input.setAttribute("aria-expanded", "false");
    }
    function paint() {
      list.innerHTML = "";
      items.forEach(function (it, i) {
        var li = document.createElement("li");
        var name = document.createElement("span");
        name.textContent = it.name;
        li.appendChild(name);
        if (it.label) {
          var lab = document.createElement("span");
          lab.className = "sug-label";
          lab.textContent = it.label;
          li.appendChild(lab);
        }
        if (i === sel) li.className = "sel";
        // mousedown fires before the input's blur, so the pick
        // lands before anything can close the list.
        li.addEventListener("mousedown", function (ev) {
          ev.preventDefault();
          close();
          onPick(it, input);
        });
        list.appendChild(li);
      });
      list.hidden = items.length === 0;
      input.setAttribute("aria-expanded", items.length ? "true" : "false");
    }
    function ask(q) {
      var mine = ++seq;
      fetch(urlFor(q), { headers: { Accept: "application/json" } })
        .then(function (r) { return r.ok ? r.json() : []; })
        .then(function (rows) {
          if (mine !== seq || input.value.trim() !== q) return;
          items = Array.isArray(rows) ? rows : [];
          sel = items.length ? 0 : -1;
          paint();
        })
        .catch(function () { close(); });
    }
    input.addEventListener("input", function () {
      var q = input.value.trim();
      if (timer) window.clearTimeout(timer);
      if (q.length < 2) { close(); return; }
      timer = setTimeout(function () { ask(q); }, 150);
    });
    input.addEventListener("keydown", function (ev) {
      if (list.hidden || !items.length) return;
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        sel = (sel + (ev.key === "ArrowDown" ? 1 : items.length - 1)) % items.length;
        paint();
      } else if (ev.key === "Enter" && sel >= 0) {
        ev.preventDefault();
        var it = items[sel];
        close();
        onPick(it, input);
      } else if (ev.key === "Escape") {
        close();
      }
    });
    input.addEventListener("blur", function () { setTimeout(close, 120); });
  }

  // --- Rows: one skill level each, identified by "skill:level" ----
  function rowsOf(listEl) {
    var out = [];
    var kids = listEl.children;
    for (var i = 0; i < kids.length; i++) {
      if (kids[i].classList && kids[i].classList.contains("tmpl-row")) out.push(kids[i]);
    }
    return out;
  }

  function rowId(li) {
    return li.getAttribute("data-skill") + ":" + (li.getAttribute("data-level") || "1");
  }

  // prereqsOf returns the "id:level" tokens of the rows that must
  // precede this one (the same skill's previous level, or the
  // level-1 prerequisites), in the notation rowId produces.
  function prereqsOf(li) {
    var out = [];
    (li.getAttribute("data-prereq") || "").split(/\s+/).forEach(function (tok) {
      var at = tok.indexOf(":");
      if (at > 0) out.push(tok.slice(0, at) + ":" + (parseInt(tok.slice(at + 1), 10) || 1));
    });
    return out;
  }

  // --- Selection and drag state (one editor per page) -------------
  var drag = null; // { ids: [row ids], set: {} } while dragging
  var anchor = -1; // selection anchor row index
  var line = document.createElement("li"); // the insertion line
  line.className = "tmpl-insert";
  line.setAttribute("aria-hidden", "true");
  var shownGap = -1;

  function clearSelection(editor) {
    var sel = editor.querySelectorAll(".tmpl-row.is-selected");
    for (var i = 0; i < sel.length; i++) sel[i].classList.remove("is-selected");
    var pre = editor.querySelectorAll(".tmpl-row.is-pre");
    for (i = 0; i < pre.length; i++) pre[i].classList.remove("is-pre");
    anchor = -1;
  }

  function selectionRows(listEl) {
    var rows = rowsOf(listEl);
    var out = [];
    for (var i = 0; i < rows.length; i++) {
      if (rows[i].classList.contains("is-selected")) out.push(rows[i]);
    }
    return out;
  }

  // The insertion line is an absolutely positioned overlay inside
  // the (position: relative) list: showing it never reflows the
  // rows below, so the page does not jump mid-drag.
  function showLine(listEl, gap, ok) {
    var rows = rowsOf(listEl);
    var lr = listEl.getBoundingClientRect();
    var top = 0;
    if (rows.length) {
      top = gap >= rows.length
        ? rows[rows.length - 1].getBoundingClientRect().bottom - lr.top
        : rows[gap].getBoundingClientRect().top - lr.top;
    }
    line.style.top = (top - 1) + "px";
    line.classList.toggle("bad", !ok);
    if (line.parentNode !== listEl) listEl.appendChild(line);
    shownGap = gap;
  }
  function hideLine() {
    if (line.parentNode) line.parentNode.removeChild(line);
    shownGap = -1;
  }

  // gapAt maps a pointer y to a gap index among the rows.
  function gapAt(listEl, y) {
    var rows = rowsOf(listEl);
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i].getBoundingClientRect();
      if (y < r.top + r.height / 2) return i;
    }
    return rows.length;
  }

  // gapLegal reports whether dropping movedIds (the selected rows,
  // in list order) at `gap` (an index among all rows, dragged ones
  // included) leaves every prerequisite before its dependent. The
  // dragged rows lift out first, so the insertion point in the rest
  // is the gap minus the dragged rows it spans — the same translation
  // the server's dropOrder makes.
  function gapLegal(listEl, movedSet, gap) {
    var rows = rowsOf(listEl);
    var rest = [], moved = [], gapPos = 0;
    for (var i = 0; i < rows.length; i++) {
      if (movedSet[rowId(rows[i])]) {
        moved.push(rows[i]);
        continue;
      }
      if (i < gap) gapPos++; // rest rows that stay before the drop
      rest.push(rows[i]);
    }
    var cand = rest.slice(0, gapPos).concat(moved, rest.slice(gapPos));
    var pos = {};
    for (i = 0; i < cand.length; i++) pos[rowId(cand[i])] = i;
    for (i = 0; i < cand.length; i++) {
      var ps = prereqsOf(cand[i]);
      for (var j = 0; j < ps.length; j++) {
        var p = pos[ps[j]];
        if (p !== undefined && p >= i) return false;
      }
    }
    return true;
  }

  // --- Export text, assembled from the rows as they stand ---------
  // The rows are the current truth even mid-session (a swap replaces
  // the block); building here means the dialog can never show a
  // stale copy. Roman matches the server's EVEMon export.
  var ROMAN = ["", "I", "II", "III", "IV", "V"];
  function exportTextFrom(editor, format) {
    var list = editor.querySelector("[data-tmpl-rows]");
    if (!list) return "";
    var lines = rowsOf(list).map(function (r) {
      var a = r.querySelector(".tmpl-name a") || r.querySelector(".tmpl-name");
      var name = a ? (a.textContent || "").trim() : "";
      var lvl = parseInt(r.getAttribute("data-level"), 10) || 1;
      return name + " " + (format === "evemon" ? ROMAN[lvl] : String(lvl));
    });
    return lines.length ? lines.join("\n") + "\n" : "";
  }
  function refreshExport(editor) {
    var ta = document.getElementById("tmpl-export-text");
    if (!ta) return;
    var sel = document.getElementById("tmpl-export-fmt");
    var text = exportTextFrom(editor, sel && sel.value === "evemon" ? "evemon" : "default");
    ta.value = text;
    // The shell's copy handler reads data-copy-text (a textarea's
    // textContent would keep whatever it first rendered).
    var btn = document.getElementById("tmpl-export-copy");
    if (btn) btn.setAttribute("data-copy-text", text);
  }

  // --- Fragment post: send a form, swap the rows block -------------
  function postSwap(form, editor) {
    if (!window.fetch) return false;
    var body = new FormData(form);
    fetch(form.action, {
      method: "POST",
      body: body,
      headers: { "X-Requested-With": "XMLHttpRequest" },
      credentials: "same-origin"
    }).then(function (resp) {
      return resp.text().then(function (html) {
        return { ok: resp.ok, html: html };
      });
    }).then(function (res) {
      var doc = new DOMParser().parseFromString(res.html, "text/html");
      var fresh = doc.querySelector("[data-tmpl-edited]");
      var now = editor.querySelector("[data-tmpl-edited]");
      if (!fresh || !now) { window.location.reload(); return; }
      hideLine();
      drag = null;
      var imported = document.importNode(fresh, true);
      now.parentNode.replaceChild(imported, now);
      // Every form on the page carries the revision as a hidden
      // input; the swapped fragment carries the current one.
      var rev = imported.getAttribute("data-revision") || "";
      var inputs = editor.querySelectorAll("[data-revision-input]");
      for (var i = 0; i < inputs.length; i++) inputs[i].value = rev;
      clearSelection(editor);
      // focus() without the scroll: the block is often off-screen,
      // and yanking the viewport to it is the page "jumping".
      imported.focus({ preventScroll: true });
      refreshExport(editor);
      // A dialog whose edit succeeded steps aside; a refused edit
      // stays open so the text can be fixed.
      var dialog = form.closest ? form.closest("dialog") : null;
      if (dialog && res.ok && dialog.open) dialog.close();
    }).catch(function () { window.location.reload(); });
    return true;
  }

  function flashMessage(editor, text) {
    var block = editor.querySelector("[data-tmpl-edited]");
    if (!block) return;
    var p = block.querySelector(".tmpl-msg");
    if (!p) {
      p = document.createElement("p");
      p.className = "tmpl-msg";
      p.setAttribute("role", "status");
      block.insertBefore(p, block.firstChild);
    }
    p.textContent = text;
  }

  function initTemplates(editor) {
    if (editor.dataset.tmplBound) return;
    editor.dataset.tmplBound = "1";
    function listEl() { return editor.querySelector("[data-tmpl-rows]"); }

    // Suggest in the add box: a pick runs the page's own search,
    // which offers the level picker as usual.
    attachSuggest(
      editor.querySelector("#tmpl-q"),
      editor.querySelector("#tmpl-suggest"),
      function (q) { return "/items/search.json?pool=skills&q=" + encodeURIComponent(q); },
      function (it, input) {
        input.value = it.name;
        if (input.form) input.form.submit();
      });

    // AJAX for every marked form inside the editor.
    editor.addEventListener("submit", function (ev) {
      var form = ev.target.closest ? ev.target.closest("form[data-tmpl-ajax]") : ev.target;
      if (!form || !form.hasAttribute || !form.hasAttribute("data-tmpl-ajax")) return;
      if (!window.fetch) return; // plain post still works
      ev.preventDefault();
      postSwap(form, editor);
    });

    // --- Hover: light the row, dim the rows it needs earlier -----
    var hovered = null;
    function clearPre() {
      var pres = editor.querySelectorAll(".tmpl-row.is-pre");
      for (var i = 0; i < pres.length; i++) pres[i].classList.remove("is-pre");
    }
    function highlightPre(list, li) {
      prereqsOf(li).forEach(function (tok) {
        var rows = rowsOf(list);
        for (var i = 0; i < rows.length; i++) {
          if (rowId(rows[i]) === tok) rows[i].classList.add("is-pre");
        }
      });
    }
    editor.addEventListener("mouseover", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (li === hovered) return;
      hovered = li;
      clearPre();
      if (!li) return;
      var list = listEl();
      if (!list || !list.contains(li)) { hovered = null; return; }
      highlightPre(list, li);
    });
    editor.addEventListener("mouseleave", function () { hovered = null; clearPre(); });

    // --- Selection (mousedown updates it; shift extends) ----------
    editor.addEventListener("mousedown", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (!li) return;
      // Rows start non-draggable so text stays selectable; arming on
      // mousedown of a row makes the grip feel instant.
      li.setAttribute("draggable", "true");
      var list = listEl();
      if (!list || !list.contains(li)) return;
      if (ev.target.closest("a,button,input,select,textarea")) return;
      var rows = rowsOf(list);
      var idx = rows.indexOf(li);
      if (ev.shiftKey && anchor >= 0) {
        // Read the anchor before clearing: clearSelection resets it.
        var from = anchor;
        clearSelection(editor);
        var lo = Math.min(from, idx), hi = Math.max(from, idx);
        for (var i = lo; i <= hi; i++) rows[i].classList.add("is-selected");
        anchor = from;
      } else {
        clearSelection(editor);
        li.classList.add("is-selected");
        anchor = idx;
      }
      // The click cleared the hover highlight too; put it back while
      // the pointer is still on the row.
      clearPre();
      highlightPre(list, li);
    });

    editor.addEventListener("dragstart", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (!li) return;
      var list = listEl();
      if (!list || !list.contains(li)) return;
      var rows = rowsOf(list);
      if (!li.classList.contains("is-selected")) {
        clearSelection(editor);
        li.classList.add("is-selected");
        anchor = rows.indexOf(li);
      }
      var sel = selectionRows(list);
      var ids = [], set = {};
      for (var i = 0; i < sel.length; i++) {
        var id = rowId(sel[i]);
        ids.push(id);
        set[id] = true;
      }
      drag = { ids: ids, set: set };
      for (i = 0; i < rows.length; i++) rows[i].draggable = true;
      if (ev.dataTransfer) {
        ev.dataTransfer.effectAllowed = "move";
        try { ev.dataTransfer.setData("text/plain", ids.join(",")); } catch (e) {}
      }
    });

    editor.addEventListener("dragover", function (ev) {
      if (!drag) return;
      var list = listEl();
      if (!list || !list.contains(ev.target)) return;
      ev.preventDefault();
      if (ev.dataTransfer) {
        // The dropEffect setter is protected to trusted drag events:
        // a synthetic dragover (tests, some assistive tech) throws.
        try { ev.dataTransfer.dropEffect = "move"; } catch (e) {}
      }
      var gap = gapAt(list, ev.clientY);
      var ok = drag.ids.length === 1 ? gapLegal(list, drag.set, gap) : true;
      if (gap !== shownGap || line.classList.contains("bad") !== !ok) showLine(list, gap, ok);
    });

    editor.addEventListener("dragleave", function (ev) {
      var list = listEl();
      if (list && ev.target === list && !list.contains(ev.relatedTarget)) hideLine();
    });

    function submitReorder(gap) {
      var moved = drag ? drag.ids.slice() : [];
      drag = null;
      if (!moved.length) return;
      var block = editor.querySelector("[data-tmpl-edited]");
      var form = document.createElement("form");
      form.method = "post";
      form.action = "/skills/templates/reorder";
      function field(name, value) {
        var i = document.createElement("input");
        i.type = "hidden";
        i.name = name;
        i.value = value;
        form.appendChild(i);
      }
      field("template", block.getAttribute("data-template") || "0");
      field("revision", block.getAttribute("data-revision") || "0");
      field("moved", moved.join(","));
      field("gap", String(gap));
      editor.appendChild(form);
      postSwap(form, editor);
      form.remove();
    }

    editor.addEventListener("drop", function (ev) {
      if (!drag) return;
      var list = listEl();
      if (!list || !list.contains(ev.target)) return;
      ev.preventDefault();
      var gap = shownGap >= 0 ? shownGap : gapAt(list, ev.clientY);
      if (drag.ids.length === 1 && !gapLegal(list, drag.set, gap)) {
        // The line warned red: refuse in place, exactly as the
        // server would, and leave the list untouched.
        drag = null;
        hideLine();
        flashMessage(editor, "A row cannot move before something it depends on.");
        return;
      }
      hideLine();
      submitReorder(gap);
    });

    editor.addEventListener("dragend", function () {
      drag = null;
      hideLine();
    });

    // --- Import/export dialogs: native <dialog>, opened here. -----
    // (The shell's data-open-modal serves the popover-backdrop
    // pattern; these are showModal dialogs, like the fitting page's
    // delete confirmation.)
    editor.addEventListener("click", function (ev) {
      var opener = ev.target.closest ? ev.target.closest("[data-tmpl-dialog]") : null;
      if (!opener) return;
      var id = opener.getAttribute("data-tmpl-dialog");
      var dialog = document.getElementById(id);
      if (!dialog || typeof dialog.showModal !== "function") return;
      if (id === "tmpl-export-dialog") refreshExport(editor);
      if (!dialog.open) dialog.showModal();
    });

    // The export textarea follows the format pick; the copy button
    // carries the same text.
    var fmt = document.getElementById("tmpl-export-fmt");
    if (fmt) fmt.addEventListener("change", function () { refreshExport(editor); });
    refreshExport(editor);
  }

  // --- Skill Check page -------------------------------------------
  function initCheck(root) {
    var form = root.querySelector(".ck-form");
    var source = form && form.querySelector("[data-ck-source]");
    if (!source) return;
    if (form.dataset.ckBound) return;
    form.dataset.ckBound = "1";

    // The source select answers with exactly one more control: the
    // template dropdown or the item search box. (A picked blueprint
    // adds the operation dropdown below, server-rendered.)
    function toggleFields() {
      var v = source.value;
      var fields = form.querySelectorAll("[data-ck-field]");
      for (var i = 0; i < fields.length; i++) {
        fields[i].hidden = fields[i].getAttribute("data-ck-field") !== v;
      }
    }
    source.addEventListener("change", toggleFields);
    toggleFields();

    attachSuggest(
      root.querySelector("#ck-q"),
      root.querySelector("#ck-suggest"),
      function (q) {
        return "/items/search.json?pool=items&q=" + encodeURIComponent(q);
      },
      function (it) {
        window.location.href = "/skills/check?source=item&item=" + encodeURIComponent(it.id);
      });

    var act = root.querySelector("[data-ck-submit]");
    if (act && act.form) {
      act.addEventListener("change", function () { act.form.submit(); });
    }
  }

  // --- Boot --------------------------------------------------------
  // A full page load never dispatches content-ready (only swaps
  // do), so run once for the document as it stands, then for every
  // swap that brings these pages back. The per-page init guards
  // keep a swap reboot and the initial run from binding twice.
  function boot(root) {
    var editor = root.querySelector("[data-tmpl-editor]");
    if (editor) initTemplates(editor);
    initCheck(root);
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { boot(document); });
  } else {
    boot(document);
  }
  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(boot);
  }
})();
