'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {test} = require('node:test');
const {webcrypto} = require('node:crypto');
const {boot,catalogs,apiCatalog,root} = require('./i18n-test-helpers');
const markup = fs.readFileSync(path.join(root,'webui/onboarding.html'),'utf8');
const script = fs.readFileSync(path.join(root,'webui/js/onboarding.js'),'utf8');
const A = 'a'.repeat(32), B = 'b'.repeat(32), C = 'c'.repeat(32);
const status = (token=A,extra={}) => ({protocol:1,token,supported:true,confirmed:true,active:true,requested:true,expires_at:601,retained_devices:2,...extra});
const pending = token => status(token,{confirmed:false,active:false});
const stopped = token => status(token,{active:false,requested:false,expires_at:0});
const unsupported = () => ({error:'usb_discovery_unavailable',usb_discovery:status('',{error:'usb_discovery_unavailable',supported:false,confirmed:false,active:false,requested:false,expires_at:0})});
const phone = (extra={}) => ({udid:'PHONE',name:'My phone',online:true,presence_known:true,conn:'usb',pairing_state:'unknown',operations_available:true,...extra});

// Browser boundaries only. Nodes come from the real template: nonexistent selectors return null,
// so removed footer/language/current-nav elements cannot be invented to hide initialization errors.
function templateDOM() {
  class Element {
    constructor(tag,attributes={}) {
      this.tagName=tag;this.attributes=attributes;this.children=[];this.parentElement=null;
      this.handlers={};this.style={};this.dataset=new Proxy({}, {set(target,key,value){target[key]=String(value);attributes['data-'+key.replace(/[A-Z]/g,c=>'-'+c.toLowerCase())]=String(value);return true;}});this.disabled=Object.hasOwn(attributes,'disabled');
      this.hidden=Object.hasOwn(attributes,'hidden');this.id=attributes.id||'';this.raw='';
      for(const [key,value] of Object.entries(attributes)) if(key.startsWith('data-')) this.dataset[key.slice(5).replace(/-([a-z])/g,(_,c)=>c.toUpperCase())]=value;
      const classes=new Set((attributes.class||'').split(/\s+/).filter(Boolean));
      this.classList={contains:key=>classes.has(key),add:key=>classes.add(key),remove:key=>classes.delete(key),toggle(key,value){if(value===undefined)value=!classes.has(key);value?classes.add(key):classes.delete(key);return value;}};
      Object.defineProperty(this,'className',{get:()=>[...classes].join(' '),set:value=>{classes.clear();String(value).split(/\s+/).filter(Boolean).forEach(c=>classes.add(c));}});
    }
    setAttribute(key,value){this.attributes[key]=String(value);}
    getAttribute(key){return this.attributes[key]??null;}
    removeAttribute(key){delete this.attributes[key];}
    appendChild(child){child.parentElement=this;this.children.push(child);return child;}
    replaceChildren(...children){this.children.forEach(c=>{c.parentElement=null;});this.children=[];this.raw='';children.forEach(c=>this.appendChild(c));}
    set textContent(value){this.replaceChildren();this.raw=String(value??'');}
    get textContent(){return this.raw+this.children.map(c=>c.textContent).join('');}
    set innerHTML(value){this.replaceChildren();this.raw=String(value);}
    get innerHTML(){return this.raw+this.children.map(c=>c.textContent).join('');}
    matches(selector){
      if(selector.startsWith('.'))return this.classList.contains(selector.slice(1));
      if(selector.startsWith('#'))return this.id===selector.slice(1);
      const match=selector.match(/^\[([\w-]+)(?:="([^"]*)")?\]$/);
      return match?Object.hasOwn(this.attributes,match[1])&&(match[2]===undefined||this.getAttribute(match[1])===match[2]):this.tagName===selector;
    }
    querySelectorAll(selector){
      const parts=selector.trim().split(/\s+/),found=[];
      const visit=node=>{for(const child of node.children){
        if(child.matches(parts.at(-1))){let parent=child.parentElement,index=parts.length-2;
          while(parent&&index>=0){if(parent.matches(parts[index]))index--;parent=parent.parentElement;}
          if(index<0)found.push(child);
        }visit(child);
      }};visit(this);return found;
    }
    querySelector(selector){return this.querySelectorAll(selector)[0]||null;}
    closest(selector){return this.matches(selector)?this:this.parentElement?.closest(selector)||null;}
    addEventListener(type,fn){(this.handlers[type]||=[]).push(fn);}
    click(options={}){
      if(this.disabled||this.hidden)return;
      const event={target:this,button:0,defaultPrevented:false,preventDefault(){this.defaultPrevented=true;},...options};
      for(let node=this;node;node=node.parentElement)(node.handlers.click||[]).forEach(fn=>fn(event));
      const anchor=this.closest('a');
      if(anchor&&!event.defaultPrevented&&!event.ctrlKey&&!event.metaKey&&!event.shiftKey&&!event.altKey&&event.button===0&&anchor.getAttribute('target')!=='_blank')document.navigate(anchor.getAttribute('href'));
      return event;
    }
  }
  const document=new Element('document'),stack=[document];
  const html=markup.replace(/\{\{[\s\S]*?\}\}/g,'');
  for(const token of html.match(/<!--[\s\S]*?-->|<![^>]*>|<\/?[\w-]+\b[^>]*>|[^<]+/g)||[]) {
    if(token.startsWith('<!'))continue;
    if(token.startsWith('</')){stack.pop();continue;}
    if(token.startsWith('<')){
      const tag=token.match(/^<([\w-]+)/)[1],attrs={};
      const rest=token.slice(tag.length+1,-1);
      for(const m of rest.matchAll(/([\w-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g))attrs[m[1]]=m[2]??m[3]??m[4]??'';
      const element=stack.at(-1).appendChild(new Element(tag,attrs));
      if(!['meta','link','img','input','br','hr','source'].includes(tag))stack.push(element);
    } else stack.at(-1).raw+=token;
  }
  document.body=document.querySelector('body');document.body.dataset.csrf='test-csrf';
  document.getElementById=id=>document.querySelector('#'+id);
  document.createElement=tag=>new Element(tag);
  return document;
}
const settle = () => new Promise(resolve=>setImmediate(resolve));
function page(locale='en',stored={},transport={}) {
  const app=boot({stored}),document=templateDOM(),timers=new Map(),callbacks=[],events=[],visited=[];
  document.navigate=url=>visited.push(url);
  let now=1000,nextTimer=0;
  for(const name of ['querySelectorAll','querySelector','getElementById','createElement'])app.document[name]=document[name].bind(document);
  app.document.body=document.body;app.api.register(catalogs);app.api.register(apiCatalog);app.api.setLocale(locale);
  app.context.Date=class extends Date {static now(){return now;}};
  function setTimer(fn,delay){const id=++nextTimer;timers.set(id,{fn,at:now+delay});callbacks.push(fn);return id;}
  function clearTimer(id){timers.delete(id);}
  Object.assign(app.window,{setTimeout:setTimer,clearTimeout:clearTimer,crypto:webcrypto});
  Object.assign(app.context,{setTimeout:setTimer,clearTimeout:clearTimer,AbortController,console,location:{assign:url=>visited.push(url)}});
  app.context.EventSource=class {constructor(url){assert.equal(url,'/api/events');this.closed=false;events.push(this);}close(){this.closed=true;}};
  app.window.fetch=(url,opts)=>{
    let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});
    if(!transport.ignoreAbort)opts.signal?.addEventListener('abort',()=>reject(new Error('aborted')),{once:true});
    app.requests.push({url,opts,resolve,reject});return promise;
  };
  const external=document.querySelectorAll('script').filter(node=>node.getAttribute('src')?.startsWith('/static/js/onboarding.js?'));
  assert.equal(external.length,1,'real template must load the external onboarding script');
  vm.runInContext(script,app.context);
  return {...app,document,events,visited,timers,callbacks,
    get:id=>{const node=document.getElementById(id);assert.ok(node,'actual template is missing '+id);return node;},
    click(id){return this.get(id).click();},
    async reply(index,data,httpStatus=200){assert.ok(app.requests[index],'missing request '+index);app.requests[index].resolve({ok:httpStatus>=200&&httpStatus<300,status:httpStatus,json:()=>Promise.resolve(data)});await settle();},
    async reject(index){app.requests[index].reject(new Error('offline'));await settle();},
    emit(update,source=events.at(-1)){source.onmessage({data:typeof update==='string'?update:JSON.stringify(update)});},
    emitDevices(update,source){
      if(Array.isArray(update?.devices))update={...update,discovery_devices:update.devices,devices:update.devices.filter(d=>d.pairing_state==='paired')};
      this.emit(update,source);
    },
    lifecycle(type,persisted=false){app.window.dispatchEvent({type,persisted});},
    async advance(ms){now+=ms;for(const [id,timer] of [...timers])if(timer.at<=now&&timers.has(id)){timers.delete(id);timer.fn();}await settle();}
  };
}
function progress(app,value){assert.equal(app.get('progressFill').style.width,value+'%');}
function action(app,index,value,owner) {
  const {url,opts}=app.requests[index];assert.equal(url,'/api/usb-discovery');assert.equal(opts.method,'POST');
  const body=JSON.parse(opts.body);assert.deepEqual(Object.keys(body).sort(),['action','expected_token','token']);
  assert.equal(body.action,value);assert.match(body.token,/^[0-9a-f]{32}$/);assert.ok(body.expected_token===''||/^[0-9a-f]{32}$/i.test(body.expected_token));
  if(owner)assert.deepEqual(body,{action:value,token:owner.token,expected_token:owner.expected_token});
  assert.equal(opts.cache,'no-store');assert.equal(opts.headers.get('X-IPhoneBackup-CSRF'),'test-csrf');
  assert.equal(opts.headers.get('Content-Type'),'application/json');assert.equal(opts.headers.get('Accept-Language'),app.api.getLocale());
  return body;
}
// Stateful protocol fixture. Requests are applied independently of response delivery,
// allowing stop-before-start and old-window races, not unconditional POST success.
function service() {
  let value=stopped(''),writes=0;
  return {
    get value(){return structuredClone(value)},get writes(){return writes},
    accept(app,index){
      const request=app.requests[index];assert.equal(request.url,'/api/usb-discovery');
      const now=Math.floor(app.context.Date.now()/1000);
      if(value.requested&&value.expires_at<=now)value=stopped(value.token);
      if(request.opts.method==='GET')return {code:200,data:this.value};
      const body=action(app,index,JSON.parse(request.opts.body).action),{token,expected_token:expected}=body;
      if(value.token===token){
        if(body.action==='start'&&!value.requested)return {code:409,data:{error:'usb_discovery_conflict',code:'usb_discovery_conflict',usb_discovery:this.value}};
        if(body.action==='start'||!value.requested)return {code:202,data:this.value};
      }else if(value.token!==expected)return {code:409,data:{error:'usb_discovery_conflict',code:'usb_discovery_conflict',usb_discovery:this.value}};
      writes++;value=body.action==='start'?{...pending(token),expires_at:now+600}:stopped(token);
      return {code:202,data:this.value};
    },
    confirm(){if(value.requested)value={...value,active:true,confirmed:true};return this.value},
    async deliver(app,index){const result=this.accept(app,index);await app.reply(index,result.data,result.code);return result;}
  };
}
async function begin(app,backend=app.backend||(app.backend=service())) {
  const index=app.requests.length;app.click('completeWifi');
  assert.equal(app.requests[index].opts.method,'GET');await backend.deliver(app,index);
  const owner=action(app,index+1,'start');return {index,owner,backend};
}
async function activate(app,unused=A,devices=[]) {
  const {index,backend}=await begin(app);await backend.deliver(app,index+1);
  backend.confirm();await backend.deliver(app,index+2);
  app.emitDevices({usb_discovery:backend.value,devices});return backend.value.token;
}
function backgroundStop(app,index,owner){
  action(app,index,'stop',owner);assert.equal(app.requests[index].opts.keepalive,true);
  assert.equal(app.requests[index].opts.signal,undefined,'stop must not belong to pagehide abort controllers');
}

test('actual onboarding template has four shared links, no false current tab, footer or language bar',()=>{
  const app=page(),nav=app.document.querySelector('.manage-nav'),links=nav.querySelectorAll('a');
  assert.deepEqual(links.map(link=>link.getAttribute('href')),['/#devs','/#allbk','/#alltasks','/#logs']);
  assert.deepEqual(links.map(link=>link.textContent),['My devices','All backup records','All tasks','Logs and diagnostics']);
  assert.equal(nav.querySelector('[aria-current]'),null);assert.equal(app.document.querySelector('footer'),null);
  assert.equal(app.document.querySelector('[data-lang]'),null);assert.equal(app.document.querySelector('#footerBrand'),null);
  assert.doesNotMatch(script,/\.manage-nav \[aria-current\]/);
  assert.equal(app.requests.length,0);progress(app,0);
});

test('iOS shell has compact status, four-track layout and only native leave links without duplicate cancel',()=>{
  const app=page(),css=fs.readFileSync(path.join(root,'webui/css/onboarding.css'),'utf8'),native=fs.readFileSync(path.join(root,'webui/css/native-onboarding.css'),'utf8');
  assert.equal(app.document.querySelector('#cancelAdd'),null);assert.equal(app.document.querySelector('.brand'),null);
  assert.doesNotMatch(script+css+native,/cancelAdd|cancel-button|pointer-events:none|discoveryStopping|stopToken/);
  assert.equal(app.get('connectionBadge').parentElement,app.document.querySelector('.hero'));
  assert.deepEqual(app.document.querySelectorAll('[data-leave]').map(node=>node.tagName),Array(6).fill('a'));
  assert.equal(app.document.querySelectorAll('input').length,0,'system passcode stays exclusively on the phone');
  assert.match(css,/grid-template-columns:repeat\(4,minmax\(0,1fr\)\)/);
  assert.match(css,/@media\(max-width:390px\)/);assert.match(css,/min-height:44px/);
  assert.match(native,/height:calc\(44px \+ env\(safe-area-inset-top,0px\)\)/);
  assert.match(native,/height:calc\(52px \+ env\(safe-area-inset-top,0px\)\)/);
  assert.match(native,/--bg:#f2f2f7;--surface:#fff/);assert.match(native,/--bg:#000;--surface:#1c1c1e/);
  assert.doesNotMatch(css+native,/\.topbar:has|\.hero[^{}]*\{[^}]*box-shadow/);
  const plain=templateDOM(),navigated=[];plain.navigate=href=>navigated.push(href);
  assert.equal(plain.getElementById('backConsole').click().defaultPrevented,false);
  plain.querySelector('.manage-nav').querySelectorAll('a').forEach(link=>link.click());
  assert.deepEqual(navigated,['/#devs','/#devs','/#allbk','/#alltasks','/#logs'],'navigation works with no script at all');
});

test('introduction keeps four steps with one instruction each and no backup operations',()=>{
  const app=page(),intro=app.document.querySelector('[data-panel="0"]');
  assert.equal(app.document.querySelectorAll('.step-panel').length,4);
  assert.equal(app.document.querySelectorAll('.instruction-row').length,0);assert.equal(intro.querySelectorAll('button').length,1);
  for(const panel of app.document.querySelectorAll('.step-panel')){
    assert.equal(panel.querySelectorAll('.step-intro h2').length,1);assert.equal(panel.querySelectorAll('.step-intro p').length,1);
  }
  assert.equal(intro.querySelector('img').getAttribute('src'),'/static/images/onboarding-step-usb.svg');
  assert.equal(app.get('openConsole').hidden,true);assert.equal(app.get('discoverySummary').hidden,true);
  assert.doesNotMatch(markup+script,/startBackup|backup-box|backupSuccess|backupError|\/api\/backup|backup_state|last_backup|data-platform|platform-tabs|skipWifi|itunesLabel|wifiInstructions|wifiConfirmed|iphonebackup_guide_wifi/);
  assert.doesNotMatch(markup,/guide\.s4Lead|guide\.s1Note|guide\.discoveryStopping|guide\.connectionInstructions|guide\.conditions|guide\.wifiFlow/,'unused legacy copy must not promise a confirmed stop');
  for(const locale of ['en','zh-CN']){
    const c=catalogs[locale];
    assert.deepEqual(Object.keys(c).filter(key=>/^guide\.(connectionInstructions|conditions|wifiFlow|stepSubs)\./.test(key)),[]);
    assert.match(c['guide.s1Lead'],locale==='en'?/Start adding.*USB port on the NAS/:/开始添加.*NAS.*USB/);
    assert.match(c['guide.s3Lead'],locale==='en'?/passcode on the device.*never asks for a password/:/设备上输入锁屏密码.*网页不需要输入任何密码/);
    assert.match(c['guide.doneLead'],locale==='en'?/Wi-Fi backup.*cable plugged in/:/Wi-Fi 备份.*先别拔数据线/);
  }
});

test('live locale changes translate actual nodes without footer controls, resets or device actions',async()=>{
  const app=page();
  for(const locale of ['en','zh-CN','en']){
    app.api.setLocale(locale);
    assert.equal(app.document.querySelector('.nav-title').textContent,catalogs[locale]['guide.heroTitle']);
    for(const id of ['heroTitle','s1Title','s1Lead','s2Title','s3Title','s3Lead','s4Title'])assert.equal(app.get(id).textContent,catalogs[locale]['guide.'+id]);
    assert.equal(app.get('s4Lead').textContent,catalogs[locale]['guide.doneLead']);
    assert.equal(app.get('openConsole').textContent,catalogs[locale]['guide.back']);
    assert.equal(app.get('completeWifi').textContent,catalogs[locale]['guide.stepTitles.0']);
    for(const node of app.document.querySelectorAll('[data-i18n]'))assert.equal(node.textContent,app.api.t(node.getAttribute('data-i18n')));
    for(const [key,attribute] of [['data-i18n-alt','alt'],['data-i18n-aria','aria-label']]){
      for(const node of app.document.querySelectorAll('['+key+']'))assert.equal(node.getAttribute(attribute),app.api.t(node.getAttribute(key)));
    }
    for(let i=0;i<4;i++)assert.equal(app.document.querySelector('[data-step-title="'+i+'"]').textContent,catalogs[locale]['guide.stepTitles.'+i]);
    assert.equal(app.document.querySelector('[data-step-title="0"]').textContent,catalogs[locale]['guide.stepTitles.0']);progress(app,0);
  }
  assert.equal(app.requests.length,0);assert.equal(app.values.iphonebackup_guide_intro,'');assert.equal(app.values.iphonebackup_guide_step,'0');
  await activate(app,A,[phone({pairing_state:'paired'})]);progress(app,100);
  app.api.setLocale('zh-CN');progress(app,100);assert.equal(app.get('deviceName').textContent,'My phone');
  assert.equal(app.get('discoveryTitle').textContent,catalogs['zh-CN']['guide.pairPaired']);assert.equal(app.get('discoveryDetail').textContent,'My phone');assert.equal(app.requests.length,4);
  const wifi=app.requests[3];assert.equal(wifi.url,'/api/wifi-setup/'+encodeURIComponent(phone().udid));assert.equal(wifi.opts.method,'POST');
});

test('legacy saved steps and a paired device snapshot cannot bypass this page start',()=>{
  for(const locale of ['en','zh-CN']){
    const app=page(locale,{iphonebackup_guide_wifi:'done',iphonebackup_guide_intro:'done',iphonebackup_guide_step:'3',iphonebackup_guide_udid:'PHONE'});
    app.emitDevices({usb_discovery:status(),devices:[phone({pairing_state:'paired'})]});progress(app,0);
    assert.equal(app.document.querySelector('[data-panel="0"]').classList.contains('active'),true);
    assert.equal(app.document.querySelector('[data-step="1"]').disabled,true);
    assert.equal(app.values.iphonebackup_guide_intro,'');assert.equal(app.values.iphonebackup_guide_step,'0');
    assert.equal(app.get('openConsole').hidden,true);assert.equal(app.requests.length,0);
  }
});

test('GET captures expected owner; POST acknowledgement alone never activates',async()=>{
  const app=page(),backend=service();app.backend=backend;
  const {owner}=await begin(app);assert.equal(owner.expected_token,'');
  app.emitDevices({usb_discovery:status(A),devices:[phone({pairing_state:'paired'})]});progress(app,0);
  await backend.deliver(app,1);progress(app,0);await backend.deliver(app,2);progress(app,0);
  backend.confirm();app.emitDevices({usb_discovery:backend.value,devices:[phone()]});progress(app,50);
  app.emitDevices({usb_discovery:status(B),devices:[phone({pairing_state:'paired'})]});progress(app,0);
  app.emitDevices({usb_discovery:backend.value,devices:[phone({pairing_state:'paired'})]});progress(app,100);
});

test('old page stop cannot close a new window; stale expected start cannot win',async()=>{
  const backend=service(),old=page(),fresh=page();old.backend=fresh.backend=backend;
  const oldToken=await activate(old);const start=await begin(fresh);
  assert.equal(start.owner.expected_token,oldToken);assert.notEqual(start.owner.token,oldToken);
  await backend.deliver(fresh,1);const before=backend.writes;
  old.click('backConsole');backgroundStop(old,3,{token:oldToken,expected_token:''});
  assert.equal((await backend.deliver(old,3)).code,409);assert.equal(backend.writes,before);assert.equal(backend.value.token,start.owner.token);
  assert.deepEqual(old.visited,['/#devs']);
  backend.confirm();await backend.deliver(fresh,2);progress(fresh,25);
});

test('two windows GET the same owner; only one start CAS succeeds and losing stop is harmless',async()=>{
  const backend=service(),first=page(),second=page();
  await begin(first,backend);await begin(second,backend);
  await backend.deliver(first,1);assert.equal((await backend.deliver(second,1)).code,409);
  assert.equal(second.get('discoveryError').textContent,catalogs.en['guide.discoveryStartFailed']);
  second.click('backConsole');assert.equal((await backend.deliver(second,2)).code,409);
  assert.equal(backend.writes,1);assert.equal(backend.value.token,JSON.parse(first.requests[1].opts.body).token);
});

test('stop-before-start installs a tombstone; late callbacks, replay and bfcache never reopen it',async()=>{
  const app=page('en',{}, {ignoreAbort:true}),{backend,owner}=await begin(app);
  app.click('backConsole');backgroundStop(app,2,owner);assert.deepEqual(app.visited,['/#devs']);
  await backend.deliver(app,2);assert.equal(backend.value.token,owner.token);assert.equal(backend.value.requested,false);
  assert.equal((await backend.deliver(app,1)).code,409);assert.equal(backend.accept(app,1).code,409);assert.equal(backend.writes,1);
  app.lifecycle('pagehide');app.lifecycle('pageshow',true);progress(app,0);
  const token=await activate(app);assert.notEqual(token,owner.token);progress(app,25);
  assert.equal(backend.accept(app,2).code,409);assert.equal(backend.value.token,token);
});

test('leaving during GET or its response body never sends start or stop',async()=>{
  for(const body of [false,true]){
    const app=page('en',{}, {ignoreAbort:true});app.click('completeWifi');let resolve;
    if(body){app.requests[0].resolve({ok:true,status:200,json:()=>new Promise(r=>resolve=r)});await settle();}
    app.click('backConsole');assert.deepEqual(app.visited,['/#devs']);assert.equal(app.requests.length,1);
    app.lifecycle('pagehide');app.lifecycle('pageshow',true);
    if(body){resolve(stopped(''));await settle();}else await app.reply(0,stopped(''));
    assert.equal(app.requests.length,1);progress(app,0);assert.equal(app.get('completeWifi').disabled,false);
  }
});

const invalidStatuses = [
  data=>{delete data.confirmed;},data=>{data.confirmed='true';},data=>{delete data.token;},
  data=>{data.token='';},data=>{data.token='g'.repeat(32);},data=>{data.token=123;},
  data=>{delete data.supported;},data=>{data.active='true';},data=>{data.requested='false';},
  data=>{data.expires_at=-1;},data=>{data.retained_devices=0.5;}
];
test('malformed POST, wrong-owner acknowledgement and GET never fabricate confirmation',async()=>{
  for(const mutate of [...invalidStatuses,data=>{data.token=B;}]){
    const app=page(),{owner}=await begin(app),data=pending(owner.token);mutate(data);
    await app.reply(1,data,202);progress(app,0);assert.equal(app.requests.length,2);
    assert.equal(app.get('discoveryError').textContent,catalogs.en['guide.discoveryStartFailed']);
    app.click('backConsole');backgroundStop(app,2,owner);
  }
  for(const mutate of invalidStatuses){
    const app=page(),{owner,backend}=await begin(app);await backend.deliver(app,1);
    const data=status(owner.token);mutate(data);await app.reply(2,data);progress(app,0);
    app.emitDevices({usb_discovery:data,devices:[phone({pairing_state:'paired'})]});progress(app,0);
    app.emitDevices({usb_discovery:status(owner.token),devices:[phone({pairing_state:'paired'})]});progress(app,100);
  }
});

test('stop errors, malformed bodies, conflicts, offline and permanent pending never gate navigation',async()=>{
  const outcomes=[async()=>{},(app,i)=>app.reject(i),... [200,401,403,409,500,503].map(code=>(app,i)=>app.reply(i,unsupported(),code)),
    async(app,i)=>{app.requests[i].resolve({ok:true,status:202,json:()=>new Promise(()=>{})});await settle();}];
  for(const finish of outcomes){
    const app=page(),{owner}=await begin(app),title=app.get('discoveryTitle').textContent;
    assert.equal(app.click('backConsole').defaultPrevented,false);assert.deepEqual(app.visited,['/#devs']);backgroundStop(app,2,owner);
    app.lifecycle('pagehide');await finish(app,2);await app.advance(60000);
    assert.equal(app.requests.length,3);assert.equal(app.get('discoveryTitle').textContent,title);assert.equal(app.timers.size,0);
  }
  const app=page();await begin(app);app.window.fetch=()=>{throw Error('sync failure');};app.click('backConsole');assert.deepEqual(app.visited,['/#devs']);
});

test('all native leave links work immediately in every phase, including pairing and stop pending',async()=>{
  const states={idle:async()=>{},get:async app=>app.click('completeWifi'),post:app=>begin(app),
    confirming:async app=>{const {backend}=await begin(app);await backend.deliver(app,1);},
    active:app=>activate(app),paired:app=>activate(app,A,[phone({pairing_state:'paired'})]),
    pairing:async app=>{await activate(app,A,[phone()]);app.click('checkPair');},
    failed:async app=>{await begin(app);await app.reject(1);},
    getFailed:async app=>{app.click('completeWifi');await app.reject(0);},
    offline:async app=>{await activate(app);app.events.at(-1).onerror();},
    expired:async app=>{await activate(app);await app.advance(600001);}};
  for(const [name,setup] of Object.entries(states))for(const target of ['backConsole','/#devs','/#allbk','/#alltasks','/#logs']){
    const app=page();await setup(app);const count=app.requests.length,owns=app.requests.some(r=>r.opts.method==='POST');
    const link=target==='backConsole'?app.get(target):app.document.querySelector('.manage-nav').querySelectorAll('a').find(n=>n.getAttribute('href')===target);
    assert.equal(link.click().defaultPrevented,false,name);assert.deepEqual(app.visited,[target==='backConsole'?'/#devs':target],name);
    assert.equal(app.requests.length,count+(owns?1:0),name);if(owns)backgroundStop(app,count);
    app.lifecycle('pagehide');await settle();assert.equal(app.requests.length,count+(owns?1:0));assert.equal(app.timers.size,0);
  }
});

test('idle or unsupported GET never takes ownership; GET timeout and random failure fail closed',async()=>{
  for(const failure of ['unsupported','offline','timeout','random']){
    const app=page();app.emitDevices({usb_discovery:status(A),devices:[phone()]});
    if(failure==='random')app.window.crypto={getRandomValues(){throw Error('no secure randomness');}};
    app.click('completeWifi');
    if(failure==='timeout')await app.advance(12001);else if(failure==='offline')await app.reject(0);
    else await app.reply(0,failure==='unsupported'?unsupported().usb_discovery:stopped(''));
    progress(app,0);assert.equal(app.get('completeWifi').disabled,false);app.click('backConsole');
    // An unavailable service gets one ownerless "check" so the click reaches the run log; nothing else may follow.
    assert.equal(app.requests.length,failure==='unsupported'?2:1);
    if(failure==='unsupported')assert.deepEqual(JSON.parse(app.requests[1].opts.body),{action:'check'});
  }
});

const diagnosis = (extra={}) => ({checked_at:1,service:'missing',ports_readable:true,apple_devices:[],other_devices:1,...extra});
test('an unanswering USB service is told apart from a missing cable and the click is recorded',async()=>{
  const down=extra=>({...unsupported().usb_discovery,diagnosis:diagnosis(extra)});
  for(const locale of ['en','zh-CN']){
    const c=catalogs[locale],other=catalogs[locale==='en'?'zh-CN':'en'],app=page(locale);
    assert.equal(app.get('checkRecord').hidden,true);
    app.click('completeWifi');await app.reply(0,down());
    assert.equal(app.requests.length,2);assert.equal(app.requests[1].url,'/api/usb-discovery');assert.equal(app.requests[1].opts.method,'POST');
    assert.deepEqual(JSON.parse(app.requests[1].opts.body),{action:'check'});assert.equal(app.requests[1].opts.headers.get('X-IPhoneBackup-CSRF'),'test-csrf');
    assert.equal(app.get('discoveryTitle').textContent,c['guide.discoveryBlockedTitle']);
    assert.equal(app.get('discoveryError').textContent,c['guide.discoveryServiceNoDevice']);
    assert.match(app.get('discoveryError').textContent,/Lightning.*USB-C.*Type-C/);
    assert.equal(app.get('checkRecord').hidden,false);assert.notEqual(app.get('checkTime').textContent,'');
    assert.equal(app.get('checkServiceValue').textContent,c['guide.checkServiceState.missing']);assert.equal(app.get('checkService').className,'check-row bad');
    assert.equal(app.get('checkAppleValue').textContent,c['guide.checkAppleNone']);assert.equal(app.get('checkApple').className,'check-row');
    assert.equal(app.get('checkOtherValue').textContent,c['guide.checkOtherCount'].replace('{count}','1'));
    await app.reject(1);progress(app,0);
    app.click('completeWifi');await app.reply(2,down({apple_devices:['iPhone'],other_devices:0}));
    assert.equal(app.get('discoveryError').textContent,c['guide.discoveryServiceWithDevice'].replace('{device}','iPhone'));
    assert.equal(app.get('checkAppleValue').textContent,c['guide.checkAppleFound'].replace('{device}','iPhone'));assert.equal(app.get('checkApple').className,'check-row good');
    assert.equal(app.get('checkOtherValue').textContent,c['guide.checkOtherNone']);
    app.api.setLocale(locale==='en'?'zh-CN':'en');
    assert.equal(app.get('discoveryError').textContent,other['guide.discoveryServiceWithDevice'].replace('{device}','iPhone'));
    assert.equal(app.get('checkServiceValue').textContent,other['guide.checkServiceState.missing']);
    app.api.setLocale(locale);
    app.click('completeWifi');await app.reply(4,down({ports_readable:false,service:'stale'}));
    assert.equal(app.get('discoveryError').textContent,c['guide.discoveryUnsupported']);
    assert.equal(app.get('checkServiceValue').textContent,c['guide.checkServiceState.stale']);
    assert.equal(app.get('checkAppleValue').textContent,c['guide.checkUnreadable']);assert.equal(app.get('checkOtherValue').textContent,c['guide.checkUnreadable']);
    assert.equal(app.requests.length,6);for(const index of [1,3,5])assert.deepEqual(JSON.parse(app.requests[index].opts.body),{action:'check'});
    app.click('backConsole');assert.equal(app.requests.length,6,'nothing to stop: the page never owned a discovery window');
  }
  for(const broken of [undefined,null,'missing',{},diagnosis({service:'up'}),diagnosis({apple_devices:[1]}),diagnosis({apple_devices:'iPhone'}),diagnosis({other_devices:-1}),diagnosis({ports_readable:'yes'}),diagnosis({checked_at:'now'})]){
    const app=page();app.click('completeWifi');await app.reply(0,{...unsupported().usb_discovery,diagnosis:broken});
    assert.equal(app.get('discoveryError').textContent,catalogs.en['guide.discoveryUnsupported']);assert.equal(app.get('checkRecord').hidden,true);
  }
});

test('adding is refused in plain words while a phone is being restored',async()=>{
  for(const locale of ['en','zh-CN']){
    const c=catalogs[locale],app=page(locale),{owner}=await begin(app);
    await app.reply(1,{error:'usb_discovery_restore_busy',code:'usb_discovery_restore_busy',usb_discovery:stopped('')},409);
    progress(app,0);assert.equal(app.requests.length,2);
    assert.equal(app.get('discoveryTitle').textContent,c['guide.discoveryBlockedTitle']);
    assert.equal(app.get('discoveryError').textContent,c['guide.discoveryRestoreBusy']);
    app.click('backConsole');backgroundStop(app,2,owner);
  }
});

test('while waiting, the hint says whether the NAS sees an Apple device and asks for a Lightning or USB-C cable',async()=>{
  for(const locale of ['en','zh-CN']){
    const c=catalogs[locale],app=page(locale);await activate(app);progress(app,25);
    assert.equal(app.get('usbDetail').textContent,c['guide.usbWaitingDetail']);assert.equal(app.get('checkRecord').hidden,true);
    await app.advance(3000);let index=app.requests.length-1;assert.equal(app.requests[index].opts.method,'GET');
    await app.reply(index,{...app.backend.value,diagnosis:diagnosis({service:'ok',other_devices:0})});
    assert.equal(app.get('usbDetail').textContent,c['guide.usbNotDetected']);assert.match(app.get('usbDetail').textContent,/Lightning.*USB-C.*Type-C/);
    assert.equal(app.get('checkRecord').hidden,false);assert.equal(app.get('checkService').className,'check-row good');
    assert.equal(app.get('checkServiceValue').textContent,c['guide.checkServiceState.ok']);assert.equal(app.get('checkAppleValue').textContent,c['guide.checkAppleNone']);
    await app.advance(3000);index=app.requests.length-1;assert.equal(app.requests[index].opts.method,'GET');
    await app.reply(index,{...app.backend.value,diagnosis:diagnosis({service:'ok',apple_devices:['iPhone','iPad']})});
    assert.equal(app.get('usbDetail').textContent,c['guide.usbDetected'].replace('{device}','iPhone / iPad'));
    assert.equal(app.get('checkAppleValue').textContent,c['guide.checkAppleFound'].replace('{device}','iPhone / iPad'));
    assert.equal(app.requests.every(request=>request.opts.method==='GET'||JSON.parse(request.opts.body).action!=='check'),true,'a working service needs no check record request');
    app.click('backConsole');app.lifecycle('pagehide');app.lifecycle('pageshow',true);
    progress(app,0);assert.equal(app.get('checkRecord').hidden,true,'a page restored from history starts without an old check record');
  }
});

test('uncertain attempts retain their ownership through retry and late response bodies',async()=>{
  const app=page('en',{}, {ignoreAbort:true}),first=await begin(app);let resolve;
  app.requests[1].resolve({ok:true,status:202,json:()=>new Promise(r=>resolve=r)});await settle();await app.advance(12001);
  progress(app,0);assert.equal(app.get('completeWifi').disabled,false);
  const next=await begin(app);assert.notEqual(first.owner.token,next.owner.token);
  resolve(pending(first.owner.token));await settle();assert.equal(app.requests.length,4);
  app.click('backConsole');backgroundStop(app,4,first.owner);backgroundStop(app,5,next.owner);
  await first.backend.deliver(app,4);await first.backend.deliver(app,5);
  assert.equal(first.backend.accept(app,1).code,409);assert.equal(first.backend.accept(app,3).code,409);
});

test('confirmation timeout and expiration require a new token and reject old callbacks',async()=>{
  const app=page(),{backend,owner}=await begin(app);await backend.deliver(app,1);await backend.deliver(app,2);
  await app.advance(15001);assert.equal(app.get('discoveryError').textContent,catalogs.en['guide.discoveryStartFailed']);
  app.api.setLocale('zh-CN');assert.equal(app.get('discoveryError').textContent,catalogs['zh-CN']['guide.discoveryStartFailed']);
  const next=await begin(app);await backend.deliver(app,next.index+1);
  app.emitDevices({usb_discovery:status(owner.token),devices:[phone({pairing_state:'paired'})]});progress(app,0);
  backend.confirm();app.emitDevices({usb_discovery:backend.value,devices:[phone({pairing_state:'paired'})]});progress(app,100);
  await app.advance(600001);progress(app,0);assert.equal(app.get('openConsole').hidden,true);
});

test('device selection, registration, refresh and pairing remain gated by the current discovery token',async()=>{
  const app=page();app.click('refreshDevices');app.click('checkPair');assert.equal(app.requests.length,0);
  const token=await activate(app,A,[phone(),phone({udid:'SECOND',name:'第二台'})]);progress(app,25);
  app.get('deviceChoices').children[1].click();progress(app,50);app.click('checkPair');
  assert.equal(app.requests[3].url,'/api/pair/SECOND');assert.deepEqual(JSON.parse(app.requests[3].opts.body),{discovery_token:token});
  await app.reply(3,{error:'private raw error',code:'unknown'},409);assert.equal(app.get('toastText').textContent,catalogs.en['common.operationFailed']);
  app.click('refreshDevices');assert.equal(app.requests[4].url,'/api/usb-discovery');assert.equal(app.requests[5].url,'/api/refresh');
  await app.reply(4,status(token));await app.reply(5,{},202);assert.equal(app.get('refreshDevices').disabled,false);
  for(const state of ['checking','waiting_for_trust','paired']){
    app.emit({usb_discovery:status(token),devices:[],discovery_devices:[phone({udid:'SECOND',pairing_state:state})]});progress(app,50);assert.equal(app.get('openConsole').hidden,true);
  }
  app.emit({usb_discovery:status(token),devices:[phone({udid:'SECOND',pairing_state:'paired'})],discovery_devices:[]});progress(app,100);
  app.emitDevices({usb_discovery:stopped(token),devices:[]});progress(app,0);assert.equal(app.get('discoveryError').textContent,catalogs.en['guide.discoveryEnded']);
});

test('bfcache and modified links preserve native navigation without inheriting ownership',async()=>{
  const app=page();const first=await activate(app,A,[phone()]);const old=app.events.at(-1);
  assert.equal(app.requests[3].url,'/api/pair/'+phone().udid);assert.deepEqual(JSON.parse(app.requests[3].opts.body),{discovery_token:first});
  for(const modifier of [{ctrlKey:true},{metaKey:true},{shiftKey:true},{altKey:true},{button:1},{defaultPrevented:true}]){
    app.get('backConsole').click(modifier);assert.equal(app.requests.length,4);progress(app,50);
  }
  await app.advance(3000);app.lifecycle('pagehide');assert.equal(app.requests[4].opts.signal.aborted,true);backgroundStop(app,5);
  assert.equal(app.timers.size,0);app.lifecycle('pageshow',true);progress(app,0);
  app.emitDevices({usb_discovery:app.backend.value,devices:[phone({pairing_state:'paired'})]},old);progress(app,0);
  const second=await activate(app,A,[phone()]);progress(app,50);const request=app.requests.length-1;
  assert.notEqual(second,first);assert.deepEqual(JSON.parse(app.requests[request].opts.body),{discovery_token:second});
  app.click('checkPair');assert.equal(app.requests.length,request+1,'the running automatic check must not be duplicated');
  await app.reply(5,stopped(A),202);assert.equal(app.get('checkPair').disabled,true);
  await app.reply(request,{},202);assert.equal(app.get('checkPair').disabled,false);
});

