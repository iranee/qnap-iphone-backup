import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
import {createNativeAPI,APIError} from '../../../../../shared/webui/js/native-api.js';
import {createDiagnosticsView,deviceDiagnosticsModel,redactDeviceDiagnostics,metadataTreeHTML,diagnosticListPath,diagnosticTaskPath,diagnosticRowsHTML,diagnosticDetailsHTML,DEVICE_CALLS_PATH,DEVICE_POLL_MS} from '../../../../../shared/webui/js/diagnostics-view.js';
import {t,ht,hasMessage} from '../../../../../shared/webui/js/i18n.js';
import {escapeHTML,bytes} from '../../../../../shared/webui/js/ui.js';
import nativeCatalog from '../../../../../shared/webui/js/catalog-native.js';
import {connectionModeValue,connectionModeLabel} from '../../../../../shared/webui/js/settings-view.js';
import {deviceModelName} from '../../../../../shared/webui/js/device-models.js';

const shared=new URL('../../../../../shared/webui/js/',import.meta.url);
const read=name=>readFileSync(new URL(name.endsWith('.css')?'../css/'+name:name,shared),'utf8');
const udid='a'.repeat(40),modernUDID='00008110-0012345678901234',internalID='device-0123456789abcdef';
const at='2026-12-01T12:00:00Z',taskID='b'.repeat(32);
const sampleCall=(sequence=1,extra={})=>({sequence,startedAt:at,finishedAt:null,durationMs:123,deviceId:internalID,deviceName:'Phone',connection:'usb',operation:'ideviceinfo',arguments:['--query'],endpoint:'lockdown',state:'running',exitCode:null,stdout:'',stderr:'',error:'',metadata:{},truncated:false,...extra});
const payload=(calls=[sampleCall()])=>({generatedAt:at,retention:{capacity:512,count:calls.length,firstSequence:1,lastSequence:calls.length,truncated:false},devices:[{deviceId:internalID,name:'Phone',connection:'usb',online:true,metadata:{udid}}],services:[{connection:'usb',backend:'libusb',health:'healthy',recovery:'idle',error_code:'',last_success:at,next_attempt:null,attempts:0,reason:''}],usb:{socket:{path:'/run/usbmuxd',exists:true,mode:'0660',listening:true,error:''},mounts:{source:'mountinfo',status:'ok',items:[],error:''},devices:[],log:{path:'/tmp/usbmuxd.log',readable:true,output:'connected',truncated:false,error:''}},calls});
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};};
const flush=async()=>{for(let i=0;i<12;i++)await Promise.resolve();};

function apiFixture() {
  const calls=[];
  const api=createNativeAPI({origin:'https://native.test',fetch:async(input,options)=>{
    const url=new URL(input);calls.push({url,options});
    assert.equal(options.method,'GET');assert.equal(options.body,undefined);
    assert.equal(options.credentials,'same-origin');assert.equal(options.cache,'no-store');
    let data;
    if(url.pathname==='/api/status')data={devices:[],connection_services:[]};
    else if(url.pathname==='/api/diagnostics/device-calls')data=payload();
    else throw new Error(`Unexpected fetch ${url.pathname}`);
    return new Response(JSON.stringify(data),{headers:{'Content-Type':'application/json'}});
  }});
  return {...api,calls};
}

test('shared native adapter exposes diagnosticsAvailable and a read-only, limit-only route',async()=>{
  const f=apiFixture();
  assert.equal((await f.api('status')).diagnosticsAvailable,true);
  for(const query of ['', '?limit=200','?limit=1']) {
    assert.deepEqual(await f.api('diagnostics/device-calls'+query),payload(),'JSON is returned without reshaping');
    assert.equal(f.calls.at(-1).url.pathname,'/api/diagnostics/device-calls');
    assert.equal(f.calls.at(-1).url.search,query||'?limit=200');
  }
  const before=f.calls.length;
  for(const query of ['?cursor=1','?offset=0','?limit=1&limit=2','?limit=200&deviceId=x','?limit=201','?limit=0','?limit=-1','?limit=1.5','?limit=020','?limit=','?limit=foo']) {
    await assert.rejects(f.api('diagnostics/device-calls'+query),error=>error instanceof APIError&&[400,501].includes(error.status));
  }
  for(const method of ['POST','PUT','PATCH','DELETE','HEAD'])await assert.rejects(f.api('diagnostics/device-calls',{method}),error=>error.code==='unsupported');
  await assert.rejects(f.api('diagnostics/device-calls',{body:{limit:1}}),error=>error.status===400);
  await assert.rejects(f.api('diagnostics/device-calls',{binary:()=>{}}),error=>error.code==='unsupported');
  await assert.rejects(f.api('diagnostics/tasks?limit=50&offset=0'),error=>error.code==='unsupported');
  assert.equal(f.calls.length,before,'all rejected routes stop before fetch');
});

test('actual shared applyNativeCapabilities keeps the native diagnostics entry visible',async()=>{
  const f=apiFixture(),status=await f.api('status'),nodes=new Map();
  const row={hidden:false},entry={disabled:false,hidden:false,closest:()=>row};
  const $=selector=>{if(!nodes.has(selector))nodes.set(selector,{hidden:false,disabled:false});return nodes.get(selector);};
  const context=vm.createContext({document:{querySelectorAll:selector=>selector==='[data-action="diagnostics-open"]'?[entry]:[]},$,t,ht,connectionModeValue,connectionModeLabel,icon:()=>'',active:()=>false});
  vm.runInContext(read('native-platform.js').replace(/^import .*;\r?\n/gm,'').replace(/\bexport /g,''),context);
  context.ensureNativeSettingsRows=()=>{};
  const state={status,devices:[],selected:null,user:{id:'admin'},backups:[],tasks:[]};
  context.applyNativeCapabilities(state,{});
  assert.equal(row.hidden,false);assert.equal(entry.disabled,false);
  state.status={};context.applyNativeCapabilities(state,{});assert.equal(row.hidden,true);
});

// Minimal dependency-free DOM fixture. It parses markup into inert elements,
// implements the APIs used by the controller, and models keyed-row layout.
const camel=value=>value.replace(/-([a-z])/g,(_,char)=>char.toUpperCase());
const kebab=value=>value.replace(/[A-Z]/g,char=>'-'+char.toLowerCase());
class Element {
  constructor(tag,doc){this.tagName=tag.toLowerCase();this.doc=doc;this.children=[];this.attrs={};this.dataset={};this.listeners=new Map();this.hidden=false;this.disabled=false;this.open=false;this.scrollTop=0;this._text='';this._html='';}
  get parentNode(){return this.parent;}
  get firstElementChild(){return this.children[0]||null;}
  setAttribute(key,value){this.attrs[key]=String(value);if(key.startsWith('data-'))this.dataset[camel(key.slice(5))]=String(value);if(key==='hidden')this.hidden=true;if(key==='disabled')this.disabled=true;if(key==='class')this.className=String(value);}
  getAttribute(key){if(key.startsWith('data-'))return this.dataset[camel(key.slice(5))]??null;return this.attrs[key]??null;}
  hasAttribute(key){return this.getAttribute(key)!==null;}
  set innerHTML(html){this.replaceChildren();this._html=html;parse(html,this);}
  get innerHTML(){return this._html;}
  set textContent(text){this.replaceChildren();this._text=String(text);}
  get textContent(){return this._text+this.children.map(child=>child.textContent).join('');}
  append(child){this.insertBefore(child,null);}
  insertBefore(child,before){child.remove();const index=before?this.children.indexOf(before):this.children.length;this.children.splice(index,0,child);child.parent=this;}
  remove(){if(this.parent){const index=this.parent.children.indexOf(this);if(index>=0)this.parent.children.splice(index,1);this.parent=null;}}
  replaceWith(element){const parent=this.parent,index=parent.children.indexOf(this);this.remove();element.remove();parent.children.splice(index,0,element);element.parent=parent;}
  replaceChildren(){for(const child of this.children)child.parent=null;this.children=[];this._text='';this._html='';}
  contains(element){return this===element||this.children.some(child=>child.contains(element));}
  matches(selector){return selector.split(',').some(part=>{
    part=part.trim();
    if(part.startsWith('.'))return (this.className||'').split(/\s+/).includes(part.slice(1));
    const attr=part.match(/^\[([^\]=]+)(?:="([^"]*)")?\]$/);
    if(attr)return this.hasAttribute(attr[1])&&(attr[2]===undefined||this.getAttribute(attr[1])===attr[2]);
    return this.tagName===part;
  });}
  closest(selector){return this.matches(selector)?this:this.parent?.closest(selector)||null;}
  querySelectorAll(selector){return this.children.flatMap(child=>[...(child.matches(selector)?[child]:[]),...child.querySelectorAll(selector)]);}
  querySelector(selector){return this.querySelectorAll(selector)[0]||null;}
  addEventListener(type,fn){this.listeners.set(type,fn);}
  removeEventListener(type,fn){if(this.listeners.get(type)===fn)this.listeners.delete(type);}
  focus(){this.doc.activeElement=this;}
  getBoundingClientRect(){
    if(this.matches('.tk-dialog-scroll'))return {top:0,bottom:600};
    const scroller=this.closest('.tk-dialog-scroll'),rows=scroller?.querySelectorAll('[data-diag-key]')||[];
    const index=rows.indexOf(this),top=120+rows.slice(0,index).reduce((sum,row)=>sum+(row.open?200:100),0)-(scroller?.scrollTop||0);
    return {top,bottom:top+(this.open?200:100)};
  }
}
function parse(html,parent) {
  const stack=[parent],voidTags=new Set(['input','br','hr','img','meta','link']);
  for(const token of html.matchAll(/<\/?[A-Za-z][^>]*>|[^<]+/g)){
    const value=token[0];
    if(value.startsWith('</')){stack.pop();continue;}
    if(!value.startsWith('<')){stack.at(-1)._text+=value;continue;}
    const tag=value.match(/^<([\w-]+)/)[1],element=new Element(tag,parent.doc);
    for(const attr of value.slice(tag.length+1,-1).matchAll(/([\w-]+)(?:="([^"]*)")?/g))element.setAttribute(attr[1],attr[2]??'');
    stack.at(-1).append(element);if(!voidTags.has(tag))stack.push(element);
  }
}
function domFixture(){
  const doc={activeElement:null,createElement(tag){if(tag==='template')return {content:new Element('fragment',doc),set innerHTML(html){this.content.innerHTML=html;}};return new Element(tag,doc);}};
  const scroller=new Element('div',doc);scroller.setAttribute('class','tk-dialog-scroll');
  const root=new Element('div',doc);scroller.append(root);
  return {root,doc,scroller};
}
function fakeTimers(){
  let sequence=0;const pending=new Map();
  return {pending,setTimeout(fn,ms){assert.equal(ms,3000);const id=++sequence;pending.set(id,fn);return id;},clearTimeout(id){pending.delete(id);},tick(){const batch=[...pending.values()];pending.clear();for(const fn of batch)fn();}};
}
function viewFixture({request,valid=()=>true,clipboard={writeText:async()=>{}},save=async()=>{},onAuthError=()=>{}}={}){
  const dom=domFixture(),timers=fakeTimers(),reads=[];
  const view=createDiagnosticsView({...dom,timers,valid,clipboard,save,onAuthError,now:()=>new Date(at),request:(path,options)=>{
    reads.push({path,options});
    assert.equal(options.method,undefined,'only default GET is allowed');assert.equal(options.body,undefined);
    assert.match(path,/^diagnostics\/(?:device-calls\?limit=200|tasks(?:\?|\/))/);
    return request?request(path,options):Promise.resolve(payload());
  }});
  const q=selector=>dom.root.querySelector(selector);
  const click=selector=>{const button=q(selector);assert.ok(button,selector);dom.root.listeners.get('click')?.({target:button,stopPropagation(){}});};
  return {...dom,timers,reads,view,q,click};
}

test('default device tab polls every 3 s; pause/resume and refresh never mutate; tasks load lazily and never poll',async()=>{
  const f=viewFixture({request:path=>path.startsWith('diagnostics/tasks')?Promise.reject(new APIError('Unsupported',501,{code:'unsupported'})):Promise.resolve(payload())});
  assert.equal(DEVICE_CALLS_PATH,'diagnostics/device-calls?limit=200');assert.equal(DEVICE_POLL_MS,3000);
  assert.equal(f.reads.length,1);assert.equal(f.reads[0].path,DEVICE_CALLS_PATH);
  assert.equal(f.q('[data-diagnostic-panel="device"]').hidden,false);
  assert.equal(f.q('[data-diagnostic-panel="tasks"]').hidden,true);
  await flush();assert.equal(f.view.loaded,true);assert.equal(f.timers.pending.size,1);
  f.timers.tick();await flush();assert.equal(f.reads.length,2);
  f.click('[data-device-pause]');assert.equal(f.timers.pending.size,0);assert.equal(f.q('[data-device-pause]').textContent,'继续');
  f.timers.tick();assert.equal(f.reads.length,2);
  f.click('[data-device-refresh]');await flush();assert.equal(f.reads.length,3);assert.equal(f.timers.pending.size,0);
  f.click('[data-device-pause]');await flush();assert.equal(f.reads.length,4);assert.equal(f.timers.pending.size,1);
  f.click('[data-diagnostic-tab="tasks"]');await flush();
  assert.equal(f.reads.at(-1).path,'diagnostics/tasks?limit=50&offset=0');
  assert.match(f.q('[data-diagnostic-rows]').innerHTML,/原生版任务过程请在设备的“任务”页查看。/);
  assert.equal(f.q('[data-diagnostic-error]').hidden,true);assert.equal(f.timers.pending.size,0);
  f.timers.tick();assert.equal(f.reads.length,5);
  f.click('[data-diagnostic-tab="device"]');await flush();assert.equal(f.reads.length,6);
  f.view.destroy();assert.equal(f.timers.pending.size,0);assert.equal(f.root.children.length,0);
});

test('close, switch tab and pause abort pending reads and discard responses even when transport ignores abort',async()=>{
  for(const action of ['close','tab','pause']){
    const read=deferred(),f=viewFixture({request:path=>path.startsWith('diagnostics/tasks')?Promise.resolve({items:[],devices:[],total:0}):read.promise});
    const signal=f.reads[0].options.signal;
    if(action==='close')f.view.destroy();
    else if(action==='tab')f.click('[data-diagnostic-tab="tasks"]');
    else f.click('[data-device-pause]');
    assert.equal(signal.aborted,true,action);assert.equal(f.timers.pending.size,0,action);
    read.resolve(payload());await flush();assert.equal(f.view.loaded,false,action);
    if(action!=='close'){assert.equal(f.q('[data-device-list="calls"]').children.length,0,action);f.view.destroy();}
  }
});

test('session revisions discard a device response after switching away and back',async()=>{
  const first=deferred(),second=deferred();let count=0;
  const f=viewFixture({request:path=>path.startsWith('diagnostics/tasks')?Promise.resolve({items:[],devices:[],total:0}):(++count===1?first.promise:second.promise)});
  f.click('[data-diagnostic-tab="tasks"]');f.click('[data-diagnostic-tab="device"]');
  second.resolve(payload([sampleCall(2)]));await flush();
  first.resolve(payload([sampleCall(1)]));await flush();
  assert.equal(f.q('[data-device-list="calls"]').children[0].dataset.diagKey,'call-2');assert.equal(f.timers.pending.size,1);
  f.view.destroy();
});

test('identity loss while waiting aborts the read, stops timers and never exports a late response',async()=>{
  const read=deferred();let valid=true,saved=0;
  const f=viewFixture({request:()=>read.promise,valid:()=>valid,save:()=>{saved++;}});
  valid=false;f.timers.tick();assert.equal(f.reads[0].options.signal.aborted,true);assert.equal(f.timers.pending.size,0);
  read.resolve(payload());await flush();assert.equal(f.view.loaded,false);
  f.click('[data-device-export]');assert.equal(saved,0);
  valid=true;f.click('[data-device-refresh]');assert.equal(f.reads.length,1,'invalidated identity never restarts');
  f.view.destroy();
});

test('401 and explicit identity-change 403 stop forever; ordinary 403 stays retryable',async()=>{
  for(const error of [new APIError('Login expired',401),new APIError('Identity changed',403,{code:'account_identity_changed'}),new APIError('Directory denied',403)]){
    let auth=0;const f=viewFixture({request:()=>Promise.reject(error),onAuthError:()=>{auth++;}});
    await flush();const identity=error.status===401||error.code==='account_identity_changed';
    assert.equal(auth,identity?1:0);assert.equal(f.timers.pending.size,identity?0:1);
    if(identity){f.click('[data-device-refresh]');assert.equal(f.reads.length,1);}
    else assert.equal(f.q('[data-device-error]').textContent,'Directory denied');
    f.view.destroy();
  }
});

test('keyed sequence patch retains unchanged nodes, expanded details, focus and scroll anchor',async()=>{
  let data=payload([sampleCall(3),sampleCall(2)]);
  const f=viewFixture({request:()=>Promise.resolve(data)});await flush();
  const list=f.q('[data-device-list="calls"]'),same=list.children[1],changed=list.children[0];
  changed.open=true;changed.querySelector('summary').focus();
  f.scroller.scrollTop=changed.getBoundingClientRect().top+f.scroller.scrollTop+10;
  const before=changed.getBoundingClientRect().top;
  data=payload([sampleCall(4),sampleCall(3,{state:'succeeded',exitCode:0,finishedAt:at,stdout:'updated'}),sampleCall(2)]);
  f.timers.tick();await flush();
  assert.deepEqual(list.children.map(node=>node.dataset.diagKey),['call-4','call-3','call-2']);
  assert.equal(list.children[2],same);assert.notEqual(list.children[1],changed);assert.equal(list.children[1].open,true);
  assert.equal(f.doc.activeElement,list.children[1].querySelector('summary'));
  assert.equal(list.children[1].getBoundingClientRect().top,before,'insertion above the visible row does not move it');
  data=payload([sampleCall(4),sampleCall(3,{state:'succeeded',exitCode:0,finishedAt:at,stdout:'updated'})]);
  f.timers.tick();await flush();assert.equal(list.children.length,2);assert.equal(list.children[1].open,true);
  f.view.destroy();
});

test('all device fields, nested metadata, arguments and outputs are HTML escaped; internal IDs and full UDIDs never render',()=>{
  const xss='<img src=x onerror="alert(1)">',data=payload([sampleCall(7,{deviceName:xss,operation:xss,endpoint:xss,arguments:[xss,udid,modernUDID,internalID],stdout:xss+' '+udid,stderr:xss,error:xss,metadata:{nested:{[xss]:xss,deviceId:internalID,UDID:modernUDID,copy:modernUDID}}})]);
  data.devices[0].name=xss;data.devices[0].metadata.extra={[xss]:xss};
  data.services[0]={connection:xss,backend:xss,health:xss,recovery:xss,error_code:xss,last_success:xss,next_attempt:xss,attempts:xss,reason:xss};
  data.usb.socket={path:xss,error:xss,mode:xss};data.usb.mounts={source:xss,status:xss,items:[{source:xss,target:xss,filesystem:xss,options:xss}],error:xss};
  data.usb.devices=[{bus:xss,device:xss,vendorId:xss,productId:xss,manufacturer:xss,product:xss,speed:xss,configuration:xss,interfaces:[{name:xss,driver:xss}],error:xss}];
  data.usb.log={path:xss,output:xss,error:xss};
  const model=deviceDiagnosticsModel(data),html=[...model.devices,...model.services,...model.usb,...model.callItems].map(item=>item.html).join('');
  assert.doesNotMatch(html,/<img|onerror="|deviceId|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|00008110-0012345678901234|device-0123456789abcdef/);
  assert.ok(html.includes(escapeHTML(xss)));assert.ok(html.includes('…aaaa'));assert.ok(html.includes('…1234'));
  assert.match(html,/<code>arguments<\/code>/);assert.match(html,/<code>stdout<\/code>/);assert.match(html,/<code>metadata<\/code>/);
  assert.equal(data.calls[0].deviceId,internalID,'source data is not mutated');
  assert.doesNotMatch(metadataTreeHTML({nested:{[xss]:xss}}),/<img|onerror="/);
});

test('device tokens show the model of the matching device, fall back to its name and never expose the internal ID',()=>{
  const second='device-fedcba9876543210',unknown='device-1111111111111111';
  const data=payload([sampleCall(3,{arguments:['-u',`[${internalID}]`],stdout:`a [${second}] b [${unknown}] c [标识已脱敏]`})]);
  data.devices[0].metadata.device_type='iPhone12,5';
  data.devices.push({deviceId:second,name:'Spare',connection:'usb',online:false,metadata:{device_type:'iPhone'}});
  const redacted=redactDeviceDiagnostics(data),model='iPhone 11 Pro Max';
  assert.deepEqual(redacted.calls[0].arguments,['-u','[iPhone 11 Pro Max]']);
  assert.equal(redacted.calls[0].stdout,'a [Spare] b [未识别的设备] c [标识已脱敏]');
  assert.doesNotMatch(JSON.stringify(redacted),/device-[a-f0-9]{16}|deviceId/);
  assert.ok(deviceDiagnosticsModel(data).callItems[0].html.includes(`<code>[${model}]</code>`));
  data.devices[1].metadata.device_type='iPhone12,5';
  assert.deepEqual(redactDeviceDiagnostics(data).calls[0].arguments,['-u','[iPhone 11 Pro Max · Phone]']);
});

test('redaction preserves nested JSON shape and original non-identifier names, including __proto__',()=>{
  const data=JSON.parse('{"__proto__":{"keep":true},"Device_ID":"device-internal-key","metadata":{"UDID":"'+udid+'","copy":"'+udid+'","values":[null,false,0,"'+modernUDID+'"]}}');
  const redacted=redactDeviceDiagnostics(data);
  assert.equal(Object.hasOwn(redacted,'__proto__'),true);assert.deepEqual(redacted.__proto__,{keep:true});assert.equal(redacted.Device_ID,undefined);
  assert.deepEqual(redacted.metadata.values,[null,false,0,'…1234']);assert.equal(redacted.metadata.UDID,'…aaaa');assert.equal(redacted.metadata.copy,'…aaaa');
  assert.equal(Object.getPrototypeOf(redacted),Object.prototype);
});

test('calls are unique, descending and capped at 200 without interpreting nullable exit codes as success',()=>{
  const calls=Array.from({length:205},(_,index)=>sampleCall(index+1));calls.push(sampleCall(205));
  const model=deviceDiagnosticsModel(payload(calls));
  assert.equal(model.calls,200);assert.equal(model.callItems[0].key,'call-205');assert.equal(model.callItems.at(-1).key,'call-6');
  assert.match(model.callItems[0].html,/退出码 —/);assert.match(model.callItems[0].html,/运行中/);
  assert.match(deviceDiagnosticsModel(payload([sampleCall(1,{state:'failed',exitCode:17,error:'USB closed'})])).callItems[0].html,/退出码 17/);
});

test('call details render repeat, first start time and output byte counts with original field names',()=>{
  const first='2026-11-30T09:08:07Z';
  const data=payload([sampleCall(7,{repeat:5,firstStartedAt:first,stdoutBytes:4096,stderrBytes:32})]);
  const html=deviceDiagnosticsModel(data).callItems[0].html;
  assert.ok(html.includes('<dt>重复次数<code>repeat</code></dt><dd>5</dd>'));
  const firstTime=new Date(first).toLocaleString('zh-CN',{year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false});
  assert.ok(html.includes(`<dt>首次开始时间<code>firstStartedAt</code></dt><dd>${escapeHTML(firstTime)}</dd>`));
  assert.ok(html.includes('<dt>标准输出大小<code>stdoutBytes</code></dt><dd>4 KB</dd>'));
  assert.ok(html.includes('<dt>错误输出大小<code>stderrBytes</code></dt><dd>32 B</dd>'));
  assert.match(html.split('</summary>')[0],/重复 5 次/);
  assert.equal(data.calls[0].firstStartedAt,first);assert.equal(data.calls[0].repeat,5);
});

test('call summaries show repeat count only when greater than one',()=>{
  for(const repeat of [undefined,null,0,1,2,512]){
    const html=deviceDiagnosticsModel(payload([sampleCall(1,{repeat})])).callItems[0].html;
    const summary=html.split('</summary>')[0];
    if(repeat>1)assert.ok(summary.includes(`重复 ${repeat} 次`));
    else assert.doesNotMatch(summary,/重复/);
  }
});

test('missing first start time is omitted while zero output byte counts remain visible',()=>{
  for(const firstStartedAt of [undefined,null,'']){
    const html=deviceDiagnosticsModel(payload([sampleCall(1,{repeat:1,firstStartedAt,stdoutBytes:0,stderrBytes:0})])).callItems[0].html;
    assert.doesNotMatch(html,/首次开始时间|<code>firstStartedAt<\/code>/);
    assert.ok(html.includes('<dt>重复次数<code>repeat</code></dt><dd>1</dd>'));
    assert.ok(html.includes('<dt>标准输出大小<code>stdoutBytes</code></dt><dd>0 B</dd>'));
    assert.ok(html.includes('<dt>错误输出大小<code>stderrBytes</code></dt><dd>0 B</dd>'));
  }
});

test('USB error-only entries render as escaped read errors without inventing a device',()=>{
  const error='<img src=x onerror="alert(1)"> permission denied';
  for(const item of [{error},{error,vendorId:null,bus:'',device:null}]){
    const data=payload();data.usb.devices=[item];
    const model=deviceDiagnosticsModel(data),row=model.usb.find(row=>row.key==='usb-error-0');
    assert.ok(row);assert.match(row.html,/<strong>USB 读取错误<\/strong>/);
    assert.ok(row.html.includes(`<dt>错误<code>error</code></dt><dd>${escapeHTML(error)}</dd>`));
    assert.doesNotMatch(row.html,/<img|onerror="|USB 设备|—:—|<code>(?:bus|device|manufacturer|product|speed|configuration)<\/code>/);
    assert.equal(model.usb.filter(row=>row.key.startsWith('usb-device-')).length,0);
  }
});

test('USB devices with identity fields and errors remain devices, including zero-valued fields',()=>{
  for(const identity of [{vendorId:'05ac',bus:1,device:2},{vendorId:0},{bus:0},{device:0}]){
    const data=payload();data.usb.devices=[{...identity,product:'iPhone',error:'Interface read failed'}];
    const model=deviceDiagnosticsModel(data),row=model.usb.find(row=>row.key.startsWith('usb-device-'));
    assert.ok(row);assert.match(row.html,/<strong>iPhone<\/strong>/);
    assert.match(row.html,/<code>error<\/code><\/dt><dd>Interface read failed<\/dd>/);
    assert.doesNotMatch(row.html,/USB 读取错误/);
    assert.equal(model.usb.filter(row=>row.key.startsWith('usb-error-')).length,0);
  }
});

test('added call fields, repeat summary and USB read error render in English',()=>{
  const format=(text,args)=>text.replace(/\{(\d+)\}/g,(token,index)=>index<args.length?String(args[index]??''):token);
  const context=vm.createContext({
    t:(source,...args)=>format(nativeCatalog[source]?.[0]||source,args),
    ht:(source,...args)=>format(escapeHTML(nativeCatalog[source]?.[0]||source),args),
    getLocale:()=> 'en',esc:escapeHTML,bytes,deviceModelName
  });
  vm.runInContext(read('diagnostics-view.js').replace(/^import .*;\r?\n/gm,'').replace(/\bexport /g,''),context);
  const data=payload([sampleCall(1,{repeat:3,firstStartedAt:at,stdoutBytes:0,stderrBytes:8})]);
  data.usb.devices=[{error:'Access denied'}];
  const model=context.deviceDiagnosticsModel(data),html=model.callItems[0].html;
  for(const [label,field] of [['Repeat count','repeat'],['First start time','firstStartedAt'],['Standard output size','stdoutBytes'],['Error output size','stderrBytes']]){
    assert.ok(html.includes(`<dt>${label}<code>${field}</code></dt>`));
  }
  assert.match(html.split('</summary>')[0],/Repeated 3 times/);
  assert.match(model.usb.find(row=>row.key==='usb-error-0').html,/<strong>USB read error<\/strong>/);
  assert.doesNotMatch(html,/重复次数|首次开始时间|标准输出大小|错误输出大小/);
});

test('copy and export use the same current redacted JSON and report Copied only after success',async()=>{
  let copied='',saved;
  const f=viewFixture({clipboard:{writeText:async text=>{copied=text;}},save:async(name,blob)=>{saved={name,blob};}});await flush();
  f.click('[data-device-copy]');await flush();assert.equal(f.q('[data-device-action-status]').textContent,'已复制');
  f.click('[data-device-export]');await flush();assert.equal(saved.blob.type,'application/json');
  assert.match(saved.name,/^iphone-device-calls-.*\.json$/);assert.equal(await saved.blob.text(),copied);
  assert.deepEqual(JSON.parse(copied),redactDeviceDiagnostics(payload()));assert.doesNotMatch(copied,/deviceId|device-0123456789abcdef|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/);
  assert.equal(f.reads.length,1,'copy/export do not issue any request');f.view.destroy();
});

test('tab switch or close before export begins discards it; late save/copy completions cannot publish status',async()=>{
  for(const action of ['tab','close','identity']){
    let saved=0,valid=true;const copy=deferred();
    const f=viewFixture({valid:()=>valid,clipboard:{writeText:()=>copy.promise},save:()=>{saved++;}});await flush();
    f.click('[data-device-copy]');f.click('[data-device-export]');
    if(action==='tab')f.click('[data-diagnostic-tab="tasks"]');else if(action==='close')f.view.destroy();else valid=false;
    copy.resolve();await flush();assert.equal(saved,0,action);
    if(action!=='close'){assert.notEqual(f.q('[data-device-action-status]').textContent,'已复制',action);f.view.destroy();}
  }
  const save=deferred();const f=viewFixture({save:()=>save.promise});await flush();f.click('[data-device-export]');await flush();
  f.click('[data-diagnostic-tab="tasks"]');save.resolve();await flush();assert.equal(f.q('[data-device-action-status]').textContent,'');f.view.destroy();
});

test('clipboard failure remains explicit and emits no success',async()=>{
  const f=viewFixture({clipboard:{writeText:async()=>{throw new Error('denied');}}});await flush();f.click('[data-device-copy]');await flush();
  assert.equal(f.q('[data-device-action-status]').textContent,'无法自动复制，请使用“导出 JSON”。');f.view.destroy();
});

test('original non-native task list, details, refresh and JSON download still work without task polling',async()=>{
  const task={id:taskID,kind:'backup',deviceName:'Legacy phone',state:'failed',createdAt:at,message:'failed',failure:{message:'Test'},transport:'usb'},report={task,generatedAt:at,appVersion:'test'};
  let saved=0;const f=viewFixture({save:()=>{saved++;},request:path=>{
    if(path===DEVICE_CALLS_PATH)return Promise.resolve(payload());
    if(path.endsWith('/download'))return Promise.resolve(new Blob(['{}'],{type:'application/json'}));
    if(path===`diagnostics/tasks/${taskID}`)return Promise.resolve(report);
    return Promise.resolve({items:[task],devices:[],total:1});
  }});await flush();f.click('[data-diagnostic-tab="tasks"]');await flush();
  assert.match(f.q('[data-diagnostic-rows]').innerHTML,/Legacy phone/);assert.equal(f.timers.pending.size,0);
  f.click(`[data-diagnostic-task="${taskID}"]`);await flush();assert.equal(f.q('[data-diagnostic-download]').disabled,false);
  f.click('[data-diagnostic-download]');await flush();assert.equal(saved,1);assert.equal(f.reads.at(-1).path,`diagnostics/tasks/${taskID}/download`);
  f.click('[data-diagnostic-detail-refresh]');await flush();assert.equal(f.reads.at(-1).path,`diagnostics/tasks/${taskID}`);
  f.click('[data-diagnostic-back]');assert.equal(f.q('[data-diagnostic-list]').hidden,false);
  f.click('[data-diagnostic-refresh]');await flush();assert.equal(f.reads.at(-1).path,'diagnostics/tasks?limit=50&offset=0');
  assert.equal(f.timers.pending.size,0);f.view.destroy();
  assert.equal(diagnosticListPath({state:'failed',deviceId:internalID}),`diagnostics/tasks?limit=50&offset=0&deviceId=${internalID}&state=failed`);
  assert.equal(diagnosticTaskPath(taskID,true),`diagnostics/tasks/${taskID}/download`);
  assert.match(diagnosticRowsHTML([{...task,deviceName:'<script>alert(1)</script>'}]),/&lt;script&gt;/);
  assert.match(diagnosticDetailsHTML(report),/仅显示应用仍保留的任务记录/);
});

test('late task details and task download responses are discarded when leaving the tasks tab',async()=>{
  const detail=deferred(),download=deferred();let saved=0;
  const task={id:taskID,state:'failed',kind:'backup',createdAt:at,deviceName:'Phone'};
  const f=viewFixture({save:()=>{saved++;},request:path=>path===DEVICE_CALLS_PATH?Promise.resolve(payload()):path.endsWith('/download')?download.promise:path===`diagnostics/tasks/${taskID}`?detail.promise:Promise.resolve({items:[task],total:1,devices:[]})});
  await flush();f.click('[data-diagnostic-tab="tasks"]');await flush();f.click(`[data-diagnostic-task="${taskID}"]`);
  f.click('[data-diagnostic-tab="device"]');detail.resolve({task,generatedAt:at});await flush();assert.equal(f.q('[data-diagnostic-download]').disabled,true);
  f.click('[data-diagnostic-tab="tasks"]');await flush();f.click(`[data-diagnostic-task="${taskID}"]`);await flush();f.click('[data-diagnostic-download]');
  const signal=f.reads.at(-1).options.signal;f.click('[data-diagnostic-tab="device"]');assert.equal(signal.aborted,true);
  download.resolve(new Blob(['{}']));await flush();assert.equal(saved,0);f.view.destroy();
});

test('tabs support arrow keys and explanations describe mounts and in-memory retention accurately',async()=>{
  const f=viewFixture({request:path=>path===DEVICE_CALLS_PATH?Promise.resolve(payload()):Promise.resolve({items:[],devices:[],total:0})});await flush();
  assert.match(f.root.innerHTML,/挂载列表为空只表示没有观察到文件系统挂载，不代表 USB 没有接入/);
  assert.match(f.root.innerHTML,/libusb\/usbmuxd/);assert.match(f.root.innerHTML,/gphotofs 或 usbfs/);
  assert.match(f.root.innerHTML,/最多 512 条，应用重启后清空，旧调用不会补回/);assert.match(f.root.innerHTML,/最近 200 条/);
  let prevented=false;f.root.listeners.get('keydown')({target:f.q('[data-diagnostic-tab="device"]'),key:'ArrowRight',preventDefault(){prevented=true;}});await flush();
  assert.equal(prevented,true);assert.equal(f.q('[data-diagnostic-tab="tasks"]').getAttribute('aria-selected'),'true');assert.equal(f.timers.pending.size,0);f.view.destroy();
});

test('new view translations exist, have one English column and matching placeholders; imports retain the current version',()=>{
  const source=read('diagnostics-view.js'),keys=new Set();
  for(const m of source.matchAll(/\b(?:t|ht)\(\s*(['"])((?:\\.|(?!\1)[^\\\r\n])*)\1/g))if(/\p{Script=Han}/u.test(m[2]))keys.add(m[2]);
  assert.ok(keys.size>100);for(const key of keys)assert.equal(hasMessage(key),true,key);
  const placeholders=text=>[...text.matchAll(/\{\d+\}/g)].map(m=>m[0]).sort();
  for(const [key,row] of Object.entries(nativeCatalog)){assert.equal(row.length,1,key);assert.ok(row[0].trim(),key);assert.deepEqual(placeholders(key),placeholders(row[0]),key);}
  const declared=[...read('catalog-native.js').matchAll(/^\s*"([^"]+)":/gm)].map(m=>m[1]);
  assert.equal(declared.length,new Set(declared).size);assert.equal(declared.length,Object.keys(nativeCatalog).length);
  const assetVersion=JSON.parse(readFileSync(new URL('../../../../native-webui-manifest.json',import.meta.url),'utf8')).asset_version;
  for(const m of source.matchAll(/^import .* from ['"]([^'"]+)['"]/gm))assert.equal(m[1].split('?v=')[1],assetVersion);
  assert.doesNotMatch(source,/\b(?:fetch|mutate)\s*\(|['"`]\/?api\/(?:refresh|pair)|method\s*:\s*['"](?:POST|PUT|DELETE|PATCH)['"]/);
});
