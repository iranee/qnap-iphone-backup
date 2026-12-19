(function () {
  var KEY = 'iphonebackup_theme';
  var GLASS_KEY = 'iphonebackup_glass';
  var GLASS_COLORS = { light: '#eef2f6', dark: '#0f131a' };
  var glassFallback = null;
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;

  function mode() {
    var value = null;
    try { value = window.localStorage.getItem(KEY); } catch (_) {}
    return value === 'light' || value === 'dark' ? value : 'auto';
  }

  function glass() {
    var value = glassFallback;
    if (value === null) {
      try { value = window.localStorage.getItem(GLASS_KEY); } catch (_) {}
    }
    return value !== 'off';
  }

  function apply() {
    var current = mode();
    var theme = current === 'auto' ? (media && media.matches ? 'dark' : 'light') : current;
    var glassOn = glass();
    root.dataset.theme = theme;
    root.dataset.themeMode = current;
    root.dataset.glass = glassOn ? 'on' : 'off';
    root.style.colorScheme = theme;
    var shell = glassOn && (root.dataset.glassShell !== undefined || !!document.getElementById('sc'));
    var metas = document.querySelectorAll('meta[name="theme-color"]');
    for (var i = 0; i < metas.length; i++) {
      var color = metas[i].getAttribute('data-' + theme);
      if (color) metas[i].setAttribute('content', shell ? GLASS_COLORS[theme] : color);
    }
  }

  function set(next) {
    try {
      if (next === 'light' || next === 'dark') window.localStorage.setItem(KEY, next);
      else window.localStorage.removeItem(KEY);
    } catch (_) {}
    apply();
  }

  function setGlass(next) {
    var value = next && next !== 'off' ? 'on' : 'off';
    try {
      window.localStorage.setItem(GLASS_KEY, value);
      glassFallback = null;
    } catch (_) {
      glassFallback = value;
    }
    apply();
  }

  apply();
  // The theme-color meta tags may follow this script in the document head.
  document.addEventListener('DOMContentLoaded', apply);
  if (media) {
    if (media.addEventListener) media.addEventListener('change', apply);
    else if (media.addListener) media.addListener(apply);
  }
  window.addEventListener('storage', function (event) {
    if (event.key === KEY || event.key === GLASS_KEY || event.key === null) apply();
  });
  window.IPhoneBackupTheme = { mode: mode, set: set, glass: glass, setGlass: setGlass };
}());
