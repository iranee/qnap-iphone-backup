import { getLocale, hasMessage, t } from './i18n.js?v=1.2.0-20261220-native-1';
import messages from './backend-messages.js?v=1.2.0-20261220-native-1';

const escapePattern = value => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const templates = Object.keys(messages).filter(key => /\{0\}/.test(key)).map(key => {
  const pattern = key.split(/\{\d+\}/).map(escapePattern).join('(.+?)');
  return [key, new RegExp(`^${pattern}$`, 'u')];
});

// Apply only to fields that the server uses for application messages. A phone
// name, folder, note or other data from a backup is never a translation key.
export function serverMessage(source, fallback = source, depth = 0) {
  if (typeof source !== 'string' || !source) return source;
  if (getLocale() === 'zh-CN') return source;
  if (hasMessage(source)) return t(source);
  if (source.length <= 2048 && depth < 3) {
    for (const [key, pattern] of templates) {
      const args = pattern.exec(source);
      if (args) return t(key, ...args.slice(1).map(part => serverMessage(part, part, depth + 1)));
    }
  }
  return fallback;
}
