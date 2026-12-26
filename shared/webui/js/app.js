import {api,openSession,mutate} from './api.js?v=1.3.0-20261224-native-1';
import {t,getLocale,saveLocalePreference} from './i18n.js?v=1.3.0-20261224-native-1';
import {escapeHTML as esc,bytes,date,stateLabel,active,batteryIcon,afterTransition} from './ui.js?v=1.3.0-20261224-native-1';
import {deviceModelName,deviceOSName} from './device-models.js?v=1.3.0-20261224-native-1';
import {deviceKind,deviceArtwork,deviceArtworkAttributes,deviceThumbnailHTML,shortDeviceModel} from './device-presentation.js?v=1.3.0-20261224-native-1';
import {storagePathLabel} from './storage-location.js?v=1.3.0-20261224-native-1';
import {install} from './more.js?v=1.3.0-20261224-native-1';
import {installEdgeBack} from './edge-back.js?v=1.3.0-20261224-native-1';
import {backupView,sameBackupRecords,backupDisplayDeviceId,backupAvailable,backupVerificationLabel,canCancelTask,primaryDeviceTask,recentBackupFailure} from './backup-model.js?v=1.3.0-20261224-native-1';
import {createTaskHistory} from './task-history.js?v=1.3.0-20261224-native-1';
import {taskKindLabel,taskStateLabel} from './prepared-view.js?v=1.3.0-20261224-native-1';
import {historySettings,backupPreparationNotice,historyPolicySaveIsComplete,currentOnlyNotice,HISTORY_RETENTION_LABEL,DEFAULT_HISTORY_RETENTION,MAX_HISTORY_RETENTION} from './settings-view.js?v=1.3.0-20261224-native-1';
import {isIdentityError} from './identity-error.js?v=1.3.0-20261224-native-1';
import {backupCancelWarning,backupConnectionNoticeHTML,wifiReconnectHint} from './backup-handoff.js?v=1.3.0-20261224-native-1';
import {createHomeScreenPreview} from './home-screen-preview.js?v=1.3.0-20261224-native-1';
import {renderTaskProgress,taskProgressBrief,policyProgressBrief,sealingProgressBrief} from './task-view.js?v=1.3.0-20261224-native-1';
import {deviceAttentionHTML} from './task-attention.js?v=1.3.0-20261224-native-1';
import {installWorkflow} from './workflow.js?v=1.3.0-20261224-native-1';
import {installHistory} from './history.js?v=1.3.0-20261224-native-1';
import {postRestoreState,postRestoreSummary} from './post-restore.js?v=1.3.0-20261224-native-1';
import {installAppUpdate} from './app-update.js?v=1.3.0-20261224-native-1';
import {installNotifications} from './notifications-view.js?v=1.3.0-20261224-native-1';
import {renderMarkdown} from './markdown.js?v=1.3.0-20261224-native-1';

if(!document.querySelector('link[data-next-style]')){
  const style=document.createElement('link');style.rel='stylesheet';style.dataset.nextStyle='';style.href=new URL('../css/app.css?v=1.3.0-20261224-native-1',import.meta.url).href;document.head.append(style);
}

const $=s=>document.querySelector(s),SC=$('#sc'),el=(t,c,h)=>{const e=document.createElement(t);e.className=c||'';if(h!=null)e.innerHTML=h;return e};
const enc=encodeURIComponent,T=(s,...a)=>esc(t(s,...a));
const I={bell:'<path d="M18 8a6 6 0 00-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9M10 21h4"/>',phone:'<rect x="7" y="2.5" width="10" height="19" rx="2.5"/><path d="M11 18.5h2"/>',clock:'<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',arch:'<rect x="3" y="4" width="18" height="5" rx="1.5"/><path d="M5 9v9a2 2 0 002 2h10a2 2 0 002-2V9M10 13h4"/>',saved:'<rect x="3" y="4" width="18" height="5" rx="1.5"/><path d="M5 9v9a2 2 0 002 2h10a2 2 0 002-2V9M9.2 14.4l2 2 3.6-4"/>',gear:'<circle cx="12" cy="12" r="3"/><path d="M10.2 4.7L10.4 2.1A10 10 0 0 1 13.6 2.1L13.8 4.7A7.5 7.5 0 0 1 15.9 5.6L17.9 3.9A10 10 0 0 1 20.1 6.1L18.4 8.1A7.5 7.5 0 0 1 19.3 10.2L21.9 10.4A10 10 0 0 1 21.9 13.6L19.3 13.8A7.5 7.5 0 0 1 18.4 15.9L20.1 17.9A10 10 0 0 1 17.9 20.1L15.9 18.4A7.5 7.5 0 0 1 13.8 19.3L13.6 21.9A10 10 0 0 1 10.4 21.9L10.2 19.3A7.5 7.5 0 0 1 8.1 18.4L6.1 20.1A10 10 0 0 1 3.9 17.9L5.6 15.9A7.5 7.5 0 0 1 4.7 13.8L2.1 13.6A10 10 0 0 1 2.1 10.4L4.7 10.2A7.5 7.5 0 0 1 5.6 8.1L3.9 6.1A10 10 0 0 1 6.1 3.9L8.1 5.6A7.5 7.5 0 0 1 10.2 4.7Z"/>',back:'<path d="M15 5l-7 7 7 7"/>',chev:'<path d="M9 5l7 7-7 7"/>',x:'<path d="M6 6l12 12M18 6L6 18"/>',ok:'<circle cx="12" cy="12" r="9"/><path d="M8 12.5l3 3 5-6"/>',info:'<circle cx="12" cy="12" r="9"/><path d="M12 11v6m0-10v1"/>',bat:'<rect x="3" y="8" width="16" height="9" rx="2.5"/><path d="M21 11v3"/>',lock:'<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 018 0v3"/>',eye:'<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/>',eyeOff:'<path d="m3 3 18 18M10.6 5.1 12 5c6.5 0 10 7 10 7a20 20 0 0 1-3.1 3.8M6.3 6.3A20 20 0 0 0 2 12s3.5 7 10 7a12 12 0 0 0 5.7-1.7M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',folder:'<path d="M3 7a2 2 0 012-2h4l2 2h8a2 2 0 012 2v8a2 2 0 01-2 2H5a2 2 0 01-2-2z"/>',globe:'<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>',check:'<path d="M5 12.5l4.5 4.5L19 7.5"/>',dl:'<path d="M12 4v11m0 0l-4-4m4 4l4-4M5 19h14"/>',img:'<rect x="3" y="5" width="18" height="14" rx="2.5"/><circle cx="8.5" cy="10" r="1.5"/><path d="M21 16l-5-5-8 8"/>',play:'<path d="M8 5.5v13l11-6.5z"/>',plus:'<path d="M12 5v14M5 12h14"/>',doc:'<path d="M7 3h7l4 4v12a2 2 0 01-2 2H7a2 2 0 01-2-2V5a2 2 0 012-2z"/><path d="M14 3v4h4"/>',cal:'<rect x="4" y="5" width="16" height="15" rx="2.5"/><path d="M4 10h16M8 3v4M16 3v4"/>',down:'<path d="M6 9l6 6 6-6"/>',app:'<rect x="4" y="4" width="7" height="7" rx="2"/><rect x="13" y="4" width="7" height="7" rx="2"/><rect x="4" y="13" width="7" height="7" rx="2"/><rect x="13" y="13" width="7" height="7" rx="2"/>',bolt:'<path d="M13 2 5 13.5h6L10 22l9-12h-6.2z"/>',nas:'<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01M11 7.5h6M11 16.5h6"/>',list:'<path d="M9 7h11M9 12h11M9 17h11M4.5 7h.01M4.5 12h.01M4.5 17h.01"/>',trash:'<path d="M4 7h16M9.5 7V5.2A1.7 1.7 0 0111.2 3.5h1.6a1.7 1.7 0 011.7 1.7V7M6.3 7l.8 11.3a2 2 0 002 1.9h5.8a2 2 0 002-1.9L17.7 7M10 11v5.5M14 11v5.5"/>',rm:'<circle cx="12" cy="12" r="9"/><path d="M8 12h8"/>',out:'<path d="M10 4H6.5A1.5 1.5 0 005 5.5v13A1.5 1.5 0 006.5 20H10M15 8l4 4-4 4M19 12H9.5"/>',undo:'<path d="M4 9h10a6 6 0 010 12H9M4 9l4-4M4 9l4 4"/>',sun:'<circle cx="12" cy="12" r="4.5"/><path d="M12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>',moon:'<path d="M20.5 13.2A8.5 8.5 0 1110.8 3.5a6.6 6.6 0 009.7 9.7z"/>',display:'<rect x="2.5" y="4" width="19" height="13" rx="2"/><path d="M8.5 20.5h7M12 17v3.5"/>',qr:'<rect x="4" y="4" width="6" height="6" rx="1.2"/><rect x="14" y="4" width="6" height="6" rx="1.2"/><rect x="4" y="14" width="6" height="6" rx="1.2"/><path d="M14 14h2v2M20 14v2.5M14 20h2.5M19.5 19.5h.5v.5"/>'};
const ic=(n,s=22)=>`<svg width="${s}" height="${s}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${I[n]}</svg>`;

const S={tab:'devs',st:[],user:null,identityGeneration:0,status:null,devices:[],dev:null,backups:[],tasks:[],policies:[],taskRecordingStatus:null,set:null,setDev:null,removed:0,bsel:null,loaded:false,error:'',backupError:'',backupUnreadable:[],busy:false,storageOn:false,store:null,storeErr:'',setup:document.documentElement.dataset.storageSetup==='true',setupWait:''};
const errorText=error=>error?.code==='aborted'?t('请求超时，请重新读取状态；不要重复提交操作。'):error?.message||t('请稍后重试。');
const THEMES=[['light','sun','白天模式'],['dark','moon','夜间模式'],['auto','display','自动']];
const themeMode=()=>window.IPhoneBackupTheme?.mode()||'auto',themeLabel=m=>THEMES.find(x=>x[0]===m)[2];
const themeRocker=()=>{const m=themeMode();return `<div class="thr" role="group" aria-label="${T('外观')}" data-mode="${m}"><i aria-hidden="true"></i>${THEMES.map(x=>`<button type="button" data-a="theme:${x[0]}" aria-pressed="${x[0]===m}" aria-label="${T(x[2])}" title="${T(x[2])}">${ic(x[1],17)}</button>`).join('')}</div>`};
const TABS=[['home','phone','概览'],['bk','arch','备份'],['tasks','clock','任务'],['set','gear','设置']];
const MANAGEMENT=[['devs','phone','我的设备'],['allbk','arch','全部备份记录'],['alltasks','clock','全部任务'],['logs','list','日志与诊断']];
const isDev=n=>TABS.some(x=>x[0]===n),dk=()=>SC.classList.contains('dk');
const hist=createTaskHistory();
let taskFilter='all',taskPaging=false,taskPageError='';
function taskList(deviceId){
  const list=S.tasks.filter(task=>(!deviceId||task.deviceId===deviceId)&&(taskFilter==='all'||task.state===taskFilter));
  const policies=S.policies.filter(p=>(!deviceId||p.deviceId===deviceId)&&(taskFilter==='all'||taskFilter===(p.state==='running'?'running':'interrupted')));
  const sealings=S.devices.filter(d=>d.sealing&&(!deviceId||d.id===deviceId)&&(taskFilter==='all'||taskFilter===sealingFilter[d.sealing.state]));
  const filter=grp([row(T('任务状态'),{v:taskFilter==='all'?T('全部状态'):esc(stateLabel(taskFilter)),a:'taskfilter',i:['list','#8e8e93']})]);
  const results=policies.length||sealings.length||list.length?grp([...policies.map(p=>policyRow(p,!deviceId)),...sealings.map(d=>sealingRow(d,!deviceId)),...list.map(task=>taskRow(task,!deviceId))]):note(T('暂无任务'),T('没有符合条件的任务。'));
  const error=taskPageError?note(T('操作没有完成'),esc(taskPageError)):'';
  const more=hist.hasMore?`<button class="bt g" data-a="taskmore"${taskPaging?' disabled':''}>${T(taskPaging?'正在加载…':'加载较早的任务')}</button>`:'';
  const warning=S.taskRecordingStatus==='partial'?`<p class="gf wr" role="status">${T('部分还原记录无法读取，任务列表可能不完整；请先核对手机，不要据此重复还原。')}</p>`:'';
  return warning+filter+results+error+more;
}
const cur=()=>S.devices.find(d=>d.id===S.dev)||null;
const cfg=()=>S.setDev===S.dev?S.set:null;
const job=()=>S.dev?primaryDeviceTask(S.tasks,S.dev,active)||null:null;
const view=()=>backupView(S.backups,S.dev,cfg());
const sameDay=(a,b)=>a.getFullYear()===b.getFullYear()&&a.getMonth()===b.getMonth()&&a.getDate()===b.getDate();
function shortDate(value){
  const d=new Date(value||NaN),now=new Date();
  if(Number.isNaN(d.getTime()))return '—';
  if(sameDay(d,now))return d.toLocaleTimeString(getLocale(),{hour:'2-digit',minute:'2-digit',hour12:false});
  return d.toLocaleDateString(getLocale(),d.getFullYear()===now.getFullYear()?{month:'short',day:'numeric'}:{year:'2-digit',month:'numeric',day:'numeric'});
}
const when=b=>b?.createdAt||b?.committedAt||null;
const size=v=>Number.isFinite(Number(v))&&v!==null?bytes(v):'—';
const sizeText=v=>Number.isFinite(Number(v))&&v!==null&&v!==undefined?bytes(v):'';
// A current directory without a success time is not a saved backup: the last run never finished.
const unfinished=b=>!!b&&b.current===true&&!when(b)&&(b.check?.reason==='not_finished'||!!recentBackupFailure(S.tasks,b.deviceId,b));
const savedCurrent=v=>when(v.current)?v.current:null;
const versionTitle=b=>when(b)?date(when(b)):t(unfinished(b)?'未完成的备份':b.current?'当前备份':'时间未知');
const versionFacts=b=>[sizeText(b.size),b.usage?t('新增占用 {0}',bytes(b.usage.added)):'',b.entryCount>0?t('清单 {0} 条',b.entryCount.toLocaleString(getLocale())):'',b.encrypted===true?t('已加密'):b.encrypted===false?t('未加密'):'',unfinished(b)?'':backupVerificationLabel(b)].filter(Boolean);
const versionIcon=b=>!backupAvailable(b)?['arch','#8e8e93']:unfinished(b)?['arch','#ff9f0a']:['saved','#34c759'];
const versionRow=(b,o={})=>row(esc(versionTitle(b)),{s:esc(versionFacts(b).join(' · ')),x:versionTag(b),a:'go:bkd:'+b.id,i:versionIcon(b),...o});
function backupRuns(id){
  return S.tasks.filter(k=>k.deviceId===id&&k.kind==='backup'&&k.state==='succeeded').sort((a,b)=>String(b.finishedAt||b.createdAt||'').localeCompare(String(a.finishedAt||a.createdAt||''))).slice(0,10).map(k=>{
    const got=Number(k.native?.transfer?.received_bytes);
    return row(esc(date(k.finishedAt||k.createdAt)),{s:esc([k.observedMode==='full'?t('完整备份'):k.observedMode==='incremental'?t('增量备份'):'',k.transport==='usb'?'USB':k.transport==='network'?'Wi-Fi':'',got>0?t('接收 {0}',bytes(got)):''].filter(Boolean).join(' · ')),i:['list','#8e8e93'],a:'task:'+k.id});
  });
}
const model=d=>deviceModelName(d.productType)||(/^[A-Za-z]+\d+,\d+$/.test(d.productType||'')?d.productType:'');
const system=d=>d.iosVersion?`${deviceOSName(d.productType,d.iosVersion)} ${d.iosVersion}`:'';
// 还没校验过，或只是暂时连不上时，不能让用户误以为要去手机上点“信任”。
const trustPending=d=>d.pairingState==='waiting_for_trust'||d.pairingState==='failed'&&!['connection_timeout','connection_unavailable','device_unavailable'].includes(d.pairingErrorCode);
function linkLabel(d){
  if(!d.connected)return t('未连接');
  if(d.paired)return d.connection==='usb'?t('USB 已连接'):t('Wi-Fi 已连接');
  return trustPending(d)?t('等待信任'):t('正在确认连接');
}

const row=(h,o={})=>`<div class="rw${o.a?' tap':''}${o.on?' sel':''}${o.c?' '+o.c:''}" ${o.a?`data-a="${esc(o.a)}" role="button" tabindex="0"`:''}>${o.i?`<span class="ri" style="background:${o.i[1]}">${o.i[2]||ic(o.i[0],17)}</span>`:''}<div class="rx ${o.d?'dn':''}">${h}${o.s?`<small>${o.s}</small>`:''}</div>${o.v!=null&&o.v!==''?`<span class="rv">${o.v}</span>`:''}${o.x||''}${o.a&&!o.nc?`<span class="cv">${ic('chev',14)}</span>`:''}</div>`;
const grp=(r,f='',h='')=>r.length?`${h?`<div class="gh">${h}</div>`:''}<div class="gp">${r.join('')}</div>${f?`<div class="gf">${f}</div>`:''}`:'';
const note=(title,text,extra='')=>`<div class="cd"><h3>${title}</h3><p${extra?'':' style="margin:0"'}>${text}</p>${extra}</div>`;
const recordsFailed=id=>!!S.backupError||(id?S.backupUnreadable.includes(id):S.backupUnreadable.length>0);
const backupReadWarning=id=>note(T(id||S.backupError?'备份记录暂时无法读取':'部分设备的备份记录暂时无法读取'),id&&(busyDev(id)||policyFor(id)?.state==='running')?T('这台设备正在执行任务，结束后会自动重新读取。'):T('请稍后重试。'),`<button class="bt g" data-a="refresh">${T('重试')}</button>`);
const waiting=text=>`<div class="cd wt"><span class="sp"></span>${text}</div>`;
const reloadButton=()=>`<button class="bt" data-a="pagereload">${T('重新加载')}</button>`;
function setupCard(){
  if(S.setupWait==='starting')return waiting(T('存储位置已保存，正在启动设备服务。'));
  if(S.setupWait)return note(T('存储位置已保存。'),T('服务启动尚未完成，请重新加载查看。'),reloadButton());
  if(S.error)return note(T('暂时读不到数据'),esc(S.error),reloadButton());
  const lost=S.store?.unavailable&&S.store.saved_root,choose=`<button class="bt" data-a="sysdir">${T('选择文件夹')}</button>`;
  return lost?note(T('之前选的位置现在无法使用'),T('{0} 暂时访问不了。磁盘恢复后重启应用就能继续使用；也可以改选其他文件夹，原来的数据不会删除。',S.store.saved_root),choose)
    :note(T('还没有选择存放位置'),T('选一个文件夹，用来存放配置、配对资料和备份。选好后会自动启动。'),choose);
}
const startupMessages={
  initializing:['正在初始化，网页已可使用。','Initialization is in progress. The web page is available.'],
  degraded:['备份记录需要处理，已暂停备份、还原和清理；原备份文件保留。','Backup records need attention. Backup, restore and cleanup are paused; existing backup files are preserved.']
};
const startupMessage=()=>startupMessages[S.status?.startupState]?.[getLocale()==='en'?1:0]||'';
const startupNotice=()=>{const message=startupMessage();return !message?'':S.status.startupState==='initializing'?waiting(esc(message)):note(T('备份记录暂时无法读取'),esc(message))};
// 整理保存在排队、进行、暂停中、丢弃中时设备算忙，与后端一致。已暂停、失败、数据可疑不算在跑。
const sealingBusy=d=>['queued','running','stopping','discarding'].includes(d?.sealing?.state);
const sealingFilter={queued:'queued',running:'running',stopping:'running',discarding:'running',paused:'paused',failed:'failed',data_suspect:'failed'};
const busyDev=id=>S.tasks.some(k=>k.deviceId===id&&active(k))||sealingBusy(S.devices.find(d=>d.id===id));
const devRow=(d,a)=>`<div class="rw tap" data-a="${esc(a)}" role="button" tabindex="0">${deviceThumbnailHTML(d,26,39,'dvi')}<div class="rx">${esc(d.name||deviceKind(d))}<small>${esc([shortDeviceModel(d),d.connected&&d.paired?(d.connection==='usb'?'USB':'Wi-Fi'):linkLabel(d)].filter(Boolean).join(' · '))}</small></div>${busyDev(d.id)?'<span class="sp"></span>':d.connected&&d.paired?'<i class="od"></i>':''}<span class="cv">${ic('chev',14)}</span></div>`;
const encryptionLabel=d=>typeof d.encrypted==='boolean'?t(d.encrypted?'已开启':'未开启'):'—';
const encryptionRow=d=>row(T('备份加密'),{v:esc(encryptionLabel(d)),a:'go:encrypt',i:['lock',d.encrypted===true?'var(--gr)':'#8e8e93']});
const meter=b=>`<span class="pm${b.percent===null&&b.indeterminate?' run':''}" aria-hidden="true"><i style="width:${b.percent===null?b.indeterminate?24:0:b.percent}%"></i></span>`;
function deviceCard(d){
  const total=Number.isSafeInteger(d.storageTotal)&&d.storageTotal>0?d.storageTotal:null;
  const free=Number.isSafeInteger(d.storageAvailable)&&d.storageAvailable>=0&&(total===null||d.storageAvailable<=total)?d.storageAvailable:null;
  const known=Number.isFinite(d.battery)&&d.battery>=0&&d.battery<=100,battery=known?Math.round(d.battery)+'%':'—';
  const charging=known&&isCharging(d);
  const power=known?`<span class="device-power"${charging?` title="${T('正在充电')}"`:''}><small>${T('电量')}</small><b>${battery}${batteryIcon(d.battery,charging)}</b></span>`:'';
  const last=backupView(S.backups,d.id).visible.filter(backupAvailable).map(when).concat(d.lastBackupAt).filter(value=>value&&Number.isFinite(new Date(value).getTime())).sort((a,b)=>new Date(b)-new Date(a))[0];
  const task=S.tasks.find(k=>k.deviceId===d.id&&active(k)),sealing=d.sealing&&(!task||task.sealing)?d.sealing:null,policy=task||sealing?null:policyFor(d.id),brief=sealing?sealingProgressBrief(sealing):task?taskProgressBrief(task):policy?policyProgressBrief(policy):null;
  const work=brief?`<span class="device-task">${ic(task?'clock':'arch',14)}<span>${esc((sealing?t('整理保存'):task?taskKindLabel(task):t('应用历史策略'))+' · '+brief.label)}</span>${brief.percent===null?'':`<b>${brief.percent}%</b>`}</span>${sealing?brief.indeterminate?meter(brief):'':task||policy.state==='running'?meter(brief):''}${brief.facts.length?`<span class="device-detail">${esc(brief.facts.join(' · '))}</span>`:''}`:'';
  const fact=(label,value,extra='')=>`<span class="device-fact"><small>${T(label)}</small><b>${esc(value)}</b>${extra?`<small>${esc(extra)}</small>`:''}</span>`;
  return `<button class="device-card" data-a="dev:${esc(d.id)}">${deviceThumbnailHTML(d,56,84,'device-art')}<span class="device-summary"><b class="device-name">${esc(d.name||deviceKind(d))}</b><span class="device-detail">${esc([model(d),system(d)].filter(Boolean).join(' · ')||t('未知设备'))}</span><span class="device-status"><span class="device-link${d.connected&&d.paired?' ok':''}">● ${esc(linkLabel(d))}</span>${power}</span>${work}</span><span class="device-facts">${fact('最近备份',last?date(last):'—')}${fact('总容量',total===null?'—':bytes(total),free===null?'':t('可用 {0}',bytes(free)))}</span></button>`;
}
const isCharging=d=>d.charging===true&&d.native?.charging_known!==false;
const policyFor=id=>S.policies.find(p=>p.deviceId===id)||null;
function policyRow(p,many){
  const running=p.state==='running',brief=policyProgressBrief(p);
  const progress=running?`${meter(brief)}<small class="wr">${esc([brief.label,...brief.facts].join(' · '))}</small>`:'';
  return row(T('应用历史策略')+progress,{s:esc([running?date(p.startedAt):brief.label,many?p.deviceName:''].filter(Boolean).join(' · ')),v:brief.percent===null?'':brief.percent+'%',i:['arch','#ff9f0a'],a:'policy:'+p.deviceId});
}
function sealingRow(d,many){
  const brief=sealingProgressBrief(d.sealing);
  const progress=brief.indeterminate?meter(brief):'';
  return row(T('整理保存')+progress,{s:esc([...brief.facts,many?d.name||deviceKind(d):''].filter(Boolean).join(' · ')),v:esc(brief.label),i:['arch','#ff9f0a'],a:'sealing:'+d.id});
}
function taskRow(k,many){
  const sealing=k.sealing?S.devices.find(d=>d.id===k.deviceId)?.sealing:null;
  const brief=active(k)?sealing?sealingProgressBrief(sealing):taskProgressBrief(k):null;
  const progress=brief?`${meter(brief)}<small class="wr">${esc([brief.label,...brief.facts].join(' · '))}</small>`:'';
  return row(esc(taskKindLabel(k))+progress,{s:esc([date(k.createdAt),brief?'':taskStateLabel(k,stateLabel),many?k.deviceName:''].filter(Boolean).join(' · ')),v:brief&&brief.percent!==null?brief.percent+'%':'',i:taskIcon(k),a:'task:'+k.id});
}
function usage(d){
  const cap=d.storageTotal,free=d.storageAvailable;
  if(!Number.isSafeInteger(cap)||cap<=0||!Number.isSafeInteger(free)||free<0||free>cap)return '';
  const used=cap-free;
  return `<div class="gh">${T('手机储存空间')}</div><div class="cd"><b style="font-size:22px">${esc(bytes(used))}</b><p style="margin:0">${T('已使用，共 {0}',bytes(cap))}</p><div class="bar"><i style="width:${(used/cap*100).toFixed(1)}%;background:var(--bl)"></i><i style="flex:1;background:var(--fl)"></i></div><div class="lg"><span style="--c:var(--bl)">${T('已使用')}</span><span style="--c:var(--t2)">${T('可用 {0}',bytes(free))}</span></div></div>`;
}

const phoneReady=d=>!!(d?.liveFilesAvailable===true&&d.id&&d.paired&&!d.archiveOnly&&!d.deletionPending&&d.connected&&(d.connection==='usb'||d.wifiOnline));
function hero(d,restoreSummary){
  const task=job(),c=cfg(),v=view(),saved=savedCurrent(v),name=esc(d.name||deviceKind(d));
  const battery=Number.isFinite(d.battery)?`<span class="bp"${isCharging(d)?` title="${T('正在充电')}"`:''}>${Math.round(d.battery)}%${batteryIcon(d.battery,isCharging(d))}</span>`:'';
  const art=deviceArtwork(d),head=`<span class="hpw" ${deviceArtworkAttributes(art)}><img class="hp" src="${esc(art.hero)}" alt=""><img class="hsp" alt="" hidden></span><div class="hi"><b class="hn"><span>${name}</span></b><small>${esc([model(d),system(d)].filter(Boolean).join(' · '))}</small><div class="pl"><span class="${d.connected&&d.paired?'ok':''}">● ${esc(linkLabel(d))}</span>${battery}</div></div>`;
  const live=`<button class="bt g" data-a="go:live"${phoneReady(d)?'':' disabled'}>${T('查看手机')}</button>`;
  let state,main,hint='';
  if(task){
    hint=wifiReconnectHint(d,task);
    state=`<span class="hk b">${esc(taskKindLabel(task))} · ${esc(taskStateLabel(task,stateLabel))}</span>${deviceAttentionHTML(task)||backupConnectionNoticeHTML(task,d)}<div class="hero-progress">${renderTaskProgress(task,{compact:true,sealing:d.sealing})}</div><p>${T('任务在 NAS 后台执行，可以离开这个页面。')}</p>`;
    main=canCancelTask(task)?`<button class="bt g" data-a="cancel:${esc(task.id)}">${T(task.kind==='backup'?'取消备份':'取消任务')}</button>`:`<button class="bt" disabled>${T('正在进行…')}</button>`;
  }else if(!c){
    state=`<span class="hk m"><span class="sp"></span>${T('正在读取设置…')}</span>`;main=`<button class="bt" disabled>${T('立即备份')}</button>`;
  }else if(!c.storage){
    state=`<span class="hk m">${T('需要保存位置')}</span><h3>${T('先选择保存位置')}</h3><p>${T('选好保存位置后才能开始备份。')}</p>`;main=`<button class="bt" data-a="store">${T('选择保存位置')}</button>`;
  }else{
    // 还有备份没整理保存完时后端会拒绝新备份，所以先禁用按钮并说明原因。
    const ready=d.connected&&d.paired&&!S.busy&&!d.sealing;hint=d.sealing?t('先处理下面这次备份的整理保存，才能开始新的备份。'):d.connected?d.paired?'':trustPending(d)?t('请在设备上点“信任”后再备份。'):t('正在确认与设备的连接，稍后即可备份。'):wifiReconnectHint(d,null)||t('连接设备后即可备份。');
    state=restoreSummary?`<span class="hk">${ic('ok',16)}${esc(restoreSummary.timeLabel)}</span><h3>${T('还原后尚无新的可用备份')}</h3><p>${esc(restoreSummary.note)}</p>`:saved?`<span class="hk">${ic('ok',16)}${T(v.latest?'当前备份已保存':'历史版本已保存')}</span><h3>${T('每一份珍贵，都妥善安放。')}</h3><p>${esc(v.latest?t('{0} 备份完成。',date(when(saved))):t('{0} 已保存为历史版本。',date(when(saved))))}</p>`:`<span class="hk m">${T('准备第一份备份')}</span><h3>${T('把珍贵，留在身边。')}</h3><p>${T('首次备份会完整保存这台设备的数据，用时较长。')}</p>`;
    main=`<button class="bt" data-a="backup"${ready?'':' disabled'}>${T(S.busy?'正在提交…':'立即备份')}</button>`;
  }
  return `<div class="hc">${head}<div class="hs">${state}</div><div class="ha">${main}${live}${hint?`<small>${esc(hint)}</small>`:''}</div></div>`;
}
function versionCard(b){
  const facts=versionFacts(b),current=b.native?.source?.kind==='current';
  const actions=[row(T('浏览备份'),{a:backupAvailable(b)&&b.encrypted===false?'archiveFiles:'+b.id:'',i:['folder','#0a84ff']}),row(T('备份管理'),{a:'archiveManage:'+b.id,i:['list','#8e8e93']})];
  const usage=b.usage?grp([row(T('本版本新增占用'),{v:esc(bytes(b.usage.added))}),row(T('删除后可释放'),{v:esc(bytes(b.usage.exclusive))})],T('没变的文件用硬链接与其他版本共用，删除只释放独占部分。'),T('实际占用')):!current&&b.historyUsage?.state==='computing'?grp([row(T('正在统计实际占用…'))],T('首次统计要在后台扫描一遍备份库，完成后会自动显示。'),T('实际占用')):'';
  return (unfinished(b)?note(T('这份备份没有完成'),T('上次备份没有完成，内容可能不完整，请重新备份。')):'')+(facts.length?`<div class="cd"><b style="font-size:22px">${esc(facts[0])}</b>${facts.length>1?`<p style="margin:0">${esc(facts.slice(1).join(' · '))}</p>`:''}</div>`:'')+usage+grp(actions)+grp([row(T('恢复到设备'),{a:'restore:'+b.id,i:['undo','#ff9f0a']})],'',T('换手机或重置手机后使用'));
}
function versionTag(b){
  if(!backupAvailable(b))return `<span class="tg">${T('不可用')}</span>`;
  if(unfinished(b))return `<span class="tg r">${T('尚未完成')}</span>`;
  return b.current?`<span class="tg g">${T('当前')}</span>`:'';
}
function taskIcon(task){
  if(active(task))return ['clock','var(--bl)','<span class="sp" style="border-color:#fff5;border-top-color:#fff;width:14px;height:14px"></span>'];
  return task.state==='succeeded'?['check','#34c759']:['x','#ff3b30'];
}

// 保留数量只是一个数字：直接 PUT 保存，不预览、不确认、不跟踪策略任务；
// 超出数量的旧版本在下次成功备份后由后端清理。只有后端明确 can_edit_policy=false 或本次保存未结束时才锁定。
let policySaving=false;
const policyEditBlocked=()=>policySaving||workflow.policyState().data?.can_edit_policy===false;
const P={
home:()=>{
  const d=cur();
  if(S.error&&!S.loaded)return [t('概览'),note(T('暂时读不到数据'),esc(S.error),`<button class="bt" data-a="reload">${T('重试')}</button>`),{}];
  if(!S.loaded)return [t('概览'),waiting(T('正在读取设备…')),{}];
  if(startupMessage()||S.recordsWait||recordsFailed(d?.id))return [t('概览'),(startupMessage()?'':S.recordsWait?waiting(T('正在读取备份…')):backupReadWarning(d?.id))+(d?usage(d)+grp([row(T('设置'),{i:['gear','#8e8e93'],a:'tab:set'}),row(T('设备信息'),{i:['info','#8e8e93'],a:'go:info'})]):''),{}];
  if(!d)return [t('概览'),note(T('还没有设备'),T('用 USB 线把 iPhone 或 iPad 接到 NAS，并在设备上点“信任”。')),{}];
  const v=view(),saved=savedCurrent(v),last=S.tasks.filter(k=>k.deviceId===d.id).sort((a,b)=>String(b.createdAt||'').localeCompare(String(a.createdAt||'')))[0];
  const restored=!d.archiveOnly&&postRestoreState(d.id,S.tasks,S.backups,S.devices),summary=restored?.needsBackup?postRestoreSummary(restored):null;
  const stats=summary?[[summary.timeLabel,summary.time],[summary.sizeLabel,summary.size],[summary.extraLabel,summary.extra]]:[[t('最近备份'),shortDate(when(saved)||d.lastBackupAt)],[t('完整大小'),size(saved?.size)],[t('可用版本'),v.visible.filter(b=>backupAvailable(b)&&!unfinished(b)).length]];
  const restoreLink=summary?row(esc(summary.timeLabel),{v:esc(summary.time),i:taskIcon(restored.restore),a:'task:'+restored.restore.id}):'';
  const lastRow=last?row(T('最近任务'),{v:esc(taskKindLabel(last)+' · '+taskStateLabel(last,stateLabel)),i:taskIcon(last),a:'task:'+last.id}):row(T('最近任务'),{v:T('暂无'),i:['clock','#8e8e93']});
  return [t('概览'),hero(d,summary)+workflow.sealingStatus(d.id)+workflow.holdStatus(d)+`<div class="st">${stats.map(([label,value])=>`<div><small>${esc(label)}</small><b>${esc(value)}</b></div>`).join('')}</div>`+usage(d)+grp([restoreLink,...(!summary||last?.id!==restored.restore.id?[lastRow]:[]),row(T('设备信息'),{i:['info','#8e8e93'],a:'go:info'})],T('备份保存在你的 NAS，数据始终由你掌握。')),{}];
},
info:()=>{
  const d=cur(),o={back:S.st.at(-2)?.n==='set'?t('设置'):t('概览')};if(!d)return [t('设备信息'),'',o];
  const r=(k,v)=>v?row(esc(k),{v:esc(v)}):'',hide=v=>v?`<span class="rv" data-a="rev" data-v="${esc(v)}">•••• ••••</span>`:'';
  const power=Number.isFinite(d.battery)?[row(T('电量'),{v:Math.round(d.battery)+'%'+batteryIcon(d.battery,isCharging(d))}),d.native?.charging_known===false?'':r(t('充电状态'),d.charging?t('正在充电'):t('未充电'))]:[];
  const secret=[d.serialNumber?row(T('序列号'),{x:hide(d.serialNumber)}):''].filter(Boolean);
  return [t('设备信息'),grp(power.filter(Boolean),'',T('电池'))+grp([r(t('系统版本'),system(d)),r(t('型号'),model(d)),r(t('总容量'),Number.isFinite(d.storageTotal)?bytes(d.storageTotal):''),r(t('可用空间'),Number.isFinite(d.storageAvailable)?bytes(d.storageAvailable):'')].filter(Boolean),'',T('系统'))+grp([r(t('连接状态'),linkLabel(d)),typeof d.encrypted==='boolean'?r(t('备份加密'),d.encrypted?t('已开启'):t('未开启')):'',r(t('上次备份'),date(when(view().current)||d.lastBackupAt))],'',T('备份与安全'))+grp(secret,T('点按可显示或隐藏。'),T('标识')),o];
},
bk:()=>{
  if(startupMessage())return [t('备份记录'),'',{}];
  const d=cur(),c=cfg();if(!d)return [t('备份记录'),note(T('还没有设备'),T('连接设备后，这里会列出它的备份。')),{}];
  if(S.recordsWait)return [t('备份记录'),waiting(T('正在读取备份…')),{}];
  if(recordsFailed(d.id))return [t('备份记录'),backupReadWarning(d.id),{}];
  const list=view().visible,sel=list.find(b=>b.id===S.bsel)||list.find(b=>b.current)||list.find(backupAvailable)||list[0],keep=historySettings(c);
  const runs=grp(backupRuns(d.id),'',T('历次备份日志'));
  if(!list.length)return [t('备份记录'),note(T('还没有备份'),T('完成第一次备份后，版本会出现在这里。'))+runs,{}];
  const plan=!c?'':keep.backupPolicy==='latest'?t('仅保留当前备份'):t('保留最近 {0} 个版本',keep.retention);
  const hu=list.find(b=>b.usage||b.historyUsage?.state==='computing')?.historyUsage,used=!hu?'':hu.state==='ready'&&hu.allocatedBytes!=null?t('实际占用 {0}',bytes(hu.allocatedBytes)):hu.state==='computing'?t('正在统计实际占用…'):'';
  const listNote=c&&keep.backupPolicy==='latest'?T(list.filter(b=>!unfinished(b)).length>1?'每次备份只更新标着“当前”的这一份；更早的版本是之前留下的，不需要可以删除。':'每次备份直接更新这一份，中断后需重新备份。'):T('点按版本可查看详情。');
  return [t('备份记录'),`<div class="ms"><div class="ml"><div class="cd"><b style="font-size:17px">${T('{0} 个版本',list.filter(b=>!unfinished(b)).length)}</b><p style="margin:2px 0 0">${[t('保存在 NAS'),plan,used].filter(Boolean).map(x=>`<span style="white-space:nowrap">${esc(x)}</span>`).join(' · ')}</p></div>`+grp(list.map(b=>versionRow(b,{on:b.id===sel.id})),listNote)+runs+`</div><div class="md"><h2 class="mh">${esc(versionTitle(sel))}</h2>${versionCard(sel)}</div></div>`,{}];
},
bkd:id=>{
  const o={back:t('备份记录')};if(startupMessage())return [t('备份记录'),'',o];
  const b=S.backups.find(x=>x.id===id);if(b)return [versionTitle(b),versionCard(b),o];
  return [t('备份记录'),S.recordsWait?waiting(T('正在读取备份…')):recordsFailed(S.dev)?backupReadWarning(S.dev):note(T('这个版本已不存在'),T('请返回列表查看最新的版本。')),o];
},
tasks:()=>{
  const d=cur();if(!d)return [t('任务'),note(T('还没有设备'),T('连接设备后，这里会列出它的任务。')),{}];
  return [t('任务'),taskList(d.id),{}];
},
alltasks:()=>[t('全部任务'),taskList(),{}],
allbk:()=>{
  const title=t('全部备份记录'),ids=[...new Set(S.backups.map(backupDisplayDeviceId))],o={back:t('系统设置')};
  if(startupMessage())return [title,'',o];
  if(S.error&&!S.loaded)return [title,note(T('暂时读不到数据'),esc(S.error),`<button class="bt" data-a="reload">${T('重试')}</button>`),o];
  if(!S.loaded||S.recordsWait)return [title,waiting(T('正在读取备份…')),o];
  const warning=recordsFailed()?backupReadWarning():'';
  if(!ids.length)return [title,warning||note(T('还没有备份'),T('完成第一次备份后，版本会出现在这里。')),o];
  return [title,warning+ids.map(id=>{
    const d=S.devices.find(x=>x.id===id),list=backupView(S.backups,id).visible;
    return grp(list.map(b=>versionRow(b)), '',esc(d?.name||list.find(b=>b.deviceName)?.deviceName||t('已移除的设备')));
  }).join(''),o];
},
set:()=>{
  const d=cur(),c=cfg();
  if(!d)return [t('设置'),note(T('还没有设备'),T('添加设备后，这里可以调整它的备份方式和保存位置。')),{}];
  if(!c)return [t('设置'),waiting(T('正在读取设置…'))+grp([encryptionRow(d)],'',T('存储与安全')),{}];
  const keep=historySettings(c),history=keep.backupPolicy==='history',policyLocked=policyEditBlocked();
  return [t('设置'),grp([row(T('自动备份'),{v:T(c.schedule?.enabled?'已开启':'未开启'),a:'go:auto',i:['cal','#34c759']}),...(Number.isInteger(c.manualMinBattery)?[row(T('手动备份最低电量'),{s:T('接上电源就不看电量'),v:c.manualMinBattery?c.manualMinBattery+'%':T('不限制'),a:'manualbat:preset',i:['bat','#30b0c7']})]:[]),row(T('备份模式'),{v:T(history?'保留多个版本':'仅保留当前'),a:policyLocked?'':'pick:mode',i:['arch','#ff9f0a']}),...(history?[row(T(HISTORY_RETENTION_LABEL),{v:keep.retention,x:`<div class="stp"><button data-a="keep:-1"${policyLocked?' disabled':''} aria-label="${T('减少')}">−</button><button data-a="keep:1"${policyLocked?' disabled':''} aria-label="${T('增加')}">+</button></div>`,i:['clock','#0a84ff']})]:[])],history?T('没变的文件用硬链接共用，不多占空间。')+' '+T('保存后立即生效；超出保留数量的旧版本在下次备份成功后清理。'):T('保存后立即生效；已有的历史版本会保留，可在备份记录里查看和管理。'),T('备份与版本'))+grp([row(T('保存位置'),{v:esc(c.storage?.displayLabel||t('尚未选择')),a:'store',c:'two',i:['folder','#0a84ff']}),row(T('迁移备份文件'),{a:c.storage?'transfer':'',i:['out','#ff9500']}),row(T('备份目录测速'),{a:c.storage?'storagespeed':'',i:['bolt','#34c759']}),encryptionRow(d)],c.native?.portableConfigError?esc(t(c.native.portableConfigError)):'',T('存储与安全'))+grp([row(T('连接方式'),{v:esc(workflow.connectionModeLabel(c)),a:'go:workflowConnections',i:['phone','#8e8e93']}),row(T('设备信息'),{i:['info','#8e8e93'],a:'go:info'})] ,'',T('设备授权'))+workflow.restoreStatus(d)+workflow.holdStatus(d)+grp([row(T('移除此设备（保留备份）'),{i:['rm','var(--rd)'],d:1,a:'rmdev',nc:1})],T('移除后暂停自动备份，已有备份不会被删除。')),{}];
},
devs:()=>{
  if(S.setup)return [t('选择默认备份目录'),setupCard(),{}];
  const title=t('我的设备'),o={h:`<div class="device-actions"><button data-a="tab:sys">${ic('gear',16)}<span>${T('设置')}</span>${updates.dot()}</button><button data-a="add">${ic('plus',16)}<span>${T('添加设备')}</span></button></div>`};
  if(S.error&&!S.loaded)return [title,note(T('暂时读不到数据'),esc(S.error),`<button class="bt" data-a="reload">${T('重试')}</button>`),o];
  if(!S.loaded)return [title,waiting(T('正在读取设备…')),o];
  const list=S.devices.length?`<div class="device-cards">${S.devices.map(deviceCard).join('')}</div>`:startupMessage()?'':note(T('还没有设备'),T('添加设备后，按提示连接手机就能开始备份。'),`<button class="bt" data-a="add">${T('添加设备')}</button>`);
  return [title,list,o];
},
manual:()=>[t('使用手册'),!S.manual?waiting(T('正在读取…')):S.manual.html||note(T('读不到使用手册'),T('NAS 上的 manual.md 文件可能缺失或暂时无法读取。'),`<button class="bt g" data-a="manualreload">${T('重试')}</button>`),{back:t('系统设置')}],
about:()=>[t('关于'),!S.about?waiting(T('正在读取…')):S.about.html?`<div class="gp about-md">${S.about.html}</div>`:note(T('读不到“关于”的内容'),T('NAS 上的 about.md 文件可能缺失或暂时无法读取。'),`<button class="bt g" data-a="aboutreload">${T('重试')}</button>`),{back:t('系统设置')}],
sys:()=>{
  let store='';
  if(S.storageOn){
    const v=S.store,dir=v?v.active_root||v.saved_root||t('尚未选择'):S.storeErr?t('暂时读不到'):t('正在读取…');
    const pending=v?.saved_root&&v.saved_root!==v.active_root&&!v.setup?' '+t('新位置将在应用重启后使用：{0}',v.saved_root):'';
    store=grp([row(`${T('默认备份目录')}<small class="wr">${esc(dir)}</small>`,{a:'sysdir',i:['nas','#30b0c7']})],esc(t('存放配置和配对资料。更改后需重启应用，旧数据保留。')+pending),T('系统存储'));
  }
  const about=grp([row(T('关于'),{a:'go:about',i:['info','#007aff']}),row(T('使用手册'),{a:'go:manual',i:['doc','#34c759']})]);
  const backup=grp([row(T('全部备份记录'),{a:'go:allbk',i:['arch','#34c759']}),...(S.removed?[row(T('已移除设备'),{v:S.removed,a:'go:gone',i:['phone','#8e8e93']})]:[])],T('选择备份版本后，可以直接恢复到设备。'),T('记录与备份'));
  const glass=!!(globalThis.IPhoneBackupTheme?.glass?.()??true),glassText=[T('纯色卡片，更省电'),T('半透明磨砂卡片和柔光背景')];
  const general=grp([...(S.status?.version?[row(T('应用版本'),{v:'V'+esc(S.status.version),s:T('界面版本 {0}','V1.0.0'),i:['info','#8e8e93']})]:[]),updates.row(),row(T('语言'),{v:getLocale()==='zh-CN'?'简体中文':'English',a:'pick:lang',i:['globe','#5e5ce6']}),row(T('外观'),{s:T(themeLabel(themeMode())),i:['sun','#007aff'],x:themeRocker()}),row(T('液态玻璃'),{s:glassText[+glass],i:['app','#32ade6'],x:`<button type="button" class="sw${glass?' on':''}" data-a="glass" role="switch" aria-label="${T('液态玻璃')}" aria-checked="${glass}" data-off="${glassText[0]}" data-on="${glassText[1]}"></button>`}),row(T('通知设置'),{a:'notifications',i:['bell','#ff3b30']}),row(T('访问范围'),{v:T(S.networkAccess==='wan'?'允许外网访问':'仅局域网'),a:'pick:access',i:['globe','#30b0c7']}),row(T('手机扫码打开'),{a:'qr',i:['qr','#34c759']}),row(T('日志与诊断'),{a:'go:logs',i:['list','#8e8e93']}),...(S.accountOn?[row(T('用户'),{v:S.auth?esc(S.user?.name||''):T('未开启登录'),a:'account',i:['lock','#ff9500']})]:[]),...(S.auth?[row(T('退出登录'),{a:'logout',i:['out','#8e8e93'],nc:1})]:[])],'',T('通用'));
  const adopt=grp([row(T('从备份文件夹导入'),{a:'importdir',i:['dl','#5856d6']})],T('重装应用或更换 NAS 后，用它找回设备和备份记录。'),T('已有备份'));
  return [t('系统设置'),about+general+backup+adopt+store,{}];
},
gone:()=>[t('已移除设备'),S.gone?grp(S.gone.map(g=>row(esc(g.name||g.displayName||t('未命名设备')),{a:'back1:'+g.id,i:['phone','#8e8e93']})),T('点设备可重新添加或彻底移除记录，备份文件都会保留。'))||note(T('没有已移除的设备'),''):waiting(T('正在读取已移除设备…')),{back:t('系统设置')}]};

function mk(f,root){
  const [title,body,o={}]=P[f.n](f.arg),e=el('div','pg'+(root?' root':'')),tab=isDev(S.tab),d=tab?cur():null;
  f.title=title;
  const previous=root?f.origin?.st.at(-1):S.st.at(-2);
  const left=!root?`<button class="bb" data-a="back">${ic('back',22)}${esc(previous?.title||t('返回'))}</button>`:f.n!=='devs'?`<button class="bb mb" data-a="back">${ic('back',22)}<span>${esc(previous?.title||t('我的设备'))}</span></button>`:'';
  const mid=d?`<div class="dt" role="tablist">${TABS.map(x=>`<button role="tab" data-a="tab:${x[0]}"${x[0]===S.tab?' class="on" aria-selected="true"':' aria-selected="false"'}>${T(x[2])}${x[0]==='tasks'&&busyDev(d.id)?'<i></i>':''}</button>`).join('')}</div>`:'';
  const named=d?f.n!=='home'&&f.n!=='logs'&&d:(f.n==='workflowPolicy'||f.n==='workflowSealing')&&cur();
  const sub=named?`<p class="hs2">${esc(named.name||deviceKind(named))}</p>`:'';
  const stale=root&&S.loaded&&S.error?note(T('刷新失败，仍显示上次读取结果。'),esc(S.error),`<button class="bt g" data-a="refresh">${T('重试')}</button>`):'';
  const startup=o.quiet?'':startupNotice();
  e.sig=[title,body,o.r||'',o.h||'',left,mid,sub,stale,startup].join('\u0000');e.wire=o.wire;
  e.innerHTML=`<div class="nb${mid?' hd':''}"><div class="l">${left}</div>${mid}<b class="nt">${esc(title)}</b><div class="r">${o.r||''}</div></div><div class="bd${root?' rb':''}">${o.h?`<div class="title-row"><h1>${esc(title)}</h1>${o.h}</div>`:`<h1>${esc(title)}</h1>`}${sub}${startup}${stale}${body}</div>`;
  const bd=e.querySelector('.bd'),nb=e.querySelector('.nb');bd.onscroll=()=>nb.classList.toggle('on',bd.scrollTop>30);return e;
}
const pages=()=>[...SC.querySelectorAll(':scope>.pg:not(.out)')];
// 每个栏目的页面栈留在内存里，切回来时原样放回，不重建、不丢滚动位置
const kept=new Map();
const dropDeviceStacks=()=>{for(const x of TABS)kept.delete(x[0])};
function changeDevice(dev){
  if(dev===S.dev)return false;
  dropDeviceStacks();S.deviceGeneration=(S.deviceGeneration||0)+1;S.dev=dev;S.set=null;S.setDev=null;S.bsel=null;
  return true;
}
// 手机上钻进另一个栏目（进系统设置、进某台设备）和从那里返回时，页面和内页一样滑入、滑出；
// 换下去的那一页先留在原处垫底或滑走，过渡结束再拿掉
let slide=null;
function endSlide(){
  const s=slide;if(!s)return;slide=null;
  s.ghost.remove();s.ghost.classList.remove('out','in','nvs');
  for(const e of SC.querySelectorAll(':scope>.pg.nvs'))e.classList.remove('nvs','in');
}
function startSlide(ghost,dir){
  const s=slide={ghost};
  // 滑入途中页面被重画会换成新节点接着滑，等真正到位了再收尾
  const done=()=>{
    if(slide!==s)return;
    const top=dir>0&&pages().at(-1),at=top?getComputedStyle(top).transform:'none';
    if(at!=='none'&&new DOMMatrix(at).m41>.5)return afterTransition(top,'transform',done);
    endSlide();
  };
  if(dir<0){ghost.classList.add('nvs','in');return afterTransition(ghost,'transform',done)}
  // 新页面插入后样式已经算过，先不带过渡地放到屏幕外，再滑进来
  const fresh=pages();fresh.forEach(e=>{e.style.transition='none';e.classList.add('nvs','in')});
  SC.offsetWidth;fresh.forEach(e=>{e.style.transition=''});
  requestAnimationFrame(()=>requestAnimationFrame(()=>{
    if(slide!==s)return;
    const now=pages();now.forEach(e=>e.classList.remove('in'));
    if(now.length)afterTransition(now.at(-1),'transform',done);else done();
  }));
}
function nav(tab,dev=S.dev,fresh=false,restore=null,dir=0){
  endSlide();
  if(isDev(tab)&&!S.devices.some(d=>d.id===dev)){tab='devs';restore=null}
  const all=[...SC.querySelectorAll(':scope>.pg')];let shown=all.filter(e=>!e.classList.contains('out'));
  if(!fresh&&!restore&&tab===S.tab&&dev===S.dev&&shown.length){
    if(S.st.length>1){while(S.st.length>1)back()}
    else shown[0].querySelector('.bd').scrollTo({top:0,behavior:'smooth'});
    rememberNavigation();
    return;
  }
  const ghost=dir&&!dk()&&!SC.classList.contains('lk')&&(tab!==S.tab||dev!==S.dev)?shown.at(-1):null;
  // 系统设置不在底栏里，离开时收回到它的主页，再进来或点返回都不停在内页
  if(S.tab==='sys'&&tab!=='sys'&&S.st.length>1&&shown.length===S.st.length){S.st=S.st.slice(0,1);shown=shown.slice(0,1)}
  const source=!fresh&&S.st.length?{tab:S.tab,dev:S.dev,st:S.st.slice(),origin:S.st[0].origin,tops:shown.map(e=>e.querySelector('.bd').scrollTop)}:null;
  const origin=isDev(tab)&&isDev(S.tab)&&dev===S.dev?S.st[0]?.origin:source;
  if(fresh)kept.clear();
  else if(shown.length&&shown.length===S.st.length&&!(isDev(S.tab)&&dev!==S.dev))kept.set(S.tab,{dev:S.dev,st:S.st,els:shown,tops:shown.map(e=>e.querySelector('.bd').scrollTop)});
  all.forEach(e=>{if(e!==ghost)e.remove()});
  ghost?.classList.add('out');
  changeDevice(dev);
  S.tab=tab;rememberNavigation();
  const old=kept.get(tab);kept.delete(tab);
  if(old&&old.dev===dev&&(!restore||old.st.length===restore.st.length&&old.st.every((f,i)=>f===restore.st[i]))){
    S.st=restore?restore.st:old.st;
    S.st[0].origin=restore?restore.origin:origin;
    old.els.forEach((e,i)=>{if(i)SC.append(e);else SC.insertBefore(e,$('#tb'));e.querySelector('.bd').scrollTop=restore?restore.tops[i]||0:old.tops[i]});draw();resumePage();if(ghost)startSlide(ghost,dir);return;
  }
  const frames=restore?restore.st:[{n:tab,dev:S.dev,origin}];
  if(restore)frames[0].origin=restore.origin;
  S.st=[];
  frames.forEach((f,i)=>{S.st.push(f);const e=mk(f,!i);if(i)SC.append(e);else SC.insertBefore(e,$('#tb'));e.querySelector('.bd').scrollTop=restore?.tops[i]||0;e.wire?.(e)});tabs();resumePage();
  if(ghost)startSlide(ghost,dir);
}
let sideSig='';
function side(){
  const h=S.devices.map(d=>{
    const on=isDev(S.tab)&&d.id===S.dev,name=d.name||deviceKind(d),kind=shortDeviceModel(d),link=linkLabel(d);
    return `<button class="dv${on?' cur':''}" data-a="dev:${esc(d.id)}"${on?' aria-current="true"':''} title="${esc([name,kind,link].join(' · '))}">${deviceThumbnailHTML(d,22,33)}<span><b>${esc(name)}</b><small>${esc(kind)}</small></span>${busyDev(d.id)?'<span class="sp"></span>':d.connected&&d.paired?`<em title="${esc(link)}"></em>`:''}</button>`;
  }).join('');
  if(h!==sideSig){sideSig=h;$('#dvs').innerHTML=h}
}
const tabs=()=>{archives.update();SC.classList.toggle('nd',!isDev(S.tab));document.querySelectorAll('#tb>button').forEach(b=>{b.classList.toggle('on',b.dataset.a==='tab:'+S.tab);const d=b.querySelector('i');if(d)d.hidden=b.dataset.a==='tab:alltasks'?!S.tasks.some(active):b.dataset.a==='tab:sys'?!updates.dot():!busyDev(S.dev)});side();screen()};
const paintScreen=url=>{for(const i of SC.querySelectorAll('.hsp')){i.hidden=!url;if(!url)i.removeAttribute('src');else if(i.getAttribute('src')!==url)i.src=url}};
const screenPreview=createHomeScreenPreview({request:api,show:paintScreen,onAuthError:()=>location.assign('/login')});
function screen(){
  const d=cur(),pick=S.loaded&&S.user&&phoneReady(d)?{id:d.id,owner:S.user.id,connection:d.connection}:null;
  const idle=S.tab==='home'&&S.st.length===1&&!SC.classList.contains('lk')&&!S.busy&&!document.hidden;
  paintScreen(screenPreview.update(pick,!!job(),{pauseLoading:!idle}));
}
function go(n,arg,dev=S.dev){endSlide();changeDevice(dev);S.st.push({n,arg,dev:S.dev});rememberNavigation();const e=mk(S.st.at(-1));e.classList.add('in');SC.append(e);e.wire?.(e);requestAnimationFrame(()=>requestAnimationFrame(()=>{if(e.isConnected&&!e.classList.contains('out'))e.classList.remove('in')}))}
function back(){
  const frame=S.st.at(-1);if(!frame)return;
  endSlide();
  const dev=S.dev;
  if(S.st.length===1){const origin=frame.origin;if(!origin)return nav('devs',undefined,false,null,-1);nav(origin.tab,origin.dev,false,origin,-1)}
  else{const e=pages().at(-1);S.st.pop();changeDevice(S.st.at(-1).dev);rememberNavigation();e.classList.add('in','out');afterTransition(e,'transform',()=>e.remove());draw();resumePage()}
  if(dev!==S.dev&&isDev(S.tab))run(async()=>{await loadSettings();draw()});
}
function openPage(open,arg){const frame=S.st.at(-1),tab=S.tab,dev=S.dev;return run(()=>S.st.at(-1)===frame&&S.tab===tab&&S.dev===dev?open(arg):undefined)}
function resumePage(){const frame=S.st.at(-1);if(frame&&RESUME[frame.n])openPage(RESUME[frame.n],frame.arg)}
function draw(force){
  const e=pages().at(-1);if(!e)return;
  const f=document.activeElement;
  if(!force&&f&&e.contains(f)&&/^(INPUT|TEXTAREA|SELECT)$/.test(f.tagName))return tabs();
  const n=mk(S.st.at(-1),S.st.length===1);
  if(force||n.sig!==e.sig){
    const top=e.querySelector('.bd').scrollTop;
    // 页面还在滑入时被重画，新节点从当前位置接着滑完，不直接跳到位
    const at=e.style.transform?'none':getComputedStyle(e).transform;
    if(at!=='none'){n.style.transition='none';n.style.transform=at}
    if(e.classList.contains('nvs'))n.classList.add('nvs');
    e.replaceWith(n);
    if(at!=='none'){n.offsetWidth;n.style.transition=n.style.transform=''}
    const bd=n.querySelector('.bd');bd.scrollTop=top;bd.onscroll();n.wire?.(n);
  }
  tabs();
}
let toastTimer;
function toast(h,ms=2400){document.querySelectorAll('.tt').forEach(x=>x.remove());const e=el('div','tt',h);e.setAttribute('role','status');SC.append(e);requestAnimationFrame(()=>e.classList.add('on'));clearTimeout(toastTimer);toastTimer=setTimeout(()=>{e.classList.remove('on');setTimeout(()=>e.remove(),500)},ms)}
function lock(){const kids=[...SC.children],top=kids.findLast(x=>x.matches('.shw:not(.off)'));SC.classList.toggle('lk',!!top);for(const x of kids)x.inert=!!top&&x!==top&&!x.classList.contains('tt')}
function revealSheet(s){s.returnFocus=document.activeElement;SC.append(s);lock();requestAnimationFrame(()=>requestAnimationFrame(()=>{if(s.isConnected&&!s.classList.contains('off'))s.classList.add('on')}));return s}
function sheet(h,c=''){const s=el('div','shw',`<div class="bk"></div><div class="shp ${c}"><i class="gr"></i>${h}</div>`);revealSheet(s);s.querySelector('.bk').onclick=()=>shut(s);return s}
const shut=s=>{if(s.classList.contains('off'))return;if(s.contains(document.activeElement))document.activeElement.blur();s.classList.remove('on');s.classList.add('off');lock();afterTransition(s.querySelector('.shp,.am'),'transform',()=>{s.remove();const f=s.returnFocus;if(f?.isConnected&&!f.closest('[inert],.off'))f.focus({preventScroll:true})})};
function asheet(text,items){const s=sheet(`${text?`<p style="margin:0 0 8px">${esc(text)}</p>`:''}<div class="gp">${items.map((x,i)=>`<button class="rw tap ${x[2]?'dn':''}" data-i="${i}">${esc(x[0])}</button>`).join('')}</div><div class="gp"><button class="rw tap" data-i="x"><b>${T('取消')}</b></button></div>`,'as');s.querySelectorAll('button').forEach(b=>b.onclick=()=>{shut(s);if(b.dataset.i!=='x')setTimeout(items[b.dataset.i][1],200)})}
function alertx(title,text,buttons){const s=el('div','shw',`<div class="bk"></div><div class="am" role="alertdialog"><b>${esc(title)}</b><p>${esc(text)}</p><div>${buttons.map((b,i)=>`<button data-i="${i}" class="${b[2]||''}">${esc(b[0])}</button>`).join('')}</div></div>`);revealSheet(s);s.querySelectorAll('button').forEach(b=>b.onclick=()=>{shut(s);buttons[b.dataset.i][1]?.()});return s}
function pick(title,options,current,done){const s=sheet(`<h3>${esc(title)}</h3><div class="gp" style="margin-top:12px">${options.map(([k,label,sub],i)=>`<button class="rw tap" data-i="${i}"><div class="rx">${esc(label)}${sub?`<small>${esc(sub)}</small>`:''}</div>${k===current?`<span class="ck2">${ic('check',20)}</span>`:''}</button>`).join('')}</div>`);s.querySelectorAll('[data-i]').forEach(b=>b.onclick=()=>{shut(s);done(options[b.dataset.i][0])})}

function fail(error){
  if(isIdentityError(error)){workflow.reset();archives.reset();location.assign('/login');return}
  const text=errorText(error),key=JSON.stringify([error?.status,error?.code,text]);
  if([...SC.querySelectorAll('.shw:not(.off)')].some(s=>s.dataset.errorKey===key))return;
  alertx(t('操作没有完成'),text,[[t('好')]]).dataset.errorKey=key;
}
const run=fn=>Promise.resolve().then(fn).catch(fail);
function locked(){
  if(startupMessage()){toast(esc(startupMessage()));return true}
  const task=S.tasks.find(k=>k.deviceId===S.dev&&active(k)&&k.kind!=='baseprepare');
  if(task)toast(T('任务执行期间暂不能修改此设备的设置。'));
  // 已暂停、失败、数据可疑时没有活动任务，但后端仍会拒绝改设置，这里先拦住。
  else if(cur()?.sealing){toast(T('先处理这次备份的整理保存，再修改此设备的设置。'));return true}
  return !!task;
}

let settingsRequest=0;
async function loadSettings(){
  const id=S.dev,owner=S.user?.id,generation=S.identityGeneration,request=++settingsRequest;
  if(!id){S.set=null;S.setDev=null;return}
  const value=await api(`devices/${enc(id)}/settings`);
  if(request!==settingsRequest||id!==S.dev||owner!==S.user?.id||generation!==S.identityGeneration)return;
  S.set=value;S.setDev=id;
  backgroundRead(workflow.refreshPolicy(id));
}
const backgroundRead=promise=>{Promise.resolve(promise).catch(error=>{if(isIdentityError(error))fail(error)})};
// Devices and status answer at once. Backup records wait on each device's store, which a long task can
// hold for minutes, so page opening and polling pass wait=false and the records arrive on their own.
async function loadOverview(wait=true){
  const [devices,status,removed]=await Promise.all([api('devices'),api('status'),api('removed-devices').catch(()=>null)]);
  S.devices=devices.items||[];S.status=status;S.removed=Number(removed?.count)||0;
  if(S.dev&&!S.devices.some(d=>d.id===S.dev)){
    dropDeviceStacks();S.deviceGeneration=(S.deviceGeneration||0)+1;S.dev=null;S.set=null;S.setDev=null;S.bsel=null;
    if(isDev(S.tab))nav('devs',null,true);
  }
  if(wait)await loadRecords(true);else loadRecords().then(()=>draw(),error=>{if(isIdentityError(error))fail(error)});
}
let recordsRead=null,recordsNext=null,recordsShown=false;
function loadRecords(fresh=false){
  if(recordsRead)return !fresh?recordsRead:recordsNext||=recordsRead.catch(()=>{}).then(()=>{recordsNext=null;return loadRecords()});
  if(!recordsShown)S.recordsWait=true;
  const owner=S.user?.id,generation=S.identityGeneration;
  const read=(async()=>{
    const backups=await api('backups',{partial:true}).then(value=>({value}),error=>{if(isIdentityError(error))throw error;return {error}});
    if(owner!==S.user?.id||generation!==S.identityGeneration)return;
    S.backups=backups.value?.items||[];S.backupUnreadable=backups.value?.unreadableDevices||[];S.backupError=backups.error?t('备份记录暂时无法读取'):'';
    recordsShown=true;S.recordsWait=false;
    applyCurrentFacts();loadCurrentFacts();
  })(),clear=()=>{if(recordsRead===read)recordsRead=null};
  recordsRead=read;read.then(clear,clear);
  return read;
}
// The current backup's size and encryption come from the NAS index of that directory. The reply
// carries a file preview, so read it once per backup instead of on every refresh.
const currentFacts=new Map();
const currentKey=b=>String(b.createdAt||'');
function applyCurrentFacts(){
  S.backups=S.backups.map(b=>{
    const hit=b.native?.source?.kind==='current'?currentFacts.get(b.deviceId):null;
    return hit?.done&&hit.key===currentKey(b)?{...b,size:hit.size,encrypted:hit.encrypted,entryCount:hit.entryCount}:b;
  });
}
function loadCurrentFacts(){
  for(const b of S.backups){
    if(b.native?.source?.kind!=='current'||busyDev(b.deviceId))continue;
    const key=currentKey(b),old=currentFacts.get(b.deviceId),same=old?.key===key;
    if(same&&(old.done||old.pending||old.tries>=5||Date.now()-old.at<60000))continue;
    const entry={key,at:Date.now(),tries:same?old.tries+1:1,pending:true,done:false,size:null,encrypted:null,entryCount:null};
    currentFacts.set(b.deviceId,entry);
    api(`devices/${enc(b.deviceId)}/backup-index`).then(data=>{
      const overview=data.overview,list=data.file_list;
      if(overview.status!=='available'||overview.freshness==='stale')return;
      entry.done=true;entry.size=overview.size_bytes??null;entry.encrypted=overview.encrypted??null;
      entry.entryCount=list?.status==='available'&&Number.isSafeInteger(list.entry_count)?list.entry_count:null;
    }).catch(()=>{}).finally(()=>{
      entry.pending=false;
      if(entry.done&&currentFacts.get(b.deviceId)===entry){applyCurrentFacts();draw()}
    });
  }
}
function updateTasks(value,live=false){
  if(value?.recording_status==='available'||value?.recording_status==='partial')S.taskRecordingStatus=value.recording_status;
  if(Array.isArray(value?.policies))S.policies=value.policies;
  S.tasks=live?hist.updateLive(value):hist.update(value);
}
async function loadAll(){
  await loadOverview(false);
  S.loaded=true;draw();
  await loadSettings();draw();
  if(!startupMessage())updateTasks(await api('tasks'));
}
let pollTimer,lastOverview=0;
function poll(){
  clearTimeout(pollTimer);
  if(document.hidden||!S.user||S.setup)return;
  pollTimer=setTimeout(async()=>{
    try{
      const before=S.tasks.filter(active).length;
      if(startupMessage()||Date.now()-lastOverview>=9000){await loadOverview(false);if(!cfg())await loadSettings();else if(S.dev)backgroundRead(workflow.refreshPolicy(S.dev));lastOverview=Date.now()}
      // 整理保存进行时每 3 秒重读一次概览，进度数字才跟得上。只多读概览，不动 9 秒一次的其它读取。
      else if(S.devices.some(d=>['queued','running','stopping','discarding'].includes(d.sealing?.state)))await loadOverview(false);
      if(!startupMessage())updateTasks(await api('tasks/live',{timeoutMs:6000}),true);
      if(before!==S.tasks.filter(active).length){await loadOverview(false);lastOverview=Date.now()}
      S.loaded=true;S.error='';draw();
    }catch(error){if(isIdentityError(error)){location.assign('/login');return}S.error=errorText(error);draw()}
    poll();
  },3000);
}
async function reload(){
  try{await loadAll();S.loaded=true;S.error='';lastOverview=Date.now()}
  catch(error){if(isIdentityError(error)){location.assign('/login');return}S.error=errorText(error)}
  draw();poll();
}
let csrf='';
async function storeReq(path){
  const r=await fetch('/api/storage',{method:path?'POST':'GET',credentials:'same-origin',cache:'no-store',redirect:'error',headers:{Accept:'application/json',...(path?{'Content-Type':'application/json','X-IPhoneBackup-CSRF':csrf}:{})},body:path?JSON.stringify({path}):undefined,signal:AbortSignal.timeout(30000)});
  const v=await r.json().catch(()=>({}));
  if(!r.ok||v.error){const text=typeof v.error==='string'&&v.error?v.error:v.message,e=new Error(text?t(text):t('操作失败'));e.status=r.status;e.code=v.code;throw e}
  return v;
}
async function accountReq(method,body){
  const r=await fetch('/api/account',{method,credentials:'same-origin',cache:'no-store',redirect:'error',headers:{Accept:'application/json','Content-Type':'application/json','X-IPhoneBackup-CSRF':csrf},body:JSON.stringify(body),signal:AbortSignal.timeout(30000)});
  const v=await r.json().catch(()=>({}));
  if(!r.ok||v.error){const text=typeof v.error==='string'&&v.error?v.error:v.message,e=new Error(text?t(text):t('操作失败'));e.status=r.status;e.code=v.code;throw e}
  return v;
}
async function accessReq(scope){
  const r=await fetch('/api/preferences/network-access',{method:'POST',credentials:'same-origin',cache:'no-store',redirect:'error',headers:{Accept:'application/json','Content-Type':'application/json','X-IPhoneBackup-CSRF':csrf},body:JSON.stringify({scope}),signal:AbortSignal.timeout(30000)});
  const v=await r.json().catch(()=>({}));
  if(!r.ok||v.error){const text=typeof v.error==='string'&&v.error?v.error:v.message,e=new Error(text?t(text):t('操作失败'));e.status=r.status;e.code=v.code;throw e}
  return v;
}
function pickAccess(){
  const save=async v=>{try{await accessReq(v);S.networkAccess=v;draw();toast(T('已保存'))}catch(error){fail(error)}};
  return pick(t('访问范围'),[['lan',t('仅局域网'),t('只有家里网络或 VPN 里的设备能打开。')],['wan',t('允许外网访问'),t('通过端口转发等方式从外网也能打开。连接没有加密，建议先开启登录。')]],S.networkAccess,v=>{
    if(v===S.networkAccess)return;
    if(v==='wan')return alertx(t('允许外网访问'),t('允许外网访问后，知道地址的人都能尝试打开这个页面，连接没有加密。')+(S.auth?'':(getLocale()==='zh-CN'?'':' ')+t('你还没有开启登录，建议先在“用户”里设置用户名和密码。')),[[t('返回')],[t('允许外网访问'),()=>save(v),'dn']]);
    if(S.clientLocal===false)return alertx(t('改为仅局域网'),t('改为仅局域网后，你现在这个连接会立即断开，之后只能在家里的网络中打开。'),[[t('返回')],[t('改为仅局域网'),()=>save(v),'dn']]);
    return save(v);
  });
}
async function signOut(){
  const r=await fetch('/logout',{method:'POST',credentials:'same-origin',cache:'no-store',redirect:'manual',headers:{'X-IPhoneBackup-CSRF':csrf},signal:AbortSignal.timeout(30000)});
  if(r.type!=='opaqueredirect'&&!r.ok)throw new Error(t('退出登录没有成功，请刷新页面后重试。'));
  location.assign('/login');
}
async function loadStore(){
  if(!S.storageOn)return;
  try{S.store=await storeReq();S.storeErr=''}
  catch(error){if(isIdentityError(error))throw error;S.storeErr=errorText(error)}
  draw();
}
async function boot(){
  try{const s=await openSession();S.user=s.user;S.identityGeneration++;S.auth=s.auth_enabled===true;S.accountOn=s.account_supported===true;S.storageOn=s.storage_enabled===true;S.networkAccess=s.network_access==='wan'?'wan':'lan';S.clientLocal=s.client_local===true;csrf=s.csrf||''}
  catch(error){if(isIdentityError(error)||error?.status===401){location.assign('/login');return}S.error=errorText(error);draw();return}
  if(S.setup){loadStore().catch(()=>location.assign('/login'));return}
  await reload();
  restoreNavigation();
  updates.refresh();
}
async function storageStarting(){
  S.setupWait='starting';draw();
  for(const end=Date.now()+45000;Date.now()<end;){
    await new Promise(done=>setTimeout(done,1000));
    const ready=await fetch('/healthz',{cache:'no-store'}).then(r=>r.json()).then(v=>v.status==='ok',()=>false);
    if(ready){location.reload();return}
  }
  S.setupWait='late';draw();
}

function backupSheet(){
  const d=cur(),c=cfg();if(!d||!c?.storage||locked())return;
  let mode='incremental';
  const s=sheet(''),panel=s.querySelector('.shp');
  const paint=()=>{
    const usb=d.connection==='usb'?`${t('请保持 USB 连接，暂时不要拔线。')} `:'';
    panel.innerHTML=`<i class="gr"></i><h3>${T('备份这台 {0}',deviceKind(d))}</h3><p>${esc([d.name,c.storage.displayLabel].filter(Boolean).join(' · '))}</p><div class="gp">${[['incremental',t('增量备份'),t('首次会自动建立完整备份')],['full',t('重新建立完整备份'),'']].map(([k,label,sub])=>`<button class="rw tap" data-m="${k}"><div class="rx">${esc(label)}${sub?`<small>${esc(sub)}</small>`:''}</div>${k===mode?`<span class="ck2">${ic('check',20)}</span>`:''}</button>`).join('')}</div><p style="text-align:left;margin:0 4px 14px">${esc(usb+(backupPreparationNotice(mode)||''))}</p><button class="bt" data-start>${T('开始备份')}</button>`;
    panel.querySelectorAll('[data-m]').forEach(b=>b.onclick=()=>{mode=b.dataset.m;paint()});
    panel.querySelector('[data-start]').onclick=()=>{shut(s);run(()=>startBackup(d.id,mode))};
  };
  paint();
}
async function startBackup(id,mode){
  if(startupMessage()){toast(esc(startupMessage()));return}
  if(S.busy)return;
  S.busy=true;draw();
  try{
    const task=await mutate(`devices/${enc(id)}/backup`,{mode});
    if(task?.id)S.tasks=hist.remember(task);
    updateTasks(await api('tasks/live'),true);
    await loadOverview(false);
    toast(T('请求已提交，请查看任务状态。'));
  }finally{S.busy=false;draw()}
}
function cancelTask(id){
  const task=S.tasks.find(k=>k.id===id);if(!task||!canCancelTask(task))return;
  alertx(t(task.kind==='backup'?'取消备份？':'取消任务？'),backupCancelWarning(task)||t('取消后任务会停止，已保存的备份不受影响。'),[[t('返回')],[t('确认取消'),()=>run(async()=>{await mutate(`tasks/${enc(id)}/cancel`);updateTasks(await api('tasks/live'),true);draw();toast(T('取消请求已提交。'))}),'dn']]);
}
async function taskSheet(id){
  await A.task(id);
}
let policyRequest=0;
async function applyPolicy(policy){
  if(policyEditBlocked())return false;
  const id=S.dev,owner=S.user?.id,generation=S.identityGeneration,request=++policyRequest;
  const current=()=>S.dev===id&&S.user?.id===owner&&S.identityGeneration===generation&&policyRequest===request;
  policySaving=true;draw();
  try{
    const result=await mutate(`devices/${enc(id)}/history-policy`,{policy},'PUT');
    if(!current())return false;
    if(!historyPolicySaveIsComplete(result,policy))throw new Error(t('保存结果未能确认，请重新读取设置。'));
    await loadSettings();if(!current())return false;
    await loadOverview(false);if(!current())return false;
    toast(T('已保存这台设备的设置。'));
    return true;
  }finally{if(policyRequest===request)policySaving=false;draw()}
}
// 改回“仅保留当前”先问后端会动哪些版本，用户确认后才保存；取消则设置不变。
async function confirmCurrentOnly(policy){
  if(policyEditBlocked())return;
  const id=S.dev,owner=S.user?.id,generation=S.identityGeneration,request=++policyRequest;
  let notice;
  policySaving=true;draw();
  try{notice=currentOnlyNotice(await mutate(`devices/${enc(id)}/history-policy-preview`,{policy}))}
  finally{if(policyRequest===request)policySaving=false;draw()}
  if(S.dev!==id||S.user?.id!==owner||S.identityGeneration!==generation||policyRequest!==request)return;
  if(!notice)throw new Error(t('未能确认会影响哪些备份，设置没有改动。'));
  const s=sheet(`<span class="cfi">${ic('info',28)}</span><h3>${T('改为仅保留当前备份？')}</h3><div class="cfd"><b>${T('清理')}</b> ${esc(notice.clean)}</div><div class="cfd"><b>${T('保留')}</b> ${esc(notice.keep)}</div><div class="cfd"><b>${T('之后')}</b> ${esc(notice.next)}</div><p class="cfn">${esc(notice.note)}</p><button class="bt" data-ok>${T('确认切换')}</button><button class="bt g" data-no>${T('取消')}</button>`);
  s.querySelector('[data-no]').onclick=()=>shut(s);
  s.querySelector('[data-ok]').onclick=()=>{shut(s);run(()=>applyPolicy(policy))};
}
const busyText=error=>{if(['busy','removal_pending'].includes(error.code))throw new Error(t('设备正忙，请等待当前操作结束后重试。'));throw error};
function removeDevice(){
  const d=cur();if(!d)return;
  const s=sheet(`<span class="cfi">${ic('rm',28)}</span><h3>${T('移除这台设备？')}</h3><p>${esc(d.name||deviceKind(d))}</p><div class="cfd"><b>${T('彻底移除')}</b> ${T('删除这台设备的配对资料和设置，下次用数据线接上时按新设备重新配对。')}</div><div class="cfd"><b>${T('仅隐藏')}</b> ${T('只从设备列表隐藏并停止自动备份，在“已移除设备”里留下一条记录。以后要用，需要接上数据线重新添加，设置会回到默认。')}</div><p class="cfn">${T('两种方式都不会删除已有备份。')}</p><button class="bt d" data-do="forget">${T('彻底移除，重新配对')}</button><button class="bt g" data-do="remove">${T('仅从列表隐藏')}</button><button class="bt g" data-no>${T('取消')}</button>`);
  s.querySelector('[data-no]').onclick=()=>shut(s);
  s.querySelectorAll('[data-do]').forEach(b=>b.onclick=()=>{shut(s);run(async()=>{
    const how=b.dataset.do;
    await mutate(`devices/${enc(d.id)}/${how}`,{}).catch(busyText);
    await loadOverview(false);nav('devs',null,true);toast(how==='forget'?T('已彻底移除，备份已保留。'):T('已隐藏，备份已保留。'));
  })});
}
async function openRemoved(){
  S.gone=null;go('gone');
  S.gone=(await api('removed-devices')).items||[];draw();
}
async function leaveGone(id,how,done){
  await mutate(`devices/${enc(id)}/${how}`,{}).catch(busyText);
  S.gone=(S.gone||[]).filter(g=>g.id!==id);
  await loadOverview(false);if(!cfg())await loadSettings();
  if(S.gone.length)draw();else back();
  toast(done);
}
async function loadAbout(){
  let html='';
  for(const url of [...(getLocale()==='en'?[new URL('./about.en.md?v=1.3.0-20261224-native-1',import.meta.url)]:[]),new URL('./about.md?v=1.3.0-20261224-native-1',import.meta.url)]){
    try{const response=await fetch(url,{cache:'no-cache'});if(response.ok)html=renderMarkdown(await response.text(),1)}catch{}
    if(html)break;
  }
  S.about={html};draw();
}
function openAbout(){S.about=null;go('about');return loadAbout()}
const MANUAL_COLORS={blue:'#007aff',green:'#34c759',orange:'#ff9500',red:'#ff3b30',purple:'#af52de',gray:'#8e8e93',teal:'#30b0c7',indigo:'#5856d6'};
function renderManual(source){
  const out=[],lead=[];let cards=[],title='',section=null,fenced=false;
  const close=()=>{
    if(!section)return;
    const body=renderMarkdown(section.lines.join('\n'),3).replace(/<blockquote>(?=<p>注意)/g,'<blockquote class="warn">');
    cards.push(`<details class="manual-sec"><summary class="manual-sum"><span class="ri" style="background:${section.color}">${ic(section.icon,17)}</span><span class="manual-sum-t">${esc(section.title)}</span><span class="manual-chev">${ic('chev',14)}</span></summary><div class="manual-body about-md">${body}</div></details>`);
    section=null;
  };
  const flush=()=>{close();const card=grp(cards,'',esc(title));if(card)out.push(card);cards=[];title=''};
  for(const line of String(source).replace(/\r\n?/g,'\n').split('\n')){
    if(section&&/^\s*```/.test(line))fenced=!fenced;
    const head=fenced?null:/^###[ \t]+(.+?)(?:[ \t]*\{([a-zA-Z]+)[ \t]+([a-z]+)\})?[ \t]*$/.exec(line),group=fenced?null:/^##[ \t]+(.+?)[ \t]*$/.exec(line);
    if(head){close();section={title:head[1],icon:I[head[2]]?head[2]:'doc',color:MANUAL_COLORS[head[3]]||MANUAL_COLORS.blue,lines:[]}}
    else if(group){flush();title=group[1]}
    else if(section)section.lines.push(line);
    else if(!/^#[ \t]/.test(line)&&line.trim())lead.push(line.trim());
  }
  flush();
  return out.length?`${lead.length?`<p class="manual-intro">${esc(lead.join(' '))}</p>`:''}${out.join('')}`:'';
}
async function loadManual(){
  let html='';
  for(const url of [...(getLocale()==='en'?[new URL('./manual.en.md?v=1.3.0-20261224-native-1',import.meta.url)]:[]),new URL('./manual.md?v=1.3.0-20261224-native-1',import.meta.url)]){
    try{const response=await fetch(url,{cache:'no-cache'});if(response.ok)html=renderManual(await response.text())}catch{}
    if(html)break;
  }
  S.manual={html};draw();
}
function openManual(){S.manual=null;go('manual');return loadManual()}

function openDev(id,to){
  if(!S.devices.some(d=>d.id===id))return;
  const same=id===S.dev;
  if(same&&to===S.tab&&S.st.length===1)return;
  nav(to,id,false,null,isDev(S.tab)?0:1);
  if(!same||!cfg())run(async()=>{await loadSettings();draw()});
}
const RESUME={};
const OPEN={gone:()=>openRemoved(),about:()=>openAbout(),manual:()=>openManual(),sys:async()=>{nav('sys',undefined,false,null,1);updates.refresh();await loadStore()}};
const loadQR=()=>window.IPhoneBackupQR?Promise.resolve():new Promise((ok,no)=>{const s=el('script');s.src=new URL('./qrcode.js?v=1.3.0-20261224-native-1',import.meta.url).href;s.onload=ok;s.onerror=()=>no(new Error(t('请稍后重试。')));document.head.append(s)});
async function copyText(text){
  if(navigator.clipboard&&window.isSecureContext)return navigator.clipboard.writeText(text);
  // 用 http 地址访问 NAS 时浏览器不提供剪贴板接口
  const a=el('textarea');a.value=text;a.readOnly=true;a.style.cssText='position:fixed;opacity:0';document.body.append(a);a.select();
  try{if(!document.execCommand('copy'))throw new Error(t('没有复制成功，请长按链接手动复制。'))}finally{a.remove()}
}
async function shareSheet(){
  await loadQR();
  const url=location.origin+'/',local=/^(localhost$|127\.|\[::1\]$)/.test(location.hostname);
  const s=sheet(`<h3>${T('手机扫码打开')}</h3><p>${T('用 iPhone 相机扫码，在 Safari 里点“分享”→“添加到主屏幕”，以后就能像应用一样打开。')}</p><div class="qrc">${window.IPhoneBackupQR.svg(url,t('应用链接二维码'))}</div><p class="qru">${esc(url)}</p>${local?`<p class="qrw">${T('现在用的是本机地址，手机打不开。请先用 NAS 的局域网地址打开本页，再来扫码。')}</p>`:''}<button class="bt g" data-copy>${T('复制链接')}</button>`);
  const b=s.querySelector('[data-copy]');b.onclick=()=>run(async()=>{await copyText(url);b.textContent=t('已复制')});
}
function selectTab(name){
  nav(name,undefined,false,null,name==='sys'?1:0);
  if(name==='sys'){updates.refresh();return run(loadStore)}
}
function rememberNavigation(){
  if(!S.user)return;
  try{sessionStorage.setItem('iphonebackup.navigation.v1',JSON.stringify({owner:S.user.id,tab:S.tab,dev:S.dev}))}catch{}
  const hash='#'+S.tab;
  if(location.hash!==hash)window.history.replaceState(window.history.state,'',location.pathname+location.search+hash);
}
function navigationRoute(){
  let stored=null;
  try{stored=JSON.parse(sessionStorage.getItem('iphonebackup.navigation.v1'))}catch{}
  if(stored?.owner!==S.user?.id)stored=null;
  const known=name=>['devs','allbk','alltasks','logs','sys'].includes(name)||isDev(name);
  const hash=location.hash.slice(1),tab=known(hash)?hash:!hash&&known(stored?.tab)?stored.tab:'devs';
  const dev=S.devices.some(d=>d.id===stored?.dev)?stored.dev:null;
  return {tab:isDev(tab)&&!dev?'devs':tab,dev};
}
function restoreNavigation(){
  const route=navigationRoute();nav(route.tab,route.dev);
  if(isDev(route.tab))return run(async()=>{await loadSettings();draw()});
  if(route.tab==='sys')return run(loadStore);
}
const A={
tab:selectTab,back,pagereload:()=>location.reload(),refresh:()=>run(reload),reload:()=>{S.error='';S.loaded=false;draw();run(reload)},
 taskfilter:()=>pick(t('任务状态'),[['all',t('全部状态')],...['queued','running','succeeded','failed','cancelled','paused','interrupted'].map(state=>[state,stateLabel(state)])],taskFilter,value=>{taskFilter=value;draw(true)}),
 taskmore:()=>run(async()=>{
   if(taskPaging||!hist.hasMore)return;
   const owner=S.user?.id,generation=S.identityGeneration,cursor=hist.beginPage();taskPaging=true;taskPageError='';draw();
   try{const page=await api('tasks?'+new URLSearchParams({limit:'100',before:cursor}));if(owner===S.user?.id&&generation===S.identityGeneration){if(page?.recording_status==='available'||page?.recording_status==='partial')S.taskRecordingStatus=page.recording_status;S.tasks=hist.append(page)}}
   catch(error){if(isIdentityError(error))throw error;if(owner===S.user?.id)taskPageError=errorText(error)}
   finally{taskPaging=false;draw()}
 }),
go:r=>{const i=r.indexOf(':'),n=i<0?r:r.slice(0,i),arg=i<0?'':r.slice(i+1);if(n==='bkd'&&SC.classList.contains('dk')&&S.tab==='bk'&&S.st.length===1){S.bsel=arg;return draw()}if(n==='logs'){if(S.st.at(-1)?.n!=='logs')go('logs');return run(OPEN.logs)}if(OPEN[n])return openPage(OPEN[n],arg);go(n,arg)},
dev:id=>openDev(id,id===S.dev&&isDev(S.tab)?S.tab:'home'),devbk:id=>{const b=S.backups.find(x=>x.id===id);if(!b)return;openDev(backupDisplayDeviceId(b),'bk');S.bsel=id;draw()},
backup:()=>S.recordsWait||recordsFailed(S.dev)?fail(new Error(t('备份记录暂时无法读取'))):backupSheet(),cancel:id=>cancelTask(id),task:id=>run(()=>taskSheet(id)),
policy:id=>{
  if(!S.devices.some(d=>d.id===id))return;
  return openPage(OPEN.workflowPolicy,id);
},
sealing:id=>{
  if(!S.devices.some(d=>d.id===id))return;
  return openPage(OPEN.workflowSealing,id);
},
delv:id=>A.deleteHistory(id),verify:id=>A.archiveManage(id),
add:()=>location.assign('/onboarding'),
notifications:()=>openPage(OPEN.notifications),
qr:()=>run(shareSheet),
theme:(m,x)=>{
  window.IPhoneBackupTheme?.set(m);
  const g=x.closest('.thr'),now=themeMode(),label=g.closest('.rw')?.querySelector('.rx small');
  g.dataset.mode=now;g.querySelectorAll('button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.a==='theme:'+now)));
  if(label)label.textContent=t(themeLabel(now));
},
glass:(r,x)=>{
  const read=()=>!!(window.IPhoneBackupTheme?.glass?.()??true);
  window.IPhoneBackupTheme?.setGlass?.(!read());
  const now=read(),label=x.closest('.rw')?.querySelector('.rx small');
  x.classList.toggle('on',now);x.setAttribute('aria-checked',String(now));
  if(label)label.textContent=x.dataset[now?'on':'off'];
},
aboutreload:()=>{S.about=null;draw();run(loadAbout)},
manualreload:()=>{S.manual=null;draw();run(loadManual)},
logout:()=>signOut().catch(fail),
rev:(a,e)=>{e.textContent=e.textContent.startsWith('•')?e.dataset.v:'•••• ••••'},
pick:k=>{
  const c=cfg();
  if(k==='lang')return pick(t('语言'),[['zh-CN','简体中文'],['en','English']],getLocale(),async v=>{if(v===getLocale())return;try{await saveLocalePreference(v);location.reload()}catch(error){fail(error)}});
  if(k==='access')return pickAccess();
  if(!c||locked()||policyEditBlocked())return;
  const keep=historySettings(c);
  pick(t('备份模式'),[['latest',t('仅保留当前备份'),t('每次备份更新同一份，不保留旧版本。')],['history',t('保留多个历史版本'),t('没变的文件用硬链接共用一份，不多占空间。')]],keep.backupPolicy,v=>{if(v===keep.backupPolicy)return;const policy={enabled:v==='history',count:DEFAULT_HISTORY_RETENTION};run(()=>policy.enabled?applyPolicy(policy):confirmCurrentOnly(policy))});
},
keep:d=>{const c=cfg();if(!c||locked()||policyEditBlocked())return;const keep=historySettings(c),n=Math.min(MAX_HISTORY_RETENTION,Math.max(1,keep.retention+Number(d)));if(n!==keep.retention)run(()=>applyPolicy({enabled:true,count:n}))},
rmdev:()=>{if(!locked())removeDevice()},
back1:id=>{const g=(S.gone||[]).find(x=>x.id===id);asheet(t('{0}：这是以前的设备记录。重新添加需要接上数据线，设置会回到默认；彻底移除会删除配对资料和这条记录。备份文件都保留。',g?.name||t('未命名设备')),[[t('重新添加'),()=>location.assign('/onboarding')],[t('彻底移除记录'),()=>run(()=>leaveGone(id,'forget',T('已彻底移除，备份已保留。'))),1]])}};

const barButton=([key,icon,label],cls)=>`<button class="${cls}" data-a="${key==='add'?'add':'tab:'+key}">${ic(icon,26)}<span>${T(label)}</span>${key==='tasks'||key==='alltasks'||key==='sys'?'<i hidden></i>':''}</button>`;
$('#tb').innerHTML=barButton(MANAGEMENT[0],'mg')+'<div class="dvs" id="dvs"></div>'+barButton(['add','plus','添加设备'],'sd sda')+MANAGEMENT.slice(1).map(x=>barButton(x,'mg')).join('')+barButton(['sys','gear','系统设置'],'sd sds')+TABS.map(x=>barButton(x,'tbb')).join('');
document.addEventListener('click',e=>{const x=e.target.closest('[data-a]');if(!x||x.disabled)return;const page=x.closest('.pg');if(page&&page!==pages().at(-1))return;const i=x.dataset.a.indexOf(':'),a=i<0?x.dataset.a:x.dataset.a.slice(0,i),r=i<0?'':x.dataset.a.slice(i+1);A[a]?.(r,x)});
document.addEventListener('click',e=>{
  if(e.target.closest('button,a,input,select,textarea,label,[data-a]'))return;
  const bar=e.target.closest('.nb'),panel=bar?null:e.target.closest('.shp>.gr,.shp>h3')?.parentElement;
  const boxes=bar?[bar.closest('.pg')?.querySelector('.bd')]:panel?[panel,...panel.querySelectorAll('.task-content,.fkl,.workflow-body')]:[];
  const behavior=matchMedia('(prefers-reduced-motion: reduce)').matches?'auto':'smooth';
  for(const box of boxes)box?.scrollTo({top:0,behavior});
});
document.addEventListener('keydown',e=>{if((e.key==='Enter'||e.key===' ')&&e.target.dataset?.a&&e.target.tagName==='DIV'){e.preventDefault();e.target.click()}});
document.addEventListener('visibilitychange',()=>{if(!document.hidden&&S.user)poll();screen()});
window.addEventListener('pagehide',event=>{screenPreview.clear();if(event.persisted){workflow.reset();archives.reset()}else{workflow.dispose();archives.destroy()}});
window.addEventListener('pageshow',event=>{if(event.persisted&&S.user){draw();resumePage();poll();screen();archives.update()}});
window.addEventListener('hashchange',()=>{if(S.user&&!S.setup)restoreNavigation()});
const viewport=window.visualViewport;
let viewportFrame=0,viewportWidth=window.innerWidth,viewportHeight=window.innerHeight;
function syncViewport(){
  if(viewport&&Math.abs(viewport.scale-1)>.01)return;
  const height=Math.max(1,Math.round(viewport?.height||window.innerHeight)),top=Math.max(0,Math.round(viewport?.offsetTop||0));
  const f=document.activeElement,editing=SC.contains(f)&&(f.isContentEditable||f.tagName==='TEXTAREA'||f.tagName==='INPUT'&&!/^(checkbox|radio|button|submit|reset|file|range|color|hidden)$/.test(f.type));
  if(viewportWidth!==window.innerWidth){viewportWidth=window.innerWidth;viewportHeight=window.innerHeight}
  if(!editing&&window.innerHeight-height<120)viewportHeight=Math.max(height,window.innerHeight);
  SC.style.setProperty('--viewport-height',`${height}px`);SC.style.setProperty('--viewport-top',`${top}px`);
  SC.classList.toggle('keyboard-open',editing&&Math.max(viewportHeight,window.innerHeight)-height>120);
  if(!editing||f.closest('.shw:not(.on),.pg.in'))return;
  const box=f.closest('.sheet-body,.workflow-body,.nh-scroll,.task-content,.fkl,.shp,.bd');if(!box)return;
  const rect=f.getBoundingClientRect(),bounds=box.getBoundingClientRect(),bottom=Math.min(bounds.bottom,top+height)-12;
  if(rect.bottom>bottom)box.scrollTop+=rect.bottom-bottom;
  else if(rect.top<bounds.top+12)box.scrollTop-=bounds.top+12-rect.top;
}
function queueViewport(){if(!viewportFrame)viewportFrame=requestAnimationFrame(()=>{viewportFrame=0;syncViewport()})}
syncViewport();window.addEventListener('resize',queueViewport,{passive:true});
viewport?.addEventListener('resize',queueViewport,{passive:true});viewport?.addEventListener('scroll',queueViewport,{passive:true});
document.addEventListener('focusin',queueViewport);document.addEventListener('focusout',queueViewport);
new ResizeObserver(()=>{
  const wide=SC.clientWidth>=720;if(wide===dk())return;
  SC.classList.toggle('dk',wide);
  kept.clear();draw();
}).observe(SC);
new MutationObserver(lock).observe(SC,{childList:true});
// 弹窗里滑到头或滑在不可滚动处时，手机浏览器会把整页一起拖动
const pans=(x,v,d)=>{for(;x&&x!==SC;x=x.parentElement){if(/^(INPUT|TEXTAREA)$/.test(x.tagName))return true;const c=getComputedStyle(x),at=v?x.scrollTop:x.scrollLeft,max=v?x.scrollHeight-x.clientHeight:x.scrollWidth-x.clientWidth;if(/auto|scroll/.test(v?c.overflowY:c.overflowX)&&max>1&&(d>0?at>0:at<max-1))return true}return false};
let drag=null;
document.addEventListener('touchstart',e=>{const p=e.touches[0];drag={x:p.clientX,y:p.clientY,ok:null}},{passive:true});
document.addEventListener('touchmove',e=>{
  if(!drag||!e.cancelable||!SC.classList.contains('lk'))return;
  if(drag.ok===null){const p=e.touches[0],dx=p.clientX-drag.x,dy=p.clientY-drag.y,v=Math.abs(dy)>=Math.abs(dx);drag.ok=pans(e.target,v,v?dy:dx)}
  if(!drag.ok)e.preventDefault();
},{passive:false});
async function restoreStarted(task){S.tasks=hist.remember(task);draw();await taskSheet(task.id);poll()}
const openAllTasks=()=>nav('alltasks',undefined,false,null,1);
const ctx={S,P,A,OPEN,RESUME,SC,el,enc,esc,t,T,ic,row,grp,note,meter,waiting,cur,cfg,go,back,draw,toast,sheet,shut,asheet,alertx,pick,fail,run,locked,api,mutate,loadSettings,loadOverview,bytes,date,size,getLocale,storagePathLabel,deviceKind,shortDeviceModel,deviceOSName,storeReq,accountReq,storageStarting,restoreStarted,openAllTasks,taskUpdated:task=>{S.tasks=hist.remember(task);draw()},taskCancel:id=>A.cancelManagedTask(id),cancelTask,openDevice:openDev,getIdentityVersion:()=>S.identityGeneration,csrf:()=>csrf,sameBackup:b=>sameBackupRecords(S.backups,b),onHistoryDeleted:()=>{const frame=S.st.at(-1);if(frame?.n==='bkd'||frame?.n==='archiveManage'||frame?.n==='archiveFiles')back();else draw()}};
install(ctx);
installEdgeBack({root:document,topPage:()=>pages().at(-1),blocked:()=>SC.classList.contains('lk'),key:()=>[S.tab,S.dev,S.st.length].join('|')});
const updates=installAppUpdate(ctx);
const workflow=installWorkflow(ctx);
const archives=installHistory(ctx);
installNotifications(ctx);
A.cancel=id=>A.cancelManagedTask(id);
nav('devs');
boot();
