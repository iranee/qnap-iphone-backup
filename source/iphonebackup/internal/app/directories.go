package app

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"iphonebackup/internal/i18n"
)

type sharedDirectory struct {
	Name   string       `json:"name"`
	Path   string       `json:"path"`
	Volume *shareVolume `json:"volume,omitempty"`
}

func readSharedDirectories(filename string) ([]sharedDirectory, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return parseSharedDirectories(file)
}

func parseSharedDirectories(reader io.Reader) ([]sharedDirectory, error) {
	sections := make(map[string]map[string]string)
	name := ""
	limited := &io.LimitedReader{R: reader, N: (4 << 20) + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name = strings.TrimSpace(line[1 : len(line)-1])
			if sections[name] == nil {
				sections[name] = make(map[string]string)
			}
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok && name != "" {
			key = strings.ToLower(strings.TrimSpace(key))
			if key == "path" || key == "available" {
				sections[name][key] = strings.Trim(strings.TrimSpace(value), `"`)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, fmt.Errorf("shared directory configuration exceeds 4 MiB")
	}
	result := make([]sharedDirectory, 0)
	for name, values := range sections {
		path := values["path"]
		if strings.EqualFold(name, "global") || name == "" || strings.HasSuffix(name, "$") || path == "" || !filepath.IsAbs(path) || strings.ContainsAny(path, "%\x00") {
			continue
		}
		if strings.EqualFold(values["available"], "no") || strings.EqualFold(values["available"], "false") {
			continue
		}
		if !safeBackupRoot(path) {
			continue
		}
		result = append(result, sharedDirectory{Name: name, Path: filepath.Clean(path)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (app *application) sharedDirectories() ([]sharedDirectory, error) {
	shares := []sharedDirectory{{Name: filepath.Base(app.paths.BackupsRoot), Path: app.paths.BackupsRoot}}
	if app.runtimeConfig.ShareConfigFile != "" {
		var err error
		shares, err = readSharedDirectories(app.runtimeConfig.ShareConfigFile)
		if err != nil {
			return nil, err
		}
	}
	return filterBackupDirectories(shares, app.volumeProbe().mounts()), nil
}

func (app *application) backupDirectoryRoots() ([]string, error) {
	shares, err := app.sharedDirectories()
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(shares))
	for _, share := range shares {
		roots = append(roots, share.Path)
	}
	return roots, nil
}

func (app *application) openDirectoryRoot(path string) (*os.Root, string, string, error) {
	return app.openDirectoryRootOnMounts(path, app.volumeProbe().mounts())
}

func (app *application) openDirectoryRootOnMounts(path string, mounts []mountEntry) (*os.Root, string, string, error) {
	if !filepath.IsAbs(path) || !safeBackupRoot(path) || deviceMediaPath(mounts, path) {
		return nil, "", "", i18n.NewError(i18n.BackupDirectoryNotAllowed, nil)
	}
	resolved, err := resolvePathForContainment(path)
	if err != nil {
		return nil, "", "", err
	}
	roots, err := app.backupDirectoryRoots()
	if err != nil {
		return nil, "", "", err
	}
	for _, root := range roots {
		absolute, err := filepath.EvalSymlinks(root)
		if err != nil || !pathWithinRoots(resolved, []string{absolute}) {
			continue
		}
		relative, err := filepath.Rel(absolute, resolved)
		if err != nil {
			continue
		}
		handle, err := os.OpenRoot(absolute)
		return handle, relative, absolute, err
	}
	return nil, "", "", i18n.NewError(i18n.BackupDirectoryNotAllowed, nil)
}

func (app *application) checkDirectory(path string) (bool, error) {
	root, relative, _, err := app.openDirectoryRoot(strings.TrimSpace(path))
	if err != nil {
		return false, err
	}
	defer root.Close()
	if persisted, knowable := pathPersistsToHost(path); knowable && !persisted {
		return false, i18n.NewError(i18n.DirectoryNotPersistent, nil)
	}
	if err := root.MkdirAll(relative, 0755); err != nil {
		return false, operationError(i18n.DirectoryCreateFailed, err, "")
	}
	name := filepath.Join(relative, ".iphonebackup-write-"+rand.Text())
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, operationError(i18n.DirectoryNotWritable, err, "")
	}
	closeErr := file.Close()
	removeErr := root.Remove(name)
	if closeErr != nil {
		return false, closeErr
	}
	return removeErr == nil, removeErr
}

func (app *application) handlePrepareDeviceDirectory(w http.ResponseWriter, udid, expected string) {
	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()
	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs[udid])
	path := ""
	if cfg != nil && app.isDeviceRegisteredUnsafe(udid) {
		path = cfg.BackupDirectory
	}
	app.mu.RUnlock()
	if path == "" || path != expected {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "storage_selection_changed", "error": "保存位置已变化，请重新打开。"})
		return
	}
	release, err := app.acquireHistoryMutation(udid)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.Busy)
		return
	}
	defer release()
	if ok, err := app.checkDirectory(path); err != nil || !ok {
		writeOperationError(w, http.StatusBadRequest, err, i18n.DirectoryCreateFailed)
		return
	}
	if err := app.configStore.refreshPortable(*cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "portable_config_sync_failed", "error": "文件夹已创建，但迁移配置未能保存，请检查保存位置后重试。"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": path})
}

func (app *application) handleDirectories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	path := r.URL.Query().Get("path")
	if r.Method == http.MethodGet && path == "" {
		shares, err := app.sharedDirectories()
		if err != nil {
			writeOperationError(w, http.StatusServiceUnavailable, err, i18n.OperationFailed)
			return
		}
		app.volumeProbe().annotate(shares)
		writeJSON(w, http.StatusOK, map[string]any{"path": "", "parent": "", "directories": shares})
		return
	}
	name := ""
	if r.Method == http.MethodPost {
		var body struct {
			Path         string `json:"path"`
			Name         string `json:"name"`
			DeviceID     string `json:"device_id"`
			ExpectedPath string `json:"expected_path"`
		}
		if err := decodeRequestJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
			return
		}
		if body.DeviceID != "" {
			if body.Path != "" || body.Name != "" || !udidPattern.MatchString(body.DeviceID) || !filepath.IsAbs(body.ExpectedPath) {
				writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
				return
			}
			app.handlePrepareDeviceDirectory(w, body.DeviceID, body.ExpectedPath)
			return
		}
		if body.ExpectedPath != "" {
			writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
			return
		}
		path, name = body.Path, strings.TrimSpace(body.Name)
		if name == "" || len(name) > 128 || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") {
			writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
			return
		}
	}
	root, relative, absolute, err := app.openDirectoryRoot(path)
	if err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.BackupDirectoryNotAllowed)
		return
	}
	defer root.Close()
	if r.Method == http.MethodPost {
		if err := root.Mkdir(filepath.Join(relative, name), 0755); err != nil {
			writeOperationError(w, http.StatusConflict, err, i18n.DirectoryCreateFailed)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"path": filepath.Join(absolute, relative, name)})
		return
	}
	folder, err := root.Open(relative)
	if errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "directory_not_found", "error": "此文件夹尚未创建。"})
		return
	}
	if err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.OperationFailed)
		return
	}
	defer folder.Close()
	entries, err := folder.ReadDir(-1)
	if err != nil && err != io.EOF {
		writeOperationError(w, http.StatusBadRequest, err, i18n.OperationFailed)
		return
	}
	children := make([]sharedDirectory, 0)
	for _, child := range entries {
		if child.IsDir() && !strings.HasPrefix(child.Name(), ".") && !strings.HasPrefix(child.Name(), "@") {
			children = append(children, sharedDirectory{Name: child.Name(), Path: filepath.Join(absolute, relative, child.Name())})
		}
	}
	children = filterBackupDirectories(children, app.volumeProbe().mounts())
	sort.Slice(children, func(i, j int) bool { return children[i].Name < children[j].Name })
	parent := ""
	if relative != "." {
		parent = filepath.Join(absolute, filepath.Dir(relative))
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.Join(absolute, relative), "parent": parent, "directories": children})
}
