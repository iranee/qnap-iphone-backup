package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNativeSettingsKeepDraftsAndSaveOnlyTheirGroup(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--test", "--test-name-pattern=native schedule|native settings callers", "testdata/backup-browser.test.js")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("外置设置草稿或分组保存错误：%v\n%s", err, output)
	}
}

// 通知设置：同样的未保存提示机制。
func TestNotificationsTemplateUnsavedIndicator(t *testing.T) {
	data, err := os.ReadFile("webui/notifications.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, want := range []string{
		`id="notifDirty"`,
		`id="notifSaveBtn"`,
		`data-i18n="notif.unsaved"`,
		`<script src="/static/js/notifications.js?v={{.Version}}"></script>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("notifications.html 应包含 %q", want)
		}
	}
	script, err := os.ReadFile("webui/js/notifications.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"function markNotifDirty", "function clearNotifDirty"} {
		if !strings.Contains(string(script), want) {
			t.Errorf("notifications.js 应包含 %q", want)
		}
	}
}

func TestUnsavedIndicatorsHaveSharedTranslations(t *testing.T) {
	catalog := uiMessageCatalog(t)
	for _, key := range []string{"bset.unsaved", "notif.unsaved"} {
		for _, locale := range []string{"en", "zh-CN"} {
			if catalog[locale][key] == "" {
				t.Errorf("missing unsaved text %s: %s", locale, key)
			}
		}
	}
}
