//go:build windows

package pty

// ProcessCWD returns "" on Windows; callers fall back to OSC 7 tracking or the initial directory.
func ProcessCWD(pid int) string {
	return ""
}
