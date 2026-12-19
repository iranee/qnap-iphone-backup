import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const read = name => fs.readFileSync(new URL('../webui/' + name, import.meta.url), 'utf8');
const source = read('js/theme-bootstrap.js');

function page({ stored = null, systemDark = false, blockedStorage = false, glass = null, shell = false, glassShell = false } = {}) {
  const listeners = {};
  const values = new Map(stored === null ? [] : [['iphonebackup_theme', stored]]);
  if (glass !== null) values.set('iphonebackup_glass', glass);
  const meta = { attributes: { 'data-light': '#f2f2f7', 'data-dark': '#000000', content: '#f2f2f7' },
    getAttribute(name) { return this.attributes[name] ?? null; }, setAttribute(name, value) { this.attributes[name] = value; } };
  const root = { dataset: glassShell ? { glassShell: '' } : {}, style: {} };
  const media = { matches: systemDark, addEventListener(type, fn) { listeners.media = fn; } };
  const blocked = () => { throw new Error('blocked'); };
  const window = {
    matchMedia: () => media,
    localStorage: blockedStorage ? { getItem: blocked, setItem: blocked, removeItem: blocked }
      : { getItem: key => values.has(key) ? values.get(key) : null, setItem: (key, value) => values.set(key, value), removeItem: key => values.delete(key) },
    addEventListener(type, fn) { listeners[type] = fn; }
  };
  const document = { documentElement: root, querySelectorAll: () => [meta], getElementById: id => shell && id === 'sc' ? {} : null, addEventListener(type, fn) { listeners[type] = fn; } };
  vm.runInContext(source, vm.createContext({ window, document }));
  return { root, meta, media, listeners, values, theme: window.IPhoneBackupTheme };
}

test('automatic mode follows the system and reacts when it changes', () => {
  const app = page({ systemDark: true });
  assert.deepEqual([app.theme.mode(), app.root.dataset.theme, app.root.dataset.themeMode, app.root.style.colorScheme], ['auto', 'dark', 'auto', 'dark']);
  assert.equal(app.meta.attributes.content, '#000000');
  app.media.matches = false; app.listeners.media();
  assert.equal(app.root.dataset.theme, 'light');
  assert.equal(app.meta.attributes.content, '#f2f2f7');
});

test('a chosen mode overrides the system, survives reload and can return to automatic', () => {
  const app = page({ systemDark: false });
  app.theme.set('dark');
  assert.deepEqual([app.theme.mode(), app.root.dataset.theme, app.values.get('iphonebackup_theme'), app.meta.attributes.content], ['dark', 'dark', 'dark', '#000000']);
  app.media.matches = true; app.listeners.media();
  assert.equal(app.root.dataset.theme, 'dark');
  assert.equal(page({ stored: 'light', systemDark: true }).root.dataset.theme, 'light');
  app.theme.set('auto');
  assert.equal(app.values.has('iphonebackup_theme'), false);
  assert.deepEqual([app.theme.mode(), app.root.dataset.theme], ['auto', 'dark']);
});

test('unknown stored values and blocked storage fall back to automatic', () => {
  assert.equal(page({ stored: 'sepia', systemDark: true }).root.dataset.theme, 'dark');
  const app = page({ blockedStorage: true });
  assert.equal(app.theme.mode(), 'auto');
  app.theme.set('dark');
  assert.equal(app.root.dataset.theme, 'light');
});

test('another tab changing the mode is applied here', () => {
  const app = page();
  app.values.set('iphonebackup_theme', 'dark');
  app.listeners.storage({ key: 'iphonebackup_theme' });
  assert.equal(app.root.dataset.theme, 'dark');
});

test('liquid glass is on by default, can be switched off and survives reload', () => {
  const app = page();
  assert.deepEqual([app.theme.glass(), app.root.dataset.glass, app.meta.attributes.content], [true, 'on', '#f2f2f7']);
  app.theme.setGlass(false);
  assert.deepEqual([app.theme.glass(), app.root.dataset.glass, app.values.get('iphonebackup_glass')], [false, 'off', 'off']);
  assert.equal(page({ glass: 'off' }).root.dataset.glass, 'off');
  app.theme.setGlass(true);
  assert.deepEqual([app.theme.glass(), app.root.dataset.glass, app.values.get('iphonebackup_glass')], [true, 'on', 'on']);
  app.values.set('iphonebackup_glass', 'off');
  app.listeners.storage({ key: 'iphonebackup_glass' });
  assert.equal(app.root.dataset.glass, 'off');
});

test('the main page tints the browser bar to the glass background only while glass is on', () => {
  const app = page({ shell: true, systemDark: true });
  assert.equal(app.meta.attributes.content, '#0f131a');
  app.theme.set('light');
  assert.equal(app.meta.attributes.content, '#eef2f6');
  app.theme.setGlass(false);
  assert.equal(app.meta.attributes.content, '#f2f2f7');
});

test('the add-device page follows liquid glass: bar colour, mesh background and glass cards, plain when off', () => {
  const app = page({ glassShell: true, systemDark: true });
  assert.equal(app.meta.attributes.content, '#0f131a');
  app.theme.set('light');
  assert.equal(app.meta.attributes.content, '#eef2f6');
  app.theme.setGlass(false);
  assert.equal(app.meta.attributes.content, '#f2f2f7');
  assert.match(read('onboarding.html'), /<html [^>]*\bdata-glass-shell>/);
  const css = read('css/native-onboarding.css'), main = read('css/app.css');
  const token = (text, name) => text.match(new RegExp(':root\\[data-glass=on\\]\\{[^}]*--' + name + ':([^;}]+)'))?.[1];
  for (const name of ['bg', 'mesh', 'mesh2', 'a-card', 'sheen', 'rim-a', 'shadow', 'float']) assert.equal(token(css, name), token(main, name), name);
  for (const rule of [':root[data-glass=on] body{background:none}', ':root[data-glass=on] body::before{background:var(--mesh);', ':root[data-glass=on] :is(.panels,.check-record){position:relative;isolation:isolate;', ':root[data-glass=on][data-theme=dark]{--bg:#0f131a;', '@media(prefers-reduced-motion:reduce){:root[data-glass=on] body::before,', '@media(prefers-reduced-transparency:reduce){:root[data-glass=on]{']) assert.ok(css.includes(rule), rule);
  assert.equal(css.split('\n').filter(line => !line.includes('data-glass=on') && /--mesh|--card/.test(line)).length, 0, 'glass must not leak into the plain palette');
});

test('blocked storage still lets liquid glass be switched off for this page', () => {
  const app = page({ blockedStorage: true });
  app.theme.setGlass(false);
  assert.deepEqual([app.theme.glass(), app.root.dataset.glass], [false, 'off']);
});

test('every page loads the theme before its stylesheets and declares both bar colours', () => {
  for (const name of ['next.html', 'login.html', 'onboarding.html', 'notifications.html']) {
    const markup = read(name), script = markup.indexOf('/static/js/theme-bootstrap.js'), style = markup.indexOf('rel="stylesheet"');
    assert.ok(script > 0 && script < style, name + ' must apply the theme before styles load');
    assert.match(markup, /<meta name="theme-color" content="#[0-9a-f]{6}" data-light="#[0-9a-f]{6}" data-dark="#[0-9a-f]{6}">/, name);
    assert.doesNotMatch(markup, /data-theme=|js\/theme\.js|theme-color"[^>]*media=/, name + ' must not pin a theme');
  }
});

test('system settings offers light, dark and automatic with translated names', async () => {
  const app = read('js/app.js'), styles = read('css/app.css');
  const catalog = (await import(new URL('../webui/js/catalog-next.js', import.meta.url))).default;
  assert.match(app, /const THEMES=\[\['light','sun','白天模式'\],\['dark','moon','夜间模式'\],\['auto','display','自动'\]\];/);
  assert.match(app, /row\(T\('外观'\),\{s:T\(themeLabel\(themeMode\(\)\)\),i:\['sun','#007aff'\],x:themeRocker\(\)\}\)/);
  assert.match(app, /data-a="theme:\$\{x\[0\]\}" aria-pressed="\$\{x\[0\]===m\}" aria-label="\$\{T\(x\[2\]\)\}"/);
  for (const key of ['外观', '白天模式', '夜间模式', '自动']) assert.equal(typeof catalog[key]?.[0], 'string', key);
  for (const rule of ['.thr[data-mode=dark]>i{transform:translateX(40px)}', '.thr[data-mode=auto]>i{transform:translateX(80px)}', '@media(prefers-reduced-motion:reduce){.thr>i{transition:none}}']) assert.ok(styles.includes(rule), rule);
});
