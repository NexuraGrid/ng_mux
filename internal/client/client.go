// Package client is the thin half of ngmux. It connects to the daemon, puts
// the real terminal into raw mode, forwards keystrokes (intercepting the
// prefix key for multiplexer commands), and writes the ANSI frames the server
// sends straight to stdout.
package client

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/config"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/termio"
	"github.com/MauricioJC3/ng_mux/internal/theme"
)

// inReader is the client's stdin, delivered one byte at a time over a channel
// so a read can be given a deadline. A bare Esc is ambiguous — it could be the
// start of an arrow-key sequence or the user pressing Escape — and blocking for
// the next byte forever (as a plain bufio.Reader does) makes apps that care
// about a lone Esc misbehave while attached. ReadByteTimeout waits only
// escape-time for the rest of a sequence, then releases the Esc on its own.
type inReader struct {
	ch   chan byte
	back int // one byte of pushback, or -1

	stop     chan struct{} // closed by close() to release the reader goroutine
	stopOnce sync.Once

	mu  sync.Mutex
	err error
}

func newInReader(r io.Reader) *inReader {
	ir := &inReader{ch: make(chan byte, 4096), back: -1, stop: make(chan struct{})}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			for _, b := range buf[:n] {
				select {
				case ir.ch <- b:
				case <-ir.stop:
					return
				}
			}
			if err != nil {
				ir.mu.Lock()
				ir.err = err
				ir.mu.Unlock()
				close(ir.ch)
				return
			}
		}
	}()
	return ir
}

// close releases anything blocked on the reader: the pump goroutine stuck on a
// full channel, and a ReadByte waiting for the next key. Safe to call more than
// once. It does not unblock an in-progress os.Stdin read; that ends with the
// process.
func (ir *inReader) close() { ir.stopOnce.Do(func() { close(ir.stop) }) }

func (ir *inReader) readErr() error {
	ir.mu.Lock()
	defer ir.mu.Unlock()
	if ir.err != nil {
		return ir.err
	}
	return io.EOF
}

// ReadByte blocks for the next byte, or returns the stream's end error.
func (ir *inReader) ReadByte() (byte, error) {
	if ir.back >= 0 {
		b := byte(ir.back)
		ir.back = -1
		return b, nil
	}
	select {
	case b, ok := <-ir.ch:
		if !ok {
			return 0, ir.readErr()
		}
		return b, nil
	case <-ir.stop:
		return 0, ir.readErr()
	}
}

// pushBack returns one byte to the stream for the next ReadByte. Only the most
// recent byte is kept; the input loop never needs more than one.
func (ir *inReader) pushBack(b byte) { ir.back = int(b) }

// ended reports whether no more input will ever come: a ReadByteTimeout that
// returned nothing did not just run out of time.
func (ir *inReader) ended() bool {
	select {
	case <-ir.stop:
		return true
	default:
	}
	ir.mu.Lock()
	defer ir.mu.Unlock()
	return ir.err != nil
}

// Buffered reports how many bytes can be read without blocking.
func (ir *inReader) Buffered() int {
	n := len(ir.ch)
	if ir.back >= 0 {
		n++
	}
	return n
}

// ReadByteTimeout returns the next byte, or ok=false if none arrives within d
// (or the stream ends). Already-buffered bytes are returned without waiting, so
// an escape sequence the terminal delivered in one burst is never split by the
// deadline. d <= 0 means "do not wait at all".
func (ir *inReader) ReadByteTimeout(d time.Duration) (b byte, ok bool) {
	if ir.back >= 0 {
		b, ir.back = byte(ir.back), -1
		return b, true
	}
	select {
	case b, chOK := <-ir.ch:
		return b, chOK
	default:
	}
	if d <= 0 {
		return 0, false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case b, chOK := <-ir.ch:
		return b, chOK
	case <-timer.C:
		return 0, false
	case <-ir.stop:
		return 0, false
	}
}

// lockedWriter serializes writes to the terminal so the frame stream and the
// local command prompt never interleave mid-sequence.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (l *lockedWriter) WriteString(s string) { _, _ = l.Write([]byte(s)) }

// mouseOn / mouseOff toggle SGR mouse reporting (button + drag + wheel).
const (
	mouseOn  = "\x1b[?1000h\x1b[?1002h\x1b[?1006h"
	mouseOff = "\x1b[?1006l\x1b[?1002l\x1b[?1000l"
)

// pasteOn / pasteOff toggle bracketed paste (mode 2004) in the real terminal,
// so pastes arrive wrapped in ESC[200~ … ESC[201~. The client forwards a paste
// as one literal block and the server keeps or strips the markers depending on
// whether the pane's app asked for them.
const (
	pasteOn  = "\x1b[?2004h"
	pasteOff = "\x1b[?2004l"

	pasteStartSeq = "\x1b[200~"
	pasteEndSeq   = "\x1b[201~"

	// maxPasteChunk bounds one forwarded piece of a paste, far below the
	// protocol's frame limit; a bigger paste goes out in several pieces.
	maxPasteChunk = 64 << 10
	// pasteIdleTimeout ends a paste whose end marker never arrives once input
	// goes quiet, so a stray start marker cannot swallow the keyboard.
	// Terminals deliver a paste in one burst, well within it.
	pasteIdleTimeout = time.Second
)

// DefaultPrefix is Ctrl-b, matching tmux. The config file can override it.
const DefaultPrefix = config.DefaultPrefix

// keymap is the resolved prefix key plus any user bindings from the config.
type keymap struct {
	prefix byte
	binds  map[string]string // single-rune key -> command name

	confirmKill bool // ask before a default key closes a pane or window
}

// enterAlt / exitAlt switch the host terminal to its alternate screen so the
// user's shell scrollback is untouched while attached. exitAlt also puts the
// terminal's default cursor shape back, in case a pane's app changed it.
const (
	enterAlt = "\x1b[?1049h"
	exitAlt  = "\x1b[?1049l\x1b[0m\x1b[0 q"
)

// Attach connects to the daemon at ep, attaches to the named session (empty
// means the server's default), and runs until the session detaches, the server
// exits, or stdin closes.
//
// It says why it ended on the restored screen. Losing the server without a
// goodbye is ErrLostServer.
func Attach(ep ipc.Endpoint, session string, in, out *os.File) error {
	reason, err := attach(ep, session, in, out)
	if err == nil && reason != "" {
		_, _ = io.WriteString(out, "[ngmux] "+reason+"\r\n")
	}
	return err
}

// ErrLostServer means the connection to the daemon ended without it saying so.
var ErrLostServer = errors.New("lost the connection to the ngmux server: it crashed or was killed")

// attach is Attach up to the point where the terminal is restored. reason is
// what the server gave for ending the session.
func attach(ep ipc.Endpoint, session string, in, out *os.File) (reason string, err error) {
	conn, err := ipc.Dial(ep)
	if err != nil {
		return "", err
	}
	pc := protocol.NewConn(conn)

	size, err := termio.GetSize(out)
	if err != nil || size.Cols == 0 {
		size = termio.Size{Cols: 80, Rows: 24}
	}
	if err := pc.Write(protocol.Message{
		Type: protocol.TypeAttach,
		Name: session,
		Cols: size.Cols,
		Rows: size.Rows,

		XPixel:   size.XPixel,
		YPixel:   size.YPixel,
		Graphics: termio.Graphics(os.Getenv),
	}); err != nil {
		return "", err
	}

	cfg, _ := config.Load()
	km := keymap{prefix: cfg.Prefix, binds: cfg.Binds, confirmKill: cfg.ConfirmKill}
	if km.prefix == 0 {
		km.prefix = DefaultPrefix
	}

	sess, err := termio.Enter(in, out)
	if err != nil {
		return "", err
	}
	defer sess.Restore()

	w := &lockedWriter{w: out}
	w.WriteString(enterAlt)
	defer w.WriteString(exitAlt)
	w.WriteString(pasteOn)
	defer w.WriteString(pasteOff)
	if cfg.Mouse {
		w.WriteString(mouseOn)
		defer w.WriteString(mouseOff)
	}

	escapeDelay := time.Duration(cfg.EscapeTime) * time.Millisecond

	// overlay is set while a local popup (the Ctrl-b m cheat-sheet) owns the
	// screen, so readFrames holds back server frames that would paint over it.
	var overlay atomic.Bool

	stopResize := make(chan struct{})
	defer close(stopResize)
	go termio.WatchResize(out, func(s termio.Size) {
		pc.Write(protocol.Message{Type: protocol.TypeResize, Cols: s.Cols, Rows: s.Rows, XPixel: s.XPixel, YPixel: s.YPixel})
	}, stopResize)

	// Input goroutine: stdin -> server. Ends when stdin errors or, on teardown,
	// when ir.close() releases it.
	ir := newInReader(in)
	defer ir.close()
	inputErr := make(chan error, 1)
	pal := cfg.Palette()
	go func() { inputErr <- forwardInput(ir, w, out, pc, km, &pal, escapeDelay, &overlay, listAgents(ep)) }()

	// Main goroutine: server -> stdout, until Bye or disconnect.
	clip := newClipSink()
	go clip.run(stopResize)
	reason, readErr := readFrames(pc, w, &overlay, clip.offer)

	select {
	case <-inputErr:
	default:
	}
	switch {
	case errors.Is(readErr, errDetached):
		return reason, nil
	case errors.Is(readErr, errServer):
		return "", readErr
	}
	return "", ErrLostServer
}

var (
	errDetached = errors.New("detached")
	errServer   = errors.New("server")
)

// JoinArgs builds a command line for Exec from shell arguments, quoting each
// one the server's tokenizer would otherwise split or strip, so
// `ngmux send-keys "echo a b" Enter` delivers "echo a b" as one token. Plain
// arguments pass through unchanged.
func JoinArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteArg(a)
	}
	return strings.Join(quoted, " ")
}

// quoteArg single-quotes a when it is empty or holds whitespace or a quote.
// The tokenizer has no escapes but joins adjacent quoted segments, so an
// embedded ' is written as '"'"'.
func quoteArg(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\"'") {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'"'"'`) + "'"
}

// Exec sends a one-shot command line to the daemon and prints its reply. It
// does not attach. Used by the `ngmux <command>` CLI form.
func Exec(ep ipc.Endpoint, line string) error {
	out, err := Query(ep, line, 0)
	if err == nil && out != "" {
		_, _ = io.WriteString(os.Stdout, out+"\n")
	}
	return err
}

// Query sends a one-shot command line to the daemon and returns its reply. Once
// connected it waits at most timeout for it, or as long as it takes if 0.
func Query(ep ipc.Endpoint, line string, timeout time.Duration) (string, error) {
	conn, err := ipc.Dial(ep)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line}); err != nil {
		return "", err
	}
	reply, err := pc.Read()
	if err != nil {
		return "", err
	}
	switch reply.Type {
	case protocol.TypeExecReply:
		return reply.Name, nil
	case protocol.TypeError:
		return "", errors.New(reply.Name)
	}
	return "", nil
}

// readFrames pumps server messages to the terminal until the session ends.
// While overlay is set a local popup owns the screen, so screen-painting
// messages are dropped; the input loop sends a Refresh when it clears the
// overlay, so the next frame is a clean full repaint. Text to copy also goes to
// clip, for the system clipboard. reason is what the server's bye said.
func readFrames(pc *protocol.Conn, out io.Writer, overlay *atomic.Bool, clip func(string)) (reason string, err error) {
	for {
		msg, err := pc.Read()
		if err != nil {
			return "", err
		}
		switch msg.Type {
		case protocol.TypeFrame:
			if overlay.Load() {
				continue
			}
			if _, err := out.Write(msg.Data); err != nil {
				return "", err
			}
		case protocol.TypeGraphics:
			// Image data draws nothing by itself, so it is written even while
			// an overlay is up: it is not sent again.
			if _, err := out.Write(msg.Data); err != nil {
				return "", err
			}
		case protocol.TypeSetClipboard:
			clip(clipboardText(msg))
			// An OSC 52 sequence: no visible output, so it is safe to write
			// even while the which-key overlay is up.
			if _, err := out.Write(msg.Data); err != nil {
				return "", err
			}
		case protocol.TypeExecReply:
			if msg.Name != "" && !overlay.Load() {
				out.Write([]byte("\x1b[999;1H\x1b[2K" + firstLine(msg.Name)))
			}
		case protocol.TypeBye:
			return msg.Name, errDetached
		case protocol.TypeError:
			return "", fmt.Errorf("%w: %s", errServer, msg.Name)
		}
	}
}

func firstLine(s string) string {
	if i := bytes.IndexByte([]byte(s), '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// forwardInput reads raw keystrokes and routes them: escape sequences (arrows,
// mouse) via handleEscape, the prefix key into command handling (including the
// ':' command prompt), everything else straight to the focused pane. term is
// the real terminal, used only to size the prefix cheat-sheet popup. escapeDelay
// is how long a lone Esc waits for the rest of a sequence before being sent.
//
// F12 (or a key bound to the passthrough command) toggles passthrough mode:
// while it is on, every byte — the prefix included — goes to the pane, so a
// multiplexer running inside a pane (nested tmux or ngmux) gets its own prefix.
// Only F12 is still intercepted, to turn it back off. The server is told about
// each change so it can show the mode in this client's status bar.
func forwardInput(br *inReader, out *lockedWriter, term *os.File, pc *protocol.Conn, km keymap, pal *theme.Palette, escapeDelay time.Duration, overlay *atomic.Bool, agents agentLister) error {
	prefix := km.prefix
	pass := false
	togglePass := func() error {
		pass = !pass
		n := 0
		if pass {
			n = 1
		}
		return pc.Write(protocol.Message{Type: protocol.TypePassthrough, N: n})
	}
	// While a prompt is open the screen holds still, so a busy pane cannot
	// paint over it or drag the cursor away. The Refresh afterwards brings
	// everything up to date; it must follow the end of the hold, or the frame
	// it asks for could be dropped too.
	prompt := func(spec promptSpec, settle time.Duration) string {
		time.Sleep(settle)
		overlay.Store(true)
		line := commandPrompt(br, out, pc, spec)
		overlay.Store(false)
		pc.Write(protocol.Message{Type: protocol.TypeRefresh})
		return line
	}
	for {
		b, err := br.ReadByte()
		if err != nil {
			return err
		}

		switch {
		case b == 0x1b:
			isF12, err := escapeKey(br, pc, escapeDelay, true)
			if err != nil {
				return err
			}
			if isF12 {
				if err := togglePass(); err != nil {
					return err
				}
			}

		case b == prefix && !pass:
			// Show the cheat-sheet while we block for the next key, unless the
			// user already typed it (a buffered byte) — then skip the flash.
			hide, shown := func() {}, false
			if br.Buffered() == 0 {
				hide, shown = showWhichKey(out, term, km, pal), true
			}
			cmd, err := br.ReadByte()
			if err != nil {
				hide()
				return err
			}
			hide()
			// Repaint over where the panel was. The Ctrl-b m and Ctrl-b a popups
			// own the screen themselves and refresh on their own after. A prompt waits for
			// this repaint to land before drawing on the bottom row.
			settle := time.Duration(0)
			ownPopup := (cmd == 'm' || cmd == agentsKey) && km.binds[string(rune(cmd))] == ""
			if shown && !ownPopup {
				pc.Write(protocol.Message{Type: protocol.TypeRefresh})
				settle = promptSettle
			}
			quick, isQuick := quickPrompts[cmd]
			switch {
			case cmd == ':':
				if prompt(linePrompt, settle) == cmdPassthrough {
					_ = togglePass()
				}
			case cmd == prefix:
				// prefix twice: send one literal prefix byte to the pane.
				pc.Write(protocol.Message{Type: protocol.TypeInput, Data: []byte{prefix}})
			case isQuick && km.binds[string(rune(cmd))] == "":
				prompt(quick, settle)
			case cmd == 0x1b:
				seq := readEscBody(br)
				if string(seq) == pasteStartSeq {
					// A paste is not a command key: drop it whole so
					// none of it reaches the pane as typed keys.
					_ = readPaste(br, nil, func([]byte) error { return nil })
					continue
				}
				if line, ok := arrowCommand(bytes.NewReader(seq[1:])); ok {
					pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line})
				}
			case cmd == 'm' && km.binds["m"] == "":
				// A local cheat-sheet: how to create, list and move between
				// sessions. Any key dismisses it. overlay keeps server frames
				// from painting over it while it is up.
				overlay.Store(true)
				hideHelp := showSessionHelp(out, term, pal)
				// Any key dismisses it; a paste does too, consumed whole so
				// none of it reaches the pane.
				if b, err := br.ReadByte(); err == nil && b == 0x1b {
					if string(readEscBody(br)) == pasteStartSeq {
						_ = readPaste(br, nil, func([]byte) error { return nil })
					}
				}
				hideHelp()
				overlay.Store(false)
				pc.Write(protocol.Message{Type: protocol.TypeRefresh})
			case cmd == agentsKey && km.binds[string(rune(agentsKey))] == "":
				overlay.Store(true)
				name, err := pickAgent(br, out, term, pal, agents, func(line string) {
					pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line})
				})
				overlay.Store(false)
				pc.Write(protocol.Message{Type: protocol.TypeRefresh})
				if err != nil {
					return err
				}
				if name != "" {
					pc.Write(protocol.Message{Type: protocol.TypeExec, Name: "agent focus " + name})
				}
			default:
				line, ok := km.resolveKey(cmd)
				if !ok {
					continue
				}
				if line == cmdPassthrough {
					if err := togglePass(); err != nil {
						return err
					}
					continue
				}
				if what := killPrompts[cmd]; what != "" && km.confirmKill && km.binds[string(rune(cmd))] == "" {
					prompt(confirmPrompt(what, line), settle)
					continue
				}
				pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line})
				if line == cmdDetach {
					return errDetached
				}
			}

		default:
			buf := []byte{b}
			for br.Buffered() > 0 {
				nb, e := br.ReadByte()
				if e != nil {
					break
				}
				if (nb == prefix && !pass) || nb == 0x1b {
					br.pushBack(nb)
					break
				}
				buf = append(buf, nb)
			}
			if err := pc.Write(protocol.Message{Type: protocol.TypeInput, Data: buf}); err != nil {
				return err
			}
		}
	}
}

// handleEscape consumes an escape sequence (0x1b already read). SGR mouse
// sequences become TypeMouse; anything else is forwarded verbatim as input. A
// lone Esc with nothing behind it within escapeDelay is forwarded on its own
// rather than held until the next keystroke.
func handleEscape(br *inReader, pc *protocol.Conn, escapeDelay time.Duration) error {
	_, err := escapeKey(br, pc, escapeDelay, false)
	return err
}

// f12Seq is what terminals send for an unmodified F12 key.
const f12Seq = "\x1b[24~"

// escapeKey is handleEscape that, when interceptF12 is set, does not forward
// an F12 key but reports it (isF12) for the caller to act on.
func escapeKey(br *inReader, pc *protocol.Conn, escapeDelay time.Duration, interceptF12 bool) (isF12 bool, err error) {
	b1, ok := br.ReadByteTimeout(escapeDelay)
	if !ok {
		return false, pc.Write(protocol.Message{Type: protocol.TypeInput, Data: []byte{0x1b}})
	}
	if b1 != '[' {
		return false, pc.Write(protocol.Message{Type: protocol.TypeInput, Data: []byte{0x1b, b1}})
	}
	b2, err := br.ReadByte()
	if err != nil {
		return false, pc.Write(protocol.Message{Type: protocol.TypeInput, Data: []byte{0x1b, '['}})
	}
	if b2 == '<' { // SGR mouse: ESC [ < Cb ; Cx ; Cy (M|m)
		var body []byte
		for {
			c, e := br.ReadByte()
			if e != nil {
				return false, nil
			}
			if c == 'M' || c == 'm' {
				body = append(body, c)
				break
			}
			body = append(body, c)
		}
		if msg, ok := parseSGRMouse(body); ok {
			return false, pc.Write(msg)
		}
		return false, nil
	}
	// Any other CSI: forward ESC [ b2 … up to and including the final byte.
	seq := []byte{0x1b, '[', b2}
	for !isCSIFinal(b2) {
		c, e := br.ReadByte()
		if e != nil {
			break
		}
		seq = append(seq, c)
		b2 = c
	}
	if interceptF12 && string(seq) == f12Seq {
		return true, nil
	}
	if string(seq) == pasteStartSeq {
		return false, readPaste(br, seq, func(b []byte) error {
			return pc.Write(protocol.Message{Type: protocol.TypeInput, Data: b})
		})
	}
	return false, pc.Write(protocol.Message{Type: protocol.TypeInput, Data: seq})
}

// readPaste reads the body of a bracketed paste (its start marker, if any, is
// passed in start) up to and including the end marker, handing it to emit.
// Everything in between is text: a prefix key, an Esc or an F12 inside a paste
// never acts on ngmux. A long paste is emitted in pieces of at most
// maxPasteChunk bytes, never splitting the end marker; if no byte arrives for
// pasteIdleTimeout (or the stream ends) before the end marker, the paste is
// closed out with what was read so far, plus an end marker when start had
// the start marker.
func readPaste(br *inReader, start []byte, emit func([]byte) error) error {
	end := []byte(pasteEndSeq)
	buf := append([]byte(nil), start...)
	for {
		c, ok := br.ReadByteTimeout(pasteIdleTimeout)
		if !ok {
			// Closed out without its end marker: add one when the start
			// marker went out, so an app in bracketed-paste mode leaves
			// paste mode instead of taking later keys as pasted text.
			if len(start) > 0 {
				buf = append(buf, end...)
			}
			break
		}
		buf = append(buf, c)
		if bytes.HasSuffix(buf, end) {
			break
		}
		if len(buf) >= maxPasteChunk {
			keep := partialSuffix(buf, end)
			if err := emit(buf[:len(buf)-keep]); err != nil {
				return err
			}
			buf = append([]byte(nil), buf[len(buf)-keep:]...)
		}
	}
	if len(buf) == 0 {
		return nil
	}
	return emit(buf)
}

// escBodyWait is how long readEscBody waits for each next byte of a sequence,
// so one split across reads (a slow SSH link) is still read whole, while a
// lone Esc costs at most this long.
const escBodyWait = 50 * time.Millisecond

// readEscBody returns the escape sequence whose ESC was just read, ESC
// included: the bytes up to a CSI's final byte, or the one byte after a lone
// ESC, stopping early if the next byte takes longer than escBodyWait.
func readEscBody(br *inReader) []byte {
	seq := []byte{0x1b}
	for {
		nb, ok := br.ReadByteTimeout(escBodyWait)
		if !ok {
			break
		}
		seq = append(seq, nb)
		if (len(seq) == 2 && nb != '[') || (len(seq) > 2 && isCSIFinal(nb)) {
			break
		}
	}
	return seq
}

// partialSuffix is the length of the longest suffix of b that is a proper
// prefix of marker: the bytes to hold back so marker is never split.
func partialSuffix(b, marker []byte) int {
	for n := len(marker) - 1; n > 0; n-- {
		if bytes.HasSuffix(b, marker[:n]) {
			return n
		}
	}
	return 0
}

func isCSIFinal(b byte) bool { return b >= 0x40 && b <= 0x7e }

// parseSGRMouse decodes the "Cb;Cx;Cy(M|m)" body of an SGR mouse report.
func parseSGRMouse(body []byte) (protocol.Message, bool) {
	if len(body) < 2 {
		return protocol.Message{}, false
	}
	final := body[len(body)-1]
	fields := bytes.Split(body[:len(body)-1], []byte{';'})
	if len(fields) != 3 {
		return protocol.Message{}, false
	}
	cb, err1 := strconv.Atoi(string(fields[0]))
	cx, err2 := strconv.Atoi(string(fields[1]))
	cy, err3 := strconv.Atoi(string(fields[2]))
	if err1 != nil || err2 != nil || err3 != nil {
		return protocol.Message{}, false
	}
	var kind string
	switch {
	case cb&64 != 0:
		if cb&1 != 0 {
			kind = protocol.MouseWheelDown
		} else {
			kind = protocol.MouseWheelUp
		}
	case cb&32 != 0:
		kind = protocol.MouseDrag
	case final == 'm':
		kind = protocol.MouseRelease
	default:
		kind = protocol.MousePress
	}
	return protocol.Message{
		Type: protocol.TypeMouse, Name: kind,
		MX: cx - 1, MY: cy - 1, MB: cb & (3 | 4 | 8 | 16), // button, plus shift, alt and ctrl
	}, true
}

// promptSpec is one flavour of the bottom-row line editor: the label drawn in
// front of what the user types, and how the typed text becomes the command
// line sent to the server. An empty command line sends nothing.
type promptSpec struct {
	label  string
	build  func(input string) string
	oneKey bool // the first key is the whole answer, no Enter needed
}

// killPrompts are the default keys that end running programs, and what they
// close, for the question asked first (see keymap.confirmKill). As in tmux, a
// `bind` of the same key and the commands themselves never ask.
var killPrompts = map[byte]string{
	'x': "close this pane",
	'&': "close this window",
}

// confirmPrompt asks before running line: y runs it, any other key does not.
func confirmPrompt(what, line string) promptSpec {
	return promptSpec{
		label:  "\x1b[7m " + what + " and end what runs in it? (y/n) \x1b[0m ",
		oneKey: true,
		build: func(answer string) string {
			if answer == "y" || answer == "Y" {
				return line
			}
			return ""
		},
	}
}

// linePrompt is the ':' command prompt: what is typed is the command line.
var linePrompt = promptSpec{label: ":", build: func(s string) string { return s }}

// namePrompt asks for a name and runs "cmd NAME"; a blank answer does nothing.
func namePrompt(label, cmd string) promptSpec {
	return promptSpec{label: label, build: func(s string) string {
		if name := strings.TrimSpace(s); name != "" {
			return cmd + " " + name
		}
		return ""
	}}
}

// quickPrompts are the prefix keys that open the prompt already aimed at one
// command, as in tmux: the user types only the argument. A config `bind` of the
// same key wins over these.
var quickPrompts = map[byte]promptSpec{
	',': namePrompt("rename window: ", "rename-window"),
	'$': namePrompt("rename session: ", "rename-session"),
}

// promptSettle is how long a prompt opened right after the which-key panel
// waits before drawing, so the Refresh that repaints behind the panel does not
// paint over it.
const promptSettle = 60 * time.Millisecond

// commandPrompt runs a line editor locally, drawing spec's label and the typed
// text on the bottom row. Enter sends spec.build of the text (if non-empty),
// Esc cancels. The caller repaints the row afterwards.
//
// It returns the command line that was entered. The passthrough command is
// client-side state, so it is returned without being sent; the caller acts on it.
func commandPrompt(br *inReader, out *lockedWriter, pc *protocol.Conn, spec promptSpec) string {
	var buf []byte
	draw := func() { out.WriteString("\x1b[?25h\x1b[999;1H\x1b[2K" + spec.label + string(buf)) }
	draw()
	for {
		b, err := br.ReadByte()
		if err != nil {
			return ""
		}
		if spec.oneKey && b != 0x1b {
			buf, b = []byte{b}, '\r'
		}
		switch b {
		case '\r', '\n':
			line := strings.TrimSpace(spec.build(string(buf)))
			if line != "" && line != cmdPassthrough {
				pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line})
			}
			return line
		case 0x1b: // Esc: cancel (swallow a following arrow-key body if any)
			if string(readEscBody(br)) == pasteStartSeq {
				// A paste types its text into the prompt, up to its first
				// line break; it never cancels or submits it.
				lineDone := false
				_ = readPaste(br, nil, func(b []byte) error {
					buf, lineDone = appendPromptPaste(buf, b, lineDone)
					return nil
				})
				draw()
				continue
			}
			return ""
		case 0x7f, 0x08:
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
			draw()
		default:
			if b >= 0x20 && b < 0x7f {
				buf = append(buf, b)
				draw()
			}
		}
	}
}

// appendPromptPaste adds one piece of a paste to the prompt's text: printable
// ASCII only (what the prompt accepts when typed), stopping for good at the
// first line break so a multi-line paste cannot submit anything. done carries
// that stop across pieces.
func appendPromptPaste(buf, piece []byte, done bool) ([]byte, bool) {
	piece = bytes.ReplaceAll(piece, []byte(pasteEndSeq), nil)
	for _, b := range piece {
		if done {
			break
		}
		switch {
		case b == '\r' || b == '\n':
			done = true
		case b >= 0x20 && b < 0x7f:
			buf = append(buf, b)
		}
	}
	return buf, done
}

// cmdDetach is the one command line the input loop reacts to locally: after
// sending it the client stops reading input and lets Attach return.
const cmdDetach = "detach-client"

// cmdPassthrough toggles passthrough mode (see forwardInput). It is handled by
// the client and never sent to the server. F12 does the same without the
// prefix; `bind <key> passthrough` puts it on a prefix key too.
const cmdPassthrough = "passthrough"

// defaultKeyCommands maps the key pressed after the prefix to the command line
// sent to the server. Digits 0-9 (select-window) and the arrow keys are handled
// separately. Config `bind` directives override entries here.
var defaultKeyCommands = map[byte]string{
	'"': "split-window -v", // top / bottom
	'%': "split-window -h", // left / right
	'o': "select-pane",     // next pane
	';': "previous-pane",
	'x': "kill-pane",
	'c': "new-window",
	'n': "next-window",
	'p': "previous-window",
	'&': "kill-window",
	'(': "previous-session",
	')': "next-session",
	'[': "copy-mode",
	']': "paste-buffer",
	'z': "resize-pane -Z", // toggle full-screen zoom for the active pane
	'q': "display-panes",  // briefly show each pane's index
	'{': "swap-pane -U",   // swap the active pane with the previous one
	'}': "swap-pane -D",   // swap the active pane with the next one
	'!': "break-pane",     // move the active pane into its own window
	'H': "resize-pane -L",
	'J': "resize-pane -D",
	'K': "resize-pane -U",
	'L': "resize-pane -R",
	'd': cmdDetach,
}

// legacyBindCommands translates the short command names older ngmux.conf files
// use in `bind` directives into current command lines. A bind value that is not
// listed here is passed through unchanged, so a new config can bind a full
// command line directly (e.g. `bind S split-window -v`).
var legacyBindCommands = map[string]string{
	"split-vertical":   "split-window -v",
	"split-horizontal": "split-window -h",
	"focus-next":       "select-pane",
	"focus-prev":       "previous-pane",
	"focus-previous":   "previous-pane",
	"paste":            "paste-buffer",
	"detach":           cmdDetach,
	"prev-window":      "previous-window",
	"prev-session":     "previous-session",
}

// resolveKey maps the byte after the prefix to a server command line. ok is
// false when the key is unbound.
func (km keymap) resolveKey(key byte) (line string, ok bool) {
	if b, bound := km.binds[string(rune(key))]; bound {
		if mapped, isLegacy := legacyBindCommands[b]; isLegacy {
			return mapped, true
		}
		return b, true
	}
	if key >= '0' && key <= '9' {
		return "select-window " + string(rune(key)), true
	}
	if line, has := defaultKeyCommands[key]; has {
		return line, true
	}
	return "", false
}

// arrowCommand reads the "[A|B|C|D" body of an arrow key pressed after the
// prefix (the leading ESC is already consumed) and maps it to a focus move.
func arrowCommand(br io.ByteReader) (string, bool) {
	if b1, err := br.ReadByte(); err != nil || b1 != '[' {
		return "", false
	}
	b2, err := br.ReadByte()
	if err != nil {
		return "", false
	}
	switch b2 {
	case 'A', 'D':
		return "previous-pane", true
	case 'B', 'C':
		return "select-pane", true
	}
	return "", false
}
