import {t} from './i18n.js?v=1.1.0-20261219-native-1';

// Presentation only. Never write this string into Location.Label, which is a
// canonical security/key input used by ACL, repository and migration checks.
export function storagePathLabel(location,user){
 if(typeof location?.displayLabel==='string' && location.displayLabel)return location.displayLabel;
 const path=typeof location==='string'?location:location?.label;
 if(typeof path!=='string')return '';
 const match=/^\/vol([1-9]\d*)(?:\/(.*))?$/.exec(path);
 if(!match)return path;
 const parts=(match[2]||'').split('/').filter(Boolean);
 if(parts[0]===String(user?.id)&&user?.name)parts[0]=t("{0} 的文件",user.name);
 else if(parts[0]==='@share')parts[0]=t("共享文件夹");
 return [t("存储空间 {0}",match[1]),...parts].join('/');
}
