package app

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"iphonebackup/internal/backupstore"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStorageSetupPreview(t *testing.T) {
	if os.Getenv("IPHONEBACKUP_TEST_STORAGE_PREVIEW") != "1" {
		t.Skip("interactive synthetic storage preview only")
	}
	a, _, _, _ := sharedDirectoryFixture(t)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	cfg := a.runtimeConfig
	cfg.ListenAddr = "127.0.0.1"
	cfg.Port = 18790
	cfg.DefaultLocale = "zh-CN"
	cfg.StorageConfigFile = filepath.Join(t.TempDir(), "storage.json")
	selected, err := prepareStorage(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		t.Fatal(err)
	}
	next := newApplicationWithRuntime(ctx, selected)
	next.hub = newEventHub()
	next.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return nil, errors.New("synthetic preview: device commands disabled")
	}
	if err := next.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.closeBackupIndex)
	server := newHTTPServer(selected.ServerAddress(), next.setupRoutes())
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	t.Cleanup(func() { server.Close() })
	t.Log("Synthetic storage selected; console on loopback port 18790; no device discovery or scheduler")
	select {
	case err := <-done:
		if err != http.ErrServerClosed {
			t.Fatal(err)
		}
	case <-ctx.Done():
	}
}

func writePreviewHistoryFiles(t *testing.T, ctx context.Context, directory, binary string, version int) {
	t.Helper()
	if !filepath.IsAbs(binary) {
		t.Fatal("synthetic history requires an absolute IPHONEBACKUP_TEST_SQLITE3 path")
	}
	if err := os.WriteFile(filepath.Join(directory, "Info.plist"), []byte(`<plist><dict><key>Device Name</key><string>模拟备份设备</string><key>Product Version</key><string>18.1</string></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	var sql strings.Builder
	sql.WriteString("CREATE TABLE Files(fileID TEXT PRIMARY KEY,domain TEXT,relativePath TEXT,flags INTEGER);\n")
	rows := []struct{ domain, path string }{
		{"MediaDomain", "Recordings/synthetic.m4a"}, {"MediaDomain", "Videos/synthetic.mp4"},
		{"HomeDomain", "Documents/合成说明.txt"}, {"HomeDomain", "Library/SMS/synthetic.db"},
		{"AppDomain-example", "Library/Preferences/synthetic.plist"}, {"HomeDomain", "Library/synthetic.bin"},
		{"HomeDomain", "Documents/带逗号,引号\"与换行\r\n的文件.txt"},
		{"CameraRollDomain", "Media/DCIM/synthetic-video.mp4"},
		{"AppDomain-com.synthetic.reader", "Documents/AccountInfo.json"},
		{"AppDomain-com.synthetic.reader", "Documents/用于检查手机文件列表的很长文件名_abcdefghijklmnopqrstuvwxyz_0123456789_abcdefghijklmnopqrstuvwxyz_0123456789.json"},
		{"AppDomain-com.synthetic.reader", "Documents/示例文件夹/示例笔记.txt"},
		{"AppDomain-com.synthetic.reader", "Documents/sample.png"},
	}
	for i := 0; i < 125; i++ {
		extension := "HEIC"
		if i < 12 {
			extension = "png"
		}
		rows = append(rows, struct{ domain, path string }{"CameraRollDomain", fmt.Sprintf("Media/DCIM/synthetic-%03d.%s", i, extension)})
	}
	for _, row := range rows {
		sum := sha1.Sum([]byte(row.domain + "-" + row.path))
		id := hex.EncodeToString(sum[:])
		if err := os.MkdirAll(filepath.Join(directory, id[:2]), 0700); err != nil {
			t.Fatal(err)
		}
		payload := []byte(fmt.Sprintf("Synthetic history point %d; no phone data.\n%s\n", version, row.path))
		if strings.HasSuffix(row.path, ".png") && !strings.HasSuffix(row.path, "011.png") {
			picture := image.NewRGBA(image.Rect(0, 0, 480, 320))
			for y := 0; y < 320; y++ {
				for x := 0; x < 480; x++ {
					picture.SetRGBA(x, y, color.RGBA{uint8(x/3 + int(sum[0])/3), uint8(y/2 + int(sum[1])/3), uint8(80 + version*30), 255})
				}
			}
			var encoded bytes.Buffer
			if err := png.Encode(&encoded, picture); err != nil {
				t.Fatal(err)
			}
			payload = encoded.Bytes()
		} else if strings.HasSuffix(row.path, ".mp4") {
			var err error
			payload, err = os.ReadFile(filepath.Join("testdata", "synthetic-backup-preview.mp4"))
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(directory, id[:2], id), payload, 0600); err != nil {
			t.Fatal(err)
		}
		filename := strings.ReplaceAll(row.path, "'", "''")
		filename = strings.ReplaceAll(strings.ReplaceAll(filename, "\r", "'||char(13)||'"), "\n", "'||char(10)||'")
		fmt.Fprintf(&sql, "INSERT INTO Files VALUES('%s','%s','%s',1);\n", id, strings.ReplaceAll(row.domain, "'", "''"), filename)
	}
	sql.WriteString("INSERT INTO Files VALUES('ffffffffffffffffffffffffffffffffffffffff','HomeDomain','Documents',2);\n")
	database := filepath.Join(directory, "synthetic-manifest.db")
	cmd := newExecCmd(ctx, binary, database)
	cmd.cmd.Stdin = strings.NewReader(sql.String())
	if output, err := cmd.cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic SQLite fixture: %v (%s)", err, output)
	}
	if err := os.Rename(database, filepath.Join(directory, "Manifest.db")); err != nil {
		t.Fatal(err)
	}
}

// Unchanged files share one copy with the previous version, as a snapshot backup leaves them.
func linkUnchangedPreviewFiles(t *testing.T, store *backupstore.Store, previous, directory string) {
	t.Helper()
	lease, err := store.Acquire(previous)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	err = filepath.Walk(directory, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		old := filepath.Join(lease.Directory, rel)
		before, err := os.ReadFile(old)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		now, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, now) {
			return err
		}
		if err = os.Remove(path); err != nil {
			return err
		}
		return os.Link(old, path)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func seedPreviewHistory(t *testing.T, ctx context.Context, a *application, root, udid string) {
	t.Helper()
	storeID, err := a.backupStorage.create(ctx, root, udid)
	if err != nil {
		t.Fatal(err)
	}
	store, err := a.backupStorage.store(storeID)
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	gen, err := a.generationRegistry().historyBackupGeneration(udid, "unencrypted", "")
	if err != nil {
		t.Fatal(err)
	}
	st := historyDeviceState{EpochID: epoch, Phase: "active", Count: 3, Root: root, StoreID: storeID, MigrationDone: true}
	previous := ""
	for i := 0; i < 3; i++ {
		work, err := store.NewWork("synthetic-preview")
		if err != nil {
			t.Fatal(err)
		}
		writeHistoryBackup(t, work.Directory, "finished", "synthetic preview only; no phone data")
		if binary := os.Getenv("IPHONEBACKUP_TEST_SQLITE3"); binary != "" {
			writePreviewHistoryFiles(t, ctx, work.Directory, binary, i+1)
		}
		if previous != "" {
			linkUnchangedPreviewFiles(t, store, previous, work.Directory)
		}
		at := time.Now().UTC().Add(-time.Duration(3-i) * 24 * time.Hour)
		point := a.historyPoint(st, gen, at, backupCheckResult{Kind: "quick", State: "passed", CompletedAt: at})
		point.Pinned = i == 0
		if i == 2 {
			point.State, point.Check.State, point.Check.Reason = "pending", "unavailable", "synthetic_preview"
			point.CompletionUnknown = true
			point.Generation.Kind = "unknown"
			point.Generation.ID, err = backupstore.NewID()
			if err != nil {
				t.Fatal(err)
			}
		}
		point, err = store.Commit(ctx, work.ID, point)
		if err != nil {
			t.Fatal(err)
		}
		previous = point.ID
		if point.State == "normal" {
			st.LatestStore, st.LatestPoint = storeID, point.ID
		}
	}
	if err := a.backupStorage.saveDevice(udid, st); err != nil {
		t.Fatal(err)
	}
	a.configs[udid].History = backupstore.Policy{Enabled: true, Count: 3}
	if err := a.configStore.Put(*a.configs[udid]); err != nil {
		t.Fatal(err)
	}
}

func TestWebUIPreviewHistoryFixture(t *testing.T) {
	a, _, root, _ := sharedDirectoryFixture(t)
	if err := a.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.closeBackupIndex(); a.closeHistoryHTTP(); a.backupStorage.close() })
	for _, id := range []string{"0000000000000000000000000000000000000001", "0000000000000000000000000000000000000003"} {
		a.devices[id] = &device{UDID: id, Name: "模拟测试", IsOnline: false}
		a.configs[id] = a.defaultBackupConfig(id, "模拟测试")
		a.configs[id].BackupDirectory = root
		seedPreviewHistory(t, context.Background(), a, root, id)
	}
	h := a.setupRoutes()
	id := "0000000000000000000000000000000000000001"
	w := historyRequest(t, a, h, "GET", "/api/backup-history/"+id, nil)
	var list struct {
		Points []historyPointView `json:"points"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 || len(list.Points) != 3 {
		t.Fatalf("synthetic history: %d %s (%v)", w.Code, w.Body, err)
	}
	var pinned historyPointView
	unknown := false
	for _, p := range list.Points {
		if p.Pinned {
			pinned = p
		}
		unknown = unknown || p.CompletionUnknown && p.Encryption == "unknown"
	}
	if pinned.ID == "" || !pinned.CanDelete || !unknown {
		t.Fatal("synthetic warning states are missing")
	}
	w = historyRequest(t, a, h, "DELETE", "/api/backup-point/"+pinned.ID+"?udid="+id, map[string]any{"revision": pinned.Revision, "confirm": pinned.ID})
	if w.Code != 200 {
		t.Fatalf("synthetic deletion: %d %s", w.Code, w.Body)
	}
	counts := map[string]int{}
	for _, p := range historyPoints(t, a) {
		counts[p.UDID]++
	}
	if counts[id] != 2 || counts["0000000000000000000000000000000000000003"] != 3 {
		t.Fatalf("synthetic device isolation failed: %v", counts)
	}
}

func TestHistoryFilesSQLiteIntegration(t *testing.T) {
	if os.Getenv("IPHONEBACKUP_TEST_SQLITE3") == "" {
		t.Skip("set IPHONEBACKUP_TEST_SQLITE3 for actual history manifest reads")
	}
	previousSQLite := cmdSQLite3
	cmdSQLite3 = os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	t.Cleanup(func() { cmdSQLite3 = previousSQLite })
	a, _, root, _ := sharedDirectoryFixture(t)
	if err := a.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.closeBackupIndex(); a.closeHistoryHTTP(); a.backupStorage.close() })
	id := "0000000000000000000000000000000000000001"
	a.devices[id] = &device{UDID: id, Name: "合成测试", IsOnline: false}
	a.configs[id] = a.defaultBackupConfig(id, "合成测试")
	a.configs[id].BackupDirectory = root
	seedPreviewHistory(t, context.Background(), a, root, id)
	h := a.setupRoutes()
	var first, latest backupstore.Point
	for _, point := range historyPoints(t, a) {
		if point.Pinned {
			first = point
		} else if point.State == "normal" {
			latest = point
		}
	}
	read := func(point backupstore.Point, query string) historyFilesReply {
		w := historyRequest(t, a, h, "GET", "/api/backup-point/"+point.ID+"/files?udid="+id+query, nil)
		var page historyFilesReply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("real SQLite history page: %d %s", w.Code, w.Body)
		}
		return page
	}
	store, err := a.backupStorage.store(first.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Acquire(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	directory := lease.Directory
	before, err := lease.Root.ReadFile("Manifest.db")
	lease.Close()
	if err != nil {
		t.Fatal(err)
	}
	all := read(first, "")
	if all.Total != 137 || len(all.Entries) != 100 || all.NextOffset != 100 {
		t.Fatalf("real manifest pagination: %+v", all)
	}
	last := read(first, "&offset=100&revision="+all.Revision)
	if last.Total != 137 || len(last.Entries) != 37 || last.NextOffset != 0 {
		t.Fatal("real manifest last page", last)
	}
	photos := read(first, "&category=photos&q=124")
	if photos.Total != 1 || photos.Entries[0].RelativePath != "Media/DCIM/synthetic-124.HEIC" {
		t.Fatal("real category search", photos)
	}
	odd := "Documents/带逗号,引号\"与换行\r\n的文件.txt"
	page := read(first, "&category=documents&q="+url.QueryEscape(odd))
	if page.Total != 1 || page.Entries[0].RelativePath != odd {
		t.Fatal("manifest filename bytes changed", page)
	}
	for _, point := range []backupstore.Point{first, latest} {
		page := read(point, "&category=documents&q="+url.QueryEscape("合成说明"))
		if len(page.Entries) != 1 {
			t.Fatal("missing synthetic document", page)
		}
		path := "/api/backup-point/" + point.ID + "/file?udid=" + id + "&file_id=" + page.Entries[0].FileID + "&revision=" + page.Revision
		w := historyRequest(t, a, h, "GET", path, nil)
		version := 1
		if point.ID == latest.ID {
			version = 2
		}
		expected := fmt.Sprintf("Synthetic history point %d; no phone data.\nDocuments/合成说明.txt\n", version)
		if w.Code != 200 || w.Body.String() != expected {
			t.Fatal("download used a different historical point", w.Code, w.Body)
		}
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Range", "bytes=0-8")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 206 || w.Body.String() != "Synthetic" {
			t.Fatal("single file byte range", w.Code, w.Body)
		}
	}
	after, err := os.ReadFile(filepath.Join(directory, "Manifest.db"))
	if err != nil || string(before) != string(after) {
		t.Fatal("real SQLite browse changed the source", err)
	}
	if used, err := store.InUse(first.ID); used || err != nil {
		t.Fatal("real SQLite read leaked source lease", used, err)
	}
}

func TestWebUIPreview(t *testing.T) {
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_PREVIEW") != "1" {
		t.Skip("interactive synthetic preview only")
	}
	if os.Getenv("IPHONEBACKUP_TEST_SQLITE3") == "" {
		t.Fatal("synthetic file preview requires IPHONEBACKUP_TEST_SQLITE3")
	}
	previousSQLite := cmdSQLite3
	cmdSQLite3 = os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	t.Cleanup(func() { cmdSQLite3 = previousSQLite })
	a, _, root, _ := sharedDirectoryFixture(t)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a.rootCtx = ctx
	a.runtimeConfig.WiFiBackend = wifiBackendNative
	if err := a.prepareNativeDirectories(); err != nil {
		t.Fatal(err)
	}
	a.hub = newEventHub()
	a.runtimeConfig.WiFiPowerAssertion = false
	if err := os.MkdirAll(a.paths.BackupBase, 0700); err != nil {
		t.Fatal(err)
	}
	a.runtimeConfig.LiveMediaTool = filepath.Join(t.TempDir(), "synthetic-idevicemedia")
	if err := os.WriteFile(a.runtimeConfig.LiveMediaTool, []byte("synthetic-only; never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	var syntheticPNG bytes.Buffer
	picture := image.NewRGBA(image.Rect(0, 0, 240, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 240; x++ {
			picture.SetRGBA(x, y, color.RGBA{uint8(x / 2), uint8(y / 3), 110, 255})
		}
	}
	if err := png.Encode(&syntheticPNG, picture); err != nil {
		t.Fatal(err)
	}
	var syntheticHEIC []byte
	if sample := os.Getenv("IPHONEBACKUP_TEST_HEIC_SAMPLE"); sample != "" {
		var err error
		syntheticHEIC, err = os.ReadFile(sample)
		if err != nil || len(syntheticHEIC) == 0 || len(syntheticHEIC) > 32<<20 || !liveMediaSignature("sample.heic", syntheticHEIC[:min(len(syntheticHEIC), 512)]) {
			t.Fatal("invalid local HEIC preview sample", err)
		}
	}
	syntheticMovie, err := os.ReadFile(filepath.Join("testdata", "synthetic-backup-preview.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == a.liveMediaTool() {
			at := -1
			for i, arg := range args {
				if arg == "list" || arg == "stat" || arg == "read" || arg == "apps" || strings.HasPrefix(arg, "app-") || arg == "home-preview" {
					at = i
					break
				}
			}
			if at < 0 {
				return nil, errors.New("missing synthetic operation")
			}
			args = args[at:]
			switch args[0] {
			case "list":
				items := make([]liveMediaItem, 0, 96)
				for i := 0; i < 95; i++ {
					name, size := fmt.Sprintf("synthetic-%03d.png", i), syntheticPNG.Len()
					if i == 0 && len(syntheticHEIC) > 0 {
						name, size = "synthetic-000.heic", len(syntheticHEIC)
					}
					items = append(items, liveMediaItem{Path: "DCIM/100APPLE/" + name, Name: name, Kind: "file", Size: int64(size), Modified: "2026-11-30T01:00:00Z", Media: "photos"})
				}
				items = append(items, liveMediaItem{Path: "DCIM/143APPLE/synthetic.mp4", Name: "synthetic.mp4", Kind: "file", Size: int64(len(syntheticMovie)), Modified: "2026-11-30T01:00:00Z", Media: "videos"})
				return json.Marshal(map[string]any{"items": items, "directories": []liveMediaDirectory{{Path: "DCIM/143APPLE", Name: "143APPLE"}, {Path: "DCIM/100APPLE", Name: "100APPLE"}, {Path: "DCIM/2APPLE", Name: "2APPLE"}}})
			case "apps":
				return []byte(`{"items":[{"id":"com.synthetic.reader","name":"模拟文档"},{"id":"com.synthetic.empty","name":"空文档应用"}]}`), nil
			case "app-list":
				items := []liveAppsItem{}
				if args[1] != "com.synthetic.empty" {
					if args[2] == "" {
						items = append(items, liveAppsItem{Path: "示例文件夹", Name: "示例文件夹", Kind: "directory", Modified: "2026-11-30T01:00:00Z"})
						name := "用于检查手机文件列表的很长文件名_abcdefghijklmnopqrstuvwxyz_0123456789_abcdefghijklmnopqrstuvwxyz_0123456789.json"
						items = append(items, liveAppsItem{Path: name, Name: name, Kind: "file", Size: int64(syntheticPNG.Len()), Modified: "2026-11-30T01:00:00Z"})
					}
					prefix := ""
					if args[2] != "" {
						prefix = args[2] + "/"
					}
					items = append(items, liveAppsItem{Path: prefix + "sample.png", Name: "sample.png", Kind: "file", Size: int64(syntheticPNG.Len()), Modified: "2026-11-30T01:00:00Z"})
				}
				return json.Marshal(map[string]any{"items": items})
			case "app-icon":
				return syntheticPNG.Bytes(), nil
			case "home-preview":
				icon := map[string]any{"displayIdentifier": "com.synthetic.reader"}
				return json.Marshal(map[string]any{"wallpaper": base64.StdEncoding.EncodeToString(syntheticPNG.Bytes()), "screen": nil, "state": []any{[]any{[]any{icon}}, []any{[]any{icon, icon, nil, icon}, []any{icon}}}, "icons": []any{map[string]any{"id": "com.synthetic.reader", "png": base64.StdEncoding.EncodeToString(syntheticPNG.Bytes())}}})
			case "stat", "app-stat", "read", "app-read":
				position := 1
				if strings.HasPrefix(args[0], "app-") {
					position = 2
				}
				payload := syntheticPNG.Bytes()
				if strings.HasSuffix(args[position], ".mp4") {
					payload = syntheticMovie
				} else if strings.HasSuffix(args[position], ".heic") && len(syntheticHEIC) > 0 {
					payload = syntheticHEIC
				}
				metadata := liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "1796000400000000000"}
				if args[0] == "stat" || args[0] == "app-stat" {
					return json.Marshal(map[string]any{"size": metadata.Size, "modified_ns": metadata.ModifiedNS})
				}
				start, e1 := strconv.ParseInt(args[position+1], 10, 64)
				length, e2 := strconv.ParseInt(args[position+2], 10, 64)
				if e1 != nil || e2 != nil || start < 0 || length < 0 || start > metadata.Size || length > metadata.Size-start {
					return nil, errors.New("invalid synthetic read")
				}
				metadata.Length = length
				header, _ := json.Marshal(metadata)
				return append(append(header, '\n'), payload[start:start+length]...), nil
			}
			return nil, errors.New("unsupported synthetic media command")
		}
		if bin == cmdIdevicePair && argsHas(args, "validate") {
			return nil, nil
		}
		if bin == a.wifiSetupTool() && argsHas(args, "enable") {
			a.mu.Lock()
			defer a.mu.Unlock()
			d := a.devices["0000000000000000000000000000000000000001"]
			if d.Details.WiFiEnabled == nil {
				v := false
				d.Details.WiFiEnabled = &v
				return []byte(`{"state":"readback_failed","enabled":null}`), errors.New("synthetic readback failure")
			}
			v := true
			d.Details.WiFiEnabled = &v
			return []byte(`{"state":"enabled","enabled":true}`), nil
		}
		if bin == cmdIdevicebackup2 && (argsHas(args, "encryption") || argsHas(args, "changepw")) {
			id := ""
			for i, arg := range args {
				if arg == "-u" && i+1 < len(args) {
					id = args[i+1]
				}
			}
			a.mu.Lock()
			if d := a.devices[id]; d != nil && argsHas(args, "encryption") {
				if d.Details.OverviewFields == nil {
					d.Details.OverviewFields = map[string]any{}
				}
				d.Details.OverviewFields["WillEncrypt"] = argsHas(args, "on")
			}
			a.mu.Unlock()
			return []byte("Synthetic encryption completed; no phone accessed."), nil
		}
		if bin == cmdIdeviceInfo {
			id := ""
			for i, arg := range args {
				if arg == "-u" && i+1 < len(args) {
					id = args[i+1]
				}
			}
			a.mu.RLock()
			d := a.devices[id]
			name := ""
			if d != nil {
				name = d.Name
			}
			encrypted := d != nil && d.Details.OverviewFields["WillEncrypt"] == true
			a.mu.RUnlock()
			if argsHasPair(args, "-k", "WillEncrypt") {
				return []byte(strconv.FormatBool(encrypted)), nil
			}
			return []byte(fmt.Sprintf(`<plist><dict><key>UniqueDeviceID</key><string>%s</string><key>DeviceName</key><string>%s</string><key>ActivationState</key><string>Activated</string><key>ProductVersion</key><string>18.2</string><key>TotalDiskCapacity</key><integer>256000000000</integer><key>AmountDataAvailable</key><integer>128000000000</integer></dict></plist>`, id, name)), nil
		}
		if bin == cmdIdevicebackup2 && argsHas(args, "--version") {
			return []byte("synthetic idevicebackup2 IOSBACKUP_RESTORE_PRESERVE_V1"), nil
		}
		if bin == cmdIdevicebackup2 && argsHas(args, "restore") {
			return []byte("Synthetic restore completed; no phone accessed."), nil
		}
		return nil, errors.New("synthetic preview: device commands disabled")
	}
	a.runtimeConfig.WebUIDir, _ = filepath.Abs("webui")
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_DEVICE_TRACE") == "1" {
		a.runtimeConfig.WebUIDir = filepath.Clean(filepath.Join(a.runtimeConfig.WebUIDir, "../../../../../shared/webui"))
	}
	a.webUI = nil // sharedDirectoryFixture already loaded its own asset directory.
	a.runtimeConfig.AuthEnabled = false
	a.authManager = newBootstrapAuthManager(a.runtimeConfig)
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	store, err := newAESSecretStore(testKey32(), tempSecretsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	a.secretStore = store
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_AUTH") == "1" {
		a.authManager = testAuthManager("preview-password")
	}
	// 与 NAS 上一致的登录方式：默认不用登录，在系统设置里开启后才需要。
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_ACCOUNT") == "1" {
		a.runtimeConfig.AuthEnabled = true
		a.authManager = newAccountTestManager(t, filepath.Join(t.TempDir(), "var", "account.json"))
	}
	// 假装有一台手机正在被还原，用来查看“添加设备”“连接 USB”此时的提示。
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_RESTORE_BUSY") == "1" {
		a.restoreTargets["SYNTHETIC-RESTORE-TARGET"] = true
	}
	// 让合成还原在“还原手机”阶段停一分半，每秒报告一次已写入的字节数，用来查看进度条、平均速度和预计时间。
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_RESTORE_SLOW") == "1" {
		a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, bin string, args, env []string, stdout, stderr io.Writer) error {
			if at := slices.Index(args, "restore"); bin == cmdIdevicebackup2 && at >= 0 && at+1 < len(args) {
				var total int64
				_ = filepath.WalkDir(args[at+1], func(_ string, entry os.DirEntry, err error) error {
					if err != nil {
						return nil
					}
					if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
						total += info.Size()
					}
					return nil
				})
				for step := int64(1); step <= 90; step++ {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(time.Second):
					}
					fmt.Fprintf(stderr, "IOSBK_TRANSFER 1 0 %d 0 %d\n", total*step/100, step)
				}
			}
			out, err := a.cmdRunner(ctx, bin, args, env)
			_, _ = stdout.Write(out)
			return err
		})
	}
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_NOTIFICATIONS") == "1" {
		addresses, err := net.InterfaceAddrs()
		if err != nil {
			t.Fatal(err)
		}
		var host netip.Addr
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
				host = prefix.Addr()
				break
			}
		}
		if !host.IsValid() {
			t.Fatal("notification preview requires a local private IPv4 interface")
		}
		listener, err := net.Listen("tcp", net.JoinHostPort(host.String(), "0"))
		if err != nil {
			t.Fatal(err)
		}
		receiver := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			status := http.StatusNoContent
			if r.URL.Path == "/fail" {
				status = http.StatusServiceUnavailable
			}
			t.Logf("synthetic notification received: method=%s path=%s status=%d", r.Method, r.URL.Path, status)
			w.WriteHeader(status)
		}))
		receiver.Listener.Close()
		receiver.Listener = listener
		receiver.Start()
		t.Cleanup(receiver.Close)
		a.runtimeConfig.WebhookAllowCIDRs = []netip.Prefix{netip.PrefixFrom(host, 32)}
		a.notificationConfigStore = newNotificationConfigStore(a.paths.NotificationConfigFile, store)
		t.Cleanup(func() {
			if manager := a.notificationManagerSnapshot(); manager != nil {
				manager.Close()
			}
		})
		t.Log("Synthetic notification receiver: " + receiver.URL + "/ok and /fail")
	}
	for _, item := range []struct {
		id, name, connection, product string
		online                        bool
	}{
		{"0000000000000000000000000000000000000001", "测试 iPhone", "usb", "iPhone16,1", true},
		{"0000000000000000000000000000000000000002", "测试 iPad", "wifi", "iPad14,3", true},
		{"0000000000000000000000000000000000000003", "离线测试设备", "usb", "iPhone15,2", false},
	} {
		a.devices[item.id] = &device{UDID: item.id, Name: "模拟 · " + item.name, DeviceType: item.product, Connection: item.connection, IsOnline: item.online, BatteryLevel: 86, IsCharging: true}
		a.deviceOperationStates[item.id] = deviceOperationState{PairingState: pairingStatePaired}
		if item.id == "0000000000000000000000000000000000000001" {
			total, available := int64(256000000000), int64(128000000000)
			a.devices[item.id].BatteryKnown, a.devices[item.id].ChargingKnown = true, true
			a.devices[item.id].Details = deviceDetails{ProductVersion: "18.1", BuildVersion: "22B83", ModelNumber: "DEMO", HardwareModel: "DEMO-BOARD", SerialNumber: "SYNTHETIC-SERIAL", StorageTotal: &total, StorageAvailable: &available,
				OverviewFields: map[string]any{"ActivationState": "Activated", "DeviceClass": "iPhone", "Language": "zh-Hans", "Locale": "zh_CN", "RegionInfo": "CH/A", "TimeZone": "Asia/Shanghai", "CPUArchitecture": "arm64e", "WillEncrypt": false, "CloudBackupEnabled": false, "BoardId": int64(0), "UniqueChipID": "18446744073709551615"}}
		}
		a.configs[item.id] = a.defaultBackupConfig(item.id, item.name)
		a.configs[item.id].BackupDirectory = root
		a.configs[item.id].RestoreEnabled = true
		a.configs[item.id].RegistrationState = registrationRegistered
	}
	for backend := range a.connectionServices {
		a.connectionServices[backend].health = "healthy"
		a.connectionServices[backend].phase = "idle"
	}
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_DEVICE_TRACE") == "1" {
		d := a.devices["0000000000000000000000000000000000000001"]
		for range 3 {
			a.beginDeviceCall(d, "", cmdIdeviceInfo, []string{"-u", d.UDID, "-k", "DeviceName"}, nil, "device_information").finishOutput([]byte("DeviceName: 模拟测试 iPhone\nHostID: SYNTHETIC-PRIVATE\n"), nil, nil)
		}
		failed := a.beginDeviceCall(d, "", cmdIdevicePair, []string{"-u", d.UDID, "validate"}, nil, "pairing_check")
		_, _ = failed.stderr.Write([]byte("ERROR: Could not connect to lockdownd (synthetic preview)\n"))
		failed.finish(errors.New("合成错误：手机服务未响应"), nil)
		a.beginDeviceCall(nil, "", cmdNetmuxd, []string{"--disable-usb"}, nil, "connection_service")
	}
	if err := a.recoverBackupStorage(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.closeBackupIndex(); a.closeHistoryHTTP(); a.backupStorage.close() })
	for _, id := range []string{"0000000000000000000000000000000000000001", "0000000000000000000000000000000000000003"} {
		seedPreviewHistory(t, ctx, a, root, id)
	}
	current := filepath.Join(root, "0000000000000000000000000000000000000002")
	writeHistoryBackup(t, current, "finished", "synthetic current backup; no phone data")
	writePreviewHistoryFiles(t, ctx, current, os.Getenv("IPHONEBACKUP_TEST_SQLITE3"), 4)
	jobs, err := openBackupJobStore(a.paths.BackupJobsDir, a.nowTime, defaultBackupJobLimits(), a.broadcastStatus)
	if err != nil {
		t.Fatal(err)
	}
	a.backupJobRecords = jobs
	t.Cleanup(func() { jobs.close(context.Background()) })
	if os.Getenv("IPHONEBACKUP_TEST_WEBUI_TRANSFER") == "1" {
		a.runtimeConfig.StorageConfigFile = filepath.Join(t.TempDir(), "storage.json")
		a.backupJobs = make(map[string]*backupJob)
		at := a.nowTime()
		for i, state := range []string{backupStateSucceeded, backupStateFailed, backupStateRunning} {
			job := &backupJobSeed{ID: fmt.Sprintf("bkp-%012x", i+1), UDID: "0000000000000000000000000000000000000001", DeviceName: "模拟 · 测试 iPhone", Transport: "usb", Source: "manual", Operation: "backup", RequestedMode: "auto", StartedAt: at.Add(-time.Duration(10-i) * time.Minute)}
			if state == backupStateRunning {
				job.UDID, job.DeviceName = "0000000000000000000000000000000000000002", "模拟 · 测试 iPad"
			}
			jobs.start(job)
			for step := 0; step < 4; step++ {
				jobs.activity(job.ID, backupProgressUpdate{Phase: "receiving", OverallPercent: float64Ptr(float64(step * 15)), CurrentBytes: int64Ptr(int64(step) * 100000000), Transfer: &backupTransferProgress{ReceivedBytes: int64(step) * 1500000000, SentBytes: 32000, ReceivedFiles: int64(step) * 400, SentFiles: 2}}, job.StartedAt.Add(time.Duration(step)*5*time.Second))
			}
			if state == backupStateRunning {
				a.backupJobs[job.UDID] = &backupJob{id: job.ID}
				a.backupInProgress[job.UDID] = true
				a.startBackupProgress(job.UDID, job.StartedAt)
				a.applyBackupProgressUpdate(job.UDID, backupProgressUpdate{Phase: "receiving", OverallPercent: float64Ptr(45), CurrentBytes: int64Ptr(300000000), CurrentTotalBytes: int64Ptr(600000000), Transfer: &backupTransferProgress{ReceivedBytes: 4500000000, SentBytes: 32000, ReceivedFiles: 1200, SentFiles: 2}}, at, job.ID)
				jobs.transition(job.ID, backupStateRunning)
			} else {
				code := ""
				if state == backupStateFailed {
					code = "device_disconnected"
				}
				jobs.finish(job.ID, state, code, job.StartedAt.Add(time.Minute))
			}
		}
	}
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", "sleep 12; printf 'synthetic preview: no phone connected\\n'; exit 1")
	}
	// Optional stand-ins: <dir>/ports replaces the NAS USB ports, and while <dir>/service-off
	// exists the synthetic USB service stops answering.
	usbServiceOff := ""
	if control := os.Getenv("IPHONEBACKUP_TEST_WEBUI_USB_CONTROL"); control != "" {
		previousPorts := usbSysfsDevices
		usbSysfsDevices = filepath.Join(control, "ports")
		t.Cleanup(func() { usbSysfsDevices = previousPorts })
		usbServiceOff = filepath.Join(control, "service-off")
	}
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		status := usbDiscoveryStatus{Protocol: 1, RetainedDevices: 1, USBRunning: true}
		for {
			if usbServiceOff != "" {
				if _, err := os.Stat(usbServiceOff); err == nil {
					_ = os.Remove(filepath.Join(a.paths.RuntimeDir, "usb-discovery.status"))
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
					continue
				}
			}
			data, err := os.ReadFile(filepath.Join(a.paths.RuntimeDir, "usb-discovery.request"))
			parts := strings.Fields(string(data))
			if err == nil && len(parts) == 2 {
				deadline, e := strconv.ParseInt(parts[0], 10, 64)
				if e == nil && discoveryTokenValid(parts[1]) {
					status.Token, status.ExpiresAt = parts[1], deadline
				}
			}
			status.UpdatedAt = time.Now().Unix()
			status.Requested = status.ExpiresAt > status.UpdatedAt
			status.Active = status.Requested
			payload, _ := json.Marshal(status)
			_ = writeFileAtomic(filepath.Join(a.paths.RuntimeDir, "usb-discovery.status"), payload, 0755)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	previewVolumes := map[string]*shareVolume{
		root: {ID: "synthetic-ssd", Name: "模拟固态卷", Disks: []string{"Synthetic SSD"}, MediaType: "ssd", TotalBytes: 500 << 30, FreeBytes: 200 << 30},
	}
	shareConfig, err := os.ReadFile(a.runtimeConfig.ShareConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, volume := range []shareVolume{
		{ID: "synthetic-hdd", Name: "模拟机械卷", Disks: []string{"Synthetic HDD ×2"}, MediaType: "hdd", TotalBytes: 8 << 40, FreeBytes: 3 << 40},
		{ID: "synthetic-mixed", Name: "模拟混合卷", Disks: []string{"Synthetic SSD", "Synthetic HDD"}, MediaType: "mixed", TotalBytes: 2 << 40, FreeBytes: 1 << 40},
		{ID: "synthetic-unknown", Name: "模拟未知介质卷", Disks: []string{"Synthetic disk"}},
	} {
		directory := t.TempDir()
		previewVolumes[directory] = &volume
		shareConfig = append(shareConfig, []byte(fmt.Sprintf("[%s]\npath = %s\n", volume.Name, directory))...)
	}
	if err := os.WriteFile(a.runtimeConfig.ShareConfigFile, shareConfig, 0600); err != nil {
		t.Fatal(err)
	}
	routes := a.setupRoutes()
	for _, asset := range []string{"js/history.js", "css/history.css", "js/more.js", "css/app.css", "js/native-api.js"} {
		expected, err := os.ReadFile(filepath.Join(a.runtimeConfig.WebUIDir, asset))
		if err != nil {
			t.Fatal(err)
		}
		reply := httptest.NewRecorder()
		routes.ServeHTTP(reply, httptest.NewRequest(http.MethodGet, "/static/"+asset, nil))
		if reply.Code != http.StatusOK || !bytes.Equal(reply.Body.Bytes(), expected) {
			t.Fatalf("preview asset does not match configured WebUI: %s (%d)", asset, reply.Code)
		}
	}
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/directories" || r.URL.Query().Get("path") != "" {
			routes.ServeHTTP(w, r)
			return
		}
		reply := httptest.NewRecorder()
		routes.ServeHTTP(reply, r)
		for key, values := range reply.Header() {
			w.Header()[key] = values
		}
		if reply.Code != http.StatusOK {
			w.WriteHeader(reply.Code)
			_, _ = w.Write(reply.Body.Bytes())
			return
		}
		var body struct {
			Path        string            `json:"path"`
			Parent      string            `json:"parent"`
			Directories []sharedDirectory `json:"directories"`
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil {
			http.Error(w, "invalid synthetic directories", http.StatusInternalServerError)
			return
		}
		for i := range body.Directories {
			body.Directories[i].Volume = previewVolumes[body.Directories[i].Path]
		}
		writeJSON(w, http.StatusOK, body)
	})
	if control := os.Getenv("IPHONEBACKUP_TEST_WEBUI_DEVICE_STATE"); control != "" {
		routes := h
		h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/status" {
				var state struct {
					Online       bool   `json:"online"`
					Connection   string `json:"connection"`
					StartupState string `json:"startup_state"`
				}
				data, err := os.ReadFile(control)
				if err != nil || json.Unmarshal(data, &state) != nil || (state.Connection != "usb" && state.Connection != "wifi") {
					http.Error(w, "invalid synthetic device state", http.StatusInternalServerError)
					return
				}
				a.mu.Lock()
				d := a.devices["0000000000000000000000000000000000000001"]
				d.IsOnline, d.Connection = state.Online, state.Connection
				a.startupState = state.StartupState
				a.mu.Unlock()
			}
			routes.ServeHTTP(w, r)
		})
	}
	addr := "127.0.0.1:18789"
	if port := os.Getenv("IPHONEBACKUP_TEST_WEBUI_PREVIEW_PORT"); port != "" {
		addr = "127.0.0.1:" + port
	}
	server := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	t.Cleanup(func() { server.Close() })
	t.Log("Synthetic preview listening on loopback " + addr + "; no device discovery or scheduler started")
	select {
	case err := <-done:
		if err != http.ErrServerClosed {
			t.Fatal(err)
		}
	case <-ctx.Done():
	case <-time.After(45 * time.Minute):
	}
}
