package ui

import (
	"testing"

	"github.com/NikwaF/gomux/internal/protocol"
)

func TestDiffGridModes(t *testing.T) {
	g1 := NewGrid(10, 6)
	g1.CursorHidden = false
	g1.CursorX, g1.CursorY = 1, 1

	// Initial diff must be a full snapshot.
	mt, f := DiffGrid(nil, g1)
	if mt != protocol.MsgFrameSnapshot || len(f.Rows) != 6 {
		t.Fatalf("initial diff = (type=%v, rows=%d), want snapshot with 6 rows", mt, len(f.Rows))
	}

	// Identical grid produces no update.
	mt, _ = DiffGrid(g1, g1)
	if mt != 0 {
		t.Fatalf("identical diff = %v, want 0", mt)
	}

	// Single row change produces MsgFrameDiff with only that row.
	g2 := NewGrid(10, 6)
	g2.CursorHidden = false
	g2.CursorX, g2.CursorY = 1, 1
	g2.Rows[2][3] = protocol.Cell{Content: "X", Width: 1}
	mt, f = DiffGrid(g1, g2)
	if mt != protocol.MsgFrameDiff || len(f.Rows) != 1 || f.Rows[0].Y != 2 {
		t.Fatalf("single-row diff = (type=%v, rows=%+v), want diff for row 2", mt, f.Rows)
	}

	// Cursor-only change produces MsgFrameDiff with 0 rows.
	g3 := NewGrid(10, 6)
	g3.CursorHidden = false
	g3.CursorX, g3.CursorY = 5, 4
	mt, f = DiffGrid(g1, g3)
	if mt != protocol.MsgFrameDiff || len(f.Rows) != 0 || f.CursorX != 5 || f.CursorY != 4 {
		t.Fatalf("cursor-only diff = (type=%v, rows=%d, cur=%d,%d)", mt, len(f.Rows), f.CursorX, f.CursorY)
	}

	// Resize forces MsgFrameSnapshot.
	g4 := NewGrid(12, 6)
	mt, f = DiffGrid(g1, g4)
	if mt != protocol.MsgFrameSnapshot || f.Width != 12 || len(f.Rows) != 6 {
		t.Fatalf("resize diff = (type=%v, w=%d, rows=%d)", mt, f.Width, len(f.Rows))
	}
}

func TestCloneWithPickerOverlayLeavesBaseUntouched(t *testing.T) {
	base := NewGrid(50, 12)
	base.CursorHidden = false
	base.Rows[5][10] = protocol.Cell{Content: "Z", Width: 1}

	ov := &PickerOverlay{
		Title: "Sessions",
		Items: []PickerItem{
			{Label: "alpha", Meta: "1w 1c", Active: true},
			{Label: "beta", Meta: "2w 0c"},
		},
		Selected: 1,
	}
	prompt := RenderPromptRow(50, " rename-session: alpha", false)
	cloned := base.CloneWithOverlay(prompt, ov)

	if !cloned.CursorHidden {
		t.Fatal("expected cursor hidden while picker overlay is open")
	}
	if base.Rows[5][10].Content != "Z" {
		t.Fatalf("base grid was mutated by overlay: got %q", base.Rows[5][10].Content)
	}
	if base.Rows[11][1].Content != " " {
		t.Fatalf("base status row was mutated by prompt: got %q", base.Rows[11][1].Content)
	}

	var all string
	for _, row := range cloned.Rows {
		for _, c := range row {
			all += c.Content
		}
		all += "\n"
	}
	for _, want := range []string{"Sessions", "alpha", "beta", "rename-session: alpha", "┌", "┘"} {
		if !containsStr(all, want) {
			t.Fatalf("expected %q in rendered overlay, got:\n%s", want, all)
		}
	}

	// Ensure tiny screen does not panic.
	tiny := NewGrid(8, 3)
	_ = tiny.CloneWithOverlay(nil, ov)
}

func containsStr(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexStr(haystack, needle) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
