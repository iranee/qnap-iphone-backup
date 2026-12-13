package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func usbRegisteredTestStore(t *testing.T) (*backupConfigStore, string, backupConfig) {
	t.Helper()
	root := t.TempDir()
	s := newBackupConfigStore(filepath.Join(root, "configs.json"), []string{root})
	run := filepath.Join(root, "run")
	s.syncUSBRegistered = usbRegisteredWriter(run)
	cfg := validBackupConfig(root)
	cfg.UDID, cfg.RegistrationState = "OFFLINE-A", registrationRegistered
	return s, filepath.Join(run, usbRegisteredFileName), cfg
}

func assertUSBRegisteredFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("list %q: got %q, error %v; want %q", path, data, err, want)
	}
}

func readUSBRegisteredConfig(t *testing.T, path string) map[string]backupConfig {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var envelope backupConfigEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Configs
}

func TestUSBRegisteredNormalizationAndBounds(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"A", "a"}, {"-", "-"}, {"AbC-123", "abc-123"},
		{"00008110000123456789ABCD", "00008110-000123456789abcd"},
		{"00008110-000123456789ABCD", "00008110-000123456789abcd"},
		{strings.Repeat("Z", 128), strings.Repeat("z", 128)},
		{"ABCD-EFGHIJKLMNOPQRSTUVW", "abcd-efghijklmnopqrstuvw"},
	} {
		got, err := normalizeUSBRegisteredUDID(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("normalize %q: %q, %v", tc.input, got, err)
		}
	}
	for _, invalid := range []string{"", strings.Repeat("A", 129), "A\n", "A\r", "A B", "A/B", "A_B", "A.B", "A\x00B", "设备", "Ａ", "a\t"} {
		if _, err := normalizeUSBRegisteredUDID(invalid); err == nil {
			t.Fatalf("accepted invalid UDID %q", invalid)
		}
	}

	configs := make(map[string]backupConfig)
	for i := 0; i < usbRegisteredMaxItems; i++ {
		id := fmt.Sprintf("%03d%s", i, strings.Repeat("x", 125))
		configs[id] = backupConfig{UDID: id, RegistrationState: registrationRegistered}
	}
	ids, err := usbRegisteredIDs(configs)
	if err != nil {
		t.Fatal(err)
	}
	data, err := encodeUSBRegisteredIDs(ids)
	if err != nil || len(data) != usbRegisteredMaxBytes || bytes.Count(data, []byte("\n")) != 256 {
		t.Fatalf("exact boundary: %d bytes, %v", len(data), err)
	}
	configs["extra"] = backupConfig{UDID: "extra", RegistrationState: registrationRegistered}
	if _, err := usbRegisteredIDs(configs); err == nil {
		t.Fatal("accepted 257 distinct devices")
	}
	if _, err := encodeUSBRegisteredIDs(map[string]bool{strings.Repeat("x", usbRegisteredMaxBytes): true}); err == nil {
		t.Fatal("accepted oversized output")
	}
}

func TestUSBRegisteredSelectSortDeduplicateOffline(t *testing.T) {
	s, path, cfg := usbRegisteredTestStore(t)
	now := time.Now()
	configs := make(map[string]backupConfig)
	for _, id := range []string{"ZZ", "zz", "00008110000123456789ABCD", "00008110-000123456789abcd", "AA", "removed", "revoked", "unknown"} {
		c := cfg
		c.UDID = id
		switch id {
		case "removed":
			c.RemovedAt = &now
		case "revoked":
			c.RegistrationState = registrationRevoked
		case "unknown":
			c.RegistrationState = ""
		}
		configs[id] = c
	}
	if err := s.Replace(configs); err != nil {
		t.Fatal(err)
	}
	want := "00008110-000123456789abcd\naa\nzz\n"
	assertUSBRegisteredFile(t, path, want)
	for i := 0; i < 3; i++ {
		if err := s.Replace(configs); err != nil {
			t.Fatal(err)
		}
		assertUSBRegisteredFile(t, path, want)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("list must use requested 0755 mode: %v, %v", info, err)
	}
}

func TestUSBRegisteredCommitOrderAndLastEmpty(t *testing.T) {
	s, path, cfg := usbRegisteredTestStore(t)
	var events []string
	writeList := s.syncUSBRegistered
	s.syncUSBRegistered = func(data []byte) error {
		events = append(events, "list:"+string(data))
		if strings.Contains(string(data), "offline-b") {
			if readUSBRegisteredConfig(t, s.path)["OFFLINE-B"].RegistrationState != registrationRegistered {
				t.Fatal("new admission published before authoritative config commit")
			}
		}
		return writeList(data)
	}
	s.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
		events = append(events, filepath.Base(path))
		return writeFileAtomic(path, data, mode)
	}
	if err := s.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"configs.json.last-good", "configs.json", "list:offline-a\n"}) {
		t.Fatalf("addition order: %q", events)
	}
	b := cfg
	b.UDID = "OFFLINE-B"
	events = nil
	if err := s.Replace(map[string]backupConfig{b.UDID: b}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"list:", "configs.json.last-good", "configs.json", "list:offline-b\n"}) {
		t.Fatalf("mixed revoke/add order: %q", events)
	}
	events = nil
	if err := s.Delete(b.UDID); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"list:", "configs.json.last-good", "configs.json", "list:"}) {
		t.Fatalf("last removal order: %q", events)
	}
	assertUSBRegisteredFile(t, path, "")
	if err := s.Delete(b.UDID); err != nil {
		t.Fatal(err)
	}
	assertUSBRegisteredFile(t, path, "")
}

func TestUSBRegisteredRevocationWriteFailureBlocksConfig(t *testing.T) {
	for _, operation := range []string{"revoke", "removed", "delete", "replace"} {
		t.Run(operation, func(t *testing.T) {
			s, path, cfg := usbRegisteredTestStore(t)
			if err := s.Put(cfg); err != nil {
				t.Fatal(err)
			}
			mainBefore, _ := os.ReadFile(s.path)
			goodBefore, _ := os.ReadFile(s.lastGoodPath)
			failure := errors.New("injected list replacement failure")
			s.syncUSBRegistered = func([]byte) error { return failure }
			writes := 0
			s.writeAtomic = func(string, []byte, os.FileMode) error { writes++; return nil }
			var err error
			switch operation {
			case "revoke":
				cfg.RegistrationState = registrationRevoked
				err = s.Put(cfg)
			case "removed":
				now := time.Now()
				cfg.RemovedAt = &now
				err = s.Put(cfg)
			case "delete":
				err = s.Delete(cfg.UDID)
			case "replace":
				err = s.Replace(map[string]backupConfig{})
			}
			if !errors.Is(err, failure) || writes != 0 || s.configs[cfg.UDID].RegistrationState != registrationRegistered || s.configs[cfg.UDID].RemovedAt != nil {
				t.Fatalf("failed revocation changed config: %v, writes=%d", err, writes)
			}
			mainAfter, _ := os.ReadFile(s.path)
			goodAfter, _ := os.ReadFile(s.lastGoodPath)
			if !bytes.Equal(mainBefore, mainAfter) || !bytes.Equal(goodBefore, goodAfter) || !errors.Is(s.usbRegisteredSyncError(), failure) {
				t.Fatal("files changed or missing reconnect failure")
			}
			assertUSBRegisteredFile(t, path, "offline-a\n")
		})
	}
}

func TestUSBRegisteredPartialConfigFailureStaysConservative(t *testing.T) {
	for _, target := range []string{"last-good", "main"} {
		t.Run(target, func(t *testing.T) {
			s, path, a := usbRegisteredTestStore(t)
			b, c := a, a
			b.UDID, c.UDID = "B", "C"
			if err := s.Replace(map[string]backupConfig{a.UDID: a, b.UDID: b}); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected config commit failure")
			s.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
				if target == "main" && path == s.path || target == "last-good" && path == s.lastGoodPath {
					return failure
				}
				return writeFileAtomic(path, data, mode)
			}
			next := map[string]backupConfig{b.UDID: b, c.UDID: c}
			if err := s.Replace(next); !errors.Is(err, failure) {
				t.Fatalf("missing commit error: %v", err)
			}
			assertUSBRegisteredFile(t, path, "b\n")
			if _, ok := s.configs[a.UDID]; !ok {
				t.Fatal("failed config commit published removal")
			}
			if _, ok := s.configs[c.UDID]; ok {
				t.Fatal("failed config commit published new device")
			}
			// A damaged main must not promote the ahead-of-main last-good cache.
			if err := os.WriteFile(s.path, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
			reloaded := newBackupConfigStore(s.path, s.allowedRoots)
			reloaded.syncUSBRegistered = s.syncUSBRegistered
			if _, err := reloaded.Load(); err == nil {
				t.Fatal("ambiguous native last-good fallback authorized")
			}
			assertUSBRegisteredFile(t, path, "b\n")
			s.writeAtomic = nil
			if err := s.Replace(next); err != nil {
				t.Fatal(err)
			}
			assertUSBRegisteredFile(t, path, "b\nc\n")
		})
	}
}

func TestUSBRegisteredPostCommitFailureIsNotRegistrationFailure(t *testing.T) {
	for _, operation := range []string{"put", "replace", "registration"} {
		t.Run(operation, func(t *testing.T) {
			s, path, cfg := usbRegisteredTestStore(t)
			if err := s.refreshUSBRegistered(); err != nil {
				t.Fatal(err)
			}
			write := s.syncUSBRegistered
			failure := errors.New("injected post-commit export failure")
			var reported error
			s.reportUSBRegisteredError = func(err error) { reported = err }
			s.syncUSBRegistered = func([]byte) error { return failure }
			var err error
			switch operation {
			case "put":
				err = s.Put(cfg)
			case "replace":
				err = s.Replace(map[string]backupConfig{cfg.UDID: cfg})
			case "registration":
				err = s.putRegistration(cfg, func() bool { return true })
			}
			if err != nil || !errors.Is(s.usbRegisteredSyncError(), failure) || !errors.Is(reported, failure) {
				t.Fatalf("committed registration misreported: %v; sync=%v; log=%v", err, s.usbRegisteredSyncError(), reported)
			}
			if readUSBRegisteredConfig(t, s.path)[cfg.UDID].RegistrationState != registrationRegistered {
				t.Fatal("registration did not commit")
			}
			assertUSBRegisteredFile(t, path, "")
			s.syncUSBRegistered = write
			if err := s.Put(cfg); err != nil || s.usbRegisteredSyncError() != nil {
				t.Fatalf("later config update did not retry: %v", err)
			}
			assertUSBRegisteredFile(t, path, "offline-a\n")
		})
	}
}

func TestUSBRegisteredRegistrationConsentAndStageFailure(t *testing.T) {
	for _, failStage := range []bool{false, true} {
		t.Run(fmt.Sprint(failStage), func(t *testing.T) {
			s, path, cfg := usbRegisteredTestStore(t)
			if err := s.refreshUSBRegistered(); err != nil {
				t.Fatal(err)
			}
			if failStage {
				s.writeAtomic = func(string, []byte, os.FileMode) error { return errors.New("injected stage failure") }
			}
			if err := s.putRegistration(cfg, func() bool {
				assertUSBRegisteredFile(t, path, "")
				return false
			}); err == nil {
				t.Fatal("uncommitted registration accepted")
			}
			assertUSBRegisteredFile(t, path, "")
			if len(s.configs) != 0 {
				t.Fatal("uncommitted config published")
			}
			for _, path := range []string{s.path, s.lastGoodPath} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("uncommitted registration reached %s: %v", path, err)
				}
			}
		})
	}
}

func TestUSBRegisteredLimitRejectsBeforeCommit(t *testing.T) {
	s, path, cfg := usbRegisteredTestStore(t)
	configs := make(map[string]backupConfig)
	for i := 0; i < 256; i++ {
		c := cfg
		c.UDID = fmt.Sprintf("device-%03d", i)
		configs[c.UDID] = c
	}
	if err := s.Replace(configs); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, put := range []func() error{
		func() error { return s.Put(cfg) },
		func() error { return s.putRegistration(cfg, func() bool { return true }) },
	} {
		if err := put(); err == nil {
			t.Fatal("257th registration accepted")
		}
		if len(readUSBRegisteredConfig(t, s.path)) != 256 {
			t.Fatal("over-limit configuration committed")
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Fatal("over-limit export modified old list")
		}
	}
}

func TestUSBRegisteredStartRebuildAndFailure(t *testing.T) {
	t.Setenv("IPHONEBACKUP_USBMUXD_EXTERNAL", "0")
	a := nativeTestApp(t)
	a.configStore.syncPortable = nil
	cfg := validBackupConfig(a.paths.BackupsRoot)
	cfg.RegistrationState = registrationRegistered
	if err := a.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.paths.RuntimeDir, usbRegisteredFileName)
	started := make(chan string, 4)
	a.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess {
		data, err := os.ReadFile(path)
		if err != nil {
			started <- "read-error"
		} else {
			started <- string(data)
		}
		return &fakeMuxProc{ctx: ctx}
	}
	t.Cleanup(a.StopUSBMuxD)
	// Application memory intentionally lacks the committed offline device.
	if len(a.configs) != 0 || len(a.devices) != 0 {
		t.Fatal("fixture must contain no online/app-published devices")
	}
	for _, stale := range []string{"stale\n", "invalid!\n"} {
		if err := os.WriteFile(path, []byte(stale), 0755); err != nil {
			t.Fatal(err)
		}
		if err := a.StartUSBMuxD(); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-started:
			if got != "test-device-id\n" {
				t.Fatalf("daemon started with stale snapshot: %q", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("fake daemon did not start")
		}
		if err := os.WriteFile(path, []byte("stale-again\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := a.StartUSBMuxD(); err != nil {
			t.Fatal(err)
		}
		assertUSBRegisteredFile(t, path, "test-device-id\n")
		select {
		case <-started:
			t.Fatal("idempotent start spawned another daemon")
		default:
		}
		a.StopUSBMuxD()
	}
	writer := a.configStore.syncUSBRegistered
	failure := errors.New("injected startup sync failure")
	a.configStore.syncUSBRegistered = func([]byte) error { return failure }
	if err := a.StartUSBMuxD(); !errors.Is(err, failure) || a.usbMuxState != muxStopped || a.usbmuxdCancel != nil {
		t.Fatalf("USB started despite sync failure: %v, state=%v", err, a.usbMuxState)
	}
	select {
	case <-started:
		t.Fatal("daemon factory called on synchronization failure")
	default:
	}
	a.configStore.syncUSBRegistered = writer
	if err := a.StartUSBMuxD(); err != nil || a.configStore.usbRegisteredSyncError() != nil {
		t.Fatalf("start retry failed: %v", err)
	}
}

func TestUSBRegisteredNativeCallbackDoesNotLockApplication(t *testing.T) {
	a := nativeTestApp(t)
	// Keep the portable callback present without touching any unrelated path.
	portableCalls := 0
	a.configStore.syncPortable = func(backupConfig) error { portableCalls++; return nil }
	cfg := validBackupConfig(a.paths.BackupsRoot)
	cfg.RegistrationState = registrationRegistered
	// Force a write failure, also exercising the real error-log callback under mu.
	path := filepath.Join(a.paths.RuntimeDir, usbRegisteredFileName)
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		done <- a.configStore.putRegistration(cfg, func() bool { return true })
	}()
	select {
	case err := <-done:
		if err != nil || portableCalls != 1 || a.configStore.usbRegisteredSyncError() == nil {
			t.Fatalf("commit/callback result: %v, portable calls=%d", err, portableCalls)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native registration callback deadlocked on application lock")
	}
}

func TestUSBRegisteredNonNativeNoWriter(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiBackend = wifiBackendUSBMuxd2
	cfg.ConfigsRoot, cfg.BackupsRoot, cfg.RuntimeDir = t.TempDir(), t.TempDir(), t.TempDir()
	a := newApplicationWithRuntime(context.Background(), cfg)
	a.configStore.syncPortable = nil
	if a.configStore.syncUSBRegistered != nil {
		t.Fatal("non-native config acquired native list writer")
	}
	c := validBackupConfig(cfg.BackupsRoot)
	c.RegistrationState = registrationRegistered
	if err := a.configStore.Put(c); err != nil {
		t.Fatal(err)
	}
	a.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
	if err := a.StartUSBMuxD(); err != nil {
		t.Fatal(err)
	}
	a.StopUSBMuxD()
	if _, err := os.Stat(filepath.Join(cfg.RuntimeDir, usbRegisteredFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("non-native mock wrote native list: %v", err)
	}
}

func TestUSBRegisteredLegacyMigration(t *testing.T) {
	a := nativeTestApp(t)
	a.configStore.syncPortable = nil
	cfg := validBackupConfig(a.paths.BackupsRoot)
	cfg.LastBackup = time.Now().Add(-time.Hour)
	unknown, removed, revoked := cfg, cfg, cfg
	unknown.UDID, unknown.LastBackup = "unknown", time.Time{}
	removed.UDID, removed.RemovedAt = "removed", &cfg.LastBackup
	revoked.UDID, revoked.RegistrationState = "revoked", registrationRevoked
	configs := map[string]backupConfig{cfg.UDID: cfg, unknown.UDID: unknown, removed.UDID: removed, revoked.UDID: revoked}
	data, err := json.Marshal(configs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.configStore.path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.paths.RuntimeDir, usbRegisteredFileName)
	assertUSBRegisteredFile(t, path, "test-device-id\n")
	if readUSBRegisteredConfig(t, a.configStore.path)[cfg.UDID].RegistrationState != registrationRegistered {
		t.Fatal("migration admission preceded registration persistence")
	}
	// A fresh process can rebuild a missing runtime list using only configs.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reloaded := newBackupConfigStore(a.configStore.path, []string{a.paths.BackupsRoot})
	reloaded.syncUSBRegistered = usbRegisteredWriter(a.paths.RuntimeDir)
	if _, err := reloaded.Load(); err != nil {
		t.Fatal(err)
	}
	assertUSBRegisteredFile(t, path, "test-device-id\n")
}

func TestUSBRegisteredMissingConfigClearsStaleList(t *testing.T) {
	s, path, _ := usbRegisteredTestStore(t)
	if err := s.syncUSBRegistered([]byte("stale\n")); err != nil {
		t.Fatal(err)
	}
	if configs, err := s.Load(); err != nil || len(configs) != 0 {
		t.Fatalf("missing config: %v, %v", configs, err)
	}
	assertUSBRegisteredFile(t, path, "")
}

func TestUSBRegisteredWatchdogBlocksAndRetries(t *testing.T) {
	a := nativeTestApp(t)
	a.configStore.syncPortable = nil
	a.watchdogBaseDelay = 10 * time.Millisecond
	cfg := validBackupConfig(a.paths.BackupsRoot)
	cfg.RegistrationState = registrationRegistered
	if err := a.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fail atomic.Bool
	blocked := make(chan struct{}, 1)
	writer := a.configStore.syncUSBRegistered
	a.configStore.syncUSBRegistered = func(data []byte) error {
		if fail.Load() {
			select {
			case blocked <- struct{}{}:
			default:
			}
			return errors.New("injected watchdog sync failure")
		}
		return writer(data)
	}
	started := make(chan string, 3)
	first := true
	a.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess {
		data, err := os.ReadFile(filepath.Join(a.paths.RuntimeDir, usbRegisteredFileName))
		if err != nil {
			started <- "read-error"
		} else {
			started <- string(data)
		}
		if first {
			first = false
			fail.Store(true)
			return &fakeMuxProc{ctx: ctx, exitNow: true}
		}
		return &fakeMuxProc{ctx: ctx}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.superviseMux(ctx, "usbmuxd", a.usbMuxProgram(), nil, nil)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("synthetic watchdog did not stop")
		}
	})
	select {
	case got := <-started:
		if got != "test-device-id\n" {
			t.Fatalf("first launch list: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first synthetic launch missing")
	}
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog bypassed sync barrier")
	}
	select {
	case <-started:
		t.Fatal("watchdog launched despite failed sync")
	default:
	}
	cfg.UDID = "NEW-OFFLINE"
	if err := a.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	fail.Store(false)
	select {
	case got := <-started:
		if got != "new-offline\ntest-device-id\n" {
			t.Fatalf("watchdog did not use latest commit: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watchdog did not retry")
	}
}

func TestUSBRegisteredConcurrentAddDeleteAndRefresh(t *testing.T) {
	s, path, cfg := usbRegisteredTestStore(t)
	const count = 24
	var wg sync.WaitGroup
	failures := make(chan error, count+1)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := cfg
			c.UDID = fmt.Sprintf("device-%03d", i)
			if err := s.Put(c); err != nil {
				failures <- err
				return
			}
			if err := s.Delete(c.UDID); err != nil {
				failures <- err
				return
			}
			if i%2 == 0 {
				if err := s.putRegistration(c, func() bool { return true }); err != nil {
					failures <- err
				}
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < count; i++ {
			if err := s.refreshUSBRegistered(); err != nil {
				failures <- err
				return
			}
		}
	}()
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	var expected strings.Builder
	for i := 0; i < count; i += 2 {
		fmt.Fprintf(&expected, "device-%03d\n", i)
	}
	assertUSBRegisteredFile(t, path, expected.String())
	if len(readUSBRegisteredConfig(t, s.path)) != count/2 || len(s.configs) != count/2 {
		t.Fatal("serialized updates lost committed configuration")
	}
}
