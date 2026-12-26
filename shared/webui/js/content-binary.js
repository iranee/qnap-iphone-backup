import { t } from './i18n.js?v=1.3.0-20261224-native-1';
import {APIError} from './api.js?v=1.3.0-20261224-native-1';
import {escapeHTML as esc} from './ui.js?v=1.3.0-20261224-native-1';

const binaryLimit = 128 * 1024 * 1024;

export function encryptedAssetPath(value, backupID, base = document.baseURI) {
 const api = new URL('./api/',base), url = new URL(value,base);
 if (url.origin !== api.origin || !url.pathname.startsWith(api.pathname) || url.hash || url.username || url.password) throw new Error(t("文件请求路径无效。"));
 const path = url.pathname.slice(api.pathname.length);
 const parts = /^backups\/([a-f0-9]{32})\/content\/(media|download)\/[a-f0-9]{40}$/.exec(path);
 if (!parts || parts[1] !== backupID || url.search && !(parts[2] === 'media' && url.search === '?download=1')) throw new Error(t("文件请求路径无效。"));
 return url.search ? path.replace('/content/media/','/content/download/') : path;
}

export function assetDownloadHTML(url, label, {protectedMedia = false, name = '', className = ''} = {}) {
 if (!url) return '';
 const css = className ? ` class="${esc(className)}"` : '';
 return protectedMedia
  ? `<button type="button"${css} data-unlock-download="${esc(url)}" data-unlock-filename="${esc(name)}">${esc(label)}</button>`
  : `<a${css} href="${esc(url)}" download${name ? `="${esc(name)}"` : ''}>${esc(label)}</a>`;
}

export async function readEncryptedAsset(response, {expected = '', limit = binaryLimit} = {}) {
 const type = (response.headers.get('content-type') || '').split(';')[0];
 if (expected === 'image' ? !/^image\/(jpeg|png|gif|webp|heic|heif|avif)$/.test(type) : expected && !type.startsWith(expected+'/')) {
  await response.body?.cancel();
  throw new APIError(t("文件格式暂不支持预览。"),415);
 }
 const tooLarge = () => new APIError(t("此加密文件超过网页单文件读取上限，请导出标准备份后查看。"),413);
 if (Number(response.headers.get('content-length')) > limit) {
  await response.body?.cancel();
  throw tooLarge();
 }
 const reader = response.body?.getReader(), chunks = [];
 if (!reader) throw new APIError(t("未收到文件内容。"),502);
 let size = 0;
 try {
  for (;;) {
   const {value,done} = await reader.read();
   if (done) break;
   size += value.byteLength;
   if (size > limit) {
    await reader.cancel();
    throw tooLarge();
   }
   chunks.push(value);
  }
 } finally { reader.releaseLock(); }
 return new Blob(chunks,{type});
}
