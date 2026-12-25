//go:build !windows

// Package e2e exercises the daemon and client together over a real pty, the
// same way an interactive terminal would drive ngmux.
package e2e

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/MauricioJC3/ng_mux/internal/client"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/server"
)

// execCmd sends a one-shot command line to the daemon and returns its reply.
func execCmd(t *testing.T, ep ipc.Endpoint, line string) string {
	t.Helper()
	conn, err := ipc.Dial(ep)
	if err != nil {
		t.Fatalf("dial for exec: %v", err)
	}
	defer conn.Close()
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeExec, Name: line}); err != nil {
		t.Fatalf("exec write: %v", err)
	}
	reply, err := pc.Read()
	if err != nil {
		t.Fatalf("exec read: %v", err)
	}
	return reply.Name
}

// killServer tells a running daemon to shut down.
func killServer(ep ipc.Endpoint) {
	conn, err := ipc.Dial(ep)
	if err != nil {
		return
	}
	pc := protocol.NewConn(conn)
	_ = pc.Write(protocol.Message{Type: protocol.TypeKillServer})
	_, _ = pc.Read()
	conn.Close()
}

// harness starts an in-process daemon and attaches one client through a pty.
type harness struct {
	t      *testing.T
	master *os.File
	slave  *os.File
	ep     ipc.Endpoint
	srvErr chan error
	cliErr chan error
	mu     sync.Mutex
	buf    strings.Builder
	logs   lockedBuffer // the daemon's log output
}

// lockedBuffer collects the daemon log, which is written from many goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// logText returns everything the daemon has logged so far.
func (h *harness) logText() string {
	h.logs.mu.Lock()
	defer h.logs.mu.Unlock()
	return h.logs.buf.String()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessOn(t, "")
}

// newHarnessOn is newHarness with the first client attaching to the named
// session ("" means the default one).
func newHarnessOn(t *testing.T, session string) *harness {
	t.Helper()
	// The daemon runs in-process here and starts panes with $SHELL. Force a
	// plain POSIX shell so a developer's interactive rc files (prompt wizards,
	// Nerd-Font checks, etc.) cannot take over the pane and break assertions.
	t.Setenv("SHELL", "/bin/sh")
	// The client runs in-process too: keep it off the developer's clipboard.
	t.Setenv("SSH_CONNECTION", "e2e")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	ep := ipc.Endpoint{Name: "e2e-" + strings.ReplaceAll(t.Name(), "/", "_")}
	ipc.Remove(ep)

	h := &harness{t: t, ep: ep, srvErr: make(chan error, 1), cliErr: make(chan error, 1)}

	ready := make(chan struct{})
	go func() {
		// server.Run blocks; signal readiness once the socket is dialable.
		go func() {
			for i := 0; i < 200; i++ {
				if c, err := ipc.Dial(ep); err == nil {
					c.Close()
					close(ready)
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		h.srvErr <- server.Run(ep, 80, 24, log.New(&h.logs, "", log.LstdFlags))
	}()

	select {
	case <-ready:
	case err := <-h.srvErr:
		t.Fatalf("server exited before ready: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("server never became ready")
	}

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	if err := pty.Setsize(slave, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatalf("setsize: %v", err)
	}
	h.master, h.slave = master, slave

	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				h.mu.Lock()
				h.buf.Write(b[:n])
				h.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	go func() { h.cliErr <- client.Attach(ep, session, slave, slave) }()

	t.Cleanup(func() {
		killServer(ep)
		select {
		case <-h.cliErr:
		case <-time.After(2 * time.Second):
		}
		select {
		case <-h.srvErr:
		case <-time.After(2 * time.Second):
		}
		_ = master.Close()
		_ = slave.Close()
		ipc.Remove(ep)
	})

	return h
}

func (h *harness) send(s string) {
	h.t.Helper()
	if _, err := h.master.Write([]byte(s)); err != nil {
		h.t.Fatalf("write to pty: %v", err)
	}
}

func (h *harness) screen() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.buf.String()
}

// reset drops everything received so far. Use it right before an action that
// triggers a full repaint (window/session switch, resize) so subsequent
// assertions see only freshly painted content.
func (h *harness) reset() {
	h.mu.Lock()
	h.buf.Reset()
	h.mu.Unlock()
}

func (h *harness) refute(unwanted string, settle time.Duration) {
	h.t.Helper()
	time.Sleep(settle)
	if strings.Contains(h.screen(), unwanted) {
		h.t.Fatalf("did not expect %q on screen; got:\n%q", unwanted, h.screen())
	}
}

// waitFor polls the accumulated terminal output until it contains want.
func (h *harness) waitFor(want string, timeout time.Duration) bool {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(h.screen(), want) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestEchoInPane(t *testing.T) {
	h := newHarness(t)
	// Give the shell a moment to start, then run a command.
	time.Sleep(300 * time.Millisecond)
	h.send("printf MARKER_ONE\r")
	if !h.waitFor("MARKER_ONE", 3*time.Second) {
		t.Fatalf("expected shell output in pane; got:\n%q", h.screen())
	}
}

func TestStatusBarShowsSession(t *testing.T) {
	h := newHarness(t)
	// The session pill " 0 " is followed by window 0's tab, " 0 sh ".
	if !h.waitFor(" 0 sh ", 2*time.Second) {
		t.Fatalf("status bar never showed the session name; got:\n%q", h.screen())
	}
}

func TestSplitShowsBothPanes(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("printf PANE_AAA\r")
	if !h.waitFor("PANE_AAA", 3*time.Second) {
		t.Fatalf("first pane never produced output; got:\n%q", h.screen())
	}
	h.send("\x02%") // split left/right; focus moves to the new pane
	time.Sleep(500 * time.Millisecond)
	h.send("printf PANE_BBB\r")
	if !h.waitFor("PANE_BBB", 3*time.Second) {
		t.Fatalf("second pane never produced output; got:\n%q", h.screen())
	}
	// Both panes are visible at once.
	if !strings.Contains(h.screen(), "PANE_AAA") {
		t.Fatalf("first pane vanished after split; got:\n%q", h.screen())
	}
}

func TestNewWindowIsolatesContent(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("printf WIN_ZERO\r")
	if !h.waitFor("WIN_ZERO", 3*time.Second) {
		t.Fatalf("window 0 never produced output; got:\n%q", h.screen())
	}

	h.send("\x02c") // new window, becomes current
	time.Sleep(600 * time.Millisecond)
	h.reset()
	h.send("printf WIN_ONE\r")
	if !h.waitFor("WIN_ONE", 3*time.Second) {
		t.Fatalf("new window never produced output; got:\n%q", h.screen())
	}
	h.refute("WIN_ZERO", 300*time.Millisecond) // window 0's content is not shown here

	h.reset()
	h.send("\x02p") // back to window 0
	if !h.waitFor("WIN_ZERO", 3*time.Second) {
		t.Fatalf("returning to window 0 did not restore its content; got:\n%q", h.screen())
	}
	h.refute("WIN_ONE", 300*time.Millisecond)
}

func TestKillWindowReturnsToRemaining(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("printf HOME_MARK\r")
	if !h.waitFor("HOME_MARK", 3*time.Second) {
		t.Fatalf("window 0 never produced output; got:\n%q", h.screen())
	}
	h.send("\x02c") // second window
	time.Sleep(600 * time.Millisecond)
	h.reset()
	h.send("\x02&y") // kill the second window -> back to window 0
	if !h.waitFor("HOME_MARK", 3*time.Second) {
		t.Fatalf("killing a window did not return to the remaining one; got:\n%q", h.screen())
	}
}

func TestKillLastWindowEndsSessionAndClient(t *testing.T) {
	h := newHarness(t)
	time.Sleep(400 * time.Millisecond)
	h.send("\x02&y") // kill the only window -> session empties -> server stops
	select {
	case <-h.cliErr:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not exit after the last window was killed")
	}
	h.cliErr <- nil // let cleanup's receive proceed
}

// listSessions asks the daemon for its session names over a throwaway connection.
func listSessions(t *testing.T, ep ipc.Endpoint) []string {
	t.Helper()
	conn, err := ipc.Dial(ep)
	if err != nil {
		t.Fatalf("dial list: %v", err)
	}
	defer conn.Close()
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeListReq}); err != nil {
		t.Fatalf("list write: %v", err)
	}
	reply, err := pc.Read()
	if err != nil {
		t.Fatalf("list read: %v", err)
	}
	names := make([]string, 0, len(reply.Sessions))
	for _, s := range reply.Sessions {
		names = append(names, s.Name)
	}
	return names
}

// TestFirstNamedSessionIsTheOnlyOne: `ngmux new -t test` on a fresh server must
// create just "test", not an extra unrequested "0" alongside it.
func TestFirstNamedSessionIsTheOnlyOne(t *testing.T) {
	h := newHarnessOn(t, "test")
	time.Sleep(300 * time.Millisecond)
	if got := listSessions(t, h.ep); len(got) != 1 || got[0] != "test" {
		t.Fatalf("sessions = %v, want [test]", got)
	}
}

// TestKillSessionDetachesItsClient: killing the session a client is viewing
// detaches that client instead of moving it into another session.
func TestKillSessionDetachesItsClient(t *testing.T) {
	h := newHarness(t) // client on session "0"
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, "new-session -s other")
	execCmd(t, h.ep, "kill-session -t 0")
	select {
	case <-h.cliErr:
	case <-time.After(3 * time.Second):
		t.Fatalf("client was not detached; sessions = %v", listSessions(t, h.ep))
	}
	h.cliErr <- nil // let cleanup's receive proceed
	if got := listSessions(t, h.ep); len(got) != 1 || got[0] != "other" {
		t.Fatalf("sessions = %v, want [other]", got)
	}
}

func TestNamedSessionAppearsInList(t *testing.T) {
	h := newHarness(t) // default client on session "0"
	time.Sleep(200 * time.Millisecond)

	// A second client attaches to a new named session.
	conn, err := ipc.Dial(h.ep)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeAttach, Name: "work", Cols: 80, Rows: 24}); err != nil {
		t.Fatalf("attach write: %v", err)
	}
	defer conn.Close()
	time.Sleep(300 * time.Millisecond)

	// Ask a third, throwaway connection for the session list.
	lc, err := ipc.Dial(h.ep)
	if err != nil {
		t.Fatalf("dial list: %v", err)
	}
	defer lc.Close()
	lpc := protocol.NewConn(lc)
	if err := lpc.Write(protocol.Message{Type: protocol.TypeListReq}); err != nil {
		t.Fatalf("list write: %v", err)
	}
	reply, err := lpc.Read()
	if err != nil {
		t.Fatalf("list read: %v", err)
	}
	names := map[string]bool{}
	for _, s := range reply.Sessions {
		names[s.Name] = true
	}
	if !names["0"] || !names["work"] {
		t.Fatalf("expected sessions 0 and work, got %+v", reply.Sessions)
	}
}

func TestCopyModeShowsScrollback(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)

	// Print many numbered lines so the earliest scroll off the 24-row screen,
	// then a completion marker. Frames are diffs, so "SBK_60" itself may only
	// reach the wire as "60" painted after an "SBK_" already on screen; the
	// marker shares no cell with those lines (and is not in the echoed
	// command), so it always arrives whole.
	h.send("i=1; while [ $i -le 60 ]; do printf 'SBK_%d\\n' $i; i=$((i+1)); done; printf 'zq%sdone\\n' zq-\r")
	if !h.waitFor("zqzq-done", 4*time.Second) {
		t.Fatalf("bulk output never finished; got tail:\n%q", tail(h.screen(), 400))
	}
	// SBK_1 has long since scrolled past the live screen.
	h.reset()
	h.send("\x02[") // enter copy-mode
	time.Sleep(150 * time.Millisecond)
	h.send("g") // jump to the oldest line
	if !h.waitFor("SBK_1", 3*time.Second) {
		t.Fatalf("copy-mode did not reveal scrolled-off output; got:\n%q", h.screen())
	}
	if !h.waitFor("COPY", 2*time.Second) {
		t.Fatalf("status bar never showed the COPY indicator; got:\n%q", h.screen())
	}
	h.send("q") // leave copy-mode
}

func TestConfigOverridesPrefix(t *testing.T) {
	confDir := t.TempDir()
	confPath := filepath.Join(confDir, "ngmux.conf")
	if err := os.WriteFile(confPath, []byte("set prefix C-a\nset history-limit 500\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NGMUX_CONFIG", confPath)

	h := newHarness(t) // server + client both read NGMUX_CONFIG
	time.Sleep(300 * time.Millisecond)

	h.send("printf CFG_AAA\r")
	if !h.waitFor("CFG_AAA", 3*time.Second) {
		t.Fatalf("first pane never produced output; got:\n%q", h.screen())
	}
	h.send("\x01%") // C-a + % : split, using the configured prefix
	time.Sleep(500 * time.Millisecond)
	h.send("printf CFG_BBB\r")
	if !h.waitFor("CFG_BBB", 3*time.Second) {
		t.Fatalf("split via configured prefix did not create a working pane; got:\n%q", h.screen())
	}
	if !strings.Contains(h.screen(), "CFG_AAA") {
		t.Fatalf("original pane vanished; got:\n%q", h.screen())
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// TestExecArgsKeepQuoting is the `ngmux send-keys -t 0 "echo QA QB" Enter`
// form: each shell argument must reach the server as one token, so the pane
// runs `echo QA QB` instead of `echoQAQB`.
func TestExecArgsKeepQuoting(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	line := client.JoinArgs([]string{"send-keys", "-t", "0", "echo QA QB", "Enter"})
	if err := client.Exec(h.ep, line); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if !h.waitFor("QA QB", 3*time.Second) {
		t.Fatalf("pane did not get the quoted argument whole; got:\n%q", h.screen())
	}
}

func TestExecSendKeysReachesPane(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, `send-keys -t 0 "printf EXEC_MARK" Enter`)
	if !h.waitFor("EXEC_MARK", 3*time.Second) {
		t.Fatalf("send-keys did not reach the pane; got:\n%q", h.screen())
	}
}

func TestExecRenameWindowShowsInStatus(t *testing.T) {
	h := newHarness(t)
	if !h.waitFor("^b menu", 2*time.Second) {
		t.Fatalf("status never appeared")
	}
	execCmd(t, h.ep, "rename-window BUILDX")
	if !h.waitFor("BUILDX", 3*time.Second) {
		t.Fatalf("renamed window not shown in status bar; got:\n%q", h.screen())
	}
}

func TestExecRenameSessionReflectedInList(t *testing.T) {
	h := newHarness(t)
	time.Sleep(200 * time.Millisecond)
	execCmd(t, h.ep, "rename-session prod")
	out := execCmd(t, h.ep, "list-sessions")
	if !strings.Contains(out, "prod:") {
		t.Fatalf("list-sessions after rename = %q, want it to mention 'prod:'", out)
	}
}

// prefix ',' / '$' open the prompt aimed at rename-window / rename-session:
// the user types only the name, and Enter shows it in the status bar.
func TestPrefixQuickRenameShowsInStatus(t *testing.T) {
	h := newHarness(t)
	if !h.waitFor("^b menu", 2*time.Second) {
		t.Fatalf("status never appeared")
	}
	for _, c := range []struct{ key, label, name string }{
		{",", "rename window: ", "QWIN"},
		{"$", "rename session: ", "QSESS"},
	} {
		h.send("\x02" + c.key)
		h.send(c.name)
		if !h.waitFor(c.label+c.name, 2*time.Second) {
			t.Fatalf("prefix %s did not open the %q prompt; got:\n%q", c.key, c.label, h.screen())
		}
		// Only what is painted after Enter counts: the prompt itself echoes
		// the name too.
		h.reset()
		h.send("\r")
		if !h.waitFor(c.name, 3*time.Second) {
			t.Fatalf("prefix %s rename %q not shown in status bar; got:\n%q", c.key, c.name, h.screen())
		}
	}
	if out := execCmd(t, h.ep, "list-sessions"); !strings.Contains(out, "QSESS:") {
		t.Fatalf("list-sessions after prefix $ = %q, want it to mention 'QSESS:'", out)
	}
}

func TestCommandPromptSplits(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("printf PROMPT_A\r")
	if !h.waitFor("PROMPT_A", 3*time.Second) {
		t.Fatalf("first pane never produced output")
	}
	h.send("\x02:") // prefix then ':' opens the command prompt
	time.Sleep(150 * time.Millisecond)
	h.send("split-window -h\r") // type the command and run it
	time.Sleep(500 * time.Millisecond)
	h.send("printf PROMPT_B\r")
	if !h.waitFor("PROMPT_B", 3*time.Second) {
		t.Fatalf("command-prompt split did not create a working pane; got:\n%q", h.screen())
	}
	if !strings.Contains(h.screen(), "PROMPT_A") {
		t.Fatalf("original pane vanished after prompt split")
	}
}

func TestSelectLayoutKeepsPanes(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, "split-window -h")
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, "split-window -v")
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, "select-layout even-horizontal")
	out := execCmd(t, h.ep, "list-windows")
	if !strings.Contains(out, "3 panes") {
		t.Fatalf("expected 3 panes after splits+layout; list-windows = %q", out)
	}
}

func TestMouseClickFocusesPane(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	execCmd(t, h.ep, "split-window -h") // focus is now on the right pane
	time.Sleep(400 * time.Millisecond)
	// SGR mouse press at column 3, row 3 (1-based) -> inside the LEFT pane.
	h.send("\x1b[<0;3;3M")
	h.send("\x1b[<0;3;3m")
	time.Sleep(200 * time.Millisecond)
	// Keystrokes now go to the left pane.
	h.send("printf LEFT_HIT\r")
	if !h.waitFor("LEFT_HIT", 3*time.Second) {
		t.Fatalf("click did not move focus to the left pane; got:\n%q", h.screen())
	}
}

func TestStatusBarPlusButtonAddsWindow(t *testing.T) {
	h := newHarness(t)
	if !h.waitFor("^b menu", 2*time.Second) {
		t.Fatalf("status bar never appeared; got:\n%q", h.screen())
	}
	// Status row is the last row (24 in a 24-row terminal). " 0 " + " " +
	// " 0 sh " is 10 cells, so the " + " button sits at 1-based columns 11-13.
	h.send("\x1b[<0;13;24M")
	h.send("\x1b[<0;13;24m")
	out := ""
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		out = execCmd(t, h.ep, "list-windows")
		if strings.Count(out, "panes") >= 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("clicking [+] did not add a window; list-windows = %q", out)
}

func TestStatusBarClickSwitchesWindow(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("printf STATUS_W0\r")
	if !h.waitFor("STATUS_W0", 3*time.Second) {
		t.Fatalf("window 0 never produced output")
	}
	h.send("\x02c") // new window, now on window 1
	time.Sleep(500 * time.Millisecond)
	h.reset()
	// Click window 0's entry in the status bar (1-based column 7 is inside " 0 sh ").
	h.send("\x1b[<0;7;24M")
	h.send("\x1b[<0;7;24m")
	if !h.waitFor("STATUS_W0", 3*time.Second) {
		t.Fatalf("clicking the window entry did not switch back to window 0; got:\n%q", h.screen())
	}
}

func TestDetachStopsClient(t *testing.T) {
	h := newHarness(t)
	time.Sleep(200 * time.Millisecond)
	h.send("\x02d")
	select {
	case err := <-h.cliErr:
		if err != nil {
			t.Fatalf("client returned error on detach: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client did not exit after detach")
	}
	// Re-fill cliErr so cleanup's receive does not block.
	h.cliErr <- nil
}

// TestBracketedPasteEndToEnd: the client turns bracketed paste on in the real
// terminal, so pastes arrive marked; a shell that never asked for it (plain
// sh) gets just the pasted text, with no stray "[200~" echoed back.
func TestBracketedPasteEndToEnd(t *testing.T) {
	h := newHarness(t)
	if !h.waitFor("\x1b[?2004h", 3*time.Second) {
		t.Fatalf("client never enabled bracketed paste on the terminal; got:\n%q", h.screen())
	}
	h.send("\x1b[200~echo pasted-$((40+2))\x1b[201~\r")
	if !h.waitFor("pasted-42", 3*time.Second) {
		t.Fatalf("paste did not run; got:\n%q", h.screen())
	}
	h.refute("200~", 200*time.Millisecond)
}

// TestCursorShapeEndToEnd: a shape the pane's app sets reaches the real
// terminal, and detaching puts the terminal's default shape back.
func TestCursorShapeEndToEnd(t *testing.T) {
	h := newHarness(t)
	h.send("printf '\\033[5 q'\r")
	if !h.waitFor("\x1b[5 q", 3*time.Second) {
		t.Fatalf("cursor shape never reached the terminal; got:\n%q", h.screen())
	}
	h.reset()
	h.send("\x02d")
	if !h.waitFor("\x1b[0 q", 3*time.Second) {
		t.Fatalf("detach did not restore the default cursor shape; got:\n%q", h.screen())
	}
}

// TestInnerClipboardEndToEnd: an app in a pane copying with OSC 52 sets the
// real terminal's clipboard through ngmux.
func TestInnerClipboardEndToEnd(t *testing.T) {
	h := newHarness(t)
	h.send("printf '\\033]52;c;aG9sYSBtdW5kbw==\\a'\r") // "hola mundo"
	if !h.waitFor("\x1b]52;c;aG9sYSBtdW5kbw==\a", 3*time.Second) {
		t.Fatalf("OSC 52 never reached the terminal; got:\n%q", h.screen())
	}
}

// An image a program shows with kitty unicode placeholders reaches the real
// terminal: its data, and then cells that keep their combining marks.
func TestImagePlaceholdersEndToEnd(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "nxgterm")
	h := newHarness(t)
	h.send(`printf '\033_Ga=T,U=1,i=42,f=100,m=1;QUJD\033\\\033_Gm=0;QQ==\033\\'; ` +
		`printf '\033[38;5;42m\364\216\273\256\314\205\314\205\364\216\273\256\314\205\314\215\033[m\n'` + "\r")
	cells := "\U0010EEEE\u0305\u0305\U0010EEEE\u0305\u030d"
	if !h.waitFor(cells, 3*time.Second) {
		t.Fatalf("placeholder cells never reached the terminal whole; got:\n%q", h.screen())
	}
	got := h.screen()
	data := strings.Index(got, "\x1b_Ga=T,U=1,i=42,f=100,m=1,q=2;QUJD\x1b\\\x1b_Gm=0,q=2;QQ==\x1b\\")
	if data < 0 || data > strings.Index(got, cells) {
		t.Fatalf("image data missing or after its cells (at %d); got:\n%q", data, got)
	}
}

// Programs scale images by the size of a cell in pixels, which they work out
// from the terminal's own size: a pane reports it like the real terminal does,
// also in a new split and after the terminal's font changes.
func TestPanePixelSizeEndToEnd(t *testing.T) {
	probe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	run := " NGMUX_E2E_WINSIZE=1 '" + probe + "'\r"
	resize := func(cellW, cellH uint16) {
		if err := pty.Setsize(h.slave, &pty.Winsize{Rows: 24, Cols: 80, X: 80 * cellW, Y: 24 * cellH}); err != nil {
			t.Fatal(err)
		}
		// The harness pty is no one's controlling terminal: signal by hand.
		if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	resize(8, 17)
	h.send(run)
	if !h.waitFor("cell=8x17", 3*time.Second) {
		t.Fatalf("pane does not report the cell size; got:\n%q", tail(h.screen(), 600))
	}
	resize(10, 20)
	h.send(run)
	if !h.waitFor("cell=10x20", 3*time.Second) {
		t.Fatalf("pane kept the old cell size; got:\n%q", tail(h.screen(), 600))
	}
	h.reset()
	execCmd(t, h.ep, "split-window -v")
	time.Sleep(300 * time.Millisecond)
	h.send(run)
	if !h.waitFor("cell=10x20", 3*time.Second) {
		t.Fatalf("new pane does not report the cell size; got:\n%q", tail(h.screen(), 600))
	}
}

// TestMain lets the test binary double as the program that prints the size of
// a cell, as seen from inside a pane.
func TestMain(m *testing.M) {
	runAsPane()
	runAsDaemon()
	if os.Getenv("NGMUX_E2E_WINSIZE") != "" {
		ws, err := pty.GetsizeFull(os.Stdin)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Printf("cell=%dx%d\n", ws.X/ws.Cols, ws.Y/ws.Rows)
		os.Exit(0)
	}
	os.Exit(m.Run())
}
