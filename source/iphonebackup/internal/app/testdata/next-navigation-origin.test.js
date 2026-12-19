const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {test} = require('node:test');
const roots = [path.resolve(__dirname, '../webui'), path.resolve(__dirname, '../../../../../shared/webui')];

function navigation(root) {
  const app = fs.readFileSync(path.join(root, 'js/app.js'), 'utf8');
  const workflow = fs.readFileSync(path.join(root, 'js/workflow.js'), 'utf8');
  const section = (from, to) => {
    const start = app.indexOf(from), end = app.indexOf(to, start);
    assert.ok(start >= 0 && end > start);
    return app.slice(start, end);
  };
  const timers = [], writes = [], handlers = {};
  const SC = {
    children: [], classList: {contains:()=>false},
    querySelectorAll(selector) {return this.children.filter(e=>selector.includes(':not(.out)') ? !e.classList.contains('out') : true);},
    append(e) {e.remove(); this.children.push(e);},
    insertBefore(e) {e.remove(); this.children.unshift(e);}
  };
  function element(tag, classes) {
    const names = new Set(classes.split(' '));
    const bd = {scrollTop:0, scrollTo({top}) {this.scrollTop=top;}};
    const nb = {classList:{toggle:()=>{}}};
    return {
      get isConnected() {return SC.children.includes(this);},
      classList:{contains:n=>names.has(n), add:(...ns)=>ns.forEach(n=>names.add(n)), remove:(...ns)=>ns.forEach(n=>names.delete(n))},
      remove() {SC.children=SC.children.filter(e=>e!==this);},
      replaceWith(e) {const i=SC.children.indexOf(this); assert.ok(i>=0); SC.children[i]=e;},
      contains:()=>false,
      set innerHTML(html) {
        this.html=html;
        this.title=html.match(/<b class="nt">([^<]*)<\/b>/)?.[1];
        const action=html.match(/class="bb[^"]*" data-a="([^"]+)"/);
        this.button=action ? {dataset:{a:action[1]}, closest:selector=>selector==='.pg'?this:this.button} : null;
      },
      querySelector(selector) {return selector==='.bd'?bd:selector==='.nb'?nb:selector==='.bb'?this.button:selector==='.nt'?{textContent:this.title}:null;}
    };
  }
  const titles = {devs:'我的设备',home:'概览',tasks:'任务',set:'设置',sys:'系统设置',alltasks:'全部任务',allbk:'全部备份记录',bkd:'备份详情',logs:'日志与诊断',archiveManage:'管理备份',archiveFiles:'浏览备份',live:'查看手机',files:'文件',notifications:'通知设置',encrypt:'备份加密'};
  const S = {tab:'devs',dev:null,st:[],devices:[{id:'A',name:'设备A'},{id:'B',name:'设备B'}],set:null,setDev:null};
  const P = Object.fromEntries(Object.entries(titles).map(([name,title])=>[name,()=>[title,'',{back:'错误的固定目标'}]]));
  const OPEN = {}, A = {}, RESUME = {};
  const loadSettings = async()=>{S.set={device:S.dev}; S.setDev=S.dev;};
  const context = vm.createContext({S,P,OPEN,A,RESUME,SC,TABS:[['home','phone','概览'],['bk','arch','备份'],['tasks','clock','任务'],['set','gear','设置']],
    isDev:n=>['home','bk','tasks','set'].includes(n), cur:()=>S.devices.find(d=>d.id===S.dev), cfg:()=>S.setDev===S.dev?S.set:null,
    el:element, esc:x=>String(x), t:x=>x,T:x=>x,ic:()=>'',deviceKind:()=>'',busyDev:()=>false,startupNotice:()=>'',note:()=>'',
    $:()=>null,tabs:()=>{},document:{activeElement:null,addEventListener:(name,handler)=>{handlers[name]=handler;}},
    setTimeout:fn=>{timers.push(fn);}, afterTransition:(_e,_property,done)=>timers.push(done),requestAnimationFrame:fn=>fn(),rememberNavigation:()=>writes.push([S.tab,S.dev]),
    run:fn=>Promise.resolve().then(fn),loadSettings,ctx:{loadSettings},identity:()=>()=>true,policyStatus:()=>'',pollPolicy:async()=>{}});
  vm.runInContext(section('function mk(', 'let sideSig=') + section('function go(', 'let toastTimer;') + '\nglobalThis.navigation={nav,go,back,draw,openPage,pages};',context);
  vm.runInContext('A.go='+app.match(/^go:(.+),$/m)[1]+';',context);
  const policy = app.match(/\npolicy:id=>\{[\s\S]*?\n\},/);
  assert.ok(policy);
  vm.runInContext('A.policy='+policy[0].replace(/^\npolicy:/,'').replace(/,$/,'')+';'+workflow.match(/  P\.workflowPolicy=[^\n]+/)[0]+workflow.match(/  OPEN\.workflowPolicy=[^\n]+/)[0],context);
  vm.runInContext(app.match(/document\.addEventListener\('click',e=>\{const x=[^\n]+/)[0],context);
  A.back=context.navigation.back;
  A.policy=context.A.policy;
  const api = {...context.navigation,S,P,SC,A,OPEN,RESUME,writes};
  api.flush=()=>{timers.splice(0).forEach(fn=>fn());};
  api.top=()=>api.pages().at(-1);
  api.click=button=>handlers.click({target:button});
  api.nav('devs');
  return api;
}

for (const root of roots) {
  const label = path.relative(roots[0], root) || 'embedded';
  const more = fs.readFileSync(path.join(root, 'js/more.js'), 'utf8');
  const start = more.indexOf('  P.logs=()=>{'), end = more.indexOf('\n  OPEN.logs=', start);
  assert.ok(start >= 0 && end > start);
  for (const [parent, expected] of [['sys', '系统设置'], ['encrypt', '备份加密']]) {
    test(`${label}: diagnostic back label follows ${parent}`, () => {
      const context = vm.createContext({P:{}, S:{st:[{n:parent},{n:'logs'}]}, D:{data:null}, t:x=>x, T:x=>x, segs:()=>'', waiting:()=>'', copyIcon:''});
      vm.runInContext(more.slice(start, end), context);
      assert.equal(context.P.logs()[2].back, expected);
    });
  }
  test(`${label}: system settings keep inner destinations`, () => {
    const app = fs.readFileSync(path.join(root, 'js/app.js'), 'utf8');
    const renderer = app.match(/\nsys:\(\)=>\{([\s\S]*?)\n\},\ngone:/);
    assert.ok(renderer);
    assert.match(renderer[1], /a:'go:allbk'/);
    assert.match(renderer[1], /a:'go:logs'/);
    assert.doesNotMatch(renderer[1], /a:'tab:(?:allbk|logs)'/);
    assert.match(app, /notifications:\(\)=>openPage\(OPEN.notifications\)/);
  });
  for (const [tab, source, target] of [['tasks','A','A'],['tasks','A','B'],['alltasks',null,'B'],['alltasks','A','B'],['set','A','A']]) {
    test(`${label}: ${tab}/${source} -> policy/${target} returns to the actual source and device`, async()=>{
      const f=navigation(root); f.nav(tab,source);
      const sourcePage=f.top(); sourcePage.querySelector('.bd').scrollTop=218;
      await f.A.policy(target);
      assert.equal(f.S.tab,tab); assert.equal(f.S.dev,target);
      assert.equal(f.S.st.at(-1).n,'workflowPolicy'); assert.equal(f.S.st.length,2);
      assert.equal(f.top().title,'历史策略状态'); assert.equal(f.top().button.dataset.a,'back');
      f.click(f.top().button);
      assert.equal(f.S.tab,tab); assert.equal(f.S.dev,source); assert.equal(f.S.st.at(-1).n,tab);
      assert.equal(f.top().querySelector('.bd').scrollTop,218);
      assert.equal(f.top().title,sourcePage.title);
      f.flush(); assert.equal(f.SC.children.length,1);
    });
  }
  for (const chain of [['sys','allbk','bkd','archiveFiles'],['sys','allbk','bkd','archiveManage'],['sys','logs'],['set','encrypt','logs'],['home','live','files','files'],['sys','notifications']]) {
    test(`${label}: nested ${chain.join(' -> ')} pops one actual page at a time`,()=>{
      const f=navigation(root); f.nav(chain[0],'A');
      chain.slice(1).forEach((name,i)=>f.go(name,String(i)));
      for(let i=chain.length-1;i>0;i--){
        f.click(f.top().button);
        assert.equal(f.S.st.at(-1).n,chain[i-1]); assert.equal(f.S.tab,chain[0]); assert.equal(f.S.dev,'A');
        assert.equal(f.top().title,f.S.st.at(-1).title);
      }
      f.flush(); assert.equal(f.SC.children.length,1);
    });
  }
  test(`${label}: a device root returns to the exact previous nested management page`,()=>{
    const f=navigation(root); f.nav('sys'); f.go('allbk'); f.go('bkd','point');
    f.top().querySelector('.bd').scrollTop=391;
    f.nav('set','B'); f.back();
    assert.equal(f.S.tab,'sys'); assert.equal(f.S.dev,null);
    assert.deepEqual(Array.from(f.S.st,x=>x.n),['sys','allbk','bkd']);
    assert.equal(f.S.st.at(-1).arg,'point'); assert.equal(f.top().querySelector('.bd').scrollTop,391);
    f.back(); assert.equal(f.top().title,'全部备份记录');
  });
  test(`${label}: return checkpoints survive a cleared cache`,()=>{
    const f=navigation(root); f.nav('sys','A'); f.go('allbk'); f.go('bkd','point');
    f.top().querySelector('.bd').scrollTop=123;
    f.nav('set','B'); f.nav('tasks','B'); f.back();
    assert.equal(f.S.tab,'sys'); assert.equal(f.S.dev,'A'); assert.equal(f.S.st.at(-1).n,'bkd');
    assert.equal(f.top().querySelector('.bd').scrollTop,123);
  });
  test(`${label}: selecting the current tab from a cross-device detail restores the root device`,async()=>{
    const f=navigation(root); f.nav('tasks','A'); await f.A.policy('B'); f.nav('tasks','B');
    assert.equal(f.S.st.length,1); assert.equal(f.S.dev,'A'); assert.equal(f.writes.at(-1)[1],'A');
  });
  test(`${label}: settings open their current-device policy without an explicit argument`,async()=>{
    const f=navigation(root); f.nav('set','A'); await f.A.go('workflowPolicy');
    assert.equal(f.S.st.at(-1).n,'workflowPolicy'); assert.equal(f.S.dev,'A'); f.back(); assert.equal(f.top().title,'设置');
  });
  test(`${label}: manager caches cannot restore the previous selected device`,async()=>{
    const f=navigation(root); f.nav('home','A'); f.nav('alltasks','A'); f.nav('home','B'); f.nav('alltasks','B');
    await f.A.policy('B'); f.back(); assert.equal(f.S.dev,'B'); assert.equal(f.S.st.at(-1).n,'alltasks');
  });
  test(`${label}: restoring a cached child retains the frame bound to its DOM handlers`,()=>{
    const f=navigation(root); f.nav('home','A'); f.go('live'); f.go('files','folder');
    const frame=f.S.st.at(-1),page=f.top(); let searched=false;
    page.search=()=>{if(f.S.st.at(-1)===frame)searched=true;};
    f.nav('sys','A'); f.back();
    assert.equal(f.S.st.at(-1),frame); assert.equal(f.top(),page); page.search(); assert.equal(searched,true);
  });
  test(`${label}: rebuilding multiple pages binds each DOM handler to its own frame`,()=>{
    const f=navigation(root); f.nav('home','A');
    f.P.live=()=>['查看手机','',{wire:page=>{page.frame=f.S.st.at(-1);}}];
    f.P.files=()=>['文件','',{wire:page=>{page.frame=f.S.st.at(-1);}}];
    f.go('live'); f.go('files','folder'); const source=f.S.st.slice();
    f.nav('set','B'); f.back();
    assert.equal(f.top().frame,source[2]); f.back();
    assert.equal(f.top().frame,source[1]); assert.equal(f.S.st.at(-1),source[1]);
  });
  test(`${label}: returning resumes reads without pushing an extra page`,async()=>{
    const f=navigation(root); f.nav('home','A'); f.go('live'); let resumes=0;
    f.RESUME.live=()=>resumes++; f.nav('sys','A'); f.back(); await Promise.resolve();
    assert.equal(resumes,1); assert.equal(f.S.st.length,2); assert.equal(f.S.st.at(-1).n,'live');
  });
  test(`${label}: deferred opens cannot land on a different source page`,async()=>{
    const f=navigation(root); f.nav('tasks','A'); const pending=f.A.policy('A'); f.nav('set','A'); await pending;
    assert.equal(f.S.st.length,1); assert.equal(f.top().title,'设置');
    const nested=f.openPage(()=>f.go('files')); f.go('live'); await nested;
    assert.equal(f.S.st.at(-1).n,'live');
  });
  test(`${label}: an outgoing page cannot dispatch its old back button again`,()=>{
    const f=navigation(root); f.nav('sys'); f.go('allbk'); f.go('bkd');
    const outgoing=f.top().button; f.click(outgoing); f.click(outgoing);
    assert.equal(f.S.st.at(-1).n,'allbk');
    f.flush(); assert.equal(f.SC.children.length,2);
  });
}
