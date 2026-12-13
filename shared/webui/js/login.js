(function () {
  'use strict';

  var password = document.getElementById('password');
  var toggle = document.getElementById('togglePassword');
  var error = document.getElementById('login-error');
  var originalError = error ? error.textContent : '';
  var i18n = window.IPhoneBackupI18n;

  if (!password || !toggle) return;

  function renderPasswordToggle() {
    var visible = password.type === 'text';
    var key = visible ? 'login.hidePassword' : 'login.showPassword';
    var chinese = document.documentElement.lang === 'zh-CN';
    // 按钮里是眼睛图标，样式按 aria-pressed 换图；这里只换读屏用的名称。
    toggle.setAttribute('aria-label', i18n && i18n.has(key) ? i18n.t(key) :
      (chinese ? (visible ? '隐藏密码' : '显示密码') : (visible ? 'Hide password' : 'Show password')));
    toggle.setAttribute('aria-pressed', visible ? 'true' : 'false');
  }

  function applyLanguage() {
    if (i18n) {
      i18n.apply();
      if (error) {
        var code = error.getAttribute('data-error-code');
        error.textContent = code && i18n.has(code) ? i18n.t(code) : originalError;
      }
    }
    renderPasswordToggle();
  }

  toggle.addEventListener('click', function () {
    password.type = password.type === 'password' ? 'text' : 'password';
    renderPasswordToggle();
  });
  toggle.hidden = false;

  if (i18n) {
    i18n.register({
      'zh-CN': { 'nativeLogin.brand': 'iPhone 备份' },
      en: { 'nativeLogin.brand': 'iPhone Backup' }
    });
    window.addEventListener('iphonebackup:localechange', applyLanguage);
  }

  applyLanguage();
})();
