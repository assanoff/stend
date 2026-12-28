// hurl-steps.js — expands and saves individual file steps in the entry-view.
// A click on .step-head opens the editor for that step only (with line numbers);
// "Save step" sends the range to /api/hurl/step, the server splices the text in
// and returns a fresh entry-view (we swap #hurl-main). No dependencies.
(function () {
  "use strict";
  function cfg(name) {
    var c = document.getElementById("entry-cfg");
    return c ? (c.dataset[name] || "") : "";
  }

  function toggle(head) {
    var step = head.closest(".step");
    if (!step) return;
    var body = step.querySelector(".step-body");
    if (!body) return;
    if (body.hasAttribute("hidden")) {
      body.removeAttribute("hidden");
      step.classList.add("is-open");
      var ta = body.querySelector(".step-src");
      if (ta && window.attachGutter) window.attachGutter(ta);
    } else {
      body.setAttribute("hidden", "");
      step.classList.remove("is-open");
    }
  }

  async function save(btn) {
    var step = btn.closest(".step");
    if (!step) return;
    var ta = step.querySelector(".step-src");
    var status = step.querySelector(".step-status");
    var index = parseInt(step.getAttribute("data-step"), 10);
    function esc(s) { return String(s).replace(/[&<>]/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]; }); }
    function err(msg, diag) {
      if (!status) return;
      status.innerHTML = '<div class="alert alert-error">' + msg +
        (diag ? '<pre class="code-block">' + esc(diag) + "</pre>" : "") + "</div>";
    }
    try {
      var r = await fetch("/api/hurl/step", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ service: cfg("service"), path: cfg("path"), index: index, content: ta.value, hash: cfg("hash") }),
      });
      if (!r.ok) {
        var d = await r.json().catch(function () { return {}; });
        err("[" + r.status + "] " + ((d && d.error) || "save error"), d && d.diag);
        return;
      }
      var html = await r.text();
      var main = document.getElementById("hurl-main");
      main.innerHTML = html;
      // re-open the saved step and show a self-dismissing success message
      var head = main.querySelector('.step[data-step="' + index + '"] .step-head');
      if (head) toggle(head);
      var st = main.querySelector('.step[data-step="' + index + '"] .step-status');
      if (st) {
        st.innerHTML = '<div class="alert alert-success alert-transient">✓ saved</div>';
        if (window.dismissTransient) window.dismissTransient(st);
      }
    } catch (e) { err(e.message); }
  }

  // run runs the file up to and including this step (so captures from earlier
  // steps are set) and shows the last request's result (SSE log) right below it.
  // mode='http' → no asserts, responses shown. It runs the saved version of the
  // file (not the editor text), so with unsaved edits press "Save step" first.
  async function run(btn, mode) {
    var step = btn.closest(".step");
    if (!step) return;
    var box = step.querySelector(".step-run");
    if (!box) return;
    var index = parseInt(step.getAttribute("data-step"), 10);
    // a step always runs verbosely (server: --very-verbose) and is split into tabs.
    var url = "/api/hurl/run?service=" + encodeURIComponent(cfg("service")) +
      "&file=" + encodeURIComponent(cfg("path")) + "&index=" + index +
      (mode === "http" ? "&mode=http" : "");
    box.innerHTML = '<div class="text-muted">running…</div>';
    try {
      var html = await (await fetch(url)).text();
      box.innerHTML = html;
      // innerHTML is not an htmx swap: process the run view, so its hx-get
      // (trigger load) loads the stream.
      htmx.process(box);
    } catch (e) {
      box.innerHTML = '<div class="alert alert-error">' + e.message + "</div>";
    }
  }

  window.hurlSteps = { toggle: toggle, save: save, run: run };
})();
