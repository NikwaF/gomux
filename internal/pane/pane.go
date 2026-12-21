package pane

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	gpty "github.com/NikwaF/gomux/internal/pty"
	"github.com/NikwaF/gomux/internal/vt"
)

// Config configures a new Pane.
type Config struct {
	ID      int
	Shell   string
	Args    []string
	Dir     string
	Env     []string
	Cols    int
	Rows    int
	OnDirty func()
}

// Pane pairs a native PTY with a VT screen buffer and manages its I/O goroutines.
type Pane struct {
	ID int

	pty        gpty.PTY
	vt         *vt.Buffer
	initialDir string
	onDirty    func()

	done       chan struct{}
	readerDone chan struct{}
	exited     atomic.Bool
	closeOnce  sync.Once

	mu      sync.Mutex
	exitErr error
}

// Start creates a VT buffer, spawns the shell PTY, and starts I/O pumping goroutines.
func Start(cfg Config) (*Pane, error) {
	cols := cfg.Cols
	rows := cfg.Rows
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}

	dir := cfg.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}

	env := cfg.Env
	if len(env) == 0 {
		env = gpty.BuildEnv(os.Environ())
	}

	vbuf := vt.NewBuffer(cols, rows)

	proc, err := gpty.Start(gpty.Config{
		Shell: cfg.Shell,
		Args:  cfg.Args,
		Dir:   dir,
		Env:   env,
		Cols:  cols,
		Rows:  rows,
	})
	if err != nil {
		_ = vbuf.Close()
		return nil, fmt.Errorf("start pane %d: %w", cfg.ID, err)
	}

	p := &Pane{
		ID:         cfg.ID,
		pty:        proc,
		vt:         vbuf,
		initialDir: dir,
		onDirty:    cfg.OnDirty,
		done:       make(chan struct{}),
		readerDone: make(chan struct{}),
	}

	// 1. Drain VT emulator output pipe (query replies + SendKey/Paste) into the PTY.
	// Must always run so cvt.Write() never blocks on unbuffered query responses.
	go p.pumpVTToPTY()

	// 2. Parse PTY output into the VT buffer and notify the renderer.
	go p.pumpPTYToVT()

	// 3. Watch for child process exit.
	go p.waitProcess()

	return p, nil
}

func (p *Pane) pumpVTToPTY() {
	_, _ = io.Copy(p.pty, p.vt)
}

func (p *Pane) pumpPTYToVT() {
	defer close(p.readerDone)
	buf := make([]byte, 32*1024)
	for {
		n, err := p.pty.Read(buf)
		if n > 0 {
			_, _ = p.vt.Write(buf[:n])
			p.markDirty()
		}
		if err != nil {
			return
		}
	}
}

func (p *Pane) waitProcess() {
	err := p.pty.Wait()
	p.mu.Lock()
	p.exitErr = err
	p.mu.Unlock()

	p.exited.Store(true)

	// Allow buffered PTY output to drain before closing the master fd,
	// without hanging if a grandchild process still holds the slave fd open.
	select {
	case <-p.readerDone:
	case <-time.After(150 * time.Millisecond):
	}

	_ = p.Close()
	close(p.done)
	p.markDirty()
}

func (p *Pane) markDirty() {
	if p.onDirty != nil {
		p.onDirty()
	}
}

// VT returns the pane's virtual terminal buffer.
func (p *Pane) VT() *vt.Buffer {
	return p.vt
}

// Done is closed when the child process exits and pane resources are closed.
func (p *Pane) Done() <-chan struct{} {
	return p.done
}

// Exited reports whether the shell process has exited.
func (p *Pane) Exited() bool {
	return p.exited.Load()
}

// ExitErr returns the error returned by Wait() after Done() is closed.
func (p *Pane) ExitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitErr
}

// CWD returns the active working directory of the pane process, falling back to initialDir.
func (p *Pane) CWD() string {
	if cwd := gpty.ProcessCWD(p.pty.Pid()); cwd != "" {
		return cwd
	}
	return p.initialDir
}

// Resize updates both the VT buffer and the underlying PTY dimensions.
func (p *Pane) Resize(cols, rows int) error {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	p.vt.Resize(cols, rows)
	if p.exited.Load() {
		return nil
	}
	return p.pty.Resize(cols, rows)
}

// SendKey sends a structured key event encoded according to the child's terminal modes.
func (p *Pane) SendKey(ev uv.KeyEvent) {
	if p.exited.Load() {
		return
	}
	p.vt.SendKey(ev)
}

// Paste sends pasted text, honoring bracketed paste mode when enabled.
func (p *Pane) Paste(text string) {
	if p.exited.Load() {
		return
	}
	p.vt.Paste(text)
}

// WriteInput writes raw bytes directly to the PTY stdin.
func (p *Pane) WriteInput(data []byte) (int, error) {
	if p.exited.Load() {
		return 0, io.ErrClosedPipe
	}
	return p.pty.Write(data)
}

// Close closes the PTY and VT emulator cleanly (idempotent).
func (p *Pane) Close() error {
	var err error
	p.closeOnce.Do(func() {
		perr := p.pty.Close()
		verr := p.vt.Close()
		if perr != nil {
			err = perr
		} else {
			err = verr
		}
	})
	return err
}
