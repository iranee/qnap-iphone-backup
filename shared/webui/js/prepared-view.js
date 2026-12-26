import { ht, t } from './i18n.js?v=1.3.0-20261224-native-1';
import {deviceDisplayLabel,backupDisplayLabel} from './device-presentation.js?v=1.3.0-20261224-native-1';
import {escapeHTML as esc, date, bytes, active, kindLabel} from './ui.js?v=1.3.0-20261224-native-1';
import {deviceAttention} from './task-attention.js?v=1.3.0-20261224-native-1';
import {isMigrationPackageImport} from './task-history.js?v=1.3.0-20261224-native-1';

export function preparationControls(task, source, target={}) {
  if (!task?.awaitingStart || task.phase !== 'ready' || !active(task)) return '';
  const restore = task.kind === 'restore';
  const encryptedRestore = restore && source?.encrypted;
  const directoryBackup = task.kind === 'backup' && task.storageFormat === 'directory-v1';
  if (!restore && task.kind !== 'backup') return '';
  return `<section class="tk-prepared-start" aria-label="${ht("准备就绪，等待开始")}"><h3>${encryptedRestore ? ht("请输入这份备份的苹果备份密码。") : directoryBackup ? ht("备份预检已通过") : ht("NAS 数据已准备就绪")}</h3><p>${encryptedRestore ? ht("请确认并输入苹果备份密码。密码校验通过后，NAS 会准备还原数据。") : ht("点击开始后将进入本次手机{0}请求，请在手机上及时完成可能出现的密码或授权提示。系统仍可能要求后续确认。", restore ? t("还原") : t("备份"))}</p>${directoryBackup ? `<p class="tk-sub">${ht("手机备份请求发出后再准备版本目录，请同时留意手机密码或授权提示。")}</p>` : ''}<p class="tk-sub">${ht("就绪有效期：{0}。关闭页面不会自动开始；重新打开可在有效期内继续。", esc(date(task.readyUntil)))}</p>${restore ? `<dl><div><dt>${ht("备份来源")}</dt><dd>${esc(backupDisplayLabel({...source,deviceName:task.sourceName||source?.deviceName||t("来源备份")}))}</dd></div><div><dt>${ht("备份时间")}</dt><dd>${esc(date(task.sourceTime||source?.createdAt))}</dd></div><div><dt>${ht("完整备份大小")}</dt><dd>${esc(bytes(source?.size))}</dd></div><div><dt>${ht("目标设备")}</dt><dd>${esc(deviceDisplayLabel({...target,id:task.deviceId||target.id,name:task.deviceName||target.name||t("目标设备")}))}</dd></div><div><dt>${ht("连接方式")}</dt><dd>${task.transport==='network'?'Wi-Fi':'USB'}</dd></div><div><dt>${ht("目标系统")}</dt><dd>${esc(target.iosVersion||t("待复查"))}</dd></div></dl>` : ""}${restore ? `<p class="tk-warning">${ht("请再次核对上方的备份来源、时间及目标设备。还原会替换目标设备现有数据。请按手机要求处理激活锁、查找保护及 Apple 账户验证。")}</p><p class="tk-sub">${task.transport==='network'?ht("还原期间请让手机保持接电，并与 NAS 保持在同一局域网。还原会替换目标设备的现有数据。"):ht("请保持 USB 连接。")}</p>` : ''}${encryptedRestore ? `<label for="prepared-password">${ht("苹果备份密码（不是手机锁屏密码）")}</label><input type="password" id="prepared-password" autocomplete="off" maxlength="255">` : ''}${restore ? `<label class="tk-confirm"><input type="checkbox" id="prepared-ack">${ht("我已核对来源与目标，理解目标设备现有数据将被替换，并确认开始本次还原。")}</label>` : ''}<button type="button" class="tk-button primary" data-action="prepared-begin"${restore ? ' disabled' : ''}>${restore ? t("确认并开始还原") : t("开始备份，前往手机确认")}</button></section>`;
}

export const taskKindLabel = task => task?.copyOnly ? t("备份后续处理") : isMigrationPackageImport(task) ? t("接回迁移包") : kindLabel(task?.kind);

export const taskStateLabel = (task, label) => task?.sealing === 'discarding' && active(task) ? t("正在丢弃") : task?.copyOnly && active(task) ? t("备份已保存，后续处理中") : task?.awaitingStart && task.phase === 'ready' && active(task) ? t("准备就绪，等待开始") : task?.kind === 'inspect' && task.state === 'archiving' ? t("正在保存统计结果") : deviceAttention(task)?.label || label(task.state);
