import {APIError} from './native-api.js?v=1.3.0-20261224-native-1';

const maxThumbnail = 256 * 1024;

export function previewCacheURL(value, origin = globalThis.location?.origin) {
  const base = new URL(origin), url = new URL(value, base);
  if (url.origin !== base.origin || !['http:','https:'].includes(base.protocol) || url.username || url.password || url.hash || url.searchParams.has('cache') ||
      !(/^\/api\/backup-current\/file$/.test(url.pathname) || /^\/api\/backup-point\/[a-f0-9]{32}\/file$/.test(url.pathname) || /^\/api\/devices\/[A-Za-z0-9-]{1,128}\/live-files\/(preview|thumbnail)$/.test(url.pathname))) throw new APIError('Invalid preview cache URL.',400);
  url.searchParams.set('cache','1');
  return url.href;
}

export function createPreviewCache({fetch:request = globalThis.fetch, origin = globalThis.location?.origin, token = () => document.querySelector('meta[name="iphonebackup-csrf"]')?.content, maxBytes = 16 * 1024 ** 2, maxEntries = 512} = {}) {
  const entries = new Map();
  let bytes = 0, diskUnavailable = false;
  function remember(key, blob) {
    if (!blob || blob.type !== 'image/jpeg' || !blob.size || blob.size > maxThumbnail || blob.size > maxBytes) return;
    if (entries.has(key)) { bytes -= entries.get(key).size; entries.delete(key); }
    entries.set(key,blob); bytes += blob.size;
    while (bytes > maxBytes || entries.size > maxEntries) { const first = entries.keys().next().value; bytes -= entries.get(first).size; entries.delete(first); }
  }
  const sourceHeader = key => {
    const source = key.slice(key.indexOf('\n') + 1);
    return source.startsWith('{') ? {'X-IPhoneBackup-Preview-Source':source} : {};
  };
  async function read(value, key, signal) {
    if (signal?.aborted) throw new DOMException('Aborted','AbortError');
    if (entries.has(key)) { const blob = entries.get(key); entries.delete(key); entries.set(key,blob); return blob; }
    if (diskUnavailable) return null;
    try {
      const response = await request(previewCacheURL(value,origin),{signal,method:'GET',mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store',headers:{Accept:'image/jpeg',...sourceHeader(key)}});
      try {
        if (response.status === 204) return null;
        if ([401,403,409,423,429].includes(response.status)) throw new APIError('Preview source unavailable.',response.status);
        if (!response.ok) { if (response.status >= 500) diskUnavailable = true; return null; }
        if (response.headers.get('content-type')?.split(';')[0] !== 'image/jpeg' || !response.body || Number(response.headers.get('content-length')) > maxThumbnail) return null;
        const reader = response.body.getReader(), chunks = []; let size = 0;
        try {
          while (true) {
            const {done,value} = await reader.read();
            if (signal?.aborted) throw new DOMException('Aborted','AbortError');
            if (done) break;
            size += value.byteLength; if (size > maxThumbnail) { await reader.cancel(); return null; }
            chunks.push(value);
          }
        } finally { reader.releaseLock(); }
        const blob = new Blob(chunks,{type:'image/jpeg'});
        if (!blob.size) return null;
        remember(key,blob); return blob;
      } finally { try { await response.body?.cancel(); } catch {} }
    } catch (error) {
      if (signal?.aborted || error.name === 'AbortError' || [401,403,409,423,429].includes(error.status)) throw error;
      return null;
    }
  }
  async function save(value, key, blob, signal) {
    if (signal?.aborted || !blob || blob.type !== 'image/jpeg' || !blob.size || blob.size > maxThumbnail) return;
    remember(key,blob);
    if (diskUnavailable) return;
    try {
      const csrf = token(); if (!csrf) return;
      const response = await request(previewCacheURL(value,origin),{signal,method:'POST',mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store',headers:{'Content-Type':'image/jpeg','X-IPhoneBackup-CSRF':csrf,...sourceHeader(key)},body:blob});
      if (response.status >= 500) diskUnavailable = true;
      await response.body?.cancel();
    } catch {}
  }
  return {read,save,clear() { entries.clear(); bytes = 0; diskUnavailable = false; }};
}

export async function capturePreview(source) {
  const width = source.videoWidth || source.naturalWidth || source.width, height = source.videoHeight || source.naturalHeight || source.height;
  if (!width || !height) return null;
  const scale = Math.min(1,320 / Math.max(width,height)), canvas = document.createElement('canvas');
  canvas.width = Math.max(1,Math.round(width * scale)); canvas.height = Math.max(1,Math.round(height * scale));
  canvas.getContext('2d').drawImage(source,0,0,canvas.width,canvas.height);
  return new Promise(resolve => canvas.toBlob(blob => resolve(blob?.size <= maxThumbnail ? blob : null),'image/jpeg',0.78));
}

export async function shrinkPreview(blob) {
  const image = await createImageBitmap(blob);
  try { return await capturePreview(image); } finally { image.close(); }
}

export async function paintPreview(canvas, blob, valid = () => true) {
  const image = await createImageBitmap(blob);
  try { if (valid()) { canvas.width = image.width; canvas.height = image.height; canvas.getContext('2d').drawImage(image,0,0); } }
  finally { image.close(); }
}
