package daemon

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NikwaF/gomux/internal/input"
	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/pane"
	"github.com/NikwaF/gomux/internal/vt"
)

const (
	maxCopySearchRunes  = 128
	maxBracketScanLines = 1000
)

type copyState struct {
	paneID       int
	scrollOffset int
	cursorX      int
	cursorY      int
	hasSelection bool
	linewise     bool
	anchorX      int
	anchorVirtY  int

	// Last inline character find (f/F/t/T) for ';' and ','.
	lastFindRune rune
	lastFindFwd  bool
	lastFindTill bool

	// Search state (/ ? n N * #).
	searchForward bool
	searchInput   string
	searchPattern *vt.SearchPattern
	prevPattern   *vt.SearchPattern
	prevForward   bool
}

func copyPaneAndSizeLocked(ms *managedSession, cs *copyState, area layout.Rect) (*pane.Pane, int, int) {
	w := ms.sess.ActiveWindow()
	if cs == nil || w == nil {
		return nil, 0, 0
	}
	p := w.Panes[cs.paneID]
	if p == nil {
		return nil, 0, 0
	}
	paneW, paneH := 80, 24
	for _, pr := range w.Tree.Rects(area) {
		if pr.PaneID == cs.paneID {
			paneW, paneH = pr.Rect.W, pr.Rect.H
			break
		}
	}
	if paneW < 1 {
		paneW = 1
	}
	if paneH < 1 {
		paneH = 1
	}
	return p, paneW, paneH
}

func (s *Server) handleCopyActionLocked(ms *managedSession, cc *clientConn, act input.Action, area layout.Rect) {
	cs := cc.copyMode
	p, paneW, paneH := copyPaneAndSizeLocked(ms, cs, area)
	if p == nil {
		return
	}

	sbLen := p.VT().ScrollbackLen()
	if cs.scrollOffset > sbLen {
		cs.scrollOffset = sbLen
	}
	if cs.cursorX >= paneW {
		cs.cursorX = paneW - 1
	}
	if cs.cursorY >= paneH {
		cs.cursorY = paneH - 1
	}

	count := act.Count
	if count < 1 {
		count = 1
	}
	curVirtY := sbLen - cs.scrollOffset + cs.cursorY
	totalLines := sbLen + paneH

	switch act.Type {
	case input.ActionCopyMove:
		switch act.Index {
		case 0: // up (k)
			jumpCopyToVirt(cs, curVirtY-count, cs.cursorX, sbLen, paneW, paneH, false)
		case 1: // down (j)
			jumpCopyToVirt(cs, curVirtY+count, cs.cursorX, sbLen, paneW, paneH, false)
		case 2: // left (h)
			cs.cursorX = max(0, cs.cursorX-count)
		case 3: // right (l)
			cs.cursorX = min(paneW-1, cs.cursorX+count)
		}

	case input.ActionCopyPageUp:
		delta := max(1, paneH/2) * count
		scrollCopyHalfOrFull(cs, -delta, sbLen, paneH)

	case input.ActionCopyPageDown:
		delta := max(1, paneH/2) * count
		scrollCopyHalfOrFull(cs, delta, sbLen, paneH)

	case input.ActionCopyFullPageUp:
		delta := max(1, paneH-1) * count
		scrollCopyHalfOrFull(cs, -delta, sbLen, paneH)

	case input.ActionCopyFullPageDown:
		delta := max(1, paneH-1) * count
		scrollCopyHalfOrFull(cs, delta, sbLen, paneH)

	case input.ActionCopyScrollUp: // Ctrl+Y: scroll viewport up without moving virtual cursor if possible
		prevVirtY := curVirtY
		cs.scrollOffset = min(sbLen, cs.scrollOffset+count)
		topVirt := sbLen - cs.scrollOffset
		newY := prevVirtY - topVirt
		if newY >= paneH {
			newY = paneH - 1
		}
		if newY < 0 {
			newY = 0
		}
		cs.cursorY = newY

	case input.ActionCopyScrollDown: // Ctrl+E: scroll viewport down without moving virtual cursor if possible
		prevVirtY := curVirtY
		cs.scrollOffset = max(0, cs.scrollOffset-count)
		topVirt := sbLen - cs.scrollOffset
		newY := prevVirtY - topVirt
		if newY < 0 {
			newY = 0
		}
		if newY >= paneH {
			newY = paneH - 1
		}
		cs.cursorY = newY

	case input.ActionCopyTop: // g / Home
		cs.scrollOffset = sbLen
		cs.cursorY = 0
		cs.cursorX = 0

	case input.ActionCopyBottom: // G / [count]G / End
		if act.Count > 0 {
			target := min(totalLines-1, max(0, act.Count-1))
			jumpCopyToVirt(cs, target, 0, sbLen, paneW, paneH, true)
			p.VT().WithReadLock(func(view vt.ReadView) {
				sb := view.ScrollbackLen()
				vy := sb - cs.scrollOffset + cs.cursorY
				cs.cursorX = firstNonBlankCol(view, sb, vy, paneW)
			})
		} else {
			cs.scrollOffset = 0
			cs.cursorY = max(0, paneH-1)
		}

	case input.ActionCopyViewportTop: // H / [count]H
		offset := 0
		if act.Count > 0 {
			offset = min(paneH-1, act.Count-1)
		}
		cs.cursorY = offset
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			cs.cursorX = firstNonBlankCol(view, sb, sb-cs.scrollOffset+cs.cursorY, paneW)
		})

	case input.ActionCopyViewportMid: // M
		cs.cursorY = (paneH - 1) / 2
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			cs.cursorX = firstNonBlankCol(view, sb, sb-cs.scrollOffset+cs.cursorY, paneW)
		})

	case input.ActionCopyViewportBottom: // L / [count]L
		offset := 0
		if act.Count > 0 {
			offset = min(paneH-1, act.Count-1)
		}
		cs.cursorY = max(0, paneH-1-offset)
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			cs.cursorX = firstNonBlankCol(view, sb, sb-cs.scrollOffset+cs.cursorY, paneW)
		})

	case input.ActionCopyViewCenter: // zz
		desiredTop := min(sbLen, max(0, curVirtY-paneH/2))
		cs.scrollOffset = sbLen - desiredTop
		cs.cursorY = curVirtY - desiredTop

	case input.ActionCopyViewTop: // zt
		desiredTop := min(sbLen, max(0, curVirtY))
		cs.scrollOffset = sbLen - desiredTop
		cs.cursorY = curVirtY - desiredTop

	case input.ActionCopyViewBottom: // zb
		desiredTop := min(sbLen, max(0, curVirtY-(paneH-1)))
		cs.scrollOffset = sbLen - desiredTop
		cs.cursorY = curVirtY - desiredTop

	case input.ActionCopyLineStart: // 0
		cs.cursorX = 0

	case input.ActionCopyFirstNonBlank: // ^ / _
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			vy := sb - cs.scrollOffset + cs.cursorY
			cs.cursorX = firstNonBlankCol(view, sb, vy, paneW)
		})

	case input.ActionCopyLineEnd: // $ / [count]$
		targetY := curVirtY
		if count > 1 {
			targetY = min(totalLines-1, curVirtY+count-1)
			jumpCopyToVirt(cs, targetY, cs.cursorX, sbLen, paneW, paneH, false)
		}
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			vy := sb - cs.scrollOffset + cs.cursorY
			cs.cursorX = lastNonBlankCol(view, sb, vy, paneW)
		})

	case input.ActionCopyWordForward: // w / W
		bigWord := act.Index == 1
		var newY, newX int
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			tot := sb + view.Height()
			vy := min(tot-1, max(0, sb-cs.scrollOffset+cs.cursorY))
			newY, newX = motionWordForward(view, sb, tot, paneW, vy, cs.cursorX, bigWord, count)
			sbLen = sb
		})
		jumpCopyToVirt(cs, newY, newX, sbLen, paneW, paneH, false)

	case input.ActionCopyWordBackward: // b / B
		bigWord := act.Index == 1
		var newY, newX int
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			tot := sb + view.Height()
			vy := min(tot-1, max(0, sb-cs.scrollOffset+cs.cursorY))
			newY, newX = motionWordBackward(view, sb, tot, paneW, vy, cs.cursorX, bigWord, count)
			sbLen = sb
		})
		jumpCopyToVirt(cs, newY, newX, sbLen, paneW, paneH, false)

	case input.ActionCopyWordEnd: // e / E
		bigWord := act.Index == 1
		var newY, newX int
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			tot := sb + view.Height()
			vy := min(tot-1, max(0, sb-cs.scrollOffset+cs.cursorY))
			newY, newX = motionWordEnd(view, sb, tot, paneW, vy, cs.cursorX, bigWord, count)
			sbLen = sb
		})
		jumpCopyToVirt(cs, newY, newX, sbLen, paneW, paneH, false)

	case input.ActionCopyFindChar: // f / F / t / T
		r, _ := utf8.DecodeRuneInString(act.Text)
		if r == utf8.RuneError && len(act.Text) == 0 {
			return
		}
		fwd := act.Index == 0 || act.Index == 2
		till := act.Index == 2 || act.Index == 3
		cs.lastFindRune = r
		cs.lastFindFwd = fwd
		cs.lastFindTill = till
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			vy := sb - cs.scrollOffset + cs.cursorY
			if nx, ok := findCharOnLine(view, sb, vy, paneW, cs.cursorX, r, fwd, till, false, count); ok {
				cs.cursorX = nx
			}
		})

	case input.ActionCopyRepeatFind: // ; / ,
		if cs.lastFindRune == 0 {
			return
		}
		fwd := cs.lastFindFwd
		if act.Index == 1 {
			fwd = !fwd
		}
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			vy := sb - cs.scrollOffset + cs.cursorY
			if nx, ok := findCharOnLine(view, sb, vy, paneW, cs.cursorX, cs.lastFindRune, fwd, cs.lastFindTill, true, count); ok {
				cs.cursorX = nx
			}
		})

	case input.ActionCopyMatchBracket: // %
		var newY, newX int
		var ok bool
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			tot := sb + view.Height()
			vy := min(tot-1, max(0, sb-cs.scrollOffset+cs.cursorY))
			newY, newX, ok = findMatchingBracket(view, sb, tot, paneW, vy, cs.cursorX)
			sbLen = sb
		})
		if ok {
			jumpCopyToVirt(cs, newY, newX, sbLen, paneW, paneH, true)
		}

	case input.ActionCopyToggleSelect: // v / Space (char-wise) or V (line-wise)
		wantLinewise := act.Index == 1
		if cs.hasSelection {
			if cs.linewise == wantLinewise {
				cs.hasSelection = false
				cs.linewise = false
			} else {
				cs.linewise = wantLinewise
			}
		} else {
			cs.hasSelection = true
			cs.linewise = wantLinewise
			cs.anchorX = cs.cursorX
			cs.anchorVirtY = curVirtY
		}

	case input.ActionCopySwapAnchor: // o
		if cs.hasSelection {
			oldAX, oldAY := cs.anchorX, cs.anchorVirtY
			cs.anchorX = cs.cursorX
			cs.anchorVirtY = curVirtY
			jumpCopyToVirt(cs, oldAY, oldAX, sbLen, paneW, paneH, false)
		}

	case input.ActionCopySearchStart: // / (0) or ? (1)
		cs.prevPattern = cs.searchPattern
		cs.prevForward = cs.searchForward
		cs.searchForward = act.Index == 0
		cs.searchInput = ""
		cs.searchPattern = nil
		cc.notice = ""

	case input.ActionCopySearchNext: // n (0) or N (1)
		if cs.searchPattern.Empty() {
			return
		}
		fwd := cs.searchForward
		if act.Index == 1 {
			fwd = !fwd
		}
		executeCopySearchLocked(ms, cc, p, cs, curVirtY, cs.cursorX, fwd, count, paneW, paneH)

	case input.ActionCopySearchWord: // * (0) or # (1)
		fwd := act.Index == 0
		var word string
		var startX, endX int
		p.VT().WithReadLock(func(view vt.ReadView) {
			sb := view.ScrollbackLen()
			vy := sb - cs.scrollOffset + cs.cursorY
			word, startX, endX = wordUnderCursor(view, sb, vy, paneW, cs.cursorX)
		})
		if word == "" {
			return
		}
		cs.searchForward = fwd
		cs.searchPattern = vt.CompileSearchPattern(word)
		searchFromX := endX
		if !fwd {
			searchFromX = startX
		}
		executeCopySearchLocked(ms, cc, p, cs, curVirtY, searchFromX, fwd, count, paneW, paneH)

	case input.ActionCopyClearSearch: // Ctrl+L
		cs.searchPattern = nil
		cc.notice = ""
	}

	ms.markDirty()
}

func (s *Server) handleCopySearchPromptLocked(ms *managedSession, cc *clientConn, act input.Action, area layout.Rect) {
	cs := cc.copyMode
	if cs == nil {
		cc.handler.Reset()
		ms.markDirty()
		return
	}

	switch act.Type {
	case input.ActionPromptRune:
		if utf8.RuneCountInString(cs.searchInput)+utf8.RuneCountInString(act.Text) <= maxCopySearchRunes {
			cs.searchInput += act.Text
			// Viewport-only live highlight compiles pattern in O(len(query)) without scanning scrollback.
			cs.searchPattern = vt.CompileSearchPattern(cs.searchInput)
		}
		ms.markDirty()

	case input.ActionPromptBackspace:
		if cs.searchInput != "" {
			_, size := utf8.DecodeLastRuneInString(cs.searchInput)
			cs.searchInput = cs.searchInput[:len(cs.searchInput)-size]
			cs.searchPattern = vt.CompileSearchPattern(cs.searchInput)
		}
		ms.markDirty()

	case input.ActionPromptClear:
		cs.searchInput = ""
		cs.searchPattern = nil
		ms.markDirty()

	case input.ActionPromptCancel:
		cs.searchInput = ""
		cs.searchPattern = cs.prevPattern
		cs.searchForward = cs.prevForward
		ms.markDirty()

	case input.ActionPromptCommit:
		query := cs.searchInput
		cs.searchInput = ""
		if query == "" {
			if cs.prevPattern.Empty() {
				cs.searchPattern = nil
				ms.markDirty()
				return
			}
			// Pressing /<Enter> or ?<Enter> repeats the previous search pattern.
			cs.searchPattern = cs.prevPattern
		} else {
			cs.searchPattern = vt.CompileSearchPattern(query)
		}
		p, paneW, paneH := copyPaneAndSizeLocked(ms, cs, area)
		if p == nil {
			ms.markDirty()
			return
		}
		sbLen := p.VT().ScrollbackLen()
		if cs.scrollOffset > sbLen {
			cs.scrollOffset = sbLen
		}
		curVirtY := sbLen - cs.scrollOffset + cs.cursorY
		executeCopySearchLocked(ms, cc, p, cs, curVirtY, cs.cursorX, cs.searchForward, 1, paneW, paneH)
		ms.markDirty()
	}
}

func executeCopySearchLocked(ms *managedSession, cc *clientConn, p *pane.Pane, cs *copyState, fromVirtY, fromX int, forward bool, count, paneW, paneH int) {
	m, ok := p.VT().Search(cs.searchPattern, fromVirtY, fromX, forward, count)
	if !ok {
		cc.setNoticeLocked(fmt.Sprintf("pattern not found: %s", cs.searchPattern.Raw), ms)
		return
	}
	sbLen := p.VT().ScrollbackLen()
	jumpCopyToVirt(cs, m.VirtY, m.StartX, sbLen, paneW, paneH, true)
	if m.Wrapped {
		if forward {
			cc.setNoticeLocked("search wrapped to top", ms)
		} else {
			cc.setNoticeLocked("search wrapped to bottom", ms)
		}
	} else {
		cc.notice = ""
	}
}

func scrollCopyHalfOrFull(cs *copyState, delta, sbLen, paneH int) {
	if delta < 0 {
		up := -delta
		room := sbLen - cs.scrollOffset
		if up <= room {
			cs.scrollOffset += up
		} else {
			cs.scrollOffset = sbLen
			cs.cursorY = max(0, cs.cursorY-(up-room))
		}
		return
	}
	if delta <= cs.scrollOffset {
		cs.scrollOffset -= delta
	} else {
		rem := delta - cs.scrollOffset
		cs.scrollOffset = 0
		cs.cursorY = min(max(0, paneH-1), cs.cursorY+rem)
	}
}

func jumpCopyToVirt(cs *copyState, virtY, targetX, sbLen, paneW, paneH int, center bool) {
	totalLines := sbLen + paneH
	if totalLines < 1 {
		return
	}
	virtY = min(totalLines-1, max(0, virtY))
	targetX = min(paneW-1, max(0, targetX))

	topVirt := sbLen - cs.scrollOffset
	if virtY >= topVirt && virtY < topVirt+paneH {
		cs.cursorY = virtY - topVirt
		cs.cursorX = targetX
		return
	}

	var newTop int
	if center {
		newTop = min(sbLen, max(0, virtY-paneH/2))
	} else if virtY < topVirt {
		newTop = max(0, virtY)
	} else {
		newTop = min(sbLen, max(0, virtY-paneH+1))
	}
	cs.scrollOffset = sbLen - newTop
	cs.cursorY = min(paneH-1, max(0, virtY-newTop))
	cs.cursorX = targetX
}

func vimCharClass(r rune, bigWord bool) int {
	if r == 0 || unicode.IsSpace(r) {
		return 0
	}
	if bigWord {
		return 1
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return 1
	}
	return 2
}

func alignCellLeft(view vt.ReadView, sbLen, virtY, x int) int {
	if x > 0 {
		if _, w := view.VirtualCellRune(sbLen, virtY, x); w == 0 {
			return x - 1
		}
	}
	return x
}

func firstNonBlankCol(view vt.ReadView, sbLen, virtY, paneW int) int {
	ll := view.VirtualLineLen(sbLen, virtY, paneW)
	for x := 0; x < ll; {
		r, w := view.VirtualCellRune(sbLen, virtY, x)
		if w == 0 {
			x++
			continue
		}
		if vimCharClass(r, true) != 0 {
			return x
		}
		x += w
	}
	return 0
}

func lastNonBlankCol(view vt.ReadView, sbLen, virtY, paneW int) int {
	ll := view.VirtualLineLen(sbLen, virtY, paneW)
	if ll <= 0 {
		return 0
	}
	return alignCellLeft(view, sbLen, virtY, ll-1)
}

func motionWordForward(view vt.ReadView, sbLen, totalLines, paneW, startY, startX int, bigWord bool, count int) (int, int) {
	vy, x := startY, alignCellLeft(view, sbLen, startY, startX)
	for range count {
		ll := view.VirtualLineLen(sbLen, vy, paneW)
		if x < ll {
			r, w := view.VirtualCellRune(sbLen, vy, x)
			cls := vimCharClass(r, bigWord)
			if cls != 0 {
				x += max(1, w)
				for x < ll {
					nr, nw := view.VirtualCellRune(sbLen, vy, x)
					if nw == 0 {
						x++
						continue
					}
					if vimCharClass(nr, bigWord) != cls {
						break
					}
					x += nw
				}
			}
			// Skip whitespace on current line.
			for x < ll {
				nr, nw := view.VirtualCellRune(sbLen, vy, x)
				if nw == 0 {
					x++
					continue
				}
				if vimCharClass(nr, bigWord) != 0 {
					break
				}
				x += nw
			}
			if x < ll {
				continue
			}
		}

		// Scan subsequent lines for the start of the next word.
		found := false
		for ny := vy + 1; ny < totalLines; ny++ {
			nll := view.VirtualLineLen(sbLen, ny, paneW)
			for nx := 0; nx < nll; {
				nr, nw := view.VirtualCellRune(sbLen, ny, nx)
				if nw == 0 {
					nx++
					continue
				}
				if vimCharClass(nr, bigWord) != 0 {
					vy, x = ny, nx
					found = true
					break
				}
				nx += nw
			}
			if found {
				break
			}
		}
		if !found {
			// Reached end of buffer: land on last non-blank char of current line.
			x = lastNonBlankCol(view, sbLen, vy, paneW)
			break
		}
	}
	return vy, x
}

func motionWordBackward(view vt.ReadView, sbLen, totalLines, paneW, startY, startX int, bigWord bool, count int) (int, int) {
	vy, x := startY, alignCellLeft(view, sbLen, startY, startX)
	for range count {
		ll := view.VirtualLineLen(sbLen, vy, paneW)
		// Step one cell backward.
		if x > 0 && ll > 0 {
			if x > ll {
				x = ll - 1
			} else {
				x--
			}
			x = alignCellLeft(view, sbLen, vy, x)
		} else {
			if vy == 0 {
				x = 0
				break
			}
			vy--
			ll = view.VirtualLineLen(sbLen, vy, paneW)
			x = ll - 1
		}

		// Skip whitespace backward across lines.
		found := false
		for vy >= 0 {
			for x >= 0 {
				x = alignCellLeft(view, sbLen, vy, x)
				r, _ := view.VirtualCellRune(sbLen, vy, x)
				if vimCharClass(r, bigWord) != 0 {
					found = true
					break
				}
				x--
			}
			if found {
				break
			}
			if vy == 0 {
				vy, x = 0, 0
				break
			}
			vy--
			ll = view.VirtualLineLen(sbLen, vy, paneW)
			x = ll - 1
		}
		if !found {
			break
		}

		// Walk left to the first character of this word.
		r, _ := view.VirtualCellRune(sbLen, vy, x)
		cls := vimCharClass(r, bigWord)
		for x > 0 {
			px := alignCellLeft(view, sbLen, vy, x-1)
			pr, _ := view.VirtualCellRune(sbLen, vy, px)
			if vimCharClass(pr, bigWord) != cls {
				break
			}
			x = px
		}
	}
	return vy, max(0, x)
}

func motionWordEnd(view vt.ReadView, sbLen, totalLines, paneW, startY, startX int, bigWord bool, count int) (int, int) {
	vy, x := startY, alignCellLeft(view, sbLen, startY, startX)
	for range count {
		prevY, prevX := vy, x
		ll := view.VirtualLineLen(sbLen, vy, paneW)

		// Step one cell forward.
		if x < ll {
			_, w := view.VirtualCellRune(sbLen, vy, x)
			x += max(1, w)
		} else {
			vy++
			x = 0
		}

		// Skip whitespace forward across lines.
		found := false
		for vy < totalLines {
			ll = view.VirtualLineLen(sbLen, vy, paneW)
			for x < ll {
				r, w := view.VirtualCellRune(sbLen, vy, x)
				if w == 0 {
					x++
					continue
				}
				if vimCharClass(r, bigWord) != 0 {
					found = true
					break
				}
				x += w
			}
			if found {
				break
			}
			vy++
			x = 0
		}
		if !found {
			vy, x = prevY, prevX
			break
		}

		// Walk right to the last character of this word.
		r, w := view.VirtualCellRune(sbLen, vy, x)
		cls := vimCharClass(r, bigWord)
		for {
			nx := x + max(1, w)
			if nx >= ll {
				break
			}
			nr, nw := view.VirtualCellRune(sbLen, vy, nx)
			if nw == 0 {
				x = nx
				w = 1
				continue
			}
			if vimCharClass(nr, bigWord) != cls {
				break
			}
			x = nx
			w = nw
		}
	}
	return vy, x
}

func findCharOnLine(view vt.ReadView, sbLen, virtY, paneW, curX int, target rune, forward, till, repeat bool, count int) (int, bool) {
	ll := view.VirtualLineLen(sbLen, virtY, paneW)
	if ll <= 0 {
		return curX, false
	}
	x := alignCellLeft(view, sbLen, virtY, curX)

	if forward {
		start := x + 1
		if x < ll {
			if _, w := view.VirtualCellRune(sbLen, virtY, x); w > 1 {
				start = x + w
			}
		}
		// Classic Vim: when repeating 't' via ';' and cursor sits immediately before target, skip it.
		if repeat && till && start < ll {
			if r, w := view.VirtualCellRune(sbLen, virtY, start); w > 0 && r == target {
				start += w
			}
		}
		hits := 0
		for cx := start; cx < ll; {
			r, w := view.VirtualCellRune(sbLen, virtY, cx)
			if w == 0 {
				cx++
				continue
			}
			if r == target {
				hits++
				if hits == count {
					if till {
						return alignCellLeft(view, sbLen, virtY, max(0, cx-1)), true
					}
					return cx, true
				}
			}
			cx += w
		}
		return curX, false
	}

	// Backward (F / T)
	start := min(x-1, ll-1)
	if repeat && till && start >= 0 {
		s := alignCellLeft(view, sbLen, virtY, start)
		if r, _ := view.VirtualCellRune(sbLen, virtY, s); r == target {
			start = s - 1
		}
	}
	hits := 0
	for cx := start; cx >= 0; cx-- {
		cx = alignCellLeft(view, sbLen, virtY, cx)
		r, w := view.VirtualCellRune(sbLen, virtY, cx)
		if r == target {
			hits++
			if hits == count {
				if till {
					return min(ll-1, cx+max(1, w)), true
				}
				return cx, true
			}
		}
	}
	return curX, false
}

func bracketMatchInfo(r rune) (pair rune, forward bool, ok bool) {
	switch r {
	case '(':
		return ')', true, true
	case ')':
		return '(', false, true
	case '[':
		return ']', true, true
	case ']':
		return '[', false, true
	case '{':
		return '}', true, true
	case '}':
		return '{', false, true
	case '<':
		return '>', true, true
	case '>':
		return '<', false, true
	default:
		return 0, false, false
	}
}

func findMatchingBracket(view vt.ReadView, sbLen, totalLines, paneW, startY, startX int) (int, int, bool) {
	ll := view.VirtualLineLen(sbLen, startY, paneW)
	if ll <= 0 {
		return 0, 0, false
	}
	sx := min(alignCellLeft(view, sbLen, startY, startX), ll-1)

	// Vim %: if cursor is not on a bracket, find the next bracket on the current line.
	var openR, closeR rune
	var forward, ok bool
	for x := sx; x < ll; {
		r, w := view.VirtualCellRune(sbLen, startY, x)
		if w == 0 {
			x++
			continue
		}
		if pair, fwd, isBr := bracketMatchInfo(r); isBr {
			openR, closeR, forward, ok = r, pair, fwd, true
			sx = x
			break
		}
		x += w
	}
	if !ok {
		return 0, 0, false
	}

	depth := 1
	if forward {
		maxY := min(totalLines-1, startY+maxBracketScanLines)
		for vy := startY; vy <= maxY; vy++ {
			rowLen := view.VirtualLineLen(sbLen, vy, paneW)
			x := 0
			if vy == startY {
				x = sx + 1
			}
			for x < rowLen {
				r, w := view.VirtualCellRune(sbLen, vy, x)
				if w == 0 {
					x++
					continue
				}
				if r == openR {
					depth++
				} else if r == closeR {
					depth--
					if depth == 0 {
						return vy, x, true
					}
				}
				x += w
			}
		}
		return 0, 0, false
	}

	minY := max(0, startY-maxBracketScanLines)
	for vy := startY; vy >= minY; vy-- {
		rowLen := view.VirtualLineLen(sbLen, vy, paneW)
		x := rowLen - 1
		if vy == startY {
			x = sx - 1
		}
		for x >= 0 {
			x = alignCellLeft(view, sbLen, vy, x)
			r, _ := view.VirtualCellRune(sbLen, vy, x)
			if r == openR {
				depth++
			} else if r == closeR {
				depth--
				if depth == 0 {
					return vy, x, true
				}
			}
			x--
		}
	}
	return 0, 0, false
}

func wordUnderCursor(view vt.ReadView, sbLen, virtY, paneW, curX int) (word string, startX, endX int) {
	ll := view.VirtualLineLen(sbLen, virtY, paneW)
	if ll <= 0 {
		return "", 0, 0
	}
	x := min(alignCellLeft(view, sbLen, virtY, curX), ll-1)

	// Vim * / #: if cursor is not on a word char, scan forward on current line for one.
	r, _ := view.VirtualCellRune(sbLen, virtY, x)
	if vimCharClass(r, false) != 1 {
		found := false
		for cx := x; cx < ll; {
			cr, cw := view.VirtualCellRune(sbLen, virtY, cx)
			if cw == 0 {
				cx++
				continue
			}
			if vimCharClass(cr, false) == 1 {
				x = cx
				found = true
				break
			}
			cx += cw
		}
		if !found {
			return "", 0, 0
		}
	}

	// Expand left.
	sx := x
	for sx > 0 {
		px := alignCellLeft(view, sbLen, virtY, sx-1)
		pr, _ := view.VirtualCellRune(sbLen, virtY, px)
		if vimCharClass(pr, false) != 1 {
			break
		}
		sx = px
	}

	// Expand right and collect runes.
	var sb strings.Builder
	ex := sx
	for cx := sx; cx < ll; {
		cr, cw := view.VirtualCellRune(sbLen, virtY, cx)
		if cw == 0 {
			cx++
			continue
		}
		if vimCharClass(cr, false) != 1 {
			break
		}
		sb.WriteRune(cr)
		ex = cx + cw - 1
		cx += cw
	}
	return sb.String(), sx, ex
}

func extractCopyTextLocked(ms *managedSession, cc *clientConn, area layout.Rect, forceLinewise bool) string {
	cs := cc.copyMode
	p, paneW, _ := copyPaneAndSizeLocked(ms, cs, area)
	if p == nil {
		return ""
	}

	var out strings.Builder
	p.VT().WithReadLock(func(view vt.ReadView) {
		sbLen := view.ScrollbackLen()
		curVirtY := sbLen - cs.scrollOffset + cs.cursorY
		ax, ay := cs.anchorX, cs.anchorVirtY
		bx, by := cs.cursorX, curVirtY
		linewise := cs.linewise || forceLinewise
		if !cs.hasSelection {
			ax, bx = 0, paneW-1
			ay, by = curVirtY, curVirtY
			linewise = true
		}
		if ay > by || (ay == by && ax > bx) {
			ax, bx = bx, ax
			ay, by = by, ay
		}

		for vy := ay; vy <= by; vy++ {
			startX := 0
			endX := paneW - 1
			if !linewise {
				if vy == ay {
					startX = ax
				}
				if vy == by {
					endX = bx
				}
			}
			var line strings.Builder
			for x := startX; x <= endX; x++ {
				c := view.VirtualCellAt(sbLen, vy, x)
				if c == nil || c.Content == "" {
					if c != nil && c.Width == 0 {
						continue
					}
					line.WriteByte(' ')
					continue
				}
				line.WriteString(c.Content)
			}
			out.WriteString(strings.TrimRight(line.String(), " "))
			if vy < by {
				out.WriteByte('\n')
			}
		}
	})
	return out.String()
}
