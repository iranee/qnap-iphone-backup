package app

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

func (app *application) serveHistoryAppFolder(w http.ResponseWriter, r *http.Request, lifetime, scanContext context.Context, source backupIndexSource, root *os.Root, appID, dir string) {
	top := path.Base(dir)
	if dir == historyAppDocuments {
		top = appID + "-Documents"
	}
	entries := map[string]backupIndexRecord{top: {Flags: 2}}
	seen := map[string]bool{}
	found := false
	encrypted := false
	_, err := streamLocalBackupIndex(scanContext, source, &encrypted, app.manifestRows, func(row backupIndexRecord) error {
		if row.Domain != historyAppDomain+appID || row.RelativePath != dir && !strings.HasPrefix(row.RelativePath, dir+"/") {
			return nil
		}
		if row.Flags != 1 && row.Flags != 2 || row.RelativePath == dir && row.Flags != 2 || !backupFileIDPattern.MatchString(row.FileID) {
			return errBackupIndexCorrupt
		}
		name := top + strings.TrimPrefix(row.RelativePath, dir)
		if _, err := appFolderZIPHeader(name, row.Flags == 2, time.Time{}); err != nil || seen[name] {
			return errBackupIndexCorrupt
		}
		if previous, ok := entries[name]; ok && (previous.Flags != 2 || row.Flags != 2) {
			return errBackupIndexCorrupt
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if previous, ok := entries[parent]; ok && previous.Flags != 2 {
				return errBackupIndexCorrupt
			}
			entries[parent] = backupIndexRecord{Flags: 2}
		}
		row.FileID = strings.ToLower(row.FileID)
		entries[name], seen[name], found = row, true, true
		return nil
	})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, backupIndexErrorCode(err))
		return
	}
	fingerprint, err := backupIndexSourceFingerprint(scanContext, source)
	if err != nil || fingerprint != source.Fingerprint {
		writeError(w, http.StatusConflict, i18n.HistoryConflict)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	streamAppFolderZIP(w, r, lifetime, top+".zip", func(archive *zip.Writer) error {
		for _, name := range names {
			if err := lifetime.Err(); err != nil {
				return err
			}
			entry := entries[name]
			if entry.Flags == 2 {
				header, err := appFolderZIPHeader(name, true, time.Time{})
				if err != nil {
					return err
				}
				if _, err := archive.CreateHeader(header); err != nil {
					return err
				}
			} else if err := writeHistoryFolderFile(lifetime, archive, root, name, entry.FileID); err != nil {
				return err
			}
		}
		fingerprint, err := backupIndexSourceFingerprint(lifetime, source)
		if err != nil {
			return err
		}
		if fingerprint != source.Fingerprint {
			return errLiveMediaChanged
		}
		return lifetime.Err()
	})
}

func writeHistoryFolderFile(ctx context.Context, archive *zip.Writer, root *os.Root, name, fileID string) error {
	file, info, err := openBackupIndexRegular(root, path.Join(fileID[:2], fileID))
	if errors.Is(err, os.ErrNotExist) {
		file, info, err = openBackupIndexRegular(root, fileID)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = file.Close()
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	header, err := appFolderZIPHeader(name, false, info.ModTime())
	if err != nil {
		return err
	}
	target, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(target, file, info.Size()); err != nil {
		return err
	}
	latest, err := file.Stat()
	if err != nil {
		return err
	}
	if latest.Size() != info.Size() || !latest.ModTime().Equal(info.ModTime()) {
		return errLiveMediaChanged
	}
	return ctx.Err()
}
