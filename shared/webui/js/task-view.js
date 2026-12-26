import {backupConnectionNoticeHTML,renderWirelessDiagnostics,backupFailureOrigin,backupIsLocalCleanup} from './backup-handoff.js?v=1.3.0-20261224-native-1';
import { serverMessage } from './server-message.js?v=1.3.0-20261224-native-1';
import { getLocale, ht, t } from './i18n.js?v=1.3.0-20261224-native-1';
import {escapeHTML as esc,bytes,kindLabel,stateLabel,active,icon} from './ui.js?v=1.3.0-20261224-native-1';
import {taskStateLabel,taskKindLabel} from './prepared-view.js?v=1.3.0-20261224-native-1';
import {copyPreparationTask,canCancelTask,nextIncrementalPreparation} from './backup-model.js?v=1.3.0-20261224-native-1';
import {deviceAttention,deviceAttentionHTML} from './task-attention.js?v=1.3.0-20261224-native-1';
import {isMigrationPackageImport} from './task-history.js?v=1.3.0-20261224-native-1';

const names={maintaining:t("回收旧数据与检查仓库"),queued:t("等待执行"),indexing:t("分析备份内容"),preflight:t("检查身份、设备与目录"),preparing:t("准备独立工作区"),extracting:t("读取并校验历史版本"),checking:t("再次核对目标条件"),connecting:t("启动设备服务与协议"),transferring:t("传输手机数据"),restoring:t("写入并应用还原数据"),verifying:t("校验备份完成标记"),archiving:t("保存并校验备份"),exporting:t("生成标准备份文件"),finalizing:t("等待设备完成与结果确认"),complete:t("完成"),engine:t("设备引擎执行（旧记录）")};
const plans={otherinspect:['preflight','indexing','complete'],maintenance:['preflight','maintaining','complete'],appscan:['preflight','indexing','complete'],inspect:['preflight','extracting','indexing','complete'],backup:['preflight','connecting','snapshot_preparing','transferring','verifying','archiving','complete'],restore:['preflight','extracting','checking','connecting','restoring','finalizing','complete'],export:['preflight','extracting','exporting','complete']};
Object.assign(names,{activation_handshake:t("建立苹果激活会话"),activation_request:t("等待苹果验证激活资料"),activation_apply:t("应用苹果签发的激活记录"),activation_verify:t("核对手机激活结果")});
plans['old-work-cleanup']=['preflight','maintaining','complete'];
plans.activation=['preflight','activation_handshake','activation_request','activation_apply','activation_verify','complete'];
names.snapshot_preparing=t("准备增量版本与核对文件元数据");
names.base_indexing=t("校验历史版本文件索引");
names.priming=t("核对增量来源");
names.retry_checking=t("检查本次任务可否重试（无需手机操作）");
names.copy_cloning=t("完成版本清理");
names.copy_indexing=t("保存版本文件索引");
names.copy_publishing=t("保存版本与恢复资料");
names.backup_finishing=t("完成恢复资料与保留策略收尾");
names.backup_recovery=t("更新迁移恢复资料");
names.backup_overview=t("生成备份内容概览");
names.archiving=t("提交并保存历史版本");
names.adopting=t("登记已验证的历史版本");
plans.importbackup=['preflight','extracting','verifying','archiving','complete'];
plans['migration-export']=['preflight','exporting','complete'];
plans.inspect=['preflight','extracting','indexing','archiving','complete'];
plans.verifybackup=['preflight','checking','complete'];
plans.baseprepare=['preflight','extracting','base_indexing','copy_cloning','copy_indexing','complete'];
names.ready=t("准备就绪，等待点击开始");
names.restore_cleanup=t("NAS 清理还原暂存");
function inventoryTask(task){
 return task.kind==='importbackup'&&(['snapshot_inventory','verification_metadata'].includes(task.progressScope)||task.phase==='checking'||
  task.stages?.some(stage=>stage.progressScope==='snapshot_inventory'||stage.phase==='checking'));
}
function nativePhaseLabel(task){
 if(task.kind==='restore')return task.message;
 if(!active(task))return taskStateLabel(task,stateLabel);
 if(task.state==='cancelling'||task.state==='archiving')return stateLabel(task.state);
 if(task.nativeProgress?.scope==='check')return t("正在校验备份");
 if(task.nativeProgress?.scope==='phone'&&task.nativeProgress?.state==='reconnecting')return t("正在重新连接");
 const progress=task.nativeProgress||{},rawPhase=progress.phase||'';
 const phase=progress.scope==='local'?(rawPhase.startsWith('local_')?rawPhase:`local_${progress.local?.phase||''}`):progress.scope==='phone'?rawPhase:'';
 const labels={preparing:t("正在准备备份"),waiting_authorization:t("等待手机授权"),waiting_device:t("等待手机响应"),receiving:t("正在接收手机数据"),sending:t("正在向手机发送数据"),completed:t("手机传输已结束，正在确认结果"),local_waiting:t("等待本地处理"),local_scanning:t("正在扫描本地备份"),local_copying:t("正在准备本地备份文件"),local_verifying:t("正在校验本地文件"),local_completed:t("本地准备已完成")};
 return Object.hasOwn(labels,phase)?labels[phase]:task.state==='queued'?stateLabel(task.state):t("正在执行");
}
export function nativeTaskMessage(task){
 if(task.kind==='restore')return task.message;
 if(active(task)||task.state==='succeeded'||task.state==='cancelled')return taskStateLabel(task,stateLabel);
 const params=task.messageParams||{};
 if(task.messageCode==='api.low_battery'&&[params.battery,params.min_battery].every(value=>Number.isFinite(value)&&value>=0&&value<=100))return t("电量 {0}%，低于 {1}%。接上电源即可备份。",params.battery,params.min_battery);
 const messages={
  'api.not_charging':t("手机未在充电，请连接电源后重试。"),
  'api.backup_stalled':t("手机长时间没有报告进展，请检查连接与手机提示后重试。"),
  'api.device_disconnected':t("设备连接已断开，请重新连接后重试。"),
  'api.storage_unavailable':t("存储不可用，请检查剩余空间与目录写入权限。"),
  'api.device_locked':t("请解锁手机后重新备份。"),
  'api.backup_trust_session_failed':t("NAS 没能和手机建立受信任的连接，请解锁手机后重试，仍然失败时请通过 USB 重新配对并在手机上点“信任”。"),
  'api.backup_service_unavailable':t("NAS 没能连上手机的备份服务，请解锁手机并保持亮屏后重试，仍然失败时请重启手机。"),
  'api.backup_handshake_incomplete':t("手机的备份服务没有完成握手，请重新连接手机后重试，仍然失败时请重启手机。"),
  'api.backup_failed':t("任务未完成"),
  'api.backup_cancelled':t("任务已停止"),
  'api.backup_stopped_by_user':t("任务已取消")
 };
 return (Object.hasOwn(messages,task.messageCode)?messages[task.messageCode]:'')||messages[`api.${task.failure?.code}`]||taskStateLabel(task,stateLabel);
}
function phaseLabel(task,phase){
 if(task.native&&task.kind==='restore'){
  const label={preparing:t("准备还原数据"),checking:t("校验还原数据"),restoring:t("还原手机"),complete:t("完成"),finished:t("任务未完成")};
  if(Object.hasOwn(label,phase))return label[phase];
 }
 if(task.native&&phase===task.phase)return nativePhaseLabel(task);
 if(task.kind==='inspect'){
  if(phase==='preflight')return t("正在检查备份目录");
  if(phase==='extracting')return t("正在读取备份清单");
  if(phase==='indexing')return t("正在分析备份内容");
  if(phase==='archiving')return t("正在保存统计结果");
 }
 if(task.kind==='restore'){
  if(phase==='extracting')return t("准备还原工作区");
  if(phase==='restoring')return t("发送请求与传输还原数据");
  if(phase==='finalizing')return t("核对手机还原结果");
 }
 if(['verifybackup','importbackup'].includes(task.kind)&&phase==='preflight')return t("检查来源权限与目录");
 if(phase==='checking'){
  if(task.kind==='verifybackup'||task.progressScope==='backup_verification'||task.stages?.some(stage=>stage.progressScope==='backup_verification'))return t("完整校验备份");
  if(inventoryTask(task))return t("校验仓库数据块");
 }
 if(inventoryTask(task)){
  if(phase==='extracting')return t("读取快照逻辑清单");
 }
 if(task.kind==='migration-export'&&phase==='exporting')return t("打包所选版本");
 return task.kind==='export'&&phase==='preflight'?t("检查来源权限与目录"):names[phase]||t("设备执行");
}
function taskPlan(task){
 let plan=task.copyOnly?[...new Set([...(task.stages||[]).map(stage=>stage.phase),task.phase,'complete'].filter(Boolean))]:plans[task.kind];
 if(!plan)return plan;
 if(task.kind==='backup') {
  const has=phase=>task.phase===phase||task.stages?.some(stage=>stage.phase===phase);
  // Preserve the observed order for old/short preliminary preparation. New
  // directory snapshots request the phone before walking the previous tree.
  if(task.storageFormat!=='directory-v1'&&has('preparing')&&!has('snapshot_preparing'))plan=['preflight','preparing','connecting','transferring','verifying','archiving','complete'];
  else if(has('preparing'))plan=['preflight','preparing','connecting','snapshot_preparing','transferring','verifying','archiving','complete'];
 }
 if(task.kind==='restore'&&(task.state!=='succeeded'||task.stages?.some(stage=>stage.phase==='restore_cleanup')))plan=[...plan.slice(0,-1),'restore_cleanup','complete'];
 if(inventoryTask(task)){
  const checked=task.phase==='checking'||task.stages?.some(stage=>stage.phase==='checking');
  plan=['preflight',...(checked?['checking']:[]),'extracting','adopting','complete'];
 }
 plan=plan.filter(phase=>phase!=='copy_indexing'||task.phase===phase||task.stages?.some(stage=>stage.phase===phase));
 if(task.kind==='backup'&&(task.phase==='retry_checking'||task.stages?.some(stage=>stage.phase==='retry_checking')))plan=[...plan.slice(0,-1),'retry_checking','complete'];
 if(task.kind==='importbackup'&&(task.phase==='adopting'||task.stages?.some(stage=>stage.phase==='adopting')))plan=plan.map(phase=>phase==='archiving'?'adopting':phase);
 if(task.preparation&&['backup','restore'].includes(task.kind)){const boundary=task.kind==='backup'&&task.storageFormat==='directory-v1'?1:2;plan=[...plan.slice(0,boundary),'ready',...plan.slice(boundary)];}
 if(['backup','importbackup'].includes(task.kind)&&(task.phase==='base_indexing'||task.stages?.some(stage=>stage.phase==='base_indexing')))plan=[...plan.slice(0,-1),'base_indexing','complete'];
 return plan;
}
export function taskTime(value){if(!value)return'—';const d=new Date(value);return Number.isNaN(+d)?'—':d.toLocaleString(getLocale(),{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false});}
export function elapsed(task,now=Date.now()){const end=task.finishedAt||(!active(task)?task.updatedAt:null);const n=Math.max(0,Math.floor(((end?+new Date(end):now)-+new Date(task.createdAt))/1000));if(!Number.isFinite(n))return'—';return n<60?t("{0} 秒", n):n<3600?t("{0} 分 {1} 秒", Math.floor(n/60), n%60):t("{0} 小时 {1} 分", Math.floor(n/3600), Math.floor(n%3600/60));}

export function contentOverviewStage(task) {
 if(task.state==='queued'||task.state==='cancelling')return stateLabel(task.state);
 return phaseLabel(task,task.phase==='queued'||!task.phase?'preflight':task.phase);
}
function legacyPhase(message,kind){if(/校验备份完成|完成标记/.test(message))return'verifying';if(/归档|保存独立历史/.test(message))return'archiving';if(/暂存|解压|提取/.test(message))return'extracting';if(/正在检查/.test(message))return'preflight';if(/传输/.test(message))return kind==='restore'?'restoring':'transferring';if(/还原成功|重启|最终/.test(message))return'finalizing';if(/还原|连接|服务|协议|信任|配对/.test(message))return'engine';return null;}
const startupNames=new Map([
 ["正在发送同步通知并准备同步锁","发送同步通知与准备同步锁"],["同步预通知已发送，正在关闭通知连接","关闭同步预通知连接"],["同步预通知连接已关闭","同步预通知已完成"],["同步锁通知已发送，正在关闭通知连接","关闭同步锁通知连接"],["同步锁通知连接已关闭","同步锁通知已完成"],["正在申请手机 AFC 同步互斥锁","申请 AFC 同步锁"],["同步开始通知已发送，正在关闭通知连接","关闭同步开始通知连接"],["同步开始通知连接已关闭","同步开始通知已完成"],["手机已开始文件协议处理，尚未报告整体传输进度","首个文件处理"],
 ["正在请求手机备份服务","请求设备服务"],["正在进行 DeviceLink 连接握手","DeviceLink 握手"],["正在协商 MobileBackup2 协议","MobileBackup2 协商"],["手机备份协议已响应，正在准备同步","协议响应"],
 ["正在等待手机同步锁","等待同步锁"],["已取得手机同步锁，正在准备备份信息","取得同步锁"],["正在读取手机基本信息与备份清单","手机基本信息"],["正在读取手机 App 清单","App 清单"],["正在准备手机 App 恢复信息与图标","App 恢复信息与图标"],
 ["正在向手机发送备份请求","发送备份请求"],["备份请求已发送，等待手机准备文件操作","等待手机准备数据"],["手机已显示本机授权页面，请在手机上完成密码确认","等待手机密码确认"],["手机本机授权页面已关闭，正在等待系统返回验证结果","等待授权结果"],["手机已开始文件处理，正在等待真实传输进度","首个文件处理"],
 ["无线备份安全通道已建立，等待手机备份协议响应","无线安全通道已建立"]
]);
export function startupProcess(task){
 const result=[];
 const boundary=(task.stages||[]).filter(s=>s.phase==='connecting'&&s.finishedAt).at(-1)?.finishedAt;
 for(const entry of task.logs||[]){if(boundary&&+new Date(entry.at)>+new Date(boundary)+1)break;const name=startupNames.get((entry.message||'').replaceAll('还原','备份'));if(!name||!entry.at||Number.isNaN(+new Date(entry.at)))continue;
  if(result.at(-1)?.message===entry.message)continue;
  if(result.length)result.at(-1).finishedAt=entry.at;
  result.push({name:task.kind==='restore'?name.replaceAll('备份','还原'):name,message:entry.message,startedAt:entry.at});
  if(name==='首个文件处理')break;
 }
 // There are no inferred historic events. Without fixed native events or the
 // direct Go TLS event, old task records remain a coarse startup stage.
 if(result.length&&result.at(-1).name!=='首个文件处理'){
  const end=boundary||(!active(task)?task.finishedAt||task.updatedAt:null);
  if(end&&+new Date(end)>=+new Date(result.at(-1).startedAt))result.at(-1).finishedAt=end;
 }
 return result;
}
export function taskPresentation(task){
 if(task.native){
  const phase=task.state==='succeeded'?'complete':task.phase||'queued',terminal=!active(task);
  const value=task.nativeProgress?.percent,stages=task.stages||[];
  const plan=stages.map(stage=>stage.phase);
  if(!plan.includes(phase))plan.push(phase);
  return {stages,phase,percent:Number.isFinite(value)&&value>=0&&value<=100?value:null,terminal,failed:terminal&&task.state!=='succeeded',plan};
 }
 const stages=task.stages?.length?task.stages.map(s=>({...s})):[];
 if(!stages.length){const logs=task.logs||[];for(const entry of (!active(task)?logs.slice(0,-1):logs)){let phase=legacyPhase(entry.message,task.kind);if(task.kind==='backup'&&phase==='extracting')phase='preparing';if(phase&&stages.at(-1)?.phase!==phase){if(stages.length)stages.at(-1).finishedAt=entry.at;stages.push({phase,startedAt:entry.at,message:entry.message});}}}
 const conflictingCompletion=task.phase==='complete'&&task.state!=='succeeded';
 const phase=task.state==='succeeded'?'complete':conflictingCompletion?(stages.filter(s=>s.phase!=='complete').at(-1)?.phase||'engine'):task.phase&&task.phase!=='queued'?task.phase:stages.at(-1)?.phase||'queued';
 let percent=task.state==='succeeded'?100:conflictingCompletion?null:task.phase&&['phase','operation','backup_verification'].includes(task.progressScope)&&Number.isFinite(task.progress)&&task.progress>=0&&task.progress<=100?task.progress:null;
 if(!conflictingCompletion&&percent===null&&!['transferring','restoring'].includes(phase))for(const [done,total] of [[task.doneBytes,task.totalBytes],[task.doneFiles,task.totalFiles]])if(Number.isSafeInteger(done)&&Number.isSafeInteger(total)&&done>=0&&total>0&&done<=total){percent=done/total*100;break;}
 const terminal=!active(task),failed=terminal&&task.state!=='succeeded';
 return {stages,phase,percent,terminal,failed,plan:task.stages?.length?(taskPlan(task)||[...new Set(stages.map(s=>s.phase).concat(phase))]):[...new Set(stages.map(s=>s.phase).concat(phase,'complete'))]};
}
export function stageSucceeded(task,s){
 if(!s||s.phase==='complete')return s?.phase==='complete'&&task.state==='succeeded';
 if(backupFailureOrigin(task)?.phase===s.phase)return false;
 if(s.outcome)return s.outcome==='completed';
 if(!active(task)&&task.state!=='succeeded'&&s.phase===task.phase)return false;
 return !!s.finishedAt;
}
export function recoveredWorkspaceStatus(task){
 if(task?.kind!=='backup'||task.phase!=='snapshot_preparing')return '';
 switch(task.message){
  case '正在检查旧增量工作区':
  case '已复用旧增量工作区':
  case '正在从历史备份准备增量工作区':return serverMessage(task.message);
  default:return '';
 }
}
export function workflowProgress(task){
 const p=taskPresentation(task),plan=taskPlan(task);
 const total=plan?.length||0,known=!!task.stages?.length&&!!total;
 const done=new Set((task.stages||[]).filter(s=>stageSucceeded(task,s)&&s.phase!=='complete').map(s=>s.phase));
 const cleanupFailed=task.kind==='restore'&&p.stages.some(stage=>stage.phase==='restore_cleanup'&&stage.outcome==='failed');
 if(task.state==='succeeded')done.add('complete');
 const completed=task.state==='succeeded'&&!cleanupFailed?total:known?plan.filter(phase=>done.has(phase)).length:null;
 return {...p,total,completed,cleanupFailed};
}
function inventoryMetrics(task){
 if(task.phase!=='extracting'||task.progressScope!=='snapshot_inventory')return [];
 const values=[];
 if(Number.isSafeInteger(task.doneBytes)&&task.doneBytes>=0){
  const total=Number.isSafeInteger(task.totalBytes)&&task.totalBytes>=task.doneBytes?` / ${bytes(task.totalBytes)}`:'';
  values.push(t("已索引逻辑大小 {0}{1}",bytes(task.doneBytes),total));
 }
 if(Number.isSafeInteger(task.doneFiles)&&task.doneFiles>=0){
  const total=Number.isSafeInteger(task.totalFiles)&&task.totalFiles>=task.doneFiles?` / ${task.totalFiles.toLocaleString(getLocale())}`:'';
  values.push(t("清单文件 {0}{1}",task.doneFiles.toLocaleString(getLocale()),total));
 }
 return values;
}
function verificationMetrics(task){
 if(task.phase==='preflight'&&task.progressScope==='verification_metadata'&&Number.isSafeInteger(task.doneFiles))
  return [t("已检查 {0} 个文件的权限",task.doneFiles.toLocaleString(getLocale()))];
 if(task.phase!=='checking'||task.progressScope!=='backup_verification')return [];
 const count=value=>value.toLocaleString(getLocale());
 const values=[];
 if(Number.isSafeInteger(task.doneBytes)&&Number.isSafeInteger(task.totalBytes))values.push(t("已处理 {0}{1}",bytes(task.doneBytes),` / ${bytes(task.totalBytes)}`));
 if(Number.isSafeInteger(task.doneFiles)&&Number.isSafeInteger(task.totalFiles))values.push(t("已校验 {0} / {1} 个文件",count(task.doneFiles),count(task.totalFiles)));
 return values;
}

function restorePhaseDetails(task,phase,now){
 if(task.kind!=='restore')return [];
 if(phase==='extracting'){
  const prep=task.restorePreparation;
  if(prep&&[prep.reusedFiles,prep.copiedFiles].every(n=>Number.isSafeInteger(n)&&n>=0)){
   const count=n=>n.toLocaleString(getLocale());
   return [t("已准备 {0} 个文件 · 复用 {1} 个 · 校验并复制 {2} 个",
    count(prep.reusedFiles+prep.copiedFiles),count(prep.reusedFiles),count(prep.copiedFiles))];
  }
  if(task.phase===phase&&Number.isSafeInteger(task.doneFiles)&&task.doneFiles>=0)
   return [t("已准备 {0} 个文件",task.doneFiles.toLocaleString(getLocale()))];
 }
 if(phase==='restoring'){
  const transfer=task.restoreTransfer;
  if(!transfer||![transfer.sentBytes,transfer.sentFiles].every(n=>Number.isSafeInteger(n)&&n>=0))return [];
  const request=Date.parse(transfer.lastRequestAt);
  const details=[task.transport==='network'
    ? t("Wi-Fi 已发送 {0} 数据 · {1} 次文件发送完成",bytes(transfer.sentBytes),transfer.sentFiles.toLocaleString(getLocale()))
    : t("USB 已发送 {0} 数据 · {1} 次文件发送完成",bytes(transfer.sentBytes),transfer.sentFiles.toLocaleString(getLocale()))];
  if(Number.isFinite(request)){
   details.push(t("最近一次手机文件请求 {0}",taskTime(transfer.lastRequestAt)));
   if(active(task)&&task.phase===phase&&!task.deviceAction){
    const wait=elapsed({state:'running',createdAt:transfer.lastRequestAt},now);
    details.push(transfer.sending?t("正在处理最近一批文件请求"):t("等待下一条手机指令或最终结果"));
    details.push(t("距最近一次文件请求 {0}",wait));
   }
  }
  return details;
 }
 if(phase==='finalizing'&&Number.isFinite(Date.parse(task.devicePhaseCompletedAt))){
  return [t("手机已报告还原成功 · {0}",taskTime(task.devicePhaseCompletedAt))];
 }
 return [];
}
function renderInventoryProgress(task,p,compact){
 const succeeded=task.state==='succeeded',inventory=p.phase==='extracting'&&task.progressScope==='snapshot_inventory';
 const verifying=p.phase==='checking'&&task.progressScope==='backup_verification'&&p.percent!==null;
 const measured=inventory&&Number.isSafeInteger(task.doneBytes)&&Number.isSafeInteger(task.totalBytes)&&
  task.doneBytes>=0&&task.totalBytes>0&&task.doneBytes<=task.totalBytes;
 const percent=succeeded?100:verifying?p.percent:measured?task.doneBytes/task.totalBytes*100:0;
 const displayed=verifying?Math.floor(percent):Math.round(percent);
 const determinate=succeeded||measured||verifying;
 const count=succeeded?t("任务已完成"):p.terminal?t("任务已停止"):inventory?t("快照逻辑清单"):phaseLabel(task,p.phase);
 const status=succeeded?t("任务完成 100%"):p.terminal?t("任务已停止"):verifying?`${displayed}%`:measured?t("清单逻辑量 {0}%",displayed):t("正在执行");
 const metrics=inventory?inventoryMetrics(task):verificationMetrics(task);
 const message=serverMessage(task.message);
 const title=task.kind==='verifybackup'?t("备份校验"):t("接续旧备份目录");
 return `<section class="tk-task-progress tk-workflow ${p.failed?'failed':succeeded?'success':'running'}${compact?' compact':''}"><div class="tk-task-progress-heading"><strong>${esc(title)}</strong><span>${esc(count)}</span></div><div class="tk-task-progress-track${determinate||p.terminal?'':' unmeasured'}" role="progressbar" aria-label="${esc(count)}" aria-valuemin="0" aria-valuemax="100"${determinate?` aria-valuenow="${displayed}"`:''} aria-valuetext="${esc(status)}"><span style="width:${percent}%"></span></div><div class="tk-workflow-current"><strong>${esc(phaseLabel(task,p.phase))}</strong><span>${esc(status)}</span></div>${metrics.length?`<p>${esc(metrics.join(' · '))}</p>`:''}${message?`<p>${esc(message)}</p>`:''}</section>`;
}
const knownMigrationBytes=value=>Number.isSafeInteger(value)&&value>=0;

function migrationPercent(task){
 const {totalBytes:total,doneBytes:done}=task;
 if(!knownMigrationBytes(total)||total===0||!knownMigrationBytes(done)||done>total)return null;
 return done===total?100:Math.min(99,Math.round(done/total*100));
}

export function migrationTaskEntriesHTML(tasks){
 return tasks.filter(task=>active(task)&&(task.kind==='migration-export'||isMigrationPackageImport(task))).map(task=>{
  const percent=['extracting','exporting'].includes(task.phase)?migrationPercent(task):null;
  const status=task.state==='running'&&percent!==null&&percent<100
   ?`${t("进行中")} · ${t("已处理 {0}%",percent)}`
   :serverMessage(task.message)||taskStateLabel(task,stateLabel);
  return `<div class="tk-task-activity"><span class="tk-task-activity-icon">${icon('clock')}</span><div><strong>${esc(taskKindLabel(task))}</strong><p>${esc(status)}</p></div><button type="button" class="tk-link" data-task="${esc(task.id)}">${ht("查看进度")}${icon('chevron')}</button></div>`;
 }).join('');
}

function renderMigrationExportProgress(task,compact){
 const succeeded=task.state==='succeeded',terminal=!active(task);
 const known=knownMigrationBytes;
 const total=task.totalBytes,done=task.doneBytes,pack=task.migrationExport;
 const measuredPercent=migrationPercent(task),measured=measuredPercent!==null;
 const width=succeeded?100:measured?done/total*100:0;
 const percent=succeeded?100:measuredPercent;
 const status=succeeded?t("任务完成 100%"):terminal?t("任务已停止"):measured&&done===total?t("正在保存迁移包"):
  measured?t("已处理 {0}%",percent):phaseLabel(task,task.phase||'queued');
 const metrics=[];
 if(known(total)){
  metrics.push(known(pack?.versionCount)&&pack.versionCount>0
   ?t("{0} 个版本的逻辑总量 {1}",pack.versionCount,bytes(total))
   :t("备份版本的逻辑总量 {0}",bytes(total)));
 }
 if(known(done))metrics.push(t("已处理逻辑量 {0}",bytes(done)));
 if(known(pack?.writtenBytes)){
  metrics.push(t(succeeded?"迁移包大小 {0}":terminal?"停止前迁移包已写入 {0}":"迁移包已写入 {0}",bytes(pack.writtenBytes)));
 }
 if(known(task.doneFiles)&&!compact)metrics.push(t("{0}{1} 个文件",task.doneFiles.toLocaleString(getLocale()),''));
 const title=t("迁移包进度");
 return `<section class="tk-task-progress tk-workflow ${succeeded?'success':terminal?'failed':'running'}${compact?' compact':''}">
  <div class="tk-task-progress-heading"><strong>${esc(title)}</strong><span>${esc(status)}</span></div>
  <div class="tk-task-progress-track${succeeded||measured||terminal?'':' unmeasured'}" role="progressbar" aria-label="${esc(title)}" aria-valuemin="0" aria-valuemax="100"${succeeded||measured?` aria-valuenow="${percent}"`:''} aria-valuetext="${esc(status)}"><span style="width:${width}%"></span></div>
  <div class="tk-task-metrics">${metrics.map(text=>`<span>${esc(text)}</span>`).join('')}</div>
  ${!compact&&known(total)?`<p>${ht("进度按所选版本的逻辑数据量计算。多个版本共用的文件只写入一次。")}</p>`:''}
 </section>`;
}

function nativeLocalMetrics(task){
 const progress=task.nativeProgress||{},local=progress.local,metrics=[],known=value=>Number.isSafeInteger(value)&&value>=0;
 if(progress.scope==='local'&&local){
  if(known(local.bytes))metrics.push(t("已处理 {0}{1}",bytes(local.bytes),local.totalsKnown===true&&known(local.totalBytes)&&local.totalBytes>=local.bytes?` / ${bytes(local.totalBytes)}`:''));
  if(known(local.files))metrics.push(t("{0}{1} 个文件",local.files.toLocaleString(getLocale()),local.totalsKnown===true&&known(local.totalFiles)&&local.totalFiles>=local.files?` / ${local.totalFiles.toLocaleString(getLocale())}`:''));
  if(known(local.scannedFiles))metrics.push(t("已扫描 {0} 个文件",local.scannedFiles.toLocaleString(getLocale())));
 }
 const sent=progress.scope==='restore'?progress.sent:null;
 if(sent)metrics.push(t("已写入手机 {0}{1}",bytes(sent.bytes),sent.measured?` / ${bytes(sent.totalBytes)}`:''));
 return metrics;
}
function nativeTransferMetrics(task){
 const progress=task.nativeProgress||{},transfer=progress.transfer,known=value=>Number.isSafeInteger(value)&&value>=0;
 // 备份只统计手机传到 NAS 的数据；NAS 回给手机的少量应答不是备份内容。
 return transfer&&progress.scope!=='check'&&known(transfer.received_bytes)&&known(transfer.received_files)?[t("累计接收 {0} · {1} 个文件",bytes(transfer.received_bytes),transfer.received_files.toLocaleString(getLocale()))]:[];
}
function nativeRestoreNote(){
 return t("来源备份保留，还原用的临时文件在结束后自动删除。失败或重启后不会自动重跑。");
}
// 还原的预计时间 = 本阶段已用时间 × 剩余比例 ÷ 已完成比例；起止都取 NAS 记录的时间，不用浏览器时钟。
function nativeRestoreEstimate(task){
 const progress=task.nativeProgress||{},percent=progress.percent,phone=progress.scope==='restore';
 const measured=task.state==='running'&&Number.isFinite(percent);
 const seconds=(Date.parse(progress.measuredAt||'')-Date.parse(progress.startedAt||''))/1000;
 const ready=measured&&percent>=1&&percent<100&&Number.isFinite(seconds)&&seconds>=30;
 return {seconds:ready?(100-percent)*seconds/percent:null,
  label:ready?t(phone?"手机还原预计剩余 {0}":"本地复制预计剩余 {0}",estimateDurationText((100-percent)*seconds/percent)):'',
  note:measured&&phone?t(progress.sent?.measured?"进度按已写入手机的数据量计算，预计时间按本阶段平均速度估算；写完后手机还要自行处理一段时间。":"进度由手机报告，可能停顿或跳变；预计时间按本阶段平均速度估算。"):ready?t("预计时间按本阶段平均速度估算，不含之后的校验和手机还原。"):''};
}
const transferSamples=new Map();
// 速度 = 页面先后读到的累计字节差 ÷ 间隔时间，两端都用浏览器时钟，不拿浏览器时间去比 NAS 时间。
// 页面刚打开、样本不足 2 秒时先用 NAS 自己量到的每秒字节数。
function receiveSpeed(task,now){
 const progress=task.nativeProgress||{},total=progress.transfer?.received_bytes;
 if(task.state!=='running'||progress.state!=='running'||progress.scope!=='phone'||!Number.isSafeInteger(total)){transferSamples.delete(task.id);return null}
 let samples=transferSamples.get(task.id);
 if(!samples||total<samples.at(-1).bytes||now<samples.at(-1).at){
  if(transferSamples.size>32)transferSamples.clear();
  transferSamples.set(task.id,samples=[]);
 }
 if(!samples.length||now-samples.at(-1).at>=1000)samples.push({at:now,bytes:total});
 while(samples.length>2&&now-samples[1].at>=10000)samples.shift();
 const span=now-samples[0].at,reported=progress.transferRate?.receiveBytesPerSecond;
 return span>=2000?(total-samples[0].bytes)*1000/span:Number.isFinite(reported)&&reported>=0?reported:null;
}
function rateText(value){
 let unit=0;
 while(value>=1024&&unit<3){value/=1024;unit++}
 return `${value.toLocaleString(getLocale(),{maximumFractionDigits:unit?1:0})} ${['B/s','KB/s','MB/s','GB/s'][unit]}`;
}
export function estimateDurationText(seconds){
 if(!Number.isFinite(seconds)||seconds<0)return '';
 const total=Math.ceil(seconds);
 return t("{0}小时{1}分{2}秒",Math.floor(total/3600),Math.floor(total%3600/60),total%60);
}
const phoneTransferPhases=['receiving','sending','waiting_device'];
// 平均速度 = 本阶段开始以来的进度 ÷ NAS 记录的耗时；起止都取 NAS 时间，不受浏览器时钟偏差影响。
function nativePhaseAverage(task){
 const progress=task.nativeProgress||{},local=progress.local,phone=progress.scope==='phone';
 if(progress.scope==='restore'){
  const seconds=(Date.parse(progress.measuredAt||'')-Date.parse(progress.startedAt||''))/1000;
  return progress.sent&&Number.isFinite(seconds)&&seconds>=5?{seconds,bytesPerSecond:progress.sent.bytes/seconds,percentPerSecond:null}:null;
 }
 const phases=phone?phoneTransferPhases:progress.scope==='local'&&local?.phase==='copying'?['local_copying']:null;
 if(!phases)return null;
 let start=null;
 for(const entry of task.logs||[]){
  if(phases.includes(entry.phase)){if(!start)start=entry}else if(entry.phase)start=null;
 }
 const startedAt=Date.parse(start?.at||progress.startedAt||'');
 const endedAt=Date.parse((phone?progress.lastActivityAt:local.updatedAt)||task.updatedAt||'');
 const seconds=(endedAt-startedAt)/1000;
 if(!Number.isFinite(seconds)||seconds<5)return null;
 const received=start?.native?.transfer?.received_bytes;
 const bytes=phone?progress.transfer?.received_bytes-(Number.isSafeInteger(received)?received:0):local.bytes;
 const percent=phone?progress.percent-(Number.isFinite(start?.percent)?start.percent:0):null;
 return {seconds,bytesPerSecond:Number.isSafeInteger(bytes)&&bytes>0?bytes/seconds:null,percentPerSecond:percent>0?percent/seconds:null};
}
const estimateSamples=new Map();
export function nativeBackupEstimate(task,now=Date.now()){
 const progress=task.nativeProgress||{},local=progress.local;
 const phone=progress.scope==='phone'&&progress.phase==='receiving';
 const copying=progress.scope==='local'&&local?.phase==='copying'&&local.totalsKnown===true;
 const terminal=!active(task),known=value=>Number.isSafeInteger(value)&&value>=0;
 const done=phone?progress.percent:copying?(local.totalBytes===0?local.files:local.bytes):null;
 const total=phone?100:copying?(local.totalBytes===0?local.totalFiles:local.totalBytes):null;
 const valid=task.kind==='backup'&&task.state==='running'&&progress.state!=='reconnecting'&&
  Number.isFinite(done)&&done>=0&&Number.isFinite(total)&&total>0&&done<total&&
  (phone||known(done)&&known(total));
 const reference=!terminal&&Number.isFinite(task.durationReference?.seconds)&&task.durationReference.seconds>0
  ?t("上次同连接、同模式任务耗时 {0}，仅作参考。",estimateDurationText(task.durationReference.seconds)):'';
 if(!valid){estimateSamples.delete(task.id);return {seconds:null,label:'',note:reference||(!terminal&&task.kind==='backup'?t("数据不足，暂无法估算剩余时间。"): '')}}
 let samples=estimateSamples.get(task.id);
 const unit=phone?'phone':local.totalBytes===0?'files':'bytes';
 if(!samples||samples.unit!==unit||samples.total!==total||done<samples.points.at(-1).done||now<samples.points.at(-1).at||now-samples.points.at(-1).at>30000){
  if(estimateSamples.size>=32)estimateSamples.delete(estimateSamples.keys().next().value);
  samples={unit,total,points:[],changedAt:now};estimateSamples.set(task.id,samples);
 }
 const points=samples.points,last=points.at(-1);
 if(last&&done>last.done)samples.changedAt=now;
 if(!last||now-last.at>=1000)points.push({at:now,done});
 while(points.length>2&&now-points[1].at>=60000)points.shift();
 const span=(now-points[0].at)/1000,delta=done-points[0].done;
 const seconds=span>=30&&delta>0&&(!phone||delta>=1)&&now-samples.changedAt<=30000?(total-done)*span/delta:null;
 if(Number.isFinite(seconds)&&seconds>0)return {seconds,label:t(phone?"手机传输预计剩余 {0}":"本地复制预计剩余 {0}",estimateDurationText(seconds)),note:t("按近期实际进度估算，不含后续校验与保存时间。")};
 const average=nativePhaseAverage(task);
 const rate=!average?null:phone?average.percentPerSecond:unit==='bytes'?average.bytesPerSecond:local.files>0?local.files/average.seconds:null;
 const fallback=rate>0?(total-done)/rate:null;
 if(!Number.isFinite(fallback)||fallback<=0)return {seconds:null,label:'',note:reference||t("数据不足，暂无法估算剩余时间。")};
 return {seconds:fallback,label:t(phone?"手机传输预计剩余 {0}":"本地复制预计剩余 {0}",estimateDurationText(fallback)),note:t("按本阶段平均速度估算，不含后续校验与保存时间。")};
}
function nativeIndeterminate(task,p){
 const progress=task.nativeProgress||{};
 return p.percent===null&&!p.terminal&&task.state!=='cancelling'&&(progress.scope!=='phone'||progress.phase!=='waiting_authorization');
}
// One-line summary for cards and list rows; it reports the same measured fields as the full panel.
export function taskProgressBrief(task,{now=Date.now()}={}){
 const p=taskPresentation(task),facts=[];
 if(!task.native)return {percent:p.terminal||p.percent===null?null:Math.round(p.percent),indeterminate:!p.terminal&&p.percent===null,label:taskStateLabel(task,stateLabel),facts};
 const progress=task.nativeProgress||{};
 if(!p.terminal){
  const total=progress.scope==='check'?null:progress.transfer?.received_bytes;
  if(Number.isSafeInteger(total)&&total>0)facts.push(t("累计接收 {0}",bytes(total)));
  const rate=receiveSpeed(task,now)??(['local','restore'].includes(progress.scope)?nativePhaseAverage(task)?.bytesPerSecond??null:null);
  if(rate!==null)facts.push(rateText(rate));
  facts.push(...nativeLocalMetrics(task).slice(0,1));
  const estimate=(task.kind==='restore'?nativeRestoreEstimate(task):nativeBackupEstimate(task,now)).label;
  if(estimate)facts.push(estimate);
 }
 return {percent:p.terminal||p.percent===null?null:Math.round(p.percent),indeterminate:nativeIndeterminate(task,p),label:nativePhaseLabel(task)||taskStateLabel(task,stateLabel),facts};
}
// A history-policy run reports the backend's local progress fields; nothing is estimated.
export function policyProgressBrief(policy){
 const known=value=>Number.isSafeInteger(value)&&value>=0,local=policy?.progress&&typeof policy.progress==='object'?policy.progress:{},facts=[];
 if(policy?.state!=='running')return {percent:null,indeterminate:false,label:t("尚未完成"),facts};
 const measured=local.totals_known===true&&known(local.bytes)&&known(local.total_bytes)&&local.total_bytes>=local.bytes;
 const label=local.phase==='scanning'?t("正在扫描本地备份"):local.phase==='copying'?t("正在准备本地备份文件"):local.phase==='verifying'?t("正在校验本地文件"):local.phase==='completed'?t("文件已准备好，正在收尾"):t("等待本地处理");
 if(local.phase==='scanning'||local.phase==='verifying'){
  if(known(local.scanned_files)&&local.scanned_files>0)facts.push(t("已扫描 {0} 个文件",local.scanned_files.toLocaleString(getLocale())));
 }else if(local.phase==='copying'||local.phase==='completed'){
  if(known(local.bytes))facts.push(t("已处理 {0}{1}",bytes(local.bytes),measured?` / ${bytes(local.total_bytes)}`:''));
  if(known(local.files))facts.push(t("{0}{1} 个文件",local.files.toLocaleString(getLocale()),local.totals_known===true&&known(local.total_files)&&local.total_files>=local.files?` / ${local.total_files.toLocaleString(getLocale())}`:''));
 }
 const percent=local.phase==='copying'&&measured&&local.total_bytes>0?Math.min(100,Math.floor(local.bytes*100/local.total_bytes)):null;
 return {percent,indeterminate:percent===null,label,facts};
}
// 整理保存：后端只给计数，没有总量，所以这里不推算百分比，也不估计剩余时间。
const sealingSteps={queued:"等待中",preparing:"准备",syncing:"写入磁盘",verifying:"核对文件",publishing:"登记",stopping:"正在暂停",paused:"已暂停",failed:"未完成",data_suspect:"数据可能不完整",discarding:"正在丢弃"};
const sealingLeads={queued:"手机上的数据已经传完，正在等待整理保存。",preparing:"正在准备整理保存这次备份。",syncing:"正在把这次备份写入磁盘。",verifying:"正在核对这次备份的文件。",publishing:"即将完成，正在登记为历史备份。",stopping:"正在暂停，写完手头的文件就会停下。",paused:"整理保存已暂停，传完的数据都还在。",failed:"整理保存没有完成，传完的数据还在 NAS 上。",data_suspect:"整理保存时磁盘写入出错，这份数据可能不完整。",discarding:"正在丢弃这次没有保存成功的备份。"};
export function sealingStep(sealing){
 if(sealing?.state!=='running')return typeof sealing?.state==='string'?sealing.state:'';
 return ['syncing','verifying','publishing'].includes(sealing.phase)?sealing.phase:'preparing';
}
export function sealingLead(sealing){const step=sealingStep(sealing);return Object.hasOwn(sealingLeads,step)?t(sealingLeads[step]):'';}
export function sealingProgressBrief(sealing){
 const counted=value=>Number.isSafeInteger(value)&&value>0,step=sealingStep(sealing),facts=[];
 if(counted(sealing?.scannedFiles))facts.push(t("已核对 {0} 个文件",sealing.scannedFiles.toLocaleString(getLocale())));
 if(counted(sealing?.bytes))facts.push(t("已写入 {0}",bytes(sealing.bytes)));
 return {percent:null,indeterminate:sealing?.state==='running'&&step!=='publishing',label:Object.hasOwn(sealingSteps,step)?t(sealingSteps[step]):'',facts};
}
function renderSealingProgress(task,sealing,compact){
 const brief=sealingProgressBrief(sealing),title=t("整理保存"),tone=task.state==='failed'?'failed':'running';
 const facts=brief.facts.map(text=>`<span>${esc(text)}</span>`);
 return `<section class="tk-task-progress tk-native-progress ${tone}${compact?' compact':''}" data-native-progress="${esc(task.id)}" data-progress-scope="history" data-progress-state="${esc(task.state)}"><div class="tk-task-progress-heading"><strong>${esc(title)}</strong><span></span></div><div class="tk-task-progress-track unmeasured${brief.indeterminate?' indeterminate':''}" role="progressbar" aria-label="${esc(title)}" aria-valuemin="0" aria-valuemax="100" aria-valuetext="${esc(brief.label)}"><span style="width:${brief.indeterminate?24:0}%"></span></div>${brief.label?`<div class="tk-workflow-current"><strong>${esc(brief.label)}</strong></div>`:''}${facts.length?`<div class="tk-task-metrics">${facts.join('')}</div>`:''}</section>`;
}
function renderNativeTaskProgress(task,compact,now){
 const progress=task.nativeProgress||{},p=taskPresentation(task);
 if(progress.scope==='check'&&task.state==='succeeded')p.percent=100;
 const status=nativePhaseLabel(task),measured=p.percent!==null;
 const title=progress.scope==='local'?t("NAS 本地处理"):progress.scope==='check'?t("备份校验"):status||t("任务进度");
 const indeterminate=nativeIndeterminate(task,p);
 const tone=task.state==='succeeded'?'success':p.failed?'failed':progress.scope==='phone'&&progress.phase==='waiting_authorization'?'waiting':'running';
 const speed=p.terminal?null:receiveSpeed(task,now),estimate=task.kind==='restore'?nativeRestoreEstimate(task):nativeBackupEstimate(task,now);
 const facts=[...nativeTransferMetrics(task),...nativeLocalMetrics(task)].map(text=>`<span>${esc(text)}</span>`);
 if(speed!==null)facts.push(`<span data-native-transfer-speed>${ht("速度 {0}",esc(rateText(speed)))}</span>`);
 const average=p.terminal?null:nativePhaseAverage(task)?.bytesPerSecond;
 if(average)facts.push(`<span data-native-average-speed>${ht("平均速度 {0}",esc(rateText(average)))}</span>`);
 if(estimate.label)facts.push(`<span data-native-estimate>${esc(estimate.label)}</span>`);
 const note=task.kind==='restore'?nativeRestoreNote():progress.scope==='local'?t("这里只统计 NAS 本地处理，不代表手机数据传输。"):progress.scope==='check'?t(task.state==='succeeded'?"备份校验已完成，未向手机写入数据。":p.terminal?"备份校验未完成，未向手机写入数据。":"正在检查 NAS 上的备份，不会向手机写入数据。"):'';
 return `<section class="tk-task-progress tk-native-progress ${tone}${compact?' compact':''}" data-native-progress="${esc(task.id)}" data-progress-scope="${esc(progress.scope||'unknown')}" data-progress-state="${esc(task.state)}"><div class="tk-task-progress-heading"><strong>${esc(title)}</strong><span>${measured?`${Math.round(p.percent)}%`:''}</span></div><div class="tk-task-progress-track${measured?'':' unmeasured'}${indeterminate?' indeterminate':''}" role="progressbar" aria-label="${esc(title)}" aria-valuemin="0" aria-valuemax="100"${measured?` aria-valuenow="${p.percent}"`:''} aria-valuetext="${esc(measured?`${status} · ${Math.round(p.percent)}%`:status)}"><span style="width:${measured?p.percent:indeterminate?24:0}%"></span></div>${status&&status!==title?`<div class="tk-workflow-current"><strong>${esc(status)}</strong></div>`:''}${facts.length?`<div class="tk-task-metrics">${facts.join('')}</div>`:''}${estimate.note&&(!compact||!estimate.label&&task.durationReference?.seconds>0)?`<p data-native-estimate-note>${esc(estimate.note)}</p>`:''}${!compact&&note?`<p>${esc(note)}</p>`:''}</section>`;
}
export function renderTaskProgress(task,{compact=false,now=Date.now(),sealing=null}={}){
 if(task.sealing&&sealing)return renderSealingProgress(task,sealing,compact);
 if(task.native)return renderNativeTaskProgress(task,compact,now);
 if(task.kind==='migration-export')return renderMigrationExportProgress(task,compact);
 if(inventoryTask(task)||task.kind==='verifybackup')return renderInventoryProgress(task,taskPresentation(task),compact);
 const p=workflowProgress(task),phoneAttention=deviceAttention(task);
 const preparing=p.phase==='snapshot_preparing'&&!p.terminal;
 const workspace=preparing?recoveredWorkspaceStatus(task):'';
 // The phone prompt stays visible above the workflow while the NAS prepares files.
 const attention=preparing&&task.kind==='backup'&&phoneAttention?.kind!=='rejected'?null:phoneAttention;
 const tone=p.failed?'failed':task.state==='succeeded'?'success':attention?'waiting':'running';
 const {cleanupFailed}=p;
 const compactRestore=compact&&task.kind==='restore';
 const restorePhase=cleanupFailed?'restore_cleanup':p.phase;
 const phaseName=attention?.label||workspace||(task.kind==='restore'
  ?compactRestore&&restorePhase==='restoring'?t("传输还原数据"):phaseLabel(task,restorePhase)
  :task.kind==='inspect'?phaseLabel(task,p.phase):names[p.phase])||t("设备执行");
 const succeeded=task.state==='succeeded'&&!cleanupFailed,measured=p.completed!==null&&p.total>0,determinate=succeeded||measured;
 const count=measured?t("{0} / {1} 阶段已完成", p.completed, p.total):succeeded?t("任务已完成"):t("等待完整流程记录");
 const width=succeeded?100:measured?p.completed/p.total*100:0;
 const maximum=p.total||1,current=succeeded?maximum:p.completed;
 const devicePhase=['transferring','restoring'].includes(p.phase);
 const showPercent=p.percent!==null&&p.phase!=='complete'&&(!devicePhase||task.progressScope==='operation');
 const percent=showPercent?`${devicePhase?t("手机数据整体"):t("当前阶段")} ${Math.round(p.percent)}%`:'';
 const stoppedRestore=compactRestore&&p.failed;
 const pct=stoppedRestore?t("任务已停止"):attention?attention.kind==='passcode'?t("需要你在手机上操作"):attention.kind==='verifying'?t("尚未确认授权通过"):attention.kind==='rejected'?t("等待任务结束"):t("出现提示后请及时确认"):task.awaitingStart?t("等待你点击开始"):percent||(succeeded?t("任务完成 100%"):p.terminal?t("任务已停止"):devicePhase?t("手机整体百分比暂不可得"):t("正在执行"));
 const observed=percent&&(attention||stoppedRestore)?` · ${percent}`:'';
 const note=cleanupFailed?t("手机已报告还原成功，NAS 清理未完成。"):succeeded?t("所有必要步骤已通过，任务已完成。"):p.terminal?t("任务未完成，保留实际停止阶段。"):devicePhase?(task.kind==='restore'?t("显示手机数据处理的整体进度；之后仍需等待手机应用数据和最终完成确认。"):t("显示手机数据备份的整体进度；之后仍需校验结果并保存历史版本。")):t("进度条表示整个任务已完成的流程阶段，下方显示当前阶段的真实进度。");
 const measuredBytes=Number.isSafeInteger(task.doneBytes)&&Number.isSafeInteger(task.totalBytes)&&task.doneBytes>=0&&task.totalBytes>0&&task.doneBytes<=task.totalBytes;
 const measuredFiles=Number.isSafeInteger(task.doneFiles)&&Number.isSafeInteger(task.totalFiles)&&task.doneFiles>=0&&task.totalFiles>0&&task.doneFiles<=task.totalFiles;
 const copyMetrics=compact&&(task.kind==='baseprepare'||p.phase==='base_indexing')?[measuredBytes?`${bytes(task.doneBytes)} / ${bytes(task.totalBytes)}`:'',measuredFiles?t("{0} / {1} 个文件", task.doneFiles.toLocaleString(getLocale()), task.totalFiles.toLocaleString(getLocale())):''].filter(Boolean).join(' · '):'';
 const maintenance=task.kind==='maintenance';
 const fileLabel=maintenance?"已清理 {0} 条文件引用":workspace&&task.message==='正在检查旧增量工作区'?"已检查 {0} 个文件":"已准备 {0} 个文件";
 const files=(preparing||maintenance)&&task.message!=='已复用旧增量工作区'&&Number.isSafeInteger(task.doneFiles)&&task.doneFiles>=0
  ?t(fileLabel,task.doneFiles.toLocaleString(getLocale())):'';
 const maintenanceStep=(maintenance||task.kind==='old-work-cleanup')&&p.phase==='maintaining'&&!p.terminal?serverMessage(task.message):'';
 const detail=preparing&&!workspace&&!task.deviceAction?t("如手机弹出确认提示，请在手机上完成。"):(compact?'':maintenance&&files?t("共享文件仍供保留版本使用，清理条数不等于释放的空间。"):note);
 const status=cleanupFailed?t("清理失败"):task.kind==='backup'&&task.deviceAction==='verifying'&&p.phase==='connecting'&&!p.terminal?t("等待手机响应"):pct+observed;
 const restoreDetails=task.kind==='restore'?restorePhaseDetails(task,p.phase,now):[];
 const restoreMessage=task.kind==='restore'&&(!p.terminal||compactRestore&&p.failed)&&!attention&&(!restoreDetails.length||p.phase==='restore_cleanup')?serverMessage(task.message):'';
 const restoreMetrics=compactRestore?restoreDetails.slice(0,1):restoreDetails;
 const progressDetails=[maintenanceStep,copyMetrics||files,...restoreMetrics,restoreMessage,detail].filter(Boolean);
 const phaseProgress=`<div class="tk-workflow-current"><strong>${esc(phaseName)}</strong><span>${esc(status)}</span></div>${progressDetails.map(text=>`<p>${esc(text)}</p>`).join('')}`;
 return `<section class="tk-task-progress tk-workflow ${tone}${compact?' compact':''}"><div class="tk-task-progress-heading"><strong>${ht("总体流程")}</strong><span>${esc(count)}</span></div><div class="tk-task-progress-track${determinate?'':' unmeasured'}" role="progressbar" aria-label="${ht("总体流程进度")}" aria-valuemin="0" aria-valuemax="${maximum}" ${determinate?`aria-valuenow="${current}"`:''} aria-valuetext="${esc(count)}"><span style="width:${width}%"></span></div>${phaseProgress}</section>`;
}

export function renderNextIncrementalProgress(progress){
 const title=t("正在为下次备份准备增量数据");
 const done=progress?.doneFiles??0,total=progress?.totalFiles;
 const measured=Number.isSafeInteger(done)&&Number.isSafeInteger(total)&&total>0&&done>=0&&done<=total;
 const percent=measured?Math.floor(done*100/total):0;
 const count=measured?t("已准备 {0} / {1} 个文件",done.toLocaleString(getLocale()),total.toLocaleString(getLocale())):'';
 return `<div class="tk-next-incremental-title">${esc(title)}</div><div class="tk-next-incremental-track" role="progressbar" aria-label="${esc(title)}"${measured?` aria-valuenow="${percent}"`:''}><span style="width:${percent}%"></span></div>${measured?`<div class="tk-next-incremental-count"><span>${esc(count)}</span><span>${percent}%</span></div>`:''}`;
}
export function requiresEncryptedBackup(task){
 if(task?.kind!=='backup'||!['failed','paused'].includes(task.state))return false;
 const failure=task.failure;
 if(failure?.code==='backup_encryption_required')return true;
 if(task.preparation&&!task.deviceStarted)return false;
 const signals=Array.isArray(failure?.diagnosticSignals)?failure.diagnosticSignals:[];
 return failure?.engineCode===207&&['device_authentication','device_rejected'].includes(failure.code)&&signals.includes('mentions_no_backup_password')&&signals.includes('mentions_device_management_requirement');
}

function backupAuthorizationFailure(task,requiresEncryption){
 if(task.failure?.code==='sandbox_unavailable'&&!task.failure.process)return {...task.failure,message:t("旧任务记录了沙箱或进程退出错误"),guidance:t("旧记录未保存退出信号和具体检查步骤，无法仅凭此提示判断内核不支持、组件损坏或权限异常。请保留记录并使用新版诊断复测。")};
 if(requiresEncryption)return {
  ...task.failure,
  code:'backup_encryption_required',
  message:task.failure.code==='backup_encryption_required'&&task.failure.message||t("此设备要求加密备份，请先设置备份密码"),
  guidance:t("请通过 USB 将这台手机连接到 NAS，在备份加密设置中确认状态。若尚未开启，请设置备份密码，再重新发起备份。已配对的设备之后可用 Wi-Fi 备份。请妥善保管备份密码，查看或还原加密备份时需要使用。")
 };
	if(task.kind==='backup'&&['failed','paused'].includes(task.state)&&!(task.preparation&&!task.deviceStarted)&&task.failure?.engineCode===207&&['device_authentication','device_rejected','waiting_device','task_paused'].includes(task.failure.code))return {...task.failure,code:'backup_password_rejected',message:t("手机未通过备份密码或加密状态校验"),guidance:t("设备错误码 207 不能单独证明锁屏密码输入错误。请核对苹果备份加密状态、原备份加密密码及设备管理要求；旧记录未保留细分原因。")};
 if(task.kind!=='backup'||!['failed','paused'].includes(task.state)||task.preparation&&!task.deviceStarted||!['device_locked','waiting_device'].includes(task.failure?.code))return task.failure;
 const connection=task.transport==='network'?t("请保持手机与 NAS 在同一局域网，并保持 Wi-Fi 连接。"):task.transport==='usb'?t("请保持 USB 连接。"):t("请保持设备连接。");
 return {...task.failure,message:t("手机锁定或备份授权未完成，任务已停止（可能已超时）"),guidance:task.native
  ? t("请先解锁手机，再重新点击“备份”，并及时处理手机上的密码或授权提示。原提示已消失时，需要重新发起备份以请求授权。{0}", connection)
  : t("请先解锁手机，再重新点击“备份”，并及时在手机上按提示输入锁屏密码；原密码提示已消失时，需要重新发起备份以请求授权。{0}若已有成功备份，其数据不受影响。", connection)};
}

function taskRetryGuidance(task, failure){
 if(failure?.code==='find_my_enabled')return t("请在目标手机“设置 → 你的姓名 → 查找 → 查找我的 iPhone”中自行关闭，并在手机上完成 Apple 账户验证；如有失窃设备保护或安全延迟，请按系统流程处理。应用不能代为关闭。完成后重新预检并明确确认，不会自动重试写入；先检查手机当前状态。");
 if(failure?.guidance)return serverMessage(failure.guidance);
 switch(task.kind){
  case 'restore':
   if(task.devicePhaseCompletedAt)return t("手机已报告还原成功，NAS 清理未完成。");
   if(!task.phase&&!task.stages?.length&&!failure)return t("旧记录没有保存底层错误码，也未区分设备服务、协议或写入阶段，无法追溯具体原因。先检查手机状态，再重新预检并明确确认；不会自动重试还原。");
   return !task.deviceStarted&&['preflight','extracting','checking','ready'].includes(task.phase)?t("还原尚未进入手机阶段。请核对条件后重新预检。"):t("手机还原结果未确认。请先检查手机状态，再重新预检。");
  case 'backup': return t("请检查设备连接、目录权限和剩余空间，再重新发起备份。");
  case 'export': return t("请检查备份目录权限和 NAS 临时空间，再重新导出。");
  case 'maintenance': return t("请检查备份目录和磁盘状态，再重试空间维护。");
  case 'verifybackup': return t("请检查备份目录和磁盘状态后重试完整校验。");
  default: return t("请查看失败原因和任务详情，再重试此操作。");
 }
}
// These are bounded diagnostic fields, not raw stderr, paths or command lines.
// Fixed protocol enums intentionally remain unchanged across interface languages.
export function renderProcessDiagnostic(process){
 if(!process||typeof process!=='object')return '';
 const components={device:t("设备备份引擎"),restic:t("备份归档引擎"),rsd:t("设备连接引擎"),tool:t("受限执行组件")};
 const outcomes={sandbox_init:t("沙箱初始化失败"),process_start:t("进程启动失败"),process_signal:t("进程被信号终止"),process_exit:t("进程异常退出"),process_wait:t("进程等待失败"),cancelled:t("任务已取消")};
 if(!Object.hasOwn(components,process.component)||!Object.hasOwn(outcomes,process.outcome))return '';
 const rows=[[t("执行组件"),components[process.component]],[t("退出分类"),outcomes[process.outcome]]];
 if(typeof process.step==='string'&&/^[a-z][a-z0-9_]{0,63}$/.test(process.step))rows.push([t("失败步骤"),process.step]);
 if(['launcher','landlock','namespace','seccomp'].includes(process.backend))rows.push([t("隔离后端"),process.backend]);
 if(Number.isInteger(process.errno)&&process.errno>0&&process.errno<=4095)rows.push([t("系统错误码（errno）"),process.errno]);
 if(typeof process.signal==='string'&&/^SIG[A-Z0-9]{1,12}$/.test(process.signal))rows.push([t("终止信号"),process.signal+(Number.isInteger(process.signalNumber)&&process.signalNumber>0&&process.signalNumber<=64?` (${process.signalNumber})`:'')]);
 if(Number.isInteger(process.pid)&&process.pid>0&&process.pid<=2147483647)rows.push([t("进程 ID"),process.pid]);
 if(Number.isInteger(process.wrapperExitCode)&&process.wrapperExitCode>=-1&&process.wrapperExitCode<=255)rows.push([t("外层执行组件退出码"),process.wrapperExitCode]);
 if(process.coreDump===true)rows.push([t("系统崩溃标记"),t("已报告（不代表已保存转储文件）")]);
 const note=process.outcome==='process_signal'?`<p class="tk-task-guidance">${esc(t("终止信号不等于内存不足。请结合故障时间的系统日志判断原因。"))}</p>`:'';
 return `<div class="tk-process-diagnostic"><strong>${ht("进程诊断")}</strong><dl class="tk-task-metadata">${rows.map(([label,value])=>`<div><dt>${esc(label)}</dt><dd>${esc(String(value))}</dd></div>`).join('')}</dl>${note}</div>`;
}
// Diagnostic payloads are data, including locally imported historic records.
// Show only fixed codes and bounded numbers, never arbitrary error text/paths.
export function renderCheckDiagnostic(check){
 if(!check||typeof check!=='object'||Array.isArray(check))return '';
 const sources={task_monitor:t("运行中复查"),postprocessing:t("备份后续处理"),phase_boundary:t("阶段开始前检查"),task_boundary:t("阶段开始前检查"),admission:t("任务开始前检查")};
 const kinds={denied:t("明确拒绝授权"),timeout:t("检查超时"),cancelled:t("检查已取消"),unavailable:t("授权服务暂时不可用"),protocol:t("授权服务返回异常"),state_changed:t("任务条件已变化")};
 if(typeof check.source!=='string'||typeof check.kind!=='string'||!Object.hasOwn(sources,check.source)||!Object.hasOwn(kinds,check.kind))return '';
 const knownChecks=new Set(['task_checks','task_delegation','directory_authorization','device_owner_transport','device_owner','saved_backup','target_directory','source_directory','backup_settings','schedule','working_base_setting','source_backup']);
 const methods=new Set(['authorized_root_membership','directory_acl','resolve']);
 const types=new Set(['context.deadlineExceededError','*errors.errorString','*url.Error','*net.OpError','*net.DNSError','*net.timeoutError','*poll.DeadlineExceededError','*fs.PathError','*os.SyscallError','syscall.Errno','*json.SyntaxError','*json.UnmarshalTypeError','*fmt.wrapError','*fmt.wrapErrors','*platform.CheckError','*app.taskCheckError']);
 const causes=new Set(['context canceled','context deadline exceeded']);
 const ms=value=>Number.isSafeInteger(value)&&value>=0&&value<=86400000;
 const rows=[[t("检查来源"),sources[check.source]],[t("检查分类"),kinds[check.kind]]];
 if(typeof check.check==='string'&&(knownChecks.has(check.check)||/^check_\d{1,3}$/.test(check.check)))rows.push([t("具体检查项"),check.check]);
 if(ms(check.elapsedMs))rows.push([t("检查耗时"),t("{0} 毫秒",check.elapsedMs)]);
 if(ms(check.budgetMs)&&check.budgetMs>0)rows.push([t("检查预算"),t("{0} 毫秒",check.budgetMs)]);
 if(types.has(check.errorType))rows.push([t("原始错误类型"),check.errorType]);
 if(causes.has(check.cause))rows.push([t("原始错误"),check.cause]);
 const platform=check.platform;
 if(platform&&typeof platform==='object'&&!Array.isArray(platform)){
  if(methods.has(platform.method))rows.push([t("平台检查接口"),platform.method]);
  if(typeof platform.kind==='string'&&Object.hasOwn(kinds,platform.kind))rows.push([t("平台错误分类"),kinds[platform.kind]]);
  if(ms(platform.elapsedMs))rows.push([t("平台请求耗时"),t("{0} 毫秒",platform.elapsedMs)]);
  if(ms(platform.budgetMs)&&platform.budgetMs>0)rows.push([t("平台请求预算"),t("{0} 毫秒",platform.budgetMs)]);
  if(ms(platform.remainingMs))rows.push([t("请求开始时剩余预算"),t("{0} 毫秒",platform.remainingMs)]);
  if(types.has(platform.errorType))rows.push([t("平台原始错误类型"),platform.errorType]);
  if(causes.has(platform.cause))rows.push([t("平台原始错误"),platform.cause]);
  const chain=Array.isArray(platform.causeTypes)?platform.causeTypes.slice(0,6).filter(value=>types.has(value)):[];
  if(chain.length)rows.push([t("错误类型链"),chain.join(' → ')]);
  if(Number.isInteger(platform.httpStatus)&&platform.httpStatus>=100&&platform.httpStatus<=599)rows.push(['HTTP',platform.httpStatus]);
  if(Number.isInteger(platform.platformCode)&&Math.abs(platform.platformCode)<=2147483647)rows.push([t("平台错误码"),platform.platformCode]);
  if(Number.isInteger(platform.errno)&&platform.errno>0&&platform.errno<=4095)rows.push([t("系统错误码（errno）"),platform.errno]);
 }
 if(Number.isInteger(check.attempts)&&check.attempts>0&&check.attempts<=100)rows.push([t("连续检查失败次数"),check.attempts]);
 const status=check.recovered===true?t("检查已恢复"):t("已记录检查异常");
 const note=['timeout','unavailable','protocol'].includes(check.kind)?`<p class="tk-task-guidance">${ht("检查超时或服务异常不等于目录权限已被撤销。")}</p>`:'';
 return `<details class="tk-task-logs tk-check-diagnostic" data-task-section="authorization"><summary>${ht("授权与状态检查诊断")} · ${esc(status)}</summary><dl class="tk-task-metadata">${rows.map(([label,value])=>`<div><dt>${esc(label)}</dt><dd>${esc(String(value))}</dd></div>`).join('')}</dl>${note}</details>`;
}
function renderTaskLog(task,section='log',open=section==='log'){
 const logs=task.logs||[];
 const rows=logs.map(entry=>{
  const repeated=Number.isSafeInteger(entry.repeat)&&entry.repeat>1;
  const time=taskTime(entry.at)+(repeated?` → ${taskTime(entry.lastAt)}`:'');
  const message=(serverMessage(entry.message)||'')+(repeated?` · ${t(entry.transferCycle===true?"合并 {0} 条传输状态":"合并 {0} 条相同记录",entry.repeat)}`:'');
  return `<li><time>${esc(time)}</time><span>${esc(message)}</span></li>`;
 }).join('');
 return `<details class="tk-task-logs" data-task-section="${esc(section)}"${open?' open':''}><summary>${ht("详细日志 · {0} 条",logs.length)}</summary>${task.logsTruncated===true?`<p role="status">${ht("部分旧日志已超出保留范围，这里显示仍可读取的记录。")}</p>`:''}<ol class="tk-task-log" aria-label="${ht("任务日志")}">${rows||`<li>${ht("暂无日志")}</li>`}</ol></details>`;
}

function renderBackupFinishing(task,maintenance,now){
 if(task.kind!=='backup'||task.state!=='succeeded')return '';
 const progress=task.copyProgress,stages=[...(progress?.history||[]),progress?.stage].filter(stage=>stage?.phase);
 if(!maintenance&&!stages.some(stage=>['backup_recovery','backup_overview'].includes(stage.phase)))return '';
 const rows=stages.filter(stage=>stage.phase!=='next_incremental').map((stage,index)=>{
  const running=task.postProcessing&&!stage.finishedAt;
  const css=stage.outcome==='failed'?'failed':running?'current':stage.finishedAt?'done':'pending';
  const duration=elapsed({state:'running',createdAt:stage.startedAt,finishedAt:stage.finishedAt},now);
  return `<li class="${css}"><span class="tk-stage-dot">${index+1}</span><div><strong>${esc(phaseLabel(task,stage.phase))}</strong><small>${esc(taskTime(stage.startedAt))} · ${esc(duration)}</small></div>${running?`<span>${ht("正在执行")}</span>`:''}</li>`;
 }).join('');
 let maintenanceResult='';
 if(maintenance){
  const failure=maintenance.failure;
  const status=taskStateLabel(maintenance,stateLabel);
  maintenanceResult=`<h4 class="tk-task-process-title">${esc(taskKindLabel(maintenance))} · ${esc(status)}</h4>${renderTaskProgress(maintenance)}`;
  if(!active(maintenance)&&maintenance.state!=='succeeded'){
   const reason=serverMessage(failure?.message||maintenance.message);
   const code=failure?.code?`<p>${ht("诊断：{0}",esc(failure.code))}</p>`:'';
   maintenanceResult+=`<section class="tk-task-failure"><p>${esc(reason)}</p>${code}</section>`;
  }
  maintenanceResult+=renderCheckDiagnostic(failure?.check||maintenance.checkDiagnostic)+renderTaskLog(maintenance,'maintenance-log');
 }
 return `<section><h3 class="tk-task-process-title">${ht("备份已保存 · NAS 收尾")}</h3>${rows?`<ol class="tk-task-stages">${rows}</ol>`:''}${maintenanceResult}</section>`;
}

export function renderTaskDetails(task,{deviceName='',sourceName='',sourceTime='',download=null,now=Date.now(),showDevicePrompt=true,currentDevice=null,readOnly=false,actions=true,maintenance=null}={}){
 if(task.native){const message=nativeTaskMessage(task);task={...task,message,failure:task.failure?{...task.failure,message}:null};}
 const encryptionConnection=task.kind==='encryption'&&active(task)
  ?currentDevice&&(!currentDevice.connected||currentDevice.connection!=='usb')
   ?t("USB 已断开。请重新连接设备，并确认当前加密状态。")
   :t("请保持 USB 连接，并按设备提示操作，直到应用确认结果。")
  :'';
 const connectionNotice=backupConnectionNoticeHTML(task,currentDevice,!!deviceAttention(task))+(encryptionConnection?`<p class="tk-warning" role="status">${esc(encryptionConnection)}</p>`:'');
 const finishing=renderBackupFinishing(task,maintenance,now);
 if(!finishing&&(task.kind!=='backup'||task.storageFormat!=='directory-v1'))task=copyPreparationTask(task)||task;
 if(task.failure?.code==='sandbox_unavailable'&&!task.failure.process)task={...task,message:t("旧任务记录了沙箱或进程退出错误")};
 const p=taskPresentation(task),tone=p.failed?'failed':task.state==='succeeded'?'success':task.state==='waiting'?'waiting':'running';
 const exporting=['export','inspect','appscan','otherinspect','baseprepare','importbackup','migration-export'].includes(task.kind);
 const local=exporting||task.kind==='maintenance'||task.kind==='verifybackup'||task.nativeProgress?.scope==='local';
 const sourceDevice=task.sourceName||sourceName||(task.kind==='migration-export'?task.deviceName||deviceName:'')||t("来源历史版本");
 const metadata=[[exporting?t("来源设备"):t("目标设备"),exporting?sourceDevice:(task.deviceName||deviceName||t("当前授权设备"))],[local?t("处理位置"):task.kind==='backup'?t("本次任务连接方式"):t("连接方式"),local?t("NAS 本地"):task.transport==='network'?'Wi-Fi':task.transport==='usb'?'USB':t("旧记录未保存")],[t("开始时间"),taskTime(task.createdAt)]],spent=elapsed(task,now);
 const summary=`<p class="tk-task-summary">${[metadata[0][1],metadata[1][1],spent].map(text=>`<span>${esc(text)}</span>`).join('')}</p>`;
 if(!exporting&&(task.sourceName||sourceName))metadata.push([t("备份来源"),task.sourceName||sourceName]);
 if(task.sourceTime||sourceTime)metadata.push([t("来源时间"),taskTime(task.sourceTime||sourceTime)]);
 if(p.terminal)metadata.push([t("结束时间"),taskTime(task.finishedAt||task.updatedAt)]);
 metadata.push([t("已用时间"),spent]);
 const startup=startupProcess(task);
 const rows=p.plan.map((phase,index)=>{
  const s=task.native?p.stages[index]:p.stages.filter(s=>s.phase===phase).at(-1),current=phase===p.phase&&(!task.native||index===p.plan.lastIndexOf(phase));
  const done=phase==='complete'?task.state==='succeeded':stageSucceeded(task,s);
  const cls=['failed','cancelled'].includes(s?.outcome)||backupFailureOrigin(task)?.phase===phase||current&&p.failed&&!done?'failed':done?'done':current?'current':'pending';
  let note=s?`${taskTime(s.startedAt)}${s.finishedAt?` → ${taskTime(s.finishedAt)}`:''}`:phase==='complete'&&task.state==='succeeded'?taskTime(task.finishedAt||task.updatedAt):t("尚未记录");
  if(s&&task.kind==='restore'&&!(task.native&&['complete','finished'].includes(phase))){
   const duration=elapsed({state:'running',createdAt:s.startedAt,finishedAt:s.finishedAt||(!active(task)?task.finishedAt||task.updatedAt:null)},now);
   note+=` · ${duration}`;
  }
  const detail=phase==='connecting'&&startup.length?`<div aria-label="${ht("设备启动细分过程")}">${startup.map(step=>`<small>${esc(t(step.name))} · ${esc(taskTime(step.startedAt))}${step.finishedAt?` → ${esc(taskTime(step.finishedAt))}`:''}</small>`).join('')}</div>`:'';
  const restoreDetails=current?[]:restorePhaseDetails(task,phase,now);
  const status=s?.outcome==='cancelled'?`<span>${ht("任务已取消")}</span>`:s?.outcome==='failed'&&phase==='restore_cleanup'?`<span>${ht("清理失败")}</span>`:s&&['phase','operation'].includes(s.progressScope)&&Number.isFinite(s.progress)?`<span class="tk-stage-percent">${Math.round(s.progress)}%</span>`:'';
  // 原生还原的当前提示已在上方的进度或结果区显示，执行过程里只列阶段和时间。
  const label=phaseLabel(task,phase),message=task.native&&task.kind==='restore'?'':serverMessage(current?task.message:task.native?s?.message:'');
  return `<li class="${cls}"><span class="tk-stage-dot">${done?'✓':index+1}</span><div><strong>${esc(label)}</strong><small>${esc(note)}</small>${detail}${restoreDetails.map(text=>`<p>${esc(text)}</p>`).join('')}${message&&message!==label?`<p>${esc(message)}</p>`:''}</div>${status}</li>`;
 }).join('');
 let metrics='';
 if(!inventoryTask(task)&&!['verifybackup','maintenance','restore','migration-export'].includes(task.kind)){
 if(Number.isFinite(task.doneBytes))metrics+=`<span>${ht("已处理 {0}{1}", esc(bytes(task.doneBytes)), Number.isFinite(task.totalBytes)&&task.totalBytes>0?` / ${esc(bytes(task.totalBytes))}`:'')}</span>`;if(Number.isFinite(task.doneFiles))metrics+=`<span>${ht("{0}{1} 个文件", task.doneFiles.toLocaleString(getLocale()), Number.isFinite(task.totalFiles)&&task.totalFiles>0?` / ${task.totalFiles.toLocaleString(getLocale())}`:'')}</span>`;
 }
 const requiresEncryption=requiresEncryptedBackup(task);
 const failure=backupAuthorizationFailure(task,requiresEncryption);
 const sealingReason=task.sealing&&currentDevice&&currentDevice.id===task.deviceId?sealingLead(currentDevice.sealing):'';
 const reason=sealingReason||failure?.message||task.message||t("任务未完成");
 const encryptionAction=!readOnly&&requiresEncryption&&task.id&&task.deviceId
  ?`<div class="tk-task-bottom-actions"><button type="button" class="tk-button primary" data-encryption-task="${esc(task.id)}" data-encryption-device="${esc(task.deviceId)}">${ht("设置备份密码")}</button></div>`:'';
 const origin=backupFailureOrigin(task)&&(backupIsLocalCleanup(task)||!active(task))?`<p class="tk-task-guidance">${esc(t("实际失败位置：{0}；后续检查属于本地收尾。",phaseLabel(task,task.failureOrigin.phase)))}</p>`:'';
 const storageRisk=p.failed&&task.native&&task.kind==='backup'&&task.storageMode!=='history'?t("本次备份未完成。若直接更新了当前目录，该目录可能暂时无法还原；请重新备份并校验，不能仅凭过去的成功记录判断当前目录完整。"):'';
 const next=p.failed&&!sealingReason?[(task.canResumeBackup?t("手机数据已保留。可以在 NAS 上继续保存，手机可离线。"):taskRetryGuidance(task,failure)),storageRisk].filter(Boolean).join(' '):'';
 const fault=p.failed?`<section class="tk-task-failure"><strong>${task.state==='cancelled'?t("任务已取消"):task.state==='paused'?t("任务已暂停"):t("任务未完成")}</strong><p role="status">${esc(serverMessage(reason))}</p>${sealingReason?'':`<p class="tk-task-guidance">${esc(next)}</p>`}${failure?`<div class="tk-error-codes"><span>${ht("诊断：{0}", esc(failure.code))}</span>${Number.isInteger(failure.exitCode)?`<span>${ht("进程退出码：{0}", failure.exitCode)}</span>`:''}${Number.isInteger(failure.engineCode)?`<span>${ht("设备错误码：{0}", failure.engineCode)}</span>`:''}</div>${renderProcessDiagnostic(failure.process)}${failure.validationStep?`<p>${ht("本地校验失败步骤：{0}",esc(failure.validationStep))}</p>`:''}`:''}${encryptionAction}</section>`:'';
 let progress=finishing;
 if(!progress){
  if(task.native&&task.kind==='restore'&&p.terminal){
   // 失败时同一句提示已在上方的失败说明里，结果区不再重复。
   progress=`<div class="tk-task-result">${task.message&&!(p.failed&&reason===task.message)?`<p>${esc(serverMessage(task.message))}</p>`:''}<p>${esc(nativeRestoreNote())}</p></div>`;
  }else if(task.native&&task.kind==='backup'&&p.terminal){
   const transferMetrics=nativeTransferMetrics(task),localMetrics=nativeLocalMetrics(task);
   progress=(transferMetrics.length?`<div class="tk-task-metrics" data-native-transfer-summary>${transferMetrics.map(text=>`<span>${esc(text)}</span>`).join('')}</div>`:'')+(localMetrics.length?`<div class="tk-task-metrics">${localMetrics.map(text=>`<span>${esc(text)}</span>`).join('')}</div><p class="tk-task-result">${ht("这里只统计 NAS 本地处理，不代表手机数据传输。")}</p>`:'');
  }else progress=renderTaskProgress(task,{now,sealing:currentDevice&&currentDevice.id===task.deviceId?currentDevice.sealing:null});
 }
 // 原生任务只有一行“当前阶段”时，执行过程与上方状态重复，不再单列；还原没有独立的日志来源，无日志时不显示空日志区。
 const process=task.native&&p.plan.length<2?'':`<details class="tk-task-logs tk-task-process" data-task-section="process"><summary>${ht("执行过程")}</summary><ol class="tk-task-stages">${rows}</ol></details>`;
 return `<div class="tk-task-overview ${tone}"><div><span>${ht("{0}任务", esc(taskKindLabel(task)))}</span><strong>${esc(taskStateLabel(task,stateLabel))}</strong></div></div>${summary}
 ${fault}${origin}${showDevicePrompt?deviceAttentionHTML(task):''}${connectionNotice}${task.warning?`<p class="tk-warning" role="status">${esc(serverMessage(task.warning))}</p>`:''}
 ${progress}${nextIncrementalPreparation(task)?`<div class="tk-next-incremental">${renderNextIncrementalProgress(task.copyProgress)}</div>`:''}${metrics?`<div class="tk-task-metrics">${metrics}</div>`:''}
 ${renderCheckDiagnostic(task.failure?.check||task.checkDiagnostic)}${renderWirelessDiagnostics(task)}${task.native&&task.kind==='restore'&&!task.logs?.length?'':renderTaskLog(task)}${process}
 <details class="tk-task-logs tk-task-info" data-task-section="metadata"><summary>${ht("任务信息")}</summary><dl class="tk-task-metadata">${metadata.map(([k,v])=>`<div><dt>${esc(k)}</dt><dd>${esc(v)}</dd></div>`).join('')}</dl></details>
 ${actions?`<div class="tk-task-bottom-actions">${renderTaskActions(maintenance&&active(maintenance)?maintenance:task,{download,readOnly})}</div>`:''}`;
}

export function renderTaskActions(task,{download=null,readOnly=false}={}){
 const oldWork=!readOnly&&task.kind==='backup'&&task.state==='succeeded'&&!task.postProcessing&&task.recoveredWork?.length
  ?`<button type="button" class="tk-button" data-review-old-work="${esc(task.id)}">${ht("清理旧工作区")}</button>`:'';
 task=copyPreparationTask(task)||task;const p=taskPresentation(task);
 if(!readOnly&&p.failed&&task.kind==='backup'&&task.canResumeBackup===true){
  return `<button type="button" class="tk-button danger" data-discard-staged-backup="${esc(task.id)}">${ht("放弃本次备份")}</button><button type="button" class="tk-button primary" data-resume-backup="${esc(task.id)}">${ht("继续保存备份")}</button>`;
 }
 return `${oldWork}${!readOnly&&download?`<a class="tk-button primary" href="${esc(download)}" download>${ht("下载备份 ZIP")}</a>`:''}${!readOnly&&canCancelTask(task)&&(!task.copyOnly||task.nextPreparation==='preparing')?`<button type="button" class="tk-button danger" data-cancel="${esc(task.id)}">${ht("取消{0}", esc(taskKindLabel(task)))}</button>`:''}${!readOnly&&p.failed&&task.kind==='restore'&&task.backupId&&!task.devicePhaseCompletedAt?`<button type="button" class="tk-button" data-restore="${esc(task.backupId)}">${ht("重新检查还原条件")}</button>`:''}`;
}

export function renderOldWorkspaceReview(task){
 return (task.recoveredWork||[]).map(item=>{
  const reason={
   unshared_files:"旧工作区中的部分文件已与历史备份分开存放。",
   file_identity_changed:"旧工作区的文件身份或写入保护已变化。",
   workspace_incomplete:"旧工作区缺少签名清单中的文件。",
   copied_baseline:"本次备份从历史版本复制了增量基线，旧工作区未使用。",
   move_failed:"旧工作区通过了检查，但无法移入本次备份的工作区。"
  }[item.reason];
  return `<section class="tk-old-work-review"><dl class="tk-task-metadata"><div><dt>${ht("完整路径")}</dt><dd>${esc(item.path)}</dd></div><div><dt>${ht("未复用原因")}</dt><dd>${esc(reason?t(reason):'')}</dd></div></dl><button type="button" class="tk-button danger" data-cleanup-old-work="${esc(item.id)}" data-cleanup-backup-task="${esc(task.id)}">${ht("确认删除此目录")}</button></section>`;
 }).join('');
}
