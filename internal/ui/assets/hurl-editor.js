// hurl-editor.js — a plain-text .hurl editor (no dependencies, not an ES module).
// The source of truth is <textarea id="hurl-src">. The toolbar sends the content
// to the server (hurlfmt via /api/hurl/check|format|save) and runs the file
// (/api/hurl/run). window.hurlEditor is registered immediately and synchronously,
// so onclick buttons work regardless of the load order or failures of other
// scripts.
(function () {
  "use strict";

  function el(id) { return document.getElementById(id); }
  function src() { return el("hurl-src"); }
  function getText() { return src() ? src().value : ""; }
  function setText(s) { if (src()) src().value = s; }
  function path() { var c = el("editor-cfg"); return c ? c.dataset.path : ""; }
  function service() { var c = el("editor-cfg"); return c ? (c.dataset.service || "") : ""; }

  // note renders a status in #editor-status. transient=true → a self-dismissing chip
  // (success); errors stay on screen. Auto-hiding is the shared window.dismissTransient.
  function note(cls, html, transient) {
    var s = el("editor-status");
    if (!s) return;
    s.innerHTML = '<div class="alert ' + cls + (transient ? " alert-transient" : "") + '">' + html + "</div>";
    if (transient && window.dismissTransient) window.dismissTransient(s);
  }
  function escapeHtml(s) {
    return String(s).replace(/[&<>]/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c];
    });
  }
  async function postJSON(url, body) {
    var r = await fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    return { ok: r.ok, status: r.status, data: await r.json().catch(function () { return {}; }) };
  }

  // store saves the text over the one that was opened (data-hash names it): the
  // server answers 409 when the file is another by now.
  async function store() {
    var c = el("editor-cfg");
    var res = await postJSON("/api/hurl/save", {
      service: service(), path: path(), content: getText(), hash: c ? (c.dataset.hash || "") : "",
    });
    if (res.data.ok && c) c.dataset.hash = res.data.hash;
    return res;
  }

  async function check() {
    try {
      var res = await postJSON("/api/hurl/check", { content: getText() });
      var d = res.data;
      if (d.ok && !d.diag) note("alert-success", "✓ syntax is valid", true);
      else note("alert-error", '<pre class="code-block">' + escapeHtml(d.diag || d.error || "error") + "</pre>");
    } catch (e) { note("alert-error", escapeHtml(e.message)); }
  }
  async function format() {
    try {
      var res = await postJSON("/api/hurl/format", { content: getText() });
      var d = res.data;
      if (d.ok) { setText(d.formatted); note("alert-success", "✓ formatted", true); }
      else note("alert-error", '<pre class="code-block">' + escapeHtml(d.diag || d.error || "error") + "</pre>");
    } catch (e) { note("alert-error", escapeHtml(e.message)); }
  }
  async function save() {
    try {
      var res = await store();
      var d = res.data;
      if (d.ok) note("alert-success", "✓ saved", true);
      else note("alert-error", "[" + res.status + "] " + escapeHtml(d.error || "") +
        (d.diag ? '<pre class="code-block">' + escapeHtml(d.diag) + "</pre>" : ""));
    } catch (e) { note("alert-error", escapeHtml(e.message)); }
  }
  async function run() {
    try {
      var res = await store();
      if (!res.data.ok) {
        note("alert-error", "saving before the run failed: " + escapeHtml(res.data.error || res.data.diag || ""));
        return;
      }
      var box = el("editor-run");
      var runURL = "/api/hurl/run?service=" + encodeURIComponent(service()) + "&file=" + encodeURIComponent(path());
      var html = await (await fetch(runURL)).text();
      box.innerHTML = html;
      // innerHTML is not an htmx swap: process the run view, so its hx-get
      // (trigger load) loads the stream.
      htmx.process(box);
    } catch (e) { note("alert-error", escapeHtml(e.message)); }
  }

  // Tab in the textarea inserts two spaces instead of moving focus.
  // Idempotent: runs on load and after every swap that brings an editor in.
  function initTab() {
    var ta = src();
    if (!ta || ta.dataset.tabReady === "1") return;
    ta.dataset.tabReady = "1";
    if (window.attachGutter) window.attachGutter(ta); // line numbers
    ta.addEventListener("keydown", function (e) {
      if (e.key !== "Tab") return;
      e.preventDefault();
      var s = ta.selectionStart, en = ta.selectionEnd;
      ta.value = ta.value.slice(0, s) + "  " + ta.value.slice(en);
      ta.selectionStart = ta.selectionEnd = s + 2;
    });
  }
  if (document.readyState !== "loading") initTab();
  else document.addEventListener("DOMContentLoaded", initTab);
  // htmx swaps the editor into #hurl-main (entry-view → "Edit", new file) —
  // initialise the new textarea. htmx.onLoad gets each top-level node a swap
  // inserts (htmx 4); the textarea is one of them.
  htmx.onLoad(initTab);

  window.hurlEditor = { check: check, format: format, save: save, run: run };
})();
