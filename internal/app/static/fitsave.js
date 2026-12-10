// fitsave.js -- the ship workbench's save, share and EFT buttons,
// moved out of fit.js. It runs after fit.js and reads the editor's
// shared state and helpers through window.FitBench (see fit.js).
(function () {
  var B = window.FitBench;
  if (!B) return;

  // --- save / export --------------------------------------------
  // Ownership chain (defense in depth):
  //   1. The "Your fits" search forks any non-owned fit via POST
  //      /fittings/fork/ before the editor ever sees it (yfLoad),
  //      so the editor only ever holds the signed-in user's own
  //      fits, public fits are read-only here and never edited
  //      in place.
  //   2. Every save carries the fit's local id (data-fit-local-id,
  //      mirrored in the hidden #fit-local-id), and the server
  //      looks that id up scoped to the current user's userID, so
  //      a save can never overwrite another user's fit.
  //   3. If the row is gone anyway, the server answers 404 and the
  //      handler below surfaces "That saved fit couldn't be
  //      found." instead of failing silently.
  var saveEveBtn = document.getElementById("fit-save-eve");
  if (saveEveBtn) {
    saveEveBtn.addEventListener("click", function () {
      if (!B.state.shipTypeId) return;
      var charID = parseInt(saveEveBtn.getAttribute("data-fit-eve-char") || "0", 10) || 0;
      if (!charID) return;
      B.state.name = B.nameInput ? B.nameInput.value : B.state.name;
      saveEveBtn.disabled = true;
      B.fitNotice("Saving to EVE…", false, false);
      fetch("/fittings/save-to-eve/", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Accept": "application/json" },
        body: JSON.stringify({
          characterId: charID,
          name: B.state.name,
          shipTypeId: B.state.shipTypeId,
          items: B.state.items,
          charges: B.state.charges
        })
      }).then(function (resp) {
        return resp.ok ? resp.json() : null;
      }).then(function (row) {
        saveEveBtn.disabled = false;
        if (row && row.ok) {
          B.clearDirty();
          B.fitNotice("Saved \u201c" + row.name + "\u201d to EVE. Loading your in-game fitting…", false, false);
          window.setTimeout(function () {
            window.location.href = "/fittings/?character=" + row.characterId + "&esi=" + row.fittingId + "#fit-editor";
          }, 1200);
        } else if (row) {
          B.fitNotice(row.error || "EVE refused the fitting.", true, !!row.relink);
        } else {
          B.fitNotice("Could not reach the server.", true, false);
        }
      }).catch(function () {
        saveEveBtn.disabled = false;
        B.fitNotice("Could not reach the server.", true, false);
      });
    });
  }
  if (B.saveBtn) {
    B.saveBtn.addEventListener("click", function () {
      if (!B.state.shipTypeId) return;
      B.state.name = B.nameInput ? B.nameInput.value : B.state.name;
      var pubChk = document.getElementById("fit-public");
      var payload = {
        id: parseInt(B.saveBtn.getAttribute("data-fit-local-id") || "0", 10) || 0,
        name: B.state.name,
        description: B.descInput ? B.descInput.value : "",
        tags: B.tagsInput ? B.tagsInput.value : "",
        isPublic: !!(pubChk && pubChk.checked),
        promote: true,
        fit: {
          name: B.state.name,
          shipTypeId: B.state.shipTypeId,
          items: B.state.items,
          charges: B.state.charges,
          implants: B.state.implants || {},
          boosts: B.state.boosts || [],
          projected: B.state.projected || [],
          env: B.state.env || 0
        }
      };
      fetch("/fittings/save/", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Accept": "application/json" },
        body: JSON.stringify(payload)
      }).then(function (resp) {
        if (resp.status === 404) {
          B.fitNotice("That saved fit couldn't be found.", true, false);
          return null;
        }
        return resp.ok ? resp.json() : null;
      }).then(function (row) {
        if (row && row.id) {
          B.clearDirty();
          window.location.href = "/fittings/?local=" + row.id + "#fit-editor";
        }
      }).catch(function () {});
    });
  }
  var shareAnonBtn = document.getElementById("fit-share-anon");
  if (shareAnonBtn) {
    shareAnonBtn.addEventListener("click", function () {
      if (!B.state.shipTypeId) return;
      B.state.name = B.nameInput ? B.nameInput.value : B.state.name;
      var linkEl = document.getElementById("fit-share-link");
      fetch("/fittings/save-anonymous/", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Accept": "application/json" },
        body: JSON.stringify({
          name: B.state.name,
          description: B.descInput ? B.descInput.value : "",
          tags: B.tagsInput ? B.tagsInput.value : "",
          fit: {
            name: B.state.name,
            shipTypeId: B.state.shipTypeId,
            items: B.state.items,
            charges: B.state.charges,
            implants: B.state.implants || {},
            boosts: B.state.boosts || [],
            projected: B.state.projected || [],
          env: B.state.env || 0
          }
        })
      }).then(function (resp) {
        return resp.ok ? resp.json() : null;
      }).then(function (row) {
        if (row && row.shareUrl) B.clearDirty(); // the shared copy is this visitor's save
        if (row && row.shareUrl) B.pointShare(row.shareUrl);
        if (row && row.shareUrl && linkEl) {
          var a = document.createElement("a");
          a.href = row.shareUrl;
          a.textContent = row.shareUrl;
          linkEl.textContent = "Share link: ";
          linkEl.appendChild(a);
        } else if (linkEl) {
          linkEl.textContent = "That fit could not be shared.";
        }
      }).catch(function () {
        if (linkEl) linkEl.textContent = "That fit could not be shared.";
      });
    });
  }
  // --- EFT out and in --------------------------------------------
  // Copy EFT: the text comes from the server (/fittings/export/), so
  // the clipboard gets it as a pending item, inside this click, the
  // way Safari requires; browsers without ClipboardItem write it once
  // it arrives. Where the browser refuses both, the copy popup shows
  // the text selected, to copy by hand. Import EFT opens the import
  // popup, whose form the page-wide paste also submits.
  function exportText() {
    B.state.name = B.nameInput ? B.nameInput.value : B.state.name;
    return fetch("/fittings/export/", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Accept": "text/plain" },
      body: JSON.stringify({
        name: B.state.name,
        shipTypeId: B.state.shipTypeId,
        items: B.state.items,
        charges: B.state.charges,
        pilot: B.pilotID()
      })
    }).then(function (resp) {
      if (!resp.ok) throw new Error("export " + resp.status);
      return resp.text();
    });
  }
  function exportFlash(label) {
    var prior = B.exportBtn.getAttribute("data-fit-label") || B.exportBtn.textContent;
    B.exportBtn.setAttribute("data-fit-label", prior);
    B.exportBtn.textContent = label;
    window.setTimeout(function () { B.exportBtn.textContent = prior; }, 1500);
  }
  function exportByHand(text) {
    var modal = document.getElementById("fit-copy-modal");
    if (!modal || !B.exportOut || !window.EveSynapseModal) return;
    B.exportOut.value = text;
    window.EveSynapseModal.open(modal, { focus: false });
    B.exportOut.focus();
    B.exportOut.select();
  }
  if (B.exportBtn) {
    B.exportBtn.addEventListener("click", function () {
      if (!B.state.shipTypeId) return;
      var pending = exportText();
      var clip = navigator.clipboard;
      var copied;
      if (clip && clip.write && window.ClipboardItem) {
        copied = clip.write([new window.ClipboardItem({
          "text/plain": pending.then(function (text) { return new Blob([text], { type: "text/plain" }); })
        })]);
      } else if (clip && clip.writeText) {
        copied = pending.then(function (text) { return clip.writeText(text); });
      } else {
        copied = Promise.reject(new Error("no clipboard"));
      }
      copied.then(function () { exportFlash("Copied"); }, function () {
        pending.then(exportByHand, function () { exportFlash("Could not copy"); });
      });
    });
  }
  var importModal = document.getElementById("fit-import-modal");
  document.addEventListener("click", function (ev) {
    var opener = ev.target && ev.target.closest ? ev.target.closest("[data-fit-import-open]") : null;
    if (!opener || !importModal || !window.EveSynapseModal || !document.body.contains(B.editor)) return;
    window.EveSynapseModal.open(importModal);
  });
})();
