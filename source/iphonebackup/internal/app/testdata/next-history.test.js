import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {createNativeAPI,nativeCurrentFileURL,nativeHistoryFileURL,validateNativeHistoryMediaURL} from '../webui/js/native-api.js';
import {escapeHTML as esc,bytes,date} from '../webui/js/ui.js';
import {t} from '../webui/js/i18n.js';

globalThis.window={location:{origin:'http://fixture.invalid'},addEventListener(){},removeEventListener(){}};
globalThis.location=window.location;
const forbiddenFetch=async()=>{throw new Error('Real network is forbidden: offline synthetic history tests only');};
globalThis.fetch=forbiddenFetch;
const {installHistory,HISTORY_MESSAGES}=await import('../webui/js/history.js');
const UDID='a'.repeat(40),POINT='b'.repeat(32),STORE='c'.repeat(32),FILE='d'.repeat(40),REV='e'.repeat(64),EXPORT='f'.repeat(32),JOB='bkp-'+'1'.repeat(32),OP='op-'+'2'.repeat(32);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const until=async predicate=>{for(let i=0;i<200&&!predicate();i++)await new Promise(resolve=>setTimeout(resolve,10));assert.ok(predicate(),'bounded async condition completed');};
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {resolve,reject,promise};};
const point=extra=>({id:POINT,udid:UDID,store_id:STORE,revision:7,can_delete:true,in_use:false,pinned:false,baseline:false,can_pin:true,can_check:true,can_export:true,completion_unknown:false,bytes_known:true,bytes:1024,state:'normal',encryption:'unencrypted',completed_at:'2026-12-01T09:00:00Z',committed_at:'2026-12-01T09:01:00Z',...extra});
const operation=extra=>({operation_id:OP,udid:UDID,kind:'unpack',state:'running',started_at:'2026-12-01T09:00:00Z',completed_at:null,error_code:'',...extra});
const exportSession=extra=>({id:EXPORT,point_id:POINT,udid:UDID,state:'ready',can_download:true,supports_resume:false,expires_at:new Date(Date.now()+300000).toISOString(),filename:'backup.zip',bytes_known:true,bytes_sent:0,logical_bytes:1024,download_url:'https://evil.invalid/not-used',...extra});
const filePage=(current=false,extra={})=>({udid:UDID,point_id:current?'':POINT,store_id:current?'':STORE,revision:REV,category:'photos',q:'',offset:0,total:1,next_offset:0,categories:Object.keys({all:0,photos:0,videos:0,audio:0,documents:0,databases:0,'app-data':0,other:0}).map(id=>({id,count:['all','photos'].includes(id)?1:0})),entries:[{file_id:FILE,domain:'CameraRollDomain',relative_path:'Media/DCIM/photo.jpg',flags:1,category:'photos',download_url:'https://evil.invalid/download',preview_url:'https://evil.invalid/preview'}],...extra});
const albumLoading=(current=true,extra={})=>({state:'loading',udid:UDID,point_id:current?'':POINT,store_id:current?'':STORE,revision:REV,category:'photos',q:'',scope:'album',offset:0,scanned:512,...extra});
const albumPage=(extra={})=>filePage(true,{state:'ready',scope:'album',total_known:true,has_more:false,next_cursor:'',categories:[],...extra});
const decode=text=>text.replace(/&(?:amp|lt|gt|quot|#39);/g,key=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[key]));

// A small synthetic DOM, not a real browser, phone or NAS. It preserves event,
// detach/reconnect, focus and observer semantics needed by the production module.
function dom(){
  let document,scheduled=false;const observers=new Set();
  // Synthetic raster operations deliberately encode by pixel dimensions, not input file size.
  // Hooks may delay bitmap decoding or PNG delivery without involving a browser/network.
  const raster={width:1920,height:1080,decode:null,encode:null,decodes:[],bitmaps:[],canvases:[],draws:[],encodes:[]};
  raster.createImageBitmap=async blob=>{
    const call={blob,index:raster.decodes.length};raster.decodes.push(call);
    const dimensions=raster.decode?await raster.decode(call):{width:raster.width,height:raster.height};
    const bitmap={...dimensions,closeCalls:0,close(){this.closeCalls++;}};
    call.bitmap=bitmap;raster.bitmaps.push(bitmap);return bitmap;
  };
  const notify=()=>{if(scheduled)return;scheduled=true;queueMicrotask(()=>{scheduled=false;for(const observer of [...observers])observer.callback();});};
  class Element{
    constructor(tag='div'){this.tagName=tag.toUpperCase();this.attrs={};this.children=[];this.parentElement=null;this.value='';this.checked=false;this.hidden=false;this.disabled=false;this._text='';this._html='';this.listeners=new Map();this.width=0;this.height=0;this.style={};this.scrollTop=0;this.clientWidth=this.offsetWidth=400;this.clientHeight=this.offsetHeight=300;
      if(this.tagName==='CANVAS')raster.canvases.push(this);
      const classes=new Set();this.classList={add:(...items)=>{let dirty=false;for(const x of items)if(!classes.has(x)){classes.add(x);dirty=true;}if(dirty)notify();},remove:(...items)=>{let dirty=false;for(const x of items)dirty=classes.delete(x)||dirty;if(dirty)notify();},contains:x=>classes.has(x),toggle:x=>{if(classes.has(x)){classes.delete(x);notify();return false;}classes.add(x);notify();return true;}};
    }
    get isConnected(){return this===document||!!this.parentElement?.isConnected;}
    get className(){return this.attrs.class||'';}set className(value){this.attrs.class=value;this.classList.add(...value.split(/\s+/));}
    get textContent(){return this._text+this.children.map(x=>x.textContent).join('');}set textContent(value){this.replaceChildren();this._text=String(value);}
    get innerHTML(){return this._html;}set innerHTML(value){this.replaceChildren();this._html=String(value);parse(this._html,this);}
    setAttribute(key,value){this.attrs[key]=String(value);if(key==='class')this.classList.add(...String(value).split(/\s+/));if(['value','hidden','disabled','checked'].includes(key))this[key]=key==='value'?String(value):true;}
    getAttribute(key){return this.attrs[key]??null;}hasAttribute(key){return this.attrs[key]!==undefined;}removeAttribute(key){delete this.attrs[key];}
    // Thumbnail tests can disable automatic decoding on one image and deliver saved callbacks explicitly.
    get src(){return this.attrs.src||'';}set src(value){this.attrs.src=String(value);if(this.tagName==='IMG'&&value&&this.autoImageLoad!==false){const src=this.src;queueMicrotask(()=>{if(this.src===src)this.onload?.({target:this});});}}
    getBoundingClientRect(){return {left:0,top:0,width:this.clientWidth,height:this.clientHeight};}
    append(...nodes){for(const node of nodes){node.parentElement=this;this.children.push(node);}notify();}
    replaceChildren(...nodes){for(const node of this.children)node.parentElement=null;this.children=[];this._text='';this._html='';this.append(...nodes);}
    remove(){if(!this.parentElement)return;const parent=this.parentElement;parent.children=parent.children.filter(x=>x!==this);this.parentElement=null;notify();}
    focus(){document.activeElement=this;}blur(){if(document.activeElement===this)document.activeElement=null;}
    addEventListener(type,fn){if(!this.listeners.has(type))this.listeners.set(type,new Set());this.listeners.get(type).add(fn);}removeEventListener(type,fn){this.listeners.get(type)?.delete(fn);}
    dispatchEvent(event){event.target ||=this;event.preventDefault ||=()=>{event.defaultPrevented=true;};event.stopImmediatePropagation ||=()=>{event.stopped=true;};for(let node=this;node;node=event.bubbles?node.parentElement:null){for(const fn of [...node.listeners.get(event.type)||[]]){fn(event);if(event.stopped)return !event.defaultPrevented;}}return !event.defaultPrevented;}
    matches(selector){let rejected=false;selector=selector.replace(/:not\(([^)]+)\)/g,(_,inner)=>{if(this.matches(inner))rejected=true;return '';});if(rejected)return false;const tag=selector.match(/^[a-z][\w-]*/i)?.[0];if(tag&&this.tagName!==tag.toUpperCase())return false;for(const [,name] of selector.matchAll(/\.([\w-]+)/g))if(!this.classList.contains(name))return false;
      for(const [,name,double,single,bare] of selector.matchAll(/\[([\w-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]+)))?\]/g)){const actual=this.getAttribute(name),expected=double??single??bare;if(actual===null||expected!==undefined&&actual!==expected)return false;}return true;}
    closest(selector){for(let node=this;node;node=node.parentElement)if(node.matches(selector))return node;return null;}
    querySelectorAll(selector){const nodes=[];const visit=parent=>{for(const node of parent.children){nodes.push(node);visit(node);}};visit(this);return nodes.filter(node=>selector.split(',').some(part=>node.matches(part.trim())));}
    querySelector(selector){return this.querySelectorAll(selector)[0]||null;}
    pause(){this.paused=true;}play(){this.paused=false;return Promise.resolve();}load(){this.loaded=true;if(this.tagName==='VIDEO'&&this.src)queueMicrotask(()=>{this.videoWidth=1920;this.videoHeight=1080;this.readyState=2;this.duration=2;this.onloadedmetadata?.();this.onloadeddata?.();});}
    getContext(){return {drawImage:(image,...args)=>{this.drawn=true;raster.draws.push({canvas:this,image,args,width:this.width,height:this.height,closeCalls:image.closeCalls});}};}
    toBlob(callback,type='image/png'){
      const call={canvas:this,width:this.width,height:this.height,type,index:raster.encodes.length};raster.encodes.push(call);
      const output=raster.encode?raster.encode(call):new Blob([new Uint8Array(Math.max(1,Math.ceil(call.width*call.height/2)))],{type});
      Promise.resolve(output).then(blob=>{call.output=blob;call.size=blob?.size??null;callback(blob);});
    }
  }
  function parse(html,parent){const stack=[parent],voidTags=new Set(['input','img','br','hr']);for(const match of html.matchAll(/<\/[\w-]+\s*>|<[\w-]+\b[^>]*>|[^<]+/g)){const token=match[0];if(token.startsWith('</')){stack.pop();continue;}if(!token.startsWith('<')){stack.at(-1)._text+=decode(token);continue;}const tag=token.match(/^<([\w-]+)/)[1],node=new Element(tag);for(const [,key,double,single,bare] of token.slice(tag.length+1,-1).matchAll(/([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g))node.setAttribute(key,decode(double??single??bare??''));stack.at(-1).append(node);if(tag==='option'&&(!node.parentElement.value||node.attrs.selected!==undefined))node.parentElement.value=node.value;if(!voidTags.has(tag))stack.push(node);}}
  document=new Element('document');document.body=new Element('body');document.append(document.body);document.createElement=tag=>new Element(tag);document.hidden=false;
  class MutationObserver{constructor(callback){this.callback=callback;}observe(){observers.add(this);}disconnect(){observers.delete(this);}}
  return {document,Element,MutationObserver,raster};
}
function fixture({get,send,current=false,pinned=false,actions={}}={}){
  const {document,Element,MutationObserver,raster}=dom();globalThis.document=document;globalThis.MutationObserver=MutationObserver;globalThis.IntersectionObserver=undefined;globalThis.fetch=forbiddenFetch;globalThis.createImageBitmap=raster.createImageBitmap;
  const SC=new Element();document.body.append(SC);const gets=[],posts=[],effects=[];
  const backup={id:current?'latest:'+UDID:POINT,deviceId:UDID,deviceName:'Phone <&>',canDelete:true,size:1024,encrypted:false,createdAt:'2026-12-01T09:00:00Z',native:{source:current?{kind:'current'}:{kind:'point',store_id:STORE}}};
  const S={user:{id:'alice'},dev:UDID,st:[],devices:[{id:UDID,name:'Phone <&>',native:{backup_index:{source_key:'source-a',revision:'hint-a'}}}],backups:[backup]};
  let checkState='passed',exportState='ready',p=point({pinned});
  const api=async(route,options={})=>{gets.push({route,options});if(get)return get(route,options);if(route.endsWith('/settings'))return {storage:{nativePath:'/NAS/device'}};if(route.endsWith('/history-policy-status'))return {current_source:{kind:'current',available:true,can_delete:true}};if(route.includes('/operations/'))return operation({state:'succeeded',completed_at:'2026-12-01T09:01:00Z'});if(route.includes('/files?')){const u=new URL(route,'http://fixture.invalid');return filePage(current,{category:u.searchParams.get('category'),q:u.searchParams.get('q'),offset:+u.searchParams.get('offset')});}if(route.includes('/exports/'))return exportSession({state:exportState,can_download:exportState==='ready'});if(route.endsWith('/check'))return {id:JOB,saved:true,result:{kind:'manifest',state:checkState}};return structuredClone(p);};
  const mutate=async(route,body,method='POST',options={})=>{posts.push({route,body:structuredClone(body),method,options});if(send)return send(route,body,method,options);if(route.endsWith('/pin-preview'))return {token:'3'.repeat(32),revision:p.revision,affected_count:1,points:[{id:'4'.repeat(32),completed_at:'2026-12-01T10:00:00Z'}]};if(route.endsWith('/pin')){p.pinned=body.pinned;p.revision++;return {ok:true};}if(route.endsWith('/check')){checkState=body.action==='start'?'running':'unavailable';return {id:JOB};}if(route.endsWith('/exports'))return exportSession();if(route.includes('/exports/')){exportState='cancelled';return exportSession({state:'cancelled',can_download:false});}if(route.endsWith('/current-delete'))return {message_code:'api.backup_deleted'};if(route.endsWith('/unpack'))return operation();return {ok:true};};
  const ctx={S,P:{},A:{...actions},OPEN:{},SC,t,ic:()=>'',getIdentityVersion:()=>S.identityGeneration,T:(key,...args)=>esc(t(key,...args)),esc,enc:encodeURIComponent,api,mutate,bytes,date,getLocale:()=> 'en',draw:()=>effects.push(['draw']),onHistoryChanged:async()=>effects.push(['changed']),onHistoryDeleted:async id=>effects.push(['deleted',id]),fail:error=>effects.push(['fail',error]),toast:message=>effects.push(['toast',message]),go:(n,arg)=>effects.push(['go',n,arg]),sheet:html=>{const s=new Element();s.className='shw';s.innerHTML='<div class="bk"></div><div class="shp">'+html+'</div>';SC.append(s);return s;},shut:s=>{s.classList.add('off');s.remove();}};
  const service=installHistory(ctx);
  const app={ctx,S,SC,gets,posts,effects,document,raster,backup,service,get:key=>SC.querySelector(`[data-h="${key}"]`),
    choose:mode=>{const button=app.get('category').querySelector(`[data-mode="${mode}"]`);assert.ok(button,mode+' category button exists');return button.onclick();},
    review:value=>{app.get('confirm').value=value??backup.deviceName;app.get('review').checked=true;app.get('confirm').oninput();},
    openDelete:async()=>{await ctx.A.deleteHistory(POINT);await tick();return app;},
    page:async(name,arg=backup.id)=>{S.st=[{n:name,arg}];const [title,html,opts]=ctx.P[name](arg),element=new Element();element.className='pg';element.innerHTML='<div class="bd">'+html+'</div>';SC.append(element);opts.wire(element);await tick();app.element=element;app.title=title;return app;},
    close:()=>service.destroy()};return app;
}

const visible=(app,hidden)=>{app.document.hidden=hidden;app.document.dispatchEvent({type:'visibilitychange'});};
const key=(app,value,extra={})=>{const event={type:'keydown',key:value,...extra};app.document.dispatchEvent(event);return event;};
const viewer=app=>app.SC.querySelector('.vw');
const control=(app,name)=>viewer(app)?.querySelector(`[data-v="${name}"]`);
const pictures=(n=3)=>Array.from({length:n},(_,i)=>({...filePage().entries[0],file_id:(13+i).toString(16).padStart(40,'0'),relative_path:`Media/DCIM/photo-${i}.jpg`}));
const jpeg=()=>new Response(new Uint8Array([1,2,3]),{headers:{'content-type':'image/jpeg'}});
const MiB=1024**2,THUMB_LIMIT=128*1024;
const png=size=>new Blob([new Uint8Array(size)],{type:'image/png'});
function assertRasterReleased(raster){
  assert.ok(raster.bitmaps.every(bitmap=>bitmap.closeCalls===1),'every decoded bitmap closes exactly once');
  assert.ok(raster.canvases.every(canvas=>canvas.width===0&&canvas.height===0),'temporary canvases release their backing dimensions');
}
function urls(test){
  const create=URL.createObjectURL,revoke=URL.revokeObjectURL,live=new Map(),released=[],created=[];let peak=0;
  URL.createObjectURL=blob=>{const url=create(blob);created.push({url,blob,size:blob.size,type:blob.type});live.set(url,blob.size);peak=Math.max(peak,[...live.values()].reduce((a,b)=>a+b,0));return url;};
  URL.revokeObjectURL=url=>{released.push(url);live.delete(url);revoke(url);};
  test.after(()=>{for(const url of live.keys())revoke(url);URL.createObjectURL=create;URL.revokeObjectURL=revoke;});
  return {live,released,created,get peak(){return peak;}};
}
function intersections(app,auto=true){
  const watchers=[];
  globalThis.IntersectionObserver=class{
    constructor(callback){this.callback=callback;this.nodes=[];watchers.push(this);}
    observe(node){this.nodes.push(node);if(auto)this.fire(true,[node]);}
    disconnect(){this.disconnected=true;}
    fire(isIntersecting,nodes=this.nodes){this.callback(nodes.map(target=>({target,isIntersecting})));}
  };
  visible(app,false);return {watchers,get current(){return watchers.at(-1);}};
}

// Every fixture is disposed explicitly, so real timers/readers cannot leak into later tests.
for(const action of ['deleteHistory','deleteCurrent','unpackBackup'])test(action+' keeps risk/name review in the scroll body and cancel, refresh, primary in DOM order',async test=>{
  const path='/NAS/'+('long folder <&> /'.repeat(16)),app=fixture({current:action!=='deleteHistory',get:route=>{
    if(route.endsWith('/settings'))return {storage:{nativePath:path}};
    if(route.endsWith('/history-policy-status'))return {current_source:{kind:'current',available:true,can_delete:true}};
    return point();
  }});test.after(app.close);
  await app.ctx.A[action](action==='unpackBackup'?UDID:app.backup.id);
  const modal=app.SC.querySelector('.nh-modal'),body=modal.querySelector('.nh-scroll'),footer=modal.querySelector('.nh-footer');
  assert.deepEqual(modal.children.map(node=>node.className),['nh-head','nh-scroll','nh-footer']);
  assert.deepEqual(footer.children.map(node=>node.getAttribute('data-h')),['close','refresh','submit']);
  for(const key of ['target','confirm','review','status','error'])assert.equal(app.get(key).closest('.nh-scroll'),body);
  assert.equal(app.get('submit').hasAttribute('data-primary'),true);
  assert.equal(app.get('submit').hasAttribute('data-danger'),action!=='unpackBackup');
  assert.equal(app.get('submit').disabled,true);assert.equal(app.posts.length,0);
  assert.ok(body.textContent.includes('Phone <&>'));assert.ok(body.textContent.includes(t('输入设备名称确认')));
  if(action==='deleteHistory'){assert.match(body.textContent,/无法撤销/);assert.match(body.textContent,/最后一份/);}
  else assert.equal(app.get('target').querySelector('code').textContent,path,'the full path is escaped, not truncated');
  if(action==='unpackBackup')for(const warning of ['不会下载到当前浏览器','不会写入手机','不解密或校验备份','额外磁盘空间','已有解包目录不会覆盖','备份策略保持不变','已核对 NAS 目标目录和磁盘空间'])assert.ok(body.textContent.includes(warning),warning);
  app.get('confirm').value=app.backup.deviceName;app.get('confirm').oninput();assert.equal(app.get('submit').disabled,true);
  app.review();assert.equal(app.get('submit').disabled,false);app.get('close').onclick();assert.equal(app.posts.length,0);
});
test('history modal CSS bounds only the middle scroll region and uses compact wrapping controls',async()=>{
  // Static contracts, not browser-rendered measurements.
  const css=await readFile(new URL('../webui/css/history.css',import.meta.url),'utf8');
  assert.match(css,/\.nh-modal \{ flex: 0 1 auto; height: auto; max-height: inherit; overflow: hidden; \}/);
  assert.match(css,/\.nh-head \{\s*flex: none;\s*padding: 14px 20px 12px;/);
  assert.match(css,/\.nh-modal \.nh-head h3 \{ font-size: 19px; margin: 0; text-align: left;/);
  assert.match(css,/\.nh-scroll \{[^}]*min-height: 0;[^}]*overflow: auto;[^}]*padding: 12px 20px;/);
  assert.match(css,/\.nh-footer \{\s*flex: none;/);
  assert.match(css,/\.nh-modal \.nh-footer \{[^}]*display: flex;[^}]*flex-wrap: wrap;/);
  assert.match(css,/\.nh-modal \.nh-footer \.nh-button \{[^}]*min-height: 44px;[^}]*white-space: normal;/);
  assert.match(css,/\.nh-modal \.nh-footer \.nh-button:last-child \{ margin-left: auto;/);
  assert.match(css,/\.nh-target p \{ margin: 4px 0;/);
  assert.match(css,/\.nh-target code \{[^}]*white-space: normal; overflow-wrap: anywhere;/);
  assert.match(css,/\.nh-field \{[^}]*margin: 12px 0;/);
  assert.match(css,/\.nh-consent \{[^}]*margin: 12px 0 0;/);
  assert.doesNotMatch(css,/\.nh-modal \.nh-footer \.nh-button \{ flex: 1;/);
});
test('registers only history actions/pages, leaves restore and encryption handlers untouched',()=>{const restore=()=>{},encryption=()=>{},app=fixture({actions:{restore,encrypt:encryption}});assert.equal(app.ctx.A.restore,restore);assert.equal(app.ctx.A.encrypt,encryption);assert.deepEqual(Object.keys(app.ctx.P).sort(),['archiveFiles','archiveManage']);assert.equal(app.ctx.A.rawIndex,undefined);assert.equal(app.ctx.OPEN.rawIndex,undefined);assert.equal(HISTORY_MESSAGES['在 NAS 上解包'],'Unpack on NAS');app.close();});
test('history deletion reads precise identity before displaying risk and never writes on open',async()=>{const app=await fixture().openDelete();assert.equal(app.posts.length,0);assert.equal(app.gets[0].route,`devices/${UDID}/history-points/${POINT}`);assert.ok(app.get('target').textContent.includes('Phone <&>'));assert.ok(app.get('target').textContent.includes(date(point().completed_at)));assert.ok(!app.get('target').textContent.includes(STORE));assert.ok(!app.get('target').textContent.includes(POINT));assert.ok(app.SC.textContent.includes('无法撤销'));assert.ok(app.SC.textContent.includes('最后一份'));assert.equal(app.get('submit').disabled,true);assert.equal(app.SC.querySelector('script'),null);app.close();});
test('history deletion requires device name plus independent risk review, then reGET and exact point DELETE body',async()=>{const app=await fixture().openDelete();app.get('confirm').value=app.backup.deviceName;await app.get('submit').onclick();assert.equal(app.posts.length,0);app.review();await app.get('submit').onclick();assert.deepEqual(app.posts.map(x=>({route:x.route,method:x.method,body:x.body})),[{route:`devices/${UDID}/history-points/${POINT}`,method:'DELETE',body:{revision:7,confirm:POINT}}]);assert.equal(app.gets.length,2);assert.ok(app.effects.some(x=>x[0]==='deleted'));assert.ok(app.effects.some(x=>x[0]==='changed'));app.close();});
for(const extra of [{store_id:'5'.repeat(32)},{udid:'wrong'},{id:'6'.repeat(32)},{revision:-1}])test('invalid initial point identity never shows actionable deletion '+JSON.stringify(extra),async()=>{const app=await fixture({get:()=>point(extra)}).openDelete();assert.equal(app.get('submit'),null);assert.equal(app.posts.length,0);assert.equal(app.effects[0][0],'fail');app.close();});
for(const extra of [{can_delete:false},{pinned:true},{in_use:true}])test('blocked history deletion cannot be forged '+JSON.stringify(extra),async()=>{const app=await fixture({get:()=>point(extra)}).openDelete();app.review();await app.get('submit').onclick();assert.equal(app.posts.length,0);assert.equal(app.get('submit').disabled,true);app.close();});
test('a baseline record is deletable; the next-backup consequence is stated only while versions are kept',async()=>{
  for(const [policy,warned] of [['latest',false],['history',true]]){
    const app=fixture({get:()=>point({baseline:true})});app.backup.backupPolicy=policy;await app.openDelete();
    assert.equal(app.SC.textContent.includes(t('删除后，下一次备份可能需要重新完整传输。')),warned,policy);
    app.review();await app.get('submit').onclick();
    assert.deepEqual(app.posts.map(x=>[x.method,x.body]),[['DELETE',{revision:7,confirm:POINT}]],policy);app.close();
  }
});
const TWIN='9'.repeat(32);
function twins(options={}){
  const app=fixture(options),twin={...app.backup,id:TWIN,createdAt:'2026-12-01T09:00:41Z',native:{source:{kind:'point',store_id:STORE}}};
  app.S.backups.push(twin,{...app.backup,id:'8'.repeat(32),createdAt:'2026-11-20T09:00:00Z',native:{source:{kind:'point',store_id:STORE}}});
  app.ctx.sameBackup=b=>app.S.backups.filter(x=>x.createdAt.slice(0,16)===b.createdAt.slice(0,16));
  return app;
}
const pointAt=(route,extra={})=>point({id:route.split('/').at(-1),...extra});
test('records of one backup are deleted together after one confirmation that states the count',async()=>{
  const app=await twins({get:route=>pointAt(route,{usage_known:true,exclusive_bytes:5})}).openDelete();
  assert.deepEqual(app.gets.map(x=>x.route.split('/').at(-1)).sort(),[POINT,TWIN].sort());assert.equal(app.posts.length,0);
  assert.ok(app.SC.textContent.includes(t('这个版本在 NAS 上存有 {0} 条记录，会一起删除。',2)));
  assert.ok(!app.get('target').textContent.includes(t('删除后可释放')),'a per-record figure is not shown for several records');
  assert.ok(!app.SC.textContent.includes('最后一份'),'another version remains');
  app.review();await app.get('submit').onclick();
  assert.deepEqual(app.posts.map(x=>[x.method,x.route.split('/').at(-1),x.body.confirm]),[['DELETE',POINT,POINT],['DELETE',TWIN,TWIN]]);
  assert.ok(app.effects.some(x=>x[0]==='toast'));assert.ok(app.effects.some(x=>x[0]==='deleted'&&x[1]===POINT));app.close();
});
test('a pinned record of the same backup blocks the whole version',async()=>{
  const app=await twins({get:route=>pointAt(route,{pinned:route.endsWith(TWIN)})}).openDelete();
  app.review();await app.get('submit').onclick();
  assert.equal(app.get('submit').disabled,true);assert.equal(app.posts.length,0);app.close();
});
test('a version that is only partly deleted is reported and the list is refreshed',async()=>{
  const app=await twins({get:route=>pointAt(route),send:route=>{if(route.endsWith(TWIN))throw new Error('offline');return {ok:true};}}).openDelete();
  app.review();await app.get('submit').onclick();
  assert.equal(app.posts.length,2);assert.equal(app.effects.some(x=>x[0]==='toast'),false);
  assert.equal(app.effects.find(x=>x[0]==='fail')[1].message,t('这个版本没有删完，NAS 上还留着一部分。请在列表里再删一次。'));
  assert.ok(app.effects.some(x=>x[0]==='changed'));assert.equal(app.SC.querySelector('.nh-modal'),null);app.close();
});
test('changed revision requires a fresh independent confirmation',async()=>{let reads=0;const app=await fixture({get:()=>point({revision:++reads===1?7:8})}).openDelete();app.review();await app.get('submit').onclick();assert.equal(app.posts.length,0);assert.equal(app.get('review').checked,false);assert.equal(app.gets.length,2);assert.equal(app.get('confirm').value,'');await app.get('submit').onclick();assert.equal(app.posts.length,0);app.review();await app.get('submit').onclick();assert.equal(app.posts[0].body.revision,8);app.close();});
for(const change of ['account','source','close'])test('pending deletion recheck invalidates '+change,async()=>{const read=deferred();let calls=0;const app=await fixture({get:()=>++calls===1?point():read.promise}).openDelete();app.review();const pending=app.get('submit').onclick();await tick();if(change==='account')app.S.user={id:'bob'};if(change==='source')app.backup.native.source.store_id='7'.repeat(32);if(change==='close')app.SC.querySelector('.shw').remove();app.service.update();read.resolve(point());await pending;assert.equal(app.posts.length,0);assert.equal(app.effects.some(x=>x[0]==='toast'),false);assert.equal(app.gets.at(-1).options.signal.aborted,true);app.close();});
test('initial deletion GET and confirmation submission deduplicate, locked sheets cannot be dismissed',async()=>{const first=deferred();const app=fixture({get:()=>first.promise});const a=app.ctx.A.deleteHistory(POINT),b=app.ctx.A.deleteHistory(POINT);assert.equal(app.gets.length,1);first.resolve(point());await Promise.all([a,b]);assert.equal(app.SC.querySelectorAll('.shw').length,1);app.close();});
test('unacknowledged deletion disables resubmission and never claims success',async()=>{const app=await fixture({send:()=>({})}).openDelete();app.review();await app.get('submit').onclick();assert.equal(app.posts.length,1);assert.equal(app.get('submit').disabled,true);app.review();await app.get('submit').onclick();assert.equal(app.posts.length,1);assert.ok(app.get('status').textContent.includes('不要重复提交'));assert.equal(app.effects.some(x=>x[0]==='toast'),false);app.close();});
test('source store replacement during final GET clears risk review and cannot write',async()=>{let reads=0;const app=await fixture({get:()=>point({store_id:++reads===1?STORE:'8'.repeat(32)})}).openDelete();app.review();await app.get('submit').onclick();assert.equal(app.posts.length,0);assert.equal(app.get('review').checked,false);app.close();});

for(const current of [false,true])test(`${current?'current':'history'} files use source-specific routes and viewer-only canonical original downloads`,async test=>{
  const app=await fixture({current}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();
  assert.equal(app.get('list').querySelector('a'),null);app.get('list').querySelector('.nh-photo').onclick();await tick();
  const link=viewer(app).querySelector('.vd');assert.equal(link.getAttribute('href'),current?nativeCurrentFileURL(UDID,REV,FILE):nativeHistoryFileURL(POINT,UDID,REV,FILE));
  assert.ok(app.gets.some(x=>x.route.includes(current?'/current-backup/files?':'/history-points/'+POINT+'/files?')));assert.equal(app.posts.length,0);
  if(current)app.S.devices[0].native.backup_index.revision='replacement';else app.backup.native.source.store_id='8'.repeat(32);
  assert.equal(clickFolder(link),true,'old source cannot download even before notification');assert.equal(app.effects.some(x=>x[0]==='toast'),false);
  app.service.update();assert.equal(viewer(app),null);assert.equal(link.getAttribute('href'),null);
});
test('files paging carries observed revision, category resets page with empty q and no old revision or cursor',async test=>{
  const app=await fixture({current:true,get:route=>{const q=new URL(route,'http://fixture.invalid').searchParams,offset=+q.get('offset');return filePage(true,{scope:q.get('scope'),category:q.get('category'),q:q.get('q'),offset,total:2,next_offset:offset?0:1});}}).page('archiveFiles');test.after(app.close);
  await app.get('next').onclick();assert.ok(app.gets.at(-1).route.includes('offset=1'));assert.ok(app.gets.at(-1).route.includes('revision='+REV));
  await app.get('prev').onclick();assert.ok(app.gets.at(-1).route.includes('offset=0'));
  for(const mode of ['videos','apps','photos']){await app.choose(mode);const q=new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams;
    assert.equal(q.get('category'),mode==='apps'?'all':mode);assert.equal(q.get('scope'),mode==='apps'?'apps':'album');assert.equal(q.get('q'),'');assert.equal(q.get('offset'),'0');assert.equal(q.has('revision'),false);assert.equal(q.has('cursor'),false);
  }
});
for(const current of [true,false])test(`${current?'current':'history'} revision errors clear tiles and viewer downloads, refresh starts a new revision`,async test=>{
  let reads=0;const fresh='9'.repeat(64),app=await fixture({current,get:route=>route.includes('/files?')?filePage(current,{total:2,next_offset:1,...(++reads>1?{revision:fresh}:{})}):point()}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);app.get('list').querySelector('.nh-photo').onclick();await tick();const stale=viewer(app).querySelector('.vd');
  await app.get('next').onclick();assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(viewer(app),null);assert.equal(stale.getAttribute('href'),null);assert.equal(clickFolder(stale),true);
  assert.equal(app.get('next').disabled,true);assert.equal(app.get('error').hidden,false);assert.match(app.get('error').textContent,/变化/);assert.notEqual(app.get('status').textContent,app.get('error').textContent);
  await app.get('refresh').onclick();assert.equal(new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams.has('revision'),false);assert.equal(app.get('error').hidden,true);
  app.get('list').querySelector('.nh-photo').onclick();await tick();assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),current?nativeCurrentFileURL(UDID,fresh,FILE):nativeHistoryFileURL(POINT,UDID,fresh,FILE));assert.equal(clickFolder(stale),true);assert.equal(app.effects.some(x=>x[0]==='toast'),false);
});
test('current source notifications revoke viewer downloads immediately without using index revision as file revision',async test=>{
  const app=await fixture({current:true}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();app.get('list').querySelector('.nh-photo').onclick();await tick();const stale=viewer(app).querySelector('.vd');
  app.S.devices[0].native.backup_index.revision='changed-hint';app.service.update();assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(viewer(app),null);assert.equal(stale.getAttribute('href'),null);assert.equal(clickFolder(stale),true);assert.equal(app.get('next').disabled,true);
  await app.get('refresh').onclick();assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);assert.equal(app.gets.at(-1).route.includes('changed-hint'),false);
  app.get('list').querySelector('.nh-photo').onclick();await tick();assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));assert.equal(clickFolder(stale),true);assert.equal(app.effects.some(x=>x[0]==='toast'),false);
});
test('leaving a files page cancels its reader; reconnecting retained pages reloads through lifecycle hook',async()=>{const read=deferred(),app=await fixture({current:true,get:()=>read.promise}).page('archiveFiles');const signal=app.gets[0].options.signal;app.S.st=[{n:'home'}];app.service.update();assert.equal(signal.aborted,true);read.resolve(filePage(true));await tick();assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('list').querySelector('a'),null);app.close();});
for(const current of [false,true])test(`${current?'current':'history'} categories are exclusive pressed buttons with no search, select or input in any mode`,async test=>{
  const app=await fixture({current,get:route=>{if(!route.includes('/files?'))return point();const q=new URL(route,'http://fixture.invalid').searchParams;return filePage(current,{scope:q.get('scope'),category:q.get('category'),q:q.get('q'),apps:[],entries:q.get('scope')==='apps'?[]:filePage().entries});}}).page('archiveFiles');test.after(app.close);
  const group=app.get('category');assert.equal(group.tagName,'DIV');assert.equal(group.getAttribute('role'),'group');
  assert.deepEqual(group.querySelectorAll('button').map(node=>node.getAttribute('data-mode')),['photos','videos','apps']);
  for(const mode of ['photos','videos','apps','photos']){
    await app.choose(mode);
    assert.equal(app.element.querySelector('select,input,form,[role="search"]'),null);for(const name of ['search','query','clear'])assert.equal(app.get(name),null);
    for(const button of group.querySelectorAll('button')){assert.equal(typeof button.onclick,'function');assert.equal(button.getAttribute('aria-pressed'),String(button.getAttribute('data-mode')===mode));assert.equal(button.disabled,false);}
    const q=new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams;assert.equal(q.get('scope'),mode==='apps'?'apps':'album');assert.equal(q.get('category'),mode==='apps'?'all':mode);assert.equal(q.get('q'),'');assert.equal(q.get('offset'),'0');assert.equal(q.has('revision'),false);
  }
  assert.equal(app.posts.length,0);
});
for(const mode of ['photos','videos'])test(mode+' grid tiles expose only an accessible preview button, placeholder and media',async test=>{
  const entry={...filePage().entries[0],category:mode,relative_path:mode==='photos'?'Media/DCIM/<script>& photo.jpg':'Media/DCIM/clip.mov'};
  const app=await fixture({current:true,get:()=>albumPage({category:mode,entries:[entry]})}).page('archiveFiles');test.after(app.close);if(mode==='videos')await app.choose(mode);
  const list=app.get('list'),tile=list.querySelector('.nh-tile'),button=tile.querySelector('.nh-photo');assert.ok(list.classList.contains('nh-gallery'));
  assert.deepEqual(tile.children,[button]);assert.equal(button.tagName,'BUTTON');assert.equal(button.getAttribute('aria-label'),entry.relative_path.split('/').at(-1));assert.equal(button.textContent,'');assert.equal(button.getAttribute('data-preview'),'loading');
  assert.ok(button.querySelector('svg'));assert.equal(button.querySelectorAll('img,canvas').length,1);assert.equal(button.querySelector('img,canvas').hidden,true);assert.equal(list.querySelector('a'),null);assert.equal(list.querySelector('script'),null);assert.equal(list.textContent.includes(entry.relative_path.split('/').at(-1)),false);
});
test('media grid CSS defines five square columns with cover previews',async()=>{
  // Static structure only; the main agent runs this after synchronizing the CSS mirror.
  const css=await readFile(new URL('../webui/css/history.css',import.meta.url),'utf8');
  const grids=[...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(([,selector,body])=>/\.nh-gallery\b/.test(selector)&&/grid-template-columns\s*:/.test(body));
  assert.ok(grids.length>0);assert.match(grids[0][2],/grid-template-columns\s*:\s*repeat\(\s*5\s*,\s*minmax\(\s*0\s*,\s*1fr\s*\)\s*\)/);
  assert.match(css,/\.nh-photo\s*\{[^}]*aspect-ratio\s*:\s*1\s*;/);assert.match(css,/\.nh-photo\s+(?:canvas|\[data-nh-media\])\s*\{[^}]*object-fit\s*:\s*cover\s*;/);
});
for(const current of [false,true])for(const mode of ['photos','videos'])test(`${current?'current':'history'} ${mode} download exists only in preview and toasts browser handoff only on valid clicks`,async test=>{
  const entry={...filePage().entries[0],category:mode,relative_path:mode==='photos'?'photo.jpg':'clip.mov'},app=await fixture({current,get:route=>route.includes('/files?')?filePage(current,{category:mode,entries:[entry]}):point()}).page('archiveFiles');test.after(app.close);
  if(mode==='videos')await app.choose(mode);globalThis.fetch=async(_url,options)=>options.headers.Range?new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}}):jpeg();
  assert.ok(app.element.querySelectorAll('a[download]').every(link=>link.hidden&&link.getAttribute('href')===null));assert.equal(app.get('list').querySelector('a'),null);assert.equal(app.effects.length,0);
  app.get('list').querySelector('.nh-photo').onclick();await tick();const link=viewer(app).querySelector('.vd');assert.equal(link.getAttribute('href'),current?nativeCurrentFileURL(UDID,REV,FILE):nativeHistoryFileURL(POINT,UDID,REV,FILE));assert.equal(app.effects.length,0);
  assert.equal(clickFolder(link),false);assert.deepEqual(app.effects,[['toast',t('已交给浏览器，请在下载列表查看。')]]);assert.doesNotMatch(app.effects[0][1],/已保存|saved/i);
  if(current)app.S.devices[0].native.backup_index.revision='changed-before-notification';else app.backup.native.source.store_id='8'.repeat(32);
  assert.equal(clickFolder(link),true);assert.equal(app.effects.length,1);app.service.update();assert.equal(viewer(app),null);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);assert.equal(app.effects.length,1);assert.equal(app.posts.length,0);
});
for(const mode of ['photos','videos','apps'])test(mode+' initial loading uses a busy inert skeleton and short status, never an unmarked empty list',async test=>{
  const read=deferred(),app=await fixture({current:true,get:route=>{const q=new URL(route,'http://fixture.invalid').searchParams;return q.get('scope')===(mode==='apps'?'apps':'album')&&q.get('category')===(mode==='apps'?'all':mode)?read.promise:albumPage();}}).page('archiveFiles');test.after(app.close);
  const pending=mode==='photos'?null:app.choose(mode);await tick();const list=app.get('list');
  assert.equal(list.getAttribute('aria-busy'),'true');assert.equal(list.inert,true);assert.ok(list.children.length>0);assert.ok(list.querySelector('[aria-hidden="true"]'));assert.equal(list.querySelector('a,button'),null);
  assert.equal(app.get('status').textContent,t(mode==='apps'?'正在整理 App 文件…':mode==='photos'?'正在整理照片…':'正在整理视频…'));assert.ok(app.get('status').getAttribute('title').includes(t('NAS 正在后台准备这一批，离开页面也会继续。')));assert.equal(app.get('error').hidden,true);
  assert.ok(app.get('category').querySelectorAll('button').every(node=>!node.disabled));assert.equal(app.get('refresh').disabled,false);
  read.resolve(albumPage({scope:mode==='apps'?'apps':'album',category:mode==='apps'?'all':mode,apps:[],entries:[],total:0}));if(pending)await pending;else await tick();
  assert.equal(list.getAttribute('aria-busy'),'false');assert.equal(list.inert,false);assert.equal(app.get('status').textContent,'');assert.equal(app.posts.length,0);
});
test('ready album pagination retains its drawn image while busy/inert and rejects old tile and download actions',async test=>{
  const tracked=urls(test),read=deferred(),entries=pictures(2),app=await fixture({current:true,get:route=>+new URL(route,'http://fixture.invalid').searchParams.get('offset')?read.promise:albumPage({entries:[entries[0]],total:2,has_more:true,next_offset:1,next_cursor:entries[0].file_id})}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();const io=intersections(app,false);io.current.fire(true);await tick();
  const list=app.get('list'),button=list.querySelector('.nh-photo'),image=button.querySelector('img'),src=image.src;assert.ok(src.startsWith('blob:'));assert.equal(image.hidden,false);
  button.onclick();await tick();const stale=viewer(app).querySelector('.vd');control(app,'close').onclick();const released=tracked.released.length,pending=app.get('next').onclick();await tick();
  assert.equal(app.get('list'),list);assert.equal(list.querySelector('.nh-photo'),button);assert.equal(image.src,src);assert.equal(image.hidden,false);assert.equal(button.getAttribute('data-preview'),'ready');assert.equal(tracked.live.has(src),true);assert.equal(tracked.released.length,released);
  assert.equal(list.getAttribute('aria-busy'),'true');assert.equal(list.inert,true);assert.equal(app.get('prev').disabled,true);assert.equal(app.get('next').disabled,true);button.onclick();assert.equal(viewer(app),null);assert.equal(clickFolder(stale),true);assert.equal(app.effects.length,0);
  visible(app,true);assert.equal(image.src,src);assert.equal(image.hidden,false);read.resolve(albumPage({offset:1,entries:[entries[1]],total:2}));await pending;
  assert.equal(list.getAttribute('aria-busy'),'false');assert.equal(list.inert,false);assert.notEqual(list.querySelector('.nh-photo'),button);assert.equal(image.src,'');assert.equal(image.hidden,true);assert.equal(tracked.live.has(src),false);assert.equal(tracked.released.filter(url=>url===src).length,1);button.onclick();assert.equal(viewer(app),null);assert.equal(app.posts.length,0);
});
test('app shared folders list apps, open one folder level at a time and return through the breadcrumb',async()=>{
  const APP='com.example.notes',ICON='data:image/png;base64,iVBORw0KGgo',routes=[];
  const app=await fixture({current:true,get:route=>{
    const q=new URL(route,'http://fixture.invalid').searchParams;routes.push(q);
    if(q.get('scope')!=='apps')return filePage(true);
    if(!q.get('app'))return filePage(true,{scope:'apps',app:'',dir:'',total:2,entries:[],folders:[],foldersTruncated:false,apps:[{id:APP,name:'',count:3,icon:''},{id:'com.example.paint',name:'画板',count:1,icon:ICON}]});
    const dir=q.get('dir');
    return filePage(true,{scope:'apps',app:APP,dir,apps:[],total:1,foldersTruncated:false,folders:dir==='Documents'?[{name:'导出',count:2}]:[],entries:[{file_id:FILE,domain:'AppDomain-'+APP,relative_path:dir+'/note.txt',flags:1,category:'documents'}]});
  }}).page('archiveFiles');
  assert.equal(routes[0].get('scope'),'album');assert.equal(routes[0].get('category'),'photos');assert.equal(app.get('crumbs').hidden,true);assert.equal(app.get('list').querySelector('.nh-photo').getAttribute('aria-label'),'photo.jpg');assert.equal(app.get('list').textContent.includes('photo.jpg'),false);assert.equal(app.get('list').textContent.includes('Media/DCIM'),false);
  await app.choose('apps');
  assert.equal(routes.at(-1).get('scope'),'apps');assert.equal(routes.at(-1).get('category'),'all');assert.equal(routes.at(-1).has('app'),false);
  const rows=app.get('list').querySelectorAll('.nh-entry');assert.equal(rows.length,2);assert.ok(rows[0].textContent.includes(APP));assert.ok(rows[1].textContent.includes('画板'));assert.equal(rows[1].querySelector('img').src,ICON);assert.equal(rows[0].querySelector('img'),null);
  assert.equal(app.get('crumbs').hidden,true);assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('page').textContent,'1–2 / 2');
  await rows[0].onclick();
  assert.equal(app.get('crumbs').hidden,false);assert.equal(routes.at(-1).get('app'),APP);assert.equal(routes.at(-1).get('dir'),'Documents');
  assert.equal(app.get('list').querySelectorAll('.nh-entry').length,1);assert.equal(app.get('list').querySelectorAll('a').length,2);assert.ok(app.get('list').textContent.includes('note.txt'));assert.ok(!app.get('list').textContent.includes('AppDomain'));
  await app.get('list').querySelector('.nh-entry').onclick();
  assert.equal(routes.at(-1).get('dir'),'Documents/导出');assert.equal(app.get('list').querySelectorAll('.nh-entry').length,0);
  const crumbs=app.get('crumbs').querySelectorAll('.nh-crumb');assert.deepEqual(crumbs.map(x=>x.textContent),[t('全部 App'),APP,'导出']);assert.equal(crumbs[2].getAttribute('aria-current'),'page');
  await crumbs[1].onclick();assert.equal(routes.at(-1).get('dir'),'Documents');
  await app.get('crumbs').querySelector('button').onclick();assert.equal(routes.at(-1).has('app'),false);assert.equal(app.get('list').querySelectorAll('.nh-entry').length,2);
  await app.choose('videos');assert.equal(routes.at(-1).get('scope'),'album');assert.equal(routes.at(-1).has('app'),false);assert.equal(app.get('crumbs').hidden,true);
  assert.equal(app.posts.length,0);app.close();});
test('backup browser keeps compact actions beside names and reveals the complete file path on demand',async test=>{
  const app=await folderFixture();test.after(app.close);
  const rows=app.get('list').querySelectorAll('.nh-file-row');assert.equal(rows.length,2);
  for(const row of rows){assert.equal(row.children.length,2);assert.equal(row.children[0].tagName,'BUTTON');assert.equal(row.children[1].tagName,'A');assert.ok(row.children[1].classList.contains('nh-icon-button'));assert.ok(row.children[1].getAttribute('aria-label'));assert.equal(row.children[0].querySelector('a'),null);}
  const folderURL=new URL(rows[0].children[1].getAttribute('href'),'http://fixture.invalid');
  assert.equal(folderURL.searchParams.get('dir'),'Documents/'+FOLDER_NAME);assert.equal(folderURL.searchParams.get('revision'),REV);
  assert.equal(app.get('folder-download').parentElement.className,'nh-pathbar');assert.equal(app.get('crumbs').parentElement,app.get('folder-download').parentElement);
  rows[1].children[0].onclick();const modal=app.SC.querySelector('.nh-modal');assert.ok(modal.textContent.includes('Documents/file.txt'));assert.equal(modal.querySelector('[data-h="download"]').getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));
  modal.querySelector('[data-h="close"]').onclick();assert.equal(app.document.activeElement,rows[1].children[0]);
  await app.get('refresh').onclick();const q=new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams;
  assert.equal(q.get('q'),'');assert.equal(q.get('offset'),'0');assert.equal(q.has('revision'),false);
  const stale=rows[0].children[1];assert.equal(clickFolder(stale),true);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);
});
test('backup browser CSS never wraps downloads below a file row and keeps touch controls at 44px',async()=>{
  const css=await readFile(new URL('../webui/css/history.css',import.meta.url),'utf8');
  assert.doesNotMatch(css,/\.nh-file-row\s*\{[^}]*flex-wrap:\s*wrap/);
  assert.doesNotMatch(css,/\.nh-file-row > div\s*\{[^}]*flex-basis:\s*100%/);
  assert.match(css,/\.nh-icon-button\s*\{[^}]*width: 44px;[^}]*min-height: 44px;/);
  assert.match(css,/\.nh-file-main > span:last-child\s*\{[^}]*text-overflow: ellipsis;/);
  assert.match(css,/\.nh-browser-controls\s*\{[^}]*flex-wrap:\s*nowrap;/);
  assert.match(css,/grid-template-columns: minmax\(0, 1fr\) minmax\(192px, 1fr\);/);
  assert.match(css,/\.nh-help-body\s*\{[^}]*max-height:[^}]*overflow: auto;/);
});
for(const target of ['photos','videos'])test('pending backup App preparation can switch immediately to '+target,async test=>{
  const late=deferred();let pending=false;
  const app=await fixture({current:true,get:route=>{
    const q=new URL(route,'http://fixture.invalid').searchParams;
    if(q.get('scope')==='apps'){pending=true;return late.promise;}
    return albumPage({category:q.get('category'),entries:[],total:0});
  }}).page('archiveFiles');test.after(app.close);
  const first=app.choose('apps');await tick();assert.equal(pending,true);
  const old=app.gets.at(-1);assert.ok(app.get('category').querySelectorAll('button').every(node=>!node.disabled));assert.equal(app.get('refresh').disabled,false);assert.equal(app.get('category').querySelector('[data-mode="apps"]').getAttribute('aria-pressed'),'true');
  assert.equal(app.get('status').textContent,t('正在整理 App 文件…'));
  await app.choose(target);assert.equal(old.options.signal.aborted,true);
  late.resolve(filePage(true,{scope:'apps',apps:[{id:'com.example.old',name:'OLD',count:1}],entries:[]}));await first;
  assert.equal(app.get('category').querySelector(`[data-mode="${target}"]`).getAttribute('aria-pressed'),'true');assert.equal(app.get('category').querySelector('[data-mode="apps"]').getAttribute('aria-pressed'),'false');assert.ok(!app.get('list').textContent.includes('OLD'));assert.equal(app.posts.length,0);
});
test('backup App loading state continues while hidden and allows return through breadcrumbs',async test=>{
  let pending=false,calls=0;
  const app=await folderFixture(true,(_route,data)=>pending&&data.dir==='Documents/'+FOLDER_NAME?{state:'loading',scope:'apps',udid:UDID,point_id:'',store_id:'',category:'all',q:'',offset:0,revision:'',app:FOLDER_APP,dir:data.dir,scanned:++calls*512}:data);test.after(app.close);
  pending=true;const load=app.get('list').querySelector('.nh-entry').onclick();await tick();visible(app,true);
  await until(()=>calls>=2);assert.ok(app.get('category').querySelectorAll('button').every(node=>!node.disabled));assert.equal(app.get('crumbs').querySelector('button').disabled,false);
  assert.equal(app.get('status').textContent,t('已检查 {0} 条 · 后台准备中',new Intl.NumberFormat('en').format(calls*512)));assert.match(app.get('status').getAttribute('title'),/后台/);
  await app.get('crumbs').querySelector('button').onclick();await load;
  assert.equal(app.get('list').querySelectorAll('.nh-entry').length,1);assert.equal(app.get('folder-download').hidden,true);assert.equal(app.posts.length,0);
});
const FOLDER_APP='com.example.Shared_App-1',FOLDER_NAME='资料 & + ?#% "export"';
async function folderFixture(current=true,reply=(_route,data)=>data){
  const app=await fixture({current,get:route=>{
    if(!route.includes('/files?'))return point();
    const q=new URL(route,'http://fixture.invalid').searchParams,dir=q.get('dir')||'',id=q.get('app')||'',offset=Number(q.get('offset'));
    const data=q.get('scope')!=='apps'?filePage(current):filePage(current,{scope:'apps',category:'all',app:id,dir,q:q.get('q'),offset,total:id?2:1,next_offset:id&&!offset?1:0,
      apps:id?[]:[{id:FOLDER_APP,name:'Shared',count:2}],folders:id&&dir==='Documents'&&!offset?[{name:FOLDER_NAME,count:2}]:[],foldersTruncated:false,
      entries:id?[{file_id:FILE,domain:'AppDomain-'+id,relative_path:dir+'/file.txt',flags:1,category:'documents'}]:[]});
    return reply(route,data);
  }}).page('archiveFiles');
  assert.equal(app.get('folder-download').hidden,true);assert.equal(app.get('folder-download').getAttribute('href'),null);
  await app.choose('apps');
  assert.equal(app.get('folder-download').hidden,true);assert.equal(app.get('folder-download').getAttribute('href'),null);
  await app.get('list').querySelector('.nh-entry').onclick();return app;
}
function clickFolder(link){let blocked=false;link.onclick({preventDefault(){blocked=true;}});return blocked;}
for(const current of [false,true])for(const target of ['file-row','folder-row','file-info'])test(`${current?'current':'history'} ${target} downloads toast once for a valid click and never for a stale source`,async test=>{
  const app=await folderFixture(current);test.after(app.close);const rows=app.get('list').querySelectorAll('.nh-file-row');let link;
  if(target==='file-info'){rows[1].children[0].onclick();link=app.SC.querySelector('.nh-modal').querySelector('[data-h="download"]');}
  else link=rows[target==='folder-row'?0:1].querySelector('a');
  assert.ok(link);const u=new URL(link.getAttribute('href'),'http://fixture.invalid');assert.equal(u.searchParams.get('revision'),REV);assert.equal(u.searchParams.get('udid'),UDID);
  if(target==='folder-row'){assert.equal(u.searchParams.get('app'),FOLDER_APP);assert.equal(u.searchParams.get('dir'),'Documents/'+FOLDER_NAME);}else assert.equal(link.getAttribute('href'),current?nativeCurrentFileURL(UDID,REV,FILE):nativeHistoryFileURL(POINT,UDID,REV,FILE));
  assert.equal(app.effects.length,0);assert.equal(clickFolder(link),false);assert.deepEqual(app.effects,[['toast',t('已交给浏览器，请在下载列表查看。')]]);assert.doesNotMatch(app.effects[0][1],/已保存|saved/i);
  if(current)app.S.devices[0].native.backup_index.revision='replacement';else app.backup.native.source.store_id='8'.repeat(32);
  assert.equal(clickFolder(link),true);assert.equal(app.effects.length,1);app.service.update();assert.equal(clickFolder(link),true);assert.equal(app.effects.length,1);assert.equal(app.posts.length,0);
});
for(const current of [false,true])test(`${current?'current':'history'} folder download keeps app/directory/revision across pagination and reset, and only valid clicks toast`,async test=>{
  const app=await folderFixture(current);test.after(app.close);const link=app.get('folder-download');
  assert.equal(link.tagName,'A');assert.equal(link.hasAttribute('download'),true);assert.equal(link.hidden,false);assert.equal(link.textContent,t('下载文件夹'));
  function check(dir){const u=new URL(link.getAttribute('href'),'http://fixture.invalid');assert.equal(u.pathname,current?'/api/backup-current/folder':`/api/backup-point/${POINT}/folder`);assert.deepEqual(Object.fromEntries(u.searchParams),{udid:UDID,revision:REV,app:FOLDER_APP,dir});assert.equal(u.hash,'');const before=app.effects.length;assert.equal(clickFolder(link),false);assert.deepEqual(app.effects.slice(before),[['toast',t('已交给浏览器，请在下载列表查看。')]]);}
  check('Documents');await app.get('list').querySelector('.nh-entry').onclick();check('Documents/'+FOLDER_NAME);
  const original=link.getAttribute('href');await app.get('next').onclick();assert.equal(new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams.get('offset'),'1');check('Documents/'+FOLDER_NAME);assert.equal(link.getAttribute('href'),original);
  await app.get('refresh').onclick();const q=new URL(app.gets.at(-1).route,'http://fixture.invalid').searchParams;assert.equal(q.get('q'),'');assert.equal(q.get('offset'),'0');assert.equal(q.has('revision'),false);check('Documents/'+FOLDER_NAME);assert.equal(link.getAttribute('href'),original);
  const reads=app.gets.length;check('Documents/'+FOLDER_NAME);assert.equal(app.gets.length,reads);assert.equal(app.posts.length,0);
  const effects=app.effects.length;await app.get('crumbs').querySelector('button').onclick();assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);assert.equal(app.get('crumbs').hidden,true);
  await app.choose('videos');assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);assert.equal(app.effects.length,effects);
});
for(const current of [false,true])test(`${current?'current':'history'} successfully loaded empty app directory can still download`,async test=>{
  const app=await folderFixture(current,(_route,data)=>data.app?{...data,total:0,next_offset:0,entries:[],folders:[]}:data);test.after(app.close);
  assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('folder-download').hidden,false);assert.equal(clickFolder(app.get('folder-download')),false);
});
for(const current of [false,true])for(const change of ['account','generation','logout','device','page','detach','source','revision'])test(`${current?'current':'history'} folder click rejects ${change} before lifecycle notification`,async test=>{
  const app=await folderFixture(current);test.after(app.close);const link=app.get('folder-download');
  if(change==='account')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration=1;if(change==='logout')app.S.user=null;
  if(change==='device')app.S.dev='other';if(change==='page')app.S.st=[{n:'home'}];if(change==='detach')app.element.remove();
  if(change==='source')app.backup.native.source=current?{kind:'point',store_id:STORE}:{kind:'current'};
  if(change==='revision'){if(current)app.S.devices[0].native.backup_index.revision='changed';else app.backup.native.point={revision:8};}
  assert.equal(clickFolder(link),true);assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);
  app.service.update();assert.equal(link.getAttribute('href'),null);assert.equal(app.posts.length,0);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);
});
for(const current of [false,true])test(`${current?'current':'history'} folder link is revoked during loading, remains revoked after 409 and refreshes with new revision`,async test=>{
  const pending=deferred();let hold=false,newRevision=false;
  const app=await folderFixture(current,(_route,data)=>data.app&&hold?pending.promise:{...data,revision:newRevision?'9'.repeat(64):REV});test.after(app.close);
  const link=app.get('folder-download');hold=true;const read=app.get('next').onclick();
  assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);
  pending.reject(Object.assign(new Error('changed'),{status:409}));await read;
  assert.equal(app.get('next').disabled,true);assert.equal(link.hidden,true);assert.equal(clickFolder(link),true);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);assert.equal(app.get('error').hidden,false);assert.notEqual(app.get('status').textContent,app.get('error').textContent);
  hold=false;newRevision=true;await app.get('refresh').onclick();assert.equal(link.hidden,false);assert.equal(new URL(link.getAttribute('href'),'http://fixture.invalid').searchParams.get('revision'),'9'.repeat(64));assert.equal(clickFolder(link),false);assert.deepEqual(app.effects.filter(effect=>effect[0]==='toast'),[['toast',t('已交给浏览器，请在下载列表查看。')]]);
  app.close();assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);assert.equal(app.effects.filter(effect=>effect[0]==='toast').length,1);
});
for(const status of [401,404,423,429,500])test(`folder list failure ${status} never leaves a download link`,async test=>{
  let fail=false;const app=await folderFixture(true,(_route,data)=>{if(data.app&&fail)throw Object.assign(new Error('unavailable'),{status});return data;});test.after(app.close);
  fail=true;await app.get('refresh').onclick();const link=app.get('folder-download');assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);assert.equal(clickFolder(link),true);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);
  if(status!==401){assert.equal(app.get('error').hidden,false);assert.ok(app.get('error').textContent);assert.equal(app.get('error').closest('.nh-footer'),app.element.querySelector('.nh-footer'));assert.notEqual(app.get('status').textContent,app.get('error').textContent);}
});

test('HEIC preview uses actual reader and existing worker, original download remains HEIC',async()=>{const app=await fixture({current:true,get:()=>filePage(true,{entries:[{file_id:FILE,domain:'CameraRollDomain',relative_path:'photo.HEIC',flags:1,category:'photos'}]})}).page('archiveFiles');let readURL,workerURL,terminated=false;
  globalThis.fetch=async(url,options)=>{readURL=url;assert.equal(options.redirect,'error');return new Response(new Uint8Array([1,2]),{headers:{'content-type':'image/heic'}});};
  globalThis.Worker=class{constructor(url){workerURL=String(url);}postMessage(value){assert.equal(value.edge,2048);queueMicrotask(()=>this.onmessage({data:{ok:true,blob:new Blob([new Uint8Array([3])],{type:'image/jpeg'})}}));}terminate(){terminated=true;}};
  app.get('list').querySelector('button').onclick();await tick();await tick();assert.equal(readURL,'http://fixture.invalid'+nativeCurrentFileURL(UDID,REV,FILE,true));assert.ok(workerURL.includes('native-heic-worker.js'));assert.equal(terminated,true);assert.ok(app.SC.querySelector('.vw').querySelector('img').src.startsWith('blob:'));assert.equal(app.SC.querySelector('.vw').querySelector('a').getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));app.close();delete globalThis.Worker;});
test('media reader is aborted on navigation and bounded errors retain original download',async()=>{const app=await fixture({current:true}).page('archiveFiles');let signal;globalThis.fetch=async(_url,options)=>{signal=options.signal;return new Promise((resolve,reject)=>options.signal.addEventListener('abort',()=>reject(new DOMException('Aborted','AbortError'))));};app.get('list').querySelector('button').onclick();await tick();app.S.st=[{n:'home'}];app.service.update();assert.equal(signal.aborted,true);app.close();});
test('video detail uses native one-byte probe and releases Range playback when leaving',async()=>{const app=await fixture({current:true,get:()=>filePage(true,{category:'videos',entries:[{file_id:FILE,domain:'CameraRollDomain',relative_path:'clip.mov',flags:1,category:'videos'}]})}).page('archiveFiles');globalThis.fetch=async(_url,options)=>{assert.equal(options.headers.Range,'bytes=0-0');return new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}});};app.get('list').querySelector('button').onclick();await tick();const video=app.SC.querySelector('.vw').querySelector('video');assert.equal(video.src,'http://fixture.invalid'+nativeCurrentFileURL(UDID,REV,FILE,true));app.close();assert.equal(video.paused,true);assert.equal(video.getAttribute('src'),null);});
for(const [code,text] of [['heic_parse_failed','无法读取这张 HEIC'],['heic_dimensions_limit','3200 万像素'],['heic_timeout','照片解码超时'],['api.busy','手机正忙'],['live_media_read_failed','无法从手机读取文件']])test('shared viewer explains known media failure '+code,async test=>{
  const app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  globalThis.fetch=async()=>{throw Object.assign(new Error('private diagnostic text'),{code});};
  app.get('list').querySelector('button').onclick();await tick();
  assert.ok(viewer(app).querySelector('.nh-preview-error').textContent.includes(text));
  assert.equal(viewer(app).textContent.includes('private diagnostic text'),false);
  assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));
});

test('media validator retains same-origin/path/query/canonical restrictions',()=>{const canonical=nativeCurrentFileURL(UDID,REV,FILE,true);assert.equal(validateNativeHistoryMediaURL(canonical,'http://fixture.invalid'),'http://fixture.invalid'+canonical);for(const value of ['https://evil.invalid'+canonical,canonical+'&extra=1',canonical+'&inline=1',canonical.replace('/file?','/preview?'),canonical+'#x'])assert.throws(()=>validateNativeHistoryMediaURL(value,'http://fixture.invalid'));});

for(const current of [false,true])for(const pending of [false,true])test(`shared backup viewer retains ${pending?'in-flight':'completed'} image across hidden tabs (${current?'current':'history'})`,async test=>{
  const tracked=urls(test),app=await fixture({current}).page('archiveFiles');test.after(app.close);
  const read=deferred(),calls=[];globalThis.fetch=async(url,options)=>{calls.push({url,options});return pending?read.promise:jpeg();};
  const list=app.get('list'),opener=list.querySelector('button'),scroll=app.get('scroll');scroll.scrollTop=517;opener.focus();opener.onclick();await tick();
  const session=viewer(app);assert.ok(session);assert.equal(session.getAttribute('role'),'dialog');assert.equal(list.hidden,false);assert.equal(app.get('list'),list);
  visible(app,true);assert.equal(calls[0].options.signal.aborted,false);
  if(pending){read.resolve(jpeg());await tick();}
  const image=session.querySelector('img'),src=image.src;assert.equal(tracked.live.size,1);assert.equal(tracked.released.length,0);
  visible(app,false);await tick();assert.equal(viewer(app),session);assert.equal(session.querySelector('img'),image);assert.equal(image.src,src);assert.equal(calls.length,1);
  assert.equal(session.querySelector('.vd').getAttribute('href'),current?nativeCurrentFileURL(UDID,REV,FILE):nativeHistoryFileURL(POINT,UDID,REV,FILE));
  control(app,'close').onclick();assert.equal(viewer(app),null);assert.equal(image.src,'');assert.equal(calls[0].options.signal.aborted,true);assert.deepEqual(tracked.released,[src]);assert.equal(app.document.activeElement,opener);assert.equal(scroll.scrollTop,517);assert.equal(app.get('list'),list);
});

test('shared viewer only navigates loaded entries, cancels rapid selections and ignores old success/identity responses',async test=>{
  const tracked=urls(test),entries=pictures(),app=await fixture({current:true,get:()=>filePage(true,{entries,total:800,next_offset:3})}).page('archiveFiles');test.after(app.close);
  const reads=[];globalThis.fetch=async(url,options)=>{const read=deferred();reads.push({...read,url,options});return read.promise;};
  app.get('list').querySelector('button').onclick();await tick();control(app,'next').onclick();await tick();control(app,'prev').onclick();await tick();
  assert.equal(reads.length,3);assert.equal(reads[0].options.signal.aborted,true);assert.equal(reads[1].options.signal.aborted,true);
  reads[2].resolve(jpeg());await tick();const first=viewer(app).querySelector('img'),src=first.src;
  reads[1].resolve(jpeg());reads[0].resolve(new Response('{}',{status:401,headers:{'content-type':'application/json'}}));await tick();
  assert.equal(viewer(app).querySelector('img'),first);assert.equal(viewer(app).querySelector('small').textContent,'1 / 3');assert.equal(tracked.live.size,1);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
  control(app,'next').onclick();await tick();assert.equal(first.src,'');assert.ok(tracked.released.includes(src));reads[3].resolve(jpeg());await tick();
  assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),nativeCurrentFileURL(UDID,REV,entries[1].file_id));
  control(app,'next').onclick();await tick();reads[4].resolve(jpeg());await tick();await control(app,'next').onclick();
  assert.equal(reads.length,5);assert.equal(viewer(app).querySelector('small').textContent,'3 / 3');assert.equal(control(app,'next').disabled,true);assert.equal(app.gets.length,1);
  control(app,'close').onclick();assert.equal(tracked.live.size,0);assert.equal(tracked.released.length,3);
});

test('shared viewer keyboard, information sheet, touch zoom and swipe preserve list focus and scroll',async test=>{
  const entries=pictures(2);entries[0].relative_path='Media/DCIM/<script>photo.jpg';
  const app=await fixture({current:true,get:()=>filePage(true,{entries})}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();
  const opener=app.get('list').querySelector('button');app.get('scroll').scrollTop=311;opener.focus();opener.onclick();await tick();
  assert.equal(key(app,'ArrowRight').defaultPrevented,true);await tick();assert.equal(viewer(app).querySelector('small').textContent,'2 / 2');key(app,'ArrowLeft');await tick();
  const session=viewer(app),stage=session.querySelector('.vg'),image=stage.querySelector('img');
  const touch=(node,type,touches,changedTouches=[])=>node.dispatchEvent({type,touches,changedTouches,bubbles:true,cancelable:true});
  touch(stage,'touchstart',[{clientX:100,clientY:150},{clientX:300,clientY:150}]);touch(stage,'touchmove',[{clientX:0,clientY:150},{clientX:400,clientY:150}]);
  assert.match(image.style.transform,/scale\(2\)/);touch(stage,'touchend',[],[{clientX:0,clientY:150}]);
  touch(session,'touchstart',[{clientX:300,clientY:100}]);touch(session,'touchend',[],[{clientX:0,clientY:100}]);await tick();assert.equal(session.querySelector('small').textContent,'1 / 2');
  await control(app,'next').onclick();await control(app,'prev').onclick();
  touch(session,'touchstart',[{clientX:300,clientY:100}]);touch(session,'touchend',[],[{clientX:100,clientY:100}]);await tick();assert.equal(session.querySelector('small').textContent,'2 / 2');
  key(app,'ArrowLeft');await tick();control(app,'info').onclick();assert.ok(app.SC.querySelector('.shw').textContent.includes(entries[0].relative_path));assert.equal(app.SC.querySelector('script'),null);
  key(app,'ArrowRight');await tick();assert.equal(session.querySelector('small').textContent,'1 / 2');key(app,'Escape');assert.equal(app.SC.querySelector('.shw'),null);assert.equal(viewer(app),session);
  assert.equal(key(app,'Tab').defaultPrevented,true);assert.ok(session.querySelectorAll('button,a').includes(app.document.activeElement));
  key(app,'Escape');assert.equal(viewer(app),null);assert.equal(app.document.activeElement,opener);assert.equal(app.get('scroll').scrollTop,311);
  assert.equal(app.document.listeners.get('keydown').size,0);
});

test('shared video viewer pauses on hiding, retains progress/src without reprobe and unloads on switching or closing',async test=>{
  const entries=pictures(2);entries[0].category='videos';entries[0].relative_path='Media/DCIM/clip.mov';
  const app=await fixture({current:true,get:()=>filePage(true,{entries})}).page('archiveFiles');test.after(app.close);const calls=[];
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return options.headers.Range?new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}}):jpeg();};
  app.get('list').querySelector('button').onclick();await tick();const video=viewer(app).querySelector('video'),src=video.src;video.currentTime=12.75;video.paused=false;
  visible(app,true);assert.equal(video.paused,true);assert.equal(video.src,src);assert.equal(video.currentTime,12.75);visible(app,false);await tick();
  assert.equal(viewer(app).querySelector('video'),video);assert.equal(calls.length,1);assert.equal(calls[0].options.headers.Range,'bytes=0-0');
  await control(app,'next').onclick();assert.equal(video.src,'');assert.equal(video.loaded,true);assert.equal(calls[0].options.signal.aborted,true);
  await control(app,'prev').onclick();const again=viewer(app).querySelector('video');control(app,'close').onclick();assert.equal(again.src,'');assert.equal(again.paused,true);
});

for(const pending of [false,true])for(const change of ['account','generation','device','revision','store','page'])test(`backup viewer cleans ${pending?'pending':'loaded'} media on ${change} invalidation`,async test=>{
  const tracked=urls(test),current=change!=='store',app=await fixture({current}).page('archiveFiles');test.after(app.close);const read=deferred();let signal;
  globalThis.fetch=async(_url,options)=>{signal=options.signal;return pending?read.promise:jpeg();};app.get('list').querySelector('button').onclick();await tick();
  const oldViewer=viewer(app),download=oldViewer.querySelector('.vd');
  if(change==='account')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration=1;if(change==='device')app.S.dev='other';if(change==='revision')app.S.devices[0].native.backup_index.revision='new';if(change==='store')app.backup.native.source.store_id='8'.repeat(32);if(change==='page')app.S.st=[{n:'home'}];
  app.service.update();assert.equal(viewer(app),null);assert.equal(signal.aborted,true);assert.equal(tracked.live.size,0);assert.equal(download.getAttribute('href'),null);
  let blocked=false;download.onclick({preventDefault(){blocked=true;}});assert.equal(blocked,true);
  if(pending){read.resolve(new Response('{}',{status:401,headers:{'content-type':'application/json'}}));await tick();assert.equal(app.effects.some(x=>x[0]==='fail'),false);}
});

for(const action of ['next','refresh','category'])test('backup '+action+' closes the viewer before reading a new list',async test=>{
  const tracked=urls(test),app=await fixture({current:true,get:()=>filePage(true,{entries:pictures(2),total:10,next_offset:2})}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();
  app.get('list').querySelector('.nh-photo').onclick();await tick();const stale=viewer(app).querySelector('.vd');
  if(action==='category')await app.choose('videos');else await app.get(action).onclick();
  assert.equal(viewer(app),null);assert.equal(tracked.live.size,0);assert.equal(app.gets.length,2);assert.equal(stale.getAttribute('href'),null);assert.equal(clickFolder(stale),true);assert.equal(app.effects.some(x=>x[0]==='toast'),false);
});

for(const pending of [false,true])test(`history thumbnails retain ${pending?'in-flight':'completed'} images while hidden and reuse completed images on viewport return`,async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);const read=deferred(),calls=[];
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return pending&&calls.length===1?read.promise:jpeg();};const io=intersections(app);await tick();
  const node=app.get('list').querySelector('img'),old=io.current;visible(app,true);old.fire(false);assert.equal(calls[0].options.signal.aborted,false);assert.equal(old.disconnected,true);
  if(pending){read.resolve(jpeg());await tick();}const src=node.src;assert.ok(src.startsWith('blob:'));assert.equal(node.hidden,false);assert.equal(tracked.released.length,0);
  visible(app,false);await tick();old.fire(false);assert.equal(node.src,src);assert.equal(calls.length,1);assert.equal(tracked.live.size,1);
  for(let i=0;i<3;i++){io.current.fire(false);assert.equal(node.src,src);assert.equal(node.hidden,false);assert.equal(calls[0].options.signal.aborted,false);io.current.fire(true);await tick();assert.equal(node.src,src);assert.equal(calls.length,1);assert.equal(tracked.released.length,0);}
  app.close();assert.equal(node.hidden,true);assert.equal(node.src,'');assert.equal(tracked.live.size,0);assert.deepEqual(tracked.released,[src]);
});

test('thumbnail images start hidden without native lazy loading and observe stable buttons until onload',async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  const node=app.get('list').querySelector('img'),button=node.parentElement;node.autoImageLoad=false;let calls=0;
  globalThis.fetch=async()=>{calls++;return jpeg();};const io=intersections(app,false);
  assert.equal(node.hidden,true);assert.notEqual(node.loading,'lazy');assert.notEqual(node.getAttribute('loading'),'lazy');
  assert.equal(button.matches('.nh-photo'),true);assert.equal(button.hidden,false);assert.equal(button.getAttribute('data-preview'),'loading');assert.deepEqual(io.current.nodes,[button]);assert.equal(calls,0);
  io.current.fire(true);await tick();assert.equal(calls,1);assert.ok(node.src.startsWith('blob:'));assert.equal(node.hidden,true);assert.equal(button.getAttribute('data-preview'),'loading');assert.equal(typeof node.onload,'function');
  node.onload();assert.equal(node.hidden,false);assert.equal(tracked.live.size,1);assert.equal(button.hidden,false);assert.equal(button.getAttribute('data-preview'),'ready');
});

for(const phase of ['response','image-load'])test(`pending thumbnail ${phase} exits cancel and retry without stale response/load/error pollution`,async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  const node=app.get('list').querySelector('img'),read=deferred(),calls=[];node.autoImageLoad=false;
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return phase==='response'&&calls.length===1?read.promise:jpeg();};
  const io=intersections(app);await tick();assert.equal(calls.length,1);assert.equal(node.hidden,true);
  const oldURL=node.src,oldLoad=node.onload,oldError=node.onerror;
  if(phase==='image-load'){assert.ok(oldURL.startsWith('blob:'));assert.equal(typeof oldLoad,'function');assert.equal(typeof oldError,'function');}
  io.current.fire(false);assert.equal(calls[0].options.signal.aborted,true);assert.equal(node.hidden,true);assert.equal(node.src,'');assert.equal(tracked.live.size,0);
  if(oldURL)assert.deepEqual(tracked.released,[oldURL]);
  io.current.fire(true);await tick();assert.equal(calls.length,2);assert.equal(calls[1].options.signal.aborted,false);
  const freshURL=node.src,freshLoad=node.onload,freshError=node.onerror;assert.ok(freshURL.startsWith('blob:'));assert.notEqual(freshURL,oldURL);assert.equal(node.hidden,true);assert.equal(typeof freshLoad,'function');
  if(phase==='response')read.resolve(new Response('{}',{status:401,headers:{'content-type':'application/json'}}));
  else{oldLoad();oldError();}
  await tick();assert.equal(node.src,freshURL);assert.equal(node.hidden,true);assert.equal(node.onload,freshLoad);assert.equal(node.onerror,freshError);assert.equal(tracked.live.size,1);assert.equal(node.parentElement.querySelector('.nh-preview-error'),null);assert.equal(app.effects.some(x=>x[0]==='fail'),false);assert.equal(app.get('error').hidden,true);
  freshLoad();assert.equal(node.hidden,false);
  if(phase==='image-load'){oldError();oldLoad();assert.equal(node.hidden,false);assert.equal(node.src,freshURL);assert.equal(tracked.live.has(freshURL),true);}
  io.current.fire(false);io.current.fire(true);await tick();assert.equal(calls.length,2);assert.equal(node.src,freshURL);
});

for(const failure of ['reader','image-load'])test(`thumbnail ${failure} failure shows only an icon, keeps viewer download and recovers on reentry`,async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  const node=app.get('list').querySelector('img'),button=node.parentElement;node.autoImageLoad=false;let calls=0;
  globalThis.fetch=async()=>{calls++;if(failure==='reader'&&calls===1)throw new Error('synthetic read failure');return jpeg();};
  const io=intersections(app,false);io.current.fire(true);await tick();let oldLoad,oldError;
  if(failure==='image-load'){oldLoad=node.onload;oldError=node.onerror;assert.equal(typeof oldLoad,'function');assert.equal(typeof oldError,'function');oldError();}
  assert.equal(node.hidden,true);assert.equal(node.src,'');assert.equal(tracked.live.size,0);assert.equal(app.get('error').hidden,true);assert.equal(button.getAttribute('data-preview'),'error');
  const hint=button.querySelector('.nh-preview-error');assert.equal(hint.tagName,'SPAN');assert.equal(hint.textContent,'');assert.equal(hint.getAttribute('title'),t('预览暂不可用，请下载原件。'));assert.ok(hint.querySelector('svg'));assert.equal(app.get('list').querySelector('a'),null);
  button.onclick();const link=viewer(app).querySelector('.vd');assert.equal(link.getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));assert.equal(clickFolder(link),false);control(app,'close').onclick();assert.equal(calls,2,'the explicit preview starts its own original reader');
  io.current.fire(false);io.current.fire(true);await tick();assert.equal(calls,3);assert.equal(node.hidden,true);assert.equal(button.getAttribute('data-preview'),'loading');assert.equal(button.querySelector('.nh-preview-error'),null);
  const freshURL=node.src,freshLoad=node.onload;assert.ok(freshURL.startsWith('blob:'));assert.equal(typeof freshLoad,'function');
  if(oldLoad){oldLoad();oldError();assert.equal(node.hidden,true);assert.equal(node.src,freshURL);assert.equal(button.querySelector('.nh-preview-error'),null);}
  freshLoad();assert.equal(node.hidden,false);assert.equal(tracked.live.size,1);assert.equal(button.getAttribute('data-preview'),'ready');
  io.current.fire(false);io.current.fire(true);await tick();assert.equal(calls,3);assert.equal(node.src,freshURL);
});

for(const status of [401,404,409,423,429])test(`thumbnail HTTP ${status} still invokes identity/source guards, revokes media and blocks stale downloads without a toast`,async test=>{
  const tracked=urls(test),entries=pictures(2),app=await fixture({current:true,get:()=>albumPage({entries,total:2})}).page('archiveFiles');test.after(app.close);
  app.ctx.onAuthError=error=>{app.S.user=null;app.effects.push(['fail',error]);};
  globalThis.fetch=async url=>url.includes(entries[1].file_id)?new Response('{}',{status,headers:{'content-type':'application/json'}}):jpeg();
  const io=intersections(app,false),buttons=app.get('list').querySelectorAll('.nh-photo');io.current.fire(true,[buttons[0]]);await tick();const node=buttons[0].querySelector('img'),src=node.src;assert.ok(src.startsWith('blob:'));assert.equal(node.hidden,false);
  buttons[0].onclick();await tick();const stale=viewer(app).querySelector('.vd');control(app,'close').onclick();io.current.fire(true,[buttons[1]]);await tick();
  assert.equal(app.get('list').querySelector('.nh-photo'),null);assert.equal(app.get('list').querySelector('a'),null);assert.equal(tracked.live.size,0);assert.equal(node.src,'');assert.equal(node.hidden,true);assert.ok(tracked.released.includes(src));assert.equal(viewer(app),null);assert.equal(clickFolder(stale),true);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);
  if(status===401)assert.equal(app.effects.filter(effect=>effect[0]==='fail').length,1);
  else{assert.equal(app.get('next').disabled,true);assert.ok(app.get('category').querySelectorAll('button').every(button=>button.disabled));assert.equal(app.get('error').hidden,false);assert.ok(app.get('error').textContent);assert.notEqual(app.get('status').textContent,app.get('error').textContent);const reads=app.gets.length;await app.choose('videos');assert.equal(app.gets.length,reads);}
  assert.equal(app.posts.length,0);
});
for(const [width,height,targetWidth,targetHeight] of [[4000,2000,320,160],[2000,4000,160,320],[120,80,120,80],[80,120,80,120]])test(`thumbnail ${width}x${height} preserves aspect ratio and never enlarges a small image`,async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  app.raster.width=width;app.raster.height=height;globalThis.fetch=async()=>jpeg();intersections(app);await tick();
  const node=app.get('list').querySelector('img'),raster=app.raster;assert.ok(node.src.startsWith('blob:'));assert.equal(node.hidden,false);
  assert.equal(raster.decodes.length,1);assert.equal(raster.bitmaps.length,1);assert.equal(raster.draws.length,1);assert.equal(raster.encodes.length,1);
  const draw=raster.draws[0],encoded=raster.encodes[0];assert.equal(draw.image,raster.bitmaps[0]);assert.equal(draw.closeCalls,0);assert.deepEqual(draw.args,[0,0,targetWidth,targetHeight]);
  assert.deepEqual([draw.width,draw.height],[targetWidth,targetHeight]);assert.equal(draw.width/draw.height,width/height);assert.ok(Math.max(draw.width,draw.height)<=320);assert.ok(draw.width<=width&&draw.height<=height);
  assert.deepEqual([encoded.width,encoded.height],[targetWidth,targetHeight]);assert.equal(encoded.type,'image/png');assert.ok(encoded.size>0&&encoded.size<=THUMB_LIMIT);
  assert.equal(tracked.created.length,1);assert.equal(tracked.created[0].blob,encoded.output);assert.notEqual(encoded.output,raster.decodes[0].blob);assertRasterReleased(raster);
});

test('thumbnail PNGs above 128 KiB halve both dimensions and redraw until the encoded result fits',async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);
  app.raster.width=6400;app.raster.height=3200;app.raster.encode=call=>png(call.index<2?THUMB_LIMIT+1:THUMB_LIMIT);
  globalThis.fetch=async()=>jpeg();intersections(app);await tick();const raster=app.raster,node=app.get('list').querySelector('img');
  assert.ok(node.src.startsWith('blob:'));assert.equal(node.hidden,false);assert.equal(raster.bitmaps.length,1);
  assert.deepEqual(raster.draws.map(draw=>draw.args),[[0,0,320,160],[0,0,160,80],[0,0,80,40]]);
  assert.deepEqual(raster.encodes.map(call=>[call.width,call.height]),[[320,160],[160,80],[80,40]]);assert.deepEqual(raster.encodes.map(call=>call.size),[THUMB_LIMIT+1,THUMB_LIMIT+1,THUMB_LIMIT]);
  assert.ok(raster.draws.every(draw=>draw.image===raster.bitmaps[0]&&draw.closeCalls===0));assert.ok(raster.encodes.every(call=>call.type==='image/png'));
  assert.equal(tracked.created.length,1,'oversized intermediate PNGs must never become object URLs');assert.equal(tracked.created[0].blob,raster.encodes[2].output);assert.equal(tracked.live.get(node.src),THUMB_LIMIT);assertRasterReleased(raster);
});

for(const failure of ['bitmap-reject','null-png','empty-png','zero-width','zero-height','missing-dimensions'])test(`thumbnail ${failure} closes temporary resources, shows failure and preserves original download`,async test=>{
  const tracked=urls(test),app=await fixture({current:true}).page('archiveFiles');test.after(app.close);const raster=app.raster;
  if(failure==='bitmap-reject')raster.decode=()=>{throw new Error('synthetic bitmap decode failure');};
  if(failure==='null-png')raster.encode=()=>null;if(failure==='empty-png')raster.encode=()=>png(0);
  if(failure==='zero-width')raster.width=0;if(failure==='zero-height')raster.height=0;if(failure==='missing-dimensions')raster.decode=()=>({});
  let calls=0;globalThis.fetch=async()=>{calls++;return jpeg();};const io=intersections(app,false);io.current.fire(true);await tick();
  const node=app.get('list').querySelector('img'),button=node.parentElement;assert.equal(calls,1);assert.equal(raster.decodes.length,1);
  assert.equal(node.hidden,true);assert.equal(node.src,'');assert.equal(tracked.created.length,0);assert.equal(tracked.live.size,0);assert.equal(app.get('error').hidden,true);assert.equal(button.getAttribute('data-preview'),'error');
  const hint=button.querySelector('.nh-preview-error');assert.equal(hint.tagName,'SPAN');assert.equal(hint.textContent,'');assert.equal(hint.getAttribute('title'),t('预览暂不可用，请下载原件。'));assert.ok(hint.querySelector('svg'));assert.equal(app.get('list').querySelector('a'),null);
  button.onclick();const link=viewer(app).querySelector('.vd');assert.equal(link.getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));assert.equal(clickFolder(link),false);control(app,'close').onclick();assert.equal(calls,2);
  assert.equal(raster.bitmaps.length,failure==='bitmap-reject'?0:1);assertRasterReleased(raster);
  if(failure==='null-png'||failure==='empty-png'){assert.equal(raster.encodes.length,1);assert.equal(raster.encodes[0].size,failure==='null-png'?null:0);}
  else{assert.equal(raster.draws.length,0);assert.equal(raster.encodes.length,0);}
  raster.decode=raster.encode=null;raster.width=1920;raster.height=1080;io.current.fire(false);io.current.fire(true);await tick();
  assert.equal(calls,3);assert.equal(raster.decodes.length,2);assert.ok(node.src.startsWith('blob:'));assert.equal(node.hidden,false);assert.equal(button.querySelector('.nh-preview-error'),null);
  assert.equal(tracked.created.length,1);assert.equal(tracked.live.size,1);assert.equal(button.getAttribute('data-preview'),'ready');assertRasterReleased(raster);
});

for(const phase of ['bitmap','toBlob'])for(const change of ['destroy','reentry','pagination'])test(`slow thumbnail ${phase} completion after ${change} cannot register a stale blob or pollute replacement state`,async test=>{
  const tracked=urls(test),entries=pictures(2),app=await fixture({current:true,get:route=>{const offset=+new URL(route,'http://fixture.invalid').searchParams.get('offset');return filePage(true,{offset,total:2,next_offset:offset?0:1,entries:[entries[offset]]});}}).page('archiveFiles');test.after(app.close);
  const gate=deferred(),raster=app.raster,calls=[];
  if(phase==='bitmap')raster.decode=call=>call.index===0?gate.promise:{width:1920,height:1080};
  else raster.encode=call=>call.index===0?gate.promise:png(32*1024);
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return jpeg();};const io=intersections(app),oldObserver=io.current,oldNode=app.get('list').querySelector('img');
  await tick();assert.equal(raster.decodes.length,1);assert.equal(raster.encodes.length,phase==='toBlob'?1:0);assert.equal(tracked.created.length,0);assert.equal(oldNode.hidden,true);assert.equal(oldNode.src,'');
  if(phase==='toBlob'){assert.equal(raster.bitmaps[0].closeCalls,0);assert.ok(raster.canvases[0].width>0);}
  let replacement,src,load,error;
  if(change==='destroy')app.close();
  else{
    if(change==='reentry'){io.current.fire(false);oldNode.autoImageLoad=false;io.current.fire(true);replacement=oldNode;}
    else{await app.get('next').onclick();replacement=app.get('list').querySelector('img');replacement.autoImageLoad=false;}
    await tick();assert.equal(calls.length,2);assert.equal(calls[1].options.signal.aborted,false);assert.equal(replacement.hidden,true);
    src=replacement.src;load=replacement.onload;error=replacement.onerror;assert.ok(src.startsWith('blob:'));assert.equal(typeof load,'function');assert.equal(typeof error,'function');
    assert.equal(tracked.created.length,1);assert.equal(tracked.live.size,1);assert.equal(replacement.parentElement.querySelector('.nh-preview-error'),null);
  }
  assert.equal(calls[0].options.signal.aborted,true);if(change!=='reentry'){assert.equal(oldObserver.disconnected,true);oldObserver.fire(true);oldObserver.fire(false);assert.equal(oldNode.src,'');}
  const registered=tracked.created.length,draws=raster.draws.length,encodes=raster.encodes.length;
  gate.resolve(phase==='bitmap'?{width:4000,height:2000}:png(THUMB_LIMIT+1));await tick();await tick();
  assert.equal(tracked.created.length,registered,'obsolete completion must not even briefly register an object URL');assert.equal(raster.draws.length,draws,'obsolete bitmap must close before drawing');assert.equal(raster.encodes.length,encodes,'obsolete oversized PNG must not retry encoding');assert.equal(tracked.released.length,0);assertRasterReleased(raster);
  assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);assert.equal(oldNode.parentElement.querySelector('.nh-preview-error'),null);
  if(replacement){
    assert.equal(replacement.src,src);assert.equal(replacement.hidden,true);assert.equal(replacement.onload,load);assert.equal(replacement.onerror,error);assert.equal(tracked.live.size,1);assert.equal(app.get('error').hidden,true);
    load();assert.equal(replacement.hidden,false);io.current.fire(false);io.current.fire(true);await tick();assert.equal(calls.length,2);assert.equal(replacement.src,src);assert.equal(replacement.hidden,false);
    app.close();assert.deepEqual(tracked.released,[src]);
  }else{assert.equal(calls.length,1);assert.equal(oldNode.src,'');assert.equal(oldNode.hidden,true);}
  assert.equal(tracked.live.size,0);
});

test('two visible 25 MiB JPEG/PNG images remain displayed without evicting each other',async test=>{
  const tracked=urls(test),entries=pictures(2);entries[1].relative_path='Media/DCIM/photo-1.png';
  const app=await fixture({current:true,get:()=>filePage(true,{entries,total:entries.length})}).page('archiveFiles');test.after(app.close);
  const nodes=app.get('list').querySelectorAll('img'),calls=[],originals=['image/jpeg','image/png'].map(type=>new Blob([new Uint8Array(25*MiB)],{type}));
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return new Response(originals[url.includes(entries[1].file_id)?1:0]);};const io=intersections(app);
  await until(()=>nodes.every(node=>node.src&&!node.hidden));const sources=nodes.map(node=>node.src);
  assert.equal(app.raster.decodes.length,2);assert.ok(app.raster.decodes.every(call=>call.blob.size===25*MiB));
  assert.equal(tracked.created.length,2);assert.ok(tracked.created.every(item=>item.type==='image/png'&&item.size>0&&item.size<=THUMB_LIMIT));
  assert.deepEqual(tracked.created.map(item=>item.blob),app.raster.encodes.map(call=>call.output));
  for(let i=0;i<5;i++){io.current.fire(true);await tick();assert.deepEqual(nodes.map(node=>node.src),sources);assert.ok(nodes.every(node=>!node.hidden));assert.equal(calls.length,2);assert.equal(tracked.live.size,2);assert.equal(tracked.released.length,0);}
  assert.ok(calls.every(call=>!call.options.signal.aborted));assert.ok(tracked.peak<=2*THUMB_LIMIT);assertRasterReleased(app.raster);
  app.close();assert.equal(tracked.live.size,0);assert.deepEqual(new Set(tracked.released),new Set(sources));assert.ok(nodes.every(node=>node.hidden&&node.src===''));
});

test('bounded thumbnails from large originals survive offscreen revisits without rereading or eviction',async test=>{
  const tracked=urls(test),entries=pictures(3),app=await fixture({current:true,get:()=>filePage(true,{entries,total:entries.length})}).page('archiveFiles');test.after(app.close);
  const nodes=app.get('list').querySelectorAll('img'),buttons=nodes.map(node=>node.parentElement),blob=new Blob([new Uint8Array(20*MiB)],{type:'image/jpeg'});let calls=0;
  globalThis.fetch=async()=>{calls++;return new Response(blob);};const io=intersections(app,false);
  for(const button of buttons.slice(0,2)){io.current.fire(true,[button]);await until(()=>button.querySelector('img').src&&!button.querySelector('img').hidden);io.current.fire(false,[button]);}
  const first=nodes[0].src,second=nodes[1].src;io.current.fire(true,[buttons[0]]);await tick();io.current.fire(false,[buttons[0]]);assert.equal(calls,2);assert.equal(nodes[0].src,first);
  io.current.fire(true,[buttons[2]]);await until(()=>nodes[2].src&&!nodes[2].hidden);const sources=nodes.map(node=>node.src);
  assert.equal(nodes[0].src,first);assert.equal(nodes[1].src,second);
  for(let i=0;i<3;i++){io.current.fire(false);io.current.fire(true);await tick();assert.deepEqual(nodes.map(node=>node.src),sources);assert.ok(nodes.every(node=>!node.hidden));}
  assert.equal(calls,3);assert.equal(app.raster.decodes.length,3);assert.equal(tracked.live.size,3);assert.deepEqual(tracked.released,[]);assert.ok(tracked.peak<=3*THUMB_LIMIT);assertRasterReleased(app.raster);
  app.close();assert.equal(tracked.live.size,0);assert.deepEqual(new Set(tracked.released),new Set(sources));
});

test('real next/prev pagination replaces thumbnail DOM, revokes each page URL and ignores old observer/load/error callbacks',async test=>{
  const tracked=urls(test),entries=pictures(2),pages=[],app=await fixture({current:true,get:route=>{const q=new URL(route,'http://fixture.invalid').searchParams,offset=+q.get('offset');pages.push(offset);return filePage(true,{offset,total:2,next_offset:offset?0:1,entries:[entries[offset]]});}}).page('archiveFiles');test.after(app.close);
  const calls=[];globalThis.fetch=async(url,options)=>{calls.push({url,options});return jpeg();};const io=intersections(app,false);
  const first=app.get('list').querySelector('img');first.autoImageLoad=false;io.current.fire(true);await tick();const firstURL=first.src,firstLoad=first.onload,firstError=first.onerror,firstObserver=io.current;
  assert.ok(firstURL.startsWith('blob:'));assert.equal(first.hidden,true);assert.equal(typeof firstLoad,'function');assert.equal(typeof firstError,'function');firstLoad();assert.equal(first.hidden,false);
  await app.get('next').onclick();const next=app.get('list').querySelector('img');next.autoImageLoad=false;
  assert.notEqual(next,first);assert.equal(first.isConnected,false);assert.equal(first.hidden,true);assert.equal(first.src,'');assert.deepEqual(tracked.released,[firstURL]);assert.equal(firstObserver.disconnected,true);assert.equal(calls[0].options.signal.aborted,true);assert.equal(next.hidden,true);
  io.current.fire(true);await tick();const nextURL=next.src,nextLoad=next.onload,nextError=next.onerror,nextObserver=io.current;assert.ok(nextURL.startsWith('blob:'));assert.equal(typeof nextLoad,'function');assert.equal(typeof nextError,'function');
  firstObserver.fire(true);firstObserver.fire(false);firstLoad();firstError();assert.equal(next.src,nextURL);assert.equal(next.hidden,true);assert.equal(first.hidden,true);assert.equal(next.parentElement.querySelector('.nh-preview-error'),null);assert.equal(calls.length,2);nextLoad();
  await app.get('prev').onclick();const back=app.get('list').querySelector('img');back.autoImageLoad=false;
  assert.notEqual(back,first);assert.notEqual(back,next);assert.equal(next.isConnected,false);assert.equal(next.hidden,true);assert.equal(next.src,'');assert.deepEqual(tracked.released,[firstURL,nextURL]);assert.equal(nextObserver.disconnected,true);assert.equal(calls[1].options.signal.aborted,true);
  io.current.fire(true);await tick();const backURL=back.src;assert.ok(backURL.startsWith('blob:'));assert.notEqual(backURL,firstURL);
  nextObserver.fire(true);nextObserver.fire(false);nextError();nextLoad();firstError();firstLoad();assert.equal(back.src,backURL);assert.equal(back.hidden,true);assert.equal(next.hidden,true);assert.equal(back.parentElement.querySelector('.nh-preview-error'),null);assert.equal(app.get('error').hidden,true);assert.equal(tracked.live.size,1);
  back.onload();assert.equal(back.hidden,false);assert.deepEqual(pages,[0,1,0]);assert.equal(calls.length,3);assert.equal(calls[0].url,calls[2].url);assert.notEqual(calls[0].url,calls[1].url);
  app.close();assert.equal(tracked.live.size,0);assert.deepEqual(tracked.released,[firstURL,nextURL,backURL]);
});

for(const change of ['current-source','history-store','page'])test(`thumbnail ${change} invalidation destroys completed and pending records and rejects late events`,async test=>{
  const tracked=urls(test),current=change!=='history-store',entries=pictures(2),app=await fixture({current,get:route=>route.includes('/files?')?filePage(current,{entries,total:entries.length}):point()}).page('archiveFiles');test.after(app.close);
  const nodes=app.get('list').querySelectorAll('img'),calls=[];nodes[1].autoImageLoad=false;
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return jpeg();};const io=intersections(app);await tick();
  const oldURLs=nodes.map(node=>node.src),oldLoad=nodes[1].onload,oldError=nodes[1].onerror;
  assert.ok(oldURLs.every(url=>url.startsWith('blob:')));assert.equal(nodes[0].hidden,false);assert.equal(nodes[1].hidden,true);assert.equal(typeof oldLoad,'function');assert.equal(typeof oldError,'function');
  if(change==='current-source')app.S.devices[0].native.backup_index.revision='replacement-source';
  if(change==='history-store')app.backup.native.source.store_id='8'.repeat(32);
  if(change==='page')app.S.st=[{n:'home'}];
  app.service.update();assert.equal(io.current.disconnected,true);assert.equal(tracked.live.size,0);assert.deepEqual(new Set(tracked.released),new Set(oldURLs));assert.ok(calls.every(call=>call.options.signal.aborted));assert.ok(nodes.every(node=>node.hidden&&node.src===''));
  io.current.fire(true);io.current.fire(false);oldLoad();oldError();await tick();assert.equal(calls.length,2);assert.ok(nodes.every(node=>node.hidden&&node.src===''));assert.equal(nodes[1].parentElement.querySelector('.nh-preview-error'),null);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
});

test('hidden thumbnail queue continues bounded pending reads without cancelling active reads or rereading on return',async test=>{
  const tracked=urls(test),app=await fixture({current:true,get:()=>filePage(true,{entries:pictures(8)})}).page('archiveFiles');test.after(app.close);const reads=[];
  globalThis.fetch=async(url,options)=>{const read=deferred();reads.push({...read,url,options});return read.promise;};const io=intersections(app);await tick();assert.equal(reads.length,4);
  visible(app,true);io.current.fire(false);for(const read of reads.slice(0,4))read.resolve(jpeg());await tick();await tick();assert.equal(reads.length,8);assert.ok(reads.every(x=>!x.options.signal.aborted));
  const nodes=app.get('list').querySelectorAll('img'),src=nodes[0].src;assert.ok(src.startsWith('blob:'));visible(app,false);await tick();assert.equal(reads.length,8);assert.equal(nodes[0].src,src);
  for(const read of reads.slice(4))read.resolve(jpeg());await tick();assert.ok(nodes.every(node=>node.src.startsWith('blob:')));assert.equal(new Set(reads.map(x=>x.url)).size,8);
  visible(app,true);app.S.devices[0].native.backup_index.revision='new-source';app.service.update();assert.equal(tracked.live.size,0);assert.ok(reads.every(x=>x.options.signal.aborted));
});

test('album preparation keeps polling while hidden and publishes only the ready batch',async test=>{
  let calls=0;
  const app=await fixture({current:true,get:()=>++calls===1?albumLoading():albumPage()}).page('archiveFiles');test.after(app.close);
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('list').querySelector('a'),null);assert.ok(app.get('list').children.length>0,'initial preparation renders a skeleton');assert.equal(app.get('list').getAttribute('aria-busy'),'true');assert.equal(app.get('list').inert,true);
  assert.equal(app.get('status').textContent,t('正在整理照片…'));const title=app.get('status').getAttribute('title');assert.ok(title.includes(t('NAS 正在后台准备这一批，离开页面也会继续。')));assert.ok(title.includes(t('这一批已检查 {0} 条记录，准备好后自动显示。','512')));
  assert.ok(app.get('category').querySelectorAll('button').every(node=>!node.disabled));assert.equal(app.get('refresh').disabled,false);
  visible(app,true);await until(()=>app.get('list').querySelectorAll('.nh-photo').length===1);
  assert.equal(calls,2);assert.equal(app.get('status').textContent,'');assert.equal(app.get('error').hidden,true);assert.equal(app.get('list').getAttribute('aria-busy'),'false');
  visible(app,false);await tick();assert.equal(calls,2);assert.equal(app.posts.length,0);
});

test('album cursor pagination keeps each starting cursor and does not invent a complete total',async test=>{
  const entries=pictures(2),queries=[];
  const app=await fixture({current:true,get:route=>{
    const q=new URL(route,'http://fixture.invalid').searchParams;queries.push(q);const offset=+q.get('offset');
    return albumPage({offset,entries:[entries[offset]],total:offset+1,total_known:!!offset,has_more:!offset,next_offset:offset?0:1,next_cursor:offset?'':entries[0].file_id});
  }}).page('archiveFiles');test.after(app.close);
  assert.equal(app.get('page').textContent,'1–1 / …');
  assert.equal(app.get('category').querySelector('[data-mode="photos"]').textContent,t('照片'));
  await app.get('next').onclick();assert.equal(queries[1].get('cursor'),entries[0].file_id);assert.equal(queries[1].get('revision'),REV);
  assert.equal(app.get('next').disabled,true);assert.equal(app.get('page').textContent,'2–2 / 2');
  await app.get('prev').onclick();assert.equal(queries[2].get('offset'),'0');assert.equal(queries[2].get('cursor'),null);
  await app.get('next').onclick();assert.equal(queries[3].get('cursor'),entries[0].file_id);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);
});

test('an empty bounded album batch continues from its scan cursor even at offset zero while hidden',async test=>{
  const cursor='0'.repeat(39)+'8',queries=[];
  const app=await fixture({current:true,get:route=>{
    const q=new URL(route,'http://fixture.invalid').searchParams;queries.push(q);
    return queries.length===1?albumPage({entries:[],total:0,total_known:false,has_more:true,next_offset:0,next_cursor:cursor}):albumPage();
  }}).page('archiveFiles');test.after(app.close);
  assert.equal(app.get('list').querySelector('.nh-photo'),null);assert.ok(app.get('list').children.length>0,'empty intermediate scan keeps a loading skeleton');assert.equal(app.get('list').getAttribute('aria-busy'),'true');assert.equal(app.get('status').textContent,t('正在整理照片…'));assert.ok(app.get('status').getAttribute('title').includes(t('NAS 正在后台准备这一批，离开页面也会继续。')));
  visible(app,true);await until(()=>app.get('list').querySelectorAll('.nh-photo').length===1);
  assert.equal(queries[1].get('offset'),'0');assert.equal(queries[1].get('cursor'),cursor);assert.equal(queries[1].get('revision'),REV);
  assert.equal(app.get('prev').disabled,true);assert.equal(app.get('next').disabled,true);assert.equal(app.posts.length,0);
});

test('sparse batches publish partial photos and retain the scan cursor across next and previous',async test=>{
  const entries=pictures(2),cursor='0'.repeat(38)+'0e',scan='0'.repeat(38)+'0f',queries=[];
  const app=await fixture({current:true,get:route=>{
    const q=new URL(route,'http://fixture.invalid').searchParams;queries.push(q);
    if(!q.get('cursor'))return albumPage({entries:[entries[0]],total:1,total_known:false,has_more:true,next_offset:1,next_cursor:cursor});
    if(q.get('cursor')===cursor)return albumPage({offset:1,entries:[],total:1,total_known:false,has_more:true,next_offset:1,next_cursor:scan});
    return albumPage({offset:1,entries:[{...entries[1],file_id:'0'.repeat(38)+'10'}],total:2});
  }}).page('archiveFiles');test.after(app.close);
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);assert.equal(queries.length,1);assert.equal(app.get('next').disabled,false);
  await app.get('next').onclick();assert.equal(queries[1].get('cursor'),cursor);assert.equal(queries[2].get('cursor'),scan);
  assert.equal(queries[2].get('offset'),'1');assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);
  await app.get('prev').onclick();assert.equal(queries.at(-1).get('cursor'),null);
  await app.get('next').onclick();assert.equal(queries.at(-2).get('cursor'),cursor);assert.equal(app.get('error').hidden,true);
});

test('an empty final scan keeps the last visible photos and disables further paging',async test=>{
  let calls=0;const app=await fixture({current:true,get:()=>++calls===1?
    albumPage({total_known:false,has_more:true,next_offset:1,next_cursor:FILE}):albumPage({offset:1,entries:[],total:1})
  }).page('archiveFiles');test.after(app.close);
  globalThis.fetch=async()=>jpeg();const photo=app.get('list').querySelector('.nh-photo');photo.onclick();await tick();const href=viewer(app).querySelector('.vd').getAttribute('href');control(app,'close').onclick();await app.get('next').onclick();
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);assert.equal(app.get('list').querySelector('.nh-photo').getAttribute('aria-label'),photo.getAttribute('aria-label'));assert.equal(app.get('list').querySelector('a'),null);
  app.get('list').querySelector('.nh-photo').onclick();await tick();assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),href);
  assert.equal(app.get('next').disabled,true);assert.equal(app.get('prev').disabled,true);assert.equal(app.get('page').textContent,'1–1 / 1');
});

test('leaving after an empty scan batch stops continuation without cancelling the server job',async test=>{
  let calls=0;const app=await fixture({current:true,get:()=>{calls++;return albumPage({entries:[],total:0,total_known:false,has_more:true,next_offset:0,next_cursor:FILE});}}).page('archiveFiles');test.after(app.close);
  app.S.st=[{n:'home'}];app.service.update();await new Promise(resolve=>setTimeout(resolve,1100));
  assert.equal(calls,1);assert.equal(app.posts.length,0);assert.equal(app.gets[0].options.signal.aborted,true);
});

for(const change of ['close','page','account','source'])test('album polling stops on '+change+' without sending a server cancellation',async test=>{
  let calls=0;const app=await fixture({current:true,get:()=>{calls++;return albumLoading();}}).page('archiveFiles');test.after(app.close);
  if(change==='close')app.close();
  if(change==='page')app.S.st=[{n:'home'}];
  if(change==='account')app.S.user={id:'bob'};
  if(change==='source')app.S.devices[0].native.backup_index.revision='changed';
  app.service.update();await new Promise(resolve=>setTimeout(resolve,1100));
  assert.equal(calls,1);assert.equal(app.gets[0].options.signal.aborted,true);assert.equal(app.posts.length,0);assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);
});

for(const current of [true,false])test(`${current?'current':'history'} temporary deletion capability changes while album holds a read lease do not cancel preparation`,async test=>{
  let calls=0;const app=await fixture({current,get:route=>!route.includes('/files?')?point():++calls===1?albumLoading(current):albumPage({point_id:current?'':POINT,store_id:current?'':STORE})}).page('archiveFiles');test.after(app.close);
  app.backup.canDelete=false;app.service.update();assert.equal(app.gets[0].options.signal.aborted,false);
  await until(()=>app.get('list').querySelectorAll('.nh-photo').length===1);app.backup.canDelete=true;app.service.update();
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);assert.equal(calls,2);assert.equal(app.get('error').hidden,true);
});

test('reopening album attaches to background preparation with the same query',async test=>{
  let ready=false;const app=await fixture({current:true,get:()=>ready?albumPage():albumLoading()}).page('archiveFiles');test.after(app.close);
  const first=app.gets[0];app.S.st=[{n:'home'}];app.service.update();app.element.remove();ready=true;
  await app.page('archiveFiles');assert.equal(app.gets[1].route,first.route);assert.equal(first.options.signal.aborted,true);
  assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);assert.equal(app.posts.length,0);
});

test('changing album category during preparation ignores the old result and resets cursor, q and revision',async test=>{
  const old=deferred();let calls=0;
  const app=await fixture({current:true,get:route=>{const q=new URL(route,'http://fixture.invalid').searchParams;return ++calls===1?old.promise:albumPage({category:q.get('category'),q:q.get('q')});}}).page('archiveFiles');test.after(app.close);
  await app.choose('videos');const q=new URL(app.gets[1].route,'http://fixture.invalid').searchParams;
  assert.equal(app.gets[0].options.signal.aborted,true);assert.equal(q.get('cursor'),null);assert.equal(q.get('revision'),null);assert.equal(q.get('q'),'');assert.equal(q.get('offset'),'0');assert.equal(q.get('category'),'videos');
  const node=app.get('list').querySelector('.nh-photo');assert.ok(node);old.resolve(albumLoading(true,{revision:'1'.repeat(64)}));await tick();
  assert.equal(app.get('list').querySelector('.nh-photo'),node);assert.equal(app.get('category').querySelector('[data-mode="videos"]').getAttribute('aria-pressed'),'true');assert.equal(app.get('error').hidden,true);assert.equal(calls,2);
});

for(const code of ['aborted','network_error'])test('album '+code+' reattaches to the bounded background batch',async test=>{
  let calls=0;const app=await fixture({current:true,get:()=>{if(++calls===1)throw Object.assign(new Error('synthetic interruption'),{status:0,code});return albumPage();}}).page('archiveFiles');test.after(app.close);
  assert.equal(app.get('status').textContent,t('正在重新连接…'));assert.equal(app.get('status').getAttribute('title'),t('连接暂时中断，正在重新读取后台进度…'));await until(()=>app.get('list').querySelectorAll('.nh-photo').length===1);
  assert.equal(calls,2);assert.equal(app.get('error').hidden,true);assert.equal(app.gets[0].route,app.gets[1].route);
});

for(const status of [401,403,409])test('album preparation does not retry identity or source error '+status,async test=>{
  let calls=0;const app=fixture({current:true,get:()=>{calls++;throw Object.assign(new Error('synthetic refusal'),{status});}});test.after(app.close);
  app.ctx.onAuthError=()=>{app.S.user=null;};await app.page('archiveFiles');
  await new Promise(resolve=>setTimeout(resolve,1100));assert.equal(calls,1);assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);
});

test('album preparation rejects source replacement between loading and ready',async test=>{
  let calls=0;const app=await fixture({current:true,get:()=>++calls===1?albumLoading():albumPage({revision:'1'.repeat(64)})}).page('archiveFiles');test.after(app.close);
  await until(()=>!app.get('error').hidden);assert.equal(calls,2);assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('next').disabled,true);
});

test('100 maximum 128 KiB thumbnails coexist with an unscaled 32 MiB viewer within 48 MiB',async test=>{
  const tracked=urls(test),entries=pictures(100),app=await fixture({current:true,get:()=>filePage(true,{entries,total:100})}).page('archiveFiles');test.after(app.close);
  const original=new Blob([new Uint8Array(32*MiB).fill(17)],{type:'image/jpeg'}),calls=[];let foreground=false;
  app.raster.encode=()=>png(THUMB_LIMIT);globalThis.fetch=async(url,options)=>{calls.push({url,options});return foreground?new Response(original):jpeg();};const io=intersections(app);
  const nodes=app.get('list').querySelectorAll('img');assert.equal(nodes.length,100);await until(()=>nodes.every(node=>node.src&&!node.hidden));const sources=nodes.map(node=>node.src);
  assert.equal(calls.length,100);assert.equal(tracked.live.size,100);assert.ok([...tracked.live.values()].every(size=>size===THUMB_LIMIT));assert.equal(app.raster.decodes.length,100);assertRasterReleased(app.raster);
  foreground=true;nodes[0].parentElement.onclick();await until(()=>viewer(app)?.querySelector('img')?.src);
  const full=viewer(app).querySelector('img'),fullURL=full.src,registered=tracked.created.find(item=>item.url===fullURL);
  assert.equal(registered.size,32*MiB);assert.equal(registered.type,'image/jpeg');assert.deepEqual(new Uint8Array(await registered.blob.slice(0,3).arrayBuffer()),new Uint8Array([17,17,17]));
  assert.equal(app.raster.decodes.length,100,'the viewer must not bitmap-decode or downscale the original');assert.equal(app.raster.encodes.length,100);assert.equal(calls.length,101);
  assert.equal(tracked.live.size,101);assert.equal(tracked.released.length,0);assert.equal([...tracked.live.values()].reduce((a,b)=>a+b,0),100*THUMB_LIMIT+32*MiB);assert.equal(tracked.peak,44.5*MiB);assert.ok(tracked.peak<=48*MiB);
  for(let i=0;i<3;i++){io.current.fire(false);io.current.fire(true);await tick();assert.deepEqual(nodes.map(node=>node.src),sources);assert.ok(nodes.every(node=>!node.hidden));assert.equal(full.src,fullURL);assert.equal(tracked.released.length,0);assert.equal(calls.length,101);}
  assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),nativeCurrentFileURL(UDID,REV,entries[0].file_id));
  control(app,'close').onclick();assert.equal(tracked.live.size,100);assert.deepEqual(tracked.released,[fullURL]);assert.ok(nodes.every(node=>!node.hidden));
  app.close();assert.equal(tracked.live.size,0);assert.equal(tracked.released.length,101);assert.deepEqual(new Set(tracked.released),new Set([...sources,fullURL]));assert.ok(nodes.every(node=>node.hidden&&node.src===''));
});

test('current viewer identity errors preserve the existing fail path and remove all preview state',async test=>{
  const app=await fixture({current:true}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>new Response('{}',{status:401,headers:{'content-type':'application/json'}});
  app.get('list').querySelector('button').onclick();await tick();assert.equal(viewer(app),null);assert.equal(app.effects.filter(x=>x[0]==='fail').length,1);assert.equal(app.document.listeners.get('keydown').size,0);
});

test('management controls are grouped list rows with accessible refresh and independent destructive rows',async test=>{
  const app=await fixture().page('archiveManage');test.after(app.close);
  const refresh=app.get('refresh');
  assert.equal(refresh.classList.contains('nh-icon-button'),true);
  assert.equal(refresh.getAttribute('title'),t('刷新'));assert.equal(refresh.getAttribute('aria-label'),t('刷新'));
  assert.ok(refresh.querySelector('svg'));assert.equal(refresh.querySelector('.nh-visually-hidden').textContent,t('刷新'));
  assert.equal(app.SC.querySelectorAll('.nh-manage-actions, .nh-section, [data-primary]').length,0);
  const group=name=>app.get(name).parentElement.children.map(node=>node.getAttribute('data-h'));
  assert.deepEqual(group('pin'),['pin']);
  assert.deepEqual(group('unpin-confirm'),['unpin-confirm','unpin-discard']);
  assert.deepEqual(group('check-start'),[null,'check-start','check-content','check-cancel']);
  assert.deepEqual(group('export-start'),['export-start','export','export-download','export-cancel']);
  for(const name of ['pin','unpin-confirm','unpin-discard','check-start','check-content','check-cancel','export-start','export-download','export-cancel']){
    const row=app.get(name);
    assert.equal(row.classList.contains('rw'),true,name);assert.equal(row.classList.contains('tap'),true,name);
    assert.equal(row.classList.contains('nh-button'),false,name);assert.equal(row.parentElement.classList.contains('gp'),true,name);
  }
  assert.equal(app.get('pin').textContent,t('固定保留'));assert.equal(app.get('export-download').tagName,'A');
  assert.equal(app.get('check-result').closest('.gp'),app.get('check-start').parentElement);
  assert.equal(app.get('export-result').closest('[data-h="export"]'),app.get('export'));
  assert.deepEqual(app.SC.querySelectorAll('.gh').map(node=>node.textContent),[t('保留状态'),t('备份检查'),t('下载备份')]);
  for(const name of ['unpin','check-cancel','export','export-download','export-cancel','delete-reason'])assert.equal(app.get(name).hidden,true,name);
  assert.equal(app.get('unpin-confirm').disabled,true);assert.equal(app.posts.length,0);
  const danger=app.get('delete').parentElement;
  assert.equal(danger.classList.contains('gp'),true);assert.equal(danger.classList.contains('nh-danger-zone'),true);
  assert.equal(danger.children.length,1);assert.equal(app.get('delete').querySelector('.dn').textContent,t('删除此版本'));
  assert.equal(app.get('delete-reason').closest('.gp'),null);
  const reads=app.gets.length;await refresh.onclick();assert.equal(app.gets.length,reads+2);assert.equal(app.posts.length,0);
  await app.get('delete').onclick();
  const modal=app.SC.querySelector('.nh-modal');assert.ok(modal);
  assert.equal(modal.querySelector('[data-h="submit"]').disabled,true);assert.equal(app.posts.length,0);
});
test('a disabled history delete row states its reason and an allowed one stays silent',async()=>{
  for(const [extra,reason] of [
    [{can_delete:false,delete_block_reason:'latest',pinned:true},'这是最新的一份备份，下次增量备份要以它为基础，不能删除。'],
    [{pinned:true},'这个版本已固定保留，取消固定后才能删除。'],
    [{in_use:true},'这个版本正在使用，用完后才能删除。'],
    [{can_delete:false},'设备正忙（可能正在备份或检查），结束后刷新再试。']
  ]){
    const app=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:{kind:'manifest',state:'passed'}}:point(extra)}).page('archiveManage');
    assert.equal(app.get('delete').disabled,true,reason);assert.equal(app.get('delete-reason').hidden,false,reason);
    assert.equal(app.get('delete-reason').textContent,t(reason));app.close();
  }
  for(const extra of [{},{baseline:true}]){
    const app=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:{kind:'manifest',state:'passed'}}:point(extra)}).page('archiveManage');
    assert.equal(app.get('delete').disabled,false);assert.equal(app.get('delete-reason').hidden,true);assert.equal(app.get('delete-reason').textContent,'');app.close();
  }
});
test('the check record lists each distinct result once',async()=>{
  const same={kind:'manifest',state:'passed',checked_at:'2026-12-03T11:19:00Z'},line=[t('清单检查'),t('检查通过'),date(same.checked_at)].join(' · ');
  const app=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:{...same}}:point({review_attempt:{...same},review:{...same}})}).page('archiveManage');
  assert.equal(app.get('check-result').textContent,line);app.close();
  const older={kind:'quick',state:'passed',checked_at:'2026-12-02T08:00:00Z'};
  const mixed=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:false,result:{...same}}:point({review_attempt:{...same},review:older,review_save_failed:true})}).page('archiveManage');
  assert.deepEqual(mixed.get('check-result').textContent.split('\n'),[line,t('上次完成的检查：{0}',[t('快速检查'),t('检查通过'),date(older.checked_at)].join(' · ')),t('检查结果未可靠保存，请刷新核实。')]);mixed.close();
  const stored={scope:'manifest',state:'passed',checked_at:'2026-12-03T11:19:00Z'},run={kind:'manifest',state:'passed',completed_at:'2026-12-03T11:19:00.5Z'};
  const server=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:run}:point({review_attempt:stored,review:stored})}).page('archiveManage');
  assert.equal(server.get('check-result').textContent,line);server.close();
  const live=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:false,result:{kind:'manifest',state:'running',completed_at:'0001-01-01T00:00:00Z'}}:point()}).page('archiveManage');
  assert.equal(live.get('check-result').textContent,[t('清单检查'),t('正在检查')].join(' · '));live.close();
});
test('management action groups retain busy gates and unpin preview discard without an extra write',async test=>{
  const write=deferred(),app=await fixture({pinned:true,send:()=>write.promise}).page('archiveManage');test.after(app.close);
  const pending=app.get('pin').onclick();await tick();
  for(const name of ['pin','check-start','export-start','refresh','delete','unpin-confirm','unpin-discard'])assert.equal(app.get(name).disabled,true,name);
  assert.equal(app.get('unpin').hidden,true);assert.equal(app.posts.length,1);
  await app.get('pin').onclick();await app.get('unpin-confirm').onclick();assert.equal(app.posts.length,1);
  write.resolve({token:'3'.repeat(32),revision:7,affected_count:1,points:[{id:'4'.repeat(32),completed_at:'2026-12-01T10:00:00Z'}]});await pending;
  assert.equal(app.get('unpin').hidden,false);assert.equal(app.get('unpin-confirm').disabled,false);assert.equal(app.get('unpin-discard').disabled,false);
  assert.equal(app.get('unpin-confirm').parentElement,app.get('unpin-discard').parentElement);
  assert.equal(app.get('unpin-confirm').closest('[data-h="unpin"]'),app.get('unpin'));
  for(const name of ['pin','check-start','export-start','delete'])assert.equal(app.get(name).disabled,true,name);
  app.get('unpin-discard').onclick();assert.equal(app.get('unpin').hidden,true);assert.equal(app.get('unpin-confirm').disabled,true);assert.equal(app.posts.length,1);
  assert.equal(app.get('pin').disabled,false);assert.equal(app.get('check-start').disabled,false);assert.equal(app.get('export-start').disabled,false);
});
test('management-only CSS keeps list rows and the refresh button without changing browser or modal buttons',async()=>{
  // Static layout contracts only: no browser-rendered geometry is claimed.
  const css=await readFile(new URL('../webui/css/history.css',import.meta.url),'utf8');
  const rule=selector=>{const start=css.indexOf(selector+' {');assert.notEqual(start,-1,selector);return css.slice(start,css.indexOf('}',start)+1);};
  const scope='[data-nh-page="archiveManage"] ',buttons=rule(scope+'.nh-button');
  for(const contract of [/min-width: 44px;/,/min-height: 44px;/,/max-width: 100%;/,/box-sizing: border-box;/,/margin: 0;/,/border: 0;/,/border-radius: 11px;/,/font: inherit;/,/font-size: 17px;/,/white-space: normal;/,/overflow-wrap: anywhere;/,/background: var\(--nh-hover\);/])assert.match(buttons,contract);
  assert.match(rule(scope+'.nh-act'),/color: var\(--nh-blue\);/);
  assert.match(rule(scope+'a.rw'),/color: inherit; text-decoration: none;/);
  assert.match(rule(scope+'button.rw:disabled'),/opacity: \.4;/);
  assert.match(rule(scope+'.rx small[data-h="check-result"]'),/white-space: pre-line;/);
  assert.match(rule(scope+'.nh-button:disabled'),/color: var\(--nh-disabled\);/);
  assert.match(rule(scope+'.nh-icon-button'),/width: 44px; height: 44px; padding: 10px;/);
  assert.match(rule(scope+'.nh-danger-zone button.rw'),/min-height: 44px;[^}]*font-size: 17px;[^}]*overflow-wrap: anywhere;/);
  assert.match(rule('.nh-button'),/min-height: 36px;[^}]*border: 1px solid var\(--nh-line\);[^}]*border-radius: 8px;/);
  assert.match(css,/\.nh-page \[hidden\],\s*\.nh-modal \[hidden\] \{ display: none !important; \}/);
  assert.doesNotMatch(css,/nh-manage-actions|nh-section|\[data-nh-page="archiveManage"\] \.nh-button\[data-primary\]/);
});
test('pin/unpin preview shows affected dates, preserves exact token/revision, and refreshes after success',async()=>{const app=await fixture({pinned:true}).page('archiveManage');await app.get('pin').onclick();assert.deepEqual(app.posts[0].body,{revision:7,pinned:false});assert.ok(app.posts[0].route.endsWith('/pin-preview'));assert.ok(app.get('affected').textContent.includes(date('2026-12-01T10:00:00Z')));assert.ok(!app.get('affected').textContent.includes('4'.repeat(32)));assert.equal(app.posts.length,1);await app.get('unpin-confirm').onclick();assert.deepEqual(app.posts[1].body,{revision:7,pinned:false,token:'3'.repeat(32)});assert.ok(app.effects.some(x=>x[0]==='changed'));assert.equal(app.get('pin').textContent,t('固定保留'));app.close();});
test('pin true does not invent unpin token; discard preview causes no mutation',async()=>{const app=await fixture().page('archiveManage');await app.get('pin').onclick();assert.deepEqual(app.posts[0].body,{revision:7,pinned:true});await app.get('pin').onclick();assert.equal(app.posts.length,2);app.get('unpin-discard').onclick();assert.equal(app.posts.length,2);assert.equal(app.get('unpin').hidden,true);app.close();});
test('manifest check starts/cancels with exact fields and displays result/saved warning',async()=>{const app=await fixture().page('archiveManage');await app.get('check-start').onclick();assert.deepEqual(app.posts[0].body,{revision:7,action:'start',depth:'manifest'});assert.equal(app.get('check-cancel').hidden,false);await app.get('check-cancel').onclick();assert.deepEqual(app.posts[1].body,{action:'cancel',id:JOB});assert.ok(app.get('check-result').textContent.includes(t('检查未完成')));app.close();});
test('content verification sends depth and shows counts with translated reasons',async()=>{
  const app=await fixture().page('archiveManage');assert.equal(app.get('check-content').textContent,t('开始内容核验'));
  await app.get('check-content').onclick();assert.deepEqual(app.posts[0].body,{revision:7,action:'start',depth:'content'});assert.ok(app.posts[0].route.endsWith('/check'));app.close();
  const result={kind:'manifest',depth:'content',state:'issues',reason:'content_mismatch',checked_at:'2026-12-03T11:19:00Z',objects_checked:1200,missing_objects:0,size_mismatches:2,objects_hashed:1180,digest_mismatches:3,objects_without_digest:18};
  const done=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result}:point({review:{...result}})}).page('archiveManage');
  const n=v=>v.toLocaleString('en');
  assert.equal(done.get('check-result').textContent,[t('内容核验'),t('检查发现问题'),t('文件内容与清单记录不一致'),t('核对 {0} 个文件',n(1200)),t('{0} 个大小不同（仅提醒）',n(2)),t('比对内容 {0} 个',n(1180)),t('{0} 个内容不一致',n(3)),t('{0} 个无校验值未核验',n(18)),date(result.checked_at)].join(' · '));done.close();
  const locked={kind:'manifest',depth:'manifest',state:'unavailable',reason:'password_invalid',checked_at:'2026-12-03T11:19:00Z',objects_checked:0};
  const bad=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:locked}:point()}).page('archiveManage');
  assert.equal(bad.get('check-result').textContent,[t('清单检查'),t('检查未完成'),t('已保存的备份密码无法解开这份备份'),date(locked.checked_at)].join(' · '));bad.close();
});
test('export prepares real handle, canonical single-use download, then polls/cancels without false saved claim',async()=>{const app=await fixture().page('archiveManage');await app.get('export-start').onclick();assert.deepEqual(app.posts[0].body,{});assert.ok(app.posts[0].route.endsWith('/exports'));assert.equal(app.get('export-download').getAttribute('href'),`/api/backup-export/${EXPORT}/download`);let prevented=false;app.get('export-download').onclick({preventDefault(){prevented=true;}});assert.equal(prevented,false);await tick();assert.equal(app.get('export-download').hidden,true);await app.get('refresh').onclick();assert.ok(app.gets.some(x=>x.route.endsWith('/exports/'+EXPORT)));await app.get('export-cancel').onclick();assert.equal(app.posts.at(-1).method,'DELETE');assert.ok(app.posts.at(-1).route.endsWith('/exports/'+EXPORT));assert.ok(app.get('export-result').textContent.includes(t('导出已取消。')));app.close();});
test('management source revision change prevents writing and discards unpin preview',async()=>{let reads=0;const app=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:true,result:{kind:'manifest',state:'passed'}}:point({revision:++reads===1?7:8})}).page('archiveManage');await app.get('pin').onclick();assert.equal(app.posts.length,0);assert.equal(app.get('unpin').hidden,true);assert.ok(app.get('error').textContent.includes('变化'));app.close();});
test('current file browser never gains historical mutation controls',async()=>{const app=await fixture({current:true}).page('archiveFiles');assert.equal(app.get('pin'),null);assert.equal(app.get('check-start'),null);assert.equal(app.get('export-start'),null);assert.equal(app.posts.length,0);app.close();});


test('current deletion uses exact current-delete/name contract after independent confirmation, never backup DELETE',async()=>{const app=fixture({current:true});await app.ctx.A.deleteCurrent(app.backup.id);assert.equal(app.posts.length,0);app.review(app.backup.deviceName);await app.get('submit').onclick();assert.deepEqual(app.posts.map(x=>({route:x.route,method:x.method,body:x.body})),[{route:`devices/${UDID}/current-delete`,method:'POST',body:{confirm_name:'Phone <&>'}}]);assert.ok(app.effects.some(x=>x[0]==='toast'));app.close();});
test('current deletion source directory replacement demands new review and makes no destructive request',async()=>{let reads=0;const app=fixture({current:true,get:route=>route.endsWith('/settings')?{storage:{nativePath:++reads===1?'/NAS/old':'/NAS/new'}}:{current_source:{kind:'current',available:true,can_delete:true}}});await app.ctx.A.deleteCurrent(app.backup.id);app.review(app.backup.deviceName);await app.get('submit').onclick();assert.equal(app.posts.length,0);assert.equal(app.get('review').checked,false);app.close();});
test('NAS unpack is a second-step explicit target/space confirmation and tracks real asynchronous status',async()=>{const app=fixture({current:true});await app.ctx.A.unpackBackup(UDID);assert.equal(app.posts.length,0);assert.ok(app.get('target').textContent.includes('/NAS/device'));assert.ok(app.SC.textContent.includes('已有解包目录不会覆盖'));app.review(app.backup.deviceName);await app.get('submit').onclick();await tick();assert.equal(app.posts[0].route,`devices/${UDID}/unpack`);assert.deepEqual(app.posts[0].body,{});assert.ok(app.gets.some(x=>x.route===`devices/${UDID}/operations/${OP}`));assert.ok(app.get('operation').textContent.includes(t('后台操作已完成。')));app.close();});
test('unpack unknown/404 status is never success and cannot justify retrying the operation',async()=>{const app=fixture({current:true,get:route=>route.endsWith('/settings')?{storage:{nativePath:'/NAS/device'}}:route.endsWith('/history-policy-status')?{current_source:{kind:'current',available:true,can_delete:true}}:Promise.reject(Object.assign(new Error('expired'),{status:404}))});await app.ctx.A.unpackBackup(UDID);app.review(app.backup.deviceName);await app.get('submit').onclick();await tick();assert.ok(app.get('operation').textContent.includes('结果未知'));await app.ctx.A.unpackBackup(UDID);assert.equal(app.posts.length,1);assert.equal(app.SC.querySelectorAll('.shw').length,1);app.close();});
test('unacknowledged unpack never permits resubmission even after reread',async()=>{const app=fixture({current:true,send:()=>({accepted:true})});await app.ctx.A.unpackBackup(UDID);app.review(app.backup.deviceName);await app.get('submit').onclick();assert.equal(app.posts.length,1);assert.equal(app.get('submit').disabled,true);await app.get('refresh').onclick();app.review(app.backup.deviceName);await app.get('submit').onclick();assert.equal(app.posts.length,1);app.close();});

test('busy destructive submission locks close/backdrop and deduplicates writes',async()=>{const write=deferred(),app=await fixture({send:()=>write.promise}).openDelete();app.review();const pending=app.get('submit').onclick();await tick();app.get('close').onclick();app.SC.querySelector('.bk').onclick();await app.get('submit').onclick();assert.equal(app.SC.querySelectorAll('.shw').length,1);assert.equal(app.posts.length,1);assert.ok(app.SC.querySelectorAll('input,button').every(node=>node.disabled));write.resolve({ok:true});await pending;assert.equal(app.effects.filter(x=>x[0]==='toast').length,1);app.close();});
for(const action of ['deleteCurrent','unpackBackup'])test(action+' initial readers deduplicate and abort on identity change',async()=>{const read=deferred(),app=fixture({current:true,get:(route)=>route.endsWith('/settings')?read.promise:{current_source:{kind:'current',available:true,can_delete:true}}});const pending=app.ctx.A[action](action==='deleteCurrent'?app.backup.id:UDID);await app.ctx.A[action](action==='deleteCurrent'?app.backup.id:UDID);assert.equal(app.gets.filter(x=>x.route.endsWith('/settings')).length,1);app.S.user={id:'bob'};app.service.update();assert.equal(app.gets[0].options.signal.aborted,true);read.resolve({storage:{nativePath:'/NAS/device'}});await pending;assert.equal(app.get('submit'),null);assert.equal(app.posts.length,0);app.close();});
test('retained disconnected file pages reload when reattached',async()=>{const app=await fixture({current:true}).page('archiveFiles');const element=app.element;assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);element.remove();app.service.update();assert.equal(element.querySelector('[data-h="list"]').children.length,0);app.SC.append(element);app.service.update();await tick();assert.equal(app.gets.length,2);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,1);app.close();});
test('stale current preview download rejects clicks even before host notification hook runs',async test=>{const app=await fixture({current:true}).page('archiveFiles');test.after(app.close);globalThis.fetch=async()=>jpeg();app.get('list').querySelector('.nh-photo').onclick();await tick();const link=viewer(app).querySelector('.vd');app.S.devices[0].native.backup_index.revision='new-hint';assert.equal(clickFolder(link),true);assert.equal(app.effects.some(x=>x[0]==='toast'),false);});
test('media oversized/unsupported responses show actual fullscreen failure, preserving canonical original download without a page-wide error',async()=>{for(const headers of [{'content-type':'image/jpeg','content-length':String(33*1024**2)},{'content-type':'text/html'}]){const app=await fixture({current:true}).page('archiveFiles');globalThis.fetch=async()=>new Response(new Uint8Array([1]),{headers});app.get('list').querySelector('.nh-photo').onclick();await tick();assert.ok(viewer(app).querySelector('.nh-preview-error').textContent);assert.equal(viewer(app).querySelector('.vd').getAttribute('href'),nativeCurrentFileURL(UDID,REV,FILE));assert.equal(app.get('error').hidden,true);assert.equal(app.get('list').querySelector('a'),null);app.close();}});
test('video thumbnail reveals only a drawn frame and retains canvas on viewport return without reprobe',async test=>{
  const tracked=urls(test),app=await fixture({current:true,get:()=>filePage(true,{entries:[{file_id:FILE,domain:'CameraRollDomain',relative_path:'clip.mov',flags:1,category:'videos'}]})}).page('archiveFiles');test.after(app.close);
  const canvas=app.get('list').querySelector('canvas'),context=canvas.getContext.bind(canvas),calls=[];let draws=0;
  canvas.getContext=kind=>{assert.equal(canvas.hidden,true,'canvas stays hidden until draw succeeds');draws++;return context(kind);};
  globalThis.fetch=async(url,options)=>{calls.push({url,options});assert.equal(options.headers.Range,'bytes=0-0');return new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}});};
  const io=intersections(app,false);assert.equal(canvas.hidden,true);assert.equal(canvas.parentElement.getAttribute('data-preview'),'loading');assert.equal(calls.length,0);assert.deepEqual(io.current.nodes,[canvas.parentElement]);
  io.current.fire(true);await tick();await tick();assert.equal(calls.length,1);assert.equal(canvas.width,240);assert.equal(canvas.height,135);assert.equal(canvas.drawn,true);assert.equal(canvas.hidden,false);assert.equal(canvas.parentElement.getAttribute('data-preview'),'ready');assert.equal(canvas.parentElement.querySelector('.nh-duration').textContent,'0:02');assert.equal(draws,1);
  for(let i=0;i<3;i++){io.current.fire(false);assert.equal(canvas.width,240);assert.equal(canvas.height,135);assert.equal(canvas.hidden,false);assert.equal(calls[0].options.signal.aborted,false);io.current.fire(true);await tick();assert.equal(app.get('list').querySelector('canvas'),canvas);assert.equal(calls.length,1);assert.equal(draws,1);}
  assert.equal(tracked.live.size,0);app.close();assert.equal(canvas.width,0);assert.equal(canvas.height,0);assert.equal(canvas.hidden,true);assert.equal(calls[0].options.signal.aborted,true);
});
test('fresh list revision invalidates a pending history confirmation immediately',async()=>{const app=await fixture().openDelete();app.review();app.backup.native.point={revision:8};app.service.update();assert.equal(app.get('submit'),null);assert.equal(app.posts.length,0);app.close();});
test('manifest saved failure and prior completed review remain visible',async()=>{const app=await fixture({get:route=>route.endsWith('/check')?{id:JOB,saved:false,result:{kind:'manifest',state:'unavailable',reason:'fixture issue'}}:point({review_attempt:{kind:'manifest',state:'unavailable'},review:{kind:'quick',state:'passed'},review_save_failed:true})}).page('archiveManage');assert.ok(app.get('check-result').textContent.includes('fixture issue'));assert.ok(app.get('check-result').textContent.includes(t('检查结果未可靠保存，请刷新核实。')));assert.ok(app.get('check-result').textContent.includes(t('快速检查')));app.close();});
test('current management renders explicit destination and action gates without writing',async()=>{const app=await fixture({current:true}).page('archiveManage');assert.ok(app.get('details').textContent.includes('/NAS/device'));assert.equal(app.get('delete-current').disabled,false);assert.equal(app.get('unpack').disabled,false);assert.equal(app.get('pin'),null);assert.equal(app.posts.length,0);app.close();});
test('current management names the device once, hides empty recent operations and keeps deletion in its own block',async()=>{const app=await fixture({current:true}).page('archiveManage');assert.equal(app.get('details').textContent.includes('Phone'),false);assert.equal(app.get('recent-block').hidden,true);assert.equal(app.get('recent').querySelectorAll('button').length,0);assert.ok(app.SC.querySelector('.nh-danger-zone').querySelector('[data-h=delete-current]'));assert.equal(app.SC.querySelector('.nh-footer').querySelectorAll('button').length,0);app.close();});
test('recent operations appear on the management page only after a real unpack was submitted',async()=>{const app=await fixture({current:true}).page('archiveManage');await app.ctx.A.unpackBackup(UDID);app.review(app.backup.deviceName);await app.get('submit').onclick();await tick();app.service.update();assert.equal(app.get('recent-block').hidden,false);const rows=app.get('recent').querySelectorAll('button');assert.equal(rows.length,1);assert.ok(rows[0].textContent.includes(t('在 NAS 上解包')));assert.ok(rows[0].textContent.includes(t('已完成')));app.close();});
test('history management lists only known facts and does not repeat the device name',async()=>{const app=await fixture({get:()=>point({encryption:'unknown',bytes_known:false})}).page('archiveManage');const text=app.get('details').textContent;assert.ok(text.includes(t('备份时间')));assert.ok(text.includes(t('保留状态')));assert.equal(text.includes(t('完整大小')),false);assert.equal(text.includes(t('加密状态')),false);assert.equal(text.includes('Phone'),false);assert.equal(/未提供|待读取/.test(app.SC.textContent),false);assert.ok(app.SC.querySelector('.nh-danger-zone').querySelector('[data-h=delete]'));app.close();});

test('device-only management entry still supports current deletion with backend capability confirmation',async()=>{const app=fixture({current:true});app.S.backups=[];await app.page('archiveManage',UDID);await app.get('delete-current').onclick();app.review(app.S.devices[0].name);await app.get('submit').onclick();assert.equal(app.posts[0].route,`devices/${UDID}/current-delete`);assert.equal(app.posts[0].body.confirm_name,app.S.devices[0].name);app.close();});
test('expired/consumed export handles cannot supply a download link',async()=>{for(const state of ['expired','transferred']){const app=await fixture({send:()=>exportSession({state,can_download:false})}).page('archiveManage');await app.get('export-start').onclick();assert.equal(app.get('export-download').hidden,true);assert.equal(app.get('export-download').getAttribute('href'),null);assert.ok(app.get('export-result').textContent.includes(t(state==='expired'?'导出链接已过期，请重新准备。':'服务器传输已结束，请在浏览器中确认文件已保存。')));app.close();}});
test('history files cannot accept another store, including a first page without a prior revision',async()=>{const app=await fixture({get:route=>route.includes('/files?')?filePage(false,{store_id:'9'.repeat(32)}):point()}).page('archiveFiles');assert.equal(app.get('list').querySelectorAll('a').length,0);assert.equal(app.get('list').querySelectorAll('.nh-photo').length,0);assert.equal(app.get('error').hidden,false);app.close();});
test('account switch clears current management target as well as readers',async()=>{const app=await fixture({current:true}).page('archiveManage','latest:'+UDID);app.S.user={id:'bob'};app.service.update();assert.equal(app.get('details').textContent,'');assert.equal(app.get('unpack').disabled,true);app.close();});
test('authentication failure ends history session without changing backups or claiming success',async()=>{const app=await fixture({get:()=>Promise.reject(Object.assign(new Error('not authorized'),{status:401}))}).openDelete();assert.equal(app.posts.length,0);assert.equal(app.SC.querySelectorAll('.shw').length,0);assert.equal(app.effects.some(x=>x[0]==='toast'),false);assert.equal(app.effects[0][0],'fail');app.close();});

test('old-account initial read failure cannot redirect or fail the replacement account',async()=>{const read=deferred(),app=fixture({get:()=>read.promise}),pending=app.ctx.A.deleteHistory(POINT);app.S.user={id:'bob'};app.service.update();read.reject(Object.assign(new Error('expired old session'),{status:401}));await pending;assert.equal(app.effects.some(x=>x[0]==='fail'),false);assert.equal(app.posts.length,0);app.close();});
test('unpack timeout/interruption is explicitly uncertain, never reported as completed',async()=>{const app=fixture({current:true,get:route=>route.endsWith('/settings')?{storage:{nativePath:'/NAS/device'}}:route.endsWith('/history-policy-status')?{current_source:{kind:'current',available:true,can_delete:true}}:operation({state:'failed',completed_at:'2026-12-01T09:01:00Z',error_code:'operation_timeout'})});await app.ctx.A.unpackBackup(UDID);app.review(app.backup.deviceName);await app.get('submit').onclick();await tick();assert.ok(app.get('operation').textContent.includes(t('操作超时或中断，未确认成功；请先核对当前状态，不要直接重复提交。')));assert.ok(app.get('operation').textContent.includes('operation_timeout'));app.close();});

test('navigation cancels pending history/current tools readers before a confirmation can appear',async()=>{for(const action of ['deleteHistory','deleteCurrent','unpackBackup']){const read=deferred(),app=fixture({current:action!=='deleteHistory',get:route=>route.endsWith('/history-policy-status')?{current_source:{kind:'current',available:true,can_delete:true}}:read.promise});const pending=app.ctx.A[action](action==='unpackBackup'?UDID:app.backup.id);app.S.st=[{n:'home'}];app.service.update();assert.equal(app.gets[0].options.signal.aborted,true);read.resolve(action==='deleteHistory'?point():{storage:{nativePath:'/NAS/device'}});await pending;assert.equal(app.get('submit'),null);assert.equal(app.posts.length,0);app.close();}});

test('production native adapter executes exact history deletion transport using synthetic fetch only',async()=>{const requests=[];const adapter=createNativeAPI({origin:'http://fixture.invalid',fetch:async(url,options)=>{requests.push({url,options});const parsed=new URL(url);return new Response(JSON.stringify(parsed.pathname.endsWith('/webui-session')?{authenticated:true,user:{id:'alice'},csrf:'fixture-csrf',mode:'native'}:options.method==='DELETE'?{ok:true}:point()),{headers:{'content-type':'application/json'}});}});await adapter.api('session');const data=await adapter.api(`devices/${UDID}/history-points/${POINT}`);await adapter.mutate(`devices/${UDID}/history-points/${POINT}`,{revision:data.revision,confirm:POINT},'DELETE');assert.equal(requests[1].url,`http://fixture.invalid/api/backup-point/${POINT}?udid=${UDID}`);assert.equal(requests[2].options.method,'DELETE');assert.deepEqual(JSON.parse(requests[2].options.body),{revision:7,confirm:POINT});assert.equal(requests[2].options.redirect,'error');assert.equal(requests[2].options.headers['X-IPhoneBackup-CSRF'],'fixture-csrf');});
test('module contains no old dialog imports, fabricated legacy DOM, recovery override or migration transport',async()=>{const source=await readFile(new URL('../webui/js/history.js',import.meta.url),'utf8'),css=await readFile(new URL('../webui/css/history.css',import.meta.url),'utf8');assert.doesNotMatch(source,/dialogUI|#main-content|#tk-overlay|\.tk-side|native-platform\.js|native-operations\.js|A\.restore\s*=|A\.encrypt\s*=|migration/);assert.match(css,/\.nh-footer/);assert.match(css,/overflow: auto/);assert.match(css,/max-width: 600px/);assert.match(css,/focus-visible/);assert.match(css,/prefers-reduced-motion/);});

const served=(type='image/jpeg',size=3)=>new Response(new Uint8Array(size),{headers:{'content-type':type,'x-iphonebackup-thumbnail':'1'}});

test('grid requests server thumbnails, shows marked replies without re-encoding and lends them to the viewer',async test=>{
  const tracked=urls(test),entries=pictures(2),app=await fixture({current:true,get:()=>filePage(true,{entries,total:2})}).page('archiveFiles');test.after(app.close);
  const calls=[];globalThis.fetch=async(url,options)=>{calls.push({url,options});return url.endsWith('&thumb=1')?served():jpeg();};
  const io=intersections(app);await tick();await tick();
  assert.equal(calls.length,2);assert.ok(calls.every(call=>call.url.endsWith('&inline=1&thumb=1')&&call.options.cache==='no-cache'&&call.options.credentials==='same-origin'&&call.options.redirect==='error'));
  const nodes=app.get('list').querySelectorAll('img');assert.ok(nodes.every(node=>!node.hidden&&node.src.startsWith('blob:')&&node.parentElement.getAttribute('data-preview')==='ready'));
  assert.equal(app.raster.decodes.length,0);assert.equal(app.raster.encodes.length,0);assert.deepEqual(tracked.created.map(item=>[item.type,item.size]),[['image/jpeg',3],['image/jpeg',3]]);
  assert.ok(nodes.every(node=>!node.getAttribute('data-nh-media').includes('thumb')));assert.equal(io.current.nodes.length,2);
  const read=deferred();globalThis.fetch=async(url,options)=>{calls.push({url,options});return read.promise;};nodes[1].parentElement.onclick();await tick();
  const stage=viewer(app).querySelector('.vg');assert.equal(calls.length,3);assert.ok(calls[2].url.endsWith('&inline=1'));assert.equal(calls[2].options.cache,'no-store');
  assert.equal(stage.style.backgroundImage,`url("${nodes[1].src}")`);assert.equal(stage.style.backgroundSize,'contain');assert.ok(stage.querySelector('.sp'));
  read.resolve(jpeg());await tick();await tick();assert.ok(stage.querySelector('img').src.startsWith('blob:'));assert.notEqual(stage.querySelector('img').src,nodes[1].src);assert.equal(stage.style.backgroundImage,'');
  control(app,'prev').onclick();assert.equal(stage.style.backgroundImage,`url("${nodes[0].src}")`);control(app,'close').onclick();assert.equal(stage.style.backgroundImage,'');
  assert.deepEqual(nodes.map(node=>node.src.startsWith('blob:')),[true,true]);
});

test('viewer swipe follows the finger with the neighbouring thumbnails and switches once the slide settles',async test=>{
  urls(test);const entries=pictures(3),app=await fixture({current:true,get:()=>filePage(true,{entries,total:3})}).page('archiveFiles');test.after(app.close);
  globalThis.fetch=async url=>url.endsWith('&thumb=1')?served():jpeg();intersections(app);await tick();await tick();
  const nodes=app.get('list').querySelectorAll('img');nodes[1].parentElement.onclick();await tick();await tick();
  const session=viewer(app),stage=session.querySelector('.vg'),[before,after]=session.querySelectorAll('.vn'),count=()=>session.querySelector('small').textContent;
  const touch=(type,x,y=100)=>{const point=[{clientX:x,clientY:y}],event={type,touches:type==='touchend'?[]:point,changedTouches:point,bubbles:true,cancelable:true};session.dispatchEvent(event);return event;};
  const settled=async()=>{test.mock.timers.tick(260);await tick();await tick();};
  assert.equal(count(),'2 / 3');assert.ok(before.hidden&&after.hidden);
  test.mock.timers.enable({apis:['setTimeout']});
  touch('touchstart',300);assert.ok(!touch('touchmove',296).defaultPrevented);assert.ok(!stage.style.transform);
  assert.equal(touch('touchmove',200,104).defaultPrevented,true);
  assert.equal(stage.style.transform,'translate3d(-100px,0,0)');assert.equal(before.style.transform,'translate3d(-520px,0,0)');assert.equal(after.style.transform,'translate3d(320px,0,0)');
  assert.ok(!before.hidden&&!after.hidden&&!after.querySelector('.sp'));assert.equal(before.style.backgroundImage,`url("${nodes[0].src}")`);assert.equal(after.style.backgroundImage,`url("${nodes[2].src}")`);
  touch('touchend',200,104);assert.equal(stage.style.transform,'translate3d(-420px,0,0)');assert.equal(after.style.transform,'translate3d(0px,0,0)');assert.match(stage.style.transition,/260ms/);assert.equal(count(),'2 / 3');
  await settled();assert.equal(count(),'3 / 3');assert.ok(!stage.style.transform&&!stage.style.transition);assert.ok(before.hidden&&after.hidden);
  // The last picture has nothing after it: the drag resists and springs back.
  touch('touchstart',300);touch('touchmove',210);assert.equal(stage.style.transform,'translate3d(-30px,0,0)');assert.ok(after.hidden&&!before.hidden);
  touch('touchend',210);assert.equal(stage.style.transform,'translate3d(0px,0,0)');await settled();assert.equal(count(),'3 / 3');assert.ok(!stage.style.transform&&before.hidden);
  touch('touchstart',100);touch('touchmove',140);touch('touchend',140);await settled();assert.equal(count(),'3 / 3');
  touch('touchstart',100);assert.ok(!touch('touchmove',104,160).defaultPrevented);touch('touchmove',300,160);assert.ok(!stage.style.transform);touch('touchend',300,160);await settled();assert.equal(count(),'3 / 3');
  // A new touch lands the slide that is still running instead of being ignored.
  touch('touchstart',100);touch('touchmove',220);touch('touchend',220);assert.equal(count(),'3 / 3');touch('touchstart',100);assert.equal(count(),'2 / 3');assert.ok(!stage.style.transform);
  touch('touchmove',220);touch('touchend',220);control(app,'close').onclick();await settled();assert.equal(viewer(app),null);
});

test('unmarked or oversized thumbnail replies still pass through the bounded canvas path and the viewer has no backdrop before a thumbnail is ready',async test=>{
  const tracked=urls(test),entries=pictures(2),app=await fixture({current:true,get:()=>filePage(true,{entries,total:2})}).page('archiveFiles');test.after(app.close);
  globalThis.fetch=async url=>url.includes(entries[0].file_id)?served('image/jpeg',THUMB_LIMIT+1):new Response(new Uint8Array(4),{headers:{'content-type':'image/png'}});
  intersections(app);await tick();await tick();
  assert.equal(app.raster.decodes.length,2);assert.ok(tracked.created.every(item=>item.type==='image/png'&&item.size<=THUMB_LIMIT));
  const quiet=await fixture({current:true,get:()=>filePage(true,{entries,total:2})}).page('archiveFiles');test.after(quiet.close);
  const read=deferred();globalThis.fetch=async()=>read.promise;quiet.get('list').querySelector('.nh-photo').onclick();await tick();
  assert.ok(!viewer(quiet).querySelector('.vg').style.backgroundImage);read.resolve(jpeg());await tick();
  // A neighbour without a thumbnail slides in with the same spinner the viewer shows first.
  const pane=viewer(quiet),next=pane.querySelectorAll('.vn')[1],drag=(type,x)=>pane.dispatchEvent({type,touches:[{clientX:x,clientY:100}],changedTouches:[{clientX:x,clientY:100}],bubbles:true,cancelable:true});
  drag('touchstart',300);drag('touchmove',200);assert.ok(!next.hidden&&next.querySelector('.sp')&&!next.style.backgroundImage);
});
