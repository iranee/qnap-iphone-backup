import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const read = name => fs.readFileSync(new URL('../webui/' + name, import.meta.url), 'utf8');
const source = read('js/touch-guard.js');

function node(tag, { type = '', disabled = false, editable = false } = {}) {
  const sent = [];
  return {
    tag, type, sent,
    closest(selector) {
      if (selector === 'input') return tag === 'input' ? this : null;
      if (selector === ':disabled') return disabled ? this : null;
      if (['textarea', 'select', 'video', 'audio'].includes(tag) || editable) return this;
      return null;
    },
    dispatchEvent(event) { sent.push(event); }
  };
}

function page() {
  const listeners = {};
  const document = { addEventListener(type, fn, options) { listeners[type] = { fn, options }; } };
  class MouseEvent { constructor(type, init) { Object.assign(this, init, { type }); } }
  vm.runInContext(source, vm.createContext({ document, window: {}, MouseEvent }));
  let clock = 1000;
  const touch = (x, y) => ({ clientX: x, clientY: y, screenX: x + 5, screenY: y + 80 });
  // One finger down and up; returns the touchend event so the test can see whether it was cancelled.
  function tap(target, { x = 100, y = 200, endX = x, endY = y, wait = 80, held = 60, cancelable = true, fingers = 1 } = {}) {
    clock += wait;
    listeners.touchstart.fn({ touches: Array.from({ length: fingers }, () => touch(x, y)), timeStamp: clock });
    clock += held;
    const end = { target, touches: [], changedTouches: [touch(endX, endY)], timeStamp: clock, cancelable, prevented: false,
      preventDefault() { this.prevented = true; } };
    listeners.touchend.fn(end);
    return end;
  }
  return { listeners, tap };
}

test('a single tap and two slow taps are left alone', () => {
  const app = page(), button = node('button');
  assert.equal(app.tap(button).prevented, false);
  assert.equal(app.tap(button, { wait: 600 }).prevented, false);
  assert.equal(button.sent.length, 0);
});

test('the second tap of a double tap is cancelled and still delivered as a click and a double click', () => {
  const app = page(), button = node('button');
  app.tap(button);
  const second = app.tap(button, { x: 104, y: 203 });
  assert.equal(second.prevented, true);
  assert.deepEqual(button.sent.map(event => [event.type, event.detail, event.bubbles, event.cancelable, event.clientX, event.clientY]),
    [['click', 2, true, true, 104, 203], ['dblclick', 2, true, true, 104, 203]]);
});

test('a third quick tap starts over instead of being cancelled again', () => {
  const app = page(), button = node('button');
  app.tap(button);
  assert.equal(app.tap(button).prevented, true);
  assert.equal(app.tap(button).prevented, false);
  assert.equal(app.tap(button).prevented, true);
  assert.equal(button.sent.length, 4);
});

test('taps far apart, swipes, long presses and two fingers are not a double tap', () => {
  const button = node('button');
  let app = page();
  app.tap(button);
  assert.equal(app.tap(button, { x: 180 }).prevented, false, 'far apart');
  app = page();
  app.tap(button, { endY: 260 });
  assert.equal(app.tap(button).prevented, false, 'after a swipe');
  app = page();
  app.tap(button);
  assert.equal(app.tap(button, { endX: 130 }).prevented, false, 'second touch is a swipe');
  app = page();
  app.tap(button, { held: 700 });
  assert.equal(app.tap(button).prevented, false, 'after a long press');
  app = page();
  app.tap(button);
  assert.equal(app.tap(button, { fingers: 2 }).prevented, false, 'pinch');
  assert.equal(app.tap(button).prevented, false, 'the tap after a pinch');
  app = page();
  app.tap(button);
  app.listeners.touchcancel.fn();
  assert.equal(app.tap(button).prevented, false, 'after a cancelled touch');
  assert.equal(button.sent.length, 0);
});

test('text fields, selects, players and editable text keep their own double tap', () => {
  for (const target of [node('input', { type: 'text' }), node('input', { type: 'search' }), node('input', { type: 'password' }),
    node('textarea'), node('select'), node('video'), node('audio'), node('div', { editable: true })]) {
    const app = page();
    app.tap(target);
    assert.equal(app.tap(target).prevented, false, target.tag + ' ' + target.type);
    assert.equal(target.sent.length, 0);
  }
});

test('checkboxes and other button-like inputs are guarded like buttons', () => {
  for (const type of ['checkbox', 'radio', 'button', 'submit', 'file']) {
    const app = page(), target = node('input', { type });
    app.tap(target);
    assert.equal(app.tap(target).prevented, true, type);
    assert.deepEqual(target.sent.map(event => event.type), ['click', 'dblclick'], type);
  }
});

test('a disabled control is not clicked by hand, and an uncancellable touch is left to the browser', () => {
  let app = page();
  const disabled = node('button', { disabled: true });
  app.tap(disabled);
  assert.equal(app.tap(disabled).prevented, true);
  assert.equal(disabled.sent.length, 0);
  app = page();
  const button = node('button');
  app.tap(button);
  assert.equal(app.tap(button, { cancelable: false }).prevented, false);
  assert.equal(button.sent.length, 0);
});

test('the listeners see every touch first and only the touchend one may cancel', () => {
  const { listeners } = page();
  assert.deepEqual(Object.keys(listeners).sort(), ['touchcancel', 'touchend', 'touchstart']);
  assert.deepEqual({ ...listeners.touchstart.options }, { capture: true, passive: true });
  assert.deepEqual({ ...listeners.touchcancel.options }, { capture: true, passive: true });
  assert.deepEqual({ ...listeners.touchend.options }, { capture: true, passive: false });
});

test('every page loads the guard in the head and forbids zooming', () => {
  for (const name of ['next.html', 'login.html', 'onboarding.html', 'notifications.html']) {
    const markup = read(name), head = markup.slice(0, markup.indexOf('</head>'));
    assert.match(head, /<script src="\/static\/js\/touch-guard\.js\?v=[^"]+"><\/script>/, name);
    const viewport = head.match(/<meta name="viewport" content="([^"]+)">/)[1].replace(/\s/g, '');
    for (const part of ['width=device-width', 'initial-scale=1', 'maximum-scale=1', 'user-scalable=no', 'viewport-fit=cover']) assert.ok(viewport.split(',').includes(part), name + ' ' + part);
  }
  assert.match(read('css/theme.css'), /html\{touch-action:manipulation\}/);
  assert.match(read('css/app.css'), /html,body\{[^}]*touch-action:pan-x pan-y/);
});
