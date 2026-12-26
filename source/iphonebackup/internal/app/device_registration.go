package app

import (
	"errors"
	"net/http"
	"sort"
	"time"

	"iphonebackup/internal/i18n"
)

const (
	registrationRegistered = "registered"
	registrationRevoked    = "revoked"
)

var (
	errDeviceNotRegistered = errors.New("device_not_registered")
	errDiscoveryRequired   = errors.New("discovery_authorization_required")
)

// Pointer identity binds consent to one observed USB attachment, not just a UDID.
// The mux epoch additionally invalidates observations across service restarts.
type deviceRegistrationAttempt struct {
	token     string
	candidate *device
	epoch     uint64
	check     uint64
}

func (app *application) isDeviceRegisteredUnsafe(udid string) bool {
	cfg := app.configs[udid]
	return cfg != nil && cfg.RegistrationState == registrationRegistered && cfg.RemovedAt == nil
}

func discoveryWindowValid(status usbDiscoveryStatus, token string) bool {
	return discoveryTokenValid(token) && status.Token == token && status.Supported && status.Confirmed &&
		status.Requested && status.Active && status.USBRunning && status.Error == "" && status.ExpiresAt > time.Now().Unix()
}

// Called before transport-policy filtering, under app.mu. Unknown Wi-Fi is ignored.
// A missing or uncertain USB observation destroys the attachment identity immediately.
func (app *application) updateDiscoveryDevicesUnsafe(online map[string]*device, valid bool, now time.Time) {
	if app.discoveryDevices == nil {
		app.discoveryDevices = make(map[string]*device)
	}
	for udid := range app.discoveryDevices {
		d := online[udid]
		if !valid || d == nil || d.Connection != connectTypeUSB || app.isDeviceRegisteredUnsafe(udid) {
			delete(app.discoveryDevices, udid)
			if !app.isDeviceRegisteredUnsafe(udid) {
				delete(app.deviceOperationStates, udid)
			}
		}
	}
	if !valid {
		return
	}
	for udid, d := range online {
		if d.Connection != connectTypeUSB || !udidPattern.MatchString(udid) || app.isDeviceRegisteredUnsafe(udid) || app.deviceRemovalPending[udid] {
			continue
		}
		if app.discoveryDevices[udid] == nil {
			candidate := &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true}
			candidate.applyNameFallback("")
			app.discoveryDevices[udid] = candidate
		}
		app.discoveryDevices[udid].LastSeen = now
	}
}

// Caller holds usbDiscoveryMu then app.mu (never acquire usbDiscoveryMu under mu).
func (app *application) registrationCurrentUnsafe(d *device, status usbDiscoveryStatus) bool {
	a := d.registration
	return a != nil && discoveryWindowValid(status, a.token) && app.registrationAttachmentCurrentUnsafe(d)
}

func (app *application) registrationAttachmentCurrentUnsafe(d *device) bool {
	a := d.registration
	return a != nil && app.startupReadyUnsafe() && app.rootCtx.Err() == nil && !app.connectionClosed &&
		app.discoveryDevices[d.UDID] == a.candidate && a.candidate.IsOnline && !a.candidate.PresenceUnknown &&
		d.Connection == connectTypeUSB && app.connectionEpochUnsafe(d) == a.epoch &&
		app.deviceOperationStates[d.UDID].pairingCheck == a.check && !app.deviceRemovalPending[d.UDID] &&
		!app.isDeviceRegisteredUnsafe(d.UDID)
}

func (app *application) registrationCurrent(d *device) bool {
	app.usbDiscoveryMu.Lock()
	defer app.usbDiscoveryMu.Unlock()
	status := app.usbDiscoveryStatusUnsafe()
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.registrationCurrentUnsafe(d, status)
}

// Admission, pairing lease and publisher identity are reserved synchronously before 202.
func (app *application) beginDeviceRegistration(udid, token string) (*device, func(), error) {
	app.usbDiscoveryMu.Lock()
	defer app.usbDiscoveryMu.Unlock()
	status := app.usbDiscoveryStatusUnsafe()
	app.mu.Lock()
	defer app.mu.Unlock()
	if !discoveryWindowValid(status, token) || !app.startupReadyUnsafe() {
		return nil, nil, errDiscoveryRequired
	}
	candidate := app.discoveryDevices[udid]
	if candidate == nil || !candidate.IsOnline || candidate.PresenceUnknown || candidate.Connection != connectTypeUSB || app.deviceRemovalPending[udid] || app.isDeviceRegisteredUnsafe(udid) {
		return nil, nil, errDiscoveryRequired
	}
	if app.deviceRemovalBusyUnsafe(udid) {
		return nil, nil, errDeviceBusy
	}
	d := cloneDevice(candidate)
	app.pairingCheckSequence++
	d.registration = &deviceRegistrationAttempt{token: token, candidate: candidate, epoch: app.connectionEpochUnsafe(d), check: app.pairingCheckSequence}
	state := deviceOperationState{PairingState: pairingStateChecking, pairingCheck: app.pairingCheckSequence}
	app.deviceOperationStates[udid] = state
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		delete(app.deviceOperationStates, udid)
		return nil, nil, err
	}
	if app.pairingInProgress == nil {
		app.pairingInProgress = make(map[string]bool)
	}
	app.pairingInProgress[udid] = true
	end := app.retainConnectionTaskUnsafe(d)
	return d, func() {
		app.mu.Lock()
		delete(app.pairingInProgress, udid)
		app.mu.Unlock()
		end()
	}, nil
}

// Used only by the explicit pairing pipeline; paired is not visible until durable commit.
func (app *application) registrationPublisher(d *device) func(string, string, string, string) bool {
	return func(udid, stateCode, code, message string) bool {
		if udid != d.UDID {
			return false
		}
		// Lock order shared with removal/config saves and discovery stop.
		app.configPersistMu.Lock()
		app.usbDiscoveryMu.Lock()
		app.mu.Lock()
		accepted := false
		if app.registrationCurrentUnsafe(d, app.usbDiscoveryStatusUnsafe()) {
			if stateCode == pairingStatePaired {
				cfg := app.defaultBackupConfig(udid, d.knownName())
				cfg.RegistrationState = registrationRegistered
				cfg.DeviceType = d.DeviceType
				// Never inherit polluted/forgotten schedules, IPs, paths or auto-backup.
				app.settleDefaultDirectoryUnsafe(cfg, cfg.Name)
				err := app.configStore.putRegistration(*cfg, func() bool {
					return app.registrationCurrentUnsafe(d, app.usbDiscoveryStatusUnsafe())
				})
				if err != nil {
					stateCode, code, message = pairingStateFailed, "registration_save_failed", "设备登记未保存，请保持发现窗口打开后重试。"
				} else {
					app.configs[udid] = cfg
					registered := cloneDevice(d)
					registered.registration = nil
					app.devices[udid] = registered
					delete(app.discoveryDevices, udid)
					delete(app.backupHolds, udid)
					accepted = true
				}
			} else {
				accepted = true
			}
			state := app.deviceOperationStates[udid]
			state.PairingState, state.PairingErrorCode, state.PairingError = stateCode, code, message
			app.deviceOperationStates[udid] = state
		}
		app.mu.Unlock()
		app.usbDiscoveryMu.Unlock()
		app.configPersistMu.Unlock()
		if accepted && stateCode == pairingStatePaired {
			app.prepareDeviceFolder(udid)
			// 设备重新登记后才参与自动续做。它被移除期间留下的待整理保存要在这里叫醒续做循环。
			app.sealingController().wake()
		}
		app.broadcastStatus()
		return accepted
	}
}

func (app *application) discoveryDevicesSnapshotUnsafe(status usbDiscoveryStatus, registered []deviceStatusDTO) []deviceStatusDTO {
	out := make([]deviceStatusDTO, 0)
	if !discoveryWindowValid(status, status.Token) {
		return out
	}
	for _, d := range registered {
		if d.Online && d.PresenceKnown && d.Conn == connectTypeUSB {
			out = append(out, d)
		}
	}
	for udid, d := range app.discoveryDevices {
		if app.deviceRemovalPending[udid] || !d.IsOnline || d.PresenceUnknown || d.Connection != connectTypeUSB ||
			!udidPattern.MatchString(udid) || app.isDeviceRegisteredUnsafe(udid) {
			continue
		}
		state := app.deviceOperationStates[udid]
		if state.PairingState == "" {
			state.PairingState = pairingStateUnknown
		}
		// Candidate availability is only for explicit registration in this discovery window.
		// Do not pass an unregistered device to formal-device admission or grant media/backup access.
		available := app.startupReadyUnsafe() && app.connectionAdmissionUnsafe(nil) == nil &&
			!app.connectionUnavailableUnsafe(connectionUSB) && !app.deviceRemovalBusyUnsafe(udid)
		out = append(out, deviceStatusDTO{UDID: udid, Name: d.Name, DeviceType: d.DeviceType,
			Conn: connectTypeUSB, ConnectionMode: connectionModeAuto, Online: true, PresenceKnown: true,
			OperationsAvailable: available,
			PairingState:        state.PairingState, PairingErrorCode: state.PairingErrorCode, PairingError: state.PairingError,
			BackupState: backupStateIdle})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UDID < out[j].UDID })
	return out
}

// Adapter guard lives at the route boundary; no frontend/appearance files change.
func (app *application) handleRegisteredDeviceConfig(w http.ResponseWriter, r *http.Request) {
	if !app.webUIReadAllowed(w, r) {
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/webui-config/")
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	app.mu.RLock()
	registered := app.isDeviceRegisteredUnsafe(udid) && !app.deviceRemovalPending[udid]
	app.mu.RUnlock()
	if !registered {
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}
	app.handleWebUIConfig(w, r)
}
