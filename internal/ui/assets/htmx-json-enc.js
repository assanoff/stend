// htmx-json-enc.js — sends a request body as JSON (htmx 4 has no built-in JSON
// encoding and ships no json-enc extension). Opt in per element with
// hx-encoding="application/json" on the element that issues the request (or
// hx-encoding:inherited on an ancestor); it replaces htmx 2's
// hx-ext="json-enc", since htmx 4 extensions are global and hx-ext is gone.
//
// The body becomes a flat JSON object of the form/hx-include values: a
// repeated name turns into an array, and hx-vals keys keep their JSON types
// (FormData would stringify them). GET/DELETE requests carry their values in
// the URL and are left alone. Written for this repository against the htmx 4
// extension API (htmx.registerExtension).
(() => {
  let api;

  htmx.registerExtension("json-enc", {
    init(internalAPI) {
      api = internalAPI;
    },

    // Runs after htmx has built the final body (URLSearchParams for
    // urlencoded requests) and right before fetch.
    htmx_before_request(elt, detail) {
      const ctx = detail.ctx;
      if (api.attributeValue(ctx.sourceElement, "hx-encoding") !== "application/json") return;
      const body = ctx.request.body;
      if (!body || typeof body.forEach !== "function") return;

      const object = {};
      body.forEach((value, key) => {
        if (!Object.hasOwn(object, key)) {
          object[key] = value;
        } else if (Array.isArray(object[key])) {
          object[key].push(value);
        } else {
          object[key] = [object[key], value];
        }
      });
      if (ctx.vals) {
        for (const key of Object.keys(ctx.vals)) object[key] = ctx.vals[key];
      }

      ctx.request.body = JSON.stringify(object);
      ctx.request.headers["Content-Type"] = "application/json";
    },
  });
})();
