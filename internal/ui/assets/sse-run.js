// sse-run.js — the shared client for SSE runs (Hurl Runner + scenario builder).
// Replaces htmx-ext-sse: once a [data-sse-url] container is inserted into the DOM
// (htmx swap or page load) it opens an EventSource, appends `line` event rows to
// [data-sse-log] (beforeend), puts the `done` summary into [data-sse-done] and
// closes the connection. Fully under our control, no external htmx extension.
(function () {
  function wire(root) {
    if (!root || !root.querySelectorAll) return;
    var boxes = root.matches && root.matches("[data-sse-url]")
      ? [root]
      : Array.prototype.slice.call(root.querySelectorAll("[data-sse-url]"));
    boxes.forEach(function (box) {
      if (box.dataset.sseWired === "1") return;
      box.dataset.sseWired = "1";
      var url = box.dataset.sseUrl;
      var log = box.querySelector("[data-sse-log]");
      var done = box.querySelector("[data-sse-done]");
      var summary = box.querySelector("[data-sse-summary]");
      var report = box.querySelector("[data-sse-report]");
      var es = new EventSource(url);
      // the final passed/failed badge goes into the run header (next to the title).
      es.addEventListener("summary", function (e) {
        if (summary) summary.innerHTML = e.data;
      });
      // the HTML report link also goes into the header (next to the badge), only for a full run.
      es.addEventListener("report", function (e) {
        if (report) report.innerHTML = e.data;
      });
      es.addEventListener("line", function (e) {
        if (log) {
          log.insertAdjacentHTML("beforeend", e.data);
          log.scrollTop = log.scrollHeight;
        }
      });
      es.addEventListener("done", function (e) {
        if (done) {
          done.innerHTML = e.data;
          // per-file results go to the left navigation (icon/time/asserts).
          var jr = done.querySelector("[data-file-results]");
          if (jr && window.hurlApplyResults) {
            try { window.hurlApplyResults(JSON.parse(jr.textContent)); } catch (_) {}
          }
        }
        es.close();
      });
      es.onerror = function () {
        // the server closing the stream after done is normal; otherwise show a connection failure.
        if (es.readyState === EventSource.CLOSED) return;
        if (done && !done.innerHTML) {
          done.innerHTML = '<div class="alert alert-error">lost connection to the server (SSE)</div>';
        }
        es.close();
      };
    });
  }

  // htmx.onLoad runs for document.body once htmx initialises and then for every
  // top-level node a swap inserts (htmx 4 fires htmx:after:process on each of
  // them) — so a RunView fragment swapped into the panel gets its stream. Not
  // htmx:after:swap: in htmx 4 it fires on the element that issued the request,
  // not on the swap target.
  htmx.onLoad(wire);
  // Manual fragment insertion (innerHTML without an htmx swap, e.g. editor → run):
  // the caller invokes window.sseRun(container) to attach the stream.
  window.sseRun = wire;
})();
