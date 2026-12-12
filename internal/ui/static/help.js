// Shows a section's explanation while the pointer rests on its "?", and
// closes it when the pointer leaves both. A press of the button keeps it
// open until the button is pressed again, Escape, or a press elsewhere:
// the browser does those, and opens and closes it with no script at all.
// It listens on the document, so it also serves content htmx swapped in.
const kept = new WeakSet();
const waits = new WeakMap();
const rest = 150;
const leave = 250;

// helpOf finds the help a node is in: its button and its explanation.
function helpOf(node) {
  const help = node instanceof Element ? node.closest(".help") : null;
  const button = help?.querySelector(":scope > button");
  const text = help?.querySelector(":scope > [popover]");
  return button && text ? { help, button, text } : null;
}

function wait(help, ms, then) {
  clearTimeout(waits.get(help));
  waits.set(help, setTimeout(then, ms));
}

function show({ button, text }) {
  if (!text.matches(":popover-open")) {
    text.showPopover({ source: button });
  }
}

if ("showPopover" in HTMLElement.prototype) {
  document.addEventListener("mouseover", ({ target, relatedTarget }) => {
    const on = helpOf(target);
    if (!on || helpOf(relatedTarget)?.help === on.help) {
      return;
    }
    wait(on.help, rest, () => show(on));
  });

  document.addEventListener("mouseout", ({ target, relatedTarget }) => {
    const off = helpOf(target);
    if (!off || helpOf(relatedTarget)?.help === off.help) {
      return;
    }
    wait(off.help, leave, () => {
      if (!kept.has(off.text) && off.text.matches(":popover-open")) {
        off.text.hidePopover();
      }
    });
  });

  document.addEventListener("click", (event) => {
    const pressed = helpOf(event.target);
    if (!pressed || !pressed.button.contains(event.target)) {
      return;
    }
    // The browser would close what the pointer has just opened.
    event.preventDefault();
    clearTimeout(waits.get(pressed.help));
    if (kept.has(pressed.text) && pressed.text.matches(":popover-open")) {
      pressed.text.hidePopover();
      return;
    }
    show(pressed);
    kept.add(pressed.text);
  });

  // A toggle does not bubble, so it is caught on its way down.
  document.addEventListener(
    "toggle",
    ({ target, newState }) => {
      if (newState === "closed") {
        kept.delete(target);
      }
    },
    true,
  );
}

// A part of a page that htmx replaces takes its explanation with it. One
// that was open is opened again in the part that came, if it was pressed
// open or the pointer is still on it.
let open = [];

document.addEventListener("htmx:beforeSwap", () => {
  // One answer can replace several parts, each with this event.
  for (const text of document.querySelectorAll(".help > :popover-open")) {
    if (!open.some(({ id }) => id === text.id)) {
      open.push({ id: text.id, pressed: kept.has(text) });
    }
  }
});

document.addEventListener("htmx:afterSettle", () => {
  for (const { id, pressed } of open) {
    const again = helpOf(document.getElementById(id));
    if (!again || again.text.matches(":popover-open")) {
      continue;
    }
    if (pressed || again.help.matches(":hover")) {
      show(again);
    }
    if (pressed) {
      kept.add(again.text);
    }
  }
  open = [];
});
