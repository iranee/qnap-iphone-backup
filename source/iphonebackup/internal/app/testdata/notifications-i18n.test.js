'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');
const {boot, dom, pageScript, apiCatalog, root} = require('./i18n-test-helpers');

function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return {promise, resolve, reject}; }
function response(data, ok = true) { return {ok, json: async () => data}; }
function setup(locale = 'en') {
  const app = boot({stored: {iphonebackup_lang: locale}}), nodes = dom(app), requests = [], timers = new Map();
  let now = 1000, timerId = 0;
  app.api.register(apiCatalog);
  app.window.fetch = (url, options) => {
    if (options?.method === 'POST') {
      assert.equal(Object.hasOwn(JSON.parse(options.body), 'language'), false, 'notification POST must not submit a language preference');
    }
    const pending = deferred(); requests.push({url, options, ...pending}); return pending.promise;
  };
  const setTimer = (fn, delay) => { const id = ++timerId; timers.set(id, {fn, at: now + delay}); return id; };
  const clearTimer = id => timers.delete(id);
  class ClockDate extends Date { constructor(...args) { super(...(args.length ? args : [now])); } static now() { return now; } }
  Object.assign(app.context, {Date: ClockDate, setTimeout: setTimer, clearTimeout: clearTimer});
  Object.assign(app.window, {setTimeout: setTimer, clearTimeout: clearTimer});
  nodes.get('toast').classList.add('hidden');
  nodes.get('testType').value = 'backup_start';
  vm.runInContext(pageScript('notifications.html'), app.context);
  const evaluate = text => vm.runInContext(text, app.context);
  const settle = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); };
  const advance = amount => { now += amount; for (const [id, timer] of [...timers]) if (timer.at <= now) { timers.delete(id); timer.fn(); } };
  return {app, nodes, requests, timers, evaluate, settle, advance};
}
async function loaded(subject, config = {}) {
  const promise = subject.evaluate('loadConfig()');
  subject.requests.at(-1).resolve(response({enabled: true, ...config}));
  await promise; await subject.settle();
}

function configuration(subject) {
  return JSON.parse(subject.evaluate('JSON.stringify(cfg)'));
}
function assertFeedback(subject, {status = '', dirty = false, error = false}) {
  const {nodes, app} = subject, message = status ? app.api.t(status) : '';
  assert.equal(nodes.get('notifStatus').textContent, message);
  assert.equal(nodes.get('notifStatus').hidden, !status, 'the top status has a single active message');
  assert.equal(nodes.get('notifDirty').classList.contains('hidden'), !dirty || !!status, 'dirty cannot share the top slot with status feedback');
  assert.equal(nodes.get('notifBottomDirty').classList.contains('hidden'), !dirty, 'bottom dirty reflects the draft even while an error takes the top slot');
  assert.equal(nodes.get('notifStatus').getAttribute('title'), message, 'ellipsis preserves the full message title');
  assert.equal(nodes.get('notifStatus').classList.contains('is-error'), error);
  assert.equal(nodes.get('notifStatus').getAttribute('tabindex'), error ? '0' : '-1', 'errors expose keyboard/touch access to their full detail');
  assert.equal(nodes.get('notifStatus').getAttribute('aria-describedby'), error ? 'notifStatusDetail' : null);
  assert.equal(nodes.get('notifStatusDetail').hidden, !error);
  assert.equal(nodes.get('notifStatusDetail').textContent, error ? message : '', 'full accessible error description is never truncated');
}
function assertLocalePreservesDraft(subject, locale) {
  const before = configuration(subject), dirty = subject.evaluate('notifDirty');
  subject.app.api.setLocale(locale);
  assert.deepEqual(configuration(subject), before, 'interface language preserves all channels, rules and templates');
  assert.equal(subject.evaluate('notifDirty'), dirty, 'interface language does not change dirty state');
  assert.equal(Object.hasOwn(before, 'language'), false, 'notification configuration has no independent language field');
}

// Source contracts guard geometry and semantics; only a real browser can verify pixels.
function assertNotificationLayout(webRoot) {
  const html = fs.readFileSync(path.join(webRoot, 'notifications.html'), 'utf8');
  const css = fs.readFileSync(path.join(webRoot, 'css/notifications.css'), 'utf8');
  const script = fs.readFileSync(path.join(webRoot, 'js/notifications.js'), 'utf8');
  const appCSS = fs.readFileSync(path.join(webRoot, 'css/app.css'), 'utf8');
  const rule = selector => {
    const start = css.indexOf(selector + '{');
    assert.notEqual(start, -1, `missing notification CSS rule: ${selector}`);
    const body = css.slice(start + selector.length + 1, css.indexOf('}', start));
    return Object.fromEntries(body.split(';').filter(Boolean).map(declaration => {
      const split = declaration.indexOf(':');
      return [declaration.slice(0, split).trim(), declaration.slice(split + 1).trim()];
    }));
  };
  const nav = rule('.notifications-page .nb');
  assert.equal(nav.display, 'grid');
  assert.equal(nav['grid-template-columns'], 'minmax(min(92px,40%),1fr) minmax(0,1.2fr) minmax(min(92px,40%),1fr)', 'symmetric action tracks reserve the back label width while keeping the title centered');
  assert.equal(rule('.notifications-page .nb .nt').position, 'static', 'title stays in its own track, not over the back action');
  assert.equal(rule('.notifications-page .nb .nt').transform, 'none');
  assert.equal(nav.height, undefined, 'notifications must inherit native navigation heights');
  assert.match(appCSS, /\.nb\{[^}]*height:calc\(44px \+ var\(--st\)\)/);
  assert.match(appCSS, /#sc\.dk \.nb\{[^}]*height:52px/);
  assert.equal(rule('.notifications-page .bd')['padding-top'], 'calc(44px + var(--st) + 12px)');
  assert.equal(rule('#sc.notifications-page.dk .bd')['padding-top'], 'calc(52px + 12px)');
  assert.equal(rule('.notifications-page .page-heading h1')['font-size'], undefined, 'body heading inherits the main page type scale');
  assert.match(html, /<b class="nt"[^>]*data-i18n="notif.title"/);
  assert.match(html, /data-back-control[^>]*href="\/#sys"[^>]*data-i18n-title="notif.systemSettings"/);

  const slot = rule('.notifications-page .notification-status');
  assert.equal(slot.display, 'grid');
  assert.equal(slot.height, '22px');
  assert.equal(slot['min-height'], slot.height);
  assert.equal(slot['grid-template-rows'], slot.height, 'hidden status/dirty messages cannot shrink or add rows');
  const line = rule('.notifications-page .notification-status>:is(.dirty-hint,#notifStatus)');
  assert.equal(line['grid-area'], '1/1', 'dirty and status occupy the same reserved line');
  for (const selector of ['.notifications-page .notification-status>:is(.dirty-hint,#notifStatus)', '.notifications-page .bottom-actions .dirty-hint', '.notifications-page #notifTestHint', '.notifications-page .rule-label']) {
    const text = rule(selector);
    assert.equal(text['white-space'], 'nowrap', `${selector} must not wrap`);
    assert.equal(text.overflow, 'hidden');
    assert.equal(text['text-overflow'], 'ellipsis');
  }
  assert.equal(rule('.notifications-page .bottom-actions')['grid-template-rows'], '22px 50px');
  assert.equal(rule('.notifications-page .bottom-actions .dirty-hint')['grid-row'], '1');
  assert.equal(rule('.notifications-page .bottom-actions .bt')['grid-row'], '2', 'save cannot auto-flow into the hidden dirty row');
  assert.equal(rule('.notifications-page #notifTestHint').height, '22px', 'test gating feedback must not shift the bottom actions either');
  assert.doesNotMatch(script, /hint\.hidden\s*=/, 'empty test feedback keeps its reserved line');
  assert.equal(rule('.notifications-page .status-detail').position, 'absolute', 'expanded errors overlay rather than push the body');
  assert.equal(rule('.notifications-page .status-detail')['overflow-wrap'], 'anywhere');
  assert.equal(rule('.notifications-page #notifStatus:is(:hover,:focus)+.status-detail').visibility, 'visible');
  assert.match(html, /id="notifStatusDetail"[^>]*role="tooltip"/);
  assert.match(html, /id="notifStatus"[^>]*role="status"[^>]*aria-live="polite"/);

  assert.equal(rule('.notifications-page #rules')['grid-template-columns'], 'repeat(2,minmax(0,1fr))');
  assert.match(css, /@media\(min-width:1000px\)\{\.notifications-page #rules\{grid-template-columns:repeat\(3,minmax\(0,1fr\)\)\}\}/);
  assert.match(css, /@media\(max-width:299px\)\{\.notifications-page #rules\{grid-template-columns:minmax\(0,1fr\)\}\}/);
  assert.equal(rule('.notifications-page .rule-row')['min-width'], '0');
  assert.equal(rule('.notifications-page .rule-title')['font-size'], '14px');
  assert.equal(rule('.notifications-page .rule-title')['font-weight'], '500');
  const choice = rule('.notifications-page .rule-chip');
  assert.equal(choice['min-height'], '44px');
  assert.equal(choice['min-width'], '0');
  assert.equal(choice.background, 'transparent', 'the whole channel control must not become a solid button');
  assert.equal(choice.width, '100%');
  assert.equal(rule('.notifications-page .rule-label')['min-width'], '0');
  assert.equal(rule('.notifications-page .rule-check').width, '16px', 'selection color belongs to a small check indicator');
  assert.doesNotMatch(css, /\.rule-chip\[aria-pressed=true\]\s*\{[^}]*background:/);
  assert.match(script, /<div class="rule-title" id="ruleTitle-/);
  assert.match(script, /<div class="rule-row" role="group" aria-labelledby="ruleTitle-/);
  assert.match(script, /<button type="button" id="rule-/);
  assert.match(script, /class="rule-check" aria-hidden="true"/);
  assert.match(css, /:focus-visible/);
}

async function run() {
  for (const locale of ['en', 'zh-CN']) {
    const subject = setup(locale), {app, nodes, requests, evaluate} = subject;
    evaluate('testNotification()');
    assert.equal(requests.length, 0, 'initial configuration must load before a test can be sent');
    assert.equal(nodes.get('notifTestBtn').disabled, true);
    await loaded(subject);
    assert.equal(nodes.get('notifTestBtn').disabled, false);
    for (const mutation of ["toggleMaster()", "setTemplate('backup_start','User custom template')", "addEntry('email_configs','mail')"]) {
      evaluate(mutation); const before = requests.length;
      evaluate('testNotification()');
      assert.equal(requests.length, before, 'unsaved delivery, template and channel changes must block tests');
      assert.equal(nodes.get('notifTestHint').textContent, app.api.t('notif.saveBeforeTest'));
      assert.equal(nodes.get('toastMsg').textContent, app.api.t('notif.saveBeforeTest'));
      assertLocalePreservesDraft(subject, locale === 'en' ? 'zh-CN' : 'en');
      assert.equal(nodes.get('notifTestBtn').disabled, true, 'changing interface language must not enable a test');
      await loaded(subject);
    }
  }

  for (const locale of ['en', 'zh-CN']) {
    const s = setup(locale);
    s.evaluate('renderTestAvailability()');
    assertFeedback(s, {status: 'notif.loading'});
    await loaded(s, {enabled: false});
    assertFeedback(s, {});
    s.evaluate('toggleMaster()');
    assert.equal(s.evaluate('cfg.enabled'), true);
    assertFeedback(s, {dirty: true});
    assert.equal(s.nodes.get('notifDirty').getAttribute('title'), s.app.api.t('notif.unsaved'));
    const draft = configuration(s), revision = s.evaluate('notifRevision');
    for (const networkFailure of [false, true]) {
      const save = s.evaluate('saveConfig()');
      assertFeedback(s, {status: 'notif.saving', dirty: true});
      if (networkFailure) s.requests.at(-1).reject(Error('offline'));
      else s.requests.at(-1).resolve(response({error: 'invalid configuration', message_code: 'api.operation_failed'}, false));
      await save;
      assertFeedback(s, {status: 'common.operationFailed', dirty: true, error: true});
      assert.equal(s.nodes.get('notifTestBtn').disabled, true);
      assert.equal(s.nodes.get('notifSaveBtn').disabled, false);
      assert.deepEqual(configuration(s), draft, 'failed saves cannot change configuration semantics');
      assert.equal(s.evaluate('notifRevision'), revision, 'feedback rendering does not touch the draft revision');
      assertLocalePreservesDraft(s, locale === 'en' ? 'zh-CN' : 'en');
      assertFeedback(s, {status: 'common.operationFailed', dirty: true, error: true});
    }
    s.evaluate('toggleMaster()');
    assertFeedback(s, {dirty: true});
    const retry = s.evaluate('saveConfig()'), saved = JSON.parse(s.requests.at(-1).options.body);
    s.requests.at(-1).resolve(response({success: true})); await s.settle();
    assertFeedback(s, {status: 'notif.saving', dirty: true});
    s.requests.at(-1).resolve(response(saved)); await retry;
    assertFeedback(s, {status: 'notif.saved'});
    assert.equal(s.evaluate('notifDirty'), false);
    assert.equal(s.nodes.get('notifTestBtn').disabled, false);
    await loaded(s, saved);
    assertFeedback(s, {});
  }

  {
    const s = setup(); await loaded(s);
    s.app.api.setLocale('zh-CN');
    assert.ok(s.nodes.get('rules').innerHTML.includes(s.app.api.t('notif.none')), 'empty channel rules also change language');
  }

  {
    const s = setup();
    const load = s.evaluate('loadConfig()'); s.requests[0].reject(Error('offline')); await load; await s.settle();
    assert.equal(s.nodes.get('notifTestBtn').disabled, true, 'failed initial load must remain unavailable');
    assert.equal(s.nodes.get('notifTestHint').textContent, s.app.api.t('notif.loadFailed'));
    assertFeedback(s, {status: 'notif.loadFailed', error: true});
    await loaded(s);
    assert.equal(s.nodes.get('notifTestBtn').disabled, false, 'successful retry restores test availability');
    const test = s.evaluate('testNotification()');
    assert.deepEqual(JSON.parse(s.requests.at(-1).options.body), {message_type: 'backup_start'}, 'test uses the server saved configuration');
    s.requests.at(-1).resolve(response({attempted: 1, succeeded: 1, failed: 0})); await test;
  }

  {
    const s = setup(); await loaded(s);
    s.evaluate("setTemplate('backup_success','Draft content')");
    const save = s.evaluate('saveConfig()'); const request = s.requests.at(-1);
    const before = s.requests.length;
    s.evaluate('testNotification();saveConfig();reloadConfig()');
    assert.equal(s.requests.length, before, 'saving blocks test, duplicate save and competing reload');
    assert.equal(s.nodes.get('notifTestHint').textContent, s.app.api.t('notif.saving'));
    request.resolve(response({error: 'failed', message_code: 'api.operation_failed'}, false)); await save;
    assert.equal(s.evaluate('cfg.notification_templates.backup_success'), 'Draft content');
    assert.equal(s.evaluate('notifDirty'), true, 'save failure preserves the draft');
    assert.equal(s.nodes.get('notifTestBtn').disabled, true);
  }

  {
    const s = setup(); await loaded(s);
    s.evaluate("setTemplate('backup_success','Saved draft')");
    const save = s.evaluate('saveConfig()'), write = s.requests.at(-1);
    assert.equal(s.nodes.get('notifSettings').disabled, false, 'saving with an accepted baseline still allows newer edits');
    s.evaluate("setTemplate('backup_success','Newer draft');addEntry('email_configs','Added while saving')");
    assertFeedback(s, {status: 'notif.saving', dirty: true});
    assertLocalePreservesDraft(s, 'zh-CN');
    write.resolve(response({success: true})); await s.settle();
    const readback = s.requests.at(-1);
    assert.notEqual(readback, write, 'successful save confirms the persisted configuration');
    readback.resolve(response({enabled: true, notification_templates: {backup_success: 'Saved draft'}}));
    await save;
    assert.equal(s.evaluate('cfg.notification_templates.backup_success'), 'Newer draft');
    assert.equal(s.evaluate('cfg.email_configs[0].name'), 'Added while saving');
    assert.equal(s.evaluate('notifDirty'), true, 'editing while saving remains dirty');
    assertFeedback(s, {dirty: true});
    assert.equal(s.nodes.get('notifTestBtn').disabled, true);
    const nextSave = s.evaluate('saveConfig()'), saved = JSON.parse(s.requests.at(-1).options.body);
    assert.equal(Object.hasOwn(saved, 'language'), false);
    assert.equal(saved.email_configs[0].name, 'Added while saving');
    s.requests.at(-1).resolve(response({success: true})); await s.settle();
    s.requests.at(-1).resolve(response(saved)); await nextSave;
    assert.deepEqual(configuration(s), saved, 'confirmation retains the newer template and channel');
    assert.equal(s.evaluate('notifDirty'), false);
    assert.equal(s.nodes.get('notifTestBtn').disabled, false);
  }

  {
    const s = setup(); await loaded(s);
    const old = s.evaluate('loadConfig()'), oldRequest = s.requests.at(-1);
    const latest = s.evaluate('loadConfig()'), latestRequest = s.requests.at(-1);
    latestRequest.resolve(response({enabled: true, notification_templates: {backup_start: 'Latest template'}})); await latest;
    oldRequest.resolve(response({enabled: true, notification_templates: {backup_start: 'Stale template'}})); await old;
    assert.equal(s.evaluate('cfg.notification_templates.backup_start'), 'Latest template', 'out of order GET must not overwrite the latest settings');
    const loading = s.evaluate('loadConfig()');
    s.evaluate("setTemplate('backup_start','Typed during reload')");
    assertFeedback(s, {status: 'notif.loading', dirty: true});
    s.requests.at(-1).resolve(response({enabled: true, notification_templates: {backup_start: 'Reloaded template'}})); await loading;
    assert.equal(s.evaluate('cfg.notification_templates.backup_start'), 'Typed during reload');
    assert.equal(s.evaluate('notifDirty'), true);
  }

  {
    const s = setup(); await loaded(s);
    s.evaluate("setTemplate('backup_failed','Draft A')");
    const save = s.evaluate('saveConfig()');
    s.evaluate("setTemplate('backup_failed','Newer draft B')");
    s.requests.at(-1).resolve(response({success: true})); await s.settle();
    s.requests.at(-1).reject(Error('readback offline')); await save;
    assert.equal(s.evaluate('notifDirty'), true, 'failed readback must not certify the draft as saved');
    assert.equal(s.evaluate('cfg.notification_templates.backup_failed'), 'Newer draft B');
    const count = s.requests.length; s.evaluate('testNotification()');
    assert.equal(s.requests.length, count, 'readback failure keeps testing blocked');
    assert.equal(s.nodes.get('notifSaveBtn').disabled, false, 'failed confirmation keeps newer drafts saveable');
    assert.equal(s.nodes.get('notifSettings').disabled, false, 'accepted baseline remains editable after confirmation fails');
    assert.equal(s.nodes.get('notifTestHint').textContent, s.app.api.t('notif.confirmFailed'));
    assert.equal(s.nodes.get('toastMsg').textContent, s.app.api.t('notif.confirmFailed'));
    assertFeedback(s, {status: 'notif.confirmFailed', dirty: true, error: true});
    assertLocalePreservesDraft(s, 'zh-CN');
    assertFeedback(s, {status: 'notif.confirmFailed', dirty: true, error: true});
    const retry = s.evaluate('saveConfig()');
    assert.equal(JSON.parse(s.requests.at(-1).options.body).notification_templates.backup_failed, 'Newer draft B', 'retry submits the retained newer draft');
    s.requests.at(-1).resolve(response({success: true})); await s.settle();
    assert.equal(s.nodes.get('notifTestBtn').disabled, true, 'retry still waits for saved confirmation before testing');
    s.requests.at(-1).resolve(response({enabled: true, notification_templates: {backup_failed: 'Newer draft B'}})); await retry;
    assert.equal(s.evaluate('cfg.notification_templates.backup_failed'), 'Newer draft B');
    assert.equal(s.evaluate('notifDirty'), false);
    assert.equal(s.nodes.get('notifTestBtn').disabled, false, 'successful retry confirmation restores testing');
  }

  {
    const s = setup(); await loaded(s);
    const save = s.evaluate('saveConfig()');
    s.requests.at(-1).resolve(response({success: true})); await s.settle();
    s.requests.at(-1).reject(Error('readback offline')); await save;
    assert.equal(s.evaluate('notifDirty'), false, 'unchanged settings can also require save confirmation');
    const count = s.requests.length; await s.evaluate('testNotification()');
    assert.equal(s.requests.length, count, 'failed confirmation alone blocks testing even without draft edits');
    assert.equal(s.nodes.get('notifTestBtn').disabled, true);
    assert.equal(s.nodes.get('notifSaveBtn').disabled, false);
    s.app.api.setLocale('zh-CN');
    assert.equal(s.nodes.get('notifTestHint').textContent, s.app.api.t('notif.confirmFailed'));
    assert.equal(s.nodes.get('toastMsg').textContent, s.app.api.t('notif.confirmFailed'));
  }

  {
    const s = setup();
    const initial = s.evaluate('loadConfig()');
    const existing = {
      enabled: true, language: 'zh-CN',
      email_configs: [{name: 'Existing mail', enabled: true, configured: true, smtp_host: 'smtp.example.com', smtp_port: 587, from: 'from@example.com', to: 'to@example.com'}],
      notification_templates: {backup_start: 'Existing ${device_name} template'},
      notification_rules: {backup_start: ['Email_Existing mail']}
    };
    s.evaluate("setTemplate('backup_start','Premature template');addEntry('email_configs','Premature channel')");
    assertLocalePreservesDraft(s, 'zh-CN');
    s.requests.at(-1).resolve(response(existing)); await initial;
    assert.deepEqual(configuration(s).email_configs, existing.email_configs, 'initial interaction cannot discard existing channels');
    assert.deepEqual(configuration(s).notification_templates, existing.notification_templates, 'initial load retains saved templates');
    assert.deepEqual(configuration(s).notification_rules, existing.notification_rules, 'initial load retains saved rules');
    assert.equal(Object.hasOwn(configuration(s), 'language'), false, 'legacy response language is not copied into cfg');
    assert.equal(s.evaluate('notifDirty'), false);
    assert.equal(s.nodes.get('notifSettings').disabled, false);
    assertLocalePreservesDraft(s, 'en');
    s.evaluate("setTemplate('backup_start','Updated ${device_name} template')");
    assertLocalePreservesDraft(s, 'zh-CN');
    const save = s.evaluate('saveConfig()'), request = s.requests.at(-1);
    const body = JSON.parse(request.options.body);
    assert.equal(Object.hasOwn(body, 'language'), false);
    assert.deepEqual(body.email_configs, existing.email_configs, 'a template-only save keeps existing channels');
    assert.deepEqual(body.notification_templates, {backup_start: 'Updated ${device_name} template'});
    assert.deepEqual(body.notification_rules, existing.notification_rules);
    request.resolve(response({success: true})); await s.settle();
    s.requests.at(-1).resolve(response(body)); await save;
    const old = s.evaluate('loadConfig()'), oldRequest = s.requests.at(-1);
    await loaded(s, body);
    oldRequest.reject(Error('stale failure')); await old;
    assert.equal(s.nodes.get('notifTestBtn').disabled, false, 'stale failure cannot invalidate the latest successful load');
    assert.deepEqual(configuration(s), body);
  }

  {
    const s = setup(), baseline = s.evaluate('JSON.stringify(cfg)');
    const initial = s.evaluate('loadConfig()');
    assert.equal(s.nodes.get('notifSettings').disabled, true, 'all settings are disabled before accepting a baseline');
    s.evaluate("toggleMaster();addEntry('email_configs','Premature');removeEntry('email_configs',0);toggleEntry('email_configs',0);setField('email_configs',0,'name','Premature',false);clearEntrySecret('email_configs',0);toggleRule('backup_start','Email_Premature');setTemplate('backup_start','Premature')");
    assert.equal(s.evaluate('JSON.stringify(cfg)'), baseline, 'configuration mutation entry points reject changes without a baseline');
    assert.equal(s.evaluate('notifDirty'), false);
    s.requests.at(-1).reject(Error('initial load failed')); await initial;
    assert.equal(s.nodes.get('notifSettings').disabled, true, 'failed initial load keeps settings disabled');
    s.evaluate("setTemplate('backup_start','Still premature');addEntry('email_configs','Still premature')");
    assertLocalePreservesDraft(s, 'zh-CN');
    assert.equal(s.evaluate('JSON.stringify(cfg)'), baseline);
    await loaded(s);
    assert.equal(s.nodes.get('notifSettings').disabled, false);
  }

  {
    const s = setup(), initial = s.evaluate('loadConfig()');
    s.evaluate('markNotifDirty()');
    s.requests.at(-1).resolve(response({enabled: true, email_configs: [{name: 'Saved mail'}]})); await initial;
    assert.equal(s.evaluate('notifLoaded'), false, 'discarded initial response never certifies an empty baseline');
    const count = s.requests.length; await s.evaluate('saveConfig()');
    assert.equal(s.requests.length, count, 'saving remains blocked until a response is actually accepted');
    assert.equal(s.nodes.get('notifSaveBtn').disabled, true);
  }

  for (const locale of ['en', 'zh-CN']) {
    const s = setup(locale); await loaded(s, {email_configs: [{name: 'Mail', password: '', enabled: true}], notification_rules: {backup_start: ['Email_Mail']}});
    s.evaluate("setField('email_configs',0,'password','用户 Secret {name}',true);setTemplate('backup_start','原样 ${title}')");
    const password = s.nodes.get('password-input'); password.type = 'text'; password.value = '用户 Secret {name}';
    let channelRebuilds = 0;
    Object.defineProperty(s.nodes.get('channels'), 'innerHTML', {get: () => '', set() { channelRebuilds++; password.type = 'password'; password.value = ''; }});
    s.evaluate("toast('notif.saved')");
    s.advance(1000);
    const oldTimer = [...s.timers.values()][0].fn;
    assertLocalePreservesDraft(s, locale === 'en' ? 'zh-CN' : 'en');
    assert.equal(channelRebuilds, 0, 'locale changes keep input nodes, focus and password visibility');
    assert.equal(password.type, 'text'); assert.equal(password.value, '用户 Secret {name}');
    assert.equal(s.evaluate('cfg.notification_templates.backup_start'), '原样 ${title}');
    assert.equal(s.evaluate('cfg.email_configs[0].password'), '用户 Secret {name}', 'secret draft remains byte-for-byte unchanged');
    assert.equal(s.nodes.get('toast').classList.contains('hidden'), false);
    assert.equal(s.nodes.get('toastMsg').textContent, s.app.api.t('notif.saved'));
    s.advance(1599); assert.equal(s.nodes.get('toast').classList.contains('hidden'), false);
    s.advance(1); assert.equal(s.nodes.get('toast').classList.contains('hidden'), true, 'locale switch keeps original expiry');
    s.app.api.setLocale(locale); assert.equal(s.nodes.get('toast').classList.contains('hidden'), true, 'expired toast stays closed');
    s.evaluate("toast({message_code:'api.notification_name_duplicate',params:{channel:'Email',name:'用户 {channel}'}},true)");
    oldTimer(); assert.equal(s.nodes.get('toast').classList.contains('hidden'), false, 'old timer cannot close a new toast');
    assertLocalePreservesDraft(s, locale === 'en' ? 'zh-CN' : 'en');
    assert.match(s.nodes.get('toastMsg').textContent, /用户 \{channel\}/, 'user message parameters stay literal');
    assert.equal(s.nodes.get('toast').classList.contains('is-error'), true);
    s.evaluate("toast('notif.saved')");
    assert.equal(s.nodes.get('toast').classList.contains('is-error'), false);
  }
  const webRoots = [path.join(root, 'webui'), path.resolve(root, '../../../../shared/webui')];
  for (const asset of ['notifications.html', 'css/notifications.css', 'js/notifications.js']) {
    assert.equal(fs.readFileSync(path.join(webRoots[0], asset), 'utf8'), fs.readFileSync(path.join(webRoots[1], asset), 'utf8'), `notification mirror must match: ${asset}`);
  }
  for (const webRoot of webRoots) {
    assertNotificationLayout(webRoot);
    const html = fs.readFileSync(path.join(webRoot, 'notifications.html'), 'utf8');
    assert.doesNotMatch(html, /notificationLanguage|data-lang=|<select[^>]*language/i, 'notifications use only the general language preference');
    const source = fs.readFileSync(path.join(webRoot, 'js/app.js'), 'utf8');
    const settings = source.match(/\nsys:\(\)=>\{([\s\S]*?)\n\},\ngone:/);
    assert.ok(settings, 'system settings renderer must exist');
    const context = vm.createContext({
      S: {devices: [], storageOn: false, removed: 0, status: null, auth: false},
      t: value => value, T: value => value, getLocale: () => 'zh-CN',
      grp: rows => rows.join(''), row: (label, options) => `<button data-a="${options.a}">${label}</button>`,
      themeMode: () => 'auto', themeLabel: () => '自动', themeRocker: () => '', updates: {row: () => '', dot: () => ''}
    });
    const page = vm.runInContext(`(function(){${settings[1]}})()`, context);
    assert.match(page[1], /data-a="notifications">通知设置</, 'notification settings are reachable even without a device or loaded device config');
    let destination, opened = false;
    context.location = {assign: value => { destination = value; }};
    context.run = action => action();
    context.openPage = action => action();
    context.OPEN = {notifications: () => { opened = true; }};
    const action = source.match(/^notifications:(.+),$/m);
    assert.ok(action, 'notification action must be wired');
    vm.runInContext(`(${action[1]})()`, context);
    assert.equal(opened, true, 'notification settings open as an inner page');
    assert.equal(destination, undefined, 'notification settings must not leave the app shell');
  }

  for (const locale of ['en', 'zh-CN']) {
    const s = setup(locale); await loaded(s);
    s.evaluate("setTemplate('backup_success','Keep this draft')");
    let prompt;
    s.app.context.confirm = message => { prompt = message; return false; };
    const count = s.requests.length;
    assert.equal(await s.evaluate('reloadConfig()'), false);
    assert.equal(s.requests.length, count, 'cancelled reload must not request or discard settings');
    assert.equal(prompt, s.app.api.t('notif.reloadConfirm'));
    assert.equal(s.evaluate('cfg.notification_templates.backup_success'), 'Keep this draft');
    assert.equal(s.evaluate('notifDirty'), true);
    s.app.context.confirm = () => true;
    const reloaded = s.evaluate('reloadConfig()');
    s.requests.at(-1).resolve(response({enabled: false, notification_templates: {backup_success: 'Saved server template'}}));
    await reloaded;
    assert.equal(s.evaluate('cfg.notification_templates.backup_success'), 'Saved server template');
    assert.equal(s.evaluate('notifDirty'), false);
    assert.equal(s.nodes.get('notifSettings').disabled, false, 'turning delivery off must not lock channel editing');
    assert.equal(s.nodes.get('notifBottomSaveBtn').disabled, false, 'delivery off must still allow saving');
    s.evaluate("addEntry('email_configs','Disabled master draft')");
    assert.equal(s.evaluate('cfg.email_configs.length'), 1);
    assert.equal(s.evaluate('cfg.enabled'), false);
    assert.equal(s.nodes.get('notifTestBtn').disabled, true, 'editing disabled delivery still requires saving before testing');
  }
  for (const locale of ['en', 'zh-CN']) {
    const s = setup(locale), longName = 'Operations <team> "primary" & ' + '长渠道名称'.repeat(20), target = 'Email_' + longName;
    await loaded(s, {email_configs: [{name: longName, enabled: true}, {name: 'Paused', enabled: false}], telegram_configs: [{name: 'Bot', enabled: true}]});
    const index = s.evaluate(`notifierNames().indexOf(${JSON.stringify(target)})`);
    const buttonHTML = () => s.nodes.get('rules').innerHTML.match(new RegExp(`<button[^>]*id="rule-backup_start-${index}"[\\s\\S]*?</button>`))?.[0] || '';
    const escaped = s.evaluate(`esc(${JSON.stringify(target)})`);
    assert.ok(buttonHTML().includes(`title="${escaped}"`), 'long channel names preserve a full escaped title');
    assert.ok(buttonHTML().includes(`<span class="rule-label">${escaped}</span>`), 'only CSS truncates a channel label, not its accessible name');
    assert.match(buttonHTML(), /aria-pressed="false"/);
    assert.equal((s.nodes.get('rules').innerHTML.match(/class="rule-title"/g) || []).length, 8, 'each event keeps a non-interactive heading');
    assert.equal((s.nodes.get('rules').innerHTML.match(/class="rule-label"/g) || []).length, 24, 'every event offers all three real channels');
    assert.ok(s.nodes.get('rules').innerHTML.includes(s.app.api.t('notif.channelPaused')));
    let focused = 0, channelRebuilds = 0;
    s.nodes.get(`rule-backup_start-${index}`).focus = () => { focused++; };
    Object.defineProperty(s.nodes.get('channels'), 'innerHTML', {get: () => '', set() { channelRebuilds++; }});
    s.evaluate(`toggleRule('backup_start',${JSON.stringify(target)})`);
    assert.deepEqual(configuration(s).notification_rules.backup_start, [target]);
    assert.match(buttonHTML(), /aria-pressed="true"/);
    assert.equal(focused, 1, 'rule re-render restores the selected control focus');
    assertFeedback(s, {dirty: true});
    assertLocalePreservesDraft(s, locale === 'en' ? 'zh-CN' : 'en');
    assert.match(buttonHTML(), /aria-pressed="true"/);
    s.evaluate(`toggleRule('backup_start',${JSON.stringify(target)})`);
    assert.deepEqual(configuration(s).notification_rules.backup_start, []);
    assert.match(buttonHTML(), /aria-pressed="false"/);
    assert.equal(channelRebuilds, 0, 'rule selection and locale changes keep channel inputs intact');
  }
  let regressionCases = 0;
  for (const locale of ['en', 'zh-CN']) {
    for (const [key, type, secret] of [['telegram_configs','Telegram','bot_token'],['email_configs','Email','password'],['wecom_configs','Wecom','webhook_url'],['bark_configs','Bark','device_key'],['webhook_configs','Webhook','url']]) {
      const s = setup(locale);
      s.app.context.confirm = () => true;
      await loaded(s, {[key]: [{name:'main', enabled:true, configured:true, [secret]:''}], notification_rules:{backup_start:[type+'_main',type+'_main2','Email_other']}});
      const original = configuration(s).notification_rules;
      s.evaluate(`toggleEntry('${key}',0)`);
      assert.deepEqual(configuration(s).notification_rules, original, 'disabling preserves every binding');
      assert.ok(s.nodes.get('rules').innerHTML.includes(s.app.api.t('notif.channelPaused')), 'disabled bindings remain visible and localized');
      const disabledSave = s.evaluate('saveConfig()'), disabledBody = JSON.parse(s.requests.at(-1).options.body);
      const count = s.requests.length; s.evaluate('testNotification()');
      assert.equal(s.requests.length,count,'test waits for disabled save');
      s.requests.at(-1).resolve(response({success:true})); await s.settle();
      s.requests.at(-1).resolve(response(disabledBody)); await disabledSave;
      s.evaluate(`toggleEntry('${key}',0)`);
      assert.deepEqual(configuration(s).notification_rules, original, 're-enabling restores original bindings');
      s.evaluate(`cfg.notification_rules.backup_failed=['${type}_main','${type}_renamed'];setField('${key}',0,'name','renamed',false)`);
      assert.deepEqual(configuration(s).notification_rules.backup_start,[type+'_renamed',type+'_main2','Email_other'],'rename migrates only exact old name');
      assert.deepEqual(configuration(s).notification_rules.backup_failed,[type+'_renamed'],'rename deduplicates new target');
      assert.equal(configuration(s)[key][0][secret],'','rename cannot silently copy saved secret');
      assert.equal(configuration(s)[key][0].replace_secret,undefined,'rename cannot bypass secret reentry');
      const rejected = s.evaluate('saveConfig()');
      s.requests.at(-1).resolve(response({error:'reentry required',message_code:'api.notification_secret_required'},false)); await rejected;
      assert.equal(s.evaluate('notifDirty'),true,'rename rejection retains draft and migrated rules');
      s.evaluate(`setField('${key}',0,'${secret}','synthetic-secret',true)`);
      assertLocalePreservesDraft(s,locale==='en'?'zh-CN':'en');
      const renamedSave=s.evaluate('saveConfig()'),renamed=JSON.parse(s.requests.at(-1).options.body);
      assert.equal(renamed[key][0].replace_secret,true);
      s.requests.at(-1).resolve(response({success:true}));await s.settle();
      assert.equal(s.nodes.get('notifTestBtn').disabled,true,'POST success alone must not certify the saved baseline');
      renamed[key][0][secret]='';renamed[key][0].replace_secret=false;
      s.requests.at(-1).resolve(response(renamed));await renamedSave;
      s.evaluate(`setField('${key}',0,'${secret}','',true)`);
      assert.equal(configuration(s)[key][0].replace_secret,false,'blank keeps saved secret');
      assert.equal(configuration(s)[key][0].clear_secret,false);
      s.evaluate(`clearEntrySecret('${key}',0)`);
      assert.deepEqual(configuration(s).notification_rules.backup_start,[type+'_main2','Email_other'],'clear removes only exact binding');
      assert.equal(configuration(s)[key][0].clear_secret,true);
      assert.equal(configuration(s)[key][0].enabled,false);
      s.evaluate(`cfg.notification_rules.backup_start.push('${type}_renamed');removeEntry('${key}',0)`);
      assert.equal(configuration(s)[key].length,0);
      assert.deepEqual(configuration(s).notification_rules.backup_start,[type+'_main2','Email_other'],'delete removes stale binding');
      regressionCases++;
    }
    for (const result of [
      {status:200,attempted:1,succeeded:1,failed:0,key:'notif.testSent'},
      {status:207,attempted:2,succeeded:1,failed:1,key:'notif.testPartial'},
      {status:502,attempted:1,succeeded:0,failed:1,key:'notif.testFailed'},
      {status:409,attempted:0,succeeded:0,failed:0,key:'notif.testNoTargets'}
    ]) {
      const s=setup(locale);await loaded(s);const sent=s.evaluate('testNotification()');
      s.requests.at(-1).resolve({...response(result,result.status<400),status:result.status});await sent;
      assert.equal(s.evaluate('toastState.payload.message_code'),result.key);
      assert.equal(s.nodes.get('toast').classList.contains('is-error'),result.status!==200);
      regressionCases++;
    }
  }
  console.log(`notification layout contracts, exclusive status/dirty slots, accessible channel choices, saved configuration, draft races, navigation and localized feedback checks passed; ${regressionCases} additional channel lifecycle/delivery scenarios`);
}
module.exports = run;
if (require.main === module) run().catch(error => { console.error(error); process.exitCode = 1; });
