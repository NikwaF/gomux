//go:build !windows

package pane

import (
	"strings"
	"testing"
	"time"
)

func TestPaneRunAndExitUnix(t *testing.T) {
	dirty := make(chan struct{}, 1)
	p, err := Start(Config{
		ID:    1,
		Shell: "/bin/sh",
		Args:  []string{"-c", "printf '\\033[38;2;255;0;128mHI\\033[0m\\nGOMUX=%s TERM=%s\\n' \"$GOMUX\" \"$TERM\""},
		Cols:  40,
		Rows:  10,
		OnDirty: func() {
			select {
			case dirty <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Close()

	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for pane process exit")
	}

	// Give the PTY reader goroutine a brief moment to flush final bytes into VT.
	deadline := time.Now().Add(500 * time.Millisecond)
	var text string
	for time.Now().Before(deadline) {
		var sb strings.Builder
		for y := range p.VT().Height() {
			for x := range p.VT().Width() {
				if c := p.VT().CellAt(x, y); c != nil && c.Content != "" {
					sb.WriteString(c.Content)
				}
			}
			sb.WriteByte('\n')
		}
		text = sb.String()
		if strings.Contains(text, "GOMUX=1") && strings.Contains(text, "TERM=xterm-256color") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if !strings.Contains(text, "HI") {
		t.Fatalf("expected 'HI' in VT screen, got:\n%s", text)
	}
	if !strings.Contains(text, "GOMUX=1") || !strings.Contains(text, "TERM=xterm-256color") {
		t.Fatalf("expected env output in VT screen, got:\n%s", text)
	}

	c := p.VT().CellAt(0, 0)
	if c == nil {
		t.Fatal("expected non-nil cell at (0,0)")
	}
	if c.Style.Fg == nil {
		t.Fatal("expected non-nil fg color at (0,0)")
	}
	r, g, b, _ := c.Style.Fg.RGBA()
	if r>>8 != 255 || g>>8 != 0 || b>>8 != 128 {
		t.Fatalf("expected RGB(255,0,128) at (0,0), got RGB(%d,%d,%d) (%#v)", r>>8, g>>8, b>>8, c.Style.Fg)
	}
}
