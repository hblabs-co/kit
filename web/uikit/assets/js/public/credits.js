// Credits year: every [data-hb-year] element on the page shows the
// visitor's current year. The server renders the year at render time
// as the no-JS fallback (uikit.Credits does), so a cached or long-lived
// page never shows a stale copyright year once the script runs.
//
//   © <span data-hb-year>2026</span>
//   <script src="{{ asset "uikit/js/public/credits.js" }}" defer></script>
//
// Any element can opt in (a site's own legal line too), not just the
// credits component.
(function () {
  "use strict";
  var year = String(new Date().getFullYear());
  function update(root) {
    (root || document).querySelectorAll("[data-hb-year]").forEach(function (el) {
      if (el.textContent !== year) el.textContent = year;
    });
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { update(); });
  } else {
    update();
  }
  window.hbCredits = { update: update };
})();
