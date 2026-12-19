package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

func TestNetworkAccessAddressClassification(t *testing.T) {
	for _, tc := range []struct {
		address string
		local   bool
	}{
		{"127.0.0.1", true},
		{"127.255.255.254", true},
		{"::1", true},
		{"10.0.0.1", true},
		{"10.255.255.255", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"172.15.255.255", false},
		{"172.32.0.0", false},
		{"192.168.1.20", true},
		{"192.169.0.1", false},
		{"fc00::1", true},
		{"fd12:3456::1", true},
		{"169.254.10.20", true},
		{"fe80::1", true},
		{"fe80::1%eth0", true},
		{"100.64.0.0", true},
		{"100.100.100.100", true},
		{"100.127.255.255", true},
		{"100.63.255.255", false},
		{"100.128.0.0", false},
		{"8.8.8.8", false},
		{"192.0.2.2", false},
		{"192.0.2.1", true}, // 仅测试登记的 httptest 默认来源。
		{"2001:4860:4860::8888", false},
		{"::ffff:192.168.1.20", true},
		{"::ffff:127.0.0.1", true},
		{"::ffff:8.8.8.8", false},
		{"0.0.0.0", false},
		{"::", false},
	} {
		addr, ok := parseNetworkAddress(tc.address)
		if !ok {
			t.Fatalf("%s did not parse", tc.address)
		}
		if got := isLocalNetworkAddress(addr); got != tc.local {
			t.Errorf("%s local=%v, want %v", tc.address, got, tc.local)
		}
	}
	for _, bad := range []string{"", "not-an-ip", "300.1.1.1", "192.168.1", "[::1", "example.com:80", "10.0.0.1:port"} {
		if addr, ok := parseNetworkAddress(bad); ok && isLocalNetworkAddress(addr) {
			t.Errorf("bad address %q classified as local", bad)
		}
	}
	if isLocalNetworkAddress(netip.Addr{}) {
		t.Fatal("zero address is local")
	}
}

func networkAccessRequest(remote string, headers map[string][]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	r.RemoteAddr = remote
	for key, values := range headers {
		for _, value := range values {
			r.Header.Add(key, value)
		}
	}
	return r
}

func TestNetworkAccessRemoteAddressAndForwardingHeaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		remote  string
		headers map[string][]string
		local   bool
	}{
		{"lan peer", "192.168.1.5:50000", nil, true},
		{"ipv6 lan peer", "[fd00::5]:50000", nil, true},
		{"mapped ipv4 peer", "[::ffff:192.168.1.5]:50000", nil, true},
		{"public peer", "203.0.113.9:50000", nil, false},
		{"public ipv6 peer", "[2001:db8::9]:50000", nil, false},
		{"documentation range peer", "192.0.2.2:1234", nil, false},
		{"bad peer", "garbage", nil, false},
		{"empty peer", "", nil, false},
		{"bare peer address", "10.1.2.3", nil, true},
		{"loopback without headers", "127.0.0.1:40000", nil, true},
		{"loopback xff rightmost local", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"203.0.113.9, 192.168.1.7"}}, true},
		{"loopback xff spoofed left", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"10.0.0.1, 203.0.113.9"}}, false},
		{"loopback xff multiple header lines", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"10.0.0.1", "203.0.113.9"}}, false},
		{"loopback xff trailing empty", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"203.0.113.9, 192.168.1.7, "}}, true},
		{"loopback public xff", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"203.0.113.9"}}, false},
		{"loopback bad xff", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"unknown"}}, false},
		{"loopback empty xff", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {" , "}}, false},
		{"loopback xff wins over real ip", "127.0.0.1:40000", map[string][]string{"X-Forwarded-For": {"203.0.113.9"}, "X-Real-Ip": {"192.168.1.7"}}, false},
		{"ipv6 loopback xff with port", "[::1]:40000", map[string][]string{"X-Forwarded-For": {"[fd00::7]:1234"}}, true},
		{"loopback real ip local", "127.0.0.1:40000", map[string][]string{"X-Real-Ip": {"192.168.1.7"}}, true},
		{"loopback real ip public", "127.0.0.1:40000", map[string][]string{"X-Real-Ip": {"203.0.113.9"}}, false},
		{"loopback bad real ip", "127.0.0.1:40000", map[string][]string{"X-Real-Ip": {"nope"}}, false},
		{"public peer forged xff", "203.0.113.9:50000", map[string][]string{"X-Forwarded-For": {"10.0.0.1"}}, false},
		{"public peer forged real ip", "203.0.113.9:50000", map[string][]string{"X-Real-Ip": {"127.0.0.1"}}, false},
		{"container proxy forwards internet client", "172.17.0.2:50000", map[string][]string{"X-Forwarded-For": {"203.0.113.9"}}, false},
		{"container proxy forwards lan client", "172.17.0.2:50000", map[string][]string{"X-Forwarded-For": {"192.168.1.7"}}, true},
		{"nas lan address proxy real ip public", "192.168.1.10:50000", map[string][]string{"X-Real-Ip": {"203.0.113.9"}}, false},
		{"lan peer forged public xff only rejects itself", "192.168.1.5:50000", map[string][]string{"X-Forwarded-For": {"203.0.113.9"}}, false},
	} {
		if got := isLocalRequest(networkAccessRequest(tc.remote, tc.headers)); got != tc.local {
			t.Errorf("%s: local=%v, want %v", tc.name, got, tc.local)
		}
	}
}

func networkAccessTestHandler(app *application) (http.Handler, *int) {
	reached := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/preferences/network-access", app.handleNetworkAccessPreference)
	mux.HandleFunc("/api/webui-session", app.handleWebUISession)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		reached++
		w.WriteHeader(http.StatusTeapot)
	})
	return app.wrapRoutes(mux), &reached
}

func networkAccessCall(app *application, handler http.Handler, method, path, remote, accept, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote
	r.SetBasicAuth("iPhoneBackup", "correct-password")
	r.Header.Set(csrfHeader, app.csrfManager.Token())
	r.Header.Set("Content-Type", "application/json")
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, r)
	return rr
}

const (
	networkAccessPublicPeer = "203.0.113.9:50000"
	networkAccessLANPeer    = "192.168.1.5:50000"
	networkAccessHTMLAccept = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
)

func TestNetworkAccessMiddlewareRejectsInternetInLANMode(t *testing.T) {
	app := newLoginTestApp(t)
	handler, reached := networkAccessTestHandler(app)
	for _, language := range []string{"zh-CN", "en"} {
		if err := app.saveLanguagePreference(language); err != nil {
			t.Fatal(err)
		}
		text := i18n.Text(language, i18n.NetworkAccessLanOnly, nil)
		rr := networkAccessCall(app, handler, "GET", "/", networkAccessPublicPeer, networkAccessHTMLAccept, "")
		body := rr.Body.String()
		if rr.Code != http.StatusForbidden || rr.Header().Get("Content-Type") != "text/html; charset=utf-8" || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s html rejection: %d %v", language, rr.Code, rr.Header())
		}
		if !strings.Contains(body, "<p>"+text+"</p>") || !strings.Contains(body, `lang="`+language+`"`) || strings.Contains(body, "<script") || strings.Contains(body, "<link") || strings.Contains(body, "src=") {
			t.Fatalf("%s html body: %s", language, body)
		}
		if rr.Header().Get("Content-Security-Policy") == "" || rr.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("rejection lacks security headers: %v", rr.Header())
		}
		rr = networkAccessCall(app, handler, "HEAD", "/onboarding", networkAccessPublicPeer, networkAccessHTMLAccept, "")
		if rr.Code != http.StatusForbidden || rr.Body.Len() != 0 || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("HEAD rejection: %d %q", rr.Code, rr.Body.String())
		}
		for _, tc := range []struct{ method, path, accept string }{
			{"GET", "/api/status", "application/json"},
			{"GET", "/api/status", networkAccessHTMLAccept},
			{"POST", "/api/preferences/network-access", networkAccessHTMLAccept},
			{"GET", "/static/js/app.js", "*/*"},
			{"GET", "/healthz", ""},
			{"POST", "/login", networkAccessHTMLAccept},
		} {
			rr := networkAccessCall(app, handler, tc.method, tc.path, networkAccessPublicPeer, tc.accept, `{"scope":"wan"}`)
			var payload map[string]any
			if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
				t.Fatalf("%+v: decode %v: %s", tc, err, rr.Body.String())
			}
			if rr.Code != http.StatusForbidden || payload["code"] != i18n.NetworkAccessLanOnly || payload["error"] != text || rr.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rr.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("%+v: %d %v %s", tc, rr.Code, rr.Header(), rr.Body.String())
			}
		}
	}
	if *reached != 0 || app.allowWAN.Load() {
		t.Fatalf("rejected requests reached handlers (%d) or changed scope", *reached)
	}
	if _, err := os.Stat(app.networkAccessPath()); !os.IsNotExist(err) {
		t.Fatalf("rejected POST persisted scope: %v", err)
	}
	// Local and loopback clients still reach every route, including /healthz.
	for _, remote := range []string{networkAccessLANPeer, "127.0.0.1:40000", "[fe80::1]:40000", "100.101.102.103:40000"} {
		if rr := networkAccessCall(app, handler, "GET", "/", remote, networkAccessHTMLAccept, ""); rr.Code != http.StatusTeapot {
			t.Fatalf("%s blocked: %d", remote, rr.Code)
		}
		if rr := networkAccessCall(app, handler, "GET", "/healthz", remote, "", ""); rr.Code != http.StatusOK {
			t.Fatalf("%s healthz: %d", remote, rr.Code)
		}
	}
}

func TestNetworkAccessMiddlewareAllowsInternetInWANMode(t *testing.T) {
	app := newLoginTestApp(t)
	handler, reached := networkAccessTestHandler(app)
	rr := networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessLANPeer, "", `{"scope":"wan"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("enable wan: %d %s", rr.Code, rr.Body.String())
	}
	for _, path := range []string{"/", "/healthz", "/api/status"} {
		rr := networkAccessCall(app, handler, "GET", path, networkAccessPublicPeer, networkAccessHTMLAccept, "")
		if rr.Code == http.StatusForbidden {
			t.Fatalf("wan mode rejected %s: %s", path, rr.Body.String())
		}
	}
	if *reached != 2 {
		t.Fatalf("wan requests reached=%d", *reached)
	}
	var payload map[string]any
	rr = networkAccessCall(app, handler, "GET", "/api/preferences/network-access", networkAccessPublicPeer, "", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil || rr.Code != 200 || payload["scope"] != "wan" || payload["client_local"] != false {
		t.Fatalf("public GET in wan mode: %v %s", err, rr.Body.String())
	}
	// Switching back to lan from a public client takes effect immediately.
	rr = networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessPublicPeer, "", `{"scope":"lan"}`)
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil || rr.Code != 200 || payload["scope"] != "lan" || payload["client_local"] != false {
		t.Fatalf("public POST lan: %v %s", err, rr.Body.String())
	}
	if rr := networkAccessCall(app, handler, "GET", "/api/status", networkAccessPublicPeer, "", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("lan not enforced after switch: %d", rr.Code)
	}
}

func TestNetworkAccessRejectionLogIsThrottled(t *testing.T) {
	app := newLoginTestApp(t)
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	app.now = func() time.Time { return now }
	handler, _ := networkAccessTestHandler(app)
	var output bytes.Buffer
	previous, flags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(previous); log.SetFlags(flags) })
	lines := func() []string {
		var found []string
		for _, line := range strings.Split(output.String(), "\n") {
			if strings.Contains(line, "event=http.wan_rejected") {
				found = append(found, line)
			}
		}
		return found
	}
	for i := 0; i < 50; i++ {
		networkAccessCall(app, handler, "GET", "/api/status", networkAccessPublicPeer, "", "")
		now = now.Add(time.Second)
	}
	if got := lines(); len(got) != 1 || !strings.Contains(got[0], `ip="203.0.113.9"`) || !strings.Contains(got[0], `path="/api/status"`) || !strings.Contains(got[0], "rejected_since_last_log=1") {
		t.Fatalf("first minute logs: %q", got)
	}
	now = now.Add(10 * time.Second) // 60 seconds after the first log line.
	networkAccessCall(app, handler, "GET", "/x?"+strings.Repeat("a", 10), "198.51.100.4:1", "", "")
	if got := lines(); len(got) != 2 || !strings.Contains(got[1], "rejected_since_last_log=50") || !strings.Contains(got[1], `ip="198.51.100.4"`) {
		t.Fatalf("second window logs: %q", got)
	}
}

func TestNetworkAccessPreferenceFile(t *testing.T) {
	newApp := func(t *testing.T, data string) *application {
		t.Helper()
		cfg := defaultRuntimeConfig()
		cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
		path := filepath.Join(cfg.ConfigsRoot, "network-access.json")
		if data != "" {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		app := newApplicationWithRuntime(context.Background(), cfg)
		if got, _ := os.ReadFile(path); string(got) != data {
			t.Fatalf("startup rewrote network access file: %q", got)
		}
		return app
	}
	for _, tc := range []struct{ name, data, want string }{
		{"missing", "", "lan"},
		{"lan", `{"scope":"lan"}`, "lan"},
		{"wan", `{"scope":"wan"}`, "wan"},
		{"unknown scope", `{"scope":"internet"}`, "lan"},
		{"wrong case", `{"scope":"WAN"}`, "lan"},
		{"empty object", `{}`, "lan"},
		{"unknown field", `{"scope":"wan","extra":true}`, "lan"},
		{"two values", `{"scope":"wan"}{}`, "lan"},
		{"broken", `{`, "lan"},
		{"wrong type", `{"scope":1}`, "lan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := newApp(t, tc.data).networkAccessScope(); got != tc.want {
				t.Fatalf("scope=%q want %q", got, tc.want)
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		cfg := defaultRuntimeConfig()
		cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(cfg.ConfigsRoot, "network-access.json"), 0700); err != nil {
			t.Fatal(err)
		}
		if got := newApplicationWithRuntime(context.Background(), cfg).networkAccessScope(); got != "lan" {
			t.Fatalf("unreadable file scope=%q", got)
		}
	})
	t.Run("save and reload", func(t *testing.T) {
		app := newLoginTestApp(t)
		handler, _ := networkAccessTestHandler(app)
		rr := networkAccessCall(app, handler, "GET", "/api/preferences/network-access", networkAccessLANPeer, "", "")
		if rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != `{"client_local":true,"scope":"lan"}` || rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("default GET: %d %v %s", rr.Code, rr.Header(), rr.Body.String())
		}
		if _, err := os.Stat(app.networkAccessPath()); !os.IsNotExist(err) {
			t.Fatalf("GET wrote network access file: %v", err)
		}
		rr = networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessLANPeer, "", `{"scope":"wan"}`)
		if rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != `{"client_local":true,"scope":"wan"}` || rr.Header().Get("Cache-Control") != "no-store" || !app.allowWAN.Load() {
			t.Fatalf("POST wan: %d %s", rr.Code, rr.Body.String())
		}
		data, err := os.ReadFile(app.networkAccessPath())
		if err != nil || string(data) != `{"scope":"wan"}` {
			t.Fatalf("persisted=%s err=%v", data, err)
		}
		if got := newApplicationWithRuntime(context.Background(), app.runtimeConfig).networkAccessScope(); got != "wan" {
			t.Fatalf("restart lost wan: %q", got)
		}
		if matches, _ := filepath.Glob(filepath.Join(app.paths.ConfigsRoot, ".preferences-*")); len(matches) != 0 {
			t.Fatalf("temporary files leaked: %v", matches)
		}
		if other := newLoginTestApp(t); other.networkAccessScope() != "lan" {
			t.Fatal("scope leaked into another application")
		}
	})
	t.Run("invalid POST", func(t *testing.T) {
		app := newLoginTestApp(t)
		handler, _ := networkAccessTestHandler(app)
		for _, body := range []string{`{"scope":"internet"}`, `{"scope":""}`, `{"scope":"WAN"}`, `{}`, `null`, `{"scope":null}`} {
			rr := networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessLANPeer, "", body)
			var payload map[string]any
			_ = json.Unmarshal(rr.Body.Bytes(), &payload)
			params, _ := payload["params"].(map[string]any)
			if rr.Code != 400 || payload["code"] != i18n.ConfigFieldInvalid || params["field"] != "scope" {
				t.Errorf("invalid %s: %d %s", body, rr.Code, rr.Body.String())
			}
		}
		for _, body := range []string{`{"scope":1}`, `{"scope":"wan","extra":1}`, `{"scope":"wan"}{}`, `{`} {
			if rr := networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessLANPeer, "", body); rr.Code != 400 {
				t.Errorf("malformed %s: %d", body, rr.Code)
			}
		}
		rr := networkAccessCall(app, handler, "PUT", "/api/preferences/network-access", networkAccessLANPeer, "", `{"scope":"wan"}`)
		if rr.Code != 405 || rr.Header().Get("Allow") != "GET, POST" {
			t.Fatalf("PUT: %d %v", rr.Code, rr.Header())
		}
		r := httptest.NewRequest("POST", "/api/preferences/network-access", strings.NewReader(`{"scope":"wan"}`))
		r.RemoteAddr = networkAccessLANPeer
		r.SetBasicAuth("iPhoneBackup", "correct-password")
		noCSRF := httptest.NewRecorder()
		handler.ServeHTTP(noCSRF, r)
		if noCSRF.Code != 403 {
			t.Fatalf("POST without CSRF: %d", noCSRF.Code)
		}
		if app.allowWAN.Load() {
			t.Fatal("rejected requests changed scope")
		}
		if _, err := os.Stat(app.networkAccessPath()); !os.IsNotExist(err) {
			t.Fatalf("rejected requests persisted: %v", err)
		}
	})
	t.Run("write failure keeps lan", func(t *testing.T) {
		app := newLoginTestApp(t)
		handler, _ := networkAccessTestHandler(app)
		// A non-empty destination directory forces the rename to fail.
		if err := os.MkdirAll(filepath.Join(app.networkAccessPath(), "sentinel"), 0700); err != nil {
			t.Fatal(err)
		}
		rr := networkAccessCall(app, handler, "POST", "/api/preferences/network-access", networkAccessLANPeer, "", `{"scope":"wan"}`)
		if rr.Code != 500 || !strings.Contains(rr.Body.String(), i18n.ConfigSaveFailed) || app.allowWAN.Load() {
			t.Fatalf("failed save: %d %s", rr.Code, rr.Body.String())
		}
	})
}

func TestNetworkAccessSessionFields(t *testing.T) {
	app, cookie := webUITestApplication(t)
	for _, tc := range []struct {
		wan    bool
		remote string
		scope  string
		local  bool
	}{
		{false, networkAccessLANPeer, "lan", true},
		{true, networkAccessPublicPeer, "wan", false},
	} {
		app.allowWAN.Store(tc.wan)
		r := httptest.NewRequest("GET", "/api/webui-session", nil)
		r.RemoteAddr = tc.remote
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		app.authManager.Middleware(app.csrfManager.Middleware(http.HandlerFunc(app.handleWebUISession))).ServeHTTP(w, r)
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 {
			t.Fatalf("session: %d %v", w.Code, err)
		}
		if result["network_access"] != tc.scope || result["client_local"] != tc.local {
			t.Fatalf("session fields: %#v", result)
		}
	}
}
