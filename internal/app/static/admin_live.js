// The admin Overview and System tabs are live pages: they hold the admin
// feed (window.esLive) and, on each "sample" event (one a minute, once
// the minute's stats are stored), fetch their own render of the body
// with the revision they hold. The server answers 204 when nothing is
// newer. The fresh body keeps which expanders were open and gets
// content-ready so its charts wire up; a field in use waits the swap
// out. Without JavaScript the page is complete as loaded.
(function () {
  "use strict";

  var source = null, sourceURL = "";
  var fetching = false, again = false;

  function region() {
    var el = document.getElementById("admin-live");
    return el && el.getAttribute("data-admin-live") ? el : null;
  }
  function busy(el) {
    var a = document.activeElement;
    return !!a && el.contains(a) && a.matches("input, select, textarea");
  }

  function fetchBody() {
    var el = region();
    if (!el) return;
    if (fetching) { again = true; return; }
    if (busy(el)) return; // the next sample asks again
    fetching = true;
    var url = new URL(el.getAttribute("data-admin-live"), window.location.href);
    url.searchParams.set("rev", el.getAttribute("data-revision") || "");
    window.fetch(url, {
      credentials: "same-origin",
      headers: { "X-Requested-With": "XMLHttpRequest" }
    }).then(function (resp) {
      if (resp.status === 204) return null;
      if (!resp.ok) throw new Error("failed");
      return resp.text();
    }).then(function (html) {
      if (html === null || !document.contains(el) || busy(el)) return;
      var holder = document.createElement("template");
      holder.innerHTML = html;
      var fresh = holder.content.getElementById("admin-live");
      if (!fresh) return;
      var was = el.querySelectorAll("details"), now = fresh.querySelectorAll("details");
      if (was.length === now.length) {
        for (var i = 0; i < was.length; i++) now[i].open = was[i].open;
      }
      el.replaceWith(fresh);
      document.dispatchEvent(new CustomEvent("evesynapse:content-ready", {
        detail: { root: fresh, url: window.location.href }
      }));
    }).catch(function () {
      // A failed fetch is not news: the next sample asks again.
    }).then(function () {
      fetching = false;
      if (again) { again = false; fetchBody(); }
    });
  }

  function closeLive() {
    if (source) source.close();
    source = null;
    sourceURL = "";
  }
  function openLive() {
    var el = region();
    var url = el && el.getAttribute("data-admin-stream");
    if (!url || !window.esLive) { closeLive(); return; }
    if (source && sourceURL === url) return;
    closeLive();
    sourceURL = url;
    source = window.esLive.stream(url, document.querySelector("h1 [data-live-pill]"), { sample: fetchBody });
    if (!source) return;
    // A dropped stream may have missed a sample: ask once on reconnect.
    var first = true;
    source.addEventListener("open", function () {
      if (first) { first = false; return; }
      fetchBody();
    });
  }

  openLive();
  document.addEventListener("evesynapse:content-ready", openLive);
  document.addEventListener("evesynapse:content-will-swap", closeLive);
})();
