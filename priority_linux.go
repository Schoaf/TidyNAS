package main

import "syscall"

// lowerPriority lets everything else on the NAS go first. It affects the current thread only.
func lowerPriority() {
	const (
		ioprioWhoProcess = 1
		ioprioLowest     = 2<<13 | 7 // best effort, lowest level
	)
	thread := syscall.Gettid()
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, thread, 15)
	_, _, _ = syscall.Syscall(syscall.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(thread), ioprioLowest)
}
