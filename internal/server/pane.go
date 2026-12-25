package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/ptyx"
	"github.com/MauricioJC3/ng_mux/internal/saved"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// pty is the pseudo-terminal half of a pane: a child process on a real pty.
// *ptyx.Pane is the production implementation; tests substitute an in-memory
// fake so session/window logic can run without spawning a shell.
type pty interface {
	io.ReadWriteCloser
	Resize(cols, rows, xpx, ypx int) error
}

// screen is the terminal-emulator half of a pane: it consumes pty output and
// answers snapshot/scrollback queries. *vterm.Term is the production
// implementation.
type screen interface {
	io.Writer
	Resize(cols, rows int)
	Snapshot() vterm.Snapshot
	// SnapshotInto is Snapshot writing into a caller-owned value so the hot
	// render path can reuse one buffer per pane instead of allocating.
	SnapshotInto(dst *vterm.Snapshot)
	// Freeze captures scrollback and screen for copy-mode to read.
	Freeze() *vterm.Frozen
	HistoryLen() int
	SetHistoryLimit(n int)
	// Dirty reports whether bytes have arrived (or a resize happened) since the
	// last Snapshot. The broadcaster uses it to skip idle sessions entirely.
	Dirty() bool
	// InputModes reports the app's current mouse/alt-screen/app-cursor modes,
	// used to decide whether a mouse event should be forwarded to the pane's
	// own app instead of driving copy-mode.
	InputModes() vterm.InputModes
	// TakeClipboard returns, once, the text the app last copied with OSC 52
	// ("" if none since the last call).
	TakeClipboard() string
	// Graphics returns the image commands the app sent after mark since that a
	// client's terminal still needs, and the mark to pass next time.
	Graphics(since uint64) (chunks [][]byte, last uint64)
	// WorkDir is the folder the shell last reported, "" if it never did.
	WorkDir() string
	// Close stops the emulator's asynchronous reply-delivery goroutine (see
	// vterm.Term.Close). Called once the pane's pty is closed.
	Close()
}

// paneFactory builds a pane for a window. Injected through sessionOpts so tests
// can supply fakes; production always uses startPane.
type paneFactory func(id layout.PaneID, cols, rows int, shell []string, dir string, histLimit int) (*pane, error)

// pane couples a child process on a pty with the emulator that interprets its
// output. One pane == one shell. win is the window that currently holds it, so
// an exit event can be routed back to the right split tree. copy is non-nil
// while the pane is in scrollback / selection mode.
type pane struct {
	id   layout.PaneID
	win  *window
	pt   pty
	vt   screen
	copy *copyState

	// in carries keystrokes, pastes and mouse reports to pt without ever
	// making the sender wait on a child that is not reading (see write).
	in inputQueue

	// cellW and cellH are the size of a cell in pixels, 0 if unknown. Guarded
	// by the session's mu.
	cellW, cellH int

	// output is set by pump whenever the pty produces bytes. The status bar
	// reads it to flag activity in windows that are not on screen, and clears
	// it while the pane's window is the one being shown. Unlike vt.Dirty it is
	// not tripped by a resize, so re-attaching does not light up every tab.
	output atomic.Bool

	// unsaved is set along with output, and cleared once the pane's text is on
	// its way to the disk (see saver).
	unsaved atomic.Bool
	// promptDir is the folder last seen in a prompt (see promptDir). Guarded by
	// the session's mu.
	promptDir string

	// closing is set when a command closes the pane: its end is the user's wish.
	closing atomic.Bool
	// typed is whether the user typed in the pane. Guarded by the session's mu.
	typed bool
	// savedText names the text on the disk that the pane was restored with, and
	// pending is what of it could not be brought back: its folder is not there or
	// its agent did not start. That stays saved, for the next time. Both are set
	// before anyone else sees the pane.
	savedText string
	pending   *saved.Pane

	// onOutput, when set, is called after each piece of output has been fed to
	// the emulator. Set by the session before pump starts.
	onOutput func()

	// uid tells this pane apart from every other one of the daemon (id is only
	// unique within a session). The child has it in NGMUX_PANE.
	uid uint64

	// agent is the coding agent running in the pane, nil if none said so.
	// Guarded by the session's mu.
	agent *agent

	// logf reports unusual daemon-side conditions tied to this pane (a
	// recovered emulator panic, a pump goroutine that itself panicked) so
	// they are visible without crashing anything to surface them. Set by the
	// window/session that owns the pane from Server.log.Printf; nil-safe, so
	// tests that build a *pane by hand can leave it unset.
	logf func(format string, args ...any)
}

// startPane opens a pty running shell (argv: program then arguments; empty =
// platform default) in dir ("" = the daemon's) and wires an emulator with the given scrollback limit. It
// is the production paneFactory.
func startPane(id layout.PaneID, cols, rows int, shell []string, dir string, histLimit int) (*pane, error) {
	uid := paneUID.Add(1)
	cfg := ptyx.Config{Cols: cols, Rows: rows, Dir: dir, Env: paneEnviron(os.Environ(), uid)}
	if len(shell) > 0 {
		cfg.Prog, cfg.Args = shell[0], shell[1:]
	}
	pt, err := ptyx.Start(cfg)
	if err != nil {
		return nil, err
	}
	vt := vterm.New(cols, rows, pt)
	vt.SetHistoryLimit(histLimit)
	return &pane{id: id, pt: pt, vt: vt, uid: uid}, nil
}

// paneEnv names the variable that tells a pane's child, and whatever it starts,
// which pane it runs in. Unlike the pane's place in the layout it never changes.
const paneEnv = "NGMUX_PANE"

// agentEnv are variables that agents give to what they run, and by which their
// hooks know they were started by another agent. A daemon started by an agent
// must not pass them on to every pane.
var agentEnv = []string{"CLAUDECODE", "CODEX_THREAD_ID"}

// paneEnviron is the environment of a pane's child, from the daemon's own.
func paneEnviron(base []string, uid uint64) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if name != paneEnv && !slices.Contains(agentEnv, name) {
			env = append(env, kv)
		}
	}
	return append(env, "TERM=xterm-256color", fmt.Sprintf("%s=%d", paneEnv, uid))
}

// maxWriteChunk bounds how many bytes pump feeds the emulator per vt.Write
// call. vterm.Term.Write holds the emulator's lock for the whole call, and
// the server's single broadcast goroutine needs that lock (via Dirty-free
// polling plus SnapshotInto) to render every session's frame; a pane emitting
// a full 32 KiB pty read in one Write would hold the lock for however long
// that takes to parse, delaying every other pane and session behind it.
// Splitting into smaller slices lets the lock be released and re-acquired
// between them, so a snapshot queued behind a big burst gets in promptly
// instead of waiting for the whole burst. vterm.Term.Write carries an
// incomplete trailing UTF-8 rune across calls (see its pending field), so
// slicing here at an arbitrary byte boundary can never corrupt a multi-byte
// character even if it lands mid-rune.
const maxWriteChunk = 4096

// pump copies pty output into the emulator until the child exits or errors.
// It calls onExit exactly once when the pane's process is finished.
//
// The emulator itself recovers from a panic and reports it as an error
// wrapping vterm.ErrEmulatorPanic (see vterm.Term.Write), so the ordinary case
// here is just logging that and continuing to pump: one pane's malformed
// escape sequence must never stop its shell from being usable, let alone take
// the daemon down. The deferred recoverAndLog is a last resort for anything
// pump does outside that guarded call (reading the pty, invoking onExit) —
// it should never fire in practice, but if it does, this goroutine dying
// quietly is far better than the whole process dying loudly.
func (p *pane) pump(onExit func(*pane)) {
	defer recoverAndLog(p.logf, fmt.Sprintf("pane %d pump", p.id))
	buf := make([]byte, 32*1024)
	var pace readPacer
	for {
		n, err := p.pt.Read(buf)
		if n > 0 {
			p.feed(buf[:n])
			p.output.Store(true)
			p.unsaved.Store(true)
			if p.onOutput != nil {
				p.onOutput()
			}
		}
		if err != nil {
			break
		}
		if d := pace.after(n, time.Now()); d > 0 {
			time.Sleep(d)
		}
	}
	onExit(p)
}

// readPacer spots a child that floods its pty with small writes (a worker
// logging line by line) and has pump pause briefly between reads, so many lines
// are picked up at once instead of waking the daemon for each. Big reads, and
// ordinary interactive output, are never delayed.
type readPacer struct {
	windowStart time.Time
	small       int // small reads since windowStart
}

const (
	smallRead    = 1024
	paceWindow   = 20 * time.Millisecond
	paceAfter    = 30 // small reads in one window that count as a flood
	pacePause    = time.Millisecond
	paceMinReads = 5 // small reads in one window that keep a flood going
)

// after records a read of n bytes at now and returns how long to wait before
// the next one.
func (r *readPacer) after(n int, now time.Time) time.Duration {
	if now.Sub(r.windowStart) > paceWindow {
		// While pausing, a flood shows as few reads per window: carry it over.
		flood := r.small >= paceAfter
		kept := r.small - paceAfter
		r.windowStart, r.small = now, 0
		if flood && kept >= paceMinReads {
			r.small = paceAfter
		}
	}
	if n >= smallRead {
		return 0
	}
	if r.small++; r.small > paceAfter {
		return pacePause
	}
	return 0
}

// feed writes data into the emulator in slices of at most maxWriteChunk bytes
// (see its doc comment for why) and logs a recovered emulator panic exactly
// as pump always has.
func (p *pane) feed(data []byte) {
	for len(data) > 0 {
		chunk := data
		if len(chunk) > maxWriteChunk {
			chunk = chunk[:maxWriteChunk]
		}
		if _, werr := p.vt.Write(chunk); werr != nil && errors.Is(werr, vterm.ErrEmulatorPanic) {
			if p.logf != nil {
				p.logf("pane %d: %v", p.id, werr)
			}
		}
		data = data[len(chunk):]
	}
}

// write queues data for the pane's child and returns immediately; the bytes
// reach the pty in order once the child reads its stdin. Every input path
// (keys, send-keys, paste-buffer, mouse reports) goes through here so none of
// them can stall the client or command that produced it. Input that does not
// fit in the queue (see maxPendingInput) is dropped and logged.
func (p *pane) write(data []byte) {
	if !p.in.push(p.pt, data) && p.logf != nil {
		p.logf("pane %d: input queue full or closed, dropped %d bytes", p.id, len(data))
	}
}

// showsNewOutput reports whether the pane's part of the next frame would
// differ. In copy-mode it shows a frozen view, so its child's output changes
// nothing on screen; only a key or the mouse does, and those mark the session.
func (p *pane) showsNewOutput() bool { return p.copy == nil && p.vt.Dirty() }

func (p *pane) resize(cols, rows int) {
	p.vt.Resize(cols, rows)
	_ = p.pt.Resize(cols, rows, cols*p.cellW, rows*p.cellH)
	if p.copy != nil {
		p.copy.resize(cols, rows)
	}
}

// copyKeys feeds input to copy-mode one key at a time. It returns the text to
// store in the paste buffer (empty unless a key copied) and the input that is
// for the child after all: everything from the key that left copy-mode by
// passing through, or whatever was typed after the one that ended it.
func (p *pane) copyKeys(data []byte) (yank string, rest []byte) {
	for len(data) > 0 && p.copy != nil {
		key := nextKey(data)
		switch p.copy.key(key) {
		case copyPass:
			p.copy = nil
			return yank, data
		case copyExit:
			p.copy = nil
		case copyYank:
			yank = p.copy.selectedText()
			if !p.copy.keepAfterYank() {
				p.copy = nil
			}
		}
		data = data[len(key):]
	}
	return yank, data
}

func (p *pane) close() {
	p.in.close()
	_ = p.pt.Close()
	p.vt.Close()
}
