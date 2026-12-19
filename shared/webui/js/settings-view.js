import { t } from './i18n.js?v=1.1.0-20261219-native-1';
const STANDARD_WINDOWS = [30, 60, 120, 240, 480, 720];
export const DEFAULT_HISTORY_RETENTION = 3;
export const MAX_HISTORY_RETENTION = 10;
export const HISTORY_RETENTION_LABEL = '保留数量';

// 改数量即时完成；切换多版本时开关已保存，目录在后台或下次备份前就地移动。
export function historyPolicySaveIsComplete(result, policy) {
  const op = result?.operation;
  return result?.policy?.enabled === policy.enabled && result.policy.count === policy.count &&
    op?.settings_saved === true && (
      (op.state === 'succeeded' && op.cleanup_state === 'not_needed') ||
      (['running', 'pending'].includes(op.state) && op.cleanup_state === 'pending'));
}

// 改回“仅保留当前”前的服务端预览：按后端算出的结果说明会清理和保留多少个历史版本。
export function currentOnlyNotice(result) {
  const cleaned = result?.affected_count;
  if (result?.preview?.policy?.enabled !== false || !Number.isSafeInteger(cleaned) || cleaned < 0) return null;
  const kept = Object.values(result.preview.stores ?? {}).reduce((sum, store) => sum + Object.keys(store?.retain ?? {}).length, 0);
  return {
    clean: cleaned === 0 ? t('不清理任何备份，切换不会删除文件。') : t('将清理 {0} 个旧版本，清理后无法恢复。', cleaned),
    keep: kept > 0 ? t('现有 {0} 个历史版本全部保留，仍可在备份记录里查看和管理。', kept) : t('目前还没有历史版本。'),
    next: t('以后每次备份只更新当前这一份，不再新增历史版本。'),
    note: t('保存后，后台会用最新一份准备好当前备份。')
  };
}

// Independent per-device admission policy; schedule.transport is unchanged.
export const CONNECTION_MODES = Object.freeze(['auto', 'usb', 'network']);
export function connectionModeValue(settings) {
  if (!settings) return null;
  const value = settings.connectionMode;
  return value === undefined || value === null || value === '' ? 'auto' : CONNECTION_MODES.includes(value) ? value : null;
}
export function connectionModeLabel(settings) {
  const mode = connectionModeValue(settings);
  return t(mode === 'auto' ? '自动（USB 优先）' : mode === 'usb' ? '仅 USB' : mode === 'network' ? '仅 Wi-Fi' : '连接方式待确认');
}

export function historySettings(settings) {
  const count = settings?.retention;
  return {
    backupPolicy: settings?.backupPolicy === 'history' ? 'history' : 'latest',
    retention: Number.isSafeInteger(count) && count >= 0 && count <= 1000 ? count : DEFAULT_HISTORY_RETENTION
  };
}

export function backupSettingsNotices(current, next) {
  const messages = [];
  const previous = historySettings(current);
  const count = next.retention;
  if (next.backupPolicy !== 'history' || count < 1 || count > MAX_HISTORY_RETENTION ||
      previous.backupPolicy === 'history' && previous.retention === count) return messages;
  if (count > DEFAULT_HISTORY_RETENTION) messages.push(t("建议保留最近 3 份备份。历史版本会共享未变化的数据，但每多保留一份，NAS 都要管理一套文件条目。版本较多时，机械硬盘上的目录统计、清理和迁移可能变慢。"));
  if (previous.backupPolicy === 'history' && (previous.retention === 0 || previous.retention > count)) {
    messages.push(t("下次备份成功后，只清理该目录内超出保留数量的最旧版本。"));
  }
  return messages;
}

// Presentation defaults do not authorize execution. The backend independently
// validates every saved plan and its current identity/directory permissions.
export function scheduleWindowMinutes(value) {
  return Number.isSafeInteger(value) && value >= 30 && value <= 720 ? value : 480;
}

export function settingsFormValues(settings) {
  return {
    automatic: settings?.schedule?.enabled === true,
    windowMinutes: scheduleWindowMinutes(settings?.schedule?.windowMinutes)
  };
}

// Send only editable settings. Removed storage implementation preferences must
// never be carried back by spreading a cached server response.
export function settingsUpdate(settings, changes = {}) {
  const merged = {...settings, ...changes};
  return Object.fromEntries(['storage', 'backupPolicy', 'retention', 'schedule']
    .filter(key => Object.hasOwn(merged, key)).map(key => [key, merged[key]]));
}

export function backupPreparationNotice(mode) {
  const transfer = mode === 'full'
    ? t("开始后请及时处理手机上的解锁、信任或密码提示。本次重新传输完整数据；是否保存为历史版本取决于这台设备的备份设置。")
    : t("开始后请及时处理手机上的解锁、信任或密码提示。增量模式同步新增与变更的数据；没有可用基线时会建立完整备份。");
  return transfer + ' ' + t("仅保留当前备份时会直接更新目录，失败或取消后可能需要重新备份。保留历史版本时，没变的文件用硬链接与上一版本共用一份，不多占空间；存储不支持硬链接时改为复制。");
}

export function settingsForDevice(settings, loadedDeviceId, selectedDeviceId) {
  return settings && typeof settings === 'object' && !Array.isArray(settings) && typeof selectedDeviceId === 'string' && selectedDeviceId && loadedDeviceId === selectedDeviceId ? settings : null;
}

export function settingsResponseIsCurrent(request, current) {
  return typeof request?.deviceId === 'string' && !!request.deviceId && request.deviceId === current?.selectedDeviceId && request.identity === current.identity && request.generation === current.generation;
}

export function scheduleWindowOptions(value) {
  const selected = scheduleWindowMinutes(value);
  const values = STANDARD_WINDOWS.includes(selected) ? STANDARD_WINDOWS : [...STANDARD_WINDOWS, selected].sort((a,b) => a-b);
  return values.map(minutes => ({ value: String(minutes), label: minutes % 60 === 0 ? t("{0} 小时", minutes/60) : t("{0} 分钟", minutes) }));
}
