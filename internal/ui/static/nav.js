// After htmx swaps a page into the main region, moves the keyboard's focus
// there, as a full page load would move it to the top of the page. A page
// that asks for the focus itself, with autofocus, keeps it. A dialog that is
// not open asks for it only once it is opened.
document.addEventListener("htmx:afterSettle", ({ detail }) => {
  const main = document.getElementById("main");
  if (detail.target !== main || main.querySelector("[autofocus]:not(dialog [autofocus])")) {
    return;
  }
  main.focus({ preventScroll: true });
});
