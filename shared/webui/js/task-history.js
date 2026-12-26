import {active} from './ui.js?v=1.3.0-20261224-native-1';

// Explicit history pages stay in memory across live polling and are cleared
// with the authenticated identity. Polling cannot reset the pagination cursor.
export function taskStillUpdating(task){
 return !!task&&(active(task)||task.postProcessing===true||task.nextPreparation==='preparing');
}

export function isMigrationPackageImport(task) {
 return task?.kind==='importbackup'&&(task.migrationPackage===true||!task.deviceId&&task.transport==='local');
}

export function taskVisibleForDevice(task, deviceId) {
 return task.deviceId===deviceId||task.kind==='migration-export'||task.kind==='importbackup';
}

export function createTaskHistory(){
 let head=[],older=new Map(),cursor='',hasMore=false,paged=false;
 const items=()=>[...new Map([...older,...head.map(task=>[task.id,task])]).values()]
  .sort((a,b)=>String(b.createdAt).localeCompare(String(a.createdAt))||String(b.id).localeCompare(String(a.id)));
 const page=value=>({items:Array.isArray(value?.items)?value.items.filter(t=>t&&typeof t.id==='string'):[],cursor:typeof value?.nextCursor==='string'?value.nextCursor:'',more:value?.hasMore===true});
 const retainHead=()=>{for(const task of head)if(['succeeded','failed','cancelled','paused','interrupted'].includes(task.state)&&!taskStillUpdating(task))older.set(task.id,task);};
 return {
  clear(){head=[];older.clear();cursor='';hasMore=false;paged=false;},
  update(value){const p=page(value);if(paged)retainHead();head=p.items;for(const task of head)older.delete(task.id);if(!paged){cursor=p.cursor;hasMore=p.more&&!!cursor;}return items();},
  mergeHistory(value){
   const p=page(value),known=new Set(items().map(task=>task.id));
   // A live poll already supplied the newer task states. The slow archive
   // response can still fill in missing finished tasks and pagination.
   for(const task of p.items)if(!known.has(task.id)&&!taskStillUpdating(task))older.set(task.id,task);
   if(!paged){cursor=p.cursor;hasMore=p.more&&!!cursor;}
   return items();
  },
  updateLive(value){
   const live=page(value).items,ids=new Set(live.map(task=>task.id));
   head=[...live,...head.filter(task=>!ids.has(task.id)&&!taskStillUpdating(task))];
   for(const [id,task] of older)if(ids.has(id)||taskStillUpdating(task))older.delete(id);
   return items();
  },
  beginPage(){retainHead();paged=true;return cursor;},
  append(value){const p=page(value);retainHead();for(const task of p.items)older.set(task.id,task);paged=true;cursor=p.cursor;hasMore=p.more&&!!cursor;return items();},
  remember(task){if(task&&typeof task.id==='string'){older.set(task.id,task);head=head.map(t=>t.id===task.id?task:t);}return items();},
  get nextCursor(){return cursor;},get hasMore(){return hasMore;},get items(){return items();}
 };
}
