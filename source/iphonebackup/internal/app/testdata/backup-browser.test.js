'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
function deferred(){let resolve,reject;const promise=new Promise((a,b)=>{resolve=a;reject=b;});return {promise,resolve,reject};}
async function tick(){for(let i=0;i<8;i++)await Promise.resolve();}

const test = require('node:test');
const vm = require('node:vm');
const nativeFile = name => path.resolve(__dirname, name.endsWith('.css') ? '../webui/css' : '../webui/js', name);
const nativeSource = name => fs.readFileSync(nativeFile(name), 'utf8');
const translate = (key, ...args) => key.replace(/\{(\d+)\}/g, (_, index) => args[index]);
// Only remove ESM declarations; execute the complete production module, never a copy of its behavior.
function loadNativeModule(name, context) {
  vm.runInContext(nativeSource(name).replace(/^import .*;\r?\n/gm, '').replace(/^export /gm, ''), context, {filename:nativeFile(name)});
}
function loadNativeFunction(file, name, context) {
  const source = nativeSource(file), start = source.search(new RegExp('^(?:export )?(?:async )?function ' + name + '\\(', 'm'));
  assert.notEqual(start, -1, `${file}: missing production function ${name}`);
  const end = source.slice(start).search(/^\}/m);
  assert.notEqual(end, -1, `${file}: missing end of ${name}`);
  vm.runInContext(source.slice(start, start + end + 1).replace(/^export /, ''), context, {filename:nativeFile(file)});
}
const nativeHelpers = (() => {
  const context = vm.createContext({t:translate, getLocale:()=> 'en'});
  loadNativeModule('ui.js', context);
  loadNativeModule('identity-error.js', context);
  return vm.runInContext('({bytes,date,active,escapeHTML,isIdentityError,icon})', context);
})();

// Inspect nesting in the emitted production HTML; this is not a browser layout engine.

test('picker icons are the project\'s own drawings and remain passive same-origin images',()=>{
  const {createHash}=require('node:crypto');
  const hashes={
    'ic_folder.svg':'b523b4e3ccefcc0a2de677db55355deb7531f8a42cae95388089ec8b092357f7',
    'ic_ft_folder.svg':'510a644bd5c3287c72d832fb67566b6693778b588e08287fcd384f8bfa4cc43a',
    'ic_ft_nas.svg':'1cc34c711fa5563731cb4071a20f71d231840a1d4d48408210113e0744b909e6',
    'ic_ct_arrow_gotop.svg':'12997fb6fedbebbde725305c57827f2f9239c64c8e97d057fe0336fd92e85e57'
  };
  for(const [file,hash] of Object.entries(hashes)){
    const data=fs.readFileSync(path.resolve(__dirname,'../webui/images',file));
    assert.equal(createHash('sha256').update(data).digest('hex'),hash,file);
    assert.doesNotMatch(data.toString(),/<script|<foreignObject|\son\w+\s*=|(?:href|url)\s*\(?\s*["']?(?:https?:|\/\/|data:)/i);
  }
  for(const name of ['fs6-folder','fs6-tree-folder','fs6-nas','fs6-up']){
    const html=nativeHelpers.icon(name);
    assert.match(html,/^<img class="tk-fs6-icon" src="\/static\/images\/[^"/]+\.svg"/);
    assert.match(html,/alt="" aria-hidden="true" draggable="false"/);
    assert.doesNotMatch(html,/<svg|<script|\son\w+=/);
  }
  assert.match(nativeHelpers.icon('folder'),/^<svg/);
  assert.doesNotMatch(nativeHelpers.icon('../outside'),/<img/);
});

function nativeScheduleFixture() {
  const settings = {schedule:{enabled:false,transport:'auto',windowMinutes:null,native:{startTime:'18:00',endTime:'06:00',intervalHours:24,minBatteryLevel:20,onlyWhenCharging:true}}};
  const original = JSON.stringify(settings), requests = [], button = {disabled:false};
  let submit, html, error, closed = 0;
  const fields = Object.fromEntries(Object.entries(settings.schedule.native).map(([key,value]) => [key,typeof value === 'boolean' ? {checked:value} : {value:String(value)}]));
  fields.enabled = {checked:false};
  const form = {elements:fields,isConnected:true,valid:true,reportValidity(){return this.valid;},querySelector(){return button;},addEventListener(type,fn){if(type === 'submit') submit=fn;}};
  const context = vm.createContext({t:translate,ht:translate,esc:nativeHelpers.escapeHTML,
    $:() => form,dialog(markup){html=markup;},closeDialog(){closed++;form.isConnected=false;},showDialogError(value){error=value;}});
  loadNativeFunction('native-platform.js','showNativeSchedule',context);
  context.showNativeSchedule(settings, update => { const request=deferred();requests.push({...request,update:JSON.parse(JSON.stringify(update))});return request.promise; });
  return {settings,original,requests,button,form,fields,html:()=>html,error:()=>error,closed:()=>closed,submit:()=>submit({preventDefault(){}})};
}

test('native schedule drafts stay local until save and cancel performs no writes',async () => {
  const f=nativeScheduleFixture();f.fields.startTime.value='19:15';f.form.isConnected=false;
  assert.equal(f.requests.length,0);assert.equal(JSON.stringify(f.settings),f.original);
  assert.match(f.html(),/data-action="close"/);
  const unchanged=nativeScheduleFixture();await unchanged.submit();assert.equal(unchanged.requests.length,0);assert.equal(unchanged.closed(),1);
  const invalid=nativeScheduleFixture();invalid.form.valid=false;await invalid.submit();assert.equal(invalid.requests.length,0);assert.equal(invalid.closed(),0);
});

test('native schedule sends only edited fields, blocks duplicate saves and retains failed drafts',async () => {
  const f=nativeScheduleFixture();f.fields.startTime.value='19:15';f.fields.enabled.checked=true;
  const pending=f.submit();assert.equal(f.button.disabled,true);await f.submit();assert.equal(f.requests.length,1);
  assert.deepEqual(f.requests[0].update,{enabled:true,native:{startTime:'19:15'}});
  f.requests[0].reject(Object.assign(new Error('not saved'),{status:403,code:'csrf_required'}));await pending;
  assert.equal(f.closed(),0);assert.equal(f.button.disabled,false);assert.equal(f.error().message,'not saved');
  assert.equal(f.fields.startTime.value,'19:15');assert.equal(JSON.stringify(f.settings),f.original);
  const retry=f.submit();f.requests[1].resolve({});await retry;assert.equal(f.closed(),1);
});

// Only 401 or the server's explicit identity change ends the session; a CSRF,
// cross-site or feature-gate 403 must stay a visible, retryable error.
const identityErrorCases = [{status:401},{status:403,code:'account_identity_changed'}];
const ordinaryDenials = [{status:403,code:'csrf_required'},{status:403,code:'permission_denied'},{status:403}];

function nativeManagementFixture(mode = 'remove', backupOverrides = {}) {
  const A = 'a'.repeat(40), requests = [], observers = [], listeners = new Map();
  const backup = {id:'1'.repeat(32),deviceId:A,deviceName:'<test & "phone">',canDelete:true,
    native:{source:{kind:'point',store_id:'2'.repeat(32)}},...backupOverrides};
  let root, nodes, html = '', onClose, current = true, completed = 0, authErrors = 0, closeCount = 0, refreshCount = 0;
  function element(tag = 'div') {
    return {tag, children:[], events:new Map(), attrs:{}, style:{}, dataset:{}, hidden:false, disabled:false, textContent:'', value:'', isConnected:true,
      blur() { this.blurred = true; }, append(...items) { this.children.push(...items); }, replaceChildren(...items) { this.children = items; },
      setAttribute(key,value) { this.attrs[key] = value; }, removeAttribute(key) { delete this.attrs[key]; }, addEventListener(name,fn) { this.events.set(name,fn); }, removeEventListener(name,fn) { if(this.events.get(name)===fn)this.events.delete(name); }, focus() { this.focused = true; },
      querySelectorAll(selector) { return this.children.flatMap(child => [...(child.tag === 'button' && (selector !== 'button:not(:disabled)' || !child.disabled) ? [child] : []), ...child.querySelectorAll(selector)]); },
      querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }};
  }
  const overlay = element(), card = element();
  const context = vm.createContext({AbortController, URLSearchParams, document:{createElement:element,
      documentElement:{style:{setProperty(){}}}, addEventListener:(name,fn)=>listeners.set(name,fn)},
    window:{innerHeight:800,addEventListener(){}}, setupFocusModality(){}, dialogVisibilityChanged:null,
    t:translate, ht:translate, getLocale:()=> 'en', icon:nativeHelpers.icon, bytes:nativeHelpers.bytes, isIdentityError:nativeHelpers.isIdentityError,
    esc:mode === 'history' ? nativeHelpers.escapeHTML : value=>String(value).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('"','&quot;'), date:value=>value,
    $:selector=>selector === '#tk-overlay' ? overlay : selector === '#tk-dialog' ? card : root,
    MutationObserver:class { constructor(fn) { this.fn=fn; observers.push(this); } observe() { this.connected=true; } disconnect() { this.connected=false; } },
    dialog(markup, options) {
      html=markup; onClose=options.onClose; overlay.hidden=false; overlay.dataset.dismissible='true'; root=element(); nodes=new Map();
      for (const name of ['confirm','cancel','error','status','list','refresh','details','time','size','encryption','pinned','baseline',
        'retention','pin','start-check','cancel-check','export','confirm-unpin','discard-preview','preview','export-section','cancel-export','download','evidence','check','export-status','unpin-warning','affected','freed-row','freed','added-row','added']) nodes.set(name,element(['confirm','cancel','refresh','pin','start-check','cancel-check','export','confirm-unpin','discard-preview','cancel-export'].includes(name)?'button':'div'));
      for (const name of ['body','browse','browse-note','files-section','files-search','files-clear','files-submit','files-status','files-error','files-list','files-prev','files-next','files-page','files-refresh','files-back','files-categories','files-detail','management','pagination']) nodes.set(name,element(name === 'files-search' ? 'form' : ['browse','files-clear','files-submit','files-prev','files-next','files-refresh','files-back'].includes(name) ? 'button' : 'div'));
      const q = element('input'), category = element('select');
      category.value = 'all';
      category.options = ['all','photos','videos','audio','documents','databases','app-data','other'].map(value=>({...element('option'),value}));
      nodes.get('files-search').elements = Object.assign([category,q,nodes.get('files-clear'),nodes.get('files-submit')],{category,q});
      for (const name of ['error','details','pinned','baseline','files-section','files-error']) nodes.get(name).hidden=true;
      root.querySelector=selector=>nodes.get(selector === '[type="submit"]' ? 'confirm' : selector === '[data-action="close"]' ? 'cancel' : selector.match(/data-(?:remove|removed|point|history)-([^\]]+)/)[1]);
    },
    closeDialog() { if (root?.isConnected) { root.isConnected=false; closeCount++; } const fn=onClose; onClose=null; fn?.(); },
    api(url,options) { const d=deferred(); requests.push({...d,url,options,method:options?.method || 'GET'}); return d.promise; },
    mutate(url,body,method='POST',options) { const d=deferred(); requests.push({...d,url,body,method,options}); return d.promise; }
  });
  loadNativeModule('native-platform.js',context);
  loadNativeModule('content-scroll.js',context);
  // Media decoding is covered independently; these fixtures exercise management confirmations.
  context.createNativeHistoryMedia=()=>({refresh(){},reset(){}});
  // Exercise the original Escape/backdrop dismissal guards, not a fixture implementation of them.
  loadNativeFunction('ui.js','setupDialogs',context); context.setupDialogs();
  const isCurrent=()=>current, done=()=>completed++, expired=()=>{ authErrors++; context.closeDialog(); };
  if (mode === 'remove') context.showNativeRemoveDevice({id:A,name:'<test & phone>'},isCurrent,done,expired);
  else if (mode === 'history') context.showNativeHistoryDelete(backup,isCurrent,done,()=>refreshCount++,expired);
  else if (mode === 'detail') context.showNativeHistoryDetail(backup,isCurrent,()=>refreshCount++,expired);
  else context.showNativeRemovedDevices(isCurrent,done,expired);
  return {A,backup,requests,nodes,overlay,root,observers,html:()=>html,completed:()=>completed,authErrors:()=>authErrors,closeCount:()=>closeCount,refreshCount:()=>refreshCount,
    setCurrent(value) { current=value; }, close:context.closeDialog,
    escape() { listeners.get('keydown')({key:'Escape',preventDefault(){}}); },
    backdrop() { overlay.events.get('click')({target:overlay}); },
    replaceDialog() {
      if (root) root.isConnected=false;
      context.dialog('<h2 id="tk-dialog-title">Replacement view</h2>',{});
      for (const o of observers) if (o.connected) o.fn();
      return {root,nodes};
    },
    submit() { return root.events.get('submit')({preventDefault(){}}); },
    reload() { return nodes.get('refresh').events.get('click')(); },
    button(index=0) { return nodes.get('list').children[index].children[1]; },
    click(button) { return button.events.get('click')(); },
    reply(index,data={}) { requests[index].resolve(data); }};
}
const removedItems = (id = 'a'.repeat(40)) => ({count:1,items:[{id,name:'<script>name</script>',productType:'<model>',removedAt:'2026-11-29T08:00:00+08:00',lastBackupAt:null,backupPreserved:true}]});

test('native removal requires explicit confirmation, prevents duplicate posts and preserves data wording',async () => {
  const f=nativeManagementFixture();
  assert.equal(f.requests.length,0); assert.match(f.html(),/&lt;test &amp; phone>/);
  assert.match(f.html(),/备份文件都会保留/); assert.match(f.html(),/需要接上数据线重新添加，设置会回到默认/); assert.doesNotMatch(f.html(),/type="checkbox"|deleteBackups|清除全部备份/);
  const first=f.submit(); await tick(); const duplicate=f.submit(); await duplicate;
  assert.equal(f.requests.length,1); assert.equal(f.requests[0].url,`devices/${f.A}/remove`); assert.equal(f.requests[0].method,'POST'); assert.equal(Object.keys(f.requests[0].body).length,0);
  assert.equal(f.completed(),0); assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('cancel').disabled,true); assert.equal(f.overlay.dataset.dismissible,'false');
  f.requests[0].reject(Object.assign(new Error('busy'),{status:409,code:'busy'})); await first;
  assert.equal(f.completed(),0); assert.equal(f.root.isConnected,true); assert.match(f.nodes.get('error').textContent,/设备正忙/);
  assert.equal(f.nodes.get('confirm').disabled,false); assert.equal(f.overlay.dataset.dismissible,'true');
  const retry=f.submit(); f.reply(1); await retry;
  assert.equal(f.completed(),1); assert.equal(f.closeCount(),1); assert.equal(f.root.isConnected,false);
});

test('native removal preserves confirmation after persistence failure and only expires current identity',async () => {
  const f=nativeManagementFixture(), pending=f.submit();
  f.requests[0].reject(Object.assign(new Error('<error>not saved'),{status:500,code:'persistence_failed'})); await pending;
  assert.equal(f.nodes.get('error').textContent,'<error>not saved'); assert.equal('innerHTML' in f.nodes.get('error'),false);
  assert.equal(f.completed(),0); assert.equal(f.nodes.get('cancel').disabled,false);
  for (const fields of identityErrorCases) {
    const live=nativeManagementFixture(), attempt=live.submit(); live.requests[0].reject(Object.assign(new Error('expired'),fields)); await attempt;
    assert.equal(live.authErrors(),1); assert.equal(live.root.isConnected,false);
    const old=nativeManagementFixture(), late=old.submit(); old.setCurrent(false); old.requests[0].reject(Object.assign(new Error('expired'),fields)); await late;
    assert.equal(old.authErrors(),0); assert.equal(old.completed(),0);
  }
});

test('native removal shows an ordinary 403 in the confirmation instead of ending the session',async () => {
  for (const fields of ordinaryDenials) {
    const f=nativeManagementFixture(), pending=f.submit(); f.requests[0].reject(Object.assign(new Error('<denied>'),fields)); await pending;
    assert.equal(f.authErrors(),0,JSON.stringify(fields)); assert.equal(f.root.isConnected,true); assert.equal(f.completed(),0);
    assert.equal(f.nodes.get('error').textContent,'<denied>'); assert.equal(f.nodes.get('error').hidden,false);
    assert.equal(f.nodes.get('confirm').disabled,false); assert.equal(f.overlay.dataset.dismissible,'true');
    const retry=f.submit(); f.reply(1); await retry; assert.equal(f.completed(),1);
  }
});

test('native removal ignores old or closed confirmations and late successes',async () => {
  const stale=nativeManagementFixture(); stale.setCurrent(false); await stale.submit(); assert.equal(stale.requests.length,0);
  for (const invalidate of [f=>f.close(),f=>f.setCurrent(false),f=>f.replaceDialog()]) {
    const f=nativeManagementFixture(), pending=f.submit(); invalidate(f); f.reply(0); await pending;
    assert.equal(f.completed(),0); assert.equal(f.authErrors(),0);
  }
});

test('removed device list loads only when opened, renders text safely and explains re-adding',async () => {
  const f=nativeManagementFixture('list'); await tick();
  assert.equal(f.requests.length,1); assert.equal(f.requests[0].url,'removed-devices'); assert.equal(f.requests[0].method,'GET');
  assert.match(f.html(),/重新添加需要接上数据线，设置会回到默认/); assert.match(f.html(),/备份文件都会保留/);
  assert.match(f.nodes.get('status').textContent,/正在读取/); assert.equal(f.nodes.get('refresh').disabled,true);
  await f.reload(); assert.equal(f.requests.length,1);
  f.reply(0,removedItems()); await tick();
  assert.equal(f.nodes.get('status').textContent,'已移除 1 台设备。'); assert.equal(f.nodes.get('refresh').disabled,false);
  const info=f.nodes.get('list').children[0].children[0];
  assert.equal(info.children[0].textContent,'<script>name</script>'); assert.equal('innerHTML' in info.children[0],false);
  assert.match(info.children[1].textContent,/<model>.*上次备份：—.*移除时未删除备份/); assert.equal(info.style.overflowWrap,'anywhere');
  await tick(); assert.equal(f.requests.length,1); f.close();
});

test('removed list can retry failed reads and distinguishes empty results from read failures',async () => {
  const f=nativeManagementFixture('list'); f.requests[0].reject(new Error('network unavailable')); await tick();
  assert.equal(f.nodes.get('status').textContent,'读取失败，请重试。'); assert.equal(f.nodes.get('refresh').disabled,false);
  const retry=f.reload(); assert.match(f.nodes.get('status').textContent,/正在读取/); assert.equal(f.nodes.get('error').hidden,true);
  f.reply(1,{count:0,items:[]}); await retry;
  assert.equal(f.nodes.get('status').textContent,'没有已移除的设备。'); assert.equal(f.nodes.get('list').children.length,0); f.close();
});

test('removed list sends a device back to the add page and never writes to the backend',async () => {
  const f=nativeManagementFixture('list'); f.reply(0,removedItems()); await tick();
  const button=f.button(); assert.equal(button.textContent,'重新添加'); assert.equal(button.disabled,false);
  f.click(button); await tick();
  assert.equal(f.requests.length,1); assert.equal(f.completed(),1); assert.equal(f.nodes.get('list').children.length,1);
  const reading=f.reload(); assert.equal(f.requests.length,2); assert.equal(f.requests[1].method,'GET'); assert.equal(f.button().disabled,true);
  f.click(f.button()); assert.equal(f.completed(),1);
  f.reply(1,removedItems()); await reading; assert.equal(f.button().disabled,false);
  f.setCurrent(false); f.click(f.button()); assert.equal(f.completed(),1); f.close();
});

test('removed list aborts reads on close or replacement and never renders late data',async () => {
  for (const invalidate of [f=>f.close(),f=>f.replaceDialog()]) {
    const f=nativeManagementFixture('list'); invalidate(f);
    assert.equal(f.requests[0].options.signal.aborted,true); assert.ok(f.observers.every(o=>!o.connected));
    const message=f.nodes.get('status').textContent; f.reply(0,removedItems()); await tick();
    assert.equal(f.nodes.get('list').children.length,0); assert.equal(f.nodes.get('status').textContent,message);
  }
  const old=nativeManagementFixture('list'); old.setCurrent(false); old.reply(0,removedItems()); await tick();
  assert.equal(old.nodes.get('list').children.length,0); old.close();
});

test('removed list expires only current authorized views',async () => {
  for (const fields of identityErrorCases) {
    const live=nativeManagementFixture('list');
    live.requests[0].reject(Object.assign(new Error('expired'),fields)); await tick();
    assert.equal(live.authErrors(),1); assert.equal(live.root.isConnected,false);
    const old=nativeManagementFixture('list'); old.setCurrent(false); old.requests[0].reject(Object.assign(new Error('expired'),fields)); await tick(); assert.equal(old.authErrors(),0); old.close();
  }
});

test('removed list shows an ordinary 403 in place and keeps the list usable',async () => {
  for (const fields of ordinaryDenials) {
    const f=nativeManagementFixture('list');
    f.requests[0].reject(Object.assign(new Error('<denied>'),fields)); await tick();
    assert.equal(f.authErrors(),0,JSON.stringify(fields)); assert.equal(f.root.isConnected,true); assert.equal(f.completed(),0);
    assert.equal(f.nodes.get('error').textContent,'<denied>'); assert.equal(f.nodes.get('error').hidden,false);
    assert.equal(f.nodes.get('refresh').disabled,false);
    f.close();
  }
});

// Synthetic API records retain the backend field names; no NAS, phone or real deletion is involved.
function historyPoint(f, overrides = {}) {
  return {id:f.backup.id,udid:f.A,store_id:f.backup.native.source.store_id,revision:7,
    state:'normal',can_delete:true,in_use:false,pinned:false,baseline:false,can_pin:true,can_check:true,can_export:false,
    completion_unknown:false,completed_at:'2026-11-29T08:00:00+08:00',committed_at:'2026-11-29T08:01:00+08:00',
    bytes_known:true,bytes:2048,encryption:'encrypted',...overrides};
}
function historyView(f, replacement) {
  const view = target => target && ({connected:target.root.isConnected,nodes:[...target.nodes].map(([name,n])=>[name,n.textContent,n.hidden,n.disabled,n.attrs])});
  return JSON.stringify({old:view(f),replacement:view(replacement),html:f.html(),dismissible:f.overlay.dataset.dismissible,closes:f.closeCount()});
}
async function readyNativeDetail(overrides = {}) {
  const f = nativeManagementFixture('detail'); f.reply(0,historyPoint(f,{encryption:'encrypted',can_export:true,...overrides})); await tick();
  f.requests[1].reject(Object.assign(new Error('no check session'),{status:410})); await tick(); return f;
}

test('native detail reads only its own point, retains unknowns and does not claim parsed content or full verification',async () => {
  const f = await readyNativeDetail({bytes_known:false,encryption:'unknown',completion_unknown:true,can_check:false,pinned:true,baseline:true});
  assert.equal(f.requests.length,2); assert.equal(f.requests[1].url,f.requests[0].url+'/check');
  assert.equal(f.nodes.get('size').textContent,'未提供'); assert.equal(f.nodes.get('time').textContent,'时间未知');
  assert.equal(f.nodes.get('added-row').hidden,true,'usage rows stay hidden until the server finished its scan'); assert.equal(f.nodes.get('freed-row').hidden,true);
  assert.equal(f.nodes.get('added').textContent,''); assert.equal(f.nodes.get('freed').textContent,'');
  assert.match(f.nodes.get('retention').textContent,/已固定保留.*增量基线/);
  assert.equal(f.nodes.get('start-check').disabled,true); assert.equal(f.nodes.get('pin').disabled,false);
  assert.match(f.html(),/清单检查不等于完整校验/); assert.match(f.html(),/不支持还原/);
  assert.match(f.html(),/不解析短信、联系人或数据库内容，不读取手机，也不还原/);
  assert.equal(f.nodes.get('browse').disabled,true);
  assert.ok(f.requests.every(r=>r.method==='GET')); f.close();
});

test('native detail unpin previews affected dates without IDs and needs a separate confirmation, never automatic deletion',async () => {
  const f=await readyNativeDetail({pinned:true,revision:23}), token='f'.repeat(32);
  const click=f.click(f.nodes.get('pin')); await tick();
  assert.equal(f.requests[2].url,f.requests[0].url+'/pin-preview'); assert.deepEqual({...f.requests[2].body},{revision:23,pinned:false});
  await f.click(f.nodes.get('pin')); await f.reload(); f.escape(); f.backdrop(); assert.equal(f.requests.length,3); assert.equal(f.root.isConnected,true);
  f.reply(2,{token,revision:23,affected_count:1,points:[{id:f.backup.id,completed_at:'2026-11-29T08:00:00+08:00'}]}); await click;
  assert.equal(f.nodes.get('preview').hidden,false); assert.match(f.nodes.get('unpin-warning').textContent,/可能自动清理 1 份/);
  assert.equal(f.nodes.get('affected').children[0].textContent,'2026-11-29T08:00:00+08:00'); assert.ok(!f.nodes.get('affected').children[0].textContent.includes(f.backup.id));
  assert.equal(f.requests.length,3,'preview does not write pin state');
  const confirm=f.click(f.nodes.get('confirm-unpin')); await tick();
  assert.deepEqual({...f.requests[3].body},{revision:23,pinned:false,token}); assert.equal(f.requests[3].url,f.requests[0].url+'/pin');
  f.reply(3,{ok:true}); await tick(); f.reply(4,historyPoint(f,{pinned:false,revision:24})); await tick();
  f.requests[5].reject(Object.assign(new Error('gone'),{status:410})); await confirm;
  assert.equal(f.refreshCount(),1); assert.equal(f.nodes.get('preview').hidden,true); assert.equal(f.nodes.get('pin').textContent,'固定保留');
  assert.equal(f.requests.some(r=>r.method==='DELETE'),false); f.close();
});

test('native detail pin changes do not reuse stale revisions after conflict or an uncertain reply',async () => {
  for (const fields of [{status:409},{status:403,code:'csrf_required'},{}]) {
    const f=await readyNativeDetail(), action=f.click(f.nodes.get('pin')); f.requests[2].reject(Object.assign(new Error('not confirmed'),fields)); await action;
    assert.equal(f.authErrors(),0); assert.equal(f.nodes.get('pin').disabled,true); assert.equal(f.nodes.get('refresh').disabled,false);
    assert.equal(f.nodes.get('error').textContent,'not confirmed'); await f.click(f.nodes.get('pin')); assert.equal(f.requests.length,3); f.close();
  }
});

test('native detail manifest checks retain exact cancellation IDs and survive dialog closure without a hidden cancel',async () => {
  const f=await readyNativeDetail(), id='bkp-123456789abc', action=f.click(f.nodes.get('start-check'));
  assert.deepEqual({...f.requests[2].body},{revision:7,action:'start'}); f.reply(2,{id}); await tick();
  f.reply(3,historyPoint(f,{can_check:false,in_use:true})); await tick(); f.reply(4,{id,saved:false,result:{kind:'manifest',state:'running'}}); await action;
  assert.equal(f.nodes.get('cancel-check').hidden,false); assert.match(f.nodes.get('check').textContent,/正在检查备份清单/);
  const cancel=f.click(f.nodes.get('cancel-check')); assert.deepEqual({...f.requests[5].body},{action:'cancel',id});
  f.reply(5,{id}); await tick(); f.reply(6,historyPoint(f)); await tick(); f.reply(7,{id,saved:true,result:{kind:'manifest',state:'unavailable',reason:'cancelled'}}); await cancel;
  assert.equal(f.nodes.get('cancel-check').hidden,true); assert.match(f.nodes.get('check').textContent,/检查未完成.*cancelled/);
  const count=f.requests.length; f.close(); assert.equal(f.requests.length,count); assert.ok(f.requests.every(r=>r.options.signal.aborted));
});

function detailExport(f,extra={}) {
  const id='e'.repeat(32); return {id,point_id:f.backup.id,udid:f.A,state:'ready',expires_at:new Date(Date.now()+300000).toISOString(),
    can_download:true,download_url:'/api/backup-export/'+id+'/download',filename:'backup.tar',...extra};
}
test('native detail exposes a one-use download only after an acknowledged export, and shows server state rather than saved-file success',async () => {
  const f=await readyNativeDetail(), prepare=f.click(f.nodes.get('export')); await tick();
  assert.equal(f.requests[2].url,f.requests[0].url+'/exports'); assert.deepEqual({...f.requests[2].body},{});
  await f.click(f.nodes.get('export')); assert.equal(f.requests.length,3); f.reply(2,detailExport(f)); await prepare;
  assert.equal(f.nodes.get('download').attrs.href,detailExport(f).download_url); assert.equal(f.nodes.get('download').hidden,false);
  let prevented=0; const event={preventDefault(){prevented++;}}; f.nodes.get('download').events.get('click')(event); assert.equal(prevented,0);
  f.nodes.get('download').events.get('click')(event); assert.equal(prevented,1,'a second click cannot replay the consumed URL');
  const reload=f.reload(); f.reply(3,historyPoint(f)); await tick(); f.requests[4].reject(Object.assign(new Error('none'),{status:410})); await tick();
  f.reply(5,detailExport(f,{state:'transferred',can_download:false,download_url:null})); await reload;
  assert.equal(f.nodes.get('download').attrs.href,undefined); assert.match(f.nodes.get('export-status').textContent,/服务器传输已结束.*浏览器中确认文件已保存/); f.close();
});

test('native detail can explicitly cancel an export without deleting a backup',async () => {
  const f=await readyNativeDetail(), prepare=f.click(f.nodes.get('export')); f.reply(2,detailExport(f)); await prepare;
  const cancel=f.click(f.nodes.get('cancel-export')); assert.equal(f.requests[3].method,'DELETE'); assert.equal(f.requests[3].url,f.requests[0].url+'/exports/'+'e'.repeat(32));
  assert.deepEqual({...f.requests[3].body},{}); f.reply(3,detailExport(f,{state:'cancelled',can_download:false,download_url:null})); await tick();
  f.reply(4,historyPoint(f)); await tick(); f.requests[5].reject(Object.assign(new Error('none'),{status:410})); await tick();
  f.reply(6,detailExport(f,{state:'cancelled',can_download:false,download_url:null})); await cancel;
  assert.equal(f.nodes.get('cancel-export').hidden,true); assert.equal(f.nodes.get('download').hidden,true); assert.match(f.nodes.get('export-status').textContent,/已取消/); f.close();
});

for (const invalidate of [f=>f.close(),f=>f.replaceDialog(),f=>f.setCurrent(false)]) test('native detail isolates late reads and aborts on dismissal or replacement',async () => {
  const f=nativeManagementFixture('detail'); invalidate(f); const before=historyView(f);
  f.reply(0,historyPoint(f)); await tick(); assert.equal(historyView(f),before); assert.equal(f.requests.length,1);
  if (f.root.isConnected) f.close(); assert.equal(f.requests[0].options.signal.aborted,true);
});

async function readyHistory(overrides = {}) {
  const f = nativeManagementFixture('history'); f.reply(0,historyPoint(f,overrides)); await tick(); return f;
}

test('native history opens the original dialog with an escaped name and only one abortable read', async () => {
  const f = nativeManagementFixture('history');
  assert.match(f.html(),/&lt;test &amp; &quot;phone&quot;&gt;/); assert.doesNotMatch(f.html(),/<test|<script/);
  for (const fragment of ['id="tk-dialog-title"','id="native-history-delete"','role="status"','aria-live="polite"','role="alert"','data-action="close"']) assert.ok(f.html().includes(fragment),fragment);
  assert.match(f.html(),/不会删除手机内容、其他版本或整个备份文件夹/);
  assert.match(f.html(),/此操作无法撤销/);
  assert.equal(f.requests.length,1); assert.equal(f.requests[0].method,'GET');
  assert.equal(f.requests[0].url,`devices/${f.A}/history-points/${f.backup.id}`);
  assert.ok(f.requests[0].options.signal instanceof AbortSignal);
  assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('refresh').disabled,true);
  assert.equal(f.nodes.get('cancel').disabled,false); assert.equal(f.nodes.get('details').hidden,true);
  await f.submit(); await f.reload(); assert.equal(f.requests.length,1,'loading blocks both submit and duplicate GET');
  f.reply(0,historyPoint(f)); await tick();
  assert.equal(f.nodes.get('details').hidden,false); assert.equal(f.nodes.get('time').textContent,'2026-11-29T08:00:00+08:00');
  assert.equal(f.nodes.get('size').textContent,'2 KB'); assert.equal(f.nodes.get('encryption').textContent,'已加密');
  assert.equal(f.nodes.get('confirm').disabled,false); assert.equal(f.requests.length,1,'reading must never delete automatically');
  assert.equal(f.completed(),0); assert.equal(f.refreshCount(),0); f.close();
});

test('native history displays unknown evidence and both pinned and baseline warnings without inventing values', async () => {
  for (const unknownTime of [{completion_unknown:true},{completed_at:'0001-01-01T00:00:00Z'}]) {
    const f = await readyHistory({...unknownTime,bytes_known:false,bytes:987654,encryption:'unknown',pinned:true,baseline:true});
    assert.equal(f.nodes.get('time').textContent,'时间未知'); assert.equal(f.nodes.get('size').textContent,'未提供');
    assert.equal(f.nodes.get('encryption').textContent,'未提供');
    assert.equal(f.nodes.get('pinned').hidden,false); assert.equal(f.nodes.get('baseline').hidden,false);
    assert.match(f.html(),/已固定保留，确认后仍会删除/); assert.match(f.html(),/增量基线.*重新传输完整数据/);
    assert.equal(f.nodes.get('confirm').disabled,false,'warnings require confirmation, not a fabricated prohibition');
    assert.equal(f.requests.length,1); f.close();
  }
  const known = await readyHistory({bytes_known:true,bytes:0,encryption:'unencrypted'});
  assert.equal(known.nodes.get('size').textContent,'0 B'); assert.equal(known.nodes.get('encryption').textContent,'未加密');
  assert.equal(known.nodes.get('freed-row').hidden,true,'unknown usage must not show a freed size');
  assert.equal(known.nodes.get('pinned').hidden,true); assert.equal(known.nodes.get('baseline').hidden,true); known.close();
});

test('native history admission requires an actual point and explicit backend canDelete true', () => {
  for (const overrides of [{native:null},{native:{source:{kind:'current'}}},{native:{source:{}}},{canDelete:false},{canDelete:undefined},{canDelete:1}]) {
    const f = nativeManagementFixture('history',overrides);
    assert.equal(f.requests.length,0); assert.equal(f.html(),''); assert.equal(f.closeCount(),0);
  }
});

test('native history sends exact DELETE only after a fresh read and manual confirmation, and locks dismissal while writing', async () => {
  const f = await readyHistory({revision:23});
  const pending = f.submit(); await tick();
  assert.equal(f.requests.length,2); const request = f.requests[1];
  assert.equal(request.url,`devices/${f.A}/history-points/${f.backup.id}`); assert.equal(request.method,'DELETE');
  assert.deepEqual({...request.body},{revision:23,confirm:f.backup.id});
  assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('cancel').disabled,true);
  assert.equal(f.nodes.get('refresh').disabled,true); assert.equal(f.overlay.dataset.dismissible,'false');
  assert.equal(f.nodes.get('confirm').textContent,'正在删除…'); assert.equal(f.completed(),0);
  await f.submit(); await f.reload(); f.escape(); f.backdrop();
  assert.equal(f.requests.length,2); assert.equal(f.root.isConnected,true); assert.equal(f.closeCount(),0);
  f.reply(1); await pending;
  assert.equal(f.completed(),1); assert.equal(f.refreshCount(),0); assert.equal(f.closeCount(),1);
  assert.equal(f.requests[0].options.signal.aborted,true); assert.ok(f.observers.every(o=>!o.connected));
  await f.submit(); assert.equal(f.requests.length,2); assert.equal(f.completed(),1);
});

for (const [label, fields, hint] of [
  ['409 conflict',{status:409,code:'revision_changed'},/状态已变化.*刷新并重新确认/],
  ['network failure',{},/未收到删除确认.*刷新核实结果.*不要直接重复删除/]
]) test(`native history ${label} requires a new GET and revision followed by another human confirmation`, async () => {
  const f = await readyHistory(), pending = f.submit();
  f.requests[1].reject(Object.assign(new Error('<server>not confirmed'),fields)); await pending; await tick();
  assert.equal(f.completed(),0); assert.equal(f.refreshCount(),0); assert.equal(f.root.isConnected,true);
  assert.match(f.nodes.get('status').textContent,hint); assert.equal(f.nodes.get('error').textContent,'<server>not confirmed');
  assert.equal('innerHTML' in f.nodes.get('error'),false); assert.equal(f.nodes.get('error').hidden,false);
  assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('cancel').disabled,false);
  assert.equal(f.nodes.get('refresh').disabled,false); assert.equal(f.overlay.dataset.dismissible,'true');
  await f.submit(); await f.submit(); assert.equal(f.requests.length,2,'failed writes consume the old point/revision');
  const reload = f.reload(); assert.equal(f.requests.length,3); assert.equal(f.requests[2].method,'GET');
  assert.equal(f.requests[2].url,f.requests[0].url); assert.equal(f.nodes.get('details').hidden,true);
  await f.reload(); await f.submit(); assert.equal(f.requests.length,3);
  f.reply(2,historyPoint(f,{revision:8,pinned:true})); await reload; await tick();
  assert.equal(f.requests.length,3,'a refresh never replays the failed deletion');
  assert.equal(f.nodes.get('confirm').disabled,false); assert.equal(f.nodes.get('pinned').hidden,false);
  const retry = f.submit(); assert.equal(f.requests[3].method,'DELETE');
  assert.deepEqual({...f.requests[3].body},{revision:8,confirm:f.backup.id});
  f.reply(3); await retry; assert.equal(f.completed(),1); assert.equal(f.closeCount(),1);
});

for (const writing of [false,true]) test(`native history 404 during ${writing?'DELETE':'GET'} refreshes the main list without claiming this deletion succeeded`, async () => {
  const f = nativeManagementFixture('history'); let pending;
  if (writing) { f.reply(0,historyPoint(f)); await tick(); pending=f.submit(); }
  f.requests[writing?1:0].reject(Object.assign(new Error('point gone'),{status:404})); await pending; await tick();
  assert.equal(f.completed(),0); assert.equal(f.refreshCount(),1); assert.equal(f.closeCount(),0);
  assert.match(f.nodes.get('status').textContent,/已不存在.*刷新列表核实/);
  assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('refresh').disabled,false);
  await f.submit(); await tick(); assert.equal(f.requests.length,writing?2:1,'404 neither retries nor fabricates success'); f.close();
});

for (const [label, fields, identityError] of [
  ['ordinary 403',{status:403,code:'permission_denied'},false],
  ['unclassified 403',{status:403},false],
  ['401',{status:401},true],
  ['changed identity',{status:403,code:'account_identity_changed'},true]
]) for (const writing of [false,true]) test(`native history ${label} during ${writing?'DELETE':'GET'} ${identityError?'expires identity':'keeps the error and dialog'}`, async () => {
  const f = nativeManagementFixture('history'); let pending;
  if (writing) { f.reply(0,historyPoint(f)); await tick(); pending=f.submit(); }
  f.requests[writing?1:0].reject(Object.assign(new Error('<denied>'),fields)); await pending; await tick();
  assert.equal(f.authErrors(),identityError?1:0); assert.equal(f.root.isConnected,!identityError);
  assert.equal(f.completed(),0); assert.equal(f.refreshCount(),0);
  if (identityError) {
    assert.equal(f.requests[0].options.signal.aborted,true); assert.ok(f.observers.every(o=>!o.connected));
  } else {
    assert.equal(f.nodes.get('error').textContent,'<denied>'); assert.equal(f.nodes.get('error').hidden,false);
    assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.nodes.get('refresh').disabled,false);
    await f.submit(); assert.equal(f.requests.length,writing?2:1); f.close();
  }
});

for (const [label, invalidate] of [
  ['closed',f=>f.close()],['replaced',f=>f.replaceDialog()],['old identity',f=>f.setCurrent(false)]
]) for (const writing of [false,true]) test(`native history ${label} view isolates late ${writing?'DELETE':'GET'} success and errors`, async () => {
  for (const error of [null,new Error('offline'),Object.assign(new Error('gone'),{status:404}),Object.assign(new Error('expired'),{status:401}),Object.assign(new Error('identity changed'),{status:403,code:'account_identity_changed'})]) {
    const f = nativeManagementFixture('history'); let pending;
    if (writing) { f.reply(0,historyPoint(f)); await tick(); pending=f.submit(); }
    const replacement = invalidate(f), before = historyView(f,replacement);
    if (label !== 'old identity') {
      assert.equal(f.requests[0].options.signal.aborted,true); assert.ok(f.observers.every(o=>!o.connected));
    }
    if (error) f.requests[writing?1:0].reject(error); else f.reply(writing?1:0,writing?{}:historyPoint(f));
    await pending; await tick();
    assert.equal(historyView(f,replacement),before,`${label}: late callback touched a view`);
    assert.equal(f.completed(),0); assert.equal(f.refreshCount(),0); assert.equal(f.authErrors(),0);
    f.close();
  }
});

test('native history uses the real dismissal handlers to abort an idle read on Escape or backdrop', async () => {
  for (const dismiss of [f=>f.escape(),f=>f.backdrop()]) {
    const f=nativeManagementFixture('history'); dismiss(f);
    assert.equal(f.root.isConnected,false); assert.equal(f.requests[0].options.signal.aborted,true);
    const before=historyView(f); f.reply(0,historyPoint(f)); await tick(); assert.equal(historyView(f),before);
  }
});

test('native history read failure stays non-submittable until a manual successful refresh', async () => {
  const f=nativeManagementFixture('history'); f.requests[0].reject(new Error('read offline')); await tick();
  assert.match(f.nodes.get('status').textContent,/读取失败/); assert.equal(f.nodes.get('details').hidden,true);
  await f.submit(); assert.equal(f.requests.length,1);
  const pending=f.reload(); f.reply(1,historyPoint(f,{revision:42})); await pending;
  assert.equal(f.nodes.get('confirm').disabled,false); assert.equal(f.requests.length,2); assert.equal(f.completed(),0); f.close();
});

for (const [label, overrides, refreshes] of [
  ['store changed',{store_id:'3'.repeat(32)},1],['can_delete false',{can_delete:false},0],['in_use true',{in_use:true},0]
]) test(`native history ${label} blocks submission even when the stale list allowed it`, async () => {
  const f=await readyHistory(overrides);
  assert.equal(f.nodes.get('confirm').disabled,true); assert.equal(f.refreshCount(),refreshes);
  assert.match(f.nodes.get('status').textContent,refreshes?/来源已变化/:/正在使用或暂不允许删除/);
  if (refreshes) assert.equal(f.nodes.get('details').hidden,true);
  await f.submit(); await f.submit(); assert.equal(f.requests.length,1); assert.equal(f.completed(),0); f.close();
});

function nativeCapabilitiesFixture() {
  const nodes=new Map(), buttons=[];
  const $=selector=>{ if (!nodes.has(selector)) nodes.set(selector,{disabled:false,hidden:false,textContent:'',title:''}); return nodes.get(selector); };
  const context=vm.createContext({document:{querySelectorAll:selector=>selector==='[data-delete]'?buttons:[]},$,t:translate,ht:translate,icon:nativeHelpers.icon,active:nativeHelpers.active});
  loadNativeModule('settings-view.js',context);loadNativeModule('native-platform.js',context);
  const state={selected:'phone',devices:[{id:'phone'}],user:{id:'admin'},tasks:[],backups:[]};
  return {state,context,buttons,get:$,add(backup) { state.backups.push(backup); const button={dataset:{delete:backup.id}}; buttons.push(button); return button; }};
}

test('native capabilities allow only backend-approved historical points, never ordinary current directories', () => {
  const f=nativeCapabilitiesFixture();
  const allowed=f.add({id:'point',deviceId:'phone',canDelete:true,native:{source:{kind:'point'}}});
  const currentPoint=f.add({id:'current-point',deviceId:'phone',current:true,canDelete:true,native:{source:{kind:'point'}}});
  const blocked=[
    f.add({id:'current',deviceId:'phone',current:true,canDelete:true,native:{source:{kind:'current'}}}),
    f.add({id:'legacy',deviceId:'phone',canDelete:true}),
    ...[false,undefined,1].map((canDelete,i)=>f.add({id:'denied-'+i,deviceId:'phone',canDelete,native:{source:{kind:'point'}}}))
  ];
  f.buttons.push({dataset:{delete:'missing'}});
  const apply=()=>f.context.applyNativeCapabilities(f.state,{});
  apply(); assert.equal(allowed.disabled,false); assert.equal(currentPoint.disabled,false);
  assert.equal(allowed.title,''); for (const button of [...blocked,f.buttons.at(-1)]) assert.equal(button.disabled,true);
  for (const state of ['queued','running','waiting','archiving','cancelling']) {
    f.state.tasks=[{deviceId:'phone',state}]; apply(); assert.equal(allowed.disabled,true); assert.equal(currentPoint.disabled,true);
  }
  f.state.tasks=[{deviceId:'other',state:'running'},{deviceId:'phone',state:'succeeded'}]; apply(); assert.equal(allowed.disabled,false);
  f.state.user=null; apply(); assert.equal(allowed.disabled,true); assert.equal(currentPoint.disabled,true);
});

test('native capabilities hide unsupported rows and unknown features but retain supported busy actions', () => {
  const f=nativeCapabilitiesFixture(), restore={disabled:true,hidden:false}, recovery={disabled:false}, diagnostics={disabled:false}, note={hidden:false};
  const recoveryRow={hidden:false}; recovery.closest=()=>recoveryRow;
  const previous=f.context.document.querySelectorAll;
  f.context.document.querySelectorAll=selector=>({'[data-action="restore"]':[restore],'[data-action^="recovery-"]':[recovery],'[data-action="diagnostics-open"]':[diagnostics],'[data-native-unsupported]':[note]})[selector] || previous(selector);
  const transportRow={hidden:false}, encryptionRow={hidden:false};
  f.get('#schedule-transport').closest=()=>transportRow; f.get('#settings-encryption').closest=()=>encryptionRow;
  const backup=f.add({id:'point',deviceId:'phone',canDelete:false,native:{source:{kind:'point'}}});
  const unknown=f.add({id:'unknown',canDelete:true});
  f.state.devices[0].deviceOverviewAvailable=true;
  f.state.tasks=[{deviceId:'phone',state:'running'}];
  f.context.applyNativeCapabilities(f.state,{auth_enabled:false});
  for (const control of [restore,recoveryRow,diagnostics,note,transportRow,encryptionRow,unknown]) assert.equal(control.hidden,true);
  assert.equal(backup.hidden,false); assert.equal(backup.disabled,true,'busy historical delete stays visible');
  assert.equal(f.get('#live-files-entry').hidden,false); assert.equal(f.get('#open-live-files').disabled,false,'cached overview works while backup runs');
  assert.match(f.get('#open-live-files').innerHTML,/查看手机/); assert.equal(f.get('#current-user').textContent,''); assert.equal(f.get('#account-identity').hidden,true); assert.equal(f.get('#user-role').hidden,true); assert.equal(f.get('.tk-h5-account').title,'系统设置');
  f.state.status={restoreAvailable:true}; f.context.applyNativeCapabilities(f.state,{experimental_operations:true,auth_enabled:true});
  assert.equal(restore.hidden,false); assert.equal(restore.disabled,true,'capability does not override the busy admission decision'); assert.equal(encryptionRow.hidden,false);
  assert.equal(f.get('#dev-logout').hidden,false); assert.equal(f.get('#user-role').hidden,false); assert.equal(f.get('#account-identity').hidden,false); assert.equal(f.get('.tk-h5-account').title,'当前 OS 用户与管理');
  delete f.state.devices[0].deviceOverviewAvailable; f.context.applyNativeCapabilities(f.state,{}); assert.equal(f.get('#live-files-entry').hidden,true);
});

test('native logout is visible only for a present user with login protection enabled', () => {
  const f=nativeCapabilitiesFixture();
  const apply=session=>{f.context.applyNativeCapabilities(f.state,session); return f.get('#dev-logout');};
  assert.equal(apply({auth_enabled:true}).hidden,false);
  assert.equal(f.get('#dev-logout').textContent,'退出登录');
  for (const auth_enabled of [false,undefined,null,0,1,'true','false']) assert.equal(apply({auth_enabled}).hidden,true);
  assert.equal(apply(null).hidden,true);
  f.state.user=null;
  assert.equal(apply({auth_enabled:true}).hidden,true);
});

function backupModelContext(extra = {}) {
  const context=vm.createContext({t:translate,ht:translate,esc:nativeHelpers.escapeHTML,icon:nativeHelpers.icon,
    bytes:nativeHelpers.bytes,date:nativeHelpers.date,formatBytes:nativeHelpers.bytes,formatDate:nativeHelpers.date,active:nativeHelpers.active,...extra});
  loadNativeModule('backup-model.js',context); return context;
}

test('backupView never fabricates current from the first native history point and respects only explicit available current', () => {
  const c=backupModelContext(), point=(id,extra={})=>({id,deviceId:'phone',createdAt:'2026-11-29',status:'available',native:{source:{kind:'point'}},...extra});
  const recent=point('newer',{createdAt:'2026-11-30'}), older=point('older');
  for (const settings of [undefined,{backupPolicy:'history'},{backupPolicy:'latest'}]) {
    const items=[older,recent], view=c.backupView(items,'phone',settings);
    assert.equal(view.current,undefined); assert.deepEqual(Array.from(view.visible,b=>b.id),['newer','older']);
    assert.deepEqual(items,[older,recent],'sorting does not mutate the API list');
    assert.equal(c.backupView([recent,{...older,current:true}],'phone',settings).current.id,'older');
  }
  for (const current of [false,undefined,1,'true']) assert.equal(c.backupView([{...recent,current}],'phone').current,undefined);
  for (const status of ['unavailable','deleting']) assert.equal(c.backupView([recent,{...older,current:true,status}],'phone').current,undefined);
  const directory=point('directory',{current:true,native:{source:{kind:'current'}}});
  assert.equal(c.backupView([recent,directory],'phone').current.id,'directory');
  assert.equal(c.backupView([recent,point('other',{deviceId:'other',current:true})],'phone').current,undefined);
  assert.equal(c.backupView([{id:'legacy',deviceId:'phone',createdAt:'2026-11-30'},recent],'phone').current,undefined,'mixed sources still require explicit current');
  assert.equal(c.backupView([{id:'legacy',deviceId:'phone',createdAt:'2026-11-30'}],'phone').current.id,'legacy','non-native fallback remains supported');
});

test('records of one backup run are listed as a single version', () => {
  const c=backupModelContext(), point=(id,createdAt,extra={})=>({id,deviceId:'phone',createdAt,status:'available',native:{source:{kind:'point'}},...extra});
  // The working copy reports whole seconds in the NAS time zone; its saved record keeps the precise instant.
  const working=point('latest:phone','2026-12-06T02:51:07+08:00',{current:true,native:{source:{kind:'current'}}});
  const saved=point('saved','2026-12-05T18:51:07.123456789Z',{check:{state:'passed'}});
  const first=point('first','2026-12-02T23:14:05Z',{check:{state:'passed'}}), reviewed=point('reviewed','2026-12-02T23:14:48Z',{check:{state:'passed',manifestComplete:true}});
  const items=[first,saved,reviewed,working], view=c.backupView(items,'phone',{backupPolicy:'latest'});
  assert.deepEqual(Array.from(view.visible,b=>b.id),['latest:phone','reviewed']);
  assert.equal(view.current.id,'latest:phone');
  assert.deepEqual(Array.from(c.sameBackupRecords(items,reviewed),b=>b.id).sort(),['first','reviewed']);
  assert.deepEqual(Array.from(c.backupView([first,{...reviewed,status:'unavailable'}],'phone').visible,b=>b.id),['first'],'a readable record represents the version');
  const later=point('later','2026-12-02T23:15:05Z');
  assert.deepEqual(Array.from(c.backupView([first,later],'phone').visible,b=>b.id),['later','first'],'different minutes stay separate versions');
  const unknown=[point('a',null),point('b',null)];
  assert.deepEqual(Array.from(c.backupView(unknown,'phone').visible,b=>b.id).sort(),['a','b'],'records without a time are never merged');
  assert.deepEqual(Array.from(c.sameBackupRecords(unknown,unknown[0]),b=>b.id),['a']);
  assert.deepEqual(Array.from(c.backupView([first,point('elsewhere','2026-12-02T23:14:05Z',{deviceId:'other'})],'phone').visible,b=>b.id),['first']);
});

test('Chinese storage summaries show only known nonnegative values, preserving zero and transfer caveats', () => {
  const c=backupModelContext(),bytes=nativeHelpers.bytes;
  assert.equal(c.storageSummary(null,bytes),'');
  for (const unknown of [undefined,null,-1,-1024,NaN,Infinity,0.5,'0','unknown']) {
    assert.equal(c.storageSummary({addedBytes:unknown,repositoryBytes:unknown},bytes),'');
    assert.equal(c.storageSummary({addedBytes:0,repositoryBytes:unknown},bytes),'本次仓库新增 0 B（不等于本次手机传输量）');
    assert.equal(c.storageSummary({addedBytes:unknown,repositoryBytes:0},bytes),'仓库文件合计 0 B（含保留历史；不等于本次手机传输量）');
  }
  assert.equal(c.storageSummary({},bytes),'');
  assert.equal(c.storageSummary({addedBytes:1024},bytes),'本次仓库新增 1 KB（不等于本次手机传输量）');
  assert.equal(c.storageSummary({repositoryBytes:2048},bytes),'仓库文件合计 2 KB（含保留历史；不等于本次手机传输量）');
  assert.equal(c.storageSummary({addedBytes:0,repositoryBytes:2048},bytes),'本次仓库新增 0 B · 仓库文件合计 2 KB（含保留历史；不等于本次手机传输量）');
  assert.equal(c.storageSummary({addedBytes:0,repositoryBytes:0},bytes),'本次仓库新增 0 B · 仓库文件合计 0 B（含保留历史；不等于本次手机传输量）');
});

test('native history dialogs show deduplicated usage only when the server reports it', async () => {
  const usage = {usage_known:true,allocated_bytes:8192,added_bytes:4096,exclusive_bytes:2048};
  const removal = await readyHistory(usage);
  assert.equal(removal.nodes.get('freed-row').hidden,false); assert.equal(removal.nodes.get('freed').textContent,'2 KB');
  assert.match(removal.html(),/删除后可释放/); removal.close();
  const detail = await readyNativeDetail(usage);
  assert.equal(detail.nodes.get('added-row').hidden,false); assert.equal(detail.nodes.get('freed-row').hidden,false);
  assert.equal(detail.nodes.get('added').textContent,'4 KB'); assert.equal(detail.nodes.get('freed').textContent,'2 KB');
  assert.match(detail.html(),/本版本新增占用/);
});

// Synthetic writes only: the retention number is saved directly, never previewed or tracked as a policy task.
function nativeHistoryPolicyFixture(result) {
  const writes=[], toasts=[], updates=[];
  const context=vm.createContext({t:key=>key,toast:m=>toasts.push(m),mutate:async(...args)=>{writes.push(args);return typeof result==='function'?result(...args):result;}});
  loadNativeFunction('settings-view.js','historyPolicySaveIsComplete',context);
  loadNativeFunction('native-platform.js','confirmNativeHistoryPolicy',context);
  return {context,writes,toasts,updates,save:(policy,isCurrent=()=>true)=>context.confirmNativeHistoryPolicy('A/B',policy,isCurrent,async()=>updates.push('settings'))};
}
test('classic history retention reports unconfirmed or stale saves without claiming success',async () => {
  const policy={enabled:true,count:2};
  for (const operation of [{state:'running',settings_saved:true,cleanup_state:'not_needed'},{state:'pending',settings_saved:false,cleanup_state:'pending'},{state:'succeeded',settings_saved:false,cleanup_state:'not_needed'}]) {
    const f=nativeHistoryPolicyFixture({policy,operation});
    await assert.rejects(f.save(policy),/保存结果未能确认/); assert.deepEqual(f.updates,[]); assert.deepEqual(f.toasts,[]);
  }
  for (const state of ['running','pending']) {
    const f=nativeHistoryPolicyFixture({policy,operation:{state,settings_saved:true,cleanup_state:'pending'}});
    assert.equal(await f.save(policy),true); assert.equal(f.updates.length,1); assert.equal(f.toasts.length,1);
  }
  const mismatch=nativeHistoryPolicyFixture({policy:{enabled:true,count:3},operation:{state:'succeeded',settings_saved:true,cleanup_state:'not_needed'}});
  await assert.rejects(mismatch.save(policy),/保存结果未能确认/); assert.deepEqual(mismatch.toasts,[]);
  const stale=nativeHistoryPolicyFixture({policy,operation:{state:'succeeded',settings_saved:true,cleanup_state:'not_needed'}});
  assert.equal(await stale.save(policy,()=>false),false); assert.equal(stale.writes.length,1); assert.deepEqual(stale.updates,[]); assert.deepEqual(stale.toasts,[]);
});
// Synthetic preview only: switching back to current-only explains the impact first and writes nothing by itself.
test('classic native settings never lock retention for a pending policy and no longer add a policy status row',() => {
  const source=nativeSource('native-platform.js'), start=source.indexOf('export function applyNativeCapabilities('), body=source.slice(start,source.indexOf('\n}\n',start));
  assert.match(body,/\$\('#' \+ id\)\.disabled = !settings\?\.native\?\.historyPolicyEditable;/);
  assert.doesNotMatch(body,/historyPolicyPending|native-policy-status/);
  const rows=source.slice(source.indexOf('function ensureNativeSettingsRows('),source.indexOf('\n}\n',source.indexOf('function ensureNativeSettingsRows(')));
  assert.doesNotMatch(rows,/native-policy-row|历史策略状态/);
});
