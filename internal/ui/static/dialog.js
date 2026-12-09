// Opens and closes dialogs in a browser that does not yet understand the
// command and commandfor attributes. A browser that does needs none of this.
(function () {
  "use strict";
  if ("command" in HTMLButtonElement.prototype) {
    return;
  }
  document.addEventListener("click", function (event) {
    var button = event.target.closest("button[commandfor]");
    var target = button && document.getElementById(button.getAttribute("commandfor"));
    if (!target || typeof target.showModal !== "function") {
      return;
    }
    if (button.getAttribute("command") === "show-modal" && !target.open) {
      target.showModal();
    } else if (button.getAttribute("command") === "close") {
      target.close();
    }
  });
})();
