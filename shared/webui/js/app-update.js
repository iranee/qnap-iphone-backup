import {t} from './i18n.js?v=1.3.0-20261224-native-1';

const STEPS = {downloading: '正在下载更新…', installing: '正在安装更新…', restarting: '正在重启应用…'};
const ERRORS = {
  network: '连不上更新服务器，请检查 NAS 的网络后重试。',
  invalid: '更新信息无法识别，请稍后重试。',
  busy: '有任务正在进行，请等任务结束后再更新。',
  failed: '更新没有完成，原版本仍可使用。'
};
const WATCH_INTERVAL = 1500, WATCH_LIMIT = 240000;

export function installAppUpdate(c) {
  const {P, A, OPEN, T, esc, ic, row, grp, draw, go, sheet, shut, alertx, toast, date, run} = c;
  let status = null, checking = false, readError = '', progress = null, pollTimer = 0;

  async function request(path = '', post = false) {
    const response = await fetch('/api/app-update' + path, {
      method: post ? 'POST' : 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
      headers: {Accept: 'application/json', ...(post ? {'X-IPhoneBackup-CSRF': c.csrf()} : {})},
      signal: AbortSignal.timeout(post ? 40000 : 15000)
    });
    if (response.status === 401) { location.assign('/login'); throw new Error(t('请稍后重试。')); }
    if (!response.ok) throw new Error(t('请稍后重试。'));
    return response.json();
  }
  const ver = value => value ? 'V' + String(value).replace(/^v/i, '') : '';
  const link = value => typeof value === 'string' && value.startsWith('https://') ? value : '';
  const packageLink = () => link(status?.packageUrl) || link(status?.releaseUrl);
  const available = () => status?.available === true;
  const dot = () => available() ? '<i class="udot" aria-hidden="true"></i>' : '';

  async function refresh() {
    clearTimeout(pollTimer);
    try { status = await request(); readError = ''; }
    catch (error) { readError = error?.message || t('请稍后重试。'); }
    draw();
    if (status?.state === 'checking') pollTimer = setTimeout(refresh, 2500);
    else if (STEPS[status?.state] && !progress) watch(status.latest);
  }

  function headline() {
    if (!status) return readError ? ['info', T('暂时读不到更新信息'), esc(readError)] : ['', T('正在读取…'), '&nbsp;'];
    const checked = status.checkedAt ? T('上次检测：{0}', date(status.checkedAt)) : '';
    if (checking || status.state === 'checking') return ['', T('正在检测…'), checked || '&nbsp;'];
    if (STEPS[status.state]) return ['', T(STEPS[status.state]), T('请不要关闭应用或给 NAS 断电。')];
    const problem = ERRORS[status.error] ? T(ERRORS[status.error]) : '';
    if (available()) return ['dl', T('发现新版本 {0}', ver(status.latest)), problem || checked];
    if (status.latest) return ['ok', T('已是最新版本'), problem || checked];
    return ['info', T('还没有检测到在线版本'), problem || T('点下方“检测更新”试试。')];
  }

  function page() {
    const [icon, title, detail] = headline(), busy = checking || !status || status.state === 'checking' || !!STEPS[status.state];
    const card = `<div class="cd upd${available() ? ' new' : icon === 'ok' ? ' ok' : ''}">${icon ? ic(icon, 30) : '<span class="sp"></span>'}<div><b>${title}</b>${detail ? `<small>${detail}</small>` : ''}</div></div>`;
    const versions = grp([
      row(T('当前版本'), {v: esc(ver(status?.current) || '—')}),
      row(T('在线版本'), {v: esc(ver(status?.latest) || '—')}),
      ...(status?.publishedAt && available() ? [row(T('发布时间'), {v: esc(date(status.publishedAt))})] : [])
    ]);
    let actions = '';
    if (available()) {
      const notes = status.notes ? `<button class="bt g" data-a="updatenotes"${STEPS[status.state] ? ' disabled' : ''}>${T('查看更新日志')}</button>` : '';
      actions = status.hot
        ? `<button class="bt" data-a="updateapply"${busy ? ' disabled' : ''}>${T('立即更新')}</button>${notes}`
        : `<p class="gf">${T('这个版本不能在线更新，需要下载安装包，在 App Center 手动安装。')}</p>${packageButton()}${notes}`;
    }
    const check = `<button class="bt g" data-a="updatecheck"${busy ? ' disabled' : ''}>${T('检测更新')}</button>`;
    return [t('应用更新'), card + versions + `<div class="upa">${actions}${check}</div><p class="gf">${T('在线更新只替换应用文件，已有备份和设置不受影响。')}</p>`, {back: t('系统设置'), quiet: !!progress}];
  }
  const packageButton = () => packageLink() ? `<a class="bt" href="${esc(packageLink())}" target="_blank" rel="noopener noreferrer">${T('下载安装包')}</a>` : '';

  function notesSheet() {
    if (!status) return;
    const facts = [t('当前版本 {0}', ver(status.current) || '—'), status.publishedAt ? t('发布于 {0}', date(status.publishedAt)) : ''].filter(Boolean).join(' · ');
    const action = !available() ? '' : status.hot
      ? `<button class="bt" data-apply>${T('立即更新')}</button>`
      : `<p>${T('这个版本不能在线更新，需要下载安装包，在 App Center 手动安装。')}</p>${packageButton()}`;
    const s = sheet(`<h3>${T(available() ? '发现新版本 {0}' : '版本 {0}', ver(status.latest))}</h3><p>${esc(facts)}</p><div class="upn" tabindex="0">${esc(status.notes || t('这个版本没有填写更新日志。'))}</div>${action}<button class="bt g" data-close>${T(available() ? '稍后再说' : '关闭')}</button>`);
    s.querySelector('[data-close]').onclick = () => shut(s);
    const apply = s.querySelector('[data-apply]');
    if (apply) apply.onclick = () => { shut(s); confirmApply(s); };
  }

  // 一个弹窗接着另一个弹窗时，遮罩直接交接，不先变亮再变暗。
  function handoff(from, to) {
    const a = from?.querySelector('.bk'), b = to.querySelector('.bk');
    if (!a?.isConnected) return to;
    a.style.transition = b.style.transition = 'none';
    to.offsetWidth; to.classList.add('on'); b.offsetWidth; b.style.transition = '';
    return to;
  }

  async function check() {
    if (checking) return;
    checking = true; draw();
    try { status = await request('/check', true); readError = ''; }
    finally { checking = false; draw(); }
    if (status.error === 'busy') return toast(T(ERRORS.busy));
    if (status.state === 'failed') return toast(T(ERRORS[status.error] || ERRORS.failed), 3600);
    if (available()) notesSheet(); else toast(T('已是最新版本'));
  }

  function confirmApply(from) {
    if (!available() || progress) return;
    const a = alertx(t('更新到 {0}？', ver(status.latest)), t('更新时应用会重启\n大约一分钟内打不开\n已有备份和设置不受影响'), [[t('取消')], [t('更新'), () => run(() => apply(a))]]);
    handoff(from, a);
  }

  function packageSheet() {
    const s = sheet(`<h3>${T('需要下载安装包')}</h3><p>${T('这个版本不能在线更新，需要下载安装包，在 App Center 手动安装。')}</p>${packageButton()}<button class="bt g" data-close>${T('关闭')}</button>`);
    s.querySelector('[data-close]').onclick = () => shut(s);
    return s;
  }

  function rejected(code, started = false, from) {
    if (code === 'package_required') return handoff(from, packageSheet());
    handoff(from, alertx(t(started ? '更新没有完成' : '更新没有开始'), t(ERRORS[code] || ERRORS.failed), [[t('好')]]));
  }

  function progressSheet(from) {
    const s = sheet(`<div class="upw"><span class="sp"></span><h3 data-step>${T(STEPS[status?.state] || STEPS.downloading)}</h3><p>${T('请不要关闭应用或给 NAS 断电。')}</p></div>`);
    s.querySelector('.bk').onclick = null; progress = s;
    return handoff(from, s);
  }
  const endProgress = s => { if (progress === s) progress = null; shut(s); };

  async function apply(from) {
    const target = status.latest, s = progressSheet(from);
    let reply;
    try { reply = await request('/apply', true); }
    catch (error) { endProgress(s); throw error; }
    status = {...reply, error: ''};
    if (reply.error) { endProgress(s); draw(); return rejected(reply.error, false, s); }
    draw(); watch(target);
  }

  // 应用重启期间请求会失败，属于正常过程；直到版本号变成目标版本才算完成。
  function watch(target) {
    const started = Date.now(), s = progress || progressSheet();
    const stop = () => endProgress(s);
    const tick = async () => {
      let reply = null;
      try { reply = await request(); } catch {}
      if (reply) {
        status = reply;
        if (reply.current === target) { s.querySelector('[data-step]').textContent = t('更新完成，正在刷新…'); return setTimeout(() => location.reload(), 800); }
        if (reply.state === 'failed') { stop(); draw(); return rejected(reply.error, true, s); }
        if (STEPS[reply.state]) s.querySelector('[data-step]').textContent = t(STEPS[reply.state]);
      } else s.querySelector('[data-step]').textContent = t(STEPS.restarting);
      if (Date.now() - started > WATCH_LIMIT) { stop(); draw(); return handoff(s, alertx(t('应用没有按时恢复'), t('请稍后刷新页面；如果仍打不开，请在 App Center 里重新启动应用。'), [[t('好')]])); }
      setTimeout(tick, WATCH_INTERVAL);
    };
    setTimeout(tick, WATCH_INTERVAL);
  }

  P.update = page;
  OPEN.update = async () => { go('update'); await refresh(); };
  A.updatecheck = () => run(check);
  A.updateapply = () => confirmApply();
  A.updatenotes = notesSheet;
  return {
    refresh, dot,
    row: () => row(T('应用更新'), {a: 'go:update', i: ['dl', '#ff9500'], v: available() ? T('有新版本') : esc(ver(status?.current)), x: dot()})
  };
}
