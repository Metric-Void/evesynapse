// Sector HMAP: the filter box dims the map's tiles that miss what is
// typed, as it hides the table's rows (the shared data-table-filter
// does the table). Without JavaScript the box submits and the server
// filters both. Wired on load and on every content swap, once per box.
(function () {
  "use strict";
  if (window.esHeatmap) return;
  window.esHeatmap = true;

  function init() {
    document.querySelectorAll("input[data-hm-filter]").forEach(function (box) {
      if (box.dataset.hmWired) return;
      box.dataset.hmWired = "1";
      // Both boxes: the landscape map and the portrait one phones see.
      var tiles = document.querySelectorAll(".hm-map .hm-tile");
      if (!tiles.length) return;
      function apply() {
        var q = box.value.trim().toLowerCase();
        tiles.forEach(function (t) {
          var hay = (t.getAttribute("data-search") || "").toLowerCase();
          t.classList.toggle("hm-dim", q !== "" && hay.indexOf(q) === -1);
        });
      }
      box.addEventListener("input", apply);
      apply();
    });
  }
  init();
  document.addEventListener("evesynapse:content-ready", init);
})();
