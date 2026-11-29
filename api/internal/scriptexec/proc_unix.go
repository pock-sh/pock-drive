//go:build !js && !windows

package scriptexec

import (
	"os"
	"syscall"
)

func childProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
func killChild(p *os.Process) error       { return syscall.Kill(-p.Pid, syscall.SIGKILL) }
