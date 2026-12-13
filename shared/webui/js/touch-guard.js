(function () {
  'use strict';

  // iPhone ignores user-scalable=no in Safari, so the second tap of a double tap is cancelled here.
  var MOVE = 10, HOLD = 500, GAP = 350, NEAR = 32;
  var startX = 0, startY = 0, startAt = 0, single = false;
  var lastAt = 0, lastX = 0, lastY = 0;

  // Text fields keep their own double tap: it selects a word.
  function ownsDoubleTap(node) {
    if (!node || !node.closest) return true;
    if (node.closest('textarea,select,video,audio,[contenteditable]:not([contenteditable="false"])')) return true;
    var input = node.closest('input');
    return !!input && !/^(checkbox|radio|button|submit|reset|image|file|color)$/.test(input.type);
  }

  function click(target, touch, type, count) {
    target.dispatchEvent(new MouseEvent(type, {
      bubbles: true, cancelable: true, composed: true, view: window, detail: count,
      clientX: touch.clientX, clientY: touch.clientY, screenX: touch.screenX, screenY: touch.screenY
    }));
  }

  document.addEventListener('touchstart', function (event) {
    single = event.touches.length === 1;
    if (!single) { lastAt = 0; return; }
    startX = event.touches[0].clientX; startY = event.touches[0].clientY; startAt = event.timeStamp;
  }, { capture: true, passive: true });

  document.addEventListener('touchcancel', function () { single = false; lastAt = 0; }, { capture: true, passive: true });

  document.addEventListener('touchend', function (event) {
    var touch = event.changedTouches[0];
    if (!single || event.touches.length || !touch) { lastAt = 0; return; }
    single = false;
    if (Math.abs(touch.clientX - startX) > MOVE || Math.abs(touch.clientY - startY) > MOVE || event.timeStamp - startAt > HOLD) { lastAt = 0; return; }
    var second = lastAt > 0 && event.timeStamp - lastAt < GAP && Math.abs(touch.clientX - lastX) < NEAR && Math.abs(touch.clientY - lastY) < NEAR;
    lastAt = second ? 0 : event.timeStamp; lastX = touch.clientX; lastY = touch.clientY;
    var target = event.target;
    if (!second || !event.cancelable || ownsDoubleTap(target)) return;
    event.preventDefault();
    // Cancelling the touch also drops its click, so the tap is delivered by hand.
    if (target.closest(':disabled')) return;
    click(target, touch, 'click', 2);
    click(target, touch, 'dblclick', 2);
  }, { capture: true, passive: false });
})();
