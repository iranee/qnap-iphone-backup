import { readEncryptedAsset } from './content-binary.js?v=1.3.0-20261224-native-1';
import { isIdentityError } from './identity-error.js?v=1.3.0-20261224-native-1';

const timeoutMs = 16000;
const refreshMs = 30000;
const maxPreviewBytes = 300 * 1024;

async function readPreview(response) {
  if (response.status === 204) return null;
  if (response.headers.get('content-type')?.split(';')[0] !== 'image/png') {
    await response.body?.cancel();
    return null;
  }
  return readEncryptedAsset(response, { expected: 'image', limit: maxPreviewBytes });
}

function decodePreview(url) {
  const image = new Image();
  image.src = url;
  return image.decode();
}

export function createHomeScreenPreview({
  request, show, onAuthError = () => {}, decode = decodePreview,
  createURL = blob => URL.createObjectURL(blob), revokeURL = url => URL.revokeObjectURL(url),
  setTimer = setTimeout, clearTimer = clearTimeout, now = () => Date.now()
}) {
  let current = null, shown = null;

  function display(url) {
    if (url === shown) return;
    shown = url;
    show(url);
  }

  function clear() {
    const previous = current;
    current = null;
    previous?.controller?.abort();
    display(null);
    if (previous?.url) revokeURL(previous.url);
  }

  async function load(entry) {
    const controller = new AbortController();
    const { signal } = controller;
    const deadline = performance.now() + timeoutMs;
    entry.controller = controller;
    entry.attempted = true;
    entry.nextLoad = now() + refreshMs;
    const timer = setTimer(() => controller.abort(), timeoutMs);
    const aborted = new Promise(resolve => signal.addEventListener('abort', resolve, { once: true }));
    let candidate;
    try {
      const blob = await Promise.race([
        request(`devices/${encodeURIComponent(entry.id)}/live-files/home-preview`, {
          signal, timeoutMs, accept: 'image/png', binary: readPreview
        }),
        aborted
      ]);
      if (signal.aborted || current !== entry || performance.now() >= deadline || !blob?.size) return;
      candidate = createURL(blob);
      await Promise.race([decode(candidate), aborted]);
      if (signal.aborted || current !== entry || performance.now() >= deadline) return;
      const previousURL = entry.url;
      entry.url = candidate;
      candidate = null;
      display(entry.url);
      if (previousURL) revokeURL(previousURL);
    } catch (error) {
      if (!signal.aborted && current === entry && isIdentityError(error)) void onAuthError(error);
    } finally {
      if (candidate) revokeURL(candidate);
      if (entry.controller === controller) entry.controller = null;
      clearTimer(timer);
    }
  }

  function update(selection, blocked, { pauseLoading = false } = {}) {
    if (!selection) {
      clear();
      return null;
    }
    if (!current || current.id !== selection.id || current.owner !== selection.owner || current.connection !== selection.connection) {
      clear();
      current = { ...selection, attempted: false, controller: null, url: null };
    }
    if ((blocked || pauseLoading) && current.controller && !current.controller.signal.aborted) {
      current.controller.abort();
      // An intentional pause can resume the preview later. An expired
      // request or a cancellation for higher-priority work stays final.
      if (!blocked) {
        current.controller = null;
        current.attempted = false;
      }
    }
    if (blocked) {
      display(null);
      return null;
    }
    if (current.url) display(current.url);
    if (!pauseLoading && !current.controller && (!current.attempted || now() >= current.nextLoad)) void load(current);
    return shown;
  }

  return { update, clear };
}
