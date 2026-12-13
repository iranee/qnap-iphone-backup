// 主界面里的“通知设置”内页。表单结构和提交规则与独立通知页一致，外壳、返回和提示用主界面的。
const QUERY=new URL(import.meta.url).search;
const CHANNELS=[
  {key:'telegram_configs',type:'Telegram',title:'notif.tg',desc:'notif.tgDesc',icon:'telegram',dn:'telegram',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'bot_token',lbl:'notif.botToken',type:'password',ph:'123456:ABC…',secret:true},{k:'chat_id',lbl:'notif.chatId',type:'text',ph:'-100…'}]},
  {key:'email_configs',type:'Email',title:'notif.email',desc:'notif.emailDesc',icon:'mail',dn:'email',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'smtp_host',lbl:'notif.smtpHost',type:'text',ph:'smtp.gmail.com'},{k:'smtp_port',lbl:'notif.smtpPort',type:'number',ph:'587'},{k:'username',lbl:'notif.username',type:'text'},{k:'password',lbl:'notif.password',type:'password',secret:true},{k:'from',lbl:'notif.from',type:'text'},{k:'to',lbl:'notif.to',type:'text'}]},
  {key:'wecom_configs',type:'Wecom',title:'notif.wecom',desc:'notif.wecomDesc',icon:'message',dn:'wecom',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'webhook_url',lbl:'notif.url',type:'password',ph:'https://qyapi.weixin.qq.com/…',secret:true}]},
  {key:'bark_configs',type:'Bark',title:'notif.bark',desc:'notif.barkDesc',icon:'bell',dn:'bark',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'server_url',lbl:'notif.serverUrl',type:'text',ph:'https://api.day.app'},{k:'device_key',lbl:'notif.deviceKey',type:'password',ph:'your-device-key',secret:true}]},
  {key:'webhook_configs',type:'Webhook',title:'notif.webhook',desc:'notif.webhookDesc',icon:'webhook',dn:'webhook',
    fields:[{k:'name',lbl:'notif.configName',type:'text'},{k:'method',lbl:'notif.method',type:'text',ph:'POST'},{k:'url',lbl:'notif.url',type:'password',ph:'https://…',secret:true}]}
];
const EVENTS=[
  ['backup_start','notif.evtStart','play'],['backup_success','notif.evtSuccess','check-circle'],['backup_failed','notif.evtFailed','x-circle'],
  ['backup_check_attention','notif.evtCheck','info'],['backup_history_attention','notif.evtHistory','info'],
  ['device_online','notif.evtOnline','wifi'],['device_offline','notif.evtOffline','power'],['system_error','notif.evtError','alert']
];
const VARIABLES=['title','content','device_name','device_udid','timestamp','type','level','reason','diagnostics','execution_result','check_result','history_result'];
const SECRET_FIELDS=['bot_token','password','webhook_url','device_key','url'];
const ERROR_STATUS=['notif.loadFailed','notif.confirmFailed','common.operationFailed'];
const html=value=>String(value??'').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
const sprite=name=>`<svg class="ui-icon" aria-hidden="true"><use href="/static/images/ui-icons.svg#icon-${name}"></use></svg>`;
const blank=()=>({enabled:true,telegram_configs:[],email_configs:[],wecom_configs:[],bark_configs:[],webhook_configs:[],notification_rules:{},notification_templates:{}});
const fromResponse=data=>({
  enabled:data.enabled!==false,
  telegram_configs:data.telegram_configs||[],email_configs:data.email_configs||[],wecom_configs:data.wecom_configs||[],
  bark_configs:data.bark_configs||[],webhook_configs:data.webhook_configs||[],
  notification_rules:data.notification_rules||{},notification_templates:data.notification_templates||{}
});

let assets;
function loadAssets(){
  return assets||=(async()=>{
    const waits=[];
    if(!document.querySelector('link[data-notifications-style]')){
      const link=document.createElement('link');
      link.rel='stylesheet';link.dataset.notificationsStyle='';link.href='/static/css/notifications.css'+QUERY;
      waits.push(new Promise((done,failed)=>{link.onload=done;link.onerror=()=>failed(new Error('stylesheet'))}));
      document.head.append(link);
    }
    // 通知文案在公共词条里，按独立通知页的顺序加载
    for(const source of ['/static/js/common-i18n.js','/static/ui-messages.js','/static/api-messages.js']){
      await new Promise((done,failed)=>{
        const script=document.createElement('script');
        script.src=source+QUERY;script.onload=done;script.onerror=()=>{script.remove();failed(new Error('script'))};
        document.head.append(script);
      });
    }
    await Promise.all(waits);
    window.IPhoneBackupI18n.register({
      en:{'notif.discard':'Discard changes','notif.leaveConfirm':'Discard unsaved changes?'},
      'zh-CN':{'notif.discard':'放弃修改','notif.leaveConfirm':'要放弃未保存的修改吗？'}
    });
  })().catch(error=>{assets=null;document.querySelector('link[data-notifications-style]')?.remove();throw error});
}

export function installNotifications(ctx){
  const {P,A,OPEN,t,T,ic,note,waiting,go,back,toast,asheet,alertx,run,csrf}=ctx;
  const tr=(key,params)=>window.IPhoneBackupI18n.t(key,params);
  let cfg=blank(),dirty=false,loaded=false,loading=false,saving=false,loadFailed=false,revision=0,sequence=0,statusKey='';
  let ready=false,booting=false,assetsFailed=false,root=null,navSlot=null,lastTop=0,testType='backup_start';
  const open={};

  const q=selector=>root?.querySelector(selector);
  const done=key=>toast(`${ic('ok',18)}${html(tr(key))}`);
  const warn=text=>alertx(t('操作没有完成'),text,[[t('好')]]);
  const names=()=>CHANNELS.flatMap(ch=>(cfg[ch.key]||[]).filter(e=>e.name).map(e=>ch.type+'_'+e.name));
  const target=(key,entry)=>{const ch=CHANNELS.find(x=>x.key===key);return ch&&entry?ch.type+'_'+entry.name:''};
  const enabled=name=>CHANNELS.some(ch=>(cfg[ch.key]||[]).some(e=>target(ch.key,e)===name&&e.enabled));
  function retarget(from,to){
    for(const event of Object.keys(cfg.notification_rules)){
      const list=cfg.notification_rules[event]||[];
      cfg.notification_rules[event]=[...new Set(list.map(name=>name===from?to:name).filter(name=>name!==null))];
    }
  }
  function blocked(){
    if(saving)return 'notif.saving';
    if(loading)return 'notif.loading';
    if(!loaded)return loadFailed?'notif.loadFailed':'notif.loading';
    if(loadFailed)return 'notif.confirmFailed';
    if(dirty)return 'notif.saveBeforeTest';
    return '';
  }
  async function request(url,options={}){
    const token=csrf()||document.querySelector('meta[name="iphonebackup-csrf"]')?.content||'';
    const response=await window.IPhoneBackupI18n.fetch(url,{...options,headers:{'X-IPhoneBackup-CSRF':token,...options.headers}});
    if(response.status===401){location.assign('/login');throw new Error('unauthenticated')}
    return response;
  }

  const rulesHTML=()=>{
    const all=names();
    return EVENTS.map(([rk,label,icon])=>{
      const selected=cfg.notification_rules[rk]||[];
      const chips=all.length?all.map((name,i)=>{
        const on=enabled(name),text=name+(on?'':' · '+tr('notif.channelPaused'));
        return `<button type="button" id="rule-${rk}-${i}" class="rule-chip${on?'':' channel-paused'}" title="${html(text)}" aria-pressed="${selected.includes(name)}" data-n="rule" data-rk="${rk}" data-name="${html(name)}"><span class="rule-check" aria-hidden="true">${sprite('check')}</span><span class="rule-label">${html(text)}</span></button>`;
      }).join(''):`<span class="rule-empty">${html(tr('notif.none'))}</span>`;
      return `<div class="rule-row" role="group" aria-labelledby="ruleTitle-${rk}"><div class="rule-title" id="ruleTitle-${rk}">${sprite(icon)}<span>${html(tr(label))}</span></div><div class="rule-chips">${chips}</div></div>`;
    }).join('');
  };
  const templatesHTML=()=>EVENTS.map(([rk,label])=>`<div class="template-row"><label class="field-label" for="template-${rk}">${html(tr(label))}</label><textarea id="template-${rk}" class="iphonebackup-in" rows="3" data-template="${rk}">${html(cfg.notification_templates[rk]||'')}</textarea></div>`).join('');
  const channelsHTML=()=>CHANNELS.map(ch=>{
    const entries=cfg[ch.key]||[];
    const list=entries.map((entry,i)=>{
      const fields=ch.fields.map(field=>{
        const id=`channelField-${ch.key}-${i}-${field.k}`,hint=field.secret&&entry.configured?tr('action.render.configuredLeaveBlankToKeep'):field.ph||'';
        return `<div class="channel-field"><label class="field-label" for="${id}">${html(tr(field.lbl))}</label><input id="${id}" type="${field.type}" value="${html(entry[field.k])}" placeholder="${html(hint)}"${field.secret?' autocomplete="new-password"':''} data-field="${field.k}" data-k="${ch.key}" data-i="${i}" class="iphonebackup-in"></div>`;
      }).join('');
      const clear=entry.configured?`<button type="button" class="button text-button danger-button" data-n="clear" data-k="${ch.key}" data-i="${i}">${html(tr('action.render.clearSecret'))}</button>`:'';
      return `<div class="channel-entry"><div class="entry-header"><span id="channelTitle-${ch.key}-${i}" class="entry-title">${html(tr(ch.title)+' · '+(entry.name||'#'+(i+1)))}</span><div class="entry-actions">${clear}<button type="button" id="channelToggle-${ch.key}-${i}" class="sw${entry.enabled?' on':''}" role="switch" aria-checked="${!!entry.enabled}" aria-label="${html(tr('notif.enableChannel'))}" data-n="toggle" data-k="${ch.key}" data-i="${i}"></button><button type="button" class="button text-button danger-button icon-button" aria-label="${html(tr('notif.deleteChannel'))}" data-n="remove" data-k="${ch.key}" data-i="${i}">${sprite('trash')}</button></div></div><div class="channel-fields">${fields}</div></div>`;
    }).join('');
    const empty=entries.length?'':`<div class="channel-empty">${html(tr('action.render.noneYetTapAdd'))}</div>`;
    return `<details id="channelGroup-${ch.key}" class="gp channel-group" data-open="${ch.key}"${open[ch.key]?' open':''}><summary class="channel-summary"><span class="ri channel-icon channel-icon--${ch.dn}">${sprite(ch.icon)}</span><span class="channel-copy"><span class="row-title">${html(tr(ch.title))}</span><span class="field-help channel-description">${html(tr(ch.desc))}</span></span><button type="button" id="channelAdd-${ch.key}" class="button text-button channel-add" data-n="add" data-k="${ch.key}">${sprite('plus')}<span>${html(tr('notif.add'))}</span></button></summary>${list}${empty}</details>`;
  }).join('');
  const formHTML=()=>`<p class="section-description notif-intro">${html(tr('notif.subtitle'))}</p>
<div class="notification-status"><span id="notifDirty" class="dirty-hint hidden" role="status" aria-live="polite">${html(tr('notif.unsaved'))}</span><span id="notifStatus" role="status" aria-live="polite" tabindex="-1"></span><span id="notifStatusDetail" class="status-detail" role="tooltip" hidden></span></div>
<fieldset id="notifSettings">
<div class="gp master-group"><div class="rw master-row"><div class="rx"><label for="masterToggle" class="row-title">${html(tr('notif.masterTitle'))}</label><p class="field-help">${html(tr('notif.masterBody'))}</p></div><button type="button" id="masterToggle" class="sw${cfg.enabled?' on':''}" role="switch" aria-checked="${!!cfg.enabled}" aria-label="${html(tr('notif.masterTitle'))}" data-n="master"></button></div></div>
<div id="channelsArea">
<section class="settings-section" aria-labelledby="channelsTitle"><h2 id="channelsTitle" class="section-title">${html(tr('notif.channelsTitle'))}</h2><div id="channels">${channelsHTML()}</div></section>
<section class="settings-section" aria-labelledby="rulesTitle"><h2 id="rulesTitle" class="section-title">${html(tr('notif.rulesTitle'))}</h2><p class="section-description">${html(tr('notif.rulesBody'))}</p><div id="rules" class="gp">${rulesHTML()}</div></section>
<details class="gp templates-group" data-open="templates"${open.templates?' open':''}><summary class="templates-summary"><span><span class="row-title">${html(tr('notif.templatesTitle'))}</span><span class="field-help">${html(tr('notif.templatesBody'))}</span></span></summary><div class="template-variables">${VARIABLES.map(name=>`<code>\${${name}}</code>`).join('')}</div><div id="templates">${templatesHTML()}</div></details>
<section class="settings-section" aria-labelledby="testTitle"><h2 id="testTitle" class="section-title">${html(tr('notif.testTitle'))}</h2><p class="section-description">${html(tr('notif.testUsesSaved'))}</p><div class="gp test-group"><div class="test-actions"><select id="testType" class="iphonebackup-in" aria-labelledby="testTitle">${EVENTS.map(([rk,label])=>`<option value="${rk}"${rk===testType?' selected':''}>${html(tr(label))}</option>`).join('')}</select><button type="button" id="notifTestBtn" class="bt" aria-describedby="notifTestHint" data-n="test">${sprite('send')}<span>${html(tr('notif.test'))}</span></button></div><p id="notifTestHint" class="field-help" role="status" aria-live="polite"></p></div></section>
</div>
</fieldset>
<div class="bottom-actions"><span id="notifBottomDirty" class="dirty-hint hidden">${html(tr('notif.unsaved'))}</span><button type="button" id="notifBottomSaveBtn" class="bt" data-n="save"><span></span></button></div>
<button type="button" id="notifReloadBtn" class="button text-button notif-reload" data-n="reload">${sprite('refresh')}<span>${html(tr('notif.reload'))}</span></button>`;

  // 重绘前记下展开状态，重绘不折叠正在编辑的渠道
  function keepOpen(){root?.querySelectorAll('details[data-open]').forEach(group=>{open[group.dataset.open]=group.open})}
  function sync(){
    if(!root||!ready||!loaded)return;
    const reason=blocked(),key=(reason==='notif.saveBeforeTest'?'':reason)||statusKey,error=ERROR_STATUS.includes(key);
    const settings=q('#notifSettings'),test=q('#notifTestBtn'),hint=q('#notifTestHint'),reload=q('#notifReloadBtn'),status=q('#notifStatus'),detail=q('#notifStatusDetail');
    if(settings)settings.disabled=!loaded;
    if(test)test.disabled=!!reason;
    if(hint){hint.textContent=reason?tr(reason):'';hint.title=hint.textContent}
    for(const button of [navSlot?.querySelector('.notif-nav-save'),q('#notifBottomSaveBtn')]){
      if(!button)continue;
      button.disabled=saving||loading||!loaded;button.classList.toggle('save-dirty',dirty);
      (button.querySelector('span')||button).textContent=tr(saving?'notif.saving':'notif.save');
    }
    if(reload)reload.disabled=saving||loading;
    if(status){
      status.textContent=key?tr(key):'';status.title=status.textContent;status.hidden=!key;
      status.classList.toggle('is-error',error);status.tabIndex=error?0:-1;
      if(error)status.setAttribute('aria-describedby','notifStatusDetail');else status.removeAttribute('aria-describedby');
    }
    if(detail){detail.textContent=error?tr(key):'';detail.hidden=!error}
    q('#notifDirty')?.classList.toggle('hidden',!dirty||!!key);
    q('#notifBottomDirty')?.classList.toggle('hidden',!dirty);
  }
  function paint(){
    if(!root)return;
    const body=root.closest('.bd'),top=body?.scrollTop||0;
    if(!ready||!loaded){
      const failed=ready?loadFailed&&!loading:assetsFailed;
      if(navSlot)navSlot.innerHTML='';
      root.innerHTML=failed?note(T('暂时读不到数据'),T('请稍后重试。'),`<button type="button" class="bt" data-n="retry">${T('重试')}</button>`):waiting(T('正在读取…'));
      return;
    }
    keepOpen();
    root.innerHTML=formHTML();
    if(navSlot){
      navSlot.innerHTML='<button type="button" class="bb notif-nav-save"></button>';
      navSlot.firstChild.onclick=()=>run(save);
    }
    sync();
    if(body)body.scrollTop=top;
  }
  function paintChannels(){keepOpen();const box=q('#channels');if(box)box.innerHTML=channelsHTML();paintRules();sync()}
  function paintRules(){const box=q('#rules');if(box)box.innerHTML=rulesHTML()}
  function markDirty(){revision++;dirty=true;statusKey='';sync()}

  async function load({afterSave=false,basis=revision,quiet=false}={}){
    if(saving&&!afterSave)return false;
    const turn=++sequence;
    loading=true;statusKey='';
    if(loaded)sync();else paint();
    try{
      const response=await request('/api/notifications/config'),data=await response.json();
      if(!response.ok||!data||data.error)throw new Error('load_failed');
      if(turn!==sequence)return false;
      loading=false;loadFailed=false;
      // 加载或保存期间的新编辑属于新草稿，旧响应不覆盖
      if(basis!==revision){sync();return false}
      cfg=fromResponse(data);loaded=true;dirty=false;
      paint();
      return true;
    }catch{
      if(turn!==sequence)return false;
      loading=false;loadFailed=true;
      if(!loaded)paint();
      else{sync();if(!quiet)warn(tr('notif.confirmFailed'))}
      return false;
    }
  }
  function ensure(){
    if(ready){if(!loaded&&!loading)load();return}
    if(booting)return;
    booting=true;assetsFailed=false;paint();
    loadAssets().then(()=>{ready=true;booting=false;return load()},()=>{booting=false;assetsFailed=true;paint()});
  }
  async function save(){
    if(saving||!loaded||loading)return false;
    const basis=revision,body=JSON.stringify(cfg);
    saving=true;sequence++;statusKey='';sync();
    try{
      const response=await request('/api/notifications/config',{method:'POST',headers:{'Content-Type':'application/json'},body}),data=await response.json();
      if(!response.ok||!data||data.error){
        statusKey='common.operationFailed';
        warn(window.IPhoneBackupI18n.message(data||{message_code:'common.operationFailed'},'common.operationFailed'));
        return false;
      }
      const applied=await load({afterSave:true,basis});
      if(applied){statusKey='notif.saved';done('notif.saved')}
      return applied;
    }catch{
      statusKey='common.operationFailed';warn(tr('common.operationFailed'));
      return false;
    }finally{saving=false;sync()}
  }
  async function reload(){
    if(saving)return false;
    const applied=await load();
    if(applied){statusKey='action.reloadConfig.reloaded';sync();done('action.reloadConfig.reloaded')}
    return applied;
  }
  async function test(){
    if(blocked())return sync();
    const button=q('#notifTestBtn');
    if(button)button.disabled=true;
    try{
      const response=await request('/api/notifications/test',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({message_type:testType})}),data=await response.json();
      if(data.error)warn(window.IPhoneBackupI18n.message(data,'common.operationFailed'));
      else if(data.attempted===0)warn(tr('notif.testNoTargets'));
      else if(data.succeeded>0&&data.failed>0){
        const number=new Intl.NumberFormat(window.IPhoneBackupI18n.getLocale());
        warn(tr('notif.testPartial',{succeeded:number.format(data.succeeded),failed:number.format(data.failed)}));
      }else if(response.ok&&data.attempted>0&&data.succeeded===data.attempted&&data.failed===0)done('notif.testSent');
      else warn(tr('notif.testFailed'));
    }catch{warn(tr('notif.testFailed'))}
    finally{sync()}
  }

  function addEntry(key){
    const ch=CHANNELS.find(x=>x.key===key);if(!ch)return;
    cfg[key]=[...(cfg[key]||[]),{name:ch.dn,enabled:true}];
    open[key]=true;markDirty();paintChannels();
    const group=q('#channelGroup-'+key);if(group)group.open=true;
    q(`#channelField-${key}-${cfg[key].length-1}-name`)?.focus();
  }
  function removeEntry(key,i){
    const entry=cfg[key]?.[i];if(!entry)return;
    asheet(tr('notif.removeConfirm'),[[tr('notif.remove'),()=>{
      if(cfg[key]?.[i]!==entry)return;
      retarget(target(key,entry),null);
      cfg[key]=cfg[key].filter((_,index)=>index!==i);
      markDirty();paintChannels();
    },true]]);
  }
  function toggleEntry(key,i){
    cfg[key]=cfg[key].map((entry,index)=>index===i?{...entry,enabled:!entry.enabled}:entry);
    markDirty();
    const button=q(`#channelToggle-${key}-${i}`);
    if(button){button.setAttribute('aria-checked',String(!!cfg[key][i].enabled));button.classList.toggle('on',!!cfg[key][i].enabled)}
    paintRules();
  }
  function clearSecret(key,i){
    const entry=cfg[key]?.[i];if(!entry)return;
    retarget(target(key,entry),null);
    entry.clear_secret=true;entry.replace_secret=false;entry.enabled=false;
    for(const name of SECRET_FIELDS)if(name in entry)entry[name]='';
    entry.configured=false;
    markDirty();paintChannels();
  }
  function setField(key,i,name,value){
    const entry=cfg[key]?.[i],ch=CHANNELS.find(x=>x.key===key);if(!entry||!ch)return;
    const before=target(key,entry);
    entry[name]=name==='smtp_port'?parseInt(value)||0:value;
    if(name==='name')retarget(before,target(key,entry));
    if(ch.fields.find(field=>field.k===name)?.secret){entry.replace_secret=value!=='';entry.clear_secret=false}
    markDirty();
    if(name==='name'){
      const title=q(`#channelTitle-${key}-${i}`);
      if(title)title.textContent=tr(ch.title)+' · '+(entry.name||'#'+(i+1));
      paintRules();
    }
  }
  function toggleRule(rk,name){
    const list=cfg.notification_rules[rk]||[];
    cfg.notification_rules[rk]=list.includes(name)?list.filter(item=>item!==name):[...list,name];
    markDirty();paintRules();
    q(`#rule-${rk}-${names().indexOf(name)}`)?.focus();
  }
  function onClick(event){
    const x=event.target.closest('[data-n]');
    if(!x||x.disabled||!root?.contains(x))return;
    const {n,k}=x.dataset,i=Number(x.dataset.i);
    if(n==='retry'){assetsFailed=false;loadFailed=false;paint();return ensure()}
    if(n==='add'){event.preventDefault();event.stopPropagation();return addEntry(k)}
    if(n==='master'){cfg.enabled=!cfg.enabled;markDirty();x.setAttribute('aria-checked',String(cfg.enabled));x.classList.toggle('on',cfg.enabled);return}
    if(n==='toggle')return toggleEntry(k,i);
    if(n==='remove')return removeEntry(k,i);
    if(n==='clear')return clearSecret(k,i);
    if(n==='rule')return toggleRule(x.dataset.rk,x.dataset.name);
    if(n==='save')return run(save);
    if(n==='test')return run(test);
    if(n==='reload'){
      if(dirty)return asheet(tr('notif.reloadConfirm'),[[tr('notif.reload'),()=>run(reload),true]]);
      return run(reload);
    }
  }
  function onInput(event){
    const x=event.target;
    if(x.dataset.field)setField(x.dataset.k,Number(x.dataset.i),x.dataset.field,x.value);
    else if(x.dataset.template){cfg.notification_templates[x.dataset.template]=x.value;markDirty()}
    else if(x.id==='testType')testType=x.value;
  }
  function wire(page){
    keepOpen();
    root=page.querySelector('.notif-view');navSlot=page.querySelector('.nb .r');
    const leave=page.querySelector('.nb .bb'),body=page.querySelector('.bd');
    if(leave)leave.dataset.a='notifleave';
    root.addEventListener('click',onClick);
    root.addEventListener('input',onInput);
    paint();
    body.scrollTop=lastTop;
    body.addEventListener('scroll',()=>{lastTop=body.scrollTop},{passive:true});
    if(!assetsFailed&&!(ready&&loadFailed))ensure();
  }

  P.notifications=()=>[t('通知设置'),'<div class="notifications-page notif-view"></div>',{back:t('系统设置'),wire}];
  OPEN.notifications=()=>{
    lastTop=0;
    if(!dirty){assetsFailed=false;if(!loaded)loadFailed=false}
    go('notifications');
    if(ready&&loaded&&!dirty&&!loading&&!saving)return load({quiet:true});
  };
  A.notifleave=()=>{
    if(saving)return toast(html(tr('notif.saving')));
    if(!dirty)return back();
    asheet(tr('notif.leaveConfirm'),[[tr('notif.discard'),()=>{
      if(saving)return toast(html(tr('notif.saving')));
      sequence++;revision++;cfg=blank();dirty=false;loaded=false;loading=false;loadFailed=false;statusKey='';
      back();
    },true]]);
  };
  window.addEventListener('beforeunload',event=>{if(dirty){event.preventDefault();event.returnValue=''}});
}
