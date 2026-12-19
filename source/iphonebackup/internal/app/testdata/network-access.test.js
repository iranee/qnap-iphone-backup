import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import {readFile} from 'node:fs/promises';

for(const [side,path] of [['mirror','../webui/js/'],['shared','../../../../../shared/webui/js/']]){
  const source=await readFile(new URL(path+'app.js',import.meta.url),'utf8');
  const catalogSource=await readFile(new URL(path+'catalog-next.js',import.meta.url),'utf8');
  const catalogContext=vm.createContext({});
  vm.runInContext(catalogSource.replace('export default','globalThis.catalog='),catalogContext);
  const catalog=catalogContext.catalog;
  const section=(from,to)=>{const start=source.indexOf(from),end=source.indexOf(to,start);assert.ok(start>=0&&end>start);return source.slice(start,end)};
  function fixture(state={},response={ok:true,status:200,value:{scope:'wan',client_local:true}}){
    const calls=[],alerts=[],errors=[],toasts=[];
    const S={networkAccess:'lan',clientLocal:true,auth:true,...state};
    const context=vm.createContext({S,AbortSignal,JSON,Error,t:x=>x,T:x=>x,getLocale:()=>'zh-CN',draw:()=>calls.push('draw'),toast:x=>toasts.push(x),fail:x=>errors.push(x),
      fetch:async(url,options)=>{calls.push({url,options});if(response.throw)throw response.throw;return {ok:response.ok,status:response.status,json:async()=>response.value}},
      pick:(title,options,current,done)=>{context.selection={title,options,current,done};return 'picker'},
      alertx:(title,text,buttons)=>{alerts.push({title,text,buttons});return 'alert'}});
    vm.runInContext("let csrf='test-token';\n"+section('async function accessReq(','async function signOut(')+'\nglobalThis.open=pickAccess;',context);
    context.open();
    return {context,S,calls,alerts,errors,toasts,choose:value=>context.selection.done(value)};
  }
  test(`${side}: access range is in General before QR and boot defaults to lan`,()=>{
    const general=section('  const general=grp(','\n');
    assert.ok(general.indexOf("row(T('访问范围')")<general.indexOf("row(T('手机扫码打开')"));
    assert.match(general,/a:'pick:access',i:\['globe','#30b0c7'\]/);
    assert.match(source,/if\(k==='access'\)return pickAccess\(\)/);
    assert.match(source,/S.networkAccess=s.network_access==='wan'\?'wan':'lan';S.clientLocal=s.client_local===true;/);
    const f=fixture();
    assert.equal(f.context.selection.title,'访问范围');
    assert.deepEqual(Array.from(f.context.selection.options,x=>Array.from(x)),[['lan','仅局域网','只有家里网络或 VPN 里的设备能打开。'],['wan','允许外网访问','通过端口转发等方式从外网也能打开。连接没有加密，建议先开启登录。']]);
  });
  test(`${side}: choosing current scope never saves or confirms`,async()=>{
    for(const networkAccess of ['lan','wan']){const f=fixture({networkAccess});await f.choose(networkAccess);assert.equal(f.calls.length,0);assert.equal(f.alerts.length,0)}
  });
  for(const auth of [false,true])test(`${side}: enabling WAN confirms, auth=${auth}`,async()=>{
    const f=fixture({auth});assert.equal(f.choose('wan'),'alert');assert.equal(f.calls.length,0);
    assert.match(f.alerts[0].text,/知道地址的人都能尝试打开这个页面，连接没有加密/);
    assert.equal(f.alerts[0].text.includes('你还没有开启登录'),!auth);
    assert.equal(f.alerts[0].buttons[1][2],'dn');
    await f.alerts[0].buttons[1][1]();
    assert.equal(f.calls[0].url,'/api/preferences/network-access');
    const o=f.calls[0].options;
    assert.equal(o.method,'POST');assert.equal(o.credentials,'same-origin');assert.equal(o.cache,'no-store');assert.equal(o.redirect,'error');
    assert.equal(o.headers['X-IPhoneBackup-CSRF'],'test-token');assert.equal(o.headers['Content-Type'],'application/json');assert.equal(o.body,'{"scope":"wan"}');assert.ok(o.signal);
    assert.equal(f.S.networkAccess,'wan');assert.equal(f.calls[1],'draw');assert.deepEqual(f.toasts,['已保存']);assert.equal(f.errors.length,0);
  });
  test(`${side}: remote switch to LAN confirms and cancel makes no request`,async()=>{
    const f=fixture({networkAccess:'wan',clientLocal:false});f.choose('lan');
    assert.match(f.alerts[0].text,/现在这个连接会立即断开/);assert.equal(f.alerts[0].buttons[0][1],undefined);assert.equal(f.calls.length,0);
    await f.alerts[0].buttons[1][1]();assert.equal(f.S.networkAccess,'lan');assert.equal(f.calls[0].options.body,'{"scope":"lan"}');
  });
  test(`${side}: local switch to LAN saves without confirmation`,async()=>{
    const f=fixture({networkAccess:'wan'});await f.choose('lan');assert.equal(f.alerts.length,0);assert.equal(f.S.networkAccess,'lan');assert.deepEqual(f.toasts,['已保存']);
  });
  test(`${side}: failed save keeps scope and reports the error`,async()=>{
    for(const response of [{ok:false,status:500,value:{error:'保存失败',code:'config-save-failed'}},{throw:new Error('offline')}]){
      const f=fixture({networkAccess:'wan'},response);await f.choose('lan');assert.equal(f.S.networkAccess,'wan');assert.equal(f.errors.length,1);assert.equal(f.toasts.length,0);assert.equal(f.calls.includes('draw'),false);
    }
  });
  test(`${side}: every access string has English in catalog-next`,()=>{
    const labels=['访问范围','仅局域网','允许外网访问','改为仅局域网','只有家里网络或 VPN 里的设备能打开。','通过端口转发等方式从外网也能打开。连接没有加密，建议先开启登录。','允许外网访问后，知道地址的人都能尝试打开这个页面，连接没有加密。','你还没有开启登录，建议先在“用户”里设置用户名和密码。','改为仅局域网后，你现在这个连接会立即断开，之后只能在家里的网络中打开。','已保存'];
    for(const key of labels){assert.equal(typeof catalog[key]?.[0],'string',key);assert.ok(!/[\u4e00-\u9fff]/.test(catalog[key][0]),key)}
  });
}
