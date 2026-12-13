// Stand-in tiles for Apple's built-in apps, used when a backup carries no artwork
// for them. Only the fixed table below ever becomes markup.
const BUILT_IN_APPS = [
  {bundle: 'com.apple.mobilesafari', kind: 'safari', tile: '#157dd6',
    art: '<circle cx="12" cy="12" r="8" stroke-width="1.4"/><path d="m16.5 7.5-2.7 6.3-6.3 2.7 2.7-6.3Z" fill="#fff" stroke="none"/><path d="m16.5 7.5-2.7 6.3-3.6-3.6Z" fill="#ff7772" stroke="none"/>'},
  {bundle: 'com.apple.MobileSMS', kind: 'messages', tile: '#238b45',
    art: '<path d="M19 11.5c0 3.1-3.1 5.5-7 5.5H9l-3 2 .7-3.5C5.6 14.5 5 13.1 5 11.5 5 8.4 8.1 6 12 6s7 2.4 7 5.5Z" fill="#fff" stroke="none"/>'},
  {bundle: 'com.apple.Maps', kind: 'maps', tile: '#087c83',
    art: '<path d="m5 7 4-2 6 2 4-2v12l-4 2-6-2-4 2Z"/><path d="M9 5v12m6-10v12"/><path d="m5 14 14-4" stroke="#ffdf86" stroke-width="2"/>'},
  {bundle: 'com.apple.mobilenotes', kind: 'notes', tile: '#fcf6e7',
    art: '<path d="M0 0h24v6H0z" fill="#eab339" stroke="none"/><path d="M5 10h14M5 14h14M5 18h10" stroke="#866b39"/>'},
  {bundle: 'com.apple.DocumentsApp', kind: 'files', tile: '#2366c6',
    art: '<path d="M4.5 8h5l2 2H19a.8.8 0 0 1 .8.8v6.5a.7.7 0 0 1-.7.7H4.5a.7.7 0 0 1-.7-.7V8.7c0-.4.3-.7.7-.7Z" fill="#fff" stroke="none"/>'},
  {bundle: 'com.apple.mobilephone', kind: 'phone', tile: '#238b45',
    art: '<path d="M7 5c.4-.5 1.3-.5 1.7.1l1.6 2.8c.3.6.2 1.1-.3 1.6l-1.1 1.1c1.1 2.2 2.5 3.6 4.6 4.7l1.2-1.2c.4-.5 1-.5 1.5-.2l2.9 1.6c.6.4.7 1.3.1 1.8l-1.6 1.4c-.6.5-1.4.7-2.2.5C10 17.8 6.2 14 4.9 8.6c-.2-.8 0-1.6.5-2.2Z" fill="#fff" stroke="none"/>'},
  {bundle: 'com.apple.calculator', kind: 'calculator', tile: '#4b484a',
    art: '<rect x="6" y="4.5" width="12" height="15" rx="2"/><path d="M8 8h8M9 12h1m4 0h1m-6 4h1m4 0h1" stroke="#ffd18b"/>'},
  {bundle: 'com.apple.mobilemail', kind: 'mail', tile: '#186cb9',
    art: '<rect x="4.5" y="6.5" width="15" height="11" rx="1.5"/><path d="m5 7.5 7 5 7-5"/>'},
  {bundle: 'com.apple.VoiceMemos', kind: 'voice-memos', tile: '#493642',
    art: '<path d="M4 12h2l1.5-3 2.5 6 2-9 2.5 12 1.5-6h4" stroke="#ff9b9b"/>'},
  {bundle: 'com.apple.Preferences', kind: 'settings', tile: '#687483',
    art: '<circle cx="12" cy="12" r="6"/><circle cx="12" cy="12" r="2.5"/><path d="M12 4v2m0 12v2M4 12h2m12 0h2M6.3 6.3l1.4 1.4m8.6 8.6 1.4 1.4m0-11.4-1.4 1.4m-8.6 8.6-1.4 1.4"/>'},
  {bundle: 'com.apple.camera', kind: 'camera', tile: '#576472',
    art: '<path d="M5 8h3l1.5-2h5L16 8h3a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1Z"/><circle cx="12" cy="12.5" r="2.75"/>'},
  {bundle: 'com.apple.Photos', kind: 'photos', tile: '#6c4eac',
    art: '<rect x="5" y="5" width="14" height="14" rx="3"/><circle cx="10" cy="10" r="1.5" fill="#ffd98a" stroke="none"/><path d="m5.5 16 4-3 2 1.5 3.5-4 3.5 4" stroke="#ffdadc"/>'},
  {bundle: 'com.apple.mobilecal', kind: 'calendar', tile: '#fff3f3',
    art: '<path d="M0 0h24v6H0z" fill="#c74146" stroke="none"/><rect x="5.5" y="8.5" width="13" height="10" rx="1.5" stroke="#c74146"/><path d="M8 12h8m-8 3h5" stroke="#c74146"/>'},
  {bundle: 'com.apple.reminders', kind: 'reminders', tile: '#f4f7ff',
    art: '<path d="M10 7h8m-8 5h8m-8 5h8" stroke="#40546b"/><circle cx="6" cy="7" r="1.2" fill="#356adc" stroke="none"/><circle cx="6" cy="12" r="1.2" fill="#ce4d53" stroke="none"/><circle cx="6" cy="17" r="1.2" fill="#288456" stroke="none"/>'},
  {bundle: 'com.apple.MobileAddressBook', kind: 'contacts', tile: '#77705d',
    art: '<rect x="5.5" y="4.5" width="13" height="15" rx="2"/><circle cx="12" cy="9" r="2"/><path d="M8.5 15.5c0-2 1.5-3 3.5-3s3.5 1 3.5 3"/>'},
  {bundle: 'com.apple.mobiletimer', kind: 'clock', tile: '#3e4555',
    art: '<circle cx="12" cy="12" r="7"/><path d="M12 7.5V12l3 2" stroke="#ffd18b"/>'},
  {bundle: 'com.apple.weather', kind: 'weather', tile: '#1e6fa8',
    art: '<path d="M9 7.5a3 3 0 0 1 4.8 2.4" stroke="#ffdc7e"/><path d="M8 17a2.5 2.5 0 0 1-.4-5A4.2 4.2 0 0 1 15 12a2.5 2.5 0 1 1 1 5Z" fill="#fff" stroke="none"/>'},
];

// App-group containers that belong to one of the apps above.
const SHARED_CONTAINERS = {
  'group.com.apple.notes': 'com.apple.mobilenotes',
  'group.com.apple.VoiceMemos.shared': 'com.apple.VoiceMemos',
};

const tilesByDomain = new Map();
for (const app of BUILT_IN_APPS) tilesByDomain.set(`AppDomain-${app.bundle}`, app);
for (const [group, bundle] of Object.entries(SHARED_CONTAINERS)) {
  tilesByDomain.set(`AppDomainGroup-${group}`, tilesByDomain.get(`AppDomain-${bundle}`));
}

export function iosAppIcon(domain) {
  const app = tilesByDomain.get(domain);
  if (!app) return '';
  return `<svg class="tk-fm-system-icon" data-system-icon="${app.kind}" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M0 0h24v24H0z" fill="${app.tile}" stroke="none"/>${app.art}</svg>`;
}
