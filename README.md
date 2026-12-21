# `gomux`

![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)
![Pure Go](https://img.shields.io/badge/CGO-disabled-success)
![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows-informational)

**A `tmux`-like terminal multiplexer written in pure Go** — bringing a fast, native `tmux` experience to **Windows** (Windows Terminal, WezTerm, PowerShell `pwsh.exe`) and **Linux** as a single zero-dependency binary. No WSL, Cygwin, or MSYS2 required.

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│ $ gomux new -s dev                      │ $ go test -race ./...              │
│ ~/dev > nvim main.go                    │ ok  internal/daemon   1.18s        │
│                                         │ ok  internal/layout   1.01s        │
│       ┌───────── Sessions ─────────┐    ├────────────────────────────────────┤
│       │ 0: dev*             2w 1c  │    │ $ tail -f app.log                  │
│       │ 1: ops              1w 0c  │    │ INFO  listening on \\.\pipe\gomux  │
│       │ ↑↓/jk Enter 0-9 Esc/q      │    │                                    │
│       └────────────────────────────┘    │                                    │
│ [dev] 0:editor*  1:logs                                     host  04:42      │
└──────────────────────────────────────────────────────────────────────────────┘
```

## Why `gomux`?

| Feature | `tmux` | `gomux` |
| --- | --- | --- |
| Linux native (POSIX PTY + UDS) | Yes | Yes |
| Windows native (ConPTY + Named Pipe) | No (needs WSL/MSYS2) | **Yes (pure Go)** |
| Cross-compile from Linux → Windows | No | **Yes (`CGO_ENABLED=0`)** |
| Prefix key (`Ctrl+B`) & split/window UX | Yes | Yes |
| Detach / attach + multi-client | Yes | Yes |
| Rename (`$` / `,`) & floating switchers (`s` / `w`) | Yes | Yes |
| Scrollback copy-mode (`[`) + OSC 52 clipboard | Yes | Yes |
| Mouse focus, border drag & wheel scroll | Yes | Yes |
| Config file (`~/.gomux.conf`) | `~/.tmux.conf` | `~/.gomux.conf` |
| Single static binary | No | **~4.6 MB (Linux) / ~4.5 MB (Windows)** |

## Highlights

- **Single binary, zero CGO:** Clean cross-compilation from Linux to Windows using pure Go (`go-pty`, `charm.land/cvt`, `tcell/v3`, `go-winio`).
- **Low-latency rendering:** Single-lock, zero-allocation frame reads (`Buffer.WithReadLock`), leading-edge flush for near-zero input-to-echo latency, burst throttling at ~60 FPS, and an idle-friendly one-shot timer.
- **Efficient client–server sync:** Custom length-prefixed binary framing with grid snapshots and row-level diffs.
- **Per-client overlays:** In multi-client sessions, opening a floating switcher (`s`/`w`), rename prompt (`$`/`,`), or copy-mode (`[`) never disturbs other attached clients.
- **Smart cycle:** `Ctrl+B n` / `Ctrl+B p` steps across windows and seamlessly wraps into the next/previous session at the edges.

## Install & Build

### Install via `go install`

```bash
go install github.com/NikwaF/gomux/cmd/gomux@latest
```

### Build from Source & Cross-Compile

```bash
# Run tests (with race detector on Linux)
go test -race ./...

# Build stripped pure-Go Linux binary
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/gomux ./cmd/gomux

# Cross-compile Windows binary from Linux (no C toolchain required)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/gomux.exe ./cmd/gomux
```

## CLI Usage

```bash
gomux                                 # Create a new session (0, 1, ...) and attach
gomux new [-s <name>]                 # Create a named session and attach
gomux attach [-t <name>]              # Attach to an existing session (alias: gomux a)
gomux ls                              # List active sessions (tmux-style output)
gomux rename-session [-t <old>] <new> # Rename a session
gomux send-keys [-t <name>] <keys...> # Send keys (supports Enter, C-c, Up/Down, ...)
gomux split-window [-t <name>] [-h|-v]# Split active pane (-h side-by-side, -v stacked)
gomux new-window [-t <name>]          # Create a new window in session
gomux kill-session -t <name>          # Kill a specific session
gomux kill-server                     # Stop the background server and all sessions
gomux show-options                    # Print active ~/.gomux.conf options
```

## Keybindings (`Ctrl+B` Prefix)

`ModePrefix` waits without a timeout; press `Esc` or any unbound key to cancel. The prefix key itself is customizable via `set -g prefix C-a` in `~/.gomux.conf`.

| Shortcut | Action |
| --- | --- |
| `Ctrl+B` `Ctrl+B` | Send literal prefix byte (`0x02` for `Ctrl+B`) |
| `Ctrl+B` `%` | Split pane vertically (left \| right) |
| `Ctrl+B` `"` | Split pane horizontally (top / bottom) |
| `Ctrl+B` `Arrow` | Move focus between panes |
| `Ctrl+B` `H` / `J` / `K` / `L` | Resize active pane (also `Shift`/`Alt`/`Ctrl` + `Arrow`) |
| `Ctrl+B` `x` | Kill active pane with `[y/n]` confirmation |
| `Ctrl+B` `z` | Toggle zoom on active pane (`*Z` in status bar) |
| `Ctrl+B` `[` | Enter vim-style scrollback / copy-mode |
| `Ctrl+B` `c` | Create a new window (inherits active pane CWD on Linux) |
| `Ctrl+B` `n` / `p` | Next / previous window (smart-cycles across sessions at edges) |
| `Ctrl+B` `0`–`9` | Select window by index (respects `base-index`) |
| `Ctrl+B` `(` / `)` | Previous / next session |
| `Ctrl+B` `$` | Rename session (inline prompt, max 32 chars, unique) |
| `Ctrl+B` `,` | Rename window (inline prompt, max 24 chars) |
| `Ctrl+B` `s` | Open floating **session** switcher popup |
| `Ctrl+B` `w` | Open floating **window tree** switcher popup (cross-session) |
| `Ctrl+B` `d` | Detach from session (keeps running in background) |

**Copy-mode (`Ctrl+B [`):** `h`/`j`/`k`/`l` or arrows, `Ctrl+U`/`Ctrl+D` or `PgUp`/`PgDn`, `g`/`G` top/bottom, `Space`/`v` toggle selection, `y`/`Enter` copy via OSC 52 clipboard, `q`/`Esc` exit.

**Floating switchers (`s` / `w`):** `↑`/`↓` or `j`/`k`, `/` for live fuzzy search (`Ctrl+N`/`Ctrl+P` to move, two-step `Esc` clears query then closes), `0`–`9` jump, `Enter` select, `Esc`/`q` cancel.

**Mouse (`mouse on` by default):** click inside a pane to focus, drag any border divider to resize, wheel up/down to scroll history.

## Configuration (`~/.gomux.conf`)

Override the config path with `$GOMUX_CONFIG`. Missing config files fall back silently to built-in defaults.

```tmux
# Prefix key (C-a .. C-z)
set -g prefix C-a

# Behavior
set -g mouse on
set -g base-index 1
set -g resize-step 2
set -g history-limit 20000
# set -g default-shell /bin/zsh

# Theme (named colors, 0-255 / colourN, or #rrggbb hex)
set -g status on
set -g status-bg "#1e1e2e"
set -g status-fg colour252
set -g active-border "#89b4fa"
set -g passive-border 8

# Extra prefix bindings
bind | split-window -h
bind - split-window -v
```

## Architecture

```text
cmd/gomux/main.go         # CLI entry point & tmux-compatible subcommands
internal/config/          # ~/.gomux.conf parser & color/theme helpers
internal/pty/             # go-pty wrapper, shell/env helpers, platform CWD
internal/vt/              # charm.land/cvt wrapper (ReadView 0-alloc + scrollback)
internal/pane/            # PTY <-> VT pump goroutines & exit drain guard
internal/layout/          # Binary tree layout, min-size guard (10x4), border drag
internal/input/           # Prefix, confirm-kill, rename, picker, & copy-mode FSM
internal/session/         # Multi-window / multi-pane session manager
internal/ui/              # tcell/v3 renderer, grid composer, diff, popups & copy view
internal/protocol/        # Custom length-prefixed binary framing
internal/ipc/             # Unix Domain Socket (!windows) & Named Pipe (windows)
internal/daemon/          # Background server, spawners, & thin UI client
```

## Requirements & Status

- **Go:** 1.22+ (`tcell/v3` supports current and previous Go releases).
- **OS:** Linux (`$SHELL` / `/bin/bash`) and Windows 10/11 (`pwsh.exe` / `powershell.exe`).
- **Terminals:** Modern terminals supporting TrueColor and UTF-8 (Windows Terminal, WezTerm, Alacritty, Kitty, GNOME Terminal). *Legacy `conhost.exe` (`cmd.exe` classic) is out of scope.*

All core features — config file, copy-mode, mouse support, floating switchers, smart cycle, and extra CLI commands — are implemented, race-tested on Linux, and cross-compiled cleanly for Windows (`GOOS=windows GOARCH=amd64`). Runtime verification on Windows Terminal / WezTerm is the next step.

## Built With

- [`github.com/aymanbagabas/go-pty`](https://github.com/aymanbagabas/go-pty) — cross-platform PTY / ConPTY
- [`charm.land/cvt`](https://charm.land/cvt) — virtual terminal emulator & scrollback
- [`github.com/gdamore/tcell/v3`](https://github.com/gdamore/tcell) — pure Go terminal UI, mouse & OSC 52 clipboard
- [`github.com/Microsoft/go-winio`](https://github.com/Microsoft/go-winio) — pure Go Windows Named Pipes
