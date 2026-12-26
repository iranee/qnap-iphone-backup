package app

import (
	"errors"
	"strings"

	"iphonebackup/internal/i18n"
)

// backupHandshakeFailureReason 只给原本归为通用失败的结果补上握手阶段原因，已有分类和已带原因的错误保持不变。
func backupHandshakeFailureReason(err error, handshakeLine string) error {
	if err == nil || handshakeLine == "" {
		return err
	}
	var existing *i18n.Error
	if errors.As(err, &existing) {
		return err
	}
	if state, code := backupFailureState(err); state != backupStateFailed || code != "backup_failed" {
		return err
	}
	stage := ""
	for _, field := range strings.Fields(handshakeLine) {
		if value, ok := strings.CutPrefix(field, "stage="); ok {
			stage = value
			break
		}
	}
	var code string
	switch stage {
	case "lockdown_session":
		code = i18n.BackupTrustSessionFailed
	case "notification_proxy", "afc_init", "start_service", "service_connect", "service_tls":
		code = i18n.BackupServiceUnavailable
	case "device_link_initial_receive", "device_link_version", "device_link_reply_send", "device_link_ready_receive",
		"mobilebackup2_client_new", "mobilebackup2_hello_send", "mobilebackup2_hello_receive", "mobilebackup2_hello":
		code = i18n.BackupHandshakeIncomplete
	default:
		// lockdown_release 只是收尾提示，单凭它说不清握手停在哪一步
		return err
	}
	return operationError(code, err, "")
}
