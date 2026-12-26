import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import vm from 'node:vm';
import {deleteNativeCurrentBackup,readNativeOperation,nativeOperationMessage} from '../webui/js/native-operations.js';
import {nativeOperation,nativeRestoreTask} from '../webui/js/native-api.js';
import {startConfirmedRestore} from '../webui/js/restore-start.js';
import {renderTaskProgress,renderTaskDetails,taskPresentation,taskProgressBrief} from '../webui/js/task-view.js';
import {postRestoreSummary} from '../webui/js/post-restore.js';
import {createNativeAPI, APIError, nativeDevice, unsupportedOperations, nativeHistoryFileURL, nativeCurrentFileURL, nativeHistoryFolderURL, nativeCurrentFolderURL, nativeLiveFolderURL, nativeHistoryMediaKind, validateNativeHistoryMediaURL, readNativeHistoryMedia} from '../webui/js/native-api.js';

const A = 'a'.repeat(40), B = 'b'.repeat(40), P = 'c'.repeat(32);

test('folder URL builders keep current/history/live roots and encoded subdirectories separate from file endpoints',()=>{
  const revision='d'.repeat(64),app='com.example.Shared_App-1',child='资料 & + ?#% "export"/子目录';
  for(const current of [false,true])for(const dir of ['Documents','Documents/'+child]){
    const value=current?nativeCurrentFolderURL(A,revision,app,dir):nativeHistoryFolderURL(P,A,revision,app,dir);
    const u=new URL(value,'https://native.test');
    assert.equal(u.pathname,current?'/api/backup-current/folder':`/api/backup-point/${P}/folder`);
    assert.deepEqual(Object.fromEntries(u.searchParams),{udid:A,revision,app,dir});
    assert.equal(u.hash,'');assert.equal(u.searchParams.size,4);assert.ok(!value.includes('资料'));
    assert.throws(()=>validateNativeHistoryMediaURL(value,'https://native.test'),errorStatus(400));
  }
  for(const path of ['',child]){
    const value=nativeLiveFolderURL(A,revision,app,path),u=new URL(value,'https://native.test');
    assert.equal(u.pathname,`/api/devices/${A}/live-files/folder-download`);
    assert.deepEqual(Object.fromEntries(u.searchParams),{category:'apps',app,path,revision});assert.equal(u.hash,'');
    for(const key of ['q','offset','after','file_id','inline','udid'])assert.equal(u.searchParams.has(key),false);
  }
});
test('folder URL builders reject unknown revisions, identities, app injection and noncanonical directories',()=>{
  const revision='d'.repeat(64),app='com.example.Shared';
  const builders=[(udid,rev,id,path)=>nativeCurrentFolderURL(udid,rev,id,path),(udid,rev,id,path)=>nativeHistoryFolderURL(P,udid,rev,id,path),nativeLiveFolderURL];
  for(const build of builders){
    for(const udid of ['',null,{},'../other','phone?q=all'])assert.throws(()=>build(udid,revision,app,'Documents'),errorStatus(400));
    for(const rev of ['',null,undefined,{},7,'x'.repeat(64),'D'.repeat(64)])assert.throws(()=>build(A,rev,app,'Documents'),errorStatus(400));
    for(const id of ['',null,'com.app&q=all','com.app/other','com.app#x','应用'])assert.throws(()=>build(A,revision,id,'Documents'),errorStatus(400));
    for(const path of [undefined,null,{},'/Documents','Documents/../escape','Documents//child','Documents/./child','Documents/child/','Documents\\child','Documents/\u0000x','Documents/\ud800','Documents/'+'x'.repeat(1024)])assert.throws(()=>build(A,revision,app,path),errorStatus(400));
  }
  for(const dir of ['','Library','Documents-other'])for(const build of builders.slice(0,2))assert.throws(()=>build(A,revision,app,dir),errorStatus(400));
  for(const id of ['',null,'../current','a'.repeat(31)])assert.throws(()=>nativeHistoryFolderURL(id,A,revision,app,'Documents'),errorStatus(400));
});
const jobID = n => `bkp-${n.toString(16).padStart(12,'0')}`;
const at = n => new Date(Date.UTC(2026,10,29,0,n)).toISOString();
const dev = (udid = A, extra = {}) => ({udid,name:'Test phone',device_type:'iPhone15,2',conn:'usb',presence_known:true,online:true,pairing_state:'paired',operations_available:false,details:{product_version:'18.1'},...extra});
const status = devices => ({devices,connection_services:[{connection:'usb',health:'healthy',recovery:'idle'},{connection:'wifi',health:'unavailable',recovery:'idle'}]});
const meta = {authenticated:true,auth_enabled:true,mode:'native',csrf:'real-native-csrf',user:{id:'iPhoneBackup',name:'iPhoneBackup'},version:'test',storage_setup:false,storage_enabled:true,experimental_operations:false};
const operation = (extra={}) => ({operation_id:'op-'+'a'.repeat(32),udid:A,kind:'unpack',state:'running',started_at:at(1),...extra});
const config = extra => ({udid:A,name:'Test phone',backup_directory:'/share/Backups',start_time:'18:00',end_time:'06:00',backup_interval:24,min_battery_level:20,only_when_charging:true,auto_backup_enabled:false,history:{enabled:false,count:2},history_policy_pending:false,...extra});
const job = (n,udid = A,extra = {}) => ({id:jobID(n),udid,device_name:'Test phone',operation:'backup',state:'succeeded',requested_mode:'auto',started_at:at(n),completed_at:at(n+1),history_committed:false,...extra});
const historyPoint = (udid = A, extra = {}) => ({id:P,udid,store_id:'d'.repeat(32),revision:7,
  completed_at:at(1),committed_at:at(2),state:'normal',encryption:'unknown',bytes:50,bytes_known:true,
  can_delete:true,in_use:false,pinned:false,baseline:false,can_pin:true,can_check:true,can_export:false,completion_unknown:false,...extra});
const historyPointPath = (udid = A, id = P) => `devices/${udid}/history-points/${id}`;
const removedDevice = (udid = A, extra = {}) => ({udid,name:'Test phone',device_type:'iPhone15,2',removed_at:at(5),last_backup:at(1),backup_preserved:true,...extra});
const removalReply = action => {
  const code = action === 'remove' ? 'api.device_removed' : 'api.device_restored';
  return {code,message_code:code,params:{},message:action === 'remove' ? 'Device removed; backups preserved.' : 'Device shown again.',...(action === 'remove' ? {removed_at:at(5)} : {})};
};
const response = (body,statusCode = 200) => new Response(JSON.stringify(body),{status:statusCode,headers:{'content-type':'application/json'}});
function fixture(handler = () => undefined) {
  const calls = []; let cookie = 'iphonebackup_lang=zh-CN';
  const api = createNativeAPI({origin:'https://native.test',getCookie:() => cookie,setCookie:value => { cookie = value; },fetch:async (input,options) => {
    const url = new URL(input), body = options.body === undefined ? undefined : JSON.parse(options.body);
    const call = {url,options,body}; calls.push(call);
    assert.equal(url.origin,'https://native.test'); assert.ok(url.pathname.startsWith('/api/'));
    assert.equal(options.credentials,'same-origin'); assert.equal(options.mode,'same-origin'); assert.equal(options.redirect,'error');
    assert.equal(options.headers['X-CSRF-Token'],undefined);
    const result = await handler(call);
    if (result !== undefined) return result instanceof Response ? result : response(result);
    if (url.pathname === '/api/restore-tasks') return response({items:[],recording_status:'available'});
    if (url.pathname === '/api/webui-session') return response(meta);
    if (url.pathname === '/api/directories') return response({path:'',parent:'',directories:[{name:'Backups',path:'/share/Backups'}]});
    if (url.pathname === `/api/webui-config/${A}`) return response(config());
    throw new Error(`Unexpected fetch ${options.method} ${url.pathname}${url.search}`);
  }});
  return {api,calls,cookie:() => cookie};
}
const errorStatus = status => error => error instanceof APIError && error.status === status;
const storageBenchmark=(extra={})=>({ok:true,udid:A,directory:'/share/Backups',completed_at:at(1),result_saved:true,bytes:32*1024**2,write:{bytes:32*1024**2,duration_seconds:2,bytes_per_second:16*1024**2},read:{bytes:32*1024**2,duration_seconds:1,bytes_per_second:32*1024**2},write_synced:true,checksum_verified:true,cleanup:{status:'removed'},...extra});
const storageBenchmarkHistory=(last_result=null,extra={})=>({udid:A,directory:'/share/Backups',last_result,...extra});
for(const last of [null,storageBenchmark()])test('storage benchmark GET reads '+(last?'saved success':'empty history')+' without CSRF or POST',async()=>{
  const reply=storageBenchmarkHistory(last),f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?reply:undefined);
  const value=await f.api.api(`devices/${A}/storage-benchmark`);assert.deepEqual(value,reply);assert.equal(f.calls.length,1);
  const call=f.calls[0];assert.equal(call.options.method,'GET');assert.equal(call.body,undefined);assert.equal(call.url.search,'');assert.equal(call.options.headers['X-IPhoneBackup-CSRF'],undefined);
  if(last){assert.equal(value.last_result.completed_at,at(1));assert.equal(value.last_result.result_saved,true)}
});
test('storage benchmark GET rejects missing, malformed and cross-directory/device history',async()=>{
  const bad=[null,[],{}, {udid:A,directory:'/share/Backups'},storageBenchmarkHistory(null,{udid:B}),storageBenchmarkHistory(null,{directory:''}),storageBenchmarkHistory(null,{directory:17}),storageBenchmarkHistory(false),storageBenchmarkHistory([]),storageBenchmarkHistory({}),storageBenchmarkHistory(storageBenchmark({directory:'/share/Other'})),storageBenchmarkHistory(storageBenchmark({udid:B})),storageBenchmarkHistory(storageBenchmark({result_saved:false})),storageBenchmarkHistory(storageBenchmark({completed_at:''})),storageBenchmarkHistory(storageBenchmark({result_saved:'true'})),storageBenchmarkHistory(storageBenchmark({checksum_verified:false})),storageBenchmarkHistory(storageBenchmark({cleanup:{status:'failed',file:'.iphonebackup-speed-owned'}}))];
  for(const value of bad){const f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?response(value):undefined);await assert.rejects(f.api.api(`devices/${A}/storage-benchmark`),errorStatus(502));assert.equal(f.calls.length,1);assert.equal(f.calls[0].options.method,'GET')}
});
test('storage benchmark GET rejects query injection and nonempty bodies before any request',async()=>{
  const f=fixture();
  for(const query of ['q=1','directory=%2Fshare%2FOther','udid='+B,'last_result=1','q=1&q=2'])await assert.rejects(f.api.api(`devices/${A}/storage-benchmark?${query}`),errorStatus(501));
  for(const body of [{},{path:'/share/Other'},{bytes:1},[],null])await assert.rejects(f.api.api(`devices/${A}/storage-benchmark`,{body}),errorStatus(400));
  assert.equal(f.calls.length,0);
});
test('storage benchmark GET preserves backend failure and does not retry as POST',async()=>{
  const f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?response({error:'history unavailable',code:'storage_benchmark_read_failed'},503):undefined);
  await assert.rejects(f.api.api(`devices/${A}/storage-benchmark`),error=>error.status===503&&error.code==='storage_benchmark_read_failed');assert.equal(f.calls.length,1);assert.equal(f.calls[0].options.method,'GET');
});
test('storage benchmark POST accepts unsaved measurements only with explicit persistence state',async()=>{
  const reply=storageBenchmark({result_saved:false,save_error:'disk full'}),f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?reply:undefined);await f.api.openSession();
  assert.deepEqual(await f.api.mutate(`devices/${A}/storage-benchmark`,{}),reply);assert.equal(f.calls.at(-1).options.method,'POST');
});
test('storage benchmark only forwards an explicit empty-body CSRF-protected request',async()=>{
  const f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?storageBenchmark():undefined);
  await assert.rejects(f.api.mutate(`devices/${A}/storage-benchmark`),errorStatus(403));
  await f.api.openSession();const count=f.calls.length;
  for(const body of [{path:'/share/Other'},{bytes:1},{other:true}])await assert.rejects(f.api.mutate(`devices/${A}/storage-benchmark`,body));
  await assert.rejects(f.api.mutate(`devices/${A}/storage-benchmark?q=1`));
  assert.equal(f.calls.length,count);
  const result=await f.api.mutate(`devices/${A}/storage-benchmark`,{});
  assert.equal(result.checksum_verified,true);
  const call=f.calls.at(-1);assert.equal(call.options.method,'POST');assert.deepEqual(call.body,{});assert.equal(call.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
});
test('storage benchmark rejects malformed success and preserves failure cleanup evidence',async()=>{
  for(const change of [{udid:B},{checksum_verified:false},{write_synced:false},{bytes:1},{cleanup:{status:'failed',file:'.iphonebackup-speed-owned'}},{read:{bytes:32*1024**2,duration_seconds:1,bytes_per_second:-1}},{completed_at:undefined},{completed_at:''},{completed_at:'not-a-date'},{result_saved:undefined},{result_saved:'true'},{result_saved:1},{save_error:{}},{directory:''},{write:{bytes:32*1024**2,duration_seconds:0,bytes_per_second:1}}]){
    const f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?{...storageBenchmark(),...change}:undefined);
    await f.api.openSession();await assert.rejects(f.api.mutate(`devices/${A}/storage-benchmark`),errorStatus(502));
  }
  const f=fixture(call=>call.url.pathname===`/api/storage-benchmark/${A}`?response({ok:false,code:'storage_benchmark_busy',error:'busy',cleanup:{status:'failed',file:'.iphonebackup-speed-owned'}},409):undefined);
  await f.api.openSession();await assert.rejects(f.api.mutate(`devices/${A}/storage-benchmark`),error=>error.status===409&&error.code==='storage_benchmark_busy'&&error.details.cleanup.file==='.iphonebackup-speed-owned');
});
// Synthetic protocol fixtures only: these tests never contact a NAS or phone.
const restoreID = n => 'rst-'+n.toString(16).padStart(32,'0');
const restoreRaw = (extra={}) => ({id:restoreID(1),deviceId:B,deviceName:'Target',sourceDeviceId:A,sourceDeviceName:'Source',backupId:P,
  transport:'usb',state:'queued',phase:'preparing',createdAt:at(30),updatedAt:at(30),finishedAt:null,doneBytes:0,totalBytes:100,doneFiles:0,totalFiles:2,persistence:'saved',...extra});
const restorePreviewReply = (extra={}) => ({confirmation:'synthetic-confirmation',transport:'usb',space:{status:'ok',backupBytes:100,capacityBytes:1000,freeBytes:800},
  encrypted:false,sourceVersion:'18.0',targetVersion:'18.1',expiresAt:new Date(Date.now()+600000).toISOString(),...extra});
function restoreFixture({encrypted=false,space,previewExtra={},rawExtra={},handler=()=>undefined}={}) {
  let lastPreview;
  const f=fixture(async call=>{
    const override=await handler(call);if(override!==undefined)return override;
    const {url,body}=call;
    if(url.pathname==='/api/status')return status([dev(A,{online:false}),dev(B,{details:{product_version:'18.1',storage_total:1000,storage_available:800}})]);
    if(url.pathname.startsWith('/api/backup-history/'))return {points:url.pathname.endsWith(A)?[historyPoint(A,{encryption:encrypted===null?'unknown':encrypted?'encrypted':'unencrypted'})]:[],total:url.pathname.endsWith(A)?1:0,next_offset:0,
      current_source:url.pathname.endsWith(A)?{kind:'current',available:true}:undefined};
    if(url.pathname.startsWith('/api/backup-jobs/'))return {jobs:[],recording_status:'available',has_more:false};
    if(url.pathname==='/api/restore-preview'){lastPreview=body;return restorePreviewReply({encrypted:!!encrypted,...(space?{space}:{}),...previewExtra,transport:body.transport});}
    if(url.pathname==='/api/restore-start')return response(restoreRaw({backupId:lastPreview.backupId,sourceDeviceId:lastPreview.sourceDeviceId,deviceId:lastPreview.targetDeviceId,transport:lastPreview.transport,...rawExtra}),202);
  });
  return f;
}
const selectionBody = (extra={}) => ({backupId:P,targetDeviceId:B,transport:'usb',setupUSB:false,findMyReviewed:true,...extra});
async function loadRestore(f){await f.api.openSession();return (await f.api.api('backups')).items;}

test('space is a cached estimate only, with no preflight or confirmation request',async()=>{
  const f=restoreFixture();await loadRestore(f);const count=f.calls.length;
  const body={backupId:P,targetDeviceId:B,transport:'usb',setupUSB:false};
  assert.deepEqual(await f.api.mutate('restore/space',body),{status:'ok',backupBytes:50,capacityBytes:1000,freeBytes:800,estimated:true});
  const latest={...body,backupId:`latest:${A}`};
  assert.deepEqual(await f.api.mutate('restore/space',latest),{status:'unknown',backupBytes:null,capacityBytes:1000,freeBytes:800,estimated:true});
  // The latest backup's size is read separately by the page, which passes it along for the estimate.
  assert.deepEqual(await f.api.mutate('restore/space',{...latest,backupBytes:50}),{status:'ok',backupBytes:50,capacityBytes:1000,freeBytes:800,estimated:true});
  assert.equal((await f.api.mutate('restore/space',{...latest,backupBytes:900})).status,'low');
  assert.equal((await f.api.mutate('restore/space',{...latest,backupBytes:1100})).status,'capacity_insufficient');
  for(const backupBytes of [null,-1,1.5,'50'])assert.equal((await f.api.mutate('restore/space',{...latest,backupBytes})).status,'unknown');
  assert.equal((await f.api.mutate('restore/space',{...body,backupBytes:900})).backupBytes,50,'a recorded size is not overridden');
  await assert.rejects(f.api.mutate('restore/preview',selectionBody({backupBytes:50})));
  assert.equal(f.calls.length,count);
  for(const delta of [{backupId:'a'.repeat(32)},{setupUSB:true},{transport:'auto'},{targetDeviceId:'../bad'}])await assert.rejects(f.api.mutate('restore/space',{...body,...delta}));
  assert.equal(f.calls.length,count);
});

test('restore confirmation validates acknowledgement, expiry, encryption and low space without enabling settings',async()=>{
  const f=restoreFixture({encrypted:true});await loadRestore(f);
  const before=f.calls.length;
  for(const delta of [{findMyReviewed:false},{setupUSB:true},{sourceDeviceId:B},{backupId:'latest:bad/source'}])await assert.rejects(f.api.mutate('restore/preview',selectionBody(delta)));
  for(const body of [{},{confirmation:'not-issued',confirm:true,password:''}])await assert.rejects(f.api.mutate('restore',body));
  assert.equal(f.calls.length,before);
  const preview=await f.api.mutate('restore/preview',selectionBody());
  const start={confirmation:preview.confirmation,confirm:true,password:' exact synthetic password '};
  await assert.rejects(f.api.mutate('restore',{...start,confirm:false}),e=>e.code==='restore_confirmation_invalid');
  await assert.rejects(f.api.mutate('restore',{...start,password:''}),e=>e.code==='restore_password_required');
  await f.api.mutate('restore',start);assert.deepEqual(f.calls.at(-1).body,start);
  for(const extra of [{confirmation:''},{expiresAt:at(1)},{encrypted:null},{space:{status:'made_up'}}]){
    const bad=restoreFixture({previewExtra:extra});await loadRestore(bad);
    await assert.rejects(bad.api.mutate('restore/preview',selectionBody()),errorStatus(502));
    assert.ok(!bad.calls.some(c=>c.url.pathname==='/api/restore-start'));
  }
  const low=restoreFixture({space:{status:'low',backupBytes:100,capacityBytes:1000,freeBytes:20}});await loadRestore(low);
  const token=(await low.api.mutate('restore/preview',selectionBody())).confirmation;
  await assert.rejects(low.api.mutate('restore',{confirmation:token,confirm:true,password:''}),e=>e.code==='restore_low_space');
  await low.api.mutate('restore',{confirmation:token,confirm:true,password:'',acceptLowSpace:true});
  assert.equal(low.calls.at(-1).body.acceptLowSpace,true);
});

test('unknown encryption preserves the supplied password and discovered encryption allows a corrected submission',async()=>{
  for(const encrypted of [null,true,false]){
    const f=restoreFixture({encrypted:encrypted===false?false:true});await loadRestore(f);
    let draft={...selectionBody(),encrypted,reviewed:true,password:' synthetic password '};
    const task=await startConfirmedRestore({readSelection:()=>({...draft}),mutate:f.api.mutate});
    assert.equal(task.state,'queued');assert.equal(f.calls.at(-1).body.password,encrypted===false?'':' synthetic password ');
  }
  const f=restoreFixture({encrypted:true});await loadRestore(f);
  let draft={...selectionBody(),encrypted:null,reviewed:true,password:''};
  await assert.rejects(startConfirmedRestore({readSelection:()=>({...draft}),mutate:f.api.mutate}),e=>e.code==='restore_password_required'&&/已加密/.test(e.message));
  assert.equal(f.calls.filter(c=>c.url.pathname==='/api/restore-start').length,0);
  draft.password='corrected synthetic password';
  assert.equal((await startConfirmedRestore({readSelection:()=>({...draft}),mutate:f.api.mutate})).state,'queued');
  assert.equal(f.calls.filter(c=>c.url.pathname==='/api/restore-start').length,1);
});

test('restore controller keeps consent and selection binding and never automatically resubmits failures',async()=>{
  for(const change of [null,{reviewed:false},{backupId:'other'},{targetDeviceId:A},{transport:'network'},{setupUSB:true}]){
    let draft={...selectionBody(),encrypted:false,reviewed:true},writes=0;
    await assert.rejects(startConfirmedRestore({readSelection:()=>draft&&({...draft}),mutate:async()=>{writes++;draft=change===null?null:{...draft,...change};return restorePreviewReply();}}),/选择已变化/);
    assert.equal(writes,1);
  }
  for(const code of ['restore_disabled','restore_confirmation_invalid','restore_source_changed','restore_target_changed']){
    const f=restoreFixture({handler:({url})=>url.pathname==='/api/restore-start'?response({error:'请核对设置后重试',code},409):undefined});await loadRestore(f);
    await assert.rejects(startConfirmedRestore({readSelection:()=>({...selectionBody(),encrypted:false,reviewed:true}),mutate:f.api.mutate}),e=>e.code===code&&e.message==='请核对设置后重试');
    assert.equal(f.calls.filter(c=>c.url.pathname==='/api/restore-start').length,1);
    assert.ok(!f.calls.some(c=>c.url.pathname.includes('save-config')));
  }
  for(const rawExtra of [{id:'fake'},{state:'succeeded',phase:'preparing'},{deviceId:A},{backupId:'f'.repeat(32)}]){
    const f=restoreFixture({rawExtra});await loadRestore(f);
    const preview=await f.api.mutate('restore/preview',selectionBody());
    await assert.rejects(f.api.mutate('restore',{confirmation:preview.confirmation,confirm:true,password:''}),errorStatus(502));
  }
});

test('capacity blocking and newly discovered low space require a fresh explicit user submission',async()=>{
  for(const status of ['low','capacity_insufficient']){
    const f=restoreFixture({space:{status,backupBytes:100,capacityBytes:status==='low'?1000:50,freeBytes:20}});await loadRestore(f);
    const draft={...selectionBody(),encrypted:false,reviewed:true,acceptLowSpace:false};
    const pending=startConfirmedRestore({readSelection:()=>({...draft}),mutate:f.api.mutate});
    if(status==='low')assert.equal(await pending,null);else await assert.rejects(pending,/无法开始还原/);
    assert.equal(f.calls.filter(c=>c.url.pathname==='/api/restore-start').length,0);
  }
});

test('Go omitempty restore responses work through start, list, live and detail without errorCode',async()=>{
  for(const state of ['queued','running','succeeded']){
    const raw=restoreRaw({state,phase:state==='succeeded'?'finished':state==='running'?'restoring':'preparing',
      ...(state==='succeeded'?{finishedAt:at(31)}:{})});
    assert.equal(Object.hasOwn(raw,'errorCode'),false,'fixture must match Go omitempty instead of supplying an empty string');
    const wire=JSON.stringify(raw);
    assert.doesNotMatch(wire,/"errorCode"/);
    const f=restoreFixture({rawExtra:raw,handler:({url})=>url.pathname==='/api/restore-tasks'?{items:[JSON.parse(wire)],recording_status:'available'}:
      url.pathname===`/api/restore-task/${raw.id}`?JSON.parse(wire):undefined});
    await loadRestore(f);
    const preview=await f.api.mutate('restore/preview',selectionBody());
    const start=await f.api.mutate('restore',{confirmation:preview.confirmation,confirm:true,password:''});
    const tasks=[start,(await f.api.api('tasks')).items[0],(await f.api.api('tasks/live')).items[0],
      (await f.api.api(`tasks/live?detail=${raw.id}`)).items[0],await f.api.api(`tasks/${raw.id}`)];
    for(const task of tasks){assert.equal(task.state,state);assert.equal(task.failure,null);assert.deepEqual(task.logs,[]);}
    assert.equal(Object.hasOwn(raw,'errorCode'),false,'normalization does not mutate the supplied response');
    assert.equal(nativeRestoreTask({...raw,errorCode:''}).state,state,'explicit empty strings remain compatible');
  }
});

test('restore error codes reject null/non-string values and remain mandatory for failed or interrupted tasks',async()=>{
  const invalid=[undefined,null,false,0,{},[]];
  for(const state of ['queued','running','succeeded','failed','interrupted']){
    const raw=restoreRaw({state,phase:['queued','running'].includes(state)?'preparing':'finished',
      ...(['queued','running'].includes(state)?{}:{finishedAt:at(31)})});
    for(const errorCode of invalid)assert.throws(()=>nativeRestoreTask({...raw,errorCode}),e=>e.code==='invalid_response',`${state}: ${String(errorCode)}`);
    if(['failed','interrupted'].includes(state)){
      assert.throws(()=>nativeRestoreTask(raw),e=>e.code==='invalid_response',`${state}: omitted code`);
      for(const errorCode of ['', '   '])assert.throws(()=>nativeRestoreTask({...raw,errorCode}),e=>e.code==='invalid_response');
      const errorCode=state==='failed'?'restore_failed':'restore_interrupted';
      assert.equal(nativeRestoreTask({...raw,errorCode}).failure.code,errorCode);
    }else assert.throws(()=>nativeRestoreTask({...raw,errorCode:'restore_failed'}),e=>e.code==='invalid_response');
  }
  for(const rawExtra of [{errorCode:null},{errorCode:42},{state:'failed',phase:'finished'},{state:'interrupted',phase:'finished'}]){
    const f=restoreFixture({rawExtra});await loadRestore(f);
    const preview=await f.api.mutate('restore/preview',selectionBody());
    await assert.rejects(f.api.mutate('restore',{confirmation:preview.confirmation,confirm:true,password:''}),e=>e.code==='invalid_response');
  }
});

test('USB and Wi-Fi preview and start both allow 80 seconds without changing consent or passwords',async()=>{
  for(const transport of ['usb','network']){
    const draft={...selectionBody({transport}),reviewed:true,encrypted:true,password:' exact synthetic password '},calls=[],phases=[];
    const task=await startConfirmedRestore({readSelection:()=>draft,onPhase:phase=>phases.push(phase),mutate:async(route,body,method,options)=>{
      calls.push({route,body,method,options});
      return route==='restore/preview'?restorePreviewReply({transport,encrypted:true}):{id:restoreID(1)};
    }});
    assert.equal(task.id,restoreID(1));assert.deepEqual(phases,['preflight','submitting']);
    assert.deepEqual(calls.map(({route,method,options})=>({route,method,options})),[
      {route:'restore/preview',method:'POST',options:{timeoutMs:80_000}},
      {route:'restore',method:'POST',options:{timeoutMs:80_000}}
    ]);
    assert.deepEqual(calls[0].body,selectionBody({transport}));
    assert.deepEqual(calls[1].body,{confirmation:'synthetic-confirmation',confirm:true,password:' exact synthetic password '});
    assert.equal(draft.password,'','submission still clears the captured password');
  }
});

test('native restore remains read-only until explicit consent and rejects malformed task responses',async()=>{
  let calls=0;
  await assert.rejects(startConfirmedRestore({readSelection:()=>({...selectionBody(),reviewed:false}),mutate:async()=>{calls++;}}),/核对/);
  assert.equal(calls,0);
  for(const extra of [{id:'not-a-task'},{deviceId:''},{sourceDeviceId:''},{transport:'wifi'},{state:'unknown'},{phase:'transferring'},{createdAt:'bad'},
    {updatedAt:'bad'},{finishedAt:'bad'},{persistence:'pending'},{doneBytes:-1},{totalFiles:null},{errorCode:'restore_failed'},
    {state:'failed',errorCode:''},{state:'running',phase:'finished'}])assert.throws(()=>nativeRestoreTask(restoreRaw(extra)),e=>e.code==='invalid_response');
  for(const payload of [{items:[],recording_status:'unavailable'},{items:[restoreRaw(),restoreRaw()],recording_status:'available'}]){
    const f=restoreFixture({handler:({url})=>url.pathname==='/api/restore-tasks'?payload:undefined});
    await assert.rejects(f.api.api('tasks/live'),errorStatus(502));
  }
});

test('restore tasks merge with paginated backups, support live detail, and preserve recording errors',async()=>{
  const records=[restoreRaw(),restoreRaw({id:restoreID(2),createdAt:at(1)})];
  const f=jobFixture(12);
  // Inject at the fetch boundary without changing any backup paging semantics.
  const mixed=fixture(({url})=>{
    if(url.pathname==='/api/restore-tasks')return {items:records,recording_status:'partial'};
    if(url.pathname.startsWith('/api/restore-task/'))return records.find(t=>url.pathname.endsWith(t.id));
    if(url.pathname==='/api/status')return status([dev(),dev(B)]);
    if(url.pathname.startsWith('/api/backup-jobs/')){
      const device=url.pathname.split('/').at(-1),jobs=f.records.filter(j=>j.udid===device),offset=+(url.searchParams.get('cursor')||0);
      return {jobs:jobs.slice(offset,offset+5),has_more:jobs.length>offset+5,next_cursor:String(offset+5),recording_status:'available'};
    }
  });
  const all=[];let cursor='';
  do{const page=await mixed.api.api('tasks?limit=3'+(cursor?'&before='+encodeURIComponent(cursor):''));all.push(...page.items);cursor=page.nextCursor;assert.equal(page.recording.restore,'partial');}while(cursor);
  assert.equal(all.length,14);assert.equal(new Set(all.map(t=>t.id)).size,14);assert.equal(all[0].kind,'restore');
  assert.equal((await mixed.api.api(`tasks/${restoreID(1)}`)).id,restoreID(1));
  assert.ok((await mixed.api.api(`tasks/live?detail=${restoreID(2)}`)).items.some(t=>t.id===restoreID(2)));
  for(const control of ['cancel','resume','stop'])await assert.rejects(mixed.api.mutate(`tasks/${restoreID(1)}/${control}`,{}),errorStatus(501));
  assert.ok(mixed.calls.every(c=>c.options.method==='GET'));
  for(const statusCode of [404,409,500,503]){
    const bad=restoreFixture({handler:({url})=>url.pathname.startsWith('/api/restore-task')?response({error:'还原记录读取失败',code:'restore_records_unavailable'},statusCode):undefined});
    for(const path of ['tasks','tasks/live',`tasks/${restoreID(1)}`])await assert.rejects(bad.api.api(path),e=>e.status===statusCode&&e.code==='restore_records_unavailable');
  }
});

test('native restore task presentation separates copy counts from phone progress and never fabricates success',()=>{
  for(const phase of ['preparing','validating','restoring']){
    const task=nativeRestoreTask(restoreRaw({state:'running',phase,doneBytes:50,doneFiles:1}));
    assert.equal(task.progress,null);assert.equal(taskPresentation(task).percent,phase==='preparing'?50:null);
    const html=renderTaskProgress(task);
    assert.doesNotMatch(html,/100%|手机报告的整体进度|预计剩余/);
    assert.equal(task.nativeProgress.local!==null,phase==='preparing');
    if(phase==='preparing'){assert.match(html,/50 B/);assert.match(html,/aria-valuenow="50"/);}
    else assert.doesNotMatch(html,/50 B|aria-valuenow=|50%/);
  }
  for(const extra of [{state:'queued'},{state:'running',doneBytes:200},{state:'running',totalBytes:0}])
    assert.equal(nativeRestoreTask(restoreRaw({phase:'preparing',doneBytes:50,...extra})).nativeProgress.percent,null);
  for(const state of ['succeeded','failed','interrupted']){
    const task=nativeRestoreTask(restoreRaw({state,phase:'finished',finishedAt:at(31),errorCode:state==='succeeded'?'':'restore_interrupted',persistence:'error'}));
    const html=renderTaskDetails(task);
    assert.match(html,/临时文件在结束后自动删除/);assert.doesNotMatch(html,/手动清理/);assert.match(html,/记录保存失败/);assert.doesNotMatch(html,/data-cancel=/);
    if(state==='succeeded'){
      assert.match(html,/工具已完成，请在手机核对/);
      assert.match(postRestoreSummary({restore:task}).note,/工具已完成，请在手机核对/);
    }
    else {assert.match(html,/还原未完成/);assert.match(html,/不会自动重跑/);assert.doesNotMatch(html,/工具已完成|所有必要步骤已通过/);}
  }
});

test('native restore progress uses copied bytes, the phone-reported percent and NAS timestamps only',()=>{
  const steps=[{phase:'preparing',at:at(30)},{phase:'validating',at:at(40)},{phase:'restoring',at:at(41)}];
  const copying=nativeRestoreTask(restoreRaw({state:'running',phase:'preparing',doneBytes:25,doneFiles:1,updatedAt:at(32),steps:steps.slice(0,1)}));
  assert.equal(copying.nativeProgress.percent,25);assert.equal(copying.nativeProgress.startedAt,at(30));assert.equal(copying.nativeProgress.measuredAt,at(32));
  let html=renderTaskProgress(copying);
  assert.match(html,/aria-valuenow="25"/);assert.match(html,/本地复制预计剩余/);assert.match(html,/不含之后的校验和手机还原/);assert.match(html,/平均速度/);
  const waiting=nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',updatedAt:at(41),steps}));
  assert.equal(waiting.nativeProgress.percent,null);assert.doesNotMatch(renderTaskProgress(waiting),/aria-valuenow=|预计剩余/);
  const phone=nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',updatedAt:at(41),steps,phone:{percent:40,sentBytes:0,at:at(45)}}));
  assert.equal(phone.nativeProgress.percent,40);assert.equal(phone.nativeProgress.startedAt,at(41));assert.equal(phone.nativeProgress.measuredAt,at(45));
  html=renderTaskProgress(phone);
  assert.match(html,/aria-valuenow="40"/);assert.match(html,/手机还原预计剩余/);assert.match(html,/进度由手机报告，可能停顿或跳变/);
  assert.deepEqual(phone.stages,[{phase:'preparing',startedAt:at(30),finishedAt:at(40)},{phase:'checking',startedAt:at(40),finishedAt:at(41)},{phase:'restoring',startedAt:at(41)}]);
  html=renderTaskDetails(phone);
  for(const text of ['准备还原数据','校验还原数据','还原手机'])assert.ok(html.includes(text),text);
  assert.match(html,/data-task-section="process"/);assert.doesNotMatch(html,/data-task-section="log"/);
  const early=nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',steps,phone:{percent:0.5,sentBytes:0,at:at(45)}}));
  assert.equal(early.nativeProgress.percent,0.5);assert.doesNotMatch(renderTaskProgress(early),/预计剩余/);
  // 工具报了已写入的字节数，就按字节算进度、平均速度和预计时间，不再用手机报告的百分比。
  const sent=nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',updatedAt:at(41),totalBytes:4194304,steps,phone:{percent:3,sentBytes:1048576,at:at(51)}}));
  assert.equal(sent.nativeProgress.percent,25);assert.deepEqual(sent.nativeProgress.sent,{bytes:1048576,totalBytes:4194304,measured:true});
  html=renderTaskProgress(sent);
  assert.match(html,/aria-valuenow="25"/);assert.match(html,/已写入手机 1 MB \/ 4 MB/);assert.match(html,/data-native-average-speed>平均速度 1\.7 KB\/s</);
  assert.match(html,/手机还原预计剩余 0小时30分0秒/);assert.match(html,/进度按已写入手机的数据量计算/);assert.doesNotMatch(html,/进度由手机报告/);
  assert.ok(taskProgressBrief(sent).facts.includes('已写入手机 1 MB / 4 MB'));
  // 写入量超过工作副本总量时不拿它算百分比，只显示已写入多少。
  const over=nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',updatedAt:at(41),steps,phone:{percent:60,sentBytes:120,at:at(51)}}));
  assert.equal(over.nativeProgress.percent,60);html=renderTaskProgress(over);
  assert.match(html,/已写入手机 120 B</);assert.match(html,/进度由手机报告/);
  const done=[...steps,{phase:'finished',at:at(50)}];
  const ok=nativeRestoreTask(restoreRaw({state:'succeeded',phase:'finished',finishedAt:at(50),updatedAt:at(50),steps:done,phone:{percent:100,sentBytes:100,at:at(49)}}));
  assert.equal(ok.nativeProgress.percent,null,'a finished task never shows a progress percent');
  assert.deepEqual(ok.stages.map(stage=>stage.phase),['preparing','checking','restoring','complete']);
  html=renderTaskDetails(ok);
  assert.equal((html.match(/工具已完成，请在手机核对还原结果/g)||[]).length,1);assert.doesNotMatch(html,/data-task-section="log"|role="progressbar"/);
  const failed=nativeRestoreTask(restoreRaw({state:'failed',phase:'finished',errorCode:'restore_device_failed',finishedAt:at(50),updatedAt:at(50),steps:done}));
  assert.deepEqual(failed.stages.map(stage=>stage.outcome||''),['','','failed','']);
  assert.deepEqual(failed.stages.map(stage=>stage.phase),['preparing','checking','restoring','finished']);
  html=renderTaskDetails(failed);
  assert.match(html,/<li class="failed">/);assert.ok(html.includes('任务未完成'));
  for(const extra of [{steps:{}},{steps:[null]},{steps:[{phase:'transferring',at:at(30)}]},{steps:[{phase:'preparing',at:'bad'}]},
    {phone:[]},{phone:{percent:'40',sentBytes:0,at:at(45)}},{phone:{percent:101,sentBytes:0,at:at(45)}},{phone:{percent:-1,sentBytes:0,at:at(45)}},{phone:{percent:40,sentBytes:0,at:'bad'}},
    {phone:{percent:40,at:at(45)}},{phone:{percent:40,sentBytes:-1,at:at(45)}},{phone:{percent:40,sentBytes:1.5,at:at(45)}},{phone:{percent:40,sentBytes:'25',at:at(45)}}])
    assert.throws(()=>nativeRestoreTask(restoreRaw({state:'running',phase:'restoring',...extra})),e=>e.code==='invalid_response',JSON.stringify(extra));
});

test('current-source operations open the unified callback even when restoreEnabled is off, without submitting',async()=>{
  const source=await readFile(new URL('../webui/js/native-operations.js',import.meta.url),'utf8');
  const nodes=new Map();let html='',opened,mutations=0;
  const node=key=>{if(!nodes.has(key))nodes.set(key,{dataset:{},events:{},addEventListener(name,fn){this.events[name]=fn;}});return nodes.get(key);};
  const ctx={Map,nativeOperation,$:node,t:v=>v,ht:v=>v,esc:v=>String(v),closeDialog(){},dialogVersion:()=>0,
    dialog:text=>{html=text;},dialogError:()=>'',document:{querySelectorAll:()=>[]}};
  vm.createContext(ctx);vm.runInContext(source.replace(/^import .*;\r?$/mg,'').replace(/^export /mg,''),ctx);
  await ctx.showNativeOperations({id:A,name:'Source',native:{},connected:false},{isCurrent:()=>true,
    api:async path=>path.endsWith('/settings')?{restoreEnabled:false}:{current_source:{kind:'point',point_id:P,available:true}},
    mutate:async()=>{mutations++;},onRestore:id=>{opened=id;}});
  assert.match(html,/选择备份/);assert.match(html,/保存设置/);assert.match(html,/导出备份文件/);
  assert.match(html,/备份管理/);assert.match(html,/还原会覆盖目标手机数据/);
  assert.match(html,/<details class="tk-backup-tools-permission"><summary>还原安全设置/);
  assert.doesNotMatch(html,/当前来源与设备操作|此设备可写当前备份|破坏性还原|解包当前来源/);
  assert.equal((html.match(/class="tk-backup-tool-row/g)||[]).length,4);
  assert.doesNotMatch(html,/id="native-current-restore" disabled|native-restore-form|skip_apps/);
  node('#native-current-restore').events.click();assert.equal(opened,P);assert.equal(mutations,0);
  assert.doesNotMatch(source,/restore-current|nativeRestoreBody|showNativeRestore/);
});

test('backup manager keeps source capabilities and all writes behind explicit actions',async()=>{
  const source=await readFile(new URL('../webui/js/native-operations.js',import.meta.url),'utf8');
  for(const current of [{kind:'current',available:true,can_delete:true},{kind:'point',point_id:P,available:true},{available:false}]){
    const nodes=new Map(),dialogs=[],writes=[];let encryption=0,restored;
    const node=key=>{if(!nodes.has(key))nodes.set(key,{dataset:{},events:{},checked:false,addEventListener(name,fn){this.events[name]=fn;}});return nodes.get(key);};
    const ctx={Map,nativeOperation,$:node,t:v=>v,ht:v=>v,esc:v=>String(v).replaceAll('<','&lt;').replaceAll('>','&gt;'),closeDialog(){},dialogVersion:()=>0,
      dialog:(html,options)=>dialogs.push({html,options}),dialogError:()=>'',document:{querySelectorAll:()=>[]},showDialogError:e=>assert.fail(e.message)};
    vm.createContext(ctx);vm.runInContext(source.replace(/^import .*;\r?$/mg,'').replace(/^export /mg,''),ctx);
    const context={isCurrent:()=>true,api:async path=>path.endsWith('/settings')?{restoreEnabled:false}:{current_source:current},mutate:async(path,body,method)=>{writes.push({path,body,method});return {restoreEnabled:body.restoreEnabled};},onEncryption:()=>{encryption++;},onRestore:id=>{restored=id;}};
    await ctx.showNativeOperations({id:A,name:'<synthetic>',native:{}},context);
    const {html,options}=dialogs[0];
    assert.match(html,/&lt;synthetic&gt;/);assert.equal(options.scrollInset,true);assert.match(options.footer,/data-action="close"/);
    assert.equal(/id="native-unpack" disabled/.test(html),!current.available);
    assert.equal(/id="native-current-delete" disabled/.test(html),current.can_delete!==true);
    assert.doesNotMatch(html,/id="native-restore-enabled"[^>]*checked|<details[^>]*open|操作编号/);
    assert.equal(writes.length,0);
    node('#native-encryption').events.click();assert.equal(encryption,1);assert.equal(writes.length,0);
    node('#native-current-restore').events.click();assert.equal(restored,current.available?(current.kind==='point'?P:`latest:${A}`):undefined);assert.equal(writes.length,0);
    node('#native-restore-enabled').checked=true;
    await node('#native-restore-setting').events.submit({preventDefault(){}});
    assert.equal(writes.length,1);assert.equal(writes[0].path,`devices/${A}/settings`);assert.equal(writes[0].method,'PUT');assert.deepEqual(Object.keys(writes[0].body),['restoreEnabled']);assert.equal(writes[0].body.restoreEnabled,true);
    assert.match(node('#native-setting-saved').textContent,/已保存/);
    if(current.available){await node('#native-unpack').events.click();assert.equal(writes.length,1);assert.match(dialogs.at(-1).html,/不会下载到当前浏览器|Manifest\.db/);assert.match(dialogs.at(-1).html,/id="native-unpack-confirm"/);}
  }
});

const fileTypes = ['all','photos','videos','audio','documents','databases','app-data','other'];
const fingerprint = 'e'.repeat(64);
const historyFiles = (extra = {}) => ({point_id:P,store_id:'d'.repeat(32),udid:A,revision:fingerprint,
  category:'all',q:'',offset:0,total:2,next_offset:1,
  categories:fileTypes.map(id => ({id,count:['all','photos'].includes(id) ? 2 : 0})),
  entries:[{file_id:'1'.repeat(40),domain:'CameraRollDomain',relative_path:'Media/DCIM/one.jpg',flags:1,category:'photos'}],...extra});

const currentFilesPath = `devices/${A}/current-backup/files`;
const currentFiles = (extra = {}) => historyFiles({point_id:'',store_id:'',...extra});

test('native phone media capability is explicit and list access is read-only',async()=>{
  assert.equal(nativeDevice(dev()).liveFilesAvailable,false);
  assert.equal(nativeDevice(dev(A,{liveMediaAvailable:true})).liveFilesAvailable,true);
  const item={path:'DCIM/100APPLE/a.HEIC',name:'a.HEIC',kind:'image',media:'photos',size:1024,modified:at(1)};
  const data={state:'ready',items:[item],total:1,next:'',revision:fingerprint,albums:[],upload:false,delete:false,directories:false};
  const target=`devices/${A}/live-files/photo-library?category=photos`;
  const f=fixture(()=>data);
  const result=await f.api.api(target);
  assert.deepEqual(result,data);assert.equal(f.calls.length,1);assert.equal(f.calls[0].url.pathname,`/api/devices/${A}/live-files/photo-library`);assert.equal(f.calls[0].options.method,'GET');
  for(const method of ['POST','PUT','DELETE','PATCH'])await assert.rejects(f.api.api(target,{method,body:{}}),errorStatus(501));
  for(const suffix of ['&category=photos','&app=x','&path=DCIM/a.HEIC','&album=favorites','&after=1','&revision=bad','&q='+ 'x'.repeat(257),'&refresh=0'])await assert.rejects(f.api.api(target+suffix),e=>[400,501].includes(e.status));
  assert.equal(f.calls.length,1);
  for(const delta of [{upload:true},{delete:true},{directories:true},{albums:[{id:'private'}]},{next:'1'},{total:0},{total:2},{revision:'bad'},{items:[{...item,path:'DCIM/../a.HEIC'}]},{items:[{...item,path:'DCIM/a.html',name:'a.html'}]},{items:[{...item,kind:'file'}]},{items:[{...item,media:'videos'}]},{items:[{...item,size:-1}]},{items:[{...item,modified:'invalid'}]},{items:[item,item],total:2}]){
    const bad=fixture(()=>({...data,...delta}));await assert.rejects(bad.api.api(target),errorStatus(502));
  }
  for(const [code,mapped] of [['live_media_changed','live_changed'],['api.busy','live_busy'],['account_identity_changed','account_identity_changed']]){
    const bad=fixture(()=>response({code,error:true},409));await assert.rejects(bad.api.api(target),e=>e.code===mapped);
  }
  const next=fixture(()=>({...data,items:[{...item,name:'b.HEIC',path:'DCIM/100APPLE/b.HEIC'}],total:2}));
  assert.equal((await next.api.api(target+`&after=1&revision=${fingerprint}`)).items[0].name,'b.HEIC');
});

test('native phone albums accept bounded directory names and reject unrelated media',async()=>{
  const album={id:'DCIM/100APPLE',title:'100APPLE',count:1};
  const item={path:'DCIM/100APPLE/a.png',name:'a.png',kind:'image',media:'photos',size:12,modified:at(1)};
  const page={state:'ready',items:[item],total:1,next:'',revision:fingerprint,albums:[album],upload:false,delete:false,directories:false};
  const target=`devices/${A}/live-files/photo-library?category=photos&album=DCIM%2F100APPLE`;
  assert.deepEqual(await fixture(()=>page).api.api(target),page);
  for (const albums of [[{...album,title:'Spoof'}],[album,album],[{...album,id:'DCIM/../escape'}],[]]) await assert.rejects(fixture(()=>({...page,albums})).api.api(target),errorStatus(502));
  await assert.rejects(fixture(()=>({...page,items:[{...item,path:'DCIM/200APPLE/a.png'}]})).api.api(target),errorStatus(502));
  const folders={...page,items:[],total:0};
  assert.deepEqual(await fixture(()=>folders).api.api(target.replace('DCIM%2F100APPLE','folders')),folders);
});

test('shared apps and documents preserve IDs, paths and read-only pagination',async()=>{
  const apps={state:'ready',items:[{id:'com.example.reader',name:'Reader'}]};
  const prefix=`devices/${A}/live-files/`;
  assert.deepEqual(await fixture(()=>apps).api.api(prefix+'apps?category=apps'),apps);
  const item={path:'folder/a.txt',name:'a.txt',kind:'file',size:10,modified:at(1)};
  const page={state:'ready',items:[item],total:1,next:'',revision:fingerprint,upload:false,delete:false,directories:false};
  const target=prefix+'list?category=apps&app=com.example.reader&path=folder';
  assert.deepEqual(await fixture(()=>page).api.api(target),page);
  const colonPage={...page,items:[{...item,path:'a:b.txt',name:'a:b.txt'}]};
  assert.deepEqual(await fixture(()=>colonPage).api.api(prefix+'list?category=apps&app=com.example.reader'),colonPage);
  const colonFolder={...page,items:[{...item,path:'a:b/a.txt'}]};
  assert.deepEqual(await fixture(()=>colonFolder).api.api(prefix+'list?category=apps&app=com.example.reader&path=a%3Ab'),colonFolder);
  for(const path of ['/absolute','a\\\\b','a/../b','a//b']) await assert.rejects(fixture(()=>page).api.api(prefix+'list?category=apps&app=com.example.reader&path='+encodeURIComponent(path)),errorStatus(400));
  for(const delta of [{upload:true},{delete:true},{directories:true},{revision:'bad'},{items:[{...item,path:'../a.txt'}]},{items:[{...item,path:'other/a.txt'}]},{items:[item,item],total:2}]) await assert.rejects(fixture(()=>({...page,...delta})).api.api(target),errorStatus(502));
  for(const bad of ['../escape','-option','com.example/app']) {
    const f=fixture(()=>apps);
    await assert.rejects(f.api.api(prefix+'list?category=apps&app='+encodeURIComponent(bad)),errorStatus(400));
    assert.equal(f.calls.length,0);
  }
  for(const method of ['POST','DELETE','PUT']) await assert.rejects(fixture().api.api(target,{method,body:{}}),errorStatus(501));
});

const invalidStateResponse = error => error instanceof APIError && error.status === 502 && error.code === 'invalid_response';
const liveLoading = (category, extra = {}) => ({state:'loading',udid:A,category,app:'',path:'',prepare:'a1',...extra});
const livePage = (extra = {}) => ({state:'ready',items:[],total:0,next:'',revision:fingerprint,upload:false,delete:false,directories:false,...extra});
const liveStateCases = [
  {name:'live apps',path:`devices/${A}/live-files/apps?category=apps`,limit:2 * 1024 ** 2,
    loading:liveLoading('apps'),ready:{state:'ready',items:[{id:'com.example.reader',name:'阅读器'}]}},
  {name:'live app directory',path:`devices/${A}/live-files/list?category=apps&app=com.example.reader&path=${encodeURIComponent('资料/a:b')}`,
    limit:1024 ** 2,loading:liveLoading('apps',{app:'com.example.reader',path:'资料/a:b'}),ready:livePage({items:[{path:'资料/a:b/a.txt',name:'a.txt',kind:'file',size:10,modified:at(1)}],total:1})},
  ...['photo-library','list'].map(route => ({name:'live photos '+route,path:`devices/${A}/live-files/${route}?category=photos`,limit:1024 ** 2,
    loading:liveLoading('photos'),ready:livePage({albums:[],items:[{path:'DCIM/100APPLE/照片.png',name:'照片.png',kind:'image',media:'photos',size:12,modified:at(1)}],total:1})}))
];
for (const spec of liveStateCases) {
  test(`${spec.name} accepts exact HTTP 202 selection without hidden polling and explicit ready 200`,async()=>{
    const controller=new AbortController(), f=fixture(()=>response(spec.loading,202));
    assert.deepEqual(await f.api.api(spec.path,{signal:controller.signal}),spec.loading);
    assert.equal(f.calls.length,1); assert.equal(f.calls[0].options.signal.aborted,false);
    assert.equal(f.calls[0].options.method,'GET'); assert.equal(f.calls[0].url.pathname+f.calls[0].url.search,'/api/'+spec.path);
    assert.deepEqual(await fixture(()=>spec.ready).api.api(spec.path),spec.ready);
  });
  test(`${spec.name} rejects loading source/selection mismatches, missing identity and mixed ready fields`,async()=>{
    for (const extra of [{udid:B},{udid:null},{category:spec.loading.category==='apps'?'photos':'apps'},
      {app:spec.loading.app?'com.other':'com.example.reader'},{path:spec.loading.path?'other':'DCIM/100APPLE'},
      {app:null},{path:null},...['items','total','next','revision','albums','upload','delete','directories','unknown'].map(key=>({[key]:null}))]) {
      await assert.rejects(fixture(()=>response({...spec.loading,...extra},202)).api.api(spec.path),invalidStateResponse,JSON.stringify(extra));
    }
    for (const key of Object.keys(spec.loading)) {
      const data={...spec.loading}; delete data[key];
      await assert.rejects(fixture(()=>response(data,202)).api.api(spec.path),invalidStateResponse,key);
    }
    await assert.rejects(fixture(()=>response({...spec.ready,...spec.loading},202)).api.api(spec.path),invalidStateResponse);
  });
}
for (const spec of liveStateCases) test(spec.name+' binds polling to the validated preparation token',async()=>{
  const path=spec.path+'&prepare=a1',f=fixture(()=>response(spec.loading,202));
  assert.deepEqual(await f.api.api(path),spec.loading);
  assert.equal(f.calls[0].url.searchParams.get('prepare'),'a1');
  assert.deepEqual(await fixture(()=>spec.ready).api.api(path),spec.ready);
  for(const token of [undefined,null,1,['a1'],'','G','a'.repeat(17),'../x'])
    await assert.rejects(fixture(()=>response({...spec.loading,prepare:token},202)).api.api(spec.path),invalidStateResponse);
  await assert.rejects(fixture(()=>response({...spec.loading,prepare:'a2'},202)).api.api(path),invalidStateResponse);
  const invalid=fixture();
  for(const token of ['','G','a'.repeat(17),'../x'])
    await assert.rejects(invalid.api.api(spec.path+'&prepare='+encodeURIComponent(token)),errorStatus(400));
  await assert.rejects(invalid.api.api(path+'&prepare=a2'),errorStatus(501));
  assert.equal(invalid.calls.length,0);
});
test('live loading keeps app root selection and photo refresh request-only without widening directory queries',async()=>{
  const appPath=`devices/${A}/live-files/list?category=apps&app=com.example.reader`;
  const loading=liveLoading('apps',{app:'com.example.reader'});
  for (const suffix of ['', '&path=', '&q=one&after=7&revision='+fingerprint]) {
    const f=fixture(()=>response(loading,202));
    assert.deepEqual(await f.api.api(appPath+suffix),loading); assert.equal(f.calls.length,1);
  }
  for (const route of ['photo-library','list']) {
    const path=`devices/${A}/live-files/${route}?category=photos&album=videos&q=one`;
    const f=fixture(()=>response(liveLoading('photos'),202));
    for (const suffix of ['&refresh=1','','&after=7&revision='+fingerprint]) assert.deepEqual(await f.api.api(path+suffix),liveLoading('photos'));
    assert.equal(f.calls.length,3); assert.equal(f.calls[0].url.searchParams.get('refresh'),'1');
    assert.equal(f.calls[1].url.searchParams.has('refresh'),false); assert.equal(f.calls[2].url.searchParams.has('refresh'),false);
    const before=f.calls.length;
    for (const suffix of ['&refresh=1&after=1&revision='+fingerprint,'&refresh=1&revision='+fingerprint,'&refresh=0','&refresh=1&refresh=1']) await assert.rejects(f.api.api(path+suffix),e=>[400,501].includes(e.status));
    assert.equal(f.calls.length,before);
  }
  const f=fixture();
  await assert.rejects(f.api.api(appPath+'&refresh=1'),errorStatus(501));
  await assert.rejects(f.api.api(`devices/${A}/live-files/apps?category=apps&refresh=1`),errorStatus(501));
  assert.equal(f.calls.length,0);
});
test('live ready retains 1024 app and 90 item bounds with long names under the 2 MiB app budget',async()=>{
  const apps=Array.from({length:1024},(_,i)=>({id:'com.example.app'+i,name:'中'.repeat(341)+'a'}));
  const appPath=liveStateCases[0].path, data={state:'ready',items:apps};
  assert.ok(new TextEncoder().encode(JSON.stringify(data)).length>1024 ** 2);
  assert.equal((await fixture(()=>data).api.api(appPath)).items.length,1024);
  for (const items of [[...apps,{id:'com.extra',name:'Extra'}],[{id:'com.one',name:'x'.repeat(1025)}],[apps[0],apps[0]],[{id:'../bad',name:'Bad'}],[{id:'com.one',name:'\u0000'}]]) {
    await assert.rejects(fixture(()=>({state:'ready',items})).api.api(appPath),invalidStateResponse);
  }
  for (const spec of liveStateCases.slice(1)) {
    const original=spec.ready.items[0];
    const items=Array.from({length:90},(_,i)=>({...original,name:i+'-'+original.name,path:original.path.slice(0,original.path.lastIndexOf('/')+1)+i+'-'+original.name}));
    const data={...spec.ready,items,total:90};
    assert.equal((await fixture(()=>data).api.api(spec.path)).items.length,90);
    for (const extra of [{items:[...items,original],total:91},{total:91},{next:'90'},{revision:'bad'},{upload:true},{delete:true},{directories:true}]) await assert.rejects(fixture(()=>({...data,...extra})).api.api(spec.path),invalidStateResponse);
  }
});

test('home preview permits only the fixed same-origin bounded PNG endpoint',async()=>{
  const prefix=`devices/${A}/live-files/home-preview`;
  const f=fixture(()=>new Response('png',{headers:{'content-type':'image/png'}}));
  assert.equal(await f.api.api(prefix,{accept:'image/png',binary:r=>r.text()}),'png');
  assert.equal(f.calls[0].options.headers.Accept,'image/png');
  assert.equal(await fixture(()=>new Response(null,{status:204})).api.api(prefix,{accept:'image/png',binary:r=>r.status}),204);
  for(const response of [new Response('html',{headers:{'content-type':'text/html'}}),new Response('x',{headers:{'content-type':'image/png','content-length':String(300*1024+1)}})]) await assert.rejects(fixture(()=>response).api.api(prefix,{accept:'image/png',binary:r=>r.text()}),errorStatus(502));
  for(const options of [{accept:'image/png'},{accept:'image/png',binary:r=>r.text(),method:'POST'},{accept:'image/png',binary:r=>r.text(),body:{}}]) await assert.rejects(fixture().api.api(prefix,options),errorStatus(501));
  await assert.rejects(fixture().api.api(prefix+'?app=private',{accept:'image/png',binary:r=>r.text()}),errorStatus(501));
  await assert.rejects(fixture(()=>response({code:'account_identity_changed'},403)).api.api(prefix,{accept:'image/png',binary:r=>r.text()}),e=>e.status===403&&e.code==='account_identity_changed');
});

test('native HEIC media stays bounded and is returned for local decoder only',async()=>{
  const value=nativeCurrentFileURL(A,fingerprint,'1'.repeat(40),true),origin='https://native.test';
  for(const type of ['image/heic','image/heif']){
    const blob=await readNativeHistoryMedia(value,{origin,fetch:async()=>new Response('heic bytes',{headers:{'content-type':type}})});
    assert.equal(blob.type,type);assert.equal(await blob.text(),'heic bytes');
    await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>new Response('small',{headers:{'content-type':type,'content-length':String(32*1024**2+1)}})}),errorStatus(502));
  }
});

test('native current deletion requires explicit name and backend completion, not acceptance',async()=>{
  const backup={deviceId:A,deviceName:'Synthetic phone',canDelete:true,native:{source:{kind:'current'}}};
  let writes=0;const context={isCurrent:()=>true,mutate:async()=>{writes++;return {message_code:'api.backup_deleted'};}};
  for(const name of ['', 'wrong',null])await assert.rejects(deleteNativeCurrentBackup(backup,name,context));
  for(const change of [{canDelete:false},{native:{source:{kind:'point'}}}])await assert.rejects(deleteNativeCurrentBackup({...backup,...change},backup.deviceName,context));
  assert.equal(await deleteNativeCurrentBackup(backup,backup.deviceName,{...context,isCurrent:()=>false}),null);
  assert.equal(writes,0);
  for(const status of [404,409,500]){
    const f=fixture(({url})=>url.pathname.includes('delete-backup')?response({error:'failed'},status):undefined);await f.api.openSession();
    await assert.rejects(deleteNativeCurrentBackup(backup,backup.deviceName,{...context,mutate:f.api.mutate}),errorStatus(status));
    assert.equal(f.calls.filter(c=>c.options.method==='POST').length,1);
  }
  for(const reply of [{message:'accepted'}, {ok:true}, {message_code:'api.backup_deleted'}]){
    const f=fixture(({url})=>url.pathname.includes('delete-backup')?reply:undefined);await f.api.openSession();
    const pending=deleteNativeCurrentBackup(backup,' Synthetic phone ',{...context,mutate:f.api.mutate});
    if(reply.message_code)await pending;else await assert.rejects(pending,errorStatus(502));
    assert.deepEqual(f.calls.at(-1).body,{confirm_name:' Synthetic phone '});assert.equal(f.calls.at(-1).options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
  }
});

test('current deletion dialog cancel and wrong name never send; valid name sends once',async()=>{
  const source=await readFile(new URL('../webui/js/native-operations.js',import.meta.url),'utf8');
  function harness(){
    const nodes=new Map();let onClose,errors=[],closed=0;
    const node=key=>{if(!nodes.has(key))nodes.set(key,{value:'',dataset:{},disabled:false,events:{},addEventListener(type,fn){this.events[type]=fn;},querySelector:s=>node(key+' '+s)});return nodes.get(key);};
    const ctx={Map,Error,nativeOperation,dialogVersion:()=>0,toast:()=>{},esc:v=>String(v),t:v=>v,ht:v=>v,$:node,dialogError:()=>'',showDialogError:e=>errors.push(e),
      closeDialog(){closed++;onClose?.();onClose=null;},dialog(_html,options){onClose=options.onClose;},setTimeout,clearTimeout};
    vm.createContext(ctx);vm.runInContext(source.replace(/^import .*;\r?$/mg,'').replace(/^export /mg,''),ctx);
    return {ctx,node,errors,cancel:()=>ctx.closeDialog(),closed:()=>closed};
  }
  const backup={deviceId:A,deviceName:'Synthetic phone',canDelete:true,native:{source:{kind:'current'}}};
  for(const choice of ['cancel','wrong','correct']){
    const h=harness();let requests=0,changed=0;
    h.ctx.showNativeCurrentDelete(backup,{isCurrent:()=>true,mutate:async()=>{requests++;return {message_code:'api.backup_deleted'};},onChanged:()=>{changed++;}});
    if(choice==='cancel')h.cancel();
    h.node('#native-delete-name').value=choice==='wrong'?'wrong':'Synthetic phone';
    await h.node('#native-delete-form').events.submit({preventDefault(){}});
    assert.equal(requests,choice==='correct'?1:0);assert.equal(changed,choice==='correct'?1:0);
  }
});

test('operation status dialog shows actual terminals and unknown reads, never acceptance as success',async()=>{
  const source=await readFile(new URL('../webui/js/native-operations.js',import.meta.url),'utf8');
  for(const state of ['running','succeeded','failed','404','409','500']){
    const nodes=new Map();let changed=0,reads=0,nextPoll=null,onClose;
    const node=key=>{if(!nodes.has(key))nodes.set(key,{dataset:{},events:{},addEventListener(type,fn){this.events[type]=fn;}});return nodes.get(key);};
    const ctx={Map,Error,nativeOperation,dialogVersion:()=>0,toast:()=>{},esc:v=>String(v),t:v=>v,ht:v=>v,$:node,dialogError:()=>'',showDialogError:e=>{node('#dialog-error').textContent=e.message;},
      closeDialog(){onClose?.();onClose=null;},dialog(_html,options){onClose=options.onClose;},setTimeout:fn=>{nextPoll=fn;return 1;},clearTimeout:()=>{nextPoll=null;}};
    vm.createContext(ctx);vm.runInContext(source.replace(/^import .*;\r?$/mg,'').replace(/^export /mg,''),ctx);
    ctx.showNativeOperationStatus(operation(),{isCurrent:()=>true,onChanged:()=>{changed++;},api:async()=>{
      reads++;if(/^\d+$/.test(state))throw Object.assign(new Error('synthetic read failure'),{status:Number(state)});
      return operation({state,...(state==='running'?{}:{completed_at:at(2)}),...(state==='failed'?{error_code:'operation_failed'}:{})});
    }});
    await new Promise(setImmediate);
    assert.equal(reads,1);assert.equal(changed,['succeeded','failed'].includes(state)?1:0);
    const text=node('#native-operation-state').textContent;
    if(state==='succeeded')assert.match(text,/已完成/);
    else {assert.doesNotMatch(text,/已完成/);assert.match(text,state==='failed'?/失败/:state==='404'?/结果未知/:state==='running'?/尚未确认完成/:/尚未确认/);}
    assert.equal(typeof nextPoll==='function',state==='running');ctx.closeDialog();assert.equal(nextPoll,null);
  }
});

test('restore setting is boolean, opt-in only, and never changes history policy',async()=>{
  let enabled=false;
  const f=fixture(({url,body})=>{
    if(url.pathname.includes('webui-config'))return config({restore_enabled:enabled});
    if(url.pathname.includes('save-config')){assert.deepEqual(body,{restore_enabled:true});enabled=body.restore_enabled;return {};}
  });
  assert.equal((await f.api.api(`devices/${A}/settings`)).restoreEnabled,false);
  await f.api.openSession();
  assert.equal((await f.api.mutate(`devices/${A}/settings`,{restoreEnabled:true},'PUT')).restoreEnabled,true);
  for(const value of [1,'true',null])await assert.rejects(f.api.mutate(`devices/${A}/settings`,{restoreEnabled:value},'PUT'),errorStatus(400));
  assert.equal(f.calls.filter(c=>c.options.method==='POST').length,1);
});

test('native unpack retains its contract while the duplicate restore-current submission is rejected',async()=>{
  const f=fixture(({url})=>url.pathname.includes('backup-unback')?response(operation(),202):undefined);
  await assert.rejects(f.api.mutate(`devices/${A}/unpack`,{}),errorStatus(403));assert.equal(f.calls.length,0);
  await f.api.openSession();
  assert.equal((await f.api.mutate(`devices/${A}/unpack`,{})).state,'running');
  await assert.rejects(f.api.mutate(`devices/${A}/restore-current`,{}),errorStatus(501));
  assert.equal(f.calls.filter(c=>c.options.method==='POST').length,1);
});

test('operation reads validate IDs, terminal timestamps, failures, unknown restart and safe fields',async()=>{
  for(const state of ['running','succeeded','failed']){
    const raw=operation({state,...(state==='running'?{}:{completed_at:at(2)}),...(state==='failed'?{error_code:'operation_failed'}:{}),password:'must not propagate',address:'must not propagate'});
    const f=fixture(()=>raw);const op=await readNativeOperation(operation(),f.api.api);
    assert.equal(op.state,state);assert.equal(op.password,undefined);assert.equal(op.address,undefined);
    assert.equal(f.calls[0].url.pathname,`/api/native-operation/${raw.operation_id}`);assert.equal(f.calls[0].url.searchParams.get('udid'),A);
    if(state==='running')assert.match(nativeOperationMessage(op),/尚未确认完成/);
    if(state==='failed')assert.match(nativeOperationMessage(op),/失败/);
  }
  for(const raw of [{},operation({operation_id:'fake'}),operation({udid:B}),operation({kind:'restore'}),operation({state:'succeeded'}),operation({state:'failed',completed_at:at(2)}),operation({state:'running',completed_at:at(2)})])await assert.rejects(readNativeOperation(operation(),fixture(()=>raw).api.api),error=>error.status===502);
  for(const status of [404,409,500])await assert.rejects(readNativeOperation(operation(),fixture(()=>response({error:'unknown'},status)).api.api),errorStatus(status));
  for(const reply of [{message:'submitted'},{}]){
    const f=fixture(({url})=>url.pathname.includes('backup-unback')?reply:undefined);await f.api.openSession();
    await assert.rejects(f.api.mutate(`devices/${A}/unpack`,{}),errorStatus(502));
  }
});

async function encryptionFixture(read=async()=>({encrypted:false})){
  const source=await readFile(new URL('../webui/js/encryption-view.js',import.meta.url),'utf8');
  const f={source,identity:1,device:{id:A,name:'Synthetic phone',connected:true,connection:'usb',paired:true,usbEncryptionReady:true,encrypted:null},reads:[],writes:[],views:[],errors:[]};
  const nodes=new Map();let onClose;
  const node=key=>{if(!nodes.has(key))nodes.set(key,{value:'',dataset:{},events:{},addEventListener(type,fn){this.events[type]=fn;},setAttribute(){}});return nodes.get(key);};
  const select=key=>{
    if(key==='#tk-dialog .tk-encryption-dialog')return f.html?node(key):null;
    if(['#encryption-form','#encryption-availability'].includes(key)&&!f.html?.includes(`id="${key.slice(1)}"`))return null;
    if(key==='[data-action="encryption-confirm"]'&&!f.html?.includes('data-action="encryption-confirm"'))return null;
    return node(key);
  };
  const ctx={t:v=>v,ht:v=>v,esc:v=>String(v),icon:()=>'',dialogError:()=>'',active:()=>false,$:select,isIdentityError:e=>e?.status===401,
    $$:selector=>selector==='#encryption-form input'?['#encryption-new','#encryption-confirm-password'].map(node):[],
    dialog(html,options){f.html=html;f.views.push(html);onClose=options.onClose;node('#tk-overlay').dataset.dismissible=String(options.dismissible);},
    closeDialog(){f.html='';onClose?.();},showDialogError:e=>f.errors.push(e),
    mutate:async(path,body)=>{f.writes.push({path,...body});return operation({kind:'encryption'});},
    api:async path=>{f.reads.push(path);return path==='devices'?{items:[f.device]}:read(path);}};
  vm.createContext(ctx);vm.runInContext(source.replace(/^import .*;\r?$/mg,'').replace(/^export /mg,''),ctx);
  f.ui=ctx.createEncryptionUI({getDevice:()=>f.device,getIdentity:()=>f.identity,onTask:async result=>{f.received=result;},run:fn=>f.reading=fn()});
  return Object.assign(f,{node,close:ctx.closeDialog});
}

test('encryption form accepts native operation ID without a separate task ID and clears secret fields',async()=>{
  const f=await encryptionFixture();f.ui.open();await f.reading;
  f.node('#encryption-new').value=' synthetic secret ';f.node('#encryption-confirm-password').value=' synthetic secret ';
  await f.ui.handle('encryption-confirm');
  assert.equal(f.writes[0].path,`devices/${A}/encryption`);assert.equal(f.writes[0].newPassword,' synthetic secret ');
  assert.equal(f.received.operation_id,operation().operation_id);assert.equal(f.received.id,undefined);assert.equal(f.received.state,'running');
  assert.equal(f.node('#encryption-new').value,'');assert.equal(f.node('#encryption-confirm-password').value,'');
  assert.doesNotMatch(f.source,/应用不会长期保存/);assert.match(f.source,/secretStore 加密保存版本化凭据/);
});

for(const encrypted of [true,false,null])test('classic encryption dialog explicitly reads selected phone: '+encrypted,async()=>{
  const f=await encryptionFixture(async path=>{assert.equal(path,`devices/${A}/encryption-status`);return {encrypted};});
  f.device.encrypted=!encrypted; // stale list evidence must not be used
  f.ui.open();await f.reading;
  assert.deepEqual(f.reads,['devices',`devices/${A}/encryption-status`]);
  assert.match(f.html,new RegExp(`data-state="${encrypted===true?'enabled':encrypted===false?'disabled':'unknown'}"`));
  f.device={...f.device,encrypted:null};f.ui.updateAvailability();
  assert.match(f.html,new RegExp(`data-state="${encrypted===true?'enabled':encrypted===false?'disabled':'unknown'}"`));
  assert.equal(f.writes.length,0);
});

for(const change of ['close','identity','ownership','disconnect','reconnect'])test('classic encryption read ignores late reply after '+change,async()=>{
  let resolve;const waiting=new Promise(yes=>resolve=yes),f=await encryptionFixture(()=>waiting);
  f.ui.open();await new Promise(yes=>setImmediate(yes));
  assert.equal(f.node('#tk-overlay').dataset.dismissible,'true');
  if(change==='close')f.close();
  else if(change==='identity')f.identity++;
  else if(change==='ownership')f.device={...f.device,ownershipVersion:1};
  else {f.device={...f.device,connected:false,connection:'offline',usbEncryptionReady:false};f.ui.updateAvailability();if(change==='reconnect'){f.device={...f.device,connected:true,connection:'usb',usbEncryptionReady:true};f.ui.updateAvailability();}}
  resolve({encrypted:true});await f.reading;
  assert.doesNotMatch(f.html,/data-state="enabled"/);assert.equal(f.writes.length,0);
  if(change==='close')assert.equal(f.views.length,1,'late read must not reopen the dialog');
});

test('classic encryption failure remains unknown and a later explicit retry recovers',async()=>{
  let fail=true;const f=await encryptionFixture(async()=>{if(fail)throw new Error('synthetic encryption unavailable');return {encrypted:true};});
  f.ui.open();await f.reading;assert.match(f.html,/data-state="unknown"/);assert.equal(f.errors.length,1);
  fail=false;await f.ui.handle('encryption-refresh');assert.match(f.html,/data-state="enabled"/);assert.equal(f.writes.length,0);
});

test('current source canDelete is granted only by explicit backend contract',async()=>{
  for(const permission of [undefined,false,'true',true]){
    const f=fixture(({url})=>url.pathname==='/api/status'?status([dev()]):url.pathname.includes('backup-history')?{points:[],total:0,next_offset:0,current_source:{kind:'current',available:true,can_delete:permission}}:undefined);
    assert.equal((await f.api.api('backups')).items[0].canDelete,permission===true);
  }
});

test('current files need only a device, share paging and build fixed same-origin media URLs without history metadata', async () => {
  for (const category of fileTypes) {
    const entryCategory = category === 'all' ? 'photos' : category, q = '照片 & one\r\n.jpg';
    const entry = {...historyFiles().entries[0],category:entryCategory,relative_path:'Folder/<original>.MOV',download_url:'https://evil.test/x',preview_url:'/api/other'};
    const f = fixture(() => currentFiles({category,q,offset:1,next_offset:0,entries:[entry],categories:fileTypes.map(id=>({id,count:id === 'all' || id === entryCategory ? 2 : 0}))}));
    const page = await f.api.api(currentFilesPath + '?' + new URLSearchParams({category,q,offset:'1',revision:fingerprint}));
    assert.equal(f.calls.length,1); assert.equal(f.calls[0].url.pathname,'/api/backup-current/files');
    assert.deepEqual(Object.fromEntries(f.calls[0].url.searchParams),{udid:A,category,q,offset:'1',revision:fingerprint});
    assert.equal(page.point_id,''); assert.equal(page.store_id,''); assert.equal(page.udid,A); assert.equal(page.next_offset,0);
    assert.equal(page.entries[0].relative_path,entry.relative_path);
    assert.equal(page.entries[0].download_url,nativeCurrentFileURL(A,fingerprint,entry.file_id));
    assert.equal(page.entries[0].preview_url,category === 'videos' ? nativeCurrentFileURL(A,fingerprint,entry.file_id,true) : null);
  }
  const defaults = fixture(() => currentFiles());
  assert.equal((await defaults.api.api(currentFilesPath)).next_offset,1);
  assert.deepEqual(Object.fromEntries(defaults.calls[0].url.searchParams),{udid:A,category:'all',q:'',offset:'0'});
  for (const offset of [0,10]) {
    const f = fixture(() => currentFiles({offset,total:0,next_offset:0,entries:[],categories:fileTypes.map(id=>({id,count:0}))}));
    assert.equal((await f.api.api(currentFilesPath + '?offset=' + offset)).entries.length,0);
  }
});

test('current files reject nonempty, absent or unknown source identities and preserve revision and backend errors', async () => {
  for (const extra of [{point_id:P},{store_id:P},{point_id:null},{point_id:undefined},{store_id:null},{store_id:undefined},{udid:B},{udid:''},{udid:undefined}]) {
    await assert.rejects(fixture(() => currentFiles(extra)).api.api(currentFilesPath),errorStatus(502));
  }
  await assert.rejects(fixture(() => currentFiles({revision:'f'.repeat(64)})).api.api(currentFilesPath + '?revision=' + fingerprint),e=>e.status === 409 && e.code === 'current_changed');
  for (const [status,code] of [[401,''],[403,'account_identity_changed'],[403,'permission_denied'],[409,'api.busy'],[409,'api.backup_index_encrypted'],[409,'api.history_conflict'],[404,'api.not_found'],[503,'api.history_unavailable']]) {
    await assert.rejects(fixture(() => response({error:'real server error',error_code:code},status)).api.api(currentFilesPath),e=>e.status === status && e.code === code && e.message === 'real server error');
  }
  const f = fixture();
  for (const source of ['unknown','backup-current','live-files','current','history-point']) await assert.rejects(f.api.api(`devices/${A}/${source}/files`),errorStatus(501));
  for (const action of ['', '/file','/pin','/pin-preview','/check','/exports']) await assert.rejects(f.api.api(`devices/${A}/current-backup${action}`),errorStatus(501));
  for (const id of ['', 'bad!']) await assert.rejects(f.api.api(`devices/${id}/current-backup/files`),e=>[400,501].includes(e.status));
  assert.equal(f.calls.length,0);
});

test('current media allows only the fixed endpoint, canonical identifiers and same origin before fetching', async () => {
  const origin = 'https://native.test', good = nativeCurrentFileURL(A,fingerprint,'1'.repeat(40),true); let fetched = 0;
  assert.equal(validateNativeHistoryMediaURL(good,origin),origin + good);
  assert.equal(validateNativeHistoryMediaURL(origin + good,origin),origin + good);
  const bad = [good.replace('/file?', '/files?'),good.replace('/file?', '/file/extra?'),good.replace('backup-current','backup-any'),good.replace('backup-current','backup-current/x/..'),good.replace('/api/','/api/%2e/'),good.replace('/api/','/api/x/../'),good.replace('/api/','/api\\\\'),good.replace(fingerprint,'E'.repeat(64)),good.replace(A,''),good.replace('file_id='+'1'.repeat(40),'file_id=bad'),good.replace('&inline=1',''),good.replace('inline=1','inline=0'),good+'&udid='+A,good+'&path=../x',good+'&point_id='+P,good+'#x','//evil.test'+good,'https://evil.test'+good,'https://user:pass@native.test'+good,'//native.test'+good];
  for (const value of bad) await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>{fetched++;}}),errorStatus(400),value);
  for (const [udid,revision,file] of [['',fingerprint,'1'.repeat(40)],[A,7,'1'.repeat(40)],[A,fingerprint,'1'.repeat(39)]]) assert.throws(()=>nativeCurrentFileURL(udid,revision,file),errorStatus(400));
  assert.equal(fetched,0);
  const blob = await readNativeHistoryMedia(good,{origin,fetch:async(url,options)=>{
    assert.equal(url,origin+good); assert.equal(options.mode,'same-origin'); assert.equal(options.credentials,'same-origin'); assert.equal(options.redirect,'error'); assert.equal(options.cache,'no-store');
    return new Response('image',{headers:{'content-type':'image/png'}});
  }});
  assert.equal(blob.type,'image/png'); assert.equal(blob.size,5);
  assert.equal(await readNativeHistoryMedia(good,{origin,video:true,fetch:async(_url,options)=>{assert.equal(options.headers.Range,'bytes=0-0');return new Response('x',{status:206,headers:{'content-type':'video/mp4'}});}}),origin+good);
  await assert.rejects(readNativeHistoryMedia(good,{origin,fetch:async()=>new Response('<html>',{headers:{'content-type':'text/html'}})}),errorStatus(415));
});

test('point file listing maps only the selected point and builds validated same-origin attachment URLs', async () => {
  for (const category of fileTypes) {
    const entryCategory = category === 'all' ? 'photos' : category, q = '相片 <tag> & name';
    const data = historyFiles({category,q,offset:3,total:5,next_offset:4,
      categories:fileTypes.map(id => ({id,count:id === 'all' || id === entryCategory ? 5 : 0})),
      entries:[{file_id:'2'.repeat(40),domain:'<domain>',relative_path:'Folder/<img onerror=bad>.jpg',flags:1,category:entryCategory,download_url:'https://evil.test/escape'}]});
    const f = fixture(() => data);
    const page = await f.api.api(historyPointPath() + '/files?' + new URLSearchParams({category,q,offset:'3',revision:fingerprint}));
    assert.equal(f.calls.length,1); const call = f.calls[0];
    assert.equal(call.url.pathname,`/api/backup-point/${P}/files`); assert.equal(call.options.method,'GET'); assert.equal(call.options.body,undefined);
    assert.deepEqual(Object.fromEntries(call.url.searchParams),{udid:A,category,q,offset:'3',revision:fingerprint});
    assert.equal(page.store_id,data.store_id); assert.equal(page.point_id,P); assert.equal(page.udid,A);
    const download = new URL(page.entries[0].download_url,'https://native.test');
    assert.equal(download.origin,'https://native.test'); assert.equal(download.pathname,`/api/backup-point/${P}/file`);
    assert.deepEqual(Object.fromEntries(download.searchParams),{udid:A,file_id:'2'.repeat(40),revision:fingerprint});
    assert.equal(download.hash,''); assert.equal(download.searchParams.has('path'),false);
    assert.equal(page.entries[0].relative_path,data.entries[0].relative_path);
  }
  assert.ok(unsupportedOperations.includes('backup-content-categories'));
  assert.ok(unsupportedOperations.includes('backup-file-download'));
});

for (const source of ['point','current']) test(`${source} previews allow only selected validated media, never server URLs or unsupported browser formats`, async () => {
  for (const [extension,category,kind] of [['JPG','photos','image'],['jpeg','photos','image'],['png','photos','image'],['gif','photos','image'],['webp','photos','image'],['MP4','videos','video'],['MOV','videos','video'],['heic','photos','image'],['heif','photos','image'],['tiff','photos',''],['svg','photos',''],['m4v','videos',''],['jpg','documents','']]) {
    const entry={...historyFiles().entries[0],relative_path:'Media/a.'+extension,category,preview_url:'https://evil.test/file',download_url:'https://evil.test/file'};
    const files=source === 'point' ? historyFiles : currentFiles;
    const f=fixture(()=>files({entries:[entry],categories:fileTypes.map(id=>({id,count:id==='all'||id===category?2:0}))}));
    const result=(await f.api.api(source === 'point' ? historyPointPath()+'/files' : currentFilesPath)).entries[0];
    assert.equal(nativeHistoryMediaKind(result),kind);
    const attachment=source === 'point' ? nativeHistoryFileURL(P,A,fingerprint,entry.file_id) : nativeCurrentFileURL(A,fingerprint,entry.file_id);
    assert.equal(result.download_url,attachment);
    assert.equal(new URL(result.download_url,'https://native.test').searchParams.has('inline'),false);
    assert.equal(result.preview_url,kind?attachment+'&inline=1':null);
    if (kind) assert.equal(validateNativeHistoryMediaURL(result.preview_url,'https://native.test'),'https://native.test'+result.preview_url);
  }
});

test('history media validator pins origin, endpoint and all query identifiers before any transfer', async () => {
  const good=nativeHistoryFileURL(P,A,fingerprint,'1'.repeat(40),true), origin='https://native.test'; let fetched=0;
  const bad=[good.replace(fingerprint,'e'.repeat(63)),good.replace(fingerprint,'E'.repeat(64)),good.replace(A,'../x'),good.replace('file_id='+ '1'.repeat(40),'file_id=x'),good.replace(P,'g'.repeat(32)),good.replace('inline=1','inline=0'),good.replace('&inline=1',''),good+'&path=etc',good+'&revision='+fingerprint,good+'#x','https://evil.test'+good,'//evil.test'+good,'https://user:pass@native.test'+good,good.replace('/backup-point/','/backups/'),good.replace('/file?','/files?'),good.replace('/api/','/api/x/../'),good.replace('/api/','/api/%2e/'),good.replace('/api/','/api\\\\')];
  for (const value of bad) await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>{fetched++;}}),e=>e.status===400,value);
  for (const [point,id,revision,file] of [[P,A,7,'1'.repeat(40)],[P,A,fingerprint,'1'.repeat(39)],[P,'',fingerprint,'1'.repeat(40)]]) assert.throws(()=>nativeHistoryFileURL(point,id,revision,file,true),errorStatus(400));
  assert.equal(fetched,0);
});

for (const source of ['point','current']) test(`${source} media reads bound images, probe video Range and preserve identity/revision errors without retries`, async () => {
  const value=source === 'point' ? nativeHistoryFileURL(P,A,fingerprint,'1'.repeat(40),true) : nativeCurrentFileURL(A,fingerprint,'1'.repeat(40),true), origin='https://native.test', controller=new AbortController();
  let calls=0;
  const fetch=async(url,options)=>{
    calls++; assert.equal(url,origin+value); assert.equal(options.signal,controller.signal);
    for (const [key,expected] of Object.entries({mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store'})) assert.equal(options[key],expected);
    return new Response(new Uint8Array([1,2,3]),{headers:{'content-type':'image/jpeg'}});
  };
  const blob=await readNativeHistoryMedia(value,{origin,signal:controller.signal,fetch}); assert.equal(blob.type,'image/jpeg'); assert.equal(blob.size,3); assert.equal(calls,1); assert.equal(blob.nativeThumbnail,undefined);
  const requests=[],reply=(headers,status=200)=>async(url,options)=>{requests.push({url,options});return new Response(new Uint8Array([1,2]),{status,headers});};
  const small=await readNativeHistoryMedia(value,{origin,thumbnail:true,fetch:reply({'content-type':'image/jpeg','x-iphonebackup-thumbnail':'1'})});
  assert.equal(requests[0].url,origin+value+'&thumb=1'); assert.equal(requests[0].options.cache,'no-cache'); assert.equal(requests[0].options.credentials,'same-origin'); assert.equal(requests[0].options.redirect,'error'); assert.equal(requests[0].options.headers.Range,undefined);
  assert.equal(small.type,'image/jpeg'); assert.equal(small.nativeThumbnail,true);
  assert.equal((await readNativeHistoryMedia(value,{origin,thumbnail:true,fetch:reply({'content-type':'image/heic','x-iphonebackup-thumbnail':'1'})})).nativeThumbnail,true);
  assert.equal((await readNativeHistoryMedia(value,{origin,thumbnail:true,fetch:reply({'content-type':'image/webp'})})).nativeThumbnail,undefined);
  assert.equal((await readNativeHistoryMedia(value,{origin,fetch:reply({'content-type':'image/jpeg','x-iphonebackup-thumbnail':'1'})})).nativeThumbnail,undefined); assert.equal(requests.at(-1).url,origin+value); assert.equal(requests.at(-1).options.cache,'no-store');
  assert.equal(await readNativeHistoryMedia(value,{origin,video:true,thumbnail:true,fetch:reply({'content-type':'video/mp4'},206)}),origin+value); assert.equal(requests.at(-1).url,origin+value); assert.equal(requests.at(-1).options.cache,'no-store'); assert.equal(requests.at(-1).options.headers.Range,'bytes=0-0');
  await assert.rejects(readNativeHistoryMedia(value+'&thumb=1',{origin,thumbnail:true,fetch:reply({'content-type':'image/jpeg'})}),errorStatus(400)); assert.equal(requests.length,5);
  let cancelled=false;
  const stream=new ReadableStream({start(c){c.enqueue(new Uint8Array([1]));},cancel(){cancelled=true;}});
  assert.equal(await readNativeHistoryMedia(value,{origin,video:true,fetch:async(_url,options)=>{assert.equal(options.headers.Range,'bytes=0-0');return new Response(stream,{status:206,headers:{'content-type':'video/quicktime'}});}}),origin+value);
  assert.equal(cancelled,true,'probe body is cancelled, never buffered as a whole video');
  for (const type of ['text/html','image/tiff','image/svg+xml','application/octet-stream']) await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>new Response('x',{headers:{'content-type':type}})}),errorStatus(415));
  await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>new Response('x',{headers:{'content-type':'image/png','content-length':String(32*1024**2+1)}})}),errorStatus(502));
  for (const status of [401,403,409,503]) {
    let count=0;
    await assert.rejects(readNativeHistoryMedia(value,{origin,fetch:async()=>{count++;return response({error_code:'point_files_changed'},status);}}),e=>e.status===status&&e.code==='point_files_changed');
    assert.equal(count,1);
  }
  controller.abort(); await assert.rejects(readNativeHistoryMedia(value,{origin,signal:controller.signal,fetch}),e=>e.name==='AbortError'); assert.equal(calls,1);
});

for (const source of ['point','current']) test(`${source} files validate input before fetching and do not widen other action queries`, async () => {
  const f = fixture(), path = source === 'point' ? historyPointPath() : `devices/${A}/current-backup`;
  for (const query of ['category=messages','category=','category=all&category=photos','q=x&q=y','offset=-1','offset=1.5','offset=01','offset=','offset=9007199254740992','revision=','revision=' + 'E'.repeat(64),'revision=' + 'e'.repeat(63),'q=%00','q=' + 'x'.repeat(1025),'q=' + '中'.repeat(342),'file_id=' + A,'udid=' + B,'store_id=' + P,'path=../x','limit=100','revision=' + fingerprint + '&revision=' + fingerprint]) {
    await assert.rejects(f.api.api(path + '/files?' + query),e => [400,501].includes(e.status),query);
  }
  for (const method of ['POST','PUT','DELETE','PATCH']) await assert.rejects(f.api.api(path + '/files',{method}),errorStatus(501));
  await assert.rejects(f.api.api(path + '/files',{body:{}}),errorStatus(400));
  for (const suffix of ['', '/pin','/pin-preview','/check','/exports']) await assert.rejects(f.api.api(path + suffix + '?category=all'),errorStatus(501));
  await assert.rejects(f.api.api(path + '/file?file_id=' + A + '&revision=' + fingerprint),errorStatus(501));
  await assert.rejects(f.api.api(`devices/${A}/history-points/${'z'.repeat(32)}/files`),errorStatus(400));
  assert.equal(f.calls.length,0);
});

test('point files preserve manifest CRLF filename bytes in both display and search without using them as download paths', async () => {
  const name = 'Folder/带逗号,引号"和换行\r\n文件.jpg';
  const data = historyFiles({q:name,entries:[{...historyFiles().entries[0],relative_path:name}]});
  const f = fixture(() => data);
  const result = await f.api.api(historyPointPath() + '/files?' + new URLSearchParams({q:name}));
  assert.equal(result.entries[0].relative_path,name); assert.equal(result.q,name);
  const download = new URL(result.entries[0].download_url,'https://native.test');
  assert.equal(download.searchParams.has('path'),false); assert.equal(download.searchParams.get('file_id'),'1'.repeat(40));
});

test('point files defaults, byte-budget pagination, empty and beyond-end pages follow the contract', async () => {
  const f = fixture(() => historyFiles());
  const page = await f.api.api(historyPointPath() + '/files');
  assert.equal(page.next_offset,1); assert.equal(page.entries.length,1);
  assert.deepEqual(Object.fromEntries(f.calls[0].url.searchParams),{udid:A,category:'all',q:'',offset:'0'});
  for (const offset of [0,10]) {
    const data = historyFiles({offset,total:0,next_offset:0,entries:[],categories:fileTypes.map(id => ({id,count:0}))});
    const empty = fixture(() => data);
    assert.equal((await empty.api.api(historyPointPath() + '/files?offset=' + offset)).entries.length,0);
  }
  const next = fixture(() => historyFiles({offset:1,next_offset:0,entries:[{...historyFiles().entries[0],file_id:'3'.repeat(40)}]}));
  assert.equal((await next.api.api(historyPointPath() + '/files?offset=1&revision=' + fingerprint)).next_offset,0);
  const full = historyFiles({total:100,next_offset:0,categories:fileTypes.map(id => ({id,count:['all','photos'].includes(id) ? 100 : 0})),
    entries:Array.from({length:100},(_,i)=>({...historyFiles().entries[0],file_id:i.toString(16).padStart(40,'0')}))});
  assert.equal((await fixture(() => full).api.api(historyPointPath() + '/files')).entries.length,100);
  const undercount = fixture(() => historyFiles({total:1,next_offset:0}));
  await assert.rejects(undercount.api.api(historyPointPath() + '/files'),errorStatus(502));
});

for (const source of ['point','current']) test(`${source} files reject malformed identities, fingerprints, counts, cursors, categories and entries`, async () => {
  const files = source === 'point' ? historyFiles : currentFiles, path = source === 'point' ? historyPointPath() + '/files' : currentFilesPath;
  const mutations = [
    p => {p.point_id='f'.repeat(32);}, p => {p.udid=B;}, p => {p.store_id='../outside';}, p => {p.store_id=null;},
    p => {p.revision='E'.repeat(64);}, p => {p.revision='e'.repeat(63);}, p => {p.category='photos';}, p => {p.q='other';},
    p => {p.offset=1;}, p => {p.total=-1;}, p => {p.total=3;}, p => {p.total=1.2;}, p => {p.total=Number.MAX_SAFE_INTEGER + 1;},
    p => {p.next_offset=0;}, p => {p.next_offset=2;}, p => {p.next_offset='1';}, p => {p.entries=[];},
    p => {p.categories.pop();}, p => {p.categories[1].id='all';}, p => {p.categories[1].count=-1;},
    p => {p.categories[1].count=1;}, p => {p.categories[1].id='sms';}, p => {p.categories[0].count='2';},
    p => {p.entries=null;}, p => {p.entries=[null];}, p => {p.entries[0].file_id='A'.repeat(40);},
    p => {p.entries[0].file_id='1'.repeat(39);}, p => {p.entries[0].flags=2;}, p => {p.entries[0].flags='1';},
    p => {p.entries[0].category='all';}, p => {p.entries[0].category='messages';}, p => {p.entries[0].category='videos';},
    p => {p.entries[0].domain='../../outside';}, p => {p.entries[0].domain='';}, p => {p.entries[0].domain=2;},
    ...['../outside','/absolute','C:/outside','a/../b','a/./b','a//b','a\\b','a\u0000b',''].map(path => p => {p.entries[0].relative_path=path;}),
    p => {p.entries.push({...p.entries[0]});p.next_offset=0;},
    p => {p.entries=Array.from({length:101},(_,i)=>({...p.entries[0],file_id:i.toString(16).padStart(40,'0')}));p.total=101;p.next_offset=0;p.categories[0].count=p.categories[1].count=101;}
  ];
  for (const mutate of mutations) {
    const data = files(); mutate(data); const f = fixture(() => data);
    await assert.rejects(f.api.api(path),e => e.status === 502 && e.code === 'invalid_response',mutate.toString());
  }
  const mismatch = fixture(() => files({category:'documents'}));
  await assert.rejects(mismatch.api.api(path + '?category=documents'),errorStatus(502));
});

const noFileCounts = () => fileTypes.map(id => ({id,count:0}));
const appList = (extra = {}) => currentFiles({scope:'apps',state:'ready',app:'',dir:'',total:2,next_offset:0,entries:[],categories:noFileCounts(),folders:[],folders_truncated:false,
  apps:[{id:'com.tencent.xin',name:'微信',count:3,icon:'iVBORw0KGgoAAAAN'},{id:'com.example.plain',name:'',count:1}],...extra});
const appFolder = (extra = {}) => currentFiles({scope:'apps',state:'ready',app:'com.tencent.xin',dir:'Documents',total:1,next_offset:0,apps:[],
  categories:fileTypes.map(id => ({id,count:{all:3,photos:1,documents:2}[id] || 0})),folders:[{name:'导出',count:2}],folders_truncated:false,
  entries:[{file_id:'4'.repeat(40),domain:'AppDomain-com.tencent.xin',relative_path:'Documents/a.jpg',flags:1,category:'photos'}],...extra});

const albumFiles = (source, extra = {}) => (source === 'point' ? historyFiles : currentFiles)({scope:'album',state:'ready',
  total:1,total_known:true,has_more:false,next_cursor:'',next_offset:0,categories:[],...extra});
const albumLoading = (source, extra = {}) => ({state:'loading',point_id:source === 'point' ? P : '',store_id:source === 'point' ? 'd'.repeat(32) : '',
  udid:A,category:'all',q:'',scope:'album',offset:0,revision:'',scanned:0,...extra});
const albumFilesPath = source => (source === 'point' ? historyPointPath() + '/files' : currentFilesPath) + '?scope=album';
const invalidAlbumResponse = error => error.status === 502 && error.code === 'invalid_response';

for (const source of ['point','current']) {
  test(`${source} album ready pages keep camera-roll categories and rebuild URLs without invented totals`, async () => {
    for (const [extension,category] of [...['jpg','JPEG','png','heic','heif','gif','webp','tif','tiff','dng'].map(ext=>[ext,'photos']),
      ...['MOV','mp4','m4v','avi','3gp'].map(ext=>[ext,'videos'])]) for (const filter of ['all',category]) {
      const entry = {...historyFiles().entries[0],category,relative_path:'Media/DCIM/照片 & one.' + extension,
        download_url:'https://evil.test/file',preview_url:'/api/other'};
      const q = '照片 & one\r\n', f = fixture(() => albumFiles(source,{category:filter,q,entries:[entry]}));
      const page = await f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({category:filter,q}));
      assert.deepEqual(Object.fromEntries(f.calls[0].url.searchParams),{udid:A,category:filter,q,offset:'0',scope:'album'});
      assert.equal(f.calls[0].url.pathname,source === 'point' ? `/api/backup-point/${P}/files` : '/api/backup-current/files');
      assert.equal(f.calls.length,1); assert.equal(page.scope,'album'); assert.equal(page.state,'ready');
      assert.deepEqual([page.total,page.total_known,page.has_more,page.next_offset,page.next_cursor,page.categories],[1,true,false,0,'',[]]);
      for (const key of ['apps','folders','app','dir','foldersTruncated','scanned']) assert.equal(key in page,false);
      const fileURL = source === 'point' ? nativeHistoryFileURL(P,A,fingerprint,entry.file_id) : nativeCurrentFileURL(A,fingerprint,entry.file_id);
      assert.equal(page.entries[0].relative_path,entry.relative_path); assert.equal(page.entries[0].download_url,fileURL);
      assert.equal(page.entries[0].preview_url,nativeHistoryMediaKind(entry) ? fileURL + '&inline=1' : null);
    }
  });

  test(`${source} album HTTP 202 returns bounded loading progress without entries or hidden polling`, async () => {
    for (const requestedRevision of [undefined,'',fingerprint]) for (const revision of ['',fingerprint]) for (const scanned of [0,Number.MAX_SAFE_INTEGER]) {
      const data = albumLoading(source,{revision,scanned,q:'照片 &\r\n',category:'photos'}), controller = new AbortController();
      const f = fixture(() => response(data,202));
      const query = new URLSearchParams({category:data.category,q:data.q,cursor:''});
      if (requestedRevision !== undefined) query.set('revision',requestedRevision);
      const result = await f.api.api(albumFilesPath(source) + '&' + query,{signal:controller.signal});
      assert.deepEqual(result,data); assert.equal(f.calls.length,1); assert.ok(f.calls[0].options.signal instanceof AbortSignal);
      assert.equal(f.calls[0].options.signal.aborted,false);
      assert.equal(f.calls[0].url.searchParams.get('cursor'),''); assert.equal(f.calls[0].options.method,'GET');
      assert.equal(f.calls[0].options.cache,'no-store'); assert.equal(f.calls[0].options.body,undefined);
      for (const key of ['entries','categories','total','total_known','has_more','next_cursor','next_offset']) assert.equal(key in result,false);
    }
    for (const offset of [0,3]) for (const revision of ['',fingerprint]) {
      const data = albumLoading(source,{offset,revision,scanned:8192}), f = fixture(() => response(data,202));
      assert.deepEqual(await f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({offset:String(offset),revision:fingerprint,cursor:'2'.repeat(40)})),data);
      assert.equal(f.calls.length,1);
    }
  });

  test(`${source} album cursor pages expose displayed totals and allow terminal empty pages`, async () => {
    const first = albumFiles(source,{entries:['1','2'].map(n=>({...historyFiles().entries[0],file_id:n.repeat(40)})),
      total:2,total_known:false,has_more:true,next_cursor:'2'.repeat(40),next_offset:2});
    const last = albumFiles(source,{offset:2,total:3,entries:[{...historyFiles().entries[0],file_id:'3'.repeat(40)}]});
    let reply = first;
    const f = fixture(() => reply), page = await f.api.api(albumFilesPath(source) + '&revision=&cursor=');
    assert.deepEqual([page.state,page.total_known,page.has_more,page.next_cursor,page.next_offset,page.total],['ready',false,true,'2'.repeat(40),2,2]);
    reply = last;
    const next = await f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({offset:String(page.next_offset),revision:page.revision,cursor:page.next_cursor}));
    assert.deepEqual(Object.fromEntries(f.calls[1].url.searchParams),{udid:A,category:'all',q:'',offset:'2',revision:fingerprint,cursor:page.next_cursor,scope:'album'});
    assert.deepEqual([next.total,next.total_known,next.has_more,next.next_cursor,next.next_offset,next.categories],[3,true,false,'',0,[]]);
    for (const offset of [0,3]) {
      reply = albumFiles(source,{offset,total:offset,entries:[]});
      const suffix = offset ? '&offset=3&revision=' + fingerprint + '&cursor=' + '3'.repeat(40) : '';
      const empty = await f.api.api(albumFilesPath(source) + suffix);
      assert.deepEqual([empty.total,empty.entries,empty.categories,empty.total_known,empty.has_more],[offset,[],[],true,false]);
    }
    assert.equal(f.calls.length,4);
    for (const has_more of [false,true]) {
      const entries = Array.from({length:100},(_,i)=>({...historyFiles().entries[0],file_id:i.toString(16).padStart(40,'0')}));
      reply = albumFiles(source,{entries,total:100,has_more,total_known:!has_more,next_offset:has_more ? 100 : 0,next_cursor:has_more ? entries.at(-1).file_id : ''});
      assert.equal((await f.api.api(albumFilesPath(source))).entries.length,100);
    }
  });

  test(`${source} album raw scan boundaries advance through empty and partial batches without advancing empty offsets`, async () => {
    for (const category of fileTypes) {
      const entries = [
        {...historyFiles().entries[0],file_id:'3'.repeat(40)},
        {...historyFiles().entries[0],file_id:'4'.repeat(40),category:'videos',relative_path:'Media/DCIM/one.mov'}
      ].filter(entry => category === 'all' || entry.category === category);
      // Boundaries include scanned non-media records, not just the last matching entry.
      const batches = [
        {offset:0,total:0,entries:[],next_offset:0,next_cursor:'1'.repeat(40)},
        {offset:0,total:0,entries:[],next_offset:0,next_cursor:'2'.repeat(40)},
        {offset:0,total:entries.length,entries,next_offset:entries.length,next_cursor:'5'.repeat(40)},
        {offset:entries.length,total:entries.length,entries:[],next_offset:entries.length,next_cursor:'6'.repeat(40)},
        {offset:entries.length,total:entries.length,entries:[],has_more:false,total_known:true,next_offset:0,next_cursor:''}
      ].map(batch => albumFiles(source,{category,q:'one',has_more:true,total_known:false,...batch}));
      let reply, offset = 0, cursor = '', revision = '';
      const f = fixture(() => reply);
      for (const [index,batch] of batches.entries()) {
        reply = batch;
        const page = await f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({category,q:'one',offset:String(offset),cursor,revision}));
        assert.equal(f.calls.length,index+1,'each scan batch requires exactly one explicit request');
        assert.deepEqual(Object.fromEntries(f.calls[index].url.searchParams),{udid:A,category,q:'one',offset:String(offset),cursor,revision,scope:'album'});
        assert.deepEqual([page.state,page.offset,page.total,page.next_offset,page.next_cursor,page.has_more,page.total_known,page.categories],
          ['ready',offset,batch.total,batch.next_offset,batch.next_cursor,batch.has_more,batch.total_known,[]]);
        assert.deepEqual(page.entries.map(entry=>entry.file_id),batch.entries.map(entry=>entry.file_id));
        assert.equal(page.revision,fingerprint);
        if (page.has_more) {
          assert.ok(page.next_cursor > cursor);
          assert.equal(page.next_offset,offset + page.entries.length);
        }
        ({next_offset:offset,next_cursor:cursor,revision} = page);
      }
    }
  });

  test(`${source} album terminal pages reset cursors after zero-offset and nonzero-offset continuations`, async () => {
    for (const offset of [0,7]) for (const category of ['all','photos','videos']) for (const empty of [false,true]) {
      const entries = empty ? [] : [{...historyFiles().entries[0],file_id:'3'.repeat(40),
        category:category === 'videos' ? 'videos' : 'photos',relative_path:'Media/DCIM/one.' + (category === 'videos' ? 'mov' : 'jpg')}];
      const reply = albumFiles(source,{category,offset,total:offset + entries.length,entries});
      const f = fixture(() => reply);
      const page = await f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({category,offset:String(offset),cursor:'2'.repeat(40),revision:fingerprint}));
      assert.deepEqual([page.total,page.total_known,page.has_more,page.next_offset,page.next_cursor,page.entries.length],
        [offset + entries.length,true,false,0,'',entries.length]);
      assert.equal(f.calls.length,1);
    }
  });

  test(`${source} album rejects stagnant, backward and entry-truncating scan boundaries`, async () => {
    for (const offset of [0,7]) {
      const path = albumFilesPath(source) + '&' + new URLSearchParams({offset:String(offset),cursor:'2'.repeat(40),revision:fingerprint});
      for (const ids of [[],['3'],['3','4']]) {
        const entries = ids.map(id=>({...historyFiles().entries[0],file_id:id.repeat(40)}));
        const base = {offset,total:offset + entries.length,entries,has_more:true,total_known:false,next_offset:offset + entries.length};
        const invalid = ['',undefined,null,1,'A'.repeat(40),'g'.repeat(40),'3'.repeat(39),'3'.repeat(41),'3'.repeat(40)+'\n',
          '1'.repeat(40),'2'.repeat(40),...(ids.length === 2 ? ['3'.repeat(40)] : [])];
        for (const next_cursor of invalid) {
          const f = fixture(() => albumFiles(source,{...base,next_cursor}));
          await assert.rejects(f.api.api(path),invalidAlbumResponse,JSON.stringify({offset,ids,next_cursor}));
          assert.equal(f.calls.length,1);
        }
        // Both an exact last-entry boundary and a later raw-record boundary are valid.
        for (const next_cursor of [ids.at(-1)?.repeat(40) ?? '3'.repeat(40),'5'.repeat(40)]) {
          const page = await fixture(() => albumFiles(source,{...base,next_cursor})).api.api(path);
          assert.equal(page.next_cursor,next_cursor);
        }
      }
    }
  });

  test(`${source} album empty scan batches still enforce displayed totals and terminal fields`, async () => {
    for (const offset of [0,7]) for (const has_more of [false,true]) {
      const base = {offset,total:offset,entries:[],has_more,total_known:!has_more,next_offset:has_more ? offset : 0,next_cursor:has_more ? '3'.repeat(40) : ''};
      const changes = [{total:offset+1},{total_known:has_more},{next_offset:offset+1},{next_offset:'0'},
        ...(has_more ? [{next_cursor:''},...(offset ? [{next_offset:0}] : [])] : [{next_cursor:'3'.repeat(40)}])];
      for (const extra of changes) {
        const f = fixture(() => albumFiles(source,{...base,...extra}));
        await assert.rejects(f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({offset:String(offset),cursor:'2'.repeat(40),revision:fingerprint})),invalidAlbumResponse);
        assert.equal(f.calls.length,1);
      }
    }
  });

  test(`${source} album rejects invalid request cursors and incomplete continuation tokens before fetching`, async () => {
    const f = fixture(), path = source === 'point' ? historyPointPath() + '/files' : currentFilesPath;
    const badCursors = ['1','1'.repeat(39),'1'.repeat(41),'A'.repeat(40),'g'.repeat(40),'../x','1'.repeat(40)+'\n',' '+ '1'.repeat(40),'{}'];
    for (const offset of ['0','1']) for (const cursor of badCursors) await assert.rejects(f.api.api(albumFilesPath(source) + '&' + new URLSearchParams({offset,revision:fingerprint,cursor})),errorStatus(400),cursor);
    for (const offset of [undefined,'0','1']) for (const revision of [undefined,'','bad','E'.repeat(64),'e'.repeat(63)]) {
      const query = new URLSearchParams({cursor:A});
      if (offset !== undefined) query.set('offset',offset);
      if (revision !== undefined) query.set('revision',revision);
      await assert.rejects(f.api.api(albumFilesPath(source) + '&' + query),errorStatus(400));
    }
    for (const suffix of ['offset=1','offset=1&revision=' + fingerprint,'offset=1&cursor=' + A,'offset=1&revision=&cursor=' + A,
      'offset=1&revision=' + fingerprint + '&cursor=','offset=0&cursor=' + A,'offset=0&revision=&cursor=' + A,
      'revision=' + 'E'.repeat(64),'revision=bad','offset=1000000001','offset=-1','offset=01','offset=1.5',
      'cursor=&cursor=','cursor=' + A + '&cursor=' + A,'scope=album']) {
      await assert.rejects(f.api.api(albumFilesPath(source) + '&' + suffix),e=>[400,501].includes(e.status),suffix);
    }
    for (const scope of ['', 'scope=apps&', 'scope=&']) for (const cursor of ['',A]) {
      await assert.rejects(f.api.api(path + '?' + scope + 'cursor=' + cursor),errorStatus(400));
    }
    assert.equal(f.calls.length,0);
  });

  test(`${source} album loading and ready responses pin source, filters, offset and revision shape`, async () => {
    const mutations = [p=>{delete p.point_id;},p=>{p.point_id=null;},p=>{p.point_id=source === 'point' ? '' : P;},p=>{p.point_id='f'.repeat(32);},
      p=>{delete p.store_id;},p=>{p.store_id=null;},p=>{p.store_id='../store';},p=>{p.store_id=source === 'point' ? '' : 'd'.repeat(32);},
      p=>{delete p.udid;},p=>{p.udid=B;},p=>{p.udid='';},p=>{p.category='photos';},p=>{delete p.category;},p=>{p.q='other';},p=>{delete p.q;},
      p=>{p.offset=1;},p=>{p.offset='0';},p=>{delete p.offset;},p=>{delete p.scope;},p=>{p.scope='apps';},p=>{p.scope='';},
      p=>{delete p.revision;},p=>{p.revision=null;},p=>{p.revision='E'.repeat(64);},p=>{p.revision='e'.repeat(63);}];
    for (const loading of [false,true]) for (const mutate of mutations) {
      const data = loading ? albumLoading(source) : albumFiles(source); mutate(data);
      await assert.rejects(fixture(() => response(data,loading ? 202 : 200)).api.api(albumFilesPath(source)),invalidAlbumResponse,mutate.toString());
    }
    for (const loading of [false,true]) {
      const data = loading ? albumLoading(source,{revision:'f'.repeat(64)}) : albumFiles(source,{revision:'f'.repeat(64)});
      await assert.rejects(fixture(() => response(data,loading ? 202 : 200)).api.api(albumFilesPath(source) + '&revision=' + fingerprint),
        e=>e.status === 409 && e.code === (source === 'point' ? 'history_changed' : 'current_changed'));
    }
  });

  test(`${source} album loading rejects ready data, malformed progress and mismatched HTTP states`, async () => {
    for (const scanned of [undefined,null,-1,0.5,'0',Number.MAX_SAFE_INTEGER+1]) {
      await assert.rejects(fixture(() => response(albumLoading(source,{scanned}),202)).api.api(albumFilesPath(source)),invalidAlbumResponse);
    }
    for (const extra of [{entries:[]},{entries:null},{categories:[]},{categories:null},{total:0},{total_known:false},{has_more:false},{next_cursor:''},{next_offset:0}]) {
      await assert.rejects(fixture(() => response(albumLoading(source,extra),202)).api.api(albumFilesPath(source)),invalidAlbumResponse);
    }
    for (const [body,status] of [[albumLoading(source),200],[albumFiles(source),202],[albumFiles(source),201],
      [albumLoading(source,{state:'ready'}),202],[albumFiles(source,{state:'loading'}),200],
      [albumFiles(source,{state:undefined}),200],[albumFiles(source,{state:'other'}),200],
      [(source === 'point' ? historyFiles : currentFiles)({scope:'album'}),200]]) {
      await assert.rejects(fixture(() => response(body,status)).api.api(albumFilesPath(source)),invalidAlbumResponse);
    }
    for (const raw of ['not JSON','null','[]','{}']) await assert.rejects(fixture(() => new Response(raw,{status:202})).api.api(albumFilesPath(source)),invalidAlbumResponse);
    await assert.rejects(fixture(() => albumFiles(source)).api.api(source === 'point' ? historyPointPath() + '/files' : currentFilesPath),invalidAlbumResponse);
  });

  test(`${source} album rejects inconsistent displayed counts, continuation fields and oversized pages`, async () => {
    const mutations = [p=>{p.revision='';},p=>{delete p.total;},p=>{p.total=0;},p=>{p.total=2;},p=>{p.total='1';},p=>{p.total=-1;},
      p=>{p.total=1.5;},p=>{p.total=Number.MAX_SAFE_INTEGER+1;},p=>{delete p.total_known;},p=>{p.total_known=false;},p=>{p.total_known='true';},
      p=>{delete p.has_more;},p=>{p.has_more=0;},p=>{p.has_more=true;},p=>{p.next_offset=1;},p=>{p.next_offset='0';},p=>{delete p.next_offset;},
      p=>{delete p.next_cursor;},p=>{p.next_cursor=null;},p=>{p.next_cursor=A;},p=>{p.entries=null;},p=>{delete p.entries;},
      p=>{p.categories=null;},p=>{delete p.categories;},p=>{p.categories=noFileCounts();},p=>{p.categories=[{id:'photos',count:1}];},
      p=>{p.entries=Array.from({length:101},(_,i)=>({...p.entries[0],file_id:i.toString(16).padStart(40,'0')}));p.total=101;}];
    for (const mutate of mutations) {
      const data = albumFiles(source); mutate(data);
      await assert.rejects(fixture(() => data).api.api(albumFilesPath(source)),invalidAlbumResponse,mutate.toString());
    }
    const continued = {has_more:true,total_known:false,next_offset:1,next_cursor:'1'.repeat(40)};
    for (const extra of [{entries:[],total:0,next_offset:0,next_cursor:''},{total_known:true},{next_offset:0},{next_offset:2},{total:2},
      ...['',null,1,'0'.repeat(40),'A'.repeat(40),'g'.repeat(40),'1'.repeat(39),'1'.repeat(41),'1'.repeat(40)+'\n','../x'].map(next_cursor=>({next_cursor}))]) {
      await assert.rejects(fixture(() => albumFiles(source,{...continued,...extra})).api.api(albumFilesPath(source)),invalidAlbumResponse);
    }
    await assert.rejects(fixture(() => albumFiles(source,{offset:5,total:1})).api.api(albumFilesPath(source) + '&offset=5&revision=' + fingerprint + '&cursor=' + '0'.repeat(40)),invalidAlbumResponse);
  });

  test(`${source} album rejects unsafe entries, false media categories and nonascending file IDs`, async () => {
    const badEntries = [null,{}, ...['',null,1,'A'.repeat(40),'1'.repeat(39),'g'.repeat(40)].map(file_id=>({file_id})),
      ...[0,2,'1',null].map(flags=>({flags})), ...['all','documents','audio','other','videos'].map(category=>({category})),
      ...['MediaDomain','AppDomain-com.a','','.','..','a/b','a\\b','a\u0000b','a\nb',null].map(domain=>({domain})),
      ...['','../x','/Media/DCIM/a.jpg','C:/Media/DCIM/a.jpg','Media/DCIM/../a.jpg','Media/DCIM/./a.jpg','Media//DCIM/a.jpg',
        'Media/DCIM//a.jpg','Media/DCIM/a.jpg/','Media\\DCIM\\a.jpg','Media/DCIM/a\u0000.jpg','Media/PhotoData/a.jpg','Media/DCIMx/a.jpg',
        'Media/DCIM/a.MOV','Media/DCIM/a.txt','Media/DCIM/a.jpg\n',null].map(relative_path=>({relative_path}))];
    for (const extra of badEntries) {
      const entry = extra === null ? null : {...historyFiles().entries[0],...extra};
      if (extra && Object.keys(extra).length === 0) delete entry.file_id;
      for (const has_more of [false,true]) await assert.rejects(fixture(() => albumFiles(source,{entries:[entry],has_more,total_known:!has_more,
        next_offset:has_more ? 1 : 0,next_cursor:has_more ? 'f'.repeat(40) : ''})).api.api(albumFilesPath(source)),invalidAlbumResponse,JSON.stringify(extra));
    }
    for (const ids of [['2','1'],['1','1']]) {
      const entries = ids.map(id=>({...historyFiles().entries[0],file_id:id.repeat(40)}));
      await assert.rejects(fixture(() => albumFiles(source,{entries,total:2,has_more:true,total_known:false,next_cursor:'5'.repeat(40),next_offset:2})).api.api(albumFilesPath(source)),invalidAlbumResponse);
    }
    for (const offset of [0,1]) for (const has_more of [false,true]) for (const id of ['1','2']) {
      await assert.rejects(fixture(() => albumFiles(source,{offset,total:offset+1,entries:[{...historyFiles().entries[0],file_id:id.repeat(40)}],
        has_more,total_known:!has_more,next_offset:has_more ? offset+1 : 0,next_cursor:has_more ? '5'.repeat(40) : ''})).api.api(
        albumFilesPath(source) + '&' + new URLSearchParams({offset:String(offset),revision:fingerprint,cursor:'2'.repeat(40)})),invalidAlbumResponse);
    }
    for (const category of ['photos','videos']) for (const has_more of [false,true]) {
      const entry = {...historyFiles().entries[0],category:category === 'photos' ? 'videos' : 'photos',relative_path:'Media/DCIM/a.' + (category === 'photos' ? 'mov' : 'jpg')};
      await assert.rejects(fixture(() => albumFiles(source,{category,entries:[entry],has_more,total_known:!has_more,
        next_offset:has_more ? 1 : 0,next_cursor:has_more ? '5'.repeat(40) : ''})).api.api(albumFilesPath(source) + '&category=' + category),invalidAlbumResponse);
    }
  });

  test(`${source} album preserves authentication, encryption, source and revision errors without retries`, async () => {
    for (const [status,code] of [[401,'unauthenticated'],[403,'account_identity_changed'],[409,'api.backup_index_encrypted'],
      [409,'api.history_conflict'],[409,'api.busy'],[404,'api.not_found'],[423,'locked'],[503,'api.history_unavailable']]) {
      const f = fixture(() => response({error:'server evidence',error_code:code},status));
      await assert.rejects(f.api.api(albumFilesPath(source)),e=>e.status === status && e.code === code && e.message === 'server evidence');
      assert.equal(f.calls.length,1);
    }
  });
}

test('album JSON enforces a 1 MiB wire-byte limit for both HTTP 200 and 202 and cancels overflow streams', async () => {
  const limit = 1024 ** 2;
  for (const loading of [false,true]) {
    const status = loading ? 202 : 200, data = loading ? albumLoading('current') : albumFiles('current');
    const json = JSON.stringify({...data,ignored:'照片'}), jsonSize = new TextEncoder().encode(json).length;
    const exact = json + ' '.repeat(limit - jsonSize);
    assert.equal(new TextEncoder().encode(exact).length,limit);
    const f = fixture(() => new Response(exact,{status,headers:{'content-type':'application/json','content-length':String(limit)}}));
    assert.equal((await f.api.api(albumFilesPath('current'))).state,data.state);
    for (const contentLength of [undefined,'1',String(limit+1)]) {
      const headers = {'content-type':'application/json'};
      if (contentLength !== undefined) headers['content-length'] = contentLength;
      await assert.rejects(fixture(() => new Response(exact + ' ',{status,headers})).api.api(albumFilesPath('current')),invalidAlbumResponse);
    }
    let cancelled = false;
    const stream = new ReadableStream({start(controller){controller.enqueue(new TextEncoder().encode(exact));controller.enqueue(new Uint8Array([32]));},cancel(){cancelled=true;}});
    await assert.rejects(fixture(() => new Response(stream,{status})).api.api(albumFilesPath('current')),invalidAlbumResponse);
    assert.equal(cancelled,true);
    let headerCancelled = false;
    const oversized = new ReadableStream({cancel(){headerCancelled=true;}});
    await assert.rejects(fixture(() => new Response(oversized,{status,headers:{'content-length':String(limit+1)}})).api.api(albumFilesPath('current')),invalidAlbumResponse);
    assert.equal(headerCancelled,true);
    const bytes = new TextEncoder().encode(json), split = new TextEncoder().encode(json.slice(0,json.indexOf('照片'))).length + 1;
    const chunks = new ReadableStream({start(c){c.enqueue(bytes.slice(0,split));c.enqueue(bytes.slice(split));c.close();}});
    assert.equal((await fixture(() => new Response(chunks,{status})).api.api(albumFilesPath('current'))).state,data.state);
  }
});

const appsFilesPath = source => (source === 'point' ? historyPointPath() + '/files' : currentFilesPath) + '?scope=apps';
const appsLoading = (source,extra={}) => albumLoading(source,{scope:'apps',app:'',dir:'',...extra});
const appsReady = (source,browsing=false,extra={}) => (browsing ? appFolder : appList)({point_id:source==='point'?P:'',store_id:source==='point'?'d'.repeat(32):'',...extra});
const backupAppsStateCases = ['point','current'].flatMap(source => [false,true].map(browsing => ({
  name:source+' backup apps '+(browsing?'directory':'enumeration'),limit:1024 ** 2,
  path:appsFilesPath(source)+(browsing?'&app=com.tencent.xin':''),
  loading:appsLoading(source,browsing?{app:'com.tencent.xin',dir:'Documents'}:{}),ready:appsReady(source,browsing)
})));
for (const source of ['point','current']) {
  test(`${source} apps HTTP 202 preserves source, filters, normalized directory and bounded progress without polling`,async()=>{
    for (const selection of [{app:'',dir:''},{app:'com.tencent.xin',dir:'Documents'},{app:'com.tencent.xin',dir:'Documents/资料 & +'}]) {
      for (const offset of [0,7]) for (const revision of ['',fingerprint]) for (const pinned of [false,true]) {
        const q='文件 &\r\n',data=appsLoading(source,{...selection,q,offset,revision,scanned:8192});
        const params=new URLSearchParams({q,offset:String(offset)});
        if (selection.app) {params.set('app',selection.app); if (selection.dir!=='Documents') params.set('dir',selection.dir);}
        if (pinned) params.set('revision',fingerprint);
        const f=fixture(()=>response(data,202)), controller=new AbortController();
        assert.deepEqual(await f.api.api(appsFilesPath(source)+'&'+params,{signal:controller.signal}),data);
        assert.equal(f.calls.length,1); assert.equal(f.calls[0].options.signal.aborted,false);
        assert.deepEqual(Object.fromEntries(f.calls[0].url.searchParams),{udid:A,category:'all',q,offset:String(offset),scope:'apps',
          ...(selection.app?selection:{}),...(pinned?{revision:fingerprint}:{})});
        assert.equal(f.calls[0].url.pathname,source==='point'?`/api/backup-point/${P}/files`:'/api/backup-current/files');
        for (const key of ['entries','apps','folders','categories','total','next_offset','has_more','total_known','next_cursor','folders_truncated']) assert.equal(Object.hasOwn(data,key),false);
      }
    }
    for (const scanned of [0,Number.MAX_SAFE_INTEGER]) assert.equal((await fixture(()=>response(appsLoading(source,{scanned}),202)).api.api(appsFilesPath(source))).scanned,scanned);
  });
  test(`${source} apps loading and ready enforce identity, source, filters, selection and revision conflicts`,async()=>{
    for (const browsing of [false,true]) for (const loading of [false,true]) {
      const selection=browsing?{app:'com.tencent.xin',dir:'Documents'}:{};
      const base=loading?appsLoading(source,selection):appsReady(source,browsing), path=appsFilesPath(source)+(browsing?'&app=com.tencent.xin':'');
      const changes=[{udid:B},{point_id:source==='point'?'':P},{store_id:source==='point'?'':P},{store_id:null},
        {scope:'album'},{category:'photos'},{q:'other'},{offset:1},{offset:'0'},{app:browsing?'com.other':'com.tencent.xin'},
        {dir:browsing?'Documents/other':'Documents'},{revision:'E'.repeat(64)},{revision:'x'},{revision:null}];
      for (const extra of changes) await assert.rejects(fixture(()=>response({...base,...extra},loading?202:200)).api.api(path),invalidStateResponse,JSON.stringify(extra));
      for (const key of ['udid','point_id','store_id','scope','category','q','offset','app','dir','revision']) {
        const data={...base}; delete data[key];
        await assert.rejects(fixture(()=>response(data,loading?202:200)).api.api(path),invalidStateResponse,key);
      }
      await assert.rejects(fixture(()=>response({...base,revision:'f'.repeat(64)},loading?202:200)).api.api(path+'&revision='+fingerprint),
        e=>e.status===409&&e.code===(source==='point'?'history_changed':'current_changed'));
    }
  });
  test(`${source} apps loading rejects ready fields and invalid scanned progress`,async()=>{
    for (const spec of backupAppsStateCases.filter(spec=>spec.name.startsWith(source+' '))) {
      for (const key of ['entries','apps','folders','categories','total','next_offset','has_more','total_known','next_cursor','folders_truncated']) {
        for (const value of [null,[],0,false,'']) await assert.rejects(fixture(()=>response({...spec.loading,[key]:value},202)).api.api(spec.path),invalidStateResponse,key);
      }
      for (const scanned of [undefined,null,'0',-1,0.5,Number.MAX_SAFE_INTEGER+1]) await assert.rejects(fixture(()=>response({...spec.loading,scanned},202)).api.api(spec.path),invalidStateResponse);
      await assert.rejects(fixture(()=>response({...spec.ready,...spec.loading},202)).api.api(spec.path),invalidStateResponse);
    }
  });
  test(`${source} apps ready retains totals, category counts, app/entry/folder bounds and canonical file URLs`,async()=>{
    const list=await fixture(()=>appsReady(source)).api.api(appsFilesPath(source));
    assert.equal(list.state,'ready'); assert.equal(list.apps.length,2); assert.equal(list.total,2);
    assert.equal(Object.hasOwn(list,'next_cursor'),false); assert.equal(Object.hasOwn(list,'total_known'),false);
    const path=appsFilesPath(source)+'&app=com.tencent.xin', original=appFolder().entries[0];
    const page=await fixture(()=>appsReady(source,true,{entries:[{...original,download_url:'https://evil.test/file',preview_url:'/arbitrary'}]})).api.api(path);
    assert.equal(page.state,'ready'); assert.equal(page.foldersTruncated,false);
    const expected=source==='point'?nativeHistoryFileURL(P,A,fingerprint,original.file_id):nativeCurrentFileURL(A,fingerprint,original.file_id);
    assert.equal(page.entries[0].download_url,expected); assert.equal(page.entries[0].preview_url,expected+'&inline=1');
    const apps=Array.from({length:100},(_,i)=>({id:'com.app'+i,name:'',count:1}));
    assert.equal((await fixture(()=>appsReady(source,false,{apps,total:100})).api.api(appsFilesPath(source))).apps.length,100);
    const entries=Array.from({length:100},(_,i)=>({...original,file_id:i.toString(16).padStart(40,'0')}));
    const folders=Array.from({length:1000},(_,i)=>({name:'folder'+i,count:1}));
    const full=appsReady(source,true,{entries,folders,total:100,categories:fileTypes.map(id=>({id,count:['all','photos'].includes(id)?1100:0}))});
    const max=await fixture(()=>full).api.api(path); assert.equal(max.entries.length,100); assert.equal(max.folders.length,1000);
    for (const extra of [{entries:[...entries,{...original,file_id:'f'.repeat(40)}],total:101},{folders:[...folders,{name:'extra',count:1}]},
      {total:99},{total:101,next_offset:100},{categories:[]},{next_offset:100},{folders_truncated:'false'},
      {entries:[{...original,domain:'AppDomain-com.other'}],total:1},{entries:[{...original,relative_path:'Documents/sub/a.jpg'}],total:1}]) {
      await assert.rejects(fixture(()=>({...full,...extra})).api.api(path),invalidStateResponse);
    }
    const f=fixture();
    for (const suffix of ['&cursor=','&cursor='+A,'&revision=','&category=photos']) await assert.rejects(f.api.api(appsFilesPath(source)+suffix),errorStatus(400));
    assert.equal(f.calls.length,0);
  });
}

for (const spec of [...liveStateCases,...backupAppsStateCases]) {
  test(`${spec.name} rejects missing/invalid states and every mismatched HTTP state pair`,async()=>{
    for (const [data,status] of [[spec.loading,200],[spec.ready,202],[spec.ready,201],[spec.ready,203],[spec.ready,206],
      [spec.loading,201],[{...spec.ready,state:'loading'},200],[{...spec.loading,state:'ready'},202]]) {
      await assert.rejects(fixture(()=>response(data,status)).api.api(spec.path),invalidStateResponse,JSON.stringify({state:data.state,status}));
    }
    for (const state of [undefined,null,'','other','READY',false,0,[],{},['ready'],['loading'],[['ready']],'toString','__proto__']) for (const status of [200,202]) {
      await assert.rejects(fixture(()=>response({...spec.ready,state},status)).api.api(spec.path),invalidStateResponse);
    }
    for (const raw of ['not JSON','null','[]','{}']) for (const status of [200,202]) await assert.rejects(fixture(()=>new Response(raw,{status})).api.api(spec.path),invalidStateResponse);
  });
  test(`${spec.name} enforces wire-byte budgets on ready/loading and cancels oversized streams`,async()=>{
    for (const data of [spec.ready,spec.loading]) {
      const status=data.state==='ready'?200:202, json=JSON.stringify(data), bytes=new TextEncoder().encode(json);
      const exact=json+' '.repeat(spec.limit-bytes.length);
      const f=fixture(()=>new Response(exact,{status,headers:{'content-length':String(spec.limit)}}));
      assert.equal((await f.api.api(spec.path)).state,data.state); assert.equal(f.calls.length,1);
      for (const length of [undefined,'1',String(spec.limit+1)]) {
        const headers=length===undefined?{}:{'content-length':length};
        await assert.rejects(fixture(()=>new Response(exact+' ',{status,headers})).api.api(spec.path),invalidStateResponse);
      }
      let cancelled=false;
      const stream=new ReadableStream({start(c){c.enqueue(new TextEncoder().encode(exact));c.enqueue(new Uint8Array([32]));},cancel(){cancelled=true;}});
      await assert.rejects(fixture(()=>new Response(stream,{status})).api.api(spec.path),invalidStateResponse);
      assert.equal(cancelled,true); assert.equal(stream.locked,false);
      let headerCancelled=false;
      const oversized=new ReadableStream({cancel(){headerCancelled=true;}});
      await assert.rejects(fixture(()=>new Response(oversized,{status,headers:{'content-length':String(spec.limit+1)}})).api.api(spec.path),invalidStateResponse);
      assert.equal(headerCancelled,true);
      // Splitting every byte also splits UTF-8 names/directories; decode must remain streaming.
      const chunks=new ReadableStream({start(c){for (const byte of bytes)c.enqueue(new Uint8Array([byte]));c.close();}});
      assert.equal((await fixture(()=>new Response(chunks,{status})).api.api(spec.path)).state,data.state);
    }
  });
  test(`${spec.name} preserves cancellation and broken/truncated response errors without retries`,{timeout:5000},async()=>{
    const pre=new AbortController(), untouched=fixture(); pre.abort();
    await assert.rejects(untouched.api.api(spec.path,{signal:pre.signal}),e=>e.status===0&&e.code==='aborted'); assert.equal(untouched.calls.length,0);
    for (const status of [200,202]) {
      const controller=new AbortController(), reading=Promise.withResolvers(); let stream,aborts=0;
      const f=fixture(({options})=>{
        stream=new ReadableStream({start(c){
          options.signal.addEventListener('abort',()=>{aborts++;c.error(new DOMException('Aborted','AbortError'));},{once:true});
          c.enqueue(new TextEncoder().encode('{"state":'));
        },pull(){reading.resolve();}});
        return new Response(stream,{status});
      });
      const pending=f.api.api(spec.path,{signal:controller.signal});
      const rejected=assert.rejects(pending,e=>e instanceof APIError&&e.status===0&&e.code==='aborted');
      await reading.promise; controller.abort(); await rejected;
      assert.equal(aborts,1); assert.equal(f.calls.length,1); assert.equal(stream.locked,false);
      for (const broken of [false,true]) {
        const failure=new ReadableStream({start(c){c.enqueue(new TextEncoder().encode('{"state":'));if (broken)c.error(new TypeError('synthetic socket reset'));else c.close();}});
        const bad=fixture(()=>new Response(failure,{status}));
        await assert.rejects(bad.api.api(spec.path),broken?e=>e.status===0&&e.code==='network_error':invalidStateResponse);
        assert.equal(bad.calls.length,1); assert.equal(failure.locked,false);
      }
    }
  });
}

test('backup files list apps with shared documents and browse one folder at a time', async () => {
  const list = fixture(() => appList());
  const apps = await list.api.api(currentFilesPath + '?scope=apps');
  assert.deepEqual(Object.fromEntries(list.calls[0].url.searchParams),{udid:A,category:'all',q:'',offset:'0',scope:'apps'});
  assert.deepEqual(apps.apps,[{id:'com.tencent.xin',name:'微信',count:3,icon:'data:image/png;base64,iVBORw0KGgoAAAAN'},{id:'com.example.plain',name:'',count:1,icon:''}]);
  assert.deepEqual([apps.total,apps.entries,apps.folders,apps.app,apps.dir],[2,[],[],'','']);
  const more = await fixture(() => appList({total:3,next_offset:2})).api.api(currentFilesPath + '?scope=apps');
  assert.equal(more.next_offset,2);

  const folder = fixture(() => appFolder());
  const page = await folder.api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin');
  assert.deepEqual(Object.fromEntries(folder.calls[0].url.searchParams),{udid:A,category:'all',q:'',offset:'0',scope:'apps',app:'com.tencent.xin',dir:'Documents'});
  assert.deepEqual([page.app,page.dir,page.folders,page.foldersTruncated,page.apps],['com.tencent.xin','Documents',[{name:'导出',count:2}],false,[]]);
  assert.equal(new URL(page.entries[0].download_url,'https://native.test').searchParams.get('file_id'),'4'.repeat(40));
  const nested = fixture(() => appFolder({dir:'Documents/导出',total:2,folders:[],categories:fileTypes.map(id => ({id,count:['all','documents'].includes(id) ? 2 : 0})),
    entries:['5','6'].map(n => ({file_id:n.repeat(40),domain:'AppDomain-com.tencent.xin',relative_path:`Documents/导出/${n}.pdf`,flags:1,category:'documents'}))}));
  assert.equal((await nested.api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin&dir=' + encodeURIComponent('Documents/导出'))).entries.length,2);
  const found = fixture(() => appFolder({q:'pdf',total:1,folders:[],entries:[{file_id:'5'.repeat(40),domain:'AppDomain-com.tencent.xin',relative_path:'Documents/导出/5.pdf',flags:1,category:'documents'}]}));
  assert.equal((await found.api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin&q=pdf')).entries[0].relative_path,'Documents/导出/5.pdf');
  const many = fixture(() => appFolder({folders_truncated:true,categories:fileTypes.map(id => ({id,count:{all:9,photos:1,documents:8}[id] || 0}))}));
  assert.equal((await many.api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin')).foldersTruncated,true);
});

test('backup app browsing rejects widened queries before fetching and malformed app pages after', async () => {
  const f = fixture();
  for (const query of ['scope=other','scope=album&app=com.a','app=com.a','dir=Documents','scope=apps&dir=Documents','scope=apps&category=photos',
    'scope=apps&app=','scope=apps&app=..%2Fx','scope=apps&app=com.a&dir=Library','scope=apps&app=com.a&dir=Documents%2F..%2Fx','scope=apps&app=com.a&dir=Documents%2F%2Fx','scope=apps&app=com.a&dir=Documentsx']) {
    await assert.rejects(f.api.api(currentFilesPath + '?' + query),errorStatus(400),query);
  }
  assert.equal(f.calls.length,0);
  for (const mutate of [p => {p.scope='album';}, p => {p.app='com.tencent.xin';}, p => {p.dir='Documents';}, p => {p.apps=null;}, p => {p.folders=null;}, p => {p.folders_truncated=0;},
    p => {p.folders_truncated=true;}, p => {p.folders=[{name:'x',count:1}];}, p => {p.categories[0].count=p.categories[1].count=1;}, p => {p.total=1;}, p => {p.total=3;},
    p => {p.entries=[appFolder().entries[0]];}, p => {p.apps[1].id=p.apps[0].id;}, p => {p.apps[0].id='../x';}, p => {p.apps[0].name=null;}, p => {p.apps[0].name='a\u0000b';},
    p => {p.apps[0].name='x'.repeat(257);}, p => {p.apps[0].count=0;}, p => {p.apps[0].icon='R0lGODlh';}, p => {p.apps[0].icon='iVBORw0KGgo!';}, p => {p.apps[0].icon='iVBORw0KGgo' + 'A'.repeat(349518);},
    p => {p.apps=Array.from({length:101},(_,i)=>({id:'com.a' + i,name:'',count:1}));p.total=101;}]) {
    const data = appList(); mutate(data);
    await assert.rejects(fixture(() => data).api.api(currentFilesPath + '?scope=apps'),e => e.status === 502 && e.code === 'invalid_response',mutate.toString());
  }
  for (const mutate of [p => {p.app='com.other';}, p => {p.dir='Documents/x';}, p => {p.apps=[{id:'com.a',name:'',count:1}];}, p => {p.entries[0].domain='AppDomain-com.other';},
    p => {p.entries[0].relative_path='Library/a.jpg';}, p => {p.entries[0].relative_path='Documents/sub/a.jpg';}, p => {p.folders[0].count=1;}, p => {p.folders[0].count=0;},
    p => {p.folders[0].name='a/b';}, p => {p.folders[0].name='..';}, p => {p.folders[0].name='';}, p => {p.folders.push({name:'导出',count:1});}, p => {p.total=4;},
    p => {p.folders=Array.from({length:1001},(_,i)=>({name:'f' + i,count:1}));}]) {
    const data = appFolder(); mutate(data);
    await assert.rejects(fixture(() => data).api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin'),e => e.status === 502 && e.code === 'invalid_response',mutate.toString());
  }
  await assert.rejects(fixture(() => appFolder({q:'pdf'})).api.api(currentFilesPath + '?scope=apps&app=com.tencent.xin&q=pdf'),e => e.status === 502 && e.code === 'invalid_response');
});

test('point files invalidate a changed paging fingerprint and preserve machine-code errors', async () => {
  const changed = fixture(() => historyFiles({revision:'f'.repeat(64)}));
  await assert.rejects(changed.api.api(historyPointPath() + '/files?revision=' + fingerprint),e => e.status === 409 && e.code === 'history_changed');
  for (const status of [401,403,409,423,503]) {
    const f = fixture(() => response({error:'Localized by existing API layer',error_code:'point_files_changed'},status));
    await assert.rejects(f.api.api(historyPointPath() + '/files'),e => e.status === status && e.code === 'point_files_changed');
  }
});

test('original API is wired to native factory; openSession/bootstrap only GET existing metadata',async () => {
  const text = await readFile(new URL('../webui/js/api.js',import.meta.url),'utf8');
  assert.match(text,/createNativeAPI/); assert.doesNotMatch(text,/fetch\(/);
  const f = fixture();
  assert.equal((await f.api.openSession()).mode,'native');
  await f.api.api('bootstrap'); await f.api.api('session',{method:'POST',body:{}});
  assert.equal(f.calls.length,3);
  for (const c of f.calls) { assert.equal(c.url.pathname,'/api/webui-session'); assert.equal(c.options.method,'GET'); assert.equal(c.options.body,undefined); }
  assert.equal((await f.api.api('session')).user.role,undefined);
});

test('mutations require actual CSRF; incremental maps to auto and returns real job identity',async () => {
  const f = fixture(({url,body,options}) => {
    if (url.pathname === `/api/backup/${A}`) {
      assert.deepEqual(body,{mode:'auto'}); assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
      return response({backup_job_id:jobID(1),backup_state:'starting',requested_mode:'auto'},202);
    }
  });
  await assert.rejects(f.api.mutate(`devices/${A}/backup`,{mode:'incremental'}),errorStatus(403)); assert.equal(f.calls.length,0);
  await f.api.openSession(); const task = await f.api.mutate(`devices/${A}/backup`,{mode:'incremental'});
  assert.equal(task.id,jobID(1)); assert.equal(task.state,'queued'); assert.equal(task.backupId,null); assert.equal(task.createdAt,null);
  await assert.rejects(f.api.mutate(`devices/${A}/backup`,{mode:'incremental',copyBase:P}),errorStatus(501));
  assert.equal(f.calls.filter(c => c.options.method === 'POST').length,1);
});

test('accepted backup retains its storage risk evidence before the first status poll',async () => {
  for (const mode of ['history','in_place',undefined]) {
    const reply = {backup_job_id:jobID(1),backup_state:'starting',requested_mode:'full',backup_storage_mode:mode,message_code:'api.backup_started',params:{}};
    const f = fixture(({url}) => url.pathname === `/api/backup/${A}` ? response(reply,202) : undefined);
    await f.api.openSession();
    const task = await f.api.mutate(`devices/${A}/backup`,{mode:'full'});
    assert.equal(task.storageMode,mode ?? null);
    assert.equal(task.native.backup_storage_mode,mode);
    assert.equal(task.native.message_code,reply.message_code);
    assert.equal(task.transport,null);
    assert.equal(task.deviceId,A); assert.equal(task.canStop,true);
    assert.equal(task.createdAt,null); assert.equal(task.progress,null);
    assert.equal(f.calls.length,2,'the accepted response does not trigger a hidden status poll');
  }
});

test('all fetch URLs are root /api; cross-origin, encoded traversal and invalid paths never fetch',async () => {
  const f = fixture();
  for (const path of ['https://evil.test/api/devices','//evil.test/api/devices','/api/devices','../devices','devices/../status','devices/%2e%2e/status','devices/a%2fb/settings','devices/a%5cb/settings','devices#x','devices\\x','devices/%00/settings','devices/%ZZ/settings']) {
    await assert.rejects(f.api.api(path),errorStatus(400),path);
  }
  assert.equal(f.calls.length,0);
});

test('unknown endpoints, platform heartbeat and unimplemented features explicitly fail 501',async () => {
  const f = fixture();
  for (const path of ['wifi/presence','unknown','admin/users','user/storage-default','dev/login',`devices/${A}/live-files`, `backups/${P}/content`, 'restore/preview','recovery/status',`tasks/${jobID(1)}/resume-backup`]) {
    await assert.rejects(f.api.api(path),errorStatus(501),path);
  }
  assert.equal(f.calls.length,0); assert.ok(unsupportedOperations.includes('backup-content-categories')); assert.equal(f.api.downloadURL('/api/tasks/x/download'),null);
});

test('device conversion uses explicit online/pairing evidence and unknown battery/charging remain null',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([
    dev(A,{conn:'wifi',battery:0,battery_known:false,charging:true,charging_known:false}),
    dev(B,{online:true,presence_known:false,pairing_state:'unknown',battery:91,battery_known:true,charging:false,charging_known:true})
  ]) : undefined);
  const {items} = await f.api.api('devices');
  assert.equal(items[0].id,A); assert.equal(items[0].productType,'iPhone15,2'); assert.equal(items[0].iosVersion,'18.1');
  assert.equal(items[0].connection,'network'); assert.equal(items[0].battery,null); assert.equal(items[0].charging,null);
  assert.equal(items[1].connected,false); assert.equal(items[1].paired,false); assert.equal(items[1].connection,'unknown'); assert.equal(items[1].battery,91); assert.equal(items[1].charging,false);
  const minimal = nativeDevice({udid:A}); assert.equal(minimal.connected,false); assert.equal(minimal.paired,false); assert.equal(minimal.operationsAvailable,false);
});

test('original device overview maps only observed device fields and correct storage units',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev(A,{battery:86,battery_known:true,charging:false,charging_known:true,
    details:{product_version:'18.1',build_version:'22B83',model_number:'DEMO',serial_number:'SYNTHETIC-SERIAL',hardware_model:'BOARD',storage_total:256000000000,storage_available:128000000000}})]) : undefined);
  const info = await f.api.api(`devices/${A}/live-files/overview?category=overview`);
  assert.equal(info.device.id,A); assert.equal(info.device.connection,'usb');
  assert.equal(info.device.liveFilesAvailable,false); assert.equal(info.device.deviceOverviewAvailable,true);
  assert.equal(info.battery,86); assert.equal(info.charging,false);
  assert.equal(info.capacityBytes,256000000000); assert.equal(info.usedBytes,128000000000);
  assert.equal(info.fields.ProductType,'iPhone15,2'); assert.equal(info.fields.ProductVersion,'18.1');
  assert.equal(info.fields.SerialNumber,'SYNTHETIC-SERIAL'); assert.equal(info.fields.ActivationState,undefined);
  assert.equal(info.latestBackupEncrypted,undefined); assert.equal(info.fields.WillEncrypt,undefined);
  assert.equal(f.calls.length,1); assert.equal(f.calls[0].options.method,'GET');
});

test('overview preserves observed activation, false, zero and large identifiers without replacing core fields',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev(A,{details:{product_version:'18.1',
    overview_fields:{ActivationState:'Activated',WillEncrypt:false,BoardId:0,UniqueChipID:'18446744073709551615',Language:'zh-Hans',DeviceName:'untrusted name',ProductType:'other'}}})]) : undefined);
  const info = await f.api.api(`devices/${A}/live-files/overview`);
  assert.equal(info.fields.ActivationState,'Activated'); assert.equal(info.fields.WillEncrypt,false);
  assert.equal(info.fields.BoardId,0); assert.equal(info.fields.UniqueChipID,'18446744073709551615');
  assert.equal(info.fields.Language,'zh-Hans'); assert.equal(info.fields.DeviceName,'Test phone'); assert.equal(info.fields.ProductType,'iPhone15,2');
  assert.equal(f.calls.length,1);
});

test('overview refresh isolates devices and does not invent battery, connection or storage',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev(A), dev(B,{online:false,battery:91,battery_known:true,charging:true,charging_known:true,
    details:{storage_total:100,storage_available:101}})]) : undefined);
  const first = await f.api.api(`devices/${A}/live-files/overview`);
  assert.equal(first.battery,null); assert.equal(first.charging,null); assert.equal(first.capacityBytes,null);
  const second = await f.api.api(`devices/${B}/live-files/overview`);
  assert.equal(second.device.id,B); assert.equal(second.device.connected,false); assert.equal(second.device.connection,'offline');
  assert.equal(second.battery,null); assert.equal(second.charging,null); assert.equal(second.usedBytes,null);
  await assert.rejects(f.api.api(`devices/${'d'.repeat(40)}/live-files/overview`),errorStatus(404));
  const before = f.calls.length;
  await assert.rejects(f.api.api(`devices/${A}/live-files/overview?category=photos`),errorStatus(501));
  await assert.rejects(f.api.api(`devices/${A}/live-files/apps`),errorStatus(400));
  assert.equal(f.calls.length,before);
});

test('encryption status is real endpoint evidence, not inferred from a paired device',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{operations_available:true}),dev(B,{operations_available:true,backing_up:true})]);
    if (url.pathname === `/api/encryption-status/${A}`) return {online:true,will_encrypt:false};
  });
  const {items} = await f.api.api('devices'); assert.equal(items[0].encrypted,null); assert.equal(items[1].encrypted,null);
  assert.deepEqual(f.calls.map(call=>call.url.pathname),['/api/status']);
  assert.equal((await f.api.api(`devices/${A}/encryption-status`)).encrypted,false);
  assert.equal(items[0].encrypted,null,'explicit evidence must not mutate the ordinary snapshot');
});

for(const [reply,expected] of [[{online:true,will_encrypt:true},true],[{online:true,will_encrypt:false},false],[{online:false,will_encrypt:true},null],[{online:true,unknown:true,will_encrypt:false},null],[{online:true,will_encrypt:'false'},null],[{online:true},null]])test('explicit encryption endpoint preserves real boolean or unknown: '+JSON.stringify(reply),async()=>{
  const f=fixture(({url})=>{assert.equal(url.pathname,`/api/encryption-status/${A}`);return reply});
  assert.equal((await f.api.api(`devices/${A}/encryption-status`)).encrypted,expected);assert.equal(f.calls.length,1);
});

test('connection capabilities fail closed for missing health/recovery; no ownership claims',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : undefined);
  const s = await f.api.api('status'); assert.equal(s.engineAvailable,true); assert.equal(s.wifiAvailable,false);
  const connections = await f.api.api('connections'); assert.equal(connections.items[0].claimable,false); assert.equal(connections.items[0].ownerId,undefined); assert.equal(connections.singleAdministrator,true);
  const missing = fixture(({url}) => url.pathname === '/api/status' ? {devices:[]} : undefined);
  assert.equal((await missing.api.api('status')).engineAvailable,false); assert.equal((await missing.api.api('status')).wifiAvailable,false);
});

test('startup capabilities default to ready for missing or empty state and retain device reads while paused',async () => {
  for (const startup of [undefined,'',null,'ready','initializing','degraded']) {
    const ready = !startup || startup === 'ready';
    const f=fixture(({url})=>{
      if(url.pathname==='/api/status')return {...status([dev(A,{operations_available:true,liveMediaAvailable:true})]),
        ...(startup === undefined ? {} : {startup_state:startup}),encryption_available:true,
        connection_services:['usb','wifi'].map(connection=>({connection,health:'healthy',recovery:'idle'}))};
      if(url.pathname.startsWith('/api/encryption-status/'))assert.fail('ordinary device reads must not depend on the encryption service');
    });
    const value=await f.api.api('status');
    assert.equal(value.startupState,startup||'ready');
    for(const field of ['engineAvailable','encryptionAvailable','restoreAvailable','wifiAvailable'])assert.equal(value[field],ready,field);
    assert.equal(value.usb.available,ready);assert.equal(value.wifi.available,ready);
    const {items}=await f.api.api('devices');assert.equal(items.length,1);assert.equal(items[0].id,A);
    assert.equal(items[0].deviceOverviewAvailable,true);assert.equal(items[0].connected,true);
    assert.equal(items[0].operationsAvailable,ready);assert.equal(items[0].usbEncryptionReady,ready);
    assert.equal(items[0].encrypted,null);
    const connections=await f.api.api('connections');assert.equal(connections.items[0].id,A);assert.equal(connections.usb.available,ready);
    const settings=await f.api.api(`devices/${A}/settings`);assert.equal(settings.storage.nativePath,'/share/Backups');
    assert.ok(f.calls.every(call=>call.options.method==='GET'));
  }
});

test('startup capabilities recover from a later ready snapshot without retaining paused flags',async () => {
  let startup_state='initializing';
  const f=fixture(({url})=>url.pathname==='/api/status'?{...status([dev()]),startup_state,encryption_available:true}:undefined);
  for(const state of ['initializing','degraded','ready']){
    startup_state=state;const value=await f.api.api('status');assert.equal(value.startupState,state);
    assert.equal(value.engineAvailable,state==='ready');assert.equal(value.encryptionAvailable,state==='ready');assert.equal(value.restoreAvailable,state==='ready');
  }
});

test('connection service recovery stages remain explicit and never advertise a usable endpoint',async () => {
  for (const recovery of ['waiting_busy','restarting','backoff','manual_required']) {
    const service={connection:'usb',health:'unhealthy',recovery,error_code:'private_diagnostic'};
    const f=fixture(({url})=>url.pathname==='/api/status'?{devices:[],connection_services:[service]}:undefined);
    const value=await f.api.api('status');assert.equal(value.engineAvailable,false);assert.equal(value.usb.available,false);
    assert.deepEqual(value.connection_services,[service]);assert.equal(value.usb.recovery,recovery);
  }
});

test('HTTP/auth/experimental errors and business errors propagate without success wrapping',async () => {
  for (const code of [401,403,409,500,503]) {
    const f = fixture(() => response({error:'Native failure',error_code:'specific_failure'},code));
    await assert.rejects(f.api.api('status'),e => e.status === code && e.code === 'specific_failure' && e.message === 'Native failure');
  }
  const invalid = fixture(() => new Response('<html>login</html>',{status:200}));
  await assert.rejects(invalid.api.api('status'),errorStatus(502));
  const plain = fixture(() => new Response('Forbidden',{status:403}));
  await assert.rejects(plain.api.api('status'),errorStatus(403));
  const business = fixture(() => ({ok:false,reason:'disk not writable'}));
  await assert.rejects(business.api.api('status'),e => e.status === 409 && e.message === 'disk not writable');
});

test('cancelled/timeout/network requests remain errors',async () => {
  const f = fixture(); const controller = new AbortController(); controller.abort();
  await assert.rejects(f.api.api('devices',{signal:controller.signal}),e => e.code === 'aborted'); assert.equal(f.calls.length,0);
  const slow = fixture(({options}) => new Promise((resolve,reject) => options.signal.addEventListener('abort',() => reject(new DOMException('Aborted','AbortError')))));
  await assert.rejects(slow.api.api('devices',{timeoutMs:5}),e => e.code === 'aborted');
  const failed = fixture(() => { throw new TypeError('socket failed'); });
  await assert.rejects(failed.api.api('devices'),e => e.status === 0 && e.code === 'network_error');
});

for (const mode of ['auto','usb','network',undefined,null,'']) test('device connection mode reads and writes independently: '+String(mode), async () => {
  const configs = new Map([[A,config({connection_mode:mode})],[B,config({udid:B,connection_mode:'network'})]]);
  const f=fixture(({url,body})=>{
    const id=url.pathname.split('/').at(-1);
    if(url.pathname.startsWith('/api/webui-config/'))return configs.get(id);
    if(url.pathname.startsWith('/api/save-config/')){Object.assign(configs.get(id),body);return {ok:true};}
  });
  await f.api.openSession();const before=await f.api.api(`devices/${A}/settings`), expected=mode||'auto';
  assert.equal(before.connectionMode,expected);assert.equal(before.schedule.transport,'auto');
  const saved=await f.api.mutate(`devices/${A}/settings`,{connectionMode:mode},'PUT');
  assert.equal(saved.connectionMode,expected);assert.deepEqual(saved.schedule,before.schedule);assert.deepEqual(saved.storage,before.storage);
  assert.deepEqual(f.calls.filter(c=>c.options.method!=='GET').map(c=>[c.url.pathname,c.body]),[[`/api/save-config/${A}`,{connection_mode:expected}]]);
  assert.equal((await f.api.api(`devices/${B}/settings`)).connectionMode,'network');
});
test('illegal connection mode never performs I/O or silently reads as Automatic', async () => {
  for(const mode of ['wifi','USB',' auto',' ',0,false,{},[],['usb']]) {
    const f=fixture(({url})=>url.pathname===`/api/webui-config/${A}`?config({connection_mode:mode}):undefined);
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{connectionMode:mode},'PUT'),e=>e.code==='invalid_connection_mode');assert.equal(f.calls.length,0);
    await assert.rejects(f.api.api(`devices/${A}/settings`),e=>e.code==='invalid_connection_mode');assert.ok(f.calls.every(c=>c.options.method==='GET'));
  }
});
test('connection mode requires matching readback; rejected, lost and malformed reads never succeed or repeat writes', async () => {
  for(const failure of ['busy','mismatch','invalid','readback']) {
    let posted=false;const f=fixture(({url})=>{
      if(url.pathname===`/api/save-config/${A}`){posted=true;return failure==='busy'?response({error:'busy',code:'connection_mode_busy'},409):{ok:true};}
      if(url.pathname===`/api/webui-config/${A}`){if(posted&&failure==='readback')throw new Error('synthetic readback offline');return config({connection_mode:posted&&failure==='invalid'?'wifi':'auto'});}
    });
    await f.api.openSession();await assert.rejects(f.api.mutate(`devices/${A}/settings`,{connectionMode:'usb'},'PUT'));
    assert.equal(f.calls.filter(c=>c.options.method==='POST').length,1);
  }
});

test('settings expose native-safe scheduling values; saving storage uses check-dir then merge save-config',async () => {
  let cfg = config();
  const f = fixture(({url,body}) => {
    if (url.pathname === `/api/webui-config/${A}`) return cfg;
    if (url.pathname === '/api/check-dir') return {ok:true};
    if (url.pathname === `/api/save-config/${A}`) { cfg = {...cfg,...body}; return {message:'saved'}; }
  });
  await f.api.openSession(); const s = await f.api.api(`devices/${A}/settings`);
  assert.equal(s.storage.label,'/share/Backups'); assert.equal(s.backupPolicy,'latest'); assert.equal(s.retention,2);
  assert.deepEqual(s.schedule,{enabled:false,transport:'auto',windowMinutes:null,lastBackupAt:null,native:{startTime:'18:00',endTime:'06:00',intervalHours:24,minBatteryLevel:20,onlyWhenCharging:true}});
  const {lastBackupAt,...writableSchedule}=s.schedule;
  const saved = await f.api.mutate(`devices/${A}/settings`,{storage:{rootId:'/share/Backups',relativePath:'Phone',label:'UI-only label'},backupPolicy:s.backupPolicy,retention:s.retention,schedule:{...writableSchedule,enabled:true}},'PUT');
  assert.equal(saved.storage.nativePath,'/share/Backups/Phone'); assert.equal(saved.schedule.enabled,true);
  assert.deepEqual(f.calls.filter(c => c.options.method === 'POST').map(c => [c.url.pathname,c.body]),[
    ['/api/check-dir',{path:'/share/Backups/Phone'}],[`/api/save-config/${A}`,{start_time:'18:00',end_time:'06:00',backup_interval:24,min_battery_level:20,only_when_charging:true,auto_backup_enabled:true,backup_directory:'/share/Backups/Phone',device_folder:true}]
  ]);
});

test('settings preserve portable configuration sync errors without adding an empty field',async () => {
  for (const message of [undefined,'',null,42,'设备设置已保存，但备份目录内的迁移配置未能同步。']) {
    const f = fixture(({url}) => url.pathname === `/api/webui-config/${A}` ? config({portable_config_error:message}) : undefined);
    const settings = await f.api.api(`devices/${A}/settings`);
    if (typeof message === 'string' && message) assert.equal(settings.native.portableConfigError,message);
    else assert.equal(Object.hasOwn(settings.native,'portableConfigError'),false);
    assert.ok(f.calls.every(call => call.options.method === 'GET'));
  }
});

test('unsupported settings never silently drop fields or perform any mutation',async () => {
  const f = fixture(); await f.api.openSession(); const s = await f.api.api(`devices/${A}/settings`);
  for (const body of [{backupPolicy:'history'}, {retention:3},{schedule:{native:s.schedule.native,transport:'usb'}},{schedule:{windowMinutes:480}},{schedule:{native:{unknown:0}}},{schedule:{enabled:'yes'}},{extra:true}]) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,body,'PUT'),e => [400,501].includes(e.status));
  }
  assert.equal(f.calls.filter(c => c.options.method !== 'GET').length,0);
});

test('schedule LastBackup comes only from cfg.last_backup, keeps offsets and never fabricates missing dates',async()=>{
  for(const last of [at(1),'2026-03-08T01:30:00-05:00',undefined,null,'','not-a-date','0001-01-01T00:00:00Z',123]){
    const f=fixture(({url})=>url.pathname===`/api/webui-config/${A}`?config({last_backup:last,last_backup_at:at(2)}):undefined),settings=await f.api.api(`devices/${A}/settings`);
    assert.equal(settings.schedule.lastBackupAt,typeof last==='string'&&['2026-03-08T01:30:00-05:00',at(1)].includes(last)?last:null);
    assert.ok(f.calls.every(call=>call.options.method==='GET'));
  }
});
test('schedule LastBackup is read-only evidence, not a writable protocol field',async()=>{
  const f=fixture();await f.api.openSession();await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:{lastBackupAt:at(1)}},'PUT'),errorStatus(501));assert.ok(f.calls.every(call=>call.options.method==='GET'));
});
for(const [startTime,endTime] of [['00:00','00:00'],['01:00','06:00'],['22:00','06:00'],['23:59','00:01']])test('schedule time-window pair reaches one atomic native save: '+startTime+'–'+endTime,async()=>{
  const original=config({last_backup:at(1)});let cfg=structuredClone(original);
  const f=fixture(({url,body})=>{if(url.pathname===`/api/webui-config/${A}`)return cfg;if(url.pathname===`/api/save-config/${A}`){assert.deepEqual(body,{start_time:startTime,end_time:endTime});cfg={...cfg,...body};return {message:'saved'}}});
  await f.api.openSession();const value=await f.api.mutate(`devices/${A}/settings`,{schedule:{native:{startTime,endTime}}},'PUT');
  assert.deepEqual(cfg,{...original,start_time:startTime,end_time:endTime});assert.equal(value.schedule.lastBackupAt,at(1));assert.equal(value.schedule.native.startTime,startTime);assert.equal(value.schedule.native.endTime,endTime);
  assert.deepEqual(f.calls.filter(call=>call.options.method!=='GET').map(call=>call.url.pathname),[`/api/save-config/${A}`]);
});

test('native schedule edits map each supplied field exactly and preserve all omitted config values',async () => {
  for (const [key,field,value] of [
    ['startTime','start_time','00:00'],['startTime','start_time','23:59'],
    ['endTime','end_time','00:00'],['endTime','end_time','23:59'],
    ['intervalHours','backup_interval',1],['intervalHours','backup_interval',720],
    ['minBatteryLevel','min_battery_level',0],['minBatteryLevel','min_battery_level',100],
    ['onlyWhenCharging','only_when_charging',false],['onlyWhenCharging','only_when_charging',true]
  ]) {
    const original = config(); let cfg = original;
    const f = fixture(({url,body,options}) => {
      if (url.pathname === `/api/webui-config/${A}`) return cfg;
      if (url.pathname === `/api/save-config/${A}`) {
        assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
        assert.deepEqual(body,{[field]:value}); cfg = {...cfg,...body}; return {message:'saved'};
      }
    });
    await f.api.openSession();
    const saved = await f.api.mutate(`devices/${A}/settings`,{schedule:{native:{[key]:value}}},'PUT');
    assert.deepEqual(cfg,{...original,[field]:value});
    assert.deepEqual(saved.schedule.native,{
      startTime:cfg.start_time,endTime:cfg.end_time,intervalHours:cfg.backup_interval,
      minBatteryLevel:cfg.min_battery_level,onlyWhenCharging:cfg.only_when_charging
    });
    assert.equal(saved.schedule.enabled,false); assert.equal(saved.schedule.transport,'auto'); assert.equal(saved.schedule.windowMinutes,null);
    assert.deepEqual(f.calls.filter(c => c.options.method !== 'GET').map(c => c.url.pathname),[`/api/save-config/${A}`]);
    assert.ok(!f.calls.some(c => c.url.pathname.includes('backup-history')));
  }
});

test('omitted native schedule fields never overwrite newer backend values or change history',async () => {
  for (const body of [{},{schedule:{}},{schedule:{native:{}}},{schedule:{transport:'auto',windowMinutes:null}},{schedule:{enabled:true}}]) {
    const original = config(); let cfg = original;
    const f = fixture(({url,body:patch}) => {
      if (url.pathname === `/api/webui-config/${A}`) return cfg;
      if (url.pathname === `/api/save-config/${A}`) {
        assert.deepEqual(patch,body.schedule?.enabled === true ? {auto_backup_enabled:true} : {});
        // Another writer changed the native schedule after loadSettings.
        cfg = {...cfg,start_time:'19:15',end_time:'07:45',backup_interval:48,...patch}; return {message:'saved'};
      }
    });
    await f.api.openSession(); const saved = await f.api.mutate(`devices/${A}/settings`,body,'PUT');
    assert.equal(saved.schedule.native.startTime,'19:15'); assert.equal(saved.schedule.native.endTime,'07:45');
    assert.equal(saved.schedule.native.intervalHours,48); assert.deepEqual(cfg.history,original.history);
    assert.ok(!f.calls.some(c => c.url.pathname.includes('backup-history')));
  }
});

test('native schedule validation rejects invalid clocks, noninteger ranges, booleans and unknown fields before mutation',async () => {
  const f = fixture(); await f.api.openSession();
  const badClock = ['', '9:00','09:0','24:00','23:60','-1:00','00:00:00',' 09:00','09:00 ','09:00\n','９:00',900,null,true,undefined,{},[]];
  const badInteger = [1.5,'24',null,true,false,undefined,NaN,Infinity,-Infinity,{},[]];
  for (const [key,values] of [
    ['startTime',badClock],['endTime',badClock],
    ['intervalHours',[0,-1,721,...badInteger]],['minBatteryLevel',[-1,101,...badInteger]],
    ['onlyWhenCharging',[0,1,'true','false','',null,undefined,{},[]]]
  ]) for (const value of values) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:{native:{[key]:value}}},'PUT'),errorStatus(400),`${key}: ${String(value)}`);
  }
  for (const value of [null,[],true,'18:00',undefined]) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:{native:value}},'PUT'),errorStatus(400));
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:value},'PUT'),errorStatus(400));
  }
  for (const native of [{start_time:'18:00'},{windowMinutes:480},{transport:'usb'},{startTime:'18:00',extra:true}]) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:{native}},'PUT'),errorStatus(501));
  }
  for (const schedule of [{transport:'usb'},{transport:'wifi'},{transport:null},{transport:undefined},{windowMinutes:0},{windowMinutes:'480'},{windowMinutes:undefined}]) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule},'PUT'),errorStatus(501));
  }
  assert.equal(f.calls.filter(c => c.options.method !== 'GET').length,0);
});

test('editable flags advertise adapter support without replacing backend admission',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === `/api/webui-config/${A}`) return config({history_policy_pending:true});
    if (url.pathname === '/api/status') return status([dev()]);
  });
  const settings = await f.api.api(`devices/${A}/settings`);
  assert.deepEqual(settings.native,{historyPolicyPending:true,scheduleEditable:true,historyPolicyEditable:true});
  for (const operations of [unsupportedOperations,(await f.api.openSession()).unsupportedOperations,(await f.api.api('status')).unsupportedOperations]) {
    assert.ok(!operations.includes('history-policy-edit'));
    for (const action of ['history-policy-status','history-policy-preview','history-policy','history-policy-retry']) assert.ok(!operations.includes(action));
    assert.ok(operations.includes('schedule-transport-window'));
  }
});

test('history policy status returns the unmodified summary and admission flags using only GET',async () => {
  const summary = {udid:A,policy:{enabled:true,count:2},policy_operation:{id:'policy-run',state:'interrupted',settings_saved:true,cleanup_state:'pending'},
    can_edit_policy:false,can_retry_policy:true,busy:false,phase:'ready',points:[{id:P}],total:1,next_offset:0,
    unavailable_stores:['store-unavailable'],current_source:{kind:'point',point_id:P,available:false},storage:{ready:false},logical_bytes:50,bytes_known:false};
  const f = fixture(({url}) => url.pathname === `/api/backup-history/${A}` ? summary : undefined);
  assert.deepEqual(await f.api.api(`devices/${A}/history-policy-status`),summary);
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[['GET',`/api/backup-history/${A}`,'',undefined]]);
});

test('history policy preview uses CSRF and exact policy only; preview never confirms or saves',async () => {
  const result = {token:P,preview:{policy:{enabled:true,count:1},stores:[]},affected_count:0};
  const f = fixture(({url,options}) => {
    if (url.pathname === `/api/backup-history/${A}/policy-preview`) {
      assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf); return result;
    }
  });
  await f.api.openSession();
  for (const policy of [{enabled:true,count:1},{enabled:false,count:365}]) {
    assert.deepEqual(await f.api.mutate(`devices/${A}/history-policy-preview`,{policy}),result);
  }
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),[
    ['POST',`/api/backup-history/${A}/policy-preview`,{policy:{enabled:true,count:1}}],
    ['POST',`/api/backup-history/${A}/policy-preview`,{policy:{enabled:false,count:365}}]
  ]);
});

test('history policy confirmation sends the explicit preview token and preserves the pending 202 operation',async () => {
  const policy = {enabled:true,count:3}, token = P;
  const accepted = {policy,operation:{id:'policy-run',state:'running',settings_saved:true,cleanup_state:'pending',phase:'cleanup'}};
  const f = fixture(({url,body,options}) => {
    if (url.pathname === `/api/backup-history/${A}/policy-preview`) return {token,preview:{policy,stores:[]},affected_count:0};
    if (url.pathname === `/api/backup-history/${A}/policy`) {
      assert.deepEqual(body,{policy,token}); assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf); return response(accepted,202);
    }
  });
  await f.api.openSession(); const preview = await f.api.mutate(`devices/${A}/history-policy-preview`,{policy});
  assert.equal(f.calls.length,2);
  const result = await f.api.mutate(`devices/${A}/history-policy`,{policy,token:preview.token},'PUT');
  assert.deepEqual(result,accepted); assert.equal(result.operation.state,'running'); assert.equal(result.operation.cleanup_state,'pending');
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname]),[
    ['POST',`/api/backup-history/${A}/policy-preview`],['PUT',`/api/backup-history/${A}/policy`]
  ]);
});

test('history policy retry sends only an empty body and preserves its pending 202 operation',async () => {
  const accepted = {policy:{enabled:false,count:2},operation:{id:'retry-run',state:'running',settings_saved:true,cleanup_state:'pending'}};
  const f = fixture(({url,options,body}) => {
    if (url.pathname === `/api/backup-history/${A}/policy-retry`) {
      assert.equal(options.method,'POST'); assert.deepEqual(body,{}); assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
      return response(accepted,202);
    }
  });
  await f.api.openSession();
  assert.deepEqual(await f.api.mutate(`devices/${A}/history-policy-retry`,{}),accepted);
  assert.deepEqual(await f.api.api(`devices/${A}/history-policy-retry`,{method:'POST'}),accepted);
  assert.deepEqual(f.calls.slice(1).map(c => c.url.pathname),Array(2).fill(`/api/backup-history/${A}/policy-retry`));
});

test('all newly supported mutations require a real session CSRF before writing',async () => {
  const f = fixture(), policy = {enabled:true,count:2};
  for (const [action,method,body] of [
    ['history-policy-preview','POST',{policy}],['history-policy','PUT',{policy,token:P}],['history-policy-retry','POST',{}]
  ]) await assert.rejects(f.api.mutate(`devices/${A}/${action}`,body,method),e => e.status === 403 && e.code === 'csrf_required');
  assert.equal(f.calls.length,0);
  await assert.rejects(f.api.mutate(`devices/${A}/settings`,{schedule:{native:{minBatteryLevel:0}}},'PUT'),e => e.status === 403 && e.code === 'csrf_required');
  assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history policy routes strictly reject wrong methods, queries, GET bodies and direct backend paths',async () => {
  const f = fixture(), policy = {enabled:true,count:2};
  for (const [action,expected,body] of [
    ['history-policy-status','GET',undefined],['history-policy-preview','POST',{policy}],
    ['history-policy','PUT',{policy,token:P}],['history-policy-retry','POST',{}]
  ]) {
    for (const method of ['GET','POST','PUT','PATCH','DELETE','HEAD','OPTIONS']) {
      if (method !== expected) await assert.rejects(f.api.api(`devices/${A}/${action}`,{method}),errorStatus(501));
    }
    await assert.rejects(f.api.api(`devices/${A}/${action}?force=true`,{method:expected,body}),errorStatus(501));
    await assert.rejects(f.api.api(`devices/${'x'.repeat(129)}/${action}`,{method:expected,body}),errorStatus(400));
  }
  await assert.rejects(f.api.api(`devices/${A}/history-policy-status`,{body:{}}),errorStatus(400));
  for (const action of ['policy-preview','policy','policy-retry']) {
    await assert.rejects(f.api.mutate(`backup-history/${A}/${action}`,{policy,token:P},action === 'policy' ? 'PUT' : 'POST'),errorStatus(501));
  }
  assert.equal(f.calls.length,0);
});

test('history policy bodies require strict enabled/count types and reject every unknown field',async () => {
  const f = fixture(); await f.api.openSession();
  const invalidPolicies = [undefined,null,[],true,{}, {enabled:true},{count:2}];
  for (const enabled of [undefined,null,0,1,'true','false',{},[]]) invalidPolicies.push({enabled,count:2});
  for (const count of [undefined,null,false,true,0,-1,366,1.5,'2',NaN,Infinity,{},[]]) invalidPolicies.push({enabled:true,count});
  for (const [action,method] of [['history-policy-preview','POST'],['history-policy','PUT']]) {
    const token = action === 'history-policy' ? {token:P} : {};
    for (const policy of invalidPolicies) {
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{policy,...token},method),errorStatus(400));
    }
    for (const body of [null,[],true,'policy',{}]) await assert.rejects(f.api.mutate(`devices/${A}/${action}`,body,method),errorStatus(400));
    for (const body of [{policy:{enabled:true,count:2,extra:true},...token},{policy:{enabled:true,count:2},...token,force:true}]) {
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,body,method),errorStatus(501));
    }
  }
  await assert.rejects(f.api.mutate(`devices/${A}/history-policy-preview`,{policy:{enabled:true,count:2},token:P}),errorStatus(501));
  for (const body of [null,[],true,'retry']) await assert.rejects(f.api.mutate(`devices/${A}/history-policy-retry`,body),errorStatus(400));
  for (const body of [{policy:{enabled:true,count:2}},{token:P},{force:true}]) await assert.rejects(f.api.mutate(`devices/${A}/history-policy-retry`,body),errorStatus(501));
  assert.equal(f.calls.length,1);
});

test('history retention saves directly with a tokenless PUT and passes the settled 200 result through',async () => {
  const policy = {enabled:true,count:3};
  const saved = {policy,operation:{state:'succeeded',settings_saved:true,cleanup_state:'not_needed'}};
  const f = fixture(({url,body,options}) => {
    if (url.pathname === `/api/backup-history/${A}/policy`) {
      assert.equal(options.method,'PUT'); assert.deepEqual(body,{policy}); assert.equal(Object.hasOwn(body,'token'),false);
      assert.equal(options.headers['X-IPhoneBackup-CSRF'],meta.csrf); return response(saved,200);
    }
  });
  await f.api.openSession();
  assert.deepEqual(await f.api.mutate(`devices/${A}/history-policy`,{policy},'PUT'),saved);
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname]),[['PUT',`/api/backup-history/${A}/policy`]]);
  assert.equal(f.calls.some(c => c.url.pathname.endsWith('/policy-preview')),false,'saving the retention number never needs a preview');
  for (const body of [{policy,force:true},{policy:{...policy,extra:true}}]) await assert.rejects(f.api.mutate(`devices/${A}/history-policy`,body,'PUT'),errorStatus(501));
  assert.equal(f.calls.length,2);
});

test('an explicitly provided legacy preview token must still be a nonblank string',async () => {
  const policy = {enabled:true,count:2};
  const f = fixture(({url}) => url.pathname === `/api/backup-history/${A}/policy` ? {policy,operation:{state:'succeeded',settings_saved:true,cleanup_state:'not_needed'}} : undefined);
  await f.api.openSession();
  for (const token of [undefined,null,'',' ','\t\n',false,0,{},[]]) {
    await assert.rejects(f.api.mutate(`devices/${A}/history-policy`,{policy,token},'PUT'),errorStatus(400));
  }
  assert.equal(f.calls.length,1);
  await f.api.mutate(`devices/${A}/history-policy`,{policy,token:P},'PUT');
  assert.deepEqual(f.calls.at(-1).body,{policy,token:P});
});

test('ordinary settings saves still reject direct history changes, including after a preview',async () => {
  const policy = {enabled:true,count:3};
  const f = fixture(({url}) => url.pathname === `/api/backup-history/${A}/policy-preview` ? {token:P,preview:{policy,stores:[]},affected_count:0} : undefined);
  await f.api.openSession(); await f.api.mutate(`devices/${A}/history-policy-preview`,{policy});
  const before = f.calls.length;
  for (const body of [{backupPolicy:'history'},{retention:3},{backupPolicy:'history',retention:3,schedule:{native:{startTime:'01:00'}}},{policy,token:P},{backupPolicy:'history',token:P}]) {
    await assert.rejects(f.api.mutate(`devices/${A}/settings`,body,'PUT'),errorStatus(501));
  }
  assert.ok(f.calls.slice(before).every(c => c.options.method === 'GET' && !c.url.pathname.includes('backup-history')));
});

test('new schedule and history routes preserve HTTP failure status, message, code and operation details without retrying',async () => {
  const policy = {enabled:true,count:2};
  for (const [action,method,body,target] of [
    ['history-policy-status','GET',undefined,`backup-history/${A}`],
    ['history-policy-preview','POST',{policy},`backup-history/${A}/policy-preview`],
    ['history-policy','PUT',{policy,token:P},`backup-history/${A}/policy`],
    ['history-policy-retry','POST',{},`backup-history/${A}/policy-retry`],
    ['settings','PUT',{schedule:{native:{intervalHours:48}}},`save-config/${A}`]
  ]) for (const statusCode of [400,401,403,409,500,503]) {
    const failure = {error:'Native admission failure',code:'native_failure',guidance:'Refresh status',operation:{state:'failed',cleanup_state:'pending'}};
    const f = fixture(({url}) => url.pathname === `/api/${target}` ? response(failure,statusCode) : undefined);
    await f.api.openSession();
    await assert.rejects(f.api.api(`devices/${A}/${action}`,{method,body}),error => {
      assert.ok(error instanceof APIError); assert.equal(error.status,statusCode); assert.equal(error.message,failure.error);
      assert.equal(error.code,failure.code); assert.deepEqual(error.details,failure); return true;
    });
    assert.equal(f.calls.filter(c => c.url.pathname === `/api/${target}`).length,1);
    assert.equal(f.calls.filter(c => c.options.method !== 'GET').length,method === 'GET' ? 0 : 1);
  }
});

test('prepare-storage prepares only the configured device directory, never changes runtime storage',async () => {
  const f = fixture(({url,options,body}) => {
    if(url.pathname === '/api/directories' && options.method === 'POST') {
      assert.deepEqual(body,{device_id:A,expected_path:'/share/Backups'});
      return {ok:true,path:'/share/Backups'};
    }
  });
  await f.api.openSession(); const s = await f.api.mutate(`devices/${A}/prepare-storage`,{expectedPath:'/share/Backups'});
  assert.equal(s.storage.nativePath,'/share/Backups');
  assert.deepEqual(f.calls.filter(c => c.options.method === 'POST').map(c => c.url.pathname),['/api/directories']);
  assert.ok(!f.calls.some(c => c.url.pathname === '/api/storage'));
});

test('prepare-storage refuses changed selections and unconfirmed directory responses',async () => {
  const f=fixture();await f.api.openSession();
  await assert.rejects(f.api.mutate(`devices/${A}/prepare-storage`,{expectedPath:'/share/Old'}),e=>e.code==='storage_selection_changed');
  assert.equal(f.calls.filter(c=>c.options.method==='POST').length,0);
  for(const response of [{ok:true,path:'/share/Other'},{path:'/share/Backups'},{ok:false,reason:'不可写'}]) {
    const g=fixture(({url,options})=>url.pathname==='/api/directories'&&options.method==='POST'?response:undefined);
    await g.api.openSession();await assert.rejects(g.api.mutate(`devices/${A}/prepare-storage`));
  }
});

test('ordinary backup directory changes and same-path saves still check writes without storage or restart requests',async () => {
  let cfg=config();const original=config();
  const f=fixture(({url,body})=>{
    if(url.pathname===`/api/webui-config/${A}`)return cfg;
    if(url.pathname==='/api/check-dir')return {ok:true};
    if(url.pathname===`/api/save-config/${A}`){cfg={...cfg,...body};return {message:'saved'};}
  });
  await f.api.openSession();
  const roots=await f.api.api('authorized-roots');assert.equal(roots.items[0].writeAccessVerified,false);
  for(const relativePath of ['Phone','Phone']) {
    const start=f.calls.length;
    const saved=await f.api.mutate(`devices/${A}/settings`,{storage:{rootId:roots.items[0].id,relativePath}},'PUT');
    assert.equal(saved.storage.nativePath,'/share/Backups/Phone');
    assert.deepEqual(f.calls.slice(start).filter(c=>c.options.method!=='GET').map(c=>[c.url.pathname,c.body]),[
      ['/api/check-dir',{path:'/share/Backups/Phone'}],[`/api/save-config/${A}`,{backup_directory:'/share/Backups/Phone',device_folder:true}]
    ]);
    assert.deepEqual(cfg,{...original,backup_directory:'/share/Backups/Phone',device_folder:true});
  }
  assert.ok(!f.calls.some(c=>/storage|restart|reboot|pair|backup-start/.test(c.url.pathname)));
});

test('unwritable check-dir stops save-config and reports real error',async () => {
  const f = fixture(({url}) => url.pathname === '/api/check-dir' ? {ok:false,reason:'read only'} : undefined);
  await f.api.openSession(); await assert.rejects(f.api.mutate(`devices/${A}/settings`,{storage:{rootId:'/share/Backups',relativePath:'Phone'}},'PUT'),errorStatus(409));
  assert.ok(!f.calls.some(c => c.url.pathname.includes('save-config')));
});

test('directory roots, browsing and creation use native directories and validate containment',async () => {
  const f = fixture(({url,options,body}) => {
    if (url.pathname === '/api/directories' && options.method === 'POST') { assert.deepEqual(body,{path:'/share/Backups',name:'New'}); return response({path:'/share/Backups/New'},201); }
    if (url.pathname === '/api/directories' && url.searchParams.has('path')) return {path:'/share/Backups',parent:'',directories:[{name:'Phone',path:'/share/Backups/Phone'}]};
  });
  const roots = await f.api.api('authorized-roots'); assert.equal(roots.items[0].id,'/share/Backups'); assert.equal(roots.items[0].writeAccessVerified,false);
  assert.deepEqual(await f.api.api('browse?rootId=%2Fshare%2FBackups&path='),{path:'',parent:'',items:[{name:'Phone',path:'Phone'}]});
  await f.api.openSession(); await f.api.mutate('folders',{rootId:'/share/Backups',path:'',name:'New'});
  await assert.rejects(f.api.api('browse?rootId=%2Fshare%2FBackups&path=..%2Fescape'),errorStatus(400));
  await assert.rejects(f.api.mutate('folders',{rootId:'/etc',path:'',name:'New'}),errorStatus(409));
});

test('browsing a saved QTS device folder sends its complete path without write requests',async()=>{
  const root='/share/CACHEDEV4_DATA/downloads',path=root+'/iOSBackup/iPhone16PM';
  const f=fixture(({url})=>{
    if(url.pathname==='/api/directories'){
      if(!url.searchParams.has('path'))return {directories:[{name:'下载',path:root}]};
      assert.equal(url.searchParams.get('path'),path);
      return {path,parent:root+'/iOSBackup',directories:[]};
    }
    if(url.pathname===`/api/webui-config/${A}`)return config({backup_directory:path});
  });
  const current=await f.api.api(`devices/${A}/settings`);
  assert.equal(current.storage.nativePath,path);
  assert.equal(current.storage.displayLabel,'下载/iOSBackup/iPhone16PM');
  assert.deepEqual(await f.api.api('browse?'+new URLSearchParams({rootId:current.storage.rootId,path:current.storage.relativePath})),{path:'iOSBackup/iPhone16PM',parent:'iOSBackup',items:[]});
  assert.ok(f.calls.every(c=>c.options.method==='GET'));
});

test('QTS shared names are display-only and never replace canonical storage paths',async () => {
  const disk='/share/CACHEDEV4_DATA/downloads', name='下载 & 家庭资料';
  let cfg=config({backup_directory:disk+'/手机备份'});
  const f=fixture(({url,options,body})=>{
    if(url.pathname==='/api/directories')return {directories:[{name,path:disk}]};
    if(url.pathname===`/api/webui-config/${A}`)return cfg;
    if(url.pathname==='/api/check-dir'){assert.equal(body.path,disk+'/新目录');return {ok:true};}
    if(url.pathname===`/api/save-config/${A}`){cfg={...cfg,...body};return {message:'saved'};}
  });
  const roots=await f.api.api('authorized-roots');
  assert.equal(roots.items[0].displayLabel,name);assert.equal(roots.items[0].id,disk);assert.equal(roots.items[0].label,disk);
  const current=await f.api.api(`devices/${A}/settings`);
  assert.equal(current.storage.displayLabel,name+'/手机备份');assert.equal(current.storage.label,disk+'/手机备份');
  await f.api.openSession();
  const saved=await f.api.mutate(`devices/${A}/settings`,{storage:{rootId:disk,relativePath:'新目录',label:'任意显示文本',displayLabel:'假的显示路径'}},'PUT');
  assert.equal(saved.storage.nativePath,disk+'/新目录');assert.equal(saved.storage.displayLabel,name+'/新目录');
  assert.deepEqual(f.calls.find(c=>c.url.pathname===`/api/save-config/${A}`).body,{backup_directory:disk+'/新目录',device_folder:true});
});

test('the saved location names the storage pool that holds its shared folder',async () => {
  const disk='/share/CACHEDEV4_DATA/Backup';
  for(const [volume,expected] of [[{id:'/share/CACHEDEV4_DATA',name:'HDD',disks:['Model']},'HDD / Backup/iPhone'],[{id:'/share/CACHEDEV4_DATA',disks:['Model']},'Backup/iPhone'],[undefined,'Backup/iPhone']]){
    const f=fixture(({url})=>{
      if(url.pathname==='/api/directories')return {directories:[{name:'Backup',path:disk,...(volume?{volume}:{})}]};
      if(url.pathname===`/api/webui-config/${A}`)return config({backup_directory:disk+'/iPhone'});
    });
    const current=await f.api.api(`devices/${A}/settings`);
    assert.equal(current.storage.displayLabel,expected);assert.equal(current.storage.nativePath,disk+'/iPhone');assert.equal(current.storage.rootId,disk);
  }
});

test('shared folder roots carry the volume and disks reported by the NAS, and drop malformed ones',async () => {
  const volume={id:'/share/CACHEDEV4_DATA',name:'HDD',disks:['WUH721816ALE6L4'],media_type:'hdd',total_bytes:16000,free_bytes:4000};
  const f=fixture(({url})=>url.pathname==='/api/directories'?{directories:[
    {name:'Backup',path:'/share/CACHEDEV4_DATA/Backup',volume},
    {name:'Photo',path:'/share/CACHEDEV2_DATA/Photo',volume:{id:'/share/CACHEDEV2_DATA',disks:['HUS728T8TALE6L4',7,''],total_bytes:-1}},
    {name:'USB',path:'/share/USB',volume:{id:'/share/USB',name:'',disks:'sdz'}},
    {name:'Web',path:'/share/Web',volume:{name:'no id'}},
    {name:'Plain',path:'/share/Plain'},
  ]}:undefined);
  const items=(await f.api.api('authorized-roots')).items;
  assert.deepEqual(items[0].volume,{id:'/share/CACHEDEV4_DATA',name:'HDD',disks:['WUH721816ALE6L4'],mediaType:'hdd',totalBytes:16000,freeBytes:4000});
  assert.deepEqual(items[1].volume,{id:'/share/CACHEDEV2_DATA',name:'',disks:['HUS728T8TALE6L4'],mediaType:'',totalBytes:0,freeBytes:0});
  for(const item of items.slice(2))assert.ok(!('volume' in item),item.name);
});

test('shared folder media types accept only explicit supported evidence and never guess from the name',async()=>{
  for(const type of ['ssd','hdd','mixed','',undefined,'SSD',0,{},'<svg onload=bad()>']){
    const f=fixture(({url})=>url.pathname==='/api/directories'?{directories:[{name:'Backup',path:'/share/Backup',volume:{id:'/share/volume',name:'SSD HDD',disks:['NVMe model'],media_type:type}}]}:undefined);
    const {items}=await f.api.api('authorized-roots');
    assert.equal(items[0].volume.mediaType,['ssd','hdd','mixed'].includes(type)?type:'');
  }
});

test('backup points page completely, preserve IDs and never turn missing sources into successful backups',async () => {
  const points = Array.from({length:103},(_,n) => ({id:n.toString(16).padStart(32,'0'),udid:A,state:'normal',completed_at:at(n),committed_at:at(n),bytes:50,bytes_known:n !== 0,encryption:'unknown',completion_unknown:n === 0}));
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname === `/api/backup-history/${A}`) { const offset = +url.searchParams.get('offset'); return {points:points.slice(offset,offset+100),total:103,next_offset:offset === 0 ? 100 : 0,policy:{enabled:true,count:2},current_source:{kind:'point',point_id:points[102].id,available:true},unavailable_stores:[]}; }
  });
  const first = await f.api.api('backups'); assert.equal(first.items.length,103); assert.equal(first.items[0].id,points[0].id);
  assert.equal(first.items[0].createdAt,null); assert.equal(first.items[0].size,null); assert.equal(first.items[0].encrypted,null); assert.equal(first.items[0].contentAvailable,false);
  assert.equal(first.items.filter(b => b.current).length,1);
  assert.ok(first.items.every(b => b.canDelete === false)); // Legacy records without admission evidence fail closed.
  assert.equal((await f.api.api(`backups/${points[102].id}`)).id,points[102].id);
  assert.equal((await f.api.api('backups')).items[0].id,first.items[0].id);
});

test('backup verification label reports only finished, current check evidence',async () => {
  const {backupVerificationLabel} = await import('../webui/js/backup-model.js');
  const load = async (deviceExtra,pointExtra,source) => {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(A,{last_backup_at:at(5),...deviceExtra})]);
      if (url.pathname === `/api/backup-history/${A}`) return {points:pointExtra ? [historyPoint(A,pointExtra)] : [],total:pointExtra ? 1 : 0,next_offset:0,current_source:source,policy:{enabled:!!pointExtra,count:2}};
    });
    return (await f.api.api('backups')).items;
  };
  const current = {kind:'current',available:true}, quick = {kind:'quick',state:'passed',freshness:'unknown',metadata_complete:true,manifest_complete:false};
  let [b] = await load({backup_check:quick},null,current);
  assert.deepEqual(b.check,{state:'passed',manifestComplete:false,reason:''}); assert.equal(backupVerificationLabel(b),'检查通过');
  [b] = await load({backup_check:{...quick,kind:'manifest',manifest_complete:true}},null,current);
  assert.equal(backupVerificationLabel(b),'文件清单已核对');
  [b] = await load({backup_check:{...quick,state:'issues',reason:'not_finished'}},null,current);
  assert.equal(b.check.reason,'not_finished'); assert.equal(backupVerificationLabel(b),'检查发现问题');
  [b] = await load({backup_check:{kind:'manifest',state:'running',last_completed:quick}},null,current);
  assert.equal(backupVerificationLabel(b),'检查通过');
  for (const check of [undefined,{...quick,freshness:'stale'},{kind:'quick',state:'unavailable',reason:'source_changed',freshness:'stale'},{kind:'quick',state:'running'}]) {
    [b] = await load({backup_check:check},null,current);
    assert.equal(b.check,null); assert.equal(backupVerificationLabel(b),'');
  }
  [b] = await load({},{check:{state:'passed',manifest_complete:false},review:{state:'issues',reason:'missing_objects'}});
  assert.equal(b.check.state,'issues'); assert.equal(backupVerificationLabel(b),'检查发现问题');
  [b] = await load({},{check:{state:'passed',manifest_complete:true},review:{}});
  assert.equal(backupVerificationLabel(b),'文件清单已核对');
});

test('latest refers only to a verified current source, not a task success or last-backup date',async () => {
  let available = false;
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{last_backup_at:at(5)})]);
    if (url.pathname.startsWith('/api/backup-history/')) return {points:[],total:0,next_offset:0,current_source:{kind:'current',available},policy:{enabled:false}};
  });
  assert.equal((await f.api.api('backups')).items.length,0); available = true;
  const first = (await f.api.api('backups')).items[0]; assert.equal(first.id,`latest:${A}`); assert.equal(first.createdAt,at(5)); assert.equal(first.size,null);
  assert.equal(first.canDelete,false); // Native current directories are not history-point deletion targets.
  assert.equal((await f.api.api('backups')).items[0].id,first.id);
});

test('a partial backups read keeps the readable devices when one store fails or never answers',async context => {
  context.mock.timers.enable({apis:['setTimeout']});
  const page = {points:[],total:0,next_offset:0,current_source:{kind:'current',available:true},policy:{enabled:false}};
  let mode = 'error', aborted = 0;
  const f = fixture(({url,options}) => {
    if (url.pathname === '/api/status') return status([dev(A,{last_backup_at:at(5)}),dev(B,{last_backup_at:at(6)})]);
    if (url.pathname === `/api/backup-history/${A}`) return page;
    if (url.pathname === `/api/backup-history/${B}`) {
      if (mode === 'error') return response({error:'store busy',error_code:'api.history_unavailable'},503);
      if (mode === 'missing') return response({error:'not found',error_code:'api.not_found'},404);
      if (mode === 'identity') return response({error:'expired'},401);
      return new Promise((_,reject) => options.signal.addEventListener('abort',() => { aborted++; reject(new DOMException('Aborted','AbortError')); },{once:true}));
    }
  });
  const settle = () => new Promise(resolve => setImmediate(resolve));
  await assert.rejects(f.api.api('backups'),errorStatus(503));
  let read = await f.api.api('backups',{partial:true});
  assert.deepEqual(read.items.map(item => item.id),[`latest:${A}`]); assert.deepEqual(read.unreadableDevices,[B]); assert.deepEqual(read.devicesWithoutHistory,[]);
  mode = 'missing'; read = await f.api.api('backups',{partial:true});
  assert.deepEqual(read.unreadableDevices,[]); assert.deepEqual(read.devicesWithoutHistory,[B]);
  assert.equal(Object.hasOwn(await f.api.api('backups'),'unreadableDevices'),false);
  mode = 'identity'; await assert.rejects(f.api.api('backups',{partial:true}),errorStatus(401));
  mode = 'hang'; let done = false; const slow = f.api.api('backups',{partial:true}).then(value => { done = true; return value; });
  for (let i = 0; i < 5; i++) await settle();
  assert.equal(done,false); context.mock.timers.tick(9999); await settle(); assert.equal(done,false);
  context.mock.timers.tick(1); read = await slow;
  assert.equal(aborted,1); assert.deepEqual(read.items.map(item => item.id),[`latest:${A}`]); assert.deepEqual(read.unreadableDevices,[B]);
});

test('incomplete/unavailable history and pagination drift fail explicitly',async () => {
  for (const page of [{points:[],total:0,next_offset:0,unavailable_stores:['store-1']},{points:[],total:5,next_offset:0},{points:[],total:0,next_offset:100}]) {
    const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : page);
    await assert.rejects(f.api.api('backups'),e => [409,502,503].includes(e.status));
  }
});

test('native pin and unpin require observed revisions and the server preview token, without hidden GETs or retries',async () => {
  const token = 'f'.repeat(32), path = historyPointPath(), preview = {token,revision:7,affected_count:1,points:[{id:P,completed_at:at(1)}]};
  const f = fixture(({url}) => url.pathname.endsWith('/pin-preview') ? preview : url.pathname.endsWith('/pin') ? {ok:true} : undefined);
  await f.api.openSession();
  await f.api.mutate(path + '/pin',{revision:7,pinned:true});
  assert.deepEqual(await f.api.mutate(path + '/pin-preview',{revision:7,pinned:false}),preview);
  await f.api.mutate(path + '/pin',{revision:7,pinned:false,token});
  assert.deepEqual(f.calls.slice(1).map(c => [c.url.pathname,c.url.search,c.body]),[
    [`/api/backup-point/${P}/pin`,`?udid=${A}`,{revision:7,pinned:true}],
    [`/api/backup-point/${P}/pin-preview`,`?udid=${A}`,{revision:7,pinned:false}],
    [`/api/backup-point/${P}/pin`,`?udid=${A}`,{revision:7,pinned:false,token}]]);
  assert.ok(f.calls.slice(1).every(c => c.options.headers['X-IPhoneBackup-CSRF'] === meta.csrf));
  const before = f.calls.length;
  for (const [action,body] of [['pin',{revision:7,pinned:false}],['pin',{revision:7,pinned:true,token}],['pin-preview',{revision:7,pinned:true}],
    ['pin',{revision:-1,pinned:true}],['pin',{revision:7,pinned:'true'}],['pin',{revision:7,pinned:false,token:'bad'}]])
    await assert.rejects(f.api.mutate(path + '/' + action,body),errorStatus(400));
  assert.equal(f.calls.length,before);
});

test('unpin preview rejects changed revisions, duplicate points, unsafe totals and unbound tokens',async () => {
  const good = {token:'f'.repeat(32),revision:7,affected_count:0,points:[]}; let payload;
  const f = fixture(({url}) => url.pathname.endsWith('/pin-preview') ? payload : undefined); await f.api.openSession();
  for (const extra of [{revision:8},{token:''},{points:null},{affected_count:-1},{affected_count:1},
    {affected_count:2,points:[{id:P,completed_at:at(1)},{id:P,completed_at:at(1)}]},
    {affected_count:1,points:[{id:'../x',completed_at:at(1)}]}]) {
    payload = {...good,...extra}; await assert.rejects(f.api.mutate(historyPointPath()+'/pin-preview',{revision:7,pinned:false}),errorStatus(502));
  }
});

test('history check uses actual manifest sessions and exact cancellation job IDs, not a full verification',async () => {
  const path = historyPointPath() + '/check', id = jobID(3), result = {id,saved:false,result:{kind:'manifest',state:'running'}};
  const f = fixture(({url,options}) => url.pathname.endsWith('/check') ? options.method === 'GET' ? result : {id} : undefined);
  await f.api.openSession(); await f.api.mutate(path,{revision:7,action:'start'});
  assert.deepEqual(await f.api.api(path),result); await f.api.mutate(path,{action:'cancel',id});
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[
    ['POST',`/api/backup-point/${P}/check`,`?udid=${A}`,{revision:7,action:'start'}],
    ['GET',`/api/backup-point/${P}/check`,`?udid=${A}`,undefined],
    ['POST',`/api/backup-point/${P}/check`,`?udid=${A}`,{action:'cancel',id}]]);
  const before=f.calls.length;
  for (const body of [{action:'full',revision:7},{action:'cancel',id:'wrong'},{action:'start',revision:0.5}]) await assert.rejects(f.api.mutate(path,body),errorStatus(400));
  await assert.rejects(f.api.mutate(path,{revision:7,action:'start',kind:'full'}),errorStatus(501));
  await assert.rejects(f.api.mutate(path,{revision:7,action:'start',depth:'full'}),errorStatus(400)); assert.equal(f.calls.length,before);
  await f.api.mutate(path,{revision:7,action:'start',depth:'content'});
  assert.deepEqual(f.calls.at(-1).body,{revision:7,action:'start',depth:'content'});
});

const exportHandle = (extra = {}) => ({id:'e'.repeat(32),point_id:P,udid:A,state:'ready',expires_at:new Date(Date.now()+300000).toISOString(),
  can_download:true,filename:'test-backup.tar',logical_bytes:50,bytes_known:true,bytes_sent:0,supports_resume:false,...extra});
test('history export exposes only its validated same-origin one-use URL, and supports read/cancel without binary JSON fetching',async () => {
  const path=historyPointPath()+'/exports', handle=exportHandle();
  const f = fixture(({url,options}) => url.pathname.includes('/backup-export/') || url.pathname.endsWith('/exports') ?
    {...handle,...(options.method === 'DELETE' ? {state:'cancelled',can_download:false} : {})} : undefined);
  await f.api.openSession(); const created=await f.api.mutate(path,{});
  assert.equal(created.download_url,`/api/backup-export/${handle.id}/download`);
  assert.equal((await f.api.api(path+'/'+handle.id)).id,handle.id);
  assert.equal((await f.api.mutate(path+'/'+handle.id,{},'DELETE')).download_url,null);
  assert.deepEqual(f.calls.slice(1).map(c=>[c.options.method,c.url.pathname,c.url.search,c.body]),[
    ['POST',`/api/backup-point/${P}/exports`,`?udid=${A}`,{}],['GET',`/api/backup-export/${handle.id}`,'',undefined],['DELETE',`/api/backup-export/${handle.id}`,'',{}]]);
  assert.equal(f.api.downloadURL('/api/tasks/x/download'),null);
  await assert.rejects(f.api.api(path+'/'+handle.id+'/download'),errorStatus(501));
});

test('history export rejects cross-device, cross-point, cross-handle and invalid state/byte responses',async () => {
  let payload; const f=fixture(({url})=>url.pathname.includes('/backup-export/')?payload:undefined);
  const path=historyPointPath()+'/exports/'+'e'.repeat(32);
  for (const extra of [{udid:B},{point_id:'f'.repeat(32)},{id:'f'.repeat(32)},{id:['e'.repeat(32)]},
    {supports_resume:true},{can_download:'true'},{bytes_sent:-1},{bytes_sent:'0'},{logical_bytes:-1},
    {state:'transferred'},{state:'invented'},{expires_at:at(1)},{filename:''}]) {
    payload=exportHandle(extra); await assert.rejects(f.api.api(path),errorStatus(502),JSON.stringify(extra));
  }
});

test('native history operations retain CSRF, ordinary 403 and conflict evidence without automatic mutation retries',async () => {
  for (const [action,body] of [['pin',{revision:7,pinned:true}],['pin-preview',{revision:7,pinned:false}],['check',{revision:7,action:'start'}],['exports',{}]]) {
    const f=fixture(({url})=>url.pathname.startsWith('/api/backup-point/')?response({code:'csrf_required',error:'denied'},403):undefined);
    const path=historyPointPath()+'/'+action;
    await assert.rejects(f.api.mutate(path,body),errorStatus(403)); assert.equal(f.calls.length,0);
    await f.api.openSession(); await assert.rejects(f.api.mutate(path,body),e=>e.status===403&&e.code==='csrf_required'); assert.equal(f.calls.length,2);
  }
});

test('history point GET returns the raw DTO and check/review evidence, isolated by device and point without status or jobs',async () => {
  const check = {state:'passed',scope:'manifest',metadata_complete:true,manifest_complete:true,records_checked:12,objects_checked:0,
    missing_objects:0,invalid_records:0,unsupported_records:0,checked_at:at(3)};
  const records = [historyPoint(A,{job_id:jobID(1),check,review:{...check,state:'unknown',scope:'full'},
    review_attempt:{...check,state:'failed',reason:'unavailable'},check_scope:'manifest',check_unavailable_reason:'busy',review_save_failed:true,
    day:'2026-11-29',timezone:'Asia/Shanghai',generation_id:'generation-1',manual:false,reason:'retained'}),
    historyPoint(B,{id:'e'.repeat(32),revision:0,bytes:0,encryption:'unencrypted',can_delete:false,in_use:true}),
    historyPoint('00008110-001234567890001E',{id:'0'.repeat(32),revision:Number.MAX_SAFE_INTEGER,bytes:Number.MAX_SAFE_INTEGER,encryption:'encrypted'})];
  const f = fixture(({url}) => records.find(p => url.pathname === `/api/backup-point/${p.id}` && url.searchParams.get('udid') === p.udid));
  for (const record of records) {
    const result = await f.api.api(historyPointPath(record.udid,record.id));
    assert.deepEqual(result,record);
    for (const invented of ['current','job','task','backupId','canDelete']) assert.equal(Object.hasOwn(result,invented),false,invented);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),
    records.map(p => ['GET',`/api/backup-point/${p.id}`,`?udid=${p.udid}`,undefined]));
});

test('history point GET preserves Go zero times, offsets, boolean false and unknown bytes without synthesizing values',async () => {
  const zero = '0001-01-01T00:00:00Z', offset = '2026-11-29T08:05:00+08:00';
  const records = [historyPoint(A,{completed_at:zero,committed_at:zero,completion_unknown:true,bytes_known:false,bytes:null,encryption:''}),
    historyPoint(A,{completed_at:offset,committed_at:'2026-11-29T00:05:00.123456789Z',state:'pending',bytes_known:false})];
  delete records[1].bytes;
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? payload : undefined);
  for (payload of records) assert.deepEqual(await f.api.api(historyPointPath()),payload);
  for (const key of ['can_delete','in_use','pinned','baseline','can_pin','can_check','can_export','completion_unknown','bytes_known']) {
    for (const value of [false,true]) {
      payload = historyPoint(A,{[key]:value}); assert.deepEqual(await f.api.api(historyPointPath()),payload,`${key}: ${value}`);
    }
  }
  assert.equal(f.calls.length,records.length+18); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point GET rejects invalid roots and never accepts an envelope instead of the raw point',async () => {
  const cases = [undefined,null,[],[historyPoint()],false,true,0,1,'','point',{}, {point:historyPoint()},{ok:true,point:historyPoint()}];
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? response(payload) : undefined);
  for (payload of cases) await assert.rejects(f.api.api(historyPointPath()),errorStatus(502),JSON.stringify(payload));
  assert.equal(f.calls.length,cases.length); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point GET rejects mismatched identity and malformed store IDs rather than trusting or rewriting them',async () => {
  const cases = [
    ...[undefined,null,false,0,[],{},'',P.toUpperCase(),'e'.repeat(32),`${P}\n`].map(id => ({id})),
    ...[undefined,null,false,0,[],{},'',B,A.toUpperCase(),`${A}\n`].map(udid => ({udid})),
    ...[undefined,null,false,0,[],{},'', 'd'.repeat(31),'d'.repeat(33),'D'.repeat(32),'g'.repeat(32),'latest:'+A,
      `${'d'.repeat(32)}\n`,['d'.repeat(32)]].map(store_id => ({store_id}))
  ];
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? payload : undefined);
  for (const extra of cases) {
    payload = historyPoint(A,extra); await assert.rejects(f.api.api(historyPointPath()),errorStatus(502),JSON.stringify(extra));
  }
  assert.equal(f.calls.length,cases.length); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point GET requires actual booleans for all nine admission and evidence flags',async () => {
  const values = [undefined,null,0,1,'true','false','',{},[]]; let payload;
  const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? payload : undefined);
  for (const key of ['can_delete','in_use','pinned','baseline','can_pin','can_check','can_export','completion_unknown','bytes_known']) {
    for (const value of values) {
      payload = historyPoint(A,{[key]:value});
      await assert.rejects(f.api.api(historyPointPath()),errorStatus(502),`${key}: ${String(value)}`);
    }
  }
  assert.equal(f.calls.length,9*values.length); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point GET rejects unsafe revision and known bytes, with zero and MAX_SAFE_INTEGER accepted',async () => {
  const invalid = [undefined,null,false,true,-1,0.5,'0','7',Number.MAX_SAFE_INTEGER+1,NaN,Infinity,-Infinity,{},[]];
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? payload : undefined);
  for (const key of ['revision','bytes']) {
    for (const value of invalid) {
      payload = historyPoint(A,{[key]:value});
      await assert.rejects(f.api.api(historyPointPath()),errorStatus(502),`${key}: ${String(value)}`);
    }
    for (const value of [0,Number.MAX_SAFE_INTEGER]) {
      payload = historyPoint(A,{[key]:value}); assert.deepEqual(await f.api.api(historyPointPath()),payload);
    }
  }
  assert.equal(f.calls.length,2*(invalid.length+2)); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point GET requires nonempty state, string encryption and valid completed/committed date strings',async () => {
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? payload : undefined);
  let count = 0;
  for (const [key,values] of [
    ['state',[undefined,null,false,true,0,1,{},[],'']],['encryption',[undefined,null,false,true,0,1,{},[]]],
    ...['completed_at','committed_at'].map(key => [key,[undefined,null,false,true,0,1,{},[],'',' ','not-a-date','2026-99-99T25:61:00Z']])
  ]) for (const value of values) {
    payload = historyPoint(A,{[key]:value});
    await assert.rejects(f.api.api(historyPointPath()),errorStatus(502),`${key}: ${JSON.stringify(value)}`); count++;
  }
  assert.equal(f.calls.length,count); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('history point DELETE forwards only revision and exact string confirmation with native CSRF, without preflight GET or retry',async () => {
  const f = fixture(({url}) => url.pathname.startsWith('/api/backup-point/') ? {ok:true} : undefined);
  await f.api.openSession();
  const cases = [[A,P,0],[B,'e'.repeat(32),7],['00008110-001234567890001E','0'.repeat(32),Number.MAX_SAFE_INTEGER]];
  for (const [udid,id,revision] of cases) {
    assert.deepEqual(await f.api.mutate(historyPointPath(udid,id),{revision,confirm:id},'DELETE'),{ok:true});
  }
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),
    cases.map(([udid,id,revision]) => ['DELETE',`/api/backup-point/${id}`,`?udid=${udid}`,{revision,confirm:id}]));
  assert.equal(f.calls.length,cases.length+1);
  for (const c of f.calls.slice(1)) {
    assert.equal(c.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
    assert.equal(c.options.headers['Content-Type'],'application/json');
    assert.deepEqual(Object.keys(c.body).sort(),['confirm','revision']);
  }
});

test('history point DELETE cannot write before a real session, after invalid CSRF metadata or after CSRF is cleared',async () => {
  const body = {revision:7,confirm:P}, f = fixture();
  await assert.rejects(f.api.mutate(historyPointPath(),body,'DELETE'),e => e instanceof APIError && e.status === 403 && e.code === 'csrf_required');
  assert.equal(f.calls.length,0);
  for (const csrf of [undefined,'',null,false,1]) {
    const missing = fixture(({url}) => url.pathname === '/api/webui-session' ? {...meta,csrf} : undefined);
    await assert.rejects(missing.api.openSession(),errorStatus(502));
    await assert.rejects(missing.api.mutate(historyPointPath(),body,'DELETE'),e => e.status === 403 && e.code === 'csrf_required');
    assert.deepEqual(missing.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
  }
  await f.api.openSession(); f.api.setCSRF('');
  await assert.rejects(f.api.mutate(historyPointPath(),body,'DELETE'),e => e.status === 403 && e.code === 'csrf_required');
  assert.equal(f.calls.length,1);
});

test('history point DELETE rejects malformed bodies, unsafe revisions and legacy boolean or nonmatching confirmation before fetch',async () => {
  const cases = [undefined,null,[],[7,P],true,false,0,1,'','delete',{}, {revision:7},{confirm:P}, {confirm:true}];
  for (const revision of [undefined,null,true,false,-1,0.5,'0','7',Number.MAX_SAFE_INTEGER+1,NaN,Infinity,-Infinity,{},[]]) cases.push({revision,confirm:P});
  for (const confirm of [undefined,null,true,false,0,1,'',P.toUpperCase(),'e'.repeat(32),` ${P}`,`${P} `,`${P}\n`,`latest:${A}`,{},[],[P]]) cases.push({revision:7,confirm});
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const body of cases) await assert.rejects(f.api.api(historyPointPath(),{method:'DELETE',body}),errorStatus(400),JSON.stringify(body));
    assert.equal(f.calls.length,before);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
});

test('history point DELETE rejects token, deleteBackups and every unknown field, even with a valid confirmation and CSRF',async () => {
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const extra of [{token:P},{token:undefined},{deleteBackups:true},{deleteBackups:false},{deleteBackups:null},{force:false},
      {udid:B},{point_id:P},{store_id:'d'.repeat(32)},{can_delete:true},{unknown:null}]) {
      await assert.rejects(f.api.mutate(historyPointPath(),{revision:7,confirm:P,...extra},'DELETE'),errorStatus(501),JSON.stringify(extra));
    }
    assert.equal(f.calls.length,before);
  }
  assert.equal(f.calls.length,1);
});

test('history point DELETE accepts only a strict ok:true acknowledgement and never fabricates success from jobs or empty responses',async () => {
  const cases = [undefined,null,[],true,false,0,1,'',{}, {message:'deleted'},{backup_job_id:jobID(1),backup_state:'starting'},
    {ok:undefined},{ok:null},{ok:0},{ok:1},{ok:'true'},{ok:{}},{ok:[]}];
  let payload; const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? response(payload) : undefined);
  await f.api.openSession();
  for (payload of cases) await assert.rejects(f.api.mutate(historyPointPath(),{revision:7,confirm:P},'DELETE'),errorStatus(502),JSON.stringify(payload));
  payload = {ok:false,reason:'Point is still in use',code:'api.busy'};
  await assert.rejects(f.api.mutate(historyPointPath(),{revision:7,confirm:P},'DELETE'),e => {
    assert.equal(e.status,409); assert.equal(e.code,payload.code); assert.equal(e.message,payload.reason); assert.deepEqual(e.details,payload); return true;
  });
  assert.equal(f.calls.length,cases.length+2); assert.ok(f.calls.slice(1).every(c => c.options.method === 'DELETE'));
  const empty = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? new Response(null,{status:204}) : undefined);
  await empty.api.openSession(); await assert.rejects(empty.api.mutate(historyPointPath(),{revision:7,confirm:P},'DELETE'),errorStatus(502));
  assert.equal(empty.calls.length,2);
});

test('history point routes reject unknown methods, queries, GET bodies, malformed IDs and direct backend aliases without any fetch',async () => {
  const path = historyPointPath(), body = {revision:7,confirm:P}, cases = [];
  for (const method of ['POST','PUT','PATCH','HEAD','OPTIONS','TRACE']) cases.push([path,{method,body},501]);
  for (const value of [{},body,null,[],true,false,0,'']) cases.push([path,{method:'GET',body:value},400]);
  for (const method of ['GET','DELETE']) {
    const options = {method,...(method === 'DELETE' ? {body} : {})};
    for (const query of ['unknown=1','unknown',`udid=${B}`,`point_id=${P}`,'revision=7',`confirm=${P}`,`token=${P}`,'deleteBackups=true','force=true','unknown=1&unknown=2']) {
      cases.push([`${path}?${query}`,options,501]);
    }
    for (const id of ['',P.slice(1),`${P}0`,P.toUpperCase(),'g'.repeat(32),'current',`latest:${A}`,`latest%3A${A}`,`${P}%0A`,'a%2Fb','%2e%2e']) {
      cases.push([historyPointPath(A,id),options,400]);
    }
    for (const udid of ['','x'.repeat(129),'bad_id','bad.id','bad@id','%E4%B8%AD','%20','a%2Fb','a%5Cb']) cases.push([historyPointPath(udid),options,400]);
    for (const route of [`backup-point/${P}?udid=${A}`,`${path}/delete`,`devices/${A}/history-points`]) cases.push([route,options,501]);
  }
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const [route,options,code] of cases) await assert.rejects(f.api.api(route,options),errorStatus(code),`${options.method} ${route}`);
    assert.equal(f.calls.length,before);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
});

test('legacy backups DELETE remains 501 for boolean and point confirmations, and latest never becomes a history deletion',async () => {
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const id of [P,`latest:${A}`]) for (const body of [{confirm:true},{revision:7,confirm:id},{confirm:true,deleteBackups:true}]) {
      await assert.rejects(f.api.mutate(`backups/${id}`,body,'DELETE'),errorStatus(501));
    }
    await assert.rejects(f.api.mutate(historyPointPath(A,`latest:${A}`),{revision:7,confirm:`latest:${A}`},'DELETE'),errorStatus(400));
    assert.equal(f.calls.length,before);
  }
  assert.equal(f.calls.length,1);
});

test('history list canDelete requires strict backend permission, explicit non-use, safe revision and lowercase store identity',async () => {
  const cases = [[{},true],[{revision:0},true],[{revision:Number.MAX_SAFE_INTEGER},true]];
  for (const [key,values] of [
    ['can_delete',[undefined,null,false,0,1,'true','false',{},[]]],
    ['in_use',[undefined,null,true,0,1,'true','false',{},[]]],
    ['revision',[undefined,null,false,true,-1,0.5,'0','7',Number.MAX_SAFE_INTEGER+1,NaN,Infinity,{},[]]],
    ['store_id',[undefined,null,false,0,{},[],'','d'.repeat(31),'d'.repeat(33),'D'.repeat(32),'g'.repeat(32),`${'d'.repeat(32)}\n`,['d'.repeat(32)]]]
  ]) for (const value of values) cases.push([{[key]:value},false]);
  const points = cases.map(([extra],n) => historyPoint(A,{id:(n+1).toString(16).padStart(32,'0'),...extra}));
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname === `/api/backup-history/${A}`) return {points,total:points.length,next_offset:0,policy:{enabled:true,count:2}};
  });
  const {items} = await f.api.api('backups'); assert.equal(items.length,cases.length);
  items.forEach((item,n) => {
    assert.equal(item.canDelete,cases[n][1],JSON.stringify(cases[n][0])); assert.equal(item.current,false);
    assert.equal(item.id,points[n].id); assert.equal(item.contentAvailable,false); assert.equal(item.restoreAvailable,true); assert.equal(item.needsFullVerification,undefined);
  });
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search]),[['GET','/api/status',''],['GET',`/api/backup-history/${A}`,'?offset=0']]);
});

test('history list exposes deduplicated usage only after the server finished its scan and rejects malformed sizes',async () => {
  const second = 'e'.repeat(32);
  const load = async (summary,points) => fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname === `/api/backup-history/${A}`) return {points,total:points.length,next_offset:0,policy:{enabled:true,count:2},...summary};
  }).api.api('backups');
  const ready = await load({usage_state:'ready',allocated_bytes:12288},[
    historyPoint(A,{usage_known:true,allocated_bytes:12288,added_bytes:4096,exclusive_bytes:4096}),
    historyPoint(A,{id:second,usage_known:true,allocated_bytes:8192,added_bytes:8192,exclusive_bytes:0})]);
  assert.deepEqual(ready.items.map(item => item.usage),[{allocated:12288,added:4096,exclusive:4096},{allocated:8192,added:8192,exclusive:0}]);
  for (const item of ready.items) assert.deepEqual(item.historyUsage,{state:'ready',allocatedBytes:12288});
  assert.equal(ready.items.reduce((sum,item) => sum+item.usage.added,0),ready.items[0].historyUsage.allocatedBytes,'added sizes add up to the real total');
  for (const [summary,state] of [[{usage_state:'computing',allocated_bytes:0},'computing'],[{usage_state:'unavailable',allocated_bytes:0},'unavailable'],[{},'unavailable'],[{usage_state:'done',allocated_bytes:5},'unavailable']]) {
    const {items} = await load(summary,[historyPoint(A,{usage_known:false,allocated_bytes:0,added_bytes:0,exclusive_bytes:0}),historyPoint(A,{id:second})]);
    for (const item of items) { assert.equal(item.usage,null,'unknown usage is never shown as zero'); assert.deepEqual(item.historyUsage,{state,allocatedBytes:null}); }
  }
  for (const bad of [{added_bytes:-1},{exclusive_bytes:0.5},{allocated_bytes:'4096'},{added_bytes:undefined}])
    await assert.rejects(load({usage_state:'ready',allocated_bytes:4096},[historyPoint(A,{usage_known:true,allocated_bytes:4096,added_bytes:4096,exclusive_bytes:4096,...bad})]),/Invalid history point usage/);
  await assert.rejects(load({usage_state:'ready',allocated_bytes:-1},[historyPoint(A)]),/Invalid history usage total/);
});

test('history list current trusts only current_source, never in_use, baseline, pinned, timestamps or deletion permission',async () => {
  const other = 'e'.repeat(32), points = [historyPoint(A,{in_use:true,baseline:true,pinned:true,current:true,can_delete:false,completed_at:at(9)}),
    historyPoint(A,{id:other,completed_at:at(1)})];
  let current_source;
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{last_backup_at:at(20)})]);
    if (url.pathname === `/api/backup-history/${A}`) return {points,total:2,next_offset:0,current_source,policy:{enabled:true,count:2}};
  });
  for (const source of [undefined,{kind:'point',point_id:'f'.repeat(32),available:true},{kind:'point',point_id:other,available:false},
    {kind:'point',point_id:other,available:true},{kind:'current',available:true}]) {
    current_source = source; const {items} = await f.api.api('backups');
    assert.equal(items[0].current,false); assert.equal(items[0].canDelete,false);
    assert.equal(items[1].current,source?.kind === 'point' && source.point_id === other); assert.equal(items[1].canDelete,true);
    assert.deepEqual(items.slice(0,2).map(p => p.native.point),points);
    if (source?.kind === 'point' && source.point_id === other) assert.equal(items[1].locationAvailable,source.available);
    if (source?.kind === 'current') {
      assert.equal(items.length,3); assert.equal(items[2].id,`latest:${A}`); assert.equal(items[2].current,true); assert.equal(items[2].canDelete,false);
    } else assert.equal(items.length,2);
  }
  assert.equal(f.calls.length,10); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('historical and cross-device restore are supported without advertising other missing operations',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([]) : undefined);
  for (const operations of [unsupportedOperations,(await f.api.openSession()).unsupportedOperations,(await f.api.api('status')).unsupportedOperations]) {
    for(const feature of ['historical-point-restore','cross-device-restore'])assert.ok(!operations.includes(feature));
    assert.ok(!operations.includes('current-backup-delete')); assert.ok(!operations.includes('backup-delete'));
    for (const feature of ['backup-content-categories','backup-verify-export','device-delete']) assert.ok(operations.includes(feature));
  }
});

test('history point GET and DELETE preserve 401, ordinary 403, conflict/busy 409, 404 and 503 details without retries',async () => {
  for (const method of ['GET','DELETE']) for (const [statusCode,code] of [
    [401,'unauthorized'],[403,'forbidden'],[409,'api.history_conflict'],[409,'api.busy'],[404,'api.not_found'],[503,'api.history_unavailable']
  ]) {
    const failure = {error:'Native history admission failure',code,error_code:code,guidance:'Refresh history',point_id:P,revision:9};
    const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? response(failure,statusCode) : undefined);
    if (method === 'DELETE') await f.api.openSession();
    const before = f.calls.length, body = method === 'DELETE' ? {revision:7,confirm:P} : undefined;
    await assert.rejects(f.api.api(historyPointPath(),{method,body}),e => {
      assert.ok(e instanceof APIError); assert.equal(e.status,statusCode); assert.equal(e.code,code); assert.equal(e.message,failure.error);
      assert.equal(e.guidance,failure.guidance); assert.deepEqual(e.details,failure); return true;
    });
    assert.deepEqual(f.calls.slice(before).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[[method,`/api/backup-point/${P}`,`?udid=${A}`,body]]);
  }
});

test('history point plain 403 errors are not mistaken for CSRF refresh or successful deletion',async () => {
  for (const method of ['GET','DELETE']) {
    const f = fixture(({url}) => url.pathname === `/api/backup-point/${P}` ? new Response('Forbidden',{status:403}) : undefined);
    if (method === 'DELETE') await f.api.openSession();
    const before = f.calls.length;
    await assert.rejects(f.api.api(historyPointPath(),{method,...(method === 'DELETE' ? {body:{revision:7,confirm:P}} : {})}),errorStatus(403));
    assert.deepEqual(f.calls.slice(before).map(c => [c.options.method,c.url.pathname]),[[method,`/api/backup-point/${P}`]]);
  }
});

test('history point network and abort failures remain errors for reads and deletes, never success or implicit retry',async () => {
  for (const method of ['GET','DELETE']) for (const [failure,code] of [[new TypeError('socket failed'),'network_error'],[new DOMException('Aborted','AbortError'),'aborted']]) {
    const f = fixture(({url}) => { if (url.pathname === `/api/backup-point/${P}`) throw failure; });
    if (method === 'DELETE') await f.api.openSession();
    const before = f.calls.length, body = method === 'DELETE' ? {revision:7,confirm:P} : undefined;
    await assert.rejects(f.api.api(historyPointPath(),{method,body}),e => {
      assert.ok(e instanceof APIError); assert.equal(e.status,0); assert.equal(e.code,code);
      if (code === 'network_error') assert.equal(e.details.cause,failure.message); return true;
    });
    assert.deepEqual(f.calls.slice(before).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[[method,`/api/backup-point/${P}`,`?udid=${A}`,body]]);
  }
});

test('history point GET and DELETE honor pre-aborted signals with zero fetches',async () => {
  for (const method of ['GET','DELETE']) {
    const f = fixture(), controller = new AbortController();
    if (method === 'DELETE') await f.api.openSession();
    const before = f.calls.length; controller.abort();
    await assert.rejects(f.api.api(historyPointPath(),{method,signal:controller.signal,...(method === 'DELETE' ? {body:{revision:7,confirm:P}} : {})}),
      e => e instanceof APIError && e.status === 0 && e.code === 'aborted');
    assert.equal(f.calls.length,before);
  }
});

test('history point GET and DELETE relay in-flight abort exactly once without retrying',{timeout:5000},async () => {
  for (const method of ['GET','DELETE']) {
    const controller = new AbortController(), started = Promise.withResolvers(); let abortEvents = 0;
    const f = fixture(({url,options}) => {
      if (url.pathname !== `/api/backup-point/${P}`) return;
      return new Promise((resolve,reject) => {
        options.signal.addEventListener('abort',() => { abortEvents++; reject(new DOMException('Aborted','AbortError')); },{once:true});
        started.resolve(options.signal);
      });
    });
    if (method === 'DELETE') await f.api.openSession();
    const before = f.calls.length, body = method === 'DELETE' ? {revision:7,confirm:P} : undefined;
    const pending = f.api.api(historyPointPath(),{method,body,signal:controller.signal,timeoutMs:1000});
    const rejected = assert.rejects(pending,e => e instanceof APIError && e.status === 0 && e.code === 'aborted');
    const signal = await Promise.race([started.promise,rejected.then(() => assert.fail('Request ended before fetch started'))]);
    assert.ok(signal instanceof AbortSignal); assert.equal(signal.aborted,false); assert.equal(abortEvents,0);
    controller.abort(); assert.equal(signal.aborted,true); assert.equal(abortEvents,1); await rejected;
    assert.deepEqual(f.calls.slice(before).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[[method,`/api/backup-point/${P}`,`?udid=${A}`,body]]);
  }
});

function jobFixture(total = 123) {
  const records = Array.from({length:total},(_,n) => job(n+1,n%2 ? A : B)).sort((a,b) => b.started_at.localeCompare(a.started_at));
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(),dev(B)]);
    if (url.pathname.startsWith('/api/backup-jobs/')) {
      const udid = url.pathname.split('/').at(-1), selected = records.filter(j => j.udid === udid), offset = +(url.searchParams.get('cursor') || 0);
      return {jobs:selected.slice(offset,offset+5),has_more:selected.length > offset+5,next_cursor:String(offset+5),recording_status:'ready'};
    }
  });
  return {...f,records};
}

test('task histories merge every native five-item page and paginate without truncation/duplicates',async () => {
  const f = jobFixture();
  const first = await f.api.api('tasks?limit=100'); assert.equal(first.items.length,100); assert.equal(first.hasMore,true); assert.ok(first.nextCursor);
  const second = await f.api.api(`tasks?limit=100&before=${encodeURIComponent(first.nextCursor)}`); assert.equal(second.items.length,23); assert.equal(second.hasMore,false);
  assert.equal(new Set([...first.items,...second.items].map(t => t.id)).size,123);
  assert.equal(first.items[0].id,f.records[0].id); assert.equal(first.items[0].backupId,null);
  assert.equal(first.items[0].finishedAt,f.records[0].completed_at);
});

test('task pagination cursor anchors history against newly inserted jobs',async () => {
  const f = jobFixture(12); const first = await f.api.api('tasks?limit=5');
  f.records.unshift(job(999)); const second = await f.api.api(`tasks?limit=5&before=${encodeURIComponent(first.nextCursor)}`);
  assert.ok(!second.items.some(t => t.id === jobID(999))); assert.equal(second.items.length,5);
  assert.ok(!second.items.some(t => first.items.some(a => a.id === t.id)));
  await assert.rejects(f.api.api('tasks?before=invalid'),errorStatus(400));
  await assert.rejects(f.api.api('tasks?limit=101'),errorStatus(400));
});

test('native task labels are readable while diagnostic codes remain intact',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : {
    job:job(1,A,{state:'failed',error_code:'backup_failed'}),has_more:false,
    events:[{at:at(1),code:'started'},{at:at(2),code:'failed',error_code:'backup_failed'}]
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.equal(task.message,'任务未完成'); assert.equal(task.failure.code,'backup_failed');
  assert.equal(task.failure.message,'任务未完成'); assert.equal(task.logs[0].message,'等待执行');
  assert.equal(task.logs[1].message,'任务未完成'); assert.equal(task.logs[1].native.error_code,'backup_failed');
});

test('cancelled jobs retain the last observed phase without presenting a backup failure',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : {
    job:job(1,A,{state:'stopped',error_code:'backup_stopped_by_user'}),has_more:false,
    events:[{at:at(1),code:'phase_changed',phase:'receiving'},{at:at(2),code:'stopped',error_code:'backup_stopped_by_user'}]
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.equal(task.state,'cancelled'); assert.equal(task.failure,null); assert.equal(task.message,'任务已取消');
  assert.equal(task.phase,'transferring'); assert.equal(task.nativePhase,'receiving');
  assert.equal(task.native.error_code,'backup_stopped_by_user'); assert.equal(task.progress,null);
});

test('task transport comes only from the persisted job, not the current phone connection',async () => {
  for (const [transport,expected] of [['usb','usb'],['network','network'],['wifi',null],['',null],[undefined,null]]) {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(A,{conn:'wifi'})]);
      if (url.pathname === `/api/backup-job/${jobID(1)}/events`) return {job:job(1,A,{transport}),events:[],has_more:false};
    });
    assert.equal((await f.api.api(`tasks/${jobID(1)}`)).transport,expected);
  }
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : {job:job(1,A,{operation:'check',transport:'usb'}),events:[],has_more:false});
  assert.equal((await f.api.api(`tasks/${jobID(1)}`)).transport,null);
});

test('stop warning mode is bound to the matching active job rather than another job',async () => {
  for (const [activeID,expected] of [[jobID(1),'history'],[jobID(2),null]]) {
    const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev(A,{backup_job_id:activeID,backup_storage_mode:'history'})]) : {
      job:job(1,A,{state:'running'}),events:[],has_more:false
    });
    assert.equal((await f.api.api(`tasks/${jobID(1)}`)).storageMode,expected);
  }
});

test('task detail reads every event page and exposes truncation and genuine point links',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname === `/api/backup-job/${jobID(1)}/events`) {
      const after = +url.searchParams.get('after'); return {job:job(1,A,{history_committed:true,point_id:P}),events:[{cursor:after+1,at:at(after+1),code:after === 0 ? 'started' : 'succeeded'}],has_more:after === 0,next_cursor:after+1,truncated:after === 0};
    }
  });
  const task = await f.api.api(`tasks/${jobID(1)}`); assert.equal(task.logs.length,2); assert.equal(task.backupId,P); assert.equal(task.logsTruncated,true);
});

test('live tasks include observed active jobs older than the head page and requested detail',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{backing_up:true,backup_job_id:jobID(1),backup_progress:{overall_percent:37,phase:'sending'}})]);
    if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(2)],has_more:true,next_cursor:'next',recording_status:'ready'};
    if (url.pathname === `/api/backup-job/${jobID(1)}/events`) return {job:job(1,A,{state:'running',completed_at:'0001-01-01T00:00:00Z'}),events:[],has_more:false,truncated:false};
  });
  const result = await f.api.api(`tasks/live?detail=${jobID(1)}`); assert.equal(result.live,true); assert.equal(result.items.length,2);
  const active = result.items.find(t => t.id === jobID(1)); assert.equal(active.progress,37); assert.equal(active.finishedAt,null); assert.equal(active.state,'running');
});

// Exercise the production factory and real JSON boundary, never a test-only mapper.
async function progressTask({progress,events = [],summary = {},snapshot = {}} = {}) {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{backup_job_id:jobID(1),backup_progress:progress,...snapshot})]);
    if (url.pathname === `/api/backup-job/${jobID(1)}/events`) return {
      job:job(1,A,{state:'running',completed_at:'',...summary}),events,has_more:false
    };
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[
    ['GET','/api/status'],['GET',`/api/backup-job/${jobID(1)}/events`]
  ]);
  assert.equal(task.progress,task.nativeProgress.percent);
  assert.equal(task.progressScope,({phone:'operation',local:'phase',check:'backup_verification'})[task.nativeProgress.scope] || '');
  assert.equal(Object.hasOwn(task,'doneBytes'),false);
  assert.equal(Object.hasOwn(task,'totalBytes'),false);
  return task;
}
const localProgress = extra => ({phase:'copying',mode:'mixed',bytes:25,files:1,scanned_files:4,
  total_bytes:100,total_files:4,totals_known:true,updated_at:at(2),...extra});

test('task logs collapse 281 identical legacy events without changing progress or retaining an event array',async () => {
  const events = [{cursor:1,at:at(0),code:'started'},
    ...Array.from({length:281},(_,i) => ({cursor:i+2,at:at(i+1),code:'progress',phase:'receiving',percent:3,bytes:5})),
    {cursor:283,at:at(282),code:'failed',error_code:'backup_failed'}];
  const original = structuredClone(events);
  const task = await progressTask({events,summary:{state:'failed'},snapshot:{backup_job_id:jobID(2)}});
  assert.equal(task.logs.length,3);
  assert.deepEqual(task.logs[1],{at:at(1),lastAt:at(281),repeat:281,code:'progress',phase:'receiving',percent:3,bytes:5,
    message:'正在接收手机数据 · 3% · 本批数据 5 B',native:events[1]});
  assert.equal(task.logs[0].code,'started'); assert.equal(task.logs[2].code,'failed');
  assert.ok(!Object.values(task.logs[1]).some(Array.isArray));
  assert.deepEqual(task.logs[1].native,events[1]); assert.deepEqual(events,original);
  assert.equal(task.progress,3); assert.equal(task.nativeProgress.currentBytes,null);
  // Old 1.11 records need neither a version field nor new server metadata.
  const old = await progressTask({events:[{code:'progress',at:at(1)},{code:'progress',at:at(2)}]});
  assert.equal(old.logs.length,1); assert.equal(old.logs[0].repeat,2);
  assert.equal(old.logs[0].message,'正在执行'); assert.equal(old.progress,null);
});

test('task logs merge across event pages after loading every event and retain truncation evidence',async () => {
  const events = [{cursor:1,at:at(0),code:'started'},
    ...Array.from({length:601},(_,i) => ({cursor:i+2,at:at(i+1),code:'progress',phase:'receiving',percent:37.5,bytes:0})),
    {cursor:603,at:at(602),code:'stopped',error_code:'backup_stopped_by_user'}];
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([]);
    assert.equal(url.pathname,`/api/backup-job/${jobID(1)}/events`);
    assert.equal(url.searchParams.get('limit'),'500');
    const after = Number(url.searchParams.get('after')), page = events.slice(after,after+500);
    return {job:job(1,A,{state:'stopped'}),events:page,has_more:after===0,next_cursor:page.at(-1).cursor,truncated:after===0};
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.deepEqual(f.calls.slice(1).map(c => c.url.searchParams.get('after')),['0','500']);
  assert.equal(task.logs.length,3); assert.equal(task.logs[1].repeat,601);
  assert.equal(task.logs[1].at,at(1)); assert.equal(task.logs[1].lastAt,at(601));
  assert.equal(task.logs[1].native.cursor,2); assert.equal(task.logsTruncated,true);
  assert.equal(task.progress,37.5); assert.equal(task.nativeProgress.currentBytes,null);
});

test('legacy receive-wait cycles collapse across pages without changing source events or task progress',async () => {
  const events = [{cursor:1,at:at(0),code:'started'},
    ...Array.from({length:600},(_,i) => ({cursor:i+2,at:at(i+1),code:'phase_changed',phase:i%2?'waiting_device':'receiving'})),
    {cursor:602,at:at(601),code:'succeeded'}];
  const original = structuredClone(events);
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([]);
    const after = Number(url.searchParams.get('after')), page = events.slice(after,after+500);
    return {job:job(1,A,{state:'succeeded'}),events:page,has_more:after===0,next_cursor:page.at(-1).cursor};
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.equal(task.logs.length,3);
  assert.equal(task.logs[1].transferCycle,true); assert.equal(task.logs[1].repeat,600);
  assert.equal(task.logs[1].message,'手机数据传输（接收／等待）');
  assert.equal(task.logs[1].at,at(1)); assert.equal(task.logs[1].lastAt,at(600));
  assert.deepEqual(task.logs[1].native,events[1]); assert.deepEqual(events,original);
  assert.equal(task.nativePhase,'waiting_device'); assert.equal(task.progress,null);
  assert.deepEqual(f.calls.slice(1).map(c => c.url.searchParams.get('after')),['0','500']);
});

test('transfer grouping retains measurements warnings unknown phases and all task boundaries',async () => {
  const receive = {at:at(1),code:'phase_changed',phase:'receiving'};
  const wait = {at:at(2),code:'phase_changed',phase:'waiting_device'};
  const boundaries = [{code:'started'},{code:'stop_requested'},{code:'failed',error_code:'backup_failed'},
    {code:'succeeded'},{code:'mode_observed',mode:'full'},{code:'warning'},
    ...['sending','preparing','waiting_authorization','completed','local_copying','unknown'].map(phase => ({code:'phase_changed',phase})),
    {code:'progress',percent:87}, {...receive,percent:0}, {...wait,bytes:0}, {...wait,percent:null}, {...receive,bytes:'bad'},
    {...wait,error_code:'device_disconnected'}, {...receive,error_code:'storage_unavailable'}];
  for (const boundary of boundaries) {
    const task = await progressTask({events:[receive,receive,wait,wait,boundary,wait,receive,receive]});
    assert.equal(task.logs.length,3,JSON.stringify(boundary));
    assert.equal(task.logs[0].transferCycle,true); assert.equal(task.logs[0].repeat,4);
    assert.deepEqual(task.logs[1].native,boundary); assert.equal(task.logs[1].transferCycle,undefined);
    assert.equal(task.logs[2].transferCycle,true); assert.equal(task.logs[2].repeat,3);
  }
  for (const phase of ['receiving','waiting_device']) {
    const task = await progressTask({events:[{...receive,phase},{...wait,phase}]});
    assert.equal(task.logs.length,1); assert.equal(task.logs[0].repeat,2);
    assert.equal(task.logs[0].transferCycle,undefined);
  }
});

test('task log phases and modes use closed labels and retain exact valid numbers including zero',async () => {
  const labels = {preparing:'正在准备备份',waiting_authorization:'等待手机授权',waiting_device:'等待手机响应',
    receiving:'正在接收手机数据',sending:'正在向手机发送数据',completed:'手机传输已结束，正在确认结果',
    local_waiting:'等待本地处理',local_scanning:'正在扫描本地备份',local_copying:'正在准备本地备份文件',
    local_verifying:'正在校验本地文件',local_completed:'本地准备已完成',local_failed:'任务未完成',local_cancelled:'任务已取消'};
  for (const code of ['progress','phase_changed']) {
    const events = Object.keys(labels).map(phase => ({code,phase,percent:0,bytes:0}));
    const task = await progressTask({events});
    assert.deepEqual(task.logs.map(e => e.message),Object.values(labels).map(label => `${label} · 0%`));
    assert.ok(task.logs.every(e => e.percent === 0 && e.bytes === 0));
  }
  const exact = await progressTask({events:[{code:'progress',phase:'receiving',percent:99.125,bytes:9007199254740991},
    ...['full','incremental','<img src=x>','constructor',undefined].map(mode => ({code:'mode_observed',mode}))]});
  assert.equal(exact.logs[0].message,'正在接收手机数据 · 99.125% · 本批数据 8192 TB');
  assert.equal(exact.logs[0].bytes,9007199254740991);
  assert.deepEqual(exact.logs.slice(1).map(e => e.message),['备份模式 · 完整备份','备份模式 · 增量备份','备份模式','备份模式','备份模式']);
  for (const phase of ['<img src=x>','__proto__','constructor','vendor_phase',null,{}]) {
    const unknown = await progressTask({events:[{code:'progress',phase,percent:0,bytes:0,message:'<script>raw</script>'}]});
    assert.equal(unknown.logs[0].message,'正在执行 · 0%');
  }
});

test('task logs omit invalid measurements without coercion or inventing values',async () => {
  for (const value of [undefined,null,'0','3',true,false,-1,NaN,Infinity,-Infinity,{},[]]) {
    const task = await progressTask({events:[{code:'progress',phase:'receiving',percent:value,bytes:value}]});
    assert.equal(task.logs[0].message,'正在接收手机数据',String(value));
    assert.equal(task.logs[0].percent,null); assert.equal(task.logs[0].bytes,null);
  }
  for (const bytes of [0.1,Number.MAX_SAFE_INTEGER+1]) {
    assert.equal((await progressTask({events:[{code:'progress',percent:0,bytes}]})).logs[0].message,'正在执行 · 0%');
  }
  for (const percent of [100.001,101,Number.MAX_VALUE]) {
    assert.equal((await progressTask({events:[{code:'progress',percent,bytes:0}]})).logs[0].message,'正在执行');
  }
});

test('only adjacent progress with the same code phase and raw measurements is merged',async () => {
  const base = {code:'progress',phase:'receiving',percent:1,bytes:1000};
  for (const change of [{code:'phase_changed'},{phase:'sending'},{percent:1.001},{bytes:1001},
    {percent:undefined},{percent:null},{bytes:null},{bytes:'1000'}]) {
    const events = [base,{...base},{...base,...change},base,{...base}];
    const task = await progressTask({events});
    assert.equal(task.logs.length,3,JSON.stringify(change));
    assert.deepEqual(task.logs.map(e => e.repeat || 1),[2,1,2]);
  }
  const changed = await progressTask({events:[{code:'progress',phase:'unknown-a'},
    {code:'progress',phase:'unknown-b'},{code:'progress',phase:'unknown-b',percent:null},
    {code:'progress',phase:'unknown-b',percent:'bad'},{code:'phase_changed',phase:'unknown-b',percent:'bad'}]});
  assert.equal(changed.logs.length,5,'equal fallback text must not erase different evidence');
  const phases = await progressTask({events:[{code:'phase_changed',phase:'preparing'},
    {code:'phase_changed',phase:'preparing'},{code:'phase_changed',phase:'waiting_device'},
    {code:'phase_changed',phase:'preparing'}]});
  assert.equal(phases.logs.length,3); assert.equal(phases.logs[0].repeat,2);
});

test('task log errors starts stops modes and terminal phases never merge or bridge a progress run',async () => {
  const base = {code:'progress',phase:'receiving',percent:3,bytes:5};
  const boundaries = [
    ...['started','stop_requested','succeeded','failed','stopped','interrupted','full_required_no_baseline','vendor_event'].map(code => ({code})),
    {code:'mode_observed',mode:'full'},
    ...['progress','phase_changed','failed'].flatMap(code => ['backup_failed','storage_unavailable','device_disconnected'].map(error_code => ({...base,code,error_code}))),
    ...['progress','phase_changed'].flatMap(code => ['completed','local_completed','local_failed','local_cancelled','succeeded','failed','stopped','interrupted'].map(phase => ({code,phase})))
  ];
  for (const boundary of boundaries) {
    const task = await progressTask({events:[base,base,boundary,{...boundary},base,base]});
    assert.equal(task.logs.length,4,JSON.stringify(boundary));
    assert.deepEqual(task.logs.map(e => e.repeat || 1),[2,1,1,2]);
    assert.deepEqual(task.logs[1].native,boundary);
    if (boundary.error_code) assert.ok(task.logs[1].message.includes(boundary.error_code === 'backup_failed' ? '任务未完成' : boundary.error_code));
  }
  const errors = await progressTask({events:[{...base,error_code:'storage_unavailable'}, {...base,error_code:'device_disconnected'}]});
  assert.equal(errors.logs.length,2); assert.notEqual(errors.logs[0].message,errors.logs[1].message);
});

test('native progress has an explicit unknown shape when no measurement exists',async () => {
  const task = await progressTask();
  assert.deepEqual(task.nativeProgress,{scope:'unknown',phase:'',state:'',percent:null,currentBytes:null,currentTotalBytes:null,local:null,lastActivityAt:null});
  assert.equal(task.progressScope,''); assert.equal(task.nativePhase,'');
  assert.equal(task.canStop,true); assert.equal(task.state,'running');
  assert.equal(task.messageCode,''); assert.deepEqual(task.messageParams,{});
});

test('live phone progress keeps overall and current-file measurements separate',async () => {
  for (const phase of ['receiving','sending']) {
    const task = await progressTask({progress:{phase,state:'running',overall_percent:12.5,current_bytes:25,current_total_bytes:100,last_activity_at:at(3),updated_at:at(4)}});
    assert.deepEqual(task.nativeProgress,{scope:'phone',phase,state:'running',percent:12.5,currentBytes:25,currentTotalBytes:100,local:null,lastActivityAt:at(3)});
    assert.equal(task.phase,'transferring'); assert.equal(task.nativePhase,phase);
    const currentOnly = await progressTask({progress:{phase,current_bytes:25,current_total_bytes:100,current_file_percent:25}});
    assert.equal(currentOnly.progress,null); assert.equal(currentOnly.nativeProgress.currentBytes,25);
    const zero = await progressTask({progress:{phase,overall_percent:0,current_bytes:0,current_total_bytes:0}});
    assert.equal(zero.progress,0); assert.equal(zero.nativeProgress.currentBytes,0); assert.equal(zero.nativeProgress.currentTotalBytes,0);
  }
});

test('live overall percent accepts only finite numbers in range and never falls back to events',async () => {
  for (const value of [undefined,null,'0','37','',false,-1,100.01,NaN,Infinity,0,37.25,100]) {
    const task = await progressTask({progress:{phase:'receiving',overall_percent:value},events:[{phase:'receiving',percent:91}]});
    assert.equal(task.progress,Number.isFinite(value) && value >= 0 && value <= 100 ? value : null,String(value));
  }
  for (const progress of [{},false,0,'invalid',[]]) {
    const task = await progressTask({progress,events:[{phase:'receiving',percent:91,bytes:300}]});
    assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.progress,null);
    assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
  }
});

test('current bytes are suppressed outside live transfer phases and in terminal states',async () => {
  for (const phase of ['preparing','waiting_authorization','waiting_device','completed','failed','stopped','interrupted','local_copying','unrecognized','']) {
    const task = await progressTask({progress:{phase,current_bytes:8,current_total_bytes:10},events:[{phase:'receiving',percent:60}]});
    assert.equal(task.nativeProgress.currentBytes,null,phase); assert.equal(task.nativeProgress.currentTotalBytes,null,phase);
  }
  for (const state of ['completed','succeeded','failed','stopped','interrupted','cancelled']) {
    for (const terminalIn of ['progress','job']) {
      const task = await progressTask({progress:{phase:'receiving',state:terminalIn === 'progress' ? state : 'running',current_bytes:8,current_total_bytes:10},
        summary:terminalIn === 'job' ? {state} : {}});
      assert.equal(task.nativeProgress.currentBytes,null,`${terminalIn}: ${state}`); assert.equal(task.nativeProgress.currentTotalBytes,null);
    }
  }
});

test('current bytes never infer missing totals or overall percent and preserve safe reported values',async () => {
  const onlyDone = await progressTask({progress:{phase:'receiving',current_bytes:123},events:[{phase:'receiving',bytes:1000,percent:80}]});
  assert.equal(onlyDone.progress,null); assert.equal(onlyDone.nativeProgress.currentBytes,123); assert.equal(onlyDone.nativeProgress.currentTotalBytes,null);
  const over = await progressTask({progress:{phase:'sending',current_bytes:101,current_total_bytes:100}});
  assert.equal(over.progress,null); assert.equal(over.nativeProgress.currentBytes,101); assert.equal(over.nativeProgress.currentTotalBytes,100);
  const safe = await progressTask({progress:{phase:'receiving',current_bytes:Number.MAX_SAFE_INTEGER,current_total_bytes:Number.MAX_SAFE_INTEGER}});
  assert.equal(safe.nativeProgress.currentBytes,Number.MAX_SAFE_INTEGER); assert.equal(safe.nativeProgress.currentTotalBytes,Number.MAX_SAFE_INTEGER);
});

test('local totals require literal true while retaining observed counters and metadata',async () => {
  for (const totals_known of [false,undefined,null,'true',1]) {
    const task = await progressTask({progress:{phase:'local_copying',state:'preparing',overall_percent:88,current_bytes:9,current_total_bytes:10,local:localProgress({totals_known})}});
    assert.deepEqual(task.nativeProgress.local,{phase:'copying',mode:'mixed',bytes:25,files:1,scannedFiles:4,totalBytes:null,totalFiles:null,totalsKnown:false,updatedAt:at(2)});
    assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progressScope,'phase'); assert.equal(task.progress,null);
    assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
  }
  const known = await progressTask({progress:{phase:'local_copying',state:'preparing',local:localProgress()}});
  assert.deepEqual(known.nativeProgress.local,{phase:'copying',mode:'mixed',bytes:25,files:1,scannedFiles:4,totalBytes:100,totalFiles:4,totalsKnown:true,updatedAt:at(2)});
  assert.equal(known.progress,25); assert.equal(known.nativePhase,'local_copying'); assert.equal(known.phase,'archiving');
});

test('local scope takes precedence over injected phone data',async () => {
  const task = await progressTask({progress:{phase:'receiving',state:'running',overall_percent:88,current_bytes:99,current_total_bytes:100,local:localProgress()}});
  assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,25);
  assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
  assert.equal(task.nativeProgress.phase,'receiving'); assert.equal(task.nativePhase,'receiving');
});

test('local copy zero counters remain zero and zero-byte totals may use file counts',async () => {
  for (const [extra,percent] of [
    [{bytes:0,files:0},0], [{bytes:0,total_bytes:0,files:1,total_files:4},25],
    [{bytes:0,total_bytes:0,files:0,total_files:4},0], [{bytes:0,total_bytes:0,files:0,total_files:0},null],
    [{bytes:25,total_bytes:null,files:1,total_files:4},null], [{bytes:25,total_bytes:'0',files:1,total_files:4},null],
    [{bytes:Number.MAX_SAFE_INTEGER,total_bytes:Number.MAX_SAFE_INTEGER},100]
  ]) {
    const task = await progressTask({progress:{phase:'local_copying',local:localProgress(extra)}});
    assert.equal(task.progress,percent,JSON.stringify(extra));
    assert.equal(task.nativeProgress.local.bytes,extra.bytes);
  }
});

for (const [name,value] of [['missing',undefined],['null',null],['numeric string','25'],['zero string','0'],['negative',-1],
  ['unsafe integer',Number.MAX_SAFE_INTEGER+1],['fraction',0.5],['boolean',true],['object',{}],['array',[]]]) {
  test(`native progress rejects ${name} counters without coercion`,async () => {
    for (const [raw,mapped] of [['bytes','bytes'],['files','files'],['scanned_files','scannedFiles'],['total_bytes','totalBytes'],['total_files','totalFiles']]) {
      const task = await progressTask({progress:{phase:'local_copying',local:localProgress({[raw]:value})}});
      assert.equal(task.nativeProgress.local[mapped],null,raw);
      if (['bytes','total_bytes'].includes(raw)) assert.equal(task.progress,null);
    }
    const fallback = await progressTask({progress:{phase:'local_copying',local:localProgress({bytes:0,total_bytes:0,files:value})}});
    assert.equal(fallback.progress,null);
    const fallbackTotal = await progressTask({progress:{phase:'local_copying',local:localProgress({bytes:0,total_bytes:0,total_files:value})}});
    assert.equal(fallbackTotal.progress,null);
    const phone = await progressTask({progress:{phase:'receiving',current_bytes:value,current_total_bytes:value}});
    assert.equal(phone.nativeProgress.currentBytes,null); assert.equal(phone.nativeProgress.currentTotalBytes,null);
  });
}

test('local counters above totals stay visible but cannot produce a percentage',async () => {
  for (const extra of [{bytes:101},{files:5},{bytes:1,total_bytes:0},{bytes:0,total_bytes:0,files:5},{bytes:0,total_bytes:0,total_files:0}]) {
    const raw = localProgress(extra), task = await progressTask({progress:{phase:'local_copying',overall_percent:90,local:raw}});
    assert.equal(task.progress,null,JSON.stringify(extra));
    assert.equal(task.nativeProgress.local.bytes,raw.bytes); assert.equal(task.nativeProgress.local.files,raw.files);
    assert.equal(task.nativeProgress.local.totalBytes,raw.total_bytes); assert.equal(task.nativeProgress.local.totalFiles,raw.total_files);
  }
});

test('local waiting scanning verifying and completed phases do not reuse copy percentage',async () => {
  for (const phase of ['waiting','scanning','verifying','completed']) {
    const task = await progressTask({progress:{phase:`local_${phase}`,overall_percent:100,local:localProgress({phase,bytes:100,files:4})},
      events:[{phase:'local_copying',bytes:100,percent:90}]});
    assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,null,phase);
    assert.equal(task.nativeProgress.local.bytes,100); assert.equal(task.nativePhase,`local_${phase}`);
    const stale = await progressTask({progress:{phase:`local_${phase}`,local:localProgress({phase:'copying'})}});
    assert.equal(stale.progress,null,`phase must suppress stale copying data: ${phase}`);
  }
  const completed = await progressTask({progress:{phase:'completed',state:'completed',overall_percent:100,local:localProgress()},summary:{state:'succeeded'}});
  assert.equal(completed.nativeProgress.scope,'local'); assert.equal(completed.progress,null); assert.equal(completed.nativeProgress.local.bytes,25);
});

test('successive status polls replace local stages and then expose fresh phone measurement',async () => {
  let progress;
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev(A,{backup_job_id:jobID(1),backup_progress:progress})]);
    if (url.pathname === `/api/backup-jobs/${A}`) return {jobs:[job(1,A,{state:'running',completed_at:''})],has_more:false,recording_status:'ready'};
  });
  for (const [phase,percent] of [['waiting',null],['scanning',null],['copying',25],['verifying',null],['completed',null]]) {
    progress = {phase:`local_${phase}`,local:localProgress({phase})};
    const task = (await f.api.api('tasks/live')).items[0];
    assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,percent); assert.equal(task.nativeProgress.local.phase,phase);
  }
  progress = {phase:'receiving',overall_percent:5,current_bytes:1,current_total_bytes:4};
  const task = (await f.api.api('tasks/live')).items[0];
  assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.progress,5); assert.equal(task.nativeProgress.local,null);
  assert.equal(task.nativeProgress.currentBytes,1); assert.equal(task.nativeProgress.currentTotalBytes,4);
});

test('terminal live phases retain local scope from local object or event evidence',async () => {
  for (const phase of ['failed','stopped','interrupted']) {
    const task = await progressTask({progress:{phase,state:phase,overall_percent:80,current_bytes:7,current_total_bytes:10,local:localProgress()},summary:{state:phase}});
    assert.equal(task.nativePhase,phase); assert.equal(task.nativeProgress.phase,phase); assert.equal(task.nativeProgress.state,phase);
    assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,25);
    assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
    const eventsOnly = await progressTask({progress:{phase,state:phase,overall_percent:80},events:[{phase:'receiving',percent:80},{phase:'local_copying',bytes:25},{code:phase}],summary:{state:phase}});
    assert.equal(eventsOnly.nativeProgress.scope,'local'); assert.equal(eventsOnly.nativeProgress.local,null); assert.equal(eventsOnly.progress,null);
  }
});

test('failed or cancelled local reports retain copy ratios only with copying stage evidence',async () => {
  for (const phase of ['failed','cancelled']) {
    for (const [prior,percent] of [['local_copying',25],['local_scanning',null],['local_verifying',null],['local_completed',null],['preparing',null],['',null]]) {
      for (const nativePhase of [`local_${phase}`,'failed']) {
        const task = await progressTask({progress:{phase:nativePhase,local:localProgress({phase})},events:[
          ...(prior ? [{phase:prior}] : []),{phase:`local_${phase}`},{code:'failed'}
        ],summary:{state:'failed'}});
        assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,percent,`${nativePhase} / ${phase} after ${prior}`);
        assert.equal(task.nativeProgress.local.bytes,25); assert.equal(task.nativeProgress.local.totalBytes,100);
      }
    }
  }
});

test('terminal phone snapshots preserve actual overall percent but not stale current bytes',async () => {
  for (const phase of ['failed','stopped','interrupted','completed']) {
    const task = await progressTask({progress:{phase,state:phase,overall_percent:45,current_bytes:9,current_total_bytes:10},events:[{phase:'receiving',percent:40}],summary:{state:phase}});
    assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.progress,45); assert.equal(task.nativePhase,phase);
    assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
    const missing = await progressTask({progress:{phase},events:[{phase:'receiving',percent:40}]});
    assert.equal(missing.progress,null);
  }
  const completed = await progressTask({progress:{phase:'completed',state:'completed',overall_percent:100},summary:{state:'succeeded'}});
  assert.equal(completed.nativeProgress.scope,'phone'); assert.equal(completed.progress,100); assert.equal(completed.phase,'complete');
});

test('terminal live lists retain measured phone percent without requiring task events',async () => {
  for (const state of ['failed','interrupted','stopped']) {
    for (const percent of [0,63,99.5]) {
      const progress = {phase:state,state,overall_percent:percent};
      const f = fixture(({url}) => {
        if (url.pathname === '/api/status') return status([dev(A,{backup_job_id:jobID(1),backup_progress:progress})]);
        if (url.pathname === `/api/backup-jobs/${A}`) return {jobs:[job(1,A,{state})],has_more:false,recording_status:'ready'};
      });
      for (const route of ['tasks','tasks/live']) {
        const value = (await f.api.api(route)).items[0];
        assert.equal(value.nativeProgress.scope,'phone'); assert.equal(value.progress,percent);
        assert.equal(value.nativeProgress.currentBytes,null); assert.equal(value.nativeProgress.currentTotalBytes,null);
      }
      assert.ok(f.calls.every(call=>!call.url.pathname.includes('/events')));
      const detail = await progressTask({progress,summary:{state},events:[{phase:'receiving',percent},{code:state}]});
      assert.equal(detail.progress,percent); assert.equal(detail.nativeProgress.scope,'phone');
      const local = await progressTask({progress,summary:{state},events:[{phase:'local_verifying'},{code:state}]});
      assert.equal(local.nativeProgress.scope,'local'); assert.equal(local.progress,null);
    }
  }
  for (const overall_percent of [undefined,null,'63',false,-1,101]) {
    const value = await progressTask({progress:{phase:'failed',state:'failed',overall_percent},summary:{state:'failed'}});
    assert.equal(value.nativeProgress.scope,'unknown'); assert.equal(value.progress,null);
  }
});

test('check operations reject all phone and local measurement injections',async () => {
  for (const progress of [undefined,{phase:'receiving',state:'running',overall_percent:50,current_bytes:5,current_total_bytes:10},
    {phase:'local_copying',state:'preparing',overall_percent:99,local:localProgress()},
    {phase:'failed',state:'failed',local:localProgress({phase:'failed'})}]) {
    const task = await progressTask({progress,summary:{operation:'check'},events:[{phase:'receiving',percent:90,bytes:500},{phase:'local_copying',percent:99,bytes:100}]});
    assert.equal(task.kind,'verifybackup'); assert.equal(task.canStop,false);
    assert.equal(task.nativeProgress.scope,'check'); assert.equal(task.progressScope,'backup_verification'); assert.equal(task.progress,null);
    assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null); assert.equal(task.nativeProgress.local,null);
  }
});

test('snapshot progress and message evidence require both device UDID and job ID on task lists',async () => {
  for (const [deviceID,activeID,matched] of [[A,jobID(1),true],[B,jobID(1),false],[A,jobID(2),false],[B,jobID(2),false]]) {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(deviceID,{backup_job_id:activeID,
        backup_progress:{phase:'local_copying',local:localProgress()},last_backup_message_code:'api.low_battery',last_backup_message_params:{battery:9}})]);
      if (url.pathname === `/api/backup-jobs/${deviceID}`) return {jobs:[job(1,A,{state:'running',completed_at:''})],has_more:false,recording_status:'ready'};
    });
    for (const route of ['tasks','tasks/live']) {
      const task = (await f.api.api(route)).items[0];
      assert.equal(task.deviceId,A); assert.equal(task.nativeProgress.scope,matched ? 'local' : 'unknown'); assert.equal(task.progress,matched ? 25 : null);
      assert.equal(task.nativeProgress.local !== null,matched); assert.equal(task.nativePhase,matched ? 'local_copying' : '');
      assert.equal(task.messageCode,matched ? 'api.low_battery' : ''); assert.deepEqual(task.messageParams,matched ? {battery:9} : {});
    }
  }
});

test('task detail cannot borrow another device or job snapshot and its local counters',async () => {
  for (const snapshot of [{udid:B},{backup_job_id:jobID(2)}]) {
    const task = await progressTask({snapshot:{...snapshot,last_backup_message_code:'api.low_battery',last_backup_message_params:{battery:9}},
      progress:{phase:'local_copying',local:localProgress()},events:[{phase:'receiving',percent:30},{code:'failed'}]});
    assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.progress,30); assert.equal(task.nativeProgress.local,null);
    assert.equal(task.messageCode,''); assert.deepEqual(task.messageParams,{});
  }
});

test('historical phone progress survives phase-less and terminal events without fabricated completion',async () => {
  for (const state of ['succeeded','failed','stopped','interrupted']) {
    for (const percent of [0,37.5,100]) {
      const task = await progressTask({summary:{state},events:[{phase:'receiving',percent:20},
        {code:'progress',percent},{code:'progress',percent:'99',bytes:400},{code:state}]});
      assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.nativePhase,'receiving'); assert.equal(task.progress,percent);
      assert.equal(task.nativeProgress.state,''); assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
    }
  }
});

test('historical progress keeps the latest valid overall across phone phases and event pages',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname === `/api/backup-job/${jobID(1)}/events`) {
      const first = url.searchParams.get('after') === '0';
      return {job:job(1),events:first ? [{cursor:1,phase:'receiving',percent:30},{cursor:2,phase:'sending'}] :
        [{cursor:3,percent:42},{cursor:4,percent:101},{cursor:5,code:'succeeded'}],has_more:first,next_cursor:2};
    }
  });
  const task = await f.api.api(`tasks/${jobID(1)}`);
  assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.nativePhase,'sending'); assert.equal(task.progress,42);
  assert.equal(task.logs.length,5); assert.equal(task.nativeProgress.currentTotalBytes,null);
});

test('local historical events never fabricate phone progress or cumulative byte totals',async () => {
  for (const phase of ['local_waiting','local_scanning','local_copying','local_verifying','local_completed','local_failed','local_cancelled']) {
    const task = await progressTask({summary:{state:'failed'},events:[{phase:'receiving',percent:90,bytes:1000},
      {phase,bytes:25,percent:50},{code:'progress',percent:99,bytes:100},{code:'failed'}]});
    assert.equal(task.nativeProgress.scope,'local'); assert.equal(task.progress,null,phase); assert.equal(task.nativePhase,phase);
    assert.equal(task.nativeProgress.local,null); assert.equal(task.nativeProgress.currentBytes,null); assert.equal(task.nativeProgress.currentTotalBytes,null);
  }
});

test('historical phone percent cannot cross a local or unknown phase boundary',async () => {
  for (const boundary of ['local_copying','unrecognized']) {
    const events = [{phase:'receiving',percent:80},{phase:boundary},{percent:99},{phase:'preparing'},{phase:'sending'},{code:'failed'}];
    const task = await progressTask({events});
    assert.equal(task.nativeProgress.scope,'phone'); assert.equal(task.progress,null,boundary);
    const fresh = await progressTask({events:[...events,{percent:7},{code:'failed'}]});
    assert.equal(fresh.progress,7);
  }
  const unknown = await progressTask({events:[{percent:75,bytes:200},{code:'failed'}]});
  assert.equal(unknown.nativeProgress.scope,'unknown'); assert.equal(unknown.progress,null);
});

test('progress metadata validates strings and dates without substituting update timestamps',async () => {
  for (const invalid of [undefined,null,0,{},'not-a-date','0001-01-01T00:00:00Z']) {
    const task = await progressTask({progress:{phase:'local_copying',state:invalid,updated_at:at(4),last_activity_at:invalid,
      local:localProgress({mode:42,updated_at:invalid})},summary:{last_activity_at:at(3)}});
    assert.equal(task.nativeProgress.state,typeof invalid === 'string' ? invalid : '');
    assert.equal(task.nativeProgress.lastActivityAt,null); assert.equal(task.nativeProgress.local.updatedAt,null); assert.equal(task.nativeProgress.local.mode,'');
  }
  const history = await progressTask({summary:{last_activity_at:at(3)}});
  assert.equal(history.nativeProgress.lastActivityAt,at(3));
  for (const local of [undefined,null,false,'copying',[]]) {
    const task = await progressTask({progress:{phase:'local_copying',local}});
    assert.equal(task.nativeProgress.local,null); assert.equal(task.progress,null);
  }
});

test('matched device message evidence is preserved without altering existing task message or logs',async () => {
  const params = {battery:0,min_battery:20,device_name:'Phone ${battery}',flag:false};
  const events = [{at:at(1),code:'started'},{at:at(2),code:'failed',error_code:'backup_failed',message_code:'invented.event',params:{wrong:true}}];
  const task = await progressTask({summary:{state:'failed',error_code:'backup_failed',message_code:'invented.summary',params:{wrong:true}},
    snapshot:{last_backup_message_code:'api.low_battery',last_backup_message_params:params,message_params:{wrong:true}},events});
  assert.equal(task.messageCode,'api.low_battery'); assert.deepEqual(task.messageParams,params);
  assert.equal(task.message,'任务未完成'); assert.equal(task.failure.message,'任务未完成'); assert.equal(task.logs[0].message,'等待执行');
  assert.deepEqual(task.logs.map(e => e.native),events);
  assert.deepEqual(task.logs.map(e => e.code),['started','failed']);
});

test('message evidence does not read aliases or synthesize codes from events or failures',async () => {
  const task = await progressTask({snapshot:{last_backup_message_code:'api.backup_failed',message_params:{wrong:true},params:{wrong:true}},
    events:[{code:'failed',error_code:'backup_failed',message_code:'invented.event',params:{wrong:true},message_params:{wrong:true}}]});
  assert.equal(task.messageCode,'api.backup_failed'); assert.deepEqual(task.messageParams,{});
  const history = await progressTask({snapshot:{backup_job_id:jobID(2),last_backup_message_code:'api.low_battery',last_backup_message_params:{battery:9}},
    summary:{state:'failed',error_code:'backup_failed'},events:[{code:'failed',message_code:'invented.event',params:{wrong:true}}]});
  assert.equal(history.messageCode,''); assert.deepEqual(history.messageParams,{}); assert.equal(history.message,'任务未完成');
  for (const value of [undefined,null,123,false,[],{}]) {
    const invalid = await progressTask({snapshot:{last_backup_message_code:value,last_backup_message_params:value}});
    assert.equal(invalid.messageCode,''); assert.deepEqual(invalid.messageParams,{});
  }
  const stringParams = await progressTask({snapshot:{last_backup_message_code:'api.low_battery',last_backup_message_params:'{"battery":9}'}});
  assert.equal(stringParams.messageCode,'api.low_battery'); assert.deepEqual(stringParams.messageParams,{});
});

test('accepted backup message evidence uses only message_code and params from the start response',async () => {
  for (const [extra,code,params] of [
    [{message_code:'api.backup_started',params:{mode:'full',count:0}},'api.backup_started',{mode:'full',count:0}],
    [{message_code:'api.backup_started',message_params:{wrong:true}},'api.backup_started',{}],
    [{code:'api.backup_started',message_params:{wrong:true}},'',{}],
    [{last_backup_message_code:'api.low_battery',last_backup_message_params:{battery:9}},'',{}],
    [{message_code:123,params:[]},'',{}], [{message_code:'api.backup_started',params:null},'api.backup_started',{}]
  ]) {
    const f = fixture(({url}) => url.pathname === `/api/backup/${A}` ? response({backup_job_id:jobID(1),backup_state:'starting',requested_mode:'full',...extra},202) : undefined);
    await f.api.openSession();
    const task = await f.api.mutate(`devices/${A}/backup`,{mode:'full'});
    assert.equal(task.messageCode,code); assert.deepEqual(task.messageParams,params);
    assert.equal(task.message,''); assert.deepEqual(task.logs,[]); assert.equal(task.state,'queued'); assert.equal(task.canStop,true);
    assert.equal(task.nativeProgress.scope,'unknown'); assert.equal(task.progress,null); assert.equal(f.calls.length,2);
  }
});

test('stalled job cursors cannot silently truncate or spin forever',async () => {
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([dev()]) : {jobs:[],has_more:true,next_cursor:'same',recording_status:'ready'});
  await assert.rejects(f.api.api('tasks'),errorStatus(502)); assert.ok(f.calls.length < 5);
});

test('failed history commit is not reported as successful task completion',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(1,A,{history_state:'uncertain',point_id:P})],has_more:false,recording_status:'ready'};
  });
  const task = (await f.api.api('tasks')).items[0]; assert.equal(task.state,'unknown'); assert.equal(task.backupId,null); assert.equal(task.failure.code,'uncertain');
});

test('stop persistence failure keeps accepted job and hold evidence without retrying the mutation',async () => {
  const result={error:'Current process still holds automatic backup; save failed.',code:'api.backup_hold_save_failed',message_code:'api.backup_hold_save_failed',params:{},
    error_code:'api.backup_hold_save_failed',backup_job_id:jobID(1),backup_state:'stopping',backing_up:true,
    auto_backup_hold:true,auto_backup_hold_version:jobID(1),auto_backup_hold_persistence:'error',auto_backup_enabled:true};
  const f=fixture(({url})=>{
    if(url.pathname===`/api/backup-job/${jobID(1)}/events`)return {job:job(1,A,{state:'running'}),events:[],has_more:false};
    if(url.pathname===`/api/backup-stop/${A}`)return response(result,500);
  });
  await f.api.openSession();
  await assert.rejects(f.api.mutate(`tasks/${jobID(1)}/cancel`),error=>{
    assert.equal(error.status,500); assert.equal(error.code,'api.backup_hold_save_failed');
    assert.deepEqual(error.details,result); return true;
  });
  assert.equal(f.calls.filter(call=>call.options.method==='POST').length,1);
});

test('stop uses exact job identity; native resume requires explicit hold version and does not fabricate a new task',async () => {
  const f = fixture(({url,body}) => {
    if (url.pathname === `/api/backup-job/${jobID(1)}/events`) return {job:job(1,A,{state:'running'}),events:[],has_more:false,truncated:false};
    if (url.pathname === `/api/backup-stop/${A}`) { assert.deepEqual(body,{job_id:jobID(1)}); return response({backup_job_id:jobID(1),backup_state:'stopping'},202); }
    if (url.pathname === `/api/backup-resume/${A}`) { assert.deepEqual(body,{hold_version:'observed-version'}); return {auto_backup_hold:false}; }
  });
  await f.api.openSession(); assert.equal((await f.api.mutate(`tasks/${jobID(1)}/cancel`)).backup_state,'stopping');
  await assert.rejects(f.api.mutate(`tasks/${jobID(1)}/resume`),errorStatus(400));
  assert.equal((await f.api.mutate(`tasks/${jobID(1)}/resume`,{holdVersion:'observed-version'})).auto_backup_hold,false);
  await assert.rejects(f.api.mutate(`tasks/${jobID(1)}/resume-backup`),errorStatus(501));
});

test('device hold fields accept only known persistence values and string versions without inventing evidence',() => {
  for (const value of ['pending','saved','error',undefined,null,'','SAVED',' saved ','unknown',false,true,0,1,{},[],['saved'],new String('saved')]) {
    const raw = dev(A,{auto_backup_hold:true,auto_backup_hold_version:jobID(1),auto_backup_hold_persistence:value});
    const mapped = nativeDevice(raw);
    assert.equal(mapped.autoBackupHoldPersistence,['pending','saved','error'].includes(value) ? value : null);
    assert.equal(mapped.autoBackupHold,true); assert.equal(mapped.autoBackupHoldVersion,jobID(1)); assert.equal(mapped.native,raw);
  }
  for (const value of ['', ' ', '\t\n', ' observed-version ', '0', jobID(1),undefined,null,false,true,0,1,{},[],['version'],new String('version')]) {
    const mapped = nativeDevice(dev(A,{auto_backup_hold_version:value}));
    assert.equal(mapped.autoBackupHoldVersion,typeof value === 'string' ? value : '');
    assert.equal(mapped.autoBackupHoldPersistence,null);
  }
  const minimal = nativeDevice({udid:A});
  assert.equal(minimal.autoBackupHoldVersion,''); assert.equal(minimal.autoBackupHoldPersistence,null);
});

test('device hold snapshots isolate A/B and never save pending, error or missing persistence during GET',async () => {
  let persistence;
  const f = fixture(({url}) => url.pathname === '/api/status' ? status([
    dev(A,{auto_backup_hold:true,auto_backup_hold_version:'A-version',auto_backup_hold_persistence:persistence}),
    dev(B,{auto_backup_hold:false,auto_backup_hold_version:'B-version'})
  ]) : undefined);
  for (persistence of ['pending','error','saved']) {
    const {items} = await f.api.api('devices');
    assert.deepEqual(items.map(d => [d.id,d.autoBackupHold,d.autoBackupHoldVersion,d.autoBackupHoldPersistence]),[
      [A,true,'A-version',persistence],[B,false,'B-version',null]
    ]);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),Array.from({length:3},() => ['GET','/api/status','',undefined]));
});

test('device resume and hold-retry POST exact isolated URLs and original versions with CSRF, preserving raw DTOs',async () => {
  const versions = {[A]:` ${jobID(1)} \t`,[B]:'B-version:opaque/with+chars'};
  const cases = [[A,'hold-retry'],[B,'hold-retry'],[A,'resume'],[B,'resume']];
  const replies = new Map(cases.map(([id,action]) => [`/api/backup-${action}/${id}`,{
    auto_backup_hold:action === 'hold-retry',auto_backup_hold_version:versions[id],auto_backup_hold_persistence:'saved',
    code:'api.backup_control_updated',message_code:'api.backup_control_updated',params:{},message:'Updated',
    backup_state:'stopped',backing_up:false,auto_backup_enabled:id === A,...(id === B ? {backup_job_id:jobID(2)} : {})
  }]));
  const f = fixture(({url}) => replies.get(url.pathname));
  await f.api.openSession();
  const results = [];
  for (const [id,action] of cases) {
    const body = Object.freeze({holdVersion:versions[id]});
    const result = await f.api.mutate(`devices/${id}/${action}`,body);
    assert.deepEqual(result,replies.get(`/api/backup-${action}/${id}`)); results.push(result);
    for (const field of ['id','task','job','state','canResumeBackup']) assert.equal(Object.hasOwn(result,field),false,field);
    assert.deepEqual(body,{holdVersion:versions[id]});
  }
  assert.deepEqual(results,cases.map(([id,action]) => replies.get(`/api/backup-${action}/${id}`)));
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.href,c.body,c.options.body]),
    cases.map(([id,action]) => ['POST',`https://native.test/api/backup-${action}/${id}`,{hold_version:versions[id]},JSON.stringify({hold_version:versions[id]})]));
  assert.equal(f.calls.length,5,'no hidden status, task, stop, backup start or repeated write');
  for (const c of f.calls.slice(1)) {
    assert.equal(c.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
    assert.equal(c.options.headers['Content-Type'],'application/json'); assert.equal(c.options.headers.Accept,'application/json');
  }
});

test('device hold-retry preserves already-resumed false instead of claiming the hold is still active',async () => {
  const reply = {auto_backup_hold:false,auto_backup_hold_version:'released-version',auto_backup_hold_persistence:'saved',auto_backup_enabled:false};
  const f = fixture(({url}) => url.pathname === `/api/backup-hold-retry/${A}` ? reply : undefined);
  await f.api.openSession();
  const result = await f.api.mutate(`devices/${A}/hold-retry`,{holdVersion:'released-version'});
  assert.deepEqual(result,reply); assert.equal(result.auto_backup_hold,false); assert.equal(result.auto_backup_enabled,false);
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),[['POST',`/api/backup-hold-retry/${A}`,{hold_version:'released-version'}]]);
});

test('device hold mutations require session CSRF and never refresh or write when it is absent or cleared',async () => {
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) { await f.api.openSession(); f.api.setCSRF(''); }
    const before = f.calls.length;
    for (const action of ['resume','hold-retry']) {
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:'version'}),e => e instanceof APIError && e.status === 403 && e.code === 'csrf_required');
    }
    assert.equal(f.calls.length,before);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
});

test('device hold mutations reject missing, wrong, blank versions and extra fields before any fetch',async () => {
  const cases = [undefined,null,[],['version'],false,true,0,1,'','version',{}].map(body => [body,400]);
  for (const holdVersion of [undefined,null,false,true,0,1,{},[],['version'],new String('version'),'',' ','\t\r\n','\u00a0\u3000']) cases.push([{holdVersion},400]);
  for (const extra of [{hold_version:'version'},{job_id:jobID(1)},{deviceId:B},{force:false},{mode:'auto'},{unknown:undefined}]) {
    cases.push([{holdVersion:'version',...extra},501]);
  }
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const action of ['resume','hold-retry']) for (const [body,code] of cases) {
      await assert.rejects(f.api.api(`devices/${A}/${action}`,{method:'POST',body}),errorStatus(code),`${action}: ${JSON.stringify(body)}`);
    }
    assert.equal(f.calls.length,before);
  }
  assert.equal(f.calls.length,1);
});

test('device hold routes reject GET, other methods, queries and aliases without enabling staged resume',async () => {
  const f = fixture(), body = {holdVersion:'version'};
  const session = await f.api.openSession();
  assert.ok(unsupportedOperations.includes('staged-backup-resume')); assert.ok(session.unsupportedOperations.includes('staged-backup-resume'));
  for (const id of [A,B]) for (const action of ['resume','hold-retry']) {
    const path = `devices/${id}/${action}`;
    for (const method of ['GET','PUT','PATCH','DELETE','HEAD','OPTIONS']) await assert.rejects(f.api.api(path,{method}),errorStatus(501));
    await assert.rejects(f.api.api(path,{method:'GET',body}),errorStatus(400));
    await assert.rejects(f.api.mutate(`${path}?holdVersion=version`,body),errorStatus(501));
    await assert.rejects(f.api.mutate(`backup-${action}/${id}`,body),errorStatus(501));
    await assert.rejects(f.api.mutate(`devices/${'x'.repeat(129)}/${action}`,body),errorStatus(400));
  }
  for (const path of [`devices/${A}/resume-backup`,`tasks/${jobID(1)}/resume-backup`,`tasks/${jobID(1)}/hold-retry`]) {
    await assert.rejects(f.api.mutate(path,body),errorStatus(501));
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
});

test('device hold success rejects invalid roots, wrappers and missing evidence with invalid_response 502',async () => {
  for (const action of ['resume','hold-retry']) {
    const valid = {auto_backup_hold:action === 'hold-retry',auto_backup_hold_version:'version',auto_backup_hold_persistence:'saved'};
    const cases = [undefined,null,[],false,true,0,1,'','hold',{}, {result:valid},{ok:true,result:valid},{auto_backup_hold:false},{backup_job_id:jobID(1),backup_state:'starting'}];
    let payload; const f = fixture(({url}) => url.pathname === `/api/backup-${action}/${A}` ? response(payload) : undefined);
    await f.api.openSession();
    for (payload of cases) {
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:'version'}),e => e instanceof APIError && e.status === 502 && e.code === 'invalid_response',JSON.stringify(payload));
    }
    assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname]),cases.map(() => ['POST',`/api/backup-${action}/${A}`]));
  }
});

test('device hold success requires a boolean hold, exact requested version and saved persistence; resume must clear hold',async () => {
  for (const action of ['resume','hold-retry']) {
    const valid = {auto_backup_hold:action === 'hold-retry',auto_backup_hold_version:'123',auto_backup_hold_persistence:'saved'}, cases = [];
    for (const [key,values] of [
      ['auto_backup_hold',[undefined,null,0,1,'','true','false',{},[]]],
      ['auto_backup_hold_version',[undefined,null,false,true,123,'','wrong-version',' 123','123 ','123\n',{},[],['123']]],
      ['auto_backup_hold_persistence',[undefined,null,false,true,0,1,'','pending','error','SAVED',' saved ',{},[],['saved']]]
    ]) for (const value of values) cases.push({...valid,[key]:value});
    if (action === 'resume') cases.push({...valid,auto_backup_hold:true});
    let payload; const f = fixture(({url}) => url.pathname === `/api/backup-${action}/${A}` ? response(payload) : undefined);
    await f.api.openSession();
    for (payload of cases) {
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:'123'}),e => e instanceof APIError && e.status === 502 && e.code === 'invalid_response',`${action}: ${JSON.stringify(payload)}`);
    }
    assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),cases.map(() => ['POST',`/api/backup-${action}/${A}`,{hold_version:'123'}]));
  }
});

test('device hold persistence 500 preserves all failure details and never retries, resumes or starts a task implicitly',async () => {
  const failure = {error:'Current process still holds automatic backup; save failed.',code:'api.backup_hold_save_failed',message_code:'api.backup_hold_save_failed',params:{},
    error_code:'api.backup_hold_save_failed',backup_job_id:jobID(1),backup_state:'stopped',backing_up:false,
    auto_backup_hold:true,auto_backup_hold_version:jobID(1),auto_backup_hold_persistence:'error',auto_backup_enabled:true};
  for (const action of ['resume','hold-retry']) {
    const f = fixture(({url}) => url.pathname === `/api/backup-${action}/${A}` ? response(failure,500) : undefined);
    await f.api.openSession();
    await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:jobID(1)}),e => {
      assert.ok(e instanceof APIError); assert.equal(e.status,500); assert.equal(e.code,failure.code); assert.equal(e.message,failure.error);
      assert.deepEqual(e.details,failure); return true;
    });
    assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.url.search,c.body]),[['POST',`/api/backup-${action}/${A}`,'',{hold_version:jobID(1)}]]);
  }
});

test('device hold stale/stopping 409, missing-device 404 and forbidden 403 retain original details without replay',async () => {
  for (const action of ['resume','hold-retry']) {
    for (const [statusCode,code] of [[409,'api.backup_hold_stale'],[409,'api.backup_stopping'],[404,'api.device_not_found'],[403,'forbidden'],[403,'csrf_required']]) {
      const failure = {error:'Native hold control rejected',code,error_code:code,message_code:code,params:{},guidance:'Refresh device state',
        auto_backup_hold:true,auto_backup_hold_version:'newer-version',auto_backup_hold_persistence:'pending',backup_state:'stopping',backing_up:true};
      const f = fixture(({url}) => url.pathname === `/api/backup-${action}/${A}` ? response(failure,statusCode) : undefined);
      await f.api.openSession();
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:'observed-version'}),e => {
        assert.ok(e instanceof APIError); assert.equal(e.status,statusCode); assert.equal(e.code,code); assert.equal(e.message,failure.error);
        assert.equal(e.guidance,failure.guidance); assert.deepEqual(e.details,failure); return true;
      });
      assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),[['POST',`/api/backup-${action}/${A}`,{hold_version:'observed-version'}]]);
    }
    const plain = fixture(({url}) => url.pathname === `/api/backup-${action}/${A}` ? new Response('Forbidden',{status:403}) : undefined);
    await plain.api.openSession();
    await assert.rejects(plain.api.mutate(`devices/${A}/${action}`,{holdVersion:'version'}),errorStatus(403));
    assert.equal(plain.calls.length,2,'plain 403 must not refresh CSRF or replay the write');
  }
});

test('device hold network and abort failures stay errors without retrying the write',async () => {
  for (const action of ['resume','hold-retry']) for (const [failure,code] of [[new TypeError('socket failed'),'network_error'],[new DOMException('Aborted','AbortError'),'aborted']]) {
    const f = fixture(({url}) => { if (url.pathname === `/api/backup-${action}/${A}`) throw failure; });
    await f.api.openSession();
    await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{holdVersion:'version'}),e => e instanceof APIError && e.status === 0 && e.code === code);
    assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),[['POST',`/api/backup-${action}/${A}`,{hold_version:'version'}]]);
  }
});

test('pair/wifi/encryption map exact native methods/bodies; passwords preserve significant spaces',async () => {
  const f = fixture(({url}) => url.pathname === '/api/webui-session' ? undefined : url.pathname === `/api/pair/${A}` ? response({pairing_state:'checking'},202) : url.pathname.includes('encryption') || url.pathname.includes('changepw') ? response(operation({kind:url.pathname.includes('changepw')?'password':'encryption'}),202) : {message:'submitted'});
  await f.api.openSession();
  await f.api.mutate(`devices/${A}/pair`); await f.api.mutate(`devices/${A}/connect`);
  await f.api.mutate(`devices/${A}/encryption`,{operation:'enable',password:'',newPassword:' new secret '});
  await f.api.mutate(`devices/${A}/encryption`,{operation:'disable',password:' old secret ',newPassword:''});
  await f.api.mutate(`devices/${A}/encryption`,{operation:'change',password:' old secret ',newPassword:' next secret '});
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.body]),[
    ['POST',`/api/pair/${A}`,{}],['POST',`/api/wifi-setup/${A}`,{}],['POST',`/api/encryption/${A}`,{enable:true,password:' new secret '}],
    ['POST',`/api/encryption/${A}`,{enable:false,password:' old secret '}],['POST',`/api/backup-changepw/${A}`,{old:' old secret ',new:' next secret '}]
  ]);
  for (const c of f.calls.slice(1)) assert.equal(c.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
});

test('pair acknowledgement is not a successful pairing and later device states keep error codes',async () => {
  let pairResult = {pairing_state:'checking'}, phone = dev(A,{pairing_state:'unknown'});
  const f = fixture(({url}) => url.pathname === `/api/pair/${A}` ? response(pairResult,202) : url.pathname === '/api/status' ? status([phone]) : undefined);
  await assert.rejects(f.api.mutate(`devices/${A}/pair`),errorStatus(403)); assert.equal(f.calls.length,0);
  await f.api.openSession();
  assert.equal((await f.api.mutate(`devices/${A}/pair`)).pairing_state,'checking');
  for (const pairing_state of ['checking','waiting_for_trust','failed','paired']) {
    phone = dev(A,{pairing_state,pairing_error_code:'synthetic_error',pairing_error:'synthetic detail'});
    const d = (await f.api.api('devices')).items[0];
    assert.equal(d.pairingState,pairing_state); assert.equal(d.paired,pairing_state === 'paired');
    assert.equal(d.pairingErrorCode,'synthetic_error'); assert.equal(d.trustMessage,'synthetic detail');
  }
  for (pairResult of [{},{pairing_state:'paired'},{pairing_state:null}]) await assert.rejects(f.api.mutate(`devices/${A}/pair`),errorStatus(502));
});

test('removed devices GET maps the real DTO exactly, preserves dates and accepts an empty list',async () => {
  const offsetDate = '2026-11-29T08:05:00+08:00';
  let payload = {count:3,devices:[removedDevice(),removedDevice(B,{name:'',device_type:'',last_backup:''}),
    removedDevice('00008110-001234567890001E',{name:'家庭 iPad',device_type:'iPad14,1',removed_at:offsetDate,last_backup:offsetDate})]};
  const f = fixture(({url}) => url.pathname === '/api/removed-devices' ? payload : undefined);
  assert.deepEqual(await f.api.api('removed-devices'),{count:3,items:[
    {id:A,name:'Test phone',productType:'iPhone15,2',removedAt:at(5),lastBackupAt:at(1),backupPreserved:true},
    {id:B,name:'',productType:'',removedAt:at(5),lastBackupAt:null,backupPreserved:true},
    {id:'00008110-001234567890001E',name:'家庭 iPad',productType:'iPad14,1',removedAt:offsetDate,lastBackupAt:offsetDate,backupPreserved:true}
  ]});
  payload = {count:0,devices:[]};
  assert.deepEqual(await f.api.api('removed-devices'),{count:0,items:[]});
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),Array.from({length:2},() => ['GET','/api/removed-devices','',undefined]));
});

test('removed devices reject invalid roots, counts, lists and duplicate identifiers with 502',async () => {
  const valid = {count:1,devices:[removedDevice()]}, cases = [];
  for (const value of [undefined,null,[],false,true,0,1,'',{}]) cases.push(['root',value]);
  for (const count of [undefined,null,false,true,-1,1.5,'1',Number.MAX_SAFE_INTEGER+1,{},[],0,2]) cases.push(['count',{...valid,count}]);
  for (const devices of [undefined,null,false,1,'devices',{},[null],[[]],[false],[{}]]) cases.push(['devices',{...valid,devices}]);
  cases.push(['duplicate udid',{count:2,devices:[removedDevice(),removedDevice(A,{name:'Different name',removed_at:at(6)})]}]);
  let payload; const f = fixture(({url}) => url.pathname === '/api/removed-devices' ? response(payload) : undefined);
  for (const [label,value] of cases) {
    payload = value;
    await assert.rejects(f.api.api('removed-devices'),errorStatus(502),`${label}: ${JSON.stringify(value)}`);
  }
  assert.equal(f.calls.length,cases.length); assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('removed device fields require legal IDs, strings, valid timestamps and strict backup preservation',async () => {
  const invalidDate = [false,true,0,1,{},[],' ','not-a-date','2026-99-99T25:61:00Z','0001-01-01T00:00:00Z'];
  let payload; const f = fixture(({url}) => url.pathname === '/api/removed-devices' ? payload : undefined);
  for (const [key,values] of [
    ['udid',[undefined,null,false,1,{},[],'','x'.repeat(129),'bad_id','bad.id','bad@id','../device','a/b','a\\b','%2F','中文','a\n']],
    ['name',[undefined,null,false,true,0,{},[]]],['device_type',[undefined,null,false,true,0,{},[]]],
    ['removed_at',[undefined,null,'',...invalidDate]],['last_backup',invalidDate],
    ['backup_preserved',[undefined,null,false,0,1,'true','false',{},[]]]
  ]) for (const value of values) {
    payload = {count:1,devices:[removedDevice(A,{[key]:value})]};
    await assert.rejects(f.api.api('removed-devices'),errorStatus(502),`${key}: ${JSON.stringify(value)}`);
  }
  assert.ok(f.calls.every(c => c.options.method === 'GET'));
});

test('remove and reinstate require genuine session CSRF before either backend write',async () => {
  const f = fixture();
  for (const action of ['remove','reinstate']) await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{}),e => e instanceof APIError && e.status === 403 && e.code === 'csrf_required');
  assert.equal(f.calls.length,0);
  for (const csrf of [undefined,'']) {
    const missing = fixture(({url}) => url.pathname === '/api/webui-session' ? {...meta,csrf} : undefined);
    await assert.rejects(missing.api.openSession(),errorStatus(502));
    for (const action of ['remove','reinstate']) await assert.rejects(missing.api.mutate(`devices/${A}/${action}`,{}),errorStatus(403));
    assert.deepEqual(missing.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
  }
});

test('remove and reinstate POST no backend body and return native acknowledgements, never restore jobs',async () => {
  const f = fixture(({url}) => {
    if ([`/api/remove-device/${A}`,`/api/remove-device/${B}`].includes(url.pathname)) return removalReply('remove');
    if ([`/api/restore-device/${A}`,`/api/restore-device/${B}`].includes(url.pathname)) return removalReply('reinstate');
  });
  await f.api.openSession();
  for (const id of [A,B]) for (const action of ['remove','reinstate']) {
    assert.deepEqual(await f.api.mutate(`devices/${id}/${action}`,{}),removalReply(action));
  }
  assert.deepEqual(f.calls.slice(1).map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),[
    ['POST',`/api/remove-device/${A}`,'',undefined],['POST',`/api/restore-device/${A}`,'',undefined],
    ['POST',`/api/remove-device/${B}`,'',undefined],['POST',`/api/restore-device/${B}`,'',undefined]
  ]);
  for (const c of f.calls.slice(1)) { assert.equal(c.body,undefined); assert.equal(c.options.headers['X-IPhoneBackup-CSRF'],meta.csrf); }
});

test('forget POSTs no body to forget-device, needs session CSRF and a genuine acknowledgement',async () => {
  const reply = {code:'api.device_forgotten',message_code:'api.device_forgotten',params:{},message:'Device removed completely.'};
  let payload = reply; const f = fixture(({url}) => url.pathname === `/api/forget-device/${A}` ? response(payload) : undefined);
  await assert.rejects(f.api.mutate(`devices/${A}/forget`,{}),e => e instanceof APIError && e.status === 403 && e.code === 'csrf_required');
  assert.equal(f.calls.length,0);
  await f.api.openSession();
  assert.deepEqual(await f.api.mutate(`devices/${A}/forget`,{}),reply);
  const sent = f.calls[1];
  assert.deepEqual([sent.options.method,sent.url.pathname,sent.url.search,sent.options.body],['POST',`/api/forget-device/${A}`,'',undefined]);
  assert.equal(sent.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
  await assert.rejects(f.api.mutate(`devices/${A}/forget`,{keep:true}),errorStatus(501));
  for (const value of [null,{},{...reply,message_code:'api.device_removed'},{...reply,message_code:undefined}]) {
    payload = value;
    await assert.rejects(f.api.mutate(`devices/${A}/forget`,{}),errorStatus(502),JSON.stringify(value));
  }
});

test('removal acknowledgements reject missing or wrong message codes and invalid removal dates',async () => {
  for (const [action,target] of [['remove','remove-device'],['reinstate','restore-device']]) {
    const valid = removalReply(action), cases = [undefined,null,[],false,true,0,'',{}];
    for (const message_code of [undefined,null,false,1,{},[],'','api.backup_started',action === 'remove' ? 'api.device_restored' : 'api.device_removed']) cases.push({...valid,message_code});
    if (action === 'remove') for (const removed_at of [undefined,null,false,1,{},[],'',' ','not-a-date','2026-99-99T25:61:00Z','0001-01-01T00:00:00Z']) cases.push({...valid,removed_at});
    let payload; const f = fixture(({url}) => url.pathname === `/api/${target}/${A}` ? response(payload) : undefined);
    await f.api.openSession();
    for (const value of cases) {
      payload = value;
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{}),errorStatus(502),`${action}: ${JSON.stringify(value)}`);
    }
    assert.equal(f.calls.length,cases.length+1);
    assert.ok(f.calls.slice(1).every(c => c.options.method === 'POST' && c.options.body === undefined));
  }
});

test('removed-device routes reject invalid IDs, queries, bodies, methods and legacy deletion without writes',async () => {
  const cases = [];
  for (const method of ['POST','PUT','PATCH','DELETE','HEAD','OPTIONS']) cases.push(['removed-devices',{method},501]);
  for (const body of [{},null,[],false,'']) cases.push(['removed-devices',{body},400]);
  for (const query of ['unknown=1','unknown','limit=1','force=true','unknown=1&unknown=2']) cases.push([`removed-devices?${query}`,{},501]);
  for (const action of ['remove','reinstate']) {
    const path = `devices/${A}/${action}`;
    for (const method of ['GET','PUT','PATCH','DELETE','HEAD','OPTIONS']) cases.push([path,{method},501]);
    for (const id of ['','x'.repeat(129),'bad_id','bad.id','bad@id','%E4%B8%AD','%20','a%2Fb','a%5Cb']) cases.push([`devices/${id}/${action}`,{method:'POST',body:{}},400]);
    for (const query of ['unknown=1','unknown','deleteBackups=true','force=false','unknown=1&unknown=2']) cases.push([`${path}?${query}`,{method:'POST',body:{}},501]);
    for (const body of [null,[],['backup'],false,true,0,1,'','remove']) cases.push([path,{method:'POST',body},400]);
    for (const body of [{deleteBackups:true},{deleteBackups:false},{deleteBackups:null},{force:false},{udid:B},{unknown:null}]) cases.push([path,{method:'POST',body},501]);
  }
  for (const body of [{},{deleteBackups:false},{deleteBackups:true}]) cases.push([`devices/${A}`,{method:'DELETE',body},501]);
  // Authenticate too: a missing CSRF token must not mask unsafe routing or body handling.
  const f = fixture();
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const [route,options,code] of cases) await assert.rejects(f.api.api(route,options),errorStatus(code),`${options.method || 'GET'} ${route}: ${JSON.stringify(options.body)}`);
    assert.equal(f.calls.length,before);
  }
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/webui-session']]);
});

test('removed-device reads and mutations propagate original 401/403/409/500 errors without retry or tasks',async () => {
  for (const [route,method,target] of [
    ['removed-devices','GET','/api/removed-devices'],
    [`devices/${A}/remove`,'POST',`/api/remove-device/${A}`],
    [`devices/${A}/reinstate`,'POST',`/api/restore-device/${A}`]
  ]) for (const [statusCode,code] of [[401,'unauthorized'],[403,'csrf_required'],[409,'busy'],[500,'persistence_failed']]) {
    const failure = {error:'Native admission failure',code,error_code:code};
    const f = fixture(({url}) => url.pathname === target ? response(failure,statusCode) : undefined);
    if (method !== 'GET') await f.api.openSession();
    await assert.rejects(method === 'GET' ? f.api.api(route) : f.api.mutate(route,{}),error => {
      assert.ok(error instanceof APIError); assert.equal(error.status,statusCode); assert.equal(error.code,code);
      assert.equal(error.message,failure.error); assert.deepEqual(error.details,failure); return true;
    });
    const calls = f.calls.filter(c => c.url.pathname !== '/api/webui-session');
    assert.deepEqual(calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),[[method,target,'',undefined]]);
  }
});

test('removed devices GET supports pre-aborted and in-flight AbortSignal cancellation',{timeout:5000},async () => {
  const pre = new AbortController(), untouched = fixture(); pre.abort();
  await assert.rejects(untouched.api.api('removed-devices',{signal:pre.signal}),e => e instanceof APIError && e.code === 'aborted');
  assert.equal(untouched.calls.length,0);
  const controller = new AbortController(), started = Promise.withResolvers(); let abortEvents = 0;
  const f = fixture(({url,options}) => {
    if (url.pathname !== '/api/removed-devices') return;
    return new Promise((resolve,reject) => {
      options.signal.addEventListener('abort',() => { abortEvents++; reject(new DOMException('Aborted','AbortError')); },{once:true});
      started.resolve(options.signal);
    });
  });
  const pending = f.api.api('removed-devices',{signal:controller.signal,timeoutMs:1000});
  const rejected = assert.rejects(pending,e => e instanceof APIError && e.status === 0 && e.code === 'aborted');
  const signal = await Promise.race([started.promise,rejected.then(() => assert.fail('Request ended before fetch started'))]);
  assert.ok(signal instanceof AbortSignal); assert.equal(signal.aborted,false);
  controller.abort(); assert.equal(signal.aborted,true); assert.equal(abortEvents,1); await rejected;
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),[['GET','/api/removed-devices','',undefined]]);
});

test('status removedDeviceCount preserves safe nonnegative integers and never invents zero',async () => {
  for (const [value,expected] of [
    ...[0,1,3,Number.MAX_SAFE_INTEGER].map(value => [value,value]),
    ...[undefined,null,false,true,-1,1.5,'0','3','',Number.MAX_SAFE_INTEGER+1,NaN,Infinity,{},[]].map(value => [value,null])
  ]) {
    const payload = status([]); if (value !== undefined) payload.removed_device_count = value;
    const f = fixture(({url}) => url.pathname === '/api/status' ? payload : undefined);
    assert.equal((await f.api.api('status')).removedDeviceCount,expected,`removed_device_count: ${String(value)}`);
    assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[['GET','/api/status']]);
  }
});

test('locale preserves Chinese/English using iphonebackup_lang, never platform user locale APIs',async () => {
  const f = fixture(); assert.equal((await f.api.api('locale')).locale,'zh-CN');
  await f.api.mutate('locale',{preference:'en'},'PUT'); assert.match(f.cookie(),/^iphonebackup_lang=en;/); assert.equal((await f.api.api('locale')).locale,'en');
  await f.api.mutate('locale',{preference:'zh-CN'},'PUT'); assert.equal((await f.api.api('locale')).locale,'zh-CN');
  await assert.rejects(f.api.mutate('locale',{preference:'fr'},'PUT'),errorStatus(400)); assert.equal(f.calls.length,0);
});

const backupIndex = (udid = A, extra = {}) => ({
  schema_version:1,source_key:`local:${udid}`,revision:'',
  overview:{status:'available',freshness:'current',size_bytes:0,encrypted:false},
  file_list:{status:'available',freshness:'current',entry_count:0,preview_count:0,complete:false,csv_available:false,entries:[]},refresh:{state:'idle'},...extra
});

test('backup index works offline without status, isolates A/B routes and preserves false/zero/null snapshots',async () => {
  const snapshots = {[A]:backupIndex(A),[B]:backupIndex(B,{revision:'b-revision',overview:{status:'unavailable',size_bytes:null,encrypted:null},file_list:{status:'unavailable',entry_count:null}})};
  const expected = structuredClone(snapshots);
  const f = fixture(({url}) => {
    if (url.pathname === `/api/backup-index/${A}`) return snapshots[A];
    if (url.pathname === `/api/backup-index/${B}`) return snapshots[B];
    if (url.pathname === '/api/status') return response({error:'No phone connected'},503);
  });
  const first = await f.api.api(`devices/${A}/backup-index`);
  assert.deepEqual(first,expected[A]);
  assert.deepEqual(await f.api.api(`devices/${B}/backup-index`),expected[B]);
  assert.deepEqual(first,expected[A]);
  assert.deepEqual(await f.api.api(`devices/${A}/backup-index`),expected[A]);
  assert.deepEqual(snapshots,expected);
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname,c.url.search,c.options.body]),[
    ['GET',`/api/backup-index/${A}`,'',undefined],['GET',`/api/backup-index/${B}`,'',undefined],['GET',`/api/backup-index/${A}`,'',undefined]
  ]);
});

test('backup index POST requires session CSRF and forwards the real token with no backend body',async () => {
  const f = fixture(({url}) => {
    for (const id of [A,B]) if (url.pathname === `/api/backup-index/${id}`) return response(backupIndex(id),202);
  });
  await assert.rejects(f.api.mutate(`devices/${A}/backup-index`,{}),e => e instanceof APIError && e.status === 403 && e.code === 'csrf_required');
  await assert.rejects(f.api.api(`devices/${B}/backup-index`,{method:'POST'}),errorStatus(403));
  assert.equal(f.calls.length,0);
  await f.api.openSession();
  assert.deepEqual(await f.api.mutate(`devices/${A}/backup-index`,{}),backupIndex(A));
  assert.deepEqual(await f.api.api(`devices/${B}/backup-index`,{method:'POST'}),backupIndex(B));
  assert.deepEqual(f.calls.map(c => [c.options.method,c.url.pathname]),[
    ['GET','/api/webui-session'],['POST',`/api/backup-index/${A}`],['POST',`/api/backup-index/${B}`]
  ]);
  for (const c of f.calls.slice(1)) {
    assert.equal(c.options.headers['X-IPhoneBackup-CSRF'],meta.csrf);
    assert.equal(c.options.body,undefined); assert.equal(c.body,undefined); assert.equal(c.url.search,'');
  }
});

test('backup index rejects queries, historical points, invalid IDs, write bodies and PUT before backend access',async () => {
  const f = fixture(), path = `devices/${A}/backup-index`, cases = [];
  for (const query of ['unknown=1','unknown','category=overview',`point=${P}`,`point_id=${P}`,'point=','revision=','force=false','unknown=1&unknown=2']) {
    cases.push([`${path}?${query}`,{},501]);
  }
  for (const id of ['', 'x'.repeat(129),'bad_id','bad.id','bad@id','%E4%B8%AD','%20','a%2Fb','a%5Cb']) {
    for (const method of ['GET','POST']) cases.push([`devices/${id}/backup-index`,{method},400]);
  }
  for (const body of [null,[],['point'],false,true,0,1,'','refresh']) cases.push([path,{method:'POST',body},400]);
  for (const body of [{force:false},{point:P},{point_id:P},{unknown:null},{revision:''}]) cases.push([path,{method:'POST',body},501]);
  cases.push([path,{method:'PUT',body:{}},501]);
  // Validation must precede CSRF admission as well as an authenticated write.
  for (const authenticated of [false,true]) {
    if (authenticated) await f.api.openSession();
    const before = f.calls.length;
    for (const [route,options,code] of cases) {
      await assert.rejects(f.api.api(route,options),errorStatus(code),`${options.method || 'GET'} ${route}: ${JSON.stringify(options.body)}`);
    }
    assert.equal(f.calls.length,before);
  }
  assert.deepEqual(f.calls.map(c => c.url.pathname),['/api/webui-session']);
});

test('backup index rejects every invalid top-level schema field with 502 for GET and POST',async () => {
  const valid = backupIndex(), cases = [];
  for (const value of [undefined,null,[],[valid],false,true,0,1,'','index',{}]) cases.push(['root',value]);
  for (const [key,values] of [
    ['schema_version',[undefined,null,false,true,0,-1,2,1.5,'1','',{},[]]],
    ['source_key',[undefined,null,false,true,0,1,'',{},[]]],
    ['revision',[undefined,null,false,true,0,1,{},[]]],
    ...['overview','file_list','refresh'].map(key => [key,[undefined,null,false,true,0,1,'','object',[]]])
  ]) for (const value of values) cases.push([`${key}: ${JSON.stringify(value)}`,{...valid,[key]:value}]);
  for (const method of ['GET','POST']) {
    let payload;
    const f = fixture(({url}) => url.pathname === `/api/backup-index/${A}` ? response(payload) : undefined);
    if (method === 'POST') await f.api.openSession();
    const before = f.calls.length;
    for (const [label,value] of cases) {
      payload = value;
      await assert.rejects(f.api.api(`devices/${A}/backup-index`,{method}),errorStatus(502),`${method} ${label}`);
    }
    assert.deepEqual(f.calls.slice(before).map(c => [c.options.method,c.url.pathname]),cases.map(() => [method,`/api/backup-index/${A}`]));
  }
});

test('backup index rejects malformed rendered fields but accepts empty and quoted legacy records',async () => {
  const invalid = [
    {overview:{}}, {refresh:{}}, {file_list:{}},
    ...['false',0,{},[]].map(encrypted => ({overview:{status:'available',encrypted}})),
    ...[-1,1.5,'0',Number.MAX_SAFE_INTEGER+1].flatMap(value => [{overview:{status:'available',size_bytes:value}},{file_list:{status:'available',entry_count:value}}]),
    ...[{},'not a list',false,[null],[[]],[{relative_path:{}}],[{domain:1}],[{fields:'bad'}],[{fields:[{}]}]].map(entries => ({file_list:{status:'available',entries}})),
    ...['complete','csv_available'].flatMap(key => ['false',null,0].map(value => ({file_list:{status:'available',[key]:value}})))
  ];
  let data; const f = fixture(({url}) => url.pathname === `/api/backup-index/${A}` ? data : undefined);
  for (const fields of invalid) { data = backupIndex(A,fields); await assert.rejects(f.api.api(`devices/${A}/backup-index`),errorStatus(502)); }
  for (const entries of [null,[],[{file_id:'id',domain:'HomeDomain',relative_path:'a,"b"\r\nend',flags:1}],[{fields:['<tag>','quoted,"value"']}]] ) {
    data = backupIndex(); data.file_list.entries = entries;
    assert.deepEqual(await f.api.api(`devices/${A}/backup-index`),data);
  }
});

test('backup index propagates external cancellation to an unfinished GET/POST fetch and reports aborted',{timeout:5000},async () => {
  for (const method of ['GET','POST']) {
    const controller = new AbortController(), started = Promise.withResolvers();
    let abortEvents = 0;
    const f = fixture(({url,options}) => {
      if (url.pathname !== `/api/backup-index/${A}`) return;
      return new Promise((resolve,reject) => {
        options.signal.addEventListener('abort',() => {
          abortEvents++; reject(new DOMException('Aborted','AbortError'));
        },{once:true});
        started.resolve(options.signal);
      });
    });
    if (method === 'POST') await f.api.openSession();
    const pending = f.api.api(`devices/${A}/backup-index`,{method,signal:controller.signal,timeoutMs:1000});
    const rejected = assert.rejects(pending,e => e instanceof APIError && e.status === 0 && e.code === 'aborted');
    const signal = await Promise.race([started.promise,rejected.then(() => assert.fail('Request ended before fetch started'))]);
    assert.ok(signal instanceof AbortSignal); assert.equal(signal.aborted,false); assert.equal(abortEvents,0);
    controller.abort();
    assert.equal(signal.aborted,true); assert.equal(abortEvents,1);
    await rejected;
    assert.deepEqual(f.calls.filter(c => c.url.pathname !== '/api/webui-session').map(c => [c.options.method,c.url.pathname]),[[method,`/api/backup-index/${A}`]]);
  }
});

test('USB discovery carries explicit ownership and never invents daemon confirmation', async () => {
  const idle={supported:true,confirmed:true,requested:false,active:false,token:'',expires_at:0,retained_devices:0};
  let state=idle,writes=0;
  const f=fixture(({url,options,body})=>{
    if(url.pathname!=='/api/usb-discovery')return;
    if(options.method==='GET')return state;
    assert.deepEqual(Object.keys(body).sort(),['action','expected_token','token']);
    if(state.token!==body.expected_token&&state.token!==body.token || body.action==='start'&&state.token===body.token&&!state.requested)
      return response({error:'usb_discovery_conflict',code:'usb_discovery_conflict',usb_discovery:state},409);
    if(body.action==='start'&&state.token===body.token)return state;
    writes++;state={...idle,token:body.token,confirmed:false,requested:body.action==='start',expires_at:body.action==='start'?1:0};return response(state,202);
  });
  await f.api.openSession();const initial=await f.api.api('usb-discovery');
  const owner={token:'e'.repeat(32),expected_token:initial.token};
  assert.deepEqual(await f.api.mutate('usb-discovery',{action:'start',...owner}),state);assert.equal(state.confirmed,false);
  assert.deepEqual(f.calls.at(-1).body,{action:'start',...owner});
  await f.api.mutate('usb-discovery',{action:'start',...owner});assert.equal(writes,1);
  await f.api.mutate('usb-discovery',{action:'stop',...owner},'POST',{keepalive:true});assert.equal(f.calls.at(-1).options.keepalive,true);
  await assert.rejects(f.api.mutate('usb-discovery',{action:'start',...owner}),e=>e.status===409&&e.code==='usb_discovery_conflict');
  const count=f.calls.length;
  for(const body of [{action:'start'},{action:'stop'}, {action:'start',token:owner.token}, {action:'start',...owner,expected_token:null},
    {action:'start',...owner,token:'synthetic-discovery'}, {action:'start',...owner,expected_token:'old-window'},
    {action:'scan',...owner},{action:'start',...owner,extra:true}])await assert.rejects(f.api.mutate('usb-discovery',body));
  assert.equal(f.calls.length,count,'invalid ownership must fail before fetch');
});

test('USB discovery rejects malformed statuses and mismatched operation acknowledgements',async()=>{
  const owner={token:'e'.repeat(32),expected_token:''},valid={supported:true,confirmed:false,requested:true,active:false,token:owner.token,expires_at:1,retained_devices:0};
  for(const extra of [{active:'yes'},{token:''},{token:'synthetic-discovery'},{token:17},{confirmed:null},{expires_at:-1},{retained_devices:0.5},
    {active:true,confirmed:true,requested:false},{active:true,confirmed:true,expires_at:0}]){
    const f=fixture(({url})=>url.pathname==='/api/usb-discovery'?{...valid,...extra}:undefined);
    await assert.rejects(f.api.api('usb-discovery'),errorStatus(502));
  }
  for(const action of ['start','stop'])for(const extra of [{token:'f'.repeat(32)},{supported:false},action==='start'?{requested:false}:{requested:true}]){
    const reply={...valid,...(action==='stop'?{requested:false,expires_at:0}:{}),...extra};
    const f=fixture(({url})=>url.pathname==='/api/usb-discovery'?reply:undefined);await f.api.openSession();
    await assert.rejects(f.api.mutate('usb-discovery',{action,...owner}),errorStatus(502));
  }
});

// ---- history saving (sealing) ----
import {nativeSealing} from '../webui/js/native-api.js';
const W = 'e'.repeat(32), ATTEMPT = 'f'.repeat(32);
const sealingStatesAll = ['queued','running','stopping','paused','failed','data_suspect','discarding'];
const sealingTaskState = {queued:'archiving',running:'archiving',stopping:'archiving',discarding:'archiving',paused:'paused',failed:'failed',data_suspect:'failed'};
const sealingOp = (state,extra = {}) => ({attempt_id:ATTEMPT,store_id:'d'.repeat(32),work_id:W,epoch_id:'9'.repeat(32),job_id:jobID(1),state,
  phase:state === 'running' ? 'syncing' : '',scanned_files:120,synced_files:80,bytes:4096,pending_count:1,
  can_pause:['queued','running'].includes(state),can_retry:['paused','failed'].includes(state),can_discard:['failed','data_suspect'].includes(state),updated_at:at(3),...extra});

test('history saving operation maps all seven states into the UI model without inventing totals',() => {
  for (const state of sealingStatesAll) {
    const d = nativeDevice(dev(A,{sealing_operation:sealingOp(state,{error_code:state === 'failed' ? 'api.history_capacity' : undefined,pending_count:2})}));
    assert.deepEqual(d.sealing,{attemptId:ATTEMPT,workId:W,jobId:jobID(1),state,phase:state === 'running' ? 'syncing' : '',
      scannedFiles:120,syncedFiles:80,bytes:4096,pendingCount:2,errorCode:state === 'failed' ? 'api.history_capacity' : '',
      canPause:['queued','running'].includes(state),canRetry:['paused','failed'].includes(state),canDiscard:['failed','data_suspect'].includes(state),updatedAt:at(3)});
    for (const key of ['percent','total','totalFiles','totalBytes','eta','remaining'])assert.equal(key in d.sealing,false,key);
  }
});

test('history saving operation fills defaults for omitted fields and never infers permissions',() => {
  assert.deepEqual(nativeSealing({state:'queued'}),{attemptId:'',workId:'',jobId:'',state:'queued',phase:'',scannedFiles:0,syncedFiles:0,bytes:0,pendingCount:0,
    errorCode:'',canPause:false,canRetry:false,canDiscard:false,updatedAt:''});
  const loose = nativeSealing({state:'failed',can_pause:1,can_retry:'true',can_discard:{},scanned_files:-1,synced_files:1.5,bytes:'9',pending_count:null,
    attempt_id:7,work_id:null,job_id:[],phase:3,error_code:false,updated_at:'0001-01-01T00:00:00Z'});
  assert.deepEqual(loose,{attemptId:'',workId:'',jobId:'',state:'failed',phase:'',scannedFiles:0,syncedFiles:0,bytes:0,pendingCount:0,
    errorCode:'',canPause:false,canRetry:false,canDiscard:false,updatedAt:''});
  // The backend alone decides what may be done, so a failed state without can_* offers nothing.
  assert.equal(nativeSealing({state:'running',phase:'publishing',can_pause:false}).canPause,false);
});

test('history saving operation is absent for unknown states, non-objects and devices without pending work',() => {
  for (const value of [undefined,null,'running',7,[],{}, {state:''},{state:'done'},{state:'RUNNING'},{state:'sealing'},{phase:'syncing'}])assert.equal(nativeSealing(value),null);
  assert.equal(nativeDevice(dev()).sealing,null);
  assert.equal(nativeDevice(dev(A,{sealing_operation:{state:'idle'}})).sealing,null);
});

test('task list maps the job named by the history saving operation and leaves every other job alone',async () => {
  for (const state of sealingStatesAll) {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(A,{sealing_operation:sealingOp(state)})]);
      if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(3,A,{history_committed:true,point_id:P}),job(1,A,{history_state:'pending'})],has_more:false,recording_status:'ready'};
    });
    const items = (await f.api.api('tasks')).items, mine = items.find(x => x.id === jobID(1)), other = items.find(x => x.id === jobID(3));
    assert.equal(mine.state,sealingTaskState[state],state); assert.equal(mine.sealing,state); assert.equal(mine.backupId,null);
    assert.equal(mine.failure?.code || '',sealingTaskState[state] === 'failed' ? 'failed' : '');
    assert.equal(other.state,'succeeded'); assert.equal('sealing' in other,false); assert.equal(other.backupId,P);
  }
});

test('task list ignores a history saving operation that names another job or another device',async () => {
  for (const [op,owner] of [[sealingOp('failed',{job_id:jobID(9)}),A],[sealingOp('failed'),B],[{...sealingOp('failed'),job_id:undefined},A],[{...sealingOp('failed'),state:'gone'},A]]) {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(A,owner === A ? {sealing_operation:op} : {}),dev(B,owner === B ? {sealing_operation:op} : {})]);
      if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(1,A,{history_committed:true,point_id:P})],has_more:false,recording_status:'ready'};
    });
    const task = (await f.api.api('tasks')).items[0];
    assert.equal(task.state,'succeeded'); assert.equal('sealing' in task,false); assert.equal(task.failure,null); assert.equal(task.backupId,P);
  }
});

test('paused history state alone is shown as paused rather than failed or unknown',async () => {
  const f = fixture(({url}) => {
    if (url.pathname === '/api/status') return status([dev()]);
    if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(1,A,{history_state:'paused'})],has_more:false,recording_status:'ready'};
  });
  const task = (await f.api.api('tasks')).items[0];
  assert.equal(task.state,'paused'); assert.equal('sealing' in task,false); assert.equal(task.failure,null); assert.equal(task.backupId,null);
});

test('history saving pause, retry and discard send the contract method, path, body and CSRF header',async () => {
  const seen = [];
  const f = fixture(({url,options,body}) => {
    if (!url.pathname.startsWith(`/api/backup-history/${A}/sealing`)) return undefined;
    seen.push({method:options.method,path:url.pathname,search:url.search,body,csrf:options.headers['X-IPhoneBackup-CSRF']});
    const state = url.pathname.endsWith('/sealing-pause') ? 'stopping' : url.pathname.endsWith('/sealing-retry') ? 'queued' : 'discarding';
    return response({operation:sealingOp(state)},202);
  });
  await f.api.openSession();
  const paused = await f.api.mutate(`devices/${A}/sealing-pause`,{attemptId:ATTEMPT});
  assert.deepEqual(Object.keys(paused),['operation']); assert.equal(paused.operation.state,'stopping'); assert.equal(paused.operation.workId,W);
  assert.equal((await f.api.mutate(`devices/${A}/sealing-pause`,{attemptId:'seal-1766565000123456789'})).operation.state,'stopping');
  assert.equal((await f.api.mutate(`devices/${A}/sealing-pause`,{attemptId:''})).operation.state,'stopping');
  assert.equal((await f.api.mutate(`devices/${A}/sealing-retry`,{workId:W})).operation.state,'queued');
  assert.equal((await f.api.mutate(`devices/${A}/sealing-discard`,{workId:W})).operation.state,'discarding');
  assert.deepEqual(seen,[
    {method:'POST',path:`/api/backup-history/${A}/sealing-pause`,search:'',body:{attempt_id:ATTEMPT},csrf:meta.csrf},
    {method:'POST',path:`/api/backup-history/${A}/sealing-pause`,search:'',body:{attempt_id:'seal-1766565000123456789'},csrf:meta.csrf},
    {method:'POST',path:`/api/backup-history/${A}/sealing-pause`,search:'',body:{attempt_id:''},csrf:meta.csrf},
    {method:'POST',path:`/api/backup-history/${A}/sealing-retry`,search:'',body:{work_id:W},csrf:meta.csrf},
    {method:'DELETE',path:`/api/backup-history/${A}/sealing/${W}`,search:'',body:{confirm:W},csrf:meta.csrf}
  ]);
});

test('history saving actions require a session and reject malformed input before any request',async () => {
  const anonymous = fixture();
  for (const [action,body] of [['sealing-pause',{attemptId:ATTEMPT}],['sealing-retry',{workId:W}],['sealing-discard',{workId:W}]])
    await assert.rejects(anonymous.api.mutate(`devices/${A}/${action}`,body),e => e.status === 403 && e.code === 'csrf_required');
  assert.equal(anonymous.calls.length,0);

  const f = fixture(); await f.api.openSession(); const before = f.calls.length;
  for (const action of ['sealing-pause','sealing-retry','sealing-discard']) {
    for (const body of [null,[],'x',7]) await assert.rejects(f.api.mutate(`devices/${A}/${action}`,body),errorStatus(400));
    const valid = action === 'sealing-pause' ? {attemptId:ATTEMPT} : {workId:W};
    for (const extra of [{confirm:W},{work_id:W},{attempt_id:ATTEMPT},{force:true},action === 'sealing-pause' ? {workId:W} : {attemptId:ATTEMPT}])
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{...valid,...extra}),errorStatus(501));
    for (const method of ['GET','PUT','PATCH','DELETE']) await assert.rejects(f.api.api(`devices/${A}/${action}`,{method,...(method === 'GET' ? {} : {body:valid})}),errorStatus(501));
  }
  for (const attemptId of [undefined,null,7,{},'a b','../x','a/b','x'.repeat(129),'中文'])
    await assert.rejects(f.api.mutate(`devices/${A}/sealing-pause`,{attemptId}),errorStatus(400));
  for (const action of ['sealing-retry','sealing-discard'])
    for (const workId of [undefined,null,7,{},'',W.slice(1),W+'e',W.toUpperCase(),'../'+W.slice(3),'g'.repeat(32),`${W}?x=1`])
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,{workId}),errorStatus(400));
  for (const id of ['../other','a b','']) await assert.rejects(f.api.mutate(`devices/${id}/sealing-retry`,{workId:W}));
  for (const path of [`backup-history/${A}/sealing-pause`,`backup-history/${A}/sealing-retry`,`backup-history/${A}/sealing/${W}`,`devices/${A}/sealing`,`devices/${A}/sealing/${W}`])
    await assert.rejects(f.api.mutate(path,{workId:W}),errorStatus(501));
  assert.equal(f.calls.length,before);
});

test('history saving actions reject an unrecognizable acknowledgement and preserve backend refusals',async () => {
  for (const reply of [{},{operation:null},{operation:{}},{operation:{state:'done'}},{state:'queued'},[]]) {
    const f = fixture(({url}) => url.pathname.startsWith(`/api/backup-history/${A}/sealing`) ? response(reply,202) : undefined);
    await f.api.openSession();
    await assert.rejects(f.api.mutate(`devices/${A}/sealing-pause`,{attemptId:ATTEMPT}),errorStatus(502));
    await assert.rejects(f.api.mutate(`devices/${A}/sealing-retry`,{workId:W}),errorStatus(502));
    await assert.rejects(f.api.mutate(`devices/${A}/sealing-discard`,{workId:W}),errorStatus(502));
    assert.equal(f.calls.length,4);
  }
  for (const [code,http] of [['api.history_sealing_not_discardable',409],['api.history_pending_work',409],['api.history_sealing_writeback_failed',409],['api.history_conflict',409],['api.busy',409],['api.history_unavailable',503]]) {
    const f = fixture(({url}) => url.pathname.startsWith(`/api/backup-history/${A}/sealing`) ? response({code,message_code:code,params:{},error:'refused',error_code:code},http) : undefined);
    await f.api.openSession();
    for (const [action,body] of [['sealing-pause',{attemptId:ATTEMPT}],['sealing-retry',{workId:W}],['sealing-discard',{workId:W}]])
      await assert.rejects(f.api.mutate(`devices/${A}/${action}`,body),e => e instanceof APIError && e.status === http && e.code === code);
    // A refused write is reported once, never repeated behind the user's back.
    assert.equal(f.calls.length,4);
  }
});

test('history saving marks the phone part of its task as finished, so no keep-connected notice is shown',async () => {
  const {backupConnectionNoticeHTML,phonePhaseComplete,wifiReconnectHint} = await import('../webui/js/backup-handoff.js');
  const {deviceAttention} = await import('../webui/js/task-attention.js');
  const {taskStateLabel} = await import('../webui/js/prepared-view.js');
  const keep = /请保持|不要拔线|等待应用明确提示/;
  const read = async (deviceExtra,jobExtra) => {
    const f = fixture(({url}) => {
      if (url.pathname === '/api/status') return status([dev(A,deviceExtra)]);
      if (url.pathname.startsWith('/api/backup-jobs/')) return {jobs:[job(1,A,jobExtra)],has_more:false,recording_status:'ready'};
    });
    return {task:(await f.api.api('tasks')).items[0], device:(await f.api.api('devices')).items[0]};
  };
  const offline = device => ({...device,connected:false,usbOnline:false,wifiOnline:false,wifiRequested:true,wifiState:'enabled'});
  // Resumed in the background: the job record is already finished. In the foreground the backup job is still running.
  const background = [{},{history_state:'pending'}], foreground = transport => [{backing_up:true,backup_job_id:jobID(1)},{state:'running',completed_at:undefined,transport}];
  for (const [deviceExtra,jobExtra] of [background,foreground('usb'),foreground('network')]) {
    for (const state of ['queued','running','stopping','discarding']) {
      const {task,device} = await read({...deviceExtra,sealing_operation:sealingOp(state)},jobExtra);
      assert.equal(task.state,'archiving'); assert.equal(phonePhaseComplete(task),true,state);
      assert.equal(task.devicePhaseCompletedAt,jobExtra.state === 'running' ? at(3) : at(2));
      const notice = backupConnectionNoticeHTML(task,device);
      assert.doesNotMatch(notice,keep); assert.match(notice,/手机部分已完成/);
      // While a failed backup is being discarded the card must not say it is being saved.
      assert.equal(/NAS 正在保存备份/.test(notice),state !== 'discarding',state); assert.equal(/正在丢弃这次没有保存成功的备份。/.test(notice),state === 'discarding',state);
      assert.equal(taskStateLabel(task,value => value),state === 'discarding' ? '正在丢弃' : 'archiving',state);
      assert.equal(deviceAttention(task),null);
      assert.equal(wifiReconnectHint(offline(device),task),'');
    }
    for (const state of ['paused','failed','data_suspect']) {
      const {task,device} = await read({...deviceExtra,sealing_operation:sealingOp(state)},jobExtra);
      assert.equal(phonePhaseComplete(task),true,state); assert.equal(backupConnectionNoticeHTML(task,device),''); assert.equal(deviceAttention(task),null);
    }
  }
  // Without a timestamp from the backend the start of the job is still enough to say "the phone is done".
  const bare = await read({backing_up:true,backup_job_id:jobID(1),sealing_operation:sealingOp('running',{updated_at:undefined})},{state:'running',completed_at:undefined});
  assert.equal(bare.task.devicePhaseCompletedAt,at(1));
  // A backup that is still talking to the phone keeps the existing notice.
  const plain = await read({backing_up:true,backup_job_id:jobID(1)},{state:'running',completed_at:undefined,transport:'usb'});
  assert.equal('devicePhaseCompletedAt' in plain.task,false); assert.equal(phonePhaseComplete(plain.task),false);
  assert.match(backupConnectionNoticeHTML(plain.task,plain.device),/请保持 USB 连接/);
  // So does a job that the history saving operation does not name.
  const other = await read({backing_up:true,backup_job_id:jobID(1),sealing_operation:sealingOp('running',{job_id:jobID(9)})},{state:'running',completed_at:undefined,transport:'usb'});
  assert.equal(phonePhaseComplete(other.task),false); assert.match(backupConnectionNoticeHTML(other.task,other.device),keep);
});
