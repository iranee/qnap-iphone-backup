package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotificationNameInputDoesNotRerenderItsContainer(t *testing.T) {
	data, err := os.ReadFile("webui/notifications.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, reference := range []string{
		`<link rel="stylesheet" href="/static/css/notifications.css?v={{.Version}}">`,
		`<script src="/static/js/notifications.js?v={{.Version}}"></script>`,
	} {
		if !strings.Contains(html, reference) {
			t.Fatalf("通知模板必须引用外置资源 %q", reference)
		}
	}
	if strings.Contains(html, "<style>") || strings.Contains(html, "<script>") {
		t.Fatal("通知页样式和业务脚本不能重复内联")
	}
	if strings.Index(html, `src="/static/js/notifications.js`) < strings.Index(html, `id="toast"`) {
		t.Fatal("通知脚本必须保留在页面 DOM 之后执行")
	}
	data, err = os.ReadFile("webui/js/notifications.js")
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)
	if strings.Contains(script, "{{") {
		t.Fatal("外置通知脚本不能包含 Go 模板变量")
	}
	start := strings.Index(script, "function setField(")
	if start < 0 {
		t.Fatal("未找到 setField 函数")
	}
	end := strings.Index(script[start:], "\nfunction ")
	if end < 0 {
		t.Fatal("未找到 setField 函数")
	}
	setField := script[start : start+end]
	if strings.Contains(setField, "render()") {
		t.Fatalf("名称输入不能调用 render() 替换当前输入框：%s", setField)
	}
	for _, want := range []string{
		"function syncNotifierNameUI",
		"renderRules()",
		`id="channelTitle-`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("通知名称局部更新应包含 %q", want)
		}
	}
}

func TestNotificationsKeepNavigationAndAccessibleControls(t *testing.T) {
	for name, root := range brandWebUIRoots(t) {
		t.Run(name, func(t *testing.T) {
			html := readBrandFile(t, filepath.Join(root, "notifications.html"))
			for _, want := range []string{
				`href="/#sys"`, `href="/#allbk"`, `href="/#alltasks"`, `href="/#logs"`,
				`data-i18n="guide.navDevices"`, `data-i18n="notif.channelsTitle"`,
				`id="notifSettings"`, `id="notifStatus"`, `id="notifBottomSaveBtn"`,
				`id="templates"`, `id="testType"`, `class="tb"`, `class="pg root"`,
				`href="/static/css/app.css?v={{.Version}}"`,
			} {
				if !strings.Contains(html, want) {
					t.Errorf("通知页缺少导航或编辑控件 %q", want)
				}
			}
			if strings.Contains(html, `onclick="setLang(`) || strings.Contains(html, `id="notificationLanguage"`) {
				t.Error("界面和通知语言只能在通用设置中统一选择")
			}
			script := readBrandFile(t, filepath.Join(root, "js", "notifications.js"))
			for _, want := range []string{`role="switch"`, `aria-checked=`, `aria-pressed=`, "notif.reloadConfirm", "notifStatus"} {
				if !strings.Contains(script, want) {
					t.Errorf("通知交互缺少 %q", want)
				}
			}
			if strings.Contains(script, "pointer-events:none") {
				t.Error("关闭通知投递不能禁用渠道设置或保存操作")
			}
			css := readBrandFile(t, filepath.Join(root, "css", "app.css")) + readBrandFile(t, filepath.Join(root, "css", "notifications.css"))
			for _, want := range []string{"prefers-color-scheme", "prefers-reduced-motion", ":focus-visible", "safe-area-inset-bottom"} {
				if !strings.Contains(css, want) {
					t.Errorf("通知样式缺少移动端或无障碍处理 %q", want)
				}
			}
		})
	}
}
