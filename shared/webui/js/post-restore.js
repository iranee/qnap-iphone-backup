import { t } from './i18n.js?v=1.1.0-20261219-native-1';
import {date} from './ui.js?v=1.1.0-20261219-native-1';
import {deviceDisplayLabel,backupDisplayLabel} from './device-presentation.js?v=1.1.0-20261219-native-1';
import {backupDisplayDeviceId,backupReadable} from './backup-model.js?v=1.1.0-20261219-native-1';

const stamp=value=>typeof value==='string'&&Number.isFinite(Date.parse(value))&&Date.parse(value)>0?Date.parse(value):0;
export function latestSuccessfulRestore(tasks,deviceId){
 if(!deviceId)return null;
 return tasks.filter(t=>t.deviceId===deviceId&&t.kind==='restore'&&t.state==='succeeded'&&stamp(t.finishedAt))
  .sort((a,b)=>stamp(b.finishedAt)-stamp(a.finishedAt)||String(b.id).localeCompare(String(a.id)))[0]||null;
}
export function backupBeforeRestore(backup,restore){
 return !!(restore&&backupDisplayDeviceId(backup)===restore.deviceId&&stamp(backup.createdAt)&&stamp(restore.finishedAt)&&stamp(backup.createdAt)<=stamp(restore.finishedAt));
}
export function postRestoreState(deviceId,tasks,backups,devices=[]){
 const restore=latestSuccessfulRestore(tasks,deviceId);
 if(!restore)return null;
 const after=b=>b.deviceId===deviceId&&b.status==='available'&&stamp(b.createdAt)>stamp(restore.finishedAt);
 const needsBackup=!backups.some(after);
 const source=backups.find(b=>b.id===restore.backupId);
 const sourceDevice=source&&devices.find(d=>d.id===backupDisplayDeviceId(source));
 const name=restore.sourceName||source?.deviceName||t("来源名称未记录");
 const sourceLabel=sourceDevice?.productType&&!sourceDevice.archiveOnly
  ?deviceDisplayLabel({...sourceDevice,name},devices)
  :source?backupDisplayLabel({...source,deviceName:name}):name;
 const priorBackup=tasks.some(t=>t.deviceId===deviceId&&t.kind==='backup'&&t.state==='succeeded'&&stamp(t.finishedAt)>stamp(restore.finishedAt));
 return {restore,needsBackup,source,sourceLabel,sourceAvailable:backupReadable(source),hasPriorBackups:backups.some(b=>backupBeforeRestore(b,restore)),
  hadPriorBackup:priorBackup,backupStatus:priorBackup?t("暂无可用备份"):t("尚未备份")};
}
export function postRestoreSummary(state){
 return {timeLabel:t("最近还原"),time:date(state.restore.finishedAt),sizeLabel:t("还原来源"),size:state.sourceLabel,
  extraLabel:t("还原后备份"),extra:state.backupStatus,
  note:state.restore.native?t("工具已完成，请在手机核对还原结果。"):t("此设备已完成还原，还原后尚无新的可用备份。{0}{1}", state.sourceAvailable?t("来源备份仍保留在 NAS。"):t("来源备份已不在当前可用列表，来源信息可在还原任务中核对。"), state.hasPriorBackups?t("还原前的本机备份可在“备份记录”中查看。"):'')};
}
