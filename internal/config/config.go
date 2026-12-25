// Package config loads ngmux's optional configuration file. The format is one
// directive per line, '#' starts a comment:
//
//	set prefix C-a
//	set history-limit 5000
//	set default-shell /bin/bash
//	set default-shell "C:\Program Files\PowerShell\7\pwsh.exe" -NoLogo
//	set mouse on
//	set escape-time 25
//	set theme light
//	set status-bg blue
//	set status-fg bright-white
//	set tab-active-bg 2
//	set border-active-fg magenta
//	set pane-titles off
//	set confirm-kill off
//	set restore-sessions off
//	set restore-text off
//	bind s split-vertical
//	bind v split-horizontal
//
// Unknown directives are collected as warnings rather than failing the load, so
// a newer config never bricks an older binary.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/MauricioJC3/ng_mux/internal/theme"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// DefaultPrefix is Ctrl-b, matching tmux.
const DefaultPrefix = 0x02

// Config is the resolved configuration. Zero value is the built-in default.
type Config struct {
	Prefix           byte              // control byte that begins a command sequence
	HistoryLimit     int               // scrollback lines kept per pane
	DefaultShell     string            // overrides $SHELL / platform default when set
	DefaultShellArgs []string          // arguments passed to DefaultShell
	Mouse            bool              // reserved for a later phase
	EscapeTime       int               // ms to wait for a sequence after a lone Esc (tmux's escape-time)
	StatusFG         int               // status bar text colour (0..255 or theme.Default); -1 = the theme's
	StatusBG         int               // status bar background colour (0..255 or theme.Default); -1 = the theme's
	SetClipboard     bool              // copy-mode yank also sets the system clipboard
	Theme            string            // palette name for all chrome (theme.Names); "" = chosen by the terminal
	PaneTitles       bool              // a title line above each pane of a split window
	AgentTasks       bool              // coding agents may give each other work without asking for each one
	RestoreSessions  bool              // save the sessions and bring them back when the server starts
	RestoreText      bool              // save the text of the panes too
	ConfirmKill      bool              // ask before the default keys close a pane or window
	Binds            map[string]string // key (single rune) -> command line (with its arguments)
	Colours          map[string]int    // per-element colour key (see colourKeys) -> colour

	// Warnings holds human-readable notes about lines that were ignored.
	Warnings []string
}

// Default returns the built-in configuration. Mouse support is on by default;
// disable it with `set mouse off` if you want native terminal selection.
// StatusFG/StatusBG start unset (-1) so the theme picks the bar's colours.
func Default() Config {
	return Config{
		Prefix:       DefaultPrefix,
		HistoryLimit: 2000,
		Mouse:        true,
		EscapeTime:   25,
		StatusFG:     -1,
		StatusBG:     -1,
		SetClipboard: true,
		PaneTitles:   true,
		ConfirmKill:  true,

		RestoreSessions: true,
		RestoreText:     true,

		Binds:   map[string]string{},
		Colours: map[string]int{},
	}
}

// Path returns the location config is read from. NGMUX_CONFIG always wins.
// Otherwise, outside Windows, the XDG Base Directory locations are tried
// first — $XDG_CONFIG_HOME/ngmux/ngmux.conf (when set to an absolute path),
// then ~/.config/ngmux/ngmux.conf — and the first one that exists is used.
// That is where macOS users of tmux, nvim and the like expect it, whereas Go's
// per-OS default on macOS is ~/Library/Application Support. Failing those, it
// is the per-OS user config directory (%APPDATA% on Windows), which keeps
// every location older releases read working.
func Path() string {
	return resolvePath(runtime.GOOS, os.Getenv, fileExists, os.UserConfigDir)
}

// resolvePath is Path with its environment injected, for tests.
func resolvePath(goos string, getenv func(string) string, exists func(string) bool, userConfigDir func() (string, error)) string {
	if p := getenv("NGMUX_CONFIG"); p != "" {
		return p
	}
	if goos != "windows" {
		var candidates []string
		// The spec says a relative XDG_CONFIG_HOME is invalid and is ignored.
		if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
			candidates = append(candidates, filepath.Join(x, "ngmux", "ngmux.conf"))
		}
		if home := getenv("HOME"); home != "" {
			candidates = append(candidates, filepath.Join(home, ".config", "ngmux", "ngmux.conf"))
		}
		for _, c := range candidates {
			if exists(c) {
				return c
			}
		}
	}
	if dir, err := userConfigDir(); err == nil {
		return filepath.Join(dir, "ngmux", "ngmux.conf")
	}
	if goos == "windows" {
		return filepath.Join(getenv("APPDATA"), "ngmux", "ngmux.conf")
	}
	return filepath.Join(getenv("HOME"), ".config", "ngmux", "ngmux.conf")
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// colourTarget is the palette colour a per-element colour key sets: a style
// and which side of it the user sees.
type colourTarget struct {
	style func(*theme.Palette) *theme.Style
	bg    bool // the visible background rather than the text
}

// colourKeys are the per-element colour settings, each overriding one colour
// of the active theme and leaving its attributes alone.
var colourKeys = map[string]colourTarget{
	"session-fg":           {func(p *theme.Palette) *theme.Style { return &p.Session }, false},
	"session-bg":           {func(p *theme.Palette) *theme.Style { return &p.Session }, true},
	"tab-fg":               {func(p *theme.Palette) *theme.Style { return &p.Tab }, false},
	"tab-bg":               {func(p *theme.Palette) *theme.Style { return &p.Tab }, true},
	"tab-active-fg":        {func(p *theme.Palette) *theme.Style { return &p.Active }, false},
	"tab-active-bg":        {func(p *theme.Palette) *theme.Style { return &p.Active }, true},
	"tab-alert-fg":         {func(p *theme.Palette) *theme.Style { return &p.Alert }, false},
	"tab-alert-bg":         {func(p *theme.Palette) *theme.Style { return &p.Alert }, true},
	"mode-fg":              {func(p *theme.Palette) *theme.Style { return &p.Mode }, false},
	"mode-bg":              {func(p *theme.Palette) *theme.Style { return &p.Mode }, true},
	"border-fg":            {func(p *theme.Palette) *theme.Style { return &p.BorderDim }, false},
	"border-active-fg":     {func(p *theme.Palette) *theme.Style { return &p.BorderActive }, false},
	"pane-title-active-fg": {func(p *theme.Palette) *theme.Style { return &p.TitleActive }, false},
	"pane-title-active-bg": {func(p *theme.Palette) *theme.Style { return &p.TitleActive }, true},
}

// Palette returns the theme the config names with any explicit status-fg /
// status-bg and per-element colours applied on top. With no theme named it is
// the best one for the terminal, except that a config with colours of its own
// keeps the default theme they were picked against. An unknown theme name
// (which set already rejects) falls back to the default theme.
func (c Config) Palette() theme.Palette {
	name := c.Theme
	if name == "" && c.StatusFG < 0 && c.StatusBG < 0 && len(c.Colours) == 0 {
		name = theme.Auto(os.Getenv)
	}
	pal, ok := theme.Lookup(name)
	if !ok {
		pal, _ = theme.Lookup(theme.DefaultName)
	}
	// The bar is drawn in reverse video, so the colour it visibly shows
	// behind its text is pal.StatusFG and its text colour is pal.StatusBG.
	if c.StatusFG >= 0 {
		pal.StatusBG = c.StatusFG
	}
	if c.StatusBG >= 0 {
		pal.StatusFG = c.StatusBG
	}
	for key, colour := range c.Colours {
		t, ok := colourKeys[key]
		if !ok {
			continue
		}
		st := t.style(&pal)
		// A reverse-video style shows its FG behind the text and its BG as
		// the text, so the visible sides swap.
		if t.bg != (st.Attr&vterm.AttrReverse != 0) {
			st.BG = colour
		} else {
			st.FG = colour
		}
	}
	return pal
}

// Load reads and parses Path(). A missing file is not an error: it returns the
// default config. A malformed line is recorded in Warnings and skipped.
func Load() (Config, error) {
	return LoadFile(Path())
}

// LoadFile is Load with an explicit path (used by tests).
func LoadFile(path string) (Config, error) {
	cfg := Default()
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if i := strings.IndexByte(text, '#'); i >= 0 {
			text = strings.TrimSpace(text[:i])
		}
		fields := strings.Fields(text)
		if err := cfg.apply(fields); err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("line %d: %v", line, err))
		}
	}
	return cfg, sc.Err()
}

func (c *Config) apply(fields []string) error {
	if len(fields) == 0 {
		return nil
	}
	switch fields[0] {
	case "set":
		if len(fields) < 3 {
			return fmt.Errorf("set needs a name and a value")
		}
		return c.set(fields[1], strings.Join(fields[2:], " "))
	case "bind":
		if len(fields) < 3 {
			return fmt.Errorf("bind needs a key and a command")
		}
		key := fields[1]
		if len([]rune(key)) != 1 {
			return fmt.Errorf("bind key must be a single character, got %q", key)
		}
		// Keep the whole command line: `bind S split-window -v` must keep -v.
		c.Binds[key] = strings.Join(fields[2:], " ")
		return nil
	default:
		return fmt.Errorf("unknown directive %q", fields[0])
	}
}

func (c *Config) set(name, value string) error {
	switch name {
	case "prefix":
		b, err := parseKey(value)
		if err != nil {
			return err
		}
		c.Prefix = b
	case "history-limit":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("history-limit must be a non-negative integer")
		}
		c.HistoryLimit = n
	case "default-shell":
		prog, args, err := parseShell(value, fileExists)
		if err != nil {
			return fmt.Errorf("default-shell: %v", err)
		}
		c.DefaultShell, c.DefaultShellArgs = prog, args
	case "mouse":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.Mouse = on
	case "set-clipboard":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.SetClipboard = on
	case "escape-time":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("escape-time must be a non-negative integer (milliseconds)")
		}
		c.EscapeTime = n
	case "status-fg":
		n, err := parseColor(value)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		c.StatusFG = n
	case "status-bg":
		n, err := parseColor(value)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		c.StatusBG = n
	case "theme":
		if _, ok := theme.Lookup(value); !ok {
			return fmt.Errorf("theme must be one of %s, got %q", strings.Join(theme.Names(), ", "), value)
		}
		c.Theme = value
	case "pane-titles":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.PaneTitles = on
	case "agent-tasks":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.AgentTasks = on
	case "restore-sessions":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.RestoreSessions = on
	case "restore-text":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.RestoreText = on
	case "confirm-kill":
		on, err := parseBool(value)
		if err != nil {
			return err
		}
		c.ConfirmKill = on
	default:
		if _, ok := colourKeys[name]; !ok {
			return fmt.Errorf("unknown setting %q", name)
		}
		n, err := parseColor(value)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		c.Colours[name] = n
	}
	return nil
}

// parseShell splits a default-shell value into the program and its arguments.
// Words are separated by spaces; double or single quotes group words, so
// `"C:\Program Files\PowerShell\7\pwsh.exe" -NoLogo` keeps the path whole.
// Backslashes stay literal (Windows paths). A value that as a whole names an
// existing file is kept as the program with no arguments, so an unquoted path
// with spaces keeps working as it always did.
func parseShell(value string, exists func(string) bool) (string, []string, error) {
	if exists(value) {
		return value, nil, nil
	}
	var (
		words  []string
		cur    strings.Builder
		inWord bool
		quote  rune
	)
	for _, r := range value {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return "", nil, fmt.Errorf("unclosed %c quote in %q", quote, value)
	}
	if inWord {
		words = append(words, cur.String())
	}
	if len(words) == 0 || words[0] == "" {
		return "", nil, fmt.Errorf("needs a program")
	}
	if len(words) == 1 {
		return words[0], nil, nil
	}
	return words[0], words[1:], nil
}

// parseKey turns "C-a", "C-b", "^A" or a bare single char into its control byte.
func parseKey(s string) (byte, error) {
	switch {
	case len(s) == 3 && (strings.HasPrefix(s, "C-") || strings.HasPrefix(s, "c-")):
		r := s[2]
		return ctrl(r)
	case len(s) == 2 && s[0] == '^':
		return ctrl(s[1])
	case len(s) == 1:
		return s[0], nil
	default:
		return 0, fmt.Errorf("cannot parse key %q (use C-a form)", s)
	}
}

func ctrl(r byte) (byte, error) {
	switch {
	case r >= 'a' && r <= 'z':
		return r - 'a' + 1, nil
	case r >= 'A' && r <= 'Z':
		return r - 'A' + 1, nil
	default:
		return 0, fmt.Errorf("C- must be followed by a letter, got %q", string(r))
	}
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	default:
		return false, fmt.Errorf("expected on/off, got %q", s)
	}
}

// colourNames are the eight base colour names, by xterm index.
var colourNames = []string{
	"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
}

// parseColor reads a colour value: an xterm index 0..255, one of the eight
// colour names (0-7), bright- plus a name (8-15), or "default" for the
// terminal's own colour (theme.Default). Names are case-insensitive.
func parseColor(s string) (int, error) {
	name := strings.ToLower(s)
	if name == "default" {
		return theme.Default, nil
	}
	base, bright := strings.CutPrefix(name, "bright-")
	for i, n := range colourNames {
		if base == n {
			if bright {
				return i + 8, nil
			}
			return i, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 255 {
		return 0, fmt.Errorf("colour must be 0..255, a colour name or default, got %q", s)
	}
	return n, nil
}
