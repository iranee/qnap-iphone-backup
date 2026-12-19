package app

import (
	"runtime"
	"syscall"
)

const (
	backupCheckNice  = 10
	ioprioWhoProcess = 1
	ioprioClassIdle  = 3
	ioprioClassShift = 13
)

// 内容核验读完整备份，只降低当前线程的 CPU 与磁盘优先级。
// 不解锁线程：协程结束时线程随之退出，降级不会传给其他协程。
func lowerBackupCheckPriority() {
	runtime.LockOSThread()
	tid := syscall.Gettid()
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, tid, backupCheckNice)
	_, _, _ = syscall.Syscall(syscall.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), ioprioClassIdle<<ioprioClassShift)
}
