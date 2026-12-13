'use strict';
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {test}=require('node:test');
const {boot,root}=require('./i18n-test-helpers');
const cases=JSON.parse(fs.readFileSync(path.join(root,'../i18n/testdata/locale-cases.json'),'utf8'));
for(const {input,expected} of cases) test('locale fixture '+JSON.stringify(input),()=>{
 const app=boot({languages:[input,'zh-CN']});
 assert.equal(app.api.getLocale(),expected||'zh-CN');
 app.api.setLocale('zh-CN');
 assert.equal(app.api.setLocale(input),Boolean(expected));
 assert.equal(app.api.getLocale(),expected||'zh-CN');
});
test('isolated helper without server locale follows a valid cookie and repairs conflicting storage',()=>{
 const app=boot({cookie:'iphonebackup_lang=zh-CN',stored:{iphonebackup_lang:'en'}});
 assert.equal(app.api.getLocale(),'zh-CN');assert.equal(app.values.iphonebackup_lang,'zh-CN');
});
test('legacy preference migrates once and unchanged preferences do not rewrite',()=>{
 const app=boot({stored:{iphonebackup_guide_lang:'zh'}});
 assert.equal(app.api.getLocale(),'zh-CN');assert.equal(app.values.iphonebackup_lang,'zh-CN');
 const writes=app.storageWrites.length,cookies=app.cookieWrites.length;
 app.api.setLocale('zh-CN');app.window.dispatchEvent({type:'focus'});
 assert.equal(app.storageWrites.length,writes);assert.equal(app.cookieWrites.length,cookies);
});
test('storage and cookie failures remain independent',()=>{
 assert.equal(boot({cookie:'iphonebackup_lang=zh-CN',storageReadThrows:true}).api.getLocale(),'zh-CN');
 const app=boot({stored:{iphonebackup_lang:'zh-CN'},cookieReadThrows:true,cookieWriteThrows:true});
 assert.equal(app.api.getLocale(),'zh-CN');app.api.setLocale('en');assert.equal(app.values.iphonebackup_lang,'en');
 const blocked=boot({cookie:'iphonebackup_lang=en',cookieWriteThrows:true});
 blocked.api.setLocale('zh-CN');blocked.window.dispatchEvent({type:'focus'});
 assert.equal(blocked.api.getLocale(),'zh-CN','unchanged unwritable cookie must not undo current choice');
 const noStorage=boot({storageWriteThrows:true});noStorage.api.setLocale('zh-CN');
 assert.match(noStorage.document.cookie,/iphonebackup_lang=zh-CN/);
});
test('same-origin storage synchronization changes locale once without a write loop',()=>{
 const app=boot();const writes=app.storageWrites.length;
 app.values.iphonebackup_lang='zh-CN';app.document.cookie='iphonebackup_lang=zh-CN';
 app.window.dispatchEvent({type:'storage',key:'iphonebackup_lang',newValue:'zh-CN',storageArea:app.window.localStorage});
 assert.equal(app.api.getLocale(),'zh-CN');assert.equal(app.storageWrites.length,writes);
 assert.equal(app.events.filter(e=>e.type==='iphonebackup:localechange').length,1);
 app.window.dispatchEvent({type:'storage',key:'iphonebackup_lang',newValue:'zh-CN'});
 assert.equal(app.events.filter(e=>e.type==='iphonebackup:localechange').length,1);
 app.api.fetch('/api/status');assert.equal(new Headers(app.requests[0].opts.headers).get('Accept-Language'),'zh-CN');
});
test('invalid, unrelated, stale and session-storage events preserve a valid choice',()=>{
 const app=boot({cookie:'iphonebackup_lang=zh-CN'});
 for(const event of [
  {key:'other',newValue:'en'}, {key:'iphonebackup_lang',newValue:'en-<script>'},
  {key:null,newValue:null},{key:'iphonebackup_lang',newValue:'en',storageArea:{}},
  {key:'iphonebackup_lang',newValue:'en'}
 ]) app.window.dispatchEvent({type:'storage',...event});
 assert.equal(app.api.getLocale(),'zh-CN');
});
test('returning page adopts changed shared cookie without reviving stale preference',()=>{
 const app=boot({stored:{iphonebackup_lang:'en'}});
 app.document.cookie='iphonebackup_lang=zh-CN';app.window.dispatchEvent({type:'pageshow'});
 assert.equal(app.api.getLocale(),'zh-CN');assert.equal(app.values.iphonebackup_lang,'zh-CN');
 app.document.cookie='iphonebackup_lang=en';app.window.dispatchEvent({type:'focus'});
 assert.equal(app.api.getLocale(),'en');
});
test('a removed preference cannot validate an older queued storage event',()=>{
 const app=boot();app.values.iphonebackup_lang='zh-CN';app.api.setLocale('en');
 delete app.values.iphonebackup_lang;
 app.window.dispatchEvent({type:'storage',key:'iphonebackup_lang',newValue:'zh-CN'});
 assert.equal(app.api.getLocale(),'en');assert.match(app.document.cookie,/iphonebackup_lang=en/);
});
test('unreadable storage requires the shared cookie to corroborate an event',()=>{
 const app=boot();app.values.iphonebackup_lang='zh-CN';app.api.setLocale('en');
 app.window.localStorage.getItem=()=>{throw Error('blocked');};
 app.window.dispatchEvent({type:'storage',key:'iphonebackup_lang',newValue:'zh-CN'});
 assert.equal(app.api.getLocale(),'en');
 app.document.cookie='iphonebackup_lang=zh-CN';
 app.window.dispatchEvent({type:'storage',key:'iphonebackup_lang',newValue:'zh-CN'});
 assert.equal(app.api.getLocale(),'zh-CN');
});

const appLocation={protocol:'https:',pathname:'/notifications'};
const settle=()=>new Promise(resolve=>setImmediate(resolve));
for(const systemLocale of ['en','zh-CN','en-GB','zh-Hans']) test('server general locale overrides stale browser preferences: '+systemLocale,()=>{
 const expected=systemLocale.startsWith('en')?'en':'zh-CN';
 for(const old of ['en','zh-CN','ja','corrupt','%E0%A4%A']) {
  const app=boot({systemLocale,cookie:'iphonebackup_lang='+old,stored:{iphonebackup_lang:old,iphonebackup_guide_lang:old},languages:[expected==='en'?'zh-CN':'en'],location:appLocation});
  assert.equal(app.api.getLocale(),expected);
  assert.equal(app.document.documentElement.lang,expected);
  assert.equal(app.values.iphonebackup_lang,expected);
  assert.match(app.document.cookie,new RegExp('iphonebackup_lang='+expected+'(?:;|$)'));
  assert.equal(app.requests.length,0,'initial render uses the supplied server locale');
 }
});

for(const type of ['focus','pageshow','storage']) test('server-backed '+type+' sync reads API instead of trusting stale cookie/storage',async()=>{
 for(const initial of ['en','zh-CN']) {
  const selected=initial==='en'?'zh-CN':'en';
  const app=boot({systemLocale:initial,cookie:'iphonebackup_lang='+initial,stored:{iphonebackup_lang:initial},location:appLocation});
  let resolveRequest;
  app.window.fetch=(url,opts)=>{app.requests.push({url,opts});return new Promise(resolve=>{resolveRequest=resolve;});};
  const event={type,key:'iphonebackup_lang',newValue:initial,storageArea:app.window.localStorage};
  app.window.dispatchEvent(event);
  app.window.dispatchEvent({type:'focus'});
  assert.equal(app.requests.length,1,'concurrent events share the pending preference request');
  assert.equal(app.requests[0].url,'/api/preferences/language');
  assert.equal(app.requests[0].opts.method||'GET','GET');
  assert.equal(app.requests[0].opts.cache,'no-store');
  assert.equal(app.api.getLocale(),initial,'do not change language before the server responds');
  assert.equal(app.document.documentElement.dataset.systemLocale,initial);
  resolveRequest({ok:true,json:async()=>({language:selected,locale:selected})});
  await settle();
  assert.equal(app.api.getLocale(),selected);
  assert.equal(app.document.documentElement.dataset.systemLocale,selected);
  assert.equal(app.values.iphonebackup_lang,selected);
  assert.match(app.document.cookie,new RegExp('iphonebackup_lang='+selected+'(?:;|$)'));
  assert.equal(app.events.filter(event=>event.type==='iphonebackup:localechange').length,1);
  app.api.fetch('/api/status');
  assert.equal(new Headers(app.requests.at(-1).opts.headers).get('Accept-Language'),selected);
 }
});

test('failed server-backed synchronization preserves language and can retry without adopting old local values',async()=>{
 for(const handler of [
  async()=>{throw Error('offline');},
  async()=>({ok:false,json:async()=>({language:'en'})}),
  async()=>({ok:true,json:async()=>{throw Error('bad JSON');}}),
  async()=>({ok:true,json:async()=>({language:'ja'})})
 ]) {
  const app=boot({systemLocale:'zh-CN',location:appLocation});
  app.document.cookie='iphonebackup_lang=en';app.values.iphonebackup_lang='en';
  app.window.fetch=handler;
  app.window.dispatchEvent({type:'focus'});await settle();
  assert.equal(app.api.getLocale(),'zh-CN');
  assert.equal(app.document.documentElement.dataset.systemLocale,'zh-CN');
  assert.equal(app.document.documentElement.lang,'zh-CN');
  assert.equal(app.events.filter(event=>event.type==='iphonebackup:localechange').length,0);
  let retries=0;
  app.window.fetch=async()=>{retries++;return {ok:true,json:async()=>({language:'en',locale:'en'})};};
  app.window.dispatchEvent({type:'pageshow'});await settle();
  assert.equal(retries,1,'failure must release the in-flight synchronization guard');
  assert.equal(app.api.getLocale(),'en');
 }
});

test('login keeps its rendered locale without overwriting newer shared preferences or fetching authenticated APIs',()=>{
 for(const initial of ['zh-CN','en']) {
  const selected=initial==='en'?'zh-CN':'en';
  const app=boot({systemLocale:initial,location:{protocol:'https:',pathname:'/login'}});
  app.document.cookie='iphonebackup_lang='+selected;app.values.iphonebackup_lang=selected;
  const writes=app.storageWrites.length,cookies=app.cookieWrites.length;
  for(const type of ['focus','pageshow','storage']) app.window.dispatchEvent({type,key:'iphonebackup_lang',newValue:selected});
  assert.equal(app.api.getLocale(),initial);
  assert.equal(app.requests.length,0);
  assert.equal(app.values.iphonebackup_lang,selected);
  assert.equal(app.document.cookie,'iphonebackup_lang='+selected);
  assert.equal(app.storageWrites.length,writes,'old login tabs must not rebroadcast a stale preference');
  assert.equal(app.cookieWrites.length,cookies);
 }
});
