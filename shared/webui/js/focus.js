const KEYBOARD_KEYS = [
  'Tab', 'Enter', ' ', 'Escape',
  'Home', 'End', 'PageUp', 'PageDown',
  'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight',
];
const wired = new WeakSet();

function movesFocus(event) {
  if (event.altKey || event.ctrlKey || event.metaKey) return false;
  return KEYBOARD_KEYS.includes(event.key);
}

// :focus-visible also matches text fields and selects after a mouse click, so the
// stylesheet keys its focus ring on this attribute instead.
export function setupFocusModality(doc = document) {
  if (wired.has(doc)) return;
  wired.add(doc);
  const mark = mode => { doc.documentElement.dataset.tkInput = mode; };
  mark('keyboard');
  doc.addEventListener('pointerdown', () => mark('pointer'), {capture: true, passive: true});
  doc.addEventListener('keydown', event => { if (movesFocus(event)) mark('keyboard'); }, {capture: true});
}
