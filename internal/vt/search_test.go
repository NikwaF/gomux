package vt

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

func newTestBufferWithLines(cols, rows, sbSize int, lines []string) *Buffer {
	buf := NewBuffer(cols, rows)
	buf.SetScrollbackSize(sbSize)
	go io.Copy(io.Discard, buf)
	for i, l := range lines {
		_, _ = buf.Write([]byte(l))
		if i < len(lines)-1 {
			_, _ = buf.Write([]byte("\r\n"))
		}
	}
	return buf
}

func TestSearchSmartCaseAndHorspoolDirections(t *testing.T) {
	lines := []string{
		"alpha beta alpha",
		"ERROR: connection refused",
		"Error: minor warning",
		"abca abcaX aaaa bbbb",
		"wide 你好 world foo_bar",
		"tail end line",
	}
	buf := newTestBufferWithLines(40, 3, 100, lines)
	defer buf.Close()

	// Smart-case: all lowercase matches ERROR and Error.
	patLower := CompileSearchPattern("error")
	if !patLower.CaseFold {
		t.Fatal("expected smart-case CaseFold=true for lowercase query")
	}
	m, ok := buf.Search(patLower, 0, 0, true, 1)
	if !ok || m.VirtY != 1 || m.StartX != 0 || m.EndX != 4 || m.Wrapped {
		t.Fatalf("forward 'error' = (%+v, %v), want row 1 [0..4]", m, ok)
	}
	m2, ok := buf.Search(patLower, m.VirtY, m.StartX, true, 1)
	if !ok || m2.VirtY != 2 || m2.StartX != 0 {
		t.Fatalf("next 'error' = (%+v, %v), want row 2 col 0", m2, ok)
	}
	// Wrapping forward returns to row 1.
	m3, ok := buf.Search(patLower, m2.VirtY, m2.StartX, true, 1)
	if !ok || m3.VirtY != 1 || !m3.Wrapped {
		t.Fatalf("wrapped forward 'error' = (%+v, %v), want row 1 Wrapped=true", m3, ok)
	}

	// Smart-case: uppercase forces case-sensitive match.
	patCase := CompileSearchPattern("Error")
	if patCase.CaseFold {
		t.Fatal("expected smart-case CaseFold=false when query has uppercase")
	}
	mc, ok := buf.Search(patCase, 0, 0, true, 1)
	if !ok || mc.VirtY != 2 || mc.StartX != 0 {
		t.Fatalf("case-sensitive 'Error' = (%+v, %v), want row 2", mc, ok)
	}

	// Overlapping pattern forward & backward (Horspool edge cases).
	patOverlap := CompileSearchPattern("abca")
	mo1, ok := buf.Search(patOverlap, 3, -1, true, 1)
	if !ok || mo1.VirtY != 3 || mo1.StartX != 0 {
		t.Fatalf("forward 'abca' #1 = (%+v, %v)", mo1, ok)
	}
	mo2, ok := buf.Search(patOverlap, 3, mo1.StartX, true, 1)
	if !ok || mo2.VirtY != 3 || mo2.StartX != 5 {
		t.Fatalf("forward 'abca' #2 = (%+v, %v)", mo2, ok)
	}
	// Backward from end of line 3 should hit col 5, then col 0.
	mb1, ok := buf.Search(patOverlap, 3, 20, false, 1)
	if !ok || mb1.VirtY != 3 || mb1.StartX != 5 {
		t.Fatalf("backward 'abca' #1 = (%+v, %v)", mb1, ok)
	}
	mb2, ok := buf.Search(patOverlap, 3, mb1.StartX, false, 1)
	if !ok || mb2.VirtY != 3 || mb2.StartX != 0 {
		t.Fatalf("backward 'abca' #2 = (%+v, %v)", mb2, ok)
	}

	// Repeated identical chars ("aaa" inside "aaaa").
	patRep := CompileSearchPattern("aaa")
	mr1, ok := buf.Search(patRep, 3, 0, true, 1)
	if !ok || mr1.VirtY != 3 || mr1.StartX != 11 {
		t.Fatalf("forward 'aaa' = (%+v, %v), want col 11", mr1, ok)
	}
	mr2, ok := buf.Search(patRep, 3, mr1.StartX, true, 1)
	if !ok || mr2.VirtY != 3 || mr2.StartX != 12 {
		t.Fatalf("forward overlapping 'aaa' = (%+v, %v), want col 12", mr2, ok)
	}

	// ASCII match after wide CJK chars.
	patAfterWide := CompileSearchPattern("world")
	mw, ok := buf.Search(patAfterWide, 0, 0, true, 1)
	if !ok || mw.VirtY != 4 || mw.StartX != 10 || mw.EndX != 14 {
		t.Fatalf("ASCII after CJK 'world' = (%+v, %v), want row 4 [10..14]", mw, ok)
	}

	// Unicode CJK query forward & backward.
	patCJK := CompileSearchPattern("你好")
	mcjk, ok := buf.Search(patCJK, 0, 0, true, 1)
	if !ok || mcjk.VirtY != 4 || mcjk.StartX != 5 || mcjk.EndX != 8 {
		t.Fatalf("CJK '你好' = (%+v, %v), want row 4 [5..8]", mcjk, ok)
	}
	mcjkBack, ok := buf.Search(patCJK, 5, 5, false, 1)
	if !ok || mcjkBack.VirtY != 4 || mcjkBack.StartX != 5 || mcjkBack.EndX != 8 {
		t.Fatalf("backward CJK '你好' = (%+v, %v), want row 4 [5..8]", mcjkBack, ok)
	}

	// Non-existent pattern returns false cleanly.
	if _, ok := buf.Search(CompileSearchPattern("nonexistent_xyz"), 0, 0, true, 1); ok {
		t.Fatal("expected no match for nonexistent pattern")
	}
}

func TestSearchSameLineWrapAndCount(t *testing.T) {
	lines := []string{
		"one foo two foo three foo",
		"other line",
	}
	buf := newTestBufferWithLines(40, 4, 100, lines)
	defer buf.Close()

	pat := CompileSearchPattern("foo")
	// Count=2 starting from col 0 should hit 2nd "foo" at col 12.
	m, ok := buf.Search(pat, 0, 0, true, 2)
	if !ok || m.VirtY != 0 || m.StartX != 12 || m.Wrapped {
		t.Fatalf("count=2 forward 'foo' = (%+v, %v), want col 12", m, ok)
	}
	// Starting at last "foo" (col 22), forward should wrap back to col 4 on the SAME line!
	mw, ok := buf.Search(pat, 0, 22, true, 1)
	if !ok || mw.VirtY != 0 || mw.StartX != 4 || !mw.Wrapped {
		t.Fatalf("same-line forward wrap 'foo' = (%+v, %v), want col 4 Wrapped=true", mw, ok)
	}
	// Starting at first "foo" (col 4), backward should wrap to col 22 on the SAME line!
	mbw, ok := buf.Search(pat, 0, 4, false, 1)
	if !ok || mbw.VirtY != 0 || mbw.StartX != 22 || !mbw.Wrapped {
		t.Fatalf("same-line backward wrap 'foo' = (%+v, %v), want col 22 Wrapped=true", mbw, ok)
	}
}

func TestMarkLineMatchesAndConcurrentSearchRace(t *testing.T) {
	lines := make([]string, 2500)
	for i := range lines {
		lines[i] = fmt.Sprintf("log[%05d] status=ok worker=alpha status=ok", i)
	}
	lines[2100] = "log[02100] CRITICAL_NEEDLE_HERE done"
	buf := newTestBufferWithLines(80, 24, 5000, lines)
	defer buf.Close()

	// Verify MarkLineMatches distinguishes MatchOther and MatchActive.
	pat := CompileSearchPattern("status=ok")
	var marks [80]uint8
	buf.WithReadLock(func(view ReadView) {
		sbLen := view.ScrollbackLen()
		MarkLineMatches(view, sbLen, 0, 80, pat, marks[:], 12)
	})
	if marks[11] != MatchActive || marks[19] != MatchActive {
		t.Fatalf("expected active match on [11..19], got %d..%d", marks[11], marks[19])
	}
	if marks[34] != MatchOther || marks[42] != MatchOther {
		t.Fatalf("expected other match on [34..42], got %d..%d", marks[34], marks[42])
	}

	// Verify concurrent PTY writes while chunked Search runs under -race.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = buf.Write([]byte("streaming output line\r\n"))
			}
		}
	}()

	needle := CompileSearchPattern("CRITICAL_NEEDLE_HERE")
	miss := CompileSearchPattern("DEFINITELY_NOT_PRESENT_12345")
	for range 10 {
		_, _ = buf.Search(needle, 0, 0, true, 1)
		_, _ = buf.Search(miss, 2000, 0, false, 1)
	}
	close(stop)
	wg.Wait()
}

func build50kScrollbackBenchBuffer(b *testing.B) *Buffer {
	b.Helper()
	buf := NewBuffer(200, 50)
	buf.SetScrollbackSize(50000)
	go io.Copy(io.Discard, buf)
	var chunk strings.Builder
	for i := range 50000 {
		fmt.Fprintf(&chunk, "2026-12-22T12:00:00Z INFO worker=%02d req=%06d latency=1.23ms path=/api/v1/sessions/status\r\n", i%16, i)
		if i%500 == 499 {
			_, _ = buf.Write([]byte(chunk.String()))
			chunk.Reset()
		}
	}
	if chunk.Len() > 0 {
		_, _ = buf.Write([]byte(chunk.String()))
	}
	// Plant a target near the bottom (200 lines up) for hit benchmark.
	_, _ = buf.Write([]byte("2026-12-22T12:00:01Z ERROR ConnectionRefused upstream=db-primary\r\n"))
	for range 200 {
		_, _ = buf.Write([]byte("2026-12-22T12:00:02Z INFO heartbeat ok\r\n"))
	}
	return buf
}

func BenchmarkSearch50kScrollbackMiss(b *testing.B) {
	buf := build50kScrollbackBenchBuffer(b)
	defer buf.Close()
	pat := CompileSearchPattern("ConnectionTimeoutFatal")
	sbLen := buf.ScrollbackLen()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, ok := buf.Search(pat, sbLen+49, 0, false, 1); ok {
			b.Fatal("unexpected hit")
		}
	}
}

func BenchmarkSearch50kScrollbackHit200LinesBack(b *testing.B) {
	buf := build50kScrollbackBenchBuffer(b)
	defer buf.Close()
	pat := CompileSearchPattern("ConnectionRefused")
	sbLen := buf.ScrollbackLen()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, ok := buf.Search(pat, sbLen+49, 0, false, 1); !ok {
			b.Fatal("expected hit")
		}
	}
}

func BenchmarkMarkLineMatchesViewport200x50(b *testing.B) {
	buf := NewBuffer(200, 50)
	defer buf.Close()
	go io.Copy(io.Discard, buf)
	for i := range 50 {
		_, _ = buf.Write([]byte(fmt.Sprintf("line %02d status=ok worker=alpha status=ok foo=bar status=ok\r\n", i)))
	}
	pat := CompileSearchPattern("status=ok")
	var marks [200]uint8

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		buf.WithReadLock(func(view ReadView) {
			sbLen := view.ScrollbackLen()
			for y := range 50 {
				MarkLineMatches(view, sbLen, sbLen+y, 200, pat, marks[:], 10)
			}
		})
	}
}
