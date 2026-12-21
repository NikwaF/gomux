package pty

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// PTY abstracts an interactive pseudo-terminal across Unix and Windows (ConPTY).
type PTY interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
	Wait() error
	Pid() int
}

// Config configures a new PTY process.
type Config struct {
	Shell string
	Args  []string
	Dir   string
	Env   []string
	Cols  int
	Rows  int
}

// DefaultShell returns the platform default interactive shell.
// On Linux/Unix: $SHELL, falling back to /bin/bash (then /bin/sh).
// On Windows: pwsh.exe, falling back to powershell.exe.
func DefaultShell() string {
	if runtime.GOOS == "windows" {
		if path, err := exec.LookPath("pwsh.exe"); err == nil {
			return path
		}
		if path, err := exec.LookPath("powershell.exe"); err == nil {
			return path
		}
		return "powershell.exe"
	}

	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}

// BuildEnv clones base and guarantees TERM=xterm-256color and GOMUX=1 are set.
// Key matching is case-insensitive to handle Windows environment variables cleanly.
func BuildEnv(base []string) []string {
	out := make([]string, 0, len(base)+2)
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok && (strings.EqualFold(k, "TERM") || strings.EqualFold(k, "GOMUX")) {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "TERM=xterm-256color", "GOMUX=1")
	return out
}

// IsNested reports whether the current environment is already inside a gomux session.
func IsNested(env []string) bool {
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "GOMUX") && v != "" {
			return true
		}
	}
	return false
}
