package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeProbeGroupsSharesByVolume(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ssd, disk := filepath.Join(base, "CACHEDEV1_DATA"), filepath.Join(base, "CACHEDEV2_DATA")
	for _, dir := range []string{filepath.Join(ssd, "Download"), filepath.Join(ssd, "Web"), filepath.Join(disk, "Photo"), filepath.Join(base, "external", "USB")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(base, "share-Photo")
	if err := os.Symlink(filepath.Join(disk, "Photo"), linked); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	config := filepath.Join(base, "volume.conf")
	writeTestFile(t, config, "[Global]\nvolumeCount = 2\n"+
		"[VOL_1]\nvolId = 1\nvolName = ssd\nraidId = 1\nraidName = /dev/md1\nmappingName = /dev/mapper/cachedev1\nstatus = 0\n"+
		"[VOL_2]\nvolId = 2\nvolName = Disk\nraidId = 2\nraidName = /dev/md2\nmappingName = /dev/mapper/cachedev2\n")
	mountinfo := filepath.Join(base, "mountinfo")
	writeTestFile(t, mountinfo, "21 1 8:1 / / rw,relatime - ext4 /dev/root rw\n"+
		fmt.Sprintf("30 21 253:1 / %s rw,relatime shared:1 - ext4 /dev/mapper/cachedev1 rw,data=ordered\n", ssd)+
		fmt.Sprintf("31 21 253:2 / %s rw,relatime - ext4 /dev/mapper/cachedev2 rw\n", disk))
	sys := filepath.Join(base, "sys")
	writeTestFile(t, filepath.Join(sys, "block", "md1", "slaves", "sdb3"), "")
	writeTestFile(t, filepath.Join(sys, "block", "sdb", "device", "model"), "PX-512M8VC      \n")
	writeTestFile(t, filepath.Join(sys, "block", "md2", "slaves", "sdc3"), "")
	writeTestFile(t, filepath.Join(sys, "block", "md2", "slaves", "nvme0n1p3"), "")
	writeTestFile(t, filepath.Join(sys, "block", "sdc", "device", "model"), "HUS728T8TALE6L4 \n")
	writeTestFile(t, filepath.Join(sys, "block", "nvme0n1", "device", "model"), "HUS728T8TALE6L4\n")
	writeTestFile(t, filepath.Join(sys, "block", "sdb", "queue", "rotational"), "0\n")
	writeTestFile(t, filepath.Join(sys, "block", "sdc", "queue", "rotational"), "1\n")
	writeTestFile(t, filepath.Join(sys, "block", "nvme0n1", "queue", "rotational"), "0\n")

	probe := volumeProbe{configFile: config, mountinfo: mountinfo, sysRoot: sys, usage: func(path string) (uint64, uint64, bool) {
		switch path {
		case ssd:
			return 500, 200, true
		case disk:
			return 8000, 3000, true
		}
		return 0, 0, false
	}}
	shares := []sharedDirectory{
		{Name: "Download", Path: filepath.Join(ssd, "Download")},
		{Name: "Photo", Path: linked},
		{Name: "USB", Path: filepath.Join(base, "external", "USB")},
		{Name: "Web", Path: filepath.Join(ssd, "Web")},
		{Name: "Gone", Path: filepath.Join(ssd, "missing")},
	}
	probe.annotate(shares)

	wantSSD := shareVolume{ID: ssd, Name: "ssd", Disks: []string{"PX-512M8VC"}, MediaType: "ssd", TotalBytes: 500, FreeBytes: 200}
	wantDisk := shareVolume{ID: disk, Name: "Disk", Disks: []string{"HUS728T8TALE6L4 ×2"}, MediaType: "mixed", TotalBytes: 8000, FreeBytes: 3000}
	for index, want := range map[int]shareVolume{0: wantSSD, 1: wantDisk, 3: wantSSD} {
		if shares[index].Volume == nil || !reflect.DeepEqual(*shares[index].Volume, want) {
			t.Fatalf("%s volume = %+v, want %+v", shares[index].Name, shares[index].Volume, want)
		}
	}
	for _, index := range []int{2, 4} {
		if shares[index].Volume != nil {
			t.Fatalf("%s must not be attributed to a volume: %+v", shares[index].Name, shares[index].Volume)
		}
	}
	encoded, err := json.Marshal(shares[2])
	if err != nil || strings.Contains(string(encoded), "volume") {
		t.Fatalf("share without volume serialised as %s (%v)", encoded, err)
	}
}

func TestVolumeProbeDegradesWithoutEvidence(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	share := filepath.Join(base, "vol", "Backup")
	if err := os.MkdirAll(share, 0755); err != nil {
		t.Fatal(err)
	}
	config, mountinfo := filepath.Join(base, "volume.conf"), filepath.Join(base, "mountinfo")
	writeTestFile(t, config, "[VOL_1]\nvolName = HDD\nraidName = /dev/../md3\nmappingName = /dev/mapper/cachedev4\n[VOL_2]\nraidName = /dev/md9\nmappingName = /dev/mapper/cachedev9\n")
	writeTestFile(t, mountinfo, fmt.Sprintf("30 21 253:1 / %s rw - ext4 /dev/mapper/cachedev4 rw\n", filepath.Join(base, "vol")))

	annotate := func(probe volumeProbe) *shareVolume {
		shares := []sharedDirectory{{Name: "Backup", Path: share}}
		probe.annotate(shares)
		return shares[0].Volume
	}
	// 读不到硬盘和容量时仍给出卷名。
	got := annotate(volumeProbe{configFile: config, mountinfo: mountinfo, sysRoot: filepath.Join(base, "no-sys")})
	if got == nil || !reflect.DeepEqual(*got, shareVolume{ID: filepath.Join(base, "vol"), Name: "HDD"}) {
		t.Fatalf("volume without disk evidence = %+v", got)
	}
	for name, probe := range map[string]volumeProbe{
		"no config path":    {mountinfo: mountinfo, sysRoot: base},
		"missing config":    {configFile: filepath.Join(base, "absent.conf"), mountinfo: mountinfo, sysRoot: base},
		"missing mountinfo": {configFile: config, mountinfo: filepath.Join(base, "absent"), sysRoot: base},
	} {
		if got := annotate(probe); got != nil {
			t.Fatalf("%s: unexpected volume %+v", name, got)
		}
	}
	// 既没有卷名也认不出硬盘的卷不展示。
	writeTestFile(t, mountinfo, fmt.Sprintf("30 21 253:1 / %s rw - ext4 /dev/mapper/cachedev9 rw\n", filepath.Join(base, "vol")))
	if got := annotate(volumeProbe{configFile: config, mountinfo: mountinfo, sysRoot: filepath.Join(base, "no-sys")}); got != nil {
		t.Fatalf("unnamed volume without disks = %+v", got)
	}
}

func TestVolumeProbeMemberDisksMediaType(t *testing.T) {
	tests := []struct {
		name       string
		members    []string
		models     map[string]string
		rotational map[string]string
		wantDisks  []string
		wantType   string
	}{
		{
			name: "SSD whole disk", members: []string{"sda"},
			models: map[string]string{"sda": " Model A \n"}, rotational: map[string]string{"sda": "0\n"},
			wantDisks: []string{"Model A"}, wantType: "ssd",
		},
		{
			name: "HDD partition", members: []string{"sdb3"},
			models: map[string]string{"sdb": "Model B"}, rotational: map[string]string{"sdb": "1\n", "sdb3": "0\n"},
			wantDisks: []string{"Model B"}, wantType: "hdd",
		},
		{
			name: "all SSD", members: []string{"sda3", "sdb3"},
			models: map[string]string{"sda": "Model A", "sdb": "Model A"}, rotational: map[string]string{"sda": "0", "sdb": "0"},
			wantDisks: []string{"Model A ×2"}, wantType: "ssd",
		},
		{
			name: "all HDD", members: []string{"sda3", "sdb3"},
			models: map[string]string{"sda": "Model B", "sdb": "Model A"}, rotational: map[string]string{"sda": "1", "sdb": "1"},
			wantDisks: []string{"Model A", "Model B"}, wantType: "hdd",
		},
		{
			name: "mixed despite same model", members: []string{"sda3", "sdb3"},
			models: map[string]string{"sda": "Same model", "sdb": "Same model"}, rotational: map[string]string{"sda": "0", "sdb": "1"},
			wantDisks: []string{"Same model ×2"}, wantType: "mixed",
		},
		{
			name: "NVMe partition", members: []string{"nvme0n1p3"},
			models: map[string]string{"nvme0n1": "NVMe model"}, rotational: map[string]string{"nvme0n1": "0\n", "nvme0n1p3": "1"},
			wantDisks: []string{"NVMe model"}, wantType: "ssd",
		},
		{
			name: "MMC partition without model", members: []string{"mmcblk0p3"},
			rotational: map[string]string{"mmcblk0": "0\n", "mmcblk0p3": "1"}, wantType: "ssd",
		},
		{
			name: "HDD without model", members: []string{"sda3"},
			rotational: map[string]string{"sda": "1"}, wantType: "hdd",
		},
		{
			name: "empty model", members: []string{"sda3"},
			models: map[string]string{"sda": " \n\t"}, rotational: map[string]string{"sda": "0"}, wantType: "ssd",
		},
		{
			name: "same whole disk counted once", members: []string{"sda", "sda1", "sda3"},
			models: map[string]string{"sda": "Model A"}, rotational: map[string]string{"sda": "0"},
			wantDisks: []string{"Model A"}, wantType: "ssd",
		},
		{
			name: "same model does not hide unknown disk", members: []string{"sda3", "sdb3"},
			models: map[string]string{"sda": "Same model", "sdb": "Same model"}, rotational: map[string]string{"sda": "0"},
			wantDisks: []string{"Same model ×2"},
		},
		{
			name: "mixed plus unknown", members: []string{"sda3", "sdb3", "sdc3"},
			rotational: map[string]string{"sda": "0", "sdb": "1"},
		},
		{
			name: "missing rotational does not infer from model", members: []string{"sda3"},
			models: map[string]string{"sda": "SSD HDD model"}, wantDisks: []string{"SSD HDD model"},
		},
		{
			name: "partition rotational alone is not evidence", members: []string{"sda3"},
			rotational: map[string]string{"sda3": "0"},
		},
		{
			name: "do not trim valid disk name again on read failure", members: []string{"sdap3"},
			rotational: map[string]string{"sda": "0"},
		},
		{
			name: "md member is unknown", members: []string{"sda3", "md2"},
			models: map[string]string{"md2": "Array model"}, rotational: map[string]string{"sda": "0", "md2": "0"},
			wantDisks: []string{"Array model"},
		},
		{
			name: "dm member is unknown", members: []string{"sda3", "dm-0"},
			rotational: map[string]string{"sda": "1", "dm-0": "1"},
		},
		{
			name: "loop member is unknown", members: []string{"loop0"},
			rotational: map[string]string{"loop0": "0"},
		},
		{name: "no members"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sys := t.TempDir()
			slaves := filepath.Join(sys, "block", "md1", "slaves")
			if err := os.MkdirAll(slaves, 0755); err != nil {
				t.Fatal(err)
			}
			for _, member := range tt.members {
				writeTestFile(t, filepath.Join(slaves, member), "")
			}
			for disk, model := range tt.models {
				writeTestFile(t, filepath.Join(sys, "block", disk, "device", "model"), model)
			}
			for disk, rotational := range tt.rotational {
				writeTestFile(t, filepath.Join(sys, "block", disk, "queue", "rotational"), rotational)
			}
			probe := volumeProbe{sysRoot: sys}
			disks, mediaType := probe.memberDisks("/dev/md1")
			if len(disks) != len(tt.wantDisks) || (len(disks) > 0 && !reflect.DeepEqual(disks, tt.wantDisks)) || mediaType != tt.wantType {
				t.Fatalf("memberDisks = (%v, %q), want (%v, %q)", disks, mediaType, tt.wantDisks, tt.wantType)
			}
		})
	}
}

func TestVolumeProbeInvalidRotational(t *testing.T) {
	for _, value := range []string{"", "2", "-1", "00", "ssd", "0 1", "0\n1", "0\x00", strings.Repeat("0", 17)} {
		t.Run(fmt.Sprintf("value=%q", value), func(t *testing.T) {
			sys := t.TempDir()
			for _, disk := range []string{"sda", "sdb"} {
				writeTestFile(t, filepath.Join(sys, "block", "md1", "slaves", disk+"3"), "")
				writeTestFile(t, filepath.Join(sys, "block", disk, "device", "model"), "Same model")
			}
			writeTestFile(t, filepath.Join(sys, "block", "sda", "queue", "rotational"), "0\n")
			writeTestFile(t, filepath.Join(sys, "block", "sdb", "queue", "rotational"), value)
			disks, mediaType := (volumeProbe{sysRoot: sys}).memberDisks("/dev/md1")
			if mediaType != "" || !reflect.DeepEqual(disks, []string{"Same model ×2"}) {
				t.Fatalf("invalid rotational: disks=%v mediaType=%q", disks, mediaType)
			}
		})
	}
}

func TestVolumeProbeUnreadableRotational(t *testing.T) {
	sys := t.TempDir()
	writeTestFile(t, filepath.Join(sys, "block", "md1", "slaves", "sda3"), "")
	writeTestFile(t, filepath.Join(sys, "block", "sda", "device", "model"), "Model A")
	// 用目录模拟读取失败，避免测试依赖运行用户的权限或平台 chmod 语义。
	if err := os.MkdirAll(filepath.Join(sys, "block", "sda", "queue", "rotational"), 0755); err != nil {
		t.Fatal(err)
	}
	disks, mediaType := (volumeProbe{sysRoot: sys}).memberDisks("/dev/md1")
	if mediaType != "" || !reflect.DeepEqual(disks, []string{"Model A"}) {
		t.Fatalf("unreadable rotational: disks=%v mediaType=%q", disks, mediaType)
	}
}

func TestVolumeProbeDescribeMediaTypeJSON(t *testing.T) {
	for _, name := range []string{"HDD", "ssd"} {
		for _, mediaType := range []string{"", "ssd", "hdd", "mixed"} {
			t.Run(name+"/"+mediaType, func(t *testing.T) {
				sys := t.TempDir()
				writeTestFile(t, filepath.Join(sys, "block", "md1", "slaves", "sda3"), "")
				if mediaType != "" {
					rotational := "0\n"
					if mediaType == "hdd" {
						rotational = "1\n"
					}
					writeTestFile(t, filepath.Join(sys, "block", "sda", "queue", "rotational"), rotational)
				}
				if mediaType == "mixed" {
					writeTestFile(t, filepath.Join(sys, "block", "md1", "slaves", "sdb3"), "")
					writeTestFile(t, filepath.Join(sys, "block", "sdb", "queue", "rotational"), "1\n")
				}
				probe := volumeProbe{sysRoot: sys}
				volume := probe.describe(mountEntry{point: "/share/data", source: "/dev/cachedev1"}, map[string]volumeEntry{
					"/dev/cachedev1": {name: name, raid: "/dev/md1"},
				})
				if volume == nil || volume.Name != name || volume.MediaType != mediaType || len(volume.Disks) != 0 {
					t.Fatalf("volume without models = %+v, want name=%q mediaType=%q", volume, name, mediaType)
				}
				encoded, err := json.Marshal(volume)
				if err != nil {
					t.Fatal(err)
				}
				if mediaType == "" {
					if strings.Contains(string(encoded), `"media_type"`) {
						t.Fatalf("unknown media type must be omitted: %s", encoded)
					}
				} else if !strings.Contains(string(encoded), fmt.Sprintf(`"media_type":%q`, mediaType)) {
					t.Fatalf("media type missing from JSON: %s", encoded)
				}
			})
		}
	}
}

func TestEnclosingMountPrefersLongestAndLatest(t *testing.T) {
	mounts := parseMountSources([]byte("1 0 8:1 / / rw - ext4 /dev/root rw\n" +
		"2 1 8:2 / /share/CACHEDEV1_DATA rw - ext4 /dev/old rw\n" +
		"3 1 8:3 / /share/CACHEDEV1_DATA rw - ext4 /dev/mapper/cachedev1 rw\n" +
		"4 1 8:4 / /share/CACHEDEV1 rw - ext4 /dev/other rw\n" +
		"5 1 8:5 / /share/with\\040space rw master:1 shared:2 - ext4 /dev/spaced rw\n" +
		"broken line\n"))
	for path, want := range map[string]string{
		"/share/CACHEDEV1_DATA/Download": "/dev/mapper/cachedev1",
		"/share/CACHEDEV1_DATA":          "/dev/mapper/cachedev1",
		"/share/CACHEDEV1/x":             "/dev/other",
		"/share/with space/x":            "/dev/spaced",
		"/elsewhere":                     "/dev/root",
	} {
		if got, ok := enclosingMount(mounts, path); !ok || got.source != want {
			t.Fatalf("%s: source %q ok=%v, want %q", path, got.source, ok, want)
		}
	}
}

func TestVolumeConfigEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "volume.conf")
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{"IPHONEBACKUP_VOLUME_CONFIG": path}))
	if err != nil || cfg.VolumeConfigFile != path {
		t.Fatalf("volume configuration path: %q %v", cfg.VolumeConfigFile, err)
	}
	if _, err := loadRuntimeConfig(mapEnv(map[string]string{"IPHONEBACKUP_VOLUME_CONFIG": "volume.conf"})); err == nil {
		t.Fatal("relative volume configuration accepted")
	}
	if cfg, err := loadRuntimeConfig(mapEnv(nil)); err != nil || cfg.VolumeConfigFile != "" {
		t.Fatalf("volume lookup must be off by default: %q %v", cfg.VolumeConfigFile, err)
	}
}

func TestSharedDirectoryRootsCarryVolume(t *testing.T) {
	a, h, root, _ := sharedDirectoryFixture(t)
	w := historyRequest(t, a, h, "GET", "/api/directories", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"volume"`) {
		t.Fatalf("roots without volume configuration: %d %s", w.Code, w.Body)
	}
	a.runtimeConfig.VolumeConfigFile = filepath.Join(t.TempDir(), "volume.conf")
	writeTestFile(t, a.runtimeConfig.VolumeConfigFile, "[VOL_1]\nvolName = none\nmappingName = /dev/mapper/never-mounted\n")
	w = historyRequest(t, a, h, "GET", "/api/directories", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), root) || strings.Contains(w.Body.String(), `"volume"`) {
		t.Fatalf("roots with unmatched volume configuration: %d %s", w.Code, w.Body)
	}
}
