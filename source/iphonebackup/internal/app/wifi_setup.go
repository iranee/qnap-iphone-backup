package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"iphonebackup/internal/i18n"
)

type wifiSetupResult struct {
	State   string `json:"state"`
	Enabled *bool  `json:"enabled"`
}

func parseWiFiSetupOutput(output []byte) wifiSetupResult {
	result := wifiSetupResult{State: "tool_failed"}
	found := false
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var candidate wifiSetupResult
		if found || json.Unmarshal(line, &candidate) != nil || candidate.State == "" {
			return wifiSetupResult{State: "tool_failed"}
		}
		result, found = candidate, true
	}
	return result
}

func (app *application) wifiSetupTool() string {
	if app.runtimeConfig.ToolsDir != "" {
		return filepath.Join(app.runtimeConfig.ToolsDir, "idevicewifi")
	}
	return filepath.Join(filepath.Dir(cmdIdeviceInfo), "idevicewifi")
}

func writeWiFiSetup(w http.ResponseWriter, status int, result wifiSetupResult) {
	writeJSON(w, status, map[string]any{
		"wifi_state": result.State, "wifi_enabled": result.Enabled,
		"error": status >= 400,
	})
}

func (app *application) handleWiFiSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/wifi-setup/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	d, _, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	defer func() { release(); app.broadcastStatus() }()
	app.mu.RLock()
	policyErr := app.connectionModeAdmissionUnsafe(&device{UDID: udid, Connection: connectTypeNetwork})
	app.mu.RUnlock()
	if policyErr != nil {
		writeOperationError(w, http.StatusConflict, policyErr, i18n.OperationFailed)
		return
	}
	if d.Connection != connectionTypeDesc(connectTypeUSB) {
		writeWiFiSetup(w, http.StatusConflict, wifiSetupResult{State: "usb_required"})
		return
	}
	end, err := app.beginConnectionTask(d)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	defer end()
	epoch := app.connectionEpoch(d)
	app.broadcastStatus()
	if output, err := app.runIdeviceCmd(r.Context(), cmdKindShort, d, cmdIdevicePair, "validate"); err != nil {
		state := "connection_failed"
		switch classifyPairingFailure(output, err, true).code {
		case "pairing_required", "trust_required", "trust_denied", "device_locked":
			state = "trust_required"
		}
		writeWiFiSetup(w, http.StatusConflict, wifiSetupResult{State: state})
		return
	}
	out, runErr := app.runIdeviceCmd(r.Context(), cmdKindShort, d, app.wifiSetupTool(), "enable")
	result := parseWiFiSetupOutput(out)
	confirmed := runErr == nil && result.State == "enabled" && result.Enabled != nil && *result.Enabled
	app.mu.Lock()
	current := app.devices[udid]
	valid := current != nil && current.IsOnline && !current.PresenceUnknown &&
		current.Connection == d.Connection && app.connectionEpochUnsafe(d) == epoch
	if valid && confirmed && r.Context().Err() == nil {
		current.Details.WiFiEnabled = result.Enabled
		current.wifiSetupRevision++
	}
	app.mu.Unlock()
	if !valid || r.Context().Err() != nil {
		writeWiFiSetup(w, http.StatusConflict, wifiSetupResult{State: "connection_changed"})
		return
	}
	if confirmed {
		app.addInfoLog(udid, "event=wifi.setup_enabled transport=usb readback=true")
		writeWiFiSetup(w, http.StatusOK, result)
		return
	}
	switch result.State {
	case "unsupported", "trust_required", "write_failed", "readback_failed", "disabled", "connection_failed":
	default:
		result = wifiSetupResult{State: "tool_failed"}
	}
	detail := "none"
	if runErr != nil {
		detail = strings.ReplaceAll(runErr.Error(), udid, "[device]")
		if len(detail) > 256 {
			detail = detail[:256]
		}
	}
	app.addWarnLog(udid, fmt.Sprintf("event=wifi.setup_failed code=%s process_error=%q output_bytes=%d", result.State, detail, len(out)))
	writeWiFiSetup(w, http.StatusBadGateway, result)
}
