import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import {readFile} from 'node:fs/promises';
import {deviceModelName,deviceModelSource,deviceOSName} from '../webui/js/device-models.js';
import {deviceFinish} from '../webui/js/device-finishes.js';
import {deviceThumbnailHTML} from '../webui/js/device-presentation.js';
import {escapeHTML as esc,batteryIcon} from '../webui/js/ui.js';

const source=await readFile(new URL('../webui/js/app.js',import.meta.url),'utf8');
const template=await readFile(new URL('../webui/next.html',import.meta.url),'utf8');
const css=await readFile(new URL('../webui/css/app.css',import.meta.url),'utf8');
const section=(from,to,text=source)=>{const start=text.indexOf(from),end=text.indexOf(to,start);assert.ok(start>=0&&end>start);return text.slice(start,end)};
const fill=(key,...args)=>String(key).replace(/\{(\d+)\}/g,(_,index)=>args[index]);

function card(device){
  const context=vm.createContext({device,batteryIcon,deviceModelName,deviceOSName,t:fill,T:fill,esc:value=>String(value),ic:()=>'',deviceThumbnailHTML,deviceKind:()=>'iPhone',
    backupView:()=>({visible:[]}),backupAvailable:()=>true,when:()=>'',date:value=>String(value),bytes:value=>value+' B',active:()=>false,S:{backups:[],tasks:[],policies:[]}});
  vm.runInContext(section('const model=','const row=')+section('function deviceCard(','function taskRow(')+'\nglobalThis.html=deviceCard(device);',context);
  return context.html;
}
const detail=html=>html.match(/class="device-detail">([^<]*)</)[1];

// 执行真实插画模块，仅移除 ESM 声明，避免引入 UI、浏览器或存储依赖。
for(const [side,path] of [
  ['mirror','../webui/js/device-presentation.js'],
  ['shared','../../../../../shared/webui/js/device-presentation.js'],
]){
  const presentation=await readFile(new URL(path,import.meta.url),'utf8');
  const context=vm.createContext({deviceModelName,deviceModelSource,deviceFinish,t:fill,esc});
  vm.runInContext(presentation.replace(/^import[^\n]*\n/gm,'').replace(/^export /gm,'')+'\nglobalThis.artwork=deviceArtwork;globalThis.thumbnail=deviceThumbnailHTML;globalThis.applyArtwork=applyDeviceArtwork;',context);
  const artwork=context.artwork;
  const jsRoot=new URL('.',new URL(path,import.meta.url));
  const app=await readFile(new URL('app.js',jsRoot),'utf8');
  const check=(device,family,known=true)=>{
    const art=artwork(device);
    assert.equal(art.family,family);
    assert.equal(art.known,known);
    assert.equal(art.hero,art.small);
    const url=new URL(art.hero,'https://device.test');
    assert.equal(url.origin,'https://device.test');
    assert.equal(url.pathname,`/static/images/${family}.svg`);
    assert.ok(url.searchParams.get('v'));
    assert.equal(url.hash,'');
    return art;
  };
  const families=[
    ['iphone-home',['iPhone8,1','iPhone14,6','iPod9,1']],
    ['iphone-notch',['iPhone10,3','iPhone12,1','iPhone14,7','iPhone14,8','iPhone17,5','iPhone18,5']],
    ['iphone-island',['iPhone15,3','iPhone18,2','iPhone19,3','iPhone19,7']],
    ['iphone-duo',['iPhone19,4']],
    ['ipad-home',['iPad11,1','iPad11,3','iPad6,3','iPad7,5']],
    ['ipad-flat',['iPad8,1','iPad13,1','iPad13,18']],
    ['ipad-mini',['iPad14,1','iPad16,1']],
  ];
  for(const [family,products] of families){
    test(`${side}: real deviceArtwork selects shared SVG for ${family}`,()=>{
      for(const productType of products)check({productType},family);
    });
  }
  test(`${side}: all thumbnail sizes compose the full canvas with family, frame and finish attributes`,()=>{
    for(const [family,products] of families)for(const [width,height] of [[22,33],[26,39],[30,44],[32,48],[52,78],[56,84],[96,144]]){
      const device={productType:products[0],enclosureColor:'3'},art=artwork(device);
      const html=context.thumbnail(device,width,height,'device-art');
      assert.match(html,/^<span class="tk-device-thumb device-art" /);
      assert.ok(html.includes(`data-family="${family}"`));
      assert.ok(html.includes(`src="${art.small}"`));
      assert.match(html,/<img [^>]+width="480" height="720" alt="" decoding="async"><\/span>$/);
      const dimensions=html.match(/--device-art-width:([\d.]+)px;--device-art-height:([\d.]+)px/);
      assert.ok(dimensions);
      assert.ok(Math.abs(Number(dimensions[1])/Number(dimensions[2])-2/3)<1e-10);
      assert.ok(Number(dimensions[1])<=width&&Number(dimensions[2])<=height);
      if(art.profile)assert.ok(html.includes(`data-frame="${art.profile}"`));
      if(art.finish){assert.ok(html.includes(`data-finish="${esc(art.finish.name)}"`));assert.ok(html.includes(`--tk-device-rim:${art.finish.rim}`))}
      assert.doesNotMatch(html,/base64|<image|wallpaperImage/);
    }
    for(const [width,height] of [[NaN,45],[30,Infinity],[-1,45],['30',45]])assert.doesNotMatch(context.thumbnail({},width,height),/NaN|Infinity|--device-art-width/);
    assert.doesNotMatch(context.thumbnail({},30,45,'x" onmouseover="bad'),/ class="[^"]*" onmouseover=/);
  });
  test(`${side}: next device rows and sidebar keep the shared wrapper instead of bare images`,()=>{
    const device={id:'fixture-device',name:'Phone',productType:'iPhone19,4',enclosureColor:'Night Sky'},host={innerHTML:''};
    const render=vm.createContext({d:device,S:{devices:[device],tab:'home',dev:device.id},esc,deviceThumbnailHTML:context.thumbnail,deviceKind:context.deviceKind,shortDeviceModel:context.shortDeviceModel,
      busyDev:()=>false,linkLabel:()=>'offline',isDev:()=>true,ic:()=>'', $:()=>host});
    vm.runInContext(section('const devRow=','const encryptionLabel=',app)+section("let sideSig='';",'const tabs=',app)+'\nglobalThis.rowHTML=devRow(d,"dev:fixture-device");side();',render);
    for(const html of [render.rowHTML,host.innerHTML]){
      assert.match(html,/<span class="tk-device-thumb(?: dvi)?" data-family="iphone-duo" data-frame="iphone-duo" data-finish="Night Sky"/);
      assert.match(html,/width="480" height="720"/);
    }
    assert.match(render.rowHTML,/--device-art-width:26px;--device-art-height:39px/);
    assert.match(host.innerHTML,/--device-art-width:22px;--device-art-height:33px/);
  });
  test(`${side}: switching artwork updates both layers via the parent family and removes stale finishes`,()=>{
    const attrs=new Map(),frame={dataset:{},getAttribute:key=>attrs.get(key)??null,hasAttribute:key=>attrs.has(key)||key==='data-frame'&&!!frame.dataset.frame||key==='data-finish'&&!!frame.dataset.finish,
      setAttribute:(key,value)=>attrs.set(key,value),removeAttribute(key){attrs.delete(key);if(key==='data-frame')delete frame.dataset.frame;if(key==='data-finish')delete frame.dataset.finish}};
    const image={parentElement:frame,getAttribute:key=>attrs.get('img:'+key)??null,set src(value){attrs.set('img:src',value)}};
    for(const device of [{productType:'iPhone19,4',enclosureColor:'Night Sky'},null,{productType:'iPhone15,3',enclosureColor:'3'},
      {productType:'iPhone99,9',enclosureColor:'Gold'},{productType:'iPhone18,2'},{productType:'iPhone12,1'},{productType:'iPad14,1'},null]){
      const art=artwork(device);context.applyArtwork(image,art);
      assert.equal(image.getAttribute('src'),art.hero);
      assert.equal(frame.dataset.family,art.family);
      assert.equal(frame.dataset.frame||'',art.profile);
      assert.equal(frame.dataset.finish||'',art.finish?.name||'');
      if(art.finish)assert.ok(frame.getAttribute('style').includes(`--tk-device-rim:${art.finish.rim}`));else assert.equal(frame.getAttribute('style'),null);
    }
  });
  test(`${side}: missing, generic, unknown and malformed models use an uncoloured unknown placeholder`,()=>{
    for(const device of [undefined,null,{}, {productType:null},{productType:42},{productType:{}},{productType:['iPhone18,2']},
      ...['','   ','iPhone','iPad','iPod','iPhone99,9','iPad99,9','iPod99,9','iPhone1,99','iPhone19,999',
        'iPhone 11','iPhone 17 Pro Max','iPhone12,1junk','iPhone18,2/other.svg','iphone18,2','Unknown','constructor','__proto__','../../other.svg']
        .map(productType=>({productType,enclosureColor:'Gold',modelNumber:'MQ893CH/A'}))]){
      const art=check(device,'device-unknown',false);
      assert.equal(art.finish,null);
      assert.equal(art.profile,'');
      assert.equal(art.description,'未知设备，型号外观尚待确认');
      const html=context.thumbnail(device);
      assert.match(html,/data-family="device-unknown"/);
      assert.doesNotMatch(html,/data-frame=|data-finish=|--tk-device-/);
    }
    check({productType:'iPod9,1'},'iphone-home');
    check({productType:' iPhone15,3 '},'iphone-island');
  });
  test(`${side}: iPhone 11 and 17 Pro Max keep distinct artwork online, offline and in archives`,()=>{
    for(const [productType,family] of [['iPhone12,1','iphone-notch'],['iPhone18,2','iphone-island']]){
      const baseline=check({productType},family);
      for(const status of [{connected:true},{connected:false},{connected:false,archiveOnly:true}]){
        assert.deepEqual(check({productType,name:'Example iPhone16PM',...status},family),baseline);
      }
      assert.deepEqual(check({productType:` ${productType} `},family),baseline);
    }
  });
  test(`${side}: unknown artwork is a standalone neutral vector, not a model render or raster`,async()=>{
    const svg=await readFile(new URL('../images/device-unknown.svg',jsRoot),'utf8');
    assert.match(svg,/<svg\b[^>]*xmlns="http:\/\/www\.w3\.org\/2000\/svg"[^>]*viewBox="0 0 480 720"/);
    assert.match(svg,/<title>Unknown device<\/title>/);
    assert.match(svg,/stroke-dasharray="18 14"/);
    assert.doesNotMatch(svg,/<(?:image|foreignObject|script|linearGradient|radialGradient)\b|href=|data:|wallpaper|notch|island/i);
    for(const [,colour] of svg.matchAll(/(?:stroke|fill)="([^"]+)"/g))assert.ok(['none','#808080'].includes(colour));
  });
  test(`${side}: user-controlled names cannot change artwork URLs`,()=>{
    const products=[...families.flatMap(([,products])=>products),'','iPhone','iPhone99,9','iPad99,9','iPod99,9'];
    for(const productType of products){
      const baseline=artwork({productType});
      for(const name of ['Example iPhone16PM','iPhone11','iPhone18,2','iPhone12,1','iPhone Duo','iPad mini (6th generation)','iPhone SE','/static/images/ipad-mini.svg','../../forged.png','https://example.invalid/forged.svg']){
        const art=check({productType,name},baseline.family,baseline.known);
        assert.deepEqual(art,baseline);
      }
      assert.equal(artwork({productType,get name(){throw new Error('artwork must not read a user name')}}).hero,baseline.hero);
    }
  });
  test(`${side}: SVG URLs preserve finish and frame profile metadata`,()=>{
    for(const [productType,profile,enclosureColor,finish] of [
      ['iPhone12,1','','Green','Green'],
      ['iPhone18,2','','Cosmic Orange','Cosmic Orange'],
      ['iPhone15,3','iphone-14-pro-max','3','Gold'],
      ['iPhone19,3','iphone-18-pro-max','Burgundy','Burgundy'],
      ['iPhone19,7','iphone-18-pro-max','6','Burgundy'],
      ['iPhone19,4','iphone-duo','Night Sky','Night Sky'],
    ]){
      const baseline=artwork({productType});
      const art=check({productType,enclosureColor},baseline.family);
      assert.equal(art.profile,profile);
      assert.equal(art.finish.name,finish);
      assert.equal(art.hero,baseline.hero);
    }
  });
}

test('next template loads one external app stylesheet in cascade order without inline CSS',()=>{
  const links=[...template.matchAll(/<link rel="stylesheet" data-next-style href="\/static\/css\/app\.css\?v=[^"\s]+">/g)];
  assert.equal(links.length,1);
  assert.equal([...template.matchAll(/\bdata-next-style\b/g)].length,1);
  const workflow=template.indexOf('href="/static/css/workflow.css?'),history=template.indexOf('href="/static/css/history.css?');
  assert.ok(workflow>=0&&history>workflow&&links[0].index>history&&links[0].index<template.indexOf('</head>'));
  assert.doesNotMatch(template,/<\/?style\b|\sstyle\s*=/i);
});

test('device loading uses the shared spinner with a relaxed rotation period',()=>{
  const context=vm.createContext({});
  vm.runInContext(section('const waiting=','const busyDev=')+'\nglobalThis.html=waiting("正在读取设备…");',context);
  assert.match(context.html,/<span class="sp"><\/span>正在读取设备…/);
  assert.match(css,/\.sp\{[^}]*animation:rt 2\.4s linear infinite/);
});

test('reduced motion stops the spinner instead of accelerating its infinite loop',()=>{
  assert.match(css,/@media\(prefers-reduced-motion:reduce\)\{\*\{[^}]*animation-iteration-count:1!important\}\.sp\{animation:none!important\}\}/);
});

test('a device whose model and system were never read is an unknown device with dashes for missing facts',()=>{
  const html=card({id:'a',name:'Example iPhone16PM',productType:'iPhone',connected:false,paired:true});
  assert.equal(detail(html),'未知设备');
  assert.equal(html.match(/<b>—<\/b>/g).length,2);
  assert.doesNotMatch(html,/device-power|battery-icon/);
  assert.doesNotMatch(html,/待读取/);
});

test('known model and system are shown as read, without a placeholder for the missing half',()=>{
  assert.equal(detail(card({id:'a',name:'Old',productType:'iPhone1,1'})),'iPhone');
  assert.equal(detail(card({id:'a',name:'New',productType:'iPhone99,9',iosVersion:'30.0'})),'iPhone99,9 · iOS 30.0');
});

// Minimal offline DOM: synthetic page bodies, unchanged production navigation and click dispatch.
function navigationFixture(text,names){
  const S={tab:'devs',dev:'phone',st:[],loaded:true,devices:[{id:'phone',name:'Phone'}]},effects=[],timers=[],listeners=[];
  const classes=()=>{const values=new Set();return {add:(...keys)=>keys.forEach(key=>values.add(key)),remove:(...keys)=>keys.forEach(key=>values.delete(key)),contains:key=>values.has(key),toggle:(key,on)=>{if(on===undefined)on=!values.has(key);on?values.add(key):values.delete(key);return on}}};
  const SC={children:[],classList:classes(),querySelectorAll(selector){return this.children.filter(node=>node.classList.contains('pg')&&(!selector.includes(':not(.out)')||!node.classList.contains('out')))},append(node){this.children.push(node)},insertBefore(node,before){const at=this.children.indexOf(before);this.children.splice(at<0?this.children.length:at,0,node)}};
  const document={activeElement:null,addEventListener:(type,fn)=>{assert.equal(type,'click');listeners.push(fn)}};
  const el=(_tag,cls)=>{
    const input={tagName:'INPUT',value:'saved'},bd={scrollTop:0,scrollTo({top}){this.scrollTop=top}},nb={classList:classes()};
    const node={innerHTML:'',input,get isConnected(){return SC.children.includes(this)},classList:classes(),querySelector:selector=>selector==='.bd'?bd:selector==='.nb'?nb:null,contains:target=>target===input,
      remove(){SC.children=SC.children.filter(child=>child!==this)},replaceWith(other){SC.children[SC.children.indexOf(this)]=other}};
    node.classList.add(...cls.split(' '));return node;
  };
  const P=Object.fromEntries(names.map(name=>[name,()=>[name,'<input value="saved">',{back:'上一级',wire:()=>effects.push('wire:'+name)}]]));
  const unexpected=()=>assert.fail('navigation must not refresh data or reload the document');
  const context=vm.createContext({S,P,SC,RESUME:{},document,el,$:()=>null,t:fill,T:fill,esc:value=>String(value),ic:()=>'',cur:()=>S.devices[0],busyDev:()=>false,deviceKind:()=>'iPhone',startupNotice:()=>'',note:()=>'',
    tabs:()=>{},requestAnimationFrame:fn=>fn(),setTimeout:fn=>timers.push(fn),afterTransition:(_e,_property,done)=>timers.push(done),run:fn=>fn(),loadStore:()=>effects.push('loadStore'),updates:{refresh:()=>effects.push('updateRefresh'),dot:()=>''},OPEN:{logs:()=>effects.push('loadLogs')},api:unexpected,reload:unexpected,location:{reload:unexpected,assign:unexpected}});
  vm.runInContext(section('const TABS=','const hist=',text)+section('function mk(','let sideSig=',text)+section('function go(','let toastTimer;',text)+section('function selectTab(','const A={',text)+
    '\nglobalThis.navigation={mk,nav,go,back,draw,selectTab,TABS,MANAGEMENT};',context);
  // Keep the actual tab/back action mapping and delegated click handler under test.
  const actions=text.match(/const A=\{\s*(tab:selectTab,back),/),click=text.match(/^document\.addEventListener\('click',e=>\{const x=e\.target\.closest\('\[data-a\]'\);[^\n]+/m);
  assert.ok(actions&&click);
  vm.runInContext('const A={'+actions[1]+'};\n'+click[0],context);
  const navigation=context.navigation;navigation.nav('devs');
  return {...navigation,S,P,SC,document,effects,roots:[...navigation.MANAGEMENT.map(tab=>tab[0]),'sys',...navigation.TABS.map(tab=>tab[0])],
    top:()=>SC.querySelectorAll(':scope>.pg:not(.out)').at(-1),flush:()=>{while(timers.length)timers.shift()()},
    clickLeft(node){const action=leftNavigation(node).match(/data-a="([^"]+)"/)?.[1];assert.ok(action,'expected a top-bar return action');const button={dataset:{a:action},disabled:false,closest:()=>node};listeners[0]({target:{closest:()=>button}})}};
}
const leftNavigation=node=>node.innerHTML.match(/<div class="l">([\s\S]*?)<\/div>/)[1];

for(const [side,base] of [['mirror','../webui/js/'],['shared','../../../../../shared/webui/js/']]){
  const text=await readFile(new URL(base+'app.js',import.meta.url),'utf8');
  const names=[...section('const P={','function mk(',text).matchAll(/^(\w+):/gm)].map(match=>match[1]);
  for(const module of ['more.js','history.js','workflow.js']){
    const body=await readFile(new URL(base+module,import.meta.url),'utf8');
    names.push(...[...body.matchAll(/\bP\.(\w+)\s*=/g)].map(match=>match[1]));
  }
  test(`${side}: navigation roots use the source-aware back action, except devs itself`,()=>{
    const f=navigationFixture(text,names);
    assert.deepEqual(Array.from(f.roots),['devs','allbk','alltasks','logs','sys','home','bk','tasks','set']);
    for(const devices of [f.S.devices,[]])for(const name of f.roots){
      f.S.devices=devices;f.S.tab=name;
      const page=f.mk({n:name},true),left=leftNavigation(page);
      if(name==='devs')assert.equal(left,'','device list must not return to itself');
      else{
        assert.equal((left.match(/<button\b/g)||[]).length,1,name);
        assert.match(left,/data-a="back"/,name);
        assert.match(left,/<span>我的设备<\/span>/,name);
        assert.doesNotMatch(left,/data-a="tab:devs"/);
      }
      assert.equal(page.innerHTML.includes('role="tablist"'),!!devices.length&&f.TABS.some(tab=>tab[0]===name));
    }
    f.P.futureRoot=()=>['Future','',{}];f.S.tab='futureRoot';
    assert.match(leftNavigation(f.mk({n:'futureRoot'},true)),/data-a="back"/,'ordinary roots must not require a whitelist');
  });
  test(`${side}: navigation keeps stack back and device tabs on all registered ordinary subpages`,()=>{
    const f=navigationFixture(text,names);
    for(const name of ['auto','encrypt','live','files','logs','archiveFiles','archiveManage','workflowPolicy','workflowConnections'])assert.ok(names.includes(name),name);
    for(const owner of f.roots)for(const name of names){
      f.S.tab=owner;f.S.st=[{n:owner,title:'来源页'},{n:name}];
      const page=f.mk(f.S.st.at(-1)),left=leftNavigation(page),device=f.TABS.some(tab=>tab[0]===owner);
      assert.match(left,/data-a="back"/);assert.match(left,/来源页/);assert.doesNotMatch(left,/data-a="tab:devs"/);
      assert.equal((page.innerHTML.match(/role="tab"/g)||[]).length,device?f.TABS.length:0);
      if(device)assert.ok(page.innerHTML.includes(`data-a="tab:${owner}" class="on" aria-selected="true"`));
    }
    f.P.info=()=>['Info','',{}];f.S.st=[];
    assert.match(leftNavigation(f.mk({n:'info'},false)),/data-a="back">返回<\/button>/,'missing back labels retain the default');
  });
  test(`${side}: navigation root return preserves DOM, drafts and scroll without refreshing`,()=>{
    for(const name of ['allbk','alltasks','logs','sys','home','bk','tasks','set']){
      const f=navigationFixture(text,names);
      f.selectTab('devs');const devices=f.top();devices.input.value='device list draft';devices.querySelector('.bd').scrollTop=67;
      f.selectTab(name);const root=f.top(),stack=f.S.st;root.input.value='unsaved '+name;root.querySelector('.bd').scrollTop=318;
      f.effects.length=0;f.clickLeft(root);
      assert.equal(f.S.tab,'devs');assert.equal(f.S.dev,'phone');assert.equal(f.top(),devices);assert.equal(devices.input.value,'device list draft');assert.equal(devices.querySelector('.bd').scrollTop,67);
      assert.deepEqual(f.effects,[],'return must not reload, refetch or rewire either page');
      f.nav(name);
      assert.equal(f.S.st,stack);assert.equal(f.top(),root);assert.equal(root.input.value,'unsaved '+name);assert.equal(root.querySelector('.bd').scrollTop,318);assert.deepEqual(f.effects,[]);
    }
  });
  test(`${side}: navigation subpage back and cached stacks preserve drafts and scroll`,()=>{
    const f=navigationFixture(text,names);
    f.nav('set');const root=f.top();root.input.value='settings draft';root.querySelector('.bd').scrollTop=99;
    f.go('auto');const auto=f.top();auto.input.value='schedule draft';auto.querySelector('.bd').scrollTop=243;
    f.go('workflowConnections');const connections=f.top(),stack=f.S.st;connections.input.value='connection draft';connections.querySelector('.bd').scrollTop=411;
    f.effects.length=0;f.selectTab('devs');f.effects.length=0;f.nav('set');
    assert.equal(f.S.st,stack);assert.equal(f.S.st.length,3);assert.equal(f.top(),connections);assert.equal(connections.input.value,'connection draft');assert.equal(connections.querySelector('.bd').scrollTop,411);assert.deepEqual(f.effects,[]);
    f.clickLeft(connections);f.flush();
    assert.equal(f.S.tab,'set');assert.equal(f.S.st.length,2);assert.equal(f.top(),auto);assert.equal(auto.input.value,'schedule draft');assert.equal(auto.querySelector('.bd').scrollTop,243);
    f.document.activeElement=auto.input;f.P.auto=()=>['Auto updated','new content',{}];f.draw();
    assert.equal(f.top(),auto,'background draws must not replace a focused draft');f.document.activeElement=null;
    f.clickLeft(auto);f.flush();
    assert.equal(f.S.st.length,1);assert.equal(f.top(),root);assert.equal(root.input.value,'settings draft');assert.equal(root.querySelector('.bd').scrollTop,99);assert.deepEqual(f.effects,[]);
    f.clickLeft(root);assert.equal(f.S.tab,'devs');
  });
  test(`${side}: add-device and system-settings sit in the desktop sidebar and as labelled buttons beside the phone device list title`,async()=>{
    const f=navigationFixture(text,names);
    f.selectTab('sys');
    assert.equal(f.S.tab,'sys');assert.deepEqual(f.effects.slice(-2),['updateRefresh','loadStore'],'the sidebar entry loads what the settings page shows');
    const bar=section("const barButton=","\n",text.slice(text.indexOf("const barButton=")))+section("$('#tb').innerHTML=","\n",text),order=[];
    const context=vm.createContext({TABS:f.TABS,MANAGEMENT:f.MANAGEMENT,T:fill,ic:name=>`<svg data-icon="${name}"></svg>`,$:()=>({set innerHTML(value){order.push(value)}})});
    vm.runInContext(bar,context);
    const buttons=[...order[0].matchAll(/<button class="([^"]+)" data-a="([^"]+)">.*?<span>([^<]+)<\/span>(<i hidden><\/i>)?<\/button>|<div class="dvs" id="dvs"><\/div>/g)].map(match=>match[2]||'devices');
    assert.deepEqual(buttons,['tab:devs','devices','add','tab:allbk','tab:alltasks','tab:logs','tab:sys','tab:home','tab:bk','tab:tasks','tab:set']);
    assert.match(order[0],/<button class="sd sda" data-a="add"><svg data-icon="plus"><\/svg><span>添加设备<\/span><\/button>/);
    assert.match(order[0],/<button class="sd sds" data-a="tab:sys"><svg data-icon="gear"><\/svg><span>系统设置<\/span><i hidden><\/i><\/button>/);
    assert.match(text,/b\.dataset\.a==='tab:sys'\?!updates\.dot\(\)/,'the sidebar settings dot follows the update state');
    const devices=section('devs:()=>{','\n},',text);
    const actions=devices.match(/<div class="device-actions">(.*?)<\/div>/)[1];
    assert.deepEqual([...actions.matchAll(/<button data-a="([^"]+)">\$\{ic\('(\w+)',16\)\}<span>\$\{T\('([^']+)'\)\}<\/span>/g)].map(match=>match.slice(1)),[['tab:sys','gear','设置'],['add','plus','添加设备']],'each phone button says what it does');
    assert.match(devices,/o=\{h:`<div class="device-actions">/,'the buttons belong to the title row, not the navigation bar');
    assert.match(text,/\$\{o\.h\?`<div class="title-row"><h1>\$\{esc\(title\)\}<\/h1>\$\{o\.h\}<\/div>`:`<h1>\$\{esc\(title\)\}<\/h1>`\}/);
    assert.match(text,/e\.sig=\[title,body,o\.r\|\|'',o\.h\|\|'',/,'a changed title-row action redraws the page');
    assert.match(devices,/note\(T\('还没有设备'\),T\('添加设备后，按提示连接手机就能开始备份。'\),`<button class="bt" data-a="add">\$\{T\('添加设备'\)\}<\/button>`\)/);
    const style=await readFile(new URL(base.replace('js/','css/')+'app.css',import.meta.url),'utf8');
    assert.match(style,/\.tb \.mg,\.tb \.sd\{display:none\}/,'the phone tab bar does not carry the two entries');
    assert.match(style,/#sc\.dk \.tb \.mg,#sc\.dk \.tb \.sd\{display:flex\}/);
    assert.match(style,/#sc\.dk \.tb \.sds\{margin-top:auto\}/);
    assert.match(style,/#sc\.dk \.device-actions\{display:none\}/,'desktop does not repeat the sidebar entries in the page header');
    assert.match(style,/\.title-row\{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;/,'buttons wrap under a long title instead of squeezing it');
    assert.match(style,/\.device-actions button\{[^}]*height:44px;[^}]*white-space:nowrap/);
  });
}

test('mobile pages reserve the navigation bar while dialogs remain full screen',()=>{
  assert.match(css,/\.pg\{[^}]*inset:0 0 calc\(58px \+ var\(--sbm\)\)/);
  assert.match(css,/#sc\.dk \.pg\{left:230px;bottom:0\}/);
  assert.match(css,/\.shw\{position:absolute;inset:0;z-index:40/);
  assert.match(css,/#sc\.dk \.pg\.nh-page-host:has\(>\.nb\.hd\)>\.bd>h1\{display:block/);
});

test('readable battery and capacity replace the dashes',()=>{
  const html=card({id:'a',name:'Phone',productType:'iPhone1,1',iosVersion:'3.1',battery:81.4,storageTotal:1000,storageAvailable:400,lastBackupAt:'2026-12-01T09:00:00Z'});
  assert.equal(detail(html),'iPhone · iOS 3.1');
  assert.match(html,/<b>81%<svg class="battery-icon" data-state="normal"[^]*?<\/svg><\/b>/);
  assert.match(html,/<b>1000 B<\/b><small>可用 400 B<\/small>/);
  assert.doesNotMatch(html,/<b>—<\/b>/);
});
