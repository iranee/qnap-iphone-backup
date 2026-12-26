// Native protocol adapter. Original WebUI assets retain their own provenance.
// This module has no DOM dependency; tests inject fetch, origin and cookie access.
export class APIError extends Error {
  constructor(message, status, details = {}) {
    super(message); this.name = 'APIError'; this.status = status;
    this.code = details.code || details.error_code || '';
    this.guidance = details.guidance || ''; this.backupId = details.backupId || '';
    this.estimatedBytes = Number.isSafeInteger(details.estimatedBytes) ? details.estimatedBytes : null;
    this.passwordPart = Number.isSafeInteger(details.passwordPart) ? details.passwordPart : null;
    this.details = details;
  }
}

export const unsupportedOperations = Object.freeze([
  'user/storage-default',
  'wifi/presence', 'live-files-write', 'backup-content-categories', 'backup-file-download',
  'migration-import-export', 'recovery', 'device-delete',
  'backup-verify-export', 'schedule-transport-window',
  'staged-backup-resume', 'cleanup', 'dev-login-logout'
]);
const own = (v, k) => Object.prototype.hasOwnProperty.call(v, k);
const object = v => v !== null && typeof v === 'object' && !Array.isArray(v);
const date = v => typeof v === 'string' && !v.startsWith('0001-') && Number.isFinite(Date.parse(v)) ? v : null;
const udidPattern = /^[A-Za-z0-9-]{1,128}$/;
const jobPattern = /^bkp-[0-9a-f]{12,32}$/;
const pointPattern = /^[a-f0-9]{32}$/;
const restoreTaskPattern = /^rst-[a-f0-9]{32}$/;
const taskID = id => typeof id === 'string' && (jobPattern.test(id) || restoreTaskPattern.test(id));
const restoreBackupID = id => typeof id === 'string' && (pointPattern.test(id) || id.startsWith('latest:') && udidPattern.test(id.slice(7)));
const fingerprintPattern = /^[a-f0-9]{64}$/;
const fileIDPattern = /^[a-f0-9]{40}$/;
const fileCategories = ['all','photos','videos','audio','documents','databases','app-data','other'];
const fileCount = value => Number.isSafeInteger(value) && value >= 0;
const liveAppID = value => typeof value === 'string' && /^[A-Za-z0-9._][A-Za-z0-9._-]{0,254}$/.test(value);
const livePath = (value, depth = 24) => typeof value === 'string' && value.length > 0 &&
  new TextEncoder().encode(value).length <= 1024 && !/[\\\u0000-\u001f\u007f-\u009f\ud800-\udfff]/u.test(value) &&
  value.split('/').length <= depth && !value.split('/').some(part => !part || part === '.' || part === '..');
const liveAlbumID = value => livePath(value, 2) && value.startsWith('DCIM/');
const backupAppDir = value => livePath(value, 512) && (value === 'Documents' || value.startsWith('Documents/'));
// 备份自带的应用图标：不超过 256 KiB 的 PNG，以 base64 传回。
const backupAppIcon = value => typeof value === 'string' && value.length <= 349528 && value.startsWith('iVBORw0KGgo') && /^[A-Za-z0-9+/]+={0,2}$/.test(value);
const manifestPath = value => typeof value === 'string' && value.length > 0 &&
  !/^[\/\\]|^[a-z]:|[\\\u0000]/i.test(value) &&
  !value.split('/').some(part => !part || part === '.' || part === '..');
// Only these fixed backup endpoints may supply media; never accept a caller's path.
function nativeFileQuery(udid, revision, fileID, inline) {
  validID(udid); validID(revision, fingerprintPattern); validID(fileID, fileIDPattern);
  const query = new URLSearchParams({udid,file_id:fileID,revision});
  if (inline === true) query.set('inline','1');
  return query;
}
export function nativeHistoryFileURL(pointID, udid, revision, fileID, inline = false) {
  validID(pointID, pointPattern);
  return `/api/backup-point/${pointID}/file?${nativeFileQuery(udid,revision,fileID,inline)}`;
}
export function nativeCurrentFileURL(udid, revision, fileID, inline = false) {
  return `/api/backup-current/file?${nativeFileQuery(udid,revision,fileID,inline)}`;
}
// Folder downloads are native navigations, independent of single-file/media readers.
function nativeFolderQuery(udid, revision, app, dir) {
  validID(udid); validID(revision, fingerprintPattern);
  if (!liveAppID(app) || !backupAppDir(dir)) throw new APIError('Invalid backup folder query.',400,{code:'invalid_query'});
  return new URLSearchParams({udid,revision,app,dir});
}
export function nativeHistoryFolderURL(pointID, udid, revision, app, dir) {
  validID(pointID, pointPattern);
  return `/api/backup-point/${pointID}/folder?${nativeFolderQuery(udid,revision,app,dir)}`;
}
export function nativeCurrentFolderURL(udid, revision, app, dir) {
  return `/api/backup-current/folder?${nativeFolderQuery(udid,revision,app,dir)}`;
}
export function nativeLiveFolderURL(udid, revision, app, path) {
  validID(udid); validID(revision, fingerprintPattern);
  if (!liveAppID(app) || path !== '' && !livePath(path)) throw new APIError('Invalid live folder query.',400,{code:'invalid_query'});
  return `/api/devices/${encodeURIComponent(udid)}/live-files/folder-download?${new URLSearchParams({category:'apps',app,path,revision})}`;
}
// Match the manifest's album classification, including formats that cannot be previewed.
function backupAlbumCategory(path) {
  const extension = path.slice(path.lastIndexOf('.') + 1).toLowerCase();
  if (['jpg','jpeg','png','heic','heif','gif','webp','tif','tiff','dng'].includes(extension)) return 'photos';
  if (['mov','mp4','m4v','avi','3gp'].includes(extension)) return 'videos';
  return '';
}
export function nativeHistoryMediaKind(entry) {
  if (entry?.category === 'photos' && /\.(?:jpe?g|png|gif|webp|heic|heif)$/i.test(entry.relative_path)) return 'image';
  if (entry?.category === 'videos' && /\.(?:mp4|mov)$/i.test(entry.relative_path)) return 'video';
  return '';
}
export function validateNativeHistoryMediaURL(value, origin = globalThis.location?.origin) {
  const base = new URL(origin), url = new URL(value, base);
  const match = url.pathname.match(/^\/api\/backup-point\/([a-f0-9]{32})\/file$/);
  const currentBackup = url.pathname === '/api/backup-current/file';
  const keys = ['udid','file_id','revision','inline'];
  if (!['http:','https:'].includes(base.protocol) || url.origin !== base.origin || url.username || url.password || url.hash || !match && !currentBackup ||
      [...url.searchParams.keys()].some(key => !keys.includes(key)) || keys.some(key => url.searchParams.getAll(key).length !== 1) || url.searchParams.get('inline') !== '1') throw new APIError('Invalid history media URL.',400);
  const args = [url.searchParams.get('udid'),url.searchParams.get('revision'),url.searchParams.get('file_id'),true];
  const canonical = currentBackup ? nativeCurrentFileURL(...args) : nativeHistoryFileURL(match[1],...args);
  if (url.pathname + url.search !== canonical || value !== canonical && value !== base.origin + canonical) throw new APIError('Invalid history media URL.',400);
  return url.href;
}
// Read a bounded image, or probe a single video byte before handing Range playback to the browser.
// thumbnail asks the server for its small rendition; an unmarked reply is still the original file.
export async function readNativeHistoryMedia(value, {signal, video = false, thumbnail = false, fetch:fetchImpl = globalThis.fetch, origin = globalThis.location?.origin} = {}) {
  const url = validateNativeHistoryMediaURL(value,origin), small = thumbnail && !video;
  if (signal?.aborted) throw new DOMException('Aborted','AbortError');
  const response = await fetchImpl(small ? url + '&thumb=1' : url,{signal,mode:'same-origin',credentials:'same-origin',redirect:'error',cache:small ? 'no-cache' : 'no-store',
    headers:{Accept:video ? 'video/mp4,video/quicktime' : 'image/jpeg,image/png,image/gif,image/webp,image/heic,image/heif',...(video ? {Range:'bytes=0-0'} : {})}});
  async function read(limit) {
    if (!response.body || Number(response.headers.get('content-length')) > limit) throw new APIError('Preview unavailable.',502);
    const reader = response.body.getReader(), chunks = []; let size = 0;
    try {
      while (true) {
        const {done,value} = await reader.read();
        if (signal?.aborted) throw new DOMException('Aborted','AbortError');
        if (done) return chunks;
        size += value.byteLength;
        if (size > limit) throw new APIError('Preview too large.',502);
        chunks.push(value);
      }
    } finally { reader.releaseLock(); }
  }
  try {
    if (!response.ok) {
      let details = {};
      try { details = JSON.parse(await new Blob(await read(65536)).text()); } catch {}
      throw new APIError('Preview unavailable.',response.status,object(details) ? details : {});
    }
    const type = (response.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    if (video) {
      if (!['video/mp4','video/quicktime'].includes(type)) throw new APIError('Preview format unavailable.',415);
      return url;
    }
    if (!['image/jpeg','image/png','image/gif','image/webp','image/heic','image/heif'].includes(type)) throw new APIError('Preview format unavailable.',415);
    const blob = new Blob(await read(32 * 1024 ** 2),{type});
    if (small && response.headers.get('x-iphonebackup-thumbnail') === '1') blob.nativeThumbnail = true;
    return blob;
  } finally { try { await response.body?.cancel(); } catch {} }
}
const activeStates = ['starting', 'running', 'stopping'];
const clock = value => typeof value === 'string' && value.length === 5 && /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(value);
const integerInRange = (value, min, max) => Number.isInteger(value) && value >= min && value <= max;
const nativeScheduleFields = {
  startTime:['start_time',clock], endTime:['end_time',clock],
  intervalHours:['backup_interval',value => integerInRange(value,1,720)],
  minBatteryLevel:['min_battery_level',value => integerInRange(value,0,100)],
  onlyWhenCharging:['only_when_charging',value => typeof value === 'boolean']
};
const validID = (id, pattern = udidPattern) => {
  if (typeof id !== 'string' || !pattern.test(id)) throw new APIError('Invalid native identifier.', 400, {code:'invalid_id'});
  return encodeURIComponent(id);
};
function fields(body, allowed) {
  if (!object(body)) throw new APIError('Request body must be an object.', 400);
  for (const key of Object.keys(body)) if (!allowed.includes(key)) unsupported(`field: ${key}`);
  return body;
}
function historyPolicyBody(body, confirm = false) {
  fields(body, confirm ? ['policy','token'] : ['policy']);
  const policy = fields(body.policy, ['enabled','count']);
  if (typeof policy.enabled !== 'boolean' || !integerInRange(policy.count,1,365)) throw new APIError('History policy requires boolean enabled and an integer count of 1–365.',400);
  if (confirm && own(body,'token') && (typeof body.token !== 'string' || !body.token.trim())) throw new APIError('History policy preview token must be a nonblank string when provided.',400);
  return {policy:{enabled:policy.enabled,count:policy.count}, ...(confirm && own(body,'token') ? {token:body.token} : {})};
}
function unsupported(operation) {
  throw new APIError(`Native backend does not support this WebUI operation: ${operation}`, 501, {code:'unsupported', operation});
}
function invalidResponse(message = 'Invalid native backend response.') { throw new APIError(message, 502, {code:'invalid_response'}); }
function list(value) { if (!Array.isArray(value)) invalidResponse(); return value; }
const livePrepareToken = value => typeof value === 'string' && /^[0-9a-f]{1,16}$/.test(value);
function nativeLiveLoading(result, udid, category, app = '', path = '', prepare = '') {
  if (result.udid !== udid || result.category !== category || result.app !== app || result.path !== path ||
      !livePrepareToken(result.prepare) || prepare && result.prepare !== prepare ||
      Object.keys(result).some(key => !['state','udid','category','app','path','prepare'].includes(key))) invalidResponse('Invalid live loading selection.');
  return {state:'loading',udid,category,app,path,prepare:result.prepare};
}
const operationPattern = /^op-[a-f0-9]{32}$/;
export function nativeOperation(value, udid, id = null, kind = null) {
  if (!object(value) || !operationPattern.test(value.operation_id || '') || value.udid !== udid || id && value.operation_id !== id || kind && value.kind !== kind ||
      !['unpack','encryption','password','restore','transfer'].includes(value.kind) || !['running','succeeded','failed'].includes(value.state) || !date(value.started_at) ||
      value.state !== 'running' && !date(value.completed_at) || value.state === 'failed' && (typeof value.error_code !== 'string' || !value.error_code) ||
      value.state === 'running' && value.completed_at || value.state !== 'failed' && value.error_code) invalidResponse('Invalid native operation state.');
  return {operation_id:value.operation_id,udid,kind:value.kind,state:value.state,started_at:value.started_at,completed_at:value.completed_at || null,error_code:value.error_code || ''};
}

export function nativeTransferStatus(value, udid) {
  if (!object(value) || value.udid !== udid || typeof value.running !== 'boolean' || value.running && !['preparing','copying','verifying','committing'].includes(value.phase) ||
      value.destination !== undefined && typeof value.destination !== 'string') invalidResponse('Invalid backup transfer state.');
  return {running:value.running,phase:value.running ? value.phase : '',destination:value.destination || '',cancelRequested:value.cancel_requested === true,
    operation:value.operation ? nativeOperation(value.operation,udid,null,'transfer') : null};
}

export function nativeImportCandidate(c) {
  if (!object(c) || !udidPattern.test(c.udid || '') || typeof c.path !== 'string' || !c.path || !['history','flat','none'].includes(c.layout) || !Array.isArray(c.points) ||
      !Number.isSafeInteger(c.point_count) || c.point_count < 0 || ['has_settings','encrypted','registered','importable'].some(key => typeof c[key] !== 'boolean') ||
      c.points.some(point => !object(point) || !date(point.completed_at) || !Number.isSafeInteger(point.bytes) || point.bytes < 0)) invalidResponse('Invalid backup import candidate.');
  return {udid:c.udid,name:typeof c.name === 'string' ? c.name : '',deviceType:typeof c.device_type === 'string' ? c.device_type : '',productVersion:typeof c.product_version === 'string' ? c.product_version : '',
    path:c.path,layout:c.layout,hasSettings:c.has_settings,pointCount:c.point_count,latestAt:date(c.latest_at),encrypted:c.encrypted,registered:c.registered,importable:c.importable,
    reason:typeof c.reason === 'string' ? c.reason : '',reasonText:typeof c.reason_text === 'string' ? c.reason_text : '',
    points:c.points.map(point => ({completedAt:point.completed_at,bytes:point.bytes_known === true ? point.bytes : null,manual:point.manual === true,pinned:point.pinned === true}))};
}

export function nativeDevice(d) {
  validID(d.udid);
  const connected = d.presence_known === true && d.online === true && ['usb','wifi'].includes(d.conn);
  const paired = d.pairing_state === 'paired';
  const details = object(d.details) ? d.details : {};
  return {
    id:d.udid, udid:d.udid, name:d.name || d.udid, displayName:d.name || d.udid,
    productType:d.device_type || '', iosVersion:details.product_version || '',
    serialNumber:details.serial_number || '', modelNumber:details.model_number || '',
    connected, online:connected, presenceKnown:d.presence_known === true,
    connection:connected ? (d.conn === 'wifi' ? 'network' : 'usb') : (d.presence_known === true ? 'offline' : 'unknown'),
    paired, pairingState:d.pairing_state || 'unknown', trustState:paired ? 'ready' : d.pairing_state || 'unknown',
    trustMessage:d.pairing_error || '', pairingErrorCode:d.pairing_error_code || '', claimable:false,
    operationsAvailable:d.operations_available === true,
    deviceOverviewAvailable:true, liveFilesAvailable:d.liveMediaAvailable === true,
    battery:d.battery_known === true && Number.isFinite(d.battery) ? d.battery : null,
    charging:d.charging_known === true && typeof d.charging === 'boolean' ? d.charging : null,
    storageTotal:details.storage_total ?? null, storageAvailable:details.storage_available ?? null,
    usbOnline:connected && d.conn === 'usb', wifiOnline:connected && d.conn === 'wifi',
    wifiState:details.wifi_enabled === true ? 'enabled' : details.wifi_enabled === false ? 'unconfigured' : 'unknown',
    wifiPrepared:details.wifi_enabled === true, wifiRequested:details.wifi_enabled === true,
    encrypted:null, requiresEncrypt:typeof details.overview_fields?.RequiresEncryption === 'boolean' ? details.overview_fields.RequiresEncryption : null, usbEncryptionReady:connected && paired && d.conn === 'usb' && d.operations_available === true,
    backingUp:d.backing_up === true, backupJobId:d.backup_job_id || '', backupProgress:d.backup_progress || null,
    lastBackupAt:date(d.last_backup_at), autoBackupHold:d.auto_backup_hold === true,
    autoBackupHoldPersistence:['pending','saved','error'].includes(d.auto_backup_hold_persistence) ? d.auto_backup_hold_persistence : null,
    autoBackupHoldVersion:typeof d.auto_backup_hold_version === 'string' ? d.auto_backup_hold_version : '',
    sealing:nativeSealing(d.sealing_operation), native:d
  };
}
// Present only while a transferred backup still has to be saved into history. The backend
// reports counters without a total, so nothing here can be turned into a percentage.
const sealingStates = ['queued','running','stopping','paused','failed','data_suspect','discarding'];
export function nativeSealing(op) {
  if (!object(op) || !sealingStates.includes(op.state)) return null;
  const text = value => typeof value === 'string' ? value : '';
  const count = value => Number.isSafeInteger(value) && value >= 0 ? value : 0;
  return {attemptId:text(op.attempt_id), workId:text(op.work_id), jobId:text(op.job_id), state:op.state, phase:text(op.phase),
    scannedFiles:count(op.scanned_files), syncedFiles:count(op.synced_files), bytes:count(op.bytes), pendingCount:count(op.pending_count),
    errorCode:text(op.error_code), canPause:op.can_pause === true, canRetry:op.can_retry === true, canDiscard:op.can_discard === true,
    updatedAt:date(op.updated_at) || ''};
}
// Present only while a history-policy change is running or left unfinished.
function nativePolicy(d) {
  const p = d.history_policy;
  if (!object(p) || !['running','pending'].includes(p.state)) return null;
  return {deviceId:d.udid, deviceName:typeof d.name === 'string' ? d.name : '', state:p.state, startedAt:date(p.started_at), progress:object(p.progress) ? p.progress : null};
}
export function nativeOverview(device) {
  const details = device.native?.details || {};
  const total = details.storage_total, available = details.storage_available;
  const capacityBytes = Number.isSafeInteger(total) && total > 0 ? total : null;
  const usedBytes = capacityBytes !== null && Number.isSafeInteger(available) && available >= 0 && available <= total ? total - available : null;
  return {battery:device.connected ? device.battery : null, charging:device.connected ? device.charging : null,
    capacityBytes, usedBytes, fields:{...(object(details.overview_fields) ? details.overview_fields : {}),
      DeviceName:device.name, ProductType:device.productType, ProductVersion:device.iosVersion,
      BuildVersion:details.build_version, ModelNumber:details.model_number, SerialNumber:details.serial_number, HardwareModel:details.hardware_model}};
}

function capabilities(s) {
  const startupState = s.startup_state || 'ready', ready = startupState === 'ready';
  const services = Array.isArray(s.connection_services) ? s.connection_services : [];
  const service = kind => {
    const value = services.find(item => item.connection === kind);
    return {available:ready && value?.health === 'healthy' && value?.recovery === 'idle', health:value?.health || 'unknown',
      recovery:value?.recovery || 'unknown', message:value?.error_code || '', native:value || null};
  };
  const usb = service('usb'), wifi = service('wifi');
  return {mode:'native', startupState, version:typeof s.version==='string'?s.version:'', engineAvailable:usb.available || wifi.available, wifiAvailable:wifi.available,
    usb, wifi, connection_services:services, encryptionAvailable:ready && s.encryption_available === true,
    removedDeviceCount:Number.isSafeInteger(s.removed_device_count) && s.removed_device_count >= 0 ? s.removed_device_count : null,
    // Native directories need no external authorization service.
    platform:'native', directoryPickerAvailable:true, diagnosticsAvailable:true, claimsAvailable:false, multiUser:false,
    contentAvailable:false, liveFilesAvailable:s.devices?.some(d => d.liveMediaAvailable === true) === true, restoreAvailable:ready, migrationAvailable:false,
    unsupportedOperations:[...unsupportedOperations]};
}
const taskMessages = {
  started:'等待执行', progress:'正在执行', phase_changed:'正在执行', stop_requested:'正在取消',
  succeeded:'任务已完成', failed:'任务未完成', stopped:'任务已取消', interrupted:'任务已停止',
  mode_observed:'备份模式', full_required_no_baseline:'重新建立完整备份',
  backup_failed:'任务未完成', backup_stopped_by_user:'任务已取消', backup_cancelled:'任务已停止',
  process_restarted:'任务已停止', check_cancelled:'任务已取消'
};
const taskPhases = Object.freeze({
  preparing:'正在准备备份', waiting_authorization:'等待手机授权', waiting_device:'等待手机响应',
  receiving:'正在接收手机数据', sending:'正在向手机发送数据', completed:'手机传输已结束，正在确认结果',
  local_waiting:'等待本地处理', local_scanning:'正在扫描本地备份', local_copying:'正在准备本地备份文件',
  local_verifying:'正在校验本地文件', local_completed:'本地准备已完成',
  local_failed:'任务未完成', local_cancelled:'任务已取消'
});
function readableSize(value) { let unit = 0; while (value >= 1024 && unit < 4) { value /= 1024; unit++; } return `${unit ? Number(value.toFixed(1)) : value} ${['B','KB','MB','GB','TB'][unit]}`; }
const progressCount = value => Number.isSafeInteger(value) && value >= 0 ? value : null;
const progressPercent = value => Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
const copyTerminal = phase => ['failed','stopped','interrupted','cancelled'].includes(phase);
const progressTerminal = phase => copyTerminal(phase) || ['succeeded','completed'].includes(phase);
const progressPhaseScope = phase => typeof phase !== 'string' ? 'unknown' : phase.startsWith('local_') ? 'local' :
  ['preparing','waiting_authorization','waiting_device','sending','receiving','completed'].includes(phase) ? 'phone' : 'unknown';
function transferProgress(value) {
  if (!object(value)) return null;
  const fields = ['received_bytes','sent_bytes','received_files','sent_files'];
  if (fields.some(key => progressCount(value[key]) === null)) return null;
  return Object.fromEntries(fields.map(key => [key,value[key]]));
}
function jobProgress(j, p, events, phase) {
  phase = typeof phase === 'string' ? phase : '';
  const hasProgress = p !== undefined && p !== null;
  // Phase-less updates belong to the last observed stage. A local/unknown stage
  // is a boundary: its earlier phone percentage must never leak into a new one.
  let eventScope = 'unknown', eventPercent = null, lastStage = '';
  for (const e of events) {
    if (typeof e.phase === 'string' && e.phase) {
      const scope = progressTerminal(e.phase) && eventScope !== 'unknown' ? eventScope : progressPhaseScope(e.phase);
      if (scope !== eventScope) eventPercent = null;
      eventScope = scope;
      if (!copyTerminal(e.phase.replace(/^local_/,''))) lastStage = e.phase;
    }
    if (eventScope === 'phone' && progressPercent(e.percent) !== null) eventPercent = e.percent;
  }
  const rawLocal = object(p?.local) ? p.local : null;
  const local = rawLocal ? {
    phase:typeof rawLocal.phase === 'string' ? rawLocal.phase : '',
    mode:typeof rawLocal.mode === 'string' ? rawLocal.mode : '',
    bytes:progressCount(rawLocal.bytes), files:progressCount(rawLocal.files), scannedFiles:progressCount(rawLocal.scanned_files),
    totalBytes:rawLocal.totals_known === true ? progressCount(rawLocal.total_bytes) : null,
    totalFiles:rawLocal.totals_known === true ? progressCount(rawLocal.total_files) : null,
    totalsKnown:rawLocal.totals_known === true, updatedAt:date(rawLocal.updated_at)
  } : null;
  const terminalScope = eventScope !== 'unknown' ? eventScope : progressPercent(p?.overall_percent) !== null ? 'phone' : 'unknown';
  const scope = j.operation === 'check' ? 'check' : local ? 'local' :
    progressTerminal(phase) && terminalScope !== 'unknown' ? terminalScope : progressPhaseScope(phase);
  const result = {scope, phase:typeof phase === 'string' ? phase : '', state:typeof p?.state === 'string' ? p.state : '',
    percent:null, currentBytes:null, currentTotalBytes:null, local:scope === 'check' ? null : local,
    lastActivityAt:date(hasProgress ? p.last_activity_at : j.last_activity_at)};
  if (scope !== 'check') {
    const saved = transferProgress(j.transfer), live = transferProgress(p?.transfer);
    const transfer = live && saved ? Object.fromEntries(Object.keys(live).map(key => [key,Math.max(saved[key],live[key])])) : live || saved;
    if (transfer) result.transfer = transfer;
    if (object(p?.transfer_rate)) {
      // NAS 已在生成状态时作废过期速度；这里不再拿浏览器时钟去比 NAS 时间戳，两边时间有偏差时速度会一直出不来。
      const raw=p.transfer_rate,timestamp=date(raw.timestamp);
      const fresh=scope==='phone'&&j.state==='running'&&p.state==='running'&&timestamp!==null;
      const rate=value=>fresh&&Number.isFinite(value)&&value>=0?value:null;
      result.transferRate={timestamp,receiveBytesPerSecond:rate(raw.receive_bytes_per_second),sendBytesPerSecond:rate(raw.send_bytes_per_second)};
    }
  }
  if (scope === 'local' && local) {
    // Failed/cancelled copy reports retain counters, but verification reports do
    // too. Only an observed copying stage permits the retained copy percentage.
    const localPhase = phase.startsWith('local_') ? phase.slice(6) : local.phase;
    const copying = local.phase === 'copying' || copyTerminal(local.phase) && lastStage === 'local_copying';
    if (copying && phase !== 'completed' && (localPhase === 'copying' || copyTerminal(localPhase))) {
      const overTotal = local.bytes !== null && local.totalBytes !== null && local.bytes > local.totalBytes ||
        local.files !== null && local.totalFiles !== null && local.files > local.totalFiles;
      const done = local.totalBytes === 0 ? local.files : local.bytes;
      const total = local.totalBytes === 0 ? local.totalFiles : local.totalBytes;
      if (!overTotal && done !== null && total !== null && total > 0 && done <= total) result.percent = done / total * 100;
    }
  } else if (scope === 'phone') {
    result.percent = hasProgress ? progressPercent(p.overall_percent) : eventPercent;
    if (hasProgress && ['receiving','sending'].includes(p.phase) && !progressTerminal(p.state) && !progressTerminal(j.state)) {
      result.currentBytes = progressCount(p.current_bytes);
      result.currentTotalBytes = progressCount(p.current_total_bytes);
    }
  }
  return result;
}
function jobLogs(events, message, formatMessage) {
  const logs = [];
  const isProgress = e => ['progress','phase_changed'].includes(e.code);
  const repeatable = e => isProgress(e) && !e.error_code &&
    !progressTerminal(typeof e.phase === 'string' ? e.phase.replace(/^local_/,'') : '');
  const transferStatus = e => isProgress(e) && !e.error_code &&
    ['receiving','waiting_device'].includes(e.phase) && e.percent === undefined && e.bytes === undefined;
  for (const e of events) {
    const phase = typeof e.phase === 'string' ? e.phase : '';
    const percent = progressPercent(e.percent), bytes = progressCount(e.bytes);
    const parts = [message(e.error_code || e.code)];
    if (own(taskPhases,phase)) {
      const label = formatMessage(taskPhases[phase]);
      if (isProgress(e) && !e.error_code) parts[0] = label;
      else parts.push(label);
    }
    if (e.code === 'mode_observed' && ['full','incremental'].includes(e.mode)) {
      parts.push(formatMessage(e.mode === 'full' ? '完整备份' : '增量备份'));
    }
    if (percent !== null) parts.push(`${percent}%`);
    // Persisted event bytes are CurrentBytes, never a task-wide received total.
    if (bytes) parts.push(`${formatMessage('本批数据')} ${readableSize(bytes)}`);
    const transfer = transferProgress(e.transfer);
    if (transfer?.received_bytes > 0) {
      parts.push(formatMessage('累计接收 {0}').replace('{0}', readableSize(transfer.received_bytes)), `${transfer.received_files.toLocaleString('en-US')} ${formatMessage('个文件')}`);
    }
    const entry = {at:date(e.at), message:parts.filter(Boolean).join(' · '), code:e.code, phase, percent, bytes, native:e};
    const previous = logs.at(-1);
    if (previous && transferStatus(e) && transferStatus(previous.native) &&
        JSON.stringify(transferProgress(previous.native.transfer)) === JSON.stringify(transfer) &&
        (previous.transferCycle === true || previous.phase !== phase)) {
      previous.transferCycle = true;
      previous.message = [formatMessage('手机数据传输（接收／等待）'),...parts.slice(1)].join(' · ');
      previous.repeat = (previous.repeat || 1) + 1;
      previous.lastAt = entry.at;
    } else if (previous && repeatable(e) && repeatable(previous.native) &&
        ['code','phase','percent','bytes'].every(key => previous.native[key] === e[key]) && previous.message === entry.message) {
      previous.repeat = (previous.repeat || 1) + 1;
      previous.lastAt = entry.at;
    } else logs.push(entry);
  }
  return logs;
}
export function backupDurationReference(job,history){
  const mode=value=>['full','incremental'].includes(value.observed_mode)?value.observed_mode:value.requested_mode==='full'?'full':'';
  if(job.operation==='check'||!activeStates.includes(job.state)||!['usb','network'].includes(job.transport)||!mode(job))return null;
  const started=Date.parse(job.started_at);
  const previous=history.filter(item=>item.id!==job.id&&item.udid===job.udid&&item.operation!=='check'&&
    item.state==='succeeded'&&(!item.history_state||['saved','not_enabled'].includes(item.history_state))&&
    item.transport===job.transport&&mode(item)===mode(job)&&date(item.started_at)&&date(item.completed_at)&&
    Date.parse(item.completed_at)>Date.parse(item.started_at)&&Date.parse(item.completed_at)<=started)
    .sort((a,b)=>Date.parse(b.completed_at)-Date.parse(a.completed_at))[0];
  return previous?{seconds:(Date.parse(previous.completed_at)-Date.parse(previous.started_at))/1000}:null;
}
function jobTask(j, device, events = [], formatMessage = value => value) {
  validID(j.id, jobPattern); validID(j.udid);
  const live = device?.udid === j.udid && device.backup_job_id === j.id ? device : null;
  const p = live?.backup_progress;
  let state = ({starting:'queued', running:'running', stopping:'cancelling', stopped:'cancelled'})[j.state] || j.state || 'unknown';
  if (state === 'succeeded' && ['pending','failed','uncertain','paused'].includes(j.history_state)) {
    state = j.history_state === 'failed' ? 'failed' : j.history_state === 'paused' ? 'paused' : j.history_state === 'pending' && live?.backing_up === true ? 'archiving' : 'unknown';
  }
  const sealing = device?.udid === j.udid && object(device.sealing_operation) && device.sealing_operation.job_id === j.id ? nativeSealing(device.sealing_operation) : null;
  if (sealing) state = ({paused:'paused', failed:'failed', data_suspect:'failed'})[sealing.state] || 'archiving';
  const last = events.at(-1);
  const nativePhase = p?.phase || events.findLast(e => e.phase)?.phase || '';
  const nativeProgress = jobProgress(j, p, events, nativePhase);
  const messageCode = live ? live.last_backup_message_code : j.message_code;
  const messageParams = live ? live.last_backup_message_params : j.params;
  const phase = ({preparing:'preflight',waiting_authorization:'connecting',waiting_device:'connecting',sending:'transferring',receiving:'transferring',
    completed:'verifying',local_waiting:'preflight',local_scanning:'checking',local_copying:'archiving',local_verifying:'verifying',local_completed:'verifying'})[nativePhase] || '';
  const failureCode = state === 'cancelled' ? '' : j.error_code || (['failed','unknown'].includes(state) ? sealing ? 'failed' : j.history_state : '');
  const message = code => formatMessage(typeof code === 'string' ? (own(taskMessages,code) ? taskMessages[code] : code) : '');
  return {
    id:j.id, deviceId:j.udid, deviceName:j.device_name || device?.name || j.udid,
    kind:j.operation === 'check' ? 'verifybackup' : 'backup', state, nativeState:j.state,
    transport:j.operation !== 'check' && ['usb','network'].includes(j.transport) ? j.transport : null,
    storageMode:live?.backup_storage_mode || j.backup_storage_mode || null,
    mode:j.requested_mode === 'auto' ? 'incremental' : j.requested_mode,
    observedMode:j.observed_mode || '', createdAt:date(j.started_at), finishedAt:date(j.completed_at),
    updatedAt:date(j.last_activity_at) || date(j.completed_at) || date(j.started_at),
    phase:state === 'succeeded' ? 'complete' : phase, nativePhase,
    nativeProgress, progress:nativeProgress.percent,
    progressScope:({phone:'operation',local:'phase',check:'backup_verification'})[nativeProgress.scope] || '',
    messageCode:typeof messageCode === 'string' ? messageCode : '', messageParams:object(messageParams) ? messageParams : {},
    backupId:j.history_committed === true && pointPattern.test(j.point_id || '') ? j.point_id : null,
    message:message(failureCode || last?.code), failure:failureCode ? {code:failureCode,message:message(failureCode)} : null,
    logs:jobLogs(events,message,formatMessage),
    canStop:j.operation !== 'check' && activeStates.includes(j.state), canResumeBackup:false,
    // History saving is only reported after the phone has handed over all of its data, so the
    // "keep the phone connected" notices must not be shown for this task.
    ...(sealing ? {sealing:sealing.state, devicePhaseCompletedAt:date(j.completed_at) || sealing.updatedAt || date(j.started_at) || null} : {}),
    native:j
  };
}

export function nativeRestoreTask(raw, formatMessage = value => value) {
  // Go omitempty omits an empty errorCode; explicit null/non-string values remain invalid.
  if (object(raw) && !own(raw,'errorCode')) raw = {...raw,errorCode:''};
  if (!object(raw) || !restoreTaskPattern.test(raw.id || '') || !udidPattern.test(raw.deviceId || '') ||
      !udidPattern.test(raw.sourceDeviceId || '') || !restoreBackupID(raw.backupId) ||
      raw.backupId.startsWith('latest:') && raw.backupId !== `latest:${raw.sourceDeviceId}` ||
      !['usb','network'].includes(raw.transport) || !['queued','running','succeeded','failed','interrupted'].includes(raw.state) ||
      !['preparing','validating','restoring','finished'].includes(raw.phase) || !date(raw.createdAt) || !date(raw.updatedAt) ||
      raw.finishedAt != null && raw.finishedAt !== '' && !date(raw.finishedAt) ||
      !['saved','error'].includes(raw.persistence) || typeof raw.deviceName !== 'string' || typeof raw.sourceDeviceName !== 'string' ||
      typeof raw.errorCode !== 'string' || ['failed','interrupted'].includes(raw.state) && !raw.errorCode.trim() ||
      raw.state === 'succeeded' && (raw.phase !== 'finished' || raw.errorCode) ||
      ['queued','running'].includes(raw.state) && (raw.phase === 'finished' || raw.finishedAt || raw.errorCode) ||
      ['doneBytes','totalBytes','doneFiles','totalFiles'].some(key => !fileCount(raw[key]))) invalidResponse('Invalid native restore task.');
  const steps = raw.steps ?? [], phone = raw.phone ?? null;
  if (!Array.isArray(steps) || steps.some(step => !object(step) || !['preparing','validating','restoring','finished'].includes(step.phase) || !date(step.at)) ||
      phone !== null && (!object(phone) || !Number.isFinite(phone.percent) || phone.percent < 0 || phone.percent > 100 || !fileCount(phone.sentBytes) || !date(phone.at))) invalidResponse('Invalid native restore task.');
  const phases = {preparing:'preparing',validating:'checking',restoring:'restoring',finished:raw.state === 'succeeded' ? 'complete' : 'finished'};
  const phase = phases[raw.phase];
  const labels = {preparing:'正在准备还原数据',validating:'正在校验还原数据',restoring:'正在还原手机，请留意手机提示',finished:'工具已完成，请在手机核对还原结果。'};
  const failed = ['failed','interrupted'].includes(raw.state);
  const message = formatMessage(failed ? '还原未完成；请先核对手机与任务状态，不会自动重跑。' : raw.state === 'queued' ? '等待执行' : labels[raw.phase]);
  // Counters describe only the complete NAS working copy, never phone transfer.
  const copying = raw.phase === 'preparing', running = raw.state === 'running';
  // 进度条只用实测值：复制阶段是 NAS 已复制的字节；还原阶段优先用已写入手机的字节数，
  // 工具还没报字节数时用手机自己报告的整体进度。
  const restoring = running && raw.phase === 'restoring' && phone !== null;
  const byBytes = restoring && phone.sentBytes > 0 && phone.sentBytes <= raw.totalBytes;
  const percent = !running ? null : copying ? (raw.totalBytes > 0 && raw.doneBytes <= raw.totalBytes ? raw.doneBytes * 100 / raw.totalBytes : null)
    : byBytes ? phone.sentBytes * 100 / raw.totalBytes : restoring ? phone.percent : null;
  // 失败任务里，结束前的最后一个阶段就是出问题的阶段。
  const stages = steps.length ? steps.map((step, index) => ({phase:phases[step.phase],startedAt:step.at,
    ...(steps[index + 1] ? {finishedAt:steps[index + 1].at} : {}),
    ...(failed && steps[index + 1]?.phase === 'finished' ? {outcome:'failed'} : {})})) : [{phase,message}];
  return {id:raw.id,kind:'restore',native:true,canStop:false,canResumeBackup:false,
    deviceId:raw.deviceId,deviceName:raw.deviceName,sourceDeviceId:raw.sourceDeviceId,sourceDeviceName:raw.sourceDeviceName,
    sourceName:raw.sourceDeviceName,backupId:raw.backupId,transport:raw.transport,state:raw.state,nativeState:raw.state,
    phase,nativePhase:raw.phase,createdAt:raw.createdAt,updatedAt:raw.updatedAt,finishedAt:date(raw.finishedAt),
    persistence:raw.persistence,progress:null,progressScope:'',message,
    warning:raw.persistence === 'error' ? formatMessage('还原任务记录保存失败，重启后记录可能不完整；请勿重复提交。') : '',
    failure:failed ? {code:raw.errorCode,message} : null,
    stages,logs:[],
    nativeProgress:{scope:copying ? 'local' : 'restore',phase:raw.phase,percent,lastActivityAt:raw.updatedAt,
      startedAt:steps.findLast(step => step.phase === raw.phase)?.at || '',measuredAt:copying ? raw.updatedAt : phone?.at || '',
      sent:restoring && phone.sentBytes > 0 ? {bytes:phone.sentBytes,totalBytes:raw.totalBytes,measured:byBytes} : null,
      local:copying ? {phase:'copying',bytes:raw.doneBytes,totalBytes:raw.totalBytes,files:raw.doneFiles,totalFiles:raw.totalFiles,totalsKnown:true} : null}};
}

export function createNativeAPI({fetch: fetchImpl = globalThis.fetch, origin = globalThis.location?.origin,
  getCookie = () => globalThis.document?.cookie || '', setCookie = value => { globalThis.document.cookie = value; },
  formatMessage = message => message, defaultLocale = 'en'} = {}) {
  const base = new URL('/api/', origin);
  if (!['http:', 'https:'].includes(base.protocol) || base.username || base.password) throw new TypeError('HTTP(S) origin required');
  let csrf = '', knownBackups = new Map(), knownDevices = [];
  const restoreConfirmations = new Map(); // Ephemeral preflight metadata; never passwords.
  const setCSRF = value => {
    if (csrf !== value) { restoreConfirmations.clear(); knownBackups.clear(); knownDevices = []; }
    csrf = typeof value === 'string' ? value : '';
  };
  const endpoint = path => {
    if (typeof path !== 'string' || !path || /^[/.\\]/.test(path) || /[\\#\u0000-\u0020]/.test(path)) throw new APIError('Invalid request path.', 400);
    const url = new URL(path, base);
    if (url.origin !== base.origin || !url.pathname.startsWith(base.pathname) || url.username || url.password || url.hash) throw new APIError('Invalid request path.', 400);
    let parts;
    try { parts = url.pathname.slice(base.pathname.length).split('/').map(decodeURIComponent); }
    catch { throw new APIError('Invalid request path.', 400); }
    if (parts.some(p => !p || p === '.' || p === '..' || /[/\\\u0000-\u0020]/.test(p))) throw new APIError('Invalid request path.', 400);
    // URL normalizes dot segments; reject them before normalization as well.
    if (path.split('?')[0].split('/').some(p => /^(?:\.|%2e){1,2}$/i.test(p))) throw new APIError('Invalid request path.', 400);
    return {url, parts};
  };
  async function request(path, options, method = 'GET', body, responsePolicy = null) {
    const {url} = endpoint(path);
    if (method !== 'GET' && !csrf) throw new APIError('Read the authenticated native session before changing state.', 403, {code:'csrf_required'});
    const response = await fetchImpl(url.href, {
      method, mode:'same-origin', credentials:'same-origin', redirect:'error', cache:'no-store', signal:options.signal,
      keepalive:options.keepalive === true, headers:{Accept:'application/json', ...(method !== 'GET' ? {'Content-Type':'application/json','X-IPhoneBackup-CSRF':csrf} : {})},
      ...(body === undefined ? {} : {body:JSON.stringify(body)})
    });
    let text;
    if (response.ok && responsePolicy?.maxBytes) {
      const limit = responsePolicy.maxBytes;
      if (!response.body || Number(response.headers.get('content-length')) > limit) {
        try { await response.body?.cancel(); } catch {}
        invalidResponse('Backup album response exceeds its byte budget.');
      }
      const reader = response.body.getReader(), decoder = new TextDecoder();
      let size = 0; text = '';
      try {
        while (true) {
          const {done,value} = await reader.read();
          if (done) { text += decoder.decode(); break; }
          size += value.byteLength;
          if (size > limit) invalidResponse('Backup album response exceeds its byte budget.');
          text += decoder.decode(value,{stream:true});
        }
      } finally {
        try { await reader.cancel(); } catch {}
        reader.releaseLock();
      }
    } else text = await response.text();
    let payload;
    try { payload = JSON.parse(text); } catch {
      if (!response.ok) throw new APIError(formatMessage(`Native request failed (${response.status}).`), response.status);
      invalidResponse();
    }
    if (!object(payload)) {
      if (!response.ok) throw new APIError(formatMessage(`Native request failed (${response.status}).`), response.status);
      invalidResponse();
    }
    if (!response.ok || payload.error === true || typeof payload.error === 'string' && payload.error || payload.ok === false) {
      throw new APIError(formatMessage(typeof payload.error === 'string' ? payload.error : payload.reason || payload.wifi_state || `Native request failed (${response.status}).`),
        response.ok ? 409 : response.status, {...payload, code:payload.code || payload.error_code || payload.wifi_state || ''});
    }
    if (responsePolicy?.stateStatuses && (typeof payload.state !== 'string' || !own(responsePolicy.stateStatuses,payload.state) ||
        response.status !== responsePolicy.stateStatuses[payload.state])) invalidResponse('Invalid native response state/status.');
    return payload;
  }
  const snapshot = async options => {
    const s = await request('status', options); knownDevices = list(s.devices); return s;
  };
  const queryFields = (url, keys) => {
    for (const key of url.searchParams.keys()) if (!keys.includes(key) || url.searchParams.getAll(key).length !== 1) unsupported(`query: ${key}`);
  };
  async function session(options) {
    const s = await request('webui-session', options);
    if (s.authenticated !== true || !object(s.user) || typeof s.user.id !== 'string' || !s.user.id) throw new APIError('Native administrator is not authenticated.', 401);
    if (typeof s.csrf !== 'string' || !s.csrf || s.mode !== 'native') invalidResponse();
    setCSRF(s.csrf);
    return {...s, unsupportedOperations:[...unsupportedOperations]};
  }
  // Volume details are optional evidence from the NAS; anything malformed is dropped rather than shown.
  function shareVolume(v) {
    if (!object(v) || typeof v.id !== 'string' || !v.id) return null;
    const name = typeof v.name === 'string' ? v.name : '';
    const disks = Array.isArray(v.disks) ? v.disks.filter(d => typeof d === 'string' && d) : [];
    if (!name && !disks.length) return null;
    const size = n => Number.isSafeInteger(n) && n > 0 ? n : 0;
    const mediaType = ['ssd','hdd','mixed'].includes(v.media_type) ? v.media_type : '';
    return {id:v.id, name, disks, mediaType, totalBytes:size(v.total_bytes), freeBytes:size(v.free_bytes)};
  }
  const roots = async options => list((await request('directories', options)).directories).map(d => {
    if (typeof d.path !== 'string' || !d.path) invalidResponse();
    const volume = shareVolume(d.volume);
    // These are server-authorized candidate roots, not a measured write test.
    return {id:d.path, label:d.path, name:d.name, displayLabel:typeof d.name === 'string' && d.name ? d.name : d.path, writable:true, writeAccessVerified:false, ...(volume ? {volume} : {})};
  });
  const normalizePath = path => String(path).replaceAll('\\','/').replace(/\/$/, '');
  function relativePath(path) {
    if (typeof path !== 'string' || /[\\\u0000-\u001f]/.test(path) || path.startsWith('/') || path.split('/').some(p => p === '..' || p === '.') || /^[a-z]:/i.test(path)) throw new APIError('Invalid relative directory.', 400);
    return path.replace(/\/$/, '');
  }
  async function directory(rootID, relative, options) {
    const root = (await roots(options)).find(r => r.id === rootID);
    if (!root) throw new APIError('Directory root is no longer available.', 409, {code:'directory_unavailable'});
    const path = relativePath(relative);
    return normalizePath(root.id) + (path ? '/' + path : '');
  }
  function connectionMode(value) {
    if (value === undefined || value === null || value === '') return 'auto';
    if (!['auto','usb','network'].includes(value)) throw new APIError(formatMessage('连接方式无效，请重新读取设置。'),400,{code:'invalid_connection_mode'});
    return value;
  }
  function settings(cfg, directories) {
    const path = normalizePath(cfg.backup_directory || '');
    const root = directories.filter(r => path === normalizePath(r.id) || path.startsWith(normalizePath(r.id) + '/')).sort((a,b) => b.id.length - a.id.length)[0];
    return {
      storage:path ? {rootId:root?.id || null, relativePath:root ? path.slice(normalizePath(root.id).length).replace(/^\//,'') : '', label:cfg.backup_directory, nativePath:cfg.backup_directory, displayLabel:root ? [root.volume?.name, root.displayLabel + path.slice(normalizePath(root.id).length)].filter(Boolean).join(' / ') : cfg.backup_directory} : null,
      backupPolicy:cfg.history?.enabled === true ? 'history' : 'latest', retention:cfg.history?.count,
      restoreEnabled:cfg.restore_enabled === true, connectionMode:connectionMode(cfg.connection_mode),
      manualMinBattery:integerInRange(cfg.manual_min_battery_level,0,100) ? cfg.manual_min_battery_level : null,
      schedule:{enabled:cfg.auto_backup_enabled === true, transport:'auto', windowMinutes:null, lastBackupAt:date(cfg.last_backup),
        native:{startTime:cfg.start_time,endTime:cfg.end_time,intervalHours:cfg.backup_interval,minBatteryLevel:cfg.min_battery_level,onlyWhenCharging:cfg.only_when_charging}},
      // Adapter support only; current admission is decided by the native backend.
      native:{historyPolicyPending:cfg.history_policy_pending === true, scheduleEditable:true, historyPolicyEditable:true,...(typeof cfg.portable_config_error==='string'&&cfg.portable_config_error?{portableConfigError:cfg.portable_config_error}:{})}
    };
  }
  async function loadSettings(id, options) {
    const cfg = await request(`webui-config/${validID(id)}`, options);
    return settings(cfg, await roots(options));
  }
  async function saveSettings(id, body, options) {
    fields(body, ['storage','backupPolicy','retention','schedule','restoreEnabled','connectionMode','manualMinBattery']);
    // Validate before any I/O; this is a device policy, never scheduler transport.
    const mode = own(body,'connectionMode') ? connectionMode(body.connectionMode) : undefined;
    // Only history and storage fields are compared with the stored settings.
    const previous = own(body,'backupPolicy') || own(body,'retention') || own(body,'storage') ? await loadSettings(id, options) : null;
    if (own(body,'backupPolicy') && body.backupPolicy !== previous.backupPolicy || own(body,'retention') && body.retention !== previous.retention) unsupported('history policy changes require the native preview/confirmation workflow');
    const update = {};
    if (mode !== undefined) update.connection_mode = mode;
    if (own(body,'restoreEnabled')) {
      if (typeof body.restoreEnabled !== 'boolean') throw new APIError('Invalid restore enabled value.',400);
      update.restore_enabled = body.restoreEnabled;
    }
    if (own(body,'manualMinBattery')) {
      if (!integerInRange(body.manualMinBattery,0,100)) throw new APIError('Invalid manual battery level.',400);
      update.manual_min_battery_level = body.manualMinBattery;
    }
    if (own(body,'schedule')) {
      const s = fields(body.schedule, ['enabled','transport','windowMinutes','native']);
      if (own(s,'transport') && s.transport !== 'auto' || own(s,'windowMinutes') && s.windowMinutes !== null) unsupported('schedule transport/window cannot represent the native scheduler');
      if (own(s,'native')) {
        fields(s.native, Object.keys(nativeScheduleFields));
        for (const [key,value] of Object.entries(s.native)) {
          const [field,validate] = nativeScheduleFields[key];
          if (!validate(value)) throw new APIError(`Invalid native schedule field: ${key}.`,400);
          update[field] = value;
        }
      }
      if (own(s,'enabled')) {
        if (typeof s.enabled !== 'boolean') throw new APIError('Invalid schedule enabled value.', 400);
        update.auto_backup_enabled = s.enabled;
      }
    }
    if (own(body,'storage')) {
      fields(body.storage, ['rootId','relativePath','label','nativePath','displayLabel']);
      let target;
      if (!body.storage.rootId && body.storage.nativePath === previous.storage?.nativePath && body.storage.relativePath === '') target = body.storage.nativePath;
      else target = await directory(body.storage.rootId, body.storage.relativePath, options);
      if (own(body.storage,'nativePath') && normalizePath(body.storage.nativePath) !== normalizePath(target)) throw new APIError('Conflicting storage paths.', 400);
      // label is presentation only. The root/path pair is validated by Go again.
      update.backup_directory = target;
      // Go places a newly chosen location in the device's own folder: name plus ID ending.
      update.device_folder = true;
    }
    if (own(update,'backup_directory')) await request('check-dir', options, 'POST', {path:update.backup_directory});
    await request(`save-config/${validID(id)}`, options, 'POST', update);
    const saved = await loadSettings(id, options);
    if (mode !== undefined && saved.connectionMode !== mode) throw new APIError(formatMessage('连接方式保存后未能确认，请重新读取设置；不要重复提交。'),409,{code:'connection_mode_unconfirmed'});
    return saved;
  }
  // Real disk usage counts hard-linked files once; it is only trusted when the server finished the scan.
  const usageBytes = value => Number.isSafeInteger(value) && value >= 0;
  const pointUsage = p => {
    if (p.usage_known !== true) return null;
    if (!usageBytes(p.allocated_bytes) || !usageBytes(p.added_bytes) || !usageBytes(p.exclusive_bytes)) invalidResponse('Invalid history point usage.');
    return {allocated:p.allocated_bytes, added:p.added_bytes, exclusive:p.exclusive_bytes};
  };
  const historyUsageSummary = summary => {
    const state = ['ready','computing','unavailable'].includes(summary.usage_state) ? summary.usage_state : 'unavailable';
    if (state === 'ready' && !usageBytes(summary.allocated_bytes)) invalidResponse('Invalid history usage total.');
    return {state, allocatedBytes:state === 'ready' ? summary.allocated_bytes : null};
  };
  // Only a finished check of the bytes still on disk is evidence; a stale or running one is not.
  const checkEvidence = c => object(c) && ['passed','issues'].includes(c.state) && c.freshness !== 'stale'
    ? {state:c.state, manifestComplete:c.manifest_complete === true, reason:typeof c.reason === 'string' ? c.reason : ''} : null;
  async function historyFor(d, options) {
    const points = [], offsets = new Set(); let offset = 0, summary;
    do {
      if (offsets.has(offset)) invalidResponse('History pagination did not advance.');
      offsets.add(offset);
      const page = await request(`backup-history/${validID(d.udid)}?offset=${offset}`, options);
      if (page.unavailable_stores?.length) throw new APIError('Some backup history stores are unavailable; the list is incomplete.', 503, {code:'history_unavailable', stores:page.unavailable_stores});
      if (!summary) summary = page;
      if (page.total !== summary.total) throw new APIError('Backup history changed while paging; refresh the list.', 409, {code:'history_changed'});
      points.push(...list(page.points));
      if (!Number.isSafeInteger(page.next_offset) || page.next_offset < 0) invalidResponse();
      offset = page.next_offset;
    } while (offset);
    const unique = [...new Map(points.map(p => [p.id,p])).values()];
    if (unique.length !== summary.total) throw new APIError('Backup history changed while paging; refresh the list.', 409, {code:'history_changed'});
    const historyUsage = historyUsageSummary(summary);
    const items = unique.map(p => {
      validID(p.id, pointPattern);
      const current = summary.current_source?.kind === 'point' && summary.current_source.point_id === p.id;
      return {id:p.id, deviceId:d.udid, deviceName:d.name, productType:d.device_type || '',
        createdAt:p.completion_unknown === true ? null : date(p.completed_at), committedAt:date(p.committed_at),
        size:p.bytes_known === true ? p.bytes : null, usage:pointUsage(p), historyUsage, encrypted:p.encryption === 'encrypted' ? true : p.encryption === 'unencrypted' ? false : null,
        status:p.state === 'normal' ? 'available' : 'unavailable',
        canDelete:p.can_delete === true && p.in_use === false && Number.isSafeInteger(p.revision) && p.revision >= 0 && typeof p.store_id === 'string' && pointPattern.test(p.store_id),
        locationAvailable:p.state === 'normal' && (!current || summary.current_source.available === true), current,
        backupPolicy:summary.policy?.enabled === true ? 'history' : 'latest',
        // A point is real, but index/check evidence is NOT parsed content.
        contentAvailable:false, restoreAvailable:p.state === 'normal' && (!current || summary.current_source.available === true), migrationAvailable:false,
        check:checkEvidence(p.review) || checkEvidence(p.check),
        native:{source:{kind:'point',point_id:p.id,store_id:p.store_id},point:p}};
    });
    if (summary.current_source?.kind === 'current' && summary.current_source.available === true) {
      items.push({id:`latest:${d.udid}`,deviceId:d.udid,deviceName:d.name,productType:d.device_type || '',
        createdAt:date(d.last_backup_at),size:null,usage:null,historyUsage,encrypted:null,current:true,status:'available',locationAvailable:true,canDelete:summary.current_source.can_delete === true,
        backupPolicy:summary.policy?.enabled === true ? 'history' : 'latest',contentAvailable:false,restoreAvailable:true,
        migrationAvailable:false,check:checkEvidence(d.backup_check) || checkEvidence(d.backup_check?.last_completed),native:{source:summary.current_source}});
    }
    return items;
  }
  async function backups(options) {
    const s = await snapshot(options), missing = [], unreadable = [], partial = options.partial === true;
    const grouped = await Promise.all(s.devices.map(async d => {
      // A store that is busy with a long task answers late; with `partial` it must not hold back the other devices.
      const own = partial ? new AbortController() : null, stop = () => own.abort();
      let timer;
      if (own) { options.signal?.addEventListener('abort',stop,{once:true}); if (options.signal?.aborted) stop(); timer = setTimeout(stop,10000); }
      try { return await historyFor(d, own ? {...options, signal:own.signal} : options); }
      catch (error) {
        if (error.status === 404) { missing.push(d.udid); return []; }
        if (!own || options.signal?.aborted || error.status === 401 || error.status === 403 && error.code === 'account_identity_changed') throw error;
        unreadable.push(d.udid); return [];
      } finally { if (own) { clearTimeout(timer); options.signal?.removeEventListener('abort',stop); } }
    }));
    const items = grouped.flat();
    knownBackups = new Map(items.map(item => [item.id,item]));
    return partial ? {items, devicesWithoutHistory:missing, unreadableDevices:unreadable} : {items, devicesWithoutHistory:missing};
  }
  function restoreSelection(body, preview) {
    fields(body, ['backupId','targetDeviceId','transport','setupUSB',...(preview ? ['findMyReviewed'] : ['backupBytes'])]);
    validID(body.targetDeviceId);
    if (!restoreBackupID(body.backupId) || !['usb','network'].includes(body.transport) || body.setupUSB !== false || preview && body.findMyReviewed !== true)
      throw new APIError(formatMessage('请核对来源、目标和连接方式；本轮仅支持已完成设置且已配对的设备。'),400,{code:'restore_selection_invalid'});
    const source = knownBackups.get(body.backupId);
    if (!source || source.restoreAvailable !== true || source.locationAvailable === false)
      throw new APIError(formatMessage('备份来源不可用，请刷新备份列表后重新选择。'),409,{code:'restore_source_unavailable'});
    return source;
  }
  function restoreSpace(body, source) {
    const target = knownDevices.find(d => d.udid === body.targetDeviceId)?.details;
    const backupBytes = progressCount(source.size) ?? progressCount(body.backupBytes), capacityBytes = progressCount(target?.storage_total), freeBytes = progressCount(target?.storage_available);
    const status = !capacityBytes ? 'capacity_unknown' : backupBytes === null ? 'unknown' : backupBytes > capacityBytes ? 'capacity_insufficient' :
      freeBytes === null || freeBytes > capacityBytes ? 'unknown' : backupBytes > freeBytes ? 'low' : 'ok';
    return {status,backupBytes,capacityBytes,freeBytes,estimated:true};
  }
  async function restorePreview(body, options) {
    const source = restoreSelection(body,true);
    const result = await request('restore-preview',options,'POST',{...body,sourceDeviceId:source.deviceId});
    if (typeof result.confirmation !== 'string' || !result.confirmation.trim() || result.transport !== body.transport ||
        typeof result.encrypted !== 'boolean' || typeof result.sourceVersion !== 'string' || typeof result.targetVersion !== 'string' ||
        !date(result.expiresAt) || Date.parse(result.expiresAt) <= Date.now() || !object(result.space) ||
        !['ok','low','capacity_insufficient','capacity_unknown','unknown'].includes(result.space.status) ||
        ['backupBytes','capacityBytes','freeBytes'].some(key => result.space[key] !== null && !fileCount(result.space[key]))) invalidResponse('Invalid native restore preview.');
    for (const [token,value] of restoreConfirmations) if (Date.parse(value.expiresAt) <= Date.now()) restoreConfirmations.delete(token);
    restoreConfirmations.set(result.confirmation,{...result,backupId:body.backupId,sourceDeviceId:source.deviceId,targetDeviceId:body.targetDeviceId});
    while (restoreConfirmations.size > 128) restoreConfirmations.delete(restoreConfirmations.keys().next().value);
    return result;
  }
  async function startRestore(body, options) {
    fields(body,['confirmation','confirm','password','acceptLowSpace']);
    const preview = restoreConfirmations.get(body.confirmation);
    if (body.confirm !== true || !preview || Date.parse(preview.expiresAt) <= Date.now())
      throw new APIError(formatMessage('还原确认无效或已过期，请重新核对并预检。'),409,{code:'restore_confirmation_invalid'});
    if (typeof body.password !== 'string' || own(body,'acceptLowSpace') && typeof body.acceptLowSpace !== 'boolean') throw new APIError('Invalid restore start fields.',400,{code:'restore_selection_invalid'});
    if (preview.encrypted && !body.password) throw new APIError(formatMessage('预检发现这份备份已加密，请填写苹果备份密码后重新开始。'),400,{code:'restore_password_required'});
    if (preview.space.status === 'capacity_insufficient') throw new APIError(formatMessage('目标设备总容量不足，无法开始还原。'),409,{code:'restore_capacity_insufficient'});
    if (preview.space.status === 'low' && body.acceptLowSpace !== true) throw new APIError(formatMessage('请确认空间不足风险后再还原。'),409,{code:'restore_low_space'});
    const task = nativeRestoreTask(await request('restore-start',options,'POST',body),formatMessage);
    if (task.backupId !== preview.backupId || task.sourceDeviceId !== preview.sourceDeviceId || task.deviceId !== preview.targetDeviceId || task.transport !== preview.transport) invalidResponse('Restore task did not match the confirmed selection.');
    return task;
  }
  async function restoreDetail(id, options) {
    validID(id,restoreTaskPattern);
    const task = nativeRestoreTask(await request(`restore-task/${id}`,options),formatMessage);
    if (task.id !== id) invalidResponse('Restore task identifier mismatch.');
    return task;
  }
  const recentJobHistory=new Map();
  async function jobDetail(id, options, s) {
    validID(id, jobPattern);
    let after = 0, summary, truncated = false; const events = [], seen = new Set();
    do {
      if (seen.has(after)) invalidResponse('Task event pagination did not advance.');
      seen.add(after);
      const page = await request(`backup-job/${id}/events?after=${after}&limit=500`, options);
      if (!object(page.job) || page.job.id !== id) invalidResponse();
      summary = page.job; events.push(...list(page.events)); truncated ||= page.truncated === true;
      if (!page.has_more) break;
      if (!Number.isSafeInteger(page.next_cursor) || page.next_cursor <= after) invalidResponse();
      after = page.next_cursor;
    } while (true);
    const task = jobTask(summary, s?.devices.find(d => d.udid === summary.udid), events, formatMessage);
    task.durationReference=backupDurationReference(summary,recentJobHistory.get(summary.udid)||[]);
    task.logsTruncated = truncated; return task;
  }
  async function jobs(options, live = false, detail) {
    const s = await snapshot(options), recording = {};
    const grouped = await Promise.all(s.devices.map(async d => {
      const jobs = [], seen = new Set(); let cursor = '';
      do {
        if (seen.has(cursor)) invalidResponse('Task pagination did not advance.');
        seen.add(cursor);
        const page = await request(`backup-jobs/${validID(d.udid)}${cursor ? '?cursor=' + encodeURIComponent(cursor) : ''}`, options);
        recording[d.udid] = page.recording_status;
        if (page.recording_status === 'unavailable') throw new APIError('Backup task recording is unavailable.', 503, {code:'records_unavailable'});
        jobs.push(...list(page.jobs));
        if (!page.has_more || live) break;
        if (typeof page.next_cursor !== 'string' || !page.next_cursor) invalidResponse();
        cursor = page.next_cursor;
      } while (true);
      recentJobHistory.set(d.udid,jobs);
      return jobs.map(j=>({...jobTask(j,d,[],formatMessage),durationReference:backupDurationReference(j,jobs)}));
    }));
    const mapped = new Map(grouped.flat().map(j => [j.id,j]));
    // An active job can be older than the first history page.
    for (const d of s.devices) if (d.backup_job_id && d.backing_up === true && !mapped.has(d.backup_job_id)) {
      const task = await jobDetail(d.backup_job_id, options, s); mapped.set(task.id,task);
    }
    // A failed restore read is an error, not an empty restore history.
    const restores = await request('restore-tasks',options);
    if (!['available','partial'].includes(restores.recording_status)) invalidResponse('Invalid restore recording status.');
    for (const raw of list(restores.items)) {
      const task = nativeRestoreTask(raw,formatMessage);
      if (mapped.has(task.id)) invalidResponse('Duplicate restore task.');
      mapped.set(task.id,task);
    }
    recording.restore = restores.recording_status;
    if (detail) {
      const task = restoreTaskPattern.test(detail) ? await restoreDetail(detail,options) : await jobDetail(detail, options, s);
      mapped.set(task.id,task);
    }
    return {items:[...mapped.values()].sort(taskOrder), recording, recording_status:restores.recording_status, policies:s.devices.map(nativePolicy).filter(Boolean)};
  }
  const taskOrder = (a,b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0) || b.id.localeCompare(a.id);
  function taskPage(data, url) {
    const raw = url.searchParams.get('limit') || '100';
    if (!/^\d+$/.test(raw) || +raw < 1 || +raw > 100) throw new APIError('Task page limit must be 1–100.',400);
    let filtered = data.items, upper = filtered[0] ? {id:filtered[0].id,createdAt:filtered[0].createdAt} : null;
    const before = url.searchParams.get('before');
    if (before) {
      let cursor;
      try { cursor = JSON.parse(before); } catch { throw new APIError('Invalid task cursor.',400); }
      if (cursor?.v !== 1 || !date(cursor.upper?.createdAt) || !date(cursor.before?.createdAt) || !taskID(cursor.upper?.id) || !taskID(cursor.before?.id)) throw new APIError('Invalid task cursor.',400);
      upper = cursor.upper;
      filtered = filtered.filter(j => taskOrder(j,upper) >= 0 && taskOrder(j,cursor.before) > 0);
    }
    const items = filtered.slice(0,+raw), hasMore = filtered.length > items.length;
    const last = items.at(-1);
    return {...data,items,hasMore,nextCursor:hasMore ? JSON.stringify({v:1,upper,before:{id:last.id,createdAt:last.createdAt}}) : ''};
  }
  async function backupFiles(url, opts, udid, pointID = null) {
    validID(udid);
    if (pointID !== null) validID(pointID,pointPattern);
    queryFields(url, ['category','q','offset','revision','scope','app','dir','cursor']);
    if (opts.method !== 'GET') unsupported(`${opts.method} backup files`);
    const category = url.searchParams.get('category') ?? 'all', q = url.searchParams.get('q') ?? '';
    const rawOffset = url.searchParams.get('offset') ?? '0', revision = url.searchParams.get('revision');
    const scope = url.searchParams.get('scope') ?? '', app = url.searchParams.get('app'), rawDir = url.searchParams.get('dir');
    const album = scope === 'album', cursor = url.searchParams.get('cursor');
    const dir = app === null ? '' : rawDir ?? 'Documents';
    if (!fileCategories.includes(category) || /[\u0000-\u0009\u000b\u000c\u000e-\u001f\u007f]/.test(q) || new TextEncoder().encode(q).length > 1024 ||
        !/^(?:0|[1-9]\d*)$/.test(rawOffset) || !fileCount(Number(rawOffset)) || Number(rawOffset) > 1000000000 ||
        revision !== null && !(album && revision === '') && !fingerprintPattern.test(revision) || !['','album','apps'].includes(scope) ||
        cursor !== null && (!album || cursor !== '' && !fileIDPattern.test(cursor)) ||
        album && (cursor && !revision || Number(rawOffset) > 0 && !cursor) ||
        (app !== null || rawDir !== null) && scope !== 'apps' || rawDir !== null && app === null || scope === 'apps' && category !== 'all' ||
        app !== null && (!liveAppID(app) || !backupAppDir(dir))) throw new APIError('Invalid backup file query.',400,{code:'invalid_query'});
    const offset = Number(rawOffset), params = new URLSearchParams({udid,category,q,offset:String(offset)});
    if (revision !== null) params.set('revision',revision);
    if (cursor !== null) params.set('cursor',cursor);
    if (scope) params.set('scope',scope);
    if (app !== null) { params.set('app',app); params.set('dir',dir); }
    const listing = scope === 'apps' && app === null, browsing = scope === 'apps' && app !== null;
    const currentBackup = pointID === null, path = currentBackup ? 'backup-current' : `backup-point/${pointID}`;
    const result = await request(`${path}/files?${params}`,opts,'GET',undefined,
      album || scope === 'apps' ? {maxBytes:1024 ** 2,stateStatuses:{loading:202,ready:200}} : null);
    if (!object(result) || result.point_id !== (currentBackup ? '' : pointID) || result.udid !== udid ||
        (currentBackup ? result.store_id !== '' : typeof result.store_id !== 'string' || !pointPattern.test(result.store_id)) ||
        result.category !== category || result.q !== q || result.offset !== offset || (result.scope ?? '') !== scope ||
        typeof result.revision !== 'string') invalidResponse('Invalid backup file page.');
    if (album && result.state === 'loading') {
      if (result.revision !== '' && !fingerprintPattern.test(result.revision) || !fileCount(result.scanned) ||
          ['entries','categories','total','total_known','has_more','next_cursor','next_offset'].some(key => own(result,key))) invalidResponse('Invalid backup album loading state.');
      if (revision && result.revision && result.revision !== revision) throw new APIError('Backup changed while paging; refresh the list.',409,{code:currentBackup ? 'current_changed' : 'history_changed'});
      return {state:'loading',point_id:result.point_id,store_id:result.store_id,udid,category,q,scope,offset,revision:result.revision,scanned:result.scanned};
    }
    if (scope === 'apps' && result.state === 'loading') {
      if (result.app !== (app ?? '') || result.dir !== dir || result.revision !== '' && !fingerprintPattern.test(result.revision) || !fileCount(result.scanned) ||
          ['entries','apps','folders','categories','total','next_offset','has_more','total_known','next_cursor','folders_truncated'].some(key => own(result,key))) invalidResponse('Invalid backup apps loading state.');
      if (revision && result.revision && result.revision !== revision) throw new APIError('Backup changed while paging; refresh the list.',409,{code:currentBackup ? 'current_changed' : 'history_changed'});
      return {state:'loading',point_id:result.point_id,store_id:result.store_id,udid,category,q,scope,app:app ?? '',dir,offset,revision:result.revision,scanned:result.scanned};
    }
    if (!fingerprintPattern.test(result.revision) || !fileCount(result.total) || !fileCount(result.next_offset) ||
        !Array.isArray(result.categories) || result.categories.length !== (album ? 0 : fileCategories.length) ||
        !Array.isArray(result.entries) || result.entries.length > 100 ||
        scope === 'apps' && (result.app !== (app ?? '') || result.dir !== dir || !Array.isArray(result.apps) || result.apps.length > 100 ||
          !Array.isArray(result.folders) || result.folders.length > 1000 || typeof result.folders_truncated !== 'boolean')) invalidResponse('Invalid backup file page.');
    const counts = new Map();
    if (album) {
      // Album totals count only displayed entries; no full-library counts are invented.
      // The cursor is a raw-file scan boundary and can advance without displaying an entry.
      const end = offset + result.entries.length;
      if (result.state !== 'ready' || !fileCount(end) || result.total !== end || typeof result.has_more !== 'boolean' ||
          result.total_known !== !result.has_more || result.next_offset !== (result.has_more ? end : 0) ||
          typeof result.next_cursor !== 'string' ||
          (result.has_more ? !fileIDPattern.test(result.next_cursor) || result.next_cursor <= (cursor ?? '') : result.next_cursor !== '')) invalidResponse('Invalid backup album pagination.');
    } else {
      for (const item of result.categories) {
        if (!object(item) || !fileCategories.includes(item.id) || counts.has(item.id) || !fileCount(item.count)) invalidResponse('Invalid backup file categories.');
        counts.set(item.id,item.count);
      }
      const sum = fileCategories.slice(1).reduce((n,key) => n + counts.get(key),0);
      const pageLength = listing ? result.apps.length : result.entries.length;
      if (!fileCount(sum) || sum !== counts.get('all') || !listing && result.total > counts.get(category) ||
          scope !== 'apps' && q === '' && result.total !== counts.get(category) ||
          listing && (sum !== 0 || result.entries.length || result.folders.length || result.folders_truncated) || browsing && result.apps.length ||
          pageLength > Math.max(0,result.total - offset)) invalidResponse('Invalid backup file counts.');
      const end = offset + pageLength;
      if (!fileCount(end) || result.next_offset !== (end < result.total ? end : 0) ||
          end < result.total && !pageLength) invalidResponse('Invalid backup file pagination.');
    }
    if (revision !== null && !(album && revision === '') && result.revision !== revision) throw new APIError('Backup changed while paging; refresh the list.',409,{code:currentBackup ? 'current_changed' : 'history_changed'});
    const seen = new Set(), pageCounts = new Map();
    let previousFileID = cursor ?? '';
    const fileURL = (fileID, inline = false) => currentBackup ? nativeCurrentFileURL(udid,result.revision,fileID,inline) : nativeHistoryFileURL(pointID,udid,result.revision,fileID,inline);
    const entries = result.entries.map(entry => {
      if (!object(entry) || typeof entry.file_id !== 'string' || !fileIDPattern.test(entry.file_id) || seen.has(entry.file_id) ||
          entry.flags !== 1 || !fileCategories.slice(1).includes(entry.category) || category !== 'all' && entry.category !== category ||
          typeof entry.domain !== 'string' || !entry.domain || /[/\\\u0000-\u001f\u007f]/.test(entry.domain) || ['.','..'].includes(entry.domain) ||
          !manifestPath(entry.relative_path) ||
          album && (entry.file_id <= previousFileID || result.has_more && entry.file_id > result.next_cursor ||
            entry.domain !== 'CameraRollDomain' || !entry.relative_path.startsWith('Media/DCIM/') || entry.category !== backupAlbumCategory(entry.relative_path)) ||
          browsing && (entry.domain !== `AppDomain-${app}` || !entry.relative_path.startsWith(`${dir}/`) ||
            q === '' && entry.relative_path.slice(dir.length + 1).includes('/'))) invalidResponse('Invalid backup file entry.');
      seen.add(entry.file_id); previousFileID = entry.file_id;
      pageCounts.set(entry.category,(pageCounts.get(entry.category) || 0) + 1);
      if (!album && pageCounts.get(entry.category) > counts.get(entry.category)) invalidResponse('Invalid backup file category count.');
      // Never consume a server-supplied URL or use a manifest path as a download path.
      return {file_id:entry.file_id,domain:entry.domain,relative_path:entry.relative_path,flags:1,category:entry.category,
        download_url:fileURL(entry.file_id), preview_url:nativeHistoryMediaKind(entry) ? fileURL(entry.file_id,true) : null};
    });
    const page = {point_id:result.point_id,store_id:result.store_id,udid,revision:result.revision,category,q,offset,total:result.total,next_offset:result.next_offset,
      categories:album ? [] : fileCategories.map(id => ({id,count:counts.get(id)})),entries};
    if (album) return {...page,state:'ready',scope,total_known:result.total_known,has_more:result.has_more,next_cursor:result.next_cursor};
    if (!scope) return page;
    const names = new Set();
    const apps = scope !== 'apps' ? [] : result.apps.map(item => {
      if (!object(item) || !liveAppID(item.id) || names.has(item.id) || typeof item.name !== 'string' || item.name.length > 256 ||
          /[\u0000-\u001f\u007f]/.test(item.name) || !fileCount(item.count) || item.count < 1 ||
          item.icon !== undefined && !backupAppIcon(item.icon)) invalidResponse('Invalid backup app entry.');
      names.add(item.id);
      return {id:item.id,name:item.name,count:item.count,icon:item.icon === undefined ? '' : `data:image/png;base64,${item.icon}`};
    });
    names.clear();
    let nested = 0;
    const folders = scope !== 'apps' ? [] : result.folders.map(item => {
      if (!object(item) || typeof item.name !== 'string' || !item.name || /[/\\\u0000]/.test(item.name) || ['.','..'].includes(item.name) ||
          names.has(item.name) || !fileCount(item.count) || item.count < 1) invalidResponse('Invalid backup folder entry.');
      names.add(item.name); nested += item.count;
      return {name:item.name,count:item.count};
    });
    if (browsing && (q !== '' ? folders.length || result.folders_truncated :
        result.folders_truncated ? nested + result.total > counts.get('all') : nested + result.total !== counts.get('all'))) invalidResponse('Invalid backup folder counts.');
    return {...page,state:'ready',scope,app:app ?? '',dir,apps,folders,foldersTruncated:scope === 'apps' && result.folders_truncated};
  }
  async function dispatch(path, opts) {
    const {url,parts} = endpoint(path), route = parts.join('/'), method = opts.method;
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'live-files' && parts[3] === 'home-preview') {
      validID(parts[1]); queryFields(url, []);
      if (method !== 'GET' || opts.body !== undefined || opts.file !== undefined || opts.unlockToken || opts.accept !== 'image/png' || typeof opts.binary !== 'function') unsupported('home-preview request');
      const response = await fetchImpl(url.href, {method:'GET',mode:'same-origin',credentials:'same-origin',redirect:'error',cache:'no-store',signal:opts.signal,headers:{Accept:'image/png'}});
      if (!response.ok) {
        let payload = {};
        try { payload = await response.json(); } catch {}
        throw new APIError(formatMessage('Phone home preview is unavailable.'), response.status, object(payload) ? payload : {});
      }
      if (response.status !== 204 && (response.headers.get('content-type')?.split(';')[0] !== 'image/png' || Number(response.headers.get('content-length')) > 300 * 1024)) {
        await response.body?.cancel();
        invalidResponse('Invalid phone home preview.');
      }
      return opts.binary(response);
    }
    if (opts.binary || opts.file !== undefined || opts.unlockToken || opts.accept && opts.accept !== 'application/json') unsupported('binary/content transfer');
    if (route === 'session' || route === 'bootstrap') {
      queryFields(url, []);
      if (method !== 'GET' && !(route === 'session' && method === 'POST')) unsupported(`${method} ${route}`);
      if (opts.body !== undefined) fields(opts.body, []);
      return session(opts); // Legacy POST session is intentionally a read-only GET.
    }
    if (route === 'locale') {
      queryFields(url, []);
      const fallback = defaultLocale === 'zh-CN' ? 'zh-CN' : 'en';
      const cookieLocale = () => {
        const c = getCookie().split(';').map(s => s.trim()).find(s => s.startsWith('iphonebackup_lang=') || s === 'iphonebackup_lang');
        if (!c) return fallback;
        let value = '';
        try { value = decodeURIComponent(c.slice('iphonebackup_lang='.length)).trim().toLowerCase().replaceAll('_','-'); } catch {}
        if (/^en(?:-[a-z0-9]{1,8})*$/.test(value)) return 'en';
        if (['zh','zh-cn','zh-sg','zh-hans'].includes(value) || /^zh-hans(?:-[a-z0-9]{1,8})+$/.test(value)) return 'zh-CN';
        setCookie(`iphonebackup_lang=${fallback}; Path=/; SameSite=Strict; Max-Age=31536000${base.protocol === 'https:' ? '; Secure' : ''}`);
        return fallback;
      };
      if (method === 'PUT') {
        fields(opts.body, ['preference']);
        if (!['zh-CN','en','auto'].includes(opts.body.preference)) throw new APIError('Unsupported language.',400);
        const value = opts.body.preference === 'auto' ? '' : opts.body.preference;
        setCookie(`iphonebackup_lang=${value}; Path=/; SameSite=Strict; Max-Age=${value ? 31536000 : 0}${base.protocol === 'https:' ? '; Secure' : ''}`);
        return {locale:value || fallback,preference:value || 'auto'};
      }
      if (method === 'GET') return {locale:cookieLocale(),preference:cookieLocale()};
      unsupported(`${method} locale`);
    }
    if (method === 'GET' && opts.body !== undefined) throw new APIError('GET must not have a body.',400);
    if (route === 'usb-discovery') {
      queryFields(url, []);
      const tokenValid = value => typeof value === 'string' && /^[0-9a-f]{32}$/i.test(value);
      if (method === 'POST') {
        fields(opts.body, ['action','token','expected_token']);
        if (!['start','stop'].includes(opts.body.action) || !tokenValid(opts.body.token) ||
            opts.body.expected_token !== '' && !tokenValid(opts.body.expected_token)) throw new APIError('Invalid USB discovery ownership.',400);
      } else if (method !== 'GET') unsupported(`${method} ${route}`);
      const result = await request('usb-discovery',opts,method,opts.body);
      if (!object(result) || typeof result.supported !== 'boolean' || typeof result.active !== 'boolean' || typeof result.requested !== 'boolean' || typeof result.confirmed !== 'boolean' ||
          !(tokenValid(result.token) || method === 'GET' && result.token === '' && !result.active && !result.requested) ||
          !Number.isSafeInteger(result.expires_at) || result.expires_at < 0 || !Number.isSafeInteger(result.retained_devices) || result.retained_devices < 0 ||
          result.active && (!result.supported || result.confirmed && (!result.requested || result.expires_at === 0)) ||
          method === 'POST' && (result.token !== opts.body.token || !result.supported ||
            (opts.body.action === 'start' ? !result.requested || result.expires_at === 0 : result.requested || result.expires_at !== 0))) invalidResponse('Invalid USB discovery status.');
      return result;
    }
    if (route === 'diagnostics/device-calls') {
      // Read-only development diagnostics; the backend has already redacted it.
      queryFields(url, ['limit']);
      if (method !== 'GET') unsupported(`${method} ${route}`);
      const limit = url.searchParams.get('limit') ?? '200';
      if (!/^[1-9]\d{0,2}$/.test(limit) || Number(limit) > 200) throw new APIError('Diagnostics limit must be 1–200.',400,{code:'invalid_query'});
      return request(`diagnostics/device-calls?limit=${limit}`,opts);
    }
    if (route === 'removed-devices' && method === 'GET') {
      queryFields(url, []);
      const result = await request('removed-devices',opts), seen = new Set();
      if (!Number.isSafeInteger(result.count) || result.count < 0 || !Array.isArray(result.devices) || result.count !== result.devices.length) invalidResponse('Invalid removed-device list.');
      const items = result.devices.map(d => {
        if (!object(d) || typeof d.udid !== 'string' || !udidPattern.test(d.udid) || seen.has(d.udid) || typeof d.name !== 'string' || typeof d.device_type !== 'string' || !date(d.removed_at) || typeof d.last_backup !== 'string' || d.last_backup !== '' && !date(d.last_backup) || d.backup_preserved !== true) invalidResponse('Invalid removed-device record.');
        seen.add(d.udid);
        return {id:d.udid,name:d.name,productType:d.device_type,removedAt:d.removed_at,lastBackupAt:date(d.last_backup),backupPreserved:true};
      });
      return {count:result.count,items};
    }
    if (['devices','status','connections'].includes(route) && method === 'GET') {
      queryFields(url, []); const s = await snapshot(opts);
      if (route === 'status') return capabilities(s);
      const ready = capabilities(s).startupState === 'ready';
      const items = s.devices.map(raw => {
        const device = nativeDevice(raw);
        return ready ? device : {...device,operationsAvailable:false,usbEncryptionReady:false};
      });
      // Status polling must never wait for device commands (including commands
      // for unrelated phones). Encryption stays unknown until its consumer reads
      // devices/:id/encryption-status explicitly; backup metadata is not evidence.
      return {items, ...(route === 'connections' ? {singleAdministrator:true, claimsAvailable:false, usb:capabilities(s).usb} : {})};
    }
    if (route === 'backups' && method === 'GET') { queryFields(url, []); return backups(opts); }
    if (parts[0] === 'backups' && parts.length === 2 && method === 'GET') {
      queryFields(url, []);
      const item = (await backups(opts)).items.find(b => b.id === parts[1]);
      if (!item) throw new APIError('Backup is no longer available.',404); return item;
    }
    if (['restore/space','restore/preview','restore'].includes(route) && method === 'POST') {
      queryFields(url,[]);
      if (route === 'restore/space') return restoreSpace(opts.body,restoreSelection(opts.body,false));
      if (route === 'restore/preview') return restorePreview(opts.body,opts);
      return startRestore(opts.body,opts);
    }
    if (parts[0] === 'tasks' && restoreTaskPattern.test(parts[1] || '')) {
      queryFields(url,[]);
      if (parts.length === 2 && method === 'GET') return restoreDetail(parts[1],opts);
      unsupported('native restore task control');
    }
    if ((route === 'tasks' || route === 'tasks/live') && method === 'GET') {
      queryFields(url, route === 'tasks' ? ['limit','before'] : ['detail']);
      const data = await jobs(opts, route === 'tasks/live', url.searchParams.get('detail'));
      return route === 'tasks' ? taskPage(data,url) : {...data, live:true};
    }
    if (parts[0] === 'tasks' && parts.length >= 2) {
      const id = parts[1]; validID(id,jobPattern); queryFields(url, []);
      if (parts.length === 2 && method === 'GET') return jobDetail(id,opts,await snapshot(opts));
      if (parts.length === 3 && ['cancel','stop','resume'].includes(parts[2]) && method === 'POST') {
        fields(opts.body === undefined ? {} : opts.body, parts[2] === 'resume' ? ['holdVersion'] : []);
        const task = await jobDetail(id,opts);
        if (task.kind !== 'backup') unsupported('non-backup task control');
        if (parts[2] === 'resume') {
          if (typeof opts.body?.holdVersion !== 'string' || !opts.body.holdVersion) throw new APIError('Native resume requires the observed holdVersion; it does not resume a staged backup.',400);
          return request(`backup-resume/${validID(task.deviceId)}`,opts,'POST',{hold_version:opts.body.holdVersion});
        }
        return request(`backup-stop/${validID(task.deviceId)}`,opts,'POST',{job_id:id});
      }
    }
    if (route === 'authorized-roots' && method === 'GET') { queryFields(url, []); return {items:await roots(opts)}; }
    if (route === 'browse' && method === 'GET') {
      queryFields(url, ['rootId','path']);
      const relative = relativePath(url.searchParams.get('path') || ''), rootID = url.searchParams.get('rootId');
      const rootPath = await directory(rootID,'',opts), path = await directory(rootID,relative,opts);
      const result = await request(`directories?path=${encodeURIComponent(path)}`,opts);
      const toRelative = value => {
        const normalized = normalizePath(value);
        if (normalized === rootPath) return '';
        if (!normalized.startsWith(rootPath + '/')) invalidResponse('Directory response escaped its root.');
        return relativePath(normalized.slice(rootPath.length+1));
      };
      return {path:toRelative(result.path),parent:result.parent ? toRelative(result.parent) : '',items:list(result.directories).map(d => ({name:d.name,path:toRelative(d.path)}))};
    }
    if (route === 'backup-import/inspect' && method === 'POST') {
      queryFields(url, []); fields(opts.body,['folder']); fields(opts.body.folder,['rootId','relativePath','label','displayLabel']);
      const result = await request('backup-import/inspect',opts,'POST',{path:await directory(opts.body.folder.rootId,opts.body.folder.relativePath,opts)});
      if (!object(result) || typeof result.path !== 'string' || !result.path) invalidResponse('Invalid backup import result.');
      return {path:result.path,candidates:list(result.candidates).map(nativeImportCandidate)};
    }
    if (route === 'backup-import/apply' && method === 'POST') {
      queryFields(url, []); fields(opts.body,['path','udid','password']); validID(opts.body.udid);
      if (typeof opts.body.path !== 'string' || !opts.body.path.startsWith('/') || opts.body.password !== undefined && typeof opts.body.password !== 'string') throw new APIError('Invalid backup import request.', 400);
      const result = await request('backup-import/apply',opts,'POST',{path:opts.body.path,udid:opts.body.udid,password:opts.body.password || ''});
      if (!object(result) || result.success !== true) invalidResponse('Invalid backup import result.');
      return {success:true};
    }
    if (route === 'folders' && method === 'POST') {
      queryFields(url, []); fields(opts.body,['rootId','path','name']);
      return request('directories',opts,'POST',{path:await directory(opts.body.rootId,opts.body.path,opts),name:opts.body.name});
    }
    if (route === 'connections/usb-trust/retry' && method === 'POST') {
      queryFields(url, []); fields(opts.body,['deviceId']);
      return request(`pair/${validID(opts.body.deviceId)}`,opts,'POST',{});
    }
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'live-files' && parts[3] === 'overview' && method === 'GET') {
      const id = parts[1]; validID(id); queryFields(url, ['category']);
      if (url.searchParams.has('category') && url.searchParams.get('category') !== 'overview') unsupported('live-files category');
      const raw = (await snapshot(opts)).devices.find(item => item.udid === id);
      if (!raw) throw new APIError('Device is no longer available.',404);
      const device = nativeDevice(raw);
      return {device, ...nativeOverview(device)};
    }
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'live-files' && method === 'GET' && (parts[3] === 'apps' || parts[3] === 'list' && url.searchParams.get('category') === 'apps')) {
      validID(parts[1]);
      const query = url.searchParams, listing = parts[3] === 'list';
      queryFields(url, listing ? ['category','app','path','q','after','revision','prepare'] : ['category','prepare']);
      if (query.has('prepare') && !livePrepareToken(query.get('prepare'))) throw new APIError('Invalid live preparation token.',400);
      const appID = query.get('app') || '', directory = query.get('path') || '', after = query.get('after') || '', revision = query.get('revision') || '';
      if (query.get('category') !== 'apps' || listing && (!liveAppID(appID) || directory && !livePath(directory) || (query.get('q') || '').length > 256 || after && (!/^(?:0|[1-9]\d*)$/.test(after) || Number(after) > 5000 || !revision) || revision && !fingerprintPattern.test(revision))) throw new APIError('Invalid shared app query.',400);
      const result = await request(`${route}${url.search}`,opts,'GET',undefined,
        {maxBytes:(listing ? 1 : 2) * 1024 ** 2,stateStatuses:{loading:202,ready:200}});
      if (result.state === 'loading') return nativeLiveLoading(result,parts[1],'apps',appID,directory,query.get('prepare') || '');
      if (!object(result) || !Array.isArray(result.items) || result.items.length > (listing ? 90 : 1024)) invalidResponse('Invalid shared app response.');
      const seen = new Set();
      if (!listing) return {state:'ready',items:result.items.map(item => {
        if (!object(item) || !liveAppID(item.id) || seen.has(item.id) || typeof item.name !== 'string' || !item.name.trim() || new TextEncoder().encode(item.name).length > 1024 || /[\u0000-\u001f\u007f-\u009f]/.test(item.name)) invalidResponse('Invalid shared app entry.');
        seen.add(item.id);
        return {id:item.id, name:item.name};
      })};
      const offset = Number(after || 0), end = offset + result.items.length;
      if (!fileCount(result.total) || result.total > 5000 || offset > result.total || end > result.total || !fingerprintPattern.test(result.revision || '') || revision && result.revision !== revision || result.upload !== false || result.delete !== false || result.directories !== false || typeof result.next !== 'string' || end < result.total && (!result.items.length || result.next !== String(end)) || end === result.total && result.next !== '') invalidResponse('Invalid shared app page.');
      const items = result.items.map(item => {
        if (!object(item) || !livePath(item.path) || item.path !== (directory ? directory+'/' : '') + item.name || typeof item.name !== 'string' || item.name.includes('/') || seen.has(item.path) || !['file','directory'].includes(item.kind) || !fileCount(item.size) || !date(item.modified)) invalidResponse('Invalid shared document.');
        seen.add(item.path);
        return {path:item.path,name:item.name,kind:item.kind,size:item.size,modified:item.modified};
      });
      return {state:'ready',items,total:result.total,next:result.next,revision:result.revision,upload:false,delete:false,directories:false};
    }
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'live-files' && ['photo-library','list'].includes(parts[3]) && method === 'GET') {
      const id = parts[1]; validID(id);
      queryFields(url,['category','album','after','revision','q','refresh','prepare']);
      const query = url.searchParams;
      if (query.has('prepare') && !livePrepareToken(query.get('prepare'))) throw new APIError('Invalid live preparation token.',400);
      const album = query.get('album') || 'all', after = query.get('after') || '', revision = query.get('revision') || '';
      if (query.get('category') !== 'photos' || !['all','videos','folders'].includes(album) && !liveAlbumID(album) || after && (!/^(?:0|[1-9]\d*)$/.test(after) || Number(after) > 50000 || !revision) || revision && !fingerprintPattern.test(revision) || (query.get('q') || '').length > 256 || query.has('refresh') && query.get('refresh') !== '1' || query.get('refresh') === '1' && (after || revision)) throw new APIError('Invalid phone media query.',400);
      let result;
      try { result = await request(`${route}${url.search}`,opts,'GET',undefined,{maxBytes:1024 ** 2,stateStatuses:{loading:202,ready:200}}); }
      catch (error) {
        if (error.code === 'live_media_changed') error.code = 'live_changed';
        if (['api.busy','busy'].includes(error.code)) error.code = 'live_busy';
        throw error;
      }
      if (result.state === 'loading') return nativeLiveLoading(result,id,'photos','','',query.get('prepare') || '');
      const offset = Number(after || 0);
      if (!object(result) || !Array.isArray(result.items) || result.items.length > 90 || !fileCount(result.total) || result.total > 50000 || offset > result.total || !fingerprintPattern.test(result.revision || '') || revision && result.revision !== revision || result.upload !== false || result.delete !== false || result.directories !== false || !Array.isArray(result.albums) || result.albums.length > 1023 || album === 'folders' && result.total !== 0 || typeof result.next !== 'string') invalidResponse('Invalid phone media page.');
      const end = offset + result.items.length;
      if (end > result.total || end < result.total && (!result.items.length || result.next !== String(end)) || end === result.total && result.next !== '') invalidResponse('Invalid phone media pagination.');
      const albumIDs = new Set();
      const albums = result.albums.map(item => {
        if (!object(item) || !liveAlbumID(item.id) || item.title !== item.id.slice(5) || albumIDs.has(item.id) || !fileCount(item.count) || item.count > 50000) invalidResponse('Invalid phone album.');
        albumIDs.add(item.id);
        return {id:item.id,title:item.title,count:item.count};
      });
      if (liveAlbumID(album) && !albumIDs.has(album)) invalidResponse('Missing phone album.');
      const seen = new Set();
      const items = result.items.map(item => {
        if (!object(item) || !livePath(item.path, 4) || !item.path.startsWith('DCIM/') || liveAlbumID(album) && !item.path.startsWith(album+'/') || item.name !== item.path.split('/').pop() || seen.has(item.path) || !fileCount(item.size) || !date(item.modified)) invalidResponse('Invalid phone media entry.');
        const kind = /\.(?:mp4|m4v|mov)$/i.test(item.path) ? 'video' : /\.(?:jpe?g|png|gif|webp|heic|heif)$/i.test(item.path) ? 'image' : '';
        if (!kind || item.kind !== kind || item.media !== (kind === 'video' ? 'videos' : 'photos') || album === 'videos' && kind !== 'video') invalidResponse('Invalid phone media type.');
        seen.add(item.path);
        return {path:item.path,name:item.name,kind,size:item.size,modified:item.modified,media:item.media};
      });
      return {state:'ready',items,total:result.total,next:result.next,revision:result.revision,albums,upload:false,delete:false,directories:false};
    }
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'operations' && method === 'GET') {
      const id = parts[1], operationID = parts[3]; validID(id); validID(operationID,operationPattern); queryFields(url,[]);
      return nativeOperation(await request(`native-operation/${operationID}?udid=${id}`,opts),id,operationID);
    }
    if (parts[0] === 'devices' && parts.length === 3 && parts[2] === 'storage-benchmark' && ['GET','POST'].includes(method)) {
      const id=validID(parts[1]); queryFields(url,[]); fields(opts.body === undefined ? {} : opts.body,[]);
      const validate=result=>{
        const metric=value=>object(value)&&value.bytes===result.bytes&&Number.isFinite(value.duration_seconds)&&value.duration_seconds>0&&Number.isFinite(value.bytes_per_second)&&value.bytes_per_second>0;
        if(!object(result)||result.ok!==true||result.udid!==id||typeof result.directory!=='string'||!result.directory||!date(result.completed_at)||typeof result.result_saved!=='boolean'||result.save_error!==undefined&&typeof result.save_error!=='string'||result.bytes!==32*1024**2||!metric(result.read)||!metric(result.write)||result.write_synced!==true||result.checksum_verified!==true||result.cleanup?.status!=='removed')invalidResponse('Invalid storage benchmark response.');
        return result;
      };
      if(method==='POST')return validate(await request(`storage-benchmark/${id}`,opts,'POST',{}));
      const result=await request(`storage-benchmark/${id}`,opts);
      if(!object(result)||result.udid!==id||typeof result.directory!=='string'||!result.directory||!Object.hasOwn(result,'last_result'))invalidResponse('Invalid saved storage benchmark response.');
      if(result.last_result!==null){
        const last=validate(result.last_result);
        if(last.directory!==result.directory||last.result_saved!==true)invalidResponse('Mismatched saved storage benchmark result.');
      }
      return result;
    }
    if (parts[0] === 'devices' && parts.length === 4 && parts[2] === 'current-backup' && parts[3] === 'files') {
      return backupFiles(url,opts,parts[1]);
    }
    if (parts[0] === 'devices' && parts.length >= 4 && parts.length <= 6 && parts[2] === 'history-points') {
      const udid = parts[1], id = parts[3]; validID(udid); validID(id,pointPattern);
      const action = parts[4], pointPath = `backup-point/${id}`, query = `?udid=${encodeURIComponent(udid)}`;
      const path = pointPath + query;
      if (parts.length === 5 && action === 'files') return backupFiles(url,opts,udid,id);
      queryFields(url, []);
      if (parts.length === 6 && action !== 'exports') unsupported(`${method} ${route}`);
      if (action === 'exports' && (parts.length === 5 && method === 'POST' || parts.length === 6 && ['GET','DELETE'].includes(method))) {
        const exportID = parts[5];
        if (exportID) validID(exportID,pointPattern);
        if (method !== 'GET') fields(opts.body,[]);
        const result = await request(exportID ? `backup-export/${exportID}` : `${pointPath}/exports${query}`,opts,method,opts.body);
        if (!object(result) || typeof result.id !== 'string' || !pointPattern.test(result.id) || exportID && result.id !== exportID ||
            result.point_id !== id || result.udid !== udid || typeof result.can_download !== 'boolean' || result.supports_resume !== false ||
            !['ready','streaming','expired','cancelled','failed','transferred'].includes(result.state) || !date(result.expires_at) ||
            typeof result.filename !== 'string' || !result.filename || typeof result.bytes_known !== 'boolean' ||
            !Number.isSafeInteger(result.bytes_sent) || result.bytes_sent < 0 ||
            result.bytes_known && (!Number.isSafeInteger(result.logical_bytes) || result.logical_bytes < 0) ||
            result.can_download && (result.state !== 'ready' || Date.parse(result.expires_at) <= Date.now())) invalidResponse('Invalid history export session.');
        return {...result,download_url:result.can_download ? `/api/backup-export/${result.id}/download` : null};
      }
      if (parts.length === 5 && ['pin','pin-preview','check'].includes(action)) {
        const operationPath = `${pointPath}/${action}${query}`;
        if (action === 'check' && method === 'GET') {
          const result = await request(operationPath,opts);
          if (!object(result) || !jobPattern.test(result.id || '') || typeof result.saved !== 'boolean' || !object(result.result) ||
              result.result.kind !== 'manifest' || !['running','passed','issues','unavailable'].includes(result.result.state) ||
              result.result.id !== undefined && result.result.id !== result.id) invalidResponse('Invalid history check session.');
          return result;
        }
        if (method !== 'POST') unsupported(`${method} ${route}`);
        const body = opts.body;
        if (action === 'check' && body?.action === 'cancel') {
          fields(body,['action','id']); validID(body.id,jobPattern);
        } else {
          fields(body,action === 'check' ? ['revision','action','depth'] : action === 'pin' ? ['revision','pinned','token'] : ['revision','pinned']);
          if (!Number.isSafeInteger(body.revision) || body.revision < 0 ||
              action === 'check' && (body.action !== 'start' || body.depth !== undefined && !['manifest','content'].includes(body.depth)) || action !== 'check' && typeof body.pinned !== 'boolean' ||
              action === 'pin-preview' && body.pinned !== false ||
              action === 'pin' && !body.pinned && !pointPattern.test(body.token || '') ||
              action === 'pin' && body.pinned && body.token !== undefined) throw new APIError('Invalid history operation confirmation.',400);
        }
        const result = await request(operationPath,opts,'POST',body);
        if (action === 'pin-preview') {
          if (!object(result) || !pointPattern.test(result.token || '') || result.revision !== body.revision ||
              !Number.isSafeInteger(result.affected_count) || result.affected_count < 0 || !Array.isArray(result.points) || result.points.length !== result.affected_count ||
              result.points.some(p => !object(p) || !pointPattern.test(p.id || '') || typeof p.completed_at !== 'string' || !Number.isFinite(Date.parse(p.completed_at))) ||
              new Set(result.points.map(p => p.id)).size !== result.points.length) invalidResponse('Invalid unpin preview.');
        } else if (action === 'check') {
          if (!jobPattern.test(result?.id || '') || body.action === 'cancel' && result.id !== body.id) invalidResponse('History check was not acknowledged.');
        } else if (result?.ok !== true) invalidResponse('History pin change was not confirmed.');
        return result;
      }
      if (parts.length !== 4) unsupported(`${method} ${route}`);
      if (method === 'GET') {
        const point = await request(path,opts);
        if (point.id !== id || point.udid !== udid || typeof point.store_id !== 'string' || !pointPattern.test(point.store_id) ||
            !Number.isSafeInteger(point.revision) || point.revision < 0 ||
            ['can_delete','in_use','pinned','baseline','can_pin','can_check','can_export','completion_unknown','bytes_known'].some(key => typeof point[key] !== 'boolean') ||
            typeof point.state !== 'string' || !point.state || typeof point.encryption !== 'string' ||
            ['completed_at','committed_at'].some(key => typeof point[key] !== 'string' || !Number.isFinite(Date.parse(point[key]))) ||
            point.bytes_known && (!Number.isSafeInteger(point.bytes) || point.bytes < 0)) invalidResponse('Invalid history point details.');
        pointUsage(point);
        return point;
      }
      if (method === 'DELETE') {
        fields(opts.body,['revision','confirm']);
        if (!Number.isSafeInteger(opts.body.revision) || opts.body.revision < 0 || opts.body.confirm !== id) throw new APIError('History deletion requires the observed revision and exact point confirmation.',400);
        const result = await request(path,opts,'DELETE',{revision:opts.body.revision,confirm:id});
        if (result.ok !== true) invalidResponse('History deletion was not confirmed.');
        return result;
      }
      unsupported(`${method} ${route}`);
    }
    if (parts[0] === 'devices' && parts.length === 3) {
      const id = parts[1], action = parts[2]; validID(id); queryFields(url, []);
      if (action === 'backup-index' && ['GET','POST'].includes(method)) {
        if (method === 'POST') fields(opts.body === undefined ? {} : opts.body,[]);
        const data = await request(`backup-index/${id}`,opts,method);
        if (data.schema_version !== 1 || typeof data.source_key !== 'string' || !data.source_key || typeof data.revision !== 'string' || !object(data.overview) || !object(data.file_list) || !object(data.refresh)) invalidResponse('Invalid local backup index.');
        const files = data.file_list, overview = data.overview, entries = files.entries ?? [];
        if (![overview.status, files.status, data.refresh.state].every(value => typeof value === 'string') ||
            [overview.size_bytes, files.entry_count].some(value => value != null && (!Number.isSafeInteger(value) || value < 0)) ||
            overview.encrypted != null && typeof overview.encrypted !== 'boolean' ||
            ['complete','csv_available'].some(key => files[key] !== undefined && typeof files[key] !== 'boolean') ||
            !Array.isArray(entries) || entries.some(row => !object(row) ||
              ['file_id','domain','relative_path'].some(key => row[key] != null && typeof row[key] !== 'string') ||
              row.fields != null && (!Array.isArray(row.fields) || row.fields.some(value => typeof value !== 'string')))) invalidResponse('Invalid local backup index fields.');
        return data;
      }
      if (action === 'transfer' && method === 'GET') return nativeTransferStatus(await request(`backup-transfer/${id}`,opts),id);
      if (action === 'transfer' && method === 'POST') {
        fields(opts.body,['storage']); fields(opts.body.storage,['rootId','relativePath','label','displayLabel']);
        const target = await directory(opts.body.storage.rootId,opts.body.storage.relativePath,opts);
        return nativeOperation(await request(`backup-transfer/${id}`,opts,'POST',{backup_directory:target,device_folder:true}),id,null,'transfer');
      }
      if (action === 'transfer-cancel' && method === 'POST') {
        fields(opts.body === undefined ? {} : opts.body,[]);
        return nativeTransferStatus(await request(`backup-transfer-cancel/${id}`,opts,'POST',{}),id);
      }
      if (action === 'settings' && method === 'GET') return loadSettings(id,opts);
      if (action === 'settings' && method === 'PUT') return saveSettings(id,opts.body,opts);
      if (action === 'history-policy-status' && method === 'GET') return request(`backup-history/${id}`,opts);
      if (action === 'history-policy-preview' && method === 'POST') return request(`backup-history/${id}/policy-preview`,opts,'POST',historyPolicyBody(opts.body));
      if (action === 'history-policy' && method === 'PUT') return request(`backup-history/${id}/policy`,opts,'PUT',historyPolicyBody(opts.body,true));
      if (action === 'history-policy-retry' && method === 'POST') {
        fields(opts.body === undefined ? {} : opts.body,[]);
        return request(`backup-history/${id}/policy-retry`,opts,'POST',{});
      }
      if (['sealing-pause','sealing-retry','sealing-discard'].includes(action) && method === 'POST') {
        const accepted = result => {
          const operation = nativeSealing(result?.operation);
          if (!operation) invalidResponse('Invalid history saving acknowledgement.');
          return {operation};
        };
        if (action === 'sealing-pause') {
          fields(opts.body,['attemptId']);
          // attempt_id changes on every run; an empty value means "whatever is running now".
          if (typeof opts.body.attemptId !== 'string' || !/^[A-Za-z0-9_-]{0,128}$/.test(opts.body.attemptId)) throw new APIError('Pausing requires the observed attempt identifier.',400);
          return accepted(await request(`backup-history/${id}/sealing-pause`,opts,'POST',{attempt_id:opts.body.attemptId}));
        }
        fields(opts.body,['workId']);
        const work = validID(opts.body.workId,pointPattern);
        if (action === 'sealing-retry') return accepted(await request(`backup-history/${id}/sealing-retry`,opts,'POST',{work_id:opts.body.workId}));
        return accepted(await request(`backup-history/${id}/sealing/${work}`,opts,'DELETE',{confirm:opts.body.workId}));
      }
      if (action === 'encryption-status' && method === 'GET') {
        const result = await request(`encryption-status/${id}`,opts);
        return {...result, encrypted:result.online === true && result.unknown !== true && typeof result.will_encrypt === 'boolean' ? result.will_encrypt : null};
      }
      if (method === 'POST') {
        const body = opts.body === undefined ? {} : opts.body;
        if (action === 'forget') {
          fields(body,[]);
          const result = await request(`forget-device/${id}`,opts,'POST');
          if (result.message_code !== 'api.device_forgotten') invalidResponse('Invalid device management acknowledgement.');
          return result;
        }
        if (action === 'remove' || action === 'reinstate') {
          fields(body,[]);
          const result = await request(`${action === 'remove' ? 'remove-device' : 'restore-device'}/${id}`,opts,'POST');
          if (result.message_code !== (action === 'remove' ? 'api.device_removed' : 'api.device_restored') || action === 'remove' && !date(result.removed_at)) invalidResponse('Invalid device management acknowledgement.');
          return result;
        }
        if (action === 'backup') {
          fields(body,['mode']); const mode = body.mode === 'incremental' || body.mode === undefined ? 'auto' : body.mode;
          if (!['auto','full'].includes(mode)) throw new APIError('Unsupported backup mode.',400);
          const result = await request(`backup/${id}`,opts,'POST',{mode});
          if (!result.backup_job_id) invalidResponse('Backup response did not contain a real job ID.');
          return jobTask({...result,id:result.backup_job_id,udid:id,state:result.backup_state,requested_mode:result.requested_mode},undefined,[],formatMessage);
        }
        if (['pair','connect','wifi-setup'].includes(action)) {
          fields(body,[]);
          const result = await request(`${action === 'pair' ? 'pair' : 'wifi-setup'}/${id}`,opts,'POST',{});
          if (action === 'pair' && result.pairing_state !== 'checking') invalidResponse('Pairing response did not confirm an accepted check.');
          return result;
        }
        if (action === 'prepare-storage') {
          fields(body,['expectedPath']); const current = await loadSettings(id,opts);
          if (!current.storage?.nativePath) unsupported('prepare-storage requires an existing configured backup directory');
          if (body.expectedPath !== undefined && body.expectedPath !== current.storage.nativePath) throw new APIError('保存位置已变化，请重新打开。',409,{code:'storage_selection_changed'});
          const result = await request('directories',opts,'POST',{device_id:id,expected_path:current.storage.nativePath});
          if (result.ok !== true || result.path !== current.storage.nativePath) invalidResponse('Directory preparation was not confirmed.');
          return current;
        }
        if (action === 'resume' || action === 'hold-retry') {
          fields(body,['holdVersion']);
          const holdVersion = body.holdVersion;
          if (typeof holdVersion !== 'string' || !holdVersion.trim()) throw new APIError('Native hold control requires a nonblank holdVersion.',400);
          const result = await request(`backup-${action}/${id}`,opts,'POST',{hold_version:holdVersion});
          if (typeof result.auto_backup_hold !== 'boolean' || result.auto_backup_hold_version !== holdVersion ||
              result.auto_backup_hold_persistence !== 'saved' || action === 'resume' && result.auto_backup_hold !== false) invalidResponse('Invalid automatic backup hold acknowledgement.');
          return result;
        }
        if (action === 'current-delete') {
          fields(body,['confirm_name']);
          if (typeof body.confirm_name !== 'string' || !body.confirm_name.trim()) throw new APIError('Device name confirmation is required.',400);
          const result = await request(`delete-backup/${id}`,opts,'POST',{confirm_name:body.confirm_name});
          if (result.message_code !== 'api.backup_deleted') invalidResponse('Current backup deletion was not confirmed.');
          return result;
        }
        if (action === 'unpack') {
          fields(body,[]);
          return nativeOperation(await request(`backup-unback/${id}`,opts,'POST',{}),id,null,'unpack');
        }
        if (action === 'encryption') {
          fields(body,['operation','password','newPassword']);
          if (!['enable','disable','change'].includes(body.operation)) throw new APIError('Unsupported encryption operation.',400);
          const password = body.password ?? '', next = body.newPassword ?? '';
          if (typeof password !== 'string' || typeof next !== 'string') throw new APIError('Invalid password value.',400);
          if (body.operation === 'enable') {
            if (password || !next) throw new APIError('Enable requires only newPassword.',400);
            return nativeOperation(await request(`encryption/${id}`,opts,'POST',{enable:true,password:next}),id,null,'encryption');
          }
          if (body.operation === 'disable') {
            if (!password || next) throw new APIError('Disable requires only password.',400);
            return nativeOperation(await request(`encryption/${id}`,opts,'POST',{enable:false,password}),id,null,'encryption');
          }
          if (!password || !next) throw new APIError('Both current and new passwords are required.',400);
          return nativeOperation(await request(`backup-changepw/${id}`,opts,'POST',{old:password,new:next}),id,null,'password');
        }
      }
    }
    unsupported(`${method} ${route}`);
  }
  async function api(path, {method = 'GET', signal, timeoutMs = 30000, ...options} = {}) {
    const controller = new AbortController(), relay = () => controller.abort();
    signal?.addEventListener('abort',relay,{once:true}); if (signal?.aborted) relay();
    // Small JSON and home-preview requests always have a deadline.
    const timer = setTimeout(relay,Number.isFinite(timeoutMs) && timeoutMs > 0 ? Math.min(timeoutMs,2147483647) : 30000);
    try {
      if (controller.signal.aborted) throw new DOMException('Aborted','AbortError');
      return await dispatch(path,{...options, method:method.toUpperCase(), signal:controller.signal});
    } catch (error) {
      if (error instanceof APIError) throw error;
      if (error?.name === 'AbortError') throw new APIError('Request cancelled or timed out.',0,{code:'aborted'});
      throw new APIError('Unable to reach the native backend.',0,{code:'network_error',cause:error?.message});
    } finally { clearTimeout(timer); signal?.removeEventListener('abort',relay); }
  }
  return {api, setCSRF, openSession:() => api('session'),
    mutate:(path,body = {},method = 'POST',options = {}) => api(path,{...options,method,body}),
    // Original downloads are migration/content tasks, not native export handles.
    downloadURL:() => null};
}
