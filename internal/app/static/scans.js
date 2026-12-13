/* scans.js -- a scan's reading (scan.html).
 *
 * "Copy link" copies the scan's full address. The bars and strips are
 * sized by the server (geo classes). Runs at load and on every page
 * swap that brings a scan back.
 */
(function () {
  "use strict";

  function init(root) {
    if (!root.querySelectorAll) return;
    var link = root.querySelector("[data-scan-link]");
    var btn = root.querySelector("[data-scan-copy]");
    if (!link || !btn || btn.getAttribute("data-bound")) return;
    btn.setAttribute("data-bound", "1");
    link.value = location.origin + link.value;
    link.addEventListener("focus", function () { link.select(); });
    btn.addEventListener("click", function () {
      function done() {
        btn.textContent = "Copied";
        setTimeout(function () { btn.textContent = "Copy link"; }, 1600);
      }
      if (window.EveSynapseContent && window.EveSynapseContent.copyText) {
        window.EveSynapseContent.copyText(link.value, done, function () { link.select(); });
      } else if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(link.value).then(done, function () { link.select(); });
      } else {
        link.select();
        try { if (document.execCommand("copy")) done(); } catch (e) { /* select is the fallback */ }
      }
    });
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }
  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(init);
  }
})();
