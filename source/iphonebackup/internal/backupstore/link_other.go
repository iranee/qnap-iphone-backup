//go:build !linux

package backupstore

import (
	"os"
	"syscall"
)

func linkFile(sourceDirectory, targetDirectory *os.File, name string) error { return syscall.ENOTSUP }
