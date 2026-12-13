package app

import (
	"os"
	"strings"
	"testing"
)

func readNativeProgressSource(t *testing.T, name string) string {
	t.Helper()
	directory := "webui/js/"
	if strings.HasSuffix(name, ".css") {
		directory = "webui/css/"
	}
	data, err := os.ReadFile(directory + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBackupProgressRecommendedMarkupContract(t *testing.T) {
	renderer := readNativeProgressSource(t, "task-view.js")
	for _, want := range []string{`data-native-progress=`, `data-native-transfer-speed`, `role="progressbar"`, `aria-valuemin="0"`, `aria-valuemax="100"`, `aria-valuenow=`} {
		if !strings.Contains(renderer, want) {
			t.Errorf("正式进度组件缺少约束 %q", want)
		}
	}
	if strings.Contains(renderer, "文件切换时这里会从零重新计算") || strings.Contains(renderer, `class="backup-file-track"`) {
		t.Fatal("当前文件只能使用次级文字，不能冒充总体进度")
	}
}

func TestBackupProgressRendererCoversApprovedStateMatrix(t *testing.T) {
	renderer := readNativeProgressSource(t, "task-view.js")
	for _, behavior := range []string{
		`if(task.native)return renderNativeTaskProgress(task,compact,now)`,
		`receiveSpeed(task,now)`,
		`nativeTransferMetrics(task)`,
		`if(!active(task))return taskStateLabel(task,stateLabel)`,
		`progress.phase!=='waiting_authorization'`,
		`task.nativeProgress?.state==='reconnecting'`,
		`progress.scope==='local'`, `progress.scope==='phone'`, `progress.scope==='check'`,
		`local.totalsKnown`,
	} {
		if !strings.Contains(renderer, behavior) {
			t.Errorf("真实外置进度渲染器缺少行为 %q", behavior)
		}
	}
}

func TestBackupProgressCopyIsBilingualAndActionable(t *testing.T) {
	catalog := uiMessageCatalog(t)
	for _, key := range []string{"progress.currentFile", "progress.currentFileHint", "progress.separator", "progress.reconnectingTitle", "progress.interruptedHint", "progress.storageHint"} {
		for _, locale := range []string{"en", "zh-CN"} {
			if catalog[locale][key] == "" {
				t.Errorf("missing progress translation %s: %s", locale, key)
			}
		}
	}
	if !strings.Contains(catalog["en"]["progress.storageHint"], "free space") || !strings.Contains(catalog["zh-CN"]["progress.storageHint"], "写入权限") {
		t.Fatal("storage failure needs actionable guidance")
	}
}
