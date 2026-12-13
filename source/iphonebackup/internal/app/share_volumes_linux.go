//go:build linux

package app

import (
	"math"
	"syscall"
)

func filesystemUsage(path string) (total, free uint64, ok bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, false
	}
	unit := stat.Frsize
	if unit <= 0 {
		unit = stat.Bsize
	}
	if unit <= 0 || stat.Blocks == 0 || stat.Bavail > stat.Blocks || stat.Blocks > math.MaxUint64/uint64(unit) {
		return 0, 0, false
	}
	return stat.Blocks * uint64(unit), stat.Bavail * uint64(unit), true
}
