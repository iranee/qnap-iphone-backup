import { t } from './i18n.js?v=1.1.0-20261219-native-1';
import { bytes } from './ui.js?v=1.1.0-20261219-native-1';

const restoreRequestTimeoutMs=80_000; // Allow the server's 75-second preview/start checks on USB and Wi-Fi.

// The user's single acknowledgement authorizes preparation AND phone restore.
// Re-check the visible selection after asynchronous preflight; never use a
// confirmation for a source/target that the user has since changed or closed.
export const restoreConsentText=review=>t("{0} 我已核对上方备份来源与目标，理解目标设备现有数据将被替换，并同意开始本次还原。", review);
export const restoreStartHint=t("确认后，NAS 将检查条件并准备还原数据。没有新的空间风险时，不再要求第二次网页确认。关闭页面不影响已提交的任务。请按手机提示操作。");

export function restoreSpacePresentation(space){
 const backup=bytes(space?.backupBytes),capacity=bytes(space?.capacityBytes),free=bytes(space?.freeBytes);
 switch(space?.status){
  case 'ok':return {text:t("备份大小 {0} · 目标设备剩余 {1}",backup,free)};
  case 'low':return {text:t("备份大小 {0}，目标设备仅剩 {1}。还原可能因空间不足中断。建议先腾出空间，也可以选择仍然还原。",backup,free),low:true};
  case 'capacity_insufficient':return {text:t("备份大小 {0}，超过目标设备总容量 {1}，无法开始还原。",backup,capacity),blocked:true};
  case 'capacity_unknown':return {text:t("无法读取目标设备的总容量，请重新连接后检查"),warning:true};
  default:return {text:space?.status==='unknown'&&space.backupBytes===null?t("备份大小还没有读到，暂时无法估算空间。"):t("无法读取目标设备的剩余空间。正式提交前会重新检查。")};
 }
}

export function restoreSubmissionPresentation(phase){
 return phase==='submitting'
  ? {button:t("正在提交还原任务…")}
  : {button:t("正在检查还原条件…")};
}

export function restorePasswordIssue(password){
 if(!password)return t("请输入这份备份的苹果备份密码。");
 if(typeof password!=='string'||new TextEncoder().encode(password).length>255||/[\p{Cc}\p{Cs}]/u.test(password))return t("苹果备份密码须为 1 至 255 个 UTF-8 字节，不能包含控制字符");
 return '';
}

export async function startConfirmedRestore({readSelection,mutate,onPhase=()=>{},onPreview=()=>{}}){
 const selection=readSelection();
 if(!selection?.reviewed)throw new Error(t("请核对备份来源与目标，确认手机条件并同意替换目标设备数据。"));
 if(!selection.backupId||!selection.targetDeviceId||!selection.transport)throw new Error(t("请先选择备份来源、目标设备和连接方式。"));
 if(!['usb','network'].includes(selection.transport))throw new Error(t("请先选择备份来源、目标设备和连接方式。"));
 if(selection.setupUSB&&selection.transport!=='usb')throw new Error(t("设置助理恢复需要 USB 连接。"));
 let password=selection.encrypted!==false?selection.password||'':'';
 const passwordIssue=(selection.encrypted===true||password)&&restorePasswordIssue(password);
 if(passwordIssue)throw new Error(passwordIssue);
 try{
  onPhase('preflight');
  const preview=await mutate('restore/preview',{backupId:selection.backupId,targetDeviceId:selection.targetDeviceId,transport:selection.transport,setupUSB:selection.setupUSB,findMyReviewed:true},'POST',{timeoutMs:restoreRequestTimeoutMs});
  const current=readSelection();
  if(!current?.reviewed||['backupId','targetDeviceId','transport','setupUSB','encrypted'].some(k=>current[k]!==selection[k]))throw new Error(t("还原选择已变化或窗口已关闭，请重新核对并点击开始还原。"));
  if(!preview?.confirmation)throw new Error(t("还原预检未返回有效确认，请重试。"));
  if(preview.transport!==selection.transport)throw new Error(t("还原选择已变化或窗口已关闭，请重新核对并点击开始还原。"));
  onPreview(preview.space);
  if(preview.encrypted===true){
   const issue=restorePasswordIssue(password);
   if(issue)throw Object.assign(new Error(t("预检发现这份备份已加密，请填写苹果备份密码后重新开始。")),{code:'restore_password_required'});
  }
  if(preview.space?.status==='capacity_insufficient')throw new Error(restoreSpacePresentation(preview.space).text);
  const low=preview.space?.status==='low';
  if(low&&!selection.acceptLowSpace)return null;
  onPhase('submitting');
  const task=await mutate('restore',{confirmation:preview.confirmation,confirm:true,password,...(low?{acceptLowSpace:true}:{})},'POST',{timeoutMs:restoreRequestTimeoutMs});
  if(typeof task?.id!=='string'||!task.id)throw new Error(t("未取得有效还原任务编号，请先刷新任务状态，确认是否已提交。"));
  return task;
 }finally{password='';selection.password='';}
}
