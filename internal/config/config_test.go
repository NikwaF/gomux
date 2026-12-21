package config

import (
	"bufio"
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
