package ui

import (
	"testing"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
	tcellcolor "github.com/gdamore/tcell/v3/color"
)

func TestConvertColor(t *testing.T) {
	if got := ConvertColor(nil); got != tcellcolor.Default {
		t.Fatalf("nil color = %v, want Default", got)
	}
	if got := ConvertColor(ansi.BasicColor(2)); got != tcellcolor.PaletteColor(2) {
		t.Fatalf("basic color = %v, want PaletteColor(2)", got)
	}
	if got := ConvertColor(ansi.IndexedColor(196)); got != tcellcolor.PaletteColor(196) {
		t.Fatalf("indexed color = %v, want PaletteColor(196)", got)
	}
	rgb := ansi.RGBColor{R: 10, G: 20, B: 30}
	if got := ConvertColor(rgb); got != tcellcolor.NewRGBColor(10, 20, 30) {
		t.Fatalf("rgb color = %v, want NewRGBColor(10,20,30)", got)
	}
	if got := ConvertColor(ansi.TrueColor(0x0a141e)); got != tcellcolor.NewRGBColor(10, 20, 30) {
		t.Fatalf("truecolor = %v, want NewRGBColor(10,20,30)", got)
	}
}

func TestConvertStyle(t *testing.T) {
	us := uv.Style{
		Fg:             ansi.RGBColor{R: 255, G: 100, B: 50},
		Bg:             ansi.BasicColor(4),
		Attrs:          uv.AttrBold | uv.AttrItalic | uv.AttrReverse | uv.AttrStrikethrough,
		Underline:      uv.UnderlineCurly,
		UnderlineColor: ansi.IndexedColor(200),
	}
	ts := ConvertStyle(us)
	if ts.GetForeground() != tcellcolor.NewRGBColor(255, 100, 50) {
		t.Fatalf("fg mismatch: %v", ts.GetForeground())
	}
	if ts.GetBackground() != tcellcolor.PaletteColor(4) {
		t.Fatalf("bg mismatch: %v", ts.GetBackground())
	}
	if !ts.HasBold() || !ts.HasItalic() || !ts.HasReverse() || !ts.HasStrikeThrough() {
		t.Fatalf("missing expected attrs on %#v", ts)
	}
	if ts.GetUnderlineStyle() != tcell.UnderlineStyleCurly {
		t.Fatalf("underline style = %v, want curly", ts.GetUnderlineStyle())
	}
	if ts.GetUnderlineColor() != tcellcolor.PaletteColor(200) {
		t.Fatalf("underline color = %v, want PaletteColor(200)", ts.GetUnderlineColor())
	}
}

func TestConvertCursorStyle(t *testing.T) {
	if got := ConvertCursorStyle(cvt.CursorBar, true); got != tcell.CursorStyleBlinkingBar {
		t.Fatalf("got %v, want BlinkingBar", got)
	}
	if got := ConvertCursorStyle(cvt.CursorUnderline, false); got != tcell.CursorStyleSteadyUnderline {
		t.Fatalf("got %v, want SteadyUnderline", got)
	}
	if got := ConvertCursorStyle(cvt.CursorBlock, false); got != tcell.CursorStyleSteadyBlock {
		t.Fatalf("got %v, want SteadyBlock", got)
	}
}

func TestConvertKeyEvent(t *testing.T) {
	cases := []struct {
		name string
		ev   *tcell.EventKey
		want uv.KeyPressEvent
	}{
		{
			name: "printable rune",
			ev:   tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone),
			want: uv.KeyPressEvent{Code: 'a', Text: "a"},
		},
		{
			name: "ctrl-b alias",
			ev:   tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone),
			want: uv.KeyPressEvent{Code: 'b', Mod: uv.ModCtrl},
		},
		{
			name: "ctrl-b rune with ModCtrl",
			ev:   tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModCtrl),
			want: uv.KeyPressEvent{Code: 'b', Mod: uv.ModCtrl},
		},
		{
			name: "shift-left",
			ev:   tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModShift),
			want: uv.KeyPressEvent{Code: uv.KeyLeft, Mod: uv.ModShift},
		},
		{
			name: "backtab",
			ev:   tcell.NewEventKey(tcell.KeyBacktab, "", tcell.ModNone),
			want: uv.KeyPressEvent{Code: uv.KeyTab, Mod: uv.ModShift},
		},
		{
			name: "pgdn",
			ev:   tcell.NewEventKey(tcell.KeyPgDn, "", tcell.ModNone),
			want: uv.KeyPressEvent{Code: uv.KeyPgDown},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ConvertKeyEvent(tc.ev)
			if !ok {
				t.Fatalf("ConvertKeyEvent returned !ok")
			}
			if got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}
