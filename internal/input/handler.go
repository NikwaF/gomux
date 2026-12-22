package input

import "github.com/gdamore/tcell/v3"

// Mode represents the current state of the tmux-compatible input handler.
type Mode int

const (
	ModeNormal Mode = iota
	ModePrefix
	ModeConfirmKill
	ModeRenameSession
	ModeRenameWindow
	ModeNewSession
	ModePicker
	ModePickerSearch
	ModeCopy
)

// ActionType identifies an action emitted by Handler.HandleKey.
type ActionType int

const (
	ActionNone ActionType = iota
	ActionForward
	ActionEnterPrefix
	ActionSendPrefix
	ActionSplitVertical
	ActionSplitHorizontal
	ActionFocusLeft
	ActionFocusRight
	ActionFocusUp
	ActionFocusDown
	ActionResizeLeft
	ActionResizeRight
	ActionResizeUp
	ActionResizeDown
	ActionKillPaneRequest
	ActionKillPaneConfirm
	ActionKillPaneCancel
	ActionToggleZoom
	ActionNewWindow
	ActionNextWindow
	ActionPrevWindow
	ActionSelectWindow
	ActionPrevSession
	ActionNextSession
	ActionDetach
	ActionRenameSessionStart
	ActionRenameWindowStart
	ActionNewSessionStart
	ActionOpenSessionPicker
	ActionOpenWindowPicker
	ActionPromptRune
	ActionPromptBackspace
	ActionPromptClear
	ActionPromptCommit
	ActionPromptCancel
	ActionPickerMove
	ActionPickerSelect
	ActionPickerJump
	ActionPickerCancel
	ActionPickerNewSession
	ActionPickerSearchStart
	ActionPickerSearchEscape
	ActionEnterCopyMode
	ActionCopyMove       // Index: 0=up,1=down,2=left,3=right
	ActionCopyPageUp
	ActionCopyPageDown
	ActionCopyTop
	ActionCopyBottom
	ActionCopyToggleSelect
	ActionCopyYank
	ActionCopyExit
)

// Action describes what the UI/session controller should perform for a key event.
type Action struct {
	Type  ActionType
	Index int    // used by ActionSelectWindow (0-9), ActionPickerMove (-1/+1), ActionPickerJump (0-9)
	Text  string // used by ActionPromptRune
}

// Handler implements the prefix key state machine.
// ModePrefix intentionally has no timeout: Esc or any unknown key cancels back to ModeNormal.
type Handler struct {
	mode       Mode
	prefixRune rune
	bindings   map[string]ActionType
}

// NewHandler creates a Handler starting in ModeNormal with default prefix Ctrl+B.
func NewHandler() *Handler {
	return &Handler{
		mode:       ModeNormal,
		prefixRune: 'b',
	}
}

// SetPrefix configures the prefix control letter ('a'..'z').
func (h *Handler) SetPrefix(r rune) {
	if r >= 'A' && r <= 'Z' {
		r += 'a' - 'A'
	}
	if r >= 'a' && r <= 'z' {
		h.prefixRune = r
	}
}

// PrefixRune returns the active prefix control letter (default 'b').
func (h *Handler) PrefixRune() rune {
	if h.prefixRune == 0 {
		return 'b'
	}
	return h.prefixRune
}

// SetBindings installs optional custom `bind <key> <cmd>` mappings from ~/.gomux.conf.
func (h *Handler) SetBindings(raw map[string]string) {
	if len(raw) == 0 {
		h.bindings = nil
		return
	}
	m := make(map[string]ActionType, len(raw))
	for key, cmd := range raw {
		if act, ok := parseBindCommand(cmd); ok {
			m[key] = act
		}
	}
	h.bindings = m
}

func parseBindCommand(cmd string) (ActionType, bool) {
	switch cmd {
	case "split-window -h", "split-h":
		return ActionSplitVertical, true
	case "split-window -v", "split-v":
		return ActionSplitHorizontal, true
	case "new-window":
		return ActionNewWindow, true
	case "new-session":
		return ActionNewSessionStart, true
	case "kill-pane":
		return ActionKillPaneRequest, true
	case "detach", "detach-client":
		return ActionDetach, true
	case "choose-session":
		return ActionOpenSessionPicker, true
	case "choose-tree", "choose-window":
		return ActionOpenWindowPicker, true
	case "resize-pane -Z", "zoom":
		return ActionToggleZoom, true
	case "copy-mode":
		return ActionEnterCopyMode, true
	case "next-window":
		return ActionNextWindow, true
	case "previous-window", "prev-window":
		return ActionPrevWindow, true
	default:
		return ActionNone, false
	}
}

// Mode returns the current input mode.
func (h *Handler) Mode() Mode {
	return h.mode
}

// EnterConfirmKill transitions into ModeConfirmKill (waiting for y/n).
func (h *Handler) EnterConfirmKill() {
	h.mode = ModeConfirmKill
}

// EnterRenameSession transitions into inline session rename mode.
func (h *Handler) EnterRenameSession() {
	h.mode = ModeRenameSession
}

// EnterRenameWindow transitions into inline window rename mode.
func (h *Handler) EnterRenameWindow() {
	h.mode = ModeRenameWindow
}

// EnterNewSession transitions into inline new-session name prompt mode.
func (h *Handler) EnterNewSession() {
	h.mode = ModeNewSession
}

// EnterPicker transitions into floating picker navigation mode.
func (h *Handler) EnterPicker() {
	h.mode = ModePicker
}

// EnterPickerSearch transitions into live fuzzy search mode inside the floating picker.
func (h *Handler) EnterPickerSearch() {
	h.mode = ModePickerSearch
}

// EnterCopyMode transitions into vim-style scrollback/copy mode.
func (h *Handler) EnterCopyMode() {
	h.mode = ModeCopy
}

// Reset returns the handler to ModeNormal.
func (h *Handler) Reset() {
	h.mode = ModeNormal
}

// HandleKey processes a single tcell/v3 key event and returns the resulting Action.
func (h *Handler) HandleKey(ev *tcell.EventKey) Action {
	if ev == nil {
		return Action{Type: ActionNone}
	}

	switch h.mode {
	case ModeNormal:
		if h.isPrefixKey(ev) {
			h.mode = ModePrefix
			return Action{Type: ActionEnterPrefix}
		}
		return Action{Type: ActionForward}

	case ModeConfirmKill:
		h.mode = ModeNormal
		if ev.Key() == tcell.KeyRune {
			switch ev.Str() {
			case "y", "Y":
				return Action{Type: ActionKillPaneConfirm}
			}
		}
		return Action{Type: ActionKillPaneCancel}

	case ModeRenameSession, ModeRenameWindow, ModeNewSession:
		return h.handlePromptKey(ev)

	case ModePicker:
		return h.handlePickerKey(ev)

	case ModePickerSearch:
		return h.handlePickerSearchKey(ev)

	case ModeCopy:
		return h.handleCopyKey(ev)

	case ModePrefix:
		h.mode = ModeNormal
		if h.isPrefixKey(ev) {
			return Action{Type: ActionSendPrefix}
		}
		return h.handlePrefixCommand(ev)

	default:
		h.mode = ModeNormal
		return Action{Type: ActionNone}
	}
}

func (h *Handler) handlePromptKey(ev *tcell.EventKey) Action {
	switch ev.Key() {
	case tcell.KeyEscape:
		h.mode = ModeNormal
		return Action{Type: ActionPromptCancel}
	case tcell.KeyEnter:
		h.mode = ModeNormal
		return Action{Type: ActionPromptCommit}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		return Action{Type: ActionPromptBackspace}
	case tcell.KeyCtrlU:
		return Action{Type: ActionPromptClear}
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			if ev.Str() == "u" || ev.Str() == "U" {
				return Action{Type: ActionPromptClear}
			}
			return Action{Type: ActionNone}
		}
		if ev.Str() != "" {
			return Action{Type: ActionPromptRune, Text: ev.Str()}
		}
	}
	return Action{Type: ActionNone}
}

func (h *Handler) handlePickerKey(ev *tcell.EventKey) Action {
	switch ev.Key() {
	case tcell.KeyEscape:
		h.mode = ModeNormal
		return Action{Type: ActionPickerCancel}
	case tcell.KeyEnter:
		h.mode = ModeNormal
		return Action{Type: ActionPickerSelect}
	case tcell.KeyUp:
		return Action{Type: ActionPickerMove, Index: -1}
	case tcell.KeyDown:
		return Action{Type: ActionPickerMove, Index: 1}
	case tcell.KeyRune:
		s := ev.Str()
		if len(s) != 1 {
			return Action{Type: ActionNone}
		}
		ch := s[0]
		if ch >= '0' && ch <= '9' {
			h.mode = ModeNormal
			return Action{Type: ActionPickerJump, Index: int(ch - '0')}
		}
		switch ch {
		case '/':
			h.mode = ModePickerSearch
			return Action{Type: ActionPickerSearchStart}
		case 'c':
			return Action{Type: ActionPickerNewSession}
		case 'q', 'Q':
			h.mode = ModeNormal
			return Action{Type: ActionPickerCancel}
		case 'j':
			return Action{Type: ActionPickerMove, Index: 1}
		case 'k':
			return Action{Type: ActionPickerMove, Index: -1}
		}
	}
	return Action{Type: ActionNone}
}

func (h *Handler) handlePickerSearchKey(ev *tcell.EventKey) Action {
	switch ev.Key() {
	case tcell.KeyEscape:
		return Action{Type: ActionPickerSearchEscape}
	case tcell.KeyEnter:
		return Action{Type: ActionPickerSelect}
	case tcell.KeyUp, tcell.KeyCtrlP:
		return Action{Type: ActionPickerMove, Index: -1}
	case tcell.KeyDown, tcell.KeyCtrlN:
		return Action{Type: ActionPickerMove, Index: 1}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		return Action{Type: ActionPromptBackspace}
	case tcell.KeyCtrlU:
		return Action{Type: ActionPromptClear}
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			switch ev.Str() {
			case "u", "U":
				return Action{Type: ActionPromptClear}
			case "n", "N":
				return Action{Type: ActionPickerMove, Index: 1}
			case "p", "P":
				return Action{Type: ActionPickerMove, Index: -1}
			}
			return Action{Type: ActionNone}
		}
		if ev.Str() != "" {
			return Action{Type: ActionPromptRune, Text: ev.Str()}
		}
	}
	return Action{Type: ActionNone}
}

func (h *Handler) handleCopyKey(ev *tcell.EventKey) Action {
	switch ev.Key() {
	case tcell.KeyEscape:
		h.mode = ModeNormal
		return Action{Type: ActionCopyExit}
	case tcell.KeyUp:
		return Action{Type: ActionCopyMove, Index: 0}
	case tcell.KeyDown:
		return Action{Type: ActionCopyMove, Index: 1}
	case tcell.KeyLeft:
		return Action{Type: ActionCopyMove, Index: 2}
	case tcell.KeyRight:
		return Action{Type: ActionCopyMove, Index: 3}
	case tcell.KeyPgUp, tcell.KeyCtrlU:
		return Action{Type: ActionCopyPageUp}
	case tcell.KeyPgDn, tcell.KeyCtrlD:
		return Action{Type: ActionCopyPageDown}
	case tcell.KeyHome:
		return Action{Type: ActionCopyTop}
	case tcell.KeyEnd:
		return Action{Type: ActionCopyBottom}
	case tcell.KeyEnter:
		h.mode = ModeNormal
		return Action{Type: ActionCopyYank}
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			switch ev.Str() {
			case "u", "U":
				return Action{Type: ActionCopyPageUp}
			case "d", "D":
				return Action{Type: ActionCopyPageDown}
			}
		}
		switch ev.Str() {
		case "q", "Q":
			h.mode = ModeNormal
			return Action{Type: ActionCopyExit}
		case "k":
			return Action{Type: ActionCopyMove, Index: 0}
		case "j":
			return Action{Type: ActionCopyMove, Index: 1}
		case "h":
			return Action{Type: ActionCopyMove, Index: 2}
		case "l":
			return Action{Type: ActionCopyMove, Index: 3}
		case "g":
			return Action{Type: ActionCopyTop}
		case "G":
			return Action{Type: ActionCopyBottom}
		case " ", "v":
			return Action{Type: ActionCopyToggleSelect}
		case "y":
			h.mode = ModeNormal
			return Action{Type: ActionCopyYank}
		}
	}
	return Action{Type: ActionNone}
}

func (h *Handler) isPrefixKey(ev *tcell.EventKey) bool {
	target := h.PrefixRune()
	expectedAlias := tcell.KeyCtrlA + tcell.Key(target-'a')
	if ev.Key() == expectedAlias {
		return true
	}
	if ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl != 0 {
		s := ev.Str()
		return len(s) == 1 && (rune(s[0]) == target || rune(s[0]) == target-('a'-'A'))
	}
	return false
}

func (h *Handler) handlePrefixCommand(ev *tcell.EventKey) Action {
	mod := ev.Modifiers()

	switch ev.Key() {
	case tcell.KeyUp:
		if mod&(tcell.ModShift|tcell.ModAlt|tcell.ModCtrl) != 0 {
			return Action{Type: ActionResizeUp}
		}
		return Action{Type: ActionFocusUp}
	case tcell.KeyDown:
		if mod&(tcell.ModShift|tcell.ModAlt|tcell.ModCtrl) != 0 {
			return Action{Type: ActionResizeDown}
		}
		return Action{Type: ActionFocusDown}
	case tcell.KeyLeft:
		if mod&(tcell.ModShift|tcell.ModAlt|tcell.ModCtrl) != 0 {
			return Action{Type: ActionResizeLeft}
		}
		return Action{Type: ActionFocusLeft}
	case tcell.KeyRight:
		if mod&(tcell.ModShift|tcell.ModAlt|tcell.ModCtrl) != 0 {
			return Action{Type: ActionResizeRight}
		}
		return Action{Type: ActionFocusRight}
	case tcell.KeyEscape:
		return Action{Type: ActionNone}
	case tcell.KeyRune:
		s := ev.Str()
		if h.bindings != nil {
			if act, ok := h.bindings[s]; ok {
				if act == ActionEnterCopyMode {
					h.mode = ModeCopy
				}
				return Action{Type: act}
			}
		}
		if len(s) != 1 {
			return Action{Type: ActionNone}
		}
		ch := s[0]
		if ch >= '0' && ch <= '9' {
			return Action{Type: ActionSelectWindow, Index: int(ch - '0')}
		}
		switch ch {
		case '%':
			return Action{Type: ActionSplitVertical}
		case '"':
			return Action{Type: ActionSplitHorizontal}
		case '[':
			h.mode = ModeCopy
			return Action{Type: ActionEnterCopyMode}
		case 'x':
			return Action{Type: ActionKillPaneRequest}
		case 'z':
			return Action{Type: ActionToggleZoom}
		case 'c':
			return Action{Type: ActionNewWindow}
		case 'C':
			return Action{Type: ActionNewSessionStart}
		case 'n':
			return Action{Type: ActionNextWindow}
		case 'p':
			return Action{Type: ActionPrevWindow}
		case '(':
			return Action{Type: ActionPrevSession}
		case ')':
			return Action{Type: ActionNextSession}
		case '$':
			return Action{Type: ActionRenameSessionStart}
		case ',':
			return Action{Type: ActionRenameWindowStart}
		case 's':
			return Action{Type: ActionOpenSessionPicker}
		case 'w':
			return Action{Type: ActionOpenWindowPicker}
		case 'd':
			return Action{Type: ActionDetach}
		case 'H':
			return Action{Type: ActionResizeLeft}
		case 'J':
			return Action{Type: ActionResizeDown}
		case 'K':
			return Action{Type: ActionResizeUp}
		case 'L':
			return Action{Type: ActionResizeRight}
		default:
			return Action{Type: ActionNone}
		}
	default:
		return Action{Type: ActionNone}
	}
}
