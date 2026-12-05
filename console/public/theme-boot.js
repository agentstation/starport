// Theme bootstrap. index.html loads this file with a blocking script tag in
// the head, so the saved choice, or the system preference, lands on
// <html data-theme> before the first paint and a light reader never sees a
// dark flash. It is a file, not an inline script, because the console's
// Content-Security-Policy is script-src 'self'. lib/theme.ts owns the same
// rule at runtime.
(function () {
  var choice = null;
  try {
    choice = localStorage.getItem("starport.theme");
  } catch {
    // A locked-down context keeps the design-first dark default.
  }
  var light =
    choice === "light" ||
    (choice !== "dark" && window.matchMedia("(prefers-color-scheme: light)").matches);
  document.documentElement.dataset.theme = light ? "light" : "dark";
})();
