package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const registrationTestUDID = "REGISTRATION-USB"

func registrationTestApp(t *testing.T) (*application, string) {
	t.Helper()
	a := nativeTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	a.rootCtx = ctx
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Error("unexpected external command; test must use synthetic runners")
		return nil, errors.New("no external commands")
	}
	t.Cleanup(func() {
		cancel()
		pairingMediaWait(t, func() bool {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.connectionTasks == 0 && len(a.pairingInProgress) == 0
		})
	})
	status := usbDiscoveryStatus{Protocol: 1, Token: strings.Repeat("a", 32), Requested: true, Active: true, USBRunning: true, ExpiresAt: time.Now().Add(time.Minute).Unix(), UpdatedAt: time.Now().Unix()}
	putDiscoveryStatus(t, a, status)
	registrationScan(a)
	return a, status.Token
}

func registrationScan(a *application) {
	a.applyPresenceSnapshot(map[string]*device{registrationTestUDID: {UDID: registrationTestUDID, Connection: connectTypeUSB}}, time.Now())
}

func registrationRun(t *testing.T, a *application, token string) string {
	t.Helper()
	d, release, err := a.beginDeviceRegistration(registrationTestUDID, token)
	if err != nil {
		t.Fatal(err)
	}
	return a.pairDeviceAcquiredInTask(d, release)
}

func assertUnregistered(t *testing.T, a *application) {
	t.Helper()
	a.mu.RLock()
	registered := a.isDeviceRegisteredUnsafe(registrationTestUDID)
	formal := a.devices[registrationTestUDID] != nil
	a.mu.RUnlock()
	if registered || formal || len(a.buildStatusSnapshot().Devices) != 0 {
		t.Fatal("untrusted candidate escaped into registered devices")
	}
	stored, err := a.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored[registrationTestUDID].RegistrationState == registrationRegistered {
		t.Fatal("uncommitted registration reached persistent state")
	}
}

func TestDeviceRegistrationScanIsolation(t *testing.T) {
	a, _ := registrationTestApp(t)
	a.applyPresenceSnapshot(map[string]*device{
		registrationTestUDID: {UDID: registrationTestUDID, Connection: connectTypeUSB},
		"UNKNOWN-WIFI":       {UDID: "UNKNOWN-WIFI", Connection: connectTypeNetwork},
	}, time.Now())
	if len(a.configs) != 0 || len(a.devices) != 0 || len(a.discoveryDevices) != 1 {
		t.Fatalf("scan created config/official/Wi-Fi candidate: %d/%d/%d", len(a.configs), len(a.devices), len(a.discoveryDevices))
	}
	a.refreshDetails() // Must not issue even ideviceinfo/validate for candidates.
	if d := a.loadPairedDevices(); len(d) != 0 {
		t.Fatalf("candidates became offline devices: %+v", d)
	}
	snap := a.buildStatusSnapshot()
	if len(snap.DiscoveryDevices) != 1 || !snap.DiscoveryDevices[0].OperationsAvailable || snap.DiscoveryDevices[0].LiveMediaAvailable || snap.DiscoveryDevices[0].PairingState == pairingStatePaired {
		t.Fatalf("invalid discovery DTO: %+v", snap.DiscoveryDevices)
	}
	putDiscoveryStatus(t, a, usbDiscoveryStatus{Protocol: 1, UpdatedAt: time.Now().Unix()})
	if len(a.buildStatusSnapshot().DiscoveryDevices) != 0 {
		t.Fatal("candidate visible outside confirmed discovery window")
	}
	assertUnregistered(t, a)
}

func TestDeviceRegistrationPairHTTPAdmission(t *testing.T) {
	for _, body := range []string{"", `{}`, `{"discovery_token":"bad"}`, `{"discovery_token":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`, `{"discovery_token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","extra":true}`} {
		t.Run(body, func(t *testing.T) {
			a, _ := registrationTestApp(t)
			w := httptest.NewRecorder()
			a.handlePairDevice(w, httptest.NewRequest(http.MethodPost, "/api/pair/"+registrationTestUDID, strings.NewReader(body)))
			if w.Code != http.StatusForbidden {
				t.Fatalf("candidate accepted without exact consent: %d %s", w.Code, w.Body)
			}
			assertUnregistered(t, a)
		})
	}
}

func TestDeviceRegistrationValidateAndCommit(t *testing.T) {
	for _, mode := range []string{"validated", "pair-then-validate", "pair-only", "denied", "plist-only"} {
		t.Run(mode, func(t *testing.T) {
			a, token := registrationTestApp(t)
			var calls []string
			a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
				if bin != cmdIdevicePair {
					t.Fatal("registration issued a non-pairing device command")
				}
				command := args[len(args)-1]
				calls = append(calls, command)
				if mode == "validated" || mode == "pair-then-validate" && len(calls) == 3 || command == "pair" && mode == "pair-only" || command == "pair" && mode == "pair-then-validate" {
					return []byte("SUCCESS"), nil
				}
				if command == "pair" {
					return []byte("denied the trust dialog"), errors.New("denied")
				}
				return []byte("not paired"), errors.New("not paired")
			}
			if mode == "plist-only" {
				if err := os.WriteFile(filepath.Join(a.paths.PairingDir, registrationTestUDID+".plist"), []byte("synthetic pairing record"), 0600); err != nil {
					t.Fatal(err)
				}
				if len(a.loadPairedDevices()) != 0 {
					t.Fatal("plist treated as enrollment")
				}
				assertUnregistered(t, a)
				return
			}
			state := registrationRun(t, a, token)
			if mode == "validated" || mode == "pair-then-validate" {
				cfg := a.configs[registrationTestUDID]
				if state != pairingStatePaired || cfg == nil || cfg.RegistrationState != registrationRegistered || cfg.AutoBackupEnabled || len(a.backupJobs) != 0 {
					t.Fatalf("registration failed or triggered backup: state=%s cfg=%+v", state, cfg)
				}
				stored, err := a.configStore.Load()
				if err != nil || stored[registrationTestUDID].RegistrationState != registrationRegistered {
					t.Fatalf("paired published before commit: %v %+v", err, stored)
				}
				snap := a.buildStatusSnapshot()
				if len(snap.Devices) != 1 || len(snap.DiscoveryDevices) != 1 || snap.DiscoveryDevices[0].PairingState != pairingStatePaired {
					t.Fatalf("completion DTO missing: %+v", snap)
				}
			} else {
				assertUnregistered(t, a)
				if state == pairingStatePaired {
					t.Fatal("pair exit success bypassed validate")
				}
			}
		})
	}
}

func TestDeviceRegistration202IsNotCompletion(t *testing.T) {
	a, token := registrationTestApp(t)
	started, finish := make(chan struct{}), make(chan struct{})
	a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		close(started)
		select {
		case <-finish:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	w := httptest.NewRecorder()
	a.handlePairDevice(w, httptest.NewRequest(http.MethodPost, "/api/pair/"+registrationTestUDID, strings.NewReader(`{"discovery_token":"`+token+`"}`)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("pair not accepted: %d %s", w.Code, w.Body)
	}
	<-started
	assertUnregistered(t, a)
	if got := a.buildStatusSnapshot().DiscoveryDevices[0].PairingState; got != pairingStateChecking {
		t.Fatalf("202 invented completion: %s", got)
	}
	close(finish)
	pairingMediaWait(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.isDeviceRegisteredUnsafe(registrationTestUDID) && !a.pairingInProgress[registrationTestUDID]
	})
}

func TestDeviceRegistrationPersistenceFailureRetry(t *testing.T) {
	a, token := registrationTestApp(t)
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	a.configStore.writeAtomic = func(string, []byte, os.FileMode) error { return errors.New("synthetic disk full") }
	registrationRun(t, a, token)
	assertUnregistered(t, a)
	state := a.buildStatusSnapshot().DiscoveryDevices[0]
	if state.PairingState != pairingStateFailed || state.PairingErrorCode != "registration_save_failed" || len(a.configs) != 0 {
		t.Fatalf("failure not retained on candidate: %+v", state)
	}
	// A failed registration must not survive through last-good fallback either.
	if _, err := os.Stat(a.configStore.lastGoodPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uncommitted registration wrote last-good: %v", err)
	}
	a.configStore.writeAtomic = nil
	if registrationRun(t, a, token) != pairingStatePaired {
		t.Fatal("candidate could not retry")
	}
}

func TestDeviceRegistrationRenameFailurePreservesConfig(t *testing.T) {
	a, token := registrationTestApp(t)
	cfg := a.defaultBackupConfig(registrationTestUDID, "polluted name")
	cfg.AutoBackupEnabled, cfg.RestoreEnabled, cfg.NetworkAddress = true, true, "192.0.2.7"
	a.configs[registrationTestUDID] = cfg
	if err := a.configStore.Put(*cfg); err != nil {
		t.Fatal(err)
	}
	before := make(map[string]string)
	for _, path := range []string{a.configStore.path, a.configStore.lastGoodPath} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = string(data)
	}
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	a.configStore.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
		if err := writeFileAtomic(path, data, mode); err != nil {
			return err
		}
		// Remove only the synthetic stage so the final rename, not the write, fails.
		return os.Remove(path)
	}
	if registrationRun(t, a, token) == pairingStatePaired {
		t.Fatal("failed rename published completion")
	}
	assertUnregistered(t, a)
	for path, want := range before {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("failed rename changed previous config %s: %v", path, err)
		}
	}
	if a.configs[registrationTestUDID] != cfg || a.buildStatusSnapshot().DiscoveryDevices[0].PairingErrorCode != "registration_save_failed" {
		t.Fatal("failed rename replaced original settings or lost retry error")
	}
	a.configStore.writeAtomic = nil
	if registrationRun(t, a, token) != pairingStatePaired {
		t.Fatal("registration could not retry after rename failure")
	}
	fresh := a.configs[registrationTestUDID]
	if fresh.AutoBackupEnabled || fresh.RestoreEnabled || fresh.NetworkAddress != "" || fresh.Name == cfg.Name {
		t.Fatalf("re-enrollment inherited polluted settings: %+v", fresh)
	}
}

func TestDeviceRegistrationStoppedTrustRetry(t *testing.T) {
	a, token := registrationTestApp(t)
	calls := 0
	a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		calls++
		if args[len(args)-1] == "validate" {
			return []byte("not paired"), errors.New("not paired")
		}
		return []byte("please accept the trust dialog"), errors.New("trust required")
	}
	d, release, err := a.beginDeviceRegistration(registrationTestUDID, token)
	if err != nil {
		t.Fatal(err)
	}
	epoch, publisher := a.connectionEpoch(d), a.pairingStatePublisher(d)
	state := a.attemptPairingAcquiredInTask(d, publisher, true)
	release()
	if state != pairingStateWaitingForTrust || calls != 2 {
		t.Fatalf("expected pending trust after validate/pair: state=%s calls=%d", state, calls)
	}
	if _, err := a.requestUSBDiscovery("stop", token, token); err != nil {
		t.Fatal(err)
	}
	a.retryPairAfterTrustInTask(d, epoch, publisher, time.Millisecond, 1)
	if calls != 2 {
		t.Fatal("stopped trust retry issued a device command")
	}
	assertUnregistered(t, a)
}

func TestDeviceRegistrationInvalidationRaces(t *testing.T) {
	for _, race := range []string{"expiry", "stop", "unconfirmed", "remove", "remove-again", "forget", "reconnect", "unknown-presence", "mux-restart"} {
		t.Run(race, func(t *testing.T) {
			a, token := registrationTestApp(t)
			if race == "remove-again" {
				if _, err := a.removeDevice(registrationTestUDID); err != nil {
					t.Fatal(err)
				}
				registrationScan(a)
			}
			started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
				close(started)
				select {
				case <-finish:
					return nil, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			d, release, err := a.beginDeviceRegistration(registrationTestUDID, token)
			if err != nil {
				t.Fatal(err)
			}
			go func() { a.pairDeviceAcquiredInTask(d, release); close(done) }()
			<-started
			switch race {
			case "expiry":
				status := a.usbDiscoverySnapshot()
				status.ExpiresAt = time.Now().Add(-time.Second).Unix()
				putDiscoveryStatus(t, a, status)
			case "stop":
				if _, err := a.requestUSBDiscovery("stop", token, token); err != nil {
					t.Fatal(err)
				}
			case "unconfirmed":
				if _, err := a.requestUSBDiscovery("start", strings.Repeat("b", 32), token); err != nil {
					t.Fatal(err)
				}
			case "remove", "remove-again":
				if _, err := a.removeDevice(registrationTestUDID); err != nil {
					t.Fatal(err)
				}
			case "forget":
				if err := a.forgetDevice(context.Background(), registrationTestUDID); err != nil {
					t.Fatal(err)
				}
				registrationScan(a) // Same cable, a fresh candidate cannot inherit consent.
			case "reconnect":
				a.applyPresenceSnapshot(nil, time.Now())
				registrationScan(a)
			case "unknown-presence":
				a.applyPresenceSnapshotValid(nil, nil, time.Now(), [2]bool{false, true}, 0)
				registrationScan(a)
			case "mux-restart":
				a.mu.Lock()
				a.invalidateConnectionProcessUnsafe(connectionUSB)
				a.mu.Unlock()
			}
			close(finish)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("pair did not finish")
			}
			assertUnregistered(t, a)
		})
	}
}

func TestDeviceRegistrationExpiryDuringDiskStage(t *testing.T) {
	a, token := registrationTestApp(t)
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	status := a.usbDiscoverySnapshot()
	a.configStore.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
		if err := writeFileAtomic(path, data, mode); err != nil {
			return err
		}
		status.ExpiresAt = time.Now().Add(-time.Second).Unix()
		putDiscoveryStatus(t, a, status)
		return nil
	}
	registrationRun(t, a, token)
	assertUnregistered(t, a)
	if _, err := os.Stat(a.configStore.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired staged config reached authoritative path: %v", err)
	}
}

func TestDeviceRegistrationMigrationAndOfflineModel(t *testing.T) {
	a, _ := registrationTestApp(t)
	old := make(map[string]backupConfig)
	for _, id := range []string{"HISTORY", "POLLUTED", "REVOKED", "REMOVED"} {
		cfg := *a.defaultBackupConfig(id, "saved name")
		cfg.DeviceType = "iPhone17,2"
		cfg.AutoBackupEnabled = true
		if id != "POLLUTED" {
			cfg.LastBackup = time.Date(2026, 7, 2, 3, 4, 5, 0, time.UTC)
		}
		if id == "REVOKED" {
			cfg.RegistrationState = registrationRevoked
		}
		if id == "REMOVED" {
			at := time.Now()
			cfg.RemovedAt = &at
		}
		old[id] = cfg
	}
	if err := a.configStore.Replace(old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.paths.PairingDir, "PLIST-ONLY.plist"), []byte("record"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	cards := a.loadPairedDevices()
	if len(cards) != 1 || cards["HISTORY"] == nil || cards["HISTORY"].DeviceType != "iPhone17,2" || cards["HISTORY"].IsOnline {
		t.Fatalf("migration lost history/model or admitted pollution: %+v", cards)
	}
	a.devices = cards
	if len(a.buildStatusSnapshot().Devices) != 1 || len(a.autoBackupCandidates()) != 1 {
		t.Fatal("offline authorized device lost admission")
	}
	stored, err := a.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	for id, cfg := range old {
		got := stored[id]
		if id == "HISTORY" {
			cfg.RegistrationState = registrationRegistered
		}
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(cfg)
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("migration changed original settings for %s: %+v", id, got)
		}
	}
	// No implicit ideviceinfo pairing for an authorized phone that has not been validated.
	d := cards["HISTORY"]
	d.Connection, d.IsOnline = connectTypeUSB, true
	a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == cmdIdeviceInfo && !argsHas(args, "-s") {
			t.Error("implicit pairing handshake allowed")
		}
		return nil, errors.New("synthetic unavailable metadata")
	}
	a.getDeviceInfoInTask(d)
	if d.DeviceType != "iPhone17,2" {
		t.Fatal("generic model overwrote saved model")
	}
}

func TestDeviceRegistrationForgetNoCableRemovalOrRestartResurrection(t *testing.T) {
	a, token := registrationTestApp(t)
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	registrationRun(t, a, token)
	cfg := a.configs[registrationTestUDID]
	cfg.AutoBackupEnabled, cfg.NetworkAddress, cfg.RestoreEnabled = true, "192.0.2.7", true
	cfg.LastBackup = time.Now()
	if err := a.configStore.Put(*cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.forgetDevice(context.Background(), registrationTestUDID); err != nil {
		t.Fatal(err)
	}
	registrationScan(a)
	assertUnregistered(t, a)
	if a.configs[registrationTestUDID] != nil {
		t.Fatal("same cable resurrected settings")
	}
	restarted := newApplicationWithRuntime(context.Background(), a.runtimeConfig)
	if err := restarted.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	registrationScan(restarted)
	assertUnregistered(t, restarted)
	if len(restarted.loadPairedDevices()) != 0 || len(restarted.configs) != 0 {
		t.Fatal("restart reconstructed forgotten config")
	}
	if registrationRun(t, a, token) != pairingStatePaired {
		t.Fatal("explicit re-enrollment failed")
	}
	fresh := a.configs[registrationTestUDID]
	if fresh.AutoBackupEnabled || fresh.RestoreEnabled || fresh.NetworkAddress != "" || !fresh.LastBackup.IsZero() {
		t.Fatalf("forgotten settings reused: %+v", fresh)
	}
}

func TestDeviceRegistrationBusinessAdmissionAndArchiveReads(t *testing.T) {
	a, _ := registrationTestApp(t)
	cfg := a.defaultBackupConfig(registrationTestUDID, "polluted name")
	cfg.AutoBackupEnabled, cfg.RestoreEnabled = true, true
	a.configs[registrationTestUDID] = cfg
	// Even an injected old runtime row must not bypass the central guard.
	a.devices[registrationTestUDID] = &device{UDID: registrationTestUDID, IsOnline: true, Connection: connectTypeUSB}
	if len(a.buildStatusSnapshot().Devices) != 0 || len(a.autoBackupCandidates()) != 0 || len(a.devicesSnapshot()) != 0 {
		t.Fatal("polluted device exposed")
	}
	if _, err := a.beginBackupJob(registrationTestUDID, connectTypeUSB, "", false); !errors.Is(err, errDeviceNotRegistered) {
		t.Fatalf("backup admitted: %v", err)
	}
	if _, release, err := a.acquireLiveMedia(registrationTestUDID); err == nil {
		release()
		t.Fatal("live media admitted")
	}
	if _, release, err := a.acquireRestoreSelection(restoreSelection{SourceDeviceID: registrationTestUDID, TargetDeviceID: registrationTestUDID, BackupID: "latest:" + registrationTestUDID, Transport: "usb", Reviewed: true}); err == nil {
		release()
		t.Fatal("restore admitted")
	}
	w := httptest.NewRecorder()
	a.handleSaveConfig(w, httptest.NewRequest(http.MethodPost, "/api/save-config/"+registrationTestUDID, strings.NewReader(`{"auto_backup_enabled":true}`)))
	if w.Code < 400 {
		t.Fatal("save-config admitted unregistered config")
	}
	w = httptest.NewRecorder()
	a.authManager = newBootstrapAuthManager(runtimeConfig{AuthEnabled: true})
	session, err := a.authManager.createSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/webui-config/"+registrationTestUDID, nil)
	request.AddCookie(&http.Cookie{Name: authSessionCookieName, Value: session})
	a.handleRegisteredDeviceConfig(w, request)
	if w.Code != http.StatusNotFound {
		t.Fatalf("settings admission did not hide unregistered config: %d %s", w.Code, w.Body)
	}
	// Existing local archives remain resolvable even without registration.
	if err := os.MkdirAll(filepath.Join(cfg.BackupDirectory, registrationTestUDID), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.resolveBackupIndexSource(context.Background(), registrationTestUDID); err != nil {
		t.Fatalf("offline archive read requires phone enrollment: %v", err)
	}
	// registration_state is server-controlled and not mergeable through settings.
	if err := mergeBackupConfig(cfg, map[string]json.RawMessage{"registration_state": json.RawMessage(`"registered"`)}); err == nil {
		t.Fatal("settings can forge enrollment")
	}
}

// Exercise the actual status DTO, HTTP admission and default 10-second retry
// scheduler together. No second request or replacement publisher is allowed.
func TestDeviceRegistrationUnlockAutoContinues(t *testing.T) {
	a, token := registrationTestApp(t)
	// The synthetic daemon must refresh its status while the real retry timer runs.
	status := a.usbDiscoverySnapshot()
	stopHeartbeat, heartbeatDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopHeartbeat:
				return
			case <-ticker.C:
				status.UpdatedAt = time.Now().Unix()
				putDiscoveryStatus(t, a, status)
			}
		}
	}()
	t.Cleanup(func() { close(stopHeartbeat); <-heartbeatDone })
	// Discovery candidates are carried by the SSE status snapshot, not /api/status.
	a.hub = newEventHub()
	a.lastSnapshotJSON = ""
	events := a.hub.Subscribe()
	defer a.hub.Unsubscribe(events)
	a.broadcastStatus()
	var snapshot statusSnapshot
	select {
	case payload := <-events:
		if err := json.Unmarshal(payload, &snapshot); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("backend did not publish discovery DTO")
	}
	if len(snapshot.Devices) != 0 || len(snapshot.DiscoveryDevices) != 1 {
		t.Fatalf("invalid backend DTO: %+v", snapshot)
	}
	candidate := snapshot.DiscoveryDevices[0]
	if !candidate.OperationsAvailable || candidate.LiveMediaAvailable || candidate.PairingState != pairingStateUnknown || snapshot.USBDiscovery.Token != token {
		t.Fatalf("active candidate cannot request pairing or gained formal access: %+v", candidate)
	}
	if _, err := a.beginBackupJob(candidate.UDID, connectTypeUSB, "", false); !errors.Is(err, errDeviceNotRegistered) {
		t.Fatalf("DTO availability granted backup access: %v", err)
	}
	steps := []pairingUnlockStep{
		{"validate", "passcode is set"},
		{"validate", "not paired"}, {"pair", "please accept the trust dialog"},
		{"validate", "not paired"}, {"pair", ""}, {"validate", ""},
	}
	started, finish := make(chan string, len(steps)), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(finish) }) })
	var calls atomic.Int32
	a.cmdRunner = func(ctx context.Context, bin string, args, _ []string) ([]byte, error) {
		i := int(calls.Add(1)) - 1
		if i >= len(steps) {
			t.Error("unexpected retry after completion")
			return nil, errors.New("unexpected command")
		}
		if bin != cmdIdevicePair || args[len(args)-1] != steps[i].command || !pairingMediaHeld(a, candidate.UDID) {
			t.Errorf("wrong command or missing lease: %s %v", bin, args)
		}
		started <- steps[i].command
		if i == len(steps)-1 {
			select {
			case <-finish:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if steps[i].failure != "" {
			return []byte(steps[i].failure), errors.New("synthetic failure")
		}
		return []byte("SUCCESS"), nil
	}
	w := httptest.NewRecorder()
	a.handlePairDevice(w, httptest.NewRequest(http.MethodPost, "/api/pair/"+candidate.UDID, strings.NewReader(`{"discovery_token":"`+snapshot.USBDiscovery.Token+`"}`)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("real candidate DTO did not lead to admission: %d %s", w.Code, w.Body)
	}
	var check uint64
	for i, step := range steps {
		select {
		case command := <-started:
			if command != step.command {
				t.Fatalf("command %d = %s, want %s", i, command, step.command)
			}
		case <-time.After(12 * time.Second):
			t.Fatalf("automatic continuation stopped before command %d", i)
		}
		if i == 0 || i == 2 {
			code := "device_locked"
			if i == 2 {
				code = "trust_required"
			}
			pairingMediaWait(t, func() bool {
				state := operationStateForTest(a, candidate.UDID)
				return state.PairingState == pairingStateWaitingForTrust && state.PairingErrorCode == code && !pairingMediaHeld(a, candidate.UDID)
			})
			state := operationStateForTest(a, candidate.UDID)
			if i == 0 {
				check = state.pairingCheck
			} else if state.pairingCheck != check {
				t.Fatal("trust retry replaced registration consent/publisher")
			}
			assertUnregistered(t, a)
		}
	}
	assertUnregistered(t, a) // pair success is not enrollment; final validate is still running.
	if !pairingMediaHeld(a, candidate.UDID) {
		t.Fatal("final validation lost its pairing lease")
	}
	once.Do(func() { close(finish) })
	pairingMediaWait(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.isDeviceRegisteredUnsafe(candidate.UDID) && a.connectionTasks == 0 && !a.pairingInProgress[candidate.UDID]
	})
	state := operationStateForTest(a, candidate.UDID)
	stored, err := a.configStore.Load()
	if err != nil || stored[candidate.UDID].RegistrationState != registrationRegistered || stored[candidate.UDID].AutoBackupEnabled || state.PairingState != pairingStatePaired || state.pairingCheck != check || calls.Load() != int32(len(steps)) {
		t.Fatalf("unlock/trust/validate registration failed: calls=%d state=%+v storage=%v", calls.Load(), state, err)
	}
}

func TestDeviceRegistrationLockedWaitInvalidation(t *testing.T) {
	for _, change := range []string{"expiry", "token", "stop", "remove", "disconnect", "reattach", "epoch", "new_attempt"} {
		t.Run(change, func(t *testing.T) {
			a, token := registrationTestApp(t)
			d, release, err := a.beginDeviceRegistration(registrationTestUDID, token)
			if err != nil {
				t.Fatal(err)
			}
			calls := pairingUnlockRunner(t, a, d, []pairingUnlockStep{{"validate", "passcode is set"}})
			epoch, publish := a.connectionEpoch(d), a.pairingStatePublisher(d)
			state := a.attemptPairingAcquiredInTask(d, publish, true)
			release()
			if state != pairingStateWaitingForTrust {
				t.Fatalf("locked candidate did not wait: %s", state)
			}
			switch change {
			case "expiry", "token":
				status := a.usbDiscoverySnapshot()
				if change == "expiry" {
					status.ExpiresAt = time.Now().Add(-time.Second).Unix()
				} else {
					status.Token = strings.Repeat("b", 32)
				}
				putDiscoveryStatus(t, a, status)
			case "stop":
				if _, err := a.requestUSBDiscovery("stop", token, token); err != nil {
					t.Fatal(err)
				}
			case "remove":
				if _, err := a.removeDevice(registrationTestUDID); err != nil {
					t.Fatal(err)
				}
			case "disconnect", "reattach":
				a.applyPresenceSnapshot(nil, time.Now())
				if change == "reattach" {
					registrationScan(a)
				}
			case "epoch":
				a.mu.Lock()
				a.invalidateConnectionProcessUnsafe(connectionUSB)
				a.mu.Unlock()
			case "new_attempt":
				_, end, err := a.beginDeviceRegistration(registrationTestUDID, token)
				if err != nil {
					t.Fatal(err)
				}
				end()
			}
			before := operationStateForTest(a, d.UDID)
			a.retryPairAfterTrustInTask(d, epoch, publish, 0, 6)
			after := operationStateForTest(a, d.UDID)
			if *calls != 1 || pairingMediaHeld(a, d.UDID) || before.PairingState != after.PairingState || before.PairingErrorCode != after.PairingErrorCode {
				t.Fatalf("invalid consent continued or overwrote state: calls=%d state=%+v", *calls, after)
			}
			assertUnregistered(t, a)
		})
	}
}

func TestDeviceRegistrationCandidateDTOAvailability(t *testing.T) {
	for _, change := range []string{"active", "failed", "checking", "waiting", "startup", "recovery", "closed", "usb_down", "mux_down", "pairing", "media", "backup", "check", "network_registration", "command", "offline", "unknown", "non_usb", "removing", "expired"} {
		t.Run(change, func(t *testing.T) {
			a, _ := registrationTestApp(t)
			d := a.discoveryDevices[registrationTestUDID]
			switch change {
			case "failed":
				a.deviceOperationStates[d.UDID] = deviceOperationState{PairingState: pairingStateFailed}
			case "checking":
				a.deviceOperationStates[d.UDID] = deviceOperationState{PairingState: pairingStateChecking}
			case "waiting":
				a.deviceOperationStates[d.UDID] = deviceOperationState{PairingState: pairingStateWaitingForTrust}
			case "startup":
				a.startupState = "degraded"
			case "recovery":
				a.connectionRecoveryActive = true
			case "closed":
				a.connectionClosed = true
			case "usb_down":
				a.connectionServices[connectionUSB].processUnavailable = true
			case "mux_down":
				a.connectionServices[connectionWiFi].processUnavailable = true
			case "pairing":
				a.pairingInProgress = map[string]bool{d.UDID: true}
				defer delete(a.pairingInProgress, d.UDID)
			case "media":
				a.liveMediaReaders = map[string]int{d.UDID: 1}
			case "backup":
				a.backupInProgress[d.UDID] = true
			case "check":
				a.checkInProgress[d.UDID] = true
			case "network_registration":
				a.networkRegistrations = map[string]bool{d.UDID: true}
			case "command":
				a.activeDeviceCommands[d.UDID] = &activeDeviceCommand{}
			case "offline":
				d.IsOnline = false
			case "unknown":
				d.PresenceUnknown = true
			case "non_usb":
				d.Connection = connectTypeNetwork
			case "removing":
				a.deviceRemovalPending[d.UDID] = true
			case "expired":
				status := a.usbDiscoverySnapshot()
				status.ExpiresAt = time.Now().Add(-time.Second).Unix()
				putDiscoveryStatus(t, a, status)
			}
			snapshot := a.buildStatusSnapshot()
			hidden := change == "offline" || change == "unknown" || change == "non_usb" || change == "removing" || change == "expired"
			if hidden {
				if len(snapshot.DiscoveryDevices) != 0 {
					t.Fatal("invalid candidate exposed")
				}
			} else {
				// checking/waiting are disabled by existing UI state rules, not a new permission.
				available := change == "active" || change == "failed" || change == "checking" || change == "waiting"
				if len(snapshot.DiscoveryDevices) != 1 || snapshot.DiscoveryDevices[0].OperationsAvailable != available || snapshot.DiscoveryDevices[0].LiveMediaAvailable {
					t.Fatalf("candidate availability ignored existing admission/busy rules: %+v", snapshot.DiscoveryDevices)
				}
			}
			if len(snapshot.Devices) != 0 || len(a.configs) != 0 {
				t.Fatal("candidate DTO granted formal registration")
			}
		})
	}
}

func TestDeviceRegistrationBackgroundNeverPairsCandidates(t *testing.T) {
	a, _ := registrationTestApp(t)
	var pairCalls atomic.Int32
	a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == cmdIdeviceID {
			return []byte(registrationTestUDID + " (USB)\n"), nil
		}
		if bin == cmdIdevicePair {
			pairCalls.Add(1)
		}
		t.Errorf("background touched anonymous phone: %s %v", bin, args)
		return nil, errors.New("unexpected device command")
	}
	_ = a.RefreshDevices()
	a.refreshDetails()
	if pairCalls.Load() != 0 || len(a.configs) != 0 {
		t.Fatal("background registered candidate")
	}
}
