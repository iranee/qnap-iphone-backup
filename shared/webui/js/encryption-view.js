import {isIdentityError} from './identity-error.js?v=1.2.0-20261220-native-1';
import { ht, t } from './i18n.js?v=1.2.0-20261220-native-1';
import { $, $$, active, escapeHTML as esc, icon, dialog, dialogError, showDialogError, closeDialog } from './ui.js?v=1.2.0-20261220-native-1';
import { api, mutate } from './api.js?v=1.2.0-20261220-native-1';

const symbols = {
  close: '<path d="m6 6 12 12M18 6 6 18"/>',
  eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/>',
  eyeOff: '<path d="m3 3 18 18M10.6 5.1 12 5c6.5 0 10 7 10 7a20 20 0 0 1-3.1 3.8M6.3 6.3A20 20 0 0 0 2 12s3.5 7 10 7a12 12 0 0 0 5.7-1.7M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7h.01"/>'
};
const glyph = name => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${symbols[name]}</svg>`;
export const encryptionState = value => value === true ? 'enabled' : value === false ? 'disabled' : 'unknown';

const usbConnected = device => device.connected && device.connection === 'usb';

function encryptionConnectionUnavailable(device, hadUSB = false) {
  if (!device || device.archiveOnly || device.deletionPending) return t("该设备当前不可用，请刷新设备列表。");
  if (!usbConnected(device)) {
    if (hadUSB) return t("USB 已断开。请重新连接设备后继续。");
    if (device.connected && device.connection === 'network') return t("当前仅通过 Wi-Fi 在线。请用 USB 数据线将这台设备连接到 NAS。");
    return t("请用 USB 数据线将这台设备连接到 NAS。");
  }
  if (!device.paired || device.usbEncryptionReady !== true) return t("已检测到 USB 连接。请解锁设备，并按设备提示确认信任。");
  return '';
}

function encryptionTaskUnavailable(device, tasks) {
  if (device.backingUp === true || tasks.some(task => task.deviceId === device.id && active(task))) return t("这台设备还有任务在运行，请等待任务结束。");
  return '';
}

export function encryptionUnavailable(device, tasks = []) {
  return encryptionConnectionUnavailable(device) || encryptionTaskUnavailable(device, tasks);
}

function operationUnavailable(device, operation) {
  const state = encryptionState(device.encrypted);
  if (state === 'unknown') return t("尚未确认设备的加密状态，请关闭窗口后重新检测。");
  if (!(state === 'disabled' ? operation === 'enable' : ['change', 'disable'].includes(operation))) return t("设备加密状态已变化，请关闭窗口后重新打开。");
  if (operation === 'disable' && device.requiresEncrypt === true) return t("设备管理策略要求备份加密，不能关闭。");
  return '';
}

// Preserve significant spaces and exact confirmation; never normalize a secret.
export function encryptionRequest(device, operation, { password = '', newPassword = '', confirmation = '' } = {}, tasks = []) {
  const unavailable = encryptionUnavailable(device, tasks) || operationUnavailable(device, operation);
  if (unavailable) throw new Error(unavailable);
  if (operation !== 'enable' && !password) throw new Error(t("请输入原备份密码，不是手机锁屏密码。"));
  if (operation !== 'disable') {
    if (!newPassword) throw new Error(t("请输入要设置的备份密码。"));
    if (newPassword !== confirmation) throw new Error(t("两次输入的新密码不一致，请重新核对。"));
  }
  for (const value of [operation === 'enable' ? '' : password, operation === 'disable' ? '' : newPassword]) {
    if (value && (typeof value !== 'string' || !/^[\x20-\x7e]{1,255}$/.test(value))) throw new Error(t("当前版本的备份密码需为 1–255 个英文字符、数字或符号，不能包含中文或换行。"));
  }
  return { operation, password: operation === 'enable' ? '' : password, newPassword: operation === 'disable' ? '' : newPassword };
}

const passwordField = (id, label, placeholder, fresh = false) => `<div class="tk-encryption-field"><label for="${id}">${label}</label><div class="tk-encryption-input"><input id="${id}" type="password" autocomplete="${fresh ? 'new-password' : 'off'}" maxlength="255" spellcheck="false" autocapitalize="off" placeholder="${placeholder}"><button type="button" data-action="encryption-reveal" data-field="${id}" aria-controls="${id}" aria-label="${ht("显示{0}", label)}" aria-pressed="false">${glyph('eye')}</button></div></div>`;
const notice = (title, body) => `<div class="tk-encryption-notice">${glyph('info')}<div><strong>${title}</strong><p>${body}</p></div></div>`;
const availability = '<p id="encryption-availability" class="tk-encryption-description" role="status" hidden></p>';

export function encryptionDialogHTML(device, operation, checking = false, connectionIssue = encryptionConnectionUnavailable(device)) {
  const state = encryptionState(device.encrypted), enabled = state === 'enabled';
  const label = checking ? t("正在检测…") : { enabled: t("已开启"), disabled: t("未开启"), unknown: t("未确认") }[state];
  const header = `<div class="tk-encryption-header"><span class="tk-encryption-icon">${icon('lock')}</span><div><h2 id="tk-dialog-title">${ht("备份加密")}</h2><p>${esc(device.name || t("我的 iPhone"))}</p></div><button type="button" class="tk-encryption-close" data-action="close" aria-label="${ht("关闭备份加密对话框")}">${glyph('close')}</button></div><div class="tk-encryption-status" data-state="${state}" role="status"><span aria-hidden="true"></span>${ht("当前状态：{0}", label)}</div>`;
  if (connectionIssue || state === 'unknown' || checking) {
    const guidance = connectionIssue
      ? `<div role="status">${notice(ht("先确认 USB 连接和信任"), esc(connectionIssue))}</div>`
      : `<h3>${ht("先确认设备状态")}</h3><p class="tk-encryption-description">${ht("暂未读到这台设备的加密状态。请保持设备在线、解锁并完成信任，再重新检测。")}</p>`;
    return `<div class="tk-encryption-dialog">${header}<div class="tk-encryption-body">${guidance}</div>${dialogError()}<div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht("取消")}</button><button type="button" class="tk-button primary" data-action="encryption-refresh"${checking ? ' disabled aria-busy="true"' : ''}>${checking ? t("正在检测…") : t("重新检测")}</button></div></div>`;
  }
  const change = operation === 'change', enable = operation === 'enable', required = device.requiresEncrypt === true;
  const tabs = enabled ? `<div class="tk-encryption-tabs" role="group" aria-label="${ht("加密操作")}"><button type="button" data-action="encryption-change" aria-pressed="${change}">${ht("更改密码")}</button><button type="button" data-action="encryption-disable" aria-pressed="${!change}"${required ? ' disabled data-locked="true" aria-describedby="encryption-policy"' : ''}>${ht("关闭加密")}</button></div>` : `<h3>${ht("开启备份加密")}</h3>`;
  const fields = (enable ? '' : passwordField('encryption-password', t("原备份密码"), t("输入之前设置的备份密码"))) + (operation === 'disable' ? '' : passwordField('encryption-new', enable ? t("设置备份密码") : t("新备份密码"), enable ? t("输入你要设置的备份密码") : t("输入新的备份密码"), true) + passwordField('encryption-confirm-password', enable ? t("再次输入密码") : t("再次输入新密码"), enable ? t("再输入一次，避免输错") : t("再输入一次新密码"), true));
  const description = enable ? `<p class="tk-encryption-description">${ht("为今后的本地备份设置一个独立密码。")}</p>` : !change ? `<p class="tk-encryption-description">${ht("关闭后，新建的本地备份将不再使用苹果备份加密。")}</p>` : '';
  const help = enable ? `<p class="tk-encryption-help">${ht("不是手机锁屏密码，也不是 Apple 账户密码。")}</p>` + notice(t("开启前请了解"), t("历史备份可用当时的备份密码解锁查看。")) + `<p class="tk-encryption-help">${ht("请自行保管密码。原生服务经环境变量传递密码，并由 secretStore 加密保存版本化凭据；旧备份仍需对应版本的密码。")}</p>` : change ? `<p class="tk-encryption-help">${ht("更改后，新备份使用新密码。")}<br>${ht("历史备份仍需当时使用的密码。")}</p>` : notice(t("关闭后的影响"), `${ht("历史加密备份仍需原密码。")}<br>${ht("健康数据等部分资料需要加密备份才能保存。")}`) + `<p class="tk-encryption-help">${ht("这不会解密或删除已有备份。")}</p>`;
  return `<div class="tk-encryption-dialog">${header}<div class="tk-encryption-body">${tabs}${required ? `<p class="tk-encryption-help" id="encryption-policy">${ht("设备管理策略要求备份加密，不能关闭。")}</p>` : ''}${description}${availability}<form id="encryption-form" novalidate><fieldset>${fields}</fieldset></form>${help}</div>${dialogError()}<div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht("取消")}</button><button type="submit" form="encryption-form" class="tk-button primary" data-action="encryption-confirm">${enable ? t("开启加密") : change ? t("更改密码") : t("关闭加密")}</button></div></div>`;
}

export function createEncryptionUI({ getDevice, getDeviceById, getTasks = () => [], getIdentity, reloadDevice, onTask, run = async action => { try { await action(); } catch (error) { showDialogError(error); } } }) {
  let context = null;
  const findDevice = id => {
    const device = getDeviceById ? getDeviceById(id) : getDevice();
    return device?.id === id ? device : null;
  };
  function currentDevice(c) {
    if (context !== c || c.identity !== getIdentity()) return null;
    let device = findDevice(c.device.id);
    if (!device || (device.ownershipVersion || 0) !== (c.device.ownershipVersion || 0)) return null;
    // A concurrent device-info read can leave this poll without new evidence.
    // Keep the existing form until USB drops or a verification actually fails.
    if (device.usbEncryptionReady == null && c.device.usbEncryptionReady === true && usbConnected(device)) {
      device = { ...device, usbEncryptionReady: true };
    }
    const connection = JSON.stringify([device.connected, device.connection, device.paired, device.usbEncryptionReady, device.archiveOnly, device.deletionPending]);
    if (c.connection !== connection) { c.connection = connection; c.connectionGeneration = (c.connectionGeneration || 0) + 1; c.verified = false; }
    // A status-only refresh must neither erase an explicit read nor invent one.
    return { ...device, encrypted: c.verified ? c.device.encrypted : null };
  }
  function updateAvailability() {
    const c = context;
    if (!c || !$('#tk-dialog .tk-encryption-dialog')) return;
    const device = currentDevice(c);
    if (!device) { closeDialog(); return; }
    c.hadUSB ||= usbConnected(device);
    const issue = encryptionConnectionUnavailable(device, c.hadUSB);
    if (!c.busy && (issue !== c.connectionIssue || device.encrypted !== c.device.encrypted || device.requiresEncrypt !== c.device.requiresEncrypt)) {
      syncDevice(c, device);
      render(c);
      return;
    }
    updateActions(c, device, issue);
  }
  function syncDevice(c, device) {
    if (c.device.encrypted !== device.encrypted || c.operation === 'disable' && device.requiresEncrypt === true) {
      c.operation = device.encrypted === false ? 'enable' : 'change';
    }
    c.device = { ...device };
    c.hadUSB ||= usbConnected(device);
  }
  function updateActions(c, device, connectionIssue) {
    const message = $('#encryption-availability');
    if (!message) return;
    const submit = $('[data-action="encryption-confirm"]');
    const reason = c.busy && usbConnected(device)
      ? t("请保持 USB 连接，并按设备提示操作，直到应用确认结果。")
      : connectionIssue || encryptionTaskUnavailable(device, getTasks()) || operationUnavailable(device, c.operation);
    if (message.textContent !== reason) message.textContent = reason;
    message.hidden = !reason;
    submit.disabled = c.busy || !!reason;
  }
  function render(c, checking = false) {
    const device = currentDevice(c);
    if (!device) return;
    c.connectionIssue = encryptionConnectionUnavailable(c.device, c.hadUSB);
    dialog(encryptionDialogHTML(c.device, c.operation, checking, c.connectionIssue), { scrollInset: true, dismissible: true, onClose: () => { if (context === c) context = null; } });
    $('#encryption-form')?.addEventListener('submit', event => { event.preventDefault(); void run(() => submit(c)); });
    updateActions(c, device, c.connectionIssue);
  }
  function busy(c, value) {
    if (!currentDevice(c)) return;
    c.busy = value;
    $$('.tk-encryption-dialog button, .tk-encryption-dialog input').forEach(el => { el.disabled = value || el.dataset.locked === 'true'; });
    $('#tk-overlay').dataset.dismissible = String(!value);
    const submit = $('[data-action="encryption-confirm"]');
    if (submit) { submit.setAttribute('aria-busy', String(value)); submit.textContent = value ? t("正在提交…") : { enable: t("开启加密"), change: t("更改密码"), disable: t("关闭加密") }[c.operation]; }
    updateAvailability();
  }
  async function submit(c) {
    if (!c || c.busy) return;
    const device = currentDevice(c);
    if (!device) throw new Error(t("设备或登录身份已变化，请关闭窗口后重新操作。"));
    const connectionIssue = encryptionConnectionUnavailable(device, c.hadUSB);
    if (connectionIssue) {
      updateAvailability();
      return;
    }
    const body = encryptionRequest(device, c.operation, { password: $('#encryption-password')?.value, newPassword: $('#encryption-new')?.value, confirmation: $('#encryption-confirm-password')?.value }, getTasks());
    busy(c, true);
    for (const input of $$('#encryption-form input')) input.value = '';
    try {
      const task = await mutate(`devices/${encodeURIComponent(c.device.id)}/encryption`, body);
      if (currentDevice(c)) { closeDialog(); await onTask(task); }
    } finally {
      body.password = ''; body.newPassword = '';
      if (context === c && !currentDevice(c)) closeDialog();
      else busy(c, false);
    }
  }
  async function refresh(c) {
    if (!currentDevice(c) || c.busy) return;
    c.busy = true; c.verified = false; c.device.encrypted = null; render(c, true);
    try {
      const items = reloadDevice ? await reloadDevice() : (await api('devices')).items;
      if (!currentDevice(c)) return;
      const next = items?.find(d => d.id === c.device.id);
      if (!next) throw new Error(t("设备已不可用，请关闭窗口并重新连接。"));
      if ((next.ownershipVersion || 0) !== (c.device.ownershipVersion || 0)) { closeDialog(); return; }
      syncDevice(c, { ...next, encrypted: null });
      const device = currentDevice(c), connectionGeneration = c.connectionGeneration;
      if (encryptionConnectionUnavailable(device, c.hadUSB)) { render(c); return; }
      const value = await api(`devices/${encodeURIComponent(c.device.id)}/encryption-status`);
      const current = currentDevice(c);
      if (!current) return;
      if (connectionGeneration !== c.connectionGeneration) { render(c); return; }
      c.verified = true;
      syncDevice(c, { ...current, encrypted: typeof value.encrypted === 'boolean' ? value.encrypted : null });
      render(c);
    } catch (error) {
      if (!currentDevice(c)) return;
      render(c); showDialogError(error); if (isIdentityError(error)) throw error;
    } finally {
      c.busy = false;
      if (context === c && !currentDevice(c)) closeDialog(); else updateAvailability();
    }
  }
  return {
    reset() { context = null; },
    updateAvailability,
    open(id = getDevice()?.id) {
      const device = id ? findDevice(id) : null;
      if (!device) return false;
      const c = { device: { ...device, encrypted: null }, identity: getIdentity(), operation: 'change', busy: false, verified: false, hadUSB: usbConnected(device) };
      context = c;
      void run(() => refresh(c));
      return true;
    },
    async handle(action, button) {
      const c = context;
      if (!c || c.busy) return;
      if (!currentDevice(c)) throw new Error(t("设备或登录身份已变化，请关闭窗口后重新操作。"));
      if (action === 'encryption-confirm') { await submit(c); return; }
      if (action === 'encryption-reveal') {
        const field = document.getElementById(button.dataset.field);
        if (!field || !$('#encryption-form')?.contains(field)) return;
        const reveal = field.type === 'password'; field.type = reveal ? 'text' : 'password';
        button.setAttribute('aria-pressed', String(reveal)); button.setAttribute('aria-label', `${reveal ? t("隐藏") : t("显示")}${$(`label[for="${field.id}"]`).textContent}`); button.innerHTML = glyph(reveal ? 'eyeOff' : 'eye');
        return;
      }
      if (action === 'encryption-change' || action === 'encryption-disable') {
        if (c.device.encrypted !== true || action === 'encryption-disable' && c.device.requiresEncrypt === true) return;
        c.operation = action === 'encryption-change' ? 'change' : 'disable'; render(c); return;
      }
      if (action === 'encryption-refresh') await refresh(c);
    }
  };
}
