package server

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// attachGraphics attaches a client and collects what it receives.
func attachGraphics(t *testing.T, srv *Server, graphics bool) *collector {
	t.Helper()
	before := len(srv.clientList())
	srvConn, cliConn := net.Pipe()
	t.Cleanup(func() { srvConn.Close(); cliConn.Close() })
	go srv.serveClient(protocol.NewConn(srvConn),
		protocol.Message{Type: protocol.TypeAttach, Name: "0", Cols: 80, Rows: 24, Graphics: graphics})
	waitFor(t, func() bool { return len(srv.clientList()) > before }, time.Second)
	return collect(protocol.NewConn(cliConn), 0)
}

func (s *Server) clientList() []*client {
	clients, _, _ := s.tickSnapshot()
	return clients
}

func (col *collector) images() string {
	var b strings.Builder
	for _, m := range col.snapshot() {
		if m.Type == protocol.TypeGraphics {
			b.Write(m.Data)
		}
	}
	return b.String()
}

// Images reach only clients whose terminal shows them, before the frame, once,
// and a client that attaches later gets those sent before it came.
func TestImagesReachClients(t *testing.T) {
	srv, ff, _ := setupSession(t)
	able, unable := attachGraphics(t, srv, true), attachGraphics(t, srv, false)

	ff.byID(1).scr.setGraphics("<one>", "<two>")
	srv.tick()
	waitFor(t, func() bool { return able.count(protocol.TypeFrame) > 0 && unable.count(protocol.TypeFrame) > 0 }, time.Second)
	if msgs := able.snapshot(); msgs[0].Type != protocol.TypeGraphics {
		t.Fatalf("first message = %s, want the image before the frame that shows it", msgs[0].Type)
	}
	srv.tick()
	ff.byID(1).scr.setGraphics("<three>")
	srv.tick()
	waitFor(t, func() bool { return strings.Contains(able.images(), "<three>") }, time.Second)
	if got := able.images(); got != "<one><two><three>" {
		t.Fatalf("images = %q, want each once and in order", got)
	}

	late := attachGraphics(t, srv, true)
	srv.tick()
	waitFor(t, func() bool { return late.images() == "<one><two><three>" }, time.Second)
	if got := unable.images(); got != "" {
		t.Fatalf("a terminal without image support got %q", got)
	}
}

// A big image is split between messages, never inside an escape sequence.
func TestBigImageIsSplitBetweenChunks(t *testing.T) {
	srv, ff, _ := setupSession(t)
	col := attachGraphics(t, srv, true)
	chunk := "<" + strings.Repeat("A", 400<<10) + ">"
	for range 7 {
		ff.byID(1).scr.setGraphics(chunk)
	}
	srv.tick()
	waitFor(t, func() bool { return len(col.images()) == 7*len(chunk) }, 5*time.Second)
	for _, m := range col.snapshot() {
		if m.Type == protocol.TypeGraphics && (m.Data[0] != '<' || m.Data[len(m.Data)-1] != '>') {
			t.Fatal("a message holds part of a sequence")
		}
	}
	if n := col.count(protocol.TypeGraphics); n < 2 {
		t.Fatalf("%d messages, want several", n)
	}
}

// Panes get a window size in pixels from the smallest cell among the viewers;
// a terminal that does not report pixels has no say.
func TestPanePixelsFollowViewers(t *testing.T) {
	srv, ff, _ := setupSession(t)
	attach := func(xpx, ypx int) (detach func()) {
		srvConn, cliConn := net.Pipe()
		before := len(srv.clientList())
		go srv.serveClient(protocol.NewConn(srvConn), protocol.Message{
			Type: protocol.TypeAttach, Name: "0", Cols: 80, Rows: 24, XPixel: xpx, YPixel: ypx})
		collect(protocol.NewConn(cliConn), 0)
		waitFor(t, func() bool { return len(srv.clientList()) > before }, time.Second)
		return func() { cliConn.Close() }
	}
	wantCell := func(w, h int) {
		t.Helper()
		pt := ff.byID(1).pt
		waitFor(t, func() bool {
			pt.mu.Lock()
			defer pt.mu.Unlock()
			return pt.cols > 0 && pt.xpx == pt.cols*w && pt.ypx == pt.rows*h
		}, time.Second)
	}
	attach(0, 0)
	wantCell(0, 0)
	attach(800, 480)
	wantCell(10, 20)
	detach := attach(640+5, 384+5) // padding around the cells
	wantCell(8, 16)
	detach()
	wantCell(10, 20)
}
