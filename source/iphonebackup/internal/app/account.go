package app

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"iphonebackup/internal/i18n"
	"iphonebackup/internal/persistence"
)

const (
	accountSchemaVersion = 1
	accountAlgorithm     = "pbkdf2-sha256"
	// 每核对一次密码都要算这么多轮；NAS 的处理器慢，轮数太多登录时要等。
	accountDefaultIterations = 100000
	accountMaxIterations     = 10000000
	accountUsernameMaxRunes  = 32
	accountPasswordMinRunes  = 8
	accountPasswordMaxRunes  = 128
	accountPasswordMaxBytes  = 4096
	// 自建账户只由 QNAP 服务脚本打开，登录页“忘记密码”里展示的就是这条命令。
	accountResetCommand = "sudo /etc/init.d/iphone-backup.sh reset-password"
)

// 文件里只有加盐后反复计算得到的摘要，从文件看不到也推不回密码。
type accountRecord struct {
	SchemaVersion int    `json:"schema_version"`
	Username      string `json:"username"`
	Algorithm     string `json:"algorithm"`
	Iterations    int    `json:"iterations"`
	Salt          string `json:"salt"`
	Hash          string `json:"hash"`

	salt []byte
	hash []byte
}

type accountStore struct {
	path       string
	iterations int
	mu         sync.Mutex
	record     *accountRecord
	// 摘要计算很耗处理器，排队逐个算，反复试密码也只占一个核。
	verifyMu sync.Mutex
}

func newAccountStore(path string) *accountStore {
	return &accountStore{path: path, iterations: accountDefaultIterations}
}

func (s *accountStore) sessionsFile() string {
	return filepath.Join(filepath.Dir(s.path), "auth_sessions.json")
}

func (s *accountStore) cached() *accountRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record
}

// current 每次都确认文件还在：用命令删掉账户文件后不用重启就不再需要登录。
// removed 为真表示这一次才发现账户被清除。
func (s *accountStore) current() (record *accountRecord, removed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, statErr := os.Lstat(s.path); errors.Is(statErr, os.ErrNotExist) {
		removed = s.record != nil
		s.record = nil
		return nil, removed, nil
	} else if statErr != nil {
		return s.record, false, statErr
	}
	if s.record == nil {
		loaded, err := readAccountRecord(s.path)
		if err != nil {
			return nil, false, err
		}
		s.record = loaded
	}
	return s.record, false, nil
}

func readAccountRecord(path string) (*accountRecord, error) {
	data, err := persistence.ReadSecretFile(path, 4<<10, true)
	if err != nil {
		return nil, fmt.Errorf("read account file: %w", err)
	}
	var record accountRecord
	if err := decodeStrictJSON(data, &record); err != nil {
		return nil, fmt.Errorf("parse account file: %w", err)
	}
	if record.SchemaVersion != accountSchemaVersion || record.Algorithm != accountAlgorithm {
		return nil, fmt.Errorf("unsupported account file: schema_version=%d algorithm=%q", record.SchemaVersion, record.Algorithm)
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(record.Salt)
	hash, hashErr := base64.RawStdEncoding.DecodeString(record.Hash)
	if saltErr != nil || hashErr != nil || len(salt) < 16 || len(hash) != sha256.Size || record.Iterations < 1 || record.Iterations > accountMaxIterations || !validAccountUsername(record.Username) {
		return nil, errors.New("invalid account file")
	}
	record.salt, record.hash = salt, hash
	return &record, nil
}

// build 用新的盐算出摘要，返回账户记录和要写进文件的内容。
func (s *accountStore) build(username, password string) (*accountRecord, []byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("generate account salt: %w", err)
	}
	s.verifyMu.Lock()
	hash, err := pbkdf2.Key(sha256.New, password, salt, s.iterations, sha256.Size)
	s.verifyMu.Unlock()
	if err != nil {
		return nil, nil, fmt.Errorf("derive account password digest: %w", err)
	}
	record := &accountRecord{
		SchemaVersion: accountSchemaVersion,
		Username:      username,
		Algorithm:     accountAlgorithm,
		Iterations:    s.iterations,
		Salt:          base64.RawStdEncoding.EncodeToString(salt),
		Hash:          base64.RawStdEncoding.EncodeToString(hash),
		salt:          salt,
		hash:          hash,
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return record, append(encoded, '\n'), nil
}

// create 在已有账户时返回 false，不覆盖先创建的那一个。
func (s *accountStore) create(username, password string) (bool, error) {
	record, encoded, err := s.build(username, password)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := persistence.EnsurePrivateDirectory(filepath.Dir(s.path)); err != nil {
		return false, err
	}
	created, err := persistence.CreatePrivateFile(s.path, encoded)
	if created {
		s.record = record
	}
	return created, err
}

// replace 给已有账户换密码：整个文件一次换掉，中途断电只会留下旧的或新的。
func (s *accountStore) replace(username, password string) error {
	record, encoded, err := s.build(username, password)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := persistence.WriteFileAtomic(s.path, encoded, 0o600); err != nil {
		return err
	}
	s.record = record
	return nil
}

func (s *accountStore) remove() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.record = nil
	return nil
}

func (s *accountStore) verify(record *accountRecord, username, password string) bool {
	s.verifyMu.Lock()
	defer s.verifyMu.Unlock()
	derived, err := pbkdf2.Key(sha256.New, password, record.salt, record.Iterations, len(record.hash))
	if err != nil {
		return false
	}
	given := sha256.Sum256([]byte(normalizeAccountUsername(username)))
	want := sha256.Sum256([]byte(normalizeAccountUsername(record.Username)))
	return subtle.ConstantTimeCompare(given[:], want[:])&subtle.ConstantTimeCompare(derived, record.hash) == 1
}

// 用户名不区分大小写，免得手机输入法自动改了首字母就登录不上。
func normalizeAccountUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func validAccountUsername(username string) bool {
	if username == "" || !utf8.ValidString(username) || utf8.RuneCountInString(username) > accountUsernameMaxRunes {
		return false
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// newAccountProblem 返回要提示给用户的消息码，没有问题时返回空串。
func newAccountProblem(username, password, confirm string) string {
	if !validAccountUsername(username) {
		return i18n.AccountUsernameInvalid
	}
	if length := utf8.RuneCountInString(password); !utf8.ValidString(password) || length < accountPasswordMinRunes || length > accountPasswordMaxRunes {
		return i18n.AccountPasswordLength
	}
	if password != confirm {
		return i18n.AccountPasswordMismatch
	}
	return ""
}

func (a *authManager) accountMode() bool { return a != nil && a.account != nil }

// accountState 返回当前账户；还没有创建时返回 nil。
func (a *authManager) accountState() (*accountRecord, error) {
	record, removed, err := a.account.current()
	if removed {
		a.dropSessions()
		log.Printf("event=auth.account_reset The account file was removed; the web page no longer asks for sign-in")
	}
	return record, err
}

func (a *authManager) accountSessionBinding() string {
	record := a.account.cached()
	if record == nil {
		return ""
	}
	sum := sha256.Sum256(append(append([]byte("iPhoneBackup-remembered-session-v2\x00"), record.salt...), record.hash...))
	return hex.EncodeToString(sum[:])
}

// dropSessions 账户被清除后，所有已登录的浏览器一并退出。
func (a *authManager) dropSessions() {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.sessions = make(map[[32]byte]time.Time)
	a.remembered = nil
	if a.sessionsFile == "" {
		return
	}
	if err := os.Remove(a.sessionsFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("event=auth.remembered_sessions_remove_failed error=%v", err)
	}
}

// displayName 是界面上显示的登录名。
func (a *authManager) displayName() string {
	if a.accountMode() {
		if record := a.account.cached(); record != nil {
			return record.Username
		}
	}
	return basicAuthUsername
}

// accountSignIn 核对登录页提交的用户名和密码。
// 通过时消息码为空；否则返回要显示的状态码和消息码。
func (a *authManager) accountSignIn(username, password string) (int, string) {
	record, err := a.accountState()
	if err != nil || record == nil {
		if err != nil {
			log.Printf("event=auth.account_unreadable error=%v", err)
		}
		return http.StatusServiceUnavailable, i18n.LoginUnavailable
	}
	if len(password) > accountPasswordMaxBytes || !a.account.verify(record, username, password) {
		return http.StatusUnauthorized, i18n.LoginInvalidAccount
	}
	if record.Iterations != a.account.iterations {
		a.accountResave(record.Username, password)
	}
	return http.StatusOK, ""
}

// accountResave 把按旧轮数保存的账户换成现在的轮数，密码不变，之后核对就快了。
// 只在刚核对通过时调用；没换成也不影响这次登录。
func (a *authManager) accountResave(username, password string) {
	if err := a.account.replace(username, password); err != nil {
		log.Printf("event=auth.account_resave_failed error=%v", err)
		return
	}
	// 保持登录的记录和账户文件绑在一起，跟着重写一遍，已登录的浏览器不受影响。
	a.sessionMu.Lock()
	err := a.saveRememberedSessionsLocked(time.Now())
	a.sessionMu.Unlock()
	if err != nil {
		log.Printf("event=auth.remembered_sessions_save_failed error=%v", err)
	}
	log.Printf("event=auth.account_resaved The account file was saved again with the current digest rounds; the password is unchanged")
}

// accountCreate 创建用户名和密码，之后打开页面就要登录。
func (a *authManager) accountCreate(username, password, confirm string) (int, string) {
	record, err := a.accountState()
	if err != nil {
		log.Printf("event=auth.account_unreadable error=%v", err)
		return http.StatusServiceUnavailable, i18n.LoginUnavailable
	}
	if record != nil {
		return http.StatusConflict, i18n.AccountAlreadyCreated
	}
	if code := newAccountProblem(username, password, confirm); code != "" {
		return http.StatusBadRequest, code
	}
	created, err := a.account.create(username, password)
	if !created {
		if err != nil {
			log.Printf("event=auth.account_create_failed error=%v", err)
			return http.StatusInternalServerError, i18n.LoginUnavailable
		}
		// 两个浏览器同时创建时，只留先到的那个。
		return http.StatusConflict, i18n.AccountAlreadyCreated
	}
	if err != nil {
		log.Printf("event=auth.account_create_sync_failed error=%v", err)
	}
	log.Printf("event=auth.account_created The username and password were created in the web page; sign-in is now required")
	return http.StatusOK, ""
}

// accountChangePassword 把密码换成新输入的；和现在的密码一样时不改动，changed 为假。
func (a *authManager) accountChangePassword(password, confirm string) (status int, code string, changed bool) {
	record, err := a.accountState()
	if err != nil {
		log.Printf("event=auth.account_unreadable error=%v", err)
		return http.StatusServiceUnavailable, i18n.LoginUnavailable, false
	}
	if record == nil {
		return http.StatusNotFound, i18n.NotFound, false
	}
	if code := newAccountProblem(record.Username, password, confirm); code != "" {
		return http.StatusBadRequest, code, false
	}
	if a.account.verify(record, record.Username, password) {
		return http.StatusOK, "", false
	}
	if err := a.account.replace(record.Username, password); err != nil {
		log.Printf("event=auth.account_password_change_failed error=%v", err)
		return http.StatusInternalServerError, i18n.OperationFailed, false
	}
	log.Printf("event=auth.account_password_changed The password was changed in the web page; other browsers must sign in again")
	return http.StatusOK, "", true
}

func (a *authManager) sessionRemembered(token string) bool {
	key, ok := sessionKey(token)
	if !ok {
		return false
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	_, remembered := a.remembered[key]
	return remembered
}

// accountDisable 核对密码后删除账户，之后打开页面不再需要登录。
func (a *authManager) accountDisable(password string) (int, string) {
	record, err := a.accountState()
	if err != nil {
		log.Printf("event=auth.account_unreadable error=%v", err)
		return http.StatusServiceUnavailable, i18n.LoginUnavailable
	}
	if record == nil {
		return http.StatusOK, ""
	}
	if len(password) > accountPasswordMaxBytes || !a.account.verify(record, record.Username, password) {
		// 不用 401：页面把 401 当成登录失效，会跳去登录页。
		return http.StatusForbidden, i18n.AccountPasswordWrong
	}
	if err := a.account.remove(); err != nil {
		log.Printf("event=auth.account_remove_failed error=%v", err)
		return http.StatusInternalServerError, i18n.OperationFailed
	}
	a.dropSessions()
	log.Printf("event=auth.account_removed Sign-in was turned off in the web page")
	return http.StatusOK, ""
}

type accountRequest struct {
	Username        string `json:"username"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"password_confirm"`
}

// handleAccount 对应系统设置里的“用户”：POST 创建用户名和密码并开启登录，PUT 换密码，DELETE 核对密码后关闭登录。
func (app *application) handleAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	auth := app.authManager
	if !auth.accountMode() {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	var request accountRequest
	if err := decodeRequestJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if r.Method == http.MethodDelete {
		if status, code := auth.accountDisable(request.Password); code != "" {
			writeError(w, status, code)
			return
		}
		clearAuthSessionCookie(w, r)
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	if r.Method == http.MethodPut {
		status, code, changed := auth.accountChangePassword(request.Password, request.PasswordConfirm)
		if code != "" {
			writeError(w, status, code)
			return
		}
		if changed {
			// 换了密码，其他浏览器都要重新登录；正在操作的这个浏览器接着用。
			remember := false
			if cookie, err := r.Cookie(authSessionCookieName); err == nil {
				remember = auth.sessionRemembered(cookie.Value)
			}
			auth.dropSessions()
			token, err := auth.issueSession(time.Now(), remember)
			if err != nil {
				log.Printf("event=auth.session_create_failed error=%v", err)
				writeError(w, http.StatusInternalServerError, i18n.LoginUnavailable)
				return
			}
			setAuthSessionCookie(w, r, token, remember)
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "username": auth.displayName(), "changed": changed})
		return
	}
	if status, code := auth.accountCreate(strings.TrimSpace(request.Username), request.Password, request.PasswordConfirm); code != "" {
		writeError(w, status, code)
		return
	}
	// 创建的这个浏览器直接算已登录，不用马上再输一遍。
	token, err := auth.issueSession(time.Now(), false)
	if err != nil {
		log.Printf("event=auth.session_create_failed error=%v", err)
		writeError(w, http.StatusInternalServerError, i18n.LoginUnavailable)
		return
	}
	setAuthSessionCookie(w, r, token, false)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "username": auth.displayName()})
}
