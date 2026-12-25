package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/ptyx"
	"github.com/MauricioJC3/ng_mux/internal/render"
	"github.com/MauricioJC3/ng_mux/internal/theme"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// sessionOpts carries the configuration a session needs at creation time.
type sessionOpts struct {
	historyLimit int
	defaultShell string // empty => platform default
	// defaultShellArgs are the arguments for defaultShell (ignored when it is
	// empty: the platform default brings its own).
	defaultShellArgs []string
	setClipboard     bool // mirror copy-mode yanks to the OS clipboard (OSC 52)

	// palette styles the status bar, borders, pane titles, badges and the
	// copy-mode indicator. The zero value means theme.Dark().
	palette theme.Palette
	// paneTitles draws a title line above each pane of a split window.
	paneTitles bool
	// agentTasks lets new coding agents take work from other agents.
	agentTasks bool

	// newPane builds a pane. Nil means the production factory (startPane);
	// tests inject a fake so session/window logic runs without a real shell.
	newPane paneFactory

	// touched tells the server that the user typed, and saveSoon that panes were
	// closed by a command. Nil-safe, see use and closed.
	touched, saveSoon func()

	// wake asks the server to paint now rather than at its next tick. Nil-safe.
	wake func()

	// logf reports unusual daemon-side conditions (a recovered emulator
	// panic, a goroutine that had to be saved by recoverAndLog) without
	// crashing anything to surface them. Filled in by newServer from
	// Server.log.Printf; nil-safe, so it can be left unset in tests that
	// don't care about this output.
	logf func(format string, args ...any)
}

func (o *sessionOpts) use() {
	if o.touched != nil {
		o.touched()
	}
}

// closed notes that a command closed panes, which are marked as closing.
func (o *sessionOpts) closed() {
	o.use()
	if o.saveSoon != nil {
		o.saveSoon()
	}
}

// session is a named workspace holding an ordered list of windows, one of
// which is current. All state is guarded by mu; window and pane methods are
// only ever called with it held.
type session struct {
	mu sync.Mutex

	name    string
	windows []*window
	cur     int
	created time.Time
	opts    sessionOpts

	nextPaneID   layout.PaneID
	nextWindowID int

	cols, rows   int // viewport: the smallest attached client (see Server.fitSessions); rows includes status
	cellW, cellH int // a cell in pixels on the clients' terminals, 0 if unknown

	pasteBuf   string      // last copy-mode yank; target of the paste command
	statusHits []statusHit // clickable status-bar regions, rebuilt each frame

	// tabScratch / tabWidths are buildStatus's per-frame tab texts and their
	// display widths, kept so a steady repaint does not regrow them.
	tabScratch []string
	tabWidths  []int

	// lastInput is when (Unix nanoseconds) a user last typed here. Output soon
	// after is most likely its echo, and is painted without waiting for the
	// next tick (see paneOutput).
	lastInput atomic.Int64

	// mouseDefault is the pointer state used by mouse(), the client-less
	// entry point. Attached clients keep their own (see mouseState).
	mouseDefault mouseState

	// needsRepaint forces the next frame even if no pane produced output
	// (a command changed focus, layout, a window name, ...). frame() clears it.
	needsRepaint bool

	// displayPanesUntil is the wall-clock instant the per-pane index badges
	// (display-panes) stop showing. panesShown records whether the last frame
	// drew them, so dirty() can ask for exactly one more repaint to clear them.
	displayPanesUntil time.Time
	panesShown        bool

	// message is a short note for the user (text copied, a command that
	// failed), shown on the status bar until messageUntil. frame() clears it
	// once expired, and dirty() asks for the repaint that wipes it.
	message      string
	messageUntil time.Time

	// Render scratch, touched only by frame() on the single broadcast
	// goroutine: two frames ping-ponged so a steady repaint allocates nothing,
	// plus reused pane-view and snapshot buffers.
	frameBuf    [2]*render.Frame
	frameIdx    int
	viewScratch []render.PaneView
	snapScratch []vterm.Snapshot

	// restored is whether the session was brought back and nobody has seen it
	// since.
	restored bool

	onEmpty  func(name string) // called once when the last window is gone
	paneExit chan *pane
	dead     chan struct{}
	deadOnce sync.Once
}

func newSession(name string, cols, rows int, opts sessionOpts, onEmpty func(string)) (*session, error) {
	s := makeSession(name, cols, rows, opts, onEmpty)
	if _, err := s.spawnWindow(s.cols, s.contentRows()); err != nil {
		return nil, err
	}
	go s.reap()
	return s, nil
}

// makeSession is newSession without a window, and with nobody yet to notice the
// end of its panes: that is reap.
func makeSession(name string, cols, rows int, opts sessionOpts, onEmpty func(string)) *session {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	if opts.newPane == nil {
		opts.newPane = startPane
	}
	if opts.palette == (theme.Palette{}) {
		opts.palette = theme.Dark()
	}
	s := &session{
		name:     name,
		created:  time.Now(),
		opts:     opts,
		cols:     cols,
		rows:     rows,
		onEmpty:  onEmpty,
		paneExit: make(chan *pane, 32),
		dead:     make(chan struct{}),
	}
	newPane := s.opts.newPane
	s.opts.newPane = func(id layout.PaneID, cols, rows int, shell []string, dir string, histLimit int) (*pane, error) {
		p, err := newPane(id, cols, rows, shell, dir, histLimit)
		if p != nil {
			p.onOutput = s.paneOutput
			if p.uid == 0 { // a fake: startPane numbers its own
				p.uid = paneUID.Add(1)
			}
			if s.cellW > 0 && s.cellH > 0 {
				p.cellW, p.cellH = s.cellW, s.cellH
				_ = p.pt.Resize(cols, rows, cols*p.cellW, rows*p.cellH)
			}
		}
		return p, err
	}
	return s
}

// echoWindow is how long after a keystroke output still counts as the answer to
// it.
const echoWindow = 150 * time.Millisecond

// paneUID numbers the panes of every session (see pane.uid).
var paneUID atomic.Uint64

// shownPanes returns the panes of the current window.
func (s *session) shownPanes() []*pane {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.current()
	if w == nil {
		return nil
	}
	panes := make([]*pane, 0, len(w.panes))
	for _, p := range w.panes {
		panes = append(panes, p)
	}
	return panes
}

// paneOutput is called by a pane's pump after each piece of output.
func (s *session) paneOutput() {
	if s.opts.wake != nil && time.Now().UnixNano()-s.lastInput.Load() < int64(echoWindow) {
		s.opts.wake()
	}
}

// spawnWindow creates a window, starts its pane's output pump, appends it to
// the session, and makes it current. It is the single path for adding a
// window: session creation, the new-window command, and the status-bar [+]
// button all go through here. Caller holds mu (except during newSession, where
// the session is not yet shared).
func (s *session) spawnWindow(cols, rows int) (*window, error) {
	return s.spawnWindowWith(s.defaultWindowName(), s.shellArgv(), cols, rows)
}

// spawnWindowWith is spawnWindow with a name and the program of its first pane.
// Those split off later run the shell.
func (s *session) spawnWindowWith(name string, argv []string, cols, rows int) (*window, error) {
	w, err := newWindow(s.nextWin(), name, s.nextPane(), cols, rows,
		argv, s.opts.historyLimit, s.opts.newPane, s.opts.logf)
	if err != nil {
		return nil, err
	}
	w.shell = s.shellArgv()
	w.titles = s.opts.paneTitles
	for _, p := range w.panes {
		go p.pump(s.reportExit)
	}
	s.windows = append(s.windows, w)
	s.cur = len(s.windows) - 1
	return w, nil
}

// breakPane moves the current window's active pane into a new window of its
// own, keeping its shell running. It is a no-op error when the window has just
// one pane.
func (s *session) breakPane() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.current()
	if w == nil {
		return nil
	}
	cols, rows := s.cols, s.contentRows()
	p := w.detachPane(w.active, cols, rows)
	if p == nil {
		return fmt.Errorf("break-pane: the window has only one pane")
	}
	nw := wrapWindow(s.nextWin(), s.defaultWindowName(), p, s.shellArgv(),
		s.opts.historyLimit, s.opts.newPane, s.opts.logf)
	nw.titles = s.opts.paneTitles
	s.windows = append(s.windows, nw)
	s.cur = len(s.windows) - 1
	nw.applyLayout(cols, rows)
	return nil
}

// joinPane pulls the active pane of window srcIdx into the current window,
// splitting the current active pane along dir. If the source window is left
// empty it is removed. The room check happens before any pane moves, so a
// join that will not fit changes nothing.
func (s *session) joinPane(srcIdx int, dir layout.Orientation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dst := s.current()
	if dst == nil {
		return nil
	}
	if srcIdx < 0 || srcIdx >= len(s.windows) {
		return fmt.Errorf("join-pane: no window %d", srcIdx)
	}
	src := s.windows[srcIdx]
	if src == dst {
		return fmt.Errorf("join-pane: source and target are the same window")
	}
	p := src.panes[src.active]
	if p == nil {
		return fmt.Errorf("join-pane: source window has no pane")
	}
	cols, rows := s.cols, s.contentRows()
	if !layout.CanSplit(dst.tree, dst.active, dir, dst.outerFor(cols, rows, len(dst.panes)+1)) {
		return fmt.Errorf("join-pane: not enough room to split the target window")
	}

	lastInSrc := len(src.panes) == 1
	if lastInSrc {
		delete(src.panes, p.id)
		src.tree = nil
	} else {
		src.detachPane(p.id, cols, rows)
	}
	if err := dst.adoptPane(p, dir, cols, rows); err != nil {
		return err // unreachable: the room check above already passed
	}
	if lastInSrc {
		s.removeWindow(src)
	}
	for i, w := range s.windows {
		if w == dst {
			s.cur = i
			break
		}
	}
	return nil
}

// shellArgv is the argv new panes run: the configured shell and its arguments,
// or nil for the platform default.
func (s *session) shellArgv() []string {
	if s.opts.defaultShell == "" {
		return nil
	}
	return append([]string{s.opts.defaultShell}, s.opts.defaultShellArgs...)
}

func (s *session) defaultWindowName() string {
	sh := s.opts.defaultShell
	if sh == "" {
		sh = ptyx.DefaultShell()
	}
	return strings.TrimSuffix(filepath.Base(sh), ".exe")
}

func (s *session) nextPane() layout.PaneID {
	s.nextPaneID++
	return s.nextPaneID
}

func (s *session) nextWin() int {
	id := s.nextWindowID
	s.nextWindowID++
	return id
}

func (s *session) contentRows() int {
	if s.rows <= 1 {
		return s.rows
	}
	return s.rows - 1
}

func (s *session) reportExit(p *pane) {
	select {
	case s.paneExit <- p:
	case <-s.dead:
	}
}

// reap folds finished panes out of the layout and, when a window loses its
// last pane, drops the window. When the session loses its last window it
// notifies the server and stops.
func (s *session) reap() {
	for {
		select {
		case <-s.dead:
			return
		case p := <-s.paneExit:
			if s.reapOne(p) {
				if s.onEmpty != nil {
					s.onEmpty(s.name)
				}
				return
			}
		}
	}
}

// reapOne processes one exited pane's cleanup and reports whether the session
// is now empty (reap should stop). It is split out of reap, with its own
// deferred recover, so a panic while folding the pane out of the layout is
// logged and this exit is skipped instead of killing the reap goroutine —
// which would silently stop reaping every future exit in this session,
// leaking every pane that exits afterward. s.mu is released via defer rather
// than an explicit unlock so a recovered panic can never leave it held.
func (s *session) reapOne(p *pane) (empty bool) {
	defer recoverAndLog(s.opts.logf, "session reap")
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := p.win; w != nil {
		w.removePane(p.id, s.cols, s.contentRows())
		if len(w.panes) == 0 {
			s.removeWindow(w)
		}
		// The tree changed off the command path, so nothing else has marked
		// the session dirty: force the next frame so the client drops the
		// closed pane instead of waiting for the survivor to emit output.
		s.needsRepaint = true
	}
	if p.closing.Load() {
		s.opts.closed()
	}
	return len(s.windows) == 0
}

// removeWindow drops w from the list by identity and clamps cur. Caller holds mu.
func (s *session) removeWindow(w *window) {
	for i, x := range s.windows {
		if x == w {
			s.removeWindowAt(i)
			return
		}
	}
}

func (s *session) removeWindowAt(i int) {
	s.windows = append(s.windows[:i:i], s.windows[i+1:]...)
	if s.cur >= len(s.windows) {
		s.cur = len(s.windows) - 1
	}
	if s.cur < 0 {
		s.cur = 0
	}
}

// resize sets the session's viewport, and the size of its cells in pixels (0 if
// unknown), and relays every window out to it. It reports whether the viewport
// changed, which a new cell size alone does not.
func (s *session) resize(cols, rows, cellW, cellH int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols <= 0 || rows <= 0 {
		return false
	}
	resized := cols != s.cols || rows != s.rows
	if !resized && cellW == s.cellW && cellH == s.cellH {
		return false
	}
	s.cols, s.rows = cols, rows
	s.cellW, s.cellH = cellW, cellH
	s.needsRepaint = true
	content := s.contentRows()
	for _, w := range s.windows {
		for _, p := range w.panes {
			p.cellW, p.cellH = cellW, cellH
		}
		w.applyLayout(cols, content)
	}
	return resized
}

// input routes raw bytes to the focused pane: through its copy-mode scroller
// if it is in copy-mode, otherwise straight to its pty. repaint is true when
// the client should be sent a full repaint (copy-mode navigation moves the
// whole view). yanked is the text a copy-mode key just copied, for the caller
// to mirror to the OS clipboard (empty otherwise).
func (s *session) input(data []byte) (repaint bool, yanked string) {
	s.lastInput.Store(time.Now().UnixNano())
	p, inCopy, text, rest := s.routeInput(data)
	if p != nil && len(rest) > 0 {
		p.write(p.filterPaste(rest))
	}
	return inCopy, text
}

// routeInput is input's locked half: it feeds data to copy-mode when the
// focused pane is in it, and returns the pane plus the bytes its pty should
// get. The pty write stays outside the lock. mu is released with defer so a
// recovered panic in copy-mode handling can never leave the session locked.
func (s *session) routeInput(data []byte) (p *pane, inCopy bool, yanked string, rest []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.current(); w != nil {
		p = w.panes[w.active]
	}
	if p != nil && len(data) > 0 && data[0] != 0x1b { // terminals send some of those by themselves
		p.typed = true
		s.opts.use()
	}
	if p == nil || p.copy == nil {
		if p != nil && p.agent != nil {
			p.agent.typed(data)
			if p.agent.answered(data) {
				s.needsRepaint = true
			}
		}
		return p, false, "", data
	}
	yanked, rest = p.copyKeys(data)
	s.copied(yanked)
	return p, true, yanked, rest
}

// copied stores text a user just copied in the paste buffer and says so on the
// status bar. Empty text does nothing. Caller holds mu.
func (s *session) copied(text string) {
	if text == "" {
		return
	}
	s.pasteBuf = text
	if n := strings.Count(text, "\n") + 1; n > 1 {
		s.setMessage(fmt.Sprintf("copied %d lines", n))
	} else {
		s.setMessage(fmt.Sprintf("copied %d characters", utf8.RuneCountInString(text)))
	}
}

// messageTime is how long a status-bar message stays up.
const messageTime = 3 * time.Second

// setMessage shows text on the status bar for messageTime. Caller holds mu.
func (s *session) setMessage(text string) {
	s.message = text
	s.messageUntil = time.Now().Add(messageTime)
	s.needsRepaint = true
}

// notify is setMessage for callers not holding mu.
func (s *session) notify(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setMessage(text)
}

// current returns the current window, or nil if the session has none. Caller
// holds mu.
func (s *session) current() *window {
	if len(s.windows) == 0 {
		return nil
	}
	if s.cur < 0 || s.cur >= len(s.windows) {
		s.cur = 0
	}
	return s.windows[s.cur]
}

// withWindow runs fn with the session locked and the current window plus its
// content-area size. It is the common preamble for command handlers that act on
// the current window; a session with no window is a silent no-op.
func (s *session) withWindow(fn func(w *window, cols, contentRows int) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.current()
	if w == nil {
		return nil
	}
	return fn(w, s.cols, s.contentRows())
}

// selectWindow makes window idx current, if idx is in range.
func (s *session) selectWindow(idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx >= 0 && idx < len(s.windows) {
		s.cur = idx
	}
}

// stepWindow moves the current-window pointer by delta, wrapping around.
func (s *session) stepWindow(delta int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.windows); n > 0 {
		s.cur = (s.cur + delta%n + n) % n
	}
}

// frame renders the current window plus the status bar into one of the
// session's two reusable frame buffers. It clears needsRepaint: after this call
// the session is "clean" until something changes again. Only ever called from
// the broadcast goroutine.
func (s *session) frame() *render.Frame {
	cols, rows, views, status := s.frameInputs()
	f := render.ComposeThemedInto(s.frameBuf[s.frameIdx], cols, rows, views, status, &s.opts.palette)
	s.frameBuf[s.frameIdx] = f
	s.frameIdx ^= 1
	return f
}

// frameInputs is frame's locked half: it snapshots the panes and builds the
// status bar under mu, released with defer so a recovered panic while building
// a view can never leave the session locked (which would freeze its input and
// every later frame).
func (s *session) frameInputs() (cols, rows int, views []render.PaneView, status []render.StatusSegment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.needsRepaint = false
	cols, rows = s.cols, s.rows
	content := s.contentRows()
	showNums := time.Now().Before(s.displayPanesUntil)
	s.panesShown = showNums
	if w := s.current(); w != nil {
		views, s.snapScratch = w.views(cols, content, showNums, s.viewScratch[:0], s.snapScratch)
		s.viewScratch = views
	}
	if s.message != "" && !time.Now().Before(s.messageUntil) {
		s.message = ""
	}
	status = s.buildStatus(cols)
	return cols, rows, views, status
}

// takeClipboard collects text an app in any of the session's panes copied
// with OSC 52 since the last call. When several did, the last one checked
// wins; one copy per tick is plenty for apps driven by a human. With keep
// set the text also becomes the paste buffer, as a copy-mode yank would.
func (s *session) takeClipboard(keep bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var text string
	for _, w := range s.windows {
		for _, p := range w.panes {
			if t := p.vt.TakeClipboard(); t != "" {
				text = t
			}
		}
	}
	if keep {
		s.copied(text)
	}
	return text
}

// dirty reports whether the next frame would differ from the last one frame()
// produced: a pending needsRepaint, or a pane that consumed new output.
func (s *session) dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.needsRepaint {
		return true
	}
	// While the display-panes badges are up, repaint every tick; once they
	// expire, ask for one final repaint to wipe them.
	if time.Now().Before(s.displayPanesUntil) || s.panesShown {
		return true
	}
	if s.message != "" && !time.Now().Before(s.messageUntil) {
		return true // expired: one repaint to wipe it
	}
	// Only what is drawn can change the next frame: the current window, or just
	// its zoomed pane. frame() clears the flag only on the panes it snapshots,
	// so counting hidden panes kept a session with a busy (or merely fresh)
	// background window dirty forever, recomposing every tick. Showing a hidden
	// pane (select-window, unzoom, a status click) marks the session itself.
	// A hidden window whose activity mark is stale needs one repaint to show
	// (or drop) it; after that activityShown matches and it costs nothing.
	for i, hw := range s.windows {
		if i != s.cur && hw.hasOutput() != hw.activityShown {
			return true
		}
	}
	w := s.current()
	if w == nil {
		return false
	}
	if zp := w.zoomedPane(); zp != nil {
		return zp.showsNewOutput()
	}
	for _, p := range w.panes {
		if p.showsNewOutput() {
			return true
		}
	}
	return false
}

func (s *session) info(attached bool) protocol.SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	panes := 0
	for _, w := range s.windows {
		panes += len(w.panes)
	}
	return protocol.SessionInfo{
		Name:     s.name,
		Windows:  len(s.windows),
		Panes:    panes,
		Attached: attached,
	}
}

func (s *session) shutdown() {
	s.deadOnce.Do(func() { close(s.dead) })
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.windows {
		w.closeAll()
	}
	s.windows = nil
}
