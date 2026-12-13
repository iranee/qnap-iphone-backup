package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"iphonebackup/internal/buildinfo"
	"iphonebackup/internal/i18n"
	"iphonebackup/internal/persistence"
)

type storageSelection struct {
	SchemaVersion int    `json:"schema_version"`
	DataRoot      string `json:"data_root"`
}

func readStorageSelection(path string) (storageSelection, error) {
	var selection storageSelection
	data, err := persistence.ReadSecretFile(path, 64<<10, false)
	if err != nil {
		return selection, err
	}
	if err := decodeStrictJSON(data, &selection); err != nil {
		return selection, err
	}
	if selection.SchemaVersion != 1 || !filepath.IsAbs(selection.DataRoot) {
		return selection, fmt.Errorf("invalid storage selection")
	}
	return selection, nil
}

func storageRuntime(cfg runtimeConfig, path string) runtimeConfig {
	cfg.ConfigsRoot = filepath.Join(path, "configs")
	cfg.BackupsRoot = filepath.Join(path, "backups")
	cfg.PairingDir = filepath.Join(path, "lockdown")
	return cfg
}

func (app *application) validateStorageRoot(path string) (string, error) {
	root, relative, absolute, err := app.openDirectoryRoot(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(relative)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("storage root is not a directory")
	}
	for _, name := range []string{"configs", "backups", "lockdown", "logs"} {
		info, err := root.Lstat(filepath.Join(relative, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("storage child %s must be a directory, not a link", name)
		}
	}
	return filepath.Join(absolute, relative), nil
}

func prepareStorage(ctx context.Context, cfg runtimeConfig) (runtimeConfig, error) {
	if cfg.StorageConfigFile == "" {
		return cfg, nil
	}
	if err := ctx.Err(); err != nil {
		return cfg, err
	}
	app := newApplicationWithRuntime(ctx, cfg)
	selection, err := readStorageSelection(cfg.StorageConfigFile)
	if err == nil {
		var path string
		path, err = app.validateStorageRoot(selection.DataRoot)
		if err == nil {
			return storageRuntime(cfg, path), nil
		}
	}
	app.storageError = selection.DataRoot != "" || !errors.Is(err, os.ErrNotExist)
	app.storageReady = make(chan runtimeConfig, 1)
	if err := app.loadWebUI(); err != nil {
		return cfg, err
	}
	listener, err := net.Listen("tcp", cfg.ServerAddress())
	if err != nil {
		return cfg, err
	}
	defer listener.Close()
	if err := app.initializeSecurity(); err != nil {
		return cfg, err
	}
	server := newHTTPServer(cfg.ServerAddress(), app.setupRoutes())
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	log.Printf("event=server.started version=%s address=%s mode=storage_setup", buildinfo.Version, cfg.ServerAddress())
	var selected runtimeConfig
	select {
	case selected = <-app.storageReady:
		err = nil
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-done:
		return cfg, err
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if stopErr := server.Shutdown(shutdown); stopErr != nil {
		return cfg, stopErr
	}
	if err != nil && selected.StorageConfigFile == "" {
		return cfg, err
	}
	return selected, nil
}

func (app *application) handleStoragePage(w http.ResponseWriter, r *http.Request) {
	if app.storageReady == nil || r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	data := homePageData{
		Locale: i18n.ResolveRequest(r), Timezone: app.deploymentLocation().String(),
		CSRFToken: app.csrfManager.Token(), StorageSetup: true,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := app.nextTemplate.Execute(w, data); err != nil {
		log.Printf("event=ui.template_render_failed page=storage error=%v", err)
	}
}

func (app *application) handleStorage(w http.ResponseWriter, r *http.Request) {
	if app.runtimeConfig.StorageConfigFile == "" {
		http.NotFound(w, r)
		return
	}
	app.storageMu.Lock()
	defer app.storageMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		selection, err := readStorageSelection(app.runtimeConfig.StorageConfigFile)
		active := ""
		if app.storageReady == nil {
			active = filepath.Dir(app.paths.ConfigsRoot)
		}
		writeJSON(w, http.StatusOK, map[string]any{"active_root": active, "saved_root": selection.DataRoot, "setup": app.storageReady != nil, "unavailable": app.storageError || (err != nil && !errors.Is(err, os.ErrNotExist))})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if app.storageCommitted {
		writeError(w, http.StatusConflict, i18n.Busy)
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeRequestJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	path, err := app.validateStorageRoot(body.Path)
	if err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.BackupDirectoryNotAllowed)
		return
	}
	if ok, err := app.checkDirectory(path); err != nil || !ok {
		writeOperationError(w, http.StatusBadRequest, err, i18n.DirectoryNotWritable)
		return
	}
	cfg := storageRuntime(app.runtimeConfig, path)
	if err := app.seedStorageLogin(cfg); err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.OperationFailed)
		return
	}
	encoded, err := json.Marshal(storageSelection{SchemaVersion: 1, DataRoot: path})
	if err == nil {
		err = persistence.WriteFileAtomic(cfg.StorageConfigFile, append(encoded, '\n'), 0600)
	}
	if err != nil {
		writeOperationError(w, http.StatusInternalServerError, err, i18n.OperationFailed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data_root": path, "starting": app.storageReady != nil, "restart_required": app.storageReady == nil && cfg.ConfigsRoot != app.paths.ConfigsRoot})
	if app.storageReady != nil {
		app.storageCommitted = true
		app.storageReady <- cfg
	}
}

func (app *application) seedStorageLogin(cfg runtimeConfig) error {
	paths := newAppPaths(cfg)
	if !app.authManager.Enabled() || app.authManager.accountMode() || cfg.AdminPasswordFile != "" {
		return nil
	}
	for _, path := range []string{paths.AuthCredentialsFile, paths.AdminPasswordFile} {
		if _, err := os.Lstat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	encoded, err := json.Marshal(authCredentialsFile{SchemaVersion: authCredentialsSchemaVersion, PasswordSHA256: hex.EncodeToString(app.authManager.passwordHash[:])})
	if err != nil {
		return err
	}
	_, err = persistence.CreatePrivateFile(paths.AuthCredentialsFile, encoded)
	return err
}
