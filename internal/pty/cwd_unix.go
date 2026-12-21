//go:build !windows

package pty

import (
	"fmt"
	"os"
)

// ProcessCWD returns the current working directory of pid via /proc, or "" if unavailable.
func ProcessCWD(pid int) string {
	if pid <= 0 {
		return ""
	}
	cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return ""
	}
	return cwd
}
