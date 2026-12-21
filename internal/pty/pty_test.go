package pty

import (
	"os"
	"runtime"
	"slices"
	"testing"
)

func TestBuildEnvAndIsNested(t *testing.T) {
	base := []string{"PATH=/usr/bin", "Term=dumb", "HOME=/home/test", "Gomux=0"}
	got := BuildEnv(base)

	if !slices.Contains(got, "TERM=xterm-256color") {
		t.Fatalf("expected TERM=xterm-256color in %v", got)
	}
	if !slices.Contains(got, "GOMUX=1") {
		t.Fatalf("expected GOMUX=1 in %v", got)
	}
	if slices.Contains(got, "Term=dumb") {
		t.Fatalf("expected old Term=dumb to be replaced in %v", got)
	}
	if slices.Contains(got, "Gomux=0") {
		t.Fatalf("expected old Gomux=0 to be replaced in %v", got)
	}
	if !slices.Contains(got, "PATH=/usr/bin") || !slices.Contains(got, "HOME=/home/test") {
		t.Fatalf("expected unrelated env vars to be preserved in %v", got)
	}
	if !IsNested(got) {
		t.Fatalf("expected IsNested(got) to be true")
	}
	if IsNested([]string{"PATH=/usr/bin", "GOMUX="}) {
		t.Fatalf("expected empty GOMUX= not to be treated as nested")
	}
}

func TestDefaultShell(t *testing.T) {
	sh := DefaultShell()
	if sh == "" {
		t.Fatal("DefaultShell returned empty string")
	}
}

func TestProcessCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := ProcessCWD(os.Getpid()); got != "" {
			t.Fatalf("expected empty CWD on windows, got %q", got)
		}
		return
	}
	want, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	if got := ProcessCWD(os.Getpid()); got != want {
		t.Fatalf("ProcessCWD(%d) = %q, want %q", os.Getpid(), got, want)
	}
}
