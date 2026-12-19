// EveSynapse: My Structures facility dialog, exact rig slot search and
// hull/system-aware industry service choices.
// The dialog is server-rendered open (data-st-dialog[open]) for Add New,
// Edit, Map and ?structure_id= links; this upgrades it to a modal and
// wires the close controls.
//
// Each rig slot is one compact row: the label, then a searchable selector
// that shows the selected rig's name (or "None" as its placeholder).
// Focusing a slot opens the list with None already in it, so a slot can be
// emptied without typing. Typing 2–120 characters searches rigs by name
// for the selected hull; the dropdown lists None first, then the matching
// rigs, each with the bonus families it applies to. A pick sets the hidden
// type ID fallback input, shows the rig name in the box and shows its
// families under it; None clears the slot. Typed text is only a draft: an
// unconfirmed search never changes the saved slot, and blurring or
// pressing Escape puts the saved selection back. A filled slot always
// saves as an exact fit, so picking a rig ticks exact_fit, emptying the
// last slot leaves it as it was, and unticking it with a slot filled is
// refused with a note.
//
// Changing the hull or the system refreshes the industry service choices
// from the server, keeping every choice that is still valid and reporting
// the ones that are no longer available instead of dropping them quietly.
(function () {
  "use strict";

  var SEARCH_URL = "/industry/structures/rigs/search";
  var SERVICE_URL = "/industry/structures/services/options";
  var TYPING_DELAY = 180;
  var SYSTEM_DELAY = 400;
  var NONE = { TypeID: 0, Name: "None", Families: "" };

  // The endpoints answer with Go field names; accept the lower-case
  // spelling too so a rename cannot empty the list silently.
  function field(value, upper, lower) {
    if (!value || typeof value !== "object") return undefined;
    return value[upper] !== undefined ? value[upper] : value[lower];
  }

  function text(value) {
    return typeof value === "string" ? value.trim() : "";
  }

  function closeDialog(dialog) {
    if (typeof dialog.close === "function" && dialog.open) {
      dialog.close();
    } else {
      dialog.removeAttribute("open");
    }
  }

  function initDialog() {
    var dialog = document.querySelector("[data-st-dialog]");
    if (!dialog || dialog.dataset.stDialogInit) return;
    dialog.dataset.stDialogInit = "1";

    if (dialog.hasAttribute("open")) {
      if (typeof dialog.showModal === "function") {
        // The server rendered it open in the page flow; make it modal.
        dialog.removeAttribute("open");
        try {
          dialog.showModal();
        } catch (err) {
          dialog.setAttribute("open", "");
        }
      }
    }

    dialog.addEventListener("click", function (event) {
      // A click on the dialog box itself, outside its own box, is a
      // click on the backdrop; a click in its padding is not.
      if (event.target === dialog) {
        var box = dialog.getBoundingClientRect();
        var outside = event.clientX < box.left || event.clientX > box.right ||
          event.clientY < box.top || event.clientY > box.bottom;
        if (outside) closeDialog(dialog);
        return;
      }
      var closer = event.target.closest("[data-st-close]");
      if (!closer) return;
      // Cancel is a link so it works without JavaScript.
      if (closer.tagName === "A") event.preventDefault();
      closeDialog(dialog);
    });
  }

  function slotValues(form) {
    return Array.prototype.map.call(
      form.querySelectorAll('[name="rig_slot"]'),
      function (input) { return input.value.trim(); }
    );
  }

  // The server saves an exact fit whenever a slot is filled or the box is
  // ticked, so the box follows the slots: picking a rig ticks it, clearing
  // the last rig leaves it as it was, and unticking it while a slot is
  // filled is refused with a note. The field is never disabled, so the form
  // still posts exactly what is on screen.
  function syncExactFit(form) {
    var exact = form.querySelector("[data-exact-fit]");
    var note = form.querySelector("[data-exact-note]");
    if (!exact) return;
    var filled = slotValues(form).some(function (value) { return value !== ""; });
    if (filled && !exact.checked) {
      exact.checked = true;
      if (note) note.hidden = false;
      return;
    }
    if (note) note.hidden = true;
  }

  function currentHull(form) {
    var hullSelect = form.querySelector('[name="hull"]');
    return (hullSelect && hullSelect.value) || form.dataset.hull || "";
  }

  function readRig(value) {
    var id = field(value, "TypeID", "typeID");
    var name = text(field(value, "Name", "name"));
    if ((id === undefined || id === null) && !name) return null;
    return {
      TypeID: Number(id) || 0,
      Name: name,
      Families: text(field(value, "Families", "families")),
    };
  }

  function initSlot(form, group) {
    var idInput = group.querySelector('[name="rig_slot"]');
    var box = group.querySelector("[data-rig-query]");
    var list = group.querySelector("[data-rig-results]");
    var current = group.querySelector("[data-rig-current]");
    var fam = group.querySelector("[data-rig-families]");
    if (!idInput || !box || !list) return;

    // The server rendered the box with the saved rig's name, so an
    // empty box next to a filled type ID means "no name known".
    var selectedName = idInput.value.trim() !== "" ? box.value.trim() : "";
    // The server hides the families line for an empty slot.
    var selectedFamilies = fam && !fam.hidden ? text(fam.textContent) : "";
    var items = [];
    var active = -1;
    var seq = 0;
    var timer = null;
    // The query the open list answers; null while it is not a search.
    var asked = null;

    function setSlot(id, name, families) {
      idInput.value = id ? String(id) : "";
      selectedName = name || "";
      selectedFamilies = id ? (families || "") : "";
      if (current) {
        current.textContent = selectedName || NONE.Name;
        current.classList.toggle("st-rig-set", !!selectedName);
      }
      if (fam) {
        fam.textContent = selectedFamilies;
        fam.hidden = !selectedFamilies;
      }
      syncExactFit(form);
    }

    // The box is the visible selection: show the rig's name, or fall
    // back to the "None" placeholder when the slot is empty. Draft text
    // never reaches the hidden type ID, so blurring or Escape restores
    // the saved rig instead of losing it.
    function showSelection() {
      box.value = selectedName;
    }

    function closeList() {
      seq++;
      asked = null;
      if (timer) {
        window.clearTimeout(timer);
        timer = null;
      }
      items = [];
      active = -1;
      list.replaceChildren();
      list.hidden = true;
      box.setAttribute("aria-expanded", "false");
      box.removeAttribute("aria-activedescendant");
    }

    // A message row: nothing to pick, so it is not an option.
    function note(message) {
      seq++;
      asked = null;
      items = [];
      active = -1;
      var row = document.createElement("li");
      row.className = "st-rig-none";
      row.setAttribute("role", "presentation");
      row.textContent = message;
      list.replaceChildren(row);
      list.hidden = false;
      box.setAttribute("aria-expanded", "true");
      box.removeAttribute("aria-activedescendant");
    }

    function paint() {
      list.replaceChildren();
      items.forEach(function (rig, index) {
        var row = document.createElement("li");
        row.id = list.id + "-o" + index;
        row.setAttribute("role", "option");
        row.setAttribute("aria-selected", index === active ? "true" : "false");
        if (index === active) row.className = "sel";
        if (!rig.TypeID) row.classList.add("st-rig-none-opt");
        var name = document.createElement("span");
        name.className = "st-rig-opt-name";
        name.textContent = rig.Name;
        row.appendChild(name);
        if (rig.Families) {
          // The applicable families travel with the option, so the
          // choice is made on facts rather than on the rig's name.
          var families = document.createElement("span");
          families.className = "st-rig-opt-fam";
          families.textContent = rig.Families;
          row.appendChild(families);
        }
        // mousedown, not click: it lands before the input's blur,
        // so the pick is not lost to the list closing.
        row.addEventListener("mousedown", function (event) {
          event.preventDefault();
          pick(index);
        });
        // Touch: a tap selects without stealing the scroll.
        row.addEventListener("touchstart", function (event) {
          event.preventDefault();
          pick(index);
        }, { passive: false });
        list.appendChild(row);
      });
      var highlighted = active >= 0 ? list.children[active] : null;
      if (highlighted) box.setAttribute("aria-activedescendant", highlighted.id);
      else box.removeAttribute("aria-activedescendant");
      list.hidden = items.length === 0;
      box.setAttribute("aria-expanded", items.length ? "true" : "false");
    }

    function pick(index) {
      var rig = items[index];
      if (!rig) return;
      setSlot(rig.TypeID, rig.TypeID ? rig.Name : "", rig.Families);
      showSelection();
      closeList();
    }

    // None on its own, with no request: an empty slot is one click away
    // and an existing selection can be cleared without typing.
    function openNone() {
      if (timer) {
        window.clearTimeout(timer);
        timer = null;
      }
      seq++;
      asked = null;
      items = [NONE];
      active = -1;
      paint();
    }

    function search() {
      var query = box.value.trim();
      if (query.length < 2 || query.length > 120) {
        closeList();
        return;
      }
      var requestSeq = ++seq;
      asked = query;
      var url = SEARCH_URL + "?hull=" + encodeURIComponent(currentHull(form)) + "&q=" + encodeURIComponent(query);
      fetch(url, { headers: { "Accept": "application/json" } }).then(function (response) {
        if (!response.ok) throw new Error("search failed");
        return response.json();
      }).then(function (rigs) {
        // Dropped if the list closed or the box was typed past.
        if (requestSeq !== seq || box.value.trim() !== query) return;
        var matches = (Array.isArray(rigs) ? rigs : []).map(readRig).filter(Boolean);
        if (!matches.length) {
          note("No matching rigs for this hull size.");
          return;
        }
        // None first, so a slot can always be emptied from the list.
        items = [NONE].concat(matches);
        active = -1;
        paint();
      }).catch(function () {
        if (requestSeq !== seq) return;
        note("Rig search failed. Try again.");
      });
    }

    function queueSearch() {
      if (timer) window.clearTimeout(timer);
      timer = window.setTimeout(function () {
        timer = null;
        search();
      }, TYPING_DELAY);
    }

    box.addEventListener("input", function () {
      // Typed text is a draft, not a selection: the saved slot stands
      // until a pick replaces it.
      asked = null;
      queueSearch();
    });

    box.addEventListener("focus", function () {
      // An existing selection is replaced by typing over it.
      if (selectedName && box.value === selectedName) box.select();
      openNone();
    });

    // Every option is picked on mousedown, so the box keeps focus and a
    // later click fires no new focus event: a click on the already
    // focused, closed selector has to reopen None itself. The first click
    // of a fresh focus has already opened the list, so this does nothing
    // there, and it never dismisses an open list or touches a draft.
    box.addEventListener("click", function () {
      if (!list.hidden || box.value !== selectedName) return;
      if (selectedName) box.select();
      openNone();
    });

    box.addEventListener("keydown", function (event) {
      if (event.key === "Escape") {
        event.preventDefault();
        closeList();
        showSelection();
        return;
      }
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        if (!items.length) {
          openNone();
          return;
        }
        var down = event.key === "ArrowDown";
        if (active < 0) active = down ? 0 : items.length - 1;
        else active = (active + (down ? 1 : -1) + items.length) % items.length;
        paint();
        return;
      }
      if (event.key === "Enter") {
        // Enter never submits the facility form from a rig box.
        event.preventDefault();
        if (items.length && asked !== null && asked === box.value.trim()) {
          // Default to the first rig, not None: Enter should not
          // silently empty a slot. A highlighted None still clears it,
          // and None alone is only picked deliberately.
          var index = active >= 0 ? active : (items.length > 1 ? 1 : -1);
          if (index >= 0) pick(index);
          else {
            closeList();
            showSelection();
          }
          return;
        }
        if (timer) {
          window.clearTimeout(timer);
          timer = null;
        }
        search();
      }
    });

    box.addEventListener("blur", function () {
      closeList();
      // Typed-but-unpicked text is not a selection: show the slot again.
      showSelection();
    });

    return { close: closeList };
  }

  // The unbound warning follows the ESI location choice.
  function initUnbound(form) {
    var select = form.querySelector('[name="structure_id"]');
    var note = form.querySelector("[data-st-unbound]");
    if (!select || !note) return;
    select.addEventListener("change", function () {
      note.hidden = select.value !== "";
    });
  }

  function readService(value) {
    var id = field(value, "ID", "id");
    if (id === undefined || id === null || id === "") return null;
    return {
      ID: String(id),
      Name: text(field(value, "Name", "name")) || ("Service #" + id),
      Selected: !!field(value, "Selected", "selected"),
      Disabled: !!field(value, "Disabled", "disabled"),
      Warning: text(field(value, "Warning", "warning")),
    };
  }

  // Hull and system decide which industry services a facility can run,
  // so the choices are refreshed from the server when either changes.
  // Every choice that is still valid is kept; a stale or failed answer
  // leaves the list, and everything saved in it, exactly as it was.
  function initServices(form) {
    var list = form.querySelector("[data-service-list]");
    var status = form.querySelector("[data-service-status]");
    var fail = form.querySelector("[data-service-error]");
    var hull = form.querySelector('[name="hull"]');
    var system = form.querySelector('[name="system"]');
    if (!list || !hull || !system) return;

    var seq = 0;
    var timer = null;

    function say(element, message) {
      if (!element) return;
      element.textContent = message || "";
      element.hidden = !message;
    }

    function key() {
      return (hull.value || "") + "\n" + system.value.trim();
    }

    // The server-rendered list already answers the form as it arrived.
    var renderedKey = key();

    function checkedNames() {
      var names = {};
      list.querySelectorAll('input[name="service"]').forEach(function (input) {
        if (!input.checked) return;
        var label = input.closest("label");
        var labelText = label ? text(label.textContent.replace(/\s+/g, " ")) : "";
        names[input.value] = labelText || ("Service #" + input.value);
      });
      return names;
    }

    function serviceRow(option, checked) {
      var row = document.createElement("div");
      row.className = "st-service";
      var label = document.createElement("label");
      label.className = "st-check";
      var input = document.createElement("input");
      input.type = "checkbox";
      input.name = "service";
      input.value = option.ID;
      input.checked = checked;
      if (option.Disabled) input.disabled = true;
      label.appendChild(input);
      label.appendChild(document.createTextNode(" " + option.Name));
      row.appendChild(label);
      if (option.Warning) {
        var warning = document.createElement("small");
        warning.className = "field-hint st-sub";
        warning.textContent = option.Warning;
        row.appendChild(warning);
      }
      return row;
    }

    function render(options) {
      var kept = checkedNames();
      var seen = {};
      var unavailable = [];
      var fragment = document.createDocumentFragment();

      options.forEach(function (raw) {
        var option = readService(raw);
        if (!option) return;
        seen[option.ID] = true;
        var checked = !!kept[option.ID] || option.Selected;
        fragment.appendChild(serviceRow(option, checked));
        // A disabled checkbox is not submitted, so say what that costs.
        if (checked && option.Disabled) unavailable.push(option.Name);
      });

      Object.keys(kept).forEach(function (id) {
        if (!seen[id]) unavailable.push(kept[id]);
      });

      if (!fragment.childNodes.length) {
        var empty = document.createElement("p");
        empty.className = "field-hint";
        empty.textContent = "No compatible industry services are listed in the stored SDE.";
        fragment.appendChild(empty);
      }

      list.replaceChildren(fragment);
      say(fail, "");
      say(status, unavailable.length
        ? "Not available for this hull or system, and not saved: " + unavailable.join(", ") + "."
        : "");
    }

    function load() {
      var requestKey = key();
      // Nothing to fetch while the list already answers these values.
      if (requestKey === renderedKey) return;
      var requestSeq = ++seq;
      if (timer) {
        window.clearTimeout(timer);
        timer = null;
      }
      list.setAttribute("aria-busy", "true");
      say(fail, "");
      say(status, "Updating industry services…");
      var url = SERVICE_URL + "?hull=" + encodeURIComponent(hull.value || "") +
        "&system=" + encodeURIComponent(system.value.trim());
      fetch(url, { headers: { "Accept": "application/json" } }).then(function (response) {
        if (!response.ok) throw new Error("service options unavailable");
        return response.json();
      }).then(function (payload) {
        // Dropped if a newer hull or system owns the list now.
        if (requestSeq !== seq || !form.isConnected) return;
        var options = Array.isArray(payload) ? payload
          : (payload && Array.isArray(payload.Options) ? payload.Options : null);
        if (!options) throw new Error("unexpected service options");
        renderedKey = requestKey;
        list.removeAttribute("aria-busy");
        render(options);
      }).catch(function () {
        // A stale or failed answer changes nothing: the rendered
        // choices, saved or freshly ticked, stay as they are.
        if (requestSeq !== seq) return;
        list.removeAttribute("aria-busy");
        say(status, "");
        say(fail, "Industry services could not be refreshed for this hull and system. The current choices are unchanged; change the field again to retry.");
      });
    }

    function queue() {
      if (timer) window.clearTimeout(timer);
      timer = window.setTimeout(function () {
        timer = null;
        load();
      }, SYSTEM_DELAY);
    }

    hull.addEventListener("change", load);
    system.addEventListener("input", queue);
    system.addEventListener("change", load);
  }

  function initRigs() {
    var form = document.querySelector("[data-structure-rigs]");
    if (!form || form.dataset.rigsInitialized) return;
    form.dataset.rigsInitialized = "1";
    form.querySelectorAll("[data-rig-search]").forEach(function (element) { element.hidden = false; });
    form.querySelectorAll("[data-rig-id-control]").forEach(function (element) { element.hidden = true; });

    var slots = [];
    form.querySelectorAll("[data-rig-slot]").forEach(function (group) {
      var slot = initSlot(form, group);
      if (slot) slots.push(slot);
    });

    // A different hull sizes the rig list differently: drop any
    // suggestion still open for the old one.
    var hullSelect = form.querySelector('[name="hull"]');
    if (hullSelect) {
      hullSelect.addEventListener("change", function () {
        slots.forEach(function (slot) { slot.close(); });
      });
    }

    // A type ID typed into the fallback input counts as an exact slot.
    form.addEventListener("input", function (event) {
      if (event.target.matches('[name="rig_slot"]')) syncExactFit(form);
    });
    var exactBox = form.querySelector("[data-exact-fit]");
    if (exactBox) {
      exactBox.addEventListener("change", function () { syncExactFit(form); });
    }

    initUnbound(form);
    initServices(form);
    initBlockSave(form);
    syncExactFit(form);
  }

  // A form whose stored rigs or services could not be loaded must not be
  // submitted: it would save the missing data over what is stored. The
  // button is disabled server-side; this covers implicit submission.
  function initBlockSave(form) {
    if (!form.hasAttribute("data-st-block-save")) return;
    form.addEventListener("submit", function (event) {
      event.preventDefault();
      var note = form.querySelector("[data-st-block-note]");
      if (!note) return;
      note.hidden = false;
      if (typeof note.focus === "function") note.focus();
    });
  }

  // swap.js leaves data-no-swap links to the browser. But this page's own
  // Add New / Edit links (data-st-reopen) point at the current page and
  // query and only repeat the current fragment after the dialog was
  // closed, which is a same-document no-op, so the server-rendered
  // dialog never comes back. Reload for those two; any other link, on
  // this page or another, navigates normally.
  function initReopenLinks() {
    if (window.__evesynapseStReopen) return;
    window.__evesynapseStReopen = true;

    // Capture, so this runs before swap.js sees the click.
    document.addEventListener("click", function (event) {
      if (event.defaultPrevented || event.button !== 0) return;
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      var target = event.target;
      var anchor = target && target.closest ? target.closest("a[data-st-reopen]") : null;
      if (!anchor) return;
      if (anchor.hasAttribute("download")) return;
      if (anchor.target && anchor.target !== "_self") return;

      var url;
      try {
        url = new URL(anchor.href, window.location.href);
      } catch (err) {
        return;
      }
      if (url.pathname !== window.location.pathname) return;
      if (url.search !== window.location.search) return;

      event.preventDefault();
      window.location.reload();
    }, true);
  }

  function init() {
    initDialog();
    initRigs();
  }

  initReopenLinks();
  init();
  document.addEventListener("evesynapse:content-ready", init);
}());
