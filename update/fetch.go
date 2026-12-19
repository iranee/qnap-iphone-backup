package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	manifestTimeout = 20 * time.Second
	downloadTimeout = 30 * time.Minute
	maxRedirects    = 5
	userAgent       = "iphonebackup-update"
)

// defaultHTTPClient 不设整体超时（大文件下载靠 context 限时），只限制各阶段等待。
var defaultHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          2,
		ForceAttemptHTTP2:     true,
	},
}

func readFull(reader io.Reader, buffer []byte) (int, error) {
	n, err := io.ReadFull(reader, buffer)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return n, nil
	}
	return n, err
}

// normalizeHost 把主机名转成小写并去掉该协议的默认端口（https 为 443，http 为 80）。
func normalizeHost(host, scheme string) string {
	port := ":443"
	if scheme == "http" {
		port = ":80"
	}
	return strings.TrimSuffix(strings.ToLower(host), port)
}

func hostAllowed(target *url.URL, allowed []string) bool {
	host := normalizeHost(target.Host, target.Scheme)
	for _, candidate := range allowed {
		if host != "" && host == normalizeHost(candidate, target.Scheme) {
			return true
		}
	}
	return false
}

// clientWithRedirects 复制调用方的客户端并装上重定向白名单；
// 被拒绝的重定向按内容不合法处理，日志里只留协议和主机（重定向地址可能带签名）。
func clientWithRedirects(cfg Config, allowed []string) *http.Client {
	base := cfg.Client
	client := *base
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return invalidf("too many redirects")
		}
		if !cfg.allowedRedirect(req.URL) || !hostAllowed(req.URL, allowed) {
			return invalidf("redirect to %s://%s is not allowed", req.URL.Scheme, req.URL.Host)
		}
		return nil
	}
	return &client
}

// requestError 归类请求错误，并去掉 url.Error 里可能带签名参数的完整地址。
func requestError(err error) error {
	if errors.Is(err, ErrInvalid) {
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			return wrapped.Err
		}
		return err
	}
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		err = wrapped.Err
	}
	return fmt.Errorf("%w: %v", ErrNetwork, err)
}

func (cfg Config) sourceURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > maxURLBytes || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" {
		return nil, invalidf("address is not a plain update URL")
	}
	if cfg.LocalTest {
		ip := net.ParseIP(parsed.Hostname())
		if (parsed.Scheme != "http" && parsed.Scheme != "https") || ip == nil || (!ip.IsLoopback() && !ip.IsPrivate()) {
			return nil, invalidf("local test requires a loopback or private IP address")
		}
	} else if parsed.Scheme != "https" {
		return nil, invalidf("address is not a plain https URL")
	}
	return parsed, nil
}

func sameOrigin(left, right *url.URL) bool {
	port := func(target *url.URL) string {
		if value := target.Port(); value != "" {
			return value
		}
		if target.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return left.Scheme == right.Scheme && strings.EqualFold(left.Hostname(), right.Hostname()) && port(left) == port(right)
}

func (cfg Config) allowedRedirect(target *url.URL) bool {
	if _, err := cfg.sourceURL(target.String()); err != nil {
		return false
	}
	if !cfg.LocalTest {
		return true
	}
	manifest, err := cfg.sourceURL(cfg.ManifestURL)
	return err == nil && sameOrigin(manifest, target)
}

// FetchManifest 下载并校验版本清单。ctx 没有期限时使用 20 秒超时。
func FetchManifest(ctx context.Context, cfg Config) (*Manifest, error) {
	cfg = cfg.normalized()
	target, err := cfg.sourceURL(cfg.ManifestURL)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if cfg.LocalTest {
		if err := validateReleaseURL(cfg.ReleasePrefix, cfg, false); err != nil {
			return nil, err
		}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, manifestTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, invalidf("manifest request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", userAgent)
	client := clientWithRedirects(cfg, append([]string{target.Host}, cfg.AllowedHosts...))
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: manifest HTTP status %d", ErrNetwork, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read manifest: %v", ErrNetwork, err)
	}
	return ParseManifest(data, cfg)
}

// Download 把热更新包下载到 dest（必须尚不存在），边下边算 SHA256；
// 大小或哈希不符时返回 ErrInvalid 并删除已写入的文件。ctx 没有期限时使用 30 分钟超时。
func Download(ctx context.Context, cfg Config, hot HotUpdate, dest string) (err error) {
	cfg = cfg.normalized()
	if err := validateHotUpdate(hot, cfg); err != nil {
		return err
	}
	target, err := cfg.sourceURL(hot.URL)
	if err != nil {
		return err
	}
	if !hostAllowed(target, cfg.AllowedHosts) {
		return invalidf("download host %s is not allowed", target.Host)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, downloadTimeout)
		defer cancel()
	}
	file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return wrapWriteError(fmt.Errorf("create download file: %w", err))
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = wrapWriteError(fmt.Errorf("close download file: %w", closeErr))
		}
		if err != nil {
			_ = os.Remove(dest)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return invalidf("download request: %v", err)
	}
	// 包本身就是 gzip；禁止传输层再做一次透明解压，否则大小和哈希都会对不上。
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", userAgent)
	resp, err := clientWithRedirects(cfg, cfg.AllowedHosts).Do(req)
	if err != nil {
		return requestError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: download HTTP status %d", ErrNetwork, resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != hot.Size {
		return invalidf("download size %d does not match manifest size %d", resp.ContentLength, hot.Size)
	}
	hash := sha256.New()
	buffer := make([]byte, 256<<10)
	var written int64
	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			written += int64(n)
			if written > hot.Size {
				return invalidf("download is larger than manifest size %d", hot.Size)
			}
			hash.Write(buffer[:n])
			if _, writeErr := file.Write(buffer[:n]); writeErr != nil {
				return wrapWriteError(fmt.Errorf("write download file: %w", writeErr))
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("%w: read download: %v", ErrNetwork, readErr)
		}
	}
	if written != hot.Size {
		return invalidf("download size %d does not match manifest size %d", written, hot.Size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != hot.SHA256 {
		return invalidf("download SHA-256 does not match the manifest")
	}
	if err := file.Sync(); err != nil {
		return wrapWriteError(fmt.Errorf("sync download file: %w", err))
	}
	return nil
}
