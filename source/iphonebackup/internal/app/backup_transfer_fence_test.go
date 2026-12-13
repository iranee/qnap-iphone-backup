package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

// Every fixture is synthetic and confined to t.TempDir; no application bootstrap,
// device, network, or real credential store is used.
type transferFenceEntry struct {
	Directory bool
	Modified  time.Time
	Data      string
}

func transferFenceSnapshot(t *testing.T, root string) map[string]transferFenceEntry {
	t.Helper()
	entries := make(map[string]transferFenceEntry)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := transferFenceEntry{Directory: entry.IsDir(), Modified: info.ModTime()}
		if !entry.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			snapshot.Data = string(data)
		}
		entries[path] = snapshot
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func transferFenceUnchanged(t *testing.T, root string, before map[string]transferFenceEntry) {
	t.Helper()
	if after := transferFenceSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("fenced operation changed synthetic files, directories, or modification times")
	}
}

func transferFenceRequireError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func transferFenceQueuedCall(operation func() error, done chan<- error) {
	done <- operation()
}

// Observe an actual mutex wait, rather than relying on sleep/scheduling to claim
// the operation started before the commit coordinator raised the fence.
func transferFenceWaitForMutex(t *testing.T, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	buffer := make([]byte, 1<<20)
	for time.Now().Before(deadline) {
		stacks := string(buffer[:runtime.Stack(buffer, true)])
		for _, stack := range strings.Split(stacks, "\n\n") {
			if strings.Contains(stack, "app.transferFenceQueuedCall(") &&
				(strings.Contains(stack, "sync.(*Mutex).Lock(") || strings.Contains(stack, "sync.(*Mutex).lockSlow(")) {
				return
			}
		}
		select {
		case err := <-done:
			t.Fatalf("operation bypassed held mutex: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	t.Fatal("operation did not queue on mutex")
}

func transferFenceAfterQueued(t *testing.T, mu *sync.Mutex, fence func(), operation func() error) error {
	t.Helper()
	done := make(chan error, 1)
	func() {
		mu.Lock()
		defer mu.Unlock()
		go transferFenceQueuedCall(operation, done)
		transferFenceWaitForMutex(t, done)
		fence()
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("fenced operation did not return after mutex release")
		return nil
	}
}

func transferFenceConfigFixture(t *testing.T) (*backupConfigStore, backupConfig, string, *[3]int) {
	t.Helper()
	root := t.TempDir()
	s := newBackupConfigStore(filepath.Join(root, "backup_configs.json"), []string{root})
	cfg := validBackupConfig(root)
	cfg.BackupDirectory = root
	cfg.RegistrationState = registrationRegistered
	counts := new([3]int)
	s.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
		counts[0]++
		return writeFileAtomic(path, data, mode)
	}
	s.syncPortable = func(cfg backupConfig) error {
		counts[1]++
		data, err := json.Marshal(portableConfigSnapshot(cfg))
		if err != nil {
			return err
		}
		return writeFileAtomic(filepath.Join(root, portableConfigName(cfg.UDID)), data, 0600)
	}
	usbWrite := usbRegisteredWriter(root)
	s.syncUSBRegistered = func(data []byte) error {
		counts[2]++
		return usbWrite(data)
	}
	if err := s.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if *counts != [3]int{2, 1, 1} {
		t.Fatalf("normal initial commit callbacks = %v", *counts)
	}
	return s, cfg, root, counts
}

func TestBackupTransferFenceConfig(t *testing.T) {
	s, cfg, root, counts := transferFenceConfigFixture(t)
	before := transferFenceSnapshot(t, root)
	beforeCounts := *counts
	beforeConfigs := cloneBackupConfigs(s.configs)
	beforeDirectories := clonePreviousDirectories(s.previousDirectories)
	s.mu.Lock()
	s.transferUncertain = true
	s.mu.Unlock()
	s.rootsProvider = func() ([]string, error) {
		t.Error("fenced request reached validation/root provider")
		return nil, errors.New("unexpected validation")
	}
	changed := cfg
	changed.Name = "must not publish"
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"Load", func() error { _, err := s.Load(); return err }},
		{"Put", func() error { return s.Put(changed) }},
		{"Replace", func() error { return s.Replace(map[string]backupConfig{cfg.UDID: changed}) }},
		{"Delete", func() error { return s.Delete(cfg.UDID) }},
		{"DeleteMissing", func() error { return s.Delete("MISSING") }},
		{"Registration", func() error {
			return s.putRegistration(changed, func() bool { t.Error("consent callback invoked after fence"); return true })
		}},
		{"WriteConfigLocked", func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.writeConfigLocked(backupConfigEnvelope{SchemaVersion: 1, Configs: map[string]backupConfig{}})
		}},
		{"SaveLocked", func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.saveLocked(map[string]backupConfig{})
		}},
		{"PrepareUSBRevocation", func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.prepareUSBRegisteredLocked(map[string]backupConfig{})
		}},
		{"SyncUSBLocked", func() error {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.syncUSBRegisteredLocked()
		}},
		{"RefreshUSB", s.refreshUSBRegistered},
		{"RefreshPortable", func() error { return s.refreshPortable(changed) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transferFenceRequireError(t, tc.run(), errBackupTransferCommitUncertain)
			transferFenceUnchanged(t, root, before)
			if *counts != beforeCounts || !reflect.DeepEqual(s.configs, beforeConfigs) || !reflect.DeepEqual(s.previousDirectories, beforeDirectories) {
				t.Fatal("fenced request invoked writer or changed published configuration")
			}
		})
	}
	transferFenceRequireError(t, s.portableError(cfg.UDID), errBackupTransferCommitUncertain)
	transferFenceRequireError(t, s.usbRegisteredSyncError(), errBackupTransferCommitUncertain)
}

func TestBackupTransferFenceQueuedConfig(t *testing.T) {
	for _, name := range []string{"Put", "Replace", "Delete", "Registration", "Load", "RefreshPortable", "RefreshUSB"} {
		t.Run(name, func(t *testing.T) {
			s, cfg, root, counts := transferFenceConfigFixture(t)
			before, beforeCounts := transferFenceSnapshot(t, root), *counts
			beforeConfigs := cloneBackupConfigs(s.configs)
			cfg.Name = "queued stale source update"
			operations := map[string]func() error{
				"Put":             func() error { return s.Put(cfg) },
				"Replace":         func() error { return s.Replace(map[string]backupConfig{cfg.UDID: cfg}) },
				"Delete":          func() error { return s.Delete(cfg.UDID) },
				"Registration":    func() error { return s.putRegistration(cfg, func() bool { return true }) },
				"Load":            func() error { _, err := s.Load(); return err },
				"RefreshPortable": func() error { return s.refreshPortable(cfg) },
				"RefreshUSB":      s.refreshUSBRegistered,
			}
			err := transferFenceAfterQueued(t, &s.mu, func() { s.transferUncertain = true }, operations[name])
			transferFenceRequireError(t, err, errBackupTransferCommitUncertain)
			transferFenceUnchanged(t, root, before)
			if *counts != beforeCounts || !reflect.DeepEqual(beforeConfigs, s.configs) {
				t.Fatal("queued request wrote or published stale source state")
			}
		})
	}
}

func TestBackupTransferFencePortableRelease(t *testing.T) {
	for _, pending := range []bool{false, true} {
		name := "held_without_pending"
		if pending {
			name = "held_with_pending"
		}
		t.Run(name, func(t *testing.T) {
			s, cfg, root, counts := transferFenceConfigFixture(t)
			release := s.holdPortableSync(cfg.UDID)
			if pending {
				cfg.Name = "pending portable write"
				if err := s.Put(cfg); err != nil {
					t.Fatal(err)
				}
			}
			before, beforeCounts := transferFenceSnapshot(t, root), *counts
			err := transferFenceAfterQueued(t, &s.mu, func() {
				s.transferUncertain = true
				// A held refresh must record uncertainty before the deferred logic,
				// including when no write was pending before the fence.
				s.syncPortableLocked(cfg)
				if !errors.Is(s.portableErrors[cfg.UDID], errBackupTransferCommitUncertain) {
					t.Error("held refresh hid commit uncertainty")
				}
				if s.portableDeferred[cfg.UDID] != pending {
					t.Error("fenced refresh changed portable pending state")
				}
			}, func() error { release(); return s.portableError(cfg.UDID) })
			transferFenceRequireError(t, err, errBackupTransferCommitUncertain)
			if _, held := s.portableDeferred[cfg.UDID]; held {
				t.Fatal("portable reservation was not released")
			}
			release() // Repeated release must not write either.
			transferFenceUnchanged(t, root, before)
			if *counts != beforeCounts {
				t.Fatal("portable release wrote back to old source")
			}
		})
	}
	t.Run("without_writer", func(t *testing.T) {
		s := newBackupConfigStore(filepath.Join(t.TempDir(), "absent.json"), nil)
		s.mu.Lock()
		s.transferUncertain = true
		s.mu.Unlock()
		transferFenceRequireError(t, s.refreshPortable(backupConfig{UDID: "PHONE"}), errBackupTransferCommitUncertain)
		transferFenceRequireError(t, s.refreshUSBRegistered(), errBackupTransferCommitUncertain)
	})
}

// Embedding a nil interface makes any unexpected credential read/write fail the
// test; Available is also forbidden, so begin must check before touching secrets.
type transferFenceForbiddenSecrets struct{ secretStore }

func (transferFenceForbiddenSecrets) Available() bool {
	panic("fenced generation operation accessed synthetic secret store")
}

func TestBackupTransferFenceGenerations(t *testing.T) {
	root := t.TempDir()
	s := &generationStore{root: filepath.Join(root, "generations"), now: time.Now}
	g, err := s.historyGeneration("PHONE", "unencrypted")
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.load("PHONE")
	if err != nil || !state.Recovered || state.Current != g.ID {
		t.Fatalf("normal generation save/load: %+v %v", state, err)
	}
	before := transferFenceSnapshot(t, root)
	s.mu.Lock()
	s.transferUncertain = true
	s.secrets = transferFenceForbiddenSecrets{}
	s.mu.Unlock()
	writes := 0
	s.write = func(string, []byte, os.FileMode) error { writes++; return errors.New("unexpected write") }
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"Load", func() error { _, err := s.load("PHONE"); return err }},
		{"LoadInvalid", func() error { _, err := s.load("../invalid"); return err }},
		{"Save", func() error { s.mu.Lock(); defer s.mu.Unlock(); return s.save(state) }},
		{"SaveInvalid", func() error { s.mu.Lock(); defer s.mu.Unlock(); return s.save(backupGenerations{}) }},
		{"Begin", func() error { _, err := s.begin("PHONE", "enable", "", "synthetic-unused"); return err }},
		{"Finish", func() error { return s.finish("PHONE", "unused") }},
		{"Cancel", func() error { return s.cancelUnstarted("PHONE", "unused") }},
		{"Continue", func() error { _, _, err := s.continueHistoryGeneration("PHONE", g, ""); return err }},
		{"History", func() error { _, err := s.historyGeneration("PHONE", "encrypted"); return err }},
		{"Backup", func() error {
			_, err := s.historyBackupGeneration("PHONE", "encrypted", strings.Repeat("a", 64))
			return err
		}},
		{"Import", func() error { _, err := s.historyImportGeneration("PHONE", "encrypted"); return err }},
		{"Recover", func() error { return s.recover("PHONE") }},
		{"RecoverExisting", s.recoverExisting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transferFenceRequireError(t, tc.run(), errBackupTransferCommitUncertain)
			transferFenceUnchanged(t, root, before)
			if writes != 0 || !s.verified["PHONE"] {
				t.Fatal("fenced generation changed writer/verification state")
			}
		})
	}
	t.Run("NoDirectoryCreated", func(t *testing.T) {
		empty := &generationStore{root: filepath.Join(root, "absent"), transferUncertain: true}
		empty.mu.Lock()
		err := empty.save(state)
		empty.mu.Unlock()
		transferFenceRequireError(t, err, errBackupTransferCommitUncertain)
		transferFenceUnchanged(t, root, before)
	})
}

func TestBackupTransferFenceQueuedGeneration(t *testing.T) {
	root := t.TempDir()
	s := &generationStore{root: filepath.Join(root, "absent"), now: time.Now, secrets: transferFenceForbiddenSecrets{}}
	before := transferFenceSnapshot(t, root)
	err := transferFenceAfterQueued(t, &s.mu, func() { s.transferUncertain = true }, func() error {
		_, err := s.begin("PHONE", "enable", "", "synthetic-unused")
		return err
	})
	transferFenceRequireError(t, err, errBackupTransferCommitUncertain)
	transferFenceUnchanged(t, root, before)
}

func transferFenceStorageFixture(t *testing.T) (*backupStorage, string, string) {
	t.Helper()
	root := t.TempDir()
	m := newBackupStorage(filepath.Join(root, "registry.json"), testPlistLimit)
	t.Cleanup(func() {
		if err := m.close(); err != nil {
			t.Error(err)
		}
	})
	id, err := m.create(context.Background(), root, "PHONE")
	if err != nil {
		t.Fatal(err)
	}
	return m, id, root
}

func TestBackupTransferFenceStorage(t *testing.T) {
	m, id, root := transferFenceStorageFixture(t)
	work, _, err := m.prepare(context.Background(), id, "normal-before-fence", "", backupstore.CopyOptions{})
	if err != nil || work.ID == "" {
		t.Fatalf("normal work creation: %+v %v", work, err)
	}
	before := transferFenceSnapshot(t, root)
	beforeLocations, err := json.Marshal(m.locations)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.uncertain = true
	m.mu.Unlock()
	writes := 0
	m.write = func(string, []byte, os.FileMode) error { writes++; return errors.New("unexpected write") }
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"Save", func() error { m.mu.Lock(); defer m.mu.Unlock(); return m.save() }},
		{"CreateExisting", func() error { _, err := m.create(context.Background(), root, "PHONE"); return err }},
		{"CreateNew", func() error { _, err := m.create(context.Background(), root, "OTHER"); return err }},
		{"CreateMissingRoot", func() error {
			_, err := m.create(context.Background(), filepath.Join(root, "absent"), "OTHER")
			return err
		}},
		{"Prepare", func() error {
			_, _, err := m.prepare(context.Background(), id, "fenced", "", backupstore.CopyOptions{})
			return err
		}},
		{"PrepareFrom", func() error {
			_, _, err := m.prepareFrom(context.Background(), id, "fenced", id, "unused-baseline", backupstore.CopyOptions{})
			return err
		}},
		{"PrepareUnknown", func() error {
			_, _, err := m.prepare(context.Background(), "missing", "fenced", "", backupstore.CopyOptions{})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transferFenceRequireError(t, tc.run(), backupstore.ErrUncertain)
			transferFenceUnchanged(t, root, before)
			afterLocations, err := json.Marshal(m.locations)
			if err != nil || string(afterLocations) != string(beforeLocations) || writes != 0 || len(m.slot) != 0 {
				t.Fatal("fenced storage changed registry, invoked writer, or retained I/O slot")
			}
			if _, err := m.stores[id].Snapshot(); err != nil {
				t.Fatalf("fence unexpectedly closed existing store: %v", err)
			}
		})
	}
}

func TestBackupTransferFenceQueuedStorage(t *testing.T) {
	for _, name := range []string{"Create", "PrepareFrom"} {
		t.Run(name, func(t *testing.T) {
			m, id, root := transferFenceStorageFixture(t)
			before := transferFenceSnapshot(t, root)
			operation := func() error { _, err := m.create(context.Background(), root, "OTHER"); return err }
			if name == "PrepareFrom" {
				operation = func() error {
					_, _, err := m.prepareFrom(context.Background(), id, "queued", id, "", backupstore.CopyOptions{})
					return err
				}
			}
			err := transferFenceAfterQueued(t, &m.mu, func() { m.uncertain = true }, operation)
			transferFenceRequireError(t, err, backupstore.ErrUncertain)
			transferFenceUnchanged(t, root, before)
		})
	}
	t.Run("IOQueue", func(t *testing.T) {
		m, id, root := transferFenceStorageFixture(t)
		before := transferFenceSnapshot(t, root)
		m.slot <- struct{}{}
		waiting, done := make(chan struct{}), make(chan error, 1)
		go func() {
			_, _, err := m.prepare(context.Background(), id, "queued-io", "", backupstore.CopyOptions{Progress: func(backupstore.CopyReport) { close(waiting) }})
			done <- err
		}()
		select {
		case <-waiting:
		case <-time.After(5 * time.Second):
			t.Fatal("prepare did not enter I/O queue")
		}
		m.mu.Lock()
		m.uncertain = true
		m.mu.Unlock()
		<-m.slot
		select {
		case err := <-done:
			transferFenceRequireError(t, err, backupstore.ErrUncertain)
		case <-time.After(5 * time.Second):
			t.Fatal("queued prepare did not return")
		}
		transferFenceUnchanged(t, root, before)
	})
}

func TestBackupTransferFenceNormalConfig(t *testing.T) {
	s, cfg, root, counts := transferFenceConfigFixture(t)
	release := s.holdPortableSync(cfg.UDID)
	cfg.Name = "normal update"
	cfg.History.Count = 0
	if err := s.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if counts[1] != 1 || !s.portableDeferred[cfg.UDID] {
		t.Fatal("normal portable hold did not defer writer")
	}
	release()
	if counts[1] != 2 || s.portableError(cfg.UDID) != nil {
		t.Fatal("normal portable release did not flush")
	}
	loaded, err := s.Load()
	if err != nil || loaded[cfg.UDID].Name != cfg.Name || loaded[cfg.UDID].History.Count != 2 {
		t.Fatalf("normal load/defaults changed: %+v %v", loaded, err)
	}
	cfg.Name = "normal replace"
	if err := s.Replace(map[string]backupConfig{cfg.UDID: cfg}); err != nil {
		t.Fatal(err)
	}
	cfg = s.configs[cfg.UDID]
	cfg.Name = "normal registration"
	if err := s.putRegistration(cfg, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(cfg.UDID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(cfg.UDID); err != nil {
		t.Fatal(err)
	}
	if len(s.configs) != 0 || s.transferUncertain {
		t.Fatal("normal delete failed or raised fence")
	}
	data, err := os.ReadFile(filepath.Join(root, usbRegisteredFileName))
	if err != nil || len(data) != 0 {
		t.Fatalf("normal USB revocation changed: %q %v", data, err)
	}
}
