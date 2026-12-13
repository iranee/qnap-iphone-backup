importScripts('./vendor/libheif-1.23.5/libheif-bundle.js');

function limitHeicContext(heif,context) {
  const pointer = heif._heif_context_get_security_limits(context.$$.ptr);
  const view = new DataView(heif.HEAPU8.buffer);
  if (!pointer || view.getUint8(pointer) !== 4) throw new Error('Unsupported decoder ABI');
  // 固定 libheif 1.23.5 wasm32 的 heif_security_limits v4 布局，限额在解析输入前生效。
  view.setBigUint64(pointer + 8,32_000_000n,true);
  view.setBigUint64(pointer + 16,1024n,true);
  view.setUint32(pointer + 32,4 * 1024 ** 2,true);
  view.setBigUint64(pointer + 40,128n * 1024n ** 2n,true);
  view.setBigUint64(pointer + 64,192n * 1024n ** 2n,true);
  view.setUint32(pointer + 80,1024,true);
  view.setUint32(pointer + 84,32,true);
}

let ready;

self.onmessage = async event => {
  let images = [], heif, decoder, code = 'heic_input_invalid';
  try {
    const {blob,edge} = event.data;
    if (!(blob instanceof Blob) || !['image/heic','image/heif'].includes(blob.type) || !blob.size || blob.size > 32 * 1024 ** 2 || ![320,2048].includes(edge)) throw new Error('Invalid input');
    code = 'heic_decoder_unavailable';
    // 工厂函数返回的不是标准 Promise，没有 catch；启动失败时 ready 保持为空，下一张图会重试。
    heif = ready ||= await libheif();
    decoder = heif.heif_context_alloc();
    if (!decoder) throw new Error('No decoder');
    limitHeicContext(heif,decoder);
    code = 'heic_parse_failed';
    const parsed = heif.heif_context_read_from_memory(decoder,new Uint8Array(await blob.arrayBuffer()));
    if (parsed.code !== heif.heif_error_code.heif_error_Ok) throw new Error('Invalid HEIC');
    const ids = heif.heif_js_context_get_list_of_top_level_image_IDs(decoder);
    if (!Array.isArray(ids) || !ids.length) throw new Error('No image');
    for (const id of ids) {
      const handle = heif.heif_js_context_get_image_handle(decoder,id);
      if (!handle || handle.code) throw new Error('Invalid image');
      images.push(new heif.HeifImage(handle));
    }
    const image = images.find(item => item.is_primary()) || images[0];
    if (!image) throw new Error('No image');
    const width = image.get_width(), height = image.get_height();
    code = 'heic_dimensions_limit';
    if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1 || width * height > 32_000_000) throw new Error('Image dimensions exceed preview limit');
    code = 'heic_decode_failed';
    const pixels = await new Promise((resolve,reject) => image.display(new ImageData(width,height), data => data ? resolve(data) : reject(new Error('Decode failed'))));
    code = 'heic_render_failed';
    const source = new OffscreenCanvas(width,height);
    source.getContext('2d').putImageData(pixels,0,0);
    const ratio = Math.min(1,edge / Math.max(width,height));
    const canvas = new OffscreenCanvas(Math.max(1,Math.round(width*ratio)),Math.max(1,Math.round(height*ratio)));
    const context = canvas.getContext('2d');
    context.fillStyle = '#fff'; context.fillRect(0,0,canvas.width,canvas.height);
    context.drawImage(source,0,0,canvas.width,canvas.height);
    const output = await canvas.convertToBlob({type:'image/jpeg',quality:0.86});
    self.postMessage({ok:true,blob:output});
  } catch {
    self.postMessage({ok:false,code});
  } finally {
    for (const image of images) image.free();
    if (decoder) heif.heif_context_free(decoder);
  }
};
