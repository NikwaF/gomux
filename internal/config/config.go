package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NikwaF/gomux/internal/protocol"
)

// Config holds user preferences loaded from ~/.gomux.conf (or $GOMUX_CONFIG).
type Config struct {
	PrefixRune      rune   // Ctrl+<letter>, lowercase (default 'b')
	Mouse           bool   // Enable mouse click-focus, drag-border, wheel-scroll (default true)
	BaseIndex       int    // Window index display offset: 0 or 1 (default 0)
	StatusEnabled   bool   // Show bottom status bar (default true)
	StatusBg        protocol.CellColor
	StatusFg        protocol.CellColor
	ActiveBorder    protocol.CellColor
	PassiveBorder   protocol.CellColor
	ResizeStep      int    // Cells per keyboard resize step (default 2)
	HistoryLimit    int    // Scrollback lines per pane (default 10000)
	DefaultShell    string // Optional shell override
	Bindings        map[string]string
}

// Default returns the standard tmux-inspired configuration.
func Default() Config {
	return Config{
		PrefixRune:    'b',
		Mouse:         true,
		BaseIndex:     0,
		StatusEnabled: true,
		StatusBg:      protocol.CellColor{Kind: protocol.ColorPalette, Index: 2}, // green
		StatusFg:      protocol.CellColor{Kind: protocol.ColorPalette, Index: 0}, // black
		ActiveBorder:  protocol.CellColor{Kind: protocol.ColorPalette, Index: 6}, // cyan
		PassiveBorder: protocol.CellColor{Kind: protocol.ColorPalette, Index: 8}, // gray
		ResizeStep:    2,
		HistoryLimit:  10000,
		Bindings:      make(map[string]string),
	}
}

// DefaultPath returns $GOMUX_CONFIG if set, otherwise ~/.gomux.conf.
func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("GOMUX_CONFIG")); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".gomux.conf")
	}
	return ".gomux.conf"
}

// Load reads config from path, falling back cleanly to Default() if the file does not exist.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	defer f.Close()

	if err := Parse(bufio.NewScanner(f), &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// Parse applies tmux-style `set -g <opt> <val>` and `bind <key> <cmd>` lines into cfg.
func Parse(scanner *bufio.Scanner, cfg *Config) error {
	if cfg.Bindings == nil {
		cfg.Bindings = make(map[string]string)
	}
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := splitFields(line)
		if len(fields) == 0 {
			continue
		}

		switch fields[0] {
		case "set", "set-option":
			// Support both `set -g key val` and `set key val`.
			idx := 1
			for idx < len(fields) && strings.HasPrefix(fields[idx], "-") {
				idx++
			}
			if idx+1 >= len(fields) {
				continue
			}
			opt := fields[idx]
			val := strings.Join(fields[idx+1:], " ")
			if err := applyOption(cfg, opt, val); err != nil {
				return fmt.Errorf("line %d (%s): %w", lineNo, opt, err)
			}

		case "bind", "bind-key":
			if len(fields) < 3 {
				continue
			}
			key := fields[1]
			cmd := strings.Join(fields[2:], " ")
			cfg.Bindings[key] = cmd
		}
	}
	return scanner.Err()
}

func applyOption(cfg *Config, opt, val string) error {
	val = unquote(strings.TrimSpace(val))
	switch opt {
	case "prefix":
		r, err := parsePrefix(val)
		if err != nil {
			return err
		}
		cfg.PrefixRune = r

	case "mouse":
		b, err := parseBool(val)
		if err != nil {
			return err
		}
		cfg.Mouse = b

	case "base-index":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > 1 {
			return fmt.Errorf("expected 0 or 1, got %q", val)
		}
		cfg.BaseIndex = n

	case "status":
		b, err := parseBool(val)
		if err != nil {
			return err
		}
		cfg.StatusEnabled = b

	case "status-bg":
		c, err := ParseColor(val)
		if err != nil {
			return err
		}
		cfg.StatusBg = c

	case "status-fg":
		c, err := ParseColor(val)
		if err != nil {
			return err
		}
		cfg.StatusFg = c

	case "active-border", "pane-active-border-fg":
		c, err := ParseColor(val)
		if err != nil {
			return err
		}
		cfg.ActiveBorder = c

	case "passive-border", "pane-border-fg":
		c, err := ParseColor(val)
		if err != nil {
			return err
		}
		cfg.PassiveBorder = c

	case "resize-step":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 20 {
			return fmt.Errorf("expected 1..20, got %q", val)
		}
		cfg.ResizeStep = n

	case "history-limit", "scrollback-lines":
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > 200000 {
			return fmt.Errorf("expected 0..200000, got %q", val)
		}
		cfg.HistoryLimit = n

	case "default-shell":
		cfg.DefaultShell = val

	case "escape-time":
		// Accepted for .tmux.conf compatibility (gomux uses zero-timeout prefix & leading-edge render).
	}
	return nil
}

func parsePrefix(s string) (rune, error) {
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "c-") && len(lower) == 3 {
		ch := rune(lower[2])
		if ch >= 'a' && ch <= 'z' {
			return ch, nil
		}
	}
	return 0, fmt.Errorf("unsupported prefix %q (use C-a .. C-z)", s)
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "true", "1", "yes":
		return true, nil
	case "off", "false", "0", "no":
		return false, nil
	default:
		return false, fmt.Errorf("expected on/off, got %q", s)
	}
}

// ParseColor parses named ANSI colors, 0-255 palette indices, or #rrggbb hex colors.
func ParseColor(s string) (protocol.CellColor, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "default" {
		return protocol.CellColor{Kind: protocol.ColorDefault}, nil
	}
	if strings.HasPrefix(s, "#") && len(s) == 7 {
		v, err := strconv.ParseUint(s[1:], 16, 24)
		if err != nil {
			return protocol.CellColor{}, fmt.Errorf("invalid hex color %q", s)
		}
		return protocol.CellColor{
			Kind: protocol.ColorRGB,
			R:    uint8((v >> 16) & 0xff),
			G:    uint8((v >> 8) & 0xff),
			B:    uint8(v & 0xff),
		}, nil
	}
	if strings.HasPrefix(s, "colour") || strings.HasPrefix(s, "color") {
		numStr := strings.TrimPrefix(strings.TrimPrefix(s, "colour"), "color")
		idx, err := strconv.Atoi(numStr)
		if err == nil && idx >= 0 && idx <= 255 {
			return protocol.CellColor{Kind: protocol.ColorPalette, Index: uint8(idx)}, nil
		}
	}
	if idx, err := strconv.Atoi(s); err == nil && idx >= 0 && idx <= 255 {
		return protocol.CellColor{Kind: protocol.ColorPalette, Index: uint8(idx)}, nil
	}

	named := map[string]uint8{
		"black":         0,
		"red":           1,
		"green":         2,
		"yellow":        3,
		"blue":          4,
		"magenta":       5,
		"cyan":          6,
		"white":         7,
		"gray":          8,
		"grey":          8,
		"brightblack":   8,
		"brightred":     9,
		"brightgreen":   10,
		"brightyellow":  11,
		"brightblue":    12,
		"brightmagenta": 13,
		"brightcyan":    14,
		"brightwhite":   15,
	}
	if idx, ok := named[s]; ok {
		return protocol.CellColor{Kind: protocol.ColorPalette, Index: idx}, nil
	}
	return protocol.CellColor{}, fmt.Errorf("unknown color %q", s)
}

func splitFields(line string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' && cur.Len() == 0 {
			break
		}
		if ch == ' ' || ch == '\t' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}
