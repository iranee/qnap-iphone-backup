import test from 'node:test';
import assert from 'node:assert/strict';
import {createPreviewCache,previewCacheURL,capturePreview,shrinkPreview,paintPreview} from '../webui/js/preview-cache.js';
import {createWheelPager} from '../webui/js/content-scroll.js';

const origin='http://nas.test:18787';
const media='/api/backup-current/file?udid=test&file_id='+ 'a'.repeat(40)+'&revision='+ 'b'.repeat(64)+'&inline=1';
const jpeg=()=>new Blob(['synthetic-jpeg'],{type:'image/jpeg'});
const response=()=>new Response(jpeg(),{headers:{'Content-Type':'image/jpeg'}});
const flush=()=>new Promise(resolve=>setImmediate(resolve));

test('cache URLs stay on the exact media endpoints and never accept an arbitrary destination',()=>{
 assert.equal(new URL(previewCacheURL(media,origin)).searchParams.get('cache'),'1');
 for(const value of ['https://other.test'+media,'/api/status','//other.test'+media,media+'&cache=1',media+'#secret','http://user:pass@nas.test:18787'+media]) assert.throws(()=>previewCacheURL(value,origin));
});

test('cache miss stores a JPEG with CSRF then reuses memory and disk after reopening',async()=>{
 const calls=[];let saved=false;
 const cache=createPreviewCache({origin,token:()=> 'synthetic-token',fetch:async(url,options)=>{calls.push({url,options});if(options.method==='POST'){saved=true;return new Response(null,{status:204});}return saved?response():new Response(null,{status:204});}});
 assert.equal(await cache.read(media,'key'),null);
 await cache.save(media,'key',jpeg());
 assert.equal(calls[1].options.headers['X-IPhoneBackup-CSRF'],'synthetic-token');
 assert.equal(calls[1].options.credentials,'same-origin');assert.equal(calls[1].options.redirect,'error');
 assert.equal((await cache.read(media,'key')).type,'image/jpeg');assert.equal(calls.length,2);
 cache.clear();assert.equal((await cache.read(media,'key')).type,'image/jpeg');assert.equal(calls.length,3);
});

test('revision or live metadata changes cannot reuse a different thumbnail memory key',async()=>{
 let reads=0;const cache=createPreviewCache({origin,token:()=>null,fetch:async()=>{reads++;return new Response(null,{status:204});}});
 await cache.save(media,'revision-one',jpeg());assert.ok(await cache.read(media,'revision-one'));
 assert.equal(await cache.read(media,'revision-two'),null);assert.equal(reads,1);
});

test('thumbnail memory cache evicts least recently used entries within its count and byte limits',async()=>{
 const misses=[];const cache=createPreviewCache({origin,maxEntries:2,maxBytes:40,token:()=>null,fetch:async url=>{misses.push(url);return new Response(null,{status:204});}});
 await cache.save(media,'one',jpeg());await cache.save(media,'two',jpeg());await cache.read(media,'one');await cache.save(media,'three',jpeg());
 assert.ok(await cache.read(media,'one'));assert.ok(await cache.read(media,'three'));assert.equal(await cache.read(media,'two'),null);assert.equal(misses.length,1);
 await cache.save(media,'oversize',new Blob(['x'.repeat(41)],{type:'image/jpeg'}));assert.equal(await cache.read(media,'oversize'),null);
});

for(const status of [401,403,409,423,429]) test(`cache read propagates source/security rejection ${status}`,async()=>{
 const cache=createPreviewCache({origin,fetch:async()=>new Response('{}',{status})});
 await assert.rejects(cache.read(media,'key'),error=>error.status===status);
});

test('unavailable or full disk does not block original previews or in-memory reuse',async()=>{
 let calls=0;const cache=createPreviewCache({origin,token:()=> 'token',fetch:async()=>{calls++;return new Response(null,{status:507});}});
 assert.equal(await cache.read(media,'one'),null);assert.equal(await cache.read(media,'two'),null);assert.equal(calls,1);
 await cache.save(media,'one',jpeg());assert.ok(await cache.read(media,'one'));assert.equal(calls,1);
});

test('cache rejects non-JPEG, empty and oversized bodies without keeping unbounded data',async()=>{
 for(const reply of [()=>new Response('bad',{headers:{'Content-Type':'text/html'}}),()=>new Response('',{headers:{'Content-Type':'image/jpeg'}}),()=>new Response(new Uint8Array(256*1024+1),{headers:{'Content-Type':'image/jpeg'}})]){
  const cache=createPreviewCache({origin,fetch:async()=>reply()});assert.equal(await cache.read(media,'key'),null);
 }
 let writes=0;const cache=createPreviewCache({origin,token:()=> 'token',fetch:async()=>{writes++;return response();}});
 for(const blob of [new Blob(),new Blob(['x'],{type:'image/png'}),new Blob([new Uint8Array(256*1024+1)],{type:'image/jpeg'})])await cache.save(media,'key',blob);
 assert.equal(writes,0);
});

test('cancelled cache requests never populate memory or send writes',async()=>{
 const controller=new AbortController();controller.abort();let calls=0;
 const cache=createPreviewCache({origin,fetch:async()=>{calls++;return response();}});
 await assert.rejects(cache.read(media,'key',controller.signal),{name:'AbortError'});
 await cache.save(media,'key',jpeg(),controller.signal);assert.equal(calls,0);
});

test('thumbnail conversion bounds portrait and landscape dimensions and closes decoded bitmaps',async()=>{
 const oldDocument=globalThis.document,oldBitmap=globalThis.createImageBitmap;let closed=0;const canvases=[];
 try{
  globalThis.document={createElement:()=>{const canvas={getContext:()=>({drawImage(){}}),toBlob:fn=>fn(jpeg())};canvases.push(canvas);return canvas;}};
  globalThis.createImageBitmap=async()=>({width:4000,height:2000,close(){closed++;}});
  await shrinkPreview(jpeg());assert.equal(canvases[0].width,320);assert.equal(canvases[0].height,160);assert.equal(closed,1);
  await capturePreview({videoWidth:1080,videoHeight:1920});assert.equal(canvases[1].width,180);assert.equal(canvases[1].height,320);
  const target={getContext:()=>({drawImage(){}})};await paintPreview(target,jpeg());assert.equal(closed,2);
 }finally{globalThis.document=oldDocument;globalThis.createImageBitmap=oldBitmap;}
});

test('late cached frame decoding cannot repaint an invalidated canvas',async()=>{
 const oldBitmap=globalThis.createImageBitmap;let resolve,valid=true,closed=0,drawn=0;
 try{
  globalThis.createImageBitmap=()=>new Promise(done=>{resolve=done;});
  const target={width:0,height:0,getContext:()=>({drawImage(){drawn++;}})};
  const pending=paintPreview(target,jpeg(),()=>valid);valid=false;
  resolve({width:320,height:180,close(){closed++;}});await pending;
  assert.equal(target.width,0);assert.equal(target.height,0);assert.equal(drawn,0);assert.equal(closed,1);
 }finally{globalThis.createImageBitmap=oldBitmap;}
});

test('live thumbnail requests bind the listed source metadata to both reads and writes',async()=>{
 const calls=[],metadata={revision:'a'.repeat(64),size:123,modified:'2026-11-30T01:02:03Z'};
 const live='/api/devices/test/live-files/thumbnail?category=photos&path=DCIM/test.jpg&photo=1';
 const key=live+'\n'+JSON.stringify(metadata);
 const cache=createPreviewCache({origin,token:()=> 'token',fetch:async(url,options)=>{calls.push(options);return new Response(null,{status:204});}});
 await cache.read(live,key);await cache.save(live,key,jpeg());
 assert.equal(calls.length,2);for(const call of calls)assert.deepEqual(JSON.parse(call.headers['X-IPhoneBackup-Preview-Source']),metadata);
});

function wheelFixture(){
 let listener,valid=true,allowed=true;const moves=[],viewport={scrollTop:0,scrollHeight:1000,clientHeight:400,addEventListener(type,fn,options){assert.equal(options.passive,false);listener=fn;},removeEventListener(type,fn){assert.equal(fn,listener);listener=null;}};
 const pager=createWheelPager(viewport,{valid:()=>valid,canMove:()=>allowed,move:async direction=>{moves.push(direction);return true;}});
 const wheel=(deltaY,extra={})=>{const event={deltaY,deltaX:0,deltaMode:0,target:{closest:()=>false},preventDefault(){this.prevented=true;},...extra};listener?.(event);return event;};
 return {viewport,pager,moves,wheel,setValid:value=>{valid=value;},setAllowed:value=>{allowed=value;}};
}

test('wheel scrolls within a page, moves forward at bottom and starts the new page at top',async()=>{
 const f=wheelFixture();f.viewport.scrollTop=200;assert.equal(f.wheel(120).prevented,undefined);await flush();assert.equal(f.moves.length,0);
 f.viewport.scrollTop=600;assert.equal(f.wheel(120).prevented,true);await flush();assert.deepEqual(f.moves,[1]);assert.equal(f.viewport.scrollTop,1);
 f.viewport.scrollTop=600;f.wheel(120);await flush();assert.equal(f.moves.length,1);f.pager.destroy();
});

test('wheel moves back at top and positions the previous page near its bottom',async()=>{
 const f=wheelFixture();assert.equal(f.wheel(-120).prevented,true);await flush();assert.deepEqual(f.moves,[-1]);assert.equal(f.viewport.scrollTop,599);f.pager.destroy();
});

test('wheel never turns on zoom, horizontal input, video controls, busy/closed view or terminal page',async()=>{
 for(const extra of [{ctrlKey:true},{metaKey:true},{deltaX:200},{target:{closest:()=>true}}]){const f=wheelFixture();f.wheel(-120,extra);await flush();assert.equal(f.moves.length,0);f.pager.destroy();}
 for(const state of ['valid','allowed']){const f=wheelFixture();(state==='valid'?f.setValid:f.setAllowed)(false);f.wheel(-120);await flush();assert.equal(f.moves.length,0);f.pager.destroy();}
 const f=wheelFixture();f.pager.destroy();f.wheel(-120);await flush();assert.equal(f.moves.length,0);
});
