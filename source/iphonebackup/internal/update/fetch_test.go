package update

import (
	"context"
	"encoding/json"
	"errors"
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
