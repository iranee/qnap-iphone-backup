import test from 'node:test';
import assert from 'node:assert/strict';
import {searchApps} from '../webui/js/app-search.js';

const apps=[
  {id:'com.tencent.xin',name:'微信'},
  {id:'com.alipay.iphoneclient',name:'支付宝'},
  {id:'com.tencent.QQMusic',name:'QQ音乐'},
  {id:'com.xiamenair.app',name:'厦门航空'},
  {id:'com.example.green',name:'绿色笔记'},
  {id:'com.example.bank',name:'招商银行'},
  {id:'com.apple.mobileslideshow',name:'Photos'},
  {id:'com.example.wx',name:'WX Tools'},
  {id:'com.example.cq',name:'重庆地铁'},
  {id:'com.example.only-id',name:''},
];
const names=query=>searchApps(apps,query).map(app=>app.name||app.id);

test('an empty query keeps the list as it is',()=>{
  assert.equal(searchApps(apps,''),apps);
  assert.equal(searchApps(apps,"  ' "),apps);
});
test('full pinyin, initials, a mix of both and a half-typed last syllable all find the app',()=>{
  for(const query of ['weixin','weix','wxin','wei','wei xin',"wei'xin",'微x','微xin','ＷＥＩＸＩＮ'])assert.deepEqual(names(query),['微信'],query);
  assert.deepEqual(names('zhifubao'),['支付宝']);
  assert.deepEqual(names('zfb'),['支付宝']);
  assert.deepEqual(names('zhfb'),['支付宝']);
  assert.deepEqual(names('fubao'),['支付宝']);
  assert.deepEqual(names('qqyinyue'),['QQ音乐']);
  assert.deepEqual(names('qqyy'),['QQ音乐']);
  assert.deepEqual(names('hangkong'),['厦门航空']);
});
test('characters with two common readings match either one',()=>{
  assert.deepEqual(names('yinyue'),['QQ音乐']);
  assert.deepEqual(names('yinle'),['QQ音乐']);
  assert.deepEqual(names('xiamen'),['厦门航空']);
  assert.deepEqual(names('yinhang'),['招商银行']);
  assert.deepEqual(names('chongqing'),['重庆地铁']);
});
test('the u-umlaut can be typed as v or as u',()=>{
  assert.deepEqual(names('lvse'),['绿色笔记']);
  assert.deepEqual(names('luse'),['绿色笔记']);
});
test('a name or identifier that contains the text comes before pinyin and loose matches',()=>{
  assert.deepEqual(names('wx'),['WX Tools','微信']);
  assert.deepEqual(names('COM.TENCENT'),['微信','QQ音乐']);
  assert.deepEqual(names('only-id'),['com.example.only-id']);
  assert.deepEqual(names('photos'),['Photos']);
  assert.deepEqual(names('wxtools'),['WX Tools']);
});
test('loose matching tolerates skipped letters in the name and in its pinyin',()=>{
  assert.deepEqual(names('phts'),['Photos']);
  assert.deepEqual(names('wexin'),['微信']);
  assert.deepEqual(names('zhifbao'),['支付宝']);
});
test('loose matching also covers one part of the identifier, after loose name matches',()=>{
  assert.deepEqual(names('tncnt'),['微信','QQ音乐']);
  assert.deepEqual(names('qmusc'),['QQ音乐']);
  assert.deepEqual(names('alpay'),['支付宝']);
  assert.deepEqual(names('slidshow'),['Photos']);
  assert.deepEqual(names('only-d'),['com.example.only-id']);
});
test('unrelated text, short fragments and letters spread across identifier parts find nothing',()=>{
  assert.deepEqual(names('zzzz'),[]);
  assert.deepEqual(names('cmtncnt'),[]);
  assert.deepEqual(names('tnc'),[]);
  assert.deepEqual(names('cmexmp'),[]);
  assert.deepEqual(names('weixinx'),[]);
  assert.deepEqual(names('x'.repeat(300)),[]);
});
