// scenario-dnd.js — drag-and-drop reordering of scenario builder steps.
// SortableJS on #sc-steps (the handle is the card header); onEnd sends the new
// order of the original indices to the server (mutate?op=reorder&order=…), which
// reorders the steps and re-renders the form (a server round trip, like add/remove).
(function () {
  function initSortable() {
    var el = document.getElementById("sc-steps");
    if (!el || el.dataset.dndReady === "1" || typeof Sortable === "undefined") return;
    el.dataset.dndReady = "1";
    Sortable.create(el, {
      handle: ".card-header",
      animation: 120,
      ghostClass: "dnd-ghost",
      onEnd: function () {
        var order = Array.prototype.slice
          .call(el.querySelectorAll("[data-entry]"))
          .map(function (n) { return n.dataset.idx; })
          .join(",");
        // htmx 4 keeps this signature: the source form's fields are sent
        // (POST includes the source element's form).
        window.htmx.ajax("POST", "/api/scenario/mutate?op=reorder&order=" + encodeURIComponent(order), {
          source: "#scenario-form",
          target: "#scenario-form-wrap",
          swap: "innerHTML",
        });
      },
    });
  }

  // The script sits at the end of the page, after #sc-steps: initialise now.
  initSortable();
  // The form is re-rendered by htmx swaps (#scenario-form-wrap) — initialise
  // the new #sc-steps. htmx.onLoad runs for each node a swap inserts (htmx 4);
  // initSortable is idempotent (data-dnd-ready).
  htmx.onLoad(initSortable);
})();
