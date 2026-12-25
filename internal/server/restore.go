package server

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/launch"
	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/ptyx"
	"github.com/MauricioJC3/ng_mux/internal/saved"
)

// restore builds the saved sessions again. What cannot be read is set aside, so
// that it neither stops ngmux nor is written over.
func (s *Server) restore(text bool) {
	if s.store == nil {
		return
	}
	s.store.DropClosed()
	s.folders = folders{stat: os.Stat, left: folderWait}
	if !text {
		defer s.store.DropTexts() // last, also from what is set aside here
	}
	err := errors.New("it made ngmux fail")
	aside := s.store.SetAside
	defer func() {
		if err == nil {
			return
		}
		dir, aerr := aside()
		s.asideKept = aerr == nil
		if aerr != nil {
			dir = aerr.Error()
		}
		s.log.Printf("not all saved sessions could be restored: %v (set aside: %s)", err, dir)
	}()
	defer recoverAndLog(s.log.Printf, "restore sessions")

	st, lerr := s.store.Load()
	if lerr != nil || st == nil {
		err = lerr
		return
	}
	var failed error
	for _, ss := range st.Sessions {
		if ferr := s.restoreSession(ss, text); ferr != nil {
			failed = fmt.Errorf("session %q: %w", ss.Name, ferr)
			s.log.Printf("restore: %v", failed)
		}
	}
	if err = failed; len(s.restoredPanes) > 0 {
		aside = s.store.CopyAside // the next save is without what failed
	}
	s.restoredFront = st.Front
	if front := s.sessionByName(st.Front); front != nil {
		front.lastInput.Store(1) // still the last one used
	}
}

func (s *Server) restoreSession(ss saved.Session, text bool) error {
	if ss.Name == "" || s.hasSession(ss.Name) {
		return errors.New("bad or repeated name")
	}
	sess := makeSession(ss.Name, ss.Cols, ss.Rows, s.opts, s.sessionEmptied)
	sess.restored = true
	var failed error
	for i, sw := range ss.Windows {
		if err := s.restoreWindow(sess, sw, text); err != nil {
			failed = fmt.Errorf("window %d: %w", i, err)
		}
		if i == ss.Current && len(sess.windows) > 0 {
			sess.cur = len(sess.windows) - 1
		}
	}
	if len(sess.windows) == 0 {
		if failed == nil {
			failed = errors.New("it has no windows")
		}
		return failed
	}
	for _, w := range sess.windows {
		for _, p := range w.panes {
			s.restoredPanes = append(s.restoredPanes, p)
		}
	}
	s.mu.Lock()
	s.sessions[ss.Name] = sess
	s.order = append(s.order, ss.Name)
	s.mu.Unlock()
	go sess.reap()
	return failed
}

// restoreWindow adds a window like sw to sess, which nobody else uses yet. It
// does without the panes that do not start, and returns an error for them.
func (s *Server) restoreWindow(sess *session, sw saved.Window, text bool) error {
	var ids []layout.PaneID
	tree, err := restoredTree(sw.Layout, 0, func() layout.PaneID {
		ids = append(ids, sess.nextPane())
		return ids[len(ids)-1]
	})
	if err != nil {
		return err
	}
	if len(ids) != len(sw.Panes) {
		return fmt.Errorf("the layout has %d panes, not %d", len(ids), len(sw.Panes))
	}
	w := &window{name: sw.Name, tree: tree, panes: make(map[layout.PaneID]*pane), shell: sess.shellArgv(),
		histLimit: sess.opts.historyLimit, newPane: sess.opts.newPane, logf: sess.opts.logf, titles: sess.opts.paneTitles}
	cols, rows := sess.cols, sess.contentRows()
	rects := layout.Compute(tree, w.outerFor(cols, rows, len(ids)))
	for i, id := range ids {
		r := rects[id]
		if sw.Zoomed && i == sw.Active && len(ids) > 1 {
			r = w.full(cols, rows) // the width its lines were broken at
		}
		p, perr := s.restorePane(sess, id, r, sw.Panes[i], text)
		if perr != nil {
			err = fmt.Errorf("pane %d: %w", i, perr)
			if left, _, rerr := layout.Remove(w.tree, id); rerr == nil {
				w.tree = left
			}
			continue
		}
		p.win = w
		w.panes[id] = p
	}
	if len(w.panes) == 0 {
		return err
	}
	w.id = sess.nextWin()
	w.active = layout.Panes(w.tree)[0]
	if a := sw.Active; a >= 0 && a < len(ids) && w.panes[ids[a]] != nil {
		w.active = ids[a]
	}
	if sw.Zoomed && len(w.panes) > 1 {
		w.zoom = w.active
	}
	w.applyLayout(cols, rows)
	sess.windows = append(sess.windows, w)
	for _, p := range w.panes {
		go p.pump(sess.reportExit)
	}
	return err
}

// maxLayoutDepth is far more than any screen has room for.
const maxLayoutDepth = 64

func restoredTree(n *saved.Node, depth int, next func() layout.PaneID) (*layout.Node, error) {
	if n == nil || depth > maxLayoutDepth {
		return nil, errors.New("the layout is damaged")
	}
	out := &layout.Node{Ratio: n.Ratio}
	switch n.Split {
	case "":
		return layout.NewLeaf(next()), nil
	case saved.SideBySide:
		out.Orientation = layout.Horizontal
	case saved.Stacked:
		out.Orientation = layout.Vertical
	default:
		return nil, fmt.Errorf("the layout has an unknown split %q", n.Split)
	}
	if !(n.Ratio > 0 && n.Ratio < 1) {
		out.Ratio = 0.5
	}
	var err error
	if out.A, err = restoredTree(n.A, depth+1, next); err != nil {
		return nil, err
	}
	out.B, err = restoredTree(n.B, depth+1, next)
	return out, err
}

// restorePane starts a pane where sp was, showing what it showed: a shell, or
// the conversation with its agent.
func (s *Server) restorePane(sess *session, id layout.PaneID, r layout.Rect, sp saved.Pane, text bool) (*pane, error) {
	home, _ := os.UserHomeDir()
	dir, note := sp.Dir, ""
	if dir != "" && !s.folders.has(dir) {
		note = fmt.Sprintf("the folder %s is gone", printable(dir))
		dir = ""
	}
	argv := sess.shellArgv()
	resumed, gone := false, dir == "" && sp.Dir != ""
	if a := sp.Agent; a != nil && dir != "" {
		run := resumeArgv(a.Kind, a.Session)
		self, err := os.Executable()
		if _, ferr := s.findAgent(a.Kind); run != nil && err == nil && ferr == nil {
			spec := launch.Spec{Dir: dir, Argv: run, Shell: argv}
			if len(spec.Shell) == 0 {
				spec.Shell = ptyx.Shell()
			}
			argv, resumed = append([]string{self}, spec.Args()...), true
		} else {
			note = fmt.Sprintf("%s could not be started again", printable(a.Kind))
		}
	}
	if dir == "" {
		dir = home
	}
	start := func(dir string) (*pane, error) {
		return sess.opts.newPane(id, max1(r.W), max1(r.H), argv, dir, sess.opts.historyLimit)
	}
	p, err := start(dir)
	if err != nil && dir != home { // it may not be ours to enter any more
		note = fmt.Sprintf("the folder %s cannot be used", printable(dir))
		gone, resumed = true, false
		argv = sess.shellArgv()
		p, err = start(home)
	}
	if err != nil {
		return nil, err
	}
	p.logf = sess.opts.logf
	p.savedText = sp.Text
	if gone || sp.Agent != nil && !resumed {
		p.pending = &sp
	}
	if text && sp.Text != "" {
		s.showSaved(p, sp.Text, note, max1(r.H))
	}
	if resumed {
		a := sp.Agent
		p.agent = &agent{name: a.Name, named: a.Named, kind: a.Kind, session: a.Session, account: a.Account, role: a.Role,
			dir: printable(dir), repo: repoOf(dir), state: agentUnknown, since: time.Now(), usage: -1,
			mail: mail{accepts: a.TakesTasks}}
	}
	return p, nil
}

// showSaved puts the saved text in a pane whose program has not been read yet,
// and a line below it that says where the old ends.
func (s *Server) showSaved(p *pane, name, note string, rows int) {
	old, at, err := s.store.Text(name)
	if err != nil {
		s.log.Printf("restore: the text of a pane: %v", err)
		return
	}
	mark := "ngmux restored this pane, saved " + at.Format("2006-01-02 15:04")
	if note != "" {
		mark += "; " + note
	}
	p.feed(old)
	p.feed([]byte("\x1b[0;2m--- " + mark + " ---\x1b[0m\r\n"))
	if runtime.GOOS == "windows" {
		// The console starts with a screen of its own, blank, and places what
		// it writes on it: the old text has to be above.
		p.feed([]byte(strings.Repeat("\r\n", rows) + "\x1b[H"))
	}
}

// folderWait is how long a restore waits in all for folders that do not answer,
// on a network drive that is down, and folderWaitMin what each one gets anyway.
const (
	folderWait    = 5 * time.Second
	folderWaitMin = 100 * time.Millisecond
)

// folders finds out which saved folders are there.
type folders struct {
	stat func(string) (os.FileInfo, error)
	left time.Duration
}

func (f *folders) has(path string) bool {
	found := make(chan bool, 1)
	go func() {
		fi, err := f.stat(path)
		found <- err == nil && fi.IsDir()
	}()
	start := time.Now()
	defer func() { f.left -= time.Since(start) }()
	select {
	case ok := <-found:
		return ok
	case <-time.After(max(f.left, folderWaitMin)):
		return false
	}
}

// conversationID is what the ids of agents look like. One goes in a command line.
var conversationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// resumeArgv is the command that opens an agent's conversation again without
// sending anything to it, nil if ngmux knows none.
func resumeArgv(kind, session string) []string {
	if !conversationID.MatchString(session) {
		return nil
	}
	switch kind {
	case "claude":
		return []string{kind, "--resume", session}
	case "codex":
		return []string{kind, "resume", session}
	}
	return nil
}

// greet tells the first user who sees a restored session what it is.
func (s *session) greet() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restored {
		s.restored = false
		s.setMessage("session restored after a restart")
	}
}
