package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NikwaF/gomux/internal/protocol"
)

func TestParseConfigOptionsAndBindings(t *testing.T) {
	raw := `
# Sample ~/.gomux.conf
set -g prefix C-a
set -g mouse off
set -g base-index 1
set -g status-bg "#1e1e2e"
set -g status-fg colour252
set -g active-border green
set -g passive-border 8
set -g resize-step 4
set -g history-limit 20000
bind | split-window -h
bind - split-window -v
`
	cfg := Default()
	if err := Parse(bufio.NewScanner(strings.NewReader(raw)), &cfg); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.PrefixRune != 'a' {
		t.Fatalf("PrefixRune = %q, want 'a'", cfg.PrefixRune)
	}
	if cfg.Mouse {
		t.Fatal("expected Mouse = false")
	}
	if cfg.BaseIndex != 1 {
		t.Fatalf("BaseIndex = %d, want 1", cfg.BaseIndex)
	}
	wantBg := protocol.CellColor{Kind: protocol.ColorRGB, R: 0x1e, G: 0x1e, B: 0x2e}
	if cfg.StatusBg != wantBg {
		t.Fatalf("StatusBg = %+v, want %+v", cfg.StatusBg, wantBg)
	}
	if cfg.StatusFg != (protocol.CellColor{Kind: protocol.ColorPalette, Index: 252}) {
		t.Fatalf("StatusFg = %+v", cfg.StatusFg)
	}
	if cfg.ActiveBorder != (protocol.CellColor{Kind: protocol.ColorPalette, Index: 2}) {
		t.Fatalf("ActiveBorder = %+v", cfg.ActiveBorder)
	}
	if cfg.ResizeStep != 4 || cfg.HistoryLimit != 20000 {
		t.Fatalf("ResizeStep=%d HistoryLimit=%d", cfg.ResizeStep, cfg.HistoryLimit)
	}
	if cfg.Bindings["|"] != "split-window -h" || cfg.Bindings["-"] != "split-window -v" {
		t.Fatalf("Bindings = %+v", cfg.Bindings)
	}
}

func TestLoadIntoOverlayNestedSourceUnbindAndStrict(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.conf")
	mainPath := filepath.Join(dir, "gomux.conf")

	if err := os.WriteFile(themePath, []byte("set -g status-bg \"#123456\"\nset -g active-border \"#abcdef\"\n"), 0o600); err != nil {
		t.Fatalf("write theme: %v", err)
	}
	mainContent := strings.Join([]string{
		"set -g prefix C-a",
		"bind | split-window -h",
		"bind r source-file " + mainPath,
		"unbind |",
		"source-file theme.conf",
	}, "\n")
	if err := os.WriteFile(mainPath, []byte(mainContent), 0o600); err != nil {
		t.Fatalf("write main: %v", err)
	}

	cfg := Default()
	cfg.ResizeStep = 5 // should be preserved when not overridden by sourced file
	if err := LoadInto(mainPath, &cfg); err != nil {
		t.Fatalf("LoadInto: %v", err)
	}
	if cfg.PrefixRune != 'a' {
		t.Fatalf("PrefixRune = %q, want 'a'", cfg.PrefixRune)
	}
	if cfg.ResizeStep != 5 {
		t.Fatalf("ResizeStep = %d, want preserved 5", cfg.ResizeStep)
	}
	if _, exists := cfg.Bindings["|"]; exists {
		t.Fatal("expected unbind | to remove binding")
	}
	if cfg.Bindings["r"] != "source-file "+mainPath {
		t.Fatalf("bind r = %q", cfg.Bindings["r"])
	}
	wantBg := protocol.CellColor{Kind: protocol.ColorRGB, R: 0x12, G: 0x34, B: 0x56}
	if cfg.StatusBg != wantBg {
		t.Fatalf("nested theme StatusBg = %+v, want %+v", cfg.StatusBg, wantBg)
	}

	// Missing file must return an error from LoadInto.
	if err := LoadInto(filepath.Join(dir, "missing.conf"), &cfg); err == nil {
		t.Fatal("expected error for missing source-file target")
	}

	// Recursion guard catches self-sourcing loop cleanly.
	loopPath := filepath.Join(dir, "loop.conf")
	_ = os.WriteFile(loopPath, []byte("source-file "+loopPath+"\n"), 0o600)
	if err := LoadInto(loopPath, &cfg); err == nil || !strings.Contains(err.Error(), "recursion limit") {
		t.Fatalf("expected recursion limit error, got %v", err)
	}

	// ApplyOptionStrict rejects unknown options.
	if err := ApplyOptionStrict(&cfg, "not-an-option", "123"); err == nil {
		t.Fatal("expected error for unknown option in ApplyOptionStrict")
	}

	// Clone isolates Bindings map.
	cloned := cfg.Clone()
	cloned.Bindings["z"] = "zoom"
	if _, leaked := cfg.Bindings["z"]; leaked {
		t.Fatal("Clone did not isolate Bindings map")
	}
}
