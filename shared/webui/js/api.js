import { t, getLocale } from './i18n.js?v=1.1.0-20261219-native-1';
import { serverMessage } from './server-message.js?v=1.1.0-20261219-native-1';
import { createNativeAPI } from './native-api.js?v=1.1.0-20261219-native-1';

// Native single-administrator identity is read from the existing Go session.
// No platform user/role claims or legacy X-CSRF-Token are forwarded.
export { APIError } from './native-api.js?v=1.1.0-20261219-native-1';
const native = createNativeAPI({
  origin: window.location.origin,
  defaultLocale: getLocale(),
  formatMessage: message => serverMessage(message, t(message))
});
export const setCSRF = native.setCSRF;
export const openSession = native.openSession;
export const api = native.api;
export const mutate = native.mutate;
export const downloadURL = native.downloadURL;
