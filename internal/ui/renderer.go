package ui

import (
	"fmt"
	stdcolor "image/color"
	"time"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
	tcellcolor "github.com/gdamore/tcell/v3/color"
	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/protocol"
	"github.com/NikwaF/gomux/internal/vt"
)

// Rect defines a rectangular region on the terminal screen.
type Rect = layout.Rect

// WindowTab describes a single window entry shown in the status bar.
type WindowTab struct {
	Index  int
	Name   string
	Active bool
	Zoomed bool
}

// PaneView pairs a layout rectangle with the VT buffer to draw in it.
type PaneView struct {
	PaneID  int
	Rect    layout.Rect
	Buffer  *vt.Buffer
	Focused bool
}

// ThemeOptions controls status bar and border colors (zero values fall back to classic tmux defaults).
type ThemeOptions struct {
	StatusBg       protocol.CellColor
	StatusFg       protocol.CellColor
	ActiveBorder   protocol.CellColor
	PassiveBorder  protocol.CellColor
	StatusDisabled bool
}

// FrameState holds everything needed to paint one full UI frame.
type FrameState struct {
	SessionName string
	Windows     []WindowTab
	Panes       []PaneView
	Borders     []layout.BorderCell
	PrefixMode  bool
	StatusMsg   string
	Hostname    string
	Now         time.Time
	HideCursor  bool
	Theme       ThemeOptions
}

var (
	statusBarStyle   = tcell.StyleDefault.Background(tcellcolor.PaletteColor(2)).Foreground(tcellcolor.PaletteColor(0))
	statusActiveTab  = statusBarStyle.Bold(true)
	statusPrefixTag  = tcell.StyleDefault.Background(tcellcolor.PaletteColor(3)).Foreground(tcellcolor.PaletteColor(0)).Bold(true)
	statusNotice     = tcell.StyleDefault.Background(tcellcolor.PaletteColor(3)).Foreground(tcellcolor.PaletteColor(0)).Bold(true)
	activeBorderCol  = tcellcolor.PaletteColor(6) // cyan
	passiveBorderCol = tcellcolor.PaletteColor(8) // gray
)

// Renderer paints VT buffers, pane borders, and the status bar onto a tcell/v3 screen.
type Renderer struct {
	screen tcell.Screen
}

// NewRenderer creates a Renderer backed by screen.
func NewRenderer(screen tcell.Screen) *Renderer {
	return &Renderer{screen: screen}
}

// Render draws a single VT buffer across the full terminal screen (Milestone 1 helper).
func (r *Renderer) Render(buf *vt.Buffer) {
	w, h := r.screen.Size()
	r.RenderPane(buf, Rect{X: 0, Y: 0, W: w, H: h}, true)
	r.screen.Show()
}

// RenderFrame renders all visible panes, UTF-8 box-drawing borders, and the bottom status bar.
func (r *Renderer) RenderFrame(frame FrameState) {
	w, h := r.screen.Size()
	if w <= 0 || h <= 0 {
		return
	}

	paneH := max(0, h-1)
	if len(frame.Panes) == 0 && paneH > 0 {
		for y := range paneH {
			for x := range w {
				r.screen.Put(x, y, " ", tcell.StyleDefault)
			}
		}
	}

	// Render borders first (passive then active) so focused junctions stand out cleanly.
	activeStyle := tcell.StyleDefault.Foreground(activeBorderCol)
	passiveStyle := tcell.StyleDefault.Foreground(passiveBorderCol)
	for _, b := range frame.Borders {
		if b.Active || b.Y >= paneH || b.X >= w || b.X < 0 || b.Y < 0 {
			continue
		}
		r.screen.Put(b.X, b.Y, string(b.Char), passiveStyle)
	}
	for _, b := range frame.Borders {
		if !b.Active || b.Y >= paneH || b.X >= w || b.X < 0 || b.Y < 0 {
			continue
		}
		r.screen.Put(b.X, b.Y, string(b.Char), activeStyle)
	}

	cursorPlaced := false
	for _, pv := range frame.Panes {
		placed := r.renderPane(pv.Buffer, pv.Rect, pv.Focused && !frame.HideCursor)
		if placed {
			cursorPlaced = true
		}
	}

	if frame.HideCursor || !cursorPlaced {
		r.screen.HideCursor()
	}

	r.renderStatusBar(w, h-1, frame)
	r.screen.Show()
}

func (r *Renderer) renderStatusBar(width, y int, frame FrameState) {
	if y < 0 || width <= 0 {
		return
	}

	// Fill entire row with classic tmux green status bar background.
	for x := range width {
		r.screen.Put(x, y, " ", statusBarStyle)
	}

	// Left side: [<session>] 0:bash* 1:vim
	x := 0
	putStyled := func(startX int, text string, style tcell.Style) int {
		col := startX
		for _, rn := range text {
			if col >= width {
				break
			}
			_, dw := r.screen.Put(col, y, string(rn), style)
			if dw < 1 {
				dw = 1
			}
			col += dw
		}
		return col
	}

	if frame.SessionName != "" {
		x = putStyled(x, fmt.Sprintf("[%s] ", frame.SessionName), statusBarStyle.Bold(true))
	}
	for _, tab := range frame.Windows {
		suffix := ""
		style := statusBarStyle
		if tab.Active {
			suffix = "*"
			if tab.Zoomed {
				suffix = "*Z"
			}
			style = statusActiveTab
		}
		label := fmt.Sprintf("%d:%s%s  ", tab.Index, tab.Name, suffix)
		x = putStyled(x, label, style)
		if x >= width {
			break
		}
	}

	// Right side: [PREFIX] <hostname> <HH:MM>
	clock := frame.Now.Format("15:04")
	rightText := clock
	if frame.Hostname != "" {
		rightText = frame.Hostname + " " + clock
	}
	prefixText := ""
	if frame.PrefixMode {
		prefixText = " [PREFIX] "
	}

	rightWidth := len([]rune(rightText)) + 1 // trailing margin
	prefixWidth := len([]rune(prefixText))
	rightStart := width - rightWidth
	prefixStart := rightStart - prefixWidth - 1

	// Optional transient status notice / kill confirmation prompt.
	if frame.StatusMsg != "" && x+1 < prefixStart {
		msg := " " + frame.StatusMsg + " "
		maxMsg := prefixStart - (x + 1)
		if len([]rune(msg)) > maxMsg && maxMsg > 0 {
			rs := []rune(msg)
			msg = string(rs[:maxMsg])
		}
		putStyled(x+1, msg, statusNotice)
	}

	if frame.PrefixMode && prefixStart >= 0 {
		putStyled(prefixStart, prefixText, statusPrefixTag)
	}
	if rightStart >= 0 {
		putStyled(rightStart, rightText, statusBarStyle)
	}
}

// RenderPane draws buf into rect on the underlying screen.
// If focused is true, the cursor is positioned and styled according to buf.Cursor().
func (r *Renderer) RenderPane(buf *vt.Buffer, rect Rect, focused bool) {
	r.renderPane(buf, rect, focused)
}

func (r *Renderer) renderPane(buf *vt.Buffer, rect Rect, focused bool) bool {
	if rect.W <= 0 || rect.H <= 0 || buf == nil {
		return false
	}

	cursorPlaced := false
	buf.WithReadLock(func(view vt.ReadView) {
		maxW := min(rect.W, view.Width())
		maxH := min(rect.H, view.Height())

		for y := range rect.H {
			sy := rect.Y + y
			if y >= maxH {
				for x := range rect.W {
					r.screen.Put(rect.X+x, sy, " ", tcell.StyleDefault)
				}
				continue
			}

			x := 0
			for x < rect.W {
				sx := rect.X + x
				if x >= maxW {
					r.screen.Put(sx, sy, " ", tcell.StyleDefault)
					x++
					continue
				}

				cell := view.CellAt(x, y)
				if cell == nil || cell.Content == "" {
					style := tcell.StyleDefault
					if cell != nil && !cell.Style.IsZero() {
						style = ConvertStyle(cell.Style)
					}
					r.screen.Put(sx, sy, " ", style)
					x++
					continue
				}

				// Continuation placeholder for a preceding wide glyph.
				if cell.Width == 0 {
					x++
					continue
				}

				style := ConvertStyle(cell.Style)
				_, drawnWidth := r.screen.Put(sx, sy, cell.Content, style)
				step := cell.Width
				if drawnWidth > step {
					step = drawnWidth
				}
				if step < 1 {
					step = 1
				}
				x += step
			}
		}

		if focused {
			cur := view.Cursor()
			if cur.Hidden || cur.X < 0 || cur.Y < 0 || cur.X >= rect.W || cur.Y >= rect.H {
				r.screen.HideCursor()
				return
			}
			r.screen.SetCursorStyle(ConvertCursorStyle(cur.Style, cur.Blink))
			r.screen.ShowCursor(rect.X+cur.X, rect.Y+cur.Y)
			cursorPlaced = true
		}
	})
	return cursorPlaced
}

// ConvertStyle converts an ultraviolet cell Style into a tcell/v3 Style.
func ConvertStyle(s uv.Style) tcell.Style {
	ts := tcell.StyleDefault
	if s.IsZero() {
		return ts
	}

	if s.Fg != nil {
		ts = ts.Foreground(ConvertColor(s.Fg))
	}
	if s.Bg != nil {
		ts = ts.Background(ConvertColor(s.Bg))
	}

	if s.Attrs&uv.AttrBold != 0 {
		ts = ts.Bold(true)
	}
	if s.Attrs&uv.AttrFaint != 0 {
		ts = ts.Dim(true)
	}
	if s.Attrs&uv.AttrItalic != 0 {
		ts = ts.Italic(true)
	}
	if s.Attrs&uv.AttrBlink != 0 || s.Attrs&uv.AttrRapidBlink != 0 {
		ts = ts.Blink(true)
	}
	if s.Attrs&uv.AttrReverse != 0 {
		ts = ts.Reverse(true)
	}
	if s.Attrs&uv.AttrStrikethrough != 0 {
		ts = ts.StrikeThrough(true)
	}

	if ul := convertUnderline(s.Underline); ul != tcell.UnderlineStyleNone {
		if s.UnderlineColor != nil {
			ts = ts.Underline(ul, ConvertColor(s.UnderlineColor))
		} else {
			ts = ts.Underline(ul)
		}
	}

	return ts
}

func convertUnderline(ul uv.Underline) tcell.UnderlineStyle {
	switch ul {
	case uv.UnderlineSingle:
		return tcell.UnderlineStyleSolid
	case uv.UnderlineDouble:
		return tcell.UnderlineStyleDouble
	case uv.UnderlineCurly:
		return tcell.UnderlineStyleCurly
	case uv.UnderlineDotted:
		return tcell.UnderlineStyleDotted
	case uv.UnderlineDashed:
		return tcell.UnderlineStyleDashed
	default:
		return tcell.UnderlineStyleNone
	}
}

// ConvertColor converts an image/color.Color (including ANSI basic, indexed, and truecolor) to a tcell/v3 Color.
func ConvertColor(c stdcolor.Color) tcellcolor.Color {
	if c == nil {
		return tcellcolor.Default
	}

	switch v := c.(type) {
	case ansi.BasicColor:
		return tcellcolor.PaletteColor(int(v))
	case ansi.IndexedColor:
		return tcellcolor.PaletteColor(int(v))
	case ansi.RGBColor:
		return tcellcolor.NewRGBColor(int32(v.R), int32(v.G), int32(v.B))
	case ansi.TrueColor:
		r := int32((v >> 16) & 0xff)
		g := int32((v >> 8) & 0xff)
		b := int32(v & 0xff)
		return tcellcolor.NewRGBColor(r, g, b)
	default:
		return tcellcolor.FromImageColor(c)
	}
}

// ConvertCursorStyle maps a cvt CursorStyle + blink flag to a tcell/v3 CursorStyle.
func ConvertCursorStyle(style cvt.CursorStyle, blink bool) tcell.CursorStyle {
	switch style {
	case cvt.CursorUnderline:
		if blink {
			return tcell.CursorStyleBlinkingUnderline
		}
		return tcell.CursorStyleSteadyUnderline
	case cvt.CursorBar:
		if blink {
			return tcell.CursorStyleBlinkingBar
		}
		return tcell.CursorStyleSteadyBar
	case cvt.CursorBlock:
		if blink {
			return tcell.CursorStyleBlinkingBlock
		}
		return tcell.CursorStyleSteadyBlock
	default:
		return tcell.CursorStyleDefault
	}
}
