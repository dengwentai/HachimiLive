//go:build windows

package driver

import "syscall"

var (
	user32DLL                 = syscall.NewLazyDLL("user32.dll")
	procAllowSetForegroundWin = user32DLL.NewProc("AllowSetForegroundWindow")
)

// allowSidecarForeground grants the headless Windows sidecar child process
// permission to call SetForegroundWindow when the host window owns focus.
func allowSidecarForeground(pid int) {
	if pid <= 0 {
		return
	}
	_, _, _ = procAllowSetForegroundWin.Call(uintptr(uint32(pid)))
}
