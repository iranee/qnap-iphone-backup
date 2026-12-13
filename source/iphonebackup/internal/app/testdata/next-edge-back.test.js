import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
const {installEdgeBack}=await import('../webui/js/edge-back.js');

// Offline fixtures only: a fake page and touch events drive the real gesture module.
function fixture({left=0,width=390,blocked=false,button=true,disabled=false}={}){
  const handlers={},clicks=[];
  const makePage=()=>{
    const back=button?{disabled,offsetParent:{},click:()=>clicks.push(state.key)}:null;
    const page={style:{transition:'',transform:''},isConnected:true,clientWidth:width,back,
      querySelector:selector=>selector==='.nb .bb'?page.back:null,getBoundingClientRect:()=>({left})};
    return page;
  };
  const state={page:null,key:'home|device|2',blocked};
  state.page=makePage();
  installEdgeBack({root:{addEventListener:(name,fn,options)=>{handlers[name]={fn,options}}},topPage:()=>state.page,blocked:()=>state.blocked,key:()=>state.key});
  const inside=page=>({closest:selector=>selector==='.pg'?page:null});
  const fire=(name,x,y,{at=0,target=inside(state.page),touches=1,cancelable=true}={})=>{
    const event={touches:Array.from({length:touches},()=>({clientX:x,clientY:y})),timeStamp:at,target,cancelable,defaultPrevented:false,preventDefault(){this.defaultPrevented=true}};
    handlers[name].fn(event);return event;
  };
  return {state,handlers,clicks,makePage,fire,inside};
}

test('touch listeners can cancel the horizontal drag but never block ordinary taps',()=>{
  const f=fixture();
  assert.deepEqual(Object.keys(f.handlers).sort(),['touchcancel','touchend','touchmove','touchstart']);
  assert.equal(f.handlers.touchmove.options.passive,false);
  for(const name of ['touchstart','touchend','touchcancel'])assert.equal(f.handlers[name].options.passive,true,name);
});

test('dragging from the left edge follows the finger and goes back past one third',()=>{
  const f=fixture(),page=f.state.page;
  f.fire('touchstart',10,300);
  assert.equal(f.fire('touchmove',13,301,{at:10}).defaultPrevented,false);assert.equal(page.style.transform,'');
  assert.equal(f.fire('touchmove',60,304,{at:200}).defaultPrevented,true);
  assert.equal(page.style.transition,'none');assert.equal(page.style.transform,'translateX(50px)');
  f.fire('touchmove',170,306,{at:900});assert.equal(page.style.transform,'translateX(160px)');
  f.fire('touchend',0,0,{touches:0});
  assert.deepEqual(f.clicks,['home|device|2']);assert.equal(page.style.transition,'');assert.equal(page.style.transform,'');
});

test('a short slow drag snaps back and a quick flick goes back',()=>{
  const slow=fixture();
  slow.fire('touchstart',5,100);slow.fire('touchmove',40,100,{at:300});slow.fire('touchmove',90,100,{at:900});slow.fire('touchend',0,0,{touches:0});
  assert.deepEqual(slow.clicks,[]);assert.equal(slow.state.page.style.transform,'');assert.equal(slow.state.page.style.transition,'');
  const flick=fixture();
  flick.fire('touchstart',5,100);flick.fire('touchmove',30,100,{at:20});flick.fire('touchmove',70,101,{at:60});flick.fire('touchend',0,0,{touches:0});
  assert.equal(flick.clicks.length,1);
  const back=fixture();
  back.fire('touchstart',5,100);back.fire('touchmove',200,100,{at:300});back.fire('touchmove',20,100,{at:900});back.fire('touchend',0,0,{touches:0});
  assert.deepEqual(back.clicks,[]);
});

test('vertical scrolling, leftward moves and non-edge touches are left alone',()=>{
  for(const [x0,x1,y1,options] of [[10,14,360,{}],[10,2,300,{}],[60,260,300,{}],[10,200,300,{cancelable:false}]]){
    const f=fixture();
    f.fire('touchstart',x0,300);
    const moved=f.fire('touchmove',x1,y1,{at:100,...options});f.fire('touchmove',x1+150,y1,{at:200,...options});f.fire('touchend',0,0,{touches:0});
    assert.equal(moved.defaultPrevented,false);assert.deepEqual(f.clicks,[]);assert.equal(f.state.page.style.transform,'');
  }
});

test('nothing happens without a usable back button, under a sheet, outside the page or with two fingers',()=>{
  const run=(options,start={})=>{
    const f=fixture(options);
    f.fire('touchstart',10,300,start);f.fire('touchmove',220,300,{at:100});f.fire('touchend',0,0,{touches:0});
    assert.deepEqual(f.clicks,[]);assert.equal(f.state.page.style.transform,'');
  };
  run({button:false});run({disabled:true});run({blocked:true});
  run({},{target:{closest:()=>null}});run({},{touches:2});
  const hidden=fixture();hidden.state.page.back.offsetParent=null;
  hidden.fire('touchstart',10,300);hidden.fire('touchmove',220,300,{at:100});hidden.fire('touchend',0,0,{touches:0});
  assert.deepEqual(hidden.clicks,[]);
  const second=fixture();
  second.fire('touchstart',10,300);second.fire('touchmove',120,300,{at:100});second.fire('touchmove',220,300,{at:200,touches:2});
  assert.equal(second.state.page.style.transform,'');second.fire('touchend',0,0,{touches:0});assert.deepEqual(second.clicks,[]);
  const cancelled=fixture();
  cancelled.fire('touchstart',10,300);cancelled.fire('touchmove',220,300,{at:100});cancelled.fire('touchcancel',0,0,{touches:0});
  assert.equal(cancelled.state.page.style.transform,'');cancelled.fire('touchend',0,0,{touches:0});assert.deepEqual(cancelled.clicks,[]);
});

test('the edge is measured from the page, so the wide layout with a sidebar works too',()=>{
  const f=fixture({left:230,width:600});
  f.fire('touchstart',10,300);f.fire('touchmove',300,300,{at:100});f.fire('touchend',0,0,{touches:0});
  assert.deepEqual(f.clicks,[]);
  f.fire('touchstart',240,300);f.fire('touchmove',480,300,{at:100});f.fire('touchend',0,0,{touches:0});
  assert.equal(f.clicks.length,1);
});

test('a redraw during the drag keeps the gesture; leaving the page drops it',()=>{
  const redraw=fixture(),old=redraw.state.page;
  redraw.fire('touchstart',10,300);redraw.fire('touchmove',100,300,{at:100});
  old.isConnected=false;redraw.state.page=redraw.makePage();
  redraw.fire('touchmove',200,300,{at:200});
  assert.equal(redraw.state.page.style.transform,'translateX(190px)');
  redraw.fire('touchend',0,0,{touches:0});
  assert.equal(redraw.clicks.length,1);assert.equal(redraw.state.page.style.transform,'');
  const popped=fixture(),first=popped.state.page;
  popped.fire('touchstart',10,300);popped.fire('touchmove',200,300,{at:100});
  popped.state.page=popped.makePage();popped.state.key='home|device|1';
  popped.fire('touchend',0,0,{touches:0});
  assert.deepEqual(popped.clicks,[]);assert.equal(first.style.transform,'');
  const replaced=fixture();
  replaced.fire('touchstart',10,300);replaced.fire('touchmove',200,300,{at:100});
  replaced.state.page=replaced.makePage();
  replaced.fire('touchend',0,0,{touches:0});
  assert.deepEqual(replaced.clicks,[],'a still-connected page that is no longer on top was already left');
});

test('the main page installs the gesture on the real page stack',async()=>{
  const source=await readFile(new URL('../webui/js/app.js',import.meta.url),'utf8');
  assert.match(source,/import \{installEdgeBack\} from '\.\/edge-back\.js\?v=[^']+';/);
  assert.match(source,/installEdgeBack\(\{root:document,topPage:\(\)=>pages\(\)\.at\(-1\),blocked:\(\)=>SC\.classList\.contains\('lk'\),key:/);
  assert.equal(source.includes('\u0000'),false);
});
