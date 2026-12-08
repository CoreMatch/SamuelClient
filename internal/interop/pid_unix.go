//go:build !windows

package interop

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// pidAlive is the Unix liveness probe: a /proc entry is authoritative on Linux,
// and everything else falls back to the POSIX signal 0 existence test.
func pidAlive(pid int) bool {
	if _, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid))); err == nil {
		return true
	}
	// Non-Linux fallback: process existence probe.
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// Signal 0 probes without delivering; EPERM means "exists but not ours",
	// which still counts as alive for staleness purposes.
	err = p.Signal(syscall.Signal(0))
	return err == nil || os.IsPermission(err)
}
