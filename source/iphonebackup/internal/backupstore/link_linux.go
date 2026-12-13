//go:build linux

package backupstore

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// linkFile 为来源目录里的文件在目标目录建立同名硬链接；不跟随符号链接。
// 调用方随后核对链接到的确实是已核对过的那个文件。
func linkFile(sourceDirectory, targetDirectory *os.File, name string) error {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_LINKAT, sourceDirectory.Fd(), uintptr(unsafe.Pointer(p)), targetDirectory.Fd(), uintptr(unsafe.Pointer(p)), 0, 0)
	runtime.KeepAlive(sourceDirectory)
	runtime.KeepAlive(targetDirectory)
	if errno != 0 {
		return errno
	}
	return nil
}
