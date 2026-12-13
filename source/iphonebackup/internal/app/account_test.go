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

func newAccountTestApp(t *testing.T) (*application, string) {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	app := newApplicationWithRuntime(context.Background(), cfg)
	path := filepath.Join(t.TempDir(), "var", "account.json")
	app.authManager = newAccountTestManager(t, path)
	app.csrfManager = &csrfManager{token: "installation-token"}
	return app, path
}

func newAccountTestManager(t *testing.T, path string) *authManager {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	manager := newBootstrapAuthManager(cfg)
	manager.account = newAccountStore(path)
	// 测试里少算几轮，正式运行用默认轮数。
	manager.account.iterations = 1000
	if _, _, err := manager.account.current(); err != nil {
		t.Fatal(err)
	}
	if err := manager.loadRememberedSessions(manager.account.sessionsFile(), time.Now()); err != nil {
		t.Fatal(err)
	}
	return manager
}

func accountFormRequest(handler http.Handler, fields map[string]string) *httptest.ResponseRecorder {
	form := url.Values{"csrf_token": {"installation-token"}, "next": {"/"}}
	for name, value := range fields {
		form.Set(name, value)
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept-Language", "zh-CN")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func accountPage(handler http.Handler, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Accept-Language", "zh-CN")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func accountAPIRequest(handler http.Handler, method string, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/account", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept-Language", "zh-CN")
	req.Header.Set(csrfHeader, "installation-token")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func accountBody(t *testing.T, fields map[string]string) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func createTestAccount(t *testing.T, handler http.Handler, username, password string) *http.Cookie {
	t.Helper()
	rr := accountAPIRequest(handler, http.MethodPost, accountBody(t, map[string]string{"username": username, "password": password, "password_confirm": password}), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("创建账户应成功，得到 %d %s", rr.Code, rr.Body.String())
	}
	return findSessionCookie(t, rr)
}

func accountSession(t *testing.T, handler http.Handler, cookie *http.Cookie) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/webui-session", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	session := map[string]any{}
	if rr.Code == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &session); err != nil {
			t.Fatal(err)
		}
	}
	return rr.Code, session
}

func TestAccountOffByDefaultOpensWithoutLogin(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()

	if rr := accountPage(handler, "/", nil); rr.Code != http.StatusOK {
		t.Fatalf("还没有账户时首页应直接打开，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
	code, session := accountSession(t, handler, nil)
	if code != http.StatusOK || session["auth_enabled"] != false || session["account_supported"] != true {
		t.Fatalf("还没有账户时会话接口应报告未开启登录，得到 %d %v", code, session)
	}
	if rr := accountPage(handler, "/login", nil); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("还没有账户时登录页应转回首页，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
	// 登录页不负责创建账户，提交什么都不会生成账户文件。
	rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "password-1", "password_confirm": "password-1"})
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("还没有账户时提交登录表单应转回首页，得到 %d", rr.Code)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("登录页不得创建账户文件")
	}
}

func TestAccountCreateValidation(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()

	for _, tc := range []struct {
		name, username, password, confirm, want string
	}{
		{"用户名带空格", "my name", "password-1", "password-1", "用户名需为 1–32 个字符，且不能包含空格。"},
		{"用户名为空", "", "password-1", "password-1", "用户名需为 1–32 个字符，且不能包含空格。"},
		{"用户名过长", strings.Repeat("a", 33), "password-1", "password-1", "用户名需为 1–32 个字符，且不能包含空格。"},
		{"密码太短", "alice", "short", "short", "密码长度需为 8–128 位。"},
		{"密码太长", "alice", strings.Repeat("p", 129), strings.Repeat("p", 129), "密码长度需为 8–128 位。"},
		{"两次不一致", "alice", "password-1", "password-2", "两次输入的密码不一致。"},
	} {
		rr := accountAPIRequest(handler, http.MethodPost, accountBody(t, map[string]string{"username": tc.username, "password": tc.password, "password_confirm": tc.confirm}), nil)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), tc.want) {
			t.Fatalf("%s：应返回 400 并提示 %q，得到 %d %s", tc.name, tc.want, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), tc.password) {
			t.Fatalf("%s：响应不得回显密码", tc.name)
		}
		if len(rr.Result().Cookies()) != 0 {
			t.Fatalf("%s：输入有误时不应发会话 cookie", tc.name)
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s：输入有误时不应创建账户文件", tc.name)
		}
	}
	if got := accountAPIRequest(handler, http.MethodPost, "{broken", nil).Code; got != http.StatusBadRequest {
		t.Fatalf("格式不对的请求应返回 400，得到 %d", got)
	}
	if got := accountAPIRequest(handler, http.MethodPatch, "{}", nil).Code; got != http.StatusMethodNotAllowed {
		t.Fatalf("不支持的方法应返回 405，得到 %d", got)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/account", strings.NewReader(accountBody(t, map[string]string{"username": "alice", "password": "password-1", "password_confirm": "password-1"})))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeader, "wrong")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("错误的 CSRF token 应返回 403，得到 %d", rr.Code)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("CSRF 校验不过时不应创建账户文件")
	}
}

func TestAccountCreateStoresDigestAndSignsIn(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	rr := accountAPIRequest(handler, http.MethodPost, accountBody(t, map[string]string{"username": " Alice ", "password": "correct-password", "password_confirm": "correct-password"}), nil)
	var created struct {
		Enabled  bool   `json:"enabled"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); rr.Code != http.StatusOK || err != nil || !created.Enabled || created.Username != "Alice" {
		t.Fatalf("创建账户应返回已开启和用户名，得到 %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "correct-password") {
		t.Fatal("响应不得回显密码")
	}
	cookie := findSessionCookie(t, rr)
	if cookie.MaxAge != 0 {
		t.Fatalf("创建时发的应是浏览器会话 cookie，得到 MaxAge=%d", cookie.MaxAge)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "correct-password") || !strings.Contains(string(data), `"algorithm": "pbkdf2-sha256"`) || !strings.Contains(string(data), `"username": "Alice"`) {
		t.Fatalf("账户文件应只保存加盐摘要：%s", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("账户文件应仅所有者可读写，得到 %v %v", info.Mode().Perm(), err)
	}
	if rr := accountPage(handler, "/", cookie); rr.Code != http.StatusOK {
		t.Fatalf("创建账户的浏览器应继续可用，得到 %d", rr.Code)
	}
	if rr := accountPage(handler, "/", nil); rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/login?") {
		t.Fatalf("创建账户后其他浏览器应转到登录页，得到 %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if code, _ := accountSession(t, handler, nil); code != http.StatusUnauthorized {
		t.Fatalf("创建账户后未登录的接口应返回 401，得到 %d", code)
	}
	code, session := accountSession(t, handler, cookie)
	user, _ := session["user"].(map[string]any)
	if code != http.StatusOK || session["auth_enabled"] != true || session["account_supported"] != true || user["id"] != basicAuthUsername || user["displayName"] != "Alice" {
		t.Fatalf("会话接口应返回自建的用户名，得到 %d %v", code, session)
	}

	body := accountPage(handler, "/login", nil).Body.String()
	for _, want := range []string{`name="username"`, "输入用户名和密码以打开控制台。", "忘记密码？", accountResetCommand, `<details class="login-forgot">`, `form method="post" action="/login"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("登录页缺少 %q", want)
		}
	}
	for _, unwanted := range []string{`name="password_confirm"`, "创建并进入", "输入管理员密码"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("登录页不应出现 %q", unwanted)
		}
	}

	again := accountBody(t, map[string]string{"username": "mallory", "password": "another-password", "password_confirm": "another-password"})
	if got := accountAPIRequest(handler, http.MethodPost, again, nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("已有账户时未登录不得再创建，得到 %d", got)
	}
	if rr := accountAPIRequest(handler, http.MethodPost, again, cookie); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "账户已经创建，请直接登录。") {
		t.Fatalf("已有账户时再创建应返回 409，得到 %d", rr.Code)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(data) {
		t.Fatal("已有账户不得被再次创建覆盖")
	}
}

func TestAccountLoginChecksUsernameAndPassword(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	createTestAccount(t, handler, "Alice", "correct-password")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, fields := range []map[string]string{
		{"username": "alice", "password": "wrong-password"},
		{"username": "bob", "password": "correct-password"},
		{"username": "", "password": "correct-password"},
		{"username": "mallory", "password": "another-password", "password_confirm": "another-password"},
		{"username": "alice", "password": strings.Repeat("x", accountPasswordMaxBytes+1)},
	} {
		rr := accountFormRequest(handler, fields)
		if rr.Code != http.StatusUnauthorized || !strings.Contains(rr.Body.String(), "用户名或密码不正确。") {
			t.Fatalf("凭据 %v 应返回 401，得到 %d", fields["username"], rr.Code)
		}
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Fatal("登录表单不得改动账户文件")
	}

	rr := accountFormRequest(handler, map[string]string{"username": " ALICE ", "password": "correct-password"})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("用户名不区分大小写，应登录成功，得到 %d", rr.Code)
	}
	if cookie := findSessionCookie(t, rr); cookie.MaxAge != 0 {
		t.Fatalf("没有勾选保持登录时应发浏览器会话 cookie，得到 MaxAge=%d", cookie.MaxAge)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/webui-session", nil)
	req.SetBasicAuth("Alice", "correct-password")
	basic := httptest.NewRecorder()
	handler.ServeHTTP(basic, req)
	if basic.Code != http.StatusUnauthorized {
		t.Fatalf("自建账户只走登录页，不接受 Basic 认证，得到 %d", basic.Code)
	}
}

func TestAccountDisableNeedsPasswordAndDropsSessions(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	cookie := createTestAccount(t, handler, "alice", "correct-password")
	rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password", "remember": "1"})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("另一个浏览器应能登录，得到 %d", rr.Code)
	}
	other := findSessionCookie(t, rr)
	sessions := app.authManager.account.sessionsFile()
	if _, err := os.Stat(sessions); err != nil {
		t.Fatalf("勾选保持登录后应写入会话文件：%v", err)
	}

	if got := accountAPIRequest(handler, http.MethodDelete, accountBody(t, map[string]string{"password": "correct-password"}), nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("未登录不得关闭登录，得到 %d", got)
	}
	for _, password := range []string{"wrong-password", "", strings.Repeat("x", accountPasswordMaxBytes+1)} {
		rr := accountAPIRequest(handler, http.MethodDelete, accountBody(t, map[string]string{"password": password}), cookie)
		if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "密码不正确。") {
			t.Fatalf("密码不对时应返回 403 并提示，得到 %d %s", rr.Code, rr.Body.String())
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("密码不对时账户文件应保留：%v", err)
	}
	if rr := accountPage(handler, "/", cookie); rr.Code != http.StatusOK {
		t.Fatalf("密码不对时当前会话应继续有效，得到 %d", rr.Code)
	}

	rr = accountAPIRequest(handler, http.MethodDelete, accountBody(t, map[string]string{"password": "correct-password"}), cookie)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"enabled":false`) {
		t.Fatalf("密码正确时应关闭登录，得到 %d %s", rr.Code, rr.Body.String())
	}
	if cleared := findSessionCookie(t, rr); cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Fatalf("关闭登录后应清掉浏览器里的会话 cookie，得到 MaxAge=%d", cleared.MaxAge)
	}
	for _, file := range []string{path, sessions} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("关闭登录后应删除 %s", filepath.Base(file))
		}
	}
	if rr := accountPage(handler, "/", nil); rr.Code != http.StatusOK {
		t.Fatalf("关闭登录后首页应直接打开，得到 %d", rr.Code)
	}
	if code, session := accountSession(t, handler, nil); code != http.StatusOK || session["auth_enabled"] != false {
		t.Fatalf("关闭登录后会话接口应报告未开启登录，得到 %d %v", code, session)
	}
	if rr := accountAPIRequest(handler, http.MethodDelete, accountBody(t, map[string]string{"password": "anything"}), nil); rr.Code != http.StatusOK {
		t.Fatalf("已经关闭时再关闭应直接成功，得到 %d", rr.Code)
	}

	// 重新开启后，关闭前发出去的会话不能跟着生效。
	fresh := createTestAccount(t, handler, "alice", "correct-password")
	if rr := accountPage(handler, "/", fresh); rr.Code != http.StatusOK {
		t.Fatalf("重新开启后应能进入首页，得到 %d", rr.Code)
	}
	for _, old := range []*http.Cookie{cookie, other} {
		if rr := accountPage(handler, "/", old); rr.Code != http.StatusSeeOther {
			t.Fatalf("重新开启后旧会话不得访问，得到 %d", rr.Code)
		}
	}
}

func TestAccountResetOpensWithoutLoginAndDropsSessions(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	createTestAccount(t, handler, "alice", "correct-password")
	rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password", "remember": "1"})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("应能登录，得到 %d", rr.Code)
	}
	cookie := findSessionCookie(t, rr)
	sessions := app.authManager.account.sessionsFile()
	if _, err := os.Stat(sessions); err != nil {
		t.Fatalf("勾选保持登录后应写入会话文件：%v", err)
	}

	// 等同于在 NAS 上执行 reset-password。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rr := accountPage(handler, "/", nil); rr.Code != http.StatusOK {
		t.Fatalf("账户清除后首页应直接打开，得到 %d", rr.Code)
	}
	if _, err := os.Lstat(sessions); !os.IsNotExist(err) {
		t.Fatal("账户清除后会话文件应一并删除")
	}
	if rr := accountPage(handler, "/login", nil); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("账户清除后登录页应转回首页，得到 %d", rr.Code)
	}

	fresh := createTestAccount(t, handler, "bob", "another-password")
	if rr := accountPage(handler, "/", fresh); rr.Code != http.StatusOK {
		t.Fatalf("重新创建后应能进入首页，得到 %d", rr.Code)
	}
	if rr := accountPage(handler, "/", cookie); rr.Code != http.StatusSeeOther {
		t.Fatalf("重新创建后旧会话仍不得访问，得到 %d", rr.Code)
	}
	if rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("旧的用户名和密码应失效，得到 %d", rr.Code)
	}
}

func TestAccountRememberedSessionSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "account.json")
	now := time.Now()
	first := newAccountTestManager(t, path)
	if created, err := first.account.create("alice", "correct-password"); !created || err != nil {
		t.Fatalf("创建账户失败：%v %v", created, err)
	}
	kept, err := first.issueSession(now, true)
	if err != nil {
		t.Fatal(err)
	}
	short, err := first.issueSession(now, false)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(first.account.sessionsFile()); err != nil || strings.Contains(string(data), kept) {
		t.Fatalf("会话文件不得保存可直接使用的令牌：%v", err)
	}

	restarted := newAccountTestManager(t, path)
	if !restarted.validateSession(kept, now) || restarted.validateSession(short, now) {
		t.Fatal("重启后只有勾选保持登录的会话继续有效")
	}
	if !restarted.Authenticate("ALICE", "correct-password") || restarted.Authenticate("alice", "wrong-password") || restarted.AuthenticatePassword("correct-password") {
		t.Fatal("重启后应按账户文件核对用户名和密码")
	}

	// 账户换了以后，旧的保持登录记录不能跟着生效。
	stale, err := os.ReadFile(first.account.sessionsFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	replaced := newAccountTestManager(t, path)
	if created, err := replaced.account.create("alice", "correct-password"); !created || err != nil {
		t.Fatalf("重新创建账户失败：%v %v", created, err)
	}
	if err := os.WriteFile(replaced.account.sessionsFile(), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	if again := newAccountTestManager(t, path); again.validateSession(kept, now) {
		t.Fatal("账户重新创建后，旧的保持登录记录必须失效")
	}
}

func TestAccountSavedWithOtherRoundsIsResavedOnSignInWithoutSigningAnyoneOut(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	manager := app.authManager
	manager.account.iterations = 5000
	if created, err := manager.account.create("alice", "correct-password"); !created || err != nil {
		t.Fatalf("创建账户失败：%v %v", created, err)
	}
	manager.account.iterations = 1000
	now := time.Now()
	kept, err := manager.issueSession(now, true)
	if err != nil {
		t.Fatal(err)
	}
	rounds := func() int {
		t.Helper()
		record, err := readAccountRecord(path)
		if err != nil {
			t.Fatal(err)
		}
		return record.Iterations
	}

	if rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "wrong-password"}); rr.Code != http.StatusUnauthorized || rounds() != 5000 {
		t.Fatalf("密码不对时不得改动账户文件，得到 %d，轮数 %d", rr.Code, rounds())
	}
	if rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password"}); rr.Code != http.StatusSeeOther || rounds() != 1000 {
		t.Fatalf("登录成功后账户应按现在的轮数重新保存，得到 %d，轮数 %d", rr.Code, rounds())
	}
	if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), "correct-password") {
		t.Fatalf("重新保存的账户文件不得出现密码：%v", err)
	}
	if !manager.validateSession(kept, now) {
		t.Fatal("重新保存后，已登录的浏览器应继续可用")
	}
	restarted := newAccountTestManager(t, path)
	if !restarted.validateSession(kept, now) {
		t.Fatal("重新保存后重启，保持登录的浏览器应继续可用")
	}
	if !restarted.Authenticate("alice", "correct-password") || restarted.Authenticate("alice", "wrong-password") {
		t.Fatal("重新保存后密码不变")
	}
	if rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password"}); rr.Code != http.StatusSeeOther || rounds() != 1000 {
		t.Fatalf("轮数一致时再登录不应出错，得到 %d", rr.Code)
	}
}

func TestAccountUnreadableFileKeepsResetInstructions(t *testing.T) {
	app, path := newAccountTestApp(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	handler := app.setupRoutes()
	if rr := accountPage(handler, "/", nil); rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "/login?") {
		t.Fatalf("账户文件损坏时不得免登录打开，得到 %d", rr.Code)
	}
	body := accountPage(handler, "/login", nil).Body.String()
	if !strings.Contains(body, accountResetCommand) || strings.Contains(body, `name="password_confirm"`) {
		t.Fatal("账户文件损坏时应显示登录页和重置办法")
	}
	rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password"})
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "暂时无法登录") {
		t.Fatalf("账户文件损坏时应提示暂时无法登录，得到 %d", rr.Code)
	}
	create := accountBody(t, map[string]string{"username": "alice", "password": "correct-password", "password_confirm": "correct-password"})
	if got := accountAPIRequest(handler, http.MethodPost, create, nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("账户文件损坏时不得直接新建账户，得到 %d", got)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{broken" {
		t.Fatal("损坏的账户文件不得被覆盖")
	}
}

func TestAccountChangePasswordKeepsThisBrowserAndSignsOutOthers(t *testing.T) {
	app, path := newAccountTestApp(t)
	handler := app.setupRoutes()
	change := func(password, confirm string, cookie *http.Cookie) *httptest.ResponseRecorder {
		return accountAPIRequest(handler, http.MethodPut, accountBody(t, map[string]string{"password": password, "password_confirm": confirm}), cookie)
	}
	if rr := change("brand-new-password", "brand-new-password", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("还没开启登录时不能改密码，得到 %d %s", rr.Code, rr.Body.String())
	}
	cookie := createTestAccount(t, handler, "alice", "correct-password")
	rr := accountFormRequest(handler, map[string]string{"username": "alice", "password": "correct-password", "remember": "1"})
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("另一个浏览器应能登录，得到 %d", rr.Code)
	}
	remembered := findSessionCookie(t, rr)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := change("brand-new-password", "brand-new-password", nil).Code; got != http.StatusUnauthorized {
		t.Fatalf("未登录不得改密码，得到 %d", got)
	}
	for _, item := range []struct{ password, confirm, message string }{
		{"short", "short", "密码长度需为 8–128 位。"},
		{"", "", "密码长度需为 8–128 位。"},
		{"brand-new-password", "brand-new-passwore", "两次输入的密码不一致。"},
	} {
		rr := change(item.password, item.confirm, cookie)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), item.message) {
			t.Fatalf("新密码不合要求时应返回 400 并提示 %q，得到 %d %s", item.message, rr.Code, rr.Body.String())
		}
	}
	rr = change("correct-password", "correct-password", cookie)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"changed":false`) || len(rr.Result().Cookies()) != 0 {
		t.Fatalf("输入的还是原来的密码时不应改动，得到 %d %s", rr.Code, rr.Body.String())
	}
	if unchanged, err := os.ReadFile(path); err != nil || string(unchanged) != string(before) {
		t.Fatalf("没有改成功时账户文件应保持原样：%v", err)
	}
	for _, valid := range []*http.Cookie{cookie, remembered} {
		if rr := accountPage(handler, "/", valid); rr.Code != http.StatusOK {
			t.Fatalf("没有改成功时已登录的浏览器应继续有效，得到 %d", rr.Code)
		}
	}

	rr = change("brand-new-password", "brand-new-password", remembered)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"changed":true`) || !strings.Contains(rr.Body.String(), `"username":"alice"`) {
		t.Fatalf("输入新密码后应改成功，得到 %d %s", rr.Code, rr.Body.String())
	}
	fresh := findSessionCookie(t, rr)
	if fresh.Value == remembered.Value || fresh.MaxAge <= 0 {
		t.Fatalf("改密码的浏览器应拿到新的会话，并继续保持登录，得到 MaxAge=%d", fresh.MaxAge)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) == string(before) || strings.Contains(string(after), "brand-new-password") {
		t.Fatalf("账户文件应换成新密码的摘要，且不含密码本身：%v", err)
	}
	if rr := accountPage(handler, "/", fresh); rr.Code != http.StatusOK {
		t.Fatalf("改密码的浏览器应继续可用，得到 %d", rr.Code)
	}
	for _, old := range []*http.Cookie{cookie, remembered} {
		if rr := accountPage(handler, "/", old); rr.Code != http.StatusSeeOther {
			t.Fatalf("改密码后其他浏览器应重新登录，得到 %d", rr.Code)
		}
	}
	if app.authManager.Authenticate("alice", "correct-password") || !app.authManager.Authenticate("alice", "brand-new-password") {
		t.Fatal("改密码后只认新密码")
	}

	restarted := newAccountTestManager(t, path)
	if !restarted.validateSession(fresh.Value, time.Now()) || restarted.validateSession(remembered.Value, time.Now()) {
		t.Fatal("应用重启后只有改密码时发的新会话继续有效")
	}
}

func TestAccountModeDoesNotGenerateAdminPassword(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.AuthEnabled = true
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	cfg.AccountFile = filepath.Join(t.TempDir(), "account.json")
	paths := newAppPaths(cfg)
	manager, generated, err := newAuthManager(cfg, paths)
	if err != nil || generated != "" || !manager.accountMode() || manager.Enabled() {
		t.Fatalf("账户模式启动异常：generated=%q err=%v", generated, err)
	}
	for _, file := range []string{paths.AdminPasswordFile, paths.AuthCredentialsFile} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("账户模式不应生成 %s", filepath.Base(file))
		}
	}
	manager.account.iterations = 1000
	if created, err := manager.account.create("alice", "correct-password"); !created || err != nil {
		t.Fatalf("创建账户失败：%v %v", created, err)
	}
	if !manager.Enabled() || manager.Authenticate(basicAuthUsername, "") || manager.AuthenticatePassword("") || manager.AuthenticatePassword("correct-password") {
		t.Fatal("有账户后只认自建的用户名和密码")
	}
}
