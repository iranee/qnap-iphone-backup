const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {test} = require('node:test');

const roots = [path.resolve(__dirname, '../webui'), path.resolve(__dirname, '../../../../../shared/webui')];
const deferred = () => { let resolve; const promise = new Promise(done => { resolve = done; }); return {promise, resolve}; };
const response = (data, ok = true) => ({ok, status: ok ? 200 : 500, json: async () => data});
const config = (names = []) => ({enabled: false, bark_configs: names.map(name => ({name, enabled: false, configured: true})), notification_rules: {backup_failed: names.map(name => `Bark_${name}`)}});

function fixture(root) {
  let source = fs.readFileSync(path.join(root, 'js/notifications-view.js'), 'utf8');
  source = source.replace('import.meta.url', "'http://localhost/static/js/notifications-view.js'").replace('export function installNotifications', 'function installNotifications');
  source = source.replace(/\n}\s*$/, `
  return {
    seed(data){cfg=fromResponse(data);ready=loaded=true;dirty=loading=saving=loadFailed=false;revision=sequence=0},
    snapshot(){return JSON.parse(JSON.stringify({cfg,dirty,loaded,loading,saving,loadFailed,statusKey}))},
    load,save,setField,removeEntry,clearSecret,toggleRule,test
  };
}`);
  const pending = [], requests = [], sheets = [], notices = [], errors = [], actions = {}, pages = {};
  let backs = 0;
  const i18n = {
    t: (key, params) => params ? `${key}:${JSON.stringify(params)}` : key,
    message: (data, fallback) => data.message_code || fallback,
    getLocale: () => 'zh-CN',
    fetch: (url, options) => { requests.push({url, options}); return pending.shift(); }
  };
  const context = vm.createContext({
    URL, Intl, JSON, document: {querySelector: () => null},
    window: {IPhoneBackupI18n: i18n, addEventListener: () => {}},
    location: {assign: () => { throw new Error('unexpected navigation'); }}
  });
  vm.runInContext(source, context);
  const hooks = context.installNotifications({
    P: pages, A: actions, OPEN: {}, t: x => x, T: x => x, ic: () => '',
    note: () => '', waiting: () => '', go: () => {}, back: () => { backs++; },
    toast: text => notices.push(text), asheet: (text, items) => sheets.push({text, items}),
    alertx: (title, text) => errors.push({title, text}), run: fn => fn(), csrf: () => 'synthetic-csrf'
  });
  return {hooks, actions, requests, sheets, notices, errors, pending, backs: () => backs};
}

for (const root of roots) {
  const label = path.relative(roots[0], root) || 'embedded';
  test(`${label}: channel confirmation cannot delete a replacement from a delayed refresh`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A', 'B']));
    const get = deferred(); f.pending.push(get.promise);
    const loading = f.hooks.load();
    f.hooks.removeEntry('bark_configs', 0);
    get.resolve(response(config(['B', 'A']))); await loading;
    f.sheets[0].items[0][1]();
    assert.deepEqual(f.hooks.snapshot().cfg.bark_configs.map(x => x.name), ['B', 'A']);
    assert.deepEqual(f.hooks.snapshot().cfg.notification_rules.backup_failed, ['Bark_B', 'Bark_A']);
    assert.equal(f.hooks.snapshot().dirty, false);
  });

  test(`${label}: removing the confirmed channel also removes only its rule target`, () => {
    const f = fixture(root); f.hooks.seed(config(['A', 'B']));
    f.hooks.removeEntry('bark_configs', 0); f.sheets[0].items[0][1]();
    assert.deepEqual(f.hooks.snapshot().cfg.bark_configs.map(x => x.name), ['B']);
    assert.deepEqual(f.hooks.snapshot().cfg.notification_rules.backup_failed, ['Bark_B']);
    assert.equal(f.hooks.snapshot().dirty, true);
  });

  test(`${label}: saving blocks discard and completes with a loaded baseline`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A']));
    f.hooks.setField('bark_configs', 0, 'name', 'draft');
    const post = deferred(); f.pending.push(post.promise, Promise.resolve(response(config(['draft']))));
    const saving = f.hooks.save(); f.actions.notifleave();
    assert.equal(f.sheets.length, 0); assert.equal(f.backs(), 0);
    assert.equal(f.notices[0], 'notif.saving');
    post.resolve(response({message_code: 'notification_config_saved'}));
    assert.equal(await saving, true);
    assert.equal(f.hooks.snapshot().loaded, true); assert.equal(f.hooks.snapshot().dirty, false);
    assert.equal(f.hooks.snapshot().saving, false);
    f.actions.notifleave(); assert.equal(f.backs(), 1);
    assert.equal(f.requests[0].options.headers['X-IPhoneBackup-CSRF'], 'synthetic-csrf');
  });

  test(`${label}: an already-open discard confirmation cannot invalidate a later save`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A'])); f.hooks.setField('bark_configs', 0, 'name', 'draft');
    f.actions.notifleave();
    const post = deferred(); f.pending.push(post.promise, Promise.resolve(response(config(['draft']))));
    const saving = f.hooks.save(); f.sheets[0].items[0][1]();
    assert.equal(f.backs(), 0); assert.equal(f.hooks.snapshot().loaded, true);
    post.resolve(response({})); await saving;
    assert.equal(f.hooks.snapshot().dirty, false); assert.equal(f.hooks.snapshot().loading, false);
  });

  test(`${label}: late saved confirmation preserves newer name, rule and secret edits`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A'])); f.hooks.setField('bark_configs', 0, 'name', 'first');
    const post = deferred(); f.pending.push(post.promise, Promise.resolve(response(config(['first']))));
    const saving = f.hooks.save();
    f.hooks.setField('bark_configs', 0, 'name', 'second');
    f.hooks.setField('bark_configs', 0, 'device_key', 'synthetic-key');
    post.resolve(response({})); assert.equal(await saving, false);
    const state = f.hooks.snapshot();
    assert.equal(state.dirty, true); assert.equal(state.loaded, true);
    assert.equal(state.cfg.bark_configs[0].name, 'second');
    assert.deepEqual(state.cfg.notification_rules.backup_failed, ['Bark_second']);
    assert.equal(state.cfg.bark_configs[0].replace_secret, true);
    assert.equal(state.cfg.bark_configs[0].clear_secret, false);
  });

  test(`${label}: confirmation failure retains the draft and allows retry`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A'])); f.hooks.setField('bark_configs', 0, 'name', 'draft');
    f.pending.push(Promise.resolve(response({})), Promise.reject(new Error('synthetic failure')));
    assert.equal(await f.hooks.save(), false);
    assert.equal(f.hooks.snapshot().dirty, true); assert.equal(f.hooks.snapshot().loaded, true);
    assert.equal(f.hooks.snapshot().loadFailed, true); assert.equal(f.errors[0].text, 'notif.confirmFailed');
    f.pending.push(Promise.resolve(response({})), Promise.resolve(response(config(['draft']))));
    assert.equal(await f.hooks.save(), true); assert.equal(f.hooks.snapshot().loadFailed, false);
  });

  test(`${label}: secret clearing disables delivery and removes rule bindings`, () => {
    const f = fixture(root); f.hooks.seed(config(['A'])); f.hooks.clearSecret('bark_configs', 0);
    const state = f.hooks.snapshot(), entry = state.cfg.bark_configs[0];
    assert.equal(entry.enabled, false); assert.equal(entry.configured, false);
    assert.equal(entry.clear_secret, true); assert.equal(entry.replace_secret, false);
    assert.deepEqual(state.cfg.notification_rules.backup_failed, []);
  });

  test(`${label}: unsaved drafts cannot send test requests`, async () => {
    const f = fixture(root); f.hooks.seed(config(['A'])); f.hooks.setField('bark_configs', 0, 'name', 'draft');
    await f.hooks.test(); assert.equal(f.requests.length, 0);
    f.actions.notifleave(); f.sheets[0].items[0][1]();
    assert.equal(f.hooks.snapshot().loaded, false); assert.equal(f.hooks.snapshot().dirty, false); assert.equal(f.backs(), 1);
  });
}
