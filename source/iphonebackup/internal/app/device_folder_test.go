package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	folderDeviceA = "00008030-000A11112222333F"
	folderDeviceB = "00008030-000B11112222444E"
	folderTailA   = "22333F"
	folderTailB   = "22444E"
)

func TestDeviceFolderName(t *testing.T) {
	for input, want := range map[string]string{
		"Example iPhone16PM":          "Example iPhone16PM",
		"  .@iPhone 11. ":             "iPhone 11",
		`a/b\c:d*e?f"g<h>i|j`:         "abcdefghij",
		"张三的 iPhone":                  "张三的 iPhone",
		"line\nbreak\ttab":            "linebreaktab",
		"...":                         "",
		"":                            "",
		"../../etc":                   "etc",
		strings.Repeat("a", 79) + "…": strings.Repeat("a", 79),
	} {
		if got := deviceFolderName(input); got != want {
			t.Errorf("deviceFolderName(%q) = %q, want %q", input, got, want)
		}
	}
	long := deviceFolderName(strings.Repeat("手", 60))
	if long == "" || len(long) > deviceFolderNameLimit || !utf8.ValidString(long) {
		t.Fatalf("long name not truncated on a character boundary: %q (%d bytes)", long, len(long))
	}
}

func TestDeviceFolderTail(t *testing.T) {
	for input, want := range map[string]string{
		folderDeviceA: folderTailA,
		folderDeviceB: folderTailB,
		"0123456789abcdef0123456789abcdef01abcdef": "ABCDEF",
		"NEW-DEV": "NEWDEV",
		"a-1":     "A1",
		"---":     "",
	} {
		if got := deviceFolderTail(input); got != want {
			t.Errorf("deviceFolderTail(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDeviceBackupFolder(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "share", "Backups")
	first, second := filepath.Join(root, "iPhone 11 "+folderTailA), filepath.Join(root, "iPhone 11 "+folderTailB)

	// 两台同名设备各用各的文件夹，和先后顺序、磁盘上已有什么都无关。
	if got := deviceBackupFolder(folderDeviceA, "iPhone 11", root); got != first {
		t.Fatalf("first device folder = %q", got)
	}
	if got := deviceBackupFolder(folderDeviceB, "iPhone 11", root); got != second {
		t.Fatalf("second device folder = %q", got)
	}
	if got := deviceBackupFolder(folderDeviceA, "iPhone 11", root+"/./"); got != first {
		t.Fatalf("selected folder not cleaned: %q", got)
	}
	// 所选位置本身就是这台设备的文件夹：不再套一层。
	if got := deviceBackupFolder(folderDeviceA, "iPhone 11", first); got != first {
		t.Fatalf("own folder nested again: %q", got)
	}
	// 选到另一台设备的文件夹里，也要有自己的一层。
	if got := deviceBackupFolder(folderDeviceB, "iPhone 11", first); got != filepath.Join(first, "iPhone 11 "+folderTailB) {
		t.Fatalf("another device's folder must not be shared: %q", got)
	}
	for _, name := range []string{"", "///", "..."} {
		if got := deviceBackupFolder(folderDeviceA, name, root); got != root {
			t.Fatalf("unusable name %q must keep the selected folder: %q", name, got)
		}
	}
}

// 未登记的设备扫描到也不建配置、不进设备列表。登记后还没有名字时，备份位置先是默认目录；
// 读到名字后落到默认目录下自己的文件夹。
func TestNewDeviceDefaultsToItsOwnFolder(t *testing.T) {
	a := newConfigPersistenceTestApp(t)
	root := a.paths.BackupsRoot
	online := map[string]*device{
		folderDeviceA: {UDID: folderDeviceA, Connection: connectTypeUSB},
		folderDeviceB: {UDID: folderDeviceB, Connection: connectTypeUSB},
	}
	if _, created := a.applyPresenceSnapshot(online, nowBeijing()); created {
		t.Fatal("discovery reported a created configuration")
	}
	for udid := range online {
		if a.configs[udid] != nil || a.devices[udid] != nil {
			t.Fatalf("unregistered device %s was admitted: config=%+v device=%+v", udid, a.configs[udid], a.devices[udid])
		}
	}

	// 登记后名字仍未知：备份位置停在默认目录本身。
	for udid := range online {
		cfg := a.defaultBackupConfig(udid, "")
		cfg.RegistrationState = registrationRegistered
		a.configs[udid] = cfg
	}
	a.applyPresenceSnapshot(online, nowBeijing())
	for udid := range online {
		if d := a.devices[udid]; d == nil || !d.IsOnline {
			t.Fatalf("registered device %s is not online: %+v", udid, d)
		}
		if got := a.configs[udid].BackupDirectory; got != root {
			t.Fatalf("directory before the name is known = %q", got)
		}
	}
	a.cmdRunner = deviceNameRunner("iPhone 11", nil)
	want := map[string]string{
		folderDeviceA: filepath.Join(root, "iPhone 11 "+folderTailA),
		folderDeviceB: filepath.Join(root, "iPhone 11 "+folderTailB),
	}
	for udid := range want {
		a.pairDeviceAndUpdateInfoInTask(*a.devices[udid], a.deviceRefreshGeneration)
	}
	stored, err := a.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	for udid, dir := range want {
		if got := a.configs[udid].BackupDirectory; got != dir {
			t.Fatalf("default folder for %s = %q, want %q", udid, got, dir)
		}
		if stored[udid].BackupDirectory != dir {
			t.Fatalf("default folder not persisted: %q", stored[udid].BackupDirectory)
		}
	}

	// 改名后文件夹不跟着变；自己选过的位置也不会被挪回默认目录。
	a.cmdRunner = deviceNameRunner("Renamed", nil)
	a.pairDeviceAndUpdateInfoInTask(*a.devices[folderDeviceA], a.deviceRefreshGeneration)
	if got := a.configs[folderDeviceA]; got.Name != "Renamed" || got.BackupDirectory != want[folderDeviceA] {
		t.Fatalf("rename moved the folder: %+v", got)
	}
	chosen := filepath.Join(root, "chosen")
	a.configs[folderDeviceB].BackupDirectory = chosen
	a.pairDeviceAndUpdateInfoInTask(*a.devices[folderDeviceB], a.deviceRefreshGeneration)
	if got := a.configs[folderDeviceB].BackupDirectory; got != chosen {
		t.Fatalf("chosen folder replaced by %q", got)
	}

	// 发现时名字已知的设备直接得到自己的文件夹。
	fresh := a.defaultBackupConfig("NEW-DEV", "GG")
	if !a.settleDefaultDirectoryUnsafe(fresh, "GG") || fresh.BackupDirectory != filepath.Join(root, "GG NEWDEV") {
		t.Fatalf("named new device = %+v", fresh)
	}
}

func TestSaveConfigKeepsCurrentDeviceFolder(t *testing.T) {
	a, h, root, _ := sharedDirectoryFixture(t)
	current := filepath.Join(root, "iOSBackup", "iPhone16PM")
	if err := os.MkdirAll(current, 0755); err != nil {
		t.Fatal(err)
	}
	a.devices[folderDeviceA] = &device{UDID: folderDeviceA, Name: "iPhone16PM"}
	a.configs[folderDeviceA] = a.defaultBackupConfig(folderDeviceA, "iPhone16PM")
	a.configs[folderDeviceA].RegistrationState = registrationRegistered
	a.configs[folderDeviceA].BackupDirectory = current
	w := historyRequest(t, a, h, "POST", "/api/save-config/"+folderDeviceA, map[string]any{"backup_directory": current, "device_folder": true})
	if w.Code != http.StatusOK {
		t.Fatalf("save current folder: %d %s", w.Code, w.Body)
	}
	stored, err := a.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := stored[folderDeviceA].BackupDirectory; got != current {
		t.Fatalf("current folder changed to %q", got)
	}
	// 已登记设备保存后，目录里只多出随备份迁移的设置文件，不得再套一层设备文件夹。
	entries, err := os.ReadDir(current)
	if err != nil || len(entries) != 1 || entries[0].IsDir() || entries[0].Name() != portableConfigName(folderDeviceA) {
		t.Fatalf("saving current folder created nested content: %v %v", entries, err)
	}
}

func TestSaveConfigCreatesDeviceFolder(t *testing.T) {
	a, h, root, outside := sharedDirectoryFixture(t)
	for _, udid := range []string{folderDeviceA, folderDeviceB} {
		a.devices[udid] = &device{UDID: udid, Name: "Kid/ iPhone:11"}
		a.configs[udid] = a.defaultBackupConfig(udid, "Kid/ iPhone:11")
		a.configs[udid].RegistrationState = registrationRegistered
	}
	save := func(udid string, body map[string]any, status int) string {
		t.Helper()
		w := historyRequest(t, a, h, "POST", "/api/save-config/"+udid, body)
		if w.Code != status {
			t.Fatalf("save %v: %d %s", body, w.Code, w.Body)
		}
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.configs[udid].BackupDirectory
	}
	first, second := filepath.Join(root, "Kid iPhone11 "+folderTailA), filepath.Join(root, "Kid iPhone11 "+folderTailB)

	if got := save(folderDeviceA, map[string]any{"backup_directory": root, "device_folder": true}, http.StatusOK); got != first {
		t.Fatalf("first device saved to %q", got)
	}
	if got := save(folderDeviceB, map[string]any{"backup_directory": root, "device_folder": true}, http.StatusOK); got != second {
		t.Fatalf("second device with the same name saved to %q", got)
	}
	for _, dir := range []string{first, second} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("device folder %q was not created", dir)
		}
	}
	// 再选同一个上级或直接选自己的文件夹，结果不变。
	if got := save(folderDeviceA, map[string]any{"backup_directory": root, "device_folder": true}, http.StatusOK); got != first {
		t.Fatalf("re-selecting the parent moved the device to %q", got)
	}
	if got := save(folderDeviceB, map[string]any{"backup_directory": second, "device_folder": true}, http.StatusOK); got != second {
		t.Fatalf("selecting the device folder nested it: %q", got)
	}

	// 不带标志的调用方保持原有行为。
	if got := save(folderDeviceA, map[string]any{"backup_directory": root}, http.StatusOK); got != root {
		t.Fatalf("plain save changed the directory to %q", got)
	}
	if got := save(folderDeviceA, map[string]any{"backup_directory": root, "device_folder": false}, http.StatusOK); got != root {
		t.Fatalf("device_folder=false changed the directory to %q", got)
	}

	if got := save(folderDeviceA, map[string]any{"backup_directory": root, "device_folder": "yes"}, http.StatusBadRequest); got != root {
		t.Fatalf("invalid flag changed the directory to %q", got)
	}
	if got := save(folderDeviceA, map[string]any{"backup_directory": outside, "device_folder": true}, http.StatusBadRequest); got != root {
		t.Fatalf("unauthorised folder accepted: %q", got)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("unauthorised folder was touched: %v %v", entries, err)
	}
	stored, err := a.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg, ok := stored[folderDeviceB]; !ok || cfg.BackupDirectory != second {
		t.Fatalf("device folder not persisted: %+v", cfg)
	}
}
