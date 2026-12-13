package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

func TestHandleStatusEncryptionFields(t *testing.T) {
	app := newApplication() // secretStore 为 nil（未配置密钥）
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rr := httptest.NewRecorder()
	app.handleStatus(rr, req)

	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	v, ok := resp["encryption_available"]
	if !ok {
		t.Fatal("status 应包含 encryption_available 字段")
	}
	if v != false {
		t.Errorf("无密钥时 encryption_available 应为 false，得到 %v", v)
	}
	if _, ok := resp["encryption_key_configured"]; !ok {
		t.Error("status 应包含 encryption_key_configured 字段")
	}
}

func TestHandleStatusEncryptionAvailableTrue(t *testing.T) {
	app := newApplication()
	store, err := newAESSecretStore(testKey32(), tempSecretsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	app.secretStore = store

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rr := httptest.NewRecorder()
	app.handleStatus(rr, req)

	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["encryption_available"] != true {
		t.Errorf("配置有效密钥后 encryption_available 应为 true，得到 %v", resp["encryption_available"])
	}
}

func TestHandleBackupInfoEndpoint(t *testing.T) {
	app := newApplication()
	runner := &mockRunner{}
	app.cmdRunner = runner.run
	runner.outputFn = func(name string, args []string, env []string) ([]byte, error) {
		return []byte("Backup version 3.3\nIsEncrypted: No"), nil
	}
	addOnlineDevice(app, "EP-INFO", connectionTypeDesc(connectTypeUSB))

	req := httptest.NewRequest(http.MethodGet, "/api/backup-info/EP-INFO", nil)
	rr := httptest.NewRecorder()
	app.handleBackupInfo(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d，body=%s", rr.Code, rr.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	info, _ := resp["info"].(string)
	if !strings.Contains(info, "Backup version") {
		t.Errorf("响应应含 info 输出，得到 %v", resp)
	}
}

func TestHandleBackupListEndpoint(t *testing.T) {
	app := newApplication()
	runner := &mockRunner{}
	app.cmdRunner = runner.run
	runner.outputFn = func(name string, args []string, env []string) ([]byte, error) {
		return []byte("a.db,AppDomain,100\nb.plist,HomeDomain,20\n"), nil
	}
	addOnlineDevice(app, "EP-LIST", connectionTypeDesc(connectTypeUSB))

	req := httptest.NewRequest(http.MethodGet, "/api/backup-list/EP-LIST", nil)
	rr := httptest.NewRecorder()
	app.handleBackupList(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d，body=%s", rr.Code, rr.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["count"].(float64) != 2 {
		t.Errorf("count 应为 2，得到 %v", resp["count"])
	}
}

func TestHandleBackupInfoWrongMethod(t *testing.T) {
	app := newApplication()
	req := httptest.NewRequest(http.MethodPost, "/api/backup-info/X", nil)
	rr := httptest.NewRecorder()
	app.handleBackupInfo(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST 到只读端点应 405，得到 %d", rr.Code)
	}
}

func TestHandleBackupUnbackEndpoint(t *testing.T) {
	app, backupPath := newLocalUnbackTestApp(t, "EP-UNBACK")
	app.enableExperimentalOperations = true
	started := make(chan struct{})
	releaseStreamer := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseStreamer) }) }
	defer release()
	app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
		close(started)
		<-releaseStreamer
		return nil
	}

	req := httptest.NewRequest(http.MethodPost, "/api/backup-unback/EP-UNBACK", nil)
	req.Header.Set("X-IPhoneBackup-CSRF", "1") // 端点现要求 CSRF 头
	rr := httptest.NewRecorder()
	app.handleBackupUnback(rr, req)

	// 长操作返回真实操作标识与 202，不能将已提交当作成功。
	operationReply(t, rr)
	// 后台确应触发本地 Manifest.db 解包
	startTimeout := time.NewTimer(time.Second)
	defer startTimeout.Stop()
	select {
	case <-started:
	case <-startTimeout.C:
		t.Fatal("unback 后台命令未在超时内执行")
	}
	if !backupOperationInProgress(app, "EP-UNBACK") {
		t.Fatal("Manifest 流处理期间应保持 unback 操作状态")
	}
	release()
	waitForBackupOperationIdle(t, app, "EP-UNBACK")

	markerPath := filepath.Join(backupPath, "_unback_", ".iosbackup-unback.json")
	marker, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("unback 后台任务完成后应发布完成标记: %v", err)
	}
	var summary unbackSummary
	if err := json.Unmarshal(marker, &summary); err != nil {
		t.Fatalf("解析 unback 完成标记失败: %v", err)
	}
	if summary.CompletedAt == "" || summary.Files != 0 || summary.Directories != 0 || summary.SkippedSymlinks != 0 {
		t.Fatalf("unback 完成标记内容错误: %+v", summary)
	}
	entries, err := os.ReadDir(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".iosbackup-unback-") {
			t.Fatalf("unback 完成后不应残留临时目录 %s", entry.Name())
		}
	}
}

func TestHandleBackupUnbackLocalArchiveRejections(t *testing.T) {
	const udid = "HTTP-LOCAL-ARCHIVE"
	for _, tc := range []struct {
		name        string
		setup       func(*application)
		removeFiles []string
		wantCode    string
		wantDetail  bool
	}{
		{
			name: "unknown",
			setup: func(a *application) {
				delete(a.configs, udid)
				delete(a.devices, udid)
			},
			wantCode: i18n.DeviceNotFound,
		},
		{
			name: "discovery_only",
			setup: func(a *application) {
				delete(a.configs, udid)
				delete(a.devices, udid)
				a.discoveryDevices = map[string]*device{udid: {UDID: udid, IsOnline: true, Connection: connectTypeUSB}}
			},
			wantCode: i18n.DeviceNotFound,
		},
		{
			name:     "nil_config_and_device",
			setup:    func(a *application) { a.configs[udid] = nil; a.devices[udid] = nil },
			wantCode: i18n.DeviceNotFound,
		},
		{
			name:     "removed",
			setup:    func(a *application) { now := a.nowTime(); a.configs[udid].RemovedAt = &now },
			wantCode: i18n.DeviceRemovedOperation,
		},
		{
			name:     "removal_pending",
			setup:    func(a *application) { a.deviceRemovalPending[udid] = true },
			wantCode: i18n.RemovalPending,
		},
		{
			name:     "backup_busy",
			setup:    func(a *application) { a.backupInProgress[udid] = true },
			wantCode: i18n.Busy,
		},
		{
			name:     "check_busy",
			setup:    func(a *application) { a.checkInProgress[udid] = true },
			wantCode: i18n.Busy,
		},
		{
			// Info.plist 仍在：hasLocalBackup 通过后由 Manifest 预检报文件错误。
			name:        "missing_manifest",
			removeFiles: []string{"Manifest.db"},
			wantCode:    i18n.OperationFailed,
			wantDetail:  true,
		},
		{
			// Manifest.db 不是 hasLocalBackup 的标记，需释放刚取得的本地槽。
			name:        "missing_backup_markers",
			removeFiles: []string{"Info.plist"},
			wantCode:    i18n.BackupMissing,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, backupPath := newLocalUnbackTestApp(t, udid)
			t.Cleanup(app.closeBackupIndex)
			app.enableExperimentalOperations = true
			if tc.setup != nil {
				tc.setup(app)
			}
			for _, name := range tc.removeFiles {
				if err := os.Remove(filepath.Join(backupPath, name)); err != nil {
					t.Fatal(err)
				}
			}
			defer guardLocalArchiveOnly(t, app, udid)()
			backupBusy := maps.Clone(app.backupInProgress)
			checkBusy := maps.Clone(app.checkInProgress)
			removalPending := maps.Clone(app.deviceRemovalPending)
			candidate := cloneDevice(app.discoveryDevices[udid])
			var manifestCalls atomic.Int32
			app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
				manifestCalls.Add(1)
				return errors.New("rejected HTTP unback must not read Manifest rows")
			}

			// 只遍历合成临时数据；同时发现解包目录、完成标记、索引/登记文件及源文件变化。
			snapshotFiles := func() map[string]string {
				t.Helper()
				files := make(map[string]string)
				for _, root := range []string{filepath.Dir(app.paths.BackupsRoot), app.paths.ConfigsRoot} {
					err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
						if err != nil {
							return err
						}
						files[path] = info.Mode().String()
						if info.Mode().IsRegular() {
							data, err := os.ReadFile(path)
							if err != nil {
								return err
							}
							files[path] += "\x00" + string(data)
						}
						return nil
					})
					if err != nil {
						t.Fatalf("snapshot temporary files: %v", err)
					}
				}
				return files
			}
			beforeFiles := snapshotFiles()
			req := httptest.NewRequest(http.MethodPost, "/api/backup-unback/"+udid, nil)
			req.Header.Set(csrfHeader, "1")
			rr := httptest.NewRecorder()
			app.handleBackupUnback(rr, req)

			// writeOperationError 保留调用处的 409，不将 unknown/removed 改成 404/410。
			if rr.Code != http.StatusConflict {
				t.Errorf("want HTTP 409, got %d: %s", rr.Code, rr.Body.String())
			}
			if rr.Code == http.StatusAccepted {
				// 回归时先收尾意外任务，避免异步写入逃过断言或越过临时目录清理。
				waitNativeOperation(t, app, rr)
			}
			var reply map[string]any
			if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil {
				t.Fatalf("invalid error response: %v", err)
			}
			if reply["code"] != tc.wantCode || reply["message_code"] != tc.wantCode {
				t.Errorf("want code/message_code %q, got %s", tc.wantCode, rr.Body.String())
			}
			if message, _ := reply["error"].(string); message == "" {
				t.Error("rejection omitted the error message")
			}
			if _, ok := reply["operation_id"]; ok {
				t.Error("rejected request returned an operation ID")
			}
			if tc.wantDetail {
				detail, _ := reply["detail"].(string)
				if !strings.HasPrefix(detail, "read Manifest.db: ") || !strings.Contains(detail, filepath.Join(backupPath, "Manifest.db")) {
					t.Errorf("missing Manifest must retain its file diagnostic, got %q", detail)
				}
			} else if _, ok := reply["detail"]; ok {
				t.Errorf("known rejection should not contain tool/OS detail: %s", rr.Body.String())
			}

			app.mu.RLock()
			if !reflect.DeepEqual(backupBusy, app.backupInProgress) || !reflect.DeepEqual(checkBusy, app.checkInProgress) {
				t.Error("rejected request changed existing busy state or leaked a local slot")
			}
			if !reflect.DeepEqual(removalPending, app.deviceRemovalPending) || !reflect.DeepEqual(candidate, app.discoveryDevices[udid]) {
				t.Error("rejected request changed removal/discovery state")
			}
			if len(app.nativeOperations) != 0 || len(app.backupChecks) != 0 || len(app.backupJobs) != 0 {
				t.Error("rejected request created a background operation/check/backup job")
			}
			manager := app.backupIndex
			app.mu.RUnlock()
			if manager != nil {
				manager.mu.Lock()
				if len(manager.writes) != 0 || len(manager.jobs) != 0 || len(manager.currentReads) != 0 || len(manager.captures) != 0 {
					t.Error("rejected request retained index work or a lease")
				}
				manager.mu.Unlock()
			}
			if calls := manifestCalls.Load(); calls != 0 {
				t.Errorf("rejected request streamed Manifest rows %d times", calls)
			}
			if !reflect.DeepEqual(beforeFiles, snapshotFiles()) {
				t.Error("rejected request created output or changed temporary source/configuration files")
			}
		})
	}
}

func backupOperationInProgress(app *application, udid string) bool {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.backupInProgress[udid]
}

// waitForBackupOperationIdle 等待 Unback 的 defer release 执行；这是后台任务返回前的最后一个可观测状态变化。
func waitForBackupOperationIdle(t *testing.T, app *application, udid string) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(time.Second)
	defer timeout.Stop()
	for {
		if !backupOperationInProgress(app, udid) {
			return
		}
		select {
		case <-ticker.C:
		case <-timeout.C:
			t.Fatalf("unback 后台任务未在超时内完成")
		}
	}
}
