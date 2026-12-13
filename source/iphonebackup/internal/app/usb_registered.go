package app

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

const (
	usbRegisteredFileName = "usb-registered.devices"
	usbRegisteredMaxItems = 256
	usbRegisteredMaxBytes = 33024
)

// This is transport admission only, never evidence of pairing or a source of
// registrations. Match discovery_normalize_serial in the native daemon.
func normalizeUSBRegisteredUDID(udid string) (string, error) {
	if !udidPattern.MatchString(udid) {
		return "", fmt.Errorf("invalid USB registered UDID %q", udid)
	}
	udid = strings.ToLower(udid)
	if len(udid) == 24 && !strings.Contains(udid, "-") {
		udid = udid[:8] + "-" + udid[8:]
	}
	return udid, nil
}

func usbRegisteredIDs(configs map[string]backupConfig) (map[string]bool, error) {
	ids := make(map[string]bool)
	for key, cfg := range configs {
		if cfg.RegistrationState != registrationRegistered || cfg.RemovedAt != nil {
			continue
		}
		// The store persists configs under their UDID, independent of presence,
		// connection mode, pairing files, or the automatic-backup switch.
		if key != cfg.UDID {
			return nil, fmt.Errorf("USB registered configuration key/UDID mismatch %q", key)
		}
		id, err := normalizeUSBRegisteredUDID(cfg.UDID)
		if err != nil {
			return nil, err
		}
		ids[id] = true
		if len(ids) > usbRegisteredMaxItems {
			return nil, fmt.Errorf("USB registered list exceeds %d devices", usbRegisteredMaxItems)
		}
	}
	return ids, nil
}

func encodeUSBRegisteredIDs(ids map[string]bool) ([]byte, error) {
	if len(ids) > usbRegisteredMaxItems {
		return nil, fmt.Errorf("USB registered list exceeds %d devices", usbRegisteredMaxItems)
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	text := strings.Join(ordered, "\n")
	if len(ordered) != 0 {
		text += "\n"
	}
	if len(text) > usbRegisteredMaxBytes {
		return nil, fmt.Errorf("USB registered list exceeds %d bytes", usbRegisteredMaxBytes)
	}
	return []byte(text), nil
}

// All helpers below run under store.mu. Callbacks must not acquire app.mu:
// registration commits already hold that lock. Only immutable paths are used.
func (s *backupConfigStore) recordUSBRegisteredErrorLocked(err error) error {
	if err != nil {
		err = fmt.Errorf("USB reconnect admission sync failed: %w", err)
		if s.reportUSBRegisteredError != nil {
			s.reportUSBRegisteredError(err)
		}
	}
	s.usbRegisteredError = err
	return err
}

func (s *backupConfigStore) writeUSBRegisteredLocked(ids map[string]bool) error {
	data, err := encodeUSBRegisteredIDs(ids)
	if err == nil {
		err = s.syncUSBRegistered(data)
	}
	return s.recordUSBRegisteredErrorLocked(err)
}

// Validate before any config write. Revocation precedes both last-good and main;
// failure must not be reported as a successful removal. Never undo this write
// when a later config commit fails: retain the more restrictive list until the
// next explicit start or configuration update.
func (s *backupConfigStore) prepareUSBRegisteredLocked(next map[string]backupConfig) error {
	if s.transferUncertain {
		return s.recordUSBRegisteredErrorLocked(errBackupTransferCommitUncertain)
	}
	if s.syncUSBRegistered == nil {
		return nil
	}
	nextIDs, err := usbRegisteredIDs(next)
	if err != nil {
		return s.recordUSBRegisteredErrorLocked(err)
	}
	oldIDs, err := usbRegisteredIDs(s.configs)
	if err != nil {
		return s.recordUSBRegisteredErrorLocked(err)
	}
	intersection := make(map[string]bool)
	for id := range oldIDs {
		if nextIDs[id] {
			intersection[id] = true
		}
	}
	if len(intersection) < len(oldIDs) {
		return s.writeUSBRegisteredLocked(intersection)
	}
	return nil
}

// Called only with the store's published, committed snapshot. After commit an
// export failure is recorded/logged, not returned as a registration failure.
func (s *backupConfigStore) syncUSBRegisteredLocked() error {
	if s.transferUncertain {
		return s.recordUSBRegisteredErrorLocked(errBackupTransferCommitUncertain)
	}
	if s.syncUSBRegistered == nil {
		return nil
	}
	ids, err := usbRegisteredIDs(s.configs)
	if err != nil {
		return s.recordUSBRegisteredErrorLocked(err)
	}
	return s.writeUSBRegisteredLocked(ids)
}

func (s *backupConfigStore) refreshUSBRegistered() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.syncUSBRegisteredLocked()
}

func (s *backupConfigStore) usbRegisteredSyncError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usbRegisteredError
}

func usbRegisteredWriter(runtimeDir string) func([]byte) error {
	path := filepath.Join(runtimeDir, usbRegisteredFileName)
	return func(data []byte) error {
		// Atomic replacement also writes an actual empty file for the last removal.
		// No unlink, ownership check, pairing reads, or extra mode restrictions.
		return writeFileAtomic(path, data, 0755)
	}
}

func (app *application) syncUSBRegisteredBeforeStart() error {
	if !app.usesNativeDevices() {
		return nil
	}
	if app.configStore == nil || app.configStore.syncUSBRegistered == nil {
		return fmt.Errorf("USB reconnect admission sync unavailable")
	}
	// Store serialization prevents a startup snapshot from overwriting a more
	// recent revocation. Do not snapshot app.configs: it can lag a durable commit.
	return app.configStore.refreshUSBRegistered()
}
