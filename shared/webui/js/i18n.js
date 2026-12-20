import core from './catalog-core.js?v=1.2.0-20261220-native-1';
import native from './catalog-native.js?v=1.2.0-20261220-native-1';
import content from './catalog-content.js?v=1.2.0-20261220-native-1';
import tasks from './catalog-task.js?v=1.2.0-20261220-native-1';
import backend from './backend-messages.js?v=1.2.0-20261220-native-1';
import next from './catalog-next.js?v=1.2.0-20261220-native-1';

const columns = ['en'];
const messages = Object.assign(Object.create(null), next, backend, tasks, content, core, native);
const placeholders = /\{(\d+)\}/g;
const root = globalThis.document?.documentElement;
const resolveAppLocale = root?.hasAttribute?.('data-system-locale');
// Standalone components and development fixtures use their declared language.
// The server supplies the effective app language for the current session.
let locale = resolveAppLocale ? 'zh-CN' : normalizeLocale(root?.lang || 'zh-CN');

function supportedLocale(value) {
  if (typeof value !== 'string') return '';
  value = value.trim().toLowerCase().replaceAll('_', '-');
  if (!/^[a-z]{2,8}(?:-[a-z0-9]{1,8})*$/.test(value)) return '';
  if (value === 'zh' || value === 'zh-cn' || value === 'zh-sg' || value === 'zh-hans' || value.startsWith('zh-hans-')) return 'zh-CN';
  if (value === 'en' || value.startsWith('en-')) return 'en';
  return '';
}

export function normalizeLocale(value) {
  return supportedLocale(value) || 'en';
}

export const getLocale = () => locale;
export const hasMessage = source => typeof source === 'string' && Object.hasOwn(messages, source);

function writeLocaleCookie(value) {
  document.cookie = `iphonebackup_lang=${encodeURIComponent(value)}; Path=/; SameSite=Strict; Max-Age=31536000${globalThis.location?.protocol === 'https:' ? '; Secure' : ''}`;
}

function desktopLocale() {
  const fallback = supportedLocale(root?.getAttribute?.('data-system-locale')) || supportedLocale(root?.lang) || 'en';
  let entry;
  try {
    entry = document.cookie?.split(';').map(item => item.trim()).find(item => item.startsWith('iphonebackup_lang=') || item === 'iphonebackup_lang');
  } catch { return fallback; }
  if (!entry) return fallback;
  let selected;
  try { selected = supportedLocale(decodeURIComponent(entry.slice('iphonebackup_lang='.length))); }
  catch { /* Malformed legacy cookies must follow the server language too. */ }
  if (selected !== fallback) {
    try { writeLocaleCookie(fallback); } catch {}
  }
  return fallback;
}

export function localePreference() {
  const value = desktopLocale();
  return {locale:value, preference:value};
}

export async function saveLocalePreference(value) {
  if (!['zh-CN', ...columns].includes(value)) throw new Error('Unsupported language');
  const response = await fetch('/api/preferences/language', {
    method: 'POST',
    headers: {'Content-Type': 'application/json', 'X-IPhoneBackup-CSRF': document.querySelector('meta[name="iphonebackup-csrf"]')?.content || ''},
    body: JSON.stringify({language: value})
  });
  const result = await response.json();
  if (!response.ok || result.language !== value) throw new Error(t('未能确认语言设置已保存。请重试。'));
  root.setAttribute('data-system-locale', value);
  root.lang = value;
  try { writeLocaleCookie(value); } catch {}
  try { localStorage.setItem('iphonebackup_lang', value); } catch {}
  return {locale: value, preference: value};
}

export function appLocaleFromResponse({ locale: value, preference }) {
  if (preference === 'auto') return desktopLocale();
  if (typeof value !== 'string') return null;
  return normalizeLocale(value);
}

function template(source) {
  if (locale === 'zh-CN') return source;
  const row = messages[source];
  return row?.[columns.indexOf(locale)] || row?.[0] || source;
}

function format(value, args) {
  return value.replace(placeholders, (token, index) => index < args.length ? String(args[index] ?? '') : token);
}

export function t(source, ...args) {
  return format(template(source), args);
}

// Markup templates already escape data at each insertion point. Escape the
// translated static text separately so catalog text cannot add HTML.
export function ht(source, ...escapedArgs) {
  const copy = template(source).replace(/[&<>"']/g, char => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  })[char]);
  return format(copy, escapedArgs);
}

export async function readAppLocale() {
  if (!resolveAppLocale) return null;
  try {
    const response = await fetch('/api/preferences/language', {cache: 'no-store'});
    if (response.ok) {
      const selected = supportedLocale((await response.json()).language);
      if (selected) root.setAttribute('data-system-locale', selected);
    }
  } catch {}
  return desktopLocale();
}

export function translateStatic(container) {
  for (const element of container.querySelectorAll('[data-i18n]')) {
    const node = Array.from(element.childNodes).find(child => child.nodeType === 3 && child.data.trim());
    if (node) node.data = node.data.replace(/\S[\s\S]*?(?=\s*$)/, () => t(element.dataset.i18n));
  }
  for (const attr of ['aria-label', 'aria-valuetext', 'title', 'alt', 'placeholder']) {
    const key = `data-i18n-${attr}`;
    for (const element of container.querySelectorAll(`[${key}]`)) {
      element.setAttribute(attr, t(element.getAttribute(key)));
    }
  }
}

if (resolveAppLocale) {
  const fromGateway = root.getAttribute('data-system-locale');
  const preference = root.getAttribute('data-app-language-preference');
  // The shell can outlive an account preference change in an embedded desktop.
  // Resolve the current account before rendering; keep the shell as an offline fallback.
  locale = await readAppLocale() ?? (fromGateway ? appLocaleFromResponse({ locale: fromGateway, preference }) : 'zh-CN');
  root.lang = locale;
  translateStatic(document);
  root.setAttribute('data-locale-ready', '');
}
