//go:build linux

package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

const transferBootstrapUDID = "SYNTHETIC-DEVICE"

// All writable paths are retained under the existing journal fixture root. No
// TempDir cleanup, environment mutation, chmod, real credentials or devices.
func newTransferBootstrapFixture(t *testing.T) *transferJournalFixture {
	t.Helper()
	f := newTransferJournalFixture(t, false)
	before := backupConfig{
		UDID: transferBootstrapUDID, Name: "before", ConnectionMode: "usb",
		StartTime: "00:00", EndTime: "23:59", BackupInterval: 24,
		MinBatteryLevel: 20, BackupDirectory: f.target,
		History: backupstore.Policy{Count: 2},
	}
	after := before
	after.Name, after.RegistrationState = "after", registrationRegistered
	marshal := func(v any, indent bool) []byte {
		t.Helper()
		var data []byte
		var err error
		if indent {
			data, err = json.MarshalIndent(v, "", "  ")
		} else {
			data, err = json.Marshal(v)
		}
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	generation := backupGenerations{Schema: 1, UDID: transferBootstrapUDID, Generations: map[string]backupstore.Generation{}}
	if err := validateBackupGenerations(generation, transferBootstrapUDID); err != nil {
		t.Fatal(err)
	}
	locations := historyLocations{Schema: 1, Stores: []historyLocation{}}
	for _, image := range []struct {
		files map[string][]byte
		cfg   backupConfig
		after bool
	}{{f.before, before, false}, {f.after, after, true}} {
		envelope := backupConfigEnvelope{SchemaVersion: backupConfigSchemaVersion, Configs: map[string]backupConfig{transferBootstrapUDID: image.cfg}}
		main := filepath.Base(f.config)
		image.files[main] = marshal(envelope, image.after)
		if !image.after {
			cache := image.cfg
			cache.Name = "before-last-good"
			envelope.Configs[transferBootstrapUDID] = cache
		}
		image.files[main+".last-good"] = marshal(envelope, image.after)
		// Different whitespace forces a real rename while both empty generation
		// and registry images remain valid production metadata.
		image.files["backup-generations/v1/"+transferBootstrapUDID+".json"] = marshal(generation, image.after)
		image.files["history-stores.json"] = marshal(locations, image.after)
		store := newBackupConfigStore(f.config, []string{f.target})
		for _, name := range []string{main, main + ".last-good"} {
			if _, _, legacy, err := store.decode(image.files[name]); err != nil || legacy {
				t.Fatalf("invalid synthetic envelope %s: legacy=%t, err=%v", name, legacy, err)
			}
		}
	}
	for name, data := range f.before {
		transferJournalTestWrite(t, filepath.Join(f.root, name), data, 0755)
	}
	// Exercise the actual empty registry decoder without publishing app history.
	storage := newBackupStorage(filepath.Join(f.root, "history-stores.json"), testPlistLimit)
	if err := storage.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := storage.close(); err != nil {
		t.Fatal(err)
	}
	return f
}

func transferBootstrapRuntime(t *testing.T, f *transferJournalFixture) runtimeConfig {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot, cfg.BackupsRoot = f.root, f.target
	cfg.ToolsDir = filepath.Join(f.base, "isolated-tools")
	cfg.RuntimeDir = filepath.Join(f.base, "isolated-runtime")
	cfg.PairingDir = filepath.Join(f.base, "isolated-pairing")
	cfg.OpenSSLConfig = filepath.Join(f.base, "synthetic-openssl.cnf")
	cfg.LiveMediaTool = filepath.Join(cfg.ToolsDir, "unused-live-media")
	cfg.AuthEnabled, cfg.WiFiPowerAssertion = false, false
	cfg.WiFiBackend = wifiBackendNative
	cfg.SecretKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	var err error
	cfg.WebUIDir, err = filepath.Abs("webui")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func transferBootstrapDisk(t *testing.T, f *transferJournalFixture, want map[string][]byte) {
	t.Helper()
	for name, expected := range want {
		got, err := os.ReadFile(filepath.Join(f.root, name))
		if err != nil || !bytes.Equal(got, expected) {
			t.Errorf("metadata %s differs at publication boundary: got %q, want %q, err=%v", name, got, expected, err)
		}
	}
}

// Store callbacks run while store.mu is held, before app.configs is published.
// Observe the real Load implementation; do not replace Load or recovery.
func transferBootstrapObserve(t *testing.T, app *application, f *transferJournalFixture, want map[string][]byte) *[]string {
	t.Helper()
	configs, _, _, err := app.configStore.decode(want[filepath.Base(f.config)])
	if err != nil {
		t.Fatal(err)
	}
	ids, err := usbRegisteredIDs(configs)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := encodeUSBRegisteredIDs(ids)
	if err != nil {
		t.Fatal(err)
	}
	events := []string{}
	observe := func(event string) {
		events = append(events, event)
		transferBootstrapDisk(t, f, want)
		if !reflect.DeepEqual(app.configStore.configs, configs) {
			t.Errorf("%s observed wrong store snapshot: %+v", event, app.configStore.configs)
		}
		app.mu.RLock()
		published := len(app.configs)
		app.mu.RUnlock()
		if published != 0 {
			t.Errorf("app.configs published before %s callback finished", event)
		}
	}
	app.configStore.syncUSBRegistered = func(data []byte) error {
		observe("registered")
		if !bytes.Equal(data, registered) {
			t.Errorf("registration saw %q, want %q", data, registered)
		}
		return nil
	}
	app.configStore.syncPortable = func(cfg backupConfig) error {
		observe("portable")
		if !reflect.DeepEqual(cfg, configs[cfg.UDID]) {
			t.Errorf("portable saw wrong configuration: %+v", cfg)
		}
		return nil
	}
	return &events
}

func transferBootstrapPublished(t *testing.T, app *application, f *transferJournalFixture, want map[string][]byte, events *[]string) {
	t.Helper()
	if !reflect.DeepEqual(*events, []string{"registered", "portable"}) {
		t.Fatalf("Load callback order/count = %v", *events)
	}
	configs, _, _, err := app.configStore.decode(want[filepath.Base(f.config)])
	if err != nil {
		t.Fatal(err)
	}
	app.mu.RLock()
	got := app.backupConfigsSnapshotUnsafe()
	app.mu.RUnlock()
	if !reflect.DeepEqual(got, configs) {
		t.Fatalf("app.configs = %+v, want %+v", got, configs)
	}
	transferBootstrapDisk(t, f, want)
}

func transferBootstrapRetain(t *testing.T, f *transferJournalFixture, name string) {
	t.Helper()
	data, err := json.MarshalIndent(transferJournalTestSnapshot(t, f.base), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.base, name+".snapshot.json")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		t.Fatal(err)
	}
	t.Logf("retained pre-restart evidence: %s", path)
}

func transferBootstrapInterrupt(t *testing.T, f *transferJournalFixture, index int) {
	t.Helper()
	order := transferJournalOrder(f.config, transferBootstrapUDID)
	stop := "rename:" + order[index] + ":after"
	j := f.prepare(t)
	reached := false
	j.step = func(step string) error {
		if step == stop {
			reached = true
			return transferJournalInjected
		}
		return nil
	}
	if err := j.Commit(context.Background()); !reached || !errors.Is(err, transferJournalInjected) || !errors.Is(err, errBackupTransferCommitUncertain) {
		t.Fatalf("interruption %s not reached/classified: reached=%t, err=%v", stop, reached, err)
	}
	for i, name := range order {
		want := f.before[name]
		if i <= index {
			want = f.after[name]
		}
		transferBootstrapDisk(t, f, map[string][]byte{name: want})
	}
	t.Logf("interrupted at actual %s; later metadata remains before", stop)
}

func TestBackupTransferBootstrapNoCommitReadsBefore(t *testing.T) {
	f := newTransferBootstrapFixture(t)
	f.prepare(t)
	transferBootstrapRetain(t, f, "prepared-no-commit")
	before := transferJournalTestSnapshot(t, f.base)
	app := newApplicationWithRuntime(context.Background(), transferBootstrapRuntime(t, f))
	events := transferBootstrapObserve(t, app, f, f.before)
	if err := app.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	transferBootstrapPublished(t, app, f, f.before, events)
	if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatal("no-COMMIT startup changed retained files")
	}
}

func TestBackupTransferBootstrapRollsForwardBeforePublication(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index int
	}{{"after-generation-rename", 0}, {"after-main-rename", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTransferBootstrapFixture(t)
			transferBootstrapInterrupt(t, f, tc.index)
			transferBootstrapRetain(t, f, "interrupted")
			app := newApplicationWithRuntime(context.Background(), transferBootstrapRuntime(t, f))
			events := transferBootstrapObserve(t, app, f, f.after)
			if err := app.loadConfigs(); err != nil {
				t.Fatal(err)
			}
			transferBootstrapPublished(t, app, f, f.after, events)
			if _, err := os.Stat(filepath.Join(transferJournalTestLogDir(t, f), "DONE")); err != nil {
				t.Fatal("recovery did not finish durable journal", err)
			}
			// A second fresh application must also expose only the committed image.
			restart := newApplicationWithRuntime(context.Background(), transferBootstrapRuntime(t, f))
			events = transferBootstrapObserve(t, restart, f, f.after)
			if err := restart.loadConfigs(); err != nil {
				t.Fatal(err)
			}
			transferBootstrapPublished(t, restart, f, f.after, events)
		})
	}
}

func TestBackupTransferBootstrapDoneKeepsLaterConfiguration(t *testing.T) {
	f := newTransferBootstrapFixture(t)
	if err := f.prepare(t).Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	var envelope backupConfigEnvelope
	if err := decodeStrictJSON(f.after[filepath.Base(f.config)], &envelope); err != nil {
		t.Fatal(err)
	}
	later := envelope.Configs[transferBootstrapUDID]
	later.Name, later.BackupInterval = "later-legitimate-edit", 48
	envelope.Configs[transferBootstrapUDID] = later
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	for name, image := range f.after {
		want[name] = image
	}
	// Model an already-completed ordinary save, last-good then main. Direct
	// writes to these existing synthetic files avoid the writer's chmod and do
	// not purport to test the ordinary save's atomicity.
	for _, name := range []string{filepath.Base(f.config) + ".last-good", filepath.Base(f.config)} {
		transferJournalTestWrite(t, filepath.Join(f.root, name), data, 0755)
		want[name] = data
	}
	if err := os.Rename(f.target, f.target+"-retained-after-DONE"); err != nil {
		t.Fatal(err)
	}
	// loadConfigs normally ensures BackupsRoot exists; keep that unrelated
	// mkdir out of the read-only DONE assertion without recreating the target.
	cfg := transferBootstrapRuntime(t, f)
	cfg.BackupsRoot = f.base
	transferBootstrapRetain(t, f, "later-configuration")
	before := transferJournalTestSnapshot(t, f.base)
	app := newApplicationWithRuntime(context.Background(), cfg)
	events := transferBootstrapObserve(t, app, f, want)
	if err := app.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	transferBootstrapPublished(t, app, f, want, events)
	if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatal("DONE replay restored old configuration or touched old target")
	}
}

func transferBootstrapFault(t *testing.T, f *transferJournalFixture, kind string) {
	t.Helper()
	switch kind {
	case "target-content-changed":
		f.decided(t)
		transferJournalTestWrite(t, filepath.Join(f.target, "sub", "payload"), []byte("changed synthetic backup bytes"), 0640)
	case "malformed-COMMIT":
		j := f.decided(t)
		transferJournalTestWrite(t, filepath.Join(f.root, "backup-transfers", "v1", j.id, "COMMIT"), []byte("invalid synthetic COMMIT\n"), 0755)
	case "invalid-directory-with-mixed-images":
		transferBootstrapInterrupt(t, f, 0)
		if err := os.Mkdir(filepath.Join(f.root, "backup-transfers", "v1", "not-a-journal"), 0750); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown synthetic fault %q", kind)
	}
	transferBootstrapRetain(t, f, "blocked-recovery")
}

func TestBackupTransferBootstrapRecoveryFailurePublishesNothing(t *testing.T) {
	for _, kind := range []string{"target-content-changed", "malformed-COMMIT", "invalid-directory-with-mixed-images"} {
		t.Run(kind, func(t *testing.T) {
			f := newTransferBootstrapFixture(t)
			transferBootstrapFault(t, f, kind)
			before := transferJournalTestSnapshot(t, f.base)
			app := newApplicationWithRuntime(context.Background(), transferBootstrapRuntime(t, f))
			calls := 0
			app.configStore.syncUSBRegistered = func([]byte) error { calls++; return nil }
			app.configStore.syncPortable = func(backupConfig) error { calls++; return nil }
			err := app.loadConfigs()
			if !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("recovery failure is not uncertain: %v", err)
			}
			if calls != 0 || len(app.configs) != 0 || len(app.configStore.configs) != 0 {
				t.Fatalf("failed recovery reached Load/publication: callbacks=%d app=%v store=%v", calls, app.configs, app.configStore.configs)
			}
			if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("failed recovery modified fault evidence")
			}
			t.Logf("blocked with preserved uncertain cause: %v", err)
		})
	}
}

func TestBackupTransferBootstrapSharedAncestorSymlink(t *testing.T) {
	f := newTransferBootstrapFixture(t)
	transferBootstrapInterrupt(t, f, 2)
	// Shared-directory aliases may be ancestors; EnsurePrivateDirectory still
	// intentionally rejects a symlink at the final ConfigsRoot component.
	alias := filepath.Join(f.base, "shared-alias")
	if err := os.Symlink(f.base, alias); err != nil {
		t.Fatal(err)
	}
	cfg := transferBootstrapRuntime(t, f)
	cfg.ConfigsRoot = filepath.Join(alias, "configs")
	cfg.ShareConfigFile = filepath.Join(f.base, "synthetic-shares.conf")
	transferJournalTestWrite(t, cfg.ShareConfigFile, []byte("[synthetic]\npath = "+f.base+"\n"), 0600)
	transferBootstrapRetain(t, f, "shared-alias-interrupted")
	app := newApplicationWithRuntime(context.Background(), cfg)
	events := transferBootstrapObserve(t, app, f, f.after)
	if err := app.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	transferBootstrapPublished(t, app, f, f.after, events)
	if got, err := os.Readlink(alias); err != nil || got != f.base {
		t.Fatalf("shared alias changed: %q, %v", got, err)
	}
}

func TestBackupTransferBootstrapPendingCommitIgnoresLateCancellation(t *testing.T) {
	f := newTransferBootstrapFixture(t)
	f.decided(t)
	transferBootstrapRetain(t, f, "pending-before-cancellation")
	ctx := &transferJournalCancelAfterInspection{Context: context.Background()}
	app := newApplicationWithRuntime(ctx, transferBootstrapRuntime(t, f))
	events := transferBootstrapObserve(t, app, f, f.after)
	if err := app.loadConfigs(); err != nil {
		t.Fatal("late cancellation abandoned durable COMMIT", err)
	}
	transferBootstrapPublished(t, app, f, f.after, events)
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("synthetic context did not reach the late cancellation boundary")
	}
}

func transferBootstrapRunSetup(t *testing.T, f *transferJournalFixture) *application {
	t.Helper()
	globals := map[*string]string{}
	for _, p := range []*string{&dirConfigs, &dirBackups, &dirBackupBase, &configFile, &notificationConfigFile, &cmdIdeviceID, &cmdIdevicePair, &cmdIdeviceInfo, &cmdIdevicebackup2, &cmdIdeviceAssertion, &cmdUSBMuxd, &cmdNetmuxd, &cmdAddDevice, &cmdPlistutil, &cmdSQLite3, &opensslConfPath} {
		globals[p] = *p
	}
	level := currentLogLevel
	t.Cleanup(func() {
		for p, value := range globals {
			*p = value
		}
		currentLogLevel = level
	})
	cfg := transferBootstrapRuntime(t, f)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ListenAddr, cfg.Port = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	// Preseed a non-secret synthetic CSRF value, avoiding first-run chmod.
	csrf, err := json.Marshal(csrfSecretFile{SchemaVersion: 1, Secret: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x43}, 32))})
	if err != nil {
		t.Fatal(err)
	}
	transferJournalTestWrite(t, newAppPaths(cfg).CSRFSecretFile, csrf, 0600)
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.reachProbe = func(string) (bool, string) { return false, "synthetic test: no device network" }
	app.networkIPLookup = func(context.Context) (map[string]string, error) { return map[string]string{}, nil }
	return app
}

func transferBootstrapHTTPClient() (*http.Client, *http.Transport) {
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 50 * time.Millisecond}).DialContext, ResponseHeaderTimeout: 100 * time.Millisecond}
	return &http.Client{Transport: transport, Timeout: 200 * time.Millisecond}, transport
}

func TestBackupTransferBootstrapRunFailsBeforeServices(t *testing.T) {
	for _, kind := range []string{"target-content-changed", "malformed-COMMIT", "invalid-directory-with-mixed-images"} {
		t.Run(kind, func(t *testing.T) {
			f := newTransferBootstrapFixture(t)
			transferBootstrapFault(t, f, kind)
			app := transferBootstrapRunSetup(t, f)
			var muxCalls, commandCalls, callbackCalls atomic.Int32
			app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess {
				muxCalls.Add(1)
				return &fakeMuxProc{ctx: ctx}
			}
			app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
				commandCalls.Add(1)
				return nil, errors.New("synthetic test forbids device command execution")
			}
			app.configStore.syncUSBRegistered = func([]byte) error { callbackCalls.Add(1); return nil }
			app.configStore.syncPortable = func(backupConfig) error { callbackCalls.Add(1); return nil }
			before := transferJournalTestSnapshot(t, f.base)
			client, transport := transferBootstrapHTTPClient()
			defer transport.CloseIdleConnections()
			probeCtx, stopProbe := context.WithCancel(context.Background())
			defer stopProbe()
			var served atomic.Int32
			probeDone := make(chan struct{})
			go func() {
				defer close(probeDone)
				for probeCtx.Err() == nil {
					request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, "http://"+app.runtimeConfig.ServerAddress()+"/api/status", nil)
					if err != nil {
						return
					}
					response, err := client.Do(request)
					if err == nil {
						served.Add(1)
						response.Body.Close()
					}
					time.Sleep(time.Millisecond)
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := app.run(ctx)
			cancel()
			stopProbe()
			<-probeDone
			if !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("run must return uncertain, not start services: %v", err)
			}
			if muxCalls.Load() != 0 || commandCalls.Load() != 0 || callbackCalls.Load() != 0 || served.Load() != 0 {
				t.Fatalf("startup escaped recovery gate: mux=%d commands=%d callbacks=%d HTTP=%d", muxCalls.Load(), commandCalls.Load(), callbackCalls.Load(), served.Load())
			}
			if len(app.configs) != 0 || len(app.configStore.configs) != 0 || app.backupStorage != nil || app.backupGenerations != nil || app.backupJobRecords != nil || app.historyHTTP != nil || app.backupIndex != nil || app.restoreRecordsLoaded || app.startupState != "initializing" {
				t.Fatal("failed recovery initialized configs, history, jobs or ready state")
			}
			for _, path := range []string{app.paths.BackupJobsDir, filepath.Join(f.target, ".iosbackup-history")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("history/jobs path opened: %s: %v", path, err)
				}
			}
			listener, err := net.Listen("tcp", app.runtimeConfig.ServerAddress())
			if err != nil {
				t.Fatal("run leaked its listener", err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("failed run changed retained metadata, target, permissions or inode evidence")
			}
			t.Log("run gate: zero mux/command/config callbacks/HTTP responses; listener released; history/jobs unopened")
		})
	}
}

func TestBackupTransferBootstrapOrdinaryHistoryStillFollowsHTTP(t *testing.T) {
	f := newTransferBootstrapFixture(t)
	app := transferBootstrapRunSetup(t, f)
	app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	app.configStore.syncUSBRegistered = func([]byte) error { return nil }
	app.configStore.syncPortable = func(backupConfig) error { return nil }
	registry := app.generationRegistry()
	registry.mu.Lock()
	locked := true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.run(ctx) }()
	defer func() {
		if locked {
			registry.mu.Unlock()
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ordinary startup shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("ordinary startup did not stop")
		}
	}()
	client, transport := transferBootstrapHTTPClient()
	defer transport.CloseIdleConnections()
	await := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			response, err := client.Get("http://" + app.runtimeConfig.ServerAddress() + "/api/status")
			if err == nil {
				var status struct {
					StartupState string `json:"startup_state"`
				}
				err = json.NewDecoder(response.Body).Decode(&status)
				response.Body.Close()
				if err == nil && response.StatusCode == http.StatusOK && status.StartupState == want {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("HTTP did not expose startup_state=%s", want)
	}
	await("initializing")
	app.mu.RLock()
	historyOpened, jobsOpened := app.backupStorage != nil, app.backupJobRecords != nil
	app.mu.RUnlock()
	if historyOpened || !jobsOpened {
		t.Fatalf("ordinary startup order changed: history=%t jobs=%t", historyOpened, jobsOpened)
	}
	response, err := client.Get("http://" + app.runtimeConfig.ServerAddress() + "/")
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if response.StatusCode != http.StatusOK || readErr != nil || closeErr != nil {
		t.Fatal(fmt.Errorf("homepage unavailable while history blocked: status=%d: %w", response.StatusCode, errors.Join(readErr, closeErr)))
	}
	registry.mu.Unlock()
	locked = false
	await("ready")
	transferBootstrapDisk(t, f, f.before)
	t.Log("HTTP status and homepage available while ordinary history is blocked; ready after releasing history")
}
