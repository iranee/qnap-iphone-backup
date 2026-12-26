import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import vm from 'node:vm';
import {escapeHTML as esc,active,bytes,date,stateLabel} from '../webui/js/ui.js';
import {deviceModelName,deviceOSName} from '../webui/js/device-models.js';
import {deviceKind,deviceArtwork,deviceArtworkAttributes,deviceThumbnailHTML,shortDeviceModel} from '../webui/js/device-presentation.js';
import {backupView,backupAvailable,backupDisplayDeviceId,backupVerificationLabel,canCancelTask,primaryDeviceTask,recentBackupFailure} from '../webui/js/backup-model.js';
import {createTaskHistory} from '../webui/js/task-history.js';
import {taskKindLabel,taskStateLabel} from '../webui/js/prepared-view.js';
import {postRestoreState,postRestoreSummary} from '../webui/js/post-restore.js';
import {renderTaskProgress,taskProgressBrief} from '../webui/js/task-view.js';
import {backupConnectionNoticeHTML,wifiReconnectHint} from '../webui/js/backup-handoff.js';
import {deviceAttentionHTML} from '../webui/js/task-attention.js';
import {createNativeAPI,APIError} from '../webui/js/native-api.js';
import {installWorkflow} from '../webui/js/workflow.js';
import {isIdentityError} from '../webui/js/identity-error.js';
import {historySettings,historyPolicySaveIsComplete,currentOnlyNotice,HISTORY_RETENTION_LABEL} from '../webui/js/settings-view.js';
import {readNativeOperation,nativeOperationMessage} from '../webui/js/native-operations.js';

// All transports and DOM are synthetic. Never contact a NAS, SSH or a phone.
const ID='a'.repeat(40),OTHER='b'.repeat(40),JOB='bkp-'+'c'.repeat(32);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}};
const t=(key,...args)=>key.replace(/\{(\d+)\}/g,(_,i)=>String(args[i]??''));
const decode=text=>text.replace(/&(?:amp|lt|gt|quot|#39);/g,key=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[key]));
function dom(){
  class Element{
    constructor(tag='div'){this.tagName=tag;this.attrs={};this.children=[];this.parent=null;this._text='';this.hidden=false;this.disabled=false;const classes=new Set();this.classList={contains:x=>classes.has(x),add:x=>classes.add(x)};}
    get isConnected(){return this.root===true||!!this.parent?.isConnected}
    get textContent(){return this._text+this.children.map(x=>x.textContent).join('')}
    set textContent(value){this._text=String(value);this.children=[]}
    set innerHTML(html){this.html=html;this.children=[];const stack=[this];for(const match of html.matchAll(/<\/[\w-]+\s*>|<[\w-]+\b[^>]*>|[^<]+/g)){
      const token=match[0];if(token.startsWith('</')){stack.pop();continue}
      if(!token.startsWith('<')){stack.at(-1)._text+=decode(token);continue}
      const tag=token.match(/^<([\w-]+)/)[1],node=new Element(tag);
      for(const [,key,value] of token.slice(tag.length+1,-1).matchAll(/([^\s=/>]+)(?:\s*=\s*"([^"]*)")?/g)){node.attrs[key]=decode(value??'');if(key==='class')value.split(/\s+/).forEach(x=>node.classList.add(x));if(['hidden','disabled'].includes(key))node[key]=true}
      node.parent=stack.at(-1);node.parent.children.push(node);if(!['br','input','img','hr'].includes(tag))stack.push(node);
    }}
    querySelectorAll(selector){const found=[];const visit=p=>p.children.forEach(x=>{if(selector.startsWith('.')?x.classList.contains(selector.slice(1)):selector.startsWith('[')?x.attrs[selector.slice(1,-1)]!==undefined:x.tagName===selector)found.push(x);visit(x)});visit(this);return found}
    querySelector(selector){return this.querySelectorAll(selector)[0]||null}
    focus(){}remove(){if(this.parent)this.parent.children=this.parent.children.filter(x=>x!==this);this.parent=null}
  }
  return Element;
}
const phone=extra=>({id:ID,name:'Phone <&>',native:{backup_state:'stopped'},connected:true,connection:'usb',paired:true,pairingState:'paired',operationsAvailable:true,autoBackupHold:false,autoBackupHoldVersion:JOB,autoBackupHoldPersistence:'saved',...extra});
const task=extra=>({id:JOB,deviceId:ID,deviceName:'Phone <&>',kind:'backup',state:'running',native:true,canStop:true,storageMode:'history',source:'manual',...extra});
const hold=extra=>({backup_job_id:JOB,backup_state:'stopping',auto_backup_hold:true,auto_backup_hold_version:JOB,auto_backup_hold_persistence:'saved',...extra});
const policy=extra=>({udid:ID,policy:{enabled:true,count:3},busy:false,can_retry_policy:false,can_edit_policy:true,policy_operation:{state:'idle',settings_saved:false},...extra});
function fixture({device=phone(),tasks=[],settings,get,send}={}){
  const Element=dom(),root=new Element();root.root=true;const sheets=[],gets=[],posts=[],effects=[];
  const S={user:{id:'fixture-user'},dev:ID,identityGeneration:1,devices:[device,phone({id:OTHER,name:'Other'})],tasks,setDev:ID,set:settings||{restoreEnabled:false,native:{historyPolicyPending:false},storage:{displayLabel:'/fixture/NAS'}},st:[],busy:false,status:{platform:'native',usb:{available:true},wifiAvailable:true}};
  const ctx={S,P:{},A:{},OPEN:{},RESUME:{},enc:encodeURIComponent,esc,t,T:(key,...args)=>esc(t(key,...args)),cur:()=>S.devices.find(d=>d.id===S.dev),cfg:()=>S.setDev===S.dev?S.set:null,
    row:(h,o={})=>`<div class="rw">${h}${o.v!==undefined?`<span class="rv">${o.v}</span>`:''}${o.s?`<small>${o.s}</small>`:''}${o.x||''}</div>`,grp:(rows,f='',h='')=>`<div class="gp">${h}${rows.join('')}${f}</div>`,note:(h,text,extra='')=>`<div class="cd"><h3>${h}</h3><p>${text}</p>${extra}</div>`,meter:b=>`<span class="pm" data-percent="${b.percent}"></span>`,
    go:n=>S.st.push({n}),draw:()=>effects.push(['draw']),toast:text=>effects.push(['toast',text]),fail:error=>effects.push(['fail',error]),
    api:async route=>{gets.push(route);if(get){const result=await get(route);if(result!==undefined)return result}
      if(route==='devices')return {items:S.devices.map(d=>({...d}))};if(route==='status')return S.status;
      if(route==='tasks/live')return {items:S.tasks};if(route===`tasks/${JOB}`)return S.tasks.find(k=>k.id===JOB);
      if(route.endsWith('/settings'))return {...S.set};if(route.endsWith('/history-policy-status'))return policy();throw new Error('Unexpected fixture GET '+route)},
    mutate:async(route,body,method='POST')=>{posts.push({route,body:structuredClone(body),method});if(send)return send(route,body,method);throw new Error('Unexpected fixture write '+route)},
    sheet:(html,cls)=>{const s=new Element();s.innerHTML=`<div class="bk"></div><div class="shp ${cls}">${html}</div>`;s.parent=root;root.children.push(s);sheets.push(s);return s},shut:s=>{s.classList.add('off');s.remove()},taskCancel:id=>effects.push(['fallback',id])};
  const workflow=installWorkflow(ctx);
  return {ctx,S,workflow,sheets,gets,posts,effects,root,get last(){return sheets.at(-1)},submit:()=>sheets.at(-1).querySelector('[data-confirm]').onclick(),close:()=>sheets.at(-1).querySelector('[data-close]').onclick()};
}

const appSource=await readFile(new URL('../webui/js/app.js',import.meta.url),'utf8');
const appSection=(from,to)=>{const start=appSource.indexOf(from),end=appSource.indexOf(to,start);assert.ok(start>=0&&end>start);return appSource.slice(start,end)};
function navigationFixture({hash='#allbk',stored=null,owner='fixture-user',devices=[phone()]}={}){
  const values=new Map(stored?[['iphonebackup.navigation.v1',JSON.stringify(stored)]]:[]),writes=[];
  const S={user:{id:owner},devices,dev:null,tab:'devs',st:[]},location={hash,pathname:'/',search:'?preview=1'};
  const sessionStorage={getItem:key=>values.get(key)||null,setItem:(key,value)=>values.set(key,value)};
  const context=vm.createContext({S,location,sessionStorage,window:{history:{state:{fixture:true},replaceState:(state,unused,url)=>{writes.push(url);location.hash=url.slice(url.indexOf('#'))}}},
    isDev:name=>['home','bk','tasks','set'].includes(name),SC:{querySelectorAll:()=>[],insertBefore:()=>{},append:()=>{}},kept:new Map(),dropDeviceStacks:()=>{},mk:()=>({querySelector:()=>({scrollTop:0})}),tabs:()=>{},$:()=>null,run:fn=>fn(),loadSettings:async()=>{},draw:()=>{},resumePage:()=>{},loadStore:async()=>{},OPEN:{logs:()=>{}}});
  vm.runInContext(appSection('function rememberNavigation(){','const A=')+appSection('function changeDevice(','let sideSig=')+'\nglobalThis.navigation={nav,navigationRoute,restoreNavigation};',context);
  return {...context.navigation,S,location,values,writes,sessionStorage};
}

test('navigation updates the real URL to the last selected management tab before reload',()=>{
  const f=navigationFixture();f.nav('logs');f.nav('alltasks');
  assert.equal(f.location.hash,'#alltasks');assert.equal(f.writes.at(-1),'/?preview=1#alltasks');
  assert.equal(f.navigationRoute().tab,'alltasks');
  f.restoreNavigation();assert.equal(f.S.tab,'alltasks');
});

test('device navigation restores the selected device and tab without putting its identifier in the URL',()=>{
  const f=navigationFixture();f.nav('set',ID);
  assert.equal(f.location.hash,'#set');assert.equal(f.writes.at(-1),'/?preview=1#set');
  assert.equal(f.navigationRoute().dev,ID);assert.equal(f.navigationRoute().tab,'set');
  const stored=JSON.parse(f.values.get('iphonebackup.navigation.v1'));
  const reloaded=navigationFixture({hash:'#set',stored});reloaded.restoreNavigation();
  assert.equal(reloaded.S.tab,'set');assert.equal(reloaded.S.dev,ID);
});

test('navigation rejects missing devices and previous identities while explicit management links win',()=>{
  const stored={owner:'fixture-user',tab:'set',dev:ID};
  for(const options of [{devices:[]},{owner:'different-user'}])assert.equal(navigationFixture({hash:'#set',stored,...options}).navigationRoute().tab,'devs');
  assert.equal(navigationFixture({hash:'#logs',stored}).navigationRoute().tab,'logs');
  assert.equal(navigationFixture({hash:'',stored}).navigationRoute().tab,'set');
  assert.equal(navigationFixture({hash:'#unexpected',stored}).navigationRoute().tab,'devs');
  const f=navigationFixture();f.sessionStorage.setItem=()=>{throw new Error('storage disabled')};f.nav('allbk');assert.equal(f.location.hash,'#allbk');
});

const savedPolicy=(policy,operation={})=>({policy:{...policy},operation:{state:'succeeded',settings_saved:true,cleanup_state:'not_needed',...operation}});
function policyFixture({state={data:policy()},result,write}={}){
  const calls=[];
  const f=fixture({send:(route,body,method)=>write?write(route,body,method):result||savedPolicy(body.policy)});
  const S=f.S,workflow={policyState:()=>typeof state==='function'?state():state,refreshPolicy:async()=>calls.push('refreshPolicy')};
  const context=vm.createContext({...f.ctx,S,workflow,historyPolicySaveIsComplete,currentOnlyNotice,ic:()=>'',run:fn=>fn(),loadSettings:async()=>calls.push('loadSettings'),loadOverview:async()=>calls.push('loadOverview')});
  vm.runInContext(appSection('let policySaving=','const P=')+appSection('let policyRequest=','const busyText='),context);
  return {...f,calls,apply:(value={enabled:true,count:2})=>context.applyPolicy(value),confirmCurrentOnly:(value={enabled:false,count:3})=>context.confirmCurrentOnly(value),toasts:()=>f.effects.filter(x=>x[0]==='toast').map(x=>x[1])};
}

const disablePreview=(stores,affected=0)=>({token:'p'.repeat(32),preview:{previous:{enabled:true,count:3},policy:{enabled:false,count:3},stores},affected_count:affected});
test('switching back to current-only says what is cleaned and kept before anything is saved',async()=>{
  const target={enabled:false,count:3},stores={a:{revision:1,delete:[],retain:{x:'disabled',y:'disabled'}},b:{revision:2,delete:[],retain:{z:'disabled'}}};
  const f=policyFixture({write:(route,body)=>route.endsWith('/history-policy-preview')?disablePreview(stores):savedPolicy(body.policy)});
  await f.confirmCurrentOnly(target);
  assert.deepEqual(f.posts,[{route:`devices/${ID}/history-policy-preview`,body:{policy:target},method:'POST'}],'only the read-only preview is sent before the user confirms');
  const html=f.sheets[0].html;
  assert.match(html,/改为仅保留当前备份？/);assert.match(html,/<b>清理<\/b> 不清理任何备份/);assert.match(html,/<b>保留<\/b> 现有 3 个历史版本全部保留/);assert.match(html,/<b>之后<\/b> 以后每次备份只更新当前这一份/);
  f.sheets[0].querySelector('[data-no]').onclick();await tick();
  assert.equal(f.posts.length,1,'cancelling leaves the setting unchanged');assert.deepEqual(f.calls,[]);assert.deepEqual(f.toasts(),[]);
  await f.confirmCurrentOnly(target);f.sheets[1].querySelector('[data-ok]').onclick();await tick();
  assert.deepEqual(f.posts.at(-1),{route:`devices/${ID}/history-policy`,body:{policy:target},method:'PUT'});
  assert.deepEqual(f.calls,['loadSettings','loadOverview']);assert.deepEqual(f.toasts(),['已保存这台设备的设置。']);f.workflow.dispose();
});

test('the current-only notice reports server numbers and refuses an unconfirmed preview',async()=>{
  assert.match(currentOnlyNotice(disablePreview({})).keep,/目前还没有历史版本/);
  assert.match(currentOnlyNotice(disablePreview({a:{delete:['x'],retain:{y:'disabled'}}},1)).clean,/将清理 1 个旧版本/);
  for(const bad of [null,{},{preview:{policy:{enabled:true,count:3},stores:{}},affected_count:0},{preview:{policy:{enabled:false,count:3},stores:{}}}])assert.equal(currentOnlyNotice(bad),null);
  const f=policyFixture({write:(route,body)=>route.endsWith('/history-policy-preview')?{preview:{policy:{enabled:true,count:3},stores:{}},affected_count:0}:savedPolicy(body.policy)});
  await assert.rejects(f.confirmCurrentOnly(),/设置没有改动/);assert.equal(f.sheets.length,0);assert.equal(f.posts.length,1);
  assert.equal(await f.apply(),true,'the lock taken while reading the preview is released');f.workflow.dispose();
});

test('a policy task that turns multi-version off reports old versions as kept, never as waiting for cleanup',async()=>{
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?policy({policy:{enabled:false,count:3},can_edit_policy:false,policy_operation:{id:'real-id',state:'running',settings_saved:true,cleanup_state:'pending'}}):undefined});
  await f.workflow.refreshPolicy();const status=f.workflow.policyStatus();
  assert.match(status,/旧版本[\s\S]*全部保留/);assert.doesNotMatch(status,/旧版本清理|等待清理/);f.workflow.dispose();
});

test('history retention saves directly with one tokenless PUT, refreshes settings and confirms immediately',async()=>{
  const f=policyFixture();
  const [first,second]=await Promise.all([f.apply(),f.apply()]);
  assert.equal(first,true);assert.equal(second,false,'a second tap while saving must not send another write');
  assert.deepEqual(f.posts,[{route:`devices/${ID}/history-policy`,body:{policy:{enabled:true,count:2}},method:'PUT'}]);
  assert.equal(f.posts.some(x=>x.route.endsWith('/history-policy-preview')||'token' in x.body),false);
  assert.equal(f.sheets.length,0,'no preview, consent or policy-task sheet is shown');
  assert.deepEqual(f.calls,['loadSettings','loadOverview']);
  assert.deepEqual(f.toasts(),['已保存这台设备的设置。']);
  assert.equal(await f.apply({enabled:false,count:3}),true,'the saving lock is released after completion');
  assert.deepEqual(f.posts.at(-1).body,{policy:{enabled:false,count:3}});f.workflow.dispose();
});

test('busy or pending history state does not lock the retention number; only an explicit can_edit_policy=false does',async()=>{
  const busy=policyFixture({state:{busy:true,pending:true,disabled:true,data:policy({busy:true,can_retry_policy:true,policy_operation:{state:'running',cleanup_state:'pending'}})}});
  assert.equal(await busy.apply(),true);assert.equal(busy.posts.length,1);busy.workflow.dispose();
  const unread=policyFixture({state:{busy:false,pending:false,disabled:true,data:null}});
  assert.equal(await unread.apply(),true);assert.equal(unread.posts.length,1);unread.workflow.dispose();
  const blocked=policyFixture({state:{busy:false,pending:false,disabled:true,data:policy({can_edit_policy:false})}});
  assert.equal(await blocked.apply(),false);assert.equal(blocked.posts.length,0);assert.deepEqual(blocked.toasts(),[]);blocked.workflow.dispose();
});

test('an unconfirmed history policy save is reported as an error instead of success',async()=>{
  for(const operation of [{state:'running'},{settings_saved:false},{cleanup_state:'pending'}]){
    const f=policyFixture({write:(route,body)=>savedPolicy(body.policy,operation)});
    await assert.rejects(f.apply(),/保存结果未能确认/);assert.deepEqual(f.calls,[]);assert.deepEqual(f.toasts(),[]);assert.equal(f.sheets.length,0);
    f.workflow.dispose();
  }
  const mismatch=policyFixture({write:()=>savedPolicy({enabled:true,count:5})});
  await assert.rejects(mismatch.apply(),/保存结果未能确认/);assert.deepEqual(mismatch.toasts(),[]);mismatch.workflow.dispose();
  for(const state of ['running','pending']){
    const toggled=policyFixture({write:(route,body)=>savedPolicy(body.policy,{state,cleanup_state:'pending'})});
    assert.equal(await toggled.apply(),true);assert.equal(toggled.toasts().length,1);toggled.workflow.dispose();
  }
  const failed=policyFixture({write:()=>{throw new Error('fixture offline')}});
  await assert.rejects(failed.apply(),/fixture offline/);assert.deepEqual(failed.toasts(),[]);assert.deepEqual(failed.calls,[]);failed.workflow.dispose();
});

test('a history policy save that finishes after a device, account or identity change stays silent',async()=>{
  for(const change of [S=>S.dev=OTHER,S=>S.user={id:'other-user'},S=>S.identityGeneration++]){
    const wait=deferred(),f=policyFixture({write:()=>wait.promise});
    const saving=f.apply();change(f.S);wait.resolve(savedPolicy({enabled:true,count:2}));
    assert.equal(await saving,false);assert.deepEqual(f.calls,[]);assert.deepEqual(f.toasts(),[]);assert.equal(f.posts.length,1);f.workflow.dispose();
  }
});

function appPages(f,locale='zh-CN'){
  const context=vm.createContext({document:{documentElement:{dataset:{}},querySelector:()=>f.root,createElement:tag=>new f.root.constructor(tag)},esc,active,bytes,date,t,getLocale:()=>locale,stateLabel,deviceModelName,deviceOSName,deviceKind,deviceArtwork,deviceArtworkAttributes,deviceThumbnailHTML,shortDeviceModel,backupView,backupAvailable,backupDisplayDeviceId,canCancelTask,primaryDeviceTask,createTaskHistory,taskKindLabel,taskStateLabel,postRestoreState,postRestoreSummary,renderTaskProgress,taskProgressBrief,backupConnectionNoticeHTML,wifiReconnectHint,deviceAttentionHTML,historySettings,HISTORY_RETENTION_LABEL,workflow:f.workflow,window:{},updates:{row:()=>'',dot:()=>''}});
  vm.runInContext(appSection('const $=','const pages=')+appSection('function updateTasks(','async function loadAll(')+'\n globalThis.next={S,P,mk,updateTasks,startupMessage};',context);
  return {...context.next,context};
}
test('history failure leaves current devices available, clears stale backups and recovers on retry',async()=>{
  let historyFails=true,identityFails=false;
  const S={devices:[],backups:[{id:'stale'}],dev:ID},device=phone();
  const context=vm.createContext({S,t,isIdentityError:error=>error.status===401,applyCurrentFacts:()=>{},loadCurrentFacts:()=>{},
    api:async route=>{
      if(route==='devices')return {items:[device]};if(route==='status')return {version:'fixture'};
      if(route==='removed-devices')return {count:2};
      if(identityFails)throw Object.assign(new Error('expired'),{status:401});
      if(historyFails)throw Object.assign(new Error('<script>private backend diagnostic</script>'),{status:503});
      return {items:[{id:'recovered'}]};
    }});
  vm.runInContext(appSection('async function loadOverview(','// The current backup')+'\nglobalThis.load=loadOverview;',context);
  await context.load();assert.equal(S.devices[0].id,ID);assert.equal(S.backups.length,0);assert.equal(S.backupError,'备份记录暂时无法读取');assert.equal(S.status.version,'fixture');
  historyFails=false;await context.load();assert.equal(S.backups[0].id,'recovered');assert.equal(S.backupError,'');
  identityFails=true;await assert.rejects(context.load(),/expired/);
});

test('history errors are not presented as no devices or no backups and keep the settings entry',()=>{
  const f=fixture(),{S,P}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,devices:f.S.devices,backups:[],backupError:'history unavailable'});
  assert.match(P.devs()[1],/device-card/);assert.doesNotMatch(P.devs()[1],/还没有设备/);
  for(const page of [P.home(),P.bk(),P.allbk(),P.bkd('stale')]){
    assert.match(page[1],/备份记录暂时无法读取/);assert.doesNotMatch(page[1],/还没有备份|已不存在|准备第一份备份|data-a="backup"/);
  }
  assert.match(P.home()[1],/data-a="tab:set"/);f.workflow.dispose();
});

test('saved backups carry a saved mark and the run log underneath carries a log mark',()=>{
  const f=fixture(),{S,P,context}=appPages(f);Object.assign(context,{backupVerificationLabel,recentBackupFailure});
  const marks=vm.runInContext('({saved:ic("saved",17),arch:ic("arch",17),list:ic("list",17)})',context);
  assert.match(marks.saved,/M9\.2 14\.4l2 2 3\.6-4/);assert.notEqual(marks.saved,marks.arch);assert.notEqual(marks.list,marks.arch);
  const rowOf=(html,action)=>html.split('<div class="rw').find(part=>part.includes(`data-a="${action}"`))||'';
  const mark=(name,color)=>`<span class="ri" style="background:${color}">${marks[name]}</span>`;
  Object.assign(S,{dev:ID,loaded:true,devices:f.S.devices,backupError:'',status:{},
    backups:[{id:'saved',deviceId:ID,current:true,status:'available',createdAt:'2026-12-03T07:14:00Z',size:1},{id:'gone',deviceId:ID,status:'missing',createdAt:'2026-12-01T07:14:00Z',size:1}],
    tasks:[{id:'run-1',deviceId:ID,kind:'backup',state:'succeeded',finishedAt:'2026-12-03T07:14:00Z',observedMode:'full',transport:'network'},{id:'run-2',deviceId:ID,kind:'backup',state:'failed',finishedAt:'2026-12-02T07:14:00Z'}]});
  const html=P.bk()[1];
  assert.ok(rowOf(html,'go:bkd:saved').includes(mark('saved','#34c759')),'a finished backup shows the saved mark');
  assert.ok(rowOf(html,'task:run-1').includes(mark('list','#8e8e93')),'a run log entry shows the log mark');
  assert.equal(rowOf(html,'task:run-1').includes(marks.saved),false);assert.equal(html.includes('data-a="task:run-2"'),false);
  assert.match(html,/历次备份日志/);assert.doesNotMatch(html,/>历次备份</);
  assert.ok(rowOf(html,'go:bkd:gone').includes(mark('arch','#8e8e93')),'a backup whose files are gone keeps the plain archive mark');
  f.workflow.dispose();
});

test('startup notices use existing styles on every page, retain devices/settings and hide empty or success claims',()=>{
  const f=fixture(),{S,mk}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,devices:[phone()],setDev:ID,set:f.S.set,
    backups:[{id:'saved',deviceId:ID,current:true,status:'available',createdAt:'2026-12-02T10:00:00Z'}],
    backupError:'<script>private backend diagnostic</script>'});
  for(const [state,message] of [['initializing','正在初始化，网页已可使用。'],['degraded','备份记录需要处理，已暂停备份、还原和清理；原备份文件保留。']]){
    S.status={startupState:state,startup_error:'<script>private backend diagnostic</script>'};
    for(const n of ['devs','home','bk','allbk','bkd','set','sys']){
      const page=mk({n,arg:'saved'},true),html=page.html;
      assert.ok(html.includes(message),n);assert.match(html,/class="cd/);
      assert.doesNotMatch(html,/还没有设备|还没有备份|每一份珍贵，都妥善安放|当前备份已保存|准备第一份备份|请先关闭自动备份|修复完成|private backend diagnostic|<script>/);
      if(n==='devs')assert.match(html,/device-card/);
      if(n==='home')assert.match(html,/data-a="tab:set"/);
      if(n==='set')assert.match(html,/\/fixture\/NAS/);
    }
    S.devices=[];for(const n of ['devs','home','bk','allbk'])assert.doesNotMatch(mk({n},true).html,/还没有设备|还没有备份/);S.devices=[phone()];
  }
  S.backupError='';S.backups=[];
  for(const startupState of [undefined,'','ready']){
    S.status={startupState};assert.equal(mk({n:'devs'},true).html.includes('网页已可使用'),false);
    assert.match(mk({n:'home'},true).html,/data-a="backup"/);
    S.devices=[];assert.match(mk({n:'devs'},true).html,/还没有设备/);S.devices=[phone()];
  }
  S.error='<img src=x onerror="fixture()">';
  const html=mk({n:'devs'},true).html;assert.match(html,/&lt;img src=x onerror=&quot;fixture\(\)&quot;&gt;/);assert.doesNotMatch(html,/<img src=x/);
  f.workflow.dispose();
});

test('devices are drawn while backup records are still being read, and one unreadable device does not hide the others',async()=>{
  const f=fixture(),{S,P,mk,context}=appPages(f),records=deferred(),calls=[];let drawn,timer;
  Object.assign(context,{backupVerificationLabel,recentBackupFailure,
    api:async(route,options)=>{
      calls.push(route);
      if(route==='status')return {startupState:'ready'};
      if(route==='devices')return {items:[phone(),phone({id:OTHER,name:'Other'})]};
      if(route==='removed-devices')return {count:0};
      if(route==='backups'){assert.equal(options?.partial,true);return records.promise}
      if(route==='tasks'||route==='tasks/live')return {items:[]};
      throw new Error('Unexpected synthetic GET '+route);
    },
    loadSettings:async()=>{},applyCurrentFacts:()=>{},loadCurrentFacts:()=>{},isIdentityError:error=>error.status===401,
    draw:()=>{drawn=mk({n:'devs'},true)},setTimeout:fn=>{timer=fn;return 1},clearTimeout:()=>{},
    location:{assign:()=>assert.fail('unexpected redirect')},fail:error=>assert.fail('unexpected failure '+error.message)
  });
  vm.runInContext(appSection('async function loadOverview(','// The current backup')+appSection('async function loadAll(){',"let csrf='';"),context);
  S.user={id:'fixture-user'};S.dev=ID;await context.reload();await tick();
  assert.equal(S.loaded,true);assert.equal(S.error,'');assert.equal(S.recordsWait,true);
  assert.equal((drawn.html.match(/class="device-card"/g)||[]).length,2);assert.ok(calls.includes('tasks'),'the task read does not wait for the records');
  for(const page of [P.home(),P.bk(),P.allbk(),P.bkd('later')]){
    assert.match(page[1],/正在读取备份…/);assert.doesNotMatch(page[1],/还没有备份|已不存在|准备第一份备份|data-a="backup"|暂时无法读取/);
  }
  assert.match(P.home()[1],/data-a="tab:set"/);
  await timer();await tick();assert.equal(calls.filter(route=>route==='backups').length,1,'a pending records read is not started twice');
  records.resolve({items:[{id:'kept',deviceId:OTHER,deviceName:'Other',current:true,status:'available',createdAt:'2026-12-03T07:14:00Z'}],devicesWithoutHistory:[],unreadableDevices:[ID]});await tick();
  assert.equal(S.recordsWait,false);assert.deepEqual([...S.backupUnreadable],[ID]);assert.equal(S.backupError,'');
  for(const page of [P.home(),P.bk(),P.bkd('later')]){
    assert.match(page[1],/备份记录暂时无法读取/);assert.doesNotMatch(page[1],/还没有备份|已不存在|准备第一份备份|data-a="backup"|部分设备/);
  }
  const all=P.allbk()[1];assert.match(all,/部分设备的备份记录暂时无法读取/);assert.match(all,/kept/);assert.doesNotMatch(all,/还没有备份/);
  S.tasks=[task()];assert.match(P.home()[1],/这台设备正在执行任务，结束后会自动重新读取。/);S.tasks=[];
  S.dev=OTHER;assert.doesNotMatch(P.bk()[1],/暂时无法读取|还没有备份/);assert.match(P.bk()[1],/kept/);
  f.workflow.dispose();
});

test('a records read asked for after a change waits for a fresh read instead of reusing the pending one',async()=>{
  const waits=[],S={devices:[],backups:[],dev:ID};
  const context=vm.createContext({S,t,isIdentityError:error=>error.status===401,applyCurrentFacts:()=>{},loadCurrentFacts:()=>{},draw:()=>{},
    api:async route=>{if(route==='devices')return {items:[phone()]};if(route==='status')return {};if(route==='removed-devices')return {count:0};const wait=deferred();waits.push(wait);return wait.promise}});
  vm.runInContext(appSection('async function loadOverview(','// The current backup')+'\nglobalThis.load=loadOverview;',context);
  await context.load(false);await tick();assert.equal(waits.length,1);
  let done=false;const fresh=context.load().then(()=>done=true);await tick();assert.equal(waits.length,1);assert.equal(done,false);
  waits[0].resolve({items:[{id:'before'}]});await tick();assert.equal(waits.length,2);assert.equal(done,false);assert.equal(S.backups[0].id,'before');
  waits[1].resolve({items:[{id:'after'}]});await fresh;assert.equal(S.backups[0].id,'after');
});

test('startup notices select the local English copy without leaking a raw backend error',()=>{
  const f=fixture(),{S,mk}=appPages(f,'en');S.loaded=true;
  for(const [startupState,text] of [['initializing','Initialization is in progress. The web page is available.'],['degraded','Backup records need attention. Backup, restore and cleanup are paused; existing backup files are preserved.']]){
    S.status={startupState};assert.ok(mk({n:'devs'},true).html.includes(text));
  }
  f.workflow.dispose();
});

test('startup polling reads status before tasks, preserves devices after backup 503 and removes the notice on ready',async()=>{
  const f=fixture(),{S,mk,context}=appPages(f),calls=[];let startupState='initializing',timer,drawn;
  Object.assign(context,{
    api:async route=>{
      calls.push(route);
      if(route==='status')return {startupState};
      if(route==='devices')return {items:[phone()]};
      if(route==='removed-devices')return {count:0};
      if(route==='backups'){
        if(startupState!=='ready')throw Object.assign(new Error('<script>private diagnostic</script>'),{status:503});
        return {items:[]};
      }
      if(route==='tasks'||route==='tasks/live'){
        assert.equal(startupState,'ready','paused startup must not depend on unavailable task records');
        return {items:[]};
      }
      throw new Error('Unexpected synthetic GET '+route);
    },
    loadSettings:async()=>{},applyCurrentFacts:()=>{},loadCurrentFacts:()=>{},isIdentityError:error=>error.status===401,
    draw:()=>{drawn=mk({n:'devs'},true)},setTimeout:fn=>{timer=fn;return 1},clearTimeout:()=>{},
    location:{assign:()=>assert.fail('unexpected redirect')}
  });
  vm.runInContext(appSection('async function loadOverview(','// The current backup')+appSection('async function loadAll(){',"let csrf='';"),context);
  S.user={id:'fixture-user'};await context.reload();await tick();
  assert.equal(S.loaded,true);assert.equal(S.devices[0].id,ID);assert.equal(S.backupError,'备份记录暂时无法读取');assert.equal(S.error,'');
  assert.match(drawn.html,/正在初始化，网页已可使用。/);assert.match(drawn.html,/device-card/);
  const initializingSig=drawn.sig;
  startupState='degraded';await timer();await tick();assert.match(drawn.html,/已暂停备份、还原和清理/);assert.notEqual(drawn.sig,initializingSig);
  const degradedSig=drawn.sig;
  startupState='ready';await timer();await tick();assert.equal(S.backupError,'');assert.equal(S.status.startupState,'ready');assert.notEqual(drawn.sig,degradedSig);
  assert.doesNotMatch(drawn.html,/网页已可使用|已暂停备份、还原和清理|private diagnostic/);assert.match(drawn.html,/device-card/);
  assert.ok(calls.includes('tasks/live'));assert.ok(calls.indexOf('status')<calls.indexOf('tasks/live'));
  f.workflow.dispose();
});

test('overview links to a completed restore until a newer backup, and partial recording survives status-free polling',()=>{
  const f=fixture(),restore={id:'rst-'+'d'.repeat(32),kind:'restore',native:true,state:'succeeded',deviceId:ID,sourceName:'Source <&>',createdAt:'2026-12-02T08:00:00Z',finishedAt:'2026-12-02T09:00:00Z'};
  const original=f.ctx.S;
  const {S,P,updateTasks}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,setDev:ID,set:original.set,devices:original.devices,tasks:[restore]});
  let html=P.home()[1];assert.match(html,/工具已完成，请在手机核对还原结果/);assert.match(html,/Source &lt;&amp;&gt;/);assert.match(html,new RegExp('task:'+restore.id));assert.doesNotMatch(html,/准备第一份备份/);
  S.backups=[{id:'new-backup',deviceId:ID,status:'available',createdAt:'2026-12-02T10:00:00Z',size:100}];
  html=P.home()[1];assert.doesNotMatch(html,/工具已完成|还原后备份/);assert.match(html,/最近备份/);
  updateTasks({items:[restore],recording_status:'partial'});assert.match(P.alltasks()[1],/请先核对手机，不要据此重复还原/);assert.match(P.tasks()[1],/部分还原记录无法读取/);
  updateTasks({items:[]},true);assert.match(P.alltasks()[1],/部分还原记录无法读取/);
  updateTasks({items:[],recording_status:'available'},true);assert.doesNotMatch(P.alltasks()[1],/部分还原记录无法读取/);
  f.workflow.dispose();
});

test('device card, task rows and overview show measured live progress and the matching phone prompt',()=>{
  const f=fixture(),now=new Date().toISOString();
  const running=task({phase:'transferring',transport:'usb',createdAt:now,nativeProgress:{scope:'phone',phase:'receiving',state:'running',percent:42.4,transfer:{received_bytes:10485760,sent_bytes:0,received_files:3,sent_files:0},transferRate:{timestamp:now,receiveBytesPerSecond:2621440,sendBytesPerSecond:0}}});
  const {S,P}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,setDev:ID,set:f.S.set,devices:f.S.devices,tasks:[running]});
  const cards=P.devs()[1];
  assert.match(cards,/正在接收手机数据<\/span><b>42%<\/b>/);assert.match(cards,/<span class="pm" aria-hidden="true"><i style="width:42%">/);assert.match(cards,/累计接收 10 MB · 2\.5 MB\/s/);
  assert.equal(cards.match(/class="pm/g).length,1,'only the device with an active task shows a meter');
  for(const html of [P.tasks()[1],P.alltasks()[1]]){assert.match(html,/<i style="width:42%">/);assert.match(html,/正在接收手机数据 · 累计接收 10 MB · 2\.5 MB\/s/);assert.match(html,/<span class="rv">42%<\/span>/)}
  let home=P.home()[1];
  assert.match(home,/tk-connection-notice/);assert.match(home,/请保持 USB 连接，暂时不要拔线。/);assert.match(home,/data-native-progress/);
  assert.ok(home.indexOf('tk-device-prompt')<home.indexOf('hero-progress'),'the phone prompt is above the progress block');
  S.tasks=[{...running,state:'waiting',nativeProgress:{scope:'phone',phase:'waiting_authorization',state:'running',percent:null}}];
  home=P.home()[1];assert.match(home,/tk-device-prompt watch/);assert.match(home,/请查看手机是否有解锁或授权提示。/);assert.doesNotMatch(home,/tk-connection-notice/);
  assert.match(P.devs()[1],/<span class="pm" aria-hidden="true"><i style="width:0%">/,'waiting for authorisation never animates or invents a percentage');
  S.tasks=[{...running,nativeProgress:{scope:'phone',phase:'receiving',state:'running',percent:null}}];
  assert.match(P.alltasks()[1],/<span class="pm run" aria-hidden="true"><i style="width:24%">/);assert.doesNotMatch(P.alltasks()[1],/%<\/span>/);
  S.tasks=[{...running,state:'succeeded'}];
  assert.doesNotMatch(P.devs()[1]+P.alltasks()[1],/class="pm/);
  S.tasks=[];S.devices=[phone({connected:false,wifiRequested:true,wifiState:'enabled'})];
  assert.match(P.home()[1],/解锁手机，保持 Wi-Fi 开启并与 NAS 在同一局域网，等待自动连接。/);
  S.devices=[phone({connected:false})];
  assert.match(P.home()[1],/连接设备后即可备份。/);
  f.workflow.dispose();
});

test('saved backup, settings groups and restore permission render the requested copy',()=>{
  const f=fixture(),{S,P}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,devices:f.S.devices,setDev:ID,set:f.S.set,
    backups:[{id:'saved',deviceId:ID,current:true,status:'available',createdAt:'2026-12-02T10:00:00Z'}]});
  assert.match(P.home()[1],/<h3>每一份珍贵，都妥善安放。<\/h3>/);
  const settings=P.set()[1];
  assert.match(settings,/<div class="gh">备份与版本<\/div>/);
  assert.match(settings,/<div class="gh">设备授权<\/div>/);
  assert.doesNotMatch(settings,/<div class="gh">(?:备份|设备)<\/div>/);
  assert.ok(f.workflow.restoreStatus().includes('开启后才能把备份还原到这台手机。'));
  assert.ok(appSource.includes("['bk','arch','备份']"), 'backup navigation label stays unchanged');
  assert.deepEqual(f.posts,[]);assert.deepEqual(f.gets,[]);
  f.workflow.dispose();
});

// Pure rendering, stop admission and exact partial-success evidence.
test('installation and HTML renderers never fetch or write; scoped sheet CSS fixes footer',async()=>{
  const f=fixture({device:phone({autoBackupHold:true})});f.workflow.holdStatus();f.workflow.policyStatus();f.workflow.connectionStatus();f.workflow.restoreStatus();
  assert.deepEqual(f.posts,[]);assert.deepEqual(f.gets,[]);
  const css=await readFile(new URL('../webui/css/workflow.css',import.meta.url),'utf8');
  assert.match(css,/\.workflow-body\{flex:1 1 auto;min-height:0;overflow-y:auto/);
  assert.match(css,/\.workflow-footer\{flex:none;[^}]*display:flex;[^}]*flex-wrap:wrap/);
  // The stylesheet loads before app.css's .bt+.bt: use scoped specificity,
  // not another trailing override, to keep both buttons on the same baseline.
  assert.match(css,/\.workflow-sheet \.workflow-footer \.bt\{[^}]*height:auto;min-height:44px;margin:0;[^}]*white-space:normal/);
  assert.match(css,/\.workflow-footer\{[^}]*justify-content:flex-end/);assert.doesNotMatch(css,/margin-left:auto/);
  assert.match(css,/\.workflow-status \.workflow-actions \.bt\{[^}]*margin:0/);assert.match(css,/\}\}\n\.workflow-status \.workflow-actions-row \.bt\{flex-basis:0\}/);assert.match(css,/\.workflow-status \.workflow-reason small\{white-space:normal;overflow-wrap:anywhere\}/);assert.doesNotMatch(css,/(?:^|[,}{])\.workflow-actions \.bt\{/m);
  assert.match(css,/prefers-reduced-motion/);assert.match(css,/max-width:360px/);
  f.workflow.dispose();
});
test('workflow confirmation keeps cancel before primary in the actual DOM and error inside the scroll body',()=>{
  const f=fixture({tasks:[task()]});f.ctx.A.cancelManagedTask(JOB);
  const panel=f.last.querySelector('.shp'),footer=f.last.querySelector('.workflow-footer');
  assert.deepEqual(panel.children.map(node=>node.attrs.class),['workflow-head','workflow-body','workflow-footer']);
  assert.deepEqual(footer.children.map(node=>Object.hasOwn(node.attrs,'data-close')?'close':'confirm'),['close','confirm']);
  assert.equal(footer.children[1].classList.contains('d'),true);
  assert.equal(f.last.querySelector('[data-error]').parent,f.last.querySelector('.workflow-body'));
  assert.equal(f.gets.length,0);assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('generic sheet regions are opt-in, shrink to content and preserve nested form and footer layout',async()=>{
  // Source contracts only: no browser geometry is claimed by this test.
  const css=await readFile(new URL('../webui/css/app.css',import.meta.url),'utf8');
  assert.match(css,/\.shp:has\(>\.sheet-body,>\.sheet-form\)\{display:flex;flex-direction:column;overflow:hidden;padding:8px 0 0\}/);
  assert.match(css,/\.sheet-form\{display:flex;flex-direction:column;flex:1 1 auto;min-height:0;min-width:0/);
  assert.match(css,/\.sheet-body\{flex:1 1 auto;min-height:0;min-width:0;overflow:auto/);
  assert.match(css,/\.sheet-head\{flex:none/);
  assert.match(css,/\.sheet-footer\{flex:none;display:flex;[^}]*flex-wrap:wrap/);
  assert.match(css,/\.sheet-footer-group\{display:flex;[^}]*flex-wrap:wrap/);
  assert.match(css,/\.sheet-footer \.bt\{float:none;[^}]*height:auto;min-height:44px;margin:0;/);
  assert.match(css,/#sc\.dk \.shp>form:not\(\.sheet-form\)\{display:flow-root\}/);
  const floats=[...css.matchAll(/([^{}]+)\{[^{}]*float:right[^{}]*\}/g)];
  assert.equal(floats.length,1);assert.match(floats[0][1],/>form:not\(\.sheet-form\)>\.bt/);
  assert.doesNotMatch(floats[0][1],/sheet-footer/);
  assert.match(css,/#sc\.dk \.shp:not\([^{}]*:has\(>\.sheet-body,>\.sheet-form\)\) \.bt\{/,'legacy desktop button size excludes opted-in sheets');
  assert.doesNotMatch(css,/padding:24px 24px (?:20|16)px/);
});
test('task buttons can wrap without fixed height and long alerts scroll inside centered bounds',async()=>{
  const css=await readFile(new URL('../webui/css/app.css',import.meta.url),'utf8');
  const task=css.match(/\.shp\.task-sheet\{([^}]*)\}/)?.[1];assert.ok(task);
  assert.match(task,/max-height:min\(88%,760px\)/);assert.doesNotMatch(task,/(?:^|;)height:/);
  assert.equal([...css.matchAll(/#sc\.dk \.shp\.task-sheet\{padding:/g)].length,1);
  assert.match(css,/\.task-sheet>\.gr\+\.gr\{display:none\}/);
  assert.match(css,/\.task-content\{flex:1 1 auto;min-height:0;overflow:auto/);
  assert.match(css,/\.task-footer\{flex:none;display:flex;flex-wrap:wrap/);
  assert.match(css,/\.task-footer \.bt\{[^}]*flex:1 1 120px;height:auto;min-height:44px;margin:0;[^}]*white-space:normal/);
  const alert=css.match(/\.am\{position:absolute;([^}]*)\}/)?.[1];assert.ok(alert);
  assert.match(alert,/max-height:calc\(100% - 32px - var\(--st\) - var\(--sbm\)\)/);
  assert.match(alert,/display:flex;flex-direction:column/);assert.doesNotMatch(alert,/margin:/);
  assert.match(css,/\.shw\.on \.am\{transform:translate\(-50%,-50%\);opacity:1\}/);
  assert.match(css,/\.am>p\{flex:0 1 auto;min-height:0;overflow:auto/);
  assert.match(css,/\.am>div\{flex:none/);assert.match(css,/\.am button\{[^}]*min-height:44px/);
});
test('stop confirms task/device/source and does not submit merely by opening',()=>{
  const f=fixture({tasks:[task()]});f.ctx.A.cancelManagedTask(JOB);
  assert.equal(f.posts.length,0);assert.equal(f.gets.length,0);assert.ok(!f.last.textContent.includes(JOB));assert.ok(f.last.textContent.includes('Phone <&>'));assert.ok(f.last.textContent.includes('manual'));
  assert.equal(f.last.querySelector('script'),null);assert.ok(f.last.querySelector('[data-error]'));f.close();f.workflow.dispose();
});
test('accepted stop refreshes real device/tasks without claiming the task has finished',async()=>{
  const f=fixture({tasks:[task()],send:()=>hold()});f.ctx.A.cancelManagedTask(JOB);await f.submit();
  assert.deepEqual(f.posts,[{route:`tasks/${JOB}/cancel`,body:{},method:'POST'}]);assert.ok(f.gets.includes('devices'));assert.ok(f.gets.includes('tasks/live'));
  assert.ok(f.effects.some(x=>x[0]==='toast'&&x[1].includes('请求已提交')));assert.equal(f.S.tasks[0].state,'running');f.workflow.dispose();
});
test('main overview snapshot replaces fallback hold evidence without a render-triggered GET',async()=>{
  const f=fixture({tasks:[task()],get:route=>{if(route==='devices')throw new Error('fixture offline')},send:()=>{throw new APIError('save failed',500,{code:'api.backup_hold_save_failed',...hold({auto_backup_hold_persistence:'error'})})}});
  f.ctx.A.cancelManagedTask(JOB);await f.submit();assert.match(f.workflow.holdStatus(),/holdRetry:/);const count=f.gets.length;
  f.S.devices[0]=phone({autoBackupHold:true,autoBackupHoldPersistence:'saved',native:{backup_state:'stopped'}});
  assert.doesNotMatch(f.workflow.holdStatus(),/holdRetry:|设备状态重读失败|任务正在停止/);assert.equal(f.gets.length,count);f.workflow.dispose();
});
test('hold persistence failure is accepted stop, keeps retry on failed refresh, and never resubmits',async()=>{
  const f=fixture({tasks:[task()],get:route=>{if(route==='devices')throw new Error('fixture read failure')},send:()=>{throw new APIError('save failed',500,{code:'api.backup_hold_save_failed',...hold({auto_backup_hold_persistence:'error'})})}});
  f.ctx.A.cancelManagedTask(JOB);await f.submit();
  assert.equal(f.posts.length,1);assert.ok(f.effects.some(x=>x[0]==='toast'&&x[1].includes('停止请求已接受，但暂缓设置未可靠保存')));
  const html=f.workflow.holdStatus();assert.match(html,/holdRetry:/);assert.match(html,/重启后可能失效/);assert.match(html,/设备状态重读失败/);assert.equal(f.effects.filter(x=>x[0]==='fail').length,0);f.workflow.dispose();
});
for(const detail of [hold({backup_job_id:'wrong',auto_backup_hold_persistence:'error'}),hold({auto_backup_hold:false,auto_backup_hold_persistence:'error'}),hold({auto_backup_hold_persistence:'saved'})])test('unbound save failure never claims an accepted stop '+JSON.stringify(detail),async()=>{
  const f=fixture({tasks:[task()],send:()=>{throw new APIError('unbound fixture',500,{code:'api.backup_hold_save_failed',...detail})}});f.ctx.A.cancelManagedTask(JOB);await f.submit();
  assert.ok(f.last.querySelector('[data-error]').textContent.includes('unbound fixture'));assert.equal(f.effects.filter(x=>x[0]==='toast').length,0);assert.equal(f.workflow.holdStatus(),'');f.workflow.dispose();
});
test('fresh task identity/warning changes and finished tasks block writes',async()=>{
  for(const fresh of [task({deviceId:OTHER}),task({storageMode:'in_place'}),task({state:'succeeded',canStop:false})]){
    const f=fixture({tasks:[task()],get:route=>route===`tasks/${JOB}`?fresh:undefined});f.ctx.A.cancelManagedTask(JOB);await f.submit();assert.equal(f.posts.length,0);f.workflow.dispose();
  }
});
test('non-backup cancellation stays with caller; cancelling task has no new confirmation',()=>{
  const restore=task({kind:'restore'}),f=fixture({tasks:[restore]});f.ctx.A.cancelManagedTask(JOB);assert.deepEqual(f.effects,[['fallback',JOB]]);assert.equal(f.sheets.length,0);
  f.S.tasks=[task({state:'cancelling'})];f.ctx.A.cancelManagedTask(JOB);assert.equal(f.sheets.length,0);f.workflow.dispose();
});
test('double confirmation is serialized and a device switch during preflight cannot mutate',async()=>{
  const wait=deferred(),f=fixture({tasks:[task()],get:route=>route===`tasks/${JOB}`?wait.promise:undefined});f.ctx.A.cancelManagedTask(JOB);
  const first=f.submit();await f.submit();assert.equal(f.gets.length,1);f.S.dev=OTHER;wait.resolve(task());await first;assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('late result after identity generation/user replacement is discarded, including late 401',async()=>{
  for(const reject of [false,true]){
    const wait=deferred(),f=fixture({tasks:[task()],send:()=>wait.promise});f.ctx.A.cancelManagedTask(JOB);const first=f.submit();await tick();
    f.S.user={id:'new-user'};f.S.identityGeneration++;
    if(reject)wait.reject(new APIError('late identity',401));else wait.resolve(hold());await first;
    assert.equal(f.gets.filter(x=>x==='devices').length,0);assert.equal(f.effects.filter(x=>['toast','fail'].includes(x[0])).length,0);f.workflow.dispose();
  }
});

for(const mode of ['auto','usb','network'])test('main connection policy saves only '+mode+' and works offline',async()=>{
  const previous=mode==='network'?'auto':'network',settings={connectionMode:previous,schedule:{enabled:true,transport:'auto'},storage:{nativePath:'/synthetic'}};
  const f=fixture({settings,device:phone({connected:false,connection:'none'}),send:(_route,body)=>({...settings,...body})});
  await f.ctx.A.connectionMode(ID);assert.equal(f.posts.length,0);const select=f.last.querySelector('[data-connection-mode]');select.value=mode;
  assert.match(f.last.textContent,/不改备份计划和保存位置/);await f.submit();
  assert.deepEqual(f.posts,[{route:`devices/${ID}/settings`,body:{connectionMode:mode},method:'PUT'}]);
  assert.equal(f.S.set.connectionMode,mode);assert.deepEqual(f.S.set.schedule,settings.schedule);assert.deepEqual(f.S.set.storage,settings.storage);
  assert.equal(f.effects.filter(x=>x[0]==='toast').length,1);f.workflow.dispose();
});
test('main entry displays loaded mode, remains available offline and USB-only disables wireless preparation',async()=>{
  const f=fixture({settings:{connectionMode:'usb'},device:phone({connected:false})}),{S,P}=appPages(f);
  Object.assign(S,{dev:ID,loaded:true,devices:f.S.devices,setDev:ID,set:f.S.set});
  assert.ok(P.set()[1].includes(f.workflow.connectionModeLabel({connectionMode:'usb'})));assert.match(P.set()[1],/go:workflowConnections/);
  assert.match(f.workflow.connectionStatus(),/retryWiFi:[^"]+" disabled/);
  f.S.devices[0]=phone();f.ctx.A.retryWiFi(ID);assert.equal(f.sheets.length,0);assert.equal(f.posts.length,0);
  f.S.set.connectionMode='network';assert.ok(f.workflow.connectionStatus().includes(f.workflow.connectionModeLabel({connectionMode:'network'})));f.workflow.dispose();
});
test('connection refresh reads settings but never overwrites a modal draft or writes automatically',async()=>{
  const f=fixture({settings:{connectionMode:'auto'}});await f.ctx.OPEN.workflowConnections();
  assert.ok(f.gets.includes(`devices/${ID}/settings`));await f.ctx.A.connectionMode(ID);
  const select=f.last.querySelector('[data-connection-mode]');select.value='usb';await f.ctx.A.connectionRefresh(ID);
  assert.equal(select.value,'usb');assert.equal(f.posts.length,0);assert.equal(f.S.set.connectionMode,'auto');f.workflow.dispose();
});
test('main mode rejects malformed options and saved values without success or replacing effective settings',async()=>{
  for(const response of [{connectionMode:'network'},{connectionMode:'wifi'},{},new Error('synthetic failed readback')]){
    const f=fixture({settings:{connectionMode:'auto'},send:()=>{if(response instanceof Error)throw response;return response}});
    await f.ctx.A.connectionMode(ID);const select=f.last.querySelector('[data-connection-mode]');select.value='wifi';await f.submit();assert.equal(f.posts.length,0);
    select.value='usb';await f.submit();assert.equal(f.posts.length,1);assert.equal(f.S.set.connectionMode,'auto');
    assert.equal(f.last.querySelector('[data-error]').hidden,false);assert.equal(f.effects.filter(x=>x[0]==='toast').length,0);f.workflow.dispose();
  }
});
test('main own busy, late busy, changed preference and backend rejection cannot switch or stop tasks',async()=>{
  const busy=fixture({tasks:[task()]});await busy.ctx.A.connectionMode(ID);assert.equal(busy.sheets.length,0);assert.match(busy.workflow.connectionStatus(),/connectionMode:[^"]+" disabled/);busy.workflow.dispose();
  for(const late of ['task','setting','backend']){
    let reads=0;const f=fixture({settings:{connectionMode:'auto'},get:route=>{
      if(late==='task'&&route==='tasks/live')return {items:[task()]};
      if(late==='setting'&&route.endsWith('/settings'))return {connectionMode:++reads>1?'network':'auto'};
    },send:()=>{throw new APIError('synthetic busy',409)}});
    await f.ctx.A.connectionMode(ID);f.last.querySelector('[data-connection-mode]').value='usb';await f.submit();
    assert.equal(f.posts.length,late==='backend'?1:0);assert.equal(f.effects.filter(x=>x[0]==='toast').length,0);assert.ok(f.posts.every(p=>p.route.endsWith('/settings')));f.workflow.dispose();
  }
});
test('another device task does not block main preference, and an old sheet cannot write to the new device',async()=>{
  const f=fixture({tasks:[task({deviceId:OTHER})],settings:{connectionMode:'auto'},send:(_route,body)=>body});
  await f.ctx.A.connectionMode(ID);f.last.querySelector('[data-connection-mode]').value='usb';await f.submit();assert.equal(f.S.set.connectionMode,'usb');
  await f.ctx.A.connectionMode(ID);f.last.querySelector('[data-connection-mode]').value='network';f.S.dev=OTHER;await f.submit();assert.equal(f.posts.length,1);
  f.S.set={connectionMode:'network'};f.S.setDev=OTHER;assert.ok(f.workflow.connectionStatus().includes(f.workflow.connectionModeLabel({connectionMode:'network'})));f.workflow.dispose();
});
test('main device/identity changes discard late opening, preflight, success and failures',async()=>{
  for(const phase of ['opening','preflight','write'])for(const change of ['device','identity','roundtrip'])for(const failure of [false,true]){
    const wait=deferred();let reads=0;const f=fixture({settings:{connectionMode:'auto'},get:route=>{
      if(route.endsWith('/settings')){reads++;if(phase==='opening'||phase==='preflight'&&reads===2)return wait.promise;}
    },send:()=>wait.promise});
    let work=f.ctx.A.connectionMode(ID);if(phase!=='opening'){await work;f.last.querySelector('[data-connection-mode]').value='usb';work=f.submit();}await tick();
    if(change==='identity'){f.S.identityGeneration++;f.S.user={id:'replacement'};}else {f.S.dev=OTHER;f.S.set={connectionMode:'network'};f.S.setDev=OTHER;if(change==='roundtrip'){f.S.dev=ID;f.S.deviceGeneration=1;f.S.set={connectionMode:'auto'};f.S.setDev=ID;}}
    const before=f.S.set;if(failure)wait.reject(new APIError('late error',401));else wait.resolve({connectionMode:phase==='write'?'usb':'auto'});await work;
    assert.equal(f.S.set,before);assert.equal(f.posts.length,phase==='write'?1:0);assert.equal(f.effects.filter(x=>['toast','fail'].includes(x[0])).length,0);f.workflow.dispose();
  }
});
test('late settings refresh cannot overwrite a newly confirmed connection preference',async()=>{
  const wait=deferred();let reads=0;const f=fixture({settings:{connectionMode:'auto'},get:route=>route.endsWith('/settings')&&++reads===1?wait.promise:undefined,send:(_route,body)=>({...f.S.set,...body})});
  const refreshing=f.ctx.A.connectionRefresh(ID);await tick();await f.ctx.A.connectionMode(ID);f.last.querySelector('[data-connection-mode]').value='usb';await f.submit();
  assert.equal(f.S.set.connectionMode,'usb');wait.resolve({connectionMode:'auto'});await refreshing;assert.equal(f.S.set.connectionMode,'usb');assert.equal(f.posts.length,1);f.workflow.dispose();
});
test('late connection refresh errors after switching devices are discarded',async()=>{
  const wait=deferred(),f=fixture({get:route=>route.endsWith('/settings')?wait.promise:undefined});const work=f.ctx.A.connectionRefresh(ID);await tick();
  f.S.dev=OTHER;f.S.set={connectionMode:'network'};f.S.setDev=OTHER;wait.reject(new APIError('late refresh',401));await work;
  assert.equal(f.S.set.connectionMode,'network');assert.equal(f.effects.filter(x=>['toast','fail'].includes(x[0])).length,0);f.workflow.dispose();
});
test('main mode double-submit performs one write and failed readback can be explicitly re-read',async()=>{
  const wait=deferred();let actual='auto';const f=fixture({settings:{connectionMode:'auto'},get:route=>route.endsWith('/settings')?{connectionMode:actual}:undefined,send:()=>wait.promise});
  await f.ctx.A.connectionMode(ID);f.last.querySelector('[data-connection-mode]').value='usb';const pending=f.submit();await tick();await f.submit();assert.equal(f.posts.length,1);
  actual='usb';wait.reject(new Error('synthetic readback lost'));await pending;assert.equal(f.S.set.connectionMode,'auto');f.close();await f.ctx.A.connectionRefresh(ID);assert.equal(f.S.set.connectionMode,'usb');assert.equal(f.posts.length,1);f.workflow.dispose();
});

// Exact classic hold model, stale version admission, and resume != transmission.
for(const persistence of ['saved','error','pending',null])test('hold buttons reflect real persistence '+persistence,()=>{
  const f=fixture({device:phone({autoBackupHold:true,autoBackupHoldPersistence:persistence})}),html=f.workflow.holdStatus();
  assert.match(html,/不会续传或立即开始备份/);assert.equal(/holdRetry:/.test(html),persistence==='error');
  assert.equal(/data-a="backupResume:[^"]+" disabled/.test(html),persistence==='pending');f.workflow.dispose();
});
test('missing hold version and stopping task disable resume; terminal state overrides stale cancelling task',()=>{
  const f=fixture({device:phone({autoBackupHold:true,autoBackupHoldVersion:' ',native:{backup_state:'stopping'}})});
  assert.match(f.workflow.holdStatus(),/缺少暂缓状态标识/);assert.match(f.workflow.holdStatus(),/backupResume:[^"]+" disabled/);
  f.S.devices[0]=phone({autoBackupHold:true,backupJobId:JOB,native:{backup_state:'running'}});f.S.tasks=[task({state:'cancelling'})];assert.match(f.workflow.holdStatus(),/任务正在停止/);
  f.S.devices[0].native.backup_state='stopped';assert.doesNotMatch(f.workflow.holdStatus(),/任务正在停止/);f.workflow.dispose();
});
for(const action of ['backupResume','holdRetry'])test(action+' uses an observed hold version and only existing device control route',async()=>{
  const retry=action==='holdRetry';const f=fixture({device:phone({autoBackupHold:true,autoBackupHoldPersistence:'error'}),send:()=>hold({backup_state:'stopped',auto_backup_hold:retry})});
  f.ctx.A[action](ID+':'+JOB);assert.equal(f.posts.length,0);await f.submit();
  assert.deepEqual(f.posts,[{route:`devices/${ID}/${retry?'hold-retry':'resume'}`,body:{holdVersion:JOB},method:'POST'}]);assert.ok(f.gets.includes('devices'));assert.equal(f.posts.some(x=>x.route.endsWith('/backup')),false);f.workflow.dispose();
});
test('stale hold version, stop-in-flight and resume-save failure do not lose retry',async()=>{
  const f=fixture({device:phone({autoBackupHold:true}),get:route=>route==='devices'?{items:[phone({autoBackupHold:true,autoBackupHoldVersion:'new'})]}:undefined});
  f.ctx.A.backupResume(ID+':'+JOB);await f.submit();assert.equal(f.posts.length,0);f.workflow.dispose();
  const g=fixture({device:phone({autoBackupHold:true}),send:()=>{throw new APIError('hold save failed',500,{code:'api.backup_hold_save_failed',...hold({auto_backup_hold_persistence:'error'})})},get:route=>route==='devices'?{items:[phone({autoBackupHold:true,autoBackupHoldPersistence:'error'})]}:undefined});
  g.ctx.A.backupResume(ID+':'+JOB);await g.submit();assert.match(g.workflow.holdStatus(),/holdRetry:/);assert.equal(g.last.querySelector('[data-error]').hidden,false);g.workflow.dispose();
});

// Pending policy renders only genuine policy/operation fields; retries retain
// the saved target, never run preview/apply, and never invent configuration.
test('policy admission is disabled until GET confirms true can_edit_policy',async()=>{
  const f=fixture();assert.equal(f.workflow.policyState().disabled,true);await f.workflow.refreshPolicy();assert.equal(f.workflow.policyState().disabled,false);
  assert.match(f.workflow.policyStatus(),/保留版本数/);assert.doesNotMatch(f.workflow.policyStatus(),/progress|百分比|settings_saved|cleanup_state|新设置/);f.workflow.dispose();
});
test('a background policy refresh keeps the shown status text and buttons unchanged',async()=>{
  const f=fixture(),first=f.workflow.refreshPolicy();assert.match(f.workflow.policyStatus(),/正在读取…/);await first;
  const settled=f.workflow.policyStatus();assert.doesNotMatch(settled,/正在读取…/);
  const again=f.workflow.refreshPolicy();assert.equal(f.workflow.policyStatus(),settled);await again;assert.equal(f.workflow.policyStatus(),settled);f.workflow.dispose();
});
for(const state of ['running','failed','interrupted'])test('saved target policy pending '+state,async()=>{
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?policy({can_retry_policy:state!=='running',can_edit_policy:false,policy_operation:{id:'real-id',state,settings_saved:true,cleanup_state:'pending',error_code:state==='failed'?'<fixture-error>':''}}):undefined});
  await f.workflow.refreshPolicy();assert.equal(f.workflow.policyState().pending,true);assert.equal(f.workflow.policyState().disabled,true);
  const status=f.workflow.policyStatus();assert.match(status,/新设置[\s\S]*已保存/);assert.match(status,/旧版本清理[\s\S]*等待清理/);assert.doesNotMatch(status,/settings_saved|cleanup_state|error_code/);
  if(state==='failed')assert.match(status,/失败原因[\s\S]*&lt;fixture-error&gt;/);f.workflow.dispose();
});
test('policy retry confirms saved target/deletion and GETs current state before POST',async()=>{
  let running=false;const saved=policy({can_retry_policy:true,can_edit_policy:false,policy_operation:{id:'old-id',state:'failed',cleanup_state:'pending',settings_saved:true}});
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?running?policy({busy:true,can_edit_policy:false,policy_operation:{state:'running',cleanup_state:'pending',settings_saved:true}}):saved:undefined,
    send:()=>{running=true;return {policy:{count:3,enabled:true},operation:{id:'new-id',state:'running',cleanup_state:'pending',settings_saved:true}}}});
  await f.workflow.refreshPolicy();f.ctx.A.policyRetry(ID);assert.match(f.last.textContent,/删除后无法撤销/);assert.equal(f.posts.length,0);await f.submit();
  assert.deepEqual(f.posts,[{route:`devices/${ID}/history-policy-retry`,body:{},method:'POST'}]);assert.equal(f.workflow.policyState().pending,true);assert.equal(f.workflow.policyState().disabled,true);f.workflow.dispose();
});
test('busy or changed target policy prevents retry; GET failure retains disabled state',async()=>{
  for(const change of [policy({busy:true,can_retry_policy:false,can_edit_policy:false}),policy({policy:{enabled:false,count:1},can_retry_policy:true,can_edit_policy:false,policy_operation:{state:'interrupted'}})]){
    let count=0;const f=fixture({get:route=>route.endsWith('/history-policy-status')?++count===1?policy({can_retry_policy:true,can_edit_policy:false,policy_operation:{state:'interrupted'}}):change:undefined});
    await f.workflow.refreshPolicy();f.ctx.A.policyRetry(ID);await f.submit();assert.equal(f.posts.length,0);f.workflow.dispose();
  }
  const f=fixture({get:route=>{if(route.endsWith('/history-policy-status'))throw new Error('fixture GET failed')}});await assert.rejects(f.workflow.refreshPolicy());assert.equal(f.workflow.policyState().disabled,true);assert.match(f.workflow.policyStatus(),/fixture GET failed/);f.workflow.dispose();
});
test('accepted policy retry stays pending when follow-up status read fails',async()=>{
  let accepted=false;const f=fixture({get:route=>{if(route.endsWith('/history-policy-status')){if(accepted)throw new Error('fixture offline');return policy({can_retry_policy:true,can_edit_policy:false,policy_operation:{state:'interrupted'}})}},send:()=>{accepted=true;return {policy:{enabled:true,count:3},operation:{state:'running',cleanup_state:'pending',settings_saved:true}}}});
  await f.workflow.refreshPolicy();f.ctx.A.policyRetry(ID);await f.submit();assert.equal(f.posts.length,1);assert.equal(f.workflow.policyState().pending,true);assert.equal(f.workflow.policyState().disabled,true);assert.match(f.workflow.policyStatus(),/fixture offline/);f.workflow.dispose();
});

const moreSource=await readFile(new URL('../webui/js/more.js',import.meta.url),'utf8');
function nextEncryptionFixture(get){
  const f=fixture({device:phone({encrypted:null,usbEncryptionReady:true}),get});
  const context=vm.createContext({...f.ctx,readNativeOperation,nativeOperationMessage,top:()=>f.S.st.at(-1),message:e=>e.message,run:fn=>fn(),deviceKind:()=> 'iPhone',encryptionUnavailable:d=>!d.connected?'USB disconnected':'',isIdentityError:e=>e?.status===401});
  const start=moreSource.indexOf('  let encryptionOperation='),end=moreSource.indexOf('  // 恢复：',start);
  vm.runInContext(moreSource.slice(start,end),context);
  f.setOperation=op=>{context.operation=op;vm.runInContext('encryptionOperation=operation;',context)};
  return f;
}
for(const encrypted of [true,false,null])test('next encryption page explicitly reads only selected phone and survives status-only polling: '+encrypted,async()=>{
  const f=nextEncryptionFixture(route=>route===`devices/${ID}/encryption-status`?{encrypted}:undefined);
  await f.ctx.OPEN.encrypt();assert.deepEqual(f.gets,[`devices/${ID}/encryption-status`]);
  const label=encrypted===true?'已开启':encrypted===false?'未开启':'未确认';assert.match(f.ctx.P.encrypt()[1],new RegExp('当前状态：'+label));
  f.S.devices=f.S.devices.map(d=>({...d,encrypted:null}));assert.match(f.ctx.P.encrypt()[1],new RegExp('当前状态：'+label));
  assert.equal(f.posts.length,0);assert.equal(f.S.devices[0].encrypted,null);f.workflow.dispose();
});
for(const change of ['identity','device','ownership','leave','disconnect','reconnect'])test('next encryption page rejects late evidence after '+change,async()=>{
  const wait=deferred(),f=nextEncryptionFixture(route=>route.endsWith('/encryption-status')?wait.promise:undefined);
  const opening=f.ctx.OPEN.encrypt();await tick();
  if(change==='identity')f.S.identityGeneration++;
  else if(change==='device')f.S.dev=OTHER;
  else if(change==='ownership')f.S.devices[0]={...f.S.devices[0],ownershipVersion:1};
  else if(change==='leave')f.S.st.push({n:'set'});
  else {f.S.devices[0]={...f.S.devices[0],connected:false,connection:'offline',usbEncryptionReady:false};f.ctx.P.encrypt();if(change==='reconnect')f.S.devices[0]={...f.S.devices[0],connected:true,connection:'usb',usbEncryptionReady:true};}
  wait.resolve({encrypted:true});await opening;assert.match(f.ctx.P.encrypt()[1],/当前状态：未确认/);assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('settings page keeps retention editable while a history policy is busy or pending and shows no policy progress entry',async()=>{
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?policy({busy:true,can_retry_policy:true,policy_operation:{state:'running',cleanup_state:'pending'}}):undefined});
  await f.workflow.refreshPolicy();assert.equal(f.workflow.policyState().disabled,true);
  const p=appPages(f);Object.assign(p.S,{dev:ID,devices:f.S.devices,setDev:ID,set:{...f.S.set,backupPolicy:'history',retention:3,native:{historyPolicyPending:true}}});
  const html=p.P.set()[1];
  assert.match(html,/保留数量/);assert.match(html,/data-a="keep:-1"(?! disabled)/);assert.match(html,/data-a="keep:1"(?! disabled)/);
  assert.doesNotMatch(html,/历史策略状态|workflowPolicy|正在应用|点按查看|预览/);
  assert.match(html,/保存后立即生效；超出保留数量的旧版本在下次备份成功后清理。/);
  p.S.set={...p.S.set,backupPolicy:'latest'};const single=p.P.set()[1];
  assert.match(single,/仅保留当前/);assert.match(single,/已有的历史版本会保留，可在备份记录里查看和管理。/);assert.doesNotMatch(single,/清理|保留数量/);
  f.workflow.dispose();
});
test('settings page locks the retention number only when the backend explicitly forbids editing',async()=>{
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?policy({can_edit_policy:false}):undefined});
  await f.workflow.refreshPolicy();
  const p=appPages(f);Object.assign(p.S,{dev:ID,devices:f.S.devices,setDev:ID,set:{...f.S.set,backupPolicy:'history',retention:3}});
  const html=p.P.set()[1];
  assert.match(html,/data-a="keep:-1" disabled/);assert.match(html,/data-a="keep:1" disabled/);f.workflow.dispose();
});
test('periodic policy reads retain the confirmed mode and controls without a render flip',async()=>{
  let wait=null;
  const f=fixture({get:route=>route.endsWith('/history-policy-status')&&wait?wait.promise:undefined});
  await f.workflow.refreshPolicy();
  const p=appPages(f);Object.assign(p.S,{dev:ID,devices:f.S.devices,setDev:ID,set:f.S.set});
  const before=p.P.set()[1];assert.equal(f.workflow.policyState().disabled,false);
  wait=deferred();const reading=f.workflow.refreshPolicy();await tick();
  assert.equal(f.workflow.policyState().disabled,false);assert.equal(p.P.set()[1],before);
  wait.resolve(policy());await reading;assert.equal(p.P.set()[1],before);
  f.workflow.dispose();
});

test('new encryption page read supersedes a late former read without false state or stuck reading',async()=>{
  const first=deferred(),second=deferred();let reads=0;
  const f=nextEncryptionFixture(route=>route.endsWith('/encryption-status')?++reads===1?first.promise:second.promise:undefined);
  const old=f.ctx.OPEN.encrypt(),fresh=f.ctx.OPEN.encrypt();second.resolve({encrypted:false});await fresh;
  first.resolve({encrypted:true});await old;assert.match(f.ctx.P.encrypt()[1],/当前状态：未开启/);assert.doesNotMatch(f.ctx.P.encrypt()[1],/正在检测/);f.workflow.dispose();
});
test('failed next encryption refresh clears old evidence and can recover via the real endpoint',async()=>{
  let fail=false;const f=nextEncryptionFixture(route=>{if(route.endsWith('/encryption-status')){if(fail)throw new Error('synthetic read failure');return {encrypted:true}}});
  await f.ctx.OPEN.encrypt();assert.match(f.ctx.P.encrypt()[1],/当前状态：已开启/);
  fail=true;await f.ctx.A.encrefresh();assert.match(f.ctx.P.encrypt()[1],/当前状态：未确认/);assert.match(f.ctx.P.encrypt()[1],/synthetic read failure/);
  fail=false;await f.ctx.A.encrefresh();assert.match(f.ctx.P.encrypt()[1],/当前状态：已开启/);f.workflow.dispose();
});

for(const encrypted of [true,false,null])test('completed encryption operation re-reads actual state rather than inferring success: '+encrypted,async()=>{
  const op={udid:ID,operation_id:'op-'+'a'.repeat(32),kind:'encryption',state:'running',started_at:'2026-12-03T00:00:00Z'};
  const f=nextEncryptionFixture(route=>route.endsWith('/operations/'+op.operation_id)?{...op,state:'succeeded',completed_at:'2026-12-03T00:01:00Z'}:route.endsWith('/encryption-status')?{encrypted}:undefined);
  f.S.st.push({n:'encrypt'});f.setOperation(op);await f.ctx.A.encresult();
  assert.deepEqual(f.gets,[`devices/${ID}/operations/${op.operation_id}`,`devices/${ID}/encryption-status`]);
  assert.match(f.ctx.P.encrypt()[1],new RegExp('当前状态：'+(encrypted===true?'已开启':encrypted===false?'未开启':'未确认')));assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('encryption operation readback ignores late status after identity changes',async()=>{
  const wait=deferred(),op={udid:ID,operation_id:'op-'+'a'.repeat(32),kind:'encryption',state:'running',started_at:'2026-12-03T00:00:00Z'};
  const f=nextEncryptionFixture(route=>route.endsWith('/operations/'+op.operation_id)?{...op,state:'succeeded',completed_at:'2026-12-03T00:01:00Z'}:route.endsWith('/encryption-status')?wait.promise:undefined);
  f.S.st.push({n:'encrypt'});f.setOperation(op);const reading=f.ctx.A.encresult();await tick();f.S.identityGeneration++;
  wait.resolve({encrypted:true});await reading;assert.match(f.ctx.P.encrypt()[1],/当前状态：未确认/);assert.equal(f.posts.length,0);f.workflow.dispose();
});

// Native pair is asynchronous device state; Wi-Fi is synchronous readback.
for(const stage of ['status','settings','devices','tasks/live'])test('pairing can leave during '+stage+' without late submission',async()=>{
  for(const dismiss of ['button','backdrop','escape']){
    const wait=deferred(),f=fixture({device:phone({paired:false,pairingState:'failed'}),get:route=>route===stage||route.endsWith('/'+stage)?wait.promise:undefined});
    f.ctx.A.retryPair(ID);const submit=f.submit();await tick();
    assert.equal(f.last.querySelector('[data-close]').disabled,false);
    assert.equal(f.last.querySelector('[data-close]').textContent,'返回');
    if(dismiss==='button')f.close();else if(dismiss==='backdrop')f.last.querySelector('.bk').onclick();else f.last.onkeydown({key:'Escape',preventDefault(){}});
    assert.equal(f.last.isConnected,false);f.ctx.A.retryPair(ID);assert.equal(f.sheets.length,1,'closing must not release a pending action');
    const count=f.gets.length;
    wait.resolve(stage==='status'?f.S.status:stage==='settings'?f.S.set:stage==='devices'?{items:f.S.devices}:{items:[]});
    await submit;await f.submit();assert.equal(f.posts.length,0);assert.equal(f.gets.length,count,'closed preflight must stop further reads');
    assert.equal(f.sheets.length,1);assert.equal(f.effects.some(x=>x[0]==='toast'),false);f.workflow.dispose();
  }
});
for(const outcome of ['accepted','lost','rejected'])test('leaving an in-flight pair keeps admission and handles '+outcome+' without reopening',async()=>{
  const wait=deferred();let sent=false;
  const f=fixture({device:phone({paired:false,pairingState:'failed'}),get:route=>route==='devices'&&sent?{items:[phone({paired:false,pairingState:'checking'})]}:undefined,send:()=>{sent=true;return wait.promise}});
  f.ctx.A.retryPair(ID);const submit=f.submit();await tick();assert.equal(f.posts.length,1);
  f.close();f.ctx.A.retryPair(ID);await f.submit();assert.equal(f.sheets.length,1);assert.equal(f.posts.length,1);
  if(outcome==='accepted')wait.resolve({pairing_state:'checking'});
  else wait.reject(outcome==='lost'?new Error('synthetic lost reply'):new APIError('synthetic rejection',409));
  await submit;await f.submit();assert.equal(f.posts.length,1);assert.equal(f.sheets.length,1);assert.equal(f.last.isConnected,false);
  assert.equal(f.effects.some(x=>['toast','fail'].includes(x[0])),false);
  if(outcome!=='rejected'){f.ctx.A.retryPair(ID);assert.equal(f.sheets.length,1,'accepted/uncertain pair must not be resubmitted');}
  f.workflow.dispose();
});
test('Wi-Fi and destructive confirmations still refuse busy dismissal',async()=>{
  for(const action of ['wifi','cancel']){
    const wait=deferred(),f=fixture({tasks:action==='cancel'?[task()]:[],get:route=>(action==='cancel'?route===`tasks/${JOB}`:route==='status')?wait.promise:undefined,send:()=>action==='cancel'?hold():{wifi_state:'enabled',wifi_enabled:true}});
    if(action==='cancel')f.ctx.A.cancelManagedTask(JOB);else f.ctx.A.retryWiFi(ID);
    const submit=f.submit();await tick();assert.equal(f.last.querySelector('[data-close]').disabled,true);
    f.close();f.last.querySelector('.bk').onclick();f.last.onkeydown({key:'Escape',preventDefault(){}});assert.equal(f.last.isConnected,true);
    wait.resolve(action==='cancel'?task():f.S.status);await submit;f.workflow.dispose();
  }
});

test('production status adapter leaves home and pairing polls independent of a slow unrelated encryption read',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const wait=deferred(),calls=[];let state='failed';
  const adapter=createNativeAPI({origin:'https://fixture.invalid',fetch:async(input,options)=>{
    const route=new URL(input).pathname;calls.push(route);
    if(route===`/api/encryption-status/${OTHER}`)return new Response(JSON.stringify(await wait.promise));
    if(route===`/api/pair/${ID}`){state='checking';return new Response(JSON.stringify({pairing_state:'checking'}));}
    if(route==='/api/status')return new Response(JSON.stringify({devices:[{udid:ID,name:'Pair target',conn:'usb',presence_known:true,online:true,pairing_state:state,operations_available:state==='paired'},{udid:OTHER,conn:'usb',presence_known:true,online:true,pairing_state:'paired',operations_available:true}],connection_services:[{connection:'usb',health:'healthy',recovery:'idle'}]}));
    throw new Error('Unexpected fixture route '+route);
  }});adapter.setCSRF('fixture-csrf');
  let encryptionDone=false;const encryption=adapter.api(`devices/${OTHER}/encryption-status`).then(value=>{encryptionDone=true;return value});
  const S={devices:[],backups:[],dev:ID},overview=vm.createContext({S,t,isIdentityError:()=>false,applyCurrentFacts:()=>{},loadCurrentFacts:()=>{},api:route=>['devices','status'].includes(route)?adapter.api(route):Promise.resolve({items:[],count:0})});
  vm.runInContext(appSection('async function loadOverview(','// The current backup')+'\nglobalThis.load=loadOverview;',overview);
  const f=fixture({device:phone({paired:false,pairingState:'failed'}),get:route=>['devices','status'].includes(route)?adapter.api(route):undefined,send:(route,body)=>adapter.mutate(route,body)});
  try{
    let homeDone=false;const home=overview.load().then(()=>homeDone=true);await tick();assert.equal(homeDone,true);await home;
    assert.equal(S.devices.length,2);assert.equal(S.devices[1].encrypted,null);assert.equal(encryptionDone,false);
    f.ctx.A.retryPair(ID);let pairDone=false;const pair=f.submit().then(()=>pairDone=true);await tick();assert.equal(pairDone,true);await pair;
    assert.equal(f.S.devices[0].pairingState,'checking');assert.equal(encryptionDone,false);
    state='paired';context.mock.timers.tick(1500);await tick();assert.equal(f.S.devices[0].pairingState,'paired');assert.equal(encryptionDone,false);
    assert.equal(f.posts.length,1);assert.deepEqual(calls.filter(x=>x.startsWith('/api/encryption-status/')),[`/api/encryption-status/${OTHER}`]);
  }finally{wait.resolve({online:true,will_encrypt:true});await encryption;f.workflow.dispose()}
});
for(const action of ['retryPair','retryWiFi'])test(action+' respects USB, availability and task mutex, without automatic writes',()=>{
  const pair=action==='retryPair';for(const extra of [{connection:'network'},{connected:false},{backingUp:true},{deletionPending:true}]){
    const f=fixture({device:phone({paired:!pair,pairingState:pair?'failed':'paired',...extra})});f.ctx.A[action](ID);assert.equal(f.sheets.length,0);assert.equal(f.posts.length,0);f.workflow.dispose();
  }
  const f=fixture({device:phone({paired:!pair,pairingState:pair?'failed':'paired'}),tasks:[task()]});f.ctx.A[action](ID);assert.equal(f.sheets.length,0);f.workflow.dispose();
});
test('late active backup admission blocks Wi-Fi preparation',async()=>{
  const f=fixture({get:route=>route==='tasks/live'?{items:[task()]}:undefined});f.ctx.A.retryWiFi(ID);assert.equal(f.posts.length,0);await f.submit();assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('pairing acceptance polls device state and a missing/unknown result never means success',async()=>{
  for(const state of ['paired','unknown']){
    let submitted=false;const f=fixture({device:phone({paired:false,pairingState:'failed'}),get:route=>route==='devices'&&submitted?{items:[phone({paired:state==='paired',pairingState:state})]}:undefined,
      send:()=>{submitted=true;return {pairing_state:'checking'}}});
    f.ctx.A.retryPair(ID);await f.submit();assert.deepEqual(f.posts,[{route:`devices/${ID}/pair`,body:{},method:'POST'}]);
    if(state==='unknown'){assert.match(f.workflow.connectionStatus(),/配对状态尚未确认/);f.ctx.A.retryPair(ID);assert.equal(f.sheets.length,1)}f.workflow.dispose();
  }
});
test('wifi accepted readback never fabricates operation/task or claims Wi-Fi online',async()=>{
  const f=fixture({send:()=>({wifi_state:'enabled',wifi_enabled:true})});f.ctx.A.retryWiFi(ID);assert.match(f.last.textContent,/准备成功不代表已经无线连接/);await f.submit();
  assert.deepEqual(f.posts,[{route:`devices/${ID}/wifi-setup`,body:{},method:'POST'}]);assert.equal(f.S.tasks.length,0);assert.equal(f.S.devices[0].connection,'usb');assert.equal(f.gets.some(x=>x.includes('/operations/')),false);f.workflow.dispose();
});
test('network-ambiguous connection write requires re-read rather than duplicate submission',async()=>{
  const f=fixture({send:()=>{throw new Error('fixture lost reply')}});f.ctx.A.retryWiFi(ID);await f.submit();f.close();f.ctx.A.retryWiFi(ID);assert.equal(f.sheets.length,1);
  await f.ctx.A.connectionRefresh(ID);f.ctx.A.retryWiFi(ID);assert.equal(f.sheets.length,2);assert.equal(f.posts.length,1);f.workflow.dispose();
});

for(const initial of [false,true])test('independent restore permission '+initial+' reads settings and requires confirmation before the sole PUT',async()=>{
  const f=fixture({settings:{restoreEnabled:initial,native:{}},send:(route,body)=>({restoreEnabled:body.restoreEnabled,native:{}})});
  await f.ctx.A.allowRestore(ID);assert.equal(f.posts.length,0);assert.ok(f.gets.includes(`devices/${ID}/settings`));assert.match(f.last.textContent,initial?/不会停止已开始的还原/:/不会开始还原/);
  await f.submit();assert.deepEqual(f.posts,[{route:`devices/${ID}/settings`,body:{restoreEnabled:!initial},method:'PUT'}]);assert.equal(f.S.set.restoreEnabled,!initial);assert.equal(f.posts.some(x=>x.route.startsWith('restore')),false);f.workflow.dispose();
});
test('restore state change, failed read and active task cannot silently alter permission',async()=>{
  let n=0;const f=fixture({get:route=>route.endsWith('/settings')?{restoreEnabled:++n>1}:undefined});await f.ctx.A.allowRestore(ID);await f.submit();assert.equal(f.posts.length,0);f.workflow.dispose();
  const g=fixture({get:route=>{if(route.endsWith('/settings'))throw new Error('fixture settings failed')}});await g.ctx.A.allowRestore(ID);assert.equal(g.posts.length,0);assert.equal(g.sheets.length,0);assert.equal(g.effects.filter(x=>x[0]==='fail').length,1);g.workflow.dispose();
  const h=fixture({tasks:[task()]});await h.ctx.A.allowRestore(ID);assert.equal(h.gets.length,0);assert.equal(h.posts.length,0);h.workflow.dispose();
});
test('caller reset invalidates an in-flight permission read without opening a sheet',async()=>{
  const wait=deferred(),f=fixture({get:route=>route.endsWith('/settings')?wait.promise:undefined});const opening=f.ctx.A.allowRestore(ID);await tick();f.workflow.reset();wait.resolve({restoreEnabled:false});await opening;assert.equal(f.sheets.length,0);f.workflow.dispose();
});

// Use the production protocol adapter over synthetic fetch to verify the
// actual /backup-resume /backup-hold-retry /pair /wifi-setup /policy-retry paths.
test('production adapter sends native hold/pair/Wi-Fi/history routes with exact real fields',async()=>{
  const calls=[];const adapter=createNativeAPI({origin:'http://fixture.invalid',getCookie:()=>'',fetch:async(url,options)=>{
    const route=new URL(url).pathname,body=options.body?JSON.parse(options.body):null;calls.push({route,method:options.method,body});
    let data;if(route.endsWith('/resume')||route.endsWith('/hold-retry'))throw new Error('Adapter failed to map native route');
    if(route===`/api/backup-resume/${ID}`)data=hold({auto_backup_hold:false,backup_state:'stopped'});
    else if(route===`/api/backup-hold-retry/${ID}`)data=hold({backup_state:'stopped'});
    else if(route===`/api/pair/${ID}`)data={pairing_state:'checking'};
    else if(route===`/api/wifi-setup/${ID}`)data={wifi_state:'enabled',wifi_enabled:true};
    else if(route===`/api/backup-history/${ID}/policy-retry`)data={policy:{enabled:true,count:3},operation:{state:'running',settings_saved:true,cleanup_state:'pending'}};
    else throw new Error('Unexpected synthetic fetch '+route);
    assert.equal(options.credentials,'same-origin');assert.equal(options.headers['X-IPhoneBackup-CSRF'],'fixture-csrf');return new Response(JSON.stringify(data),{status:200});
  }});adapter.setCSRF('fixture-csrf');
  await adapter.mutate(`devices/${ID}/resume`,{holdVersion:JOB});await adapter.mutate(`devices/${ID}/hold-retry`,{holdVersion:JOB});await adapter.mutate(`devices/${ID}/pair`,{});await adapter.mutate(`devices/${ID}/wifi-setup`,{});await adapter.mutate(`devices/${ID}/history-policy-retry`,{});
  assert.deepEqual(calls.map(x=>[x.route,x.body]),[[`/api/backup-resume/${ID}`,{hold_version:JOB}],[`/api/backup-hold-retry/${ID}`,{hold_version:JOB}],[`/api/pair/${ID}`,{}],[`/api/wifi-setup/${ID}`,{}],[`/api/backup-history/${ID}/policy-retry`,{}]]);
});

test('pairing timer polls only GET, and terminal state releases pending admission',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let submitted=false,reads=0;
  const f=fixture({device:phone({paired:false,pairingState:'failed'}),get:route=>{
    if(route==='devices'&&submitted)return {items:[phone({paired:++reads>1,pairingState:reads>1?'paired':'checking'})]};
  },send:()=>{submitted=true;return {pairing_state:'checking'}}});
  f.ctx.A.retryPair(ID);await f.submit();assert.match(f.workflow.connectionStatus(),/正在检查配对/);
  context.mock.timers.tick(1500);await tick();assert.equal(reads,2);assert.equal(f.posts.length,1);assert.equal(f.S.devices[0].pairingState,'paired');f.workflow.dispose();
});
test('policy status page polls GET to completion, never applies or retries automatically',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const f=fixture({get:route=>route.endsWith('/history-policy-status')?++reads===1?policy({busy:true,can_edit_policy:false,policy_operation:{state:'running',cleanup_state:'pending'}}):policy({policy_operation:{state:'succeeded',cleanup_state:'not_needed',settings_saved:true}}):undefined});
  await f.ctx.OPEN.workflowPolicy();assert.equal(f.workflow.policyState().pending,true);
  context.mock.timers.tick(1000);await tick();assert.equal(reads,2);assert.equal(f.workflow.policyState().disabled,false);assert.equal(f.posts.length,0);f.workflow.dispose();
});
test('Wi-Fi failure maps actual error code without treating readback failure as enabled',async()=>{
  const f=fixture({send:()=>{throw new APIError('raw readback_failed',502,{wifi_state:'readback_failed',code:'readback_failed'})}});
  f.ctx.A.retryWiFi(ID);await f.submit();assert.match(f.last.querySelector('[data-error]').textContent,/无法确认手机是否已启用无线/);assert.match(f.last.querySelector('[data-error]').textContent,/readback_failed/);assert.equal(f.S.devices[0].wifiPrepared,undefined);f.workflow.dispose();
});
test('production adapter binds /backup-stop to the exact task and preserves 500 hold-save evidence',async()=>{
  const calls=[],details={...hold({auto_backup_hold_persistence:'error'}),error:true,error_code:'api.backup_hold_save_failed'};
  const adapter=createNativeAPI({origin:'http://fixture.invalid',fetch:async(url,options)=>{
    const route=new URL(url).pathname;calls.push({route,method:options.method,body:options.body?JSON.parse(options.body):null});
    if(route===`/api/backup-job/${JOB}/events`)return new Response(JSON.stringify({job:{id:JOB,udid:ID,operation:'backup',state:'running',backup_storage_mode:'history',source:'manual'},events:[],has_more:false}),{status:200});
    if(route===`/api/backup-stop/${ID}`)return new Response(JSON.stringify(details),{status:500});throw new Error('Unexpected fixture fetch '+route);
  }});adapter.setCSRF('fixture-csrf');
  await assert.rejects(adapter.mutate(`tasks/${JOB}/cancel`,{}),error=>error.status===500&&error.code==='api.backup_hold_save_failed'&&error.details.backup_job_id===JOB&&error.details.auto_backup_hold===true);
  assert.deepEqual(calls.filter(x=>x.method==='POST'),[{route:`/api/backup-stop/${ID}`,method:'POST',body:{job_id:JOB}}]);
});

// Timeout recovery uses synthetic GET evidence only; no policy write is admitted.
const policyReadRoute=`devices/${ID}/history-policy-status`;
const policyTimeoutNotice='状态读取超时，稍后自动刷新；已开始的后台任务不会因此取消。';
const requestTimeoutNotice='请求超时，请重新读取状态；不要重复提交操作。';
const policyTimeout=()=>new APIError('Request cancelled or timed out.',0,{code:'aborted'});
const advanceTimers=async(context,ms)=>{context.mock.timers.tick(ms);await tick()};
function appErrorFixture(options){
  const f=fixture(options),Element=f.root.constructor,query=f.root.querySelectorAll.bind(f.root);
  f.root.append=s=>{s.parent=f.root;f.root.children.push(s);f.sheets.push(s)};
  f.root.querySelectorAll=selector=>selector==='.shw:not(.off)'?query('.shw').filter(s=>!s.classList.contains('off')):query(selector);
  const context=vm.createContext({SC:f.root,t,esc,isIdentityError,requestAnimationFrame:fn=>fn(),lock:()=>{},
    revealSheet:s=>{f.root.append(s);return s},
    el:(tag,cls,html)=>{const e=new Element(tag);if(cls)e.classList.add(cls);if(html!=null)e.innerHTML=html;e.dataset={};for(const b of e.querySelectorAll('button'))b.dataset={i:b.attrs['data-i']};return e},
    // Keep the closed DOM attached, as during the real closing animation.
    shut:s=>s.classList.add('off'),workflow:{reset:()=>{f.effects.push(['workflow-reset']);f.workflow.reset()}},
    archives:{reset:()=>f.effects.push(['archives-reset'])},location:{assign:url=>f.effects.push(['redirect',url])}});
  vm.runInContext(appSection('const errorText=','const THEMES=')+appSection('function alertx(','function pick(')+appSection('function fail(','function locked(')+'\nglobalThis.appErrors={appFail:fail,appRun:run,alertx,errorText};',context);
  return Object.assign(f,context.appErrors);
}

test('policy polling recovers automatically after consecutive timeouts with 5-second retries then 1-second running reads',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const running=()=>policy({busy:true,can_edit_policy:false,policy_operation:{state:'running',cleanup_state:'pending',settings_saved:true}});
  const replies=[running(),policyTimeout(),policyTimeout(),running(),policy({policy_operation:{state:'succeeded',cleanup_state:'not_needed',settings_saved:true}})];
  const f=fixture({get:route=>{if(route===policyReadRoute){const reply=replies[reads++];assert.ok(reply,'no polling beyond the terminal reply');if(reply instanceof Error)throw reply;return reply}}});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();assert.equal(reads,1);assert.equal(f.workflow.policyState().pending,true);
  await advanceTimers(context,999);assert.equal(reads,1);await advanceTimers(context,1);assert.equal(reads,2);
  assert.ok(f.workflow.policyStatus().includes(policyTimeoutNotice));assert.equal(f.workflow.policyState().pending,true);
  await advanceTimers(context,4999);assert.equal(reads,2);await advanceTimers(context,1);assert.equal(reads,3);
  assert.ok(f.workflow.policyStatus().includes(policyTimeoutNotice));
  await advanceTimers(context,4999);assert.equal(reads,3);await advanceTimers(context,1);assert.equal(reads,4);
  assert.equal(f.workflow.policyStatus().includes(policyTimeoutNotice),false);assert.equal(f.workflow.policyState().pending,true);
  await advanceTimers(context,999);assert.equal(reads,4);await advanceTimers(context,1);assert.equal(reads,5);
  assert.match(f.workflow.policyStatus(),/历史策略已应用/);await advanceTimers(context,30000);assert.equal(reads,5);
  assert.deepEqual(f.gets,[...Array(5).fill(policyReadRoute),`devices/${ID}/settings`]);assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

test('an initial policy timeout stays inline without fail and recovers on the first automatic retry',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const f=appErrorFixture({get:route=>{if(route===policyReadRoute){if(++reads===1)throw policyTimeout();return policy()}}});context.after(()=>f.workflow.dispose());
  await f.appRun(()=>f.ctx.OPEN.workflowPolicy());
  assert.equal(reads,1);assert.ok(f.ctx.P.workflowPolicy()[1].includes(policyTimeoutNotice));assert.equal(f.workflow.policyState().disabled,true);
  assert.doesNotMatch(f.ctx.P.workflowPolicy()[1],/Request cancelled or timed out|请求超时，请重新读取状态/);assert.equal(f.sheets.length,0);
  await advanceTimers(context,4999);assert.equal(reads,1);await advanceTimers(context,1);assert.equal(reads,2);
  assert.equal(f.workflow.policyState().disabled,false);assert.equal(f.workflow.policyStatus().includes(policyTimeoutNotice),false);
  assert.equal(f.sheets.length,0);assert.equal(f.effects.some(x=>['fail','workflow-reset','redirect'].includes(x[0])),false);assert.deepEqual(f.posts,[]);
});

for(const kind of ['timeout','ordinary 403'])test('manual policy refresh keeps '+kind+' only in the page without a global fail',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let failing=false;
  const failure=kind==='timeout'?policyTimeout():new APIError('synthetic directory permission denied',403,{code:'permission_denied'});
  const f=fixture({get:route=>{if(route===policyReadRoute&&failing)throw failure}});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();const confirmed=f.workflow.policyState().data;failing=true;await f.ctx.A.policyRefresh(ID);
  assert.equal(f.workflow.policyState().data,confirmed);assert.equal(f.workflow.policyState().disabled,true);
  assert.ok(f.ctx.P.workflowPolicy()[1].includes(kind==='timeout'?policyTimeoutNotice:failure.message));assert.doesNotMatch(f.ctx.P.workflowPolicy()[1],/Request cancelled or timed out/);
  assert.equal(f.effects.some(x=>x[0]==='fail'),false);assert.equal(f.sheets.length,0);assert.deepEqual(f.posts,[]);
});

test('policy retries retain the error and disabled controls until both status and settings reads succeed, then clear timeout rendering',async context=>{
  const status=deferred(),settings=deferred();let phase='ready';
  const f=fixture({get:route=>{
    if(route===policyReadRoute){if(phase==='timeout')throw policyTimeout();if(phase==='retry')return status.promise;if(phase==='network')throw new APIError('synthetic non-timeout retry error',0,{code:'network_error'})}
    if(route===`devices/${ID}/settings`&&phase==='retry')return settings.promise;
  }});context.after(()=>f.workflow.dispose());
  await f.workflow.refreshPolicy();phase='timeout';await f.ctx.A.policyRefresh(ID);const shown=f.workflow.policyStatus();assert.ok(shown.includes(policyTimeoutNotice));
  phase='retry';const reading=f.workflow.refreshPolicy();assert.equal(f.workflow.policyStatus(),shown);assert.equal(f.workflow.policyState().disabled,true);
  status.resolve(policy({policy:{enabled:true,count:4}}));await tick();
  assert.equal(f.gets.at(-1),`devices/${ID}/settings`);assert.equal(f.workflow.policyState().data.policy.count,4);
  assert.ok(f.workflow.policyStatus().includes(policyTimeoutNotice));assert.equal(f.workflow.policyState().disabled,true);
  settings.resolve({...f.S.set});await reading;assert.equal(f.workflow.policyState().disabled,false);
  assert.doesNotMatch(f.workflow.policyStatus(),/状态读取超时|请求超时|synthetic non-timeout retry error/);
  phase='network';await f.ctx.A.policyRefresh(ID);assert.match(f.workflow.policyStatus(),/synthetic non-timeout retry error/);assert.equal(f.workflow.policyStatus().includes(policyTimeoutNotice),false);
  assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

for(const state of ['idle','succeeded','failed','interrupted'])test('policy polling stops at terminal '+state+' even when retry remains available',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const retry=['failed','interrupted'].includes(state);
  const f=fixture({get:route=>route===policyReadRoute?++reads===1?policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}}):policy({can_edit_policy:!retry,can_retry_policy:retry,policy_operation:{state,cleanup_state:retry?'pending':'not_needed',settings_saved:true}}):undefined});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();await advanceTimers(context,1000);assert.equal(reads,2);assert.equal(f.workflow.policyState().data.policy_operation.state,state);
  await advanceTimers(context,30000);assert.equal(reads,2);assert.deepEqual(f.gets,[policyReadRoute,policyReadRoute,`devices/${ID}/settings`]);assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

for(const change of ['device','leave','dispose'])test('policy polling stops after '+change+' with a queued retry or an in-flight read',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  for(const outcome of ['running','timeout'])for(const phase of ['queued','reading']){
    const wait=deferred();let reads=0;
    const f=fixture({get:route=>{if(route===policyReadRoute){if(++reads>1)return wait.promise;if(outcome==='timeout')throw policyTimeout();return policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}})}}});
    try{
      await f.ctx.OPEN.workflowPolicy();if(phase==='reading'){await advanceTimers(context,outcome==='timeout'?5000:1000);assert.equal(reads,2)}
      if(change==='device')f.S.dev=OTHER;else if(change==='leave')f.S.st.push({n:'set'});else f.workflow.dispose();
      if(phase==='reading'){if(outcome==='timeout')wait.reject(policyTimeout());else wait.resolve(policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}}));await tick()}
      await advanceTimers(context,30000);assert.equal(reads,phase==='reading'?2:1);assert.equal(f.gets.every(route=>route===policyReadRoute),true);
      assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
    }finally{f.workflow.dispose()}
  }
});

test('resuming the policy page restarts GET after a timeout retry was stopped while away',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const f=fixture({get:route=>{if(route===policyReadRoute){if(++reads===1)throw policyTimeout();return reads===2?policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}}):policy()}}});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();f.S.st.push({n:'set'});await advanceTimers(context,5000);assert.equal(reads,1);
  f.S.st.pop();assert.equal(typeof f.ctx.RESUME.workflowPolicy,'function');await f.ctx.RESUME.workflowPolicy();assert.equal(reads,2);assert.equal(f.workflow.policyStatus().includes(policyTimeoutNotice),false);
  await advanceTimers(context,1000);assert.equal(reads,3);await advanceTimers(context,30000);assert.equal(reads,3);assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

for(const [label,status,code] of [['401',401,''],['403 identity changed',403,'account_identity_changed']]){
  test('policy '+label+' propagates from opening and resuming to the real app fail reset',async context=>{
    context.mock.timers.enable({apis:['setTimeout']});
    for(const entry of ['open','resume']){
      const failure=new APIError('synthetic identity failure',status,{code});
      const f=appErrorFixture({get:route=>{if(route===policyReadRoute)throw failure}});
      try{
        if(entry==='resume')f.S.st.push({n:'workflowPolicy'});
        await assert.rejects(entry==='open'?f.ctx.OPEN.workflowPolicy():f.ctx.RESUME.workflowPolicy(),error=>error===failure);
        assert.equal(f.effects.some(x=>x[0]==='fail'),false);f.appFail(failure);
        assert.equal(f.effects.filter(x=>x[0]==='workflow-reset').length,1);assert.equal(f.effects.filter(x=>x[0]==='archives-reset').length,1);
        assert.deepEqual(f.effects.filter(x=>x[0]==='redirect'),[['redirect','/login']]);assert.equal(f.sheets.length,0);assert.equal(f.workflow.policyState().data,null);
        await advanceTimers(context,30000);assert.deepEqual(f.gets,[policyReadRoute]);assert.deepEqual(f.posts,[]);
      }finally{f.workflow.dispose()}
    }
  });
  test('policy '+label+' from timers and manual refresh still reaches fail, clears cached state and cancels polling',async context=>{
    context.mock.timers.enable({apis:['setTimeout']});
    for(const entry of ['timer','manual']){
      let failing=false;const failure=new APIError('synthetic identity failure',status,{code});
      const f=fixture({get:route=>{if(route===policyReadRoute){if(failing)throw failure;return policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}})}}});
      try{
        await f.ctx.OPEN.workflowPolicy();assert.equal(f.workflow.policyState().data.policy.count,3);failing=true;
        if(entry==='timer')await advanceTimers(context,1000);else await f.ctx.A.policyRefresh(ID);
        assert.deepEqual(f.effects.filter(x=>x[0]==='fail'),[['fail',failure]]);assert.equal(f.workflow.policyState().data,null);assert.equal(f.workflow.policyState().disabled,true);
        await advanceTimers(context,30000);assert.deepEqual(f.gets,[policyReadRoute,policyReadRoute]);assert.deepEqual(f.posts,[]);assert.equal(f.sheets.length,0);
      }finally{f.workflow.dispose()}
    }
  });
}

test('app alertx returns its connected DOM and its existing close button still invokes the callback',context=>{
  const f=appErrorFixture();context.after(()=>f.workflow.dispose());let closed=0;
  const s=f.alertx('Synthetic title','Synthetic message',[['好',()=>closed++]]);
  assert.equal(s,f.last);assert.equal(s.isConnected,true);assert.equal(s.classList.contains('shw'),true);assert.match(s.textContent,/Synthetic message/);
  s.querySelector('button').onclick();assert.equal(closed,1);assert.equal(s.classList.contains('off'),true);
});

test('app fail deduplicates separate errors with the same status, code and rendered text while still open',context=>{
  const f=appErrorFixture();context.after(()=>f.workflow.dispose());
  f.appFail(new APIError('synthetic unavailable',503,{code:'network_error'}));const first=f.last;
  f.appFail(new APIError('synthetic unavailable',503,{code:'network_error'}));
  assert.equal(f.sheets.length,1);assert.equal(first.isConnected,true);assert.equal(first.classList.contains('off'),false);assert.equal(f.root.querySelectorAll('.shw:not(.off)').length,1);
  assert.deepEqual(JSON.parse(first.dataset.errorKey),[503,'network_error','synthetic unavailable']);
});

for(const field of ['status','code','text'])test('app fail does not deduplicate a different '+field+' or forget an earlier open error',context=>{
  const f=appErrorFixture();context.after(()=>f.workflow.dispose());
  const first=()=>new APIError('synthetic unavailable',503,{code:'network_error'});
  const different=()=>new APIError(field==='text'?'synthetic different failure':'synthetic unavailable',field==='status'?502:503,{code:field==='code'?'read_failed':'network_error'});
  f.appFail(first());f.appFail(different());assert.equal(f.sheets.length,2);assert.notEqual(f.sheets[0].dataset.errorKey,f.sheets[1].dataset.errorKey);
  f.appFail(first());f.appFail(different());assert.equal(f.sheets.length,2);assert.equal(f.root.querySelectorAll('.shw:not(.off)').length,2);
});

test('app fail can show the same error again after closing, even before the old DOM is removed',context=>{
  const f=appErrorFixture();context.after(()=>f.workflow.dispose());const error=()=>new APIError('synthetic unavailable',503,{code:'network_error'});
  f.appFail(error());const closed=f.last;closed.querySelector('button').onclick();assert.equal(closed.isConnected,true);assert.equal(closed.classList.contains('off'),true);
  f.appFail(error());const fresh=f.last;assert.notEqual(fresh,closed);assert.equal(f.sheets.length,2);assert.equal(f.root.querySelectorAll('.shw:not(.off)').length,1);
  f.appFail(error());assert.equal(f.sheets.length,2);fresh.remove();f.appFail(error());assert.equal(f.sheets.length,3);assert.equal(f.root.querySelectorAll('.shw:not(.off)').length,1);
});

for(const persisted of [true,false])test('pagehide '+persisted+' resets cached pages but disposes pages that cannot return',context=>{
  const calls=[],listeners=new Map(),S={user:{id:'fixture-user'},st:[{n:'workflowPolicy'}]};
  const setup=vm.createContext({S,window:{addEventListener:(event,fn)=>listeners.set(event,fn)},screenPreview:{clear:()=>calls.push('screen-clear')},workflow:{reset:()=>calls.push('workflow-reset'),dispose:()=>calls.push('workflow-dispose')},archives:{reset:()=>calls.push('archives-reset'),destroy:()=>calls.push('archives-destroy'),update:()=>calls.push('archives-update')},draw:()=>calls.push('draw'),resumePage:()=>calls.push('resume'),poll:()=>calls.push('poll'),screen:()=>calls.push('screen')});
  vm.runInContext(appSection("window.addEventListener('pagehide'", "window.addEventListener('hashchange'"),setup);
  const frame=S.st[0];listeners.get('pagehide')({persisted});
  assert.deepEqual(calls,persisted?['screen-clear','workflow-reset','archives-reset']:['screen-clear','workflow-dispose','archives-destroy']);
  calls.length=0;listeners.get('pageshow')({persisted});
  assert.deepEqual(calls,persisted?['draw','resume','poll','screen','archives-update']:[]);assert.equal(S.st[0],frame);
  calls.length=0;S.user=null;listeners.get('pageshow')({persisted:true});assert.deepEqual(calls,[]);
});

test('a cached policy page can resume after reset without duplicate timers or changing its navigation frame',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let reads=0;
  const f=fixture({get:route=>{if(route===policyReadRoute){reads++;return policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}})}}});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();const frame=f.S.st.at(-1);f.workflow.reset();await advanceTimers(context,5000);assert.equal(reads,1);
  await f.ctx.RESUME.workflowPolicy();assert.equal(reads,2);assert.equal(f.S.st.at(-1),frame);await advanceTimers(context,1000);assert.equal(reads,3);
  await f.ctx.A.policyRefresh(ID);assert.equal(reads,4);await advanceTimers(context,1000);assert.equal(reads,5);assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

test('manual policy timeout after a terminal read schedules recovery without resubmitting',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});let failing=false,reads=0;
  const f=fixture({get:route=>{if(route===policyReadRoute){reads++;if(failing)throw policyTimeout();return policy()}}});context.after(()=>f.workflow.dispose());
  await f.ctx.OPEN.workflowPolicy();failing=true;await f.ctx.A.policyRefresh(ID);assert.equal(reads,2);assert.ok(f.workflow.policyStatus().includes(policyTimeoutNotice));
  failing=false;await advanceTimers(context,5000);assert.equal(reads,3);assert.equal(f.workflow.policyStatus().includes(policyTimeoutNotice),false);
  await advanceTimers(context,10000);assert.equal(reads,3);assert.deepEqual(f.posts,[]);assert.equal(f.effects.some(x=>x[0]==='fail'),false);
});

test('opening policy status reads its own endpoint even when settings have not been loaded',async context=>{
  const f=fixture({get:route=>route===policyReadRoute?policy({busy:true,can_edit_policy:false,policy_operation:{state:'running'}}):undefined});context.after(()=>f.workflow.dispose());
  f.S.set=null;f.S.setDev=null;f.ctx.loadSettings=()=>assert.fail('opening status must not await unrelated settings');
  await f.ctx.OPEN.workflowPolicy();assert.deepEqual(f.gets,[policyReadRoute]);assert.equal(f.workflow.policyState().pending,true);assert.deepEqual(f.posts,[]);
});

test('app timeout errors render the Chinese reread warning instead of raw English and deduplicate by displayed text',context=>{
  const f=appErrorFixture();context.after(()=>f.workflow.dispose());
  assert.equal(f.errorText(policyTimeout()),requestTimeoutNotice);f.appFail(policyTimeout());
  f.appFail(new APIError('A different raw English timeout diagnostic.',0,{code:'aborted'}));
  assert.equal(f.sheets.length,1);assert.ok(f.last.textContent.includes(requestTimeoutNotice));assert.doesNotMatch(f.last.textContent,/Request cancelled or timed out|raw English|A different/);
  assert.deepEqual(JSON.parse(f.last.dataset.errorKey),[0,'aborted',requestTimeoutNotice]);assert.equal(f.errorText(new Error('synthetic ordinary error')),'synthetic ordinary error');
});

// 退出登录：服务端只认请求头里的校验令牌，所以不能用普通表单提交。
function signOutFixture(response){
  const calls=[],visits=[];
  const context=vm.createContext({csrf:'fixture-token',t:text=>text,AbortSignal:{timeout:ms=>({timeout:ms})},location:{assign:url=>visits.push(url)},
    fetch:async(url,options)=>{calls.push({url,options});if(response instanceof Error)throw response;return response}});
  vm.runInContext(appSection('async function signOut(){','async function loadStore(){')+'\nglobalThis.signOut=signOut;',context);
  return {signOut:context.signOut,calls,visits};
}

test('signing out sends the token in the request header and then opens the sign-in page',async()=>{
  const f=signOutFixture({type:'opaqueredirect',ok:false,status:0});await f.signOut();
  assert.equal(f.calls.length,1);assert.equal(f.calls[0].url,'/logout');
  assert.equal(f.calls[0].options.method,'POST');assert.equal(f.calls[0].options.redirect,'manual');assert.equal(f.calls[0].options.credentials,'same-origin');
  assert.equal(f.calls[0].options.headers['X-IPhoneBackup-CSRF'],'fixture-token');assert.equal(f.calls[0].options.body,undefined);
  assert.deepEqual(f.visits,['/login']);
});

test('a rejected or failed sign-out stays on the page and reports why',async()=>{
  const rejected=signOutFixture({type:'basic',ok:false,status:403});
  await assert.rejects(rejected.signOut(),/退出登录没有成功，请刷新页面后重试。/);assert.deepEqual(rejected.visits,[]);
  const offline=signOutFixture(new TypeError('synthetic network failure'));
  await assert.rejects(offline.signOut(),/synthetic network failure/);assert.deepEqual(offline.visits,[]);
});

test('the sign-out action no longer submits a form that the server refuses',()=>{
  assert.match(appSource,/\blogout:\(\)=>signOut\(\)\.catch\(fail\),/);
  assert.doesNotMatch(appSource,/action='\/logout'/);
});

// Execute the latest shared implementation, even before the embedded mirror is synced.
// These synthetic geometry tests do not claim browser or visual acceptance.
const interactionAppSource=await readFile(new URL('../../../../../shared/webui/js/app.js',import.meta.url),'utf8');
const interactionUISource=await readFile(new URL('../../../../../shared/webui/js/ui.js',import.meta.url),'utf8');
function interactionSection(source,from,to){
  const start=source.indexOf(from),end=source.indexOf(to,start);
  assert.ok(start>=0&&end>start,`real source section exists: ${from} -> ${to}`);
  return source.slice(start,end);
}
function interactionEvents(target={}){
  const listeners=new Map();
  return Object.assign(target,{listeners,
    addEventListener(type,fn){if(!listeners.has(type))listeners.set(type,new Set());listeners.get(type).add(fn)},
    removeEventListener(type,fn){listeners.get(type)?.delete(fn)},
    dispatch(type,extra={}){const event={target:this,...extra,type};for(let node=this;node;node=node.parent){event.currentTarget=node;for(const fn of [...(node.listeners?.get(type)||[])])fn(event)}}});
}
function interactionClock(){
  let now=0,id=0;const frames=new Map(),timers=new Map();
  return {frames,timers,
    requestAnimationFrame:fn=>{frames.set(++id,fn);return id},
    setTimeout:(fn,delay=0)=>{timers.set(++id,{fn,at:now+Math.max(0,delay)});return id},
    clearTimeout:key=>timers.delete(key),
    frame(){const jobs=[...frames.values()];frames.clear();jobs.forEach(fn=>fn(now))},
    tick(ms=0){const end=now+ms;let steps=0;for(;;){const next=[...timers].filter(([,job])=>job.at<=end).sort((a,b)=>a[1].at-b[1].at)[0];if(!next)break;assert.ok(++steps<1000,'bounded fake timer work');timers.delete(next[0]);now=next[1].at;next[1].fn()}now=end}};
}
function interactionDOM(){
  const Base=dom();
  const initialize=node=>{
    Object.setPrototypeOf(node,Element.prototype);node.tagName=node.tagName.toUpperCase();
    const classes=new Set((node.attrs.class||'').split(/\s+/).filter(Boolean));
    node.classList={contains:x=>classes.has(x),add:(...xs)=>xs.forEach(x=>classes.add(x)),remove:(...xs)=>xs.forEach(x=>classes.delete(x)),toggle(x,force){const on=force===undefined?!classes.has(x):!!force;on?classes.add(x):classes.delete(x);return on}};
    node.dataset=Object.fromEntries(Object.entries(node.attrs).filter(([key])=>key.startsWith('data-')).map(([key,value])=>[key.slice(5),value]));
    const properties=new Map();node.style={properties,writes:[],setProperty(key,value){properties.set(key,value);this.writes.push([key,value])},getPropertyValue:key=>properties.get(key)||''};
    node.scrollTop=0;node.rect={top:0,bottom:800};node.removeCount=0;node.blurCount=0;node.focusCalls=[];
    node.computed={transitionProperty:'transform',transitionDuration:'0.2s',transitionDelay:'0s'};
    interactionEvents(node);node.children.forEach(initialize);return node;
  };
  class Element extends Base{
    constructor(tag='div',cls=''){super(tag);this.attrs.class=cls;initialize(this)}
    get innerHTML(){return this.html}
    set innerHTML(html){super.innerHTML=html;this.children.forEach(initialize)}
    get parentElement(){return this.parent}
    get ownerDocument(){return this.doc||this.parent?.ownerDocument}
    append(...nodes){for(const node of nodes){if(node.parent)node.parent.children=node.parent.children.filter(x=>x!==node);node.parent=this;this.children.push(node)}}
    contains(node){for(let x=node;x;x=x.parent)if(x===this)return true;return false}
    matches(selector){return selector.split(',').some(part=>{
      let text=part.trim();const excluded=[...text.matchAll(/:not\(([^)]+)\)/g)];if(excluded.some(([,value])=>this.matches(value)))return false;
      text=text.replace(/:not\([^)]+\)/g,'');const tag=text.match(/^[\w-]+/)?.[0];if(tag&&this.tagName!==tag.toUpperCase())return false;
      if([...text.matchAll(/\.([\w-]+)/g)].some(([,name])=>!this.classList.contains(name)))return false;
      return [...text.matchAll(/\[([^\]]+)\]/g)].every(([,name])=>name==='inert'?!!this.inert:Object.hasOwn(this.attrs,name));
    })}
    closest(selector){for(let node=this;node;node=node.parent)if(node.matches(selector))return node;return null}
    querySelectorAll(selector){const found=[];const visit=node=>{for(const child of node.children){if(child.matches(selector))found.push(child);visit(child)}};visit(this);return found}
    getBoundingClientRect(){let scroll=0;for(let node=this.parent;node;node=node.parent)scroll+=node.scrollTop;return {...this.rect,top:this.rect.top-scroll,bottom:this.rect.bottom-scroll}}
    focus(options){this.focusCalls.push(options);if(this.ownerDocument)this.ownerDocument.activeElement=this}
    blur(){this.blurCount++;if(this.ownerDocument?.activeElement===this)this.ownerDocument.activeElement=this.ownerDocument.body}
    remove(){this.removeCount++;super.remove()}
  }
  return Element;
}
function interactionFixture({viewport=true,height=800,offsetTop=0,scale=1}={}){
  const Element=interactionDOM(),clock=interactionClock(),document=interactionEvents(),root=new Element();root.root=true;root.doc=document;document.body=root;document.activeElement=root;
  const SC=new Element('main'),page=new Element('section','pg'),opener=new Element('button');root.append(SC);SC.append(page);page.append(opener);
  const vv=viewport?interactionEvents({height,offsetTop,scale}):null;
  const window=interactionEvents({innerWidth:390,innerHeight:800,visualViewport:vv});
  const context=vm.createContext({window,document,SC,esc,...clock,getComputedStyle:node=>node.computed,
    el:(tag,cls,html)=>{const node=new Element(tag,cls);if(html!=null)node.innerHTML=html;return node}});
  vm.runInContext(interactionSection(interactionUISource,'export function afterTransition(','let dialogVisibilityChanged').replace(/^export /,'')+
    interactionSection(interactionAppSource,'function lock(){','function asheet(')+
    interactionSection(interactionAppSource,'function alertx(','function pick(')+
    interactionSection(interactionAppSource,'const viewport=window.visualViewport;','new ResizeObserver(')+
    '\nglobalThis.interaction={sheet,shut,revealSheet,alertx,afterTransition};',context);
  const f={...context.interaction,Element,clock,document,SC,page,opener,vv,window,
    prop:key=>SC.style.getPropertyValue(key),keyboard:()=>SC.classList.contains('keyboard-open'),
    resize(values={}){if(vv)Object.assign(vv,values);(vv||window).dispatch('resize');clock.frame()},
    form({tag='input',type='text',container='sheet-body',on=true}={}){
      const wrapper=new Element('div',`shw${on?' on':''}`),panel=new Element('div','shp'),form=new Element('form','sheet-form'),body=new Element('div',container),input=new Element(tag);
      input.type=type;input.value='原始输入 <&> 123';input.selectionStart=2;input.selectionEnd=7;input.rect={top:620,bottom:660};body.rect={top:100,bottom:760};
      SC.append(wrapper);wrapper.append(panel);panel.append(form);form.append(body);body.append(input);input.focus();return {wrapper,panel,form,body,input};
    }};
  return f;
}
const transitionListeners=node=>node.listeners.get('transitionend')?.size||0;

test('viewport writes rounded visual height and offsetTop to the screen',()=>{
  const f=interactionFixture({height:799.6,offsetTop:24.6});
  assert.equal(f.prop('--viewport-height'),'800px');assert.equal(f.prop('--viewport-top'),'25px');assert.equal(f.keyboard(),false);
  f.resize({height:760.2,offsetTop:36.4});assert.equal(f.prop('--viewport-height'),'760px');assert.equal(f.prop('--viewport-top'),'36px');assert.equal(f.keyboard(),false);
});

test('viewport keyboard opens only above 120px with text focus and closes on resize or blur',()=>{
  const f=interactionFixture(),{input}=f.form();
  f.resize({height:680});assert.equal(f.keyboard(),false,'exactly 120px is not an open keyboard');
  f.resize({height:679});assert.equal(f.keyboard(),true);assert.equal(f.document.activeElement,input);
  f.resize({height:800});assert.equal(f.keyboard(),false);
  f.resize({height:500});assert.equal(f.keyboard(),true);input.blur();f.document.dispatch('focusout');f.clock.frame();assert.equal(f.keyboard(),false);
  assert.equal(f.prop('--viewport-height'),'500px','visual viewport remains authoritative after blur');
});

test('viewport recognizes textarea and editable content but excludes non-text and outside focus',()=>{
  for(const tag of ['textarea','div']){const f=interactionFixture(),{input}=f.form({tag});input.isContentEditable=tag==='div';f.resize({height:500});assert.equal(f.keyboard(),true,tag)}
  for(const type of ['checkbox','radio','button','submit','reset','file','range','color','hidden']){const f=interactionFixture();f.form({type});f.resize({height:500});assert.equal(f.keyboard(),false,type)}
  const f=interactionFixture(),outside=new f.Element('input');outside.type='text';f.document.body.append(outside);outside.focus();f.resize({height:500});assert.equal(f.keyboard(),false);
});

test('viewport without visualViewport falls back to window geometry and resize baseline',()=>{
  const f=interactionFixture({viewport:false});assert.equal(f.prop('--viewport-height'),'800px');assert.equal(f.prop('--viewport-top'),'0px');
  f.form();f.window.innerHeight=500;f.resize();assert.equal(f.keyboard(),true);assert.equal(f.prop('--viewport-height'),'500px');
  f.window.innerHeight=800;f.resize();assert.equal(f.keyboard(),false);
});

test('viewport merges double resize, scroll and focus notifications into one animation frame',()=>{
  const f=interactionFixture();f.form();const writes=f.SC.style.writes.length;
  f.vv.height=600;f.vv.dispatch('resize');f.vv.height=500;f.vv.offsetTop=20;f.vv.dispatch('resize');f.vv.dispatch('scroll');f.window.dispatch('resize');f.document.dispatch('focusin');f.document.dispatch('focusout');
  assert.equal(f.clock.frames.size,1);assert.equal(f.SC.style.writes.length,writes);
  f.clock.frame();assert.equal(f.SC.style.writes.length,writes+2);assert.equal(f.clock.frames.size,0);assert.equal(f.prop('--viewport-height'),'500px');assert.equal(f.prop('--viewport-top'),'20px');
  f.vv.dispatch('resize');assert.equal(f.clock.frames.size,1,'the next batch is not lost');f.clock.frame();
});

test('viewport reveals focused content by nearest local scroll without altering input or form',()=>{
  const f=interactionFixture(),{input,body,form,panel}=f.form();let value=input.value,writes=0;
  Object.defineProperty(input,'value',{get:()=>value,set:next=>{writes++;value=next}});
  const before={value:input.value,start:input.selectionStart,end:input.selectionEnd,attrs:{...input.attrs},formAttrs:{...form.attrs}};
  f.resize({height:500,offsetTop:20});assert.equal(body.scrollTop,152,'660 - (20 + 500 - 12)');
  assert.equal(form.scrollTop,0);assert.equal(panel.scrollTop,0);assert.equal(f.SC.scrollTop,0);assert.equal(f.page.scrollTop,0);
  assert.deepEqual({value:input.value,start:input.selectionStart,end:input.selectionEnd,attrs:{...input.attrs},formAttrs:{...form.attrs}},before);assert.equal(writes,0);assert.equal(form.style.writes.length,0);
  f.resize();assert.equal(body.scrollTop,152,'already visible content does not keep scrolling');
});

test('viewport scrolls upward locally when focus is above the content safe inset',()=>{
  const f=interactionFixture(),{input,body,form}=f.form();body.scrollTop=100;input.rect={top:160,bottom:190};
  f.resize({height:500});assert.equal(body.scrollTop,48);assert.equal(form.scrollTop,0);assert.equal(input.getBoundingClientRect().top,112);
});

test('viewport supports existing workflow and content scroll containers without page scrolling',()=>{
  for(const container of ['workflow-body','nh-scroll','task-content','fkl','bd']){const f=interactionFixture(),{body,form}=f.form({container});f.resize({height:500});assert.equal(body.scrollTop,172,container);assert.equal(form.scrollTop,0);assert.equal(f.page.scrollTop,0)}
});

test('viewport ignores pinch zoom rather than misclassifying or moving keyboard layout',()=>{
  const f=interactionFixture(),{body}=f.form(),writes=f.SC.style.writes.length;
  f.resize({height:300,offsetTop:80,scale:2});assert.equal(f.keyboard(),false);assert.equal(f.prop('--viewport-height'),'800px');assert.equal(f.prop('--viewport-top'),'0px');assert.equal(body.scrollTop,0);assert.equal(f.SC.style.writes.length,writes);
  f.resize({height:500,offsetTop:0,scale:1});assert.equal(f.keyboard(),true);
  f.resize({height:800,scale:1.5});assert.equal(f.keyboard(),true,'zoom must not toggle an existing keyboard state');assert.equal(f.prop('--viewport-height'),'500px');
});

test('viewport leaves unrevealed sheets and entering pages unscrolled',()=>{
  const f=interactionFixture(),{wrapper,body}=f.form({on:false});f.resize({height:500});assert.equal(f.keyboard(),true);assert.equal(body.scrollTop,0);
  wrapper.classList.add('on');f.resize();assert.equal(body.scrollTop,172);
  const g=interactionFixture();g.page.classList.add('in');const box=new g.Element('div','bd'),input=new g.Element('textarea');g.page.append(box);box.append(input);input.rect={top:620,bottom:660};input.focus();g.resize({height:500});assert.equal(box.scrollTop,0);
});

test('viewport safely handles focus without an eligible local scroll container',()=>{
  const f=interactionFixture(),input=new f.Element('textarea');f.SC.append(input);input.focus();f.resize({height:500});assert.equal(f.keyboard(),true);assert.equal(f.SC.scrollTop,0);assert.equal(input.value,undefined);
});

test('sheet reveal waits for two real frame boundaries and locks the background',()=>{
  const f=interactionFixture();f.opener.focus();const s=f.sheet('<p>内容</p>');
  assert.equal(s.returnFocus,f.opener);assert.equal(s.isConnected,true);assert.equal(s.classList.contains('on'),false);assert.equal(f.SC.classList.contains('lk'),true);assert.equal(f.page.inert,true);assert.equal(s.inert,false);
  f.clock.frame();assert.equal(s.classList.contains('on'),false);f.clock.frame();assert.equal(s.classList.contains('on'),true);assert.equal(f.clock.frames.size,0);
});

test('sheet removed between reveal frames cannot regain its on class',()=>{
  const f=interactionFixture(),s=f.sheet('内容');f.clock.frame();s.remove();f.clock.frame();assert.equal(s.isConnected,false);assert.equal(s.classList.contains('on'),false);
});

test('sheet rapid opening then closing never revives in delayed reveal frames',()=>{
  for(const firstFrame of [false,true]){const f=interactionFixture(),s=f.sheet('内容');if(firstFrame)f.clock.frame();f.shut(s);
    assert.equal(s.classList.contains('off'),true);assert.equal(s.classList.contains('on'),false);assert.equal(s.isConnected,true);assert.equal(f.SC.classList.contains('lk'),false);assert.equal(f.page.inert,false);
    f.clock.frame();f.clock.frame();assert.equal(s.classList.contains('on'),false);f.clock.tick(250);assert.equal(s.isConnected,false);assert.equal(s.removeCount,1);
  }
});

test('sheet shut is idempotent with one transition waiter, removal and focus restoration',()=>{
  const f=interactionFixture();f.opener.focus();const s=f.sheet('内容'),panel=s.querySelector('.shp');f.clock.frame();f.clock.frame();f.shut(s);f.shut(s);f.shut(s);
  assert.equal(transitionListeners(panel),1);assert.equal(f.clock.timers.size,1);panel.dispatch('transitionend',{propertyName:'transform'});
  assert.equal(s.removeCount,1);assert.equal(f.opener.focusCalls.length,2);assert.equal(f.opener.focusCalls[1].preventScroll,true);assert.equal(transitionListeners(panel),0);assert.equal(f.clock.timers.size,0);
  f.shut(s);f.clock.tick(1000);panel.dispatch('transitionend',{propertyName:'transform'});assert.equal(s.removeCount,1);assert.equal(f.opener.focusCalls.length,2);
});

test('sheet close blurs internal focus immediately and restores legal focus only after removal',()=>{
  const f=interactionFixture();f.opener.focus();const s=f.sheet('<input type="text">'),input=s.querySelector('input');input.focus();f.shut(s);
  assert.equal(input.blurCount,1);assert.equal(f.document.activeElement,f.document.body);assert.equal(f.page.inert,false);assert.equal(s.isConnected,true);assert.equal(f.opener.focusCalls.length,1);
  s.querySelector('.shp').dispatch('transitionend',{propertyName:'transform'});assert.equal(s.isConnected,false);assert.equal(f.document.activeElement,f.opener);assert.equal(f.opener.focusCalls[1].preventScroll,true);
});

test('sheet close does not blur focus outside the dialog',()=>{
  const f=interactionFixture(),s=f.sheet('内容');f.opener.focus();f.shut(s);assert.equal(f.opener.blurCount,0);assert.equal(f.document.activeElement,f.opener);f.clock.tick(250);assert.equal(s.removeCount,1);
});

test('sheet close refuses disconnected, inert and off return-focus targets',()=>{
  for(const invalid of ['disconnected','inert','off']){const f=interactionFixture();f.opener.focus();const s=f.sheet('内容');f.shut(s);
    if(invalid==='disconnected')f.opener.remove();else if(invalid==='inert')f.page.inert=true;else f.page.classList.add('off');
    f.clock.tick(250);assert.equal(s.removeCount,1);assert.equal(f.opener.focusCalls.length,1,invalid);
  }
});

test('sheet nested close keeps the underlying dialog locked and restores its now-legal focus',()=>{
  const f=interactionFixture(),first=f.sheet('<button>继续</button>'),button=first.querySelector('button');f.clock.frame();f.clock.frame();button.focus();
  const second=f.sheet('第二层');assert.equal(first.inert,true);f.shut(second);assert.equal(f.SC.classList.contains('lk'),true);assert.equal(f.page.inert,true);assert.equal(first.inert,false);
  f.clock.tick(250);assert.equal(f.document.activeElement,button);assert.equal(first.isConnected,true);assert.equal(second.isConnected,false);
});

test('sheet ignores nested, unrelated out-element, wrapper and non-transform transition events',()=>{
  const f=interactionFixture(),s=f.sheet('<div class="nested"></div>'),panel=s.querySelector('.shp'),nested=s.querySelector('.nested'),out=new f.Element('section','pg out');f.SC.append(out);f.shut(s);
  nested.dispatch('transitionend',{propertyName:'transform'});out.dispatch('transitionend',{propertyName:'transform'});s.dispatch('transitionend',{propertyName:'transform'});panel.dispatch('transitionend',{propertyName:'opacity'});
  assert.equal(s.isConnected,true);assert.equal(s.removeCount,0);assert.equal(transitionListeners(panel),1);
  panel.dispatch('transitionend',{propertyName:'transform'});assert.equal(s.isConnected,false);assert.equal(s.removeCount,1);assert.equal(transitionListeners(panel),0);assert.equal(f.clock.timers.size,0);
});

test('afterTransition fallback uses computed transform duration and delay plus exactly 50ms',()=>{
  const f=interactionFixture(),s=f.sheet('内容'),panel=s.querySelector('.shp');panel.computed={transitionProperty:'opacity, transform',transitionDuration:'9s, 200ms',transitionDelay:'0s, 0.025s'};f.shut(s);
  f.clock.tick(274);assert.equal(s.isConnected,true);f.clock.tick(1);assert.equal(s.isConnected,false);assert.equal(s.removeCount,1);assert.equal(transitionListeners(panel),0);assert.equal(f.clock.timers.size,0);
});

test('afterTransition repeats computed timing lists and accepts all without waiting for other properties',()=>{
  const f=interactionFixture(),panel=new f.Element(),cases=[
    [{transitionProperty:'opacity, transform',transitionDuration:'0.1s',transitionDelay:'20ms, -30ms'},120],
    [{transitionProperty:'all',transitionDuration:'150ms',transitionDelay:'0.02s'},220],
    [{transitionProperty:'opacity, transform',transitionDuration:'8s, 0.2s',transitionDelay:'0.01s'},260]
  ];
  for(const [style,timeout] of cases){panel.computed=style;let calls=0;f.afterTransition(panel,'transform',()=>calls++);f.clock.tick(timeout-1);assert.equal(calls,0);f.clock.tick(1);assert.equal(calls,1);assert.equal(transitionListeners(panel),0)}
});

test('afterTransition reduced-motion zero duration and absent transform finish on the next timer turn',()=>{
  for(const transitionProperty of ['transform','none','opacity']){const f=interactionFixture(),s=f.sheet('内容'),panel=s.querySelector('.shp');panel.computed={transitionProperty,transitionDuration:transitionProperty==='opacity'?'3s':'0s',transitionDelay:'0s'};f.shut(s);
    assert.equal(s.isConnected,true,'zero-motion completion is scheduled, not synchronous');assert.equal(f.clock.timers.size,1);f.clock.tick(0);assert.equal(s.isConnected,false);assert.equal(s.removeCount,1);assert.equal(transitionListeners(panel),0);assert.equal(f.clock.timers.size,0);
  }
});

test('afterTransition transform event finishes once and cancels the computed fallback',()=>{
  const f=interactionFixture(),panel=new f.Element();let calls=0;f.afterTransition(panel,'transform',()=>calls++);
  panel.dispatch('transitionend',{propertyName:'transform'});panel.dispatch('transitionend',{propertyName:'transform'});f.clock.tick(1000);
  assert.equal(calls,1);assert.equal(transitionListeners(panel),0);assert.equal(f.clock.timers.size,0);
});

test('alertx uses the same delayed reveal, lock, blur and transform close lifecycle',()=>{
  const f=interactionFixture();f.opener.focus();let accepted=0;const s=f.alertx('标题 <&>','内容', [['确定',()=>accepted++]]),panel=s.querySelector('.am'),button=s.querySelector('button');
  assert.equal(s.returnFocus,f.opener);assert.equal(s.classList.contains('on'),false);assert.equal(f.page.inert,true);assert.ok(s.textContent.includes('标题 <&>'));
  f.clock.frame();assert.equal(s.classList.contains('on'),false);f.clock.frame();assert.equal(s.classList.contains('on'),true);button.focus();button.onclick();
  assert.equal(accepted,1);assert.equal(button.blurCount,1);assert.equal(s.classList.contains('off'),true);assert.equal(f.page.inert,false);panel.dispatch('transitionend',{propertyName:'transform'});
  assert.equal(s.removeCount,1);assert.equal(f.document.activeElement,f.opener);assert.equal(f.clock.timers.size,0);
});

test('alertx closed before either reveal frame cannot be resurrected',()=>{
  const f=interactionFixture(),s=f.alertx('标题','内容',[['关闭']]);f.shut(s);f.clock.frame();f.clock.frame();assert.equal(s.classList.contains('on'),false);assert.equal(s.classList.contains('off'),true);f.clock.tick(250);assert.equal(s.isConnected,false);assert.equal(s.removeCount,1);
});

// ---- history saving (sealing) ----
import {sealingProgressBrief as sealingBriefForTest} from '../webui/js/task-view.js';
const WORK='e'.repeat(32),ATTEMPT='f'.repeat(32),SEALING_STATES=['queued','running','stopping','paused','failed','data_suspect','discarding'],SEALING_RUNNING=['queued','running','stopping','discarding'];
const seal=(state,extra={})=>({attemptId:ATTEMPT,workId:WORK,jobId:JOB,state,phase:state==='running'?'syncing':'',scannedFiles:0,syncedFiles:0,bytes:0,pendingCount:1,errorCode:'',
  canPause:['queued','running'].includes(state),canRetry:['paused','failed'].includes(state),canDiscard:['failed','data_suspect'].includes(state),updatedAt:'2026-12-24T08:00:00Z',...extra});
const sealingButtons=html=>[...html.matchAll(/<button type="button" class="bt g" data-a="(\w+):[^"]*"( disabled)?>([^<]+)<\/button>/g)].map(m=>[m[1],m[3],!m[2]]);
const shownText=html=>decode(html.replace(/<[^>]*>/g,' '));
const sealingToasts=f=>f.effects.filter(x=>x[0]==='toast').map(x=>x[1]),sealingFails=f=>f.effects.filter(x=>x[0]==='fail').map(x=>x[1]);
const SEALING_BANNED=/sealing|seal\b|封存|事务|[;；]/i,SEALING_CHANGED='整理保存的状态已变化，请刷新后再操作。';
const sealingAway='这一步在 NAS 上进行，不需要连着手机，可以离开此页。完成后才能开始下一次备份。';
const sealingCopy=[
  ['queued',{},'手机上的数据已经传完，正在等待整理保存。','等待中',sealingAway,[['sealingPause','暂停',true]]],
  ['running',{phase:'preparing'},'正在准备整理保存这次备份。','准备',sealingAway,[['sealingPause','暂停',true]]],
  ['running',{phase:''},'正在准备整理保存这次备份。','准备',sealingAway,[['sealingPause','暂停',true]]],
  ['running',{phase:'syncing'},'正在把这次备份写入磁盘。','写入磁盘',sealingAway,[['sealingPause','暂停',true]]],
  ['running',{phase:'verifying'},'正在核对这次备份的文件。','核对文件',sealingAway,[['sealingPause','暂停',true]]],
  ['running',{phase:'publishing',canPause:false},'即将完成，正在登记为历史备份。','登记','这一步很快，不能暂停。',[['sealingRefresh','刷新',true]]],
  ['stopping',{},'正在暂停，写完手头的文件就会停下。','正在暂停','',[['sealingRefresh','刷新',true]]],
  ['paused',{},'整理保存已暂停，传完的数据都还在。','已暂停','点“继续”会从停下的地方接着做。NAS 重启后也会自动继续。完成前不能开始新的备份。',[['sealingResume','继续',true]]],
  ['failed',{errorCode:'api.history_capacity'},'整理保存没有完成，传完的数据还在 NAS 上。','未完成','请按上面的原因处理后点“重试”。不想保留这次备份的话可以丢弃。',[['sealingRetry','重试',true],['sealingDiscard','丢弃',true]]],
  ['data_suspect',{},'整理保存时磁盘写入出错，这份数据可能不完整。','数据可能不完整','请丢弃这份数据，检查磁盘健康和剩余空间后重新备份。',[['sealingDiscard','丢弃',true]]],
  ['discarding',{phase:'discarding'},'正在丢弃这次没有保存成功的备份。','正在丢弃','',[['sealingRefresh','刷新',true]]]
];

test('history saving card shows the plan copy and exactly the allowed buttons in every state',()=>{
  for(const [state,extra,lead,step,detail,buttons] of sealingCopy){
    const f=fixture({device:phone({sealing:seal(state,extra)})}),html=f.workflow.sealingStatus(ID),name=state+':'+(extra.phase??'');
    assert.match(html,/^<section class="workflow-status" role="status" aria-live="polite"><div class="cd">/,name);
    assert.ok(html.includes(`<p class="workflow-lead">${lead}</p>`),name);
    assert.ok(html.includes(`当前步骤<span class="rv">${step}</span>`),name);
    if(detail)assert.ok(html.includes(`<p class="workflow-detail">${detail}</p>`),name);else assert.doesNotMatch(html,/workflow-detail/,name);
    assert.deepEqual(sealingButtons(html),buttons,name);
    assert.ok(buttons.length<=2,'one row never holds more than two buttons');
    // 只有正在写入或核对时才有不确定进度条，其余状态不画进度条。任何状态都没有百分比和剩余时间。
    const moving=state==='running'&&extra.phase!=='publishing';
    assert.equal(html.includes('<span class="pm" data-percent="null"></span>'),moving,name);assert.equal((html.match(/class="pm/g)||[]).length,moving?1:0,name);
    const text=shownText(html);
    assert.doesNotMatch(text,/%|剩余时间|预计|还需/,name);assert.doesNotMatch(text,SEALING_BANNED,name);
    assert.equal(state==='failed',text.includes('没完成的原因'),name);
    f.workflow.dispose();
  }
  const none=fixture();assert.equal(none.workflow.sealingStatus(ID),'');assert.equal(none.workflow.sealingStatus(OTHER),'');none.workflow.dispose();
});

test('history saving buttons follow the backend permissions and never add an operation it did not allow',async()=>{
  // 后端说不行时按钮留在原位但不可点，点击动作也不发请求。
  for(const state of SEALING_STATES){
    const f=fixture({device:phone({sealing:seal(state,{canPause:false,canRetry:false,canDiscard:false})}),send:()=>assert.fail('no request expected')});
    const buttons=sealingButtons(f.workflow.sealingStatus(ID));
    assert.deepEqual(buttons.filter(b=>b[0]!=='sealingRefresh').map(b=>b[2]),buttons.filter(b=>b[0]!=='sealingRefresh').map(()=>false),state);
    for(const action of ['sealingPause','sealingResume','sealingRetry','sealingDiscard'])await f.ctx.A[action](ID);
    assert.deepEqual(f.posts,[]);assert.equal(f.sheets.length,0);assert.deepEqual(f.gets,[]);f.workflow.dispose();
  }
  // 后端把三个权限都给了，界面也只放这个状态本来就有的按钮。
  const all={canPause:true,canRetry:true,canDiscard:true};
  for(const [state,extra,names] of [['queued',{},['暂停']],['running',{},['暂停']],['running',{phase:'publishing'},['刷新']],['stopping',{},['刷新']],['paused',{},['继续']],['failed',{},['重试','丢弃']],['data_suspect',{},['丢弃']],['discarding',{},['刷新']]]){
    const f=fixture({device:phone({sealing:seal(state,{...all,...extra})})});
    assert.deepEqual(sealingButtons(f.workflow.sealingStatus(ID)).map(b=>b[1]),names,state);f.workflow.dispose();
  }
  const publishing=fixture({device:phone({sealing:seal('running',{...all,phase:'publishing'})}),send:()=>assert.fail('publishing cannot be paused')});
  await publishing.ctx.A.sealingPause(ID);assert.deepEqual(publishing.posts,[]);publishing.workflow.dispose();
  // “继续”只属于已暂停，“重试”只属于失败，两个动作不能互相代替。
  const paused=fixture({device:phone({sealing:seal('paused',all)}),send:()=>assert.fail('wrong action')});
  await paused.ctx.A.sealingRetry(ID);await paused.ctx.A.sealingPause(ID);await paused.ctx.A.sealingDiscard(ID);assert.deepEqual(paused.posts,[]);assert.equal(paused.sheets.length,0);paused.workflow.dispose();
  const failed=fixture({device:phone({sealing:seal('failed',all)}),send:()=>assert.fail('wrong action')});
  await failed.ctx.A.sealingResume(ID);await failed.ctx.A.sealingPause(ID);assert.deepEqual(failed.posts,[]);failed.workflow.dispose();
  // 只能操作当前选中的设备。
  const other=fixture({device:phone({sealing:seal('running')}),send:()=>assert.fail('wrong device')});
  await other.ctx.A.sealingPause(OTHER);other.S.dev=OTHER;await other.ctx.A.sealingPause(ID);assert.deepEqual(other.posts,[]);other.workflow.dispose();
});

test('history saving card reports counters without a total, the failure reason and other waiting backups',()=>{
  const card=extra=>{const f=fixture({device:phone({sealing:seal(extra.state||'running',extra)})}),html=f.workflow.sealingStatus(ID);f.workflow.dispose();return html};
  assert.ok(card({scannedFiles:120,syncedFiles:77777,bytes:4096}).includes(`处理进度<span class="rv">已核对 120 个文件 · 已写入 ${bytes(4096)}</span>`));
  assert.doesNotMatch(card({scannedFiles:120,syncedFiles:77777,bytes:4096}),/77777|%/);
  assert.ok(card({scannedFiles:5}).includes('处理进度<span class="rv">已核对 5 个文件</span>'));
  assert.ok(card({bytes:1048576}).includes(`处理进度<span class="rv">已写入 ${bytes(1048576)}</span>`));
  assert.doesNotMatch(card({}),/处理进度/);assert.doesNotMatch(card({state:'paused'}),/处理进度/);
  const reasons={'api.history_capacity':'存储空间不足。清理出空间后重试。','api.history_storage_permission':'备份目录没有写入权限。检查共享文件夹权限后重试。','api.history_unavailable':'历史存储暂时无法访问。确认存储已挂载后重试。'};
  for(const [code,text] of Object.entries(reasons)){const html=card({state:'failed',errorCode:code});assert.ok(html.includes(`没完成的原因<small>${text}</small>`),code);assert.doesNotMatch(shownText(html),/api\./,code)}
  assert.ok(card({state:'failed',errorCode:'api.history_<odd>'}).includes('没完成的原因<small>原因未能识别。可以先重试一次，仍然失败请查看日志。 api.history_&lt;odd&gt;</small>'));
  assert.ok(card({state:'failed',errorCode:''}).includes('没完成的原因<small>原因未能识别。可以先重试一次，仍然失败请查看日志。</small>'));
  assert.ok(card({state:'failed',errorCode:'toString'}).includes('原因未能识别。可以先重试一次，仍然失败请查看日志。 toString'));
  assert.doesNotMatch(card({state:'data_suspect',errorCode:'api.history_capacity'}),/没完成的原因|存储空间不足/);
  assert.ok(card({pendingCount:3}).includes('<p class="workflow-detail">这台设备还有 2 次备份在等待整理保存。</p>'));
  for(const pendingCount of [0,1])assert.doesNotMatch(card({pendingCount}),/这台设备还有/);
});

test('pause, resume and retry of history saving send one request each without a confirmation',async()=>{
  for(const [state,action,route,body,next] of [
    ['running','sealingPause','sealing-pause',{attemptId:ATTEMPT},'stopping'],
    ['queued','sealingPause','sealing-pause',{attemptId:ATTEMPT},'paused'],
    ['paused','sealingResume','sealing-retry',{workId:WORK},'queued'],
    ['failed','sealingRetry','sealing-retry',{workId:WORK},'queued']]){
    const f=fixture({device:phone({sealing:seal(state)}),send:()=>({operation:seal(next)})});
    await f.ctx.A[action](ID);
    assert.deepEqual(f.posts,[{route:`devices/${ID}/${route}`,body,method:'POST'}],state);
    assert.equal(f.sheets.length,0,'no confirmation for '+action);assert.deepEqual(sealingToasts(f),[],'the card itself shows the result');assert.deepEqual(sealingFails(f),[]);
    assert.equal(f.S.devices[0].sealing.state,next,'the card follows the accepted state');
    assert.ok(f.gets.includes('devices')&&f.gets.includes('tasks/live'),'device and tasks are read again');
    f.workflow.dispose();
  }
});

test('a history saving request in flight locks the card and is never sent twice',async()=>{
  const wait=deferred(),f=fixture({device:phone({sealing:seal('running')}),send:()=>wait.promise});
  const first=f.ctx.A.sealingPause(ID);await tick();
  assert.deepEqual(sealingButtons(f.workflow.sealingStatus(ID)),[['sealingPause','暂停',false]]);
  await f.ctx.A.sealingPause(ID);await f.ctx.A.sealingDiscard(ID);assert.equal(f.posts.length,1);
  wait.resolve({operation:seal('stopping',{canPause:false})});await first;
  assert.deepEqual(sealingButtons(f.workflow.sealingStatus(ID)),[['sealingRefresh','刷新',true]]);assert.equal(f.posts.length,1);f.workflow.dispose();
});

test('a refused history saving request re-reads the state, shows the contract sentence and is not repeated',async()=>{
  const sentences={'api.history_pending_work':'上一次备份还没有整理保存完。请先在设备概览里继续或处理它，然后再试。','api.history_sealing_writeback_failed':'整理保存时磁盘写入出错，这份数据可能不完整。请丢弃它，检查磁盘和剩余空间后重新备份。',
    'api.history_sealing_paused':'整理保存已暂停。点“继续”即可接着做。','api.history_sealing_not_discardable':'这次备份现在不能丢弃。只有整理保存失败之后才能丢弃，请刷新后查看当前状态。'};
  for(const [code,sentence] of Object.entries(sentences)){
    const f=fixture({device:phone({sealing:seal('running')}),send:()=>{throw Object.assign(new Error('raw backend text'),{status:409,code})}});
    await f.ctx.A.sealingPause(ID);
    assert.equal(f.posts.length,1);assert.deepEqual(sealingFails(f).map(e=>e.message),[sentence]);assert.deepEqual(sealingToasts(f),[]);
    assert.ok(f.gets.includes('devices'),'state is read again after a refusal');assert.doesNotMatch(sentence,SEALING_BANNED);
    assert.deepEqual(sealingButtons(f.workflow.sealingStatus(ID)),[['sealingPause','暂停',true]],'the lock is released');f.workflow.dispose();
  }
  const other=fixture({device:phone({sealing:seal('paused')}),send:()=>{throw Object.assign(new Error('历史存储暂时无法访问'),{status:503,code:'api.history_unavailable'})}});
  await other.ctx.A.sealingResume(ID);assert.deepEqual(sealingFails(other).map(e=>e.message),['历史存储暂时无法访问'],'other backend messages are shown as sent');assert.equal(other.posts.length,1);other.workflow.dispose();
});

test('discarding always asks first and says what is deleted and whether other backups remain',async()=>{
  const first='将删除这次已经传到 NAS、但还没有保存成功的备份数据。删除后无法恢复。';
  const alone='这台设备目前没有其它已保存的备份。丢弃后 NAS 上将没有这台手机的备份，请尽快重新备份。';
  for(const state of ['failed','data_suspect'])for(const [points,second,absent] of [[undefined,alone,/不受影响/],[[],alone,/不受影响/],[[{state:'normal'},{state:'normal'},{state:'damaged'},null],'这台设备之前保存的 2 个历史备份不受影响。',/没有其它已保存的备份/]]){
    const f=fixture({device:phone({sealing:seal(state)}),get:route=>route.endsWith('/history-policy-status')?policy(points?{points}:{}):undefined,send:()=>({operation:seal('discarding',{canDiscard:false,phase:'discarding'})})});
    await f.ctx.A.sealingDiscard(ID);
    assert.deepEqual(f.posts,[],'nothing is deleted before the confirmation');assert.equal(f.sheets.length,1);
    assert.equal(f.last.querySelector('h3').textContent,'丢弃这次备份？');
    const html=f.last.html,yes=f.last.querySelector('[data-confirm]');
    assert.ok(html.includes(`<p>${first}</p><p>${second}</p>`),state);assert.doesNotMatch(html,absent);
    assert.equal(yes.attrs.class,'bt d','the destructive button uses the existing danger style');assert.equal(yes.textContent,'丢弃');assert.equal(f.last.querySelector('[data-close]').textContent,'取消');
    assert.doesNotMatch(shownText(html.replace(/Phone &lt;&amp;&gt;/,'')),SEALING_BANNED);
    f.close();await tick();assert.deepEqual(f.posts,[],'cancelling deletes nothing');assert.equal(f.S.devices[0].sealing.state,state);
    await f.ctx.A.sealingDiscard(ID);assert.equal(f.sheets.length,2);await f.submit();
    assert.deepEqual(f.posts,[{route:`devices/${ID}/sealing-discard`,body:{workId:WORK},method:'POST'}]);
    assert.deepEqual(sealingToasts(f),[]);assert.deepEqual(sealingFails(f),[]);assert.equal(f.S.devices[0].sealing.state,'discarding');
    assert.equal(f.last.isConnected,false,'the sheet closes once the backend accepts');
    assert.deepEqual(sealingButtons(f.workflow.sealingStatus(ID)),[['sealingRefresh','刷新',true]]);f.workflow.dispose();
  }
});

test('the discard confirmation falls back to the cautious sentence when the history count cannot be read',async()=>{
  const f=fixture({device:phone({sealing:seal('failed')}),get:route=>{if(route.endsWith('/history-policy-status'))throw Object.assign(new Error('unavailable'),{status:503})},send:()=>({operation:seal('discarding')})});
  await f.ctx.A.sealingDiscard(ID);
  assert.equal(f.sheets.length,1);assert.match(f.last.html,/这台设备目前没有其它已保存的备份。/);assert.deepEqual(sealingFails(f),[],'a failed background read does not open an error dialog');assert.deepEqual(f.posts,[]);f.workflow.dispose();
});

test('a discard confirmation that went stale sends nothing and asks for a refresh',async()=>{
  const stale=[
    ['state changed in memory',f=>{f.S.devices[0].sealing=seal('queued')},undefined],
    ['another backup took its place',f=>{f.S.devices[0].sealing=seal('failed',{workId:'d'.repeat(32)})},undefined],
    ['finished meanwhile',f=>{delete f.S.devices[0].sealing},undefined],
    ['fresh read is no longer discardable',()=>{},()=>seal('failed',{canDiscard:false})],
    ['fresh read shows another state',()=>{},()=>seal('running')],
    ['fresh read shows another backup',()=>{},()=>seal('failed',{workId:'d'.repeat(32)})],
    ['fresh read has no pending work',()=>{},()=>null]
  ];
  for(const [name,change,fresh] of stale){
    let armed=false;
    const f=fixture({device:phone({sealing:seal('failed')}),get:route=>route==='devices'&&armed&&fresh?{items:[phone({sealing:fresh()}),phone({id:OTHER,name:'Other'})]}:undefined,send:()=>assert.fail('stale confirmation must not delete: '+name)});
    await f.ctx.A.sealingDiscard(ID);assert.equal(f.sheets.length,1,name);
    armed=true;change(f);await f.submit();
    const error=f.last.querySelector('[data-error]');
    assert.deepEqual(f.posts,[],name);assert.equal(error.textContent,SEALING_CHANGED,name);assert.equal(error.hidden,false,name);assert.deepEqual(sealingFails(f),[],name);
    assert.equal(f.last.isConnected,true,'the sheet stays so the sentence can be read');f.workflow.dispose();
  }
  // 点了“丢弃”到弹层出来之间状态就变了：不弹确认，只提示。
  const early=fixture({device:phone({sealing:seal('failed')}),get:route=>{if(route.endsWith('/history-policy-status')){early.S.devices[0].sealing=seal('queued');return policy()}},send:()=>assert.fail('no request expected')});
  await early.ctx.A.sealingDiscard(ID);assert.equal(early.sheets.length,0);assert.deepEqual(sealingToasts(early),[SEALING_CHANGED]);assert.deepEqual(early.posts,[]);early.workflow.dispose();
  // 弹层开着时换了设备：确认按钮不再起作用。
  const moved=fixture({device:phone({sealing:seal('failed')}),send:()=>assert.fail('no request expected')});
  await moved.ctx.A.sealingDiscard(ID);moved.S.dev=OTHER;await moved.submit();assert.deepEqual(moved.posts,[]);moved.workflow.dispose();
  assert.doesNotMatch(SEALING_CHANGED,SEALING_BANNED);
});

test('a discard refused by the backend keeps the sheet open with the contract sentence',async()=>{
  const f=fixture({device:phone({sealing:seal('failed')}),send:()=>{throw Object.assign(new Error('raw backend text'),{status:409,code:'api.history_sealing_not_discardable'})}});
  await f.ctx.A.sealingDiscard(ID);await f.submit();
  assert.equal(f.posts.length,1);assert.equal(f.last.querySelector('[data-error]').textContent,'这次备份现在不能丢弃。只有整理保存失败之后才能丢弃，请刷新后查看当前状态。');
  assert.equal(f.last.isConnected,true);assert.deepEqual(sealingToasts(f),[]);assert.deepEqual(sealingFails(f),[]);
  assert.equal(f.last.querySelector('[data-confirm]').disabled,false);f.workflow.dispose();
});

test('the history saving page shows the same card, an empty state, and stays quiet when background reads fail',async()=>{
  const f=fixture({device:phone({sealing:seal('paused')})});
  await f.ctx.OPEN.workflowSealing(ID);
  assert.equal(f.S.st.at(-1).n,'workflowSealing');assert.ok(f.gets.includes('devices'));
  const [title,body,options]=f.ctx.P.workflowSealing();
  assert.equal(title,'整理保存');assert.equal(body,f.workflow.sealingStatus(ID));assert.equal(options.back,'概览');
  delete f.S.devices[0].sealing;
  const empty=f.ctx.P.workflowSealing()[1];
  assert.ok(empty.includes('<p class="workflow-lead">这台设备没有等待整理保存的备份。</p>'));assert.deepEqual(sealingButtons(empty),[['sealingRefresh','刷新',true]]);assert.doesNotMatch(shownText(empty),SEALING_BANNED);
  f.workflow.dispose();
  let broken=false;
  const quiet=fixture({device:phone({sealing:seal('running')}),get:route=>{if(broken&&route==='devices')throw Object.assign(new Error('offline'),{status:503})}});
  broken=true;await quiet.ctx.OPEN.workflowSealing(ID);
  assert.deepEqual(sealingFails(quiet),[],'background polling never opens an error dialog');assert.deepEqual(sealingToasts(quiet),[]);
  // 用户自己点“刷新”读不到时才报错。
  quiet.S.st.length=0;await quiet.ctx.A.sealingRefresh(ID);assert.deepEqual(sealingFails(quiet).map(e=>e.message),['offline']);
  quiet.workflow.dispose();
});

test('the history saving page keeps reading only while work is in progress',async()=>{
  const reads=f=>f.gets.filter(route=>route==='devices').length;
  const running=fixture({device:phone({sealing:seal('running')})}),paused=fixture({device:phone({sealing:seal('paused')})});
  await running.ctx.OPEN.workflowSealing(ID);await paused.ctx.OPEN.workflowSealing(ID);
  assert.equal(reads(running),1);assert.equal(reads(paused),1);
  await new Promise(resolve=>setTimeout(resolve,1250));
  assert.ok(reads(running)>=2,'a running state is read again about once per second');assert.equal(reads(paused),1,'a paused state is not polled');
  running.workflow.dispose();paused.workflow.dispose();const after=reads(running);
  await new Promise(resolve=>setTimeout(resolve,1100));assert.equal(reads(running),after,'leaving stops the timer');
});

function sealingApp(device,tasks=[]){
  const f=fixture({device,tasks}),p=appPages(f);
  p.context.sealingProgressBrief=sealingBriefForTest;p.context.toasted=[];p.context.toast=text=>p.context.toasted.push(text);
  Object.assign(p.S,{dev:ID,loaded:true,setDev:ID,set:f.S.set,devices:f.S.devices,tasks});
  vm.runInContext(appSection('function locked(){','let settingsRequest='),p.context);
  return {f,...p,busyDev:id=>vm.runInContext('busyDev',p.context)(id),locked:()=>vm.runInContext('locked()',p.context),toasted:p.context.toasted};
}

test('a device counts as busy exactly while history saving is queued, running, stopping or discarding',()=>{
  for(const state of SEALING_STATES){
    const a=sealingApp(phone({sealing:seal(state)}));
    assert.equal(a.busyDev(ID),SEALING_RUNNING.includes(state),state);assert.equal(a.busyDev(OTHER),false,state);
    // workflow.js 用同一套判定：忙的时候还原权限开关不可点。
    assert.equal(/data-a="allowRestore:[^"]*"[^>]* disabled/.test(a.f.workflow.restoreStatus(a.f.S.devices[0])),SEALING_RUNNING.includes(state),state);
    a.f.workflow.dispose();
  }
  const idle=sealingApp(phone());assert.equal(idle.busyDev(ID),false);idle.f.workflow.dispose();
});

test('pending history saving disables a new backup with the reason and blocks setting changes up front',()=>{
  const reason='先处理下面这次备份的整理保存，才能开始新的备份。',blocked='先处理这次备份的整理保存，再修改此设备的设置。';
  for(const state of SEALING_STATES){
    const a=sealingApp(phone({sealing:seal(state)})),home=a.P.home()[1];
    assert.match(home,/<button class="bt" data-a="backup" disabled>立即备份<\/button>/,state);assert.ok(home.includes(`<small>${reason}</small>`),state);
    assert.ok(home.includes(a.f.workflow.sealingStatus(ID)),'the card is on the overview');
    assert.ok(home.indexOf('class="hc"')<home.indexOf('class="workflow-status"'),'the card sits right below the hero');
    assert.equal(a.locked(),true,state);assert.deepEqual([...a.toasted],[blocked],state);
    assert.doesNotMatch(shownText(home.replace(/Phone &lt;&amp;&gt;/g,'')),/sealing|封存|事务|；/i,state);
    a.f.workflow.dispose();
  }
  const free=sealingApp(phone()),home=free.P.home()[1];
  assert.match(home,/<button class="bt" data-a="backup">立即备份<\/button>/);assert.doesNotMatch(home,/整理保存/);
  assert.equal(free.locked(),false);assert.deepEqual([...free.toasted],[]);free.f.workflow.dispose();
  assert.doesNotMatch(reason+blocked,SEALING_BANNED);
});

test('device card and task lists show history saving as a labelled row without a percentage',()=>{
  const a=sealingApp(phone({sealing:seal('running',{phase:'verifying',scannedFiles:120,bytes:4096})}));
  const cards=a.P.devs()[1];
  assert.match(cards,/整理保存 · 核对文件<\/span><\/span>/);assert.ok(cards.includes(`已核对 120 个文件 · 已写入 ${bytes(4096)}`));
  assert.match(cards,/<span class="pm run" aria-hidden="true"><i style="width:24%">/);assert.doesNotMatch(cards,/<b>\d+%<\/b>/);
  for(const html of [a.P.tasks()[1],a.P.alltasks()[1]]){
    assert.match(html,/整理保存/);assert.match(html,new RegExp('data-a="sealing:'+ID+'"'));assert.match(html,/核对文件/);assert.doesNotMatch(html,/\d%<\/span>/);
  }
  assert.ok(a.P.alltasks()[1].includes('Phone &lt;&amp;&gt;'),'the list across devices names the device');
  a.f.S.devices[0].sealing=seal('paused');
  assert.match(a.P.devs()[1],/整理保存 · 已暂停/);assert.doesNotMatch(a.P.devs()[1],/class="pm/);assert.match(a.P.tasks()[1],/已暂停/);
  a.f.workflow.dispose();
});

test('a device without pending history saving renders exactly as it did before',()=>{
  const render=device=>{const a=sealingApp(device),out=[a.P.home()[1],a.P.devs()[1],a.P.tasks()[1],a.P.alltasks()[1],a.f.workflow.sealingStatus(ID)];a.f.workflow.dispose();return out};
  const plain=render(phone()),empty=render(phone({sealing:null}));
  assert.deepEqual(empty,plain);assert.equal(plain[4],'');
  for(const html of plain)assert.doesNotMatch(html,/整理保存|sealing|workflow-status/);
});

test('history saving strings in the three UI sources avoid the banned words and semicolons',async()=>{
  const literal=/'((?:\\.|[^'\\\n])*)'|"((?:\\.|[^"\\\n])*)"|`((?:\\.|[^`\\])*)`/g;
  const checked=[];
  for(const name of ['workflow.js','app.js','task-view.js']){
    const source=await readFile(new URL('../webui/js/'+name,import.meta.url),'utf8');
    for(const match of source.matchAll(literal)){
      const text=match[1]??match[2]??match[3];
      if(!/整理保存|丢弃|没有保存成功|没完成的原因/.test(text)||!/^[^<>{}$=]*$/.test(text.replace(/\{\d\}/g,'')))continue;
      checked.push(text);assert.doesNotMatch(text,/sealing|封存|事务|[;；]/i,name+': '+text);
    }
  }
  assert.ok(checked.length>=20,'the scan found the history saving copy: '+checked.length);
  for(const [,,lead,step,detail] of sealingCopy)for(const text of [lead,step,detail])assert.doesNotMatch(text,SEALING_BANNED);
});
