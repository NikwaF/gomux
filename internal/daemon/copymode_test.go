package daemon

import (
	"io"
	"testing"

	"github.com/NikwaF/gomux/internal/vt"
)

func newCopyTestVT(cols, rows int, lines []string) *vt.Buffer {
	buf := vt.NewBuffer(cols, rows)
	buf.SetScrollbackSize(1000)
	go io.Copy(io.Discard, buf)
	for i, l := range lines {
		_, _ = buf.Write([]byte(l))
		if i < len(lines)-1 {
			_, _ = buf.Write([]byte("\r\n"))
		}
	}
	return buf
}

func TestVimWordMotionsSmallAndBigWord(t *testing.T) {
	lines := []string{
		"  foo.bar baz_123",
		"",
		"second-line end",
	}
	buf := newCopyTestVT(40, 5, lines)
	defer buf.Close()

	buf.WithReadLock(func(view vt.ReadView) {
		sb := view.ScrollbackLen()
		tot := sb + view.Height()

		// ^ jumps to 'f' (col 2), $ jumps to '3' (col 16).
		if got := firstNonBlankCol(view, sb, 0, 40); got != 2 {
			t.Fatalf("firstNonBlankCol = %d, want 2", got)
		}
		if got := lastNonBlankCol(view, sb, 0, 40); got != 16 {
			t.Fatalf("lastNonBlankCol = %d, want 16", got)
		}

		// w from col 2 ("foo"): '.' (5) -> "bar" (6) -> "baz_123" (10) -> "second" (row 2 col 0).
		y, x := motionWordForward(view, sb, tot, 40, 0, 2, false, 1)
		if y != 0 || x != 5 {
			t.Fatalf("w #1 = (%d,%d), want (0,5)", y, x)
		}
		y, x = motionWordForward(view, sb, tot, 40, y, x, false, 1)
		if y != 0 || x != 6 {
			t.Fatalf("w #2 = (%d,%d), want (0,6)", y, x)
		}
		y, x = motionWordForward(view, sb, tot, 40, y, x, false, 1)
		if y != 0 || x != 10 {
			t.Fatalf("w #3 = (%d,%d), want (0,10)", y, x)
		}
		y, x = motionWordForward(view, sb, tot, 40, y, x, false, 1)
		if y != 2 || x != 0 {
			t.Fatalf("w #4 (cross blank line) = (%d,%d), want (2,0)", y, x)
		}

		// W (BIGWORD) from col 2 ("foo.bar") jumps straight to "baz_123" (col 10).
		y, x = motionWordForward(view, sb, tot, 40, 0, 2, true, 1)
		if y != 0 || x != 10 {
			t.Fatalf("W from (0,2) = (%d,%d), want (0,10)", y, x)
		}

		// e from col 2 ("foo"): 'o'(4) -> '.'(5) -> 'r'(8) -> '3'(16).
		y, x = motionWordEnd(view, sb, tot, 40, 0, 2, false, 1)
		if y != 0 || x != 4 {
			t.Fatalf("e #1 = (%d,%d), want (0,4)", y, x)
		}
		// 2e from (0,4) -> '.'(5) -> 'r'(8).
		y, x = motionWordEnd(view, sb, tot, 40, 0, 4, false, 2)
		if y != 0 || x != 8 {
			t.Fatalf("2e from (0,4) = (%d,%d), want (0,8)", y, x)
		}
		// E (BIGWORD) from col 2 -> 'r'(8) of "foo.bar".
		y, x = motionWordEnd(view, sb, tot, 40, 0, 2, true, 1)
		if y != 0 || x != 8 {
			t.Fatalf("E from (0,2) = (%d,%d), want (0,8)", y, x)
		}

		// b from (2,0) crosses blank line back to "baz_123" (0,10), then "bar" (0,6), then "." (0,5).
		y, x = motionWordBackward(view, sb, tot, 40, 2, 0, false, 1)
		if y != 0 || x != 10 {
			t.Fatalf("b #1 from (2,0) = (%d,%d), want (0,10)", y, x)
		}
		y, x = motionWordBackward(view, sb, tot, 40, 0, 10, false, 2)
		if y != 0 || x != 5 {
			t.Fatalf("2b from (0,10) = (%d,%d), want (0,5)", y, x)
		}
		// B (BIGWORD) from (0,10) jumps straight to 'f' (0,2).
		y, x = motionWordBackward(view, sb, tot, 40, 0, 10, true, 1)
		if y != 0 || x != 2 {
			t.Fatalf("B from (0,10) = (%d,%d), want (0,2)", y, x)
		}
	})
}

func TestVimFindCharBracketAndWordUnderCursor(t *testing.T) {
	lines := []string{
		"a=b=c=d",
		"fn(a, [1, 2], {",
		"  key: (val)",
		"})",
		"  hello_world = 42",
	}
	buf := newCopyTestVT(40, 6, lines)
	defer buf.Close()

	buf.WithReadLock(func(view vt.ReadView) {
		sb := view.ScrollbackLen()
		tot := sb + view.Height()

		// f= from col 0 -> col 1; 2f= from col 0 -> col 3.
		if x, ok := findCharOnLine(view, sb, 0, 40, 0, '=', true, false, false, 1); !ok || x != 1 {
			t.Fatalf("f= got (%d,%v), want (1,true)", x, ok)
		}
		if x, ok := findCharOnLine(view, sb, 0, 40, 0, '=', true, false, false, 2); !ok || x != 3 {
			t.Fatalf("2f= got (%d,%v), want (3,true)", x, ok)
		}
		// t= from col 0 -> col 0; repeating ';' should skip col 1 and land at col 2 (before '=' at 3)!
		if x, ok := findCharOnLine(view, sb, 0, 40, 0, '=', true, true, false, 1); !ok || x != 0 {
			t.Fatalf("t= got (%d,%v), want (0,true)", x, ok)
		}
		if x, ok := findCharOnLine(view, sb, 0, 40, 0, '=', true, true, true, 1); !ok || x != 2 {
			t.Fatalf("repeat ; after t= got (%d,%v), want (2,true)", x, ok)
		}
		// F= from col 6 -> col 5; T= from col 6 -> col 6; repeat ',' (T=) -> col 4.
		if x, ok := findCharOnLine(view, sb, 0, 40, 6, '=', false, false, false, 1); !ok || x != 5 {
			t.Fatalf("F= got (%d,%v), want (5,true)", x, ok)
		}
		if x, ok := findCharOnLine(view, sb, 0, 40, 6, '=', false, true, true, 1); !ok || x != 4 {
			t.Fatalf("repeat T= got (%d,%v), want (4,true)", x, ok)
		}

		// % on 'f' at (1,0) finds '(' at (1,2) and jumps to matching ')' at (3,1).
		by, bx, ok := findMatchingBracket(view, sb, tot, 40, 1, 0)
		if !ok || by != 3 || bx != 1 {
			t.Fatalf("%% forward from (1,0) = (%d,%d,%v), want (3,1,true)", by, bx, ok)
		}
		// % back from (3,1) returns to (1,2).
		by, bx, ok = findMatchingBracket(view, sb, tot, 40, 3, 1)
		if !ok || by != 1 || bx != 2 {
			t.Fatalf("%% backward from (3,1) = (%d,%d,%v), want (1,2,true)", by, bx, ok)
		}
		// % on '{' at (1,14) jumps to '}' at (3,0).
		by, bx, ok = findMatchingBracket(view, sb, tot, 40, 1, 14)
		if !ok || by != 3 || bx != 0 {
			t.Fatalf("%% '{' from (1,14) = (%d,%d,%v), want (3,0,true)", by, bx, ok)
		}

		// wordUnderCursor on leading space (4,0) scans forward to "hello_world" [2..12].
		w, sx, ex := wordUnderCursor(view, sb, 4, 40, 0)
		if w != "hello_world" || sx != 2 || ex != 12 {
			t.Fatalf("wordUnderCursor(4,0) = (%q,%d,%d), want (hello_world,2,12)", w, sx, ex)
		}
	})
}
