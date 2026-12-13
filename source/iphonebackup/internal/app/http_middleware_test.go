package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func performRequest(handler http.Handler, method, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func testAuthManager(password string) *authManager {
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	manager := newBootstrapAuthManager(cfg)
	manager.passwordHash = sha256.Sum256([]byte(password))
	return manager
}

func TestAuthProtectsCompleteRouteTreeExceptHealth(t *testing.T) {
	protected := testAuthManager("correct-password").Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	if got := performRequest(protected, "GET", "/", nil, nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("无凭据应返回 401，得到 %d", got)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("正确凭据应通过，得到 %d", rr.Code)
	}
}

func TestRouteTreeAuthAndCSRFWiring(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.authManager = testAuthManager("correct-password")
	app.csrfManager = &csrfManager{token: "installation-token"}
	handler := app.setupRoutes()

	if got := performRequest(handler, "GET", "/healthz", nil, nil).Code; got != http.StatusOK {
		t.Fatalf("healthz 必须免认证，得到 %d", got)
	}
	if got := performRequest(handler, "GET", "/", nil, nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("首页必须受保护，得到 %d", got)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("正确认证应访问首页，得到 %d", rr.Code)
	}

	req = httptest.NewRequest("POST", "/api/notifications/test", strings.NewReader(`{"message_type":"backup_success"}`))
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("真实路由缺少 CSRF token 应返回 403，得到 %d", rr.Code)
	}
}

func TestCSRFMiddlewareRequiresExactTokenAndRejectsCrossSite(t *testing.T) {
	csrf := &csrfManager{token: "installation-token"}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := csrf.Middleware(next)
	for name, headers := range map[string]map[string]string{
		"missing": nil,
		"wrong":   {csrfHeader: "1"},
		"mismatched-origin": {
			csrfHeader: "installation-token", "Origin": "https://evil.example",
		},
		"cross-site": {
			csrfHeader: "installation-token", "Sec-Fetch-Site": "cross-site",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := performRequest(handler, "POST", "/api/action", nil, headers).Code; got != http.StatusForbidden {
				t.Fatalf("应返回 403，得到 %d", got)
			}
		})
	}
	if got := performRequest(handler, "POST", "/api/action", nil, map[string]string{csrfHeader: "installation-token", "Sec-Fetch-Site": "same-origin"}).Code; got != http.StatusNoContent {
		t.Fatalf("正确 token 应通过，得到 %d", got)
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:4312/api/action", nil)
	req.Host = "localhost:4312"
	req.Header.Set(csrfHeader, "installation-token")
	req.Header.Set("Origin", "http://127.0.0.1:4312")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("浏览器已确认 same-origin 时，代理改写 Host 不应阻断请求，得到 %d: %s", rr.Code, rr.Body.String())
	}
	if got := performRequest(handler, "GET", "/api/read", nil, nil).Code; got != http.StatusNoContent {
		t.Fatalf("GET 不要求 CSRF，得到 %d", got)
	}
}

func TestCSRFMiddlewareOriginWithoutFetchMetadata(t *testing.T) {
	csrf := &csrfManager{token: "installation-token"}
	handler := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	send := func(origin, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://192.168.1.50:18787/api/storage", strings.NewReader("{}"))
		req.Host = "192.168.1.50:18787"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if token != "" {
			req.Header.Set(csrfHeader, token)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	for _, origin := range []string{"null", "http://192.168.1.50:18787", ""} {
		if rr := send(origin, "installation-token"); rr.Code != http.StatusNoContent {
			t.Fatalf("局域网明文访问、来源为 %q 且 token 正确时应放行，得到 %d: %s", origin, rr.Code, rr.Body.String())
		}
	}
	for _, token := range []string{"", "wrong"} {
		if rr := send("null", token); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "api.csrf_invalid") {
			t.Fatalf("来源为 null 时仍须精确匹配 token，得到 %d: %s", rr.Code, rr.Body.String())
		}
	}
	rr := send("https://evil.example", "installation-token")
	body := rr.Body.String()
	if rr.Code != http.StatusForbidden || !strings.Contains(body, "api.origin_mismatch") {
		t.Fatalf("其他站点的来源应被拒绝，得到 %d: %s", rr.Code, body)
	}
	for _, want := range []string{`"origin":"https://evil.example"`, `"host":"192.168.1.50:18787"`, "reports origin https://evil.example", "reached at 192.168.1.50:18787"} {
		if !strings.Contains(body, want) {
			t.Fatalf("拒绝提示应带上实际收到的值 %q，得到 %s", want, body)
		}
	}
	if got := headerForDisplay(" a\r\nb\x00" + strings.Repeat("字", 200)); strings.ContainsAny(got, "\r\n\x00") || len([]rune(got)) != 120 {
		t.Fatalf("显示用的请求头应去掉控制字符并限长，得到 %q", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := securityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	rr := performRequest(handler, "GET", "/", nil, nil)
	for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy"} {
		if rr.Header().Get(header) == "" {
			t.Fatalf("缺少安全响应头 %s", header)
		}
	}
	policy := rr.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"img-src 'self' data: blob:", "media-src 'self' blob:", "connect-src 'self'", "object-src 'none'", "worker-src 'self'", "'wasm-unsafe-eval'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("安全策略缺少 %q", directive)
		}
	}
	if strings.Contains(policy, "*") || strings.Contains(policy, "script-src 'self' blob:") || strings.Contains(policy, "'unsafe-eval'") {
		t.Fatal("媒体预览不得放宽脚本或远程来源策略")
	}
	if strings.Contains(strings.ToLower(rr.Header().Get("Access-Control-Allow-Origin")), "*") {
		t.Fatal("不得启用宽松 CORS")
	}
}

func TestStartupMiddlewareBlocksWritesAndKeepsReadOnlyShell(t *testing.T) {
	for _, state := range []string{"initializing", "degraded", "ready", ""} {
		t.Run(state, func(t *testing.T) {
			cfg := defaultRuntimeConfig()
			cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
			app := newApplicationWithRuntime(context.Background(), cfg)
			app.startupState = state
			handler := app.startupMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			for _, path := range []string{"/", "/api/status", "/api/version", "/api/events", "/api/webui-session", "/api/webui-config/CONTROL"} {
				if got := performRequest(handler, "GET", path, nil, nil).Code; got != http.StatusNoContent {
					t.Fatalf("网页和只读状态应可用 %s: %d", path, got)
				}
			}
			want := http.StatusServiceUnavailable
			if state == "ready" || state == "" {
				want = http.StatusNoContent
			}
			for _, path := range []string{"/api/backup/CONTROL", "/api/restore/CONTROL", "/api/save-config/CONTROL", "/api/storage", "/api/remove-device/CONTROL", "/api/history/CONTROL"} {
				for _, method := range []string{"POST", "PUT", "DELETE"} {
					if got := performRequest(handler, method, path, nil, nil).Code; got != want {
						t.Fatalf("写操作 %s %s: %d，预期 %d", method, path, got, want)
					}
				}
			}
			if got := performRequest(handler, "GET", "/api/backup-index/CONTROL", nil, nil).Code; got != want {
				t.Fatalf("会启动索引任务的读取不应绕过保护: %d", got)
			}
		})
	}
}

func TestStartupRouteProtectionPreservesAuthAndCSRF(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.authManager = testAuthManager("correct-password")
	app.csrfManager = &csrfManager{token: "installation-token"}
	app.startupState = "degraded"
	handler := app.setupRoutes()
	for _, path := range []string{"/healthz", "/static/js/app.js"} {
		if got := performRequest(handler, "GET", path, nil, nil).Code; got != http.StatusOK {
			t.Fatalf("基础入口 %s 应可访问，得到 %d", path, got)
		}
	}
	if got := performRequest(handler, "GET", "/", nil, nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("保护模式不能绕过认证: %d", got)
	}
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{"GET", "/", "", http.StatusOK},
		{"GET", "/api/status", "", http.StatusOK},
		{"POST", "/api/backup/CONTROL", "", http.StatusForbidden},
		{"POST", "/api/backup/CONTROL", "installation-token", http.StatusServiceUnavailable},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.SetBasicAuth("iPhoneBackup", "correct-password")
		req.Header.Set(csrfHeader, tc.token)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != tc.want {
			t.Fatalf("%s %s: %d，预期 %d", tc.method, tc.path, rr.Code, tc.want)
		}
		if tc.path == "/api/status" && !strings.Contains(rr.Body.String(), `"startup_state":"degraded"`) {
			t.Fatalf("缺少实际启动状态: %s", rr.Body.String())
		}
	}
}

func TestBodyLimitRejectsOversizedRequests(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	})
	handler := bodyLimitMiddleware(next)
	bigConfig := bytes.NewReader(make([]byte, configBodyLimit+1))
	if got := performRequest(handler, "POST", "/api/save-config/U", bigConfig, nil).Code; got != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大配置请求应返回 413，得到 %d", got)
	}
	bigAction := bytes.NewReader(make([]byte, actionBodyLimit+1))
	if got := performRequest(handler, "POST", "/api/backup/U", bigAction, nil).Code; got != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大动作请求应返回 413，得到 %d", got)
	}
}
