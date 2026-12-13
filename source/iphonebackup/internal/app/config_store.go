package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"iphonebackup/internal/backupstore"
)

const backupConfigSchemaVersion = 1

var errUnsupportedBackupConfigSchema = errors.New("unsupported backup configuration schema_version")

type backupConfigEnvelope struct {
	SchemaVersion       int                     `json:"schema_version"`
	Configs             map[string]backupConfig `json:"configs"`
	PreviousDirectories map[string][]string     `json:"previous_directories,omitempty"`
}

type backupConfigStore struct {
	mu                  sync.Mutex
	transferUncertain   bool // Protected by mu; freezes writes after an attempted transfer commit.
	path                string
	lastGoodPath        string
	allowedRoots        []string
	rootsProvider       func() ([]string, error)
	configs             map[string]backupConfig
	previousDirectories map[string][]string
	writeAtomic         func(string, []byte, os.FileMode) error
	syncPortable        func(backupConfig) error
	portableErrors      map[string]error
	portableDeferred    map[string]bool
	// Native transport admission only; serialized with config commits by mu.
	syncUSBRegistered        func([]byte) error
	reportUSBRegisteredError func(error)
	usbRegisteredError       error
}

func newBackupConfigStore(path string, allowedRoots []string) *backupConfigStore {
	return &backupConfigStore{
		path:                path,
		lastGoodPath:        path + ".last-good",
		allowedRoots:        append([]string(nil), allowedRoots...),
		configs:             make(map[string]backupConfig),
		previousDirectories: make(map[string][]string),
	}
}

func (s *backupConfigStore) Load() (map[string]backupConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return nil, errBackupTransferCommitUncertain
	}

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.configs = make(map[string]backupConfig)
		s.previousDirectories = make(map[string][]string)
		_ = s.syncUSBRegisteredLocked()
		return cloneBackupConfigs(s.configs), nil
	}
	if err != nil {
		return nil, err
	}

	configs, previousDirectories, legacy, err := s.decode(data)
	if err != nil {
		if errors.Is(err, errUnsupportedBackupConfigSchema) {
			return nil, err
		}
		// Ordinary saves write last-good before main. That cache can therefore
		// contain a registration whose main-file commit failed. Native admission
		// must never authorize devices from this ambiguous fallback.
		if s.syncUSBRegistered != nil {
			return nil, fmt.Errorf("read authoritative USB registration configuration (last-good fallback disabled): %w", err)
		}
		fallback, fallbackErr := os.ReadFile(s.lastGoodPath)
		if fallbackErr != nil {
			return nil, fmt.Errorf("read backup configuration: %v; last-good unavailable: %w", err, fallbackErr)
		}
		configs, previousDirectories, legacy, fallbackErr = s.decode(fallback)
		if fallbackErr != nil {
			return nil, fmt.Errorf("read backup configuration: %v; last-good invalid: %w", err, fallbackErr)
		}
		// A fallback, including a legacy one, must not overwrite the damaged main.
		legacy = false
	}

	if legacy {
		if err := s.writeConfigLocked(backupConfigEnvelope{SchemaVersion: backupConfigSchemaVersion, Configs: configs, PreviousDirectories: previousDirectories}); err != nil {
			return nil, fmt.Errorf("migrate legacy backup configuration: %w", err)
		}
	}
	s.configs = cloneBackupConfigs(configs)
	s.previousDirectories = clonePreviousDirectories(previousDirectories)
	_ = s.syncUSBRegisteredLocked()
	for _, cfg := range configs {
		s.syncPortableLocked(cfg)
	}
	return cloneBackupConfigs(configs), nil
}

func (s *backupConfigStore) Put(cfg backupConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	cfg.ConnectionMode = cfg.connectionMode()
	if cfg.History.Count == 0 {
		cfg.History.Count = 2
	}
	if err := s.validate(cfg); err != nil {
		return err
	}
	next := cloneBackupConfigs(s.configs)
	next[cfg.UDID] = cfg
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.configs = next
	_ = s.syncUSBRegisteredLocked()
	s.syncPortableLocked(cfg)
	return nil
}

// putRegistration stages and syncs the entire config before the final consent check.
// Unlike ordinary edits, an uncommitted registration must never reach last-good.
// Caller serializes config publication, USB stop and attachment changes.
func (s *backupConfigStore) putRegistration(cfg backupConfig, current func() bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	if err := s.validate(cfg); err != nil {
		return err
	}
	next := cloneBackupConfigs(s.configs)
	next[cfg.UDID] = cfg
	previousDirectories, err := s.nextPreviousDirectoriesLocked(next)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(backupConfigEnvelope{SchemaVersion: backupConfigSchemaVersion, Configs: next, PreviousDirectories: previousDirectories}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stage, err := os.CreateTemp(dir, ".registration-*")
	if err != nil {
		return err
	}
	stagePath := stage.Name()
	defer os.Remove(stagePath)
	if err := stage.Close(); err != nil {
		return err
	}
	write := s.writeAtomic
	if write == nil {
		write = writeFileAtomic
	}
	if err := write(stagePath, data, 0600); err != nil {
		return err
	}
	if err := s.prepareUSBRegisteredLocked(next); err != nil {
		return err
	}
	if !current() {
		return errDiscoveryRequired
	}
	// This rename is the registration linearization point. No success state is
	// published before it. Old last-good remains fail-closed until refreshed.
	if err := os.Rename(stagePath, s.path); err != nil {
		return err
	}
	s.configs = next
	s.previousDirectories = previousDirectories
	if directory, err := os.Open(dir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	// A cache refresh error after commit cannot turn a committed registration
	// into a reported failure. The authoritative file is already complete.
	_ = write(s.lastGoodPath, data, 0600)
	_ = s.syncUSBRegisteredLocked()
	s.syncPortableLocked(cfg)
	return nil
}

// transferDirectory hands the exact main/last-good bytes to commit and publishes
// memory only after it succeeds. The replaced root is deliberately not appended
// to previous_directories: its content now lives below the new root.
func (s *backupConfigStore) transferDirectory(udid, from, directory string, previous []string, commit func([]byte) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	cfg, ok := s.configs[udid]
	if !ok {
		return errDeviceNotFound
	}
	if cfg.BackupDirectory != from {
		return backupstore.ErrChanged
	}
	cfg.BackupDirectory = directory
	if err := s.validate(cfg); err != nil {
		return err
	}
	next := cloneBackupConfigs(s.configs)
	next[udid] = cfg
	previousDirectories := clonePreviousDirectories(s.previousDirectories)
	delete(previousDirectories, udid)
	if len(previous) != 0 {
		previousDirectories[udid] = append([]string(nil), previous...)
	}
	if err := validatePreviousDirectories(previousDirectories); err != nil {
		return err
	}
	if err := s.prepareUSBRegisteredLocked(next); err != nil {
		return err
	}
	data, err := json.MarshalIndent(backupConfigEnvelope{SchemaVersion: backupConfigSchemaVersion, Configs: next, PreviousDirectories: previousDirectories}, "", "  ")
	if err != nil {
		return err
	}
	if err := commit(data); err != nil {
		if errors.Is(err, errBackupTransferCommitUncertain) {
			s.transferUncertain = true
		}
		return err
	}
	s.configs = next
	s.previousDirectories = previousDirectories
	_ = s.syncUSBRegisteredLocked()
	s.syncPortableLocked(cfg)
	return nil
}

// Delete 只去掉这一台设备的配置，不重新校验其余设备。
func (s *backupConfigStore) Delete(udid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	if _, ok := s.configs[udid]; !ok {
		_ = s.syncUSBRegisteredLocked()
		return nil
	}
	next := cloneBackupConfigs(s.configs)
	delete(next, udid)
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.configs = next
	_ = s.syncUSBRegisteredLocked()
	return nil
}

func (s *backupConfigStore) Replace(configs map[string]backupConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	next := make(map[string]backupConfig, len(configs))
	for key, cfg := range configs {
		cfg.UDID = key
		cfg.ConnectionMode = cfg.connectionMode()
		if cfg.History.Count == 0 {
			cfg.History.Count = 2
		}
		if err := s.validate(cfg); err != nil {
			return fmt.Errorf("configuration %s: %w", key, err)
		}
		next[key] = cfg
	}
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.configs = next
	_ = s.syncUSBRegisteredLocked()
	for _, cfg := range next {
		s.syncPortableLocked(cfg)
	}
	return nil
}

// decode validates local values only; probing a file never publishes its history.
func (s *backupConfigStore) decode(data []byte) (map[string]backupConfig, map[string][]string, bool, error) {
	var probe struct {
		SchemaVersion *int `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, nil, false, err
	}

	if probe.SchemaVersion != nil {
		if *probe.SchemaVersion > backupConfigSchemaVersion || *probe.SchemaVersion < 1 {
			return nil, nil, false, fmt.Errorf("%w: %d", errUnsupportedBackupConfigSchema, *probe.SchemaVersion)
		}
		var envelope backupConfigEnvelope
		if err := decodeStrictJSON(data, &envelope); err != nil {
			return nil, nil, false, err
		}
		if envelope.Configs == nil {
			envelope.Configs = make(map[string]backupConfig)
		}
		if err := s.validateMap(envelope.Configs); err != nil {
			return nil, nil, false, err
		}
		if err := validatePreviousDirectories(envelope.PreviousDirectories); err != nil {
			return nil, nil, false, err
		}
		return envelope.Configs, clonePreviousDirectories(envelope.PreviousDirectories), false, nil
	}

	legacy := make(map[string]backupConfig)
	if err := decodeStrictJSON(data, &legacy); err != nil {
		return nil, nil, false, err
	}
	if err := s.validateMap(legacy); err != nil {
		return nil, nil, false, err
	}
	return legacy, make(map[string][]string), true, nil
}

func (s *backupConfigStore) validateMap(configs map[string]backupConfig) error {
	for key, cfg := range configs {
		cfg.UDID = key
		cfg.ConnectionMode = cfg.connectionMode()
		if cfg.History.Count == 0 {
			cfg.History.Count = 2
		}
		configs[key] = cfg
		if err := s.validate(cfg); err != nil {
			return fmt.Errorf("configuration %s: %w", key, err)
		}
	}
	return nil
}

func (s *backupConfigStore) validate(cfg backupConfig) error {
	roots := s.allowedRoots
	if s.rootsProvider != nil {
		var err error
		roots, err = s.rootsProvider()
		if err != nil {
			return err
		}
	}
	return validateBackupConfig(cfg, roots)
}

func (s *backupConfigStore) saveLocked(configs map[string]backupConfig) error {
	previousDirectories, err := s.nextPreviousDirectoriesLocked(configs)
	if err != nil {
		return err
	}
	if err := s.writeConfigLocked(backupConfigEnvelope{SchemaVersion: backupConfigSchemaVersion, Configs: configs, PreviousDirectories: previousDirectories}); err != nil {
		return err
	}
	s.previousDirectories = previousDirectories
	return nil
}

// writeConfigLocked preserves last-good-before-main ordering without publishing state.
func (s *backupConfigStore) writeConfigLocked(envelope backupConfigEnvelope) error {
	if s.transferUncertain {
		return errBackupTransferCommitUncertain
	}
	if err := s.prepareUSBRegisteredLocked(envelope.Configs); err != nil {
		return err
	}
	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return err
	}
	write := s.writeAtomic
	if write == nil {
		write = writeFileAtomic
	}
	if err := write(s.lastGoodPath, data, 0600); err != nil {
		return fmt.Errorf("write last-good configuration: %w", err)
	}
	if err := write(s.path, data, 0600); err != nil {
		return err
	}
	return nil
}

// History is local metadata, not registration or a portable setting. Never inspect
// these roots here: an old share may be offline or no longer in the current shares.
func validatePreviousDirectories(directories map[string][]string) error {
	for udid, roots := range directories {
		if !udidPattern.MatchString(udid) {
			return fmt.Errorf("previous_directories: invalid UDID %q", udid)
		}
		seen := make(map[string]bool, len(roots))
		for _, root := range roots {
			if !filepath.IsAbs(root) || filepath.Clean(root) != root || strings.ContainsRune(root, 0) {
				return fmt.Errorf("previous_directories %s: invalid root %q", udid, root)
			}
			for _, part := range strings.Split(root, string(filepath.Separator)) {
				if part == ".iosbackup-history" || part == ".iosbackup-unpacked" {
					return fmt.Errorf("previous_directories %s: managed root %q", udid, root)
				}
			}
			if seen[root] {
				return fmt.Errorf("previous_directories %s: duplicate root %q", udid, root)
			}
			seen[root] = true
		}
	}
	return nil
}

func (s *backupConfigStore) nextPreviousDirectoriesLocked(configs map[string]backupConfig) (map[string][]string, error) {
	next := clonePreviousDirectories(s.previousDirectories)
	for udid, old := range s.configs {
		if current, exists := configs[udid]; exists && current.BackupDirectory == old.BackupDirectory {
			continue
		}
		found := false
		for _, root := range next[udid] {
			if root == old.BackupDirectory {
				found = true
				break
			}
		}
		if !found {
			next[udid] = append(next[udid], old.BackupDirectory)
		}
	}
	return next, validatePreviousDirectories(next)
}

func clonePreviousDirectories(directories map[string][]string) map[string][]string {
	clone := make(map[string][]string, len(directories))
	for udid, roots := range directories {
		clone[udid] = append([]string(nil), roots...)
	}
	return clone
}

func (s *backupConfigStore) previousDirectoriesFor(udid string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.previousDirectories[udid]...)
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("JSON must contain exactly one value")
		}
		return err
	}
	return nil
}

func cloneBackupConfigs(configs map[string]backupConfig) map[string]backupConfig {
	clone := make(map[string]backupConfig, len(configs))
	for key, cfg := range configs {
		clone[key] = cfg
	}
	return clone
}
