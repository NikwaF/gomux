package ui

import (
	"unicode"
)

// LowerRunes converts s into original and lowercased rune slices once so repeated
// fuzzy matching avoids re-decoding UTF-8 or allocating lowercased strings per keystroke.
func LowerRunes(s string) (orig, lower []rune) {
	orig = []rune(s)
	lower = make([]rune, len(orig))
	for i, r := range orig {
		if r < 128 {
			if r >= 'A' && r <= 'Z' {
				lower[i] = r + ('a' - 'A')
			} else {
				lower[i] = r
			}
		} else {
			lower[i] = unicode.ToLower(r)
		}
	}
	return orig, lower
}

func isWordBoundary(prev rune) bool {
	switch prev {
	case '/', '_', '-', ' ', ':', '[', ']', '.', '\\':
		return true
	default:
		return false
	}
}

// FuzzyMatch matches query (already lowercased) against orig/lower label runes.
// Returns (score, matchedRunePositions, matched).
// If dstPos has spare capacity, matched positions are appended into dstPos[:0] to avoid allocations.
func FuzzyMatch(orig, lower, query []rune, dstPos []int) (int, []int, bool) {
	if len(query) == 0 {
		return 0, dstPos[:0], true
	}
	if len(query) > len(lower) {
		return 0, dstPos[:0], false
	}

	// Pass 1: fast forward subsequence check (zero allocation on non-matches).
	qi := 0
	for i := range lower {
		if lower[i] == query[qi] {
			qi++
			if qi == len(query) {
				break
			}
		}
	}
	if qi < len(query) {
		return 0, dstPos[:0], false
	}

	// Pass 2: record positions and compute score with prefix, boundary, and run bonuses.
	pos := dstPos[:0]
	if cap(pos) < len(query) {
		pos = make([]int, 0, len(query))
	}

	score := 0
	qi = 0
	prevIdx := -2
	for i := range lower {
		if qi >= len(query) {
			break
		}
		if lower[i] != query[qi] {
			continue
		}
		pos = append(pos, i)
		bonus := 1
		if i == prevIdx+1 {
			bonus += 10 // contiguous match run
		}
		if i == 0 || isWordBoundary(orig[i-1]) {
			bonus += 8 // prefix / word boundary
		}
		if prevIdx >= 0 && i > prevIdx+1 {
			gap := i - prevIdx - 1
			if gap > 5 {
				gap = 5
			}
			bonus -= gap
		}
		score += bonus
		prevIdx = i
		qi++
	}
	return score, pos, true
}
