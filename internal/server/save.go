package server

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/render"
	"github.com/MauricioJC3/ng_mux/internal/saved"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// saveTimes is how often the sessions are saved, if they changed: at most this
// much is lost with the power.
type saveTimes struct {
	layout time.Duration // windows, panes, folders and agents
	text   time.Duration // what the panes show
	// closing is how long the end of the last session can still turn out to be
	// the machine going down.
	closing time.Duration
}

var defaultSaveTimes = saveTimes{layout: 2 * time.Second, text: 10 * time.Second, closing: time.Second}

// savedLines bounds how much of a pane's text is saved.
const savedLines = 2000

// openStore returns where the sessions of a server are saved, nil for nowhere.
// With restoring turned off nothing that was saved stays on the disk.
func openStore(server string, on bool, logger *log.Logger) *saved.Store {
	store, err := saved.Open(server)
	if err == nil && !on {
		store, err = nil, store.Delete()
	}
	if err != nil {
		logger.Printf("sessions are not saved: %v", err)
		return nil
	}
	return store
}

// notifyStop sends the signals that end the daemon to sigs.
func notifyStop(sigs chan<- os.Signal) {
	signal.Notify(sigs, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGHUP) { // as under nohup
		signal.Notify(sigs, syscall.SIGHUP)
	}
}

// saver saves the sessions of a server. One goroutine uses it.
type saver struct {
	srv  *Server
	text bool   // save what the panes show
	run  string // tells the texts of this daemon from those it restored

	last     saved.State
	panes    map[uint64]bool // those in last
	written  map[uint64]bool // those with a text on the disk
	lastText time.Time
	lossSeen bool
	lastErr  string
}

func newSaver(srv *Server, text bool) *saver {
	return &saver{srv: srv, text: text, run: strconv.FormatInt(time.Now().UnixNano(), 36), written: make(map[uint64]bool)}
}

// loop saves until the server ends, and reports whether a signal ended it.
func (k *saver) loop(sigs <-chan os.Signal) (signalled bool) {
	t := time.NewTicker(k.srv.saveTimes.layout)
	defer t.Stop()
	for {
		select {
		case <-k.srv.done:
			return false
		case <-sigs:
			k.srv.quit()
			<-k.srv.done
			return true
		case <-t.C:
			k.save(time.Since(k.lastText) >= k.srv.saveTimes.text, false)
		}
	}
}

// save writes what changed since the last time, the text of the panes only if
// texts is set.
//
// When a machine goes down its shells end too, some before this daemon. That is
// not the user closing panes, so a pane that is gone counts only when it still is
// the next time, unless sure is set.
func (k *saver) save(texts, sure bool) {
	defer recoverAndLog(k.srv.log.Printf, "save sessions")
	if k.srv.store == nil || !sure && machineStopping() {
		return
	}
	now := k.capture(texts)
	if len(now.state.Sessions) == 0 {
		return
	}
	lost := false
	for uid := range k.panes {
		lost = lost || !now.panes[uid]
	}
	if lost && !sure && !k.lossSeen {
		k.lossSeen = true
		for _, t := range now.texts {
			t.pane.unsaved.Store(true)
		}
		return
	}
	k.lossSeen = false

	var failed error
	for _, t := range now.texts {
		if _, err := k.srv.store.SaveText(k.key(t.pane.uid), render.Text(t.view, savedLines)); err != nil {
			t.pane.unsaved.Store(true)
			failed = err
			continue
		}
		k.written[t.pane.uid] = true
	}
	if !reflect.DeepEqual(now.state, k.last) {
		if err := k.srv.store.Save(now.state); err != nil {
			failed = err
		} else {
			k.last, k.panes = now.state, now.panes
		}
	}
	if texts {
		k.lastText = time.Now()
	}
	for uid := range k.written {
		if !now.panes[uid] {
			delete(k.written, uid)
		}
	}
	k.report(failed)
}

// report logs an error once, not every time it happens again.
func (k *saver) report(err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	if text != "" && k.lastErr == "" {
		k.srv.log.Printf("the sessions could not be saved: %s", text)
	}
	k.lastErr = text
}

// close notes that the last session ended.
func (k *saver) close() {
	if k.srv.store == nil {
		return
	}
	k.report(k.srv.store.Close())
}

// forget deletes what was saved, once it is clear that the last session did not
// end because the machine is going down.
func (k *saver) forget(sigs <-chan os.Signal) {
	if k.srv.store == nil {
		return
	}
	stopping := false
	select {
	case <-sigs:
		stopping = true
	case <-time.After(k.srv.saveTimes.closing):
		stopping = machineStopping()
	}
	if stopping {
		k.report(k.srv.store.Reopen())
		return
	}
	k.report(k.srv.store.Forget())
}

func (k *saver) key(uid uint64) string { return fmt.Sprintf("%s-%d", k.run, uid) }

// captured is the sessions at one instant.
type captured struct {
	state saved.State
	panes map[uint64]bool
	texts []paneView
}

// paneView is a pane whose text has to be saved.
type paneView struct {
	pane *pane
	view *vterm.Frozen
}

func (k *saver) capture(texts bool) captured {
	s := k.srv
	s.mu.Lock()
	sessions := make([]*session, 0, len(s.order))
	for _, name := range s.order {
		sessions = append(sessions, s.sessions[name])
	}
	s.mu.Unlock()

	c := captured{state: saved.State{Version: saved.Version}, panes: make(map[uint64]bool)}
	var typed int64 = -1
	for _, sess := range sessions {
		one := k.captureSession(sess, texts, &c)
		if len(one.Windows) == 0 {
			continue
		}
		c.state.Sessions = append(c.state.Sessions, one)
		if at := sess.lastInput.Load(); at > typed {
			c.state.Front, typed = one.Name, at
		}
	}
	return c
}

func (k *saver) captureSession(sess *session, texts bool, c *captured) saved.Session {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	out := saved.Session{Name: sess.name, Cols: sess.cols, Rows: sess.rows, Current: sess.cur}
	for _, w := range sess.windows {
		sw := saved.Window{Name: w.name, Zoomed: w.zoom != 0, Layout: savedTree(w.tree)}
		for i, id := range layout.Panes(w.tree) {
			p := w.panes[id]
			if p == nil {
				continue
			}
			if id == w.active {
				sw.Active = i
			}
			c.panes[p.uid] = true
			if texts && (!k.written[p.uid] || p.unsaved.Load()) {
				p.unsaved.Store(false) // before Freeze: what comes later is for the next time
				view := p.vt.Freeze()
				if runtime.GOOS == "windows" {
					p.promptDir = promptDir(view)
				}
				if k.text {
					c.texts = append(c.texts, paneView{p, view})
				}
			}
			sw.Panes = append(sw.Panes, k.capturePane(p, texts))
		}
		if len(sw.Panes) > 0 {
			out.Windows = append(out.Windows, sw)
		}
	}
	return out
}

func (k *saver) capturePane(p *pane, texts bool) saved.Pane {
	sp := saved.Pane{Dir: p.dir()}
	if k.text && (texts || k.written[p.uid]) {
		sp.Text = saved.TextName(k.key(p.uid))
	}
	if a := p.agent; a != nil && a.state != agentExited && resumeArgv(a.kind, a.session) != nil {
		sp.Agent = &saved.Agent{Name: a.name, Named: a.named, Kind: a.kind, Session: a.session,
			Account: a.account, Role: a.role, TakesTasks: a.accepts}
	}
	return sp
}

func savedTree(n *layout.Node) *saved.Node {
	switch {
	case n == nil:
		return nil
	case n.Orientation == layout.Leaf:
		return &saved.Node{}
	}
	split := saved.Stacked
	if n.Orientation == layout.Horizontal {
		split = saved.SideBySide
	}
	return &saved.Node{Split: split, Ratio: n.Ratio, A: savedTree(n.A), B: savedTree(n.B)}
}

// psPrompt is the prompt that PowerShell has unless the user changes it.
var psPrompt = regexp.MustCompile(`^PS ([A-Za-z]:\\[^>]*|\\\\[^>]+)> ?`)

// maxPromptRows is how many rows of a narrow pane a prompt is looked for in.
const maxPromptRows = 8

// promptDir is the folder in the last PowerShell prompt of view, "" for none.
// PowerShell tells neither Windows nor the terminal which folder it is in.
func promptDir(view *vterm.Frozen) string {
	cols := len(view.Line(view.Lines() - 1))
	for i := view.Lines() - 1; i >= 0; i-- {
		if line := view.Line(i); len(line) < 3 || line[0].Ch != 'P' || line[1].Ch != 'S' || line[2].Ch != ' ' {
			continue
		}
		// A long one goes on in the next rows. The Windows console does not say
		// that a row does, only that it is full, maybe but for a space.
		prompt := ""
		for j := i; j < i+maxPromptRows; j++ {
			row := rowText(view.Line(j))
			prompt += row
			if strings.Contains(row, ">") {
				break
			}
			switch cols - utf8.RuneCountInString(row) {
			case 0:
			case 1:
				prompt += " "
			default:
				j = i + maxPromptRows
			}
		}
		if m := psPrompt.FindStringSubmatch(prompt); m != nil {
			return m[1]
		}
	}
	return ""
}

func rowText(line []vterm.Cell) string {
	text := make([]rune, 0, len(line))
	for _, c := range line {
		if c.Width != 0 {
			text = append(text, max(c.Ch, ' '))
		}
	}
	return strings.TrimRight(string(text), " ")
}
