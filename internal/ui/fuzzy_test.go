package ui

import (
	"reflect"
	"testing"
)

func TestFuzzyMatchScoringAndPositions(t *testing.T) {
	orig1, low1 := LowerRunes("[dev] 0:editor")
	orig2, low2 := LowerRunes("[other] 1:dashboard-env")

	_, q := LowerRunes("de")
	s1, pos1, ok1 := FuzzyMatch(orig1, low1, q, nil)
	s2, _, ok2 := FuzzyMatch(orig2, low2, q, nil)
	if !ok1 || !ok2 {
		t.Fatalf("expected both labels to match 'de', got ok1=%v ok2=%v", ok1, ok2)
	}
	if s1 <= s2 {
		t.Fatalf("expected contiguous prefix '[dev]' (%d) to outscore scattered match (%d)", s1, s2)
	}
	wantPos := []int{1, 2}
	if !reflect.DeepEqual(pos1, wantPos) {
		t.Fatalf("positions = %v, want %v", pos1, wantPos)
	}

	_, qMiss := LowerRunes("zzz")
	if _, _, ok := FuzzyMatch(orig1, low1, qMiss, nil); ok {
		t.Fatal("expected 'zzz' not to match")
	}

	if score, pos, ok := FuzzyMatch(orig1, low1, nil, nil); !ok || score != 0 || len(pos) != 0 {
		t.Fatalf("empty query = (%d, %v, %v)", score, pos, ok)
	}
}

func BenchmarkFuzzyMatch50Items(b *testing.B) {
	labels := make([][2][]rune, 50)
	for i := range labels {
		o, l := LowerRunes("[production] 2:backend-worker-logs")
		labels[i] = [2][]rune{o, l}
	}
	_, q := LowerRunes("pbwl")
	pos := make([]int, 0, 8)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i := range labels {
			_, pos, _ = FuzzyMatch(labels[i][0], labels[i][1], q, pos)
		}
	}
}
