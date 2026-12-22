package session

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/pane"
	gpty "github.com/NikwaF/gomux/internal/pty"
)

// Window holds a layout tree and the live panes belonging to one tab/window.
type Window struct {
	ID    int
	Name  string
	Tree  *layout.Tree
	Panes map[int]*pane.Pane
}

// ActivePane returns the focused pane in w, or nil if none exists.
func (w *Window) ActivePane() *pane.Pane {
	if w == nil || w.Tree == nil {
		return nil
	}
	return w.Panes[w.Tree.Active]
}

// Session manages multiple windows and pane lifecycle callbacks.
type Session struct {
	Name    string
	Windows []*Window
	Active  int

	onDirty      func()
	onPaneExit   func(paneID int)
	baseEnv      []string
	defaultShell string
	historyLimit int
	nextWinID    int
	nextPaneID   int
}

// SetDefaultShell overrides the shell binary used for newly created panes.
func (s *Session) SetDefaultShell(shell string) {
	s.defaultShell = shell
}

// SetHistoryLimit configures scrollback retention for panes created in this session.
func (s *Session) SetHistoryLimit(lines int) {
	s.historyLimit = lines
	for _, w := range s.Windows {
		for _, p := range w.Panes {
			p.VT().SetScrollbackSize(lines)
		}
	}
}

func (s *Session) shell() string {
	if s.defaultShell != "" {
		return s.defaultShell
	}
	return gpty.DefaultShell()
}

// New creates a Session with one initial window and pane sized to area.
func New(name string, area layout.Rect, baseEnv []string, onDirty func(), onPaneExit func(paneID int)) (*Session, error) {
	return NewWithDir(name, area, "", baseEnv, onDirty, onPaneExit)
}

// NewWithDir creates a Session whose initial pane starts in dir.
func NewWithDir(name string, area layout.Rect, dir string, baseEnv []string, onDirty func(), onPaneExit func(paneID int)) (*Session, error) {
	if area.W < 1 {
		area.W = 80
	}
	if area.H < 1 {
		area.H = 24
	}
	s := &Session{
		Name:       name,
		onDirty:    onDirty,
		onPaneExit: onPaneExit,
		baseEnv:    gpty.BuildEnv(baseEnv),
	}
	if _, err := s.NewWindow(area, dir); err != nil {
		return nil, err
	}
	return s, nil
}

// ActiveWindow returns the currently selected window, or nil if empty.
func (s *Session) ActiveWindow() *Window {
	if s == nil || len(s.Windows) == 0 || s.Active < 0 || s.Active >= len(s.Windows) {
		return nil
	}
	return s.Windows[s.Active]
}

// ActivePane returns the focused pane of the active window, or nil if none exists.
func (s *Session) ActivePane() *pane.Pane {
	return s.ActiveWindow().ActivePane()
}

// NewWindow creates a new window inheriting dir (or active pane's CWD if dir is empty) and focuses it.
func (s *Session) NewWindow(area layout.Rect, dir string) (*Window, error) {
	if dir == "" {
		if ap := s.ActivePane(); ap != nil {
			dir = ap.CWD()
		}
	}

	paneID := s.nextPaneID
	s.nextPaneID++

	shell := s.shell()
	p, err := s.startPane(paneID, shell, dir, area.W, area.H)
	if err != nil {
		return nil, err
	}

	winID := s.nextWinID
	s.nextWinID++

	w := &Window{
		ID:    winID,
		Name:  shellDisplayName(shell),
		Tree:  layout.NewTree(paneID),
		Panes: map[int]*pane.Pane{paneID: p},
	}
	s.Windows = append(s.Windows, w)
	s.Active = len(s.Windows) - 1
	return w, nil
}

// SplitActive splits the focused pane along axis, inheriting its CWD.
func (s *Session) SplitActive(axis layout.Axis, area layout.Rect) (*pane.Pane, error) {
	w := s.ActiveWindow()
	if w == nil || w.Tree == nil {
		return nil, layout.ErrPaneNotFound
	}
	active := w.ActivePane()
	if active == nil {
		return nil, layout.ErrPaneNotFound
	}

	if err := w.Tree.CanSplit(active.ID, axis, area); err != nil {
		return nil, err
	}

	dir := active.CWD()
	newID := s.nextPaneID
	s.nextPaneID++

	if err := w.Tree.Split(active.ID, newID, axis, area); err != nil {
		return nil, err
	}

	shell := s.shell()
	p, err := s.startPane(newID, shell, dir, layout.MinPaneWidth, layout.MinPaneHeight)
	if err != nil {
		_, _ = w.Tree.Remove(newID)
		w.Tree.Active = active.ID
		return nil, err
	}

	w.Panes[newID] = p
	s.ResizeWindow(w, area)
	return p, nil
}

// FocusDir moves focus to the neighboring pane in dir inside the active window.
func (s *Session) FocusDir(dir layout.Direction, area layout.Rect) bool {
	w := s.ActiveWindow()
	if w == nil || w.Tree == nil {
		return false
	}
	return w.Tree.FocusDir(dir, area)
}

// ResizeActive resizes the focused pane in dir by delta cells and updates PTY sizes.
func (s *Session) ResizeActive(dir layout.Direction, delta int, area layout.Rect) bool {
	w := s.ActiveWindow()
	if w == nil || w.Tree == nil {
		return false
	}
	if !w.Tree.Resize(w.Tree.Active, dir, delta, area) {
		return false
	}
	s.ResizeWindow(w, area)
	return true
}

// ToggleZoom toggles fullscreen zoom on the active pane and resizes PTYs accordingly.
func (s *Session) ToggleZoom(area layout.Rect) bool {
	w := s.ActiveWindow()
	if w == nil || w.Tree == nil {
		return false
	}
	zoomed := w.Tree.ToggleZoom()
	s.ResizeWindow(w, area)
	return zoomed
}

// NextWindow switches to the next window (wrapping around).
func (s *Session) NextWindow(area layout.Rect) bool {
	if len(s.Windows) <= 1 {
		return false
	}
	s.Active = (s.Active + 1) % len(s.Windows)
	s.ResizeWindow(s.ActiveWindow(), area)
	return true
}

// PrevWindow switches to the previous window (wrapping around).
func (s *Session) PrevWindow(area layout.Rect) bool {
	if len(s.Windows) <= 1 {
		return false
	}
	s.Active = (s.Active - 1 + len(s.Windows)) % len(s.Windows)
	s.ResizeWindow(s.ActiveWindow(), area)
	return true
}

// SelectWindow switches directly to window index idx (0-based).
func (s *Session) SelectWindow(idx int, area layout.Rect) bool {
	if idx < 0 || idx >= len(s.Windows) || idx == s.Active {
		return false
	}
	s.Active = idx
	s.ResizeWindow(s.ActiveWindow(), area)
	return true
}

// ResizeAll resizes panes across every window to fit area.
func (s *Session) ResizeAll(area layout.Rect) {
	for _, w := range s.Windows {
		s.ResizeWindow(w, area)
	}
}

// ResizeWindow applies computed layout rectangles to the panes in w.
func (s *Session) ResizeWindow(w *Window, area layout.Rect) {
	if w == nil || w.Tree == nil {
		return
	}
	for _, pr := range w.Tree.Rects(area) {
		if p := w.Panes[pr.PaneID]; p != nil {
			_ = p.Resize(pr.Rect.W, pr.Rect.H)
		}
	}
}

// RemovePane closes and removes paneID from whichever window owns it.
// If it was the last pane in a window, that window is closed.
// Returns empty=true if the last window in the session has been closed.
func (s *Session) RemovePane(paneID int, area layout.Rect) (empty bool, err error) {
	winIdx := -1
	for i, w := range s.Windows {
		if _, ok := w.Panes[paneID]; ok {
			winIdx = i
			break
		}
	}
	if winIdx < 0 {
		return len(s.Windows) == 0, layout.ErrPaneNotFound
	}

	w := s.Windows[winIdx]
	p := w.Panes[paneID]
	delete(w.Panes, paneID)
	if p != nil {
		_ = p.Close()
	}

	nextActive, err := w.Tree.Remove(paneID)
	if err != nil {
		return len(s.Windows) == 0, err
	}

	if nextActive < 0 || len(w.Panes) == 0 {
		s.Windows = append(s.Windows[:winIdx], s.Windows[winIdx+1:]...)
		if len(s.Windows) == 0 {
			s.Active = -1
			return true, nil
		}
		if s.Active >= len(s.Windows) {
			s.Active = len(s.Windows) - 1
		} else if winIdx < s.Active {
			s.Active--
		}
		s.ResizeWindow(s.ActiveWindow(), area)
		return false, nil
	}

	s.ResizeWindow(w, area)
	return false, nil
}

// RemoveActiveWindow closes all panes in the active window and removes it.
// Returns true if the last window in the session was closed.
func (s *Session) RemoveActiveWindow(area layout.Rect) bool {
	if s == nil || len(s.Windows) == 0 || s.Active < 0 || s.Active >= len(s.Windows) {
		return true
	}
	w := s.Windows[s.Active]
	for _, p := range w.Panes {
		if p != nil {
			_ = p.Close()
		}
	}
	s.Windows = append(s.Windows[:s.Active], s.Windows[s.Active+1:]...)
	if len(s.Windows) == 0 {
		s.Active = -1
		return true
	}
	if s.Active >= len(s.Windows) {
		s.Active = len(s.Windows) - 1
	}
	s.ResizeWindow(s.ActiveWindow(), area)
	return false
}

// Close closes every live pane across all windows.
func (s *Session) Close() {
	for _, w := range s.Windows {
		for _, p := range w.Panes {
			_ = p.Close()
		}
	}
}

func (s *Session) startPane(id int, shell, dir string, cols, rows int) (*pane.Pane, error) {
	p, err := pane.Start(pane.Config{
		ID:      id,
		Shell:   shell,
		Dir:     dir,
		Env:     s.baseEnv,
		Cols:    cols,
		Rows:    rows,
		OnDirty: s.onDirty,
	})
	if err != nil {
		return nil, err
	}
	if s.historyLimit > 0 {
		p.VT().SetScrollbackSize(s.historyLimit)
	}

	if s.onPaneExit != nil {
		go func(pid int, done <-chan struct{}) {
			<-done
			s.onPaneExit(pid)
		}(id, p.Done())
	}
	return p, nil
}

func shellDisplayName(shell string) string {
	base := filepath.Base(shell)
	base = strings.TrimSuffix(base, ".exe")
	if base == "" || base == "." || base == string(filepath.Separator) {
		return fmt.Sprintf("shell")
	}
	return base
}
