package update

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validManifestFields() map[string]any {
	return map[string]any{
		"version":       "1.228",
		"published_at":  "2026-12-10T12:00:00Z",
		"release_url":   DefaultReleasePrefix + "tag/v1.228",
		"release_notes": "第一行\n第二行",
		"downloads":     map[string]any{"x86_64": DefaultReleasePrefix + "download/v1.228/iPhoneBackup_1.228_x86_64.qpkg"},
		"hot_update": map[string]any{"x86_64": map[string]any{
			"url":    DefaultReleasePrefix + "download/v1.228/iPhoneBackup_1.228_x86_64_hot.tar.gz",
			"sha256": testSHA,
			"size":   12345678,
			"from":   "1.227",
		}},
	}
}

func encodeManifest(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func hotFields(fields map[string]any) map[string]any {
	return fields["hot_update"].(map[string]any)["x86_64"].(map[string]any)
}

func TestParseManifestAcceptsDocumentedFormat(t *testing.T) {
	fields := validManifestFields()
	fields["future_field"] = map[string]any{"ignored": true}
	manifest, err := ParseManifest(encodeManifest(t, fields), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "1.228" || manifest.PublishedAt != "2026-12-10T12:00:00Z" || manifest.ReleaseNotes != "第一行\n第二行" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.ReleaseURL != DefaultReleasePrefix+"tag/v1.228" {
		t.Fatalf("release URL = %q", manifest.ReleaseURL)
	}
	if got := manifest.Downloads[ArchX8664]; got != DefaultReleasePrefix+"download/v1.228/iPhoneBackup_1.228_x86_64.qpkg" {
		t.Fatalf("download URL = %q", got)
	}
	hot := manifest.HotUpdate[ArchX8664]
	if hot.SHA256 != testSHA || hot.Size != 12345678 || hot.From != "1.227" || !strings.HasSuffix(hot.URL, "_hot.tar.gz") {
		t.Fatalf("hot update = %+v", hot)
	}
}

func TestParseManifestAllowsMissingHotUpdate(t *testing.T) {
	fields := validManifestFields()
	delete(fields, "hot_update")
	manifest, err := ParseManifest(encodeManifest(t, fields), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := manifest.HotFor(ArchX8664, "1.227"); ok {
		t.Fatal("a manifest without hot_update offered a hot update")
	}
	if !manifest.Newer("1.227") || manifest.Newer("1.228") || manifest.Newer("1.228.1") || !manifest.Newer("") {
		t.Fatal("Newer compared versions incorrectly")
	}
}

func TestParseManifestRejectsInvalidContent(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"missing version", func(f map[string]any) { delete(f, "version") }},
		{"version with prefix", func(f map[string]any) { f["version"] = "v1.228" }},
		{"version with empty segment", func(f map[string]any) { f["version"] = "1..228" }},
		{"version with suffix", func(f map[string]any) { f["version"] = "1.228-beta" }},
		{"numeric version", func(f map[string]any) { f["version"] = 1.228 }},
		{"published_at not a timestamp", func(f map[string]any) { f["published_at"] = "yesterday" }},
		{"notes too long", func(f map[string]any) { f["release_notes"] = strings.Repeat("x", MaxNotesBytes+1) }},
		{"release URL over http", func(f map[string]any) {
			f["release_url"] = strings.Replace(DefaultReleasePrefix, "https://", "http://", 1) + "tag/v1.228"
		}},
		{"release URL in another repository", func(f map[string]any) { f["release_url"] = "https://github.com/someone/else/releases/tag/v1.228" }},
		{"release URL with traversal", func(f map[string]any) { f["release_url"] = DefaultReleasePrefix + "../../../evil/releases/tag/v1" }},
		{"release URL with query", func(f map[string]any) { f["release_url"] = DefaultReleasePrefix + "tag/v1.228?x=1" }},
		{"release URL with encoded traversal", func(f map[string]any) { f["release_url"] = DefaultReleasePrefix + "%2e%2e/x" }},
		{"release URL host suffix trick", func(f map[string]any) {
			f["release_url"] = "https://github.com.evil.example/iranee/qnap-iphone-backup/releases/tag/v1.228"
		}},
		{"download outside releases/download", func(f map[string]any) {
			f["downloads"] = map[string]any{"x86_64": DefaultReleasePrefix + "tag/v1.228"}
		}},
		{"download on another host", func(f map[string]any) {
			f["downloads"] = map[string]any{"x86_64": "https://example.com/iPhoneBackup.qpkg"}
		}},
		{"download without file name", func(f map[string]any) {
			f["downloads"] = map[string]any{"x86_64": DefaultReleasePrefix + "download/"}
		}},
		{"download architecture name", func(f map[string]any) {
			f["downloads"] = map[string]any{"x86 64": DefaultReleasePrefix + "download/v1.228/a.qpkg"}
		}},
		{"hot URL outside releases/download", func(f map[string]any) { hotFields(f)["url"] = DefaultReleasePrefix + "tag/hot.tar.gz" }},
		{"hot URL on raw host", func(f map[string]any) {
			hotFields(f)["url"] = "https://raw.githubusercontent.com/iranee/qnap-iphone-backup/main/hot.tar.gz"
		}},
		{"hot sha256 uppercase", func(f map[string]any) { hotFields(f)["sha256"] = strings.ToUpper(testSHA) }},
		{"hot sha256 short", func(f map[string]any) { hotFields(f)["sha256"] = testSHA[:63] }},
		{"hot sha256 not hex", func(f map[string]any) { hotFields(f)["sha256"] = "g" + testSHA[1:] }},
		{"hot size zero", func(f map[string]any) { hotFields(f)["size"] = 0 }},
		{"hot size negative", func(f map[string]any) { hotFields(f)["size"] = -1 }},
		{"hot size over the limit", func(f map[string]any) { hotFields(f)["size"] = MaxPackageBytes + 1 }},
		{"hot size fractional", func(f map[string]any) { hotFields(f)["size"] = 1.5 }},
		{"hot from missing", func(f map[string]any) { delete(hotFields(f), "from") }},
		{"hot from invalid", func(f map[string]any) { hotFields(f)["from"] = "latest" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := validManifestFields()
			test.mutate(fields)
			if manifest, err := ParseManifest(encodeManifest(t, fields), Config{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParseManifest = %+v, %v; want ErrInvalid", manifest, err)
			}
		})
	}
	for name, data := range map[string][]byte{
		"empty":            nil,
		"not json":         []byte("<html>"),
		"array":            []byte("[]"),
		"trailing garbage": append(encodeManifest(t, validManifestFields()), []byte(" x")...),
		"invalid utf-8":    []byte("{\"version\":\"1.228\",\"release_notes\":\"\xff\"}"),
		"over 256 KiB":     append(encodeManifest(t, validManifestFields()), []byte(strings.Repeat(" ", MaxManifestBytes))...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest(data, Config{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("ParseManifest error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestParseManifestAcceptsLimits(t *testing.T) {
	fields := validManifestFields()
	fields["version"] = "1.228.1"
	fields["release_notes"] = strings.Repeat("x", MaxNotesBytes)
	hotFields(fields)["size"] = MaxPackageBytes
	delete(fields, "published_at")
	delete(fields, "release_url")
	delete(fields, "downloads")
	if _, err := ParseManifest(encodeManifest(t, fields), Config{}); err != nil {
		t.Fatal(err)
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.227", "1.228", -1},
		{"1.228", "1.227", 1},
		{"1.228", "1.228", 0},
		{"1.228", "1.228.0", 0},
		{"1.228.1", "1.228", 1},
		{"1.228", "1.228.1", -1},
		{"1.9", "1.10", -1},
		{"1.1", "1.0.0", 1},
		{"1.1", "1.0.1", 1},
		{"1.1", "1.1.0", 0},
		{"2", "1.999", 1},
		{"1.0228", "1.228", 0},
		{"", "0", 0},
		{"", "1.0", -1},
		{"garbage", "0.1", -1},
	}
	for _, test := range tests {
		if got := CompareVersions(test.a, test.b); got != test.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", test.a, test.b, got, test.want)
		}
	}
	for _, value := range []string{"1", "1.228", "1.228.1", "0.0.0.1"} {
		if !ValidVersion(value) {
			t.Errorf("ValidVersion(%q) = false", value)
		}
	}
	for _, value := range []string{"", ".", "1.", ".1", "1..2", "v1", "1.2a", "1 .2", "-1", "1.2.3.4.5.6.7.8.9", "1234567890"} {
		if ValidVersion(value) {
			t.Errorf("ValidVersion(%q) = true", value)
		}
	}
}

func TestHotForRequiresMinimumInstalledVersion(t *testing.T) {
	manifest, err := ParseManifest(encodeManifest(t, validManifestFields()), Config{})
	if err != nil {
		t.Fatal(err)
	}
	for current, want := range map[string]bool{"1.227": true, "1.227.3": true, "1.228": true, "1.226": false, "1.226.9": false, "": false, "unknown": false} {
		if _, ok := manifest.HotFor(ArchX8664, current); ok != want {
			t.Errorf("HotFor(x86_64, %q) = %v, want %v", current, ok, want)
		}
	}
	if _, ok := manifest.HotFor("arm_64", "1.227"); ok {
		t.Error("HotFor offered an architecture that the manifest does not list")
	}
	var missing *Manifest
	if _, ok := missing.HotFor(ArchX8664, "1.227"); ok || missing.Newer("1.0") {
		t.Error("a nil manifest offered an update")
	}
}

func TestDefaultConfigUsesProductionValues(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ManifestURL != "https://raw.githubusercontent.com/iranee/qnap-iphone-backup/main/version.json" {
		t.Fatalf("manifest URL = %q", cfg.ManifestURL)
	}
	if cfg.ReleasePrefix != "https://github.com/iranee/qnap-iphone-backup/releases/" {
		t.Fatalf("release prefix = %q", cfg.ReleasePrefix)
	}
	if got := strings.Join(cfg.AllowedHosts, ","); got != "github.com,objects.githubusercontent.com,release-assets.githubusercontent.com" {
		t.Fatalf("allowed hosts = %q", got)
	}
	if cfg.Client == nil || cfg.Client.Timeout != 0 {
		t.Fatalf("default client = %+v", cfg.Client)
	}
}

// testServer 是本机 TLS 假服务器；cfg 把正式地址换成它的地址。
type testServer struct {
	*httptest.Server
	cfg Config
}

func newTestServer(t *testing.T, handler http.Handler) *testServer {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &testServer{Server: server, cfg: Config{
		ManifestURL:   server.URL + "/iranee/qnap-iphone-backup/main/version.json",
		ReleasePrefix: server.URL + "/iranee/qnap-iphone-backup/releases/",
		AllowedHosts:  []string{parsed.Host},
		Client:        server.Client(),
	}}
}

func (s *testServer) manifest(t *testing.T) []byte {
	t.Helper()
	fields := validManifestFields()
	fields["release_url"] = s.cfg.ReleasePrefix + "tag/v1.228"
	fields["downloads"] = map[string]any{"x86_64": s.cfg.ReleasePrefix + "download/v1.228/iPhoneBackup_1.228_x86_64.qpkg"}
	hotFields(fields)["url"] = s.cfg.ReleasePrefix + "download/v1.228/hot.tar.gz"
	return encodeManifest(t, fields)
}

func TestFetchManifest(t *testing.T) {
	var body atomic.Value
	var status atomic.Int64
	status.Store(http.StatusOK)
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/iranee/qnap-iphone-backup/main/version.json" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write(body.Load().([]byte))
	}))
	body.Store(server.manifest(t))

	manifest, err := FetchManifest(context.Background(), server.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "1.228" || manifest.HotUpdate[ArchX8664].URL != server.cfg.ReleasePrefix+"download/v1.228/hot.tar.gz" {
		t.Fatalf("manifest = %+v", manifest)
	}

	body.Store([]byte(`{"version":"latest"}`))
	if _, err := FetchManifest(context.Background(), server.cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid manifest error = %v, want ErrInvalid", err)
	}
	body.Store([]byte(strings.Repeat(" ", MaxManifestBytes+1)))
	if _, err := FetchManifest(context.Background(), server.cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized manifest error = %v, want ErrInvalid", err)
	}
	// 正式前缀下的链接换到测试配置里就不在允许范围内。
	body.Store(encodeManifest(t, validManifestFields()))
	if _, err := FetchManifest(context.Background(), server.cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign prefix error = %v, want ErrInvalid", err)
	}

	body.Store(server.manifest(t))
	for _, code := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusNoContent} {
		status.Store(int64(code))
		if _, err := FetchManifest(context.Background(), server.cfg); !errors.Is(err, ErrNetwork) {
			t.Fatalf("HTTP %d error = %v, want ErrNetwork", code, err)
		}
	}
}

func TestFetchManifestNetworkFailures(t *testing.T) {
	release := make(chan struct{})
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := FetchManifest(ctx, server.cfg); !errors.Is(err, ErrNetwork) {
		t.Fatalf("timeout error = %v, want ErrNetwork", err)
	}

	closed := newTestServer(t, http.NotFoundHandler())
	cfg := closed.cfg
	closed.Close()
	if _, err := FetchManifest(context.Background(), cfg); !errors.Is(err, ErrNetwork) {
		t.Fatalf("refused connection error = %v, want ErrNetwork", err)
	}

	cfg.ManifestURL = strings.Replace(cfg.ManifestURL, "https://", "http://", 1)
	if _, err := FetchManifest(context.Background(), cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("plain http manifest error = %v, want ErrInvalid", err)
	}
}

func TestFetchManifestRejectsRedirectToOtherHost(t *testing.T) {
	var reached atomic.Bool
	other := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
	}))
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/version.json", http.StatusFound)
	}))
	if _, err := FetchManifest(context.Background(), server.cfg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("redirect error = %v, want ErrInvalid", err)
	}
	if reached.Load() {
		t.Fatal("the redirect target was contacted")
	}
}

func downloadEntry(server *testServer, payload []byte) HotUpdate {
	return HotUpdate{
		URL:    server.cfg.ReleasePrefix + "download/v1.228/hot.tar.gz",
		SHA256: sha256Hex(payload),
		Size:   int64(len(payload)),
		From:   "1.227",
	}
}

func assertNoDownload(t *testing.T, dest string) {
	t.Helper()
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("download file was left behind: %v", err)
	}
}

func TestDownloadVerifiesSizeAndHash(t *testing.T) {
	payload := []byte(strings.Repeat("hot update payload ", 4096))
	var served atomic.Value
	var status atomic.Int64
	status.Store(http.StatusOK)
	served.Store(payload)
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/iranee/qnap-iphone-backup/releases/download/v1.228/hot.tar.gz" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Accept-Encoding"); got != "identity" {
			t.Errorf("Accept-Encoding = %q", got)
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write(served.Load().([]byte))
	}))
	entry := downloadEntry(server, payload)
	dest := filepath.Join(t.TempDir(), "package.tar.gz")

	if err := Download(context.Background(), server.cfg, entry, dest); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dest); got != string(payload) {
		t.Fatal("downloaded file differs from the served payload")
	}
	if info, err := os.Stat(dest); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("download mode = %v, %v", info.Mode(), err)
	}
	if err := Download(context.Background(), server.cfg, entry, dest); err == nil {
		t.Fatal("Download overwrote an existing file")
	}
	if got := readFile(t, dest); got != string(payload) {
		t.Fatal("a refused download removed the existing file's content")
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}

	tampered := append([]byte(nil), payload...)
	tampered[len(tampered)-1] ^= 1
	served.Store(tampered)
	if err := Download(context.Background(), server.cfg, entry, dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("hash mismatch error = %v, want ErrInvalid", err)
	}
	assertNoDownload(t, dest)

	served.Store(payload[:len(payload)-1])
	if err := Download(context.Background(), server.cfg, entry, dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short download error = %v, want ErrInvalid", err)
	}
	assertNoDownload(t, dest)

	served.Store(append(append([]byte(nil), payload...), 'x'))
	if err := Download(context.Background(), server.cfg, entry, dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("long download error = %v, want ErrInvalid", err)
	}
	assertNoDownload(t, dest)

	served.Store(payload)
	status.Store(http.StatusNotFound)
	if err := Download(context.Background(), server.cfg, entry, dest); !errors.Is(err, ErrNetwork) {
		t.Fatalf("HTTP 404 error = %v, want ErrNetwork", err)
	}
	assertNoDownload(t, dest)
}

func TestDownloadRejectsOversizedStreamWithoutContentLength(t *testing.T) {
	payload := []byte("expected payload")
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		for i := 0; i < 64; i++ {
			_, _ = w.Write(payload)
			flusher.Flush()
		}
	}))
	dest := filepath.Join(t.TempDir(), "package.tar.gz")
	if err := Download(context.Background(), server.cfg, downloadEntry(server, payload), dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized stream error = %v, want ErrInvalid", err)
	}
	assertNoDownload(t, dest)
}

func TestDownloadRedirectWhitelist(t *testing.T) {
	payload := []byte("hot update payload")
	var assetHits atomic.Int64
	asset := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assetHits.Add(1)
		_, _ = w.Write(payload)
	}))
	var location atomic.Value
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, location.Load().(string), http.StatusFound)
	}))
	entry := downloadEntry(server, payload)
	dest := filepath.Join(t.TempDir(), "package.tar.gz")
	signed := asset.URL + "/asset?X-Amz-Signature=secret-signature"

	// 资产主机不在白名单内：拒绝，且不去连接它。
	location.Store(signed)
	err := Download(context.Background(), server.cfg, entry, dest)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("redirect to an unlisted host error = %v, want ErrInvalid", err)
	}
	if strings.Contains(err.Error(), "secret-signature") {
		t.Fatalf("error leaks the redirect query: %v", err)
	}
	if assetHits.Load() != 0 {
		t.Fatal("an unlisted redirect target was contacted")
	}
	assertNoDownload(t, dest)

	// 加入白名单后允许。
	allowed := server.cfg
	allowed.AllowedHosts = append([]string{strings.TrimPrefix(asset.URL, "https://")}, server.cfg.AllowedHosts...)
	if err := Download(context.Background(), allowed, entry, dest); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dest); got != string(payload) || assetHits.Load() != 1 {
		t.Fatalf("redirected download = %q after %d asset requests", got, assetHits.Load())
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}

	// 白名单内的主机换成明文 http 也拒绝。
	location.Store(strings.Replace(signed, "https://", "http://", 1))
	if err := Download(context.Background(), allowed, entry, dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("redirect to http error = %v, want ErrInvalid", err)
	}
	assertNoDownload(t, dest)

	// 白名单按"主机:端口"精确匹配，同一地址的其他端口不算。
	location.Store("https://127.0.0.1:1/asset")
	if err := Download(context.Background(), allowed, entry, dest); !errors.Is(err, ErrInvalid) {
		t.Fatalf("redirect to another port error = %v, want ErrInvalid", err)
	}
	if assetHits.Load() != 1 {
		t.Fatalf("asset requests = %d, want 1", assetHits.Load())
	}
	assertNoDownload(t, dest)
}

func TestDownloadRejectsEntriesOutsideAllowedLocation(t *testing.T) {
	var hits atomic.Int64
	server := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	payload := []byte("payload")
	dest := filepath.Join(t.TempDir(), "package.tar.gz")
	for name, mutate := range map[string]func(*HotUpdate, *Config){
		"URL outside the prefix":  func(h *HotUpdate, _ *Config) { h.URL = server.URL + "/other/releases/download/hot.tar.gz" },
		"URL not under download":  func(h *HotUpdate, _ *Config) { h.URL = server.cfg.ReleasePrefix + "tag/hot.tar.gz" },
		"plain http URL":          func(h *HotUpdate, _ *Config) { h.URL = strings.Replace(h.URL, "https://", "http://", 1) },
		"bad hash format":         func(h *HotUpdate, _ *Config) { h.SHA256 = "abc" },
		"size over the limit":     func(h *HotUpdate, _ *Config) { h.Size = MaxPackageBytes + 1 },
		"host not in the allowed": func(_ *HotUpdate, c *Config) { c.AllowedHosts = []string{"github.com"} },
	} {
		t.Run(name, func(t *testing.T) {
			entry := downloadEntry(server, payload)
			cfg := server.cfg
			mutate(&entry, &cfg)
			if err := Download(context.Background(), cfg, entry, dest); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Download error = %v, want ErrInvalid", err)
			}
			assertNoDownload(t, dest)
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("server received %d requests for rejected entries", hits.Load())
	}
}

func TestHostAllowedNormalizesDefaultPort(t *testing.T) {
	allowed := DefaultAllowedHosts()
	for raw, want := range map[string]bool{
		"https://github.com/a":                             true,
		"https://GitHub.com:443/a":                         true,
		"https://objects.githubusercontent.com/a":          true,
		"https://release-assets.githubusercontent.com/a":   true,
		"https://github.com:8443/a":                        false,
		"https://raw.githubusercontent.com/a":              false,
		"https://evil.github.com/a":                        false,
		"https://github.com.evil.example/a":                false,
		"https://objects.githubusercontent.com.evil.test/": false,
	} {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := hostAllowed(parsed, allowed); got != want {
			t.Errorf("hostAllowed(%q) = %v, want %v", raw, got, want)
		}
	}
}

func writeUpdateSourceConfig(t *testing.T, data []byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, SourceConfigName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func assertUpdateConfig(t *testing.T, got, want Config) {
	t.Helper()
	if got.ManifestURL != want.ManifestURL || got.ReleasePrefix != want.ReleasePrefix ||
		strings.Join(got.AllowedHosts, ",") != strings.Join(want.AllowedHosts, ",") ||
		got.LocalTest != want.LocalTest || got.Client != want.Client {
		t.Fatalf("config = %+v, want %+v", got, want)
	}
}

func TestLoadConfigDefaultSourceFile(t *testing.T) {
	if SourceConfigName != "update-source.json" {
		t.Fatalf("source config name = %q", SourceConfigName)
	}
	// Go 测试的工作目录是 internal/update；四级上移到 iPhoneBackup。
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "shared"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, SourceConfigName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read real default config %s: %v", path, err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("default config %s: %v", path, err)
	}
	if len(fields) != 4 || fields["manifest_url"] != DefaultManifestURL ||
		fields["release_prefix"] != DefaultReleasePrefix || fields["local_test"] != false {
		t.Fatalf("default JSON fields in %s = %+v", path, fields)
	}
	hosts, ok := fields["allowed_hosts"].([]any)
	wantHosts := DefaultAllowedHosts()
	if !ok || len(hosts) != len(wantHosts) {
		t.Fatalf("default JSON allowed_hosts = %#v", fields["allowed_hosts"])
	}
	for i, host := range hosts {
		if host != wantHosts[i] {
			t.Fatalf("default JSON allowed_hosts[%d] = %v, want %q", i, host, wantHosts[i])
		}
	}
	client := &http.Client{Timeout: time.Second}
	fallback := Config{ManifestURL: "https://fallback.example.test/version.json", LocalTest: true, Client: client}
	cfg, err := LoadConfig(root, fallback)
	if err != nil {
		t.Fatalf("LoadConfig(%s): %v", root, err)
	}
	want := DefaultConfig()
	want.Client = client
	assertUpdateConfig(t, cfg, want)
}

func TestLoadConfigMissingUsesFallback(t *testing.T) {
	client := &http.Client{Timeout: time.Second}
	custom := Config{
		ManifestURL: "http://127.0.0.1:8123/version.json", ReleasePrefix: "http://127.0.0.1:8123/releases/",
		AllowedHosts: []string{"127.0.0.1:8123"}, LocalTest: true, Client: client,
	}
	for _, root := range []string{"", t.TempDir()} {
		for _, test := range []struct {
			name     string
			fallback Config
			want     Config
		}{
			{"zero value", Config{}, DefaultConfig()},
			{"custom local source", custom, custom},
			{"partial fallback", Config{Client: client}, Config{
				ManifestURL: DefaultManifestURL, ReleasePrefix: DefaultReleasePrefix,
				AllowedHosts: DefaultAllowedHosts(), Client: client,
			}},
		} {
			t.Run(filepath.Base(root)+"/"+test.name, func(t *testing.T) {
				cfg, err := LoadConfig(root, test.fallback)
				if err != nil {
					t.Fatal(err)
				}
				assertUpdateConfig(t, cfg, test.want)
			})
		}
	}
}

func TestLoadConfigAcceptsValidJSON(t *testing.T) {
	client := &http.Client{Timeout: time.Second}
	fallback := Config{
		ManifestURL: "https://fallback.example.test/version.json", ReleasePrefix: "https://fallback.example.test/releases/",
		AllowedHosts: []string{"fallback.example.test"}, LocalTest: true, Client: client,
	}
	production := DefaultConfig()
	production.Client = client
	custom := Config{
		ManifestURL: "https://updates.example.test/version.json", ReleasePrefix: "https://updates.example.test/releases/",
		AllowedHosts: []string{"updates.example.test:443"}, Client: client,
	}
	for _, test := range []struct {
		name string
		data []byte
		want Config
	}{
		{"empty object uses production not fallback", []byte(`{}`), production},
		{"exact 8 KiB", []byte(`{}` + strings.Repeat(" ", (8<<10)-2)), production},
		{"custom production source", encodeManifest(t, map[string]any{
			"manifest_url": custom.ManifestURL, "release_prefix": custom.ReleasePrefix,
			"allowed_hosts": custom.AllowedHosts, "local_test": false,
		}), custom},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := LoadConfig(writeUpdateSourceConfig(t, test.data), fallback)
			if err != nil {
				t.Fatal(err)
			}
			assertUpdateConfig(t, cfg, test.want)
		})
	}
}

func TestLoadConfigRejectsInvalidJSONWithoutFallback(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":                    nil,
		"whitespace only":          []byte(" \r\n\t"),
		"malformed":                []byte(`{"manifest_url":`),
		"unknown field":            []byte(`{"unexpected":true}`),
		"second object":            []byte(`{} {}`),
		"trailing garbage":         []byte(`{} trailing`),
		"array":                    []byte(`[]`),
		"null":                     []byte(`null`),
		"string":                   []byte(`"source"`),
		"number":                   []byte(`42`),
		"boolean":                  []byte(`true`),
		"invalid UTF-8":            []byte("{\"manifest_url\":\"https://example.test/\xff\"}"),
		"over 8 KiB":               []byte(`{}` + strings.Repeat(" ", (8<<10)-1)),
		"wrong manifest type":      []byte(`{"manifest_url":1}`),
		"wrong release type":       []byte(`{"release_prefix":false}`),
		"wrong hosts type":         []byte(`{"allowed_hosts":"github.com"}`),
		"wrong host element":       []byte(`{"allowed_hosts":[1]}`),
		"wrong local_test type":    []byte(`{"local_test":"true"}`),
		"production HTTP source":   []byte(`{"manifest_url":"http://127.0.0.1:8123/version.json"}`),
		"production HTTP prefix":   []byte(`{"release_prefix":"http://github.com/iranee/qnap-iphone-backup/releases/"}`),
		"prefix missing slash":     []byte(`{"release_prefix":"https://github.com/iranee/qnap-iphone-backup/releases"}`),
		"release host not allowed": []byte(`{"release_prefix":"https://updates.example.test/releases/"}`),
		"invalid allowed host":     []byte(`{"allowed_hosts":["github.com","example.test/path"]}`),
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := LoadConfig(writeUpdateSourceConfig(t, data), DefaultConfig())
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("LoadConfig = %+v, %v; want ErrInvalid, not fallback", cfg, err)
			}
			assertUpdateConfig(t, cfg, Config{})
		})
	}
}

func TestLoadConfigLocalURLPolicy(t *testing.T) {
	// 这里只解析 URL；绝不连接列出的私网、公网或 DNS 地址。
	for _, test := range []struct {
		name string
		base string
		want bool
	}{
		{"HTTP loopback", "http://127.0.0.1:8123", true},
		{"HTTPS loopback", "https://127.0.0.1:8123", true},
		{"IPv6 loopback", "http://[::1]:8123", true},
		{"IPv6 HTTPS loopback", "https://[::1]:8123", true},
		{"private 10", "http://10.20.30.40:8123", true},
		{"private 172", "https://172.16.20.30:8123", true},
		{"private 192", "http://192.168.10.20:8123", true},
		{"IPv6 private", "http://[fd12:3456::1]:8123", true},
		{"public IPv4", "http://8.8.8.8:8123", false},
		{"public HTTPS", "https://8.8.8.8:8123", false},
		{"public IPv6", "https://[2001:4860:4860::8888]:8123", false},
		{"outside private 172", "http://172.32.0.1:8123", false},
		{"unspecified IPv4", "http://0.0.0.0:8123", false},
		{"unspecified IPv6", "http://[::]:8123", false},
		{"localhost DNS", "http://localhost:8123", false},
		{"private looking DNS", "https://192.168.1.1.example.test:8123", false},
		{"ordinary DNS", "https://updates.example.test:8123", false},
		{"unsupported protocol", "ftp://127.0.0.1:8123", false},
		{"credentials", "http://user:pass@127.0.0.1:8123", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := map[string]any{
				"manifest_url": test.base + "/version.json", "release_prefix": test.base + "/releases/",
				"local_test": true, "allowed_hosts": []string{"github.com", "8.8.8.8"},
			}
			cfg, err := LoadConfig(writeUpdateSourceConfig(t, encodeManifest(t, fields)), Config{})
			if !test.want {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("LoadConfig = %+v, %v; want ErrInvalid", cfg, err)
				}
				assertUpdateConfig(t, cfg, Config{})
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := url.Parse(test.base)
			if err != nil {
				t.Fatal(err)
			}
			assertUpdateConfig(t, cfg, Config{
				ManifestURL: test.base + "/version.json", ReleasePrefix: test.base + "/releases/",
				AllowedHosts: []string{parsed.Host}, LocalTest: true, Client: DefaultConfig().Client,
			})
		})
	}
}

func TestLoadConfigLocalDefaultPorts(t *testing.T) {
	// 隐式端口应与 HTTP :80 / HTTPS :443 同源；只读配置，不占用这些端口。
	for _, test := range []struct {
		name, manifestBase, releaseBase string
	}{
		{"HTTP explicit release port", "http://127.0.0.1", "http://127.0.0.1:80"},
		{"HTTP explicit manifest port", "http://127.0.0.1:80", "http://127.0.0.1"},
		{"HTTPS explicit release port", "https://127.0.0.1", "https://127.0.0.1:443"},
		{"HTTPS explicit manifest port", "https://127.0.0.1:443", "https://127.0.0.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fields := map[string]any{
				"local_test": true, "manifest_url": test.manifestBase + "/version.json",
				"release_prefix": test.releaseBase + "/releases/",
			}
			cfg, err := LoadConfig(writeUpdateSourceConfig(t, encodeManifest(t, fields)), Config{})
			if err != nil {
				t.Fatalf("same-origin default ports were rejected: %v", err)
			}
			manifest, err := url.Parse(test.manifestBase)
			if err != nil {
				t.Fatal(err)
			}
			assertUpdateConfig(t, cfg, Config{
				ManifestURL: fields["manifest_url"].(string), ReleasePrefix: fields["release_prefix"].(string),
				AllowedHosts: []string{manifest.Host}, LocalTest: true, Client: DefaultConfig().Client,
			})
		})
	}
}

func TestLoadConfigLocalRequiresSameOrigin(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"missing manifest": {"local_test": true, "release_prefix": "http://127.0.0.1:8123/releases/"},
		"missing prefix":   {"local_test": true, "manifest_url": "http://127.0.0.1:8123/version.json"},
		"different port": {
			"local_test": true, "manifest_url": "http://127.0.0.1:8123/version.json", "release_prefix": "http://127.0.0.1:8124/releases/",
		},
		"different host": {
			"local_test": true, "manifest_url": "http://127.0.0.1:8123/version.json", "release_prefix": "http://127.0.0.2:8123/releases/",
		},
		"different protocol": {
			"local_test": true, "manifest_url": "http://127.0.0.1:8123/version.json", "release_prefix": "https://127.0.0.1:8123/releases/",
		},
	} {
		t.Run(name, func(t *testing.T) {
			fields["allowed_hosts"] = []string{"127.0.0.1:8123", "127.0.0.1:8124", "127.0.0.2:8123"}
			if cfg, err := LoadConfig(writeUpdateSourceConfig(t, encodeManifest(t, fields)), Config{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("LoadConfig = %+v, %v; want ErrInvalid", cfg, err)
			}
		})
	}
}

// 保留真实 HTTP/TLS 传输，但禁用代理并只准连接回环 IP，防止回归时误连外部。
func localUpdateClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	client := *server.Client()
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	transport := base.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, errors.New("test transport refuses non-loopback connections")
		}
		// 跨 host 夹具使用同端口的另一 literal 回环 IP，映射到本机服务器；不做 DNS。
		if host == "127.0.0.2" {
			address = net.JoinHostPort("127.0.0.1", port)
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, address)
	}
	client.Transport = transport
	client.Timeout = 3 * time.Second
	t.Cleanup(transport.CloseIdleConnections)
	return &client
}

func newLocalUpdateServer(t *testing.T, handler http.Handler) *testServer {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &testServer{Server: server, cfg: Config{
		ManifestURL: server.URL + "/version.json", ReleasePrefix: server.URL + "/releases/",
		AllowedHosts: []string{parsed.Host}, LocalTest: true, Client: localUpdateClient(t, server),
	}}
}

func localUpdateManifestFields(cfg Config, payload []byte) map[string]any {
	fields := validManifestFields()
	fields["release_url"] = cfg.ReleasePrefix + "tag/v1.228"
	fields["downloads"] = map[string]any{"x86_64": cfg.ReleasePrefix + "download/v1.228/iPhoneBackup_1.228_x86_64.qpkg"}
	hotFields(fields)["url"] = cfg.ReleasePrefix + "download/v1.228/hot.tar.gz"
	hotFields(fields)["sha256"] = sha256Hex(payload)
	hotFields(fields)["size"] = len(payload)
	return fields
}

func TestLocalUpdateHTTPFetchAndDownload(t *testing.T) {
	payload := []byte("真实 HTTP 本机热更新包")
	var manifestBody, packageBody atomic.Value
	var manifestHits, packageHits atomic.Int64
	server := newLocalUpdateServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version.json":
			manifestHits.Add(1)
			_, _ = w.Write(manifestBody.Load().([]byte))
		case "/releases/download/v1.228/hot.tar.gz":
			packageHits.Add(1)
			if got := r.Header.Get("Accept-Encoding"); got != "identity" {
				t.Errorf("Accept-Encoding = %q, want identity", got)
			}
			_, _ = w.Write(packageBody.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	}))
	manifestBody.Store(encodeManifest(t, localUpdateManifestFields(server.cfg, payload)))
	packageBody.Store(payload)
	root := writeUpdateSourceConfig(t, encodeManifest(t, map[string]any{
		"manifest_url": server.cfg.ManifestURL, "release_prefix": server.cfg.ReleasePrefix, "local_test": true,
	}))
	cfg, err := LoadConfig(root, Config{Client: server.cfg.Client})
	if err != nil {
		t.Fatal(err)
	}
	assertUpdateConfig(t, cfg, server.cfg)
	manifest, err := FetchManifest(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := manifest.HotFor(ArchX8664, "1.227")
	if !ok || manifest.Version != "1.228" || entry.SHA256 != sha256Hex(payload) || entry.Size != int64(len(payload)) {
		t.Fatalf("fetched manifest = %+v, hot update = %+v, offered = %v", manifest, entry, ok)
	}
	for _, test := range []struct {
		name string
		body []byte
		want bool
	}{
		{"valid package", payload, true},
		{"hash mismatch same size", []byte(strings.Repeat("x", len(payload))), false},
		{"short package", payload[:len(payload)-1], false},
		{"long package", append(append([]byte(nil), payload...), 'x'), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			packageBody.Store(test.body)
			dest := filepath.Join(t.TempDir(), "package.tar.gz")
			err := Download(context.Background(), cfg, entry, dest)
			if test.want {
				if err != nil {
					t.Fatal(err)
				}
				if got := readFile(t, dest); got != string(payload) {
					t.Fatalf("downloaded bytes = %q", got)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("Download error = %v, want ErrInvalid", err)
			}
			assertNoDownload(t, dest)
		})
	}
	if manifestHits.Load() != 1 || packageHits.Load() != 4 {
		t.Fatalf("requests: manifest = %d, package = %d; want 1, 4", manifestHits.Load(), packageHits.Load())
	}
}

func TestLocalUpdateSameOriginRedirect(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			payload := []byte("same origin redirected payload")
			var body atomic.Value
			var redirects, manifestHits, packageHits atomic.Int64
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/manifest-final.json":
					manifestHits.Add(1)
					_, _ = w.Write(body.Load().([]byte))
				case "/package-final.tar.gz":
					packageHits.Add(1)
					_, _ = w.Write(payload)
				default:
					redirects.Add(1)
					location := "/manifest-final.json"
					if strings.Contains(r.URL.Path, "/download/") {
						location = "/package-final.tar.gz"
					}
					http.Redirect(w, r, location, http.StatusFound)
				}
			})
			var server *testServer
			if scheme == "http" {
				server = newLocalUpdateServer(t, handler)
			} else {
				server = newTestServer(t, handler)
				server.cfg.LocalTest = true
				server.cfg.Client = localUpdateClient(t, server.Server)
			}
			body.Store(encodeManifest(t, localUpdateManifestFields(server.cfg, payload)))
			manifest, err := FetchManifest(context.Background(), server.cfg)
			if err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(t.TempDir(), "package.tar.gz")
			if err := Download(context.Background(), server.cfg, manifest.HotUpdate[ArchX8664], dest); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, dest); got != string(payload) {
				t.Fatalf("redirected package = %q", got)
			}
			if redirects.Load() != 2 || manifestHits.Load() != 1 || packageHits.Load() != 1 {
				t.Fatalf("requests: redirects = %d, manifest target = %d, package target = %d", redirects.Load(), manifestHits.Load(), packageHits.Load())
			}
		})
	}
}

// 被动记录 RoundTrip；不拦截请求，避免把实现的跨源漏洞掩盖成测试成功。
type localUpdateRoundTripFunc func(*http.Request) (*http.Response, error)

func (f localUpdateRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestLocalUpdateRejectsCrossOriginRedirect(t *testing.T) {
	for _, change := range []string{"port", "host", "protocol"} {
		for _, operation := range []string{"FetchManifest", "Download"} {
			t.Run(change+"/"+operation, func(t *testing.T) {
				payload := []byte("foreign redirect payload")
				var body, location atomic.Value
				var originHits, targetHits, targetAttempts atomic.Int64
				targetHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					targetHits.Add(1)
					if operation == "FetchManifest" {
						_, _ = w.Write(body.Load().([]byte))
					} else {
						_, _ = w.Write(payload)
					}
				})
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/foreign" {
						targetHandler.ServeHTTP(w, r)
						return
					}
					originHits.Add(1)
					http.Redirect(w, r, location.Load().(string), http.StatusFound)
				})
				var server *testServer
				if change == "protocol" {
					server = newTestServer(t, handler)
					server.cfg.LocalTest = true
					server.cfg.Client = localUpdateClient(t, server.Server)
				} else {
					server = newLocalUpdateServer(t, handler)
				}
				target, err := url.Parse(server.URL + "/foreign")
				if err != nil {
					t.Fatal(err)
				}
				switch change {
				case "port":
					other := newLocalUpdateServer(t, targetHandler)
					target, err = url.Parse(other.URL + "/foreign")
					if err != nil {
						t.Fatal(err)
					}
				case "host":
					target.Host = net.JoinHostPort("127.0.0.2", target.Port())
				case "protocol":
					// 同 host、同 port 的 HTTPS -> HTTP，不能因白名单相同而放行。
					target.Scheme = "http"
				}
				location.Store(target.String())
				body.Store(encodeManifest(t, localUpdateManifestFields(server.cfg, payload)))
				cfg := server.cfg
				// 显式扩充 AllowedHosts，仍然不能覆盖 LocalTest 的同源限制。
				cfg.AllowedHosts = append([]string{target.Host}, cfg.AllowedHosts...)
				client := *cfg.Client
				base := client.Transport
				client.Transport = localUpdateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.String() == target.String() {
						targetAttempts.Add(1)
					}
					return base.RoundTrip(r)
				})
				cfg.Client = &client
				var requestErr error
				if operation == "FetchManifest" {
					_, requestErr = FetchManifest(context.Background(), cfg)
				} else {
					dest := filepath.Join(t.TempDir(), "package.tar.gz")
					requestErr = Download(context.Background(), cfg, downloadEntry(server, payload), dest)
					assertNoDownload(t, dest)
				}
				if !errors.Is(requestErr, ErrInvalid) {
					t.Errorf("%s redirect error = %v, want ErrInvalid", operation, requestErr)
				}
				if originHits.Load() != 1 || targetAttempts.Load() != 0 || targetHits.Load() != 0 {
					t.Fatalf("requests: origin = %d, foreign attempts = %d, foreign hits = %d; want 1, 0, 0", originHits.Load(), targetAttempts.Load(), targetHits.Load())
				}
			})
		}
	}
}

func TestLocalUpdateDirectConfigRejectsCrossOrigin(t *testing.T) {
	payload := []byte("direct config payload")
	var hits atomic.Int64
	server := newLocalUpdateServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(payload)
	}))
	other := newLocalUpdateServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(payload)
	}))
	for _, change := range []string{"port", "host", "protocol"} {
		t.Run(change, func(t *testing.T) {
			cfg := server.cfg // 故意绕过 LoadConfig，并让包 URL 匹配被篡改的 ReleasePrefix。
			foreign, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "port":
				foreign, err = url.Parse(other.URL)
				if err != nil {
					t.Fatal(err)
				}
			case "host":
				foreign.Host = net.JoinHostPort("127.0.0.2", foreign.Port())
			case "protocol":
				foreign.Scheme = "https"
			}
			cfg.ReleasePrefix = foreign.String() + "/releases/"
			cfg.AllowedHosts = append([]string{foreign.Host}, cfg.AllowedHosts...)
			var attempts atomic.Int64
			client := *cfg.Client
			base := client.Transport
			client.Transport = localUpdateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return base.RoundTrip(r)
			})
			cfg.Client = &client
			fields := localUpdateManifestFields(cfg, payload)
			if _, err := ParseManifest(encodeManifest(t, fields), cfg); !errors.Is(err, ErrInvalid) {
				t.Errorf("ParseManifest with foreign prefix error = %v, want ErrInvalid", err)
			}
			if _, err := FetchManifest(context.Background(), cfg); !errors.Is(err, ErrInvalid) {
				t.Errorf("FetchManifest with foreign prefix error = %v, want ErrInvalid", err)
			}
			entry := HotUpdate{URL: hotFields(fields)["url"].(string), SHA256: sha256Hex(payload), Size: int64(len(payload)), From: "1.227"}
			dest := filepath.Join(t.TempDir(), "package.tar.gz")
			if err := Download(context.Background(), cfg, entry, dest); !errors.Is(err, ErrInvalid) {
				t.Errorf("Download with foreign prefix error = %v, want ErrInvalid", err)
			}
			assertNoDownload(t, dest)
			if attempts.Load() != 0 || hits.Load() != 0 {
				t.Fatalf("rejected direct config dispatched %d requests, servers received %d", attempts.Load(), hits.Load())
			}
		})
	}
}

func TestLocalUpdateManifestRejectsCrossOriginLinks(t *testing.T) {
	cfg := Config{
		ManifestURL: "http://127.0.0.1:8123/version.json", ReleasePrefix: "http://127.0.0.1:8123/releases/",
		AllowedHosts: []string{"127.0.0.1:8123", "127.0.0.1:8124", "127.0.0.2:8123"}, LocalTest: true,
	}
	for _, base := range []string{"http://127.0.0.1:8124", "http://127.0.0.2:8123", "https://127.0.0.1:8123"} {
		for _, field := range []string{"release_url", "downloads", "hot_update"} {
			t.Run(base+"/"+field, func(t *testing.T) {
				fields := localUpdateManifestFields(cfg, []byte("payload"))
				switch field {
				case "release_url":
					fields[field] = base + "/releases/tag/v1.228"
				case "downloads":
					fields[field] = map[string]any{"x86_64": base + "/releases/download/v1.228/package.qpkg"}
				case "hot_update":
					hotFields(fields)["url"] = base + "/releases/download/v1.228/hot.tar.gz"
				}
				if _, err := ParseManifest(encodeManifest(t, fields), cfg); !errors.Is(err, ErrInvalid) {
					t.Fatalf("ParseManifest foreign %s error = %v, want ErrInvalid", field, err)
				}
			})
		}
	}
}

func TestLocalUpdateSameOriginURLComparison(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        bool
	}{
		{"http://127.0.0.1/version.json", "http://127.0.0.1:80/releases/", true},
		{"https://127.0.0.1/version.json", "https://127.0.0.1:443/releases/", true},
		{"http://[::1]/version.json", "http://[::1]:80/releases/", true},
		{"https://[FD12::AB]:8123/version.json", "https://[fd12::ab]:8123/releases/", true},
		{"http://127.0.0.1:8123/version.json", "http://127.0.0.1:8124/releases/", false},
		{"http://127.0.0.1:8123/version.json", "http://127.0.0.2:8123/releases/", false},
		{"http://127.0.0.1:443/version.json", "https://127.0.0.1:443/releases/", false},
	} {
		t.Run(test.left+" -> "+test.right, func(t *testing.T) {
			left, err := (Config{LocalTest: true}).sourceURL(test.left)
			if err != nil {
				t.Fatal(err)
			}
			right, err := (Config{LocalTest: true}).sourceURL(test.right)
			if err != nil {
				t.Fatal(err)
			}
			if got := sameOrigin(left, right); got != test.want {
				t.Fatalf("sameOrigin(%q, %q) = %v, want %v", test.left, test.right, got, test.want)
			}
			cfg := Config{ManifestURL: test.left, LocalTest: true}
			if got := cfg.allowedRedirect(right); got != test.want {
				t.Fatalf("allowedRedirect(%q) = %v, want %v", test.right, got, test.want)
			}
			// 同时检查真实客户端使用的组合策略，而不发起网络请求。
			client := clientWithRedirects(cfg.normalized(), []string{left.Host})
			err = client.CheckRedirect(&http.Request{URL: right}, []*http.Request{{URL: left}})
			if test.want && err != nil {
				t.Fatalf("same-origin client redirect was rejected: %v", err)
			}
			if !test.want && !errors.Is(err, ErrInvalid) {
				t.Fatalf("cross-origin client redirect error = %v, want ErrInvalid", err)
			}
		})
	}
}
