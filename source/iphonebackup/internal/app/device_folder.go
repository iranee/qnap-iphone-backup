package app

import (
	"path/filepath"
	"strings"
)

const (
	deviceFolderNameLimit  = 80
	deviceFolderTailLength = 6
)

// deviceFolderName 把设备名变成能在 NAS、SMB 和 Windows 下都安全使用的文件夹名；得不到可用名字时返回空。
func deviceFolderName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\<>:"|?*`, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	name = strings.TrimLeft(name, " .@")
	if len(name) > deviceFolderNameLimit {
		name = strings.ToValidUTF8(name[:deviceFolderNameLimit], "")
	}
	return strings.TrimRight(name, " .")
}

// deviceFolderTail 取设备标识末尾的字母数字，和界面上显示的“尾号”是同一段。
func deviceFolderTail(udid string) string {
	tail := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, udid)
	if len(tail) > deviceFolderTailLength {
		tail = tail[len(tail)-deviceFolderTailLength:]
	}
	return strings.ToUpper(tail)
}

// deviceBackupFolder 返回这台设备在所选位置下使用的文件夹“设备名 尾号”，同名设备靠尾号分开。
// 所选位置本身已是这个文件夹，或设备名还不可用时，原样返回。
func deviceBackupFolder(udid, name, selected string) string {
	selected = filepath.Clean(selected)
	name, tail := deviceFolderName(name), deviceFolderTail(udid)
	if name == "" || tail == "" || filepath.Base(selected) == name+" "+tail {
		return selected
	}
	return filepath.Join(selected, name+" "+tail)
}

// settleDefaultDirectoryUnsafe 备份位置还停在默认目录本身时，把它落到默认目录下这台设备自己的文件夹，返回是否改动。
// 设备刚发现时往往还没读到名字，所以读到名字后还要再调用一次。调用者须持有 app.mu（写锁）。
func (app *application) settleDefaultDirectoryUnsafe(cfg *backupConfig, name string) bool {
	if cfg.BackupDirectory != app.paths.BackupsRoot {
		return false
	}
	target := deviceBackupFolder(cfg.UDID, name, app.paths.BackupsRoot)
	if target == filepath.Clean(app.paths.BackupsRoot) {
		return false
	}
	cfg.BackupDirectory = target
	return true
}
