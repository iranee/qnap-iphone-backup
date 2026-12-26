import {active} from './ui.js?v=1.3.0-20261224-native-1';
import {canCancelTask} from './backup-model.js?v=1.3.0-20261224-native-1';
import {backupCancelWarning} from './backup-handoff.js?v=1.3.0-20261224-native-1';
import {canPairNative,canRetryWireless,nativePairingPresentation,wifiPresentation} from './connections.js?v=1.3.0-20261224-native-1';
import {isIdentityError} from './identity-error.js?v=1.3.0-20261224-native-1';
import {policyProgressBrief,sealingProgressBrief,sealingStep,sealingLead} from './task-view.js?v=1.3.0-20261224-native-1';
import {CONNECTION_MODES,connectionModeValue,connectionModeLabel} from './settings-view.js?v=1.3.0-20261224-native-1';

// Renderers are read-only. Call refreshPolicy after loading settings/applying a
// policy; use policyState().disabled for both keep and mode admission/rendering.
export function installWorkflow(ctx){
  const {S,P,A,OPEN,enc,esc,t,T,row,grp,note,meter,cur,cfg,go,draw,toast,sheet,shut,fail,api,mutate}=ctx;
  const pending=new Map(),holds=new Map(),policies=new Map(),connections=new Map(),settingsReads=new Map();
  const timers=new Set();let epoch=0,disposed=false,policyTimer=null,sealingTimer=null;
  const errorText=e=>e?.code==='aborted'?t('请求超时，请重新读取状态；不要重复提交操作。'):e?.message||t('请稍后重试。');
  const path=id=>`devices/${enc(id)}`;
  const device=id=>S.devices.find(d=>d.id===id);
  const selected=id=>id===S.dev;
  const generation=()=>typeof ctx.identityGeneration==='function'?ctx.identityGeneration():S.identityGeneration;
  const identity=()=>{const user=S.user,id=user?.id,gen=generation(),token=epoch;return ()=>!disposed&&!!user&&S.user===user&&S.user?.id===id&&generation()===gen&&epoch===token};
  const visible=(same,view)=>same()&&S.dev===view;
  // 与后端一致：整理保存在排队、进行、暂停中、丢弃中时设备算忙。已暂停、失败、数据可疑不算在跑。
  const sealingRunning=['queued','running','stopping','discarding'];
  const isBusy=id=>S.busy===true||S.tasks.some(k=>k.deviceId===id&&active(k))||device(id)?.backingUp===true||device(id)?.native?.backing_up===true||sealingRunning.includes(device(id)?.sealing?.state);
  const pendingFor=id=>[...pending.keys()].some(k=>k.endsWith(':'+id));
  const execute=fn=>{const same=identity();return Promise.resolve().then(fn).catch(e=>{if(!same())return;if(isIdentityError(e))reset();fail(e)})};
  const button=(action,label,enabled=true)=>`<button type="button" class="bt g" data-a="${esc(action)}"${enabled?'':' disabled'}>${T(label)}</button>`;
  const later=(fn,ms)=>{const timer=setTimeout(()=>{timers.delete(timer);void execute(fn)},ms);timers.add(timer);return timer};
  const cancelTimer=timer=>{clearTimeout(timer);timers.delete(timer)};
  const repaint=()=>{if(!disposed)draw()};
  const remember=task=>{
    if(ctx.taskUpdated)ctx.taskUpdated(task);
    else {const i=S.tasks.findIndex(k=>k.id===task.id);if(i<0)S.tasks.unshift(task);else S.tasks[i]=task}
  };
  async function readDevice(id,same){
    const result=await api('devices');
    if(!same())return null;
    if(!Array.isArray(result?.items))throw new Error(t('无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。'));
    const fresh=result.items.find(d=>d.id===id),index=S.devices.findIndex(d=>d.id===id);
    if(fresh){if(index<0)S.devices.push(fresh);else S.devices[index]=fresh}
    else if(index>=0)S.devices.splice(index,1);
    holds.delete(id);return fresh||null;
  }
  async function readTasks(same){
    const result=await api('tasks/live');if(!same())return;
    if(!Array.isArray(result?.items))throw new Error(t('无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。'));
    result.items.forEach(remember);
  }
  async function readSettings(id,same){
    const request={};settingsReads.set(id,request);
    const value=await api(`${path(id)}/settings`);if(!same())return null;
    if(selected(id)&&settingsReads.get(id)===request){S.set=value;S.setDev=id}return value;
  }
  function holdSnapshot(id,result){
    if(typeof result?.auto_backup_hold!=='boolean'||typeof result.auto_backup_hold_version!=='string')return;
    const d=device(id);if(!d)return;
    holds.set(id,{...d,autoBackupHold:result.auto_backup_hold,autoBackupHoldVersion:result.auto_backup_hold_version,
      autoBackupHoldPersistence:result.auto_backup_hold_persistence,backupJobId:result.backup_job_id||d.backupJobId,
      native:{...d.native,backup_state:result.backup_state??d.native?.backup_state},workflowUnverified:true,workflowObserved:d});
  }
  // Main overview polling also replaces device snapshots. A new real snapshot
  // supersedes fallback response evidence without a renderer issuing a GET.
  const holdDevice=d=>{const observed=holds.get(d?.id);return observed?.workflowObserved===d?observed:d};
  function holdActions(d,tasks=S.tasks){
    d=holdDevice(d);if(!d?.native||d.autoBackupHold!==true)return null;
    const version=typeof d.autoBackupHoldVersion==='string'&&d.autoBackupHoldVersion.trim()?d.autoBackupHoldVersion:'';
    const finished=['stopped','succeeded','failed','interrupted'].includes(d.native.backup_state);
    const stopping=d.native.backup_state==='stopping'||!finished&&tasks.some(k=>k.deviceId===d.id&&k.id===d.backupJobId&&k.state==='cancelling');
    return {version,stopping,resume:!!version&&!stopping&&d.autoBackupHoldPersistence!=='pending',retry:!!version&&d.autoBackupHoldPersistence==='error'};
  }
  function holdStatus(d=cur(),tasks=S.tasks){
    d=holdDevice(d);const controls=holdActions(d,tasks);if(!controls)return '';
    const persistence=d.autoBackupHoldPersistence,busy=pendingFor(d.id),target=`${d.id}:${enc(controls.version)}`;
    const info=persistence==='error'?'暂缓设置未可靠保存，重启后可能失效。请重试保存。':persistence==='pending'?'正在保存暂缓设置，请稍候。':persistence!=='saved'?'暂缓设置的保存状态尚未确认，请刷新后核实。':'';
    return `<section class="workflow-status" role="status" aria-live="polite">${note(T('自动备份已暂缓'),T('解除后按原计划条件执行，不会续传或立即开始备份。')+(info?'<br>'+T(info):'')+(!controls.version?'<br>'+T('缺少暂缓状态标识，请刷新后重试。'):controls.stopping?'<br>'+T('任务正在停止，请结束后再解除暂缓。'):'')+(d.workflowUnverified?'<br>'+T('设备状态重读失败，以下保留停止响应中的暂缓状态。'):'')+`<div class="workflow-actions">${button('backupResume:'+target,'解除自动备份暂缓',!busy&&controls.resume)}${persistence==='error'?button('holdRetry:'+target,'重试保存',!busy&&controls.retry):''}${button('holdRefresh:'+d.id,'重新读取状态',!busy)}</div>`)}</section>`;
  }
  // Single confirmation implementation: fixed footer, scrollable content and
  // identity/device guards before AND after every awaited read/write.
  function confirm({id,title,detail,label,danger=false,dismissWhileBusy=false,check,action}){
    const same=identity(),view=S.dev,key='confirm:'+id;if(!same()||pendingFor(id))return;
    const d=device(id);if(!d)return;
    const s=sheet(`<header class="workflow-head"><h3>${esc(title)}</h3><p>${esc(d.name||d.id)}</p></header><div class="workflow-body">${detail}<p class="er" role="alert" data-error hidden></p></div><footer class="workflow-footer"><button type="button" class="bt g" data-close>${T('取消')}</button><button type="button" class="bt${danger?' d':''}" data-confirm>${esc(label)}</button></footer>`,'workflow-sheet');
    const yes=s.querySelector('[data-confirm]'),close=s.querySelector('[data-close]'),error=s.querySelector('[data-error]');let busy=false,finished=false;
    const present=()=>!finished&&visible(same,view)&&s.isConnected&&!s.classList.contains('off');
    // Leaving a pairing confirmation only closes the UI. Keep pending until the
    // in-flight action settles; the accepted device-state poll owns admission.
    if(dismissWhileBusy)close.textContent=t('返回');
    const dismiss=()=>{if(busy&&!dismissWhileBusy)return;finished=true;shut(s)};
    close.onclick=dismiss;s.querySelector('.bk').onclick=dismiss;
    s.onkeydown=e=>{if(e.key==='Escape'){e.preventDefault();dismiss()}};
    yes.onclick=async()=>{
      if(busy||finished||!present()||pendingFor(id))return;
      busy=true;pending.set(key,s);yes.disabled=true;close.disabled=!dismissWhileBusy;error.hidden=true;repaint();
      try{
        if(!device(id)||check&&!check())throw new Error(t('设备或登录身份已变化，请关闭窗口后重新操作。'));
        await action({same,current:()=>present()&&!!device(id),show:text=>{if(present()){error.textContent=text;error.hidden=false}},close:()=>{if(present()){finished=true;shut(s)}}});
      }catch(e){
        if(!same())return;
        if(isIdentityError(e)){reset();fail(e);return}
        if(present()){error.textContent=errorText(e);error.hidden=false}
      }finally{
        if(pending.get(key)===s)pending.delete(key);busy=false;
        if(present()&&!finished){yes.disabled=close.disabled=false}repaint();
      }
    };
    yes.focus?.();return s;
  }
  A.cancelManagedTask=id=>{
    const task=S.tasks.find(k=>k.id===id);if(!task||!canCancelTask(task))return;
    if(task.kind!=='backup')return (ctx.cancelTask||ctx.taskCancel)?.(id);
    const idDevice=task.deviceId,view=S.dev,warning=backupCancelWarning(task)||'',origin=typeof task.source==='string'?task.source:typeof task.native?.source==='string'?task.native.source:'';
    return confirm({id:idDevice,title:t('停止备份并暂缓自动备份？'),label:t('停止并暂缓'),danger:true,
      detail:`<p>${T('只停止当前任务，并暂缓这台设备后续的自动备份；不会取消其他设备的任务。')}</p><p>${esc(warning)}</p>${grp([row(T('备份'),{v:esc(task.deviceName||device(idDevice)?.name||'')}),...(origin?[row(T('备份来源'),{v:esc(origin)})]:[]),...(cfg()?.storage&&selected(idDevice)?[row(T('保存位置'),{v:esc(cfg().storage.displayLabel||cfg().storage.nativePath),c:'two'})]:[])])}`,
      check:()=>canCancelTask(S.tasks.find(k=>k.id===id)),action:async box=>{
        const fresh=await api(`tasks/${enc(id)}`);if(!box.current())return;
        if(fresh.id!==id||fresh.deviceId!==idDevice||fresh.kind!=='backup'||!canCancelTask(fresh)||backupCancelWarning(fresh)!==backupCancelWarning(task))throw new Error(t('设备或登录身份已变化，请关闭窗口后重新操作。'));
        remember(fresh);let accepted=false,partial=false,result;
        try{
          result=await mutate(`tasks/${enc(id)}/cancel`,{});
          if(!box.same())return;
          if(result?.backup_job_id!==id||result.auto_backup_hold!==true)throw new Error(t('无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。'));
          accepted=true;
        }catch(e){
          if(!box.same())return;if(isIdentityError(e))throw e;
          result=e.details;
          partial=e.status===500&&e.code==='api.backup_hold_save_failed'&&result?.backup_job_id===id&&result.auto_backup_hold===true&&result.auto_backup_hold_persistence==='error';
          if(!partial)throw e;accepted=true;
        }
        if(!accepted||!box.same())return;
        holdSnapshot(idDevice,result);
        if(box.current()){box.close();toast(T(partial?'停止请求已接受，但暂缓设置未可靠保存；重启后可能失效，请重试保存。':'取消请求已提交。'),8000)}
        // Refresh failures cannot turn an accepted stop into a failed stop or
        // hide its hold retry. Keep the bound response until a real re-read.
        try{await readDevice(idDevice,box.same);await readTasks(box.same)}
        catch(e){if(isIdentityError(e))throw e;if(visible(box.same,view))toast(T('停止请求已接受，设备状态尚未重读成功；请重新读取状态。'),8000)}
        if(box.same())repaint();
      }});
  };
  const holdTarget=value=>{const at=value.indexOf(':');return {id:at<0?value:value.slice(0,at),version:at<0?holdActions(device(value))?.version:decodeURIComponent(value.slice(at+1))}};
  function submitHold(value,action){
    const {id,version}=holdTarget(value),d=device(id),controls=holdActions(d);
    if(!selected(id)||!controls||!version||controls.version!==version||!controls[action])return;
    const resume=action==='resume';
    return confirm({id,title:t(resume?'解除自动备份暂缓':'重试保存'),label:t(resume?'解除自动备份暂缓':'重试保存'),
      detail:`<p>${T(resume?'解除后按原计划条件执行，不会续传或立即开始备份。':'暂缓设置未可靠保存，重启后可能失效。请重试保存。')}</p>`,
      check:()=>selected(id)&&holdActions(device(id))?.version===version,action:async box=>{
        await readDevice(id,box.same);await readTasks(box.same);if(!box.current())return;
        const fresh=holdActions(device(id));if(!fresh||fresh.version!==version||!fresh[action])throw new Error(t('暂缓状态已变化，请刷新后重试。'));
        let accepted=false;
        try{
          const result=await mutate(`${path(id)}/${resume?'resume':'hold-retry'}`,{holdVersion:version});if(!box.same())return;
          if(result.auto_backup_hold_version!==version||result.auto_backup_hold_persistence!=='saved'||result.auto_backup_hold!==!resume)throw new Error(t('暂缓设置的保存状态尚未确认，请刷新后核实。'));
          holdSnapshot(id,result);accepted=true;
          if(box.current()){box.close();toast(T(resume?'已解除自动备份暂缓，后续按原计划条件执行。':'自动备份暂缓状态已保存。'))}
        }catch(e){if(box.same()&&!isIdentityError(e))holdSnapshot(id,e.details);throw e}
        finally{
          if(box.same())try{await readDevice(id,box.same)}catch(e){if(isIdentityError(e))throw e;if(accepted&&box.current())box.show(t('设备状态重读失败，以下保留停止响应中的暂缓状态。'))}
          if(box.same())repaint();
        }
      }});
  }
  A.backupResume=value=>submitHold(value,'resume');A.holdRetry=value=>submitHold(value,'retry');
  A.holdRefresh=id=>execute(async()=>{const same=identity();if(!same()||!selected(id))return;await readDevice(id,same);await readTasks(same);if(same())repaint()});

  function policyState(id=S.dev){
    const value=policies.get(id),data=value?.data,operation=data?.policy_operation||{};
    const pendingPolicy=selected(id)&&cfg()?.native?.historyPolicyPending===true||operation.cleanup_state==='pending'||data?.can_retry_policy===true||operation.state==='running';
    const busy=(!data&&value?.reading===true)||pendingFor(id)||data?.busy===true||isBusy(id);
    return {busy,pending:!!pendingPolicy,disabled:!data||!!value?.error||busy||!!pendingPolicy||data.can_edit_policy!==true,data:data||null};
  }
  function policyStatus(id=S.dev){
    if(!id)return '';
    const value=policies.get(id),data=value?.data,operation=data?.policy_operation||{},state=policyState(id);
    const messages={idle:'当前没有历史策略任务。',running:'正在应用历史策略，尚未完成。',succeeded:'历史策略已应用。',failed:'历史策略未能完成，请检查错误后重试。',interrupted:'历史策略尚未完成，可重试已保存的目标策略。'};
    const fields=[];
    if(typeof data?.policy?.enabled==='boolean')fields.push(row(T('备份模式'),{v:T(data.policy.enabled?'保留多个版本':'仅保留当前')}));
    if(Number.isSafeInteger(data?.policy?.count))fields.push(row(T('保留版本数'),{v:esc(data.policy.count)}));
    // Real protocol fields only: the percentage is bytes handled over the scanned total, never an estimate.
    const running=operation.state==='running',brief=running?policyProgressBrief({state:'running',progress:operation.progress}):null;
    if(brief){
      fields.push(row(T('当前阶段'),{v:esc(brief.label)}));
      if(brief.facts.length)fields.push(row(T('处理进度'),{v:esc(brief.facts.join(' · '))}));
    }
    const cleanup={pending:'等待清理',running:'正在清理',completed:'已完成',failed:'未完成',deferred:'部分旧版本正在使用，稍后清理',not_needed:'无需清理'};
    const steps={import:'整理现有备份',cleanup:'清理旧版本'};
    const reasons={'api.history_capacity':'存储空间不足','api.history_storage_permission':'备份目录没有写入权限','api.history_import_failed':'现有备份整理失败','api.history_unavailable':'历史版本暂时不可用'};
    if(operation.settings_saved===true)fields.push(row(T('新设置'),{v:T('已保存')}));
    // 改回“仅保留当前”不删任何版本，不能显示成“等待清理”。
    if(Object.hasOwn(cleanup,operation.cleanup_state))fields.push(data?.policy?.enabled===false?row(T('旧版本'),{v:T('全部保留')}):row(T('旧版本清理'),{v:T(cleanup[operation.cleanup_state])}));
    if(Object.hasOwn(steps,operation.phase))fields.push(row(T('停在哪一步'),{v:T(steps[operation.phase])}));
    if(typeof operation.error_code==='string'&&operation.error_code)fields.push(row(T('失败原因'),{v:Object.hasOwn(reasons,operation.error_code)?T(reasons[operation.error_code]):esc(operation.error_code)}));
    const loading=value?.reading===true&&!data,text=loading?T('正在读取…'):data?T(messages[operation.state]||'历史策略状态待确认。'):T('历史策略状态待确认。');
    return `<section class="workflow-status" role="status" aria-live="polite"><div class="cd"><p class="workflow-lead">${text}${brief&&brief.percent!==null?` ${brief.percent}%`:''}</p>${brief?meter(brief):''}${value?.error?`<p class="workflow-detail">${value.errorCode==='aborted'?T('状态读取超时，稍后自动刷新；已开始的后台任务不会因此取消。'):esc(value.error)}</p>`:''}${grp(fields)}${data&&state.pending?`<p class="workflow-detail">${T(running?'可以离开此页，处理会在后台继续。完成前不能修改备份模式。':'完成前不能修改备份模式。')}</p>`:''}<div class="workflow-actions">${button('policyRefresh:'+id,'刷新',!loading&&!pendingFor(id))}${data?.can_retry_policy===true?button('policyRetry:'+id,'重试',!state.busy):''}</div></div></section>`;
  }
  async function refreshPolicy(id=S.dev,same=identity()){
    if(!id||!same())return null;
    let value=policies.get(id);
    if(value?.reading)return value.promise;
    value=value||{data:null,error:''};policies.set(id,value);value.reading=true;repaint();
    value.promise=(async()=>{
      try{
        const data=await api(`${path(id)}/history-policy-status`);if(!same()||policies.get(id)!==value)return null;
        if(data?.udid!==id||typeof data.policy?.enabled!=='boolean'||!Number.isSafeInteger(data.policy?.count)||typeof data.policy_operation?.state!=='string'||typeof data.busy!=='boolean'||typeof data.can_retry_policy!=='boolean'||typeof data.can_edit_policy!=='boolean')throw new Error(t('历史策略状态待确认。'));
        value.data=data;
        if(data.policy_operation.state!=='running')await readSettings(id,same);
        if(same()&&policies.get(id)===value){value.error='';value.errorCode=''}
        return data;
      }catch(e){if(isIdentityError(e))throw e;if(same()&&policies.get(id)===value){value.error=errorText(e);value.errorCode=e.code}throw e}
      finally{if(same()&&policies.get(id)===value){value.reading=false;repaint()}}
    })();return value.promise;
  }
  const policyFingerprint=data=>JSON.stringify([data?.policy?.enabled,data?.policy?.count,data?.policy_operation?.id||'',data?.policy_operation?.state]);
  A.policyRefresh=id=>execute(async()=>{id=id||S.dev;if(S.st.at(-1)?.n==='workflowPolicy')return pollPolicy(id,identity());try{await refreshPolicy(id)}catch(e){if(isIdentityError(e))throw e}});
  A.policyRetry=(id=S.dev)=>{
    const data=policies.get(id)?.data;if(!selected(id)||data?.can_retry_policy!==true||policyState(id).busy)return;
    const signature=policyFingerprint(data);
    return confirm({id,title:t('重试历史策略？'),label:t('重试'),danger:true,
      detail:`<p>${T(data.policy.enabled?'将重试已保存的目标策略；可能删除超出保留范围的历史版本，删除后无法撤销。':'将重试已保存的目标策略；不会删除任何历史版本。')}</p>${grp([row(T('备份模式'),{v:T(data.policy.enabled?'保留多个版本':'仅保留当前')}),row(T('保留版本数'),{v:esc(data.policy.count)}),...(cfg()?.storage?[row(T('保存位置'),{v:esc(cfg().storage.displayLabel||cfg().storage.nativePath),c:'two'})]:[])])}`,
      check:()=>selected(id)&&policyFingerprint(policies.get(id)?.data)===signature,action:async box=>{
        const fresh=await refreshPolicy(id,box.same);await readDevice(id,box.same);await readTasks(box.same);if(!box.current())return;
        if(fresh?.can_retry_policy!==true||fresh.busy||isBusy(id)||policyFingerprint(fresh)!==signature)throw new Error(t('历史策略状态已变化，请刷新后重新确认。'));
        const result=await mutate(`${path(id)}/history-policy-retry`,{});if(!box.same())return;
        if(!result?.operation||result.operation.state!=='running'||result.policy?.enabled!==fresh.policy.enabled||result.policy?.count!==fresh.policy.count)throw new Error(t('历史策略状态待确认。'));
        // Accepted retry remains pending even when the next GET fails.
        policies.get(id).data={...fresh,policy_operation:result.operation,can_retry_policy:false,can_edit_policy:false,busy:true};
        if(box.current()){box.close();toast(T('正在应用历史策略，尚未完成。'))}
        await refreshPolicy(id,box.same);if(box.same())repaint();
      }});
  };
  P.workflowPolicy=()=>[t('历史策略状态'),policyStatus(),{back:t(({tasks:'任务',alltasks:'全部任务'})[S.st.at(-2)?.n]||'设置')}];
  OPEN.workflowPolicy=async(id=S.dev)=>{id=id||S.dev;const same=identity();if(!same()||!id)return;go('workflowPolicy',undefined,id);await pollPolicy(id,same)};
  if(ctx.RESUME)ctx.RESUME.workflowPolicy=()=>pollPolicy(S.dev,identity());
  async function pollPolicy(id,same){
    if(!visible(same,id)||S.st.at(-1)?.n!=='workflowPolicy')return;
    cancelTimer(policyTimer);policyTimer=null;
    let data;
    try{data=await refreshPolicy(id,same)}catch(e){if(isIdentityError(e))throw e}
    if((policies.get(id)?.error||data?.policy_operation?.state==='running')&&visible(same,id)&&S.st.at(-1)?.n==='workflowPolicy'){
      cancelTimer(policyTimer);policyTimer=later(()=>pollPolicy(id,same),policies.get(id)?.error?5000:1000);
    }
  }

  // 整理保存：只显示后端给出的状态和计数。按钮以后端的 can_pause、can_retry、can_discard 为准，
  // 界面不替后端推断哪些操作可行。进度没有总量，所以没有百分比。
  const sealingOf=id=>device(id)?.sealing||null;
  const sealingKey=id=>'sealing:'+id;
  const sealingFingerprint=s=>JSON.stringify([s?.workId||'',s?.state||'']);
  const sealingReasons={'api.history_capacity':'存储空间不足。清理出空间后重试。','api.history_storage_permission':'备份目录没有写入权限。检查共享文件夹权限后重试。','api.history_unavailable':'历史存储暂时无法访问。确认存储已挂载后重试。'};
  const sealingErrors={'api.history_pending_work':'上一次备份还没有整理保存完。请先在设备概览里继续或处理它，然后再试。','api.history_sealing_writeback_failed':'整理保存时磁盘写入出错，这份数据可能不完整。请丢弃它，检查磁盘和剩余空间后重新备份。','api.history_sealing_paused':'整理保存已暂停。点“继续”即可接着做。','api.history_sealing_not_discardable':'这次备份现在不能丢弃。只有整理保存失败之后才能丢弃，请刷新后查看当前状态。'};
  // 这四个错误码的说法由接口契约固定，界面按错误码显示同一句话。
  const sealingError=e=>{
    const code=typeof e?.code==='string'?e.code.startsWith('api.')?e.code:'api.'+e.code:'';
    if(!isIdentityError(e)&&Object.hasOwn(sealingErrors,code))e.message=t(sealingErrors[code]);
    return e;
  };
  const sealingChanged=()=>new Error(t('整理保存的状态已变化，请刷新后再操作。'));
  function sealingStatus(id=S.dev){
    const s=sealingOf(id);if(!s)return '';
    const brief=sealingProgressBrief(s),step=sealingStep(s),busy=pendingFor(id);
    const fields=[row(T('当前步骤'),{v:esc(brief.label)})];
    if(brief.facts.length)fields.push(row(T('处理进度'),{v:esc(brief.facts.join(' · '))}));
    if(s.state==='failed')fields.push(row(T('没完成的原因'),{s:Object.hasOwn(sealingReasons,s.errorCode)?T(sealingReasons[s.errorCode]):T('原因未能识别。可以先重试一次，仍然失败请查看日志。')+(s.errorCode?' '+esc(s.errorCode):''),c:'workflow-reason'}));
    const detail=step==='publishing'?'这一步很快，不能暂停。':['queued','running'].includes(s.state)?'这一步在 NAS 上进行，不需要连着手机，可以离开此页。完成后才能开始下一次备份。':s.state==='paused'?'点“继续”会从停下的地方接着做。NAS 重启后也会自动继续。完成前不能开始新的备份。':s.state==='failed'?'请按上面的原因处理后点“重试”。不想保留这次备份的话可以丢弃。':s.state==='data_suspect'?'请丢弃这份数据，检查磁盘健康和剩余空间后重新备份。':'';
    const more=s.pendingCount>1?esc(t('这台设备还有 {0} 次备份在等待整理保存。',s.pendingCount-1)):'';
    const actions=[];
    if(['queued','running'].includes(s.state)&&step!=='publishing')actions.push(button('sealingPause:'+id,'暂停',s.canPause&&!busy));
    if(s.state==='paused')actions.push(button('sealingResume:'+id,'继续',s.canRetry&&!busy));
    if(s.state==='failed')actions.push(button('sealingRetry:'+id,'重试',s.canRetry&&!busy));
    if(['failed','data_suspect'].includes(s.state))actions.push(button('sealingDiscard:'+id,'丢弃',s.canDiscard&&!busy));
    // 一排最多两个按钮，手机上才不会挤到换行。只有没有别的操作可点时才给“刷新”。
    if(!actions.length)actions.push(button('sealingRefresh:'+id,'刷新',!busy));
    return `<section class="workflow-status" role="status" aria-live="polite"><div class="cd"><p class="workflow-lead">${esc(sealingLead(s))}</p>${brief.indeterminate?meter(brief):''}${grp(fields)}${detail?`<p class="workflow-detail">${T(detail)}</p>`:''}${more?`<p class="workflow-detail">${more}</p>`:''}<div class="workflow-actions workflow-actions-row">${actions.join('')}</div></div></section>`;
  }
  // 后端在 202 里返回新的状态，先用它更新界面，再重读设备和任务。
  function sealingAccepted(id,result){
    const d=device(id);if(d&&result?.operation)d.sealing=result.operation;
  }
  async function sealingReload(id,same,quiet=true){
    try{await readDevice(id,same);await readTasks(same)}
    catch(e){if(isIdentityError(e)||!quiet)throw e;return false}
    return true;
  }
  function sealingSubmit(id,ready,route,body){
    const s=sealingOf(id);if(!selected(id)||!s||!ready(s)||pendingFor(id))return;
    const key=sealingKey(id),token={};
    return execute(async()=>{
      const same=identity();if(!same())return;
      pending.set(key,token);repaint();
      try{
        let result;
        // 被后端拒绝时状态多半已经变了，先重读一次再报错，按钮才会跟上实际状态。
        try{result=await mutate(`${path(id)}/${route}`,body(s))}catch(e){if(same()&&!isIdentityError(e))await sealingReload(id,same);throw sealingError(e)}
        if(!same())return;
        sealingAccepted(id,result);repaint();
        await sealingReload(id,same);
      }finally{if(pending.get(key)===token)pending.delete(key);repaint()}
    });
  }
  A.sealingPause=(id=S.dev)=>sealingSubmit(id,s=>['queued','running'].includes(s.state)&&sealingStep(s)!=='publishing'&&s.canPause,'sealing-pause',s=>({attemptId:s.attemptId}));
  A.sealingResume=(id=S.dev)=>sealingSubmit(id,s=>s.state==='paused'&&s.canRetry,'sealing-retry',s=>({workId:s.workId}));
  A.sealingRetry=(id=S.dev)=>sealingSubmit(id,s=>s.state==='failed'&&s.canRetry,'sealing-retry',s=>({workId:s.workId}));
  A.sealingRefresh=id=>execute(async()=>{
    id=id||S.dev;const same=identity();if(!same()||!selected(id))return;
    if(S.st.at(-1)?.n==='workflowSealing')return pollSealing(id,same,false);
    await sealingReload(id,same,false);if(same())repaint();
  });
  A.sealingDiscard=(id=S.dev)=>{
    const s=sealingOf(id);if(!selected(id)||!s||!['failed','data_suspect'].includes(s.state)||!s.canDiscard||pendingFor(id))return;
    const key=sealingKey(id),token={},signature=sealingFingerprint(s);
    return execute(async()=>{
      const same=identity();if(!same())return;
      // 弹层要说清这台设备还有没有别的备份。读不到数量时按“没有”显示。
      let kept=0;pending.set(key,token);repaint();
      try{
        const data=await refreshPolicy(id,same);
        if(Array.isArray(data?.points))kept=data.points.filter(point=>point?.state==='normal').length;
      }catch(e){if(isIdentityError(e))throw e}
      finally{if(pending.get(key)===token)pending.delete(key);repaint()}
      if(!same()||!selected(id))return;
      if(sealingFingerprint(sealingOf(id))!==signature){toast(T('整理保存的状态已变化，请刷新后再操作。'));return}
      confirm({id,title:t('丢弃这次备份？'),label:t('丢弃'),danger:true,
        detail:`<p>${T('将删除这次已经传到 NAS、但还没有保存成功的备份数据。删除后无法恢复。')}</p><p>${kept>0?esc(t('这台设备之前保存的 {0} 个历史备份不受影响。',kept)):T('这台设备目前没有其它已保存的备份。丢弃后 NAS 上将没有这台手机的备份，请尽快重新备份。')}</p>`,
        check:()=>selected(id),action:async box=>{
          if(sealingFingerprint(sealingOf(id))!==signature)throw sealingChanged();
          const fresh=await readDevice(id,box.same);if(!box.current())return;
          if(fresh?.sealing?.canDiscard!==true||sealingFingerprint(fresh.sealing)!==signature)throw sealingChanged();
          let result;
          try{result=await mutate(`${path(id)}/sealing-discard`,{workId:fresh.sealing.workId})}catch(e){throw sealingError(e)}
          if(!box.same())return;
          sealingAccepted(id,result);
          if(box.current())box.close();
          await sealingReload(id,box.same);if(box.same())repaint();
        }});
    });
  };
  P.workflowSealing=()=>[t('整理保存'),sealingStatus()||`<section class="workflow-status" role="status" aria-live="polite"><div class="cd"><p class="workflow-lead">${T('这台设备没有等待整理保存的备份。')}</p><div class="workflow-actions">${button('sealingRefresh:'+(S.dev||''),'刷新',!pendingFor(S.dev))}</div></div></section>`,{back:t(({tasks:'任务',alltasks:'全部任务'})[S.st.at(-2)?.n]||'概览')}];
  OPEN.workflowSealing=async(id=S.dev)=>{id=id||S.dev;const same=identity();if(!same()||!id)return;go('workflowSealing',undefined,id);await pollSealing(id,same)};
  if(ctx.RESUME)ctx.RESUME.workflowSealing=()=>pollSealing(S.dev,identity());
  // 每秒重读一次，离开这一页就停。读取失败不弹窗，稍后再试。
  async function pollSealing(id,same,quiet=true){
    const shown=()=>visible(same,id)&&S.st.at(-1)?.n==='workflowSealing';
    if(!shown())return;
    cancelTimer(sealingTimer);sealingTimer=null;
    let read=false,failure=null;
    try{read=await sealingReload(id,same,quiet)}catch(e){if(isIdentityError(e))throw e;failure=e}
    if(shown()){
      repaint();
      if(!read||sealingRunning.includes(sealingOf(id)?.state)){cancelTimer(sealingTimer);sealingTimer=later(()=>pollSealing(id,same),read?1000:5000)}
    }
    if(failure)throw failure;
  }

  function connectionStatus(d=cur()){
    if(!d?.native)return '';
    const value=connections.get(d.id),pair=nativePairingPresentation(d,value?.action==='pair'&&value?.accepted),wifi=wifiPresentation(d,S.status);
    const busy=pendingFor(d.id)||isBusy(d.id)||pair.busy||value?.uncertain===true;
    const c=selected(d.id)?cfg():null,mode=connectionModeValue(c);
    return `<section class="workflow-status workflow-connection">${grp([row(T('设备连接策略'),{v:esc(connectionModeLabel(c)),s:T('只影响这台设备的连接，不改备份计划和保存位置。'),x:button('connectionMode:'+d.id,'更改连接方式',!!mode&&!busy&&!modeBusy(d.id))}),row(T('本应用配对状态'),{s:esc(pair.message),x:button('retryPair:'+d.id,'配对并确认信任',canPairNative(d,S.status,busy))}),row(esc(wifi.label),{s:mode==='usb'?T('仅 USB 模式下不使用 Wi-Fi。'):esc(wifi.message),x:button('retryWiFi:'+d.id,d.wifiPrepared?'重新准备 Wi-Fi':'准备 Wi-Fi',mode!==null&&mode!=='usb'&&canRetryWireless(d,S.status,busy))})],value?.error?esc(value.error):'')}${button('connectionRefresh:'+d.id,'重新读取状态',!pendingFor(d.id))}</section>`;
  }
  function connectionAllowed(d,action){
    const busy=isBusy(d?.id)||nativePairingPresentation(d).busy;
    const mode=selected(d?.id)?connectionModeValue(cfg()):null;
    return d?.archiveOnly!==true&&d?.deletionPending!==true&&(action==='pair'?canPairNative(d,S.status,busy):mode!==null&&mode!=='usb'&&canRetryWireless(d,S.status,busy));
  }
  function setupConnection(id,action){
    id=id||S.dev;const d=device(id),value=connections.get(id);
    if(!selected(id)||!connectionAllowed(d,action)||value?.uncertain)return;
    return confirm({id,dismissWhileBusy:action==='pair',title:t(action==='pair'?'配对并确认信任':d.wifiPrepared?'重新准备 Wi-Fi':'准备 Wi-Fi'),label:t(action==='pair'?'配对并确认信任':'准备 Wi-Fi'),
      detail:`<p>${T('请先确认这台设备已通过 USB 接入；操作不会开始备份。')}</p><p>${T(action==='pair'?'请在手机上确认信任并输入锁屏密码。':'准备成功不代表已经无线连接；请保持 USB 连接，完成后再核对实际连接状态。')}</p>`,
      check:()=>selected(id)&&connectionAllowed(device(id),action),action:async box=>{
        const status=await api('status');if(!box.current())return;S.status=status;
        await readSettings(id,box.current);if(!box.current())return;
        await readDevice(id,box.current);if(!box.current())return;
        await readTasks(box.current);if(!box.current())return;
        if(!connectionAllowed(device(id),action))throw new Error(t(action==='pair'?'当前设备不能配对，请检查 USB 连接和任务状态。':'当前设备不能重试无线设置，请刷新并检查 USB 连接。'));
        const request={action,accepted:false,uncertain:false,error:'',timer:null};connections.set(id,request);
        try{
          const result=await mutate(`${path(id)}/${action}`,{});if(!box.same())return;
          if(action==='pair'){
            if(result.pairing_state!=='checking')throw new Error(t('配对状态尚未确认。'));
            request.accepted=true;
          }else if(result.wifi_state!=='enabled'||result.wifi_enabled!==true)throw new Error(t('无线准备未完成，请重新检查 USB 连接和手机授权。'));
          if(box.current()){box.close();toast(T(action==='pair'?'正在检查配对，请保持设备连接。':'无线配置已完成；是否已连接以设备的实际连接状态为准。'))}
          await readConnection(id,box.same,request);
        }catch(e){
          if(!box.same())return;if(isIdentityError(e))throw e;
          const messages={readback_failed:'无法确认手机是否已启用无线，请保持 USB 连接后重试。',trust_required:'请解锁手机并确认信任后重试。',usb_required:'准备无线连接需要先通过 USB 接入。',unsupported:'这台设备暂不支持无线准备。',write_failed:'手机未接受无线设置，请重新连接后重试。',connection_failed:'无法连接手机，请检查 USB 连接。',connection_changed:'连接已变化，请刷新设备状态后重试。',tool_failed:'无线工具执行失败，请检查应用日志。'};
          if(action==='wifi-setup'&&messages[e.code])e.message=t(messages[e.code])+` (${e.code})`;
          request.error=errorText(e);request.uncertain=request.accepted||!e.status||e.code==='invalid_response';throw e;
        }finally{if(box.same())repaint()}
      }});
  }
  async function readConnection(id,same,request=connections.get(id)){
    if(!same())return;cancelTimer(request?.timer);
    try{
      const d=await readDevice(id,same);if(!same())return;
      if(request&&connections.get(id)===request){
        request.error='';request.uncertain=false;
        if(request.action==='pair'){
          if(!d||!['checking','waiting_for_trust','paired','failed'].includes(d.pairingState)){
            request.uncertain=true;request.error=t('配对状态尚未确认。');
          }else if(['checking','waiting_for_trust'].includes(d.pairingState)){
            request.accepted=true;
            // Pair is a device-state operation, NOT an op-* record. Wi-Fi has
            // synchronous wifi_state/wifi_enabled readback, never a fake task.
            if(visible(same,id))request.timer=later(()=>readConnection(id,same,request),1500);
          }else request.accepted=false;
        }
      }
    }catch(e){if(isIdentityError(e))throw e;if(same()&&request){request.error=errorText(e);request.uncertain=true}throw e}
    finally{if(same())repaint()}
  }
  A.retryPair=id=>setupConnection(id,'pair');A.retryWiFi=id=>setupConnection(id,'wifi-setup');
  const connectionScope=id=>{const owner=identity(),generation=S.deviceGeneration;return ()=>visible(owner,id)&&generation===S.deviceGeneration};
  const modeBusy=id=>{const d=device(id);return !d||d.archiveOnly===true||d.deletionPending===true||isBusy(id)||nativePairingPresentation(d).busy};
  A.connectionMode=(id=S.dev)=>execute(async()=>{
    if(!id||!selected(id)||pendingFor(id)||modeBusy(id))return;
    const same=connectionScope(id),key='mode-read:'+id,request={};if(!same())return;
    pending.set(key,request);repaint();
    let settings;
    try{settings=await readSettings(id,same)}
    catch(e){if(same())throw e;return}
    finally{if(pending.get(key)===request)pending.delete(key);if(same())repaint()}
    if(!same()||!device(id))return;
    const previous=connectionModeValue(settings);
    if(!previous)throw new Error(t('连接方式无效，请重新读取设置。'));
    let select;
    const modal=confirm({id,title:t('设备连接策略'),label:t('保存设置'),
      detail:`<p>${T('只影响这台设备的连接，不改备份计划和保存位置。')}</p><label class="workflow-mode">${T('连接方式')}<select data-connection-mode>${CONNECTION_MODES.map(mode=>`<option value="${mode}"${mode===previous?' selected':''}>${esc(connectionModeLabel({connectionMode:mode}))}</option>`).join('')}</select></label><p>${T('仅 USB 不使用 Wi-Fi；仅 Wi-Fi 不使用 USB。设备离线时仍可改回自动或仅 USB。')}</p>`,
      check:()=>same()&&!modeBusy(id),action:async box=>{
        const next=select.value,current=()=>same()&&box.current();
        if(!CONNECTION_MODES.includes(next))throw new Error(t('连接方式无效，请重新读取设置。'));
        select.disabled=true;
        try{
          const fresh=await readSettings(id,current);if(!current())return;
          await readDevice(id,current);if(!current())return;
          await readTasks(current);if(!current())return;
          if(connectionModeValue(fresh)!==previous)throw new Error(t('连接方式已变化，请关闭窗口并重新读取设置。'));
          if(modeBusy(id))throw new Error(t('任务执行期间暂不能修改此设备的设置。'));
          if(next===previous){box.close();return}
          const saved=await mutate(`${path(id)}/settings`,{connectionMode:next},'PUT');if(!current())return;
          if(saved?.connectionMode!==next)throw new Error(t('连接方式保存后未能确认，请重新读取设置；不要重复提交。'));
          settingsReads.delete(id);S.set=saved;S.setDev=id;box.close();toast(T('设备连接方式已保存。'));repaint();
        }catch(e){if(current())throw e}
        finally{if(current())select.disabled=false}
      }});
    select=modal?.querySelector('[data-connection-mode]');
  });
  A.connectionRefresh=id=>execute(async()=>{
    id=id||S.dev;const same=connectionScope(id);if(!same()||pendingFor(id))return;
    try{await readSettings(id,same);if(!same())return;const status=await api('status');if(!same())return;S.status=status;await readTasks(same);if(same())await readConnection(id,same)}
    catch(e){if(same())throw e}
  });
  P.workflowConnections=()=>[t('连接方式'),connectionStatus(),{back:t('设置')}];
  OPEN.workflowConnections=async()=>{go('workflowConnections');await A.connectionRefresh(S.dev)};

  function restoreStatus(d=cur()){
    if(!d)return '';
    const c=selected(d.id)?cfg():null,known=typeof c?.restoreEnabled==='boolean',enabled=c?.restoreEnabled===true;
    return `<section class="workflow-status">${grp([row(T('允许还原到这台手机'),{s:T('开启后才能把备份还原到这台手机。'),x:`<button type="button" class="sw${enabled?' on':''}" data-a="allowRestore:${esc(d.id)}" role="switch" aria-label="${T('允许还原到这台手机')}" aria-checked="${enabled}"${!known||pendingFor(d.id)||isBusy(d.id)?' disabled':''}></button>`})],'',T('还原安全设置'))}</section>`;
  }
  A.allowRestore=(id=S.dev)=>execute(async()=>{
    if(!id||!selected(id)||pendingFor(id)||isBusy(id))return;
    const same=identity();if(!same())return;
    const settings=await readSettings(id,same);if(!visible(same,id)||!device(id))return;
    if(typeof settings?.restoreEnabled!=='boolean')throw new Error(t('还原许可读取失败，不能开始还原。'));
    const previous=settings.restoreEnabled,next=!previous;
    return confirm({id,title:t(next?'允许还原到这台手机':'撤销还原许可？'),label:t(next?'保存设置':'撤销还原许可'),danger:next,
      detail:`<p>${T(next?'开启后允许另行确认的还原操作覆盖这台手机的数据；本次只保存许可，不会开始还原。':'关闭后不再允许新还原请求；不会停止已开始的还原，也不影响普通备份和浏览。')}</p>`,
      check:()=>selected(id)&&!isBusy(id),action:async box=>{
        const fresh=await readSettings(id,box.same);await readDevice(id,box.same);await readTasks(box.same);if(!box.current())return;
        if(fresh.restoreEnabled!==previous||isBusy(id))throw new Error(t('设备或登录身份已变化，请关闭窗口后重新操作。'));
        const saved=await mutate(`${path(id)}/settings`,{restoreEnabled:next},'PUT');if(!box.same())return;
        if(saved?.restoreEnabled!==next)throw new Error(t('还原许可读取失败，不能开始还原。'));
        if(selected(id)){S.set=saved;S.setDev=id}
        if(box.current()){box.close();toast(T('还原开关已保存。'))}repaint();
      }});
  });
  function reset(){epoch++;for(const timer of timers)clearTimeout(timer);timers.clear();policyTimer=null;sealingTimer=null;pending.clear();holds.clear();policies.clear();connections.clear();settingsReads.clear()}
  function dispose(){reset();disposed=true}
  return {holdStatus,policyStatus,policyState,refreshPolicy,sealingStatus,connectionStatus,connectionModeLabel,restoreStatus,reset,dispose};
}
