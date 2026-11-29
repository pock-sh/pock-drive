//go:build !js && !windows

package core

import (
	"os"
	"syscall"
)

func processExited(pid int) bool {
	return syscall.Kill(pid, 0) == syscall.ESRCH
}

func workerProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func stopWorkerGroup(p *os.Process) {
	if p != nil {
		_ = syscall.Kill(-p.Pid, syscall.SIGTERM)
	}
}

func killWorkerGroup(p *os.Process) {
	if p != nil {
		_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	}
}
