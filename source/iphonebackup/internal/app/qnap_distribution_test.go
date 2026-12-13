//go:build !upstream_repo

package app

import (
	"bytes"
	"crypto/sha256"
	artifactinfo "debug/buildinfo"
	"debug/elf"
	"encoding/json"
	"fmt"
	"go/version"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"iphonebackup/internal/buildinfo"
)

// These contracts never execute the packaged programs or contact a device.
// The upstream distribution tests remain available with -tags upstream_repo.
func qnapProjectRoot(t *testing.T) string {
	t.Helper()
	module := findModuleRoot(t)
	root := filepath.Clean(filepath.Join(module, "..", ".."))
	if filepath.Base(root) != "iPhoneBackup" || module != filepath.Join(root, "source", "iphonebackup") {
		t.Fatalf("QNAP contracts require iPhoneBackup/source/iphonebackup, got %s", module)
	}
	return root
}

func qnapReadFile(t *testing.T, root, name string) []byte {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(data) == 0 {
		t.Fatalf("required distribution file is empty: %s", path)
	}
	return data
}

func qnapModuleFile(t *testing.T, name string) []byte {
	t.Helper()
	return qnapReadFile(t, filepath.Join(qnapProjectRoot(t), "source", "iphonebackup"), name)
}

func qnapRequireSHA256(t *testing.T, name string, data []byte, want string) {
	t.Helper()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(want) {
		t.Fatalf("%s has invalid locked SHA-256 %q", name, want)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		t.Errorf("%s SHA-256 = %s, want %s", name, got, want)
	}
}

func qnapRequireLines(t *testing.T, text string, lines ...string) {
	t.Helper()
	active := make(map[string]bool)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			active[line] = true
		}
	}
	for _, line := range lines {
		if !active[line] {
			t.Errorf("build script missing active contract line %q", line)
		}
	}
}

func TestEmbeddedPagesHaveNoRemoteAssets(t *testing.T) {
	remoteAssetRE := regexp.MustCompile(`(?i)<(?:link|script|img)[^>]+(?:href|src)=["'](?:https?:)?//`)
	for _, name := range []string{"next.html", "login.html", "notifications.html", "onboarding.html"} {
		data := qnapModuleFile(t, "internal/app/webui/"+name)
		if match := remoteAssetRE.Find(data); match != nil {
			t.Fatalf("%s contains remote runtime asset: %s", name, match)
		}
	}
}

func TestVersionEndpointContainsSourceIdentity(t *testing.T) {
	app := newApplication()
	rr := httptest.NewRecorder()
	app.handleVersion(rr, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("version endpoint status = %d", rr.Code)
	}
	var response map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["source_url"] != buildinfo.SourceURL || response["commit"] != buildinfo.Commit || response["license"] != buildinfo.LicenseID {
		t.Fatalf("missing source identity: %#v", response)
	}
}

func TestPageTemplatesOmitSourceNotices(t *testing.T) {
	for _, name := range []string{"next.html", "login.html", "notifications.html", "onboarding.html"} {
		page := string(qnapModuleFile(t, "internal/app/webui/"+name))
		for _, marker := range []string{"{{.SourceURL}}", "AGPL-3.0-only", "data-source-component", "common.backendSource", "Go 后端上游源码", buildinfo.SourceURL} {
			if strings.Contains(page, marker) {
				t.Errorf("%s displays source notice %q", name, marker)
			}
		}
	}
}

func TestRenderedPagesOmitSourceNotices(t *testing.T) {
	app := newLoginTestApp(t)
	if err := app.loadWebUI(); err != nil {
		t.Fatal(err)
	}
	pages := map[string]*template.Template{
		"next.html": app.nextTemplate, "login.html": app.loginTemplate,
		"notifications.html": app.notificationsTemplate, "onboarding.html": app.onboardingTemplate,
	}
	for name, page := range pages {
		for _, locale := range []string{"zh-CN", "en", "ja", "de", "fr", "es"} {
			for _, commit := range []string{"", "unknown", "0123456789abcdef"} {
				t.Run(name+"/"+locale+"/"+commit, func(t *testing.T) {
					const source = "https://example.invalid/backend-upstream"
					var rendered bytes.Buffer
					data := map[string]any{"Locale": locale, "Timezone": "UTC", "Version": "test", "SourceURL": source, "Commit": commit}
					if err := page.Execute(&rendered, data); err != nil {
						t.Fatal(err)
					}
					markup := rendered.String()
					for _, marker := range []string{source, "data-source-component", "data-source-kind", "AGPL-3.0-only", app.uiText(locale, "common.backendSource")} {
						if strings.Contains(markup, marker) {
							t.Errorf("rendered page displays source notice %q", marker)
						}
					}
				})
			}
		}
	}
}

func TestQNAPApplicationBranding(t *testing.T) {
	root := qnapProjectRoot(t)
	config := string(qnapReadFile(t, root, "qpkg.cfg"))
	qnapRequireLines(t, config, `QPKG_NAME="iPhoneBackup"`, `QPKG_DISPLAY_NAME="iPhone 备份"`)
	for _, file := range []string{"build.sh", "shared/iphone-backup.sh"} {
		text := string(qnapReadFile(t, root, file))
		if !strings.Contains(text, "iPhoneBackup") {
			t.Errorf("%s 缺少应用名称 iPhoneBackup", file)
		}
		for _, old := range []string{"iOS 备份", "iOS备份", "iOS Backup", "iOSBackup", "QNAP 移植版"} {
			if strings.Contains(text, old) {
				t.Errorf("%s 仍包含旧应用文案 %q", file, old)
			}
		}
	}
	service := string(qnapReadFile(t, root, "shared/iphone-backup.sh"))
	if !strings.Contains(service, `IPHONEBACKUP_WEBUI_DIR="$QPKG_ROOT/webui"`) {
		t.Fatal("服务脚本未设置 IPHONEBACKUP_WEBUI_DIR")
	}
	app := newApplication()
	if err := app.loadWebUI(); err != nil {
		t.Fatal(err)
	}
	for locale, want := range map[string]string{"zh-CN": "iPhone 备份", "en": "iPhone Backup"} {
		if got := app.uiText(locale, "app.title"); got != want {
			t.Errorf("%s 展示名称 = %q，期望 %q", locale, got, want)
		}
	}
}

func TestQNAPSourceURLHasNoPlaceholder(t *testing.T) {
	if buildinfo.SourceURL == "" || strings.Contains(buildinfo.SourceURL, "OWNER") || strings.Contains(buildinfo.SourceURL, "REPO") {
		t.Fatalf("SourceURL is a release placeholder: %q", buildinfo.SourceURL)
	}
	parsed, err := url.Parse(buildinfo.SourceURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.Path == "" || strings.HasSuffix(parsed.Hostname(), ".invalid") {
		t.Fatalf("SourceURL is not a concrete HTTPS source location: %q", buildinfo.SourceURL)
	}
	if buildinfo.LicenseID != "AGPL-3.0-only" {
		t.Fatalf("runtime license = %q, want AGPL-3.0-only", buildinfo.LicenseID)
	}
}

func TestQNAPNativeBuildAppliesLockedPatches(t *testing.T) {
	root := qnapProjectRoot(t)
	script := string(qnapReadFile(t, root, "tools/build-native.sh"))
	qnapRequireLines(t, script,
		"lock=json.loads((root/'source/native/sources.lock.json').read_text())",
		"patches=root/'source/iphonebackup/third_party/patches'",
		"for name,entry in lock.items():",
		"if (patches/name).is_dir():",
		"ordered = (['observability.patch', 'heartbeat-reconnect-after-sleep.patch', 'restore-helper-binaries.patch']",
		"if name == 'netmuxd' else sorted(p.name for p in (patches/name).glob('*.patch')))",
		"for filename in ordered:",
		"with (patches/name/filename).open('rb') as source:",
		"subprocess.run(['patch','-p1',*(['--fuzz=0'] if name == 'libimobiledevice' else [])],cwd=out,stdin=source,check=True)",
	)
	copyStart := strings.Index(script, `for name in idevice_id idevicepair ideviceinfo idevicebackup2 iproxy plistutil; do`)
	if copyStart < 0 {
		t.Fatal("原生构建缺少正式工具复制阶段")
	}
	for _, check := range []string{
		`/project/verification/native-tests/backup_transfer_test >`,
		`/project/verification/native-tests/backup_activity_test >`,
		`/project/verification/native-tests/restore_preserve_test >`,
		`/opt/static/bin/idevicebackup2 --version | python3 -c 'import sys; assert "IOSBACKUP_BACKUP_TRANSFER_V1" in sys.stdin.read().splitlines()'`,
	} {
		if position := strings.Index(script, check); position < 0 || position >= copyStart {
			t.Errorf("正式工具复制前必须通过检查 %q", check)
		}
	}
	var components struct {
		Components []struct {
			Name    string   `json:"name"`
			Ref     string   `json:"ref"`
			Patches []string `json:"patches"`
		} `json:"components"`
	}
	if err := json.Unmarshal(qnapModuleFile(t, "third_party/components.lock.json"), &components); err != nil {
		t.Fatal(err)
	}
	var native map[string]struct {
		Archive string `json:"archive"`
		Ref     string `json:"ref"`
		SHA256  string `json:"sha256"`
	}
	if err := json.Unmarshal(qnapReadFile(t, root, "source/native/sources.lock.json"), &native); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libimobiledevice", "netmuxd"} {
		entry, ok := native[name]
		if !ok || entry.Archive != name+".tar.gz" || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(entry.Ref) {
			t.Fatalf("invalid native source lock for %s: %+v", name, entry)
		}
		qnapRequireSHA256(t, entry.Archive, qnapReadFile(t, root, "source/native/archives/"+entry.Archive), entry.SHA256)
	}
	// components.lock.json records patch membership, not patch digests. Pin the
	// reviewed patch bytes here separately from the native source archive hashes.
	for _, test := range []struct {
		component, file, hash string
		markers               []string
	}{
		{"libimobiledevice", "afc-return-after-receive-error.patch", "510fe3af34a7d6ca2560c05a33ca0594678d7e2315a7cef16118834c9fff49ce", []string{
			"+++ b/src/afc.c", "if (err != AFC_E_SUCCESS) {", "free(buf);", "+\t\t\treturn err;",
		}},
		{"libimobiledevice", "backup-transfer-records.patch", "6449b4063413d5c9d2b57e06ee43edccdeac9145f510d1bab7aeada0651d0f6a", []string{
			"IOSBK_BACKUP_TRANSFER", "IOSBK_TRANSFER 1", "IOSBACKUP_BACKUP_TRANSFER_V1", "int saved_errno = errno;", "errno = saved_errno;",
		}},
		{"netmuxd", "observability.patch", "156d2a36dacf64b332cacad30d9050943eb5917ce1f1b879931468d2dd1ec0ef", []string{
			"event=heartbeat_failed", "event=heartbeat_sleep_notification", "event=proxy_socket_opened", "event=proxy_stream_stopped",
			`-                        println!("{}", plist_macro::pretty_print_dictionary(&res));`,
		}},
		{"netmuxd", "heartbeat-reconnect-after-sleep.patch", "27e2ec89125d3aa9ff44804a0bede18c2410aa94c3ea43e5f2f960c8d1f18b2a", []string{
			"action=send_polo_and_reconnect_keep_device_and_streams", "connect_heartbeat(&device, &pairing_file).await",
			"event=heartbeat_reconnected_after_sleep", "device: device.clone()",
		}},
		{"netmuxd", "restore-helper-binaries.patch", "9242a837d24a01a87b3b83944e94ba9f1cc148e1dea8dc9db52663b41637c2e3", []string{
			`+name = "add_device"`, `+name = "passthrough"`, `+path = "src/add_device.rs"`, `+path = "src/passthrough.rs"`,
		}},
	} {
		t.Run(test.file, func(t *testing.T) {
			path := "third_party/patches/" + test.component + "/" + test.file
			matches := 0
			for _, component := range components.Components {
				if component.Name != test.component {
					continue
				}
				if component.Ref != native[test.component].Ref {
					t.Errorf("%s upstream and native source revisions differ", test.component)
				}
				for _, patch := range component.Patches {
					if patch == path {
						matches++
					}
				}
			}
			if matches != 1 {
				t.Fatalf("component lock must record %s exactly once, got %d", path, matches)
			}
			data := qnapModuleFile(t, path)
			qnapRequireSHA256(t, path, data, test.hash)
			patch := string(data)
			for _, marker := range test.markers {
				if !strings.Contains(patch, marker) {
					t.Errorf("%s lacks patch semantic %q", path, marker)
				}
			}
			if test.file == "observability.patch" {
				start := strings.Index(patch, "Err(IdeviceError::Heartbeat(HeartbeatError::SleepyTime))")
				if start < 0 {
					t.Fatal("SleepyTime notifications must remain separate from fatal heartbeat failures")
				}
				end := strings.Index(patch[start:], "Err(e) =>")
				if end < 0 {
					t.Fatal("patch must retain a separate fatal heartbeat receive branch")
				}
				branch := patch[start : start+end]
				for _, marker := range []string{"action=send_polo_keep_device_and_streams", "heartbeat_client.send_polo().await"} {
					if !strings.Contains(branch, marker) {
						t.Errorf("SleepyTime branch must keep the device and streams alive: missing %q", marker)
					}
				}
			}
		})
	}
}

func TestOfficialLicenseTextsPreserveExactBytes(t *testing.T) {
	root := qnapProjectRoot(t)
	// shared/licenses is one flat folder: a .txt per licensed project, no subfolders.
	packagedEntries, err := os.ReadDir(filepath.Join(root, "shared", "licenses"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range packagedEntries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			t.Errorf("shared/licenses must hold only .txt files, found %s", entry.Name())
		}
	}
	for _, name := range []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md"} {
		source := qnapModuleFile(t, name)
		packaged := qnapReadFile(t, root, "shared/licenses/"+strings.TrimSuffix(name, ".md")+".txt")
		if !bytes.Equal(source, packaged) {
			t.Errorf("packaged %s differs from the exact source bytes", name)
		}
	}
	qnapRequireSHA256(t, "LICENSE", qnapModuleFile(t, "LICENSE"), "0d96a4ff68ad6d4b6f1f30f713b18d5184912ba8dd389f86aa7710db079abcb0")
	if !strings.Contains(string(qnapReadFile(t, root, "shared/licenses/NOTICE.txt")), "AGPL-3.0-only") {
		t.Fatal("packaged NOTICE must state AGPL-3.0-only")
	}
	// Check every shipped upstream license, including the three official texts
	// whose intentional trailing spaces must not be normalized by Git or copying.
	entries, err := os.ReadDir(filepath.Join(root, "source", "iphonebackup", "third_party", "licenses"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		count++
		name := entry.Name()
		if !bytes.Equal(qnapModuleFile(t, "third_party/licenses/"+name), qnapReadFile(t, root, "shared/licenses/"+name)) {
			t.Errorf("packaged third-party license %s differs byte-for-byte", name)
		}
	}
	if count == 0 {
		t.Fatal("no upstream third-party license texts found")
	}
	mapping := string(qnapModuleFile(t, "third_party/licenses/spdx-license-map.tsv"))
	for name, hash := range map[string]string{
		"BSD-2-Clause": "f32fb3b417a194167cfad068223fc975ba96c5960513a10f66a3c28720aec1df",
		"BSD-3-Clause": "5a93d5831e1297ab10fe643e1a631e83be392896da14ee2951285a79012df69d",
		"MPL-2.0":      "66a3107d5ad6a058aab753eaac2047ccb2ed0e39465dd0fe5844da3e300d5172",
	} {
		if !strings.Contains("\n"+mapping, "\n"+name+"\tlicense\tthird_party/licenses/"+name+".txt\t"+hash+"\t") {
			t.Errorf("official license mapping lost pinned digest for %s", name)
		}
		qnapRequireSHA256(t, name+" source", qnapModuleFile(t, "third_party/licenses/"+name+".txt"), hash)
		qnapRequireSHA256(t, name+" packaged", qnapReadFile(t, root, "shared/licenses/"+name+".txt"), hash)
	}
}

func TestGoToolchainSecurityBaselineIsCentralized(t *testing.T) {
	module := string(qnapModuleFile(t, "go.mod"))
	minimum := regexp.MustCompile(`(?m)^go ([0-9]+\.[0-9]+(?:\.[0-9]+)?)\r?$`).FindStringSubmatch(module)
	if minimum == nil || version.Compare("go"+minimum[1], "go1.25.0") < 0 {
		t.Fatal("storage root-relative APIs require a declared minimum Go 1.25.0 or newer")
	}
	toolchain := regexp.MustCompile(`(?m)^toolchain go([0-9]+\.[0-9]+\.[0-9]+)\r?$`).FindStringSubmatch(module)
	if toolchain == nil || version.Compare("go"+toolchain[1], "go1.27.2") < 0 {
		t.Fatal("go.mod must pin an exact toolchain at or above the Go 1.27.2 security baseline")
	}
	script := string(qnapReadFile(t, qnapProjectRoot(t), "tools/build-go.ps1"))
	compiler := regexp.MustCompile(`(?m)^\s*\[string\]\$Go = "[^"\r\n]*\\go([0-9]+\.[0-9]+\.[0-9]+)\\go\\bin\\go\.exe",?\r?$`).FindStringSubmatch(script)
	if compiler == nil || compiler[1] != toolchain[1] {
		t.Fatalf("Windows build tool must exactly match go.mod toolchain go%s, got %v", toolchain[1], compiler)
	}
	qnapRequireLines(t, script, "$env:GOTOOLCHAIN = 'local'", "$env:GOOS = 'linux'", "$env:GOARCH = 'amd64'", "$env:GOAMD64 = 'v1'", "$env:CGO_ENABLED = '0'")
	info, err := artifactinfo.ReadFile(filepath.Join(qnapProjectRoot(t), "x86_64", "bin", "iphonebackup"))
	if err != nil {
		t.Fatal(err)
	}
	if info.GoVersion != "go"+compiler[1] {
		t.Fatalf("packaged binary built with %s, want go%s (no compatibility substitution)", info.GoVersion, compiler[1])
	}
}

func qnapLinkerValues(t *testing.T, flags string) map[string]string {
	t.Helper()
	values := make(map[string]string)
	fields := strings.Fields(flags)
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "-s", "-w":
		case "-X":
			i++
			if i == len(fields) {
				t.Fatal("missing -X linker assignment")
			}
			key, value, ok := strings.Cut(fields[i], "=")
			if !ok || value == "" || !strings.HasPrefix(key, "iphonebackup/internal/buildinfo.") {
				t.Fatalf("invalid public build metadata assignment %q", fields[i])
			}
			key = strings.TrimPrefix(key, "iphonebackup/internal/buildinfo.")
			if _, exists := values[key]; exists {
				t.Fatalf("duplicate build metadata field %s", key)
			}
			values[key] = value
		default:
			t.Fatalf("unexpected linker flag %q", fields[i])
		}
	}
	if len(values) != 4 {
		t.Fatalf("expected exactly four public build metadata fields, got %v", values)
	}
	return values
}

func TestQNAPDistributionMetadataAndPayload(t *testing.T) {
	root := qnapProjectRoot(t)
	config := make(map[string]string)
	for _, raw := range strings.Split(string(qnapReadFile(t, root, "qpkg.cfg")), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		match := regexp.MustCompile(`^([A-Z][A-Z0-9_]*)="([^"\r\n]*)"$`).FindStringSubmatch(line)
		if match == nil {
			t.Fatalf("QNAP metadata is not a literal assignment: %q", line)
		}
		if _, exists := config[match[1]]; exists {
			t.Fatalf("duplicate QNAP metadata %s", match[1])
		}
		config[match[1]] = match[2]
	}
	for key, want := range map[string]string{
		"QPKG_NAME": "iPhoneBackup", "QPKG_LICENSE": "AGPL-3.0-only", "QDK_BUILD_ARCH": "x86_64",
		"QDK_DATA_DIR_SHARED": "shared", "QPKG_WEBUI": "/", "QPKG_WEB_PORT": "18787",
	} {
		if config[key] != want {
			t.Errorf("%s = %q, want %q", key, config[key], want)
		}
	}
	if !regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+$`).MatchString(config["QPKG_VER"]) {
		t.Fatalf("invalid QNAP version %q", config["QPKG_VER"])
	}
	script := string(qnapReadFile(t, root, "tools/build-go.ps1"))
	qnapRequireLines(t, script,
		"$Project = Split-Path $PSScriptRoot -Parent",
		"$Config = Get-Content -LiteralPath (Join-Path $Project 'qpkg.cfg') -Raw",
		"$Version = $Matches[1]",
		"$BuildDate = Get-Date -Format 'yyyy-MM-dd'",
		"Push-Location (Join-Path $Project 'source\\iphonebackup')",
		"$WebUI = Join-Path $Project 'shared\\webui'",
		"foreach ($Directory in @('css', 'js', 'images')) {",
		"$RequiredFiles = @('next.html', 'login.html', 'onboarding.html', 'notifications.html', 'ui-messages.json', 'third-party-notices.txt')",
		"$RequiredFiles += @($Manifest.files.PSObject.Properties.Name)",
		"$Required = Join-Path $WebUI $Relative",
		"if (-not (Test-Path -LiteralPath $Required -PathType Leaf) -or (Get-Item -LiteralPath $Required).Length -eq 0) {",
		"& $Go build -trimpath -ldflags $Flags -o (Join-Path $Project 'x86_64\\bin\\iphonebackup') ./cmd/iphonebackup",
		"if ($LASTEXITCODE -ne 0) { throw 'Go 主程序编译失败。' }",
	)
	for _, forbidden := range []string{"Copy-Item", "Remove-Item", "internal\\app", "New-Item -ItemType Directory -Force -Path $WebUI"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("Windows build must not overwrite or recreate authoritative WebUI: %s", forbidden)
		}
	}
	if !strings.Contains(script, `$Config -notmatch '(?m)^QPKG_VER="([0-9]+(?:\.[0-9]+)+)"\r?$'`) {
		t.Fatal("Windows build must extract and validate QPKG_VER instead of hardcoding Version")
	}
	assignments := regexp.MustCompile(`(?m)^\s*\$Flags = "([^"\r\n]+)"\r?$`).FindAllStringSubmatch(script, -1)
	if len(assignments) != 1 {
		t.Fatal("Windows build must define one public linker-metadata assignment")
	}
	flags := qnapLinkerValues(t, assignments[0][1])
	if flags["Version"] != "$Version" || flags["BuildDate"] != "$BuildDate" || flags["Description"] != "QNAP-x86_64-static-build" || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(flags["Commit"]) {
		t.Fatalf("Windows build lost Version/BuildDate/Commit/Description injection: %v", flags)
	}
	info, err := artifactinfo.ReadFile(filepath.Join(root, "x86_64", "bin", "iphonebackup"))
	if err != nil {
		t.Fatalf("required compiled QNAP program: %v", err)
	}
	settings := make(map[string]string)
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	for key, want := range map[string]string{"GOOS": "linux", "GOARCH": "amd64", "GOAMD64": "v1", "CGO_ENABLED": "0", "-trimpath": "true"} {
		if settings[key] != want {
			t.Errorf("packaged build setting %s = %q, want %q", key, settings[key], want)
		}
	}
	// -trimpath omits -ldflags from Go's build-info settings. The four -X
	// assignments are checked against the actual build script above, not guessed
	// from absent binary settings; the compiled payload remains mandatory.
	for _, name := range []string{"bin/iphonebackup", "tools/idevicewifi", "tools/usbmuxd-private", "tools/netmuxd"} {
		file, err := elf.Open(filepath.Join(root, "x86_64", filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("required native ELF %s: %v", name, err)
		}
		if file.Class != elf.ELFCLASS64 || file.Machine != elf.EM_X86_64 {
			t.Errorf("%s is not a Linux x86_64 ELF", name)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQNAPExternalWebUIManifest(t *testing.T) {
	root := qnapProjectRoot(t)
	var manifest struct {
		PackageVersion string `json:"package_version"`
		AssetVersion   string `json:"asset_version"`
		SourceRoot     string `json:"source_root"`
		Files          map[string]struct {
			SHA256 string `json:"sha256"`
			Bytes  int    `json:"bytes"`
		} `json:"files"`
	}
	if err := json.Unmarshal(qnapReadFile(t, root, "source/native-webui-manifest.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(qnapReadFile(t, root, "qpkg.cfg")), `QPKG_VER="`+manifest.PackageVersion+`"`) || manifest.PackageVersion == "" {
		t.Fatal("WebUI manifest package version differs from qpkg.cfg")
	}
	if !strings.HasPrefix(manifest.AssetVersion, manifest.PackageVersion+"-") || len(manifest.Files) == 0 {
		t.Fatal("WebUI manifest lacks current versioned assets")
	}
	if manifest.SourceRoot != "source/iphonebackup/internal/app/webui" {
		t.Fatalf("WebUI manifest source root is not the flat test mirror: %q", manifest.SourceRoot)
	}
	for _, base := range []string{manifest.SourceRoot, "shared/webui"} {
		count := 0
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(base)), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(filepath.Join(root, filepath.FromSlash(base)), path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			expected, ok := manifest.Files[name]
			if !ok {
				return fmt.Errorf("WebUI manifest omits %s/%s", base, name)
			}
			data := qnapReadFile(t, root, base+"/"+name)
			qnapRequireSHA256(t, base+"/"+name, data, expected.SHA256)
			if len(data) != expected.Bytes {
				t.Errorf("WebUI manifest byte count differs for %s/%s", base, name)
			}
			if strings.HasPrefix(name, "js/") && strings.HasSuffix(name, ".js") {
				for _, reference := range regexp.MustCompile("\\?v=([^'\"\\s<>`]+)").FindAllSubmatch(data, -1) {
					if string(reference[1]) == "${version}" {
						if !regexp.MustCompile(`(?m)^const version\s*=\s*['"]` + regexp.QuoteMeta(manifest.AssetVersion) + `['"];?\r?$`).Match(data) {
							t.Errorf("stale dynamic WebUI cache version in %s/%s", base, name)
						}
					} else if string(reference[1]) != manifest.AssetVersion {
						t.Errorf("stale WebUI cache reference in %s/%s: %s", base, name, reference[1])
					}
				}
			}
			count++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if count != len(manifest.Files) {
			t.Errorf("WebUI manifest has stale entries: %d files, %d entries", count, len(manifest.Files))
		}
	}
}

func TestQNAPExternalWebUICopy(t *testing.T) {
	root := qnapProjectRoot(t)
	source := filepath.Join(root, "source", "iphonebackup", "internal", "app", "webui")
	count := 0
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("WebUI source is not a regular file: %s", path)
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		count++
		original := qnapReadFile(t, source, rel)
		packaged := qnapReadFile(t, root, filepath.ToSlash(filepath.Join("shared", "webui", rel)))
		if !bytes.Equal(original, packaged) {
			t.Errorf("external WebUI %s differs from the source copy", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatalf("external WebUI source directory %s is empty", source)
	}
	packaged := filepath.Join(root, "shared", "webui")
	err = filepath.WalkDir(packaged, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("packaged WebUI is not a regular file: %s", path)
		}
		rel, err := filepath.Rel(packaged, path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(filepath.Join(source, rel))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("packaged WebUI %s has no regular source file", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
