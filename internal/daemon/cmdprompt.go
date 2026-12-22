package daemon

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NikwaF/gomux/internal/config"
	"github.com/NikwaF/gomux/internal/input"
	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/protocol"
)

const (
	maxCommandPromptRunes = 256
	maxCommandHistory     = 50
)

var promptCommands = []string{
	"bind",
	"choose-session",
	"choose-tree",
	"clear-history",
	"copy-mode",
	"detach",
	"kill-pane",
	"kill-server",
	"kill-session",
	"kill-window",
	"new-session",
	"new-window",
	"next-window",
	"previous-window",
	"rename-session",
	"rename-window",
	"resize-pane",
	"select-window",
	"send-keys",
	"set",
	"show-options",
	"source-file",
	"split-window",
	"switch-client",
	"unbind",
}

type cmdExecResult struct {
	nextMS     *managedSession
	detach     bool
	closed     bool
	openPicker string
}

func (s *Server) configSnapshot() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Clone()
}

// sourceFile loads directives from path (defaulting to ~/.gomux.conf / $GOMUX_CONFIG)
// onto a snapshot of the live config and applies them to the daemon and every active session.
// File I/O happens completely outside all mutexes.
func (s *Server) sourceFile(path string) (string, error) {
	resolved := strings.TrimSpace(path)
	if resolved == "" {
		resolved = config.DefaultPath()
	} else {
		resolved = config.ExpandPath(resolved)
	}
	cfg := s.configSnapshot()
	if err := config.LoadInto(resolved, &cfg); err != nil {
		return resolved, err
	}
	s.applyConfig(cfg)
	return resolved, nil
}

// applyConfig atomically updates s.cfg and propagates every setting live to all
// sessions and attached clients, strictly obeying Server.mu -> managedSession.mu order.
func (s *Server) applyConfig(newCfg config.Config) {
	type mouseUpdate struct {
		client *clientConn
		enable bool
	}

	s.mu.Lock()
	s.cfg = newCfg.Clone()
	sessions := make([]*managedSession, 0, len(s.sessions))
	for _, ms := range s.sessions {
		sessions = append(sessions, ms)
	}

	var mouseUpdates []mouseUpdate
	for _, ms := range sessions {
		ms.mu.Lock()
		if !ms.closed {
			prevStatus := ms.cfg.StatusEnabled
			prevMouse := ms.cfg.Mouse
			ms.cfg = newCfg.Clone()
			if ms.sess != nil {
				ms.sess.SetDefaultShell(newCfg.DefaultShell)
				if newCfg.HistoryLimit > 0 {
					ms.sess.SetHistoryLimit(newCfg.HistoryLimit)
				}
				if prevStatus != newCfg.StatusEnabled {
					ms.sess.ResizeAll(ms.paneAreaLocked())
				}
			}
			for c := range ms.clients {
				if c.handler != nil {
					c.handler.SetPrefix(newCfg.PrefixRune)
					c.handler.SetBindings(newCfg.Bindings)
				}
				c.lastGrid = nil
				if prevMouse != newCfg.Mouse {
					mouseUpdates = append(mouseUpdates, mouseUpdate{client: c, enable: newCfg.Mouse})
				}
			}
			ms.markDirty()
		}
		ms.mu.Unlock()
	}
	s.mu.Unlock()

	for _, mu := range mouseUpdates {
		var b byte
		if mu.enable {
			b = 1
		}
		_ = mu.client.send(protocol.MsgSetMouse, []byte{b})
	}
	now := time.Now()
	for _, ms := range sessions {
		s.flushSession(ms, now)
	}
}

func (s *Server) applyOptionLive(opt, val string) error {
	cfg := s.configSnapshot()
	if err := config.ApplyOptionStrict(&cfg, opt, val); err != nil {
		return err
	}
	s.applyConfig(cfg)
	return nil
}

func (s *Server) applyBindLive(key, cmd string) {
	cfg := s.configSnapshot()
	cfg.Bindings[key] = cmd
	s.applyConfig(cfg)
}

func (s *Server) applyUnbindLive(key string) {
	cfg := s.configSnapshot()
	delete(cfg.Bindings, key)
	s.applyConfig(cfg)
}

func recordCommandHistoryLocked(cc *clientConn, cmd string) {
	if cmd == "" {
		return
	}
	if n := len(cc.cmdHist); n > 0 && cc.cmdHist[n-1] == cmd {
		cc.cmdHistIdx = n
		return
	}
	cc.cmdHist = append(cc.cmdHist, cmd)
	if len(cc.cmdHist) > maxCommandHistory {
		cc.cmdHist = cc.cmdHist[len(cc.cmdHist)-maxCommandHistory:]
	}
	cc.cmdHistIdx = len(cc.cmdHist)
}

func completeCommandInput(buf string) string {
	if buf == "" {
		return buf
	}
	// Completing first token (command verb).
	if !strings.ContainsAny(buf, " \t") {
		matches := prefixMatches(promptCommands, buf)
		if len(matches) == 1 {
			return matches[0] + " "
		}
		if len(matches) > 1 {
			return longestCommonPrefix(matches)
		}
		return buf
	}

	// Completing option name after `set [-g]` or `show-options`.
	trimmedLeft := strings.TrimLeft(buf, " \t")
	trailingSpace := strings.HasSuffix(buf, " ") || strings.HasSuffix(buf, "\t")
	if trailingSpace {
		return buf
	}
	fields := strings.Fields(trimmedLeft)
	if len(fields) < 2 {
		return buf
	}
	verb := fields[0]
	optPos := 1
	if (verb == "set" || verb == "set-option") && len(fields) >= 2 && strings.HasPrefix(fields[1], "-") {
		optPos = 2
	}
	if (verb == "set" || verb == "set-option" || verb == "show" || verb == "show-options") && len(fields)-1 == optPos {
		partial := fields[optPos]
		matches := prefixMatches(config.OptionNames(), partial)
		if len(matches) == 0 {
			return buf
		}
		prefix := buf[:len(buf)-len(partial)]
		if len(matches) == 1 {
			suffix := ""
			if verb == "set" || verb == "set-option" {
				suffix = " "
			}
			return prefix + matches[0] + suffix
		}
		return prefix + longestCommonPrefix(matches)
	}
	return buf
}

func prefixMatches(candidates []string, prefix string) []string {
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func longestCommonPrefix(items []string) string {
	if len(items) == 0 {
		return ""
	}
	lcp := items[0]
	for _, s := range items[1:] {
		n := min(len(lcp), len(s))
		i := 0
		for i < n && lcp[i] == s[i] {
			i++
		}
		lcp = lcp[:i]
	}
	return lcp
}

func formatOptionValue(cfg config.Config, opt string) (string, bool) {
	switch opt {
	case "prefix":
		return fmt.Sprintf("prefix C-%c", cfg.PrefixRune), true
	case "mouse":
		return fmt.Sprintf("mouse %v", cfg.Mouse), true
	case "base-index":
		return fmt.Sprintf("base-index %d", cfg.BaseIndex), true
	case "status":
		return fmt.Sprintf("status %v", cfg.StatusEnabled), true
	case "status-bg":
		return fmt.Sprintf("status-bg %s", config.FormatColor(cfg.StatusBg)), true
	case "status-fg":
		return fmt.Sprintf("status-fg %s", config.FormatColor(cfg.StatusFg)), true
	case "active-border", "pane-active-border-fg":
		return fmt.Sprintf("active-border %s", config.FormatColor(cfg.ActiveBorder)), true
	case "passive-border", "pane-border-fg":
		return fmt.Sprintf("passive-border %s", config.FormatColor(cfg.PassiveBorder)), true
	case "resize-step":
		return fmt.Sprintf("resize-step %d", cfg.ResizeStep), true
	case "history-limit", "scrollback-lines":
		return fmt.Sprintf("history-limit %d", cfg.HistoryLimit), true
	case "default-shell":
		if cfg.DefaultShell == "" {
			return "default-shell (system default)", true
		}
		return fmt.Sprintf("default-shell %s", cfg.DefaultShell), true
	default:
		return "", false
	}
}

// executeCommand executes a tmux-style command entered via `Ctrl+B :` or custom `bind`.
// MUST be called with NO locks held (neither s.mu nor ms.mu).
func (s *Server) executeCommand(curMS *managedSession, cc *clientConn, raw string) cmdExecResult {
	fields := config.SplitFields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return cmdExecResult{}
	}

	setNotice := func(ms *managedSession, msg string) {
		if ms == nil {
			return
		}
		ms.mu.Lock()
		if !ms.closed {
			cc.setNoticeLocked(msg, ms)
		}
		ms.mu.Unlock()
	}

	verb := fields[0]
	args := fields[1:]

	switch verb {
	case "source-file", "source":
		path := strings.Join(args, " ")
		if path != "" {
			expanded := config.ExpandPath(path)
			if !filepath.IsAbs(expanded) {
				curMS.mu.Lock()
				if !curMS.closed {
					if ap := curMS.sess.ActivePane(); ap != nil {
						if cwd := ap.CWD(); cwd != "" {
							expanded = filepath.Join(cwd, expanded)
						}
					}
				}
				curMS.mu.Unlock()
			}
			path = expanded
		}
		resolved, err := s.sourceFile(path)
		if err != nil {
			setNotice(curMS, err.Error())
		} else {
			setNotice(curMS, fmt.Sprintf("sourced %s", resolved))
		}

	case "set", "set-option":
		idx := 0
		for idx < len(args) && strings.HasPrefix(args[idx], "-") {
			idx++
		}
		if idx+1 >= len(args) {
			setNotice(curMS, "usage: set [-g] <option> <value>")
			return cmdExecResult{}
		}
		opt := args[idx]
		val := strings.Join(args[idx+1:], " ")
		if err := s.applyOptionLive(opt, val); err != nil {
			setNotice(curMS, err.Error())
		} else {
			setNotice(curMS, fmt.Sprintf("set %s %s", opt, val))
		}

	case "show-options", "show":
		cfg := s.configSnapshot()
		idx := 0
		for idx < len(args) && strings.HasPrefix(args[idx], "-") {
			idx++
		}
		if idx < len(args) {
			if txt, ok := formatOptionValue(cfg, args[idx]); ok {
				setNotice(curMS, txt)
			} else {
				setNotice(curMS, fmt.Sprintf("unknown option: %s", args[idx]))
			}
			return cmdExecResult{}
		}
		setNotice(curMS, fmt.Sprintf("prefix=C-%c mouse=%v base=%d step=%d hist=%d bg=%s",
			cfg.PrefixRune, cfg.Mouse, cfg.BaseIndex, cfg.ResizeStep, cfg.HistoryLimit, config.FormatColor(cfg.StatusBg)))

	case "bind", "bind-key":
		if len(args) < 2 {
			setNotice(curMS, "usage: bind <key> <command>")
			return cmdExecResult{}
		}
		key := args[0]
		cmd := strings.Join(args[1:], " ")
		s.applyBindLive(key, cmd)
		setNotice(curMS, fmt.Sprintf("bound %s -> %s", key, cmd))

	case "unbind", "unbind-key":
		if len(args) < 1 {
			setNotice(curMS, "usage: unbind <key>")
			return cmdExecResult{}
		}
		s.applyUnbindLive(args[0])
		setNotice(curMS, fmt.Sprintf("unbound %s", args[0]))

	case "new-session", "new":
		name := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "-s" && i+1 < len(args) {
				name = args[i+1]
				i++
			} else if !strings.HasPrefix(args[i], "-") && name == "" {
				name = args[i]
			}
		}
		nextMS, err := s.createAndSwitchSession(curMS, cc, name)
		if err != nil {
			setNotice(curMS, err.Error())
			return cmdExecResult{}
		}
		return cmdExecResult{nextMS: nextMS}

	case "rename-session", "rename":
		targetName := ""
		var positional []string
		for i := 0; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) {
				targetName = args[i+1]
				i++
			} else if !strings.HasPrefix(args[i], "-") {
				positional = append(positional, args[i])
			}
		}
		if len(positional) == 0 {
			setNotice(curMS, "usage: rename-session [-t <old>] <new>")
			return cmdExecResult{}
		}
		targetMS := curMS
		if targetName != "" {
			var err error
			targetMS, err = s.findSession(targetName)
			if err != nil {
				setNotice(curMS, err.Error())
				return cmdExecResult{}
			}
		}
		if err := s.renameSession(targetMS, positional[0]); err != nil {
			setNotice(curMS, err.Error())
		}

	case "kill-session":
		targetName := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) {
				targetName = args[i+1]
				i++
			} else if !strings.HasPrefix(args[i], "-") && targetName == "" {
				targetName = args[i]
			}
		}
		curMS.mu.Lock()
		curName := curMS.name
		curMS.mu.Unlock()
		if targetName == "" || targetName == curName {
			s.removeAndCloseSession(curMS, protocol.MsgSessionClosed)
			return cmdExecResult{closed: true}
		}
		if err := s.killSession(targetName); err != nil {
			setNotice(curMS, err.Error())
		} else {
			setNotice(curMS, fmt.Sprintf("killed session: %s", targetName))
		}

	case "new-window", "neww":
		winName := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "-n" && i+1 < len(args) {
				winName = args[i+1]
				i++
			}
		}
		curMS.mu.Lock()
		if !curMS.closed {
			w, err := curMS.sess.NewWindow(curMS.paneAreaLocked(), "")
			if err != nil {
				cc.setNoticeLocked(err.Error(), curMS)
			} else {
				if winName != "" {
					if utf8.RuneCountInString(winName) > maxWindowNameRunes {
						winName = string([]rune(winName)[:maxWindowNameRunes])
					}
					w.Name = winName
				}
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()

	case "rename-window", "renamew":
		if len(args) == 0 {
			setNotice(curMS, "usage: rename-window <name>")
			return cmdExecResult{}
		}
		val := strings.TrimSpace(strings.Join(args, " "))
		if utf8.RuneCountInString(val) > maxWindowNameRunes {
			val = string([]rune(val)[:maxWindowNameRunes])
		}
		curMS.mu.Lock()
		if !curMS.closed {
			if w := curMS.sess.ActiveWindow(); w != nil && val != "" {
				w.Name = val
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()

	case "split-window", "splitw":
		axis := layout.SplitHorizontal // tmux default: -v (top/bottom)
		for _, a := range args {
			switch a {
			case "-h":
				axis = layout.SplitVertical
			case "-v":
				axis = layout.SplitHorizontal
			}
		}
		curMS.mu.Lock()
		if !curMS.closed {
			if _, err := curMS.sess.SplitActive(axis, curMS.paneAreaLocked()); err != nil {
				cc.setNoticeLocked(err.Error(), curMS)
			} else {
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()

	case "kill-pane", "killp":
		var empty bool
		curMS.mu.Lock()
		if !curMS.closed {
			if ap := curMS.sess.ActivePane(); ap != nil {
				empty, _ = curMS.sess.RemovePane(ap.ID, curMS.paneAreaLocked())
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()
		if empty {
			s.removeAndCloseSession(curMS, protocol.MsgSessionClosed)
			return cmdExecResult{closed: true}
		}

	case "kill-window", "killw":
		var empty bool
		curMS.mu.Lock()
		if !curMS.closed {
			empty = curMS.sess.RemoveActiveWindow(curMS.paneAreaLocked())
			curMS.markDirty()
		}
		curMS.mu.Unlock()
		if empty {
			s.removeAndCloseSession(curMS, protocol.MsgSessionClosed)
			return cmdExecResult{closed: true}
		}

	case "kill-server":
		go s.Shutdown()
		return cmdExecResult{closed: true}

	case "detach", "detach-client":
		return cmdExecResult{detach: true}

	case "next-window", "next":
		curMS.mu.Lock()
		atEdge := !curMS.closed && len(curMS.sess.Windows) > 0 && curMS.sess.Active == len(curMS.sess.Windows)-1
		if !curMS.closed && !atEdge {
			curMS.sess.NextWindow(curMS.paneAreaLocked())
			curMS.markDirty()
		}
		curMS.mu.Unlock()
		if atEdge {
			nextMS := s.switchClientSession(curMS, cc, switchTarget{sessionOffset: 1, pickFirstWin: true})
			return cmdExecResult{nextMS: nextMS}
		}

	case "previous-window", "prev-window", "prev":
		curMS.mu.Lock()
		atEdge := !curMS.closed && len(curMS.sess.Windows) > 0 && curMS.sess.Active == 0
		if !curMS.closed && !atEdge {
			curMS.sess.PrevWindow(curMS.paneAreaLocked())
			curMS.markDirty()
		}
		curMS.mu.Unlock()
		if atEdge {
			nextMS := s.switchClientSession(curMS, cc, switchTarget{sessionOffset: -1, pickLastWin: true})
			return cmdExecResult{nextMS: nextMS}
		}

	case "select-window", "selectw":
		idxStr := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) {
				idxStr = strings.TrimPrefix(args[i+1], ":")
				i++
			} else if !strings.HasPrefix(args[i], "-") && idxStr == "" {
				idxStr = strings.TrimPrefix(args[i], ":")
			}
		}
		idx, err := strconv.Atoi(idxStr)
		if err != nil {
			setNotice(curMS, "usage: select-window -t <index>")
			return cmdExecResult{}
		}
		curMS.mu.Lock()
		if !curMS.closed {
			if !curMS.sess.SelectWindow(idx-curMS.cfg.BaseIndex, curMS.paneAreaLocked()) {
				cc.setNoticeLocked(fmt.Sprintf("can't find window: %d", idx), curMS)
			} else {
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()

	case "switch-client", "switchc":
		target := ""
		for i := 0; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) {
				target = args[i+1]
				i++
			} else if !strings.HasPrefix(args[i], "-") && target == "" {
				target = args[i]
			}
		}
		if target == "" {
			setNotice(curMS, "usage: switch-client -t <session>")
			return cmdExecResult{}
		}
		if _, err := s.findSession(target); err != nil {
			setNotice(curMS, err.Error())
			return cmdExecResult{}
		}
		nextMS := s.switchClientSession(curMS, cc, switchTarget{sessionName: target, windowIdx: -1})
		return cmdExecResult{nextMS: nextMS}

	case "resize-pane", "zoom":
		isZoom := verb == "zoom"
		for _, a := range args {
			if a == "-Z" {
				isZoom = true
			}
		}
		if isZoom {
			curMS.mu.Lock()
			if !curMS.closed {
				curMS.sess.ToggleZoom(curMS.paneAreaLocked())
				curMS.markDirty()
			}
			curMS.mu.Unlock()
		} else {
			setNotice(curMS, "usage: resize-pane -Z")
		}

	case "copy-mode":
		curMS.mu.Lock()
		if !curMS.closed {
			if ap := curMS.sess.ActivePane(); ap != nil {
				cur := ap.VT().Cursor()
				cc.copyMode = &copyState{paneID: ap.ID, cursorX: cur.X, cursorY: cur.Y}
				cc.handler.EnterCopyMode()
				curMS.markDirty()
			}
		}
		curMS.mu.Unlock()

	case "choose-session":
		return cmdExecResult{openPicker: "session"}

	case "choose-tree", "choose-window":
		return cmdExecResult{openPicker: "window"}

	case "send-keys":
		target := ""
		var keys []string
		for i := 0; i < len(args); i++ {
			if args[i] == "-t" && i+1 < len(args) && len(keys) == 0 {
				target = args[i+1]
				i++
			} else {
				keys = append(keys, args[i])
			}
		}
		if len(keys) == 0 {
			setNotice(curMS, "usage: send-keys [-t <session>] <keys...>")
			return cmdExecResult{}
		}
		targetMS := curMS
		if target != "" {
			var err error
			targetMS, err = s.findSession(target)
			if err != nil {
				setNotice(curMS, err.Error())
				return cmdExecResult{}
			}
		}
		if err := s.sendKeysToSession(targetMS, keys); err != nil {
			setNotice(curMS, err.Error())
		}

	case "clear-history":
		curMS.mu.Lock()
		if !curMS.closed {
			if ap := curMS.sess.ActivePane(); ap != nil {
				ap.VT().ClearScrollback()
				cc.setNoticeLocked("scrollback history cleared", curMS)
			}
		}
		curMS.mu.Unlock()

	default:
		setNotice(curMS, fmt.Sprintf("unknown command: %s", verb))
	}

	return cmdExecResult{}
}

// handleCommandPromptKeyLocked updates per-client command prompt buffer/history under ms.mu.
func handleCommandPromptKeyLocked(ms *managedSession, cc *clientConn, act input.Action) keyResult {
	switch act.Type {
	case input.ActionPromptRune:
		if utf8.RuneCountInString(cc.cmdBuf)+utf8.RuneCountInString(act.Text) <= maxCommandPromptRunes {
			cc.cmdBuf += act.Text
		}
		ms.markDirty()

	case input.ActionPromptBackspace:
		if cc.cmdBuf != "" {
			_, size := utf8.DecodeLastRuneInString(cc.cmdBuf)
			cc.cmdBuf = cc.cmdBuf[:len(cc.cmdBuf)-size]
		}
		ms.markDirty()

	case input.ActionPromptClear:
		cc.cmdBuf = ""
		ms.markDirty()

	case input.ActionPromptCancel:
		cc.cmdBuf = ""
		cc.cmdDraft = ""
		ms.markDirty()

	case input.ActionPromptCommit:
		cmd := strings.TrimSpace(cc.cmdBuf)
		cc.cmdBuf = ""
		cc.cmdDraft = ""
		if cmd != "" {
			recordCommandHistoryLocked(cc, cmd)
			ms.markDirty()
			return keyResult{execCommand: &cmd}
		}
		ms.markDirty()

	case input.ActionCommandHistoryPrev:
		if len(cc.cmdHist) > 0 {
			if cc.cmdHistIdx == len(cc.cmdHist) {
				cc.cmdDraft = cc.cmdBuf
			}
			if cc.cmdHistIdx > 0 {
				cc.cmdHistIdx--
				cc.cmdBuf = cc.cmdHist[cc.cmdHistIdx]
			}
		}
		ms.markDirty()

	case input.ActionCommandHistoryNext:
		if cc.cmdHistIdx < len(cc.cmdHist) {
			cc.cmdHistIdx++
			if cc.cmdHistIdx == len(cc.cmdHist) {
				cc.cmdBuf = cc.cmdDraft
			} else {
				cc.cmdBuf = cc.cmdHist[cc.cmdHistIdx]
			}
		}
		ms.markDirty()

	case input.ActionCommandComplete:
		cc.cmdBuf = completeCommandInput(cc.cmdBuf)
		ms.markDirty()
	}
	return keyResult{}
}
