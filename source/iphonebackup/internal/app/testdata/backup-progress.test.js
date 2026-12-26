import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
import {createNativeAPI,backupDurationReference} from '../webui/js/native-api.js';

const root = new URL('../webui/js/', import.meta.url);
const source = name => readFileSync(new URL(name.endsWith('.css') ? '../css/' + name : name, root), 'utf8');
const A = 'a'.repeat(40), B = 'b'.repeat(40), ID = 'bkp-000000000001';
const at = '2026-11-29T01:02:03Z';
const receiving = {state:'running',phase:'receiving',overall_percent:3,current_bytes:5,current_total_bytes:10,last_activity_at:at};
const local = {state:'preparing',phase:'local_copying',local:{phase:'copying',mode:'copy',bytes:50,files:2,scanned_files:4,total_bytes:100,total_files:4,totals_known:true,updated_at:at}};
const normalize = value => JSON.parse(JSON.stringify(value));
function ui(language = 'zh-CN') {
  const cache = new Map(), scopes = new Map();
  function load(name) {
    name = name.replace(/^\.\//, '').split('?')[0];
    if (cache.has(name)) return cache.get(name);
    const exports = {}, context = vm.createContext({__exports:exports,__load:load,console,
      document:{documentElement:{lang:language,hasAttribute:()=>false}},setTimeout,clearTimeout});
    cache.set(name, exports); scopes.set(name, context);
    let code = source(name).replace(/^import\s+([\s\S]*?)\s+from\s+['"]([^'"]+)['"];?/gm, (_, bindings, file) => {
      const value = bindings.startsWith('{') ? bindings.replace(/\bas\b/g, ':') : `{default:${bindings}}`;
      return `const ${value}=__load(${JSON.stringify(file)});`;
    });
    const names = [...code.matchAll(/^export\s+(?:async\s+)?(?:function|class|const|let)\s+([\w$]+)/gm)].map(match => match[1]);
    const hasDefault = /^export default /m.test(code);
    code = code.replace(/^export default /gm, 'const __default = ').replace(/^export (?=(?:async )?(?:function|class|const|let)\b)/gm, '');
    code += `\nObject.assign(__exports,{${[...names,...(hasDefault?['default:__default']:[])].join(',')}});`;
    vm.runInContext(`(async()=>{try{${code}\n__inspect=code=>eval(code);__done=true;}catch(error){__failure=error;}})()`, context, {filename:name});
    if (context.__failure) throw context.__failure;
    assert.equal(context.__done, true, `unexpected asynchronous bootstrap: ${name}`);
    return exports;
  }
  return {...load('task-view.js'),...load('i18n.js'),locale:value=>scopes.get('i18n.js').__inspect(`locale=normalizeLocale(${JSON.stringify(value)})`)};
}
async function task(progress = receiving, options = {}) {
  const {state='running',events=[],operation='backup',device={},summary={},snapshot=true,formatMessage} = options;
  const job = {id:ID,udid:A,operation,state,requested_mode:'auto',transport:'usb',started_at:at,history_committed:false,...summary};
  const phone = {udid:A,name:'Test phone',backup_job_id:ID,backing_up:['starting','running','stopping'].includes(state),backup_progress:progress,...device};
  const calls = [];
  const api = createNativeAPI({origin:'https://fixture.invalid',formatMessage,fetch:async (url, request) => {
    const path = new URL(url).pathname; calls.push(path);
    assert.equal(request.method, 'GET');
    let result;
    if (path === '/api/status') result = {devices:snapshot?[phone]:[]};
    else if (path === `/api/backup-jobs/${phone.udid}`) result = {jobs:[job],recording_status:'ready',has_more:false};
    else if (path === `/api/backup-job/${ID}/events`) result = {job,events,has_more:false};
    else assert.fail(`unexpected fixture request ${path}`);
    return new Response(JSON.stringify(result), {status:200});
  }});
  const result = await api.api(`tasks/${ID}`);
  assert.ok(calls.includes(`/api/backup-job/${ID}/events`));
  return result;
}
const bar = html => html.match(/<div class="tk-task-progress-track[^>]+>/)?.[0] || '';
const header = html => html.match(/<div class="tk-task-progress-heading">[\s\S]*?<\/div>/)?.[0] || '';

for (const language of ['zh-CN','en']) test('native progress distinguishes phone/local/check and translates structured messages ' + language, async () => {
  const view = ui(language), phone = await task(), copy = await task(local), check = await task(receiving,{operation:'check'});
  assert.ok(header(view.renderTaskProgress(phone)).includes(view.t('正在接收手机数据')));
  assert.doesNotMatch(view.renderTaskProgress(phone),/tk-workflow-current/);
  assert.ok(view.renderTaskProgress(copy).includes(view.t('NAS 本地处理')));
  assert.ok(view.renderTaskProgress(check).includes(view.t('备份校验')));
  assert.ok(view.renderTaskProgress(copy).includes(view.t('这里只统计 NAS 本地处理，不代表手机数据传输。')));
  assert.doesNotMatch(view.renderTaskProgress(check), /3%|5 B|10 B|aria-valuenow/);
  assert.equal(view.taskPresentation(phone).percent,3);
  assert.equal(view.taskPresentation(copy).percent,50);
  assert.equal(view.taskPresentation(check).percent,null);
  const failed = await task(receiving,{state:'failed',summary:{error_code:'backup_failed'},device:{last_backup_message_code:'api.low_battery',last_backup_message_params:{battery:9,min_battery:20},last_backup_error:'private raw diagnostic'}});
  assert.equal(view.nativeTaskMessage(failed),view.t('电量 {0}%，低于 {1}%。接上电源即可备份。',9,20));
  const details = view.renderTaskDetails(failed);
  assert.ok(details.includes(view.nativeTaskMessage(failed)));
  assert.doesNotMatch(details, /private raw diagnostic/);
  for (const localTask of [copy,check]) {
    const html = view.renderTaskDetails(localTask);
    assert.ok(html.includes(view.t('处理位置')));
    assert.ok(html.includes(view.t('NAS 本地')));
    assert.doesNotMatch(html, /<dd>USB<\/dd>|<dd>Wi-Fi<\/dd>/);
  }
});

for(const language of ['zh-CN','en']) test('verification completion fills the track without inventing phone progress '+language,async()=>{
  const view=ui(language);
  for(const state of ['succeeded','failed','stopped','interrupted','running']){
    const value=await task(receiving,{operation:'check',state});
    const html=view.renderTaskProgress(value);
    if(state==='succeeded'){
      assert.match(bar(html),/aria-valuenow="100"/);
      assert.match(html,/class="tk-task-progress tk-native-progress success"/);
      assert.match(html,/style="width:100%"/);
      assert.ok(html.includes(view.t('备份校验已完成，未向手机写入数据。')));
    }else{
      assert.doesNotMatch(html,/aria-valuenow="100"|width:100%|tk-native-progress success/);
      assert.ok(html.includes(view.t(state==='running'?'正在检查 NAS 上的备份，不会向手机写入数据。':'备份校验未完成，未向手机写入数据。')));
    }
    if(state!=='running')assert.ok(!html.includes(view.t('正在检查 NAS 上的备份，不会向手机写入数据。')));
    assert.equal(view.taskPresentation(value).percent,null,'completion fill is not a measured transfer percentage');
  }
  assert.match(source('app.css'),/\.tk-task-progress\.success \.tk-task-progress-track>span\{background:var\(--gr\)\}/);
});

for(const language of ['zh-CN','en']) test('remaining estimates use recent progress and reset at phase boundaries '+language,async()=>{
  const view=ui(language),value=await task({...receiving,overall_percent:10});
  assert.equal(view.nativeBackupEstimate(value,0).seconds,null);
  value.nativeProgress.percent=12;
  assert.equal(view.nativeBackupEstimate(value,15000).seconds,null);
  value.nativeProgress.percent=15;
  let estimate=view.nativeBackupEstimate(value,30000);
  assert.equal(estimate.seconds,510);
  assert.ok(estimate.label.includes(view.estimateDurationText(510)));
  assert.match(view.renderTaskProgress(value,{now:30000}),/data-native-estimate>/);
  assert.ok(estimate.note.includes(view.t('按近期实际进度估算，不含后续校验与保存时间。')));
  view.nativeBackupEstimate(value,45000);view.nativeBackupEstimate(value,60000);
  assert.equal(view.nativeBackupEstimate(value,61000).seconds,null,'stale progress must not count down');
  value.nativeProgress.phase='waiting_authorization';
  assert.equal(view.nativeBackupEstimate(value,62000).seconds,null);
  value.nativeProgress.phase='receiving';value.nativeProgress.percent=50;
  assert.equal(view.nativeBackupEstimate(value,63000).seconds,null,'authorization boundary resets samples');
  value.state='succeeded';
  assert.deepEqual(normalize(view.nativeBackupEstimate(value,64000)),{seconds:null,label:'',note:''});
  assert.equal(view.estimateDurationText(20280),language==='zh-CN'?'5小时38分0秒':'5h 38m 0s');
  assert.equal(view.estimateDurationText(3599.1),language==='zh-CN'?'1小时0分0秒':'1h 0m 0s');
});

test('cards and the compact panel show the remaining estimate, or the last comparable duration before one exists',async()=>{
  const view=ui(),value=await task({...receiving,overall_percent:10});
  value.durationReference={seconds:20280};
  assert.equal(view.taskProgressBrief(value,{now:0}).facts.filter(text=>text.includes('预计剩余')).length,0);
  let compact=view.renderTaskProgress(value,{compact:true,now:0});
  assert.match(compact,/data-native-estimate-note>[^<]*5小时38分0秒/);
  assert.doesNotMatch(compact,/data-native-estimate>/);
  value.nativeProgress.percent=15;
  const facts=view.taskProgressBrief(value,{now:30000}).facts;
  assert.ok(facts.includes(view.t('手机传输预计剩余 {0}',view.estimateDurationText(510))),facts.join('|'));
  compact=view.renderTaskProgress(value,{compact:true,now:30000});
  assert.match(compact,/data-native-estimate>/);
  assert.doesNotMatch(compact,/data-native-estimate-note/,'the measured estimate replaces the reference in the compact panel');
  delete value.durationReference;value.nativeProgress.percent=10;
  assert.doesNotMatch(view.renderTaskProgress(value,{compact:true,now:200000}),/data-native-estimate/,'no comparable history: the compact panel stays silent');
});

test('local copy estimate uses known totals and rejects single-file phone sizes',async()=>{
  const view=ui(),value=await task(local);
  value.nativeProgress.local.bytes=10;
  view.nativeBackupEstimate(value,0);
  value.nativeProgress.local.bytes=20;view.nativeBackupEstimate(value,15000);
  value.nativeProgress.local.bytes=30;
  assert.equal(view.nativeBackupEstimate(value,30000).seconds,105);
  value.nativeProgress.local.totalBytes=200;
  assert.equal(view.nativeBackupEstimate(value,31000).seconds,null,'changed totals reset samples');
  const unknown=await task({...receiving,overall_percent:null});
  for(const now of [0,15000,30000,45000])assert.equal(view.nativeBackupEstimate(unknown,now).seconds,null);
  assert.equal(view.nativeBackupEstimate({...unknown,kind:'restore'},46000).note,'');
});

test('stage average speed estimates at once from NAS start and progress times',async()=>{
  const view=ui(),copy=await task(local,{events:[{at:'2026-11-29T01:00:00Z',code:'phase_changed',phase:'local_copying'}]});
  const estimate=view.nativeBackupEstimate(copy,0);
  assert.equal(estimate.seconds,123);
  assert.ok(estimate.note.includes('按本阶段平均速度估算'));
  assert.match(view.renderTaskProgress(copy,{now:0}),/data-native-average-speed>平均速度 0 B\/s/);
  const phone=await task({...receiving,overall_percent:40},{events:[{at:'2026-11-29T01:01:03Z',code:'phase_changed',phase:'receiving'}]});
  assert.equal(view.nativeBackupEstimate(phone,0).seconds,90);
  const fresh=await task({...receiving,overall_percent:40},{events:[{at,code:'phase_changed',phase:'receiving'}]});
  assert.equal(view.nativeBackupEstimate(fresh,0).seconds,null,'under five seconds of NAS time is not an average');
});

test('historical duration is a same-device connection and mode reference, not a countdown',()=>{
  const current={id:ID,udid:A,operation:'backup',state:'running',transport:'network',observed_mode:'full',started_at:'2026-12-03T01:00:00Z'};
  const previous={...current,id:'bkp-000000000002',state:'succeeded',started_at:'2026-12-01T01:00:00Z',completed_at:'2026-12-01T06:38:00Z'};
  assert.deepEqual(backupDurationReference(current,[previous]),{seconds:20280});
  for(const history_state of ['saved','not_enabled'])assert.deepEqual(backupDurationReference(current,[{...previous,history_state}]),{seconds:20280});
  for(const patch of [{udid:B},{transport:'usb'},{observed_mode:'incremental'},{state:'failed'},{history_state:'pending'},{completed_at:previous.started_at},{operation:'check'}])assert.equal(backupDurationReference(current,[{...previous,...patch}]),null);
  assert.equal(backupDurationReference({...current,observed_mode:'',requested_mode:'auto'},[previous]),null);
  const view=ui(),value={id:ID,kind:'backup',state:'running',nativeProgress:{scope:'phone',phase:'waiting_authorization'},durationReference:{seconds:20280}};
  const estimate=view.nativeBackupEstimate(value,0);
  assert.equal(estimate.seconds,null);
  assert.ok(estimate.note.includes('5小时38分0秒'));
});

test('measured zero and fractions remain real phone progress, not file percentages', async () => {
  const view = ui();
  for (const percent of [0,3,99.5,100]) {
    const value = await task({...receiving,overall_percent:percent,current_bytes:9});
    const html = view.renderTaskProgress(value);
    assert.ok(bar(html).includes(`aria-valuenow="${percent}"`));
    assert.ok(header(html).includes(`${Math.round(percent)}%`));
    assert.doesNotMatch(html,/9 B|10 B/);
    assert.equal(view.taskPresentation(value).percent,percent);
  }
});

test('unknown and invalid measurements never become zero or invented totals', async () => {
  const view = ui();
  for (const percent of [undefined,null,'3',false,-1,101]) {
    const value = await task({...receiving,overall_percent:percent,current_bytes:8,current_total_bytes:10});
    const html = view.renderTaskProgress(value);
    assert.equal(view.taskPresentation(value).percent,null);
    assert.doesNotMatch(bar(html), /aria-valuenow/);
    assert.doesNotMatch(header(html), /%|—/);
    assert.match(bar(html), /indeterminate/);
    assert.doesNotMatch(html,/8 B|10 B/);
    assert.ok(!Number.isFinite(value.doneBytes), 'current-file bytes are not cumulative bytes');
  }
});

test('preparing, authorization and first device wait retain a track without fake percentages', async () => {
  const view = ui();
  for (const phase of ['preparing','waiting_authorization','waiting_device']) {
    const html = view.renderTaskProgress(await task({state:'preparing',phase}));
    assert.match(bar(html), /role="progressbar"/);
    assert.doesNotMatch(bar(html), /aria-valuenow|aria-hidden/);
    assert.doesNotMatch(header(html), /%|—/);
    assert.equal(bar(html).includes('indeterminate'),phase!=='waiting_authorization');
  }
});

test('device waits and phase changes keep the measured bar without per-batch byte counts', async () => {
  const view = ui();
  const wait = view.renderTaskProgress(await task({...receiving,phase:'waiting_device'}));
  assert.ok(header(wait).includes(view.t('等待手机响应')));
  assert.doesNotMatch(wait,/data-native-current-batch|5 B|10 B/); assert.match(bar(wait),/aria-valuenow="3"/);
  const sending = view.renderTaskProgress(await task({...receiving,phase:'sending'}));
  assert.ok(header(sending).includes(view.t('正在向手机发送数据')));
  assert.doesNotMatch(sending,/data-native-current-batch|5 B|10 B/);
});

test('local copying requires known totals and never uses phone progress', async () => {
  const view = ui();
  for (const totals of [false,undefined,null,'true']) {
    const value = await task({...local,overall_percent:99,local:{...local.local,totals_known:totals}});
    const html = view.renderTaskProgress(value);
    assert.equal(value.nativeProgress.scope,'local');
    assert.equal(view.taskPresentation(value).percent,null);
    assert.doesNotMatch(bar(html),/aria-valuenow/);
    assert.doesNotMatch(html,/99%|50%|100 B|data-native-current-batch/);
    assert.ok(html.includes('50 B'));
  }
  const known = await task(local);
  assert.equal(view.taskPresentation(known).percent,50);
  assert.match(bar(view.renderTaskProgress(known)),/aria-valuenow="50"/);
});

test('local evidence cannot display phone phase or reconnection labels', async () => {
  const view = ui();
  for (const phase of ['receiving','sending','waiting_authorization','waiting_device','completed']) {
    const value = await task({...local,phase,state:'reconnecting',overall_percent:88});
    const html = view.renderTaskProgress(value);
    assert.ok(html.includes(view.t('NAS 本地处理')));
    assert.ok(html.includes(view.t('正在准备本地备份文件')));
    assert.doesNotMatch(html,/正在接收手机数据|正在向手机发送数据|等待手机授权|等待手机响应|手机传输已结束|正在重新连接|data-native-current-batch/);
    if (phase !== 'completed') assert.match(bar(html),/aria-valuenow="50"/);
  }
  for (const phase of ['receiving','__proto__','constructor']) {
    const value = await task({...local,phase,local:{...local.local,phase:'constructor'}});
    const html = view.renderTaskProgress(value);
    assert.ok(html.includes(view.t('正在执行')));
    assert.doesNotMatch(html,/正在接收手机数据|function|\[object Object\]/);
  }
});

test('local phases, overruns and empty-byte counts do not masquerade as copy completion', async () => {
  const view = ui();
  for (const phase of ['waiting','scanning','verifying','completed']) {
    const value = await task({...local,phase:'local_'+phase,local:{...local.local,phase}});
    assert.equal(view.taskPresentation(value).percent,null);
    assert.doesNotMatch(bar(view.renderTaskProgress(value)),/aria-valuenow/);
    assert.doesNotMatch(view.renderTaskProgress(value),/data-native-current-batch/);
  }
  const over = await task({...local,local:{...local.local,bytes:101}});
  assert.equal(view.taskPresentation(over).percent,null);
  const files = await task({...local,local:{...local.local,bytes:0,total_bytes:0}});
  assert.equal(view.taskPresentation(files).percent,50);
  const empty = await task({...local,local:{...local.local,bytes:0,total_bytes:0,files:0,total_files:0}});
  assert.equal(view.taskPresentation(empty).percent,null);
});

for (const state of ['stopping','stopped','failed','interrupted','succeeded']) test('task state overrides stale active progress and retains measured scope: ' + state, async () => {
  const view = ui();
  for (const progress of [receiving,local]) {
    const value = await task(progress,{state});
    const html = view.renderTaskProgress(value);
    assert.ok(html.includes(`data-progress-state="${value.state}"`));
    assert.doesNotMatch(bar(html),/indeterminate/);
    assert.equal(view.taskPresentation(value).percent,progress===local?50:3);
    assert.doesNotMatch(header(html),/100%/);
    if (state!=='stopping') assert.doesNotMatch(html,/data-native-current-batch/);
    else assert.doesNotMatch(html,/5 B|10 B/);
    if (progress===local) assert.ok(html.includes(view.t('NAS 本地处理')));
    else { assert.match(header(html),/<strong>[^<]+<\/strong>/); assert.ok(!html.includes(view.t('手机数据整体'))); }
  }
  const unknown = view.renderTaskProgress(await task({state},{state}));
  assert.doesNotMatch(header(unknown),/%/);
  assert.doesNotMatch(unknown,/最近活动|data-native-current-batch|indeterminate/);
});

test('starting jobs show actual local preparation instead of an executor queue', async () => {
  const view = ui();
  for (const [phase,label] of [['waiting','等待本地处理'],['scanning','正在扫描本地备份'],['copying','正在准备本地备份文件'],['verifying','正在校验本地文件'],['completed','本地准备已完成']]) {
    const value = await task({...local,phase:'local_'+phase,local:{...local.local,phase}},{state:'starting'});
    assert.equal(value.state,'queued');
    const html = view.renderTaskProgress(value);
    assert.ok(html.includes(view.t(label)));
    assert.doesNotMatch(html,/等待执行/);
    if (phase === 'copying') assert.match(bar(html),/aria-valuenow="50"/);
    else assert.doesNotMatch(bar(html),/aria-valuenow/);
  }
  const preparing = view.renderTaskProgress(await task({state:'preparing',phase:'preparing'},{state:'starting'}));
  assert.ok(preparing.includes(view.t('正在准备备份')));
  const pending = view.renderTaskProgress(await task(undefined,{state:'starting',snapshot:false}));
  assert.ok(pending.includes(view.t('等待执行')));
});

test('terminal local progress is retained even when the snapshot phase becomes terminal', async () => {
  const view = ui();
  for (const state of ['stopped','failed','interrupted']) {
    const value = await task({...local,state,phase:state},{state});
    assert.equal(value.nativeProgress.scope,'local');
    assert.equal(view.taskPresentation(value).percent,50);
    assert.match(bar(view.renderTaskProgress(value)),/aria-valuenow="50"/);
  }
});

test('reconnection retains measured phone progress without reviving a completed task', async () => {
  const view = ui();
  const reconnect = await task({...receiving,state:'reconnecting',phase:'waiting_device'});
  assert.ok(view.renderTaskProgress(reconnect).includes(view.t('正在重新连接')));
  assert.equal(view.taskPresentation(reconnect).percent,3);
  const failed = await task({...receiving,state:'reconnecting'},{state:'failed'});
  assert.ok(!view.renderTaskProgress(failed).includes(view.t('正在重新连接')));
});

test('new job and different device snapshots cannot leak old measured progress', async () => {
  const view = ui();
  for (const device of [{backup_job_id:'bkp-000000000002'},{udid:B}]) {
    const value = await task(local,{device});
    assert.equal(view.taskPresentation(value).percent,null);
    assert.doesNotMatch(view.renderTaskProgress(value),/50%|50 B|100 B/);
  }
  const value = await task({state:'preparing',phase:'preparing'});
  assert.doesNotMatch(view.renderTaskProgress(value),/data-native-current-batch|aria-valuenow/);
});

test('historic terminal events retain the last measured percentage without inventing bytes or completed stages', async () => {
  const view = ui();
  const value = await task(undefined,{snapshot:false,state:'failed',events:[
    {at,code:'phase_changed',phase:'receiving'},
    {at,code:'progress',percent:3,bytes:5},
    {at,code:'failed',error_code:'backup_failed'}
  ]});
  assert.equal(view.taskPresentation(value).percent,3);
  assert.deepEqual(normalize(view.taskPresentation(value).stages),[]);
  assert.doesNotMatch(view.renderTaskProgress(value),/5 B|data-native-current-batch/);
  const copy = await task(undefined,{snapshot:false,state:'failed',events:[
    {at,code:'progress',phase:'receiving',percent:80},
    {at,code:'phase_changed',phase:'local_copying',bytes:50},
    {at,code:'failed'}
  ]});
  assert.equal(view.taskPresentation(copy).percent,null);
  assert.ok(view.renderTaskProgress(copy).includes(view.t('NAS 本地处理')));
  assert.doesNotMatch(view.renderTaskProgress(copy),/80%|50 B/);
});

test('re-render and locale changes keep the current phase without a preparing flash', async () => {
  const view = ui('en'), value = await task();
  const original = view.renderTaskProgress(value);
  assert.equal(view.renderTaskProgress(value),original);
  const updated = view.renderTaskProgress(await task({...receiving,current_bytes:7,last_activity_at:'2026-11-29T01:02:20Z'}));
  assert.equal(header(updated),header(original));
  assert.doesNotMatch(updated,/7 B|10 B/);
  assert.doesNotMatch(updated,/Preparing backup/);
  view.locale('zh-CN');
  const translated = view.renderTaskProgress(value);
  assert.ok(translated.includes(view.t('正在接收手机数据')));
  assert.doesNotMatch(translated,/正在准备备份/);
  assert.equal(view.taskPresentation(value).percent,3);
});

test('missing fields, unknown codes and malicious message params use safe factual feedback', async () => {
  const view = ui();
  for (const params of [{battery:'<img src=x>',min_battery:20},{battery:9,min_battery:null},{battery:-1,min_battery:20}]) {
    const value = await task(receiving,{state:'failed',summary:{error_code:'backup_stalled'},device:{last_backup_message_code:'api.low_battery',last_backup_message_params:params,last_backup_error:'private'}});
    assert.equal(view.nativeTaskMessage(value),view.t('手机长时间没有报告进展，请检查连接与手机提示后重试。'));
    assert.doesNotMatch(view.renderTaskDetails(value),/<img src=x>|private|undefined|NaN/);
  }
  const unknown = await task(receiving,{state:'failed',device:{last_backup_message_code:'vendor.secret',last_backup_error:'private'}});
  assert.equal(view.nativeTaskMessage(unknown),view.t('未完成'));
  assert.doesNotMatch(view.renderTaskDetails(unknown),/vendor.secret|private/);
  const marked = view.renderTaskProgress({...unknown,id:'<script>"&'});
  assert.doesNotMatch(marked,/<script>/); assert.match(marked,/&lt;script&gt;&quot;&amp;/);
});

for (const language of ['zh-CN','en']) test('handshake failure reasons replace the generic text for the current task ' + language, async () => {
  const view = ui(language);
  const reasons = {
    'api.backup_trust_session_failed':'NAS 没能和手机建立受信任的连接，请解锁手机后重试，仍然失败时请通过 USB 重新配对并在手机上点“信任”。',
    'api.backup_service_unavailable':'NAS 没能连上手机的备份服务，请解锁手机并保持亮屏后重试，仍然失败时请重启手机。',
    'api.backup_handshake_incomplete':'手机的备份服务没有完成握手，请重新连接手机后重试，仍然失败时请重启手机。'
  };
  for (const [code,text] of Object.entries(reasons)) {
    const failed = {state:'failed',summary:{error_code:'backup_failed'}};
    const value = await task(receiving,{...failed,device:{last_backup_message_code:code,last_backup_error:'private'}});
    assert.equal(view.nativeTaskMessage(value),view.t(text));
    if (language === 'en') assert.doesNotMatch(view.t(text),/[\u4e00-\u9fff]/);
    assert.ok(view.renderTaskDetails(value).includes(view.t(text)));
    assert.doesNotMatch(view.renderTaskDetails(value),/private/);
    // 任务记录只保存粗分类，设备已转到别的任务后退回通用说明
    const past = await task(receiving,{...failed,device:{backup_job_id:'bkp-000000000000',last_backup_message_code:code}});
    assert.equal(view.nativeTaskMessage(past),view.t('任务未完成'));
  }
});

const sectionHTML = (html,section) => html.match(new RegExp(`<details[^>]*data-task-section="${section}"[^>]*>[\\s\\S]*?<\\/details>`))?.[0] || '';
const logHTML = (view,value) => sectionHTML(view.renderTaskDetails(value),'log');

for (const language of ['zh-CN','en']) test('historic logs show translated phases modes current-file bytes and a 281-entry time range ' + language, async () => {
  const view = ui(language), end = '2026-11-29T01:25:23Z';
  const repeated = Array.from({length:281},(_,i) => ({at:i===280?end:at,code:'progress',phase:'receiving',percent:0,bytes:0}));
  const value = await task(undefined,{snapshot:false,state:'stopped',formatMessage:view.t,events:[
    {at,code:'started'}, {at,code:'mode_observed',mode:'full'}, {at,code:'mode_observed',mode:'incremental'},
    {at,code:'phase_changed',phase:'waiting_authorization'}, ...repeated,
    {at:end,code:'progress',phase:'sending',percent:37.125,bytes:1025},
    {at:end,code:'phase_changed',phase:'local_verifying'}, {at:end,code:'stopped',error_code:'backup_stopped_by_user'}
  ]});
  const html = logHTML(view,value);
  assert.equal(value.logs.length,8); assert.equal((html.match(/<li>/g)||[]).length,8);
  for (const label of ['等待执行','备份模式','完整备份','增量备份','等待手机授权','正在接收手机数据','正在向手机发送数据','正在校验本地文件','任务已取消']) {
    assert.ok(html.includes(view.t(label)),`${language}: ${label}`);
    if (language !== 'zh-CN') assert.notEqual(view.t(label),label);
  }
  assert.ok(html.includes(view.t('详细日志 · {0} 条',8)));
  assert.ok(html.includes(view.t('合并 {0} 条相同记录',281)));
  assert.ok(html.includes(`${view.taskTime(at)} → ${view.taskTime(end)}`));
  assert.ok(html.includes(`${view.t('正在接收手机数据')} · 0%`));
  assert.doesNotMatch(html,/0 B|1025 B/);
  assert.ok(html.includes(`37.125% · ${view.t('本批数据')} 1 KB`));
  assert.doesNotMatch(html,/正在执行|undefined|NaN|total received|总接收/);
  assert.equal(value.nativeProgress.percent,null,'a local boundary still clears historical phone progress');
});

for (const language of ['zh-CN','en']) test('receive-wait cycle log shows a translated range and count without hiding failure ' + language, async () => {
  const view = ui(language), end = '2026-11-29T01:12:03Z';
  const value = await task(undefined,{snapshot:false,state:'failed',formatMessage:view.t,events:[
    {at,code:'started'},
    ...Array.from({length:600},(_,i) => ({at:i===599?end:at,code:'phase_changed',phase:i%2?'waiting_device':'receiving'})),
    {at:end,code:'failed',error_code:'backup_failed'}
  ]});
  const html = logHTML(view,value);
  assert.equal(value.logs.length,3); assert.equal((html.match(/<li>/g)||[]).length,3);
  for (const label of ['手机数据传输（接收／等待）','合并 {0} 条传输状态']) {
    assert.ok(html.includes(view.t(label,600)));
    if (language !== 'zh-CN') assert.notEqual(view.t(label),label);
  }
  assert.ok(html.includes(`${view.taskTime(at)} → ${view.taskTime(end)}`));
  assert.ok(html.includes(view.t('详细日志 · {0} 条',3)));
  assert.ok(html.includes(view.t('任务未完成')));
  assert.ok(!html.includes(view.t('合并 {0} 条相同记录',600)));
  assert.doesNotMatch(html,/0%|0 B|undefined|NaN/);
});

test('log rows retain old phase-less records without inventing values and preserve repeated errors and task boundaries', async () => {
  const view = ui();
  const value = await task(undefined,{snapshot:false,state:'failed',events:[
    {at,code:'started'}, {at,code:'started'},
    {at,code:'progress'}, {at,code:'progress'},
    {at,code:'progress',phase:'receiving',percent:3,bytes:5},
    {at,code:'progress',phase:'sending',percent:3,bytes:5},
    {at,code:'progress',error_code:'storage_unavailable'}, {at,code:'progress',error_code:'storage_unavailable'},
    {at,code:'progress',error_code:'device_disconnected'},
    {at,code:'failed',error_code:'backup_failed'}, {at,code:'failed',error_code:'backup_failed'}
  ]});
  const html = logHTML(view,value);
  assert.equal((html.match(/<li>/g)||[]).length,10);
  assert.equal((html.match(/storage_unavailable/g)||[]).length,2);
  assert.equal((html.match(/device_disconnected/g)||[]).length,1);
  assert.equal((html.match(/等待执行/g)||[]).length,2);
  assert.equal((html.match(/任务未完成/g)||[]).length,2);
  assert.match(html,/正在执行 · 合并 2 条相同记录/);
  assert.match(html,/正在接收手机数据 · 3% · 本批数据 5 B/);
  assert.match(html,/正在向手机发送数据 · 3% · 本批数据 5 B/);
  assert.doesNotMatch(html,/0%|0 B/);
  assert.equal(value.progress,3);
});

test('native log HTML escapes unknown codes and diagnostics and ignores untrusted phase mode and numeric fields', async () => {
  const view = ui(), attack = '<img src=x onerror="bad()">&\'';
  const value = await task(undefined,{snapshot:false,state:'failed',events:[
    {at,code:'progress',phase:attack,percent:attack,bytes:attack,message:attack},
    {at,code:'mode_observed',mode:attack}, {at,code:attack},
    {at,code:'progress',phase:'receiving',error_code:attack},
    {at,code:'progress',phase:'receiving',error_code:attack},
    {at,code:'constructor'}, {at,code:'__proto__'}
  ]});
  const html = logHTML(view,value);
  assert.doesNotMatch(html,/<img|<script|\[object Object\]|function Object|undefined|NaN/);
  assert.equal((html.match(/&lt;img src=x onerror=&quot;bad\(\)&quot;&gt;&amp;&#39;/g)||[]).length,3);
  assert.equal(value.logs.length,7); assert.ok(value.logs.every(e => !e.repeat));
  assert.equal(value.logs[0].message,'正在执行'); assert.equal(value.logs[1].message,'备份模式');
  assert.equal(value.logs[3].message,`${attack} · 正在接收手机数据`);
  const edited = logHTML(view,{...value,logs:[{at:attack,message:attack,repeat:2,lastAt:attack},
    {at,message:'safe',repeat:attack,lastAt:attack}, {at}]});
  assert.doesNotMatch(edited,/<img|undefined|NaN/); assert.match(edited,/<time>— → —<\/time>/);
  assert.match(edited,/合并 2 条相同记录/); assert.equal((edited.match(/&lt;img/g)||[]).length,1);
});

test('different displayed log text is not merged even if original progress fields match', async () => {
  let n = 0;
  const events = Array.from({length:2},() => ({at,code:'progress',phase:'receiving',percent:3,bytes:5}));
  const value = await task(undefined,{snapshot:false,events,formatMessage:message => message === '本批数据' ? `${message} ${++n}` : message});
  assert.equal(value.logs.length,2); assert.notEqual(value.logs[0].message,value.logs[1].message);
});

const detailTask = changes => ({id:ID,native:{},kind:'backup',state:'running',phase:'transferring',
  createdAt:at,updatedAt:'2026-11-29T01:03:03Z',deviceName:'Test phone',transport:'usb',logs:[],...changes});
const before = (html,first,second) => {
  assert.ok(html.includes(first),`missing ${first}`); assert.ok(html.includes(second),`missing ${second}`);
  assert.ok(html.indexOf(first)<html.indexOf(second),`${first} must precede ${second}`);
};

for (const language of ['zh-CN','en']) test('detail summary and collapsed metadata keep identity time and source ' + language, () => {
  const view=ui(language), value=detailTask({state:'succeeded',phase:'complete',sourceName:'Source phone',sourceTime:at,finishedAt:'2026-11-29T01:03:03Z'});
  const html=view.renderTaskDetails(value), summary=html.match(/<p class="tk-task-summary">[\s\S]*?<\/p>/)?.[0];
  assert.ok(summary.includes('Test phone')); assert.ok(summary.includes('USB'));
  assert.ok(summary.includes(view.elapsed(value))); assert.ok(!summary.includes(ID));
  const overview=html.slice(0,html.indexOf('<p class="tk-task-summary">'));
  assert.ok(overview.includes(view.t('已完成'))); assert.ok(!overview.includes(ID));
  const metadata=sectionHTML(html,'metadata');
  assert.match(metadata,/^<details class="tk-task-logs tk-task-info" data-task-section="metadata">/);
  for(const text of ['Source phone',view.taskTime(at),view.taskTime(value.finishedAt),view.t('开始时间'),view.t('结束时间'),view.t('来源时间'),view.t('任务信息')])assert.ok(metadata.includes(text),text);
  assert.ok(!metadata.includes(ID));
  if(language!=='zh-CN')assert.notEqual(view.t('任务详情'),'任务详情');
  assert.match(sectionHTML(html,'log'),/^<details class="tk-task-logs" data-task-section="log" open>/);
  before(html,'data-task-section="log"','data-task-section="metadata"');
  assert.doesNotMatch(html,/data-task-section="process"|tk-task-progress|100%/);
});

for(const state of ['succeeded','failed','cancelled','interrupted','paused']) test('native terminal backup details omit stale phone card without hiding failure: '+state, () => {
  const view=ui(),value=detailTask({state,phase:state==='succeeded'?'complete':'transferring',
    nativeProgress:{scope:'phone',phase:'receiving',percent:100,currentBytes:5,currentTotalBytes:10},
    failure:state==='succeeded'?null:{code:'device_disconnected'},logs:[{at,message:'Recorded event'}]});
  const html=view.renderTaskDetails(value);
  assert.doesNotMatch(html,/tk-task-progress|role="progressbar"|100%|也不代表备份已完成|data-native-current-batch/);
  assert.doesNotMatch(view.renderTaskProgress(value),/也不代表备份已完成/);
  assert.match(sectionHTML(html,'log'),/Recorded event/);
  if(state!=='succeeded'){
    assert.match(html,/该目录可能暂时无法还原/);
    before(html,'tk-task-failure','data-task-section="log"');
    before(html,'data-task-section="log"','data-task-section="metadata"');
  }
  assert.doesNotMatch(html,/data-task-section="process"/,'a single current-stage row only repeats the status above');
});

for(const state of ['succeeded','failed','cancelled','interrupted','paused']) test('terminal backup retains measured cumulative payload without inventing phone progress: '+state, () => {
  const view=ui(),transfer={received_bytes:10485760,sent_bytes:1024,received_files:22,sent_files:1};
  const value=detailTask({state,phase:state==='succeeded'?'complete':'transferring',nativeProgress:{scope:'phone',phase:'receiving',transfer,currentBytes:5,currentTotalBytes:10}});
  const html=view.renderTaskDetails(value);
  assert.match(html,/data-native-transfer-summary/);
  assert.match(html,/累计接收 10 MB · 22 个文件/);
  assert.doesNotMatch(html,/累计发送|1 KB/);
  assert.doesNotMatch(html,/role="progressbar"|data-native-current-batch|100%/);
  const unknown=view.renderTaskDetails({...value,nativeProgress:{scope:'phone'}});
  assert.doesNotMatch(unknown,/data-native-transfer-summary|累计接收|累计发送/);
});

for(const language of ['zh-CN','en']) test('receive speed is received bytes over elapsed time and survives NAS clock skew '+language, async () => {
  const view=ui(language),now=Date.now(),mb=1048576;
  const transfer=received=>({received_bytes:received,sent_bytes:4096,received_files:3,sent_files:1});
  const raw={timestamp:new Date(now-3600000).toISOString(),receive_bytes_per_second:2.5*mb,send_bytes_per_second:32768};
  const value=await task({...receiving,transfer:transfer(100*mb),transfer_rate:raw},{summary:{transport:'network'}});
  assert.equal(value.nativeProgress.transferRate.receiveBytesPerSecond,2.5*mb);
  const html=view.renderTaskProgress(value,{now});
  assert.match(html,/data-native-transfer-speed/);
  assert.ok(html.includes(view.t('速度 {0}','2.5 MB/s')),'the first reading uses the rate measured by the NAS');
  assert.doesNotMatch(html,/32 KB\/s|4 KB|Wi-Fi/);
  const later=await task({...receiving,transfer:transfer(120*mb),transfer_rate:raw});
  assert.ok(view.renderTaskProgress(later,{now:now+4000}).includes(view.t('速度 {0}','5 MB/s')),'20 MB in 4 s');
  assert.ok(view.renderTaskProgress(later,{now:now+8000}).includes(view.t('速度 {0}','2.5 MB/s')),'20 MB in 8 s');
  assert.ok(view.renderTaskProgress(later,{now:now+20000}).includes(view.t('速度 {0}','0 B/s')),'no bytes in the last window');
  for(const invalid of [null,-1,'5000',NaN,Infinity]){
    const unknown=await task({...receiving,transfer_rate:{...raw,receive_bytes_per_second:invalid}});
    assert.equal(unknown.nativeProgress.transferRate.receiveBytesPerSecond,null);
  }
  for(const timestamp of [new Date(now-5000).toISOString(),new Date(now+60000).toISOString()]){
    const skewed=await task({...receiving,transfer_rate:{...raw,timestamp}});
    assert.equal(skewed.nativeProgress.transferRate.receiveBytesPerSecond,2.5*mb);
  }
  assert.equal((await task({...receiving,transfer_rate:{...raw,timestamp:null}})).nativeProgress.transferRate.receiveBytesPerSecond,null);
  const first=ui(language).renderTaskProgress(await task({...receiving,transfer:transfer(mb)}),{now});
  assert.doesNotMatch(first,/data-native-transfer-speed|B\/s/,'one reading and no NAS rate shows nothing');
  const done=await task({...receiving,transfer:transfer(120*mb),transfer_rate:raw},{state:'succeeded'});
  assert.equal(done.nativeProgress.transferRate.receiveBytesPerSecond,null);
  assert.doesNotMatch(view.renderTaskDetails(done,{now:now+21000}),/data-native-transfer-speed/);
});

for(const language of ['zh-CN','en']) test('compact progress brief reports only measured percent, received total and fresh speed '+language, async () => {
  const view=ui(language),now=Date.now(),timestamp=new Date(now).toISOString();
  const transfer={received_bytes:10485760,sent_bytes:1024,received_files:22,sent_files:1};
  const value=await task({...receiving,transfer,transfer_rate:{timestamp,receive_bytes_per_second:2621440,send_bytes_per_second:32768}});
  const brief=view.taskProgressBrief(value,{now});
  assert.equal(brief.percent,3); assert.equal(brief.indeterminate,false); assert.equal(brief.label,view.t('正在接收手机数据'));
  assert.deepEqual(normalize(brief.facts),[view.t('累计接收 {0}','10 MB'),'2.5 MB/s']);
  assert.deepEqual(normalize(view.taskProgressBrief(value,{now:now+5000}).facts),[view.t('累计接收 {0}','10 MB'),'0 B/s']);
  const copy=view.taskProgressBrief(await task(local));
  assert.equal(copy.percent,50); assert.deepEqual(normalize(copy.facts),[view.t('已处理 {0}{1}','50 B',' / 100 B')]);
  const check=view.taskProgressBrief(await task({...receiving,transfer},{operation:'check'}));
  assert.equal(check.label,view.t('正在校验备份')); assert.deepEqual(normalize(check.facts),[]);
  const unmeasured=view.taskProgressBrief(await task({state:'running',phase:'receiving',last_activity_at:at}));
  assert.equal(unmeasured.percent,null); assert.equal(unmeasured.indeterminate,true);
  const authorizing=view.taskProgressBrief(await task({state:'running',phase:'waiting_authorization',last_activity_at:at}));
  assert.equal(authorizing.percent,null); assert.equal(authorizing.indeterminate,false);
  const done=view.taskProgressBrief(await task({...receiving,transfer},{state:'succeeded'}));
  assert.equal(done.percent,null); assert.equal(done.indeterminate,false); assert.deepEqual(normalize(done.facts),[]);
});

test('running phone and queued tasks retain real progress and warnings above it', async () => {
  const view=ui(),running=await task(receiving);
  const html=view.renderTaskDetails({...running,deviceAction:'passcode',warning:'Important warning'});
  assert.match(bar(html),/aria-valuenow="3"/); assert.ok(header(html).includes(view.t('正在接收手机数据'))); assert.doesNotMatch(html,/5 B \/ 10 B|也不代表备份已完成/);
  before(html,'tk-device-prompt passcode','tk-native-progress'); before(html,'Important warning','tk-native-progress');
  assert.match(sectionHTML(html,'log'),/data-task-section="log" open>/); assert.doesNotMatch(html,/data-task-section="process"/);
  const queued=await task(undefined,{state:'starting',snapshot:false}),pending=view.renderTaskDetails(queued);
  assert.match(pending,/等待执行/); assert.doesNotMatch(bar(pending),/aria-valuenow/);
  assert.doesNotMatch(header(pending),/%/); assert.doesNotMatch(pending,/data-task-section="process"/);
});

for(const state of ['running','queued','failed']) test('native local detail uses compact truthful metrics: '+state, () => {
  const view=ui(),value=detailTask({state,nativeProgress:{scope:'local',phase:'local_copying',local:{bytes:50,files:2,scannedFiles:4,totalBytes:100,totalFiles:4,totalsKnown:true}}});
  const html=view.renderTaskDetails(value);
  assert.match(html,/已处理 50 B \/ 100 B/); assert.match(html,/2 \/ 4 个文件/); assert.match(html,/已扫描 4 个文件/);
  assert.match(html,/这里只统计 NAS 本地处理，不代表手机数据传输/);
  if(state==='failed')assert.doesNotMatch(html,/tk-task-progress|role="progressbar"|50%|>100%/);
  else {assert.match(html,/role="progressbar"/);assert.match(html,/正在准备本地备份文件/);}
  const unknown=view.renderTaskDetails({...value,nativeProgress:{...value.nativeProgress,local:{bytes:0,files:0,scannedFiles:0,totalBytes:100,totalFiles:4,totalsKnown:'true'}}});
  assert.match(unknown,/已处理 0 B/); assert.match(unknown,/0 个文件/); assert.doesNotMatch(unknown,/100 B|\/ 4 个文件/);
  const invalid=view.renderTaskDetails({...value,nativeProgress:{...value.nativeProgress,local:{bytes:-1,files:'2',scannedFiles:NaN,totalBytes:100,totalsKnown:true}}});
  assert.doesNotMatch(invalid,/已处理|已扫描|100 B|NaN|undefined/);
});

test('native process keeps real repeated stages and cancelled or failed outcomes but deduplicates current text', () => {
  const view=ui(),value=detailTask({state:'succeeded',phase:'complete',stages:[
    {phase:'connecting',startedAt:at,finishedAt:at,outcome:'failed',message:'First connection failed'},
    {phase:'connecting',startedAt:at,finishedAt:at,outcome:'completed',message:'Second connection succeeded'},
    {phase:'transferring',startedAt:at,outcome:'cancelled',message:'Stopped stage'},
    {phase:'complete',startedAt:at,outcome:'completed'}]});
  const html=view.renderTaskDetails(value),process=sectionHTML(html,'process');
  assert.equal((process.match(/<li class=/g)||[]).length,4);
  for(const text of ['First connection failed','Second connection succeeded','Stopped stage','任务已取消'])assert.ok(process.includes(text),text);
  assert.equal((process.match(/已完成/g)||[]).length,1,'current message equal to phase label is not repeated');
  assert.equal((process.match(/<li class="failed">/g)||[]).length,2);
  before(html,'data-task-section="log"','data-task-section="process"');
});

for(const state of ['succeeded','failed','interrupted']) test('native restore terminal result retains actual message retention and source: '+state, () => {
  const view=ui(),message=state==='succeeded'?'工具已完成，请在手机核对':'还原未完成，请检查手机当前状态';
  const phase=state==='succeeded'?'complete':'finalizing';
  const value=detailTask({kind:'restore',state,phase,message,sourceName:'Restore source',sourceTime:at,
    warning:'Restore recording warning',nativeProgress:{scope:'restore',percent:100},stages:[{phase,message}]});
  const html=view.renderTaskDetails(value),result=html.match(/<div class="tk-task-result">[\s\S]*?<\/div>/)?.[0];
  const owner=state==='succeeded'?result:html.match(/<section class="tk-task-failure">[\s\S]*?<\/section>/)?.[0];
  assert.ok(owner.includes(message)); assert.match(result,/还原用的临时文件在结束后自动删除/); assert.doesNotMatch(result,/手动清理/); assert.match(result,/不会自动重跑/);
  assert.doesNotMatch(html,/role="progressbar"|100%|也不代表备份已完成/);
  assert.match(sectionHTML(html,'metadata'),/Restore source/);
  assert.equal((html.match(new RegExp(message,'g'))||[]).length,1,'the restore message is shown once, in the result');
  assert.doesNotMatch(html,/data-task-section="process"|data-task-section="log"/);
  before(html,'Restore recording warning','tk-task-result'); before(html,'tk-task-result','data-task-section="metadata"');
  if(state!=='succeeded')before(html,'tk-task-failure','tk-task-result');
});

test('empty logs remain open and do not fabricate entries', () => {
  const view=ui();
  for(const logs of [undefined,[]]){
    const html=view.renderTaskDetails(detailTask({logs})),log=sectionHTML(html,'log');
    assert.match(log,/data-task-section="log" open>/); assert.match(log,/详细日志 · 0 条/);
    assert.match(log,/<li>暂无日志<\/li>/); assert.doesNotMatch(log,/<time>/);
  }
});

test('summary metadata terminal restore result process warnings and logs escape HTML', () => {
  const view=ui(),attack='<img src=x onerror="bad()">&\'',escaped='&lt;img src=x onerror=&quot;bad()&quot;&gt;&amp;&#39;';
  const html=view.renderTaskDetails(detailTask({id:attack,kind:'restore',state:'failed',deviceName:attack,sourceName:attack,
    phase:'restoring',message:attack,warning:attack,logs:[{at,message:attack}],stages:[{phase:'restoring',message:attack}]}));
  assert.doesNotMatch(html,/<img|<script|undefined|NaN/);
  for(const section of ['log','metadata'])assert.ok(sectionHTML(html,section).includes(escaped),section);
  assert.doesNotMatch(html,/data-task-section="process"/);
  assert.ok(html.match(/<p class="tk-task-summary">[\s\S]*?<\/p>/)[0].includes(escaped));
  assert.ok(html.match(/<section class="tk-task-failure">[\s\S]*?<\/section>/)[0].includes(escaped));
});

test('non-native failed backup keeps origin structured diagnostics and recovery actions ahead of progress', () => {
  const view=ui(),value=detailTask({native:null,state:'failed',phase:'retry_checking',canResumeBackup:true,
    failureOrigin:{phase:'transferring',at},failure:{code:'device_disconnected',message:'Connection failed',validationStep:'snapshot_check',
      process:{component:'device',outcome:'process_signal',signal:'SIGTERM',signalNumber:15,step:'transfer'},
      check:{source:'task_monitor',kind:'timeout',check:'task_checks',elapsedMs:500}},
    wirelessDiagnostics:[{at,request:'heartbeat',code:'lost',fatal:true}],
    stages:[{phase:'transferring',startedAt:at,outcome:'failed'},{phase:'retry_checking',startedAt:at}]});
  const html=view.renderTaskDetails(value);
  for(const text of ['实际失败位置','Connection failed','SIGTERM','snapshot_check','检查超时或服务异常不等于目录权限已被撤销','lost','手机数据已保留','data-resume-backup=','data-discard-staged-backup='])assert.ok(html.includes(text),text);
  before(html,'tk-task-failure','tk-task-progress'); before(html,'实际失败位置','tk-task-progress');
  assert.match(sectionHTML(html,'process'),/<li class="failed">/);
  assert.match(sectionHTML(html,'authorization'),/task_checks/); assert.match(sectionHTML(html,'wireless'),/lost/);
});

test('non-native special progress preserves migration verification inventory and restore safety metrics', () => {
  const view=ui(),base=detailTask({native:null});
  const cases=[
    [{kind:'migration-export',phase:'exporting',totalBytes:100,doneBytes:50,doneFiles:2,migrationExport:{versionCount:3,writtenBytes:30}},/3 个版本的逻辑总量 100 B/,/迁移包已写入 30 B/,/多个版本共用的文件只写入一次/],
    [{kind:'verifybackup',phase:'checking',progressScope:'backup_verification',progress:50,totalBytes:100,doneBytes:50,totalFiles:4,doneFiles:2},/已处理 50 B \/ 100 B/,/已校验 2 \/ 4 个文件/],
    [{kind:'importbackup',phase:'extracting',progressScope:'snapshot_inventory',totalBytes:100,doneBytes:50,totalFiles:4,doneFiles:2},/已索引逻辑大小 50 B \/ 100 B/,/清单文件 2 \/ 4/],
    [{kind:'restore',phase:'restoring',restoreTransfer:{sentBytes:50,sentFiles:2,lastRequestAt:at}},/USB 已发送 50 B 数据/,/2 次文件发送完成/,/之后仍需等待手机应用数据和最终完成确认/]
  ];
  for(const [extra,...patterns] of cases){
    const html=view.renderTaskDetails({...base,...extra});
    assert.match(html,/role="progressbar"/); for(const pattern of patterns)assert.match(html,pattern);
    before(html,'data-task-section="log"','data-task-section="process"');
  }
});

test('backup finishing retains maintenance failures secondary logs and next incremental progress', () => {
  const view=ui(),value=detailTask({native:null,state:'succeeded',phase:'complete',storageFormat:'directory-v1',postProcessing:true,
    copyProgress:{history:[{phase:'backup_recovery',startedAt:at,finishedAt:at,outcome:'completed'}],
      stage:{phase:'next_incremental',startedAt:at},doneFiles:2,totalFiles:4}});
  const maintenance={id:'maintenance',kind:'maintenance',state:'failed',phase:'maintaining',message:'Maintenance failed',createdAt:at,
    failure:{code:'storage_unavailable'},logs:[{at,message:'Maintenance event'}]};
  const html=view.renderTaskDetails(value,{maintenance});
  for(const text of ['备份已保存 · NAS 收尾','更新迁移恢复资料','Maintenance failed','Maintenance event','正在为下次备份准备增量数据','已准备 2 / 4 个文件'])assert.ok(html.includes(text),text);
  assert.match(sectionHTML(html,'maintenance-log'),/data-task-section="maintenance-log">/);
  assert.match(sectionHTML(html,'log'),/data-task-section="log" open>/);
});


// ---- history saving (sealing) ----
import {nativeDevice as historySavingDevice} from '../webui/js/native-api.js';
const savingWire = (state, extra = {}) => ({attempt_id:'f'.repeat(32),work_id:'e'.repeat(32),job_id:ID,state,phase:'',scanned_files:1200,synced_files:987,bytes:5*1024**2,pending_count:1,
  can_pause:['queued','running'].includes(state),can_retry:['paused','failed'].includes(state),can_discard:['failed','data_suspect'].includes(state),updated_at:at,...extra});
const savingModel = wire => historySavingDevice({udid:A,name:'Test phone',sealing_operation:wire}).sealing;
const savingTask = wire => task(null,{state:'succeeded',summary:{history_state:'pending',completed_at:at},device:{backing_up:false,backup_progress:undefined,sealing_operation:wire}});
const savingSteps = [
  ['queued','','等待中','手机上的数据已经传完，正在等待整理保存。',false,'archiving'],
  ['running','preparing','准备','正在准备整理保存这次备份。',true,'archiving'],
  ['running','','准备','正在准备整理保存这次备份。',true,'archiving'],
  ['running','syncing','写入磁盘','正在把这次备份写入磁盘。',true,'archiving'],
  ['running','verifying','核对文件','正在核对这次备份的文件。',true,'archiving'],
  ['running','publishing','登记','即将完成，正在登记为历史备份。',false,'archiving'],
  ['stopping','','正在暂停','正在暂停，写完手头的文件就会停下。',false,'archiving'],
  ['paused','','已暂停','整理保存已暂停，传完的数据都还在。',false,'paused'],
  ['failed','','未完成','整理保存没有完成，传完的数据还在 NAS 上。',false,'failed'],
  ['data_suspect','','数据可能不完整','整理保存时磁盘写入出错，这份数据可能不完整。',false,'failed'],
  ['discarding','discarding','正在丢弃','正在丢弃这次没有保存成功的备份。',false,'archiving']
];
const visible = html => html.replace(/<[^>]*>/g,' ');

for (const language of ['zh-CN','en']) test('history saving progress shows the step and counters and never a percentage ' + language, async () => {
  const view = ui(language);
  for (const [state,phase,step,lead,moving,mapped] of savingSteps) {
    const wire = savingWire(state,{phase}), sealing = savingModel(wire), value = await savingTask(wire), name = `${state}:${phase}`;
    assert.equal(value.state,mapped,name); assert.equal(value.sealing,state,name);
    assert.equal(view.sealingLead(sealing),view.t(lead),name);
    const brief = view.sealingProgressBrief(sealing);
    assert.equal(brief.percent,null,name); assert.equal(brief.indeterminate,moving,name); assert.equal(brief.label,view.t(step),name);
    assert.deepEqual(normalize(Object.keys(brief)).sort(),['facts','indeterminate','label','percent']);
    assert.equal(brief.facts.length,2,name); assert.equal(brief.facts[0],view.t('已核对 {0} 个文件','1,200'),name);
    assert.ok(brief.facts[1].startsWith(view.t('已写入 {0}','')),name); assert.ok(!brief.facts.join(' ').includes('987'),'synced_files is not shown');
    const html = view.renderTaskProgress(value,{sealing}), text = visible(html);
    assert.match(html,/data-progress-scope="history"/,name); assert.ok(html.includes(`<strong>${view.t('整理保存')}</strong>`),name);
    assert.ok(html.includes(`<div class="tk-workflow-current"><strong>${view.t(step)}</strong></div>`),name);
    assert.equal(bar(html).includes(' indeterminate'),moving,name); assert.ok(bar(html).includes('unmeasured'),name);
    assert.doesNotMatch(html,/aria-valuenow|data-native-transfer-speed|data-native-average-speed/,name);
    assert.doesNotMatch(text,/%|剩余时间|预计|remaining|\bETA\b/i,name);
    assert.doesNotMatch(text,/sealing|seal\b|transaction|封存|事务|[;；]/i,name);
    if (language === 'en') assert.doesNotMatch(text,/\p{Script=Han}/u,name);
    assert.equal(view.taskProgressBrief(value).percent,null,name);
  }
  const idle = savingModel(savingWire('running',{phase:'syncing',scanned_files:0,bytes:0}));
  assert.deepEqual(normalize(view.sealingProgressBrief(idle).facts),[]);
  assert.doesNotMatch(view.renderTaskProgress(await savingTask(savingWire('running',{phase:'syncing'})),{sealing:idle}),/tk-task-metrics/);
  for (const bad of [null,undefined,{},{state:'done'}]) {
    const brief = view.sealingProgressBrief(bad);
    assert.equal(brief.percent,null); assert.equal(brief.indeterminate,false); assert.equal(brief.label,''); assert.deepEqual(normalize(brief.facts),[]);
    assert.equal(view.sealingLead(bad),'');
  }
});

test('history saving rendering applies only to the job the backend names and falls back without device data', async () => {
  const view = ui(), wire = savingWire('running',{phase:'syncing'}), sealing = savingModel(wire);
  const named = await savingTask(wire);
  assert.doesNotMatch(view.renderTaskProgress(named),/data-progress-scope="history"/,'without the device snapshot the ordinary renderer is used');
  assert.doesNotMatch(view.renderTaskProgress(named,{sealing:null}),/data-progress-scope="history"/);
  const unrelated = await savingTask(savingWire('running',{phase:'syncing',job_id:'bkp-000000000002'}));
  assert.equal('sealing' in unrelated,false);
  assert.doesNotMatch(view.renderTaskProgress(unrelated,{sealing}),/data-progress-scope="history"|整理保存/);
  const running = await task();
  assert.equal(view.renderTaskProgress(running,{sealing}),view.renderTaskProgress(running),'a live backup is unaffected by a pending save of another job');
});

for (const language of ['zh-CN','en']) test('task details explain a paused or unfinished history save with the card sentence ' + language, async () => {
  const view = ui(language);
  for (const [state,lead,heading] of [['paused','整理保存已暂停，传完的数据都还在。','任务已暂停'],['failed','整理保存没有完成，传完的数据还在 NAS 上。','任务未完成'],['data_suspect','整理保存时磁盘写入出错，这份数据可能不完整。','任务未完成']]) {
    const wire = savingWire(state,{error_code:state === 'failed' ? 'api.history_capacity' : ''}), sealing = savingModel(wire), value = await savingTask(wire);
    const html = view.renderTaskDetails(value,{currentDevice:{id:A,connected:false,sealing}});
    assert.ok(html.includes(`<strong>${view.t(heading)}</strong><p role="status">${view.t(lead)}</p>`),state);
    assert.doesNotMatch(html,/tk-task-guidance/,'generic retry advice is replaced by the card');
    const other = view.renderTaskDetails(value,{currentDevice:{id:B,connected:false,sealing}});
    assert.ok(!other.includes(view.t(lead)),'another device never lends its state');
  }
});
