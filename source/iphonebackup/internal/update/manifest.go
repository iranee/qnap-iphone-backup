// Package update 实现应用在线更新的底层逻辑：读取并校验版本清单、
// 下载并核对热更新包、安全解包以及在应用根目录内原地切换文件。
// 本包只依赖标准库，不依赖 internal/app。
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultManifestURL 是正式版本清单地址。
	DefaultManifestURL = "https://raw.githubusercontent.com/iranee/qnap-iphone-backup/main/version.json"
	// DefaultReleasePrefix 是清单里所有链接必须具备的前缀。
	DefaultReleasePrefix = "https://github.com/iranee/qnap-iphone-backup/releases/"
	// ArchX8664 是当前唯一支持热更新的架构名。
	ArchX8664 = "x86_64"

	// MaxManifestBytes 是清单文件的大小上限。
	MaxManifestBytes = 256 << 10
	// MaxNotesBytes 是更新日志的长度上限。
	MaxNotesBytes = 64 << 10
	// MaxPackageBytes 是热更新包的大小上限。
	MaxPackageBytes = 256 << 20

	maxURLBytes              = 2048
	maxManifestEntries       = 16
	maxVersionBytes          = 64
	maxVersionSegments       = 8
	maxSegmentDigits         = 9
	installedVersionMaxBytes = 4 << 10
)

var (
	// ErrPackageRequired 表示热更新不适用，只能安装完整的 QPKG 安装包。
	ErrPackageRequired = errors.New("update: full package installation required")
	// ErrInvalid 表示清单或更新包内容不合法（含大小、哈希不符）。
	ErrInvalid = errors.New("update: invalid update data")
	// ErrNetwork 表示连接失败、超时或服务器返回了非 200 状态。
	ErrNetwork = errors.New("update: network request failed")
)

// DefaultAllowedHosts 返回下载热更新包时允许出现的主机。
func DefaultAllowedHosts() []string {
	return []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}
}

// Config 是可注入的获取配置；零值字段使用正式值。
type Config struct {
	// ManifestURL 是版本清单地址，必须是 https。
	ManifestURL string
	// ReleasePrefix 是清单内链接必须具备的前缀，以 "/" 结尾。
	ReleasePrefix string
	// AllowedHosts 是下载热更新包（含重定向）允许的主机；带端口的条目要求端口一致。
	AllowedHosts []string
	// Client 是发起请求用的客户端；重定向策略由本包覆盖。
	Client *http.Client
}

// DefaultConfig 返回使用正式地址的配置。
func DefaultConfig() Config {
	return Config{}.normalized()
}

func (c Config) normalized() Config {
	if c.ManifestURL == "" {
		c.ManifestURL = DefaultManifestURL
	}
	if c.ReleasePrefix == "" {
		c.ReleasePrefix = DefaultReleasePrefix
	}
	if len(c.AllowedHosts) == 0 {
		c.AllowedHosts = DefaultAllowedHosts()
	}
	if c.Client == nil {
		c.Client = defaultHTTPClient
	}
	return c
}

// HotUpdate 是某个架构的热更新包描述。
type HotUpdate struct {
	URL    string
	SHA256 string
	Size   int64
	From   string
}

// Manifest 是校验通过的版本清单。
type Manifest struct {
	Version      string
	PublishedAt  string
	ReleaseURL   string
	ReleaseNotes string
	Downloads    map[string]string
	HotUpdate    map[string]HotUpdate
}

type rawManifest struct {
	Version      string                  `json:"version"`
	PublishedAt  string                  `json:"published_at"`
	ReleaseURL   string                  `json:"release_url"`
	ReleaseNotes string                  `json:"release_notes"`
	Downloads    map[string]string       `json:"downloads"`
	HotUpdate    map[string]rawHotUpdate `json:"hot_update"`
}

type rawHotUpdate struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	From   string `json:"from"`
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// ParseManifest 解析并校验清单；未知字段忽略。
func ParseManifest(data []byte, cfg Config) (*Manifest, error) {
	cfg = cfg.normalized()
	if len(data) > MaxManifestBytes {
		return nil, invalidf("manifest exceeds %d bytes", MaxManifestBytes)
	}
	if !utf8.Valid(data) {
		return nil, invalidf("manifest is not valid UTF-8")
	}
	var raw rawManifest
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, invalidf("manifest is not valid JSON: %v", err)
	}
	if !ValidVersion(raw.Version) {
		return nil, invalidf("manifest version is not dotted numeric")
	}
	if len(raw.ReleaseNotes) > MaxNotesBytes {
		return nil, invalidf("release notes exceed %d bytes", MaxNotesBytes)
	}
	if raw.PublishedAt != "" {
		if _, err := time.Parse(time.RFC3339, raw.PublishedAt); err != nil {
			return nil, invalidf("published_at is not RFC 3339")
		}
	}
	if raw.ReleaseURL != "" {
		if err := validateReleaseURL(raw.ReleaseURL, cfg.ReleasePrefix, false); err != nil {
			return nil, fmt.Errorf("release_url: %w", err)
		}
	}
	if len(raw.Downloads) > maxManifestEntries || len(raw.HotUpdate) > maxManifestEntries {
		return nil, invalidf("manifest lists too many architectures")
	}
	manifest := &Manifest{
		Version:      raw.Version,
		PublishedAt:  raw.PublishedAt,
		ReleaseURL:   raw.ReleaseURL,
		ReleaseNotes: raw.ReleaseNotes,
		Downloads:    make(map[string]string, len(raw.Downloads)),
		HotUpdate:    make(map[string]HotUpdate, len(raw.HotUpdate)),
	}
	for arch, link := range raw.Downloads {
		if !validArchName(arch) {
			return nil, invalidf("downloads has an invalid architecture name")
		}
		if err := validateReleaseURL(link, cfg.ReleasePrefix, true); err != nil {
			return nil, fmt.Errorf("downloads.%s: %w", arch, err)
		}
		manifest.Downloads[arch] = link
	}
	for arch, entry := range raw.HotUpdate {
		if !validArchName(arch) {
			return nil, invalidf("hot_update has an invalid architecture name")
		}
		hot := HotUpdate{URL: entry.URL, SHA256: entry.SHA256, Size: entry.Size, From: entry.From}
		if err := validateHotUpdate(hot, cfg.ReleasePrefix); err != nil {
			return nil, fmt.Errorf("hot_update.%s: %w", arch, err)
		}
		manifest.HotUpdate[arch] = hot
	}
	return manifest, nil
}

func validateHotUpdate(hot HotUpdate, prefix string) error {
	if err := validateReleaseURL(hot.URL, prefix, true); err != nil {
		return err
	}
	if !validSHA256(hot.SHA256) {
		return invalidf("sha256 must be 64 lowercase hexadecimal characters")
	}
	if hot.Size <= 0 || hot.Size > MaxPackageBytes {
		return invalidf("size must be between 1 and %d", MaxPackageBytes)
	}
	if !ValidVersion(hot.From) {
		return invalidf("from is not dotted numeric")
	}
	return nil
}

func validArchName(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range []byte(value) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validateReleaseURL 要求链接是 https、以约定前缀开头，并且不含会改变实际指向的写法。
func validateReleaseURL(raw, prefix string, download bool) error {
	if raw == "" || len(raw) > maxURLBytes {
		return invalidf("URL is empty or too long")
	}
	for _, c := range []byte(raw) {
		if c <= 0x20 || c >= 0x7f || c == '\\' || c == '%' || c == '?' || c == '#' || c == '@' {
			return invalidf("URL contains a forbidden character")
		}
	}
	required := prefix
	if download {
		required = prefix + "download/"
	}
	if !strings.HasPrefix(prefix, "https://") || !strings.HasPrefix(raw, required) {
		return invalidf("URL is outside the allowed release location")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return invalidf("URL is not a plain https address")
	}
	rest := raw[len(required):]
	if !download {
		rest = strings.TrimSuffix(rest, "/")
		if rest == "" {
			return nil
		}
	}
	for _, segment := range strings.Split(rest, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return invalidf("URL contains an invalid path segment")
		}
	}
	return nil
}

func parseVersion(value string) ([]uint64, bool) {
	if value == "" || len(value) > maxVersionBytes {
		return nil, false
	}
	parts := strings.Split(value, ".")
	if len(parts) > maxVersionSegments {
		return nil, false
	}
	segments := make([]uint64, 0, len(parts))
	for _, part := range parts {
		if part == "" || len(part) > maxSegmentDigits {
			return nil, false
		}
		for _, c := range []byte(part) {
			if c < '0' || c > '9' {
				return nil, false
			}
		}
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, false
		}
		segments = append(segments, number)
	}
	return segments, true
}

// ValidVersion 报告版本号是否为点分数字（如 1.228、1.228.1）。
func ValidVersion(value string) bool {
	_, ok := parseVersion(value)
	return ok
}

// CompareVersions 逐段比较两个点分数字版本，段数不同按 0 补；
// 返回 -1、0、1。无法解析的版本按全 0 处理。
func CompareVersions(a, b string) int {
	left, _ := parseVersion(a)
	right, _ := parseVersion(b)
	count := len(left)
	if len(right) > count {
		count = len(right)
	}
	for i := 0; i < count; i++ {
		var x, y uint64
		if i < len(left) {
			x = left[i]
		}
		if i < len(right) {
			y = right[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}

// Newer 报告清单版本是否比 current 新。current 读不到时按最旧处理。
func (m *Manifest) Newer(current string) bool {
	return m != nil && CompareVersions(m.Version, current) > 0
}

// HotFor 返回 current 版本在 arch 架构上可用的热更新包。
// 清单没有热更新、没有该架构条目、current 无效或低于 from 时返回 false。
func (m *Manifest) HotFor(arch, current string) (HotUpdate, bool) {
	if m == nil || !ValidVersion(current) {
		return HotUpdate{}, false
	}
	hot, ok := m.HotUpdate[arch]
	if !ok || CompareVersions(current, hot.From) < 0 {
		return HotUpdate{}, false
	}
	return hot, true
}

// ReadInstalledVersion 读取 webuiDir/app-version.json 里的版本号。
func ReadInstalledVersion(webuiDir string) (string, error) {
	file, err := os.Open(filepath.Join(webuiDir, "app-version.json"))
	if err != nil {
		return "", err
	}
	defer file.Close()
	data := make([]byte, installedVersionMaxBytes+1)
	n, err := readFull(file, data)
	if err != nil {
		return "", err
	}
	if n > installedVersionMaxBytes {
		return "", invalidf("app-version.json is too large")
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data[:n], &body); err != nil {
		return "", invalidf("app-version.json is not valid JSON: %v", err)
	}
	if !ValidVersion(body.Version) {
		return "", invalidf("app-version.json has no dotted numeric version")
	}
	return body.Version, nil
}
