package ui

import (
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

// ConvertKeyEvent translates a tcell/v3 EventKey into an ultraviolet KeyPressEvent
// so charm.land/cvt can encode it according to the child terminal's active modes (e.g. DECCKM).
func ConvertKeyEvent(ev *tcell.EventKey) (uv.KeyPressEvent, bool) {
	if ev == nil {
		return uv.KeyPressEvent{}, false
	}

	mod := convertModifiers(ev.Modifiers())
	key := ev.Key()

	// Handle Ctrl+A .. Ctrl+Z aliases delivered as KeyCtrlA..KeyCtrlZ.
	if key >= tcell.KeyCtrlA && key <= tcell.KeyCtrlZ {
		code := rune('a' + (key - tcell.KeyCtrlA))
		return uv.KeyPressEvent{
			Code: code,
			Mod:  mod | uv.ModCtrl,
		}, true
	}

	switch key {
	case tcell.KeyRune:
		str := ev.Str()
		if str == "" {
			return uv.KeyPressEvent{}, false
		}
		r, _ := utf8.DecodeRuneInString(str)
		k := uv.KeyPressEvent{
			Code: r,
			Mod:  mod,
		}
		// Only populate Text for printable keys without Ctrl/Alt/Meta modifiers.
		if mod&(uv.ModCtrl|uv.ModAlt|uv.ModMeta) == 0 {
			k.Text = str
		}
		return k, true

	case tcell.KeyNUL:
		return uv.KeyPressEvent{Code: uv.KeySpace, Mod: mod | uv.ModCtrl}, true
	case tcell.KeyEnter:
		return uv.KeyPressEvent{Code: uv.KeyEnter, Mod: mod}, true
	case tcell.KeyTab:
		return uv.KeyPressEvent{Code: uv.KeyTab, Mod: mod}, true
	case tcell.KeyBacktab:
		return uv.KeyPressEvent{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		return uv.KeyPressEvent{Code: uv.KeyBackspace, Mod: mod}, true
	case tcell.KeyEscape:
		return uv.KeyPressEvent{Code: uv.KeyEscape, Mod: mod}, true
	case tcell.KeyUp:
		return uv.KeyPressEvent{Code: uv.KeyUp, Mod: mod}, true
	case tcell.KeyDown:
		return uv.KeyPressEvent{Code: uv.KeyDown, Mod: mod}, true
	case tcell.KeyLeft:
		return uv.KeyPressEvent{Code: uv.KeyLeft, Mod: mod}, true
	case tcell.KeyRight:
		return uv.KeyPressEvent{Code: uv.KeyRight, Mod: mod}, true
	case tcell.KeyHome:
		return uv.KeyPressEvent{Code: uv.KeyHome, Mod: mod}, true
	case tcell.KeyEnd:
		return uv.KeyPressEvent{Code: uv.KeyEnd, Mod: mod}, true
	case tcell.KeyInsert:
		return uv.KeyPressEvent{Code: uv.KeyInsert, Mod: mod}, true
	case tcell.KeyDelete:
		return uv.KeyPressEvent{Code: uv.KeyDelete, Mod: mod}, true
	case tcell.KeyPgUp:
		return uv.KeyPressEvent{Code: uv.KeyPgUp, Mod: mod}, true
	case tcell.KeyPgDn:
		return uv.KeyPressEvent{Code: uv.KeyPgDown, Mod: mod}, true
	case tcell.KeyF1:
		return uv.KeyPressEvent{Code: uv.KeyF1, Mod: mod}, true
	case tcell.KeyF2:
		return uv.KeyPressEvent{Code: uv.KeyF2, Mod: mod}, true
	case tcell.KeyF3:
		return uv.KeyPressEvent{Code: uv.KeyF3, Mod: mod}, true
	case tcell.KeyF4:
		return uv.KeyPressEvent{Code: uv.KeyF4, Mod: mod}, true
	case tcell.KeyF5:
		return uv.KeyPressEvent{Code: uv.KeyF5, Mod: mod}, true
	case tcell.KeyF6:
		return uv.KeyPressEvent{Code: uv.KeyF6, Mod: mod}, true
	case tcell.KeyF7:
		return uv.KeyPressEvent{Code: uv.KeyF7, Mod: mod}, true
	case tcell.KeyF8:
		return uv.KeyPressEvent{Code: uv.KeyF8, Mod: mod}, true
	case tcell.KeyF9:
		return uv.KeyPressEvent{Code: uv.KeyF9, Mod: mod}, true
	case tcell.KeyF10:
		return uv.KeyPressEvent{Code: uv.KeyF10, Mod: mod}, true
	case tcell.KeyF11:
		return uv.KeyPressEvent{Code: uv.KeyF11, Mod: mod}, true
	case tcell.KeyF12:
		return uv.KeyPressEvent{Code: uv.KeyF12, Mod: mod}, true
	default:
		// Control characters delivered via raw ASCII codes (e.g. Ctrl+\, Ctrl+], Ctrl+^, Ctrl+_).
		if key >= 0x1c && key <= 0x1f {
			return uv.KeyPressEvent{
				Code: rune(key + 0x40),
				Mod:  mod | uv.ModCtrl,
			}, true
		}
		return uv.KeyPressEvent{}, false
	}
}

func convertModifiers(m tcell.ModMask) uv.KeyMod {
	var out uv.KeyMod
	if m&tcell.ModShift != 0 {
		out |= uv.ModShift
	}
	if m&tcell.ModAlt != 0 {
		out |= uv.ModAlt
	}
	if m&tcell.ModCtrl != 0 {
		out |= uv.ModCtrl
	}
	if m&tcell.ModMeta != 0 {
		out |= uv.ModMeta
	}
	return out
}
