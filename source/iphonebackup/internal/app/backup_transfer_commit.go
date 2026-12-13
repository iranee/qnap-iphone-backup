//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

// transferBackupDirectory copies every backup of one device below destination,
// verifies the copy, and then switches the saved location to it. Source data is
// never deleted or modified; a copy left by a failed attempt is kept as well.
func (app *application) transferBackupDirectory(ctx context.Context, udid, destination string) error {
	return app.transferBackupDirectoryWithStep(ctx, udid, destination, nil)
}

// step is per invocation. It sees the copy and journal boundaries, plus "commit"
// once the copy is verified and before any configuration lock is taken.
func (app *application) transferBackupDirectoryWithStep(ctx context.Context, udid, destination string, step func(string) error) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !udidPattern.MatchString(udid) || !filepath.IsAbs(destination) || filepath.Clean(destination) != destination {
		return backupstore.ErrInvalid
	}
	roots, err := app.backupDirectoryRoots()
	if err != nil {
		return err
	}
	if !safeBackupRoot(destination) || !pathWithinRoots(destination, roots) || deviceMediaPath(app.volumeProbe().mounts(), destination) {
		return i18n.NewError(i18n.BackupDirectoryNotAllowed, nil)
	}
	configsRoot, err := filepath.EvalSymlinks(app.paths.ConfigsRoot)
	if err == nil {
		configsRoot, err = filepath.Abs(configsRoot)
	}
	if err != nil {
		return err
	}
	configName := filepath.Base(app.configStore.path)
	if directory, err := filepath.EvalSymlinks(filepath.Dir(app.configStore.path)); err != nil || directory != configsRoot {
		return errors.Join(backupstore.ErrInvalid, err)
	}

	source, err := app.holdBackupTransferSource(ctx, udid)
	if err != nil {
		return err
	}
	released := false
	defer func() {
		if !released {
			retErr = errors.Join(retErr, source.Close())
		}
	}()
	var link func(context.Context, string, string) error
	if app.backupToolReplacesFiles(ctx) {
		link = backupstore.LinkContentTree
	}
	copied, err := copyBackupTransferSourceMode(ctx, source, destination, false, link, step)
	if err != nil {
		return err
	}
	// Published handles are taken over by the registry; this closes the rest.
	defer func() { retErr = errors.Join(retErr, copied.Close()) }()
	if resolved, err := filepath.EvalSymlinks(destination); err != nil || resolved != copied.Root {
		return errors.Join(backupstore.ErrChanged, err)
	}
	var previous []string
	seen := map[string]bool{copied.Root: true}
	for _, mapped := range copied.Roots {
		if !seen[mapped] {
			seen[mapped] = true
			previous = append(previous, mapped)
		}
	}
	sort.Strings(previous)
	if step != nil {
		if err := step("commit"); err != nil {
			return err
		}
	}

	app.configPersistMu.Lock()
	app.mu.RLock()
	storage := app.backupStorage
	app.mu.RUnlock()
	publish := func(configData, registryData []byte) error {
		replacements := map[string][]byte{configName: configData, configName + ".last-good": configData}
		if registryData != nil {
			replacements["history-stores.json"] = registryData
		}
		journal, err := prepareBackupTransferJournalMode(ctx, configsRoot, configName, udid, replacements, []string{copied.Root}, copied.Linked, step)
		if err != nil {
			return err
		}
		return journal.Commit(ctx)
	}
	err = backupstore.ErrChanged
	if storage == nil {
		if len(source.Stores) == 0 && source.History == (historyDeviceState{}) {
			err = app.configStore.transferDirectory(udid, source.Config.BackupDirectory, destination, previous, func(configData []byte) error {
				return publish(configData, nil)
			})
		}
	} else if directory, e := filepath.EvalSymlinks(filepath.Dir(storage.registry)); e != nil || directory != configsRoot || filepath.Base(storage.registry) != "history-stores.json" {
		err = errors.Join(backupstore.ErrInvalid, e)
	} else {
		err = app.configStore.transferDirectory(udid, source.Config.BackupDirectory, destination, previous, func(configData []byte) error {
			return storage.transferStores(udid, source, copied, destination, func(registryData []byte) error {
				return publish(configData, registryData)
			})
		})
	}
	if err == nil {
		app.mu.Lock()
		if next := cloneBackupConfig(app.configs[udid]); next != nil {
			next.BackupDirectory = destination
			app.configs[udid] = next
		}
		app.mu.Unlock()
	} else if errors.Is(err, errBackupTransferCommitUncertain) {
		// Disk may hold either image, so nothing is published or rolled back here;
		// startup recovery rolls a recorded commit forward.
		generations := app.generationRegistry()
		generations.mu.Lock()
		generations.transferUncertain = true
		generations.mu.Unlock()
		app.mu.Lock()
		app.backupTransferUncertain = true
		app.startupState = "degraded"
		app.mu.Unlock()
	}
	app.configPersistMu.Unlock()
	if err != nil && !errors.Is(err, errBackupTransferCommitUncertain) {
		return err
	}

	// Old handles are closed in both remaining cases so queued operations cannot
	// write to the replaced stores. Their files stay where they are.
	released = true
	retireErr := source.Retire()
	if err != nil {
		app.addErrorLog(udid, fmt.Sprintf("event=backup.transfer_commit_uncertain error=%v", err))
		return errors.Join(err, retireErr)
	}
	if retireErr != nil {
		app.addErrorLog(udid, fmt.Sprintf("event=backup.transfer_retire_failed error=%v", retireErr))
	}
	app.invalidateBackupIndexDevice(udid)
	app.addLog(udid, fmt.Sprintf("event=backup.transfer_committed linked=%t", copied.Linked))
	return nil
}
