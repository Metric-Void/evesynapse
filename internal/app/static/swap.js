// EveSynapse persistent shell: internal navigations swap only the
// <main> content instead of reloading the whole document. The shell
// (sidebar, top bar, footer) renders once and is never touched;
// every behavior below degrades to a plain full navigation, so with
// JavaScript disabled (or when anything is off) the site works
// exactly as before: links stay real links and every page is still
// server-rendered.
//
// What qualifies for a swap (see shouldSwapClick): an unmodified
// left-click on a same-origin link with no target/download marker.
// A swap adopts whatever the fetched page carries that the shell
// lacks, its page stylesheet (the fetched <head> does not survive
// a <main>-only swap, so its links are re-created in the shell's
// head and pruned again when a later page does not carry them) and
// its page scripts (loaded in document order against the
// swapped-in content, before the content-ready event a full load
// would follow them with). Pages that redirect (an expired session
// bounces to /), pages without a <main>, auto-refresh pages, and
// pages whose assets fail to load always fall back to a full
// navigation, a failed swap must never strand anyone on stale,
// half-styled or inert content.
(function () {
  "use strict";

  // Link targets that always load whole: the fitting simulator and
  // saved fits (fit.js holds the editor's state in its one-time
  // closure and never reboots on content-ready, so a swapped-in
  // editor would sit inert), the SSO round-trips, and the character
  // switch (the shell's account area changes identity with it).
  var SWAP_DENY_EXACT = ["/fittings/"];
  var SWAP_DENY_PREFIX = ["/fittings/saved", "/auth/", "/characters/switch"];

  // Prefetch skips more than clicks do: the auto-refresh page
  // always falls back to a full load, so rendering it ahead of
  // time is a wasted server render. Clicks on it still work
  // through the normal fallback. The character switch is here
  // too: it changes who the session acts as, so it must never
  // run speculatively on a hover.
  var PREFETCH_DENY_PREFIX = ["/admin/sync/", "/characters/switch"];

  // Scripts the shell always carries. A fetched page needing
  // anything else (plan.js, map.js, push.js) has it adopted by the
  // swap; the shell set is listed so adoption never asks for a
  // script that is definitionally already running.
  var SHELL_SCRIPTS = ["/static/boot.js", "/static/app.js", "/static/swap.js"];

  function normalizePath(path) {
    if (!path) return "/";
    if (path.charAt(0) !== "/") return path;
    if (path.length > 1 && path.charAt(path.length - 1) === "/") {
      return path.slice(0, -1);
    }
    return path;
  }

  function deniedPrefetch(path) {
    var p = normalizePath(path);
    for (var i = 0; i < PREFETCH_DENY_PREFIX.length; i++) {
      var pre = PREFETCH_DENY_PREFIX[i];
      if (p === normalizePath(pre) || p.indexOf(pre) === 0) return true;
    }
    return false;
  }

  function deniedTarget(path) {
    var p = normalizePath(path);
    for (var i = 0; i < SWAP_DENY_EXACT.length; i++) {
      if (p === SWAP_DENY_EXACT[i] || p === normalizePath(SWAP_DENY_EXACT[i])) return true;
    }
    for (var j = 0; j < SWAP_DENY_PREFIX.length; j++) {
      var pre = SWAP_DENY_PREFIX[j];
      if (p === normalizePath(pre) || p.indexOf(pre) === 0) return true;
    }
    return false;
  }

  // Pure: does this click qualify for a content swap? The argument
  // is plain data (no DOM), so the rule stays unit-testable:
  //   { button, metaKey, ctrlKey, shiftKey, altKey, target,
  //     download, noSwap, sameOrigin, hashOnly, path }
  function shouldSwapClick(c) {
    if (!c || c.button !== 0) return false;
    if (c.metaKey || c.ctrlKey || c.shiftKey || c.altKey) return false;
    if (c.target && c.target !== "_self") return false;
    if (c.download || c.noSwap) return false;
    if (!c.sameOrigin || c.hashOnly) return false;
    if (!c.path || deniedTarget(c.path)) return false;
    return true;
  }

  // Pure: given a fetch outcome, swap or load whole? r is
  //   { ok, redirected, hasMain, autorefresh }
  // Returns "" when the swap may proceed, else a short reason.
  // The assets a page needs are not a fallback question: the swap
  // adopts them, and only an asset that fails to load falls back,
  // at load time.
  function checkSwapResponse(r) {
    if (!r || !r.ok) return "bad-status";
    if (r.redirected) return "redirected";
    if (!r.hasMain) return "no-main";
    if (r.autorefresh) return "autorefresh";
    return "";
  }

  // Pure: one comparison form for a script src. Both the
  // fetched page's list and the live document's list run through
  // this, so a script present on both sides always cancels out,
  // including absolute cross-origin URLs, whose pathname form
  // would otherwise never equal the raw src.
  function scriptKey(src) {
    var raw = src || "";
    var base = "https://localhost/";
    if (typeof window !== "undefined" && window.location && window.location.href) {
      base = window.location.href;
    }
    try {
      return new URL(raw, base).pathname;
    } catch (e) {
      return raw.split("?")[0];
    }
  }

  // Pure: pathnames the fetched page needs that are not loaded now
  // and not part of the shell itself.
  function scriptsMissing(needed, loaded) {
    var seen = {};
    var i;
    for (i = 0; i < loaded.length; i++) seen[scriptKey(loaded[i])] = true;
    for (i = 0; i < SHELL_SCRIPTS.length; i++) seen[scriptKey(SHELL_SCRIPTS[i])] = true;
    var out = [];
    for (i = 0; i < needed.length; i++) {
      var key = scriptKey(needed[i]);
      // Edge-injected scripts (Rocket Loader, the challenge
      // platform) ride along in the fetched HTML but are never
      // in the live document, the loader takes its own tag back
      // out once it has run, and they are not the page's to
      // load. Counting them here failed every swap.
      if (key.indexOf("/cdn-cgi/") === 0) continue;
      if (!seen[key] && out.indexOf(key) === -1) out.push(key);
    }
    return out;
  }

  // Pure: the stylesheets a fetched page carries that the live
  // document does not. needed entries are { path } objects (or
  // plain path strings); loaded is a list of hrefs/pathnames in
  // any form, both sides run through scriptKey, so the versioned
  // ?v= href and the bare pathname compare equal. Edge-injected
  // sheets are never a page requirement, mirroring scriptsMissing.
  function stylesMissing(needed, loaded) {
    var seen = {};
    var i;
    for (i = 0; i < loaded.length; i++) seen[scriptKey(loaded[i])] = true;
    var out = [];
    for (i = 0; i < needed.length; i++) {
      var item = needed[i];
      var key = scriptKey(item && item.path ? item.path : item);
      if (!key || key.indexOf("/cdn-cgi/") === 0) continue;
      if (seen[key]) continue;
      seen[key] = true;
      out.push(item);
    }
    return out;
  }

  // Pure: pick the sidebar link to mark active for path. Exact
  // matches win; otherwise the longest href that is a whole path
  // segment prefix of the target.
  function bestNavHref(hrefs, path) {
    var want = normalizePath(path);
    var i, h;
    for (i = 0; i < hrefs.length; i++) {
      if (normalizePath(hrefs[i]) === want) return hrefs[i];
    }
    var best = null;
    for (i = 0; i < hrefs.length; i++) {
      h = normalizePath(hrefs[i]);
      if (h === "/") continue;
      if (want.indexOf(h) === 0 && (want.length === h.length || want.charAt(h.length) === "/")) {
        if (!best || h.length > normalizePath(best).length) best = hrefs[i];
      }
    }
    return best;
  }

  // Pure: skip prefetching on metered or very slow connections.
  function isSlowConnection(conn) {
    if (!conn) return false;
    if (conn.saveData) return true;
    var t = conn.effectiveType || "";
    return t === "slow-2g" || t === "2g";
  }

  // An image carrying data-fallback-src trades its src for the
  // fallback, exactly once: the attribute comes off as the src
  // goes on, so a fallback that also fails cannot loop. The
  // argument is element-shaped (getAttribute / removeAttribute /
  // src), so the rule stays unit-testable without a DOM.
  function applyImgFallback(img) {
    if (!img || typeof img.getAttribute !== "function") return false;
    var fb = img.getAttribute("data-fallback-src");
    if (!fb) return false;
    img.removeAttribute("data-fallback-src");
    img.src = fb;
    return true;
  }

  // Pure: has this image already finished loading, and failed?
  // A completed image holding no pixels will never fire another
  // event worth waiting for, so it is swept rather than listened
  // for.
  function imgSettledFailed(img) {
    return !!img && img.complete === true && img.naturalWidth === 0;
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = {
      shouldSwapClick: shouldSwapClick,
      checkSwapResponse: checkSwapResponse,
      scriptKey: scriptKey,
      scriptsMissing: scriptsMissing,
      stylesMissing: stylesMissing,
      bestNavHref: bestNavHref,
      normalizePath: normalizePath,
      isSlowConnection: isSlowConnection,
      applyImgFallback: applyImgFallback,
      imgSettledFailed: imgSettledFailed,
      deniedTarget: deniedTarget,
      deniedPrefetch: deniedPrefetch,
      landingFor: landingFor
    };
  }

  if (typeof document === "undefined" || typeof window === "undefined") return;
  if (!window.fetch || !window.DOMParser || !window.history || !window.history.pushState) return;
  var main = document.getElementById("main-content");
  if (!main) return;
  main.setAttribute("tabindex", "-1");

  // The document the shell is currently showing, fragment aside.
  // A fragment-only history move (an in-page anchor such as a
  // "jump to bottom" link, or back/forward across one) is the
  // browser's own business: the content is already on screen, and
  // swapping it in again would repaint the page and throw the
  // scroll back to the top.
  var docURL = window.location.href.split("#")[0];

  // Modal backdrops are position: fixed, and a backdrop-filter
  // ancestor (the glass page wrapper) becomes their containing
  // block, shrinking them from the viewport to the wrapper. They
  // live at body level instead, where fixed means the viewport:
  // hoisted on first load and after every swap (the incoming
  // page's backdrops arrive inside the swapped markup), and the
  // outgoing page's hoisted backdrops are dropped as it leaves.
  function hoistNodes(found) {
    for (var i = 0; i < found.length; i++) {
      var el = found[i];
      if (el.parentNode !== document.body) {
        el.setAttribute("data-hoisted", "1");
        document.body.appendChild(el);
      }
    }
  }
  function hoistModals(root) {
    hoistNodes(root.querySelectorAll(".modal-backdrop"));
    hoistNodes(root.querySelectorAll("dialog.share-modal"));
  }
  function dropNodes(stale) {
    for (var i = 0; i < stale.length; i++) {
      if (stale[i].open && typeof stale[i].close === "function") stale[i].close();
      stale[i].parentNode.removeChild(stale[i]);
    }
  }
  function dropHoistedModals() {
    dropNodes(document.querySelectorAll("body > .modal-backdrop[data-hoisted]"));
    dropNodes(document.querySelectorAll("body > dialog.share-modal[data-hoisted]"));
  }

  // Image fallbacks: EVE's image server answers a render only
  // for types that have one, so a page leads with the render and
  // names the icon in data-fallback-src (the item page's art
  // tile). A resource error does not bubble, so the listener
  // sits in the capture phase; images that already failed
  // before this script ran are swept once here. Templates
  // cannot do this themselves, the CSP allows no inline event
  // handlers, which is why the swap lives here.
  document.addEventListener("error", function (ev) {
    var t = ev.target;
    if (t && t.tagName === "IMG") applyImgFallback(t);
  }, true);
  var fallbackImgs = document.querySelectorAll("img[data-fallback-src]");
  for (var fi = 0; fi < fallbackImgs.length; fi++) {
    if (imgSettledFailed(fallbackImgs[fi])) applyImgFallback(fallbackImgs[fi]);
  }

  // The shell owns scroll: the browser's own restoration would
  // fight the swap (a second jump after the paint), so it stays
  // off while the swapper is active.
  try {
    window.history.scrollRestoration = "manual";
  } catch (e) { /* older engines: the swap still lands */ }

  var reducedMotion = window.matchMedia &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  // Fetched-page cache: prefetch fills it, history revisits read
  // it. Small and short-lived: at most 24 entries, 60 seconds each.
  var pageCache = {};
  var pageCacheOrder = [];
  var cacheEpoch = 0; // bumped on content-mutated; older prefetches must not repopulate it
  function cacheGet(url) {
    var hit = pageCache[url];
    if (!hit) return null;
    if (Date.now() - hit.at > 60000) {
      delete pageCache[url];
      return null;
    }
    return hit;
  }
  function cachePut(url, entry) {
    if (!pageCache[url]) {
      pageCacheOrder.push(url);
      while (pageCacheOrder.length > 24) {
        delete pageCache[pageCacheOrder.shift()];
      }
    }
    entry.at = Date.now();
    pageCache[url] = entry;
  }

  // A page that changes server state without navigating (the
  // home customize saves post their layout and stay put) says
  // so here: every cached copy predates the change, so the
  // cache empties instead of a later swap painting the stale
  // page back over the saved one.
  document.addEventListener("evesynapse:content-mutated", function () {
    pageCache = {};
    pageCacheOrder = [];
    cacheEpoch++;
    // A prefetch still in flight fetched the pre-mutation page. Drop
    // it so a later open starts a fresh render instead of adopting it.
    inflight = {};
  });

  // url -> Promise while a prefetch is running. A navigation that
  // starts before the prefetch settles joins this render instead of
  // asking the server to render the same page a second time; heavy
  // pages (Pipelines) otherwise pay for a hover render and a click
  // render at once.
  var inflight = {};
  var navPending = {}; // url -> true while a real navigation fetch runs
  var navController = null; // AbortController for the live navigation
  var navSeq = 0; // bumped per navigation; stale swaps stop quietly

  // A document's external scripts as { path, src }, in document
  // order: path is the comparison form, src the literal attribute
  // an adopted <script> must carry (version query included).
  function pageScripts(doc) {
    var out = [];
    if (!doc || !doc.querySelectorAll) return out;
    var tags = doc.querySelectorAll("script[src]");
    for (var i = 0; i < tags.length; i++) {
      var src = (tags[i].getAttribute && tags[i].getAttribute("src")) || tags[i].src || "";
      var path = scriptKey(src);
      if (path) out.push({ path: path, src: src });
    }
    return out;
  }

  // The sub-nav bar lives in the page shell, outside the swapped
  // main, so a swap carries the incoming page's bar with it and
  // transplants it beside the sidebar re-marking. A document with
  // no bar at all (an error page's shape) reports null and the
  // current bar stays.
  function subnavHTML(doc) {
    if (!doc || !doc.querySelector) return null;
    var bar = doc.querySelector(".page-shell > .subnav");
    return bar ? bar.innerHTML : null;
  }

  // Which menu the server lit for a document: its section and the
  // link marked in the sidebar (the phone bar reads its mark back off
  // the sidebar on content-ready). A page listed under
  // two sections (Doctrines sits under Corporation and Fleets) is lit
  // where the server put it, which the address alone cannot tell.
  function navMarks(doc) {
    if (!doc || !doc.querySelector) return null;
    var side = doc.querySelector(".sidenav");
    if (!side) return null;
    var link = side.querySelector(".menu a.active, a.navlink.active");
    return {
      section: side.getAttribute("data-section") || "",
      href: link ? link.getAttribute("href") : ""
    };
  }

  // A document's stylesheet links as { href, path, media }, in
  // document order, the page assets a <main>-only swap would
  // otherwise throw away with the fetched <head>.
  function pageStyles(doc) {
    var out = [];
    if (!doc || !doc.querySelectorAll) return out;
    var links = doc.querySelectorAll('link[rel="stylesheet"]');
    for (var i = 0; i < links.length; i++) {
      var href = (links[i].getAttribute && links[i].getAttribute("href")) || links[i].href || "";
      var path = scriptKey(href);
      if (!path || path.indexOf("/cdn-cgi/") === 0) continue;
      out.push({
        href: href, path: path,
        media: (links[i].getAttribute && links[i].getAttribute("media")) || ""
      });
    }
    return out;
  }

  function loadedScriptPathnames() {
    return pageScripts(document).map(function (s) { return s.path; });
  }

  // ---------- asset adoption ----------

  // A page asset the shell waits on gets this long; past it the
  // swap gives up and the browser loads the page in full.
  var ASSET_LOAD_TIMEOUT_MS = 6000;

  // The stylesheets the document booted with, captured lazily at
  // the first adoption, while the live document is still the boot
  // one. Together with the sheets the swap itself adopts, they
  // mark the links the swap may prune: a link that appears any
  // other way (an edge injection, another script's doing) is not
  // the swap's to remove.
  var bootStylePaths = null;
  function liveStyleLinks() {
    var head = document.head;
    if (!head || !head.querySelectorAll) return [];
    return head.querySelectorAll('link[rel="stylesheet"]');
  }
  function loadedStylePaths() {
    var out = [];
    var links = liveStyleLinks();
    for (var i = 0; i < links.length; i++) {
      var href = (links[i].getAttribute && links[i].getAttribute("href")) || links[i].href || "";
      var p = scriptKey(href);
      if (p) out.push(p);
    }
    return out;
  }
  function ensureBootStyles() {
    if (!bootStylePaths) bootStylePaths = loadedStylePaths();
    return bootStylePaths;
  }

  function loadStylesheet(style) {
    return new Promise(function (resolve, reject) {
      var el = document.createElement("link");
      el.rel = "stylesheet";
      el.href = style.href;
      if (style.media) el.media = style.media;
      el.setAttribute("data-swap-style", style.path);
      var done = false;
      var timer = setTimeout(function () {
        if (!done) { done = true; reject(new Error("stylesheet timeout")); }
      }, ASSET_LOAD_TIMEOUT_MS);
      el.onload = function () { if (!done) { done = true; clearTimeout(timer); resolve(); } };
      el.onerror = function () { if (!done) { done = true; clearTimeout(timer); reject(new Error("stylesheet failed")); } };
      // Page sheets sit before phone.css in a full load's head;
      // an adopted sheet takes the same seat, so the cascade
      // resolves exactly as the server rendered it.
      var phone = null;
      var links = liveStyleLinks();
      for (var i = 0; i < links.length; i++) {
        var href = (links[i].getAttribute && links[i].getAttribute("href")) || links[i].href || "";
        if (scriptKey(href) === "/static/phone.css") { phone = links[i]; break; }
      }
      if (phone && phone.parentNode) phone.parentNode.insertBefore(el, phone);
      else document.head.appendChild(el);
    });
  }

  // adoptStyles(styles): load every sheet the page carries that
  // the live document lacks, and wait for them, the swap paints
  // only once the new page's styles are in, so it never flashes
  // unstyled. Rejects when a sheet fails or stalls.
  function adoptStyles(styles) {
    ensureBootStyles();
    var missing = stylesMissing(styles || [], loadedStylePaths());
    if (!missing.length) return Promise.resolve();
    return Promise.all(missing.map(loadStylesheet));
  }

  // pruneStyles(styles): drop the sheets the incoming page does
  // not carry, adopted ones and the boot page's own alike. The
  // shell's sheets survive every prune because every page's head
  // lists them; a page sheet (the killboard's, the map's) leaves
  // with its page, so the shell does not accumulate every sheet
  // it has ever shown. Runs after the paint, so the outgoing page
  // keeps its styles through the transition that carries it away.
  function pruneStyles(styles) {
    var keep = {};
    var i, k;
    var wanted = styles || [];
    for (i = 0; i < wanted.length; i++) {
      k = scriptKey(wanted[i] && wanted[i].path ? wanted[i].path : wanted[i]);
      if (k) keep[k] = true;
    }
    var boot = {};
    var bootPaths = ensureBootStyles();
    for (i = 0; i < bootPaths.length; i++) boot[bootPaths[i]] = true;
    var links = liveStyleLinks();
    for (i = 0; i < links.length; i++) {
      var adopted = links[i].getAttribute ? links[i].getAttribute("data-swap-style") : null;
      var href = (links[i].getAttribute && links[i].getAttribute("href")) || links[i].href || "";
      var path = adopted || scriptKey(href);
      if (!path || keep[path]) continue;
      if (adopted || boot[path]) links[i].remove();
    }
  }

  function loadScript(item) {
    return new Promise(function (resolve, reject) {
      var el = document.createElement("script");
      el.src = item.src;
      el.async = false; // run in the order the page lists them
      var done = false;
      var timer = setTimeout(function () {
        if (!done) { done = true; reject(new Error("script timeout")); }
      }, ASSET_LOAD_TIMEOUT_MS);
      el.onload = function () { if (!done) { done = true; clearTimeout(timer); resolve(); } };
      el.onerror = function () { if (!done) { done = true; clearTimeout(timer); reject(new Error("script failed")); } };
      (document.body || document.head).appendChild(el);
    });
  }

  // adoptScripts(scripts): load the page scripts the shell has
  // not got, one at a time in document order. Runs after the
  // paint, against the swapped-in content: a page script's
  // one-time initialization sees its own page, exactly as on a
  // full load, and the content-ready dispatch that follows it
  // reboots the ones that listen for it. Rejects when a script
  // fails or stalls. Scripts are never unloaded, once adopted,
  // a script stays for the session and scriptsMissing simply
  // stops asking for it.
  function adoptScripts(scripts) {
    var list = scripts || [];
    var missing = scriptsMissing(
      list.map(function (s) { return s.path; }),
      loadedScriptPathnames());
    if (!missing.length) return Promise.resolve();
    var byPath = {};
    for (var i = 0; i < list.length; i++) {
      if (!byPath[list[i].path]) byPath[list[i].path] = list[i];
    }
    var chain = Promise.resolve();
    missing.forEach(function (path) {
      chain = chain.then(function () { return loadScript(byPath[path]); });
    });
    return chain;
  }

  function fetchPage(url, signal, prefetching) {
    var headers = { "Accept": "text/html" };
    // A prefetch says so: the server then counts no view, marks no
    // guess or foresight target opened, and queues nothing at
    // viewed priority. Only a committed navigation counts.
    if (prefetching) headers["X-Swap-Prefetch"] = "1";
    var init = {
      credentials: "same-origin",
      headers: headers
    };
    if (signal) init.signal = signal;
    return window.fetch(url, init).then(function (resp) {
      var text = function () { return resp.text(); };
      if (!resp.ok) {
        return text().then(function () {
          return { reason: checkSwapResponse({ ok: false }) };
        });
      }
      if (resp.redirected) {
        return { reason: checkSwapResponse({ ok: true, redirected: true }) };
      }
      return text().then(function (html) {
        var doc;
        try {
          doc = new DOMParser().parseFromString(html, "text/html");
        } catch (e) {
          return { reason: "unparseable" };
        }
        var next = doc.getElementById("main-content");
        var body = doc.body;
        var reason = checkSwapResponse({
          ok: true,
          redirected: false,
          hasMain: !!next,
          autorefresh: !!(body && body.getAttribute("data-autorefresh"))
        });
        if (reason) return { reason: reason };
        var titleEl = doc.querySelector("title");
        return {
          main: next.innerHTML,
          subnav: subnavHTML(doc),
          nav: navMarks(doc),
          title: titleEl ? titleEl.textContent : "",
          styles: pageStyles(doc),
          scripts: pageScripts(doc)
        };
      });
    });
  }

  function lightBranch(branch) {
    if (!branch) return;
    branch.classList.add("active");
    if (document.documentElement.getAttribute("data-nav") !== "rail") {
      branch.open = true;
    }
  }

  // Marks the sidebar for the page just painted:
  // as the server lit them when the entry carries its marks, else by
  // the address (an entry cached before marks existed).
  function syncActiveNav(path, marks) {
    var sidebar = document.getElementById("site-nav");
    if (!sidebar) return;
    var side = sidebar.querySelector(".sidenav");
    var links = sidebar.querySelectorAll(".sidenav a[href]");
    var hrefs = [];
    for (var i = 0; i < links.length; i++) hrefs.push(links[i].getAttribute("href") || "");
    for (var j = 0; j < links.length; j++) {
      links[j].classList.remove("active");
    }
    var branches = sidebar.querySelectorAll(".sidenav details.branch");
    for (var k = 0; k < branches.length; k++) branches[k].classList.remove("active");
    if (marks && marks.section) {
      if (side) side.setAttribute("data-section", marks.section);
      var home = null;
      for (var b = 0; b < branches.length; b++) {
        if (branches[b].getAttribute("data-nav-category") === marks.section) home = branches[b];
      }
      lightBranch(home);
      var scope = home ? home.querySelectorAll("a[href]") : sidebar.querySelectorAll(".sidenav a.navlink[href]");
      for (var n = 0; n < scope.length; n++) {
        if (marks.href && scope[n].getAttribute("href") === marks.href) {
          scope[n].classList.add("active");
          break;
        }
      }
      return;
    }
    var match = bestNavHref(hrefs, path);
    if (!match) return;
    for (var m = 0; m < links.length; m++) {
      if (links[m].getAttribute("href") === match) {
        links[m].classList.add("active");
        lightBranch(links[m].closest ? links[m].closest("details.branch") : null);
        break;
      }
    }
  }

  // ---------- swap motion ----------

  // A forward swap moves the way the polished sites do: the new
  // page's blocks draw in one after another while the content
  // column eases from the old page's height to the new one's,
  // so the footer rides to its new place instead of jumping
  // there. Nothing is ever snapshotted, so the glass stays live
  // and blurred for the whole move. History restores and
  // reduced-motion readers swap instantly, as before.
  var GLIDE_MS = 480;
  var DRAW_MS = 210;
  var DRAW_STAGGER_MS = 28;
  var DRAW_MAX_DELAY_MS = 280;
  var motionAnims = [];
  var motionLock = false;

  function stopMotion() {
    for (var i = 0; i < motionAnims.length; i++) {
      try { motionAnims[i].cancel(); } catch (e) { /* already gone */ }
    }
    motionAnims = [];
    if (motionLock) {
      motionLock = false;
      main.style.height = "";
      main.style.overflow = "";
    }
  }

  // The blocks that draw in: the content's top-level elements.
  // A page that wraps everything in one shell element draws in
  // by the shell's children instead, so a wrapped page staggers
  // the same way a flat one does. The page body and the .l-page
  // wrapper inside it are never blocks themselves: the body hangs
  // from the bar above it, so sliding either would pull the
  // column away from that connection for the whole draw-in. Their
  // children draw in instead; the shell stays pinned at the
  // connection and the height glide below draws the column in
  // downward from it, sliding the footer as it goes.
  function drawBlocks() {
    var kids = [];
    var i, el;
    // Shells expand recursively, however deep the page nests
    // them (main > .page-body > .l-page is the usual chain).
    function collect(node, out) {
      if (node.tagName === "SCRIPT" || node.tagName === "STYLE" || node.tagName === "TEMPLATE") return;
      if (node.classList && (node.classList.contains("page-body") || node.classList.contains("l-page"))) {
        for (var j = 0; j < node.children.length; j++) collect(node.children[j], out);
        return;
      }
      out.push(node);
    }
    for (i = 0; i < main.children.length; i++) collect(main.children[i], kids);
    if (kids.length === 1 && kids[0].children.length >= 3) {
      var inner = [];
      for (i = 0; i < kids[0].children.length; i++) {
        el = kids[0].children[i];
        if (el.tagName === "SCRIPT" || el.tagName === "STYLE" || el.tagName === "TEMPLATE") continue;
        inner.push(el);
      }
      if (inner.length >= 3) kids = inner;
    }
    return kids.slice(0, 12);
  }

  function trackMotion(anim, onfinish) {
    motionAnims.push(anim);
    anim.onfinish = function () {
      if (onfinish) onfinish();
      try { anim.cancel(); } catch (e) { /* already gone */ }
    };
  }

  // startMotion(fromH): the new content is already painted.
  // Ease the column from the outgoing page's height to the
  // painted page's natural height while its blocks draw in.
  // The height lock releases when the glide lands, so anything
  // the page grows afterwards (a late widget) just takes its
  // space instead of being clipped by a stale lock.
  function startMotion(fromH) {
    var toH = main.offsetHeight;
    var blocks = drawBlocks();
    var i, anim;
    for (i = 0; i < blocks.length; i++) {
      anim = blocks[i].animate(
        [{ opacity: 0, transform: "translateY(14px)" }, { opacity: 1, transform: "translateY(0px)" }],
        {
          duration: DRAW_MS,
          delay: Math.min(i * DRAW_STAGGER_MS, DRAW_MAX_DELAY_MS),
          easing: "cubic-bezier(0.22, 0.8, 0.32, 1)",
          fill: "both"
        });
      trackMotion(anim);
    }
    if (!fromH || Math.abs(toH - fromH) < 2) return;
    motionLock = true;
    main.style.height = fromH + "px";
    main.style.overflow = "hidden";
    void main.offsetHeight;
    anim = main.animate(
      [{ height: fromH + "px" }, { height: toH + "px" }],
      { duration: GLIDE_MS, easing: "cubic-bezier(0.3, 0.7, 0.3, 1)", fill: "both" });
    trackMotion(anim, function () {
      motionLock = false;
      main.style.height = "";
      main.style.overflow = "";
    });
  }

  function applySwapped(url, entry, push) {
    // Inspector navigation must not rebuild a sorted/filtered contract list.
    var contractTable = null, contractFilter = "";
    try {
      var before = new URL(docURL, window.location.href), after = new URL(url, window.location.href);
      var beforePicked = before.searchParams.get("contract"), afterPicked = after.searchParams.get("contract");
      before.searchParams.delete("contract"); after.searchParams.delete("contract");
      if (!before.searchParams.has("scope") && before.searchParams.has("character")) {
        before.searchParams.set("scope", before.searchParams.get("character"));
        before.searchParams.delete("character");
      }
      if (!after.searchParams.has("scope") && after.searchParams.has("character")) {
        after.searchParams.set("scope", after.searchParams.get("character"));
        after.searchParams.delete("character");
      }
      if (before.searchParams.get("scope") === "all") before.searchParams.delete("scope");
      if (after.searchParams.get("scope") === "all") after.searchParams.delete("scope");
      before.searchParams.sort(); after.searchParams.sort();
      if (before.pathname === "/contracts/" && before.href === after.href && beforePicked !== afterPicked) {
        contractTable = main.querySelector("#contracts-table");
        var input = main.querySelector(".ct-filter");
        contractFilter = input ? input.value : "";
      }
    } catch (e) { /* leave the normal swap intact */ }
    docURL = String(url).split("#")[0];
    document.dispatchEvent(new CustomEvent("evesynapse:content-will-swap", {
      detail: { url: url }
    }));
    // The nav drawer belongs to the page being left: a full load
    // used to close it for free, so a swap closes it too. app.js
    // syncs its controls off the toggle's change event.
    var drawer = document.getElementById("nav-drawer-toggle");
    if (drawer && drawer.checked) {
      drawer.checked = false;
      drawer.dispatchEvent(new CustomEvent("change", { bubbles: true }));
    }
    // The scroll lands with the paint, inside the transition
    // update callback, or immediately without one, so back and
    // forward arrive at the saved offset with no second jump.
    var paint = function () {
      dropHoistedModals();
      main.innerHTML = entry.main;
      if (contractTable) {
        var freshTable = main.querySelector("#contracts-table");
        if (freshTable) {
          var selected = freshTable.querySelector("tr.ct-row.yours a.ct-title");
          var selectedHref = selected && selected.getAttribute("href");
          contractTable.querySelectorAll("tr.ct-row").forEach(function (row) {
            var link = row.querySelector("a.ct-title");
            row.classList.toggle("yours", !!selectedHref && !!link && link.getAttribute("href") === selectedHref);
          });
          freshTable.replaceWith(contractTable);
          var nextInput = main.querySelector(".ct-filter");
          if (nextInput) nextInput.value = contractFilter;
        }
      }
      var bars = document.querySelectorAll(".page-shell > .subnav");
      var bar = bars && bars.length ? bars[0] : null;
      if (bar && entry.subnav != null) bar.innerHTML = entry.subnav;
      hoistModals(main);
      if (entry.title) document.title = entry.title;
      syncActiveNav(new URL(url, window.location.href).pathname, entry.nav);
      if (push === "top") {
        window.scrollTo(0, 0);
      } else if (typeof push === "string" && push.indexOf("target:") === 0) {
        scrollToTarget(push.slice(7));
        try {
          window.history.replaceState(
            { esSwap: 1, scroll: window.scrollY }, "", url);
        } catch (e) { /* private mode: the landing still holds */ }
      } else if (push === "region") {
        // The new view starts at the top of its window: the
        // marked element scrolls to its margin line under the
        // sticky bar. The history entry pushed for this
        // navigation still holds the old offset, so restate it
        // with the landed one for back and forward.
        var anchor = main.querySelector("[data-land-top]");
        if (anchor) {
          anchor.scrollIntoView({ block: "start" });
          try {
            window.history.replaceState(
              { esSwap: 1, scroll: window.scrollY }, "", url);
          } catch (e) { /* private mode: the landing still holds */ }
        } else {
          window.scrollTo(0, 0);
        }
      } else if (typeof push === "number") {
        window.scrollTo(0, push);
      }
    };
    // applySwapped resolves once the new content is painted and
    // its motion (if any) is under way. The content-ready
    // dispatch is not its tail any more: performSwap fires it
    // after the page's scripts are adopted, so a page script is
    // listening (or has run) by the time widgets reboot, the
    // sequence a full load produces.
    return new Promise(function (resolve) {
      var after = function () {
        try {
          main.focus({ preventScroll: true });
        } catch (e) {
          main.focus();
        }
        resolve();
      };
      // A forward navigation (push "top") gets the motion. A
      // history restore passes the saved scroll offset instead
      // and lands instantly, exactly where the reader left it.
      var motion = !reducedMotion && push === "top" &&
        typeof main.animate === "function";
      stopMotion();
      var fromH = main.offsetHeight;
      paint();
      if (motion) startMotion(fromH);
      after();
    });
  }

  // performSwap(url, entry, push, isCurrent), one complete swap:
  // adopt the page's stylesheets, paint, adopt its missing
  // scripts, prune the sheets the new page does not carry, then
  // fire content-ready. An asset that fails or stalls hands the
  // navigation to the browser instead of stranding a half-styled
  // or inert page. isCurrent() reports whether a newer navigation
  // has superseded this one; a superseded swap stops quietly.
  // fontsSettled resolves once the document's fonts have loaded,
  // or after a short cap. The swap measures the new page's
  // height before its motion starts, so text caught mid font
  // swap would be measured in the fallback face and pop (and
  // shift the height) when the real face lands. The fonts are
  // preloaded and cached, so ready is normally already settled
  // and this costs nothing; the cap keeps a stalled font from
  // holding a navigation hostage.
  function fontsSettled() {
    if (!document.fonts || !document.fonts.ready) return Promise.resolve();
    return Promise.race([
      document.fonts.ready,
      new Promise(function (resolve) { setTimeout(resolve, 120); })
    ]);
  }

  // Captures a clicked table row's viewport offset and cards-on state
  // before a same-page swap so that if opening an inspector squeezes
  // the table between horizontal and card layout, the selected row
  // stays at the same spot on screen.
  function tableAnchorFor(a) {
    if (!a || typeof a.closest !== "function") return null;
    var tbl = a.closest("table");
    if (!tbl || !tbl.classList) return null;
    var row = a.closest("tr") || a;
    if (typeof row.getBoundingClientRect !== "function") return null;
    return {
      href: a.getAttribute("href") || "",
      top: row.getBoundingClientRect().top,
      cardsOn: tbl.classList.contains("cards-on")
    };
  }

  function scrollToTarget(id) {
    var el = id && document.getElementById ? document.getElementById(id) : null;
    if (!el) {
      window.scrollTo(0, 0);
      return;
    }
    var bar = el.closest && el.closest(".l-pane") ? el.closest(".l-pane").querySelector(":scope > .l-pane-bar") : null;
    var barBottom = 0;
    if (bar && typeof bar.getBoundingClientRect === "function" && typeof window.getComputedStyle === "function") {
      var bs = window.getComputedStyle(bar);
      if (bs.position === "sticky" && bs.display !== "none") {
        var br = bar.getBoundingClientRect();
        if (br.bottom > barBottom) barBottom = br.bottom;
      }
    }
    if (barBottom > 0 && typeof el.getBoundingClientRect === "function") {
      var top = (window.scrollY || 0) + el.getBoundingClientRect().top - barBottom - 8;
      window.scrollTo(0, Math.max(0, Math.round(top)));
    } else if (typeof el.scrollIntoView === "function") {
      el.scrollIntoView({ block: "start" });
    }
  }

  // Re-applies numeric scroll restoration after content-ready runs
  // (e.g. after layoutTableCards restores .cards-on document height).
  function restoreAfterReady(push, anchor) {
    if (typeof push === "string" && push.indexOf("target:") === 0) {
      scrollToTarget(push.slice(7));
      return;
    }
    if (typeof push !== "number") return;
    if (anchor && main && typeof main.querySelectorAll === "function") {
      var match = null;
      var links = main.querySelectorAll("table a[href]");
      for (var i = 0; i < links.length; i++) {
        if (links[i].getAttribute("href") === anchor.href) {
          match = links[i];
          break;
        }
      }
      var row = match && typeof match.closest === "function" ? match.closest("tr") : null;
      var tbl = match && typeof match.closest === "function" ? match.closest("table") : null;
      if (row && tbl && tbl.classList && tbl.classList.contains("cards-on") !== anchor.cardsOn &&
          typeof row.getBoundingClientRect === "function") {
        var delta = row.getBoundingClientRect().top - anchor.top;
        window.scrollTo(0, Math.max(0, (window.scrollY || 0) + delta));
        return;
      }
    }
    if (window.scrollY !== push) {
      window.scrollTo(0, push);
    }
  }

  function performSwap(url, entry, push, isCurrent, anchor) {
    var current = function () { return !isCurrent || isCurrent(); };
    return adoptStyles(entry.styles).then(function () {
      if (!current()) return false;
      return fontsSettled();
    }).then(function () {
      if (!current()) return false;
      return applySwapped(url, entry, push);
    }).then(function (painted) {
      if (painted === false || !current()) return false;
      return adoptScripts(entry.scripts);
    }).then(function () {
      if (!current()) return false;
      pruneStyles(entry.styles);
      document.dispatchEvent(new CustomEvent("evesynapse:content-ready", {
        detail: { root: main, url: url }
      }));
      var filter = main.querySelector(".ct-filter");
      if (filter && filter.value) filter.dispatchEvent(new Event("input", { bubbles: true }));
      restoreAfterReady(push, anchor);
      return true;
    }).catch(function () {
      if (!current()) return false;
      fullNav(url);
      return false;
    });
  }

  function fullNav(url) {
    window.location.href = url;
  }

  function commitView(url) {
    try {
      window.fetch(url, {
        credentials: "same-origin",
        headers: { "Accept": "text/html", "X-Swap-Commit": "1" },
        keepalive: true
      }).catch(function () {});
    } catch (e) { /* the page still shows */ }
  }

  // landingFor(pathname, from, to) decides where a same-page
  // state change lands: "keep" holds the reader's scroll, "top"
  // starts the new view at the page top, and "region" starts it
  // at the top of the window the view renders into (the new
  // content's [data-land-top] element). from and to are the
  // current and target query strings as URLSearchParams.
  function landingFor(pathname, from, to) {
    var path = (pathname || "").replace(/\/$/, "");
    if (path === "/assets") {
      // Picking a different station changes which place the
      // list shows, so it lands at the top like a new page. The
      // current place is spelled two ways: no loc at all, or
      // loc=0 in the hrefs a page hands out; both are the same
      // place, so they compare equal here. Turning pages inside
      // a station or search lands at the top of the assets list
      // (below containers and assembled ships). Picking a
      // container, ship or item keeps the reader's place.
      var placeOf = function (params) {
        var v = params.get("loc") || "";
        return v === "0" ? "" : v;
      };
      if (placeOf(from) !== placeOf(to)) return "top";
      var pageOf = function (params) {
        var p = params.get("page") || "1";
        return p === "0" ? "1" : p;
      };
      if (pageOf(from) !== pageOf(to)) return "target:assets-list-top";
      return "keep";
    }
    if (path === "/character") {
      // The sheet's surfaces (trained skills, skill browse,
      // clones and implants) are views of one window: switching
      // surface starts that window at its top, wherever the
      // link was clicked from. Picks inside a surface (a skill
      // group, a clone) keep the reader's place.
      var surfOf = function (params) {
        return params.get("surface") || "sheet";
      };
      return surfOf(from) !== surfOf(to) ? "region" : "keep";
    }
    if (path === "/market") {
      // The browser and every item page share one path: opening an
      // item, or a different one, is a new page and starts at the
      // top. Changes on one item's page (region, range) keep the
      // reader's place.
      return (from.get("type") || "") !== (to.get("type") || "") ? "top" : "keep";
    }
    if (path === "/intel/kills" || path === "/killmails") {
      // Paging older kills or switching filter scope starts the new
      // view at the top of the feed instead of holding scroll at the
      // bottom pager button.
      return "top";
    }
    return "keep";
  }

  // consoleMode reports how many panes the page's console shows
  // right now (layout.css sets --l-mode per width), 0 without one.
  function consoleMode() {
    var panes = main && main.querySelector(".l-console .l-panes");
    if (!panes) return 0;
    return parseInt(window.getComputedStyle(panes).getPropertyValue("--l-mode"), 10) || 1;
  }

  function navigate(url, opts) {
    opts = opts || {};
    if (navController && navController.abort) navController.abort();
    var mySeq = ++navSeq;
    var isCurrent = function () { return mySeq === navSeq; };
    // A link that only changes this page's query (a mode, span
    // or filter switch) is a view change, not a trip to a new
    // page: where it lands is landingFor's call.
    var samePage = false;
    var landScroll = "top";
    try {
      var target = new URL(url, window.location.href);
      samePage = target.pathname === window.location.pathname;
      if (samePage) {
        var landing = landingFor(window.location.pathname,
          new URL(window.location.href).searchParams,
          target.searchParams);
        // A link naming data-land-target scrolls straight to that
        // element after the swap (e.g. table pagination controls).
        if (opts.landTarget) landing = "target:" + opts.landTarget;
        // A link between console levels (data-l-step) opens a new
        // screen while the console shows one pane: it lands at the
        // console's top. Side by side, the page's own rule holds.
        else if (opts.step && consoleMode() === 1) landing = "region";
        landScroll = landing === "keep" ? window.scrollY : landing;
        if (landing === "top") samePage = false;
      }
    } catch (e) { /* an unparseable target navigates normally */ }
    var hit = cacheGet(url);
    if (hit) {
      if (hit.prefetched) {
        // Opening a prefetched page is the view: tell the server
        // once, with a plain request whose answer is not needed.
        hit.prefetched = false;
        commitView(url);
      }
      if (opts.push !== false) {
        try {
          window.history.replaceState(
            { esSwap: 1, scroll: window.scrollY }, "", window.location.href);
          window.history.pushState({ esSwap: 1, scroll: samePage ? window.scrollY : 0 }, "", url);
        } catch (e) { /* private mode: the swap still lands */ }
      }
      performSwap(url, hit, opts.push === false ? opts.scroll : landScroll, isCurrent, opts.anchor);
      return;
    }
    var pending = inflight[url];
    var controller = null;
    if (!pending && window.AbortController) {
      controller = new AbortController();
      navController = controller;
    }
    var navEpoch = cacheEpoch;
    var request;
    if (pending) {
      request = pending;
    } else {
      navPending[url] = true;
      request = fetchPage(url, controller ? controller.signal : null);
    }
    request.then(function (page) {
      delete navPending[url];
      if (pending) {
        if (!isCurrent()) return; // superseded while waiting on the prefetch
      } else if (controller && navController !== controller) {
        return; // superseded
      }
      if (!page || page.reason) {
        fullNav(url);
        return;
      }
      if (navEpoch !== cacheEpoch) {
        fullNav(url);
        return;
      }
      if (pending && page.prefetched !== false) {
        // The shared render was sent as a prefetch, so the server has
        // not counted this view yet. Opening the link counts it once.
        page.prefetched = false;
        commitView(url);
      }
      cachePut(url, page);
      if (opts.push !== false) {
        try {
          window.history.replaceState(
            { esSwap: 1, scroll: window.scrollY }, "", window.location.href);
          window.history.pushState({ esSwap: 1, scroll: samePage ? window.scrollY : 0 }, "", url);
        } catch (e) { /* the swap still lands */ }
      }
      performSwap(url, page, opts.push === false ? opts.scroll : landScroll, isCurrent, opts.anchor);
    }).catch(function (err) {
      delete navPending[url];
      if (pending && !isCurrent()) return;
      if (err && err.name === "AbortError") return;
      fullNav(url);
    });
  }

  function prefetch(url) {
    if (cacheGet(url) || inflight[url] || navPending[url]) return;
    if (isSlowConnection(window.navigator && window.navigator.connection)) return;
    var epoch = cacheEpoch;
    var job = fetchPage(url, null, true).then(function (page) {
      if (inflight[url] === job) delete inflight[url];
      if (page && !page.reason) {
        if (epoch !== cacheEpoch) return { reason: "stale" };
        page.prefetched = true;
        cachePut(url, page);
      }
      return page;
    }, function (err) {
      if (inflight[url] === job) delete inflight[url];
      throw err;
    });
    inflight[url] = job;
    // A prefetch nobody opens must not surface as an unhandled rejection.
    job.catch(function () {});
  }

  function describeAnchor(a, ev) {
    var href = a.getAttribute("href") || "";
    var url;
    try {
      url = new URL(href, window.location.href);
    } catch (e) {
      return null;
    }
    var sameDoc = url.href.split("#")[0] === window.location.href.split("#")[0];
    return {
      url: url,
      verdict: shouldSwapClick({
        button: ev.button,
        metaKey: ev.metaKey,
        ctrlKey: ev.ctrlKey,
        shiftKey: ev.shiftKey,
        altKey: ev.altKey,
        target: a.getAttribute("target"),
        download: a.hasAttribute("download"),
        noSwap: a.hasAttribute("data-no-swap"),
        sameOrigin: url.origin === window.location.origin,
        hashOnly: sameDoc,
        path: url.pathname
      })
    };
  }

  document.addEventListener("click", function (ev) {
    if (ev.defaultPrevented) return;
    var a = ev.target && ev.target.closest ? ev.target.closest("a[href]") : null;
    if (!a || !document.contains(a)) return;
    var d = describeAnchor(a, ev);
    if (!d || !d.verdict) return;
    ev.preventDefault();
    navigate(d.url.href, {
      push: true,
      step: a.getAttribute("data-l-step"),
      landTarget: a.getAttribute("data-land-target"),
      anchor: tableAnchorFor(a)
    });
  });

  function prefetchFromEvent(ev) {
    var t = ev.target;
    var a = null;
    if (t && t.closest) a = t.closest("a[href]");
    if (!a) return;
    var d = describeAnchor(a, { button: 0 });
    if (!d || !d.verdict || deniedPrefetch(d.url.pathname)) return;
    prefetch(d.url.href);
  }
  document.addEventListener("mouseover", prefetchFromEvent);
  document.addEventListener("focusin", prefetchFromEvent);

  // Remember where this shell started: popping back past the first
  // swap restores it from here instead of reloading. Its assets
  // ride along so the restore prunes and adopts like any swap.
  // The snapshot reads main as the server rendered it, modals
  // inside, the shape every fetched page's entry has: the first
  // hoist runs after it, because a snapshot taken once the modals
  // had left main would restore a page with no modals at all.
  cachePut(window.location.href, {
    main: main.innerHTML,
    subnav: subnavHTML(document),
    nav: navMarks(document),
    title: document.title,
    styles: pageStyles(document),
    scripts: pageScripts(document)
  });
  hoistModals(document);
  try {
    window.history.replaceState({ esSwap: 1, scroll: window.scrollY }, "", window.location.href);
  } catch (e) { /* private mode: back button still fetches */ }

  window.addEventListener("popstate", function (ev) {
    var url = window.location.href;
    // Fragment-only move: the same document with a different (or
    // no) hash. The browser has already scrolled (or will); there
    // is nothing to swap.
    if (url.split("#")[0] === docURL) return;
    var st = ev.state || {};
    var scroll = typeof st.scroll === "number" ? st.scroll : 0;
    var same = false;
    try {
      same = new URL(url).origin === window.location.origin;
    } catch (e) { same = false; }
    if (!same) return;
    // A page that always loads whole (the fitting simulator) also
    // comes back whole: a restored copy would sit inert.
    if (deniedTarget(new URL(url).pathname)) {
      window.location.reload();
      return;
    }
    var hit = cacheGet(url);
    if (hit) {
      // A cached restore still runs the full swap: the page's
      // sheet may have been pruned while it was away.
      var mySeq = ++navSeq;
      performSwap(url, hit, scroll, function () { return mySeq === navSeq; });
      return;
    }
    navigate(url, { push: false, scroll: scroll });
  });
})();
