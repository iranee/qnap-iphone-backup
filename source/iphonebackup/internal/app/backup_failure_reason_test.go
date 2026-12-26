package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"iphonebackup/internal/i18n"
)

func TestBackupHandshakeFailureReasonMapping(t *testing.T) {
	generic := errors.New("exit status 255")
	for _, tc := range []struct{ stage, want string }{
		{"lockdown_session", i18n.BackupTrustSessionFailed},
		{"notification_proxy", i18n.BackupServiceUnavailable},
		{"afc_init", i18n.BackupServiceUnavailable},
		{"start_service", i18n.BackupServiceUnavailable},
		{"service_connect", i18n.BackupServiceUnavailable},
		{"service_tls", i18n.BackupServiceUnavailable},
		{"device_link_initial_receive", i18n.BackupHandshakeIncomplete},
		{"device_link_version", i18n.BackupHandshakeIncomplete},
		{"device_link_reply_send", i18n.BackupHandshakeIncomplete},
		{"device_link_ready_receive", i18n.BackupHandshakeIncomplete},
		{"mobilebackup2_client_new", i18n.BackupHandshakeIncomplete},
		{"mobilebackup2_hello_send", i18n.BackupHandshakeIncomplete},
		{"mobilebackup2_hello_receive", i18n.BackupHandshakeIncomplete},
		{"mobilebackup2_hello", i18n.BackupHandshakeIncomplete},
		{"lockdown_release", ""},
		{"unknown_stage", ""},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			line := "event=backup.handshake_failed stage=" + tc.stage + " domain=dl result=error code=-5"
			got := backupHandshakeFailureReason(generic, line)
			var coded *i18n.Error
			if tc.want == "" {
				if got != generic || errors.As(got, &coded) {
					t.Fatalf("stage %s must keep the generic error, got %v", tc.stage, got)
				}
				return
			}
			if !errors.As(got, &coded) || coded.Code != tc.want || !errors.Is(got, generic) {
				t.Fatalf("stage %s: got %v, want code %s wrapping the original error", tc.stage, got, tc.want)
			}
			// 英文文案进了错误串，不能被按文字归类的旧逻辑误判成别的原因
			if state, code := backupFailureState(got); state != backupStateFailed || code != "backup_failed" {
				t.Fatalf("stage %s reclassified as %s/%s", tc.stage, state, code)
			}
			if messageCode, params := backupFailureMessage(got, "backup_failed"); messageCode != tc.want || params != nil {
				t.Fatalf("stage %s published %q %v", tc.stage, messageCode, params)
			}
			if strings.Contains(got.Error(), "handshake_failed") || strings.Contains(got.Error(), "IOSBK_BACKUP_DIAG") {
				t.Fatalf("public error carries handshake diagnostics: %v", got)
			}
		})
	}
}

func TestBackupHandshakeFailureReasonKeepsExistingClassification(t *testing.T) {
	line := "event=backup.handshake_failed stage=start_service domain=lockdown result=error code=-17"
	if got := backupHandshakeFailureReason(nil, line); got != nil {
		t.Fatalf("nil error became %v", got)
	}
	generic := errors.New("exit status 1")
	if got := backupHandshakeFailureReason(generic, ""); got != generic {
		t.Fatalf("missing handshake summary changed the error: %v", got)
	}
	alreadyCoded := operationError(i18n.NotCharging, generic, "")
	for name, err := range map[string]error{
		"stalled":        errBackupStalled,
		"disconnected":   errDeviceDisconnected,
		"cancelled":      context.Canceled,
		"stopped":        errBackupStoppedByUser,
		"device locked":  fmt.Errorf("device locked: %w", generic),
		"storage":        errors.New("open file: no space left on device"),
		"already coded":  alreadyCoded,
		"history reason": operationError(i18n.HistoryCapacity, generic, ""),
	} {
		if got := backupHandshakeFailureReason(err, line); got != err {
			t.Fatalf("%s: existing classification was replaced by %v", name, got)
		}
	}
}

func TestBackupHandshakeFailureReasonReachesStatusAndNotificationCode(t *testing.T) {
	for _, tc := range []struct{ name, script, wantErrorCode, wantMessageCode string }{
		{"trust session", `printf 'IOSBK_BACKUP_DIAG v=1 stage=lockdown_session domain=lockdown result=begin code=0\n' >&2
printf 'IOSBK_BACKUP_DIAG v=1 stage=lockdown_session domain=lockdown result=error code=-21 elapsed_ms=12\n' >&2
printf 'ERROR: Could not connect to lockdownd, error code -21\n'
exit 255`, "backup_failed", i18n.BackupTrustSessionFailed},
		{"service start", `printf 'IOSBK_BACKUP_DIAG v=1 stage=lockdown_session domain=lockdown result=ok code=0 elapsed_ms=12\n' >&2
printf 'IOSBK_BACKUP_DIAG v=1 stage=start_service domain=lockdown result=begin code=0\n' >&2
printf 'IOSBK_BACKUP_DIAG v=1 stage=start_service domain=lockdown result=error code=-17 ssl_requested=1 elapsed_ms=3\n' >&2
printf 'ERROR: Could not start service com.apple.mobilebackup2: Password protected\n'
exit 255`, "backup_failed", i18n.BackupServiceUnavailable},
		{"protocol handshake", `printf 'IOSBK_BACKUP_DIAG v=1 stage=start_service domain=lockdown result=ok code=0 ssl_requested=1 elapsed_ms=5\n' >&2
printf 'IOSBK_BACKUP_DIAG v=1 stage=mobilebackup2_hello_receive domain=mb2 result=error code=-8 elapsed_ms=10\n' >&2
printf 'Could not perform backup protocol version exchange, error code -8\n'
exit 255`, "backup_failed", i18n.BackupHandshakeIncomplete},
		{"device locked wins over handshake stage", `printf 'IOSBK_BACKUP_DIAG v=1 stage=mobilebackup2_hello_receive domain=mb2 result=error code=-8 elapsed_ms=10\n' >&2
printf 'ErrorCode 208: Device locked (MBErrorDomain/208)\n'
exit 48`, "device_locked", i18n.DeviceLocked},
		{"completed handshake stays generic", `printf 'IOSBK_BACKUP_DIAG v=1 stage=mobilebackup2_hello domain=mb2 result=ok code=0 elapsed_ms=10\n' >&2
printf 'Backup Failed (Error Code 1).\n'
exit 1`, "backup_failed", i18n.BackupFailed},
		{"tool without handshake diagnostics stays generic", `printf 'ERROR: Could not connect to lockdownd, error code -21\n'
exit 255`, "backup_failed", i18n.BackupFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				return newExecCmd(ctx, "/bin/sh", "-c", tc.script)
			}
			err := app.PerformBackup("CONTROL")
			if err == nil {
				t.Fatal("expected backup failure")
			}
			d := app.buildStatusSnapshot().Devices[0]
			if d.LastBackupErrorCode != tc.wantErrorCode || d.LastBackupMessageCode != tc.wantMessageCode {
				t.Fatalf("status = %q/%q, want %q/%q (err=%v)", d.LastBackupErrorCode, d.LastBackupMessageCode, tc.wantErrorCode, tc.wantMessageCode, err)
			}
			if strings.Contains(d.LastBackupError, "IOSBK_BACKUP_DIAG") || strings.Contains(d.LastBackupError, "handshake_failed") {
				t.Fatalf("public error carries handshake diagnostics: %q", d.LastBackupError)
			}
			// 任务记录仍只落封闭的粗分类，细分原因不改变已保存记录的格式
			records := app.backupJobRecords.list("CONTROL")
			if len(records) != 1 || records[0].ErrorCode != tc.wantErrorCode {
				t.Fatalf("job record = %+v, want error code %q", records, tc.wantErrorCode)
			}
			_, failureCode := backupFailureState(err)
			if messageCode, _ := backupFailureMessage(err, failureCode); messageCode != tc.wantMessageCode {
				t.Fatalf("notification reason code = %q, want %q", messageCode, tc.wantMessageCode)
			}
		})
	}
}

func TestBackupFailureReasonMessagesAreTranslated(t *testing.T) {
	for _, code := range []string{i18n.BackupTrustSessionFailed, i18n.BackupServiceUnavailable, i18n.BackupHandshakeIncomplete, i18n.BackupEncryptedQueryUnsupported, i18n.BackupPasswordMissing} {
		english, chinese := i18n.Text("en", code, nil), i18n.Text("zh-CN", code, nil)
		if english == "" || chinese == "" || english == chinese || english == code || chinese == code {
			t.Fatalf("%s lacks a translated reason: en=%q zh=%q", code, english, chinese)
		}
		if strings.ContainsAny(chinese, ";；") {
			t.Fatalf("%s Chinese copy must not use semicolons: %q", code, chinese)
		}
	}
}

func TestBackupDiagnosticLineMasksDeviceIdentifiers(t *testing.T) {
	for _, udid := range []string{"00008110-001A2B3C4D5E6F70", "0123456789abcdef0123456789abcdef01234567"} {
		got, ok := matchBackupDiagnosticLine("No device found with udid " + udid + ".")
		if !ok || strings.Contains(got, udid) || got != "No device found with udid <id>." {
			t.Fatalf("device identifier was not masked: ok=%v got=%q", ok, got)
		}
		app := newApplication()
		job := &backupJob{device: &device{UDID: udid, Connection: connectionTypeDesc(connectTypeUSB)}, request: backupRequest{Mode: "auto"}}
		summary := app.formatBackupFailureLog(job, errors.New("device "+udid+" rejected the request"))
		if strings.Contains(summary, udid) || !strings.Contains(summary, "<id>") {
			t.Fatalf("failure summary leaked a device identifier: %q", summary)
		}
	}
}
