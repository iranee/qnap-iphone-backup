import {liveNativeMediaURL,readLiveNativeMedia} from './live-native-media.js?v=1.1.0-20261219-native-1';
import {nativeLiveFolderURL} from './native-api.js?v=1.1.0-20261219-native-1';
import {decodeNativeImage} from './native-image.js?v=1.1.0-20261219-native-1';
import {capturePreview} from './preview-cache.js?v=1.1.0-20261219-native-1';
import {DEVICE_CALLS_PATH,redactDeviceDiagnostics,formatDuration,retentionText} from './diagnostics-view.js?v=1.1.0-20261219-native-1';
import {isIdentityError} from './identity-error.js?v=1.1.0-20261219-native-1';
import {nativePairingPresentation,restoreTargets,restoreTransportAvailable} from './connections.js?v=1.1.0-20261219-native-1';
import {startConfirmedRestore,restoreSpacePresentation,restoreSubmissionPresentation,restorePasswordIssue} from './restore-start.js?v=1.1.0-20261219-native-1';
import {encryptionRequest,encryptionUnavailable} from './encryption-view.js?v=1.1.0-20261219-native-1';
import {nativeOperationMessage,readNativeOperation} from './native-operations.js?v=1.1.0-20261219-native-1';
import {renderTaskDetails} from './task-view.js?v=1.1.0-20261219-native-1';
import {canCancelTask} from './backup-model.js?v=1.1.0-20261219-native-1';
import {active,batteryIcon} from './ui.js?v=1.1.0-20261219-native-1';
import {searchApps} from './app-search.js?v=1.1.0-20261219-native-1';
import {mediaViewer} from './media-viewer.js';

const INFO=[
  ['电池',[['batteryPercent','当前电量'],['charging','正在充电']]],
  ['备份与安全',[['latestBackupEncrypted','最新 NAS 备份已加密'],['WillEncrypt','本地备份加密已开启'],['RequiresEncryption','要求加密备份'],['CloudBackupEnabled','iCloud 备份已开启'],['LastCloudBackupDate','最近一次 iCloud 备份'],['IsAssociated','查找已开启'],['DeveloperModeStatus','开发者模式已开启'],['AirplaneMode','飞行模式已开启']]],
  ['系统与地区',[['DeviceClass','设备类别'],['ModelNumber','销售型号'],['RegulatoryModelNumber','监管型号'],['BuildVersion','系统构建号'],['ReleaseType','系统发行类型'],['Language','语言'],['Locale','区域格式'],['RegionInfo','销售地区'],['TimeZone','时区'],['DeviceColor','设备颜色代码'],['DeviceEnclosureColor','外壳颜色代码']]],
  ['蜂窝网络',[['CarrierBundleVersion','运营商配置版本'],['PhoneNumber','电话号码'],['InternationalMobileEquipmentIdentity','IMEI 1'],['InternationalMobileEquipmentIdentity2','IMEI 2'],['InternationalMobileSubscriberIdentity','IMSI 1'],['InternationalMobileSubscriberIdentity2','IMSI 2'],['InternationalMobileSubscriberIdentityOverride','IMSI Override'],['IntegratedCircuitCardIdentity','ICCID 1'],['IntegratedCircuitCardIdentity2','ICCID 2'],['MobileSubscriberCountryCode','MCC'],['MobileSubscriberNetworkCode','MNC'],['TelephonyCapability','支持蜂窝通话'],['SIMStatus','SIM 状态'],['SIMTrayStatus','SIM 卡托状态'],['SIM1IsEmbedded','SIM 1 eSIM'],['SIM2IsEmbedded','SIM 2 eSIM'],['SIMGID1','SIM 1 GID'],['SIMGID2','SIM 2 GID']]],
  ['硬件与诊断',[['CPUArchitecture','CPU 架构'],['HardwareModel','硬件型号'],['HardwarePlatform','硬件平台'],['FirmwareVersion','固件版本'],['ProtocolVersion','协议版本'],['ChipID','Chip ID'],['UniqueChipID','Unique Chip ID'],['ChipSerialNo','芯片序列号'],['SoftwareBehavior','Software Behavior'],['DieID','Die ID'],['BoardId','Board ID'],['CertID','Cert ID'],['HasSiDP','SiDP'],['ProductionSOC','Production SoC'],['BrickState','Brick State'],['UseRaptorCerts','Use Raptor Certs'],['PartitionType','分区类型'],['BasebandVersion','基带版本'],['BasebandStatus','基带状态'],['BasebandSerialNumber','基带序列号'],['MLBSerialNumber','主板序列号'],['BootSessionID','Boot Session ID'],['WiFiAddress','Wi-Fi MAC'],['BluetoothAddress','Bluetooth MAC'],['EthernetAddress','Ethernet MAC'],['systemSpace','系统分区容量']]],
  ['iOS 接入诊断',[['HostAttached','主机接入标记'],['TrustedHostAttached','可信主机接入标记']]],
  ['辅助功能',[['VoiceOverTouchEnabledByiTunes','旁白'],['ZoomTouchEnabledByiTunes','缩放'],['InvertDisplayEnabledByiTunes','反转颜色'],['SpeakAutoCorrectionsEnabledByiTunes','朗读自动文本'],['MonoAudioEnabledByiTunes','单声道音频'],['ClosedCaptioningEnabledByiTunes','隐藏式字幕'],['AssistiveTouchEnabledByiTunes','辅助触控']]],
];
const MASK=new Set(['PhoneNumber','InternationalMobileEquipmentIdentity','InternationalMobileEquipmentIdentity2','InternationalMobileSubscriberIdentity','InternationalMobileSubscriberIdentity2','InternationalMobileSubscriberIdentityOverride','IntegratedCircuitCardIdentity','IntegratedCircuitCardIdentity2','UniqueChipID','ChipSerialNo','DieID','BasebandSerialNumber','MLBSerialNumber','BootSessionID','WiFiAddress','BluetoothAddress','EthernetAddress']);

export function scheduleWindowSegments(start,end){
  const clock=value=>typeof value==='string'&&/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(value);
  if(!clock(start)||!clock(end))return [];
  const minute=value=>Number(value.slice(0,2))*60+Number(value.slice(3)),first=minute(start),last=minute(end);
  return first===last?[[0,100]]:first<last?[[first/14.4,(last-first)/14.4]]:[[0,last/14.4],[first/14.4,(1440-first)/14.4]];
}

export function nextScheduleStart(schedule,lastBackupAt,timeZone,now=new Date()){
  const n=schedule?.native||{};
  if(!schedule?.enabled||!timeZone||!scheduleWindowSegments(n.startTime,n.endTime).length||!Number.isInteger(n.intervalHours)||n.intervalHours<1||n.intervalHours>720)return null;
  const previous=Date.parse(lastBackupAt),due=Number.isFinite(previous)?previous+n.intervalHours*3600000:now.getTime();
  let candidate=new Date(Math.max(now.getTime(),due));
  try{
    const formatter=new Intl.DateTimeFormat('en-GB',{timeZone,hour:'2-digit',minute:'2-digit',hourCycle:'h23'});
    for(let i=0;i<=2880;i++){
      const parts=formatter.formatToParts(candidate),value=parts.find(p=>p.type==='hour').value+':'+parts.find(p=>p.type==='minute').value;
      if(n.startTime===n.endTime||(n.startTime<n.endTime?value>=n.startTime&&value<n.endTime:value>=n.startTime||value<n.endTime))return candidate;
      candidate=new Date(Math.floor(candidate.getTime()/60000)*60000+60000);
    }
  }catch{}
  return null;
}

export function install(ctx){
  const {S,P,A,OPEN,SC,el,enc,esc,t,T,ic,row,grp,note,waiting,cur,cfg,go,draw,toast,sheet,shut,alertx,pick,fail,run,locked,api,mutate,loadSettings,loadOverview,bytes,date,size,getLocale,storagePathLabel,deviceKind,shortDeviceModel,deviceOSName,storeReq,accountReq,storageStarting,restoreStarted,openAllTasks}=ctx;
  const done=text=>toast(`${ic('ok',18)}${esc(text)}`);
  const top=()=>S.st.at(-1);
  const body=()=>[...SC.querySelectorAll(':scope>.pg:not(.out)')].at(-1)?.querySelector('.bd');
  const message=e=>e?.message||t('请稍后重试。');
  const retry=a=>`<button class="bt" data-a="${a}">${T('重试')}</button>`;
  const segs=(a,current,list)=>`<div class="sg">${list.map(([k,l])=>`<button class="${k===current?'on':''}" data-a="${a}:${k}">${T(l)}</button>`).join('')}</div>`;
  const hidden=v=>`<span class="rv" data-a="rev" data-v="${esc(v)}">•••• ••••</span>`;
  const secretKey=/serial|udid|uniquedevice|uniquechip|ecid|imei|meid|iccid|imsi|phonenumber|wifiaddress|bluetoothaddress|ethernetaddress|mlb/i;
  const secretValue=v=>/^[0-9a-f]{16,}$/i.test(v)||/^[0-9a-f]{8}-[0-9a-f]{16}$/i.test(v)||/^(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}$/i.test(v);
  const secret=(k,v)=>typeof v==='string'&&v.length>=6&&(secretKey.test(k)||secretValue(v))||typeof v==='number'&&secretKey.test(k);
  const short=v=>{v=String(v);return v.length>4?'…'+v.slice(-4):'…'};
  const flat=(v,p='',out=[])=>{
    if(v===null||v===undefined||v==='')out.push([p,'—']);
    else if(Array.isArray(v)){
      if(!v.length)out.push([p,'—']);
      else if(v.every(x=>x===null||typeof x!=='object'))out.push([p,v.join(', ')]);
      else v.forEach((x,i)=>flat(x,`${p}[${i}]`,out));
    }else if(typeof v==='object'){
      const keys=Object.keys(v);
      if(!keys.length)out.push([p,'—']);
      keys.forEach(k=>flat(v[k],p?`${p}.${k}`:k,out));
    }else out.push([p,secret(p,v)?short(v):String(v)]);
    return out;
  };
  const fieldRows=value=>flat(value).map(([k,v])=>v.length>44||v.includes('\n')?`<div class="rw blk"><b class="cm1">${esc(k)}</b><pre class="mo pre">${esc(v)}</pre></div>`:row(`<span class="cm1">${esc(k)}</span>`,{v:esc(v)}));
  async function copyText(text){
    if(navigator.clipboard&&window.isSecureContext){try{await navigator.clipboard.writeText(text);return true}catch{}}
    const box=el('textarea');box.value=text;box.readOnly=true;box.style.cssText='position:fixed;left:-9999px;top:0;opacity:0';
    document.body.append(box);box.select();box.setSelectionRange(0,text.length);
    let ok=false;try{ok=document.execCommand('copy')}catch{}
    box.remove();return ok;
  }
  const copyIcon='<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2.5"></rect><path d="M15 9V6.5A2.5 2.5 0 0 0 12.5 4h-6A2.5 2.5 0 0 0 4 6.5v6A2.5 2.5 0 0 0 6.5 15H9"></path></svg>';
  const copied=async text=>{if(await copyText(text))done(t('已复制'));else toast(T('复制没有成功，可在“原始数据”里手动选择。'))};

  const every=n=>n===24?t('每天'):n===168?t('每周一次'):n%24===0?t('每 {0} 天一次',n/24):t('每 {0} 小时一次',n);
  const battery=n=>n?n+'%':t('不限制');
  const windowLabel=(start,end)=>start===end?t('全天'):start>end?t('{0} – 次日 {1}',start,end):`${start} – ${end}`;
  // 点按后先按目标值显示，保存在后台进行；失败时还原并重读 NAS 上的设置。
  let scheduleSaving=false,scheduleShown=null;
  const scheduleTarget=()=>({id:S.dev,owner:S.user?.id,generation:S.identityGeneration});
  const sameScheduleTarget=target=>S.dev===target.id&&S.user?.id===target.owner&&S.identityGeneration===target.generation;
  const saveSchedule=(part,target=scheduleTarget())=>run(async()=>{
    const current=cfg();
    if(!target.id||!sameScheduleTarget(target)||scheduleSaving||!current||current.native?.scheduleEditable===false)return;
    if(current.schedule?.enabled!==true&&typeof part.enabled!=='boolean')return;
    if(locked())return draw(true);
    const before=current.schedule||{},shown={...current,schedule:{...before,...(typeof part.enabled==='boolean'?{enabled:part.enabled}:{}),native:{...before.native,...part.native}}};
    S.set=shown;scheduleSaving=true;scheduleShown={target,schedule:shown.schedule};draw(true);
    try{
      await mutate(`devices/${enc(target.id)}/settings`,{schedule:part},'PUT');
      if(!sameScheduleTarget(target))return;
      await loadSettings();if(sameScheduleTarget(target))done(t('已保存'));
    }catch(error){if(sameScheduleTarget(target)){if(S.set===shown)S.set=current;await loadSettings().catch(()=>{})}throw error}
    finally{scheduleSaving=false;scheduleShown=null;if(sameScheduleTarget(target))draw(true)}
  });
  P.auto=()=>{
    const d=cur(),c=cfg(),o={back:t('设置')};
    if(!d)return [t('自动备份'),note(T('还没有设备'),T('连接设备后才能设置自动备份。')),o];
    if(!c)return [t('自动备份'),waiting(T('正在读取设置…')),o];
    // 保存期间后台刷新会读回旧值，这里继续显示目标值。
    const s=(scheduleShown&&sameScheduleTarget(scheduleShown.target)?scheduleShown.schedule:c.schedule)||{},n=s.native||{},on=s.enabled===true,disabled=c.native?.scheduleEditable===false||scheduleSaving;
    const toggle=(k,v,label)=>`<button class="sw${v?' on':''}" data-a="sch:${k}" role="switch" aria-label="${esc(label)}" aria-checked="${!!v}"${disabled||!on&&k!=='enabled'?' disabled':''}></button>`;
    const action=key=>on&&!disabled?'sch:'+key:'',level=Number(n.minBatteryLevel)||0;
    const start=n.startTime||'00:00',end=n.endTime||'00:00',hours=Number(n.intervalHours)||24;
    const timeZone=document.documentElement?.dataset?.timezone,zone=timeZone==='Asia/Shanghai'?t('北京时间'):timeZone||t('应用时区');
    const now=new Date(),next=nextScheduleStart(s,s.lastBackupAt||d.lastBackupAt,timeZone,now);
    let nextText=t('等待备份条件满足');
    if(!on)nextText=t('已关闭');
    else if(d.autoBackupHold)nextText=t('自动备份已暂缓');
    else if(S.tasks.some(task=>task.deviceId===d.id&&active(task)))nextText=t('任务结束后重新判断');
    else if(next)nextText=next<=now?t('条件满足后开始'):t('预计 {0} 后',new Intl.DateTimeFormat(getLocale(),{timeZone,month:'short',day:'numeric',hour:'2-digit',minute:'2-digit',hour12:false}).format(next));
    const summary=on?t('{0}，在{1}开始。',every(hours),start===end?t('任意时间'):windowLabel(start,end)):t('已关闭，仍可手动备份。');
    const strip=`<div class="schedule-strip" aria-hidden="true"><div class="schedule-track">${scheduleWindowSegments(start,end).map(([left,width])=>`<i style="left:${left}%;width:${width}%"></i>`).join('')}</div><div class="schedule-ticks">${[0,6,12,18,24].map(hour=>`<span>${T('{0} 点',hour)}</span>`).join('')}</div></div>`;
    const timing=grp([row(T('备份频率'),{v:esc(every(hours)),a:action('frequency'),i:['clock','#0a84ff']}),row(T('备份时段'),{v:esc(windowLabel(start,end)),a:action('window'),i:['clock','#5e5ce6']}),strip,row(T('下次备份'),{v:esc(nextText),i:['cal','#8e8e93']})],T('时段只限制开始时间，已开始的备份会继续完成。'),T('什么时候备份（{0}）',zone));
    const conditions=grp([row(T('仅在充电时备份'),{i:['bolt','#ff9f0a'],x:toggle('onlyWhenCharging',n.onlyWhenCharging===true,t('仅在充电时备份'))}),row(T('电量不低于'),{v:esc(battery(level)),a:action('battery-preset'),i:['bat','#34c759']})],T('这两项只管自动备份；手动备份的最低电量在“设置”里单独设。'),T('满足条件才备份'));
    const html=`<section class="schedule-page${on?'':' off'}${scheduleSaving?' saving':''}">${grp([row(T('自动备份'),{i:['cal','#34c759'],x:toggle('enabled',on,t('自动备份'))})])}<p class="gf" role="status">${esc(summary)}</p><div class="schedule-options"${on?'':' inert aria-disabled="true"'}>${timing}${conditions}</div></section>`;
    return [t('自动备份'),html,o];
  };
  A.sch=(key)=>{
    const c=cfg();if(!c||c.native?.scheduleEditable===false||scheduleSaving)return;
    const s=c.schedule||{},n=s.native||{},target=scheduleTarget(),apply=part=>saveSchedule(part,target);
    if(key==='enabled')return apply({enabled:s.enabled!==true});
    if(s.enabled!==true)return;
    if(key==='onlyWhenCharging')return apply({native:{onlyWhenCharging:n.onlyWhenCharging!==true}});
    if(key==='frequency'||key==='battery-preset'){
      const frequency=key==='frequency',current=Number(n[frequency?'intervalHours':'minBatteryLevel'])||(frequency?24:0);
      const choices=(frequency?[24,48,72,168]:[0,10,20,30,50]).map(value=>[value,frequency?every(value):battery(value)]);
      choices.push(['custom',t('自定义'),choices.some(([value])=>value===current)?'':frequency?every(current):battery(current)]);
      return pick(t(frequency?'备份频率':'电量不低于'),choices,choices.some(([value])=>value===current)?current:'custom',value=>{
        if(!sameScheduleTarget(target))return;
        if(value==='custom')return A.sch(frequency?'interval':'battery');
        return apply({native:{[frequency?'intervalHours':'minBatteryLevel']:value}});
      });
    }
    if(key==='window'){
      const presets=[['all','全天','不限时段','00:00','00:00'],['early','凌晨','01:00 – 06:00','01:00','06:00'],['night','夜间','22:00 – 次日 06:00','22:00','06:00']];
      const current=n.startTime===n.endTime?'all':presets.find(p=>p[3]===n.startTime&&p[4]===n.endTime)?.[0]||'custom';
      const options=[...presets.map(([key,title,detail])=>[key,t(title),t(detail)]),['custom',t('自定义'),t('自己选开始时间和结束时间')]];
      const modal=sheet(`<header class="sheet-head"><h3>${T('备份时段')}</h3><p>${T('只在这段时间内开始自动备份')}</p></header><div class="sheet-body"><div class="gp">${options.map(([value,label,detail])=>`<button class="rw tap" data-window="${value}"><span class="rx">${esc(label)}<small>${esc(detail)}</small></span><span class="ck2" data-mark="${value}"${value===current?'':' hidden'}>${ic('check',20)}</span></button>`).join('')}</div><form id="schedule-window-form" class="schedule-window-form"${current==='custom'?'':' hidden'}><div class="gp"><label class="rw"><span class="rx">${T('开始时间')}</span><input name="startTime" type="time" step="60" min="00:00" max="23:59" value="${esc(n.startTime||'00:00')}" aria-label="${T('开始时间')}" required></label><label class="rw"><span class="rx">${T('结束时间')}</span><input name="endTime" type="time" step="60" min="00:00" max="23:59" value="${esc(n.endTime||'00:00')}" aria-label="${T('结束时间')}" required></label></div><p class="er" role="alert" hidden></p></form></div><footer class="sheet-footer"><button class="bt g" data-no>${T('取消')}</button><button class="bt" type="submit" form="schedule-window-form" data-submit${current==='custom'?'':' hidden'}>${T('完成')}</button></footer>`,'schedule-sheet');
      const form=modal.querySelector('form'),error=modal.querySelector('.er');
      modal.querySelector('[data-no]').onclick=()=>shut(modal);
      modal.querySelectorAll('[data-window]').forEach(button=>button.onclick=()=>{
        if(!sameScheduleTarget(target)){shut(modal);return}
        const value=button.getAttribute('data-window');
        if(value==='custom'){form.hidden=false;modal.querySelector('[data-submit]').hidden=false;modal.querySelectorAll('[data-mark]').forEach(mark=>mark.hidden=mark.getAttribute('data-mark')!=='custom');return}
        const preset=presets.find(item=>item[0]===value);shut(modal);return apply({native:{startTime:preset[3],endTime:preset[4]}});
      });
      form.onsubmit=event=>{
        event.preventDefault();if(!sameScheduleTarget(target)){shut(modal);return}
        const start=form.querySelector('[name=startTime]').value,end=form.querySelector('[name=endTime]').value;
        if(!scheduleWindowSegments(start,end).length){error.textContent=t('请选择开始时间和结束时间。');error.hidden=false;return}
        if(start===end){error.textContent=t('开始和结束不能相同。想不限时段，请选“全天”。');error.hidden=false;return}
        shut(modal);return apply({native:{startTime:start,endTime:end}});
      };
      return;
    }
    if(key==='interval'||key==='battery'){
      const interval=key==='interval',field=interval?'intervalHours':'minBatteryLevel',min=interval?1:0,max=interval?720:100,now=Number(n[field])||(interval?24:0);
      const label=t(interval?'备份频率':'电量不低于'),hint=t(interval?'输入 1–720 的整数，单位为小时。':'输入 0–100 的整数；0 表示不限制电量。');
      const modal=sheet(`<header class="sheet-head"><h3>${esc(label)}</h3></header><form class="sheet-form schedule-form"><div class="sheet-body"><label><span class="schedule-number"><input name="scheduleValue" aria-label="${esc(label)}" type="number" inputmode="numeric" min="${min}" max="${max}" step="1" value="${now}" required><button type="button" data-clear aria-label="${T('清空')}">${ic('x',16)}</button></span></label><p>${esc(hint)}</p><p class="er" role="alert" hidden></p></div><footer class="sheet-footer"><button class="bt g" type="button" data-no>${T('取消')}</button><button class="bt" type="submit">${T('保存')}</button></footer></form>`,'schedule-sheet');
      const input=modal.querySelector('input'),error=modal.querySelector('.er');
      modal.querySelector('[data-no]').onclick=()=>shut(modal);
      modal.querySelector('[data-clear]').onclick=()=>{input.value='';input.focus()};
      modal.querySelector('form').onsubmit=event=>{
        event.preventDefault();if(!sameScheduleTarget(target)){shut(modal);return}
        const text=input.value.trim(),value=Number(text);
        if(!/^\d+$/.test(text)||!Number.isSafeInteger(value)||value<min||value>max){error.hidden=false;error.textContent=hint;input.focus();return}
        shut(modal);if(value!==now)return apply({native:{[field]:value}});
      };
      input.focus();return;
    }
  };
  // 手动备份的最低电量和自动备份的条件分开存，自动备份没开也能改。
  let manualBatterySaving=false;
  A.manualbat=(key)=>{
    const c=cfg(),target=scheduleTarget();
    if(!c||!target.id||manualBatterySaving||!Number.isInteger(c.manualMinBattery))return;
    const now=c.manualMinBattery,label=t('手动备份最低电量');
    const save=value=>run(async()=>{
      if(!sameScheduleTarget(target)||value===now||manualBatterySaving||locked())return;
      manualBatterySaving=true;
      try{
        await mutate(`devices/${enc(target.id)}/settings`,{manualMinBattery:value},'PUT');
        if(!sameScheduleTarget(target))return;
        await loadSettings();if(sameScheduleTarget(target))done(t('已保存'));
      }finally{manualBatterySaving=false;if(sameScheduleTarget(target))draw(true)}
    });
    if(key!=='custom'){
      const choices=[0,10,20,30,50].map(value=>[value,battery(value)]),preset=choices.some(([value])=>value===now);
      choices.push(['custom',t('自定义'),preset?'':battery(now)]);
      return pick(label,choices,preset?now:'custom',value=>value==='custom'?A.manualbat('custom'):save(value));
    }
    const hint=t('输入 0–100 的整数；0 表示不限制电量。');
    const modal=sheet(`<header class="sheet-head"><h3>${esc(label)}</h3><p>${T('接上电源就不看电量')}</p></header><form class="sheet-form schedule-form"><div class="sheet-body"><label><span class="schedule-number"><input name="scheduleValue" aria-label="${esc(label)}" type="number" inputmode="numeric" min="0" max="100" step="1" value="${now}" required><button type="button" data-clear aria-label="${T('清空')}">${ic('x',16)}</button></span></label><p>${esc(hint)}</p><p class="er" role="alert" hidden></p></div><footer class="sheet-footer"><button class="bt g" type="button" data-no>${T('取消')}</button><button class="bt" type="submit">${T('保存')}</button></footer></form>`,'schedule-sheet');
    const input=modal.querySelector('input'),error=modal.querySelector('.er');
    modal.querySelector('[data-no]').onclick=()=>shut(modal);
    modal.querySelector('[data-clear]').onclick=()=>{input.value='';input.focus()};
    modal.querySelector('form').onsubmit=event=>{
      event.preventDefault();
      const text=input.value.trim(),value=Number(text);
      if(!/^\d+$/.test(text)||!Number.isSafeInteger(value)||value>100){error.hidden=false;error.textContent=hint;input.focus();return}
      shut(modal);return save(value);
    };
    input.focus();
  };

  let encryptionOperation=null,encryptionError='',encryptionReading=false,encryptionToken=0,encryptionUSB=null,encryptionEvidence=null;
  const encryptionScope=d=>{
    const user=S.user,generation=S.identityGeneration,deviceGeneration=S.deviceGeneration;
    const stamp=value=>JSON.stringify([value?.id,value?.ownershipVersion,value?.connected,value?.connection,value?.paired,value?.usbEncryptionReady,value?.archiveOnly,value?.deletionPending]);
    const expected=stamp(d);let valid=true;
    return ()=>valid=valid&&S.user===user&&S.identityGeneration===generation&&S.deviceGeneration===deviceGeneration&&stamp(cur())===expected;
  };
  const encryptionDevice=()=>{
    const d=cur();encryptionReading?.same?.();
    if(encryptionEvidence&&!encryptionEvidence.same())encryptionEvidence=null;
    // Ordinary snapshots carry no encryption evidence. Keep the explicit read
    // local to this view, not in the global device list or another phone's state.
    return d?{...d,encrypted:encryptionEvidence?.encrypted??null}:null;
  };
  async function refreshEncryption(){
    const d=cur();if(!d||encryptionReading)return;
    const same=encryptionScope(d),frame=top(),request={same};
    const current=()=>same()&&top()===frame&&encryptionReading===request;
    encryptionReading=request;encryptionEvidence=null;encryptionError='';draw();
    try{
      const value=await api(`devices/${enc(d.id)}/encryption-status`);
      if(current())encryptionEvidence={same,encrypted:typeof value.encrypted==='boolean'?value.encrypted:null};
    }catch(error){if(!current())return;if(isIdentityError(error))throw error;encryptionError=message(error)}
    finally{if(encryptionReading===request){encryptionReading=false;draw()}}
  }
  // Says whether the app's USB service or the cable is the problem. Names only, no serial numbers.
  const usbUnavailableReason=d=>{
    const service=t('有线连接服务没有响应，请在 QTS 应用中心停止再启动“iPhone 备份”。');
    if(!d||d.ports_readable!==true||!Array.isArray(d.apple_devices))return service;
    const names=d.apple_devices.filter(name=>typeof name==='string'&&name).join(' / ');
    return service+' '+(names?t('备份主机已识别到 {0}，数据线没有问题。',names):t('备份主机的 USB 口上目前没有检测到 iPhone 或 iPad。'));
  };
  P.encrypt=()=>{
    const d=encryptionDevice(),o={back:t('设置')},title=t('备份加密');
    if(!d)return [title,note(T('还没有设备'),''),o];
    const state=d.encrypted===true?'已开启':d.encrypted===false?'未开启':'未确认',issue=encryptionUnavailable(d,S.tasks);
    const running=encryptionOperation?.udid===d.id&&encryptionOperation.state==='running';
    const controls=d.encrypted===true?grp([row(T('更改密码'),{a:'encform:change',i:['lock','#34c759']}),row(T('关闭加密'),{a:'encform:disable',i:['lock','#8e8e93']})]):grp([row(T('开启备份加密'),{a:'encform:enable',i:['lock','#34c759']})]);
    const result=encryptionOperation?.udid===d.id?note(T('最近操作'),esc(nativeOperationMessage(encryptionOperation)),`<button class="bt g" data-a="encresult">${T('重新读取状态')}</button>`):'';
    const usb=encryptionUSB?.deviceId===d.id&&encryptionUSB.owner===S.user?.id&&encryptionUSB.generation===S.identityGeneration&&(encryptionUSB.state!=='ready'||encryptionUSB.expiresAt>Date.now())?encryptionUSB:null;
    const usbStatus=!usb?'':`<div class="usb-discovery-status" role="${usb.state==='failed'?'alert':'status'}"><strong>${T(usb.state==='pending'?'正在开启 USB 发现…':usb.state==='ready'?'USB 发现已开启':'暂时无法开启 USB 发现')}</strong><p>${usb.restoring?esc(usb.reason):T(usb.state==='pending'?'正在等待 NAS 的 USB 服务确认，请稍候。':usb.state==='ready'?'请插入数据线，在手机上解锁并确认信任。':'尚未确认 USB 发现已开启。可重试；如果仍然失败，请查看日志与诊断。')}</p>${usb.state==='failed'&&usb.reason&&!usb.restoring?`<p>${esc(usb.reason)}</p>`:''}${usb.detail?`<details><summary>${T('诊断信息')}</summary><code>${esc(usb.detail)}</code></details><button type="button" class="usb-diagnostics-link" data-a="go:logs">${T('日志与诊断')}</button>`:''}</div>`;
    const connect=(issue&&d.connection!=='usb'||usb)?usbStatus+`<button type="button" class="bt g" data-a="encusb"${encryptionUSB?.state==='pending'?' disabled':''}>${T(usb?.state==='pending'?'正在开启 USB 发现…':usb?.state==='failed'?'重试':'连接 USB')}</button>`:'';
    return [title,note(T('当前状态：{0}',t(encryptionReading?'正在检测…':state)),'')+note(T('备份密码'),T('不是手机锁屏密码，也不是 Apple 账户密码。')+' '+T('历史备份仍需当时使用的密码。'))+((issue||usb)?note(T('先确认 USB 连接和信任'),esc(issue||''),connect):'')+(encryptionError?note(T('操作没有完成'),esc(encryptionError)):'')+(running?'':controls)+`<button class="bt g" data-a="encrefresh"${encryptionReading?' disabled':''}>${T(encryptionReading?'正在检测…':'重新检测')}</button>`+result,o];
  };
  OPEN.encrypt=async()=>{encryptionError='';encryptionReading=false;encryptionEvidence=null;go('encrypt');await refreshEncryption()};
  A.encrefresh=()=>run(refreshEncryption);
  A.encusb=()=>run(async()=>{
    const d=cur();if(!d||encryptionUSB?.state==='pending')return;
    encryptionUSB?.close?.();
    const attempt={deviceId:d.id,owner:S.user?.id,generation:S.identityGeneration,state:'pending',detail:''},frame=top(),tab=S.tab;
    let closed=false,ownership=null,timer;
    const close=()=>{
      if(closed)return;closed=true;observer.disconnect();clearTimeout(timer);
      globalThis.window?.removeEventListener?.('pagehide',close);
      if(encryptionUSB===attempt)encryptionUSB=null;
      // Never await stop or claim it succeeded. The same ownership also cancels a late start.
      if(ownership)try{Promise.resolve(mutate('usb-discovery',{action:'stop',...ownership},'POST',{keepalive:true})).catch(()=>{})}catch{}
    };
    const current=()=>{
      if(closed)return false;
      if(encryptionUSB===attempt&&S.user?.id===attempt.owner&&S.identityGeneration===attempt.generation&&cur()?.id===d.id&&top()===frame&&S.tab===tab)return true;
      close();return false;
    };
    const observer=new MutationObserver(()=>current());
    attempt.close=close;encryptionUSB=attempt;draw();
    observer.observe(SC,{childList:true,subtree:true,attributes:true});
    globalThis.window?.addEventListener?.('pagehide',close);
    timer=setTimeout(close,10*60*1000);
    try{
      const initial=await api('usb-discovery');if(!current())return;
      if(!initial.supported){attempt.reason=usbUnavailableReason(initial.diagnosis);throw new Error('usb_discovery_unavailable')}
      const token=Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),byte=>byte.toString(16).padStart(2,'0')).join('');
      ownership={token,expected_token:initial.token};
      let result=await mutate('usb-discovery',{action:'start',...ownership});
      if(!current())return;
      if(result.token!==token)throw new Error('unexpected_discovery_token');
      const ready=()=>result.token===token&&result.supported&&result.confirmed&&result.requested&&result.active&&result.expires_at*1000>Date.now();
      for(let i=0;i<20&&!ready();i++){
        await new Promise(r=>setTimeout(r,500));if(!current())return;
        result=await api('usb-discovery');if(!current())return;
      }
      if(!ready())throw new Error(t('USB 服务没有确认开始发现，请查看日志与诊断。'));
      attempt.state='ready';attempt.expiresAt=result.expires_at*1000;
    }catch(error){
      if(!current())return;
      if(isIdentityError(error)){close();throw error}
      attempt.state='failed';attempt.detail=[error?.code,error?.message].filter((value,index,values)=>value&&values.indexOf(value)===index).join(' · ');
      if(error?.code==='usb_discovery_restore_busy'){attempt.restoring=true;attempt.detail='';attempt.reason=t('正在还原手机，还原结束后再连接 USB。')}
    }finally{
      if(current())draw();
    }
  });
  async function encryptionResult(token=encryptionToken){
    const op=encryptionOperation,d=cur();if(!op||!d||op.udid!==d.id||encryptionReading)return;
    const same=encryptionScope(d),frame=top(),request={same};
    const current=()=>same()&&top()===frame&&token===encryptionToken&&encryptionReading===request;
    encryptionReading=request;
    try{
      const value=await readNativeOperation(op,api);
      if(!current()||op!==encryptionOperation)return;
      encryptionOperation=value;encryptionError='';
      if(value.state!=='running'){
        encryptionEvidence=null;
        const status=await api(`devices/${enc(d.id)}/encryption-status`);
        if(current())encryptionEvidence={same,encrypted:typeof status.encrypted==='boolean'?status.encrypted:null};
      }
    }catch(error){if(!current())return;if(isIdentityError(error))throw error;encryptionError=message(error)}
    finally{if(encryptionReading===request){encryptionReading=false;draw()}}
    if(same()&&top()===frame&&token===encryptionToken&&encryptionOperation?.state==='running'&&top()?.n==='encrypt')setTimeout(()=>run(()=>encryptionResult(token)),1500);
  }
  A.encresult=()=>run(()=>encryptionResult(++encryptionToken));
  A.encform=operation=>{
    const d=encryptionDevice();if(!d)return;
    const issue=encryptionUnavailable(d,S.tasks);
    if(issue)return toast(esc(issue));
    if(d.encrypted===null)return toast(T('尚未确认设备的加密状态，请关闭窗口后重新检测。'));
    if(encryptionOperation?.udid===d.id&&encryptionOperation.state==='running')return toast(T('后台正在执行，尚未确认完成。关闭窗口不会取消操作。'));
    if(operation==='disable'&&d.requiresEncrypt)return toast(T('设备管理策略要求备份加密，不能关闭。'));
    const fresh=operation==='enable',changing=operation!=='disable',title=t(fresh?'开启加密':changing?'更改密码':'关闭加密');
    const field=(key,label)=>`<label>${T(label)}<input type="password" name="${key}" autocomplete="${key==='password'?'off':'new-password'}" maxlength="255" spellcheck="false" autocapitalize="off" required></label>`;
    const s=sheet(`<h3>${esc(title)}</h3><p>${esc(d.name||deviceKind(d))}</p><form class="encform">${fresh?'':field('password','原备份密码')}${changing?field('newPassword',fresh?'设置备份密码':'新备份密码')+field('confirmation','再次输入密码'):''}<p>${T('不是手机锁屏密码，也不是 Apple 账户密码。')}</p><p>${T('历史备份仍需当时使用的密码。')}</p><button type="button" data-reveal>${T('显示密码')}</button><p class="er" role="alert" hidden></p><button class="bt" type="submit">${esc(title)}</button><button class="bt g" type="button" data-no>${T('取消')}</button></form>`);
    const form=s.querySelector('form'),inputs=[...form.querySelectorAll('input')],error=form.querySelector('.er'),submit=form.querySelector('[type=submit]');
    let busy=false;
    const close=()=>{if(busy)return;inputs.forEach(x=>x.value='');shut(s)};
    s.querySelector('.bk').onclick=close;form.querySelector('[data-no]').onclick=close;
    form.querySelector('[data-reveal]').onclick=e=>{const reveal=inputs[0]?.type==='password';inputs.forEach(x=>x.type=reveal?'text':'password');e.currentTarget.textContent=t(reveal?'隐藏密码':'显示密码')};
    form.onsubmit=async e=>{
      e.preventDefault();if(busy)return;
      let request;
      try{
        if(cur()?.id!==d.id)throw new Error(t('设备或登录身份已变化，请关闭窗口后重新操作。'));
        const values=Object.fromEntries(inputs.map(x=>[x.name,x.value]));request=encryptionRequest(encryptionDevice(),operation,values,S.tasks);
        busy=true;form.querySelectorAll('button,input').forEach(x=>x.disabled=true);submit.textContent=t('正在提交…');inputs.forEach(x=>x.value='');
        encryptionOperation=await mutate(`devices/${enc(d.id)}/encryption`,request);
        shut(s);draw();await encryptionResult(++encryptionToken);
      }catch(e){if(isIdentityError(e)){fail(e);return}error.textContent=message(e);error.hidden=false}
      finally{if(request){request.password='';request.newPassword=''}busy=false;form.querySelectorAll('button,input').forEach(x=>x.disabled=false);submit.textContent=title}
    };
  };

  // 恢复：许可与本次覆盖确认独立，所有异步边界重新核对当前身份和选择。
  let restoreSheet=null,restorePending=false;
  A.restore=backupId=>{
    if(restorePending)return toast(T('正在提交还原，请先等待结果并查看任务。'));
    restoreSheet?.close();
    const uid=S.user?.id,generation=S.identityGeneration;
    const sameIdentity=()=>S.user?.id===uid&&S.identityGeneration===generation;
    const identityError=()=>Object.assign(new Error(t('设备或登录身份已变化，请关闭窗口后重新操作。')),{status:403,code:'account_identity_changed'});
    if(!uid)return fail(identityError());
    const source=()=>S.backups.find(b=>b.id===backupId&&b.restoreAvailable===true&&b.locationAvailable!==false);
    if(!source())return toast(T('这份备份暂不可用于还原，请刷新备份记录并检查目录授权。'));
    const targets=()=>restoreTargets(S.devices).filter(d=>!d.archiveOnly&&!d.deletionPending);
    const devices=targets(),initial=devices.find(d=>d.id===S.dev)||devices[0];
    const label=d=>[d.name||deviceKind(d),shortDeviceModel(d),t('尾号 {0}',d.id.slice(-6).toUpperCase())].filter(Boolean).join(' · ');
    const s=sheet(`<h3>${T('恢复到设备')}</h3><form class="restore-form" novalidate><div class="review" data-source></div><label>${T('目标设备')}<select name="targetDeviceId">${devices.map(d=>`<option value="${esc(d.id)}"${d.id===initial?.id?' selected':''}>${esc(label(d))}</option>`).join('')}${devices.length?'':`<option value="">${T('没有在线且已配对的目标设备')}</option>`}</select></label><label>${T('连接方式')}<select name="transport"></select></label><div class="review" data-target></div><p data-permission-status role="status"></p><button class="bt g" type="button" data-settings-open hidden>${T('前往设备设置')}</button><button class="bt g" type="button" data-settings-retry hidden>${T('重新读取还原许可')}</button><label class="check"><input type="checkbox" name="allowRestore"><span>${T('允许向这台设备还原')}</span></label><div data-password-field><label>${T('这份备份当时使用的密码')}<input type="password" name="password" autocomplete="off" spellcheck="false" autocapitalize="off"></label><button type="button" data-reveal>${T('显示密码')}</button><p>${T('仅填写这份备份当时使用的备份密码，不是手机锁屏密码，也不是 Apple 账户密码。')}</p><p data-password-note></p></div><p data-space role="status" hidden></p><div data-space-risk hidden><label class="check"><input type="checkbox" name="acceptLowSpace"><span>${T('我已了解剩余空间不足的风险，仍然还原')}</span></label></div><label class="check"><input type="checkbox" name="reviewed"><span>${T('我已在目标设备上关闭“查找”，核对了上方备份来源与目标设备，理解还原将覆盖目标设备现有数据，并同意开始本次还原。')}</span></label><p>${T('只支持已完成设置并已配对的设备。还原后请按手机提示完成操作。关闭页面不影响已经提交的任务。')}</p><p class="er" role="alert" hidden></p><p data-phase role="status" aria-live="polite"></p><button class="bt" type="submit">${T('开始还原')}</button><button class="bt g" type="button" data-tasks hidden>${T('查看全部任务')}</button><button class="bt g" type="button" data-no>${T('取消')}</button></form>`);
    const panel=s.querySelector('.shp'),form=s.querySelector('form'),target=form.querySelector('[name=targetDeviceId]'),transport=form.querySelector('[name=transport]');
    const allow=form.querySelector('[name=allowRestore]'),reviewed=form.querySelector('[name=reviewed]'),risk=form.querySelector('[name=acceptLowSpace]'),input=form.querySelector('[name=password]');
    const error=form.querySelector('.er'),submit=form.querySelector('[type=submit]'),tasks=form.querySelector('[data-tasks]'),settingsRetry=form.querySelector('[data-settings-retry]'),settingsOpen=form.querySelector('[data-settings-open]');
    const spaceNote=form.querySelector('[data-space]'),spaceRisk=form.querySelector('[data-space-risk]');
    let busy=false,closed=false,phase='',password='',permission=null,permissionTarget='',settingsSeq=0,settingsReading=false,settingsError='',spaceCheck=null,encryptedDiscovered=false,uncertain=false;
    const clearPassword=()=>{password='';input.value='';input.type='password';form.querySelector('[data-reveal]').textContent=t('显示密码')};
    const open=()=>!closed&&s.isConnected&&!s.classList.contains('off');
    const assertOpen=()=>{
      if(!sameIdentity())throw identityError();
      if(!open())throw new Error(t('还原窗口已关闭，请重新核对来源与目标。'));
    };
    const selectedTarget=()=>targets().find(d=>d.id===target.value);
    // 最新备份被替换后仍使用相同编号，必须重新核对其内容；可否删除、是否占用等后台状态不算替换，大小和加密状态从未知补成具体值也不算。
    const sourceId=b=>{const n=b?.native?.source;return b?JSON.stringify([b.createdAt,b.committedAt,n?.kind,n?.point_id,n?.store_id]):null};
    const sourceFacts=b=>[b?.size??null,typeof b?.encrypted==='boolean'?b.encrypted:null];
    let seenId,seenFacts;
    const remember=b=>{seenId=sourceId(b);seenFacts=sourceFacts(b)};
    const sourceReplaced=b=>{
      const facts=sourceFacts(b);
      if(sourceId(b)!==seenId||facts.some((v,i)=>v!==null&&seenFacts[i]!==null&&v!==seenFacts[i]))return true;
      seenFacts=facts.map((v,i)=>v??seenFacts[i]);return false;
    };
    remember(source());
    const picked=()=>target.value+'\n'+transport.value;
    let seenPick=picked();
    const encryption=b=>encryptedDiscovered?true:b?.encrypted===true?true:b?.encrypted===false?false:null;
    const spaceKey=(b=source(),d=selectedTarget())=>b&&restoreTransportAvailable(d,transport.value,false)?JSON.stringify([sourceId(b),sourceFacts(b),d.id,transport.value]):null;
    const clearSpace=()=>{
      if(!spaceCheck)return;
      const check=spaceCheck;spaceCheck=null;check.controller.abort();
    };
    const dispose=()=>{
      if(closed)return;
      closed=true;settingsSeq++;clearSpace();clearInterval(watch);clearPassword();observer.disconnect();document.removeEventListener('keydown',onKey);
      if(restoreSheet===handle)restoreSheet=null;
    };
    const close=(force=false)=>{if(busy&&!force)return;dispose();shut(s)};
    const onKey=e=>{
      if(e.key==='Escape'&&open()&&[...SC.querySelectorAll('.shw:not(.off)')].at(-1)===s){e.preventDefault();if(!busy)close()}
    };
    // Also erase secrets when navigation removes the sheet or an external shut marks it off.
    const observer=new MutationObserver(reconcileSelection);
    // 账号、备份来源和设备是普通应用状态，变化时没有 DOM 通知，窗口打开期间定时核对。
    const watch=setInterval(reconcileSelection,250);
    const handle={close};restoreSheet=handle;
    observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
    document.addEventListener('keydown',onKey);
    panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-label',t('恢复到设备'));panel.tabIndex=-1;
    s.querySelector('.bk').onclick=()=>close();form.querySelector('[data-no]').onclick=()=>close();
    const showError=text=>{error.textContent=text;error.hidden=!text;tasks.hidden=!text};
    const details=()=>{
      const b=source(),d=selectedTarget(),encrypted=encryption(b);
      const fact=(name,value)=>row(T(name),{v:esc(value||'—')});
      form.querySelector('[data-source]').innerHTML=grp([
        fact('备份来源',b?[b.deviceName||t('备份来源'),b.deviceId?t('尾号 {0}',b.deviceId.slice(-6).toUpperCase()):''].filter(Boolean).join(' · '):t('备份已不可用')),
        fact('备份日期',b?date(b.createdAt||b.committedAt):''),fact('备份大小',b?size(b.size):''),fact('备份加密',t(encrypted===true?'已加密':encrypted===false?'未加密':'加密状态尚未确认'))
      ]);
      const total=Number.isSafeInteger(d?.storageTotal)&&d.storageTotal>0?d.storageTotal:null;
      const free=Number.isSafeInteger(d?.storageAvailable)&&d.storageAvailable>=0&&(total===null||d.storageAvailable<=total)?d.storageAvailable:null;
      form.querySelector('[data-target]').innerHTML=grp([
        fact('目标设备',d?label(d):t('没有在线且已配对的目标设备')),
        fact('操作系统',d?.iosVersion?`${deviceOSName(d.productType,d.iosVersion)} ${d.iosVersion}`:''),
        fact('总容量',total===null?'':bytes(total)),fact('剩余空间',free===null?'':bytes(free))
      ]);
      form.querySelector('[data-password-field]').hidden=encrypted===false;
      input.required=encrypted===true;
      form.querySelector('[data-password-note]').textContent=t(encrypted===null?'加密状态尚未确认，可先填写备份密码；未加密可留空，预检发现加密时必须填写。':'密码会在提交或关闭窗口后清空；再次提交前需要重新填写。');
    };
    const sync=()=>{
      if(!open())return;
      form.querySelectorAll('button,input,select').forEach(x=>x.disabled=busy||uncertain);
      form.querySelector('[data-no]').disabled=busy;tasks.disabled=busy;
      const ready=permission===true&&permissionTarget===target.value&&!settingsReading;
      allow.disabled=busy||uncertain||!ready;
      settingsRetry.disabled=busy||uncertain||settingsReading;
      submit.disabled=busy||uncertain||!ready||!spaceCheck||spaceCheck.key!==spaceKey()||spaceCheck.pending||spaceCheck.value?.status==='capacity_insufficient';
      submit.textContent=busy?phase==='permission'?t('正在读取还原许可…'):restoreSubmissionPresentation(phase).button:t(uncertain?'请先核对全部任务':'开始还原');
      submit.setAttribute('aria-busy',String(busy||spaceCheck?.pending===true));
      form.querySelector('[data-phase]').textContent=busy?submit.textContent:uncertain?'':!source()?t('暂时读不到这份备份，读到后可以继续。'):target.value&&!restoreTransportAvailable(selectedTarget(),transport.value,false)?t('目标设备暂时没有按所选方式连上，重新连上后可以继续。'):'';
      form.querySelector('[data-permission-status]').textContent=settingsReading?t('正在读取还原许可…'):settingsError?t('还原许可读取失败，不能开始还原。'):permission===true?t('这台设备的还原许可已开启；仍需明确勾选并确认本次还原。'):permission===false?t('请先在目标设备设置中开启允许还原，再重新确认。'):t('请选择在线且已配对的目标设备。');
      settingsOpen.hidden=permission!==false;
      settingsRetry.hidden=!settingsError&&permission!==false;
    };
    const readSelection=()=>{
      assertOpen();
      const b=source(),d=selectedTarget();
      if(!b)throw new Error(t('这份备份暂不可用于还原，请刷新备份记录并检查目录授权。'));
      if(sourceReplaced(b)){updateSource(b);throw new Error(t('备份来源已更新，请重新核对来源信息后再确认。'))}
      if(picked()!==seenPick){seenPick=picked();resetSelection();readSpace();throw new Error(t('还原选择已变化或窗口已关闭，请重新核对并点击开始还原。'))}
      if(!d||!restoreTransportAvailable(d,transport.value,false))throw new Error(t('目标设备或连接方式已不可用，请重新连接并核对。'));
      if(settingsReading||permission===null||permissionTarget!==d.id)throw new Error(t('尚未可靠读取目标设备的还原许可，请重新读取。'));
      if(permission!==true)throw new Error(t('请先在目标设备设置中开启允许还原，再重新确认。'));
      if(!spaceCheck||spaceCheck.key!==spaceKey(b,d)||spaceCheck.pending)throw new Error(t('正在读取目标设备的剩余空间…'));
      if(!allow.checked)throw new Error(t('请明确勾选“允许向这台设备还原”。'));
      return {backupId:b.id,targetDeviceId:d.id,transport:transport.value,setupUSB:false,encrypted:encryption(b),reviewed:reviewed.checked===true,password:phase==='preflight'||phase==='submitting'?'':password,acceptLowSpace:spaceCheck.value?.status==='low'&&risk.checked===true};
    };
    async function readPermission(){
      const seq=++settingsSeq,id=target.value;
      permission=null;permissionTarget='';settingsError='';settingsReading=!!selectedTarget();showError('');sync();
      if(!settingsReading)return;
      try{
        assertOpen();
        const value=await api(`devices/${enc(id)}/settings`);
        if(seq!==settingsSeq||!open())return;
        assertOpen();
        if(target.value!==id||!selectedTarget())throw new Error(t('目标设备已变化或离线，请重新连接并核对。'));
        if(typeof value?.restoreEnabled!=='boolean')throw new Error(t('还原许可响应无效，请重新读取；没有开启任何许可。'));
        permission=value.restoreEnabled;permissionTarget=id;
      }catch(e){
        if(seq!==settingsSeq||!open())return;
        clearPassword();
        if(isIdentityError(e)){close(true);return fail(e)}
        settingsError=message(e);showError(settingsError);
      }finally{if(seq===settingsSeq){settingsReading=false;sync()}}
    }
    const renderSpace=()=>{
      const value=spaceCheck?.value,presentation=restoreSpacePresentation(value);
      spaceNote.hidden=!spaceCheck;
      spaceNote.textContent=!spaceCheck?'':spaceCheck.pending?t('正在读取目标设备的剩余空间…'):presentation.text+(value?.estimated?' '+t('仅按已知设备容量与备份大小估算，正式提交前由后端重新检查。'):'');
      spaceRisk.hidden=!presentation.low;
      if(spaceRisk.hidden)risk.checked=false;
    };
    const resetSelection=()=>{clearSpace();clearPassword();reviewed.checked=false;risk.checked=false;renderSpace();showError('');details();sync()};
    const updateSource=b=>{remember(b);encryptedDiscovered=false;resetSelection();readSpace()};
    function reconcileSelection(){
      if(!open()){dispose();return}
      if(!sameIdentity()){if(!busy)close();return}
      if(busy||uncertain)return;
      const b=source();
      if(b&&sourceReplaced(b)){updateSource(b);showError(t('备份来源已更新，请重新核对来源信息后再确认。'));return}
      // 选择框被改动但没有触发事件：按用户换了目标处理。
      if(picked()!==seenPick){seenPick=picked();resetSelection();readSpace();return}
      // 来源或设备暂时读不到、连接恢复、大小补全：只重读空间，勾选和密码保留。
      if((spaceCheck?.key??null)!==spaceKey()){clearSpace();renderSpace();details();sync();readSpace()}
    }
    async function readSpace(){
      if(!open()||!sameIdentity()||busy||uncertain)return;
      const key=spaceKey();if(key===null)return;
      const body={backupId,targetDeviceId:target.value,transport:transport.value,setupUSB:false,backupBytes:source()?.size??null},controller=new AbortController();
      const check=spaceCheck={key,controller,pending:true,value:null};
      const current=()=>spaceCheck===check&&!controller.signal.aborted&&open()&&sameIdentity()&&spaceKey()===key;
      renderSpace();sync();
      let value=null;
      try{value=await api('restore/space',{method:'POST',body,signal:controller.signal,timeoutMs:22000})}
      catch(e){if(current()&&isIdentityError(e)){close(true);return fail(e)}}
      reconcileSelection();
      if(!current())return;
      check.pending=false;check.value=value;renderSpace();sync();
    }
    target.onchange=()=>{
      if(busy||uncertain)return;
      if(!sameIdentity())return close();
      allow.checked=false;permission=null;permissionTarget='';
      const d=selectedTarget(),options=['usb','network'].filter(k=>restoreTransportAvailable(d,k,false));
      transport.innerHTML=options.map(k=>`<option value="${k}">${k==='usb'?'USB':'Wi-Fi'}</option>`).join('');
      transport.value=options.includes(d?.connection)?d.connection:options[0]||'';
      seenPick=picked();resetSelection();readPermission();readSpace();
    };
    transport.onchange=()=>{if(!busy&&!uncertain){if(!sameIdentity())return close();seenPick=picked();resetSelection();readSpace()}};
    settingsRetry.onclick=()=>{if(!busy&&!uncertain){allow.checked=false;reviewed.checked=false;clearPassword();return readPermission()}};
    settingsOpen.onclick=()=>{
      if(busy||uncertain)return;
      if(!sameIdentity())return close();
      const d=selectedTarget();if(!d)return;
      close();ctx.openDevice(d.id,'set');
    };
    form.querySelector('[data-reveal]').onclick=e=>{if(busy||uncertain)return;const reveal=input.type==='password';input.type=reveal?'text':'password';e.currentTarget.textContent=t(reveal?'隐藏密码':'显示密码')};
    tasks.onclick=async()=>{
      if(busy)return;
      clearPassword();
      try{assertOpen();await openAllTasks();close()}
      catch(e){if(isIdentityError(e)){close(true);return fail(e)}if(open())showError(message(e))}
    };
    form.onsubmit=async e=>{
      e.preventDefault();if(busy||uncertain||restorePending||!open())return;
      let attempted=false;
      try{
        password=input.value;
        const selection=readSelection();selection.password='';
        if(!selection.reviewed)throw new Error(t('请人工确认已关闭“查找”，核对来源与目标，并同意覆盖现有数据。'));
        const issue=(selection.encrypted===true||selection.encrypted!==false&&password)&&restorePasswordIssue(password);
        if(issue)throw new Error(issue);
        if(spaceCheck.value?.status==='capacity_insufficient')throw new Error(restoreSpacePresentation(spaceCheck.value).text);
        busy=true;restorePending=true;phase='permission';input.value='';input.type='password';form.querySelector('[data-reveal]').textContent=t('显示密码');showError('');sync();
        await readPermission();
        readSelection();
        const task=await startConfirmedRestore({readSelection,mutate:async(...args)=>{
          readSelection();
          try{return await mutate(...args)}finally{if(args[0]==='restore'&&args[1])args[1].password=''}
        },onPhase:value=>{phase=value;if(value==='submitting')attempted=true;sync()},onPreview:value=>{
          assertOpen();
          const accepted=spaceCheck?.key===spaceKey()&&spaceCheck.value?.status==='low'&&risk.checked;
          spaceCheck.value=value;risk.checked=!!accepted&&value?.status==='low';renderSpace();
        }});
        assertOpen();
        if(task===null){reviewed.checked=false;showError(t('请明确勾选空间风险并重新核对后再确认；加密备份需重新填写当时的密码。'));return}
        if(!/^rst-[a-f0-9]{32}$/.test(task?.id||'')||task.kind!=='restore'||task.deviceId!==selection.targetDeviceId||task.backupId!==selection.backupId||task.transport!==selection.transport)throw new Error(t('未取得有效还原任务，请先核对全部任务，确认是否已经提交。'));
        clearPassword();await restoreStarted(task);close(true);
      }catch(e){
        clearPassword();
        if(isIdentityError(e)){close(true);fail(e);return}
        if(!open())return;
        if(e?.code==='restore_password_required'){encryptedDiscovered=true;details()}
        uncertain=attempted;
        showError(message(e)+(uncertain?' '+t('任务可能已经提交，不能在此重复还原。请先查看全部任务并核对手机。'):''));
      }finally{clearPassword();if(busy){busy=false;restorePending=false}phase='';sync()}
    };
    target.onchange();panel.focus({preventScroll:true});
  };

  let taskDetails=null;
  A.task=async id=>{
    let task=S.tasks.find(value=>value.id===id);if(!task)return;
    taskDetails?.();
    const owner=S.user?.id,generation=S.identityGeneration;
    if(!owner)return;
    const sameIdentity=()=>S.user?.id===owner&&S.identityGeneration===generation;
    const canRecheck=value=>value?.id===id&&value.kind==='restore'&&!active(value)&&value.state!=='succeeded'&&!!value.backupId&&!value.devicePhaseCompletedAt;
    const s=sheet(`<i class="gr"></i><h3>${T('任务详情')}</h3><div class="task-content"></div><p class="er" data-read-error role="alert" hidden></p><div class="task-footer"><button class="bt g" data-stop>${T(task.kind==='backup'?'取消备份':'取消任务')}</button><button class="bt g" data-restore-recheck hidden>${T('重新检查还原条件')}</button><button class="bt g" data-read>${T('重新读取状态')}</button><button class="bt" data-close>${T('关闭')}</button></div>`);
    const panel=s.querySelector('.shp'),content=panel.querySelector('.task-content'),error=panel.querySelector('[data-read-error]'),stop=panel.querySelector('[data-stop]'),recheck=panel.querySelector('[data-restore-recheck]');
    panel.classList.add('task-sheet');panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-label',t('任务详情'));
    let timer,reading=false,closed=false,controller=null;
    const open=()=>!closed&&s.isConnected&&!s.classList.contains('off');
    const dispose=()=>{if(closed)return;closed=true;clearTimeout(timer);controller?.abort();observer.disconnect();document.removeEventListener('keydown',onKey);document.removeEventListener('visibilitychange',onVisibility);if(taskDetails===close)taskDetails=null};
    const close=()=>{dispose();shut(s)};
    const onKey=e=>{if(e.key==='Escape'&&open()&&[...SC.querySelectorAll('.shw:not(.off)')].at(-1)===s){e.preventDefault();close()}};
    const observer=new MutationObserver(()=>{if(!s.isConnected||s.classList.contains('off'))dispose()});
    const onVisibility=()=>{if(document.hidden){clearTimeout(timer);controller?.abort()}else if(open())read()};
    observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});document.addEventListener('keydown',onKey);document.addEventListener('visibilitychange',onVisibility);taskDetails=close;
    const paint=()=>{
      const sections=new Map([...content.querySelectorAll('[data-task-section]')].map(element=>[element.getAttribute('data-task-section'),element.open]));
      const scroll=content.scrollTop,focused=document.activeElement,section=focused?.tagName==='SUMMARY'&&content.contains(focused)?focused.parentElement.getAttribute('data-task-section'):null;
      content.innerHTML=renderTaskDetails(task,{actions:false,currentDevice:S.devices.find(d=>d.id===task.deviceId)});
      content.querySelectorAll('[data-task-section]').forEach(element=>{const key=element.getAttribute('data-task-section');if(sections.has(key))element.open=sections.get(key);if(key===section)element.querySelector('summary')?.focus({preventScroll:true})});
      content.scrollTop=scroll;stop.hidden=!canCancelTask(task);recheck.hidden=!canRecheck(task);
    };
    const read=async()=>{
      clearTimeout(timer);if(reading||!open()||document.hidden)return;
      if(!sameIdentity()){close();return}
      reading=true;controller=new AbortController();panel.querySelector('[data-read]').disabled=true;recheck.disabled=true;
      try{
        const result=await api(`tasks/${enc(id)}`,{signal:controller.signal,timeoutMs:6000});
        if(!open()||controller.signal.aborted)return;
        if(!sameIdentity()){close();return}
        if(result?.id!==id)throw new Error(t('任务响应不匹配，请重新读取。'));
        task=result;ctx.taskUpdated?.(task);paint();error.textContent='';error.hidden=true;
      }catch(e){
        if(!open()||controller.signal.aborted)return;
        if(!sameIdentity()){close();return}
        if(isIdentityError(e)){close();return fail(e)}
        error.textContent=message(e);error.hidden=false;
      }finally{
        reading=false;
        if(open()&&sameIdentity()){panel.querySelector('[data-read]').disabled=false;recheck.disabled=false;if(active(task)&&!document.hidden)timer=setTimeout(read,3000)}else dispose();
      }
    };
    content.addEventListener('click',event=>{
      const button=event.target.closest('[data-encryption-task]');
      if(!button||!content.contains(button))return;
      const device=S.devices.find(value=>value.id===button.dataset.encryptionDevice);
      if(!device)return;
      close();ctx.openDevice?.(device.id,'set');run(()=>OPEN.encrypt());
    });
    panel.querySelector('[data-close]').onclick=close;s.querySelector('.bk').onclick=close;
    panel.querySelector('[data-read]').onclick=read;
    recheck.onclick=()=>{
      if(!open())return;
      if(!sameIdentity()){close();return}
      const current=S.tasks.find(value=>value.id===id);
      if(reading||!canRecheck(task)||!canRecheck(current)||current.state!==task.state||current.backupId!==task.backupId)return;
      const backupId=current.backupId;close();A.restore(backupId);
    };
    stop.onclick=()=>{close();ctx.taskCancel?.(id)};
    paint();await read();
  };

  let storageTest=null;
  A.storagespeed=()=>{
    const device=cur(),settings=cfg();if(!device||!settings?.storage)return;
    const owner=S.user?.id,id=device.id,generation=S.identityGeneration;
    const storageKey=value=>JSON.stringify([value?.nativePath,value?.rootId,value?.relativePath]);
    const selected=storageKey(settings.storage),label=settings.storage.displayLabel||storagePathLabel(settings.storage,S.user);
    const s=sheet(`<header class="sheet-head"><h3>${T('备份目录测速')}</h3><p class="speed-directory">${ic('folder',16)}<span>${esc(label)}</span></p></header><div class="sheet-body"><div data-speed-result role="status" aria-live="polite"><p class="speed-empty">${T('正在读取上次测速…')}</p></div><p class="speed-state" data-speed-state role="status"></p><p class="er" role="alert" hidden></p><details class="speed-details"><summary>${T('测试说明')}</summary><p>${T('写入并读取 32 MB 测试文件，校验后清理。不会改动已有备份。')}</p><p>${T('写入包含落盘等待；读取可能命中系统缓存。')}</p><p>${T('手机在线时，还会从手机读一段照片或视频存进备份目录再删除，得到手机经 USB 或 Wi-Fi 到备份目录的速度。只读手机，不写入手机。')}</p></details></div><footer class="sheet-footer"><button class="bt g" data-speed-close>${T('关闭')}</button><button class="bt g" data-speed-cancel hidden>${T('取消测速')}</button><button class="bt" data-speed-start>${T('开始测速')}</button></footer>`,'speed-sheet');
    const panel=s.querySelector('.shp'),result=s.querySelector('[data-speed-result]'),error=s.querySelector('.er'),start=s.querySelector('[data-speed-start]'),cancel=s.querySelector('[data-speed-cancel]'),status=s.querySelector('[data-speed-state]');
    panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-label',t('备份目录测速'));
    let controller=null,closed=false,running=false,loading=true,historyKnown=false,last=null,sequence=0,remote=false,timer=0,startedAt=0,tickTimer=0,cancelled=false;
    let reader=new AbortController();
    const valid=()=>!closed&&s.isConnected&&!s.classList.contains('off')&&S.user?.id===owner&&S.identityGeneration===generation&&cur()?.id===id;
    const sameDirectory=()=>storageKey(cfg()?.storage)===selected;
    const linkNotes={offline:'手机不在线，这次没有测手机到备份目录的速度。',busy:'手机正在备份或被其他操作占用，这次没有测手机到备份目录的速度。',unsupported:'当前安装缺少读取手机媒体的组件，无法测手机到备份目录的速度。',no_media:'手机里没有足够大的照片或视频，无法测手机到备份目录的速度。',failed:'读取手机没有在限定时间内完成，这次没有得到手机到备份目录的速度。'};
    const paint=()=>{
      const speed=value=>`${(value/1e6).toLocaleString(getLocale(),{maximumFractionDigits:2})} MB/s`;
      const link=last?.device,note=link&&link.status!=='measured'?linkNotes[link.reason]||linkNotes.failed:'';
      const phone=link?.status==='measured'?`<div class="speed-link"><small>${esc(t('手机到备份目录（{0}）',link.transport==='network'?'Wi-Fi':'USB'))}</small><strong>${esc(speed(link.bytes_per_second))}</strong></div>`:note?`<p class="speed-note">${T(note)}</p>`:'';
      result.innerHTML=last?`<p class="speed-time">${T('上次成功测速')}<time>${esc(date(last.completed_at))}</time></p>${phone}<div class="speed-metrics"><div><small>${T('写入速度')}</small><strong>${esc(speed(last.write.bytes_per_second))}</strong></div><div><small>${T('读取速度')}</small><strong>${esc(speed(last.read.bytes_per_second))}</strong></div></div><p class="speed-verified">${ic('ok',15)}${T('数据校验已通过，测试文件已清理。')}</p>`:`<p class="speed-empty">${T(historyKnown?'这个目录还没有测速记录。':'上次测速记录暂时无法读取。')}</p>`;
    };
    const controls=()=>{
      // 备份、检查等任务不挡测速；只有另一个测速还没结束时才等。
      const busy=remote||!!storageTest&&!running;
      start.disabled=loading||running||busy||!sameDirectory();
      cancel.hidden=!running;
      const text=t(running?'正在测速…':busy?'等待任务结束':last?'重新测速':'开始测速');if(start.textContent!==text)start.textContent=text;
      const state=!sameDirectory()?t('保存位置已变化，请关闭后重新打开测速。'):running?`${t('正在测速。磁盘休眠时首次读写要等唤醒，最长约两分钟；手机在线时最多再加 20 秒。')} ${t('已用 {0} 秒',Math.max(0,Math.floor((Date.now()-startedAt)/1000)))}`:busy?t('上一次测速还没结束。'):S.tasks.some(active)?t('有任务正在运行，测速结果可能偏低。'):'';
      if(status.textContent!==state)status.textContent=state;
      status.hidden=!state;
      // 已用秒数每秒刷新，不进读屏播报；状态切换本身仍播报。
      status.setAttribute('aria-live',running?'off':'polite');
    };
    const tickElapsed=()=>{if(!running||!valid())return;controls();tickTimer=setTimeout(tickElapsed,1000)};
    const close=()=>{if(closed)return;closed=true;sequence++;clearTimeout(timer);clearTimeout(tickTimer);reader.abort();controller?.abort();observer.disconnect();document.removeEventListener('keydown',key);shut(s)};
    // 页面不再等待后（关掉窗口、连接中断、刷新），服务端那次测速可能还在跑：等它结束再放开按钮，并显示它的结果。
    const follow=pending=>{
      const request=++sequence,before=last?.completed_at,until=Date.now()+140000;
      clearTimeout(timer);reader.abort();reader=new AbortController();remote=true;error.hidden=true;controls();
      const done=shown=>{remote=false;if(shown)error.hidden=true;else if(pending){error.textContent=message(pending);error.hidden=false}controls()};
      const tick=async()=>{
        if(!valid()||request!==sequence)return;
        try{
          const value=await api(`devices/${enc(id)}/storage-benchmark`,{signal:reader.signal});
          if(!valid()||request!==sequence)return;
          if(value.running&&Date.now()<until){timer=setTimeout(tick,2000);return}
          if(sameDirectory()){loading=false;historyKnown=true;last=value.last_result;paint()}
          done(!!last&&last.completed_at!==before);
        }catch(e){
          if(!valid()||request!==sequence)return;
          if(isIdentityError(e)){close();return fail(e)}
          pending||=e;done(false);
        }
      };
      return tick();
    };
    const observer=new MutationObserver(()=>{if(!valid())close();else controls()});observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
    const key=event=>{if(event.key==='Escape'&&valid()){event.preventDefault();close()}};document.addEventListener('keydown',key);
    s.querySelector('.bk').onclick=close;s.querySelector('[data-speed-close]').onclick=close;
    cancel.onclick=()=>{if(!valid()||!running)return;cancelled=true;controller?.abort()};
    start.onclick=async()=>{
      if(!valid()||storageTest)return;
      controls();if(start.disabled)return;
      sequence++;reader.abort();controller=new AbortController();storageTest=controller;running=true;cancelled=false;startedAt=Date.now();error.hidden=true;controls();
      clearTimeout(tickTimer);tickTimer=setTimeout(tickElapsed,1000);
      try{
        const value=await mutate(`devices/${enc(id)}/storage-benchmark`,{},'POST',{signal:controller.signal,timeoutMs:135000});
        if(!valid()||!sameDirectory())return;
        last=value;paint();
        if(!value.result_saved){error.textContent=t('测速已完成，但未能确认记录已保存。关闭后可能仍显示上次结果。');error.hidden=false}
      }catch(e){
        if(!valid())return;if(isIdentityError(e)){close();return fail(e)}
        if(e?.code==='storage_benchmark_busy'){follow();return}
        if(['network_error','aborted'].includes(e?.code)){
          if(cancelled&&e.code==='aborted'){follow();error.textContent=t('已取消这次测速。');error.hidden=false}
          else follow(e);
          return;
        }
        paint();error.textContent=message(e);error.hidden=false;
        if(e.details?.cleanup?.status==='failed')error.textContent+=' '+t('测试文件未能清理：{0}',e.details.cleanup.file||'');
      }finally{if(storageTest===controller)storageTest=null;running=false;clearTimeout(tickTimer);if(valid())controls()}
    };
    controls();
    const request=++sequence;
    api(`devices/${enc(id)}/storage-benchmark`,{signal:reader.signal}).then(value=>{
      if(!valid()||!sameDirectory()||request!==sequence)return;
      loading=false;historyKnown=true;last=value.last_result;paint();controls();
      if(value.running)follow();
    }).catch(e=>{
      if(!valid()||reader.signal.aborted||request!==sequence)return;
      if(isIdentityError(e)){close();return fail(e)}
      loading=false;result.textContent=t('上次测速记录暂时无法读取。');error.textContent=message(e);error.hidden=false;controls();
    });
  };

  // 保存位置
  const fs6=(name,px)=>`<img src="/static/images/${name}.svg" width="${px}" height="${px}" alt="" aria-hidden="true" draggable="false">`;
  const sentences=text=>T(text).split(/(?<=[。.!?！？])(\s*)(?=\S)/).map((part,i)=>i%2?part:`<span>${part}</span>`).join('');
  function picker(o){
    const F={roots:null,rootsErr:'',rootId:null,path:'',listing:null,items:[],crumbs:[],seq:0,err:'',busy:false,saving:false,closed:false,collapsed:new Set(),views:new Map(),viewKey:null,viewReady:false};
    const s=sheet('','fk'),panel=s.querySelector('.shp');
    panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-labelledby','fk-title');panel.tabIndex=-1;
    const name=r=>r.displayLabel||r.label;
    const pool=r=>r?.volume?.name||'';
    const root=()=>F.roots?.find(r=>r.id===F.rootId)||null;
    const selection=()=>{
      const r=root();
      if(!r)return null;
      const path=F.path;
      return {rootId:r.id,relativePath:path,label:`${r.label} / ${path}`,...(r.displayLabel?{displayLabel:[pool(r),r.displayLabel,path].filter(Boolean).join(' / ')}:{})};
    };
    const usable=()=>{const v=selection();return !!v&&!!F.listing&&(!!o.readOnly||!!F.roots.find(r=>r.id===v.rootId)?.writable)&&!F.busy&&!F.saving};
    const onKey=e=>{
      if(e.key==='Escape'&&!F.saving&&[...SC.querySelectorAll(':scope>.shw')].at(-1)===s){e.preventDefault();return close()}
      if(e.isComposing||!panel.contains(e.target))return;
      const group=e.target.closest('.fkg');
      if(group&&(e.key==='ArrowRight'||e.key==='ArrowLeft')){e.preventDefault();return toggleGroup(group,e.key==='ArrowRight')}
      const line=e.target.closest('.fkr');
      if(line&&(e.key==='Enter'||e.key==='ArrowRight')){e.preventDefault();return enter(line.dataset.i)}
      if(e.key==='Enter'&&e.target.matches('.fkn input')){e.preventDefault();create()}
    };
    const close=()=>{if(F.closed)return;F.closed=true;F.seq++;document.removeEventListener('keydown',onKey);shut(s)};
    const sync=()=>{
      const v=selection(),label=v?storagePathLabel(v,S.user):'';
      const chosen=panel.querySelector('.fko');if(chosen){chosen.textContent=t('已选择：{0}',label||t('尚未选择'));chosen.title=label}
      const error=panel.querySelector('.er');if(error){error.textContent=F.err;error.hidden=!F.err}
      panel.querySelector('.fkl')?.setAttribute('aria-busy',String(F.busy));
      const ok=panel.querySelector('[data-ok]');if(ok){ok.disabled=!usable();ok.textContent=t(F.saving?o.busy||'正在保存…':o.ok||'使用此文件夹')}
    };
    const volumeId=x=>x.volume?.id||'';
    // 同一个存储卷的共享文件夹排在一起；没有卷信息的排最后。
    const byVolume=items=>[...items].sort((a,b)=>!a.volume-!b.volume||volumeId(a).localeCompare(volumeId(b)));
    const groupKey=x=>JSON.stringify(x.volume?['volume',volumeId(x)]:['other']);
    const driveIcon=()=>`<span class="fkg-drive"><svg viewBox="0 0 32 36" width="24" height="24" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="2" width="24" height="31" rx="3" fill="currentColor" fill-opacity=".07"/><circle cx="16" cy="14" r="7"/><circle cx="16" cy="14" r="1.5"/><path d="m22 22-5-6 6 3M11 29h10"/></svg></span>`;
    const volumeHead=(v,i,expanded)=>{
      const disks=v?.disks?.join('、')||'',label=[v?.name,disks].filter(Boolean).join(' / ')||t('其他位置');
      const room=Number.isFinite(v?.totalBytes)&&v.totalBytes>0&&Number.isFinite(v.freeBytes)&&v.freeBytes>=0?t('可用 {0}，共 {1}',bytes(v.freeBytes),bytes(v.totalBytes)):'';
      const kind={ssd:'SSD',hdd:'HDD',mixed:'SSD+HDD'}[v?.mediaType]||'';
      return `<button type="button" class="fkg" data-group="${i}" id="fk-head-${i}" aria-expanded="${expanded}" aria-controls="fk-group-${i}" title="${esc([label,kind,room].filter(Boolean).join(' / '))}">${driveIcon()}<span class="fkg-info"><b title="${esc(label)}">${esc(label)}</b>${kind?`<span class="fkg-kind">${kind}</span>`:''}${room?`<em title="${esc(room)}">${esc(room)}</em>`:''}</span><i aria-hidden="true">${ic('chev',16)}</i></button>`;
    };
    const toggleGroup=(button,expanded=button.getAttribute('aria-expanded')!=='true')=>{
      const item=F.items[button.dataset.group];if(F.rootId||!item||F.closed)return;
      const key=groupKey(item),children=panel.querySelector(`[id="${button.getAttribute('aria-controls')}"]`);if(!children)return;
      const list=panel.querySelector('.fkl'),scroll=list.scrollTop;
      if(expanded)F.collapsed.delete(key);else F.collapsed.add(key);
      button.setAttribute('aria-expanded',String(expanded));children.hidden=!expanded;
      list.scrollTop=scroll;
    };
    const paint=()=>{
      if(F.closed)return;
      const r=root(),inside=!!r,active=document.activeElement,keep=panel.contains(active),onRow=keep&&active.classList.contains('fkr');
      const oldList=panel.querySelector('.fkl');
      if(F.viewReady&&oldList){
        const focus=onRow?`[data-i="${active.dataset.i}"]`:keep&&active.classList.contains('fkg')?`[data-group="${active.dataset.group}"]`:F.views.get(F.viewKey)?.focus;
        F.views.set(F.viewKey,{scroll:oldList.scrollTop,focus});
      }
      F.viewKey=JSON.stringify([F.rootId,F.path]);F.viewReady=!F.busy&&!!F.roots&&(!inside||!!F.listing);
      F.items=inside?F.listing?.items||[]:F.roots||[];
      F.crumbs=inside?[{name:name(r),path:''},...F.path.split('/').filter(Boolean).map((n,i,a)=>({name:n,path:a.slice(0,i+1).join('/')}))]:[];
      const grouped=!inside&&F.items.some(x=>x.volume);
      const itemRows=()=>{
        const groups=[];
        const rows=F.items.map((x,i)=>{
          const label=inside?x.name:name(x),row=`<button type="button" class="fkr" data-i="${i}" role="listitem" title="${esc(label)}">${fs6('ic_folder',24)}<span>${esc(label)}${inside||x.writeAccessVerified===false?'':`<small>${T(x.writable?'可写入':'只读')}</small>`}</span><i aria-hidden="true">${ic('chev',16)}</i></button>`;
          if(grouped){
            if(!i||groupKey(x)!==groupKey(F.items[i-1]))groups.push({item:x,i,rows:[]});
            groups.at(-1).rows.push(row);
          }
          return row;
        });
        return grouped?groups.map(({item,i,rows})=>{
          const expanded=!F.collapsed.has(groupKey(item));
          return `<div class="fkg-section" role="listitem">${volumeHead(item.volume,i,expanded)}<div class="fkg-children" id="fk-group-${i}" role="list" aria-labelledby="fk-head-${i}"${expanded?'':' hidden'}>${rows.join('')}</div></div>`;
        }).join(''):rows.join('');
      };
      const rows=F.busy||!F.roots&&!F.rootsErr?`<div class="ld"><span class="sp"></span></div>`
        :!F.roots?`<p role="alert">${esc(F.rootsErr)}<button type="button" data-retry>${T('重试')}</button></p>`
        :inside&&!F.listing?`<p><button type="button" data-retry>${T('重试')}</button></p>`
        :!F.items.length?`<p>${T(inside?'当前文件夹为空':'没有可用的 QTS 共享目录，请先在 QTS 中检查共享设置。')}</p>`
        :itemRows();
      const start=inside?pool(r)||t('共享文件夹'):t(F.roots?.some(pool)?'存储池':'共享文件夹');
      const crumbs=`<button type="button" data-home${inside?'':' disabled'}>${esc(start)}</button>`+F.crumbs.map((x,i)=>`${ic('chev',14)}<button type="button" data-crumb="${i}"${i===F.crumbs.length-1?' disabled aria-current="location"':''}>${esc(x.name)}</button>`).join('');
      const where=inside?[pool(r),name(r),F.path].filter(Boolean).join(' / '):start;
      const create=!o.readOnly&&r?.writable&&F.listing?`<div><input maxlength="120" placeholder="${T('新文件夹名称')}" aria-label="${T('新文件夹名称')}" autocomplete="off" enterkeyhint="done"><button type="button" data-clear aria-label="${T('清空')}" hidden>${ic('x',16)}</button></div><button type="button" data-new>${T('新建')}</button>`:'';
      panel.innerHTML=`<header><h2 id="fk-title">${T(o.title)}</h2><p>${sentences('点文件夹进入下一级。当前打开的文件夹就是要使用的位置。')}</p></header>`
        +`<div class="fkt"><button type="button" class="fku" data-up title="${T('上一级')}" aria-label="${T('上一级')}"${inside?'':' disabled'}>${fs6('ic_ct_arrow_gotop',24)}</button><nav class="fkp" aria-label="${T('文件夹路径')}" title="${esc(where)}">${crumbs}</nav></div>`
        +`<div class="fkb"><div class="fkc">${T('名称')}</div><div class="fkl" role="list" aria-label="${T('文件夹')}">${rows}</div></div>`
        +`<div class="fkn">${create}</div><p class="fko"></p>`
        +`<div class="fkf"><p>${sentences(o.note)}</p><p class="er" role="alert" hidden></p></div>`
        +`<footer class="fkx"><button type="button" class="bt g" data-no>${T('取消')}</button><button type="button" class="bt" data-ok></button></footer>`;
      sync();
      const path=panel.querySelector('.fkp');path.scrollLeft=path.scrollWidth;
      const view=F.views.get(F.viewKey);
      panel.querySelector('.fkl').scrollTop=F.viewReady?view?.scroll||0:0;
      if(keep){
        const target='no' in active.dataset?panel.querySelector('[data-no]'):F.viewReady&&view?.focus?panel.querySelector(view.focus):null;
        (target&&!target.closest('[hidden]')?target:panel).focus({preventScroll:true});
      }
    };
    async function loadRoots(){
      if(F.closed)return;
      const seq=++F.seq;F.rootsErr='';paint();
      try{
        const value=await api('authorized-roots');if(seq!==F.seq||F.closed||!s.isConnected)return;
        F.roots=byVolume(value.items||[]);
      }catch(error){
        if(seq!==F.seq||F.closed||!s.isConnected)return;
        if(isIdentityError(error))return fail(error);F.rootsErr=message(error);
      }
      if(F.closed||!s.isConnected)return;
      const at=F.roots&&locate();
      if(at)return browse(at.rootId,at.path);
      paint();
    }
    // 当前已保存的位置落在哪个共享文件夹下；不在任何一个里面时从共享文件夹列表开始。
    function locate(){
      const trim=p=>p.replace(/\/+$/,''),at=trim(o.current||'');
      const r=at&&F.roots.filter(r=>at===trim(r.id)||at.startsWith(trim(r.id)+'/')).sort((a,b)=>b.id.length-a.id.length)[0];
      return r?{rootId:r.id,path:at.slice(trim(r.id).length+1)}:null;
    }
    async function browse(rootId,path){
      if(F.closed||F.saving)return;
      const seq=++F.seq;F.busy=true;F.err='';F.rootId=rootId;F.path=path;F.listing=null;paint();
      try{
        const read=()=>api(`browse?rootId=${enc(rootId)}&path=${enc(path)}`);
        let listing;
        try{listing=await read()}
        catch(error){
          if(seq!==F.seq||F.closed||!s.isConnected)return;
          const current=locate();
          if(error.code!=='directory_not_found'||!o.prepare||current?.rootId!==rootId||current.path!==path)throw error;
          await o.prepare();
          if(seq!==F.seq||F.closed||!s.isConnected)return;
          listing=await read();
        }
        if(seq!==F.seq||F.closed||!s.isConnected)return;
        F.rootId=rootId;F.path=listing.path;F.listing=listing;
      }catch(error){
        if(seq!==F.seq||F.closed||!s.isConnected)return;
        if(isIdentityError(error))return fail(error);
        F.err=message(error);
      }
      F.busy=false;paint();
    }
    const enter=i=>{const x=F.items[i];if(x&&(F.rootId||!F.collapsed.has(groupKey(x))))browse(F.rootId||x.id,F.rootId?x.path:'')};
    const home=()=>{if(F.closed||F.saving)return;F.seq++;F.busy=false;F.err='';F.path='';F.rootId=F.listing=null;paint()};
    function up(){
      if(F.path)return browse(F.rootId,F.path.slice(0,Math.max(0,F.path.lastIndexOf('/'))));
      home();
    }
    async function create(){
      const input=panel.querySelector('.fkn input');if(!input||F.busy||F.saving||F.closed)return;
      const folder=input.value.trim();
      if(!folder){F.err=t('请输入文件夹名称。');sync();return input.focus()}
      const seq=++F.seq,rootId=F.rootId,path=F.path;
      F.busy=true;F.err='';sync();
      try{await mutate('folders',{rootId,path,name:folder})}
      catch(error){
        if(seq!==F.seq||F.closed||!s.isConnected)return;
        F.busy=false;if(isIdentityError(error))return fail(error);F.err=message(error);return sync();
      }
      if(seq!==F.seq||F.closed||!s.isConnected)return;
      done(t('已创建'));await browse(rootId,path);
    }
    async function save(){
      if(F.closed)return;
      const folder=selection();
      if(!folder||!usable()){F.err=t('请选择可使用的授权文件夹。');return sync()}
      F.saving=true;F.err='';sync();
      let text;
      try{text=await o.save(folder)}
      catch(error){if(F.closed||!s.isConnected)return;F.saving=false;if(isIdentityError(error))return fail(error);F.err=message(error);return sync()}
      if(F.closed||!s.isConnected)return;
      close();if(text===false)return;draw();done(text||t('已保存'));
    }
    panel.addEventListener('click',e=>{
      const b=e.target.closest('button');if(!b||b.disabled||!panel.contains(b))return;
      const k=b.dataset;
      if('group' in k)return toggleGroup(b);
      if(b.classList.contains('fkr'))return enter(k.i);
      if('crumb' in k)return browse(F.rootId,F.crumbs[k.crumb].path);
      if('home' in k)return home();
      if('up' in k)return up();
      if('retry' in k)return F.rootId?browse(F.rootId,F.path):loadRoots();
      if('new' in k)return create();
      if('clear' in k){const input=panel.querySelector('.fkn input');input.value='';b.hidden=true;return input.focus()}
      if('no' in k)return close();
      if('ok' in k)return save();
    });
    panel.addEventListener('input',e=>{if(e.target.matches('.fkn input'))panel.querySelector('[data-clear]').hidden=!e.target.value});
    document.addEventListener('keydown',onKey);
    s.querySelector('.bk').onclick=()=>{if(!F.saving)close()};
    panel.focus({preventScroll:true});
    loadRoots();
  }
  A.store=()=>{
    const d=cur(),c=cfg(),owner=S.user?.id;
    if(!d||!c||locked())return;
    picker({title:'选择下次备份的保存位置',current:c.storage?.nativePath,note:d.archiveOnly?'以后的备份会存到所选文件夹下以设备名和尾号命名的文件夹里。已有备份保留在原位置，不自动迁移。':'这台设备的备份会存到所选文件夹下以设备名和尾号命名的文件夹里。原目录仍有访问权限时，旧备份可继续查看和还原。',
      prepare:async()=>{
        if(cur()?.id!==d.id||S.user?.id!==owner)throw new Error(t('保存位置已变化，请重新打开。'));
        return mutate(`devices/${enc(d.id)}/prepare-storage`,{expectedPath:c.storage.nativePath});
      },
      save:async folder=>{await mutate(`devices/${enc(d.id)}/settings`,{storage:folder},'PUT');await loadSettings()}});
  };
  const transferSteps=[['preparing','准备'],['copying','迁移'],['verifying','核对'],['committing','切换']];
  const transferNotes={preparing:'正在检查原备份和新位置…',copying:'正在迁移。同一存储空间很快，跨存储空间要完整复制。',verifying:'正在核对新位置的文件…',committing:'正在切换到新位置，这一步不能取消。'};
  const transferFailures={transfer_destination_exists:'新位置已经有同名文件夹，请换一个位置。',transfer_no_space:'新位置的可用空间不够，备份仍在原位置。',transfer_destination_not_writable:'新位置无法写入，请检查这个共享文件夹的权限。',transfer_source_changed:'迁移期间原备份发生了变化，已停止。备份仍在原位置，可以重新迁移。',transfer_device_busy:'这台设备正在执行其他任务，请等任务结束后再迁移。',transfer_destination_unsafe:'新位置和现有备份文件重叠，请换一个位置。',transfer_source_uncertain:'原备份的状态无法确认，没有迁移。',transfer_commit_uncertain:'切换到新位置时没有得到确认。请先到“日志与诊断”查看记录，再决定是否重试。',operation_timeout:'迁移超时，没有完成。',operation_interrupted:'迁移被中断，没有完成。'};
  function transferSheet(id,first){
    const owner=S.user?.id,generation=S.identityGeneration,operation=first.operation?.operation_id||'';
    const s=sheet(`<header class="sheet-head"><h3>${T('迁移备份文件')}</h3><p class="speed-directory" data-move-target hidden>${ic('folder',16)}<span></span></p></header><div class="sheet-body"><ol class="move-steps">${transferSteps.map(([key,label])=>`<li data-phase="${key}"><i aria-hidden="true"></i><span>${T(label)}</span></li>`).join('')}</ol><p class="speed-state" data-move-state role="status" aria-live="polite"></p><p class="er" role="alert" hidden></p></div><footer class="sheet-footer"><button class="bt g" data-move-cancel>${T('取消迁移')}</button><button class="bt" data-move-close>${T('关闭')}</button></footer>`,'speed-sheet move-sheet');
    const panel=s.querySelector('.shp'),state=s.querySelector('[data-move-state]'),error=s.querySelector('.er'),cancel=s.querySelector('[data-move-cancel]'),target=s.querySelector('[data-move-target]');
    panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-label',t('迁移备份文件'));
    let closed=false,timer=0,status=first,finished=false,result=null,cancelling=false,asked=first.cancelRequested;
    const valid=()=>!closed&&s.isConnected&&S.user?.id===owner&&S.identityGeneration===generation;
    const close=()=>{if(closed)return;closed=true;clearTimeout(timer);document.removeEventListener('keydown',key);shut(s)};
    const key=event=>{if(event.key==='Escape'&&valid()&&[...SC.querySelectorAll(':scope>.shw')].at(-1)===s){event.preventDefault();close()}};
    document.addEventListener('keydown',key);
    s.querySelector('.bk').onclick=close;s.querySelector('[data-move-close]').onclick=close;
    const paint=()=>{
      const succeeded=result?.state==='succeeded',at=succeeded?transferSteps.length:transferSteps.findIndex(([phase])=>phase===status.phase);
      s.querySelectorAll('.move-steps li').forEach((item,i)=>{item.classList.toggle('done',at>i);item.classList.toggle('now',!finished&&at===i)});
      target.hidden=!status.destination;target.querySelector('span').textContent=status.destination;
      let text;
      if(!finished)text=asked&&status.phase!=='committing'?t('正在取消迁移…'):t(transferNotes[status.phase]||transferNotes.preparing)+(status.phase==='committing'?'':' '+t('可以关闭这个窗口，迁移会在后台继续。'));
      else if(succeeded)text=t('迁移完成，这台设备已改用新位置。原位置的文件没有删除，确认新位置可用后可以自行清理。');
      else if(!result)text=t('没有读到这次迁移的结果，请到“日志与诊断”查看。');
      else if(asked&&result.error_code==='operation_interrupted')text=t('已取消迁移，备份仍在原位置。新位置可能留有未完成的文件夹，可以自行删除。');
      else text=t(transferFailures[result.error_code]||'迁移没有完成。详情见“日志与诊断”。');
      state.textContent=text;state.classList.toggle('bad',finished&&!succeeded);
      cancel.hidden=finished||status.phase==='committing';cancel.disabled=cancelling||asked;
    };
    const finish=async value=>{
      finished=true;result=value.operation&&(!operation||value.operation.operation_id===operation)?value.operation:null;paint();
      if(result?.state!=='succeeded')return;
      try{await loadSettings()}catch(e){if(isIdentityError(e)){close();return fail(e)}}
      if(valid())draw();
    };
    const poll=async()=>{
      if(!valid()||finished)return;
      try{
        const value=await api(`devices/${enc(id)}/transfer`);
        if(!valid())return;
        error.hidden=true;
        if(value.running){status=value;asked=asked||value.cancelRequested;paint()}
        else if(value.operation?.state!=='running')return finish(value);
      }catch(e){
        if(!valid())return;if(isIdentityError(e)){close();return fail(e)}
        error.textContent=t('暂时读不到迁移进度：{0}',message(e));error.hidden=false;
      }
      timer=setTimeout(poll,2000);
    };
    cancel.onclick=()=>alertx(t('取消迁移？'),t('备份会留在原位置。新位置已有的内容不会自动删除。'),[[t('继续迁移')],[t('取消迁移'),async()=>{
      if(!valid()||finished||cancelling)return;
      cancelling=true;paint();
      try{const value=await mutate(`devices/${enc(id)}/transfer-cancel`,{});if(!valid())return;asked=true;if(value.running)status=value;error.hidden=true}
      catch(e){if(!valid())return;if(isIdentityError(e)){close();return fail(e)}error.textContent=message(e);error.hidden=false}
      finally{cancelling=false;if(valid())paint()}
    },'dn']]);
    paint();poll();
  }
  let transferOpening=false;
  A.transfer=async()=>{
    const d=cur(),c=cfg();
    if(!d||!c?.storage||transferOpening)return;
    let status;
    transferOpening=true;
    try{status=await api(`devices/${enc(d.id)}/transfer`)}catch(e){return fail(e)}finally{transferOpening=false}
    if(cur()?.id!==d.id)return;
    if(status.running)return transferSheet(d.id,status);
    if(locked())return;
    picker({title:'选择迁移到哪里',ok:'迁移到这里',busy:'正在开始…',current:(c.storage.nativePath||'').replace(/\/+$/,'').replace(/\/[^/]+$/,''),note:'会在所选文件夹下新建以设备名和尾号命名的文件夹。同一存储空间用硬链接，不复制、不多占空间；跨存储空间完整复制。原位置保留。',
      save:async folder=>{
        const started=await mutate(`devices/${enc(d.id)}/transfer`,{storage:folder});
        setTimeout(()=>transferSheet(d.id,{running:true,phase:'preparing',destination:'',cancelRequested:false,operation:started}),0);
        return false;
      }});
  };
  function importSheet(found){
    const owner=S.user?.id,generation=S.identityGeneration;
    const card=(c,i)=>{
      const model=c.deviceType?shortDeviceModel({productType:c.deviceType}):'',os=c.productVersion?`${deviceOSName(c.deviceType,c.productVersion)} ${c.productVersion}`:'';
      const facts=[c.pointCount?t('{0} 份备份',c.pointCount):t('没有已完成的备份'),c.latestAt?t('最近一次 {0}',date(c.latestAt)):'',c.encrypted?t('已加密'):'',t(c.hasSettings?'带设置副本':'没有设置副本')].filter(Boolean);
      const points=c.points.length?`<details class="imp-points"><summary>${T('查看备份记录')}</summary><ul>${c.points.map(point=>`<li><time>${esc(date(point.completedAt))}</time><span>${esc([point.bytes===null?'':bytes(point.bytes),point.manual?t('手动备份'):'',point.pinned?t('已固定'):''].filter(Boolean).join(' / '))}</span></li>`).join('')}</ul></details>`:'';
      const secret=c.encrypted&&c.layout==='history'?`<label class="imp-secret"><span>${T('这份备份已加密。可以现在填写备份密码，导入时会核对是否正确；也可以留空，以后需要时再填。')}</span><input type="password" maxlength="256" autocomplete="off" placeholder="${T('备份密码（选填）')}" aria-label="${T('备份密码（选填）')}"></label>`:'';
      const act=c.importable?`${secret}<p class="er" role="alert" hidden></p><button type="button" class="bt" data-import="${i}">${T('导入这台设备')}</button>`:`<p class="imp-why">${esc(c.reasonText||t('暂时不能导入。'))}</p>`;
      return `<section class="imp-card"><header><b>${esc(c.name||t('未知设备'))}</b><small>${esc([model,os].filter(Boolean).join(' / '))}</small></header><p class="imp-facts">${facts.map(fact=>`<span>${esc(fact)}</span>`).join('')}</p><p class="speed-directory">${ic('folder',16)}<span>${esc(c.path)}</span></p>${points}<div class="imp-act">${act}</div></section>`;
    };
    const s=sheet(`<header class="sheet-head"><h3>${T('从备份文件夹导入')}</h3><p class="speed-directory">${ic('folder',16)}<span>${esc(found.path)}</span></p></header><div class="sheet-body">${found.candidates.length?found.candidates.map(card).join(''):`<p class="speed-empty">${T('这个文件夹里没有找到可识别的备份。')}</p>`}</div><footer class="sheet-footer"><button class="bt g" data-import-again>${T('换一个文件夹')}</button><button class="bt" data-import-close>${T('关闭')}</button></footer>`,'speed-sheet imp-sheet');
    const panel=s.querySelector('.shp');
    panel.setAttribute('role','dialog');panel.setAttribute('aria-modal','true');panel.setAttribute('aria-label',t('从备份文件夹导入'));
    let closed=false,busy=false;
    const valid=()=>!closed&&s.isConnected&&S.user?.id===owner&&S.identityGeneration===generation;
    const close=()=>{if(closed||busy)return;closed=true;document.removeEventListener('keydown',key);shut(s)};
    const key=event=>{if(event.key==='Escape'&&valid()&&[...SC.querySelectorAll(':scope>.shw')].at(-1)===s){event.preventDefault();close()}};
    document.addEventListener('keydown',key);
    s.querySelector('.bk').onclick=close;s.querySelector('[data-import-close]').onclick=close;
    s.querySelector('[data-import-again]').onclick=()=>{if(busy)return;close();A.importdir()};
    panel.addEventListener('click',async event=>{
      const button=event.target.closest('[data-import]');
      if(!button||button.disabled||busy||!valid())return;
      const c=found.candidates[button.dataset.import],box=button.closest('.imp-card'),error=box.querySelector('.er'),password=box.querySelector('input')?.value||'';
      busy=true;button.disabled=true;button.textContent=t('正在导入…');error.hidden=true;
      try{
        await mutate('backup-import/apply',{path:c.path,udid:c.udid,password});
        busy=false;
        if(!valid())return;
        box.querySelector('.imp-act').innerHTML=`<p class="speed-verified">${ic('ok',15)}${T('已导入，可以在“我的设备”里查看。备份文件留在原位置。')}</p>`;
        done(t('已导入'));
        try{await loadOverview()}catch(e){if(isIdentityError(e)){close();return fail(e)}}
        if(valid())draw();
      }catch(e){
        busy=false;
        if(!valid())return;if(isIdentityError(e)){close();return fail(e)}
        error.textContent=message(e);error.hidden=false;button.disabled=false;button.textContent=t('导入这台设备');
      }
    });
  }
  A.importdir=()=>{
    picker({title:'选择要导入的备份文件夹',ok:'查看这个文件夹',busy:'正在读取…',readOnly:true,current:S.store?.saved_root||S.store?.active_root,note:'选设备自己的备份文件夹，或它的上一级文件夹。这里只读取里面的设备信息和备份记录，不会改动文件夹里的内容。',
      save:async folder=>{
        const found=await mutate('backup-import/inspect',{folder});
        setTimeout(()=>importSheet(found),0);
        return false;
      }});
  };
  A.sysdir=()=>{
    if(!S.storageOn)return;
    picker({title:'选择默认备份目录',current:S.store?.saved_root||S.store?.active_root,note:S.setup?'选一个文件夹，用来存放配置、配对资料和备份。选好后会自动启动。':'用于配置、配对资料和默认备份目录。更改后需要重启应用，不会迁移或删除旧数据。',
      save:async folder=>{
        const v=await storeReq(folder.rootId.replace(/\/$/,'')+(folder.relativePath?'/'+folder.relativePath:''));
        if(v.starting){storageStarting();return false}
        S.store=await storeReq().catch(()=>({...S.store,saved_root:v.data_root}));S.storeErr='';
        return t(v.restart_required?'存储位置已保存，重启应用后生效。':'存储位置已保存。');
      }});
  };
  // 登录默认关闭；在这里创建用户名和密码后，打开页面才需要登录。
  // 已开启时保存的密码只显示成圆点，输入新密码才会修改；关闭登录另开一页核对密码。
  // 每个输入框下面留一行小字：平时写填写要求，填错时换成原因，并把那一格标红。
  A.account=mode=>{
    if(!S.accountOn)return;
    const on=S.auth,off=on&&mode==='off',change=on&&!off,title=t(off?'关闭登录':on?'用户':'开启登录'),action=t(change?'保存':title);
    const field=(key,label,control,hide='')=>`<div class="fd"${hide}><label>${T(label)}<span class="schedule-number">${control}</span></label><small class="fh" id="account-${key}-tip" hidden></small></div>`;
    const secret=(key,label,auto,max,extra=' required',hide='')=>field(key,label,`<input type="password" name="${key}" autocomplete="${auto}" maxlength="${max}" spellcheck="false" autocapitalize="off" aria-describedby="account-${key}-tip"${extra}><button type="button" data-eye aria-label="${T('显示密码')}" aria-pressed="false">${ic('eye',18)}</button>`,hide);
    const fields=off?secret('password','当前密码','current-password',256):change?secret('password','密码','new-password',128,' placeholder="••••••••"')+secret('password_confirm','再次输入密码','new-password',128,'',' hidden'):field('username','用户名',`<input type="text" name="username" autocomplete="username" maxlength="32" spellcheck="false" autocapitalize="off" autocorrect="off" aria-describedby="account-username-tip" required><button type="button" data-clear aria-label="${T('清空')}">${ic('x',16)}</button>`)+secret('password','密码','new-password',128)+secret('password_confirm','再次输入密码','new-password',128);
    const lead=off?T('关闭后会删除用户名和密码，备份和设置不受影响。'):change?T('当前用户名：{0}',S.user?.name||''):T('开启后，打开这个页面要先输入用户名和密码。');
    const s=sheet(`<h3>${esc(title)}</h3><p>${lead}</p><form class="encform">${fields}<p class="er" role="alert" hidden></p><button class="bt" type="submit">${esc(action)}</button>${change?`<button class="bt g" type="button" data-off>${T('关闭登录')}</button>`:''}<button class="bt g" type="button" data-no>${T('取消')}</button></form>`);
    const form=s.querySelector('form'),inputs=[...form.querySelectorAll('input')],secrets=inputs.filter(x=>x.name!=='username'),tips=[...form.querySelectorAll('.fh')],error=form.querySelector('.er'),submit=form.querySelector('[type=submit]'),clear=form.querySelector('[data-clear]');
    const where={'api.account_username_invalid':'username','api.account_password_length':'password','api.account_password_wrong':'password','api.account_password_mismatch':'password_confirm'};
    const base=x=>x.name!=='password'||off?'':change&&x.value===''?t('密码已保存。要修改，直接输入新密码。'):t('至少 8 位');
    const tip=(x,reason='')=>{const line=tips[inputs.indexOf(x)],text=reason||base(x);line.textContent=text;line.hidden=!text;line.classList[reason?'add':'remove']('bad');x.setAttribute('aria-invalid',String(!!reason))};
    let busy=false;
    const close=()=>{if(busy)return;inputs.forEach(x=>x.value='');shut(s)};
    s.querySelector('.bk').onclick=close;form.querySelector('[data-no]').onclick=close;
    [...form.querySelectorAll('[data-eye]')].forEach((eye,i)=>eye.onclick=()=>{const show=secrets[i].type==='password';secrets[i].type=show?'text':'password';eye.innerHTML=ic(show?'eyeOff':'eye',18);eye.setAttribute('aria-pressed',String(show));eye.setAttribute('aria-label',t(show?'隐藏密码':'显示密码'))});
    // 没输入新密码时没有可保存的内容，保存按钮不可点，密码框下面那行小字写了原因。
    const sync=()=>{if(!change)return;const typed=secrets[0].value!=='';form.querySelectorAll('.fd')[1].hidden=!typed;if(!typed)secrets[1].value='';submit.disabled=!typed};
    // 一改输入，上一次的出错提示就收起来。
    const edited=()=>{error.hidden=true;inputs.forEach(x=>tip(x));sync()};
    inputs.forEach(x=>x.oninput=edited);edited();
    if(clear)clear.onclick=()=>{inputs[0].value='';inputs[0].focus();edited()};
    if(change)form.querySelector('[data-off]').onclick=()=>{if(busy)return;close();A.account('off')};
    form.onsubmit=async e=>{
      e.preventDefault();if(busy||submit.disabled)return;
      const values=Object.fromEntries(inputs.map(x=>[x.name,x.value]));
      // 核对很快，不换按钮文字也不锁输入框；过了一会儿还没结果，按钮上才出现转圈。
      busy=true;edited();submit.setAttribute('aria-busy','true');
      try{
        const v=await accountReq(off?'DELETE':change?'PUT':'POST',values);
        S.auth=v.enabled===true;if(S.auth&&S.user)S.user.name=S.user.displayName=v.username;
        busy=false;close();draw();done(t(change?v.changed===false?'密码和原来一样，没有修改':'密码已修改':S.auth?'已开启登录':'已关闭登录'));
      }catch(e){
        if(isIdentityError(e)){fail(e);return}
        const bad=inputs.find(x=>x.name===where[e.code]);
        if(bad){tip(bad,message(e));bad.focus();bad.select()}else{error.textContent=message(e);error.hidden=false}
      }
      finally{values.password=values.password_confirm='';busy=false;submit.setAttribute('aria-busy','false');sync()}
    };
  };

  // 查看手机
  let L=null,io=null,running=0,stop=new AbortController(),fileFolderDownload=null;
  const thumbs=new Map(),thumbJobs=new Map(),queue=[];
  const stamp=v=>v?date(v):'';
  // App icons have their own serial reader and volatile, identity-scoped cache.
  const appIcons=new Map(),appIconTTL=10*60*1000,appIconCapacity=64;
  let appIconScope='',appIconSession=null,appIconTask=null,appIconExpiry=null,appIconModule;
  const iconScope=()=>L&&S.user?.id!=null?JSON.stringify([S.user.id,L.dev]):'';
  const iconsCurrent=s=>s===appIconSession&&s.state===L&&s.owner===S.user?.id&&s.dev===cur()?.id&&L?.owner===s.owner&&L.identity===S.identityGeneration&&L.seg==='app'&&top()?.n==='live'&&s.page.isConnected&&!s.page.classList.contains('out');
  const iconsBusy=s=>document.hidden||S.busy||SC.classList.contains('lk')||cur()?.connected!==true||S.tasks.some(task=>task.deviceId===s.dev&&active(task));
  const iconWanted=(s,id)=>iconsCurrent(s)&&[...s.page.querySelectorAll('[data-app-icon]')].some(node=>node.dataset.appIcon===id);
  function stopAppIcons(){
    const s=appIconSession;appIconSession=null;
    if(s){
      s.job?.abort();s.observer.disconnect();clearInterval(s.timer);
      for(const node of s.page.querySelectorAll('[data-app-icon]')){
        const image=node.querySelector('img'),fallback=node.querySelector('.live-app-icon-fallback');
        if(image){image.onload=image.onerror=null;image.hidden=true;image.removeAttribute('src')}
        if(fallback)fallback.hidden=false;node.classList.remove('loaded');
      }
    }
  }
  function clearAppIcons(){
    stopAppIcons();clearTimeout(appIconExpiry);appIconExpiry=null;
    for(const entry of appIcons.values())URL.revokeObjectURL(entry.url);
    appIcons.clear();appIconScope='';
  }
  function dropAppIcon(id){
    const entry=appIcons.get(id);if(!entry)return;
    appIcons.delete(id);URL.revokeObjectURL(entry.url);
  }
  function expireAppIcons(){
    clearTimeout(appIconExpiry);appIconExpiry=null;
    for(const [id,entry] of appIcons)if(entry.until<=Date.now()){dropAppIcon(id);appIconSession?.tried.delete(id)}
    if(appIcons.size)appIconExpiry=setTimeout(()=>{expireAppIcons();if(appIconSession)paintAppIcons(appIconSession);syncAppIcons()},Math.max(1,Math.min(...[...appIcons.values()].map(entry=>entry.until))-Date.now()));
  }
  function paintAppIcons(s){
    if(!iconsCurrent(s))return;
    for(const node of s.page.querySelectorAll('[data-app-icon]')){
      const image=node.querySelector('img'),fallback=node.querySelector('.live-app-icon-fallback'),entry=appIcons.get(node.dataset.appIcon);
      if(!image||!fallback)continue;
      if(!entry){image.onload=image.onerror=null;image.hidden=true;image.removeAttribute('src');fallback.hidden=false;node.classList.remove('loaded');continue}
      if(image.getAttribute('src')===entry.url)continue;
      image.hidden=true;fallback.hidden=false;node.classList.remove('loaded');
      image.onload=()=>{if(iconsCurrent(s)&&appIcons.get(node.dataset.appIcon)===entry){image.hidden=false;fallback.hidden=true;node.classList.add('loaded')}};
      image.onerror=()=>{if(iconsCurrent(s)&&appIcons.get(node.dataset.appIcon)===entry){dropAppIcon(node.dataset.appIcon);paintAppIcons(s)}};
      image.src=entry.url;
    }
  }
  async function decodedAppIcon(blob,signal){
    const url=URL.createObjectURL(blob),image=new Image();
    try{
      await new Promise((resolve,reject)=>{
        const end=error=>{image.onload=image.onerror=null;signal.removeEventListener('abort',abort);error?reject(error):resolve()};
        const abort=()=>end(new DOMException('Aborted','AbortError'));
        image.onload=()=>end(image.naturalWidth&&image.naturalHeight?null:new Error('Invalid app icon PNG'));
        image.onerror=()=>end(new Error('Invalid app icon PNG'));
        signal.addEventListener('abort',abort,{once:true});
        if(signal.aborted)return abort();
        image.src=url;
      });
      if(signal.aborted)throw new DOMException('Aborted','AbortError');
      return url;
    }catch(error){URL.revokeObjectURL(url);throw error}
    finally{image.removeAttribute('src')}
  }
  function pumpAppIcons(s){
    if(appIconTask||!iconsCurrent(s)||iconsBusy(s)||s.retryAt>Date.now())return;
    const node=[...s.page.querySelectorAll('[data-app-icon]')].find(node=>!appIcons.has(node.dataset.appIcon)&&!s.tried.has(node.dataset.appIcon));
    if(!node)return;
    const id=node.dataset.appIcon,controller=new AbortController(),signal=controller.signal;
    s.tried.add(id);s.job=controller;
    const timer=setTimeout(()=>controller.abort(),10000);
    appIconTask=(async()=>{
      let url='';
      try{
        // Keep imports inside the phone region; other more.js blocks are independent.
        const media=await (appIconModule ||= import('./live-native-media.js?v=1.1.0-20261219-native-1'));
        if(signal.aborted||!iconWanted(s,id)||iconsBusy(s))return;
        const blob=await media.readLiveNativeAppIcon(media.liveNativeAppIconURL(s.dev,id),{signal});
        if(signal.aborted||!iconWanted(s,id)||iconsBusy(s))return;
        url=await decodedAppIcon(blob,signal);
        if(signal.aborted||!iconWanted(s,id)||iconsBusy(s))return;
        appIcons.set(id,{url,until:Date.now()+appIconTTL});url='';
        while(appIcons.size>appIconCapacity)dropAppIcon(appIcons.keys().next().value);
        expireAppIcons();paintAppIcons(s);
      }catch(error){
        if(signal.aborted||!iconsCurrent(s))return;
        if(isIdentityError(error)){clearAppIcons();return fail(error)}
        if(error?.status===409){s.tried.delete(id);s.retryAt=Date.now()+30000}
      }finally{
        if(url)URL.revokeObjectURL(url);
        if(signal.aborted||iconsBusy(s)||!iconWanted(s,id))s.tried.delete(id);
        clearTimeout(timer);if(s.job===controller)s.job=null;
      }
    })().finally(()=>{appIconTask=null;syncAppIcons()});
  }
  function syncAppIcons(){
    const s=appIconSession;if(!s)return;
    if(iconScope()!==appIconScope||s.dev!==cur()?.id){clearAppIcons();return}
    if(!iconsCurrent(s)){stopAppIcons();return}
    if(iconsBusy(s)){s.job?.abort();return}
    pumpAppIcons(s);
  }
  function wireAppIcons(page){
    const scope=iconScope();if(!scope||L?.owner!==S.user?.id)return;
    if(appIconScope!==scope){clearAppIcons();appIconScope=scope}
    expireAppIcons();
    let s=appIconSession;
    if(!s||s.state!==L){
      stopAppIcons();
      s={state:L,owner:S.user.id,dev:L.dev,page,tried:new Set(),retryAt:0,job:null};appIconSession=s;
      s.observer=new MutationObserver(syncAppIcons);s.observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
      s.timer=setInterval(syncAppIcons,250);
    }
    s.page=page;page.appIconScope=scope;page.appIconState=L;paintAppIcons(s);syncAppIcons();
  }
  document.addEventListener('visibilitychange',()=>{
    if(document.hidden)return stopAppIcons();
    const page=[...SC.querySelectorAll(':scope>.pg:not(.out)')].at(-1);
    if(page?.appIconScope===iconScope()&&page.appIconState===L&&L?.seg==='app'&&top()?.n==='live')wireAppIcons(page);
  });
  globalThis.window?.addEventListener?.('pagehide',clearAppIcons);
  function resetLive(id){
    fileFolderDownload?.clear();clearAppIcons();
    stop.abort();stop=new AbortController();queue.length=0;thumbJobs.clear();
    for(const url of thumbs.values())if(url!=='x')URL.revokeObjectURL(url);
    thumbs.clear();closeViewer();
    L={dev:id,owner:S.user?.id,identity:S.identityGeneration,seg:'ov',ov:null,lib:null,albums:[],album:'all',q:'',draft:'',apps:null,appQ:'',appDraft:'',busy:false,err:{},files:new Map(),reads:new Map()};
  }
  const liveCurrent=state=>!!state&&state===L&&state.dev===cur()?.id&&state.owner===S.user?.id&&state.identity===S.identityGeneration;
  const queryEncoder=new TextEncoder();
  function liveQuery(value){
    // Both native list endpoints cap q at 256 UTF-8 bytes, not 256 characters.
    let q='',length=0;
    for(const ch of String(value||'').replace(/[\u0000-\u001f\u007f-\u009f]/g,'')){
      length+=queryEncoder.encode(ch).length;if(length>256)break;q+=ch;
    }
    return q;
  }
  const liveChanged=error=>['live_changed','live_media_changed','revision_changed'].includes(error?.code);
  const liveMessage=error=>error?.code==='live_busy'?t('手机正忙，请稍后再试。'):message(error);
  // A request owns its selection and stack frame, not a DOM node replaced by draw().
  function beginLiveRead(key,selected=()=>true,onCancel=()=>{}){
    const state=L,frame=top(),seg=state.seg,tab=S.tab,lifetime=stop.signal,controller=new AbortController();
    state.reads.get(key)?.cancel();
    const current=()=>!controller.signal.aborted&&liveCurrent(state)&&top()===frame&&S.tab===tab&&state.seg===seg&&selected();
    const observer=new MutationObserver(()=>{if(!current())cancel()});
    const release=()=>{observer.disconnect();lifetime.removeEventListener('abort',cancel);if(state.reads.get(key)===request)state.reads.delete(key)};
    const cancel=()=>{if(controller.signal.aborted)return;controller.abort();if(state.reads.get(key)===request)onCancel();release()};
    const request={signal:controller.signal,current,cancel,finish:release};
    state.reads.set(key,request);lifetime.addEventListener('abort',cancel,{once:true});
    observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
    return request;
  }
  globalThis.window?.addEventListener?.('pagehide',()=>{for(const request of L?.reads.values()||[])request.cancel()});
  // Only the web read is cancelled. The backend scan continues and can be rejoined.
  async function readLiveList(route,request){
    const [path,search='']=route.split('?'),query=new URLSearchParams(search);let retries=0;
    while(request.current()){
      try{
        const value=await api(`${path}?${query}`,{signal:request.signal});
        if(!request.current())throw new DOMException('Aborted','AbortError');
        if(value.state!=='loading')return value;
        query.set('prepare',value.prepare);
      }catch(error){
        if(!request.current()||[401,403,409].includes(error?.status)||!['network_error','aborted'].includes(error?.code)||retries++>=3)throw error;
      }
      // A refresh starts at most once, even if its HTTP response was lost.
      query.delete('refresh');
      await new Promise((resolve,reject)=>{
        const end=()=>{clearTimeout(timer);request.signal.removeEventListener('abort',abort)};
        const abort=()=>{end();reject(new DOMException('Aborted','AbortError'))};
        const timer=setTimeout(()=>{end();resolve()},1000);
        request.signal.addEventListener('abort',abort,{once:true});
        if(request.signal.aborted)abort();
      });
    }
    throw new DOMException('Aborted','AbortError');
  }
  const liveLoading=text=>`<p class="live-read-status" role="status">${T(text)}</p>`;
  const guard=async(key,fn)=>{
    const state=L;if(!liveCurrent(state)||top()?.n!=='live'||state.seg!==key)return;
    const field=key==='app'?'apps':'ov',request=beginLiveRead(key);state.err[key]='';state[field]=null;draw();
    try{const value=await fn(state,request);if(request.current())state[field]=key==='app'?value.items||[]:value}
    catch(error){
      if(!request.current())return;
      if(isIdentityError(error))return fail(error);
      state.err[key]=liveMessage(error);
    }finally{request.finish()}
    if(request.current())draw();
  };
  const loadPhone=()=>guard('ov',(state,request)=>api(`devices/${enc(state.dev)}/live-files/overview`,{signal:request.signal}));
  const loadApps=()=>guard('app',(state,request)=>readLiveList(`devices/${enc(state.dev)}/live-files/apps?category=apps`,request));
  async function loadLibrary(more=false,refresh=false){
    const state=L;if(!liveCurrent(state)||top()?.n!=='live'||state.seg!=='ph'||more&&(state.busy||!state.lib?.next))return;
    closeViewer();
    const album=state.album,q=state.q,request=beginLiveRead('ph',()=>state.album===album&&state.q===q,()=>{state.busy=false});
    state.busy=true;state.err.ph='';
    if(!more){state.lib=null;for(const [key,url] of thumbs)if(url==='x')thumbs.delete(key)}
    draw();
    let restart=false;
    try{
      const query=new URLSearchParams({category:'photos',album,q});
      if(more){query.set('after',state.lib.next);query.set('revision',state.lib.revision)}
      else if(refresh)query.set('refresh','1');
      const page=await readLiveList(`devices/${enc(state.dev)}/live-files/photo-library?${query}`,request);
      if(!request.current())return;
      if(more&&page.revision!==state.lib.revision)restart=true;
      else{
        const items=(page.items||[]).filter(item=>typeof item?.path==='string');
        if(Array.isArray(page.albums))state.albums=page.albums;
        state.lib=more?{...state.lib,items:[...state.lib.items,...items],next:page.next||'',total:page.total??state.lib.total}:{items,next:page.next||'',revision:page.revision,total:page.total??items.length};
      }
    }catch(error){
      if(!request.current())return;
      if(isIdentityError(error))return fail(error);
      if(more&&liveChanged(error))restart=true;
      else state.err.ph=liveMessage(error);
    }finally{if(state.reads.get('ph')===request)state.busy=false;request.finish()}
    if(!request.current())return;
    if(restart)return loadLibrary(false);
    draw();
  }
  function fileEntry(arg){
    let entry=L.files.get(arg);
    if(!entry){entry={items:null,next:'',revision:'',q:'',draft:'',err:'',busy:false};L.files.set(arg,entry)}
    return entry;
  }
  async function loadFiles(arg,more=false){
    const state=L;if(!liveCurrent(state)||top()?.n!=='files'||top().arg!==arg)return;
    const [app,path]=arg.split(':').map(decodeURIComponent),entry=fileEntry(arg),q=entry.q,key='files:'+arg;
    if(more&&(entry.busy||!entry.next||!entry.items))return;
    const request=beginLiveRead(key,()=>top()?.arg===arg&&entry.q===q,()=>{entry.busy=false});
    entry.busy=true;entry.err='';if(!more){entry.items=null;entry.next=entry.revision=''}fileFolderDownload?.sync();draw();
    let restart=false;
    try{
      const query=new URLSearchParams({category:'apps',app,path,q});
      if(more){query.set('after',entry.next);query.set('revision',entry.revision)}
      const page=await readLiveList(`devices/${enc(state.dev)}/live-files/list?${query}`,request);
      if(!request.current())return;
      if(more&&page.revision!==entry.revision)restart=true;
      else{entry.items=more?[...entry.items,...(page.items||[])]:page.items||[];entry.next=page.next||'';entry.revision=page.revision||''}
    }catch(error){
      if(!request.current())return;
      if(isIdentityError(error)){entry.revision='';fileFolderDownload?.sync();return fail(error)}
      if(more&&liveChanged(error))restart=true;
      else entry.err=liveMessage(error);
    }finally{if(state.reads.get(key)===request)entry.busy=false;request.finish()}
    if(!request.current())return;
    if(restart)return loadFiles(arg,false);
    fileFolderDownload?.sync();draw();
  }
  function wireFileFolderDownload(page,arg){
    if(fileFolderDownload?.matches(page,arg))return fileFolderDownload.sync();
    fileFolderDownload?.clear();
    const link=page.querySelector('[data-folder-download]'),state=L,entry=state?.files.get(arg),frame=top(),tab=S.tab;
    if(!link||!entry)return;
    const [app,path]=arg.split(':').map(decodeURIComponent),signal=stop.signal,links=new Set();let closed=false;
    page.fileFolderArg=arg;page.fileFolderState=state;
    const hide=({link})=>{link.hidden=true;link.style.display='none';link.removeAttribute('href')};
    const valid=()=>!closed&&!signal.aborted&&!!S.user&&liveCurrent(state)&&state.files.get(arg)===entry&&top()===frame&&frame?.n==='files'&&frame.arg===arg&&S.tab===tab&&page.isConnected&&!page.classList.contains('out');
    const url=item=>{
      if(!valid()||!item.link.isConnected||entry.busy||entry.err||!Array.isArray(entry.items))return '';
      let folder;try{folder=nativeLiveFolderURL(state.dev,entry.revision,app,path)}catch{return ''}
      if(item.folder)return folder;
      const {file,revision}=item;
      if(revision!==entry.revision||file?.kind!=='file'||!entry.items.includes(file))return '';
      return '/api/devices/'+enc(state.dev)+'/live-files/download?'+new URLSearchParams({category:'apps',app,path:file.path});
    };
    const sync=item=>{const href=url(item);if(href){item.link.setAttribute('href',href);item.link.hidden=false;item.link.style.display='grid'}else hide(item)};
    const add=(link,file,folder=false,onDownload=()=>{})=>{
      const item={link,file,folder,revision:entry.revision};links.add(item);sync(item);
      // Recheck synchronously: host polling/DOM observers may not have run yet.
      link.onclick=event=>{const href=url(item);if(!href||link.getAttribute('href')!==href){event.preventDefault();hide(item)}else onDownload()};
    };
    const observer=new MutationObserver(()=>{if(!valid())binding.clear();else binding.sync()});
    const binding={
      matches:(node,key)=>node===page&&key===arg&&valid(),
      clear(){closed=true;for(const item of links)hide(item);links.clear();observer.disconnect();if(fileFolderDownload===binding)fileFolderDownload=null},
      sync(){for(const item of links){sync(item);if(!item.link.isConnected)links.delete(item)}},
      addFile:(link,file,onDownload)=>add(link,file,false,onDownload)
    };
    add(link,null,true);
    for(const node of page.querySelectorAll('[data-file-download]'))add(node,entry.items?.[Number(node.dataset.fileDownload)]);
    // A folder archive is bound to that folder's own revision, which only its listing provides.
    const fetchFolder=async(button,file)=>{
      if(!valid()||button.disabled||file?.kind!=='directory'||!entry.items?.includes(file))return;
      const request=beginLiveRead('folder-download:'+arg,valid);
      button.disabled=true;
      try{
        const listing=await readLiveList(`devices/${enc(state.dev)}/live-files/list?${new URLSearchParams({category:'apps',app,path:file.path,q:''})}`,request);
        if(!request.current())return;
        let href='';try{href=nativeLiveFolderURL(state.dev,listing.revision,app,file.path)}catch{}
        if(!href){toast(esc(t('暂时读不到文件')),3200);return}
        const anchor=document.createElement('a');anchor.setAttribute('href',href);anchor.setAttribute('download','');anchor.hidden=true;
        page.append(anchor);anchor.click();anchor.remove();done(t('已开始下载，请在浏览器的下载列表查看。'));
      }catch(error){
        if(request.current()&&error?.name!=='AbortError')toast(esc(liveMessage(error)),3200);
      }finally{request.finish();if(button.isConnected)button.disabled=false}
    };
    for(const node of page.querySelectorAll('[data-dir-download]'))node.onclick=()=>fetchFolder(node,entry.items?.[Number(node.dataset.dirDownload)]);
    fileFolderDownload=binding;
    observer.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
  }
  globalThis.window?.addEventListener?.('pagehide',()=>fileFolderDownload?.clear());
  const searchIcon='<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><circle cx="10.5" cy="10.5" r="6.5"></circle><path d="M15.5 15.5 20 20"></path></svg>';
  const liveSearch=(label,value)=>`<form class="live-search gp" data-live-search role="search"><div class="live-search-field">${searchIcon}<input type="search" enterkeyhint="search" name="q" data-live-query maxlength="256" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" value="${esc(value)}" placeholder="${T(label)}" aria-label="${T(label)}"><button type="button" data-live-clear aria-label="${T('清空')}"${value?'':' hidden'}>${ic('x',16)}</button></div></form>`;
  function wireLiveSearch(page,kind,arg){
    const state=L,entry=kind==='files'?fileEntry(arg):state,frame=top(),form=page.querySelector('[data-live-search]'),input=form?.querySelector('[data-live-query]');
    if(!input)return;
    const valid=()=>liveCurrent(state)&&top()===frame&&page.isConnected&&!page.classList.contains('out')&&(kind==='files'?top()?.arg===arg:state.seg===kind);
    input.oninput=()=>{
      if(!valid())return;
      form.querySelector('[data-live-clear]').hidden=!input.value;
      if(kind!=='app'){entry.draft=liveQuery(input.value);return}
      entry.appDraft=entry.appQ=liveQuery(input.value);
      // Only the list is replaced, so the field keeps its focus and the text being composed.
      const list=page.querySelector('[data-app-results]');
      if(list){list.innerHTML=appResults(state);wireAppIcons(page)}
    };
    const submit=value=>{
      if(!valid())return;
      const q=liveQuery(value);input.value=q;input.blur();entry[kind==='app'?'appDraft':'draft']=q;entry[kind==='app'?'appQ':'q']=q;
      if(kind==='app')return draw();
      const b=body();if(b)b.scrollTop=0;
      return run(()=>kind==='files'?loadFiles(arg,false):loadLibrary(false));
    };
    form.onsubmit=event=>{event.preventDefault();return submit(input.value)};
    form.querySelector('[data-live-clear]').onclick=()=>{
      if(kind!=='app')return submit('');
      input.value='';input.oninput();input.focus();
    };
  }
  const appResults=state=>{
    const apps=searchApps(state.apps,state.appQ);
    if(!apps.length)return note(T('没有匹配结果'),'');
    return grp(apps.map(a=>row(esc(a.name||a.id),{s:esc(a.id),i:['app','#5e5ce6',`<span class="live-app-icon" data-app-icon="${esc(a.id)}" aria-hidden="true"><span class="live-app-icon-fallback">${ic('app',17)}</span><img alt="" hidden decoding="async" draggable="false"></span>`],a:`go:files:${enc(a.id)}:`})),T('只能查看和下载，不会改动手机里的文件。'));
  };
  const paintTile=(tile,url)=>{if(url&&url!=='x'){tile.style.backgroundImage=`url("${url}")`;tile.classList.add('ld')}};
  // 图像和视频缩略共用两槽，为查看器保留一槽。
  const pump=()=>{while(!livePreview&&running<2&&queue.length){
    const job=queue.shift(),release=()=>{if(thumbJobs.get(job.path)===job)thumbJobs.delete(job.path)};
    if(!job.current()){release();continue}
    running++;job.run().finally(()=>{release();running--;pump()});
  }};
  async function videoFrame(dev,path,signal,current){
    const src=await readLiveNativeMedia(liveNativeMediaURL(dev,path,'preview'),{signal,video:true});
    if(!current())return null;
    const video=document.createElement('video');
    video.muted=true;video.playsInline=true;video.preload='auto';
    try{
      await new Promise((resolve,reject)=>{
        const timer=setTimeout(()=>reject(new Error('timeout')),8000),end=fn=>value=>{clearTimeout(timer);fn(value)};
        signal.addEventListener('abort',end(reject),{once:true});
        video.onerror=end(reject);video.onseeked=end(resolve);
        video.onloadedmetadata=()=>{video.currentTime=Math.min(.1,(video.duration||0)/2)};
        video.src=src;
      });
      if(video.readyState<2)await new Promise(resolve=>{video.onloadeddata=resolve;setTimeout(resolve,1500)});
      return await capturePreview(video);
    }finally{video.removeAttribute('src');video.load()}
  }
  function want(tile,state,signal,current){
    const path=tile.dataset.p,video=tile.dataset.k==='video',dev=state.dev;
    if(!current())return;
    if(thumbs.has(path))return paintTile(tile,thumbs.get(path));
    if(thumbJobs.get(path)?.current())return;
    const job={path,current:()=>current()&&thumbJobs.get(path)===job,run:async()=>{
      if(!job.current()||thumbs.has(path))return;
      let url='x';
      try{
        const blob=video?await videoFrame(dev,path,signal,job.current):await decodeNativeImage(await readLiveNativeMedia(liveNativeMediaURL(dev,path,'thumbnail'),{signal}),{signal,thumbnail:true});
        if(blob)url=URL.createObjectURL(blob);
      }catch{}
      if(!job.current()){if(url!=='x')URL.revokeObjectURL(url);return}
      thumbs.set(path,url);
      const page=[...SC.querySelectorAll(':scope>.pg:not(.out)')].at(-1);
      page?.querySelectorAll('.ti[data-p]').forEach(x=>{if(x.dataset.p===path)paintTile(x,url)});
    }};
    thumbJobs.set(path,job);queue.push(job);pump();
  }
  function wireTiles(page){
    io?.disconnect();io=null;
    const tiles=page.querySelectorAll('.ti[data-p]');
    if(!tiles.length)return;
    const state=L,lib=state.lib,frame=top(),tab=S.tab,signal=stop.signal;
    const current=()=>!signal.aborted&&liveCurrent(state)&&top()===frame&&S.tab===tab&&state.seg==='ph'&&state.lib===lib&&!state.busy;
    const observer=new IntersectionObserver(entries=>{
      if(!current()||!page.isConnected||page.classList.contains('out'))return;
      for(const entry of entries)if(entry.isIntersecting){observer.unobserve(entry.target);want(entry.target,state,signal,current)}
    },{root:page.querySelector('.bd'),rootMargin:'300px'});
    io=observer;
    tiles.forEach(tile=>{const url=thumbs.get(tile.dataset.p);if(url)paintTile(tile,url);else observer.observe(tile)});
  }
  const albumName=()=>L.album==='all'?t('全部'):L.album==='videos'?t('视频'):L.albums.find(a=>a.id===L.album)?.title||t('相册');
  function infoGroups(d,info){
    const f={...info.fields},type=f.ProductType||d.productType,same=type===d.productType;
    const live={...d,productType:type,iosVersion:f.ProductVersion||d.iosVersion,enclosureColor:f.DeviceEnclosureColor||(same?d.enclosureColor:''),modelNumber:f.ModelNumber||(same?d.modelNumber:'')};
    f.latestBackupEncrypted=info.latestBackupEncrypted;
    f.batteryPercent=Number.isInteger(info.battery)&&info.battery>=0&&info.battery<=100?info.battery+'%':'';
    f.charging=info.charging;
    f.systemSpace=Number.isSafeInteger(info.systemBytes)&&info.systemBytes>0?bytes(info.systemBytes):'';
    if(f.LastCloudBackupDate){const x=new Date(f.LastCloudBackupDate);if(Number.isNaN(x.getTime()))delete f.LastCloudBackupDate;else f.LastCloudBackupDate=x.toLocaleString(getLocale(),{dateStyle:'medium',timeStyle:'short'})}
    const text=v=>typeof v==='boolean'?t(v?'是':'否'):typeof v==='object'?flat(v).map(p=>p[1]).join(', '):String(v);
    const line=(label,v,mask)=>v==null||v===''?'':mask?row(T(label),{x:hidden(text(v))}):row(T(label),{v:esc(text(v))});
    const basic=[line('名称',f.DeviceName||d.name||deviceKind(live)),line('型号',shortDeviceModel(live)),line('操作系统',live.iosVersion&&`${deviceOSName(live.productType,live.iosVersion)} ${live.iosVersion}`),line('序列号',f.SerialNumber,true),line('设备标识',d.id,true),line('产品类型',live.productType),line('激活状态',f.ActivationState==='Activated'?t('已激活'):f.ActivationState),d.native?row(`${T('本应用配对状态')}<small class="wr">${esc(nativePairingPresentation(d).message)}</small>`):''];
    return grp(basic.filter(Boolean))+INFO.map(([label,list])=>grp(list.map(([k,name])=>k==='batteryPercent'&&f[k]?row(T(name),{v:f[k]+batteryIcon(info.battery,info.charging===true)}):line(name,f[k],MASK.has(k))).filter(Boolean),label==='iOS 接入诊断'?T('这一组是 iOS 返回的诊断标记，不代表当前 Wi-Fi 连接或本应用的配对状态。'):'',T(label))).join('');
  }
  P.live=()=>{
    const d=cur(),o={back:t('概览')},title=t('查看手机');
    if(!liveCurrent(L)){clearAppIcons();return [title,waiting(T('正在读取手机…')),o]}
    if(L.seg!=='app')stopAppIcons();
    o.r=`<button data-a="lrefresh">${T('刷新')}</button>`;
    let head=segs('seg',L.seg,[['ov','设备信息'],['ph','相册'],['app','App 文件']]);
    if(L.seg==='ph'){
      o.r=`<button data-a="album" aria-label="${T('选择相册')}" style="display:flex;align-items:center;gap:2px">${esc(albumName())}${ic('down',16)}</button>`+o.r;
      o.wire=page=>wireTiles(page);
      const error=L.err.ph?note(T('暂时读不到相册'),esc(L.err.ph),retry(L.lib?'more':'lretry')):'';
      if(!L.lib)return [title,head+(error||liveLoading('正在读取相册…')),o];
      const items=L.lib.items;
      if(!items.length)return [title,head+error+note(T('这里没有照片或视频'),T('可以在右上角换一个相册看看。')),o];
      return [title,head+error+`<div class="gr3">${items.map((m,i)=>`<div class="ti" data-a="ti:${i}" data-p="${esc(m.path)}" data-k="${m.kind==='video'?'video':'image'}" role="button" tabindex="0" aria-label="${esc(m.name||'')}"><span class="ph">${ic(m.kind==='video'?'play':'img',26)}</span>${m.kind==='video'?`<em>${T('视频')}</em>`:''}</div>`).join('')}</div><div class="gf" style="text-align:center;margin-top:14px">${T('已显示 {0} / {1} 项',items.length,L.lib.total)}</div>${L.lib.next?`<button class="bt g" style="display:block;max-width:260px;margin:0 auto" data-a="more"${L.busy?' disabled':''}>${T(L.busy?'正在加载…':'加载更多')}</button>`:''}`,o];
    }
    if(L.seg==='app'){
      o.wire=page=>{wireLiveSearch(page,'app');wireAppIcons(page)};
      const page=[...SC.querySelectorAll(':scope>.pg:not(.out)')].at(-1);
      // Unchanged renders and restored page stacks do not invoke o.wire again.
      if(page?.appIconScope===iconScope()&&page.appIconState===L)wireAppIcons(page);
      head+=liveSearch('搜索 App 名称或标识',L.appDraft);
      if(!L.apps)return [title,head+(L.err.app?note(T('暂时读不到 App'),esc(L.err.app),retry('lretry')):liveLoading('正在读取 App…')),o];
      if(!L.apps.length)return [title,head+note(T('没有可以浏览的 App'),T('只有开启了文件共享的 App 才会出现在这里。')),o];
      return [title,head+`<div class="live-app-results" data-app-results>${appResults(L)}</div>`,o];
    }
    if(!L.ov)return [title,head+(L.err.ov?note(T('暂时读不到手机'),esc(L.err.ov),retry('lretry')):waiting(T('正在读取手机…'))),o];
    return [title,head+infoGroups(d,L.ov)+`<div class="gf">${T('打码的内容点按可显示或隐藏。')}</div>`,o];
  };
  async function resumeLive(){
    const d=cur();if(!d)return;
    const reset=!liveCurrent(L);if(reset)resetLive(d.id);
    const seg=top()?.liveSeg||'ov';if(reset||L.seg!==seg){L.seg=seg;draw(true)}
    if(L.seg==='ov'&&!L.ov)await loadPhone();
    if(L.seg==='ph'&&!L.lib)await loadLibrary(false);
    if(L.seg==='app'&&!L.apps)await loadApps();
  }
  OPEN.live=async()=>{
    const d=cur();if(!d)return;
    if(!liveCurrent(L))resetLive(d.id);
    go('live');top().liveSeg=L.seg;
    await resumeLive();
  };
  const openSeg=k=>{
    if(!liveCurrent(L)||top()?.n!=='live'||!['ov','ph','app'].includes(k))return;
    if(k!=='app')stopAppIcons();
    closeViewer();L.seg=k;top().liveSeg=k;draw(true);const b=body();if(b)b.scrollTop=0;
    if(k==='ov'&&!L.ov)run(loadPhone);
    if(k==='ph'&&!L.lib)run(()=>loadLibrary(false));
    if(k==='app'&&!L.apps)run(loadApps);
  };
  A.seg=openSeg;
  A.lretry=()=>{if(liveCurrent(L)){if(L.seg==='ph')return run(()=>loadLibrary(false));return run(L.seg==='app'?loadApps:loadPhone)}};
  A.lrefresh=()=>{
    if(!liveCurrent(L)||top()?.n!=='live')return;
    if(L.seg==='ph'){L.draft=L.q;return run(()=>loadLibrary(false,true))}
    if(L.seg==='app')L.appDraft=L.appQ;
    return run(L.seg==='app'?loadApps:loadPhone);
  };
  A.more=()=>run(()=>loadLibrary(true));
  A.album=()=>{
    if(!liveCurrent(L))return;
    const state=L,frame=top(),known=new Set(['all','videos']),list=[['all',t('全部')],['videos',t('视频')],...L.albums.filter(a=>a?.id&&!known.has(a.id)).map(a=>[a.id,a.title||a.id,Number.isFinite(a.count)?t('{0} 项',a.count):''])];
    pick(t('选择相册'),list,L.album,k=>{if(!liveCurrent(state)||top()!==frame||state.seg!=='ph'||k===state.album)return;state.album=k;const b=body();if(b)b.scrollTop=0;run(()=>loadLibrary(false))});
  };

  const viewer=mediaViewer(ctx);let livePreview=null;
  function closeViewer(){livePreview?.close();livePreview=null;}
  A.ti=(index,opener)=>{
    const state=L,lib=state?.lib,frame=top(),tab=S.tab;
    if(!liveCurrent(state)||!lib||frame?.n!=='live'||state.seg!=='ph')return;
    closeViewer();
    livePreview=viewer.open({items:lib.items,index:Number(index),opener,
      valid:()=>liveCurrent(state)&&top()===frame&&S.tab===tab&&state.seg==='ph'&&state.lib===lib&&!state.busy,
      name:m=>m.name||m.path.split('/').pop(),kind:m=>m.kind,poster:m=>thumbs.get(m.path),
      downloadURL:m=>liveNativeMediaURL(state.dev,m.path,'download'),
      read:(m,options)=>readLiveNativeMedia(liveNativeMediaURL(state.dev,m.path,'preview'),options),
      info:m=>[['类型',t(m.kind==='video'?'视频':'照片')],['大小',size(m.size)],...(m.modified?[['修改时间',stamp(m.modified)]]:[]),['位置',m.path]],
      onError:error=>{if(isIdentityError(error)){closeViewer();fail(error);}},
      onClose:()=>{livePreview=null;queueMicrotask(pump);}
    });
  };

  P.files=arg=>{
    const [app,path]=arg.split(':').map(decodeURIComponent),name=path?path.split('/').filter(Boolean).pop():liveCurrent(L)&&L.apps?.find(a=>a.id===app)?.name||app;
    const o={back:t(path?'返回':'查看手机')};
    fileFolderDownload?.sync();
    if(!liveCurrent(L))return [name,waiting(T('正在读取文件…')),o];
    const entry=fileEntry(arg),head=`<div class="live-files-toolbar gp">${liveSearch('搜索当前文件夹',entry.draft)}<a class="live-file-download" data-folder-download download hidden style="display:none" aria-label="${T('下载文件夹')}" title="${T('下载文件夹')}"><span aria-hidden="true">${ic('dl',22)}</span></a></div>`,error=entry.err?note(T('暂时读不到文件'),esc(entry.err),retry(entry.items?'fmore':'fretry')):'';
    o.r=`<button data-a="frefresh">${T('刷新')}</button>`;o.wire=page=>{wireLiveSearch(page,'files',arg);wireFileFolderDownload(page,arg)};
    // The host can reuse an unchanged or retained page without invoking o.wire.
    const page=[...SC.querySelectorAll(':scope>.pg:not(.out)')].at(-1);
    if(page?.fileFolderArg===arg&&page.fileFolderState===L)wireFileFolderDownload(page,arg);
    if(!entry.items)return [name,head+(error||liveLoading('正在读取文件…')),o];
    if(!entry.items.length)return [name,head+error+note(T(entry.q?'没有匹配结果':'这里还没有文件'),entry.q?'':T('这个文件夹是空的。')),o];
    const rows=entry.items.map((f,i)=>f.kind==='directory'
      ?`<div class="rw live-file-row live-file-directory"><button type="button" class="live-file-open tap" data-a="go:files:${enc(app)}:${enc(f.path)}"><span class="live-file-kind" aria-hidden="true">${ic('folder',24)}</span><span class="live-file-name">${esc(f.name)}</span><span class="cv" aria-hidden="true">${ic('chev',16)}</span></button><button type="button" class="live-file-download" data-dir-download="${i}" aria-label="${T('下载文件夹')} ${esc(f.name)}" title="${T('下载文件夹')} ${esc(f.name)}"><span aria-hidden="true">${ic('dl',22)}</span></button></div>`
      :`<div class="rw live-file-row"><button type="button" class="live-file-open tap" data-a="fl:${i}"><span class="live-file-kind" aria-hidden="true">${ic('doc',24)}</span><span class="live-file-label"><span class="live-file-name">${esc(f.name)}</span><small>${esc([size(f.size),stamp(f.modified)].filter(Boolean).join(' · '))}</small></span></button><a class="live-file-download" data-file-download="${i}" download hidden style="display:none" aria-label="${T('下载')} ${esc(f.name)}" title="${T('下载')} ${esc(f.name)}"><span aria-hidden="true">${ic('dl',22)}</span></a></div>`);
    return [name,head+error+grp(rows,T('共 {0} 项',entry.items.length))+(entry.next?`<button class="bt g" style="display:block;max-width:260px;margin:0 auto" data-a="fmore"${entry.busy?' disabled':''}>${T(entry.busy?'正在加载…':'加载更多')}</button>`:''),o];
  };
  async function resumeFiles(arg){
    const d=cur();if(!d)return;
    if(!liveCurrent(L)){resetLive(d.id);draw(true)}
    if(!fileEntry(arg).items)await loadFiles(arg);
  }
  OPEN.files=async arg=>{
    const d=cur();if(!d)return;
    if(!liveCurrent(L))resetLive(d.id);
    go('files',arg);
    await resumeFiles(arg);
  };
  A.fretry=()=>{const f=top();if(f?.n==='files')return run(()=>loadFiles(f.arg))};
  A.frefresh=()=>{const f=top();if(liveCurrent(L)&&f?.n==='files'){const entry=fileEntry(f.arg);entry.draft=entry.q;return run(()=>loadFiles(f.arg,false))}};
  A.fmore=()=>{const f=top();if(f?.n==='files')return run(()=>loadFiles(f.arg,true))};
  A.fl=index=>{
    const f=top(),entry=liveCurrent(L)&&f?.n==='files'&&L.files.get(f.arg),file=entry?.items?.[index],binding=fileFolderDownload;
    if(!file||file.kind!=='file'||entry.busy||entry.err||!binding)return;
    const s=sheet(`<h3 class="live-file-detail-name">${esc(file.name)}</h3><p>${esc([size(file.size),stamp(file.modified)].filter(Boolean).join(' · '))}</p><a class="bt" download hidden style="display:none">${T('下载')}</a><button class="bt g" data-no>${T('关闭')}</button>`);
    s.querySelector('[data-no]').onclick=()=>shut(s);
    binding.addFile(s.querySelector('a'),file,()=>setTimeout(()=>shut(s),200));
  };

  // 日志与诊断
  const D={seg:'calls',data:null,err:'',pause:false,token:0};
  const clock=v=>{const d=new Date(v||NaN);return Number.isNaN(d.getTime())?'':d.toLocaleTimeString(getLocale(),{hour12:false})};
  const link=v=>v==='usb'?'USB':v==='wifi'||v==='network'?'Wi-Fi':v||'';
  const callState=c=>({succeeded:['g','成功'],failed:['r','失败'],running:['b','运行中'],cancelled:['','已取消']})[c.state]||['',c.state||'—'];
  const callTag=c=>{const [k,l]=callState(c);return `<span class="tg ${k}">${T(l)}</span>`};
  const callList=()=>(Array.isArray(D.data?.calls)?D.data.calls:[]).filter(c=>Number.isSafeInteger(c?.sequence)).sort((a,b)=>b.sequence-a.sequence);
  const command=c=>[c.operation,...(Array.isArray(c.arguments)?c.arguments:[])].filter(Boolean).join(' ');
  async function loadCalls(){
    try{D.data=redactDeviceDiagnostics(await api(DEVICE_CALLS_PATH));D.err=''}
    catch(error){if(isIdentityError(error))throw error;D.err=message(error)}
  }
  function refresh(token){
    setTimeout(async()=>{
      if(token!==D.token||top()?.n!=='logs')return;
      if(!D.pause&&!document.hidden){
        try{await loadCalls()}catch(error){return fail(error)}
        if(token===D.token&&top()?.n==='logs')draw();
      }
      refresh(token);
    },3000);
  }
  const head=text=>`<span class="nm">${esc(text)}</span>`;
  P.logs=()=>{
    const title=t('日志与诊断'),o={back:t(S.st.at(-2)?.n==='encrypt'?'备份加密':'系统设置'),r:`<button data-a="dpause">${T(D.pause?'继续':'暂停')}</button><button data-a="dcopy" class="cpn" aria-label="${T('复制')}" title="${T('复制')}">${copyIcon}</button><button data-a="dexport">${T('导出 JSON')}</button>`},seg=segs('dseg',D.seg,[['calls','调用记录'],['link','连接状态'],['raw','原始数据']]);
    if(!D.data)return [title,D.err?note(T('暂时读不到诊断数据'),esc(D.err),retry('dretry')):waiting(T('正在读取诊断数据…')),{back:o.back}];
    const d=D.data;
    if(D.seg==='raw')return [title,seg+`<pre class="mo pre big">${esc(JSON.stringify(d,null,2))}</pre>`,o];
    if(D.seg==='link'){
      const usb=d.usb||{},blocks=[];
      (d.services||[]).forEach(s=>blocks.push(grp(fieldRows(s),'',head(t('服务 · {0}',link(s.connection)||'—')))));
      if(usb.socket)blocks.push(grp(fieldRows(usb.socket),'',head(t('usbmuxd 套接字'))));
      if(usb.mounts)blocks.push(grp(fieldRows(usb.mounts),'',head(t('挂载'))));
      (usb.devices||[]).forEach((x,i)=>blocks.push(grp(fieldRows(x),'',head(t('USB 设备 {0}',i+1)))));
      if(usb.log)blocks.push(grp(fieldRows(usb.log),'',head(t('usbmuxd 日志'))));
      (d.devices||[]).forEach(x=>blocks.push(grp(fieldRows(x),'',head(t('手机 · {0}',x.name||'—')))));
      return [title,seg+(blocks.length?`<div class="dgc">${blocks.join('')}</div>`:note(T('还没有连接信息'),T('手机接入后，这里会显示 USB、挂载和服务的状态。')))+`<div class="gf">${T('字段名与后端返回一致，方便对照日志。每 3 秒刷新一次。')}</div>`,o];
    }
    const list=callList();
    if(!list.length)return [title,seg+note(T('还没有调用记录'),T('手机接入、读取信息或备份时，后端的每一次调用都会记在这里。')),o];
    const line=c=>{
      const [k,l]=callState(c),meta=[c.state==='succeeded'?'':t(l),link(c.connection),Number.isFinite(c.durationMs)?formatDuration(c.durationMs):'',c.repeat>1?'×'+c.repeat:''].filter(Boolean).join(' · ');
      return `<button class="cline tap ${k}" data-a="call:${c.sequence}"><time>${esc(clock(c.startedAt))}</time><i title="${esc(t(l))}"></i><span class="ccmd">${esc(command(c))}</span><span class="cmeta">${esc(meta)}${c.deviceName?`<span class="cdev"> · ${esc(c.deviceName)}</span>`:''}</span></button>`;
    };
    return [title,seg+`<div class="clog">${list.map(line).join('')}</div><div class="gf">${esc(retentionText({retention:d.retention||{},calls:list.length}))+(D.pause?' '+T('已暂停刷新。'):'')}</div>`,o];
  };
  OPEN.logs=async()=>{
    const token=++D.token;
    await loadCalls();draw();refresh(token);
  };
  if(ctx.RESUME)Object.assign(ctx.RESUME,{live:resumeLive,files:resumeFiles,logs:OPEN.logs});
  A.dseg=k=>{D.seg=k;draw(true);const b=body();if(b)b.scrollTop=0};
  A.dpause=()=>{D.pause=!D.pause;draw(true)};
  A.dretry=()=>run(async()=>{await loadCalls();draw()});
  A.dcopy=()=>{if(D.data)copied(JSON.stringify(D.seg==='calls'?callList():D.data,null,2))};
  A.dexport=()=>{
    if(!D.data)return;
    const url=URL.createObjectURL(new Blob([JSON.stringify(D.data,null,2)],{type:'application/json'})),a=el('a');
    a.href=url;a.download='iphonebackup-diagnostics-'+new Date().toISOString().replace(/[:.]/g,'-')+'.json';document.body.append(a);a.click();a.remove();setTimeout(()=>URL.revokeObjectURL(url),1000);
  };
  A.call=sequence=>{
    const c=callList().find(x=>String(x.sequence)===sequence);if(!c)return;
    const item=(label,field,value)=>value===undefined||value===null||value===''?'':row(esc(label),{s:esc(field),v:esc(String(value))});
    const block=(label,value)=>value?`<h4>${esc(label)}</h4><pre class="mo pre">${esc(value)}</pre>`:'';
    const meta=c.metadata&&Object.keys(c.metadata).length?JSON.stringify(c.metadata,null,2):'';
    const s=sheet(`<button type="button" class="cpb" data-copy aria-label="${T('复制这条记录')}" title="${T('复制这条记录')}">${copyIcon}</button><h3>${esc(c.operation||t('调用'))}</h3><p>${esc([clock(c.startedAt),link(c.connection),c.deviceName].filter(Boolean).join(' · '))}</p><div class="gp dgc">${[
      row(T('状态'),{s:'state',x:callTag(c)}),item(t('序号'),'sequence',c.sequence),item(t('开始'),'startedAt',c.startedAt),item(t('结束'),'finishedAt',c.finishedAt),
      item(t('耗时'),'durationMs',Number.isFinite(c.durationMs)?formatDuration(c.durationMs):''),item(t('重复次数'),'repeat',c.repeat>1?c.repeat:''),item(t('首次开始'),'firstStartedAt',c.repeat>1?c.firstStartedAt:''),
      item(t('接口'),'endpoint',c.endpoint),item(t('退出码'),'exitCode',c.exitCode),item(t('标准输出大小'),'stdoutBytes',Number.isSafeInteger(c.stdoutBytes)?bytes(c.stdoutBytes):c.stdoutBytes),item(t('错误输出大小'),'stderrBytes',Number.isSafeInteger(c.stderrBytes)?bytes(c.stderrBytes):c.stderrBytes),item(t('输出被截断'),'truncated',c.truncated===true?t('是'):'')
    ].join('')}</div>${block(t('命令')+' · operation / arguments',command(c))}${block(t('错误')+' · error',c.error)}${block(t('标准输出')+' · stdout',c.stdout)}${block(t('错误输出')+' · stderr',c.stderr)}${block(t('附加信息')+' · metadata',meta)}<button class="bt g" data-no>${T('关闭')}</button>`,'wd');
    s.querySelector('[data-no]').onclick=()=>shut(s);
    s.querySelector('[data-copy]').onclick=()=>copied(JSON.stringify(c,null,2));
  };
}
