(function () {
  var KEY = 'iphonebackup_theme';
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;

  function mode() {
    var value = null;
    try { value = window.localStorage.getItem(KEY); } catch (_) {}
    return value === 'light' || value === 'dark' ? value : 'auto';
  }

  function apply() {
    var current = mode();
    var theme = current === 'auto' ? (media && media.matches ? 'dark' : 'light') : current;
    root.dataset.theme = theme;
    root.dataset.themeMode = current;
    root.style.colorScheme = theme;
    var metas = document.querySelectorAll('meta[name="theme-color"]');
    for (var i = 0; i < metas.length; i++) {
      var color = metas[i].getAttribute('data-' + theme);
      if (color) metas[i].setAttribute('content', color);
    }
  }

  function set(next) {
    try {
      if (next === 'light' || next === 'dark') window.localStorage.setItem(KEY, next);
      else window.localStorage.removeItem(KEY);
    } catch (_) {}
    apply();
  }

  apply();
  // The theme-color meta tags may follow this script in the document head.
  document.addEventListener('DOMContentLoaded', apply);
  if (media) {
    if (media.addEventListener) media.addEventListener('change', apply);
    else if (media.addListener) media.addListener(apply);
  }
  window.addEventListener('storage', function (event) { if (event.key === KEY || event.key === null) apply(); });
  window.IPhoneBackupTheme = { mode: mode, set: set };
}());
