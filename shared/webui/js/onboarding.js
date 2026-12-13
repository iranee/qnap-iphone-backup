(function () {
  'use strict';

  var csrf = document.body.dataset.csrf || '';
  // A saved device choice is useful; a saved step is not a new discovery session.
  var active = 0, introAcknowledged = false, freshDevices = false;
  IPhoneBackupI18n.writeStorage('iphonebackup_guide_step', '0');
  IPhoneBackupI18n.writeStorage('iphonebackup_guide_intro', '');
  var selectedUDID = IPhoneBackupI18n.readStorage('iphonebackup_guide_udid') || '';
  var snapshot = { devices: [], discovery_devices: [] }, discovery = null;
  var phase = 'idle', operationError = '', statusError = false;
  var adding = false, startToken = '', discoveryOwners = [];
  var epoch = 0, closed = false, refreshBusy = false, pairBusy = false;
  var eventSource = null, reconnectTimer = null, pollTimer = null;
  var expiryTimer = null, confirmationTimer = null;
  var controllers = new Set(), requestTimers = new Set();
  var toastState = null, toastSequence = 0;
  var autoPairKey = '', pickedUDID = '', diagnosis = null;
  var wifiBusy = false, wifiKey = '', wifiUDID = '', wifiState = '', wifiError = null, wifiTimer = null, wifiTries = 0;
  var wifiCodes = ['trust_required', 'usb_required', 'unsupported', 'write_failed', 'readback_failed', 'disabled', 'connection_failed', 'connection_changed', 'busy', 'timeout', 'tool_failed'];

  function text(id, value) { var node = document.getElementById(id); if (node) node.textContent = value; }
  function t() { return IPhoneBackupI18n.tree('guide'); }
  function tr(key, params) { return IPhoneBackupI18n.t(key, params); }
  function busy() { return phase === 'starting'; }
  function discoveryReady() {
    return !closed && introAcknowledged && phase === 'active' && !statusError && discovery &&
      discovery.token === startToken && discovery.supported && discovery.confirmed === true &&
      discovery.active && discovery.requested && discovery.expires_at * 1000 > Date.now();
  }
  function currentUSB(device) { return !!device && device.online === true && device.presence_known !== false && device.conn === 'usb'; }
  function selectedDevice() { return snapshot.discovery_devices.concat(snapshot.devices).find(function (device) { return device.udid === selectedUDID; }) || null; }
  function registered(device) { return !!device && snapshot.devices.some(function (item) { return item.udid === device.udid && item.pairing_state === 'paired'; }); }
  function usbDevices() { return snapshot.discovery_devices.filter(currentUSB); }
  function completedCount() {
    if (!discoveryReady()) return 0;
    var device = freshDevices && selectedDevice();
    if (!currentUSB(device)) return 1;
    return device.pairing_state === 'paired' && registered(device) ? 4 : 2;
  }
  function renderConnectionCopy() {
    var badge = document.getElementById('connectionBadge');
    badge.querySelector('span').textContent = badge.classList.contains('online') ? t().online :
      (badge.classList.contains('offline') ? t().offline : t().connecting);
  }
  function renderToast() {
    if (!toastState) return;
    if (Date.now() >= toastState.expiresAt) { document.getElementById('toast').hidden = true; toastState = null; return; }
    text('toastText', typeof toastState.payload === 'string' ? tr(toastState.payload) : IPhoneBackupI18n.message(toastState.payload, 'common.operationFailed'));
  }
  function showToast(payload) {
    var toast = document.getElementById('toast'), sequence = ++toastSequence;
    toastState = { payload: payload, expiresAt: Date.now() + 2800, sequence: sequence };
    renderToast(); toast.hidden = false; window.clearTimeout(showToast.timer);
    showToast.timer = window.setTimeout(function () {
      if (toastState && toastState.sequence === sequence) { toast.hidden = true; toastState = null; }
    }, 2800);
  }
  function request(url, action, owner, timeout) {
    var controller = new AbortController(), timer;
    // Settle even if a transport or response body ignores abort and resolves much later.
    var deadline = new Promise(function (_, reject) {
      timer = window.setTimeout(function () { reject(new Error('request_timeout')); controller.abort(); }, timeout || 12000);
    });
    controllers.add(controller); requestTimers.add(timer);
    var options = { method: action ? 'POST' : 'GET', cache: 'no-store', signal: controller.signal };
    if (action) {
      options.headers = { 'X-IPhoneBackup-CSRF': csrf };
      if (url === '/api/usb-discovery') {
        options.headers['Content-Type'] = 'application/json';
        options.body = JSON.stringify({ action: action, token: owner.token, expected_token: owner.expected_token });
      } else if (action === 'pair') {
        options.headers['Content-Type'] = 'application/json';
        options.body = JSON.stringify({ discovery_token: startToken });
      }
    }
    var response;
    try { response = IPhoneBackupI18n.fetch(url, options); } catch (error) { response = Promise.reject(error); }
    response = Promise.resolve(response).then(function (response) {
      return response.json().then(function (data) {
        if (!response.ok) { var error = new Error('request_failed'); error.status = response.status; error.payload = data; throw error; }
        return data;
      });
    });
    return Promise.race([response, deadline]).finally(function () {
      window.clearTimeout(timer); requestTimers.delete(timer); controllers.delete(controller);
    });
  }
  function validateDiscovery(data, allowIdleToken) {
    if (!data || typeof data.active !== 'boolean' || typeof data.requested !== 'boolean' ||
      typeof data.supported !== 'boolean' || typeof data.confirmed !== 'boolean' ||
      !Number.isFinite(data.expires_at) || data.expires_at < 0 ||
      !Number.isInteger(data.retained_devices) || data.retained_devices < 0 ||
      (data.active && (!data.supported || data.confirmed && (!data.requested || data.expires_at === 0)))) {
      throw new Error('invalid_discovery_status');
    }
    // The service can report an empty token before any command, never as an operation acknowledgement.
    if (allowIdleToken && data.token === '' && !data.active && !data.requested) return;
    if (typeof data.token !== 'string' || data.token.length !== 32 || !/^[0-9a-f]{32}$/i.test(data.token)) {
      throw new Error('invalid_discovery_token');
    }
  }
  function unavailableBeforeRequest(error) {
    if (error.status !== 503 || !error.payload || error.payload.error !== 'usb_discovery_unavailable') return false;
    var data = error.payload.usb_discovery;
    try { validateDiscovery(data, true); } catch (_) { return false; }
    return data.error === 'usb_discovery_unavailable' && !data.supported && !data.confirmed &&
      data.token === '' && !data.active && !data.requested && data.expires_at === 0;
  }
  // What the NAS saw on its USB ports and whether its USB service answered. No serial numbers.
  function noteDiagnosis(data) {
    var d = data && data.diagnosis;
    if (!d || ['ok', 'missing', 'stale', 'invalid'].indexOf(d.service) < 0 || typeof d.ports_readable !== 'boolean' ||
      !Array.isArray(d.apple_devices) || !d.apple_devices.every(function (name) { return typeof name === 'string'; }) ||
      !Number.isInteger(d.other_devices) || d.other_devices < 0 || !Number.isFinite(d.checked_at)) return;
    diagnosis = d;
  }
  function appleNames() { return diagnosis && diagnosis.ports_readable ? diagnosis.apple_devices.join(' / ') : ''; }
  // Best effort: leaves this click in the run log when no start request can be sent.
  function recordCheck() {
    try {
      Promise.resolve(IPhoneBackupI18n.fetch('/api/usb-discovery', {
        method: 'POST', cache: 'no-store',
        headers: { 'X-IPhoneBackup-CSRF': csrf, 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'check' })
      })).catch(function () {});
    } catch (_) { /* The result shown on the page does not depend on this. */ }
  }
  function clearDiscoveryTimers() {
    window.clearTimeout(pollTimer); pollTimer = null;
    window.clearTimeout(expiryTimer); expiryTimer = null;
    window.clearTimeout(confirmationTimer); confirmationTimer = null;
  }
  function failAction(key) {
    if (closed) return;
    epoch++; adding = false; startToken = '';
    phase = 'failed'; operationError = key; statusError = false;
    introAcknowledged = false; freshDevices = false; active = 0;
    clearDiscoveryTimers(); render();
  }
  function expireDiscovery(key) {
    adding = false; introAcknowledged = false; freshDevices = false; active = 0;
    phase = 'expired'; operationError = key || 'guide.discoveryExpired'; statusError = false;
    clearDiscoveryTimers(); render();
  }
  // Only a GET/SSE carrying the current command's token can confirm its real state.
  function observeDiscovery(data, withDevices) {
    validateDiscovery(data, true);
    var expectedToken = startToken;
    if (!adding || !expectedToken) return false;
    if (data.token !== expectedToken || data.confirmed !== true || !data.supported) {
      if (phase === 'active') { statusError = true; freshDevices = false; }
      return false;
    }
    var needsSnapshot = phase === 'starting' || statusError;
    discovery = data; statusError = false;
    if (phase === 'starting') {
      if (!data.requested) { failAction('guide.discoveryStartFailed'); return false; }
      if (data.expires_at > 0 && data.expires_at * 1000 <= Date.now()) { expireDiscovery(); return false; }
      if (!data.active) return false;
      phase = 'active'; introAcknowledged = true; active = 1; operationError = '';
      window.clearTimeout(confirmationTimer); confirmationTimer = null;
    }
    if (phase === 'active') {
      if (!data.active || !data.requested) { expireDiscovery('guide.discoveryEnded'); return false; }
      if (data.expires_at * 1000 <= Date.now()) { expireDiscovery(); return false; }
      // GET confirms discovery, but a new SSE snapshot must still confirm the current device.
      if (needsSnapshot && !withDevices) connectEvents();
      window.clearTimeout(expiryTimer);
      expiryTimer = window.setTimeout(function () { if (!closed && phase === 'active') expireDiscovery(); }, data.expires_at * 1000 - Date.now());
      return true;
    }
    return false;
  }
  function schedulePoll() {
    if (closed || !adding || pollTimer !== null) return;
    pollTimer = window.setTimeout(function () { pollTimer = null; refreshDiscovery(); }, 3000);
  }
  function refreshDiscovery() {
    if (closed || !adding) return Promise.resolve();
    var generation = epoch;
    return request('/api/usb-discovery').then(function (data) {
      if (closed || generation !== epoch) return;
      noteDiagnosis(data); observeDiscovery(data); render();
    }).catch(function () {
      if (closed || generation !== epoch) return;
      statusError = true; freshDevices = false; render();
    }).finally(function () { if (generation === epoch) schedulePoll(); });
  }
  function startDiscovery() {
    if (closed || busy() || discoveryReady()) return;
    var generation = ++epoch;
    clearDiscoveryTimers(); active = 0; introAcknowledged = false; freshDevices = false;
    startToken = ''; operationError = ''; statusError = false;
    phase = 'starting'; adding = true; render();
    request('/api/usb-discovery').then(function (current) {
      if (closed || generation !== epoch) return;
      validateDiscovery(current, true); noteDiagnosis(current);
      if (!current.supported) { recordCheck(); var unavailable = new Error('usb_discovery_unavailable'); unavailable.unsupported = true; throw unavailable; }
      var bytes = new Uint8Array(16);
      window.crypto.getRandomValues(bytes);
      var owner = { token: Array.from(bytes, function (byte) { return byte.toString(16).padStart(2, '0'); }).join(''), expected_token: current.token };
      // Save ownership before dispatch, not in the potentially late POST callback.
      discoveryOwners.push(owner); startToken = owner.token;
      return request('/api/usb-discovery', 'start', owner).then(function (data) {
        if (closed || generation !== epoch) return;
        validateDiscovery(data); noteDiagnosis(data);
        if (data.token !== owner.token) throw new Error('unexpected_discovery_token');
        confirmationTimer = window.setTimeout(function () {
          if (!closed && phase === 'starting' && generation === epoch) failAction('guide.discoveryStartFailed');
        }, 15000);
        return refreshDiscovery();
      });
    }).catch(function (error) {
      if (closed || generation !== epoch) return;
      if (error.payload) noteDiagnosis(error.payload.usb_discovery);
      if (error.status === 409 && error.payload && error.payload.code === 'usb_discovery_restore_busy') { failAction('guide.discoveryRestoreBusy'); return; }
      failAction(error.unsupported || unavailableBeforeRequest(error) ? 'guide.discoveryUnsupported' : 'guide.discoveryStartFailed');
    });
  }
  function stopInBackground() {
    // Include uncertain attempts: stop may arrive before start and install its tombstone.
    var owners = discoveryOwners; discoveryOwners = [];
    owners.forEach(function (owner) {
      // Best effort only. No success claim, confirmation polling, or pagehide-owned controller.
      try {
        Promise.resolve(IPhoneBackupI18n.fetch('/api/usb-discovery', {
          method: 'POST', cache: 'no-store', keepalive: true,
          headers: { 'X-IPhoneBackup-CSRF': csrf, 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'stop', token: owner.token, expected_token: owner.expected_token })
        })).catch(function () {});
      } catch (_) { /* Navigation must also work when fetch throws synchronously. */ }
    });
  }
  function prepareLeave() {
    if (closed) return;
    closed = true; epoch++;
    stopInBackground();
    adding = false; introAcknowledged = false; freshDevices = false; active = 0;
    startToken = ''; discovery = null; diagnosis = null; phase = 'idle'; operationError = ''; statusError = false;
    refreshBusy = false; pairBusy = false; wifiBusy = false;
    window.clearTimeout(wifiTimer); wifiTimer = null;
    if (eventSource) { eventSource.close(); eventSource = null; }
    window.clearTimeout(reconnectTimer); reconnectTimer = null;
    clearDiscoveryTimers(); window.clearTimeout(showToast.timer);
    toastState = null; document.getElementById('toast').hidden = true;
    requestTimers.forEach(function (timer) { window.clearTimeout(timer); }); requestTimers.clear();
    controllers.forEach(function (controller) { controller.abort(); }); controllers.clear();
  }
  function connectionProblem() {
    var services = Array.isArray(snapshot.connection_services) ? snapshot.connection_services : [];
    var service = services.find(function (item) { return item && item.connection === 'usb'; });
    if (!service) return '';
    var recoveryKeys = { restarting: 'restarting', waiting_busy: 'waitingBusy', manual_required: 'manualRequired', backoff: 'backoff' };
    if (recoveryKeys[service.recovery]) return tr('guide.connectionProblem.' + recoveryKeys[service.recovery]);
    if (service.health === 'unknown') return tr('guide.connectionProblem.checking');
    return service.health !== 'healthy' ? tr('guide.connectionProblem.unavailable') : '';
  }
  function setActive(step) {
    active = Math.max(0, Math.min(3, step, completedCount())); render();
  }
  function startPairing(automatic) {
    var device = selectedDevice();
    if (!discoveryReady() || !freshDevices || !currentUSB(device)) { if (!automatic) showToast('guide.selectFirst'); return; }
    if (pairBusy || device.operations_available === false || ['checking', 'waiting_for_trust', 'paired'].includes(device.pairing_state) || connectionProblem()) return;
    var generation = epoch;
    pairBusy = true; render();
    request('/api/pair/' + encodeURIComponent(selectedUDID), 'pair').catch(function (error) {
      if (!closed && generation === epoch) showToast(error.payload || 'guide.pairingFailed');
    }).finally(function () { if (!closed && generation === epoch) { pairBusy = false; render(); } });
  }
  // One automatic attempt per device in each confirmed discovery; a failed attempt waits for the retry button.
  function autoPair() {
    var device = selectedDevice();
    if (active !== 2 || pairBusy || !discoveryReady() || !freshDevices || !currentUSB(device) || device.pairing_state !== 'unknown') return;
    if (usbDevices().length !== 1 && pickedUDID !== selectedUDID) return;
    var key = startToken + ':' + selectedUDID;
    if (autoPairKey === key) return;
    autoPairKey = key; startPairing(true);
  }
  function registeredDevice() {
    return snapshot.devices.find(function (item) { return item.udid === selectedUDID && item.pairing_state === 'paired'; }) || null;
  }
  function wifiEnabled() {
    var device = registeredDevice();
    return wifiUDID === selectedUDID && wifiState === 'enabled' || !!device && !!device.details && device.details.wifi_enabled === true;
  }
  // The phone only accepts this over the cable, so it has to happen before the user unplugs.
  function startWifi(automatic) {
    if (wifiBusy || completedCount() !== 4) return;
    var generation = epoch, udid = selectedUDID;
    window.clearTimeout(wifiTimer); wifiTimer = null;
    if (!automatic) wifiTries = 0;
    wifiBusy = true; wifiUDID = udid; wifiState = ''; wifiError = null; render();
    request('/api/wifi-setup/' + encodeURIComponent(udid), 'wifi', null, 30000).then(function (data) {
      if (closed || generation !== epoch) return;
      wifiState = data && data.wifi_state === 'enabled' && data.wifi_enabled === true ? 'enabled' : 'tool_failed';
    }).catch(function (error) {
      if (closed || generation !== epoch) return;
      var payload = error.payload || {};
      // Reading the new device's details can still hold it for a moment after pairing.
      if (payload.code === 'api.busy' && wifiTries < 5) {
        wifiTries++;
        wifiTimer = window.setTimeout(function () { wifiTimer = null; if (!closed && generation === epoch) startWifi(true); }, 2000);
        return;
      }
      if (typeof payload.wifi_state === 'string') wifiState = payload.wifi_state;
      else if (payload.code === 'api.busy') wifiState = 'busy';
      else if (error.message === 'request_timeout') wifiState = 'timeout';
      else { wifiState = 'tool_failed'; wifiError = error.payload || null; }
    }).finally(function () { if (!closed && generation === epoch) { wifiBusy = false; render(); } });
  }
  // One automatic attempt per device in each confirmed discovery; a failed attempt waits for the retry button.
  function autoWifi() {
    var device = registeredDevice();
    if (active !== 3 || wifiBusy || pairBusy || wifiTimer !== null || completedCount() !== 4 || !device || wifiEnabled()) return;
    if (device.operations_available === false || connectionProblem()) return;
    var key = startToken + ':' + selectedUDID;
    if (wifiKey === key) return;
    wifiKey = key; wifiTries = 0; startWifi(true);
  }
  function renderWifi(completed) {
    var c = t(), enabled = wifiEnabled(), pending = wifiBusy || wifiTimer !== null;
    var failed = !enabled && !pending && wifiUDID === selectedUDID && wifiState !== '';
    var title = c.wifiWorking, detail = c.wifiWorkingDetail, badge = c.checking, lead = c.doneLead;
    if (enabled) { title = c.wifiOn; detail = c.wifiOnDetail; badge = c.wifiOnState; lead = c.doneLeadWifi; }
    else if (failed) {
      title = c.wifiOff; badge = c.failed; lead = c.doneLeadWired;
      detail = wifiError ? IPhoneBackupI18n.message(wifiError, 'guide.wifiFailed.tool_failed') :
        tr('guide.wifiFailed.' + (wifiCodes.indexOf(wifiState) < 0 ? 'tool_failed' : wifiState));
    }
    document.getElementById('wifiCard').className = 'live-card wifi-card' + (enabled ? ' good' : (failed ? ' bad' : ''));
    text('s4Lead', lead); text('wifiTitle', title); text('wifiDetail', detail); text('wifiState', badge);
    text('retryWifi', c.wifiRetry);
    document.getElementById('retryWifi').hidden = !failed || wifiState === 'unsupported';
    text('connectionPill', enabled ? c.wiredWifi : c.wired);
    // Leaving cancels the request, so the way out waits for the answer.
    document.getElementById('openConsole').hidden = completed !== 4 || pending;
  }
  function selectDevice(udid) {
    if (!discoveryReady() || !freshDevices || !usbDevices().some(function (device) { return device.udid === udid; })) return;
    selectedUDID = pickedUDID = udid; IPhoneBackupI18n.writeStorage('iphonebackup_guide_udid', udid);
    active = registered(selectedDevice()) ? 3 : 2; render();
  }
  function applyLanguage() {
    var c = t(); IPhoneBackupI18n.apply();
    ['heroTitle', 's1Title', 's1Lead', 's2Title', 's2Lead', 's3Title', 's3Lead', 's4Title', 'backStep1', 'backStep2'].forEach(function (id) { text(id, c[id]); });
    text('backConsoleLabel', c.back); text('s4Lead', c.doneLead);
    c.stepTitles.forEach(function (value, index) {
      document.querySelector('[data-step-title="' + index + '"]').textContent = value;
    });
    renderConnectionCopy();
  }
  // A service that does not answer is the app's problem; a missing Apple device is the cable's.
  function failureText() {
    if (operationError !== 'guide.discoveryUnsupported' || !diagnosis || diagnosis.service === 'ok' || !diagnosis.ports_readable) return tr(operationError);
    var names = appleNames();
    return names ? tr('guide.discoveryServiceWithDevice', { device: names }) : tr('guide.discoveryServiceNoDevice');
  }
  function waitingDetail() {
    if (!discoveryReady() || !diagnosis || !diagnosis.ports_readable) return t().usbWaitingDetail;
    var names = appleNames();
    return names ? tr('guide.usbDetected', { device: names }) : t().usbNotDetected;
  }
  function checkRow(id, state, value) {
    document.getElementById(id).className = 'check-row' + (state ? ' ' + state : ''); text(id + 'Value', value);
  }
  function renderCheck() {
    var c = t(), node = document.getElementById('checkRecord');
    node.hidden = !diagnosis || phase === 'idle' || completedCount() >= 2;
    if (node.hidden) return;
    var time = '';
    try {
      time = new Intl.DateTimeFormat(IPhoneBackupI18n.getLocale(), { timeZone: IPhoneBackupI18n.getTimezone() || undefined, hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(new Date(diagnosis.checked_at * 1000));
    } catch (_) { /* The rows below stay useful without a time. */ }
    text('checkTime', time);
    var names = appleNames(), unreadable = !diagnosis.ports_readable;
    checkRow('checkService', diagnosis.service === 'ok' ? 'good' : 'bad', tr('guide.checkServiceState.' + diagnosis.service));
    checkRow('checkApple', names ? 'good' : '', unreadable ? c.checkUnreadable : (names ? tr('guide.checkAppleFound', { device: names }) : c.checkAppleNone));
    checkRow('checkOther', '', unreadable ? c.checkUnreadable : (diagnosis.other_devices ? tr('guide.checkOtherCount', { count: diagnosis.other_devices }) : c.checkOtherNone));
  }
  function renderDiscovery() {
    var c = t(), title = '', detail = '';
    if (phase === 'starting') { title = c.discoveryStarting; detail = c.discoveryStartingDetail; }
    else if (phase === 'expired') { title = c.discoveryExpiredTitle; }
    else if (phase === 'failed') { title = operationError === 'guide.discoveryUnsupported' || operationError === 'guide.discoveryRestoreBusy' ? c.discoveryBlockedTitle : c.discoveryUnconfirmed; }
    else if (discoveryReady()) {
      title = c.discoveryActive;
      detail = tr('guide.discoveryActiveDetail', { minutes: Math.max(1, Math.ceil((discovery.expires_at - Date.now() / 1000) / 60)) });
      if (completedCount() === 4) { title = c.pairPaired; detail = selectedDevice().name || ''; }
    }
    if (statusError) { title = c.discoveryUnconfirmed; detail = ''; }
    text('discoveryTitle', title); text('discoveryDetail', detail);
    document.getElementById('discoverySummary').hidden = !title;
    var error = document.getElementById('discoveryError');
    error.hidden = !operationError && !statusError;
    error.textContent = operationError ? failureText() : (statusError ? c.discoveryStatusFailed : '');
    renderCheck();
    text('completeWifi', phase === 'starting' ? c.discoveryStarting : (phase === 'expired' || phase === 'failed' ? c.discoveryRestart : c.stepTitles[0]));
    document.getElementById('completeWifi').disabled = busy() || !!discoveryReady();
    document.getElementById('completeWifi').setAttribute('aria-busy', phase === 'starting' ? 'true' : 'false');
  }
  function renderDeviceChoices(devices) {
    var node = document.getElementById('deviceChoices'); node.replaceChildren();
    node.hidden = devices.length < 2 || !freshDevices || !discoveryReady();
    if (node.hidden) return;
    devices.forEach(function (device) {
      var button = document.createElement('button'); button.type = 'button'; button.dataset.device = device.udid;
      button.classList.toggle('active', device.udid === selectedUDID); button.textContent = device.name || device.udid; node.appendChild(button);
    });
  }
  function pairingMessage(device) {
    var c = t(), state = device ? device.pairing_state : 'unknown';
    var title = c.pairWaiting, detail = c.pairWaitingDetail, badge = c.waitAction;
    if (state === 'checking') { title = c.pairChecking; badge = c.checking; }
    if (state === 'paired' && registered(device)) { title = c.pairPaired; detail = device.name || ''; badge = c.paired; }
    else if (state === 'paired') { title = c.pairChecking; badge = c.checking; }
    if (state === 'failed') { title = c.pairFailed; detail = IPhoneBackupI18n.message({ code: 'api.' + (device.pairing_error_code || '') }, 'guide.pairingFailed'); badge = c.failed; }
    var problem = connectionProblem();
    if (problem) { title = c.connectionUnavailable; detail = problem; badge = c.failed; }
    document.getElementById('checkPair').disabled = !!problem || !device || device.operations_available === false || ['checking', 'waiting_for_trust', 'paired'].includes(state);
    text('s3Title', problem ? title : c.s3Title); text('s3Lead', problem || c.s3Lead);
    text('pairTitle', title); text('pairDetail', detail); text('pairState', badge);
    var error = document.getElementById('pairError'); error.hidden = !!problem || state !== 'failed'; error.textContent = detail;
    text('checkPair', state === 'failed' ? c.retryPair : c.checkPair);
  }
  function render() {
    var c = t(), devices = usbDevices();
    if (freshDevices && discoveryReady() && !(currentUSB(selectedDevice()) && registered(selectedDevice())) && !devices.some(function (device) { return device.udid === selectedUDID; }) && devices.length === 1) {
      selectedUDID = devices[0].udid; IPhoneBackupI18n.writeStorage('iphonebackup_guide_udid', selectedUDID);
    }
    var device = selectedDevice(), completed = completedCount();
    if (completed >= 2 && active === 1) active = completed === 4 ? 3 : 2;
    if (completed === 4 && active === 2) active = 3;
    if (completed < 2 && active > 1) active = introAcknowledged && phase === 'active' ? 1 : 0;
    if (completed < 4 && active === 3) active = 2;
    document.querySelectorAll('.step-panel').forEach(function (panel) { panel.classList.toggle('active', Number(panel.dataset.panel) === active); });
    document.querySelectorAll('.step-row').forEach(function (row) {
      var index = Number(row.dataset.step); row.classList.toggle('active', index === active); row.classList.toggle('complete', completed > index);
      row.querySelector('.step-index').innerHTML = completed > index ? '<svg class="ui-icon" aria-hidden="true"><use href="/static/images/ui-icons.svg#icon-check"></use></svg>' : String(index + 1);
      if (index === active) row.setAttribute('aria-current', 'step'); else row.removeAttribute('aria-current');
      row.disabled = busy() || index > Math.min(completed, 3);
    });
    document.getElementById('progressFill').style.width = String(completed * 25) + '%';
    renderDiscovery(); renderDeviceChoices(devices);
    if (freshDevices && discoveryReady() && devices.length) {
      text('usbTitle', c.usbFound); text('usbDetail', devices.length > 1 ? c.choose : (devices[0].name || devices[0].udid)); text('usbState', c.done);
    } else {
      text('usbTitle', c.usbWaiting); text('usbDetail', waitingDetail()); text('usbState', discoveryReady() ? c.listening : c.discoveryUnconfirmed);
    }
    var problem = connectionProblem();
    if (problem) { text('usbTitle', c.connectionUnavailable); text('usbDetail', problem); text('usbState', c.failed); }
    text('s2Lead', problem || (discoveryReady() ? c.s2Lead : c.discoveryStatusFailed));
    text('refreshDevices', refreshBusy ? c.refreshing : c.refresh);
    document.getElementById('refreshDevices').disabled = refreshBusy || !discoveryReady();
    pairingMessage(freshDevices && currentUSB(device) ? device : null);
    if (pairBusy || !discoveryReady() || !freshDevices || !currentUSB(device)) document.getElementById('checkPair').disabled = true;
    if (pairBusy) text('checkPair', c.pairChecking);
    text('deviceName', device ? (device.name || c.deviceFallback) : c.deviceFallback);
    text('deviceMeta', currentUSB(device) ? (device.device_type || c.deviceFallback) : c.deviceWaiting);
    text('openConsole', c.back);
    renderWifi(completed);
    autoPair(); autoWifi();
  }
  function connectEvents() {
    if (closed) return;
    window.clearTimeout(reconnectTimer); reconnectTimer = null;
    if (eventSource) eventSource.close();
    var source = eventSource = new EventSource('/api/events');
    source.onopen = function () {
      if (closed || source !== eventSource) return;
      document.getElementById('connectionBadge').className = 'connection-badge online'; renderConnectionCopy();
    };
    source.onmessage = function (event) {
      if (closed || source !== eventSource) return;
      try {
        var update = JSON.parse(event.data);
        if (!update || typeof update !== 'object') throw new Error('invalid_status');
        ['devices', 'discovery_devices'].forEach(function (key) {
          if (update[key] !== undefined && (!Array.isArray(update[key]) || !update[key].every(function (device) {
            return device && typeof device.udid === 'string';
          }))) throw new Error('invalid_status');
        });
        var withDevices = Array.isArray(update.devices) && Array.isArray(update.discovery_devices);
        var confirmedSession = update.usb_discovery !== undefined && observeDiscovery(update.usb_discovery, withDevices);
        if (update.devices !== undefined || update.discovery_devices !== undefined) {
          if (withDevices && confirmedSession && discoveryReady()) {
            snapshot = Object.assign({}, snapshot, update); freshDevices = true;
          } else if (adding) { freshDevices = false; }
        } else { snapshot = Object.assign({}, snapshot, update); }
        IPhoneBackupI18n.setTimezone(update.timezone); render();
      } catch (_) {
        if (adding) { statusError = true; freshDevices = false; render(); }
        showToast('guide.invalidStatus');
      }
    };
    source.onerror = function () {
      if (closed || source !== eventSource) return;
      document.getElementById('connectionBadge').className = 'connection-badge offline'; renderConnectionCopy();
      freshDevices = false; render(); source.close();
      window.clearTimeout(reconnectTimer);
      reconnectTimer = window.setTimeout(connectEvents, 2500);
    };
  }
  document.querySelectorAll('[data-leave]').forEach(function (link) {
    link.addEventListener('click', function (event) {
      // Keep native href navigation, including keyboard, new-tab and no-JS behavior.
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey ||
        event.button > 0 || (link.getAttribute('target') && link.getAttribute('target') !== '_self')) return;
      prepareLeave();
    });
  });
  window.addEventListener('iphonebackup:localechange', function () { applyLanguage(); render(); renderToast(); });
  document.querySelectorAll('[data-back]').forEach(function (button) {
    button.addEventListener('click', function () { if (!busy()) setActive(Number(button.dataset.back)); });
  });
  document.querySelectorAll('.step-row').forEach(function (button) {
    button.addEventListener('click', function () { if (!button.disabled) setActive(Number(button.dataset.step)); });
  });
  document.getElementById('deviceChoices').addEventListener('click', function (event) {
    var button = event.target.closest('[data-device]'); if (button) selectDevice(button.dataset.device);
  });
  document.getElementById('completeWifi').addEventListener('click', startDiscovery);
  document.getElementById('refreshDevices').addEventListener('click', function () {
    if (refreshBusy || !discoveryReady()) return;
    var generation = epoch;
    refreshBusy = true; render();
    Promise.all([refreshDiscovery(), request('/api/refresh', 'refresh')]).catch(function (error) {
      if (!closed && generation === epoch) showToast(error.payload || 'guide.invalidStatus');
    }).finally(function () { if (!closed && generation === epoch) { refreshBusy = false; render(); } });
  });
  document.getElementById('checkPair').addEventListener('click', function () { startPairing(false); });
  document.getElementById('retryWifi').addEventListener('click', function () { startWifi(false); });
  var topbar = document.querySelector('.topbar');
  window.addEventListener('scroll', function () { topbar.classList.toggle('scrolled', window.scrollY > 40); }, { passive: true });
  window.addEventListener('pagehide', prepareLeave);
  window.addEventListener('pageshow', function (event) {
    if (!event.persisted || !closed) return;
    // A background stop is not an acknowledgement. Restoring requires an explicit new start.
    closed = false; freshDevices = false;
    connectEvents(); render();
  });

  applyLanguage(); render(); connectEvents();
})();
