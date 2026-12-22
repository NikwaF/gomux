package input

import (
	"strings"

	"github.com/gdamore/tcell/v3"
)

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
	ModeCopySearch
	ModeCommandPrompt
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
	ActionCopyMove           // Index: 0=up,1=down,2=left,3=right; Count>=1
	ActionCopyPageUp         // Ctrl+U / PgUp (half page); Count>=1
	ActionCopyPageDown       // Ctrl+D / PgDn (half page); Count>=1
	ActionCopyFullPageUp     // Ctrl+B (full page); Count>=1
	ActionCopyFullPageDown   // Ctrl+F (full page); Count>=1
	ActionCopyScrollUp       // Ctrl+Y (viewport up); Count>=1
	ActionCopyScrollDown     // Ctrl+E (viewport down); Count>=1
	ActionCopyTop            // g / Home
	ActionCopyBottom         // G / End (Count>0 => goto 1-indexed virtual line)
	ActionCopyLineStart      // 0
	ActionCopyFirstNonBlank  // ^ / _
	ActionCopyLineEnd        // $; Count>=1
	ActionCopyWordForward    // Index: 0=w, 1=W; Count>=1
	ActionCopyWordBackward   // Index: 0=b, 1=B; Count>=1
	ActionCopyWordEnd        // Index: 0=e, 1=E; Count>=1
	ActionCopyViewportTop    // H (Count>0 => offset from top)
	ActionCopyViewportMid    // M
	ActionCopyViewportBottom // L (Count>0 => offset from bottom)
	ActionCopyFindChar       // Index: 0=f,1=F,2=t,3=T; Text=char; Count>=1
	ActionCopyRepeatFind     // Index: 0=;, 1=,; Count>=1
	ActionCopyMatchBracket   // %
	ActionCopyViewCenter     // zz
	ActionCopyViewTop        // zt
	ActionCopyViewBottom     // zb
	ActionCopyToggleSelect   // Index: 0=char-wise (v/Space), 1=line-wise (V)
	ActionCopySwapAnchor     // o
	ActionCopyYank           // Index: 0=normal (y/Enter), 1=force line-wise (Y)
	ActionCopyExit           // Index: 0=hard exit (q), 1=soft escape (Esc clears selection first)
	ActionCopySearchStart    // Index: 0=/ forward, 1=? backward
	ActionCopySearchNext     // Index: 0=n same dir, 1=N opposite dir; Count>=1
	ActionCopySearchWord     // Index: 0=* forward, 1=# backward; Count>=1
	ActionCopyClearSearch    // Ctrl+L
	ActionCommandPromptStart // Ctrl+B :
	ActionCommandHistoryPrev // Up / Ctrl+P in ModeCommandPrompt
	ActionCommandHistoryNext // Down / Ctrl+N in ModeCommandPrompt
	ActionCommandComplete    // Tab in ModeCommandPrompt
	ActionExecCommand        // Custom bind executing a tmux-style command (Text=cmd)
)

// Action describes what the UI/session controller should perform for a key event.
type Action struct {
	Type  ActionType
	Index int    // used by ActionSelectWindow (0-9), ActionPickerMove (-1/+1), ActionPickerJump (0-9), copy sub-modes
	Count int    // repeat count for vim copy-mode motions
	Text  string // used by ActionPromptRune and ActionCopyFindChar
}

type bindAction struct {
	action ActionType
	text   string
}

// Handler implements the prefix key state machine.
// ModePrefix intentionally has no timeout: Esc or any unknown key cancels back to ModeNormal.
type Handler struct {
	mode        Mode
	prefixRune  rune
	bindings    map[string]bindAction
	copyCount   int
	copyPending byte // 0, 'f', 'F', 't', 'T', 'z'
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
	m := make(map[string]bindAction, len(raw))
	for key, cmd := range raw {
		if ba, ok := parseBindCommand(cmd); ok {
			m[key] = ba
		}
	}
	h.bindings = m
}

func parseBindCommand(cmd string) (bindAction, bool) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return bindAction{}, false
	}
	switch cmd {
	case "split-window -h", "split-h":
		return bindAction{action: ActionSplitVertical}, true
	case "split-window -v", "split-v":
		return bindAction{action: ActionSplitHorizontal}, true
	case "new-window", "neww":
		return bindAction{action: ActionNewWindow}, true
	case "new-session", "new":
		return bindAction{action: ActionNewSessionStart}, true
	case "kill-pane", "killp":
		return bindAction{action: ActionKillPaneRequest}, true
	case "detach", "detach-client":
		return bindAction{action: ActionDetach}, true
	case "choose-session":
		return bindAction{action: ActionOpenSessionPicker}, true
	case "choose-tree", "choose-window":
		return bindAction{action: ActionOpenWindowPicker}, true
	case "resize-pane -Z", "zoom":
		return bindAction{action: ActionToggleZoom}, true
	case "copy-mode":
		return bindAction{action: ActionEnterCopyMode}, true
	case "next-window", "next":
		return bindAction{action: ActionNextWindow}, true
	case "previous-window", "prev-window", "prev":
		return bindAction{action: ActionPrevWindow}, true
	case "command-prompt":
		return bindAction{action: ActionCommandPromptStart}, true
	}

	// Support parameterized / general tmux commands in bind (e.g. `bind r source-file ~/.gomux.conf`).
	verb := cmd
	if idx := strings.IndexAny(cmd, " \t"); idx >= 0 {
		verb = cmd[:idx]
	}
	switch verb {
	case "source-file", "source",
		"set", "set-option",
		"show", "show-options",
		"bind", "bind-key",
		"unbind", "unbind-key",
		"new", "new-session",
		"rename", "rename-session",
		"kill-session",
		"neww", "new-window",
		"renamew", "rename-window",
		"killw", "kill-window",
		"splitw", "split-window",
		"selectw", "select-window",
		"switchc", "switch-client",
		"send-keys",
		"clear-history",
		"kill-server":
		return bindAction{action: ActionExecCommand, text: cmd}, true
	default:
		return bindAction{}, false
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
	h.resetCopyPending()
}

// EnterCopySearch transitions into copy-mode search prompt (/ or ?).
func (h *Handler) EnterCopySearch() {
	h.mode = ModeCopySearch
	h.resetCopyPending()
}

// EnterCommandPrompt transitions into the tmux-style `:` command prompt.
func (h *Handler) EnterCommandPrompt() {
	h.mode = ModeCommandPrompt
	h.resetCopyPending()
}

// CopyPending returns a short display string for pending vim count/operator keys (e.g. "12", "f", "3t", "z").
func (h *Handler) CopyPending() string {
	if h.copyCount == 0 && h.copyPending == 0 {
		return ""
	}
	var buf [16]byte
	n := 0
	if h.copyCount > 0 {
		// Format integer without strconv import.
		var digits [12]byte
		d := 0
		v := h.copyCount
		for v > 0 && d < len(digits) {
			digits[d] = byte('0' + v%10)
			v /= 10
			d++
		}
		for i := d - 1; i >= 0; i-- {
			buf[n] = digits[i]
			n++
		}
	}
	if h.copyPending != 0 {
		buf[n] = h.copyPending
		n++
	}
	return string(buf[:n])
}

func (h *Handler) resetCopyPending() {
	h.copyCount = 0
	h.copyPending = 0
}

func (h *Handler) consumeCopyCount() int {
	c := h.copyCount
	h.copyCount = 0
	if c < 1 {
		return 1
	}
	return c
}

func (h *Handler) consumeRawCopyCount() int {
	c := h.copyCount
	h.copyCount = 0
	return c
}

// Reset returns the handler to ModeNormal.
func (h *Handler) Reset() {
	h.mode = ModeNormal
	h.resetCopyPending()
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

	case ModeCopySearch:
		return h.handleCopySearchKey(ev)

	case ModeCommandPrompt:
		return h.handleCommandPromptKey(ev)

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

func (h *Handler) handleCommandPromptKey(ev *tcell.EventKey) Action {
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
	case tcell.KeyUp, tcell.KeyCtrlP:
		return Action{Type: ActionCommandHistoryPrev}
	case tcell.KeyDown, tcell.KeyCtrlN:
		return Action{Type: ActionCommandHistoryNext}
	case tcell.KeyTab:
		return Action{Type: ActionCommandComplete}
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			switch ev.Str() {
			case "u", "U":
				return Action{Type: ActionPromptClear}
			case "p", "P":
				return Action{Type: ActionCommandHistoryPrev}
			case "n", "N":
				return Action{Type: ActionCommandHistoryNext}
			}
			return Action{Type: ActionNone}
		}
		if ev.Str() != "" {
			return Action{Type: ActionPromptRune, Text: ev.Str()}
		}
	}
	return Action{Type: ActionNone}
}

func (h *Handler) handleCopySearchKey(ev *tcell.EventKey) Action {
	switch ev.Key() {
	case tcell.KeyEscape:
		h.mode = ModeCopy
		return Action{Type: ActionPromptCancel}
	case tcell.KeyEnter:
		h.mode = ModeCopy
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

func (h *Handler) handleCopyKey(ev *tcell.EventKey) Action {
	// Resolve pending 2-key sequences (f/F/t/T + char, z + z/t/b).
	if h.copyPending != 0 {
		pending := h.copyPending
		h.copyPending = 0
		if ev.Key() == tcell.KeyEscape {
			h.copyCount = 0
			return Action{Type: ActionNone}
		}
		if pending == 'z' {
			h.copyCount = 0
			if ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl == 0 {
				switch ev.Str() {
				case "z":
					return Action{Type: ActionCopyViewCenter}
				case "t":
					return Action{Type: ActionCopyViewTop}
				case "b":
					return Action{Type: ActionCopyViewBottom}
				}
			}
			return Action{Type: ActionNone}
		}
		// f / F / t / T target character.
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl == 0 && ev.Str() != "" {
			cnt := h.consumeCopyCount()
			var idx int
			switch pending {
			case 'f':
				idx = 0
			case 'F':
				idx = 1
			case 't':
				idx = 2
			case 'T':
				idx = 3
			}
			return Action{Type: ActionCopyFindChar, Index: idx, Count: cnt, Text: ev.Str()}
		}
		h.copyCount = 0
		return Action{Type: ActionNone}
	}

	switch ev.Key() {
	case tcell.KeyEscape:
		if h.copyCount > 0 {
			h.copyCount = 0
			return Action{Type: ActionNone}
		}
		h.resetCopyPending()
		h.mode = ModeNormal
		return Action{Type: ActionCopyExit, Index: 1}
	case tcell.KeyUp:
		return Action{Type: ActionCopyMove, Index: 0, Count: h.consumeCopyCount()}
	case tcell.KeyDown, tcell.KeyCtrlJ:
		return Action{Type: ActionCopyMove, Index: 1, Count: h.consumeCopyCount()}
	case tcell.KeyLeft, tcell.KeyBackspace, tcell.KeyBackspace2:
		return Action{Type: ActionCopyMove, Index: 2, Count: h.consumeCopyCount()}
	case tcell.KeyRight:
		return Action{Type: ActionCopyMove, Index: 3, Count: h.consumeCopyCount()}
	case tcell.KeyPgUp, tcell.KeyCtrlU:
		return Action{Type: ActionCopyPageUp, Count: h.consumeCopyCount()}
	case tcell.KeyPgDn, tcell.KeyCtrlD:
		return Action{Type: ActionCopyPageDown, Count: h.consumeCopyCount()}
	case tcell.KeyCtrlB:
		return Action{Type: ActionCopyFullPageUp, Count: h.consumeCopyCount()}
	case tcell.KeyCtrlF:
		return Action{Type: ActionCopyFullPageDown, Count: h.consumeCopyCount()}
	case tcell.KeyCtrlY:
		return Action{Type: ActionCopyScrollUp, Count: h.consumeCopyCount()}
	case tcell.KeyCtrlE:
		return Action{Type: ActionCopyScrollDown, Count: h.consumeCopyCount()}
	case tcell.KeyCtrlL:
		h.copyCount = 0
		return Action{Type: ActionCopyClearSearch}
	case tcell.KeyHome:
		h.copyCount = 0
		return Action{Type: ActionCopyTop}
	case tcell.KeyEnd:
		return Action{Type: ActionCopyBottom, Count: h.consumeRawCopyCount()}
	case tcell.KeyEnter:
		h.resetCopyPending()
		h.mode = ModeNormal
		return Action{Type: ActionCopyYank}
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			switch ev.Str() {
			case "u", "U":
				return Action{Type: ActionCopyPageUp, Count: h.consumeCopyCount()}
			case "d", "D":
				return Action{Type: ActionCopyPageDown, Count: h.consumeCopyCount()}
			case "b", "B":
				return Action{Type: ActionCopyFullPageUp, Count: h.consumeCopyCount()}
			case "f", "F":
				return Action{Type: ActionCopyFullPageDown, Count: h.consumeCopyCount()}
			case "y", "Y":
				return Action{Type: ActionCopyScrollUp, Count: h.consumeCopyCount()}
			case "e", "E":
				return Action{Type: ActionCopyScrollDown, Count: h.consumeCopyCount()}
			case "j", "J":
				return Action{Type: ActionCopyMove, Index: 1, Count: h.consumeCopyCount()}
			case "l", "L":
				h.copyCount = 0
				return Action{Type: ActionCopyClearSearch}
			}
			h.copyCount = 0
			return Action{Type: ActionNone}
		}

		s := ev.Str()
		if len(s) == 1 {
			ch := s[0]
			if ch >= '1' && ch <= '9' {
				h.copyCount = min(99999, h.copyCount*10+int(ch-'0'))
				return Action{Type: ActionNone}
			}
			if ch == '0' {
				if h.copyCount > 0 {
					h.copyCount = min(99999, h.copyCount*10)
					return Action{Type: ActionNone}
				}
				return Action{Type: ActionCopyLineStart}
			}
		}

		switch s {
		case "q", "Q":
			h.resetCopyPending()
			h.mode = ModeNormal
			return Action{Type: ActionCopyExit}
		case "k":
			return Action{Type: ActionCopyMove, Index: 0, Count: h.consumeCopyCount()}
		case "j":
			return Action{Type: ActionCopyMove, Index: 1, Count: h.consumeCopyCount()}
		case "h":
			return Action{Type: ActionCopyMove, Index: 2, Count: h.consumeCopyCount()}
		case "l":
			return Action{Type: ActionCopyMove, Index: 3, Count: h.consumeCopyCount()}
		case "^", "_":
			h.copyCount = 0
			return Action{Type: ActionCopyFirstNonBlank}
		case "$":
			return Action{Type: ActionCopyLineEnd, Count: h.consumeCopyCount()}
		case "w":
			return Action{Type: ActionCopyWordForward, Index: 0, Count: h.consumeCopyCount()}
		case "W":
			return Action{Type: ActionCopyWordForward, Index: 1, Count: h.consumeCopyCount()}
		case "b":
			return Action{Type: ActionCopyWordBackward, Index: 0, Count: h.consumeCopyCount()}
		case "B":
			return Action{Type: ActionCopyWordBackward, Index: 1, Count: h.consumeCopyCount()}
		case "e":
			return Action{Type: ActionCopyWordEnd, Index: 0, Count: h.consumeCopyCount()}
		case "E":
			return Action{Type: ActionCopyWordEnd, Index: 1, Count: h.consumeCopyCount()}
		case "g":
			h.copyCount = 0
			return Action{Type: ActionCopyTop}
		case "G":
			return Action{Type: ActionCopyBottom, Count: h.consumeRawCopyCount()}
		case "H":
			return Action{Type: ActionCopyViewportTop, Count: h.consumeRawCopyCount()}
		case "M":
			h.copyCount = 0
			return Action{Type: ActionCopyViewportMid}
		case "L":
			return Action{Type: ActionCopyViewportBottom, Count: h.consumeRawCopyCount()}
		case "f", "F", "t", "T":
			h.copyPending = s[0]
			return Action{Type: ActionNone}
		case ";":
			return Action{Type: ActionCopyRepeatFind, Index: 0, Count: h.consumeCopyCount()}
		case ",":
			return Action{Type: ActionCopyRepeatFind, Index: 1, Count: h.consumeCopyCount()}
		case "%":
			h.copyCount = 0
			return Action{Type: ActionCopyMatchBracket}
		case "z":
			h.copyPending = 'z'
			return Action{Type: ActionNone}
		case " ", "v":
			h.copyCount = 0
			return Action{Type: ActionCopyToggleSelect, Index: 0}
		case "V":
			h.copyCount = 0
			return Action{Type: ActionCopyToggleSelect, Index: 1}
		case "o":
			h.copyCount = 0
			return Action{Type: ActionCopySwapAnchor}
		case "y":
			h.resetCopyPending()
			h.mode = ModeNormal
			return Action{Type: ActionCopyYank, Index: 0}
		case "Y":
			h.resetCopyPending()
			h.mode = ModeNormal
			return Action{Type: ActionCopyYank, Index: 1}
		case "/":
			h.resetCopyPending()
			h.mode = ModeCopySearch
			return Action{Type: ActionCopySearchStart, Index: 0}
		case "?":
			h.resetCopyPending()
			h.mode = ModeCopySearch
			return Action{Type: ActionCopySearchStart, Index: 1}
		case "n":
			return Action{Type: ActionCopySearchNext, Index: 0, Count: h.consumeCopyCount()}
		case "N":
			return Action{Type: ActionCopySearchNext, Index: 1, Count: h.consumeCopyCount()}
		case "*":
			return Action{Type: ActionCopySearchWord, Index: 0, Count: h.consumeCopyCount()}
		case "#":
			return Action{Type: ActionCopySearchWord, Index: 1, Count: h.consumeCopyCount()}
		default:
			h.copyCount = 0
		}
	default:
		h.copyCount = 0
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
			if ba, ok := h.bindings[s]; ok {
				switch ba.action {
				case ActionEnterCopyMode:
					h.EnterCopyMode()
				case ActionCommandPromptStart:
					h.EnterCommandPrompt()
				}
				return Action{Type: ba.action, Text: ba.text}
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
		case ':':
			h.EnterCommandPrompt()
			return Action{Type: ActionCommandPromptStart}
		case '%':
			return Action{Type: ActionSplitVertical}
		case '"':
			return Action{Type: ActionSplitHorizontal}
		case '[':
			h.EnterCopyMode()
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
