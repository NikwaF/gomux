package input

import (
	"testing"

	"github.com/gdamore/tcell/v3"
)

func TestHandlerModesAndCommands(t *testing.T) {
	h := NewHandler()
	if h.Mode() != ModeNormal {
		t.Fatalf("initial mode = %v, want ModeNormal", h.Mode())
	}

	// Regular key passes through.
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone)); act.Type != ActionForward {
		t.Fatalf("got %v, want ActionForward", act.Type)
	}

	// Ctrl+B enters ModePrefix.
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone)); act.Type != ActionEnterPrefix || h.Mode() != ModePrefix {
		t.Fatalf("got (%v, mode=%v), want (ActionEnterPrefix, ModePrefix)", act.Type, h.Mode())
	}

	// Second Ctrl+B sends literal prefix and returns to ModeNormal.
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModCtrl)); act.Type != ActionSendPrefix || h.Mode() != ModeNormal {
		t.Fatalf("got (%v, mode=%v), want (ActionSendPrefix, ModeNormal)", act.Type, h.Mode())
	}

	cases := []struct {
		name      string
		ev        *tcell.EventKey
		wantType  ActionType
		wantIndex int
	}{
		{"split vertical", tcell.NewEventKey(tcell.KeyRune, "%", tcell.ModNone), ActionSplitVertical, 0},
		{"split horizontal", tcell.NewEventKey(tcell.KeyRune, "\"", tcell.ModNone), ActionSplitHorizontal, 0},
		{"focus up", tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone), ActionFocusUp, 0},
		{"focus down", tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone), ActionFocusDown, 0},
		{"focus left", tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone), ActionFocusLeft, 0},
		{"focus right", tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone), ActionFocusRight, 0},
		{"resize H", tcell.NewEventKey(tcell.KeyRune, "H", tcell.ModNone), ActionResizeLeft, 0},
		{"resize J", tcell.NewEventKey(tcell.KeyRune, "J", tcell.ModNone), ActionResizeDown, 0},
		{"resize K", tcell.NewEventKey(tcell.KeyRune, "K", tcell.ModNone), ActionResizeUp, 0},
		{"resize L", tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModNone), ActionResizeRight, 0},
		{"resize Shift+Right", tcell.NewEventKey(tcell.KeyRight, "", tcell.ModShift), ActionResizeRight, 0},
		{"resize Alt+Up", tcell.NewEventKey(tcell.KeyUp, "", tcell.ModAlt), ActionResizeUp, 0},
		{"kill request", tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone), ActionKillPaneRequest, 0},
		{"zoom", tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModNone), ActionToggleZoom, 0},
		{"new window", tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModNone), ActionNewWindow, 0},
		{"next window", tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone), ActionNextWindow, 0},
		{"prev window", tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModNone), ActionPrevWindow, 0},
		{"select window 3", tcell.NewEventKey(tcell.KeyRune, "3", tcell.ModNone), ActionSelectWindow, 3},
		{"prev session", tcell.NewEventKey(tcell.KeyRune, "(", tcell.ModNone), ActionPrevSession, 0},
		{"next session", tcell.NewEventKey(tcell.KeyRune, ")", tcell.ModNone), ActionNextSession, 0},
		{"rename session", tcell.NewEventKey(tcell.KeyRune, "$", tcell.ModNone), ActionRenameSessionStart, 0},
		{"rename window", tcell.NewEventKey(tcell.KeyRune, ",", tcell.ModNone), ActionRenameWindowStart, 0},
		{"session picker", tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModNone), ActionOpenSessionPicker, 0},
		{"window picker", tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone), ActionOpenWindowPicker, 0},
		{"detach", tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone), ActionDetach, 0},
		{"escape cancels", tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), ActionNone, 0},
		{"unknown cancels", tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone), ActionNone, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone))
			act := h.HandleKey(tc.ev)
			if act.Type != tc.wantType || act.Index != tc.wantIndex {
				t.Fatalf("got %+v, want {Type:%v Index:%d}", act, tc.wantType, tc.wantIndex)
			}
			if h.Mode() != ModeNormal {
				t.Fatalf("expected ModeNormal after prefix command, got %v", h.Mode())
			}
		})
	}
}

func TestHandlerConfirmKill(t *testing.T) {
	h := NewHandler()
	h.EnterConfirmKill()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone)); act.Type != ActionKillPaneConfirm || h.Mode() != ModeNormal {
		t.Fatalf("y: got (%v, %v), want (Confirm, Normal)", act.Type, h.Mode())
	}

	h.EnterConfirmKill()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone)); act.Type != ActionKillPaneCancel || h.Mode() != ModeNormal {
		t.Fatalf("n: got (%v, %v), want (Cancel, Normal)", act.Type, h.Mode())
	}

	h.EnterConfirmKill()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone)); act.Type != ActionKillPaneCancel || h.Mode() != ModeNormal {
		t.Fatalf("esc: got (%v, %v), want (Cancel, Normal)", act.Type, h.Mode())
	}
}

func TestHandlerRenamePromptAndPicker(t *testing.T) {
	h := NewHandler()
	h.EnterRenameSession()

	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone)); act.Type != ActionPromptRune || act.Text != "x" {
		t.Fatalf("prompt rune: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyBackspace2, "", tcell.ModNone)); act.Type != ActionPromptBackspace {
		t.Fatalf("prompt backspace: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModNone)); act.Type != ActionPromptClear {
		t.Fatalf("prompt ctrl-u: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)); act.Type != ActionPromptCommit || h.Mode() != ModeNormal {
		t.Fatalf("prompt commit: got (%+v, %v)", act, h.Mode())
	}

	h.EnterRenameWindow()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone)); act.Type != ActionPromptCancel || h.Mode() != ModeNormal {
		t.Fatalf("prompt cancel: got (%+v, %v)", act, h.Mode())
	}

	h.EnterPicker()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != 1 {
		t.Fatalf("picker j: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "k", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != -1 {
		t.Fatalf("picker k: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != 1 {
		t.Fatalf("picker down: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != -1 {
		t.Fatalf("picker up: got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModNone)); act.Type != ActionPickerJump || act.Index != 2 || h.Mode() != ModeNormal {
		t.Fatalf("picker jump: got (%+v, %v)", act, h.Mode())
	}
	h.EnterPicker()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)); act.Type != ActionPickerSelect || h.Mode() != ModeNormal {
		t.Fatalf("picker enter: got (%+v, %v)", act, h.Mode())
	}
	h.EnterPicker()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModNone)); act.Type != ActionPickerCancel || h.Mode() != ModeNormal {
		t.Fatalf("picker q: got (%+v, %v)", act, h.Mode())
	}
}

func TestHandlerCustomPrefixBindingsAndCopyMode(t *testing.T) {
	h := NewHandler()
	h.SetPrefix('a')
	h.SetBindings(map[string]string{"|": "split-window -h", "-": "split-window -v"})

	// Old Ctrl+B should forward when prefix is C-a.
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone)); act.Type != ActionForward {
		t.Fatalf("Ctrl+B with prefix C-a got %v, want ActionForward", act.Type)
	}
	// Ctrl+A enters prefix mode.
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlA, "", tcell.ModNone)); act.Type != ActionEnterPrefix {
		t.Fatalf("Ctrl+A got %v, want ActionEnterPrefix", act.Type)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "|", tcell.ModNone)); act.Type != ActionSplitVertical {
		t.Fatalf("custom bind | got %v, want ActionSplitVertical", act.Type)
	}

	// Copy mode entry via prefix + [.
	h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlA, "", tcell.ModNone))
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "[", tcell.ModNone)); act.Type != ActionEnterCopyMode || h.Mode() != ModeCopy {
		t.Fatalf("copy-mode entry got (%v, %v)", act.Type, h.Mode())
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "k", tcell.ModNone)); act.Type != ActionCopyMove || act.Index != 0 {
		t.Fatalf("copy k got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "v", tcell.ModNone)); act.Type != ActionCopyToggleSelect {
		t.Fatalf("copy v got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone)); act.Type != ActionCopyYank || h.Mode() != ModeNormal {
		t.Fatalf("copy y got (%+v, %v)", act, h.Mode())
	}
}

func TestHandlerPickerSearchMode(t *testing.T) {
	h := NewHandler()
	h.EnterPicker()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone)); act.Type != ActionPickerSearchStart || h.Mode() != ModePickerSearch {
		t.Fatalf("/ got (%v, %v), want (ActionPickerSearchStart, ModePickerSearch)", act.Type, h.Mode())
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone)); act.Type != ActionPromptRune || act.Text != "j" {
		t.Fatalf("j in search mode should type 'j', got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlN, "", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != 1 {
		t.Fatalf("Ctrl+N in search mode got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlP, "", tcell.ModNone)); act.Type != ActionPickerMove || act.Index != -1 {
		t.Fatalf("Ctrl+P in search mode got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone)); act.Type != ActionPickerSearchEscape {
		t.Fatalf("Esc in search mode got %+v", act)
	}
}

func TestHandlerNewSessionShortcutsAndBinding(t *testing.T) {
	h := NewHandler()
	h.SetBindings(map[string]string{"S": "new-session"})

	// Built-in Ctrl+B C (Shift+C).
	h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone))
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "C", tcell.ModNone)); act.Type != ActionNewSessionStart {
		t.Fatalf("Ctrl+B C got %v, want ActionNewSessionStart", act.Type)
	}

	// Custom bind S new-session.
	h.HandleKey(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModNone))
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "S", tcell.ModNone)); act.Type != ActionNewSessionStart {
		t.Fatalf("bind S new-session got %v, want ActionNewSessionStart", act.Type)
	}

	// ModeNewSession prompt accepts text, backspace, Ctrl+U, commit, and cancel.
	h.EnterNewSession()
	if h.Mode() != ModeNewSession {
		t.Fatalf("expected ModeNewSession, got %v", h.Mode())
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone)); act.Type != ActionPromptRune || act.Text != "w" {
		t.Fatalf("new-session rune got %+v", act)
	}
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)); act.Type != ActionPromptCommit || h.Mode() != ModeNormal {
		t.Fatalf("new-session enter got (%+v, %v)", act, h.Mode())
	}
	h.EnterNewSession()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone)); act.Type != ActionPromptCancel || h.Mode() != ModeNormal {
		t.Fatalf("new-session esc got (%+v, %v)", act, h.Mode())
	}

	// Pressing 'c' inside ModePicker emits ActionPickerNewSession without clearing mode.
	h.EnterPicker()
	if act := h.HandleKey(tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModNone)); act.Type != ActionPickerNewSession || h.Mode() != ModePicker {
		t.Fatalf("picker c got (%+v, %v), want (ActionPickerNewSession, ModePicker)", act, h.Mode())
	}
}
