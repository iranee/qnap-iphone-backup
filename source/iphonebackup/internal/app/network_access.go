package app

import (
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"iphonebackup/internal/i18n"
)

const (
	networkAccessLAN = "lan"
	networkAccessWAN = "wan"
	// 外网扫描会持续触发拒绝；全局每分钟最多写一条，附带累计次数。
	wanRejectLogInterval = time.Minute
	wanRejectPathLimit   = 200
)

// 运营商级 NAT 地址段，Tailscale 等组网 VPN 也用它分配地址。
var carrierGradeNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

// 生产环境为空；测试把 httptest 默认来源地址登记为局域网客户端。
var extraLocalNetworkPrefixes []netip.Prefix

type networkAccessPreference struct {
	Scope string `json:"scope"`
}

func validNetworkAccessScope(scope string) bool {
	return scope == networkAccessLAN || scope == networkAccessWAN
}

func (app *application) networkAccessPath() string {
	return filepath.Join(app.paths.ConfigsRoot, "network-access.json")
}

// Called only by the constructor. A missing, unreadable or invalid file means
// "lan"; startup never writes the file, so upgrades default to local-only.
func (app *application) initializeNetworkAccess() {
	app.allowWAN.Store(false)
	data, err := os.ReadFile(app.networkAccessPath())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var preference networkAccessPreference
	if err == nil {
		err = decodeStrictJSON(data, &preference)
		if err == nil && !validNetworkAccessScope(preference.Scope) {
			err = errors.New("unsupported network access scope")
		}
	}
	if err != nil {
		log.Printf("event=network_access.load_failed scope=lan error=%v", err)
		return
	}
	app.allowWAN.Store(preference.Scope == networkAccessWAN)
}

func (app *application) networkAccessScope() string {
	if app.allowWAN.Load() {
		return networkAccessWAN
	}
	return networkAccessLAN
}

// The rename in writePreferenceFile is the commit point; the runtime switch
// changes only after the file is in place.
func (app *application) saveNetworkAccess(scope string) error {
	if !validNetworkAccessScope(scope) {
		return i18n.NewError(i18n.ConfigFieldInvalid, map[string]any{"field": "scope"})
	}
	app.networkAccessMu.Lock()
	defer app.networkAccessMu.Unlock()
	if err := writePreferenceFile(app.networkAccessPath(), networkAccessPreference{Scope: scope}); err != nil {
		return err
	}
	app.allowWAN.Store(scope == networkAccessWAN)
	return nil
}

func parseNetworkAddress(value string) (netip.Addr, bool) {
	value = strings.TrimSpace(value)
	if addrPort, err := netip.ParseAddrPort(value); err == nil {
		return addrPort.Addr().Unmap(), true
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		return addr.Unmap(), true
	}
	return netip.Addr{}, false
}

// Loopback, RFC 1918/ULA, link-local and 100.64.0.0/10 count as the local network.
func isLocalNetworkAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || carrierGradeNATPrefix.Contains(addr) {
		return true
	}
	for _, prefix := range extraLocalNetworkPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// requestClientAddress returns the address used for the access decision.
// Forwarding headers are trusted from any local-network peer, because QNAP
// reverse proxies (QTS, Container Station) connect from 172.17.x or the NAS's
// LAN address. A local peer can only make itself look remote this way; headers
// from internet peers are ignored to prevent spoofing.
func requestClientAddress(r *http.Request) (netip.Addr, bool) {
	peer, ok := parseNetworkAddress(r.RemoteAddr)
	if !ok || !isLocalNetworkAddress(peer) {
		return peer, ok
	}
	if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
		// Proxies append the real source; anything a client forged sits further left.
		entries := strings.Split(strings.Join(values, ","), ",")
		for i := len(entries) - 1; i >= 0; i-- {
			if entry := strings.TrimSpace(entries[i]); entry != "" {
				return parseNetworkAddress(entry)
			}
		}
		return netip.Addr{}, false
	}
	if values := r.Header.Values("X-Real-IP"); len(values) > 0 {
		return parseNetworkAddress(values[len(values)-1])
	}
	return peer, true
}

func isLocalRequest(r *http.Request) bool {
	addr, ok := requestClientAddress(r)
	return ok && isLocalNetworkAddress(addr)
}

// Mounted inside securityHeaders/language/locale so the rejection is localized
// and carries the security headers; every page, API, /login, /healthz and
// static asset is behind it.
func (app *application) networkAccessMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app.allowWAN.Load() || isLocalRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		app.logWANRejected(r)
		writeNetworkAccessDenied(w, r)
	})
}

func writeNetworkAccessDenied(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	page := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		strings.Contains(strings.Join(r.Header.Values("Accept"), ","), "text/html") &&
		!strings.HasPrefix(r.URL.Path, "/api/")
	if !page {
		writeError(w, http.StatusForbidden, i18n.NetworkAccessLanOnly)
		return
	}
	locale := w.Header().Get("Content-Language")
	if locale == "" {
		locale = i18n.ResolveRequest(r)
	}
	text := html.EscapeString(i18n.Text(locale, i18n.NetworkAccessLanOnly, nil))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	if r.Method == http.MethodGet {
		fmt.Fprintf(w, "<!doctype html>\n<html lang=\"%s\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>%s</title></head><body><p>%s</p></body></html>\n", html.EscapeString(locale), text, text)
	}
}

// wanRejectLog throttles rejection logging globally; it is touched only on the
// rejection path, never for allowed requests.
type wanRejectLog struct {
	mu    sync.Mutex
	last  time.Time
	count int
}

func (app *application) logWANRejected(r *http.Request) {
	now := app.nowTime()
	app.wanRejectLog.mu.Lock()
	app.wanRejectLog.count++
	if !app.wanRejectLog.last.IsZero() && now.Sub(app.wanRejectLog.last) < wanRejectLogInterval {
		app.wanRejectLog.mu.Unlock()
		return
	}
	count := app.wanRejectLog.count
	app.wanRejectLog.count, app.wanRejectLog.last = 0, now
	app.wanRejectLog.mu.Unlock()
	ip := r.RemoteAddr
	if addr, ok := requestClientAddress(r); ok {
		ip = addr.String()
	}
	path := r.URL.Path
	if len(path) > wanRejectPathLimit {
		path = path[:wanRejectPathLimit]
	}
	log.Printf("event=http.wan_rejected ip=%q path=%q rejected_since_last_log=%d", ip, path, count)
}

// Registered only inside the existing auth + CSRF + request-size chain.
func (app *application) handleNetworkAccessPreference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope := app.networkAccessScope()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var preference networkAccessPreference
		if err := decodeRequestJSON(r, &preference); err != nil {
			writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
			return
		}
		if !validNetworkAccessScope(preference.Scope) {
			writeJSON(w, http.StatusBadRequest, apiMessage(w, i18n.ConfigFieldInvalid, map[string]any{"field": "scope"}, true))
			return
		}
		if err := app.saveNetworkAccess(preference.Scope); err != nil {
			writeOperationError(w, http.StatusInternalServerError, err, i18n.ConfigSaveFailed)
			return
		}
		scope = preference.Scope
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scope": scope, "client_local": isLocalRequest(r)})
}
