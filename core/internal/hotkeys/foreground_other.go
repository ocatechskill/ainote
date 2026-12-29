//go:build !windows

package hotkeys

// allowSetForeground is a no-op outside Windows; the foreground lock is a
// Win32 concept and AINote 1.0 targets Windows 11.
func allowSetForeground() {}
