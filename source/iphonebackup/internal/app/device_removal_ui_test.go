package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const removalUIKeepNotice = "移除后会暂停这台设备的自动备份，并从设备列表隐藏，备份文件都会保留。以后要用，需要接上数据线重新添加，设置会回到默认。"
const removalUIReaddNotice = "这些是以前添加过、现在已经移除的设备记录。重新添加需要接上数据线，设置会回到默认；备份文件都会保留。"

func removalUIRead(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.FromSlash(name))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func removalUIContains(t *testing.T, source string, contracts ...string) {
	t.Helper()
	for _, contract := range contracts {
		if !strings.Contains(source, contract) {
			t.Errorf("外置 WebUI 缺少契约 %q", contract)
		}
	}
}

// 只检查相关顶层函数，避免其他业务中相同的文本掩盖移除流程的回归。
func removalUIFunction(t *testing.T, source, name string) string {
	t.Helper()
	start := regexp.MustCompile(`(?m)^(?:export )?(?:async )?function ` + regexp.QuoteMeta(name) + `\(`).FindStringIndex(source)
	if start == nil {
		t.Fatalf("外置 WebUI 缺少函数 %s", name)
	}
	end := regexp.MustCompile(`(?m)^(?:export )?(?:async )?function |^export const `).FindStringIndex(source[start[1]:])
	if end == nil {
		return source[start[0]:]
	}
	return source[start[0] : start[1]+end[0]]
}

func TestDeviceRemovalConfirmationDialogHasKeyboardAndFocusContract(t *testing.T) {
	ui := removalUIRead(t, "webui/js/ui.js")
	removalUIContains(t, ui,
		"returnFocus = document.activeElement", "returnFocus?.isConnected", "returnFocus.focus({preventScroll:true})",
		"$('#main-content').inert = true", "$('.tk-side').inert = true", "$('#main-content').inert = false", "$('.tk-side').inert = false",
		"event.key === 'Escape'", "event.key !== 'Tab'", "event.shiftKey && document.activeElement === first", "last.focus()",
		"!event.shiftKey && document.activeElement === last", "first.focus()", "dataset.dismissible !== 'false'", "event.target === $('#tk-overlay')")
	platform := removalUIRead(t, "webui/js/native-platform.js")
	remove := removalUIFunction(t, platform, "showNativeRemoveDevice")
	removalUIContains(t, remove,
		"dialog(`", `id="tk-dialog-title"`, `id="native-remove-device"`, `role="alert"`, `data-action="close"`, `type="submit"`, removalUIKeepNotice,
		"!closed && root.isConnected && isCurrent()", "if (busy || !usable()) return", "confirm.disabled = cancel.disabled = true",
		"confirm.textContent = t('正在移除…')", "dataset.dismissible = 'false'", "dataset.dismissible = 'true'",
		"await mutate(`devices/${encodeURIComponent(device.id)}/remove`, {})", "closeDialog(); onRemoved()",
		"isIdentityError(error)", "onAuthError()", "errorBox.textContent", "['busy','removal_pending']", "confirm.disabled = cancel.disabled = false")
	if strings.Contains(remove, "spinner") || strings.Contains(remove, "errorBox.innerHTML") {
		t.Error("移除提交与错误应使用安全的文本反馈，不添加旋转图标或插入错误 HTML")
	}
	api := removalUIRead(t, "webui/js/api.js")
	adapter := removalUIRead(t, "webui/js/native-api.js")
	removalUIContains(t, api, "createNativeAPI", "export const mutate = native.mutate")
	removalUIContains(t, adapter, "'X-IPhoneBackup-CSRF':csrf", "credentials:'same-origin'", "method = 'POST'", "action === 'remove' ? 'remove-device' : 'restore-device'", "opts,'POST'")

	// 一次真实执行覆盖两种对话框行为与中英文；不能用源码存在代替执行。
	t.Run("外置WebUI行为与多语", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if errors.Is(err, exec.ErrNotFound) {
			t.Skip("未安装 Node.js，跳过外置 WebUI 行为测试")
		}
		if err != nil {
			t.Fatal(err)
		}
		behavior := removalUIRead(t, "testdata/backup-browser.test.js")
		removalUIContains(t, behavior, "showNativeRemoveDevice", "showNativeRemovedDevices")
		cmd := exec.Command(node, "--test", "testdata/backup-browser.test.js", "testdata/native-i18n.test.js")
		cmd.Dir, err = filepath.Abs(".")
		if err != nil {
			t.Fatal(err)
		}
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("外置 WebUI 行为或多语测试失败：%v\n%s", err, output)
		}
		t.Logf("%s", output)
	})
}

func TestStatusProvidesActiveDeviceIdentityAndRemovedCount(t *testing.T) {
	const udid = "REMOVE-UI-ACTIVE"
	app := newDeviceRemovalHTTPTestApp(t, udid)
	handler := app.setupRoutes()
	// 页面不内联完整 UDID；真实设备数据来自状态接口。
	status := performRequest(handler, http.MethodGet, "/api/status", nil, nil)
	if status.Code != http.StatusOK {
		t.Fatalf("设备状态应返回 200，得到 %d: %s", status.Code, status.Body.String())
	}
	var snapshot statusSnapshot
	if err := json.Unmarshal(status.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Devices) != 1 || snapshot.Devices[0].UDID != udid || snapshot.Devices[0].Name != "家庭 iPhone" || snapshot.Devices[0].DeviceType != "iPhone14,4" || snapshot.RemovedDeviceCount != 0 {
		t.Fatalf("状态接口必须提供活动设备真实身份与移除数量：%+v", snapshot)
	}
}

func TestRemovedDevicesDrawerIsLazyAccessibleAndRestorable(t *testing.T) {
	platform := removalUIRead(t, "webui/js/native-platform.js")
	list := removalUIFunction(t, platform, "showNativeRemovedDevices")
	removalUIContains(t, list,
		"dialog(`", `id="tk-dialog-title"`, `id="native-removed-devices"`, `data-action="close"`, removalUIReaddNotice,
		"new AbortController()", "lifetime.abort()", "onClose:destroy", "new MutationObserver(", "!root.isConnected", "observer?.disconnect()",
		"!closed && root.isConnected && isCurrent()", "api('removed-devices', {signal:lifetime.signal})", "refresh.addEventListener('click', load)", "void load()",
		"button.disabled = loading", "button.textContent = t('重新添加')", "if (usable() && !loading) onReadd()", "isIdentityError(error)", "onAuthError()")
	if strings.Count(platform, "api('removed-devices'") != 1 {
		t.Error("已移除列表只能由对话框打开或手动刷新读取，不得随首页状态轮询")
	}
	for _, forbidden := range []string{"setInterval(", "setTimeout(", "EventSource(", "/purge", "'DELETE'", `"DELETE"`, "/restore`", "/reinstate`", "data-action=\"restore\""} {
		if strings.Contains(list, forbidden) || strings.Contains(removalUIFunction(t, platform, "showNativeRemoveDevice"), forbidden) {
			t.Errorf("移除/已移除列表不得轮询、清除备份或还原手机：%q", forbidden)
		}
	}
	if strings.Contains(list, "mutate(") {
		t.Error("已移除列表只读：重新添加必须回到添加页授权，不得直接写后端")
	}
}

func TestRemovedDevicesDrawerHasCompleteStatesAndI18n(t *testing.T) {
	platform := removalUIRead(t, "webui/js/native-platform.js")
	list := removalUIFunction(t, platform, "showNativeRemovedDevices")
	removalUIContains(t, list,
		"正在读取已移除设备…", "没有已移除的设备。", "读取失败，请重试。", "已移除 {0} 台设备。", "重新添加",
		`role="status"`, `aria-live="polite"`, `role="alert"`, "refresh.addEventListener('click', load)", "items = data.items;",
		"list.replaceChildren()", "document.createElement('div')", "name.textContent = item.name", "metadata.textContent", "item.productType", "item.removedAt", "item.lastBackupAt",
		"移除时未删除备份。", "errorBox.textContent", "showError(error)")
	for _, forbidden := range []string{".innerHTML", "backup_directory", "network_address", "restore_enabled", "backupDirectory", "networkAddress", "restoreEnabled"} {
		if strings.Contains(list, forbidden) {
			t.Errorf("已移除列表应安全渲染公开字段，不得使用 %q", forbidden)
		}
	}
	catalogJS := removalUIRead(t, "webui/js/catalog-native.js")
	start := strings.Index(catalogJS, "export default ")
	if start < 0 {
		t.Fatal("缺少 WebUI 中英文增补目录")
	}
	var catalog map[string][]string
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimSpace(catalogJS[start+len("export default "):]), ";")), &catalog); err != nil {
		t.Fatalf("读取 native 文案目录失败：%v", err)
	}
	placeholderPattern := regexp.MustCompile(`\{\d+\}`)
	placeholders := func(text string) string {
		values := placeholderPattern.FindAllString(text, -1)
		sort.Strings(values)
		return strings.Join(values, ",")
	}
	// 中文键本身是 zh-CN，数组仅保留 en。
	for _, key := range []string{
		"移除设备（保留备份）", "已移除设备", removalUIKeepNotice, "确认移除", "正在移除…", "设备已移除，备份未删除。",
		removalUIReaddNotice, "正在读取已移除设备…", "没有已移除的设备。", "已移除 {0} 台设备。", "读取失败，请重试。",
		"移除时间：{0}", "上次备份：{0}", "移除时未删除备份。", "设备正忙，请等待当前操作结束后重试。",
		"设备未配对，无法还原备份。请先通过 USB 连接并完成信任配对。",
	} {
		translations := catalog[key]
		if len(translations) != 1 {
			t.Errorf("%q 应仅保留英文译文（中文为键）", key)
			continue
		}
		for i, locale := range []string{"en"} {
			if strings.TrimSpace(translations[i]) == "" || placeholders(translations[i]) != placeholders(key) {
				t.Errorf("%s 文案为空或占位符不一致：%s", locale, key)
			}
		}
	}
	removalUIContains(t, strings.Join(catalog[removalUIKeepNotice], " "), "Backup files are kept", "add it again", "settings return to defaults")
	removalUIContains(t, strings.Join(catalog[removalUIReaddNotice], " "), "requires the cable", "settings return to defaults", "Backup files are kept")
	i18n := removalUIRead(t, "webui/js/i18n.js")
	removalUIContains(t, i18n, "import native from './catalog-native.js", "backend, tasks, content, core, native")
}

func TestRemovedDevicesDrawerKeepsMobileLayoutWithinViewport(t *testing.T) {
	list := removalUIFunction(t, removalUIRead(t, "webui/js/native-platform.js"), "showNativeRemovedDevices")
	removalUIContains(t, list, `class="tk-group"`, "row.className = 'tk-settingrow'", "info.style.minWidth = '0'", "info.style.overflowWrap = 'anywhere'", "button.style.flexShrink = '0'", "scrollInset:true")
}
