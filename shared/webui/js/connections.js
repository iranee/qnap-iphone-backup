import { serverMessage } from './server-message.js?v=1.3.0-20261224-native-1';
import { ht, t } from './i18n.js?v=1.3.0-20261224-native-1';
// Candidate IDs are short-lived, user-bound opaque credentials, never UDIDs.
// The server alone decides ownership and whether wireless preparation succeeded.
import {escapeHTML as esc, icon} from './ui.js?v=1.3.0-20261224-native-1';

// Remember only the chosen phone's display context. An offline snapshot is
// never returned by current() and can never authorize a claim.
export function createConnectionTracker({now=Date.now, transitionMs=30000}={}) {
  let items=[], chosen=null, missingAt=null, automatic=true, uncertain=false;
  const key=c=>c?.viewId||c?.id;
  const current=()=>chosen?items.find(c=>key(c)===key(chosen))||null:null;
  // A remembered phone belongs to the claim selection. The overview must
  // still report other live candidates without adopting their claim token.
  const summary=()=>({label:t("发现 {0} 台待认领设备",items.length),icon:items.every(c=>c.connection==='network')?'wifi':'cable',online:true,detail:t("请在认领界面选择设备，连接状态将跟随所选设备。")});
  return {
    update(next,{reliable=true}={}){
      items=connectionCandidates(next);
      uncertain=!reliable;
      if(!chosen&&automatic&&items.length===1)chosen=items[0];
      const live=current();
      if(live){chosen=live;missingAt=null;}
      else if(chosen&&reliable&&missingAt===null)missingAt=now();
    },
    select(id){chosen=items.find(c=>c.id===id)||null;missingAt=null;automatic=false;},
    current,
    lost(){return chosen&&!current()?{name:candidateLabel(chosen),uncertain,waiting:!uncertain&&chosen.connection==='usb'&&chosen.wifiPrepared===true&&missingAt!==null&&now()-missingAt<transitionMs}:null;},
    reset(){items=[];chosen=null;missingAt=null;automatic=true;uncertain=false;},
    heading(device,status){
      if(device){
        const wifi=wifiPresentation(device,status);
        return {label:device.connected?device.connection==='network'?t("Wi-Fi 已连接"):t("USB 已连接"):wifi.ready?t("Wi-Fi 已准备 · 等待连接"):t("尚未连接"),icon:device.connected&&device.connection==='network'||!device.connected&&wifi.ready?'wifi':'cable',online:device.connected===true,detail:serverMessage(wifi.message)||''};
      }
      const live=current();
      if(automatic&&items.length>1)return summary();
      if(live){
        let label=candidateTrustLabel(live);
        if(live.connection!=='network'){
          if(canClaimCandidate(live))label=t("USB 已连接 · 待认领");
          else if(live.trustState==='preparing_wifi')label=t("USB 已连接 · 正在准备无线");
          else if(!['failed','queued','pairing'].includes(live.trustState))label=t("USB 已接入 · 等待信任");
        }
        return {label,icon:live.connection==='network'?'wifi':'cable',online:true,detail:[candidateLabel(live),candidateTrustMessage(live)].join(' · ')};
      }
      if(items.length)return summary();
      const lost=this.lost();
      if(lost)return {label:lost.uncertain?t("设备连接状态暂未确认"):lost.waiting?t("USB 已断开 · 正在检测 Wi-Fi"):t("待认领设备已离线"),icon:lost.waiting?'wifi':'cable',online:false,detail:lost.name+' · '+t("设备离线时不能认领；重新在线后会更新状态。")};
      if(uncertain&&!items.length)return {label:t("设备连接状态暂未确认"),icon:'cable',online:false,detail:''};
      return {label:t("尚未连接"),icon:'cable',online:false,detail:''};
    }
  };
}

export function connectionError(response, status) {
  if (typeof response?.error === 'string' && response.error.trim()) return response.error;
  const usb = response?.usb ?? status?.usb;
  if (usb?.available !== false) return '';
  return typeof usb.message === 'string' && usb.message.trim() ? serverMessage(usb.message) : t("USB 连接暂不可用，请重新检查或联系 NAS 管理员。");
}

export function connectionPanelHTML(items, message = '', connecting = false) {
  const candidates = connectionCandidates(items);
  if (!candidates.length && !message) return '';
  const title = candidates.length ? t("发现可接入的 iPhone / iPad") : t("设备连接需要处理");
  const explanation = candidates.length ? t("首次通过 USB 接入，在手机上点「信任」，再在应用中认领设备。已验证在线的 Wi-Fi 设备也可认领。设备也可由管理员分配。") : t("处理下方提示后，设备会自动重新检测。");
  const warning = message ? `<p class="tk-warning" role="status">${esc(serverMessage(message))}</p><button type="button" class="tk-link" data-action="connection-refresh">${ht("重新检查")}</button>` : '';
  return `<div class="tk-connection-heading">${icon(candidates.length && candidates.every(c=>c.connection==='network')?'wifi':'cable')}<div><h3>${title}</h3><p>${explanation}</p></div></div>${warning}` + candidates.map(candidate => {
    const ready=canClaimCandidate(candidate);
    return `<div class="tk-connection-row"><span>${esc(candidateLabel(candidate))}<small class="tk-trust-status">${candidate.connection==='network'?t("Wi-Fi 在线 · "):t("USB 连接 · ")}${esc(candidateTrustMessage(candidate))}</small></span><button type="button" class="tk-button primary" data-connect="${esc(candidate.id)}"${connecting || !ready ? ' disabled' : ''}>${esc(ready?t("认领设备"):candidateTrustLabel(candidate))}</button></div>`;
  }).join('');
}
export function canClaimCandidate(candidate) {
  return candidate?.connected === true && !candidate.ownerId && candidate.claimable === true && candidate.paired === true && candidate.trustState === 'ready' && (candidate.connection!=='network' || candidate.usbTrusted===true && candidate.wifiPrepared===true);
}
export function canRetryUSBTrustCandidate(candidate) {
  return candidate?.connected === true && candidate.connection === 'usb' && !candidate.ownerId && candidate.trustState === 'failed' && typeof candidate.id === 'string' && !!candidate.id;
}
export function candidateTrustLabel(candidate) {
  if(candidate.connection==='network')return t("Wi-Fi 已验证在线 · 待认领");
  if(canClaimCandidate(candidate))return t("USB 信任已完成");
  switch(candidate.trustState){
    case 'failed':return t("USB 信任未完成");
    case 'queued':return t("等待检测 USB 信任");
    case 'pairing':return t("正在检测 USB 信任");
    case 'preparing_wifi':return t("等待无线准备");
    default:return t("等待手机信任");
  }
}
export function candidateTrustMessage(candidate) {
  if(candidate.connected!==true)return t("已完成 USB 授权 · 暂未连接");
  const message=serverMessage(candidate.trustMessage);
  if(message)return message;
  if(candidate.connection==='usb' && canClaimCandidate(candidate))return t("USB 信任已完成，等待认领");
  if(candidate.trustState==='preparing_wifi')return t("USB 信任已完成，正在准备无线连接；请先保持 USB 连接");
  return candidateTrustLabel(candidate);
}
export function connectionWarningBlocks(candidate,message) {return !!message && (candidate?.connection!=='network' || !canClaimCandidate(candidate));}
export function needsStorageSetup(device,settings,task,attempted=false) {
  return !!device?.connected && !!device?.paired && !settings?.storage && !task && !attempted;
}
export function connectionCandidates(items) {
  if (!Array.isArray(items)) return [];
  const seen = new Set();
  return items.filter(item => item && typeof item.id === 'string' && item.id && item.connected === true && !item.ownerId && (!item.connection || item.connection === 'usb' || item.connection==='network' && canClaimCandidate(item)) && !seen.has(item.id) && seen.add(item.id));
}
export function candidateLabel(candidate) {
  return typeof candidate?.displayName === 'string' && candidate.displayName.trim() ? serverMessage(candidate.displayName.trim()) : t("新 USB iPhone / iPad");
}
export function connectionCopy(status,candidate) {
  if(candidate?.connection==='network') return {action:t("通过 Wi-Fi 认领到我的账户"),explanation:t("此设备已完成 USB 信任与无线准备，并已通过配对身份验证在线。认领后仅按你自己的目录授权准备备份位置，不会自动开始备份。")};
  if(candidate?.wifiPrepared===true) return {action:t("认领到我的账户"),explanation:t("USB 信任与无线准备已完成。认领后仅按你自己的目录授权准备备份位置，不会自动开始备份；拔线后仍需检测到已验证在线的 Wi-Fi 连接。")};
  const available = status?.wifiAvailable === true;
  return {
    action: available ? t("认领到我的账户并准备 Wi-Fi") : t("认领到我的账户"),
    explanation: available ? t("请先在手机上完成 USB 信任。认领后，应用会准备备份目录和 Wi-Fi。准备好后，点击「立即备份」启动。") : t("USB 信任完成后可认领。当前无线服务暂不可用，可先使用 USB；认领后按你自己的目录授权准备备份位置。")
  };
}
export function wifiPresentation(device, status) {
  if (status?.platform === 'native') {
    const ready = device?.wifiPrepared === true;
    const available = status.wifiAvailable === true;
    const connected = device?.connected === true;
    return {
      state: !available ? 'unavailable' : ready ? 'enabled' : 'unconfigured', ready: ready && available,
      label: connected && device.connection === 'network' ? t('Wi-Fi 已连接') : !available ? t('无线服务暂不可用') : ready ? t('Wi-Fi 已准备') : t('无线连接待准备'),
      message: !available ? t('请检查连接服务状态后重试。') : !device?.paired ? t('请通过 USB 连接并解锁手机，点击配对后在手机上确认信任。') : ready ? t('无线配置已完成；是否已连接以设备的实际连接状态为准。') : t('通过 USB 连接并完成配对后，点击准备 Wi-Fi。准备成功不代表已经无线连接。'),
      connectionLabel: connected ? device.connection === 'network' ? t('Wi-Fi 已连接') : t('USB 已连接') : t('尚未连接')
    };
  }
  const known = ['unconfigured', 'configuring', 'enabled', 'failed', 'unavailable'];
  const state = known.includes(device?.wifiState) ? device.wifiState : 'unconfigured';
  const available = status?.wifiAvailable === true;
  const labels = { unconfigured: t("无线连接待准备"), configuring: t("正在准备 Wi-Fi"), enabled: t("Wi-Fi 已准备"), failed: t("无线准备未完成"), unavailable: t("无线服务暂不可用") };
  const defaults = { unconfigured: t("通过 USB 接入后会自动尝试准备；需要时请在手机上完成确认。"), configuring: t("请保持 USB 连接；需要时请在手机上确认。"), enabled: t("无线配置已完成；是否已连接以设备的实际连接状态为准。"), failed: t("请查看任务原因，重新接入 USB 后再检查。"), unavailable: t("可继续使用 USB。无线能力可用后会自动准备。") };
  const effective = !available && ['enabled', 'unconfigured'].includes(state) ? 'unavailable' : state;
  let message = typeof device?.wifiMessage === 'string' && device.wifiMessage ? device.wifiMessage : defaults[effective];
  if (state === 'enabled' && available) {
    message = device?.connected === true && device.connection === 'usb' && device.wifiOnline===true ? t("当前通过 USB 连接；Wi-Fi 已通过身份验证并在线。") : device?.connected === true && device.connection === 'network' ? t("已通过 Wi-Fi 连接这台已配对 iPhone。")
      : device?.connected === true && device.connection === 'usb' ? t("Wi-Fi 已准备。当前通过 USB 连接，拔线后将尝试在同一局域网发现这台已配对 iPhone。")
        : t("无线配置已保存，等待在同一局域网发现这台已配对 iPhone。");
  }
  return {
    state: effective,
    label: state === 'enabled' && available && device?.connected===true && device?.wifiOnline===true ? t("Wi-Fi 已验证在线") : state === 'enabled' && !available ? t("无线已配置，服务暂不可用") : labels[effective],
    message,
    ready: state === 'enabled' && available,
    connectionLabel: device?.connected && device.connection === 'network' ? t("Wi-Fi 已连接") : device?.connected ? t("USB 已连接") : t("尚未连接")
  };
}
export function backupWiFiConnection(device, status) {
  if (!device?.paired || device.archiveOnly || device.deletionPending || device.connected || device.usbOnline || device.wifiOnline ||
      !device.wifiRequested || device.wifiState !== 'enabled' || status?.wifiAvailable !== true) return null;
  const probing = device.connectionProbing === true;
  return {
    probing,
    headingLabel: probing ? t("Wi-Fi 连接中") : t("Wi-Fi 未连接"),
    buttonLabel: probing ? t("正在通过 Wi-Fi 连接手机…") : t("等待 Wi-Fi 连接")
  };
}
export function scheduleTransportLabel(transport, available) {
  if (transport === 'auto') return available ? t("自动 · USB 优先") : t("自动 · 无线暂不可用");
  if (transport === 'network') return available ? 'Wi-Fi' : t("Wi-Fi 当前不可用");
  return 'USB';
}
export function transportAvailable(transport, status) {
  return transport === 'auto' || transport === 'usb' || (transport === 'network' && status?.wifiAvailable === true);
}
export function nativePairingPresentation(device, pending = false) {
  const state = pending ? 'checking' : device?.pairingState;
  if (state === 'checking') return {state, busy:true, message:t('正在检查配对，请保持设备连接。')};
  if (state === 'waiting_for_trust') return {state, busy:true, message:t('等待手机确认信任。') + ' ' + t('请在手机上确认信任并输入锁屏密码。')};
  if (state === 'paired') return {state, busy:false, message:device.connected ? t('配对正常。') : t('上次配对正常，设备当前未连接。')};
  const errors = {
    device_unavailable:'当前连接中找不到设备，请确认连接后重试。',
    connection_timeout:'设备连接超时，请稍后重试。',
    device_locked:'请先解锁手机，再重试配对。',
    trust_required:'请在手机上确认信任并输入锁屏密码。',
    trust_denied:'手机拒绝了信任请求，请重新连接 USB 后重试。',
    pairing_not_supported:'请通过 USB 连接手机并重新配对。',
    pairing_required:'请通过 USB 连接手机并重新配对。',
    connection_unavailable:'暂时无法连接手机，请检查连接后重试。',
    pair_validation_failed:'暂时无法验证配对状态，请稍后重试或查看日志。',
    pair_failed:'配对失败，请解锁手机并保持 USB 连接后重试。',
    pair_timeout:'等待确认信任超时，请确认后重试。'
  };
  if (state === 'failed') return {state, busy:false, message:t('配对失败。') + ' ' + (errors[device.pairingErrorCode] ? t(errors[device.pairingErrorCode]) : serverMessage(device.trustMessage) || t(errors.pair_failed))};
  return {state:'unknown', busy:false, message:t('配对状态尚未确认。')};
}
export function canPairNative(device, status, busy = false) {
  return !!device && device.connected === true && device.connection === 'usb' && !device.paired && status?.usb?.available === true && !busy && !nativePairingPresentation(device).busy;
}
export function canRetryWireless(device, status, busy = false) {
  if (status?.platform === 'native') return !!device && device.connected === true && device.connection === 'usb' && device.paired === true && device.operationsAvailable === true && !device.backingUp && status.usb?.available === true && status.wifiAvailable === true && !busy;
  return !!device && device.connected === true && device.connection === 'usb' && device.wifiState === 'failed' && status?.wifiAvailable === true && !busy;
}
export async function connectCandidate(id, items, send) {
  const candidate = connectionCandidates(items).find(item => item.id === id);
  if (!candidate) throw new Error(t("这台设备已不在可连接列表中，请刷新后重新选择。"));
  if (!canClaimCandidate(candidate)) throw new Error(t("请先在手机上完成 USB 信任，完成后再认领。"));
  const task = await send('connections', { deviceId: id, enableWiFi: true });
  if (!task || typeof task.id !== 'string' || !task.id) throw new Error(t("服务未返回连接任务，请刷新状态后再检查。"));
  return task;
}

export function restoreTargets(items) {
  return (Array.isArray(items) ? items : []).filter(d => restoreTransportAvailable(d,'usb') || restoreTransportAvailable(d,'network'));
}

export function restoreTransportAvailable(device, transport, setupUSB = false) {
  if (!device?.connected || !device.paired) return false;
  if (transport === 'usb') return device.connection === 'usb';
  return transport === 'network' && !setupUSB && device.wifiOnline === true;
}
