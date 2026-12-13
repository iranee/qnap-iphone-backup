const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname,'../webui/js/native-image.js'),'utf8').replace('export async function','async function').replaceAll('import.meta.url',JSON.stringify('https://native.test/static/js/native-image.js'));
function fixture({timers:fake=false}={}) {
  const workers=[],scheduled=new Map();let next=0;
  const timers={pending:()=>[...scheduled.values()].map(item=>item.delay),run(){for(const [id,item] of [...scheduled]){scheduled.delete(id);item.callback();}}};
  const clocks=fake?{setTimeout:(callback,delay)=>{scheduled.set(++next,{callback,delay});return next;},clearTimeout:id=>{scheduled.delete(id);}}:{setTimeout,clearTimeout};
  class Worker {
    constructor(url){this.url=url;this.terminated=false;workers.push(this);}
    postMessage(value){this.request=value;}
    terminate(){this.terminated=true;}
    respond(data){this.onmessage({data});}
  }
  const context=vm.createContext({Worker,URL,Blob,DOMException,...clocks});
  vm.runInContext(source,context);
  return {decode:context.decodeNativeImage,workers,timers};
}
const workerSource=fs.readFileSync(path.join(__dirname,'../webui/js/native-heic-worker.js'),'utf8');

test('HEIC limits apply to the fixed WASM context before parsing',async()=>{
  const factory=require('../webui/js/vendor/libheif-1.23.5/libheif-bundle.js');
  const heif=await factory(),context=heif.heif_context_alloc();
  const sandbox=vm.createContext({importScripts(){},self:{},DataView});
  vm.runInContext(workerSource,sandbox);
  try {
    sandbox.limitHeicContext(heif,context);
    const pointer=heif._heif_context_get_security_limits(context.$$.ptr),view=new DataView(heif.HEAPU8.buffer);
    assert.equal(view.getUint8(pointer),4);
    for(const [offset,value] of [[8,32_000_000n],[16,1024n],[40,128n*1024n**2n],[64,192n*1024n**2n]])assert.equal(view.getBigUint64(pointer+offset,true),value);
    assert.equal(view.getUint32(pointer+32,true),4*1024**2);
    assert.equal(view.getUint32(pointer+80,true),1024);
    assert.equal(view.getUint32(pointer+84,true),32);
    assert.equal(view.getUint32(pointer+96,true),0);
    assert.match(workerSource,/limitHeicContext\(heif,decoder\);\s*code = 'heic_parse_failed';\s*const parsed = heif\.heif_context_read_from_memory/);
    view.setUint8(pointer,3);assert.throws(()=>sandbox.limitHeicContext(heif,context),/Unsupported decoder ABI/);
    view.setUint8(pointer,4);
  } finally {heif.heif_context_free(context);}
});

const tick=()=>new Promise(resolve=>setImmediate(resolve));
const image=()=>new Blob(['input'],{type:'image/heic'});

test('HEIC worker is same-origin, lazy and terminated on completion',async()=>{
  const f=fixture(),plain=new Blob(['jpeg'],{type:'image/jpeg'});
  assert.equal(await f.decode(plain),plain);assert.equal(f.workers.length,0);
  const pending=f.decode(image(),{thumbnail:true});await tick();
  const worker=f.workers[0];assert.equal(worker.url.origin,'https://native.test');assert.equal(worker.url.pathname,'/static/js/native-heic-worker.js');assert.equal(worker.request.edge,320);
  const output=new Blob(['jpeg output'],{type:'image/jpeg'});worker.respond({ok:true,blob:output});
  assert.equal(await pending,output);assert.equal(worker.terminated,false);assert.equal(worker.onmessage,null);
  const full=f.decode(image());await tick();assert.equal(f.workers.length,2);f.workers[1].respond({ok:true,blob:output});await full;assert.equal(f.workers[1].terminated,true);assert.equal(worker.terminated,false);
});

test('small thumbnail decodes reuse one worker until it fails, is cancelled or goes idle',async()=>{
  const f=fixture({timers:true}),output=new Blob(['jpeg output'],{type:'image/jpeg'});
  for(let i=0;i<3;i++){const task=f.decode(image(),{thumbnail:true});await tick();assert.equal(f.workers.length,1);assert.equal(f.workers[0].request.edge,320);f.workers[0].respond({ok:true,blob:output});assert.equal(await task,output);}
  assert.equal(f.workers[0].terminated,false);assert.deepEqual(f.timers.pending(),[15000]);
  const failed=f.decode(image(),{thumbnail:true});await tick();assert.equal(f.workers.length,1);assert.deepEqual(f.timers.pending(),[18000]);f.workers[0].respond({ok:false,code:'heic_decode_failed'});await assert.rejects(failed,{code:'heic_decode_failed'});assert.equal(f.workers[0].terminated,true);
  const controller=new AbortController(),cancelled=f.decode(image(),{thumbnail:true,signal:controller.signal}),rejected=assert.rejects(cancelled,{name:'AbortError'});await tick();assert.equal(f.workers.length,2);controller.abort();await rejected;assert.equal(f.workers[1].terminated,true);
  const large=f.decode(new Blob([new Uint8Array(1024**2+1)],{type:'image/heic'}),{thumbnail:true});await tick();assert.equal(f.workers.length,3);f.workers[2].respond({ok:true,blob:output});await large;assert.equal(f.workers[2].terminated,true);
  const last=f.decode(image(),{thumbnail:true});await tick();assert.equal(f.workers.length,4);f.workers[3].respond({ok:true,blob:output});await last;assert.equal(f.workers[3].terminated,false);
  assert.deepEqual(f.timers.pending(),[15000]);f.timers.run();assert.equal(f.workers[3].terminated,true);assert.deepEqual(f.timers.pending(),[]);
  const again=f.decode(image(),{thumbnail:true});await tick();assert.equal(f.workers.length,5);f.workers[4].respond({ok:true,blob:output});await again;
});

test('HEIC worker starts the real decoder, keeps one instance and retries after a failed start',async()=>{
  const factory=require('../webui/js/vendor/libheif-1.23.5/libheif-bundle.js'),replies=[],self={postMessage:data=>replies.push(data)};let starts=0,broken=true;
  const sandbox=vm.createContext({self,Blob,DataView,Uint8Array,importScripts(){},libheif(){starts++;if(broken){broken=false;throw new Error('start failed');}return factory();}});
  vm.runInContext(workerSource,sandbox);
  const send=()=>self.onmessage({data:{blob:new Blob([new Uint8Array(16)],{type:'image/heic'}),edge:320}});
  await send();assert.equal(replies.length,1);assert.equal(replies[0].ok,false);assert.equal(replies[0].code,'heic_decoder_unavailable');
  // 解码器真正启动后，无效输入应走到解析这一步，而不是停在“解码器不可用”。
  await send();assert.equal(replies[1].code,'heic_parse_failed');
  await send();assert.equal(replies[2].code,'heic_parse_failed');
  assert.equal(replies.length,3);assert.equal(starts,2);
  assert.equal(workerSource.match(/libheif\(\)/g).length,1);
});

test('HEIC decoding is serialized and queued abort never starts a worker',async()=>{
  const f=fixture(),controller=new AbortController();
  const first=f.decode(image()),second=f.decode(image(),{signal:controller.signal});
  const rejected=assert.rejects(second,{name:'AbortError'});await tick();assert.equal(f.workers.length,1);controller.abort();
  f.workers[0].respond({ok:true,blob:new Blob(['jpg'],{type:'image/jpeg'})});await first;await rejected;assert.equal(f.workers.length,1);
  const third=f.decode(image());await tick();assert.equal(f.workers.length,2);assert.equal(f.workers[1].request.edge,2048);
  f.workers[1].respond({ok:false});await assert.rejects(third);assert.equal(f.workers[1].terminated,true);
});

test('HEIC failures preserve only known stage codes and release the worker',async()=>{
  const f=fixture();
  for(const code of ['heic_input_invalid','heic_decoder_unavailable','heic_parse_failed','heic_dimensions_limit','heic_decode_failed','heic_render_failed','untrusted worker text']){
    const pending=f.decode(image());await tick();const worker=f.workers.at(-1);worker.respond({ok:false,code});
    await assert.rejects(pending,error=>error.code===(code==='untrusted worker text'?'heic_decode_failed':code));assert.equal(worker.terminated,true);
  }
});

test('HEIC active cancellation and worker errors release native memory',async()=>{
  const f=fixture(),controller=new AbortController();
  const pending=f.decode(image(),{signal:controller.signal}),rejected=assert.rejects(pending,{name:'AbortError'});await tick();controller.abort();await rejected;assert.equal(f.workers[0].terminated,true);
  for(const action of ['onerror','onmessageerror']){
    const task=f.decode(image());await tick();const worker=f.workers.at(-1);worker[action]();await assert.rejects(task);assert.equal(worker.terminated,true);
  }
});

test('HEIC input and output limits reject invalid responses',async()=>{
  const f=fixture();
  await assert.rejects(f.decode(new Blob([],{type:'image/heic'})));
  await assert.rejects(f.decode(new Blob([new Uint8Array(32*1024**2+1)],{type:'image/heif'})));assert.equal(f.workers.length,0);
  for(const value of [{ok:false},{ok:true,blob:'text'},{ok:true,blob:new Blob(['html'],{type:'text/html'})},{ok:true,blob:new Blob([],{type:'image/jpeg'})}]){
    const task=f.decode(image());await tick();f.workers.at(-1).respond(value);await assert.rejects(task);assert.equal(f.workers.at(-1).terminated,true);
  }
});
