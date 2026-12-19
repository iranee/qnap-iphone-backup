import {PINYIN_FIRST,PINYIN_DIGITS,PINYIN_SYLLABLES,PINYIN_INDEX} from './pinyin-data.js?v=1.1.0-20261219-native-1';

// The table keeps one reading per character; these also have another that names use, e.g. 音乐 and 快乐.
const EXTRA=new Map(('乐le,yue 樂le,yue 行xing,hang 重zhong,chong 长chang,zhang 長chang,zhang 厦xia,sha 廈xia,sha 藏cang,zang 调diao,tiao 調diao,tiao 传chuan,zhuan 傳chuan,zhuan 朝chao,zhao 都dou,du 觉jue,jiao 覺jue,jiao 还hai,huan 還hai,huan 会hui,kuai 會hui,kuai 没mei,mo 沒mei,mo 单dan,shan,chan 單dan,shan,chan 参can,shen,cen 參can,shen,cen 大da,dai 得de,dei 地di,de 的de,di 弹dan,tan 彈dan,tan 度du,duo 和he,huo,hu 降jiang,xiang 角jiao,jue 卡ka,qia 了le,liao 率lv,shuai 落luo,la,lao 模mo,mu 色se,shai 省sheng,xing 石shi,dan 识shi,zhi 識shi,zhi 说shuo,shui 說shuo,shui 宿su,xiu 提ti,di 薄bao,bo 便bian,pian 查cha,zha 车che,ju 車che,ju 校xiao,jiao 血xue,xie 约yue,yao 約yue,yao 着zhe,zhao,zhuo 仔zai,zi 扎zha,za 择ze,zhai 擇ze,zhai 系xi,ji 给gei,ji 給gei,ji 贾jia,gu 賈jia,gu 秘mi,bi 区qu,ou 區qu,ou 朴pu,piao 解jie,xie 圈quan,juan 咖ka,ga 茄qie,jia 柏bai,bo 奇qi,ji 屏ping,bing 壳ke,qiao 殼ke,qiao 番fan,pan 泊bo,po 堡bao,pu,bu 蔚wei,yu 佛fo,fu 盛sheng,cheng 强qiang,jiang 強qiang,jiang 脉mai,mo 脈mai,mo 呗bei,bai 什shen,shi 么me,yao,ma 熟shu,shou 谁shei,shui 誰shei,shui 那na,nei 这zhe,zhei 這zhe,zhei 剥bo,bao 削xue,xiao 露lu,lou 乘cheng,sheng 匙chi,shi 臭chou,xiu 恶e,wu 惡e,wu 合he,ge 核he,hu 夹jia,ga 夾jia,ga 价jia,jie 嚼jiao,jue 劲jin,jing 勁jin,jing 勒le,lei 俩lia,liang 六liu,lu 埋mai,man 蔓man,wan 娜na,nuo 粘nian,zhan 弄nong,long 炮pao,bao 刨pao,bao 迫po,pai 曝pu,bao 栖qi,xi 茜qian,xi 亲qin,qing 親qin,qing 雀que,qiao 塞sai,se 杉shan,sha 折zhe,she 属shu,zhu 屬shu,zhu 术shu,zhu 拓tuo,ta 尾wei,yi 遗yi,wei 遺yi,wei 吓xia,he 嚇xia,he 纤xian,qian 纖xian,qian 巷xiang,hang 咽yan,ye 叶ye,xie 曾zeng,ceng 轧zha,ya,ga 殖zhi,shi 著zhu,zhe,zhuo 爪zhua,zhao 阿a,e 扒ba,pa 蚌bang,beng 暴bao,pu 臂bi,bei 辟pi,bi 伯bo,bai 卜bu,bo 差cha,chai,ci 刹sha,cha 禅chan,shan 禪chan,shan 颤chan,zhan 称cheng,chen 稱cheng,chen 澄cheng,deng 尺chi,che 伺si,ci 读du,dou 讀du,dou 囤tun,dun 伽jia,qie,ga 扛kang,gang 红hong,gong 紅hong,gong 谷gu,yu 龟gui,jun,qiu 龜gui,jun,qiu 槛jian,kan 见jian,xian 見jian,xian 咳ke,hai 碌lu,liu 陆lu,liu 陸lu,liu 抹mo,ma 摩mo,ma 南nan,na 胖pang,pan 铅qian,yan 鉛qian,yan 召zhao,shao 拾shi,she 似si,shi 缩suo,su 縮suo,su 虾xia,ha 蝦xia,ha 钥yao,yue 鑰yao,yue 咋za,ze,zha 综zong,zeng 綜zong,zeng 琢zhuo,zuo 幢zhuang,chuang 拽zhuai,ye 种zhong,chong 種zhong,chong 乾qian,gan 仇chou,qiu 柜gui,ju 万wan,mo 嗯en,n 〇ling')
  .split(' ').map(item=>[item[0],item.slice(1).split(',')]));
const tokenCache=new Map();
const fold=value=>String(value||'').normalize('NFKC').toLowerCase();

function readings(char){
  const at=(char.codePointAt(0)-PINYIN_FIRST)*2,list=[],size=PINYIN_DIGITS.length;
  if(at>=0&&at<PINYIN_INDEX.length){
    const value=PINYIN_SYLLABLES[PINYIN_DIGITS.indexOf(PINYIN_INDEX[at])*size+PINYIN_DIGITS.indexOf(PINYIN_INDEX[at+1])];
    if(value)list.push(value);
  }
  for(const value of EXTRA.get(char)||[])if(!list.includes(value))list.push(value);
  // Pinyin keyboards type ü as v, but plenty of people type u.
  for(const value of [...list])if(value.includes('v')&&!list.includes(value.replace('v','u')))list.push(value.replace('v','u'));
  return list;
}
function tokens(name){
  let list=tokenCache.get(name);
  if(list)return list;
  list=[];
  for(const char of name){
    if(/\s/.test(char))continue;
    const found=readings(char);
    list.push({char,readings:found,skip:!found.length&&!/[\p{L}\p{N}]/u.test(char)});
  }
  if(tokenCache.size>2000)tokenCache.clear();
  tokenCache.set(name,list);
  return list;
}
// Each character takes its full pinyin, its initial or itself; the last one may be left half typed.
function spells(list,query,start){
  const dead=new Set();
  const step=(i,k)=>{
    if(k===query.length)return true;
    if(i===list.length)return false;
    const key=i*1024+k;
    if(dead.has(key))return false;
    const token=list[i],rest=query.slice(k);
    if(rest.startsWith(token.char)&&step(i+1,k+token.char.length))return true;
    if(token.skip&&i>start&&step(i+1,k))return true;
    for(const reading of token.readings){
      if(reading.startsWith(rest))return true;
      if(rest.startsWith(reading)&&step(i+1,k+reading.length))return true;
      if(/^[zcs]h/.test(reading)&&rest.startsWith(reading.slice(0,2))&&step(i+1,k+2))return true;
      if(rest[0]===reading[0]&&step(i+1,k+1))return true;
    }
    dead.add(key);
    return false;
  };
  return step(start,0);
}
// Letters in order with a few others in between.
function loose(text,query,slack){
  for(let start=text.indexOf(query[0]);start>=0;start=text.indexOf(query[0],start+1)){
    let at=start;
    for(let k=1;k<query.length&&at>=0;k++)at=text.indexOf(query[k],at+1);
    if(at<0)return false;
    if(at-start<query.length+slack)return true;
  }
  return false;
}
function rank(app,raw,squeezed){
  const name=fold(app.name),id=fold(app.id);
  if(name.startsWith(raw))return 0;
  if(name.includes(raw))return 1;
  if(id.includes(raw))return 2;
  if(squeezed.length>256)return -1;
  const list=tokens(name);
  for(let start=0;start<list.length;start++)if(!list[start].skip&&spells(list,squeezed,start))return start?4:3;
  if(squeezed.length<2)return -1;
  if(loose(list.map(token=>token.char).join(''),squeezed,squeezed.length+2))return 5;
  if(loose(list.map(token=>token.readings[0]?.[0]||token.char).join(''),squeezed,squeezed.length+2))return 5;
  if(squeezed.length<4)return -1;
  if(loose(list.map(token=>token.readings[0]||token.char).join(''),squeezed,2))return 5;
  // One part at a time: every identifier shares com. and the like, so the whole string would match far too much.
  return id.split('.').some(part=>loose(part,squeezed,2))?6:-1;
}
// Order: name, identifier, pinyin, loose name, loose identifier; ties keep the order of the list.
export function searchApps(apps,query){
  const raw=fold(query).trim(),squeezed=raw.replace(/[\s'’]+/g,'');
  if(!squeezed)return apps;
  return apps.map((app,index)=>({app,index,rank:rank(app,raw,squeezed)})).filter(item=>item.rank>=0)
    .sort((a,b)=>a.rank-b.rank||a.index-b.index).map(item=>item.app);
}
