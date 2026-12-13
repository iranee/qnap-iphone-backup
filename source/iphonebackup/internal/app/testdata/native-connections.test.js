import test from 'node:test';
import assert from 'node:assert/strict';
import {wifiPresentation, canRetryWireless, nativePairingPresentation, canPairNative} from '../webui/js/connections.js';
import vm from 'node:vm';
import {escapeHTML, icon} from '../webui/js/ui.js';
import {t, ht} from '../webui/js/i18n.js';
import {isIdentityError} from '../webui/js/identity-error.js';
import {readFile} from 'node:fs/promises';
import {backupPhoneStatus, backupCancelWarning} from '../webui/js/backup-handoff.js';
import {backupPreparationNotice,CONNECTION_MODES,connectionModeValue,connectionModeLabel} from '../webui/js/settings-view.js';
import nativeCatalog from '../webui/js/catalog-native.js';
import {renderTaskDetails} from '../webui/js/task-view.js';
import {createPreviewCache, capturePreview, shrinkPreview, paintPreview} from '../webui/js/preview-cache.js';
import {createWheelPager} from '../webui/js/content-scroll.js';

test('native backup preparation distinguishes full transfer from history policy and hard-link sharing', () => {
  assert.match(backupPreparationNotice('full'),/是否保存为历史版本取决于/);
  assert.match(backupPreparationNotice('incremental'),/没有可用基线/);
  for (const mode of ['full','incremental']) {
    const text = backupPreparationNotice(mode);
    assert.match(text,/直接更新目录/); assert.match(text,/硬链接与上一版本共用一份/); assert.match(text,/不支持硬链接时改为复制/);
    assert.doesNotMatch(text,/完成后直接保存为历史版本|不额外建立整份副本|其数据不受影响/);
  }
});

test('native backup failures, cancellations and unknown modes warn about current directory integrity', () => {
  for (const state of ['failed','cancelled','interrupted','unknown']) {
    for (const storageMode of ['in_place',null,undefined]) {
      for (const code of ['backup_failed','device_locked','waiting_device']) {
        const html = renderTaskDetails({id:'synthetic',kind:'backup',state,storageMode,native:{},failure:{code,message:'synthetic failure'},logs:[]});
        assert.match(html,/该目录可能暂时无法还原/); assert.doesNotMatch(html,/其数据不受影响|成功备份不受影响/);
      }
    }
  }
  for (const transport of ['usb','network',null]) {
    const html = renderTaskDetails({kind:'backup',state:'failed',storageMode:'in_place',native:{},transport,failure:{code:'device_locked'}});
    assert.match(html,/请先解锁手机/);
    assert.match(html,transport === 'usb' ? /请保持 USB 连接/ : transport === 'network' ? /请保持手机与 NAS 在同一局域网/ : /请保持设备连接/);
  }
});

test('native current-directory risk does not leak into successful backups, history or local checks', () => {
  for (const change of [{state:'succeeded'}, {storageMode:'history'}, {kind:'verifybackup'}, {native:null}]) {
    const html = renderTaskDetails({kind:'backup',state:'failed',storageMode:'in_place',native:{},failure:{code:'backup_failed'},...change});
    assert.doesNotMatch(html,/该目录可能暂时无法还原/);
  }
});

test('native in-place cancellation never promises the current backup remains untouched', () => {
  const task = {kind:'backup',state:'running',native:{}};
  for (const storageMode of ['in_place',null,undefined]) {
    const text = backupCancelWarning({...task,storageMode});
    assert.match(text,/暂时无法还原/); assert.doesNotMatch(text,/不受影响/);
  }
  assert.match(backupCancelWarning({...task,storageMode:'history'}),/成功备份不受影响/);
});

test('task connection prompts use the recorded transport and never assume Wi-Fi', () => {
  const task = {kind:'backup',state:'running'};
  assert.match(backupPhoneStatus({...task,transport:'usb'}).title,/USB/);
  assert.match(backupPhoneStatus({...task,transport:'network'}).title,/Wi-Fi/);
  assert.equal(backupPhoneStatus(task).title,'请保持设备连接。');
  assert.doesNotMatch(backupPhoneStatus(task).title,/USB|Wi-Fi/);
});

test('pairing messages distinguish checking, actual trust requests, terminal results and offline history', () => {
  assert.match(nativePairingPresentation({pairingState:'checking'}).message,/正在检查/);
  assert.doesNotMatch(nativePairingPresentation({pairingState:'checking'}).message,/确认信任|配对正常/);
  assert.match(nativePairingPresentation({pairingState:'waiting_for_trust'}).message,/确认信任/);
  assert.equal(nativePairingPresentation({pairingState:'waiting_for_trust'}).busy,true);
  assert.match(nativePairingPresentation({pairingState:'paired',connected:true}).message,/配对正常/);
  assert.match(nativePairingPresentation({pairingState:'paired',connected:false}).message,/上次配对正常.*未连接/);
  assert.match(nativePairingPresentation({pairingState:'paired'},true).message,/正在检查/);
  assert.match(nativePairingPresentation({pairingState:'unexpected'}).message,/尚未确认/);
  for (const code of ['device_unavailable','connection_timeout','device_locked','trust_required','trust_denied','pairing_not_supported','pairing_required','connection_unavailable','pair_validation_failed','pair_failed','pair_timeout']) {
    const view = nativePairingPresentation({pairingState:'failed',pairingErrorCode:code,trustMessage:'should not replace translated code'});
    assert.match(view.message,/配对失败/); assert.equal(view.busy,false); assert.doesNotMatch(view.message,/should not/);
  }
  assert.match(nativePairingPresentation({pairingState:'failed',pairingErrorCode:'future',trustMessage:'new error'}).message,/new error/);
});

test('native pairing is blocked when checking, waiting for trust, offline, busy or already paired', () => {
  const d = {connected:true,connection:'usb',paired:false,pairingState:'failed'};
  const s = {usb:{available:true}};
  assert.equal(canPairNative(d,s),true);
  for (const change of [{connected:false},{paired:true},{connection:'network'},{pairingState:'checking'},{pairingState:'waiting_for_trust'}]) assert.equal(canPairNative({...d,...change},s),false);
  assert.equal(canPairNative(d,s,true),false);
  assert.equal(canPairNative(d,{usb:{available:false}}),false);
  assert.equal(canPairNative(null,s),false);
});

const deferred = () => { let resolve,reject; const promise = new Promise((a,b)=>{resolve=a;reject=b;}); return {promise,resolve,reject}; };

const historyPlatformSource = await readFile(new URL('../webui/js/native-platform.js',import.meta.url),'utf8');
// Production classic controller and native form over inert DOM and fake APIs.
test('connection mode additions provide one English translation for every new Chinese key',()=>{
  const keys=['设备连接策略','更改连接方式','仅 USB','连接方式待确认','只影响这台设备的连接，不改备份计划和保存位置。','仅 USB 不使用 Wi-Fi；仅 Wi-Fi 不使用 USB。设备离线时仍可改回自动或仅 USB。','仅 USB 模式下不使用 Wi-Fi。','连接方式无效，请重新读取设置。','连接方式已变化，请关闭窗口并重新读取设置。','连接方式保存后未能确认，请重新读取设置；不要重复提交。','设备连接方式已保存。'];
  for(const key of keys){assert.equal(nativeCatalog[key]?.length,1);assert.ok(nativeCatalog[key][0]);assert.notEqual(nativeCatalog[key][0],key);}
});

const historyDetailFunction = historyPlatformSource.slice(historyPlatformSource.indexOf('export function showNativeHistoryDetail('),historyPlatformSource.indexOf('export function nativeLogout(')).replace('export function','function');
class HistoryNode {
  constructor(tag = 'div') { this.tagName=tag; this.children=[]; this.style={}; this.dataset={}; this.attributes={}; this.listeners={}; this.hidden=false; this.disabled=false; this.value=''; this.isConnected=true; this.textContent=''; }
  set innerHTML(value) { if (this.className !== 'tk-media-placeholder' || ![icon('image'),icon('video')].includes(value)) throw new Error('Unsafe dynamic HTML write: ' + value); this.markup=value; }
  remove() { if (this.parentElement) this.parentElement.children=this.parentElement.children.filter(node=>node!==this); this.parentElement=null; }
  setAttribute(key,value) { this.attributes[key]=String(value); }
  removeAttribute(key) { delete this.attributes[key]; }
  getAttribute(key) { return this.attributes[key] ?? null; }
  append(...nodes) { for (const node of nodes) node.parentElement = this; this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children=[]; this.append(...nodes); this.textContent=''; }
  querySelectorAll(selector) { return this.children.flatMap(node => [...(selector === '[data-history-category]' && node.dataset.historyCategory || selector.startsWith('.') && node.className === selector.slice(1) ? [node] : []),...node.querySelectorAll(selector)]); }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  addEventListener(type,fn) { (this.listeners[type] ||= []).push(fn); }
  removeEventListener(type,fn) { this.listeners[type]=(this.listeners[type] || []).filter(item=>item!==fn); }
  blur() { this.blurred=true; }
  focus() { this.focused=true; }
  async fire(type) {
    const event={currentTarget:this,target:this,preventDefault(){this.prevented=true;}};
    for (const listener of this.listeners[type] || []) await listener(event);
    return event;
  }
}
const historyFlush = async () => { for (let i=0;i<5;i++) await new Promise(resolve=>setImmediate(resolve)); };
const historyText = node => [node.textContent,...node.children.map(historyText)].join(' ');
function historyUI(pointChanges = {}, source = 'point') {
  const id='c'.repeat(32), udid='a'.repeat(40), store='d'.repeat(32), revision='e'.repeat(64);
  const backup={id,deviceId:udid,deviceName:'<img src=x onerror=bad()>',native:{source:{kind:source,point_id:id,store_id:store}}};
  const point={id,udid,store_id:store,state:'normal',encryption:'unencrypted',revision:7,can_pin:true,can_check:true,can_export:true,in_use:false,pinned:false,baseline:false,completed_at:'2026-11-29T01:00:00Z',bytes_known:true,bytes:50,...pointChanges};
  const nodes=new Map(), root=new HistoryNode(), overlay=new HistoryNode(), close=new HistoryNode('button'), calls=[], auth=[], observers=[];
  const node = name => { if (!nodes.has(name)) nodes.set(name,new HistoryNode()); return nodes.get(name); };
  root.querySelector = selector => selector === '[data-action="close"]' ? close : node(selector.match(/^\[data-history-(.*)\]$/)[1]);
  const form=node('files-search'), category=new HistoryNode('select'), q=new HistoryNode('input'); category.value='all';
  category.options=['all','photos','videos','audio','documents','databases','app-data','other'].map(value=>Object.assign(new HistoryNode('option'),{value}));
  form.elements=Object.assign([category,q,node('files-clear'),node('files-submit')],{category,q});
  for (const option of category.options) { const button=new HistoryNode('button'); button.dataset.historyCategory=option.value; node('files-categories').append(button); }
  root.append(node('files-categories'));
  let opened=false, onClose, current=true, refreshes=0, html='', mediaOptions;
  const page = (extra = {}) => ({point_id:source === 'current' ? '' : id,udid,store_id:source === 'current' ? '' : store,revision,category:'all',q:'',offset:0,total:2,next_offset:1,
    categories:category.options.map(option=>({id:option.value,count:['all','photos'].includes(option.value) ? 2 : 0})),
    entries:[{file_id:'1'.repeat(40),domain:'<script>bad()</script>',relative_path:'Media/<img onerror=bad()>.jpg',flags:1,category:'photos',download_url:`/api/${source === 'current' ? 'backup-current' : 'backup-point/'+id}/file?udid=${udid}&file_id=${'1'.repeat(40)}&revision=${revision}`}],...extra});
  const context=vm.createContext({
    AbortController, URLSearchParams, createWheelPager, t, ht, esc:escapeHTML, icon, getLocale:()=> 'zh-CN', bytes:value=>String(value), date:value=>String(value), isIdentityError,
    nativeHistoryMediaKind:entry=>entry.category === 'photos' && /\.jpg$/i.test(entry.relative_path) ? 'image' : entry.category === 'videos' && /\.(mp4|mov)$/i.test(entry.relative_path) ? 'video' : '',
    createNativeHistoryMedia:(_root,options)=>{mediaOptions=options;return {refresh(){},reset(){}};},
    document:{createElement:tag=>new HistoryNode(tag)},
    $:selector=>selector === '#native-history-detail' ? root : selector === '#tk-overlay' ? overlay : new HistoryNode(),
    closeDialog:()=>{ if (opened) {root.isConnected=false;opened=false;onClose();} },
    dialog:(content,options)=>{html=content;onClose=options.onClose;opened=true;},
    MutationObserver:class { constructor(callback){this.callback=callback;observers.push(this);} observe(){} disconnect(){this.disconnected=true;} },
    api:async(path,options)=>{
      calls.push({path,options});
      if (path.endsWith('/check')) throw Object.assign(new Error('No check'),{status:410});
      if (path.includes('/files?')) {
        const params=new URLSearchParams(path.split('?')[1]), offset=Number(params.get('offset'));
        return page({...Object.fromEntries(params),offset,next_offset:offset + 1 < 2 ? offset + 1 : 0});
      }
      return {...point};
    },
    mutate:async(path,body,method,options)=>{calls.push({path,body,method,options});return {id:'f'.repeat(32),state:'ready',can_download:true,expires_at:new Date(Date.now()+60000).toISOString(),download_url:'/api/backup-export/'+'f'.repeat(32)+'/download'};},
    setTimeout:()=>{throw new Error('History file browsing must not poll');}
  });
  vm.runInContext(historyDetailFunction + '\n' + historyPlatformSource.slice(historyPlatformSource.indexOf('export function showNativeBackupIndex('),historyPlatformSource.indexOf('export function showNativeBackupRawIndex(')).replace('export function','function'),context);
  const controller=source === 'current' ? context.showNativeBackupIndex({id:udid,name:backup.deviceName,connected:false,encrypted:null,native:{}},()=>current,error=>auth.push(error)) : context.showNativeHistoryDetail(backup,()=>current,()=>{refreshes++;},error=>auth.push(error));
  return {context,controller,point,backup,node,root,form,q,category,page,calls,auth,observers,revision,store,udid,id,close:()=>context.closeDialog(),invalidate:()=>{current=false;},refreshes:()=>refreshes,html:()=>html,mediaError:error=>mediaOptions.onError(error)};
}

test('current backup opens the shared photo grid offline without history policy, guessed encryption or management calls', async () => {
  const f=historyUI({},'current'); await historyFlush();
  assert.equal(f.calls.length,1); assert.equal(f.calls[0].path,`devices/${f.udid}/current-backup/files?category=photos&q=&offset=0`);
  assert.equal(f.node('files-section').hidden,false); assert.equal(f.node('management').hidden,true); assert.equal(f.node('files-back').hidden,true);
  assert.equal(f.node('browse').hidden,true); assert.equal(f.node('pin').disabled,true); assert.equal(f.node('export').disabled,true);
  assert.match(f.html(),/<h2[^>]*>浏览备份<\/h2>/); assert.match(f.html(),/<details class="tk-history-help"><summary>浏览说明/); assert.match(f.html(),/无需开启历史保留/); assert.match(f.html(),/不是手机实时相册.*系统相簿/); assert.match(f.html(),/HEIC 照片在浏览器内转换预览，不修改原件/);
  assert.match(f.html(),/tk-photo-layout/); assert.match(f.html(),/只按类型浏览当前备份/); assert.match(f.html(),/&lt;img src=x/);
  const first=f.node('files-list').children[0]; assert.equal(first.className,'tk-photo-item'); await first.fire('click');
  const info=f.node('files-detail').children[1].children[1], link=info.children[3];
  assert.equal(info.children[1].textContent,'Media/<img onerror=bad()>.jpg'); assert.ok(link.getAttribute('href').startsWith('/api/backup-current/file?'));
  for (const control of ['pin','confirm-unpin','start-check','cancel-check','export','cancel-export','files-back']) await f.node(control).fire('click');
  assert.equal(f.calls.length,1); assert.equal(f.node('files-section').hidden,false); assert.equal((await f.node('download').fire('click')).prevented,true);
  f.controller.updateDevice({id:f.udid,encrypted:true}); assert.equal(f.calls.length,1,'phone encryption is not backup readability');
  f.close(); assert.equal((await link.fire('click')).prevented,true);
});

test('current backup shares server search, clear, category switching, revision paging and refresh', async () => {
  const f=historyUI({},'current'); await historyFlush();
  f.q.value='照片 & <tag>'; await f.q.fire('input'); await f.form.fire('submit'); await historyFlush();
  assert.equal(f.q.blurred,true); let params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.deepEqual(Object.fromEntries(params),{category:'photos',q:'照片 & <tag>',offset:'0'});
  await f.node('files-next').fire('click'); await historyFlush(); params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.equal(params.get('offset'),'1'); assert.equal(params.get('revision'),f.revision); assert.equal(f.node('files-next').disabled,true);
  await f.node('files-prev').fire('click'); await historyFlush(); assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).get('revision'),f.revision);
  await f.node('files-categories').children.find(button=>button.dataset.historyCategory === 'videos').fire('click'); await historyFlush();
  params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]); assert.equal(params.get('category'),'videos'); assert.equal(params.has('revision'),false); assert.equal(params.get('offset'),'0');
  await f.node('files-clear').fire('click'); await historyFlush(); assert.equal(f.q.value,'');
  await f.node('refresh').fire('click'); await historyFlush(); assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).has('revision'),false);
  assert.ok(f.calls.every(call=>call.path.startsWith(`devices/${f.udid}/current-backup/files?`) && !call.method)); f.close();
});

for (const source of ['current','point']) for (const action of ['search','next','refresh']) test(`${source} ${action} preserves visible results while the async request is pending`, async () => {
  const f=historyUI({},source); await historyFlush(); const gate=deferred();
  const tile=f.node('files-list').children[0], caption=f.node('files-page').textContent;
  f.context.api=async(path,options)=>{f.calls.push({path,options});return gate.promise;};
  f.q.value='new';
  const pending=action==='search'?f.form.fire('submit'):f.node('files-'+(action==='next'?'next':'refresh')).fire('click');
  assert.equal(f.node('files-list').children[0],tile); assert.equal(f.node('files-page').textContent,caption);
  assert.equal(f.node('files-list').inert,true); assert.equal(f.node('files-list').getAttribute('aria-busy'),'true');
  assert.equal(f.node('files-submit').disabled,true); await tile.fire('click'); assert.equal(f.node('files-detail').children.length,0);
  const count=f.calls.length; await f.form.fire('submit'); assert.equal(f.calls.length,count);
  gate.resolve(f.page({entries:[{...f.page().entries[0],relative_path:'Media/new.jpg'}]})); await pending; await historyFlush();
  assert.notEqual(f.node('files-list').children[0],tile); assert.match(historyText(f.node('files-list')),/new.jpg/);
  assert.equal(f.node('files-list').inert,false); assert.equal(f.node('files-status').textContent,''); f.close();
});

test('current backup displays real encrypted, busy, missing and unreadable states and can retry without history', async () => {
  for (const [status,code,hint] of [[409,'api.backup_index_encrypted',/加密.*未知/],[409,'api.busy',/备份正忙/],[423,'locked',/备份正忙/],[404,'api.not_found',/没有可读取的备份/],[503,'api.history_unavailable',/文件读取失败/],[403,'permission_denied',/文件读取失败/]]) {
    const f=historyUI({},'current'); await historyFlush();
    f.context.api=async()=>{throw Object.assign(new Error('<actual server error>'),{status,code});};
    await f.node('refresh').fire('click'); await historyFlush();
    assert.match(f.node('files-status').textContent,hint); assert.equal(f.node('files-error').textContent,'<actual server error>'); assert.equal(f.node('files-error').hidden,false);
    assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-refresh').disabled,false); assert.equal(f.auth.length,0);
    f.context.api=async()=>f.page({total:0,next_offset:0,entries:[]}); await f.node('files-refresh').fire('click'); await historyFlush();
    assert.match(historyText(f.node('files-list')),/当前备份中没有此类型/); assert.equal(f.node('files-error').hidden,true);
    f.q.value='not found'; await f.form.fire('submit'); await historyFlush(); assert.match(historyText(f.node('files-list')),/没有匹配的文件/); f.close();
  }
});

test('current revision and media conflicts invalidate old downloads until an explicit refresh', async () => {
  for (const media of [false,true]) {
    const f=historyUI({},'current'); await historyFlush(); await f.node('files-list').children[0].fire('click');
    const link=f.node('files-detail').children[1].children[1].children[3], error=Object.assign(new Error('changed'),{status:409,code:'api.history_conflict'});
    if (media) f.mediaError(error);
    else { f.context.api=async()=>{throw error;}; await f.node('files-next').fire('click'); await historyFlush(); }
    assert.equal((await link.fire('click')).prevented,true); assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-detail').children.length,0); assert.equal(f.q.disabled,true); assert.match(f.node('files-status').textContent,/请刷新/);
    f.context.api=async(path,options)=>{f.calls.push({path,options});return f.page({revision:'f'.repeat(64)});};
    await f.form.fire('submit'); assert.equal(f.q.disabled,true);
    await f.node('files-refresh').fire('click'); await historyFlush(); assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).has('revision'),false); assert.equal(f.q.disabled,false); f.close();
  }
});

test('current device source and backup-write notifications abort stale reads without mixing index and file revisions', async () => {
  const f=historyUI({},'current'); await historyFlush(); const gate=deferred();
  f.context.api=async(path,options)=>{f.calls.push({path,options});return gate.promise;};
  await f.node('files-next').fire('click'); const old=f.calls.at(-1);
  f.controller.updateDevice({id:f.udid,backingUp:true,native:{backup_index:{source_key:'new-folder',revision:'index-r2'}}});
  assert.equal(old.options.signal.aborted,true); assert.equal(f.node('files-list').children.length,0); assert.match(f.node('files-status').textContent,/备份正忙/);
  gate.resolve(f.page()); await historyFlush(); assert.equal(f.node('files-list').children.length,0);
  f.controller.updateDevice({id:f.udid,native:{backup_index:{source_key:'new-folder',revision:'index-r3'}}}); assert.match(f.node('files-status').textContent,/请刷新/);
  f.context.api=async(path,options)=>{f.calls.push({path,options});return f.page();};
  await f.node('files-refresh').fire('click'); await historyFlush(); assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).has('revision'),false); f.close();
});

test('current gallery aborts on close, destroy, replacement, device and identity changes; late failures cannot expire a new view', async () => {
  for (const invalidate of [f=>f.close(), f=>f.controller.destroy(), f=>{f.root.isConnected=false;f.observers[0].callback();}, f=>f.controller.updateDevice({id:'b'.repeat(40)}), f=>{f.invalidate();f.controller.updateDevice({id:f.udid});}]) {
    const f=historyUI({},'current'); await historyFlush(); const gate=deferred();
    f.context.api=async(path,options)=>{f.calls.push({path,options});return gate.promise;};
    const pending=f.node('refresh').fire('click'), request=f.calls.at(-1), count=f.calls.length;
    assert.equal(f.q.disabled,true); await f.form.fire('submit'); await f.node('files-refresh').fire('click'); assert.equal(f.calls.length,count);
    invalidate(f); assert.equal(request.options.signal.aborted,true);
    const status=f.node('files-status').textContent; gate.reject(Object.assign(new Error('late identity failure'),{status:401})); await pending; await historyFlush();
    assert.equal(f.auth.length,0); assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-status').textContent,status); f.close();
  }
  for (const media of [false,true]) for (const fields of [{status:401},{status:403,code:'account_identity_changed'}]) {
    const f=historyUI({},'current'); await historyFlush(); const error=Object.assign(new Error('expired'),fields);
    if (media) f.mediaError(error); else { f.context.api=async()=>{throw error;}; await f.node('refresh').fire('click'); await historyFlush(); }
    assert.equal(f.auth.length,1); assert.equal(f.auth[0],error); assert.equal(f.node('files-list').children.length,0); f.close();
  }
});

test('unknown sources never open a history or current gallery and current replies cannot impersonate a point', async () => {
  for (const source of ['unknown','',null,undefined]) {
    const f=historyUI({},source === undefined ? 'missing' : source); await historyFlush();
    assert.equal(f.controller,undefined); assert.equal(f.calls.length,0); assert.equal(f.html(),'');
    assert.equal(f.context.showNativeBackupGallery({native:{source:{kind:source}}},()=>true,()=>{},()=>{}),undefined);
    assert.equal(f.calls.length,0);
  }
  for (const fields of [{point_id:'c'.repeat(32)},{store_id:'d'.repeat(32)},{udid:'other-device'}]) {
    const f=historyUI({},'current'); await historyFlush(); f.context.api=async()=>f.page(fields); await f.node('refresh').fire('click'); await historyFlush();
    assert.match(f.node('files-error').textContent,/来源已变化/); assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-refresh').disabled,true); f.close();
  }
});

test('current gallery advanced raw-index handoff keeps the app controller facade compatible', async () => {
  const f=historyUI({},'current'); await historyFlush(); const calls=[];
  f.context.showNativeBackupRawIndex=(device,isCurrent,onAuth)=>{f.context.closeDialog();calls.push({device,isCurrent,onAuth});return {destroy:()=>calls.push('destroy'),updateDevice:next=>calls.push(next)};};
  await f.node('raw-index').fire('click'); assert.equal(calls[0].device.id,f.udid); assert.equal(f.root.isConnected,false);
  const next={id:f.udid}; f.controller.updateDevice(next); f.controller.destroy(); assert.equal(calls[1],next); assert.equal(calls[2],'destroy');
});

for (const kind of ['current','point']) test(`${kind} gallery keeps one browsing toolbar and preserves media back navigation`, async () => {
  const f=historyUI({},kind); await historyFlush();
  assert.equal(f.node('pagination').hidden,false); assert.equal(f.node('refresh').hidden,true);
  assert.equal(f.node('files-status').textContent,''); assert.equal(f.node('status').textContent,'');
  assert.equal([...f.html().matchAll(/data-history-files-refresh\b/g)].length,1);
  const footer=f.html().slice(f.html().indexOf('<footer class="tk-history-foot">'));
  const body=f.html().slice(0,f.html().indexOf('<footer class="tk-history-foot">'));
  assert.match(footer,/tk-history-feedback/); assert.match(footer,/tk-history-foot-controls/);
  for (const name of ['status','files-status','files-error','error']) {
    assert.match(footer,new RegExp('data-history-'+name+'\\b'));
    assert.doesNotMatch(body,new RegExp('data-history-'+name+'\\b'));
  }
  await f.node('files-list').children[0].fire('click');
  assert.equal(f.node('pagination').hidden,true);
  await f.node('files-detail').children[0].fire('click');
  assert.equal(f.node('pagination').hidden,false);
  assert.equal(f.node('files-back').hidden,kind==='current');
  if (kind==='point') {
    await f.node('files-back').fire('click');
    assert.equal(f.node('pagination').hidden,true); assert.equal(f.node('refresh').hidden,false);
  }
  f.close();
});

for (const outcome of ['frame','cancel','invalid','seek-failed']) test(`video thumbnails wait for a decoded seek without autoplay: ${outcome}`, async () => {
  const {createWorkQueue}=await import('../webui/js/content-requests.js');
  const source=historyPlatformSource.slice(historyPlatformSource.indexOf('export function createNativeHistoryMedia('),historyPlatformSource.indexOf('export function showNativeHistoryDetail(')).replace('export function','function');
  const node=Object.assign(new HistoryNode('CANVAS'),{dataset:{historyMedia:'/validated-video',historyKind:'video'}}), parent=new HistoryNode(), errors=[], frames=[], scrollRoot={};
  parent.append(node); node.getContext=()=>({drawImage:(...args)=>frames.push(args)});
  let watcher, loads=0, pauses=0;
  const video=Object.assign(new HistoryNode('VIDEO'),{readyState:1,duration:5,videoWidth:1280,videoHeight:720,seeking:false,load(){loads++;},pause(){pauses++;},play(){throw new Error('Thumbnail must not autoplay');}});
  if (outcome==='seek-failed') Object.defineProperty(video,'currentTime',{set(){throw new Error('Synthetic seek failure');}});
  const context=vm.createContext({AbortController,DOMException,setTimeout,clearTimeout,createWorkQueue,createPreviewCache,capturePreview,shrinkPreview,paintPreview,t,icon,
    document:{createElement:tag=>tag==='video'?video:new HistoryNode(tag)},readNativeHistoryMedia:async()=>'/validated-video',
    IntersectionObserver:class{constructor(fn,options){this.fn=fn;this.options=options;watcher=this;}observe(){}disconnect(){}}
  });
  vm.runInContext(source,context);
  const media=context.createNativeHistoryMedia({closest:selector=>selector==='.tk-history-body'?scrollRoot:null,querySelectorAll:()=>[node]},{valid:()=>true,onError:error=>errors.push(error)});
  media.refresh(); assert.equal(watcher.options.root,scrollRoot);
  assert.equal(parent.querySelector('.tk-media-placeholder').markup,icon('video'));
  watcher.fn([{target:node,isIntersecting:true}]); await historyFlush();
  assert.equal(loads,1); assert.equal(video.muted,true); assert.equal(video.playsInline,true); assert.equal(video.autoplay,undefined);
  video.onloadedmetadata(); await historyFlush();
  if (outcome==='seek-failed') {
    assert.equal(errors.length,1); assert.equal(node.hidden,true); assert.equal(frames.length,0);
  } else if (outcome==='cancel') {
    media.reset(); await historyFlush();
    assert.equal(frames.length,0); assert.equal(errors.length,0); assert.equal(video.onloadeddata,null);
  } else {
    assert.equal(video.currentTime,0.1); video.onloadeddata(); await historyFlush(); assert.equal(frames.length,0);
    video.readyState=2; video.seeking=true; video.onloadeddata(); await historyFlush(); assert.equal(frames.length,0);
    video.seeking=false; if (outcome==='invalid') video.videoWidth=0;
    video.onseeked(); await historyFlush();
    assert.equal(frames.length,outcome==='frame'?1:0); assert.equal(errors.length,outcome==='frame'?0:1);
    if (outcome==='frame') {assert.equal(node.width,240);assert.equal(node.height,135);assert.equal(node.dataset.historyState,'ready');}
    else assert.equal(node.hidden,true);
  }
  assert.ok(pauses>0); assert.equal(video.onseeked,null); media.reset();
});

test('native history media is viewport-only, bounded to two requests, abortable and releases object URLs', async () => {
  const {createWorkQueue}=await import('../webui/js/content-requests.js');
  const source=historyPlatformSource.slice(historyPlatformSource.indexOf('export function createNativeHistoryMedia('),historyPlatformSource.indexOf('export function showNativeHistoryDetail(')).replace('export function','function');
  const nodes=Array.from({length:8},()=>Object.assign(new HistoryNode('IMG'),{dataset:{historyMedia:'/validated',historyKind:'image'}})), requests=[], revoked=[], errors=[];
  for (const node of nodes) { const parent=new HistoryNode(); parent.append(node); }
  let watcher, valid=true, urls=0;
  const context=vm.createContext({AbortController,DOMException,setTimeout,clearTimeout,createWorkQueue,createPreviewCache,capturePreview,shrinkPreview,paintPreview,t,icon,
    URL:{createObjectURL:()=> 'blob:synthetic-'+(++urls),revokeObjectURL:url=>revoked.push(url)},
    document:{createElement:tag=>new HistoryNode(tag)},
    IntersectionObserver:class{constructor(fn,options){this.fn=fn;this.options=options;this.observed=[];watcher=this;}observe(n){this.observed.push(n);}disconnect(){this.disconnected=true;}},
    readNativeHistoryMedia:(url,options)=>{const gate=deferred(); requests.push({...gate,url,options});return gate.promise;}
  });
  vm.runInContext(source,context);
  const media=context.createNativeHistoryMedia({closest:()=>null,querySelectorAll:()=>nodes},{valid:()=>valid,onError:error=>errors.push(error)});
  media.refresh(); assert.equal(requests.length,0); assert.equal(watcher.options.rootMargin,'0px'); assert.equal(watcher.observed.length,8);
  watcher.fn(nodes.map(target=>({target,isIntersecting:true}))); await historyFlush(); assert.equal(requests.length,2);
  requests[0].resolve(new Blob(['image'])); await historyFlush(); assert.equal(requests.length,3); assert.equal(nodes[0].src,'blob:synthetic-1');
  assert.equal(nodes[0].dataset.historyState,'loading'); assert.equal(nodes[0].parentElement.querySelector('.tk-media-placeholder').markup,icon('image'));
  nodes[0].onload(); assert.equal(nodes[0].dataset.historyState,'ready');
  media.refresh(); assert.equal(nodes[0].parentElement.querySelectorAll('.tk-media-placeholder').length,1);
  watcher.fn([{target:nodes[0],isIntersecting:false},{target:nodes[1],isIntersecting:false}]);
  assert.deepEqual(revoked,['blob:synthetic-1']); assert.equal(requests[1].options.signal.aborted,true);
  assert.equal(nodes[0].dataset.historyState,'idle'); assert.equal(nodes[0].onload,null);
  media.reset(); valid=false; assert.equal(requests[2].options.signal.aborted,true); assert.equal(watcher.disconnected,true);
  requests[1].resolve(new Blob(['old'])); requests[2].reject(Object.assign(new Error('late conflict'),{status:409})); await historyFlush();
  assert.equal(urls,1); assert.equal(errors.length,0); assert.equal(requests.length,3,'no old queued requests survive reset');
});

test('ready photo thumbnails survive scrolling and view reset without rereading the source', async () => {
  const {createWorkQueue}=await import('../webui/js/content-requests.js');
  const source=historyPlatformSource.slice(historyPlatformSource.indexOf('export function createNativeHistoryMedia('),historyPlatformSource.indexOf('export function showNativeHistoryDetail(')).replace('export function','function');
  const node=Object.assign(new HistoryNode('IMG'),{dataset:{historyMedia:'/validated',historyKind:'image',historyThumbnail:'true'}}),parent=new HistoryNode(),revoked=[];
  parent.append(node);let watcher,reads=0,urls=0;
  const context=vm.createContext({AbortController,DOMException,setTimeout,clearTimeout,createWorkQueue,createPreviewCache,capturePreview,shrinkPreview:async()=>new Blob(['thumbnail'],{type:'image/jpeg'}),paintPreview,t,icon,
    URL:{createObjectURL:()=> 'blob:'+ ++urls,revokeObjectURL:url=>revoked.push(url)},document:{createElement:tag=>new HistoryNode(tag)},
    IntersectionObserver:class{constructor(fn){watcher={fn};}observe(){}disconnect(){}},
    readNativeHistoryMedia:async()=>{reads++;return new Blob(['jpeg'],{type:'image/jpeg'});}
  });
  vm.runInContext(source,context);
  const media=context.createNativeHistoryMedia({closest:()=>null,querySelectorAll:()=>[node]},{valid:()=>true,onError:error=>{throw error;}});
  media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();node.onload();
  watcher.fn([{target:node,isIntersecting:false}]);assert.equal(node.dataset.historyState,'ready');assert.equal(revoked.length,0);
  watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,1);assert.equal(urls,1);
  media.reset();media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,1);assert.equal(urls,2);
  node.onload();media.pause();assert.equal(node.dataset.historyState,'ready');media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,1);
  media.reset(true);media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,2);media.reset(true);
});

test('failed thumbnail conversion displays the original without caching or uploading it', async () => {
  const {createWorkQueue}=await import('../webui/js/content-requests.js');
  const source=historyPlatformSource.slice(historyPlatformSource.indexOf('export function createNativeHistoryMedia('),historyPlatformSource.indexOf('export function showNativeHistoryDetail(')).replace('export function','function');
  const node=Object.assign(new HistoryNode('IMG'),{dataset:{historyMedia:'/validated',historyKind:'image',historyThumbnail:'true'}}),parent=new HistoryNode();parent.append(node);
  let watcher,reads=0,saves=0,displayed;
  const original=new Blob(['small-file-large-dimensions'],{type:'image/jpeg'});
  const context=vm.createContext({AbortController,DOMException,setTimeout,clearTimeout,createWorkQueue,capturePreview,paintPreview,t,icon,
    createPreviewCache:()=>({read:async()=>null,save:async()=>{saves++;},clear(){}}),shrinkPreview:async()=>{throw new Error('decode failed');},
    URL:{createObjectURL:blob=>{displayed=blob;return 'blob:original';},revokeObjectURL(){}},document:{createElement:tag=>new HistoryNode(tag)},
    IntersectionObserver:class{constructor(fn){watcher={fn};}observe(){}disconnect(){}},readNativeHistoryMedia:async()=>{reads++;return original;}
  });
  vm.runInContext(source,context);const media=context.createNativeHistoryMedia({closest:()=>null,querySelectorAll:()=>[node]},{valid:()=>true,onError:error=>{throw error;}});
  media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();node.onload();assert.equal(displayed,original);assert.equal(saves,0);
  media.reset();media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,2);assert.equal(saves,0);media.reset(true);
});

test('video thumbnail cache restores the frame without reopening a video decoder', async () => {
  const {createWorkQueue}=await import('../webui/js/content-requests.js');
  const source=historyPlatformSource.slice(historyPlatformSource.indexOf('export function createNativeHistoryMedia('),historyPlatformSource.indexOf('export function showNativeHistoryDetail(')).replace('export function','function');
  const node=Object.assign(new HistoryNode('CANVAS'),{dataset:{historyMedia:'/validated-video',historyKind:'video'}}),parent=new HistoryNode();parent.append(node);node.getContext=()=>({drawImage(){}});
  const video=Object.assign(new HistoryNode('VIDEO'),{readyState:2,duration:1,videoWidth:1280,videoHeight:720,seeking:false,load(){},pause(){}});
  let watcher,reads=0,restored=0;
  const context=vm.createContext({AbortController,DOMException,setTimeout,clearTimeout,createWorkQueue,createPreviewCache,shrinkPreview,t,icon,
    capturePreview:async()=>new Blob(['frame'],{type:'image/jpeg'}),paintPreview:async()=>{restored++;},
    document:{createElement:tag=>tag==='video'?video:new HistoryNode(tag)},IntersectionObserver:class{constructor(fn){watcher={fn};}observe(){}disconnect(){}},
    readNativeHistoryMedia:async()=>{reads++;return '/validated-video';}
  });
  vm.runInContext(source,context);const media=context.createNativeHistoryMedia({closest:()=>null,querySelectorAll:()=>[node]},{valid:()=>true,onError:error=>{throw error;}});
  media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();video.onloadeddata();await historyFlush();assert.equal(node.dataset.historyState,'ready');
  watcher.fn([{target:node,isIntersecting:false}]);watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,1);
  media.reset();media.refresh();watcher.fn([{target:node,isIntersecting:true}]);await historyFlush();assert.equal(reads,1);assert.equal(restored,1);assert.equal(node.dataset.historyState,'ready');media.reset(true);
});

for (const source of ['point','current']) test(`${source} categories use media grids and unsupported formats retain downloadable details`, async () => {
  const f=historyUI({},source); await historyFlush();
  f.context.api=async(path,options)=>{f.calls.push({path,options});return f.page({category:'videos',next_offset:0,total:1,entries:[{...f.page().entries[0],relative_path:'Media/movie.MOV',category:'videos',preview_url:'/validated-video'}]});};
  const videos=f.node('files-categories').children.find(button=>button.dataset.historyCategory==='videos');
  await videos.fire('click'); await historyFlush();
  assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).get('category'),'videos'); assert.equal(videos.getAttribute('aria-current'),'true');
  let tile=f.node('files-list').children[0]; assert.equal(tile.children[0].children[0].tagName,'canvas'); await tile.fire('click');
  const video=f.node('files-detail').children[1].children[0].children[0]; assert.equal(video.tagName,'video'); assert.equal(video.controls,true); assert.equal(video.preload,'none');
  f.context.api=async()=>f.page({category:'photos',entries:[{...f.page().entries[0],relative_path:'Media/original.HEIC',preview_url:null}]});
  await f.node('files-categories').children.find(button=>button.dataset.historyCategory==='photos').fire('click'); await historyFlush();
  tile=f.node('files-list').children[0]; assert.match(historyText(tile),/请下载原件/); await tile.fire('click');
  const info=f.node('files-detail').children[1].children[1]; assert.equal(info.children[3].getAttribute('download'),'');
  assert.equal(f.node('files-list').hidden,true); f.close();
});

test('history files expand in the existing dialog, safely render paths and retain the selected source while searching and paging', async () => {
  const f=historyUI(); await historyFlush();
  assert.equal(f.node('browse').hidden,true); assert.match(f.html(),/清单检查不等于完整校验/);
  assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).get('category'),'photos');
  assert.match(f.html(),/tk-photo-layout/); assert.match(f.html(),/<h2[^>]*>历史备份详情<\/h2>/); assert.match(f.html(),/这里只查看所选历史版本/);
  assert.match(f.html(),/<details[^>]*><summary>高级：原始文件清单/);
  assert.match(f.html(),/不解析短信、联系人或数据库内容，不读取手机，也不还原/);
  assert.doesNotMatch(f.html(),/<img src=x/); assert.match(f.html(),/&lt;img src=x/);
  await f.node('browse').fire('click'); await historyFlush();
  assert.equal(f.node('files-section').hidden,false); assert.equal(f.root.isConnected,true);
  const first=f.node('files-list').children[0];
  assert.equal(first.className,'tk-photo-item'); assert.equal(first.children[1].textContent,'<img onerror=bad()>.jpg');
  await first.fire('click');
  const detail=f.node('files-detail'), info=detail.children[1].children[1], link=info.children[3];
  assert.equal(info.children[1].textContent,'Media/<img onerror=bad()>.jpg');
  assert.equal(info.children[2].textContent,'<script>bad()</script>');
  assert.equal(link.getAttribute('download'),''); assert.ok(link.getAttribute('href').startsWith(`/api/backup-point/${f.id}/file?`));
  await detail.children[0].fire('click'); assert.equal(detail.hidden,true); assert.equal(first.focused,true);
  assert.doesNotMatch(historyText(f.node('files-list')),new RegExp('1'.repeat(40)+'|'+f.store));
  f.q.value='photo & 手机'; f.category.value='photos'; await f.q.fire('input');
  const before=f.calls.length; await f.form.fire('submit'); await historyFlush();
  assert.equal(f.q.blurred,true); assert.equal(f.calls.length,before+1);
  let params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.deepEqual(Object.fromEntries(params),{category:'photos',q:'photo & 手机',offset:'0'});
  assert.ok(f.calls.at(-1).path.startsWith(`devices/${f.udid}/history-points/${f.id}/files?`));
  await f.node('files-next').fire('click'); await historyFlush();
  params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.equal(params.get('offset'),'1'); assert.equal(params.get('revision'),f.revision); assert.equal(params.get('category'),'photos'); assert.equal(params.get('q'),'photo & 手机');
  assert.equal(f.node('files-next').disabled,true); assert.equal(f.node('files-prev').disabled,false);
  assert.match(f.category.options[0].textContent,/全部文件.*2/);
  await f.node('files-prev').fire('click'); await historyFlush();
  assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).get('offset'),'0');
  assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).get('revision'),f.revision);
  const callCount=f.calls.length; f.controller.updateDevice({id:f.udid});
  assert.equal(f.q.value,'photo & 手机'); assert.equal(f.category.value,'photos'); assert.equal(f.calls.length,callCount);
  await f.node('refresh').fire('click'); await historyFlush();
  assert.equal(f.q.value,'photo & 手机'); assert.equal(f.category.value,'photos');
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-clear').disabled,true);
  await f.node('files-refresh').fire('click'); await historyFlush();
  await f.node('files-clear').fire('click'); await historyFlush();
  params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.equal(f.q.value,''); assert.equal(params.get('q'),''); assert.equal(params.get('offset'),'0'); assert.equal(params.has('revision'),false);
  await f.node('files-back').fire('click'); assert.equal(f.node('files-section').hidden,true); assert.equal(f.root.isConnected,true);
  assert.equal((await link.fire('click')).prevented,true,'detached old download controls are inert');
  f.close();
});

test('changing history file category immediately resets paging and fingerprint without polling', async () => {
  const f=historyUI(); await historyFlush(); await f.node('browse').fire('click'); await historyFlush();
  await f.node('files-next').fire('click'); await historyFlush();
  f.category.value='documents'; const before=f.calls.length;
  await f.category.fire('change'); await historyFlush();
  const params=new URLSearchParams(f.calls.at(-1).path.split('?')[1]);
  assert.equal(f.calls.length,before+1); assert.equal(params.get('category'),'documents');
  assert.equal(params.get('offset'),'0'); assert.equal(params.has('revision'),false);
  assert.equal(f.node('files-prev').disabled,true); f.close();
});

test('history file loading suppresses repeated submission, closes with abort and ignores late responses', async () => {
  const f=historyUI(); await historyFlush(); await f.node('files-back').fire('click'); const gate=deferred();
  f.context.api=async(path,options)=>{f.calls.push({path,options});return gate.promise;};
  await f.node('browse').fire('click'); const call=f.calls.at(-1);
  assert.equal(f.q.disabled,true); assert.equal(f.node('files-submit').disabled,true); assert.equal(f.node('files-status').textContent,'正在读取历史备份文件…');
  const count=f.calls.length; await f.form.fire('submit'); await f.node('files-refresh').fire('click'); await f.node('browse').fire('click');
  assert.equal(f.calls.length,count); assert.equal(call.options.signal.aborted,false);
  f.close(); assert.equal(call.options.signal.aborted,true);
  const status=f.node('files-status').textContent; gate.resolve(f.page()); await historyFlush();
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-status').textContent,status); assert.equal(f.auth.length,0);
});

test('collapsing history file browsing aborts its request and an old completion cannot replace a new page', async () => {
  const f=historyUI(); await historyFlush(); await f.node('files-back').fire('click'); const old=deferred(), next=deferred(); let n=0;
  f.context.api=async(path,options)=>{f.calls.push({path,options});return n++ === 0 ? old.promise : next.promise;};
  await f.node('browse').fire('click'); const oldSignal=f.calls.at(-1).options.signal;
  await f.node('files-back').fire('click'); assert.equal(oldSignal.aborted,true); assert.equal(f.root.isConnected,true);
  await f.node('browse').fire('click'); assert.equal(f.q.disabled,true);
  old.resolve(f.page({entries:[{...f.page().entries[0],relative_path:'OLD'}]})); await historyFlush();
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.q.disabled,true);
  next.resolve(f.page({entries:[{...f.page().entries[0],relative_path:'NEW'}]})); await historyFlush();
  assert.match(historyText(f.node('files-list')),/NEW/); assert.doesNotMatch(historyText(f.node('files-list')),/OLD/); assert.equal(f.q.disabled,false);
  f.close();
});

test('history files clear stale downloads on errors and require a fresh fingerprint after conflict', async () => {
  const f=historyUI(); await historyFlush(); await f.node('browse').fire('click'); await historyFlush();
  await f.node('files-list').children[0].fire('click');
  const oldLink=f.node('files-detail').children[1].children[1].children[3];
  f.context.api=async(path,options)=>{f.calls.push({path,options});throw Object.assign(new Error('<img error>'),{status:409,code:'point_files_changed'});};
  await f.node('files-next').fire('click'); await historyFlush();
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-next').disabled,true); assert.equal(f.node('files-prev').disabled,true);
  assert.match(f.node('files-status').textContent,/请刷新/); assert.equal(f.node('files-error').textContent,'<img error>'); assert.equal(f.node('files-error').hidden,false);
  assert.equal((await oldLink.fire('click')).prevented,true); const count=f.calls.length; await f.form.fire('submit'); assert.equal(f.calls.length,count);
  f.context.api=async(path,options)=>{f.calls.push({path,options});return f.page({revision:'f'.repeat(64)});};
  await f.node('files-refresh').fire('click'); await historyFlush();
  assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).has('revision'),false); assert.equal(f.node('files-error').hidden,true);
  f.context.api=async()=>{throw Object.assign(new Error('unavailable'),{status:503});};
  await f.node('files-next').fire('click'); await historyFlush();
  assert.equal(f.node('files-list').children.length,0); assert.match(f.node('files-status').textContent,/失败/); assert.equal(f.node('files-refresh').disabled,false);
  f.context.api=async()=>f.page({total:0,next_offset:0,entries:[]});
  await f.node('files-refresh').fire('click'); await historyFlush();
  assert.match(historyText(f.node('files-list')),/没有匹配的文件/); assert.equal(f.node('files-next').disabled,true);
  f.close();
});

test('media conflicts clear all old links and identity errors close the current view only', async () => {
  const f=historyUI(); await historyFlush(); await f.node('files-list').children[0].fire('click');
  const link=f.node('files-detail').children[1].children[1].children[3];
  f.mediaError(Object.assign(new Error('changed'),{status:409}));
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('files-detail').children.length,0);
  assert.equal((await link.fire('click')).prevented,true); assert.equal(f.q.disabled,true); assert.match(f.node('files-status').textContent,/请刷新/);
  await f.node('files-refresh').fire('click'); await historyFlush(); assert.equal(new URLSearchParams(f.calls.at(-1).path.split('?')[1]).has('revision'),false); f.close();
  for (const status of [401,403]) {
    const current=historyUI(); await historyFlush();
    current.mediaError(Object.assign(new Error('expired'),{status,code:'account_identity_changed'}));
    assert.equal(current.auth.length,1); assert.equal(current.node('files-list').children.length,0); current.close();
    const old=historyUI(); await historyFlush(); old.invalidate(); old.mediaError({status:401}); assert.equal(old.auth.length,0); old.close();
  }
});

test('history files reject a changed store and never display its entries', async () => {
  const f=historyUI(); await historyFlush(); await f.node('files-back').fire('click'); f.context.api=async()=>f.page({store_id:'f'.repeat(32)});
  await f.node('browse').fire('click'); await historyFlush();
  assert.equal(f.node('files-list').children.length,0); assert.equal(f.node('browse').disabled,true); assert.equal(f.node('files-refresh').disabled,true);
  assert.match(f.node('files-error').textContent,/来源已变化/); assert.equal(f.refreshes(),1); f.close();
});

test('history file identity failures use existing handling; expired components ignore late failures', async () => {
  for (const status of [401,403]) {
    const f=historyUI(); await historyFlush(); await f.node('files-back').fire('click'); const error=Object.assign(new Error('identity expired'),{status,code:status === 403 ? 'account_identity_changed' : ''});
    f.context.api=async()=>{throw error;}; await f.node('browse').fire('click'); await historyFlush();
    assert.equal(f.auth.length,1); assert.equal(f.auth[0],error); assert.equal(f.node('files-list').children.length,0); f.close();
  }
  const denied=historyUI(); await historyFlush(); await denied.node('files-back').fire('click');
  denied.context.api=async()=>{throw Object.assign(new Error('permission denied'),{status:403,code:'api.history_storage_permission'});};
  await denied.node('browse').fire('click'); await historyFlush();
  assert.equal(denied.auth.length,0); assert.equal(denied.node('files-error').textContent,'permission denied'); denied.close();
  for (const invalidation of ['selection','removal']) {
    const f=historyUI(); await historyFlush(); await f.node('files-back').fire('click'); const gate=deferred();
    f.context.api=async()=>gate.promise; await f.node('browse').fire('click');
    if (invalidation === 'selection') f.invalidate(); else {f.root.isConnected=false;f.observers[0].callback();}
    gate.reject(Object.assign(new Error('late identity'),{status:401})); await historyFlush();
    assert.equal(f.auth.length,0); assert.equal(f.node('files-list').children.length,0); f.close();
  }
});

test('encrypted and unknown history states prohibit browsing but keep whole-backup export available', async () => {
  for (const change of [{encryption:'encrypted'},{encryption:'unknown'},{state:'unknown'},{state:'damaged'}]) {
    const f=historyUI(change); await historyFlush();
    assert.equal(f.node('browse').disabled,true); assert.match(f.node('browse-note').textContent,/加密或未知状态/);
    await f.node('browse').fire('click'); assert.equal(f.calls.some(call=>call.path.includes('/files?')),false);
    assert.equal(f.node('export').disabled,false); await f.node('export').fire('click'); await historyFlush();
    assert.ok(f.calls.some(call=>call.method === 'POST' && call.path.endsWith('/exports'))); f.close();
  }
});

test('history file additions have all one English translation with matching parameter placeholders', async () => {
  const {default:catalog}=await import('../webui/js/catalog-native.js');
  const keys=['这里只查看所选历史版本的记录与文件；清单检查不等于完整校验，不支持还原。','浏览文件','按文件类型浏览','只按类型浏览所选历史备份中的文件，不解析短信、联系人或数据库内容，不读取手机，也不还原。','文件类型','全部文件','照片','视频','音频','文档','数据库文件','应用数据文件','其他文件','刷新文件清单','返回详情','下载文件','没有匹配的文件。','显示 {0}–{1} / {2} 个匹配文件','{0}（{1}）','正在读取历史备份文件…','已读取所选历史备份文件。','文件清单已变化，请刷新后重新浏览。','文件读取失败，请重试。','仅正常且未加密的历史备份可浏览文件；加密或未知状态仍可按可用性整份导出。','这份历史备份暂不可浏览文件。'];
  const placeholders=text=>(text.match(/\{\d+\}/g) || []).sort();
  for (const key of keys) {
    assert.equal(catalog[key].length,1,key);
    for (const text of catalog[key]) {assert.equal(typeof text,'string');assert.ok(text);assert.deepEqual(placeholders(text),placeholders(key));}
  }
});

const status = {platform:'native',wifiAvailable:true,usb:{available:true}};
const usb = {connected:true,connection:'usb',paired:true,operationsAvailable:true,wifiPrepared:false};

test('native Wi-Fi preparation is explicit for unknown and unconfigured USB devices', () => {
  for (const wifiState of ['unknown','unconfigured','failed','enabled']) {
    assert.equal(canRetryWireless({...usb,wifiState},status),true);
  }
  assert.match(wifiPresentation(usb,status).message,/点击准备 Wi-Fi/);
  assert.equal(wifiPresentation(usb,status).ready,false);
});

test('native preparation does not mean a wireless connection', () => {
  const view = wifiPresentation({...usb,wifiPrepared:true},status);
  assert.equal(view.ready,true);
  assert.equal(view.connectionLabel,'USB 已连接');
  assert.match(view.message,/是否已连接/);
  assert.equal(wifiPresentation({...usb,connection:'network'},status).connectionLabel,'Wi-Fi 已连接');
});

test('native Wi-Fi action is blocked for offline, unpaired, network, busy and unavailable states', () => {
  for (const change of [{connected:false},{paired:false},{connection:'network'},{operationsAvailable:false}]) {
    assert.equal(canRetryWireless({...usb,...change},status),false);
  }
  assert.equal(canRetryWireless(usb,{...status,wifiAvailable:false}),false);
  assert.equal(canRetryWireless(usb,status,true),false);
  assert.equal(canRetryWireless(null,status),false);
  assert.equal(wifiPresentation({...usb,wifiPrepared:true},{...status,wifiAvailable:false}).ready,false);
});
