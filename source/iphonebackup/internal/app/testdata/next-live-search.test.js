import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {createNativeAPI} from '../webui/js/native-api.js';
import {escapeHTML as esc,bytes,date} from '../webui/js/ui.js';

const origin='http://fixture.invalid',DEV='a'.repeat(40),OTHER='b'.repeat(40),REV='c'.repeat(64);
const forbiddenFetch=async()=>{throw new Error('Real network is forbidden: synthetic live-search fixtures only');};
globalThis.window={location:{origin},addEventListener(){}};
globalThis.location=window.location;
globalThis.fetch=forbiddenFetch;
const {install}=await import('../webui/js/more.js');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};};
const decode=text=>text.replace(/&(?:amp|lt|gt|quot|#39);/g,value=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[value]));
const tr=(text,...args)=>text.replace(/\{(\d+)\}/g,(_,i)=>String(args[i]));
const apps=[{id:'com.example.Alpha',name:'Alpha <&>'},{id:'com.example.Beta',name:'备忘录 Beta'}];
const file=(name='one.txt',path=name)=>({name,path,kind:'file',size:10,modified:'2026-12-01T00:00:00Z'});
const photo=(name='one.jpg')=>({...file(name,'DCIM/100APPLE/'+name),kind:'image',media:'photos'});
const page=(items=[file()],extra={})=>({state:'ready',items,next:'',revision:REV,total:items.length,albums:[],upload:false,delete:false,directories:false,...extra});

// Independent, offline DOM with actual parsed forms, events, focus, page stacks
// and mutation notifications. No classic UI, browser, phone or NAS is loaded.
function dom(){
  let document,scheduled=false;const observers=new Set(),intersections=new Set();
  const notify=()=>{if(scheduled)return;scheduled=true;queueMicrotask(()=>{scheduled=false;for(const observer of [...observers])observer.callback();});};
  class Element{
    constructor(tag='div'){
      this.tagName=tag.toUpperCase();this.attrs={};this.children=[];this.parentElement=null;this.value='';this.hidden=false;this.disabled=false;this._text='';this._html='';this.listeners=new Map();this.style={};this.scrollTop=0;
      const classes=new Set();this.classList={add:(...values)=>{let dirty=false;for(const value of values)if(!classes.has(value)){classes.add(value);dirty=true;}if(dirty)notify();},remove:(...values)=>{let dirty=false;for(const value of values)dirty=classes.delete(value)||dirty;if(dirty)notify();},contains:value=>classes.has(value),toggle:value=>{if(classes.has(value)){classes.delete(value);notify();return false;}classes.add(value);notify();return true;}};
    }
    get className(){return this.attrs.class||'';}
    set className(value){this.setAttribute('class',value);}
    pause(){this.paused=true;}play(){this.paused=false;return Promise.resolve();}
    load(){this.loaded=true;}
    dispatchEvent(event){event.target ||=this;event.preventDefault ||=()=>{event.defaultPrevented=true;};event.stopImmediatePropagation ||=()=>{event.stopped=true;};for(const fn of [...this.listeners.get(event.type)||[]]){fn(event);if(event.stopped)break;}return !event.defaultPrevented;}
    get dataset(){return Object.fromEntries(Object.entries(this.attrs).filter(([key])=>key.startsWith('data-')).map(([key,value])=>[key.slice(5).replace(/-([a-z])/g,(_,c)=>c.toUpperCase()),value]));}
    get isConnected(){return this===document||!!this.parentElement?.isConnected;}
    get textContent(){return this._text+this.children.map(node=>node.textContent).join('');}
    set textContent(value){this.replaceChildren();this._text=String(value);}
    get innerHTML(){return this._html;}
    set innerHTML(value){this.replaceChildren();this._html=String(value);parse(this._html,this);}
    setAttribute(key,value){this.attrs[key]=String(value);if(key==='class')this.classList.add(...String(value).split(/\s+/));if(key==='value')this.value=String(value);if(['hidden','disabled'].includes(key))this[key]=true;}
    getAttribute(key){return this.attrs[key]??null;}
    removeAttribute(key){delete this.attrs[key];}
    get src(){return this.attrs.src||'';}
    set src(value){
      this.attrs.src=value;
      if(this.tagName==='VIDEO')Promise.resolve(document.videoLoad?.(value,this)).then(()=>{
        if(this.attrs.src!==value)return;
        this.readyState=2;this.videoWidth=640;this.videoHeight=480;this.duration=10;this.onloadedmetadata?.();this.onloadeddata?.();
      },()=>this.onerror?.());
      else queueMicrotask(()=>{if(this.attrs.src===value)this.onload?.();});
    }
    get currentTime(){return this._time||0;}
    set currentTime(value){this._time=value;queueMicrotask(()=>this.onseeked?.());}
    getContext(kind){assert.equal(kind,'2d');return {drawImage:source=>{this.source=source;}};}
    toBlob(done,type){document.captures.push(this.source);done(new Blob([new Uint8Array([1,2,3])],{type}));}
    append(...nodes){for(const node of nodes){node.parentElement=this;this.children.push(node);}notify();}
    replaceChildren(...nodes){for(const node of this.children)node.parentElement=null;this.children=[];this._text='';this._html='';this.append(...nodes);}
    replaceWith(node){const parent=this.parentElement;if(!parent)return;parent.children[parent.children.indexOf(this)]=node;node.parentElement=parent;this.parentElement=null;if(this.contains(document.activeElement))document.activeElement=null;notify();}
    remove(){const parent=this.parentElement;if(!parent)return;parent.children=parent.children.filter(node=>node!==this);this.parentElement=null;notify();}
    contains(node){return node===this||this.children.some(child=>child.contains(node));}
    focus(){document.activeElement=this;}
    blur(){this.blurred=true;if(document.activeElement===this)document.activeElement=null;}
    addEventListener(type,fn){if(!this.listeners.has(type))this.listeners.set(type,new Set());this.listeners.get(type).add(fn);}
    removeEventListener(type,fn){this.listeners.get(type)?.delete(fn);}
    matches(selector){
      let rejected=false;selector=selector.replace(/:not\(([^)]+)\)/g,(_,inner)=>{if(this.matches(inner))rejected=true;return '';});if(rejected)return false;
      const tag=selector.match(/^[a-z][\w-]*/i)?.[0];if(tag&&this.tagName!==tag.toUpperCase())return false;
      for(const [,name] of selector.matchAll(/\.([\w-]+)/g))if(!this.classList.contains(name))return false;
      for(const [,name,double,single,bare] of selector.matchAll(/\[([\w-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]+)))?\]/g)){const actual=this.getAttribute(name),expected=double??single??bare;if(actual===null||expected!==undefined&&actual!==expected)return false;}
      return true;
    }
    querySelectorAll(selector){
      if(selector.startsWith(':scope>'))return this.children.filter(node=>node.matches(selector.slice(7)));
      const nodes=[];const visit=parent=>{for(const node of parent.children){nodes.push(node);visit(node);}};visit(this);
      return nodes.filter(node=>selector.split(',').some(part=>node.matches(part.trim())));
    }
    querySelector(selector){return this.querySelectorAll(selector)[0]||null;}
  }
  function parse(html,parent){
    const stack=[parent],voidTags=new Set(['input','img','br','hr']);
    for(const match of html.matchAll(/<\/[\w-]+\s*>|<[\w-]+\b[^>]*>|[^<]+/g)){
      const token=match[0];if(token.startsWith('</')){stack.pop();continue;}
      if(!token.startsWith('<')){stack.at(-1)._text+=decode(token);continue;}
      const tag=token.match(/^<([\w-]+)/)[1],node=new Element(tag);
      for(const [,key,double,single,bare] of token.slice(tag.length+1,-1).matchAll(/([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g))node.setAttribute(key,decode(double??single??bare??''));
      stack.at(-1).append(node);if(!voidTags.has(tag))stack.push(node);
    }
  }
  document=new Element('document');document.body=new Element('body');document.append(document.body);document.createElement=tag=>new Element(tag);document.hidden=false;document.captures=[];
  class MutationObserver{constructor(callback){this.callback=callback;}observe(){observers.add(this);}disconnect(){observers.delete(this);}}
  class IntersectionObserver{
    constructor(callback){this.callback=callback;this.targets=new Set();}
    observe(target){this.targets.add(target);intersections.add(this);}
    unobserve(target){this.targets.delete(target);}
    disconnect(){this.targets.clear();intersections.delete(this);}
  }
  const queueIntersection=targets=>{
    const batches=[...intersections].map(observer=>[observer,[...observer.targets].filter(target=>!targets||targets.includes(target)).map(target=>({target,isIntersecting:true}))]);
    return ()=>{for(const [observer,entries] of batches)if(entries.length)observer.callback(entries);};
  };
  return {document,Element,MutationObserver,IntersectionObserver,queueIntersection,intersect:targets=>queueIntersection(targets)()};
}
function fixture({get,connected=false,iconFetch}={}){
  const {document,Element,MutationObserver,IntersectionObserver,intersect,queueIntersection}=dom(),windowListeners=new Map();
  globalThis.document=document;globalThis.MutationObserver=MutationObserver;globalThis.IntersectionObserver=IntersectionObserver;
  globalThis.window={location:{origin},addEventListener:(type,fn)=>{if(!windowListeners.has(type))windowListeners.set(type,[]);windowListeners.get(type).push(fn);},removeEventListener:(type,fn)=>{windowListeners.set(type,(windowListeners.get(type)||[]).filter(listener=>listener!==fn));}};
  globalThis.location=window.location;globalThis.fetch=iconFetch||forbiddenFetch;
  globalThis.Image=class extends Element{constructor(){super('img');this.naturalWidth=this.naturalHeight=1;}};
  const SC=new Element();document.body.append(SC);
  const S={user:{id:'alice'},dev:DEV,st:[{n:'home'}],tasks:[],devices:[{id:DEV,name:'Phone A',connected},{id:OTHER,name:'Phone B',connected}]};
  const gets=[],effects=[];
  const row=(title,o={})=>`<div class="rw"${o.a?` data-a="${esc(o.a)}"`:''}>${o.i?.[2]||''}<b>${title}</b><small>${o.s||''}</small><span>${o.v||o.x||''}</span></div>`;
  const ctx={S,P:{home:()=>['Home','',{}]},A:{},OPEN:{},RESUME:{},SC,esc,enc:encodeURIComponent,t:tr,T:(text,...args)=>esc(tr(text,...args)),row,grp:(rows,foot='')=>`<div class="gp">${rows.join('')}</div><div class="gf">${foot}</div>`,note:(title,text='',action='')=>`<div class="note">${title}${text}${action}</div>`,waiting:text=>`<div class="waiting">${text}</div>`,ic:(name,size)=>`<svg data-fixture-icon="${name}" width="${size}" height="${size}" aria-hidden="true"></svg>`,bytes,date,size:bytes,getLocale:()=> 'zh-CN',cur:()=>S.devices.find(device=>device.id===S.dev),cfg:()=>({}),deviceKind:()=> 'iPhone',shortDeviceModel:()=> 'iPhone',deviceOSName:()=> 'iOS',
    api:async(route,options={})=>{gets.push({route,options});if(get)return await get(route,options);if(route.endsWith('/overview'))return {fields:{DeviceName:'Fixture phone'}};if(route.includes('/apps?'))return {items:structuredClone(apps)};if(route.includes('/photo-library?'))return page([photo()]);return page();},
    fail:error=>effects.push(['fail',error]),toast:text=>effects.push(['toast',text]),run:fn=>Promise.resolve().then(fn).catch(error=>effects.push(['fail',error])),
    sheet:html=>{const node=new Element();node.className='shw';node.innerHTML=`<div class="bk"></div><div class="shp">${html}</div>`;SC.append(node);return node;},shut:node=>node.remove(),
    pick:(_title,_list,_current,done)=>{ctx.pickAlbum=done;},
    go:(n,arg)=>{S.st.push({n,arg});render(true);},draw:force=>render(force)};
  function render(force=false){
    const old=SC.querySelectorAll(':scope>.pg:not(.out)').at(-1),focus=document.activeElement;
    if(!force&&focus&&old?.contains(focus)&&/^(INPUT|TEXTAREA|SELECT)$/.test(focus.tagName))return;
    const frame=S.st.at(-1),[title,html,opts={}]=ctx.P[frame.n](frame.arg),sig=[title,html,opts.r||''].join('\0');
    if(!force&&old?.sig===sig)return;
    const node=new Element();node.setAttribute('class','pg');node.sig=sig;node.innerHTML=`<div class="nb">${opts.r||''}</div><div class="bd">${html}</div>`;
    if(old)old.replaceWith(node);else SC.append(node);opts.wire?.(node);effects.push(['draw']);
  }
  install(ctx);render();
  const app={ctx,S,SC,gets,effects,document,intersect,queueIntersection,
    node:selector=>SC.querySelectorAll(':scope>.pg:not(.out)').at(-1)?.querySelector(selector),
    text:()=>SC.textContent,
    open:async()=>{await ctx.OPEN.live();await tick();return app;},
    seg:async value=>{ctx.A.seg(value);await tick();await tick();},
    files:async arg=>{await ctx.OPEN.files(arg);await tick();},
    query:async value=>{const input=app.node('[data-live-query]');input.focus();input.value=value;input.oninput();let prevented=false;await app.node('[data-live-search]').onsubmit({preventDefault(){prevented=true;}});await tick();assert.equal(prevented,true);assert.equal(input.blurred,true);},
    clear:async()=>{await app.node('[data-live-clear]').onclick();await tick();},
    act:async action=>{document.activeElement?.blur();await ctx.A[action]();await tick();},
    poll:()=>render(),
    navigate:(n='home',arg)=>{S.st=[{n,arg}];render(true);},
    close:()=>{for(const fn of windowListeners.get('pagehide')||[])fn();globalThis.fetch=forbiddenFetch;}};
  return app;
}
for(const view of ['live','files'])test(`returning from another device resumes the source ${view} without pushing a new frame`,async test=>{
  const app=await fixture().open();test.after(app.close);
  if(view==='live')await app.seg('app');else await app.files(arg('com.example.Alpha','nested'));
  const frames=app.S.st.slice(),source=frames.at(-1);
  app.S.dev=OTHER;await app.open();
  if(view==='files')await app.files(arg('com.example.Beta'));
  app.S.dev=DEV;app.S.st=frames;app.poll();
  const before=app.gets.length;
  await app.ctx.RESUME[view](source.arg);await tick();
  assert.equal(app.S.st.at(-1),source);assert.equal(app.S.st.length,frames.length);
  assert.ok(app.gets.slice(before).some(read=>read.route.includes(DEV)));
  if(view==='live'){assert.equal(source.liveSeg,'app');assert.ok(app.text().includes('备忘录 Beta'));}
  else assert.equal(new URL(app.gets.at(-1).route,origin).searchParams.get('path'),'nested');
});
test('returning through a restored file folder keeps its parent phone page on the App tab',async test=>{
  const app=await fixture().open();test.after(app.close);await app.seg('app');
  await app.files(arg('com.example.Alpha','nested'));const frames=app.S.st.slice(),parent=frames.at(-2);
  app.S.dev=OTHER;await app.open();app.S.dev=DEV;app.S.st=frames;app.poll();
  await app.ctx.RESUME.files(frames.at(-1).arg);
  app.S.st=frames.slice(0,-1);app.poll();await app.ctx.RESUME.live();await tick();
  assert.equal(app.S.st.at(-1),parent);assert.equal(parent.liveSeg,'app');
  assert.ok(app.text().includes('备忘录 Beta'));assert.ok(app.node('[data-app-results]'));
});
const url=app=>new URL(app.gets.at(-1).route,origin);
const arg=(app='com.example.Alpha',path='')=>encodeURIComponent(app)+':'+encodeURIComponent(path);

const media=app=>app.SC.querySelector('.vw'),vbutton=(app,name)=>media(app).querySelector(`[data-v="${name}"]`);
const visibility=(app,hidden)=>{app.document.hidden=hidden;app.document.dispatchEvent({type:'visibilitychange'});};
const press=(app,key)=>app.document.dispatchEvent({type:'keydown',key});
const jpeg=()=>new Response(new Uint8Array([1,2,3]),{headers:{'content-type':'image/jpeg'}});
const clip=name=>({...photo(name),kind:'video'});
const tiles=app=>app.node('.gr3').querySelectorAll('.ti');
const album=async(app,id)=>{app.ctx.A.album();app.ctx.pickAlbum(id);await tick();};

// 连同 video.src 的读取也计入模拟三槽后端。
function delayedMedia(app,viewerPath=''){
  const calls=[],active=new Set();let maxThumb=0,maxTotal=0,denied=0;
  function start(target,options={},node){
    const u=new URL(target,origin),path=u.searchParams.get('path'),operation=u.pathname.split('/').at(-1),read=deferred();
    const kind=(node?node.controls:operation==='preview'&&path===viewerPath)?'viewer':'thumb';
    const call={target,path,operation,options,node,kind,promise:read.promise,pending:true,finish(response){if(!call.pending)return;call.pending=false;active.delete(call);read.resolve(response);}};calls.push(call);
    if(active.size>=3){denied++;call.finish(Response.json({code:'api.busy'},{status:409}));}
    else{active.add(call);maxTotal=Math.max(maxTotal,active.size);maxThumb=Math.max(maxThumb,[...active].filter(x=>x.kind==='thumb').length);}
    return call;
  }
  globalThis.fetch=async(target,options)=>await start(target,options).promise||(options.headers.Range?new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}}):jpeg());
  app.document.videoLoad=async(target,node)=>{const response=await start(target,{},node).promise;if(response&&!response.ok)throw new Error('api.busy');};
  return {calls,active,get maxThumb(){return maxThumb;},get maxTotal(){return maxTotal;},get denied(){return denied;},
    async drain(){for(let i=0;i<12;i++){for(const call of [...active])call.finish();await tick();if(!active.size)return;}assert.fail('Media queue did not settle');}};
}

for(const close of ['button','escape'])test('overview mixed thumbnail queue reserves a viewer slot, pauses and resumes on '+close,async test=>{
  const items=[photo('a.jpg'),clip('a.mov'),photo('b.jpg'),clip('b.mov'),photo('original.jpg'),photo('late.jpg')];
  const app=await fixture({get:route=>route.includes('/photo-library?')?page(items):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  const net=delayedMedia(app,items[4].path),initial=tiles(app);app.intersect(initial.slice(0,4));await tick();
  assert.equal(net.calls.length,2);assert.deepEqual(net.calls.map(x=>x.path),items.slice(0,2).map(x=>x.path));assert.equal(net.active.size,2);
  net.calls[1].finish();await tick();assert.equal(net.calls.length,3);assert.equal(net.calls[2].node.tagName,'VIDEO');assert.equal(net.active.size,2);
  app.ctx.A.ti('4',initial[4]);await tick();assert.equal(net.active.size,3);assert.equal(net.denied,0);assert.equal(net.calls[3].kind,'viewer');
  app.intersect(initial.slice(4));net.calls[3].finish();await tick();const image=media(app).querySelector('img');assert.ok(image?.src.startsWith('blob:'));
  visibility(app,true);visibility(app,false);await tick();assert.equal(media(app).querySelector('img'),image);assert.equal(net.calls.length,4);
  net.calls[0].finish();net.calls[2].finish();await tick();assert.equal(net.calls.length,4);assert.equal(net.active.size,0);assert.equal(app.document.captures.length,1);
  const cached=initial.slice(0,2).map(tile=>tile.style.backgroundImage);assert.ok(cached.every(value=>value?.startsWith('url("blob:')));
  if(close==='button')vbutton(app,'close').onclick();else press(app,'Escape');await tick();
  assert.equal(media(app),null);assert.deepEqual(net.calls.slice(4).map(x=>x.path),items.slice(2,4).map(x=>x.path));assert.equal(net.active.size,2);
  await net.drain();assert.equal(net.maxThumb,2);assert.equal(net.maxTotal,3);assert.equal(net.denied,0);assert.equal(app.document.captures.length,2);assert.equal(tiles(app).filter(tile=>tile.classList.contains('ld')).length,items.length);
  const count=net.calls.length,backgrounds=tiles(app).map(tile=>tile.style.backgroundImage);await app.act('lrefresh');app.intersect();await tick();
  assert.equal(net.calls.length,count);assert.deepEqual(tiles(app).map(tile=>tile.style.backgroundImage),backgrounds);assert.deepEqual(backgrounds.slice(0,2),cached);
});

test('overview repeated intersections and redraws deduplicate pending image/video paths without leaking cache URLs',async test=>{
  const items=[photo('same.jpg'),photo('same.jpg'),clip('same.mov'),clip('same.mov'),photo('last.jpg')];
  const app=await fixture({get:route=>route.includes('/photo-library?')?page(items):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  const create=URL.createObjectURL,revoke=URL.revokeObjectURL,created=[],revoked=[];
  URL.createObjectURL=blob=>{const value=create(blob);created.push(value);return value;};URL.revokeObjectURL=value=>{revoked.push(value);revoke(value);};test.after(()=>{URL.createObjectURL=create;URL.revokeObjectURL=revoke;});
  const net=delayedMedia(app),repeat=app.queueIntersection();app.intersect();repeat();await tick();assert.equal(net.calls.length,2);
  app.ctx.draw(true);app.intersect();repeat();await tick();assert.equal(net.calls.length,2);await net.drain();
  assert.equal(net.calls.filter(x=>!x.node).length,3);assert.equal(created.length,3);assert.equal(net.maxThumb,2);
  const nodes=tiles(app);assert.ok(nodes.every(tile=>tile.classList.contains('ld')));assert.equal(nodes[0].style.backgroundImage,nodes[1].style.backgroundImage);assert.equal(nodes[2].style.backgroundImage,nodes[3].style.backgroundImage);
  await app.act('lrefresh');app.intersect();await tick();assert.equal(created.length,3);assert.equal(net.calls.filter(x=>!x.node).length,3);
  app.S.dev=OTHER;await app.open();assert.deepEqual(new Set(revoked),new Set(created));
});

test('overview rapid replacement lists discard late thumbnails and stale intersection callbacks even for the same path',async test=>{
  const old=[photo('same.jpg'),clip('old-active.mov'),photo('old-queued.jpg')],middle=[photo('same.jpg'),clip('middle.mov')],fresh=[photo('same.jpg'),photo('fresh.jpg')];
  const app=await fixture({get:route=>{if(!route.includes('/photo-library?'))return {fields:{}};const a=new URL(route,origin).searchParams.get('album');return page(a==='videos'?fresh:a==='all'?old:middle);}}).open();test.after(app.close);await app.seg('ph');
  const net=delayedMedia(app),oldNodes=tiles(app),oldIntersection=app.queueIntersection();app.intersect();await tick();assert.equal(net.calls.length,2);
  await album(app,'DCIM/100APPLE');const middleIntersection=app.queueIntersection();app.intersect();await album(app,'videos');app.intersect();oldIntersection();middleIntersection();await tick();assert.equal(net.calls.length,2);
  net.calls[0].finish();net.calls[1].finish();await tick();assert.deepEqual(net.calls.slice(2).map(x=>x.path),fresh.map(x=>x.path));
  assert.equal(net.calls.some(x=>x.node),false);assert.ok(tiles(app).every(tile=>!tile.classList.contains('ld')));assert.ok(oldNodes.every(tile=>!tile.classList.contains('ld')));
  await net.drain();assert.ok(tiles(app).every(tile=>tile.classList.contains('ld')));assert.equal(net.maxThumb,2);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
  await album(app,'all');app.intersect();await net.drain();assert.equal(net.calls.filter(x=>!x.node&&x.path===old[1].path).length,2);assert.ok(tiles(app).every(tile=>tile.classList.contains('ld')));
});

for(const action of ['lrefresh','more','album'])test('overview '+action+' closes viewer without restarting thumbnails from the previous list',async test=>{
  const first=[photo('done.jpg'),clip('done.mov'),photo('old-queued.jpg')],fresh=[photo('new.jpg')];let reads=0;
  const app=await fixture({get:route=>route.includes('/photo-library?')?page(++reads===1?first:fresh,{next:'more',total:4}):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  const net=delayedMedia(app,first[0].path);app.intersect();await tick();app.ctx.A.ti('0');await tick();await net.drain();assert.equal(media(app)?.querySelector('img')?.tagName,'IMG');
  assert.equal(net.calls.some(x=>x.path===first[2].path),false);
  if(action==='album'){app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();}else await app.act(action);
  await tick();assert.equal(media(app),null);assert.equal(net.calls.some(x=>x.path===first[2].path),false);
  app.intersect();await net.drain();assert.ok(tiles(app).every(tile=>tile.classList.contains('ld')));assert.ok(net.calls.some(x=>x.path===fresh[0].path));assert.equal(net.maxThumb,2);
});

for(const change of ['device','account','generation'])test('overview queued and in-flight thumbnails cannot cross '+change+' or erase replacement jobs',async test=>{
  const items=[photo('cached.jpg'),photo('same.jpg'),clip('same.mov'),photo('queued.jpg')];
  const app=await fixture({get:route=>route.includes('/photo-library?')?page(items):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  const net=delayedMedia(app,items[0].path),oldNodes=tiles(app);app.intersect([oldNodes[0]]);await net.drain();const cached=oldNodes[0].style.backgroundImage;
  const staleIntersection=app.queueIntersection();app.intersect();await tick();app.ctx.A.ti('0');await tick();net.calls.at(-1).finish();await tick();
  assert.equal(net.calls.length,4);assert.ok(media(app)?.querySelector('img'));if(change==='device')app.S.dev=OTHER;else if(change==='account')app.S.user={id:'bob'};else app.S.identityGeneration=1;
  await app.open();await app.seg('ph');app.intersect();staleIntersection();await tick();assert.equal(media(app),null);assert.equal(net.calls.length,4);
  assert.ok(net.calls.slice(1,3).every(call=>call.options.signal.aborted));assert.ok(tiles(app).every(tile=>!tile.classList.contains('ld')));
  net.calls[1].finish(Response.json({code:'account_identity_changed'},{status:401}));net.calls[2].finish();await tick();
  assert.deepEqual(net.calls.slice(4).map(x=>x.path),items.slice(0,2).map(x=>x.path));assert.ok(tiles(app).every(tile=>!tile.classList.contains('ld')));
  await net.drain();assert.ok(tiles(app).every(tile=>tile.classList.contains('ld')));assert.notEqual(tiles(app)[0].style.backgroundImage,cached);assert.ok(oldNodes.slice(1).every(tile=>!tile.classList.contains('ld')));
  assert.equal(net.calls.filter(x=>x.node).length,1);assert.equal(net.calls.filter(x=>x.path===items[3].path).length,1);assert.equal(net.maxThumb,2);assert.equal(net.denied,0);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
  if(change==='device')assert.ok(net.calls.slice(4).every(call=>new URL(call.target).pathname.includes('/'+OTHER+'/')));
});

for(const pending of [false,true])test(`overview shared viewer retains ${pending?'pending':'loaded'} image across visibility and restores focus/scroll`,async test=>{
  const app=await fixture().open();test.after(app.close);await app.seg('ph');const read=deferred(),calls=[];
  globalThis.fetch=async(url,options)=>{calls.push({url,options});return pending?read.promise:jpeg();};
  const opener=app.node('.ti'),body=opener.parentElement.parentElement;body.scrollTop=423;opener.focus();app.ctx.A.ti('0',opener);await tick();
  const session=media(app);visibility(app,true);assert.equal(calls[0].options.signal.aborted,false);if(pending){read.resolve(jpeg());await tick();}
  const image=session.querySelector('img'),src=image.src;assert.ok(src.startsWith('blob:'));visibility(app,false);await tick();
  assert.equal(media(app),session);assert.equal(session.querySelector('img'),image);assert.equal(image.src,src);assert.equal(calls.length,1);
  assert.ok(calls[0].url.startsWith(origin+'/api/devices/'+DEV+'/live-files/preview?'));assert.equal(calls[0].options.redirect,'error');
  press(app,'Escape');assert.equal(media(app),null);assert.equal(image.src,'');assert.equal(calls[0].options.signal.aborted,true);assert.equal(app.document.activeElement,opener);assert.equal(body.scrollTop,423);
});

test('overview shared viewer switches only loaded items, retains canonical download and escapes metadata',async test=>{
  const items=[photo('<script>one.jpg'),photo('two.jpg')].map(item=>({...item,download_url:'https://evil.invalid',preview_url:'https://evil.invalid'}));
  const app=await fixture({get:route=>route.includes('/photo-library?')?page(items,{total:999,next:'not-loaded'}):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  let reads=0;globalThis.fetch=async()=>{reads++;return jpeg();};const revoked=[],revoke=URL.revokeObjectURL;URL.revokeObjectURL=url=>{revoked.push(url);revoke(url);};test.after(()=>{URL.revokeObjectURL=revoke;});
  app.ctx.A.ti('0',app.node('.ti'));await tick();const first=media(app).querySelector('img').src;assert.equal(media(app).querySelector('small').textContent,'1 / 2');
  vbutton(app,'info').onclick();assert.ok(app.SC.querySelector('.shw').textContent.includes(items[0].path));assert.equal(app.SC.querySelector('script'),null);press(app,'Escape');assert.ok(media(app));
  press(app,'ArrowRight');await tick();assert.ok(revoked.includes(first));assert.equal(media(app).querySelector('small').textContent,'2 / 2');
  const href=new URL(media(app).querySelector('.vd').getAttribute('href'),origin);assert.equal(href.origin,origin);assert.equal(href.pathname,`/api/devices/${DEV}/live-files/download`);assert.equal(href.searchParams.get('path'),items[1].path);
  await vbutton(app,'next').onclick();assert.equal(reads,2);assert.equal(vbutton(app,'next').disabled,true);vbutton(app,'close').onclick();assert.equal(revoked.length,2);
});

test('overview shared viewer cancels rapid selections without accepting late image or identity responses',async test=>{
  const app=await fixture({get:route=>route.includes('/photo-library?')?page([photo('a.jpg'),photo('b.jpg')]):{fields:{}}}).open();test.after(app.close);await app.seg('ph');
  const reads=[];globalThis.fetch=async(_url,options)=>{const read=deferred();reads.push({...read,options});return read.promise;};
  app.ctx.A.ti('0');await tick();vbutton(app,'next').onclick();await tick();assert.equal(reads[0].options.signal.aborted,true);reads[1].resolve(jpeg());await tick();const image=media(app).querySelector('img');
  reads[0].resolve(new Response('{}',{status:401,headers:{'content-type':'application/json'}}));await tick();assert.equal(media(app).querySelector('img'),image);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
});

for(const change of ['device','account','generation','navigation'])test('overview viewer cleans pending media on '+change+' even without DOM replacement',async test=>{
  const app=await fixture().open();test.after(app.close);await app.seg('ph');const read=deferred();let signal;
  globalThis.fetch=async(_url,options)=>{signal=options.signal;return read.promise;};app.ctx.A.ti('0');await tick();
  if(change==='device')app.S.dev=OTHER;if(change==='account')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration=1;if(change==='navigation')app.S.st=[{n:'home'}];
  await new Promise(resolve=>setTimeout(resolve,300));assert.equal(media(app),null);assert.equal(signal.aborted,true);read.resolve(jpeg());await tick();assert.equal(media(app),null);assert.equal(app.effects.some(x=>x[0]==='fail'),false);
});

for(const action of ['lrefresh','more','album'])test('overview '+action+' closes the active viewer before changing its list',async test=>{
  const app=await fixture({get:route=>route.includes('/photo-library?')?page([photo()],{next:'more',total:5}):{fields:{}}}).open();test.after(app.close);await app.seg('ph');globalThis.fetch=async()=>jpeg();app.ctx.A.ti('0');await tick();
  if(action==='album'){app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();}else await app.act(action);
  assert.equal(media(app),null);
});

test('overview video keeps playback src/progress while hidden, but unloads on close',async test=>{
  const app=await fixture({get:route=>route.includes('/photo-library?')?page([{...photo('clip.mov'),kind:'video'}]):{fields:{}}}).open();test.after(app.close);await app.seg('ph');let reads=0;
  globalThis.fetch=async(_url,options)=>{reads++;assert.equal(options.headers.Range,'bytes=0-0');return new Response(new Uint8Array([0]),{status:206,headers:{'content-type':'video/quicktime'}});};app.ctx.A.ti('0');await tick();
  const video=media(app).querySelector('video'),src=video.src;video.currentTime=18.5;visibility(app,true);assert.equal(video.paused,true);visibility(app,false);await tick();
  assert.equal(video.src,src);assert.equal(video.currentTime,18.5);assert.equal(reads,1);app.close();assert.equal(video.src,'');assert.equal(video.loaded,true);assert.equal(media(app),null);
});

test('overview media identity failure still calls the original fail handler and disposes the viewer',async test=>{
  const app=await fixture().open();test.after(app.close);await app.seg('ph');globalThis.fetch=async()=>new Response('{}',{status:401,headers:{'content-type':'application/json'}});app.ctx.A.ti('0');await tick();
  assert.equal(media(app),null);assert.equal(app.effects.filter(x=>x[0]==='fail').length,1);
});

test('desktop photo grids use the same centered width as the page controls',async()=>{
  const css=await readFile(new URL('../webui/css/app.css',import.meta.url),'utf8');
  const content=css.match(/#sc\.dk \.bd>\*\{([^}]+)\}/)?.[1];
  const gallery=css.match(/#sc\.dk \.bd>\.gr3\{([^}]+)\}/)?.[1];
  assert.match(content,/max-width:780px/);
  assert.match(content,/margin-left:auto;margin-right:auto/);
  assert.ok(gallery);
  assert.doesNotMatch(gallery,/(?:^|;)(?:max-width|width|margin(?:-left|-right)?):/);
  assert.match(gallery,/grid-template-columns:repeat\(auto-fill,minmax\(108px,1fr\)\)/);
  assert.match(css,/(?:^|\n)\.gr3\{display:grid;grid-template-columns:repeat\(3,1fr\);gap:2px;margin:0 -16px\}/);
});

test('the photo grid and its tabs share the page content container, and photos have no search box',async()=>{
  const app=await fixture().open();await app.seg('ph');
  const grid=app.node('.gr3'),search=app.node('[data-live-search]'),tabs=app.node('.sg');
  assert.ok(grid);assert.equal(search,null);assert.ok(tabs);
  assert.ok(grid.parentElement.classList.contains('bd'));
  assert.equal(grid.parentElement,tabs.parentElement);
  assert.equal(grid.querySelectorAll('.ti').length,1);
  app.close();
});

for(const kind of ['files'])test(kind+' search encodes q, resets first page, carries the same query and revision for more',async()=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page(route.includes('photo-library')?[photo('item.jpg')]:[file('item.txt')],{next:'1',total:2})}).open();
  if(kind==='files')await app.files(arg('com.example.Alpha','资料 & notes'));else await app.seg('ph');
  await app.query('中文 & + / ? "<tag>');
  let u=url(app);assert.equal(u.searchParams.get('category'),kind==='files'?'apps':'photos');assert.equal(u.searchParams.get('q'),'中文 & + / ? "<tag>');assert.equal(u.searchParams.has('after'),false);assert.equal(u.searchParams.has('revision'),false);assert.equal(u.searchParams.has('refresh'),false);assert.equal(app.node('script'),null);
  if(kind==='files'){assert.equal(u.searchParams.get('app'),'com.example.Alpha');assert.equal(u.searchParams.get('path'),'资料 & notes');}else assert.equal(u.searchParams.get('album'),'all');
  await app.act(kind==='files'?'fmore':'more');u=url(app);assert.equal(u.searchParams.get('after'),'1');assert.equal(u.searchParams.get('revision'),REV);assert.equal(u.searchParams.get('q'),'中文 & + / ? "<tag>');assert.equal(app.SC.querySelectorAll(kind==='files'?'.rw':'.ti').length,2);app.close();
});
for(const kind of ['files'])test(kind+' root queries, bounded input, clear and refresh always start on first page',async()=>{
  const app=await fixture().open();if(kind==='files')await app.files(arg());else await app.seg('ph');
  assert.equal(url(app).searchParams.get(kind==='files'?'path':'album'),kind==='files'?'':'all');assert.equal(url(app).searchParams.get('q'),'');assert.equal(app.node('[data-live-query]').getAttribute('maxlength'),'256');
  await app.query('x'.repeat(300));assert.equal(url(app).searchParams.get('q').length,256);
  await app.act(kind==='files'?'frefresh':'lrefresh');assert.equal(url(app).searchParams.get('q').length,256);assert.equal(url(app).searchParams.get('refresh'),kind==='ph'?'1':null);assert.equal(url(app).searchParams.has('after'),false);assert.equal(url(app).searchParams.has('revision'),false);
  await app.clear();assert.equal(url(app).searchParams.get('q'),'');assert.equal(url(app).searchParams.has('refresh'),false);assert.equal(app.node('[data-live-query]').value,'');app.close();
});
test('photo refresh=1 is never propagated to more or album switches',async()=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([photo()],{next:'1',total:2,albums:[{id:'DCIM/100APPLE',title:'100APPLE'}]})}).open();await app.seg('ph');await app.act('lrefresh');assert.equal(url(app).searchParams.get('refresh'),'1');await app.act('more');assert.equal(url(app).searchParams.has('refresh'),false);
  app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();assert.equal(url(app).searchParams.get('album'),'videos');assert.equal(url(app).searchParams.get('q'),'');assert.equal(url(app).searchParams.has('after'),false);assert.equal(url(app).searchParams.has('revision'),false);assert.equal(url(app).searchParams.has('refresh'),false);app.close();
});
test('App filtering is local, case-insensitive name/id search; clear and explicit refresh retain icon markup',async()=>{
  let reads=0;const app=await fixture({get:route=>route.includes('/apps?')?{items:++reads===1?apps:[...apps,{id:'com.example.New',name:'New'}]}:{fields:{}}}).open();await app.seg('app');const count=app.gets.length;
  await app.query('alpha');assert.equal(app.gets.length,count);assert.ok(app.text().includes('Alpha <&>'));assert.ok(!app.text().includes('备忘录 Beta'));assert.equal(app.SC.querySelectorAll('[data-app-icon]').length,1);
  await app.query('COM.EXAMPLE.BETA');assert.equal(app.gets.length,count);assert.ok(app.text().includes('备忘录 Beta'));await app.query('missing');assert.ok(app.text().includes('没有匹配结果'));await app.clear();assert.equal(app.gets.length,count);assert.equal(app.SC.querySelectorAll('[data-app-icon]').length,2);
  await app.act('lrefresh');assert.equal(reads,2);assert.ok(app.text().includes('New'));assert.deepEqual([...url(app).searchParams.keys()],['category']);app.close();
});
test('typing in the App field filters at once, by pinyin too, and keeps the field, its focus and the icons',async()=>{
  const icons=[],app=await fixture({iconFetch:async route=>{icons.push(String(route));return new Response(new Uint8Array([1]),{headers:{'Content-Type':'image/png'}});}}).open();await app.seg('app');
  const input=app.node('[data-live-query]'),count=app.gets.length,draws=app.effects.filter(effect=>effect[0]==='draw').length;
  const type=async value=>{input.focus();input.value=value;input.oninput();await tick();};
  const shown=()=>app.SC.querySelectorAll('[data-app-icon]').map(node=>node.dataset.appIcon);
  await type('bwl');assert.deepEqual(shown(),['com.example.Beta']);assert.ok(!app.text().includes('Alpha <&>'));
  await type('beiwang');assert.deepEqual(shown(),['com.example.Beta']);
  await type('alp');assert.deepEqual(shown(),['com.example.Alpha']);
  await type('nothing here');assert.deepEqual(shown(),[]);assert.ok(app.text().includes('没有匹配结果'));
  assert.equal(app.node('[data-live-clear]').hidden,false);
  await app.clear();assert.deepEqual(shown(),['com.example.Alpha','com.example.Beta']);assert.equal(input.value,'');assert.equal(app.node('[data-live-clear]').hidden,true);
  assert.equal(app.node('[data-live-query]'),input);assert.equal(document.activeElement,input);assert.equal(app.gets.length,count);
  assert.equal(app.effects.filter(effect=>effect[0]==='draw').length,draws);
  await type('beta');input.blur();app.poll();assert.equal(app.node('[data-live-query]').value,'beta');assert.deepEqual(shown(),['com.example.Beta']);app.close();
});
test('each directory keeps its own query, restored search draft and first-page cache',async()=>{
  const app=await fixture().open(),root=arg(),child=arg('com.example.Alpha','nested');await app.files(root);await app.query('root search');await app.files(child);assert.equal(url(app).searchParams.get('q'),'');await app.query('child search');const reads=app.gets.length;
  await app.files(root);assert.equal(app.gets.length,reads);assert.equal(app.node('[data-live-query]').value,'root search');await app.act('frefresh');assert.equal(url(app).searchParams.get('q'),'root search');assert.equal(url(app).searchParams.get('path'),'');await app.files(child);assert.equal(app.node('[data-live-query]').value,'child search');app.close();
});
for(const kind of ['app','files'])test(kind+' draft typing is not redrawn or searched by polling',async()=>{
  const app=await fixture().open();if(kind==='files')await app.files(arg());else await app.seg(kind);
  const input=app.node('[data-live-query]'),reads=app.gets.length;input.focus();input.value='unfinished typing';input.oninput();for(let i=0;i<3;i++)app.poll();assert.equal(app.node('[data-live-query]'),input);assert.equal(input.value,'unfinished typing');assert.equal(document.activeElement,input);assert.equal(app.gets.length,reads);input.blur();app.poll();assert.equal(app.node('[data-live-query]').value,'unfinished typing');app.close();
});
for(const kind of ['files','ph'])test(kind+' replacing the list cancels old more and ignores a late success or identity failure',async()=>{
  for(const failure of [false,true]){
    const old=deferred();const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};const u=new URL(route,origin);if(u.searchParams.has('after'))return old.promise;return page(kind==='ph'?[photo(u.searchParams.get('album')==='videos'?'new.jpg':'old.jpg')]:[file(u.searchParams.get('q')?'new.txt':'old.txt')],{next:'1',total:2});}}).open();if(kind==='files')await app.files(arg());else await app.seg('ph');
    const pending=app.act(kind==='files'?'fmore':'more');await tick();const signal=app.gets.at(-1).options.signal;if(kind==='ph')await album(app,'videos');else await app.query('new');assert.equal(signal.aborted,true);if(failure)old.reject(Object.assign(new Error('late account error'),{status:401}));else old.resolve(page(kind==='ph'?[photo('late.jpg')]:[file('late.txt')],{next:''}));await pending;
    assert.ok(app.text().includes(kind==='files'?'new.txt':'已显示 1 / 2 项'));assert.equal(app.text().includes('late'),false);assert.equal(app.SC.querySelectorAll(kind==='files'?'.rw':'.ti').length,1);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);app.close();
  }
});
for(const kind of ['files','ph'])for(const change of ['device','account','close','selection'])test(kind+' pending read cannot override '+change,async()=>{
  const late=deferred();let reads=0;const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};return ++reads===1?late.promise:page(kind==='ph'?[photo('current.jpg')]:[file('current.txt')]);}}).open();
  let pending;if(kind==='files'){pending=app.ctx.OPEN.files(arg());await tick();}else{app.ctx.A.seg('ph');await tick();}
  const signal=app.gets.at(-1).options.signal;
  if(change==='device'||change==='account'){if(change==='device')app.S.dev=OTHER;else app.S.user={id:'bob'};await app.open();if(kind==='files')await app.files(arg());else await app.seg('ph');}
  else if(change==='close')app.navigate();
  else if(kind==='files')await app.files(arg('com.example.Alpha','different'));else{app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();}
  await tick();assert.equal(signal.aborted,true);const before=app.text();late.resolve(page(kind==='ph'?[photo('late.jpg')]:[file('late.txt')]));if(pending)await pending;await tick();assert.equal(app.text(),before);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);app.close();
});
for(const kind of ['files','ph'])for(const code of ['revision_changed','live_changed','mismatched_response'])test(kind+' more '+code+' restarts first page without stale items or refresh',async()=>{
  let reads=0;const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};reads++;const u=new URL(route,origin);if(u.searchParams.has('after')){if(code==='mismatched_response')return page(kind==='ph'?[photo('stale.jpg')]:[file('stale.txt')],{revision:'d'.repeat(64)});throw Object.assign(new Error('changed'),{code});}return page(kind==='ph'?[photo(reads>1?'fresh.jpg':'old.jpg')]:[file(reads>1?'fresh.txt':'old.txt')],{next:'1',total:2});}}).open();if(kind==='files')await app.files(arg());else await app.seg('ph');if(kind==='files')await app.query('same q');await app.act(kind==='files'?'fmore':'more');assert.equal(url(app).searchParams.get('q'),kind==='files'?'same q':'');assert.equal(url(app).searchParams.has('after'),false);assert.equal(url(app).searchParams.has('revision'),false);assert.equal(url(app).searchParams.has('refresh'),false);assert.equal(app.SC.querySelectorAll(kind==='files'?'.rw':'.ti').length,1);assert.equal(app.text().includes('stale'),false);app.close();
});
for(const kind of ['files','ph'])test(kind+' first-page and more errors stay retryable and do not append results',async()=>{
  let failFirst=true,failMore=true;const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};const more=new URL(route,origin).searchParams.has('after');if(failFirst){failFirst=false;throw new Error('first unavailable');}if(more&&failMore){failMore=false;throw Object.assign(new Error('busy'),{code:'live_busy'});}return page(kind==='ph'?[photo()]:[file()],{next:more?'':'1',total:2});}}).open();if(kind==='files')await app.files(arg());else await app.seg('ph');assert.ok(app.text().includes('first unavailable'));assert.equal(!!app.node('[data-live-search]'),kind==='files');await app.act(kind==='files'?'fretry':'lretry');await app.act(kind==='files'?'fmore':'more');assert.ok(app.text().includes('手机正忙'));assert.equal(app.SC.querySelectorAll(kind==='files'?'.rw':'.ti').length,1);assert.ok(app.node('[data-a="'+(kind==='files'?'fmore':'more')+'"]'));await app.act(kind==='files'?'fmore':'more');assert.equal(app.SC.querySelectorAll(kind==='files'?'.rw':'.ti').length,2);app.close();
});
test('device information explicitly rereads and discards a late older refresh',async()=>{
  const late=deferred();let reads=0;const app=await fixture({get:()=>++reads===2?late.promise:{fields:{DeviceName:reads===1?'first':'newest'}}}).open();const pending=app.act('lrefresh');await tick();const signal=app.gets.at(-1).options.signal;await app.act('lrefresh');assert.equal(signal.aborted,true);late.resolve({fields:{DeviceName:'late'}});await pending;assert.ok(app.text().includes('newest'),JSON.stringify({text:app.text(),gets:app.gets.map(x=>x.route),effects:app.effects.map(x=>[x[0],x[1]?.stack])}));assert.equal(app.text().includes('late'),false);app.close();
});
test('native adapter forwards exact app/file/photo queries through synthetic fetch, including refresh',async()=>{
  const requests=[];const adapter=createNativeAPI({origin,fetch:async(target,options)=>{requests.push({target,options});const u=new URL(target),q=u.searchParams;if(u.pathname.endsWith('/apps'))return Response.json({state:'ready',items:apps});if(q.get('category')==='apps')return Response.json(page([file(q.has('after')?'two.txt':'one.txt')],{total:2,next:q.has('after')?'':'1'}));return Response.json(page([photo(q.has('after')?'two.jpg':'one.jpg')],{total:2,next:q.has('after')?'':'1'}));}});
  const app=await fixture({get:(route,options)=>route.endsWith('/overview')?{fields:{}}:adapter.api(route,options)}).open();await app.seg('app');await app.files(arg());await app.query('中文 & +');let u=new URL(requests.at(-1).target);assert.equal(u.pathname,`/api/devices/${DEV}/live-files/list`);assert.equal(u.searchParams.get('path'),'');assert.equal(u.searchParams.get('q'),'中文 & +');assert.equal(requests.at(-1).options.redirect,'error');await app.act('fmore');u=new URL(requests.at(-1).target);assert.equal(u.searchParams.get('after'),'1');assert.equal(u.searchParams.get('revision'),REV);assert.equal(u.searchParams.get('q'),'中文 & +');
  await app.open();await app.seg('ph');await app.act('lrefresh');u=new URL(requests.at(-1).target);assert.equal(u.pathname,`/api/devices/${DEV}/live-files/photo-library`);assert.equal(u.searchParams.get('album'),'all');assert.equal(u.searchParams.get('q'),'');assert.equal(u.searchParams.get('refresh'),'1');assert.equal(u.searchParams.has('after'),false);assert.equal(u.searchParams.has('revision'),false);await app.act('more');u=new URL(requests.at(-1).target);assert.equal(u.searchParams.get('after'),'1');assert.equal(u.searchParams.get('revision'),REV);assert.equal(u.searchParams.get('q'),'');assert.equal(u.searchParams.has('refresh'),false);app.close();
});
for(const kind of ['files'])test(kind+' limits multibyte and emoji queries to native 256-byte contract',async()=>{
  const app=await fixture().open();if(kind==='files')await app.files(arg());else await app.seg('ph');
  for(const value of ['中'.repeat(100),'😀'.repeat(100),'abc\n\u0000中文']){await app.query(value);const q=url(app).searchParams.get('q');assert.ok(new TextEncoder().encode(q).length<=256);assert.equal(q.includes('\ufffd'),false);assert.doesNotMatch(q,/[\u0000-\u001f]/);assert.equal(app.node('[data-live-query]').value,q);}app.close();
});
for(const kind of ['app','ov'])for(const change of ['device','account','generation','close'])test(kind+' late identity failure is ignored after '+change,async()=>{
  const late=deferred();let reads=0;const app=fixture({get:route=>{if(kind==='app'&&route.endsWith('/overview'))return {fields:{}};if(++reads===1)return late.promise;return kind==='app'?{items:apps}:{fields:{DeviceName:'replacement'}};}});
  let pending;if(kind==='app'){await app.open();app.ctx.A.seg('app');await tick();}else{pending=app.ctx.OPEN.live();await tick();}
  const signal=app.gets.at(-1).options.signal;
  if(change==='close')app.navigate();else{if(change==='device')app.S.dev=OTHER;else if(change==='account')app.S.user={id:'bob'};else app.S.identityGeneration=1;await app.open();if(kind==='app')await app.seg('app');}
  await tick();assert.equal(signal.aborted,true);const before=app.text();late.reject(Object.assign(new Error('old unauthorized'),{status:401}));if(pending)await pending;await tick();assert.equal(app.text(),before);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);app.close();
});
const png=()=>new Uint8Array(Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+j5XcAAAAASUVORK5CYII=','base64'));
test('existing icon reader remains serial, identity-scoped and cached across filtering/refresh',async()=>{
  let active=0,max=0;const requests=[];const app=await fixture({connected:true,iconFetch:async(target,options)=>{requests.push({target,options});active++;max=Math.max(max,active);await tick();active--;return new Response(png(),{headers:{'content-type':'image/png'}});}}).open();await app.seg('app');for(let i=0;i<10;i++)await tick();assert.equal(requests.length,2);assert.equal(max,1);assert.equal(app.SC.querySelectorAll('.live-app-icon.loaded').length,2);
  await app.query('alpha');await app.clear();await app.act('lrefresh');for(let i=0;i<3;i++)await tick();assert.equal(requests.length,2);assert.equal(app.SC.querySelectorAll('.live-app-icon.loaded').length,2);app.S.user={id:'bob'};await app.open();await app.seg('app');for(let i=0;i<8;i++)await tick();assert.equal(requests.length,4);app.close();
});
test('filtering away an in-flight icon permits it to be read again after clear',async()=>{
  const late=deferred(),requests=[];const app=await fixture({connected:true,iconFetch:async(target)=>{requests.push(new URL(target).searchParams.get('app'));return requests.length===1?late.promise:new Response(png(),{headers:{'content-type':'image/png'}});}}).open();await app.seg('app');assert.equal(requests[0],apps[0].id);await app.query('Beta');late.resolve(new Response(png(),{headers:{'content-type':'image/png'}}));for(let i=0;i<8;i++)await tick();await app.clear();for(let i=0;i<8;i++)await tick();assert.deepEqual(requests,[apps[0].id,apps[1].id,apps[0].id]);assert.equal(app.SC.querySelectorAll('.live-app-icon.loaded').length,2);app.close();
});
test('icon 409 does not retry-loop; a departed identity cannot paint a late icon',async()=>{
  let calls=0;const app=await fixture({connected:true,iconFetch:async()=>{calls++;return Response.json({code:'busy'},{status:409});}}).open();await app.seg('app');for(let i=0;i<3;i++)await tick();assert.equal(calls,1);assert.equal(app.SC.querySelectorAll('.live-app-icon.loaded').length,0);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);app.close();
  const late=deferred();let signal;const other=await fixture({connected:true,iconFetch:async(_target,options)=>{signal=options.signal;return late.promise;}}).open();await other.seg('app');assert.ok(signal);other.S.dev=OTHER;await other.open();assert.equal(signal.aborted,true);late.resolve(new Response(png(),{headers:{'content-type':'image/png'}}));for(let i=0;i<4;i++)await tick();assert.equal(other.SC.querySelectorAll('.live-app-icon.loaded').length,0);other.close();
});
const folderLink=app=>app.node('[data-folder-download]');
const folderClick=link=>{let blocked=false;link.onclick({preventDefault(){blocked=true;}});return blocked;};
const folderDisabled=link=>{assert.ok(link);assert.equal(link.hidden,true);assert.equal(link.style.display,'none','inline hiding must override the existing a.bt display rule');assert.equal(link.getAttribute('href'),null);assert.equal(folderClick(link),true);};
for(const path of ['', '资料 & + ?#% "export"/子目录'])test('live folder download is an encoded native navigation without search/pagination: '+path,async test=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([file()],{next:'1',total:2})}).open();test.after(app.close);
  const id='com.example.Shared_App-1';await app.files(arg(id,path));
  function check(){const link=folderLink(app),u=new URL(link.getAttribute('href'),origin);assert.equal(link.tagName,'A');assert.equal(link.getAttribute('download'),'');assert.equal(link.getAttribute('aria-label'),'下载文件夹');assert.equal(link.getAttribute('title'),'下载文件夹');assert.equal(link.textContent,'');assert.equal(link.hidden,false);assert.equal(u.pathname,`/api/devices/${DEV}/live-files/folder-download`);assert.deepEqual(Object.fromEntries(u.searchParams),{category:'apps',app:id,path,revision:REV});assert.equal(u.hash,'');assert.equal(folderClick(link),false);return link.getAttribute('href');}
  const href=check();await app.query('search & q=bad');assert.equal(check(),href);await app.act('fmore');assert.equal(check(),href);
  const requests=app.gets.length;check();assert.equal(app.gets.length,requests);assert.equal(app.effects.some(effect=>effect[0]==='toast'),false);
});
test('live child-folder download reads that folder revision first, then hands exactly one archive URL to the browser',async test=>{
  const child={name:'子目录 & +',path:'子目录 & +',kind:'directory'},childRevision='e'.repeat(64),id='com.example.Alpha',lists=[];
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};const u=new URL(route,origin);lists.push(u);return u.searchParams.get('path')===child.path?page([file('in.txt')],{revision:childRevision}):page([child,file()]);}}).open();test.after(app.close);await app.files(arg(id));
  const clicked=[],create=app.document.createElement;app.document.createElement=tag=>{const node=create(tag);if(tag==='a')node.click=()=>clicked.push(node);return node;};
  const button=app.node('[data-dir-download]'),before=lists.length;assert.equal(app.node('.bd').querySelectorAll('[data-dir-download]').length,1);
  await button.onclick();await tick();
  assert.equal(lists.length,before+1);assert.equal(lists.at(-1).pathname,`/devices/${DEV}/live-files/list`);assert.deepEqual(Object.fromEntries(lists.at(-1).searchParams),{category:'apps',app:id,path:child.path,q:''});
  assert.equal(clicked.length,1);const target=new URL(clicked[0].getAttribute('href'),origin);assert.equal(clicked[0].getAttribute('download'),'');assert.equal(clicked[0].isConnected,false);
  assert.equal(target.pathname,`/api/devices/${DEV}/live-files/folder-download`);assert.deepEqual(Object.fromEntries(target.searchParams),{category:'apps',app:id,path:child.path,revision:childRevision});
  assert.equal(button.disabled,false);assert.ok(app.effects.some(effect=>effect[0]==='toast'&&String(effect[1]).includes('已开始下载')));assert.equal(app.S.st.at(-1).arg,arg(id));
});
for(const [label,reply] of [['an unknown revision',()=>page([],{revision:''})],['a busy phone',()=>{throw Object.assign(new Error('busy'),{status:409,code:'live_busy'});}]])test('live child-folder download hands nothing to the browser after '+label,async test=>{
  const child={name:'子目录',path:'子目录',kind:'directory'};
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};return new URL(route,origin).searchParams.get('path')===child.path?reply():page([child]);}}).open();test.after(app.close);await app.files(arg());
  const clicked=[],create=app.document.createElement;app.document.createElement=tag=>{const node=create(tag);if(tag==='a')node.click=()=>clicked.push(node);return node;};
  const button=app.node('[data-dir-download]');await button.onclick();await tick();
  assert.equal(clicked.length,0);assert.equal(button.disabled,false);assert.ok(app.effects.some(effect=>effect[0]==='toast'&&!String(effect[1]).includes('已开始下载')));
});
for(const path of ['', 'empty folder'])test('live successfully loaded empty directory still exposes folder download: '+path,async test=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([])}).open();test.after(app.close);await app.files(arg('com.example.Alpha',path));
  assert.ok(app.text().includes('这个文件夹是空的。'));assert.equal(folderLink(app).hidden,false);assert.equal(folderClick(folderLink(app)),false);
  await app.query('no match');assert.ok(app.text().includes('没有匹配结果'));assert.equal(folderLink(app).hidden,false);assert.equal(new URL(folderLink(app).getAttribute('href'),origin).searchParams.get('path'),path);
});
test('live all-app and photo views have no folder link; directory rows and single-file fl downloads remain unchanged',async test=>{
  const child='子文件夹 & +',id='com.example.Alpha',items=[{name:child,path:child,kind:'directory'},file('one.txt')];
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:route.includes('/apps?')?{items:apps}:route.includes('photo-library')?page([photo()]):page(items)}).open();test.after(app.close);
  assert.equal(folderLink(app),null);await app.seg('app');assert.equal(folderLink(app),null);await app.seg('ph');assert.equal(folderLink(app),null);
  await app.files(arg(id));const rows=app.node('.gp').parentElement.querySelectorAll('.rw');assert.equal(rows.length,2);
  assert.equal(rows[0].querySelector('button').getAttribute('data-a'),'go:files:'+arg(id,child));assert.equal(rows[1].getAttribute('data-a'),null);assert.equal(rows[1].querySelector('button').getAttribute('data-a'),'fl:1');
  app.ctx.A.fl('1');const single=new URL(app.SC.querySelector('.shw').querySelector('a').getAttribute('href'),origin);
  assert.equal(single.pathname,`/api/devices/${DEV}/live-files/download`);assert.deepEqual(Object.fromEntries(single.searchParams),{category:'apps',app:id,path:'one.txt'});
  app.SC.querySelector('[data-no]').onclick();await app.files(arg(id,child));assert.equal(new URL(folderLink(app).getAttribute('href'),origin).searchParams.get('path'),child);
});
for(const change of ['device','account','generation','logout','frame','arg','tab','detach','out','pagehide'])test('live folder click rejects '+change+' before observers or redraw',async test=>{
  const app=await fixture().open();test.after(app.close);await app.files(arg());const link=folderLink(app),pageNode=app.SC.querySelectorAll(':scope>.pg:not(.out)').at(-1);
  if(change==='device')app.S.dev=OTHER;if(change==='account')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration=1;if(change==='logout')app.S.user=null;
  if(change==='frame')app.S.st=[{...app.S.st.at(-1)}];if(change==='arg')app.S.st.at(-1).arg=arg('com.example.Beta');if(change==='tab')app.S.tab='other';
  if(change==='detach')pageNode.remove();if(change==='out')pageNode.classList.add('out');if(change==='pagehide')app.close();
  folderDisabledAfterClick(link);await tick();folderDisabled(link);
});
function folderDisabledAfterClick(link){assert.equal(folderClick(link),true);assert.equal(link.hidden,true);assert.equal(link.getAttribute('href'),null);}
for(const revision of ['',undefined,null,'invalid',7])test('live folder unknown revision never enables download: '+revision,async test=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([],{revision})}).open();test.after(app.close);await app.files(arg());folderDisabled(folderLink(app));
});
for(const failure of [false,true])test('live folder initial loading cannot download and late '+(failure?'failure':'success')+' cannot revive old identity',async test=>{
  const pending=deferred(),app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:pending.promise}).open();test.after(app.close);
  const read=app.files(arg());await tick();const link=folderLink(app);folderDisabled(link);app.S.identityGeneration=1;
  if(failure)pending.reject(Object.assign(new Error('old identity'),{status:401}));else pending.resolve(page([]));await read;folderDisabled(link);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);
});
for(const more of [false,true])test('live folder '+(more?'pagination':'refresh')+' revokes old href during load and replaces observed revision only after success',async test=>{
  let hold=false;const pending=deferred(),app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:hold?pending.promise:page([file()],{next:'1',total:2})}).open();test.after(app.close);await app.files(arg());
  const old=folderLink(app);hold=true;const read=app.act(more?'fmore':'frefresh');await tick();folderDisabled(old);folderDisabled(folderLink(app));
  pending.resolve(page([file('new.txt')],{revision:more?REV:'d'.repeat(64)}));await read;const fresh=folderLink(app);assert.equal(fresh.hidden,false);assert.equal(folderClick(fresh),false);
  assert.equal(new URL(fresh.getAttribute('href'),origin).searchParams.get('revision'),more?REV:'d'.repeat(64));folderDisabled(old);
});
for(const code of ['live_busy','revision_changed','identity','unavailable'])test('live folder '+code+' does not retain a stale download during error or restart',async test=>{
  let reads=0;const restart=deferred(),app=await fixture({get:route=>{
    if(route.endsWith('/overview'))return {fields:{}};
    if(++reads===1)return page([file()],{next:'1',total:2});
    if(reads===2)throw Object.assign(new Error('unavailable'),{code,status:code==='identity'?401:409});
    return restart.promise;
  }}).open();test.after(app.close);await app.files(arg());const old=folderLink(app),read=app.act('fmore');await tick();folderDisabled(old);folderDisabled(folderLink(app));
  if(code==='revision_changed'){assert.equal(url(app).searchParams.has('after'),false);restart.resolve(page([],{revision:'d'.repeat(64)}));}
  await read;if(code==='revision_changed'){assert.equal(folderClick(folderLink(app)),false);assert.equal(new URL(folderLink(app).getAttribute('href'),origin).searchParams.get('revision'),'d'.repeat(64));}else folderDisabled(folderLink(app));
});
test('live folder loading protection survives focus-suppressed redraw and unchanged cached page renders',async test=>{
  let hold=false;const pending=deferred(),app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:hold?pending.promise:page([])}).open();test.after(app.close);await app.files(arg());
  const link=folderLink(app);app.node('[data-live-query]').focus();hold=true;const read=app.ctx.A.frefresh();await tick();assert.equal(folderLink(app),link);folderDisabled(link);
  pending.resolve(page([]));await read;assert.equal(folderLink(app),link);assert.equal(link.hidden,false);assert.equal(folderClick(link),false);
  app.document.activeElement.blur();app.poll();assert.equal(folderLink(app),link);assert.equal(folderClick(link),false);
  app.navigate('files',arg());assert.equal(folderClick(folderLink(app)),false);folderDisabled(link);
});

// Only the one-second list poll uses this clock; media/icon timers stay independent.
function pollClock(test){
  const timers=new Map(),timeout=globalThis.setTimeout,clear=globalThis.clearTimeout;let now=0;
  test.mock.method(globalThis,'setTimeout',(fn,delay,...args)=>{
    if(delay!==1000)return timeout(fn,delay,...args);
    const id={};timers.set(id,{at:now+delay,fn,args});return id;
  });
  test.mock.method(globalThis,'clearTimeout',id=>{if(!timers.delete(id))clear(id);});
  return {get pending(){return timers.size;},async advance(ms=1000){now+=ms;for(const [id,item] of [...timers])if(item.at<=now){timers.delete(id);item.fn(...item.args);}await tick();await tick();}};
}
const loading=route=>{const u=new URL(route,origin),q=u.searchParams;return {state:'loading',udid:u.pathname.split('/')[2],category:q.get('category'),app:q.get('app')||'',path:q.get('path')||'',prepare:'a1'};};
const readyList=(kind,name='current')=>kind==='app'?{state:'ready',items:[{id:'com.example.'+name,name}]}:page(kind==='ph'?[photo(name+'.jpg')]:[file(name+'.txt')]);
const startList=(app,kind)=>kind==='files'?app.files(arg()):app.seg(kind);

for(const kind of ['ph','app','files'])test(kind+' synthetic HTTP 202 polls once per second while hidden, then paints ready without another click',async test=>{
  const clock=pollClock(test),requests=[];let reads=0;
  const adapter=createNativeAPI({origin,fetch:async(target,options)=>{
    requests.push({target,options});const route=new URL(target).pathname.replace(/^\/api\//,'')+new URL(target).search;
    return ++reads<=2?Response.json(loading(route),{status:202}):Response.json(readyList(kind));
  }});
  const app=await fixture({get:(route,options)=>route.endsWith('/overview')?{fields:{}}:adapter.api(route,options)}).open();test.after(app.close);
  const pending=startList(app,kind);await tick();await tick();assert.equal(reads,1);
  assert.ok(app.node('[role="status"]'));if(kind==='ph')assert.equal(app.node('[data-live-query]'),null);else{assert.ok(app.node('[data-live-query]'));assert.equal(app.node('[data-live-query]').disabled,false);}
  assert.equal(app.text().includes('没有'),false);assert.equal(clock.pending,1);
  visibility(app,true);await clock.advance(999);assert.equal(reads,1);await clock.advance(1);assert.equal(reads,2);assert.equal(clock.pending,1);
  await clock.advance();await pending;assert.equal(reads,3);assert.equal(clock.pending,0);assert.equal(app.node('[role="status"]'),null);
  if(kind!=='ph')assert.equal(app.node('[data-live-query]').value,'');assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);
  if(kind==='ph')assert.equal(app.node('.ti').getAttribute('aria-label'),'current.jpg');else assert.ok(app.text().includes('current'));
  assert.ok(requests.every(request=>request.options.method==='GET'&&!request.options.signal.aborted));
  assert.equal(new URL(requests[0].target).searchParams.has('prepare'),false);
  assert.ok(requests.slice(1).every(request=>new URL(request.target).searchParams.get('prepare')==='a1'));
  const polls=app.gets.filter(call=>!call.route.endsWith('/overview'));assert.ok(polls.every(call=>call.options.signal===polls[0].options.signal));visibility(app,false);
});

for(const kind of ['ph','files'])test(kind+' native 90-item pages paint after loading and more appends the next 90 without a forced refresh',async test=>{
  const clock=pollClock(test),seen=new Set(),requests=[];
  const adapter=createNativeAPI({origin,fetch:async target=>{
    const u=new URL(target),offset=Number(u.searchParams.get('after')||0),route=u.pathname.replace(/^\/api\//,'')+u.search;requests.push(u);
    if(!seen.has(offset)){seen.add(offset);return Response.json(loading(route),{status:202});}
    const items=Array.from({length:90},(_,i)=>kind==='ph'?photo(`image-${offset+i}.jpg`):file(`file-${offset+i}.txt`));
    return Response.json(page(items,{total:180,next:offset?'':'90'}));
  }});
  const app=await fixture({get:(route,options)=>route.endsWith('/overview')?{fields:{}}:adapter.api(route,options)}).open();test.after(app.close);
  const first=startList(app,kind);await tick();await clock.advance();await first;assert.equal(app.SC.querySelectorAll(kind==='ph'?'.ti':'.live-file-row').length,90);
  const next=app.act(kind==='ph'?'more':'fmore');await tick();assert.equal(app.SC.querySelectorAll(kind==='ph'?'.ti':'.live-file-row').length,90);await clock.advance();await next;
  assert.equal(app.SC.querySelectorAll(kind==='ph'?'.ti':'.live-file-row').length,180);assert.equal(app.node(`[data-a="${kind==='ph'?'more':'fmore'}"]`),null);
  assert.equal(requests.length,4);assert.equal(requests[2].searchParams.has('prepare'),false);requests[2].searchParams.set('prepare','a1');assert.equal(requests[2].search,requests[3].search);assert.equal(requests[2].searchParams.get('after'),'90');assert.equal(requests[2].searchParams.get('revision'),REV);assert.ok(requests.every(u=>!u.searchParams.has('refresh')));
});

for(const field of ['udid','category','app','path'])test('mismatched loading '+field+' fails closed through the native adapter instead of polling another source',async test=>{
  const clock=pollClock(test);let reads=0;
  const adapter=createNativeAPI({origin,fetch:async target=>{reads++;const u=new URL(target),value=loading(u.pathname.replace(/^\/api\//,'')+u.search);value[field]=field==='udid'?OTHER:'wrong-source';return Response.json(value,{status:202});}});
  const app=await fixture({get:(route,options)=>route.endsWith('/overview')?{fields:{}}:adapter.api(route,options)}).open();test.after(app.close);await app.files(arg());
  assert.equal(reads,1);assert.equal(clock.pending,0);assert.ok(app.text().includes('暂时读不到文件'));folderDisabled(folderLink(app));await clock.advance(5000);assert.equal(reads,1);
});

for(const kind of ['ph','files'])test(kind+' polling preserves selection, query, cursor and revision; photo refresh is sent only once',async test=>{
  const clock=pollClock(test);let hold=false,reads=0;
  const app=await fixture({get:route=>{
    if(route.endsWith('/overview'))return {fields:{}};
    if(hold&&++reads<3)return loading(route);
    return page(kind==='ph'?[photo()]:[file()],{next:'90',total:180});
  }}).open();test.after(app.close);await startList(app,kind);if(kind==='files')await app.query('中文 & + ? /');
  if(kind==='ph'){app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();}
  const before=app.gets.length;hold=true;const refreshing=app.act(kind==='ph'?'lrefresh':'frefresh');await tick();
  await clock.advance();await clock.advance();await refreshing;
  const refreshRequests=app.gets.slice(before).map(call=>new URL(call.route,origin));assert.equal(refreshRequests.length,3);
  const first=new URLSearchParams(refreshRequests[0].search);assert.equal(first.get('refresh'),kind==='ph'?'1':null);assert.equal(first.has('prepare'),false);first.delete('refresh');first.set('prepare','a1');
  for(const u of refreshRequests.slice(1)){assert.equal(u.searchParams.has('refresh'),false);assert.equal(u.searchParams.toString(),first.toString());}
  reads=0;const from=app.gets.length,more=app.act(kind==='ph'?'more':'fmore');await tick();
  assert.equal(app.node(`[data-a="${kind==='ph'?'more':'fmore'}"]`).disabled,true);
  await clock.advance();await clock.advance();await more;
  const pages=app.gets.slice(from).map(call=>new URL(call.route,origin));assert.equal(pages.length,3);assert.equal(pages[0].searchParams.has('prepare'),false);pages[0].searchParams.set('prepare','a1');assert.ok(pages.every(u=>u.search===pages[0].search));
  assert.equal(pages[0].searchParams.get('after'),'90');assert.equal(pages[0].searchParams.get('revision'),REV);assert.equal(pages[0].searchParams.get('q'),kind==='files'?'中文 & + ? /':'');assert.equal(pages[0].searchParams.has('refresh'),false);
  assert.equal(app.SC.querySelectorAll(kind==='ph'?'.ti':'.live-file-row').length,2);
  if(kind==='files')assert.equal(folderClick(folderLink(app)),false);
});

for(const kind of ['ph','app','files'])for(const code of ['network_error','aborted'])test(kind+' '+code+' permits at most three rereads and then exposes a retryable error',async test=>{
  const clock=pollClock(test);let reads=0;
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};reads++;throw Object.assign(new Error('temporary transport failure'),{code});}}).open();test.after(app.close);
  const pending=startList(app,kind);await tick();assert.equal(reads,1);
  for(let i=0;i<3;i++)await clock.advance();await pending;assert.equal(reads,4);assert.equal(clock.pending,0);assert.ok(app.text().includes('temporary transport failure'));
  assert.ok(app.node(`[data-a="${kind==='files'?'fretry':'lretry'}"]`));await clock.advance(10000);assert.equal(reads,4);
});

test('transient retries share a total budget across loading responses and never repeat refresh',async test=>{
  const clock=pollClock(test);let phase=false,reads=0;
  const app=await fixture({get:route=>{
    if(route.endsWith('/overview'))return {fields:{}};if(!phase)return page([photo()]);
    if([1,3,5].includes(++reads))throw Object.assign(new Error('lost response'),{code:reads===3?'aborted':'network_error'});
    return reads<6?loading(route):page([photo('fresh.jpg')]);
  }}).open();test.after(app.close);await app.seg('ph');phase=true;const from=app.gets.length,pending=app.act('lrefresh');await tick();
  for(let i=0;i<5;i++)await clock.advance();await pending;assert.equal(reads,6);assert.equal(clock.pending,0);assert.equal(app.node('.ti').getAttribute('aria-label'),'fresh.jpg');
  const queries=app.gets.slice(from).map(call=>new URL(call.route,origin).searchParams);assert.equal(queries[0].get('refresh'),'1');assert.ok(queries.slice(1).every(q=>!q.has('refresh')));
});

for(const kind of ['ph','app','files'])for(const status of [401,403,409])test(kind+' HTTP '+status+' is never retried even with a transient code',async test=>{
  const clock=pollClock(test);let reads=0;
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};reads++;throw Object.assign(new Error('immediate status error'),{status,code:'network_error'});}}).open();test.after(app.close);
  await startList(app,kind);await tick();assert.equal(clock.pending,0);await clock.advance(5000);assert.equal(reads,1);
  if(status===401)assert.equal(app.effects.filter(effect=>effect[0]==='fail').length,1);else assert.ok(app.text().includes('immediate status error'));
});

for(const kind of ['ph','files'])for(const change of ['query','selection','category','navigation','device','account','generation','tab','pagehide'])if(kind!=='ph'||change!=='query')test(kind+' loading poll cannot publish late success or identity failure after '+change,async test=>{
  const clock=pollClock(test),late=deferred();let reads=0;
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};if(++reads===1)return loading(route);if(reads===2)return late.promise;return readyList(kind,'replacement');}}).open();test.after(app.close);
  const pending=startList(app,kind);await tick();await clock.advance();const old=app.gets.at(-1);assert.equal(reads,2);
  if(change==='query')await app.query('replacement');
  if(change==='selection'){if(kind==='files')await app.files(arg('com.example.Alpha','child'));else{app.ctx.A.album();app.ctx.pickAlbum('videos');await tick();}}
  if(change==='category'){if(kind==='files')await app.open();else await app.seg('app');}
  if(change==='navigation')app.navigate();
  if(change==='device'||change==='account'||change==='generation'){
    if(change==='device')app.S.dev=OTHER;else if(change==='account')app.S.user={id:'bob'};else app.S.identityGeneration=1;
    await app.open();await startList(app,kind);
  }
  if(change==='tab'){app.S.tab='other';app.ctx.draw(true);}
  if(change==='pagehide')app.close();await tick();assert.equal(old.options.signal.aborted,true);
  const before=app.text(),count=reads;
  if(['account','generation','category'].includes(change))late.reject(Object.assign(new Error('late unauthorized'),{status:401}));else late.resolve(readyList(kind,'late'));
  await pending;await tick();await clock.advance(5000);assert.equal(app.text(),before);assert.equal(reads,count);assert.equal(clock.pending,0);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);
  assert.ok(app.gets.every(call=>!call.route.includes('cancel')));
});

for(const kind of ['ph','files'])test(kind+' old finally cannot clear a replacement pagination busy flag',async test=>{
  const clock=pollClock(test),old=deferred(),fresh=deferred();let mode='ready',reads=0;
  const app=await fixture({get:route=>{
    if(route.endsWith('/overview'))return {fields:{}};
    if(mode==='old')return ++reads===1?loading(route):old.promise;
    if(mode==='more')return fresh.promise;
    return page(kind==='ph'?[photo()]:[file()],{next:'1',total:2});
  }}).open();test.after(app.close);await startList(app,kind);
  mode='old';const obsolete=app.act(kind==='ph'?'lrefresh':'frefresh');await tick();await clock.advance();
  mode='ready';if(kind==='ph')await album(app,'videos');else await app.query('replacement');mode='more';const current=app.act(kind==='ph'?'more':'fmore');await tick();
  old.resolve(readyList(kind,'obsolete'));await obsolete;await tick();assert.equal(app.node(`[data-a="${kind==='ph'?'more':'fmore'}"]`).disabled,true);
  if(kind==='files'){folderDisabled(folderLink(app));folderDisabled(app.node('[data-file-download]'));}
  fresh.resolve(page(kind==='ph'?[photo('second.jpg')]:[file('second.txt')]));await current;assert.equal(app.SC.querySelectorAll(kind==='ph'?'.ti':'.live-file-row').length,2);
});

for(const change of ['category','generation','pagehide'])test('App loading selection discards late response after '+change,async test=>{
  const clock=pollClock(test),late=deferred();let reads=0;
  const app=await fixture({get:route=>route.includes('/apps?')?(++reads===1?loading(route):late.promise):{fields:{}}}).open();test.after(app.close);await app.seg('app');await clock.advance();const signal=app.gets.at(-1).options.signal;
  if(change==='category')await app.seg('ov');if(change==='generation'){app.S.identityGeneration=1;await app.open();}if(change==='pagehide')app.close();await tick();assert.equal(signal.aborted,true);
  const before=app.text();late.resolve(readyList('app','late'));await tick();await clock.advance(3000);assert.equal(app.text(),before);assert.equal(reads,2);assert.equal(app.effects.some(effect=>effect[0]==='fail'),false);
});

test('App loading keeps local search and drafts usable, then filters the ready listing by the latest query',async test=>{
  const clock=pollClock(test);let reads=0;
  const app=await fixture({get:route=>route.includes('/apps?')?(++reads===1?loading(route):{state:'ready',items:apps}):{fields:{}}}).open();test.after(app.close);await app.seg('app');
  await app.query('beta');assert.ok(app.node('[role="status"]'));assert.equal(reads,1);await clock.advance();assert.ok(app.text().includes('备忘录 Beta'));assert.equal(app.text().includes('Alpha'),false);
  await app.clear();assert.ok(app.text().includes('Alpha'));assert.equal(reads,2);
});

for(const kind of ['ph','files'])test(kind+' leaving during poll delay clears timer; re-entry rereads without server cancellation or forced refresh',async test=>{
  const clock=pollClock(test);let ready=false,reads=0;
  const app=await fixture({get:route=>{if(route.endsWith('/overview'))return {fields:{}};reads++;return ready?readyList(kind):loading(route);}}).open();test.after(app.close);
  const pending=startList(app,kind);await tick();const signal=app.gets.at(-1).options.signal;assert.equal(clock.pending,1);app.navigate();await pending;await tick();assert.equal(clock.pending,0);assert.equal(signal.aborted,true);
  await clock.advance(5000);assert.equal(reads,1);ready=true;await app.open();await startList(app,kind);assert.equal(reads,2);assert.equal(url(app).searchParams.has('refresh'),false);
  if(kind==='ph')assert.ok(app.node('.ti'));else assert.ok(app.text().includes('current.txt'));
});

const fileLink=app=>app.node('[data-file-download]');
for(const change of ['device','account','generation','logout','frame','arg','tab','detach','out','pagehide','removed'])test('inline and detail file download revalidate '+change+' on every click and revoke href',async test=>{
  const items=[file('资料 & + #%.txt')],app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page(items)}).open();test.after(app.close);await app.files(arg());const link=fileLink(app);
  const u=new URL(link.getAttribute('href'),origin);assert.equal(u.pathname,`/api/devices/${DEV}/live-files/download`);assert.deepEqual(Object.fromEntries(u.searchParams),{category:'apps',app:'com.example.Alpha',path:items[0].path});assert.equal(folderClick(link),false);
  app.ctx.A.fl('0');const detail=app.SC.querySelector('.shw').querySelector('a');assert.equal(detail.getAttribute('href'),link.getAttribute('href'));app.poll();assert.equal(detail.getAttribute('href'),link.getAttribute('href'));
  if(change==='device')app.S.dev=OTHER;if(change==='account')app.S.user={id:'bob'};if(change==='generation')app.S.identityGeneration=1;if(change==='logout')app.S.user=null;
  if(change==='frame')app.S.st=[{...app.S.st.at(-1)}];if(change==='arg')app.S.st.at(-1).arg=arg('com.example.Beta');if(change==='tab')app.S.tab='other';
  const pageNode=app.SC.querySelectorAll(':scope>.pg:not(.out)').at(-1);if(change==='detach')pageNode.remove();if(change==='out')pageNode.classList.add('out');if(change==='pagehide')app.close();if(change==='removed')items.splice(0,1);
  folderDisabledAfterClick(link);folderDisabledAfterClick(detail);await tick();folderDisabled(link);folderDisabled(detail);
});

for(const outcome of ['ready','error','revision'])test('inline downloads remain disabled for stale rows after focus-suppressed '+outcome,async test=>{
  const pending=deferred(),items=[file()];let hold=false;
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:hold?pending.promise:page(items)}).open();test.after(app.close);await app.files(arg());
  const link=fileLink(app);app.node('[data-live-query]').focus();hold=true;const read=app.ctx.A.frefresh();await tick();assert.equal(fileLink(app),link);folderDisabled(link);
  if(outcome==='error')pending.reject(new Error('directory unavailable'));else pending.resolve(page(outcome==='revision'?items:[file('new.txt')],{revision:outcome==='revision'?'d'.repeat(64):REV}));
  await read;folderDisabled(link);if(outcome!=='error')assert.equal(folderClick(folderLink(app)),false);
});

for(const revision of ['',null,'invalid'])test('inline file download rejects unknown directory revision: '+revision,async test=>{
  const app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([file()],{revision})}).open();test.after(app.close);await app.files(arg());folderDisabled(fileLink(app));app.ctx.A.fl('0');folderDisabled(app.SC.querySelector('.shw').querySelector('a'));
});

test('live compact rows keep search and folder download together, sibling file actions, full detail names and no child-folder URL',async test=>{
  const name='超长文件名<&>"'.repeat(40)+'.txt',child={name:'子目录',path:'子目录',kind:'directory'},app=await fixture({get:route=>route.endsWith('/overview')?{fields:{}}:page([child,file(name)])}).open();test.after(app.close);await app.files(arg());
  const toolbar=app.node('.live-files-toolbar'),search=app.node('[data-live-search]'),folder=folderLink(app);assert.equal(search.parentElement,toolbar);assert.equal(folder.parentElement,toolbar);assert.equal(search.contains(folder),false);assert.equal(folder.classList.contains('bt'),false);assert.ok(folder.querySelector('[data-fixture-icon="dl"]'));
  const rows=app.node('.bd').querySelectorAll('.live-file-row');assert.equal(rows.length,2);assert.equal(rows[0].tagName,'DIV');assert.equal(rows[0].querySelector('a'),null);assert.equal(rows[0].querySelector('button').getAttribute('data-a'),'go:files:'+arg('com.example.Alpha','子目录'));assert.equal(rows[0].querySelector('[data-dir-download]').tagName,'BUTTON');assert.equal(rows[0].querySelector('[data-dir-download]').getAttribute('aria-label'),'下载文件夹 子目录');
  const button=rows[1].querySelector('button'),link=rows[1].querySelector('a');assert.equal(rows[1].tagName,'DIV');assert.equal(rows[1].getAttribute('data-a'),null);assert.equal(button.parentElement,link.parentElement);assert.equal(button.querySelector('a'),null);assert.equal(link.querySelector('button'),null);
  assert.equal(link.getAttribute('aria-label'),'下载 '+name);assert.equal(link.getAttribute('title'),'下载 '+name);assert.equal(rows[1].querySelector('.live-file-name').textContent,name);assert.equal(rows[1].querySelector('[data-fixture-icon="doc"]').getAttribute('width'),'24');assert.equal(link.hidden,false);
  app.ctx.A.fl('1');const detail=app.SC.querySelector('.shw');assert.equal(detail.querySelector('h3').textContent,name);assert.equal(detail.querySelector('script'),null);assert.equal(detail.querySelector('a').getAttribute('href'),link.getAttribute('href'));
  assert.equal(app.node('.bd').querySelectorAll('[data-folder-download]').length,1);assert.equal(new URL(folder.getAttribute('href'),origin).searchParams.get('path'),'');
  const css=await readFile(new URL('../webui/css/app.css',import.meta.url),'utf8'),host=await readFile(new URL('../webui/js/app.js',import.meta.url),'utf8');
  assert.match(host,/dl:'<path/);assert.match(host,/chev:'<path/);
  assert.match(css,/\.live-files-toolbar\{display:flex;align-items:center;/);assert.match(css,/\.rw\.live-file-row\{min-height:44px;/);
  assert.match(css,/\.live-file-open\{[^}]*gap:12px;[^}]*min-width:0;min-height:44px;/);assert.match(css,/\.live-file-kind\{[^}]*width:24px;height:24px;/);
  assert.match(css,/\.live-file-download\{display:grid;[^}]*width:44px;min-height:44px;[^}]*color:var\(--bl\)/);
  assert.match(css,/\.live-file-name,\.live-file-label small\{[^}]*overflow:hidden;text-overflow:ellipsis;white-space:nowrap/);assert.match(css,/\.live-file-detail-name\{overflow-wrap:anywhere\}/);
  assert.doesNotMatch(css,/[^{}]*(?:hover|\.dk)[^{}]*\.live-file-download[^{}]*\{/);assert.doesNotMatch(css,/\.live-read-status\{[^}]*(?:position|z-index):/);
});

test('implementation stays within live region and does not import classic UI or change icon protocol',async()=>{
  const source=await readFile(new URL('../webui/js/more.js',import.meta.url),'utf8'),region=source.slice(source.indexOf('  // 查看手机'),source.indexOf('  // 日志与诊断'));
  assert.doesNotMatch(region,/classic|app\.js|mutate\(|encryptionOperation|readFileSync|ssh|refresh.*query\.set\('after'/);
  assert.match(region,/s\.retryAt=Date\.now\(\)\+30000/);assert.match(region,/appIconCapacity=64/);assert.match(region,/appIconTTL=10\*60\*1000/);assert.match(region,/input\.blur\(\)/);assert.doesNotMatch(region,/draw\(true\).*oninput/);
});
