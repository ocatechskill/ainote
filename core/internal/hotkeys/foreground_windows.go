//go:build windows

package hotkeys

import "syscall"

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
)

// ASFW_ANY lets any process take the foreground while the hotkey's activation
// right is in effect.
const asfwAny = 0xFFFFFFFF

// allowSetForeground hands the foreground-activation right that Windows grants
// to the process owning a just-pressed hotkey over to other processes. Without
// it, window.focus() in the Neutralino process can be refused by the Windows
// foreground lock and Ctrl+Alt+N would only flash the taskbar button.
func allowSetForeground() {
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(asfwAny))
}
