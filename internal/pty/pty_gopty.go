package pty

import (
	"fmt"
	"os"
	"sync"

	gopty "github.com/aymanbagabas/go-pty"
)

type goPTY struct {
	pty       gopty.Pty
	cmd       *gopty.Cmd
	waitOnce  sync.Once
	waitErr   error
	closeOnce sync.Once
	closeErr  error
}

// Start spawns an interactive shell attached to a native PTY (POSIX or ConPTY).
func Start(cfg Config) (PTY, error) {
	p, err := gopty.New()
	if err != nil {
		return nil, fmt.Errorf("create pty: %w", err)
	}

	cols := cfg.Cols
	rows := cfg.Rows
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	if err := p.Resize(cols, rows); err != nil {
		_ = p.Close()
		return nil, fmt.Errorf("initial pty resize: %w", err)
	}

	shell := cfg.Shell
	if shell == "" {
		shell = DefaultShell()
	}

	cmd := p.Command(shell, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		cmd.Env = cfg.Env
	} else {
		cmd.Env = BuildEnv(os.Environ())
	}

	if err := cmd.Start(); err != nil {
		_ = p.Close()
		return nil, fmt.Errorf("start shell %q: %w", shell, err)
	}

	return &goPTY{
		pty: p,
		cmd: cmd,
	}, nil
}

func (g *goPTY) Read(p []byte) (int, error) {
	return g.pty.Read(p)
}

func (g *goPTY) Write(p []byte) (int, error) {
	return g.pty.Write(p)
}

func (g *goPTY) Resize(cols, rows int) error {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	return g.pty.Resize(cols, rows)
}

func (g *goPTY) Close() error {
	g.closeOnce.Do(func() {
		g.closeErr = g.pty.Close()
	})
	return g.closeErr
}

func (g *goPTY) Wait() error {
	g.waitOnce.Do(func() {
		g.waitErr = g.cmd.Wait()
	})
	return g.waitErr
}

func (g *goPTY) Pid() int {
	if g.cmd != nil && g.cmd.Process != nil {
		return g.cmd.Process.Pid
	}
	return 0
}
