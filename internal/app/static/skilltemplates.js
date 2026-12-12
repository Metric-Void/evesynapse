// Skill Templates & Skill Check page enhancements. Everything here
// only adds behaviour: every edit is a plain form the browser can
// post without JavaScript (the page then reloads with the outcome as
// a flash); with JavaScript the same forms post through fetch and
// the rows fragment swaps in place, rows drag to reorder with a live
// dependency-aware insertion line, the dialogs open, and the search
// boxes suggest.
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

  // --- Folds: the Import…/Export… buttons open their <details> ----
  function dialogBindings(root) {
    root.addEventListener("click", function (ev) {
      var open = ev.target.closest && ev.target.closest("[data-tmpl-open]");
      if (!open) return;
      var d = document.getElementById(open.getAttribute("data-tmpl-open"));
      if (!d) return;
      d.open = true;
      var f = d.querySelector("textarea, input, button");
      if (f) f.focus();
    });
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
      var imported = document.importNode(fresh, true);
      now.parentNode.replaceChild(imported, now);
      // Every form on the page carries the revision as a hidden
      // input; the swapped fragment carries the current one.
      var rev = imported.getAttribute("data-revision") || "";
      var inputs = editor.querySelectorAll("[data-revision-input]");
      for (var i = 0; i < inputs.length; i++) inputs[i].value = rev;
      clearSelection(editor);
      imported.focus();
      // A fold whose edit succeeded steps aside; a refused edit
      // stays open so the text can be fixed.
      var fold = form.closest ? form.closest("details.tmpl-fold") : null;
      if (fold && res.ok) fold.open = false;
    }).catch(function () { window.location.reload(); });
    return true;
  }

  // --- Drag reorder with a dependency-aware insertion line ---------
  // A row is one skill level, identified by "skill:level". Rows carry
  // data-skill, data-level and data-prereq ("id:lvl id:…", the rows
  // that must sit earlier: the same skill's previous level, or the
  // level-1 prerequisites). A single row may only drop where every
  // prerequisite stays earlier and every dependent later: the line
  // says red where it would break, and the server refuses it too.
  // A dragged range always lands: the server moves each row to its
  // earliest legal gap at or after the line.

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
  // precede this one, in the same notation rowId produces.
  function prereqsOf(li) {
    var out = [];
    (li.getAttribute("data-prereq") || "").split(/\s+/).forEach(function (tok) {
      var at = tok.indexOf(":");
      if (at > 0) out.push(tok.slice(0, at) + ":" + (parseInt(tok.slice(at + 1), 10) || 1));
    });
    return out;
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

  var drag = null; // { ids: [skill ids], set: {} } while dragging
  var anchor = -1; // selection anchor row index

  function clearSelection(editor) {
    var sel = editor.querySelectorAll(".tmpl-row.is-selected");
    for (var i = 0; i < sel.length; i++) sel[i].classList.remove("is-selected");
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

  function initTemplates(editor) {
    if (editor.dataset.tmplBound) return;
    editor.dataset.tmplBound = "1";
    var listEl = editor.querySelector("[data-tmpl-rows]");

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

    dialogBindings(editor);

    // AJAX for every marked form inside the editor.
    editor.addEventListener("submit", function (ev) {
      var form = ev.target.closest ? ev.target.closest("form[data-tmpl-ajax]") : ev.target;
      if (!form || !form.hasAttribute || !form.hasAttribute("data-tmpl-ajax")) return;
      if (!window.fetch) return; // plain post still works
      ev.preventDefault();
      postSwap(form, editor);
    });

    if (!listEl) return;

    // Selection (mousedown updates it; shift extends the range).
    listEl.addEventListener("mousedown", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (!li || ev.target.closest("a,button,input,select,textarea")) return;
      var rows = rowsOf(listEl);
      var idx = rows.indexOf(li);
      if (ev.shiftKey && anchor >= 0) {
        clearSelection(editor);
        var lo = Math.min(anchor, idx), hi = Math.max(anchor, idx);
        for (var i = lo; i <= hi; i++) rows[i].classList.add("is-selected");
      } else {
        clearSelection(editor);
        li.classList.add("is-selected");
        anchor = idx;
      }
    });

    // Insertion line element, parked between rows while dragging.
    var line = document.createElement("li");
    line.className = "tmpl-insert";
    line.setAttribute("aria-hidden", "true");
    var shownGap = -1;

    function showLine(gap, ok) {
      var rows = rowsOf(listEl);
      shownGap = gap;
      line.classList.toggle("bad", !ok);
      if (gap >= rows.length) {
        listEl.appendChild(line);
      } else {
        listEl.insertBefore(line, rows[gap]);
      }
    }
    function hideLine() {
      if (line.parentNode) line.parentNode.removeChild(line);
      shownGap = -1;
    }

    // gapAt maps a pointer y to a gap index among the rows (the
    // line itself is skipped).
    function gapAt(y) {
      var rows = rowsOf(listEl);
      for (var i = 0; i < rows.length; i++) {
        var r = rows[i].getBoundingClientRect();
        if (y < r.top + r.height / 2) return i;
      }
      return rows.length;
    }

    listEl.addEventListener("dragstart", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (!li) return;
      var rows = rowsOf(listEl);
      if (!li.classList.contains("is-selected")) {
        clearSelection(editor);
        li.classList.add("is-selected");
        anchor = rows.indexOf(li);
      }
      var sel = selectionRows(listEl);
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

    // Rows start non-draggable so text stays selectable; arming on
    // mousedown of a row makes the grip feel instant.
    listEl.addEventListener("mousedown", function (ev) {
      var li = ev.target.closest ? ev.target.closest(".tmpl-row") : null;
      if (!li) return;
      li.setAttribute("draggable", "true");
    });

    listEl.addEventListener("dragover", function (ev) {
      if (!drag) return;
      ev.preventDefault();
      if (ev.dataTransfer) {
        // The dropEffect setter is protected to trusted drag events:
        // a synthetic dragover (tests, some assistive tech) throws.
        try { ev.dataTransfer.dropEffect = "move"; } catch (e) {}
      }
      var gap = gapAt(ev.clientY);
      var ok = drag.ids.length === 1 ? gapLegal(listEl, drag.set, gap) : true;
      if (gap !== shownGap || line.classList.contains("bad") !== !ok) showLine(gap, ok);
    });

    listEl.addEventListener("dragleave", function (ev) {
      if (ev.target === listEl && !listEl.contains(ev.relatedTarget)) hideLine();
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

    listEl.addEventListener("drop", function (ev) {
      if (!drag) return;
      ev.preventDefault();
      var gap = shownGap >= 0 ? shownGap : gapAt(ev.clientY);
      if (drag.ids.length === 1 && !gapLegal(listEl, drag.set, gap)) {
        // The line warned red: refuse in place, exactly as the
        // server would, and leave the list untouched.
        drag = null;
        hideLine();
        flashMessage(editor, "A skill cannot move before something it depends on.");
        return;
      }
      hideLine();
      submitReorder(gap);
    });

    listEl.addEventListener("dragend", function () {
      drag = null;
      hideLine();
    });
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
