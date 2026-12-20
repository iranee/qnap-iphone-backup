import {t, ht, getLocale} from './i18n.js?v=1.2.0-20261220-native-1';
import {$, escapeHTML as esc, dialog, closeDialog, showDialogError, icon, bytes, date, active, toast} from './ui.js?v=1.2.0-20261220-native-1';
import {api, mutate} from './api.js?v=1.2.0-20261220-native-1';
import {isIdentityError} from './identity-error.js?v=1.2.0-20261220-native-1';
import {nativeHistoryMediaKind, readNativeHistoryMedia} from './native-api.js?v=1.2.0-20261220-native-1';
import {createWorkQueue} from './content-requests.js?v=1.2.0-20261220-native-1';
import {createPreviewCache, capturePreview, shrinkPreview, paintPreview} from './preview-cache.js?v=1.2.0-20261220-native-1';
import {createWheelPager} from './content-scroll.js?v=1.2.0-20261220-native-1';
import {CONNECTION_MODES, connectionModeValue, connectionModeLabel, historyPolicySaveIsComplete, currentOnlyNotice} from './settings-view.js?v=1.2.0-20261220-native-1';

export function nativeConnectionServiceMessage(status) {
  const services = Array.isArray(status?.connection_services) ? status.connection_services : [];
  return services.filter(service => ['usb','wifi'].includes(service.connection) && !(service.health === 'healthy' && service.recovery === 'idle')).map(service => {
    const label = service.connection === 'usb' ? 'USB' : 'Wi-Fi';
    switch (service.recovery) {
      case 'waiting_busy': return t('{0} 服务异常，等待当前设备任务结束后恢复。', label);
      case 'restarting': return t('{0} 服务正在恢复。', label);
      case 'backoff': return t('{0} 服务恢复未成功，稍后自动重试。', label);
      case 'manual_required': return t('{0} 服务自动恢复失败，请检查应用日志。', label);
      default: return t('{0} 服务暂不可用，请检查应用日志。', label);
    }
  }).join(' ');
}

export async function nativeRequest(endpoint, {method = 'GET', body} = {}) {
  if (endpoint !== 'storage' || !['GET','POST'].includes(method)) throw new Error('Invalid native platform request');
  const token = document.querySelector('meta[name="iphonebackup-csrf"]')?.content;
  const response = await fetch('/api/' + endpoint, {
    method, credentials:'same-origin', cache:'no-store', redirect:'error',
    headers:{Accept:'application/json', ...(body ? {'Content-Type':'application/json','X-IPhoneBackup-CSRF':token} : {})},
    body:body ? JSON.stringify(body) : undefined,
    signal:AbortSignal.timeout(30000)
  });
  const result = await response.json();
  if (!response.ok) {
    const error = new Error(result.message || result.error || t('操作失败'));
    error.status = response.status;
    throw error;
  }
  return result;
}

export function showNativeBackupIndex(device, isCurrent, onAuthError) {
  if (!device?.id) return;
  let view;
  const openRawIndex = () => { view = showNativeBackupRawIndex(device,isCurrent,onAuthError); };
  view = showNativeBackupGallery({deviceId:device.id,deviceName:device.name,device,native:{source:{kind:'current'}}},isCurrent,() => {},onAuthError,openRawIndex);
  return {destroy() { view?.destroy(); }, updateDevice(next) { view?.updateDevice(next); if (next?.id === device.id) device = next; }};
}

export function showNativeBackupRawIndex(device, isCurrent, onAuthError) {
  closeDialog();
  const browser = globalThis.IPhoneBackupBackupBrowser, id = device.id, lifetime = new AbortController();
  let closed = false, controller, observer, renderedRows = '';
  const destroy = () => {
    if (closed) return;
    closed = true; lifetime.abort(); controller?.close(id); observer?.disconnect();
    document.removeEventListener('visibilitychange', visibility);
  };
  const visibility = () => controller?.visibilityChanged();
  dialog(`<h2 id="tk-dialog-title">${ht('当前备份文件清单')}</h2><p>${esc(device.name)}</p><p class="tk-sub">${ht('只读取这台设备当前备份目录的概况与文件清单，不代表所选历史版本，也不会读取手机。')}</p><section id="native-backup-index"><p data-index-status role="status"></p><dl class="tk-content-info"><div><dt>${ht('当前备份大小')}</dt><dd data-index-size>—</dd></div><div><dt>${ht('清单条目')}</dt><dd data-index-count>—</dd></div><div><dt>${ht('加密状态')}</dt><dd data-index-encrypted>—</dd></div></dl><p class="tk-sub" data-index-read></p><p class="tk-warning" data-index-detail hidden></p><form class="tk-content-search" data-index-search><input type="search" name="q" aria-label="${ht('搜索路径或域名')}" placeholder="${ht('搜索路径或域名')}" autocomplete="off" enterkeyhint="search"><button type="button" class="tk-link" data-index-clear aria-label="${ht('清空搜索')}">${icon('close')}</button><button type="submit" class="tk-button">${ht('搜索')}</button></form><p class="tk-sub" data-index-preview></p><div class="tk-group" data-index-files></div><div class="tk-dialog-actions"><button type="button" class="tk-button" data-index-prev>${ht('上一页')}</button><span data-index-page></span><button type="button" class="tk-button" data-index-next>${ht('下一页')}</button></div><div class="tk-dialog-actions"><a class="tk-button" data-index-csv download hidden>${ht('下载完整 CSV')}</a><button type="button" class="tk-button" data-index-refresh>${ht('刷新')}</button></div></section>`, {scrollInset:true, resizable:true, onClose:destroy, footer:`<div class="tk-dialog-actions"><button type="button" class="tk-button primary" data-action="close">${ht('关闭')}</button></div>`});
  const root = $('#native-backup-index'), find = name => root.querySelector('[data-index-' + name + ']');
  const usable = () => !closed && root.isConnected && isCurrent();
  const number = value => Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString(getLocale()) : '—';
  const text = (name, value) => { find(name).textContent = value; };
  const statusText = {
    first:'正在读取当前备份…', firstFailed:'当前备份读取失败，请重试。', refreshing:'正在刷新，仍显示上次读取结果。',
    offlineReady:'文件清单已就绪，手机离线也可查看。', failed:'刷新失败，仍显示上次读取结果。',
    encrypted:'加密备份目前只能读取概况，无法列出文件。', encryptedCached:'加密备份仅有此前缓存的文件清单。',
    unavailable:'当前备份目录暂不可读取。', empty:'当前目录没有可读取的备份。'
  };
  controller = browser.create({
    setTimeout, clearTimeout,
    isVisible:() => { if (!usable()) { destroy(); return false; } return !document.hidden; },
    fetch:async (_url, options) => {
      try {
        const data = await api(`devices/${encodeURIComponent(id)}/backup-index`, {method:options.method, signal:lifetime.signal});
        return {ok:true, json:async () => data};
      } catch (error) {
        if (usable() && isIdentityError(error)) { destroy(); onAuthError(error); }
        throw error;
      }
    },
    render:(_id, state) => {
      if (!usable()) return;
      const vm = browser.view(state), data = state.snapshot || {}, overview = data.overview || {}, files = data.file_list || {};
      text('status', t(statusText[vm.scenario] || '读取状态待确认。'));
      text('size', bytes(vm.size)); text('count', number(vm.count));
      text('encrypted', vm.encrypted === null ? t('未提供') : t(vm.encrypted ? '已加密' : '未加密'));
      text('read', [browser.validDate(overview.read_at) ? t('概况读取于 {0}', date(overview.read_at)) : '', browser.validDate(files.read_at) ? t('清单读取于 {0}', date(files.read_at)) : ''].filter(Boolean).join(' · '));
      const codes = [...new Set([overview.message_code, files.message_code, data.refresh?.message_code].filter(Boolean))];
      text('detail', [vm.stale ? t('当前显示的是上次读取结果。') : '', codes.length ? t('原因代码：{0}', codes.join(', ')) : ''].filter(Boolean).join(' '));
      find('detail').hidden = !find('detail').textContent;
      text('preview', files.status === 'available' ? t('已载入 {0} / {1} 条；搜索仅限已载入部分。', number(vm.loaded), number(vm.count)) : '');
      const rows = JSON.stringify(vm.rows), box = find('files');
      if (rows !== renderedRows) {
        renderedRows = rows;
        box.replaceChildren();
        for (const entry of vm.rows) {
          const row = document.createElement('div'), content = document.createElement('div'), path = document.createElement('strong'), domain = document.createElement('p');
          row.className = 'tk-settingrow'; content.style.minWidth = '0'; content.style.overflowWrap = 'anywhere';
          path.textContent = entry.fields ? entry.fields.join(', ') : entry.relative_path || entry.file_id || '—';
          domain.textContent = entry.fields ? '' : entry.domain || ''; domain.hidden = !domain.textContent;
          content.append(path, domain); row.append(content); box.append(row);
        }
        if (!vm.rows.length) { const empty = document.createElement('p'); empty.className = 'tk-empty'; empty.textContent = t('没有可显示的文件。'); box.append(empty); }
      }
      box.setAttribute('aria-busy', String(vm.busy));
      const search = find('search').elements.q;
      search.disabled = files.status !== 'available';
      if (search.value !== state.query) search.value = state.query;
      find('clear').disabled = !state.query;
      find('prev').disabled = vm.page === 0 || !vm.matches;
      find('next').disabled = vm.page === vm.pages - 1 || !vm.matches;
      text('page', t('第 {0} / {1} 页', number(vm.page + 1), number(vm.pages)));
      find('refresh').disabled = vm.busy || !!state.active;
      const url = browser.csvURL(id, data), csv = find('csv');
      csv.hidden = !url;
      if (url) csv.setAttribute('href', url); else csv.removeAttribute('href');
    }
  });
  observer = new MutationObserver(() => { if (!root.isConnected) destroy(); });
  observer.observe($('#tk-dialog'), {childList:true});
  find('search').elements.q.addEventListener('input', event => controller.search(id, event.target.value));
  find('search').addEventListener('submit', event => { event.preventDefault(); controller.search(id, event.currentTarget.elements.q.value); event.currentTarget.elements.q.blur(); });
  find('clear').addEventListener('click', () => controller.search(id, ''));
  find('prev').addEventListener('click', () => controller.page(id, -1));
  find('next').addEventListener('click', () => controller.page(id, 1));
  find('refresh').addEventListener('click', () => controller.refresh(id));
  document.addEventListener('visibilitychange', visibility);
  controller.notify(id, device.native?.backup_index);
  void controller.open(id);
  return {updateDevice(next) {
    if (!usable() || next?.id !== id) { const visible = root.isConnected; destroy(); if (visible) closeDialog(); return; }
    controller.notify(id, next.native?.backup_index);
  }, destroy};
}

export function showNativeRemoveDevice(device, isCurrent, onRemoved, onAuthError) {
  closeDialog();
  let closed = false, busy = false;
  dialog(`<h2 id="tk-dialog-title">${ht('移除设备（保留备份）')}</h2><p>${esc(device.name)}</p><p>${ht('移除后会暂停这台设备的自动备份，并从设备列表隐藏，备份文件都会保留。以后要用，需要接上数据线重新添加，设置会回到默认。')}</p><form id="native-remove-device"><p class="tk-form-error" data-remove-error role="alert" hidden></p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('取消')}</button><button type="submit" class="tk-button primary">${ht('确认移除')}</button></div></form>`, {scrollInset:true, onClose:() => { closed = true; }});
  const root = $('#native-remove-device'), confirm = root.querySelector('[type="submit"]'), cancel = root.querySelector('[data-action="close"]'), errorBox = root.querySelector('[data-remove-error]');
  const usable = () => !closed && root.isConnected && isCurrent();
  root.addEventListener('submit', async event => {
    event.preventDefault();
    if (busy || !usable()) return;
    busy = true; confirm.disabled = cancel.disabled = true; confirm.textContent = t('正在移除…'); errorBox.hidden = true;
    $('#tk-overlay').dataset.dismissible = 'false';
    try {
      await mutate(`devices/${encodeURIComponent(device.id)}/remove`, {});
      if (!usable()) return;
      closeDialog(); onRemoved();
    } catch (error) {
      if (!usable()) return;
      if (isIdentityError(error)) { onAuthError(); return; }
      errorBox.textContent = ['busy','removal_pending'].includes(error.code) ? t('设备正忙，请等待当前操作结束后重试。') : error.message;
      errorBox.hidden = false;
    } finally {
      busy = false;
      if (usable()) {
        confirm.disabled = cancel.disabled = false; confirm.textContent = t('确认移除');
        $('#tk-overlay').dataset.dismissible = 'true';
      }
    }
  });
}

export function showNativeRemovedDevices(isCurrent, onReadd, onAuthError) {
  closeDialog();
  const lifetime = new AbortController();
  let closed = false, items = [], loading = false, observer;
  const destroy = () => { if (closed) return; closed = true; lifetime.abort(); observer?.disconnect(); };
  dialog(`<h2 id="tk-dialog-title">${ht('已移除设备')}</h2><p>${ht('这些是以前添加过、现在已经移除的设备记录。重新添加需要接上数据线，设置会回到默认；备份文件都会保留。')}</p><section id="native-removed-devices"><p data-removed-status role="status" aria-live="polite"></p><p data-removed-error class="tk-form-error" role="alert" hidden></p><div data-removed-list class="tk-group"></div><div class="tk-dialog-actions"><button type="button" class="tk-button" data-removed-refresh>${ht('刷新')}</button><button type="button" class="tk-button primary" data-action="close">${ht('关闭')}</button></div></section>`, {scrollInset:true, onClose:destroy});
  const root = $('#native-removed-devices'), list = root.querySelector('[data-removed-list]'), status = root.querySelector('[data-removed-status]'), errorBox = root.querySelector('[data-removed-error]'), refresh = root.querySelector('[data-removed-refresh]');
  const usable = () => !closed && root.isConnected && isCurrent();
  const showError = error => {
    if (!usable()) return;
    if (isIdentityError(error)) { destroy(); onAuthError(); return; }
    errorBox.textContent = error.message;
    errorBox.hidden = false;
  };
  function render() {
    if (!usable()) return;
    refresh.disabled = loading;
    list.replaceChildren();
    for (const item of items) {
      const row = document.createElement('div'); row.className = 'tk-settingrow';
      const info = document.createElement('div'); info.style.minWidth = '0'; info.style.overflowWrap = 'anywhere';
      const name = document.createElement('strong'); name.textContent = item.name;
      const metadata = document.createElement('p'); metadata.textContent = [item.productType, t('移除时间：{0}',date(item.removedAt)), t('上次备份：{0}',item.lastBackupAt ? date(item.lastBackupAt) : '—'), t('移除时未删除备份。')].filter(Boolean).join(' · ');
      const button = document.createElement('button'); button.type = 'button'; button.className = 'tk-link'; button.style.flexShrink = '0'; button.disabled = loading;
      button.textContent = t('重新添加');
      button.setAttribute('aria-label', `${t('重新添加')} ${item.name}`);
      button.addEventListener('click', () => { if (usable() && !loading) onReadd(); });
      info.append(name,metadata); row.append(info,button); list.append(row);
    }
  }
  async function load() {
    if (!usable() || loading) return;
    loading = true; errorBox.hidden = true; status.textContent = t('正在读取已移除设备…'); render();
    try {
      const data = await api('removed-devices', {signal:lifetime.signal});
      if (!usable()) return;
      items = data.items;
      status.textContent = items.length ? t('已移除 {0} 台设备。',items.length) : t('没有已移除的设备。');
    } catch (error) {
      if (!usable()) return;
      status.textContent = t('读取失败，请重试。'); showError(error);
    } finally { loading = false; render(); }
  }
  refresh.addEventListener('click', load);
  observer = new MutationObserver(() => { if (!root.isConnected) destroy(); });
  observer.observe($('#tk-dialog'), {childList:true});
  void load();
}

export function showNativeHistoryDelete(backup, isCurrent, onDeleted, onRefresh, onAuthError) {
  if (backup?.native?.source?.kind !== 'point' || backup.canDelete !== true) return;
  closeDialog();
  const lifetime = new AbortController(), path = `devices/${encodeURIComponent(backup.deviceId)}/history-points/${encodeURIComponent(backup.id)}`;
  let closed = false, loading = false, writing = false, point = null, observer;
  const destroy = () => { if (closed) return; closed = true; lifetime.abort(); observer?.disconnect(); };
  dialog(`<h2 id="tk-dialog-title">${ht('删除这份历史备份？')}</h2><p>${esc(backup.deviceName)}</p><p class="tk-warning">${ht('将永久删除 NAS 上所选的历史备份，不会删除手机内容、其他版本或整个备份文件夹。此操作无法撤销。')}</p><p class="tk-sub">${ht('若删除的是当前备份，之后只能使用仍保留的其他备份；没有其他可用备份时，需要重新备份。')}</p><form id="native-history-delete"><p data-point-status role="status" aria-live="polite"></p><dl class="tk-content-info" data-point-details hidden><div><dt>${ht('备份时间')}</dt><dd data-point-time></dd></div><div><dt>${ht('完整大小')}</dt><dd data-point-size></dd></div><div data-point-freed-row hidden><dt>${ht('删除后可释放')}</dt><dd data-point-freed></dd></div><div><dt>${ht('加密状态')}</dt><dd data-point-encryption></dd></div></dl><p class="tk-warning" data-point-pinned hidden>${ht('这份备份已固定保留，确认后仍会删除。')}</p><p class="tk-warning" data-point-baseline hidden>${ht('这份备份是增量基线，删除后下一次备份可能需要重新传输完整数据。')}</p><p class="tk-form-error" data-point-error role="alert" hidden></p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('取消')}</button><button type="button" class="tk-button" data-point-refresh>${ht('刷新')}</button><button type="submit" class="tk-button danger" disabled>${ht('确认删除')}</button></div></form>`, {scrollInset:true, onClose:destroy});
  const root = $('#native-history-delete'), find = name => root.querySelector('[data-point-' + name + ']');
  const confirm = root.querySelector('[type="submit"]'), cancel = root.querySelector('[data-action="close"]');
  const usable = () => !closed && root.isConnected && isCurrent();
  function controls() {
    if (!usable()) return;
    confirm.disabled = loading || writing || !point || point.can_delete !== true || point.in_use;
    find('refresh').disabled = loading || writing;
    cancel.disabled = writing;
    confirm.textContent = t(writing ? '正在删除…' : '确认删除');
    $('#tk-overlay').dataset.dismissible = writing ? 'false' : 'true';
  }
  function failure(error, deleting) {
    if (!usable()) return;
    if (isIdentityError(error)) { destroy(); onAuthError(error); return; }
    const hint = error.status === 404 ? '这份备份已不存在，请刷新列表核实。' : error.status === 409 ? '备份状态已变化，请刷新并重新确认。' : deleting ? '未收到删除确认，请先刷新核实结果；不要直接重复删除。' : '读取失败，请重试。';
    find('status').textContent = t(hint);
    find('error').textContent = error.message || t('操作失败'); find('error').hidden = false;
    if (error.status === 404) onRefresh();
  }
  async function load() {
    if (!usable() || loading || writing) return;
    loading = true; point = null;
    find('details').hidden = find('pinned').hidden = find('baseline').hidden = true;
    find('error').hidden = true; find('status').textContent = t('正在读取历史备份…'); controls();
    try {
      const data = await api(path, {signal:lifetime.signal});
      if (!usable()) return;
      if (data.store_id !== backup.native.source.store_id) {
        find('status').textContent = t('备份来源已变化，请关闭窗口并刷新列表。'); onRefresh(); return;
      }
      point = data;
      find('time').textContent = data.completion_unknown || data.completed_at.startsWith('0001-') ? t('时间未知') : date(data.completed_at);
      find('size').textContent = bytes(data.bytes_known ? data.bytes : null);
      find('freed-row').hidden = data.usage_known !== true;
      find('freed').textContent = data.usage_known === true ? bytes(data.exclusive_bytes) : '';
      find('encryption').textContent = t(data.encryption === 'encrypted' ? '已加密' : data.encryption === 'unencrypted' ? '未加密' : '未提供');
      find('details').hidden = false; find('pinned').hidden = !data.pinned; find('baseline').hidden = !data.baseline;
      find('status').textContent = t(data.can_delete && !data.in_use ? '请核对备份信息后确认删除。' : '这份备份正在使用或暂不允许删除，请刷新后重试。');
    } catch (error) { failure(error, false); }
    finally { loading = false; controls(); }
  }
  root.addEventListener('submit', async event => {
    event.preventDefault();
    if (!usable() || loading || writing || !point || !point.can_delete || point.in_use) return;
    const revision = point.revision; point = null; writing = true; find('error').hidden = true; controls();
    try {
      await mutate(path, {revision,confirm:backup.id}, 'DELETE');
      if (!usable()) return;
      closeDialog(); onDeleted();
    } catch (error) { failure(error, true); }
    finally { writing = false; controls(); }
  });
  find('refresh').addEventListener('click', load);
  observer = new MutationObserver(() => { if (!root.isConnected) destroy(); });
  observer.observe($('#tk-dialog'), {childList:true});
  void load();
}

// Own every preview request and object URL, including detached video thumbnail decoders.
export function createNativeHistoryMedia(root, {valid, onError, readMedia = readNativeHistoryMedia, viewport = null}) {
  const queue = createWorkQueue(2), records = new Map(), cache = createPreviewCache();
  let watcher = null, epoch = 0, memory = 0;
  const isThumbnail = node => node.dataset.historyThumbnail === 'true' || node.tagName === 'CANVAS';
  const cacheKey = node => node.dataset.historyMedia + '\n' + (node.dataset.historyCacheKey || '');
  function trim() {
    for (const [node,record] of records) {
      if (records.size <= 96 && memory <= 48 * 1024 ** 2) break;
      if (!record.visible && node.dataset.historyState === 'ready') release(node);
    }
  }
  const stopVideo = video => { video.pause(); video.removeAttribute('src'); video.load(); };
  function placeholder(node) {
    const parent = node.parentElement;
    if (!parent || parent.querySelector('.tk-media-placeholder')) return;
    const hint = document.createElement('span'); hint.className = 'tk-media-placeholder';
    hint.setAttribute('aria-hidden','true'); hint.innerHTML = icon(node.dataset.historyKind === 'video' ? 'video' : 'image');
    parent.append(hint);
  }
  function release(node) {
    node.dataset.historyState = 'idle'; node.onload = node.onerror = node.onloadeddata = null;
    const record = records.get(node);
    if (!record) return;
    records.delete(node); record.controller.abort();
    if (record.url) { URL.revokeObjectURL(record.url); memory -= record.size; node.removeAttribute('src'); }
    if (record.video) stopVideo(record.video);
    if (node.tagName === 'CANVAS') { node.width = 0; node.height = 0; }
  }
  function schedule(node) {
    if (records.has(node)) { records.get(node).visible = true; return; }
    if (!valid()) return;
    const record = {controller:new AbortController(),size:0,visible:true}, version = epoch;
    records.set(node,record);
    node.dataset.historyState = 'loading'; node.hidden = false;
    node.parentElement?.querySelector('.tk-preview-error')?.remove();
    queue.add(async signal => {
      const abort = () => record.controller.abort(); signal.addEventListener('abort',abort,{once:true});
      if (signal.aborted) abort();
      const current = () => version === epoch && records.get(node) === record && !record.controller.signal.aborted && valid() && node.isConnected;
      const timeout = setTimeout(abort,20000);
      try {
        if (!current()) return;
        const isVideo = node.dataset.historyKind === 'video', thumbnail = isThumbnail(node), key = cacheKey(node);
        const cached = thumbnail ? await cache.read(node.dataset.historyMedia,key,record.controller.signal) : null;
        if (!current()) return;
        if (cached && isVideo) {
          await paintPreview(node,cached,current);
          if (current()) { node.dataset.historyState = 'ready'; trim(); }
          return;
        }
        let result = cached || await readMedia(node.dataset.historyMedia,{signal:record.controller.signal,video:isVideo});
        if (!current()) return;
        if (!isVideo && ['image/heic','image/heif'].includes(result.type)) {
          const {decodeNativeImage} = await import('./native-image.js?v=1.2.0-20261220-native-1');
          result = await decodeNativeImage(result,{signal:record.controller.signal,thumbnail:node.dataset.historyThumbnail === 'true'});
          if (!current()) return;
        }
        node.hidden = false; node.parentElement?.querySelector('.tk-preview-error')?.remove();
        if (isVideo) {
          if (node.tagName === 'VIDEO') {
            record.video = node;
            node.onloadeddata = () => { if (current()) node.dataset.historyState = 'ready'; };
            node.src = result;
            node.onerror = async () => {
              if (!current()) return;
              try { await readMedia(node.dataset.historyMedia,{signal:record.controller.signal,video:true}); }
              catch (error) { if (current()) onError(error); }
              if (current()) unavailable(node);
            };
          } else {
            const video = document.createElement('video'); record.video = video;
            video.muted = true; video.playsInline = true; video.preload = 'auto';
            await new Promise((resolve,reject) => {
              const done = error => {
                record.controller.signal.removeEventListener('abort',cancelled);
                video.onloadedmetadata = video.onloadeddata = video.onseeked = video.onerror = null;
                error ? reject(error) : resolve();
              };
              const cancelled = () => done(new DOMException('Aborted','AbortError'));
              record.controller.signal.addEventListener('abort',cancelled,{once:true});
              video.onloadedmetadata = () => {
                // Safari may not decode a frame from preload alone; seek without autoplay.
                try { video.currentTime = Number.isFinite(video.duration) && video.duration > 0 ? Math.min(0.1,video.duration / 2) : 0; }
                catch (error) { done(error); }
              };
              video.onloadeddata = video.onseeked = () => { if (!video.seeking && video.readyState >= 2) done(); };
              video.onerror = () => done(new Error('Video preview unavailable'));
              video.src = result; video.load();
            });
            if (current()) {
              if (!video.videoWidth || !video.videoHeight) throw new Error('Video preview unavailable');
              const scale = Math.min(1,240 / Math.max(video.videoWidth,video.videoHeight));
              node.width = Math.max(1,Math.round(video.videoWidth * scale)); node.height = Math.max(1,Math.round(video.videoHeight * scale));
              node.getContext('2d').drawImage(video,0,0,node.width,node.height);
              node.dataset.historyState = 'ready';
              stopVideo(video); record.video = null;
              const blob = await capturePreview(node).catch(() => null);
              if (current() && blob) await cache.save(node.dataset.historyMedia,key,blob,record.controller.signal);
              trim();
            }
            if (record.video) { stopVideo(video); record.video = null; }
          }
        } else {
          const generated = thumbnail && !cached ? await shrinkPreview(result).catch(() => null) : null;
          result = generated || result;
          if (!current()) return;
          while (memory + result.size > 48 * 1024 ** 2) {
            const old = [...records].find(([other,r]) => other !== node && r.url);
            if (!old) break;
            unavailable(old[0]);
          }
          record.url = URL.createObjectURL(result); record.size = result.size; memory += result.size;
          node.onload = () => { if (current()) { node.dataset.historyState = 'ready'; trim(); } };
          node.onerror = () => { if (current()) unavailable(node); }; node.src = record.url;
          if (generated) await cache.save(node.dataset.historyMedia,key,generated,record.controller.signal);
        }
      } catch (error) {
        if (current()) { onError(error); if (current()) unavailable(node); }
        else if (version === epoch && records.get(node) === record && valid()) unavailable(node);
      } finally { clearTimeout(timeout); signal.removeEventListener('abort',abort); }
    });
  }
  function unavailable(node) {
    release(node); node.hidden = true; node.dataset.historyState = 'error';
    const parent = node.parentElement;
    if (parent && !parent.querySelector('.tk-preview-error')) {
      const hint = document.createElement('span'); hint.className = 'tk-preview-error';
      hint.textContent = t('预览暂不可用，请下载原件。'); parent.append(hint);
    }
  }
  return {
    refresh() {
      for (const node of records.keys()) if (!node.isConnected) release(node);
      watcher?.disconnect();
      for (const node of root.querySelectorAll('[data-history-media]')) placeholder(node);
      if (typeof IntersectionObserver !== 'function') {
        for (const node of root.querySelectorAll('[data-history-media]')) unavailable(node);
        return; // Never eagerly load the entire page as a fallback.
      }
      watcher = new IntersectionObserver(entries => {
        for (const entry of entries) {
          if (entry.isIntersecting) schedule(entry.target);
          else if (isThumbnail(entry.target) && entry.target.dataset.historyState === 'ready' && records.has(entry.target)) {
            records.get(entry.target).visible = false; trim();
          } else release(entry.target);
        }
      },{root:viewport || root.closest('.tk-history-body') || root.closest('.tk-dialog-scroll') || null,rootMargin:'0px'});
      for (const node of root.querySelectorAll('[data-history-media]')) watcher.observe(node);
    },
    pause() { watcher?.disconnect(); queue.reset(); for (const node of records.keys()) if (node.dataset.historyState !== 'ready') release(node); },
    reset(clear = false) { epoch++; watcher?.disconnect(); watcher = null; queue.reset(); for (const node of records.keys()) release(node); if (clear) cache.clear(); }
  };
}

export function showNativeHistoryDetail(backup, isCurrent, onRefresh, onAuthError) {
  if (backup?.native?.source?.kind !== 'point') return;
  return showNativeBackupGallery(backup,isCurrent,onRefresh,onAuthError);
}

// Explicit sources share browsing only. Current backups never acquire history-management capabilities.
function showNativeBackupGallery(backup, isCurrent, onRefresh, onAuthError, openRawIndex) {
  const source = backup?.native?.source?.kind;
  if (!['point','current'].includes(source)) return;
  const currentBackup = source === 'current';
  closeDialog();
  const lifetime = new AbortController(), path = `devices/${encodeURIComponent(backup.deviceId)}/` + (currentBackup ? 'current-backup' : `history-points/${encodeURIComponent(backup.id)}`);
  let closed = false, loading = false, writing = false, point = null, preview = null, check = null, exported = null, downloadRequested = false, observer;
  let browsing = currentBackup, filesLoading = false, filesController = null, filesGeneration = 0, filesPage = null;
  let filesRevision = '', filesCategory = 'photos', filesQuery = '', filesOffsets = [0], filesIndex = 0, filesNeedsRefresh = false, sourceChanged = false;
  let media = null, wheelPager = null, selectedMedia = null, autoOpened = false;
  // Index notifications are invalidation hints, not the files endpoint's revision.
  const deviceVersion = device => JSON.stringify([device?.native?.backup_index?.source_key || '',device?.native?.backup_index?.revision || '',device?.lastBackupAt || '',device?.backingUp === true || device?.native?.backing_up === true]);
  let observedDeviceVersion = deviceVersion(backup.device);
  const fileLabels = {all:'全部文件',photos:'照片',videos:'视频',audio:'音频',documents:'文档',databases:'数据库文件', 'app-data':'应用数据文件',other:'其他文件'};
  const invalidateFiles = () => { filesGeneration++; filesController?.abort(); filesController = null; media?.reset(true); selectedMedia = null; filesLoading = false; filesPage = null; filesRevision = ''; filesOffsets = [0]; filesIndex = 0; };
  const destroy = () => { if (closed) return; closed = true; invalidateFiles(); wheelPager?.destroy(); lifetime.abort(); observer?.disconnect(); find('files-list').replaceChildren(); find('files-detail').replaceChildren(); };
  dialog(`<section id="native-history-detail"><header class="tk-history-head"><div><h2 id="tk-dialog-title">${ht(currentBackup ? '浏览备份' : '历史备份详情')}</h2><p>${esc(backup.deviceName)}</p></div><button type="button" class="tk-button" data-action="close">${ht('关闭')}</button></header><div class="tk-history-body" data-history-body><details class="tk-history-help"><summary>${ht('浏览说明')}</summary><p class="tk-sub">${ht(currentBackup ? '浏览 NAS 上这台设备的当前备份，无需开启历史保留。' : '这里只查看所选历史版本的记录与文件；清单检查不等于完整校验，不支持还原。')}</p><p class="tk-sub">${ht('这里不是手机实时相册，也不代表系统相簿。')}</p><p class="tk-sub">${ht('HEIC 照片在浏览器内转换预览，不修改原件；无法预览的格式仍可下载。')}</p><details class="tk-backup-export-help"><summary>${ht('高级：原始文件清单')}</summary><p class="tk-content-muted">${ht(currentBackup ? '只按类型浏览当前备份中的文件，不解析短信、联系人或数据库内容，不读取手机，也不还原。' : '只按类型浏览所选历史备份中的文件，不解析短信、联系人或数据库内容，不读取手机，也不还原。')}</p><div class="tk-history-raw-types">${Object.keys(fileLabels).filter(id => !['photos','videos'].includes(id)).map(id => `<button type="button" class="tk-button" data-history-category="${id}">${ht(fileLabels[id])}</button>`).join('')}${currentBackup && openRawIndex ? `<button type="button" class="tk-button" data-history-raw-index>${ht('当前备份文件清单')}</button>` : ''}</div></details></details><button type="button" class="tk-button primary" data-history-browse disabled>${ht('查看照片与视频')}</button><p class="tk-sub" data-history-browse-note></p><details data-history-management class="tk-backup-export-help"><summary>${ht('备份管理')}</summary><dl class="tk-content-info" data-history-details hidden><div><dt>${ht('备份时间')}</dt><dd data-history-time></dd></div><div><dt>${ht('完整大小')}</dt><dd data-history-size></dd></div><div data-history-added-row hidden><dt>${ht('本版本新增占用')}</dt><dd data-history-added></dd></div><div data-history-freed-row hidden><dt>${ht('删除后可释放')}</dt><dd data-history-freed></dd></div><div><dt>${ht('加密状态')}</dt><dd data-history-encryption></dd></div><div><dt>${ht('保留状态')}</dt><dd data-history-retention></dd></div></dl><p data-history-evidence class="tk-sub"></p><p data-history-check role="status" aria-live="polite"></p><p class="tk-sub">${ht('清单检查会读取 NAS 上的元数据、清单及文件存在性，不验证全部文件内容，不写入手机。关闭窗口不会停止后台检查。')}</p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-history-pin disabled>${ht('固定保留')}</button><button type="button" class="tk-button" data-history-start-check disabled>${ht('开始清单检查')}</button><button type="button" class="tk-button" data-history-cancel-check hidden>${ht('停止检查')}</button><button type="button" class="tk-button" data-history-export disabled>${ht('准备导出')}</button></div></details><section data-history-files-section hidden><form class="tk-content-search" data-history-files-search><select name="category" hidden aria-label="${ht('文件类型')}">${Object.entries(fileLabels).map(([id,label]) => `<option value="${id}"${id === 'photos' ? ' selected' : ''}>${ht(label)}</option>`).join('')}</select><input type="search" name="q" aria-label="${ht('搜索路径或域名')}" placeholder="${ht('搜索路径或域名')}" autocomplete="off" enterkeyhint="search"><button type="button" class="tk-link" data-history-files-clear aria-label="${ht('清空搜索')}">${icon('close')}</button><button type="submit" class="tk-button" data-history-files-submit>${ht('搜索')}</button></form><div class="tk-photo-layout"><nav class="tk-album-list" data-history-files-categories aria-label="${ht('文件类型')}">${['photos','videos'].map(id => `<button type="button" data-history-category="${id}">${ht(fileLabels[id])}</button>`).join('')}</nav><div class="tk-photo-results"><div class="tk-photo-grid" data-history-files-list></div><div data-history-files-detail hidden></div></div></div></section><section data-history-preview hidden><p class="tk-warning" data-history-unpin-warning></p><ul data-history-affected></ul><div class="tk-dialog-actions"><button type="button" class="tk-button" data-history-discard-preview>${ht('取消')}</button><button type="button" class="tk-button danger" data-history-confirm-unpin>${ht('确认取消固定')}</button></div></section><section data-history-export-section hidden><p data-history-export-status role="status" aria-live="polite"></p><p class="tk-sub">${ht('导出链接仅可使用一次，准备后 5 分钟内有效，不支持断点续传。加密备份导出后仍需原备份密码。服务器传输结束不代表浏览器已保存文件。')}</p><div class="tk-dialog-actions"><a class="tk-button primary" data-history-download download hidden>${ht('下载备份')}</a><button type="button" class="tk-button" data-history-cancel-export hidden>${ht('取消导出')}</button></div></section></div><footer class="tk-history-foot"><div class="tk-history-feedback"><p data-history-status role="status" aria-live="polite"></p><p data-history-files-status role="status" aria-live="polite"></p><p class="tk-form-error" data-history-files-error role="alert" hidden></p><p class="tk-form-error" data-history-error role="alert" hidden></p></div><div class="tk-history-foot-controls"><div data-history-pagination class="tk-history-pagination"><button type="button" class="tk-button" data-history-files-prev>${ht('上一页')}</button><span data-history-files-page role="status" aria-live="polite"></span><button type="button" class="tk-button" data-history-files-next>${ht('下一页')}</button><button type="button" class="tk-button tk-history-refresh" data-history-files-refresh aria-label="${ht('刷新文件清单')}" title="${ht('刷新文件清单')}">${icon('refresh')}</button></div><button type="button" class="tk-button" data-history-files-back>${ht('返回详情')}</button><button type="button" class="tk-button" data-history-refresh>${ht('刷新')}</button></div></footer></section>`, {resizable:true, onClose:destroy});
  const root = $('#native-history-detail'), find = name => root.querySelector('[data-history-' + name + ']'), cancel = root.querySelector('[data-action="close"]');
  const usable = () => !closed && root.isConnected && isCurrent();
  const exportLive = () => exported && ['ready','streaming'].includes(exported.state);
  const checkRunning = () => check?.result.state === 'running';
  // For current backups, only the files endpoint can determine readability/encryption.
  const canBrowse = () => !sourceChanged && (currentBackup || point?.state === 'normal' && point.encryption === 'unencrypted');
  const fileErrorStatus = error => {
    if (error.code === 'api.backup_index_encrypted') return t('备份已加密或加密状态未知，暂不能浏览照片与视频。');
    if (['busy','api.busy'].includes(error.code) || [423,429].includes(error.status)) return t('备份正忙，请等待当前操作结束后刷新。');
    if (currentBackup && error.status === 404) return t('当前目录没有可读取的备份。');
    return t(error.status === 409 ? '文件清单已变化，请刷新后重新浏览。' : '文件读取失败，请重试。');
  };
  const fileForm = find('files-search');
  fileForm.elements.category.value = 'photos';
  const categoryButtons = Array.from(root.querySelectorAll('[data-history-category]'));
  media = createNativeHistoryMedia(find('files-section'),{valid:() => usable() && browsing && canBrowse() && !!filesPage,
    onError:error => {
      if (!usable() || !browsing) return;
      if (isIdentityError(error)) { invalidateFiles(); renderFilePage(); destroy(); onAuthError(error); return; }
      if ([404,409,423,429].includes(error.status)) {
        invalidateFiles(); filesNeedsRefresh = true; renderFilePage();
        find('files-status').textContent = fileErrorStatus(error);
        find('files-error').textContent = error.message || t('操作失败'); find('files-error').hidden = false; render();
      }
    }});
  wheelPager = createWheelPager(find('body'),{
    valid:() => usable() && browsing && !selectedMedia && !loading && !writing && !filesLoading && !filesNeedsRefresh && canBrowse(),
    canMove:direction => !!filesPage && (direction > 0 ? !!filesPage.next_offset : filesIndex > 0),
    move:async direction => {
      const previous = filesPage;
      await loadFiles(direction > 0 ? filesPage.next_offset : filesOffsets[filesIndex - 1],filesIndex + direction);
      return !!filesPage && filesPage !== previous;
    }
  });
  function renderFiles() {
    if (!usable()) return;
    find('files-section').hidden = !browsing;
    find('pagination').hidden = !browsing || !!selectedMedia;
    find('refresh').hidden = browsing;
    const blocked = loading || writing || filesLoading || !canBrowse();
    for (const control of fileForm.elements) control.disabled = blocked || filesNeedsRefresh;
    for (const button of categoryButtons) {
      button.disabled = blocked || filesNeedsRefresh;
      if (button.dataset.historyCategory === filesCategory) button.setAttribute('aria-current','true'); else button.removeAttribute('aria-current');
    }
    find('files-list').hidden = !!selectedMedia;
    find('files-detail').hidden = !selectedMedia;
    find('files-clear').disabled = blocked || filesNeedsRefresh || !fileForm.elements.q.value;
    find('files-refresh').disabled = blocked;
    find('files-prev').disabled = blocked || !filesPage || filesIndex === 0;
    find('files-next').disabled = blocked || !filesPage?.next_offset;
    find('files-list').setAttribute('aria-busy',String(filesLoading));
    find('files-list').inert = filesLoading;
    find('files-detail').inert = filesLoading;
    find('files-status').hidden = !browsing;
  }
  const pageCurrent = page => usable() && browsing && canBrowse() && !loading && !writing && !filesLoading && filesPage === page;
  function downloadLink(entry, page) {
    const link = document.createElement('a'); link.className = 'tk-button'; link.textContent = t('下载原件');
    link.setAttribute('href',entry.download_url); link.setAttribute('download','');
    link.addEventListener('click',event => { if (!pageCurrent(page)) event.preventDefault(); });
    return link;
  }
  function mediaNode(entry, detail = false) {
    const kind = nativeHistoryMediaKind(entry);
    if (!kind || !entry.preview_url) {
      const hint = document.createElement('span'); hint.className = 'tk-preview-error'; hint.textContent = t('预览暂不可用，请下载原件。'); return hint;
    }
    const node = document.createElement(kind === 'image' ? 'img' : detail ? 'video' : 'canvas');
    node.dataset.historyMedia = entry.preview_url; node.dataset.historyKind = kind; node.dataset.historyThumbnail = String(!detail);
    if (kind === 'image') { node.alt = detail ? entry.relative_path.split('/').pop() : ''; node.loading = 'lazy'; node.decoding = 'async'; }
    else if (detail) { node.controls = true; node.playsInline = true; node.preload = 'none'; }
    else { node.setAttribute('role','img'); node.setAttribute('aria-label',t('视频')); }
    return node;
  }
  function showMedia(entry, page, opener) {
    if (!pageCurrent(page)) return;
    media.reset(); selectedMedia = entry;
    const detail = find('files-detail'); detail.replaceChildren();
    const back = document.createElement('button'); back.type = 'button'; back.className = 'tk-button'; back.textContent = t('返回照片与视频');
    back.addEventListener('click',() => { if (!usable()) return; selectedMedia = null; detail.replaceChildren(); media.reset(); renderFiles(); media.refresh(); opener.focus(); });
    const layout = document.createElement('div'), stage = document.createElement('div'), info = document.createElement('aside'), name = document.createElement('h4'), pathText = document.createElement('p'), domain = document.createElement('p');
    layout.className = 'tk-photo-detail'; stage.className = 'tk-photo-stage'; pathText.className = domain.className = 'tk-content-muted';
    name.textContent = entry.relative_path.split('/').pop(); pathText.textContent = entry.relative_path; domain.textContent = entry.domain;
    stage.append(mediaNode(entry,true)); info.append(name,pathText,domain,downloadLink(entry,page)); layout.append(stage,info); detail.append(back,layout);
    renderFiles(); media.refresh(); back.focus();
  }
  function renderFilePage() {
    media?.reset(); selectedMedia = null; find('files-detail').replaceChildren();
    const box = find('files-list'); box.replaceChildren();
    const gallery = ['photos','videos'].includes(filesCategory); box.className = gallery ? 'tk-photo-grid' : 'tk-group';
    find('files-page').textContent = '';
    if (!filesPage) {
      for (const option of fileForm.elements.category.options) option.textContent = t(fileLabels[option.value]);
      for (const button of categoryButtons) button.textContent = t(fileLabels[button.dataset.historyCategory]);
      return;
    }
    const page = filesPage;
    for (const entry of page.entries) {
      if (gallery) {
        const tile = document.createElement('button'), thumb = document.createElement('span'), name = document.createElement('span');
        tile.type = 'button'; tile.className = 'tk-photo-item'; thumb.className = 'tk-photo-thumb'; name.className = 'tk-photo-name';
        name.textContent = entry.relative_path.split('/').pop(); tile.title = entry.relative_path;
        thumb.append(mediaNode(entry));
        if (entry.category === 'videos') { const label = document.createElement('span'); label.className = 'tk-photo-video'; label.textContent = t('视频'); thumb.append(label); }
        tile.append(thumb,name); tile.addEventListener('click',() => showMedia(entry,page,tile)); box.append(tile);
      } else {
        const row = document.createElement('div'), info = document.createElement('div'), name = document.createElement('strong'), domain = document.createElement('p');
        row.className = 'tk-settingrow'; info.style.minWidth = '0'; info.style.overflowWrap = 'anywhere';
        name.textContent = entry.relative_path; domain.textContent = entry.domain;
        info.append(name,domain); row.append(info,downloadLink(entry,page)); box.append(row);
      }
    }
    if (!page.entries.length) {
      const empty = document.createElement('p'); empty.className = 'tk-empty';
      empty.textContent = t(currentBackup && !filesQuery && gallery ? '当前备份中没有此类型的照片或视频。' : '没有匹配的文件。'); box.append(empty);
    }
    const number = value => value.toLocaleString(getLocale());
    find('files-page').textContent = t('显示 {0}–{1} / {2} 个匹配文件',number(page.entries.length ? page.offset + 1 : 0),number(page.entries.length ? page.offset + page.entries.length : 0),number(page.total));
    for (const item of page.categories) {
      const label = t('{0}（{1}）',t(fileLabels[item.id]),number(item.count));
      const option = Array.from(fileForm.elements.category.options).find(option => option.value === item.id);
      if (option) option.textContent = label;
      const button = categoryButtons.find(button => button.dataset.historyCategory === item.id); if (button) button.textContent = label;
    }
    media.refresh();
  }
  async function loadFiles(offset = 0, index = 0, reset = false) {
    if (!usable() || !browsing || loading || writing || filesLoading || !canBrowse() || filesNeedsRefresh && !reset) return;
    if (reset) {
      filesCategory = fileForm.elements.category.value; filesQuery = fileForm.elements.q.value;
      filesRevision = ''; filesOffsets = [0]; filesIndex = 0; filesNeedsRefresh = false;
    }
    const generation = ++filesGeneration, controller = new AbortController();
    filesController = controller; filesLoading = true;
    find('files-error').hidden = true; find('files-status').textContent = t(currentBackup ? '正在读取当前备份…' : '正在读取历史备份文件…'); render();
    const params = new URLSearchParams({category:filesCategory,q:filesQuery,offset:String(offset)});
    if (filesRevision) params.set('revision',filesRevision);
    const current = () => usable() && browsing && generation === filesGeneration;
    try {
      const data = await api(path + '/files?' + params,{signal:controller.signal});
      if (!current()) return;
      if (currentBackup ? data.point_id !== '' || data.store_id !== '' || data.udid !== backup.deviceId : data.store_id !== backup.native.source.store_id) {
        sourceChanged = true; point = null; onRefresh();
        throw Object.assign(new Error(t('备份来源已变化，请关闭窗口并刷新列表。')),{status:409});
      }
      filesPage = data; filesRevision = data.revision; filesIndex = index;
      filesOffsets = filesOffsets.slice(0,index + 1); filesOffsets[index] = offset;
      find('files-status').textContent = ''; renderFilePage();
    } catch (error) {
      if (!current()) return;
      filesPage = null; renderFilePage();
      if (isIdentityError(error)) { destroy(); onAuthError(error); return; }
      if (error.status === 409) { filesRevision = ''; filesOffsets = [0]; filesIndex = 0; filesNeedsRefresh = true; }
      find('files-status').textContent = fileErrorStatus(error);
      find('files-error').textContent = error.message || t('操作失败'); find('files-error').hidden = false;
    } finally {
      if (current()) { filesLoading = false; filesController = null; render(); }
    }
  }
  function render() {
    if (!usable()) return;
    const busy = loading || writing || filesLoading;
    find('refresh').disabled = busy; cancel.disabled = writing;
    find('management').hidden = currentBackup;
    find('files-back').hidden = currentBackup || !browsing;
    find('browse').hidden = currentBackup || browsing || !!point && !canBrowse();
    find('browse').disabled = busy || !canBrowse() || browsing;
    find('browse-note').textContent = point && !canBrowse() ? t('仅正常且未加密的历史备份可浏览文件；加密或未知状态仍可按可用性整份导出。') : '';
    renderFiles();
    $('#tk-overlay').dataset.dismissible = writing ? 'false' : 'true';
    find('pin').disabled = busy || !point?.can_pin || !!preview || checkRunning();
    find('pin').textContent = t(point?.pinned ? '取消固定' : '固定保留');
    find('start-check').disabled = busy || !point?.can_check || point.in_use || checkRunning() || !!preview;
    find('cancel-check').hidden = !checkRunning(); find('cancel-check').disabled = busy || !point;
    find('export').disabled = busy || !point?.can_export || exportLive() || !!preview;
    find('confirm-unpin').disabled = busy || !preview; find('discard-preview').disabled = busy;
    find('preview').hidden = !preview;
    find('export-section').hidden = !exported;
    find('cancel-export').hidden = !exportLive(); find('cancel-export').disabled = busy;
    const link = find('download'), downloadable = !busy && !downloadRequested && exported?.can_download && Date.parse(exported.expires_at) > Date.now();
    link.hidden = !downloadable;
    if (downloadable) link.setAttribute('href', exported.download_url); else link.removeAttribute('href');
    if (point) {
      find('details').hidden = false;
      find('time').textContent = point.completion_unknown || point.completed_at.startsWith('0001-') ? t('时间未知') : date(point.completed_at);
      find('size').textContent = bytes(point.bytes_known ? point.bytes : null);
      find('added-row').hidden = find('freed-row').hidden = point.usage_known !== true;
      find('added').textContent = point.usage_known === true ? bytes(point.added_bytes) : '';
      find('freed').textContent = point.usage_known === true ? bytes(point.exclusive_bytes) : '';
      find('encryption').textContent = t(point.encryption === 'encrypted' ? '已加密' : point.encryption === 'unencrypted' ? '未加密' : '未提供');
      find('retention').textContent = [t(point.pinned ? '已固定保留' : '未固定'), point.baseline ? t('增量基线') : '', point.in_use ? t('正在使用') : ''].filter(Boolean).join(' · ');
      const evidence = point.review_attempt?.state ? point.review_attempt : point.review?.state ? point.review : point.check;
      const completed = point.review;
      find('evidence').textContent = [evidence?.state ? t('最近检查记录：{0}', evidenceText(evidence)) : t('没有检查记录。'),
        completed?.state && completed !== evidence ? t('上次完成的检查：{0}', evidenceText(completed)) : '',
        point.review_save_failed ? t('检查结果未可靠保存，请刷新核实。') : ''].filter(Boolean).join(' ');
    }
    find('check').textContent = check ? checkRunning() ? t('正在检查备份清单，可刷新查看结果。') :
      [evidenceText(check.result), check.saved ? '' : t('检查结果未可靠保存，请刷新核实。')].filter(Boolean).join(' ') : '';
    if (exported) {
      const labels = {ready:'导出已准备，请在链接过期前下载。',streaming:'服务器正在传输，请在浏览器中查看下载。',transferred:'服务器传输已结束，请在浏览器中确认文件已保存。',expired:'导出链接已过期，请重新准备。',cancelled:'导出已取消。',failed:'导出未完成，请重新准备。'};
      find('export-status').textContent = [t(labels[exported.state]), exported.state === 'ready' && !exported.can_download ? t('其他导出正在传输，请稍后刷新。') : '',
        downloadRequested && exported.state === 'ready' ? t('下载已交给浏览器，请刷新查看服务器传输结果。') : '', exported.download_error || ''].filter(Boolean).join(' ');
    }
  }
  function evidenceText(result) {
    const state = {passed:'检查通过',issues:'检查发现问题',unavailable:'检查未完成',running:'正在检查'};
    const scope = result.kind || result.scope;
    return [t(scope === 'manifest' ? '清单检查' : scope === 'quick' ? '快速检查' : '检查记录'), t(state[result.state] || '结果未知'),
      result.reason || '', result.checked_at && !result.checked_at.startsWith('0001-') ? date(result.checked_at) : ''].filter(Boolean).join(' · ');
  }
  function failure(error, uncertain = false) {
    if (!usable()) return;
    if (isIdentityError(error)) { destroy(); onAuthError(error); return; }
    invalidateFiles(); renderFilePage();
    if (error.status === 409) filesNeedsRefresh = true;
    if (browsing) find('files-status').textContent = t('文件读取失败，请重试。');
    find('error').textContent = error.message || t('操作失败'); find('error').hidden = false;
    find('status').textContent = t(error.status === 409 ? '备份状态已变化，请刷新并重新确认。' : uncertain ? '未收到操作确认，请先刷新核实结果，不要重复提交。' : '读取失败，请重试。');
  }
  async function load() {
    if (!usable() || loading || writing || filesLoading || sourceChanged) return;
    if (currentBackup) { await loadFiles(0,0,true); return; }
    loading = true; preview = null; point = null; find('details').hidden = true;
    if (browsing) {
      invalidateFiles(); filesNeedsRefresh = true; renderFilePage();
      find('files-status').textContent = t('文件清单已变化，请刷新后重新浏览。');
    }
    find('error').hidden = true; find('status').textContent = t('正在读取历史备份…'); render();
    try {
      const data = await api(path,{signal:lifetime.signal});
      if (!usable()) return;
      if (data.store_id !== backup.native.source.store_id) { sourceChanged = true; onRefresh(); throw new Error(t('备份来源已变化，请关闭窗口并刷新列表。')); }
      point = data;
      if (!canBrowse()) { invalidateFiles(); renderFilePage(); if (browsing) find('files-status').textContent = t('这份历史备份暂不可浏览文件。'); }
      render();
      try { const result = await api(path + '/check',{signal:lifetime.signal}); if (!usable()) return; check = result; }
      catch (error) { if (error.status !== 410) throw error; check = null; }
      if (exported) {
        try { const result = await api(path + '/exports/' + exported.id,{signal:lifetime.signal}); if (!usable()) return; exported = result; }
        catch (error) { if (error.status !== 410) throw error; exported = null; downloadRequested = false; }
      }
      if (!usable()) return;
      find('status').textContent = '';
    } catch (error) { failure(error); }
    finally {
      loading = false; render();
      if (usable() && canBrowse() && !autoOpened) { autoOpened = true; browsing = true; render(); void loadFiles(0,0,true); }
    }
  }
  async function perform(action) {
    if (currentBackup || !usable() || loading || writing || filesLoading || !point) return;
    if (action === 'pin' && (!point.can_pin || checkRunning()) || action === 'check' && (!point.can_check || point.in_use || checkRunning()) ||
        action === 'cancel-check' && !checkRunning() || action === 'export' && (!point.can_export || exportLive()) ||
        action === 'cancel-export' && !exportLive() || action === 'unpin' && !preview) return;
    writing = true; find('error').hidden = true; render();
    let refresh = false;
    try {
      const options = {signal:lifetime.signal};
      if (action === 'pin' && point.pinned) {
        const result = await mutate(path + '/pin-preview',{revision:point.revision,pinned:false},'POST',options);
        if (!usable()) return;
        preview = result; find('unpin-warning').textContent = t('取消固定后，保留策略可能自动清理 {0} 份备份。请核对后确认。', result.affected_count);
        find('affected').replaceChildren();
        for (const affected of result.points) {
          const row = document.createElement('li'); row.textContent = affected.completed_at.startsWith('0001-') ? t('时间未知') : date(affected.completed_at); find('affected').append(row);
        }
      } else if (action === 'pin' || action === 'unpin') {
        await mutate(path + '/pin',action === 'pin' ? {revision:point.revision,pinned:true} : {revision:preview.revision,pinned:false,token:preview.token},'POST',options);
        if (!usable()) return;
        preview = null; refresh = true; onRefresh();
      } else if (action === 'check') {
        const result = await mutate(path + '/check',{revision:point.revision,action:'start'},'POST',options);
        if (!usable()) return;
        check = {id:result.id,saved:false,result:{kind:'manifest',state:'running'}}; refresh = true; onRefresh();
      } else if (action === 'cancel-check') {
        await mutate(path + '/check',{action:'cancel',id:check.id},'POST',options); refresh = true;
      } else if (action === 'export') {
        const result = await mutate(path + '/exports',{},'POST',options);
        if (!usable()) return;
        exported = result; downloadRequested = false;
      } else if (action === 'cancel-export') {
        const result = await mutate(path + '/exports/' + exported.id,{},'DELETE',options);
        if (!usable()) return;
        exported = result; refresh = true;
      }
    } catch (error) { point = null; preview = null; failure(error,true); }
    finally { writing = false; render(); }
    if (refresh && usable()) await load();
  }
  find('browse').addEventListener('click',() => {
    if (!usable() || loading || writing || filesLoading || !canBrowse() || browsing) return;
    browsing = true; render(); void loadFiles(0,0,true);
  });
  fileForm.addEventListener('submit',event => { event.preventDefault(); fileForm.elements.q.blur(); if (!filesNeedsRefresh) void loadFiles(0,0,true); });
  fileForm.elements.q.addEventListener('input',renderFiles);
  fileForm.elements.category.addEventListener('change',() => loadFiles(0,0,true));
  for (const button of categoryButtons) button.addEventListener('click',() => {
    if (button.disabled || !usable()) return;
    fileForm.elements.category.value = button.dataset.historyCategory; void loadFiles(0,0,true);
  });
  find('files-clear').addEventListener('click',() => {
    if (!usable() || loading || writing || filesLoading || filesNeedsRefresh || !canBrowse()) return;
    fileForm.elements.q.value = ''; fileForm.elements.q.blur(); void loadFiles(0,0,true);
  });
  find('files-prev').addEventListener('click',() => { if (filesPage && filesIndex > 0) void loadFiles(filesOffsets[filesIndex - 1],filesIndex - 1); });
  find('files-next').addEventListener('click',() => { if (filesPage?.next_offset) void loadFiles(filesPage.next_offset,filesIndex + 1); });
  find('files-refresh').addEventListener('click',() => loadFiles(0,0,true));
  if (currentBackup && openRawIndex) find('raw-index').addEventListener('click',() => { if (usable()) openRawIndex(); });
  find('files-back').addEventListener('click',() => {
    if (currentBackup || !usable()) return;
    browsing = false; invalidateFiles(); renderFilePage(); find('files-error').hidden = true; find('management').open = true; render(); find('browse').focus();
  });
  for (const [name,action] of [['pin','pin'],['confirm-unpin','unpin'],['start-check','check'],['cancel-check','cancel-check'],['export','export'],['cancel-export','cancel-export']]) find(name).addEventListener('click',() => perform(action));
  find('discard-preview').addEventListener('click',() => { if (writing) return; preview = null; render(); find('pin').focus(); });
  find('refresh').addEventListener('click',load);
  find('download').addEventListener('click',event => {
    if (!usable() || writing || loading || downloadRequested || !exported?.can_download || Date.parse(exported.expires_at) <= Date.now()) { event.preventDefault(); return; }
    downloadRequested = true;
  });
  observer = new MutationObserver(() => { if (!root.isConnected) destroy(); }); observer.observe($('#tk-dialog'),{childList:true});
  void load();
  return {destroy, updateDevice(next) {
    if (!usable() || next?.id !== backup.deviceId) { const visible = root.isConnected; destroy(); if (visible) closeDialog(); return; }
    if (currentBackup && deviceVersion(next) !== observedDeviceVersion) {
      observedDeviceVersion = deviceVersion(next); invalidateFiles(); filesNeedsRefresh = true; renderFilePage();
      find('files-error').hidden = true;
      find('files-status').textContent = t(next.backingUp || next.native?.backing_up ? '备份正忙，请等待当前操作结束后刷新。' : '文件清单已变化，请刷新后重新浏览。'); render();
    }
  }};
}

export function nativeLogout() {
  const form = document.createElement('form');
  form.method = 'POST'; form.action = '/logout'; form.hidden = true;
  const field = document.createElement('input');
  field.name = 'csrf_token'; field.value = document.querySelector('meta[name="iphonebackup-csrf"]').content;
  form.append(field); document.body.append(form); form.submit();
}

export function nativeBackupHoldActions(device, tasks = []) {
  if (!device?.native || device.autoBackupHold !== true) return null;
  const version = typeof device.autoBackupHoldVersion === 'string' && device.autoBackupHoldVersion.trim() ? device.autoBackupHoldVersion : '';
  const finished = ['stopped','succeeded','failed','interrupted'].includes(device.native.backup_state);
  const stopping = device.native.backup_state === 'stopping' || !finished && tasks.some(task => task.deviceId === device.id && task.id === device.backupJobId && task.state === 'cancelling');
  return {version, stopping, resume:!!version && !stopping && device.autoBackupHoldPersistence !== 'pending', retry:!!version && device.autoBackupHoldPersistence === 'error'};
}

export function nativeBackupHoldHTML(device, tasks = [], pending = null) {
  const controls = nativeBackupHoldActions(device, tasks);
  if (!controls) return '';
  const persistence = device.autoBackupHoldPersistence;
  const note = persistence === 'error' ? t('暂缓设置未可靠保存，重启后可能失效。请重试保存。') : persistence === 'pending' ? t('正在保存暂缓设置，请稍候。') : persistence !== 'saved' ? t('暂缓设置的保存状态尚未确认，请刷新后核实。') : '';
  const button = (action, label, enabled) => `<button type="button" class="tk-button" data-action="native-hold-${action}" data-hold-device="${esc(device.id)}" data-hold-version="${esc(controls.version)}"${pending || !enabled ? ' disabled' : ''}>${esc(label)}</button>`;
  return `<section class="tk-device-prompt tk-connection-notice" role="status" aria-live="polite">${icon('clock')}<div><strong>${ht('自动备份已暂缓')}</strong><p>${ht('解除后按原计划条件执行，不会续传或立即开始备份。')}</p>${note ? `<p>${esc(note)}</p>` : ''}${!controls.version ? `<p>${ht('缺少暂缓状态标识，请刷新后重试。')}</p>` : controls.stopping ? `<p>${ht('任务正在停止，请结束后再解除暂缓。')}</p>` : ''}<div class="tk-dialog-actions">${button('resume', t('解除自动备份暂缓'), controls.resume)}${persistence === 'error' ? button('retry', t('重试保存'), controls.retry) : ''}</div>${pending ? `<p>${pending.accepted ? ht('正在刷新状态…') : ht('正在提交…')}</p>` : ''}</div></section>`;
}

export function applyNativeCapabilities(state, session, holdPending = new Map(), connectionPending = new Map()) {
  const selected = state.devices.find(d=>d.id === state.selected);
  const unsupported = t('此功能尚未接入当前后端。');
  const hideUnsupported = (control, supported) => {
    if (!control) return;
    (control.closest?.('.tk-settingrow') || control).hidden = !supported;
    // Capability support is not current admission. Never hide supported busy controls.
    if (!supported) { control.disabled = true; control.title = unsupported; }
  };
  for (const [selector,capability] of [['[data-action^="recovery-"]','migrationAvailable'],['[data-action="restore"]','restoreAvailable'],['[data-action="cleanup-retry"]','cleanupAvailable'],['[data-action="diagnostics-open"]','diagnosticsAvailable']]) {
    for (const button of document.querySelectorAll(selector)) hideUnsupported(button,state.status?.[capability] === true);
  }
  for (const element of document.querySelectorAll('[data-native-unsupported]')) element.hidden = true;
  for (const button of document.querySelectorAll('[data-delete]')) {
    const backup = state.backups.find(item => item.id === button.dataset.delete);
    const supported = backup?.native?.source?.kind === 'point';
    button.hidden = !supported;
    button.disabled = !state.user || !supported || backup.canDelete !== true || state.tasks.some(task => task.deviceId === backup.deviceId && active(task));
    button.title = !supported ? unsupported : button.disabled ? t('这份备份正在使用或暂不允许删除，请刷新后重试。') : '';
  }
  for (const id of ['schedule-transport','mobile-content-open','latest-backup-entry']) hideUnsupported($('#' + id),false);
  const settings = state.settingsDevice === state.selected ? state.settings : null;
  for (const id of ['backup-policy','retention']) {
    // Numeric history settings save immediately; pending cleanup never locks them.
    $('#' + id).disabled = !settings?.native?.historyPolicyEditable;
    $('#' + id).title = '';
  }
  ensureNativeSettingsRows();
  $('#native-connection-mode-row').hidden = state.status?.platform !== 'native' && session?.mode !== 'native';
  $('#native-connection-mode-summary').textContent = connectionModeLabel(settings);
  $('[data-action="native-connection-mode"]').disabled = !state.user || !connectionModeValue(settings) || !selected || selected.archiveOnly === true || selected.deletionPending === true || selected.backingUp === true || selected.native?.backing_up === true || ['checking','waiting_for_trust'].includes(selected.pairingState) || connectionPending.has(selected.id) || state.tasks.some(task => task.deviceId === selected.id && active(task));
  $('#native-schedule-summary').textContent = selected?.autoBackupHold ? t('自动备份已暂缓') : settings?.schedule?.enabled ? t('已启用') : t('未启用');
  const holdHTML = nativeBackupHoldHTML(selected, state.tasks, holdPending.get(selected?.id));
  $('#native-hold-status').hidden = !holdHTML;
  if ($('#native-hold-status').innerHTML !== holdHTML) $('#native-hold-status').innerHTML = holdHTML;
  $('[data-action="native-schedule"]').disabled = !settings?.native?.scheduleEditable;
  $('#backup-overview').hidden = true;
  const localManagement = session?.auth_enabled === false;
  $('#account-identity').hidden = localManagement;
  if (localManagement) $('#current-user').textContent = '';
  $('#user-role').textContent = t('管理员');
  $('#user-role').hidden = localManagement;
  const account = $('.tk-h5-account');
  if (account) {
    const label = t(localManagement ? '系统设置' : '当前 OS 用户与管理');
    account.title = label;
    account.setAttribute?.('aria-label',label);
  }
  $('#dev-logout').hidden = !state.user || session?.auth_enabled !== true;
  $('#dev-logout').textContent = t('退出登录');
  $('#runtime-mode').hidden = true;
  $('#connection-candidates').hidden = true;
  $('#unclaimed-nav').hidden = $('#mobile-unclaimed-entry').hidden = true;
  const phoneSupported = selected?.deviceOverviewAvailable === true || selected?.liveFilesAvailable === true;
  $('#live-files-entry').hidden = !phoneSupported;
  $('#open-live-files').disabled = !state.user || !phoneSupported;
  $('#open-live-files').innerHTML = `${icon('phone')}${ht('查看手机')}`;
  $('#open-mobile-live-files').hidden = !phoneSupported;
  $('#open-mobile-live-files').disabled = !state.user || !phoneSupported;
  hideUnsupported($('#settings-encryption'),session?.experimental_operations === true);
  if (session?.storage_setup) {
    for (const id of ['management-home','device-management-title','admin-devices']) $('#' + id).hidden = true;
    for (const el of document.querySelectorAll('.tk-sidebar-actions,[data-action="mobile-add-menu"]')) el.hidden = true;
  }
}

export function ensureNativeSettingsRows() {
  if (!$('#native-connection-mode-row')) {
    const row = document.createElement('div'); row.id = 'native-connection-mode-row'; row.className = 'tk-settingrow'; row.hidden = true;
    row.innerHTML = `<div><strong>${ht('设备连接策略')}</strong><p id="native-connection-mode-summary"></p></div><button type="button" class="tk-link" data-action="native-connection-mode">${ht('更改连接方式')}</button>`;
    $('#schedule-transport').closest('.tk-settingrow').after(row);
  }
  if (!$('#native-schedule-row')) {
    const row = document.createElement('div'); row.id = 'native-schedule-row'; row.className = 'tk-settingrow';
    row.innerHTML = `<div><strong>${ht('自动备份')}</strong><p id="native-schedule-summary"></p></div><button type="button" class="tk-link" data-action="native-schedule">${ht('设置')}</button>`;
    $('#schedule-transport').closest('.tk-settingrow').after(row);
    const hold = document.createElement('div'); hold.id = 'native-hold-status'; hold.hidden = true;
    $('#settings-form').before(hold);
  }
}

export function showNativeConnectionMode(settings, isCurrent, save, identityError) {
  const previous = connectionModeValue(settings);
  if (!previous || !isCurrent()) return;
  dialog(`<h2 id="tk-dialog-title">${ht('设备连接策略')}</h2><form id="native-connection-mode-form"><p>${ht('只影响这台设备的连接，不改备份计划和保存位置。')}</p><label class="tk-settingrow"><strong>${ht('连接方式')}</strong><select name="connectionMode">${CONNECTION_MODES.map(mode => `<option value="${mode}"${mode === previous ? ' selected' : ''}>${esc(connectionModeLabel({connectionMode:mode}))}</option>`).join('')}</select></label><p>${ht('仅 USB 不使用 Wi-Fi；仅 Wi-Fi 不使用 USB。设备离线时仍可改回自动或仅 USB。')}</p><p id="dialog-error" class="tk-form-error" role="alert" hidden></p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('取消')}</button><button type="submit" class="tk-button primary">${ht('保存设置')}</button></div></form>`, {scrollInset:true});
  const form = $('#native-connection-mode-form'), select = form.elements.connectionMode, button = form.querySelector('[type="submit"]');
  const current = () => form.isConnected && isCurrent();
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (button.disabled || !current()) return;
    const next = select.value;
    button.disabled = select.disabled = true;
    try {
      if (!CONNECTION_MODES.includes(next)) throw new Error(t('连接方式无效，请重新读取设置。'));
      if (next !== previous) await save(next, current);
      if (current()) closeDialog();
    } catch (error) {
      if (current()) { if (isIdentityError(error)) identityError(error); else showDialogError(error); }
    } finally { if (current()) button.disabled = select.disabled = false; }
  });
}

export function showNativeSchedule(settings, save) {
  const schedule = settings.schedule, values = schedule.native;
  const row = (label, input) => `<label class="tk-settingrow"><strong>${ht(label)}</strong>${input}</label>`;
  dialog(`<h2 id="tk-dialog-title">${ht('自动备份')}</h2><form id="native-schedule-form"><div class="tk-group">` +
    row('启用自动备份', `<input type="checkbox" name="enabled"${schedule.enabled ? ' checked' : ''}>`) +
    row('允许开始时间', `<input type="time" name="startTime" value="${esc(values.startTime)}" required>`) +
    row('允许结束时间', `<input type="time" name="endTime" value="${esc(values.endTime)}" required>`) +
    row('备份间隔（小时）', `<input type="number" name="intervalHours" min="1" max="720" step="1" value="${values.intervalHours}" required>`) +
    row('最低电量（%）', `<input type="number" name="minBatteryLevel" min="0" max="100" step="1" value="${values.minBatteryLevel}" required>`) +
    row('仅充电时备份', `<input type="checkbox" name="onlyWhenCharging"${values.onlyWhenCharging ? ' checked' : ''}>`) +
    `</div><p>${ht('按应用部署时区判断。开始与结束时间相同表示全天；时间窗口只限制启动，不会中断正在进行的备份。')}</p><p>${ht('间隔从上次成功备份结束时计算。仍须满足在线、配对、电量与充电条件。')}</p><p id="dialog-error" class="tk-form-error" role="alert" hidden></p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('取消')}</button><button type="submit" class="tk-button primary">${ht('保存更改')}</button></div></form>`, {scrollInset:true});
  const form = $('#native-schedule-form');
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const button = form.querySelector('[type="submit"]');
    if (button.disabled || !form.reportValidity()) return;
    const fields = form.elements;
    button.disabled = true;
    try {
      const native = {startTime:fields.startTime.value,endTime:fields.endTime.value,intervalHours:Number(fields.intervalHours.value),minBatteryLevel:Number(fields.minBatteryLevel.value),onlyWhenCharging:fields.onlyWhenCharging.checked};
      const changed = Object.fromEntries(Object.entries(native).filter(([key,value]) => value !== values[key]));
      const update = {};
      if (fields.enabled.checked !== schedule.enabled) update.enabled = fields.enabled.checked;
      if (Object.keys(changed).length) update.native = changed;
      if (Object.keys(update).length) await save(update);
      if (form.isConnected) closeDialog();
    } catch (error) { if (form.isConnected) showDialogError(error); }
    finally { button.disabled = false; }
  });
}

export async function confirmNativeHistoryPolicy(id, policy, isCurrent, updated) {
  const result = await mutate(`devices/${encodeURIComponent(id)}/history-policy`, {policy}, 'PUT');
  if (!isCurrent()) return false;
  if (!historyPolicySaveIsComplete(result, policy)) throw new Error(t('保存结果未能确认，请重新读取设置。'));
  await updated();
  if (!isCurrent()) return false;
  toast(t('已保存这台设备的设置。'));
  return true;
}

// 改回“仅保留当前”先问后端会动哪些版本；返回用户是否确认，这一步不保存任何设置。
export async function confirmNativeCurrentOnly(id, policy, isCurrent) {
  const notice = currentOnlyNotice(await mutate(`devices/${encodeURIComponent(id)}/history-policy-preview`, {policy}));
  if (!isCurrent()) return false;
  if (!notice) throw new Error(t('未能确认会影响哪些备份，设置没有改动。'));
  return new Promise(resolve => {
    let confirmed = false;
    dialog(`<h2 id="tk-dialog-title">${ht('改为仅保留当前备份？')}</h2><p><strong>${ht('清理')}</strong> ${esc(notice.clean)}</p><p><strong>${ht('保留')}</strong> ${esc(notice.keep)}</p><p><strong>${ht('之后')}</strong> ${esc(notice.next)}</p><p>${esc(notice.note)}</p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('取消')}</button><button id="native-current-only-confirm" type="button" class="tk-button primary">${ht('确认切换')}</button></div>`, {onClose:() => resolve(confirmed && isCurrent())});
    $('#native-current-only-confirm').addEventListener('click', () => { confirmed = true; closeDialog(); });
  });
}

export async function showNativePolicyStatus(id, isCurrent, updated) {
  let timer, stopped = false, refreshing = false;
  dialog(`<h2 id="tk-dialog-title">${ht('历史策略状态')}</h2><p id="native-policy-status" role="status">${ht('正在读取…')}</p><p id="dialog-error" class="tk-form-error" role="alert" hidden></p><div class="tk-dialog-actions"><button type="button" class="tk-button" data-action="close">${ht('关闭')}</button><button id="native-policy-refresh" type="button" class="tk-button">${ht('刷新')}</button><button id="native-policy-retry" type="button" class="tk-button primary" hidden>${ht('重试')}</button></div>`, {onClose:() => { stopped = true; clearTimeout(timer); }});
  const status = $('#native-policy-status'), retry = $('#native-policy-retry');
  const current = () => !stopped && status.isConnected && isCurrent();
  const load = async () => {
    if (!current() || refreshing) return;
    clearTimeout(timer); refreshing = true;
    try {
      const data = await api(`devices/${encodeURIComponent(id)}/history-policy-status`);
      if (!current()) return;
      const operation = data.policy_operation || {};
      const messages = {idle:'当前没有历史策略任务。',running:'正在应用历史策略，尚未完成。',succeeded:'历史策略已应用。',failed:'历史策略未能完成，请检查错误后重试。',interrupted:'历史策略尚未完成，可重试已保存的目标策略。'};
      status.textContent = t(messages[operation.state] || '历史策略状态待确认。') + (operation.error_code ? ` (${operation.error_code})` : '');
      retry.hidden = data.can_retry_policy !== true;
      retry.disabled = false;
      if (operation.state === 'running') timer = setTimeout(load, 1000);
      else await updated();
    } catch (error) { if (current()) showDialogError(error); }
    finally { refreshing = false; }
  };
  $('#native-policy-refresh').addEventListener('click', load);
  retry.addEventListener('click', async () => {
    if (!current() || retry.disabled) return;
    retry.disabled = true;
    try { await mutate(`devices/${encodeURIComponent(id)}/history-policy-retry`, {}); await load(); }
    catch (error) { if (current()) { showDialogError(error); retry.disabled = false; } }
  });
  await load();
}

