import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {createNativeAPI} from '../webui/js/native-api.js';
import {escapeHTML,bytes,date} from '../webui/js/ui.js';
import {t} from '../webui/js/i18n.js';
import {deviceKind,shortDeviceModel} from '../webui/js/device-presentation.js';
import {deviceOSName} from '../webui/js/device-models.js';

globalThis.window={location:{origin:'http://fixture.invalid'}};
globalThis.fetch=async()=>{throw new Error('Network access is forbidden in offline restore UI tests')};
const {install,scheduleWindowSegments,nextScheduleStart}=await import('../webui/js/more.js');

// Offline DOM/transport fixtures only. Execute the real more.js sheet and real
// restore-start/connections modules; no NAS, phone, fetch or persistence writes.
const A='a'.repeat(40),B='b'.repeat(40),C='d'.repeat(40),BACKUP='c'.repeat(32),TASK='rst-'+'e'.repeat(32);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}};
const decode=text=>text.replace(/&(?:amp|lt|gt|quot|#39);/g,value=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[value]));

function dom(){
  const observers=new Set();let document;
  const notify=()=>queueMicrotask(()=>{for(const observer of [...observers])observer.callback()});
  class Element{
    constructor(tag='div'){
      this.tagName=tag.toUpperCase();this.attrs={};this.children=[];this.parentElement=null;this.value='';this.checked=false;this.hidden=false;this.disabled=false;this._text='';this._html='';
      const classes=new Set();this.classList={add:(...items)=>{items.forEach(x=>classes.add(x));notify()},remove:(...items)=>{items.forEach(x=>classes.delete(x));notify()},contains:x=>classes.has(x)};
      this.listeners=new Map();
    }
    get isConnected(){return this===document||!!this.parentElement?.isConnected}
    get type(){return this.attrs.type||''}set type(value){this.attrs.type=value}
    get name(){return this.attrs.name||''}set name(value){this.attrs.name=value}
    get textContent(){return this._text+this.children.map(x=>x.textContent).join('')}
    set textContent(value){this.replaceChildren();this._text=String(value)}
    get innerHTML(){return this._html}set innerHTML(value){this.replaceChildren();this._html=String(value);parse(this._html,this)}
    setAttribute(key,value){this.attrs[key]=String(value);if(key==='class')this.classList.add(...String(value).split(/\s+/));if(['value','hidden','disabled','checked'].includes(key))this[key]=key==='value'?String(value):true}
    getAttribute(key){return this.attrs[key]??null}
    append(child){child.parentElement=this;this.children.push(child);notify()}
    replaceChildren(...children){this.children.forEach(x=>x.parentElement=null);this.children=[];this._text='';this._html='';children.forEach(x=>this.append(x));notify()}
    remove(){if(this.parentElement){const parent=this.parentElement;parent.children=parent.children.filter(x=>x!==this);this.parentElement=null;notify()}}
    focus(){document.activeElement=this}
    select(){}
    contains(node){for(let current=node;current;current=current.parentElement)if(current===this)return true;return false}
    addEventListener(type,fn){if(!this.listeners.has(type))this.listeners.set(type,new Set());this.listeners.get(type).add(fn)}
    removeEventListener(type,fn){this.listeners.get(type)?.delete(fn)}
    matches(selector){
      let rejected=false;selector=selector.replace(/:not\(([^)]+)\)/g,(_,inner)=>{if(this.matches(inner))rejected=true;return ''});if(rejected)return false;
      const tag=selector.match(/^[a-z][\w-]*/i)?.[0];if(tag&&this.tagName!==tag.toUpperCase())return false;
      for(const [,name] of selector.matchAll(/\.([\w-]+)/g))if(!this.classList.contains(name))return false;
      for(const [,name,double,single,bare] of selector.matchAll(/\[([\w-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]+)))?\]/g)){
        const actual=this.getAttribute(name),expected=double??single??bare;if(actual===null||expected!==undefined&&actual!==expected)return false;
      }
      return true;
    }
    querySelectorAll(selector){const nodes=[];const visit=parent=>{for(const child of parent.children){nodes.push(child);visit(child)}};visit(this);return nodes.filter(node=>selector.split(',').some(part=>node.matches(part.trim())))}
    querySelector(selector){return this.querySelectorAll(selector)[0]||null}
  }
  function parse(html,parent){
    const stack=[parent],voidTags=new Set(['input','img','br','hr']);
    for(const match of html.matchAll(/<\/[\w-]+\s*>|<[\w-]+\b[^>]*>|[^<]+/g)){
      const token=match[0];if(token.startsWith('</')){stack.pop();continue}
      if(!token.startsWith('<')){stack.at(-1)._text+=decode(token);continue}
      const tag=token.match(/^<([\w-]+)/)[1],node=new Element(tag);
      for(const [,key,double,single,bare] of token.slice(tag.length+1,-1).matchAll(/([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g))node.setAttribute(key,decode(double??single??bare??''));
      stack.at(-1).append(node);
      if(tag==='option'&&(!node.parentElement.value||node.attrs.selected!==undefined))node.parentElement.value=node.value;
      if(!voidTags.has(tag))stack.push(node);
    }
  }
  document=new Element('document');document.body=new Element('body');document.append(document.body);document.createElement=tag=>new Element(tag);
  document.key=key=>{for(const fn of document.listeners.get('keydown')||[])fn({key,preventDefault(){}})};
  class MutationObserver{constructor(callback){this.callback=callback}observe(){observers.add(this)}disconnect(){observers.delete(this)}}
  return {document,Element,MutationObserver};
}
const opened=new Set();
function fixture({encrypted=false,permission=true,devices,selected=B,get,space,send,started,allTasks}={}){
  const {document,Element,MutationObserver}=dom();globalThis.document=document;globalThis.MutationObserver=MutationObserver;
  const SC=new Element();document.body.append(SC);const posts=[],gets=[],spaces=[],effects=[];
  const phone=(id,extra={})=>({id,name:'Target '+id.slice(0,1),productType:'iPhone15,3',iosVersion:'18.1',storageTotal:1000,storageAvailable:800,connected:true,paired:true,connection:'usb',wifiOnline:true,...extra});
  const S={user:{id:'alice'},identityGeneration:0,dev:selected,st:[],tasks:[],devices:devices||[phone(A,{name:'Offline source',connected:false}),phone(B),phone(C,{connection:'network'})],backups:[{id:BACKUP,deviceId:A,deviceName:'Source <&>',createdAt:'2026-12-01T09:00:00Z',size:100,encrypted,restoreAvailable:true,locationAvailable:true}]};
  let lastPreview;
  const api=async(route,options={})=>{
    if(route==='restore/space'){
      spaces.push({route,...options,body:structuredClone(options.body)});
      return typeof space==='function'?await space(options):space??{status:'ok',backupBytes:100,capacityBytes:1000,freeBytes:800,estimated:true};
    }
    gets.push(route);return get?await get(route,options):{restoreEnabled:permission};
  };
  const mutate=async(route,body,method='POST',options)=>{
    posts.push({route,body:structuredClone(body),method,options,original:body});
    if(send)return await send(route,body,method,options);
    if(route==='restore/preview'){lastPreview=body;return {confirmation:'offline-token',transport:body.transport,encrypted:encrypted===true,space:{status:'ok',backupBytes:100,capacityBytes:1000,freeBytes:800}}}
    if(route==='restore')return {id:TASK,kind:'restore',native:true,deviceId:lastPreview.targetDeviceId,backupId:lastPreview.backupId,transport:lastPreview.transport,state:'queued'};
    throw new Error('Unexpected synthetic route '+route);
  };
  const row=(title,o={})=>`<div class="rw"${o.a?` data-a="${escapeHTML(o.a)}" role="button"`:''}><div class="rx">${title}${o.s?`<small>${o.s}</small>`:''}</div><span>${o.v??''}</span>${o.x||''}</div>`;
  const grp=(rows,footer='',header='')=>`${header?`<div class="gh">${header}</div>`:''}<div class="gp">${rows.join('')}</div>${footer?`<div class="gf">${footer}</div>`:''}`;
  const ctx={S,P:{},A:{},OPEN:{},SC,t,T:(key,...args)=>escapeHTML(t(key,...args)),enc:encodeURIComponent,esc:escapeHTML,row,grp,bytes,date,size:value=>value==null?'—':bytes(value),deviceKind,shortDeviceModel,deviceOSName,
    api,mutate,fail:error=>effects.push(['fail',error]),toast:text=>effects.push(['toast',text]),openDevice:(id,tab)=>effects.push(['open-device',id,tab]),
    sheet:html=>{const s=new Element();s.setAttribute('class','shw on');s.innerHTML='<div class="bk"></div><div class="shp">'+html+'</div>';SC.append(s);return s},
    shut:s=>{s.classList.add('off');s.remove()},
    restoreStarted:async task=>{effects.push(['started',task]);if(started)await started(task)},
    taskUpdated:task=>{const index=S.tasks.findIndex(value=>value.id===task.id);if(index>=0)S.tasks[index]=task},
    openAllTasks:async()=>{effects.push(['all-tasks']);if(allTasks)await allTasks()}};
  install(ctx);
  const app={S,SC,ctx,posts,gets,spaces,effects,document,phone,
    get:selector=>SC.querySelector(selector),
    open:async()=>{ctx.A.restore(BACKUP);await tick();return app},
    submit:()=>app.get('form').onsubmit({preventDefault(){}}),
    confirm:()=>{app.get('[name=allowRestore]').checked=true;app.get('[name=reviewed]').checked=true}};
  opened.add(app);return app;
}
const preview=(transport='usb',space={status:'ok',backupBytes:100,capacityBytes:1000,freeBytes:800},extra={})=>({confirmation:'offline-token',transport,encrypted:false,space,...extra});
const usbPages=new Set();
test.afterEach(()=>{for(const app of usbPages)app.leaveUSB();usbPages.clear()});
// An open restore sheet keeps a timer that watches for source and device changes; remove it so the run can end.
test.afterEach(async()=>{for(const app of opened)for(const s of app.SC.querySelectorAll('.shw'))if(s.querySelector('.restore-form'))s.remove();opened.clear();await tick()});
const usbStatus=(token='',extra={})=>({protocol:1,supported:true,requested:false,active:false,confirmed:true,token,expires_at:0,retained_devices:0,...extra});
function usbFixture({get,send,confirm=true,...options}={}){
  const app=fixture({selected:C,...options});app.S.tab='set';app.S.st=[{n:'set'},{n:'encrypt'}];
  const listeners=new Set();
  globalThis.window={location:{origin:'http://fixture.invalid'},addEventListener:(type,fn)=>{if(type==='pagehide')listeners.add(fn)},removeEventListener:(type,fn)=>listeners.delete(fn)};
  app.leaveUSB=()=>{for(const fn of [...listeners])fn()};usbPages.add(app);
  let state=usbStatus(),writes=0;
  const reply=(data,code=200)=>new Response(JSON.stringify(data),{status:code,headers:{'Content-Type':'application/json'}});
  const adapter=createNativeAPI({origin:'http://fixture.invalid',fetch:async(url,opts)=>{
    const route=new URL(url).pathname;
    if(route==='/api/webui-session')return reply({authenticated:true,auth_enabled:true,mode:'native',csrf:'fixture-csrf',user:{id:'alice',name:'Alice'},version:'test',storage_setup:false,storage_enabled:true,experimental_operations:false});
    assert.equal(route,'/api/usb-discovery');assert.equal(opts.cache,'no-store');
    if(opts.method==='GET'){
      app.gets.push('usb-discovery');
      const value=get?await get(app,state):state;return value instanceof Response?value:reply(value);
    }
    const body=JSON.parse(opts.body);assert.deepEqual(Object.keys(body).sort(),['action','expected_token','token']);
    assert.match(body.token,/^[0-9a-f]{32}$/);assert.ok(body.expected_token===''||/^[0-9a-f]{32}$/i.test(body.expected_token));
    assert.equal(opts.headers['X-IPhoneBackup-CSRF'],'fixture-csrf');
    app.posts.push({route:'usb-discovery',body,options:opts});
    if(send){const value=await send(app,body,state);if(value!==undefined)return value instanceof Response?value:reply(value,202)}
    if(state.token!==body.token&&state.token!==body.expected_token || state.token===body.token&&body.action==='start'&&!state.requested)
      return reply({error:'usb_discovery_conflict',code:'usb_discovery_conflict',usb_discovery:state},409);
    if(state.token===body.token&&(body.action==='start'||!state.requested))return reply(state,202);
    writes++;state=usbStatus(body.token,body.action==='start'?{requested:true,active:confirm,confirmed:confirm,expires_at:Math.floor(Date.now()/1000)+600}:{});
    return reply(state,202);
  }});
  const session=adapter.openSession();
  const root=app.document.createElement('section');app.SC.append(root);
  Object.assign(app.ctx,{api:async(...args)=>{await session;return adapter.api(...args)},mutate:async(...args)=>{await session;return adapter.mutate(...args)},
    cur:()=>app.S.devices.find(device=>device.id===app.S.dev),note:(title,text,extra='')=>`<div class="cd"><h3>${title}</h3><p>${text}</p>${extra}</div>`,
    draw:()=>{root.innerHTML=app.ctx.P.encrypt()[1]},run:fn=>Promise.resolve().then(fn).catch(error=>app.effects.push(['fail',error]))});
  install(app.ctx);app.ctx.draw();app.root=root;
  app.backend={get state(){return state},get writes(){return writes},confirm(){state={...state,active:true,confirmed:true}}};return app;
}

test('USB discovery uses GET ownership, strict POST and inline accurate errors',async()=>{
  const app=usbFixture({send:async()=>new Response(JSON.stringify({error:'usb_discovery_unavailable',code:'usb_discovery_unavailable'}),{status:503})});await app.ctx.A.encusb();
  assert.match(app.root.textContent,/暂时无法开启 USB 发现/);assert.match(app.root.textContent,/尚未确认 USB 发现已开启/);
  assert.ok(app.root.querySelector('[role=alert]'));assert.ok(app.root.querySelector('details').textContent.includes('usb_discovery_unavailable'));
  assert.equal(app.root.querySelector('[data-a=encusb]').textContent,'重试');assert.ok(app.root.querySelector('[data-a="go:logs"]'));
  assert.equal(app.effects.length,0);assert.equal(app.posts.length,1);assert.equal(app.gets.length,1);
  assert.equal(app.posts[0].body.action,'start');assert.equal(app.posts[0].body.expected_token,'');
});

test('USB discovery disables repeat submissions and confirms exactly its generated owner',async()=>{
  const pending=deferred(),app=usbFixture({send:async(_,body)=>{if(body.action==='start')await pending.promise}});
  const first=app.ctx.A.encusb();await tick();assert.equal(app.root.querySelector('[data-a=encusb]').disabled,true);
  await app.ctx.A.encusb();assert.equal(app.posts.length,1);pending.resolve();await first;
  assert.match(app.root.textContent,/USB 发现已开启/);assert.match(app.root.textContent,/解锁并确认信任/);
  assert.equal(app.root.querySelector('[data-a=encusb]').disabled,false);assert.equal(app.effects.length,0);
});

for(const phase of ['get','post','poll','ready'])for(const change of ['device','account','generation','page','tab','pagehide'])test(`USB leave during ${phase}/${change} never waits or revives`,async t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  const pending=deferred();let reads=0;
  const app=usbFixture({confirm:phase!=='poll',get:async(_,state)=>{
    reads++;if(phase==='get'||phase==='poll'&&reads>1)await pending.promise;return state;
  },send:async(_,body)=>{if(body.action==='start'&&phase==='post')await pending.promise}});
  const operation=app.ctx.A.encusb();await tick();if(phase==='poll'){t.mock.timers.tick(500);await tick()}
  if(change==='device')app.S.dev=B;if(change==='account')app.S.user={id:'other'};
  if(change==='generation')app.S.identityGeneration++;if(change==='page')app.S.st.push({n:'logs'});if(change==='tab')app.S.tab='home';
  if(change==='pagehide')app.leaveUSB();else app.ctx.draw();await tick();
  const stops=app.posts.filter(p=>p.body.action==='stop');
  assert.equal(stops.length,phase==='get'?0:1,'stop is dispatched before the pending response');
  if(stops.length){const start=app.posts.find(p=>p.body.action==='start');assert.deepEqual(stops[0].body,{...start.body,action:'stop'});assert.equal(stops[0].options.keepalive,true)}
  pending.resolve();await tick();await operation;
  assert.equal(app.posts.filter(p=>p.body.action==='start').length,phase==='get'?0:1);
  assert.equal(app.effects.length,0);assert.equal(app.backend.state.requested,false);
});

test('USB discovery ignores a different window while polling and accepts only its own confirmation',async t=>{
  t.mock.timers.enable({apis:['setTimeout']});let match=false;
  const app=usbFixture({confirm:false,get:async(_,state)=>state.token?{...state,token:match?state.token:'f'.repeat(32),confirmed:true,active:true}:state});
  const operation=app.ctx.A.encusb();await tick();t.mock.timers.tick(500);await tick();
  assert.doesNotMatch(app.root.textContent,/USB 发现已开启/);assert.equal(app.root.querySelector('[data-a=encusb]').disabled,true);
  match=true;t.mock.timers.tick(500);await operation;assert.match(app.root.textContent,/USB 发现已开启/);
  assert.equal(app.posts.length,1);assert.equal(app.gets.length,3);
});

test('USB leaving never waits for stop errors or a hung stop transport',async t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  for(const failure of ['offline','conflict','unavailable','pending']){
    const app=usbFixture({send:async(_,body)=>{
      if(body.action!=='stop')return;
      if(failure==='offline')throw Error('offline');
      if(failure==='pending')return new Promise(()=>{});
      return new Response(JSON.stringify({error:'usb_discovery_'+failure,code:'usb_discovery_'+failure}),{status:failure==='conflict'?409:503});
    }});
    await app.ctx.A.encusb();const before=app.root.textContent;
    assert.equal(app.leaveUSB(),undefined);app.S.st.push({n:'logs'});await tick();
    assert.equal(app.posts.length,2);assert.equal(app.effects.length,0);assert.equal(app.root.textContent,before,'no unverified stop-success rendering');
    app.leaveUSB();assert.equal(app.posts.length,2);
  }
});

test('USB invalid or unavailable initial GET cannot send start',async()=>{
  for(const initial of [{},usbStatus('synthetic-discovery'),usbStatus('',{supported:false,confirmed:false})]){
    const app=usbFixture({get:async()=>initial});await app.ctx.A.encusb();
    assert.match(app.root.textContent,/暂时无法开启 USB 发现/);assert.equal(app.posts.length,0);app.leaveUSB();await tick();assert.equal(app.posts.length,0);
  }
});

test('an unavailable USB service says whether the app or the cable is the problem without sending anything',async()=>{
  const off=diagnosis=>usbStatus('',{supported:false,confirmed:false,...(diagnosis===undefined?{}:{diagnosis})}),service='有线连接服务没有响应，请在 QTS 应用中心停止再启动“iPhone 备份”。';
  const seen={checked_at:1,service:'missing',ports_readable:true,apple_devices:['iPhone','',7,'iPad'],other_devices:1,serial:'SERIALMUSTSTAYPRIVATE'};
  for(const [initial,expected,absent] of [
    [off({...seen,apple_devices:[]}),service+' 备份主机的 USB 口上目前没有检测到 iPhone 或 iPad。',/数据线没有问题/],
    [off(seen),service+' 备份主机已识别到 iPhone / iPad，数据线没有问题。',/没有检测到/],
    [off({...seen,ports_readable:false}),service,/数据线没有问题|没有检测到/],
    [off({...seen,apple_devices:'iPhone'}),service,/数据线没有问题|没有检测到/],
    [off(),service,/数据线没有问题|没有检测到/],
  ]){
    const app=usbFixture({get:async()=>initial});await app.ctx.A.encusb();
    const text=app.root.textContent;
    assert.match(text,/暂时无法开启 USB 发现/);assert.ok(text.includes(expected),text);assert.doesNotMatch(text,absent);assert.doesNotMatch(text,/SERIALMUSTSTAYPRIVATE/);
    assert.equal(app.posts.length,0);app.leaveUSB();await tick();assert.equal(app.posts.length,0);
  }
});

test('USB discovery confirmation polls only its own token and has a bounded failure',async t=>{
  t.mock.timers.enable({apis:['setTimeout']});
  const app=usbFixture({confirm:false});const operation=app.ctx.A.encusb();await tick();
  for(let i=0;i<20;i++){t.mock.timers.tick(500);await tick()}
  await operation;assert.match(app.root.textContent,/暂时无法开启 USB 发现/);assert.equal(app.posts.length,1);assert.equal(app.gets.length,21);
  assert.equal(app.root.querySelector('[data-a=encusb]').disabled,false);
});

test('USB discovery rejects malformed or other-owner acknowledgements through real native adapter',async()=>{
  for(const response of ['wrong-owner','bad-token','missing-requested','unsupported']){
    const app=usbFixture({send:async(_,body)=>usbStatus(response==='bad-token'?'synthetic-discovery':response==='wrong-owner'?'f'.repeat(32):body.token,
      {requested:response!=='missing-requested',supported:response!=='unsupported',expires_at:1})});
    await app.ctx.A.encusb();assert.match(app.root.textContent,/暂时无法开启 USB 发现/);assert.doesNotMatch(app.root.textContent,/^USB 发现已开启/);
    app.leaveUSB();await tick();
  }
});

test('USB conflict, escaped diagnostics and identity errors preserve exact failure handling',async()=>{
  const conflict=usbFixture({send:async()=>new Response(JSON.stringify({error:'usb_discovery_conflict',code:'usb_discovery_conflict'}),{status:409})});
  await conflict.ctx.A.encusb();assert.match(conflict.root.textContent,/usb_discovery_conflict/);assert.equal(conflict.posts.length,1);
  const busy=usbFixture({send:async()=>new Response(JSON.stringify({error:'usb_discovery_restore_busy',code:'usb_discovery_restore_busy'}),{status:409})});
  await busy.ctx.A.encusb();assert.match(busy.root.textContent,/正在还原手机，还原结束后再连接 USB。/);assert.equal(busy.posts.length,1);
  assert.doesNotMatch(busy.root.textContent,/可重试|诊断信息/);
  const app=usbFixture({send:async()=>new Response(JSON.stringify({error:'<img src=x onerror=attack()>',code:'usb_discovery_unavailable'}),{status:503})});await app.ctx.A.encusb();
  assert.match(app.root.innerHTML,/&lt;img/);assert.equal(app.root.querySelector('img'),null);
  const other=usbFixture({send:async()=>new Response(JSON.stringify({error:'expired',code:'expired'}),{status:401})});await other.ctx.A.encusb();
  assert.equal(other.effects.find(effect=>effect[0]==='fail')[1].status,401);
});

const speedResult=(extra={})=>({ok:true,udid:B,directory:'/share/Backups',completed_at:'2026-12-01T08:15:00Z',result_saved:true,write:{bytes:32*1024**2,duration_seconds:3.3554432,bytes_per_second:10000000},read:{bytes:32*1024**2,duration_seconds:1.6777216,bytes_per_second:20000000},bytes:32*1024**2,write_synced:true,checksum_verified:true,cleanup:{status:'removed'},...extra});
const speedHistory=(last_result=null)=>({udid:B,directory:'/share/Backups',last_result});
function speedFixture({last=null,storage={},...options}={}){
  const reads=[],app=fixture({send:async()=>speedResult(),...options,get:async(route,request)=>{reads.push({route,...request});return options.get?await options.get(route,request):speedHistory(last)}});
  const settings={storage:{displayLabel:'Saved target',rootId:'/share/Backups',relativePath:'',nativePath:'/share/Backups',...storage}};
  app.ctx.cur=()=>app.S.devices.find(device=>device.id===app.S.dev);
  app.ctx.cfg=()=>settings;app.settings=settings;app.reads=reads;
  app.ctx.getLocale=()=> 'zh-CN';app.ctx.ic=()=>'';
  install(app.ctx);app.ctx.A.storagespeed();return app;
}
test('folder speed test never runs automatically and stays available during a backup',async()=>{
  const app=speedFixture();assert.equal(app.posts.length,0);await tick();
  app.S.tasks=[{id:'bkp-000000000001',kind:'backup',deviceId:B,state:'running'}];app.SC.classList.add('task-change');await tick();
  assert.equal(app.posts.length,0);assert.equal(app.get('[data-speed-start]').disabled,false);
  assert.match(app.get('[data-speed-state]').textContent,/结果可能偏低/);
  await app.get('[data-speed-start]').onclick();assert.equal(app.posts.length,1);
  app.get('[data-speed-close]').onclick();await tick();assert.equal(app.SC.querySelectorAll('.shw').length,0);
});
test('speed result shows the phone link or why it was not measured',async()=>{
  const measured=speedFixture({send:async()=>speedResult({device:{status:'measured',transport:'network',bytes:32*1024**2,duration_seconds:1.6777216,bytes_per_second:5000000}})});
  await tick();await measured.get('[data-speed-start]').onclick();
  assert.match(measured.get('.speed-link').textContent,/Wi-Fi/);assert.match(measured.get('.speed-link').textContent,/5 MB.s/);measured.get('[data-speed-close]').onclick();await tick();
  const usb=speedFixture({last:speedResult({device:{status:'measured',transport:'usb',bytes:1,duration_seconds:1,bytes_per_second:30000000}})});
  await tick();assert.match(usb.get('.speed-link').textContent,/USB/);assert.match(usb.get('.speed-link').textContent,/30 MB.s/);usb.get('[data-speed-close]').onclick();await tick();
  for(const [reason,text] of [['offline',/不在线/],['busy',/占用/],['unsupported',/缺少/],['no_media',/没有足够大/],['failed',/限定时间/],['later',/限定时间/]]){
    const app=speedFixture({last:speedResult({device:{status:reason==='failed'?'failed':'skipped',reason}})});await tick();
    assert.equal(app.get('.speed-link'),null);assert.match(app.get('.speed-note').textContent,text);app.get('[data-speed-close]').onclick();await tick();
  }
  const old=speedFixture({last:speedResult()});await tick();assert.equal(old.get('.speed-link'),null);assert.equal(old.get('.speed-note'),null);old.get('[data-speed-close]').onclick();await tick();
});
test('folder speed test uses saved device only and presents measured results',async()=>{
  const app=speedFixture();await tick();await app.get('[data-speed-start]').onclick();
  assert.equal(app.posts.length,1);assert.equal(app.posts[0].route,`devices/${B}/storage-benchmark`);assert.deepEqual(app.posts[0].body,{});
  assert.equal(app.posts[0].options.timeoutMs,135000);
  const text=app.get('[data-speed-result]').textContent;assert.match(text,/10 MB\/s/);assert.match(text,/20 MB\/s/);assert.match(text,/已通过|已清理/);
  app.get('[data-speed-close]').onclick();await tick();
});
for(const change of ['close','identity','device'])test('late folder test result is discarded on '+change,async()=>{
  const pending=deferred(),app=speedFixture({send:()=>pending.promise});await tick();
  const start=app.get('[data-speed-start]').onclick();await tick();
  const node=app.get('[data-speed-result]'),controller=app.posts[0].options.signal;
  if(change==='close')app.get('[data-speed-close]').onclick();
  if(change==='identity')app.S.user={id:'other'};
  if(change==='device')app.S.dev=C;
  pending.resolve(speedResult());await start;await tick();
  assert.doesNotMatch(node.textContent,/10 MB\/s|20 MB\/s/);
  if(change==='close')assert.equal(controller.aborted,true);
});
function scheduleFixture(key,{enabled=true,native={},editable=true,send,load,locked=false,timeZone='Asia/Shanghai',lastBackupAt=null}={}){
  const app=fixture({send:send||(async()=>({}))}),settings={schedule:{enabled,lastBackupAt,transport:'auto',windowMinutes:null,native:{intervalHours:24,minBatteryLevel:20,startTime:'22:00',endTime:'06:00',onlyWhenCharging:false,...native}},native:{scheduleEditable:editable}};
  app.document.documentElement={dataset:{timezone:timeZone}};
  app.settings=settings;app.picks=[];
  app.ctx.cur=()=>app.S.devices.find(device=>device.id===app.S.dev);
  app.ctx.cfg=()=>settings;app.ctx.locked=()=>locked;app.ctx.run=fn=>Promise.resolve().then(fn).catch(app.ctx.fail);
  app.ctx.draw=()=>app.effects.push(['draw']);app.ctx.loadSettings=async()=>{app.effects.push(['load']);if(load)await load(app)};
  app.ctx.ic=()=>'';app.ctx.getLocale=()=> 'zh-CN';app.ctx.note=(title,detail)=>`<p>${title}${detail}</p>`;app.ctx.waiting=text=>`<p>${text}</p>`;
  app.ctx.pick=(title,choices,current,callback)=>{const value={title,choices,current,callback};app.picks.push(value);return value};
  app.render=()=>{app.SC.innerHTML=app.ctx.P.auto()[1];return app.get('.schedule-page')};
  install(app.ctx);if(key)app.ctx.A.sch(key);return app;
}
for(const [key,field,value] of [['interval','intervalHours',37],['interval','intervalHours',1],['interval','intervalHours',720],['battery','minBatteryLevel',43],['battery','minBatteryLevel',0],['battery','minBatteryLevel',100]])test('schedule accepts complete integer range: '+key+' '+value,async()=>{
  const app=scheduleFixture(key);app.get('input').value=String(value);await app.get('form').onsubmit({preventDefault(){}});
  assert.equal(app.posts.length,1);assert.deepEqual(app.posts[0].body,{schedule:{native:{[field]:value}}});assert.equal(app.posts[0].route,`devices/${B}/settings`);
});
for(const [key,value] of [['interval','0'],['interval','721'],['interval','1.5'],['battery','-1'],['battery','101'],['battery',''],['battery','2e1']])test('schedule rejects invalid input: '+key+' '+value,async()=>{
  const app=scheduleFixture(key);app.get('input').value=value;await app.get('form').onsubmit({preventDefault(){}});
  assert.equal(app.posts.length,0);assert.equal(app.get('.er').hidden,false);
  app.get('[data-no]').onclick();
});
test('schedule discards a form opened for another selected device',async()=>{
  const app=scheduleFixture('interval');app.S.dev=C;app.get('input').value='37';await app.get('form').onsubmit({preventDefault(){}});assert.equal(app.posts.length,0);
});
test('schedule accepts every whole hour and battery percentage without narrowing the native ranges',async()=>{
  for(const [key,field,min,max,current] of [['interval','intervalHours',1,720,24],['battery','minBatteryLevel',0,100,20]])for(let value=min;value<=max;value++){
    const app=scheduleFixture(key);app.get('input').value=String(value);await app.submit();
    assert.equal(app.posts.length,value===current?0:1,`${key}=${value}`);
    if(value!==current){assert.equal(app.posts[0].method,'PUT');assert.deepEqual(app.posts[0].body,{schedule:{native:{[field]:value}}})}
  }
});
for(const value of ['NaN','Infinity','-0','+20','0x10','20.0','1e2','９','9007199254740992'])test('schedule rejects noncanonical numeric input '+value,async()=>{
  const app=scheduleFixture('battery');app.get('input').value=value;await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('.er').hidden,false);app.get('[data-no]').onclick();
});
test('schedule clear focuses the input and cancel never writes',()=>{
  const app=scheduleFixture('interval'),input=app.get('input');app.get('[data-clear]').onclick();assert.equal(input.value,'');assert.equal(app.document.activeElement,input);app.get('[data-no]').onclick();assert.equal(app.posts.length,0);
});
for(const [preset,startTime,endTime] of [['all','00:00','00:00'],['early','01:00','06:00'],['night','22:00','06:00']])test('schedule window preset saves both endpoints atomically: '+preset,async()=>{
  const app=scheduleFixture('window');await app.get(`[data-window=${preset}]`).onclick();
  assert.equal(app.posts.length,1);assert.equal(app.posts[0].route,`devices/${B}/settings`);assert.equal(app.posts[0].method,'PUT');assert.deepEqual(app.posts[0].body,{schedule:{native:{startTime,endTime}}});assert.equal(app.get('.shw'),null);
});
test('custom schedule window refuses equal or malformed endpoints but accepts cross-midnight',async()=>{
  const app=scheduleFixture('window');app.get('[data-window=custom]').onclick();assert.equal(app.get('form').hidden,false);assert.equal(app.get('[data-mark=custom]').hidden,false);
  assert.equal(app.get('.sheet-footer').querySelector('[data-submit]').getAttribute('form'),app.get('form').getAttribute('id'));assert.equal(app.get('[data-submit]').hidden,false);
  const start=app.get('[name=startTime]'),end=app.get('[name=endTime]');
  for(const [a,b] of [['00:00','00:00'],['06:00','06:00'],['24:00','06:00'],['22:00','6:00'],['','06:00']]){
    start.value=a;end.value=b;await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('.er').hidden,false);
    if(a===b)assert.match(app.get('.er').textContent,/不能相同.*全天/);
  }
  start.value='23:59';end.value='00:01';await app.submit();assert.deepEqual(app.posts[0].body,{schedule:{native:{startTime:'23:59',endTime:'00:01'}}});assert.equal(app.posts.length,1);
});
for(const [key,field,values,current] of [['frequency','intervalHours',[24,48,72,168],48],['battery-preset','minBatteryLevel',[0,10,20,30,50],30]])test('schedule picker callback uses actual preset values and routes custom input: '+key,async()=>{
  const app=scheduleFixture(key,{native:{[field]:current}}),pick=app.picks[0];assert.deepEqual(pick.choices.map(value=>value[0]),[...values,'custom']);assert.equal(pick.current,current);
  for(const value of values){await pick.callback(value);assert.deepEqual(app.posts.at(-1).body,{schedule:{native:{[field]:value}}})}
  assert.equal(app.posts.length,values.length);await pick.callback('custom');assert.ok(app.get('input'));assert.equal(app.get('input').value,String(current));app.get('[data-no]').onclick();
  const custom=scheduleFixture(key,{native:{[field]:37}});assert.equal(custom.picks[0].current,'custom');assert.match(custom.picks[0].choices.at(-1)[2],/37/);
});
test('manual battery level saves on its own, even with automatic backup off',async()=>{
  const app=scheduleFixture(null,{enabled:false});app.settings.manualMinBattery=20;app.ctx.A.manualbat('preset');
  const pick=app.picks[0];assert.deepEqual(pick.choices.map(value=>value[0]),[0,10,20,30,50,'custom']);assert.equal(pick.current,20);
  await pick.callback(20);assert.equal(app.posts.length,0);
  await pick.callback(0);assert.deepEqual(app.posts.at(-1).body,{manualMinBattery:0});
  await pick.callback('custom');app.get('input').value='101';await app.get('form').onsubmit({preventDefault(){}});assert.equal(app.posts.length,1);assert.equal(app.get('.er').hidden,false);
  app.get('input').value='35';await app.get('form').onsubmit({preventDefault(){}});assert.deepEqual(app.posts.at(-1).body,{manualMinBattery:35});
  assert.equal(JSON.stringify(app.posts).includes('schedule'),false);
  const busy=scheduleFixture(null,{locked:true});busy.settings.manualMinBattery=20;busy.ctx.A.manualbat('preset');await busy.picks[0].callback(30);assert.equal(busy.posts.length,0);
});
test('disabled schedule keeps its values visible and dimmed, blocks forged actions, and toggles only enabled',async()=>{
  const app=scheduleFixture(null,{enabled:false,native:{intervalHours:37,minBatteryLevel:43,onlyWhenCharging:true}}),before=structuredClone(app.settings.schedule.native),page=app.render();
  assert.equal(page.classList.contains('off'),true);assert.equal(app.get('.schedule-options').getAttribute('aria-disabled'),'true');assert.notEqual(app.get('.schedule-options').getAttribute('inert'),null);
  assert.match(page.textContent,/37.*22:00.*06:00.*43%/);assert.equal(app.get('[data-a="sch:onlyWhenCharging"]').disabled,true);assert.equal(app.get('[data-a="sch:onlyWhenCharging"]').getAttribute('aria-checked'),'true');assert.equal(app.get('[data-a="sch:enabled"]').disabled,false);
  for(const key of ['frequency','interval','battery-preset','battery','window','onlyWhenCharging'])await app.ctx.A.sch(key);
  assert.equal(app.posts.length,0);assert.equal(app.picks.length,0);assert.equal(app.get('.shw'),null);assert.deepEqual(app.settings.schedule.native,before);
  await app.ctx.A.sch('enabled');assert.deepEqual(app.posts[0].body,{schedule:{enabled:true}});
});
test('switching schedule off preserves the window, frequency and conditions in the request',async()=>{
  const app=scheduleFixture(),before=structuredClone(app.settings.schedule.native);await app.ctx.A.sch('enabled');assert.deepEqual(app.posts[0].body,{schedule:{enabled:false}});assert.deepEqual(app.settings.schedule.native,before);
  await app.ctx.A.sch('onlyWhenCharging');assert.deepEqual(app.posts[1].body,{schedule:{native:{onlyWhenCharging:true}}});
});
test('schedule keeps showing the tapped value while the save is pending even when settings are read back unchanged',async()=>{
  let release;const app=scheduleFixture(null,{send:()=>new Promise(resolve=>{release=resolve})}),saving=app.ctx.A.sch('enabled');await tick();
  const page=app.render();assert.equal(app.settings.schedule.enabled,true);
  assert.equal(page.classList.contains('off'),true);assert.equal(page.classList.contains('saving'),true);assert.equal(app.get('[data-a="sch:enabled"]').getAttribute('aria-checked'),'false');
  release({});await saving;await tick();
  assert.equal(app.render().classList.contains('saving'),false);assert.equal(app.get('[data-a="sch:enabled"]').getAttribute('aria-checked'),'true');
});
for(const editable of [false,true])test('schedule editability and lock reject direct actions: '+editable,async()=>{
  const app=scheduleFixture(null,{editable,locked:editable});for(const key of ['enabled','onlyWhenCharging'])await app.ctx.A.sch(key);assert.equal(app.posts.length,0);
  if(!editable){app.render();assert.ok(app.SC.querySelectorAll('[role=switch]').every(button=>button.disabled));for(const key of ['window','interval','frequency'])await app.ctx.A.sch(key);assert.equal(app.get('.shw'),null);assert.equal(app.picks.length,0)}
});
for(const change of ['identity','generation','device'])for(const kind of ['interval','window','frequency'])test('schedule stale '+kind+' callback cannot write after '+change,async()=>{
  const app=scheduleFixture(kind);if(change==='identity')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration++;if(change==='device')app.S.dev=C;
  if(kind==='interval'){app.get('input').value='37';await app.submit()}
  if(kind==='window')await app.get('[data-window=early]').onclick();if(kind==='frequency')await app.picks[0].callback(48);
  assert.equal(app.posts.length,0);assert.equal(app.effects.some(([type])=>type==='toast'),false);
});
for(const change of ['identity','generation','device'])test('schedule asynchronous save ignores stale acknowledgement after '+change,async()=>{
  const pending=deferred(),app=scheduleFixture('interval',{send:()=>pending.promise});app.get('input').value='37';const submit=app.submit();await tick();
  if(change==='identity')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration++;if(change==='device')app.S.dev=C;
  pending.resolve({});await submit;assert.equal(app.posts.length,1);assert.equal(app.posts[0].route,`devices/${B}/settings`);assert.equal(app.effects.some(([type])=>type==='load'||type==='toast'),false);
});
for(const key of ['interval','window','frequency'])test('schedule callback opened before disabling cannot forge a later edit: '+key,async()=>{
  const app=scheduleFixture(key);app.settings.schedule.enabled=false;
  if(key==='interval'){app.get('input').value='37';await app.submit()}
  if(key==='window')await app.get('[data-window=early]').onclick();if(key==='frequency')await app.picks[0].callback(48);
  assert.equal(app.posts.length,0,'a previously opened editor must recheck enabled before saving');assert.equal(app.effects.some(([type])=>type==='toast'),false);
});

test('schedule identity change during settings reload does not announce success',async()=>{
  const pending=deferred(),app=scheduleFixture('interval',{load:()=>pending.promise});app.get('input').value='37';const submit=app.submit();await tick();app.S.identityGeneration++;pending.resolve();await submit;assert.equal(app.effects.filter(([type])=>type==='load').length,1);assert.equal(app.effects.some(([type])=>type==='toast'),false);
});
for(const phase of ['save','reload'])test('schedule '+phase+' failure never announces success',async()=>{
  const failure=new Error(phase+' unavailable'),app=scheduleFixture('interval',{send:phase==='save'?async()=>{throw failure}:undefined,load:phase==='reload'?async()=>{throw failure}:undefined});app.get('input').value='37';await app.submit();
  assert.equal(app.posts.length,1);assert.equal(app.effects.some(([type])=>type==='toast'),false);assert.equal(app.effects.find(([type])=>type==='fail')[1],failure);
});
test('schedule pending save disables every option and deduplicates forged submit/toggle events',async()=>{
  const pending=deferred(),app=scheduleFixture('interval',{send:()=>pending.promise}),form=app.get('form');app.get('input').value='37';const submit=app.submit();await tick();app.render();
  assert.ok(app.SC.querySelectorAll('[role=switch]').every(button=>button.disabled));assert.equal(app.get('[data-a="sch:frequency"]'),null);
  await form.onsubmit({preventDefault(){}});await app.ctx.A.sch('enabled');await app.ctx.A.sch('window');assert.equal(app.posts.length,1);assert.equal(app.get('.shw'),null);
  pending.resolve({});await submit;assert.equal(app.effects.filter(([type])=>type==='toast').length,1);
});
test('schedule strip handles all-day, ordinary and cross-midnight windows with exact boundaries',()=>{
  assert.deepEqual(scheduleWindowSegments('00:00','00:00'),[[0,100]]);assert.deepEqual(scheduleWindowSegments('06:00','06:00'),[[0,100]]);
  assert.deepEqual(scheduleWindowSegments('06:00','18:00'),[[25,50]]);assert.deepEqual(scheduleWindowSegments('18:00','06:00'),[[0,25],[75,25]]);
  const narrow=scheduleWindowSegments('23:59','00:01');assert.ok(Math.abs(narrow.reduce((sum,[,width])=>sum+width,0)-2/14.4)<1e-9);
  for(const clock of [null,undefined,0,{},[],true,'','9:00','24:00','12:60','12:00:00',' 12:00','12:00\n']){assert.deepEqual(scheduleWindowSegments(clock,'06:00'),[]);assert.deepEqual(scheduleWindowSegments('06:00',clock),[])}
});
const scheduleValue=(native={},extra={})=>({enabled:true,native:{intervalHours:24,startTime:'00:00',endTime:'00:00',...native},...extra});
const nextISO=(native,last,zone,now)=>nextScheduleStart(scheduleValue(native),last,zone,new Date(now))?.toISOString()??null;
test('next schedule start uses actual elapsed LastBackup hours, never calendar-day arithmetic',()=>{
  for(const [last,now,expected] of [['2026-03-07T15:00:00Z','2026-03-08T14:00:00Z','2026-03-08T15:00:00.000Z'],['2026-10-31T14:00:00Z','2026-11-01T13:00:00Z','2026-11-01T14:00:00.000Z']]){
    assert.equal(nextISO({},last,'America/New_York',now),expected);assert.equal(Date.parse(expected)-Date.parse(last),24*3600000);
  }
  assert.equal(nextISO({intervalHours:37},'2026-12-01T03:12:34Z','Asia/Shanghai','2026-12-01T04:00:00Z'),'2026-12-02T16:12:34.000Z');
});
test('next schedule start includes the start, excludes the end and handles midnight without rounding valid instants',()=>{
  for(const [now,expected] of [['2026-12-01T13:59:59Z','2026-12-01T14:00:00.000Z'],['2026-12-01T14:00:00Z','2026-12-01T14:00:00.000Z'],['2026-12-01T21:59:59Z','2026-12-01T21:59:59.000Z'],['2026-12-01T22:00:00Z','2026-12-02T14:00:00.000Z']])assert.equal(nextISO({startTime:'22:00',endTime:'06:00'},null,'Asia/Shanghai',now),expected);
  assert.equal(nextISO({startTime:'06:00',endTime:'18:00'},null,'UTC','2026-12-01T18:00:00Z'),'2026-12-02T06:00:00.000Z');
});
test('next schedule start follows real NAS-zone DST gaps and repeated hours',()=>{
  assert.equal(nextISO({startTime:'02:30',endTime:'03:30'},null,'America/New_York','2026-03-08T06:59:30Z'),'2026-03-08T07:00:00.000Z');
  assert.equal(nextISO({startTime:'02:00',endTime:'03:00'},null,'America/New_York','2026-03-08T06:59:00Z'),'2026-03-09T06:00:00.000Z');
  assert.equal(nextISO({startTime:'01:00',endTime:'01:30'},null,'America/New_York','2026-11-01T05:59:00Z'),'2026-11-01T06:00:00.000Z');
});
test('next schedule start rejects invalid schedules/zones/dates and treats absent LastBackup as no interval history',()=>{
  const now=new Date('2026-12-01T12:00:00Z');
  for(const s of [null,{},scheduleValue({}, {enabled:false}),...['24',0,721,1.5,NaN,Infinity,null].map(intervalHours=>scheduleValue({intervalHours})),scheduleValue({startTime:'25:00'}),scheduleValue({endTime:''})])assert.equal(nextScheduleStart(s,null,'UTC',now),null);
  for(const zone of ['',null,'Invalid/Zone'])assert.equal(nextScheduleStart(scheduleValue(),null,zone,now),null);
  assert.equal(nextScheduleStart(scheduleValue(),null,'UTC',new Date('invalid')),null);
  for(const last of [null,undefined,'','invalid'])assert.equal(nextScheduleStart(scheduleValue(),last,'UTC',now).toISOString(),now.toISOString());
  assert.equal(nextISO({intervalHours:720},'2026-12-01T12:00:00Z','UTC',now),'2026-12-31T12:00:00.000Z');
});
test('auto page uses saved schedule LastBackup before device history and never promises unconditional start',()=>{
  const future=new Date(Date.now()+86400000).toISOString(),app=scheduleFixture(null,{lastBackupAt:future});app.S.devices.find(device=>device.id===B).lastBackupAt='2000-01-01T00:00:00Z';app.render();
  assert.match(app.SC.textContent,/预计.*后/);assert.match(app.SC.textContent,/北京时间/);assert.match(app.SC.textContent,/这两项只管自动备份/);assert.match(app.SC.textContent,/已开始的备份会继续完成/);
  app.S.devices.find(device=>device.id===B).autoBackupHold=true;app.render();assert.match(app.SC.textContent,/自动备份已暂缓/);
  app.S.devices.find(device=>device.id===B).autoBackupHold=false;app.S.tasks=[{deviceId:B,state:'running',kind:'backup'}];app.render();assert.match(app.SC.textContent,/任务结束后重新判断/);
  app.S.tasks=[];app.document.documentElement.dataset.timezone='';app.render();assert.match(app.SC.textContent,/等待备份条件满足/);assert.doesNotMatch(app.SC.querySelectorAll('.rw').find(row=>row.textContent.startsWith('下次备份')).textContent,/预计/);
});

const speedBusy=()=>Object.assign(new Error('已有测速正在运行，请等它结束后再试。'),{code:'storage_benchmark_busy',status:409});
test('speed busy reply waits for the running test and then shows its result',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const old=speedResult({completed_at:'2026-11-01T01:02:03Z'}),newer=speedResult({completed_at:'2026-12-02T04:05:06Z'});let state=speedHistory(old);
  const app=speedFixture({get:async()=>state,send:async()=>{throw speedBusy()}});await tick();
  const start=app.get('[data-speed-start]');state={...speedHistory(old),running:true};
  await start.onclick();await tick();
  assert.equal(app.get('.er').hidden,true);assert.equal(start.disabled,true);assert.equal(start.textContent,t('等待任务结束'));assert.match(app.get('[data-speed-state]').textContent,/上一次测速还没结束/);assert.equal(app.gets.length,2);
  context.mock.timers.tick(2000);await tick();assert.equal(app.gets.length,3);assert.equal(start.disabled,true);
  await start.onclick();assert.equal(app.posts.length,1);
  state={...speedHistory(newer),running:false};context.mock.timers.tick(2000);await tick();
  assert.equal(app.get('time').textContent,date(newer.completed_at));assert.equal(app.get('.er').hidden,true);assert.equal(start.disabled,false);assert.equal(start.textContent,t('重新测速'));
  context.mock.timers.tick(10000);await tick();assert.equal(app.gets.length,4);app.get('[data-speed-close]').onclick();
});
test('speed opening while a test is still running waits instead of offering a new one',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const newer=speedResult({completed_at:'2026-12-02T04:05:06Z'});let state={...speedHistory(),running:true};
  const app=speedFixture({get:async()=>state});await tick();await tick();
  const start=app.get('[data-speed-start]');assert.equal(start.disabled,true);assert.equal(start.textContent,t('等待任务结束'));assert.equal(app.gets.length,2);
  await start.onclick();assert.equal(app.posts.length,0);
  state={...speedHistory(newer),running:false};context.mock.timers.tick(2000);await tick();
  assert.equal(app.get('time').textContent,date(newer.completed_at));assert.equal(start.disabled,false);assert.equal(app.posts.length,0);app.get('[data-speed-close]').onclick();
  const closing=speedFixture({get:async()=>({...speedHistory(),running:true})});await tick();await tick();const reads=closing.gets.length;
  closing.get('[data-speed-close]').onclick();context.mock.timers.tick(10000);await tick();assert.equal(closing.gets.length,reads);assert.equal(closing.reads.at(-1).signal.aborted,true);
});
for(const outcome of ['finished','lost'])test('speed connection loss checks the server before reporting: '+outcome,async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const old=speedResult({completed_at:'2026-11-01T01:02:03Z'}),newer=speedResult({completed_at:'2026-12-02T04:05:06Z'});let state=speedHistory(old);
  const app=speedFixture({get:async()=>state,send:async()=>{throw Object.assign(new Error('Unable to reach the native backend.'),{code:'network_error',status:0})}});await tick();
  const start=app.get('[data-speed-start]');state={...speedHistory(old),running:true};
  await start.onclick();await tick();assert.equal(app.get('.er').hidden,true);assert.equal(start.disabled,true);
  state={...speedHistory(outcome==='finished'?newer:old),running:false};context.mock.timers.tick(2000);await tick();
  assert.equal(start.disabled,false);assert.equal(app.get('time').textContent,date(outcome==='finished'?newer.completed_at:old.completed_at));
  assert.equal(app.get('.er').hidden,outcome==='finished');assert.equal(app.posts.length,1);app.get('[data-speed-close]').onclick();
});
test('speed opening reads only GET, shows empty state and never auto-POSTs',async()=>{
  const app=speedFixture();await tick();assert.deepEqual(app.gets,[`devices/${B}/storage-benchmark`]);assert.equal(app.posts.length,0);assert.ok(app.reads[0].signal instanceof AbortSignal);assert.match(app.get('[data-speed-result]').textContent,/还没有测速记录/);app.get('[data-speed-close]').onclick();assert.equal(app.reads[0].signal.aborted,true);
});
test('speed GET renders saved metrics and completion time, then POST replaces them with confirmed results',async()=>{
  const old=speedResult({completed_at:'2026-11-01T01:02:03Z'}),newer=speedResult({completed_at:'2026-12-02T04:05:06Z'}),app=speedFixture({last:old,send:async()=>newer});await tick();
  assert.equal(app.posts.length,0);assert.equal(app.get('time').textContent,date(old.completed_at));assert.equal(app.get('[data-speed-start]').textContent,t('重新测速'));
  await app.get('[data-speed-start]').onclick();assert.equal(app.get('time').textContent,date(newer.completed_at));assert.equal(app.get('.er').hidden,true);assert.equal(app.posts.length,1);assert.equal(app.posts[0].method,'POST');app.get('[data-speed-close]').onclick();
});
for(const kind of ['failure','cancel','cleanup'])test('speed '+kind+' preserves the previously successful record',async()=>{
  const old=speedResult({completed_at:'2026-11-01T01:02:03Z'}),failure=kind==='cancel'?Object.assign(new Error('cancelled'),{name:'AbortError'}):Object.assign(new Error('write failed'),kind==='cleanup'?{details:{cleanup:{status:'failed',file:'.iphonebackup-speed-owned'}}}:{}),app=speedFixture({last:old,send:async()=>{throw failure}});await tick();
  const before=app.get('[data-speed-result]').textContent;await app.get('[data-speed-start]').onclick();assert.equal(app.get('[data-speed-result]').textContent,before);assert.equal(app.get('.er').hidden,false);assert.equal(app.get('[data-speed-start]').disabled,false);assert.equal(app.posts.length,1);
  if(kind==='cleanup')assert.match(app.get('.er').textContent,/\.iphonebackup-speed-owned/);assert.equal(app.effects.some(([type])=>type==='toast'),false);app.get('[data-speed-close]').onclick();
});
for(const action of ['close','backdrop','escape'])test('speed '+action+' cancels work without destroying the saved record',async()=>{
  const pending=deferred(),old=speedResult({completed_at:'2026-11-01T01:02:03Z'}),app=speedFixture({last:old,send:()=>pending.promise});await tick();const result=app.get('[data-speed-result]'),before=result.textContent,submit=app.get('[data-speed-start]').onclick();
  if(action==='close')app.get('[data-speed-close]').onclick();if(action==='backdrop')app.get('.bk').onclick();if(action==='escape')app.document.key('Escape');
  assert.equal(app.posts[0].options.signal.aborted,true);pending.resolve(speedResult());await submit;assert.equal(result.textContent,before);assert.equal(app.get('.shw'),null);
  app.ctx.A.storagespeed();await tick();assert.equal(app.get('time').textContent,date(old.completed_at));assert.equal(app.posts.length,1);app.get('[data-speed-close]').onclick();
});
for(const outcome of ['success','failure'])test('slow speed GET '+outcome+' finishes before a new test and preserves known history on failure',async()=>{
  const pending=deferred(),old=speedResult({completed_at:'2000-01-01T00:00:00Z'}),app=speedFixture({get:()=>pending.promise,send:async()=>{throw new Error('write failed')}});
  assert.equal(app.get('[data-speed-start]').disabled,true);await app.get('[data-speed-start]').onclick();assert.equal(app.posts.length,0);assert.match(app.get('[data-speed-result]').textContent,/正在读取上次测速/);
  if(outcome==='success')pending.resolve(speedHistory(old));else pending.reject(new Error('history unavailable'));await tick();
  assert.equal(app.get('[data-speed-start]').disabled,false);await app.get('[data-speed-start]').onclick();assert.equal(app.posts.length,1);
  if(outcome==='success')assert.equal(app.get('time').textContent,date(old.completed_at));else assert.match(app.get('[data-speed-result]').textContent,/暂时无法读取/);
  assert.doesNotMatch(app.get('[data-speed-result]').textContent,/还没有测速记录/);assert.match(app.get('.er').textContent,/write failed/);assert.equal(app.effects.length,0);app.get('[data-speed-close]').onclick();
});
for(const phase of ['GET','POST'])for(const change of ['identity','generation','device','directory','root'])test('speed '+phase+' isolates '+change+' before painting a delayed result',async()=>{
  const pending=deferred(),app=speedFixture(phase==='GET'?{get:()=>pending.promise}:{send:()=>pending.promise});if(phase==='POST')await tick();
  const result=app.get('[data-speed-result]'),before=result.textContent,start=app.get('[data-speed-start]'),work=phase==='POST'?start.onclick():null;
  if(change==='identity')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration++;if(change==='device')app.S.dev=C;if(change==='directory')app.settings.storage.relativePath='other';if(change==='root')app.settings.storage.rootId='/share/Other';
  pending.resolve(phase==='GET'?speedHistory(speedResult()):speedResult());await work;await tick();assert.equal(result.textContent,before);assert.equal(app.effects.some(([type])=>type==='toast'),false);
  const count=app.posts.length;await start.onclick();assert.equal(app.posts.length,count);app.get('[data-speed-close]')?.onclick();
});
for(const phase of ['GET','POST'])test('speed '+phase+' isolates nativePath changes when an authorized root is unavailable',async()=>{
  const pending=deferred(),app=speedFixture({storage:{rootId:null,nativePath:'/share/Old',displayLabel:'/share/Old'},...(phase==='GET'?{get:()=>pending.promise}:{send:()=>pending.promise})});if(phase==='POST')await tick();
  const result=app.get('[data-speed-result]'),before=result.textContent,work=phase==='POST'?app.get('[data-speed-start]').onclick():null;
  app.settings.storage={rootId:null,relativePath:'',nativePath:'/share/New',displayLabel:'/share/New'};
  const old=speedResult({directory:'/share/Old'});pending.resolve(phase==='GET'?{udid:B,directory:'/share/Old',last_result:old}:old);await work;await tick();app.get('[data-speed-close]')?.onclick();
  assert.equal(result.textContent,before,'rootId=null and an empty relativePath do not identify a native directory');
});

test('in-flight speed test disables start and rejects forged duplicate clicks',async()=>{
  const pending=deferred(),app=speedFixture({send:()=>pending.promise});await tick();const start=app.get('[data-speed-start]'),work=start.onclick();assert.equal(start.disabled,true);assert.equal(app.get('[data-speed-close]').disabled,false);await start.onclick();assert.equal(app.posts.length,1);
  pending.resolve(speedResult());await work;assert.equal(start.disabled,false);app.get('[data-speed-close]').onclick();
});
test('speed cancel button aborts the request and reports the cancellation without touching the saved record',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const pending=deferred(),old=speedResult({completed_at:'2026-11-01T01:02:03Z'});let state=speedHistory(old);
  const app=speedFixture({get:async()=>state,send:()=>pending.promise});await tick();
  const start=app.get('[data-speed-start]'),cancel=app.get('[data-speed-cancel]'),before=app.get('[data-speed-result]').textContent;
  assert.equal(cancel.hidden,true);
  const work=start.onclick();await tick();
  assert.equal(cancel.hidden,false);assert.equal(start.disabled,true);assert.match(app.get('[data-speed-state]').textContent,/已用 \d+ 秒/);
  state={...speedHistory(old),running:true};
  cancel.onclick();assert.equal(app.posts[0].options.signal.aborted,true);
  pending.reject(Object.assign(new Error('aborted'),{name:'AbortError',code:'aborted'}));await work;await tick();
  assert.equal(app.get('.er').hidden,false);assert.match(app.get('.er').textContent,/已取消这次测速/);
  assert.equal(app.get('[data-speed-result]').textContent,before);
  state=speedHistory(old);context.mock.timers.tick(2000);await tick();
  assert.equal(cancel.hidden,true);assert.equal(start.disabled,false);assert.equal(app.posts.length,1);
  app.get('[data-speed-close]').onclick();
});
test('speed unconfirmed save shows measured result with warning, not a saved success toast',async()=>{
  const app=speedFixture({send:async()=>speedResult({result_saved:false,save_error:'disk full'})});await tick();await app.get('[data-speed-start]').onclick();assert.match(app.get('[data-speed-result]').textContent,/10 MB\/s/);assert.equal(app.get('.er').hidden,false);assert.match(app.get('.er').textContent,/未能确认记录已保存/);assert.equal(app.effects.some(([type])=>type==='toast'),false);app.get('[data-speed-close]').onclick();
});
test('speed failed history read is explicit, never invents a result or starts a test',async()=>{
  const app=speedFixture({get:async()=>{throw new Error('history unavailable')}});await tick();assert.equal(app.posts.length,0);assert.match(app.get('[data-speed-result]').textContent,/暂时无法读取/);assert.equal(app.get('.er').textContent,'history unavailable');assert.equal(app.get('time'),null);app.get('[data-speed-close]').onclick();
});

test('schedule and speed English covers every static and conditional Chinese key without duplicate catalog entries',async()=>{
  const source=await readFile(new URL('../webui/js/more.js',import.meta.url),'utf8');
  const scoped=source.slice(source.indexOf('  const every='),source.indexOf('  let encryptionOperation='))+source.slice(source.indexOf('  let storageTest='),source.indexOf('  // 保存位置'));
  const keys=[...new Set([...scoped.matchAll(/'([^']*)'/g)].map(match=>match[1]).filter(value=>/\p{Script=Han}/u.test(value)))];assert.ok(keys.length>=72);
  // Include conditional branches and preset detail strings, not only t('literal').
  for(const key of ['每周一次','电量不低于','正在测速…','等待任务结束','22:00 – 次日 06:00'])assert.ok(keys.includes(key));
  const previous=globalThis.document;let english;
  try{globalThis.document={documentElement:{lang:'en'}};english=await import('../webui/js/i18n.js?offline-schedule-english')}finally{globalThis.document=previous}
  for(const key of keys){assert.equal(english.hasMessage(key),true,key);const value=english.t(key);assert.doesNotMatch(value,/\p{Script=Han}/u,key);assert.deepEqual([...value.matchAll(/\{\d+\}/g)].map(match=>match[0]).sort(),[...key.matchAll(/\{\d+\}/g)].map(match=>match[0]).sort(),key)}
  const catalog=await readFile(new URL('../webui/js/catalog-next.js',import.meta.url),'utf8'),entries=[...catalog.matchAll(/^\s*"([^"]+)":/gm)].map(match=>match[1]);assert.equal(entries.length,new Set(entries).size,'catalog-next keys must not be duplicated');
});

const realTask=(target=B,transport='usb')=>({id:TASK,kind:'restore',native:true,deviceId:target,backupId:BACKUP,transport,state:'queued'});

const normalSpace={status:'ok',backupBytes:100,capacityBytes:1000,freeBytes:800};
const lowSpace={status:'low',backupBytes:100,capacityBytes:1000,freeBytes:20};
test('selecting a target immediately reads synthetic space without permission writes or restore preview',async()=>{
  const app=await fixture().open();assert.equal(app.spaces.length,1);
  const request=app.spaces[0];assert.equal(request.route,'restore/space');assert.equal(request.method,'POST');assert.equal(request.timeoutMs,22000);assert.ok(request.signal instanceof AbortSignal);
  assert.deepEqual(request.body,{backupId:BACKUP,targetDeviceId:B,transport:'usb',setupUSB:false,backupBytes:100});
  assert.equal(app.posts.length,0);assert.equal(app.get('[data-space]').hidden,false);assert.match(app.get('[data-space]').textContent,/100 B.*800 B/);
  assert.ok(app.get('[data-space]').textContent.includes(t('仅按已知设备容量与备份大小估算，正式提交前由后端重新检查。')));
  assert.equal(app.get('[data-space-risk]').hidden,true);assert.equal(app.get('[type=submit]').disabled,false);app.get('[data-no]').onclick();
});

for(const permission of [false,true])test('pending space disables submit including forged events, but cancel stays available; permission '+permission,async()=>{
  const pending=deferred(),app=await fixture({permission,space:()=>pending.promise}).open();app.confirm();app.get('[name=password]').value='secret';
  assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[type=submit]').getAttribute('aria-busy'),'true');assert.equal(app.get('[data-no]').disabled,false);
  assert.equal(app.get('[data-space]').textContent,t('正在读取目标设备的剩余空间…'));await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('[name=password]').value,'');
  pending.resolve(normalSpace);await tick();assert.equal(app.get('[type=submit]').disabled,!permission);assert.equal(app.get('[name=allowRestore]').disabled,!permission);assert.equal(app.get('[type=submit]').getAttribute('aria-busy'),'false');assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

for(const change of ['target','transport'])test('space '+change+' change aborts old reads and ignores success/error after selection returns',async()=>{
  const requests=[],app=await fixture({space:()=>{const request=deferred();requests.push(request);return request.promise}}).open();
  app.confirm();app.get('[name=password]').value='old secret';app.get('[name=acceptLowSpace]').checked=true;
  const select=app.get(change==='target'?'[name=targetDeviceId]':'[name=transport]');select.value=change==='target'?C:'network';select.onchange();await tick();
  assert.equal(app.spaces[0].signal.aborted,true);assert.equal(app.get('[name=password]').value,'');assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=acceptLowSpace]').checked,false);
  assert.deepEqual(app.spaces[1].body,{backupId:BACKUP,targetDeviceId:change==='target'?C:B,transport:'network',setupUSB:false,backupBytes:100});
  select.value=change==='target'?B:'usb';select.onchange();await tick();assert.equal(app.spaces[1].signal.aborted,true);
  requests[2].resolve(normalSpace);await tick();requests[0].resolve({status:'capacity_insufficient',backupBytes:9000,capacityBytes:1});requests[1].reject(Object.assign(new Error('stale account error'),{status:401}));await tick();
  assert.match(app.get('[data-space]').textContent,/100 B.*800 B/);assert.doesNotMatch(app.get('[data-space]').textContent,/9000|超过/);assert.equal(app.get('[type=submit]').disabled,false);assert.equal(app.effects.length,0);assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

for(const change of ['offline','connection','silent-selection'])test('pending space follows target '+change+' without change events',async()=>{
  const requests=[],app=await fixture({space:()=>{const request=deferred();requests.push(request);return request.promise}}).open();app.confirm();app.get('[name=password]').value='secret';
  if(change==='offline')app.S.devices.find(value=>value.id===B).connected=false;
  if(change==='connection')app.S.devices.find(value=>value.id===B).connection='network';
  if(change==='silent-selection'){app.get('[name=targetDeviceId]').value=C;app.get('[name=transport]').value='network'}
  await new Promise(resolve=>setTimeout(resolve,300));assert.equal(app.spaces[0].signal.aborted,true);
  // A different target needs a new review; the same target dropping off for a moment keeps what was entered.
  const kept=change!=='silent-selection';assert.equal(app.get('[name=password]').value,kept?'secret':'');assert.equal(app.get('[name=reviewed]').checked,kept);
  if(kept)assert.equal(app.get('[data-phase]').textContent,t('目标设备暂时没有按所选方式连上，重新连上后可以继续。'));
  if(change==='silent-selection'){assert.equal(app.spaces.length,2);requests[1].resolve(normalSpace);await tick();assert.equal(app.get('[type=submit]').disabled,true,'a target change cannot inherit old permission')}
  else assert.equal(app.get('[data-space]').hidden,true);
  requests[0].resolve(lowSpace);await tick();assert.equal(app.get('[type=submit]').disabled,true);assert.doesNotMatch(app.get('[data-space]').textContent,/仅剩/);assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

for(const action of ['cancel','backdrop','escape','external-off','external-remove','replacement'])test('pending space '+action+' aborts and ignores late results',async()=>{
  const requests=[],app=await fixture({encrypted:null,space:()=>{const request=deferred();requests.push(request);return request.promise}}).open();
  const s=app.get('.shw'),note=app.get('[data-space]'),input=app.get('[name=password]');input.value='secret';
  if(action==='cancel')app.get('[data-no]').onclick();if(action==='backdrop')app.get('.bk').onclick();if(action==='escape')app.document.key('Escape');if(action==='external-off')s.classList.add('off');if(action==='external-remove')s.remove();if(action==='replacement')app.ctx.A.restore(BACKUP);
  await tick();assert.equal(app.spaces[0].signal.aborted,true);requests[0].resolve(lowSpace);if(requests[1])requests[1].resolve(normalSpace);await tick();
  assert.doesNotMatch(note.textContent,/仅剩/);assert.equal(input.value,'');assert.equal(app.posts.length,0);assert.equal(app.effects.length,0);app.get('[data-no]')?.onclick();
});

for(const change of ['identity','generation'])test('pending space isolates '+change+' even without DOM updates',async()=>{
  const pending=deferred(),app=await fixture({space:()=>pending.promise}).open(),note=app.get('[data-space]'),input=app.get('[name=password]');input.value='secret';
  if(change==='identity')app.S.user={id:'bob'};else app.S.identityGeneration++;
  await new Promise(resolve=>setTimeout(resolve,300));assert.equal(app.spaces[0].signal.aborted,true);assert.equal(app.get('.shw'),null);assert.equal(input.value,'');
  pending.resolve(lowSpace);await tick();assert.doesNotMatch(note.textContent,/仅剩/);assert.equal(app.posts.length,0);
});

for(const field of ['createdAt','committedAt','size','encrypted','native','locationAvailable','removed'])test('pending source '+field+' change aborts old space without DOM updates; only a replaced source clears review',async()=>{
  const requests=[],app=await fixture({space:()=>{const request=deferred();requests.push(request);return request.promise}}).open();app.confirm();app.get('[name=password]').value='secret';app.get('[name=acceptLowSpace]').checked=true;
  if(field==='removed')app.S.backups=[];else app.S.backups[0][field]=({createdAt:'2026-12-02T11:00:00Z',committedAt:'2026-12-02T11:00:00Z',size:200,encrypted:true,native:{source:{kind:'snapshot',store_id:'updated'}},locationAvailable:false})[field];
  await new Promise(resolve=>setTimeout(resolve,300));assert.equal(app.spaces[0].signal.aborted,true);
  const available=field!=='locationAvailable'&&field!=='removed';assert.equal(app.spaces.length,available?2:1);
  assert.equal(app.get('[name=password]').value,available?'':'secret');assert.equal(app.get('[name=reviewed]').checked,!available);assert.equal(app.get('[name=acceptLowSpace]').checked,false);
  if(!available)assert.equal(app.get('[data-phase]').textContent,t('暂时读不到这份备份，读到后可以继续。'));
  if(available){assert.equal(app.get('[type=submit]').disabled,true);requests[1].resolve(normalSpace);await tick()}
  requests[0].resolve(lowSpace);await tick();assert.doesNotMatch(app.get('[data-space]').textContent,/仅剩/);assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

for(const status of ['unknown','capacity_unknown'])test('space '+status+' shows unknown facts and still requires authoritative preflight',async()=>{
  const app=await fixture({space:{status,backupBytes:null,capacityBytes:null,freeBytes:null,estimated:true}}).open();
  assert.ok(app.get('[data-space]').textContent.startsWith(t(status==='unknown'?'备份大小还没有读到，暂时无法估算空间。':'无法读取目标设备的总容量，请重新连接后检查')));assert.doesNotMatch(app.get('[data-space]').textContent,/100 B|800 B|1000 B/);assert.equal(app.get('[data-space-risk]').hidden,true);assert.equal(app.get('[type=submit]').disabled,false);
  app.confirm();await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);
});

test('space read failure presents unknown instead of fabricated capacity and does not write',async()=>{
  const app=await fixture({space:async()=>{throw new Error('local space unavailable')}}).open();
  assert.equal(app.get('[data-space]').textContent,t('无法读取目标设备的剩余空间。正式提交前会重新检查。'));assert.equal(app.get('[type=submit]').disabled,false);assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

test('current space authentication failure closes form, clears password and never writes',async()=>{
  const pending=deferred(),identity=Object.assign(new Error('space identity expired'),{status:401}),app=await fixture({space:()=>pending.promise}).open(),input=app.get('[name=password]');input.value='secret';
  pending.reject(identity);await tick();assert.equal(app.get('.shw'),null);assert.equal(input.value,'');assert.equal(app.effects.find(value=>value[0]==='fail')[1],identity);assert.equal(app.posts.length,0);assert.equal(app.spaces[0].signal.aborted,true);
});

test('the consent boxes carry no change handlers, so either can be ticked first',async()=>{
  const app=await fixture().open();
  for(const node of [app.get('form'),...['allowRestore','acceptLowSpace','reviewed'].map(name=>app.get(`[name=${name}]`))]){
    for(const handler of ['onchange','oninput','onclick'])assert.equal(node[handler],undefined,`${node.name||'form'} ${handler}`);
    assert.equal(node.listeners.size,0);
  }
  app.get('[name=reviewed]').checked=true;app.get('[name=allowRestore]').checked=true;await new Promise(resolve=>setTimeout(resolve,300));
  assert.equal(app.get('[name=reviewed]').checked,true);await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);
});

test('background status of the latest backup changing does not undo a completed review',async()=>{
  const app=fixture();app.S.backups[0].native={source:{kind:'current',available:true,can_delete:true}};await app.open();app.confirm();
  app.S.backups=[{...app.S.backups[0],native:{source:{kind:'current',available:true,can_delete:false,error_code:'device_busy'}}}];
  await new Promise(resolve=>setTimeout(resolve,300));
  assert.equal(app.get('[name=allowRestore]').checked,true);assert.equal(app.get('[name=reviewed]').checked,true);assert.equal(app.get('.er').hidden,true);assert.equal(app.spaces.length,1);
  await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);assert.equal(app.effects.filter(([type])=>type==='started').length,1);
});

test('size and encryption filled in after opening refresh the space estimate and keep the review',async()=>{
  const app=fixture({space:({body})=>({status:body.backupBytes===null?'unknown':'ok',backupBytes:body.backupBytes,capacityBytes:1000,freeBytes:800,estimated:true})});
  Object.assign(app.S.backups[0],{size:null,encrypted:null});await app.open();
  assert.equal(app.spaces[0].body.backupBytes,null);assert.ok(app.get('[data-space]').textContent.startsWith(t('备份大小还没有读到，暂时无法估算空间。')));
  app.confirm();app.get('[name=password]').value='kept';
  app.S.backups=[{...app.S.backups[0],size:100,encrypted:false}];await new Promise(resolve=>setTimeout(resolve,300));
  assert.equal(app.spaces.length,2);assert.equal(app.spaces[0].signal.aborted,true);assert.equal(app.spaces[1].body.backupBytes,100);assert.match(app.get('[data-space]').textContent,/100 B.*800 B/);
  assert.equal(app.get('[name=reviewed]').checked,true);assert.equal(app.get('[name=password]').value,'kept');assert.equal(app.get('[data-password-field]').hidden,true);assert.equal(app.get('.er').hidden,true);
  await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);assert.equal(app.posts[1].body.password,'');
});

for(const same of [true,false])test('a source that drops out and returns '+(same?'unchanged keeps':'replaced clears')+' the review',async()=>{
  const app=await fixture({encrypted:true}).open();app.confirm();app.get('[name=password]').value='secret';const backups=app.S.backups;
  app.S.backups=[];await new Promise(resolve=>setTimeout(resolve,300));
  assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-phase]').textContent,t('暂时读不到这份备份，读到后可以继续。'));assert.equal(app.get('[data-space]').hidden,true);
  assert.equal(app.get('[name=reviewed]').checked,true);assert.equal(app.get('[name=password]').value,'secret');
  app.S.backups=same?backups:[{...backups[0],createdAt:'2026-12-02T10:00:00Z'}];await new Promise(resolve=>setTimeout(resolve,300));
  assert.equal(app.spaces.length,2);assert.equal(app.get('[type=submit]').disabled,false);assert.equal(app.get('[data-phase]').textContent,'');assert.equal(app.get('[name=allowRestore]').checked,true);
  assert.equal(app.get('[name=reviewed]').checked,same);assert.equal(app.get('[name=password]').value,same?'secret':'');
  if(!same){assert.equal(app.get('.er').textContent,t('备份来源已更新，请重新核对来源信息后再确认。'));await app.submit();assert.equal(app.posts.length,0);app.get('[data-no]').onclick();return}
  await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);assert.equal(app.posts[1].body.password,'secret');
});

test('a failed preflight keeps both consents; one more click starts the restore',async()=>{
  let failing=true;const app=await fixture({send:async(route,body)=>{
    if(route!=='restore/preview')return realTask();if(failing){failing=false;throw new Error('preview connection lost')}return preview(body.transport);
  }}).open();
  app.confirm();await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview']);assert.equal(app.get('.er').textContent,'preview connection lost');
  assert.equal(app.get('[name=allowRestore]').checked,true);assert.equal(app.get('[name=reviewed]').checked,true);assert.equal(app.get('[type=submit]').disabled,false);
  await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore/preview','restore']);assert.equal(app.effects.filter(([type])=>type==='started').length,1);
});

test('estimated warning appears only for estimated results',async()=>{
  const app=await fixture({space:normalSpace}).open();assert.doesNotMatch(app.get('[data-space]').textContent,/估算/);app.get('[data-no]').onclick();
});

test('initial capacity-insufficient space blocks permission writes and forged restore submission',async()=>{
  const app=await fixture({permission:false,space:{status:'capacity_insufficient',backupBytes:1100,capacityBytes:1000,freeBytes:800,estimated:true}}).open();
  assert.match(app.get('[data-space]').textContent,/超过.*总容量/);assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-space-risk]').hidden,true);
  app.confirm();app.get('[name=acceptLowSpace]').checked=true;await app.submit();assert.equal(app.posts.length,0);app.get('[data-no]').onclick();
});

test('initial low space requires independent risk opt-in and preflight replaces estimated facts',async()=>{
  const app=await fixture({encrypted:true,space:{...lowSpace,estimated:true},send:async(route,body)=>route==='restore/preview'?preview(body.transport,lowSpace,{encrypted:true}):realTask()}).open();
  assert.equal(app.get('[data-space-risk]').hidden,false);assert.equal(app.get('[name=acceptLowSpace]').checked,false);
  app.get('[name=password]').value='first';app.confirm();await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview']);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=password]').value,'');assert.doesNotMatch(app.get('[data-space]').textContent,/估算/);
  app.get('[name=acceptLowSpace]').checked=true;
  app.get('[name=password]').value='second';app.confirm();await app.submit();assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore/preview','restore']);assert.equal(app.posts.at(-1).body.acceptLowSpace,true);assert.equal(app.posts.at(-1).body.password,'second');
});

for(const result of ['ok','capacity_insufficient'])test('authoritative '+result+' preflight replaces estimated low space without bypassing checks',async()=>{
  const authoritative=result==='ok'?normalSpace:{status:result,backupBytes:1100,capacityBytes:1000};
  const app=await fixture({space:{...lowSpace,estimated:true},send:async(route,body)=>route==='restore/preview'?preview(body.transport,authoritative):realTask()}).open();
  app.get('[name=acceptLowSpace]').checked=true;app.confirm();await app.submit();
  assert.equal(app.get('[data-space-risk]')?.hidden??true,true);assert.equal(app.posts.length,result==='ok'?2:1);
  if(result!=='ok'){assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[name=acceptLowSpace]').checked,false);assert.doesNotMatch(app.get('[data-space]').textContent,/估算/);app.get('[data-no]').onclick()}
});

for(const stage of ['permission','preview','start'])test('same-account generation change during '+stage+' cannot start or acknowledge restore',async()=>{
  let reads=0;const pending=deferred(),app=await fixture({get:()=>++reads===2&&stage==='permission'?pending.promise:{restoreEnabled:true},send:route=>route===(stage==='preview'?'restore/preview':'restore')?pending.promise:preview()}).open();app.confirm();const submission=app.submit();await tick();assert.deepEqual(app.gets,[`devices/${B}/settings`,`devices/${B}/settings`]);assert.equal(app.posts.length,stage==='permission'?0:stage==='start'?2:1);app.S.identityGeneration++;
  pending.resolve(stage==='permission'?{restoreEnabled:true}:stage==='preview'?preview():realTask());await submission;assert.equal(app.effects.some(value=>value[0]==='started'),false);assert.equal(app.effects.find(value=>value[0]==='fail')[1].code,'account_identity_changed');assert.equal(app.posts.length,stage==='permission'?0:stage==='start'?2:1);
});

test('restore start timeout never retries and leaves only manual all-task inspection',async()=>{
  const app=await fixture({send:async route=>{if(route==='restore/preview')return preview();throw Object.assign(new Error('restore start timed out'),{name:'TimeoutError'})}}).open();app.confirm();await app.submit();
  assert.equal(app.posts.length,2);assert.equal(app.get('[type=submit]').disabled,true);assert.match(app.get('.er').textContent,/不能在此重复还原/);app.confirm();await app.submit();assert.equal(app.posts.length,2);await app.get('[data-tasks]').onclick();assert.equal(app.get('.shw'),null);
});

// Explicit status reads and late-response guards are exercised in next-workflow.
// Keep the restore change-isolation check on the unchanged password submission.
test('encryption password submission remains unchanged by restore and status-read separation',async()=>{
  const source=await readFile(new URL('../webui/js/more.js',import.meta.url),'utf8');
  for(const [start,end,hash] of [
    ['  A.encform=operation=>','  // 恢复：','6eecd2afb15a8f0313d403cc43314b9a9db0ebe520085306d6dab0bce8bc94a3']
  ]){
    const from=source.indexOf(start),to=source.indexOf(end,from);
    assert.ok(from>=0&&to>from);
    assert.equal(createHash('sha256').update(source.slice(from,to)).digest('hex'),hash);
  }
});

test('sheet renders offline source, date, tri-state encryption and target OS/capacity without writing',async()=>{
  for(const encrypted of [true,false,null]){
    const app=await fixture({encrypted,permission:false}).open();
    assert.equal(app.posts.length,0);assert.deepEqual(app.gets,[`devices/${B}/settings`]);
    assert.equal(app.get('[name=targetDeviceId]').value,B);assert.equal(app.get('[name=transport]').value,'usb');
    assert.ok(app.get('[data-source]').textContent.includes('Source <&>'));assert.equal(app.get('[data-source]').querySelector('script'),null);
    assert.ok(app.get('[data-source]').textContent.includes(date(app.S.backups[0].createdAt)));
    assert.ok(app.get('[data-source]').textContent.includes(t(encrypted===true?'已加密':encrypted===false?'未加密':'加密状态尚未确认')));
    assert.ok(app.get('[data-target]').textContent.includes('18.1'));assert.ok(app.get('[data-target]').textContent.includes(bytes(1000)));
    assert.equal(app.get('[data-password-field]').hidden,encrypted===false);assert.equal(app.get('[name=allowRestore]').checked,false);
    assert.equal(app.get('.er').getAttribute('role'),'alert');
    assert.deepEqual(app.get('form').querySelectorAll('input').map(x=>x.attrs.name).sort(),['acceptLowSpace','allowRestore','password','reviewed']);
    app.get('[data-no]').onclick();
  }
});

test('default target falls back to first online paired device; targets and transports follow availability',async()=>{
  const setup=fixture(),devices=[setup.phone(A,{connected:false}),setup.phone(B,{paired:false}),setup.phone(C,{connection:'network'})];
  const app=await fixture({devices,selected:A}).open();
  assert.equal(app.get('[name=targetDeviceId]').value,C);assert.equal(app.get('[name=targetDeviceId]').children.length,1);
  assert.deepEqual(app.get('[name=transport]').children.map(x=>x.value),['network']);assert.equal(app.get('[name=transport]').value,'network');
  app.confirm();await app.submit();assert.equal(app.posts[0].body.setupUSB,false);assert.equal(app.posts[0].body.transport,'network');assert.equal(app.effects.at(-1)[0],'started');
});

test('target change clears password and all consent, rereads permission and replaces transports',async()=>{
  const app=await fixture({encrypted:null}).open();app.confirm();app.get('[name=password]').value=' secret ';app.get('[name=acceptLowSpace]').checked=true;
  const target=app.get('[name=targetDeviceId]');target.value=C;target.onchange();await tick();
  assert.equal(app.get('[name=password]').value,'');assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=acceptLowSpace]').checked,false);
  assert.equal(app.get('[name=transport]').value,'network');assert.deepEqual(app.get('[name=transport]').children.map(x=>x.value),['network']);assert.equal(app.gets.at(-1),`devices/${C}/settings`);assert.equal(app.posts.length,0);
});

for(const permission of [false,true])test(`permission ${permission} cannot bypass settings or the independent opt-in and final review`,async()=>{
  const app=await fixture({permission}).open();
  assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=allowRestore]').disabled,!permission);assert.equal(app.get('[type=submit]').disabled,!permission);
  assert.equal(app.get('[data-settings-open]').hidden,permission);assert.equal(app.get('[data-settings-retry]').hidden,permission);
  app.get('[name=reviewed]').checked=true;await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('.er').hidden,false);
  assert.equal(app.get('[name=reviewed]').checked,true,'a rejected submit keeps the review');app.get('[name=allowRestore]').checked=true;app.get('[name=reviewed]').checked=false;await app.submit();assert.equal(app.posts.length,0);assert.deepEqual(app.gets,[`devices/${B}/settings`]);
  app.confirm();await app.submit();
  if(!permission){
    assert.equal(app.posts.length,0);assert.deepEqual(app.gets,[`devices/${B}/settings`]);assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[name=allowRestore]').disabled,true);
    assert.equal(app.get('[data-permission-status]').textContent,t('请先在目标设备设置中开启允许还原，再重新确认。'));assert.equal(app.get('.er').textContent,t('请先在目标设备设置中开启允许还原，再重新确认。'));
    assert.equal(app.get('[data-settings-open]').hidden,false);assert.equal(app.get('[data-settings-retry]').hidden,false);assert.equal(app.effects.length,0);app.get('[data-no]').onclick();return;
  }
  assert.deepEqual(app.posts.map(x=>x.route),['restore/preview','restore']);assert.deepEqual(app.gets,[`devices/${B}/settings`,`devices/${B}/settings`]);
  assert.equal(app.effects.filter(x=>x[0]==='started').length,1);assert.equal(app.effects.find(x=>x[0]==='started')[1].id,TASK);
});

for(const targetId of [B,C])test('disabled permission opens settings for the actual target and clears secrets before navigation: '+targetId,async()=>{
  const app=await fixture({encrypted:true,permission:false}).open();
  if(targetId!==B){app.get('[name=targetDeviceId]').value=targetId;app.get('[name=targetDeviceId]').onchange();await tick()}
  const sheet=app.get('.shw'),input=app.get('[name=password]'),navigate=app.ctx.openDevice;input.value=' confidential ';app.get('[data-reveal]').onclick({currentTarget:app.get('[data-reveal]')});assert.equal(input.type,'text');
  app.ctx.openDevice=(id,tab)=>{assert.equal(sheet.isConnected,false);assert.equal(input.value,'');assert.equal(input.type,'password');navigate(id,tab)};
  assert.equal(app.get('[data-settings-open]').hidden,false);assert.equal(app.get('[data-settings-open]').disabled,false);await app.get('[data-settings-open]').onclick();await tick();
  assert.deepEqual(app.effects,[['open-device',targetId,'set']]);assert.equal(app.get('.shw'),null);assert.equal(input.value,'');assert.equal(input.type,'password');assert.equal(app.posts.length,0);
  assert.deepEqual(app.gets,targetId===B?[`devices/${B}/settings`]:[`devices/${B}/settings`,`devices/${C}/settings`]);
});

test('retry only rereads permission enabled externally and never checks either consent for the user',async()=>{
  let enabled=false;const app=await fixture({encrypted:true,get:async()=>({restoreEnabled:enabled})}).open();
  assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);
  await app.get('[data-settings-retry]').onclick();assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-settings-open]').hidden,false);assert.equal(app.posts.length,0);
  enabled=true;app.confirm();app.get('[name=password]').value='old secret';await app.get('[data-settings-retry]').onclick();
  assert.deepEqual(app.gets,Array(3).fill(`devices/${B}/settings`));assert.equal(app.posts.length,0);assert.equal(app.effects.length,0);assert.equal(app.get('[name=password]').value,'');
  assert.equal(app.get('[type=submit]').disabled,false);assert.equal(app.get('[name=allowRestore]').disabled,false);assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[data-settings-open]').hidden,true);assert.equal(app.get('[data-settings-retry]').hidden,true);
  await app.submit();assert.equal(app.posts.length,0);assert.equal(app.gets.length,3);app.get('[name=allowRestore]').checked=true;await app.submit();assert.equal(app.posts.length,0);assert.equal(app.gets.length,3);
  app.confirm();app.get('[name=password]').value='new secret';await app.submit();assert.deepEqual(app.gets,Array(4).fill(`devices/${B}/settings`));assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);assert.equal(app.posts[1].body.password,'new secret');assert.equal(app.effects.filter(([type])=>type==='started').length,1);
});

test('loading, failed or malformed settings cannot be treated as permission success',async()=>{
  for(const value of [null,{}, {restoreEnabled:'true'}, {restoreEnabled:1}]){
    const app=await fixture({get:async()=>value}).open();app.confirm();await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-settings-retry]').hidden,false);assert.equal(app.get('.er').hidden,false);app.get('[data-no]').onclick();
  }
  const read=deferred(),app=await fixture({get:()=>read.promise}).open();app.confirm();await app.submit();assert.equal(app.posts.length,0);read.reject(new Error('settings GET failed'));await tick();assert.equal(app.get('.er').textContent,'settings GET failed');assert.equal(app.effects.some(x=>x[0]==='started'),false);
});

test('stale permission responses do not authorize a new target',async()=>{
  const first=deferred(),second=deferred(),app=await fixture({get:route=>route.includes(B)?first.promise:second.promise}).open();
  app.get('[name=targetDeviceId]').value=C;app.get('[name=targetDeviceId]').onchange();first.resolve({restoreEnabled:true});await tick();
  app.confirm();await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('[type=submit]').disabled,true);
  second.resolve({restoreEnabled:false});await tick();assert.equal(app.get('[name=allowRestore]').checked,true,'reading settings does not invent a checkbox change');
  app.get('[data-no]').onclick();
});

for(const outcome of ['false','malformed','error'])test('submission permission GET '+outcome+' never previews or starts and requires read-only retry',async()=>{
  let reads=0;const app=await fixture({encrypted:true,get:async()=>{
    if(++reads!==2)return {restoreEnabled:true};if(outcome==='error')throw new Error('settings recheck failed');return outcome==='false'?{restoreEnabled:false}:{};
  }}).open();app.confirm();const input=app.get('[name=password]');input.value=' confidential ';app.get('[data-reveal]').onclick({currentTarget:app.get('[data-reveal]')});await app.submit();
  assert.deepEqual(app.gets,[`devices/${B}/settings`,`devices/${B}/settings`]);assert.equal(app.posts.length,0);assert.equal(app.effects.some(x=>x[0]==='started'),false);assert.equal(app.get('.er').hidden,false);
  assert.equal(input.value,'');assert.equal(input.type,'password');assert.equal(app.get('[name=reviewed]').checked,true);assert.equal(app.get('[name=allowRestore]').disabled,true);assert.equal(app.get('[data-settings-retry]').hidden,false);assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-settings-open]').hidden,outcome!=='false');
  assert.equal(app.get('[data-permission-status]').textContent,t(outcome==='false'?'请先在目标设备设置中开启允许还原，再重新确认。':'还原许可读取失败，不能开始还原。'));
  app.confirm();input.value='must not persist';await app.submit();assert.equal(input.value,'');assert.equal(app.posts.length,0,'a revoked or unknown permission must first be reread');assert.equal(app.gets.length,2);
  await app.get('[data-settings-retry]').onclick();assert.deepEqual(app.gets,Array(3).fill(`devices/${B}/settings`));assert.equal(app.posts.length,0);assert.equal(app.get('[type=submit]').disabled,false);assert.equal(app.get('[name=allowRestore]').disabled,false);assert.equal(app.get('[data-settings-retry]').hidden,true);assert.equal(app.get('.er').hidden,true);
  assert.equal(input.value,'');assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);await app.submit();assert.equal(app.posts.length,0);assert.equal(app.gets.length,3);
  app.confirm();input.value='fresh secret';await app.submit();assert.deepEqual(app.gets,Array(4).fill(`devices/${B}/settings`));assert.deepEqual(app.posts.map(value=>value.route),['restore/preview','restore']);assert.equal(app.posts[1].body.password,'fresh secret');assert.equal(app.effects.filter(([type])=>type==='started').length,1);
});

for(const change of ['source','source-replaced','source-directory','target','target-removed','offline','transport'])test('submission permission GET revalidates '+change+' before any preview',async()=>{
  let reads=0;const check=deferred(),app=await fixture({encrypted:true,get:()=>++reads===2?check.promise:{restoreEnabled:true}}).open();app.confirm();const input=app.get('[name=password]');input.value='secret';const pending=app.submit();await tick();
  assert.deepEqual(app.gets,[`devices/${B}/settings`,`devices/${B}/settings`]);assert.equal(app.posts.length,0);assert.equal(input.value,'');assert.ok(app.get('form').querySelectorAll('button,input,select').every(value=>value.disabled));
  await app.submit();assert.equal(app.gets.length,2);assert.equal(app.posts.length,0);
  if(change==='source')app.S.backups=[];
  if(change==='source-replaced')app.S.backups[0].createdAt='2026-12-02T10:00:00Z';
  if(change==='source-directory')app.S.backups[0].locationAvailable=false;
  if(change==='target'){app.get('[name=targetDeviceId]').value=C;app.get('[name=transport]').value='network'}
  if(change==='target-removed')app.S.devices=app.S.devices.filter(value=>value.id!==B);
  if(change==='offline')app.S.devices.find(value=>value.id===B).connected=false;
  if(change==='transport')app.S.devices.find(value=>value.id===B).connection='network';
  check.resolve({restoreEnabled:true});await pending;await tick();assert.equal(app.posts.length,0);assert.equal(app.effects.some(([type])=>type==='started'),false);assert.equal(input.value,'');assert.equal(input.type,'password');assert.equal(app.get('[name=reviewed]').checked,!['source-replaced','target'].includes(change),'only a different source or target needs a new review');assert.equal(app.gets.length,2);
  // Selection reconciliation can reset the old error; a fresh submit must still be rejected.
  await app.submit();assert.equal(app.posts.length,0);assert.equal(app.gets.length,2);assert.equal(app.get('.er').hidden,false);
  if(['target','target-removed','offline'].includes(change)){assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.get('[data-settings-retry]').hidden,false)}
  app.get('[data-no]').onclick();
});

for(const encrypted of [true,null])test(`password preserves significant spaces and supports reveal/hide (${encrypted})`,async()=>{
  const app=await fixture({encrypted}).open(),input=app.get('[name=password]'),reveal=app.get('[data-reveal]');
  input.value='  old backup 密码  ';reveal.onclick({currentTarget:reveal});assert.equal(input.type,'text');reveal.onclick({currentTarget:reveal});assert.equal(input.type,'password');
  app.confirm();await app.submit();assert.equal(app.posts.find(x=>x.route==='restore').body.password,'  old backup 密码  ');assert.equal(app.posts.find(x=>x.route==='restore').original.password,'');assert.equal(input.value,'');assert.equal(input.type,'password');
});

test('known unencrypted backup never sends a hidden password; invalid encrypted passwords cannot write',async()=>{
  const plain=await fixture().open();plain.get('[name=password]').value='not for this backup';plain.confirm();await plain.submit();assert.equal(plain.posts.find(x=>x.route==='restore').body.password,'');
  for(const password of ['', 'x\ny','密'.repeat(86)]){
    const app=await fixture({encrypted:true}).open(),input=app.get('[name=password]');input.value=password;app.confirm();await app.submit();assert.equal(app.posts.length,0);assert.equal(input.value,'');assert.equal(app.get('.er').hidden,false);app.get('[data-no]').onclick();
  }
});

test('new encryption found by preflight reveals password, clears secrets and waits for explicit resubmission',async()=>{
  let count=0;const app=await fixture({encrypted:null,send:async(route,body)=>{
    count++;return route==='restore/preview'?preview(body.transport,undefined,{encrypted:true}):realTask();
  }}).open();app.confirm();await app.submit();
  assert.equal(count,1);assert.equal(app.get('[data-password-field]').hidden,false);assert.equal(app.get('[name=password]').required,true);assert.equal(app.get('[name=password]').value,'');assert.equal(app.get('[name=reviewed]').checked,true);
  app.get('[name=password]').value=' backup password ';app.confirm();await app.submit();assert.equal(count,3);assert.equal(app.posts.at(-1).body.password,' backup password ');
});

test('low-space preview returns without starting; a separate risk checkbox and new review are required',async()=>{
  const low={status:'low',backupBytes:100,capacityBytes:1000,freeBytes:20};
  const app=await fixture({encrypted:true,send:async(route,body)=>route==='restore/preview'?preview(body.transport,low,{encrypted:true}):realTask()}).open();
  const input=app.get('[name=password]');input.value=' first ';app.confirm();await app.submit();
  assert.deepEqual(app.posts.map(x=>x.route),['restore/preview']);assert.equal(app.get('[data-space-risk]').hidden,false);assert.equal(app.get('[name=acceptLowSpace]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(input.value,'');
  input.value=' second ';app.confirm();await app.submit();assert.equal(app.posts.length,2,'another review without space opt-in still cannot start');
  app.get('[name=acceptLowSpace]').checked=true;input.value=' third ';app.confirm();await app.submit();
  assert.deepEqual(app.posts.map(x=>x.route),['restore/preview','restore/preview','restore/preview','restore']);assert.equal(app.posts.at(-1).body.acceptLowSpace,true);assert.equal(app.posts.at(-1).body.password,' third ');assert.equal(app.posts.at(-1).body.confirmation,'offline-token');
});

test('capacity-insufficient preview blocks start, including forged further submit events',async()=>{
  const app=await fixture({send:async(_route,body)=>preview(body.transport,{status:'capacity_insufficient',backupBytes:1100,capacityBytes:1000,freeBytes:800})}).open();app.confirm();await app.submit();assert.equal(app.posts.length,1);assert.equal(app.get('[type=submit]').disabled,true);
  app.confirm();app.get('[name=acceptLowSpace]').checked=true;await app.submit();assert.equal(app.posts.length,1);assert.equal(app.effects.some(x=>x[0]==='started'),false);
});

test('preflight and submission disable every form control, lock close and deduplicate submit/reopen',async()=>{
  const check=deferred(),start=deferred(),app=await fixture({encrypted:true,send:route=>route==='restore/preview'?check.promise:start.promise}).open();app.get('[name=password]').value='secret';app.confirm();
  const s=app.get('.shw'),form=app.get('form'),input=app.get('[name=password]'),pending=app.submit();await tick();
  assert.equal(input.value,'');assert.ok(form.querySelectorAll('button,input,select').every(x=>x.disabled));
  app.get('[data-no]').onclick();app.get('.bk').onclick();app.document.key('Escape');await app.submit();app.ctx.A.restore(BACKUP);assert.equal(app.posts.length,1);assert.equal(s.isConnected,true);assert.equal(app.SC.querySelectorAll('.shw').length,1);
  check.resolve(preview());await tick();assert.equal(app.posts.length,2);assert.ok(form.querySelectorAll('button,input,select').every(x=>x.disabled));
  app.get('.bk').onclick();await app.submit();assert.equal(app.posts.length,2);start.resolve(realTask());await pending;assert.equal(input.value,'');assert.equal(s.isConnected,false);assert.equal(app.effects.filter(x=>x[0]==='started').length,1);
});

for(const field of ['createdAt','committedAt','size','encrypted','native'])test(`replacing a source ${field} invalidates review and displays updated details before any write`,async()=>{
  const app=await fixture().open();app.confirm();app.get('[name=acceptLowSpace]').checked=true;
  app.S.backups[0][field]=({createdAt:'2026-12-02T10:00:00Z',committedAt:'2026-12-02T10:00:00Z',size:200,encrypted:true,native:{source:{kind:'snapshot',store_id:'updated'}}})[field];
  await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=acceptLowSpace]').checked,false);assert.equal(app.get('[name=password]').value,'');
  assert.equal(app.get('.er').textContent,t('备份来源已更新，请重新核对来源信息后再确认。'));
  if(field==='createdAt')assert.ok(app.get('[data-source]').textContent.includes(date(app.S.backups[0].createdAt)));
  if(field==='size')assert.ok(app.get('[data-source]').textContent.includes(bytes(200)));
  if(field==='encrypted')assert.equal(app.get('[data-password-field]').hidden,false);
  await app.submit();assert.equal(app.posts.length,0,'resubmitting without new review cannot write');
  app.confirm();if(field==='encrypted')app.get('[name=password]').value='updated password';await app.submit();assert.equal(app.effects.filter(x=>x[0]==='started').length,1);
});

for(const change of ['identity','target','source','source-directory','source-replaced','transport','window-off','window-removed'])test(`preflight revalidates ${change} before any restore start`,async()=>{
  const check=deferred(),app=await fixture({send:()=>check.promise}).open();app.confirm();const s=app.get('.shw'),input=app.get('[name=password]');input.value='optional';const pending=app.submit();await tick();
  if(change==='identity')app.S.user={id:'bob'};
  if(change==='target')app.S.devices=app.S.devices.filter(d=>d.id!==B);
  if(change==='source')app.S.backups=[];
  if(change==='source-directory')app.S.backups[0].locationAvailable=false;
  if(change==='source-replaced')app.S.backups[0].createdAt='2026-12-02T10:00:00Z';
  if(change==='transport')app.S.devices.find(d=>d.id===B).connection='network';
  if(change==='window-off')s.classList.add('off');
  if(change==='window-removed')s.remove();
  check.resolve(preview());await pending;await tick();assert.equal(app.posts.length,1);assert.equal(input.value,'');assert.equal(app.effects.some(x=>x[0]==='started'),false);
  if(change==='identity')assert.equal(app.effects.find(x=>x[0]==='fail')[1].code,'account_identity_changed');
});

test('identity is also checked after submission permission GET and after task acknowledgement',async()=>{
  for(const phase of ['permission','start']){
    let reads=0;const work=deferred(),app=await fixture({get:()=>++reads===2&&phase==='permission'?work.promise:{restoreEnabled:true},send:route=>route==='restore'?work.promise:preview()}).open();app.confirm();const pending=app.submit();await tick();assert.deepEqual(app.gets,[`devices/${B}/settings`,`devices/${B}/settings`]);assert.equal(app.posts.length,phase==='permission'?0:2);app.S.user={id:'bob'};work.resolve(phase==='permission'?{restoreEnabled:true}:realTask());await pending;
    assert.equal(app.effects.some(x=>x[0]==='started'),false);assert.equal(app.effects.find(x=>x[0]==='fail')[1].code,'account_identity_changed');assert.equal(app.posts.length,phase==='permission'?0:2);
  }
});

for(const kind of ['network','invalid-task','callback-read'])test(`ambiguous ${kind} failure clears password and blocks replays, with an all-tasks escape`,async()=>{
  const app=await fixture({encrypted:true,send:async route=>{
    if(route==='restore/preview')return preview();if(kind==='network')throw new Error('start connection lost');return kind==='invalid-task'?{id:'bkp-not-a-restore'}:realTask();
  },started:kind==='callback-read'?async()=>{throw new Error('tasks GET failed')}:undefined}).open();
  const input=app.get('[name=password]');input.value=' secret ';app.confirm();await app.submit();
  assert.equal(input.value,'');assert.equal(app.get('.er').hidden,false);assert.equal(app.get('[data-tasks]').hidden,false);assert.equal(app.get('[type=submit]').disabled,true);assert.equal(app.posts.length,2);
  app.confirm();await app.submit();assert.equal(app.posts.length,2,'no automatic or forged duplicate restore');
  await app.get('[data-tasks]').onclick();assert.equal(app.effects.filter(x=>x[0]==='all-tasks').length,1);assert.equal(app.get('.shw'),null);
});

test('all-tasks read failure stays an embedded error and does not imply restore success',async()=>{
  const app=await fixture({get:async()=>{throw new Error('settings failed')},allTasks:async()=>{throw new Error('all tasks failed')}}).open();await app.get('[data-tasks]').onclick();assert.equal(app.get('.er').textContent,'all tasks failed');assert.equal(app.get('.shw').isConnected,true);assert.equal(app.posts.length,0);assert.equal(app.effects.some(x=>x[0]==='started'),false);
});

for(const action of ['cancel','backdrop','escape','external-off','external-remove','replacement'])test(`idle ${action} clears the password DOM and does not write`,async()=>{
  const app=await fixture({encrypted:null}).open(),input=app.get('[name=password]'),s=app.get('.shw');input.value=' confidential ';app.get('[data-reveal]').onclick({currentTarget:app.get('[data-reveal]')});
  if(action==='cancel')app.get('[data-no]').onclick();if(action==='backdrop')app.get('.bk').onclick();if(action==='escape')app.document.key('Escape');if(action==='external-off')s.classList.add('off');if(action==='external-remove')s.remove();if(action==='replacement')app.ctx.A.restore(BACKUP);
  await tick();assert.equal(input.value,'');assert.equal(input.type,'password');assert.equal(app.posts.length,0);
});

test('only restoreAvailable true and accessible sources can open the sheet; no target cannot submit',async()=>{
  for(const change of [{restoreAvailable:false},{restoreAvailable:undefined},{locationAvailable:false}]){
    const app=fixture();Object.assign(app.S.backups[0],change);await app.open();assert.equal(app.get('.shw'),null);assert.equal(app.gets.length,0);assert.equal(app.posts.length,0);
  }
  const app=fixture();app.S.devices.forEach(d=>d.connected=false);await app.open();assert.equal(app.gets.length,0);app.confirm();await app.submit();assert.equal(app.posts.length,0);assert.equal(app.get('.er').hidden,false);
});

for(const [name,changes,visible] of [
  ['failed backup',{kind:'backup',state:'failed'},false],
  ['failed restore before device completion',{state:'failed'},true],
  ['failed restore after device completion',{state:'failed',devicePhaseCompletedAt:'2026-12-02T10:00:00Z'},false],
  ['failed restore without source',{state:'failed',backupId:''},false],
  ['running restore',{state:'running'},false],
  ['succeeded restore',{state:'succeeded'},false]
])test('task footer recheck visibility: '+name,async()=>{
  const task={...realTask(),logs:[],...changes},app=fixture({get:async()=>task});app.S.tasks=[task];await app.ctx.A.task(task.id);
  assert.equal(app.get('[data-restore-recheck]').hidden,!visible);assert.equal(app.get('.task-content').querySelector('[data-restore]'),null);assert.equal(app.spaces.length,0);assert.equal(app.posts.length,0);app.get('[data-close]').onclick();
});

test('failed restore recheck closes old task sheet before opening a fresh manual source/target form without writes',async()=>{
  const task={...realTask(),state:'failed',logs:[]},app=fixture({permission:false,get:async route=>route.startsWith('tasks/')?task:{restoreEnabled:false}});app.S.tasks=[task];
  await app.ctx.A.task(task.id);const old=app.get('.shw'),restore=app.ctx.A.restore,calls=[];
  app.ctx.A.restore=id=>{assert.equal(old.classList.contains('off'),true);calls.push(id);return restore(id)};
  app.get('[data-restore-recheck]').onclick();await tick();assert.deepEqual(calls,[BACKUP]);assert.equal(old.isConnected,false);assert.equal(app.SC.querySelectorAll('.shw').length,1);
  assert.equal(app.get('.task-content'),null);assert.ok(app.get('[data-source]').textContent.includes('Source <&>'));assert.equal(app.get('[name=targetDeviceId]').value,B);assert.equal(app.get('[name=allowRestore]').checked,false);assert.equal(app.get('[name=reviewed]').checked,false);assert.equal(app.get('[name=password]').value,'');
  assert.deepEqual(app.gets,[`tasks/${TASK}`,`devices/${B}/settings`]);assert.equal(app.spaces.length,1);assert.equal(app.posts.length,0);assert.equal(app.effects.length,0);app.get('[data-no]').onclick();
});

for(const change of ['identity','generation','removed','id','kind','state','backupId','device-completed','closed'])test('recheck click revalidates '+change+' and never replays old restore',async()=>{
  const task={...realTask(),state:'failed',logs:[]},app=fixture({get:async()=>task});app.S.tasks=[task];await app.ctx.A.task(task.id);const button=app.get('[data-restore-recheck]');
  if(change==='identity')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration++;if(change==='removed')app.S.tasks=[];
  if(['id','kind','state','backupId','device-completed'].includes(change))app.S.tasks=[{...task,...({id:{id:'another-task'},kind:{kind:'backup'},state:{state:'running'},backupId:{backupId:'f'.repeat(32)},'device-completed':{devicePhaseCompletedAt:'2026-12-02T10:00:00Z'}})[change]}];
  if(change==='closed')app.get('[data-close]').onclick();button.onclick();await tick();assert.equal(app.get('form'),null);assert.equal(app.spaces.length,0);assert.equal(app.posts.length,0);app.get('[data-close]')?.onclick();
});

for(const availability of [{restoreAvailable:false},{locationAvailable:false}])test('recheck delegates source availability to fresh restore form '+JSON.stringify(availability),async()=>{
  const task={...realTask(),state:'failed',logs:[]},app=fixture({get:async()=>task});app.S.tasks=[task];Object.assign(app.S.backups[0],availability);await app.ctx.A.task(task.id);
  app.get('[data-restore-recheck]').onclick();await tick();assert.equal(app.get('.shw'),null);assert.equal(app.posts.length,0);assert.equal(app.spaces.length,0);assert.equal(app.effects[0][0],'toast');
});

test('task read arriving with device phase completed removes recheck and stale button cannot reopen restore',async()=>{
  let value={...realTask(),state:'failed',logs:[]};const app=fixture({get:async()=>value});app.S.tasks=[value];await app.ctx.A.task(TASK);const button=app.get('[data-restore-recheck]');assert.equal(button.hidden,false);
  value={...value,devicePhaseCompletedAt:'2026-12-02T10:00:00Z'};await app.get('[data-read]').onclick();assert.equal(button.hidden,true);button.onclick();assert.equal(app.get('form'),null);assert.equal(app.spaces.length,0);assert.equal(app.posts.length,0);app.get('[data-close]').onclick();
});

test('recheck refuses clicks while task status is being reread',async()=>{
  const task={...realTask(),state:'failed',logs:[]},pending=deferred();let reads=0;const app=fixture({get:()=>++reads===1?task:pending.promise});app.S.tasks=[task];await app.ctx.A.task(TASK);
  const reading=app.get('[data-read]').onclick(),button=app.get('[data-restore-recheck]');assert.equal(button.disabled,true);button.onclick();assert.equal(app.get('form'),null);pending.resolve({...task,devicePhaseCompletedAt:'2026-12-02T10:00:00Z'});await reading;assert.equal(button.hidden,true);assert.equal(app.posts.length,0);app.get('[data-close]').onclick();
});

test('same-account generation change discards a delayed task response',async()=>{
  const task={...realTask(),state:'failed',logs:[]},pending=deferred(),app=fixture({get:()=>pending.promise});app.S.tasks=[task];const opening=app.ctx.A.task(TASK);await tick();app.S.identityGeneration++;
  pending.resolve(task);await opening;assert.equal(app.get('.shw'),null);assert.equal(app.posts.length,0);assert.equal(app.spaces.length,0);
});

test('task details reads fresh logs, reuses legacy progress and stops polling on close',async()=>{
  let count=0;const app=fixture({get:async()=>({...task,logs:[{at:'2026-12-02T10:00:00Z',message:'updated '+(++count)}]})});
  const task={id:'bkp-'+'a'.repeat(32),deviceId:B,kind:'backup',native:{},state:'running',transport:'network',createdAt:'2026-12-02T09:00:00Z',nativePhase:'receiving',nativeProgress:{scope:'phone',phase:'receiving',percent:12,transfer:{received_bytes:1234567,sent_bytes:0,received_files:22,sent_files:0}},logs:[]};
  app.S.tasks=[task];await app.ctx.A.task(task.id);
  assert.ok(app.get('.task-content').textContent.includes('updated 1'));assert.ok(app.get('.task-content').textContent.includes('22'));assert.ok(app.get('.task-content').querySelector('[role=progressbar]'));
  app.get('[data-task-section=log]').open=false;app.get('[data-task-section=log]').querySelector('summary').focus();app.get('.task-content').scrollTop=42;await app.get('[data-read]').onclick();
  assert.ok(app.get('.task-content').textContent.includes('updated 2'));assert.equal(app.get('[data-task-section=log]').open,false);assert.equal(app.get('.task-content').scrollTop,42);assert.equal(app.document.activeElement,app.get('[data-task-section=log]').querySelector('summary'));
  app.get('[data-close]').onclick();await app.get('[data-read]')?.onclick();assert.equal(count,2);assert.equal(app.get('.shw'),null);
});

test('restore task details shows source, real NAS copy progress and logs without a phone percentage or cancellation',async()=>{
  const task={id:TASK,deviceId:B,deviceName:'Target <&>',sourceName:'Source <&>',kind:'restore',native:true,state:'running',createdAt:'2026-12-02T09:00:00Z',message:'Preparing NAS copy',nativeProgress:{scope:'local',phase:'extracting',percent:null,local:{bytes:100,totalBytes:400,files:2,totalFiles:8,totalsKnown:true}},logs:[{at:'2026-12-02T10:00:00Z',message:'restore protocol log'}]};
  const app=fixture({get:async()=>task});app.S.tasks=[task];await app.ctx.A.task(task.id);
  const content=app.get('.task-content');assert.ok(content.textContent.includes('Source <&>'));assert.ok(content.textContent.includes('Target <&>'));assert.ok(content.textContent.includes('100 B / 400 B'));assert.ok(content.textContent.includes('restore protocol log'));assert.equal(content.querySelector('[role=progressbar]').getAttribute('aria-valuenow'),null);assert.equal(app.get('[data-stop]').hidden,true);assert.equal(app.posts.length,0);app.get('[data-close]').onclick();
});

test('task details aborts hidden reads, rejects late logs and resumes on visibility',async()=>{
  const pending=deferred(),signals=[],task={id:'bkp-'+'a'.repeat(32),deviceId:B,kind:'backup',state:'running',native:{},logs:[]};
  const app=fixture({get:(_route,options)=>{signals.push(options.signal);return signals.length===1?pending.promise:{...task,logs:[{message:'fresh visible log'}]}}});
  app.S.tasks=[task];const opening=app.ctx.A.task(task.id);await tick();
  app.document.hidden=true;for(const fn of app.document.listeners.get('visibilitychange')||[])fn();
  assert.equal(signals[0].aborted,true);pending.resolve({...task,logs:[{message:'hidden late log'}]});await opening;
  assert.ok(!app.get('.task-content').textContent.includes('hidden late log'));await app.get('[data-read]').onclick();assert.equal(signals.length,1);
  app.document.hidden=false;for(const fn of app.document.listeners.get('visibilitychange')||[])fn();await tick();
  assert.equal(signals.length,2);assert.ok(app.get('.task-content').textContent.includes('fresh visible log'));app.get('[data-close]').onclick();assert.equal(signals[1].aborted,true);
});

for(const variant of ['failure','identity','closed','mismatch'])test(`task details handles ${variant} without mutating or replacing the wrong task`,async()=>{
  const pending=deferred(),app=fixture({get:()=>pending.promise}),task={id:'bkp-'+'a'.repeat(32),deviceId:B,kind:'backup',state:'running',native:{},logs:[]};app.S.tasks=[task];
  const open=app.ctx.A.task(task.id);await tick();
  if(variant==='identity')app.S.user={id:'bob'};
  if(variant==='closed')app.get('[data-close]').onclick();
  if(variant==='failure')pending.reject(new Error('offline read failed'));else pending.resolve({...task,id:variant==='mismatch'?'wrong':task.id,logs:[{message:'late data'}]});
  await open;assert.equal(app.posts.length,0);
  if(variant==='failure'||variant==='mismatch'){assert.equal(app.get('[data-read-error]').hidden,false);assert.equal(app.get('.task-content').textContent.includes('late data'),false);app.get('[data-close]').onclick()}
  else assert.equal(app.get('.shw'),null);
});

for(const stage of ['settings','preview','start'])test(`authentication error during ${stage} calls fail and cannot become a task success`,async()=>{
  const identity=Object.assign(new Error('account expired'),{status:401});
  const app=await fixture({get:stage==='settings'?async()=>{throw identity}:undefined,send:async route=>{if(route===(stage==='preview'?'restore/preview':'restore'))throw identity;return preview()}}).open();
  if(stage!=='settings'){app.confirm();await app.submit()}
  assert.equal(app.effects.find(x=>x[0]==='fail')[1],identity);assert.equal(app.effects.some(x=>x[0]==='started'),false);assert.equal(app.get('.shw'),null);
});

// 系统设置里的“用户”：登录默认关闭，在这里开启并创建用户名和密码；开启后可以换密码，或输入密码后关闭。
// 每个输入框下面有一行小字：平时是填写要求，填错时换成原因并标红。
function accountFixture({on=false,supported=true,send,mode}={}){
  const app=fixture();app.requests=[];
  app.S.accountOn=supported;app.S.auth=on;app.S.user={id:'admin',name:on?'Alice':'',displayName:on?'Alice':''};
  app.ctx.ic=name=>name.startsWith('eye')?`<i data-icon="${name}"></i>`:'';app.ctx.draw=()=>app.effects.push(['draw']);
  app.ctx.accountReq=async(method,body)=>{app.requests.push({method,body:structuredClone(body)});return send?await send(method,body):method==='POST'?{enabled:true,username:body.username.trim()}:method==='PUT'?{enabled:true,username:'Alice',changed:true}:{enabled:false}};
  install(app.ctx);app.ctx.A.account(mode);return app;
}
const eyeState=eye=>[eye.querySelector('[data-icon]').getAttribute('data-icon'),eye.getAttribute('aria-pressed'),eye.getAttribute('aria-label')];
const tipState=app=>app.get('form').querySelectorAll('.fh').map(x=>x.hidden?null:[x.textContent,x.classList.contains('bad')]);
const invalid=app=>app.get('form').querySelectorAll('input').filter(x=>x.getAttribute('aria-invalid')==='true').map(x=>x.name);
test('the user sheet stays closed when accounts are not supported',()=>{
  const app=accountFixture({supported:false});assert.equal(app.get('.shw'),null);assert.deepEqual(app.requests,[]);
});
test('turning sign-in on sends the new username and password once and updates the page in place',async()=>{
  const app=accountFixture(),inputs=app.get('form').querySelectorAll('input'),eyes=app.get('form').querySelectorAll('[data-eye]');
  assert.equal(app.get('h3').textContent,t('开启登录'));assert.deepEqual(inputs.map(x=>x.name),['username','password','password_confirm']);
  assert.equal(app.get('[data-reveal]'),null);assert.equal(app.get('[data-off]'),null);assert.equal(app.get('[type=submit]').disabled,false);
  // 说明只有一句，密码要求写在密码框下面；长段落和“加密保存”“忘记密码”的说明不出现在这里。
  assert.equal(app.get('.shp').querySelectorAll('p').filter(x=>!x.hidden).map(x=>x.textContent).join('|'),t('开启后，打开这个页面要先输入用户名和密码。'));
  assert.deepEqual(tipState(app),[null,[t('至少 8 位'),false],null]);assert.deepEqual(invalid(app),[]);
  assert.deepEqual(inputs.map(x=>x.getAttribute('aria-describedby')),['account-username-tip','account-password-tip','account-password_confirm-tip']);
  assert.deepEqual(app.get('form').querySelectorAll('.fh').map(x=>x.getAttribute('id')),['account-username-tip','account-password-tip','account-password_confirm-tip']);
  inputs[0].value='typo';app.get('[data-clear]').onclick();assert.equal(inputs[0].value,'');
  // 每个密码框里各有一只眼睛，只管自己那一格。
  assert.equal(eyes.length,2);assert.deepEqual(eyes.map(x=>x.parentElement),[inputs[1].parentElement,inputs[2].parentElement]);
  assert.deepEqual(eyeState(eyes[0]),['eye','false',t('显示密码')]);
  eyes[0].onclick();assert.deepEqual(inputs.map(x=>x.type),['text','text','password']);assert.deepEqual(eyeState(eyes[0]),['eyeOff','true',t('隐藏密码')]);assert.deepEqual(eyeState(eyes[1]),['eye','false',t('显示密码')]);
  eyes[1].onclick();assert.deepEqual(inputs.map(x=>x.type),['text','text','text']);
  eyes[0].onclick();eyes[1].onclick();assert.deepEqual(inputs.map(x=>x.type),['text','password','password']);assert.deepEqual(eyeState(eyes[0]),['eye','false',t('显示密码')]);
  inputs[0].value=' Alice ';inputs[1].value=inputs[2].value='correct-password';await app.submit();
  assert.deepEqual(app.requests,[{method:'POST',body:{username:' Alice ',password:'correct-password',password_confirm:'correct-password'}}]);
  assert.equal(app.S.auth,true);assert.deepEqual(app.S.user,{id:'admin',name:'Alice',displayName:'Alice'});
  assert.equal(app.get('.shw'),null);assert.deepEqual(app.effects,[['draw'],['toast',t('已开启登录')]]);
  assert.deepEqual(inputs.map(x=>x.value),['','','']);
});
test('with sign-in on the saved password shows only as dots and nothing can be saved until a new one is typed',async()=>{
  const app=accountFixture({on:true}),form=app.get('form'),inputs=form.querySelectorAll('input'),confirm=form.querySelectorAll('.fd')[1],submit=app.get('[type=submit]');
  assert.equal(app.get('h3').textContent,t('用户'));assert.ok(app.get('.shp').textContent.includes(t('当前用户名：{0}','Alice')));
  assert.deepEqual(inputs.map(x=>x.name),['password','password_confirm']);assert.deepEqual(inputs.map(x=>x.value),['','']);
  assert.equal(inputs[0].getAttribute('placeholder'),'••••••••');assert.equal(inputs[0].getAttribute('required'),null);assert.equal(inputs[0].type,'password');
  assert.equal(submit.textContent,t('保存'));assert.equal(submit.disabled,true);assert.equal(confirm.hidden,true);
  assert.deepEqual(tipState(app),[[t('密码已保存。要修改，直接输入新密码。'),false],null]);
  assert.equal(app.get('[data-clear]'),null);assert.equal(app.get('[data-reveal]'),null);assert.equal(form.querySelectorAll('[data-eye]').length,2);
  await app.submit();assert.deepEqual(app.requests,[]);assert.ok(app.get('.shw'));
  inputs[0].value='n';inputs[0].oninput();assert.equal(confirm.hidden,false);assert.equal(submit.disabled,false);
  assert.deepEqual(tipState(app),[[t('至少 8 位'),false],null]);
  inputs[1].value='leftover';inputs[0].value='';inputs[0].oninput();
  assert.equal(confirm.hidden,true);assert.equal(submit.disabled,true);assert.equal(inputs[1].value,'');
  assert.deepEqual(tipState(app),[[t('密码已保存。要修改，直接输入新密码。'),false],null]);
});
test('typing a different password saves it with PUT and reports whether it really changed',async()=>{
  for(const [changed,toast] of [[true,'密码已修改'],[false,'密码和原来一样，没有修改']]){
    const app=accountFixture({on:true,send:async()=>({enabled:true,username:'Alice',changed})}),inputs=app.get('form').querySelectorAll('input');
    inputs[0].value='another-password';inputs[0].oninput();inputs[1].value='another-password';await app.submit();
    assert.deepEqual(app.requests,[{method:'PUT',body:{password:'another-password',password_confirm:'another-password'}}]);
    assert.equal(app.S.auth,true);assert.equal(app.S.user.name,'Alice');assert.equal(app.get('.shw'),null);
    assert.deepEqual(app.effects,[['draw'],['toast',t(toast)]]);assert.deepEqual(inputs.map(x=>x.value),['','']);
  }
});
test('a rejected new password marks the field at fault with the reason under it and can be corrected',async()=>{
  const mismatch=Object.assign(new Error('两次输入的密码不一致。'),{status:400,code:'api.account_password_mismatch'});let attempt=0;
  const app=accountFixture({on:true,send:async()=>{if(attempt++===0)throw mismatch;return {enabled:true,username:'Alice',changed:true}}}),inputs=app.get('form').querySelectorAll('input'),submit=app.get('[type=submit]');
  inputs[0].value='another-password';inputs[0].oninput();inputs[1].value='another-passwork';await app.submit();
  assert.equal(app.get('.er').hidden,true);assert.deepEqual(tipState(app),[[t('至少 8 位'),false],['两次输入的密码不一致。',true]]);assert.deepEqual(invalid(app),['password_confirm']);assert.deepEqual(app.effects,[]);
  assert.equal(app.document.activeElement,inputs[1]);
  assert.equal(submit.disabled,false);assert.equal(submit.textContent,t('保存'));assert.equal(submit.getAttribute('aria-busy'),'false');assert.equal(app.get('form').querySelectorAll('.fd')[1].hidden,false);assert.equal(inputs[0].value,'another-password');
  // 一改输入，红字就收起来。
  inputs[1].value='another-password';inputs[1].oninput();assert.deepEqual(tipState(app),[[t('至少 8 位'),false],null]);assert.deepEqual(invalid(app),[]);
  await app.submit();
  assert.equal(app.requests.length,2);assert.equal(app.get('.shw'),null);assert.deepEqual(app.effects,[['draw'],['toast',t('密码已修改')]]);
});
test('turning sign-in off is reached from the user sheet, keeps the sheet open on a wrong password and closes it on the right one',async()=>{
  const wrong=Object.assign(new Error('密码不正确。'),{status:403,code:'api.account_password_wrong'});let attempt=0;
  const app=accountFixture({on:true,send:async()=>{if(attempt++===0)throw wrong;return {enabled:false}}}),typed=app.get('[name=password]');
  typed.value='half-typed';typed.oninput();app.get('[data-off]').onclick();
  assert.equal(typed.value,'');assert.equal(app.SC.querySelectorAll('.shw').length,1);
  const input=app.get('[name=password]');
  assert.equal(app.get('h3').textContent,t('关闭登录'));assert.deepEqual(app.get('form').querySelectorAll('input').map(x=>x.name),['password']);
  assert.equal(input.getAttribute('placeholder'),null);assert.equal(app.get('[data-off]'),null);assert.equal(app.get('form').querySelectorAll('[data-eye]').length,1);
  assert.equal(app.get('[data-clear]'),null);assert.ok(app.get('.shp').textContent.includes(t('关闭后会删除用户名和密码，备份和设置不受影响。')));assert.equal(app.get('[type=submit]').disabled,false);
  assert.ok(app.get('form').querySelector('label').textContent.includes(t('当前密码')));assert.deepEqual(tipState(app),[null]);
  input.value='wrong-password';await app.submit();
  assert.equal(app.get('.er').hidden,true);assert.deepEqual(tipState(app),[['密码不正确。',true]]);assert.deepEqual(invalid(app),['password']);
  assert.equal(app.S.auth,true);assert.deepEqual(app.effects,[]);assert.equal(input.disabled,false);assert.equal(app.get('[type=submit]').textContent,t('关闭登录'));
  input.value='correct-password';await app.submit();
  assert.deepEqual(app.requests,[{method:'DELETE',body:{password:'wrong-password'}},{method:'DELETE',body:{password:'correct-password'}}]);
  assert.equal(app.S.auth,false);assert.equal(app.get('.shw'),null);assert.deepEqual(app.effects,[['draw'],['toast',t('已关闭登录')]]);
});
for(const mode of [undefined,'off'])test(`an expired session in the ${mode||'change'} sheet uses the shared sign-in handling instead of an inline error`,async()=>{
  const expired=Object.assign(new Error('expired'),{status:401});
  const app=accountFixture({on:true,mode,send:async()=>{throw expired}}),inputs=app.get('form').querySelectorAll('input');
  inputs[0].value='correct-password';inputs[0].oninput?.();if(inputs[1])inputs[1].value='correct-password';await app.submit();
  assert.equal(app.requests[0].method,mode?'DELETE':'PUT');assert.deepEqual(app.effects,[['fail',expired]]);assert.equal(app.get('.er').hidden,true);assert.deepEqual(invalid(app),[]);assert.equal(app.S.auth,true);
});
test('an account error that belongs to no field is shown above the buttons',async()=>{
  const broken=Object.assign(new Error('操作失败，请稍后重试。'),{status:500,code:'api.operation_failed'});
  const app=accountFixture({on:true,mode:'off',send:async()=>{throw broken}}),input=app.get('[name=password]');
  input.value='correct-password';await app.submit();
  assert.equal(app.get('.er').hidden,false);assert.equal(app.get('.er').textContent,'操作失败，请稍后重试。');assert.deepEqual(tipState(app),[null]);assert.deepEqual(invalid(app),[]);
  input.oninput();assert.equal(app.get('.er').hidden,true);
});
test('the user sheet cannot be dismissed or resubmitted while a request is pending, and never shows a submitting label',async()=>{
  const pending=deferred(),app=accountFixture({send:()=>pending.promise}),inputs=app.get('form').querySelectorAll('input');
  inputs[0].value='alice';inputs[1].value=inputs[2].value='correct-password';
  const first=app.submit();app.submit();app.get('[data-no]').onclick();app.get('.bk').onclick();
  const submit=app.get('[type=submit]');
  assert.equal(app.requests.length,1);assert.ok(app.get('.shw'));assert.equal(submit.getAttribute('aria-busy'),'true');assert.equal(inputs[1].value,'correct-password');
  // 等结果时按钮文字不变、输入框不锁。
  assert.equal(submit.textContent,t('开启登录'));assert.equal(submit.disabled,false);assert.deepEqual(inputs.map(x=>x.disabled),[false,false,false]);
  pending.resolve({enabled:true,username:'alice'});await first;assert.equal(app.get('.shw'),null);assert.equal(app.S.user.name,'alice');
});
