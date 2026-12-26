import {decodeNativeImage} from './native-image.js?v=1.3.0-20261224-native-1';

const viewers=new WeakMap();

// 来源负责校验地址；查看器只在当前已加载的列表内切换。
export function mediaViewer(ctx){
  if(viewers.has(ctx))return viewers.get(ctx);
  const {SC,t,esc,ic}=ctx;
  const T=(key,...args)=>esc(t(key,...args));
  let active=null;
  function open(source){
    if(!source.valid()||!Number.isInteger(source.index)||source.index<0||source.index>=source.items.length)return null;
    active?.close();
    const items=source.items.slice(),opener=source.opener||document.activeElement;
    const e=document.createElement('div');e.className='vw';e.setAttribute('role','dialog');e.setAttribute('aria-modal','true');e.setAttribute('aria-label',t('照片'));
    e.innerHTML=`<div class="vt"><button type="button" data-v="close" aria-label="${T('关闭')}">${ic('x',18)}</button><div><b></b><small></small></div><span style="width:36px"></span></div><button type="button" class="ar l" data-v="prev" aria-label="${T('上一个')}">${ic('back',22)}</button><button type="button" class="ar r" data-v="next" aria-label="${T('下一个')}">${ic('chev',22)}</button><div class="vg"></div><div class="vn" hidden></div><div class="vn" hidden></div><div class="vb"><a class="vd" download>${ic('dl',24)}${T(source.downloadLabel||'下载')}</a><button type="button" data-v="info">${ic('info',24)}${T('信息')}</button></div>`;
    const find=name=>e.querySelector(`[data-v="${name}"]`),stage=e.querySelector('.vg'),title=e.querySelector('b'),counter=e.querySelector('small'),link=e.querySelector('.vd'),zoom=pinchZoom(stage),[before,after]=e.querySelectorAll('.vn');
    let closed=false,index=-1,record=null,infoSheet=null,guardTimer,x=0,y=0,swipe=false,dragging=false,slideTimer=0,finish=null;
    function valid(){return !closed&&active===session&&e.isConnected&&source.valid();}
    function update(){if(valid())return true;close(false);return false;}
    function backdrop(url){const on=typeof url==='string'&&url.startsWith('blob:');stage.style.backgroundImage=on?`url("${url}")`:'';stage.style.backgroundSize=on?'contain':'';stage.style.backgroundPosition=on?'center':'';stage.style.backgroundRepeat=on?'no-repeat':'';}
    // 相邻的两张只在拖动和滑动时露出，用的是列表里已有的小图；还没有小图的先转圈。
    function neighbours(on){
      for(const [node,i] of [[before,index-1],[after,index+1]]){
        const item=on?items[i]:null,url=item?source.poster?.(item):'',ready=typeof url==='string'&&url.startsWith('blob:');
        node.style.backgroundImage=ready?`url("${url}")`:'';node.innerHTML=item&&!ready?'<span class="sp"></span>':'';node.hidden=!item;
      }
    }
    function place(dx,ms=0){
      const width=e.clientWidth+20;
      for(const [node,at] of [[before,-1],[stage,0],[after,1]]){
        node.style.transition=ms?`transform ${ms}ms cubic-bezier(.22,.8,.3,1)`:'';
        node.style.transform=at||dx||ms?`translate3d(${at*width+dx}px,0,0)`:'';
      }
    }
    function rest(){clearTimeout(slideTimer);slideTimer=0;finish=null;swipe=dragging=false;place(0);neighbours(false);}
    // 先滑到位再换图：滑出去的一直是原图，滑进来的小图正是换图后最先显示的那张。
    function settle(step){
      dragging=false;
      const target=index+step,go=step&&target>=0&&target<items.length,ms=globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches?0:260;
      finish=()=>{rest();if(go)void show(target);};
      if(!ms)return finish();
      place(go?-step*(e.clientWidth+20):0,ms);slideTimer=setTimeout(finish,ms);
    }
    function clearMedia(){
      backdrop('');const old=record;record=null;if(!old)return;
      old.controller.abort();clearTimeout(old.timer);
      if(old.node){old.node.onload=old.node.onerror=old.node.onloadeddata=null;if(old.video)old.node.pause();old.node.removeAttribute('src');if(old.video)old.node.load();}
      if(old.url)URL.revokeObjectURL(old.url);
      if(old.charged)source.onBytes?.(0);
    }
    function closeInfo(){if(infoSheet){ctx.shut(infoSheet);infoSheet=null;}}
    function close(restoreFocus=true){
      if(closed)return;const focus=restoreFocus&&source.valid();closed=true;
      clearInterval(guardTimer);clearTimeout(slideTimer);observer?.disconnect();document.removeEventListener('keydown',key,true);document.removeEventListener('visibilitychange',visibility);globalThis.window?.removeEventListener?.('pagehide',pagehide);
      closeInfo();clearMedia();link.removeAttribute('href');stage.replaceChildren();e.remove();
      if(active===session)active=null;
      if(focus&&opener?.isConnected)opener.focus({preventScroll:true});
      source.onClose?.();
    }
    function errorText(error){
      const messages={
        heic_input_invalid:'这张 HEIC 照片的数据不完整，可以下载原件查看。',
        heic_decoder_unavailable:'照片解码组件未能加载，请刷新页面后重试。',
        heic_parse_failed:'无法读取这张 HEIC 照片的格式，可以下载原件查看。',
        heic_dimensions_limit:'这张 HEIC 照片超过 3200 万像素，暂不支持在线预览。',
        heic_decode_failed:'这张 HEIC 照片解码失败，可以下载原件查看。',
        heic_render_failed:'这张 HEIC 照片解码失败，可以下载原件查看。',
        heic_timeout:'照片解码超时，可以下载原件查看。',
        media_input_limit:'照片文件过大，可以下载原件查看。',
        media_read_failed:'文件读取失败，请重试或下载原件。',
        media_decode_failed:'浏览器无法显示这个文件，可以下载后查看。',
        media_timeout:'文件预览超时，请重试或下载原件。',
        live_media_read_failed:'无法从手机读取文件，请检查连接后重试。',
        live_media_changed:'照片已变化，请刷新相册后重试。',
        'api.busy':'手机正忙，请稍后再试。',live_busy:'手机正忙，请稍后再试。'
      };
      if(Object.hasOwn(messages,error?.code))return t(messages[error.code]);
      if(Number.isInteger(error?.status)&&error.status>=400)return t('预览请求失败（HTTP {0}），可以下载后查看。',error.status);
      if(error?.name==='TypeError')return t('文件读取失败，请重试或下载原件。');
      return t('无法预览这个文件，可以下载后查看。');
    }
    function failure(error,r){
      if(record!==r||!update())return;
      clearMedia();const hint=document.createElement('p');hint.className='nh-preview-error';hint.textContent=errorText(error);stage.replaceChildren(hint);
      source.onError?.(error);
    }
    async function show(next){
      if(!update()||!Number.isInteger(next))return;
      const i=Math.max(0,Math.min(items.length-1,next));if(i===index)return;
      rest();closeInfo();clearMedia();zoom.reset();index=i;
      const item=items[i],r={controller:new AbortController(),video:source.kind(item)==='video'};record=r;
      const signal=r.controller.signal,current=()=>record===r&&!signal.aborted&&update();
      title.textContent=source.name(item);counter.textContent=`${i+1} / ${items.length}`;e.setAttribute('aria-label',source.name(item));
      find('prev').style.visibility=i?'':'hidden';find('prev').disabled=i===0;
      find('next').style.visibility=i<items.length-1?'':'hidden';find('next').disabled=i===items.length-1;
      stage.innerHTML='<span class="sp"></span>';link.removeAttribute('href');
      // 原图到达前先铺上列表里已有的小图。
      backdrop(source.poster?.(item));
      r.timer=setTimeout(()=>failure({code:'media_timeout'},r),20000);
      try{
        link.setAttribute('href',source.downloadURL(item));
        let result=await source.read(item,{signal,video:r.video});if(!current())return;
        if(!r.video){
          result=await decodeNativeImage(result,{signal});if(!current())return;
          if(!(result instanceof Blob)||!result.size||result.size>32*1024**2)throw new Error('Preview exceeds image limit');
          source.onBytes?.(result.size);r.charged=true;r.url=URL.createObjectURL(result);
        }
        const node=document.createElement(r.video?'video':'img');r.node=node;
        if(r.video){node.controls=true;node.playsInline=true;node.preload='metadata';}else node.alt=source.name(item);
        node.onerror=()=>{if(current())failure({code:'media_decode_failed'},r);};
        node[r.video?'onloadeddata':'onload']=()=>{if(current())backdrop('');};
        node.src=r.video?result:r.url;stage.replaceChildren(node);
        // 浏览器不许带声音自动播放时改为静音播放，声音在播放条上打开。
        if(r.video&&!document.hidden)node.play().catch(error=>{if(error?.name==='NotAllowedError'&&current()){node.muted=true;node.play().catch(()=>{});}});
      }catch(error){if(current())failure(error,r);}
      finally{clearTimeout(r.timer);}
    }
    function info(){
      if(!update()||index<0||infoSheet)return;
      const item=items[index],fields=source.info(item);
      infoSheet=ctx.sheet(`<h3>${esc(source.name(item))}</h3><div class="gp" style="margin-top:12px">${fields.map(([label,value])=>`<div class="rw"><div class="rx">${T(label)}</div><span class="rv">${esc(String(value??''))}</span></div>`).join('')}</div><button type="button" class="bt g" data-no>${T('关闭')}</button>`);
      infoSheet.querySelector('[data-no]').onclick=()=>{closeInfo();find('info').focus({preventScroll:true});};
      const backdrop=infoSheet.querySelector('.bk');if(backdrop)backdrop.onclick=closeInfo;
    }
    function key(event){
      if(!update())return;
      if(infoSheet&&!infoSheet.isConnected)infoSheet=null;
      if(infoSheet&&event.key==='Escape'){event.preventDefault();event.stopImmediatePropagation();closeInfo();find('info').focus({preventScroll:true});return;}
      if(SC.querySelector('.shw:not(.off)'))return;
      if(event.key==='Escape'){event.preventDefault();event.stopImmediatePropagation();close();}
      else if(['ArrowLeft','ArrowRight'].includes(event.key)&&!['INPUT','TEXTAREA','SELECT','VIDEO'].includes(event.target?.tagName)){
        event.preventDefault();event.stopImmediatePropagation();void show(index+(event.key==='ArrowLeft'?-1:1));
      }else if(event.key==='Tab'){
        e.classList.remove('hd');
        const nodes=[...e.querySelectorAll('button,a')].filter(node=>!node.disabled&&node.style.visibility!=='hidden'),at=nodes.indexOf(document.activeElement);
        event.preventDefault();nodes[(at+(event.shiftKey?-1:1)+nodes.length)%nodes.length]?.focus({preventScroll:true});
      }
    }
    function visibility(){if(update()&&document.hidden&&record?.video)record.node?.pause();}
    const pagehide=()=>close(false),observer=typeof MutationObserver==='function'?new MutationObserver(update):null;
    const session={close,go:step=>show(index+Number(step)),info,update};active=session;
    find('close').onclick=()=>close();find('prev').onclick=()=>show(index-1);find('next').onclick=()=>show(index+1);find('info').onclick=info;
    link.onclick=event=>{if(!update()){event.preventDefault();return;}source.onDownload?.();};
    // 视频底部播放条上的拖动留给播放器。
    const onPlayerBar=event=>event.target?.tagName==='VIDEO'&&event.touches[0].clientY>event.target.getBoundingClientRect().bottom-72;
    e.addEventListener('touchstart',event=>{
      // 上一次还没滑完又来一指：多指时弹回去，单指时直接落位接着滑。
      if(dragging)settle(0);else finish?.();
      swipe=event.touches.length===1&&!zoom.on&&!onPlayerBar(event);if(swipe){x=event.touches[0].clientX;y=event.touches[0].clientY;}
    },{passive:true});
    e.addEventListener('touchmove',event=>{
      if(!swipe||event.touches.length!==1)return;
      const dx=event.touches[0].clientX-x,dy=event.touches[0].clientY-y;
      if(!dragging){
        // 浏览器已经接管这次滑动时不跟手，松手后照旧判断；先往上下滑的不算切换。
        if(!event.cancelable||Math.abs(dx)<8&&Math.abs(dy)<8)return;
        if(Math.abs(dx)<=Math.abs(dy)){swipe=false;return;}
        dragging=true;neighbours(true);
      }
      if(event.cancelable)event.preventDefault();
      // 第一张和最后一张外面没有照片，拖起来发紧。
      place((dx>0?index>0:index<items.length-1)?dx:dx/3);
    },{passive:false});
    e.addEventListener('touchend',event=>{
      if(!swipe||event.touches.length||zoom.on)return;swipe=false;
      const dx=event.changedTouches[0].clientX-x,dy=event.changedTouches[0].clientY-y,step=Math.abs(dx)>50&&Math.abs(dx)>Math.abs(dy)*1.5?(dx<0?1:-1):0;
      if(dragging)settle(step);else if(step)void show(index+step);
    },{passive:true});
    e.addEventListener('touchcancel',()=>{swipe=false;if(dragging)settle(0);},{passive:true});
    stage.addEventListener('click',event=>{if(event.target.tagName!=='VIDEO')e.classList.toggle('hd');});
    SC.append(e);observer?.observe(SC,{childList:true,subtree:true,attributes:true,attributeFilter:['class']});
    document.addEventListener('keydown',key,true);document.addEventListener('visibilitychange',visibility);globalThis.window?.addEventListener?.('pagehide',pagehide);
    // 输入框聚焦时页面可能不重绘，仍需检查来源和身份是否变化。
    guardTimer=setInterval(update,250);
    find('close').focus({preventScroll:true});void show(source.index);return session;
  }
  const viewer={open};viewers.set(ctx,viewer);return viewer;
}

// Same gestures and limits as the original overview viewer.
function pinchZoom(stage){
  let s=1,x=0,y=0,g=null;
  const media=()=>stage.querySelector('img,video');
  const paint=()=>{const m=media();if(m)m.style.transform=s>1?`translate(${x}px,${y}px) scale(${s})`:'';};
  const span=ts=>({x:(ts[0].clientX+ts[1].clientX)/2,y:(ts[0].clientY+ts[1].clientY)/2,d:Math.hypot(ts[0].clientX-ts[1].clientX,ts[0].clientY-ts[1].clientY)||1});
  const one=p=>({k:1,x,y,mx:p.clientX,my:p.clientY});
  stage.addEventListener('touchstart',event=>{
    if(event.touches.length===2){const m=span(event.touches);g={k:2,s,x,y,mx:m.x,my:m.y,d:m.d};}
    else g=event.touches.length===1&&s>1?one(event.touches[0]):null;
  },{passive:true});
  stage.addEventListener('touchmove',event=>{
    const m=media();if(!g||!m)return;
    if(g.k===2&&event.touches.length===2){
      const now=span(event.touches),r=stage.getBoundingClientRect(),cx=r.left+r.width/2,cy=r.top+r.height/2,next=Math.max(1,Math.min(5,g.s*now.d/g.d)),k=next/g.s;
      x=now.x-cx-(g.mx-cx-g.x)*k;y=now.y-cy-(g.my-cy-g.y)*k;s=next;
    }else if(g.k===1&&event.touches.length===1){x=g.x+event.touches[0].clientX-g.mx;y=g.y+event.touches[0].clientY-g.my;}
    else return;
    if(event.cancelable)event.preventDefault();
    if(s<=1){s=1;x=y=0;}
    else{const mx=Math.max(0,(m.offsetWidth*s-stage.clientWidth)/2),my=Math.max(0,(m.offsetHeight*s-stage.clientHeight)/2);x=Math.max(-mx,Math.min(mx,x));y=Math.max(-my,Math.min(my,y));}
    paint();
  },{passive:false});
  stage.addEventListener('touchend',event=>{g=event.touches.length===1&&s>1?one(event.touches[0]):null;},{passive:true});
  stage.addEventListener('touchcancel',()=>{g=null;},{passive:true});
  return {get on(){return s>1;},reset(){s=1;x=y=0;g=null;paint();}};
}
