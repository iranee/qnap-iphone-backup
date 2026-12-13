import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {batteryIcon} from '../webui/js/ui.js';

const level=html=>html.match(/<path transform="translate\(\.5 1\.5\)" d="([^"]*)" fill="([^"]*)"\/>/).slice(1);
const edge=shape=>Math.max(...[...shape.matchAll(/[MHA][^MHVAz]*?(-?[\d.]+)(?= -?[\d.]+V|V)/g)].map(match=>Number(match[1])));

test('the filled part follows the real percentage and a full battery fills the body',()=>{
  assert.equal(level(batteryIcon(0))[0],'');
  let last=0;
  for(const percent of [1,5,16,20,37,50,72,84,90,99,100]){
    const reach=edge(level(batteryIcon(percent))[0]);
    assert.ok(Math.abs(reach-23*percent/100)<0.011,`${percent}% must reach ${23*percent/100}, got ${reach}`);
    assert.ok(reach>last);last=reach;
  }
  assert.equal(level(batteryIcon(100))[0],'M3.8 0H19.2A3.8 3.8 0 0 1 23 3.8V8.2A3.8 3.8 0 0 1 19.2 12H3.8A3.8 3.8 0 0 1 0 8.2V3.8A3.8 3.8 0 0 1 3.8 0z');
});

test('unknown and out-of-range values never draw outside the body',()=>{
  for(const value of [NaN,undefined,null,'80',-5])assert.equal(level(batteryIcon(value))[0],'');
  assert.equal(batteryIcon(140),batteryIcon(100));
});

test('charging turns the battery green with an outlined white bolt',()=>{
  const idle=batteryIcon(72),charging=batteryIcon(72,true);
  assert.equal(level(idle)[1],'currentColor');assert.match(idle,/data-state="normal"/);assert.doesNotMatch(idle,/stroke=/);
  assert.equal(level(charging)[1],'#34c759');assert.match(charging,/data-state="charging"/);
  assert.match(charging,/<path d="[^"]+" fill="#fff" stroke="#1c1c1e" stroke-width="1\.2" stroke-linejoin="round" paint-order="stroke"\/><\/svg>$/);
  assert.equal(level(charging)[0],level(idle)[0]);
});

test('a low battery is red unless it is charging',()=>{
  assert.equal(level(batteryIcon(20))[1],'#ff3b30');assert.match(batteryIcon(20),/data-state="low"/);
  assert.equal(level(batteryIcon(21))[1],'currentColor');
  assert.equal(level(batteryIcon(8,true))[1],'#34c759');
});

test('every battery reading uses the shared icon at text height',async()=>{
  const read=name=>readFile(new URL('../webui/'+name,import.meta.url),'utf8');
  const [app,more,css]=await Promise.all(['js/app.js','js/more.js','css/app.css'].map(read));
  assert.match(app,/<small>\$\{T\('电量'\)\}<\/small><b>\$\{battery\}\$\{batteryIcon\(d\.battery,charging\)\}<\/b>/);assert.match(app,/const charging=known&&isCharging\(d\);/);
  assert.match(app,/<span class="bp"/);assert.match(app,/\$\{Math\.round\(d\.battery\)\}%\$\{batteryIcon\(d\.battery,isCharging\(d\)\)\}<\/span>/);
  assert.match(app,/row\(T\('电量'\),\{v:Math\.round\(d\.battery\)\+'%'\+batteryIcon\(d\.battery,isCharging\(d\)\)\}\)/);
  assert.match(app,/const isCharging=d=>d\.charging===true&&d\.native\?\.charging_known!==false;/);
  assert.match(more,/k==='batteryPercent'&&f\[k\]\?row\(T\(name\),\{v:f\[k\]\+batteryIcon\(info\.battery,info\.charging===true\)\}\)/);
  assert.doesNotMatch(app,/ic\('bat',14\)|const batteryIcon =/);
  assert.match(css,/\.battery-icon\{flex:none;width:2\.05em;height:1\.1em;overflow:visible;vertical-align:-\.17em\}/);
});
