import { getLocale, t } from './i18n.js?v=1.3.0-20261224-native-1';
import { setupFocusModality } from './focus.js?v=1.3.0-20261224-native-1';

export const $ = (selector, node = document) => node.querySelector(selector);
export const $$ = (selector, node = document) => [...node.querySelectorAll(selector)];
export const escapeHTML = (value) => String(value ?? '').replace(/[&<>"']/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
const paths = {
  trash:'<path d="M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7M14 10v7"/>',
  app:'<rect x="3" y="3" width="18" height="18" rx="4"/><path d="M3 9h18M8 6h.01M12 6h.01M8 14h8M8 17h5"/>',
  file:'<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/>',
  image:'<rect x="3" y="3" width="18" height="18" rx="3"/><circle cx="8" cy="8" r="1.5"/><path d="m3 17 5-5 4 4 4-6 5 7"/>',
  video:'<rect x="3" y="4" width="18" height="16" rx="3"/><path d="m10 8 6 4-6 4z"/>',
  up:'<path d="M12 20V4m-6 6 6-6 6 6"/>',
  grid:'<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
  list:'<path d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"/>',
  home: '<path d="m3 10 9-7 9 7v11h-6v-7H9v7H3z"/>',
  phone: '<rect x="6" y="2" width="12" height="20" rx="3"/><path d="M10 5h4M11 19h2"/>',
  archive: '<rect x="3" y="3" width="18" height="5" rx="1"/><path d="M5 8v12h14V8M10 12h4M12 15v4m-2-2 2 2 2-2"/>',
  history: '<path d="M3 11a9 9 0 1 1 2 7M3 4v7h7M12 7v5l3 2"/>',
  settings: '<path d="M4 6h6m4 0h6M4 12h10m4 0h2M4 18h3m4 0h9"/><circle cx="12" cy="6" r="2"/><circle cx="16" cy="12" r="2"/><circle cx="9" cy="18" r="2"/>',
  shield: '<path d="m12 2 8 4v6c0 5-8 10-8 10S4 17 4 12V6zM8 12l3 3 5-6"/>',
  user: '<circle cx="12" cy="7" r="4"/><path d="M4 21v-2a8 8 0 0 1 16 0v2"/>',
  plus: '<path d="M12 5v14M5 12h14"/>', chevron: '<path d="m9 5 7 7-7 7"/>',
  back: '<path d="m14 5-7 7 7 7"/>',
  lock: '<rect x="4" y="10" width="16" height="12" rx="2"/><path d="M8 10V6a4 4 0 0 1 8 0v4M12 15v3"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  check: '<circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/>',
  tick: '<path d="m5 12 4 4L19 6"/>',
  close: '<path d="m6 6 12 12M18 6 6 18"/>',
  cable: '<path d="M7 2v4M13 2v4M5 6h10v3a5 5 0 0 1-10 0zM10 14v3a4 4 0 0 0 8 0v-2M16 12h4v3h-4z"/>',
  folder: '<path d="M3 7V4h6l2 3h10v13H3z"/>',
  alert: '<path d="m12 3 10 18H2zM12 9v5M12 17v.01"/>',
  download: '<path d="M12 3v12m-5-5 5 5 5-5M4 16v5h16v-5"/>',
  'device-activity': Array.from({length:12},(_,i)=>`<rect x="11" y="1" width="2" height="5" rx="1" transform="rotate(${i*30} 12 12)" fill="currentColor" stroke="none" opacity="${(.2+.8*i/11).toFixed(2)}"/>`).join(''),
  wifi: '<path d="M2 8a16 16 0 0 1 20 0M5 12a11 11 0 0 1 14 0M8 16a6 6 0 0 1 8 0M12 20h.01"/>',
  restore: '<path d="M3 10a9 9 0 1 1 0 5M3 3v7h7M12 7v5l4 2"/>',
  refresh: '<path d="M20 7A9 9 0 0 0 4 5L2 8m0-5v5h5M4 17a9 9 0 0 0 16 2l2-3m0 5v-5h-5"/>'
};
const fs6Icons = { 'fs6-folder':'ic_folder.svg', 'fs6-tree-folder':'ic_ft_folder.svg', 'fs6-nas':'ic_ft_nas.svg', 'fs6-up':'ic_ct_arrow_gotop.svg' };
export const icon = (name) => Object.hasOwn(fs6Icons,name)
  ? `<img class="tk-fs6-icon" src="/static/images/${fs6Icons[name]}" width="24" height="24" alt="" aria-hidden="true" draggable="false">`
  : `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${paths[name] || paths.archive}</svg>`;
export function batteryIcon(percent, charging = false) {
  const level = Number.isFinite(percent) ? Math.min(100, Math.max(0, percent)) : 0;
  const fill = charging ? '#34c759' : level <= 20 ? '#ff3b30' : 'currentColor';
  const bolt = charging ? '<path d="M14.4.9 7.6 8.5h3.7l-1.5 5.6 6.8-7.6h-3.7z" fill="#fff" stroke="#1c1c1e" stroke-width="1.2" stroke-linejoin="round" paint-order="stroke"/>' : '';
  const r = 3.8, w = 23 * level / 100, n = value => +value.toFixed(2);
  const left = w < r ? Math.sqrt(r * r - (r - w) * (r - w)) : r, right = w > 23 - r ? r - Math.sqrt(r * r - (w - 23 + r) * (w - 23 + r)) : 0;
  const shape = w <= 0 ? '' : w < r
    ? `M${n(w)} ${n(r - left)}V${n(12 - r + left)}A${r} ${r} 0 0 1 0 ${12 - r}V${r}A${r} ${r} 0 0 1 ${n(w)} ${n(r - left)}z`
    : `M${r} 0H${n(Math.min(w, 23 - r))}${w > 23 - r ? `A${r} ${r} 0 0 1 ${n(w)} ${n(right)}V${n(12 - right)}A${r} ${r} 0 0 1 ${23 - r} 12` : 'V12'}H${r}A${r} ${r} 0 0 1 0 ${12 - r}V${r}A${r} ${r} 0 0 1 ${r} 0z`;
  return `<svg class="battery-icon" data-state="${charging ? 'charging' : level <= 20 ? 'low' : 'normal'}" viewBox="0 0 28 15" aria-hidden="true"><rect x=".5" y="1.5" width="23" height="12" rx="3.8" fill="currentColor" opacity=".3"/><path transform="translate(.5 1.5)" d="${shape}" fill="${fill}"/><path d="M24.8 5.1h.5a1.7 1.7 0 0 1 1.7 1.7v1.4a1.7 1.7 0 0 1-1.7 1.7h-.5z" fill="currentColor" opacity=".4"/>${bolt}</svg>`;
}
export function hydrateIcons(node = document) { $$('[data-icon]', node).forEach(el => { el.innerHTML = icon(el.dataset.icon); el.removeAttribute('data-icon'); }); }
export function bytes(value) { if (value === null || value === undefined || !Number.isFinite(Number(value)) || Number(value) < 0) return t("未提供"); let n = Number(value), unit = 0; const units = ['B', 'KB', 'MB', 'GB', 'TB']; while (n >= 1024 && unit < units.length - 1) { n /= 1024; unit++; } return `${n.toLocaleString(getLocale(), { maximumFractionDigits: unit ? 1 : 0 })} ${units[unit]}`; }
export function date(value) { if (!value) return t("尚无备份"); const d = new Date(value); return Number.isNaN(d.getTime()) ? t("时间未知") : d.toLocaleString(getLocale(), { month: 'long', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false }); }
export const stateLabel = (state) => ({ queued: t("等待执行"), running: t("正在执行"), waiting: t("等待手机确认"), archiving: t("正在保存历史版本"), succeeded: t("已完成"), failed: t("未完成"), cancelled: t("已取消"), interrupted: t("服务重启，任务中断"), paused: t("已暂停"), cancelling: t("正在取消") }[state] || t("状态待确认"));
export const kindLabel = (kind) => ({ 'migration-export':t("创建迁移包"), 'device-delete':t("删除设备"), 'old-work-cleanup':t("清理旧工作区"), activation:t("USB 在线激活"), importbackup:t("导入备份"),verifybackup:t("备份校验"),baseprepare:t("备份后续处理"),otherinspect:t("细分其他数据"),maintenance:t("空间维护"),backup: t("备份"), restore: t("还原"), pair: t("配对"), connect: t("连接设备"), wifi: t("无线准备"), export: t("导出"), inspect: t("读取内容"), appscan: t("分析 App 数据"), encryption: t("加密设置") }[kind] || t("任务"));
// "paused" is a stopped attempt in the server contract; retry starts a new task.
export const active = (task) => ['queued', 'running', 'waiting', 'archiving', 'cancelling'].includes(task.state);
let toastTimer, returnFocus, closeCallback, dialogScrollY=0, dialogRevision=0;
export const dialogVersion = () => dialogRevision;
export function toast(text) { clearTimeout(toastTimer); $('#tk-toast').textContent = text; $('#tk-toast').hidden = false; toastTimer = setTimeout(() => { $('#tk-toast').hidden = true; }, 5000); }
// Plain HTTP sessions may only support copying a document selection.
export async function copyText(value,{clipboard=globalThis.navigator?.clipboard,document=globalThis.document}={}){
 if(typeof value!=='string'||!value)throw new Error(t("没有可复制的文字。"));
 if(clipboard?.writeText){let timer;try{await Promise.race([clipboard.writeText(value),new Promise((_,reject)=>{timer=setTimeout(()=>reject(new Error(t("复制超时"))),1500);})]);return;}catch{}finally{clearTimeout(timer);}}
 if(!document?.body||typeof document.execCommand!=='function')throw new Error(t("浏览器未能写入剪贴板。"));
 const previous=document.activeElement,selection=document.getSelection?.(),ranges=[];
 if(selection)for(let i=0;i<selection.rangeCount;i++)ranges.push(selection.getRangeAt(i).cloneRange());
 const input=document.createElement('textarea');input.value=value;input.readOnly=true;input.setAttribute('aria-label',t("待复制的文字"));input.style.cssText='position:fixed;left:0;top:0;width:1px;height:1px;opacity:0;';
 try{document.body.append(input);input.select();if(!document.execCommand('copy'))throw new Error(t("浏览器未能写入剪贴板。"));}
 finally{input.remove();previous?.focus?.({preventScroll:true});if(selection){selection.removeAllRanges();for(const range of ranges)selection.addRange(range);}}
}
export function afterTransition(element, property, done) {
  const style = getComputedStyle(element);
  const times = value => value.split(',').map(part => parseFloat(part) * (part.trim().endsWith('ms') ? 1 : 1000));
  const durations = times(style.transitionDuration), delays = times(style.transitionDelay);
  const duration = Math.max(0, ...style.transitionProperty.split(',').map((name, i) => name.trim() === property || name.trim() === 'all' ? durations[i % durations.length] + delays[i % delays.length] : 0));
  let timer;
  const finish = () => { clearTimeout(timer); element.removeEventListener('transitionend', end); done(); };
  const end = event => { if (event.target === element && event.propertyName === property) finish(); };
  element.addEventListener('transitionend', end);
  timer = setTimeout(finish, duration ? duration + 50 : 0);
}
let dialogVisibilityChanged = () => {};
function addDialogResizeHandle(card) {
  const handle = document.createElement('div');
  handle.className = 'tk-dialog-resize';
  handle.tabIndex = 0;
  handle.setAttribute('role', 'group');
  handle.setAttribute('aria-label', t('调整窗口大小'));
  handle.setAttribute('aria-keyshortcuts', 'ArrowUp ArrowDown ArrowLeft ArrowRight');
  handle.title = t('调整窗口大小');
  card.append(handle);
  const resize = (width, height) => {
    card.style.setProperty('--tk-resize-width', `${Math.max(0, width)}px`);
    card.style.setProperty('--tk-resize-height', `${Math.max(0, height)}px`);
  };
  let drag;
  handle.addEventListener('pointerdown', event => {
    if (!event.isPrimary || event.button !== 0) return;
    const {width, height} = card.getBoundingClientRect();
    drag = {id:event.pointerId, x:event.clientX, y:event.clientY, width, height};
    handle.setPointerCapture(event.pointerId);
    event.preventDefault();
  });
  handle.addEventListener('pointermove', event => {
    if (drag?.id !== event.pointerId) return;
    // The dialog stays centered, so each side moves by half the size change.
    resize(drag.width + (event.clientX - drag.x) * 2, drag.height + (event.clientY - drag.y) * 2);
  });
  handle.addEventListener('lostpointercapture', () => { drag = undefined; });
  handle.addEventListener('keydown', event => {
    const delta = {ArrowLeft:[-24,0], ArrowRight:[24,0], ArrowUp:[0,-24], ArrowDown:[0,24]}[event.key];
    if (!Array.isArray(delta)) return;
    event.preventDefault();
    const {width, height} = card.getBoundingClientRect();
    resize(width + delta[0], height + delta[1]);
  });
}
export function closeDialog() { dialogRevision++; const callback = closeCallback; closeCallback = null; const wasOpen=!$('#tk-overlay').hidden; $('#tk-overlay').hidden = true; if(wasOpen)dialogVisibilityChanged(false); $('#tk-dialog').replaceChildren(); $('#main-content').inert = false; $('.tk-side').inert = false; document.documentElement.classList.remove('tk-modal-open'); callback?.(); if(wasOpen) window.scrollTo(0,dialogScrollY); if (returnFocus?.isConnected) returnFocus.focus({preventScroll:true}); }
export function dialog(html, { onClose, dismissible = true, scrollInset = false, footer = '', resizable = false } = {}) {
  dialogRevision++;
  const card = $('#tk-dialog');
  card.classList.remove('tk-directory-authorization');
  card.classList.remove('tk-risk-dialog');
  card.style.removeProperty('--tk-auth-width');
  card.style.removeProperty('--tk-auth-height');
  card.style.removeProperty('--tk-resize-width');
  card.style.removeProperty('--tk-resize-height');
  if ($('#tk-overlay').hidden) { returnFocus = document.activeElement; dialogScrollY=window.scrollY; }
  document.documentElement.style.setProperty('--tk-page-scroll',`${-dialogScrollY}px`);
  document.documentElement.classList.add('tk-modal-open');
  closeCallback = onClose; $('#tk-overlay').dataset.dismissible = String(dismissible);
  card.classList.toggle('tk-inset-scroll', scrollInset);
  card.classList.toggle('tk-fixed-actions', !!footer);
  card.classList.toggle('tk-resizable-dialog', resizable);
  card.innerHTML = scrollInset ? `<div class="tk-dialog-scroll">${html}</div>${footer}` : html+footer;
  if (resizable) addDialogResizeHandle(card);
  $('#tk-overlay').hidden = false;
  $('#main-content').inert = true; $('.tk-side').inert = true;
  dialogVisibilityChanged(true);
  hydrateIcons(card); (card.querySelector('button:not(:disabled),select,input:not([type=hidden])') || card).focus();
}
export const dialogHead = (name, title, description) => `<div class="tk-dialog-icon">${icon(name)}</div><h2 id="tk-dialog-title">${escapeHTML(title)}</h2><p class="tk-dialog-desc">${escapeHTML(description)}</p>`;
export const dialogError = () => '<p id="dialog-error" class="tk-form-error" role="alert" hidden></p>';
export function showDialogError(error) { const element = $('#dialog-error'); if (element) { element.textContent = [error.message, typeof error.guidance === 'string' ? error.guidance : ''].filter(Boolean).join('\n\n'); element.dataset.code = typeof error.code === 'string' ? error.code : ''; element.hidden = false; } else toast(error.message); }
export function setupDialogs({onVisibilityChange = () => {}} = {}) {
  dialogVisibilityChanged = onVisibilityChange;
  setupFocusModality();
  // visualViewport follows the mobile keyboard and Safari's changing chrome;
  // it changes layout only, never the selected device, task or form inputs.
  const viewport=window.visualViewport;
  const syncViewport=()=>{
    document.documentElement.style.setProperty('--tk-viewport-height',`${Math.max(1,Math.round(viewport?.height||window.innerHeight))}px`);
    document.documentElement.style.setProperty('--tk-viewport-top',`${Math.max(0,Math.round(viewport?.offsetTop||0))}px`);
  };
  syncViewport(); window.addEventListener('resize',syncViewport,{passive:true});
  viewport?.addEventListener('resize',syncViewport,{passive:true}); viewport?.addEventListener('scroll',syncViewport,{passive:true});
  $('#tk-overlay').addEventListener('click', event => { if (event.target === $('#tk-overlay') && $('#tk-overlay').dataset.dismissible !== 'false') closeDialog(); });
  document.addEventListener('keydown', event => {
    if ($('#tk-overlay').hidden) return;
    if (event.key === 'Escape' && $('#tk-overlay').dataset.dismissible !== 'false') { event.preventDefault(); closeDialog(); }
    if (event.key !== 'Tab') return;
    const focusable = $$('button:not(:disabled),select:not(:disabled),input:not(:disabled),a[href],iframe,[tabindex="0"]', $('#tk-dialog')).filter(el => !el.hidden && el.getClientRects().length > 0);
    const first = focusable[0], last = focusable.at(-1);
    if (!first) { event.preventDefault(); return; }
    if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
    if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
  });
}
