import { t } from './i18n.js?v=1.2.0-20261220-native-1';
import {active,escapeHTML as esc,icon} from './ui.js?v=1.2.0-20261220-native-1';
import {phonePhaseComplete,backupIsLocalCleanup} from './backup-handoff.js?v=1.2.0-20261220-native-1';

// Phone UI is distinct from workflow progress. A dismissed prompt is not an
// approval, and routine startup events must not hide an outstanding prompt.
export function deviceAttention(task){
 if(phonePhaseComplete(task)||backupIsLocalCleanup(task))return null;
 if(!task||!active(task)||task.state==='cancelling'||!['backup','restore'].includes(task.kind)||task.copyOnly||task.awaitingStart)return null;
 if(task.preparation&&!task.deviceStarted&&!['connecting','snapshot_preparing'].includes(task.phase)&&!['passcode','verifying','rejected','encryption_rejected','encryption_required','failed'].includes(task.deviceAction))return null;
 const connection=task.transport==='network'?t("请保持手机与 NAS 在同一局域网并保持 Wi-Fi 连接。"):task.transport==='usb'?t("请保持 USB 连接。"):t("请保持设备连接。");
 const action=task.deviceAction;
 if(task.kind==='backup'&&action==='verifying')return null;
 if(action==='encryption_required'&&task.kind==='backup')return {kind:'rejected',label:t("需要设置备份密码"),title:t("此设备要求加密备份。"),message:t("手机已返回加密要求，正在等待进程返回最终结果。结束后请通过 USB 将手机连接到 NAS，再到任务详情设置备份密码。")};
 if(action==='failed'||action==='encryption_required')return {kind:'rejected',label:t("设备请求失败"),title:t("设备请求失败。"),message:t("设备操作已返回错误，正在等待进程返回最终结果。请在任务结束后查看失败原因。")};
 if(action==='encryption_rejected')return {kind:'rejected',label:t("备份密码或加密校验未通过"),title:t("手机未通过备份密码或加密校验。"),message:t("本次{0}请求已被手机拒绝，正在等待任务结束。请查看任务诊断，核对苹果备份加密状态、备份加密密码及设备管理要求。", task.kind==='restore'?t("还原"):t("备份"))};
 if(action==='rejected')return {kind:'rejected',label:t("手机授权未完成"),title:t("手机授权未完成。"),message:t("手机已返回锁定或授权未完成的错误，正在等待任务结束；结束后请{0}，并及时在手机上确认。{1}", task.kind==='restore'?t("重新预检并确认还原"):t("重新发起备份"), connection)};
 if(action==='passcode')return {kind:'passcode',label:t("等待手机输入密码"),title:t("请在手机上输入锁屏密码。"),hint:task.kind==='backup'?t("（已输入可忽略此提醒）"):undefined,message:t("请立即查看并解锁 iPhone / iPad，在设备屏幕上输入锁屏密码或完成信任确认。锁屏密码只在手机上输入；未及时确认可能超时，导致本次任务无法继续。{0}", connection)};
 if(!action&&task.state==='waiting')return {kind:'watch',label:t("等待手机响应"),title:t("请查看手机是否有解锁或授权提示。"),message:connection};
 if(action==='verifying')return {kind:'verifying',label:t("等待手机验证结果"),title:t("正在等待手机验证结果…"),message:t("手机上的密码界面已关闭，仍需等待系统返回验证结果；如果再次出现密码或确认提示，请继续在手机上完成。{0}", connection)};
 // Some devices/transports do not deliver the passcode notification. Warn at
 // the real device-startup phase, without claiming a prompt was detected.
 if(task.phase==='connecting')return {kind:'watch',label:t("请留意手机密码提示"),title:t("请留意手机上的密码提示。"),message:t("请将已解锁的 iPhone / iPad 放在身边；如果屏幕出现锁屏密码或信任提示，请立即在手机上完成。未及时确认可能超时。{0}", connection)};
 return null;
}

export function deviceAttentionTitleHTML(title,hint){
 return `${esc(title)}${hint?`<small class="tk-device-prompt-hint">${esc(hint)}</small>`:''}`;
}

export function deviceAttentionHTML(task){
 const attention=deviceAttention(task);
 return attention?`<section class="tk-device-prompt ${attention.kind}" role="status" aria-live="polite" aria-atomic="true">${icon('phone')}<div><strong>${deviceAttentionTitleHTML(attention.title,attention.hint)}</strong><p>${esc(attention.message)}</p></div></section>`:'';
}
