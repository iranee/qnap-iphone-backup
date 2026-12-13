package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"iphonebackup/internal/persistence"
)

const authSessionsSchemaVersion = 1

// 文件里只存令牌的 SHA-256，拿到文件也换不回浏览器里的 cookie。
type authSessionsFile struct {
	SchemaVersion int                 `json:"schema_version"`
	Binding       string              `json:"binding"`
	Sessions      []authStoredSession `json:"sessions"`
}

type authStoredSession struct {
	KeySHA256 string    `json:"key_sha256"`
	Expires   time.Time `json:"expires"`
}

// 管理员密码换掉后绑定值随之改变，旧的免登录记录整体作废。
func (a *authManager) sessionBinding() string {
	if a.accountMode() {
		return a.accountSessionBinding()
	}
	sum := sha256.Sum256(append([]byte("iPhoneBackup-remembered-session-v1\x00"), a.passwordHash[:]...))
	return hex.EncodeToString(sum[:])
}

// loadRememberedSessions 记下会话文件位置并读回未过期的会话；文件损坏时返回错误，从空列表开始。
func (a *authManager) loadRememberedSessions(path string, now time.Time) error {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.sessionsFile = path
	data, err := persistence.ReadSecretFile(path, 256<<10, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read remembered sessions: %w", err)
	}
	var stored authSessionsFile
	if err := decodeStrictJSON(data, &stored); err != nil {
		return fmt.Errorf("parse remembered sessions: %w", err)
	}
	if stored.SchemaVersion != authSessionsSchemaVersion {
		return fmt.Errorf("unsupported remembered sessions schema_version: %d", stored.SchemaVersion)
	}
	if binding := a.sessionBinding(); binding == "" || stored.Binding != binding {
		return nil
	}
	if a.remembered == nil {
		a.remembered = make(map[[32]byte]struct{})
	}
	for _, item := range stored.Sessions {
		raw, err := hex.DecodeString(item.KeySHA256)
		if err != nil || len(raw) != sha256.Size || !now.Before(item.Expires) || item.Expires.After(now.Add(authRememberLifetime)) || len(a.sessions) >= maxAuthSessions {
			continue
		}
		var key [32]byte
		copy(key[:], raw)
		a.sessions[key] = item.Expires
		a.remembered[key] = struct{}{}
	}
	return nil
}

// saveRememberedSessionsLocked 调用者必须持有 sessionMu。
func (a *authManager) saveRememberedSessionsLocked(now time.Time) error {
	if a.sessionsFile == "" {
		return nil
	}
	stored := authSessionsFile{SchemaVersion: authSessionsSchemaVersion, Binding: a.sessionBinding(), Sessions: []authStoredSession{}}
	for key := range a.remembered {
		expires, ok := a.sessions[key]
		if !ok || !now.Before(expires) {
			continue
		}
		stored.Sessions = append(stored.Sessions, authStoredSession{KeySHA256: hex.EncodeToString(key[:]), Expires: expires.UTC()})
	}
	sort.Slice(stored.Sessions, func(i, j int) bool { return stored.Sessions[i].KeySHA256 < stored.Sessions[j].KeySHA256 })
	encoded, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	return persistence.WriteFileAtomic(a.sessionsFile, append(bytes.TrimRight(encoded, "\n"), '\n'), 0o600)
}
