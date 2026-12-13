// Observe sentinels inside their actual independently scrolling containers.
// The viewer supplies its busy/error guard; only one pagination read can run.
export function createScrollPager(root,{valid,canLoad,load,viewport}){
 let alive=true,working=false,epoch=0;
 const observers=new Map();
 const callback=entries=>{
  if(!alive||working||!valid())return;
  const entry=entries.find(e=>e.isIntersecting&&e.target.isConnected!==false&&(!root.contains||root.contains(e.target))&&canLoad(e.target.dataset.contentPage));if(!entry)return;
  const version=epoch;working=true;
  Promise.resolve().then(()=>version===epoch&&alive?load(entry.target.dataset.contentPage):undefined).catch(()=>{}).finally(()=>{if(version===epoch){working=false;refresh();}});
 };
 function disconnect(){for(const observer of observers.values())observer.disconnect();observers.clear();}
 function refresh(){disconnect();if(alive&&valid())for(const node of root.querySelectorAll('[data-content-page]'))if(canLoad(node.dataset.contentPage)){const area=viewport||node.closest?.('.tk-photo-results,.tk-chat-list,.tk-note-list,.tk-contact-list,.tk-app-list,.tk-other-files,.tk-message-body,.tk-records-results')||null;let observer=observers.get(area);if(!observer){observer=new IntersectionObserver(callback,{root:area,rootMargin:'180px'});observers.set(area,observer);}observer.observe(node);}}
 return {refresh,reset(){epoch++;working=false;disconnect();},destroy(){alive=false;epoch++;disconnect();}};
}

export function createWheelPager(viewport,{valid,canMove,move}) {
 let alive=true,working=false,amount=0,lastEvent=0,lastTurn=-Infinity;
 const wheel=event=>{
  if(!alive||!valid()||event.ctrlKey||event.metaKey||Math.abs(event.deltaX)>Math.abs(event.deltaY)||!event.deltaY)return;
  if(event.target.closest?.('input,textarea,select,video,[contenteditable="true"]'))return;
  const direction=Math.sign(event.deltaY),bottom=Math.max(0,viewport.scrollHeight-viewport.clientHeight);
  if(direction>0?viewport.scrollTop<bottom-2:viewport.scrollTop>2){amount=0;return;}
  if(!canMove(direction))return;
  const now=Date.now();
  if(now-lastEvent>180||Math.sign(amount)!==direction)amount=0;
  lastEvent=now;
  if(working||now-lastTurn<600)return;
  amount+=event.deltaY*(event.deltaMode===1?16:event.deltaMode===2?viewport.clientHeight:1);
  if(Math.abs(amount)<80)return;
  event.preventDefault();amount=0;working=true;lastTurn=now;
  Promise.resolve().then(()=>alive&&valid()?move(direction):false).then(changed=>{
   if(alive&&changed!==false)viewport.scrollTop=direction>0?1:Math.max(0,viewport.scrollHeight-viewport.clientHeight-1);
  }).catch(()=>{}).finally(()=>{working=false;});
 };
 viewport.addEventListener('wheel',wheel,{passive:false});
 return {destroy(){alive=false;viewport.removeEventListener('wheel',wheel);}};
}

// The prefix must be unchanged before a page can be appended in place.
export function appendItems(target,source,selector){
 const old=[...target.querySelectorAll(selector)],next=[...source.querySelectorAll(selector)];
 if(next.length<old.length||old.some((node,i)=>node.getAttribute(selector.slice(1,-1))!==next[i].getAttribute(selector.slice(1,-1))))return false;
 for(const node of next.slice(old.length))target.append(node);
 return true;
}
