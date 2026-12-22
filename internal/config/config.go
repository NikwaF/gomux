package config

import (
	"bufio"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NikwaF/gomux/internal/protocol"
)

const maxSourceDepth = 8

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

// Clone returns a deep copy of c (isolating the Bindings map for concurrent use).
func (c Config) Clone() Config {
	out := c
	if c.Bindings != nil {
		out.Bindings = maps.Clone(c.Bindings)
	} else {
		out.Bindings = make(map[string]string)
	}
	return out
}

// ExpandPath expands a leading "~", "~/", or "~\" to the current user's home directory.
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// OptionNames returns the list of supported config option names (for tab completion & display).
func OptionNames() []string {
	return []string{
		"prefix",
		"mouse",
		"base-index",
		"status",
		"status-bg",
		"status-fg",
		"active-border",
		"passive-border",
		"resize-step",
		"history-limit",
		"default-shell",
	}
}

// FormatColor returns a readable config string for c (e.g. "#1e1e2e", "colour2", "default").
func FormatColor(c protocol.CellColor) string {
	switch c.Kind {
	case protocol.ColorRGB:
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	case protocol.ColorPalette:
		return fmt.Sprintf("colour%d", c.Index)
	default:
		return "default"
	}
}

// Load reads config from path, falling back cleanly to Default() if the file does not exist.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	} else {
		path = ExpandPath(path)
	}
	if err := loadIntoDepth(path, &cfg, 0); err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	return cfg, nil
}

// LoadInto overlays directives from path onto cfg, returning an error if the file does not exist.
// Supports nested `source-file` directives up to maxSourceDepth levels.
func LoadInto(path string, cfg *Config) error {
	if path == "" {
		path = DefaultPath()
	} else {
		path = ExpandPath(path)
	}
	return loadIntoDepth(path, cfg, 0)
}

func loadIntoDepth(path string, cfg *Config, depth int) error {
	if depth > maxSourceDepth {
		return fmt.Errorf("source-file recursion limit (%d) exceeded at %s", maxSourceDepth, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	baseDir := filepath.Dir(path)
	if err := parseWithDepth(bufio.NewScanner(f), cfg, baseDir, depth); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// Parse applies tmux-style `set -g <opt> <val>`, `bind <key> <cmd>`, `unbind <key>`,
// and `source-file <path>` lines into cfg.
func Parse(scanner *bufio.Scanner, cfg *Config) error {
	return parseWithDepth(scanner, cfg, "", 0)
}

func parseWithDepth(scanner *bufio.Scanner, cfg *Config, baseDir string, depth int) error {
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
		fields := SplitFields(line)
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
			if err := applyOption(cfg, opt, val, false); err != nil {
				return fmt.Errorf("line %d (%s): %w", lineNo, opt, err)
			}

		case "bind", "bind-key":
			if len(fields) < 3 {
				continue
			}
			key := fields[1]
			cmd := strings.Join(fields[2:], " ")
			cfg.Bindings[key] = cmd

		case "unbind", "unbind-key":
			if len(fields) < 2 {
				continue
			}
			delete(cfg.Bindings, fields[1])

		case "source-file", "source":
			if len(fields) < 2 {
				continue
			}
			target := ExpandPath(strings.Join(fields[1:], " "))
			if !filepath.IsAbs(target) && baseDir != "" {
				target = filepath.Join(baseDir, target)
			}
			if err := loadIntoDepth(target, cfg, depth+1); err != nil {
				return fmt.Errorf("line %d (source-file): %w", lineNo, err)
			}
		}
	}
	return scanner.Err()
}

// ApplyOption applies a single option value into cfg, ignoring unrecognized tmux options.
func ApplyOption(cfg *Config, opt, val string) error {
	return applyOption(cfg, opt, val, false)
}

// ApplyOptionStrict applies a single option value into cfg and returns an error for unknown options.
func ApplyOptionStrict(cfg *Config, opt, val string) error {
	return applyOption(cfg, opt, val, true)
}

func applyOption(cfg *Config, opt, val string, strict bool) error {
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

	default:
		if strict {
			return fmt.Errorf("unknown option: %s", opt)
		}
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

// SplitFields splits a tmux-style config or command line into tokens,
// honoring single/double quotes and '#' comments.
func SplitFields(line string) []string {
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
