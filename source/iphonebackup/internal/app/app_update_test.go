package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iphonebackup/internal/update"
)

const (
	appUpdateTestCSRFToken    = "app-update-test-token"
	appUpdateTestManifestPath = "/iranee/qnap-iphone-backup/main/version.json"
	appUpdateTestPackagePath  = "/iranee/qnap-iphone-backup/releases/download/v1.228/hot.tar.gz"
)

// appUpdateFixture 是临时目录里的假应用根加一台本机 TLS 假服务器。
type appUpdateFixture struct {
	t       *testing.T
	app     *application
	handler http.Handler
	root    string
	server  *httptest.Server

	mu             sync.Mutex
	manifestStatus int
	manifestBody   []byte
	packageStatus  int
	packageBody    []byte
	beforePackage  func()

	manifestRequests atomic.Int64
	packageRequests  atomic.Int64
	restarts         atomic.Int64
	clockOffset      atomic.Int64
}

func appUpdateTestELF(t *testing.T) []byte {
	t.Helper()
	header := elf.Header64{
		Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
		Ehsize: 64, Phentsize: 56, Shentsize: 64,
	}
	copy(header.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	var out bytes.Buffer
	if err := binary.Write(&out, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func appUpdateWebUIFiles(version string) map[string]string {
	files := map[string]string{
		"ui-messages.json": `{"en":{"login.title":"Sign in"},"zh-CN":{"login.title":"登录"}}`,
		"app-version.json": `{"version":"` + version + `"}`,
		"css/app.css":      "body { color: black; }\n",
		"js/app.js":        "window.version = '" + version + "';\n",
		"images/logo.svg":  `<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
	}
	for _, name := range []string{"next.html", "login.html", "onboarding.html", "notifications.html"} {
		files[name] = "template " + name + " " + version
	}
	return files
}

// appUpdateTestPackage 生成热更新包；program 非空时带上 bin/iphonebackup，link 为真时混入一个符号链接。
func appUpdateTestPackage(t *testing.T, webui map[string]string, program []byte, link bool) []byte {
	t.Helper()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	writer := tar.NewWriter(compressed)
	names := make([]string, 0, len(webui))
	for name := range webui {
		names = append(names, name)
	}
	sort.Strings(names)
	write := func(header *tar.Header, body []byte) {
		header.Size = int64(len(body))
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		write(&tar.Header{Name: "webui/" + name, Mode: 0o644, Typeflag: tar.TypeReg}, []byte(webui[name]))
	}
	if program != nil {
		write(&tar.Header{Name: "bin/iphonebackup", Mode: 0o755, Typeflag: tar.TypeReg}, program)
	}
	if link {
		write(&tar.Header{Name: "webui/js/link.js", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, nil)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func newAppUpdateFixture(t *testing.T) *appUpdateFixture {
	t.Helper()
	fixture := &appUpdateFixture{t: t, root: t.TempDir(), manifestStatus: http.StatusOK, packageStatus: http.StatusOK}
	for name, content := range appUpdateWebUIFiles("1.227") {
		fixture.writeFile(filepath.Join("webui", filepath.FromSlash(name)), content, 0o644)
	}
	fixture.writeFile(filepath.Join("bin", "iphonebackup"), "old program", 0o755)
	if err := os.MkdirAll(filepath.Join(fixture.root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}

	fixture.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case appUpdateTestManifestPath:
			fixture.manifestRequests.Add(1)
			fixture.mu.Lock()
			status, body := fixture.manifestStatus, fixture.manifestBody
			fixture.mu.Unlock()
			w.WriteHeader(status)
			_, _ = w.Write(body)
		case appUpdateTestPackagePath:
			fixture.packageRequests.Add(1)
			fixture.mu.Lock()
			status, body, before := fixture.packageStatus, fixture.packageBody, fixture.beforePackage
			fixture.mu.Unlock()
			if before != nil {
				before()
			}
			w.WriteHeader(status)
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fixture.server.Close)
	parsed, err := url.Parse(fixture.server.URL)
	if err != nil {
		t.Fatal(err)
	}

	cfg := defaultRuntimeConfig()
	cfg.WebUIDir = filepath.Join(fixture.root, "webui")
	cfg.ConfigsRoot = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	app := newApplicationWithRuntime(ctx, cfg)
	app.csrfManager = &csrfManager{token: appUpdateTestCSRFToken}
	base := time.Now()
	app.now = func() time.Time { return base.Add(time.Duration(fixture.clockOffset.Load())) }
	app.requestRestart = func() { fixture.restarts.Add(1) }
	app.appUpdate.config = update.Config{
		ManifestURL:   fixture.server.URL + appUpdateTestManifestPath,
		ReleasePrefix: fixture.server.URL + "/iranee/qnap-iphone-backup/releases/",
		AllowedHosts:  []string{parsed.Host},
		Client:        fixture.server.Client(),
	}
	app.appUpdate.requestIdleWait = 30 * time.Millisecond
	app.appUpdate.installIdleWait = 30 * time.Millisecond
	fixture.app = app
	fixture.handler = app.setupRoutes()
	fixture.setPackage(appUpdateTestPackage(t, appUpdateWebUIFiles("1.228"), nil, false), "1.227", true)
	return fixture
}

func (f *appUpdateFixture) writeFile(relative, content string, mode os.FileMode) {
	f.t.Helper()
	path := filepath.Join(f.root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *appUpdateFixture) readFile(relative string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, relative))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

// setPackage 设置服务器上的热更新包，并让清单指向它；hot 为假时清单不含 hot_update。
func (f *appUpdateFixture) setPackage(archive []byte, from string, hot bool) {
	f.t.Helper()
	sum := sha256.Sum256(archive)
	prefix := f.server.URL + "/iranee/qnap-iphone-backup/releases/"
	fields := map[string]any{
		"version":       "1.228",
		"published_at":  "2026-12-10T12:00:00Z",
		"release_url":   prefix + "tag/v1.228",
		"release_notes": "修复若干问题\n新增在线更新",
		"downloads":     map[string]any{"x86_64": prefix + "download/v1.228/iPhoneBackup_1.228_x86_64.qpkg"},
	}
	if hot {
		fields["hot_update"] = map[string]any{"x86_64": map[string]any{
			"url":    f.server.URL + appUpdateTestPackagePath,
			"sha256": hex.EncodeToString(sum[:]),
			"size":   len(archive),
			"from":   from,
		}}
	}
	manifest, err := json.Marshal(fields)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.manifestBody, f.packageBody = manifest, archive
	f.mu.Unlock()
}

func (f *appUpdateFixture) request(method, path string, csrf bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if csrf {
		req.Header.Set(csrfHeader, appUpdateTestCSRFToken)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, req)
	return rr
}

func (f *appUpdateFixture) status(method, path string) appUpdateStatus {
	f.t.Helper()
	rr := f.request(method, path, method != http.MethodGet)
	if rr.Code != http.StatusOK {
		f.t.Fatalf("%s %s status = %d body = %s", method, path, rr.Code, rr.Body.String())
	}
	var status appUpdateStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &status); err != nil {
		f.t.Fatalf("%s %s body = %s: %v", method, path, rr.Body.String(), err)
	}
	return status
}

func (f *appUpdateFixture) check() appUpdateStatus {
	f.t.Helper()
	return f.status(http.MethodPost, "/api/app-update/check")
}

func (f *appUpdateFixture) apply() appUpdateStatus {
	f.t.Helper()
	return f.status(http.MethodPost, "/api/app-update/apply")
}

// waitFor 轮询 GET，直到 done 认可返回的状态。
func (f *appUpdateFixture) waitFor(description string, done func(appUpdateStatus) bool) appUpdateStatus {
	f.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		status := f.status(http.MethodGet, "/api/app-update")
		if done(status) {
			return status
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %s; last status = %+v", description, status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *appUpdateFixture) waitSettled() appUpdateStatus {
	f.t.Helper()
	return f.waitFor("the update flow to settle", func(status appUpdateStatus) bool {
		return status.State == appUpdateStateRestarting || status.State == appUpdateStateFailed || status.State == appUpdateStateIdle
	})
}

// waitRestartRequested 等待重启请求：状态先变为 restarting，随后才调用重启函数。
func (f *appUpdateFixture) waitRestartRequested() {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.restarts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := f.restarts.Load(); got != 1 {
		f.t.Fatalf("restart requested %d times, want 1", got)
	}
}

func (f *appUpdateFixture) assertInstalledUnchanged() {
	f.t.Helper()
	if got := f.readFile(filepath.Join("webui", "app-version.json")); got != `{"version":"1.227"}` {
		f.t.Fatalf("webui/app-version.json = %q, want the installed copy", got)
	}
	if got := f.readFile(filepath.Join("bin", "iphonebackup")); got != "old program" {
		f.t.Fatalf("bin/iphonebackup = %q, want the installed copy", got)
	}
	if got := f.restarts.Load(); got != 0 {
		f.t.Fatalf("restart requested %d times", got)
	}
}

func useAppUpdateExecutable(t *testing.T, path string) {
	t.Helper()
	previousPath, previousErr := processExecutablePath, processExecutableErr
	processExecutablePath, processExecutableErr = path, nil
	t.Cleanup(func() { processExecutablePath, processExecutableErr = previousPath, previousErr })
}

func TestAppUpdateInitialStatusStartsBackgroundCheck(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	rr := fixture.request(http.MethodGet, "/api/app-update", false)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status = %d headers = %v", rr.Code, rr.Header())
	}
	var fields map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	if got, want := strings.Join(names, ","), "available,checkedAt,current,error,hot,latest,notes,packageUrl,publishedAt,releaseUrl,state"; got != want {
		t.Fatalf("response fields = %s, want %s", got, want)
	}
	for name, want := range map[string]any{
		"current": "1.227", "latest": "", "available": false, "hot": false, "checkedAt": "", "publishedAt": "",
		"notes": "", "releaseUrl": "", "packageUrl": "", "state": appUpdateStateChecking, "error": "",
	} {
		if fields[name] != want {
			t.Errorf("initial %s = %#v, want %#v", name, fields[name], want)
		}
	}

	status := fixture.waitFor("the background check", func(status appUpdateStatus) bool { return status.State == appUpdateStateIdle })
	prefix := fixture.server.URL + "/iranee/qnap-iphone-backup/releases/"
	want := appUpdateStatus{
		Current: "1.227", Latest: "1.228", Available: true, Hot: true, CheckedAt: status.CheckedAt,
		PublishedAt: "2026-12-10T12:00:00Z", Notes: "修复若干问题\n新增在线更新", ReleaseURL: prefix + "tag/v1.228",
		PackageURL: prefix + "download/v1.228/iPhoneBackup_1.228_x86_64.qpkg", State: appUpdateStateIdle,
	}
	if status != want {
		t.Fatalf("status = %+v, want %+v", status, want)
	}
	if checked, err := time.Parse(time.RFC3339, status.CheckedAt); err != nil || !strings.HasSuffix(status.CheckedAt, "Z") || time.Since(checked) > time.Minute {
		t.Fatalf("checkedAt = %q, %v", status.CheckedAt, err)
	}
	for i := 0; i < 3; i++ {
		fixture.status(http.MethodGet, "/api/app-update")
	}
	if got := fixture.manifestRequests.Load(); got != 1 {
		t.Fatalf("manifest requests = %d, want 1 while the result is fresh", got)
	}

	// 超过 24 小时后再次自动检测。
	fixture.clockOffset.Store(int64(appUpdateCheckInterval + time.Minute))
	if status := fixture.status(http.MethodGet, "/api/app-update"); status.State != appUpdateStateChecking || status.Latest != "1.228" {
		t.Fatalf("stale status = %+v, want a background check that keeps the cached result", status)
	}
	fixture.waitFor("the second background check", func(status appUpdateStatus) bool { return status.State == appUpdateStateIdle })
	if got := fixture.manifestRequests.Load(); got != 2 {
		t.Fatalf("manifest requests = %d, want 2 after the result went stale", got)
	}
}

func TestAppUpdateBackgroundCheckFailureIsNotRetriedOnEveryRequest(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	fixture.mu.Lock()
	fixture.manifestStatus = http.StatusServiceUnavailable
	fixture.mu.Unlock()
	fixture.status(http.MethodGet, "/api/app-update")
	status := fixture.waitFor("the failed background check", func(status appUpdateStatus) bool { return status.State == appUpdateStateFailed })
	if status.Error != appUpdateErrorNetwork || status.Latest != "" || status.CheckedAt != "" {
		t.Fatalf("status = %+v", status)
	}
	for i := 0; i < 3; i++ {
		fixture.status(http.MethodGet, "/api/app-update")
	}
	if got := fixture.manifestRequests.Load(); got != 1 {
		t.Fatalf("manifest requests = %d, want 1 inside the retry interval", got)
	}
	fixture.mu.Lock()
	fixture.manifestStatus = http.StatusOK
	fixture.mu.Unlock()
	fixture.clockOffset.Store(int64(appUpdateRetryInterval + time.Second))
	fixture.status(http.MethodGet, "/api/app-update")
	status = fixture.waitFor("the retried background check", func(status appUpdateStatus) bool { return status.State == appUpdateStateIdle })
	if status.Latest != "1.228" || status.Error != "" || fixture.manifestRequests.Load() != 2 {
		t.Fatalf("status = %+v after %d manifest requests", status, fixture.manifestRequests.Load())
	}
}

func TestAppUpdateCheckSucceeds(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	status := fixture.check()
	if status.State != appUpdateStateIdle || status.Error != "" || status.Current != "1.227" || status.Latest != "1.228" || !status.Available || !status.Hot || status.CheckedAt == "" {
		t.Fatalf("status = %+v", status)
	}
	if got := fixture.manifestRequests.Load(); got != 1 {
		t.Fatalf("manifest requests = %d", got)
	}
	if cached := fixture.status(http.MethodGet, "/api/app-update"); cached != status {
		t.Fatalf("cached status = %+v, want %+v", cached, status)
	}
	if got := fixture.manifestRequests.Load(); got != 1 {
		t.Fatalf("GET after a fresh check fetched the manifest again (%d requests)", got)
	}
	fixture.assertInstalledUnchanged()
}

func TestAppUpdateCheckNetworkFailureKeepsPreviousResult(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	first := fixture.check()
	for _, code := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		fixture.mu.Lock()
		fixture.manifestStatus = code
		fixture.mu.Unlock()
		status := fixture.check()
		if status.State != appUpdateStateFailed || status.Error != appUpdateErrorNetwork {
			t.Fatalf("HTTP %d status = %+v", code, status)
		}
		if status.Latest != "1.228" || !status.Available || !status.Hot || status.Notes != first.Notes || status.CheckedAt != first.CheckedAt ||
			status.ReleaseURL != first.ReleaseURL || status.PackageURL != first.PackageURL || status.PublishedAt != first.PublishedAt {
			t.Fatalf("HTTP %d dropped the previous result: %+v", code, status)
		}
	}
	fixture.server.Close()
	if status := fixture.check(); status.State != appUpdateStateFailed || status.Error != appUpdateErrorNetwork || status.Latest != "1.228" {
		t.Fatalf("unreachable server status = %+v", status)
	}
}

func TestAppUpdateCheckNetworkFailureWithoutPreviousResult(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	fixture.server.Close()
	status := fixture.check()
	want := appUpdateStatus{Current: "1.227", State: appUpdateStateFailed, Error: appUpdateErrorNetwork}
	if status != want {
		t.Fatalf("status = %+v, want %+v", status, want)
	}
}

func TestAppUpdateCheckRejectsInvalidManifest(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	for name, body := range map[string]string{
		"not json":        "<html>not a manifest</html>",
		"bad version":     `{"version":"latest"}`,
		"foreign release": `{"version":"1.228","release_url":"https://example.com/releases/tag/v1.228"}`,
		"foreign package": `{"version":"1.228","downloads":{"x86_64":"https://github.com/iranee/qnap-iphone-backup/releases/download/v1.228/a.qpkg"}}`,
	} {
		fixture.mu.Lock()
		fixture.manifestBody = []byte(body)
		fixture.mu.Unlock()
		status := fixture.check()
		if status.State != appUpdateStateFailed || status.Error != appUpdateErrorInvalid || status.Latest != "" || status.Available {
			t.Fatalf("%s: status = %+v", name, status)
		}
	}
	fixture.setPackage(appUpdateTestPackage(t, appUpdateWebUIFiles("1.228"), nil, false), "1.227", true)
	if status := fixture.check(); status.State != appUpdateStateIdle || status.Error != "" || status.Latest != "1.228" {
		t.Fatalf("status after a valid manifest = %+v", status)
	}
}

func TestAppUpdateAvailableAndHot(t *testing.T) {
	archive := appUpdateTestPackage(t, appUpdateWebUIFiles("1.228"), nil, false)
	tests := []struct {
		name      string
		installed string
		from      string
		hot       bool
		current   string
		available bool
		wantHot   bool
	}{
		{"older version inside the hot range", `{"version":"1.227"}`, "1.227", true, "1.227", true, true},
		{"patch version inside the hot range", `{"version":"1.227.2"}`, "1.227", true, "1.227.2", true, true},
		{"older version below from", `{"version":"1.226"}`, "1.227", true, "1.226", true, false},
		{"manifest without hot update", `{"version":"1.227"}`, "1.227", false, "1.227", true, false},
		{"already current", `{"version":"1.228"}`, "1.227", true, "1.228", false, true},
		{"installed version is newer", `{"version":"1.229"}`, "1.227", true, "1.229", false, true},
		{"installed version unreadable", `not json`, "1.227", true, "", true, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAppUpdateFixture(t)
			fixture.writeFile(filepath.Join("webui", "app-version.json"), test.installed, 0o644)
			fixture.setPackage(archive, test.from, test.hot)
			status := fixture.check()
			if status.Current != test.current || status.Latest != "1.228" || status.Available != test.available || status.Hot != test.wantHot || status.Error != "" {
				t.Fatalf("status = %+v", status)
			}
			if applied := fixture.apply(); test.available && test.wantHot {
				if applied.Error != "" || applied.State != appUpdateStateDownloading {
					t.Fatalf("apply status = %+v", applied)
				}
				fixture.waitFor("the restart request", func(status appUpdateStatus) bool { return status.State == appUpdateStateRestarting })
			} else if applied.Error != appUpdateErrorPackageRequired || applied.State != appUpdateStateIdle || fixture.packageRequests.Load() != 0 {
				t.Fatalf("apply status = %+v after %d package requests", applied, fixture.packageRequests.Load())
			}
		})
	}
}

func TestAppUpdateApplyWithoutHotUpdateRequiresPackage(t *testing.T) {
	t.Run("never checked", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		// 先让自动检测失败，保证缓存里确实没有结果。
		fixture.server.Close()
		fixture.check()
		status := fixture.apply()
		if status.Error != appUpdateErrorPackageRequired || status.Latest != "" {
			t.Fatalf("status = %+v", status)
		}
		fixture.assertInstalledUnchanged()
	})
	t.Run("manifest without hot update", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.setPackage(nil, "1.227", false)
		fixture.check()
		status := fixture.apply()
		if status.Error != appUpdateErrorPackageRequired || status.State != appUpdateStateIdle || !status.Available || status.Hot || status.PackageURL == "" {
			t.Fatalf("status = %+v", status)
		}
		if cached := fixture.status(http.MethodGet, "/api/app-update"); cached.Error != "" || cached.State != appUpdateStateIdle {
			t.Fatalf("the rejection was stored in the cached status: %+v", cached)
		}
		if fixture.packageRequests.Load() != 0 {
			t.Fatal("a rejected apply downloaded the package")
		}
		fixture.assertInstalledUnchanged()
	})
	t.Run("hot update withdrawn after the check", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.check()
		fixture.setPackage(nil, "1.227", false)
		if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
			t.Fatalf("apply status = %+v", status)
		}
		status := fixture.waitSettled()
		if status.State != appUpdateStateFailed || status.Error != appUpdateErrorPackageRequired || status.Hot {
			t.Fatalf("status = %+v", status)
		}
		fixture.assertInstalledUnchanged()
	})
	t.Run("webui directory is not an absolute application path", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		for _, directory := range []string{"webui", filepath.Join("relative", "webui"), filepath.Join(fixture.root, "site")} {
			fixture.app.runtimeConfig.WebUIDir = directory
			if root, ok := fixture.app.appUpdateRoot(); ok {
				t.Fatalf("appUpdateRoot(%q) = %q, want a refusal", directory, root)
			}
		}
		fixture.app.runtimeConfig.WebUIDir = filepath.Join(fixture.root, "webui")
		if root, ok := fixture.app.appUpdateRoot(); !ok || root != fixture.root {
			t.Fatalf("appUpdateRoot = %q, %v", root, ok)
		}
	})
	t.Run("restart is unavailable", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.check()
		fixture.app.requestRestart = nil
		if status := fixture.apply(); status.Error != appUpdateErrorFailed || status.State != appUpdateStateIdle {
			t.Fatalf("status = %+v", status)
		}
		if fixture.packageRequests.Load() != 0 {
			t.Fatal("apply downloaded a package it could not finish installing")
		}
	})
}

func TestAppUpdateApplyRejectedWhileBusy(t *testing.T) {
	tests := []struct {
		name string
		mark func(*application)
	}{
		{"backup or other exclusive operation", func(app *application) { app.backupInProgress["device"] = true }},
		{"backup condition check", func(app *application) { app.checkInProgress["device"] = true }},
		{"backup transfer", func(app *application) {
			app.backupTransfers = map[string]*backupTransferRun{"device": nil}
		}},
		{"pairing", func(app *application) { app.pairingInProgress = map[string]bool{"device": true} }},
		{"history review", func(app *application) { app.historyReviewInProgress = map[string]bool{"device": true} }},
		{"live media browsing", func(app *application) { app.liveMediaReaders = map[string]int{"device": 1} }},
		{"network registration", func(app *application) { app.networkRegistrations = map[string]bool{"device": true} }},
		{"connection mode change", func(app *application) { app.connectionModeChanging = map[string]bool{"device": true} }},
		{"connection recovery", func(app *application) { app.connectionRecoveryActive = true }},
		{"running native operation", func(app *application) {
			app.nativeOperations = map[string]nativeOperation{"op": {ID: "op", State: "running"}}
		}},
		{"connection task", func(app *application) { app.connectionTasks = 1 }},
		{"device connection task", func(app *application) { app.deviceConnectionTasks = map[string]int{"device": 1} }},
		{"device command", func(app *application) { app.activeDeviceCommands["device"] = nil }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAppUpdateFixture(t)
			before := fixture.check()
			fixture.app.mu.Lock()
			test.mark(fixture.app)
			fixture.app.mu.Unlock()
			status := fixture.apply()
			if status.Error != appUpdateErrorBusy || status.State != appUpdateStateIdle || !status.Available || !status.Hot {
				t.Fatalf("status = %+v", status)
			}
			if cached := fixture.status(http.MethodGet, "/api/app-update"); cached != before {
				t.Fatalf("cached status = %+v, want %+v", cached, before)
			}
			if fixture.packageRequests.Load() != 0 || fixture.manifestRequests.Load() != 1 {
				t.Fatalf("a rejected apply reached the server: %d package, %d manifest requests", fixture.packageRequests.Load(), fixture.manifestRequests.Load())
			}
			fixture.assertInstalledUnchanged()
		})
	}
	t.Run("finished native operation does not block", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.check()
		fixture.app.mu.Lock()
		fixture.app.nativeOperations = map[string]nativeOperation{"op": {ID: "op", State: "succeeded"}}
		fixture.app.mu.Unlock()
		if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
			t.Fatalf("status = %+v", status)
		}
		fixture.waitFor("the restart request", func(status appUpdateStatus) bool { return status.State == appUpdateStateRestarting })
	})
	t.Run("short status poll is waited out", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.check()
		fixture.app.appUpdate.requestIdleWait = 5 * time.Second
		fixture.app.mu.Lock()
		fixture.app.connectionTasks = 1
		fixture.app.mu.Unlock()
		go func() {
			time.Sleep(100 * time.Millisecond)
			fixture.app.mu.Lock()
			fixture.app.connectionTasks = 0
			fixture.app.mu.Unlock()
		}()
		if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
			t.Fatalf("status = %+v", status)
		}
		fixture.waitFor("the restart request", func(status appUpdateStatus) bool { return status.State == appUpdateStateRestarting })
	})
}

func TestAppUpdateApplyReplacesFilesAndRequestsRestart(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	program := appUpdateTestELF(t)
	fixture.setPackage(appUpdateTestPackage(t, appUpdateWebUIFiles("1.228"), program, false), "1.227", true)
	useAppUpdateExecutable(t, filepath.Join(fixture.root, "bin", "iphonebackup"))
	fixture.writeFile(filepath.Join("var", "update", "leftover.tar.gz"), "previous attempt", 0o600)
	fixture.writeFile(filepath.Join("webui.old", "stale.html"), "stale", 0o644)
	fixture.check()

	// 下载卡住期间：状态是 downloading，再来的检测和更新都被拒绝。
	entered, release := make(chan struct{}), make(chan struct{})
	fixture.mu.Lock()
	fixture.beforePackage = func() {
		close(entered)
		<-release
	}
	fixture.mu.Unlock()
	started := fixture.apply()
	if started.Error != "" || started.State != appUpdateStateDownloading || started.Current != "1.227" || started.Latest != "1.228" {
		t.Fatalf("apply status = %+v", started)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the package download did not start")
	}
	if status := fixture.status(http.MethodGet, "/api/app-update"); status.State != appUpdateStateDownloading || status.Error != "" {
		t.Fatalf("status during the download = %+v", status)
	}
	if status := fixture.apply(); status.Error != appUpdateErrorBusy || status.State != appUpdateStateDownloading {
		t.Fatalf("second apply status = %+v", status)
	}
	if status := fixture.check(); status.Error != appUpdateErrorBusy || status.State != appUpdateStateDownloading {
		t.Fatalf("check during apply status = %+v", status)
	}
	if got := fixture.restarts.Load(); got != 0 {
		t.Fatalf("restart requested %d times before the download finished", got)
	}
	close(release)

	status := fixture.waitFor("the restart request", func(status appUpdateStatus) bool {
		return status.State == appUpdateStateRestarting || status.State == appUpdateStateFailed
	})
	if status.State != appUpdateStateRestarting || status.Error != "" || status.Current != "1.228" || status.Available {
		t.Fatalf("status = %+v", status)
	}
	fixture.waitRestartRequested()
	if got := fixture.readFile(filepath.Join("webui", "next.html")); got != "template next.html 1.228" {
		t.Fatalf("webui/next.html = %q", got)
	}
	if got := fixture.readFile(filepath.Join("webui.old", "next.html")); got != "template next.html 1.227" {
		t.Fatalf("webui.old/next.html = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, "webui.old", "stale.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the previous webui.old survived: %v", err)
	}
	if got := fixture.readFile(filepath.Join("bin", "iphonebackup")); got != string(program) {
		t.Fatal("bin/iphonebackup was not replaced")
	}
	if info, err := os.Stat(filepath.Join(fixture.root, "bin", "iphonebackup")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("bin/iphonebackup mode = %v, %v", info.Mode(), err)
	}
	if got := fixture.readFile(filepath.Join("bin", "iphonebackup.old")); got != "old program" {
		t.Fatalf("bin/iphonebackup.old = %q", got)
	}
	entries, err := os.ReadDir(filepath.Join(fixture.root, "var", "update"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging directory entries = %v, %v", entries, err)
	}
	if got := fixture.packageRequests.Load(); got != 1 {
		t.Fatalf("package requests = %d", got)
	}
	// 等待重启期间不再接受新的检测或更新。
	if status := fixture.apply(); status.Error != appUpdateErrorBusy || status.State != appUpdateStateRestarting {
		t.Fatalf("apply while restarting = %+v", status)
	}
	if status := fixture.check(); status.Error != appUpdateErrorBusy || status.State != appUpdateStateRestarting {
		t.Fatalf("check while restarting = %+v", status)
	}
	if got := fixture.restarts.Load(); got != 1 {
		t.Fatalf("restart requested %d times, want 1", got)
	}
}

func TestAppUpdateApplyReplacesOnlyWebUI(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	fixture.check()
	if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
		t.Fatalf("apply status = %+v", status)
	}
	status := fixture.waitSettled()
	if status.State != appUpdateStateRestarting || status.Current != "1.228" || status.Error != "" {
		t.Fatalf("status = %+v", status)
	}
	if got := fixture.readFile(filepath.Join("bin", "iphonebackup")); got != "old program" {
		t.Fatalf("bin/iphonebackup = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(fixture.root, "bin", "iphonebackup.old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bin/iphonebackup.old exists after a webui-only update: %v", err)
	}
	if got := fixture.readFile(filepath.Join("webui.old", "app-version.json")); got != `{"version":"1.227"}` {
		t.Fatalf("webui.old/app-version.json = %q", got)
	}
	fixture.waitRestartRequested()
}

func TestAppUpdateApplyFailuresLeaveInstallationUntouched(t *testing.T) {
	valid := appUpdateWebUIFiles("1.228")
	brokenCatalog := appUpdateWebUIFiles("1.228")
	brokenCatalog["ui-messages.json"] = `{"en":{}}`
	brokenTemplate := appUpdateWebUIFiles("1.228")
	brokenTemplate["next.html"] = "{{ if }}"
	tests := []struct {
		name    string
		prepare func(*testing.T, *appUpdateFixture)
		want    string
	}{
		{"hash mismatch", func(t *testing.T, f *appUpdateFixture) {
			f.mu.Lock()
			f.packageBody = append([]byte(nil), f.packageBody...)
			f.packageBody[len(f.packageBody)-1] ^= 1
			f.mu.Unlock()
		}, appUpdateErrorInvalid},
		{"package not found", func(t *testing.T, f *appUpdateFixture) {
			f.mu.Lock()
			f.packageStatus = http.StatusNotFound
			f.mu.Unlock()
		}, appUpdateErrorNetwork},
		{"manifest unreachable when confirming", func(t *testing.T, f *appUpdateFixture) {
			f.mu.Lock()
			f.manifestStatus = http.StatusBadGateway
			f.mu.Unlock()
		}, appUpdateErrorNetwork},
		{"manifest invalid when confirming", func(t *testing.T, f *appUpdateFixture) {
			f.mu.Lock()
			f.manifestBody = []byte("{}")
			f.mu.Unlock()
		}, appUpdateErrorInvalid},
		{"package with a symlink", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, valid, nil, true), "1.227", true)
		}, appUpdateErrorPackageRequired},
		{"package version differs from the manifest", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, appUpdateWebUIFiles("1.229"), nil, false), "1.227", true)
		}, appUpdateErrorInvalid},
		{"package program is not an executable", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, valid, []byte("#!/bin/sh\n"), false), "1.227", true)
		}, appUpdateErrorInvalid},
		{"running program is not the installed one", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, valid, appUpdateTestELF(t), false), "1.227", true)
		}, appUpdateErrorPackageRequired},
		{"webui catalog the running program cannot load", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, brokenCatalog, nil, false), "1.227", true)
		}, appUpdateErrorInvalid},
		{"webui template the running program cannot parse", func(t *testing.T, f *appUpdateFixture) {
			f.setPackage(appUpdateTestPackage(t, brokenTemplate, nil, false), "1.227", true)
		}, appUpdateErrorInvalid},
		{"device task starts during the download", func(t *testing.T, f *appUpdateFixture) {
			f.mu.Lock()
			f.beforePackage = func() {
				f.app.mu.Lock()
				f.app.backupInProgress["device"] = true
				f.app.mu.Unlock()
			}
			f.mu.Unlock()
		}, appUpdateErrorBusy},
		{"staging directory points outside the application", func(t *testing.T, f *appUpdateFixture) {
			if err := os.Symlink(t.TempDir(), filepath.Join(f.root, "var", "update")); err != nil {
				t.Fatal(err)
			}
		}, appUpdateErrorPackageRequired},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAppUpdateFixture(t)
			before := fixture.check()
			test.prepare(t, fixture)
			if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
				t.Fatalf("apply status = %+v", status)
			}
			status := fixture.waitSettled()
			if status.State != appUpdateStateFailed || status.Error != test.want {
				t.Fatalf("status = %+v, want failed/%s", status, test.want)
			}
			if status.Current != "1.227" || status.Latest != before.Latest || status.Notes != before.Notes || status.PackageURL != before.PackageURL {
				t.Fatalf("a failed apply dropped the cached result: %+v", status)
			}
			fixture.assertInstalledUnchanged()
			if _, err := os.Lstat(filepath.Join(fixture.root, "webui.old")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("webui.old exists after a failed apply: %v", err)
			}
			if info, err := os.Lstat(filepath.Join(fixture.root, "var", "update")); err == nil && info.IsDir() {
				if _, err := os.Lstat(filepath.Join(fixture.root, "var", "update", appUpdatePackageName)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the downloaded package was left behind: %v", err)
				}
				if _, err := os.Lstat(filepath.Join(fixture.root, "var", "update", "stage")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the stage directory was left behind: %v", err)
				}
			}
		})
	}
	t.Run("a later apply can succeed", func(t *testing.T) {
		fixture := newAppUpdateFixture(t)
		fixture.check()
		fixture.mu.Lock()
		fixture.packageStatus = http.StatusNotFound
		fixture.mu.Unlock()
		fixture.apply()
		if status := fixture.waitSettled(); status.State != appUpdateStateFailed || status.Error != appUpdateErrorNetwork {
			t.Fatalf("status = %+v", status)
		}
		fixture.mu.Lock()
		fixture.packageStatus = http.StatusOK
		fixture.mu.Unlock()
		if status := fixture.apply(); status.Error != "" || status.State != appUpdateStateDownloading {
			t.Fatalf("retry status = %+v", status)
		}
		if status := fixture.waitSettled(); status.State != appUpdateStateRestarting || status.Current != "1.228" {
			t.Fatalf("status = %+v", status)
		}
	})
}

func TestAppUpdateRejectsWrongMethods(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	for _, request := range []struct{ method, path, allow string }{
		{http.MethodPost, "/api/app-update", http.MethodGet},
		{http.MethodPut, "/api/app-update", http.MethodGet},
		{http.MethodDelete, "/api/app-update", http.MethodGet},
		{http.MethodGet, "/api/app-update/check", http.MethodPost},
		{http.MethodPut, "/api/app-update/check", http.MethodPost},
		{http.MethodGet, "/api/app-update/apply", http.MethodPost},
		{http.MethodDelete, "/api/app-update/apply", http.MethodPost},
	} {
		rr := fixture.request(request.method, request.path, true)
		if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != request.allow {
			t.Errorf("%s %s status = %d Allow = %q body = %s", request.method, request.path, rr.Code, rr.Header().Get("Allow"), rr.Body.String())
		}
	}
	if got := fixture.manifestRequests.Load(); got != 0 {
		t.Fatalf("rejected requests fetched the manifest %d times", got)
	}
	fixture.assertInstalledUnchanged()
}

func TestAppUpdatePostsStayBehindCSRFAndStartupGuards(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	for _, path := range []string{"/api/app-update/check", "/api/app-update/apply"} {
		if rr := fixture.request(http.MethodPost, path, false); rr.Code != http.StatusForbidden {
			t.Errorf("POST %s without a CSRF token status = %d", path, rr.Code)
		}
	}
	fixture.app.mu.Lock()
	fixture.app.startupState = "starting"
	fixture.app.mu.Unlock()
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, "/api/app-update"},
		{http.MethodPost, "/api/app-update/check"},
		{http.MethodPost, "/api/app-update/apply"},
	} {
		if rr := fixture.request(request.method, request.path, true); rr.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s before startup finished status = %d", request.method, request.path, rr.Code)
		}
	}
	if got := fixture.manifestRequests.Load(); got != 0 {
		t.Fatalf("guarded requests fetched the manifest %d times", got)
	}
}

func TestAppUpdateRoutesAreAbsentDuringStorageSetup(t *testing.T) {
	fixture := newAppUpdateFixture(t)
	fixture.app.storageReady = make(chan runtimeConfig, 1)
	handler := fixture.app.setupRoutes()
	for _, path := range []string{"/api/app-update", "/api/app-update/check", "/api/app-update/apply"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code == http.StatusOK && strings.Contains(rr.Body.String(), `"checkedAt"`) {
			t.Errorf("GET %s is served during storage setup: %s", path, rr.Body.String())
		}
	}
	if got := fixture.manifestRequests.Load(); got != 0 {
		t.Fatalf("storage setup fetched the manifest %d times", got)
	}
}

func TestAppUpdateDefaultConfigUsesProductionManifest(t *testing.T) {
	app := newApplication()
	if app.appUpdate.config.ManifestURL != "" || app.appUpdate.config.Client != nil {
		t.Fatalf("default update config = %+v, want the zero value", app.appUpdate.config)
	}
	if got := update.DefaultConfig().ManifestURL; got != "https://raw.githubusercontent.com/iranee/qnap-iphone-backup/main/version.json" {
		t.Fatalf("production manifest URL = %q", got)
	}
}

type appUpdateExecCall struct {
	path string
	args []string
	env  []string
}

func captureAppUpdateExec(t *testing.T, result error) *[]appUpdateExecCall {
	t.Helper()
	var calls []appUpdateExecCall
	previous := execProcess
	execProcess = func(path string, args []string, env []string) error {
		calls = append(calls, appUpdateExecCall{path: path, args: args, env: env})
		return result
	}
	t.Cleanup(func() { execProcess = previous })
	return &calls
}

func TestAppUpdateRunWithRestartExecsRecordedExecutable(t *testing.T) {
	useAppUpdateExecutable(t, "/opt/app/bin/iphonebackup")
	t.Setenv("IPHONEBACKUP_UPDATE_TEST_ENV", "kept")
	calls := captureAppUpdateExec(t, nil)
	app := newApplication()
	shutdownErr := errors.New("shut down HTTP server: context deadline exceeded")
	stopped := false
	err := runWithRestart(context.Background(), app, func(ctx context.Context) error {
		if app.requestRestart == nil {
			t.Fatal("requestRestart is not installed while the application runs")
		}
		app.requestRestart()
		<-ctx.Done()
		stopped = true
		// 停机收尾超时也不妨碍重启。
		return shutdownErr
	})
	if err != nil {
		t.Fatalf("runWithRestart error = %v", err)
	}
	if !stopped || len(*calls) != 1 {
		t.Fatalf("stopped = %v, exec calls = %+v", stopped, *calls)
	}
	call := (*calls)[0]
	if call.path != "/opt/app/bin/iphonebackup" {
		t.Fatalf("exec path = %q", call.path)
	}
	if strings.Join(call.args, "\x00") != strings.Join(os.Args, "\x00") {
		t.Fatalf("exec args = %q, want %q", call.args, os.Args)
	}
	kept := false
	for _, entry := range call.env {
		kept = kept || entry == "IPHONEBACKUP_UPDATE_TEST_ENV=kept"
	}
	if !kept || len(call.env) != len(os.Environ()) {
		t.Fatalf("exec environment has %d entries (kept=%v), want the process environment", len(call.env), kept)
	}
}

func TestAppUpdateRunWithRestartReportsExecFailure(t *testing.T) {
	useAppUpdateExecutable(t, "/opt/app/bin/iphonebackup")
	execErr := errors.New("exec format error")
	calls := captureAppUpdateExec(t, execErr)
	app := newApplication()
	err := runWithRestart(context.Background(), app, func(ctx context.Context) error {
		app.requestRestart()
		<-ctx.Done()
		return nil
	})
	if !errors.Is(err, execErr) || len(*calls) != 1 {
		t.Fatalf("runWithRestart error = %v after %d exec calls", err, len(*calls))
	}

	previousPath, previousErr := processExecutablePath, processExecutableErr
	processExecutablePath, processExecutableErr = "", errors.New("readlink failed")
	defer func() { processExecutablePath, processExecutableErr = previousPath, previousErr }()
	err = runWithRestart(context.Background(), newApplication(), func(ctx context.Context) error { return nil })
	if err != nil || len(*calls) != 1 {
		t.Fatalf("run without a restart request = %v after %d exec calls", err, len(*calls))
	}
	app = newApplication()
	err = runWithRestart(context.Background(), app, func(ctx context.Context) error {
		app.requestRestart()
		return nil
	})
	if err == nil || len(*calls) != 1 {
		t.Fatalf("restart without an executable path = %v after %d exec calls", err, len(*calls))
	}
}

func TestAppUpdateRunWithRestartDoesNotExecWithoutRequestOrAfterStop(t *testing.T) {
	useAppUpdateExecutable(t, "/opt/app/bin/iphonebackup")
	calls := captureAppUpdateExec(t, nil)
	failure := errors.New("listen failed")
	if err := runWithRestart(context.Background(), newApplication(), func(context.Context) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("runWithRestart error = %v, want the application error", err)
	}
	if err := runWithRestart(context.Background(), newApplication(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("runWithRestart error = %v", err)
	}

	// 外部已经要求停止时，即使更新刚好请求了重启也不再拉起新进程。
	ctx, cancel := context.WithCancel(context.Background())
	app := newApplication()
	err := runWithRestart(ctx, app, func(runCtx context.Context) error {
		app.requestRestart()
		cancel()
		<-runCtx.Done()
		return nil
	})
	if err != nil {
		t.Fatalf("runWithRestart error = %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("exec calls = %+v, want none", *calls)
	}
}
