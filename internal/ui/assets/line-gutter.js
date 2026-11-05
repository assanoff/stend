// line-gutter.js — line numbers for <textarea>. window.attachGutter(ta) wraps the
// textarea in a container with a number column kept in sync with scroll and content.
// No dependencies; idempotent (data-gutter). Requires .ta-gutter and the textarea
// to share line-height/font (set in styles.css).
(function () {
  "use strict";
  function attach(ta) {
    if (!ta || ta.dataset.gutter === "1") return;
    ta.dataset.gutter = "1";
    var wrap = document.createElement("div");
    wrap.className = "ta-gutter-wrap";
    var g = document.createElement("div");
    g.className = "ta-gutter";
    ta.parentNode.insertBefore(wrap, ta);
    wrap.appendChild(g);
    wrap.appendChild(ta);
    function render() {
      var n = ta.value.split("\n").length || 1;
      var s = "";
      for (var i = 1; i <= n; i++) s += i + "\n";
      g.textContent = s;
    }
    function sync() { g.scrollTop = ta.scrollTop; }
    ta.addEventListener("input", render);
    ta.addEventListener("scroll", sync);
    render();
  }
  window.attachGutter = attach;
})();
