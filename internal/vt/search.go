package vt

import (
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
)

// MatchMark flags written by MarkLineMatches for viewport search highlighting.
const (
	MatchNone uint8 = iota
	MatchOther
	MatchActive
)

// searchChunkLines limits how many virtual lines are scanned per Buffer.mu.RLock
// acquisition so concurrent PTY output (Buffer.Write) is never starved on large scrollbacks.
const searchChunkLines = 1024

// SearchPattern is a pre-compiled, smart-case search pattern optimized for
// zero-allocation scanning over cvt scrollback and live screen cells.
// Always pass *SearchPattern on hot paths to avoid copying its skip tables.
type SearchPattern struct {
	Raw       string
	CaseFold  bool // true when Raw contains no uppercase letters (Vim smartcase)
	asciiOnly bool
	asciiPat  []byte // lowercased when CaseFold is true
	fwdShift  [128]uint16
	bwdShift  [128]uint16
	runes     []rune // lowercased when CaseFold is true
}

// SearchMatch identifies a match in virtual buffer coordinates (0..sbLen+height-1).
type SearchMatch struct {
	VirtY   int
	StartX  int
	EndX    int // inclusive display column
	Wrapped bool
}

// CompileSearchPattern compiles query with Vim-style smartcase (case-insensitive
// unless query contains at least one uppercase letter) and precomputes
// Boyer-Moore-Horspool skip tables for ASCII queries.
func CompileSearchPattern(query string) *SearchPattern {
	if query == "" {
		return nil
	}
	hasUpper := false
	asciiOnly := true
	for _, r := range query {
		if r >= utf8.RuneSelf {
			asciiOnly = false
		}
		if unicode.IsUpper(r) {
			hasUpper = true
		}
	}
	p := &SearchPattern{
		Raw:       query,
		CaseFold:  !hasUpper,
		asciiOnly: asciiOnly && len(query) <= 0xFFFF,
	}
	if p.asciiOnly {
		m := len(query)
		pat := make([]byte, m)
		for i := range m {
			b := query[i]
			if p.CaseFold && b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			pat[i] = b
		}
		p.asciiPat = pat
		mu16 := uint16(m)
		for i := range p.fwdShift {
			p.fwdShift[i] = mu16
			p.bwdShift[i] = mu16
		}
		for i := 0; i < m-1; i++ {
			b := pat[i]
			shift := uint16(m - 1 - i)
			p.fwdShift[b] = shift
			if p.CaseFold && b >= 'a' && b <= 'z' {
				p.fwdShift[b-('a'-'A')] = shift
			}
		}
		for i := m - 1; i >= 1; i-- {
			b := pat[i]
			shift := uint16(i)
			p.bwdShift[b] = shift
			if p.CaseFold && b >= 'a' && b <= 'z' {
				p.bwdShift[b-('a'-'A')] = shift
			}
		}
		return p
	}

	rs := make([]rune, 0, utf8.RuneCountInString(query))
	for _, r := range query {
		if p.CaseFold {
			r = unicode.ToLower(r)
		}
		rs = append(rs, r)
	}
	p.runes = rs
	return p
}

// Empty reports whether the pattern is nil or has no characters.
func (p *SearchPattern) Empty() bool {
	return p == nil || p.Raw == ""
}

// VirtualCellAt returns the cell pointer at display column x and virtual row virtY
// (0..sbLen-1 are scrollback oldest->newest; sbLen..sbLen+H-1 are live screen).
func (v ReadView) VirtualCellAt(sbLen, virtY, x int) *uv.Cell {
	if virtY < 0 || x < 0 {
		return nil
	}
	if virtY < sbLen {
		return v.emu.ScrollbackCellAt(x, virtY)
	}
	return v.emu.CellAt(x, virtY-sbLen)
}

// VirtualLineLen returns the effective trimmed length (1 + last non-blank column)
// of virtual row virtY without allocating.
func (v ReadView) VirtualLineLen(sbLen, virtY, maxW int) int {
	if virtY < 0 {
		return 0
	}
	if virtY < sbLen {
		line := v.ScrollbackLine(virtY)
		n := len(line)
		if maxW > 0 && n > maxW {
			n = maxW
		}
		for n > 0 && cellIsSpace(&line[n-1]) {
			n--
		}
		return n
	}
	sy := virtY - sbLen
	w := v.Width()
	if maxW > 0 && w > maxW {
		w = maxW
	}
	for w > 0 && cellIsSpace(v.CellAt(w-1, sy)) {
		w--
	}
	return w
}

func cellIsSpace(c *uv.Cell) bool {
	if c == nil || c.Content == "" {
		return true
	}
	if len(c.Content) == 1 {
		b := c.Content[0]
		return b == ' ' || b == '\t' || b == 0
	}
	r, _ := utf8.DecodeRuneInString(c.Content)
	return unicode.IsSpace(r)
}

// CellRune returns the primary rune and display width of cell c.
// Continuation cells of wide characters return (0, 0).
// Blank or nil cells return (' ', 1).
func CellRune(c *uv.Cell, prevWidth int) (rune, int) {
	if c == nil {
		return ' ', 1
	}
	if c.Content == "" {
		if c.Width == 0 && prevWidth > 1 {
			return 0, 0
		}
		return ' ', 1
	}
	w := c.Width
	if w < 1 {
		w = 1
	}
	if len(c.Content) == 1 {
		return rune(c.Content[0]), w
	}
	r, _ := utf8.DecodeRuneInString(c.Content)
	return r, w
}

// VirtualCellRune returns (rune, width) at (virtY, x), resolving wide-character continuations.
func (v ReadView) VirtualCellRune(sbLen, virtY, x int) (rune, int) {
	c := v.VirtualCellAt(sbLen, virtY, x)
	if c != nil && c.Content == "" && c.Width == 0 && x > 0 {
		if prev := v.VirtualCellAt(sbLen, virtY, x-1); prev != nil && prev.Width > 1 {
			return 0, 0
		}
	}
	return CellRune(c, 1)
}

func isLineCont(line uv.Line, x int) bool {
	return x > 0 && line[x].Width == 0 && line[x-1].Width > 1
}

func isScreenCont(v ReadView, sy, x int) bool {
	if x <= 0 {
		return false
	}
	c := v.CellAt(x, sy)
	if c == nil || c.Width != 0 {
		return false
	}
	prev := v.CellAt(x-1, sy)
	return prev != nil && prev.Width > 1
}

func asciiByteEq(b, target byte, caseFold bool) bool {
	if b == target {
		return true
	}
	if caseFold && b >= 'A' && b <= 'Z' {
		return b+('a'-'A') == target
	}
	return false
}

// findASCIIInSlice performs zero-allocation Boyer-Moore-Horspool search over a uv.Line.
// When forward is true, finds the leftmost match with start >= minX and start <= maxStart.
// When forward is false, finds the rightmost match with start <= maxStart and start >= minX.
func findASCIIInSlice(line uv.Line, pat *SearchPattern, minX, maxStart int, forward bool) (int, int, bool) {
	p := pat.asciiPat
	m := len(p)
	n := len(line)
	if m == 0 || n < m {
		return 0, 0, false
	}
	if minX < 0 {
		minX = 0
	}
	limit := n - m
	if maxStart < 0 || maxStart > limit {
		maxStart = limit
	}
	if minX > maxStart {
		return 0, 0, false
	}

	fold := pat.CaseFold

	if forward {
		lastIdx := m - 1
		lastPat := p[lastIdx]
		for x := minX; x <= maxStart; {
			pos := x + lastIdx
			s := line[pos].Content
			var b byte
			if len(s) == 1 {
				b = s[0]
				if b >= utf8.RuneSelf {
					x += m
					continue
				}
			} else if len(s) == 0 && !isLineCont(line, pos) {
				b = ' '
			} else {
				x += m
				continue
			}

			if b == lastPat || (fold && b >= 'A' && b <= 'Z' && b+('a'-'A') == lastPat) {
				matched := true
				for k := lastIdx - 1; k >= 0; k-- {
					ks := line[x+k].Content
					var kb byte
					if len(ks) == 1 {
						kb = ks[0]
						if kb >= utf8.RuneSelf {
							matched = false
							break
						}
					} else if len(ks) == 0 && !isLineCont(line, x+k) {
						kb = ' '
					} else {
						matched = false
						break
					}
					if !asciiByteEq(kb, p[k], fold) {
						matched = false
						break
					}
				}
				if matched {
					return x, x + m - 1, true
				}
			}
			x += int(pat.fwdShift[b])
		}
		return 0, 0, false
	}

	firstPat := p[0]
	for x := maxStart; x >= minX; {
		s := line[x].Content
		var b byte
		if len(s) == 1 {
			b = s[0]
			if b >= utf8.RuneSelf {
				x -= m
				continue
			}
		} else if len(s) == 0 && !isLineCont(line, x) {
			b = ' '
		} else {
			x -= m
			continue
		}

		if b == firstPat || (fold && b >= 'A' && b <= 'Z' && b+('a'-'A') == firstPat) {
			matched := true
			for k := 1; k < m; k++ {
				ks := line[x+k].Content
				var kb byte
				if len(ks) == 1 {
					kb = ks[0]
					if kb >= utf8.RuneSelf {
						matched = false
						break
					}
				} else if len(ks) == 0 && !isLineCont(line, x+k) {
					kb = ' '
				} else {
					matched = false
					break
				}
				if !asciiByteEq(kb, p[k], fold) {
					matched = false
					break
				}
			}
			if matched {
				return x, x + m - 1, true
			}
		}
		x -= int(pat.bwdShift[b])
	}
	return 0, 0, false
}

// findASCIIInScreen performs zero-allocation Boyer-Moore-Horspool search over live screen row sy.
func findASCIIInScreen(v ReadView, sy, lineLen int, pat *SearchPattern, minX, maxStart int, forward bool) (int, int, bool) {
	p := pat.asciiPat
	m := len(p)
	if m == 0 || lineLen < m {
		return 0, 0, false
	}
	if minX < 0 {
		minX = 0
	}
	limit := lineLen - m
	if maxStart < 0 || maxStart > limit {
		maxStart = limit
	}
	if minX > maxStart {
		return 0, 0, false
	}

	fold := pat.CaseFold

	cellByte := func(col int) (byte, bool) {
		c := v.CellAt(col, sy)
		if c == nil {
			return ' ', true
		}
		if len(c.Content) == 1 {
			b := c.Content[0]
			if b < utf8.RuneSelf {
				return b, true
			}
			return 0, false
		}
		if len(c.Content) == 0 && !isScreenCont(v, sy, col) {
			return ' ', true
		}
		return 0, false
	}

	if forward {
		lastIdx := m - 1
		lastPat := p[lastIdx]
		for x := minX; x <= maxStart; {
			b, ok := cellByte(x + lastIdx)
			if !ok {
				x += m
				continue
			}
			if asciiByteEq(b, lastPat, fold) {
				matched := true
				for k := lastIdx - 1; k >= 0; k-- {
					kb, kok := cellByte(x + k)
					if !kok || !asciiByteEq(kb, p[k], fold) {
						matched = false
						break
					}
				}
				if matched {
					return x, x + m - 1, true
				}
			}
			x += int(pat.fwdShift[b])
		}
		return 0, 0, false
	}

	firstPat := p[0]
	for x := maxStart; x >= minX; {
		b, ok := cellByte(x)
		if !ok {
			x -= m
			continue
		}
		if asciiByteEq(b, firstPat, fold) {
			matched := true
			for k := 1; k < m; k++ {
				kb, kok := cellByte(x + k)
				if !kok || !asciiByteEq(kb, p[k], fold) {
					matched = false
					break
				}
			}
			if matched {
				return x, x + m - 1, true
			}
		}
		x -= int(pat.bwdShift[b])
	}
	return 0, 0, false
}

// findUnicodeInVirtualLine performs zero-allocation rune matching on any virtual line,
// handling multi-column wide glyphs cleanly.
func findUnicodeInVirtualLine(v ReadView, sbLen, virtY, lineLen int, pat *SearchPattern, minX, maxStart int, forward bool) (int, int, bool) {
	rs := pat.runes
	m := len(rs)
	if m == 0 || lineLen < m {
		return 0, 0, false
	}
	if minX < 0 {
		minX = 0
	}
	if maxStart < 0 || maxStart >= lineLen {
		maxStart = lineLen - 1
	}
	if minX > maxStart {
		return 0, 0, false
	}

	matchAt := func(startX int) (int, bool) {
		cx := startX
		endX := startX
		for k := 0; k < m; k++ {
			if cx >= lineLen {
				return 0, false
			}
			r, w := v.VirtualCellRune(sbLen, virtY, cx)
			if w == 0 {
				return 0, false
			}
			if pat.CaseFold {
				r = unicode.ToLower(r)
			}
			if r != rs[k] {
				return 0, false
			}
			endX = cx + w - 1
			cx += w
		}
		return endX, true
	}

	if forward {
		for x := minX; x <= maxStart; x++ {
			if endX, ok := matchAt(x); ok {
				return x, endX, true
			}
		}
		return 0, 0, false
	}

	for x := maxStart; x >= minX; x-- {
		if endX, ok := matchAt(x); ok {
			return x, endX, true
		}
	}
	return 0, 0, false
}

// FindInVirtualLine searches virtual row virtY for pat in the column start range [minX..maxStart]
// (pass maxStart < 0 to search until end of line). Zero allocations.
func (v ReadView) FindInVirtualLine(sbLen, virtY int, pat *SearchPattern, minX, maxStart int, forward bool) (int, int, bool) {
	if pat.Empty() || virtY < 0 {
		return 0, 0, false
	}
	if virtY < sbLen {
		line := v.ScrollbackLine(virtY)
		if len(line) == 0 {
			return 0, 0, false
		}
		if pat.asciiOnly {
			return findASCIIInSlice(line, pat, minX, maxStart, forward)
		}
		return findUnicodeInVirtualLine(v, sbLen, virtY, len(line), pat, minX, maxStart, forward)
	}
	sy := virtY - sbLen
	if sy >= v.Height() {
		return 0, 0, false
	}
	lineLen := v.VirtualLineLen(sbLen, virtY, v.Width())
	if lineLen == 0 {
		return 0, 0, false
	}
	if pat.asciiOnly {
		return findASCIIInScreen(v, sy, lineLen, pat, minX, maxStart, forward)
	}
	return findUnicodeInVirtualLine(v, sbLen, virtY, lineLen, pat, minX, maxStart, forward)
}

// MarkLineMatches writes MatchOther / MatchActive into marks[:width] for all
// non-overlapping occurrences of pat on virtual row virtY. Zero allocations.
// Pass activeCol >= 0 when virtY is the cursor's row to mark the match under activeCol as MatchActive.
func MarkLineMatches(v ReadView, sbLen, virtY, width int, pat *SearchPattern, marks []uint8, activeCol int) {
	if pat.Empty() || width <= 0 || len(marks) < width {
		return
	}
	clear(marks[:width])

	x := 0
	for x < width {
		sx, ex, ok := v.FindInVirtualLine(sbLen, virtY, pat, x, width-1, true)
		if !ok || sx >= width {
			break
		}
		if ex >= width {
			ex = width - 1
		}
		flag := MatchOther
		if activeCol >= sx && activeCol <= ex {
			flag = MatchActive
		}
		for c := sx; c <= ex; c++ {
			marks[c] = flag
		}
		if ex+1 <= x {
			break
		}
		x = ex + 1
	}
}

// Search scans the buffer (scrollback + live screen) for the count-th match of pat
// starting strictly after (startVirtY, startX) when forward=true, or strictly before
// when forward=false. It wraps around once if needed.
//
// To avoid stalling concurrent PTY output on large scrollbacks, scanning acquires
// Buffer.mu.RLock in cooperative chunks of up to searchChunkLines rows and stops
// immediately upon finding the match.
func (b *Buffer) Search(pat *SearchPattern, startVirtY, startX int, forward bool, count int) (SearchMatch, bool) {
	if pat.Empty() {
		return SearchMatch{}, false
	}
	if count < 1 {
		count = 1
	}

	curY, curX := startVirtY, startX
	anyWrapped := false
	var last SearchMatch

	for range count {
		m, ok := b.searchOnce(pat, curY, curX, forward)
		if !ok {
			return SearchMatch{}, false
		}
		if m.Wrapped {
			anyWrapped = true
		}
		last = m
		curY, curX = m.VirtY, m.StartX
	}
	last.Wrapped = anyWrapped
	return last, true
}

func (b *Buffer) searchOnce(pat *SearchPattern, startVirtY, startX int, forward bool) (SearchMatch, bool) {
	var totalLines int
	var found SearchMatch
	var ok bool

	// Step 1: check remainder of the starting line under a brief read lock.
	b.WithReadLock(func(view ReadView) {
		sbLen := view.ScrollbackLen()
		totalLines = sbLen + view.Height()
		if totalLines <= 0 {
			return
		}
		if startVirtY < 0 {
			startVirtY = 0
		} else if startVirtY >= totalLines {
			startVirtY = totalLines - 1
		}
		if forward {
			if sx, ex, hit := view.FindInVirtualLine(sbLen, startVirtY, pat, startX+1, -1, true); hit {
				found = SearchMatch{VirtY: startVirtY, StartX: sx, EndX: ex}
				ok = true
			}
		} else if startX > 0 {
			if sx, ex, hit := view.FindInVirtualLine(sbLen, startVirtY, pat, 0, startX-1, false); hit {
				found = SearchMatch{VirtY: startVirtY, StartX: sx, EndX: ex}
				ok = true
			}
		}
	})
	if ok || totalLines <= 0 {
		return found, ok
	}

	if forward {
		// Step 2: scan [startVirtY+1 .. totalLines-1] in cooperative RLock chunks.
		if m, hit := b.searchRangeForward(pat, startVirtY+1, totalLines-1, false); hit {
			return m, true
		}
		// Step 3: wrap around [0 .. startVirtY-1].
		if startVirtY > 0 {
			if m, hit := b.searchRangeForward(pat, 0, startVirtY-1, true); hit {
				return m, true
			}
		}
		// Step 4: wrapped prefix of starting line [0 .. startX].
		b.WithReadLock(func(view ReadView) {
			sbLen := view.ScrollbackLen()
			tot := sbLen + view.Height()
			if startVirtY >= 0 && startVirtY < tot {
				if sx, ex, hit := view.FindInVirtualLine(sbLen, startVirtY, pat, 0, startX, true); hit {
					found = SearchMatch{VirtY: startVirtY, StartX: sx, EndX: ex, Wrapped: true}
					ok = true
				}
			}
		})
		return found, ok
	}

	// Backward Step 2: scan [startVirtY-1 .. 0] in cooperative RLock chunks.
	if startVirtY > 0 {
		if m, hit := b.searchRangeBackward(pat, startVirtY-1, 0, false); hit {
			return m, true
		}
	}
	// Backward Step 3: wrap around [totalLines-1 .. startVirtY+1].
	if startVirtY+1 < totalLines {
		if m, hit := b.searchRangeBackward(pat, totalLines-1, startVirtY+1, true); hit {
			return m, true
		}
	}
	// Backward Step 4: wrapped suffix of starting line [startX .. end].
	b.WithReadLock(func(view ReadView) {
		sbLen := view.ScrollbackLen()
		tot := sbLen + view.Height()
		if startVirtY >= 0 && startVirtY < tot {
			if sx, ex, hit := view.FindInVirtualLine(sbLen, startVirtY, pat, startX, -1, false); hit {
				found = SearchMatch{VirtY: startVirtY, StartX: sx, EndX: ex, Wrapped: true}
				ok = true
			}
		}
	})
	return found, ok
}

func (b *Buffer) searchRangeForward(pat *SearchPattern, fromY, toY int, wrapped bool) (SearchMatch, bool) {
	for y := fromY; y <= toY; y += searchChunkLines {
		endY := min(toY, y+searchChunkLines-1)
		var found SearchMatch
		var hit bool
		b.WithReadLock(func(view ReadView) {
			sbLen := view.ScrollbackLen()
			tot := sbLen + view.Height()
			hi := min(endY, tot-1)
			for row := max(0, y); row <= hi; row++ {
				if sx, ex, ok := view.FindInVirtualLine(sbLen, row, pat, 0, -1, true); ok {
					found = SearchMatch{VirtY: row, StartX: sx, EndX: ex, Wrapped: wrapped}
					hit = true
					return
				}
			}
		})
		if hit {
			return found, true
		}
	}
	return SearchMatch{}, false
}

func (b *Buffer) searchRangeBackward(pat *SearchPattern, fromY, toY int, wrapped bool) (SearchMatch, bool) {
	for y := fromY; y >= toY; y -= searchChunkLines {
		lowY := max(toY, y-searchChunkLines+1)
		var found SearchMatch
		var hit bool
		b.WithReadLock(func(view ReadView) {
			sbLen := view.ScrollbackLen()
			tot := sbLen + view.Height()
			hi := min(y, tot-1)
			for row := hi; row >= max(0, lowY); row-- {
				if sx, ex, ok := view.FindInVirtualLine(sbLen, row, pat, 0, -1, false); ok {
					found = SearchMatch{VirtY: row, StartX: sx, EndX: ex, Wrapped: wrapped}
					hit = true
					return
				}
			}
		})
		if hit {
			return found, true
		}
	}
	return SearchMatch{}, false
}
