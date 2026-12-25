package server

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// fakePty is an in-memory stand-in for *ptyx.Pane. feed() delivers bytes to
// Read as if the child wrote them; Write records bytes headed for the child;
// Close unblocks a pending Read with io.EOF.
type fakePty struct {
	in        chan []byte
	rbuf      []byte
	closed    chan struct{}
	closeOnce sync.Once

	mu         sync.Mutex
	written    bytes.Buffer
	cols, rows int
	xpx, ypx   int // window size in pixels

	// stall, when non-nil, makes Write block until it is closed (or the pty
	// is), like a child that stopped reading its stdin. Set before use.
	stall chan struct{}

	// queued, when set, reports the bytes still waiting in the owning pane's
	// input queue, so sentToChild can wait for writes already handed to the
	// pane to land instead of racing its writer goroutine.
	queued func() int

	// failNext, when set, makes the next Write fail with it (and clears it).
	failNext error
}

func newFakePty(cols, rows int) *fakePty {
	return &fakePty{in: make(chan []byte, 64), closed: make(chan struct{}), cols: cols, rows: rows}
}

func (f *fakePty) feed(b []byte) {
	select {
	case f.in <- append([]byte(nil), b...):
	case <-f.closed:
	}
}

func (f *fakePty) Read(p []byte) (int, error) {
	if len(f.rbuf) == 0 {
		select {
		case b := <-f.in:
			f.rbuf = b
		case <-f.closed:
			select {
			case b := <-f.in: // drain anything buffered before EOF
				f.rbuf = b
			default:
				return 0, io.EOF
			}
		}
	}
	n := copy(p, f.rbuf)
	f.rbuf = f.rbuf[n:]
	return n, nil
}

func (f *fakePty) Write(p []byte) (int, error) {
	if f.stall != nil {
		select {
		case <-f.stall:
		case <-f.closed:
		}
	}
	select {
	case <-f.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failNext; err != nil {
		f.failNext = nil
		return 0, err
	}
	return f.written.Write(p)
}

// sentToChild returns everything written to the child so far, after waiting
// (briefly) for the pane's input queue to deliver what it already holds.
func (f *fakePty) sentToChild() string {
	if f.queued != nil {
		deadline := time.Now().Add(time.Second)
		for f.queued() > 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.String()
}

func (f *fakePty) Resize(cols, rows, xpx, ypx int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cols, f.rows, f.xpx, f.ypx = cols, rows, xpx, ypx
	return nil
}

func (f *fakePty) size() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cols, f.rows
}

func (f *fakePty) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

// fakeScreen is an in-memory stand-in for *vterm.Term. It records the bytes it
// consumed and its size, and mimics the dirty/Snapshot contract.
type fakeScreen struct {
	mu         sync.Mutex
	consumed   bytes.Buffer
	writeSizes []int // len(p) for every Write call, in order; see pump chunking tests
	cols, rows int
	hist       int
	histLimit  int
	modes      vterm.InputModes
	dirty      bool
	fillCh     rune  // when non-zero, snapshots/scrollback return this in every cell
	writeErr   error // when set, the next Write returns this error and clears it
	snapPanic  bool  // when set, the next SnapshotInto panics and clears it
	closed     bool  // set by Close, so tests can assert a pane closed its screen
	title      string
	clip       string   // pending OSC 52 text, see setClipboard
	workDir    string   // folder reported by the shell
	graphics   []string // image commands, see setGraphics
}

// setTitle simulates the program setting its window title (OSC 0/2).
func (s *fakeScreen) setTitle(title string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.title = title
}

func newFakeScreen(cols, rows int) *fakeScreen {
	return &fakeScreen{cols: cols, rows: rows, dirty: true}
}

func (s *fakeScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(p) > 0 {
		s.dirty = true
	}
	s.writeSizes = append(s.writeSizes, len(p))
	n, _ := s.consumed.Write(p)
	if s.writeErr != nil {
		err := s.writeErr
		s.writeErr = nil
		return n, err
	}
	return n, nil
}

// recordedWriteSizes returns len(p) for every Write call so far, in order.
func (s *fakeScreen) recordedWriteSizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.writeSizes...)
}

// setWriteErr makes the next Write call return err instead of nil, to
// simulate vterm.Term.Write reporting a recovered emulator panic.
func (s *fakeScreen) setWriteErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeErr = err
}

func (s *fakeScreen) consumedBytes() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consumed.String()
}

func (s *fakeScreen) Resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cols, s.rows = cols, rows
	s.dirty = true
}

func (s *fakeScreen) size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

func (s *fakeScreen) Snapshot() vterm.Snapshot {
	var snap vterm.Snapshot
	s.SnapshotInto(&snap)
	return snap
}

// panicNextSnapshot makes the next SnapshotInto panic, simulating a bug while a
// frame is being built.
func (s *fakeScreen) panicNextSnapshot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapPanic = true
}

func (s *fakeScreen) SnapshotInto(dst *vterm.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapPanic {
		s.snapPanic = false
		panic("fakeScreen: injected snapshot panic")
	}
	s.dirty = false
	need := s.cols * s.rows
	if cap(dst.Cells) < need {
		dst.Cells = make([]vterm.Cell, need)
	} else {
		dst.Cells = dst.Cells[:need]
	}
	dst.Cols, dst.Rows = s.cols, s.rows
	dst.Title = s.title
}

// Freeze returns a history of s.hist lines and a screen, every cell of them
// holding fillCh when it is set.
func (s *fakeScreen) Freeze() *vterm.Frozen {
	s.mu.Lock()
	defer s.mu.Unlock()
	fill := func(n int) []vterm.Cell {
		cells := make([]vterm.Cell, n)
		if s.fillCh != 0 {
			for i := range cells {
				cells[i] = vterm.Cell{Ch: s.fillCh, FG: vterm.ColorDefault, BG: vterm.ColorDefault}
			}
		}
		return cells
	}
	hist := make([][]vterm.Cell, s.hist)
	for i := range hist {
		hist[i] = fill(s.cols)
	}
	return vterm.NewFrozen(hist, vterm.Snapshot{Cols: s.cols, Rows: s.rows, Cells: fill(s.cols * s.rows)})
}

func (s *fakeScreen) HistoryLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hist
}

func (s *fakeScreen) setHistoryLen(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hist = n
}

func (s *fakeScreen) SetHistoryLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.histLimit = n
}

func (s *fakeScreen) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}

func (s *fakeScreen) InputModes() vterm.InputModes {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modes
}

// setInputModes lets a test simulate an app enabling mouse reporting, the
// alternate screen, or application-cursor mode.
func (s *fakeScreen) setInputModes(m vterm.InputModes) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modes = m
}

// Close records that the screen was closed, mimicking vterm.Term.Close.
func (s *fakeScreen) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

// isClosed reports whether Close has been called.
func (s *fakeScreen) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// fakeFleet is a paneFactory that hands out fake panes and keeps a handle on
// each one so a test can inspect or drive it.
type fakeFleet struct {
	mu    sync.Mutex
	panes []*fakePane
}

type fakePane struct {
	id   layout.PaneID
	pt   *fakePty
	scr  *fakeScreen
	p    *pane
	argv []string
	dir  string // where it was started
}

func (ff *fakeFleet) factory() paneFactory {
	return func(id layout.PaneID, cols, rows int, shell []string, dir string, hist int) (*pane, error) {
		pt := newFakePty(cols, rows)
		sc := newFakeScreen(cols, rows)
		sc.SetHistoryLimit(hist)
		p := &pane{id: id, pt: pt, vt: sc}
		pt.queued = p.in.pending
		ff.mu.Lock()
		ff.panes = append(ff.panes, &fakePane{id: id, pt: pt, scr: sc, p: p, argv: shell, dir: dir})
		ff.mu.Unlock()
		return p, nil
	}
}

func (ff *fakeFleet) count() int {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	return len(ff.panes)
}

func (ff *fakeFleet) last() *fakePane {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if len(ff.panes) == 0 {
		return nil
	}
	return ff.panes[len(ff.panes)-1]
}

func (ff *fakeFleet) byID(id layout.PaneID) *fakePane {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	for _, fp := range ff.panes {
		if fp.id == id {
			return fp
		}
	}
	return nil
}

// newTestServer builds a Server backed by fake panes, with no listener.
func newTestServer(t testing.TB) (*Server, *fakeFleet) {
	t.Helper()
	return newTestServerWith(t, func(*sessionOpts) {})
}

// newTestServerWith is newTestServer with a hook to adjust the session options
// (pane titles, a theme, ...) before the server is built.
func newTestServerWith(t testing.TB, adjust func(*sessionOpts)) (*Server, *fakeFleet) {
	t.Helper()
	ff := &fakeFleet{}
	opts := sessionOpts{
		historyLimit: 100,
		defaultShell: "/bin/fakesh",
		setClipboard: true,
		newPane:      ff.factory(),
	}
	adjust(&opts)
	srv := newServer(ipc.Endpoint{Name: "test"}, 80, 24, nil, opts)
	srv.findAgent = func(name string) (string, error) { return name, nil }
	t.Cleanup(srv.shutdownAll)
	return srv, ff
}

// waitFor polls cond until it is true or the timeout elapses.
func waitFor(t testing.TB, cond func() bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

// setClipboard simulates the pane's app copying text with OSC 52.
func (s *fakeScreen) setClipboard(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clip = text
}

func (s *fakeScreen) WorkDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workDir
}

func (s *fakeScreen) TakeClipboard() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := s.clip
	s.clip = ""
	return text
}

// setGraphics simulates the pane's app sending image commands.
func (s *fakeScreen) setGraphics(chunks ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.graphics = append(s.graphics, chunks...)
}

func (s *fakeScreen) Graphics(since uint64) (chunks [][]byte, last uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.graphics[since:] {
		chunks = append(chunks, []byte(c))
	}
	return chunks, uint64(len(s.graphics))
}

func (srv *Server) hasClients() bool {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return len(srv.clients) > 0
}
