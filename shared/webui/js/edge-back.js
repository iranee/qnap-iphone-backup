// 添加到主屏幕后没有系统的边缘返回手势。从页面左缘向右拖，页面跟手；
// 拖过三分之一或甩得够快，就按一次这一页自己的返回按钮。
export function installEdgeBack({root,topPage,blocked,key,edge=24}){
  let swipe=null;
  const backButton=page=>{const b=page?.querySelector('.nb .bb');return b&&!b.disabled&&b.offsetParent?b:null};
  const release=page=>{page.style.transition='';page.style.transform=''};
  const finish=done=>{
    const s=swipe;swipe=null;if(!s)return;
    release(s.page);
    if(!done||key()!==s.key)return;
    const page=topPage();
    // 页面被返回、切换掉了就不再按；只是被重绘换了节点时照常返回。
    if(page!==s.page&&s.page.isConnected)return;
    backButton(page)?.click();
  };
  const start=e=>{
    finish(false);
    if(e.touches.length!==1||blocked())return;
    const page=topPage();
    if(!backButton(page)||e.target.closest?.('.pg')!==page)return;
    const p=e.touches[0],from=p.clientX-page.getBoundingClientRect().left;
    if(from<0||from>edge)return;
    swipe={page,key:key(),x:p.clientX,y:p.clientY,width:page.clientWidth,on:false,dx:0,speed:0,lastX:p.clientX,lastT:e.timeStamp};
  };
  const move=e=>{
    if(!swipe)return;
    if(e.touches.length!==1)return finish(false);
    const p=e.touches[0],dx=p.clientX-swipe.x,dy=p.clientY-swipe.y;
    if(!swipe.on){
      if(Math.abs(dx)<6&&Math.abs(dy)<6)return;
      // 先往上下滑、往左滑，或浏览器已经开始滚动页面时，让给正常滚动。
      if(dx<=0||Math.abs(dy)>dx||!e.cancelable){swipe=null;return}
      swipe.on=true;
    }
    if(e.cancelable)e.preventDefault();
    if(!swipe.page.isConnected){
      const page=topPage();
      if(!page||key()!==swipe.key)return finish(false);
      swipe.page=page;
    }
    const dt=e.timeStamp-swipe.lastT;
    if(dt>0)swipe.speed=(p.clientX-swipe.lastX)/dt;
    swipe.lastX=p.clientX;swipe.lastT=e.timeStamp;swipe.dx=Math.max(0,dx);
    swipe.page.style.transition='none';
    swipe.page.style.transform=`translateX(${swipe.dx}px)`;
  };
  const end=()=>{if(swipe)finish(swipe.on&&(swipe.dx>swipe.width/3||swipe.speed>.5&&swipe.dx>edge))};
  root.addEventListener('touchstart',start,{passive:true});
  root.addEventListener('touchmove',move,{passive:false});
  root.addEventListener('touchend',end,{passive:true});
  root.addEventListener('touchcancel',()=>finish(false),{passive:true});
}
