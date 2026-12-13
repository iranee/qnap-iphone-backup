package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newLoginTestApp(t *testing.T) *application {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.authManager = testAuthManager("correct-password")
	app.csrfManager = &csrfManager{token: "installation-token"}
	return app
}

func passwordLoginRequest(handler http.Handler, password, csrfToken, next string) *httptest.ResponseRecorder {
	form := url.Values{
		"password":   {password},
		"csrf_token": {csrfToken},
		"next":       {next},
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func findSessionCookie(t *testing.T, rr *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range rr.Result().Cookies() {
		if cookie.Name == "iphonebackup_session" {
			return cookie
		}
	}
	t.Fatal("登录响应缺少 iphonebackup_session cookie")
	return nil
}

func TestBrowserNavigationRedirectsToApplicationLogin(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := performRequest(handler, http.MethodGet, "/", nil, map[string]string{"Accept": "text/html"})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("浏览器访问首页应跳转登录页，得到 %d", rr.Code)
	}
	if location := rr.Header().Get("Location"); location != "/login?next=%2F" {
		t.Fatalf("登录跳转地址错误: %q", location)
	}
	if challenge := rr.Header().Get("WWW-Authenticate"); challenge != "" {
		t.Fatalf("应用登录页不得触发浏览器 Basic Auth 弹窗: %q", challenge)
	}
}

func TestUnauthenticatedAPIRemainsJSON401WithoutBrowserChallenge(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := performRequest(handler, http.MethodGet, "/api/version", nil, map[string]string{"Accept": "application/json"})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("未认证 API 应返回 401，得到 %d", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("API 401 应返回 JSON，得到 %q", got)
	}
	if challenge := rr.Header().Get("WWW-Authenticate"); challenge != "" {
		t.Fatalf("API 401 不应触发浏览器原生登录框: %q", challenge)
	}
}

func TestBasicAuthRemainsCompatibleForAPIClients(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	req := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("现有 Basic Auth API 客户端必须继续可用，得到 %d", rr.Code)
	}
}

func TestLoginPageIsPublicAndUsesSelectedBrandCopy(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := performRequest(handler, http.MethodGet, "/login?next=%2F", nil, map[string]string{"Accept": "text/html", "Accept-Language": "zh-CN"})
	if rr.Code != http.StatusOK {
		t.Fatalf("登录页应公开访问，得到 %d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{"iPhone 备份", "输入管理员密码以打开控制台。", "/static/images/iphone-backup-b-blue.svg", "/static/css/login.css", "/static/js/login.js", `aria-labelledby="login-title"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("登录页缺少选定内容 %q", want)
		}
	}
	if strings.Contains(body, "correct-password") {
		t.Fatal("登录页不得回显管理员密码")
	}
	if strings.Contains(body, `name="username"`) || strings.Contains(body, `data-zh="用户名"`) || strings.Contains(body, `autocomplete="username"`) {
		t.Fatal("单管理员系统的登录页不应包含任何用户名字段")
	}
	if cache := rr.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("登录页必须禁止缓存，得到 %q", cache)
	}
}

func TestLoginUsesNativeFormSubmission(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := performRequest(handler, http.MethodGet, "/login", nil, map[string]string{"Accept": "text/html"})
	if rr.Code != http.StatusOK {
		t.Fatalf("登录页应正常打开，得到 %d", rr.Code)
	}
	body := rr.Body.String()
	if strings.Contains(body, `addEventListener('submit'`) {
		t.Fatal("登录应使用浏览器原生表单提交，避免客户端加载状态干扰导航")
	}
	if !strings.Contains(body, `form method="post" action="/login"`) {
		t.Fatal("登录页必须保留可无 JavaScript 工作的原生 POST 表单")
	}
}

func TestLoginRequiresCSRFAndValidCredentials(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	if got := passwordLoginRequest(handler, "correct-password", "wrong-token", "/").Code; got != http.StatusForbidden {
		t.Fatalf("错误 CSRF token 应返回 403，得到 %d", got)
	}
	if got := passwordLoginRequest(handler, "wrong-password", "installation-token", "/").Code; got != http.StatusUnauthorized {
		t.Fatalf("错误凭据应返回 401，得到 %d", got)
	}
}

func TestLoginAcceptsPasswordWithoutUsername(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := passwordLoginRequest(handler, "correct-password", "installation-token", "/")
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("唯一管理员应只用密码登录，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
}

func TestLoginAcceptsBrowserVerifiedSameOriginBehindLocalProxy(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	form := url.Values{
		"password":   {"correct-password"},
		"csrf_token": {"installation-token"},
		"next":       {"/"},
	}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:4312/login", strings.NewReader(form.Encode()))
	req.Host = "localhost:4312"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://127.0.0.1:4312")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("浏览器已确认 same-origin 时，代理改写 Host 不应阻断登录，得到 %d: %s", rr.Code, rr.Body.String())
	}
}

func TestLoginAcceptsValidCSRFWhenProxyRewritesHostAndFetchMetadataIsUnavailable(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	form := url.Values{
		"password":   {"correct-password"},
		"csrf_token": {"installation-token"},
		"next":       {"/"},
	}
	req := httptest.NewRequest(http.MethodPost, "http://internal:9000/login", strings.NewReader(form.Encode()))
	req.Host = "internal:9000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://remote.example.test:9000")
	// Chromium may omit Sec-Fetch-Site in the embedded browser. The per-installation
	// form token must remain the authoritative same-page proof for the login route.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("有效登录 CSRF token 不应因代理改写 Host 而被拒绝，得到 %d: %s", rr.Code, rr.Body.String())
	}
}

func TestLoginStillRejectsCrossSiteFetchWithValidCSRF(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	form := url.Values{
		"password":   {"correct-password"},
		"csrf_token": {"installation-token"},
		"next":       {"/"},
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("明确的跨站登录请求必须继续拒绝，得到 %d", rr.Code)
	}
}

func TestLoginSessionUnlocksBrowserAndLogoutRevokesIt(t *testing.T) {
	app := newLoginTestApp(t)
	handler := app.setupRoutes()
	login := passwordLoginRequest(handler, "correct-password", "installation-token", "/")
	if login.Code != http.StatusSeeOther || login.Header().Get("Location") != "/" {
		t.Fatalf("登录成功应跳转首页，得到 %d %q", login.Code, login.Header().Get("Location"))
	}
	cookie := findSessionCookie(t, login)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("session cookie 属性不安全: %#v", cookie)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("有效 session 应访问首页，得到 %d", rr.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Header.Set(csrfHeader, "installation-token")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(cookie)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/login" {
		t.Fatalf("登出应返回登录页，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
	cleared := findSessionCookie(t, rr)
	if cleared.MaxAge >= 0 {
		t.Fatalf("登出必须清除 session cookie: %#v", cleared)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")
	req.AddCookie(cookie)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("登出后的旧 session 不得继续访问，得到 %d", rr.Code)
	}
}

func TestLoginRejectsExternalRedirectTarget(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	rr := passwordLoginRequest(handler, "correct-password", "installation-token", "https://evil.example/")
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("外部 next 必须回退首页，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
}

func TestAuthSessionExpiresAndCanBeRevoked(t *testing.T) {
	manager := testAuthManager("correct-password")
	now := time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)
	token, err := manager.createSession(now)
	if err != nil {
		t.Fatal(err)
	}
	if !manager.validateSession(token, now.Add(time.Hour)) {
		t.Fatal("未过期 session 应有效")
	}
	if manager.validateSession(token, now.Add(13*time.Hour)) {
		t.Fatal("超过 12 小时的 session 必须失效")
	}

	token, err = manager.createSession(now)
	if err != nil {
		t.Fatal(err)
	}
	manager.revokeSession(token)
	if manager.validateSession(token, now) {
		t.Fatal("登出撤销后的 session 必须失效")
	}
}

func TestAuthenticatedPagesExposeLogoutControl(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	for path, wants := range map[string][]string{
		"/": {`name="iphonebackup-csrf" content="installation-token"`, `/static/js/app.js`},
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("iPhoneBackup", "correct-password")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s 应正常打开，得到 %d", path, rr.Code)
		}
		for _, want := range wants {
			if !strings.Contains(rr.Body.String(), want) {
				t.Errorf("%s 缺少外置退出入口约束 %q", path, want)
			}
		}
	}
	for name, wants := range map[string][]string{
		"native-platform.js": {`session?.auth_enabled !== true`, `form.method = 'POST'; form.action = '/logout'`, `field.name = 'csrf_token'`, `form.submit()`},
	} {
		source, err := os.ReadFile("webui/js/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(source), want) {
				t.Errorf("%s 缺少退出提交约束 %q", name, want)
			}
		}
	}
}

func TestNotificationsPageUsesBackControlInsteadOfLogout(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	req := httptest.NewRequest(http.MethodGet, "/notifications", nil)
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("/notifications 应正常打开，得到 %d", rr.Code)
	}
	html := rr.Body.String()
	for _, want := range []string{
		`data-back-control`,
		`href="/#sys"`,
		`data-i18n="notif.systemSettings"`,
		`#icon-arrow-left`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("通知设置页返回入口应包含 %q", want)
		}
	}
	for _, unwanted := range []string{`data-logout-control`, `logoutSession()`, `fetch('/logout'`} {
		if strings.Contains(html, unwanted) {
			t.Errorf("通知设置页不应包含退出登录实现 %q", unwanted)
		}
	}
}

func TestAuthDisabledPagesHideLogoutControl(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = false
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.csrfManager = &csrfManager{token: "installation-token"}
	handler := app.setupRoutes()

	for _, path := range []string{"/", "/notifications"} {
		rr := performRequest(handler, http.MethodGet, path, nil, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s 应正常打开，得到 %d", path, rr.Code)
		}
		if strings.Contains(rr.Body.String(), `data-logout-control`) {
			t.Fatalf("%s 在未启用登录保护时不应显示退出入口", path)
		}
	}
	rr := performRequest(handler, http.MethodGet, "/api/webui-session", nil, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("未启用登录保护时应提供会话显示状态，得到 %d", rr.Code)
	}
	var session struct {
		AuthEnabled   *bool             `json:"auth_enabled"`
		Authenticated bool              `json:"authenticated"`
		User          map[string]string `json:"user"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.AuthEnabled == nil || *session.AuthEnabled || !session.Authenticated || session.User["id"] == "" {
		t.Fatal("显示身份不能替代 auth_enabled；未启用保护时必须明确返回 false")
	}
}

func TestRememberedSessionSurvivesRestartAndFollowsPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth_sessions.json")
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	first := testAuthManager("correct-password")
	if err := first.loadRememberedSessions(path, now); err != nil {
		t.Fatal(err)
	}
	short, err := first.issueSession(now, false)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := first.issueSession(now, true)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), kept) || strings.Contains(string(data), short) {
		t.Fatal("会话文件不得保存可直接使用的令牌")
	}

	restarted := testAuthManager("correct-password")
	if err := restarted.loadRememberedSessions(path, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !restarted.validateSession(kept, now.Add(29*24*time.Hour)) {
		t.Fatal("保持登录的会话在重启后 30 天内应有效")
	}
	if restarted.validateSession(short, now.Add(time.Hour)) {
		t.Fatal("没有勾选保持登录的会话不得跨重启保留")
	}
	if restarted.validateSession(kept, now.Add(31*24*time.Hour)) {
		t.Fatal("超过 30 天必须重新登录")
	}

	changed := testAuthManager("another-password")
	if err := changed.loadRememberedSessions(path, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if changed.validateSession(kept, now.Add(time.Hour)) {
		t.Fatal("管理员密码变更后旧的保持登录必须作废")
	}

	again := testAuthManager("correct-password")
	if err := again.loadRememberedSessions(path, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	again.revokeSession(kept)
	afterLogout := testAuthManager("correct-password")
	if err := afterLogout.loadRememberedSessions(path, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if afterLogout.validateSession(kept, now.Add(time.Hour)) {
		t.Fatal("退出登录后重启也不得恢复该会话")
	}

	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := testAuthManager("correct-password")
	if err := broken.loadRememberedSessions(path, now); err == nil {
		t.Fatal("损坏的会话文件应报告错误")
	}
	if _, err := broken.issueSession(now, true); err != nil {
		t.Fatalf("会话文件损坏后仍应能登录: %v", err)
	}
}

func TestLoginRememberControlsCookieLifetime(t *testing.T) {
	handler := newLoginTestApp(t).setupRoutes()
	post := func(remember bool) *http.Cookie {
		form := url.Values{"password": {"correct-password"}, "csrf_token": {"installation-token"}, "next": {"/"}}
		if remember {
			form.Set("remember", "1")
		}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("登录应成功，得到 %d", rr.Code)
		}
		return findSessionCookie(t, rr)
	}
	if cookie := post(false); cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
		t.Fatalf("未勾选时应是关闭浏览器即失效的会话 cookie: %#v", cookie)
	}
	cookie := post(true)
	if cookie.MaxAge != 30*24*3600 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("勾选保持登录应下发 30 天且仅限本站的 cookie: %#v", cookie)
	}
}
