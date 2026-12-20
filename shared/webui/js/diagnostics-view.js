import {isIdentityError} from './identity-error.js?v=1.2.0-20261220-native-1';
import { t, ht, getLocale } from './i18n.js?v=1.2.0-20261220-native-1';
import { bytes, escapeHTML as esc, stateLabel } from './ui.js?v=1.2.0-20261220-native-1';
import { taskKindLabel, taskStateLabel } from './prepared-view.js?v=1.2.0-20261220-native-1';
import { renderTaskDetails } from './task-view.js?v=1.2.0-20261220-native-1';
import { serverMessage } from './server-message.js?v=1.2.0-20261220-native-1';
import { deviceModelName } from './device-models.js?v=1.2.0-20261220-native-1';

const validTask = value => typeof value === 'string' && /^[a-f0-9]{32}$/.test(value);
const validDevice = value => typeof value === 'string' && /^device-[a-f0-9]{16}$/.test(value);
const states = ['active','failed','succeeded','cancelled','paused','interrupted'];
const PAGE_SIZE = 50;
export const DEVICE_CALLS_PATH = 'diagnostics/device-calls?limit=200';
export const DEVICE_POLL_MS = 3000;
const DEVICE_CALL_LIMIT = 200;
const callStates = ['running','succeeded','failed','cancelled'];
// Device identifiers are internal keys. Even if one leaks into a value, the
// page, clipboard and export only ever carry its last four characters.
const identifierKey = /^(?:deviceid|device_id|udid|uniquedeviceid|unique_device_id)$/i;

export function diagnosticListPath({deviceId='', state='', offset=0}={}) {
  const query = new URLSearchParams({limit:String(PAGE_SIZE),offset:String(Number.isSafeInteger(offset)&&offset>=0?offset:0)});
  if(validDevice(deviceId))query.set('deviceId',deviceId);
  if(states.includes(state))query.set('state',state);
  return `diagnostics/tasks?${query}`;
}
export function diagnosticTaskPath(id, download=false) {
  if(!validTask(id))throw new Error(t("任务标识无效，请刷新日志。"));
  return `diagnostics/tasks/${id}${download?'/download':''}`;
}
function timestamp(value) {
  const time=new Date(value);
  return value&&!Number.isNaN(time.getTime())?time.toLocaleString(getLocale(),{year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}):t("时间未知");
}
export function diagnosticRowsHTML(items=[]) {
  return items.filter(task=>validTask(task?.id)).map(task=>`<button type="button" class="tk-diagnostic-row" data-diagnostic-task="${esc(task.id)}">
    <span class="tk-diagnostic-row-heading"><strong>${esc(task.deviceName||t("当前授权设备"))} · ${esc(taskKindLabel(task))}</strong><span class="tk-diagnostic-state" data-state="${esc(task.state)}">${esc(taskStateLabel(task,stateLabel))}</span></span>
    <span class="tk-diagnostic-row-meta"><time>${esc(timestamp(task.createdAt))}</time><span>${esc(task.transport==='network'?'Wi-Fi':task.transport==='usb'?'USB':t("NAS 本地"))}</span></span>
    <span class="tk-diagnostic-row-message">${esc(serverMessage(task.failure?.message||task.message||''))}</span>
    <span class="tk-diagnostic-row-id">${ht("任务 ID ")}<code>${esc(task.id)}</code></span>
  </button>`).join('')||`<p class="tk-empty">${ht("没有符合筛选条件的任务日志。")}</p>`;
}
export function diagnosticDetailsHTML(report) {
  const task=report?.task;
  if(!validTask(task?.id))throw new Error(t("日志响应无效，请刷新后重试。"));
  return `<p class="tk-diagnostic-report-meta">${ht("应用版本 {0} · 日志读取时间 {1}",esc(report.appVersion||t("未提供")),esc(timestamp(report.generatedAt)))}</p>`+
    (task.truncated?`<p class="tk-warning">${ht("部分记录超过显示上限，已截短文字或省略较早的诊断条目。")}</p>`:'')+
    renderTaskDetails(task,{deviceName:task.deviceName||'',showDevicePrompt:false,readOnly:true})+
    `<p class="tk-diagnostic-retention">${ht("仅显示应用仍保留的任务记录；旧版本未记录的诊断无法补回。")}</p>`;
}
// The native adapter deliberately has no task-log route. Say where the same
// information lives instead of presenting a generic failure or invented rows.
export const taskLogsUnsupported = error => error?.code === 'unsupported';
export const taskLogsUnsupportedHTML = () => `<p class="tk-diagnostic-unsupported" data-diagnostic-unsupported>${ht("原生版任务过程请在设备的“任务”页查看。")}</p>`;

// ---- Device access and tool/protocol calls (read-only) ----

const maskIdentifier = value => typeof value === 'string' && value.length > 4 ? `…${value.slice(-4)}` : '…';
function fnv(value) {
  let hash = 0x811c9dc5;
  for (const char of String(value)) { hash ^= char.codePointAt(0); hash = Math.imul(hash, 0x01000193) >>> 0; }
  return hash.toString(16).padStart(8,'0');
}
const asObject = value => value !== null && typeof value === 'object' && !Array.isArray(value) ? value : {};
const asList = value => Array.isArray(value) ? value : [];

// The backend replaces each UDID with an opaque device token. Show the model
// of the matching device instead; tokens of unknown devices stay anonymous.
function deviceLabels(payload) {
  const devices = asList(asObject(payload).devices).map(asObject).filter(device => validDevice(device.deviceId));
  const models = devices.map(device => deviceModelName(asObject(device.metadata).device_type));
  return new Map(devices.map((device, index) => {
    const model = models[index], name = typeof device.name === 'string' ? device.name.trim() : '';
    const shared = models.filter(item => item === model).length > 1;
    return [device.deviceId, model ? (shared && name ? `${model} · ${name}` : model) : name || t("未命名设备")];
  }));
}

// Removes internal device keys and masks any copy of them that appears in a
// value. The result is what the page shows, copies and exports.
export function redactDeviceDiagnostics(payload) {
  const ids = new Set(), labels = deviceLabels(payload);
  const collect = value => {
    if (value === null || typeof value !== 'object') return;
    for (const [key, item] of Object.entries(value)) {
      if (identifierKey.test(key) && typeof item === 'string' && item.length >= 6) ids.add(item);
      collect(item);
    }
  };
  collect(payload);
  const known = [...ids].sort((a,b) => b.length - a.length);
  const scrub = value => known.reduce((text,id) => text.split(id).join(maskIdentifier(id)),
      value.replace(/\[(device-[a-f0-9]{16})\]/g, (_, id) => `[${labels.get(id) ?? t("未识别的设备")}]`))
    .replace(/\b(?:[a-f0-9]{40}|[a-f0-9]{8}-[a-f0-9]{16})\b/gi, maskIdentifier);
  const walk = value => {
    if (typeof value === 'string') return scrub(value);
    if (Array.isArray(value)) return value.map(walk);
    if (value !== null && typeof value === 'object') {
      return Object.fromEntries(Object.entries(value).filter(([key]) => !/^device_?id$/i.test(key)).map(([key,item]) =>
        [scrub(key), identifierKey.test(key) && typeof item === 'string' && item ? maskIdentifier(item) : walk(item)]));
    }
    return value;
  };
  return walk(payload);
}

const dash = '—';
const plain = value => value === null || value === undefined || value === '' ? dash : String(value);
const yesNo = value => value === true ? t("是") : value === false ? t("否") : t("未知");
const connectionLabel = value => value === 'usb' ? 'USB' : value === 'wifi' || value === 'network' ? 'Wi-Fi' : plain(value);
const callStateLabel = value => ({running:t("运行中"),succeeded:t("成功"),failed:t("失败"),cancelled:t("已取消")})[value] || plain(value);
const when = value => value ? timestamp(value) : dash;
export function formatDuration(ms) {
  if (!Number.isFinite(ms) || ms < 0) return dash;
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)} s`;
}
// Label plus the backend's original field name, so logs can be matched exactly.
const fieldsHTML = rows => `<dl class="tk-diag-fields">${rows.filter(Boolean).map(([label, value, field]) =>
  `<div><dt>${esc(label)}${field ? `<code>${esc(field)}</code>` : ''}</dt><dd>${value}</dd></div>`).join('')}</dl>`;
export function metadataTreeHTML(value, depth = 0) {
  if (value === null || value === undefined) return `<span class="tk-diag-empty-value">null</span>`;
  if (typeof value !== 'object') return `<span>${esc(String(value))}</span>`;
  const entries = Array.isArray(value) ? value.map((item, index) => [String(index), item]) : Object.entries(value);
  if (!entries.length) return `<span class="tk-diag-empty-value">${Array.isArray(value) ? '[]' : '{}'}</span>`;
  if (depth >= 8) return `<code>${esc(JSON.stringify(value))}</code>`;
  return `<dl class="tk-diag-tree">${entries.map(([key, item]) => `<div><dt>${esc(key)}</dt><dd>${metadataTreeHTML(item, depth + 1)}</dd></div>`).join('')}</dl>`;
}
const preHTML = (label, field, value) => typeof value === 'string' && value ? `<div class="tk-diag-output"><p>${esc(label)}<code>${esc(field)}</code></p><pre>${esc(value)}</pre></div>` : '';
const badge = (tone, label) => `<span class="tk-diag-badge" data-tone="${esc(tone)}">${esc(label)}</span>`;
const emptyItem = (key, text) => [{key, html:`<p class="tk-empty">${esc(text)}</p>`}];

function deviceItems(devices, keys) {
  if (!devices.length) return emptyItem('device-empty', t("当前没有读取到接入的手机。"));
  return devices.map((raw, index) => {
    const device = asObject(raw), key = keys[index];
    const online = device.online === true ? badge('ok', t("在线")) : device.online === false ? badge('muted', t("离线")) : badge('muted', t("未知"));
    return {key, html:`<article class="tk-diag-card"><header><strong>${esc(device.name || t("未命名设备"))}</strong>${online}</header>
      ${fieldsHTML([[t("连接方式"), esc(connectionLabel(device.connection)), 'connection'], [t("在线"), esc(yesNo(device.online)), 'online']])}
      <details class="tk-diag-more" data-open-key="${key}-metadata"><summary>${ht("设备元数据")}<code>metadata</code></summary>${metadataTreeHTML(device.metadata)}</details></article>`};
  });
}
function serviceItems(services) {
  if (!services.length) return emptyItem('service-empty', t("没有读取到连接服务状态。"));
  return services.map((raw, index) => {
    const service = asObject(raw), healthy = service.health === 'healthy';
    return {key:`service-${index}-${fnv(`${service.connection}/${service.backend}`)}`, html:`<article class="tk-diag-card"><header><strong>${esc(connectionLabel(service.connection))}</strong><span class="tk-diag-muted">${esc(plain(service.backend))}</span>${badge(healthy ? 'ok' : 'warn', plain(service.health))}</header>
      ${fieldsHTML([[t("恢复状态"), esc(plain(service.recovery)), 'recovery'], [t("错误代码"), esc(plain(service.error_code)), 'error_code'],
        [t("上次成功"), esc(when(service.last_success)), 'last_success'], [t("下次尝试"), esc(when(service.next_attempt)), 'next_attempt'],
        [t("尝试次数"), esc(plain(service.attempts)), 'attempts'], [t("原因"), esc(plain(service.reason)), 'reason']])}</article>`};
  });
}
function usbItems(usb) {
  const socket = asObject(usb.socket), mounts = asObject(usb.mounts), log = asObject(usb.log);
  const items = [{key:'usb-socket', html:`<article class="tk-diag-card"><header><strong>${ht("usbmuxd 套接字")}</strong>${badge(socket.listening === true ? 'ok' : 'warn', socket.listening === true ? t("正在监听") : t("未监听"))}</header>
    ${fieldsHTML([[t("路径"), esc(plain(socket.path)), 'path'], [t("存在"), esc(yesNo(socket.exists)), 'exists'], [t("权限"), esc(plain(socket.mode)), 'mode'],
      [t("正在监听"), esc(yesNo(socket.listening)), 'listening'], socket.error ? [t("错误"), esc(socket.error), 'error'] : null])}</article>`}];
  const mountRows = asList(mounts.items).map(raw => {
    const item = asObject(raw);
    return `<li>${fieldsHTML([[t("来源"), esc(plain(item.source)), 'source'], [t("挂载点"), esc(plain(item.target)), 'target'],
      [t("文件系统"), esc(plain(item.filesystem)), 'filesystem'], [t("选项"), esc(plain(item.options)), 'options']])}</li>`;
  }).join('');
  items.push({key:'usb-mounts', html:`<article class="tk-diag-card"><header><strong>${ht("USB 文件系统挂载")}</strong><span class="tk-diag-muted">${esc(plain(mounts.status))}</span></header>
    ${fieldsHTML([[t("读取来源"), esc(plain(mounts.source)), 'source'], mounts.error ? [t("错误"), esc(mounts.error), 'error'] : null])}
    ${mountRows ? `<ul class="tk-diag-mounts">${mountRows}</ul>` : `<p class="tk-diag-muted">${ht("未观察到 USB 文件系统挂载。")}</p>`}</article>`});
  const devices = asList(usb.devices);
  if (!devices.length) items.push(...emptyItem('usb-device-empty', t("没有读取到 USB 设备。")));
  devices.forEach((raw, index) => {
    const item = asObject(raw);
    if (item.error && [item.vendorId, item.bus, item.device].every(value => value === null || value === undefined || value === '')) {
      items.push({key:`usb-error-${index}`, html:`<article class="tk-diag-card"><header><strong>${ht("USB 读取错误")}</strong></header>${fieldsHTML([[t("错误"), esc(item.error), 'error']])}</article>`});
      return;
    }
    const interfaces = asList(item.interfaces).map(entry => `<li><span>${esc(plain(asObject(entry).name))}</span><code>${esc(plain(asObject(entry).driver))}</code></li>`).join('');
    items.push({key:`usb-device-${index}-${fnv(`${item.bus}/${item.device}`)}`, html:`<article class="tk-diag-card"><header><strong>${esc(item.product || item.manufacturer || t("USB 设备"))}</strong><span class="tk-diag-muted">${esc(`${plain(item.vendorId)}:${plain(item.productId)}`)}</span></header>
      ${fieldsHTML([[t("总线"), esc(plain(item.bus)), 'bus'], [t("设备号"), esc(plain(item.device)), 'device'], [t("厂商"), esc(plain(item.manufacturer)), 'manufacturer'],
        [t("产品"), esc(plain(item.product)), 'product'], [t("速率"), esc(plain(item.speed)), 'speed'], [t("配置"), esc(plain(item.configuration)), 'configuration'],
        item.error ? [t("错误"), esc(item.error), 'error'] : null])}
      ${interfaces ? `<p class="tk-diag-subhead">${ht("接口与驱动")}<code>interfaces</code></p><ul class="tk-diag-interfaces">${interfaces}</ul>` : ''}</article>`});
  });
  items.push({key:'usb-log', html:`<article class="tk-diag-card"><header><strong>${ht("USB 日志")}</strong>${badge(log.readable === true ? 'ok' : 'muted', log.readable === true ? t("可读取") : t("不可读取"))}</header>
    ${fieldsHTML([[t("路径"), esc(plain(log.path)), 'path'], log.error ? [t("错误"), esc(log.error), 'error'] : null])}
    ${log.truncated === true ? `<p class="tk-diag-muted">${ht("日志较长，仅显示末尾部分。")}</p>` : ''}
    ${typeof log.output === 'string' && log.output ? `<details class="tk-diag-more" data-open-key="usb-log-output"><summary>${ht("查看日志内容")}<code>output</code></summary><pre>${esc(log.output)}</pre></details>` : ''}</article>`});
  return items;
}
function callItem(raw) {
  const call = asObject(raw), state = callStates.includes(call.state) ? call.state : 'unknown', key = `call-${call.sequence}`;
  const exit = Number.isInteger(call.exitCode) ? String(call.exitCode) : dash;
  const reason = call.error || (state === 'failed' && typeof call.stderr === 'string' ? call.stderr.trim().split('\n').at(-1) : '');
  const args = asList(call.arguments).map(arg => `<code>${esc(String(arg))}</code>`).join(' ');
  const where = [call.deviceName, call.connection ? connectionLabel(call.connection) : ''].filter(Boolean);
  return {key, html:`<details class="tk-diag-call" data-state="${esc(state)}" data-open-key="${key}">
    <summary><span class="tk-diag-call-head"><code class="tk-diag-seq">#${esc(String(call.sequence))}</code><strong>${esc(plain(call.operation))}</strong>${badge(state, callStateLabel(state))}</span>
      <span class="tk-diag-call-meta"><time>${esc(when(call.startedAt))}</time><span>${ht("耗时 {0}", esc(state === 'running' && !Number.isFinite(call.durationMs) ? t("进行中") : formatDuration(call.durationMs)))}</span><span>${ht("退出码 {0}", esc(exit))}</span>${call.repeat > 1 ? `<span>${ht("重复 {0} 次", esc(plain(call.repeat)))}</span>` : ''}${where.length ? `<span>${esc(where.join(' / '))}</span>` : ''}</span>
      ${reason ? `<span class="tk-diag-call-reason">${esc(reason)}</span>` : ''}</summary>
    <div class="tk-diag-call-body">
      ${fieldsHTML([[t("序号"), esc(plain(call.sequence)), 'sequence'], [t("操作"), esc(plain(call.operation)), 'operation'], [t("参数"), args || dash, 'arguments'],
        [t("协议端点"), esc(plain(call.endpoint)), 'endpoint'], [t("重复次数"), esc(plain(call.repeat)), 'repeat'],
        call.firstStartedAt ? [t("首次开始时间"), esc(when(call.firstStartedAt)), 'firstStartedAt'] : null,
        [t("开始时间"), esc(when(call.startedAt)), 'startedAt'], [t("结束时间"), esc(when(call.finishedAt)), 'finishedAt'],
        [t("耗时"), esc(formatDuration(call.durationMs)), 'durationMs'], [t("退出码"), esc(exit), 'exitCode'], [t("状态"), esc(callStateLabel(state)), 'state'],
        [t("标准输出大小"), esc(Number.isSafeInteger(call.stdoutBytes) ? bytes(call.stdoutBytes) : plain(call.stdoutBytes)), 'stdoutBytes'], [t("错误输出大小"), esc(Number.isSafeInteger(call.stderrBytes) ? bytes(call.stderrBytes) : plain(call.stderrBytes)), 'stderrBytes'],
        [t("设备"), esc(plain(call.deviceName)), 'deviceName'], [t("连接方式"), esc(connectionLabel(call.connection)), 'connection'],
        call.error ? [t("失败原因"), esc(call.error), 'error'] : null])}
      ${preHTML(t("标准输出"), 'stdout', call.stdout)}${preHTML(t("错误输出"), 'stderr', call.stderr)}
      ${call.metadata !== undefined && call.metadata !== null ? `<p class="tk-diag-subhead">${ht("调用元数据")}<code>metadata</code></p>${metadataTreeHTML(call.metadata)}` : ''}
      ${call.truncated === true ? `<p class="tk-diag-muted">${ht("输出超过保存上限，已截短。")}</p>` : ''}
    </div></details>`};
}
// Pure view model: every value is escaped here, and only redacted data enters.
export function deviceDiagnosticsModel(payload) {
  if (payload === null || typeof payload !== 'object' || Array.isArray(payload)) throw new Error(t("诊断响应无效，请刷新后重试。"));
  const rawDevices = asList(payload.devices);
  const keys = rawDevices.map((device, index) => `device-${typeof device?.deviceId === 'string' && device.deviceId ? fnv(device.deviceId) : index}`);
  const data = redactDeviceDiagnostics(payload);
  const calls = asList(data.calls).filter(call => Number.isSafeInteger(call?.sequence))
    .sort((a, b) => b.sequence - a.sequence).filter((call, index, list) => index === 0 || list[index - 1].sequence !== call.sequence).slice(0, DEVICE_CALL_LIMIT);
  const retention = asObject(data.retention);
  return {data, calls:calls.length, retention, generatedAt:data.generatedAt,
    devices:deviceItems(asList(data.devices), keys), services:serviceItems(asList(data.services)), usb:usbItems(asObject(data.usb)),
    callItems:calls.length ? calls.map(callItem) : emptyItem('call-empty', t("还没有调用记录。"))};
}
export function retentionText(model) {
  const r = model.retention, count = Number.isSafeInteger(r.count) ? r.count : model.calls;
  const parts = [t("显示 {0} 条，内存中保留 {1} 条（上限 {2}）。", model.calls, count, plain(r.capacity))];
  if (r.truncated === true) parts.push(t("更早的调用已从内存中移出。"));
  return parts.join(' ');
}

function deviceShellHTML() {
  return `<div class="tk-diag-toolbar">
      <p class="tk-diag-live" data-device-status></p>
      <div class="tk-diag-actions">
        <button type="button" class="tk-button" data-device-pause aria-pressed="false">${ht("暂停")}</button>
        <button type="button" class="tk-button" data-device-refresh>${ht("刷新")}</button>
        <button type="button" class="tk-button" data-device-copy disabled>${ht("复制")}</button>
        <button type="button" class="tk-button" data-device-export disabled>${ht("导出 JSON")}</button>
      </div>
      <p class="tk-diag-action-status" data-device-action-status role="status"></p>
    </div>
    <p class="tk-form-error" data-device-error role="alert" hidden></p>
    <p class="tk-diagnostic-scope">${ht("只读，不会改动手机。设备标识不显示，已识别的设备以型号代替。")}</p>
    <section class="tk-diag-section"><h3>${ht("接入的手机")}</h3><div data-device-list="devices"></div></section>
    <section class="tk-diag-section"><h3>${ht("USB 与挂载")}</h3>
      <p class="tk-diag-note">${ht("挂载列表为空只表示没有观察到文件系统挂载，不代表 USB 没有接入。应用通过 libusb/usbmuxd 访问手机，不需要挂载；gphotofs 或 usbfs 挂载反而可能占用设备。")}</p>
      <div data-device-list="usb"></div></section>
    <section class="tk-diag-section"><h3>${ht("连接服务")}</h3><div data-device-list="services"></div></section>
    <section class="tk-diag-section"><h3>${ht("工具与协议调用")}</h3>
      <p class="tk-diag-note">${ht("调用记录只保存在内存中，最多 512 条，应用重启后清空，旧调用不会补回；此处只显示最近 200 条。")}</p>
      <p class="tk-diag-muted" data-device-retention></p>
      <div data-device-list="calls"></div></section>`;
}
function shellHTML() {
  return `<div class="tk-diagnostics" id="diagnostics-view">
    <div class="tk-diag-tabs" role="tablist" aria-label="${ht("诊断类别")}">
      <button type="button" role="tab" id="diag-tab-device" aria-controls="diag-panel-device" aria-selected="true" data-diagnostic-tab="device">${ht("设备接入与调用")}</button>
      <button type="button" role="tab" id="diag-tab-tasks" aria-controls="diag-panel-tasks" aria-selected="false" tabindex="-1" data-diagnostic-tab="tasks">${ht("任务日志")}</button>
    </div>
    <section role="tabpanel" id="diag-panel-device" aria-labelledby="diag-tab-device" class="tk-diag-device" data-diagnostic-panel="device">${deviceShellHTML()}</section>
    <section role="tabpanel" id="diag-panel-tasks" aria-labelledby="diag-tab-tasks" data-diagnostic-panel="tasks" hidden>
    <p class="tk-diagnostic-scope">${ht("查看当前账户的任务过程和失败诊断。这里不包含 OS 的全局日志。")}</p>
    <section data-diagnostic-list>
      <div class="tk-diagnostic-filters"><label>${ht("设备")}<select data-diagnostic-device aria-label="${ht("设备")}"><option value="">${ht("全部设备")}</option></select></label>
      <label>${ht("任务状态")}<select data-diagnostic-state aria-label="${ht("任务状态")}"><option value="">${ht("全部状态")}</option>${states.map(state=>`<option value="${state}">${esc(state==='active'?t("进行中任务"):stateLabel(state))}</option>`).join('')}</select></label>
      <button type="button" class="tk-button" data-diagnostic-refresh>${ht("刷新")}</button></div>
      <p class="tk-diagnostic-status" data-diagnostic-status role="status"></p><div data-diagnostic-rows></div>
      <div class="tk-diagnostic-pagination"><button type="button" class="tk-button" data-diagnostic-prev>${ht("上一页")}</button><span data-diagnostic-page></span><button type="button" class="tk-button" data-diagnostic-next>${ht("下一页")}</button></div>
    </section>
    <section data-diagnostic-detail hidden><div class="tk-diagnostic-detail-actions"><button type="button" class="tk-button" data-diagnostic-back>${ht("返回日志列表")}</button><button type="button" class="tk-button" data-diagnostic-detail-refresh disabled>${ht("刷新")}</button><button type="button" class="tk-button" data-diagnostic-download disabled>${ht("导出诊断 JSON")}</button></div><div data-diagnostic-body></div></section>
    <p class="tk-form-error" data-diagnostic-error role="alert" hidden></p><p class="tk-diagnostic-status" data-diagnostic-download-status role="status"></p>
    </section>
  </div>`;
}

// Keyed replacement: unchanged rows keep their DOM node; changed rows are
// swapped in place and inherit the open state of their <details>.
function patchList(container, items, cache, doc) {
  const previous = cache.get(container) || new Map(), next = new Map(), wanted = [];
  for (const {key, html} of items) {
    const old = previous.get(key);
    if (old && old.html === html && old.element.parentNode === container) { next.set(key, old); wanted.push(old.element); continue; }
    const template = doc.createElement('template'); template.innerHTML = html.trim();
    const element = template.content.firstElementChild; element.dataset.diagKey = key;
    if (old) {
      const open = new Set([old.element, ...old.element.querySelectorAll('[data-open-key]')].filter(node => node.open === true).map(node => node.dataset?.openKey));
      for (const node of [element, ...element.querySelectorAll('[data-open-key]')]) if (open.has(node.dataset?.openKey)) node.open = true;
      const focused = doc.activeElement && old.element.contains?.(doc.activeElement);
      old.element.replaceWith(element);
      if (focused) element.querySelector?.('summary')?.focus({preventScroll:true});
    }
    next.set(key, {html, element}); wanted.push(element);
  }
  const keep = new Set(wanted);
  for (const child of [...container.children]) if (!keep.has(child)) child.remove();
  wanted.forEach((element, index) => { if (container.children[index] !== element) container.insertBefore(element, container.children[index] || null); });
  cache.set(container, next);
}

// This controller only uses dedicated read APIs. Closing, switching tabs or
// changing the login invalidates in-flight reads and exports before they publish.
export function createDiagnosticsView({root,request,valid=()=>true,onAuthError=()=>{},save=saveDiagnosticBlob,
  timers={setTimeout:(fn,ms)=>globalThis.setTimeout(fn,ms),clearTimeout:id=>globalThis.clearTimeout(id)},
  clipboard=globalThis.navigator?.clipboard, doc=globalThis.document, now=()=>new Date()}) {
  root.innerHTML=shellHTML();
  const q=selector=>root.querySelector(selector);
  let alive=true,identityLost=false,revision=0,operation=null,downloading=false,currentTask=null,total=0,listScroll=0,tab='device';
  function loseIdentity(error) {
    identityLost=true;stopDevice();cancelTasks();snapshot=null;
    if(error)onAuthError(error);
  }
  function authorized() {
    if(!alive||identityLost)return false;
    if(!valid()){loseIdentity();return false;}
    return true;
  }
  const filters={deviceId:'',state:'',offset:0};
  const current=token=>authorized()&&tab==='tasks'&&revision===token;
  function begin() { operation?.abort();operation=new AbortController();return {token:++revision,signal:operation.signal}; }
  function cancelTasks() { operation?.abort(); operation=null; revision++; }
  function failure(error,token) {
    if(!current(token))return;
    if(isIdentityError(error)){loseIdentity(error);return;}
    q('[data-diagnostic-error]').textContent=error.message||t("无法读取日志，请重试。");q('[data-diagnostic-error]').hidden=false;
  }
  function resetError(){q('[data-diagnostic-error]').hidden=true;q('[data-diagnostic-error]').textContent='';q('[data-diagnostic-download-status]').textContent='';}
  function busy(value){q('[data-diagnostic-list]').setAttribute('aria-busy',String(value));for(const el of root.querySelectorAll('[data-diagnostic-device],[data-diagnostic-state],[data-diagnostic-refresh]'))el.disabled=value;q('[data-diagnostic-prev]').disabled=value||filters.offset===0;q('[data-diagnostic-next]').disabled=value||filters.offset+PAGE_SIZE>=total;}
  function unsupportedTasks() {
    q('.tk-diagnostic-filters').hidden=true;q('.tk-diagnostic-pagination').hidden=true;
    q('[data-diagnostic-status]').textContent='';q('[data-diagnostic-rows]').innerHTML=taskLogsUnsupportedHTML();
  }
  async function load() {
    const {token,signal}=begin();currentTask=null;resetError();q('[data-diagnostic-list]').hidden=false;q('[data-diagnostic-detail]').hidden=true;
    q('[data-diagnostic-body]').replaceChildren();q('[data-diagnostic-rows]').replaceChildren();q('[data-diagnostic-status]').textContent=t("正在读取任务日志…");busy(true);
    try {
      const payload=await request(diagnosticListPath(filters),{signal});if(!current(token))return;
      if(!Array.isArray(payload?.items)||!Number.isSafeInteger(payload.total)||payload.total<0)throw new Error(t("日志响应无效，请刷新后重试。"));
      total=payload.total;
      if(filters.offset>=total&&filters.offset>0){filters.offset=Math.max(0,Math.floor(Math.max(0,total-1)/PAGE_SIZE)*PAGE_SIZE);void load();return;}
      const devices=(Array.isArray(payload.devices)?payload.devices:[]).filter(item=>validDevice(item?.id));
      q('[data-diagnostic-device]').innerHTML=`<option value="">${ht("全部设备")}</option>`+devices.map(item=>`<option value="${esc(item.id)}">${esc(item.name||t("当前授权设备"))}${item.tail?` · ${esc(item.tail)}`:''}</option>`).join('');
      q('[data-diagnostic-device]').value=filters.deviceId;
      q('[data-diagnostic-rows]').innerHTML=diagnosticRowsHTML(payload.items);
      q('[data-diagnostic-status]').textContent=t("共 {0} 条任务记录",total);
      q('[data-diagnostic-page]').textContent=t("第 {0} / {1} 页",Math.floor(filters.offset/PAGE_SIZE)+1,Math.max(1,Math.ceil(total/PAGE_SIZE)));
    }catch(error){
      if(current(token)&&taskLogsUnsupported(error)){unsupportedTasks();return;}
      failure(error,token);if(current(token))q('[data-diagnostic-status]').textContent=t("无法读取日志，请重试。");
    }
    finally{if(current(token))busy(false);}
  }
  async function show(id,rememberScroll=true) {
    const {token,signal}=begin();currentTask=null;resetError();if(rememberScroll)listScroll=root.closest('.tk-dialog-scroll')?.scrollTop||0;
    q('[data-diagnostic-list]').hidden=true;q('[data-diagnostic-detail]').hidden=false;q('[data-diagnostic-download]').disabled=true;q('[data-diagnostic-detail-refresh]').disabled=true;
    q('[data-diagnostic-body]').innerHTML=`<p class="tk-empty">${ht("正在读取任务日志…")}</p>`;
    q('[data-diagnostic-back]').focus();
    try {
      const report=await request(diagnosticTaskPath(id),{signal});if(!current(token))return;
      if(report?.task?.id!==id)throw new Error(t("日志响应无效，请刷新后重试。"));
      q('[data-diagnostic-body]').innerHTML=diagnosticDetailsHTML(report);currentTask=id;q('[data-diagnostic-download]').disabled=false;q('[data-diagnostic-detail-refresh]').disabled=false;
    }catch(error){failure(error,token);if(current(token))q('[data-diagnostic-body]').replaceChildren();}
  }
  async function download() {
    if(downloading||!validTask(currentTask)||!alive||!valid()||!operation)return;
    const token=revision,id=currentTask,signal=operation.signal;downloading=true;q('[data-diagnostic-download]').disabled=true;resetError();
    try {
      const blob=await request(diagnosticTaskPath(id,true),{signal,binary:async response=>{
        const declared=Number(response.headers.get('content-length'));
        if(declared>2*1024*1024)throw new Error(t("日志响应无效，请刷新后重试。"));
        const data=await response.blob();if(data.size>2*1024*1024)throw new Error(t("日志响应无效，请刷新后重试。"));return data;
      }});
      if(!current(token)||currentTask!==id)return;
      await save(`iphone-backup-diagnostics-${id}.json`,blob);
      if(current(token))q('[data-diagnostic-download-status]').textContent=t("已请求下载诊断文件，可在浏览器下载记录中查看。");
    }catch(error){failure(error,token);}
    finally{downloading=false;if(current(token)&&currentTask===id)q('[data-diagnostic-download]').disabled=false;}
  }

  // ---- Device tab: read-only polling every 3 s ----
  let session=0,pollToken=0,pollController=null,timer=null,paused=false,snapshot=null,deviceLoaded=false,exporting=false;
  const listCache=new Map();
  const deviceLive=value=>authorized()&&tab==='device'&&session===value;
  function clearTimer(){if(timer!==null){timers.clearTimeout(timer);timer=null;}}
  function stopDevice(){session++;pollToken++;pollController?.abort();pollController=null;clearTimer();}
  function schedulePoll() {
    clearTimer();
    if(paused||!deviceLive(session))return;
    timer=timers.setTimeout(()=>{
      timer=null;
      if(!deviceLive(session))return;
      if(pollController)schedulePoll();else void poll();
    },DEVICE_POLL_MS);
  }
  function deviceStatus() {
    const read=snapshot?t("最后读取 {0}",timestamp(snapshot.readAt)):t("正在读取设备诊断…");
    q('[data-device-status]').textContent=`${read}${paused?t("；自动刷新已暂停"):t("；每 3 秒自动刷新")}`;
    const pause=q('[data-device-pause]');pause.textContent=paused?t("继续"):t("暂停");pause.setAttribute('aria-pressed',String(paused));
    q('[data-device-copy]').disabled=!snapshot;q('[data-device-export]').disabled=!snapshot||exporting;
  }
  function deviceError(message) {
    const el=q('[data-device-error]');
    if(!message){el.hidden=true;el.textContent='';return;}
    if(el.textContent!==message)el.textContent=message;el.hidden=false;
  }
  // Keep the first visible row at the same screen position when rows are
  // inserted above it, so a reader is not pushed away by new calls.
  function keepScroll(update) {
    const scroller=root.closest?.('.tk-dialog-scroll');
    if(!scroller||!scroller.scrollTop||typeof scroller.getBoundingClientRect!=='function'){update();return;}
    const top=scroller.getBoundingClientRect().top,scrollTop=scroller.scrollTop;
    const anchor=[...root.querySelectorAll('[data-diag-key]')].find(el=>el.getBoundingClientRect().bottom>top);
    const key=anchor?.dataset.diagKey,before=anchor?.getBoundingClientRect().top;
    update();
    const after=key&&[...root.querySelectorAll('[data-diag-key]')].find(el=>el.dataset.diagKey===key);
    scroller.scrollTop=after?scrollTop+(after.getBoundingClientRect().top-before):scrollTop;
  }
  function renderDevice(model) {
    keepScroll(()=>{
      for(const [name,items] of [['devices',model.devices],['usb',model.usb],['services',model.services],['calls',model.callItems]])patchList(q(`[data-device-list="${name}"]`),items,listCache,doc);
      const retention=retentionText(model);
      if(q('[data-device-retention]').textContent!==retention)q('[data-device-retention]').textContent=retention;
    });
  }
  async function poll() {
    clearTimer();
    if(!deviceLive(session))return;
    pollController?.abort();
    const controller=new AbortController(),mine=session,token=++pollToken;pollController=controller;
    const live=()=>deviceLive(mine)&&pollToken===token;
    q('[data-device-refresh]').disabled=true;schedulePoll();
    try {
      const payload=await request(DEVICE_CALLS_PATH,{signal:controller.signal});
      if(!live())return;
      const model=deviceDiagnosticsModel(payload);
      snapshot={data:model.data,readAt:now().toISOString()};deviceLoaded=true;
      renderDevice(model);deviceError('');
    }catch(error){
      if(!live())return;
      if(isIdentityError(error)){loseIdentity(error);return;}
      deviceError(serverMessage(error?.message||'')||t("无法读取设备诊断，请重试。"));
    }finally{
      // The next read starts 3 s after this one ends, so reads never overlap.
      if(live()){pollController=null;q('[data-device-refresh]').disabled=false;deviceStatus();schedulePoll();}
    }
  }
  function startDevice(){stopDevice();deviceStatus();void poll();}
  function exportName(){return `iphone-device-calls-${now().toISOString().replace(/[:.]/g,'-')}.json`;}
  function actionStatus(text,token){if(deviceLive(token))q('[data-device-action-status]').textContent=text;}
  async function copyDevice() {
    if(!snapshot||!deviceLive(session))return;
    const token=session,text=JSON.stringify(snapshot.data,null,2);
    let copied=false;
    try{if(typeof clipboard?.writeText==='function'){await clipboard.writeText(text);copied=true;}}catch{}
    if(!copied&&doc?.execCommand&&deviceLive(token)){
      // HTTP NAS pages have no async clipboard; copy through a hidden field in the dialog.
      const field=doc.createElement('textarea');field.value=text;field.setAttribute('readonly','');field.className='tk-diag-copy-field';
      root.append(field);
      try{field.select();copied=doc.execCommand('copy')===true;}catch{copied=false;}finally{field.remove();}
    }
    actionStatus(copied?t("已复制"):t("无法自动复制，请使用“导出 JSON”。"),token);
  }
  async function exportDevice() {
    if(exporting||!snapshot||!deviceLive(session))return;
    const token=session,blob=new Blob([JSON.stringify(snapshot.data,null,2)],{type:'application/json'});
    exporting=true;q('[data-device-export]').disabled=true;
    try{
      await Promise.resolve();
      if(!deviceLive(token))return;
      await save(exportName(),blob);
      actionStatus(t("已请求下载诊断文件，可在浏览器下载记录中查看。"),token);
    }catch(error){if(deviceLive(token))deviceError(error?.message||t("导出失败，请重试。"));}
    finally{exporting=false;if(deviceLive(token))q('[data-device-export]').disabled=!snapshot;}
  }

  function selectTab(name,focus=false) {
    if(!authorized()||!['device','tasks'].includes(name)||name===tab)return;
    tab=name;
    for(const button of root.querySelectorAll('[data-diagnostic-tab]')){
      const selected=button.dataset.diagnosticTab===name;
      button.setAttribute('aria-selected',String(selected));button.tabIndex=selected?0:-1;
      if(selected&&focus)button.focus();
    }
    q('[data-diagnostic-panel="device"]').hidden=name!=='device';q('[data-diagnostic-panel="tasks"]').hidden=name!=='tasks';
    q('[data-device-action-status]').textContent='';
    if(name==='device'){cancelTasks();downloading=false;startDevice();}
    else{stopDevice();void load();}
  }
  function click(event) {
    const button=event.target.closest('button');if(!authorized()||!button||!root.contains(button)||button.disabled)return;
    if(button.hasAttribute('data-diagnostic-tab')){event.stopPropagation();selectTab(button.dataset.diagnosticTab);}
    else if(button.hasAttribute('data-device-pause')){event.stopPropagation();paused=!paused;if(paused){stopDevice();q('[data-device-refresh]').disabled=false;}deviceStatus();if(!paused)void poll();}
    else if(button.hasAttribute('data-device-refresh')){event.stopPropagation();void poll();}
    else if(button.hasAttribute('data-device-copy')){event.stopPropagation();void copyDevice();}
    else if(button.hasAttribute('data-device-export')){event.stopPropagation();void exportDevice();}
    else if(button.hasAttribute('data-diagnostic-refresh')){event.stopPropagation();void load();}
    else if(button.hasAttribute('data-diagnostic-prev')){event.stopPropagation();filters.offset=Math.max(0,filters.offset-PAGE_SIZE);void load();}
    else if(button.hasAttribute('data-diagnostic-next')){event.stopPropagation();filters.offset+=PAGE_SIZE;void load();}
    else if(button.hasAttribute('data-diagnostic-task')){event.stopPropagation();void show(button.dataset.diagnosticTask);}
    else if(button.hasAttribute('data-diagnostic-detail-refresh')){event.stopPropagation();if(currentTask)void show(currentTask,false);}
    else if(button.hasAttribute('data-diagnostic-download')){event.stopPropagation();void download();}
    else if(button.hasAttribute('data-diagnostic-back')){event.stopPropagation();operation?.abort();revision++;currentTask=null;resetError();q('[data-diagnostic-body]').replaceChildren();q('[data-diagnostic-detail]').hidden=true;q('[data-diagnostic-list]').hidden=false;const scroller=root.closest('.tk-dialog-scroll');if(scroller)scroller.scrollTop=listScroll;q('[data-diagnostic-refresh]').focus({preventScroll:true});}
  }
  function keydown(event) {
    const button=event.target?.closest?.('[data-diagnostic-tab]');if(!button||!['ArrowLeft','ArrowRight','Home','End'].includes(event.key))return;
    event.preventDefault();
    const order=['device','tasks'],index=order.indexOf(button.dataset.diagnosticTab);
    const next=event.key==='Home'?0:event.key==='End'?order.length-1:(index+(event.key==='ArrowRight'?1:order.length-1))%order.length;
    selectTab(order[next],true);
  }
  function change(event) {
    if(!authorized()||tab!=='tasks')return;
    if(event.target.matches('[data-diagnostic-device]'))filters.deviceId=event.target.value;
    else if(event.target.matches('[data-diagnostic-state]'))filters.state=event.target.value;
    else return;
    filters.offset=0;void load();
  }
  root.addEventListener('click',click);root.addEventListener('change',change);root.addEventListener('keydown',keydown);startDevice();
  return {destroy(){alive=false;stopDevice();cancelTasks();root.removeEventListener('click',click);root.removeEventListener('change',change);root.removeEventListener('keydown',keydown);root.replaceChildren();},
    get loaded(){return deviceLoaded;}};
}

export function saveDiagnosticBlob(name,blob) {
  const url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=name;link.hidden=true;
  document.body.append(link);
  try{link.click();}finally{link.remove();setTimeout(()=>URL.revokeObjectURL(url),60000);}
}
