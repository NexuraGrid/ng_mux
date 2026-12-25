package server

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/saved"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// stateHome sends what this test saves to a folder of its own.
func stateHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
}

// savingServer is a test server that saves, and whose panes have a real
// emulator.
func savingServer(t *testing.T) (*Server, *fakeFleet, *bytes.Buffer) {
	t.Helper()
	srv, ff := newTestServerWith(t, func(o *sessionOpts) {
		fake := o.newPane
		o.newPane = func(id layout.PaneID, cols, rows int, shell []string, dir string, hist int) (*pane, error) {
			p, err := fake(id, cols, rows, shell, dir, hist)
			term := vterm.New(cols, rows, nil)
			term.SetHistoryLimit(hist)
			p.vt = term
			return p, err
		}
	})
	logs := &bytes.Buffer{}
	srv.log = log.New(logs, "", 0)
	store, err := saved.Open("test")
	if err != nil {
		t.Fatal(err)
	}
	srv.store = store
	return srv, ff, logs
}

// panesOf lists the panes of a session: window by window, in layout order.
func panesOf(sess *session) (all []*pane) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	for _, w := range sess.windows {
		for _, id := range layout.Panes(w.tree) {
			all = append(all, w.panes[id])
		}
	}
	return all
}

func shown(p *pane) string { return paneText(p.vt.Freeze(), 0) }

func TestSessionsComeBack(t *testing.T) {
	stateHome(t)
	src := t.TempDir()
	srv, _, _ := savingServer(t)
	for _, name := range []string{"work", "logs"} {
		if _, err := srv.getOrCreateSession(name); err != nil {
			t.Fatal(err)
		}
	}
	work := srv.sessionByName("work")
	work.resize(120, 40, 0, 0)
	for _, line := range []string{"rename-window -t work api", "split-window -t work -h", "resize-pane -t work -L 10",
		"split-window -t work", "new-window -t work", "rename-window -t work tests", "split-window -t work",
		"resize-pane -t work -Z", "select-window -t work 0", "select-pane -t work 1"} {
		exec(t, srv, line)
	}
	work.lastInput.Store(time.Now().UnixNano())
	panes := panesOf(work)
	if len(panes) != 5 {
		t.Fatalf("%d panes", len(panes))
	}
	panes[1].feed([]byte("$ make\r\n\x1b[31merror 7\x1b[0m\r\n"))
	panes[0].feed([]byte("\x1b]9;9;" + src + "\x07"))
	keep := newSaver(srv, true)
	keep.save(true, true)
	want := keep.last

	// The power goes: nothing else of the first server is left.
	again, ff, logs := savingServer(t)
	again.restore(true)
	if logs.Len() > 0 {
		t.Fatalf("log: %s", logs)
	}
	got := newSaver(again, true)
	got.save(false, true)
	for _, st := range []*saved.State{&want, &got.last} { // the names of the texts are new
		for _, s := range st.Sessions {
			for _, w := range s.Windows {
				for i := range w.Panes {
					w.Panes[i].Text = ""
					if w.Panes[i].Dir != src {
						w.Panes[i].Dir = ""
					}
				}
			}
		}
	}
	want.Sessions[0].Windows[0].Panes[0].Dir = "" // these shells do not say it again
	if !reflect.DeepEqual(got.last, want) {
		t.Errorf("came back as\n%+v\nwas\n%+v", got.last, want)
	}
	if want.Front != "work" || again.sessionFor("") != "work" || again.sessionFor("x") != "x" {
		t.Errorf("a client that names no session gets %q", again.sessionFor(""))
	}
	back := panesOf(again.sessionByName("work"))
	text := shown(back[1])
	if !strings.Contains(text, "$ make\nerror 7\n") || !strings.Contains(text, "ngmux restored this pane, saved 20") {
		t.Errorf("the pane shows %q", text)
	}
	if fp := ff.byID(1); fp.dir != src || !reflect.DeepEqual(fp.argv, []string{"/bin/fakesh"}) {
		t.Errorf("started %q in %q", fp.argv, fp.dir)
	}
	home, _ := os.UserHomeDir()
	if fp := ff.byID(2); fp.dir != home {
		t.Errorf("without a known folder it starts in %q", fp.dir)
	}

	sess := again.sessionByName("work")
	sess.greet()
	if !strings.Contains(sess.message, "restored") {
		t.Error("the user is not told")
	}
	sess.message = ""
	if sess.greet(); sess.message != "" {
		t.Error("the user is told twice")
	}
}

func TestAgentConversationComesBack(t *testing.T) {
	stateHome(t)
	dir := t.TempDir()
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	exec(t, srv, "split-window")
	exec(t, srv, "split-window -h")
	exec(t, srv, "select-layout tiled")
	exec(t, srv, "split-window")
	p := panesOf(srv.sessionByName("0"))
	report := func(p *pane, more ...string) {
		t.Helper()
		if err := srv.agentReport(append([]string{"--pane", itoa(p.uid)}, more...)); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.agentRegister([]string{"api", "--pane", itoa(p[0].uid), "--role", "backend"}); err != nil {
		t.Fatal(err)
	}
	report(p[0], "--kind", "claude", "--session", "abc-1", "--state", "working", "--dir", dir)
	report(p[1], "--kind", "codex", "--session", "def-2", "--state", "idle", "--dir", dir)
	report(p[2], "--kind", "claude", "--session", "x;rm -rf", "--state", "idle", "--dir", dir)
	report(p[3], "--kind", "claude", "--session", "ended", "--state", "idle", "--dir", dir)
	report(p[3], "--kind", "claude", "--session", "ended", "--state", "exited")
	p[0].agent.accepts = true
	newSaver(srv, true).save(true, true)

	again, ff, _ := savingServer(t)
	again.restore(true)
	back := panesOf(again.sessionByName("0"))
	var runs [][]string
	for _, b := range back {
		runs = append(runs, launched(t, ff.byID(b.id)))
	}
	if want := [][]string{{"claude", "--resume", "abc-1"}, {"codex", "resume", "def-2"}, nil, nil}; !reflect.DeepEqual(runs, want) {
		t.Fatalf("started %q, want %q", runs, want)
	}
	a := back[0].agent
	if a == nil || a.name != "api" || !a.named || a.role != "backend" || !a.accepts || a.dir != dir || a.state != agentUnknown {
		t.Errorf("the agent came back as %+v", a)
	}
	if back[1].agent.accepts || back[2].agent != nil || back[3].agent != nil {
		t.Error("an agent has what it had not")
	}
	// It is the same one when its hooks speak again.
	if err := again.agentReport([]string{"--pane", itoa(back[0].uid), "--kind", "claude", "--session", "abc-1", "--pid", "1", "--state", "idle"}); err != nil {
		t.Fatal(err)
	}
	if a := back[0].agent; a.name != "api" || a.state != agentIdle || !a.accepts {
		t.Errorf("after its first report: %+v", a)
	}

	// Without the program there is a shell, and the pane says why.
	gone, ff, _ := savingServer(t)
	gone.findAgent = func(string) (string, error) { return "", os.ErrNotExist }
	gone.restore(true)
	b := panesOf(gone.sessionByName("0"))[0]
	if b.agent != nil || !reflect.DeepEqual(ff.byID(b.id).argv, []string{"/bin/fakesh"}) || !strings.Contains(shown(b), "claude could not be started again") {
		t.Errorf("%q, %q", ff.byID(b.id).argv, shown(b))
	}
}

func TestClosedOnPurposeStaysClosed(t *testing.T) {
	stateHome(t)
	srv, ff, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("keep")
	_, _ = srv.getOrCreateSession("drop")
	exec(t, srv, "split-window -t keep")
	keep := newSaver(srv, true)
	keep.save(true, false)
	count := func() (sessions, panes int) {
		t.Helper()
		st, err := srv.store.Load()
		if err != nil || st == nil {
			t.Fatalf("%v, %v", st, err)
		}
		for _, s := range st.Sessions {
			for _, w := range s.Windows {
				panes += len(w.Panes)
			}
		}
		return len(st.Sessions), panes
	}
	if s, p := count(); s != 2 || p != 3 {
		t.Fatalf("saved %d sessions, %d panes", s, p)
	}
	srv.killSession("drop")
	_ = ff.byID(2).pt.Close()
	waitFor(t, func() bool { return len(panesOf(srv.sessionByName("keep"))) == 1 }, time.Second)

	// It may be the machine going down, so the first look changes nothing.
	keep.save(false, false)
	if s, p := count(); s != 2 || p != 3 {
		t.Errorf("a loss was saved at once: %d sessions, %d panes", s, p)
	}
	keep.save(false, false)
	if s, p := count(); s != 1 || p != 1 {
		t.Errorf("what was closed is still saved: %d sessions, %d panes", s, p)
	}
}

func TestLastSessionClosed(t *testing.T) {
	for _, c := range []struct {
		name           string
		signal, during bool
	}{{"by the user", false, false}, {"by a shutdown", true, false}, {"by a shutdown while it saves", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			stateHome(t)
			srv, _, _ := savingServer(t)
			srv.saveTimes.closing = 20 * time.Millisecond
			_, _ = srv.getOrCreateSession("0")
			keep := newSaver(srv, true)
			keep.save(true, false)
			_ = panesOf(srv.sessionByName("0"))[0].pt.Close()
			if <-srv.done; !srv.emptied {
				t.Fatal("the server does not know why it ends")
			}
			sigs := make(chan os.Signal, 1)
			signalled := false
			for c.during && !signalled { // either of the two can come first
				select {
				case sigs <- syscall.SIGTERM:
				default:
				}
				signalled = keep.loop(sigs)
			}
			keep.close()
			if srv.store.Exists() {
				t.Error("a server started now would bring it back")
			}
			if c.signal && !c.during {
				srv.saveTimes.closing = time.Minute
				sigs <- syscall.SIGTERM
			}
			keep.forget(signalled, sigs)
			if srv.store.Exists() != c.signal {
				t.Errorf("saved: %v", srv.store.Exists())
			}
		})
	}
}

func TestRestoreDamaged(t *testing.T) {
	good := saved.Window{Name: "w", Layout: &saved.Node{}, Panes: []saved.Pane{{}}}
	for name, st := range map[string]saved.State{
		"no windows": {Sessions: []saved.Session{{Name: "a"}}},
		"tree":       {Sessions: []saved.Session{{Name: "a", Windows: []saved.Window{{Layout: &saved.Node{Split: "stacked"}, Panes: []saved.Pane{{}}}}}}},
		"count":      {Sessions: []saved.Session{{Name: "a", Windows: []saved.Window{{Layout: &saved.Node{}}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			stateHome(t)
			srv, _, logs := savingServer(t)
			if err := srv.store.Save(st); err != nil {
				t.Fatal(err)
			}
			srv.restore(true)
			if len(srv.listSessions()) != 0 || srv.store.Exists() || !strings.Contains(logs.String(), "set aside") {
				t.Errorf("log: %s", logs)
			}
			if _, err := srv.getOrCreateSession("0"); err != nil {
				t.Errorf("ngmux cannot be used: %v", err)
			}
		})
	}
	t.Run("only a part", func(t *testing.T) {
		stateHome(t)
		srv, _, _ := savingServer(t)
		sessions := []saved.Session{{Name: "bad"}, {Name: "ok", Current: 9, Windows: []saved.Window{{}, good,
			{Name: "odd", Active: 7, Layout: &saved.Node{Split: saved.Stacked, Ratio: -3, A: &saved.Node{}, B: &saved.Node{}},
				Panes: []saved.Pane{{Dir: "/no/such/folder", Text: "missing.txt"}, {}}}}}}
		_ = srv.store.Save(saved.State{Sessions: sessions})
		srv.restore(true)
		if got := srv.listSessions(); len(got) != 1 || got[0].Name != "ok" || got[0].Windows != 2 || got[0].Panes != 3 {
			t.Errorf("came back: %+v", got)
		}
		srv.sessionByName("ok").frame()
	})
}

func TestRestoreWithoutThePaneThatFails(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	exec(t, srv, "split-window")
	newSaver(srv, false).save(true, true)

	again, _, _ := savingServer(t)
	make := again.opts.newPane
	again.opts.newPane = func(id layout.PaneID, cols, rows int, shell []string, dir string, hist int) (*pane, error) {
		if id == 1 {
			return nil, os.ErrPermission
		}
		return make(id, cols, rows, shell, dir, hist)
	}
	again.restore(true)
	if got := again.listSessions(); len(got) != 1 || got[0].Panes != 1 {
		t.Fatalf("came back: %+v", got)
	}
	again.sessionByName("0").frame()
}

func TestTextIsNotSavedWhenOff(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	panesOf(srv.sessionByName("0"))[0].feed([]byte("s3cret"))
	files := func() (names, all string) {
		base := os.Getenv("XDG_STATE_HOME")
		_ = filepath.Walk(base, func(path string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				b, _ := os.ReadFile(path)
				names += fi.Name() + " "
				all += string(b)
			}
			return nil
		})
		return names, all
	}
	newSaver(srv, true).save(true, true)
	if _, all := files(); !strings.Contains(all, "s3cret") {
		t.Fatal("the text is not saved")
	}
	newSaver(srv, false).save(true, true)
	if names, all := files(); strings.Contains(all, "s3cret") || names != "sessions.json " {
		t.Errorf("left on the disk: %s", names)
	}
	if store := openStore("test", false, srv.log); store != nil {
		t.Error("it saves with restoring off")
	}
	if names, _ := files(); names != "" {
		t.Errorf("left on the disk with restoring off: %s", names)
	}
}

func TestPromptDir(t *testing.T) {
	for out, want := range map[string]string{
		"PS C:\\> cd src\r\nPS C:\\src x> dir\r\nfile":     `C:\src x`,
		"PS C:\\a> ssh linux\r\nu@h:~$ ":                   `C:\a`,
		"PS \\\\host\\share> ":                             "",
		"PS HKLM:\\> ":                                     "",
		"PSReadLine 2.0\r\nPS 1 2 3":                       "",
		"PS C:\\a-folder-with-a-name-longer-than-that> ls": `C:\a-folder-with-a-name-longer-than-that`,
		"PS C:\\a-folder-with-a-nam\r\ne-longer> ":         "", // the row was not full
		"PS C:\\a-folder-with-a-name-lon\r\nger\\ñ> ":      `C:\a-folder-with-a-name-longer\ñ`,
		"PS C:\\a-folder-with-a-name-is\r\nin two> ":       `C:\a-folder-with-a-name-is in two`,
	} {
		term := vterm.New(30, 5, nil)
		term.Write([]byte(out))
		if got := promptDir(term.Freeze()); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

func TestPaneDirFromTheShell(t *testing.T) {
	scr := newFakeScreen(80, 24)
	p := &pane{pt: newFakePty(80, 24), vt: scr, promptDir: `C:\prompt`}
	if got := p.dir(); got != `C:\prompt` {
		t.Errorf("from the prompt: %q", got)
	}
	scr.workDir = "/said"
	if got := p.dir(); got != "/said" {
		t.Errorf("from the shell: %q", got)
	}
	if runtime.GOOS != "windows" {
		p.pt = pidPty{newFakePty(80, 24)}
		if wd, _ := os.Getwd(); p.dir() != wd {
			t.Errorf("the system knows better: %q", p.dir())
		}
	}
}

// launched is the agent's command that a pane was started with, nil for a shell.
func launched(t *testing.T, fp *fakePane) []string {
	t.Helper()
	if len(fp.argv) != 4 {
		return nil
	}
	return specOf(t, fp).Argv
}

func itoa(uid uint64) string { return strconv.FormatUint(uid, 10) }

// pidPty is a pty whose child is this very process.
type pidPty struct{ *fakePty }

func (pidPty) Pid() int { return os.Getpid() }

// onDisk counts the windows and panes that a new daemon would bring back.
func onDisk(t *testing.T, srv *Server) (windows, panes int) {
	t.Helper()
	st, err := srv.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st == nil {
		return 0, 0
	}
	for _, s := range st.Sessions {
		windows += len(s.Windows)
		for _, w := range s.Windows {
			panes += len(w.Panes)
		}
	}
	return windows, panes
}

func TestShellsThatEndAfterRestoreLoseNothing(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	exec(t, srv, "split-window")
	newSaver(srv, true).save(true, true)

	for _, all := range []bool{true, false} {
		again, _, _ := savingServer(t)
		again.saveTimes.closing = time.Millisecond
		again.restore(true)
		keep := newSaver(again, true)
		sess := again.sessionByName("0")
		for i, p := range panesOf(sess) {
			if all || i == 0 {
				_ = p.pt.Close()
			}
		}
		if all {
			<-again.done
			keep.close()
			keep.forget(false, nil)
		} else {
			waitFor(t, func() bool { return len(panesOf(sess)) == 1 }, time.Second)
			for range 3 {
				keep.save(true, false)
			}
			keep.save(true, true)
		}
		if _, panes := onDisk(t, again); all && panes != 2 {
			t.Errorf("%d panes are left", panes)
		}
		if !all { // what ended is set aside, and nobody has to come for the rest to be saved
			exec(t, again, "new-window")
			exec(t, again, "new-window")
			keep.save(true, false)
			if windows, panes := onDisk(t, again); windows != 3 || panes != 3 {
				t.Errorf("%d windows and %d panes are saved", windows, panes)
			}
			files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ngmux", "*.bad", "sessions.json"))
			if len(files) != 1 {
				t.Fatalf("set aside: %v", files)
			}
			var st saved.State
			b, _ := os.ReadFile(files[0])
			if err := json.Unmarshal(b, &st); err != nil || len(st.Sessions[0].Windows[0].Panes) != 2 {
				t.Errorf("set aside: %v %s", err, b)
			}
		}
	}
}

func TestFailedTextKeepsTheOldOne(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	panesOf(srv.sessionByName("0"))[0].feed([]byte("PRECIOUS"))
	newSaver(srv, true).save(true, true)

	again, _, logs := savingServer(t)
	again.restore(true)
	keep := newSaver(again, true)
	// A folder in the place of the new text makes writing it fail.
	p := panesOf(again.sessionByName("0"))[0]
	files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ngmux", "*", "sessions.json"))
	block := filepath.Join(filepath.Dir(files[0]), keep.key(p.uid)+".txt")
	if err := os.MkdirAll(filepath.Join(block, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	p.unsaved.Store(true)
	exec(t, again, "rename-window other")
	keep.save(true, true)
	if !strings.Contains(logs.String(), "could not be saved") {
		t.Fatalf("log: %s", logs)
	}
	last, _, _ := savingServer(t)
	last.restore(true)
	sess := last.sessionByName("0")
	if got := shown(panesOf(sess)[0]); !strings.Contains(got, "PRECIOUS") || sess.windows[0].name != "other" {
		t.Errorf("window %q shows %q", sess.windows[0].name, got)
	}
	_ = os.RemoveAll(block)
	keep.save(true, true)
	if keep.names[p.uid] != filepath.Base(block) {
		t.Error("it is not saved once there is room again")
	}
}

func TestPartialRestoreIsSetAsideToo(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	exec(t, srv, "new-window")
	panesOf(srv.sessionByName("0"))[1].feed([]byte("PRECIOUS"))
	newSaver(srv, true).save(true, true)

	again, _, logs := savingServer(t)
	start := again.opts.newPane
	again.opts.newPane = func(id layout.PaneID, cols, rows int, shell []string, dir string, hist int) (*pane, error) {
		if id == 2 {
			return nil, syscall.EAGAIN
		}
		return start(id, cols, rows, shell, dir, hist)
	}
	again.restore(true)
	newSaver(again, true).save(true, true)
	if windows, _ := onDisk(t, again); windows != 1 {
		t.Fatalf("%d windows", windows)
	}
	found := false
	texts, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ngmux", "*.bad", "*.txt"))
	for _, f := range texts {
		b, _ := os.ReadFile(f)
		found = found || strings.Contains(string(b), "PRECIOUS")
	}
	if !found || !strings.Contains(logs.String(), "set aside") {
		t.Errorf("what failed is lost; log: %s", logs)
	}
}

func TestEachLossIsConfirmed(t *testing.T) {
	stateHome(t)
	srv, ff, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	for range 3 {
		exec(t, srv, "new-window")
	}
	keep := newSaver(srv, true)
	keep.save(true, false)
	end := func(left int, ids ...layout.PaneID) {
		for _, id := range ids {
			_ = ff.byID(id).pt.Close()
		}
		waitFor(t, func() bool { return len(panesOf(srv.sessionByName("0"))) == left }, time.Second)
		keep.save(false, false)
	}
	end(3, 1)
	end(1, 2, 3) // the machine goes down now
	if windows, _ := onDisk(t, srv); windows != 4 {
		t.Errorf("%d windows are saved", windows)
	}
	keep.save(false, false)
	if windows, _ := onDisk(t, srv); windows != 1 {
		t.Errorf("%d windows are saved in the end", windows)
	}
}

func TestCommandsCloseForGood(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	srv.saveTimes.closing = time.Minute
	for _, name := range []string{"a", "b"} {
		_, _ = srv.getOrCreateSession(name)
	}
	exec(t, srv, "split-window -t a")
	exec(t, srv, "new-window -t a")
	keep := newSaver(srv, true)
	keep.save(true, false)
	for _, c := range []struct {
		line           string
		windows, panes int
	}{{"kill-window -t a", 2, 3}, {"kill-pane -t a", 2, 2}, {"kill-session -t b", 1, 1}} {
		exec(t, srv, c.line)
		select {
		case <-srv.saveSoon:
		case <-time.After(time.Second):
			t.Fatalf("%s: the saver is not told", c.line)
		}
		waitFor(t, func() bool {
			keep.missing = nil // only the first look counts
			keep.save(false, false)
			w, p := onDisk(t, srv)
			return w == c.windows && p == c.panes
		}, time.Second)
	}
	exec(t, srv, "kill-session -t a")
	<-srv.done
	sigs := make(chan os.Signal, 1)
	sigs <- syscall.SIGTERM
	keep.close()
	keep.forget(true, sigs)
	if srv.store.Exists() {
		t.Error("a session that was killed comes back")
	}
}

func TestAgentLossIsConfirmed(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	uid := itoa(panesOf(srv.sessionByName("0"))[0].uid)
	args := []string{"--pane", uid, "--kind", "claude", "--session", "abc", "--state"}
	_ = srv.agentReport(append(args, "idle"))
	keep := newSaver(srv, true)
	keep.save(true, false)
	_ = srv.agentReport(append(args, "exited")) // Claude Code says so in a shutdown too
	saved := func() bool {
		st, _ := srv.store.Load()
		return st.Sessions[0].Windows[0].Panes[0].Agent != nil
	}
	if keep.save(false, false); !saved() {
		t.Error("the conversation is dropped at once")
	}
	if keep.save(false, false); saved() {
		t.Error("the conversation that ended is still saved")
	}
}

func TestWhatIsNotThereYetStaysSaved(t *testing.T) {
	stateHome(t)
	dir := filepath.Join(t.TempDir(), "mount")
	_ = os.Mkdir(dir, 0o700)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	exec(t, srv, "split-window")
	p := panesOf(srv.sessionByName("0"))
	_ = srv.agentReport([]string{"--pane", itoa(p[0].uid), "--kind", "claude", "--session", "abc", "--state", "idle", "--dir", dir})
	p[1].feed([]byte("\x1b]9;9;" + dir + "\x07"))
	newSaver(srv, true).save(true, true)

	_ = os.Remove(dir)
	without, _, _ := savingServer(t)
	without.restore(true)
	exec(t, without, "send-keys -t 0:0.0 ls")
	newSaver(without, true).save(true, true)

	_ = os.Mkdir(dir, 0o700)
	again, ff, _ := savingServer(t)
	again.restore(true)
	if got := launched(t, ff.byID(1)); !reflect.DeepEqual(got, []string{"claude", "--resume", "abc"}) {
		t.Errorf("started %q", got)
	}
	if got := ff.byID(2).dir; got != dir {
		t.Errorf("started in %q", got)
	}
}

func TestTextOffAlsoCleansWhatWasSetAside(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	panesOf(srv.sessionByName("0"))[0].feed([]byte("s3cret"))
	newSaver(srv, true).save(true, true)
	files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ngmux", "*", "sessions.json"))
	_ = os.WriteFile(files[0], []byte("{"), 0o600)
	again, _, _ := savingServer(t)
	again.restore(false)
	texts, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ngmux", "*", "*.txt"))
	if len(texts) != 0 {
		t.Errorf("left: %v", texts)
	}
}

func TestZoomedTextKeepsItsLines(t *testing.T) {
	stateHome(t)
	srv, _, _ := savingServer(t)
	_, _ = srv.getOrCreateSession("0")
	srv.sessionByName("0").resize(120, 40, 0, 0)
	exec(t, srv, "split-window -h")
	exec(t, srv, "resize-pane -Z")
	line := strings.Repeat("x", 100)
	panesOf(srv.sessionByName("0"))[1].feed([]byte(line + "\r\n"))
	newSaver(srv, true).save(true, true)
	again, _, _ := savingServer(t)
	again.restore(true)
	view := panesOf(again.sessionByName("0"))[1].vt.Freeze()
	for i := range view.Lines() {
		if rowText(view.Line(i)) == line {
			return
		}
	}
	t.Errorf("the line is broken: %q", paneText(view, 0))
}

func TestFoldersThatDoNotAnswer(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	dir := t.TempDir()
	f := folders{left: 20 * time.Millisecond, stat: func(p string) (os.FileInfo, error) {
		if p != dir {
			<-release
		}
		return os.Stat(p)
	}}
	for range 3 {
		if f.has("down") {
			t.Error("a folder that does not answer counts as there")
		}
	}
	if !f.has(dir) {
		t.Error("a good folder does not count after the bad ones")
	}
}

func TestKilledRestoredSessionStaysClosed(t *testing.T) {
	for _, line := range []string{"", "kill-window -t 0", "kill-pane -t 0"} {
		stateHome(t)
		srv, _, _ := savingServer(t)
		_, _ = srv.getOrCreateSession("0")
		newSaver(srv, true).save(true, true)
		again, _, _ := savingServer(t)
		again.restore(true)
		keep := newSaver(again, true)
		seen := make(chan bool)
		go func() {
			<-again.done
			seen <- keep.brokenRestore()
		}()
		if line == "" {
			again.killSession("0")
		} else {
			exec(t, again, line)
		}
		if <-seen {
			t.Errorf("%q: closing it does not count as using it", line)
		}
		keep.close()
		keep.forget(false, nil)
		if again.store.Exists() {
			t.Errorf("%q: it comes back", line)
		}
	}
}
