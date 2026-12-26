package app

import (
	"os/exec"
	"testing"
)

// The history saving status card, its pause/resume/retry/discard actions and
// the copy shown for every state are implemented in the embedded web UI. Their
// behaviour is asserted by the JavaScript tests selected below; this test only
// makes them part of the package test run. No NAS, phone or network is used.
func TestHistorySavingPageJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js 不可用")
	}
	cmd := exec.Command(node, "--test", "--test-name-pattern=history sav|discard|paused history state",
		"testdata/native-api.test.js", "testdata/next-workflow.test.js", "testdata/backup-progress.test.js", "testdata/native-i18n.test.js")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("整理保存的网页状态、操作或文案错误：%v\n%s", err, output)
	}
}
