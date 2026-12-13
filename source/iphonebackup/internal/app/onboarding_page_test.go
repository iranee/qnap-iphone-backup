package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"iphonebackup/internal/buildinfo"
)

func TestOnboardingPageUsesEmbeddedRuntimeState(t *testing.T) {
	app := newApplication()
	handler := app.setupRoutes()
	req := httptest.NewRequest(http.MethodGet, "/onboarding", nil)
	req.Header.Set("Accept-Language", "zh-CN")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET /onboarding 应返回 200，得到 %d: %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{
		`data-csrf=`,
		`/static/css/onboarding.css`,
		`/static/css/theme.css?v=`,
		`/static/css/native-onboarding.css?v=`,
		`/static/js/onboarding.js`,
		`<header class="topbar">`,
		`<b class="nav-title" data-i18n="guide.heroTitle">添加设备</b>`,
		`#icon-arrow-left`,
		`id="backConsoleLabel">返回设备</span>`,
		`id="connectionBadge" role="status"`,
		`<h1 id="heroTitle">添加设备</h1>`,
		`<h2 id="s1Title">准备一根数据线</h2>`,
		`id="completeWifi">开始添加</button>`,
		`id="discoverySummary" role="status" aria-live="polite" hidden`,
		`<h2 id="s2Title">把设备接到 NAS</h2>`,
		`<h2 id="s3Title">在设备上点“信任”</h2>`,
		`网页不需要输入任何密码`,
		`<h2 id="s4Title">添加完成</h2>`,
		`<a class="primary" href="/#devs" data-leave id="openConsole" hidden>返回设备</a>`,
		`id="wifiCard" role="status" aria-live="polite"`,
		`<b id="wifiTitle">正在开启 Wi-Fi 备份</b>`,
		`<i></i><span id="wifiState">检查中</span>`,
		`<button type="button" class="text-button" id="retryWifi" hidden>重新开启</button>`,
		`还差最后一步：开启 Wi-Fi 备份，先别拔数据线。`,
		`href="/#devs" data-leave`,
		`href="/#allbk" data-leave`,
		`href="/#alltasks" data-leave`,
		`href="/#logs" data-leave`,
		`>我的设备</span>`,
		`>全部备份记录</span>`,
		`>全部任务</span>`,
		`>日志与诊断</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("向导页面缺少 %q", want)
		}
	}
	for _, reject := range []string{`startBackup`, `backup-box`, `backupSuccess`, `backupError`, `立即备份`, `aria-current=`, `data-lang=`, `<footer`, `id="footerBrand"`, `cancelAdd`, `brand-mark`, `id="brandName"`, `type="password"`, `guide.s4Lead`, `guide.s1Note`} {
		if strings.Contains(body, reject) {
			t.Errorf("向导只引导手机授权，不得带备份操作: %q", reject)
		}
	}
	if strings.Contains(body, "iOS Backup") || strings.Contains(body, "onboarding-logo.png") {
		t.Error("向导页面应使用外置 WebUI 的产品名与图标")
	}
	for _, reject := range []string{`data-platform`, `platform-tabs`, `skipWifi`, `iTunes`, `Finder`, `Apple Devices`, `onboarding-step-wifi.png`, `guide.wifiInstructions`, `认领`} {
		if strings.Contains(body, reject) {
			t.Errorf("向导不得包含旧电脑步骤或多用户认领流程: %q", reject)
		}
	}
	if strings.Count(body, `data-panel=`) != 4 || strings.Count(body, `class="step-intro"`) != 4 || strings.Contains(body, `instruction-row`) {
		t.Error("向导应保留四步，每步只留一段说明")
	}
	_, intro, found := strings.Cut(body, `data-panel="0">`)
	intro, _, _ = strings.Cut(intro, `</section>`)
	if !found || !strings.Contains(intro, `src="/static/images/onboarding-step-usb.svg" alt="手机通过数据线连接备份主机"`) {
		t.Error("第一步应使用 USB 连接 NAS 的现有图片及说明")
	}
	if strings.Contains(body, "unpkg.com") || strings.Contains(body, "text/babel") {
		t.Error("正式向导不得依赖 CDN 或浏览器 Babel")
	}
	if strings.Contains(body, "vv"+strings.TrimPrefix(buildinfo.Version, "v")) {
		t.Errorf("版本号不得重复 v 前缀: %q", buildinfo.Version)
	}
}

func TestOnboardingScriptUsesExistingAPIsWithoutFakeCompletion(t *testing.T) {
	script, err := os.ReadFile("webui/js/onboarding.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	for _, want := range []string{
		`new EventSource('/api/events')`,
		`'/api/refresh'`,
		`'/api/pair/'`,
		`pairing_state`,
		`request('/api/usb-discovery')`,
		`request('/api/usb-discovery', 'start', owner)`,
		`window.crypto.getRandomValues(bytes)`,
		`discoveryOwners.push(owner); startToken = owner.token`,
		`if (data.token !== owner.token)`,
		`expected_token: current.token`,
		`function stopInBackground()`,
		`function prepareLeave()`,
		`var owners = discoveryOwners; discoveryOwners = []`,
		`keepalive: true`,
		`body: JSON.stringify({ action: 'stop', token: owner.token, expected_token: owner.expected_token })`,
		`window.addEventListener('pagehide', prepareLeave)`,
		`document.getElementById('openConsole').hidden = completed !== 4`,
		`Promise.race([response, deadline])`,
		`var active = 0, introAcknowledged = false, freshDevices = false`,
		`IPhoneBackupI18n.writeStorage('iphonebackup_guide_step', '0')`,
		`IPhoneBackupI18n.writeStorage('iphonebackup_guide_intro', '')`,
		`if (!discoveryReady()) return 0`,
		`return !closed && introAcknowledged`,
		`typeof data.confirmed !== 'boolean'`,
		`data.token.length !== 32`,
		`/^[0-9a-f]{32}$/i.test(data.token)`,
		`data.token !== expectedToken || data.confirmed !== true`,
		`error.unsupported || unavailableBeforeRequest(error)`,
		`generation !== epoch`,
		`if (withDevices && confirmedSession && discoveryReady())`,
		`request('/api/wifi-setup/' + encodeURIComponent(udid), 'wifi', null, 30000)`,
		`if (wifiKey === key) return`,
		`autoPair(); autoWifi();`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("向导脚本缺少 %q", want)
		}
	}
	for _, reject := range []string{`wifiConfirmed`, `iphonebackup_guide_wifi`, `skipWifi`, `data-platform`, `wifiInstructions`, `itunesLabel`} {
		if strings.Contains(s, reject) {
			t.Errorf("说明确认不能沿用旧的无线完成状态: %q", reject)
		}
	}
	for _, reject := range []string{`/api/backup`, `backup_state`, `last_backup`, `startBackup`, `/api/restore`, `/api/history`} {
		if strings.Contains(s, reject) {
			t.Errorf("向导只引导手机授权，备份和查看数据须在控制台进行: %q", reject)
		}
	}
	if !strings.Contains(s, `document.getElementById('completeWifi').addEventListener('click', startDiscovery)`) {
		t.Error("开始添加必须发起真实发现请求，不能只确认说明或恢复旧 storage 步骤")
	}
	for _, reject := range []string{`readStorage('iphonebackup_guide_intro')`, `readStorage('iphonebackup_guide_step')`, `.manage-nav [aria-current]`, `confirmed !== false`} {
		if strings.Contains(s, reject) {
			t.Errorf("向导不得绕过本次操作确认或监听不存在的当前导航: %q", reject)
		}
	}
	_, start, found := strings.Cut(s, `function startDiscovery()`)
	start, _, endFound := strings.Cut(start, `function stopInBackground()`)
	if !found || !endFound || strings.Contains(start, `observeDiscovery(`) {
		t.Error("start POST 只受理操作，必须由后续匹配 token 的 GET/SSE 确认，不能直接完成")
	}
	_, stop, found := strings.Cut(s, `function stopInBackground()`)
	stop, _, endFound = strings.Cut(stop, `function prepareLeave()`)
	if !found || !endFound {
		t.Fatal("缺少独立的尽力后台停止处理")
	}
	for _, reject := range []string{`request(`, `signal:`, `AbortController`, `refreshDiscovery(`, `observeDiscovery(`, `render(`} {
		if strings.Contains(stop, reject) {
			t.Errorf("后台停止不得等待确认、宣称成功或被页面取消: %q", reject)
		}
	}
	for _, reject := range []string{`preventDefault(`, `aria-disabled`, `stopAndLeave`, `stopToken`, `leaveTarget`, `cancelAdd`, `discoveryStopping`, `discoveryStopFailed`, `phase = 'stopping'`} {
		if strings.Contains(s, reject) {
			t.Errorf("任何发现/配对状态都不得阻塞原生链接返回或继续等待停止确认: %q", reject)
		}
	}
	if strings.Contains(s, "演示：") || strings.Contains(s, "Demo:") {
		t.Error("正式向导不得包含模拟完成文案")
	}
}

func TestOnboardingLanguageSwitchRelocalizesRuntimeLabels(t *testing.T) {
	script, err := os.ReadFile("webui/js/onboarding.js")
	if err != nil {
		t.Fatal(err)
	}
	markup, err := os.ReadFile("webui/onboarding.html")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`function renderConnectionCopy()`,
		`text('openConsole'`,
		`IPhoneBackupI18n.apply()`,
		`window.addEventListener('iphonebackup:localechange'`,
		`c.stepTitles.forEach(`,
		`text('completeWifi', phase === 'starting'`,
		`function renderToast()`,
	} {
		if !strings.Contains(string(script), want) {
			t.Errorf("语言切换缺少运行时重绘 %q", want)
		}
	}
	for _, want := range []string{
		`<i></i><span id="usbState">`,
		`<i></i><span id="pairState">`,
	} {
		if !strings.Contains(string(markup), want) {
			t.Errorf("状态圆点与文案应使用独立节点: %q", want)
		}
	}
}

func TestOnboardingHiddenToastDoesNotRenderAnEmptyFloatingBox(t *testing.T) {
	markup, err := os.ReadFile("webui/onboarding.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markup), `.toast[hidden]{display:none!important}`) {
		t.Fatal("隐藏状态的操作提示必须彻底退出布局")
	}
}

func TestHomeLinksOnboarding(t *testing.T) {
	markup, err := os.ReadFile("webui/js/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markup), `location.assign('/onboarding')`) {
		t.Error("首页菜单应提供首次使用向导入口")
	}
}

func TestOnboardingRejectsWrongMethod(t *testing.T) {
	app := newApplication()
	handler := app.setupRoutes()
	req := httptest.NewRequest(http.MethodPost, "/onboarding", nil)
	req.Header.Set(csrfHeader, app.csrfManager.Token())
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /onboarding 应返回 405，得到 %d", rr.Code)
	}
}
