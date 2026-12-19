import { $, escapeHTML as esc, dialog, dialogVersion, dialogError, showDialogError, closeDialog, toast } from './ui.js?v=1.1.0-20261219-native-1';
import { ht, t } from './i18n.js?v=1.1.0-20261219-native-1';
import { nativeOperation } from './native-api.js?v=1.1.0-20261219-native-1';

const showDialog = (html, options) => {
  closeDialog(); dialog(`<div data-native-operations-dialog>${html}</div>`, options);
  const version=dialogVersion();return ()=>version===dialogVersion();
};
const recent = new Map(); // 只存状态/标识，不存密码；仅保留最近 128 项。
const closeButton = () => `<button type="button" class="tk-button" data-action="close">${ht('关闭')}</button>`;
const cancelButton = () => `<button type="button" class="tk-button" data-action="close">${ht('取消')}</button>`;
const title = text => `<h2 id="tk-dialog-title">${ht(text)}</h2>`;
const devicePath = device => `devices/${encodeURIComponent(device.id)}`;
export function resetNativeOperations() { recent.clear(); }

// 能力不是授权；后端仍在提交时校验名字、设备槽及 writable current 限制。
export async function deleteNativeCurrentBackup(backup, name, {isCurrent, mutate}) {
  if (!isCurrent()) return null;
  if (backup?.native?.source?.kind !== 'current' || backup.canDelete !== true || typeof name !== 'string' || !name.trim() || name.trim() !== backup.deviceName) {
    throw new Error(t('请输入完全一致的设备名称；当前备份也必须允许删除。'));
  }
  return mutate(`devices/${encodeURIComponent(backup.deviceId)}/current-delete`,{confirm_name:name});
}

export function showNativeCurrentDelete(backup, context) {
  if (!context.isCurrent() || backup?.native?.source?.kind !== 'current' || backup.canDelete !== true) return;
  let open = true, busy = false;
  const present=showDialog(title('删除当前备份') + `<p>${esc(backup.deviceName)}</p><p class="tk-warning">${ht('将永久删除此设备本机的整份可写当前备份及其目录内的解包文件，无法撤销。保留的历史点不会被删除；不会自动关闭历史模式。')}</p><label for="native-delete-name">${ht('输入设备名称确认')}</label><form id="native-delete-form"><input id="native-delete-name" autocomplete="off" required>${dialogError()}<div class="tk-dialog-actions">${cancelButton()}<button type="submit" class="tk-button danger" disabled>${ht('永久删除当前备份')}</button></div></form>`,{onClose:()=>{open=false;}});
  const form = $('#native-delete-form'), input = $('#native-delete-name'), submit = form.querySelector('[type="submit"]');
  input.addEventListener('input',()=>{submit.disabled=busy || input.value.trim() !== backup.deviceName || !input.value.trim();});
  form.addEventListener('submit',async event=>{
    event.preventDefault();
    if (busy || !open || !present() || !context.isCurrent()) return;
    busy=true; submit.disabled=true; $('#tk-overlay').dataset.dismissible='false';
    form.querySelector('[data-action="close"]').disabled=true;
    try {
      const result = await deleteNativeCurrentBackup(backup,input.value,context);
      if (result && open && present() && context.isCurrent()) { closeDialog(); toast(t('当前备份已永久删除。')); await context.onChanged?.(); }
    } catch (error) { if (open && present() && context.isCurrent()) showDialogError(error); await context.onError?.(error); }
    finally { busy=false; if(open && present()) { submit.disabled=input.value.trim() !== backup.deviceName; form.querySelector('[data-action="close"]').disabled=false; $('#tk-overlay').dataset.dismissible='true'; } }
  });
}

export function nativeOperationMessage(operation) {
  if (operation.state === 'running') return t('后台正在执行，尚未确认完成。关闭窗口不会取消操作。');
  if (operation.state === 'succeeded') return t('后台操作已完成。');
  if (operation.error_code === 'credential_reconciliation_required') return t('设备已变更，但本地版本化凭据未完成保存，需要核对；请勿当作完整成功或直接重复提交。');
  if (operation.error_code === 'operation_timeout' || operation.error_code === 'operation_interrupted') return t('操作超时或中断，未确认成功；请先核对当前状态，不要直接重复提交。');
  return `${t('操作失败，未确认完成。')} (${operation.error_code})`;
}

// GET 出错/404 只表示结果不可确认，绝不把 accepted 或记录消失当作 succeeded。
export async function readNativeOperation(operation, api) {
  const result = await api(`devices/${encodeURIComponent(operation.udid)}/operations/${operation.operation_id}`);
  return nativeOperation(result,operation.udid,operation.operation_id,operation.kind);
}
export function showNativeOperationStatus(initial, context) {
  const operation = nativeOperation(initial,initial.udid);
  if (!context.isCurrent()) return;
  recent.set(operation.operation_id,operation);
  while(recent.size>128) recent.delete(recent.keys().next().value);
  let open=true, timer=null, reading=false, finished=false;
  const present=showDialog(title('原生操作状态') + `<p>${ht('操作编号')}：<code>${esc(operation.operation_id)}</code></p><p id="native-operation-state" role="status"></p><p>${ht('状态记录仅保留在当前服务进程，重启或记录过期后结果为未知，不能据此判断成功。')}</p>${dialogError()}<div class="tk-dialog-actions">${closeButton()}<button type="button" class="tk-button" id="native-operation-refresh">${ht('重新读取状态')}</button></div>`,{onClose:()=>{open=false;clearTimeout(timer);}});
  const state=$('#native-operation-state'), refresh=$('#native-operation-refresh');
  state.textContent=nativeOperationMessage(operation);
  const poll=async()=>{
    if (!open || !present() || !context.isCurrent() || reading) return;
    reading=true; refresh.disabled=true; clearTimeout(timer);
    try {
      const result=await readNativeOperation(operation,context.api);
      if (!open || !present() || !context.isCurrent()) return;
      recent.set(result.operation_id,result);
      state.textContent=nativeOperationMessage(result);
      $('#dialog-error').hidden=true;
      if(result.state==='running') timer=setTimeout(poll,1000);
      else if(!finished) {finished=true;try{await context.onChanged?.();}catch(error){if(open && present() && context.isCurrent())showDialogError(error);await context.onError?.(error);}}
    } catch(error) {
      if(open && present() && context.isCurrent()) {
        state.textContent=error.status===404 ? t('记录不存在或服务已重启，操作结果未知。不要据此重试破坏性操作。') : t('无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。');
        showDialogError(error);
      }
      await context.onError?.(error);
    } finally {reading=false;if(open && present())refresh.disabled=false;}
  };
  refresh.addEventListener('click',poll);
  void poll();
}

export async function showNativeOperations(device, context) {
  if (!device?.native || !context.isCurrent()) return;
  const [settings, history]=await Promise.all([context.api(`${devicePath(device)}/settings`),context.api(`${devicePath(device)}/history-policy-status`)]);
  if (!context.isCurrent()) return;
  const source=history.current_source, available=source?.available===true;
  let open=true,busy=false;
  const previous=[...recent.values()].filter(op=>op.udid===device.id).reverse();
  const operationNames={unpack:t('导出备份文件'),encryption:t('备份加密'),password:t('更改密码'),restore:t('还原到手机')};
  const present=showDialog(`<div id="native-backup-tools"><header class="tk-backup-tools-heading">${title('备份管理')}<p>${esc(device.name)}<span>${esc(available ? source.kind==='point' ? t('当前使用的历史备份') : t('当前备份') : t('暂无可用备份'))}</span></p></header>
    <div class="tk-backup-tool-row"><div><strong>${ht('导出备份文件')}</strong><p>${ht('在 NAS 上展开这份备份的文件，不写入手机。仅支持未加密的备份清单。')}</p></div><button type="button" class="tk-button" id="native-unpack"${available?'':' disabled'}>${ht('导出文件')}</button></div>
    <div class="tk-backup-tool-row"><div><strong>${ht('还原到手机')}</strong><p>${ht('选择备份和目标手机；还原会覆盖目标手机数据。')}</p></div><button type="button" class="tk-button" id="native-current-restore"${typeof context.onRestore==='function'?'':' disabled'}>${ht('选择备份')}</button></div>
    <details class="tk-backup-tools-permission"><summary>${ht('还原安全设置')}</summary><form id="native-restore-setting"><label class="tk-confirm"><input type="checkbox" id="native-restore-enabled" aria-describedby="native-restore-help"${settings.restoreEnabled?' checked':''}><span>${ht('允许还原到这台手机')}</span></label><p id="native-restore-help">${ht('开启后才能把备份还原到这台手机。')}</p><div class="tk-backup-tools-save"><button type="submit" class="tk-button">${ht('保存设置')}</button><span id="native-setting-saved" role="status"></span></div></form></details>
    <div class="tk-backup-tool-row"><div><strong>${ht('备份加密')}</strong><p>${ht('开启、关闭备份加密或更改密码需要 USB 连接。')}</p></div><button type="button" class="tk-button" id="native-encryption">${ht('设置密码')}</button></div>
    <div class="tk-backup-tool-row tk-backup-tool-danger"><div><strong>${ht('删除当前备份')}</strong><p>${source?.kind==='current' && source.can_delete===true?ht('删除 NAS 上的当前备份及其解包文件，保留历史备份，不删除手机内容。'):ht('没有可在此删除的备份；历史备份请到备份记录中管理。')}</p></div><button type="button" class="tk-button danger" id="native-current-delete"${source?.kind==='current' && source.can_delete===true?'':' disabled'}>${ht('删除')}</button></div>
    ${previous.length?`<details class="tk-backup-tools-recent"><summary>${ht('最近操作')}</summary>${previous.map(op=>`<p><button type="button" class="tk-link" data-native-operation="${esc(op.operation_id)}">${esc(operationNames[op.kind])} · ${esc(op.state==='running'?t('进行中'):op.state==='succeeded'?t('已完成'):t('失败'))}</button></p>`).join('')}</details>`:''}${dialogError()}</div>`,{scrollInset:true,footer:`<div class="tk-task-footer tk-backup-tools-footer">${closeButton()}</div>`,onClose:()=>{open=false;}});
  const guard=action=>async event=>{
    event?.preventDefault();if(busy || !open || !present() || !context.isCurrent())return;
    busy=true;const button=event?.currentTarget; if(button)button.disabled=true;
    try{await action();}catch(error){if(open && present() && context.isCurrent())showDialogError(error);await context.onError?.(error);}
    finally{busy=false;if(open && present() && button)button.disabled=false;}
  };
  $('#native-restore-setting').addEventListener('submit',guard(async()=>{
    const saved=await context.mutate(`${devicePath(device)}/settings`,{restoreEnabled:$('#native-restore-enabled').checked},'PUT');
    if(!open || !present() || !context.isCurrent())return;
    settings.restoreEnabled=saved.restoreEnabled;
    $('#native-restore-enabled').checked=saved.restoreEnabled;
    $('#native-setting-saved').textContent=t('还原开关已保存。');await context.onChanged?.();
  }));
  $('#native-unpack').addEventListener('click',guard(async()=>{
    // 第二步明确确认；打开入口不会直接发出解包请求。
    showNativeUnpack(device,context);
  }));
  $('#native-encryption').addEventListener('click',()=>{if(!busy && context.isCurrent()){closeDialog();context.onEncryption?.(device.id);}});
  $('#native-current-delete').addEventListener('click',()=>{if(!busy)showNativeCurrentDelete({deviceId:device.id,deviceName:device.name,canDelete:source?.can_delete===true,native:{source}},context);});
  $('#native-current-restore').addEventListener('click',()=>{
    if(busy || !open || !present() || !context.isCurrent())return;
    const backupId=available?(source.kind==='point'?source.point_id:`latest:${device.id}`):undefined;
    closeDialog();context.onRestore?.(backupId);
  });
  for(const button of document.querySelectorAll('[data-native-operation]'))button.addEventListener('click',()=>{if(!busy)showNativeOperationStatus(recent.get(button.dataset.nativeOperation),context);});
}

function showNativeUnpack(device,context) {
  let open=true,busy=false;
  const present=showDialog(title('导出备份文件')+`<p>${esc(device.name)}</p><p>${ht('文件将展开到 NAS 的备份目录，不会下载到当前浏览器，也不会写入手机。')}</p><p>${ht('仅支持未加密的备份清单（Manifest.db），不解密或校验备份。需要额外磁盘空间；已有解包目录不会覆盖，备份策略保持不变。')}</p>${dialogError()}<div class="tk-dialog-actions">${cancelButton()}<button type="button" id="native-unpack-confirm" class="tk-button primary">${ht('开始导出')}</button></div>`,{onClose:()=>{open=false;}});
  $('#native-unpack-confirm').addEventListener('click',async event=>{
    if(busy || !open || !present() || !context.isCurrent())return;
    busy=true;event.currentTarget.disabled=true;$('#tk-overlay').dataset.dismissible='false';
    $('[data-native-operations-dialog] [data-action="close"]').disabled=true;
    try{const result=await context.mutate(`${devicePath(device)}/unpack`,{});if(open && present() && context.isCurrent())showNativeOperationStatus(result,context);}
    catch(error){if(open && present() && context.isCurrent())showDialogError(error);await context.onError?.(error);}
    finally{busy=false;if(open && present()){$('#native-unpack-confirm').disabled=false;$('[data-native-operations-dialog] [data-action="close"]').disabled=false;$('#tk-overlay').dataset.dismissible='true';}}
  });
}

export function ensureNativeOperationEntries(state) {
  for(const [id,target] of [['native-operations-settings','#settings-fields'],['native-operations-history','#history-actions']]) {
    if(!$('#'+id)) {
      const anchor=$(target);if(!anchor)continue;
      const button=document.createElement('button');button.id=id;button.type='button';button.className='tk-button';button.dataset.action='native-operations';button.textContent=t('备份管理');
      if(target==='#settings-fields'){
        const group=document.createElement('div');group.className='tk-group tk-backup-tools-entry';
        group.innerHTML=`<div class="tk-settingrow"><div><strong>${ht('备份管理')}</strong><p>${ht('导出、删除备份，或还原到手机。')}</p></div></div>`;
        button.textContent=t('打开');group.firstElementChild.append(button);anchor.append(group);
      }else anchor.append(button);
    }
    $('#'+id).disabled=!state.user || !state.devices.some(d=>d.id===state.selected && d.native);
  }
}
