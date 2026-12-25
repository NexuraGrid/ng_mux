// Package server is the ngmux daemon. It owns every session, window, pane, pty
// and emulator, renders frames, and streams ANSI updates to attached clients
// over the ipc transport. Clients are thin: they send keystrokes and blit bytes.
package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	osexec "os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/config"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/render"
	"github.com/MauricioJC3/ng_mux/internal/saved"
)

// frameInterval is how often the daemon repaints. ~33 fps is smooth for a
// terminal and cheap: a frame with no changes produces zero bytes on the wire.
const frameInterval = 30 * time.Millisecond

// minFrameGap is the shortest time between two frames painted ahead of the tick.
const minFrameGap = 8 * time.Millisecond

// killServerWait bounds how long kill-server waits for the sessions to be saved.
const killServerWait = 10 * time.Second

// defaultSessionName is used when a client attaches without naming a session.
const defaultSessionName = "0"

// Server is a running daemon instance.
type Server struct {
	ep  ipc.Endpoint
	ln  net.Listener
	log *log.Logger

	initCols, initRows int

	opts sessionOpts

	mu       sync.Mutex
	sessions map[string]*session
	order    []string
	clients  map[*client]struct{}

	// agentMu serializes giving names to agents, which must be unique across
	// sessions. Taken before mu and any session's mu.
	agentMu sync.Mutex

	// tasks is what agents asked each other, oldest first. Guarded by agentMu.
	tasks     []*task
	lastTask  int
	mailTimes mailTimes
	// findAgent finds the program of an agent: exec.LookPath but in tests.
	findAgent func(name string) (string, error)

	quitOnce sync.Once
	done     chan struct{}
	emptied  bool          // why done was closed: no session is left
	closed   chan struct{} // closed once the server no longer listens
	ready    chan struct{} // closed once the saved sessions are back

	// store is where sessions are saved, nil if they are not.
	store     *saved.Store
	saveTimes saveTimes
	// restoredFront is the session that was used last before the restart.
	// Written before ready is closed.
	restoredFront string
	// restoredPanes are those brought back, also written before ready is closed.
	// Until touched, which the user's first key or closing sets, one of them that
	// ends does so by itself: a shell that cannot start, say.
	restoredPanes []*pane
	touched       *atomic.Bool
	folders       folders      // only for the restore
	bye           sync.RWMutex // held for reading while kill-server is answered
	// asideKept is whether a copy of what was restored is already set aside.
	// The restore sets it, then only the saver uses it.
	asideKept bool
	saveSoon  chan struct{} // asks the saver not to wait for its next turn

	imgs atomic.Int32  // attached clients whose terminal shows images
	wake chan struct{} // asks broadcastLoop for a frame before the next tick

	// lastMinute is the wall-clock minute the broadcaster last painted, so the
	// status-bar clock still advances even when nothing else changed. -1 forces
	// the first tick to paint.
	lastMinute int
	// lastSweep is when the broadcaster last looked for agents that ended.
	lastSweep time.Time
}

// newServer builds a Server with no listener attached. Splitting construction
// from I/O lets tests drive sessions and commands without binding a socket.
func newServer(ep ipc.Endpoint, initCols, initRows int, logger *log.Logger, opts sessionOpts) *Server {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	// Every session/window/pane created under opts logs through the same
	// daemon logger, so a recovered panic anywhere is visible in the same
	// place regardless of which pane or connection it came from.
	opts.logf = logger.Printf
	wake := make(chan struct{}, 1)
	opts.wake = func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	touched := new(atomic.Bool)
	soon := make(chan struct{}, 1)
	opts.touched = func() { touched.Store(true) }
	opts.saveSoon = func() {
		select {
		case soon <- struct{}{}:
		default:
		}
	}
	ready := make(chan struct{})
	close(ready) // Run opens it while it brings sessions back
	return &Server{
		touched:    touched,
		saveSoon:   soon,
		ready:      ready,
		closed:     make(chan struct{}),
		saveTimes:  defaultSaveTimes,
		wake:       wake,
		ep:         ep,
		log:        logger,
		initCols:   initCols,
		initRows:   initRows,
		opts:       opts,
		sessions:   make(map[string]*session),
		clients:    make(map[*client]struct{}),
		done:       make(chan struct{}),
		lastMinute: -1,
		mailTimes:  defaultMailTimes,
		findAgent:  osexec.LookPath,
	}
}

// Run starts a daemon on ep and blocks until it shuts down (last session
// emptied, or a client sent kill-server). initCols/initRows seed the first
// session's size before any client attaches.
func Run(ep ipc.Endpoint, initCols, initRows int, logger *log.Logger) error {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		logger.Printf("config: %v (using defaults)", cfgErr)
	}
	for _, w := range cfg.Warnings {
		logger.Printf("config: %s", w)
	}

	srv := newServer(ep, initCols, initRows, logger, sessionOpts{
		historyLimit:     cfg.HistoryLimit,
		defaultShell:     cfg.DefaultShell,
		defaultShellArgs: cfg.DefaultShellArgs,
		setClipboard:     cfg.SetClipboard,
		palette:          cfg.Palette(),
		paneTitles:       cfg.PaneTitles,
		agentTasks:       cfg.AgentTasks,
	})

	ln, err := ipc.Listen(ep)
	if err != nil {
		return err
	}
	srv.ln = ln

	// No session is created up front: the first attach creates the one it
	// names, so `ngmux new -s test` on a fresh server leaves only "test".
	// Saved ones come back first; clients wait for that in handleConn.
	ready := make(chan struct{})
	srv.ready = ready
	srv.store = openStore(ep.Name, cfg.RestoreSessions, logger)
	sigs := make(chan os.Signal, 1)
	notifyStop(sigs)
	defer signal.Stop(sigs)
	go srv.acceptLoop()
	go srv.broadcastLoop()
	srv.restore(cfg.RestoreText)
	close(ready)

	keep := newSaver(srv, cfg.RestoreText)
	signalled := keep.loop(sigs)
	if srv.emptied {
		keep.close()
	} else {
		keep.save(true, !signalled)
	}
	srv.ln.Close()
	ipc.Remove(ep)
	close(srv.closed)
	srv.shutdownAll()
	if srv.emptied {
		keep.forget(signalled, sigs)
	}
	srv.bye.Lock() // whoever asked for the end is told before the process exits
	srv.log.Printf("server on %q stopped", ep.Name)
	return nil
}

// quit stops the server. Its sessions stay saved.
func (s *Server) quit() { s.quitFor(false) }

func (s *Server) quitFor(emptied bool) {
	s.quitOnce.Do(func() {
		s.emptied = emptied
		close(s.done)
	})
}

// sessionFor is the session a client gets that named none: the usual one, or
// else the one used last before a restart. Otherwise the user would find an empty
// session and think that the others are lost.
func (s *Server) sessionFor(name string) string {
	if name == "" && !s.hasSession(defaultSessionName) && s.hasSession(s.restoredFront) {
		return s.restoredFront
	}
	return name
}

// getOrCreateSession returns the named session, creating it if absent.
func (s *Server) getOrCreateSession(name string) (*session, error) {
	if name == "" {
		name = defaultSessionName
	}
	s.mu.Lock()
	if sess, ok := s.sessions[name]; ok {
		s.mu.Unlock()
		return sess, nil
	}
	s.mu.Unlock()

	sess, err := newSession(name, s.initCols, s.initRows, s.opts, s.sessionEmptied)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if existing, ok := s.sessions[name]; ok { // lost a race; keep the first
		s.mu.Unlock()
		sess.shutdown()
		return existing, nil
	}
	s.sessions[name] = sess
	s.order = append(s.order, name)
	s.mu.Unlock()
	return sess, nil
}

// nextSessionName returns the lowest non-negative integer name that is not
// already taken, matching tmux's naming for sessions created without a name.
func (s *Server) nextSessionName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; ; i++ {
		name := strconv.Itoa(i)
		if _, taken := s.sessions[name]; !taken {
			return name
		}
	}
}

// hasSession reports whether a session by that name currently exists.
func (s *Server) hasSession(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sessions[name]
	return ok
}

// sessionEmptied is invoked by a session when its last window closes. It drops
// the session and detaches every client that was viewing it, like tmux's
// default detach-on-destroy: moving them into another session would let a user
// who keeps typing kill a session they never meant to touch. When no session
// is left the server stops.
func (s *Server) sessionEmptied(name string) {
	s.mu.Lock()
	if sess, ok := s.sessions[name]; ok {
		delete(s.sessions, name)
		for i, n := range s.order {
			if n == name {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
		sess.shutdown()
	}

	if len(s.sessions) == 0 {
		s.mu.Unlock()
		s.quitFor(true)
		return
	}

	// Point detached clients at no session ("" is never a session name) so a
	// new session reusing the name can't be shown to them before they go.
	for c := range s.clients {
		if c.session() == name {
			c.setSession("")
			c.send(bye(fmt.Sprintf("session %q ended", name)))
		}
	}
	s.mu.Unlock()
	s.fitSessions()
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Printf("accept: %v", err)
			return
		}
		go s.handleConn(conn)
	}
}

// handleConn is spawned per accepted connection by acceptLoop. The deferred
// recover covers this whole goroutine, including serveClient (called
// synchronously below for an attach): a panic anywhere in one client's
// request handling must never take every other session and client down with
// it. Cleanup on a recovered panic is best-effort — the per-branch and
// serveClient defers (removeClient -> client.close -> pc.Close) run as usual
// when the panic originates inside them, but a panic before any of those run
// can leak this one connection, which is a far smaller problem than crashing
// the daemon.
func (s *Server) handleConn(conn net.Conn) {
	defer recoverAndLog(s.log.Printf, "handleConn")
	pc := protocol.NewConn(conn)
	first, err := pc.Read()
	if err != nil {
		conn.Close()
		return
	}
	<-s.ready

	switch first.Type {
	case protocol.TypeListReq:
		_ = pc.Write(protocol.Message{Type: protocol.TypeListReply, Sessions: s.listSessions()})
		conn.Close()

	case protocol.TypeKillServer:
		s.bye.RLock()
		defer s.bye.RUnlock()
		s.quit()
		// Once it says bye, a new server can start and read what this one saved.
		select {
		case <-s.closed:
		case <-time.After(killServerWait):
		}
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_ = pc.Write(protocol.Message{Type: protocol.TypeBye})
		conn.Close()

	case protocol.TypeKillSession:
		s.killSession(first.Name)
		_ = pc.Write(protocol.Message{Type: protocol.TypeBye})
		conn.Close()

	case protocol.TypeExec:
		out, err := s.execCommand(nil, first.Name)
		if err != nil {
			_ = pc.Write(protocol.Message{Type: protocol.TypeError, Name: err.Error()})
		} else {
			_ = pc.Write(protocol.Message{Type: protocol.TypeExecReply, Name: out})
		}
		conn.Close()

	case protocol.TypeAttach:
		s.serveClient(pc, first)

	default:
		_ = pc.Write(protocol.Message{Type: protocol.TypeError, Name: "expected attach as first message"})
		conn.Close()
	}
}

func (s *Server) listSessions() []protocol.SessionInfo {
	s.mu.Lock()
	names := append([]string(nil), s.order...)
	sessions := make(map[string]*session, len(s.sessions))
	for k, v := range s.sessions {
		sessions[k] = v
	}
	attached := make(map[string]bool)
	for c := range s.clients {
		attached[c.session()] = true
	}
	s.mu.Unlock()

	out := make([]protocol.SessionInfo, 0, len(names))
	for _, n := range names {
		if sess := sessions[n]; sess != nil {
			out = append(out, sess.info(attached[n]))
		}
	}
	return out
}

func (s *Server) killSession(name string) {
	s.mu.Lock()
	sess := s.sessions[name]
	s.mu.Unlock()
	if sess != nil {
		sess.mu.Lock()
		for _, w := range sess.windows {
			w.markClosing()
		}
		sess.mu.Unlock()
		s.opts.use() // before the server can end because of this
		sess.shutdown()
		s.sessionEmptied(name)
		s.opts.closed()
	}
}

// serveClient runs one attached client until it detaches or disconnects.
func (s *Server) serveClient(pc *protocol.Conn, attach protocol.Message) {
	sess, err := s.getOrCreateSession(s.sessionFor(attach.Name))
	if err != nil {
		_ = pc.Write(protocol.Message{Type: protocol.TypeError, Name: err.Error()})
		pc.Close()
		return
	}
	cl := newClient(pc, sess.name)
	cl.setSize(attach)
	cl.pal = &s.opts.palette
	cl.graphics = attach.Graphics
	s.addClient(cl)
	defer s.removeClient(cl)
	s.fitSessions()

	sess.greet()

	go cl.writeLoop()
	cl.reset()

	for {
		msg, err := pc.Read()
		if err != nil {
			return
		}
		cur := s.sessionByName(cl.session())
		switch msg.Type {
		case protocol.TypeInput:
			if cur != nil {
				repaint, yank := cur.input(msg.Data)
				s.sendClipboard(cl, yank)
				if repaint {
					s.markDirty(cur)
					// Copy-mode keys still get a full repaint: unlike a drag
					// they fire once per keystroke, and the e2e harness reads
					// the raw byte stream, expecting whole lines after a jump.
					cl.reset()
				}
			}
		case protocol.TypeResize:
			cl.setSize(msg)
			s.fitSessions()
			cl.reset()
		case protocol.TypeRefresh:
			s.fitSessions()
			cl.reset()
		case protocol.TypePassthrough:
			cl.setPassthrough(msg.N != 0)
		case protocol.TypeMouse:
			if cur == nil {
				break
			}
			repaint, yank := cur.mouseAs(&cl.mouse, msg.Name, msg.MX, msg.MY, msg.MB)
			s.sendClipboard(cl, yank)
			if repaint {
				// Only mark the session dirty: the client's screen still
				// matches the last frame it was sent, so the next frame is a
				// diff. A reset here would clear and redraw the whole screen
				// on every drag motion, which is what made selecting flicker.
				// Full repaints are for when the screen diverged (Resize,
				// Refresh after a local popup, a client-issued command).
				s.markDirty(cur)
			}
		case protocol.TypeExec:
			out, err := s.execCommand(cl, msg.Name)
			if err != nil {
				out = "error: " + err.Error()
			}
			// On the status bar, not as a reply for the client to print: that
			// landed on top of the bar and the next repaint erased it unread.
			if sess := s.sessionByName(cl.session()); sess != nil && out != "" {
				sess.notify(strings.ReplaceAll(strings.TrimSpace(out), "\n", " | "))
			}
		case protocol.TypeCommand:
			// Legacy fixed-command path. CmdDetach still gets an immediate
			// teardown; everything else is translated to a registry command
			// line and run through the one dispatch path.
			if msg.Name == protocol.CmdDetach {
				cl.send(detachBye(cl))
				return
			}
			if line := commandLine(msg.Name, msg.N); line != "" {
				if _, err := s.execCommand(cl, line); err != nil {
					s.log.Printf("command %q: %v", msg.Name, err)
				}
			}
		case protocol.TypeKillServer:
			s.quit()
			return
		}
	}
}

// sendClipboard mirrors copied text to cl's system clipboard, unless set-clipboard is off or there is nothing to copy.
func (s *Server) sendClipboard(cl *client, text string) {
	if text == "" || !s.opts.setClipboard {
		return
	}
	if m, ok := clipboardMessage(text); ok {
		cl.send(m)
	}
}

func (s *Server) switchClientSession(cl *client, forward bool) {
	if !s.stepClientSession(cl, forward) {
		return
	}
	cl.mouse = mouseState{} // a half-finished drag belongs to the old session
	s.fitSessions()
}

// stepClientSession moves cl to the next (or previous) session in order and
// reports whether it moved.
func (s *Server) stepClientSession(cl *client, forward bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.order) < 2 {
		return false
	}
	idx := 0
	for i, n := range s.order {
		if n == cl.session() {
			idx = i
			break
		}
	}
	if forward {
		idx = (idx + 1) % len(s.order)
	} else {
		idx = (idx - 1 + len(s.order)) % len(s.order)
	}
	cl.setSession(s.order[idx])
	return true
}

func (s *Server) sessionByName(name string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[name]
}

// broadcastLoop repaints on every tick, but only for sessions that actually
// changed: a session with no pane output and no pending needsRepaint is skipped
// entirely, so an idle daemon does no rendering work. The status-bar clock is
// kept live by repainting once when the wall-clock minute rolls over. What a
// user is waiting for (the echo of a key, a scroll) wakes it before the tick.
func (s *Server) broadcastLoop() {
	t := time.NewTicker(frameInterval)
	defer t.Stop()
	var last time.Time
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		case <-s.wake:
			// Never faster than minFrameGap, which also gathers output that
			// arrives in several pieces into one frame.
			if d := minFrameGap - time.Since(last); d > 0 {
				time.Sleep(d)
			}
		}
		s.tick()
		last = time.Now()
	}
}

// tick renders and sends one frame to every attached client. It is split out
// of broadcastLoop, with its own deferred recover, so a panic while composing
// or sending a frame (a corrupted snapshot, a bug in render.Paint) is logged
// and skipped for this tick instead of killing the ticker goroutine outright,
// which would freeze every attached client's screen with no diagnostic ever
// printed.
func (s *Server) tick() {
	defer recoverAndLog(s.log.Printf, "broadcastLoop tick")

	// With no client attached too: agents may be working for each other.
	if time.Since(s.lastSweep) >= agentSweep {
		s.sweepAgents()
	}

	clients, sessions, ok := s.tickSnapshot()
	if !ok {
		return
	}

	nowMin := time.Now().Minute()
	clockTick := nowMin != s.lastMinute
	s.lastMinute = nowMin

	// Group clients by the session they are viewing so each session's frame
	// is composed at most once per tick.
	bySession := make(map[string][]*client, len(sessions))
	for _, c := range clients {
		name := c.session()
		bySession[name] = append(bySession[name], c)
	}

	for name, viewers := range bySession {
		sess := sessions[name]
		if sess == nil {
			continue
		}
		// An app's OSC 52 copy goes to every viewer's clipboard, unless
		// set-clipboard is off (then it is drained and dropped). Queued
		// without waiting, so copies keep their order and a client whose
		// queue is full (it stopped reading) cannot stall this tick; such a
		// client just misses the copy.
		if text := sess.takeClipboard(s.opts.setClipboard); text != "" && s.opts.setClipboard {
			if m, ok := clipboardMessage(text); ok {
				for _, c := range viewers {
					c.trySend(m)
				}
			}
		}
		need := clockTick || sess.dirty()
		if !need {
			for _, c := range viewers {
				if c.needsFrame() { // fresh attach / reset / resize, or skipped while busy
					need = true
					break
				}
			}
		}
		// Images are collected after the frame is composed and queued before
		// it, so a terminal always has the image its cells refer to.
		var frame *render.Frame
		if need {
			frame = sess.frame()
		}
		if s.imgs.Load() > 0 {
			panes := sess.shownPanes()
			for _, c := range viewers {
				c.offerGraphics(panes)
			}
		}
		if !need {
			continue
		}
		for _, c := range viewers {
			c.offerFrame(frame)
		}
	}
}

// tickSnapshot copies out the client list and session map under s.mu, using a
// defer so the lock is released even if a panic happens mid-copy. ok is false
// when there is nothing to do this tick (no attached clients).
func (s *Server) tickSnapshot() (clients []*client, sessions map[string]*session, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) == 0 {
		return nil, nil, false
	}
	clients = make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	sessions = make(map[string]*session, len(s.sessions))
	for k, v := range s.sessions {
		sessions[k] = v
	}
	return clients, sessions, true
}

// markDirty flags a session so the broadcaster rebuilds its frame on the next
// tick even if no pane produced output (focus/layout/name changes, resizes,
// copy-mode navigation).
func (s *Server) markDirty(sess *session) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	sess.needsRepaint = true
	sess.mu.Unlock()
	s.opts.wake()
}

// resetAllClients forces every attached client's next frame to be a full
// repaint. Used after a CLI-issued command that could change any session.
func (s *Server) resetAllClients() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		c.reset()
	}
}

func (s *Server) addClient(c *client) {
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	if c.graphics {
		s.imgs.Add(1)
	}
}

func (s *Server) removeClient(c *client) {
	s.mu.Lock()
	delete(s.clients, c)
	s.mu.Unlock()
	if c.graphics {
		s.imgs.Add(-1)
	}
	s.fitSessions()
	// Let a bye queued just before returning (detach, kill-server) reach the
	// wire before the connection closes.
	c.closeAfterFlush(flushTimeout)
}

// fitSessions sizes every session that has viewers to the smallest of them:
// the minimum width and the minimum height across the clients currently
// viewing it (tmux's window-size smallest). All viewers of a session receive
// the same frame, so this is the only size every one of them can show without
// wrapping or scrolling; a larger terminal just shows the frame with blank
// space around it (the full repaint after a size change clears it). Sessions
// nobody is viewing keep their last size. Viewers of a session whose size
// changed get a full repaint.
//
// It is called whenever the set of viewers or one of their sizes may have
// changed: attach, detach, resize, refresh and session switches.
func (s *Server) fitSessions() {
	type fit struct {
		cols, rows   int
		cellW, cellH int
		viewers      []*client
	}
	s.mu.Lock()
	fits := make(map[*session]*fit)
	for c := range s.clients {
		sess := s.sessions[c.session()]
		if sess == nil {
			continue
		}
		f := fits[sess]
		if f == nil {
			f = &fit{}
			fits[sess] = f
		}
		f.viewers = append(f.viewers, c)
		// The smallest cell too, so an image never comes out larger than its
		// place on any of the terminals.
		if w, h := c.cellSize(); w > 0 && (f.cellW == 0 || w*h < f.cellW*f.cellH) {
			f.cellW, f.cellH = w, h
		}
		cols, rows := c.size()
		if cols <= 0 || rows <= 0 {
			continue // size unknown: does not constrain the session
		}
		if f.cols == 0 || cols < f.cols {
			f.cols = cols
		}
		if f.rows == 0 || rows < f.rows {
			f.rows = rows
		}
	}
	s.mu.Unlock()

	for sess, f := range fits {
		if f.cols == 0 || f.rows == 0 {
			continue
		}
		if sess.resize(f.cols, f.rows, f.cellW, f.cellH) {
			for _, c := range f.viewers {
				c.reset()
			}
		}
	}
}

func (s *Server) shutdownAll() {
	s.mu.Lock()
	sessions := s.sessions
	s.sessions = make(map[string]*session)
	s.order = nil
	clients := s.clients
	s.clients = make(map[*client]struct{})
	s.mu.Unlock()

	for _, sess := range sessions {
		sess.shutdown()
	}
	// Every client still here is told why before its connection closes, so it
	// can tell this from a crash. A stuck one costs at most flushTimeout.
	var wg sync.WaitGroup
	for c := range clients {
		c.trySend(bye("the last session ended or the server was stopped"))
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.closeAfterFlush(flushTimeout)
		}()
	}
	wg.Wait()
}

// bye is the message that ends a client, with the reason it shows the user.
func bye(reason string) protocol.Message {
	return protocol.Message{Type: protocol.TypeBye, Name: reason}
}

// detachBye is the bye for a client that asked to detach.
func detachBye(c *client) protocol.Message {
	name := c.session()
	return bye(fmt.Sprintf("detached from session %q, still running (ngmux attach -t %s to return)", name, name))
}
