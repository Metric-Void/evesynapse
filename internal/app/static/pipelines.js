(function () {
  "use strict";
  document.addEventListener("change", function (event) {
    var control = event.target;
    if (!control.matches("[data-pipeline-make], [data-pipeline-recipe]")) return;
    var form = control.closest("[data-pipeline-source]");
    var checkbox = form.querySelector("[data-pipeline-make]");
    if (control.matches("[data-pipeline-recipe]") && !checkbox.checked) return;
    var plan = form.closest("[data-pipeline-plan]");
    var body = new FormData(form);
    body.set("action", checkbox.checked ? "make" : "buy");
    plan.setAttribute("aria-busy", "true");
    plan.querySelectorAll("input, select, button").forEach(function (item) { item.disabled = true; });
    fetch(form.getAttribute("action") || location.href, {method: "POST", body: new URLSearchParams(body), credentials: "same-origin",
      cache: "no-store", headers: {"Accept": "application/json"}})
      .then(function (response) {
        if (!response.ok) throw new Error("The change could not be saved. The queue may have changed; reload and try again.");
        if (!(response.headers.get("Content-Type") || "").includes("application/json")) throw new Error("The change was not confirmed. Reload and try again.");
        return response.json();
      })
      .then(function (result) {
        if (!Number.isSafeInteger(result.revision) || result.revision < 1) throw new Error("The updated revision is unavailable. Reload the page.");
        return fetch(location.href, {credentials: "same-origin", cache: "no-store"})
          .then(function (response) {
            if (!response.ok) throw new Error("The change was saved, but the plan could not be reloaded.");
            return response.text();
          })
          .then(function (html) { return {html: html, revision: result.revision}; });
      })
      .then(function (result) {
        var doc = new DOMParser().parseFromString(result.html, "text/html");
        var updated = doc.querySelector("[data-pipeline-plan]");
        if (!updated) throw new Error("The updated plan could not be loaded. Reload the page.");
        // DOMParser treats noscript contents as markup. They are only for a
        // non-JavaScript page load, not for an asynchronously replaced plan.
        updated.querySelectorAll("noscript").forEach(function (element) { element.remove(); });
        document.querySelectorAll('input[name="revision"]').forEach(function (input) { input.value = result.revision; });
        updated.querySelectorAll('input[name="revision"]').forEach(function (input) { input.value = result.revision; });
        plan.replaceWith(updated);
      })
      .catch(function (error) {
        plan.removeAttribute("aria-busy");
        plan.querySelectorAll("input, select, button").forEach(function (item) { item.disabled = false; });
        if (control.matches("[data-pipeline-make]")) checkbox.checked = !checkbox.checked;
        var notice = plan.querySelector("[data-pipeline-source-error]");
        if (!notice) {
          notice = document.createElement("p");
          notice.setAttribute("role", "alert");
          notice.className = "err";
          notice.dataset.pipelineSourceError = "";
          plan.prepend(notice);
        }
        notice.textContent = error.message;
      });
  });
  var targets = document.querySelector("[data-pipeline-targets]");
  if (!targets) return;
  var emptyMessage = document.querySelector("[data-pipeline-empty]");

  function updateEmpty() {
    if (emptyMessage) emptyMessage.hidden = Array.from(targets.querySelectorAll("[data-pipeline-target]")).some(function (row) {
      return !row.hidden && !!row.querySelector('[name="product_id"]').value;
    });
  }

  function emptyRow() {
    return Array.from(targets.querySelectorAll("[data-pipeline-target]")).find(function (row) {
      return !row.querySelector('[name="product_id"]').value && !row.querySelector('[name="recipe_id"]').value;
    });
  }
  function addRow() {
    var first = targets.querySelector("[data-pipeline-target]");
    if (!first || targets.children.length >= 100) return null;
    var row = first.cloneNode(true);
    row.querySelector('[name="product_id"]').value = "";
    row.querySelector('[name="recipe_id"]').value = "";
    row.querySelector('[name="recipe_kind"]').value = "blueprint";
    row.querySelector('[name="runs"]').value = "1";
    row.querySelector('[name="lines"]').value = "1";
    row.querySelector('[name="target_me"]').value = "";
    row.querySelector('[name="target_decryptor"]').value = "";
    row.querySelector("[data-target-decryptor]").hidden = true;
    var summary = row.querySelector("[data-target-invention-summary]");
    if (summary) summary.remove();
    row.querySelector("[data-target-name]").textContent = "Product";
    row.querySelector("[data-target-icon]").hidden = true;
    targets.appendChild(row);
    row.hidden = false;
    return row;
  }
  targets.querySelectorAll("[data-pipeline-target]").forEach(function (row) {
    if (!row.querySelector('[name="product_id"]').value && !row.querySelector('[name="recipe_id"]').value) row.hidden = true;
  });
  updateEmpty();
  var search = document.querySelector("[data-pipeline-search]");
  var results = document.querySelector("[data-pipeline-results]");
  var searchSequence = 0;
  if (search && results) {
    search.addEventListener("submit", function (event) {
      event.preventDefault();
      var query = search.querySelector('[name="find"]').value.trim();
      if (query.length < 2 || query.length > 120) return;
      var sequence = ++searchSequence;
      results.hidden = false;
      results.textContent = "Searching…";
      fetch("/industry/pipelines/search?q=" + encodeURIComponent(query), {headers: {"Accept": "application/json"}})
        .then(function (response) {
          if (!response.ok) throw new Error("search failed");
          return response.json();
        })
        .then(function (matches) {
          if (sequence !== searchSequence) return;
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
            row.append(label, button);
            results.appendChild(row);
          });
        })
        .catch(function () { if (sequence === searchSequence) results.textContent = "Could not search recipes. Try again."; });
    });
  }
  document.addEventListener("click", function (event) {
    var add = event.target.closest("[data-pipeline-add]");
    if (add) {
      var row = emptyRow() || addRow();
      if (row) {
        row.hidden = false;
        row.querySelector("details").open = true;
        row.querySelector('[name="product_id"]').focus();
        updateEmpty();
      }
      return;
    }
    var remove = event.target.closest("[data-pipeline-remove]");
    if (remove) {
      var target = remove.closest("[data-pipeline-target]");
      if (targets.children.length > 1) target.remove();
      else {
        target.querySelector('[name="product_id"]').value = "";
        target.querySelector('[name="recipe_id"]').value = "";
        target.querySelector('[name="target_me"]').value = "";
        target.querySelector('[name="target_decryptor"]').value = "";
        target.querySelector("[data-target-decryptor]").hidden = true;
        var summary = target.querySelector("[data-target-invention-summary]");
        if (summary) summary.remove();
        target.querySelector("[data-target-name]").textContent = "Product";
        target.querySelector("[data-target-icon]").hidden = true;
      }
      updateEmpty();
      return;
    }
    var pick = event.target.closest("[data-pipeline-pick]");
    if (pick) {
      var selected = emptyRow() || addRow();
      if (!selected) return;
      selected.hidden = false;
      selected.querySelector('[name="product_id"]').value = pick.dataset.product;
      selected.querySelector('[name="recipe_id"]').value = pick.dataset.recipe;
      selected.querySelector('[name="recipe_kind"]').value = pick.dataset.kind;
      selected.querySelector("[data-target-decryptor]").hidden = pick.dataset.inventable !== "true";
      selected.querySelector("[data-target-name]").textContent = pick.dataset.name;
      var icon = selected.querySelector("[data-target-icon]");
      icon.src = "https://images.evetech.net/types/" + encodeURIComponent(pick.dataset.product) + "/icon?size=32";
      icon.hidden = false;
      updateEmpty();
      selected.querySelector('[name="runs"]').focus();
    }
  });
}());
