package ui

import (
	"fmt"
	stdcolor "image/color"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
	tcellcolor "github.com/gdamore/tcell/v3/color"
	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/protocol"
	"github.com/NikwaF/gomux/internal/vt"
)

// Cell attribute bitmask for protocol.Cell.Attrs.
const (
	CellAttrBold uint8 = 1 << iota
	CellAttrDim
	CellAttrItalic
	CellAttrBlink
	CellAttrReverse
	CellAttrStrikethrough
)

// Grid is an in-memory composed terminal screen backed by a single contiguous slice
// to minimize GC pressure and maximize cache locality during diffing.
type Grid struct {
	Width        int
	Height       int
	backing      []protocol.Cell
	Rows         [][]protocol.Cell
	CursorX      int
	CursorY      int
	CursorHidden bool
	CursorStyle  uint8
	CursorBlink  bool
}

var blankCell = protocol.Cell{Content: " ", Width: 1}

// EnsureSize resizes g in place using a single contiguous backing slice, reusing memory when possible.
func (g *Grid) EnsureSize(width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	if g.Width == width && g.Height == height && len(g.Rows) == height && len(g.backing) == width*height {
		return
	}
	total := width * height
	if cap(g.backing) >= total {
		g.backing = g.backing[:total]
	} else {
		g.backing = make([]protocol.Cell, total)
	}
	if cap(g.Rows) >= height {
		g.Rows = g.Rows[:height]
	} else {
		g.Rows = make([][]protocol.Cell, height)
	}
	for y := range height {
		start := y * width
		g.Rows[y] = g.backing[start : start+width]
	}
	g.Width = width
	g.Height = height
}

// Clear fills every cell in g with blankCell.
func (g *Grid) Clear() {
	for i := range g.backing {
		g.backing[i] = blankCell
	}
}

// SyncFrom copies only changed rows and cursor metadata from src into g (in place).
func (g *Grid) SyncFrom(src *Grid) {
	g.EnsureSize(src.Width, src.Height)
	for y := range src.Height {
		if !rowsEqual(g.Rows[y], src.Rows[y]) {
			copy(g.Rows[y], src.Rows[y])
		}
	}
	g.CursorX = src.CursorX
	g.CursorY = src.CursorY
	g.CursorHidden = src.CursorHidden
	g.CursorStyle = src.CursorStyle
	g.CursorBlink = src.CursorBlink
}

// PickerItem represents a single selectable row inside a floating switcher popup.
type PickerItem struct {
	Label    string
	Meta     string
	Active   bool
	MatchPos []int // rune indices within Label to highlight for fuzzy search
}

// PickerOverlay describes a centered floating switcher dialog drawn over the grid.
type PickerOverlay struct {
	Title       string
	Items       []PickerItem
	Selected    int
	SearchMode  bool
	SearchQuery string
	Hint        string
}

// CopyOverlay describes a per-client vim-style scrollback/copy-mode view over one pane.
type CopyOverlay struct {
	PaneID        int
	Rect          layout.Rect
	Buffer        *vt.Buffer
	ScrollOffset  int
	ScrollbackLen int
	CursorX       int // relative to Rect.X
	CursorY       int // relative to Rect.Y
	HasSelection  bool
	Linewise      bool
	AnchorVirtY   int
	AnchorX       int
	CursorVirtY   int
	SearchPattern *vt.SearchPattern
}

// CloneWithOverlay returns a shallow copy of g with only the bottom status row,
// copy-mode pane view, and/or floating picker overlay replaced, keeping baseGrid untouched for other clients.
func (g *Grid) CloneWithOverlay(statusRow []protocol.Cell, picker *PickerOverlay) *Grid {
	return g.CloneWithClientOverlays(statusRow, picker, nil)
}

// CloneWithClientOverlays applies optional per-client copy-mode, status row, and picker overlays.
func (g *Grid) CloneWithClientOverlays(statusRow []protocol.Cell, picker *PickerOverlay, copyOv *CopyOverlay) *Grid {
	rows := make([][]protocol.Cell, g.Height)
	copy(rows, g.Rows)

	out := &Grid{
		Width:        g.Width,
		Height:       g.Height,
		Rows:         rows,
		CursorX:      g.CursorX,
		CursorY:      g.CursorY,
		CursorHidden: g.CursorHidden,
		CursorStyle:  g.CursorStyle,
		CursorBlink:  g.CursorBlink,
	}

	if copyOv != nil && copyOv.Buffer != nil {
		applyCopyOverlay(out, copyOv)
	}
	if len(statusRow) == g.Width && g.Height > 0 {
		out.Rows[g.Height-1] = statusRow
	}
	if picker != nil {
		out.CursorHidden = true
		applyPickerOverlay(out, picker)
	}
	return out
}

func applyCopyOverlay(g *Grid, ov *CopyOverlay) {
	if ov.Rect.W <= 0 || ov.Rect.H <= 0 {
		return
	}
	for ry := range ov.Rect.H {
		y := ov.Rect.Y + ry
		if y >= 0 && y < g.Height {
			dup := make([]protocol.Cell, len(g.Rows[y]))
			copy(dup, g.Rows[y])
			g.Rows[y] = dup
		}
	}

	selFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}
	selBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 3} // amber selection highlight
	matchFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}
	matchBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 6} // cyan search match highlight
	matchActBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 11} // bright yellow active match

	hasSearch := !ov.SearchPattern.Empty()
	var matchStack [512]uint8
	var marks []uint8
	if hasSearch {
		if ov.Rect.W <= len(matchStack) {
			marks = matchStack[:ov.Rect.W]
		} else {
			marks = make([]uint8, ov.Rect.W)
		}
	}

	ov.Buffer.WithReadLock(func(view vt.ReadView) {
		sbLen := view.ScrollbackLen()
		offset := min(max(0, ov.ScrollOffset), sbLen)
		for y := range ov.Rect.H {
			sy := ov.Rect.Y + y
			if sy < 0 || sy >= g.Height {
				continue
			}
			virtY := sbLen - offset + y
			if hasSearch {
				activeCol := -1
				if virtY == ov.CursorVirtY {
					activeCol = ov.CursorX
				}
				vt.MarkLineMatches(view, sbLen, virtY, ov.Rect.W, ov.SearchPattern, marks, activeCol)
			}
			for x := range ov.Rect.W {
				sx := ov.Rect.X + x
				if sx < 0 || sx >= g.Width {
					continue
				}
				c := view.LineCellAt(x, y, offset)
				var pc protocol.Cell
				if c == nil {
					pc = blankCell
				} else if c.Width == 0 {
					pc = protocol.Cell{Content: "", Width: 0}
				} else {
					pc = uvCellToProtocol(c)
				}
				if ov.HasSelection && inCopySelection(x, virtY, ov.AnchorX, ov.AnchorVirtY, ov.CursorX, ov.CursorVirtY, ov.Linewise) {
					pc.Fg = selFg
					pc.Bg = selBg
				} else if hasSearch && marks[x] != vt.MatchNone {
					pc.Fg = matchFg
					if marks[x] == vt.MatchActive {
						pc.Bg = matchActBg
						pc.Attrs |= CellAttrBold
					} else {
						pc.Bg = matchBg
					}
				}
				g.set(sx, sy, pc)
			}
		}

		// Draw tmux-style amber [offset/total] indicator at top-right of pane.
		badge := fmt.Sprintf("[%d/%d]", offset, sbLen)
		startX := ov.Rect.X + ov.Rect.W - len(badge)
		if startX >= ov.Rect.X && ov.Rect.Y >= 0 && ov.Rect.Y < g.Height {
			for i, rn := range badge {
				g.set(startX+i, ov.Rect.Y, protocol.Cell{
					Content: string(rn),
					Width:   1,
					Fg:      selFg,
					Bg:      selBg,
					Attrs:   CellAttrBold,
				})
			}
		}
	})

	cx := ov.Rect.X + clampInt(ov.CursorX, 0, ov.Rect.W-1)
	cy := ov.Rect.Y + clampInt(ov.CursorY, 0, ov.Rect.H-1)
	g.CursorX = cx
	g.CursorY = cy
	g.CursorHidden = false
}

func inCopySelection(x, y, ax, ay, bx, by int, linewise bool) bool {
	if ay > by || (ay == by && ax > bx) {
		ax, bx = bx, ax
		ay, by = by, ay
	}
	if y < ay || y > by {
		return false
	}
	if linewise {
		return true
	}
	if ay == by {
		return x >= ax && x <= bx
	}
	if y == ay {
		return x >= ax
	}
	if y == by {
		return x <= bx
	}
	return true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// RenderPromptRow builds a full-width inline prompt row for the status bar
// (used for ModeRenameSession, ModeRenameWindow, and ModeConfirmKill).
func RenderPromptRow(width int, prompt string, warn bool) []protocol.Cell {
	if width <= 0 {
		return nil
	}
	bgIdx := uint8(3) // yellow
	if !warn {
		bgIdx = 6 // cyan for rename input
	}
	fg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}
	bg := protocol.CellColor{Kind: protocol.ColorPalette, Index: bgIdx}

	row := make([]protocol.Cell, width)
	base := protocol.Cell{Content: " ", Width: 1, Fg: fg, Bg: bg, Attrs: CellAttrBold}
	for x := range width {
		row[x] = base
	}
	col := 0
	for _, rn := range prompt {
		if col >= width {
			break
		}
		row[col] = protocol.Cell{
			Content: string(rn),
			Width:   1,
			Fg:      fg,
			Bg:      bg,
			Attrs:   CellAttrBold,
		}
		col++
	}
	return row
}

func applyPickerOverlay(g *Grid, p *PickerOverlay) {
	paneH := max(0, g.Height-1)
	if g.Width < 12 || paneH < 5 {
		return
	}

	hint := p.Hint
	if hint == "" {
		hint = "↑↓/jk /:search 0-9 Esc/q"
	}

	// Determine box width from content, clamped cleanly inside viewport.
	maxContentW := max(len([]rune(p.Title))+4, len([]rune(hint))+2)
	if p.SearchMode || p.SearchQuery != "" {
		if qw := len([]rune(p.SearchQuery)) + 6; qw > maxContentW {
			maxContentW = qw
		}
	}
	for i, it := range p.Items {
		lineW := 4 + len([]rune(it.Label)) // "0: " prefix + "*"
		if it.Meta != "" {
			lineW += 2 + len([]rune(it.Meta))
		}
		if i >= 10 {
			lineW++
		}
		if lineW > maxContentW {
			maxContentW = lineW
		}
	}
	innerW := max(28, min(maxContentW+2, g.Width-4))
	boxW := innerW + 2

	itemRows := max(1, len(p.Items)) // reserve 1 row for "(no matches)" when empty
	maxVisible := max(1, min(itemRows, paneH-4))
	boxH := maxVisible + 3 // top border + items + search/hint row + bottom border

	startX := (g.Width - boxW) / 2
	startY := (paneH - boxH) / 2
	if startX < 0 {
		startX = 0
	}
	if startY < 0 {
		startY = 0
	}

	selected := 0
	scrollStart := 0
	if len(p.Items) > 0 {
		selected = max(0, min(p.Selected, len(p.Items)-1))
		if selected >= maxVisible {
			scrollStart = selected - maxVisible + 1
		}
	}

	// Deep-copy only rows touched by the overlay so baseGrid remains immutable.
	for ry := range boxH {
		y := startY + ry
		if y >= 0 && y < g.Height {
			dup := make([]protocol.Cell, len(g.Rows[y]))
			copy(dup, g.Rows[y])
			g.Rows[y] = dup
		}
	}

	borderFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 6} // cyan
	boxBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}    // black
	boxFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 7}    // white
	selBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 2}    // green
	selFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}    // black
	matchFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 3}  // yellow highlight
	metaFg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 8}   // gray

	putCell := func(x, y int, ch rune, fg, bg protocol.CellColor, attrs uint8) {
		g.set(x, y, protocol.Cell{Content: protocol.ASCIIString(ch), Width: 1, Fg: fg, Bg: bg, Attrs: attrs})
	}
	putCellUL := func(x, y int, ch rune, fg, bg protocol.CellColor, attrs, ul uint8) {
		g.set(x, y, protocol.Cell{Content: protocol.ASCIIString(ch), Width: 1, Fg: fg, Bg: bg, Attrs: attrs, ULStyle: ul})
	}
	putText := func(x, y, maxW int, s string, fg, bg protocol.CellColor, attrs uint8) {
		col := 0
		for _, rn := range s {
			if col >= maxW {
				break
			}
			putCell(x+col, y, rn, fg, bg, attrs)
			col++
		}
	}

	// Top border with title.
	putCell(startX, startY, '┌', borderFg, boxBg, CellAttrBold)
	for x := 1; x < boxW-1; x++ {
		putCell(startX+x, startY, '─', borderFg, boxBg, CellAttrBold)
	}
	putCell(startX+boxW-1, startY, '┐', borderFg, boxBg, CellAttrBold)
	if p.Title != "" {
		title := " " + p.Title + " "
		putText(startX+2, startY, innerW-2, title, borderFg, boxBg, CellAttrBold)
	}

	if len(p.Items) == 0 {
		y := startY + 1
		putCell(startX, y, '│', borderFg, boxBg, CellAttrBold)
		for x := 1; x < boxW-1; x++ {
			putCell(startX+x, y, ' ', metaFg, boxBg, 0)
		}
		putCell(startX+boxW-1, y, '│', borderFg, boxBg, CellAttrBold)
		putText(startX+2, y, innerW-2, "(no matches)", metaFg, boxBg, 0)
	} else {
		// Item rows.
		for i := range maxVisible {
			idx := scrollStart + i
			y := startY + 1 + i
			it := p.Items[idx]
			isSel := idx == selected
			fg, bg, mFg, hlFg, attrs, hlUL := boxFg, boxBg, metaFg, matchFg, uint8(0), uint8(0)
			if isSel {
				// On green selected row, use high-contrast dark foreground + underline for matched chars.
				fg, bg, mFg, hlFg, attrs, hlUL = selFg, selBg, selFg, selFg, CellAttrBold, 1
			} else if it.Active {
				attrs = CellAttrBold
			}

			putCell(startX, y, '│', borderFg, boxBg, CellAttrBold)
			for x := 1; x < boxW-1; x++ {
				putCell(startX+x, y, ' ', fg, bg, attrs)
			}
			putCell(startX+boxW-1, y, '│', borderFg, boxBg, CellAttrBold)

			prefix := "   "
			if idx < 10 {
				prefix = protocol.ASCIIString('0'+rune(idx)) + ": "
			}
			metaRunes := len([]rune(it.Meta))
			availLabel := innerW - 2
			if metaRunes > 0 && availLabel > metaRunes+2 {
				availLabel -= metaRunes + 1
				putText(startX+boxW-2-metaRunes, y, metaRunes, it.Meta, mFg, bg, attrs)
			}

			// Render prefix, then label with fuzzy-match highlight, then active "*".
			col := 0
			for _, rn := range prefix {
				if col >= availLabel {
					break
				}
				putCell(startX+2+col, y, rn, fg, bg, attrs)
				col++
			}
			mi := 0
			labelIdx := 0
			for _, rn := range it.Label {
				if col >= availLabel {
					break
				}
				cfg, cattrs, cul := fg, attrs, uint8(0)
				if mi < len(it.MatchPos) && it.MatchPos[mi] == labelIdx {
					cfg = hlFg
					cattrs = attrs | CellAttrBold
					cul = hlUL
					mi++
				}
				putCellUL(startX+2+col, y, rn, cfg, bg, cattrs, cul)
				col++
				labelIdx++
			}
			if it.Active && col < availLabel {
				putCell(startX+2+col, y, '*', fg, bg, attrs)
			}
		}
	}

	// Bottom search / hint row.
	hintY := startY + 1 + maxVisible
	putCell(startX, hintY, '│', borderFg, boxBg, CellAttrBold)
	for x := 1; x < boxW-1; x++ {
		putCell(startX+x, hintY, ' ', metaFg, boxBg, 0)
	}
	putCell(startX+boxW-1, hintY, '│', borderFg, boxBg, CellAttrBold)
	if p.SearchMode {
		prompt := "/ " + p.SearchQuery + "█"
		putText(startX+2, hintY, innerW-2, prompt, borderFg, boxBg, CellAttrBold)
	} else {
		putText(startX+2, hintY, innerW-2, hint, metaFg, boxBg, 0)
	}

	// Bottom border.
	botY := hintY + 1
	putCell(startX, botY, '└', borderFg, boxBg, CellAttrBold)
	for x := 1; x < boxW-1; x++ {
		putCell(startX+x, botY, '─', borderFg, boxBg, CellAttrBold)
	}
	putCell(startX+boxW-1, botY, '┘', borderFg, boxBg, CellAttrBold)
}

// NewGrid allocates a blank Grid filled with spaces using a single contiguous backing slice.
func NewGrid(width, height int) *Grid {
	g := &Grid{CursorHidden: true}
	g.EnsureSize(width, height)
	g.Clear()
	return g
}

func (g *Grid) set(x, y int, c protocol.Cell) {
	if y < 0 || y >= g.Height || x < 0 || x >= g.Width {
		return
	}
	g.Rows[y][x] = c
}

// ComposeGrid renders panes, UTF-8 box-drawing borders, and the bottom status bar into a new Grid.
func ComposeGrid(frame FrameState, width, height int) *Grid {
	g := &Grid{CursorHidden: true}
	ComposeGridInto(g, frame, width, height)
	return g
}

// ComposeGridInto renders frame into dst, reusing dst's contiguous backing slice with zero allocations
// once warmed up to (width, height).
func ComposeGridInto(g *Grid, frame FrameState, width, height int) {
	g.EnsureSize(width, height)
	g.CursorHidden = true
	if width <= 0 || height <= 0 {
		return
	}
	// Clear only when multiple panes or borders leave gaps; single full pane overwrites everything.
	needsClear := len(frame.Panes) != 1 || len(frame.Borders) > 0 ||
		frame.Panes[0].Rect.X != 0 || frame.Panes[0].Rect.Y != 0 ||
		frame.Panes[0].Rect.W < width || frame.Panes[0].Buffer == nil
	if needsClear {
		g.Clear()
	}

	paneH := height - 1
	if frame.Theme.StatusDisabled {
		paneH = height
	}
	if paneH < 0 {
		paneH = 0
	}

	activeCol := frame.Theme.ActiveBorder
	if activeCol.Kind == protocol.ColorDefault {
		activeCol = protocol.CellColor{Kind: protocol.ColorPalette, Index: 6} // cyan
	}
	passiveCol := frame.Theme.PassiveBorder
	if passiveCol.Kind == protocol.ColorDefault {
		passiveCol = protocol.CellColor{Kind: protocol.ColorPalette, Index: 8} // gray
	}

	activeBorder := protocol.Cell{Content: " ", Width: 1, Fg: activeCol}
	passiveBorder := protocol.Cell{Content: " ", Width: 1, Fg: passiveCol}

	// Draw borders (passive then active).
	for _, b := range frame.Borders {
		if b.Active || b.Y >= paneH || b.X >= width || b.X < 0 || b.Y < 0 {
			continue
		}
		cell := passiveBorder
		cell.Content = string(b.Char)
		g.set(b.X, b.Y, cell)
	}
	for _, b := range frame.Borders {
		if !b.Active || b.Y >= paneH || b.X >= width || b.X < 0 || b.Y < 0 {
			continue
		}
		cell := activeBorder
		cell.Content = string(b.Char)
		g.set(b.X, b.Y, cell)
	}

	cursorPlaced := false
	for _, pv := range frame.Panes {
		if pv.Buffer == nil || pv.Rect.W <= 0 || pv.Rect.H <= 0 {
			continue
		}
		pv.Buffer.WithReadLock(func(view vt.ReadView) {
			maxW := min(pv.Rect.W, view.Width())
			maxH := min(pv.Rect.H, view.Height())

			for y := range maxH {
				sy := pv.Rect.Y + y
				if sy >= paneH {
					break
				}
				for x := range maxW {
					sx := pv.Rect.X + x
					if sx >= width {
						break
					}
					c := view.CellAt(x, y)
					if c == nil {
						g.set(sx, sy, blankCell)
						continue
					}
					if c.Width == 0 {
						g.set(sx, sy, protocol.Cell{Content: "", Width: 0})
						continue
					}
					g.set(sx, sy, uvCellToProtocol(c))
				}
			}

			if pv.Focused && !frame.HideCursor {
				cur := view.Cursor()
				if !cur.Hidden && cur.X >= 0 && cur.Y >= 0 && cur.X < pv.Rect.W && cur.Y < pv.Rect.H {
					g.CursorX = pv.Rect.X + cur.X
					g.CursorY = pv.Rect.Y + cur.Y
					g.CursorHidden = false
					g.CursorStyle = uint8(cur.Style)
					g.CursorBlink = cur.Blink
					cursorPlaced = true
				}
			}
		})
	}

	if frame.HideCursor || !cursorPlaced {
		g.CursorHidden = true
	}

	if !frame.Theme.StatusDisabled {
		composeStatusBar(g, height-1, frame)
	}
}

func composeStatusBar(g *Grid, y int, frame FrameState) {
	if y < 0 || y >= g.Height || g.Width <= 0 {
		return
	}
	baseFg := frame.Theme.StatusFg
	if baseFg.Kind == protocol.ColorDefault {
		baseFg = protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}
	}
	baseBg := frame.Theme.StatusBg
	if baseBg.Kind == protocol.ColorDefault {
		baseBg = protocol.CellColor{Kind: protocol.ColorPalette, Index: 2}
	}
	warnBg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 3}

	baseCell := protocol.Cell{Content: " ", Width: 1, Fg: baseFg, Bg: baseBg}
	for x := range g.Width {
		g.Rows[y][x] = baseCell
	}

	putText := func(startX int, text string, bg protocol.CellColor, attrs uint8) int {
		col := startX
		for _, rn := range text {
			if col >= g.Width {
				break
			}
			g.Rows[y][col] = protocol.Cell{
				Content: protocol.ASCIIString(rn),
				Width:   1,
				Fg:      baseFg,
				Bg:      bg,
				Attrs:   attrs,
			}
			col++
		}
		return col
	}

	x := 0
	if frame.SessionName != "" {
		x = putText(x, fmt.Sprintf("[%s] ", frame.SessionName), baseBg, CellAttrBold)
	}
	for _, tab := range frame.Windows {
		suffix := ""
		attrs := uint8(0)
		if tab.Active {
			suffix = "*"
			if tab.Zoomed {
				suffix = "*Z"
			}
			attrs = CellAttrBold
		}
		label := fmt.Sprintf("%d:%s%s  ", tab.Index, tab.Name, suffix)
		x = putText(x, label, baseBg, attrs)
		if x >= g.Width {
			break
		}
	}

	clock := frame.Now.Format("15:04")
	rightText := clock
	if frame.Hostname != "" {
		rightText = frame.Hostname + " " + clock
	}
	prefixText := ""
	if frame.PrefixMode {
		prefixText = " [PREFIX] "
	}

	rightWidth := len([]rune(rightText)) + 1
	prefixWidth := len([]rune(prefixText))
	rightStart := g.Width - rightWidth
	prefixStart := rightStart - prefixWidth - 1

	if frame.StatusMsg != "" && x+1 < prefixStart {
		msg := " " + frame.StatusMsg + " "
		maxMsg := prefixStart - (x + 1)
		if len([]rune(msg)) > maxMsg && maxMsg > 0 {
			rs := []rune(msg)
			msg = string(rs[:maxMsg])
		}
		putText(x+1, msg, warnBg, CellAttrBold)
	}

	if frame.PrefixMode && prefixStart >= 0 {
		putText(prefixStart, prefixText, warnBg, CellAttrBold)
	}
	if rightStart >= 0 {
		putText(rightStart, rightText, baseBg, 0)
	}
}

// DiffGrid compares cur against prev and returns either MsgFrameSnapshot, MsgFrameDiff, or 0 if unchanged.
func DiffGrid(prev, cur *Grid) (protocol.Type, protocol.Frame) {
	if cur == nil {
		return 0, protocol.Frame{}
	}

	f := protocol.Frame{
		Width:        uint16(cur.Width),
		Height:       uint16(cur.Height),
		CursorX:      int16(cur.CursorX),
		CursorY:      int16(cur.CursorY),
		CursorHidden: cur.CursorHidden,
		CursorStyle:  cur.CursorStyle,
		CursorBlink:  cur.CursorBlink,
	}

	fullSnapshot := prev == nil || prev.Width != cur.Width || prev.Height != cur.Height
	if fullSnapshot {
		f.Rows = make([]protocol.RowData, cur.Height)
		for y := range cur.Height {
			f.Rows[y] = protocol.RowData{Y: uint16(y), Cells: cur.Rows[y]}
		}
		return protocol.MsgFrameSnapshot, f
	}

	cursorChanged := prev.CursorX != cur.CursorX ||
		prev.CursorY != cur.CursorY ||
		prev.CursorHidden != cur.CursorHidden ||
		prev.CursorStyle != cur.CursorStyle ||
		prev.CursorBlink != cur.CursorBlink

	var changed []protocol.RowData
	for y := range cur.Height {
		if !rowsEqual(prev.Rows[y], cur.Rows[y]) {
			changed = append(changed, protocol.RowData{Y: uint16(y), Cells: cur.Rows[y]})
		}
	}

	if len(changed) == 0 && !cursorChanged {
		return 0, protocol.Frame{}
	}

	if len(changed) > cur.Height/2 {
		f.Rows = make([]protocol.RowData, cur.Height)
		for y := range cur.Height {
			f.Rows[y] = protocol.RowData{Y: uint16(y), Cells: cur.Rows[y]}
		}
		return protocol.MsgFrameSnapshot, f
	}

	f.Rows = changed
	return protocol.MsgFrameDiff, f
}

func rowsEqual(a, b []protocol.Cell) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			return false
		}
	}
	return true
}

// ApplyFrame paints a server-provided snapshot or row diff onto a tcell/v3 screen.
func ApplyFrame(screen tcell.Screen, msgType protocol.Type, f protocol.Frame) {
	sw, sh := screen.Size()
	fw, fh := int(f.Width), int(f.Height)

	if msgType == protocol.MsgFrameSnapshot {
		// Clear any area outside the effective shared session size (multi-client mode).
		for y := range sh {
			if y >= fh {
				for x := range sw {
					screen.Put(x, y, " ", tcell.StyleDefault)
				}
			} else if sw > fw {
				for x := fw; x < sw; x++ {
					screen.Put(x, y, " ", tcell.StyleDefault)
				}
			}
		}
	}

	for _, row := range f.Rows {
		y := int(row.Y)
		if y < 0 || y >= sh {
			continue
		}
		x := 0
		for x < len(row.Cells) && x < sw {
			c := row.Cells[x]
			if c.Width == 0 {
				x++
				continue
			}
			text := c.Content
			if text == "" {
				text = " "
			}
			style := ProtocolCellStyle(c)
			_, drawn := screen.Put(x, y, text, style)
			step := int(c.Width)
			if drawn > step {
				step = drawn
			}
			if step < 1 {
				step = 1
			}
			x += step
		}
	}

	if f.CursorHidden || f.CursorX < 0 || f.CursorY < 0 || int(f.CursorX) >= sw || int(f.CursorY) >= sh {
		screen.HideCursor()
	} else {
		screen.SetCursorStyle(ConvertCursorStyle(cvt.CursorStyle(f.CursorStyle), f.CursorBlink))
		screen.ShowCursor(int(f.CursorX), int(f.CursorY))
	}

	screen.Show()
}

func uvCellToProtocol(c *uv.Cell) protocol.Cell {
	pc := protocol.Cell{
		Content: c.Content,
		Width:   uint8(max(0, c.Width)),
	}
	if pc.Content == "" {
		pc.Content = " "
		pc.Width = 1
	}
	if c.Style.IsZero() {
		return pc
	}
	pc.Fg = stdColorToProtocol(c.Style.Fg)
	pc.Bg = stdColorToProtocol(c.Style.Bg)
	pc.ULColor = stdColorToProtocol(c.Style.UnderlineColor)
	pc.ULStyle = uint8(convertUnderline(c.Style.Underline))

	var attrs uint8
	if c.Style.Attrs&uv.AttrBold != 0 {
		attrs |= CellAttrBold
	}
	if c.Style.Attrs&uv.AttrFaint != 0 {
		attrs |= CellAttrDim
	}
	if c.Style.Attrs&uv.AttrItalic != 0 {
		attrs |= CellAttrItalic
	}
	if c.Style.Attrs&uv.AttrBlink != 0 || c.Style.Attrs&uv.AttrRapidBlink != 0 {
		attrs |= CellAttrBlink
	}
	if c.Style.Attrs&uv.AttrReverse != 0 {
		attrs |= CellAttrReverse
	}
	if c.Style.Attrs&uv.AttrStrikethrough != 0 {
		attrs |= CellAttrStrikethrough
	}
	pc.Attrs = attrs
	return pc
}

func stdColorToProtocol(c stdcolor.Color) protocol.CellColor {
	if c == nil {
		return protocol.CellColor{Kind: protocol.ColorDefault}
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return protocol.CellColor{Kind: protocol.ColorPalette, Index: uint8(v)}
	case ansi.IndexedColor:
		return protocol.CellColor{Kind: protocol.ColorPalette, Index: uint8(v)}
	case ansi.RGBColor:
		return protocol.CellColor{Kind: protocol.ColorRGB, R: v.R, G: v.G, B: v.B}
	case ansi.TrueColor:
		return protocol.CellColor{
			Kind: protocol.ColorRGB,
			R:    uint8((v >> 16) & 0xff),
			G:    uint8((v >> 8) & 0xff),
			B:    uint8(v & 0xff),
		}
	default:
		r, g, b, a := c.RGBA()
		if a == 0 {
			return protocol.CellColor{Kind: protocol.ColorDefault}
		}
		return protocol.CellColor{
			Kind: protocol.ColorRGB,
			R:    uint8(r >> 8),
			G:    uint8(g >> 8),
			B:    uint8(b >> 8),
		}
	}
}

// ProtocolCellStyle converts a wire protocol.Cell back into a tcell/v3 Style.
func ProtocolCellStyle(c protocol.Cell) tcell.Style {
	ts := tcell.StyleDefault
	if c.Fg.Kind != protocol.ColorDefault {
		ts = ts.Foreground(protocolColorToTcell(c.Fg))
	}
	if c.Bg.Kind != protocol.ColorDefault {
		ts = ts.Background(protocolColorToTcell(c.Bg))
	}
	if c.Attrs&CellAttrBold != 0 {
		ts = ts.Bold(true)
	}
	if c.Attrs&CellAttrDim != 0 {
		ts = ts.Dim(true)
	}
	if c.Attrs&CellAttrItalic != 0 {
		ts = ts.Italic(true)
	}
	if c.Attrs&CellAttrBlink != 0 {
		ts = ts.Blink(true)
	}
	if c.Attrs&CellAttrReverse != 0 {
		ts = ts.Reverse(true)
	}
	if c.Attrs&CellAttrStrikethrough != 0 {
		ts = ts.StrikeThrough(true)
	}
	if ul := tcell.UnderlineStyle(c.ULStyle); ul != tcell.UnderlineStyleNone {
		if c.ULColor.Kind != protocol.ColorDefault {
			ts = ts.Underline(ul, protocolColorToTcell(c.ULColor))
		} else {
			ts = ts.Underline(ul)
		}
	}
	return ts
}

func protocolColorToTcell(c protocol.CellColor) tcellcolor.Color {
	switch c.Kind {
	case protocol.ColorPalette:
		return tcellcolor.PaletteColor(int(c.Index))
	case protocol.ColorRGB:
		return tcellcolor.NewRGBColor(int32(c.R), int32(c.G), int32(c.B))
	default:
		return tcellcolor.Default
	}
}
