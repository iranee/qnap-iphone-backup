let decoding = Promise.resolve(), idle = null, idleTimer;
const retire = () => { clearTimeout(idleTimer); idle?.terminate(); idle = null; };
const imageError = code => Object.assign(new Error(code),{code});
const workerErrors = new Set(['heic_input_invalid','heic_decoder_unavailable','heic_parse_failed','heic_dimensions_limit','heic_decode_failed','heic_render_failed']);

export async function decodeNativeImage(blob, {signal, thumbnail = false} = {}) {
  if (signal?.aborted) throw new DOMException('Aborted','AbortError');
  if (!['image/heic','image/heif'].includes(blob.type)) return blob;
  if (!blob.size) throw imageError('heic_input_invalid');
  if (blob.size > 32 * 1024 ** 2) throw imageError('media_input_limit');
  // 小缩略图连续解码时复用同一个 Worker，省掉每张图重新加载解码器的时间。
  const reuse = thumbnail && blob.size <= 1024 ** 2, previous = decoding;
  let unlock;
  decoding = new Promise(resolve => { unlock = resolve; });
  try {
    await previous;
    if (signal?.aborted) throw new DOMException('Aborted','AbortError');
    return await new Promise((resolve,reject) => {
      let worker, timer;
      const finish = (error,result) => {
        clearTimeout(timer); signal?.removeEventListener('abort',abort);
        if (worker) {
          worker.onmessage = worker.onerror = worker.onmessageerror = null;
          if (reuse && !error) { retire(); idle = worker; idleTimer = setTimeout(retire,15000); idleTimer?.unref?.(); }
          else worker.terminate();
        }
        error ? reject(error) : resolve(result);
      };
      const abort = () => finish(new DOMException('Aborted','AbortError'));
      try {
        if (reuse && idle) { clearTimeout(idleTimer); worker = idle; idle = null; }
        else worker = new Worker(new URL('./native-heic-worker.js?v=1.0.0-20261213-native-1',import.meta.url));
        worker.onmessage = event => {
          const result = event.data;
          if (!result?.ok) finish(imageError(workerErrors.has(result?.code)?result.code:'heic_decode_failed'));
          else if (!(result.blob instanceof Blob) || result.blob.type !== 'image/jpeg' || !result.blob.size || result.blob.size > 16 * 1024 ** 2) finish(imageError('heic_render_failed'));
          else finish(null,result.blob);
        };
        worker.onerror = () => finish(imageError('heic_decoder_unavailable'));
        worker.onmessageerror = () => finish(imageError('heic_render_failed'));
        timer = setTimeout(() => finish(imageError('heic_timeout')),18000);
        signal?.addEventListener('abort',abort,{once:true});
        if (signal?.aborted) { abort(); return; }
        worker.postMessage({blob,edge:thumbnail ? 320 : 2048});
      } catch (error) { finish(error); }
    });
  } finally { unlock(); }
}
