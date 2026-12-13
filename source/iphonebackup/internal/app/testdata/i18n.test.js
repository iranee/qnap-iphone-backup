'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {boot,dom,pageScript,root} = require('./i18n-test-helpers');
const runtime = path.join(root, 'webui/js/common-i18n.js');
assert.ok(fs.existsSync(runtime), 'four pages need a shared locale runtime');
assert.equal(boot({stored:{iphonebackup_lang:'zh'}}).api.getLocale(),'zh-CN');
assert.equal(boot({stored:{iphonebackup_lang:'en',iphonebackup_guide_lang:'zh'},languages:['zh-CN']}).api.getLocale(),'en');
assert.equal(boot({stored:{iphonebackup_guide_lang:'zh'}}).api.getLocale(),'zh-CN');
assert.equal(boot({languages:['fr-FR','zh-TW']}).api.getLocale(),'en');
assert.equal(boot({languages:['zh-Hant','zh-HK','en-GB']}).api.getLocale(),'en');
assert.equal(boot({languages:['zh-TW','zh-Hans-SG','en']}).api.getLocale(),'zh-CN');
assert.equal(boot({stored:{iphonebackup_lang:'xx'},languages:['en-GB']}).api.getLocale(),'en');
assert.equal(boot({storageThrows:true,languages:['zh-CN']}).api.getLocale(),'zh-CN');
assert.equal(boot({cookie:'iphonebackup_lang=en',languages:['zh-CN'],storageThrows:true}).api.getLocale(),'en');
const app=boot();
app.api.register({en:{'greeting':'Hello {name}', 'fallback':'Please retry.', 'api.busy':'{device} is busy.', 'ui.only':'Fallback'},'zh-CN':{'greeting':'你好，{name}', 'fallback':'请重试。','api.busy':'{device} 正忙。'}});
assert.equal(app.api.t('greeting',{name:'iPhone'}),'Hello iPhone');
assert.equal(app.api.message({code:'api.busy',params:{device:'Phone'}},'fallback'),'Phone is busy.');
assert.equal(app.api.message({code:'busy',message_code:'api.busy',params:{device:'Phone'}},'fallback'),'Phone is busy.');
assert.equal(app.api.message({code:'fallback',message_code:'api.busy',params:{device:'Phone'}},'fallback'),'Phone is busy.');
assert.equal(app.api.message({code:'api.busy',message_code:'unknown',params:{device:'Phone'}},'fallback'),'Phone is busy.');
assert.equal(app.api.message({error:'服务器硬编码中文',code:'unknown'},'fallback'),'Please retry.');
app.api.setLocale('zh');
assert.equal(app.api.getLocale(),'zh-CN');
assert.equal(app.values.iphonebackup_lang,'zh-CN');
assert.match(app.document.cookie,/iphonebackup_lang=zh-CN/);
assert.equal(app.document.documentElement.lang,'zh-CN');
assert.equal(app.events.at(-1).type,'iphonebackup:localechange');
assert.equal(app.api.t('ui.only'),'Fallback');
assert.equal(app.api.t('greeting',{name:'<script>'}),'你好，<script>');
assert.equal(app.api.formatDate('2026-10-11T00:30:00Z'),new Intl.DateTimeFormat('zh-CN',{timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}).format(new Date('2026-10-11T00:30:00Z')));
const utcApp=boot({timezone:'UTC'});
const expectedUTC=new Intl.DateTimeFormat('en',{timeZone:'UTC',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}).format(new Date('2026-10-11T00:30:00Z'));
assert.equal(utcApp.api.formatDate('2026-10-11T00:30:00Z'),expectedUTC,'dates must use the deployment timezone');
assert.equal(utcApp.api.formatDate('2026-10-11 08:30'),expectedUTC,'legacy values remain Beijing wall clocks');
utcApp.api.setLocale('zh-CN');
assert.equal(utcApp.api.getTimezone(),'UTC','browser language cannot alter the timezone');
utcApp.api.setTimezone('Mars/Olympus');
assert.equal(utcApp.api.getTimezone(),'UTC','invalid status values cannot break date rendering');
app.api.fetch('/api/example',{headers:{'X-Test':'value'}});
assert.equal(new Headers(app.requests[0].opts.headers).get('Accept-Language'),'zh-CN');
assert.equal(new Headers(app.requests[0].opts.headers).get('X-Test'),'value');
const ui=path.join(root,'webui/ui-messages.json');
assert.ok(fs.existsSync(ui),'UI resources must be shared with server rendering');
assert.ok(!fs.existsSync(path.join(root,'webui/ui-messages.js')),'the script route must use the JSON source without a duplicate catalog');
const catalogs=JSON.parse(fs.readFileSync(ui,'utf8'));
assert.deepEqual(Object.keys(catalogs.en).sort(),Object.keys(catalogs['zh-CN']).sort(),'locale keys must match');
for(const [key,value] of Object.entries(catalogs.en)) {
 assert.ok(typeof value==='string' && value.trim(),key+' English resource must be nonempty');
 assert.ok(typeof catalogs['zh-CN'][key]==='string' && catalogs['zh-CN'][key].trim(),key+' Chinese resource must be nonempty');
 const params=s=>[...s.matchAll(/\{([\w]+)\}/g)].map(m=>m[1]).sort();
 assert.deepEqual(params(value),params(catalogs['zh-CN'][key]),key+' placeholders must match');
}
console.log('shared i18n behaviors passed');

// A small DOM adapter executes real page scripts; state and translations remain production code.

const login=boot(), loginDOM=dom(login);
vm.runInContext(pageScript('login.html'),login.context);
loginDOM.get('password').value='unsaved secret';
loginDOM.get('togglePassword').handlers.click();
assert.equal(loginDOM.get('password').type,'text');
assert.equal(loginDOM.get('togglePassword').getAttribute('aria-label'),'Hide password');
login.api.setLocale('zh-CN');
assert.equal(loginDOM.get('togglePassword').getAttribute('aria-label'),'隐藏密码');
assert.equal(loginDOM.get('password').value,'unsaved secret');
async function verifyNotificationDrafts(){
const notifications=boot(), notificationDOM=dom(notifications);
vm.runInContext(pageScript('notifications.html'),notifications.context);
notifications.window.fetch=()=>Promise.resolve({ok:true,json:()=>Promise.resolve({enabled:true,language:'zh-CN',email_configs:[{name:'Original',password:'',enabled:true}]})});
await vm.runInContext('loadConfig()',notifications.context);
vm.runInContext(`setField('email_configs',0,'name','Unsaved name',false);setTemplate('backup_success','My custom {device_name}');`,notifications.context);
notifications.api.setLocale('zh-CN');
assert.equal(vm.runInContext('Object.hasOwn(cfg,"language")',notifications.context),false,'notifications have no independent language preference');
assert.equal(vm.runInContext('cfg.email_configs[0].name',notifications.context),'Unsaved name');
assert.equal(vm.runInContext('cfg.notification_templates.backup_success',notifications.context),'My custom {device_name}');
assert.equal(vm.runInContext('notifDirty',notifications.context),true);
}
console.log('page language switching preserves live state and unsaved inputs');
const accessible=boot(), accessibleDOM=dom(accessible);
const heading=accessibleDOM.get('title'), image=accessibleDOM.get('image'), languageButton=accessibleDOM.get('languageButton');
heading.setAttribute('data-i18n','page.login');
image.setAttribute('data-i18n-alt','guide.wifiAlt');image.setAttribute('data-i18n-aria','guide.homeAria');
languageButton.setAttribute('data-lang','en');
accessible.api.apply();
assert.equal(heading.textContent,catalogs.en['page.login']);
assert.equal(image.getAttribute('alt'),catalogs.en['guide.wifiAlt']);
assert.equal(image.getAttribute('aria-label'),catalogs.en['guide.homeAria']);
assert.equal(languageButton.getAttribute('aria-pressed'),'true');
accessible.api.setLocale('zh-CN');accessible.api.apply();
assert.equal(image.getAttribute('alt'),catalogs['zh-CN']['guide.wifiAlt']);
assert.equal(languageButton.getAttribute('aria-pressed'),'false');
assert.equal(accessible.api.tree('guide').stepTitles[0],catalogs['zh-CN']['guide.stepTitles.0']);
// The home template's keys live in the bilingual native catalog and are
// checked against it in native-i18n.test.js.
// The login script registers its own brand text; it must exist in both languages.
function pageRegistered(app,key){
 const before=app.api.getLocale(),found=['en','zh-CN'].every(locale=>{app.api.setLocale(locale);return app.api.t(key)!==key;});
 app.api.setLocale(before);return found;
}
for(const filename of ['notifications.html','login.html','onboarding.html']) {
 const source=fs.readFileSync(path.join(root,'webui',filename),'utf8');
 for(const match of source.matchAll(/(?:data-i18n(?:-ph|-aria|-alt|-title|-href)?="|\btr\(')([a-zA-Z][\w.]*)(?:"|')/g)) {
  assert.ok(catalogs.en[match[1]]||filename==='login.html'&&pageRegistered(login,match[1]),filename+' uses missing key '+match[1]);
 }
 for(const match of source.matchAll(/\{\{t \$\.Locale "([\w.]+)"/g)) {
  assert.ok(catalogs.en[match[1]],filename+' server template uses missing key '+match[1]);
 }
}
console.log('accessible text and all referenced UI resources are translated');
// Onboarding translations, pairing errors and discovery state now run together against
// the complete external page script and actual template in console-i18n.test.js.
// No extracted business functions or removed footer/language controls are simulated.
const apiCatalog=JSON.parse(fs.readFileSync(path.join(root,'../i18n/messages.json'),'utf8'));

async function verifyNotificationDeliveryResults(){
 const deliveryApp=boot(),deliveryDOM=dom(deliveryApp);
 deliveryApp.api.register(apiCatalog);
 vm.runInContext(pageScript('notifications.html'),deliveryApp.context);
 deliveryApp.window.fetch=()=>Promise.resolve({ok:true,status:200,json:()=>Promise.resolve({enabled:true,language:'en'})});
 await vm.runInContext('loadConfig()',deliveryApp.context);
 for(const result of [
   {status:409,data:{attempted:0,succeeded:0,failed:0},key:'notif.testNoTargets'},
   {status:502,data:{attempted:1,succeeded:0,failed:1},key:'notif.testFailed'},
   {status:207,data:{attempted:2,succeeded:1,failed:1},key:'notif.testPartial',params:{succeeded:1,failed:1}},
   {status:200,data:{attempted:1,succeeded:1,failed:0},key:'notif.testSent'}
 ]) {
   deliveryApp.window.fetch=()=>Promise.resolve({ok:result.status>=200&&result.status<300,status:result.status,json:()=>Promise.resolve(result.data)});
   vm.runInContext('testNotification()',deliveryApp.context);
   await new Promise(resolve=>setImmediate(resolve));
   assert.equal(deliveryDOM.get('toastMsg').textContent,deliveryApp.api.t(result.key,result.params),'notification delivery status '+result.status+' must match the actual result');
 }
 console.log('notification delivery results match the actual outcome in the active language');
}
async function runAllBehaviorChecks(){
 await verifyNotificationDrafts();
 await verifyNotificationDeliveryResults();
 require('./context-i18n.test');
 require('./locale-preferences.test');
 require('./console-i18n.test');
 await require('./notifications-i18n.test')();
}
runAllBehaviorChecks().catch(error=>{console.error(error);process.exitCode=1;});
