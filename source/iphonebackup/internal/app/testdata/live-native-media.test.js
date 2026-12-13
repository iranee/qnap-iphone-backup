'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const {searchApps}=require('../webui/js/app-search.js');
const source=fs.readFileSync(path.join(__dirname,'../webui/js/live-native-media.js'),'utf8').replace(/^import .*;\r?\n/gm,'').replace(/^export /gm,'');
class APIError extends Error {constructor(message,status,details={}){super(message);this.status=status;Object.assign(this,details);}}
const api=vm.createContext({APIError,URL,URLSearchParams,Blob,DOMException,globalThis:{},createNativeHistoryMedia:()=>{}});
vm.runInContext(source,api);
const origin='http://localhost:18793',device='a'.repeat(40),name='DCIM/100APPLE/测试 & 1.png';
const url=op=>api.liveNativeMediaURL(device,name,op,origin);

test('phone media accepts only canonical same-origin read paths',async()=>{
 const value=url('preview'); assert.equal(new URL(value,origin).searchParams.get('path'),name);
 for(const bad of ['../DCIM/a.png','/DCIM/a.png','DCIM//a.png','DCIM/../a.png','DCIM/a\\b.png','DCIM/a\nb.png','Documents/a.png','DCIM/a.html','DCIM/a/b/c/d.png']) assert.throws(()=>api.liveNativeMediaURL(device,bad,'preview',origin));
 for(const bad of ['https://example.org'+value,value+'&photo=1',value+'&unknown=x',value+'#x',value.replace('/preview?','/delete?')]) {
  let calls=0; await assert.rejects(api.readLiveNativeMedia(bad,{origin,fetch:async()=>{calls++;}}));assert.equal(calls,0);
 }
});

test('phone image fetch is bounded and supplies no write headers or bodies',async()=>{
 let request;
 const result=await api.readLiveNativeMedia(url('thumbnail'),{origin,fetch:async(value,options)=>{request={value,options};return new Response(new Blob(['image'],{type:'image/jpeg'}));}});
 assert.equal(result.type,'image/jpeg');assert.equal(await result.text(),'image');
 assert.equal(request.options.mode,'same-origin');assert.equal(request.options.redirect,'error');assert.equal(request.options.credentials,'same-origin');assert.equal(request.options.body,undefined);
 for(const response of [new Response('html',{headers:{'Content-Type':'text/html'}}),new Response('small',{headers:{'Content-Type':'image/jpeg','Content-Length':String(256*1024+1)}}),new Response(new Uint8Array(256*1024+1),{headers:{'Content-Type':'image/png'}})]) await assert.rejects(api.readLiveNativeMedia(url('thumbnail'),{origin,fetch:async()=>response}));
});

test('HEIC thumbnails contain full originals and share the 32 MiB preview bound',async()=>{
 for(const type of ['image/heic','image/heif']){
  for(const op of ['thumbnail','preview']){
   const data=new Uint8Array(256*1024+1);
   const blob=await api.readLiveNativeMedia(url(op),{origin,fetch:async()=>new Response(data,{headers:{'Content-Type':type}})});
   assert.equal(blob.size,data.length);assert.equal(blob.type,type);
   await assert.rejects(api.readLiveNativeMedia(url(op),{origin,fetch:async()=>new Response('x',{headers:{'Content-Type':type,'Content-Length':String(32*1024**2+1)}})}),error=>error.code==='media_input_limit');
  }
 }
 let cancelled=false;
 const body=new ReadableStream({start(controller){controller.enqueue(new Uint8Array(32*1024**2));controller.enqueue(new Uint8Array(1));},cancel(){cancelled=true;}});
 await assert.rejects(api.readLiveNativeMedia(url('thumbnail'),{origin,fetch:async()=>new Response(body,{headers:{'Content-Type':'image/heic'}})}),error=>error.code==='media_input_limit');
 assert.equal(cancelled,true);
});

test('phone video uses a one-byte probe then same-origin range playback',async()=>{
 const value=api.liveNativeMediaURL(device,'DCIM/100APPLE/a.mov','preview',origin);let options;
 const result=await api.readLiveNativeMedia(value,{origin,video:true,fetch:async(_url,opts)=>{options=opts;return new Response('x',{status:206,headers:{'Content-Type':'video/quicktime'}});}});
 assert.equal(result,origin+value);assert.equal(options.headers.Range,'bytes=0-0');
 const controller=new AbortController();controller.abort();let calls=0;
 await assert.rejects(api.readLiveNativeMedia(value,{origin,signal:controller.signal,fetch:async()=>{calls++;}}),{name:'AbortError'});assert.equal(calls,0);
});

test('phone media preserves authorization failures and cancels oversized bodies',async()=>{
 await assert.rejects(api.readLiveNativeMedia(url('preview'),{origin,fetch:async()=>new Response(JSON.stringify({code:'account_identity_changed'}),{status:403})}),error=>error.status===403&&error.code==='account_identity_changed');
 let cancelled=false;
 const body=new ReadableStream({start(controller){controller.enqueue(new Uint8Array(256*1024+1));},cancel(){cancelled=true;}});
 await assert.rejects(api.readLiveNativeMedia(url('thumbnail'),{origin,fetch:async()=>new Response(body,{headers:{'Content-Type':'image/jpeg'}})}));assert.equal(cancelled,true);
});

// All icon responses, images, clocks and DOM lifecycles below are local fixtures.
// No network, device connection, persistence or external services are used.
const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jAZkAAAAASUVORK5CYII=','base64');
const iconURL=(app='com.example.app',dev=device)=>api.liveNativeAppIconURL(dev,app,origin);
const iconResponse=()=>new Response(png,{headers:{'Content-Type':'image/png','Content-Length':String(png.length)}});
const tick=async()=>{for(let i=0;i<8;i++)await new Promise(resolve=>setImmediate(resolve));};
const deferred=()=>{let resolve;const promise=new Promise(yes=>{resolve=yes});return {promise,resolve}};

test('app icon helper rejects identifier and URL injection before any fetch',async()=>{
 const value=iconURL();assert.equal(value,`/api/devices/${device}/live-files/app-icon?app=com.example.app&category=apps`);
 for(const bad of ['',null,{},'-flag','com/app','com\\app','com.app&path=x','com.app?x','com.app\n','x'.repeat(256)])assert.throws(()=>api.liveNativeAppIconURL(device,bad,origin));
 for(const bad of ['../device','device/x','device?x',null,{},'x'.repeat(129)])assert.throws(()=>api.liveNativeAppIconURL(bad,'com.app',origin));
 for(const bad of ['file:///tmp','http://user:secret@localhost'])assert.throws(()=>api.liveNativeAppIconURL(device,'com.app',bad));
 for(const bad of [value+'&app=com.evil',value+'&category=apps',value+'&path=x',value+'#x',value.replace('category=apps','category=photos'),value.replace('com.example.app','com%2Fapp'),value.replace('app-icon?','download?'),'https://example.org'+value,'http://user@localhost:18793'+value,value.replace('/live-files/','/live-files/../live-files/'),value.replace('app=com','app=%63om')]){
  let calls=0;await assert.rejects(api.readLiveNativeAppIcon(bad,{origin,fetch:async()=>{calls++}}));assert.equal(calls,0);
 }
});

test('app icon reads PNG only, using bounded same-origin GET without writes',async()=>{
 let request;
 const blob=await api.readLiveNativeAppIcon(origin+iconURL(),{origin,fetch:async(value,options)=>{request={value,options};return iconResponse()}});
 assert.equal(blob.type,'image/png');assert.equal(blob.size,png.length);assert.deepEqual(Buffer.from(await blob.arrayBuffer()),png);
 assert.equal(request.value,origin+iconURL());assert.equal(request.options.method,'GET');assert.equal(request.options.mode,'same-origin');assert.equal(request.options.credentials,'same-origin');assert.equal(request.options.redirect,'error');assert.equal(request.options.cache,'no-store');assert.equal(request.options.headers.Accept,'image/png');assert.equal(request.options.body,undefined);
 const invalid=[new Response(png,{headers:{'Content-Type':'image/jpeg'}}),new Response('<svg/>',{headers:{'Content-Type':'image/png'}}),new Response(null,{status:204}),new Response(png,{headers:{'Content-Type':'image/png','Content-Length':String(300*1024+1)}}),new Response(png,{headers:{'Content-Type':'image/png','Content-Length':'bad'}})];
 const corrupt=Buffer.from(png);corrupt[0]=0;invalid.push(new Response(corrupt,{headers:{'Content-Type':'image/png'}}));
 const hugePixels=Buffer.from(png);hugePixels.writeUInt32BE(4000001,16);invalid.push(new Response(hugePixels,{headers:{'Content-Type':'image/png'}}));
 invalid.push(new Response(png.subarray(0,png.length-1),{headers:{'Content-Type':'image/png'}}));
 invalid.push(new Response(Buffer.concat([png,Buffer.from('trailing')]),{headers:{'Content-Type':'image/png'}}));
 for(const response of invalid)await assert.rejects(api.readLiveNativeAppIcon(iconURL(),{origin,fetch:async()=>response}));
});

test('app icon helper accepts exactly 300 KiB, including a valid ancillary PNG chunk',async()=>{
 const payload=Buffer.alloc(300*1024-png.length-12,65);payload.write('padding');payload[7]=0;
 const chunk=Buffer.alloc(payload.length+12);chunk.writeUInt32BE(payload.length);chunk.write('tEXt',4);payload.copy(chunk,8);
 let crc=0xffffffff;for(const byte of chunk.subarray(4,-4)){crc^=byte;for(let bit=0;bit<8;bit++)crc=(crc>>>1)^((crc&1)?0xedb88320:0)}chunk.writeUInt32BE((crc^0xffffffff)>>>0,chunk.length-4);
 const data=Buffer.concat([png.subarray(0,33),chunk,png.subarray(33)]);assert.equal(data.length,300*1024);
 const blob=await api.readLiveNativeAppIcon(iconURL(),{origin,fetch:async()=>new Response(data,{headers:{'Content-Type':'image/png','Content-Length':String(data.length)}})});assert.equal(blob.size,300*1024);
});

test('app icon size cap applies to streams and cancellation and identity errors survive',async()=>{
 let cancelled=false;
 const body=new ReadableStream({start(controller){controller.enqueue(new Uint8Array(300*1024+1))},cancel(){cancelled=true}});
 await assert.rejects(api.readLiveNativeAppIcon(iconURL(),{origin,fetch:async()=>new Response(body,{headers:{'Content-Type':'image/png'}})}));assert.equal(cancelled,true);
 for(const [status,code] of [[409,'live_busy'],[403,'account_identity_changed']])await assert.rejects(api.readLiveNativeAppIcon(iconURL(),{origin,fetch:async()=>new Response(JSON.stringify({code}),{status})}),error=>error.status===status&&error.code===code);
 const controller=new AbortController();controller.abort();let calls=0;
 await assert.rejects(api.readLiveNativeAppIcon(iconURL(),{origin,signal:controller.signal,fetch:async()=>{calls++}}),{name:'AbortError'});assert.equal(calls,0);
 const late=new AbortController(),pending=deferred();
 const result=api.readLiveNativeAppIcon(iconURL(),{origin,signal:late.signal,fetch:async()=>pending.promise});late.abort();pending.resolve(iconResponse());await assert.rejects(result,{name:'AbortError'});
});

const moreSource=fs.readFileSync(path.join(__dirname,'../webui/js/more.js'),'utf8');
const assetVersion=JSON.parse(fs.readFileSync(path.join(__dirname,'../../../../native-webui-manifest.json'),'utf8')).asset_version;
const importLiteral=`import('./live-native-media.js?v=${assetVersion}')`;
const phoneSource=moreSource.slice(moreSource.indexOf('  // 查看手机'),moreSource.indexOf('  const viewer=mediaViewer(ctx)')).replace(importLiteral,'loadAppIconMedia()');
assert.ok(phoneSource.includes('loadAppIconMedia()'),'Execute the real phone region with an offline module-loader fixture');
function iconsFixture({ids=['com.one','com.two'],fetch:transport,decodeFails=false}={}){
 let now=0,nextTimer=1,nextBlob=1,currentDevice=device;
 const observers=new Set(),timers=new Map(),blobURLs=new Set(),revoked=[],calls=[],failures=[];
 const classes=()=>{const set=new Set();return {contains:key=>set.has(key),add:(...keys)=>keys.forEach(key=>set.add(key)),remove:(...keys)=>keys.forEach(key=>set.delete(key))}};
 class FixtureImage{
  constructor(){this.hidden=true;this.naturalWidth=1;this.naturalHeight=1;this.attrs={};this.onload=null;this.onerror=null}
  get src(){return this.attrs.src||''}set src(value){this.attrs.src=value;queueMicrotask(()=>{if(this.attrs.src===value)(decodeFails?this.onerror:this.onload)?.()})}
  getAttribute(key){return this.attrs[key]??null}removeAttribute(key){delete this.attrs[key]}
 }
 class IconNode{
  constructor(id){this.dataset={appIcon:id};this.image=new FixtureImage();this.fallback={hidden:false};this.classList=classes()}
  querySelector(selector){return selector==='img'?this.image:this.fallback}
 }
 const listeners=new Map(),document={hidden:false,addEventListener:(name,fn)=>listeners.set(name,fn)};
 const SC={pages:[],classList:classes(),querySelectorAll:selector=>selector.includes('.pg')?SC.pages.filter(page=>page.isConnected&&!page.classList.contains('out')):[],querySelector:()=>null};
 const S={user:{id:'alice'},dev:device,st:[{n:'live'}],busy:false,tasks:[],devices:[{id:device,connected:true}]};
 const escape=value=>String(value??'').replace(/[&<>"']/g,char=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[char]));
 const decode=value=>value.replace(/&(?:amp|lt|gt|quot|#39);/g,char=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[char]));
 let vmAPI;
 const ctx={S,SC,P:{},A:{},OPEN:{},searchApps,enc:encodeURIComponent,esc:escape,t:x=>x,T:escape,ic:()=>'<svg></svg>',row:(text,o={})=>`<div>${o.i?.[2]||''}${text}</div>`,grp:rows=>rows.join(''),note:(a,b,c)=>a+(b||'')+(c||''),waiting:()=>'<span>waiting</span>',cur:()=>S.devices.find(d=>d.id===currentDevice),date:x=>x,draw:()=>{},closeViewer:()=>{},fail:error=>failures.push(error),isIdentityError:error=>error?.code==='account_identity_changed',active:task=>['queued','running','waiting','archiving','cancelling'].includes(task.state),run:fn=>fn(),api:async()=>({items:[]}),go:()=>{}};
 const loadAppIconMedia=async()=>({liveNativeAppIconURL:(dev,id)=>api.liveNativeAppIconURL(dev,id,origin),readLiveNativeAppIcon:(value,{signal})=>api.readLiveNativeAppIcon(value,{origin,signal,fetch:async(url,options)=>{const parsed=new URL(url),call={dev:parsed.pathname.split('/')[3],id:parsed.searchParams.get('app'),signal:options.signal,options};calls.push(call);return transport?transport(call,calls.length):iconResponse()}})});
 class Observer{constructor(callback){this.callback=callback}observe(){observers.add(this)}disconnect(){observers.delete(this)}}
 class Clock extends Date{static now(){return now}}
 class LocalURL extends URL{static createObjectURL(){const value='blob:offline-'+nextBlob++;blobURLs.add(value);return value}static revokeObjectURL(value){blobURLs.delete(value);revoked.push(value)}}
 const schedule=(fn,delay,repeat)=>{const id=nextTimer++;timers.set(id,{fn,at:now+delay,delay,repeat});return id};
 const context=vm.createContext({...ctx,URL:LocalURL,URLSearchParams,TextEncoder,Image:FixtureImage,AbortController,DOMException,Date:Clock,MutationObserver:Observer,document,globalThis:{window:{addEventListener:(name,fn)=>{const previous=listeners.get(name);listeners.set(name,()=>{previous?.();fn()})}}},loadAppIconMedia,setTimeout:(fn,delay)=>schedule(fn,delay,false),clearTimeout:id=>timers.delete(id),setInterval:(fn,delay)=>schedule(fn,delay,true),clearInterval:id=>timers.delete(id),top:()=>S.st.at(-1),body:()=>null,message:error=>error.message,segs:()=>'',retry:()=>'',closeViewer:()=>{}});
 vm.runInContext(phoneSource+`\n globalThis.fixtureAPI={resetLive,syncAppIcons,clearAppIcons,get state(){return L},get cache(){return appIcons},get session(){return appIconSession}};`,context);
 vmAPI=context.globalThis.fixtureAPI;
 const render=({reuse=false}={})=>{
  const [,html,options]=ctx.P.live();
  if(reuse)return SC.pages.at(-1);
  const old=SC.pages.at(-1);if(old)old.isConnected=false;
  const page={isConnected:true,classList:classes(),icons:[...html.matchAll(/data-app-icon="([^"]*)"/g)].map(match=>new IconNode(decode(match[1]))),querySelector:()=>null,querySelectorAll(selector){return selector==='[data-app-icon]'?this.icons:[]}};
  SC.pages=[page];options.wire?.(page);return page;
 };
 const notify=()=>{for(const observer of [...observers])observer.callback()};
 const reset=(dev=device,apps=ids)=>{currentDevice=dev;S.dev=dev;if(!S.devices.some(d=>d.id===dev))S.devices.push({id:dev,connected:true});vmAPI.resetLive(dev);vmAPI.state.seg='app';vmAPI.state.apps=apps.map(id=>({id,name:id}));S.st=[{n:'live'}]};
 const advance=async ms=>{now+=ms;for(const [id,timer] of [...timers])if(timer.at<=now){if(timer.repeat)timer.at=now+timer.delay;else timers.delete(id);timer.fn()}await tick()};
 reset();
 return {S,ctx,SC,calls,failures,revoked,blobURLs,vmAPI,render,reset,notify,advance,document,listeners,dispose:()=>vmAPI.clearAppIcons()};
}

test('App page uses real icon HTML, serial reads and redraw/bundle deduplication',async()=>{
 const first=deferred(),second=deferred();
 const h=iconsFixture({ids:['com.one','com.one','com.two'],fetch:(_call,n)=>n===1?first.promise:second.promise});
 try{
  h.render();await tick();assert.equal(h.calls.length,1);h.render();h.render({reuse:true});await tick();assert.equal(h.calls.length,1);
  first.resolve(iconResponse());await tick();assert.deepEqual(h.calls.map(call=>call.id),['com.one','com.two']);
  second.resolve(iconResponse());await tick();assert.equal(h.vmAPI.cache.size,2);assert.ok(h.SC.pages[0].icons.every(icon=>icon.classList.contains('loaded')&&!icon.image.hidden&&icon.fallback.hidden));
  h.render();await tick();assert.equal(h.calls.length,2);assert.ok(h.SC.pages[0].icons.every(icon=>icon.image.src.startsWith('blob:offline-')));
 }finally{h.dispose()}
});

test('leaving App page immediately aborts and ignores late responses, returning reuses successes',async()=>{
 const pending=deferred();const h=iconsFixture({fetch:(_call,n)=>n===1?iconResponse():pending.promise});
 try{
  const page=h.render();await tick();assert.equal(h.vmAPI.cache.size,1);assert.equal(h.calls.length,2);
  h.S.st.push({n:'files'});h.notify();assert.equal(h.calls[1].signal.aborted,true);assert.equal(h.vmAPI.session,null);
  pending.resolve(iconResponse());await tick();assert.equal(h.vmAPI.cache.size,1);assert.equal(page.icons[1].image.hidden,true);
  h.S.st.pop();h.render({reuse:true});await tick();assert.equal(h.calls.length,3);assert.equal(page.icons[0].fallback.hidden,true);
 }finally{h.dispose()}
});

test('device/account changes isolate cache and cancel old reads with identical bundle IDs',async()=>{
 const pending=deferred(),other='b'.repeat(40);const h=iconsFixture({ids:['com.one'],fetch:(_call,n)=>n===1?pending.promise:iconResponse()});
 try{
  const old=h.render();await tick();h.reset(other);h.render();assert.equal(h.calls[0].signal.aborted,true);assert.equal(h.vmAPI.cache.size,0);
  pending.resolve(iconResponse());await tick();assert.deepEqual(h.calls.map(call=>call.dev),[device,other]);assert.equal(old.icons[0].image.hidden,true);assert.equal(h.vmAPI.cache.size,1);
  const prior=[...h.blobURLs];h.S.user={id:'bob'};h.notify();assert.equal(h.vmAPI.cache.size,0);assert.ok(prior.every(url=>h.revoked.includes(url)));
  h.reset(other);h.render();await tick();assert.equal(h.calls.length,3);assert.equal(h.vmAPI.cache.size,1);
 }finally{h.dispose()}
});

test('a replaced App list cannot accept a late icon for a removed bundle',async()=>{
 const pending=deferred();const h=iconsFixture({ids:['com.old'],fetch:(_call,n)=>n===1?pending.promise:iconResponse()});
 try{
  h.render();await tick();h.vmAPI.state.apps=[{id:'com.new'}];const page=h.render();pending.resolve(iconResponse());await tick();
  assert.deepEqual(h.calls.map(call=>call.id),['com.old','com.new']);assert.equal(h.vmAPI.cache.has('com.old'),false);assert.equal(h.vmAPI.cache.has('com.new'),true);assert.equal(page.icons[0].fallback.hidden,true);
 }finally{h.dispose()}
});

test('icon authorization failure clears the private cache and reaches the identity handler',async()=>{
 const h=iconsFixture({fetch:(_call,n)=>n===1?iconResponse():new Response(JSON.stringify({code:'account_identity_changed'}),{status:403})});
 try{h.render();await tick();assert.equal(h.failures.length,1);assert.equal(h.failures[0].code,'account_identity_changed');assert.equal(h.vmAPI.cache.size,0);assert.equal(h.blobURLs.size,0);assert.equal(h.vmAPI.session,null)}finally{h.dispose()}
});

test('backup/verification busy state paints only earlier successes and blocks new icon reads',async()=>{
 for(const kind of ['backup','verifybackup']){
  const h=iconsFixture({ids:['com.one']});
  try{
   h.render();await tick();assert.equal(h.calls.length,1);
   h.S.tasks=[{kind,deviceId:device,state:'running'}];h.vmAPI.state.apps.push({id:'com.two'});const page=h.render();await h.advance(250);
   assert.equal(h.calls.length,1);assert.equal(page.icons[0].fallback.hidden,true);assert.equal(page.icons[1].image.hidden,true);
   h.S.tasks=[];await h.advance(250);assert.equal(h.calls.length,2);assert.equal(page.icons[1].fallback.hidden,true);
  }finally{h.dispose()}
 }
 const h=iconsFixture();try{h.S.tasks=[{kind:'backup',deviceId:device,state:'queued'}];h.render();await tick();assert.equal(h.calls.length,0)}finally{h.dispose()}
});

test('busy transitions and disconnect cancel pending reads without caching late data',async()=>{
 for(const transition of ['busy','disconnect']){
  const pending=deferred();const h=iconsFixture({ids:['com.one'],fetch:(_call,n)=>n===1?pending.promise:iconResponse()});
  try{
   const page=h.render();await tick();
   if(transition==='busy')h.S.tasks=[{kind:'verifybackup',deviceId:device,state:'running'}];else h.S.devices[0].connected=false;
   await h.advance(250);assert.equal(h.calls[0].signal.aborted,true);
   pending.resolve(iconResponse());await tick();assert.equal(h.vmAPI.cache.size,0);assert.equal(page.icons[0].image.hidden,true);assert.equal(h.calls.length,1);
   h.S.tasks=[];h.S.devices[0].connected=true;await h.advance(250);assert.equal(h.calls.length,2);assert.equal(h.vmAPI.cache.size,1);
  }finally{h.dispose()}
 }
});

test('409 is a temporary serial backoff, not a cached placeholder or lease bypass',async()=>{
 const h=iconsFixture({ids:['com.one'],fetch:(_call,n)=>n===1?new Response(JSON.stringify({code:'live_busy'}),{status:409}):iconResponse()});
 try{
  const page=h.render();await tick();assert.equal(h.calls.length,1);assert.equal(h.vmAPI.cache.size,0);assert.equal(page.icons[0].image.hidden,true);
  h.render();await h.advance(29999);assert.equal(h.calls.length,1);await h.advance(251);assert.equal(h.calls.length,2);assert.equal(h.vmAPI.cache.size,1);
  assert.equal(h.calls[0].options.body,undefined);assert.equal(h.calls[0].options.headers.Accept,'image/png');
 }finally{h.dispose()}
});

test('invalid PNG or failed browser decode stays a placeholder and is never a success cache entry',async()=>{
 for(const options of [{fetch:()=>new Response('not PNG',{headers:{'Content-Type':'image/png'}})},{decodeFails:true}]){
  const h=iconsFixture({ids:['com.one'],...options});
  try{const page=h.render();await tick();assert.equal(h.vmAPI.cache.size,0);assert.equal(h.blobURLs.size,0);assert.equal(page.icons[0].image.hidden,true);assert.equal(page.icons[0].fallback.hidden,false);h.render();await tick();assert.equal(h.calls.length,1)}finally{h.dispose()}
 }
});

test('icon cache is capacity-limited, expires within ten minutes and pagehide clears it',async()=>{
 const h=iconsFixture({ids:Array.from({length:70},(_,i)=>'com.app'+i)});
 try{
  h.render();await tick();assert.equal(h.calls.length,70);assert.equal(h.vmAPI.cache.size,64);assert.equal(h.blobURLs.size,64);
  h.render();await tick();assert.equal(h.calls.length,70);
  h.S.st=[{n:'home'}];h.notify();await h.advance(600001);assert.equal(h.vmAPI.cache.size,0);assert.equal(h.blobURLs.size,0);
  h.reset(device,['com.one']);h.render();await tick();assert.equal(h.vmAPI.cache.size,1);h.listeners.get('pagehide')();assert.equal(h.vmAPI.cache.size,0);assert.equal(h.vmAPI.session,null);
 }finally{h.dispose()}
});

test('App segment switch and hidden document stop reads; App list errors retain the app key',async()=>{
 const pending=deferred();const h=iconsFixture({ids:['com.one'],fetch:()=>pending.promise});
 try{
  h.render();await tick();h.ctx.A.seg('ov');assert.equal(h.calls[0].signal.aborted,true);pending.resolve(iconResponse());await tick();assert.equal(h.vmAPI.cache.size,0);
  h.reset();h.render();await tick();h.document.hidden=true;h.listeners.get('visibilitychange')();assert.equal(h.vmAPI.session,null);
  h.vmAPI.state.apps=null;h.vmAPI.state.err.app='fixture app error';h.document.hidden=false;
  assert.ok(h.ctx.P.live()[1].includes('fixture app error'));assert.ok(moreSource.includes("const loadApps=()=>guard('app'"));
 }finally{h.dispose()}
});
