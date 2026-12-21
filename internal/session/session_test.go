//go:build !windows

package session

import (
	"os"
	"testing"

	"github.com/NikwaF/gomux/internal/layout"
)

func TestSessionWindowAndPaneLifecycle(t *testing.T) {
	area := layout.Rect{X: 0, Y: 0, W: 81, H: 24}
	s, err := New("0", area, os.Environ(), nil, nil)
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	defer s.Close()

	if len(s.Windows) != 1 || s.Active != 0 {
		t.Fatalf("expected 1 active window, got len=%d active=%d", len(s.Windows), s.Active)
	}

	p0 := s.ActivePane()
	p1, err := s.SplitActive(layout.SplitVertical, area)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	if len(s.ActiveWindow().Panes) != 2 || s.ActivePane().ID != p1.ID {
		t.Fatalf("expected 2 panes with p1 active")
	}

	if !s.FocusDir(layout.DirLeft, area) || s.ActivePane().ID != p0.ID {
		t.Fatalf("expected focus to move back to p0")
	}

	if _, err := s.NewWindow(area, ""); err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	if len(s.Windows) != 2 || s.Active != 1 {
		t.Fatalf("expected 2 windows with index 1 active, got len=%d active=%d", len(s.Windows), s.Active)
	}

	if !s.PrevWindow(area) || s.Active != 0 {
		t.Fatalf("expected PrevWindow to switch to 0, got %d", s.Active)
	}
	if !s.NextWindow(area) || s.Active != 1 {
		t.Fatalf("expected NextWindow to switch to 1, got %d", s.Active)
	}
	if !s.SelectWindow(0, area) || s.Active != 0 {
		t.Fatalf("expected SelectWindow(0) to switch to 0, got %d", s.Active)
	}

	// Remove panes from window 0 -> closes window 0, window 1 remains.
	empty, err := s.RemovePane(p0.ID, area)
	if err != nil || empty {
		t.Fatalf("RemovePane(p0) = (%v, %v)", empty, err)
	}
	empty, err = s.RemovePane(p1.ID, area)
	if err != nil || empty {
		t.Fatalf("RemovePane(p1) = (%v, %v)", empty, err)
	}
	if len(s.Windows) != 1 || s.Active != 0 {
		t.Fatalf("expected 1 remaining window, got len=%d active=%d", len(s.Windows), s.Active)
	}

	// Removing last pane in last window reports session empty.
	lastID := s.ActivePane().ID
	empty, err = s.RemovePane(lastID, area)
	if err != nil || !empty {
		t.Fatalf("RemovePane(last) = (%v, %v), want (true, nil)", empty, err)
	}
}
