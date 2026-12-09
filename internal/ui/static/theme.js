// Applies the color scheme chosen in the header's theme menu and remembers it
// in localStorage. Loaded in <head> without defer, so the page never paints in
// the wrong scheme.
(function () {
  "use strict";
  var key = "toolrack-theme";
  var root = document.documentElement;
  var fallback = root.getAttribute("data-theme");

  function stored() {
    try {
      return localStorage.getItem(key);
    } catch (e) {
      return null;
    }
  }

  var saved = stored();
  if (saved && /^[a-z0-9-]+$/.test(saved)) {
    root.setAttribute("data-theme", saved);
  }

  document.addEventListener("DOMContentLoaded", function () {
    var menu = document.getElementById("theme");
    if (!menu) {
      return;
    }
    menu.value = root.getAttribute("data-theme");
    if (menu.selectedIndex < 0) {
      // The stored name is not a scheme this version ships.
      root.setAttribute("data-theme", fallback);
      menu.value = fallback;
    }
    menu.closest(".theme").hidden = false;
    menu.addEventListener("change", function () {
      root.setAttribute("data-theme", menu.value);
      try {
        localStorage.setItem(key, menu.value);
      } catch (e) {
        // Private browsing: the choice lasts for this page only.
      }
    });
  });
})();
