import {t} from './i18n.js?v=1.3.0-20261224-native-1';
import {active,bytes,escapeHTML as esc,icon} from './ui.js?v=1.3.0-20261224-native-1';

// The server confirms this boundary after the engine and local metadata checks.
// A transport change, phase name or 100% counter is never sufficient evidence.
export function phonePhaseComplete(task){return task?.kind==='backup'&&typeof task.devicePhaseCompletedAt==='string'&&Number.isFinite(Date.parse(task.devicePhaseCompletedAt));}
export function wifiReconnectHint(device,task){
 if(!device||device.archiveOnly||device.deletionPending||device.connected||device.usbOnline||device.wifiOnline||!device.wifiRequested||device.wifiState!=='enabled')return '';
 if(task?.state==='succeeded'&&(task.postProcessing||task.nextPreparation==='preparing')&&phonePhaseComplete(task))return '';
 if(task&&active(task)&&(task.kind!=='backup'||task.transport!=='network'||phonePhaseComplete(task)||backupIsLocalCleanup(task)||task.copyOnly||task.state==='cancelling'))return '';
 return t("解锁手机，保持 Wi-Fi 开启并与 NAS 在同一局域网，等待自动连接。");
}
export function backupFailureOrigin(task){
 const origin=task?.failureOrigin;
 // Early diagnostic builds included optional query failures. Do not display
 // one as a fatal task boundary when its own persisted record says otherwise.
 return origin&&!(task.wirelessDiagnostics||[]).some(d=>d.at===origin.at&&!d.fatal)?origin:null;
}
export function backupIsLocalCleanup(task){return task?.kind==='backup'&&task.phase==='retry_checking'&&!!backupFailureOrigin(task);}
export function backupPhoneStatus(task){
 if(task?.kind!=='backup'||task.copyOnly||task.awaitingStart||task.preparation&&!task.deviceStarted)return null;
 const running=active(task);
 if(phonePhaseComplete(task)&&(running||task.state==='succeeded')){
  const title=task.transport==='usb'?t("手机部分已完成，可以断开 USB。"):t("手机部分已完成，无需继续保持连接。");
  const message=task.state==='succeeded'
   ?task.postProcessing||task.nextPreparation==='preparing'?t("备份已保存，正在完成后续工作。"):t("任务已完成")
   :task.state==='cancelling'?t("正在取消"):task.sealing==='discarding'?t("正在丢弃这次没有保存成功的备份。"):t("NAS 正在保存备份，尚未全部完成。手机离线或改为 Wi-Fi 连接不影响本次保存。");
  return {kind:'nas',canDisconnect:true,title,message};
 }
 if(!running||task.state==='cancelling')return null;
 if(backupIsLocalCleanup(task))return {kind:'cleanup',canDisconnect:false,title:t("本次备份尝试未完成，正在收尾。"),message:t("NAS 正在完成本次任务的收尾，无需手机操作。请在任务结束后查看本次失败原因。")};
 if(backupFailureOrigin(task))return {kind:'issue',canDisconnect:false,title:t("检测到连接异常，备份进程仍在执行。"),message:t("请保持手机连接并完成手机上的提示，正在等待备份进程返回最终结果。当前不能确认本次备份成功。")};
 const observation=(task.wirelessDiagnostics||[]).filter(d=>d.request==='heartbeat'&&d.step==='observe_transfer'&&d.heartbeatObservation).at(-1);
 if(task.transport==='network'&&observation&&['observing','data_active','data_closed'].includes(observation.code)&&!observation.fatal)return {kind:'observing',canDisconnect:false,title:t("无线心跳中断，正在观察原备份数据连接；请保持手机与 NAS 的网络连接"),message:observation.code==='data_active'?t("原备份数据仍在传输，继续使用现有连接；无线心跳尚未恢复"):observation.code==='data_closed'?t("原备份数据通道已结束，正在等待备份进程确认结果"):t("连续 60 秒未收到手机备份数据时将停止本次尝试；当前尚未确认备份成功")};
 return {kind:'device',canDisconnect:false,title:task.transport==='usb'?t("请保持 USB 连接，暂时不要拔线。"):task.transport==='network'?t("请保持手机与 NAS 的 Wi-Fi 连接。"):t("请保持设备连接。"),message:t("手机数据进度达到 100% 后仍需校验结果，请等待应用明确提示可以断开连接。")};
}
// The recent-task summary describes a completed attempt. Active tasks, saved
// backups and other task kinds keep their own labels and never inherit this.
export function previousBackupFailureLabel(task){
 if(task?.kind!=='backup')return null;
 if(task.state==='cancelled')return t("上一次备份尝试已取消");
 return ['failed','paused','interrupted'].includes(task.state)?t("上一次备份尝试未完成"):null;
}
// The phone prompt already tells users to stay connected; do not stack a second generic card.
export function backupConnectionNoticeHTML(task,device,phonePrompt=false){
 const status=backupPhoneStatus(task);if(!status||phonePrompt&&status.kind==='device')return '';
 const changed=!status.canDisconnect&&task.transport==='usb'&&device?.connected&&device.connection==='network'?t("手机当前通过 Wi-Fi 在线；本次任务仍是 USB 备份，不会自动换道。"):'';
 return `<section class="tk-device-prompt tk-connection-notice" role="status" aria-live="polite">${icon(status.kind==='device'||status.kind==='observing'?'phone':'archive')}<div><strong>${esc(status.title)}</strong><p>${esc(status.message)}</p>${changed?`<p>${esc(changed)}</p>`:''}</div></section>`;
}
export function renderWirelessDiagnostics(task){
 const rows=Array.isArray(task?.wirelessDiagnostics)?task.wirelessDiagnostics.slice(-96):[];
 if(!rows.length)return '';
 const trace=rows.map(d=>d.rsdRestore).filter(Boolean);
 const last=trace.findLast(d=>d.event==='response'||d.event==='terminal');
 const disconnect=trace.find(d=>d.event==='stream_end'&&d.first);
 const cancellation=trace.find(d=>d.event==='cancel'&&d.first);
 const direction={phone_to_worker:t("手机 → NAS"),worker_to_phone:t("NAS → 手机"),relay_to_worker:t("转发 → 执行器"),worker_to_relay:t("执行器 → 转发")};
 const phoneMessage=last?.phoneCode===0?t("手机已报告还原成功"):Number.isInteger(last?.phoneCode)?`ErrorCode ${last.phoneCode}`:last?.command==='DLMessageDownloadFiles'?t("手机已开始请求还原文件"):last?.command;
 const cancellationSource={task_cancelled:t("任务取消"),authorization:t("授权检查"),heartbeat:t("无线心跳中断"),heartbeat_timeout:t("等待手机响应超时"),cleanup_timeout:t("收尾超时")};
 const summary=[
  phoneMessage&&t("最后记录的手机消息：{0}",phoneMessage),
  direction[disconnect?.direction]&&t("首个断开方向：{0}",direction[disconnect.direction]),
  cancellation?.source&&t("首次取消来源：{0}",cancellationSource[cancellation.source]||cancellation.source)
 ].filter(Boolean);
 return `${summary.length?`<div class="tk-task-metrics">${summary.map(line=>`<span>${esc(line)}</span>`).join('')}</div>`:''}<details class="tk-task-logs" data-task-section="wireless"><summary>${esc(t("无线诊断"))} · ${rows.length}</summary><ol class="tk-task-log">${rows.map(d=>{const v=d.rsdRestore;return `<li><time>${esc(d.at)}</time><span>${esc([d.request,d.service,d.layer,d.code,d.step,d.check,d.stage,Number.isInteger(d.exitCode)?'exit='+d.exitCode:'',d.escrow?'escrow=true':'',heartbeatObservationMetrics(d),tlsHandshakeMetrics(d),v?.service,v?.direction,v?.operation,v?.exception,v?.command,v?.source,Number.isInteger(v?.phoneCode)?`ErrorCode ${v.phoneCode}`:'',Number.isInteger(v?.errno)?`errno ${v.errno}`:''].filter(Boolean).join(' · '))}</span></li>`;}).join('')}</ol></details>`;
}
function heartbeatObservationMetrics(d){
 const v=d.heartbeatObservation;if(d.request!=='heartbeat'||d.step!=='observe_transfer'||!v||!['receivedBytes','sentBytes','idleMillis','windowMillis'].every(k=>Number.isSafeInteger(v[k])&&v[k]>=0))return '';
 return t("手机备份数据：接收 {0} · 发送 {1} · 无接收 {2} 毫秒 · 观察窗口 {3} 毫秒",bytes(v.receivedBytes),bytes(v.sentBytes),v.idleMillis,v.windowMillis);
}
function tlsHandshakeMetrics(d){
 const v=d.tlsHandshake;
 if(d.layer!=='tls'||!v||!Number.isSafeInteger(v.elapsedMillis)||v.elapsedMillis<0||!Number.isSafeInteger(v.deadlineAtMillis))return '';
 const deadline=new Date(v.deadlineAtMillis);
 if(!Number.isFinite(deadline.getTime()))return '';
 return ['TLS '+v.elapsedMillis+' ms','deadline='+deadline.toISOString(),v.errorType,v.timeout===true?'timeout=true':''].filter(Boolean).join(' · ');
}
export function backupCancelWarning(task){
 if(!task||!active(task)||task.kind!=='backup')return null;
 if(task.native&&task.storageMode!=='history')return t("取消会停止本次备份。若本次直接更新当前备份目录，未完成的数据可能使该目录暂时无法还原；请等待任务停止后重新备份。");
 if(phonePhaseComplete(task)&&task.storageFormat==='directory-v1')return t("停止后会保留已接收的数据，符合条件时可在任务详情继续保存。");
 if(phonePhaseComplete(task))return t("NAS 尚未完成保存。取消会停止本次任务，尚未发布的版本不会成为成功备份；若已有成功备份，其数据不受影响。");
 return t("取消会停止本次备份，尚未完成并校验的版本不能用于还原。已保存的成功备份不受影响。取消后请等待任务停止，再重新发起备份。");
}

export function restoreCancelWarning(task){
 if(task?.kind!=='restore'||!active(task))return null;
 if(task.devicePhaseCompletedAt)return t("手机已报告还原成功。NAS 可能仍在清理本次临时文件。");
 if(task.deviceStarted||['connecting','engine','restoring','finalizing','restore_cleanup'].includes(task.phase))return t("手机可能已写入部分数据。停止后请检查手机状态。");
 return t("将停止本次还原准备，已保存的备份仍可使用。");
}
