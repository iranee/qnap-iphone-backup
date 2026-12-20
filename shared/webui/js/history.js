import {nativeCurrentFileURL,nativeHistoryFileURL,nativeCurrentFolderURL,nativeHistoryFolderURL,nativeHistoryMediaKind,readNativeHistoryMedia,nativeOperation} from './native-api.js?v=1.2.0-20261220-native-1';
import {decodeNativeImage} from './native-image.js?v=1.2.0-20261220-native-1';
import {createWorkQueue,createSelectionRequests} from './content-requests.js?v=1.2.0-20261220-native-1';
import {isIdentityError} from './identity-error.js?v=1.2.0-20261220-native-1';
import {iosAppIcon} from './ios-app-icons.js?v=1.2.0-20261220-native-1';
import {mediaViewer} from './media-viewer.js';

// The host merges these entries into its central catalog; this module owns no locale state.
export const HISTORY_MESSAGES = Object.freeze({
  '浏览备份':'Browse backup','备份管理':'Manage backup',
  '只读取 NAS 上的所选备份，不读取手机，也不执行恢复。':'Read only the selected NAS backup. No phone access or restore.',
  '这里显示备份里的相册照片和视频，不是手机上的实时相册。只存在 iCloud、手机上没有原件的不在备份里。':'These are the camera roll photos and videos in this backup, not the live phone library. Items kept only in iCloud are not in the backup.',
  'App 共享文件夹是各 App 文稿目录里的文件。':'App shared folders hold the files in each app’s Documents folder.',
  'HEIC 照片在浏览器内转换预览，不修改原件；无法预览的格式仍可下载。':'HEIC previews are converted in the browser without changing originals. Unsupported formats can still be downloaded.',
  '{0}（{1}）':'{0} ({1})','版本号':'Revision','历史点编号':'History point ID','仓库编号':'Store ID',
  '浏览内容':'Content','照片':'Photos','视频':'Videos','App 共享文件夹':'App shared folders','全部 App':'All apps','当前位置':'Current location','{0} 个文件':'Files: {0}','查看':'View',
  'App 文件':'App files','暂无照片':'No photos','暂无视频':'No videos','此文件夹为空':'This folder is empty',
  '正在整理照片…':'Preparing photos…','正在整理视频…':'Preparing videos…','正在整理 App 文件…':'Preparing app files…',
  '已检查 {0} 条 · 后台准备中':'Checked {0} · Preparing',
  '{0}–{1} / {2}':'{0}–{1} / {2}','{0}–{1} / …':'{0}–{1} / …',
  '正在重新连接…':'Reconnecting…','请刷新后重试':'Refresh to retry',
  '已交给浏览器，请在下载列表查看。':'Sent to your browser. Check its downloads list.',
  '搜索文件名':'Search file names','搜索 App 名称或标识':'Search app name or identifier','搜索':'Search','清空搜索':'Clear search','刷新':'Refresh','上一页':'Previous','下一页':'Next','返回列表':'Back to list','下载原件':'Download original','下载文件夹':'Download folder',
  '预览暂不可用，请下载原件。':'Preview unavailable. Download the original.',
  '没有匹配的文件。':'No matching files.','没有匹配结果':'No matching results','这份备份里没有 App 共享文件。':'This backup has no app shared files.','文件夹较多，只列出前 {0} 个。':'Too many folders. Only the first {0} are listed.',
  '正在读取当前备份…':'Reading current backup…','正在读取历史备份文件…':'Reading history files…',
  'NAS 正在后台准备这一批，离开页面也会继续。':'The NAS is preparing this batch in the background, even if you leave this page.',
  '这一批已检查 {0} 条记录，准备好后自动显示。':'Checked {0} records for this batch. Results will appear when ready.',
  '显示第 {0}–{1} 项，可继续加载':'Showing items {0}–{1}. Load more to continue.',
  '连接暂时中断，正在重新读取后台进度…':'Connection interrupted. Reconnecting to the background task…',
  '暂时无法读取进度，请刷新重试；NAS 上已开始的准备不会因此取消。':'Cannot read progress. Refresh to retry; preparation already started on the NAS is not cancelled.',
  '显示 {0}–{1} / {2} 个匹配文件':'Showing {0}–{1} of {2} matching files','显示 {0}–{1} / {2} 个 App':'Showing {0}–{1} of {2} apps',
  '备份来源已变化，请关闭窗口并刷新列表。':'Backup source changed. Close this view and refresh the list.',
  '备份状态已变化，请刷新并重新确认。':'Backup state changed. Refresh and review again.',
  '文件清单已变化，请刷新后重新浏览。':'File index changed. Refresh to browse again.',
  '备份正忙，请等待当前操作结束后刷新。':'Backup is busy. Wait for the active operation, then refresh.',
  '备份已加密或加密状态未知，暂不能浏览照片与视频。':'Backup encryption prevents browsing, or its encryption state is unknown.',
  '仅正常且未加密的历史备份可浏览文件；加密或未知状态仍可按可用性整份导出。':'Only normal, unencrypted history backups can be browsed. Encrypted or unknown backups may still be exported if available.',
  '删除此版本':'Delete this version','删除这份历史备份？':'Delete this history backup?',
  '将永久删除 NAS 上选中的这份历史备份，无法撤销。此版本将无法浏览、导出或恢复；不会删除手机内容、其他版本或整个保存文件夹。实际释放空间不等于完整备份大小。':'Permanently delete this selected NAS history backup. It can no longer be browsed, exported or restored. Phone data, other versions and the containing folder are not deleted. Released space differs from logical backup size.',
  '这是此设备最后一份可用备份。删除后需要重新备份。':'This is the last available backup for this device. You will need to back up again.',
  '输入历史点编号确认':'Enter the history point ID to confirm','已核对目标，并理解此操作无法撤销':'I reviewed the target and understand this cannot be undone',
  '永久删除':'Delete permanently','取消':'Cancel','关闭':'Close','重新核对':'Review again',
  '请输入完全一致的确认内容，并勾选风险确认。':'Enter the exact confirmation and acknowledge the risk.',
  '这个版本目前不能删除（已固定保留、正在使用或设备正忙）。':'This version cannot be deleted right now (pinned, in use or the device is busy).',
  '已删除这份历史备份。':'History backup deleted.',
  '未收到操作确认，请先刷新核实结果，不要重复提交。':'No acknowledgement received. Refresh to verify the result; do not submit again.',
  '固定保留':'Pin backup','取消固定':'Unpin backup','已固定保留':'Pinned','未固定':'Not pinned','增量基线':'Incremental baseline','正在使用':'In use',
  '取消固定后，保留策略可能自动清理 {0} 份备份。请核对后确认。':'Unpinning may let the retention policy automatically delete {0} backups. Review before confirming.',
  '确认取消固定':'Confirm unpin','开始清单检查':'Start manifest check','开始内容核验':'Start content verification','停止检查':'Stop check',
  '备份检查':'Backup check','内容核验':'Content verification',
  '清单检查：核对清单中的每个文件都在、大小一致；大小不同只作提醒，常见于备份时仍在写入的数据库。':'Manifest check: confirms every file in the manifest exists with the recorded size. Size differences are only warnings; they are common for databases still being written during backup.',
  '内容核验：逐个读取文件并与清单记录的 SHA1 比对，耗时较长，在后台以低优先级运行，可随时停止；清单没有校验值的文件记为未核验。':'Content verification: reads every file and compares it with the SHA1 recorded in the manifest. It takes longer, runs in the background at low priority and can be stopped at any time. Files without a recorded checksum are counted as unverified.',
  '加密备份需要已保存的备份密码。两种检查都只读取 NAS，不写入手机，离开页面不会停止检查。':'Encrypted backups need a saved backup password. Both checks only read the NAS, never write to the phone, and keep running after you leave this page.',
  '核对 {0} 个文件':'{0} files checked','缺失 {0} 个':'{0} missing','{0} 个大小不同（仅提醒）':'{0} with different size (warning only)',
  '比对内容 {0} 个':'{0} contents compared','{0} 个内容不一致':'{0} content mismatches','{0} 个无校验值未核验':'{0} unverified without checksum',
  '必要元数据或清单缺失':'Required metadata or manifest is missing','必要元数据或清单无效':'Required metadata or manifest is invalid','备份未标记为完成':'Backup is not marked finished',
  '检查超时':'Check timed out','检查已取消':'Check cancelled','无法读取备份':'Backup could not be read','达到读取限制':'Read limit reached',
  '备份来源包含不支持的路径或对象':'Source contains unsupported paths or objects','不支持的检查范围':'Unsupported check scope','需要已保存的备份密码才能读取加密清单':'A saved backup password is needed to read the encrypted manifest',
  '清单包含不支持的条目类型':'Manifest contains unsupported record types','清单包含无效文件编号':'Manifest contains invalid file IDs','清单引用的文件对象缺失':'File objects referenced by the manifest are missing',
  '文件内容与清单记录不一致':'File contents do not match the manifest','已保存的备份密码无法解开这份备份':'The saved backup password cannot unlock this backup',
  '检查期间来源发生变化':'Source changed during the check','应用重启，检查未完成':'Application restarted before the check finished','无法确认这份备份原本的完成时间':'The backup\'s original completion time could not be determined',
  '快速检查':'Quick check','检查记录':'Check record','最近检查记录：{0}':'Latest check record: {0}','上次完成的检查：{0}':'Last completed check: {0}',
  '清单检查':'Manifest check','检查通过':'Check passed','检查发现问题':'Issues found','检查未完成':'Check unavailable','正在检查':'Checking','没有检查记录。':'No check record.',
  '检查结果未可靠保存，请刷新核实。':'Check result was not reliably saved. Refresh to verify.',
  '准备导出':'Prepare export','取消导出':'Cancel export','下载备份':'Download backup',
  '导出链接仅可使用一次，准备后 5 分钟内有效，不支持断点续传。加密备份导出后仍需原备份密码。服务器传输结束不代表浏览器已保存文件。':'Export links are single-use, expire after five minutes and do not support resume. Encrypted exports still need the original password. Server transfer completion does not mean the browser saved the file.',
  '导出已准备，请在链接过期前下载。':'Export ready. Download before expiry.','服务器正在传输，请在浏览器中查看下载。':'Server is transferring. Check browser downloads.',
  '服务器传输已结束，请在浏览器中确认文件已保存。':'Server transfer ended. Verify the saved file in the browser.',
  '导出链接已过期，请重新准备。':'Export expired. Prepare again.','导出已取消。':'Export cancelled.','导出未完成，请重新准备。':'Export failed. Prepare again.',
  '其他导出正在传输，请稍后刷新。':'Another export is streaming. Refresh later.','下载已交给浏览器，请刷新查看服务器传输结果。':'Download handed to the browser. Refresh to check server transfer status.',
  '加密状态':'Encryption','已加密':'Encrypted','未加密':'Unencrypted','未提供':'Not provided',
  '刷新失败，仍显示上次读取结果。':'Refresh failed; showing the previous read.',
  '删除当前备份':'Delete current backup','将永久删除此设备 NAS 上的整份可写当前备份及其目录内的解包文件，无法撤销。保留的历史点不会被删除；不会自动关闭历史模式，不删除手机内容。':'Permanently delete this device’s writable current NAS backup and unpacked files in its directory. Retained history points and phone data are not deleted, and history mode remains enabled.',
  '输入设备名称确认':'Enter device name to confirm','当前备份已永久删除。':'Current backup permanently deleted.',
  '在 NAS 上解包':'Unpack on NAS','文件将展开到 NAS 的备份目录，不会下载到当前浏览器，也不会写入手机。':'Files are unpacked into the NAS backup directory, not downloaded to this browser or written to the phone.',
  '仅支持未加密的备份清单（Manifest.db），不解密或校验备份。需要额外磁盘空间；已有解包目录不会覆盖，备份策略保持不变。':'Only unencrypted Manifest.db is supported. This does not decrypt or verify the backup. Extra disk space is required; existing unpacked directories are not overwritten and backup policy stays unchanged.',
  '已核对 NAS 目标目录和磁盘空间':'I reviewed the NAS destination and available disk space','开始解包':'Start unpacking',
  '当前使用的历史备份':'Active history backup','当前备份':'Current backup','暂无可用备份':'No available backup','保存目录':'Destination directory','操作编号':'Operation ID',
  '永久删除 NAS 上的这份备份和已解包的文件，手机里的内容不受影响。':'Permanently deletes this backup and its unpacked files on the NAS. Nothing on the phone is affected.',
  '后台正在执行，尚未确认完成。离开页面不会取消操作。':'Running in the background; not yet confirmed complete. Leaving does not cancel it.',
  '后台操作已完成。':'Background operation completed.','操作失败，未确认完成。':'Operation failed; completion not confirmed.',
  '记录不存在或服务已重启，操作结果未知。不要据此重试破坏性操作。':'Record missing or service restarted; result unknown. Do not retry destructive work on that basis.',
  '无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。':'Cannot read status; result unconfirmed. Reread status but do not submit the operation again.',
  '状态记录仅保留在当前服务进程，重启或记录过期后结果为未知，不能据此判断成功。':'Status records live only in the current service process. After restart or expiry, the result is unknown, not successful.',
  '进行中':'Running','已完成':'Completed','失败':'Failed',
  '操作超时或中断，未确认成功；请先核对当前状态，不要直接重复提交。':'Operation timed out or was interrupted. Success is unconfirmed; verify the current state before submitting again.',
  '设备已变更，但本地版本化凭据未完成保存，需要核对；请勿当作完整成功或直接重复提交。':'Device changed but versioned credentials were not saved. Verify the state; do not treat it as complete success or submit again.',
  '重新读取状态':'Reread status','最近操作':'Recent operations','操作失败':'Operation failed','正在读取…':'Reading…','正在提交…':'Submitting…','备份时间':'Backup time','完整大小':'Logical size','本版本新增占用':'Added by this version','删除后可释放':'Freed if deleted','保留状态':'Retention state','时间未知':'Unknown time'
});

const browseModes={photos:'照片',videos:'视频',apps:'App 文件'};
const appRoot='Documents';
const fileName=entry=>entry.relative_path.split('/').pop();
const glyph=shape=>`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${shape}</svg>`;
const glyphs={
  app:glyph('<rect x="4" y="4" width="16" height="16" rx="4.5"/><path d="M9 15.5 12 9l3 6.5M10 13.5h4"/>'),
  folder:glyph('<path d="M3.5 7.5a2 2 0 0 1 2-2h3.6l2 2h7.4a2 2 0 0 1 2 2v7.5a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2Z"/>'),
  file:glyph('<path d="M7.5 3.5h6L18 8v11a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 6 19V5a1.5 1.5 0 0 1 1.5-1.5Z"/><path d="M13.5 3.5V8H18"/>'),
  more:glyph('<path d="m9.5 6 6 6-6 6"/>'),
  previous:glyph('<path d="m14.5 6-6 6 6 6"/>'),
  download:glyph('<path d="M12 3v12m-5-5 5 5 5-5M5 16v4h14v-4"/>'),
  photo:glyph('<rect x="3" y="3" width="18" height="18" rx="3"/><circle cx="8" cy="8" r="1.5"/><path d="m3 16 5-5 4 4 3-3 6 6"/>'),
  video:glyph('<path d="m9 5 11 7-11 7Z" fill="currentColor" stroke="none"/>'),
  refresh:glyph('<path d="M20 11a8 8 0 1 0-2 6M20 4v7h-7"/>'),
  info:glyph('<circle cx="12" cy="12" r="9"/><path d="M12 11v6m0-10v.01"/>'),
  box:glyph('<path d="M4 8.5 12 4l8 4.5v7L12 20l-8-4.5Z"/><path d="m4 8.5 8 4.5 8-4.5M12 13v7"/>')
};
const pointID=id=>typeof id==='string'&&/^[a-f0-9]{32}$/.test(id);
const fingerprint=value=>typeof value==='string'&&/^[a-f0-9]{64}$/.test(value);
const deviceID=id=>typeof id==='string'&&/^[A-Za-z0-9-]{1,128}$/.test(id);
const count=value=>Number.isSafeInteger(value)&&value>=0;
const changed=message=>Object.assign(new Error(message),{status:409,code:'history_changed'});
const backupStamp=(b,reading=false)=>JSON.stringify([b?.id,b?.deviceId,b?.deviceName,b?.native?.source,b?.native?.point?.revision,b?.createdAt,b?.committedAt,b?.size,b?.encrypted,b?.locationAvailable,reading?null:b?.canDelete]);
const deviceStamp=d=>JSON.stringify([d?.native?.backup_index?.source_key,d?.native?.backup_index?.revision,d?.lastBackupAt,d?.backingUp===true||d?.native?.backing_up===true]);

export function installHistory(ctx){
  const {S,P,A,OPEN,SC,t,esc,api,mutate}=ctx;
  const T=ctx.T||((key,...args)=>esc(t(key,...args))), enc=encodeURIComponent;
  const bindings=new WeakMap(),views=new Set(),sheets=new Set(),recent=new Map();
  let stopped=false,identity=identityKey();
  function identityKey(){return JSON.stringify([S.user?.id??null,ctx.getIdentityVersion?.()??null]);}
  function viewScope(){return JSON.stringify([S.tab??null,S.dev??null,S.st.map(frame=>[frame.n,frame.arg??null])]);}
  const pathFor=b=>`devices/${enc(b.deviceId)}/`+(b.native.source.kind==='current'?'current-backup':`history-points/${enc(b.id)}`);
  const deviceFor=id=>S.devices.find(d=>d.id===id);
  const findBackup=id=>S.backups.find(b=>b.id===id);
  const number=n=>count(n)?n.toLocaleString(ctx.getLocale?.()):'—';
  const date=value=>!value||value.startsWith('0001-')?t('时间未知'):ctx.date(value);
  const size=value=>ctx.bytes(value);
  const errText=error=>error?.message||t('操作失败');
  const button=(name,key,extra='')=>`<button type="button" class="nh-button" data-h="${name}" ${extra}>${T(key)}</button>`;
  const iconContent=(icon,key)=>`${glyphs[icon]}<span class="nh-visually-hidden">${T(key)}</span>`;
  const iconButton=(name,key,icon,type='button')=>`<button type="${type}" class="nh-button nh-icon-button" data-h="${name}" title="${T(key)}" aria-label="${T(key)}">${iconContent(icon,key)}</button>`;
  const fact=(key,value)=>`<div class="rw"><div class="rx">${T(key)}</div><span class="rv">${esc(value)}</span></div>`;
  const danger=(name,key)=>`<div class="gp nh-danger-zone"><button type="button" class="rw tap" data-h="${name}" disabled><div class="rx dn">${T(key)}</div></button></div>`;
  const actionRow=(name,key,extra='',tone='nh-act')=>`<button type="button" class="rw tap" data-h="${name}" ${extra}><div class="rx ${tone}">${T(key)}</div></button>`;
  function errorCopy(error){
    if(error.code==='api.backup_index_encrypted')return t('备份已加密或加密状态未知，暂不能浏览照片与视频。');
    if([423,429].includes(error.status)||['busy','api.busy'].includes(error.code))return t('备份正忙，请等待当前操作结束后刷新。');
    if(error.status===409)return t('文件清单已变化，请刷新后重新浏览。');
    return errText(error);
  }
  async function onChanged(){await (ctx.onHistoryChanged||ctx.loadOverview)?.();ctx.draw?.();update();}
  function authError(error){if(isIdentityError(error)){reset();(ctx.onAuthError||ctx.fail)?.(error);return true;}return false;}
  function backupSpec(arg){
    const b=findBackup(arg);
    if(b&&deviceID(b.deviceId)&&(['current','point'].includes(b.native?.source?.kind))&&
       (b.native.source.kind==='current'||pointID(b.id)&&pointID(b.native.source.store_id)))return b;
    if(deviceID(arg)&&deviceFor(arg))return {id:`latest:${arg}`,deviceId:arg,deviceName:deviceFor(arg).name,native:{source:{kind:'current'}}};
    throw new Error(t('备份来源已变化，请关闭窗口并刷新列表。'));
  }
  function validPoint(data,b){
    if(!data||data.id!==b.id||data.udid!==b.deviceId||data.store_id!==b.native.source.store_id||!count(data.revision))throw changed(t('备份来源已变化，请关闭窗口并刷新列表。'));
    return data;
  }
  function sourceGuard(b,reading=false){
    const owner=identityKey(),scope=viewScope(),stamp=backupStamp(b,reading),tracked=findBackup(b.id);
    return ()=>!stopped&&owner===identityKey()&&scope===viewScope()&&!!S.user&&
      (tracked?backupStamp(findBackup(b.id),reading)===stamp:!!deviceFor(b.deviceId));
  }
  function pageLive(element,spec){
    const frame=S.st.at(-1);
    return !stopped&&!!S.user&&spec.owner===identityKey()&&element.isConnected&&!element.classList.contains('out')&&frame?.n===spec.name&&String(frame.arg||'')===String(spec.arg||'');
  }
  function lifetime(element,spec){
    const controller=new AbortController();
    const life={element,spec,signal:controller.signal,closed:false,valid:()=>!life.closed&&pageLive(element,spec),close(){if(life.closed)return;life.closed=true;controller.abort();views.delete(life);life.destroy?.();}};
    views.add(life);return life;
  }
  function shell(name,arg,title,head,body,footer){
    const spec={name,arg,owner:identityKey()};
    return [t(title),`<section class="nh-page" data-nh-page="${name}" data-nh-owner="${esc(spec.owner)}"><header class="nh-head">${head}</header><div class="nh-scroll" data-h="scroll">${body}</div><footer class="nh-footer">${name==='archiveFiles'?'':'<p class="nh-status" data-h="status" role="status" aria-live="polite"></p>'}<p class="nh-error" data-h="error" role="alert" hidden></p>${footer}</footer></section>`,{back:t(name==='archiveFiles'?'返回':'返回列表'),wire:element=>{element.classList.add('nh-page-host');bindings.set(element,spec);mount(element,spec);}}];
  }
  function mount(element,spec){
    if(!pageLive(element,spec)||[...views].some(v=>v.element===element))return;
    const life=lifetime(element,spec),root=element.querySelector('[data-nh-page]');
    const find=name=>root.querySelector(`[data-h="${name}"]`);
    life.find=find;
    life.error=error=>{if(!life.valid())return;if(authError(error))return;find('error').textContent=errText(error);find('error').hidden=false;};
    try{
      if(spec.name==='archiveFiles')filesView(life,backupSpec(spec.arg));
      else manageView(life,backupSpec(spec.arg));
    }catch(error){life.error(error);}
  }
  function update(){
    if(stopped)return;
    if(identityKey()!==identity){identity=identityKey();reset();}
    for(const life of [...views]){if(!life.valid())life.close();else life.update?.();}
    for(const modal of [...sheets]){if(!modal.valid())modal.close(true);}
    for(const root of SC.querySelectorAll('[data-nh-page]')){const element=root.parentElement?.closest?.('.pg');const spec=element&&bindings.get(element);if(spec)mount(element,spec);}
  }
  function reset(){for(const life of [...views])life.close();for(const modal of [...sheets])modal.close(true);recent.clear();}
  const observer=typeof MutationObserver==='function'?new MutationObserver(update):null;
  observer?.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
  const visibility=()=>{for(const life of views)life.visibility?.();};
  globalThis.document?.addEventListener('visibilitychange',visibility);
  const pagehide=()=>reset();globalThis.window?.addEventListener?.('pagehide',pagehide);

  // Sheets use only the new host's sheet/shut contract, never legacy overlays or fabricated DOM.
  function modal(title,body,footer,guard=()=>true){
    const owner=identityKey(),scope=viewScope(),controller=new AbortController();
    const element=ctx.sheet(`<section class="nh-modal"><header class="nh-head"><h3>${T(title)}</h3></header><div class="nh-scroll">${body}<p data-h="status" class="nh-status" role="status"></p><p data-h="error" class="nh-error" role="alert" hidden></p></div><footer class="nh-footer">${footer}</footer></section>`);
    const find=name=>element.querySelector(`[data-h="${name}"]`);
    const m={element,find,signal:controller.signal,busy:false,closed:false,
      valid:()=>!m.closed&&!stopped&&!!S.user&&owner===identityKey()&&scope===viewScope()&&guard()&&element.isConnected&&!element.classList.contains('off'),
      close(force=false){if(m.closed||m.busy&&!force)return;m.closed=true;controller.abort();sheets.delete(m);document.removeEventListener('keydown',key);m.destroy?.();ctx.shut(element);},
      lock(value){m.busy=value;for(const node of element.querySelectorAll('input,button,select'))node.disabled=value;m.render?.();},
      error(error,uncertain=false){if(!m.valid())return;if(authError(error))return;find('error').hidden=false;find('error').textContent=errText(error);find('status').textContent=uncertain?t('未收到操作确认，请先刷新核实结果，不要重复提交。'):'';},
      async work(fn){if(!m.valid()||m.busy)return;m.lock(true);find('error').hidden=true;try{await fn();}catch(error){if(error.status===409)m.clear?.();m.error(error);}finally{m.lock(false);update();}}
    };
    const key=event=>{if(event.key==='Escape'&&m.valid()){event.preventDefault();event.stopImmediatePropagation?.();m.close();}};
    document.addEventListener('keydown',key);
    const backdrop=element.querySelector('.bk');if(backdrop)backdrop.onclick=()=>m.close();
    const close=find('close');if(close)close.onclick=()=>m.close();
    sheets.add(m);return m;
  }
  function confirmation(title,target,risk,label,expected,extra='',review='已核对目标，并理解此操作无法撤销',guard){
    const m=modal(title,`<div class="nh-target" data-h="target">${target}</div><p class="nh-risk">${T(risk)}</p>${extra}<label class="nh-field">${T(label)}<input data-h="confirm" autocomplete="off" spellcheck="false"></label><label class="nh-consent"><input type="checkbox" data-h="review"><span>${T(review)}</span></label>`,button('close','取消')+button('refresh','重新核对')+button('submit','永久删除','data-danger data-primary'),guard);
    m.expected=expected;m.uncertain=false;
    m.reviewed=()=>m.find('confirm').value===m.expected&&m.find('review').checked===true;
    m.clear=()=>{m.find('confirm').value='';m.find('review').checked=false;};
    m.render=()=>{m.find('submit').disabled=m.busy||m.uncertain||!m.reviewed();m.find('refresh').disabled=m.busy;};
    m.find('confirm').oninput=m.find('review').onchange=m.render;m.render();return m;
  }
  function pointTarget(b,p,several=false){return `<strong>${esc(b.deviceName||deviceFor(b.deviceId)?.name||'')}</strong><dl class="nh-facts"><div><dt>${T('备份时间')}</dt><dd>${esc(date(p.completed_at))}</dd></div><div><dt>${T('完整大小')}</dt><dd>${esc(size(p.bytes_known?p.bytes:null))}</dd></div>${!several&&p.usage_known===true?`<div><dt>${T('删除后可释放')}</dt><dd>${esc(size(p.exclusive_bytes))}</dd></div>`:''}</dl>`;}
  async function deleteHistory(id){
    if([...sheets].some(m=>m.deleteID===id))return;
    let b;
    try{b=backupSpec(id);if(b.native.source.kind!=='point')return;
      // One listed version can be several NAS records of the same backup; they are deleted together.
      const group=[b,...(ctx.sameBackup?.(b)||[]).filter(x=>x.id!==id&&x.deviceId===b.deviceId&&x.native?.source?.kind==='point').map(x=>backupSpec(x.id))],several=group.length>1;
      const guards=group.map(x=>sourceGuard(x)),guard=()=>guards.every(ok=>ok()),controller=new AbortController(),owner=identityKey();
      const read=signal=>Promise.all(group.map(async x=>validPoint(await api(pathFor(x),{signal}),x)));
      const blocked=list=>list.some(p=>p.can_delete!==true||p.in_use||p.pinned);
      // A pending entry also deduplicates the initial GET.
      const pending={deleteID:id,valid:()=>guard(),close(){controller.abort();sheets.delete(pending);}};sheets.add(pending);
      let points;
      try{points=await read(controller.signal);}catch(error){if(!guard()||controller.signal.aborted)return;throw error;}finally{sheets.delete(pending);}
      if(!guard()||owner!==identityKey()||controller.signal.aborted)return;
      const ids=new Set(group.map(x=>x.id));
      const last=!S.backups.some(x=>!ids.has(x.id)&&x.deviceId===b.deviceId&&(!x.status||x.status==='available'));
      const notes=[several?T('这个版本在 NAS 上存有 {0} 条记录，会一起删除。',group.length):'',b.backupPolicy==='history'&&points.some(p=>p.baseline)?T('删除后，下一次备份可能需要重新完整传输。'):'',last?T('这是此设备最后一份可用备份。删除后需要重新备份。'):''];
      const m=confirmation('删除这份历史备份？',pointTarget(b,points[0],several),'将永久删除 NAS 上选中的这份历史备份，无法撤销。此版本将无法浏览、导出或恢复；不会删除手机内容、其他版本或整个保存文件夹。实际释放空间不等于完整备份大小。','输入设备名称确认',b.deviceName||deviceFor(b.deviceId)?.name,notes.filter(Boolean).map(text=>`<p class="nh-risk">${text}</p>`).join(''),undefined,guard);
      m.deleteID=id;
      const render=m.render;m.render=()=>{render();m.find('submit').disabled ||=blocked(points);};m.render();
      if(blocked(points))m.error(new Error(t('这个版本目前不能删除（已固定保留、正在使用或设备正忙）。')));
      m.find('refresh').onclick=()=>m.work(async()=>{m.clear();const fresh=await read(m.signal);if(!m.valid())return;points=fresh;m.uncertain=false;m.find('target').innerHTML=pointTarget(b,points[0],several);});
      m.find('submit').onclick=()=>m.work(async()=>{
        if(m.uncertain||!m.reviewed()||blocked(points))return;
        const observed=points,fresh=await read(m.signal);
        if(!m.valid())return;
        if(blocked(fresh)||fresh.some((p,i)=>p.revision!==observed[i].revision)){points=fresh;m.clear();m.find('target').innerHTML=pointTarget(b,points[0],several);throw changed(t('备份状态已变化，请刷新并重新确认。'));}
        let done=0;
        try{
          for(const [i,x] of group.entries()){
            // Deleting one record renumbers the others kept in the same place, so later ones are read again.
            const now=i?validPoint(await api(pathFor(x),{signal:m.signal}),x):fresh[0];
            if(!m.valid())return;
            if(blocked([now]))throw changed(t('备份状态已变化，请刷新并重新确认。'));
            const result=await mutate(pathFor(x),{revision:now.revision,confirm:x.id},'DELETE',{signal:m.signal});
            if(!m.valid())return;
            if(result?.ok!==true)throw new Error(t('未收到操作确认，请先刷新核实结果，不要重复提交。'));
            done++;
          }
        }catch(error){
          if(!done){m.uncertain=true;m.clear();m.error(error,true);return;}
          m.close(true);if(S.bsel===id)S.bsel=null;ctx.fail?.(new Error(t('这个版本没有删完，NAS 上还留着一部分。请在列表里再删一次。')));await onChanged();await ctx.onHistoryDeleted?.(id);return;
        }
        m.close(true);if(S.bsel===id)S.bsel=null;ctx.toast?.(T('已删除这份历史备份。'));await onChanged();await ctx.onHistoryDeleted?.(id);
      });
    }catch(error){if(error?.name!=='AbortError'&&!authError(error))ctx.fail?.(error);}
  }

  function filesView(life,b){
    const {find}=life,path=pathFor(b),current=b.native.source.kind==='current',guard=sourceGuard(b,true);
    let hint=deviceStamp(deviceFor(b.deviceId)),point=null,page=null,revision='',offsets=[0],cursors=[''],index=0,mode='photos',appID='',appName='',dir=appRoot,busy=false,needsRefresh=false;
    const sourceValid=()=>guard()&&(!current||hint===deviceStamp(deviceFor(b.deviceId)));
    const live=selected=>life.valid()&&sourceValid()&&page===selected&&!busy&&!needsRefresh;
    const requests=createSelectionRequests(),viewer=mediaViewer(ctx);let preview=null;
    function mediaError(error){
      if(!life.valid())return;if(authError(error))return;
      if([404,409,423,429].includes(error.status)){invalidate();needsRefresh=true;find('status').textContent=t('请刷新后重试');life.error(new Error(errorCopy(error)));render();}
    }
    const downloaded=()=>ctx.toast?.(T('已交给浏览器，请在下载列表查看。'));
    function status(text,detail=''){find('status').textContent=text;find('status').setAttribute('title',detail||text);}
    function loadingTiles(){
      if(page)return;
      const list=find('list');list.replaceChildren();list.className=mode==='apps'?'nh-file-list':'nh-gallery';
      for(let i=0;i<(mode==='apps'?4:25);i++){
        const tile=document.createElement('div');tile.className=mode==='apps'?'nh-skeleton-row':'nh-tile nh-skeleton';tile.setAttribute('aria-hidden','true');if(mode!=='apps')tile.append(glyphBox('nh-thumb-placeholder',glyphs.photo));list.append(tile);
      }
    }
    const media=createMedia(find('scroll'),()=>life.valid()&&sourceValid()&&!!page&&!busy&&!needsRefresh,mediaError);
    function closePreview(){preview?.close();preview=null;}
    function invalidate(){requests.cancel();closePreview();media.reset();page=null;revision='';offsets=[0];cursors=[''];index=0;busy=false;find('list').replaceChildren();render();}
    function clearFolderDownload(){const link=find('folder-download');link.hidden=true;link.removeAttribute('href');}
    life.destroy=()=>{requests.cancel();closePreview();media.destroy();clearFolderDownload();find('list').replaceChildren();};
    life.update=()=>{if(!guard()){invalidate();life.error(changed(t('备份来源已变化，请关闭窗口并刷新列表。')));life.close();return;}
      const next=deviceStamp(deviceFor(b.deviceId));if(current&&hint!==next){hint=next;invalidate();needsRefresh=true;find('status').textContent=t('文件清单已变化，请刷新后重新浏览。');render();}};
    life.visibility=()=>{life.update();if(life.valid())media.refresh();};
    function render(){
      const selected=page,link=find('folder-download'),app=appID,folder=dir,rev=revision;
      const canDownload=()=>!!selected&&mode==='apps'&&!!app&&appID===app&&dir===folder&&revision===rev&&live(selected);
      clearFolderDownload();
      if(canDownload()){
        link.setAttribute('href',current?nativeCurrentFolderURL(b.deviceId,rev,app,folder):nativeHistoryFolderURL(b.id,b.deviceId,rev,app,folder));link.hidden=false;
      }
      link.onclick=event=>{if(!canDownload()){event.preventDefault();clearFolderDownload();return;}downloaded();};
      for(const node of find('category').querySelectorAll('button')){node.disabled=needsRefresh;node.setAttribute('aria-pressed',String(node.getAttribute('data-mode')===mode));}
      for(const node of find('crumbs').querySelectorAll('button'))node.disabled=needsRefresh;
      find('prev').disabled=busy||!page||index===0||needsRefresh;find('next').disabled=busy||!(page?.has_more??!!page?.next_offset)||needsRefresh;find('refresh').disabled=false;
      find('list').setAttribute('aria-busy',String(busy));find('list').inert=busy;
      find('status').setAttribute('data-loading',String(busy));
      const listing=mode==='apps'&&!appID,shown=page?(listing?page.apps||[]:page.entries).length:0;
      const pageLabel=page?.total_known===false?'{0}–{1} / …':'{0}–{1} / {2}';
      find('page').textContent=!page||!shown?'':t(pageLabel,number(page.offset+1),number(page.offset+shown),number(page.total));
    }
    function crumbs(){
      const nav=find('crumbs');nav.replaceChildren();nav.hidden=mode!=='apps'||!appID;if(nav.hidden)return;
      const folders=dir.split('/').slice(1),parts=[[t('全部 App'),'','',appRoot]];
      if(appID){parts.push([appName||appID,appID,appName,appRoot]);folders.forEach((name,i)=>parts.push([name,appID,appName,[appRoot,...folders.slice(0,i+1)].join('/')]));}
      parts.forEach(([label,id,name,target],i)=>{
        const last=i===parts.length-1,node=document.createElement(last?'span':'button');node.className='nh-crumb';node.textContent=label;
        if(last)node.setAttribute('aria-current','page');else{node.type='button';node.onclick=()=>enter(id,name,target);}
        if(i){const mark=document.createElement('span');mark.className='nh-crumb-mark';mark.setAttribute('aria-hidden','true');mark.textContent='›';nav.append(mark);}
        nav.append(node);
      });
    }
    function enter(id,name,target){if(!life.valid()||needsRefresh)return;appID=id;appName=name;dir=target;return load(0,0,true);}
    function urlFor(entry,inline=false){return current?nativeCurrentFileURL(b.deviceId,revision,entry.file_id,inline):nativeHistoryFileURL(b.id,b.deviceId,revision,entry.file_id,inline);}
    function download(entry,selectedPage){
      const link=document.createElement('a');link.className='nh-button nh-icon-button';
      link.innerHTML=iconContent('download','下载原件');link.setAttribute('aria-label',t('下载原件')+' '+fileName(entry));link.setAttribute('title',t('下载原件'));
      link.setAttribute('download','');link.setAttribute('href',urlFor(entry));
      link.onclick=event=>{if(!live(selectedPage)){event.preventDefault();return;}downloaded();};return link;
    }
    function nodeFor(entry){
      const kind=nativeHistoryMediaKind(entry);
      const node=document.createElement(kind==='image'?'img':'canvas');node.hidden=true;node.setAttribute('data-nh-media',urlFor(entry,true));node.setAttribute('data-nh-kind',kind);
      if(kind==='image'){node.alt='';node.decoding='async';}
      else{node.setAttribute('role','img');node.setAttribute('aria-label',t('视频'));}return node;
    }
    function detail(entry,selectedPage,opener){
      if(!live(selectedPage))return;
      closePreview();const items=selectedPage.entries.filter(item=>nativeHistoryMediaKind(item));
      preview=viewer.open({items,index:items.indexOf(entry),opener,valid:()=>live(selectedPage),
        name:fileName,kind:nativeHistoryMediaKind,downloadLabel:'下载原件',downloadURL:item=>urlFor(item),
        read:(item,options)=>readNativeHistoryMedia(urlFor(item,true),options),poster:item=>media.poster(urlFor(item,true)),
        info:item=>[['类型',t(nativeHistoryMediaKind(item)==='video'?'视频':'照片')],['位置',item.relative_path]],
        onBytes:bytes=>media.reserve(bytes),onError:mediaError,onDownload:downloaded,onClose:()=>{if(live(selectedPage))media.refresh();}
      });
    }
    function glyphBox(className,html){const box=document.createElement('span');box.className=className;box.setAttribute('aria-hidden','true');box.innerHTML=html;return box;}
    function entryRow(icon,title,total,open){
      const row=document.createElement('button'),text=document.createElement('span'),name=document.createElement('strong'),info=document.createElement('small');
      row.type='button';row.className='nh-entry';text.className='nh-entry-text';name.textContent=title;name.setAttribute('title',title);info.textContent=t('{0} 个文件',number(total));text.append(name,info);
      row.append(icon,text,glyphBox('nh-entry-more',glyphs.more));row.onclick=open;return row;
    }
    function appRow(app,selected){
      const icon=glyphBox('nh-app-icon',app.icon?'':iosAppIcon('AppDomain-'+app.id)||glyphs.app);
      if(app.icon){const image=document.createElement('img');image.alt='';image.decoding='async';image.src=app.icon;icon.append(image);}
      return entryRow(icon,app.name||app.id,app.count,()=>live(selected)?enter(app.id,app.name,appRoot):undefined);
    }
    function folderRow(folder,selected){
      const row=document.createElement('div'),link=document.createElement('a'),app=appID,target=dir+'/'+folder.name,rev=revision;
      row.className='nh-file-row';
      const open=entryRow(glyphBox('nh-file-icon',glyphs.folder),folder.name,folder.count,()=>live(selected)?enter(app,appName,target):undefined);
      link.className='nh-button nh-icon-button';link.innerHTML=iconContent('download','下载文件夹');link.setAttribute('download','');link.setAttribute('title',t('下载文件夹'));link.setAttribute('aria-label',t('下载文件夹')+' '+folder.name);
      link.setAttribute('href',current?nativeCurrentFolderURL(b.deviceId,rev,app,target):nativeHistoryFolderURL(b.id,b.deviceId,rev,app,target));
      link.onclick=event=>{if(!live(selected)||appID!==app||revision!==rev){event.preventDefault();return;}downloaded();};
      row.append(open,link);return row;
    }
    function fileInfo(entry,selected,opener){
      if(!live(selected))return;
      if(nativeHistoryMediaKind(entry))return detail(entry,selected,opener);
      closePreview();
      const m=modal('查看',`<div class="nh-file-info"><h3>${esc(fileName(entry))}</h3><p>${esc(entry.relative_path)}</p></div>`,button('close','关闭')+`<a class="nh-button" data-h="download" download>${T('下载原件')}</a>`,()=>live(selected));
      const link=m.find('download');link.setAttribute('href',urlFor(entry));link.onclick=event=>{if(!m.valid()){event.preventDefault();return;}downloaded();};
      m.destroy=()=>{link.removeAttribute('href');if(live(selected))opener.focus();};preview=m;
    }
    function fileRow(entry,selected){
      const row=document.createElement('div'),main=document.createElement('button'),name=document.createElement('span');row.className='nh-file-row';main.className='nh-file-main';main.type='button';
      name.textContent=fileName(entry);name.setAttribute('title',name.textContent);main.setAttribute('aria-label',t('查看')+' '+name.textContent);
      main.append(glyphBox('nh-file-icon',glyphs.file),name);main.onclick=()=>fileInfo(entry,selected,main);
      row.append(main,download(entry,selected));return row;
    }
    function tile(entry,selected){
      const row=document.createElement('div'),open=document.createElement('button');row.className='nh-tile';
      open.className='nh-photo';open.type='button';open.setAttribute('aria-label',fileName(entry));open.setAttribute('title',fileName(entry));open.setAttribute('data-preview','loading');
      open.append(glyphBox('nh-thumb-placeholder',glyphs.photo),nodeFor(entry));
      if(nativeHistoryMediaKind(entry)==='video'){
        const duration=document.createElement('span');duration.className='nh-duration';duration.setAttribute('aria-hidden','true');
        open.append(glyphBox('nh-video-mark',glyphs.video),duration);
      }
      open.onclick=()=>detail(entry,selected,open);row.append(open);return row;
    }
    function paint(){
      closePreview();media.reset();
      const list=find('list'),selected=page,listing=mode==='apps'&&!appID,folders=mode==='apps'&&!listing&&page.offset===0?page.folders||[]:[];
      list.replaceChildren();list.className=mode==='apps'?'nh-file-list':'nh-gallery';
      if(listing)for(const app of page.apps||[])list.append(appRow(app,selected));
      for(const folder of folders)list.append(folderRow(folder,selected));
      if(folders.length&&page.foldersTruncated){const note=document.createElement('p');note.className='nh-note';note.textContent=t('文件夹较多，只列出前 {0} 个。',number(folders.length));list.append(note);}
      if(!listing)for(const entry of page.entries)list.append(mode==='apps'?fileRow(entry,selected):tile(entry,selected));
      if(!list.children.length){const empty=document.createElement('p');empty.className='nh-empty';empty.textContent=t(mode==='photos'?'暂无照片':mode==='videos'?'暂无视频':listing?'这份备份里没有 App 共享文件。':'此文件夹为空');list.append(empty);}
      crumbs();render();media.refresh();
    }
    function pause(signal){
      return new Promise(resolve=>{
        const done=()=>{clearTimeout(timer);signal.removeEventListener('abort',done);resolve();};
        const timer=setTimeout(done,1000);signal.addEventListener('abort',done,{once:true});if(signal.aborted)done();
      });
    }
    async function load(offset=0,nextIndex=0,reset=false,cursor=''){
      if(!life.valid()||!guard()||busy&&!reset||needsRefresh&&!reset)return;
      life.update();if(!life.valid()||!sourceValid())return;
      if(reset){invalidate();needsRefresh=false;if(mode!=='apps'){appID='';appName='';dir=appRoot;}crumbs();}
      closePreview();const request=requests.begin();busy=true;find('error').hidden=true;
      status(t(mode==='apps'?'正在整理 App 文件…':mode==='videos'?'正在整理视频…':'正在整理照片…'),t('NAS 正在后台准备这一批，离开页面也会继续。'));loadingTiles();render();
      const valid=()=>life.valid()&&sourceValid()&&request.current();
      try{
        if(!current){point=validPoint(await api(path,{signal:request.signal}),b);if(!valid())return;
          if(point.state!=='normal'||point.encryption!=='unencrypted')throw new Error(t('仅正常且未加密的历史备份可浏览文件；加密或未知状态仍可按可用性整份导出。'));}
        const params=new URLSearchParams({category:mode==='apps'?'all':mode,q:'',offset:String(offset),scope:mode==='apps'?'apps':'album'});if(appID){params.set('app',appID);params.set('dir',dir);}if(revision)params.set('revision',revision);
        if(mode!=='apps'&&cursor)params.set('cursor',cursor);
        let data,pendingRevision=revision,retries=0;
        while(valid()){
          try{data=await api(path+'/files?'+params,{signal:request.signal});}
          catch(error){
            if(!valid())return;
            if(!['aborted','network_error'].includes(error.code))throw error;
            if(++retries>3)throw Object.assign(new Error(t('暂时无法读取进度，请刷新重试；NAS 上已开始的准备不会因此取消。')),{code:error.code,status:error.status});
            status(t('正在重新连接…'),t('连接暂时中断，正在重新读取后台进度…'));await pause(request.signal);continue;
          }
          if(!valid())return;retries=0;
          if(data.udid!==b.deviceId||data.point_id!==(current?'':b.id)||data.store_id!==(current?'':b.native.source.store_id)||
             data.revision&&(!fingerprint(data.revision)||pendingRevision&&data.revision!==pendingRevision))throw changed(t('备份来源已变化，请关闭窗口并刷新列表。'));
          if(data.revision)pendingRevision=data.revision;
          if(data.state!=='loading'){
            if(mode==='apps'||data.entries.length||!data.has_more)break;
            params.set('cursor',data.next_cursor);params.set('revision',data.revision);
          }
          status(mode==='apps'&&data.scanned>0?t('已检查 {0} 条 · 后台准备中',number(data.scanned)):t(mode==='apps'?'正在整理 App 文件…':mode==='videos'?'正在整理视频…':'正在整理照片…'),t('NAS 正在后台准备这一批，离开页面也会继续。')+(data.scanned>0?' '+t('这一批已检查 {0} 条记录，准备好后自动显示。',number(data.scanned)):''));
          await pause(request.signal);
        }
        if(!valid())return;
        if(!fingerprint(data.revision))throw changed(t('备份来源已变化，请关闭窗口并刷新列表。'));
        if(mode!=='apps'&&!data.entries.length&&!data.has_more&&page?.entries.length&&nextIndex===index+1){
          page={...page,total:data.total,total_known:true,has_more:false,next_offset:0,next_cursor:''};
        }else{
          page=data;revision=data.revision;index=nextIndex;offsets=offsets.slice(0,index+1);offsets[index]=offset;cursors=cursors.slice(0,index+1);cursors[index]=cursor;
        }
        status('');busy=false;paint();find('scroll').scrollTop=0;
      }catch(error){if(!valid())return;invalidate();needsRefresh=error.status===409;status(t('请刷新后重试'));life.error(Object.assign(new Error(errorCopy(error)),{status:error.status,code:error.code}));render();}
      finally{if(valid()){busy=false;render();}}
    }
    for(const node of find('category').querySelectorAll('button'))node.onclick=()=>{
      if(!life.valid()||needsRefresh)return;
      const next=node.getAttribute('data-mode');if(next===mode)return;
      mode=next;appID='';appName='';dir=appRoot;return load(0,0,true);
    };
    find('refresh').onclick=()=>load(0,0,true);
    find('prev').onclick=()=>index>0?load(offsets[index-1],index-1,false,cursors[index-1]):undefined;find('next').onclick=()=>(page?.has_more??!!page?.next_offset)?load(page.next_offset,index+1,false,page.next_cursor||''):undefined;
    void load(0,0,true);
  }

  // Bounded lazy media uses the exact native reader (same-origin, fixed canonical URL,
  // 32 MiB image bound, one-byte video probe) and the existing cancellable HEIC worker.
  function createMedia(viewport,valid,onError){
    const queue=createWorkQueue(4),records=new Map(),visible=new Set(),limit=48*1024**2;let watcher=null,epoch=0,memory=0,previewBytes=0;
    function release(node){const record=records.get(node);if(!record)return;records.delete(node);node.hidden=true;node.parentElement?.setAttribute('data-preview','loading');node.onload=node.onerror=null;node.removeAttribute('src');record.controller.abort();clearTimeout(record.timer);
      memory-=record.bytes;if(record.url)URL.revokeObjectURL(record.url);
      if(record.video){record.video.pause();record.video.removeAttribute('src');record.video.load();}
      if(node.tagName==='CANVAS'){node.width=0;node.height=0;}}
    function unwatch(){watcher?.disconnect();watcher=null;}
    function reset(){epoch++;unwatch();visible.clear();queue.reset();for(const node of [...records.keys()])release(node);}
    function trim(bytes){
      if(bytes+previewBytes>limit)throw new Error('Preview exceeds media budget');
      for(const offscreen of [true,false])for(const [node,old] of records){
        if(memory+bytes+previewBytes<=limit)return;
        if(old.bytes&&(!offscreen||!visible.has(node)))release(node);
      }
    }
    async function thumbnail(blob,current){
      const bitmap=await createImageBitmap(blob),canvas=document.createElement('canvas');
      try{
        if(!current())return null;
        if(!bitmap.width||!bitmap.height)throw new Error(t('预览暂不可用，请下载原件。'));
        const scale=Math.min(1,320/Math.max(bitmap.width,bitmap.height));
        canvas.width=Math.max(1,Math.round(bitmap.width*scale));canvas.height=Math.max(1,Math.round(bitmap.height*scale));
        while(current()){
          canvas.getContext('2d').drawImage(bitmap,0,0,canvas.width,canvas.height);
          const image=await new Promise(resolve=>canvas.toBlob(resolve,'image/png'));
          if(!current())return null;
          if(!image?.size)throw new Error(t('预览暂不可用，请下载原件。'));
          // 单页最多100张，给32 MiB原图预览留出空间。
          if(image.size<=128*1024)return image;
          if(canvas.width===1&&canvas.height===1)throw new Error(t('预览暂不可用，请下载原件。'));
          canvas.width=Math.max(1,Math.floor(canvas.width/2));canvas.height=Math.max(1,Math.floor(canvas.height/2));
        }
        return null;
      }finally{bitmap.close();canvas.width=0;canvas.height=0;}
    }
    function load(node){
      if(!valid())return;
      let record=records.get(node);
      if(!record)record={controller:new AbortController(),bytes:0,started:false,queued:false,ready:false};
      records.delete(node);records.set(node,record);
      if(record.started||record.queued)return;
      const version=epoch;record.queued=true;node.hidden=true;node.parentElement?.setAttribute('data-preview','loading');node.parentElement?.querySelector('.nh-preview-error')?.remove();
      queue.add(async signal=>{
        record.queued=false;
        const current=()=>valid()&&version===epoch&&records.get(node)===record&&node.isConnected&&!record.controller.signal.aborted;
        if(!current())return;
        record.started=true;
        const abort=()=>record.controller.abort();signal.addEventListener('abort',abort,{once:true});if(signal.aborted)abort();
        record.timer=setTimeout(()=>{if(current())failure(node,new Error(t('预览暂不可用，请下载原件。')));},20000);
        try{
          if(!current())return;
          const video=node.getAttribute('data-nh-kind')==='video';
          let result=await readNativeHistoryMedia(node.getAttribute('data-nh-media'),{signal:record.controller.signal,video,thumbnail:!video});if(!current())return;
          if(video){
            const decoder=document.createElement('video');record.video=decoder;decoder.muted=true;decoder.playsInline=true;decoder.preload='auto';
            await new Promise((resolve,reject)=>{
              const done=error=>{record.controller.signal.removeEventListener('abort',cancel);decoder.onloadedmetadata=decoder.onloadeddata=decoder.onseeked=decoder.onerror=null;error?reject(error):resolve();};
              const cancel=()=>done(new DOMException('Aborted','AbortError'));record.controller.signal.addEventListener('abort',cancel,{once:true});
              decoder.onloadedmetadata=()=>{try{decoder.currentTime=Number.isFinite(decoder.duration)&&decoder.duration>0?Math.min(.1,decoder.duration/2):0;}catch(error){done(error);}};
              decoder.onloadeddata=decoder.onseeked=()=>{if(!decoder.seeking&&decoder.readyState>=2)done();};decoder.onerror=()=>done(new Error(t('预览暂不可用，请下载原件。')));decoder.src=result;decoder.load();
            });
            if(!current())return;if(!decoder.videoWidth||!decoder.videoHeight)throw new Error(t('预览暂不可用，请下载原件。'));
            const scale=Math.min(1,240/Math.max(decoder.videoWidth,decoder.videoHeight)),width=Math.max(1,Math.round(decoder.videoWidth*scale)),height=Math.max(1,Math.round(decoder.videoHeight*scale));
            trim(width*height*4);record.bytes=width*height*4;memory+=record.bytes;node.width=width;node.height=height;node.getContext('2d').drawImage(decoder,0,0,width,height);
            const duration=node.parentElement?.querySelector('.nh-duration');
            if(duration&&Number.isFinite(decoder.duration)&&decoder.duration>0){const seconds=Math.floor(decoder.duration),minutes=Math.floor(seconds/60);duration.textContent=(minutes>=60?Math.floor(minutes/60)+':'+String(minutes%60).padStart(2,'0'):String(minutes))+':'+String(seconds%60).padStart(2,'0');}
            decoder.pause();decoder.removeAttribute('src');decoder.load();record.video=null;record.ready=true;node.hidden=false;node.parentElement?.setAttribute('data-preview','ready');
          }else{
            const small=result.nativeThumbnail===true;
            result=await decodeNativeImage(result,{signal:record.controller.signal,thumbnail:true});if(!current())return;
            // 服务端小图已不超过 320 像素，直接显示，不再经画布重编码。
            if(!small||result.size>128*1024)result=await thumbnail(result,current);if(!current())return;
            trim(result.size);record.url=URL.createObjectURL(result);record.bytes=result.size;memory+=result.size;
            node.onload=()=>{if(current()){record.ready=true;node.hidden=false;node.parentElement?.setAttribute('data-preview','ready');clearTimeout(record.timer);}};
            node.onerror=()=>{if(current())failure(node,new Error(t('预览暂不可用，请下载原件。')));};node.src=record.url;
          }
        }catch(error){if(current())failure(node,error);}
        finally{if(!record.url||record.ready)clearTimeout(record.timer);signal.removeEventListener('abort',abort);}
      });
    }
    function failure(node,error){release(node);node.hidden=true;const parent=node.parentElement;if(parent){parent.setAttribute('data-preview','error');if(!parent.querySelector('.nh-preview-error')){const hint=document.createElement('span');hint.className='nh-preview-error';hint.innerHTML=glyphs.info;hint.setAttribute('title',t('预览暂不可用，请下载原件。'));hint.setAttribute('aria-label',t('预览暂不可用，请下载原件。'));parent.append(hint);}}onError(error);}
    return {reset,destroy:reset,poster(src){for(const [node,record] of records)if(record.ready&&record.url&&node.getAttribute('data-nh-media')===src)return record.url;return '';},reserve(bytes){if(bytes>limit)throw new Error('Preview exceeds media budget');previewBytes=bytes;trim(0);},refresh(){
      unwatch();if(document.hidden||!valid()||typeof IntersectionObserver!=='function')return;
      const observer=new IntersectionObserver(entries=>{if(document.hidden||watcher!==observer||!valid())return;
        for(const entry of entries){const node=entry.target.querySelector('[data-nh-media]');if(!node)continue;
          if(entry.isIntersecting){visible.add(node);load(node);}else{visible.delete(node);if(!records.get(node)?.ready)release(node);}
        }
      },{root:viewport,rootMargin:'320px 0px'});
      watcher=observer;for(const node of viewport.querySelectorAll('[data-nh-media]'))watcher.observe(node.parentElement);
    }};
  }

  const CHECK_REASONS={metadata_missing:'必要元数据或清单缺失',metadata_invalid:'必要元数据或清单无效',not_finished:'备份未标记为完成',timeout:'检查超时',cancelled:'检查已取消',
    read_failed:'无法读取备份',resource_limit:'达到读取限制',unsafe_source:'备份来源包含不支持的路径或对象',unsupported_check:'不支持的检查范围',encrypted_manifest:'需要已保存的备份密码才能读取加密清单',
    unsupported_records:'清单包含不支持的条目类型',invalid_records:'清单包含无效文件编号',missing_objects:'清单引用的文件对象缺失',content_mismatch:'文件内容与清单记录不一致',
    password_invalid:'已保存的备份密码无法解开这份备份',source_changed:'检查期间来源发生变化',process_restarted:'应用重启，检查未完成',unknown_source_time:'无法确认这份备份原本的完成时间'};
  function evidence(result){
    if(!result?.state)return t('没有检查记录。');
    const label={passed:'检查通过',issues:'检查发现问题',unavailable:'检查未完成',running:'正在检查'};
    const scope=result.kind||result.scope,at=result.checked_at||(result.state!=='running'&&Date.parse(result.completed_at)>0?result.completed_at:'');
    const content=scope==='manifest'&&result.depth==='content',counts=[];
    const add=(n,key)=>{if(count(n)&&n>0)counts.push(t(key,number(n)));};
    if(scope==='manifest'&&result.state!=='running'){
      add(result.objects_checked,'核对 {0} 个文件');add(result.missing_objects,'缺失 {0} 个');add(result.size_mismatches,'{0} 个大小不同（仅提醒）');
      if(content){add(result.objects_hashed,'比对内容 {0} 个');add(result.digest_mismatches,'{0} 个内容不一致');add(result.objects_without_digest,'{0} 个无校验值未核验');}
    }
    const reason=CHECK_REASONS[result.reason]?t(CHECK_REASONS[result.reason]):result.reason||'';
    return [t(content?'内容核验':scope==='manifest'?'清单检查':scope==='quick'?'快速检查':'检查记录'),t(label[result.state]||'检查未完成'),reason,...counts,at?date(at):''].filter(Boolean).join(' · ');
  }
  function manageView(life,b){
    const {find}=life,current=b.native.source.kind==='current';
    if(current){currentTools(life,b);return;}
    const path=pathFor(b),guard=sourceGuard(b);let point=null,preview=null,check=null,exported=null,downloadRequested=false,busy=false,timer;
    const requests=createSelectionRequests();
    const running=()=>check?.result?.state==='running',exportLive=()=>exported&&['ready','streaming'].includes(exported.state);
    function clear(){point=null;preview=null;check=null;exported=null;downloadRequested=false;find('details').replaceChildren();find('affected').replaceChildren();render();}
    life.destroy=()=>{clearTimeout(timer);requests.cancel();clear();};
    life.update=()=>{if(!guard()){clear();life.error(changed(t('备份来源已变化，请关闭窗口并刷新列表。')));life.close();}};
    life.visibility=()=>{clearTimeout(timer);if(!document.hidden&&life.valid())void load();};
    function render(){
      find('pin').querySelector('.rx').textContent=t(point?.pinned?'取消固定':'固定保留');find('pin').disabled=busy||!point?.can_pin||!!preview||running();
      find('check-start').disabled=find('check-content').disabled=busy||!point?.can_check||point.in_use||running()||!!preview;find('check-cancel').hidden=!running();find('check-cancel').disabled=busy||!point;
      find('export-start').disabled=busy||!point?.can_export||exportLive()||!!preview;
      find('unpin').hidden=!preview;find('unpin-confirm').disabled=busy||!preview;find('unpin-discard').disabled=busy;
      find('export').hidden=!exported;find('export-cancel').hidden=!exportLive();find('export-cancel').disabled=busy;find('refresh').disabled=busy;
      find('delete').disabled=busy||point?.can_delete!==true||point.in_use||point.pinned;
      const blocked=!point?'':point.delete_block_reason==='latest'?'这是最新的一份备份，下次增量备份要以它为基础，不能删除。':point.pinned?'这个版本已固定保留，取消固定后才能删除。':point.in_use?'这个版本正在使用，用完后才能删除。':point.can_delete!==true?'设备正忙（可能正在备份或检查），结束后刷新再试。':'';
      find('delete-reason').textContent=blocked&&t(blocked);find('delete-reason').hidden=!blocked;
      const shown=new Set(),lines=[];
      const note=(result,key)=>{const text=evidence(result);if(shown.has(text))return;shown.add(text);lines.push(key?t(key,text):text);};
      note(check?check.result:point?.review_attempt||point?.review||point?.check);
      if(point?.review_attempt?.state)note(point.review_attempt,'最近检查记录：{0}');
      if(point?.review?.state)note(point.review,'上次完成的检查：{0}');
      if(check&&!check.saved&&!running()||point?.review_save_failed)lines.push(t('检查结果未可靠保存，请刷新核实。'));
      find('check-result').textContent=lines.join('\n');
      const link=find('export-download'),can=!busy&&!downloadRequested&&exported?.can_download&&exported.state==='ready'&&Date.parse(exported.expires_at)>Date.now();link.hidden=!can;
      if(can)link.setAttribute('href',`/api/backup-export/${exported.id}/download`);else link.removeAttribute('href');
      if(exported){const labels={ready:'导出已准备，请在链接过期前下载。',streaming:'服务器正在传输，请在浏览器中查看下载。',transferred:'服务器传输已结束，请在浏览器中确认文件已保存。',expired:'导出链接已过期，请重新准备。',cancelled:'导出已取消。',failed:'导出未完成，请重新准备。'};
        find('export-result').textContent=[t(labels[exported.state]),exported.state==='ready'&&!exported.can_download?t('其他导出正在传输，请稍后刷新。'):'',downloadRequested&&exported.state==='ready'?t('下载已交给浏览器，请刷新查看服务器传输结果。'):'',exported.download_error||''].filter(Boolean).join(' ');}
    }
    function paintPoint(){
      find('details').innerHTML=fact('备份时间',date(point.completed_at))+(point.bytes_known?fact('完整大小',size(point.bytes)):'')+(point.usage_known===true?fact('本版本新增占用',size(point.added_bytes))+fact('删除后可释放',size(point.exclusive_bytes)):'')+
        (['encrypted','unencrypted'].includes(point.encryption)?fact('加密状态',t(point.encryption==='encrypted'?'已加密':'未加密')):'')+
        fact('保留状态',[t(point.pinned?'已固定保留':'未固定'),point.baseline?t('增量基线'):'',point.in_use?t('正在使用'):''].filter(Boolean).join(' · '));
    }
    function schedule(){clearTimeout(timer);if(life.valid()&&!document.hidden&&(running()||exportLive()))timer=setTimeout(()=>void load(),3000);}
    async function load(){
      if(!life.valid()||!guard()||busy)return;const request=requests.begin();busy=true;preview=null;find('error').hidden=true;render();
      const valid=()=>life.valid()&&guard()&&request.current();
      try{
        const fresh=validPoint(await api(path,{signal:request.signal}),b);if(!valid())return;
        if(point&&point.revision!==fresh.revision){preview=null;check=null;}
        point=fresh;paintPoint();
        try{const data=await api(path+'/check',{signal:request.signal});if(!valid())return;check=data;}catch(error){if(error.status!==410)throw error;check=null;}
        if(exported){try{const data=await api(path+'/exports/'+enc(exported.id),{signal:request.signal});if(!valid())return;exported=data;}catch(error){if(error.status!==410)throw error;exported=null;downloadRequested=false;}}
        if(valid())find('status').textContent='';
      }catch(error){if(valid()){clear();life.error(error);}}
      finally{if(valid()){busy=false;render();schedule();}}
    }
    async function perform(action){
      if(!life.valid()||!guard()||busy||!point)return;
      if(action==='pin'&&(!point.can_pin||running()||preview)||action==='unpin'&&!preview||(action==='start'||action==='start-content')&&(!point.can_check||point.in_use||running()||preview)||action==='cancel'&&!running()||action==='export'&&(!point.can_export||exportLive()||preview)||action==='export-cancel'&&!exportLive())return;
      busy=true;clearTimeout(timer);find('error').hidden=true;render();let submitted=false,refresh=false;
      try{
        const fresh=validPoint(await api(path,{signal:life.signal}),b);if(!life.valid()||!guard())return;
        if(fresh.revision!==point.revision){point=fresh;preview=null;paintPoint();throw changed(t('备份状态已变化，请刷新并重新确认。'));}
        const opts={signal:life.signal};let result;
        if(action==='pin'&&point.pinned){
          if(!fresh.can_pin||running())return;
          submitted=true;result=await mutate(path+'/pin-preview',{revision:point.revision,pinned:false},'POST',opts);
          if(!life.valid()||!guard())return;preview=result;find('unpin-warning').textContent=t('取消固定后，保留策略可能自动清理 {0} 份备份。请核对后确认。',number(result.affected_count));
          find('affected').replaceChildren();for(const p of result.points){const row=document.createElement('div');row.setAttribute('class','rw');row.textContent=date(p.completed_at);find('affected').append(row);}
        }else if(action==='pin'||action==='unpin'){
          if(!fresh.can_pin||running()||action==='unpin'&&preview.revision!==fresh.revision)return;
          submitted=true;await mutate(path+'/pin',action==='pin'?{revision:fresh.revision,pinned:true}:{revision:preview.revision,pinned:false,token:preview.token},'POST',opts);refresh=true;
        }else if(action==='start'||action==='start-content'){
          const depth=action==='start'?'manifest':'content';
          if(!fresh.can_check||fresh.in_use)return;submitted=true;result=await mutate(path+'/check',{revision:fresh.revision,action:'start',depth},'POST',opts);
          if(!life.valid()||!guard())return;check={id:result.id,saved:false,result:{kind:'manifest',depth,state:'running'}};refresh=true;
        }else if(action==='cancel'){
          const active=await api(path+'/check',opts);if(!life.valid()||!guard())return;if(active.id!==check.id||active.result.state!=='running'){check=active;throw changed(t('备份状态已变化，请刷新并重新确认。'));}
          submitted=true;await mutate(path+'/check',{action:'cancel',id:check.id},'POST',opts);refresh=true;
        }else if(action==='export'){
          if(!fresh.can_export)return;submitted=true;result=await mutate(path+'/exports',{},'POST',opts);if(!life.valid()||!guard())return;exported=result;downloadRequested=false;
        }else if(action==='export-cancel'){
          submitted=true;result=await mutate(path+'/exports/'+enc(exported.id),{},'DELETE',opts);if(!life.valid()||!guard())return;exported=result;refresh=true;
        }
      }catch(error){if(life.valid()){point=null;preview=null;life.error(error);find('status').textContent=t(submitted?'未收到操作确认，请先刷新核实结果，不要重复提交。':'备份状态已变化，请刷新并重新确认。');}}
      finally{busy=false;if(life.valid()){render();schedule();}}
      if(refresh&&life.valid()&&guard()){preview=null;await onChanged();await load();}
    }
    for(const [name,action] of [['pin','pin'],['unpin-confirm','unpin'],['check-start','start'],['check-content','start-content'],['check-cancel','cancel'],['export-start','export'],['export-cancel','export-cancel']])find(name).onclick=()=>perform(action);
    find('unpin-discard').onclick=()=>{if(!busy){preview=null;render();}};find('refresh').onclick=load;find('delete').onclick=()=>deleteHistory(b.id);
    find('export-download').onclick=event=>{if(!life.valid()||!guard()||busy||downloadRequested||!exported?.can_download||Date.parse(exported.expires_at)<=Date.now()){event.preventDefault();return;}downloadRequested=true;schedule();queueMicrotask(()=>{if(life.valid())render();});};
    void load();
  }

  function pendingRead(key,guard){
    if([...sheets].some(m=>m.openingKey===key))return null;
    const controller=new AbortController(),owner=identityKey(),scope=viewScope();
    const pending={openingKey:key,signal:controller.signal,valid:()=>!stopped&&!!S.user&&identityKey()===owner&&scope===viewScope()&&guard(),close(){controller.abort();sheets.delete(pending);}};
    sheets.add(pending);return pending;
  }
  async function currentSource(id,signal){
    const [settings,history]=await Promise.all([api(`devices/${enc(id)}/settings`,{signal}),api(`devices/${enc(id)}/history-policy-status`,{signal})]);
    const source=history.current_source;if(!source||!['current','point'].includes(source.kind)||source.available!==true)throw new Error(t('暂无可用备份'));
    return {settings,source,stamp:JSON.stringify([settings.storage?.nativePath,source])};
  }
  function currentTarget(id,data){return `<strong>${esc(deviceFor(id)?.name||id)}</strong><p>${T(data.source.kind==='point'?'当前使用的历史备份':'当前备份')}</p><p>${T('保存目录')}</p><code>${esc(data.settings.storage?.nativePath||'—')}</code>`;}
  function currentFacts(data){
    const path=data.settings.storage?.nativePath;
    return (data.source.kind==='point'?`<div class="rw"><div class="rx">${T('当前使用的历史备份')}</div></div>`:'')+
      (path?`<div class="rw"><div class="rx">${T('保存目录')}<small class="wr">${esc(path)}</small></div></div>`:'');
  }
  function currentTools(life,b){
    let reading=false,hint=deviceStamp(deviceFor(b.deviceId));const {find}=life,guard=sourceGuard(b);
    life.destroy=()=>{find('details').replaceChildren();find('recent').replaceChildren();find('recent-block').hidden=true;find('delete-current').disabled=find('unpack').disabled=true;};
    async function load(){if(!life.valid()||!guard()||reading)return;reading=true;find('error').hidden=true;find('details').replaceChildren();find('delete-current').disabled=find('unpack').disabled=true;try{const data=await currentSource(b.deviceId,life.signal);if(!life.valid()||!guard())return;find('details').innerHTML=currentFacts(data);find('delete-current').disabled=data.source.kind!=='current'||data.source.can_delete!==true;find('unpack').disabled=false;}
      catch(error){life.error(error);}finally{reading=false;}}
    find('delete-current').onclick=()=>deleteCurrent(findBackup(b.id)?b.id:b.deviceId);find('unpack').onclick=()=>unpackBackup(b.deviceId);find('refresh').onclick=load;
    life.update=()=>{if(!deviceFor(b.deviceId)||!guard()){life.close();return;}const next=deviceStamp(deviceFor(b.deviceId));if(next!==hint){hint=next;void load();}paintRecent();};
    let recentStamp='';
    function paintRecent(){const items=[...recent.values()].reverse().filter(op=>op.udid===b.deviceId),stamp=JSON.stringify(items);if(stamp===recentStamp)return;recentStamp=stamp;const list=find('recent');list.replaceChildren();find('recent-block').hidden=!items.length;
      for(const op of items){const node=document.createElement('button'),running=op.state==='running',done=op.state==='succeeded';node.type='button';node.className='rw tap';
        node.innerHTML=`<div class="rx">${T('在 NAS 上解包')}<small>${esc(date(op.started_at))}</small></div>${running?'<span class="sp"></span>':''}<span class="rv${running||done?'':' dn'}">${T(running?'进行中':done?'已完成':'失败')}</span><span class="cv">${glyphs.more}</span>`;
        node.onclick=()=>operationStatus(op);list.append(node);}}
    paintRecent();void load();
  }
  async function deleteCurrent(id){
    if([...sheets].some(m=>m.currentID===id))return;
    try{const b=backupSpec(id);if(b.native.source.kind!=='current'||findBackup(id)&&b.canDelete!==true)return;
      const guard=sourceGuard(b),pending=pendingRead('delete-current:'+id,guard);if(!pending)return;
      let data;try{data=await currentSource(b.deviceId,pending.signal);}catch(error){if(!pending.valid()||pending.signal.aborted)return;throw error;}finally{sheets.delete(pending);}
      if(pending.signal.aborted||!pending.valid()||!guard()||data.source.kind!=='current'||data.source.can_delete!==true)return;
      const m=confirmation('删除当前备份',currentTarget(b.deviceId,data),'将永久删除此设备 NAS 上的整份可写当前备份及其目录内的解包文件，无法撤销。保留的历史点不会被删除；不会自动关闭历史模式，不删除手机内容。','输入设备名称确认',b.deviceName,'',undefined,guard);m.currentID=id;let observed=data;
      const render=m.render;m.render=()=>{render();m.find('submit').disabled ||=observed.source.kind!=='current'||observed.source.can_delete!==true;};m.render();
      m.find('refresh').onclick=()=>m.work(async()=>{m.clear();observed=await currentSource(b.deviceId,m.signal);if(!m.valid())return;m.uncertain=false;m.find('target').innerHTML=currentTarget(b.deviceId,observed);});
      m.find('submit').onclick=()=>m.work(async()=>{if(m.uncertain||!m.reviewed())return;const next=await currentSource(b.deviceId,m.signal);if(!m.valid())return;
        if(next.stamp!==observed.stamp||next.source.kind!=='current'||next.source.can_delete!==true){m.clear();observed=next;throw changed(t('备份状态已变化，请刷新并重新确认。'));}
        try{const result=await mutate(`devices/${enc(b.deviceId)}/current-delete`,{confirm_name:m.find('confirm').value},'POST',{signal:m.signal});if(!m.valid())return;if(result?.message_code!=='api.backup_deleted')throw new Error(t('未收到操作确认，请先刷新核实结果，不要重复提交。'));}
        catch(error){m.uncertain=true;m.clear();m.error(error,true);return;}
        m.close(true);ctx.toast?.(T('当前备份已永久删除。'));await onChanged();
      });
    }catch(error){if(error?.name!=='AbortError'&&!authError(error))ctx.fail?.(error);}
  }
  async function unpackBackup(id=S.dev){
    if(!deviceID(id)||!deviceFor(id)||[...sheets].some(m=>m.unpackID===id)||[...recent.values()].some(op=>op.udid===id&&op.kind==='unpack'&&op.state==='running'))return;
    try{const owner=identityKey(),name=deviceFor(id).name,guard=()=>identityKey()===owner&&deviceFor(id)?.name===name;
      const pending=pendingRead('unpack:'+id,guard);if(!pending)return;
      let observed;try{observed=await currentSource(id,pending.signal);}catch(error){if(!pending.valid()||pending.signal.aborted)return;throw error;}finally{sheets.delete(pending);}
      if(pending.signal.aborted||!pending.valid()||!guard()||!S.user)return;
      const m=confirmation('在 NAS 上解包',currentTarget(id,observed),'文件将展开到 NAS 的备份目录，不会下载到当前浏览器，也不会写入手机。','输入设备名称确认',name,`<p>${T('仅支持未加密的备份清单（Manifest.db），不解密或校验备份。需要额外磁盘空间；已有解包目录不会覆盖，备份策略保持不变。')}</p>`,'已核对 NAS 目标目录和磁盘空间',guard);m.unpackID=id;m.find('submit').textContent=t('开始解包');m.find('submit').removeAttribute('data-danger');
      m.find('refresh').onclick=()=>m.work(async()=>{m.clear();const next=await currentSource(id,m.signal);if(!m.valid())return;observed=next;m.find('target').innerHTML=currentTarget(id,next);/* An uncertain accepted operation must not be resubmitted. */});
      m.find('submit').onclick=()=>m.work(async()=>{if(m.uncertain||!m.reviewed())return;const next=await currentSource(id,m.signal);if(!m.valid())return;
        if(next.stamp!==observed.stamp){observed=next;m.clear();m.find('target').innerHTML=currentTarget(id,next);throw changed(t('备份状态已变化，请刷新并重新确认。'));}
        let op;try{op=nativeOperation(await mutate(`devices/${enc(id)}/unpack`,{},'POST',{signal:m.signal}),id,null,'unpack');if(!m.valid())return;}
        catch(error){m.uncertain=true;m.clear();m.error(error,true);return;}
        remember(op);m.close(true);operationStatus(op);await onChanged();
      });
    }catch(error){if(error?.name!=='AbortError'&&!authError(error))ctx.fail?.(error);}
  }
  function remember(op){recent.set(op.operation_id,op);while(recent.size>128)recent.delete(recent.keys().next().value);}
  function operationStatus(initial){
    let op=nativeOperation(initial,initial.udid),timer,finished=false;remember(op);
    const m=modal('在 NAS 上解包',`<strong>${esc(deviceFor(op.udid)?.name||'')}</strong><p>${esc(date(op.started_at))}</p><p data-h="operation" role="status"></p><p>${T('状态记录仅保留在当前服务进程，重启或记录过期后结果为未知，不能据此判断成功。')}</p>`,button('refresh','重新读取状态')+button('close','关闭'),()=>!!deviceFor(op.udid));
    const paint=()=>{const text=op.state==='running'?'后台正在执行，尚未确认完成。离开页面不会取消操作。':op.state==='succeeded'?'后台操作已完成。':op.error_code==='credential_reconciliation_required'?'设备已变更，但本地版本化凭据未完成保存，需要核对；请勿当作完整成功或直接重复提交。':['operation_timeout','operation_interrupted'].includes(op.error_code)?'操作超时或中断，未确认成功；请先核对当前状态，不要直接重复提交。':'操作失败，未确认完成。';m.find('operation').textContent=t(text)+(op.error_code?' ('+op.error_code+')':'');};
    async function read(){await m.work(async()=>{clearTimeout(timer);try{const next=nativeOperation(await api(`devices/${enc(op.udid)}/operations/${enc(op.operation_id)}`,{signal:m.signal}),op.udid,op.operation_id,'unpack');if(!m.valid())return;op=next;remember(op);paint();
          if(op.state==='running'&&!document.hidden)timer=setTimeout(()=>void read(),1000);else if(op.state!=='running'&&!finished){finished=true;await onChanged();}}
        catch(error){if(!m.valid())return;m.find('operation').textContent=t(error.status===404?'记录不存在或服务已重启，操作结果未知。不要据此重试破坏性操作。':'无法读取状态，结果尚未确认。可重新读取，但不要重复提交操作。');m.error(error);}});}
    m.destroy=()=>clearTimeout(timer);m.find('refresh').onclick=read;paint();void read();return m;
  }

  P.archiveFiles=arg=>{let b;try{b=backupSpec(arg);}catch(error){return [t('浏览备份'),`<p class="nh-error">${esc(errText(error))}</p>`,{}];}
    return shell('archiveFiles',arg,'浏览备份',`<details class="nh-help"><summary><strong>${esc(b.deviceName||b.deviceId)}</strong><span class="nh-help-icon" title="${T('浏览备份')}">${iconContent('info','浏览备份')}</span></summary><div class="nh-help-body"><p>${T('只读取 NAS 上的所选备份，不读取手机，也不执行恢复。')}</p><p>${T('这里显示备份里的相册照片和视频，不是手机上的实时相册。只存在 iCloud、手机上没有原件的不在备份里。')}</p><p>${T('App 共享文件夹是各 App 文稿目录里的文件。')}</p><p>${T('HEIC 照片在浏览器内转换预览，不修改原件；无法预览的格式仍可下载。')}</p><p>${T('NAS 正在后台准备这一批，离开页面也会继续。')}</p></div></details><div class="nh-segments" data-h="category" role="group" aria-label="${T('浏览内容')}">${Object.entries(browseModes).map(([id,key])=>`<button type="button" data-mode="${id}" aria-pressed="${id==='photos'}">${T(key)}</button>`).join('')}</div><div class="nh-pathbar"><nav class="nh-crumbs" data-h="crumbs" aria-label="${T('当前位置')}" hidden></nav><a class="nh-button nh-icon-button" data-h="folder-download" title="${T('下载文件夹')}" aria-label="${T('下载文件夹')}" download hidden>${iconContent('download','下载文件夹')}</a></div>`,`<div data-h="list"></div>`,`<div class="nh-controls nh-browser-controls">${iconButton('prev','上一页','previous')}<div class="nh-page-meta"><p class="nh-status" data-h="status" role="status" aria-live="polite"></p><span data-h="page"></span></div>${iconButton('next','下一页','more')}${iconButton('refresh','刷新','refresh')}</div>`);};
  P.archiveManage=arg=>{let b;try{b=backupSpec(arg);}catch(error){return [t('备份管理'),`<p class="nh-error">${esc(errText(error))}</p>`,{}];}
    const current=b.native.source.kind==='current';
    return shell('archiveManage',arg,'备份管理',`<div class="nh-headline"><strong>${esc(b.deviceName||b.deviceId)}</strong>${iconButton('refresh','刷新','refresh')}</div>`,current?`<div class="gp" data-h="details"></div>`+
      `<div class="gp"><button type="button" class="rw tap" data-h="unpack" disabled><span class="ri" style="background:#5856d6">${glyphs.box}</span><div class="rx">${T('在 NAS 上解包')}<small class="wr">${T('文件将展开到 NAS 的备份目录，不会下载到当前浏览器，也不会写入手机。')}</small></div><span class="cv">${glyphs.more}</span></button></div>`+
      `<div data-h="recent-block" hidden><div class="gh">${T('最近操作')}</div><div class="gp" data-h="recent"></div></div>`+
      `${danger('delete-current','删除当前备份')}<p class="gf">${T('永久删除 NAS 上的这份备份和已解包的文件，手机里的内容不受影响。')}</p>`:`<div class="gp" data-h="details"></div>`+
      `<div class="gh">${T('保留状态')}</div><div class="gp">${actionRow('pin','固定保留')}</div><p class="gf">${T('固定后，自动清理旧版本时会跳过这一份。')}</p>`+
      `<div data-h="unpin" hidden><p class="gf dn" data-h="unpin-warning"></p><div class="gp" data-h="affected"></div><div class="gp">${actionRow('unpin-confirm','确认取消固定','','dn')}${actionRow('unpin-discard','取消')}</div></div>`+
      `<div class="gh">${T('备份检查')}</div><div class="gp"><div class="rw"><div class="rx">${T('检查记录')}<small class="wr" data-h="check-result" role="status"></small></div></div>${actionRow('check-start','开始清单检查')}${actionRow('check-content','开始内容核验')}${actionRow('check-cancel','停止检查','hidden')}</div><p class="gf">${T('清单检查：核对清单中的每个文件都在、大小一致；大小不同只作提醒，常见于备份时仍在写入的数据库。')}</p><p class="gf">${T('内容核验：逐个读取文件并与清单记录的 SHA1 比对，耗时较长，在后台以低优先级运行，可随时停止；清单没有校验值的文件记为未核验。')}</p><p class="gf">${T('加密备份需要已保存的备份密码。两种检查都只读取 NAS，不写入手机，离开页面不会停止检查。')}</p>`+
      `<div class="gh">${T('下载备份')}</div><div class="gp">${actionRow('export-start','准备导出')}<div class="rw" data-h="export" hidden><div class="rx"><small class="wr" data-h="export-result" role="status"></small></div></div><a class="rw tap" data-h="export-download" download hidden><div class="rx nh-act">${T('下载备份')}</div></a>${actionRow('export-cancel','取消导出','hidden')}</div><p class="gf">${T('导出链接仅可使用一次，准备后 5 分钟内有效，不支持断点续传。加密备份导出后仍需原备份密码。服务器传输结束不代表浏览器已保存文件。')}</p>`+
      `${danger('delete','删除此版本')}<p class="gf" data-h="delete-reason" hidden></p>`,'');};
  A.deleteHistory=deleteHistory;A.archiveFiles=id=>ctx.go('archiveFiles',id);A.archiveManage=id=>ctx.go('archiveManage',id);A.deleteCurrent=deleteCurrent;A.unpackBackup=unpackBackup;A.archiveOperation=id=>{const op=recent.get(id);if(op)return operationStatus(op);};
  if(OPEN){OPEN.archiveFiles=A.archiveFiles;OPEN.archiveManage=A.archiveManage;}
  return {update,reset,destroy(){reset();stopped=true;observer?.disconnect();document.removeEventListener('visibilitychange',visibility);globalThis.window?.removeEventListener?.('pagehide',pagehide);},messages:HISTORY_MESSAGES};
}
