package daemon

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/NikwaF/gomux/internal/config"
	"github.com/NikwaF/gomux/internal/ipc"
	"github.com/NikwaF/gomux/internal/protocol"
	gpty "github.com/NikwaF/gomux/internal/pty"
	"github.com/NikwaF/gomux/internal/ui"
)

// EnsureServer verifies a daemon is listening on endpoint, spawning one in the background if needed.
func EnsureServer(endpoint string) error {
	if endpoint == "" {
		endpoint = ipc.DefaultEndpoint()
	}
	if conn, err := ipc.Dial(endpoint, 250*time.Millisecond); err == nil {
		_ = conn.Close()
		return nil
	}
	if err := SpawnDaemon(endpoint); err != nil {
		return err
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := ipc.Dial(endpoint, 250*time.Millisecond); err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for gomux server at %s", endpoint)
}

func noServerErr(endpoint string) error {
	if endpoint == "" {
		endpoint = ipc.DefaultEndpoint()
	}
	return fmt.Errorf("no server running on %s", endpoint)
}

// ListSessions queries active sessions from the daemon.
func ListSessions(endpoint string) ([]protocol.SessionInfo, error) {
	conn, err := ipc.Dial(endpoint, time.Second)
	if err != nil {
		return nil, noServerErr(endpoint)
	}
	defer conn.Close()

	if err := protocol.WriteMessage(conn, protocol.MsgListSessions, nil); err != nil {
		return nil, err
	}
	mt, payload, err := protocol.ReadMessage(conn)
	if err != nil {
		return nil, err
	}
	if mt == protocol.MsgError {
		msg, _ := protocol.DecodeString(payload)
		return nil, errors.New(msg)
	}
	if mt != protocol.MsgSessionList {
		return nil, fmt.Errorf("unexpected response type %d", mt)
	}
	return protocol.DecodeSessionList(payload)
}

// KillSession terminates a single named session on the daemon.
func KillSession(endpoint, name string) error {
	return simpleRPC(endpoint, protocol.MsgKillSession, protocol.EncodeString(name))
}

// RenameSession renames an existing session on the daemon.
func RenameSession(endpoint, oldName, newName string) error {
	return simpleRPC(endpoint, protocol.MsgRenameSession, protocol.EncodeRenameSession(protocol.RenameSessionReq{
		OldName: oldName,
		NewName: newName,
	}))
}

// SendKeys forwards scripted keys into the target session's active pane.
func SendKeys(endpoint, target string, keys []string) error {
	return simpleRPC(endpoint, protocol.MsgSendKeys, protocol.EncodeSendKeys(protocol.SendKeysReq{
		Target: target,
		Keys:   keys,
	}))
}

// SplitWindow splits the active pane in target session (vertical=true for `-h` side-by-side).
func SplitWindow(endpoint, target string, horizontal bool) error {
	axis := uint8(0) // side-by-side (tmux -h)
	if !horizontal {
		axis = 1 // top/bottom (tmux -v)
	}
	return simpleRPC(endpoint, protocol.MsgSplitWindow, protocol.EncodeSplitWindow(protocol.SplitWindowReq{
		Target: target,
		Axis:   axis,
	}))
}

// NewWindow creates a new window inside target session.
func NewWindow(endpoint, target string) error {
	return simpleRPC(endpoint, protocol.MsgNewWindow, protocol.EncodeString(target))
}

// SourceFile reloads config from path (defaulting to ~/.gomux.conf / $GOMUX_CONFIG)
// live across the running daemon and every active session.
func SourceFile(endpoint, path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		p = config.DefaultPath()
	} else {
		p = config.ExpandPath(p)
		if !filepath.IsAbs(p) {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
		}
	}
	return simpleRPC(endpoint, protocol.MsgSourceFile, protocol.EncodeString(p))
}

// KillServer terminates the daemon and all sessions.
func KillServer(endpoint string) error {
	return simpleRPC(endpoint, protocol.MsgKillServer, nil)
}

func simpleRPC(endpoint string, msgType protocol.Type, payload []byte) error {
	conn, err := ipc.Dial(endpoint, time.Second)
	if err != nil {
		return noServerErr(endpoint)
	}
	defer conn.Close()

	if err := protocol.WriteMessage(conn, msgType, payload); err != nil {
		return err
	}
	mt, resp, err := protocol.ReadMessage(conn)
	if err != nil {
		return err
	}
	if mt == protocol.MsgError {
		msg, _ := protocol.DecodeString(resp)
		return errors.New(msg)
	}
	return nil
}

// RunNew ensures the daemon is running, creates a new session, and attaches the thin UI client.
func RunNew(endpoint, name string) error {
	if gpty.IsNested(os.Environ()) {
		fmt.Fprintln(os.Stderr, "gomux: warning: starting nested gomux session (GOMUX is already set)")
	}
	if err := EnsureServer(endpoint); err != nil {
		return err
	}
	return runInteractive(endpoint, true, name)
}

// RunAttach attaches the thin UI client to an existing session.
func RunAttach(endpoint, name string) error {
	if gpty.IsNested(os.Environ()) {
		fmt.Fprintln(os.Stderr, "gomux: warning: attaching inside a nested gomux session (GOMUX is already set)")
	}
	return runInteractive(endpoint, false, name)
}

type serverMsg struct {
	msgType protocol.Type
	payload []byte
	err     error
}

func runInteractive(endpoint string, isNew bool, name string) error {
	conn, err := ipc.Dial(endpoint, 2*time.Second)
	if err != nil {
		return noServerErr(endpoint)
	}
	defer conn.Close()

	cfg, _ := config.Load("")
	notice, err := runClientUI(conn, isNew, name, cfg.Mouse)
	if notice != "" {
		fmt.Println(notice)
	}
	return err
}

func runClientUI(conn net.Conn, isNew bool, name string, enableMouse bool) (notice string, retErr error) {
	screen, err := tcell.NewScreen()
	if err != nil {
		return "", fmt.Errorf("create screen: %w", err)
	}
	if err := screen.Init(); err != nil {
		return "", fmt.Errorf("init screen: %w", err)
	}

	defer func() {
		r := recover()
		screen.Fini()
		if r != nil {
			retErr = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()

	screen.EnablePaste()
	if enableMouse {
		screen.EnableMouse(tcell.MouseDragEvents)
	}
	screen.Clear()

	cols, rows := screen.Size()
	if cols < 1 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	if isNew {
		cwd, _ := os.Getwd()
		payload := protocol.EncodeNewSession(protocol.NewSessionReq{
			Name: name,
			Cols: uint16(cols),
			Rows: uint16(rows),
			Dir:  cwd,
			Env:  os.Environ(),
		})
		if err := protocol.WriteMessage(conn, protocol.MsgNewSession, payload); err != nil {
			return "", err
		}
	} else {
		payload := protocol.EncodeAttach(protocol.AttachReq{
			Name: name,
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		if err := protocol.WriteMessage(conn, protocol.MsgAttach, payload); err != nil {
			return "", err
		}
	}

	serverCh := make(chan serverMsg, 32)
	go func() {
		for {
			mt, p, err := protocol.ReadMessage(conn)
			serverCh <- serverMsg{msgType: mt, payload: p, err: err}
			if err != nil {
				return
			}
		}
	}()

	sessionName := name
	pasting := false
	var pasteBuf strings.Builder
	events := screen.EventQ()

	for {
		select {
		case msg := <-serverCh:
			if msg.err != nil {
				if errors.Is(msg.err, io.EOF) || errors.Is(msg.err, net.ErrClosed) {
					return fmt.Sprintf("[lost server (session %s)]", sessionName), nil
				}
				return "", msg.err
			}

			switch msg.msgType {
			case protocol.MsgAttached:
				if s, err := protocol.DecodeString(msg.payload); err == nil {
					sessionName = s
				}

			case protocol.MsgDetached:
				if s, err := protocol.DecodeString(msg.payload); err == nil {
					sessionName = s
				}
				return fmt.Sprintf("[detached (from session %s)]", sessionName), nil

			case protocol.MsgSessionClosed:
				if s, err := protocol.DecodeString(msg.payload); err == nil {
					sessionName = s
				}
				return fmt.Sprintf("[exited (session %s)]", sessionName), nil

			case protocol.MsgClipboard:
				if txt, err := protocol.DecodeString(msg.payload); err == nil {
					screen.SetClipboard([]byte(txt))
				}

			case protocol.MsgSetMouse:
				if len(msg.payload) > 0 && msg.payload[0] != 0 {
					screen.EnableMouse(tcell.MouseDragEvents)
				} else {
					screen.DisableMouse()
				}

			case protocol.MsgError:
				txt, _ := protocol.DecodeString(msg.payload)
				return "", errors.New(txt)

			case protocol.MsgFrameSnapshot, protocol.MsgFrameDiff:
				frame, err := protocol.DecodeFrame(msg.payload)
				if err != nil {
					continue
				}
				ui.ApplyFrame(screen, msg.msgType, frame)
			}

		case ev, ok := <-events:
			if !ok {
				return "", nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				w, h := e.Size()
				if w > 0 && h > 0 {
					payload := protocol.EncodeResize(protocol.ResizeReq{
						Cols: uint16(w),
						Rows: uint16(h),
					})
					if err := protocol.WriteMessage(conn, protocol.MsgResize, payload); err != nil {
						return "", err
					}
					screen.Sync()
				}

			case *tcell.EventMouse:
				x, y := e.Position()
				payload := protocol.EncodeMouse(protocol.MouseReq{
					X:       int16(x),
					Y:       int16(y),
					Buttons: uint16(e.Buttons()),
					Mod:     uint8(e.Modifiers()),
				})
				if err := protocol.WriteMessage(conn, protocol.MsgMouse, payload); err != nil {
					return "", err
				}

			case *tcell.EventPaste:
				if e.Start() {
					pasting = true
					pasteBuf.Reset()
				} else if e.End() {
					pasting = false
					if pasteBuf.Len() > 0 {
						_ = protocol.WriteMessage(conn, protocol.MsgPaste, protocol.EncodeString(pasteBuf.String()))
						pasteBuf.Reset()
					}
				}

			case *tcell.EventKey:
				if pasting {
					switch e.Key() {
					case tcell.KeyRune:
						pasteBuf.WriteString(e.Str())
					case tcell.KeyEnter:
						pasteBuf.WriteByte('\n')
					case tcell.KeyTab:
						pasteBuf.WriteByte('\t')
					}
					continue
				}
				payload := protocol.EncodeKey(protocol.KeyReq{
					Key: int32(e.Key()),
					Str: e.Str(),
					Mod: uint8(e.Modifiers()),
				})
				if err := protocol.WriteMessage(conn, protocol.MsgKey, payload); err != nil {
					return "", err
				}
			}
		}
	}
}
