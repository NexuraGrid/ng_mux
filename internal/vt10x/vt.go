package vt10x

import (
	"bufio"
	"fmt"
	"io"
	"io/ioutil"
)

// Terminal represents the virtual terminal emulator.
type Terminal interface {
	// View displays the virtual terminal.
	View

	// Write parses input and writes terminal changes to state.
	io.Writer

	// Parse blocks on read on pty or io.Reader, then parses sequences until
	// buffer empties. State is locked as soon as first rune is read, and unlocked
	// when buffer is empty.
	Parse(bf *bufio.Reader) error
}

// View represents the view of the virtual terminal emulator.
type View interface {
	// String dumps the virtual terminal contents.
	fmt.Stringer

	// Size returns the size of the virtual terminal.
	Size() (cols, rows int)

	// Resize changes the size of the virtual terminal.
	Resize(cols, rows int)

	// Mode returns the current terminal mode.//
	Mode() ModeFlag

	// Title represents the title of the console window.
	Title() string

	// Cell returns the glyph containing the character code, foreground color, and
	// background color at position (x, y) relative to the top left of the terminal.
	Cell(x, y int) Glyph

	// Cursor returns the current position of the cursor.
	Cursor() Cursor

	// CursorVisible returns the visible state of the cursor.
	CursorVisible() bool

	// CursorStyle returns the DECSCUSR cursor shape (0 = default).
	CursorStyle() int

	// Lock locks the state object's mutex.
	Lock()

	// Unlock resets change flags and unlocks the state object's mutex.
	Unlock()
}

type TerminalOption func(*TerminalInfo)

type TerminalInfo struct {
	w           io.Writer
	cols, rows  int
	onScrollOut func(ln []Glyph)
	onSync      func(on bool)
	onClipboard func(text string)
	onGraphics  func(cmd string)
	onWorkDir   func(dir string)
}

// WithWorkDirHook registers a hook called with the folder that the shell says it
// is in: a file URL (OSC 7) or a path (OSC 9;9). It runs inside Write with the
// terminal locked.
func WithWorkDirHook(fn func(dir string)) TerminalOption {
	return func(info *TerminalInfo) {
		info.onWorkDir = fn
	}
}

// WithClipboardHook registers a hook called with the decoded text of each
// OSC 52 clipboard write from the app. It runs inside Write with the
// terminal locked. Clipboard read requests are never answered.
func WithClipboardHook(fn func(text string)) TerminalOption {
	return func(info *TerminalInfo) {
		info.onClipboard = fn
	}
}

// WithGraphicsHook registers a hook called with each kitty graphics command
// from the app, without its ESC _ G and ESC \. It runs inside Write with the
// terminal locked.
func WithGraphicsHook(fn func(cmd string)) TerminalOption {
	return func(info *TerminalInfo) {
		info.onGraphics = fn
	}
}

// WithSyncHook registers a hook for synchronized output (DEC mode 2026): it
// is called with true just before the app starts an update, while the screen
// still shows the last complete frame, and with false once the update ends.
// It runs inside Write with the terminal locked.
func WithSyncHook(fn func(on bool)) TerminalOption {
	return func(info *TerminalInfo) {
		info.onSync = fn
	}
}

func WithWriter(w io.Writer) TerminalOption {
	return func(info *TerminalInfo) {
		info.w = w
	}
}

func WithSize(cols, rows int) TerminalOption {
	return func(info *TerminalInfo) {
		info.cols = cols
		info.rows = rows
	}
}

// WithScrollback registers a hook called with each line as it scrolls off the
// top of the main screen (see State.onScrollOut for the exact conditions).
// The callee must not retain the slice; copy it before returning if needed.
func WithScrollback(fn func(ln []Glyph)) TerminalOption {
	return func(info *TerminalInfo) {
		info.onScrollOut = fn
	}
}

// New returns a new virtual terminal emulator.
func New(opts ...TerminalOption) Terminal {
	info := TerminalInfo{
		w:    ioutil.Discard,
		cols: 80,
		rows: 24,
	}
	for _, opt := range opts {
		opt(&info)
	}
	return newTerminal(info)
}
