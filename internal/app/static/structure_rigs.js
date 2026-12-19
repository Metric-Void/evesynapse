(function () {
  "use strict";
  function init() {
  var form = document.querySelector("[data-structure-rigs]");
  if (!form || form.dataset.rigsInitialized) return;
  form.dataset.rigsInitialized = "1";
  form.querySelectorAll("[data-rig-search]").forEach(function (element) { element.hidden = false; });
  form.querySelectorAll("[data-rig-id-control]").forEach(function (element) { element.hidden = true; });
  form.addEventListener("keydown", function (event) {
    if (event.key === "Enter" && event.target.matches("[data-rig-query]")) {
      event.preventDefault();
      event.target.closest("[data-rig-search]").querySelector("[data-rig-find]").click();
    }
  });
  form.addEventListener("click", function (event) {
    var clear = event.target.closest("[data-rig-clear]");
    if (clear) {
      var clearGroup = clear.closest(".st-f");
      clearGroup.querySelector('[name="rig_slot"]').value = "";
      clearGroup.querySelector("[data-rig-current]").textContent = "Empty slot";
      clearGroup.querySelector("[data-rig-results]").replaceChildren();
      return;
    }
    var pick = event.target.closest("[data-rig-pick]");
    if (pick) {
      var group = pick.closest(".st-f");
      group.querySelector('[name="rig_slot"]').value = pick.dataset.rigPick;
      var exact = form.querySelector("[data-exact-fit]");
      if (exact) exact.checked = true;
      group.querySelector("[data-rig-current]").textContent = pick.textContent;
      group.querySelector("[data-rig-results]").textContent = "Selected " + pick.textContent;
      return;
    }
    var button = event.target.closest("[data-rig-find]");
    if (!button) return;
    var search = button.closest("[data-rig-search]");
    var results = search.querySelector("[data-rig-results]");
    var query = search.querySelector("[data-rig-query]").value.trim();
    if (query.length < 2 || query.length > 120) {
      results.textContent = "Enter 2–120 characters.";
      return;
    }
    button.disabled = true;
    results.textContent = "Searching…";
    var hull = form.dataset.hull || document.querySelector("#st-hull")?.value || "";
    var url = "/industry/structures/rigs/search?hull=" + encodeURIComponent(hull) + "&q=" + encodeURIComponent(query);
    fetch(url, {headers: {"Accept": "application/json"}}).then(function (response) {
      if (!response.ok) throw new Error("search failed");
      return response.json();
    }).then(function (rigs) {
      results.replaceChildren();
      if (!rigs.length) results.textContent = "No matching rigs for this hull size.";
      rigs.forEach(function (rig) {
        var choice = document.createElement("button");
        choice.type = "button";
        choice.className = "btn btn-quiet";
        choice.dataset.rigPick = rig.TypeID;
        choice.textContent = rig.Name;
        results.appendChild(choice);
      });
    }).catch(function () {
      results.textContent = "Rig search failed. Try again.";
    }).finally(function () { button.disabled = false; });
  });
  }
  init();
  document.addEventListener("evesynapse:content-ready", init);
}());
