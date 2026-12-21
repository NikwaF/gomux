package layout

import (
	"errors"
	"testing"
)

func TestSplitAndRects(t *testing.T) {
	area := Rect{X: 0, Y: 0, W: 81, H: 24}
	tree := NewTree(0)

	if err := tree.Split(0, 1, SplitVertical, area); err != nil {
		t.Fatalf("Split vertical: %v", err)
	}
	if tree.Active != 1 {
		t.Fatalf("Active = %d, want 1", tree.Active)
	}
	rects := tree.Rects(area)
	if len(rects) != 2 {
		t.Fatalf("len(rects) = %d, want 2", len(rects))
	}
	if rects[0].Rect != (Rect{X: 0, Y: 0, W: 40, H: 24}) {
		t.Fatalf("left rect = %+v, want {0 0 40 24}", rects[0].Rect)
	}
	if rects[1].Rect != (Rect{X: 41, Y: 0, W: 40, H: 24}) {
		t.Fatalf("right rect = %+v, want {41 0 40 24}", rects[1].Rect)
	}

	// Split right pane horizontally.
	if err := tree.Split(1, 2, SplitHorizontal, area); err != nil {
		t.Fatalf("Split horizontal: %v", err)
	}
	rects = tree.Rects(area)
	if len(rects) != 3 {
		t.Fatalf("len(rects) = %d, want 3", len(rects))
	}

	// Verify T-junction border exists at (40, 11) or (40, 12) where inner horizontal meets outer vertical.
	borders := tree.Borders(area)
	foundJunction := false
	for _, b := range borders {
		if b.X == 40 && b.Char == '├' {
			foundJunction = true
			if !b.Active {
				t.Fatalf("expected junction touching active pane to be active: %+v", b)
			}
			break
		}
	}
	if !foundJunction {
		t.Fatalf("expected '├' junction at x=40 in borders: %+v", borders)
	}
}

func TestSplitMinSizeGuard(t *testing.T) {
	tree := NewTree(0)

	// Exactly 20 wide cannot hold 10 + 1 border + 10.
	if err := tree.Split(0, 1, SplitVertical, Rect{X: 0, Y: 0, W: 20, H: 10}); !errors.Is(err, ErrTooSmall) {
		t.Fatalf("expected ErrTooSmall for width 20, got %v", err)
	}
	// Exactly 21 wide can hold 10 + 1 + 10.
	if err := tree.Split(0, 1, SplitVertical, Rect{X: 0, Y: 0, W: 21, H: 10}); err != nil {
		t.Fatalf("expected split to succeed for width 21, got %v", err)
	}

	// Height 8 cannot hold 4 + 1 border + 4.
	tree2 := NewTree(0)
	if err := tree2.Split(0, 1, SplitHorizontal, Rect{X: 0, Y: 0, W: 20, H: 8}); !errors.Is(err, ErrTooSmall) {
		t.Fatalf("expected ErrTooSmall for height 8, got %v", err)
	}
	// Height 9 succeeds.
	if err := tree2.Split(0, 1, SplitHorizontal, Rect{X: 0, Y: 0, W: 20, H: 9}); err != nil {
		t.Fatalf("expected split to succeed for height 9, got %v", err)
	}
}

func TestFocusDirResizeZoomAndRemove(t *testing.T) {
	area := Rect{X: 0, Y: 0, W: 81, H: 25}
	tree := NewTree(0)
	if err := tree.Split(0, 1, SplitVertical, area); err != nil {
		t.Fatal(err)
	}
	if err := tree.Split(1, 2, SplitHorizontal, area); err != nil {
		t.Fatal(err)
	}

	// Active is 2 (bottom-right). Focus up -> 1 (top-right).
	if !tree.FocusDir(DirUp, area) || tree.Active != 1 {
		t.Fatalf("FocusDir(Up) active=%d, want 1", tree.Active)
	}
	// Focus left -> 0 (left).
	if !tree.FocusDir(DirLeft, area) || tree.Active != 0 {
		t.Fatalf("FocusDir(Left) active=%d, want 0", tree.Active)
	}
	// Focus left again -> no-op.
	if tree.FocusDir(DirLeft, area) {
		t.Fatal("expected FocusDir(Left) at leftmost edge to return false")
	}

	// Resize pane 0 right by 5 cells.
	if !tree.Resize(0, DirRight, 5, area) {
		t.Fatal("expected Resize right to succeed")
	}
	r0, _ := tree.paneRect(0, area)
	if r0.W != 45 {
		t.Fatalf("pane 0 width after resize = %d, want 45", r0.W)
	}

	// Resize past minimum clamps cleanly.
	tree.Resize(0, DirLeft, 100, area)
	r0, _ = tree.paneRect(0, area)
	if r0.W != MinPaneWidth {
		t.Fatalf("pane 0 clamped width = %d, want %d", r0.W, MinPaneWidth)
	}

	// Zoom mode shows only active pane across full area.
	if !tree.ToggleZoom() {
		t.Fatal("expected ToggleZoom to return true")
	}
	zRects := tree.Rects(area)
	if len(zRects) != 1 || zRects[0].PaneID != 0 || zRects[0].Rect != area {
		t.Fatalf("zoomed rects = %+v, want single pane 0 full area", zRects)
	}
	if len(tree.Borders(area)) != 0 {
		t.Fatal("expected no borders while zoomed")
	}
	// Splitting clears zoom.
	if err := tree.Split(0, 3, SplitHorizontal, area); err != nil {
		t.Fatalf("Split while zoomed: %v", err)
	}
	if tree.Zoomed {
		t.Fatal("expected split to clear zoom")
	}

	// Remove panes down to empty.
	for _, id := range []int{3, 0, 1} {
		next, err := tree.Remove(id)
		if err != nil {
			t.Fatalf("Remove(%d): %v", id, err)
		}
		if next < 0 {
			t.Fatalf("unexpected empty tree after removing %d", id)
		}
	}
	next, err := tree.Remove(2)
	if err != nil || next != -1 || tree.Count() != 0 {
		t.Fatalf("final Remove(2) = (%d, %v), count=%d", next, err, tree.Count())
	}
}
