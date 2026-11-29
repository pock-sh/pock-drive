//go:build windows

package sqlexec

import (
	"os"
	"syscall"
)

const Sandboxed = false

var requiredLayers = []string{}

const minLandlockABI = 0

func childAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }

func HardenParent() error { return nil }

func parentHardened() error { return nil }

func PreferOOMKill() error { return nil }

func limitData(int64) (int64, error) { return 0, nil }

type layerError struct {
	layer string
	err   error
}

func (e *layerError) Error() string { return e.layer + ": " + e.err.Error() }

func sandbox(_ *Job) ([]string, int, error) { return nil, 0, nil }

func sandboxChecks(_ *Job) []string { return nil }

func probe(_ *Job) []string { return nil }

func rss() int64 { return 0 }

func peakRSS() int64 { return 0 }

func killChild(p *os.Process) error { return p.Kill() }
