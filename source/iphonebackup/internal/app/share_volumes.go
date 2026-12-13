package app

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// shareVolume 描述共享文件夹所在的存储卷。ID 是挂载点，只供界面分组，不展示。
type shareVolume struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Disks      []string `json:"disks,omitempty"`
	MediaType  string   `json:"media_type,omitempty"`
	TotalBytes uint64   `json:"total_bytes,omitempty"`
	FreeBytes  uint64   `json:"free_bytes,omitempty"`
}

// volumeProbe 只读地把共享文件夹对应到卷和硬盘；任何一步读不到都只是少返回信息。
type volumeProbe struct {
	configFile string
	mountinfo  string
	sysRoot    string
	usage      func(path string) (total, free uint64, ok bool)
}

type volumeEntry struct{ name, raid string }

type mountEntry struct{ point, source, fsType string }

var blockNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// 仅采用可识别的物理整盘节点；md、dm、loop 等虚拟设备的 rotational 不代表成员介质。
var physicalDiskNamePattern = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)$`)

func (app *application) volumeProbe() volumeProbe {
	return volumeProbe{
		configFile: app.runtimeConfig.VolumeConfigFile,
		mountinfo:  "/proc/self/mountinfo",
		sysRoot:    "/sys",
		usage:      filesystemUsage,
	}
}

func readFileLimited(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), limit)
	}
	return data, nil
}

// parseVolumeConfig 解析 QTS 的 volume.conf，返回 mappingName（卷的块设备）到卷名与阵列的对应。
func parseVolumeConfig(data []byte) map[string]volumeEntry {
	result := make(map[string]volumeEntry)
	mapping, entry := "", volumeEntry{}
	flush := func() {
		if mapping != "" {
			result[mapping] = entry
		}
		mapping, entry = "", volumeEntry{}
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "volName":
			entry.name = cleanLabel(value)
		case "raidName":
			entry.raid = value
		case "mappingName":
			mapping = value
		}
	}
	flush()
	return result
}

func parseMountSources(data []byte) []mountEntry {
	var mounts []mountEntry
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		for i := 5; i+2 < len(fields); i++ {
			if fields[i] == "-" {
				mounts = append(mounts, mountEntry{point: unescapeMountField(fields[4]), source: unescapeMountField(fields[i+2]), fsType: fields[i+1]})
				break
			}
		}
	}
	return mounts
}

// enclosingMount 取作为 path 最长前缀的挂载点；同一挂载点叠加多次时以后挂的为准。
func enclosingMount(mounts []mountEntry, path string) (mountEntry, bool) {
	best, found := mountEntry{}, false
	for _, mount := range mounts {
		if !pathHasMountPrefix(path, mount.point) {
			continue
		}
		if !found || len(mount.point) >= len(best.point) {
			best, found = mount, true
		}
	}
	return best, found
}

func (p volumeProbe) mounts() []mountEntry {
	data, err := readFileLimited(p.mountinfo, 4<<20)
	if err != nil {
		return nil
	}
	return parseMountSources(data)
}

func deviceMediaMount(mount mountEntry) bool {
	mediaFS := func(value string) bool {
		switch strings.ToLower(strings.TrimPrefix(value, "fuse.")) {
		case "gphotofs", "gphoto2", "ptp", "ptpfs", "mtp", "mtpfs", "jmtpfs", "simple-mtpfs", "go-mtpfs", "ifuse", "afc":
			return true
		}
		return false
	}
	if mediaFS(mount.fsType) {
		return true
	}
	if mount.fsType == "fuse" || strings.HasPrefix(mount.fsType, "fuse.") {
		source := strings.ToLower(mount.source)
		return mediaFS(source) || strings.HasPrefix(source, "gphoto2://") || strings.HasPrefix(source, "mtp://") || strings.HasPrefix(source, "afc://")
	}
	return false
}

func deviceMediaPath(mounts []mountEntry, path string) bool {
	if mount, ok := enclosingMount(mounts, path); ok && deviceMediaMount(mount) {
		return true
	}
	resolved, err := resolvePathForContainment(path)
	if err != nil || resolved == path {
		return false
	}
	mount, ok := enclosingMount(mounts, resolved)
	return ok && deviceMediaMount(mount)
}

func filterBackupDirectories(shares []sharedDirectory, mounts []mountEntry) []sharedDirectory {
	kept := shares[:0]
	for _, share := range shares {
		if !deviceMediaPath(mounts, share.Path) {
			kept = append(kept, share)
		}
	}
	return kept
}

func cleanLabel(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	if len(value) > 64 {
		value = strings.ToValidUTF8(value[:64], "")
	}
	return value
}

// memberDisks 返回阵列成员硬盘的型号及介质类型；同型号多块合并成“型号 ×N”。
// 只有所有成员的物理整盘 rotational 都已知时，才返回 ssd、hdd 或 mixed。
func (p volumeProbe) memberDisks(raid string) ([]string, string) {
	array := filepath.Base(raid)
	if !blockNamePattern.MatchString(array) {
		return nil, ""
	}
	members, err := os.ReadDir(filepath.Join(p.sysRoot, "block", array, "slaves"))
	if err != nil {
		return nil, ""
	}
	seen := make(map[string]bool)
	counts := make(map[string]int)
	allKnown := len(members) > 0
	hasSSD, hasHDD := false, false
	for _, member := range members {
		name := member.Name()
		if !blockNamePattern.MatchString(name) {
			allKnown = false
			continue
		}
		// 成员通常是分区（sdb3、nvme0n1p3、mmcblk0p3），型号挂在整盘节点下。
		whole := strings.TrimRight(name, "0123456789")
		candidates := []string{name, whole, strings.TrimSuffix(whole, "p")}
		for _, disk := range candidates {
			if disk == "" {
				continue
			}
			data, err := readFileLimited(filepath.Join(p.sysRoot, "block", disk, "device", "model"), 256)
			if err != nil {
				continue
			}
			if model := cleanLabel(string(data)); model != "" && !seen[disk] {
				seen[disk] = true
				counts[model]++
			}
			break
		}

		// 介质判断不依赖型号是否可读，也不能因同型号或同盘去重而漏掉未知成员。
		known := false
		for _, disk := range candidates {
			if !physicalDiskNamePattern.MatchString(disk) {
				continue
			}
			data, err := readFileLimited(filepath.Join(p.sysRoot, "block", disk, "queue", "rotational"), 16)
			if err == nil {
				switch strings.TrimSpace(string(data)) {
				case "0":
					hasSSD, known = true, true
				case "1":
					hasHDD, known = true, true
				}
			}
			// 已定位整盘但读不到时保持未知，不再尝试截短后可能指向别盘的名字。
			break
		}
		allKnown = allKnown && known
	}
	disks := make([]string, 0, len(counts))
	for model, count := range counts {
		if count > 1 {
			model = fmt.Sprintf("%s ×%d", model, count)
		}
		disks = append(disks, model)
	}
	sort.Strings(disks)
	mediaType := ""
	if allKnown {
		switch {
		case hasSSD && hasHDD:
			mediaType = "mixed"
		case hasSSD:
			mediaType = "ssd"
		case hasHDD:
			mediaType = "hdd"
		}
	}
	return disks, mediaType
}

func (p volumeProbe) describe(mount mountEntry, volumes map[string]volumeEntry) *shareVolume {
	entry, ok := volumes[mount.source]
	if !ok {
		return nil
	}
	disks, mediaType := p.memberDisks(entry.raid)
	volume := &shareVolume{ID: mount.point, Name: entry.name, Disks: disks, MediaType: mediaType}
	if volume.Name == "" && len(volume.Disks) == 0 {
		return nil
	}
	if p.usage != nil {
		if total, free, ok := p.usage(mount.point); ok {
			volume.TotalBytes, volume.FreeBytes = total, free
		}
	}
	return volume
}

func (p volumeProbe) annotate(shares []sharedDirectory) {
	if p.configFile == "" || len(shares) == 0 {
		return
	}
	config, err := readFileLimited(p.configFile, 1<<20)
	if err != nil {
		return
	}
	volumes := parseVolumeConfig(config)
	if len(volumes) == 0 {
		return
	}
	mountinfo, err := readFileLimited(p.mountinfo, 4<<20)
	if err != nil {
		return
	}
	mounts := parseMountSources(mountinfo)
	described := make(map[string]*shareVolume)
	for i := range shares {
		resolved, err := filepath.EvalSymlinks(shares[i].Path)
		if err != nil {
			continue
		}
		mount, ok := enclosingMount(mounts, resolved)
		if !ok {
			continue
		}
		volume, seen := described[mount.point]
		if !seen {
			volume = p.describe(mount, volumes)
			described[mount.point] = volume
		}
		shares[i].Volume = volume
	}
}
