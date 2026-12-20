import { t } from './i18n.js?v=1.2.0-20261220-native-1';
import {DEVICE_MODELS} from './device-model-catalog.js?v=1.2.0-20261220-native-1';

function identifier(value) { return typeof value==='string'?value.trim():''; }

export function deviceModelSource(productType) {
  const key=identifier(productType);
  return Object.hasOwn(DEVICE_MODELS,key) ? DEVICE_MODELS[key] : '';
}

export function deviceModelName(productType) {
  return deviceModelSource(productType)
    .replace(/(\d+(?:\.\d+)?)-inch\b/g, (_, size) => t("{0} 英寸", size))
    .replace(/(\d+)(st|nd|rd|th) generation/g, (_, gen, suffix) => t("第{0}代", gen, suffix))
    .replace(/\s*\(Global\)/g, () => t("（全球版）"))
    .replace(/\s*\(China\)/g, () => t("（中国版）"));
}

export function deviceModelLabel(productType) {
  const key=identifier(productType), name=deviceModelName(key);
  return name?`${name} · ${key}`:key||t("型号待读取");
}

export function deviceOSName(productType,version) {
  const key=identifier(productType);
  if(/^iPad\d+,\d+$/.test(key)) {
    const major=Number.parseInt(version,10);
    return Number.isFinite(major)&&major>0&&major<13?'iOS':'iPadOS';
  }
  return /^(?:iPhone|iPod)\d+,\d+$/.test(key)?'iOS':t("系统");
}

export function deviceSubtitle(device) {
  const os=deviceOSName(device?.productType,device?.iosVersion);
  return `${deviceModelLabel(device?.productType)} · ${device?.iosVersion?`${os} ${device.iosVersion}`:t("{0} 版本待读取", os)}`;
}
