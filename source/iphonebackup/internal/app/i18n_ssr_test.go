package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeHomeProvidesLocaleToExternalRuntime(t *testing.T) {
	app := newLoginTestApp(t)
	app.devices["SSR-PHONE"] = &device{UDID: "SSR-PHONE", Name: "PRIVATE-PHONE", IsOnline: true}
	handler := app.setupRoutes()
	for path, script := range map[string]string{"/": `src="/static/js/app.js`} {
		for _, locale := range []string{"en", "zh-CN"} {
			if err := app.saveLanguagePreference(locale); err != nil {
				t.Fatal(err)
			}
			browserLocale := "en"
			if locale == "en" {
				browserLocale = "zh-CN"
			}
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("Accept-Language", browserLocale)
			r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: browserLocale})
			r.SetBasicAuth("iPhoneBackup", "correct-password")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			body := w.Body.String()
			for _, want := range []string{`lang="` + locale + `"`, `data-system-locale="` + locale + `"`, script} {
				if w.Code != http.StatusOK || !strings.Contains(body, want) {
					t.Errorf("外置首页 %s 缺少语言入口 %s：%d %q", path, locale, w.Code, want)
				}
			}
			if got := w.Header().Get("Content-Language"); got != locale {
				t.Errorf("首页 %s Content-Language = %q, want %q", path, got, locale)
			}
			if strings.Contains(body, `data-lang=`) || strings.Contains(body, `id="notificationLanguage"`) {
				t.Error("首页不能提供通用设置以外的独立语言入口")
			}
			if strings.Contains(body, "SSR-PHONE") || strings.Contains(body, "PRIVATE-PHONE") {
				t.Fatal("首页不能内嵌私人设备状态")
			}
		}
	}
}

func TestPagesRenderSelectedLanguageBeforeJavaScript(t *testing.T) {
	app := newLoginTestApp(t)
	app.networkIPLookup = func(context.Context) (map[string]string, error) { return map[string]string{}, nil }
	app.devices["SSR-PHONE"] = &device{UDID: "SSR-PHONE", Name: "用户命名的 iPhone", Connection: connectTypeUSB, IsOnline: true}
	handler := app.setupRoutes()
	for _, tc := range []struct {
		path, locale string
		want, reject []string
	}{
		{"/login", "en", []string{`>iPhone Backup</h1>`, `placeholder="Enter administrator password"`, `>Sign in</button>`}, []string{"输入管理员密码", ">iPhone 备份</h1>", `aria-label="Interface language"`, `aria-label="界面语言"`}},
		{"/login", "zh-CN", []string{`>iPhone 备份</h1>`, `placeholder="输入管理员密码"`, `>登录</button>`}, []string{">iPhone Backup</h1>", `placeholder="Enter administrator password"`, `aria-label="Interface language"`, `aria-label="界面语言"`}},
		{"/notifications", "en", []string{`>Notifications</h1>`, `aria-label="Management navigation"`}, []string{`>通知设置</h1>`, `aria-label="管理导航"`, `>Notification language</label>`, `>通知语言</label>`}},
		{"/notifications", "zh-CN", []string{`>通知设置</h1>`, `aria-label="管理导航"`}, []string{`>Notifications</h1>`, `aria-label="Management navigation"`, `>Notification language</label>`, `>通知语言</label>`}},
		{"/onboarding", "en", []string{
			`>Add a device</h1>`,
			`<h2 id="s1Title">Have a USB cable ready</h2>`, `id="completeWifi">Start adding</button>`,
			`alt="Phone connected to the NAS using a USB cable"`, `>Waiting for a connected device</b>`,
			`plug your iPhone or iPad into a USB port on the NAS`, `<h2 id="s2Title">Plug your device into the NAS</h2>`,
			`<h2 id="s3Title">Tap Trust on your device</h2>`, `This page never asks for a password.`,
			`<h2 id="s4Title">Device added</h2>`, `One last step: turning on Wi-Fi backup. Keep the cable plugged in.`, `id="wifiCard"`,
			`<a class="primary" href="/#devs" data-leave id="openConsole" hidden>Back to devices</a>`,
			`>My devices</span>`, `>All backup records</span>`, `>All tasks</span>`, `>Logs and diagnostics</span>`,
			`href="/#devs" data-leave`, `href="/#allbk" data-leave`, `href="/#alltasks" data-leave`, `href="/#logs" data-leave`,
		}, []string{`开始添加设备`, `完成并返回设备`, `返回设备`, `id="openConsole" disabled`, `Back up now`, `startBackup`, `Get this iPhone backing up at home`, `Mac or Windows PC`, `Finder`, `iTunes`, `Apple Devices`, `data-platform`, `skipWifi`, `guide.wifiInstructions`, `onboarding-step-wifi.png`, `aria-current=`, `data-lang=`, `<footer`}},
		{"/onboarding", "zh-CN", []string{
			`>添加设备</h1>`,
			`<h2 id="s1Title">准备一根数据线</h2>`, `id="completeWifi">开始添加</button>`,
			`alt="手机通过数据线连接备份主机"`, `>等待设备连接</b>`,
			`把 iPhone 或 iPad 接到 NAS 的 USB 口`, `<h2 id="s2Title">把设备接到 NAS</h2>`,
			`<h2 id="s3Title">在设备上点“信任”</h2>`, `网页不需要输入任何密码。`,
			`<h2 id="s4Title">添加完成</h2>`, `还差最后一步：开启 Wi-Fi 备份，先别拔数据线。`, `id="wifiCard"`,
			`<a class="primary" href="/#devs" data-leave id="openConsole" hidden>返回设备</a>`,
			`>我的设备</span>`, `>全部备份记录</span>`, `>全部任务</span>`, `>日志与诊断</span>`,
			`href="/#devs" data-leave`, `href="/#allbk" data-leave`, `href="/#alltasks" data-leave`, `href="/#logs" data-leave`,
		}, []string{`Start adding a device`, `Finish and return to devices`, `Back to devices`, `id="openConsole" disabled`, `立即备份`, `startBackup`, `让这台 iPhone 开始在家自动备份`, `Apple 要求先通过`, `Finder`, `iTunes`, `Apple Devices`, `data-platform`, `skipWifi`, `guide.wifiInstructions`, `onboarding-step-wifi.png`, `aria-current=`, `data-lang=`, `<footer`}},
	} {
		t.Run(tc.path+"/"+tc.locale, func(t *testing.T) {
			if err := app.saveLanguagePreference(tc.locale); err != nil {
				t.Fatal(err)
			}
			browserLocale := "en"
			if tc.locale == "en" {
				browserLocale = "zh-CN"
			}
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			r.Header.Set("Accept-Language", browserLocale)
			r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: browserLocale})
			if tc.path != "/login" {
				r.SetBasicAuth("iPhoneBackup", "correct-password")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("page status = %d: %s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Content-Language"); got != tc.locale {
				t.Errorf("Content-Language = %q, want %q", got, tc.locale)
			}
			body := w.Body.String()
			for _, want := range []string{`lang="` + tc.locale + `"`, `data-system-locale="` + tc.locale + `"`} {
				if !strings.Contains(body, want) {
					t.Errorf("server-rendered %s %s is missing %q", tc.path, tc.locale, want)
				}
			}
			for _, entry := range []string{`data-lang=`, `id="lang-en"`, `id="lang-zh-CN"`, `id="loginToolbar"`, `id="notificationLanguage"`, `id="app-language-preference"`, `onclick="setLang(`} {
				if strings.Contains(body, entry) {
					t.Errorf("%s contains independent language entry %q; language belongs only in general settings", tc.path, entry)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("server-rendered %s %s is missing %q", tc.path, tc.locale, want)
				}
			}
			for _, reject := range tc.reject {
				if strings.Contains(body, reject) {
					t.Errorf("server-rendered %s %s contains wrong-language copy %q", tc.path, tc.locale, reject)
				}
			}
		})
	}
}
