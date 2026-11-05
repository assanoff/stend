// mock-editor.js — adds/removes rows in the matcher tables of the mock editor.
// Rows are numbered by an index in name (e.g. request.headers[2].name); the row
// template lives in a <template> inside [data-rows-prefix] with an {i} placeholder.
// The server reads rows from index 0 up to the first missing index, so the rows
// are renumbered after a removal: a gap would drop every row after it.
// The tabs (Request/Response/State) and the response type switch are pure CSS
// and need no JS. No dependencies; loaded on every page (shell.HeadAssets).
(function () {
  "use strict";

  function escapeRE(s) {
    return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  }

  // renumber rewrites "<prefix>[n]." in the names of each row to its position.
  function renumber(wrap) {
    var prefix = wrap.getAttribute("data-rows-prefix");
    var re = new RegExp("^" + escapeRE(prefix) + "\\[\\d+\\]");
    var rows = wrap.querySelectorAll("tbody > tr");
    for (var i = 0; i < rows.length; i++) {
      var fields = rows[i].querySelectorAll("[name]");
      for (var j = 0; j < fields.length; j++) {
        fields[j].name = fields[j].name.replace(re, prefix + "[" + i + "]");
      }
    }
  }

  function addRow(btn) {
    var wrap = btn.closest("[data-rows-prefix]");
    if (!wrap) return;
    var tbody = wrap.querySelector("tbody");
    var tmpl = wrap.querySelector("template");
    if (!tbody || !tmpl) return;
    var idx = tbody.querySelectorAll("tr").length;
    var html = tmpl.innerHTML.replace(/\{i\}/g, idx);
    var host = document.createElement("tbody");
    host.innerHTML = html.trim();
    var row = host.firstElementChild;
    if (row) {
      tbody.appendChild(row);
      var first = row.querySelector("input, select");
      if (first) first.focus();
    }
  }

  function removeRow(btn) {
    var wrap = btn.closest("[data-rows-prefix]");
    var tr = btn.closest("tr");
    if (!tr) return;
    tr.remove();
    if (wrap) renumber(wrap);
  }

  window.mockEditor = { addRow: addRow, removeRow: removeRow };
})();
