import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const source=fs.readFileSync(new URL('../webui/js/onboarding.js',import.meta.url),'utf8');
const A='00008150-000A11111111401C',B='00008150-000B22222222401C';
const settle=async()=>{for(let i=0;i<12;i++)await new Promise(resolve=>setImmediate(resolve))};

function node(){
  const classes=new Set(),children=new Map(),listeners={};
  return {dataset:{},style:{},hidden:false,disabled:false,textContent:'',innerHTML:'',className:'',listeners,
    classList:{toggle:(name,on)=>on?classes.add(name):classes.delete(name),contains:name=>classes.has(name),add:name=>classes.add(name),remove:name=>classes.delete(name)},
    addEventListener(type,fn){listeners[type]=fn},setAttribute(){},removeAttribute(){},getAttribute:()=>null,
    replaceChildren(){},appendChild(){},querySelectorAll:()=>[],
    querySelector(selector){if(!children.has(selector))children.set(selector,node());return children.get(selector)}};
}
function fixture(wifi=()=>({status:200,data:{wifi_state:'enabled',wifi_enabled:true,error:false}})){
  const ids=new Map(),selectors=new Map(),requests=[],sources=[],timers=[];
  let token='';
  const guide=new Proxy({},{get:(_,key)=>['connectionInstructions','wifiFlow','conditions','stepTitles','stepSubs'].includes(key)?['a','b','c','d']:String(key)});
  const discovery=()=>({active:!!token,requested:!!token,supported:true,confirmed:!!token,expires_at:token?Math.floor(Date.now()/1000)+300:0,retained_devices:0,token});
  const reply=data=>Promise.resolve({ok:true,status:200,json:async()=>data});
  const context=vm.createContext({console,Date,Promise,Uint8Array,Array,JSON,Math,Number,String,Object,Set,Error,AbortController,encodeURIComponent,
    document:{body:{dataset:{csrf:'csrf'}},getElementById(id){if(!ids.has(id))ids.set(id,node());return ids.get(id)},
      querySelector(selector){if(!selectors.has(selector))selectors.set(selector,node());return selectors.get(selector)},querySelectorAll:()=>[],createElement:()=>node()},
    IPhoneBackupI18n:{writeStorage(){},readStorage:()=>'',tree:()=>guide,t:key=>key,message:()=>'',apply(){},setTimezone(){},
      fetch(url,options){
        const body=options.body?JSON.parse(options.body):null;requests.push({url,method:options.method,body});
        if(url==='/api/usb-discovery'&&body?.action==='start')token=body.token;
        if(url.startsWith('/api/wifi-setup/')){const answer=wifi(requests.filter(item=>item.url.startsWith('/api/wifi-setup/')).length);return Promise.resolve({ok:answer.status<400,status:answer.status,json:async()=>answer.data})}
        return reply(url==='/api/usb-discovery'?discovery():{pairing_state:'checking'});
      }},
    EventSource:class{constructor(url){this.url=url;sources.push(this)}close(){}}});
  context.window={setTimeout:(fn,ms)=>timers.push({fn,ms}),clearTimeout(){},crypto:{getRandomValues:bytes=>bytes.fill(7)},addEventListener(){}};
  vm.runInContext(source,context);
  const device=(udid,pairing_state='unknown')=>({udid,name:udid.slice(-4),online:true,conn:'usb',pairing_state});
  return {requests,device,timers,
    node:id=>ids.get(id),
    wifi:()=>requests.filter(item=>item.url.startsWith('/api/wifi-setup/')),
    added:(udid,wifi_enabled=null)=>({...device(udid,'paired'),operations_available:true,details:{wifi_enabled}}),
    pairs:()=>requests.filter(item=>item.url.startsWith('/api/pair/')),
    click:(id,event={})=>ids.get(id).listeners.click(event),
    async start(){ids.get('completeWifi').listeners.click();await settle()},
    async snapshot(discovery_devices,devices=[]){sources.at(-1).onmessage({data:JSON.stringify({devices,discovery_devices,usb_discovery:discovery()})});await settle()}};
}

test('one recognised USB device gets exactly one automatic pairing check per discovery',async()=>{
  const f=fixture();
  await f.snapshot([f.device(A)]);
  assert.equal(f.pairs().length,0,'no pairing before the user starts adding');
  await f.start();await f.snapshot([f.device(A)]);
  assert.equal(f.pairs().length,1);
  assert.equal(f.pairs()[0].url,'/api/pair/'+A);assert.equal(f.pairs()[0].method,'POST');
  assert.match(f.pairs()[0].body.discovery_token,/^[0-9a-f]{32}$/);
  await f.snapshot([f.device(A)]);await f.snapshot([f.device(A,'failed')]);await f.snapshot([f.device(A)]);
  assert.equal(f.pairs().length,1,'a repeated or failed status must wait for the retry button');
  await f.snapshot([f.device(A,'failed')]);f.click('checkPair');await settle();
  assert.equal(f.pairs().length,2,'the retry button still works');
});

for(const state of ['checking','waiting_for_trust','paired','failed'])test('no automatic pairing when the device already reports '+state,async()=>{
  const f=fixture();await f.start();await f.snapshot([f.device(A,state)]);
  assert.equal(f.pairs().length,0);
});

test('several USB devices wait for an explicit choice before pairing',async()=>{
  const f=fixture();await f.start();await f.snapshot([f.device(A),f.device(B)]);
  assert.equal(f.pairs().length,0);
  f.click('deviceChoices',{target:{closest:()=>({dataset:{device:B}})}});await settle();
  assert.equal(f.pairs().length,1);assert.equal(f.pairs()[0].url,'/api/pair/'+B);
});

test('a phone trusted before the add button is pressed still gets Wi-Fi turned on once, on this page',async()=>{
  const f=fixture();await f.start();
  await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.pairs().length,0,'an already trusted phone needs no pairing request');
  assert.equal(f.wifi().length,1);
  assert.equal(f.wifi()[0].url,'/api/wifi-setup/'+A);assert.equal(f.wifi()[0].method,'POST');assert.equal(f.wifi()[0].body,null);
  assert.equal(f.node('wifiTitle').textContent,'wifiOn');assert.equal(f.node('s4Lead').textContent,'doneLeadWifi');
  assert.equal(f.node('connectionPill').textContent,'wiredWifi');
  assert.equal(f.node('openConsole').hidden,false);assert.equal(f.node('retryWifi').hidden,true);
  await f.snapshot([f.device(A,'paired')],[f.added(A)]);await f.snapshot([f.device(A,'paired')],[f.added(A,true)]);
  assert.equal(f.wifi().length,1,'later status updates must not repeat it');
});

test('a phone trusted during the flow gets Wi-Fi turned on only after it is added',async()=>{
  const f=fixture();await f.start();
  await f.snapshot([f.device(A)]);
  assert.equal(f.pairs().length,1);assert.equal(f.wifi().length,0);
  await f.snapshot([f.device(A,'paired')]);
  assert.equal(f.wifi().length,0,'paired but not yet listed as an added device');
  await f.snapshot([f.device(A,'paired')],[{...f.added(A),operations_available:false}]);
  assert.equal(f.wifi().length,0,'the device cannot take commands yet');
  await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.wifi().length,1);
});

test('Wi-Fi that is already on is reported without another request',async()=>{
  const f=fixture();await f.start();
  await f.snapshot([f.device(A,'paired')],[f.added(A,true)]);
  assert.equal(f.wifi().length,0);
  assert.equal(f.node('wifiTitle').textContent,'wifiOn');assert.equal(f.node('openConsole').hidden,false);
});

test('a failed Wi-Fi attempt names the reason and waits for the retry button',async()=>{
  let fail=true;
  const f=fixture(()=>fail?{status:409,data:{wifi_state:'trust_required',wifi_enabled:null,error:true}}:{status:200,data:{wifi_state:'enabled',wifi_enabled:true,error:false}});
  await f.start();await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.wifi().length,1);
  assert.equal(f.node('wifiTitle').textContent,'wifiOff');
  assert.equal(f.node('wifiDetail').textContent,'guide.wifiFailed.trust_required');
  assert.equal(f.node('s4Lead').textContent,'doneLeadWired');assert.equal(f.node('connectionPill').textContent,'wired');
  assert.equal(f.node('retryWifi').hidden,false);assert.equal(f.node('openConsole').hidden,false,'the device is added either way');
  await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.wifi().length,1,'no automatic second attempt');
  fail=false;f.click('retryWifi');await settle();
  assert.equal(f.wifi().length,2);assert.equal(f.node('wifiTitle').textContent,'wifiOn');assert.equal(f.node('retryWifi').hidden,true);
});

test('a device still busy right after pairing is retried instead of reported as failed',async()=>{
  const f=fixture(count=>count===1?{status:409,data:{error:true,code:'api.busy'}}:{status:200,data:{wifi_state:'enabled',wifi_enabled:true,error:false}});
  await f.start();await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.wifi().length,1);
  assert.equal(f.node('wifiTitle').textContent,'wifiWorking');assert.equal(f.node('openConsole').hidden,true);
  const retry=f.timers.filter(timer=>timer.ms===2000).at(-1);assert.ok(retry,'a 2 second retry is scheduled');
  retry.fn();await settle();
  assert.equal(f.wifi().length,2);assert.equal(f.node('wifiTitle').textContent,'wifiOn');assert.equal(f.node('openConsole').hidden,false);
});

test('an unsupported device is told to keep using the cable and offers no retry',async()=>{
  const f=fixture(()=>({status:502,data:{wifi_state:'unsupported',wifi_enabled:null,error:true}}));
  await f.start();await f.snapshot([f.device(A,'paired')],[f.added(A)]);
  assert.equal(f.node('wifiDetail').textContent,'guide.wifiFailed.unsupported');assert.equal(f.node('retryWifi').hidden,true);
});
