
function tr(key, params){ return IPhoneBackupI18n.t(key, params); }
function apiMessage(payload, fallbackKey){ return IPhoneBackupI18n.message(payload, fallbackKey); }
function applyI18n(){ IPhoneBackupI18n.apply(); }
window.addEventListener('iphonebackup:localechange', function(){
  applyI18n();
  CHANNELS.forEach(function(ch){ (cfg[ch.key]||[]).forEach(function(_,i){ syncNotifierNameUI(ch.key,i); }); });
  renderRules();
  renderTestAvailability();
  renderToast();
});

let toastTimer, toastState=null, toastSequence=0;
function iconHTML(name){ return '<svg class="ui-icon" aria-hidden="true"><use href="/static/images/ui-icons.svg#icon-'+name+'"></use></svg>'; }
function renderToast(){
  var box=document.getElementById('toast');
  if(!toastState || Date.now()>=toastState.expiresAt){ box.classList.add('hidden'); return; }
  var payload=toastState.payload;
  if(payload.message_code==='notif.testPartial'){
    var numbers=new Intl.NumberFormat(IPhoneBackupI18n.getLocale());
    payload=Object.assign({},payload,{params:{succeeded:numbers.format(payload.params.succeeded),failed:numbers.format(payload.params.failed)}});
  }
  document.getElementById('toastMsg').textContent=apiMessage(payload,toastState.fallbackKey);
  var icon=document.getElementById('toastIcon'),use=icon.querySelector('use');
  if(use) use.setAttribute('href','/static/images/ui-icons.svg#icon-'+(toastState.isError?'alert':'check-circle'));
  if(toastState.isError) box.classList.add('is-error'); else box.classList.remove('is-error');
  box.classList.remove('hidden');
}
function toast(payload,isErr,params){
  var sequence=++toastSequence;
  // 保存消息描述和原到期时刻，切换语言只重新渲染。
  toastState={payload:typeof payload==='string'?{message_code:payload,params:params||{}}:payload,fallbackKey:'common.operationFailed',isError:!!isErr,expiresAt:Date.now()+2600,sequence:sequence};
  renderToast();
  clearTimeout(toastTimer);
  toastTimer=setTimeout(function(){ if(toastState && toastState.sequence===sequence){ toastState=null; document.getElementById('toast').classList.add('hidden'); } },2600);
}

const IPHONEBACKUP_CSRF=(document.querySelector('meta[name="iphonebackup-csrf"]')||{}).content||'';
function csrfFetch(url,opts){ opts=opts||{}; opts.headers=Object.assign({'X-IPhoneBackup-CSRF':IPHONEBACKUP_CSRF},opts.headers||{}); return IPhoneBackupI18n.fetch(url,opts); }
function esc(s){ return String(s==null?'':s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;'); }

/* ============== config state ============== */
let cfg = { enabled:true, telegram_configs:[], email_configs:[], wecom_configs:[], bark_configs:[], webhook_configs:[], notification_rules:{}, notification_templates:{} };

const CHANNELS = [
  { key:'telegram_configs', type:'Telegram', titleKey:'notif.tg', descKey:'notif.tgDesc', icon:'telegram', dn:'telegram',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'bot_token',lbl:'notif.botToken',type:'password',ph:'123456:ABC…',secret:true},{k:'chat_id',lbl:'notif.chatId',type:'text',ph:'-100…'}] },
  { key:'email_configs', type:'Email', titleKey:'notif.email', descKey:'notif.emailDesc', icon:'mail', dn:'email',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'smtp_host',lbl:'notif.smtpHost',type:'text',ph:'smtp.gmail.com'},{k:'smtp_port',lbl:'notif.smtpPort',type:'number',ph:'587'},{k:'username',lbl:'notif.username',type:'text'},{k:'password',lbl:'notif.password',type:'password',secret:true},{k:'from',lbl:'notif.from',type:'text'},{k:'to',lbl:'notif.to',type:'text'}] },
  { key:'wecom_configs', type:'Wecom', titleKey:'notif.wecom', descKey:'notif.wecomDesc', icon:'message', dn:'wecom',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'webhook_url',lbl:'notif.url',type:'password',ph:'https://qyapi.weixin.qq.com/…',secret:true}] },
  { key:'bark_configs', type:'Bark', titleKey:'notif.bark', descKey:'notif.barkDesc', icon:'bell', dn:'bark',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'server_url',lbl:'notif.serverUrl',type:'text',ph:'https://api.day.app'},{k:'device_key',lbl:'notif.deviceKey',type:'password',ph:'your-device-key',secret:true}] },
  { key:'webhook_configs', type:'Webhook', titleKey:'notif.webhook', descKey:'notif.webhookDesc', icon:'webhook', dn:'webhook',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'method',lbl:'notif.method',type:'text',ph:'POST'},{k:'url',lbl:'notif.url',type:'password',ph:'https://…',secret:true}] }
];

const RULE_DEFS = [
  { rk:'backup_start', lbl:'notif.evtStart', icon:'play' },
  { rk:'backup_success', lbl:'notif.evtSuccess', icon:'check-circle' },
  { rk:'backup_failed', lbl:'notif.evtFailed', icon:'x-circle' },
  { rk:'backup_check_attention', lbl:'notif.evtCheck', icon:'info' },
  { rk:'backup_history_attention', lbl:'notif.evtHistory', icon:'info' },
  { rk:'device_online', lbl:'notif.evtOnline', icon:'wifi' },
  { rk:'device_offline', lbl:'notif.evtOffline', icon:'power' },
  { rk:'system_error', lbl:'notif.evtError', icon:'alert' }
];

function notifierNames(){
  var out=[];
  CHANNELS.forEach(function(ch){ (cfg[ch.key]||[]).forEach(function(e){ if(e.name) out.push(ch.type+'_'+e.name); }); });
  return out;
}

/* ============== unsaved (dirty) tracking ============== */
let notifDirty=false, notifLoaded=false, notifLoading=false, notifSaving=false, notifLoadFailed=false;
let notifRevision=0, notifLoadSequence=0, notifStatusKey='';
function testBlockedReason(){
  if(notifSaving) return 'notif.saving';
  if(notifLoading) return 'notif.loading';
  if(!notifLoaded) return notifLoadFailed?'notif.loadFailed':'notif.loading';
  if(notifLoadFailed) return 'notif.confirmFailed';
  if(notifDirty) return 'notif.saveBeforeTest';
  return '';
}
function renderTestAvailability(){
  var settings=document.getElementById('notifSettings'); if(settings) settings.disabled=!notifLoaded;
  var reason=testBlockedReason(),button=document.getElementById('notifTestBtn'),hint=document.getElementById('notifTestHint');
  if(button) button.disabled=!!reason;
  if(hint){ hint.textContent=reason?tr(reason):''; hint.setAttribute('title',hint.textContent); }
  ['notifSaveBtn','notifBottomSaveBtn'].forEach(function(id){ var button=document.getElementById(id); if(button) button.disabled=notifSaving||notifLoading||!notifLoaded; });
  var reload=document.getElementById('notifReloadBtn'); if(reload) reload.disabled=notifSaving||notifLoading;
  var status=document.getElementById('notifStatus'),statusKey=(reason==='notif.saveBeforeTest'?'':reason)||notifStatusKey;
  var isError=statusKey==='notif.loadFailed'||statusKey==='notif.confirmFailed'||statusKey==='common.operationFailed';
  if(status){
    status.textContent=statusKey?tr(statusKey):''; status.setAttribute('title',status.textContent); status.hidden=!statusKey;
    status.classList.toggle('is-error',isError);
    status.setAttribute('tabindex',isError?'0':'-1');
    if(isError) status.setAttribute('aria-describedby','notifStatusDetail'); else status.removeAttribute('aria-describedby');
  }
  var detail=document.getElementById('notifStatusDetail');
  if(detail){ detail.textContent=isError?tr(statusKey):''; detail.hidden=!isError; }
  // One fixed top slot: progress/error feedback takes precedence over dirty text.
  ['notifDirty','notifBottomDirty'].forEach(function(id){
    var hint=document.getElementById(id);
    if(hint){ hint.classList.toggle('hidden',!notifDirty||(id==='notifDirty'&&!!statusKey)); hint.setAttribute('title',tr('notif.unsaved')); }
  });
}
function markNotifDirty(){ notifRevision++; notifDirty=true; notifStatusKey=''; ['notifSaveBtn','notifBottomSaveBtn'].forEach(function(id){ var b=document.getElementById(id); if(b) b.classList.add('save-dirty'); }); renderTestAvailability(); }
function clearNotifDirty(){ notifDirty=false; ['notifSaveBtn','notifBottomSaveBtn'].forEach(function(id){ var b=document.getElementById(id); if(b) b.classList.remove('save-dirty'); }); renderTestAvailability(); }

/* ============== mutations ============== */
// 接纳首次配置前不能编辑，避免用空默认值覆盖已有设置。
function addEntry(key, dn){
  if(!notifLoaded) return;
  cfg[key]=(cfg[key]||[]).concat([{ name:dn, enabled:true }]);
  markNotifDirty(); render(key);
  var input=document.getElementById('channelField-'+key+'-'+(cfg[key].length-1)+'-name'); if(input) input.focus();
}
function entryTarget(key, entry){ var ch=CHANNELS.find(function(ch){return ch.key===key;}); return ch&&entry?ch.type+'_'+entry.name:''; }
function updateRuleTarget(oldName, newName){
  Object.keys(cfg.notification_rules).forEach(function(event){
    var names=cfg.notification_rules[event]||[];
    cfg.notification_rules[event]=Array.from(new Set(names.map(function(name){return name===oldName?newName:name;}).filter(function(name){return name!==null;})));
  });
}
function notifierEnabled(name){ return CHANNELS.some(function(ch){return (cfg[ch.key]||[]).some(function(e){return entryTarget(ch.key,e)===name&&e.enabled;});}); }
function removeEntry(key, i){ if(!notifLoaded) return; if(!confirm(tr('notif.removeConfirm'))) return; updateRuleTarget(entryTarget(key,cfg[key][i]),null); cfg[key]=cfg[key].filter(function(_,idx){return idx!==i;}); markNotifDirty(); render(); var add=document.getElementById('channelAdd-'+key); if(add) add.focus(); }
function toggleEntry(key, i){ if(!notifLoaded) return; cfg[key]=cfg[key].map(function(e,idx){ return idx===i?Object.assign({},e,{enabled:!e.enabled}):e; }); markNotifDirty(); var button=document.getElementById('channelToggle-'+key+'-'+i); if(button){ button.setAttribute('aria-checked',String(!!cfg[key][i].enabled)); button.classList.toggle('on',!!cfg[key][i].enabled); } renderRules(); }
function setField(key, i, fk, val, isSecret){ if(!notifLoaded) return; var e=cfg[key][i]; if(!e) return; var oldName=entryTarget(key,e); e[fk]=(fk==='smtp_port')?(parseInt(val)||0):val; if(fk==='name') updateRuleTarget(oldName,entryTarget(key,e)); if(isSecret){ e.replace_secret=val!==''; e.clear_secret=false; } markNotifDirty(); if(fk==='name') syncNotifierNameUI(key,i); }
function clearEntrySecret(key,i){ if(!notifLoaded) return; var e=cfg[key][i]; if(!e) return; updateRuleTarget(entryTarget(key,e),null); e.clear_secret=true; e.replace_secret=false; e.enabled=false; ['bot_token','password','webhook_url','device_key','url'].forEach(function(k){if(k in e)e[k]='';}); e.configured=false; markNotifDirty(); render(); }
function toggleMaster(){ if(!notifLoaded) return; cfg.enabled=!cfg.enabled; markNotifDirty(); renderMasterToggle(); }
function toggleRule(rk, name){ if(!notifLoaded) return; var cur=cfg.notification_rules[rk]||[]; cfg.notification_rules[rk]=cur.indexOf(name)>=0?cur.filter(function(n){return n!==name;}):cur.concat([name]); markNotifDirty(); renderRules(); var button=document.getElementById('rule-'+rk+'-'+notifierNames().indexOf(name)); if(button) button.focus(); }

function syncNotifierNameUI(key,i){
  var e=cfg[key]&&cfg[key][i], ch=null;
  if(!e) return;
  CHANNELS.forEach(function(item){ if(item.key===key) ch=item; });
  var title=document.getElementById('channelTitle-'+key+'-'+i);
  if(title&&ch) title.textContent=tr(ch.titleKey)+' · '+(e.name||('#'+(i+1)));
  renderRules();
}

function renderRules(){
  var names=notifierNames();
  var rules_html=RULE_DEFS.map(function(rd){
    var sel=cfg.notification_rules[rd.rk]||[];
    var chips=names.length?names.map(function(n,i){
      var on=sel.indexOf(n)>=0,enabled=notifierEnabled(n),label=n+(enabled?'':' · '+tr('notif.channelPaused'));
      return '<button type="button" id="rule-'+rd.rk+'-'+i+'" class="rule-chip'+(enabled?'':' channel-paused')+'" title="'+esc(label)+'" aria-pressed="'+on+'" onclick="toggleRule(\''+rd.rk+'\','+esc(JSON.stringify(n))+')"><span class="rule-check" aria-hidden="true">'+iconHTML('check')+'</span><span class="rule-label">'+esc(label)+'</span></button>';
    }).join(''):'<span class="rule-empty" data-i18n="notif.none">'+esc(tr('notif.none'))+'</span>';
    return '<div class="rule-row" role="group" aria-labelledby="ruleTitle-'+rd.rk+'">'+
      '<div class="rule-title" id="ruleTitle-'+rd.rk+'">'+iconHTML(rd.icon)+'<span data-i18n="'+rd.lbl+'">'+esc(tr(rd.lbl))+'</span></div>'+
      '<div class="rule-chips">'+chips+'</div></div>';
  }).join('');
  document.getElementById('rules').innerHTML=rules_html;
}

function setTemplate(eventType, value){ if(!notifLoaded) return; cfg.notification_templates[eventType]=value; markNotifDirty(); }

function renderTemplates(){
  var templates=cfg.notification_templates||{};
  var html=RULE_DEFS.map(function(rd){
    var value=templates[rd.rk]||'';
    return '<div class="template-row">'+
      '<label class="field-label" for="template-'+rd.rk+'" data-i18n="'+rd.lbl+'">'+esc(tr(rd.lbl))+'</label>'+
      '<textarea id="template-'+rd.rk+'" class="iphonebackup-in" rows="3" oninput="setTemplate(\''+rd.rk+'\',this.value)">'+esc(value)+'</textarea></div>';
  }).join('');
  document.getElementById('templates').innerHTML=html;
}

/* ============== render ============== */
function renderMasterToggle(){
  var button=document.getElementById('masterToggle');
  if(button){ button.setAttribute('aria-checked',String(!!cfg.enabled)); button.classList.toggle('on',!!cfg.enabled); }
}
function render(openChannelKey){
  // 按固定 ID 读取展开状态，重绘不折叠用户正在编辑的渠道。
  var channelOpen={};
  CHANNELS.forEach(function(ch){
    var group=document.getElementById('channelGroup-'+ch.key);
    channelOpen[ch.key]=ch.key===openChannelKey||!!(group&&group.open);
  });
  renderMasterToggle();

  var ch_html=CHANNELS.map(function(ch){
    var entries=cfg[ch.key]||[];
    var entriesHtml=entries.map(function(e,i){
      var fields=ch.fields.map(function(f){
        var ph=(f.secret&&e.configured)?tr('action.render.configuredLeaveBlankToKeep'):(f.ph||'');
        var id='channelField-'+ch.key+'-'+i+'-'+f.k;
        return '<div class="channel-field"><label class="field-label" for="'+id+'" data-i18n="'+f.lbl+'">'+esc(tr(f.lbl))+'</label>'+
          '<input id="'+id+'" type="'+f.type+'" value="'+esc(e[f.k])+'" placeholder="'+esc(ph)+'"'+(f.secret?' autocomplete="new-password"':'')+(f.secret&&e.configured?' data-i18n-ph="action.render.configuredLeaveBlankToKeep"':'')+' oninput="setField(\''+ch.key+'\','+i+',\''+f.k+'\',this.value,'+(f.secret?'true':'false')+')" class="iphonebackup-in"></div>';
      }).join('');
      var tg='<button type="button" id="channelToggle-'+ch.key+'-'+i+'" class="sw'+(e.enabled?' on':'')+'" role="switch" aria-checked="'+!!e.enabled+'" data-i18n-aria="notif.enableChannel" aria-label="'+esc(tr('notif.enableChannel'))+'" onclick="toggleEntry(\''+ch.key+'\','+i+')"></button>';
      return '<div class="channel-entry">'+
        '<div class="entry-header"><span id="channelTitle-'+ch.key+'-'+i+'" class="entry-title">'+esc(tr(ch.titleKey)+' · '+(e.name||('#'+(i+1))))+'</span>'+
          '<div class="entry-actions">'+(e.configured?'<button type="button" class="button text-button danger-button" onclick="clearEntrySecret(\''+ch.key+'\','+i+')" data-i18n="action.render.clearSecret">'+esc(tr('action.render.clearSecret'))+'</button>':'')+tg+
            '<button type="button" class="button text-button danger-button icon-button" data-i18n-aria="notif.deleteChannel" aria-label="'+esc(tr('notif.deleteChannel'))+'" onclick="removeEntry(\''+ch.key+'\','+i+')">'+iconHTML('trash')+'</button></div></div>'+
        '<div class="channel-fields">'+fields+'</div></div>';
    }).join('');
    var emptyHtml=entries.length===0?'<div class="channel-empty" data-i18n="action.render.noneYetTapAdd">'+esc(tr('action.render.noneYetTapAdd'))+'</div>':'';
    return '<details id="channelGroup-'+ch.key+'" class="gp channel-group"'+(channelOpen[ch.key]?' open':'')+'>'+
      '<summary class="channel-summary"><span class="ri channel-icon channel-icon--'+ch.dn+'">'+iconHTML(ch.icon)+'</span>'+
        '<span class="channel-copy"><span class="row-title" data-i18n="'+ch.titleKey+'">'+esc(tr(ch.titleKey))+'</span><span class="field-help channel-description" data-i18n="'+ch.descKey+'">'+esc(tr(ch.descKey))+'</span></span>'+
        '<button type="button" id="channelAdd-'+ch.key+'" class="button text-button channel-add" onclick="event.preventDefault();event.stopPropagation();addEntry(\''+ch.key+'\',\''+ch.dn+'\')">'+iconHTML('plus')+'<span data-i18n="notif.add">'+esc(tr('notif.add'))+'</span></button></summary>'+
      entriesHtml+emptyHtml+'</details>';
  }).join('');
  document.getElementById('channels').innerHTML=ch_html;
  renderRules();
  renderTemplates();
  renderTestAvailability();
}

/* ============== load / save / test ============== */
function configFromResponse(data){
  return {
    enabled:data.enabled!==false,
    telegram_configs:data.telegram_configs||[], email_configs:data.email_configs||[],
    wecom_configs:data.wecom_configs||[], bark_configs:data.bark_configs||[], webhook_configs:data.webhook_configs||[],
    notification_rules:data.notification_rules||{}, notification_templates:data.notification_templates||{}
  };
}
function loadConfig(options){
  options=options||{};
  if(notifSaving && !options.afterSave) return Promise.resolve(false);
  var sequence=++notifLoadSequence,revision=options.revision==null?notifRevision:options.revision;
  notifLoading=true; notifStatusKey='';
  renderTestAvailability();
  return IPhoneBackupI18n.fetch('/api/notifications/config').then(function(response){
    return response.json().then(function(data){ if(response.ok===false||!data||data.error) throw new Error('load_failed'); return data; });
  }).then(function(data){
    if(sequence!==notifLoadSequence) return false;
    notifLoading=false; notifLoadFailed=false;
    // 保存或加载期间的新编辑属于新草稿，旧响应不得覆盖。未接纳响应不能标记已加载。
    if(revision!==notifRevision){ if(!notifLoaded) notifLoadFailed=true; renderTestAvailability(); return false; }
    cfg=configFromResponse(data);
    notifLoaded=true;
    clearNotifDirty(); render();
    return true;
  }).catch(function(){
    if(sequence!==notifLoadSequence) return false;
    // 已有配置基线时保留草稿和再次保存能力，确认成功前仍禁止测试。
    notifLoading=false; notifLoadFailed=true;
    renderTestAvailability(); toast(notifLoaded?'notif.confirmFailed':'notif.loadFailed',true);
    return false;
  });
}
function reloadConfig(){
  if(notifSaving) return Promise.resolve(false);
  if(notifDirty&&!confirm(tr('notif.reloadConfirm'))) return Promise.resolve(false);
  return loadConfig().then(function(applied){ if(applied){ notifStatusKey='action.reloadConfig.reloaded'; renderTestAvailability(); toast('action.reloadConfig.reloaded'); } return applied; });
}
function saveConfig(){
  if(notifSaving) return Promise.resolve(false);
  if(!notifLoaded||notifLoading){ toast(testBlockedReason(),true); return Promise.resolve(false); }
  var revision=notifRevision,body=JSON.stringify(cfg);
  notifSaving=true; notifLoadSequence++; notifStatusKey='';
  renderTestAvailability();
  return csrfFetch('/api/notifications/config',{method:'POST',headers:{'Content-Type':'application/json'},body:body}).then(function(response){
    return response.json().then(function(data){return {ok:response.ok!==false,data:data};});
  }).then(function(result){
    if(!result.ok||!result.data||result.data.error){ notifStatusKey='common.operationFailed'; toast(result.data||{message_code:'common.operationFailed'},true); return false; }
    return loadConfig({afterSave:true,revision:revision}).then(function(applied){ if(applied){ notifStatusKey='notif.saved'; toast('notif.saved'); } return applied; });
  }).catch(function(){ notifStatusKey='common.operationFailed'; toast('common.operationFailed',true); return false; }).finally(function(){ notifSaving=false; renderTestAvailability(); });
}
function testNotification(){
  var blocked=testBlockedReason();
  if(blocked){ renderTestAvailability(); toast(blocked,true); return Promise.resolve(false); }
  var mt=document.getElementById('testType').value;
  return csrfFetch('/api/notifications/test',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({message_type:mt})})
    .then(function(response){return response.json().then(function(data){return {ok:response.ok,data:data};});})
    .then(function(result){
      var data=result.data;
      if(data.error){ toast(data,true); return; }
      if(data.attempted===0){ toast('notif.testNoTargets',true); return; }
      if(data.succeeded>0 && data.failed>0){ toast('notif.testPartial',true,{succeeded:data.succeeded,failed:data.failed}); return; }
      if(result.ok && data.attempted>0 && data.succeeded===data.attempted && data.failed===0){ toast('notif.testSent'); return; }
      toast('notif.testFailed',true);
    }).catch(function(){ toast('notif.testFailed',true); });
}

// 与主界面使用同一容器断点；尺寸变化只切换布局，不重绘编辑中的草稿。
const notificationScreen=document.getElementById('sc');
if(notificationScreen){
  const updateNotificationLayout=function(){ notificationScreen.classList.toggle('dk',notificationScreen.clientWidth>=720); };
  updateNotificationLayout();
  new ResizeObserver(updateNotificationLayout).observe(notificationScreen);
  const notificationBody=document.querySelector('.bd'),notificationBar=document.querySelector('.nb');
  if(notificationBody&&notificationBar)notificationBody.addEventListener('scroll',function(){ notificationBar.classList.toggle('on',notificationBody.scrollTop>30); },{passive:true});
}

window.addEventListener('DOMContentLoaded', function(){ applyI18n(); renderTestAvailability(); loadConfig(); });
window.addEventListener('beforeunload', function(e){ if(notifDirty){ e.preventDefault(); e.returnValue=''; } });
