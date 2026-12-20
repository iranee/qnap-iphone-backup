import {createNativeHistoryMedia} from './native-platform.js?v=1.2.0-20261220-native-1';
import {APIError} from './native-api.js?v=1.2.0-20261220-native-1';

export function liveNativeMediaURL(device, name, operation, origin = globalThis.location?.origin) {
  if (!/^[A-Za-z0-9-]{1,128}$/.test(device) || !['preview','thumbnail','download'].includes(operation) || typeof name !== 'string' || name.length > 1024 || !name.startsWith('DCIM/') || /[\\\u0000-\u001f\u007f]/.test(name) || name.split('/').some(part=>!part || part==='.' || part==='..') || name.split('/').length > 4 || !/\.(?:jpe?g|png|gif|webp|heic|heif|mp4|m4v|mov)$/i.test(name)) throw new APIError('Invalid phone media path.',400);
  const base = new URL(origin);
  if (!['http:','https:'].includes(base.protocol) || base.username || base.password) throw new APIError('Invalid phone media origin.',400);
  return `/api/devices/${encodeURIComponent(device)}/live-files/${operation}?${new URLSearchParams({category:'photos',path:name,photo:'1'})}`;
}

export async function readLiveNativeMedia(value, {signal, video = false, fetch:fetchImpl = globalThis.fetch, origin = globalThis.location?.origin} = {}) {
  const url = new URL(value,origin), match = url.pathname.match(/^\/api\/devices\/([A-Za-z0-9-]{1,128})\/live-files\/(preview|thumbnail)$/);
  if (!match || url.origin !== new URL(origin).origin || url.username || url.password || url.hash) throw new APIError('Invalid phone media URL.',400);
  const canonical = liveNativeMediaURL(match[1],url.searchParams.get('path'),match[2],origin);
  if (value !== canonical && value !== new URL(origin).origin + canonical) throw new APIError('Invalid phone media URL.',400);
  if (signal?.aborted) throw new DOMException('Aborted','AbortError');
  const response = await fetchImpl(url.href,{signal,mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store',headers:{Accept:video?'video/mp4,video/quicktime':'image/jpeg,image/png,image/gif,image/webp,image/heic,image/heif',...(video?{Range:'bytes=0-0'}:{})}});
  let reader;
  async function read(limit) {
    if (!response.body) throw new APIError('Preview unavailable.',502,{code:'media_read_failed'});
    if (Number(response.headers.get('content-length')) > limit) throw new APIError('Preview too large.',502,{code:'media_input_limit'});
    reader = response.body.getReader(); const chunks=[]; let length=0;
    while (true) {
      const {done,value}=await reader.read();
      if (signal?.aborted) throw new DOMException('Aborted','AbortError');
      if (done) return chunks;
      length+=value.byteLength;
      if (length>limit) throw new APIError('Preview too large.',502,{code:'media_input_limit'});
      chunks.push(value);
    }
  }
  try {
    if (!response.ok) {
      let details={}; try { details=JSON.parse(await new Blob(await read(65536)).text()); } catch {}
      throw new APIError('Preview unavailable.',response.status,details && typeof details==='object'?details:{});
    }
    const type=(response.headers.get('content-type')||'').split(';')[0].trim().toLowerCase();
    if (video) {
      if (!['video/mp4','video/quicktime'].includes(type)) throw new APIError('Preview format unavailable.',415);
      return url.href;
    }
    if (!['image/jpeg','image/png','image/gif','image/webp','image/heic','image/heif'].includes(type)) throw new APIError('Preview format unavailable.',415);
    const heic = type==='image/heic'||type==='image/heif';
    return new Blob(await read(match[2]==='thumbnail'&&!heic?256*1024:32*1024**2),{type});
  } finally {
    try { if (reader) {await reader.cancel();reader.releaseLock();} else await response.body?.cancel(); } catch {}
  }
}

export function liveNativeAppIconURL(device, app, origin = globalThis.location?.origin) {
  if (typeof device !== 'string' || !/^[A-Za-z0-9-]{1,128}$/.test(device) || typeof app !== 'string' || !/^[A-Za-z0-9._][A-Za-z0-9._-]{0,254}$/.test(app)) throw new APIError('Invalid phone app identifier.',400);
  const base = new URL(origin);
  if (!['http:','https:'].includes(base.protocol) || base.username || base.password) throw new APIError('Invalid phone app origin.',400);
  return `/api/devices/${encodeURIComponent(device)}/live-files/app-icon?${new URLSearchParams({app,category:'apps'})}`;
}

export async function readLiveNativeAppIcon(value, {signal, fetch:fetchImpl = globalThis.fetch, origin = globalThis.location?.origin} = {}) {
  const url = new URL(value,origin), match = url.pathname.match(/^\/api\/devices\/([A-Za-z0-9-]{1,128})\/live-files\/app-icon$/);
  if (typeof value !== 'string' || !match || url.origin !== new URL(origin).origin || url.username || url.password || url.hash) throw new APIError('Invalid phone app icon URL.',400);
  const canonical = liveNativeAppIconURL(match[1],url.searchParams.get('app'),origin);
  if (value !== canonical && value !== new URL(origin).origin + canonical) throw new APIError('Invalid phone app icon URL.',400);
  if (signal?.aborted) throw new DOMException('Aborted','AbortError');
  const response = await fetchImpl(url.href,{method:'GET',signal,mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store',headers:{Accept:'image/png'}});
  let reader;
  async function read(limit) {
    const declared = response.headers.get('content-length');
    if (!response.body || declared !== null && (!/^\d+$/.test(declared) || Number(declared) > limit)) throw new APIError('App icon too large.',502);
    reader = response.body.getReader(); const chunks=[]; let length=0;
    while (true) {
      if (signal?.aborted) throw new DOMException('Aborted','AbortError');
      const {done,value}=await reader.read();
      if (signal?.aborted) throw new DOMException('Aborted','AbortError');
      if (done) return chunks;
      length+=value.byteLength;
      if (length>limit) throw new APIError('App icon too large.',502);
      chunks.push(value);
    }
  }
  try {
    if (!response.ok) {
      let details={}; try { details=JSON.parse(await new Blob(await read(65536)).text()); } catch {}
      throw new APIError('App icon unavailable.',response.status,details && typeof details==='object'?details:{});
    }
    if (response.status !== 200 || (response.headers.get('content-type')||'').split(';')[0].trim().toLowerCase() !== 'image/png') throw new APIError('App icon format unavailable.',415);
    const blob = new Blob(await read(300*1024),{type:'image/png'}), data = new Uint8Array(await blob.arrayBuffer()), view = new DataView(data.buffer);
    // Check the PNG container and bound decoded pixels before the browser decodes it.
    const signature=[137,80,78,71,13,10,26,10];
    if (data.length<57 || signature.some((byte,i)=>data[i]!==byte) || view.getUint32(8)!==13 || view.getUint32(12)!==0x49484452) throw new APIError('Invalid app icon PNG.',415);
    const width=view.getUint32(16),height=view.getUint32(20);
    if (!width || !height || width*height>4_000_000) throw new APIError('Invalid app icon PNG dimensions.',415);
    let offset=8,hasData=false,ended=false;
    while (offset+12<=data.length) {
      const length=view.getUint32(offset),kind=view.getUint32(offset+4);
      if (length>data.length-offset-12 || offset!==8 && kind===0x49484452) break;
      if (kind===0x49444154 && length) hasData=true;
      offset+=length+12;
      if (kind===0x49454e44) {ended=length===0 && offset===data.length;break;}
    }
    if (!hasData || !ended) throw new APIError('Invalid app icon PNG.',415);
    if (signal?.aborted) throw new DOMException('Aborted','AbortError');
    return blob;
  } finally {
    try { if (reader) {await reader.cancel();reader.releaseLock();} else await response.body?.cancel(); } catch {}
  }
}

export function createLiveNativeMedia(root, options) {
  return createNativeHistoryMedia(root,{...options,readMedia:readLiveNativeMedia});
}
