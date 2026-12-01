// hurl-nav.js — the Hurl Runner columns: the selected suite (left) and file
// (middle), the collapsible left columns, the suite filter, the "N ago" times,
// the splitter. Every handler is
// delegated or reapplied on htmx.onLoad, so it keeps working after htmx swaps
// (a refreshed navigation or suite panel, a history restore). A swap of the
// whole body (a boosted visit, a history restore) runs the script again: the
// document handlers are set once, the splitter and the column buttons on every
// new layout.
(function () {
  "use strict";
  initSplitter();
  syncToggles();
  if (window.hurlNav) return;

  // The selection lives in the address (hx-push-url puts the deep link there):
  // ?service=&suite=[&file=]. A swapped-in navigation or panel has nothing
  // marked, so it is marked again from it.
  function selection() {
    var q = new URLSearchParams(location.search);
    return { key: q.get("service") + "/" + q.get("suite"), file: q.get("file") || "" };
  }

  function mark(scope, selector, match) {
    var items = document.querySelectorAll(scope + " " + selector);
    for (var i = 0; i < items.length; i++) {
      items[i].classList.toggle("is-selected", match(items[i]));
    }
  }

  function markSuite(key) {
    mark(".hurl-nav", ".suite-row", function (row) { return row.dataset.key === key; });
  }

  function markFile(name) {
    mark(".suite-panel", ".file-item", function (item) { return item.dataset.name === name; });
  }

  // A click on a panel-left button folds or unfolds its column, a click on a
  // folded column unfolds it. A click on a suite marks the row at once (the
  // address follows after the swap) and unfolds the suite panel, so its files
  // are in sight.
  document.addEventListener("click", function (e) {
    if (!e.target.closest) return;
    var toggle = e.target.closest(".hurl-layout .col-toggle");
    if (toggle) {
      setCollapsed(toggle.dataset.col, !isCollapsed(toggle.dataset.col));
      return;
    }
    if (e.target.closest(".hurl-nav") && isCollapsed("nav")) {
      setCollapsed("nav", false);
      return;
    }
    if (e.target.closest(".hurl-suite") && isCollapsed("suite")) {
      setCollapsed("suite", false);
      return;
    }
    var row = e.target.closest(".hurl-nav .suite-row");
    if (row) {
      markSuite(row.dataset.key);
      if (isCollapsed("suite")) setCollapsed("suite", false);
      return;
    }
    var link = e.target.closest(".suite-panel .file-link");
    if (link) markFile(link.closest(".file-item").dataset.name);
    // a test opened from the overview of its suite is marked in the panel, and
    // the overview opened with the book button leaves no test marked
    var open = e.target.closest("[data-open-file]");
    if (open) markFile(open.dataset.openFile);
    if (e.target.closest(".suite-panel .sp-overview")) markFile("");
  });

  // htmx.onLoad gets every element a swap inserts, out-of-band ones too (htmx 4
  // processes each of them).
  htmx.onLoad(function (elt) {
    if (!elt.matches) return;
    if (elt.matches("#hurl-nav")) {
      markSuite(selection().key);
      applyFilter();
      syncToggles();
    }
    if (elt.matches(".suite-panel") || elt.matches("#hurl-suite")) {
      var sel = selection();
      var panel = elt.matches(".suite-panel") ? elt : elt.querySelector(".suite-panel");
      if (panel && panel.dataset.key === sel.key) markFile(sel.file);
    }
    tick(elt);
  });

  // --- filter: hides the suite rows whose <service>/<suite> lacks the text, and
  // a service with none left. "/" focuses it, Escape clears it.
  var filterText = "";

  function applyFilter() {
    var nav = document.getElementById("hurl-nav");
    if (!nav) return;
    var input = nav.querySelector(".nav-filter");
    if (input && input.value !== filterText) input.value = filterText;
    var text = filterText.trim().toLowerCase();
    var shown = 0;
    var svcs = nav.querySelectorAll(".svc");
    for (var i = 0; i < svcs.length; i++) {
      var rows = svcs[i].querySelectorAll(".suite-row");
      var left = 0;
      for (var j = 0; j < rows.length; j++) {
        var hit = !text || rows[j].dataset.key.toLowerCase().indexOf(text) >= 0;
        rows[j].parentNode.hidden = !hit;
        if (hit) left++;
      }
      svcs[i].hidden = text !== "" && left === 0;
      shown += left;
    }
    var none = nav.querySelector(".nav-nomatch");
    if (none) none.hidden = !text || shown > 0;
  }

  document.addEventListener("keydown", function (e) {
    var input = document.querySelector(".hurl-nav .nav-filter");
    if (!input) return;
    var t = e.target;
    var typing = t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    if (e.key === "/" && !typing && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault();
      input.focus();
      input.select();
    } else if (e.key === "Escape" && t === input) {
      window.hurlNav.filter("");
      input.blur();
    }
  });

  // --- "N ago": the server writes the time a suite last ran as <time class="ago">;
  // this keeps the text current, the same way the server writes it (live.go ago).
  function ago(ms) {
    var m = Math.floor(ms / 60000);
    if (m < 1) return "just now";
    if (m < 60) return m + "m ago";
    var h = Math.floor(m / 60);
    if (h < 24) return h + "h ago";
    return Math.floor(h / 24) + "d ago";
  }

  function tick(root) {
    var box = root && root.querySelectorAll ? root : document;
    var times = Array.prototype.slice.call(box.querySelectorAll("time.ago[datetime]"));
    if (box.matches && box.matches("time.ago[datetime]")) times.push(box);
    var now = Date.now();
    times.forEach(function (t) {
      var at = Date.parse(t.getAttribute("datetime"));
      if (!isNaN(at)) t.textContent = ago(Math.max(0, now - at));
    });
  }
  setInterval(function () { tick(document); }, 30000);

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

  window.hurlNav = {
    filter: function (text) {
      filterText = text || "";
      applyFilter();
    },
  };

  // --- collapsible columns: the panel-left button of the suites (nav) or of the
  // suite panel (suite) folds its column into a rail and gives its room to the
  // file panel. What the viewer folded is kept in localStorage; the inline script
  // of the page puts it back before the first paint.
  function colClass(col) {
    return "is-" + col + "-collapsed";
  }

  function isCollapsed(col) {
    var layout = document.getElementById("hurl-layout");
    return !!layout && layout.classList.contains(colClass(col));
  }

  // syncToggles makes every panel-left button tell the state of its column.
  function syncToggles() {
    var layout = document.getElementById("hurl-layout");
    if (!layout) return;
    var btns = layout.querySelectorAll(".col-toggle");
    for (var i = 0; i < btns.length; i++) {
      var folded = layout.classList.contains(colClass(btns[i].dataset.col));
      var label = (folded ? "Expand the " : "Collapse the ") + btns[i].dataset.what;
      btns[i].title = label;
      btns[i].setAttribute("aria-label", label);
      btns[i].setAttribute("aria-expanded", folded ? "false" : "true");
    }
  }

  function setCollapsed(col, folded) {
    var layout = document.getElementById("hurl-layout");
    if (!layout) return;
    layout.classList.toggle(colClass(col), folded);
    syncToggles();
    try {
      var kept = JSON.parse(localStorage.getItem("hurl-collapsed") || "{}");
      kept[col] = folded;
      localStorage.setItem("hurl-collapsed", JSON.stringify(kept));
    } catch (e) { /* localStorage unavailable — the state lasts for this page */ }
  }

  // Adjustable splitter between the navigation and the suite panel. Dragging
  // .hurl-resizer sets --hurl-nav-width (the width of the left grid column);
  // by default the variable is unset and the width comes from the CSS.
  // The chosen value is kept in localStorage and restored on load.
  function initSplitter() {
    var KEY = "hurl-nav-width";
    var MIN = 200; // px
    var layout = document.getElementById("hurl-layout");
    var resizer = layout && layout.querySelector(".hurl-resizer");
    if (!layout || !resizer) return;

    // leave room for the suite panel and the file panel
    function maxWidth() { return Math.max(MIN, Math.round(layout.clientWidth * 0.4)); }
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
  }
})();
