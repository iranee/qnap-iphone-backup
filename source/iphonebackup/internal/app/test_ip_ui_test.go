package app

import (
	"os/exec"
	"testing"
)

func TestNativeConnectionAndEncryptionUseBackendEvidence(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--test", "--test-name-pattern=device conversion|encryption status is real|saving storage uses check-dir|unwritable check-dir|directory roots", "testdata/native-api.test.js")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("原生连接、加密及目录证据错误：%v\n%s", err, output)
	}
}

func TestIndexSharedHelpMessages(t *testing.T) {
	catalog := uiMessageCatalog(t)
	for _, key := range []string{"bset.offlineHelp", "bset.passcodeNote", "enc.stateOn", "bmgmt.count", "bmgmt.delDataTitle"} {
		for _, locale := range []string{"en", "zh-CN"} {
			if catalog[locale][key] == "" {
				t.Errorf("missing %s: %s", locale, key)
			}
		}
	}
	if catalog["en"]["enc.forgotUrl"] != "https://support.apple.com/en-us/108313" || catalog["zh-CN"]["enc.forgotUrl"] != "https://support.apple.com/zh-cn/108313" {
		t.Error("password help links must follow locale")
	}
}
