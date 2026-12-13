package app

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDeviceMediaMountTypes(t *testing.T) {
	for _, fs := range []string{"gphotofs", "fuse.gphotofs", "ptpfs", "fuse.mtpfs", "fuse.jmtpfs", "fuse.simple-mtpfs", "fuse.go-mtpfs", "fuse.ifuse", "fuse.afc"} {
		t.Run(fs, func(t *testing.T) {
			if !deviceMediaMount(mountEntry{fsType: fs, source: "usb-device"}) {
				t.Fatal("device media mount accepted as storage")
			}
		})
	}
	for _, source := range []string{"gphotofs", "jmtpfs", "gphoto2://[usb:001,002]", "mtp://[usb:001,002]", "afc://device"} {
		if !deviceMediaMount(mountEntry{fsType: "fuse", source: source}) {
			t.Errorf("generic fuse media source not excluded: %s", source)
		}
	}
	for _, fs := range []string{"ext4", "exfat", "ntfs", "ntfs3", "fuseblk", "fuse.ntfs-3g", "fuse.exfat", "vfat", "btrfs", "cifs", "nfs", "fuse.sshfs", "fuse.gvfsd-fuse"} {
		for _, source := range []string{"/dev/sdq1", "Apple iPhone", "gphotofs-backups"} {
			if deviceMediaMount(mountEntry{fsType: fs, source: source}) {
				t.Errorf("ordinary storage wrongly excluded: %s %s", fs, source)
			}
		}
	}
	if deviceMediaMount(mountEntry{fsType: "ext4", source: "gphotofs"}) {
		t.Fatal("filesystem label treated as device protocol")
	}
}

func TestDeviceMediaMountParsingAndNestedPaths(t *testing.T) {
	mounts := parseMountSources([]byte("1 0 8:1 / / rw - ext4 /dev/root rw\n" +
		"2 1 0:1 / /share/External/Apple\\040iPhone rw shared:1 - fuse.gphotofs gphotofs rw\n" +
		"3 1 8:2 / /share/External/USB rw - exfat /dev/sdb1 rw\n" +
		"4 1 0:2 / /share/External/Old rw - fuse.mtpfs mtpfs rw\n" +
		"5 1 8:3 / /share/External/Old rw - ntfs3 /dev/sdc1 rw\n"))
	if len(mounts) != 5 || mounts[1].fsType != "fuse.gphotofs" || mounts[1].point != "/share/External/Apple iPhone" {
		t.Fatalf("mount metadata lost: %+v", mounts)
	}
	for _, path := range []string{"/share/External/Apple iPhone", "/share/External/Apple iPhone/DCIM/new"} {
		if !deviceMediaPath(mounts, path) {
			t.Errorf("media path accepted: %s", path)
		}
	}
	for _, path := range []string{"/share/External", "/share/External/Apple iPhone backups", "/share/External/USB/Backup", "/share/External/Old"} {
		if deviceMediaPath(mounts, path) {
			t.Errorf("disk path excluded: %s", path)
		}
	}
}

func TestDeviceMediaDirectoryFilteringAndAdmission(t *testing.T) {
	a, _, base, _ := sharedDirectoryFixture(t)
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	phone := filepath.Join(base, "camera")
	disk := filepath.Join(base, "usb")
	for _, path := range []string{phone, disk} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "phone-alias")
	if err := os.Symlink(phone, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	mounts := []mountEntry{
		{point: base, fsType: "ext4", source: "/dev/sda1"},
		{point: phone, fsType: "fuse.gphotofs", source: "gphotofs"},
		{point: disk, fsType: "fuseblk", source: "/dev/sdb1"},
	}
	shares := []sharedDirectory{
		{Name: "External", Path: base},
		{Name: "Unrelated name", Path: phone},
		{Name: "Camera alias", Path: alias},
		{Name: "Apple iPhone", Path: disk},
	}
	filtered := filterBackupDirectories(shares, mounts)
	if len(filtered) != 2 || filtered[0].Path != base || filtered[1].Path != disk {
		t.Fatalf("filter must follow mounts, not labels: %+v", filtered)
	}
	for _, path := range []string{phone, filepath.Join(phone, "missing"), alias, filepath.Join(alias, "missing")} {
		handle, _, _, err := a.openDirectoryRootOnMounts(path, mounts)
		if err == nil {
			handle.Close()
			t.Fatalf("direct media path accepted: %s", path)
		}
	}
	for _, path := range []string{base, disk, filepath.Join(disk, "new")} {
		handle, _, _, err := a.openDirectoryRootOnMounts(path, mounts)
		if err != nil {
			t.Fatalf("normal internal/external disk rejected: %s: %v", path, err)
		}
		handle.Close()
	}
	if _, err := os.Stat(filepath.Join(phone, "missing")); !os.IsNotExist(err) {
		t.Fatal("filter or admission touched media contents")
	}
}

func TestDeviceMediaFilterIndependentOfVolumeConfiguration(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "mountinfo")
	media := filepath.Join(base, "phone")
	escaped := strings.ReplaceAll(media, " ", `\040`)
	writeTestFile(t, path, fmt.Sprintf("2 1 0:1 / %s rw - fuse.gphotofs gphotofs rw\n", escaped))
	probe := volumeProbe{mountinfo: path}
	shares := []sharedDirectory{{Name: "Phone", Path: media}, {Name: "USB", Path: filepath.Join(base, "usb")}}
	if got := filterBackupDirectories(append([]sharedDirectory(nil), shares...), probe.mounts()); len(got) != 1 || got[0].Name != "USB" {
		t.Fatalf("missing volume.conf disabled protocol filtering: %+v", got)
	}
	probe.mountinfo = filepath.Join(base, "unavailable")
	if got := filterBackupDirectories(append([]sharedDirectory(nil), shares...), probe.mounts()); !reflect.DeepEqual(got, shares) {
		t.Fatalf("unavailable mount evidence excluded ordinary storage: %+v", got)
	}
}
