// hurl-nav.js — highlights the selected file in the hurl navigation. A delegated
// click on .file-link marks its .file-item as .is-selected (clearing the others).
// Keeps working after htmx swaps (the handler is on document).
(function () {
  "use strict";
  document.addEventListener("click", function (e) {
    var link = e.target.closest && e.target.closest(".hurl-nav .file-link");
    if (!link) return;
    var cur = document.querySelectorAll(".hurl-nav .file-item.is-selected");
    for (var i = 0; i < cur.length; i++) cur[i].classList.remove("is-selected");
    var item = link.closest(".file-item");
    if (item) item.classList.add("is-selected");
  });

  // The live progress (hx-sse:connect in the navigation) swaps the result slot of
  // a file as its run goes; a file that starts running opens its suite and
  // service, so the run is in sight. htmx.onLoad gets every element a swap
  // inserts, out-of-band ones too (htmx 4 processes each of them).
  htmx.onLoad(function (elt) {
    if (!elt.matches || !elt.matches(".hurl-nav .file-result.is-running")) return;
    var suite = elt.closest("details.suite");
    if (suite) suite.open = true;
    var svc = elt.closest("details.svc");
    if (svc) svc.open = true;
  });

  // dismissTransient — auto-hides .alert-transient (save/check success): after a
  // pause it fades the alert out and removes it. Shared by the editor and configs.
  // root itself may be the alert (a swapped-in top-level node).
  window.dismissTransient = function (root) {
    var box = root || document;
    if (!box.querySelectorAll) return;
    var nodes = Array.prototype.slice.call(box.querySelectorAll(".alert-transient"));
    if (box.matches && box.matches(".alert-transient")) nodes.push(box);
    nodes.forEach(function (a) {
      if (a.dataset.dismissing) return;
      a.dataset.dismissing = "1";
      setTimeout(function () {
        a.classList.add("is-fading");
        setTimeout(function () { if (a.parentNode) a.parentNode.removeChild(a); }, 400);
      }, 2500);
    });
  };
  // configs/doc.md return alert-transient via htmx — fade it out once swapped
  // in. htmx.onLoad gets each top-level node a swap inserts (htmx 4).
  htmx.onLoad(function (elt) { window.dismissTransient(elt); });

  // collapse/expand all suites (buttons in the navigation header).
  function setAllSuites(open) {
    var ds = document.querySelectorAll(".hurl-nav details.suite");
    for (var i = 0; i < ds.length; i++) ds[i].open = open;
  }
  window.hurlNav = {
    collapseAll: function () { setAllSuites(false); },
    expandAll: function () { setAllSuites(true); },
  };

  // Adjustable splitter between the navigation and the right panel. Dragging
  // .hurl-resizer sets --hurl-nav-width (the width of the left grid column);
  // by default the variable is unset and the width comes from the CSS minmax.
  // The chosen value is kept in localStorage and restored on load.
  (function () {
    var KEY = "hurl-nav-width";
    var MIN = 200; // px
    var layout = document.getElementById("hurl-layout");
    var resizer = layout && layout.querySelector(".hurl-resizer");
    if (!layout || !resizer) return;

    function maxWidth() { return Math.max(MIN, layout.clientWidth - 320); } // leave room for the right panel
    function apply(px) {
      var w = Math.min(Math.max(px, MIN), maxWidth());
      layout.style.setProperty("--hurl-nav-width", w + "px");
      return w;
    }

    try {
      var saved = parseInt(localStorage.getItem(KEY), 10);
      if (saved > 0) apply(saved);
    } catch (e) { /* localStorage unavailable — keep the default */ }

    var dragging = false;
    function onMove(e) {
      if (!dragging) return;
      var x = (e.touches ? e.touches[0].clientX : e.clientX);
      apply(x - layout.getBoundingClientRect().left);
      e.preventDefault();
    }
    function onUp() {
      if (!dragging) return;
      dragging = false;
      layout.classList.remove("is-resizing");
      document.removeEventListener("mousemove", onMove);
      document.removeEventListener("mouseup", onUp);
      document.removeEventListener("touchmove", onMove);
      document.removeEventListener("touchend", onUp);
      var w = layout.style.getPropertyValue("--hurl-nav-width");
      try { if (w) localStorage.setItem(KEY, parseInt(w, 10)); } catch (e) {}
    }
    function onDown(e) {
      dragging = true;
      layout.classList.add("is-resizing");
      document.addEventListener("mousemove", onMove);
      document.addEventListener("mouseup", onUp);
      document.addEventListener("touchmove", onMove, { passive: false });
      document.addEventListener("touchend", onUp);
      e.preventDefault();
    }
    resizer.addEventListener("mousedown", onDown);
    resizer.addEventListener("touchstart", onDown, { passive: false });
    // double click resets to the default width
    resizer.addEventListener("dblclick", function () {
      layout.style.removeProperty("--hurl-nav-width");
      try { localStorage.removeItem(KEY); } catch (e) {}
    });
  })();
})();
