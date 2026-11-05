// theme.js — light/dark theme. Loaded in <head> BEFORE everything else: sets
// data-theme on <html> synchronously (no flash of the light theme). The choice
// comes from localStorage, otherwise the system one (prefers-color-scheme).
// The toggle is window.toggleTheme(); the navbar button carries both a moon
// and a sun icon and CSS shows the one matching data-theme (components.css).
(function () {
  "use strict";
  var KEY = "stend-theme";
  function apply(t) { document.documentElement.setAttribute("data-theme", t); }
  function current() {
    var saved = null;
    try { saved = localStorage.getItem(KEY); } catch (e) {}
    if (saved === "dark" || saved === "light") return saved;
    return window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }
  apply(current());
  window.toggleTheme = function () {
    var t = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
    try { localStorage.setItem(KEY, t); } catch (e) {}
    apply(t);
  };
})();
