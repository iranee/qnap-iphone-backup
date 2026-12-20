import {phonePhaseComplete} from './backup-handoff.js?v=1.2.0-20261220-native-1';
import { t } from './i18n.js?v=1.2.0-20261220-native-1';
import {deviceModelName,deviceModelSource,deviceSubtitle} from './device-models.js?v=1.2.0-20261220-native-1';
import {escapeHTML as esc,icon,active,stateLabel} from './ui.js?v=1.2.0-20261220-native-1';
import {primaryDeviceTask} from './backup-model.js?v=1.2.0-20261220-native-1';
import {deviceFinish} from './device-finishes.js?v=1.2.0-20261220-native-1';

// 主图与缩略图共用矢量机身；壁纸由容器的共享屏幕遮罩层合成。
// Never choose a device identity or an asset URL from its user-changeable name.
const version='1.2.0-20261220-native-1';
const frameProfiles={
 'iPhone15,3':'iphone-14-pro-max',
 'iPhone19,3':'iphone-18-pro-max',
 'iPhone19,4':'iphone-duo',
 'iPhone19,7':'iphone-18-pro-max',
};
export function deviceKind(device){
 const type=typeof device?.productType==='string'?device.productType:'';
 return type.startsWith('iPad')?(deviceModelSource(type).includes('mini')?'iPad mini':'iPad'):type.startsWith('iPod')?'iPod touch':'iPhone';
}
export function shortDeviceModel(device){
 return deviceModelName(device?.productType).replace(/\s+Wi-Fi.*$/,'').replace(t("（全球版）"),'').replace(t("（中国版）"),'').trim()||(typeof device?.productType==='string'?device.productType:'')||t("型号待读取");
}
export function deviceTail(device,devices=[]){
 const id=typeof device?.id==='string'?device.id:'';
 if(!id)return '';
 let length=Math.min(6,id.length);
 const others=devices.filter(d=>d.id&&d.id!==id).map(d=>d.id.toLowerCase());
 while(length<id.length&&others.some(other=>other.slice(-length)===id.toLowerCase().slice(-length)))length=Math.min(length+2,id.length);
 return id.slice(-length).toUpperCase();
}
export function deviceDisplayLabel(device,devices=[]){
 const tail=deviceTail(device,devices);
 return [device?.name||deviceKind(device),shortDeviceModel(device),tail?`${device?.archiveOnly?t("档案"):t("尾号")} ${tail}`:''].filter(Boolean).join(' · ');
}
export function deviceIdentitySubtitle(device,devices=[]){
 const tail=deviceTail(device,devices);
 return [deviceSubtitle(device),tail?`${device?.archiveOnly?t("档案"):t("设备尾号")} ${tail}`:''].filter(Boolean).join(' · ');
}
export function backupDisplayLabel(backup){
 const associated=typeof backup?.displayDeviceId==='string'?backup.displayDeviceId:'';
 if(associated)return t("{0} · 已导入 · 尾号 {1}", backup.deviceName||'iPhone / iPad', associated.slice(-6).toUpperCase());
 const id=typeof backup?.deviceId==='string'?backup.deviceId:'';
 return [backup?.deviceName||'iPhone / iPad',id?`${backup?.imported?t("档案"):t("尾号")} ${id.slice(-6).toUpperCase()}`:''].filter(Boolean).join(' · ');
}
export function deviceActivity(device,tasks=[]){
 const task=device?.id&&!device.archiveOnly?primaryDeviceTask(Array.isArray(tasks)?tasks.filter(t=>t&&typeof t==='object'):[],device.id,active):null;
 if(task&&active(task)&&phonePhaseComplete(task))return {kind:'backup',nas:true,label:t("NAS 正在保存备份，手机部分已完成")};
 if(task?.kind==='baseprepare'&&active(task))return {kind:'backup',nas:true,label:task.copyOnly?t("备份已保存，NAS 正在完成收尾"):t("正在完成 NAS 后续工作")};
 if(task?.kind==='backup'||task?.kind==='restore')return {kind:task.kind,label:`${task.kind==='backup'?t("备份"):t("还原")} · ${stateLabel(task.state)}${device.connected?'':t(" · 设备未连接")}`};
 if(!device?.archiveOnly&&!device?.connected&&device?.connectionProbing===true)return {kind:'probing',label:t("正在探测连接")};
 return device?.archiveOnly?{kind:'archive',label:t("离线备份档案")}:device?.connected?{kind:'online',label:t("设备在线")}:{kind:'offline',label:t("设备未连接")};
}
export const deviceActivityId=device=>'device-status-'+encodeURIComponent(device?.id||'');
export function deviceActivityHTML(device,tasks=[]){
 const status=deviceActivity(device,tasks),operation=status.kind==='backup'||status.kind==='restore';
 if(status.kind==='probing')return `<span id="${esc(deviceActivityId(device))}" class="tk-count tk-device-probing" role="img" aria-label="${esc(status.label)}" title="${esc(status.label)}"></span>`;
 if(!device?.connected&&!status.nas||device.archiveOnly)return `<span id="${esc(deviceActivityId(device))}" class="sr-only">${esc(status.label)}</span>`;
 return `<span id="${esc(deviceActivityId(device))}" class="tk-count tk-device-status tk-device-status--${operation?'busy':'online'}" role="img" aria-label="${esc(status.label)}" title="${esc(status.label)}">${operation?icon('device-activity'):'<span class="tk-dot" aria-hidden="true"></span>'}</span>`;
}
export function crossDeviceRestoreWarning(source,target){
 const family=value=>typeof value?.productType==='string'?(/^(iPhone|iPad)\d+,\d+$/.exec(value.productType)?.[1]||''):'';
 const a=family(source),b=family(target);
 return a&&b&&a!==b?t("这是 iPhone 与 iPad 之间的跨类型还原：照片、信息及附件、语音备忘录和不兼容的 App 可能无法转移。不能保证内容与原设备完全一致，请按苹果实际支持范围核对。"):'';
}
export function deviceArtwork(device){
 const type=typeof device?.productType==='string'?device.productType.trim():'';
 const name=deviceModelSource(type);
 const known=!!name;
 let family='device-unknown';
 // Only catalogued product identifiers may select a hardware silhouette.
 if(known){
  if(type.startsWith('iPad')){
   family='ipad-flat';
   if(name.includes('mini'))family=/\b[6-9]th generation|A17|A20/.test(name)?'ipad-mini':'ipad-home';
   else if(name.includes('Air'))family=/\b[4-9]th generation|\(M\d|11-inch|13-inch/.test(name)?'ipad-flat':'ipad-home';
   else if(name.includes('Pro'))family=/9\.7-inch|10\.5-inch|12\.9-inch \((?:1st|2nd) generation\)/.test(name)?'ipad-home':'ipad-flat';
   else if(!/\b[1-9]\dth generation|\(A1[6-9]|\(A2[0-9]/.test(name))family='ipad-home';
  }else if(type==='iPhone19,4')family='iphone-duo';
  else if(type.startsWith('iPod'))family='iphone-home';
  else if(type.startsWith('iPhone')){
   if(/iPhone (?:X|11|12|13)|iPhone 14(?: Plus)?$|iPhone 1[67]e/.test(name))family='iphone-notch';
   else if(/^iPhone SE\b/.test(name)||/^iPhone(?:[1-9]|10),\d+$/.test(type))family='iphone-home';
   else family='iphone-island';
  }
 }
 const finish=known?deviceFinish(device):null;
 const model=shortDeviceModel(device);
 const description=!known?`${t("未知设备")}${t("，型号外观尚待确认")}`:finish
  ?t("{0} · 设备正面外观示意",model)
  :t("{0} · 生成的同系列正面外观示意，颜色不代表实机颜色{1}",model,'');
 const profile=known&&Object.hasOwn(frameProfiles,type)?frameProfiles[type]:'';
 return {family,known,kind:deviceKind(device),profile,finish,hero:`/static/images/${family}.svg?v=${version}`,small:`/static/images/${family}.svg?v=${version}`,description};
}

function deviceArtworkStyle(finish) {
 return finish?`--tk-device-rim:${finish.rim};--tk-device-highlight:${finish.highlight};--tk-device-shadow:${finish.shadow}`:'';
}

export function deviceArtworkAttributes(art,width,height) {
 const profile=art.profile?` data-frame="${esc(art.profile)}"`:'';
 const finish=art.finish?` data-finish="${esc(art.finish.name||'custom')}"`:'';
 // Contain the complete 480:720 canvas even when callers request a different box ratio.
 const size=Number.isFinite(width)&&width>0&&Number.isFinite(height)&&height>0?Math.min(width,height*2/3):0;
 const style=[size?`--device-art-width:${size}px;--device-art-height:${size*1.5}px`:'',deviceArtworkStyle(art.finish)].filter(Boolean).join(';');
 return `data-family="${esc(art.family)}"${profile}${finish}${style?` style="${esc(style)}"`:''}`;
}

export function applyDeviceArtwork(image,art) {
 const frame=image.parentElement;
 if(image.getAttribute('src')!==art.hero)image.src=art.hero;
 if(frame.dataset.family!==art.family)frame.dataset.family=art.family;
 if(art.profile) {
  if(frame.dataset.frame!==art.profile)frame.dataset.frame=art.profile;
 } else if(frame.hasAttribute('data-frame'))frame.removeAttribute('data-frame');
 if(art.finish) {
  const finish=art.finish.name||'custom';
  const style=deviceArtworkStyle(art.finish);
  if(frame.dataset.finish!==finish)frame.dataset.finish=finish;
  if(frame.getAttribute('style')!==style)frame.setAttribute('style',style);
 } else if(frame.hasAttribute('data-finish')){
  frame.removeAttribute('data-finish');
  frame.removeAttribute('style');
 }
}

export function deviceThumbnailHTML(device,width=30,height=45,className='') {
 const art=deviceArtwork(device);
 return `<span class="tk-device-thumb${className?` ${esc(className)}`:''}" ${deviceArtworkAttributes(art,width,height)}><img src="${esc(art.small)}" width="480" height="720" alt="" decoding="async"></span>`;
}
