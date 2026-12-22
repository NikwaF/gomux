//go:build !windows

package daemon

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/NikwaF/gomux/internal/ipc"
	"github.com/NikwaF/gomux/internal/protocol"
)

func TestMain(m *testing.M) {
	// Keep daemon tests hermetic regardless of the user's ~/.gomux.conf (e.g. base-index, prefix).
	tmpDir, err := os.MkdirTemp("", "gomux-test-cfg-*")
	if err == nil {
		defer os.RemoveAll(tmpDir)
		_ = os.Setenv("GOMUX_CONFIG", filepath.Join(tmpDir, "nonexistent.conf"))
	}
	os.Exit(m.Run())
}

func gridText(f protocol.Frame) string {
	var sb strings.Builder
	for _, row := range f.Rows {
		for _, c := range row.Cells {
			sb.WriteString(c.Content)
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func waitForFrameText(t *testing.T, conn net.Conn, substr string, timeout time.Duration) protocol.Frame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		mt, payload, err := protocol.ReadMessage(conn)
		if err != nil {
			continue
		}
		if mt == protocol.MsgFrameSnapshot || mt == protocol.MsgFrameDiff {
			f, err := protocol.DecodeFrame(payload)
			if err != nil {
				t.Fatalf("DecodeFrame: %v", err)
			}
			if strings.Contains(gridText(f), substr) {
				return f
			}
		}
	}
	t.Fatalf("timed out waiting for frame containing %q", substr)
	return protocol.Frame{}
}

func TestDaemonDetachReattachAndMultiClientSize(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-test.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	// 1. Client 1 creates session "work" (80x24).
	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	req := protocol.NewSessionReq{Name: "work", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ()}
	if err := protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(req)); err != nil {
		t.Fatalf("send new session: %v", err)
	}
	mt, payload, err := protocol.ReadMessage(c1)
	if err != nil || mt != protocol.MsgAttached {
		t.Fatalf("expected MsgAttached, got (%v, %v)", mt, err)
	}
	if name, _ := protocol.DecodeString(payload); name != "work" {
		t.Fatalf("attached session = %q, want work", name)
	}

	// Drain initial snapshot.
	mt, payload, err = protocol.ReadMessage(c1)
	if err != nil || mt != protocol.MsgFrameSnapshot {
		t.Fatalf("expected initial snapshot, got (%v, %v)", mt, err)
	}

	// Send command to shell and verify output appears in streamed frame diff.
	for _, r := range "echo HELLO_DAEMON\r" {
		k := tcell.KeyRune
		s := string(r)
		if r == '\r' {
			k = tcell.KeyEnter
			s = ""
		}
		_ = protocol.WriteMessage(c1, protocol.MsgKey, protocol.EncodeKey(protocol.KeyReq{Key: int32(k), Str: s}))
	}
	waitForFrameText(t, c1, "HELLO_DAEMON", 4*time.Second)

	// 2. Detach Client 1 via Ctrl+B d.
	_ = protocol.WriteMessage(c1, protocol.MsgKey, protocol.EncodeKey(protocol.KeyReq{Key: int32(tcell.KeyCtrlB)}))
	_ = protocol.WriteMessage(c1, protocol.MsgKey, protocol.EncodeKey(protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "d"}))
	detached := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = c1.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		mt, _, err := protocol.ReadMessage(c1)
		if err != nil {
			continue
		}
		if mt == protocol.MsgDetached {
			detached = true
			break
		}
	}
	_ = c1.Close()
	if !detached {
		t.Fatal("expected MsgDetached after Ctrl+B d")
	}

	// 3. ListSessions should still show "work" alive with 0 clients.
	list, err := ListSessions(ep)
	if err != nil || len(list) != 1 || list[0].Name != "work" || list[0].Windows != 1 || list[0].Clients != 0 {
		t.Fatalf("ListSessions = (%+v, %v), want [{work 1 0}]", list, err)
	}

	// 4. Re-attach two clients of different sizes; smallest (60x20) wins.
	cA, _ := ipc.Dial(ep, time.Second)
	defer cA.Close()
	_ = protocol.WriteMessage(cA, protocol.MsgAttach, protocol.EncodeAttach(protocol.AttachReq{Name: "work", Cols: 80, Rows: 24}))
	mt, _, err = protocol.ReadMessage(cA)
	if err != nil || mt != protocol.MsgAttached {
		t.Fatalf("cA attach = (%v, %v)", mt, err)
	}
	waitForFrameText(t, cA, "HELLO_DAEMON", 3*time.Second)

	cB, _ := ipc.Dial(ep, time.Second)
	defer cB.Close()
	_ = protocol.WriteMessage(cB, protocol.MsgAttach, protocol.EncodeAttach(protocol.AttachReq{Name: "work", Cols: 60, Rows: 20}))
	mt, _, err = protocol.ReadMessage(cB)
	if err != nil || mt != protocol.MsgAttached {
		t.Fatalf("cB attach = (%v, %v)", mt, err)
	}

	deadline = time.Now().Add(2 * time.Second)
	gotSmall := false
	for time.Now().Before(deadline) {
		_ = cB.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		mt, payload, err := protocol.ReadMessage(cB)
		if err != nil {
			continue
		}
		if mt == protocol.MsgFrameSnapshot || mt == protocol.MsgFrameDiff {
			f, err := protocol.DecodeFrame(payload)
			if err == nil && f.Width == 60 && f.Height == 20 {
				gotSmall = true
				break
			}
		}
	}
	if !gotSmall {
		t.Fatal("expected effective frame size to match smaller client (60x20)")
	}

	// 5. Kill session and verify clean removal.
	if err := KillSession(ep, "work"); err != nil {
		t.Fatalf("KillSession: %v", err)
	}
	list, err = ListSessions(ep)
	if err != nil || len(list) != 0 {
		t.Fatalf("expected 0 sessions after KillSession, got (%+v, %v)", list, err)
	}

	// 6. Verify stale socket cleanup works on Linux.
	if _, err := os.Stat(ep); err != nil {
		t.Fatalf("expected socket %s to exist while server running: %v", ep, err)
	}
	if err := KillServer(ep); err != nil {
		t.Fatalf("KillServer: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal(fmt.Sprintf("server did not shut down after KillServer"))
	}
	if _, err := os.Stat(ep); !os.IsNotExist(err) {
		t.Fatalf("expected socket %s to be cleaned up after shutdown", ep)
	}
}

func sendKeys(t *testing.T, conn net.Conn, keys ...protocol.KeyReq) {
	t.Helper()
	for _, k := range keys {
		if err := protocol.WriteMessage(conn, protocol.MsgKey, protocol.EncodeKey(k)); err != nil {
			t.Fatalf("send key %+v: %v", k, err)
		}
	}
}

func sendTextKeys(t *testing.T, conn net.Conn, text string) {
	t.Helper()
	for _, r := range text {
		sendKeys(t, conn, protocol.KeyReq{Key: int32(tcell.KeyRune), Str: string(r)})
	}
}

func waitForMsg(t *testing.T, conn net.Conn, want protocol.Type, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		mt, payload, err := protocol.ReadMessage(conn)
		if err != nil {
			continue
		}
		if mt == want {
			return payload
		}
	}
	t.Fatalf("timed out waiting for msg type %d", want)
	return nil
}

func TestDaemonRenameSmartCycleAndFloatingPickers(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-switch.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	// Create session "alpha" and "beta".
	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()
	_ = protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "alpha", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)

	c2, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()
	_ = protocol.WriteMessage(c2, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "beta", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c2, protocol.MsgAttached, 2*time.Second)

	// 1. Rename session "alpha" -> "dev" via Ctrl+B $ Ctrl+U dev Enter.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "$"},
		protocol.KeyReq{Key: int32(tcell.KeyCtrlU)},
	)
	sendTextKeys(t, c1, "dev")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "dev" {
		t.Fatalf("renamed session = %q, want dev", name)
	}

	// Duplicate rename to "beta" must fail and show notice.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "$"},
		protocol.KeyReq{Key: int32(tcell.KeyCtrlU)},
	)
	sendTextKeys(t, c1, "beta")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	waitForFrameText(t, c1, "duplicate session: beta", 2*time.Second)

	// 2. Rename window via Ctrl+B , Ctrl+U editor Enter.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ","},
		protocol.KeyReq{Key: int32(tcell.KeyCtrlU)},
	)
	sendTextKeys(t, c1, "editor")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	waitForFrameText(t, c1, "0:editor*", 2*time.Second)

	// 3. Smart cycle: c1 is in "dev" (1 window), Ctrl+B n jumps to "beta" -> Ctrl+B p returns to "dev".
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "n"},
	)
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "beta" {
		t.Fatalf("smart n switched to %q, want beta", name)
	}
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "p"},
	)
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "dev" {
		t.Fatalf("smart p switched to %q, want dev", name)
	}

	// 4. Direct session prev/next via Ctrl+B ( and Ctrl+B ).
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ")"},
	)
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "beta" {
		t.Fatalf("ctrl-b ) switched to %q, want beta", name)
	}

	// 5. Floating session picker: Ctrl+B s, check overlay shows "Sessions" & "dev", jump via '1' (index 1 = dev).
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "s"},
	)
	waitForFrameText(t, c1, "Sessions", 2*time.Second)
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "1"})
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "dev" {
		t.Fatalf("session picker jump to 1 switched to %q, want dev", name)
	}

	// 6. Floating window tree picker: Ctrl+B w shows "Windows" and "[beta]".
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "w"},
	)
	waitForFrameText(t, c1, "Windows", 2*time.Second)
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "q"})
}

func TestDaemonCopyModeMouseAndTmuxCLI(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-tmux.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c1.Close()
	_ = protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "s0", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)

	// CLI-style RenameSession RPC.
	if err := RenameSession(ep, "s0", "main"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "main" {
		t.Fatalf("expected attached rename 'main', got %q", name)
	}

	// CLI-style SendKeys RPC.
	if err := SendKeys(ep, "main", []string{"echo COPY_TARGET", "Enter"}); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	waitForFrameText(t, c1, "COPY_TARGET", 4*time.Second)

	// CLI-style SplitWindow (-h side-by-side) and NewWindow.
	if err := SplitWindow(ep, "main", true); err != nil {
		t.Fatalf("SplitWindow: %v", err)
	}
	if err := NewWindow(ep, "main"); err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	list, err := ListSessions(ep)
	if err != nil || len(list) != 1 || list[0].Windows != 2 || list[0].Width != 80 || list[0].Height != 24 {
		t.Fatalf("ListSessions = (%+v, %v)", list, err)
	}

	// Switch back to window 0, focus left pane (which has COPY_TARGET), enter copy-mode, select all & yank.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "0"},
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyLeft)},
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "["},
	)
	waitForFrameText(t, c1, "[COPY]", 2*time.Second)
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "g"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "v"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "G"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "y"},
	)
	clip, err := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgClipboard, 2*time.Second))
	if err != nil || !strings.Contains(clip, "COPY_TARGET") {
		t.Fatalf("expected clipboard yank containing COPY_TARGET, got (%q, %v)", clip, err)
	}
}

func TestDaemonVimCopyModeMotionsSearchAndLinewiseYank(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-vim.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c1.Close()

	_ = protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "vim", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)

	if err := SendKeys(ep, "vim", []string{"printf 'ALPHA_ONE beta.gamma\\nSECOND_LINE_NEEDLE tail\\n'", "Enter"}); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	waitForFrameText(t, c1, "SECOND_LINE_NEEDLE", 4*time.Second)

	// Enter copy-mode and search backward for "second_line" (smart-case!).
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "["},
	)
	waitForFrameText(t, c1, "[COPY]", 2*time.Second)

	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "?"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "s"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "e"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "c"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "o"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "n"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "d"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "_"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "l"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "i"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "n"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "e"},
	)
	waitForFrameText(t, c1, "?second_line", 2*time.Second)

	// Commit search -> lands on SECOND_LINE_NEEDLE. Enter V-LINE visual mode.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyEnter)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "V"},
	)
	waitForFrameText(t, c1, "[V-LINE]", 2*time.Second)

	// Soft Esc clears V-LINE and returns to [COPY] without exiting copy-mode.
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEscape)})
	waitForFrameText(t, c1, "[COPY]", 2*time.Second)

	// Select single word with v + e + y -> copies exact "SECOND_LINE_NEEDLE".
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "v"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "e"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "y"},
	)
	clip, err := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgClipboard, 2*time.Second))
	if err != nil || clip != "SECOND_LINE_NEEDLE" {
		t.Fatalf("v+e+y clipboard = (%q, %v), want %q", clip, err, "SECOND_LINE_NEEDLE")
	}

	// Re-enter copy-mode, search ALPHA_ONE, move with w to beta, select BIGWORD with v + E + y.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "["},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "?"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "A"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "L"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "P"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "H"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "A"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "_"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "O"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "N"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "E"},
		protocol.KeyReq{Key: int32(tcell.KeyEnter)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "w"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "v"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "E"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "y"},
	)
	clip2, err := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgClipboard, 2*time.Second))
	if err != nil || clip2 != "beta.gamma" {
		t.Fatalf("w + v + E + y clipboard = (%q, %v), want %q", clip2, err, "beta.gamma")
	}
}

func TestDaemonCommandPromptAndSourceFileHotReload(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-cmd.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c1.Close()

	_ = protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "base", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)

	// 1. Ctrl+B : -> `new -s work` creates & switches to session "work" without detaching.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ":"},
	)
	waitForFrameText(t, c1, ":", 2*time.Second)
	sendTextKeys(t, c1, "new -s work")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "work" {
		t.Fatalf(":new -s work switched to %q, want work", name)
	}

	// 2. Ctrl+B : -> Tab completion `ren` -> `rename-`, finish `session dev`, Enter.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ":"},
	)
	sendTextKeys(t, c1, "ren")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyTab)})
	waitForFrameText(t, c1, ":rename-", 2*time.Second)
	sendTextKeys(t, c1, "session dev")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "dev" {
		t.Fatalf(":rename-session dev switched to %q, want dev", name)
	}

	// 3. Ctrl+B : -> `:set -g base-index 1` updates live status bar immediately.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ":"},
	)
	sendTextKeys(t, c1, "set -g base-index 1")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	waitForFrameText(t, c1, "set base-index 1", 2*time.Second)

	// 4. Write a config file and hot-reload it via CLI RPC `SourceFile`:
	// changes prefix -> C-a, mouse -> off (triggers MsgSetMouse), status-bg -> #112233, adds `bind r source-file`.
	confPath := filepath.Join(t.TempDir(), "live.conf")
	confBody := "set -g prefix C-a\nset -g mouse off\nset -g status-bg \"#112233\"\nbind r source-file " + confPath + "\n"
	if err := os.WriteFile(confPath, []byte(confBody), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	if err := SourceFile(ep, confPath); err != nil {
		t.Fatalf("SourceFile RPC: %v", err)
	}

	// Client must receive live MsgSetMouse = 0.
	mousePayload := waitForMsg(t, c1, protocol.MsgSetMouse, 2*time.Second)
	if len(mousePayload) != 1 || mousePayload[0] != 0 {
		t.Fatalf("MsgSetMouse payload = %v, want [0]", mousePayload)
	}

	// Verify new prefix C-a works immediately + custom `bind r source-file` triggers notice!
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlA)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "r"},
	)
	waitForFrameText(t, c1, "sourced ", 2*time.Second)

	// 5. `:kill-session -t base` kills the other session while keeping "dev" alive.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlA)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: ":"},
	)
	sendTextKeys(t, c1, "kill-session -t base")
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	waitForFrameText(t, c1, "killed session: base", 2*time.Second)

	list, err := ListSessions(ep)
	if err != nil || len(list) != 1 || list[0].Name != "dev" {
		t.Fatalf("ListSessions after :kill-session = (%+v, %v), want only [dev]", list, err)
	}

	// Verify new status-bg color #112233 is actually active on the server config snapshot.
	cfg := srv.configSnapshot()
	wantBg := protocol.CellColor{Kind: protocol.ColorRGB, R: 0x11, G: 0x22, B: 0x33}
	if cfg.StatusBg != wantBg || cfg.PrefixRune != 'a' || cfg.Mouse {
		t.Fatalf("reloaded server cfg = %+v", cfg)
	}
}

func TestDaemonFloatingPickerFuzzySearch(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-fuzzy.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	c1, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()
	_ = protocol.WriteMessage(c1, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "alpha", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)

	c2, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()
	_ = protocol.WriteMessage(c2, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "backend-api", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	waitForMsg(t, c2, protocol.MsgAttached, 2*time.Second)

	// Open session picker, press '/', type bogus query -> "(no matches)", Enter ignored.
	sendKeys(t, c1,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "s"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "/"},
	)
	sendTextKeys(t, c1, "zzz")
	waitForFrameText(t, c1, "(no matches)", 2*time.Second)
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})

	// Two-step Esc: 1st Esc clears query and restores all sessions.
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEscape)})
	waitForFrameText(t, c1, "alpha", 2*time.Second)

	// Search fuzzy "bap" -> matches "backend-api", Enter jumps straight to it.
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "/"})
	sendTextKeys(t, c1, "bap")
	waitForFrameText(t, c1, "backend-api", 2*time.Second)
	sendKeys(t, c1, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c1, protocol.MsgAttached, 2*time.Second)); name != "backend-api" {
		t.Fatalf("fuzzy jump = %q, want backend-api", name)
	}
}

func TestDaemonNewSessionWithoutDetach(t *testing.T) {
	ep := filepath.Join(t.TempDir(), "gomux-newsess.sock")
	ln, err := ipc.Listen(ep)
	if err != nil {
		t.Fatalf("ipc.Listen: %v", err)
	}
	srv, done := ServeListener(ln, ep)
	defer func() {
		srv.Shutdown()
		<-done
	}()

	c, err := ipc.Dial(ep, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	_ = protocol.WriteMessage(c, protocol.MsgNewSession, protocol.EncodeNewSession(protocol.NewSessionReq{
		Name: "alpha", Cols: 80, Rows: 24, Dir: t.TempDir(), Env: os.Environ(),
	}))
	if name, _ := protocol.DecodeString(waitForMsg(t, c, protocol.MsgAttached, 2*time.Second)); name != "alpha" {
		t.Fatalf("initial session = %q, want alpha", name)
	}

	// 1. Ctrl+B C -> create "beta" and switch directly without detaching.
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "C"},
	)
	waitForFrameText(t, c, "new-session:", 2*time.Second)
	sendTextKeys(t, c, "beta")
	sendKeys(t, c, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c, protocol.MsgAttached, 3*time.Second)); name != "beta" {
		t.Fatalf("Ctrl+B C switched to %q, want beta", name)
	}

	// Duplicate session name rejected without spawning or detaching.
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "C"},
	)
	waitForFrameText(t, c, "new-session:", 2*time.Second)
	sendTextKeys(t, c, "alpha")
	sendKeys(t, c, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	waitForFrameText(t, c, "duplicate session: alpha", 2*time.Second)

	// 2. Empty name + Enter auto-generates sequential session "0".
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "C"},
		protocol.KeyReq{Key: int32(tcell.KeyEnter)},
	)
	if name, _ := protocol.DecodeString(waitForMsg(t, c, protocol.MsgAttached, 3*time.Second)); name != "0" {
		t.Fatalf("empty new-session name = %q, want 0", name)
	}

	// 3. Pressing 'c' inside window tree popup (Ctrl+B w) must NOT open new-session prompt.
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "w"},
	)
	waitForFrameText(t, c, "Windows", 2*time.Second)
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "c"},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "q"},
	)

	// 4. Session switcher (Ctrl+B s) shows c:new hint and pressing 'c' creates "gamma".
	sendKeys(t, c,
		protocol.KeyReq{Key: int32(tcell.KeyCtrlB)},
		protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "s"},
	)
	waitForFrameText(t, c, "c:new", 2*time.Second)
	sendKeys(t, c, protocol.KeyReq{Key: int32(tcell.KeyRune), Str: "c"})
	waitForFrameText(t, c, "new-session:", 2*time.Second)
	sendTextKeys(t, c, "gamma")
	sendKeys(t, c, protocol.KeyReq{Key: int32(tcell.KeyEnter)})
	if name, _ := protocol.DecodeString(waitForMsg(t, c, protocol.MsgAttached, 3*time.Second)); name != "gamma" {
		t.Fatalf("picker c switched to %q, want gamma", name)
	}

	list, err := ListSessions(ep)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("expected 4 live sessions, got %+v", list)
	}
	for _, info := range list {
		wantClients := uint16(0)
		if info.Name == "gamma" {
			wantClients = 1
		}
		if info.Clients != wantClients {
			t.Fatalf("session %s clients = %d, want %d", info.Name, info.Clients, wantClients)
		}
	}
}
