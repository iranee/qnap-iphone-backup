'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../webui/js/home-screen-preview.js'),'utf8').replace(/^import .*;\r?\n/gm,'').replace(/^export /gm,'');
const flush=async()=>{for(let i=0;i<4;i++)await new Promise(setImmediate);};
function fixture(overrides={}){
 const calls=[],shown=[],revoked=[];let clock=0,count=0;
 const context=vm.createContext({AbortController,performance,Blob,Image:class{},URL,setTimeout,clearTimeout,
  isIdentityError:e=>e.code==='account_identity_changed',readEncryptedAsset:async(response,{limit})=>{const blob=await response.blob();if(blob.size>limit)throw Error('oversized');return blob;}});
 vm.runInContext(source,context);
 const preview=context.createHomeScreenPreview({request:async(url,options)=>{calls.push({url,options});return new Blob(['png']);},
  show:url=>shown.push(url),decode:async()=>{},createURL:()=>`blob:synthetic-${++count}`,revokeURL:url=>revoked.push(url),
  now:()=>clock,setTimer:()=>1,clearTimer:()=>{},...overrides});
 return {preview,calls,shown,revoked,context,tick:ms=>{clock+=ms;}};
}
for(const [side,base] of [['mirror','../webui'],['shared','../../../../../shared/webui']]){
 const root=path.resolve(__dirname,base),css=fs.readFileSync(path.join(root,'css/device-screen.css'),'utf8');
 const rule=selector=>{const start=css.indexOf(selector+'{');assert.ok(start>=0,selector);return css.slice(start+selector.length+1,css.indexOf('}',start));};
 test(`${side}: shared wallpaper and live screenshots use the same hardware mask above the SVG`,()=>{
  const wallpaper=rule('.hpw[data-family]::after,.tk-device-hero-art[data-family]::after,.tk-device-thumb[data-family]::after');
  const preview=rule('.hpw>.hsp,#iphonebackup-app .tk-device-hero-art>.tk-home-screen-preview');
  assert.match(wallpaper,/content:"";position:absolute;z-index:1;/);
  assert.match(wallpaper,/background:url\("\.\.\/images\/device-wallpaper\.jpg"\) center\/cover no-repeat/);
  assert.match(preview,/position:absolute;z-index:2;/);
  for(const layer of [wallpaper,preview])for(const property of ['left:var(--device-screen-x)','top:var(--device-screen-y)','width:var(--device-screen-width)','height:var(--device-screen-height)','-webkit-mask-image:var(--device-screen-mask)','mask-image:var(--device-screen-mask)','pointer-events:none'])assert.ok(layer.includes(property),property);
  const finish=rule('.hpw[data-finish]::before,.tk-device-hero-art[data-finish]::before,.tk-device-thumb[data-finish]::before');
  assert.match(finish,/mix-blend-mode:color/);assert.match(finish,/mask-image:var\(--device-metal-mask\)/);
  assert.doesNotMatch(finish,/device-screen-mask|device-wallpaper/);
  assert.match(rule('.hpw[data-family="iphone-duo"]>.hsp,#iphonebackup-app .tk-device-hero-art[data-family="iphone-duo"]>.tk-home-screen-preview'),/object-fit:contain;background:#090909/);
  assert.match(rule('.tk-device-thumb'),/aspect-ratio:2\/3/);
 });
 test(`${side}: only unknown artwork suppresses wallpaper, finish and live screenshot overlays`,()=>{
  const layers=':is(.hpw,.tk-device-hero-art,.tk-device-thumb)[data-family="device-unknown"]::before,:is(.hpw,.tk-device-hero-art,.tk-device-thumb)[data-family="device-unknown"]::after';
  const preview='.hpw[data-family="device-unknown"]>.hsp,#iphonebackup-app .tk-device-hero-art[data-family="device-unknown"]>.tk-home-screen-preview';
  assert.equal(rule(layers),'content:none;display:none');
  assert.equal(rule(preview),'display:none');
  assert.ok(css.indexOf(layers)>css.indexOf('.hpw[data-finish]::before'),'unknown overrides must follow the shared compositing rules');
  for(const family of ['iphone-home','iphone-notch','iphone-island','iphone-duo','ipad-home','ipad-flat','ipad-mini']){
   const geometry=rule(`[data-family="${family}"]`);
   assert.match(geometry,/--device-screen-mask:url\(/);
   assert.match(geometry,/--device-metal-mask:url\(/);
   assert.doesNotMatch(geometry,/display:none|content:none/);
  }
  assert.match(fs.readFileSync(path.join(root,'css','app.css'),'utf8'),/^@import url\("\.\/device-screen\.css\?v=[^"]+"\);/);
 });
 test(`${side}: hiding a screenshot removes only its source, leaving the shared wallpaper container intact`,()=>{
  const app=fs.readFileSync(path.join(root,'js/app.js'),'utf8');
  const paint=app.match(/^const paintScreen=[^\n]+/m);assert.ok(paint);
  const frames=['iphone-island','iphone-duo','ipad-mini'].map(family=>({dataset:{family}}));
  const images=frames.map(parentElement=>({parentElement,hidden:true,attrs:new Map(),getAttribute(key){return this.attrs.get(key)},set src(value){this.attrs.set('src',value)},removeAttribute(key){this.attrs.delete(key)}}));
  const context=vm.createContext({SC:{querySelectorAll:selector=>{assert.equal(selector,'.hsp');return images}}});
  vm.runInContext(paint[0]+'\nglobalThis.paint=paintScreen;',context);
  context.paint('blob:fixture');for(const image of images){assert.equal(image.hidden,false);assert.equal(image.getAttribute('src'),'blob:fixture')}
  context.paint(null);for(const image of images){assert.equal(image.hidden,true);assert.equal(image.getAttribute('src'),undefined)}
  assert.deepEqual(frames.map(frame=>frame.dataset.family),['iphone-island','iphone-duo','ipad-mini']);
 });
}
const selection={id:'synthetic-phone',owner:'synthetic-owner',connection:'usb'};
test('home preview refreshes visible idle devices but not hidden pages or active tasks',async()=>{
 const f=fixture();f.preview.update(selection,false);await flush();
 assert.equal(f.calls.length,1);assert.equal(f.calls[0].options.timeoutMs,16000);
 assert.equal(f.shown.at(-1),'blob:synthetic-1');
 f.tick(30000);f.preview.update(selection,false,{pauseLoading:true});await flush();assert.equal(f.calls.length,1);
 f.preview.update(selection,true);assert.equal(f.shown.at(-1),null);assert.equal(f.calls.length,1);
 f.preview.update(selection,false);await flush();assert.equal(f.calls.length,2);
 assert.equal(f.shown.at(-1),'blob:synthetic-2');assert.deepEqual(f.revoked,['blob:synthetic-1']);
 f.preview.clear();assert.equal(f.shown.at(-1),null);assert.equal(f.revoked.at(-1),'blob:synthetic-2');
});
test('home preview cancels previous device reads and never displays stale results',async()=>{
 const pending=[],calls=[];
 const f=fixture({request:(url,options)=>{calls.push({url,options});return new Promise(resolve=>pending.push(resolve));}});
 f.preview.update(selection,false);f.preview.update({...selection,id:'other-synthetic-phone'},false);
 assert.equal(calls[0].options.signal.aborted,true);
 pending[0](new Blob(['old']));await flush();assert.equal(f.shown.length,0);
 pending[1](new Blob(['new']));await flush();assert.equal(f.shown.at(-1),'blob:synthetic-1');
 f.preview.update(null,false);assert.equal(f.revoked.at(-1),'blob:synthetic-1');
});
test('home preview retries unavailable service only after refresh interval',async()=>{
 let calls=0;const f=fixture({request:async()=>{calls++;return null;}});
 f.preview.update(selection,false);await flush();f.preview.update(selection,false);await flush();assert.equal(calls,1);
 f.tick(30000);f.preview.update(selection,false);await flush();assert.equal(calls,2);assert.equal(f.shown.length,0);
});
test('home PNG reader rejects other MIME, oversized images and accepts unavailable response',async()=>{
 const f=fixture();assert.equal(await f.context.readPreview(new Response(null,{status:204})),null);
 assert.equal(await f.context.readPreview(new Response('html',{headers:{'content-type':'text/html'}})),null);
 assert.equal((await f.context.readPreview(new Response('png',{headers:{'content-type':'image/png'}}))).size,3);
 await assert.rejects(f.context.readPreview(new Response(new Uint8Array(300*1024+1),{headers:{'content-type':'image/png'}})));
});
