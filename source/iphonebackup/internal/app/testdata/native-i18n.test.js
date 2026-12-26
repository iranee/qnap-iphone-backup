'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const test = require('node:test');
const {boot,dom,pageScript,apiCatalog} = require('./i18n-test-helpers');

const root = path.resolve(__dirname, '..');
const nativeRoot = path.join(root, 'webui', 'js');
const languages = ['en'];
const readNative = name => fs.readFileSync(path.join(nativeRoot, name), 'utf8');

function loadCatalog(name) {
  const source = readNative(name);
  assert.match(source, /^export default\s*\{/m, `${name}: expected a literal catalog`);
  const value = vm.runInNewContext(source.replace(/^export default\s+/m, 'globalThis.catalog = '), {}, {
    filename: name,
    timeout: 1000
  });
  // Normalize VM arrays to this realm for strict placeholder comparisons.
  return JSON.parse(JSON.stringify(value));
}

// Execute the production ES module in an isolated browser fixture, including its
// asynchronous bootstrap. Only imports/exports are adapted for the Node VM.
async function bootNative({cookie = '', system = 'zh-CN', lang = 'en', stored = {}, protocol = 'https:', cookieWriteThrows = false, csrf = 'synthetic-csrf-token', fetchResponse} = {}) {
  const attributes = system === null ? {} : {'data-system-locale': system};
  const element = {
    lang,
    hasAttribute: key => Object.hasOwn(attributes, key),
    getAttribute: key => attributes[key] ?? null,
    setAttribute: (key, value) => { attributes[key] = value; }
  };
  const input = {
    attributes: {'data-i18n-placeholder': '输入设备名称确认'},
    getAttribute(key) { return this.attributes[key] ?? null; },
    setAttribute(key, value) { this.attributes[key] = value; }
  };
  const text = {dataset: {i18n: '保存语言'}, childNodes: [{nodeType: 3, data: ' Save language '}]};
  const cookieWrites = [], storageReads = [], storageWrites = [], requests = [], values = {...stored};
  let currentCookie = cookie;
  const document = {
    documentElement: element,
    querySelector: selector => selector === 'meta[name="iphonebackup-csrf"]' ? {content: csrf} : null,
    querySelectorAll(selector) {
      if (selector === '[data-i18n]') return [text];
      if (selector === '[data-i18n-placeholder]') return [input];
      return [];
    }
  };
  Object.defineProperty(document, 'cookie', {
    get: () => currentCookie,
    set(value) {
      cookieWrites.push(value);
      if (cookieWriteThrows) throw Error('cookie blocked');
      const remaining = currentCookie.split(';').map(item => item.trim()).filter(item => item && !item.startsWith('iphonebackup_lang=') && item !== 'iphonebackup_lang');
      currentCookie = [...remaining, value.split(';')[0]].join('; ');
    }
  });
  const context = vm.createContext({
    document, location: {protocol},
    localStorage: {
      getItem(key) { storageReads.push(key); return values[key] ?? null; },
      setItem(key, value) { storageWrites.push({key, value}); values[key] = value; }
    },
    fetch(url, options = {}) {
      requests.push({url, options});
      if (fetchResponse) return fetchResponse(url, options);
      const language = options.method === 'POST' ? JSON.parse(options.body).language : attributes['data-system-locale'];
      return Promise.resolve({ok: true, json: async () => ({language, locale: language})});
    },
    loadCatalog
  });
  let source = readNative('i18n.js').replace(/^import (\w+) from '\.\/([^'?]+)[^']*';/gm, 'const $1 = loadCatalog("$2");');
  const exports = [...source.matchAll(/^export (?:async )?(?:function|const) (\w+)/gm)].map(match => match[1]);
  source = source.replace(/^export /gm, '');
  const api = await vm.runInContext(`(async () => {${source}\nreturn {${exports.join(',')}};})()`, context, {timeout: 1000});
  return {api, document, input, text, attributes, cookieWrites, storageReads, storageWrites, values, requests,
    setFetch(handler) { fetchResponse = handler; }};
}

const retiredLocales = ['ja', 'de', 'fr', 'es'];
const invalidCookies = [...retiredLocales, 'corrupt', '%', '%E0%A4%A', 'en-<script>', 'en--US', 'zh--CN', ''];

for (const value of invalidCookies) {
  test(`native legacy/corrupt cookie follows server, root, then English and is repaired (${value || 'empty'})`, async () => {
    for (const [system, lang, expected] of [['zh-CN', 'en', 'zh-CN'], ['en', 'zh-CN', 'en'], ['ja', 'zh-CN', 'zh-CN'], ['', 'en-GB', 'en'], ['corrupt', 'fr', 'en']]) {
      const f = await bootNative({cookie: `other=untouched; iphonebackup_lang=${value}`, system, lang});
      assert.equal(f.api.getLocale(), expected);
      assert.equal(f.api.localePreference().preference, expected);
      assert.equal(await f.api.readAppLocale(), expected);
      assert.equal(f.document.documentElement.lang, expected);
      assert.equal(f.attributes['data-locale-ready'], '');
      assert.equal(f.document.cookie, `other=untouched; iphonebackup_lang=${expected}`);
      assert.equal(f.cookieWrites.length, 1, 'repair once, never loop on subsequent reads');
      assert.match(f.cookieWrites[0], /; Path=\/; SameSite=Strict; Max-Age=31536000; Secure$/);
    }
  });
}

test('native fallback tolerates an unavailable cookie store and repairs a bare cookie name', async () => {
  const blocked = await bootNative({cookie: 'iphonebackup_lang=%', system: 'en', lang: 'zh-CN', cookieWriteThrows: true});
  assert.equal(blocked.api.getLocale(), 'en');
  const bare = await bootNative({cookie: 'iphonebackup_lang', system: 'zh-CN'});
  assert.equal(bare.document.cookie, 'iphonebackup_lang=zh-CN');
  assert.equal(bare.cookieWrites.length, 1);
});

test('native normalization matches the bilingual Go fixtures without accepting retired or malformed tags', async () => {
  const {api} = await bootNative();
  const fixtures = JSON.parse(fs.readFileSync(path.join(root, '../i18n/testdata/locale-cases.json'), 'utf8'));
  for (const {input, expected} of fixtures) assert.equal(api.normalizeLocale(input), expected || 'en', input);
  for (const value of [...retiredLocales, 'ja-JP', 'de-DE', 'fr-FR', 'es-ES', null, undefined, {}, 42]) {
    assert.equal(api.normalizeLocale(value), 'en');
  }
});

test('native general language supersedes valid old cookies and legacy storage', async () => {
  for (const locale of ['zh-CN', 'en']) {
    const stale = locale === 'en' ? 'zh-CN' : 'en';
    const f = await bootNative({cookie: `iphonebackup_lang=${stale}`, system: locale, stored: {iphonebackup_lang: stale, iphonebackup_guide_lang: 'de'}});
    assert.equal(f.api.getLocale(), locale);
    assert.equal(f.api.localePreference().preference, locale);
    assert.equal(f.document.cookie, `iphonebackup_lang=${locale}`);
    assert.equal(f.cookieWrites.length, 1, 'conflicting valid cookie is repaired to the general language');
    assert.deepEqual(f.storageReads, []);
    const matching = await bootNative({cookie: `iphonebackup_lang=${locale}`, system: locale});
    assert.equal(matching.cookieWrites.length, 0, 'matching cookies need no rewrite');
  }
});

test('native reads the general preference API before rendering and falls back to the server attribute', async () => {
  const f = await bootNative({cookie: 'iphonebackup_lang=zh-CN', system: 'zh-CN', fetchResponse: async () => ({ok: true, json: async () => ({language: 'en', locale: 'en'})})});
  assert.equal(f.api.getLocale(), 'en');
  assert.equal(f.attributes['data-system-locale'], 'en');
  assert.equal(f.requests[0].url, '/api/preferences/language');
  assert.equal(f.requests[0].options.method || 'GET', 'GET');
  assert.equal(f.requests[0].options.cache, 'no-store');
  assert.equal(f.document.documentElement.lang, 'en');
  for (const fetchResponse of [
    async () => { throw Error('offline'); },
    async () => ({ok: false, json: async () => ({language: 'en'})}),
    async () => ({ok: true, json: async () => { throw Error('bad JSON'); }}),
    async () => ({ok: true, json: async () => ({language: 'ja'})})
  ]) {
    const fallback = await bootNative({cookie: 'iphonebackup_lang=en', system: 'zh-CN', fetchResponse});
    assert.equal(fallback.api.getLocale(), 'zh-CN');
    assert.equal(await fallback.api.readAppLocale(), 'zh-CN');
    assert.equal(fallback.attributes['data-system-locale'], 'zh-CN');
  }
  const isolated = await bootNative({system: null, lang: 'en', cookie: 'iphonebackup_lang=zh-CN'});
  assert.equal(isolated.api.getLocale(), 'en');
  assert.equal(await isolated.api.readAppLocale(), null);
  assert.equal(isolated.requests.length, 0, 'isolated modules do not fetch an account preference');
});

for (const key of ['iphonebackup_lang', 'iphonebackup_guide_lang']) {
  test(`legacy ${key} storage cannot select a retired language in native or login UI`, async () => {
    for (const value of [...retiredLocales, 'corrupt', '%E0%A4%A']) {
      for (const expected of ['zh-CN', 'en']) {
        const stored = {[key]: value};
        const f = await bootNative({system: expected, lang: expected === 'en' ? 'zh-CN' : 'en', stored});
        assert.equal(f.api.getLocale(), expected);
        assert.equal(f.api.localePreference().locale, expected);
        assert.deepEqual(f.storageReads, [], 'native UI deliberately uses the server, not legacy storage');
        const login = boot({stored, languages: [expected]});
        assert.equal(login.api.getLocale(), expected);
        assert.equal(login.values.iphonebackup_lang, expected);
        assert.match(login.document.cookie, new RegExp(`iphonebackup_lang=${expected};`));
      }
    }
  });
}

test('native saves only canonical Chinese/English and reloads both text and placeholder on language changes', async () => {
  let f = await bootNative({cookie: 'iphonebackup_lang=zh-CN'});
  for (const locale of ['en', 'zh-CN', 'en']) {
    const previous = f.api.getLocale();
    const result = await f.api.saveLocalePreference(locale);
    const request = f.requests.at(-1);
    assert.equal(request.url, '/api/preferences/language');
    assert.equal(request.options.method, 'POST');
    assert.deepEqual(JSON.parse(request.options.body), {language: locale});
    assert.equal(request.options.headers['Content-Type'], 'application/json');
    assert.equal(request.options.headers['X-IPhoneBackup-CSRF'], 'synthetic-csrf-token');
    assert.equal(f.attributes['data-system-locale'], locale);
    assert.equal(f.values.iphonebackup_lang, locale);
    assert.equal(f.api.getLocale(), previous, 'save waits for the caller to reload rather than changing the module locale');
    assert.equal(result.locale, locale);
    assert.equal(result.preference, locale);
    assert.equal(f.api.appLocaleFromResponse(result), locale);
    f = await bootNative({cookie: f.document.cookie, system: locale});
    assert.equal(f.api.getLocale(), locale);
    assert.equal(f.input.attributes.placeholder, locale === 'zh-CN' ? '输入设备名称确认' : messages['输入设备名称确认'][0]);
    assert.equal(f.text.childNodes[0].data, ` ${f.api.t('保存语言')} `);
    const key = '取消固定后，保留策略可能自动清理 {0} 份备份。请核对后确认。';
    assert.equal(f.api.t(key, 3), (locale === 'zh-CN' ? key : messages[key][0]).replace('{0}', '3'));
    assert.equal(f.api.ht('<b>{0}</b>', '&lt;data&gt;'), '&lt;b&gt;&lt;data&gt;&lt;/b&gt;');
    assert.equal(f.api.t('unknown {0}', '$&'), 'unknown $&');
  }
  const before = f.document.cookie, requests = f.requests.length, storageWrites = f.storageWrites.length;
  for (const value of [...invalidCookies, 'auto', 'zh', 'en-US', 'EN', 'zh-cn', ' en ', null, undefined, {}, 42]) {
    await assert.rejects(f.api.saveLocalePreference(value), /Unsupported language/);
  }
  assert.equal(f.document.cookie, before);
  assert.equal(f.requests.length, requests, 'only the two exact supported values may be submitted');
  assert.equal(f.storageWrites.length, storageWrites);
  const http = await bootNative({protocol: 'http:'});
  await http.api.saveLocalePreference('en');
  assert.doesNotMatch(http.cookieWrites.at(-1), /Secure/);
});

test('native preference save stays pending through response JSON and commits local state only on success', async () => {
  const f = await bootNative({cookie: 'iphonebackup_lang=zh-CN', system: 'zh-CN', stored: {iphonebackup_lang: 'zh-CN'}});
  let finishRequest, finishJSON, completed = false;
  f.setFetch(() => new Promise(resolve => { finishRequest = resolve; }));
  const save = f.api.saveLocalePreference('en').then(result => { completed = true; return result; });
  const unchanged = () => {
    assert.equal(completed, false);
    assert.equal(f.document.cookie, 'iphonebackup_lang=zh-CN');
    assert.equal(f.values.iphonebackup_lang, 'zh-CN');
    assert.equal(f.attributes['data-system-locale'], 'zh-CN');
    assert.equal(f.document.documentElement.lang, 'zh-CN');
    assert.equal(f.cookieWrites.length, 0);
    assert.equal(f.storageWrites.length, 0);
  };
  await Promise.resolve(); unchanged();
  finishRequest({ok: true, json: () => new Promise(resolve => { finishJSON = resolve; })});
  await Promise.resolve(); await Promise.resolve(); unchanged();
  finishJSON({language: 'en', locale: 'en'});
  await save;
  assert.equal(completed, true);
  assert.equal(f.document.cookie, 'iphonebackup_lang=en');
  assert.equal(f.values.iphonebackup_lang, 'en');
  assert.equal(f.attributes['data-system-locale'], 'en');
  assert.equal(f.document.documentElement.lang, 'en');
  assert.equal(f.api.getLocale(), 'zh-CN', 'translation module keeps its current locale until caller reloads');
});

test('failed native saves never change cookies, storage, root language or module preference', async () => {
  for (const handler of [
    async () => { throw Error('offline'); },
    async () => ({ok: false, json: async () => ({language: 'en', locale: 'en'})}),
    async () => ({ok: true, json: async () => ({language: 'zh-CN', locale: 'zh-CN'})}),
    async () => ({ok: true, json: async () => ({})}),
    async () => ({ok: true, json: async () => { throw Error('bad JSON'); }})
  ]) {
    const f = await bootNative({cookie: 'iphonebackup_lang=zh-CN', stored: {iphonebackup_lang: 'zh-CN'}});
    f.setFetch(handler);
    await assert.rejects(f.api.saveLocalePreference('en'));
    assert.equal(f.document.cookie, 'iphonebackup_lang=zh-CN');
    assert.equal(f.values.iphonebackup_lang, 'zh-CN');
    assert.equal(f.attributes['data-system-locale'], 'zh-CN');
    assert.equal(f.document.documentElement.lang, 'zh-CN');
    assert.equal(f.api.localePreference().preference, 'zh-CN');
    assert.equal(f.api.getLocale(), 'zh-CN');
    assert.equal(f.cookieWrites.length, 0);
    assert.equal(f.storageWrites.length, 0);
  }
});

function loginFixture({locale = 'en', errorCode = '', errorText = '', withI18n = true} = {}) {
  const app = boot({cookie: `iphonebackup_lang=${locale}`, systemLocale: locale, location: {protocol: 'https:', pathname: '/login'}});
  const nodes = dom(app);
  app.api.register(apiCatalog);
  nodes.get('password').value = 'synthetic-unsent-password';
  nodes.get('togglePassword').hidden = true;
  nodes.get('login-error').setAttribute('data-error-code', errorCode);
  nodes.get('login-error').textContent = errorText;
  nodes.get('login-title').setAttribute('data-i18n', 'nativeLogin.brand');
  nodes.get('login-description').setAttribute('data-i18n', 'login.subtitle');
  if (!withI18n) delete app.window.IPhoneBackupI18n;
  vm.runInContext(pageScript('login.html'), app.context, {filename: 'static/js/login.js', timeout: 1000});
  return {...app, ...nodes};
}

test('login follows application locale events without a language entry and preserves password draft and visibility', () => {
  for (const webRoot of [path.join(root, 'webui'), path.resolve(root, '../../../../shared/webui')]) {
    const html = fs.readFileSync(path.join(webRoot, 'login.html'), 'utf8');
    assert.doesNotMatch(html, /loginToolbar|data-lang=|id="lang-(?:en|zh-CN)"/, 'login must not expose an independent language entry');
  }
  const f = loginFixture();
  const password = f.get('password'), toggle = f.get('togglePassword');
  assert.equal(toggle.hidden, false);
  // 按钮里只有眼睛图标，名称写在 aria-label 上。
  assert.equal(toggle.getAttribute('aria-label'), 'Show password');
  assert.equal(toggle.textContent, '');
  assert.equal(toggle.getAttribute('aria-pressed'), 'false');
  toggle.handlers.click();
  assert.equal(password.type, 'text');
  assert.equal(toggle.getAttribute('aria-label'), 'Hide password');
  assert.equal(toggle.getAttribute('aria-pressed'), 'true');
  for (const [locale, label, brand] of [['zh-CN', '隐藏密码', 'iPhone 备份'], ['en', 'Hide password', 'iPhone Backup']]) {
    f.api.setLocale(locale);
    assert.equal(f.api.getLocale(), locale);
    assert.equal(f.document.documentElement.lang, locale);
    assert.equal(f.events.at(-1).type, 'iphonebackup:localechange');
    assert.equal(f.get('login-title').textContent, brand);
    assert.equal(toggle.getAttribute('aria-label'), label);
    assert.equal(password.type, 'text');
    assert.equal(password.value, 'synthetic-unsent-password');
  }
  toggle.handlers.click();
  assert.equal(password.type, 'password');
  assert.equal(toggle.getAttribute('aria-label'), 'Show password');
  assert.equal(toggle.getAttribute('aria-pressed'), 'false');
  assert.equal(password.value, 'synthetic-unsent-password');
  assert.equal(f.requests.length, 0);
});

for (const code of ['api.login_invalid_credentials', 'api.login_unavailable']) {
  test(`external login retranslates known server error ${code}`, () => {
    const f = loginFixture({errorCode: code, errorText: 'synthetic server fallback'});
    for (const locale of ['en', 'zh-CN', 'en']) {
      f.api.setLocale(locale);
      assert.equal(f.get('login-error').textContent, apiCatalog[locale][code]);
      assert.equal(f.get('password').value, 'synthetic-unsent-password');
    }
  });
}

for (const code of ['', 'unknown_vendor_error']) {
  test(`external login preserves a server error without a known translation (${code || 'no code'})`, () => {
    const original = '<synthetic-error> & details';
    const f = loginFixture({errorCode: code, errorText: original});
    f.api.setLocale('zh-CN');
    f.api.setLocale('en');
    assert.equal(f.get('login-error').textContent, original);
    assert.equal(f.get('login-error').innerHTML, '');
  });
}

for (const [locale, show, hide] of [['en', 'Show password', 'Hide password'], ['zh-CN', '显示密码', '隐藏密码']]) {
  test(`external login password visibility works without the locale runtime (${locale})`, () => {
    const f = loginFixture({locale, withI18n: false});
    assert.equal(f.nodes.has('loginToolbar'), false);
    assert.equal(f.get('togglePassword').hidden, false);
    assert.equal(f.get('togglePassword').getAttribute('aria-label'), show);
    f.get('togglePassword').handlers.click();
    assert.equal(f.get('togglePassword').getAttribute('aria-label'), hide);
    assert.equal(f.get('password').type, 'text');
    assert.equal(f.get('password').value, 'synthetic-unsent-password');
  });
}

test('external login keeps a native CSRF-protected POST form without intercepting submission', () => {
  const html = fs.readFileSync(path.join(root, 'webui', 'login.html'), 'utf8');
  assert.match(html, /<form\b[^>]*method="post"[^>]*action="\/login"[^>]*id="loginForm"/);
  assert.match(html, /<input\b[^>]*type="hidden"[^>]*name="csrf_token"[^>]*value="\{\{\.CSRFToken\}\}"/);
  assert.match(html, /<input\b[^>]*type="hidden"[^>]*name="next"[^>]*value="\{\{\.Next\}\}"/);
  assert.match(html, /<button\b[^>]*id="togglePassword"[^>]*type="button"/);
  assert.match(html, /<button\b[^>]*id="submitButton"[^>]*type="submit"/);
  const f = loginFixture();
  for (const node of f.nodes.values()) assert.equal(node.handlers.submit, undefined);
  assert.doesNotMatch(pageScript('login.html'), /\b(?:fetch|XMLHttpRequest|preventDefault)\b|\.onsubmit\s*=/);
  assert.equal(f.requests.length, 0);
});

const additions = loadCatalog('catalog-native.js');
// Deliberately test the merge contract, not whether i18n.js has been wired by
// the integration owner. This test performs no requests or device operations.
const messages = Object.assign(Object.create(null),
  ...['catalog-next.js', 'backend-messages.js', 'catalog-task.js', 'catalog-content.js', 'catalog-core.js'].map(loadCatalog),
  additions);
// Startup copy is bilingual and local to app.js within the startup-only change scope.
const nextAppSource = fs.readFileSync(path.join(root, 'webui', 'js', 'app.js'), 'utf8');
const startupCopy = vm.runInNewContext('(' + nextAppSource.match(/const startupMessages=(\{[\s\S]*?\n\});/)[1] + ')', {}, {timeout:1000});
for (const [chinese, english] of Object.values(startupCopy)) messages[chinese] = [english];

function placeholders(text) {
  return [...text.matchAll(/\{\d+\}/g)].map(match => match[0]).sort();
}

function checkRow(key, catalog, origin) {
  const row = catalog[key];
  assert.ok(Array.isArray(row), `${origin}: missing key ${JSON.stringify(key)}`);
  assert.equal(row.length, languages.length, `${origin}: one English translation required for ${key}`);
  for (const [index, language] of languages.entries()) {
    assert.ok(typeof row[index] === 'string' && row[index].trim(), `${origin}: ${language} is empty for ${key}`);
    assert.deepEqual(placeholders(row[index]), placeholders(key), `${origin}: ${language} placeholder mismatch for ${key}`);
  }
}

function decodeLiteral(quote, body) {
  return vm.runInNewContext(quote + body + quote, {}, {timeout: 1000});
}

function sourceKeys(source) {
  const keys = new Set();
  // Direct t/ht calls, including those inside HTML template attributes.
  for (const match of source.matchAll(/\b(?:t|T|ht)\(\s*(['"])((?:\\.|(?!\1)[^\\\r\n])*)\1/g)) {
    const value = decodeLiteral(match[1], match[2]);
    if (/\p{Script=Han}/u.test(value)) keys.add(value);
  }
  // Also cover literal labels passed through row()/ht(label), ternary branches,
  // device-info rows and error/state maps passed to t(variable). Scan each quote
  // style separately so HTML attribute quotes do not hide nested UI strings.
  for (const [quote, pattern] of [
    ["'", /'((?:\\.|[^'\\\r\n])*)'/g],
    ['"', /"((?:\\.|[^"\\\r\n])*)"/g]
  ]) {
    for (const match of source.matchAll(pattern)) {
      const body = match[1];
      if (!/\p{Script=Han}/u.test(body) || !/^[\p{Script=Han}A-Za-z{（]/u.test(body.trimStart())) continue;
      if (/[<>`]|\$\{/.test(body)) continue;
      keys.add(decodeLiteral(quote, body));
    }
  }
  return keys;
}

const sources = Object.fromEntries(['native-platform.js', 'native-operations.js', 'connections.js', 'settings-view.js', 'task-view.js', 'restore-start.js'].map(name => [name, sourceKeys(readNative(name))]));
for (const name of ['app.js', 'app-update.js', 'more.js', 'workflow.js', 'history.js', 'media-viewer.js']) sources[`next/${name}`] = sourceKeys(fs.readFileSync(path.join(root, 'webui', 'js', name), 'utf8'));

test('all native catalog rows retain their counts, one English column and numbered placeholders', () => {
  // Declared counts include the two pre-existing duplicate keys; pruning language
  // columns must not discard any row or mask a placeholder error in an earlier row.
  for (const [name, rows, keys] of [
    ['catalog-core.js', 703, 703], ['catalog-native.js', 521, 521], // Includes the unified notification-settings entry.
    ['catalog-content.js', 519, 518], ['catalog-task.js', 799, 799],
    ['backend-messages.js', 1069, 1068], ['catalog-next.js', 581, 581] // Includes the speed-test cancel/elapsed, access-range, About and Liquid Glass entries.
  ]) {
    const entries = [...readNative(name).matchAll(/^\s*("(?:\\.|[^"\\])*"):\s*(\[.*\]),?\s*$/gm)];
    if (name === 'catalog-native.js') {
      const declaredKeys = entries.map(([, keyJSON]) => JSON.parse(keyJSON));
      assert.ok(entries.length >= rows, `${name}: existing catalog coverage must remain`);
      assert.equal(declaredKeys.length, new Set(declaredKeys).size, `${name}: duplicate keys must not overwrite translations`);
      assert.equal(Object.keys(loadCatalog(name)).length, entries.length, `${name}: every declared row must load`);
    } else {
      assert.equal(entries.length, rows, `${name}: no catalog rows may be lost`);
      assert.equal(Object.keys(loadCatalog(name)).length, keys, `${name}: all source keys remain`);
    }
    for (const [, keyJSON, rowJSON] of entries) {
      const key = JSON.parse(keyJSON);
      checkRow(key, {[key]: JSON.parse(rowJSON)}, name);
    }
  }
});

test('device connection policy labels and safety errors resolve in Chinese and English', async () => {
  const keys=['设备连接策略','更改连接方式','自动（USB 优先）','仅 USB','仅 Wi-Fi','连接方式待确认','连接方式无效，请重新读取设置。','连接方式保存后未能确认，请重新读取设置；不要重复提交。'];
  for(const locale of ['zh-CN','en']) {
    const {api}=await bootNative({cookie:`iphonebackup_lang=${locale}`, system:locale});
    for(const key of keys) { const text=api.t(key);assert.ok(text);if(locale==='zh-CN')assert.equal(text,key);else assert.notEqual(text,key); }
  }
});

test('portable sync and unlock wait messages resolve in Chinese and English', async () => {
  const keys = [
    '设备设置已保存，但备份目录内的迁移配置未能同步；请检查保存位置后重新保存。',
    '设备已锁定。请解锁设备并输入锁屏密码，保持 USB 连接；解锁后将自动继续，请按提示确认信任。',
    '等待设备解锁或确认信任超时，请确认后重试'
  ];
  for (const locale of ['zh-CN', 'en']) {
    const {api} = await bootNative({cookie: `iphonebackup_lang=${locale}`, system: locale});
    for (const key of keys) assert.equal(api.t(key), locale === 'en' ? messages[key][0] : key);
  }
  assert.match(nextAppSource, /portableConfigError\?esc\(t\(c\.native\.portableConfigError\)\)/);
});

test('folder download label uses only the new Chinese/English catalog entry', async () => {
  for (const [locale, expected] of [['zh-CN', '下载文件夹'], ['en', 'Download folder']]) {
    const {api} = await bootNative({cookie: `iphonebackup_lang=${locale}`, system: locale});
    assert.equal(api.t('下载文件夹'), expected);
  }
});

test('backup and restore copy and settings group titles resolve exactly in Chinese and English', async () => {
  const rows = [
    ['每一份珍贵，都妥善安放。', 'Your precious memories, safely kept.'],
    ['开启后才能把备份还原到这台手机。', 'Turn on to allow restoring a backup to this phone.'],
    ['备份与版本', 'Backups and versions'],
    ['设备授权', 'Device authorization']
  ];
  for (const locale of ['zh-CN', 'en']) {
    const {api} = await bootNative({cookie: `iphonebackup_lang=${locale}`, system: locale});
    for (const [key, english] of rows) assert.equal(api.t(key), locale === 'en' ? english : key);
  }
});

test('native additions have one English translation and identical numbered placeholders', () => {
  assert.ok(Object.keys(additions).length > 0);
  assert.deepEqual(additions['通知设置'], ['Notifications'], 'unified notification navigation adds one bilingual catalog row');
  for (const key of Object.keys(additions)) checkRow(key, additions, 'catalog-native.js');
  const declaredKeys = [...readNative('catalog-native.js').matchAll(/^\s*"([^"]+)":/gm)].map(match => match[1]);
  assert.equal(declaredKeys.length, new Set(declaredKeys).size, 'duplicate native keys must not silently overwrite translations');
});

for (const [name, keys] of Object.entries(sources)) {
  test(`${name} literal UI keys have complete Chinese/English coverage`, () => {
    assert.ok(keys.size > 0, `${name}: extraction must not silently return no keys`);
    for (const key of keys) checkRow(key, messages, name);
  });
}

test('dynamic schedule labels, policy states and connection errors are extracted from production sources', () => {
  for (const key of ['启用自动备份', '允许开始时间', '允许结束时间', '备份间隔（小时）', '最低电量（%）', '仅充电时备份', '当前没有历史策略任务。', '正在应用历史策略，尚未完成。', '历史策略已应用。', '历史策略未能完成，请检查错误后重试。', '历史策略尚未完成，可重试已保存的目标策略。', '历史策略状态待确认。']) {
    assert.ok(sources['native-platform.js'].has(key), `native-platform.js: missing dynamic key ${key}`);
  }
});

test('native operation flags, titles and safety messages are extracted without treating comments as keys', () => {
  const keys = sources['native-operations.js'];
  for (const key of [
    '选择备份', '删除当前备份', '原生操作状态', '备份管理', '导出备份文件', '输入设备名称确认',
    '还原安全设置', '允许还原到这台手机', '开启后才能把备份还原到这台手机。',
    '后台正在执行，尚未确认完成。关闭窗口不会取消操作。', '后台操作已完成。',
    '设备已变更，但本地版本化凭据未完成保存，需要核对；请勿当作完整成功或直接重复提交。',
    '操作超时或中断，未确认成功；请先核对当前状态，不要直接重复提交。', '操作失败，未确认完成。',
    '状态记录仅保留在当前服务进程，重启或记录过期后结果为未知，不能据此判断成功。',
    '记录不存在或服务已重启，操作结果未知。不要据此重试破坏性操作。',
    '无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。'
  ]) {
    assert.ok(keys.has(key), `native-operations.js: missing extracted key ${key}`);
    checkRow(key, messages, 'native-operations.js');
  }
  assert.equal(keys.has('只存状态/标识，不存密码；仅保留最近 128 项。'), false, 'source comments are not UI keys');
});

test('historical detail dynamic states and safety limits have Chinese/English coverage', () => {
  for (const key of [
    '清单检查', '快速检查', '检查通过', '检查发现问题', '检查未完成', '结果未知',
    '取消固定后，保留策略可能自动清理 {0} 份备份。请核对后确认。',
    '未收到操作确认，请先刷新核实结果，不要重复提交。',
    '清单检查会读取 NAS 上的元数据、清单及文件存在性，不验证全部文件内容，不写入手机。关闭窗口不会停止后台检查。',
    '导出链接仅可使用一次，准备后 5 分钟内有效，不支持断点续传。加密备份导出后仍需原备份密码。服务器传输结束不代表浏览器已保存文件。',
    '服务器传输已结束，请在浏览器中确认文件已保存。'
  ]) {
    assert.ok(sources['native-platform.js'].has(key), `missing historical detail key: ${key}`);
    checkRow(key, messages, 'native-platform.js');
  }
});


// ---- history saving (sealing) ----
const historySavingCopy = [
  '整理保存', '当前步骤', '没完成的原因', '等待中', '写入磁盘', '核对文件', '登记', '正在暂停', '数据可能不完整', '正在丢弃',
  '已核对 {0} 个文件', '已写入 {0}',
  '手机上的数据已经传完，正在等待整理保存。', '正在准备整理保存这次备份。', '正在把这次备份写入磁盘。', '正在核对这次备份的文件。',
  '即将完成，正在登记为历史备份。', '正在暂停，写完手头的文件就会停下。', '整理保存已暂停，传完的数据都还在。',
  '整理保存没有完成，传完的数据还在 NAS 上。', '整理保存时磁盘写入出错，这份数据可能不完整。', '正在丢弃这次没有保存成功的备份。',
  '这一步在 NAS 上进行，不需要连着手机，可以离开此页。完成后才能开始下一次备份。', '这一步很快，不能暂停。',
  '点“继续”会从停下的地方接着做。NAS 重启后也会自动继续。完成前不能开始新的备份。',
  '请按上面的原因处理后点“重试”。不想保留这次备份的话可以丢弃。', '请丢弃这份数据，检查磁盘健康和剩余空间后重新备份。',
  '这台设备还有 {0} 次备份在等待整理保存。',
  '存储空间不足。清理出空间后重试。', '备份目录没有写入权限。检查共享文件夹权限后重试。', '历史存储暂时无法访问。确认存储已挂载后重试。',
  '原因未能识别。可以先重试一次，仍然失败请查看日志。',
  '丢弃',
  '整理保存的状态已变化，请刷新后再操作。', '先处理下面这次备份的整理保存，才能开始新的备份。', '先处理这次备份的整理保存，再修改此设备的设置。',
  '这台设备没有等待整理保存的备份。', '丢弃这次备份？', '将删除这次已经传到 NAS、但还没有保存成功的备份数据。删除后无法恢复。',
  '这台设备之前保存的 {0} 个历史备份不受影响。', '这台设备目前没有其它已保存的备份。丢弃后 NAS 上将没有这台手机的备份，请尽快重新备份。',
  '上一次备份还没有整理保存完。请先在设备概览里继续或处理它，然后再试。',
  '整理保存时磁盘写入出错，这份数据可能不完整。请丢弃它，检查磁盘和剩余空间后重新备份。',
  '整理保存已暂停。点“继续”即可接着做。', '这次备份现在不能丢弃。只有整理保存失败之后才能丢弃，请刷新后查看当前状态。'
];
// Labels the feature reuses from the existing interface; they must keep resolving.
const historySavingShared = ['暂停', '继续', '重试', '刷新', '已暂停', '未完成', '准备', '处理进度', '取消', '概览', '任务', '全部任务'];

test('history saving copy has exactly one English row each and avoids the banned words', () => {
  assert.equal(new Set(historySavingCopy).size, historySavingCopy.length);
  const used = new Set([...sources['next/workflow.js'], ...sources['next/app.js'], ...sources['task-view.js']]);
  const declared = [...readNative('catalog-native.js').matchAll(/^\s*"([^"]+)":/gm)].map(match => match[1]);
  for (const key of historySavingCopy) {
    assert.ok(used.has(key), `history saving copy is not used by the interface: ${key}`);
    assert.equal(declared.filter(name => name === key).length, 1, `catalog-native.js must declare exactly once: ${key}`);
    checkRow(key, additions, 'catalog-native.js');
    assert.doesNotMatch(key, /sealing|封存|事务|[;；]/i, key);
    assert.doesNotMatch(additions[key][0], /seal|transaction|[;；]/i, key);
    assert.doesNotMatch(additions[key][0], /\p{Script=Han}/u, key);
  }
  for (const key of historySavingShared) {
    assert.ok(used.has(key), `shared label is no longer used: ${key}`);
    checkRow(key, messages, 'shared label');
  }
});

test('history saving copy resolves to the plan wording in Chinese and to the catalog row in English', async () => {
  for (const locale of ['zh-CN', 'en']) {
    const {api} = await bootNative({cookie: `iphonebackup_lang=${locale}`, system: locale});
    for (const key of historySavingCopy) {
      const args = /\{0\}/.test(key) ? [3] : [];
      const expected = (locale === 'en' ? additions[key][0] : key).replace('{0}', '3');
      assert.equal(api.t(key, ...args), expected, `${locale}: ${key}`);
    }
    for (const key of historySavingShared) assert.equal(api.t(key), locale === 'en' ? messages[key][0] : key, `${locale}: ${key}`);
  }
});
