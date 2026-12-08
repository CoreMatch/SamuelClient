//go:build windows

package interop

import (
	"syscall"
	"unsafe"
)

const (
	// processQueryLimitedInformation is the access right needed to open a live
	// process object for a status query; it is granted even across elevation
	// boundaries where PROCESS_QUERY_INFORMATION would be denied.
	processQueryLimitedInformation = 0x1000
	// stillActive (259) is the termination status reported while the process
	// object has not exited.
	stillActive = 259
)

var (
	modkernel32            = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess        = modkernel32.NewProc("OpenProcess")
	procGetExitCodeProcess = modkernel32.NewProc("GetExitCodeProcess")
	procCloseHandle        = modkernel32.NewProc("CloseHandle")
)

// pidAlive is the Windows liveness probe. The Unix probe cannot be reused here:
// os.FindProcess always succeeds on Windows and Process.Signal rejects every
// signal except Kill, so signal 0 would report even our own pid as dead.
// Instead the pid is opened as a process object and queried for its
// termination status, which is the documented Windows existence test.
func pidAlive(pid int) bool {
	if uint64(pid) > 0xFFFFFFFF {
		return false
	}
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		// No process object for that pid (or it is not queryable): stale.
		return false
	}
	defer procCloseHandle.Call(handle)

	var exitCode uint32
	if ret, _, _ := procGetExitCodeProcess.Call(handle, uintptr(unsafe.Pointer(&exitCode))); ret == 0 {
		return false
	}
	return exitCode == stillActive
}
