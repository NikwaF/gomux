package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v3"
	"github.com/NikwaF/gomux/internal/config"
	"github.com/NikwaF/gomux/internal/input"
	"github.com/NikwaF/gomux/internal/ipc"
	"github.com/NikwaF/gomux/internal/layout"
	"github.com/NikwaF/gomux/internal/protocol"
	"github.com/NikwaF/gomux/internal/session"
	"github.com/NikwaF/gomux/internal/ui"
)

const (
	serverFrameInterval = 16 * time.Millisecond // ~60 FPS broadcast cap under burst output
	statusMsgTTL        = 2500 * time.Millisecond
	clientWriteTimeout  = 2 * time.Second
	maxSessionNameRunes = 32
	maxWindowNameRunes  = 24
	mouseWheelStep      = 3
)

type pickerEntry struct {
	sessionName string
	windowIdx   int // -1 for session picker
	label       string
	origRunes   []rune
	lowerRunes  []rune
	meta        string
	active      bool
}

type filteredPickerEntry struct {
	entry    pickerEntry
	score    int
	matchPos []int
}

type pickerState struct {
	title           string
	isSessionPicker bool
	all             []pickerEntry
	filtered        []filteredPickerEntry
	query           string
	searchMode      bool
	selected        int
}

func newPickerState(title string, isSessionPicker bool, entries []pickerEntry, selected int) *pickerState {
	for i := range entries {
		entries[i].origRunes, entries[i].lowerRunes = ui.LowerRunes(entries[i].label)
	}
	ps := &pickerState{
		title:           title,
		isSessionPicker: isSessionPicker,
		all:             entries,
		filtered:        make([]filteredPickerEntry, 0, len(entries)),
		selected:        selected,
	}
	ps.refilter(false)
	return ps
}

func (p *pickerState) refilter(resetSelection bool) {
	p.filtered = p.filtered[:0]
	_, qLower := ui.LowerRunes(p.query)
	if len(qLower) == 0 {
		for _, e := range p.all {
			p.filtered = append(p.filtered, filteredPickerEntry{entry: e})
		}
	} else {
		for _, e := range p.all {
			if score, pos, ok := ui.FuzzyMatch(e.origRunes, e.lowerRunes, qLower, nil); ok {
				p.filtered = append(p.filtered, filteredPickerEntry{
					entry:    e,
					score:    score,
					matchPos: pos,
				})
			}
		}
		sort.SliceStable(p.filtered, func(i, j int) bool {
			return p.filtered[i].score > p.filtered[j].score
		})
	}
	if resetSelection || p.selected >= len(p.filtered) {
		p.selected = 0
	}
}

func (p *pickerState) toOverlay() *ui.PickerOverlay {
	if p == nil {
		return nil
	}
	items := make([]ui.PickerItem, len(p.filtered))
	for i, fe := range p.filtered {
		items[i] = ui.PickerItem{
			Label:    fe.entry.label,
			Meta:     fe.entry.meta,
			Active:   fe.entry.active,
			MatchPos: fe.matchPos,
		}
	}
	hint := ""
	if p.isSessionPicker {
		hint = "↑↓/jk /:search c:new 0-9 Esc/q"
	}
	return &ui.PickerOverlay{
		Title:       p.title,
		Items:       items,
		Selected:    p.selected,
		SearchMode:  p.searchMode,
		SearchQuery: p.query,
		Hint:        hint,
	}
}

type switchTarget struct {
	sessionName   string // if non-empty, jump directly to this session
	windowIdx     int    // -1 keeps target session's active window; >=0 selects specific window
	sessionOffset int    // used when sessionName == "": -1 prev session, +1 next session
	pickLastWin   bool   // when crossing sessions via smart `p`, select target's last window
	pickFirstWin  bool   // when crossing sessions via smart `n`, select target's first window
}

var frameBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 4096)
		return &b
	},
}

type clientConn struct {
	conn     net.Conn
	writeMu  sync.Mutex
	cols     int
	rows     int
	lastGrid *ui.Grid

	// Per-client UI state (guarded by the owning managedSession.mu).
	handler       *input.Handler
	pendingKillID int
	renameBuf     string
	cmdBuf        string
	cmdHist       []string
	cmdHistIdx    int
	cmdDraft      string
	picker        *pickerState
	copyMode      *copyState
	dragNode      *layout.Node
	dragArea      layout.Rect
	lastBtn       tcell.ButtonMask
	notice        string
	noticeExpires time.Time
}

func (c *clientConn) send(msgType protocol.Type, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(clientWriteTimeout))
	return protocol.WriteMessage(c.conn, msgType, payload)
}

func (c *clientConn) sendFramed(msgType protocol.Type, framed []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(clientWriteTimeout))
	return protocol.WriteFramedBuffer(c.conn, msgType, framed)
}

func (c *clientConn) setNoticeLocked(msg string, ms *managedSession) {
	c.notice = msg
	c.noticeExpires = time.Now().Add(statusMsgTTL)
	ms.markDirty()
	time.AfterFunc(statusMsgTTL+50*time.Millisecond, func() {
		ms.mu.Lock()
		expired := !ms.closed && c.notice != "" && !time.Now().Before(c.noticeExpires)
		ms.mu.Unlock()
		if expired {
			ms.markDirty()
		}
	})
}

func (c *clientConn) composeClientGridLocked(ms *managedSession, base *ui.Grid, now time.Time) *ui.Grid {
	if base == nil {
		return nil
	}
	if c.notice != "" && now.After(c.noticeExpires) {
		c.notice = ""
	}
	if c.handler == nil {
		return base
	}

	mode := c.handler.Mode()
	var statusRow []protocol.Cell
	var picker *ui.PickerOverlay
	var copyOv *ui.CopyOverlay

	if (mode == input.ModeCopy || mode == input.ModeCopySearch) && c.copyMode != nil {
		if w := ms.sess.ActiveWindow(); w != nil {
			area := ms.paneAreaLocked()
			for _, pr := range w.Tree.Rects(area) {
				if pr.PaneID == c.copyMode.paneID {
					if p := w.Panes[pr.PaneID]; p != nil {
						sbLen := p.VT().ScrollbackLen()
						if c.copyMode.scrollOffset > sbLen {
							c.copyMode.scrollOffset = sbLen
						}
						copyOv = &ui.CopyOverlay{
							PaneID:        pr.PaneID,
							Rect:          pr.Rect,
							Buffer:        p.VT(),
							ScrollOffset:  c.copyMode.scrollOffset,
							ScrollbackLen: sbLen,
							CursorX:       c.copyMode.cursorX,
							CursorY:       c.copyMode.cursorY,
							HasSelection:  c.copyMode.hasSelection,
							Linewise:      c.copyMode.linewise,
							AnchorX:       c.copyMode.anchorX,
							AnchorVirtY:   c.copyMode.anchorVirtY,
							CursorVirtY:   sbLen - c.copyMode.scrollOffset + c.copyMode.cursorY,
							SearchPattern: c.copyMode.searchPattern,
						}
					}
					break
				}
			}
		}
	}

	switch mode {
	case input.ModePrefix:
		if base.Height > 0 {
			statusRow = appendPrefixBadge(base.Rows[base.Height-1])
		}
	case input.ModeConfirmKill:
		statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(" kill-pane %d? (y/n)", c.pendingKillID), true)
	case input.ModeRenameSession:
		statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(" rename-session: %s█", c.renameBuf), false)
	case input.ModeRenameWindow:
		statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(" rename-window: %s█", c.renameBuf), false)
	case input.ModeNewSession:
		statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(" new-session: %s█", c.renameBuf), false)
	case input.ModeCommandPrompt:
		statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(":%s█", c.cmdBuf), false)
	case input.ModeCopy:
		if base.Height > 0 {
			tag := "[COPY]"
			if c.copyMode != nil && c.copyMode.hasSelection {
				if c.copyMode.linewise {
					tag = "[V-LINE]"
				} else {
					tag = "[VISUAL]"
				}
			}
			pending := c.handler.CopyPending()
			var hint string
			if c.notice != "" {
				hint = fmt.Sprintf(" %s %s", tag, c.notice)
			} else {
				hint = fmt.Sprintf(" %s hjkl w/b/e 0/^/$ f/t /? n/N v/V y q", tag)
			}
			if pending != "" {
				hint += " [" + pending + "]"
			}
			statusRow = ui.RenderPromptRow(base.Width, hint, true)
		}
	case input.ModeCopySearch:
		if base.Height > 0 && c.copyMode != nil {
			prefix := '/'
			if !c.copyMode.searchForward {
				prefix = '?'
			}
			statusRow = ui.RenderPromptRow(base.Width, fmt.Sprintf(" %c%s█", prefix, c.copyMode.searchInput), false)
		}
	case input.ModePicker, input.ModePickerSearch:
		picker = c.picker.toOverlay()
	}

	if statusRow == nil && c.notice != "" {
		statusRow = ui.RenderPromptRow(base.Width, " "+c.notice, true)
	}

	if statusRow == nil && picker == nil && copyOv == nil {
		return base
	}
	return base.CloneWithClientOverlays(statusRow, picker, copyOv)
}

func appendPrefixBadge(baseRow []protocol.Cell) []protocol.Cell {
	if len(baseRow) < 12 {
		return nil
	}
	row := make([]protocol.Cell, len(baseRow))
	copy(row, baseRow)
	badge := " [PREFIX] "
	fg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}
	bg := protocol.CellColor{Kind: protocol.ColorPalette, Index: 3}
	start := len(row) - len(badge) - 1
	if start >= 10 {
		start = max(0, len(row)-len(badge)-10)
	}
	for i, rn := range badge {
		idx := start + i
		if idx >= 0 && idx < len(row) {
			row[idx] = protocol.Cell{
				Content: string(rn),
				Width:   1,
				Fg:      fg,
				Bg:      bg,
				Attrs:   ui.CellAttrBold,
			}
		}
	}
	return row
}

type managedSession struct {
	name      string
	createdAt time.Time
	cfg       config.Config
	env       []string

	mu            sync.Mutex
	sess          *session.Session
	baseGrid      ui.Grid
	statusMsg     string
	statusExpires time.Time
	clients       map[*clientConn]struct{}
	effCols       int
	effRows       int
	dirty         atomic.Bool
	closed        bool
	onWake        func()
}

func (ms *managedSession) markDirty() {
	ms.dirty.Store(true)
	if ms.onWake != nil {
		ms.onWake()
	}
}

func (ms *managedSession) paneAreaLocked() layout.Rect {
	w := ms.effCols
	if w < 1 {
		w = 80
	}
	paneH := ms.effRows
	if ms.cfg.StatusEnabled {
		paneH = ms.effRows - 1
	}
	if paneH < 1 {
		paneH = 1
	}
	return layout.Rect{X: 0, Y: 0, W: w, H: paneH}
}

func (ms *managedSession) recomputeSizeLocked() {
	if len(ms.clients) == 0 {
		return
	}
	minW, minH := 0, 0
	for c := range ms.clients {
		if c.cols > 0 && (minW == 0 || c.cols < minW) {
			minW = c.cols
		}
		if c.rows > 0 && (minH == 0 || c.rows < minH) {
			minH = c.rows
		}
	}
	if minW < 1 {
		minW = 80
	}
	if minH < 2 {
		minH = 24
	}
	if minW != ms.effCols || minH != ms.effRows {
		ms.effCols = minW
		ms.effRows = minH
		ms.sess.ResizeAll(ms.paneAreaLocked())
		ms.dirty.Store(true)
	}
}

func (ms *managedSession) setStatusLocked(msg string) {
	ms.statusMsg = msg
	ms.statusExpires = time.Now().Add(statusMsgTTL)
	ms.markDirty()
	time.AfterFunc(statusMsgTTL+50*time.Millisecond, func() {
		ms.mu.Lock()
		expired := !ms.closed && ms.statusMsg != "" && !time.Now().Before(ms.statusExpires)
		ms.mu.Unlock()
		if expired {
			ms.markDirty()
		}
	})
}

func (ms *managedSession) composeGridLocked(hostname string, now time.Time) *ui.Grid {
	w := ms.sess.ActiveWindow()
	if w == nil || ms.effCols <= 0 || ms.effRows <= 0 {
		return nil
	}
	if ms.statusMsg != "" && now.After(ms.statusExpires) {
		ms.statusMsg = ""
	}

	area := ms.paneAreaLocked()
	tabs := make([]ui.WindowTab, len(ms.sess.Windows))
	for i, win := range ms.sess.Windows {
		tabs[i] = ui.WindowTab{
			Index:  i + ms.cfg.BaseIndex,
			Name:   win.Name,
			Active: i == ms.sess.Active,
			Zoomed: win.Tree != nil && win.Tree.Zoomed,
		}
	}

	rects := w.Tree.Rects(area)
	views := make([]ui.PaneView, 0, len(rects))
	for _, pr := range rects {
		p := w.Panes[pr.PaneID]
		if p == nil {
			continue
		}
		views = append(views, ui.PaneView{
			PaneID:  pr.PaneID,
			Rect:    pr.Rect,
			Buffer:  p.VT(),
			Focused: pr.PaneID == w.Tree.Active,
		})
	}

	ui.ComposeGridInto(&ms.baseGrid, ui.FrameState{
		SessionName: ms.name,
		Windows:     tabs,
		Panes:       views,
		Borders:     w.Tree.Borders(area),
		StatusMsg:   ms.statusMsg,
		Hostname:    hostname,
		Now:         now,
		Theme: ui.ThemeOptions{
			StatusBg:       ms.cfg.StatusBg,
			StatusFg:       ms.cfg.StatusFg,
			ActiveBorder:   ms.cfg.ActiveBorder,
			PassiveBorder:  ms.cfg.PassiveBorder,
			StatusDisabled: !ms.cfg.StatusEnabled,
		},
	}, ms.effCols, ms.effRows)
	return &ms.baseGrid
}

// Server owns active sessions and serves IPC clients.
type Server struct {
	endpoint string
	hostname string
	listener net.Listener
	cfg      config.Config

	mu           sync.Mutex
	sessions     map[string]*managedSession
	shuttingDown bool

	done   chan struct{}
	wakeCh chan struct{}
	once   sync.Once
}

func (s *Server) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// RunServer starts the IPC server on endpoint and blocks until shutdown.
func RunServer(endpoint string) error {
	if endpoint == "" {
		endpoint = ipc.DefaultEndpoint()
	}
	ln, err := ipc.Listen(endpoint)
	if err != nil {
		return err
	}
	cfg, _ := config.Load("")
	host, _ := os.Hostname()
	s := &Server{
		endpoint: endpoint,
		hostname: host,
		listener: ln,
		cfg:      cfg,
		sessions: make(map[string]*managedSession),
		done:     make(chan struct{}),
		wakeCh:   make(chan struct{}, 1),
	}
	return s.serve()
}

// ServeListener runs a Server over a pre-created listener (useful for tests).
func ServeListener(ln net.Listener, endpoint string) (*Server, <-chan struct{}) {
	cfg, _ := config.Load("")
	host, _ := os.Hostname()
	s := &Server{
		endpoint: endpoint,
		hostname: host,
		listener: ln,
		cfg:      cfg,
		sessions: make(map[string]*managedSession),
		done:     make(chan struct{}),
		wakeCh:   make(chan struct{}, 1),
	}
	errCh := make(chan struct{})
	go func() {
		defer close(errCh)
		_ = s.serve()
	}()
	return s, errCh
}

// Shutdown stops the server, closes all sessions, and removes the listener.
func (s *Server) Shutdown() {
	s.once.Do(func() {
		s.mu.Lock()
		s.shuttingDown = true
		sessions := make([]*managedSession, 0, len(s.sessions))
		for _, ms := range s.sessions {
			sessions = append(sessions, ms)
		}
		s.sessions = make(map[string]*managedSession)
		s.mu.Unlock()

		for _, ms := range sessions {
			s.closeSession(ms, protocol.MsgSessionClosed)
		}

		close(s.done)
		_ = s.listener.Close()
		ipc.Cleanup(s.endpoint)
	})
}

func (s *Server) serve() error {
	defer s.Shutdown()

	go s.broadcastLoop()

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.done:
				return nil
			default:
				if errors.Is(err, net.ErrClosed) {
					return nil
				}
				return err
			}
		}
		go s.handleConn(conn)
	}
}

func (s *Server) broadcastLoop() {
	var (
		lastFlush time.Time
		timer     *time.Timer
		timerCh   <-chan time.Time
	)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timerCh = nil
		}
	}
	defer stopTimer()

	nextMinuteDelay := func(now time.Time) time.Duration {
		next := now.Truncate(time.Minute).Add(time.Minute)
		d := time.Until(next)
		if d < time.Second {
			return time.Minute
		}
		return d
	}

	clockTimer := time.NewTimer(nextMinuteDelay(time.Now()))
	defer clockTimer.Stop()

	for {
		select {
		case <-s.done:
			return

		case <-clockTimer.C:
			s.mu.Lock()
			for _, ms := range s.sessions {
				ms.dirty.Store(true)
			}
			s.mu.Unlock()
			s.broadcastDirty(time.Now())
			lastFlush = time.Now()
			clockTimer.Reset(nextMinuteDelay(lastFlush))

		case <-s.wakeCh:
			now := time.Now()
			elapsed := now.Sub(lastFlush)
			if lastFlush.IsZero() || elapsed >= serverFrameInterval {
				stopTimer()
				s.broadcastDirty(now)
				lastFlush = now
			} else if timerCh == nil {
				wait := serverFrameInterval - elapsed
				if timer == nil {
					timer = time.NewTimer(wait)
				} else {
					timer.Reset(wait)
				}
				timerCh = timer.C
			}

		case <-timerCh:
			timerCh = nil
			now := time.Now()
			s.broadcastDirty(now)
			lastFlush = now
		}
	}
}

type pendingFrame struct {
	client  *clientConn
	msgType protocol.Type
	bufPtr  *[]byte
	framed  []byte
}

func (s *Server) broadcastDirty(now time.Time) {
	s.mu.Lock()
	sessions := make([]*managedSession, 0, len(s.sessions))
	for _, ms := range s.sessions {
		if ms.dirty.Swap(false) {
			sessions = append(sessions, ms)
		}
	}
	s.mu.Unlock()

	for _, ms := range sessions {
		s.flushSession(ms, now)
	}
}

func (s *Server) flushSession(ms *managedSession, now time.Time) {
	ms.mu.Lock()
	if ms.closed || len(ms.clients) == 0 {
		ms.mu.Unlock()
		return
	}
	baseGrid := ms.composeGridLocked(s.hostname, now)
	if baseGrid == nil {
		ms.mu.Unlock()
		return
	}

	var sends []pendingFrame
	for c := range ms.clients {
		grid := c.composeClientGridLocked(ms, baseGrid, now)
		mt, frame := ui.DiffGrid(c.lastGrid, grid)
		if mt == 0 {
			continue
		}
		if c.lastGrid == nil {
			c.lastGrid = &ui.Grid{CursorHidden: true}
		}
		c.lastGrid.SyncFrom(grid)
		bp := frameBufPool.Get().(*[]byte)
		buf := (*bp)[:5]
		buf = protocol.EncodeFrameInto(buf, frame)
		*bp = buf
		sends = append(sends, pendingFrame{
			client:  c,
			msgType: mt,
			bufPtr:  bp,
			framed:  buf,
		})
	}
	ms.mu.Unlock()

	for _, sf := range sends {
		err := sf.client.sendFramed(sf.msgType, sf.framed)
		*sf.bufPtr = (*sf.bufPtr)[:0]
		frameBufPool.Put(sf.bufPtr)
		if err != nil {
			s.detachClient(ms, sf.client)
		}
	}
}

func (s *Server) handleConn(conn net.Conn) {
	cfg := s.configSnapshot()
	h := input.NewHandler()
	h.SetPrefix(cfg.PrefixRune)
	h.SetBindings(cfg.Bindings)
	cc := &clientConn{
		conn:          conn,
		handler:       h,
		pendingKillID: -1,
	}
	defer conn.Close()

	msgType, payload, err := protocol.ReadMessage(conn)
	if err != nil {
		return
	}

	switch msgType {
	case protocol.MsgPing:
		_ = cc.send(protocol.MsgPong, nil)

	case protocol.MsgListSessions:
		list := s.listSessions()
		_ = cc.send(protocol.MsgSessionList, protocol.EncodeSessionList(list))

	case protocol.MsgKillSession:
		name, err := protocol.DecodeString(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		if err := s.killSession(name); err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgRenameSession:
		req, err := protocol.DecodeRenameSession(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.findSession(req.OldName)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		if err := s.renameSession(ms, req.NewName); err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgSendKeys:
		req, err := protocol.DecodeSendKeys(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.findSession(req.Target)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		if err := s.sendKeysToSession(ms, req.Keys); err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgSplitWindow:
		req, err := protocol.DecodeSplitWindow(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.findSession(req.Target)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		axis := layout.SplitVertical
		if req.Axis == 1 {
			axis = layout.SplitHorizontal
		}
		ms.mu.Lock()
		_, err = ms.sess.SplitActive(axis, ms.paneAreaLocked())
		ms.markDirty()
		ms.mu.Unlock()
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		s.flushSession(ms, time.Now())
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgNewWindow:
		target, err := protocol.DecodeString(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.findSession(target)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms.mu.Lock()
		_, err = ms.sess.NewWindow(ms.paneAreaLocked(), "")
		ms.markDirty()
		ms.mu.Unlock()
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		s.flushSession(ms, time.Now())
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgSourceFile:
		path, err := protocol.DecodeString(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		if _, err := s.sourceFile(path); err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		_ = cc.send(protocol.MsgOK, nil)

	case protocol.MsgKillServer:
		_ = cc.send(protocol.MsgOK, nil)
		go s.Shutdown()

	case protocol.MsgNewSession:
		req, err := protocol.DecodeNewSession(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.createSession(req, cc)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		s.serveAttachedClient(ms, cc)

	case protocol.MsgAttach:
		req, err := protocol.DecodeAttach(payload)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		ms, err := s.attachSession(req, cc)
		if err != nil {
			_ = cc.send(protocol.MsgError, protocol.EncodeString(err.Error()))
			return
		}
		s.serveAttachedClient(ms, cc)

	default:
		_ = cc.send(protocol.MsgError, protocol.EncodeString("unknown message type"))
	}
}

func (s *Server) findSession(name string) (*managedSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) == 0 {
		return nil, errors.New("no active sessions")
	}
	if name == "" {
		names := s.sortedSessionNamesLocked()
		return s.sessions[names[0]], nil
	}
	ms, ok := s.sessions[name]
	if !ok {
		return nil, fmt.Errorf("can't find session: %s", name)
	}
	return ms, nil
}

func (s *Server) sendKeysToSession(ms *managedSession, keys []string) error {
	ms.mu.Lock()
	ap := ms.sess.ActivePane()
	ms.mu.Unlock()
	if ap == nil {
		return errors.New("no active pane")
	}
	for _, tok := range keys {
		b := encodeTmuxKeyToken(tok)
		if len(b) > 0 {
			if _, err := ap.WriteInput(b); err != nil {
				return err
			}
		}
	}
	ms.markDirty()
	return nil
}

func encodeTmuxKeyToken(tok string) []byte {
	switch tok {
	case "Enter":
		return []byte{'\r'}
	case "Escape", "Esc":
		return []byte{0x1b}
	case "Tab":
		return []byte{'\t'}
	case "BSpace", "Backspace":
		return []byte{0x7f}
	case "Space":
		return []byte{' '}
	case "Up":
		return []byte("\x1b[A")
	case "Down":
		return []byte("\x1b[B")
	case "Right":
		return []byte("\x1b[C")
	case "Left":
		return []byte("\x1b[D")
	}
	if len(tok) == 3 && (strings.HasPrefix(tok, "C-") || strings.HasPrefix(tok, "c-")) {
		ch := tok[2]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		if ch >= 'a' && ch <= 'z' {
			return []byte{ch - 'a' + 1}
		}
	}
	return []byte(tok)
}

func (s *Server) nextSessionNameLocked() string {
	for i := 0; ; i++ {
		name := strconv.Itoa(i)
		if _, exists := s.sessions[name]; !exists {
			return name
		}
	}
}

func (s *Server) sortedSessionNamesLocked() []string {
	names := make([]string, 0, len(s.sessions))
	for n := range s.sessions {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (s *Server) createSession(req protocol.NewSessionReq, cc *clientConn) (*managedSession, error) {
	cols := int(req.Cols)
	rows := int(req.Rows)
	if cols < 1 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return nil, errors.New("server is shutting down")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = s.nextSessionNameLocked()
	} else if _, exists := s.sessions[name]; exists {
		s.mu.Unlock()
		return nil, fmt.Errorf("duplicate session: %s", name)
	}

	env := req.Env
	if len(env) == 0 {
		env = os.Environ()
	}

	cfg := s.cfg.Clone()
	ms := &managedSession{
		name:      name,
		createdAt: time.Now(),
		cfg:       cfg,
		env:       env,
		clients:   make(map[*clientConn]struct{}),
		effCols:   cols,
		effRows:   rows,
		onWake:    s.wake,
	}

	sess, err := session.NewWithDir(name, ms.paneAreaLocked(), req.Dir, env, ms.markDirty, func(paneID int) {
		s.handlePaneExit(ms, paneID)
	})
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if cfg.DefaultShell != "" {
		sess.SetDefaultShell(cfg.DefaultShell)
	}
	if cfg.HistoryLimit > 0 {
		sess.SetHistoryLimit(cfg.HistoryLimit)
	}
	ms.sess = sess

	cc.cols = cols
	cc.rows = rows
	ms.clients[cc] = struct{}{}
	ms.markDirty()

	s.sessions[name] = ms
	s.mu.Unlock()

	if err := cc.send(protocol.MsgAttached, protocol.EncodeString(name)); err != nil {
		s.detachClient(ms, cc)
		return nil, err
	}
	s.flushSession(ms, time.Now())
	return ms, nil
}

func (s *Server) attachSession(req protocol.AttachReq, cc *clientConn) (*managedSession, error) {
	cols := int(req.Cols)
	rows := int(req.Rows)
	if cols < 1 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	s.mu.Lock()
	if len(s.sessions) == 0 {
		s.mu.Unlock()
		return nil, errors.New("no active sessions")
	}

	var ms *managedSession
	if req.Name == "" {
		names := s.sortedSessionNamesLocked()
		ms = s.sessions[names[0]]
	} else {
		var ok bool
		ms, ok = s.sessions[req.Name]
		if !ok {
			s.mu.Unlock()
			return nil, fmt.Errorf("can't find session: %s", req.Name)
		}
	}
	ms.mu.Lock()
	s.mu.Unlock()

	if ms.closed {
		ms.mu.Unlock()
		return nil, fmt.Errorf("session closed: %s", ms.name)
	}
	cc.cols = cols
	cc.rows = rows
	cc.lastGrid = nil
	ms.clients[cc] = struct{}{}
	ms.recomputeSizeLocked()
	ms.markDirty()
	name := ms.name
	ms.mu.Unlock()

	if err := cc.send(protocol.MsgAttached, protocol.EncodeString(name)); err != nil {
		s.detachClient(ms, cc)
		return nil, err
	}
	s.flushSession(ms, time.Now())
	return ms, nil
}

func (s *Server) serveAttachedClient(initialMS *managedSession, cc *clientConn) {
	curMS := initialMS
	defer func() {
		s.detachClient(curMS, cc)
	}()

	for {
		msgType, payload, err := protocol.ReadMessage(cc.conn)
		if err != nil {
			return
		}

		switch msgType {
		case protocol.MsgDetach:
			curMS.mu.Lock()
			name := curMS.name
			curMS.mu.Unlock()
			_ = cc.send(protocol.MsgDetached, protocol.EncodeString(name))
			return

		case protocol.MsgResize:
			req, err := protocol.DecodeResize(payload)
			if err != nil {
				continue
			}
			curMS.mu.Lock()
			if !curMS.closed {
				cc.cols = int(req.Cols)
				cc.rows = int(req.Rows)
				cc.lastGrid = nil
				curMS.recomputeSizeLocked()
				curMS.markDirty()
			}
			curMS.mu.Unlock()
			s.flushSession(curMS, time.Now())

		case protocol.MsgMouse:
			req, err := protocol.DecodeMouse(payload)
			if err != nil {
				continue
			}
			s.handleClientMouse(curMS, cc, req)
			s.flushSession(curMS, time.Now())

		case protocol.MsgPaste:
			text, err := protocol.DecodeString(payload)
			if err != nil || text == "" {
				continue
			}
			curMS.mu.Lock()
			if !curMS.closed {
				if ap := curMS.sess.ActivePane(); ap != nil {
					ap.Paste(text)
				}
			}
			curMS.mu.Unlock()

		case protocol.MsgKey:
			req, err := protocol.DecodeKey(payload)
			if err != nil {
				continue
			}
			ev := tcell.NewEventKey(tcell.Key(req.Key), req.Str, tcell.ModMask(req.Mod))
			res := s.handleClientKey(curMS, cc, ev)
			if res.empty {
				s.removeAndCloseSession(curMS, protocol.MsgSessionClosed)
				return
			}
			if res.detach {
				curMS.mu.Lock()
				name := curMS.name
				curMS.mu.Unlock()
				_ = cc.send(protocol.MsgDetached, protocol.EncodeString(name))
				return
			}
			if res.clipboard != "" {
				_ = cc.send(protocol.MsgClipboard, protocol.EncodeString(res.clipboard))
			}
			if res.openPicker != "" {
				s.openPicker(curMS, cc, res.openPicker)
				s.flushSession(curMS, time.Now())
				continue
			}
			if res.renameSession != nil {
				if err := s.renameSession(curMS, *res.renameSession); err != nil {
					curMS.mu.Lock()
					cc.setNoticeLocked(err.Error(), curMS)
					curMS.mu.Unlock()
				}
				s.flushSession(curMS, time.Now())
				continue
			}
			if res.newSession != nil {
				nextMS, err := s.createAndSwitchSession(curMS, cc, *res.newSession)
				if err != nil {
					curMS.mu.Lock()
					cc.setNoticeLocked(err.Error(), curMS)
					curMS.mu.Unlock()
				} else if nextMS != nil {
					curMS = nextMS
				}
				s.flushSession(curMS, time.Now())
				continue
			}
			if res.switchTo != nil {
				if nextMS := s.switchClientSession(curMS, cc, *res.switchTo); nextMS != nil {
					curMS = nextMS
				}
				s.flushSession(curMS, time.Now())
				continue
			}
			if res.execCommand != nil {
				cmdRes := s.executeCommand(curMS, cc, *res.execCommand)
				if cmdRes.closed {
					return
				}
				if cmdRes.detach {
					curMS.mu.Lock()
					name := curMS.name
					curMS.mu.Unlock()
					_ = cc.send(protocol.MsgDetached, protocol.EncodeString(name))
					return
				}
				if cmdRes.nextMS != nil {
					curMS = cmdRes.nextMS
				}
				if cmdRes.openPicker != "" {
					s.openPicker(curMS, cc, cmdRes.openPicker)
				}
				s.flushSession(curMS, time.Now())
				continue
			}
			// Forwarded keys wait for the shell's async PTY echo -> leading-edge wakeCh
			// instead of wasting a full-grid compose before the echo arrives.
			if !res.forwarded {
				s.flushSession(curMS, time.Now())
			}
		}
	}
}

func (s *Server) handleClientMouse(ms *managedSession, cc *clientConn, req protocol.MouseReq) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.closed || !ms.cfg.Mouse {
		return
	}
	w := ms.sess.ActiveWindow()
	if w == nil || w.Tree == nil {
		return
	}
	area := ms.paneAreaLocked()
	btn := tcell.ButtonMask(req.Buttons)
	x, y := int(req.X), int(req.Y)

	// Wheel scrolling enters/updates copy-mode on the hovered pane.
	if btn&tcell.WheelUp != 0 || btn&tcell.WheelDown != 0 {
		paneID := w.Tree.Active
		for _, pr := range w.Tree.Rects(area) {
			if x >= pr.Rect.X && x < pr.Rect.X+pr.Rect.W && y >= pr.Rect.Y && y < pr.Rect.Y+pr.Rect.H {
				paneID = pr.PaneID
				break
			}
		}
		p := w.Panes[paneID]
		if p == nil {
			return
		}
		if btn&tcell.WheelUp != 0 {
			if cc.copyMode == nil || cc.copyMode.paneID != paneID {
				cur := p.VT().Cursor()
				cc.copyMode = &copyState{paneID: paneID, cursorX: cur.X, cursorY: cur.Y}
				cc.handler.EnterCopyMode()
			}
			sbLen := p.VT().ScrollbackLen()
			cc.copyMode.scrollOffset = min(sbLen, cc.copyMode.scrollOffset+mouseWheelStep)
			ms.markDirty()
			return
		}
		if cc.copyMode != nil && cc.copyMode.paneID == paneID {
			cc.copyMode.scrollOffset = max(0, cc.copyMode.scrollOffset-mouseWheelStep)
			if cc.copyMode.scrollOffset == 0 && !cc.copyMode.hasSelection && cc.handler.Mode() == input.ModeCopy && cc.copyMode.searchPattern.Empty() {
				cc.copyMode = nil
				cc.handler.Reset()
			}
			ms.markDirty()
		}
		return
	}

	// Button released: end active border drag.
	if btn == tcell.ButtonNone {
		cc.dragNode = nil
		cc.lastBtn = btn
		return
	}

	// Active border drag.
	if btn&tcell.Button1 != 0 && cc.dragNode != nil {
		if w.Tree.MoveDivider(cc.dragNode, cc.dragArea, x, y) {
			ms.sess.ResizeWindow(w, area)
			ms.markDirty()
		}
		cc.lastBtn = btn
		return
	}

	// Initial left click: check border first, then pane focus.
	if btn&tcell.Button1 != 0 && cc.lastBtn&tcell.Button1 == 0 && cc.handler.Mode() == input.ModeNormal {
		if node, na := w.Tree.FindDivider(x, y, area); node != nil {
			cc.dragNode = node
			cc.dragArea = na
			cc.lastBtn = btn
			return
		}
		for _, pr := range w.Tree.Rects(area) {
			if x >= pr.Rect.X && x < pr.Rect.X+pr.Rect.W && y >= pr.Rect.Y && y < pr.Rect.Y+pr.Rect.H {
				if w.Tree.Active != pr.PaneID {
					w.Tree.Active = pr.PaneID
					ms.markDirty()
				}
				break
			}
		}
	}
	cc.lastBtn = btn
}

type keyResult struct {
	detach        bool
	empty         bool
	forwarded     bool
	openPicker    string // "session" or "window"
	renameSession *string
	newSession    *string
	execCommand   *string
	switchTo      *switchTarget
	clipboard     string
}

func (s *Server) handleClientKey(ms *managedSession, cc *clientConn, ev *tcell.EventKey) keyResult {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.closed {
		return keyResult{}
	}

	area := ms.paneAreaLocked()
	prevMode := cc.handler.Mode()
	action := cc.handler.HandleKey(ev)

	switch action.Type {
	case input.ActionNone, input.ActionEnterPrefix:
		ms.markDirty()

	case input.ActionForward:
		if ap := ms.sess.ActivePane(); ap != nil {
			if kev, ok := ui.ConvertKeyEvent(ev); ok {
				ap.SendKey(kev)
			}
		}
		return keyResult{forwarded: true}

	case input.ActionSendPrefix:
		if ap := ms.sess.ActivePane(); ap != nil {
			ctrlByte := byte(cc.handler.PrefixRune() - 'a' + 1)
			_, _ = ap.WriteInput([]byte{ctrlByte})
		}
		ms.markDirty()

	case input.ActionSplitVertical:
		if _, err := ms.sess.SplitActive(layout.SplitVertical, area); err != nil {
			ms.setStatusLocked(err.Error())
		} else {
			ms.markDirty()
		}

	case input.ActionSplitHorizontal:
		if _, err := ms.sess.SplitActive(layout.SplitHorizontal, area); err != nil {
			ms.setStatusLocked(err.Error())
		} else {
			ms.markDirty()
		}

	case input.ActionFocusLeft:
		ms.sess.FocusDir(layout.DirLeft, area)
		ms.markDirty()
	case input.ActionFocusRight:
		ms.sess.FocusDir(layout.DirRight, area)
		ms.markDirty()
	case input.ActionFocusUp:
		ms.sess.FocusDir(layout.DirUp, area)
		ms.markDirty()
	case input.ActionFocusDown:
		ms.sess.FocusDir(layout.DirDown, area)
		ms.markDirty()

	case input.ActionResizeLeft:
		ms.sess.ResizeActive(layout.DirLeft, ms.cfg.ResizeStep, area)
		ms.markDirty()
	case input.ActionResizeRight:
		ms.sess.ResizeActive(layout.DirRight, ms.cfg.ResizeStep, area)
		ms.markDirty()
	case input.ActionResizeUp:
		ms.sess.ResizeActive(layout.DirUp, ms.cfg.ResizeStep, area)
		ms.markDirty()
	case input.ActionResizeDown:
		ms.sess.ResizeActive(layout.DirDown, ms.cfg.ResizeStep, area)
		ms.markDirty()

	case input.ActionKillPaneRequest:
		ap := ms.sess.ActivePane()
		if ap == nil {
			return keyResult{}
		}
		if ap.Exited() {
			isEmpty, _ := ms.sess.RemovePane(ap.ID, area)
			ms.markDirty()
			return keyResult{empty: isEmpty}
		}
		cc.pendingKillID = ap.ID
		cc.handler.EnterConfirmKill()
		ms.markDirty()

	case input.ActionKillPaneConfirm:
		id := cc.pendingKillID
		cc.pendingKillID = -1
		if id >= 0 {
			isEmpty, _ := ms.sess.RemovePane(id, area)
			ms.markDirty()
			return keyResult{empty: isEmpty}
		}
		ms.markDirty()

	case input.ActionKillPaneCancel:
		cc.pendingKillID = -1
		ms.markDirty()

	case input.ActionToggleZoom:
		ms.sess.ToggleZoom(area)
		ms.markDirty()

	case input.ActionNewWindow:
		if _, err := ms.sess.NewWindow(area, ""); err != nil {
			ms.setStatusLocked(err.Error())
		} else {
			ms.markDirty()
		}

	case input.ActionNextWindow:
		if len(ms.sess.Windows) > 0 && ms.sess.Active == len(ms.sess.Windows)-1 {
			return keyResult{switchTo: &switchTarget{sessionOffset: 1, pickFirstWin: true}}
		}
		ms.sess.NextWindow(area)
		ms.markDirty()

	case input.ActionPrevWindow:
		if len(ms.sess.Windows) > 0 && ms.sess.Active == 0 {
			return keyResult{switchTo: &switchTarget{sessionOffset: -1, pickLastWin: true}}
		}
		ms.sess.PrevWindow(area)
		ms.markDirty()

	case input.ActionPrevSession:
		return keyResult{switchTo: &switchTarget{sessionOffset: -1, windowIdx: -1}}

	case input.ActionNextSession:
		return keyResult{switchTo: &switchTarget{sessionOffset: 1, windowIdx: -1}}

	case input.ActionSelectWindow:
		targetIdx := action.Index - ms.cfg.BaseIndex
		ms.sess.SelectWindow(targetIdx, area)
		ms.markDirty()

	case input.ActionDetach:
		ms.markDirty()
		return keyResult{detach: true}

	case input.ActionEnterCopyMode:
		if ap := ms.sess.ActivePane(); ap != nil {
			cur := ap.VT().Cursor()
			cc.copyMode = &copyState{
				paneID:  ap.ID,
				cursorX: cur.X,
				cursorY: cur.Y,
			}
			cc.handler.EnterCopyMode()
			ms.markDirty()
		}

	case input.ActionCopyMove,
		input.ActionCopyPageUp,
		input.ActionCopyPageDown,
		input.ActionCopyFullPageUp,
		input.ActionCopyFullPageDown,
		input.ActionCopyScrollUp,
		input.ActionCopyScrollDown,
		input.ActionCopyTop,
		input.ActionCopyBottom,
		input.ActionCopyLineStart,
		input.ActionCopyFirstNonBlank,
		input.ActionCopyLineEnd,
		input.ActionCopyWordForward,
		input.ActionCopyWordBackward,
		input.ActionCopyWordEnd,
		input.ActionCopyViewportTop,
		input.ActionCopyViewportMid,
		input.ActionCopyViewportBottom,
		input.ActionCopyFindChar,
		input.ActionCopyRepeatFind,
		input.ActionCopyMatchBracket,
		input.ActionCopyViewCenter,
		input.ActionCopyViewTop,
		input.ActionCopyViewBottom,
		input.ActionCopyToggleSelect,
		input.ActionCopySwapAnchor,
		input.ActionCopySearchStart,
		input.ActionCopySearchNext,
		input.ActionCopySearchWord,
		input.ActionCopyClearSearch:
		s.handleCopyActionLocked(ms, cc, action, area)

	case input.ActionCopyYank:
		txt := extractCopyTextLocked(ms, cc, area, action.Index == 1)
		cc.copyMode = nil
		if txt != "" {
			cc.setNoticeLocked(fmt.Sprintf("copied %d chars", utf8.RuneCountInString(txt)), ms)
			return keyResult{clipboard: txt}
		}
		ms.markDirty()

	case input.ActionCopyExit:
		if action.Index == 1 && cc.copyMode != nil && cc.copyMode.hasSelection {
			// Soft Esc clears active visual selection first (Vim UX) and stays in copy-mode.
			cc.copyMode.hasSelection = false
			cc.copyMode.linewise = false
			cc.handler.EnterCopyMode()
			ms.markDirty()
			return keyResult{}
		}
		cc.copyMode = nil
		cc.notice = ""
		ms.markDirty()

	case input.ActionRenameSessionStart:
		cc.renameBuf = ms.name
		cc.notice = ""
		cc.handler.EnterRenameSession()
		ms.markDirty()

	case input.ActionRenameWindowStart:
		if w := ms.sess.ActiveWindow(); w != nil {
			cc.renameBuf = w.Name
			cc.notice = ""
			cc.handler.EnterRenameWindow()
			ms.markDirty()
		}

	case input.ActionNewSessionStart:
		cc.renameBuf = ""
		cc.notice = ""
		cc.handler.EnterNewSession()
		ms.markDirty()

	case input.ActionCommandPromptStart:
		cc.cmdBuf = ""
		cc.cmdDraft = ""
		cc.cmdHistIdx = len(cc.cmdHist)
		cc.notice = ""
		cc.handler.EnterCommandPrompt()
		ms.markDirty()

	case input.ActionCommandHistoryPrev, input.ActionCommandHistoryNext, input.ActionCommandComplete:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}

	case input.ActionExecCommand:
		cmd := action.Text
		return keyResult{execCommand: &cmd}

	case input.ActionPromptRune:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}
		if prevMode == input.ModeCopySearch {
			s.handleCopySearchPromptLocked(ms, cc, action, area)
			return keyResult{}
		}
		if prevMode == input.ModePickerSearch {
			if cc.picker != nil && utf8.RuneCountInString(cc.picker.query) < 64 {
				cc.picker.query += action.Text
				cc.picker.refilter(true)
			}
			ms.markDirty()
			return keyResult{}
		}
		limit := maxWindowNameRunes
		if prevMode == input.ModeRenameSession || prevMode == input.ModeNewSession {
			limit = maxSessionNameRunes
		}
		if utf8.RuneCountInString(cc.renameBuf)+utf8.RuneCountInString(action.Text) <= limit {
			cc.renameBuf += action.Text
		}
		ms.markDirty()

	case input.ActionPromptBackspace:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}
		if prevMode == input.ModeCopySearch {
			s.handleCopySearchPromptLocked(ms, cc, action, area)
			return keyResult{}
		}
		if prevMode == input.ModePickerSearch {
			if cc.picker != nil && cc.picker.query != "" {
				_, size := utf8.DecodeLastRuneInString(cc.picker.query)
				cc.picker.query = cc.picker.query[:len(cc.picker.query)-size]
				cc.picker.refilter(true)
			}
			ms.markDirty()
			return keyResult{}
		}
		if cc.renameBuf != "" {
			_, size := utf8.DecodeLastRuneInString(cc.renameBuf)
			cc.renameBuf = cc.renameBuf[:len(cc.renameBuf)-size]
		}
		ms.markDirty()

	case input.ActionPromptClear:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}
		if prevMode == input.ModeCopySearch {
			s.handleCopySearchPromptLocked(ms, cc, action, area)
			return keyResult{}
		}
		if prevMode == input.ModePickerSearch {
			if cc.picker != nil {
				cc.picker.query = ""
				cc.picker.refilter(true)
			}
			ms.markDirty()
			return keyResult{}
		}
		cc.renameBuf = ""
		ms.markDirty()

	case input.ActionPromptCancel:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}
		if prevMode == input.ModeCopySearch {
			s.handleCopySearchPromptLocked(ms, cc, action, area)
			return keyResult{}
		}
		cc.renameBuf = ""
		ms.markDirty()

	case input.ActionPromptCommit:
		if prevMode == input.ModeCommandPrompt {
			return handleCommandPromptKeyLocked(ms, cc, action)
		}
		if prevMode == input.ModeCopySearch {
			s.handleCopySearchPromptLocked(ms, cc, action, area)
			return keyResult{}
		}
		val := strings.TrimSpace(cc.renameBuf)
		cc.renameBuf = ""
		if prevMode == input.ModeRenameSession {
			return keyResult{renameSession: &val}
		}
		if prevMode == input.ModeNewSession {
			return keyResult{newSession: &val}
		}
		if prevMode == input.ModeRenameWindow {
			if val != "" {
				if utf8.RuneCountInString(val) > maxWindowNameRunes {
					rs := []rune(val)
					val = string(rs[:maxWindowNameRunes])
				}
				if w := ms.sess.ActiveWindow(); w != nil {
					w.Name = val
				}
			}
			ms.markDirty()
		}

	case input.ActionOpenSessionPicker:
		cc.notice = ""
		return keyResult{openPicker: "session"}

	case input.ActionOpenWindowPicker:
		cc.notice = ""
		return keyResult{openPicker: "window"}

	case input.ActionPickerSearchStart:
		if cc.picker != nil {
			cc.picker.searchMode = true
			ms.markDirty()
		}

	case input.ActionPickerSearchEscape:
		if cc.picker != nil && cc.picker.query != "" {
			// Two-step Esc: 1st Esc clears query and returns to nav mode showing all items.
			cc.picker.query = ""
			cc.picker.searchMode = false
			cc.picker.refilter(true)
			cc.handler.EnterPicker()
		} else {
			// 2nd Esc (or Esc on empty query) closes popup completely.
			cc.picker = nil
			cc.handler.Reset()
		}
		ms.markDirty()

	case input.ActionPickerMove:
		if cc.picker != nil && len(cc.picker.filtered) > 0 {
			n := len(cc.picker.filtered)
			cc.picker.selected = (cc.picker.selected + action.Index + n) % n
			ms.markDirty()
		}

	case input.ActionPickerCancel:
		cc.picker = nil
		ms.markDirty()

	case input.ActionPickerNewSession:
		if cc.picker != nil && cc.picker.isSessionPicker {
			cc.picker = nil
			cc.renameBuf = ""
			cc.notice = ""
			cc.handler.EnterNewSession()
			ms.markDirty()
		}

	case input.ActionPickerSelect:
		if cc.picker == nil || len(cc.picker.filtered) == 0 {
			// Ignore Enter when search yields 0 matches so user can refine query.
			ms.markDirty()
			return keyResult{}
		}
		it := cc.picker.filtered[cc.picker.selected].entry
		cc.picker = nil
		cc.handler.Reset()
		ms.markDirty()
		return keyResult{switchTo: &switchTarget{
			sessionName: it.sessionName,
			windowIdx:   it.windowIdx,
		}}

	case input.ActionPickerJump:
		if cc.picker != nil && action.Index >= 0 && action.Index < len(cc.picker.filtered) {
			it := cc.picker.filtered[action.Index].entry
			cc.picker = nil
			ms.markDirty()
			return keyResult{switchTo: &switchTarget{
				sessionName: it.sessionName,
				windowIdx:   it.windowIdx,
			}}
		}
		cc.picker = nil
		ms.markDirty()
	}

	return keyResult{}
}

func (s *Server) openPicker(curMS *managedSession, cc *clientConn, kind string) {
	s.mu.Lock()
	names := s.sortedSessionNamesLocked()
	sessions := make([]*managedSession, 0, len(names))
	for _, n := range names {
		sessions = append(sessions, s.sessions[n])
	}
	s.mu.Unlock()

	var items []pickerEntry
	selected := 0
	title := "Sessions"

	if kind == "session" {
		for _, ms := range sessions {
			ms.mu.Lock()
			if !ms.closed {
				isAct := ms == curMS
				if isAct {
					selected = len(items)
				}
				items = append(items, pickerEntry{
					sessionName: ms.name,
					windowIdx:   -1,
					label:       ms.name,
					meta:        fmt.Sprintf("%dw %dc", len(ms.sess.Windows), len(ms.clients)),
					active:      isAct,
				})
			}
			ms.mu.Unlock()
		}
	} else {
		title = "Windows"
		for _, ms := range sessions {
			ms.mu.Lock()
			if !ms.closed {
				for wi, win := range ms.sess.Windows {
					isAct := ms == curMS && wi == ms.sess.Active
					if isAct {
						selected = len(items)
					}
					items = append(items, pickerEntry{
						sessionName: ms.name,
						windowIdx:   wi,
						label:       fmt.Sprintf("[%s] %d:%s", ms.name, wi+ms.cfg.BaseIndex, win.Name),
						meta:        fmt.Sprintf("%dp", len(win.Panes)),
						active:      isAct,
					})
				}
			}
			ms.mu.Unlock()
		}
	}

	if len(items) == 0 {
		return
	}
	curMS.mu.Lock()
	if !curMS.closed {
		cc.picker = newPickerState(title, kind == "session", items, selected)
		cc.handler.EnterPicker()
		curMS.markDirty()
	}
	curMS.mu.Unlock()
}

func (s *Server) createAndSwitchSession(oldMS *managedSession, cc *clientConn, rawName string) (*managedSession, error) {
	name := strings.TrimSpace(rawName)
	if utf8.RuneCountInString(name) > maxSessionNameRunes {
		return nil, fmt.Errorf("session name too long (max %d)", maxSessionNameRunes)
	}

	// Fast upfront check avoids spawning a PTY/shell when name is already taken.
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return nil, errors.New("server is shutting down")
	}
	if name != "" {
		if _, exists := s.sessions[name]; exists {
			s.mu.Unlock()
			return nil, fmt.Errorf("duplicate session: %s", name)
		}
	}
	s.mu.Unlock()

	// Snapshot active pane CWD, client dimensions, and env without holding s.mu during process spawn.
	oldMS.mu.Lock()
	if oldMS.closed {
		oldMS.mu.Unlock()
		return nil, errors.New("current session closed")
	}
	dir := ""
	if ap := oldMS.sess.ActivePane(); ap != nil {
		dir = ap.CWD()
	}
	cols, rows := cc.cols, cc.rows
	env := oldMS.env
	oldMS.mu.Unlock()

	if cols < 1 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}
	if len(env) == 0 {
		env = os.Environ()
	}

	cfg := s.configSnapshot()
	newMS := &managedSession{
		name:      name,
		createdAt: time.Now(),
		cfg:       cfg,
		env:       env,
		clients:   make(map[*clientConn]struct{}),
		effCols:   cols,
		effRows:   rows,
		onWake:    s.wake,
	}

	sess, err := session.NewWithDir(name, newMS.paneAreaLocked(), dir, env, newMS.markDirty, func(paneID int) {
		s.handlePaneExit(newMS, paneID)
	})
	if err != nil {
		return nil, err
	}
	if cfg.DefaultShell != "" {
		sess.SetDefaultShell(cfg.DefaultShell)
	}
	if cfg.HistoryLimit > 0 {
		sess.SetHistoryLimit(cfg.HistoryLimit)
	}
	newMS.sess = sess

	abortNew := func(err error) (*managedSession, error) {
		newMS.mu.Lock()
		newMS.closed = true
		newMS.mu.Unlock()
		sess.Close()
		return nil, err
	}

	// Atomically register newMS and move cc from oldMS -> newMS under s.mu -> ms.mu order.
	s.mu.Lock()
	if s.shuttingDown {
		s.mu.Unlock()
		return abortNew(errors.New("server is shutting down"))
	}
	finalName := name
	if finalName == "" {
		finalName = s.nextSessionNameLocked()
	} else if _, exists := s.sessions[finalName]; exists {
		s.mu.Unlock()
		return abortNew(fmt.Errorf("duplicate session: %s", finalName))
	}

	oldMS.mu.Lock()
	if _, attached := oldMS.clients[cc]; !attached {
		oldMS.mu.Unlock()
		s.mu.Unlock()
		return abortNew(errors.New("client detached"))
	}
	delete(oldMS.clients, cc)
	if !oldMS.closed {
		oldMS.recomputeSizeLocked()
		oldMS.markDirty()
	}
	oldMS.mu.Unlock()

	newMS.mu.Lock()
	newMS.name = finalName
	newMS.sess.Name = finalName
	cc.lastGrid = nil
	cc.copyMode = nil
	cc.dragNode = nil
	cc.picker = nil
	newMS.clients[cc] = struct{}{}
	newMS.markDirty()
	newMS.mu.Unlock()

	s.sessions[finalName] = newMS
	s.mu.Unlock()

	_ = cc.send(protocol.MsgAttached, protocol.EncodeString(finalName))
	s.flushSession(oldMS, time.Now())
	return newMS, nil
}

func (s *Server) renameSession(ms *managedSession, rawName string) error {
	newName := strings.TrimSpace(rawName)
	if newName == "" {
		return errors.New("session name cannot be empty")
	}
	if utf8.RuneCountInString(newName) > maxSessionNameRunes {
		return fmt.Errorf("session name too long (max %d)", maxSessionNameRunes)
	}

	s.mu.Lock()
	curName := ms.name
	if newName == curName {
		s.mu.Unlock()
		return nil
	}
	if _, exists := s.sessions[newName]; exists {
		s.mu.Unlock()
		return fmt.Errorf("duplicate session: %s", newName)
	}
	if cur, ok := s.sessions[curName]; !ok || cur != ms {
		s.mu.Unlock()
		return errors.New("session no longer exists")
	}
	delete(s.sessions, curName)
	s.sessions[newName] = ms

	ms.mu.Lock()
	ms.name = newName
	ms.sess.Name = newName
	clients := make([]*clientConn, 0, len(ms.clients))
	for c := range ms.clients {
		clients = append(clients, c)
	}
	ms.markDirty()
	ms.mu.Unlock()
	s.mu.Unlock()

	payload := protocol.EncodeString(newName)
	for _, c := range clients {
		_ = c.send(protocol.MsgAttached, payload)
	}
	return nil
}

func (s *Server) switchClientSession(oldMS *managedSession, cc *clientConn, target switchTarget) *managedSession {
	s.mu.Lock()
	names := s.sortedSessionNamesLocked()
	if len(names) == 0 {
		s.mu.Unlock()
		return nil
	}

	var targetMS *managedSession
	if target.sessionName != "" {
		targetMS = s.sessions[target.sessionName]
	} else {
		curIdx := -1
		for i, n := range names {
			if s.sessions[n] == oldMS {
				curIdx = i
				break
			}
		}
		if curIdx < 0 {
			curIdx = 0
		}
		if len(names) == 1 && (target.pickFirstWin || target.pickLastWin) {
			s.mu.Unlock()
			oldMS.mu.Lock()
			if !oldMS.closed {
				area := oldMS.paneAreaLocked()
				if target.pickFirstWin {
					oldMS.sess.NextWindow(area)
				} else {
					oldMS.sess.PrevWindow(area)
				}
				oldMS.markDirty()
			}
			oldMS.mu.Unlock()
			return oldMS
		}
		nextIdx := (curIdx + target.sessionOffset + len(names)) % len(names)
		targetMS = s.sessions[names[nextIdx]]
	}

	if targetMS == nil {
		s.mu.Unlock()
		return nil
	}

	if targetMS == oldMS {
		s.mu.Unlock()
		oldMS.mu.Lock()
		if !oldMS.closed && target.windowIdx >= 0 {
			oldMS.sess.SelectWindow(target.windowIdx, oldMS.paneAreaLocked())
			oldMS.markDirty()
		}
		oldMS.mu.Unlock()
		return oldMS
	}

	oldMS.mu.Lock()
	delete(oldMS.clients, cc)
	if !oldMS.closed {
		oldMS.recomputeSizeLocked()
		oldMS.markDirty()
	}
	oldMS.mu.Unlock()

	targetMS.mu.Lock()
	if targetMS.closed {
		targetMS.mu.Unlock()
		s.mu.Unlock()
		return nil
	}
	cc.lastGrid = nil
	cc.copyMode = nil
	cc.dragNode = nil
	targetMS.clients[cc] = struct{}{}
	targetMS.recomputeSizeLocked()
	area := targetMS.paneAreaLocked()
	switch {
	case target.windowIdx >= 0:
		targetMS.sess.SelectWindow(target.windowIdx, area)
	case target.pickFirstWin && len(targetMS.sess.Windows) > 0:
		targetMS.sess.SelectWindow(0, area)
	case target.pickLastWin && len(targetMS.sess.Windows) > 0:
		targetMS.sess.SelectWindow(len(targetMS.sess.Windows)-1, area)
	}
	newName := targetMS.name
	targetMS.markDirty()
	targetMS.mu.Unlock()
	s.mu.Unlock()

	_ = cc.send(protocol.MsgAttached, protocol.EncodeString(newName))
	s.flushSession(oldMS, time.Now())
	return targetMS
}

func (s *Server) handlePaneExit(ms *managedSession, paneID int) {
	ms.mu.Lock()
	if ms.closed {
		ms.mu.Unlock()
		return
	}
	for c := range ms.clients {
		if paneID == c.pendingKillID && c.handler.Mode() == input.ModeConfirmKill {
			c.handler.Reset()
			c.pendingKillID = -1
		}
		if c.copyMode != nil && c.copyMode.paneID == paneID {
			c.copyMode = nil
			if m := c.handler.Mode(); m == input.ModeCopy || m == input.ModeCopySearch {
				c.handler.Reset()
			}
		}
	}
	empty, _ := ms.sess.RemovePane(paneID, ms.paneAreaLocked())
	ms.markDirty()
	ms.mu.Unlock()

	if empty {
		s.removeAndCloseSession(ms, protocol.MsgSessionClosed)
		return
	}
	s.flushSession(ms, time.Now())
}

func (s *Server) detachClient(ms *managedSession, cc *clientConn) {
	ms.mu.Lock()
	if _, ok := ms.clients[cc]; !ok {
		ms.mu.Unlock()
		return
	}
	delete(ms.clients, cc)
	if !ms.closed {
		ms.recomputeSizeLocked()
		ms.markDirty()
	}
	ms.mu.Unlock()
}

func (s *Server) removeAndCloseSession(ms *managedSession, notifyType protocol.Type) {
	s.mu.Lock()
	cur, ok := s.sessions[ms.name]
	if ok && cur == ms {
		delete(s.sessions, ms.name)
	}
	noSessions := len(s.sessions) == 0
	s.mu.Unlock()

	s.closeSession(ms, notifyType)

	if noSessions {
		go func() {
			time.Sleep(200 * time.Millisecond)
			s.mu.Lock()
			empty := len(s.sessions) == 0
			s.mu.Unlock()
			if empty {
				s.Shutdown()
			}
		}()
	}
}

func (s *Server) closeSession(ms *managedSession, notifyType protocol.Type) {
	ms.mu.Lock()
	if ms.closed {
		ms.mu.Unlock()
		return
	}
	ms.closed = true
	clients := make([]*clientConn, 0, len(ms.clients))
	for c := range ms.clients {
		clients = append(clients, c)
	}
	ms.clients = make(map[*clientConn]struct{})
	sess := ms.sess
	name := ms.name
	ms.mu.Unlock()

	if sess != nil {
		sess.Close()
	}

	payload := protocol.EncodeString(name)
	for _, c := range clients {
		_ = c.send(notifyType, payload)
		_ = c.conn.Close()
	}
}

func (s *Server) listSessions() []protocol.SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	names := s.sortedSessionNamesLocked()
	out := make([]protocol.SessionInfo, 0, len(names))
	for _, n := range names {
		ms := s.sessions[n]
		ms.mu.Lock()
		info := protocol.SessionInfo{
			Name:        ms.name,
			Windows:     uint16(len(ms.sess.Windows)),
			Clients:     uint16(len(ms.clients)),
			Width:       uint16(ms.effCols),
			Height:      uint16(ms.effRows),
			CreatedUnix: ms.createdAt.Unix(),
		}
		ms.mu.Unlock()
		out = append(out, info)
	}
	return out
}

func (s *Server) killSession(name string) error {
	s.mu.Lock()
	ms, ok := s.sessions[name]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("can't find session: %s", name)
	}
	delete(s.sessions, name)
	s.mu.Unlock()

	s.closeSession(ms, protocol.MsgSessionClosed)
	return nil
}
