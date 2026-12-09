// Applies the appearance chosen in the menu (light, dark, or the system's)
// and remembers it in localStorage. Loaded in <head> without defer, so the
// page never paints in the wrong scheme.
(function () {
  "use strict";
  var key = "toolrack-scheme";
  var root = document.documentElement;

  function apply(value) {
    if (value === "light" || value === "dark") {
      root.setAttribute("data-scheme", value);
    } else {
      root.removeAttribute("data-scheme");
    }
  }

  var saved = null;
  try {
    saved = localStorage.getItem(key);
  } catch (e) {
    // Private browsing: follow the system.
  }
  apply(saved);

  document.addEventListener("DOMContentLoaded", function () {
    var menu = document.getElementById("scheme");
    if (!menu) {
      return;
    }
    menu.value = root.getAttribute("data-scheme") || "system";
    menu.closest(".scheme").hidden = false;
    menu.addEventListener("change", function () {
      apply(menu.value);
      try {
        localStorage.setItem(key, menu.value);
      } catch (e) {
        // The choice lasts for this page only.
      }
    });
  });
})();
