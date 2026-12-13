import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {pathToFileURL} from 'node:url';

const webui=process.env.FOLDER_PICKER_WEBUI?pathToFileURL(process.env.FOLDER_PICKER_WEBUI.replace(/[/\\]+$/,'')+'/'):new URL('../webui/',import.meta.url);
const {escapeHTML,bytes}=await import(new URL('js/ui.js',webui));
const {t}=await import(new URL('js/i18n.js',webui));
globalThis.window={location:{origin:'http://fixture.invalid'}};
globalThis.fetch=async()=>{throw new Error('Network access is forbidden in offline folder picker tests')};
const {install}=await import(new URL('js/more.js',webui));

// Offline DOM/transport fixtures only. Execute the real more.js folder picker;
// no NAS, fetch or persistence writes.
const DEVICE='a'.repeat(40);
const settle=async()=>{for(let i=0;i<6;i++)await new Promise(resolve=>setImmediate(resolve))};
const decode=text=>text.replace(/&(?:amp|lt|gt|quot|#39);/g,value=>({'&amp;':'&','&lt;':'<','&gt;':'>','&quot;':'"','&#39;':"'"}[value]));

function dom(){
  let document;
  class Element{
    constructor(tag='div'){
      this.tagName=tag.toUpperCase();this.attrs={};this.children=[];this.parentElement=null;this.value='';this.hidden=false;this.disabled=false;this.scrollTop=0;this.scrollLeft=0;this.scrollWidth=0;this._text='';this._html='';
      const classes=new Set();this.classList={add:(...items)=>items.forEach(x=>classes.add(x)),remove:(...items)=>items.forEach(x=>classes.delete(x)),contains:x=>classes.has(x)};
      this.listeners=new Map();
    }
    get isConnected(){return this===document||!!this.parentElement?.isConnected}
    get hidden(){return 'hidden' in this.attrs}
    set hidden(value){if(value)this.attrs.hidden='';else delete this.attrs.hidden}
    get dataset(){return Object.fromEntries(Object.entries(this.attrs).filter(([key])=>key.startsWith('data-')).map(([key,value])=>[key.slice(5),value]))}
    get textContent(){return this._text+this.children.map(x=>x.textContent).join('')}
    set textContent(value){this.replaceChildren();this._text=String(value)}
    get innerHTML(){return this._html}set innerHTML(value){this.replaceChildren();this._html=String(value);parse(this._html,this)}
    setAttribute(key,value){this.attrs[key]=String(value);if(key==='class')this.classList.add(...String(value).split(/\s+/));if(['hidden','disabled'].includes(key))this[key]=true}
    getAttribute(key){return this.attrs[key]??null}
    append(child){child.parentElement=this;this.children.push(child)}
    replaceChildren(){this.children.forEach(x=>x.parentElement=null);this.children=[];this._text='';this._html=''}
    remove(){if(this.parentElement){const parent=this.parentElement;parent.children=parent.children.filter(x=>x!==this);this.parentElement=null}}
    focus(){document.activeElement=this}
    contains(node){for(let current=node;current;current=current.parentElement)if(current===this)return true;return false}
    closest(selector){for(let current=this;current;current=current.parentElement)if(current.matches(selector))return current;return null}
    addEventListener(type,fn){if(!this.listeners.has(type))this.listeners.set(type,new Set());this.listeners.get(type).add(fn)}
    removeEventListener(type,fn){this.listeners.get(type)?.delete(fn)}
    matches(selector){
      const parts=selector.trim().split(/\s+(?![^\[]*\])/);
      if(parts.length>1){
        if(!this.matches(parts.pop()))return false;
        let ancestor=this.parentElement;
        while(parts.length){const part=parts.pop();while(ancestor&&!ancestor.matches(part))ancestor=ancestor.parentElement;if(!ancestor)return false;ancestor=ancestor.parentElement}
        return true;
      }
      const tag=selector.match(/^[a-z][\w-]*/i)?.[0];if(tag&&this.tagName!==tag.toUpperCase())return false;
      for(const [,name] of selector.matchAll(/\.([\w-]+)/g))if(!this.classList.contains(name))return false;
      for(const [,name,value] of selector.matchAll(/\[([\w-]+)(?:="([^"]*)")?\]/g)){const actual=this.getAttribute(name);if(actual===null||value!==undefined&&actual!==value)return false}
      return true;
    }
    querySelectorAll(selector){if(selector.startsWith(':scope>'))return this.children.filter(node=>node.matches(selector.slice(7)));const nodes=[];const visit=parent=>{for(const child of parent.children){nodes.push(child);visit(child)}};visit(this);return nodes.filter(node=>node.matches(selector))}
    querySelector(selector){return this.querySelectorAll(selector)[0]||null}
  }
  function parse(html,parent){
    const stack=[parent],voidTags=new Set(['input','img']);
    for(const match of html.matchAll(/<\/[\w-]+\s*>|<[\w-]+\b[^>]*>|[^<]+/g)){
      const token=match[0];if(token.startsWith('</')){stack.pop();continue}
      if(!token.startsWith('<')){stack.at(-1)._text+=decode(token);continue}
      const tag=token.match(/^<([\w-]+)/)[1],node=new Element(tag);
      for(const [,key,double,bare] of token.slice(tag.length+1,-1).matchAll(/([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|([^\s>]+)))?/g))node.setAttribute(key,decode(double??bare??''));
      stack.at(-1).append(node);
      if(!voidTags.has(tag)&&!token.endsWith('/>'))stack.push(node);
    }
  }
  document=new Element('document');document.body=new Element('body');document.append(document.body);
  return {document,Element};
}

const share=(id,name)=>({id,label:id,name,displayLabel:name,writable:true,writeAccessVerified:false});
function fixture({roots=[share('/share/Data','Data'),share('/share/Data/Phones','Phones')],current,store,missing=[],readDirectory,readRoots,writeFolder,prepareDirectory,missingCode,delayedClose=false}={}){
  const {document,Element}=dom();globalThis.document=document;
  const SC=new Element();document.body.append(SC);const reads=[],writes=[],effects=[];
  const api=async url=>{
    reads.push(url);
    if(url==='authorized-roots'){if(readRoots)await readRoots();return {items:roots}}
    const query=new URLSearchParams(url.slice(url.indexOf('?')+1)),path=query.get('path');
    const items=readDirectory?await readDirectory(path,query.get('rootId')):[];
    if(missing.includes(path))throw Object.assign(new Error('文件夹不存在'),{code:missingCode});
    return {path,parent:path.includes('/')?path.slice(0,path.lastIndexOf('/')):'',items:items||[]};
  };
  const ctx={S:{user:null,storageOn:true,store},P:{},A:{},OPEN:{},SC,t,T:(key,...args)=>escapeHTML(t(key,...args)),enc:encodeURIComponent,esc:escapeHTML,ic:()=>'',bytes,
    cur:()=>({id:DEVICE}),cfg:()=>({storage:current?{nativePath:current}:null}),locked:()=>false,storagePathLabel:v=>v.displayLabel||v.label,
    api,mutate:async(route,body,method)=>{writes.push({route,body,method});if(route==='folders'&&writeFolder)await writeFolder(body);if(route.endsWith('/prepare-storage')&&prepareDirectory)await prepareDirectory(body)},loadSettings:async()=>{effects.push('reload')},
    draw:()=>effects.push('draw'),toast:()=>effects.push('toast'),fail:error=>effects.push(['fail',error]),
    sheet:html=>{const s=new Element();s.setAttribute('class','shw on');s.innerHTML='<div class="bk"></div><div class="shp">'+html+'</div>';SC.append(s);return s},
    shut:s=>{if(delayedClose){s.classList.remove('on');s.classList.add('off')}else s.remove()}};
  install(ctx);
  const get=selector=>SC.querySelector(selector);
  const click=selector=>{
    const target=typeof selector==='string'?get(selector):selector;assert.ok(target,'click target exists');
    if(target.disabled||target.closest('[hidden]'))return;
    target.focus();
    if(target.onclick)target.onclick({target});
    else for(const fn of get('.shp').listeners.get('click')||[])fn({target});
  };
  const key=(selector,key,isComposing=false)=>{
    const target=get(selector);assert.ok(target,'keyboard target exists');target.focus();
    const event={target,key,isComposing,defaultPrevented:false,preventDefault(){this.defaultPrevented=true}};
    for(const fn of [...document.listeners.get('keydown')||[]])fn(event);
    // Model native button activation, not browser rendering or tab layout.
    if(!event.defaultPrevented&&!isComposing&&target.tagName==='BUTTON'&&['Enter',' '].includes(key))click(target);
    return event;
  };
  return {ctx,reads,writes,effects,get,click,key,document,
    input:value=>{const target=get('.fkn input');target.value=value;for(const fn of get('.shp').listeners.get('input')||[])fn({target})},
    here:()=>get('[aria-current="location"]')?.textContent??null,
    browsed:()=>reads.filter(url=>url.startsWith('browse?')).map(url=>Object.fromEntries(new URLSearchParams(url.slice(7))))};
}

test('missing configured device directory is prepared once and reopened without changing the path',async()=>{
  const missing=['Phone ABC123'];
  const f=fixture({current:'/share/Data/Phone ABC123',missing,missingCode:'directory_not_found',prepareDirectory:async body=>{
    assert.deepEqual(body,{expectedPath:'/share/Data/Phone ABC123'});missing.length=0;
  }});
  f.ctx.A.store();await settle();
  assert.equal(f.writes.length,1);assert.equal(f.writes[0].route,`devices/${DEVICE}/prepare-storage`);
  assert.equal(f.browsed().length,2);assert.deepEqual(f.browsed()[0],f.browsed()[1]);
  assert.equal(f.here(),'Phone ABC123');assert.equal(f.get('[data-ok]').disabled,false);
  assert.equal(f.writes.some(x=>x.route.endsWith('/settings')),false);
});

test('ordinary errors and nonconfigured missing folders never trigger automatic preparation',async()=>{
  for(const code of [undefined,'permission_denied','directory_not_found']){
    const f=fixture({current:code==='directory_not_found'?undefined:'/share/Data/Phone ABC123',missing:['Phone ABC123'],missingCode:code,
      readDirectory:async path=>path===''?[{name:'Phone ABC123',path:'Phone ABC123'}]:[]});
    f.ctx.A.store();await settle();
    if(code==='directory_not_found'){f.click('[data-i="0"]');await settle();f.click('[data-i="0"]');await settle()}
    assert.equal(f.writes.length,0);assert.equal(f.get('[data-ok]').disabled,true);
  }
});

test('failed preparation keeps the exact path and cannot mark it ready',async()=>{
  const f=fixture({current:'/share/Data/Phone ABC123',missing:['Phone ABC123'],missingCode:'directory_not_found',prepareDirectory:async()=>{throw new Error('无法创建目录')}});
  f.ctx.A.store();await settle();assert.equal(f.here(),'Phone ABC123');assert.equal(f.get('[data-ok]').disabled,true);
  assert.equal(f.get('.er').textContent,'无法创建目录');assert.equal(f.writes.length,1);assert.equal(f.browsed().length,1);
});

test('closing while directory preparation runs never reopens or follows up the sheet',async()=>{
  let finish;const pending=new Promise(resolve=>finish=resolve),missing=['Phone ABC123'];
  const f=fixture({current:'/share/Data/Phone ABC123',missing,missingCode:'directory_not_found',prepareDirectory:async()=>{await pending;missing.length=0}});
  f.ctx.A.store();await settle();assert.equal(f.writes.length,1);f.click('[data-no]');finish();await settle();
  assert.equal(f.get('.shw'),null);assert.equal(f.browsed().length,1);
});

test('every media type uses one small HDD outline, real capacity and native disclosure headings',async()=>{
  let drawing;
  for(const mediaType of ['ssd','hdd','mixed','',undefined,'<svg onload=bad()>']){
    const volume={id:'volume-a',name:'SSD 名称不决定类型',disks:['Synthetic model'],mediaType,totalBytes:1024,freeBytes:0};
    const f=fixture({roots:[{...share('/share/A','Data'),volume},{...share('/share/B','Photo'),volume},share('/share/USB','USB')]});
    f.ctx.A.store();await settle();
    const headings=f.get('.fkl').querySelectorAll('.fkg');
    assert.equal(headings.length,2);
    for(const heading of headings){
      assert.equal(heading.tagName,'BUTTON');assert.equal(heading.getAttribute('type'),'button');
      assert.equal(heading.getAttribute('aria-expanded'),'true');
      const children=f.get(`[id="${heading.getAttribute('aria-controls')}"]`);
      assert.ok(children);assert.equal(children.hidden,false);assert.equal(children.getAttribute('aria-labelledby'),heading.getAttribute('id'));
      assert.equal(heading.querySelectorAll('.fkg-drive').length,1);
      const icon=heading.querySelector('.fkg-drive');
      assert.equal(icon.querySelectorAll('svg').length,1);assert.equal(icon.getAttribute('data-media'),null);
      assert.equal(icon.querySelector('svg').getAttribute('aria-hidden'),'true');
      assert.equal(icon.querySelector('svg').getAttribute('width'),'24');assert.equal(icon.querySelector('svg').getAttribute('height'),'24');
      assert.ok(icon.querySelector('circle[r="7"]'));assert.equal(heading.querySelector('small'),null);
      const shape=icon.querySelector('svg').children.map(node=>[node.tagName,node.attrs]);
      drawing??=shape;assert.deepEqual(shape,drawing);assert.equal(icon.querySelectorAll('circle').length,2);
    }
    assert.equal(headings[0].querySelector('b').textContent,volume.name+' / Synthetic model');
    assert.equal(headings[0].querySelector('b').getAttribute('title'),volume.name+' / Synthetic model');
    assert.match(headings[0].querySelector('em').textContent,/可用 0 B，共 1 KB/);
    assert.equal(headings[1].querySelector('b').textContent,'其他位置');assert.equal(headings[1].querySelector('em'),null);
    for(const row of f.get('.fkl').querySelectorAll('.fkr'))assert.equal(row.querySelector('img').getAttribute('src'),'/static/images/ic_folder.svg');
    assert.deepEqual(f.writes,[]);
    f.click('[data-i="0"]');await settle();assert.equal(f.here(),'Data');assert.equal(f.get('.fkg'),null);
    f.click('[data-home]');await settle();assert.equal(f.get('.fkl').querySelectorAll('.fkg').length,2);
    f.click('[data-no]');
  }
});

test('collapse is local, preserves nodes and scroll, and never selects or browses a disk',async()=>{
  const volume={id:'a',name:'Disk',disks:['Model'],mediaType:'mixed'};
  const f=fixture({roots:[{...share('/share/A','Data'),volume},{...share('/share/B','Photos'),volume},share('/share/C','Other')]});
  f.ctx.A.store();await settle();
  const list=f.get('.fkl'),head=f.get('[data-group="0"]'),children=f.get('[id="fk-group-0"]');list.scrollTop=96;
  f.click(head);
  assert.equal(head.getAttribute('aria-expanded'),'false');assert.equal(children.hidden,true);
  assert.equal(f.get('.fkl'),list);assert.equal(list.scrollTop,96);assert.equal(f.document.activeElement,head);
  assert.equal(f.get('[data-ok]').disabled,true);assert.match(f.get('.fko').textContent,/尚未选择/);
  f.click('[data-i="0"]');assert.deepEqual(f.browsed(),[]);
  f.key('[data-group="0"]','ArrowLeft');assert.equal(children.hidden,true);
  f.key('[data-group="0"]','ArrowRight');assert.equal(children.hidden,false);
  f.key('[data-group="0"]','ArrowRight');assert.equal(children.hidden,false);
  assert.equal(f.key('[data-group="0"]',' ').defaultPrevented,false);assert.equal(children.hidden,true);
  assert.equal(f.key('[data-group="0"]','Enter').defaultPrevented,false);assert.equal(children.hidden,false);
  f.click('[data-group="2"]');assert.equal(f.get('[id="fk-group-2"]').hidden,true);assert.equal(children.hidden,false);
  assert.deepEqual(f.reads,['authorized-roots']);assert.deepEqual(f.writes,[]);
});

test('returning from directories restores independent groups, list scroll and the entered row focus',async()=>{
  const a={id:'a',name:'A'},b={id:'b',name:'B'};
  const f=fixture({roots:[{...share('/share/B','B share'),volume:b},{...share('/share/A','A share'),volume:a}],readDirectory:path=>path?[]:[{name:'Child',path:'Child'}]});
  f.ctx.A.store();await settle();
  f.click('[data-group="0"]');f.get('.fkl').scrollTop=240;
  f.key('[data-i="1"]','ArrowRight');await settle();assert.equal(f.here(),'B share');
  f.get('.fkl').scrollTop=96;f.key('[data-i="0"]','Enter');await settle();assert.equal(f.here(),'Child');
  f.click('[data-up]');await settle();assert.equal(f.get('.fkl').scrollTop,96);assert.equal(f.document.activeElement,f.get('[data-i="0"]'));
  f.click('[data-up]');await settle();
  assert.equal(f.here(),null);assert.equal(f.get('[data-group="0"]').getAttribute('aria-expanded'),'false');
  assert.equal(f.get('[id="fk-group-0"]').hidden,true);assert.equal(f.get('[data-group="1"]').getAttribute('aria-expanded'),'true');
  assert.equal(f.get('.fkl').scrollTop,240);assert.equal(f.document.activeElement,f.get('[data-i="1"]'));
  f.click('[data-i="1"]');await settle();f.click('[data-home]');await settle();
  assert.equal(f.get('.fkl').scrollTop,240);assert.equal(f.get('[id="fk-group-0"]').hidden,true);
  assert.deepEqual(f.browsed().map(x=>x.path),['','Child','','']);assert.deepEqual(f.writes,[]);
});

test('unknown capacity stays absent instead of being presented as zero free space',async()=>{
  for(const capacity of [{},{totalBytes:1024},{totalBytes:1024,freeBytes:null},{totalBytes:1024,freeBytes:NaN},{totalBytes:1024,freeBytes:-1},{totalBytes:0,freeBytes:0}]){
    const f=fixture({roots:[{...share('/share/A','Data'),volume:{id:'a',...capacity}}]});
    f.ctx.A.store();await settle();assert.equal(f.get('.fkg').querySelector('em'),null);f.click('[data-no]');
  }
});

test('picker CSS constrains long single-line metadata and reserves stable scrolling and control space (not a visual test)',()=>{
  const css=readFileSync(new URL('css/app.css',webui),'utf8');
  const rule=selector=>{const found=[...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(match=>match[1].trim()===selector);assert.ok(found,selector);return found[2]};
  assert.match(rule('.fkg-drive svg'),/width:24px;height:24px/);
  for(const selector of ['.fkr','#sc.dk .fkr','.fkg'])assert.match(rule(selector),/min-height:48px/);
  assert.match(rule('.fkg-info'),/display:flex/);assert.match(rule('.fkg-info'),/min-width:0/);
  assert.match(rule('.fkg-info b,.fkg-info em'),/overflow:hidden;text-overflow:ellipsis;white-space:nowrap/);
  assert.match(rule('.fkg-info em'),/max-width:74%/);
  assert.match(rule('.fkg-children[hidden]'),/display:none/);assert.match(rule('.fkg-children .fkr'),/padding-left:34px/);
  assert.match(rule('.fkl'),/overflow-x:hidden/);assert.match(rule('.fkl'),/scrollbar-gutter:stable/);assert.match(rule('.fkl'),/overflow-anchor:none/);
  assert.match(rule('.fk .fko'),/white-space:nowrap;overflow:hidden;text-overflow:ellipsis/);
  assert.match(rule('.fkn'),/min-height:56px/);assert.match(rule('.fkr:focus-visible,.fkg:focus-visible'),/outline-offset:-2px/);
  assert.doesNotMatch(css,/\.fkg-drive\[data-media|\.fkg-media\{/);
});

test('the device folder picker opens at the folder the device already saves to',async()=>{
  const f=fixture({current:'/share/Data/Phones/iPhone 11 22333F'});
  f.ctx.A.store();await settle();
  assert.deepEqual(f.browsed(),[{rootId:'/share/Data/Phones',path:'iPhone 11 22333F'}]);
  assert.equal(f.here(),'iPhone 11 22333F');
  assert.equal(f.get('[data-ok]').disabled,false);
  f.click('[data-ok]');await settle();
  assert.equal(f.writes.length,1);
  assert.equal(f.writes[0].route,'devices/'+DEVICE+'/settings');assert.equal(f.writes[0].method,'PUT');
  assert.equal(f.writes[0].body.storage.rootId,'/share/Data/Phones');assert.equal(f.writes[0].body.storage.relativePath,'iPhone 11 22333F');
  assert.equal(f.get('.shp'),null);
});

test('the picker opens the share itself when the saved folder is that share',async()=>{
  const f=fixture({current:'/share/Data/'});
  f.ctx.A.store();await settle();
  assert.deepEqual(f.browsed(),[{rootId:'/share/Data',path:''}]);
  assert.equal(f.here(),'Data');
});

test('a missing saved folder stays selected with its error instead of silently opening its parent',async()=>{
  const f=fixture({current:'/share/Data/家庭/手机/iPhone 11 22333F',missing:['家庭/手机/iPhone 11 22333F','家庭/手机']});
  f.ctx.A.store();await settle();
  assert.deepEqual(f.browsed().map(x=>x.path),['家庭/手机/iPhone 11 22333F']);
  assert.equal(f.here(),'iPhone 11 22333F');
  assert.equal(f.get('.er').hidden,false);
  assert.equal(f.get('.er').textContent,'文件夹不存在');
  assert.equal(f.get('[data-ok]').disabled,true);
  assert.equal(f.get('[data-new]'),null);
  assert.doesNotMatch(f.get('.fkl').textContent,/当前文件夹为空/);
  f.click('[data-ok]');await settle();
  assert.deepEqual(f.writes,[]);
  f.click('[data-no]');
  assert.equal(f.get('.shp'),null);
  assert.deepEqual(f.writes,[]);
});

test('the saved QTS device folder includes every breadcrumb and opens without writes',async()=>{
  const root='/share/CACHEDEV4_DATA/downloads';
  const f=fixture({roots:[share(root,'下载')],current:root+'/iOSBackup/iPhone16PM'});
  f.ctx.A.store();await settle();
  assert.deepEqual(f.browsed(),[{rootId:root,path:'iOSBackup/iPhone16PM'}]);
  assert.deepEqual(f.get('.fkp').querySelectorAll('button').map(x=>x.textContent),['共享文件夹','下载','iOSBackup','iPhone16PM']);
  assert.equal(f.here(),'iPhone16PM');
  assert.equal(f.get('[data-ok]').disabled,false);
  assert.deepEqual(f.writes,[]);
});

test('permission and temporary read failures remain visible and retry the exact saved folder',async()=>{
  for(const status of [400,403,503]){
    let error=Object.assign(new Error('目录读取失败'),{status,details:{code:'api.operation_failed'}});
    const f=fixture({current:'/share/Data/iOSBackup/iPhone16PM',readDirectory:async()=>{if(error)throw error}});
    f.ctx.A.store();await settle();
    assert.equal(f.here(),'iPhone16PM');
    assert.equal(f.get('.er').hidden,false);
    assert.equal(f.get('[data-ok]').disabled,true);
    assert.equal(f.browsed().length,1);
    error=null;f.click('[data-retry]');await settle();
    assert.deepEqual(f.browsed().map(x=>x.path),['iOSBackup/iPhone16PM','iOSBackup/iPhone16PM']);
    assert.equal(f.here(),'iPhone16PM');
    assert.equal(f.get('.er').hidden,true);
    assert.equal(f.get('[data-ok]').disabled,false);
    assert.deepEqual(f.writes,[]);
  }
});

test('the parent of an unreadable folder opens only after explicitly choosing up',async()=>{
  const f=fixture({current:'/share/Data/iOSBackup/iPhone16PM',missing:['iOSBackup/iPhone16PM']});
  f.ctx.A.store();await settle();
  assert.equal(f.here(),'iPhone16PM');
  f.click('[data-up]');await settle();
  assert.deepEqual(f.browsed().map(x=>x.path),['iOSBackup/iPhone16PM','iOSBackup']);
  assert.equal(f.here(),'iOSBackup');
  assert.equal(f.get('[data-ok]').disabled,false);
  assert.deepEqual(f.writes,[]);
});

test('pending folder reads show the full path and cannot overwrite newer navigation',async()=>{
  let release;
  const pending=new Promise(resolve=>{release=resolve});
  const f=fixture({current:'/share/Data/iOSBackup/iPhone16PM',readDirectory:path=>path.endsWith('iPhone16PM')?pending:undefined});
  f.ctx.A.store();await settle();
  assert.equal(f.here(),'iPhone16PM');
  assert.equal(f.get('.fkl').getAttribute('aria-busy'),'true');
  assert.equal(f.get('[data-ok]').disabled,true);
  assert.ok(f.get('.sp'));
  assert.equal(f.get('[data-new]'),null);
  f.click('[data-up]');await settle();
  assert.equal(f.here(),'iOSBackup');
  release();await settle();
  assert.equal(f.here(),'iOSBackup');
  assert.equal(f.get('[data-ok]').disabled,false);
  assert.deepEqual(f.writes,[]);
});

test('closing the picker while the saved folder loads causes no writes or reopening',async()=>{
  let release;
  const f=fixture({current:'/share/Data/Phone',readDirectory:()=>new Promise(resolve=>{release=resolve})});
  f.ctx.A.store();await settle();
  f.click('[data-no]');release();await settle();
  assert.equal(f.get('.shp'),null);
  assert.deepEqual(f.writes,[]);
  assert.deepEqual(f.effects,[]);
});

test('an unavailable default backup folder also keeps the full configured path',async()=>{
  const f=fixture({store:{active_root:'/share/Data/app',saved_root:'/share/Data/Phones/new'},missing:['new']});
  f.ctx.A.sysdir();await settle();
  assert.deepEqual(f.browsed(),[{rootId:'/share/Data/Phones',path:'new'}]);
  assert.equal(f.here(),'new');
  assert.equal(f.get('.er').hidden,false);
  assert.equal(f.get('[data-ok]').disabled,true);
  assert.deepEqual(f.writes,[]);
});

test('the picker starts from the shared folder list when the saved folder is outside every share',async()=>{
  for(const current of [undefined,'/share/Other/Phone','/share/DataCopy']){
    const f=fixture({current});
    f.ctx.A.store();await settle();
    assert.deepEqual(f.reads,['authorized-roots']);
    assert.equal(f.here(),null);
    assert.equal(f.get('.shp').querySelectorAll('.fkr').length,2);
    assert.equal(f.get('[data-ok]').disabled,true);
  }
});

test('the default backup directory picker opens at the saved directory, else the one in use',async()=>{
  const pending=fixture({store:{active_root:'/share/Data/app',saved_root:'/share/Data/Phones/new'}});
  pending.ctx.A.sysdir();await settle();
  assert.deepEqual(pending.browsed(),[{rootId:'/share/Data/Phones',path:'new'}]);
  const active=fixture({store:{active_root:'/share/Data/app',saved_root:''}});
  active.ctx.A.sysdir();await settle();
  assert.deepEqual(active.browsed(),[{rootId:'/share/Data',path:'app'}]);
  const setup=fixture({store:{active_root:'',saved_root:''}});
  setup.ctx.A.sysdir();await settle();
  assert.deepEqual(setup.reads,['authorized-roots']);
});

test('long names and Apple iPhone roots remain complete through browse, create, breadcrumbs and save',async()=>{
  const rootId='/share/Apple iPhone & USB+#%=测试',label='Apple iPhone '+('很长的共享名称<&" >'.repeat(18));
  const directory='完整目录 <&" +#%= '+('资料'.repeat(50)),created='新建目录 &+#%= <资料>';
  const volume={id:'disk<&"',name:'磁盘<&"',disks:['MODEL-'.repeat(80)],mediaType:'ssd',freeBytes:1234,totalBytes:9876};
  let made=false;
  const f=fixture({roots:[{...share(rootId,label),volume}],readDirectory:path=>path?(made?[{name:created,path:directory+'/'+created}]:[]):[{name:directory,path:directory}],writeFolder:()=>{made=true}});
  f.ctx.A.store();await settle();
  assert.equal(f.get('.fkr').textContent,label);assert.equal(f.get('.fkr').getAttribute('title'),label);
  assert.equal(f.get('.fkg').querySelector('b').getAttribute('title'),volume.name+' / '+volume.disks[0]);
  assert.equal(f.get('.fkl').querySelector('script'),null);assert.equal(f.get('.fkl').querySelector('[onload]'),null);
  f.click('[data-i="0"]');await settle();
  assert.equal(f.get('.fkr').getAttribute('title'),directory);assert.equal(f.get('.fkr').textContent,directory);
  f.key('[data-i="0"]','Enter');await settle();
  assert.deepEqual(f.browsed(),[{rootId,path:''},{rootId,path:directory}]);
  assert.equal(f.get('[aria-current="location"]').textContent,directory);
  assert.equal(f.get('.fko').title,volume.name+' / '+label+' / '+directory);
  assert.equal(f.get('[data-home]').textContent,volume.name);assert.equal(f.get('.fkp').querySelector('script'),null);
  f.input('clear me');assert.equal(f.get('[data-clear]').hidden,false);f.click('[data-clear]');assert.equal(f.get('.fkn input').value,'');
  f.input(created);f.key('.fkn input','Enter',true);await settle();assert.deepEqual(f.writes,[]);
  f.key('.fkn input','Enter');await settle();
  assert.deepEqual(f.writes,[{route:'folders',body:{rootId,path:directory,name:created},method:undefined}]);
  assert.equal(f.get('.fkr').getAttribute('title'),created);
  f.key('[data-i="0"]','ArrowRight');await settle();
  assert.equal(f.browsed().at(-1).path,directory+'/'+created);
  f.click('[data-crumb="0"]');await settle();assert.equal(f.browsed().at(-1).path,'');
  f.click('[data-i="0"]');await settle();f.click('[data-i="0"]');await settle();f.click('[data-ok]');await settle();
  assert.equal(f.writes[1].body.storage.rootId,rootId);assert.equal(f.writes[1].body.storage.relativePath,directory+'/'+created);
  assert.equal(f.writes[1].body.storage.displayLabel,volume.name+' / '+label+' / '+directory+'/'+created);
});

test('the path starts with the storage pool that holds the shared folder',async()=>{
  const hdd={id:'/share/CACHEDEV4_DATA',name:'HDD'},ssd={id:'/share/CACHEDEV1_DATA',name:'ssd'};
  const f=fixture({roots:[{...share('/share/CACHEDEV4_DATA/Backup','Backup'),volume:hdd},{...share('/share/CACHEDEV1_DATA/Fast','Fast'),volume:ssd},share('/share/USB','USB')],readDirectory:path=>path?[]:[{name:'iPhone',path:'iPhone'}]});
  f.ctx.A.store();await settle();
  assert.equal(f.get('[data-home]').textContent,'存储池');assert.equal(f.get('.fkp').getAttribute('title'),'存储池');
  const rows=f.get('.fkl').querySelectorAll('.fkr'),open=name=>f.click(rows.find(x=>x.textContent===name));
  open('Backup');await settle();f.click('[data-i="0"]');await settle();
  assert.deepEqual(f.get('.fkp').querySelectorAll('button').map(x=>x.textContent),['HDD','Backup','iPhone']);
  assert.equal(f.get('.fkp').getAttribute('title'),'HDD / Backup / iPhone');assert.equal(f.get('.fko').title,'HDD / Backup / iPhone');
  f.click('[data-home]');await settle();
  f.click(f.get('.fkl').querySelectorAll('.fkr').find(x=>x.textContent==='USB'));await settle();
  assert.deepEqual(f.get('.fkp').querySelectorAll('button').map(x=>x.textContent),['共享文件夹','USB']);assert.equal(f.get('.fko').title,'USB');
});

test('create validates empty input and exposes failures without changing the selected directory',async()=>{
  const f=fixture({current:'/share/Data/exact path',writeFolder:()=>{throw new Error('创建被拒绝')}});
  f.ctx.A.store();await settle();const reads=f.reads.length;
  f.input('   ');f.click('[data-new]');await settle();
  assert.deepEqual(f.writes,[]);assert.equal(f.get('.er').hidden,false);assert.equal(f.document.activeElement,f.get('.fkn input'));
  f.input('完整 名称 &+%');f.click('[data-new]');await settle();
  assert.deepEqual(f.writes[0].body,{rootId:'/share/Data',path:'exact path',name:'完整 名称 &+%'});
  assert.equal(f.get('.er').textContent,'创建被拒绝');assert.equal(f.here(),'exact path');
  assert.equal(f.reads.length,reads);assert.equal(f.get('[data-ok]').disabled,false);
});

test('read-only shares remain browsable but cannot create or save',async()=>{
  const f=fixture({roots:[{...share('/share/ReadOnly','只读位置'),writable:false,writeAccessVerified:true,volume:{id:'r',name:'Read only disk'}}]});
  f.ctx.A.store();await settle();f.click('[data-i="0"]');await settle();
  assert.equal(f.here(),'只读位置');assert.equal(f.get('[data-new]'),null);assert.equal(f.get('[data-ok]').disabled,true);
  f.click('[data-ok]');assert.deepEqual(f.writes,[]);
});

test('root read failure retries locally and flat roots do not acquire invented disk metadata',async()=>{
  let failed=true;
  const f=fixture({readRoots:()=>{if(failed)throw new Error('读取共享失败')}});
  f.ctx.A.store();await settle();assert.match(f.get('.fkl').textContent,/读取共享失败/);assert.equal(f.get('[data-ok]').disabled,true);
  failed=false;f.click('[data-retry]');await settle();
  assert.deepEqual(f.reads,['authorized-roots','authorized-roots']);assert.equal(f.get('.fkg'),null);
  assert.equal(f.get('.fkl').querySelectorAll('.fkr').length,2);assert.deepEqual(f.writes,[]);
});

test('cancel, Escape and backdrop remain available during a read and ignore late results even before sheet removal',async()=>{
  for(const action of ['cancel','escape','backdrop']){
    for(const reject of [false,true]){
      let finish;
      const f=fixture({current:'/share/Data/pending',delayedClose:true,readDirectory:()=>new Promise((resolve,fail)=>{finish=()=>reject?fail(new Error('late failure')):resolve([])})});
      f.ctx.A.store();await settle();assert.equal(f.get('.fkl').getAttribute('aria-busy'),'true');
      const list=f.get('.fkl'),reads=f.reads.length;
      if(action==='cancel')f.click('[data-no]');else if(action==='escape')assert.equal(f.key('[data-no]','Escape').defaultPrevented,true);else f.click('.bk');
      assert.equal(f.get('.shw').classList.contains('off'),true);assert.equal(f.get('.shw').isConnected,true);
      assert.equal(f.document.listeners.get('keydown').size,0);
      finish();await settle();
      assert.equal(f.get('.fkl'),list);assert.equal(f.reads.length,reads);assert.deepEqual(f.writes,[]);assert.deepEqual(f.effects,[]);
    }
  }
});

test('cancelling the initial roots load prevents auto-entering the saved directory',async()=>{
  for(const reject of [false,true]){
    let finish;
    const f=fixture({current:'/share/Data/Phone',delayedClose:true,readRoots:()=>new Promise((resolve,fail)=>{finish=()=>reject?fail(new Error('late roots failure')):resolve()})});
    f.ctx.A.store();await settle();f.key('[data-no]','Escape');finish();await settle();
    assert.deepEqual(f.reads,['authorized-roots']);assert.deepEqual(f.writes,[]);assert.deepEqual(f.effects,[]);
  }
});

test('busy folder creation allows cancellation and never refreshes or toasts after closing',async()=>{
  for(const reject of [false,true]){
    let finish;
    const f=fixture({current:'/share/Data',delayedClose:true,writeFolder:()=>new Promise((resolve,fail)=>{finish=()=>reject?fail(new Error('late create failure')):resolve()})});
    f.ctx.A.store();await settle();f.input('new folder');f.key('.fkn input','Enter');await settle();
    const reads=f.reads.length;
    assert.equal(f.get('.fkl').getAttribute('aria-busy'),'true');assert.equal(f.get('[data-no]').disabled,false);
    f.key('.fkn input','Escape');finish();await settle();
    assert.equal(f.reads.length,reads);assert.deepEqual(f.effects,[]);assert.equal(f.writes.length,1);
  }
});

test('late creation completion cannot refresh a newer navigation target',async()=>{
  let finish;
  const f=fixture({current:'/share/Data/Child',writeFolder:()=>new Promise(resolve=>{finish=resolve})});
  f.ctx.A.store();await settle();f.input('new folder');f.click('[data-new]');await settle();
  f.click('[data-up]');await settle();const reads=f.reads.length;
  finish();await settle();assert.equal(f.here(),'Data');assert.equal(f.reads.length,reads);assert.deepEqual(f.effects,[]);
  assert.deepEqual(f.writes[0].body,{rootId:'/share/Data',path:'Child',name:'new folder'});
});
