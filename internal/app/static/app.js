// EveSynapse progressive enhancements. Everything here only ever
// *adds* behavior: with JavaScript disabled the pages render and
// work exactly as before (the nav is <details>-driven, the market
// form submits, panels are simply unfolded).
(function () {
  "use strict";

  // --- Content-ready bus --------------------------------------
  // The persistent shell (swap.js) replaces #main-content without
  // a page load. Page widgets subscribe through EveSynapseContent
  // and initialize the fresh markup; the same initializer runs
  // once for the first paint. Shell-level code (sidebar, top bar,
  // palette, notifications) binds once and never re-runs. A widget
  // that binds document-level listeners or timers must guard them
  // itself: element bindings are safe (old nodes are discarded
  // with the swap), global ones are not.
  window.EveSynapseContent = {
    onReady: function (fn) {
      document.addEventListener("evesynapse:content-ready", function (ev) {
        fn((ev.detail && ev.detail.root) || document);
      });
    },
    // iskCompact mirrors Go's humanize.ISKCompact, the one compact
    // ISK form: "312.40 M", "1.27 B", "940.00 K" (a no-break space
    // before the unit); whole under 1,000.
    iskCompact: function (v) {
      var neg = v < 0;
      if (neg) v = -v;
      var out = String(Math.round(v));
      var units = [[1e12, "T"], [1e9, "B"], [1e6, "M"], [1e3, "K"]];
      for (var i = 0; i < units.length; i++) {
        if (v >= units[i][0] * 0.999995) {
          out = (v / units[i][0]).toFixed(2) + "\u00a0" + units[i][1];
          break;
        }
      }
      return neg && out !== "0" ? "-" + out : out;
    },
    copyText: function (text, onDone, onFail) {
      var ok = function () { if (onDone) onDone(); };
      var fb = function () {
        if (onFail) { onFail(); return; }
        var ta = document.createElement("textarea");
        ta.value = text;
        ta.setAttribute("readonly", "");
        ta.className = "visually-hidden";
        document.body.appendChild(ta);
        ta.select();
        try { document.execCommand("copy"); } catch (e) {}
        ta.remove();
        ok();
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(ok, fb);
      } else {
        fb();
      }
    }
  };
  function onContentReady(fn) {
    window.EveSynapseContent.onReady(fn);
  }

  // --- Opening EveSynapse Axon ---------------------------------
  // Axon links go to evesynapse-axon://open, which Axon registers on
  // Windows and Linux. The Mac app can't take that link yet, so on a
  // Mac the link opens Axon's own local page instead, in a new tab.
  document.addEventListener("click", function (ev) {
    var a = ev.target && ev.target.closest && ev.target.closest('a[href^="evesynapse-axon:"]');
    if (!a || !/Mac/.test(navigator.platform || navigator.userAgent || "")) return;
    ev.preventDefault();
    window.open("http://127.0.0.1:47611/open", "_blank", "noopener");
  }, true);

  // --- Axon's site panel -----------------------------------------
  // Inside Axon's site panel (Axon marks the page with __axonPanel and
  // hosts it in WebView2), the panel has no frame: the top bar carries
  // its window controls, and the bar's empty space moves the window.
  // Everything here only messages Axon; nothing reaches the site.
  // Shell code: the top bar survives swaps, so this binds once.
  (function axonPanel() {
    var wv = window.chrome && window.chrome.webview;
    if (!wv || !window.__axonPanel) return;
    var ctl = document.querySelector("[data-axon-winctl]");
    if (ctl) ctl.hidden = false;
    function tell(what) { wv.postMessage({ axon: what }); }
    document.addEventListener("click", function (ev) {
      var b = ev.target.closest && ev.target.closest("[data-axon]");
      if (b) tell(b.getAttribute("data-axon"));
    });
    function onBarSpace(ev) {
      var t = ev.target;
      return t.closest && t.closest(".topbar") && !t.closest("a, button, input, label, summary, details, form, [role='button'], .topbar-character");
    }
    document.addEventListener("mousedown", function (ev) {
      if (ev.button !== 0 || !onBarSpace(ev)) return;
      ev.preventDefault();
      tell("drag");
    });
    document.addEventListener("dblclick", function (ev) {
      if (onBarSpace(ev)) tell("maximize");
    });
  })();

  // --- Account theme sync --------------------------------------
  // The theme is an account setting: the server renders the
  // account's saved theme onto <html> (see ui_theme.go), and the
  // meta tag in the head says whether this signed-in load carried
  // one ("stored") or the account has none yet ("none"). Stored:
  // mirror the rendered values into localStorage, which stays
  // boot.js's pre-paint cache and the signed-out behaviour. None:
  // adopt this browser's local choice into the account, unless the
  // local copy is itself a mirror of another account's theme
  // (evesynapse-theme-src), which must never bleed across accounts.
  // No meta tag means a signed-out load: nothing to do.
  (function syncAccountTheme() {
    var meta = document.querySelector('meta[name="es-theme-account"]');
    if (!meta) return;
    var root = document.documentElement;
    function store(key, value) {
      try {
        if (value === null) window.localStorage.removeItem(key);
        else window.localStorage.setItem(key, value);
      } catch (e) { /* private mode: the account still carries it */ }
    }
    function read(key) {
      try { return window.localStorage.getItem(key); } catch (e) { return null; }
    }
    function backdropWire(value) {
      return value === "muted" || value === "glow" || value === "full" ? value : "";
    }
    function visionWire(value) {
      return value === "redgreen" || value === "blueyellow" ? value : "";
    }
    if (meta.getAttribute("content") === "stored") {
      var scheme = root.getAttribute("data-scheme");
      if (scheme) {
        store("evesynapse-scheme", scheme);
        store("evesynapse-tier", root.getAttribute("data-tier") || "muted");
      } else {
        store("evesynapse-scheme", null);
        store("evesynapse-tier", null);
        store("evesynapse-backdrop", backdropWire(root.getAttribute("data-backdrop")) || "muted");
      }
      store("evesynapse-vision", visionWire(root.getAttribute("data-vision")) || null);
      var isMinimal = root.getAttribute("data-tier") === "minimalistic" ||
        root.getAttribute("data-backdrop") === "glow";
      store("evesynapse-stars-only", !isMinimal && root.getAttribute("data-stars-only") === "1" ? "1" : null);
      store("evesynapse-theme-src", "account");
      return;
    }
    if (read("evesynapse-theme-src") === "account" || !window.fetch) return;
    var body = new URLSearchParams();
    var savedScheme = read("evesynapse-scheme");
    var savedStarsOnly = read("evesynapse-stars-only") === "1" ? "1" : "";
    if (savedScheme === "jove" || savedScheme === "caldari" || savedScheme === "gallente" ||
        savedScheme === "amarr" || savedScheme === "triglavian" || savedScheme === "edencom" || savedScheme === "soe" ||
        savedScheme === "minmatar" || savedScheme === "minmatar-v3") {
      body.set("scheme", savedScheme);
      var savedTier = read("evesynapse-tier");
      var tierVal = savedTier === "minimalistic" ? "minimalistic" : savedTier === "full" ? "full" : "muted";
      body.set("tier", tierVal);
      body.set("backdrop", backdropWire(read("evesynapse-backdrop")));
      if (tierVal === "minimalistic") savedStarsOnly = "";
    } else if (backdropWire(read("evesynapse-backdrop"))) {
      var bdVal = backdropWire(read("evesynapse-backdrop"));
      body.set("scheme", "");
      body.set("tier", "");
      body.set("backdrop", bdVal);
      if (bdVal === "glow") savedStarsOnly = "";
    } else if (visionWire(read("evesynapse-vision")) || savedStarsOnly) {
      body.set("scheme", "");
      body.set("tier", "");
      body.set("backdrop", "");
    } else {
      return; // no local choice to adopt
    }
    body.set("vision", visionWire(read("evesynapse-vision")));
    body.set("starsOnly", savedStarsOnly);
    fetch("/settings/theme", {
      method: "POST",
      headers: { "X-Requested-With": "XMLHttpRequest" },
      body: body,
      credentials: "same-origin",
      keepalive: true
    }).then(function (resp) {
      if (resp.ok) store("evesynapse-theme-src", "account");
    }, function () {});
  })();

  // --- Modal dialogs ---------------------------------------------
  // One implementation behind every pop-up, add a module, the fit
  // picker, the planner's ME and settings dialogs, quick jump: a
  // .modal-backdrop around a .modal, opened and closed through
  // EveSynapseModal. open() shows the backdrop in the browser's top
  // layer (a manual popover), so its blur covers the whole page,
  // top bar and sidebar included, whatever stacking the content
  // sits in, without moving the dialog out of its form. It
  // remembers the focus to give back and moves focus in; close()
  // hides it and gives the focus back. A click on the backdrop
  // itself, on any [data-close-modal] inside, or Escape closes the
  // topmost one; opts.onClose runs on every close, however it came.
  var modalStack = [];
  function modalIndex(el) {
    for (var i = modalStack.length - 1; i >= 0; i--) if (modalStack[i].el === el) return i;
    return -1;
  }
  function topLayer(el, show) {
    if (!el.showPopover) return;
    if (!el.hasAttribute("popover")) el.setAttribute("popover", "manual");
    try {
      if (show) el.showPopover(); else el.hidePopover();
    } catch (err) { /* already in that state */ }
  }
  var EveSynapseModal = window.EveSynapseModal = {
    open: function (el, opts) {
      if (!el || modalIndex(el) >= 0) return;
      opts = opts || {};
      modalStack.push({ el: el, back: document.activeElement, onClose: opts.onClose });
      el.hidden = false;
      topLayer(el, true);
      document.documentElement.classList.add("modal-open");
      if (opts.focus !== false) {
        var first = el.querySelector("[autofocus], input:not([type=hidden]), select, textarea, .modal-item, button:not([data-close-modal])") ||
          el.querySelector("[data-close-modal], button");
        if (first && first.focus) first.focus({ preventScroll: true });
      }
    },
    close: function (el) {
      if (!el) return;
      var i = modalIndex(el);
      el.hidden = true;
      topLayer(el, false);
      if (i < 0) return;
      var entry = modalStack.splice(i, 1)[0];
      if (!modalStack.length) document.documentElement.classList.remove("modal-open");
      if (entry.onClose) entry.onClose();
      if (entry.back && entry.back.focus && document.contains(entry.back) && entry.back.offsetParent !== null) entry.back.focus({ preventScroll: true });
    },
    isOpen: function (el) { return modalIndex(el) >= 0; }
  };
  document.addEventListener("click", function (ev) {
    var t = ev.target;
    if (!t || !t.classList) return;
    var themeOpener = t.closest && t.closest("[data-open-theme-modal]");
    if (themeOpener) {
      var themeModal = document.getElementById("theme-modal");
      var pop = themeOpener.closest("details");
      if (pop) pop.removeAttribute("open");
      if (themeModal) EveSynapseModal.open(themeModal);
      return;
    }
    var vizOpener = t.closest && t.closest("[data-open-viz-modal]");
    if (vizOpener) {
      var vizModal = document.getElementById("viz-settings-modal");
      if (vizModal) EveSynapseModal.open(vizModal);
      return;
    }
    var countedOpener = t.closest && t.closest("[data-open-counted-modal]");
    if (countedOpener) {
      var countedModal = document.getElementById("counted-modal");
      if (countedModal) { EveSynapseModal.open(countedModal); ev.preventDefault(); }
      return;
    }
    var campOpener = t.closest && t.closest("[data-open-camp-modal]");
    if (campOpener) {
      var campModal = document.getElementById("camp-modal");
      if (campModal) EveSynapseModal.open(campModal);
      return;
    }
    var simOpener = t.closest && t.closest("[data-open-ship-sim]");
    if (simOpener) {
      openShipSim(simOpener);
      return;
    }
    if (t.classList.contains("modal-backdrop")) { EveSynapseModal.close(t); return; }
    var closer = t.closest && t.closest("[data-close-modal]");
    var box = closer && closer.closest(".modal-backdrop");
    if (box) EveSynapseModal.close(box);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape" || !modalStack.length || ev.defaultPrevented) return;
    ev.preventDefault();
    EveSynapseModal.close(modalStack[modalStack.length - 1].el);
  });
  // Lazy-loaded 3D ship simulation modal on ship item pages: fitholo.js
  // and the ship mesh are never fetched until the viewer clicks the button.
  var holoScriptPromise = null;
  function loadHoloScript(url) {
    if (window.FitHolo && typeof window.FitHolo.mount === "function") return Promise.resolve();
    if (!holoScriptPromise) {
      holoScriptPromise = new Promise(function (resolve, reject) {
        var s = document.createElement("script");
        s.src = url;
        s.async = true;
        s.onload = function () { resolve(); };
        s.onerror = function () { holoScriptPromise = null; reject(new Error("script failed")); };
        document.head.appendChild(s);
      });
    }
    return holoScriptPromise;
  }
  function openShipSim(opener) {
    var modal = document.getElementById("ship-sim-modal");
    if (!modal) return;
    var stage = modal.querySelector("[data-sim-stage]");
    var canvas = modal.querySelector("canvas.ib-sim-canvas");
    var status = modal.querySelector("[data-sim-status]");
    var zoomVal = modal.querySelector("[data-sim-zoom-val]");
    var data = opener.getAttribute("data-holo") || "";
    var scriptURL = opener.getAttribute("data-holo-script") || "/static/fitholo.js";
    if (!canvas || !data) return;

    var active = true;
    var holoCtrl = null;
    if (stage) stage.classList.remove("holo-live", "holo-turning");
    if (status) status.textContent = "Loading 3D simulation…";
    if (zoomVal) zoomVal.textContent = "100%";

    function onKey(ev) {
      if (!active || !holoCtrl || ev.ctrlKey || ev.metaKey || ev.altKey) return;
      var tag = ev.target && ev.target.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
      if (ev.key === "+" || ev.key === "=") {
        ev.preventDefault();
        holoCtrl.zoomBy(1.18);
      } else if (ev.key === "-" || ev.key === "_") {
        ev.preventDefault();
        holoCtrl.zoomBy(1 / 1.18);
      } else if (ev.key === "0") {
        ev.preventDefault();
        holoCtrl.resetView();
      }
    }
    function onCtrlClick(ev) {
      if (!holoCtrl) return;
      var zbtn = ev.target && ev.target.closest && ev.target.closest("[data-sim-zoom]");
      if (zbtn) {
        holoCtrl.zoomBy(zbtn.getAttribute("data-sim-zoom") === "in" ? 1.2 : 1 / 1.2);
        return;
      }
      if (ev.target && ev.target.closest && ev.target.closest("[data-sim-reset]")) {
        holoCtrl.resetView();
      }
    }
    document.addEventListener("keydown", onKey);
    modal.addEventListener("click", onCtrlClick);

    EveSynapseModal.open(modal, {
      onClose: function () {
        active = false;
        holoCtrl = null;
        document.removeEventListener("keydown", onKey);
        modal.removeEventListener("click", onCtrlClick);
        if (window.FitHolo && typeof window.FitHolo.unmount === "function") {
          window.FitHolo.unmount(canvas);
        } else {
          canvas.removeAttribute("data-holo");
        }
      }
    });

    loadHoloScript(scriptURL).then(function () {
      if (!active) return;
      if (!window.WebGL2RenderingContext || !window.FitHolo || typeof window.FitHolo.mount !== "function") {
        if (status) status.textContent = "3D simulation requires WebGL 2.";
        return;
      }
      canvas.setAttribute("data-holo", data);
      holoCtrl = window.FitHolo.mount(canvas, {
        onZoom: function (z) {
          if (zoomVal) zoomVal.textContent = Math.round(z * 100) + "%";
        },
        onError: function () {
          if (status) status.textContent = "Could not load 3D simulation.";
        }
      });
    }).catch(function () {
      if (active && status) status.textContent = "Could not load 3D simulation.";
    });
  }

  // A dialog in content that is being swapped out closes with it.
  document.addEventListener("evesynapse:content-will-swap", function () {
    var main = document.getElementById("main-content");
    for (var i = modalStack.length - 1; i >= 0; i--) {
      if ((main && main.contains(modalStack[i].el)) || modalStack[i].el.id === "ship-sim-modal") {
        EveSynapseModal.close(modalStack[i].el);
      }
    }
  });

  // --- Footer build hash pop-up --------------------------------
  // The footer version line prints the running binary hash's
  // first nine characters; its "view hash" button opens a small
  // pop-up holding the full hash as selectable text, for copying.
  // The pop-up stays open until a click lands outside it (a
  // click inside, e.g. selecting the hash, does not close it) or
  // the button is clicked again. The footer is shell (swap.js
  // never replaces it), so this binds once.
  (function buildHashPop() {
    var btn = document.querySelector(".hash-view");
    var pop = document.getElementById("build-hash-pop");
    if (!btn || !pop) return;
    function set(open) {
      pop.hidden = !open;
      btn.setAttribute("aria-expanded", open ? "true" : "false");
    }
    document.addEventListener("click", function (ev) {
      var t = ev.target;
      if (!t || !t.closest) return;
      if (t.closest(".hash-view") === btn) { set(pop.hidden); return; }
      if (!pop.hidden && !pop.contains(t)) set(false);
    });
  })();

  // --- Section tabs --------------------------------------------
  // Below the fit width the tab strip (and a grouped section's
  // sub-row) is a sideways-scrolling rail; start with the current
  // page's tab in view rather than off the right edge.
  function revealSectionTab(root) {
    var strips = root.querySelectorAll(".section-tabs, .section-subtabs");
    for (var i = 0; i < strips.length; i++) {
      var strip = strips[i], on = strip.querySelector("a.active");
      if (!on || strip.scrollWidth <= strip.clientWidth) continue;
      strip.scrollLeft = on.offsetLeft - strip.offsetLeft - (strip.clientWidth - on.offsetWidth) / 2;
    }
  }
  // swap.js repaints the shell's sub-nav bar along with
  // #main-content, but content-ready names only the main region
  // as its root; the tab strips living in the bar need the same
  // pass. Run fn over the root and, when the root doesn't hold
  // it, over the bar too.
  function subnavBar() {
    return document.querySelector(".page-shell > .subnav");
  }
  function onSectionTabsReady(fn) {
    onContentReady(function (root) {
      fn(root);
      var bar = subnavBar();
      if (bar && bar !== root && !(root.contains && root.contains(bar))) fn(bar);
    });
  }
  onSectionTabsReady(revealSectionTab);
  revealSectionTab(document);

  // --- Section tab overflow ------------------------------------
  // When a tab strip's tabs stop fitting its row, the ones that
  // don't fit fold into the strip's "More" disclosure (the
  // template renders it empty and hidden) instead of wrapping to
  // a second row or scrolling away: the fit is measured, never a
  // breakpoint, so every strip folds exactly where it runs out
  // of room. Tabs fold from the end of the row, in order; the
  // active tab never folds, if the fold reaches it, the nearest
  // earlier tab folds instead, so the current page's tab is
  // always in the row. Should the active tab ever be found in
  // the panel anyway, the More button takes its label and its
  // active styling until a layout puts it back. Widening the
  // row restores folded tabs. Without JS nothing changes: the
  // More element stays hidden and the strips render as before.
  //
  // Pure: given each tab's width in row order, the active tab's
  // index (-1 for none), the row's inner width, the More
  // button's width and the row's gap, decide which tabs stay
  // visible and which fold. Row width counts every gap between
  // visible tabs plus one more before the More button.
  function planTabFold(widths, active, avail, moreWidth, gap) {
    var n = widths.length, visible = [], folded = [], i, sum = 0;
    for (i = 0; i < n; i++) { visible.push(i); sum += widths[i]; }
    if (n <= 1 || sum + gap * (n - 1) <= avail) {
      return { visible: visible, folded: folded };
    }
    function rowWidth() {
      var s = 0, j;
      for (j = 0; j < visible.length; j++) s += widths[visible[j]];
      return s + gap * visible.length + moreWidth;
    }
    while (rowWidth() > avail && visible.length > 1) {
      var pick = -1;
      for (i = visible.length - 1; i >= 0; i--) {
        if (visible[i] !== active) { pick = i; break; }
      }
      if (pick < 0) break;
      folded.push(visible.splice(pick, 1)[0]);
    }
    folded.sort(function (a, b) { return a - b; });
    return { visible: visible, folded: folded };
  }

  // Pure: what the More button shows once a layout has run.
  // When the active tab is among the folded, the button carries
  // its label (and, in the caller, its active styling); in every
  // other state it reads "More".
  function tabMoreState(labels, active, folded) {
    if (active >= 0 && folded.indexOf(active) >= 0) {
      return { label: labels[active], hasActive: true };
    }
    return { label: "More", hasActive: false };
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { planTabFold: planTabFold, tabMoreState: tabMoreState };
  }

  // The width a strip's More button takes, measured shown but
  // invisible when it is hidden.
  function moreReserve(strip) {
    var wrap = strip.querySelector(".tabs-more"), btn = wrap && wrap.querySelector(".tabs-more-btn");
    if (!btn) return 0;
    if (!wrap.hidden) return btn.getBoundingClientRect().width;
    wrap.classList.add("tabs-more-measuring");
    var w = btn.getBoundingClientRect().width;
    wrap.classList.remove("tabs-more-measuring");
    return w;
  }

  var tabOverflowStrips = [];

  function tabStripParts(strip) {
    var wrap = null, i, kids = strip.children;
    for (i = 0; i < kids.length; i++) {
      if (kids[i].classList && kids[i].classList.contains("tabs-more")) { wrap = kids[i]; break; }
    }
    if (!wrap) return null;
    var btn = null, panel = null;
    for (i = 0; i < wrap.children.length; i++) {
      if (wrap.children[i].classList.contains("tabs-more-btn")) btn = wrap.children[i];
      if (wrap.children[i].classList.contains("tabs-more-panel")) panel = wrap.children[i];
    }
    if (!btn || !panel) return null;
    return { wrap: wrap, btn: btn, panel: panel };
  }

  function setTabMoreOpen(st, open) {
    st.open = open;
    st.panel.hidden = !open;
    st.btn.setAttribute("aria-expanded", open ? "true" : "false");
    st.strip.classList.toggle("more-open", open);
  }

  function closeTabMores(except) {
    for (var i = 0; i < tabOverflowStrips.length; i++) {
      var st = tabOverflowStrips[i];
      if (st !== except && st.open) setTabMoreOpen(st, false);
    }
  }

  // In the phone band (phone.css) every strip is a sideways-
  // scrolling row instead: all tabs stay in the row, the More
  // wrapper stays hidden, and nothing is measured.
  var phoneBandQuery = window.matchMedia ? window.matchMedia("(max-width: 45rem)") : null;

  function layoutTabStrip(st) {
    var strip = st.strip, i;
    if (phoneBandQuery && phoneBandQuery.matches) {
      for (i = 0; i < st.tabs.length; i++) strip.insertBefore(st.tabs[i], st.wrap);
      st.wrap.hidden = true;
      strip.classList.remove("has-more");
      st.wrap.classList.remove("has-active");
      if (st.open) setTabMoreOpen(st, false);
      return;
    }
    var cs = window.getComputedStyle(strip);
    var gap = parseFloat(cs.columnGap) || parseFloat(cs.gap) || 0;
    // Fractional widths throughout: a strip sized to its own tabs
    // (the sub-nav's group strip) measures exactly its content, and
    // whole-pixel rounding would fold a tab that fits. The half
    // pixel absorbs what rounding is left in the layout itself.
    var avail = strip.getBoundingClientRect().width -
      (parseFloat(cs.borderLeftWidth) || 0) - (parseFloat(cs.borderRightWidth) || 0) -
      (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0) + 0.5;
    // Anything else sharing the row (the sub-row's note) keeps
    // its room; only what is left is the tabs' to fit into.
    for (var c = 0; c < strip.children.length; c++) {
      var child = strip.children[c];
      if (child === st.wrap || child.tagName === "A" || child.hidden) continue;
      avail -= child.getBoundingClientRect().width + gap;
    }
    // The sub-nav's group strip sits at its natural width beside the
    // page strip, so its own width says nothing about the room it
    // could have: its room is the bar's, less what the page strip
    // needs to stay usable (its current tab and its More button).
    var bar = strip.parentNode;
    var pages = strip.nextElementSibling;
    if (bar && bar.classList && bar.classList.contains("subnav") && pages && pages.classList.contains("section-subtabs")) {
      var bcs = window.getComputedStyle(bar);
      var cur = pages.querySelector("a.active");
      var pagesMin = (cur ? cur.getBoundingClientRect().width : 0) + moreReserve(pages);
      avail = bar.getBoundingClientRect().width -
        (parseFloat(bcs.paddingLeft) || 0) - (parseFloat(bcs.paddingRight) || 0) -
        (parseFloat(bcs.columnGap) || 0) - pagesMin -
        (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0) -
        (parseFloat(cs.borderRightWidth) || 0) + 0.5;
    }
    var labels = [];
    // Folded tabs have no layout box, so their width is the last
    // one measured in the row; visible tabs re-measure each pass.
    for (i = 0; i < st.tabs.length; i++) {
      if (st.tabs[i].parentNode === strip) st.widths[i] = st.tabs[i].getBoundingClientRect().width;
      labels.push(st.tabs[i].textContent);
    }
    // A hidden More wrapper has no width either; measure it
    // shown-but-invisible so the fold can reserve its real size.
    var moreWidth;
    if (st.wrap.hidden) {
      st.wrap.classList.add("tabs-more-measuring");
      moreWidth = st.btn.getBoundingClientRect().width;
      st.wrap.classList.remove("tabs-more-measuring");
    } else {
      moreWidth = st.btn.getBoundingClientRect().width;
    }
    var plan = planTabFold(st.widths, st.active, avail, moreWidth, gap);
    var inPanel = {};
    for (i = 0; i < plan.folded.length; i++) inPanel[plan.folded[i]] = true;
    // Apply from scratch: visible tabs back into the row in
    // order (ahead of the More wrapper), folded tabs into the
    // panel in order. appendChild/insertBefore move the nodes.
    for (i = 0; i < st.tabs.length; i++) {
      if (inPanel[i]) st.panel.appendChild(st.tabs[i]);
      else strip.insertBefore(st.tabs[i], st.wrap);
    }
    st.wrap.hidden = plan.folded.length === 0;
    strip.classList.toggle("has-more", plan.folded.length > 0);
    var state = tabMoreState(labels, st.active, plan.folded);
    st.btn.textContent = state.label;
    st.wrap.classList.toggle("has-active", state.hasActive);
    if (st.open && plan.folded.length === 0) setTabMoreOpen(st, false);
  }

  var tabLayoutQueued = false;
  function queueTabLayouts() {
    if (tabLayoutQueued) return;
    tabLayoutQueued = true;
    var run = function () {
      tabLayoutQueued = false;
      for (var i = 0; i < tabOverflowStrips.length; i++) {
        if (tabOverflowStrips[i].strip.isConnected) layoutTabStrip(tabOverflowStrips[i]);
      }
    };
    if (window.requestAnimationFrame) window.requestAnimationFrame(run);
    else run();
  }

  function initTabOverflow(root) {
    var strips = root.querySelectorAll(".section-tabs, .section-subtabs");
    for (var i = 0; i < strips.length; i++) {
      var strip = strips[i];
      if (strip._tabOverflow) { layoutTabStrip(strip._tabOverflow); continue; }
      var parts = tabStripParts(strip);
      if (!parts) continue;
      var tabs = [], active = -1, j;
      for (j = 0; j < strip.children.length; j++) {
        var kid = strip.children[j];
        if (kid.tagName === "A") {
          if (kid.classList.contains("active")) active = tabs.length;
          tabs.push(kid);
        }
      }
      if (tabs.length < 2) continue;
      var st = {
        strip: strip, wrap: parts.wrap, btn: parts.btn, panel: parts.panel,
        tabs: tabs, widths: [], active: active, open: false, ro: null
      };
      if (!parts.panel.id) {
        parts.panel.id = "tabs-more-panel-" + (tabOverflowStrips.length + 1);
      }
      parts.btn.setAttribute("aria-controls", parts.panel.id);
      for (j = 0; j < tabs.length; j++) st.widths.push(tabs[j].offsetWidth);
      strip._tabOverflow = st;
      tabOverflowStrips.push(st);
      parts.btn.addEventListener("click", function (st) {
        return function () {
          var opening = !st.open;
          closeTabMores(st);
          setTabMoreOpen(st, opening);
        };
      }(st));
      parts.panel.addEventListener("click", function (st) {
        return function () { setTabMoreOpen(st, false); };
      }(st));
      if (window.ResizeObserver) {
        st.ro = new window.ResizeObserver(queueTabLayouts);
        st.ro.observe(strip);
      }
      layoutTabStrip(st);
    }
  }
  onSectionTabsReady(initTabOverflow);
  initTabOverflow(document);
  window.addEventListener("resize", queueTabLayouts);
  // Crossing into or out of the phone band re-lays every strip
  // (folded tabs return to the row) and brings the current tab
  // back into view on the scrolling rows.
  if (phoneBandQuery && phoneBandQuery.addEventListener) {
    phoneBandQuery.addEventListener("change", function () {
      queueTabLayouts();
      if (window.requestAnimationFrame) {
        window.requestAnimationFrame(function () { revealSectionTab(document); });
      }
    });
  }
  // Tab widths ride on the display font; once it lands, measure
  // again so a fold decided against fallback-font widths settles.
  if (document.fonts && document.fonts.ready) {
    document.fonts.ready.then(queueTabLayouts);
  }
  // Swapped-out strips (main's and the sub-nav bar's) give their
  // observers back; their state is discarded with the old content
  // on the next init.
  document.addEventListener("evesynapse:content-will-swap", function () {
    var main = document.getElementById("main-content");
    var bar = subnavBar();
    for (var i = tabOverflowStrips.length - 1; i >= 0; i--) {
      var st = tabOverflowStrips[i];
      if ((main && main.contains(st.strip)) || (bar && bar.contains(st.strip))) {
        if (st.ro) st.ro.disconnect();
        tabOverflowStrips.splice(i, 1);
      }
    }
  });
  // The disclosure closes on any click outside it and on Escape.
  document.addEventListener("click", function (ev) {
    for (var i = 0; i < tabOverflowStrips.length; i++) {
      var st = tabOverflowStrips[i];
      if (st.open && !st.wrap.contains(ev.target)) setTabMoreOpen(st, false);
    }
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    for (var i = 0; i < tabOverflowStrips.length; i++) {
      var st = tabOverflowStrips[i];
      if (st.open) { setTabMoreOpen(st, false); st.btn.focus(); }
    }
  });

  // --- Phone bottom bar ----------------------------------------
  // The phone band's bottom bar and sections sheet (base.html)
  // live in the shell, outside the swapped content, so they bind
  // once here. What changes across swaps is which section is
  // current: swap.js has just re-marked the sidebar when
  // content-ready fires, and syncPhoneBar reads the current
  // section back off it, so the bar, the sheet and the sidebar
  // can never disagree. Without the bar (a shell-less render)
  // nothing here runs.
  //
  // Pure: given the current section key and the section keys the
  // bar and the sheet carry, say which bar slot is active (""
  // for none) and whether the Sections button carries the mark
  // instead, the current section lives only in the sheet, the
  // same reflection the tab strip's More button gives a folded
  // active tab.
  function phoneSectionState(section, barSections, sheetSections) {
    var i;
    for (i = 0; i < barSections.length; i++) {
      if (barSections[i] === section) {
        return { bar: section, sectionsButton: false };
      }
    }
    for (i = 0; i < sheetSections.length; i++) {
      if (sheetSections[i] === section) {
        return { bar: "", sectionsButton: true };
      }
    }
    return { bar: "", sectionsButton: false };
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports.phoneSectionState = phoneSectionState;
  }

  // The menu is a stack of screens (base.html): the root lists the
  // pilot, every section and the account rows; each section, the
  // pilot switcher and Settings has a screen of its own. A row
  // carrying data-pane-open="<key>" drills into that screen (its
  // href is the no-JS target), the head's back control climbs to
  // the root, and anything else chosen navigates and closes the
  // menu. The sheet locks its height at the root's on open, so
  // drilling never resizes it; a taller screen scrolls inside.
  var phoneBar = null; // { btn, sheet, backdrop, closeBtn, back, title, head } once bound
  var phoneMotion = !(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);

  function phonePane(key) {
    return phoneBar ? phoneBar.sheet.querySelector('.phone-sheet-pane[data-pane="' + key + '"]') : null;
  }

  function showPhonePane(key, dir) {
    var next = phonePane(key);
    if (!next) return false;
    var panes = phoneBar.sheet.querySelectorAll(".phone-sheet-pane"), i;
    for (i = 0; i < panes.length; i++) {
      var p = panes[i];
      p.classList.remove("pane-in-fwd", "pane-in-back");
      if (p !== next) p.hidden = true;
    }
    next.hidden = false;
    next.scrollTop = 0;
    if (dir && phoneMotion) {
      void next.offsetWidth;
      next.classList.add(dir === "back" ? "pane-in-back" : "pane-in-fwd");
    }
    var root = key === "root";
    phoneBar.sheet.setAttribute("data-level", root ? "root" : "deep");
    phoneBar.back.hidden = root;
    phoneBar.title.textContent = next.getAttribute("data-title") || "Menu";
    return true;
  }

  function setPhoneSheetOpen(open, refocus) {
    if (!phoneBar) return;
    var sheet = phoneBar.sheet;
    if (open) {
      showPhonePane("root", "");
      sheet.style.height = "";
      sheet.style.transform = "";
    }
    sheet.hidden = !open;
    phoneBar.backdrop.hidden = !open;
    document.documentElement.classList.toggle("sheet-lock", open);
    phoneBar.btn.setAttribute("aria-expanded", open ? "true" : "false");
    if (open) {
      sheet.style.height = sheet.offsetHeight + "px";
      if (phoneBar.closeBtn && phoneBar.closeBtn.focus) {
        phoneBar.closeBtn.focus({ preventScroll: true });
      }
    } else {
      sheet.style.height = "";
      if (refocus && phoneBar.btn.focus) phoneBar.btn.focus({ preventScroll: true });
    }
  }

  function phoneBarSections(sel) {
    var out = [], els = document.querySelectorAll(sel), i;
    for (i = 0; i < els.length; i++) out.push(els[i].getAttribute("data-section"));
    return out;
  }

  // The current section, read off the sidebar's synced state:
  // the marked branch's category (Admin included), or the marked
  // top-level link's own section (Home).
  function phoneCurrentSection() {
    var branches = document.querySelectorAll(".sidenav details.branch"), i;
    for (i = 0; i < branches.length; i++) {
      if (branches[i].classList.contains("active")) {
        return branches[i].getAttribute("data-nav-category") || "";
      }
    }
    var on = document.querySelector(".sidenav a.navlink.active");
    if (on) {
      var href = on.getAttribute("href") || "";
      if (href === "/") return "home";
      if (href.indexOf("/admin") === 0) return "admin";
    }
    return "";
  }

  function markPhoneActive(el, on) {
    el.classList.toggle("active", on);
    if (el.tagName === "A") {
      if (on) el.setAttribute("aria-current", "page");
      else el.removeAttribute("aria-current");
    }
  }

  function phonePath(href) {
    var at = (href || "").search(/[?#]/);
    return at < 0 ? (href || "") : href.slice(0, at);
  }

  function syncPhoneBar() {
    var section = phoneCurrentSection();
    var state = phoneSectionState(
      section,
      phoneBarSections(".phone-bar-item[data-section]"),
      phoneBarSections(".phone-sheet-section[data-section]"));
    var i, els = document.querySelectorAll(".phone-bar-item[data-section]");
    for (i = 0; i < els.length; i++) {
      var key = els[i].getAttribute("data-section");
      markPhoneActive(els[i], key === state.bar || (key === "sections" && state.sectionsButton));
    }
    els = document.querySelectorAll(".phone-sheet-section[data-section]");
    for (i = 0; i < els.length; i++) {
      markPhoneActive(els[i], els[i].getAttribute("data-section") === section);
    }
    // A section screen's rows mark the page the sidebar marks:
    // the current page's own menu link, by path.
    var page = document.querySelector(".sidenav .menu a.active");
    var pagePath = page ? phonePath(page.getAttribute("href")) : null;
    els = document.querySelectorAll('.phone-sheet-pane[data-pane="' + section + '"] a.phone-sheet-row');
    var all = document.querySelectorAll(".phone-sheet-pane:not([data-pane=root]):not([data-pane=pilots]) a.phone-sheet-row");
    for (i = 0; i < all.length; i++) markPhoneActive(all[i], false);
    for (i = 0; i < els.length; i++) {
      markPhoneActive(els[i], !!pagePath && phonePath(els[i].getAttribute("href")) === pagePath);
    }
  }

  // Dragging the head down follows the finger and, past a third of
  // the sheet (or a quick flick), closes the menu; short of that it
  // springs back.
  function bindPhoneSheetDrag(sheet, head) {
    var startY = null, startT = 0, dy = 0;
    head.addEventListener("pointerdown", function (ev) {
      if (ev.pointerType === "mouse" || (ev.target.closest && ev.target.closest("button"))) return;
      startY = ev.clientY; startT = Date.now(); dy = 0;
      sheet.classList.add("dragging");
      if (head.setPointerCapture) head.setPointerCapture(ev.pointerId);
    });
    head.addEventListener("pointermove", function (ev) {
      if (startY === null) return;
      dy = Math.max(0, ev.clientY - startY);
      sheet.style.transform = "translateY(" + dy + "px)";
    });
    function end() {
      if (startY === null) return;
      startY = null;
      sheet.classList.remove("dragging");
      var fast = dy > 40 && Date.now() - startT < 250;
      if (fast || dy > sheet.offsetHeight / 3) {
        setPhoneSheetOpen(false, true);
      } else {
        sheet.style.transform = "";
      }
    }
    head.addEventListener("pointerup", end);
    head.addEventListener("pointercancel", end);
  }

  function initPhoneBar() {
    var btn = document.getElementById("phone-sections-btn");
    var sheet = document.getElementById("phone-sheet");
    var backdrop = document.getElementById("phone-sheet-backdrop");
    if (!btn || !sheet || !backdrop) return;
    phoneBar = {
      btn: btn, sheet: sheet, backdrop: backdrop,
      closeBtn: document.getElementById("phone-sheet-close"),
      back: document.getElementById("phone-sheet-back"),
      title: document.getElementById("phone-sheet-title"),
      head: document.getElementById("phone-sheet-head")
    };
    btn.addEventListener("click", function () {
      setPhoneSheetOpen(sheet.hidden, false);
    });
    if (phoneBar.closeBtn) {
      phoneBar.closeBtn.addEventListener("click", function () {
        setPhoneSheetOpen(false, true);
      });
    }
    if (phoneBar.back) {
      phoneBar.back.addEventListener("click", function () {
        showPhonePane("root", "back");
      });
    }
    if (phoneBar.head) bindPhoneSheetDrag(sheet, phoneBar.head);
    backdrop.addEventListener("click", function () {
      setPhoneSheetOpen(false, true);
    });
    sheet.addEventListener("click", function (ev) {
      var drill = ev.target.closest ? ev.target.closest("[data-pane-open]") : null;
      if (drill && sheet.contains(drill) && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey) {
        if (showPhonePane(drill.getAttribute("data-pane-open"), "fwd")) {
          ev.preventDefault();
          if (phoneBar.back && phoneBar.back.focus) phoneBar.back.focus({ preventScroll: true });
          return;
        }
      }
      // Choosing anything else navigates; the menu's work is
      // done, so it closes behind the tap.
      if (phoneBar.head && phoneBar.head.contains(ev.target)) return;
      var el = ev.target;
      while (el && el !== sheet) {
        if (el.tagName === "A" || el.tagName === "BUTTON" || el.tagName === "FORM") {
          setPhoneSheetOpen(false, false);
          return;
        }
        el = el.parentNode;
      }
    });
    document.addEventListener("keydown", function (ev) {
      if (ev.key !== "Escape" || !phoneBar || phoneBar.sheet.hidden) return;
      if (phoneBar.sheet.getAttribute("data-level") === "deep") showPhonePane("root", "back");
      else setPhoneSheetOpen(false, true);
    });
    // A swap that starts while the menu is open (Back, a shortcut)
    // never leaves it over the incoming page.
    document.addEventListener("evesynapse:content-will-swap", function () {
      if (phoneBar && !phoneBar.sheet.hidden) setPhoneSheetOpen(false, false);
    });
    onContentReady(syncPhoneBar);
    syncPhoneBar();
  }
  initPhoneBar();

  // --- Phone sheets ---------------------------------------------
  // A block marked data-sheet renders inline everywhere except the
  // phone band, where it becomes a bottom sheet: hidden in the page
  // flow, raised over a backdrop by any button carrying
  // data-sheet-open="<its id>" (rendered hidden; shown here only in
  // the band). The block keeps its place in the DOM, so a sheet
  // holding form fields still submits with its form. JS injects
  // the sheet's head (data-sheet-title and a close button) once;
  // anything inside marked .sheet-only shows only in sheet mode.
  // The sheet rises in the browser's top layer (an auto popover,
  // as the modal uses a manual one), so no stacking context or
  // blurred ancestor can trap it, and a tap outside or Escape
  // dismisses it natively; engines without popovers get a fixed
  // sheet over a backdrop element instead. The close button and
  // any [data-sheet-close] close it; a swap closes whatever is
  // open. Without JS the block renders inline, as off the band.
  var sheetQuery = window.matchMedia ? window.matchMedia("(max-width: 45rem)") : null;
  var sheetBackdrop = null, openSheet = null, sheetOpener = null;
  var sheetPopovers = typeof HTMLElement !== "undefined" &&
    Object.prototype.hasOwnProperty.call(HTMLElement.prototype, "popover");

  function sheetTriggers(sheet) {
    return sheet.id ? document.querySelectorAll('[data-sheet-open="' + sheet.id + '"]') : [];
  }

  function closePhoneSheet(refocus) {
    if (!openSheet) return;
    var sheet = openSheet;
    openSheet = null;
    sheet.classList.remove("open");
    if (sheetPopovers && sheet.matches(":popover-open")) sheet.hidePopover();
    if (sheetBackdrop) sheetBackdrop.hidden = true;
    document.documentElement.classList.remove("sheet-lock");
    var t = sheetTriggers(sheet);
    for (var i = 0; i < t.length; i++) t[i].setAttribute("aria-expanded", "false");
    if (refocus && sheetOpener && sheetOpener.focus) sheetOpener.focus({ preventScroll: true });
    sheetOpener = null;
  }

  function openPhoneSheet(sheet, opener) {
    if (!sheet.classList.contains("as-sheet")) return;
    closePhoneSheet(false);
    if (!sheetPopovers && !sheetBackdrop) {
      sheetBackdrop = document.createElement("div");
      sheetBackdrop.className = "sheet-backdrop";
      sheetBackdrop.hidden = true;
      sheetBackdrop.addEventListener("click", function () { closePhoneSheet(true); });
      document.body.appendChild(sheetBackdrop);
    }
    openSheet = sheet;
    sheetOpener = opener || null;
    sheet.classList.add("open");
    if (sheetPopovers) sheet.showPopover();
    else sheetBackdrop.hidden = false;
    document.documentElement.classList.add("sheet-lock");
    var t = sheetTriggers(sheet);
    for (var i = 0; i < t.length; i++) t[i].setAttribute("aria-expanded", "true");
    var close = sheet.querySelector(".sheet-close");
    if (close) close.focus({ preventScroll: true });
  }

  function layoutPhoneSheets(root) {
    var on = !!(sheetQuery && sheetQuery.matches);
    var sheets = (root || document).querySelectorAll("[data-sheet]"), i, j;
    for (i = 0; i < sheets.length; i++) {
      var sheet = sheets[i];
      if (!sheet.querySelector(":scope > .sheet-head")) {
        var head = document.createElement("div");
        head.className = "sheet-head";
        var h = document.createElement("h2");
        h.textContent = sheet.getAttribute("data-sheet-title") || "";
        var x = document.createElement("button");
        x.type = "button";
        x.className = "sheet-close";
        x.setAttribute("aria-label", "Close " + (h.textContent || "sheet").toLowerCase());
        x.setAttribute("data-sheet-close", "");
        x.textContent = "×";
        head.appendChild(h);
        head.appendChild(x);
        sheet.insertBefore(head, sheet.firstChild);
      }
      sheet.classList.toggle("as-sheet", on);
      if (sheetPopovers) {
        if (on) sheet.setAttribute("popover", "auto");
        else sheet.removeAttribute("popover");
        if (!sheet._sheetToggle) {
          // A light dismiss (tap outside, Escape) closes the
          // popover on its own; bring the rest of the state along.
          sheet._sheetToggle = true;
          sheet.addEventListener("toggle", function (ev) {
            if (ev.newState === "closed" && openSheet === ev.target) closePhoneSheet(false);
          });
        }
      }
      if (on) {
        sheet.setAttribute("role", "dialog");
        sheet.setAttribute("aria-modal", "true");
        if (sheet.getAttribute("data-sheet-title")) sheet.setAttribute("aria-label", sheet.getAttribute("data-sheet-title"));
      } else {
        sheet.removeAttribute("role");
        sheet.removeAttribute("aria-modal");
        if (openSheet === sheet) closePhoneSheet(false);
      }
      var t = sheetTriggers(sheet);
      for (j = 0; j < t.length; j++) {
        t[j].hidden = !on;
        t[j].setAttribute("aria-controls", sheet.id);
        t[j].setAttribute("aria-expanded", openSheet === sheet ? "true" : "false");
      }
    }
  }

  document.addEventListener("click", function (ev) {
    var el = ev.target && ev.target.closest ? ev.target.closest("[data-sheet-open], [data-sheet-close]") : null;
    if (!el) return;
    if (el.hasAttribute("data-sheet-close")) { closePhoneSheet(true); return; }
    var sheet = document.getElementById(el.getAttribute("data-sheet-open"));
    if (sheet) openPhoneSheet(sheet, el);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && openSheet) closePhoneSheet(true);
  });
  document.addEventListener("evesynapse:content-will-swap", function () { closePhoneSheet(false); });
  onContentReady(layoutPhoneSheets);
  layoutPhoneSheets(document);
  // A widget that builds a sheet after the page painted (the
  // character picker) lays it out through here.
  window.EveSynapseSheets = { layout: layoutPhoneSheets };
  if (sheetQuery && sheetQuery.addEventListener) {
    sheetQuery.addEventListener("change", function () { layoutPhoneSheets(document); });
  }

  // --- Collapsible sections -----------------------------------
  // Folding lives at the smallest sensible unit on each page:
  //   - .foldable sections (the h2/h3 blocks inside a page panel)
  //     fold independently, section by section;
  //   - .card widgets fold whole (Home widgets, Sync cards);
  //   - the page .panel itself folds whole only when it wraps no
  //     .foldable section and no cards, single-block pages like
  //     Killmails or Wars, where the whole window IS the section.
  // Sections marked data-fold="closed" start folded; that state
  // is applied here, on load, so with JavaScript disabled every
  // section is simply visible, folding is pure enhancement and
  // nothing is ever hidden in the raw markup.
  function setFolded(container, btn, folded) {
    container.classList.toggle("folded", folded);
    btn.textContent = folded ? "+" : "–"; // + when folded, en dash to fold
    btn.setAttribute("aria-expanded", folded ? "false" : "true");
    btn.setAttribute("aria-label", folded ? "Expand section" : "Collapse section");
  }

  function addFold(container, heading) {
    if (!container || !heading) return;
    if (heading.querySelector(":scope > .foldbtn")) return;
    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "foldbtn";
    btn.addEventListener("click", function () {
      setFolded(container, btn, !container.classList.contains("folded"));
    });
    heading.appendChild(btn);
    container.classList.add("has-fold");
    setFolded(container, btn, container.getAttribute("data-fold") === "closed");
  }

  // Fold buttons are added per node, so re-running over fresh
  // swapped markup is safe; the old nodes (and their buttons)
  // are discarded with the swap.
  function initFolds(root) {
    var foldables = root.querySelectorAll(".foldable");
    for (var i = 0; i < foldables.length; i++) {
      // data-fold="never": keep the foldable section styling but
      // don't offer a fold button (Issue 17).
      if (foldables[i].getAttribute("data-fold") === "never") continue;
      addFold(foldables[i], foldables[i].querySelector(":scope > h2, :scope > h3"));
    }

    var cards = root.querySelectorAll(".card");
    for (var j = 0; j < cards.length; j++) {
      // Home modules expand instead of folding (see Expanders).
      if (cards[j].closest(".home-grid")) continue;
      // data-fold="never" on a card: one window that is the page (the
      // sign-up question), nothing to fold.
      if (cards[j].getAttribute("data-fold") === "never") continue;
      addFold(cards[j], cards[j].querySelector(":scope > h2, :scope > h3"));
    }
  }
  onContentReady(initFolds);
  initFolds(document);

  // Group whole quantities when the user leaves the field. Keep the digits
  // as text so large values retain their exact precision.
  document.addEventListener("focusout", function (ev) {
    var input = ev.target;
    if (!input.matches("input[data-group-quantity]")) return;
    var text = input.value.trim();
    if (/^\d+$/.test(text)) input.value = text.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  });

  // --- Confirmed forms ------------------------------------------
  // A form carrying data-confirm asks before it submits (CSP rules
  // out inline handlers). A submitting button (a form's secondary
  // action, like a delete beside a save) may carry the question
  // itself, so only that button's click is questioned. Delegated,
  // so swapped pages need nothing.
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    var q = (ev.submitter && ev.submitter.getAttribute ? ev.submitter.getAttribute("data-confirm") : null) ||
      (form && form.getAttribute ? form.getAttribute("data-confirm") : null);
    if (q && !window.confirm(q)) ev.preventDefault();
  }, true);

  // --- Tabs ----------------------------------------------------
  // A [data-tabs] tablist renders hidden, its panels all showing
  // under their own headings: that is the page without JavaScript.
  // Here the list appears, one panel shows at a time, and the
  // container gets .tabs-on so the CSS can drop the per-panel
  // headings the tabs now carry. Arrow keys move along the list; a
  // URL hash naming a panel, or anything inside one, opens it.
  //
  // Link tabs (data-tabs-param, the "ui-tabbar" partial) render
  // visible with the server's choice of panel already showing, each
  // tab a link to ?<param>=<key>, so they work without JavaScript.
  // Here a plain click switches the panel in place and writes the
  // tab's address into the location bar, so the tab can be shared,
  // with no reload. A modified click still opens the link.
  var tabLists = [];
  function initTabs(root) {
    var lists = root.querySelectorAll("[data-tabs]");
    for (var i = 0; i < lists.length; i++) setupTabs(lists[i]);
  }
  // tabForTarget finds, in every live tab list, the tab whose panel
  // is or holds the element with this id.
  function tabForTarget(id) {
    var el = id ? document.getElementById(id) : null;
    var panel = el && el.closest ? el.closest('[role="tabpanel"]') : null;
    if (!panel || !panel.id) return null;
    for (var i = 0; i < tabLists.length; i++) {
      var l = tabLists[i];
      if (!l.list.isConnected) continue;
      for (var j = 0; j < l.tabs.length; j++) {
        if (l.tabs[j].getAttribute("aria-controls") === panel.id) return { tab: l.tabs[j], select: l.select };
      }
    }
    return null;
  }
  function setupTabs(list) {
    if (list.getAttribute("data-tabs-ready")) return;
    list.setAttribute("data-tabs-ready", "1");
    var tabs = Array.prototype.slice.call(list.querySelectorAll('[role="tab"]'));
    if (!tabs.length) return;
    var linked = list.hasAttribute("data-tabs-param");
    function panelOf(tab) { return document.getElementById(tab.getAttribute("aria-controls")); }
    function select(tab, focus, share) {
      tabs.forEach(function (t) {
        var on = t === tab;
        t.setAttribute("aria-selected", on ? "true" : "false");
        t.tabIndex = on ? 0 : -1;
        var p = panelOf(t);
        if (p) p.hidden = !on;
      });
      if (focus) tab.focus();
      if (linked && share && window.history && window.history.replaceState) {
        var u = new URL(tab.getAttribute("href"), window.location.href);
        window.history.replaceState(window.history.state, "", u.pathname + u.search);
      }
    }
    tabLists = tabLists.filter(function (l) { return l.list.isConnected; });
    tabLists.push({ list: list, tabs: tabs, select: select });
    tabs.forEach(function (t, n) {
      t.addEventListener("click", function (ev) {
        if (linked && (ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey)) return;
        if (linked) ev.preventDefault();
        select(t, false, true);
      });
      t.addEventListener("keydown", function (ev) {
        var k = ev.key, to = -1;
        if (k === "ArrowRight") to = (n + 1) % tabs.length;
        else if (k === "ArrowLeft") to = (n - 1 + tabs.length) % tabs.length;
        else if (k === "Home") to = 0;
        else if (k === "End") to = tabs.length - 1;
        if (to < 0) return;
        ev.preventDefault();
        select(tabs[to], true, true);
      });
    });
    var start = null;
    var hit = tabForTarget(window.location.hash ? window.location.hash.slice(1) : "");
    if (hit && tabs.indexOf(hit.tab) >= 0) start = hit.tab;
    if (!start) {
      tabs.forEach(function (t) {
        if (!start && t.getAttribute("aria-selected") === "true") start = t;
      });
    }
    if (!start) start = tabs[0];
    list.hidden = false;
    if (list.parentElement) list.parentElement.classList.add("tabs-on");
    select(start, false, false);
    // A row that scrolls sideways brings the shown tab into view.
    if (linked && list.scrollWidth > list.clientWidth) {
      var over = start.getBoundingClientRect().right - list.getBoundingClientRect().right;
      if (over > 0) list.scrollLeft += over;
    }
  }
  onContentReady(initTabs);
  initTabs(document);

  // --- Chart text scale ----------------------------------------
  // A chart's SVG (.pchart) stretches to its panel, and the text in
  // it would stretch too: huge on a wide page, tiny on a phone. Each
  // chart gets --chart-text-scale, its viewBox width over its drawn
  // width, which style.css multiplies its label size by, and keeps it
  // as the panel resizes.
  var chartTextRO = window.ResizeObserver ? new window.ResizeObserver(function (entries) {
    for (var i = 0; i < entries.length; i++) scaleChartText(entries[i].target);
  }) : null;
  function scaleChartText(svg) {
    var vb = svg.viewBox && svg.viewBox.baseVal;
    var w = svg.getBoundingClientRect().width;
    if (!vb || !vb.width || !w) return;
    svg.style.setProperty("--chart-text-scale", (vb.width / w).toFixed(4));
  }
  function initChartText(root) {
    var svgs = root.querySelectorAll(".pchart svg[viewBox]");
    for (var i = 0; i < svgs.length; i++) {
      if (svgs[i].getAttribute("data-text-scaled")) continue;
      svgs[i].setAttribute("data-text-scaled", "1");
      scaleChartText(svgs[i]);
      if (chartTextRO) chartTextRO.observe(svgs[i]);
    }
  }
  onContentReady(initChartText);
  initChartText(document);
  // A same-page link to a panel, or to anything inside one (a stat
  // tile pointing at its section), opens that panel too. Shell code: app.js runs once, so
  // this binds once, and it looks the tab up at the time, so
  // swapped-in pages need nothing.
  window.addEventListener("hashchange", function () {
    var id = window.location.hash ? window.location.hash.slice(1) : "";
    var hit = tabForTarget(id);
    if (!hit || hit.tab.getAttribute("aria-selected") === "true") return;
    hit.select(hit.tab, false, false);
    var el = document.getElementById(id);
    if (el && el.scrollIntoView) el.scrollIntoView();
  });

  // --- Expanders -------------------------------------------------
  // One mechanism for every summary/detail pair. A detail block
  // carries data-wmore; its control carries data-expand naming the
  // block's id. Table rows with a detail row of their own (the fleet
  // overview) render their control server-side and use the same
  // switch. Without JavaScript nothing is hidden: every detail block
  // simply renders open. Home widgets do not use it: their cards are
  // exactly their cells, and Expand (home.js) shows a widget's
  // largest form instead.
  var expandSeq = 0;
  function setExpanded(ctrl, panels, open) {
    for (var p = 0; p < panels.length; p++) panels[p].hidden = !open;
    ctrl.setAttribute("aria-expanded", open ? "true" : "false");
    var owner = ctrl.getAttribute("data-expand-owner");
    var ownerEl = owner ? document.getElementById(owner) : null;
    if (ownerEl) ownerEl.classList.toggle("expanded", open);
  }
  function bindExpander(ctrl, panels, open) {
    if (ctrl.hasAttribute("data-expand-bound")) return;
    ctrl.setAttribute("data-expand-bound", "1");
    var ids = [];
    for (var p = 0; p < panels.length; p++) {
      if (!panels[p].id) panels[p].id = "wmore-" + (++expandSeq);
      ids.push(panels[p].id);
    }
    ctrl.setAttribute("aria-controls", ids.join(" "));
    setExpanded(ctrl, panels, open);
    ctrl.addEventListener("click", function (ev) {
      ev.stopPropagation();
      setExpanded(ctrl, panels, panels[0].hidden);
    });
  }
  function initExpanders(root) {
    var ctrls = root.querySelectorAll ? root.querySelectorAll("[data-expand]") : [];
    for (var j = 0; j < ctrls.length; j++) {
      var target = document.getElementById(ctrls[j].getAttribute("data-expand"));
      if (target) bindExpander(ctrls[j], [target], false);
    }
  }
  onContentReady(initExpanders);
  initExpanders(document);

  // --- Live table filters ----------------------------------------
  // A .tbl-filter box narrows the table that follows it in the same
  // section as the reader types: no submit, no reload. Matching is
  // against one cell's text by default (an item name), or the whole
  // row with data-filter-match="row". The suggestion list offers the
  // distinct values of the data-filter-col column; picking one fills
  // the box and applies it. A group row (data-sort-barrier) stays
  // only while one of its rows does.
  function initTableFilters(root) {
    var boxes = root.querySelectorAll ? root.querySelectorAll("[data-table-filter]") : [];
    for (var b = 0; b < boxes.length; b++) wireTableFilter(boxes[b]);
  }
  function wireTableFilter(box) {
    if (box.hasAttribute("data-filter-on")) return;
    var section = box.closest("section") || box.parentElement;
    var table = section ? section.querySelector(".tw > table") : null;
    var input = box.querySelector("[data-filter-input]");
    if (!table || !input) return;
    box.setAttribute("data-filter-on", "1");
    var suggest = box.querySelector("[data-filter-suggest]");
    var none = box.querySelector("[data-filter-none]");
    var rowMode = box.getAttribute("data-filter-match") === "row";
    var col = parseInt(box.getAttribute("data-filter-col") || "0", 10);
    var rows = Array.prototype.slice.call(table.querySelectorAll("tbody > tr"));
    var cellText = function (row, idx) {
      var td = row.children[idx];
      if (!td) return "";
      var link = td.querySelector("a");
      return (link ? link.textContent : td.textContent).trim();
    };
    var rowKey = function (row) {
      return rowMode ? row.textContent.toLowerCase() : cellText(row, col).toLowerCase();
    };
    var names = [];
    var seen = {};
    rows.forEach(function (row) {
      if (row.hasAttribute("data-sort-barrier")) return;
      var n = cellText(row, col);
      if (n && !seen[n]) { seen[n] = 1; names.push(n); }
    });
    var apply = function () {
      var q = input.value.trim().toLowerCase();
      var shown = 0;
      var group = null;
      var groupShown = false;
      var settleGroup = function () {
        if (group) group.style.display = groupShown ? "" : "none";
      };
      rows.forEach(function (row) {
        if (row.hasAttribute("data-sort-barrier")) {
          settleGroup();
          group = row;
          groupShown = false;
          return;
        }
        var ok = !q || rowKey(row).indexOf(q) !== -1;
        row.style.display = ok ? "" : "none";
        if (ok) { shown++; groupShown = true; }
      });
      settleGroup();
      if (none) none.hidden = shown > 0 || !q;
      return shown;
    };
    var closeSuggest = function () {
      if (suggest) { suggest.hidden = true; suggest.innerHTML = ""; }
      input.removeAttribute("aria-activedescendant");
    };
    var pick = function (value) {
      input.value = value;
      apply();
      closeSuggest();
      input.focus();
    };
    var openSuggest = function () {
      if (!suggest) return;
      var q = input.value.trim().toLowerCase();
      if (!q) { closeSuggest(); return; }
      var hits = names.filter(function (n) { return n.toLowerCase().indexOf(q) !== -1; });
      hits.sort(function (a, c) {
        var ai = a.toLowerCase().indexOf(q);
        var ci = c.toLowerCase().indexOf(q);
        return ai - ci || (a < c ? -1 : 1);
      });
      hits = hits.slice(0, 8);
      if (!hits.length) { closeSuggest(); return; }
      suggest.innerHTML = "";
      hits.forEach(function (n, i) {
        var btn = document.createElement("button");
        btn.type = "button";
        btn.className = "tbl-filter-opt";
        btn.id = "tfs-" + i;
        btn.textContent = n;
        btn.addEventListener("mousedown", function (ev) {
          ev.preventDefault();
          pick(n);
        });
        suggest.appendChild(btn);
      });
      suggest.hidden = false;
    };
    var activeOpt = function (dir) {
      if (!suggest || suggest.hidden) { openSuggest(); return; }
      var opts = suggest.querySelectorAll(".tbl-filter-opt");
      if (!opts.length) return;
      var cur = -1;
      opts.forEach(function (o, i) { if (o.classList.contains("on")) cur = i; });
      cur = (cur + dir + opts.length) % opts.length;
      opts.forEach(function (o, i) {
        o.classList.toggle("on", i === cur);
        if (i === cur) input.setAttribute("aria-activedescendant", o.id);
      });
    };
    input.addEventListener("input", function () { apply(); openSuggest(); });
    input.addEventListener("focus", openSuggest);
    input.addEventListener("blur", function () { setTimeout(closeSuggest, 120); });
    input.addEventListener("keydown", function (ev) {
      if (ev.key === "ArrowDown") { ev.preventDefault(); activeOpt(1); }
      else if (ev.key === "ArrowUp") { ev.preventDefault(); activeOpt(-1); }
      else if (ev.key === "Enter") {
        var on = suggest && !suggest.hidden ? suggest.querySelector(".tbl-filter-opt.on") : null;
        if (on) { ev.preventDefault(); pick(on.textContent); }
      } else if (ev.key === "Escape") { closeSuggest(); }
    });
    var thead = table.querySelector("thead");
    if (thead) thead.addEventListener("click", function () { setTimeout(apply, 30); });
    apply();
  }
  onContentReady(initTableFilters);
  initTableFilters(document);

  // --- Nav: Escape folds an open branch back up -----------------
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    // (The character switcher in the top bar closes itself, with its
    // motion: see the end of this file.)
    var open = document.querySelectorAll("details.branch[open]:not(.topbar-switcher)");
    for (var i = 0; i < open.length; i++) open[i].removeAttribute("open");
  });

  // --- Live countdowns ---------------------------------------
  // Any element carrying data-finish (RFC3339) counts down to
  // that moment (home widgets, character page training line).
  // Without JS the server-rendered remainder stays.
  // One ticker for the whole document: each tick reads every
  // countdown standing in it, so content that arrives in part (a
  // home card swapped in alone) joins the same ticker instead of
  // replacing it. The will-swap event stops it before the old
  // nodes go away, and the ready event starts it again.
  var countdownTimer = null;
  function fmtLeft(ms) {
    if (ms <= 0) return "done";
    var s = Math.floor(ms / 1000);
    var d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600),
        m = Math.floor((s % 3600) / 60), sec = s % 60;
    if (d > 0) return "in " + d + "d " + h + "h " + m + "m";
    if (h > 0) return "in " + h + "h " + m + "m";
    if (m > 0) return "in " + m + "m " + sec + "s";
    return "in " + sec + "s";
  }
  function stopCountdowns() {
    if (countdownTimer !== null) {
      window.clearInterval(countdownTimer);
      countdownTimer = null;
    }
  }
  function tickCountdowns() {
    var countdowns = document.querySelectorAll("[data-finish]");
    for (var i = 0; i < countdowns.length; i++) {
      var t = Date.parse(countdowns[i].getAttribute("data-finish"));
      if (!isNaN(t)) countdowns[i].textContent = fmtLeft(t - Date.now());
    }
    return countdowns.length;
  }
  function initCountdowns() {
    if (!tickCountdowns() || countdownTimer !== null) return;
    countdownTimer = window.setInterval(tickCountdowns, 1000);
  }
  document.addEventListener("evesynapse:content-will-swap", stopCountdowns);
  onContentReady(initCountdowns);
  initCountdowns();

  // --- Beaten only filter (My Orders) ----------------------------
  // The open-orders table marks rows beaten at their station
  // server-side (data-beaten); this checkbox just hides the
  // unmarked rows in place. No fetch, no reload: unticking
  // restores every row. No JS: every row is simply visible.
  function initBeatenFilter(root) {
    var box = root.querySelector("[data-beaten-filter]");
    if (!box || box.hasAttribute("data-beaten-ready")) return;
    box.setAttribute("data-beaten-ready", "1");
    var section = document.getElementById(box.getAttribute("data-beaten-filter")) || box.closest("section");
    if (!section) return;
    var rows = section.querySelectorAll("tbody tr");
    box.addEventListener("change", function () {
      for (var i = 0; i < rows.length; i++) {
        var beaten = rows[i].hasAttribute("data-beaten");
        rows[i].style.display = box.checked && !beaten ? "none" : "";
      }
    });
  }
  onContentReady(initBeatenFilter);
  initBeatenFilter(document);

  // --- Notification cards: touch swipe ---------------------------
  // A notification card swipes like the briefing deck cards do
  // (pointerdown/pointerup, 48px, mostly horizontal). Left
  // dismisses it: the kind is marked read and the card slides
  // out. Right opens it: the bell-menu form submits, a list row
  // follows its link. A tap is not a swipe: it never moves far
  // enough to cross the threshold, so clicks keep working.
  function notifySwipeDismiss(card, kind) {
    var body = new URLSearchParams();
    body.set("kind", kind);
    if (window.fetch) {
      fetch("/notifications/read", {
        method: "POST",
        headers: { "X-Requested-With": "XMLHttpRequest" },
        body: body,
        credentials: "same-origin",
        keepalive: true
      }).catch(function () {});
    }
    card.classList.add("notify-swiped");
    setTimeout(function () { if (card.parentNode) card.parentNode.removeChild(card); }, 240);
  }
  function initNotifySwipe(root) {
    var cards = root.querySelectorAll("[data-notify-card]");
    for (var i = 0; i < cards.length; i++) {
      (function (card) {
        var kind = card.getAttribute("data-kind") || "";
        var sx = 0, sy = 0, tracking = false;
        card.addEventListener("pointerdown", function (e) {
          if (e.button !== undefined && e.button !== 0) return;
          sx = e.clientX; sy = e.clientY; tracking = true;
        });
        card.addEventListener("pointerup", function (e) {
          if (!tracking) return;
          tracking = false;
          var dx = e.clientX - sx, dy = e.clientY - sy;
          if (Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(dy) * 1.4) {
            card._notifySwipedAt = Date.now();
            if (dx < 0) {
              if (kind) notifySwipeDismiss(card, kind);
            } else {
              if (card.tagName === "FORM") {
                card.submit();
              } else {
                var url = card.getAttribute("data-url");
                if (url) window.location.href = url;
              }
            }
          }
        });
        card.addEventListener("click", function (e) {
          if (card._notifySwipedAt && Date.now() - card._notifySwipedAt < 350) {
            e.preventDefault();
            e.stopPropagation();
          }
        }, true);
      })(cards[i]);
    }
  }
  onContentReady(initNotifySwipe);
  initNotifySwipe(document);

  // --- Search suggestions -------------------------------------
  // One autocomplete widget behind every search box: the market
  // and watchlist finders, the planner, the skill-plan add box,
  // the Items DB search, and the banner's global search. Each
  // box names its feed (a pool of the one suggestion endpoint)
  // and what a pick does; without one of them the plain form
  // still submits exactly as before.
  // hitLabel fills a result's type line: a system's security status
  // in its color, then the label text.
  function hitLabel(el, it) {
    if (it.sec) {
      var sec = document.createElement("span");
      sec.className = "sec sec-" + (it.secTier || 0);
      sec.textContent = it.sec;
      el.appendChild(sec);
    }
    el.appendChild(document.createTextNode(it.label || it.sub || ""));
  }
  window.EveSynapseHitLabel = hitLabel;

  function attachSuggest(input, list, endpoint, onPick) {
    if (!input || !list || !window.fetch) return null;
    if (input.dataset.suggestBound) return input.__suggest || null;
    input.dataset.suggestBound = "1";
    var items = [];
    var selected = -1;
    var timer = null;
    var retryTimer = null;
    var pendingRetries = 0;
    var lastQuery = input.value.trim();
    var seq = 0;

    function isPending(it) {
      return !!(it && it.kind === "pilot-pending");
    }
    function nextSelectable(from, delta) {
      if (!items.length) return -1;
      var idx = from < 0 ? (delta > 0 ? -1 : 0) : from;
      for (var step = 0; step < items.length; step++) {
        idx = (idx + delta + items.length) % items.length;
        if (!isPending(items[idx])) return idx;
      }
      return -1;
    }

    function close() {
      seq++;
      if (timer) window.clearTimeout(timer);
      timer = null;
      if (retryTimer) window.clearTimeout(retryTimer);
      retryTimer = null;
      list.hidden = true;
      items = [];
      selected = -1;
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
    }

    function paint() {
      list.innerHTML = "";
      if (selected < 0 || selected >= items.length) {
        input.removeAttribute("aria-activedescendant");
      }
      items.forEach(function (it, idx) {
        var li = document.createElement("li");
        li.id = list.id + "-" + idx;
        li.setAttribute("role", "option");
        li.setAttribute("aria-selected", idx === selected ? "true" : "false");
        var name = document.createElement("span");
        name.textContent = it.name;
        li.appendChild(name);
        if (it.label || it.sub || it.sec) {
          var lab = document.createElement("span");
          lab.className = "sug-label";
          hitLabel(lab, it);
          li.appendChild(lab);
        }
        if (idx === selected) {
          li.className = "sel";
          input.setAttribute("aria-activedescendant", li.id);
        }
        if (isPending(it)) {
          // A name search still warming: shown, never a pick.
          li.className = (li.className ? li.className + " " : "") + "pending";
          li.setAttribute("aria-disabled", "true");
          list.appendChild(li);
          return;
        }
        // mousedown, not click: it fires before the input's blur,
        // so the pick lands before anything can close the list.
        li.addEventListener("mousedown", function (ev) {
          ev.preventDefault();
          pick(idx);
        });
        // Touch: tap selects without stealing the scroll.
        li.addEventListener("touchstart", function (ev) {
          ev.preventDefault();
          pick(idx);
        }, { passive: false });
        list.appendChild(li);
      });
      list.hidden = items.length === 0;
      input.setAttribute("aria-expanded", items.length ? "true" : "false");
    }

    function pick(idx) {
      var it = items[idx];
      if (!it || isPending(it)) return;
      close();
      onPick(it, input);
    }

    function query(q) {
      var reqSeq = ++seq;
      // The server's own cache header governs: a settled answer
      // may be reused for its short window, and a pending one
      // arrives marked no-store so the re-ask below still fires.
      fetch(endpoint(q), {
        headers: { "Accept": "application/json" }
      }).then(function (resp) {
        return resp.ok ? resp.json() : [];
      }).then(function (rows) {
        if (reqSeq !== seq || input.value.trim() !== q) return; // closed or typed past this result
        items = Array.isArray(rows) ? rows : [];
        selected = -1;
        paint();
        // A pilot-name search still warming re-asks on a short
        // fuse; the same query returns the real suggestion once
        // the record lands. Bounded, and only while this exact
        // text is still in the box.
        if (retryTimer) window.clearTimeout(retryTimer);
        retryTimer = null;
        var hasPending = false;
        for (var i = 0; i < items.length; i++) {
          if (isPending(items[i])) { hasPending = true; break; }
        }
        if (hasPending && pendingRetries < 14) {
          pendingRetries++;
          // The lookup is woken the moment the name is noted, so
          // the first answers come quickly; then it backs off.
          retryTimer = window.setTimeout(function () { query(q); }, pendingRetries <= 6 ? 700 : 2500);
        } else if (!hasPending) {
          pendingRetries = 0;
        }
      }).catch(function () { close(); });
    }

    input.addEventListener("input", function () {
      var q = input.value.trim();
      if (q === lastQuery) return;
      lastQuery = q;
      if (timer) window.clearTimeout(timer);
      if (retryTimer) window.clearTimeout(retryTimer);
      retryTimer = null;
      pendingRetries = 0;
      if (q.length < 2) { close(); return; }
      // Asked once typing pauses, not on every key.
      timer = window.setTimeout(function () { query(q); }, 250);
    });

    input.addEventListener("keydown", function (ev) {
      if (list.hidden) return;
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        if (!items.length) return;
        selected = nextSelectable(selected, ev.key === "ArrowDown" ? 1 : -1);
        paint();
      } else if (ev.key === "Enter") {
        if (selected >= 0) {
          ev.preventDefault();
          pick(selected);
        } else {
          // No selection: close the list and let the form submit the typed query.
          close();
        }
      } else if (ev.key === "Escape") {
        close();
      }
    });

    input.addEventListener("blur", function () {
      // Let a mousedown pick win the race, then close.
      window.setTimeout(close, 120);
    });
    var form = input.form;
    if (form) form.addEventListener("submit", function () { close(); });

    var api = {
      close: close,
      fetch: function (q) {
        if (q.length < 2) { close(); return; }
        lastQuery = q;
        if (timer) window.clearTimeout(timer);
        timer = null;
        query(q);
      }
    };
    input.__suggest = api;
    return api;
  }

  function suggestURL(base, pool) {
    return function (q) {
      return base + "?q=" + encodeURIComponent(q) + (pool ? "&pool=" + pool : "");
    };
  }

  // Page search boxes re-attach over fresh swapped markup;
  // each attachSuggest binds the input in front of it, and the old
  // inputs leave with the old page. The banner search below lives
  // in the shell and binds exactly once.
  function initPageSuggest(root) {
    // Market: a pick jumps straight to that item's market page,
    // keeping the region the page is showing.
    (function () {
      var regionField = root.querySelector("#market-region");
      attachSuggest(
        root.querySelector("#market-q"),
        root.querySelector("#market-suggest"),
        suggestURL("/market/suggest", null),
        function (it) {
          var url = "/market/?type=" + encodeURIComponent(it.id);
          if (regionField && regionField.value) {
            url += "&region=" + encodeURIComponent(regionField.value);
          }
          window.location.href = url;
        });
    })();

    // Killboard: a pick jumps to that name's scoped feed.
    (function () {
      attachSuggest(
        root.querySelector("#kb-q"),
        root.querySelector("#kb-suggest"),
        suggestURL("/intel/kills/suggest", null),
        function (it) {
          window.location.href = "/intel/kills/?" + encodeURIComponent(it.kind) + "=" + encodeURIComponent(it.id);
        });
    })();

    // A console directory's filter box (Assets' station list, or any
    // box marked data-dir-filter) narrows its directory rows by name,
    // in place.
    (function () {
      var filter = root.querySelector("#assets-dirfilter, [data-dir-filter]");
      if (!filter) return;
      var pane = filter.closest(".l-pane") || root;
      var tree = pane.querySelector("[data-asset-tree]");
      if (tree) {
        var expanded = new Map();
        function filterBranch(branch, needle, inherited) {
          var details = branch.querySelector(":scope > details");
          var link = branch.querySelector(":scope > a, :scope > details > summary > a");
          var matches = inherited || link.dataset.name.toLowerCase().includes(needle);
          var childMatches = false;
          if (details) {
            details.querySelectorAll(":scope > ul > li").forEach(function (child) {
              if (filterBranch(child, needle, matches)) childMatches = true;
            });
            if (needle) {
              if (!expanded.has(details)) expanded.set(details, details.open);
              details.open = childMatches;
            } else if (expanded.has(details)) {
              details.open = expanded.get(details);
            }
          }
          branch.hidden = !matches && !childMatches;
          return !branch.hidden;
        }
        filter.addEventListener("input", function () {
          var needle = filter.value.trim().toLowerCase();
          tree.querySelectorAll(":scope > li").forEach(function (branch) {
            filterBranch(branch, needle, false);
          });
          if (!needle) expanded.clear();
        });
        return;
      }
      var items = pane.querySelectorAll(".diritem");
      filter.addEventListener("input", function () {
        var needle = filter.value.trim().toLowerCase();
        items.forEach(function (el) {
          var name = (el.getAttribute("data-name") || "").toLowerCase();
          el.hidden = needle !== "" && name.indexOf(needle) === -1;
        });
      });
    })();

    // Assets: the container strip's expander. The toggle exists
    // solely when the cans overflow the compact cap. The
    // threshold is the compact layout itself, measured (content
    // height against the capped grid), never a can count.
    // Opening grows only the grid's own scroll area.
    (function () {
      var grid = root.querySelector("#assets-cangrid");
      if (!grid) return;
      var strip = grid.closest(".canstrip");
      var toggle = root.querySelector("#assets-cantoggle");
      var closedLabel = toggle ? toggle.textContent : "";
      function setOpen(open) {
        if (!strip || !toggle) return;
        strip.classList.toggle("open", open);
        toggle.setAttribute("aria-expanded", open ? "true" : "false");
        toggle.textContent = open ? "Show fewer" : closedLabel;
      }
      function overflows() {
        if (!strip) return false;
        var wasOpen = strip.classList.contains("open");
        if (wasOpen) strip.classList.add("measuring");
        var over = grid.scrollHeight > grid.clientHeight + 1;
        if (wasOpen) strip.classList.remove("measuring");
        return over;
      }
      function refreshToggle() {
        if (!toggle || !strip) return;
        var over = overflows();
        toggle.hidden = !over;
        if (!over) setOpen(false);
      }
      if (toggle) {
        toggle.addEventListener("click", function () {
          setOpen(!strip.classList.contains("open"));
        });
      }
      refreshToggle();
      // One resize listener however often the page swaps: it
      // always calls the newest strip's refresh.
      window.__canRefresh = refreshToggle;
      if (!window.__canResizeBound) {
        window.__canResizeBound = true;
        var resizeTimer = null;
        window.addEventListener("resize", function () {
          if (resizeTimer) window.clearTimeout(resizeTimer);
          resizeTimer = window.setTimeout(function () {
            if (window.__canRefresh) window.__canRefresh();
          }, 150);
        });
      }

    })();

    // Assets: suggestions come from what the characters in scope
    // actually own (each says whose it is), and the search is live.
    // Typing (debounced) and submitting both ride the shell's swap to
    // the results URL so the page never reloads; only a typing swap
    // asks for suggestions after the swap lands, never an explicit
    // submit, suggestion pick, or Escape.
    (function () {
      var form = root.querySelector("#assets-search");
      var input = root.querySelector("#assets-q");
      var list = root.querySelector("#assets-suggest");
      if (!form || !input) return;
      var suggest = attachSuggest(
        input,
        list,
        function (q) {
          var url = "/assets/suggest?q=" + encodeURIComponent(q);
          var scopeEl = form.querySelector('input[name="scope"]');
          if (scopeEl && scopeEl.value) {
            url += "&scope=" + encodeURIComponent(scopeEl.value);
          }
          return url;
        },
        function (it, box) {
          box.value = it.name;
          if (box.form) {
            if (box.form.requestSubmit) box.form.requestSubmit();
            else box.form.submit();
          }
        });
      if (form.dataset.liveSearchBound) return;
      form.dataset.liveSearchBound = "1";
      var stash = window.__assetsLiveSearch;
      if (stash && stash.q === input.value) {
        window.__assetsLiveSearch = null;
        try {
          input.focus();
          input.setSelectionRange(stash.caret, stash.caret);
        } catch (e) { /* the box keeps the browser's default focus */ }
        if (stash.suggest && suggest && input.value.trim().length >= 2) {
          suggest.fetch(input.value.trim());
        }
      }
      var last = input.value;
      var timer = null;
      var dismissed = false;
      function go(wantSuggest) {
        last = input.value;
        if (suggest) suggest.close();
        var params = new URLSearchParams(new FormData(form));
        window.__assetsLiveSearch = {
          q: last,
          caret: input.selectionStart == null ? last.length : input.selectionStart,
          suggest: !!wantSuggest
        };
        var a = document.createElement("a");
        a.href = form.action + "?" + params.toString();
        document.body.appendChild(a);
        a.click();
        a.remove();
      }
      input.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape") dismissed = true;
      });
      input.addEventListener("input", function () {
        dismissed = false;
        if (timer) window.clearTimeout(timer);
        timer = window.setTimeout(function () {
          if (input.value !== last) go(!dismissed);
        }, 250);
      });
      form.addEventListener("submit", function (ev) {
        ev.preventDefault();
        dismissed = true;
        if (timer) window.clearTimeout(timer);
        go(false);
      });
    })();

    // Sync and Admin (administrators): find one character among all of
    // them. A pick goes straight to that character's data, or to the
    // account it belongs to; typing a name and pressing Enter does the
    // same through the plain form.
    attachSuggest(
      root.querySelector("#sync-character-q"),
      root.querySelector("#sync-character-suggest"),
      suggestURL("/admin/suggest", null),
      function (it) { window.location.href = "/admin/sync/?character=" + encodeURIComponent(it.id); });
    attachSuggest(
      root.querySelector("#admin-q"),
      root.querySelector("#admin-suggest"),
      suggestURL("/admin/suggest", null),
      function (it) { window.location.href = "/admin/?q=" + encodeURIComponent(it.id); });

    // Search boxes that name their own feed (data-suggest): the
    // doctrine pages and the fit browsers. A suggestion that is a
    // link is followed; any other fills the box, and where the box
    // names a hidden field (data-suggest-target) that takes what
    // was picked, until the box is typed in again.
    Array.prototype.forEach.call(root.querySelectorAll("input[data-suggest]"), function (input) {
      var base = input.getAttribute("data-suggest");
      var target = document.getElementById(input.getAttribute("data-suggest-target") || "");
      if (target) input.addEventListener("input", function () { target.value = ""; });
      attachSuggest(input, document.getElementById(input.getAttribute("aria-controls")),
        function (q) { return base + (base.indexOf("?") === -1 ? "?" : "&") + "q=" + encodeURIComponent(q); },
        function (it, input) {
          if (it.url) { window.location.href = it.url; return; }
          input.value = it.name;
          if (target) target.value = it.value || it.id;
        });
    });

    // Watchlist finder: a pick watches that exact item at once (the
    // same post the Watch buttons make); the keyword matches only list
    // when the box is submitted without a pick.
    (function () {
      var input = root.querySelector("#watch-q");
      attachSuggest(input, root.querySelector("#watch-suggest"),
        suggestURL("/items/search.json", "market"),
        function (it, input) {
          input.value = it.name;
          var form = document.createElement("form");
          form.method = "post";
          form.action = "/market/watch";
          form.hidden = true;
          var fields = {
            action: "add", type: String(it.id),
            region: input.getAttribute("data-watch-region") || "",
            threshold: "5", next: input.getAttribute("data-watch-next") || "/market/"
          };
          Object.keys(fields).forEach(function (name) {
            var field = document.createElement("input");
            field.type = "hidden";
            field.name = name;
            field.value = fields[name];
            form.appendChild(field);
          });
          document.body.appendChild(form);
          form.submit();
        });
    })();

    // Planner: a pick opens that product's plan.
    attachSuggest(
      root.querySelector("#planner-q"),
      root.querySelector("#planner-suggest"),
      suggestURL("/items/search.json", "planner"),
      function (it) {
        window.location.href = "/planner/?product=" + encodeURIComponent(it.id);
      });

    // Skill-plan add box: a pick fills the exact skill name and
    // runs the search, which offers the level picker as usual.
    (function () {
      var input = root.querySelector("#skill-q");
      attachSuggest(input, root.querySelector("#skill-suggest"),
        suggestURL("/items/search.json", "skills"),
        function (it, input) {
          input.value = it.name;
          if (input.form) input.form.submit();
        });
    })();

    // Items DB search: a pick opens the item's details page.
    attachSuggest(
      root.querySelector("#items-q"),
      root.querySelector("#items-suggest"),
      suggestURL("/items/search.json", "all"),
      function (it) {
        window.location.href = "/items/type/" + encodeURIComponent(it.id) + "/";
      });
  }
  onContentReady(initPageSuggest);
  initPageSuggest(document);

  // Banner global search: items, your characters, systems, regions,
  // pilots and organizations the app already knows, each to its own
  // page.
  attachSuggest(
    document.getElementById("topbar-q"),
    document.getElementById("topbar-suggest"),
    function (q) { return "/search.json?all=1&q=" + encodeURIComponent(q); },
    function (it, input) {
      var url;
      if (it.kind === "all") {
        url = "/search/?q=" + encodeURIComponent(input.value.trim());
      } else if (it.kind === "character") {
        url = "/character/?character=" + encodeURIComponent(it.id);
      } else if (it.kind === "pilot") {
        url = "/pilot/?character=" + encodeURIComponent(it.id);
      } else if (it.kind === "corporation") {
        url = "/corporation/?corporation=" + encodeURIComponent(it.id);
      } else if (it.kind === "alliance") {
        url = "/alliance/?alliance=" + encodeURIComponent(it.id);
      } else if (it.kind === "system") {
        url = "/system/?system=" + encodeURIComponent(it.id);
      } else if (it.kind === "region") {
        url = "/region/?region=" + encodeURIComponent(it.id);
      } else {
        url = "/items/type/" + encodeURIComponent(it.id) + "/";
      }
      window.location.href = url;
    });
})();

// Live regions: a section rendered while its data is still
// warming polls its fragment endpoint and swaps itself in when
// the state leaves pending. The server renders the section again
// from stored rows only; polling stops as soon as the returned
// fragment settles. It never gives up while the fragment keeps
// answering pending: a fast cadence at first, then a slower
// steady one, so a slow first warm (a cold worker catching up
// after a restart) still fills the page in on its own instead
// of stranding the pending copy until a manual refresh. When
// the tab becomes visible again the next poll happens at once
// instead of whenever a throttled timer gets round to it.
(function () {
  if (!window.fetch) return;
  var kicks = [];

  // Arm the pending regions in fresh markup. Old regions leave
  // with the swap (their polls notice the detach and stop), and
  // the kick list resets so visibility wakes only live ones.
  function armRegions(root) {
    var regions = root.querySelectorAll("[data-live-region]");
    for (var i = 0; i < regions.length; i++) {
      arm(regions[i]);
    }
  }
  window.EveSynapseContent.onReady(armRegions);
  document.addEventListener("evesynapse:content-will-swap", function () {
    kicks = [];
  });

  function arm(region) {
    var url = region.getAttribute("data-poll-url");
    if (!url) return;
    var polls = 0;
    var timer = null;
    var stopped = false;

    function stop() {
      stopped = true;
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
    }
    function schedule() {
      if (stopped) return;
      // ~1.5s while the wait is young (the first minute or
      // so), then a steady ~5s for as long as it takes.
      timer = window.setTimeout(poll, polls < 40 ? 1500 : 5000);
    }
    function poll() {
      timer = null;
      if (stopped) return;
      if (!document.contains(region)) {
        stop();
        return;
      }
      polls += 1;
      window.fetch(url, {
        credentials: "same-origin",
        headers: { "X-Requested-With": "XMLHttpRequest" }
      }).then(function (resp) {
        return resp.text();
      }).then(function (html) {
        var probe = document.createElement("div");
        probe.innerHTML = html;
        var fresh = probe.querySelector("[data-poll-state]");
        if (!fresh) {
          // Not a fragment (a redirect to a full page, an
          // error): stop polling and let a reload show it.
          stop();
          window.location.reload();
          return;
        }
        var state = fresh.getAttribute("data-poll-state");
        if (state !== "pending" && state !== "loading") {
          stop();
          // The page title renders above the panel (base.html's
          // pagetitle block), outside this region, so a title
          // that depended on the loaded record would never catch
          // up. The fragment carries it as data-title-text; sync
          // the heading before the region itself is replaced.
          var titleText = fresh.getAttribute("data-title-text");
          if (titleText) {
            var h1 = document.querySelector("#main-content > h1");
            if (h1) {
              var gt = h1.querySelector(".gt");
              (gt || h1).textContent = titleText;
            }
          }
          region.outerHTML = html;
        } else {
          schedule();
        }
      }).catch(function () {
        // A failed poll is not news; the next one is already
        // scheduled and retries at the same cadence.
        schedule();
      });
    }
    kicks.push(function () {
      if (stopped) return;
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
      poll();
    });
    schedule();
  }

  armRegions(document);
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState !== "visible") return;
    for (var i = 0; i < kicks.length; i++) {
      kicks[i]();
    }
  });
})();

// --- Market history chart: day-point tooltips ---------------
// Hover (mouse) or focus (keyboard) follows the point; a tap
// pins the tip so it can be read, and the next tap, the same
// point again, or anywhere else, lets it go. Pressing and
// dragging across the chart scrubs to the nearest recorded day
// while the tip follows the pointer. Delegation on document
// throughout, so the live-region fragment swap that replaces
// the chart body keeps working untouched.
(function () {
  var pinned = null; // the .cdot holding the tip open by tap
  var scrub = null; // active pointer drag across a chart
  var suppressClickChart = null;
  var suppressClickUntil = 0;

  function tipOf(dot) {
    var chart = dot.closest ? dot.closest(".pchart") : null;
    return chart ? chart.querySelector(".ctip") : null;
  }

  function fill(tip, dot) {
    tip.innerHTML = "";
    var date = document.createElement("div");
    date.className = "ctip-date";
    date.textContent = dot.getAttribute("data-date");
    tip.appendChild(date);
    // Generic rows (the Profit charts): a JSON list of [label, value,
    // swatch class], each drawn with its series colour.
    var generic = dot.getAttribute("data-tip-rows");
    if (generic) {
      var list = [];
      try { list = JSON.parse(generic); } catch (e) { list = []; }
      for (var g = 0; g < list.length; g++) {
        var row = document.createElement("div");
        row.className = "ctip-row";
        var sw = document.createElement("span");
        sw.className = "ctip-sw" + (list[g][2] ? " pf-sw " + list[g][2] : "");
        row.appendChild(sw);
        var name = document.createElement("span");
        name.textContent = list[g][0];
        row.appendChild(name);
        var val = document.createElement("span");
        val.className = "ctip-val";
        val.textContent = list[g][1];
        row.appendChild(val);
        tip.appendChild(row);
      }
      return;
    }
    var rows = [];
    // Balance charts carry one figure; the Net worth chart breaks
    // its total into ISK and assets; market history dots carry the
    // full day. Render whichever the dot brought.
    var balance = dot.getAttribute("data-balance");
    if (dot.getAttribute("data-isk") !== null) {
      rows.push(["ISK", dot.getAttribute("data-isk") + " ISK"]);
      rows.push(["Assets & orders", dot.getAttribute("data-assets") + " ISK"]);
      rows.push(["Total", balance + " ISK"]);
    } else if (balance) {
      rows.push(["Balance", balance + " ISK"]);
    }
    // Market history dots: each row carries its series' legend
    // swatch, so a value reads against its line at a glance. High and
    // Low share the wick; rows with no line keep an empty swatch so
    // the names stay aligned.
    var swatched = false;
    if (dot.getAttribute("data-avg")) {
      swatched = true;
      if (dot.getAttribute("data-value")) rows.push(["Estimated value", dot.getAttribute("data-value") + " ISK", "legend-value"]);
      rows.push(["Daily Avg", dot.getAttribute("data-avg") + " ISK", "legend-price"]);
      rows.push(["High", dot.getAttribute("data-high") + " ISK", "legend-wick"]);
      rows.push(["Low", dot.getAttribute("data-low") + " ISK", "legend-wick"]);
      if (dot.getAttribute("data-ma7")) rows.push(["VWAP (7d)", dot.getAttribute("data-ma7") + " ISK", "legend-ma7"]);
      if (dot.getAttribute("data-ma30")) rows.push(["VWAP (30d)", dot.getAttribute("data-ma30") + " ISK", "legend-ma30"]);
      rows.push(["Units", dot.getAttribute("data-vol"), "legend-volume"]);
      if (dot.getAttribute("data-orders")) rows.push(["Orders", dot.getAttribute("data-orders"), "legend-orders"]);
    }
    for (var i = 0; i < rows.length; i++) {
      if (!swatched) {
        var line = document.createElement("div");
        line.textContent = rows[i][0] + ": " + rows[i][1];
        tip.appendChild(line);
        continue;
      }
      var r = document.createElement("div");
      r.className = "ctip-row";
      var s = document.createElement("span");
      s.className = "ctip-sw " + rows[i][2];
      r.appendChild(s);
      var n = document.createElement("span");
      n.textContent = rows[i][0];
      r.appendChild(n);
      var v = document.createElement("span");
      v.className = "ctip-val";
      v.textContent = rows[i][1];
      r.appendChild(v);
      tip.appendChild(r);
    }
  }

  function markSelected(dot) {
    var chart = dot.closest ? dot.closest(".pchart") : null;
    if (!chart) return;
    var selected = chart.querySelectorAll(".cdot.is-selected");
    for (var i = 0; i < selected.length; i++) {
      if (selected[i] !== dot) selected[i].classList.remove("is-selected");
    }
    dot.classList.add("is-selected");
  }

  function show(dot, clientX, clientY) {
    var tip = tipOf(dot);
    if (!tip) return;
    markSelected(dot);
    fill(tip, dot);
    tip.hidden = false;
    var chart = tip.parentElement;
    var crect = chart.getBoundingClientRect();
    var drect = dot.getBoundingClientRect();
    var left = (typeof clientX === "number")
      ? clientX - crect.left
      : drect.left - crect.left + drect.width / 2;
    var half = tip.offsetWidth / 2;
    if (left < half) left = half;
    if (left > crect.width - half) left = crect.width - half;
    tip.style.left = left + "px";
    // A tall hover column (the Profit charts) puts the tip at the
    // pointer's height, so it never hides above the plot.
    var top = drect.top - crect.top;
    if (typeof clientY === "number" && dot.hasAttribute("data-tip-rows") && drect.height > 40) {
      top = clientY - crect.top - 8;
    }
    tip.style.top = top + "px";
    crosshair(dot, true);
    syncCursor(dot, true);
  }

  function hide(dot) {
    var tip = tipOf(dot);
    if (tip) tip.hidden = true;
    if (dot) dot.classList.remove("is-selected");
    crosshair(dot, false);
    syncCursor(dot, false);
  }

  // crosshair draws a vertical line through every panel of a
  // scrubbable chart at the selected point, so the day reads across
  // price, volume and any strip under them.
  function crosshair(dot, on) {
    var chart = dot && dot.closest ? dot.closest(".pchart") : null;
    if (!chart || !chart.hasAttribute("data-chart-scrub")) return;
    var line = chart.querySelector(".chart-crosshair");
    if (!on) {
      if (line) line.hidden = true;
      return;
    }
    var svgs = chart.querySelectorAll("svg");
    if (!svgs.length) return;
    if (!line) {
      line = document.createElement("div");
      line.className = "chart-crosshair";
      line.setAttribute("aria-hidden", "true");
      chart.appendChild(line);
    }
    var crect = chart.getBoundingClientRect();
    var drect = dot.getBoundingClientRect();
    var first = svgs[0].getBoundingClientRect();
    var last = svgs[svgs.length - 1].getBoundingClientRect();
    line.style.left = (drect.left - crect.left + drect.width / 2) + "px";
    line.style.top = (first.top - crect.top) + "px";
    line.style.height = (last.bottom - first.top) + "px";
    line.hidden = false;
  }

  // Cursor sync across a page's time panels: a hit carrying a
  // data-bucket lights the same bucket in every other chart
  // that has it, cursor line and tip alike, so one bucket reads
  // across the panels at once. Any chart whose hits carry
  // data-bucket joins in; charts without it are untouched.
  var syncedMarks = [];
  function clearSynced() {
    for (var i = 0; i < syncedMarks.length; i++) {
      if (syncedMarks[i].line) syncedMarks[i].line.hidden = true;
      if (syncedMarks[i].tip) syncedMarks[i].tip.hidden = true;
    }
    syncedMarks = [];
  }
  function syncCursor(dot, on) {
    clearSynced();
    if (!on || !dot || !dot.getAttribute) return;
    var bucket = dot.getAttribute("data-bucket");
    if (!bucket) return;
    var own = chartOf(dot);
    var hits = document.querySelectorAll('.pf-hit[data-bucket="' + bucket + '"]');
    for (var j = 0; j < hits.length; j++) {
      var chart = chartOf(hits[j]);
      if (!chart || chart === own) continue;
      var svgs = chart.querySelectorAll("svg");
      if (!svgs.length) continue;
      var line = chart.querySelector(".chart-crosshair");
      if (!line) {
        line = document.createElement("div");
        line.className = "chart-crosshair";
        line.setAttribute("aria-hidden", "true");
        chart.appendChild(line);
      }
      var crect = chart.getBoundingClientRect();
      var drect = hits[j].getBoundingClientRect();
      var first = svgs[0].getBoundingClientRect();
      var lastS = svgs[svgs.length - 1].getBoundingClientRect();
      line.style.left = (drect.left - crect.left + drect.width / 2) + "px";
      line.style.top = (first.top - crect.top) + "px";
      line.style.height = (lastS.bottom - first.top) + "px";
      line.hidden = false;
      var tip = tipOf(hits[j]);
      if (tip) {
        fill(tip, hits[j]);
        tip.hidden = false;
        var left = drect.left - crect.left + drect.width / 2;
        var half = tip.offsetWidth / 2;
        if (left < half) left = half;
        if (left > crect.width - half) left = crect.width - half;
        tip.style.left = left + "px";
        tip.style.top = (drect.top - crect.top) + "px";
      }
      syncedMarks.push({ line: line, tip: tip });
    }
  }

  function asDot(ev) {
    var t = ev.target;
    return t && t.closest ? t.closest(".cdot") : null;
  }

  function chartOf(target) {
    return target && target.closest ? target.closest(".pchart") : null;
  }

  function nearestDot(chart, clientX) {
    var dots = chart.querySelectorAll(".cdot");
    var best = null;
    var bestDistance = Infinity;
    for (var i = 0; i < dots.length; i++) {
      var rect = dots[i].getBoundingClientRect();
      var distance = Math.abs(clientX - (rect.left + rect.width / 2));
      if (distance < bestDistance) {
        bestDistance = distance;
        best = dots[i];
      }
    }
    return best;
  }

  document.addEventListener("pointerdown", function (ev) {
    if (ev.button !== undefined && ev.button !== 0) return;
    var chart = chartOf(ev.target);
    if (!chart || !chart.hasAttribute("data-chart-scrub")) return;
    if (!ev.target || !ev.target.closest || !ev.target.closest("svg")) return;
    var dot = nearestDot(chart, ev.clientX);
    if (!dot) return;
    scrub = { chart: chart, pointerId: ev.pointerId, dot: dot, moved: false };
    show(dot, ev.clientX, ev.clientY);
  });
  document.addEventListener("pointermove", function (ev) {
    if (!scrub || ev.pointerId !== scrub.pointerId) return;
    var dot = nearestDot(scrub.chart, ev.clientX);
    if (!dot) return;
    scrub.moved = true;
    scrub.dot = dot;
    show(dot, ev.clientX, ev.clientY);
  });
  function endScrub(ev) {
    if (!scrub || ev.pointerId !== scrub.pointerId) return;
    if (ev.type !== "pointercancel") {
      // A drag pins where it ends. A plain tap toggles: it pins
      // a tip that is not pinned, and lets go of the one that
      // is. Pinning the unmoved tap matters: without it the tap
      // leaves a tip on screen that nothing tracks, and the
      // click-off dismissal, which only answers for the pinned
      // tip, can never close it.
      if (!scrub.moved && pinned === scrub.dot) {
        pinned = null;
        hide(scrub.dot);
      } else {
        if (pinned && pinned !== scrub.dot) hide(pinned);
        pinned = scrub.dot;
        show(scrub.dot, ev.clientX);
      }
      // The press ends in a click on the same chart; it belongs
      // to this gesture, not to the toggle rules, so it is
      // swallowed either way.
      suppressClickChart = scrub.chart;
      suppressClickUntil = Date.now() + 500;
    }
    scrub = null;
  }
  document.addEventListener("pointerup", endScrub);
  document.addEventListener("pointercancel", endScrub);

  // On a scrubbable chart the pointer anywhere over its plots (any
  // panel, any height) selects the nearest day; the points need not be
  // hit. Other charts (a donut) answer their own marks only.
  var hovered = null;
  function scrubbable(dot) {
    var chart = chartOf(dot);
    return !!(chart && chart.hasAttribute("data-chart-scrub"));
  }
  document.addEventListener("mousemove", function (ev) {
    if (scrub || pinned) return;
    var chart = chartOf(ev.target);
    var overPlot = chart && chart.hasAttribute("data-chart-scrub") && ev.target.closest && ev.target.closest("svg");
    if (!overPlot) {
      if (hovered) {
        hide(hovered);
        hovered = null;
      }
      return;
    }
    var dot = nearestDot(chart, ev.clientX);
    if (!dot) return;
    if (hovered && hovered !== dot) hide(hovered);
    hovered = dot;
    show(dot, undefined, ev.clientY);
  });
  document.addEventListener("mouseover", function (ev) {
    var dot = asDot(ev);
    if (dot && pinned !== dot && !scrubbable(dot)) show(dot, undefined, ev.clientY);
  });
  document.addEventListener("mouseout", function (ev) {
    var dot = asDot(ev);
    if (dot && pinned !== dot && !scrubbable(dot)) hide(dot);
  });
  document.addEventListener("focusin", function (ev) {
    var dot = asDot(ev);
    if (dot) show(dot);
  });
  document.addEventListener("focusout", function (ev) {
    var dot = asDot(ev);
    if (dot && pinned !== dot) hide(dot);
  });
  document.addEventListener("click", function (ev) {
    var clickChart = chartOf(ev.target);
    if (clickChart && clickChart === suppressClickChart && Date.now() <= suppressClickUntil) {
      suppressClickChart = null;
      return;
    }
    var dot = asDot(ev);
    if (!dot && hovered && chartOf(ev.target) === chartOf(hovered)) dot = hovered;
    if (dot) {
      if (pinned === dot) {
        pinned = null;
        hide(dot);
      } else {
        if (pinned) hide(pinned);
        pinned = dot;
        show(dot);
      }
    } else if (pinned) {
      hide(pinned);
      pinned = null;
    }
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && pinned) {
      hide(pinned);
      pinned = null;
    }
  });
})();

// --- Fragment pager -------------------------------------------
// Pager links carrying data-frag-url (pageNav.withFragments) swap only
// the enclosing [data-frag-root] element with the same element from the
// fragment endpoint, without reloading the page, and keep the address
// bar on the link's plain href. Without JS (or on any failure) the link
// loads its plain href.
(function () {
  if (!window.fetch || !window.DOMParser) return;
  var reqSeq = 0;
  document.addEventListener("click", function (ev) {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    var link = ev.target && ev.target.closest ? ev.target.closest("a[data-frag-url]") : null;
    if (!link) return;
    var root = link.closest("[data-frag-root]");
    if (!root || !root.id) return;
    ev.preventDefault();
    ev.stopPropagation();
    var seq = ++reqSeq;
    var href = link.getAttribute("href");
    root.setAttribute("aria-busy", "true");
    window.fetch(link.getAttribute("data-frag-url"), { credentials: "same-origin", headers: { "X-Requested-With": "fetch" } })
      .then(function (resp) {
        if (!resp.ok) throw new Error("status " + resp.status);
        return resp.text();
      })
      .then(function (html) {
        if (seq !== reqSeq || !root.isConnected) return;
        var doc = new window.DOMParser().parseFromString(html, "text/html");
        var next = doc.getElementById(root.id);
        if (!next) throw new Error("missing fragment root");
        root.parentNode.replaceChild(next, root);
        if (href && window.history && window.history.replaceState) {
          try { window.history.replaceState(window.history.state, "", href); } catch (e) { /* keep current URL */ }
        }
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: next, part: true } }));
        if (next.scrollIntoView && next.getBoundingClientRect().top < 0) next.scrollIntoView({ block: "start" });
      })
      .catch(function () {
        if (root.isConnected) root.removeAttribute("aria-busy");
        if (href) window.location.href = href;
      });
  }, true);

  // Forms carrying data-frag-submit inside a [data-frag-root] post
  // through fetch (on submit, or a moment after a field changes) and
  // swap the root with the same element from the page the post lands
  // on. Without JS the form posts and the page reloads.
  var formSeq = 0;
  var timers = new WeakMap();
  function sendForm(form) {
    var root = form.closest("[data-frag-root]");
    if (!root || !root.id) { form.submit(); return; }
    var seq = ++formSeq;
    root.setAttribute("aria-busy", "true");
    window.fetch(form.action, {
      method: "POST", credentials: "same-origin",
      headers: { "X-Requested-With": "fetch", "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams(new FormData(form)).toString()
    })
      .then(function (resp) {
        if (!resp.ok) throw new Error("status " + resp.status);
        return resp.text();
      })
      .then(function (html) {
        if (seq !== formSeq || !root.isConnected) return;
        var doc = new window.DOMParser().parseFromString(html, "text/html");
        var next = doc.getElementById(root.id);
        if (!next) throw new Error("missing fragment root");
        root.parentNode.replaceChild(next, root);
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: next, part: true } }));
      })
      .catch(function () {
        if (root.isConnected) root.removeAttribute("aria-busy");
        form.submit();
      });
  }
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    if (!form || !form.matches || !form.matches("form[data-frag-submit]")) return;
    ev.preventDefault();
    sendForm(form);
  });
  document.addEventListener("change", function (ev) {
    var form = ev.target && ev.target.form;
    if (!form || !form.matches("form[data-frag-submit]")) return;
    if (ev.target.checkValidity && !ev.target.checkValidity()) return;
    clearTimeout(timers.get(form));
    timers.set(form, setTimeout(function () { sendForm(form); }, 500));
  });
})();

// --- Price-history range switcher ------------------------------
// Range pills inside .history-body carry data-history-fragment pointing
// to /market/history-fragment. Clicking a pill swaps only the enclosing
// .history-body in place without reloading or navigating away (keeping
// the Item Details page on /items/type/... and Market on /market/...).
(function () {
  if (!window.fetch || !window.DOMParser) return;
  var reqSeq = 0;
  document.addEventListener("click", function (ev) {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    var link = ev.target && ev.target.closest ? ev.target.closest(".history-body .viz-ranges a[data-history-fragment]") : null;
    if (!link) return;
    var body = link.closest(".history-body");
    var fragURL = link.getAttribute("data-history-fragment");
    if (!body || !fragURL) return;
    ev.preventDefault();
    if (link.classList.contains("active")) return;
    var seq = ++reqSeq;
    var rangeKey = link.getAttribute("data-range") || "";
    var keepFocus = document.activeElement === link;
    body.setAttribute("aria-busy", "true");
    window.fetch(fragURL, { credentials: "same-origin", headers: { "X-Requested-With": "fetch" } })
      .then(function (resp) {
        if (!resp.ok) throw new Error("status " + resp.status);
        return resp.text();
      })
      .then(function (html) {
        if (seq !== reqSeq || !body.isConnected) return;
        var doc = new window.DOMParser().parseFromString(html, "text/html");
        var next = doc.querySelector(".history-body");
        if (!next) throw new Error("missing history-body");
        // Keep the existing hoisted visualization settings modal if already present.
        var dupModal = next.querySelector("#viz-settings-modal");
        if (dupModal && document.getElementById("viz-settings-modal") && !body.contains(document.getElementById("viz-settings-modal"))) {
          dupModal.parentNode.removeChild(dupModal);
        }
        body.parentNode.replaceChild(next, body);
        if (rangeKey && window.history && window.history.replaceState) {
          try {
            var nextURL = new URL(window.location.href);
            nextURL.searchParams.set("range", rangeKey);
            window.history.replaceState(window.history.state, "", nextURL.pathname + nextURL.search + nextURL.hash);
          } catch (e) { /* keep current URL */ }
        }
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", {
          detail: { root: next, part: true }
        }));
        if (keepFocus && rangeKey) {
          var activeLink = next.querySelector('.viz-ranges a[data-range="' + rangeKey + '"]');
          if (activeLink && activeLink.focus) activeLink.focus({ preventScroll: true });
        }
      })
      .catch(function () {
        if (body.isConnected) body.removeAttribute("aria-busy");
        window.location.href = link.getAttribute("href") || window.location.href;
      });
  });
})();

// Page-sync indicator: while this page still has data on the
// way (names, descriptions, price history it asked for), the
// top banner shows a small ember ring with the count. It polls
// a cache-only status endpoint, never the data itself, and
// hides the moment the page has everything. Polling never
// gives up while the page is still waiting: fast at first,
// then a slower steady cadence for as long as the status says
// pending, so the ring never sits spinning over a page nobody
// is checking on any more (a cold worker can take minutes to
// warm a first name; the page still fills itself in). A tab
// coming back to the front re-checks immediately. Background
// sync in general is not reported here.
(function () {
  var indicator = document.getElementById("page-sync-indicator");
  if (!indicator || !window.fetch) return;
  var label = indicator.querySelector("[data-page-sync-label]");
  // The poll in flight, if any. A swap stops it (the URL it asks
  // about belongs to the old page) and starts one for the new
  // page; the visibility handler below always wakes the current.
  var active = null;

  function unresolvedRegions() {
    return document.querySelectorAll(
      "[data-live-region][data-poll-state='pending'], [data-live-region][data-poll-state='loading']"
    ).length;
  }

  function show(pending) {
    indicator.hidden = false;
    if (label) {
      label.textContent = pending > 0
        ? "Loading page data · " + pending
        : "Loading page data…";
    }
  }

  function stopPageSync() {
    if (active) {
      active.stopped = true;
      if (active.timer !== null) window.clearTimeout(active.timer);
      active = null;
    }
  }

  function startPageSync() {
    stopPageSync();
    var job = {
      page: window.location.pathname + window.location.search,
      polls: 0,
      timer: null,
      stopped: false
    };
    active = job;
    function schedule() {
      if (job.stopped) return;
      // ~1.5s for the first couple of minutes, then a steady
      // ~5s while the page is still waiting.
      job.timer = window.setTimeout(poll, job.polls <= 80 ? 1500 : 5000);
    }
    function poll() {
      job.timer = null;
      if (job.stopped) return;
      job.polls += 1;
      window.fetch("/sync/page-status?page=" + encodeURIComponent(job.page), {
        credentials: "same-origin",
        headers: { "X-Requested-With": "XMLHttpRequest" }
      }).then(function (resp) {
        return resp.json();
      }).then(function (status) {
        var pending = status && typeof status.pending === "number" ? status.pending : 0;
        if (pending > 0 || unresolvedRegions() > 0) {
          show(pending);
          schedule();
        } else {
          indicator.hidden = true;
          if (active === job) active = null;
          job.stopped = true;
        }
      }).catch(function () {
        // A failed status poll is not news; the next one retries
        // at the same cadence.
        schedule();
      });
    }
    job.kick = function () {
      if (job.stopped) return;
      if (job.timer !== null) {
        window.clearTimeout(job.timer);
        job.timer = null;
      }
      poll();
    };
    schedule();
  }

  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState !== "visible" || !active) return;
    active.kick();
  });
  document.addEventListener("evesynapse:content-will-swap", stopPageSync);
  // A part of a page swapped in alone (a home card) keeps the page's
  // sync job: only a whole page restarts it.
  document.addEventListener("evesynapse:content-ready", function (ev) {
    if (ev.detail && ev.detail.part) return;
    startPageSync();
  });
  startPageSync();
})();

// A button carrying data-open-modal="<id>" opens that dialog through
// EveSynapseModal: the create forms (a new doctrine, policy or
// community) wait behind one. Shell code: bound once, looked up at the
// time, so swapped-in pages need nothing.
(function () {
  "use strict";
  document.addEventListener("click", function (ev) {
    var b = ev.target && ev.target.closest ? ev.target.closest("[data-open-modal]") : null;
    if (!b || !window.EveSynapseModal) return;
    var el = document.getElementById(b.getAttribute("data-open-modal"));
    if (!el) return;
    ev.preventDefault();
    window.EveSynapseModal.open(el);
  });
})();

// A console directory marked data-keep-scroll holds its own scroll
// position (the pane scrolls inside the page, not the page itself)
// across same-page swaps and full loads. The saved value is keyed by
// pathname, so returning to the page puts the reader back where they
// were. Bound once: the box is looked up at the time.
(function () {
  "use strict";
  function boxes() {
    return document.querySelectorAll("[data-keep-scroll]");
  }
  function key(box) {
    // A new search term is a new result set: start the directory at the
    // top rather than restoring where the previous term was read.
    var params = window.URLSearchParams ? new window.URLSearchParams(window.location.search) : null;
    var q = params ? (params.get("q") || "") : "";
    var re = params && params.get("re") === "1" ? "1" : "";
    return "evesynapse-scroll:" + box.getAttribute("data-keep-scroll") + ":" +
      window.location.pathname + "?q=" + q + "&re=" + re;
  }
  function save() {
    boxes().forEach(function (box) {
      try { window.sessionStorage.setItem(key(box), String(box.scrollTop)); } catch (e) { /* private mode */ }
    });
  }
  function restore() {
    boxes().forEach(function (box) {
      try {
        var v = window.sessionStorage.getItem(key(box));
        if (v !== null) box.scrollTop = parseInt(v, 10) || 0;
      } catch (e) { /* private mode */ }
    });
  }
  document.addEventListener("evesynapse:content-will-swap", save);
  document.addEventListener("evesynapse:content-ready", function (ev) {
    if (ev.detail && ev.detail.part) return; // a card swapped in, not the page
    restore();
  });
  window.addEventListener("pagehide", save);
  restore();
})();

// The menu section the reader is in, kept for the server
// (ui_navstate.go): a page listed under two sections, such as
// Doctrines under Corporation and Fleets, opens in the one the
// reader came from. The sidebar carries the section the server
// rendered, and swap.js updates it with each page it paints.
(function () {
  "use strict";
  function rememberSection() {
    var side = document.querySelector(".sidenav");
    var section = side ? side.getAttribute("data-section") || "" : "";
    if (!/^[a-z]{1,32}$/.test(section)) return;
    document.cookie = "evesynapse-section=" + section + "; path=/; max-age=86400; samesite=lax" +
      (window.location.protocol === "https:" ? "; secure" : "");
  }
  rememberSection();
  document.addEventListener("evesynapse:content-ready", rememberSection);
  // A link chosen in a section's own menu (the sidebar, or a section
  // screen of the phone menu) opens its page in that section, even
  // when the same page is listed under the section the reader was in.
  // Capture phase, so the cookie is set before swap.js fetches.
  document.addEventListener("click", function (ev) {
    var a = ev.target && ev.target.closest ? ev.target.closest("a[href]") : null;
    if (!a) return;
    var home = a.closest('.sidenav details.branch[data-nav-category], .phone-sheet-pane[data-pane]');
    if (!home) return;
    var section = home.getAttribute("data-nav-category") || home.getAttribute("data-pane") || "";
    if (!/^[a-z]{1,32}$/.test(section) || section === "root" || section === "pilots" || section === "settings") return;
    document.cookie = "evesynapse-section=" + section + "; path=/; max-age=86400; samesite=lax" +
      (window.location.protocol === "https:" ? "; secure" : "");
  }, true);
})();

// Navigation state: the wide sidebar can be expanded, collapsed
// to an icon rail, or hidden entirely; the choice persists in
// local storage. On small screens the same sidebar is an
// off-canvas drawer driven by the checkbox in the page markup,
// so it still opens and closes with scripts disabled.
(function () {
  "use strict";
  var root = document.documentElement;
  var sidebar = document.getElementById("site-nav");
  var drawerToggle = document.getElementById("nav-drawer-toggle");
  var hamburger = document.querySelector(".nav-hamburger");
  var collapseButton = document.getElementById("nav-collapse");
  var hideButton = document.getElementById("nav-hide");
  var reopenButton = document.getElementById("nav-reopen");
  var drawerClose = document.querySelector(".nav-drawer-close");
  var expandAllButton = document.getElementById("nav-expand-all");
  var categoryBranches = sidebar ? sidebar.querySelectorAll(".sidenav details.branch") : [];
  // The Settings branch in the sidebar footer is not a category:
  // it stays out of the expand-all set, but its flyout opens and
  // closes with the same rail hover treatment as the categories'.
  var settingsBranch = sidebar ? sidebar.querySelector(".sidebar-account-footer details.branch") : null;
  var drawerQuery = window.matchMedia ? window.matchMedia("(max-width: 860px)") : { matches: false };
  var storageKey = "evesynapse-nav";

  function currentState() {
    return root.getAttribute("data-nav") || "expanded";
  }
  function storeState(state) {
    try {
      window.localStorage.setItem(storageKey, state);
    } catch (e) { /* private mode: this page still works */ }
    // Also in a cookie, so the server renders the saved layout on
    // the next page load and it never paints the default first (see
    // ui_navstate.go). Without storage, a cookie alone still keeps it.
    document.cookie = storageKey + "=" + state + "; path=/; max-age=31536000; samesite=lax" +
      (window.location.protocol === "https:" ? "; secure" : "");
  }
  function allCategoriesOpen() {
    if (!categoryBranches.length) {
      return false;
    }
    for (var i = 0; i < categoryBranches.length; i++) {
      if (!categoryBranches[i].open) {
        return false;
      }
    }
    return true;
  }
  function syncExpandAllButton() {
    if (!expandAllButton) {
      return;
    }
    var allOpen = allCategoriesOpen();
    expandAllButton.setAttribute("aria-expanded", allOpen ? "true" : "false");
    expandAllButton.setAttribute("aria-label", allOpen ? "Collapse all navigation categories" : "Expand all navigation categories");
    expandAllButton.setAttribute("title", allOpen ? "Collapse all navigation categories" : "Expand all navigation categories");
  }
  // The category of the page being shown stays open while the menu
  // shows its labels.
  function openActiveCategory() {
    var active = sidebar ? sidebar.querySelector(".sidenav details.branch.active") : null;
    if (active) active.open = true;
  }
  function closeCategoryBranches(except) {
    for (var i = 0; i < categoryBranches.length; i++) {
      if (categoryBranches[i] !== except) {
        categoryBranches[i].open = false;
      }
    }
    if (settingsBranch && settingsBranch !== except) {
      settingsBranch.open = false;
    }
  }
  function railActive() {
    return currentState() === "rail" && !drawerQuery.matches;
  }
  function syncNavigationControls() {
    var drawerOpen = !!(drawerToggle && drawerToggle.checked && drawerQuery.matches);
    if (hamburger) {
      hamburger.setAttribute("aria-expanded", drawerOpen ? "true" : "false");
    }
    if (reopenButton) {
      reopenButton.setAttribute("aria-expanded", currentState() === "hidden" ? "false" : "true");
    }
    if (collapseButton) {
      var rail = currentState() === "rail";
      collapseButton.setAttribute("aria-label", rail ? "Expand navigation" : "Collapse navigation");
      collapseButton.setAttribute("title", rail ? "Expand navigation" : "Collapse navigation");
    }
    syncExpandAllButton();
  }
  function applyNavigationState(state) {
    if (state === "rail") {
      // Arrive in the rail clean: categories opened in the
      // wide sidebar keep their <details open> state across
      // the switch, and each one would paint its own tall
      // flyout in the rail column, a merged stack under a
      // row of lit-up icons. Fold them all; from here the
      // rail opens one flyout at a time.
      closeCategoryBranches(null);
    }
    if (state === "expanded") {
      root.removeAttribute("data-nav");
      openActiveCategory();
    } else {
      root.setAttribute("data-nav", state);
    }
    storeState(state);
    syncNavigationControls();
  }
  function closeDrawer(returnFocus) {
    if (drawerToggle && drawerToggle.checked) {
      drawerToggle.checked = false;
      drawerToggle.dispatchEvent(new Event("change", { bubbles: true }));
    }
    if (returnFocus && hamburger) {
      hamburger.focus();
    }
  }
  if (expandAllButton) {
    expandAllButton.addEventListener("click", function () {
      var shouldOpen = !allCategoriesOpen();
      for (var i = 0; i < categoryBranches.length; i++) {
        categoryBranches[i].open = shouldOpen;
      }
      syncExpandAllButton();
    });
  }
  for (var categoryIndex = 0; categoryIndex < categoryBranches.length; categoryIndex++) {
    categoryBranches[categoryIndex].addEventListener("toggle", function (event) {
      // In the rail one flyout at a time: opening a category
      // folds whichever flyout is already out. The wide and
      // drawer presentations keep their many-open behavior.
      if (event.target.open && railActive()) {
        closeCategoryBranches(event.target);
      }
      syncExpandAllButton();
    });
  }
  // In the rail the flyouts also follow the pointer: hovering a
  // category brings its flyout up, and the flyout folds when the
  // pointer leaves, no waiting for a click somewhere else.
  // Click keeps working too (touch, and the plain toggle); the
  // one adjustment is that a pointer click on a flyout the
  // pointer itself opened does not toggle it shut under the
  // cursor, in the rail, leaving is what closes it. Keyboard
  // activation (a click with detail 0) keeps the native toggle
  // in both directions, and Escape still folds a branch (the
  // handler near the top of this file). The wide sidebar and
  // the drawer never see any of this: every handler checks
  // railActive() first, so their menus open and stay by click
  // exactly as before.
  var railHoverCloseMs = 150; // crossing the rail→flyout gap must not flicker the flyout shut
  function cancelRailHoverClose(branch) {
    if (branch._railHoverTimer) {
      window.clearTimeout(branch._railHoverTimer);
      branch._railHoverTimer = null;
    }
  }
  function scheduleRailHoverClose(branch) {
    cancelRailHoverClose(branch);
    branch._railHoverTimer = window.setTimeout(function () {
      branch._railHoverTimer = null;
      if (!railActive() || !branch.open) {
        return;
      }
      // A keyboard user working the flyout's links keeps it:
      // focus inside is not the pointer leaving. (Focus resting
      // on the summary itself is the pointer's own click path,
      // so the summary does not hold the flyout open.)
      var summary = branch.querySelector("summary");
      if (document.activeElement && summary && branch.contains(document.activeElement) &&
          document.activeElement !== summary) {
        return;
      }
      branch.open = false;
      syncExpandAllButton();
    }, railHoverCloseMs);
  }
  var hoverBranches = Array.prototype.slice.call(categoryBranches);
  if (settingsBranch) {
    hoverBranches.push(settingsBranch);
  }
  for (var hoverIndex = 0; hoverIndex < hoverBranches.length; hoverIndex++) {
    (function (branch) {
      branch.addEventListener("mouseenter", function () {
        if (!railActive()) {
          return;
        }
        cancelRailHoverClose(branch);
        if (!branch.open) {
          closeCategoryBranches(branch);
          branch.open = true;
        }
      });
      branch.addEventListener("mouseleave", function () {
        if (!railActive()) {
          return;
        }
        scheduleRailHoverClose(branch);
      });
      branch.addEventListener("click", function (e) {
        if (!railActive() || e.detail === 0 || !branch.open) {
          return;
        }
        var summary = branch.querySelector("summary");
        if (summary && (e.target === summary || summary.contains(e.target))) {
          e.preventDefault();
        }
      });
    })(hoverBranches[hoverIndex]);
  }
  // The Settings menu opens at the foot of the wide sidebar: bring
  // its links into view as it opens. (The rail's flyout grows
  // upward on its own.)
  if (settingsBranch) {
    settingsBranch.addEventListener("toggle", function () {
      var menu = settingsBranch.querySelector(".menu");
      if (settingsBranch.open && !railActive() && menu && menu.scrollIntoView) {
        menu.scrollIntoView({ block: "nearest" });
      }
    });
  }
  if (collapseButton) {
    collapseButton.addEventListener("click", function () {
      applyNavigationState(currentState() === "rail" ? "expanded" : "rail");
    });
  }
  if (hideButton) {
    hideButton.addEventListener("click", function () {
      applyNavigationState("hidden");
    });
  }
  if (reopenButton) {
    reopenButton.addEventListener("click", function () {
      applyNavigationState("expanded");
      reopenButton.setAttribute("aria-expanded", "true");
    });
  }
  if (drawerToggle) {
    drawerToggle.addEventListener("change", syncNavigationControls);
  }
  if (hamburger) {
    hamburger.addEventListener("keydown", function (e) {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        hamburger.click();
      }
    });
  }
  if (drawerClose) {
    drawerClose.addEventListener("keydown", function (e) {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        drawerClose.click();
      }
    });
  }
  if (sidebar) {
    sidebar.addEventListener("click", function (e) {
      if (!drawerQuery.matches || !drawerToggle || !drawerToggle.checked) {
        return;
      }
      var link = e.target && e.target.closest ? e.target.closest("a") : null;
      if (link) {
        closeDrawer(false);
      }
    });
  }
  document.addEventListener("click", function (e) {
    // Rail flyouts dismiss on an outside click, like the
    // drawer does; a click inside the open category (its
    // summary, its menu) is the category's own business.
    if (!railActive() || !sidebar) {
      return;
    }
    var openBranch = sidebar.querySelector(".sidenav details.branch[open]");
    if (!openBranch) return;
    // A link chosen in the flyout closes it at once: the page swap
    // that follows paints the new content over anything still out,
    // which left the flyout half covered behind the panel.
    var link = e.target.closest && e.target.closest(".menu a");
    if (!openBranch.contains(e.target) || (link && openBranch.contains(link))) {
      closeCategoryBranches(null);
    }
  });
  // However a page swap starts (a link, Back, a shortcut), no rail
  // flyout stays out over the incoming page.
  document.addEventListener("evesynapse:content-will-swap", function () {
    if (railActive()) closeCategoryBranches(null);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape" && drawerQuery.matches) {
      closeDrawer(true);
    }
  });
  function handleDrawerBreakpoint(event) {
    // Entering small screens always starts with the drawer
    // closed; leaving them must not leave it hanging open either.
    closeDrawer(false);
    if (railActive()) {
      closeCategoryBranches(null);
    } else {
      openActiveCategory();
    }
    syncNavigationControls();
  }
  if (drawerQuery.addEventListener) {
    drawerQuery.addEventListener("change", handleDrawerBreakpoint);
  } else if (drawerQuery.addListener) {
    drawerQuery.addListener(handleDrawerBreakpoint);
  }
  // The drawer starts closed on small screens, period: a
  // restored or stale checkbox state must not pop it open.
  if (drawerQuery.matches) {
    closeDrawer(false);
  }
  // A page that loads straight into the rail (the saved choice
  // the head script applied, a restored page) starts with
  // every category folded too, no flyout stack waiting under
  // the icons.
  if (railActive()) {
    closeCategoryBranches(null);
  } else {
    openActiveCategory();
  }
  syncNavigationControls();
  // Enable width/visibility transitions only after the
  // state the head script restored has had frames to land:
  // user toggles glide, but a refresh or navigation into a
  // saved rail/hidden state opens already settled.
  function enableNavMotion() {
    root.classList.add("nav-motion-ready");
  }
  if (window.requestAnimationFrame) {
    window.requestAnimationFrame(function () {
      window.requestAnimationFrame(enableNavMotion);
    });
  } else {
    window.setTimeout(enableNavMotion, 0);
  }
})();

// --- Quick jump (Ctrl+K) --------------------------------------
// A keyboard-first palette over the same pool the banner search
// serves (/search.json): your characters, items, corporations,
// alliances and known pilots, each jumping to the page it links
// to everywhere else. The app's own pages ride along as a static
// group, so the palette is useful before a single letter is
// typed. Everything renders from text nodes; nothing here makes
// a request the banner search wouldn't.
(function () {
  "use strict";
  var overlay = document.getElementById("quickjump");
  var input = document.getElementById("quickjump-q");
  var list = document.getElementById("quickjump-results");
  var openBtn = document.getElementById("quickjump-open");
  if (!overlay || !input || !list || !window.fetch) return;

  // The palette's page group: every destination the sidebar
  // offers, in sidebar order. A test pins this list against
  // base.html's nav, so a new page joins both or neither.
  var quickJumpPages = [
    { name: "Home", url: "/" },
    { name: "Map", url: "/map/" },
    { name: "Overview", url: "/character/" },
    { name: "Characters", url: "/characters/" },
    { name: "Skill Plans", url: "/skills/plans" },
    { name: "Skill Templates", url: "/skills/templates" },
    { name: "Skill Check", url: "/skills/check" },
    { name: "Ship Workbench", url: "/fittings/" },
    { name: "My Loadouts", url: "/fittings/saved/" },
    { name: "Public Loadouts Browser", url: "/fittings/public/" },
    { name: "Killmails", url: "/killmails/" },
    { name: "Mail", url: "/mail/" },
    { name: "Calendar", url: "/calendar/" },
    { name: "Contacts", url: "/contacts/" },
    { name: "Assets", url: "/assets/" },
    { name: "Profit", url: "/profit/" },
    { name: "Blueprints", url: "/industry/" },
    { name: "My Jobs", url: "/industry/jobs/" },
    { name: "Mining Ledger", url: "/industry/mining/" },
    { name: "Build Planner", url: "/planner/" },
  { name: "Stock Watch", url: "/industry/stock-watch/" },
  { name: "Pipelines", url: "/industry/pipelines/" },
  { name: "Hangars", url: "/industry/hangars/" },
  { name: "Materials", url: "/industry/pipelines/materials/" },
  { name: "Gas", url: "/industry/pipelines/gas/" },
  { name: "Blueprints", url: "/industry/blueprints/" },
  { name: "Reprocessing Settings", url: "/industry/reprocessing/" },
  { name: "Unrefined Reactions", url: "/industry/unrefined-reactions/" },
    { name: "Reaction Screener", url: "/industry/reactions/" },
    { name: "Reaction Planner", url: "/industry/reactions/plan/" },
    { name: "My Structures", url: "/industry/structures/" },
    { name: "My Colonies", url: "/planets/" },
    { name: "PI Planner", url: "/industry/pi/" },
    { name: "Market", url: "/market/" },
    { name: "Contract Search", url: "/contracts/search/" },
    { name: "LP Store", url: "/market/lp/" },
    { name: "Market Trends", url: "/market/trends/" },
    { name: "Sector HMAP", url: "/market/heatmap/" },
    { name: "Market Baskets", url: "/market/baskets/" },
    { name: "Trade Ideas", url: "/market/ideas/" },
    { name: "Spread Scanner", url: "/market/scanner/" },
    { name: "Trade Finder", url: "/market/tradefinder/" },
    { name: "Restock Planner", url: "/market/restock/" },
    { name: "Market Maintenance", url: "/market/maintenance/" },
    { name: "Repro Watcher", url: "/market/repro-watcher/" },
    { name: "Top Stations", url: "/market/leaderboard/" },
    { name: "My Orders", url: "/orders/" },
    { name: "My Contracts", url: "/contracts/" },
    { name: "Item Browser", url: "/items/" },
    { name: "Appraisal", url: "/market/appraise/" },
    { name: "Wallet", url: "/wallet/" },
    { name: "Corporation Overview", url: "/corporations/" },
    { name: "Corporation Members", url: "/corporations/members/" },
    { name: "Corporation Wallets", url: "/corporations/wallets/" },
    { name: "Corporation Orders", url: "/corporations/orders/" },
    { name: "Corporation Contracts", url: "/corporations/contracts/" },
    { name: "Corporation Assets", url: "/corporations/assets/" },
    { name: "Corporation Structures", url: "/corporations/structures/" },
    { name: "Corporation Killmails", url: "/corporations/killmails/" },
    { name: "Doctrines", url: "/doctrines/" },
    { name: "Corporate Loadouts", url: "/doctrines/fits/" },
    { name: "Ship Replacement (SRP)", url: "/srp/" },
    { name: "Discord Server", url: "/discord/servers" },
    { name: "Groups", url: "/groups/" },
    { name: "Corporation Settings", url: "/corporations/settings/" },
    { name: "Corporation Asset Settings", url: "/corporations/asset-settings/" },
    { name: "Fleets", url: "/fleets/" },
    { name: "Fleet History", url: "/fleets/history/" },
    { name: "Fleet Leaderboards", url: "/fleets/leaderboard/" },
    { name: "Communities", url: "/fleets/communities/" },
    { name: "Killboard", url: "/intel/kills/" },
    { name: "Leaderboards", url: "/intel/kills/top/" },
    { name: "Battle Reports", url: "/intel/battles/" },
    { name: "D-Scan Parser", url: "/intel/scan/" },
    { name: "Intel Channels", url: "/intel/channels/" },
    { name: "Intel Workbench", url: "/intel/workbench/" },
    { name: "Intel Feed", url: "/intel/feed/" },
    { name: "Wars", url: "/intel/wars/" },
    { name: "Incursions", url: "/intel/incursions/" },
    { name: "Faction Warfare", url: "/intel/fw/" },
    { name: "Sovereignty", url: "/intel/sov/" },
    { name: "Admin", url: "/admin/" },
    { name: "Admin Usage", url: "/admin/usage/" },
    { name: "Admin System", url: "/admin/system/" },
    { name: "ESI & Worker", url: "/admin/esi/" },
    { name: "Sync", url: "/admin/sync/" },
    { name: "Admin Accounts", url: "/admin/accounts/" },
    { name: "Notices", url: "/admin/notices/" },
    { name: "Audit Log", url: "/admin/audit/" }
  ];

  // The Admin pages are for administrators: the sidebar's Admin menu
  // is only there for one (base.html), and the palette offers them on
  // the same terms. The server refuses the pages to anyone else.
  var adminOnlyPages = {};
  for (var ai = 0; ai < quickJumpPages.length; ai++) {
    if (quickJumpPages[ai].url.indexOf("/admin/") === 0) adminOnlyPages[quickJumpPages[ai].url] = true;
  }
  var isAdmin = !!document.querySelector(".sidenav-utility");

  // Result groups, in display order; server hits carry these
  // kinds already, pages are matched locally.
  var quickJumpGroups = [
    ["page", "Pages"],
    ["character", "Characters"],
    ["item", "Items"],
    ["system", "Systems"],
    ["region", "Regions"],
    ["corporation", "Corporations"],
    ["alliance", "Alliances"],
    ["pilot", "Pilots"]
  ];

  function jumpURL(hit) {
    switch (hit.kind) {
      case "page": return hit.url;
      case "character": return "/character/?character=" + encodeURIComponent(hit.id);
      case "pilot": return "/pilot/?character=" + encodeURIComponent(hit.id);
      case "corporation": return "/corporation/?corporation=" + encodeURIComponent(hit.id);
      case "alliance": return "/alliance/?alliance=" + encodeURIComponent(hit.id);
      case "system": return "/system/?system=" + encodeURIComponent(hit.id);
      case "region": return "/region/?region=" + encodeURIComponent(hit.id);
      case "all": return hit.url;
      default: return "/market/?type=" + encodeURIComponent(hit.id);
    }
  }

  var entries = [];   // flat, selectable rows in display order
  var selected = -1;
  var timer = null;
  var querySerial = 0;
  var retryTimer = null;
  var retries = 0;
  var typed = ""; // the query as typed, for the search and the results page

  function isOpen() { return !overlay.hidden; }

  function paint(groups) {
    list.innerHTML = "";
    entries = [];
    selected = -1;
    for (var g = 0; g < groups.length; g++) {
      var hits = groups[g].hits;
      if (!hits.length) continue;
      var head = document.createElement("li");
      head.className = "qj-group";
      head.setAttribute("role", "presentation");
      head.textContent = groups[g].label;
      list.appendChild(head);
      for (var i = 0; i < hits.length; i++) {
        (function (hit) {
          var li = document.createElement("li");
          li.setAttribute("role", "option");
          li.id = "quickjump-result-" + entries.length;
          var name = document.createElement("span");
          name.textContent = hit.name;
          li.appendChild(name);
          if (hit.label) {
            var lab = document.createElement("span");
            lab.className = "qj-label";
            if (window.EveSynapseHitLabel) window.EveSynapseHitLabel(lab, hit);
            else lab.textContent = hit.label;
            li.appendChild(lab);
          }
          if (hit.kind === "pilot-pending") {
            li.className = "qj-pending";
            li.setAttribute("aria-disabled", "true");
            list.appendChild(li);
            return;
          }
          var idx = entries.length;
          entries.push({ url: jumpURL(hit), el: li });
          li.addEventListener("mousedown", function (ev) {
            ev.preventDefault();
            go(idx);
          });
          li.addEventListener("mousemove", function () { select(idx); });
          list.appendChild(li);
        })(hits[i]);
      }
    }
    if (entries.length) select(0);
  }

  function select(idx) {
    if (idx === selected) return;
    if (entries[selected]) entries[selected].el.classList.remove("sel");
    selected = idx;
    if (entries[selected]) {
      entries[selected].el.classList.add("sel");
      input.setAttribute("aria-activedescendant", entries[selected].el.id);
      if (entries[selected].el.scrollIntoView) {
        entries[selected].el.scrollIntoView({ block: "nearest" });
      }
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  }

  function go(idx) {
    var entry = entries[idx];
    if (!entry) return;
    closePalette();
    window.location.href = entry.url;
  }

  function pageHits(q) {
    var out = [];
    for (var i = 0; i < quickJumpPages.length; i++) {
      if (adminOnlyPages[quickJumpPages[i].url] && !isAdmin) continue;
      if (!q || quickJumpPages[i].name.toLowerCase().indexOf(q) !== -1) {
        out.push({
          kind: "page", name: quickJumpPages[i].name,
          url: quickJumpPages[i].url, label: quickJumpPages[i].url
        });
      }
    }
    return out;
  }

  function render(hits, q) {
    var groups = [{ label: "Pages", hits: pageHits(q) }];
    var byKind = {};
    for (var i = 0; i < hits.length; i++) {
      (byKind[hits[i].kind] = byKind[hits[i].kind] || []).push(hits[i]);
    }
    for (var g = 1; g < quickJumpGroups.length; g++) {
      var kind = quickJumpGroups[g][0];
      var rows = byKind[kind] || [];
      if (kind === "pilot" && byKind["pilot-pending"]) {
        rows = rows.concat(byKind["pilot-pending"]);
      }
      groups.push({ label: quickJumpGroups[g][1], hits: rows });
    }
    // Last, the results page: every kind of match, with filters.
    if (q.length >= 2) {
      groups.push({ label: "Everything", hits: [{
        kind: "all", name: "All results for “" + typed + "”",
        url: "/search/?q=" + encodeURIComponent(typed)
      }] });
    }
    paint(groups);
  }

  function ask(q, again) {
    var serial = ++querySerial;
    if (retryTimer) window.clearTimeout(retryTimer);
    retryTimer = null;
    if (!again) {
      retries = 0;
      render([], q); // page matches land instantly
    }
    if (q.length < 2) return;
    window.fetch("/search.json?q=" + encodeURIComponent(typed), {
      cache: "no-store",
      headers: { "Accept": "application/json" }
    }).then(function (resp) {
      return resp.ok ? resp.json() : [];
    }).then(function (rows) {
      if (serial !== querySerial) return; // typed past this answer
      rows = Array.isArray(rows) ? rows : [];
      render(rows, q);
      // A pilot name being looked up: ask again shortly, as the
      // banner search does, until it lands or the palette moves on.
      var pending = rows.some(function (r) { return r.kind === "pilot-pending"; });
      if (pending && retries < 14) {
        retries++;
        retryTimer = window.setTimeout(function () { ask(q, true); }, retries <= 6 ? 700 : 2500);
      }
    }).catch(function () { /* page matches already stand */ });
  }

  // The palette is one of the shared modals (EveSynapseModal):
  // the backdrop, Escape-from-anywhere and the focus hand-back are
  // the shared ones; paletteClosed is what the palette adds.
  function openPalette() {
    if (isOpen()) return;
    document.body.classList.add("quickjump-open");
    input.value = "";
    typed = "";
    ask("");
    window.EveSynapseModal.open(overlay, { focus: false, onClose: paletteClosed });
    input.focus();
    input.select();
  }

  function paletteClosed() {
    document.body.classList.remove("quickjump-open");
    querySerial++; // an answer in flight no longer matters
    if (timer) window.clearTimeout(timer);
    timer = null;
    if (retryTimer) window.clearTimeout(retryTimer);
    retryTimer = null;
  }

  function closePalette() {
    if (!isOpen()) return;
    window.EveSynapseModal.close(overlay);
  }

  if (openBtn) {
    openBtn.addEventListener("click", function () {
      if (isOpen()) closePalette(); else openPalette();
    });
  }

  // Ctrl+K / Cmd+K from anywhere, including inside a form
  // field, which is the point, opens or closes the palette.
  // Plain typing never does; the modifiers are the trigger.
  document.addEventListener("keydown", function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && !ev.altKey &&
        (ev.key === "k" || ev.key === "K")) {
      ev.preventDefault();
      if (isOpen()) closePalette(); else openPalette();
    }
  });

  input.addEventListener("input", function () {
    typed = input.value.trim();
    var q = typed.toLowerCase();
    if (timer) window.clearTimeout(timer);
    // Asked once typing pauses, not on every key.
    timer = window.setTimeout(function () { ask(q); }, 250);
  });

  input.addEventListener("keydown", function (ev) {
    if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
      ev.preventDefault();
      if (!entries.length) return;
      var delta = ev.key === "ArrowDown" ? 1 : -1;
      select((selected + delta + entries.length) % entries.length);
    } else if (ev.key === "Enter") {
      if (selected >= 0) {
        ev.preventDefault();
        go(selected);
      }
    } else if (ev.key === "Escape") {
      ev.preventDefault();
      ev.stopPropagation();
      closePalette();
    }
  });

})();


// Character selector dropdown with search/filter.
(function() {
  // Live selectors: the outside-click handler below is bound once
  // and walks these, so swaps never pile handlers. Detached roots
  // prune themselves on the next click or swap.
  var liveSelectors = [];
  var outsideBound = false;
  function pruneSelectors() {
    liveSelectors = liveSelectors.filter(function (s) {
      return document.contains(s.root);
    });
  }
  function armOutsideClick() {
    if (outsideBound) return;
    outsideBound = true;
    document.addEventListener('click', function (e) {
      pruneSelectors();
      liveSelectors.forEach(function (s) {
        if (!s.root.contains(e.target)) {
          s.dropdown.hidden = true;
          // Restore active name if input was cleared.
          if (!s.input.value && s.active) s.input.value = s.active.getAttribute('data-name') || '';
        }
      });
    });
  }
  function initCharselector(root) {
    var input = root.querySelector('.charselector-input');
    var dropdown = root.querySelector('.charselector-dropdown');
    if (!input || !dropdown) return;
    if (root.getAttribute('data-charselector-live') === '1') return;
    root.setAttribute('data-charselector-live', '1');
    var options = Array.prototype.slice.call(root.querySelectorAll('.charselector-option'));

    // Show active character name in the input initially.
    var active = root.querySelector('.charselector-option.active');
    if (active) input.value = active.getAttribute('data-name') || '';

    function filter() {
      var q = input.value.toLowerCase().trim();
      options.forEach(function(opt) {
        var name = (opt.getAttribute('data-name') || '').toLowerCase();
        var tags = (opt.getAttribute('data-tags') || '').toLowerCase();
        var match = !q || name.indexOf(q) !== -1 || tags.indexOf(q) !== -1;
        opt.hidden = !match;
      });
    }

    input.addEventListener('focus', function() {
      input.value = '';
      filter();
      dropdown.hidden = false;
    });
    input.addEventListener('input', function() {
      filter();
      dropdown.hidden = false;
    });
    // Keyboard: ArrowDown moves from the box into the list, the arrows
    // move between the options still showing, Escape closes the list
    // from the box and returns to the box from an option.
    function shown() {
      return options.filter(function (opt) { return !opt.hidden; });
    }
    input.addEventListener('keydown', function(e) {
      if (e.key === 'Escape') {
        dropdown.hidden = true;
        input.blur();
      } else if (e.key === 'ArrowDown') {
        var list = shown();
        if (list.length) {
          e.preventDefault();
          dropdown.hidden = false;
          list[0].focus();
        }
      }
    });
    dropdown.addEventListener('keydown', function(e) {
      var list = shown();
      var at = list.indexOf(document.activeElement);
      if (at < 0) return;
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        var next = at + (e.key === 'ArrowDown' ? 1 : -1);
        if (next < 0) input.focus();
        else list[Math.min(next, list.length - 1)].focus();
      } else if (e.key === 'Escape') {
        e.preventDefault();
        input.focus();
      }
    });
    // Field mode (data-charselector-field): an option is a button that
    // fills the hidden value field of the page's form instead of
    // navigating; the field announces the change, so a field marked
    // data-autosubmit submits its form.
    var field = root.hasAttribute('data-charselector-field') ? root.querySelector('[data-charselector-value]') : null;
    if (field) {
      options.forEach(function (opt) {
        opt.addEventListener('click', function () {
          field.value = opt.getAttribute('data-value') || '';
          options.forEach(function (o) { o.classList.toggle('active', o === opt); });
          active = opt;
          entry.active = opt;
          input.value = opt.getAttribute('data-name') || '';
          dropdown.hidden = true;
          field.dispatchEvent(new Event('change', { bubbles: true }));
        });
      });
    }
    var entry = { root: root, input: input, dropdown: dropdown, active: active };
    liveSelectors.push(entry);
    armOutsideClick();
  }
  function initCharselectors(scope) {
    var roots = scope.querySelectorAll('[data-charselector]');
    for (var i = 0; i < roots.length; i++) initCharselector(roots[i]);
  }
  window.EveSynapseContent.onReady(initCharselectors);
  document.addEventListener('evesynapse:content-will-swap', pruneSelectors);
  initCharselectors(document);

  // --- Select lists -------------------------------------------
  // A single-choice <select> opens the selector's styled list instead
  // of the browser's own popup, on every page and in markup scripts
  // build: one delegated handler, nothing to wire per page. The select
  // stays the control: its box, its value, its label and its form
  // field are untouched, a pick sets it and fires input and change,
  // and a script that sets its value needs nothing more. The list is
  // built fresh from the options on each open and lives in the top
  // layer beside the select, so a window around it stays open and its
  // overflow cannot clip it. A list of eight or more choices gets a
  // box to type in that filters them. Touch screens keep the system
  // picker, and so does a select marked data-native. Without
  // JavaScript the select is the browser's own, as before.
  var SELECT_SEARCH_FROM = 8;
  var finePointer = window.matchMedia ? window.matchMedia('(pointer: fine)') : null;
  var openList = null;
  var listSeq = 0;
  var lastClosed = { select: null, at: 0 };
  function listable(sel) {
    return sel && sel.tagName === 'SELECT' && !sel.multiple && !(sel.size > 1) && !sel.disabled &&
      !sel.hasAttribute('data-native') && typeof HTMLElement.prototype.showPopover === 'function' &&
      (!finePointer || finePointer.matches);
  }
  function selectLabel(sel) {
    var own = sel.getAttribute('aria-label');
    if (own) return own;
    var lab = sel.labels && sel.labels[0];
    if (!lab) return '';
    // A label around its select: its own words, not the choices.
    var copy = lab.cloneNode(true);
    Array.prototype.forEach.call(copy.querySelectorAll('select'), function (s) { s.remove(); });
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  }
  function buildList(sel) {
    var list = document.createElement('div');
    list.className = 'charselector-dropdown selectlist';
    list.id = 'selectlist-' + (++listSeq);
    list.setAttribute('popover', 'auto');
    list.setAttribute('role', 'listbox');
    var label = selectLabel(sel);
    if (label) list.setAttribute('aria-label', label);
    var search = null;
    if (sel.options.length >= SELECT_SEARCH_FROM) {
      search = document.createElement('input');
      search.type = 'search';
      search.className = 'charselector-input selectlist-search';
      search.autocomplete = 'off';
      search.placeholder = 'Type to filter';
      search.setAttribute('aria-label', label ? 'Filter ' + label : 'Filter the choices');
      list.appendChild(search);
    }
    var items = [];
    function add(opt, head) {
      if (opt.hidden) return;
      var b = document.createElement('button');
      b.type = 'button';
      b.tabIndex = -1;
      b.className = 'charselector-option selectlist-option';
      b.setAttribute('role', 'option');
      b.textContent = opt.label || opt.textContent;
      b.disabled = opt.disabled;
      b.setAttribute('aria-selected', opt.selected ? 'true' : 'false');
      if (opt.selected) b.classList.add('active');
      list.appendChild(b);
      items.push({ button: b, option: opt, head: head });
    }
    Array.prototype.forEach.call(sel.children, function (node) {
      if (node.tagName === 'OPTGROUP') {
        var head = document.createElement('div');
        head.className = 'field-label selectlist-group';
        head.setAttribute('role', 'presentation');
        head.textContent = node.label;
        list.appendChild(head);
        Array.prototype.forEach.call(node.children, function (opt) {
          if (opt.tagName === 'OPTION') add(opt, head);
        });
      } else if (node.tagName === 'OPTION') {
        add(node, null);
      }
    });
    return { select: sel, list: list, search: search, items: items };
  }
  // placeList sets the list under the select, or over it when there is
  // more room above, and keeps it inside the window.
  function placeList(o) {
    var r = o.select.getBoundingClientRect();
    if (!r.width && !r.height) { closeList(false); return; }
    var l = o.list, gap = 4, edge = 8;
    l.style.minWidth = Math.round(r.width) + 'px';
    var h = l.offsetHeight, w = l.offsetWidth;
    var below = window.innerHeight - r.bottom - gap - edge;
    var top = h <= below || below >= r.top - gap - edge ? r.bottom + gap : r.top - gap - h;
    var left = Math.max(edge, Math.min(r.left, window.innerWidth - w - edge));
    l.style.top = Math.round(Math.max(edge, top)) + 'px';
    l.style.left = Math.round(left) + 'px';
  }
  function shownItems(o) {
    return o.items.filter(function (it) { return !it.button.hidden && !it.button.disabled; });
  }
  function filterList(o) {
    var q = o.search.value.toLowerCase().trim();
    o.items.forEach(function (it) {
      it.button.hidden = !!q && it.button.textContent.toLowerCase().indexOf(q) < 0;
    });
    Array.prototype.forEach.call(o.list.querySelectorAll('.selectlist-group'), function (head) {
      head.hidden = !o.items.some(function (it) { return it.head === head && !it.button.hidden; });
    });
    placeList(o);
  }
  function closeList(refocus) {
    var o = openList;
    if (!o) return;
    openList = null;
    lastClosed = { select: o.select, at: Date.now() };
    window.removeEventListener('scroll', o.place, true);
    window.removeEventListener('resize', o.place);
    try { o.list.hidePopover(); } catch (err) { /* already closed */ }
    if (o.list.parentNode) o.list.parentNode.removeChild(o.list);
    if (refocus) o.select.focus();
  }
  function pickItem(o, it) {
    var sel = o.select;
    closeList(true);
    if (it.option.selected) return;
    it.option.selected = true;
    sel.dispatchEvent(new Event('input', { bubbles: true }));
    sel.dispatchEvent(new Event('change', { bubbles: true }));
  }
  function openListFor(sel) {
    closeList(false);
    var o = buildList(sel);
    o.place = function () { placeList(o); };
    sel.insertAdjacentElement('afterend', o.list);
    o.list.addEventListener('toggle', function (e) {
      if (e.newState === 'closed' && openList === o) closeList(false);
    });
    o.list.addEventListener('click', function (e) {
      var b = e.target.closest('.selectlist-option');
      if (!b) return;
      o.items.forEach(function (it) { if (it.button === b) pickItem(o, it); });
    });
    o.list.addEventListener('keydown', function (e) {
      var list = shownItems(o);
      var at = -1;
      list.forEach(function (it, i) { if (it.button === document.activeElement) at = i; });
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        closeList(true);
      } else if (e.key === 'Tab') {
        closeList(true);
      } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        var next = at + (e.key === 'ArrowDown' ? 1 : -1);
        if (next < 0 && o.search) o.search.focus();
        else if (list.length) list[Math.max(0, Math.min(next, list.length - 1))].button.focus();
      } else if (e.key === 'Home' || e.key === 'End') {
        if (document.activeElement === o.search || !list.length) return;
        e.preventDefault();
        list[e.key === 'Home' ? 0 : list.length - 1].button.focus();
      } else if (e.key === 'Enter' && document.activeElement === o.search) {
        // Enter in the filter takes the first choice left, and never
        // submits the form around the select.
        e.preventDefault();
        if (list.length) pickItem(o, list[0]);
      } else if (!o.search && e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
        // A short list jumps to the next choice starting with the key.
        var k = e.key.toLowerCase();
        for (var i = 1; i <= list.length; i++) {
          var it = list[(at + i) % list.length];
          if (it.button.textContent.trim().toLowerCase().indexOf(k) === 0) { it.button.focus(); break; }
        }
      }
    });
    if (o.search) o.search.addEventListener('input', function () { filterList(o); });
    o.list.showPopover();
    openList = o;
    placeList(o);
    window.addEventListener('scroll', o.place, true);
    window.addEventListener('resize', o.place);
    var current = null;
    o.items.forEach(function (it) { if (it.option.selected) current = it; });
    if (o.search) o.search.focus();
    else if (current && !current.button.disabled) current.button.focus();
    else if (shownItems(o).length) shownItems(o)[0].button.focus();
    if (current && current.button.scrollIntoView) current.button.scrollIntoView({ block: 'nearest' });
  }
  // The press keeps the browser's popup shut; the click that follows
  // opens the list, after light dismiss has had its say on the press,
  // so a click on the select while its list is open just closes it.
  document.addEventListener('mousedown', function (e) {
    if (e.button !== 0) return;
    var sel = e.target.closest && e.target.closest('select');
    if (!listable(sel)) return;
    e.preventDefault();
    sel.focus();
  });
  document.addEventListener('click', function (e) {
    if (e.button !== 0) return;
    var sel = e.target.closest && e.target.closest('select');
    if (!listable(sel)) return;
    if (openList && openList.select === sel) { closeList(true); return; }
    if (lastClosed.select === sel && Date.now() - lastClosed.at < 400) return;
    openListFor(sel);
  });
  document.addEventListener('keydown', function (e) {
    var sel = e.target;
    if (!listable(sel)) return;
    var opens = e.key === 'Enter' || e.key === ' ' || e.key === 'F4' ||
      ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && e.altKey);
    if (!opens) return;
    e.preventDefault();
    openListFor(sel);
  });
  document.addEventListener('evesynapse:content-will-swap', function () { closeList(false); });

  // --- CSV export links ---------------------------------------
  // Market/planner pages carry an "Export CSV" link whose href is
  // the current URL plus format=csv, set here. The address bar
  // already shows the new page when this runs after a swap.
  function initCSVExport(root) {
    var csvExportLink = root.querySelector("#csv-export");
    if (csvExportLink) {
      csvExportLink.href = window.location.pathname + window.location.search +
        (window.location.search ? "&" : "?") + "format=csv";
    }
  }

  // --- Client-side table filters ------------------------------
  // Industry search boxes filter their table's rows by a
  // data-search attribute:
  //   <input data-table-filter="bp-table" data-row-class="bp-row"
  //          data-header-class="bp-cat-header">
  // Rows whose data-search misses hide; category headers with no
  // visible rows hide with them. data-header-class is optional.
  // While the box holds a query, a table's folded rows (a
  // data-wmore tbody behind a Show all control) are searched too;
  // clearing the box folds them back as their control says.
  function initTableFilters(root) {
    var tableFilterBoxes = root.querySelectorAll("input[data-table-filter]");
    for (var filterIndex = 0; filterIndex < tableFilterBoxes.length; filterIndex++) {
      (function (filterInput) {
      var table = document.getElementById(filterInput.getAttribute("data-table-filter"));
      if (!table) return;
      var rowClass = filterInput.getAttribute("data-row-class") || "";
      if (!rowClass) return;
      var headerClass = filterInput.getAttribute("data-header-class") || "";
      filterInput.addEventListener("input", function () {
        var q = filterInput.value.toLowerCase();
        table.querySelectorAll("tbody[data-wmore]").forEach(function (b) {
          var ctrl = b.id ? document.querySelector('[data-expand="' + b.id + '"]') : null;
          b.hidden = q ? false : !(ctrl && ctrl.getAttribute("aria-expanded") === "true");
        });
        table.querySelectorAll("." + rowClass).forEach(function (r) {
          var match = !q || (r.getAttribute("data-search") || "").toLowerCase().indexOf(q) >= 0;
          r.style.display = match ? "" : "none";
        });
        if (!headerClass) return;
        table.querySelectorAll("." + headerClass).forEach(function (h) {
          var next = h.nextElementSibling;
          var hasVisible = false;
          while (next && !next.classList.contains(headerClass)) {
            if (next.style.display !== "none") { hasVisible = true; break; }
            next = next.nextElementSibling;
          }
          h.style.display = hasVisible ? "" : "none";
        });
      });
      })(tableFilterBoxes[filterIndex]);
    }
  }
  function initContentWidgets(root) {
    initCSVExport(root);
    initTableFilters(root);
  }
  window.EveSynapseContent.onReady(initContentWidgets);
  initContentWidgets(document);

  // --- Auto-refresh pages -------------------------------------
  // The Sync page refreshes itself every few seconds
  // (body[data-autorefresh]) in place: the page is fetched again and
  // only its content is swapped, so the reader keeps their scroll
  // position (a full reload went back to the top). With JavaScript
  // off, a <noscript> meta-refresh does the same. The refresh waits
  // out typing in a field and hidden tabs, and never runs for readers
  // who asked for reduced motion, they get the page as it loaded,
  // plus the Sync page's own manual controls. A swap away stops the chain:
  // without this the old page's timer would reload the new one.
  // (Swaps onto an auto-refresh page fall back to a full load, so
  // the chain only ever starts here, on first paint.)
  var autoRefreshStopped = false;
  document.addEventListener("evesynapse:content-will-swap", function () {
    autoRefreshStopped = true;
  });
  // refreshInPlace fetches this page again and swaps its main
  // content, leaving the scroll position alone, then lets the content
  // widgets set up the fresh markup. Anything unexpected is skipped
  // until the next tick rather than reloading.
  function refreshInPlace() {
    if (!window.fetch || !window.DOMParser) {
      window.location.reload();
      return Promise.resolve();
    }
    var url = window.location.pathname + window.location.search;
    return window.fetch(url, { credentials: "same-origin", cache: "no-store" })
      .then(function (resp) { return resp.ok && !resp.redirected ? resp.text() : ""; })
      .then(function (html) {
        if (!html || autoRefreshStopped) return;
        var active = document.activeElement;
        if (active && /^(INPUT|TEXTAREA|SELECT)$/.test(active.tagName || "")) return;
        var next = new DOMParser().parseFromString(html, "text/html").getElementById("main-content");
        var main = document.getElementById("main-content");
        if (!next || !main) return;
        main.innerHTML = next.innerHTML;
        document.dispatchEvent(new CustomEvent("evesynapse:content-ready", {
          detail: { root: main, url: url }
        }));
      });
  }
  (function () {
    var autoRefreshSeconds = parseInt(document.body.getAttribute("data-autorefresh") || "", 10);
    if (autoRefreshSeconds > 0 &&
        !(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches)) {
      (function scheduleRefresh() {
        window.setTimeout(function () {
          if (autoRefreshStopped) return;
          var active = document.activeElement;
          var typing = active && /^(INPUT|TEXTAREA|SELECT)$/.test(active.tagName || "");
          if (!typing && !document.hidden) {
            refreshInPlace().then(scheduleRefresh, scheduleRefresh);
            return;
          }
          scheduleRefresh();
        }, autoRefreshSeconds * 1000);
      })();
    }
  })();


  // --- Sortable tables ------------------------------------------
  // Any table under the page content sorts by a header click: again
  // reverses. A column whose cells all read as numbers (ISK, counts,
  // percentages, "1.2B", a raw data-sort like "9.1e+09") sorts
  // numerically, else as text. A row's
  // detail rows (rows that are one wide cell, like the fleet table's)
  // move with it, and in a capped widget the rows past the cap
  // (data-w-over) are re-marked by position. A row marked
  // data-sort-barrier is a group header instead: it never moves and
  // sorting happens inside each group it bounds. data-nosort opts a
  // table out; empty headers do nothing.
  function sortKey(cell) {
    // A price hover card's hidden text is not part of the figure.
    var pop = cell && cell.querySelector(".spark-pop");
    var text = cell ? (pop ? cell.textContent.replace(pop.textContent, "") : cell.textContent) : "";
    var raw = (cell ? (cell.getAttribute("data-sort") || text) : "").trim();
    var m = raw.replace(/ISK|m³|,|\s|%|\+|×/g, "").replace(/^[−–]/, "-").match(/^(-?\d+(?:\.\d+)?(?:e[-+]?\d+)?)([KMBT]?)$/i);
    if (m) {
      var mult = { "": 1, k: 1e3, m: 1e6, b: 1e9, t: 1e12 }[m[2].toLowerCase()];
      return { num: parseFloat(m[1]) * mult, text: raw };
    }
    return { num: null, text: raw.toLowerCase() };
  }
  document.addEventListener("click", function (ev) {
    var th = ev.target && ev.target.closest ? ev.target.closest("#main-content table > thead th") : null;
    if (!th || th.hasAttribute("data-nosort") || ev.target.closest("a, button:not([data-sort-header]), input, select")) return;
    var table = th.closest("table");
    if (!table || table.hasAttribute("data-nosort") || !th.textContent.trim()) return;
    var body = table.tBodies[0];
    if (!body || body.rows.length < 2) return;
    var col = th.cellIndex;
    var dir = th.getAttribute("aria-sort") === "ascending" ? -1 : 1;
    // Rows sort within the segments that barrier rows split the
    // body into (data-sort-barrier: a group header, like the
    // profit item table's covered/uncovered split). A barrier
    // never moves and nothing crosses it. Any other row that is
    // one wide cell is a detail row and travels with the row
    // above it.
    var segments = [{ barrier: null, groups: [] }];
    Array.prototype.forEach.call(body.rows, function (row) {
      if (row.hasAttribute("data-sort-barrier")) {
        segments.push({ barrier: row, groups: [] });
        return;
      }
      var seg = segments[segments.length - 1];
      var single = row.cells.length === 1 && row.cells[0].colSpan > 1;
      if (single && seg.groups.length) seg.groups[seg.groups.length - 1].push(row);
      else seg.groups.push([row]);
    });
    var capped = body.querySelectorAll("tr[data-w-over]").length;
    var heads = [];
    segments.forEach(function (seg) {
      var groups = seg.groups;
      var keys = groups.map(function (g) { return sortKey(g[0].cells[col]); });
      var numeric = keys.every(function (k) { return k.num !== null || k.text === "" || k.text === "—" || k.text === "-" || k.text === "no price"; });
      var order = groups.map(function (g, i) { return i; });
      order.sort(function (a, b) {
        var ka = keys[a], kb = keys[b], r;
        if (numeric) {
          var na = ka.num === null ? -Infinity : ka.num, nb = kb.num === null ? -Infinity : kb.num;
          r = na - nb;
        } else {
          r = ka.text < kb.text ? -1 : ka.text > kb.text ? 1 : 0;
        }
        return r * dir || a - b;
      });
      if (seg.barrier) body.appendChild(seg.barrier);
      order.forEach(function (i) {
        groups[i].forEach(function (row) { body.appendChild(row); });
        heads.push(groups[i][0]);
      });
    });
    if (capped) {
      heads.forEach(function (row, i) {
        if (i >= heads.length - capped) row.setAttribute("data-w-over", "");
        else row.removeAttribute("data-w-over");
      });
    }
    Array.prototype.forEach.call(th.parentNode.cells, function (c) { c.removeAttribute("aria-sort"); });
    th.setAttribute("aria-sort", dir === 1 ? "ascending" : "descending");
  });

  // --- Local time ----------------------------------------------
  // EVE time is the server's render; an element carrying
  // data-local-time="<RFC3339>" also shows the reader's own local
  // time for the same moment, written in by the browser (which is
  // the only side that knows the reader's zone). Without JS the
  // element stays empty and hidden by its own CSS.
  function fillLocalTimes(root) {
    var els = (root || document).querySelectorAll("[data-local-time]");
    for (var i = 0; i < els.length; i++) {
      var el = els[i], t = new Date(el.getAttribute("data-local-time"));
      if (isNaN(t.getTime())) continue;
      try {
        el.textContent = t.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) + " local";
      } catch (e) {
        el.textContent = t.toLocaleString() + " local";
      }
      el.classList.add("on");
    }
  }
  window.EveSynapseContent.onReady(fillLocalTimes);
  fillLocalTimes(document);

  // --- Table cards ---------------------------------------------
  // At any width, a data table that would scroll sideways reads as
  // a list of cards instead: each row a card,
  // its first cell the card's title, every other cell a figure
  // under its column's label. The labels come from the table's
  // own header row (copied onto the cells as data-label), so no
  // template carries a second copy of them. The switch is
  // measured, like the tab strips: a table whose columns fit the
  // screen stays a table. data-cards="on" on a table forces
  // cards, data-cards="off" keeps the sideways scroll (an order
  // book, a calendar: grids whose point is comparing columns).
  // Sortable tables keep their sort: the hidden header row is
  // driven from a compact Sort picker above the cards, which
  // clicks the header the desktop reader would (the one sort
  // implementation, above). A header cell marked .opt (the
  // site's low-priority column mark, as in the home modules)
  // keeps its column off the cards. The fit is re-measured
  // whenever a table's box changes width (the window, the
  // sidebar opening or closing, a pane appearing beside it), so a
  // table is a table exactly while its columns fit. Without JS
  // tables render exactly as before.

  // Pure: the label for each column index of a header row, with
  // colspans expanded so a cell's index finds its header.
  function cardLabels(headTexts, spans) {
    var out = [], i, j;
    for (i = 0; i < headTexts.length; i++) {
      for (j = 0; j < (spans[i] || 1); j++) out.push(headTexts[i]);
    }
    return out;
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports.cardLabels = cardLabels;
  }

  // A cell holding nothing but controls (a remove button, move
  // arrows, a one-button form) is a card action, not a figure:
  // it takes no label and sits on the card's action row.
  function isControlCell(cell) {
    var kids = cell.childNodes, any = false;
    for (var k = 0; k < kids.length; k++) {
      var n = kids[k];
      if (n.nodeType === 3) { if (n.textContent.trim()) return false; continue; }
      if (n.nodeType !== 1) continue;
      if (!n.matches("form, button, input, select, a.btn, .btn")) return false;
      any = true;
    }
    return any;
  }

  function labelCardCells(table) {
    var head = table.tHead && table.tHead.rows.length ? table.tHead.rows[table.tHead.rows.length - 1] : null;
    if (!head) return false;
    var texts = [], spans = [], opts = [], titles = [], figures = [], i, r, c;
    for (i = 0; i < head.cells.length; i++) {
      texts.push(head.cells[i].textContent.trim());
      spans.push(head.cells[i].colSpan);
      opts.push(head.cells[i].classList.contains("opt") ? "1" : "");
      titles.push(head.cells[i].classList.contains("card-title") ? "1" : "");
      figures.push(head.cells[i].classList.contains("card-figure") ? "1" : "");
    }
    var labels = cardLabels(texts, spans), optional = cardLabels(opts, spans), titled = cardLabels(titles, spans), figured = cardLabels(figures, spans);
    // A footer (a Total row) becomes a card like the body rows.
    var groups = Array.prototype.slice.call(table.tBodies);
    if (table.tFoot) groups.push(table.tFoot);
    for (r = 0; r < groups.length; r++) {
      var rows = groups[r].rows;
      for (i = 0; i < rows.length; i++) {
        var idx = 0;
        for (c = 0; c < rows[i].cells.length; c++) {
          var cell = rows[i].cells[c];
          var ctl = cell.colSpan === 1 && isControlCell(cell);
          cell.classList.toggle("card-ctl", ctl);
          // A cell with nothing in it (a row without the column's
          // control) is no figure: it stays off the card entirely.
          cell.classList.toggle("card-blank", !ctl && !cell.textContent.trim() && !cell.querySelector("img, svg, input, select, button"));
          if (labels[idx] && cell.colSpan === 1 && !ctl) cell.setAttribute("data-label", labels[idx]);
          // A column the header marks .opt (the site's "first to
          // go when narrow" mark) stays off the card.
          if (optional[idx] && cell.colSpan === 1) cell.classList.add("opt");
          // A column the header marks .card-title heads the card in
          // place of the first cell, with no label of its own.
          cell.classList.toggle("card-title", !!titled[idx] && cell.colSpan === 1);
          if (titled[idx]) cell.removeAttribute("data-label");
          // A column the header marks .card-figure is the card's
          // headline figure: on the title's line, at its right edge,
          // with no label of its own.
          cell.classList.toggle("card-figure", !!figured[idx] && cell.colSpan === 1 && !ctl);
          if (figured[idx] && !ctl) cell.removeAttribute("data-label");
          idx += cell.colSpan;
        }
      }
    }
    return true;
  }

  function cardSortPicker(table) {
    // The picker sits right before the table, inside its scroll
    // wrapper: a sibling of the wrapper would join whatever grid or
    // row lays the wrapper out and push the table out of its place.
    // As cards the wrapper never scrolls sideways, and the picker
    // shows only then.
    var prev = table.previousElementSibling;
    if (prev && prev.classList.contains("cards-sort")) return prev;
    // A short list needs no sort; the picker earns its row at four.
    if (table.hasAttribute("data-nosort") || !table.tBodies[0] || table.tBodies[0].rows.length < 4) return null;
    var head = table.tHead.rows[table.tHead.rows.length - 1];
    var label = document.createElement("label");
    label.className = "cards-sort";
    var cap = document.createElement("small");
    cap.textContent = "Sort";
    var sel = document.createElement("select");
    var none = document.createElement("option");
    none.value = ""; none.textContent = "As listed";
    sel.appendChild(none);
    for (var i = 0; i < head.cells.length; i++) {
      var t = head.cells[i].textContent.trim();
      if (!t) continue;
      ["ascending", "descending"].forEach(function (dir) {
        var o = document.createElement("option");
        o.value = i + ":" + dir;
        o.textContent = t + (dir === "ascending" ? " ↑" : " ↓");
        sel.appendChild(o);
      });
    }
    sel.addEventListener("change", function () {
      if (!sel.value) return;
      var parts = sel.value.split(":"), th = head.cells[+parts[0]];
      for (var n = 0; n < 2 && th.getAttribute("aria-sort") !== parts[1]; n++) th.click();
    });
    label.appendChild(cap);
    label.appendChild(sel);
    table.parentNode.insertBefore(label, table);
    return label;
  }

  function layoutTableCards(root) {
    var tables = (root || document).querySelectorAll("#main-content table, table");
    var i;
    var prevX = window.scrollX || 0;
    var prevY = window.scrollY || 0;
    var measure = [];
    for (i = 0; i < tables.length; i++) {
      var t = tables[i], mode = t.getAttribute("data-cards");
      if (!t.closest("#main-content") || !t.tHead || mode === "off") continue;
      watchTableBox(t);
      if (mode === "on") { measure.push([t, true]); continue; }
      t.classList.remove("cards-on");
      measure.push([t, null]);
    }
    // Read every width first, then write: one layout pass.
    for (i = 0; i < measure.length; i++) {
      if (measure[i][1] === null) {
        var box = measure[i][0].parentNode;
        var w = box.clientWidth;
        if (cardsWidths && box) cardsWidths.set(box, Math.round(w));
        measure[i][1] = measure[i][0].scrollWidth > w + 1;
      }
    }
    for (i = 0; i < measure.length; i++) {
      var table = measure[i][0];
      var picker = table.previousElementSibling;
      if (!measure[i][1] || !labelCardCells(table)) {
        if (picker && picker.classList.contains("cards-sort")) picker.hidden = true;
        continue;
      }
      table.classList.add("cards-on");
      var p = cardSortPicker(table);
      if (p) p.hidden = false;
    }
    // Removing .cards-on above temporarily shortens the document during
    // measurement, which causes browsers to clamp window.scrollY upward;
    // restore the reader's scroll position once .cards-on is back.
    if (prevY > 0 && typeof window.scrollTo === "function" && window.scrollY !== prevY) {
      window.scrollTo(prevX, prevY);
    }
  }
  // One observer for every table's box: a width change schedules
  // one re-layout on the next frame. Boxes swapped out with their
  // page drop out of the observer when it is rebuilt on swap.
  var cardsObserver = null, cardsFrame = 0, cardsWidths = typeof WeakMap === "function" ? new WeakMap() : null;
  function watchTableBox(table) {
    if (!cardsObserver || !cardsWidths) return;
    var box = table.parentNode;
    if (!box || cardsWidths.has(box)) return;
    cardsWidths.set(box, -1);
    cardsObserver.observe(box);
  }
  if (typeof ResizeObserver === "function" && cardsWidths) {
    cardsObserver = new ResizeObserver(function (entries) {
      var changed = false;
      for (var e = 0; e < entries.length; e++) {
        var w = Math.round(entries[e].contentRect.width);
        if (cardsWidths.get(entries[e].target) !== w) { cardsWidths.set(entries[e].target, w); changed = true; }
      }
      if (!changed || cardsFrame) return;
      cardsFrame = window.requestAnimationFrame(function () { cardsFrame = 0; layoutTableCards(document); });
    });
    document.addEventListener("evesynapse:content-will-swap", function () {
      cardsObserver.disconnect();
      cardsWidths = new WeakMap();
    });
  }
  window.EveSynapseContent.onReady(layoutTableCards);
  layoutTableCards(document);

  // --- Filters that apply as they change -----------------------
  // A control marked data-autosubmit (the Item Database search's
  // category and group pickers and its published-only box) submits
  // its form the moment it changes, so a filter applies at once
  // and the result keeps its Category › Group layout; the form's
  // own button stays for readers without JavaScript. Picking a
  // different category clears the group first: the old group
  // would otherwise pull the category back.
  document.addEventListener("change", function (ev) {
    var control = ev.target && ev.target.closest ? ev.target.closest("[data-autosubmit]") : null;
    if (!control || !control.form) return;
    if (control.name === "category" && control.form.elements.group) {
      control.form.elements.group.value = "";
    }
    if (control.form.requestSubmit) control.form.requestSubmit();
    else control.form.submit();
  });

  // --- Item Database: published-only, applied in place --------
  // On the browse tree (the category directory and cards, a
  // category's groups, a group's types) the "Published items only" box carries
  // data-published-toggle instead: flipping it prunes the rows
  // already on the page rather than navigating. Branches with
  // no published types disappear, counts read as published
  // counts while it is on, unpublished type rows hide, and the
  // drill-down links pick the state up so it survives the next
  // click. Every figure rides in data attributes, so toggling
  // back restores the full tree exactly as it was.
  document.addEventListener("change", function (ev) {
    var box = ev.target && ev.target.closest ? ev.target.closest("[data-published-toggle]") : null;
    if (!box) return;
    var on = box.checked;
    Array.prototype.forEach.call(document.querySelectorAll("[data-pubcount]"), function (row) {
      row.hidden = on && row.getAttribute("data-pubcount") === "0";
    });
    Array.prototype.forEach.call(document.querySelectorAll("[data-count]"), function (cell) {
      cell.textContent = on ? cell.getAttribute("data-pub") : cell.getAttribute("data-total");
    });
    Array.prototype.forEach.call(document.querySelectorAll("[data-published]"), function (row) {
      row.hidden = on && row.getAttribute("data-published") === "0";
    });
    Array.prototype.forEach.call(document.querySelectorAll('a[href^="/items/"]'), function (a) {
      var href = a.getAttribute("href");
      var has = /[?&]published=1(&|$)/.test(href);
      if (on && !has) {
        a.setAttribute("href", href + (href.indexOf("?") >= 0 ? "&" : "?") + "published=1");
      } else if (!on && has) {
        a.setAttribute("href", href.replace("&published=1", "").replace("?published=1&", "?").replace(/\?published=1$/, ""));
      }
    });
  });

  // --- Buttons that navigate -----------------------------------
  // <button data-href="/path"> goes to that path on click (the content
  // security policy allows no inline handlers). Only same-site paths count.
  document.addEventListener("click", function (ev) {
    var button = ev.target && ev.target.closest ? ev.target.closest("button[data-href]") : null;
    if (!button) return;
    var href = button.getAttribute("data-href") || "";
    if (href.charAt(0) === "/" && href.charAt(1) !== "/") window.location.href = href;
  });

  // --- Skill planner: move and remove in place -------------------
  // A move or remove button in the plan table posts its form with
  // fetch and swaps the returned table (#plan-body) into the page, so
  // the search box, results and scroll position stay where they are.
  // The server answers with the reason in data-message when it refuses
  // a move (a prerequisite is in the way); that is read out through the
  // status region above the table. Without JavaScript the same forms
  // post normally and come back to the page with the reason flashed.
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    if (!window.fetch || !form || !form.matches || !form.matches(".plan-move-form, .plan-remove-form")) return;
    var editor = form.closest("[data-plan-editor]");
    var body = form.closest("[data-plan-body]");
    if (!editor || !body) return;
    ev.preventDefault();

    var data = new URLSearchParams(new FormData(form));
    var dir = ev.submitter && ev.submitter.name === "dir" ? ev.submitter.value : "";
    if (dir) data.set("dir", dir);
    var row = form.closest("tr");
    var skill = row ? row.getAttribute("data-skill") : "";
    var removing = form.classList.contains("plan-remove-form");

    window.fetch(form.action, {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "X-Requested-With": "XMLHttpRequest",
        "Content-Type": "application/x-www-form-urlencoded"
      },
      body: data.toString()
    }).then(function (resp) {
      return resp.text();
    }).then(function (html) {
      var probe = document.createElement("div");
      probe.innerHTML = html;
      var fresh = probe.querySelector("[data-plan-body]");
      if (!fresh) {
        // Not the table (signed out, an error): let the page show it.
        window.location.reload();
        return;
      }
      var live = editor.querySelector(".plan-live");
      var message = fresh.getAttribute("data-message") || "";
      if (live) {
        live.textContent = "";
        if (message) {
          var note = document.createElement("p");
          note.className = "notice";
          note.textContent = message;
          live.appendChild(note);
        }
      }
      body.replaceWith(fresh);
      // The fresh body gets what any new content gets (its timeline
      // ticks placed, its table measured for cards); initializers are
      // root-scoped and idempotent.
      document.dispatchEvent(new CustomEvent("evesynapse:content-ready", { detail: { root: fresh } }));
      // Keep the keyboard where it was: the same button on the same
      // skill, else the other move button; after a remove, the table.
      var target = null;
      if (!removing && skill) {
        var next = fresh.querySelector("tr[data-skill='" + skill + "']");
        if (next) {
          target = next.querySelector("button[name='dir'][value='" + dir + "']:not([aria-disabled='true'])") ||
            next.querySelector("button[name='dir']:not([aria-disabled='true'])") ||
            next.querySelector("button[name='dir']");
        }
      }
      (target || fresh).focus();
    }).catch(function () {
      // The request itself failed: fall back to the plain post.
      form.submit();
    });
  });

  // --- Skill planner: find and delete saved plans ----------------
  // The search above the list of plans narrows it as you type (Enter
  // opens the first match, the arrow keys walk the list, Escape clears
  // it); without JavaScript the same search is a form that reloads the
  // page with ?pq=. The delete button on a row asks in place, the row
  // turns into "Delete this plan? [Delete] [Keep]", where a plain link
  // goes to the page's own confirmation.
  function initPlanPicker(root) {
    var picker = root.querySelector("[data-plan-picker]");
    if (!picker || picker.getAttribute("data-plan-live") === "1") return;
    picker.setAttribute("data-plan-live", "1");
    var input = picker.querySelector("[data-plan-filter]");
    var items = Array.prototype.slice.call(picker.querySelectorAll(".plan-item"));
    var none = picker.querySelector(".plan-none");

    function shown() {
      return items.filter(function (li) { return !li.hidden; });
    }
    function filter() {
      var q = input.value.trim().toLowerCase();
      items.forEach(function (li) {
        li.hidden = q !== "" && (li.getAttribute("data-name") || "").toLowerCase().indexOf(q) === -1;
      });
      if (none) none.hidden = shown().length > 0;
    }
    function openLink(li) {
      return li.querySelector(".plan-open");
    }

    if (input) {
      input.addEventListener("input", filter);
      input.addEventListener("keydown", function (ev) {
        var rows = shown();
        if (ev.key === "ArrowDown" && rows.length) {
          ev.preventDefault();
          openLink(rows[0]).focus();
        } else if (ev.key === "Escape" && input.value !== "") {
          ev.preventDefault();
          input.value = "";
          filter();
        } else if (ev.key === "Enter" && input.value.trim() !== "" && rows.length) {
          ev.preventDefault();
          window.location.href = openLink(rows[0]).href;
        }
      });
      if (input.value !== "") filter();
    }

    picker.addEventListener("keydown", function (ev) {
      var link = ev.target && ev.target.closest ? ev.target.closest(".plan-open") : null;
      if (link && (ev.key === "ArrowDown" || ev.key === "ArrowUp")) {
        var rows = shown();
        var at = rows.indexOf(link.closest(".plan-item"));
        var next = rows[at + (ev.key === "ArrowDown" ? 1 : -1)];
        ev.preventDefault();
        if (next) openLink(next).focus();
        else if (ev.key === "ArrowUp" && input) input.focus();
      } else if (ev.key === "Escape" && ev.target.closest && ev.target.closest(".plan-confirm")) {
        var keep = ev.target.closest(".plan-item").querySelector("[data-plan-keep]");
        if (keep) keep.click();
      }
    });

    picker.addEventListener("click", function (ev) {
      var target = ev.target && ev.target.closest ? ev.target : null;
      if (!target) return;
      var del = target.closest("[data-plan-delete]");
      if (del) {
        var row = del.closest(".plan-item");
        var form = row && row.querySelector(".plan-confirm");
        if (!form) return;
        ev.preventDefault();
        row.classList.add("is-confirming");
        form.hidden = false;
        form.querySelector("button[type='submit']").focus();
        return;
      }
      var keepBtn = target.closest("[data-plan-keep]");
      if (keepBtn) {
        var li = keepBtn.closest(".plan-item");
        li.classList.remove("is-confirming");
        li.querySelector(".plan-confirm").hidden = true;
        li.querySelector("[data-plan-delete]").focus();
      }
    });
  }
  window.EveSynapseContent.onReady(initPlanPicker);
  initPlanPicker(document);
})();

// The header flyouts (the notification list, the character
// switcher's menu, the search suggestions) stand as top-level
// surfaces: nested inside the header, itself a backdrop root,
// their backdrop-filter samples the header's backdrop image and
// the page under the open panel never blurs (the landing menu
// hoists for the same reason). Each panel moves to the body and
// is placed under its toggle from the toggle's own rect, on open
// and again while it stands open over a moving page. Open state
// stays with the <details>: a panel mirrors its open attribute
// and is-open class, so the motion and the closing paths are the
// ones the two dances below already run.
(function () {
  "use strict";
  var placed = [];
  function placeAll() {
    for (var i = 0; i < placed.length; i++) {
      if (!placed[i].el.hidden) placed[i].place();
    }
  }
  window.addEventListener("resize", placeAll);
  document.addEventListener("scroll", placeAll, true);

  function hoist(el, place) {
    el.classList.add("flyout");
    document.body.appendChild(el);
    placed.push({ el: el, place: place });
  }
  function unplace(el) {
    for (var i = placed.length - 1; i >= 0; i--) {
      if (placed[i].el === el) placed.splice(i, 1);
    }
    if (el.parentNode) el.parentNode.removeChild(el);
  }

  function hoistDetails(details, panelSelector, narrow) {
    if (!details) return;
    var panel = null;
    function place() {
      if (!panel || panel.hidden) return;
      var summary = details.querySelector("summary");
      if (!summary) return;
      var r = summary.getBoundingClientRect();
      if (narrow && window.matchMedia && window.matchMedia(narrow.query).matches) {
        var head = document.querySelector("header");
        panel.style.top = ((head ? head.getBoundingClientRect().bottom : r.bottom) + narrow.gap) + "px";
        panel.style.left = narrow.left;
        panel.style.right = narrow.right;
        panel.style.width = "auto";
      } else {
        panel.style.top = (r.bottom + 6) + "px";
        panel.style.left = "auto";
        panel.style.right = Math.max(8, window.innerWidth - r.right) + "px";
        panel.style.width = "";
      }
    }
    function sync() {
      var fresh = details.querySelector(panelSelector);
      if (fresh && fresh !== panel) {
        if (panel) unplace(panel);
        panel = fresh;
        details.flyoutPanel = panel;
        hoist(panel, place);
      }
      if (!panel) return;
      panel.hidden = !details.open;
      panel.classList.toggle("is-open", details.classList.contains("is-open"));
      place();
    }
    new MutationObserver(sync).observe(details, {
      childList: true, attributes: true, attributeFilter: ["open", "class"],
    });
    sync();
  }

  hoistDetails(document.getElementById("notify-menu"), ".notify-menu",
    { query: "(max-width: 860px)", gap: 6, left: "0.5rem", right: "0.5rem" });
  hoistDetails(document.querySelector("details.topbar-switcher"), ".menu",
    { query: "(max-width: 640px)", gap: 0, left: "0", right: "0" });

  // The first-run notification prompt hangs below the bar the same
  // way. Its sides come from the stylesheet; only the drop is
  // measured. On phones it is a bottom sheet (phone.css), so the
  // measured top is cleared there.
  var prompt = document.getElementById("notify-prompt");
  if (prompt) {
    hoist(prompt, placePrompt);
    new MutationObserver(placePrompt).observe(prompt, {
      attributes: true, attributeFilter: ["hidden"],
    });
    placePrompt();
  }
  function placePrompt() {
    if (!prompt || prompt.hidden) return;
    if (window.matchMedia && window.matchMedia("(max-width: 45rem)").matches) {
      prompt.style.top = "";
      return;
    }
    var head = document.querySelector("header");
    prompt.style.top = ((head ? head.getBoundingClientRect().bottom : 0) + 8) + "px";
  }

  var suggest = document.getElementById("topbar-suggest");
  var search = document.getElementById("topbar-q");
  if (suggest && search) {
    hoist(suggest, placeSuggest);
    new MutationObserver(placeSuggest).observe(suggest, {
      attributes: true, attributeFilter: ["hidden"],
    });
  }
  function placeSuggest() {
    if (!suggest || suggest.hidden) return;
    var wrap = search.closest ? search.closest(".searchwrap") : null;
    var r = (wrap || search).getBoundingClientRect();
    suggest.style.top = (r.bottom + 4) + "px";
    suggest.style.left = r.left + "px";
    suggest.style.right = "auto";
    suggest.style.width = r.width + "px";
  }
})();

// The notification list in the top bar: it closes on a click or tap
// anywhere else and on Escape, and opens and closes with the
// navigation's motion (the CSS transition on .notify.is-open). The
// <details> works without this; this only adds the closing and the
// motion, and keeps the icon up to date while the page is open.
(function () {
  "use strict";
  var menu = document.getElementById("notify-menu");
  if (!menu) return;
  var waiting = null; // an update held back while the list is open
  function show(html, unread) {
    // The icon is rebuilt, so a reader who had tabbed to it is put
    // back on it.
    var focused = document.activeElement && menu.contains(document.activeElement);
    menu.innerHTML = html;
    menu.classList.toggle("has-unread", unread > 0);
    var summary = menu.querySelector("summary");
    if (focused && summary) summary.focus();
  }
  var closing = null;
  // As long as the transition in style.css, or no wait at all for a
  // reader who asked for less motion.
  var still = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var motion = still ? 0 : 180;

  function open() {
    window.clearTimeout(closing);
    closing = null;
    menu.open = true;
    // Reading the width makes the browser lay the list out in its
    // starting state first, so the transition has something to run
    // from.
    void menu.offsetWidth;
    menu.classList.add("is-open");
  }

  function close() {
    if (!menu.open || closing) return;
    menu.classList.remove("is-open");
    closing = window.setTimeout(function () {
      closing = null;
      menu.open = false;
      // An update that arrived while the list was open goes in now.
      if (waiting) {
        show(waiting.html, waiting.unread);
        waiting = null;
      }
    }, motion);
  }

  // The icon's contents are replaced when they change (below), so
  // the click is caught on the <details>, which stays.
  menu.addEventListener("click", function (ev) {
    if (!ev.target.closest || !ev.target.closest("summary")) return;
    ev.preventDefault();
    if (menu.open && !closing) { close(); } else { open(); }
  });
  document.addEventListener("click", function (ev) {
    if (!menu.contains(ev.target) && !(menu.flyoutPanel && menu.flyoutPanel.contains(ev.target))) close();
  });
  // A swap replaces the page under an open list: fold it away
  // through the same path as an outside click.
  document.addEventListener("evesynapse:content-will-swap", function () {
    close();
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape" || !menu.open) return;
    close();
    menu.querySelector("summary").focus();
  });

  // --- The live icon ---------------------------------------------
  // Every data-poll seconds (NOTIFY_POLL_SECONDS on the server) the
  // page asks whether the icon has changed, and swaps its contents
  // in when it has, so a new notification shows without a reload.
  // It only asks while the page is on screen, checks at once when
  // the page comes back into view or a push arrives, and leaves the
  // list alone while it is open under the reader's pointer.
  var every = parseInt(menu.getAttribute("data-poll"), 10);
  if (!(every > 0) || !window.fetch) return;
  var etag = "";
  var timer = null;
  var asking = false;
  var stopped = false;
  function check() {
    if (stopped || asking || document.hidden) return;
    asking = true;
    var headers = {};
    if (etag) headers["If-None-Match"] = etag;
    window.fetch("/notifications/badge", { credentials: "same-origin", headers: headers, cache: "no-store" }).then(function (res) {
      // Anything that is not the icon (the sign-in page after the
      // session ended, an error page) ends the checks: the next
      // page load starts them again.
      if (res.status !== 304 && !(res.ok && res.headers.get("X-Notify-Badge") === "1")) {
        stopped = true;
        return;
      }
      if (res.status === 304) return;
      var unread = parseInt(res.headers.get("X-Notify-Unread"), 10) || 0;
      var tag = res.headers.get("ETag") || "";
      return res.text().then(function (html) {
        etag = tag;
        if (menu.open) {
          waiting = { html: html, unread: unread };
        } else {
          show(html, unread);
        }
      });
    }).catch(function () {
      // Offline or a dropped request: try again at the next turn.
    }).then(function () { asking = false; });
  }

  function schedule() {
    window.clearInterval(timer);
    timer = window.setInterval(check, every * 1000);
  }

  schedule();
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { check(); schedule(); }
  });
  if (navigator.serviceWorker) {
    navigator.serviceWorker.addEventListener("message", function (ev) {
      if (ev.data && ev.data.push === "received") check();
    });
  }
})();

// The first-run notification prompt: a small card under the bell.
// The server renders it open on the first view of a session for an
// account that has not answered (and never again once it has); this
// only gives it the bell list's motion, a way to close it without
// answering (the close is this visit only, answering is the form),
// and the bell list's "Notification choices" entry as a way back
// in. The form itself is an ordinary post and works without this.
(function () {
  "use strict";
  var card = document.getElementById("notify-prompt");
  if (!card) return;
  var still = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var hiding = null; // a close on its way; opening again cancels it

  function show() {
    window.clearTimeout(hiding);
    hiding = null;
    card.hidden = false;
    // Reading the width makes the browser lay the card out in its
    // starting state first, so the transition has something to run
    // from (the bell list's trick).
    void card.offsetWidth;
    card.classList.add("is-open");
  }

  // hide closes the card; byReader marks a close the reader made
  // (the close button, a click outside, Escape), which lets a card
  // queued behind this one drop (the home's Customize hint).
  function hide(byReader) {
    if (card.hidden || hiding) return;
    if (byReader) document.dispatchEvent(new CustomEvent("evesynapse:notify-prompt-closed"));
    card.classList.remove("is-open");
    if (still) {
      card.hidden = true;
      return;
    }
    hiding = window.setTimeout(function () {
      hiding = null;
      card.hidden = true;
    }, 180);
  }

  if (!card.hidden) {
    // Rendered open: give it the drop.
    window.requestAnimationFrame(function () { card.classList.add("is-open"); });
  }

  document.addEventListener("click", function (ev) {
    if (!ev.target.closest) return;
    if (ev.target.closest("[data-notify-prompt-open]")) {
      var menu = document.getElementById("notify-menu");
      if (menu) {
        menu.open = false;
        menu.classList.remove("is-open");
      }
      show();
      return;
    }
    if (card.hidden) return;
    if (ev.target.closest("[data-notify-prompt-close]") || !card.contains(ev.target)) hide(true);
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && !card.hidden) hide(true);
  });
  document.addEventListener("evesynapse:content-will-swap", function () {
    if (!card.hidden) hide();
  });
})();

// Notification settings: under each kind, the characters it is on for
// (a [data-checkselector]: the character selector's look, with a tick
// box per character). The field shows the count and filters the list
// as you type; the list stays open while boxes are ticked and closes
// on a click elsewhere or Escape. On a phone the list is a bottom
// sheet instead (the shared data-sheet mechanism, built by
// buildSheet for every picker): a full-width row carries the count
// and opens it, and a long list gets a search field inside the
// sheet. The boxes are ordinary form fields, so saving works the
// same with or without this.
(function () {
  "use strict";
  var docWired = false;
  var sheetSeq = 0;
  var chevron = '<svg class="checkselector-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 5.5 16 12l-6.5 6.5" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  // The phone sheet parts, built once per picker so every picker
  // gets them: a row that carries the summary and opens the list,
  // and the sheet itself (a data-sheet, titled from the picker's
  // data-title) holding a search field, the list and Done. Off the
  // phone band the sheet is a plain wrapper and the row stays
  // hidden, so the picker looks and works as before.
  function buildSheet(root, input, dropdown) {
    if (root.querySelector(".checkselector-sheet")) return;
    var id = "checksheet-" + (++sheetSeq);
    var open = document.createElement("button");
    open.type = "button";
    open.className = "checkselector-open";
    open.hidden = true;
    open.setAttribute("data-sheet-open", id);
    open.innerHTML = '<span class="checkselector-sum"></span>' + chevron;
    var sheet = document.createElement("div");
    sheet.className = "checkselector-sheet";
    sheet.id = id;
    sheet.setAttribute("data-sheet", "");
    sheet.setAttribute("data-sheet-title", root.getAttribute("data-title") || "Characters");
    var find = document.createElement("input");
    find.type = "search";
    find.className = "checkselector-search sheet-only";
    find.placeholder = "Search characters";
    find.autocomplete = "off";
    find.setAttribute("aria-label", "Search characters");
    var foot = document.createElement("div");
    foot.className = "sheet-foot sheet-only";
    foot.innerHTML = '<button type="button" class="btn" data-sheet-close>Done</button>';
    input.parentNode.insertBefore(open, input.nextSibling);
    open.parentNode.insertBefore(sheet, open.nextSibling);
    sheet.appendChild(find);
    sheet.appendChild(dropdown);
    sheet.appendChild(foot);
    if (window.EveSynapseSheets) window.EveSynapseSheets.layout(root);
  }

  function wireCheckSelectors() {
    var selectors = Array.prototype.slice.call(document.querySelectorAll("[data-checkselector]"));
    if (!selectors.length) return;

    selectors.forEach(function (root) {
      if (root.getAttribute("data-checkselector-wired") === "1") return;
      root.setAttribute("data-checkselector-wired", "1");
      var input = root.querySelector(".charselector-input");
      var dropdown = root.querySelector(".charselector-dropdown");
      var options = Array.prototype.slice.call(root.querySelectorAll(".charselector-option"));
      var boxes = Array.prototype.slice.call(root.querySelectorAll('input[type="checkbox"]'));
      if (!input || !dropdown) return;
      buildSheet(root, input, dropdown);
      var search = root.querySelector(".checkselector-search");
      var sum = root.querySelector(".checkselector-sum");
      if (search) search.hidden = options.length <= 6;

      function summarize() {
        var on = boxes.filter(function (box) { return box.checked; }).length;
        // A list to pick additions from says how many are picked.
        if (root.getAttribute("data-summary") === "add") {
          input.placeholder = on ? on + " picked: press Add" : "Add characters…";
          if (sum) sum.textContent = input.placeholder;
          return;
        }
        var total = options.length;
        var text = "On for " + on + " of " + total + (total === 1 ? " character" : " characters");
        if (boxes.length < total) {
          text = boxes.length ? text + " (" + (total - boxes.length) + " without access)"
            : "No access granted on " + total + (total === 1 ? " character" : " characters");
        }
        input.placeholder = text;
        if (sum) sum.textContent = text;
      }

      function filter(src) {
        var q = ((src || input).value || "").toLowerCase().trim();
        options.forEach(function (option) {
          var name = (option.getAttribute("data-name") || "").toLowerCase();
          option.hidden = !!q && name.indexOf(q) === -1;
        });
      }

      function close() {
        if (dropdown.hidden) return;
        dropdown.hidden = true;
        input.value = "";
        filter();
      }

      function open() {
        // One list at a time.
        var all = document.querySelectorAll("[data-checkselector]");
        for (var i = 0; i < all.length; i++) {
          if (all[i] !== root && all[i].closeList) all[i].closeList();
        }
        dropdown.hidden = false;
      }

      root.closeList = close;
      input.addEventListener("focus", open);
      input.addEventListener("click", open);
      input.addEventListener("input", function () { filter(); dropdown.hidden = false; });
      if (search) search.addEventListener("input", function () { filter(search); });
      root.addEventListener("change", summarize);
      root.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape") { close(); input.blur(); }
        // Enter in the search field would send the whole form.
        if (ev.key === "Enter" && (ev.target === input || ev.target === search)) ev.preventDefault();
      });
      summarize();
    });

    if (!docWired) {
      docWired = true;
      document.addEventListener("click", function (ev) {
        var all = document.querySelectorAll("[data-checkselector]");
        for (var i = 0; i < all.length; i++) {
          if (!all[i].contains(ev.target) && all[i].closeList) all[i].closeList();
        }
      });
    }
  }
  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(wireCheckSelectors);
  }
  wireCheckSelectors();
})();

// Corporation asset settings: All overrides change only the effective state.
// The hidden inputs preserve raw checked values while controls are disabled.
(function () {
  "use strict";
  function wire(scope) {
    (scope || document).querySelectorAll("[data-corp-asset-settings]").forEach(function (form) {
      if (form.dataset.casWired) return;
      form.dataset.casWired = "1";
      var cells = Array.prototype.slice.call(form.querySelectorAll("[data-cas-cell]"));
      function refresh() {
        cells.forEach(function (cell) {
          var row = form.querySelector('[data-cas-row="' + cell.dataset.location + '"]');
          var col = form.querySelector('[data-cas-column="' + cell.dataset.division + '"]');
          var overridden = !!((row && row.checked) || (col && col.checked));
          cell.disabled = overridden;
          cell.checked = overridden || cell.dataset.raw === "1";
          var preserve = cell.closest("td").querySelector("[data-cas-preserve]");
          if (preserve) preserve.disabled = !overridden || cell.dataset.raw !== "1";
        });
      }
      form.addEventListener("change", function (event) {
        var target = event.target;
        if (target.matches("[data-cas-cell]")) target.dataset.raw = target.checked ? "1" : "0";
        if (target.matches("[data-cas-cell], [data-cas-row], [data-cas-column]")) refresh();
      });
      refresh();
    });
  }
  if (window.EveSynapseContent && window.EveSynapseContent.onReady) window.EveSynapseContent.onReady(wire);
  wire(document);
})();

// Assets: the character scope selector, the character
// selector's multi mode (the charselectormulti template). The
// button opens a checklist panel; the search field narrows the
// rows by the character's name or by its custom tags (each row
// carries both in its data attributes, the same match the
// character selector uses). Ticking rows edits a pending set in
// place: the panel stays open, nothing navigates, and Done
// commits the set with a single navigation. Closing the panel
// any other way (the button, a click elsewhere, Escape)
// discards the pending set. Each row also carries an Only link
// that scopes the page to that character alone in one pick,
// and the panel header offers All and None over the whole
// list, not just the rows the search currently shows. Without
// this script the rows are plain links that toggle one
// character per load, as before.
(function () {
  "use strict";
  var openRoots = [];
  var docWired = false;
  var scopePanelSeq = 0;

  function closeRoot(root) {
    var panel = root.querySelector("[data-assetscope-panel]");
    var btn = root.querySelector("[data-assetscope-btn]");
    if (panel) panel.hidden = true;
    if (btn) btn.setAttribute("aria-expanded", "false");
    openRoots = openRoots.filter(function (r) { return r !== root; });
  }

  function wireAssetScope(root) {
    if (root.getAttribute("data-assetscope-wired") === "1") return;
    root.setAttribute("data-assetscope-wired", "1");
    var btn = root.querySelector("[data-assetscope-btn]");
    var panel = root.querySelector("[data-assetscope-panel]");
    var input = root.querySelector("[data-assetscope-q]");
    var none = root.querySelector("[data-assetscope-none]");
    if (!btn || !panel) return;
    if (!panel.id) panel.id = "asset-scope-panel-" + (++scopePanelSeq);
    btn.setAttribute("aria-controls", panel.id);
    var wraps = Array.prototype.slice.call(root.querySelectorAll(".asset-scope-rowwrap"));

    // The rows are plain links that apply the moment they are
    // picked; this wiring only runs the panel itself: opening
    // and closing it, and the search filter over the rows.
    function filter() {
      var q = (input ? input.value : "").toLowerCase().trim();
      var shown = 0;
      wraps.forEach(function (wrap) {
        var row = wrap.querySelector(".asset-scope-row");
        var name = (row.getAttribute("data-name") || "").toLowerCase();
        var tags = (row.getAttribute("data-tags") || "").toLowerCase();
        var hit = !q || name.indexOf(q) !== -1 || tags.indexOf(q) !== -1;
        wrap.hidden = !hit;
        if (hit) shown++;
      });
      if (none) none.hidden = shown !== 0;
    }

    btn.addEventListener("click", function () {
      if (panel.hidden) {
        openRoots.slice().forEach(closeRoot);
        panel.hidden = false;
        btn.setAttribute("aria-expanded", "true");
        openRoots.push(root);
        if (input) input.focus();
      } else {
        closeRoot(root);
      }
    });
    if (input) input.addEventListener("input", filter);
    root.addEventListener("keydown", function (ev) {
      if (ev.key === "Escape") {
        closeRoot(root);
        btn.focus();
      }
    });
  }

  function wireAssetScopes(scope) {
    var roots = (scope || document).querySelectorAll("[data-assetscope]");
    for (var i = 0; i < roots.length; i++) wireAssetScope(roots[i]);
    if (!docWired) {
      docWired = true;
      document.addEventListener("click", function (ev) {
        openRoots = openRoots.filter(function (r) { return document.contains(r); });
        openRoots.slice().forEach(function (root) {
          if (!root.contains(ev.target)) closeRoot(root);
        });
      });
      document.addEventListener("evesynapse:content-will-swap", function () {
        openRoots.slice().forEach(closeRoot);
      });
    }
  }

  // A matrix row selects its item (the name link does the
  // same); clicks on real controls inside the row pass. Any table
  // row marked data-row-sel works the same way (the Spread
  // Scanner's opportunities). Wired on load and on every content
  // swap, each row at most once.
  function initMatrixRows(root) {
    var rows = root.querySelectorAll(".amx-trow[data-sel], tr[data-row-sel][data-sel]");
    rows.forEach(function (row) {
      if (row.hasAttribute("data-sel-ready")) return;
      row.setAttribute("data-sel-ready", "1");
      row.addEventListener("click", function (ev) {
        if (ev.target.closest("a, button, input, select, details, summary")) return;
        var sel = window.getSelection && window.getSelection();
        if (sel && sel.type === "Range" && String(sel).length > 0) return;
        var href = row.getAttribute("data-sel");
        if (!href) return;
        // The row's name link carries the same target; going
        // through it lets the content swap answer the click,
        // where naming the location directly reloads the page.
        var links = row.querySelectorAll("a[href]");
        for (var i = 0; i < links.length; i++) {
          if (links[i].getAttribute("href") === href) {
            links[i].click();
            return;
          }
        }
        window.location.href = href;
      });
    });
  }

  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(wireAssetScopes);
    window.EveSynapseContent.onReady(initMatrixRows);
  }
  wireAssetScopes(document);
  initMatrixRows(document);

  if (typeof module !== "undefined" && module.exports) {
    module.exports.initMatrixRows = initMatrixRows;
  }
})();

// The character switcher in the top bar: like the notification list,
// it closes on a click or tap anywhere else and on Escape, and opens
// and closes with the navigation's motion (the CSS transition on
// .topbar-switcher.is-open). The <details> works without this.
(function () {
  "use strict";
  var switcher = document.querySelector("details.topbar-switcher");
  if (!switcher) return;
  var summary = switcher.querySelector("summary");
  var closing = null;
  var still = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var motion = still ? 0 : 180; // as long as the transition in style.css

  function open() {
    window.clearTimeout(closing);
    closing = null;
    switcher.open = true;
    void switcher.offsetWidth; // lay it out closed first, so there is something to move from
    switcher.classList.add("is-open");
  }
  function close() {
    if (!switcher.open || closing) return;
    switcher.classList.remove("is-open");
    closing = window.setTimeout(function () {
      closing = null;
      switcher.open = false;
    }, motion);
  }

  summary.addEventListener("click", function (ev) {
    ev.preventDefault();
    if (switcher.open && !closing) { close(); } else { open(); }
  });
  document.addEventListener("click", function (ev) {
    if (!switcher.contains(ev.target) && !(switcher.flyoutPanel && switcher.flyoutPanel.contains(ev.target))) close();
  });
  // A swap replaces the page under an open switcher: fold it
  // away through the same path as an outside click.
  document.addEventListener("evesynapse:content-will-swap", function () {
    close();
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape" || !switcher.open) return;
    close();
    summary.focus();
  });
})();

// "Install app" in the sidebar. A browser that can install the site as
// an app (Chrome and Edge, on Android and on a computer) says so with
// a beforeinstallprompt event, and otherwise keeps the offer behind
// its own menu where few people find it. The event is held, the link
// is shown, and a click opens the browser's own install dialog.
// Nothing is offered unasked: the link only sits there until it is
// clicked. Where there is no such event (Safari, Firefox) or the app
// is already installed, the link is never shown.
(function () {
  "use strict";
  // The sidebar's offer, plus any other the shell renders (the
  // phone sections sheet carries one): the held offer drives
  // them all.
  var btns = [];
  var byId = document.getElementById("install-app");
  if (byId) btns.push(byId);
  var extras = document.querySelectorAll("[data-install-app]");
  for (var i = 0; i < extras.length; i++) btns.push(extras[i]);
  if (!btns.length) return;
  var offer = null;
  function showAll(hidden) {
    btns.forEach(function (btn) { btn.hidden = hidden; });
  }
  window.addEventListener("beforeinstallprompt", function (e) {
    e.preventDefault(); // no banner of the browser's own; ours is the link
    offer = e;
    showAll(false);
  });
  btns.forEach(function (btn) {
    btn.addEventListener("click", function () {
      if (!offer) return;
      var held = offer;
      offer = null; // an offer can be used once; the browser sends another if it is declined
      showAll(true);
      held.prompt();
    });
  });
  window.addEventListener("appinstalled", function () {
    offer = null;
    showAll(true);
  });
})();

// Copy buttons: [data-copy] copies its data-copy-text, the text of
// [data-copy-from], or the full address of its data-copy-url (a
// path on this site, for share buttons); the label flips to Copied
// (or the button's data-copied-label) briefly, with the copied class.
// A button with data-copy-status announces success in that element instead.
// Server-rendered share blocks use it so no page needs its own
// clipboard code.
(function () {
  "use strict";
  function flash(btn) {
    if (btn.dataset.copyBusy) return;
    btn.dataset.copyBusy = "1";
    var feedback = document.getElementById(btn.getAttribute("data-copy-status") || "") || btn;
    var prior = feedback.textContent;
    feedback.textContent = btn.getAttribute("data-copied-label") || "Copied";
    btn.classList.add("copied");
    setTimeout(function () {
      feedback.textContent = prior;
      btn.classList.remove("copied");
      delete btn.dataset.copyBusy;
    }, 1500);
  }
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-copy]") : null;
    if (!btn) return;
    var text = btn.getAttribute("data-copy-text") || "";
    var link = btn.getAttribute("data-copy-url");
    if (link) text = new URL(link, location.href).href;
    var from = btn.getAttribute("data-copy-from");
    if (from) {
      var el = document.getElementById(from);
      if (el) text = el.textContent || "";
    }
    if (!text) return;
    function done(ok) { if (ok) flash(btn); }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, function () { done(false); });
    } else {
      var ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      try { done(document.execCommand("copy")); } catch (e) { done(false); }
      document.body.removeChild(ta);
    }
  });
})();

// Share card dialogs (templates/sharecard.html): an opener with
// data-share-card="{id}" opens that native <dialog> through showModal().
// The preview image loads only on first open, so a page view never draws
// a card nobody asked for. Copy image and the device's own share sheet
// show only where the browser has them. The card's bytes are fetched as
// soon as the dialog opens (and normalized to PNG if a fallback image
// was served), so Copy image and Share hand over a ready Blob inside the
// tap without dropping user activation or hitting Promise-in-ClipboardItem
// incompatibilities on Android browsers.
(function () {
  "use strict";
  var blobs = {};
  var ready = {};
  var flashTimers = typeof WeakMap === "function" ? new WeakMap() : null;
  var pointerDownTarget = null;

  function flash(btn, text) {
    var prior = btn.getAttribute("data-label") || btn.textContent;
    btn.setAttribute("data-label", prior);
    if (flashTimers && flashTimers.has(btn)) clearTimeout(flashTimers.get(btn));
    btn.textContent = text;
    var id = setTimeout(function () {
      btn.textContent = prior;
      if (flashTimers) flashTimers.delete(btn);
    }, 1600);
    if (flashTimers) flashTimers.set(btn, id);
  }
  function absolute(href) {
    try { return new URL(href, location.href).href; } catch (e) { return href; }
  }
  function srcOf(img) {
    return (img && (img.currentSrc || img.src || img.getAttribute("data-share-src"))) || "";
  }
  function srcKey(img) {
    var raw = srcOf(img);
    return raw ? absolute(raw) : "";
  }
  function imgElementToPng(img) {
    return new Promise(function (resolve, reject) {
      if (!(img && img.complete && img.naturalWidth > 0 && typeof document.createElement === "function")) {
        reject(new Error("image not ready"));
        return;
      }
      var canvas = document.createElement("canvas");
      canvas.width = img.naturalWidth;
      canvas.height = img.naturalHeight;
      var ctx = canvas.getContext && canvas.getContext("2d");
      if (!ctx || typeof canvas.toBlob !== "function") {
        reject(new Error("no canvas"));
        return;
      }
      try {
        ctx.drawImage(img, 0, 0);
        canvas.toBlob(function (png) {
          if (png) resolve(png); else reject(new Error("toBlob failed"));
        }, "image/png");
      } catch (err) {
        reject(err);
      }
    });
  }
  function blobToPng(b) {
    var mime = (b && b.type ? b.type : "").split(";")[0].trim().toLowerCase();
    if (!mime || mime === "image/png") {
      return Promise.resolve(mime === "image/png" ? b : new Blob([b], { type: "image/png" }));
    }
    if (mime.indexOf("image/") !== 0) {
      return Promise.reject(new Error("not an image: " + b.type));
    }
    if (typeof Image !== "function" || (typeof FileReader !== "function" && (typeof URL === "undefined" || typeof URL.createObjectURL !== "function"))) {
      return Promise.reject(new Error("cannot convert image: " + mime));
    }
    return new Promise(function (resolve, reject) {
      var tmp = new Image();
      var objectUrl = "";
      function cleanup() {
        if (objectUrl && typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
          URL.revokeObjectURL(objectUrl);
          objectUrl = "";
        }
      }
      tmp.onload = function () {
        imgElementToPng(tmp).then(
          function (png) { cleanup(); resolve(png); },
          function (err) { cleanup(); reject(err); }
        );
      };
      tmp.onerror = function () {
        cleanup();
        reject(new Error("decode failed"));
      };
      // Prefer data: URLs via FileReader so fallback image conversion satisfies
      // the site's img-src 'self' data: CSP without requiring blob:.
      if (typeof FileReader === "function") {
        var reader = new FileReader();
        reader.onload = function () { tmp.src = reader.result; };
        reader.onerror = function () { reject(new Error("read failed")); };
        reader.readAsDataURL(b);
      } else {
        objectUrl = URL.createObjectURL(b);
        tmp.src = objectUrl;
      }
    });
  }
  // imageBlob fetches the card once per source and converts any non-PNG
  // image fallback (such as the JPEG placeholder) to PNG. Non-image
  // responses (error pages or challenges) are refused.
  function imageBlob(img) {
    var src = srcKey(img);
    if (!src) return Promise.reject(new Error("no source"));
    if (!blobs[src]) {
      blobs[src] = fetch(src, { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error("status " + r.status);
        return r.blob();
      }).then(blobToPng).then(function (png) {
        ready[src] = png;
        return png;
      }).catch(function (err) {
        if (img && img.complete && img.naturalWidth > 0) {
          return imgElementToPng(img).then(function (png) {
            ready[src] = png;
            return png;
          });
        }
        delete blobs[src];
        throw err;
      });
    }
    return blobs[src];
  }
  function isSamsungBrowser() {
    return typeof navigator !== "undefined" && typeof navigator.userAgent === "string" && /SamsungBrowser\//i.test(navigator.userAgent);
  }
  function canCopyImage() {
    if (typeof window !== "undefined" && window.isSecureContext === false) return false;
    if (isSamsungBrowser()) return false;
    if (!(typeof ClipboardItem !== "undefined" && navigator.clipboard && navigator.clipboard.write)) return false;
    return typeof ClipboardItem.supports !== "function" || ClipboardItem.supports("image/png");
  }
  function canShareFiles(files) {
    if (typeof navigator === "undefined" || typeof navigator.canShare !== "function") return false;
    try { return navigator.canShare({ files: files }); } catch (e) { return false; }
  }
  function canShareLink(data) {
    if (typeof navigator === "undefined") return false;
    if (typeof navigator.canShare !== "function") return true;
    try { return navigator.canShare(data); } catch (e) { return false; }
  }
  function canNativeShare() {
    if (typeof navigator === "undefined" || typeof navigator.share !== "function") return false;
    if (typeof navigator.canShare !== "function") return true;
    var url = typeof location !== "undefined" ? location.href : "https://evesynapse.app/";
    if (canShareLink({ title: "EveSynapse", url: url })) return true;
    if (typeof File === "function") {
      return canShareFiles([new File([new Uint8Array(1)], "card.png", { type: "image/png" })]);
    }
    return false;
  }
  function activeCardTheme() {
    var root = typeof document !== "undefined" ? document.documentElement : null;
    if (!root || typeof root.getAttribute !== "function") return { theme: "", vision: "" };
    var scheme = root.getAttribute("data-scheme") || "";
    if (scheme === "minmatar-v3") scheme = "";
    var vision = root.getAttribute("data-vision") || "";
    if (vision !== "redgreen" && vision !== "blueyellow") vision = "";
    return { theme: scheme, vision: vision };
  }
  function themedShareURL(href) {
    if (!href || href.indexOf("/pilot/share.png") !== 0) return href;
    var state = activeCardTheme();
    var u = new URL(href, "https://evesynapse.invalid");
    if (u.pathname !== "/pilot/share.png") return href;
    if (state.theme) u.searchParams.set("theme", state.theme);
    else u.searchParams.delete("theme");
    if (state.vision) u.searchParams.set("vision", state.vision);
    else u.searchParams.delete("vision");
    return u.pathname + u.search;
  }
  // An opener may name its own card: data-share-image, -link,
  // -download and -name replace the dialog's, so one dialog serves
  // whichever fit the page has open.
  function retarget(modal, opener) {
    var img = modal.querySelector("img[data-share-src]");
    var image = opener.getAttribute("data-share-image");
    if (img && image && img.getAttribute("data-share-src") !== image) {
      img.setAttribute("data-share-src", image);
      img.removeAttribute("src");
      var wait = modal.querySelector(".share-wait");
      if (wait) wait.textContent = "Drawing the card…";
    }
    var link = opener.getAttribute("data-share-link");
    var linkBtn = modal.querySelector("[data-share-copy-link]");
    if (link && linkBtn) linkBtn.setAttribute("data-share-copy-link", link);
    var dl = modal.querySelector("a[download]");
    if (dl && opener.getAttribute("data-share-download")) dl.setAttribute("href", opener.getAttribute("data-share-download"));
    if (dl && opener.getAttribute("data-share-name")) dl.setAttribute("download", opener.getAttribute("data-share-name"));
  }
  // syncURLBox shows the link's full address in the dialog's box,
  // the one its Copy URL button copies; no link, no box.
  function syncURLBox(modal) {
    var input = modal.querySelector("[data-share-url]");
    if (!input) return;
    var btn = modal.querySelector("[data-share-copy-link]");
    var link = btn ? btn.getAttribute("data-share-copy-link") : "";
    var field = input.closest ? input.closest(".share-url") : input.parentNode;
    if (field) field.hidden = !link;
    input.value = link ? absolute(link) : "";
  }
  function showDialog(modal) {
    if (typeof modal.showModal === "function") {
      if (!modal.open) modal.showModal();
    } else if (modal.hasAttribute && modal.classList && modal.classList.contains("modal-backdrop")) {
      if (window.EveSynapseModal) window.EveSynapseModal.open(modal);
      return;
    } else {
      modal.setAttribute("open", "");
    }
    var first = modal.querySelector("[data-share-copy-link], button:not([data-close-modal])");
    if (first && first.focus) first.focus({ preventScroll: true });
  }
  function closeDialog(modal) {
    if (!modal) return;
    if (typeof modal.close === "function") {
      if (modal.open) modal.close();
    } else if (modal.classList && modal.classList.contains("modal-backdrop")) {
      if (window.EveSynapseModal) window.EveSynapseModal.close(modal);
    } else {
      modal.removeAttribute("open");
    }
  }
  function open(modal) {
    syncURLBox(modal);
    if (modal.open) return;
    if (typeof document !== "undefined" && document.body && modal.parentNode !== document.body && typeof document.body.appendChild === "function") {
      modal.setAttribute("data-hoisted", "1");
      document.body.appendChild(modal);
    }
    var img = modal.querySelector("img[data-share-src]");
    var wait = modal.querySelector(".share-wait");
    var shareSrc = img ? themedShareURL(img.getAttribute("data-share-src")) : "";
    if (img && shareSrc && shareSrc !== img.getAttribute("data-share-src")) {
      img.setAttribute("data-share-src", shareSrc);
    }
    var dl = modal.querySelector("a[download]");
    if (dl) {
      var dlHref = dl.getAttribute("href");
      var themedDl = themedShareURL(dlHref);
      if (themedDl && themedDl !== dlHref) dl.setAttribute("href", themedDl);
    }
    var curSrc = img ? img.getAttribute("src") : "";
    if (img && shareSrc && (!curSrc || curSrc !== shareSrc || (img.complete && img.naturalWidth === 0))) {
      var seq = (modal._shareLoadSeq || 0) + 1;
      modal._shareLoadSeq = seq;
      modal.classList.add("share-loading");
      if (wait) wait.textContent = "Drawing the card…";
      img.onload = function () {
        if (modal._shareLoadSeq !== seq) return;
        modal.classList.remove("share-loading");
        if (wait) wait.textContent = "";
        imageBlob(img).catch(function () { /* retried on tap */ });
      };
      img.onerror = function () {
        if (modal._shareLoadSeq !== seq) return;
        modal.classList.remove("share-loading");
        img.removeAttribute("src");
        if (wait) wait.textContent = "The card could not be drawn just now.";
      };
      img.src = shareSrc;
      imageBlob(img).catch(function () { /* retried on load or tap */ });
    } else if (img && img.complete && img.naturalWidth) {
      modal.classList.remove("share-loading");
      if (wait) wait.textContent = "";
      imageBlob(img).catch(function () { /* retried on tap */ });
    }
    var copyImg = modal.querySelector("[data-share-copy-image]");
    if (copyImg) copyImg.hidden = !canCopyImage();
    var native = modal.querySelector("[data-share-native]");
    if (native) native.hidden = !canNativeShare();
    showDialog(modal);
  }
  function writeBlobToClipboard(blob) {
    return navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
  }
  function copyImage(btn, img) {
    if (!(typeof ClipboardItem !== "undefined" && navigator.clipboard && navigator.clipboard.write)) {
      flash(btn, "Copy failed");
      return;
    }
    var blob = ready[srcKey(img)];
    if (blob) {
      try {
        writeBlobToClipboard(blob).then(
          function () { flash(btn, "Image copied"); },
          function () { flash(btn, "Copy failed"); }
        );
      } catch (e) {
        flash(btn, "Copy failed");
      }
      return;
    }
    // Not ready yet: try Safari's synchronous Promise-in-ClipboardItem path,
    // and fall back to writing the resolved Blob for Android/Blink browsers
    // that reject Promise-valued ClipboardItems.
    var pending = imageBlob(img);
    try {
      navigator.clipboard.write([new ClipboardItem({ "image/png": pending })]).then(
        function () { flash(btn, "Image copied"); },
        function () {
          pending.then(writeBlobToClipboard).then(
            function () { flash(btn, "Image copied"); },
            function () { flash(btn, "Copy failed"); }
          );
        }
      );
    } catch (e) {
      pending.then(writeBlobToClipboard).then(
        function () { flash(btn, "Image copied"); },
        function () { flash(btn, "Copy failed"); }
      );
    }
  }
  function execCopyInDialog(box, text) {
    if (!document.execCommand) return false;
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    box.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = !!document.execCommand("copy"); } catch (e) { ok = false; }
    box.removeChild(ta);
    return ok;
  }
  function copyLink(btn, box, url) {
    if (navigator.clipboard && navigator.clipboard.writeText && (typeof window === "undefined" || window.isSecureContext !== false)) {
      navigator.clipboard.writeText(url).then(
        function () { flash(btn, "Link copied"); },
        function () { flash(btn, execCopyInDialog(box, url) ? "Link copied" : "Copy failed"); }
      );
      return;
    }
    flash(btn, execCopyInDialog(box, url) ? "Link copied" : "Copy failed");
  }
  // shareCard hands the share sheet the image when called from mobile with
  // a ready PNG blob; on desktop fine-pointer devices or before the blob is
  // ready, it shares title and URL directly inside the click so transient user
  // activation is never spent on an async fetch or a failed file share.
  function shareCard(box, btn, img) {
    if (typeof navigator.share !== "function") {
      flash(btn, "Share failed");
      return;
    }
    var link = absolute((box.querySelector("[data-share-copy-link]") || btn).getAttribute("data-share-copy-link") || location.href);
    var title = (box.querySelector(".modal-head h2") || {}).textContent || document.title;
    var dl = box.querySelector("a[download]");
    // The shared file gets a plain name (letters, digits, dots and dashes
    // only): a spaced download name breaks Android's share handoff. The
    // download link itself keeps the readable name.
    var fileName = ((dl && dl.getAttribute("download")) || "card.png").replace(/[^A-Za-z0-9._]+/g, "-");
    var fallbackData = { title: title, url: link };

    function sendLink() {
      return navigator.share(fallbackData);
    }
    function sendBlob(blob) {
      var file = new File([blob], fileName, { type: "image/png" });
      var fileData = { files: [file] };
      if (canShareFiles([file])) {
        return navigator.share(fileData).catch(function (err) {
          if (err && err.name === "AbortError") throw err;
          return sendLink();
        });
      }
      return sendLink();
    }

    var isMobileShare = (typeof navigator !== "undefined" && /Android|iPhone|iPad|iPod/i.test(navigator.userAgent || "")) ||
      (typeof window !== "undefined" && typeof window.matchMedia === "function" &&
        window.matchMedia("(hover: none) and (pointer: coarse)").matches);
    var blob = ready[srcKey(img)];
    var linkOk = canShareLink(fallbackData);
    var done;
    try {
      done = (!blob || (!isMobileShare && linkOk)) ? sendLink() : sendBlob(blob);
    } catch (err) {
      if (!err || err.name !== "AbortError") flash(btn, "Share failed");
      return;
    }
    Promise.resolve(done).catch(function (err) {
      if (err && err.name === "AbortError") return;
      flash(btn, "Share failed");
    });
  }
  function isBackdropClick(modal, ev) {
    if (ev.target !== modal || pointerDownTarget !== modal) return false;
    if (ev.clientX === 0 && ev.clientY === 0) return false;
    if (typeof modal.getBoundingClientRect !== "function") return true;
    var r = modal.getBoundingClientRect();
    return ev.clientX < r.left || ev.clientX > r.right || ev.clientY < r.top || ev.clientY > r.bottom;
  }
  if (typeof document !== "undefined") {
    document.addEventListener("pointerdown", function (ev) {
      pointerDownTarget = ev.target;
    });
    document.addEventListener("click", function (ev) {
      var raw = ev.target;
      var t = raw && raw.nodeType === 3 ? raw.parentElement : raw;
      if (!t || !t.closest) return;
      var opener = t.closest("[data-share-card]");
      if (opener) {
        var modal = document.getElementById(opener.getAttribute("data-share-card"));
        if (modal) { ev.preventDefault(); retarget(modal, opener); open(modal); }
        return;
      }
      var box = t.closest(".share-modal");
      if (!box) return;
      if (t.closest("[data-close-modal]") || isBackdropClick(box, ev)) {
        closeDialog(box);
        return;
      }
      if (t.matches && t.matches("[data-share-url]")) { t.select(); return; }
      var img = box.querySelector("img[data-share-src]");
      var linkBtn = t.closest("[data-share-copy-link]");
      if (linkBtn) {
        copyLink(linkBtn, box, absolute(linkBtn.getAttribute("data-share-copy-link")));
        return;
      }
      var imgBtn = t.closest("[data-share-copy-image]");
      if (imgBtn && img) { copyImage(imgBtn, img); return; }
      var nativeBtn = t.closest("[data-share-native]");
      if (nativeBtn && img) shareCard(box, nativeBtn, img);
    });
    document.addEventListener("evesynapse:content-will-swap", function () {
      var openModals = document.querySelectorAll("dialog.share-modal[open]");
      for (var i = 0; i < openModals.length; i++) closeDialog(openModals[i]);
    });
  }
  if (typeof module !== "undefined" && module.exports) {
    module.exports.shareCardTestAPI = {
      canCopyImage: canCopyImage,
      canNativeShare: canNativeShare,
      open: open,
      closeDialog: closeDialog,
      copyImage: copyImage,
      shareCard: shareCard,
      retarget: retarget,
      blobToPng: blobToPng,
      flash: flash,
      themedShareURL: themedShareURL,
      ready: ready,
      blobs: blobs,
      srcKey: srcKey
    };
  }
})();

// The appraisal form's Clear button: empties the pastes and
// puts the basis back to the remembered defaults the page
// loaded with, then focuses the paste box.
(function () {
  "use strict";
  var items = document.getElementById("ap-items");
  if (!items || !items.form) return;
  var form = items.form;
  var remembered = {};
  ["hub", "mode", "pct"].forEach(function (name) {
    var el = form.querySelector('[name="' + name + '"]');
    if (el) remembered[name] = el.value;
  });
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-clear-appraise]") : null;
    if (!btn) return;
    items.value = "";
    var exclude = document.getElementById("ap-exclude");
    if (exclude) exclude.value = "";
    ["hub", "mode", "pct"].forEach(function (name) {
      var el = form.querySelector('[name="' + name + '"]');
      if (el && remembered[name] != null) el.value = remembered[name];
    });
    var mult = form.querySelector('[name="multiplier"]');
    if (mult) mult.value = "1";
    items.focus();
  });
})();

// The appraisal workbench's small live behaviors: the sample
// pastes, the paste box's line count, the percent presets, the
// exclusion drawer's active badge, and the saved list's
// failed-paste filter. The samples are static texts: one fills
// the form exactly as a paste would, nothing is fetched.
(function () {
  "use strict";
  var items = document.getElementById("ap-items");
  var exclude = document.getElementById("ap-exclude");
  var samples = {
    haul: {
      items: [
        "Multispectrum Shield Hardener II x2",
        "Dread Guristas Warp Scrambler x1",
        "Corpum A-Type Multispectrum Energized Membrane x1",
        "Pithum A-Type Multispectrum Shield Hardener x1",
        "Imperial Navy Heat Sink x3",
        "True Sansha Warp Scrambler x1",
        "Brokara's Modified Power Diagnostic System x1"
      ].join("\n"),
      exclude: ""
    },
    eft: {
      items: [
        "[Ishtar, C3 Ratting Standard]",
        "Damage Control II",
        "Drone Damage Amplifier II",
        "Drone Damage Amplifier II",
        "Drone Damage Amplifier II",
        "",
        "50MN Quad LiF Restrained Microwarpdrive",
        "Multispectrum Shield Hardener II",
        "Multispectrum Shield Hardener II",
        "Medium Micro Jump Drive",
        "",
        "Ogre II x5",
        "Hobgoblin II x5"
      ].join("\n"),
      exclude: ""
    },
    bpc: {
      items: [
        "Ishtar Blueprint (BPC, ME 2, TE 4, 4 runs)",
        "Gravid Damage Control II",
        "Multispectrum Shield Hardener II x2",
        "Dread Guristas Warp Scrambler x1"
      ].join("\n"),
      exclude: ""
    },
    moon: {
      items: [
        "Xenotime 28%",
        "Monazite 22%",
        "Sylvite 30%",
        "Bitumens 20%"
      ].join("\n"),
      exclude: ""
    }
  };
  function recount() {
    var el = document.querySelector("[data-ap-linecount]");
    if (!el || !items) return;
    var n = 0;
    items.value.split("\n").forEach(function (line) { if (line.trim() !== "") n++; });
    el.textContent = n + " / 1,000 lines";
  }
  function syncBadge() {
    var badge = document.querySelector("[data-ap-exclude-badge]");
    if (badge && exclude) badge.hidden = exclude.value.trim() === "";
  }
  function syncPresets() {
    var pct = document.getElementById("ap-pct");
    if (!pct) return;
    document.querySelectorAll("[data-ap-pct]").forEach(function (btn) {
      btn.classList.toggle("on", btn.getAttribute("data-ap-pct") === pct.value);
    });
  }
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target : null;
    if (!t || !t.closest) return;
    var sampleBtn = t.closest("[data-ap-sample]");
    if (sampleBtn && items) {
      var s = samples[sampleBtn.getAttribute("data-ap-sample")];
      if (s) {
        items.value = s.items;
        if (exclude) {
          exclude.value = s.exclude;
          var drawer = exclude.closest("details");
          if (drawer && s.exclude) drawer.open = true;
        }
        recount();
        syncBadge();
        items.focus();
      }
      return;
    }
    var preset = t.closest("[data-ap-pct]");
    if (preset) {
      var pct = document.getElementById("ap-pct");
      if (pct) {
        pct.value = preset.getAttribute("data-ap-pct");
        syncPresets();
      }
    }
  });
  if (items) items.addEventListener("input", recount);
  if (exclude) exclude.addEventListener("input", syncBadge);
  var pctInput = document.getElementById("ap-pct");
  if (pctInput) pctInput.addEventListener("input", syncPresets);
  var hideFailed = document.querySelector("[data-ap-hidefailed]");
  if (hideFailed) {
    hideFailed.addEventListener("change", function () {
      document.querySelectorAll("[data-ap-failed]").forEach(function (row) {
        row.hidden = hideFailed.checked;
      });
    });
  }
  recount();
  syncBadge();
  syncPresets();
})();

// Escape closes a console's open inspector drawer (layout.css), the
// same as its close link: only while that link shows (the drawer
// forms; side by side it is hidden and there is nothing to close),
// and never while typing, in a dialog or with a popover open.
(function () {
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape" || ev.defaultPrevented) return;
    var t = ev.target;
    if (t && t.closest && t.closest("input, textarea, select, [contenteditable], dialog")) return;
    if (document.querySelector("dialog[open], :popover-open")) return;
    var close = document.querySelector('.l-console[data-depth="2"] .l-pane--insp .l-close');
    if (!close || !close.checkVisibility()) return;
    ev.preventDefault();
    close.click();
  });
})();

// The appraisal basis switch: a result priced under every basis
// (data-ap-basis-switch on its re-price select) swaps its line
// figures, tiers, total, highlighted card, basis sentence and hub
// strip in place when the basis changes, with no reprice. The hub
// pills then re-price under the chosen basis. "Re-price as New"
// still posts for fresh prices; without JavaScript the select simply
// rides that post.
(function () {
  var stored = new WeakMap();
  document.addEventListener("change", function (ev) {
    var sel = ev.target && ev.target.closest ? ev.target.closest("[data-ap-basis-switch]") : null;
    if (!sel) return;
    var root = sel.closest(".ap-right") || document;
    var mode = sel.value;
    var initial = "";
    for (var i = 0; i < sel.options.length; i++) {
      if (sel.options[i].defaultSelected) initial = sel.options[i].value;
    }
    root.querySelectorAll("[data-ap-row]").forEach(function (row) {
      ["unit", "value", "tier"].forEach(function (part) {
        var el = row.querySelector("[data-ap-" + part + "]");
        if (!el) return;
        if (!stored.has(el)) stored.set(el, el.innerHTML);
        if (mode === initial) {
          el.innerHTML = stored.get(el);
          return;
        }
        var key = { unit: "data-u-", value: "data-v-", tier: "data-t-" }[part] + mode;
        var text = row.getAttribute(key);
        if (part === "tier") {
          if (text) el.textContent = text;
        } else {
          el.textContent = text || "\u2014";
        }
      });
    });
    var total = "";
    var basisText = "";
    var label = "";
    root.querySelectorAll("[data-ap-card]").forEach(function (card) {
      var on = card.getAttribute("data-ap-card") === mode;
      card.classList.toggle("hero", on);
      if (on) {
        var cv = card.querySelector(".ap-cv");
        total = cv ? cv.textContent : "";
        basisText = card.getAttribute("data-ap-text") || "";
        var ck = card.querySelector(".ap-ck span");
        label = ck ? ck.textContent : "";
      }
    });
    var tf = root.querySelector("[data-ap-total]");
    if (tf && total) tf.textContent = total;
    var bt = root.querySelector("[data-ap-basis-text]");
    if (bt && basisText) bt.textContent = basisText;
    var pills = root.querySelectorAll("[data-ap-hub]");
    pills.forEach(function (pill) {
      var t = pill.getAttribute("data-ht-" + mode);
      if (!t) return;
      var tot = pill.querySelector("[data-ap-hub-total]");
      var dl = pill.querySelector("[data-ap-hub-delta]");
      if (tot) tot.textContent = t + " ISK";
      if (dl) {
        var d = pill.getAttribute("data-hd-" + mode);
        dl.textContent = d ? "(" + d + ")" : "";
      }
    });
    var hl = root.querySelector("[data-ap-hub-label]");
    if (hl && pills.length && label) hl.textContent = label + " at each hub:";
    root.querySelectorAll("[data-ap-mode-field]").forEach(function (f) {
      f.value = mode;
    });
  });
})();

// The appraisal bench on phones (mobile pass 2): a segmented
// switch flips the bench between the paste form and the result
// (the CSS one-pane rules live under the phone breakpoint and
// key off .ap-switched + the bench's data-ap-view, which the
// server sets to the result after an appraisal, so a run lands
// on the valuation). The switch and the bottom dock render
// hidden; without JavaScript the page keeps them hidden and the
// bench stays stacked, as before. The dock only re-surfaces
// actions the result already offers. The paste button is a
// progressive enhancement on top of the same form: where the
// browser allows clipboard reads it appears; everywhere else
// it stays hidden and nothing changes.
(function () {
  "use strict";
  var bench = document.querySelector(".ap-bench[data-ap-view]");
  var switchEl = document.querySelector("[data-ap-switch]");
  var dock = document.querySelector("[data-ap-dock]");
  if (bench && switchEl) {
    function setView(view, toForm) {
      bench.setAttribute("data-ap-view", view);
      switchEl.querySelectorAll("[data-ap-view-btn]").forEach(function (b) {
        var on = b.getAttribute("data-ap-view-btn") === view;
        b.classList.toggle("on", on);
        b.setAttribute("aria-selected", on ? "true" : "false");
      });
      if (toForm) {
        bench.scrollIntoView({ block: "start" });
        var items = document.getElementById("ap-items");
        if (items) items.focus({ preventScroll: true });
      }
    }
    function parkSwitch() {
      var header = document.querySelector("header");
      if (header) switchEl.style.top = header.offsetHeight + "px";
    }
    bench.classList.add("ap-switched");
    switchEl.hidden = false;
    if (dock) dock.hidden = false;
    parkSwitch();
    window.addEventListener("resize", parkSwitch);
    document.addEventListener("click", function (ev) {
      var t = ev.target && ev.target.closest ? ev.target : null;
      if (!t || !t.closest) return;
      var vb = t.closest("[data-ap-view-btn]");
      if (vb) {
        setView(vb.getAttribute("data-ap-view-btn"), vb.hasAttribute("data-ap-dock-edit"));
        return;
      }
      if (t.closest("[data-ap-sample]") && bench.getAttribute("data-ap-view") !== "input") {
        setView("input", false);
      }
    });
    setView(bench.getAttribute("data-ap-view") || "result", false);
  }
  var itemsBox = document.getElementById("ap-items");
  var pasteBtn = document.querySelector("[data-ap-paste]");
  if (pasteBtn && itemsBox && navigator.clipboard && navigator.clipboard.readText && window.isSecureContext) {
    pasteBtn.hidden = false;
    pasteBtn.addEventListener("click", function () {
      navigator.clipboard.readText().then(function (text) {
        if (!text) return;
        itemsBox.value = text;
        itemsBox.dispatchEvent(new Event("input", { bubbles: true }));
        itemsBox.focus();
      }, function () { /* permission denied or empty: stay silent */ });
    });
  }
})();

// Compact figures on phones (mobile pass 2): where a wide exact
// figure cannot fit its narrow card, the headline shows the
// compact form and the exact figure moves to a small line
// beneath it, the same treatment the appraisal hero card gets
// in CSS from its server-rendered pair. Two surfaces carry
// figures with no compact form in the markup: the appraisal
// buy card (its raw total rides the copy button) and the home
// KPI band (my clipped liquid-wallets figure; its
// rendered money figure carries the value in data-v). The
// compact format mirrors formatCompactISK in the appraisal
// handler exactly; the exact figure always stays on the card,
// and leaving the phone widths restores the original figures.
(function () {
  "use strict";
  if (!window.matchMedia) return;
  var mq = window.matchMedia("(max-width: 45rem)");
  var undos = [];
  function exactLine(cls, text) {
    var line = document.createElement("div");
    line.className = cls;
    line.setAttribute("data-ap-exactline", "");
    line.textContent = text;
    return line;
  }
  function apply() {
    var buy = document.querySelector("[data-ap-buy-raw]");
    if (buy) {
      var raw = parseFloat(buy.getAttribute("data-ap-buy-raw"));
      var cv = buy.querySelector(".ap-cv");
      if (cv && isFinite(raw) && raw >= 1e3) {
        var orig = cv.textContent;
        var line = exactLine("ap-cs", orig);
        cv.textContent = window.EveSynapseContent.iskCompact(raw) + " ISK";
        cv.parentNode.insertBefore(line, cv.nextSibling);
        undos.push(function () {
          cv.textContent = orig;
          line.parentNode.removeChild(line);
        });
      }
    }
    document.querySelectorAll(".home-grid .kpi-v").forEach(function (v) {
      var fig = v.querySelector(".iskfig[data-v]");
      if (!fig) return;
      var num = parseFloat(fig.getAttribute("data-v"));
      if (!isFinite(num) || num < 1e6) return;
      var hidden = fig.querySelector(".visually-hidden");
      var line = exactLine("kpi-exact", hidden ? hidden.textContent : "");
      var compact = document.createTextNode(window.EveSynapseContent.iskCompact(num) + " ");
      fig.parentNode.replaceChild(compact, fig);
      v.parentNode.insertBefore(line, v.nextSibling);
      undos.push(function () {
        compact.parentNode.replaceChild(fig, compact);
        line.parentNode.removeChild(line);
      });
    });
  }
  function sync() {
    while (undos.length) undos.pop()();
    if (mq.matches) apply();
  }
  if (mq.addEventListener) mq.addEventListener("change", sync);
  else if (mq.addListener) mq.addListener(sync);
  sync();
})();

// The sign-up chooser (/auth/link): select all, tick every extra without
// leaving the place on the page, and a live count of the permissions.
(function () {
  "use strict";
  function recount(form) {
    var countEl = document.querySelector("[data-lk-count]");
    if (!form || !countEl) return;
    var req = {}, all = {};
    var feats = form.querySelectorAll('input[name="feature"]');
    for (var i = 0; i < feats.length; i++) {
      if (!feats[i].checked) continue;
      var sc = (feats[i].getAttribute("data-scopes") || "").split(/\s+/);
      for (var j = 0; j < sc.length; j++) if (sc[j]) { req[sc[j]] = true; all[sc[j]] = true; }
    }
    var extras = form.querySelectorAll('input[name="enhance"]');
    for (var k = 0; k < extras.length; k++) if (extras[k].checked) all[extras[k].value] = true;
    var n = Object.keys(all).length;
    countEl.textContent = String(n);
    var reqEl = document.querySelector("[data-lk-required]");
    if (reqEl) reqEl.textContent = String(Object.keys(req).length);
  }
  document.addEventListener("click", function (ev) {
    var t = ev.target && ev.target.closest ? ev.target.closest("[data-tick-all],[data-select-all]") : null;
    if (!t) return;
    ev.preventDefault();
    if (t.hasAttribute("data-select-all")) {
      var cards = document.querySelectorAll(".lk-cards input[type=checkbox]");
      var every = true;
      for (var i = 0; i < cards.length; i++) if (!cards[i].checked) every = false;
      for (var j = 0; j < cards.length; j++) cards[j].checked = !every;
      return;
    }
    var form = t.closest("form");
    if (!form) return;
    var boxes = form.querySelectorAll('input[name="enhance"]');
    var allOn = true;
    for (var a = 0; a < boxes.length; a++) if (!boxes[a].checked) allOn = false;
    for (var b = 0; b < boxes.length; b++) boxes[b].checked = !allOn;
    recount(form);
  });
  document.addEventListener("change", function (ev) {
    var form = ev.target && ev.target.closest ? ev.target.closest("[data-lk-form]") : null;
    if (form) { recount(form); }
  });

})();

// Hover sparklines: a figure wrapped in .spark-hover carries a
// hidden .spark-pop the server rendered (sparkline.go). On hover or
// focus its contents are copied into one fixed layer, so a
// scrollable table can never clip the card. Delegated listeners, so
// the pattern survives in-app navigation untouched. A pop that names
// a data-layer class dresses the layer in it (a wider card, its own
// styles: the battle report's cards are the worked example).
(function () {
  var layer = null, owner = null;
  // One layer for the page: a chart card (battle.js) may have made it.
  function ensure() {
    if (!layer || !layer.isConnected) {
      layer = document.getElementById("spark-layer");
      if (!layer) {
        layer = document.createElement("div");
        layer.id = "spark-layer";
        layer.hidden = true;
        document.body.appendChild(layer);
      }
    }
    return layer;
  }
  function hide() {
    var l = layer || document.getElementById("spark-layer");
    if (l) l.hidden = true;
    owner = null;
  }
  function show(fig) {
    var pop = fig.querySelector(".spark-pop");
    if (!pop) return;
    // A noted price carries its note as the title for JS off; the
    // layer shows it here, so the native tooltip would only repeat it.
    if (fig.hasAttribute("title")) fig.removeAttribute("title");
    var l = ensure();
    l.innerHTML = pop.innerHTML;
    l.className = pop.getAttribute("data-layer") || "";
    l.hidden = false;
    var r = fig.getBoundingClientRect();
    var lw = l.offsetWidth, lh = l.offsetHeight;
    var x = Math.min(Math.max(8, r.right - lw), window.innerWidth - lw - 8);
    var y = r.top - lh - 8;
    if (y < 8) y = r.bottom + 8;
    // A card taller than the room either side stays on screen.
    if (y + lh > window.innerHeight - 8) y = Math.max(8, window.innerHeight - lh - 8);
    l.style.left = x + "px";
    l.style.top = y + "px";
    owner = fig;
  }
  // A figure marked data-spark-fallback has its line in a column
  // of its own; the hover only stands in for that column where the
  // table has dropped it (a table read as cards).
  function figOf(e) {
    var fig = e.target && e.target.closest ? e.target.closest(".spark-hover") : null;
    if (fig && fig.hasAttribute("data-spark-fallback") && !fig.closest("table.cards-on")) return null;
    return fig;
  }
  document.addEventListener("mouseover", function (e) {
    var fig = figOf(e);
    if (fig) { if (fig !== owner) show(fig); }
    else if (owner) hide();
  });
  document.addEventListener("focusin", function (e) {
    var fig = figOf(e);
    if (fig) show(fig);
  });
  document.addEventListener("focusout", hide);
  // Escape puts the card away without moving the pointer or focus.
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") hide(); });
  window.addEventListener("scroll", hide, true);
  window.addEventListener("resize", hide);
  document.addEventListener("evesynapse:content-ready", hide);
})();

// --- ESI status dot and freshness modal -------------------------
// The sidebar footer's status button: its dot takes ESI's state
// colour from /status/freshness (the Overview pill's own read),
// its tooltip carries the state's words, and a click opens the
// freshness modal the same endpoint feeds. The shell markup is
// outside the swapped region, so one wiring at load is enough.
(function () {
  "use strict";
  var openBtn = document.getElementById("status-open");
  var modal = document.getElementById("status-modal");
  if (!openBtn || !modal) return;
  var dot = document.getElementById("status-dot");
  var modalDot = document.getElementById("status-modal-dot");
  var esiLabel = document.getElementById("status-api-label");
  var esiTq = document.getElementById("status-api-players");
  var routesLine = document.getElementById("status-routes");
  var rowsBody = document.getElementById("status-rows");
  var note = document.getElementById("status-note");
  var closeBtn = document.getElementById("status-close");
  // Live refresh: a 5s poll while the modal is open, a 60s dot
  // refresh while it is closed. inFlight keeps overlapping
  // freshness reads from stacking.
  var pollTimer = null;
  var dotTimer = null;
  var inFlight = false;

  function paintDot(el, state) {
    if (!el) return;
    el.className = "status-dot is-" + (state === "ok" || state === "limited" || state === "degraded" || state === "down" || state === "ours-lagging" || state === "ours-down" ? state : "pending");
  }

  // The phone menu's status row: its dot, and its state in words
  // (a phone has no hover for the sidebar button's tooltip).
  var extraDots = document.querySelectorAll("[data-status-dot]");
  var extraLabels = document.querySelectorAll("[data-status-label]");
  var opener = openBtn;

  function load() {
    return fetch("/status/freshness", { credentials: "same-origin" })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (data) {
        if (!data) return;
        paintDot(dot, data.esi.state);
        paintDot(modalDot, data.esi.state);
        for (var d = 0; d < extraDots.length; d++) paintDot(extraDots[d], data.esi.state);
        var tips = {
          ok: "ESI is answering normally. Click for detailed stats.",
          limited: "ESI is answering slowly. Click for detailed stats.",
          degraded: "ESI is degraded. Click for detailed stats.",
          down: "ESI is not answering. Click for detailed stats.",
          "ours-lagging": "Sync is behind on this server. Click for detailed stats.",
          "ours-down": "Sync has stalled on this server. Click for detailed stats."
        };
        openBtn.setAttribute("data-tip", tips[data.esi.state] || "Checking ESI. Click for detailed stats.");
        esiLabel.textContent = data.esi.label;
        for (var l = 0; l < extraLabels.length; l++) extraLabels[l].textContent = data.esi.label;
        esiTq.textContent = data.esi.players ? "Tranquility " + data.esi.players + " online" : "";
        if (routesLine) routesLine.textContent = data.degraded || "";
        rowsBody.innerHTML = "";
        (data.rows || []).forEach(function (row) {
          var li = document.createElement("li");
          var name = document.createElement("span");
          name.className = "status-row-name";
          name.textContent = row.name;
          var age = document.createElement("span");
          age.className = "status-row-age st-" + row.state;
          age.textContent = row.age || row.text;
          li.appendChild(name);
          li.appendChild(age);
          if (row.detail) {
            var detail = document.createElement("span");
            detail.className = "status-row-detail";
            detail.textContent = row.detail;
            li.appendChild(detail);
          }
          rowsBody.appendChild(li);
        });
        note.textContent = data.note || "";
      })
      .catch(function () { /* the dot stays grey; the modal says checking */ });
  }

  function loadGuarded() {
    if (inFlight) return;
    inFlight = true;
    load().then(function () { inFlight = false; }, function () { inFlight = false; });
  }

  function open() {
    loadGuarded();
    if (window.EveSynapseModal) {
      window.EveSynapseModal.open(modal, {
        focus: false,
        onClose: function () {
          if (pollTimer) {
            clearInterval(pollTimer);
            pollTimer = null;
          }
          if (opener && opener.offsetParent !== null && opener.focus) opener.focus({ preventScroll: true });
          opener = openBtn;
        }
      });
    } else {
      modal.hidden = false;
    }
    if (pollTimer) clearInterval(pollTimer);
    pollTimer = setInterval(function () {
      if (modal.hidden) {
        clearInterval(pollTimer);
        pollTimer = null;
        return;
      }
      if (!document.hidden) loadGuarded();
    }, 5000);
    // In node (the jstest DOM stub loads this file) a pending
    // timer holds the process open; unref lets the runner exit.
    // In a browser setInterval returns a number, so this is a
    // no-op there and the poll runs as intended.
    if (pollTimer.unref) pollTimer.unref();
    if (closeBtn) closeBtn.focus({ preventScroll: true });
  }

  openBtn.addEventListener("click", function () {
    opener = openBtn;
    open();
  });
  // The phone menu's ESI row opens the same modal.
  var extraOpeners = document.querySelectorAll("[data-status-open]");
  for (var o = 0; o < extraOpeners.length; o++) {
    extraOpeners[o].addEventListener("click", function () {
      opener = document.getElementById("phone-sections-btn") || openBtn;
      open();
    });
  }
  load();
  // While the modal is closed, the sidebar dot refreshes on a
  // light interval when the tab is visible; returning to a hidden
  // tab refreshes it at once, and an open modal refreshes through
  // its own poll.
  document.addEventListener("visibilitychange", function () {
    if (document.hidden) return;
    if (modal.hidden) load();
    else loadGuarded();
  });
  dotTimer = setInterval(function () {
    if (modal.hidden && !document.hidden) load();
  }, 60000);
  if (dotTimer.unref) dotTimer.unref();
})();

// esLive: the shared live-feed treatment (killboard, market item
// page, public contracts). A row that streamed in gets .is-live: it
// glows in, keeps the theme's accent tint until it has been on
// screen in a visible tab for a few seconds, then fades back to
// normal and reports itself seen. A value that changed in place
// flashes (.live-changed, with data-dir "up" or "down"). The pill
// ([data-live-pill]) says whether a page's stream is open.
(function () {
  "use strict";
  if (typeof window === "undefined" || window.esLive) return;
  var HOLD_MS = 6000;
  var FADE_MS = 1500;
  var FLASH_MS = 1600;
  var watcher = null;

  function fade(row) {
    if (watcher) watcher.unobserve(row);
    row.classList.remove("is-live");
    row.classList.add("is-fading");
    setTimeout(function () { row.classList.remove("is-fading"); }, FADE_MS);
    if (row._liveSeen) row._liveSeen(row);
  }

  // arm runs a live row's hold timer only while the row is on
  // screen in a visible tab.
  function arm(row) {
    var viewing = row._liveOnScreen && document.visibilityState === "visible";
    if (viewing && !row._liveTimer) {
      row._liveTimer = setTimeout(function () { row._liveTimer = 0; fade(row); }, HOLD_MS);
    } else if (!viewing && row._liveTimer) {
      clearTimeout(row._liveTimer);
      row._liveTimer = 0;
    }
  }

  function mark(row, onSeen) {
    row.classList.add("is-live");
    row._liveSeen = onSeen || null;
    if (!("IntersectionObserver" in window)) {
      row._liveOnScreen = true;
      arm(row);
      return;
    }
    if (!watcher) {
      watcher = new IntersectionObserver(function (entries) {
        entries.forEach(function (e) {
          e.target._liveOnScreen = e.isIntersecting;
          arm(e.target);
        });
      }, { threshold: 0.5 });
    }
    watcher.observe(row);
  }

  // settle ends a row's highlight now and reports it seen: for a
  // page that keeps only so many rows highlighted at once.
  function settle(row) {
    clearTimeout(row._liveTimer);
    row._liveTimer = 0;
    if (row.classList.contains("is-live")) fade(row);
  }

  // drop forgets a row that left the page before it was seen.
  function drop(row) {
    if (watcher) watcher.unobserve(row);
    clearTimeout(row._liveTimer);
    row._liveTimer = 0;
  }

  // reset stops watching every row: the page is being swapped out.
  function reset() {
    if (watcher) {
      watcher.disconnect();
      watcher = null;
    }
  }

  // flash marks a value that changed in place; dir is "up", "down"
  // or "" when the change has no direction worth showing.
  function flash(el, dir) {
    el.classList.remove("live-changed");
    void el.offsetWidth; // restart the animation on a repeat change
    if (dir) el.setAttribute("data-dir", dir);
    else el.removeAttribute("data-dir");
    el.classList.add("live-changed");
    clearTimeout(el._liveFlash);
    el._liveFlash = setTimeout(function () { el.classList.remove("live-changed"); }, FLASH_MS);
  }

  // pill shows a stream's state: "live" while it is open, "retry"
  // while the browser reconnects, "down" once it has given up.
  function pill(el, state) {
    if (!el) return;
    el.hidden = false;
    el.setAttribute("data-state", state);
    el.textContent = state === "live" ? "Live" : state === "retry" ? "Reconnecting" : "Offline";
  }

  // stream opens an EventSource and drives a pill from it. handlers
  // maps event names to functions taking the parsed payload; a bad
  // frame is skipped.
  function stream(url, pillEl, handlers) {
    if (!("EventSource" in window)) return null;
    var src = new EventSource(url);
    src.addEventListener("open", function () { pill(pillEl, "live"); });
    src.addEventListener("error", function () {
      pill(pillEl, src.readyState === EventSource.CLOSED ? "down" : "retry");
    });
    Object.keys(handlers).forEach(function (name) {
      src.addEventListener(name, function (e) {
        var data;
        try {
          data = JSON.parse(e.data);
        } catch (err) {
          return;
        }
        handlers[name](data);
      });
    });
    return src;
  }

  // seen remembers the newest row id a feed has shown (key is a
  // string or a function returning one), so a later visit
  // highlights what arrived meanwhile. Storage off: highlights
  // still fade, nothing is remembered.
  function seen(key) {
    function k() { return typeof key === "function" ? key() : key; }
    function read() {
      try {
        var v = localStorage.getItem(k());
        return v === null ? null : +v || 0;
      } catch (err) {
        return null;
      }
    }
    function note(id) {
      try {
        var prev = read();
        if (prev === null || id > prev) localStorage.setItem(k(), String(id));
      } catch (err) { /* not critical */ }
    }
    // live highlights a row until it has been seen, then records it.
    function live(row, idOf) {
      mark(row, function (r) { note(idOf(r)); });
    }
    // markNew highlights the rows newer than the record, max at most
    // (0: no cap). A first visit highlights nothing and starts the
    // record at the newest row.
    function markNew(rows, idOf, max) {
      var prev = read();
      var newest = 0;
      var marked = 0;
      rows.forEach(function (row) {
        var id = idOf(row);
        if (id > newest) newest = id;
        if (prev !== null && id > prev && (!max || marked < max)) {
          live(row, idOf);
          marked++;
        }
      });
      if (prev === null && newest) note(newest);
    }
    return { read: read, note: note, live: live, markNew: markNew };
  }

  document.addEventListener("visibilitychange", function () {
    document.querySelectorAll(".is-live").forEach(arm);
  });
  document.addEventListener("evesynapse:content-will-swap", reset);

  // Live ages: a <time datetime data-live-ago> rewords itself as it
  // ages ("just now", "4 minutes ago"), the same words the server
  // renders (ageText), so a page left open keeps telling the truth.
  // retime moves one to a newer moment, e.g. when a stream says a new
  // sweep landed.
  function ageWords(ms) {
    var s = ms / 1000;
    if (s < 90) return "just now";
    if (s < 3600) { var m = Math.floor(s / 60); return m === 1 ? "1 minute ago" : m + " minutes ago"; }
    if (s < 172800) { var h = Math.floor(s / 3600); return h === 1 ? "1 hour ago" : h + " hours ago"; }
    return Math.floor(s / 86400) + " days ago";
  }
  function tickAge(el) {
    var t = Date.parse(el.getAttribute("datetime"));
    if (!(t > 0)) return;
    var words = ageWords(Math.max(0, Date.now() - t));
    if (el.textContent !== words) el.textContent = words;
  }
  // The 30 second tick runs only while the page shows a live age.
  var ageTimer = 0;
  function tickAges() {
    var els = document.querySelectorAll("time[data-live-ago]");
    els.forEach(tickAge);
    if (els.length && !ageTimer) {
      ageTimer = setInterval(function () { if (!document.hidden) tickAges(); }, 30000);
    } else if (!els.length && ageTimer) {
      clearInterval(ageTimer);
      ageTimer = 0;
    }
  }
  function retime(el, iso) {
    if (!el || !iso) return;
    var next = Date.parse(iso), cur = Date.parse(el.getAttribute("datetime"));
    if (!(next > 0) || (cur > 0 && next <= cur)) return;
    el.setAttribute("datetime", iso);
    var was = el.textContent;
    tickAge(el);
    if (el.textContent !== was) flash(el, "");
  }
  tickAges();
  document.addEventListener("visibilitychange", function () { if (!document.hidden) tickAges(); });
  document.addEventListener("evesynapse:content-ready", tickAges);

  // Changelog version explorer: keep child version selects in sync with
  // the selected release/major/minor without auto-submitting the form.
  function initChangelogExplorer() {
    var form = document.getElementById("cl-explorer");
    var dataEl = document.getElementById("cl-index");
    if (!form || !dataEl || form.dataset.clBound) return;
    form.dataset.clBound = "1";

    var tree;
    try { tree = JSON.parse(dataEl.textContent || "[]"); } catch (e) { return; }
    if (!Array.isArray(tree) || !tree.length) return;

    var relSel = document.getElementById("cl-release");
    var majSel = document.getElementById("cl-major");
    var minSel = document.getElementById("cl-minor");
    var revSel = document.getElementById("cl-rev");
    if (!relSel || !majSel || !minSel || !revSel) return;

    function findByV(list, val) {
      var n = parseInt(val, 10);
      for (var i = 0; i < list.length; i++) {
        if (list[i].v === n) return list[i];
      }
      return list[0] || null;
    }

    function setOptions(sel, items, selectedVal) {
      sel.textContent = "";
      for (var i = 0; i < items.length; i++) {
        var opt = document.createElement("option");
        opt.value = items[i].value;
        opt.textContent = items[i].label;
        if (opt.value === selectedVal) opt.selected = true;
        sel.appendChild(opt);
      }
    }

    function syncRevs(rel, maj, min) {
      var opts = [{ value: "", label: "All revisions" }];
      var revs = (min && min.r) || [];
      for (var i = 0; i < revs.length; i++) {
        opts.push({
          value: String(revs[i]),
          label: "v" + rel.v + "." + maj.v + "." + min.v + "." + revs[i]
        });
      }
      setOptions(revSel, opts, "");
    }

    function syncMinors(rel, maj) {
      var minors = (maj && maj.n) || [];
      var opts = [];
      for (var i = 0; i < minors.length; i++) {
        opts.push({ value: String(minors[i].v), label: String(minors[i].v) });
      }
      var picked = minors[0] || null;
      setOptions(minSel, opts, picked ? String(picked.v) : "");
      syncRevs(rel, maj, picked);
    }

    function syncMajors(rel) {
      var majors = (rel && rel.m) || [];
      var opts = [];
      for (var i = 0; i < majors.length; i++) {
        opts.push({ value: String(majors[i].v), label: String(majors[i].v) });
      }
      var picked = majors[0] || null;
      setOptions(majSel, opts, picked ? String(picked.v) : "");
      syncMinors(rel, picked);
    }

    relSel.addEventListener("change", function () {
      var rel = findByV(tree, relSel.value);
      if (rel) syncMajors(rel);
    });
    majSel.addEventListener("change", function () {
      var rel = findByV(tree, relSel.value);
      var maj = rel && findByV(rel.m || [], majSel.value);
      if (rel && maj) syncMinors(rel, maj);
    });
    minSel.addEventListener("change", function () {
      var rel = findByV(tree, relSel.value);
      var maj = rel && findByV(rel.m || [], majSel.value);
      var min = maj && findByV(maj.n || [], minSel.value);
      if (rel && maj && min) syncRevs(rel, maj, min);
    });
  }
  initChangelogExplorer();
  document.addEventListener("evesynapse:content-ready", initChangelogExplorer);

  // --- Repro Watcher: the item picker -------------------------------
  // The tree shows one row per node — caret, checkbox, name and a
  // selected/total count — and the server renders its all / some /
  // none state. This keeps that state honest live: ticking a category
  // cascades through its subtree, a branch reports indeterminate while
  // half its items are picked, the quick buttons claim the ore
  // families' item rows (compressed by the in-game "Compressed "
  // prefix, legacy "Batch Compressed" included with the plain rows of
  // the group it sits in), and the filter box prunes to matching
  // names with the branches open.
  function rwLeafName(box) {
    var row = box.closest(".rw-leaf");
    return row ? row.textContent.trim().toLowerCase() : "";
  }
  function rwItemsUnder(node) {
    var kids = node.querySelector(":scope > .rw-kids");
    return kids ? Array.prototype.slice.call(kids.querySelectorAll('input[name="items"]')) : [];
  }
  function rwRefresh(tree) {
    var nodes = tree.querySelectorAll(".rw-node");
    for (var i = nodes.length - 1; i >= 0; i--) {
      var node = nodes[i];
      var box = node.querySelector(":scope > .rw-row > .rw-box");
      var badge = node.querySelector(":scope > .rw-row > .rw-count");
      if (!box || !badge) continue;
      var items = rwItemsUnder(node);
      var sel = items.filter(function (b) { return b.checked; }).length;
      box.checked = items.length > 0 && sel === items.length;
      box.indeterminate = sel > 0 && sel < items.length;
      badge.textContent = sel + "/" + items.length;
      node.classList.toggle("rw-all", box.checked);
      node.classList.toggle("rw-part", box.indeterminate);
    }
    Array.prototype.forEach.call(tree.querySelectorAll("[data-rw-family]"), function (btn) {
      var fam = tree.querySelector('.rw-node > .rw-row > .rw-box[value="' + btn.getAttribute("data-rw-family") + '"]');
      var node = fam && fam.closest(".rw-node");
      var targets = node ? rwItemsUnder(node).filter(function (b) {
        var name = rwLeafName(b);
        var comp = name.indexOf("compressed ") === 0 && name.indexOf("batch compressed") !== 0;
        return btn.hasAttribute("data-rw-comp") ? comp : !comp;
      }) : [];
      var all = targets.length > 0 && targets.every(function (b) { return b.checked; });
      btn.setAttribute("aria-pressed", all ? "true" : "false");
    });
  }
  function rwCascade(box, on) {
    var node = box.closest(".rw-node");
    var kids = node && node.querySelector(":scope > .rw-kids");
    if (!kids) return;
    Array.prototype.forEach.call(kids.querySelectorAll('input[name="groups"], input[name="items"]'), function (b) {
      b.checked = on;
      b.indeterminate = false;
    });
  }
  function rwFilter(tree, word) {
    var rows = tree.querySelectorAll(".rw-node, .rw-leaf");
    for (var i = rows.length - 1; i >= 0; i--) {
      var row = rows[i];
      var match = !word || row.textContent.toLowerCase().indexOf(word) !== -1;
      row.classList.toggle("rw-hid", !match);
      var tw = row.classList.contains("rw-node") ? row.querySelector(":scope > .rw-row .rw-tw input") : null;
      if (row.classList.contains("rw-node")) {
        if (row.dataset.rwOpen0 === undefined) row.dataset.rwOpen0 = tw && tw.checked ? "1" : "0";
        if (word && match && tw) tw.checked = true;
        else if (!word && tw) tw.checked = row.dataset.rwOpen0 === "1";
      }
    }
  }
  function initRwTrees(root) {
    Array.prototype.forEach.call(root.querySelectorAll("[data-rw-tree]"), function (tree) {
      if (tree.dataset.rwReady) return;
      tree.dataset.rwReady = "1";
      rwRefresh(tree);
      var filter = tree.querySelector("[data-rw-filter]");
      if (filter) filter.addEventListener("input", function () { rwFilter(tree, filter.value.trim().toLowerCase()); });
    });
  }
  document.addEventListener("change", function (ev) {
    var box = ev.target && ev.target.closest ? ev.target.closest('[data-rw-tree] input[name="groups"], [data-rw-tree] input[name="items"]') : null;
    if (!box) return;
    var tree = box.closest("[data-rw-tree]");
    if (box.name === "groups") rwCascade(box, box.checked);
    box.indeterminate = false;
    rwRefresh(tree);
  });
  document.addEventListener("click", function (ev) {
    var btn = ev.target && ev.target.closest ? ev.target.closest("[data-rw-family], [data-rw-clear]") : null;
    if (!btn) return;
    var tree = btn.closest("[data-rw-tree]");
    if (!tree) return;
    if (btn.hasAttribute("data-rw-clear")) {
      Array.prototype.forEach.call(tree.querySelectorAll('input[name="groups"], input[name="items"]'), function (b) {
        b.checked = false;
        b.indeterminate = false;
      });
    } else {
      var targets = [];
      var fam = tree.querySelector('.rw-node > .rw-row > .rw-box[value="' + btn.getAttribute("data-rw-family") + '"]');
      var node = fam && fam.closest(".rw-node");
      if (node) {
        targets = rwItemsUnder(node).filter(function (b) {
          var name = rwLeafName(b);
          var comp = name.indexOf("compressed ") === 0 && name.indexOf("batch compressed") !== 0;
          return btn.hasAttribute("data-rw-comp") ? comp : !comp;
        });
      }
      var all = targets.length > 0 && targets.every(function (b) { return b.checked; });
      targets.forEach(function (b) { b.checked = !all; });
    }
    rwRefresh(tree);
  });
  initRwTrees(document); // the deferred script runs on the finished markup
  window.EveSynapseContent.onReady(function (root) { initRwTrees(root); });

  // One regional order book at a time. Keep the filters from the rendered
  // comparison even if the user has since edited the settings form.
  var rwBooks = new WeakMap();
  var rwAnchor, rwBook, rwTimer;
  function rwCloseBook() {
    clearTimeout(rwTimer);
    if (!rwBook) return;
    rwAnchor.removeAttribute("aria-describedby");
    rwBook.remove();
    rwBook = rwAnchor = null;
  }
  function rwPositionBook() {
    var rect = rwAnchor.getBoundingClientRect();
    // Clear the whole price so moving the pointer across it never covers it.
    var leftSpace = rect.left - 16;
    rwBook.style.setProperty("--rw-book-available-width", leftSpace >= 440 ? leftSpace + "px" : "100vw - 16px");
    if (leftSpace >= 440) {
      rwBook.style.maxHeight = (window.innerHeight - 16) + "px";
      rwBook.style.left = (rect.left - rwBook.offsetWidth - 8) + "px";
      rwBook.style.top = Math.max(8, Math.min(window.innerHeight - rwBook.offsetHeight - 8,
        rect.top + (rect.height - rwBook.offsetHeight) / 2)) + "px";
      return;
    }
    // Narrow screens need the full viewport width for the order table.
    var below = window.innerHeight - rect.bottom;
    var above = rect.top;
    var down = below >= above;
    rwBook.style.maxHeight = Math.max(100, Math.max(below, above) - 16) + "px";
    rwBook.style.left = Math.max(8, Math.min(window.innerWidth - rwBook.offsetWidth - 8,
      rect.left + (rect.width - rwBook.offsetWidth) / 2)) + "px";
    rwBook.style.top = (down ? rect.bottom + 6 : Math.max(8, rect.top - rwBook.offsetHeight - 6)) + "px";
  }
  function rwOpenBook(button) {
    clearTimeout(rwTimer);
    if (rwAnchor === button) return;
    rwCloseBook();
    rwCloseVTip();
    var row = button.closest("tr");
    var table = row.closest("table");
    var output = Number(button.dataset.outputValue);
    var breakEven = Number(button.dataset.breakEven);
    var side = button.dataset.side === "buy" ? "buy" : "sell";
    var book = document.getElementById("rw-book-template").content.firstElementChild.cloneNode(true);
    var status = book.querySelector(".rw-book-status");
    book.querySelector("strong").textContent = row.dataset.heading;
    // A selected station can fall outside the top ten regional orders.
    // Always show the return on the actual quote as well.
    var quoted = Number(button.textContent.trim().replace(/,/g, ""));
    var source = "Quoted " + side + ": " + button.dataset.place;
    if (output > 0 && quoted > 0) {
      source += " · Profit " + ((breakEven - quoted) / output * 100).toFixed(2) + "%";
    }
    book.querySelector(".rw-book-source").textContent = source;
    status.textContent = "Loading regional " + side + " orders…";
    rwAnchor = button;
    rwBook = book;
    document.body.appendChild(book);
    button.setAttribute("aria-describedby", book.id);
    rwPositionBook();

    var cached = rwBooks.get(button);
    if (!cached || cached.until < Date.now()) {
      var params = new URLSearchParams({ region: row.dataset.region, type: row.dataset.type, side: side });
      table.dataset.bands.trim().split(/\s+/).forEach(function (band) { params.append("security", band); });
      cached = {
        until: Date.now() + 60000,
        request: fetch("/market/repro-watcher/orders?" + params).then(function (response) {
          if (!response.ok) throw new Error("Order book unavailable");
          return response.json();
        })
      };
      rwBooks.set(button, cached);
    }
    cached.request.then(function (data) {
      if (rwBook !== book) return;
      var selected = table.dataset.places.trim().split(/\s+/);
      var body = book.querySelector("tbody");
      data.orders.forEach(function (order) {
        var tr = body.insertRow();
        var picked = selected.includes(String(order.location));
        if (picked) tr.className = "rw-selected";
        tr.insertCell().textContent = (picked ? "★ " : "") + order.station;
        tr.insertCell().textContent = order.price;
        tr.insertCell().textContent = order.quantity;
        tr.insertCell().textContent = order.total;
        var profit = (breakEven - order.unit_price) / output * 100;
        tr.insertCell().textContent = output > 0 && Number.isFinite(profit) ? profit.toFixed(2) + "%" : "—";
      });
      book.querySelector("table").hidden = !data.orders.length;
      status.textContent = data.orders.length
        ? "Top regional " + side + " orders · " + data.updated + (table.dataset.places ? " · ★ Selected station" : "")
        : "No recent matching " + side + " orders in the regional snapshot.";
      rwPositionBook();
    }).catch(function () {
      rwBooks.delete(button);
      if (rwBook !== book) return;
      status.textContent = "Could not load regional orders. Try again.";
      rwPositionBook();
    });
  }
  document.addEventListener("pointerover", function (ev) {
    if (ev.pointerType === "touch") return;
    if (rwBook && rwBook.contains(ev.target)) clearTimeout(rwTimer);
    if (!ev.target.matches(".rw-price")) return;
    clearTimeout(rwTimer);
    rwTimer = setTimeout(function () { rwOpenBook(ev.target); }, 160);
  });
  document.addEventListener("pointerout", function (ev) {
    if (ev.pointerType === "touch") return;
    if (ev.target.matches(".rw-price") || (rwBook && rwBook.contains(ev.target) && !rwBook.contains(ev.relatedTarget))) {
      clearTimeout(rwTimer);
      rwTimer = setTimeout(rwCloseBook, 160);
    }
  });

  // Value/unit breakdown: clone the row's sibling template onto the
  // body, then place it above or below the trigger inside the viewport.
  // It mirrors the order book's hover, focus, touch and dismiss rules.
  var rwVTip, rwVTipAnchor, rwVTipTimer;
  function rwCloseVTip() {
    clearTimeout(rwVTipTimer);
    if (!rwVTip) return;
    rwVTipAnchor.removeAttribute("aria-describedby");
    rwVTip.remove();
    rwVTip = rwVTipAnchor = null;
  }
  function rwPositionVTip() {
    if (!rwVTip || !rwVTipAnchor) return;
    var rect = rwVTipAnchor.getBoundingClientRect();
    var pad = 8, gap = 6;
    var vw = window.innerWidth, vh = window.innerHeight;
    var w = rwVTip.offsetWidth, h = rwVTip.offsetHeight;
    var top;
    if (rect.bottom + gap + h <= vh - pad) top = rect.bottom + gap;
    else if (rect.top - gap - h >= pad) top = rect.top - gap - h;
    else top = Math.max(pad, Math.min(vh - h - pad, rect.bottom + gap));
    var left = Math.max(pad, Math.min(vw - w - pad, rect.left + (rect.width - w) / 2));
    rwVTip.style.left = left + "px";
    rwVTip.style.top = Math.max(pad, top) + "px";
  }
  function rwOpenVTip(trigger) {
    clearTimeout(rwVTipTimer);
    if (rwVTipAnchor === trigger) return;
    rwCloseBook();
    rwCloseVTip();
    var tpl = trigger.nextElementSibling;
    if (!tpl || tpl.tagName !== "TEMPLATE" || !tpl.content) return;
    var tip = tpl.content.firstElementChild.cloneNode(true);
    if (!tip) return;
    tip.id = "rw-vtip";
    rwVTipAnchor = trigger;
    rwVTip = tip;
    document.body.appendChild(tip);
    trigger.setAttribute("aria-describedby", tip.id);
    rwPositionVTip();
  }
  document.addEventListener("pointerover", function (ev) {
    if (ev.pointerType === "touch") return;
    var trigger = ev.target.closest ? ev.target.closest("[data-rw-vtip]") : null;
    if (trigger) {
      clearTimeout(rwVTipTimer);
      rwVTipTimer = setTimeout(function () { rwOpenVTip(trigger); }, 140);
      return;
    }
    if (rwVTip && rwVTip.contains(ev.target)) clearTimeout(rwVTipTimer);
  });
  document.addEventListener("pointerout", function (ev) {
    if (ev.pointerType === "touch") return;
    var trigger = ev.target.closest ? ev.target.closest("[data-rw-vtip]") : null;
    if (!trigger) {
      if (rwVTip && rwVTip.contains(ev.target) && !rwVTip.contains(ev.relatedTarget)) {
        clearTimeout(rwVTipTimer);
        rwVTipTimer = setTimeout(rwCloseVTip, 160);
      }
      return;
    }
    if (rwVTip && ev.relatedTarget && rwVTip.contains(ev.relatedTarget)) return;
    clearTimeout(rwVTipTimer);
    rwVTipTimer = setTimeout(rwCloseVTip, 160);
  });

  function rwActivatePrice(ev) {
    var price = ev.target.closest ? ev.target.closest(".rw-price") : null;
    if (price) rwOpenBook(price);
    else if (rwBook && !rwBook.contains(ev.target)) rwCloseBook();
    var trigger = ev.target.closest ? ev.target.closest("[data-rw-vtip]") : null;
    if (trigger) rwOpenVTip(trigger);
    else if (rwVTip && !rwVTip.contains(ev.target)) rwCloseVTip();
  }
  document.addEventListener("focusin", rwActivatePrice);
  document.addEventListener("click", rwActivatePrice);
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    rwCloseBook();
    rwCloseVTip();
  });
  document.addEventListener("scroll", function (ev) {
    if (rwBook && !rwBook.contains(ev.target)) rwCloseBook();
    if (rwVTip && !rwVTip.contains(ev.target)) rwCloseVTip();
  }, true);
  window.addEventListener("resize", function () { rwCloseBook(); rwCloseVTip(); });
  document.addEventListener("evesynapse:content-will-swap", function () { rwCloseBook(); rwCloseVTip(); });

  window.esLive = { mark: mark, settle: settle, drop: drop, reset: reset, flash: flash, pill: pill, stream: stream, seen: seen, retime: retime };
})();
