//go:build windows

package scriptexec

import (
	"os"
	"syscall"
)

func childProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
func killChild(p *os.Process) error       { return p.Kill() }
