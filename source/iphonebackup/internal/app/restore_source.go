package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"iphonebackup/internal/backupstore"
)

var (
	errRestoreSourceInvalid = errors.New("invalid restore source")
	errRestoreSourceChanged = errors.New("restore source changed")
)

type restoreSource struct {
	Source      backupIndexSource
	Version     string
	TreeVersion string
	Encrypted   bool
	Bytes       int64
	DeviceName  string
	Release     func()
}

// resolveRestoreSource only reads the server-selected backup. The caller already
// owns the source/target application reservations and must retain them until the
// private restore copy is complete. Release closes the read lease; it never
// deletes a backup or a work set. A successful result transfers lease ownership.
func (app *application) resolveRestoreSource(ctx context.Context, sourceUDID, backupID string) (*restoreSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !udidPattern.MatchString(sourceUDID) {
		return nil, errors.Join(errRestoreSourceInvalid, errBackupIndexUnsafeSource)
	}
	latest := backupID == "latest:"+sourceUDID
	if !latest && !backupstore.ValidID(backupID) {
		return nil, fmt.Errorf("%w: invalid backup ID", errRestoreSourceInvalid)
	}

	app.mu.RLock()
	blocked := app.deviceArchiveBlockedUnsafe(sourceUDID)
	cfg := app.configs[sourceUDID]
	known := cfg != nil || app.devices[sourceUDID] != nil
	root := app.paths.BackupsRoot
	if cfg != nil && cfg.BackupDirectory != "" {
		root = cfg.BackupDirectory
	}
	hasStorage := app.backupStorage != nil
	app.mu.RUnlock()
	if blocked != nil {
		return nil, blocked
	}
	if !known {
		return nil, errDeviceNotFound
	}

	var release func()
	var view historyCurrentSourceView
	var err error
	if latest {
		if root == "" {
			return nil, fmt.Errorf("%w: backup root missing", errRestoreSourceInvalid)
		}
		root, release, view, err = app.acquireHistorySource(sourceUDID, root)
	} else {
		// findHistoryPoint must not be used with an uninitialized storage manager.
		if !hasStorage {
			return nil, errBackupIndexMissing
		}
		store, _, point, findErr := app.findHistoryPoint(backupID, sourceUDID)
		if findErr != nil {
			return nil, findErr
		}
		if point.ID != backupID || point.UDID != sourceUDID || point.State != "normal" {
			return nil, fmt.Errorf("%w: history point is not a normal source", errRestoreSourceInvalid)
		}
		lease, acquireErr := store.Acquire(point.ID)
		if acquireErr != nil {
			return nil, acquireErr
		}
		root, release = filepath.Dir(lease.Directory), func() { _ = lease.Close() }
	}
	if err != nil {
		return nil, err
	}
	release = sync.OnceFunc(release)
	accepted := false
	defer func() {
		if !accepted {
			release()
		}
	}()

	// A managed latest source is pinned by acquireHistorySource, but its catalog
	// state must also be normal; never treat a pending point as a restore source.
	if view.Kind == "point" {
		if !hasStorage {
			return nil, errBackupIndexMissing
		}
		_, _, point, err := app.findHistoryPoint(view.PointID, sourceUDID)
		if err != nil {
			return nil, err
		}
		if point.ID != view.PointID || point.StoreID != view.StoreID || point.UDID != sourceUDID || point.State != "normal" {
			return nil, fmt.Errorf("%w: latest point is not a normal source", errRestoreSourceInvalid)
		}
	}
	src, err := resolveBackupIndexSourceAt(ctx, sourceUDID, root)
	if err != nil {
		return nil, err
	}
	result, err := app.plistLimit().readRestoreSource(ctx, src, nil)
	if err != nil {
		return nil, err
	}
	result.Release = release
	accepted = true
	return result, nil
}

// readRestoreSource is independent of application state and never writes the
// source. The converter seam also permits binary-plist tests without device tools.
func (limit plistReadLimit) readRestoreSource(ctx context.Context, src backupIndexSource, converter backupPlistConverter) (result *restoreSource, err error) {
	if src.Identity == "" || src.Fingerprint == "" {
		return nil, fmt.Errorf("%w: source identity missing", errRestoreSourceInvalid)
	}
	// Re-resolve, rather than only hash the old handle, to detect replacement of
	// the directory itself as well as metadata changes during any read stage.
	defer func() {
		if ctx.Err() != nil {
			result, err = nil, ctx.Err()
			return
		}
		after, checkErr := resolveBackupIndexSourceAt(ctx, src.UDID, filepath.Dir(src.Directory))
		if checkErr != nil {
			result, err = nil, errors.Join(errRestoreSourceChanged, err, checkErr)
		} else if after.Identity != src.Identity || after.Fingerprint != src.Fingerprint {
			result, err = nil, errors.Join(errRestoreSourceChanged, err)
		}
	}()

	quick := limit.runBackupCheck(ctx, src, "quick", converter, nil)
	if quick.Reason == "source_changed" || quick.Freshness == "stale" || (quick.SourceFingerprint != "" && quick.SourceFingerprint != src.Fingerprint) {
		return nil, errRestoreSourceChanged
	}
	if quick.State != "passed" || !quick.MetadataComplete || quick.Freshness != "current" {
		return nil, fmt.Errorf("%w: quick check %s (%s)", errRestoreSourceInvalid, quick.State, quick.Reason)
	}
	overview, err := limit.readBackupIndexOverview(ctx, src, converter)
	if err != nil {
		return nil, err
	}
	if overview.Encrypted == nil || overview.SizeBytes == nil {
		return nil, fmt.Errorf("%w: encryption or size unknown", errRestoreSourceInvalid)
	}
	root, err := openBackupIndexRoot(src)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := limit.readPlist(ctx, root, "Info.plist", converter)
	if err != nil {
		return nil, err
	}
	version, ok := info["Product Version"].(string)
	if !ok || !restoreVersionCompatible(version, version) {
		return nil, fmt.Errorf("%w: invalid Product Version", errRestoreSourceInvalid)
	}
	treeVersion, err := backupstore.TreeVersion(ctx, src.Directory)
	if err != nil {
		return nil, err
	}
	return &restoreSource{Source: src, Version: version, TreeVersion: treeVersion, Encrypted: *overview.Encrypted, Bytes: *overview.SizeBytes, DeviceName: overview.DeviceName}, nil
}

// restoreVersionCompatible accepts only nonempty ASCII-decimal components.
// Missing trailing components compare as zero (17.2 == 17.2.0); comparing
// normalized digit strings avoids integer overflow even for large components.
func restoreVersionCompatible(source, target string) bool {
	s, sourceOK := restoreVersionParts(source)
	t, targetOK := restoreVersionParts(target)
	if !sourceOK || !targetOK {
		return false
	}
	for i := 0; i < len(s) || i < len(t); i++ {
		a, b := "0", "0"
		if i < len(s) {
			a = s[i]
		}
		if i < len(t) {
			b = t[i]
		}
		if len(a) != len(b) {
			return len(b) > len(a)
		}
		if a != b {
			return b > a
		}
	}
	return true
}

func restoreVersionParts(version string) ([]string, bool) {
	parts := strings.Split(version, ".")
	for i, part := range parts {
		if part == "" {
			return nil, false
		}
		for j := 0; j < len(part); j++ {
			if part[j] < '0' || part[j] > '9' {
				return nil, false
			}
		}
		parts[i] = strings.TrimLeft(part, "0")
		if parts[i] == "" {
			parts[i] = "0"
		}
	}
	return parts, true
}
