import { t } from './i18n.js?v=1.3.0-20261224-native-1';
import {bytes as formatBytes,date as formatDate,active} from './ui.js?v=1.3.0-20261224-native-1';

// These values describe one saved NAS backup, never the live phone or the
// source/size of an unrelated operation targeting this physical device.
export function savedBackupSummary(backup,{latest=false,count=0,task=null}={}){
 return {
  timeLabel:t("NAS 最近成功备份"),time:backup?formatDate(backup.createdAt):t("尚无备份"),
  sizeLabel:t("该备份完整大小"),size:backup?formatBytes(backup.size):'—',
  extraLabel:latest?t("本次新增存储"):t("已保存备份"),
  extra:latest?(backup?formatBytes(backup.addedBytes):'—'):t("{0} 份", Number.isSafeInteger(count)&&count>=0?count:0),
  note:task?.kind==='restore'
   ?backup?t("以上为这台设备在 NAS 上保存的备份，与手机是否抹除无关。当前还原的来源版本请查看任务详情。"):t("此目标设备尚无 NAS 备份；当前还原的来源版本请查看任务详情。")
   :t("以上统计来自 NAS 上已成功保存的备份，不代表手机当前内容。")
 };
}

export const backupDisplayDeviceId=backup=>backup?.displayDeviceId||backup?.deviceId;
export const backupAvailable=backup=>!!backup&&(!backup.status||backup.status==='available');
export const backupReadable=backup=>backupAvailable(backup)&&backup.locationAvailable!==false;

export function backupDeletionPresentation(backup, items) {
  const group = backupDisplayDeviceId(backup);
  const last = !items.some(item => item.id !== backup.id && backupAvailable(item) && backupDisplayDeviceId(item) === group);
  if (backup.readOnlySource) {
    const pending = backup.status === 'deleting';
    return {
      title: pending ? t("继续删除来源备份？") : t("移除这份备份记录？"),
      confirmation: pending ? t("重试删除") : t("移除记录"),
      detail: t("只移除应用中的记录，来源目录中的备份仍可重新接回。"),
      warning: last ? t("移除后，这台设备在应用中将没有备份记录。") : '',
      success: t("已移除备份记录。"),
      sourceDeletion: {
        pending,
        label: t("同时永久删除来源目录里的这份备份"),
        confirmation: pending ? t("重试删除") : t("永久删除来源备份"),
        detail: t("将永久删除来源目录中的所选版本。其他版本仍共用的文件会保留。")
      }
    };
  }
  return {
    title: t("删除这份备份？"),
    confirmation: t(last ? "永久删除最后一份备份" : "确认删除"),
    detail: t("删除的是 NAS 上选中的这份备份。删除后，这份备份将无法再浏览、导出或还原；不会删除手机内容、其他备份版本或你选择的整个文件夹。实际释放空间不等于这里显示的完整备份大小。"),
    warning: last ? t("这是此设备最后一份备份。删除后，需要重新备份才能在应用中还原。") : '',
    success: t("已删除这份备份。")
  };
}
// Says only what a finished check proved; a backup without evidence gets no label.
export const backupVerificationLabel=backup=>{
 if(backup?.needsFullVerification||backup?.verificationDeferred)return t("尚未完整校验");
 if(backup?.verificationWaived)return t("已跳过完整校验");
 const check=backup?.check;
 if(check?.state==='issues')return t("检查发现问题");
 if(check?.state==='passed')return t(check.manifestComplete?"文件清单已核对":"检查通过");
 return '';
};
export const canMaintainBackups=(device,backups)=>!!device&&(device.maintenancePending===true||backups.some(b=>backupDisplayDeviceId(b)===device.id&&(backupAvailable(b)||b.status==='deleting')));

// The NAS can hold several records of one backup run (the working copy plus saved
// history records). They finish in the same minute and are shown as one version.
const backupMinute=backup=>{const at=Date.parse(backup?.createdAt);return Number.isFinite(at)?Math.floor(at/60000):null;};
const recordRank=b=>(b.current===true?8:0)+(backupAvailable(b)?4:0)+(b.check?.state==='passed'?b.check.manifestComplete?2:1:0);
export function sameBackupRecords(items, backup) {
  const at=backupMinute(backup),device=backupDisplayDeviceId(backup);
  return at===null?[backup]:items.filter(b=>backupDisplayDeviceId(b)===device&&backupMinute(b)===at);
}

export function backupView(items, deviceId, settings) {
  const all=items.filter(b=>backupDisplayDeviceId(b)===deviceId).sort((a,b)=>String(b.createdAt).localeCompare(String(a.createdAt))||String(b.id).localeCompare(String(a.id)));
  const shown=b=>sameBackupRecords(all,b).reduce((best,x)=>recordRank(x)>recordRank(best)?x:best)===b;
  const own=all.filter(b=>b.deviceId===deviceId);
  const latest=(settings?.backupPolicy||own[0]?.backupPolicy||'history')==='latest';
  const usableOwn=own.filter(backupAvailable),usable=all.filter(backupAvailable);
  const explicitSource=own.some(b=>b.native?.source);
  const current=usableOwn.find(b=>b.current===true)||(explicitSource?undefined:usableOwn[0]||usable[0]);
  return {latest,current,visible:all.filter(shown)};
}

export function storageSummary(backup,bytes) {
  if(!backup)return '';
  const added=Number.isSafeInteger(backup.addedBytes)&&backup.addedBytes>=0?bytes(backup.addedBytes):'';
  const stored=Number.isSafeInteger(backup.repositoryBytes)&&backup.repositoryBytes>=0?bytes(backup.repositoryBytes):'';
  if(added&&stored)return t("本次仓库新增 {0} · 仓库文件合计 {1}（含保留历史；不等于本次手机传输量）", added, stored);
  if(added)return t("本次仓库新增 {0}（不等于本次手机传输量）", added);
  return stored?t("仓库文件合计 {0}（含保留历史；不等于本次手机传输量）", stored):'';
}

// A running task wins over newer completed work. Once idle, use completion
// time rather than creation order so a long-running task remains the last one.
const timestamp = value => Number.isFinite(Date.parse(value)) ? Date.parse(value) : 0;
const taskEnd = task => timestamp(task.finishedAt) || timestamp(task.updatedAt) || timestamp(task.createdAt);

export function recentDeviceTask(items,deviceId,isActive) {
	items=items.map(t=>copyPreparationTask(t)||t);
  return items.filter(task=>task.deviceId===deviceId).sort((a,b)=>
    Number(isActive(b))-Number(isActive(a)) ||
    (isActive(a)?timestamp(b.createdAt)-timestamp(a.createdAt):taskEnd(b)-taskEnd(a)) ||
    String(b.id).localeCompare(String(a.id))
  )[0];
}

export function recentBackupFailure(items, deviceId, savedBackup) {
  // A backup that is still being saved into history is reported by its own status card.
  const last = items.filter(task => task.deviceId === deviceId && task.kind === 'backup' && !task.sealing &&
    ['succeeded', 'failed', 'paused', 'interrupted', 'cancelled'].includes(task.state))
    .sort((a, b) => taskEnd(b) - taskEnd(a) || String(b.id).localeCompare(String(a.id)))[0];
  return ['failed', 'paused', 'interrupted'].includes(last?.state) &&
    taskEnd(last) >= timestamp(savedBackup?.createdAt) ? last : null;
}

// Finished/cancelled work remains in task history, never as a stale hero bar.
export function primaryDeviceTask(items,deviceId,isActive) {
 const operation=recentDeviceTask(items.filter(t=>['backup','restore','importbackup'].includes(t.kind)&&isActive(t)),deviceId,isActive);
 return operation||recentDeviceTask(items.map(t=>copyPreparationTask(t)||t).filter(t=>t.kind==='baseprepare'&&isActive(t)),deviceId,isActive);
}

export function backupReadBlocked(backup, task, backups=[]) {
 const source=task?.backupId&&backups.find(b=>b.id===task.backupId);
 if(backup?.locationLabel&&source?.locationLabel&&backup.locationLabel!==source.locationLabel)return false;
 return !!task && !(backup?.continuationReadable === true && task.kind === 'importbackup' &&
  task.backupId === backup.id);
}

export function nextIncrementalPreparation(task) {
 return task?.kind==='backup'&&task.state==='succeeded'&&task.postProcessing&&task.copyProgress?.stage?.phase==='next_incremental';
}

export function linkedBackupMaintenance(backup,tasks){
 if(backup?.kind!=='backup'||backup.state!=='succeeded'||!backup.maintenanceTaskId)return;
 return tasks.find(task=>task.id===backup.maintenanceTaskId&&task.kind==='maintenance'&&task.backupId===backup.backupId);
}

export function recentTaskDetailId(task,tasks){
 if(task?.kind==='maintenance'){
  const backup=tasks.find(backup=>backup.maintenanceTaskId===task.id);
  if(linkedBackupMaintenance(backup,[task]))return backup.id;
 }
 return task?.id||'';
}

// Post-backup preparation has its own progress. The backup remains successful;
// never relabel its completed 100% phone workflow as a running backup.
export function copyPreparationTask(task) {
 if(nextIncrementalPreparation(task))return null;
 if(!['backup','importbackup'].includes(task?.kind)||task.state!=='succeeded'||(!task.postProcessing&&task.nextPreparation!=='preparing'))return null;
 const p=task.copyProgress,at=p?.stage?.startedAt||task.finishedAt||task.updatedAt;
 const finishing=task.nextPreparation!=='preparing';
 const stage={phase:p?.stage?.phase||(finishing?'backup_finishing':'copy_publishing'),startedAt:at,message:p?.stage?.message||(finishing?t("备份已安全保存，正在完成 NAS 收尾"):t("NAS 正在更新恢复资料和历史保留记录，不需要手机参与；已保存的备份保持可用。"))};
 return {...task,kind:'baseprepare',copyOnly:true,state:'running',transport:'local',phase:stage.phase,message:stage.message,progress:null,progressScope:'',finishedAt:null,createdAt:p?.history?.[0]?.startedAt||at,stages:[...(p?.history||[]),stage],doneBytes:p?.doneBytes??null,totalBytes:p?.totalBytes??null,doneFiles:p?.doneFiles??null,totalFiles:p?.totalFiles??null};
}

// Rendering and click admission must agree: a saved backup can still own a
// cancellable NAS preparation, while its durable backup state stays succeeded.
export function canCancelTask(task) {
 if(!task||task.state==='cancelling'||task.native&&task.canStop!==true)return false;
 if(active(task))return true;
 return !!copyPreparationTask(task)&&task.nextPreparation==='preparing';
}

// A newly opened page shows an ongoing important task's device. Polling keeps
// the user's current choice instead of jumping between devices every refresh.
export function initialDeviceId(devices,tasks,selected,isActive) {
 if(devices.some(d=>d.id===selected))return selected;
 const ongoing=tasks.map(t=>copyPreparationTask(t)||t).find(t=>['backup','restore','baseprepare','importbackup'].includes(t.kind)&&isActive(t)&&devices.some(d=>d.id===t.deviceId));
 return ongoing?.deviceId||devices[0]?.id||null;
}
