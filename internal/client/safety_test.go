package client

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// The default kill keys ask first; only y goes ahead.
func TestKillKeysAskFirst(t *testing.T) {
	km := keymap{prefix: DefaultPrefix, confirmKill: true}
	for keys, want := range map[string]string{
		"\x02xy":     "kill-pane",
		"\x02&Y":     "kill-window",
		"\x02xn":     "",
		"\x02x\r":    "",
		"\x02x\x1b":  "",
		"\x02x\x02c": "", // the prefix answers no; the c after it is plain input
	} {
		if got := strings.Join(runInput(t, km, keys), ","); got != want {
			t.Errorf("%q sent %q, want %q", keys, got, want)
		}
	}
}

// confirm-kill off, and a user's own binding of the key, never ask.
func TestKillKeysDoNotAskWhenOffOrRebound(t *testing.T) {
	if got := runInput(t, keymap{prefix: DefaultPrefix}, "\x02x"); len(got) != 1 || got[0] != "kill-pane" {
		t.Errorf("confirm-kill off sent %q, want kill-pane", got)
	}
	km := keymap{prefix: DefaultPrefix, confirmKill: true, binds: map[string]string{"x": "kill-pane"}}
	if got := runInput(t, km, "\x02x"); len(got) != 1 || got[0] != "kill-pane" {
		t.Errorf("own binding sent %q, want kill-pane", got)
	}
}

// The screen is refreshed after a prompt only once frames flow again, or the
// repaint could be dropped and leave the prompt on screen.
func TestPromptRefreshesAfterReleasingTheScreen(t *testing.T) {
	ir := newInReader(strings.NewReader("\x02xn"))
	defer ir.close()
	cli, srv := net.Pipe()
	defer srv.Close()
	var overlay atomic.Bool
	go func() {
		forwardInput(ir, &lockedWriter{w: io.Discard}, nil, protocol.NewConn(cli),
			keymap{prefix: DefaultPrefix, confirmKill: true}, nil, time.Millisecond, &overlay, agentDaemon{})
		cli.Close()
	}()
	msg, err := protocol.NewConn(srv).Read()
	if err != nil || msg.Type != protocol.TypeRefresh {
		t.Fatalf("got %v, %v; want a refresh", msg.Type, err)
	}
	if overlay.Load() {
		t.Fatal("frames were still held back when the refresh was sent")
	}
}

// Text to copy reaches the system clipboard whichever way the server sent it.
func TestClipboardText(t *testing.T) {
	for _, c := range []struct {
		m    protocol.Message
		want string
	}{
		{protocol.Message{Data: []byte("\x1b]52;c;aMOzbGE=\a")}, "hóla"},
		{protocol.Message{Name: "long text"}, "long text"},
		{protocol.Message{Data: []byte("\x1b]52;c;***\a")}, ""},
		{protocol.Message{Data: []byte("other")}, ""},
	} {
		if got := clipboardText(c.m); got != c.want {
			t.Errorf("clipboardText(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}

// A slow clipboard never blocks the caller, and ends up with the newest text.
func TestClipSinkKeepsNewest(t *testing.T) {
	release, got := make(chan struct{}), make(chan string, 8)
	c := &clipSink{next: make(chan string, 1), copy: func(s string) error {
		<-release
		got <- s
		return nil
	}}
	stop := make(chan struct{})
	defer close(stop)
	go c.run(stop)
	for _, s := range []string{"a", "b", "c", "last"} {
		c.offer(s)
	}
	close(release)
	for {
		select {
		case s := <-got:
			if s == "last" {
				return
			}
		case <-time.After(time.Second):
			t.Fatal("the newest text never reached the clipboard")
		}
	}
}

// Modifier keys held with a mouse button are kept, for Alt+drag and for apps.
func TestSGRMouseKeepsModifiers(t *testing.T) {
	for body, want := range map[string]int{"0;1;1M": 0, "8;1;1M": 8, "40;1;1M": 8, "16;1;1m": 16, "2;1;1M": 2} {
		if m, ok := parseSGRMouse([]byte(body)); !ok || m.MB != want {
			t.Errorf("%s: MB = %d, want %d", body, m.MB, want)
		}
	}
}

func TestReadFramesReportsByeReasonAndErrors(t *testing.T) {
	for _, c := range []struct {
		m      *protocol.Message
		reason string
		is     error
	}{
		{&protocol.Message{Type: protocol.TypeBye, Name: "why"}, "why", errDetached},
		{&protocol.Message{Type: protocol.TypeError, Name: "bad"}, "", errServer},
		{nil, "", io.EOF},
	} {
		cli, srv := net.Pipe()
		go func() {
			if c.m != nil {
				protocol.NewConn(srv).Write(*c.m)
			}
			srv.Close()
		}()
		reason, err := readFrames(protocol.NewConn(cli), io.Discard, new(atomic.Bool), func(string) {})
		if reason != c.reason || !errors.Is(err, c.is) {
			t.Errorf("readFrames = %q, %v; want %q, %v", reason, err, c.reason, c.is)
		}
	}
}
