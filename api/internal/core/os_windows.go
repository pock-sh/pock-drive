//go:build windows

package core

import (
	"os"
	"syscall"
)

func processExited(pid int) bool {
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return true
	}
	var code uint32
	err = syscall.GetExitCodeProcess(h, &code)
	_ = syscall.CloseHandle(h)
	return err != nil || code != 259 // STILL_ACTIVE = 259
}

func workerProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}

func stopWorkerGroup(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}

func killWorkerGroup(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}
