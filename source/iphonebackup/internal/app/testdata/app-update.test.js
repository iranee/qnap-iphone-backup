import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {installAppUpdate} from '../webui/js/app-update.js';

// The update service is synthetic. Never contact GitHub or a NAS.
const esc=value=>String(value).replace(/[&<>"']/g,key=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[key]));
const fill=(key,...args)=>key.replace(/\{(\d+)\}/g,(_,i)=>String(args[i]??''));
const settle=async()=>{for(let i=0;i<8;i++)await new Promise(resolve=>setImmediate(resolve))};
const CURRENT={current:'1.227',latest:'1.227',available:false,hot:false,state:'idle',error:'',checkedAt:'2026-12-05T08:00:00Z'};
const NEWER={...CURRENT,latest:'1.228',available:true,hot:true,publishedAt:'2026-12-04T10:00:00Z',notes:'修复了相册加载慢的问题',releaseUrl:'https://github.com/iranee/qnap-iphone-backup/releases/tag/v1.228',packageUrl:'https://github.com/iranee/qnap-iphone-backup/releases/download/v1.228/iPhoneBackup_1.228.qpkg'};

function harness(replies){
  const seen={requests:[],sheets:[],alerts:[],toasts:[],draws:0,went:[],shut:0,assigned:[],reloads:0};
  const queue=[...replies];
  globalThis.fetch=async(url,options)=>{
    seen.requests.push({url,method:options.method,csrf:options.headers['X-IPhoneBackup-CSRF'],redirect:options.redirect,cache:options.cache});
    const reply=queue.length>1?queue.shift():queue[0];
    if(reply instanceof Error)throw reply;
    const status=reply.status||200;
    return {status,ok:status>=200&&status<300,json:async()=>reply};
  };
  globalThis.location={assign:url=>seen.assigned.push(url),reload:()=>seen.reloads++};
  const context={
    P:{},A:{},OPEN:{},esc,
    T:(...args)=>esc(fill(...args)),
    ic:name=>`<svg data-ic="${name}"></svg>`,
    row:(title,options)=>`<row t="${title}" v="${options.v??''}" a="${options.a??''}">${options.x??''}</row>`,
    grp:rows=>rows.join(''),
    draw:()=>seen.draws++,
    go:name=>seen.went.push(name),
    sheet:html=>{const nodes={},sheet={html,querySelector:selector=>selector==='.bk'||html.includes(selector.replace(/[[\].]/g,''))?nodes[selector]??={onclick:null,textContent:''}:null};seen.sheets.push(sheet);return sheet},
    shut:()=>seen.shut++,
    alertx:(title,body,buttons)=>seen.alerts.push({title,body,buttons}),
    toast:text=>seen.toasts.push(text),
    date:value=>'@'+value,
    run:fn=>fn(),
    csrf:()=>'installation-token'
  };
  return {seen,context,updates:installAppUpdate(context),page:()=>context.P.update()[1]};
}

test('the settings row shows a red dot only when a newer version is available',async()=>{
  const {updates,seen}=harness([NEWER,CURRENT]);
  assert.equal(updates.dot(),'');
  assert.equal(updates.row(),'<row t="应用更新" v="" a="go:update"></row>');
  await updates.refresh();
  assert.equal(updates.dot(),'<i class="udot" aria-hidden="true"></i>');
  assert.equal(updates.row(),'<row t="应用更新" v="有新版本" a="go:update"><i class="udot" aria-hidden="true"></i></row>');
  await updates.refresh();
  assert.equal(updates.dot(),'');
  assert.equal(updates.row(),'<row t="应用更新" v="V1.227" a="go:update"></row>');
  assert.deepEqual(seen.requests.map(request=>[request.url,request.method,request.csrf,request.redirect,request.cache]),[['/api/app-update','GET',undefined,'error','no-store'],['/api/app-update','GET',undefined,'error','no-store']]);
});

test('the page states the current and online versions for every status',async timers=>{
  timers.mock.timers.enable({apis:['setTimeout']});
  let {updates,page,context}=harness([CURRENT]);
  assert.match(page(),/<b>正在读取…<\/b>/);
  assert.match(page(),/data-a="updatecheck" disabled/);
  await updates.refresh();
  assert.deepEqual([context.P.update()[0],context.P.update()[2]],['应用更新',{back:'系统设置'}]);
  assert.match(page(),/class="cd upd ok"><svg data-ic="ok"><\/svg><div><b>已是最新版本<\/b><small>上次检测：@2026-12-05T08:00:00Z<\/small>/);
  assert.match(page(),/<row t="当前版本" v="V1\.227" a=""><\/row><row t="在线版本" v="V1\.227" a=""><\/row><div class="upa">/);
  assert.doesNotMatch(page(),/updateapply|updatenotes|下载安装包|发布时间/);
  assert.match(page(),/<button class="bt g" data-a="updatecheck">检测更新<\/button>/);

  ({updates,page}=harness([NEWER]));await updates.refresh();
  assert.match(page(),/class="cd upd new"><svg data-ic="dl"><\/svg><div><b>发现新版本 V1\.228<\/b>/);
  assert.match(page(),/<row t="发布时间" v="@2026-12-04T10:00:00Z" a=""><\/row>/);
  assert.match(page(),/<button class="bt" data-a="updateapply">立即更新<\/button><button class="bt g" data-a="updatenotes">查看更新日志<\/button>/);
  assert.doesNotMatch(page(),/下载安装包/);

  ({updates,page}=harness([{...NEWER,hot:false,notes:''}]));await updates.refresh();
  assert.match(page(),/这个版本不能在线更新，需要下载安装包，在 App Center 手动安装。<\/p><a class="bt" href="https:\/\/github\.com\/iranee\/qnap-iphone-backup\/releases\/download\/v1\.228\/iPhoneBackup_1\.228\.qpkg" target="_blank" rel="noopener noreferrer">下载安装包<\/a>/);
  assert.doesNotMatch(page(),/updateapply|updatenotes/);

  ({updates,page}=harness([{current:'1.227',latest:'',available:false,state:'failed',error:'network'}]));await updates.refresh();
  assert.match(page(),/<b>还没有检测到在线版本<\/b><small>连不上更新服务器，请检查 NAS 的网络后重试。<\/small>/);
  assert.match(page(),/<row t="在线版本" v="—" a=""><\/row>/);

  ({updates,page}=harness([{...NEWER,state:'installing'}]));await updates.refresh();
  assert.match(page(),/<span class="sp"><\/span><div><b>正在安装更新…<\/b><small>请不要关闭应用或给 NAS 断电。<\/small>/);
  assert.doesNotMatch(page(),/updateapply/);
  assert.match(page(),/data-a="updatecheck" disabled/);

  ({updates,page}=harness([new Error('offline')]));await updates.refresh();
  assert.match(page(),/<b>暂时读不到更新信息<\/b><small>offline<\/small>/);
});

test('download links accept https addresses only',async()=>{
  for(const [packageUrl,releaseUrl,expected] of [
    ['javascript:alert(1)','https://github.com/iranee/qnap-iphone-backup/releases','https://github.com/iranee/qnap-iphone-backup/releases'],
    ['http://example.test/app.qpkg','//example.test/release',''],
    ['  https://example.test/app.qpkg','data:text/html,x',''],
    [undefined,{href:'https://example.test'},'']
  ]){
    const {updates,page}=harness([{...NEWER,hot:false,packageUrl,releaseUrl}]);await updates.refresh();
    const links=[...page().matchAll(/<a class="bt" href="([^"]*)"/g)].map(match=>match[1]);
    assert.deepEqual(links,expected?[expected]:[]);
    assert.doesNotMatch(page(),/javascript:|example\.test/);
  }
});

test('a manual check posts with the CSRF token and opens the update log for a new version',async()=>{
  let {seen,context}=harness([{...NEWER,notes:'<img src=x onerror=alert(1)>\n第二行'}]);
  context.A.updatecheck();await settle();
  assert.deepEqual(seen.requests,[{url:'/api/app-update/check',method:'POST',csrf:'installation-token',redirect:'error',cache:'no-store'}]);
  assert.equal(seen.sheets.length,1);
  assert.match(seen.sheets[0].html,/<h3>发现新版本 V1\.228<\/h3><p>当前版本 V1\.227 · 发布于 @2026-12-04T10:00:00Z<\/p><div class="upn" tabindex="0">&lt;img src=x onerror=alert\(1\)&gt;\n第二行<\/div><button class="bt" data-apply>立即更新<\/button><button class="bt g" data-close>稍后再说<\/button>/);
  assert.deepEqual(seen.toasts,[]);

  ({seen,context}=harness([CURRENT]));context.A.updatecheck();await settle();
  assert.deepEqual([seen.sheets.length,seen.toasts],[0,['已是最新版本']]);

  ({seen,context}=harness([{...CURRENT,error:'busy'}]));context.A.updatecheck();await settle();
  assert.deepEqual([seen.sheets.length,seen.toasts],[0,['有任务正在进行，请等任务结束后再更新。']]);

  ({seen,context}=harness([{...CURRENT,state:'failed',error:'invalid'}]));context.A.updatecheck();await settle();
  assert.deepEqual(seen.toasts,['更新信息无法识别，请稍后重试。']);

  ({seen,context}=harness([{...NEWER,hot:false}]));context.A.updatecheck();await settle();
  assert.match(seen.sheets[0].html,/手动安装。<\/p><a class="bt" href="https:[^"]+\.qpkg"/);
  assert.doesNotMatch(seen.sheets[0].html,/data-apply/);
});

test('an expired session sends the browser back to the login page',async()=>{
  const {updates,seen,page}=harness([{status:401}]);
  await updates.refresh();
  assert.deepEqual(seen.assigned,['/login']);
  assert.match(page(),/暂时读不到更新信息/);
});

test('updating asks first, then follows the restart until the new version answers',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  const {updates,seen,context:app}=harness([NEWER,{...NEWER,state:'downloading'},{...NEWER,state:'installing'},new Error('restarting'),{...CURRENT,current:'1.228',latest:'1.228'}]);
  await updates.refresh();
  app.A.updateapply();
  assert.equal(seen.requests.length,1);
  assert.deepEqual([seen.alerts[0].title,seen.alerts[0].body,seen.alerts[0].buttons.map(button=>button[0])],['更新到 V1.228？','更新时应用会重启\n大约一分钟内打不开\n已有备份和设置不受影响',['取消','更新']]);
  seen.alerts[0].buttons[1][1]();await settle();
  assert.deepEqual(seen.requests[1],{url:'/api/app-update/apply',method:'POST',csrf:'installation-token',redirect:'error',cache:'no-store'});
  const step=seen.sheets[0].querySelector('[data-step]');
  assert.match(seen.sheets[0].html,/<h3 data-step>正在下载更新…<\/h3><p>请不要关闭应用或给 NAS 断电。<\/p>/);
  context.mock.timers.tick(1500);await settle();
  assert.equal(step.textContent,'正在安装更新…');
  context.mock.timers.tick(1500);await settle();
  assert.equal(step.textContent,'正在重启应用…');
  assert.equal(seen.reloads,0);
  context.mock.timers.tick(1500);await settle();
  assert.equal(step.textContent,'更新完成，正在刷新…');
  context.mock.timers.tick(800);
  assert.deepEqual([seen.reloads,seen.alerts.length],[1,1]);
});

test('a refused or failed update says whether it started and offers the package when required',async context=>{
  context.mock.timers.enable({apis:['setTimeout']});
  let {updates,seen,context:app}=harness([NEWER,{...NEWER,error:'package_required'}]);
  await updates.refresh();app.A.updateapply();seen.alerts[0].buttons[1][1]();await settle();
  assert.match(seen.sheets[0].html,/^<h3>需要下载安装包<\/h3><p>这个版本不能在线更新，需要下载安装包，在 App Center 手动安装。<\/p><a class="bt" href="https:[^"]+\.qpkg" target="_blank" rel="noopener noreferrer">下载安装包<\/a><button class="bt g" data-close>关闭<\/button>$/);
  assert.equal(seen.alerts.length,1);

  ({updates,seen,context:app}=harness([NEWER,{...NEWER,error:'busy'}]));
  await updates.refresh();app.A.updateapply();seen.alerts[0].buttons[1][1]();await settle();
  assert.deepEqual([seen.sheets.length,seen.alerts[1].title,seen.alerts[1].body],[0,'更新没有开始','有任务正在进行，请等任务结束后再更新。']);

  ({updates,seen,context:app}=harness([NEWER,{...NEWER,state:'downloading'},{...NEWER,state:'failed',error:'unexpected'}]));
  await updates.refresh();app.A.updateapply();seen.alerts[0].buttons[1][1]();await settle();
  context.mock.timers.tick(1500);await settle();
  assert.deepEqual([seen.shut,seen.alerts[1].title,seen.alerts[1].body,seen.reloads],[1,'更新没有完成','更新没有完成，原版本仍可使用。',0]);
});

test('the update module is wired into settings and both copies of the page stay identical',async()=>{
  const read=name=>readFile(new URL(name,import.meta.url),'utf8');
  const [app,css,module,shipped,installed]=await Promise.all(['../webui/js/app.js','../webui/css/app.css','../webui/js/app-update.js','../../../../../shared/webui/js/app-update.js','../webui/app-version.json'].map(read));
  assert.equal(module,shipped);
  assert.match(app,/const updates=installAppUpdate\(ctx\);/);
  assert.match(app,/updates\.dot\(\)/);assert.match(app,/updates\.row\(\)/);
  assert.match(css,/\.udot\{flex:none;width:8px;height:8px;border-radius:50%;background:var\(--rd\)\}/);
  assert.match(installed,/^\{"version":"\d+(?:\.\d+)+"\}\n$/);
});
