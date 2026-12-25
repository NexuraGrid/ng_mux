package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

func copyStateOf(vt *vterm.Term, cols, rows int) *copyState {
	return newCopyState(vt.Freeze(), cols, rows)
}

// wheelUp scrolls the active pane back n notches with the mouse.
func wheelUp(sess *session, n int) {
	r := activeRect(sess)
	for i := 0; i < n; i++ {
		sess.mouse(protocol.MouseWheelUp, r.X, r.Y, 0)
	}
}

func TestWheelDownToBottomExitsCopyMode(t *testing.T) {
	_, ff, sess := setupSession(t)
	id := activePane(sess)
	ff.byID(id).scr.setHistoryLen(20)
	rect := activeRect(sess)

	wheelUp(sess, 2)
	sess.mouse(protocol.MouseWheelDown, rect.X, rect.Y, 0)
	if !paneCopyActive(sess, id) {
		t.Fatal("one notch above the bottom should still be scrolled back")
	}
	sess.mouse(protocol.MouseWheelDown, rect.X, rect.Y, 0)
	if paneCopyActive(sess, id) {
		t.Fatal("should have gone live once scrolled to the bottom")
	}
}

// With nothing above the screen a wheel-up must not pause it.
func TestWheelUpWithoutHistoryStaysLive(t *testing.T) {
	_, _, sess := setupSession(t)
	wheelUp(sess, 1)
	if paneCopyActive(sess, activePane(sess)) {
		t.Fatal("wheel-up with no scrollback paused the pane")
	}
}

// Keys typed after scrolling back with the wheel reach the child and return to
// the live screen, whole, instead of vanishing into copy-mode.
func TestTypingWhileScrolledBackReachesTheChild(t *testing.T) {
	for _, in := range []string{"ls -g\r", "\r", "\x1b[A", " ", "\x03", "\x1b[200~a q b\x1b[201~"} {
		t.Run(fmt.Sprintf("%q", in), func(t *testing.T) {
			_, ff, sess := setupSession(t)
			id := activePane(sess)
			ff.byID(id).scr.setHistoryLen(20)
			wheelUp(sess, 1)

			sess.input([]byte(in))
			if paneCopyActive(sess, id) {
				t.Fatal("still scrolled back after typing")
			}
			want := strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(in)
			if got := ff.byID(id).pt.sentToChild(); got != want {
				t.Fatalf("child got %q, want %q", got, want)
			}
		})
	}
}

// Esc, q and the page keys act on the scrolled-back view and never leak.
func TestScrollKeysWhileScrolledBack(t *testing.T) {
	_, ff, sess := setupSession(t)
	id := activePane(sess)
	ff.byID(id).scr.setHistoryLen(200)
	for _, exit := range []string{"\x1b", "q"} {
		wheelUp(sess, 1)
		sess.input([]byte("\x1b[5~"))
		if !paneCopyActive(sess, id) {
			t.Fatal("PageUp left the scrolled-back view")
		}
		sess.input([]byte(exit))
		if paneCopyActive(sess, id) {
			t.Fatalf("%q did not go back to the live screen", exit)
		}
	}
	if got := ff.byID(id).pt.sentToChild(); got != "" {
		t.Fatalf("child got %q, want nothing", got)
	}
}

// Ctrl-C with a selection copies; it must not interrupt the worker. Once the
// selection is gone it is an ordinary Ctrl-C again.
func TestCtrlCWithSelectionCopiesInsteadOfInterrupting(t *testing.T) {
	_, ff, sess := setupSession(t)
	id := activePane(sess)
	ff.byID(id).scr.fillCh = 'x'
	r := activeRect(sess)
	var ms mouseState
	sess.mouseAs(&ms, protocol.MousePress, r.X, r.Y, 0)
	sess.mouseAs(&ms, protocol.MouseDrag, r.X+3, r.Y, 0)
	sess.mouseAs(&ms, protocol.MouseRelease, r.X+3, r.Y, 0)

	if _, yank := sess.input([]byte{3}); yank != "xxxx" {
		t.Fatalf("Ctrl-C copied %q, want xxxx", yank)
	}
	if got := ff.byID(id).pt.sentToChild(); got != "" {
		t.Fatalf("Ctrl-C reached the child: %q", got)
	}
	sess.input([]byte{3})
	if got := ff.byID(id).pt.sentToChild(); got != "\x03" {
		t.Fatalf("second Ctrl-C: child got %q, want ^C", got)
	}
}

// In the copy-mode command's mode, a batch of keys is applied one by one and
// what follows the key that ends it goes to the child.
func TestCopyModeAppliesBatchedKeys(t *testing.T) {
	srv, ff, sess := setupSession(t)
	id := activePane(sess)
	ff.byID(id).scr.fillCh = 'x'
	exec(t, srv, "copy-mode")
	_, yank := sess.input([]byte(" \x1b[C\x1b[Cyls"))
	if yank != "xxx" {
		t.Fatalf("yank = %q, want xxx", yank)
	}
	if got := ff.byID(id).pt.sentToChild(); got != "ls" {
		t.Fatalf("child got %q, want ls", got)
	}
}

// realPaneSession is a session whose one pane has the real emulator.
func realPaneSession(t *testing.T, history int) (*session, *vterm.Term) {
	t.Helper()
	ff := &fakeFleet{}
	var vt *vterm.Term
	srv, _ := newTestServerWith(t, func(o *sessionOpts) {
		o.newPane = func(id layout.PaneID, cols, rows int, shell []string, dir string, hist int) (*pane, error) {
			p, err := ff.factory()(id, cols, rows, shell, dir, hist)
			vt = vterm.New(cols, rows, nil)
			vt.SetHistoryLimit(history)
			p.vt = vt
			return p, err
		}
	})
	sess, err := srv.getOrCreateSession("0")
	if err != nil {
		t.Fatal(err)
	}
	return sess, vt
}

func frameText(sess *session, rows int) string {
	f := sess.frame()
	var b strings.Builder
	for y := 0; y < rows; y++ {
		for x := 0; x < f.Cols; x++ {
			if c := f.Cells[y*f.Cols+x].Ch; c != 0 {
				b.WriteRune(c)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Reading logs while a worker floods the pane: what is on screen stays put even
// after the worker printed many times the history limit, and it costs no
// repaints.
func TestScrolledViewSteadyWhileWorkerFloods(t *testing.T) {
	sess, vt := realPaneSession(t, 50)
	for i := 0; i < 200; i++ {
		fmt.Fprintf(vt, "before %d\r\n", i)
	}
	wheelUp(sess, 5)
	before := frameText(sess, 20)
	if !strings.Contains(before, "before 170") {
		t.Fatalf("setup: not showing the scrollback:\n%s", before)
	}

	for i := 0; i < 5000; i++ {
		fmt.Fprintf(vt, "flood %d\r\n", i)
	}
	if sess.dirty() {
		t.Error("output behind a scrolled-back view asks for repaints")
	}
	if after := frameText(sess, 20); after != before {
		t.Fatalf("the view moved while reading:\n%s\nbefore:\n%s", after, before)
	}

	sess.input([]byte("q"))
	if got := frameText(sess, 23); !strings.Contains(got, "flood 4999") {
		t.Fatalf("leaving did not show the live screen:\n%s", got)
	}
}

func TestSelectedTextWithoutScrollback(t *testing.T) {
	vt := vterm.New(20, 6, nil)
	vt.Write([]byte("hello\r\nworld\r\n"))
	c := copyStateOf(vt, 20, 6)
	c.setAnchor(0, 0)
	c.cx, c.cy = 4, 1
	if got, want := c.selectedText(), "hello\nworld"; got != want {
		t.Fatalf("selectedText = %q, want %q", got, want)
	}
}

func TestSelectedTextWithShortScrollback(t *testing.T) {
	vt := vterm.New(20, 6, nil)
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(vt, "line%02d\r\n", i)
	}
	c := copyStateOf(vt, 20, 6)
	c.setAnchor(0, 0)
	c.cx, c.cy = 5, 0
	if got, want := c.selectedText(), "line03"; got != want {
		t.Fatalf("selectedText = %q, want %q", got, want)
	}
}

// A long line the terminal wrapped is copied as the one line it is, on screen
// and in the scrollback; wide characters bring no extra spaces.
func TestSelectedTextJoinsWrappedLines(t *testing.T) {
	const url = "https://example.com/a/very/long/path?x=1"
	for _, after := range []string{"", strings.Repeat("\r\n", 12)} {
		vt := vterm.New(16, 6, nil)
		vt.Write([]byte(url + "\r\n日本 ok\r\n" + after))
		c := copyStateOf(vt, 16, 6)
		c.offset = c.maxOffset()
		c.setAnchor(0, 0)
		c.cx, c.cy = 15, 3
		if got, want := c.selectedText(), url+"\n日本 ok"; got != want {
			t.Fatalf("selectedText = %q, want %q", got, want)
		}
	}
}

func TestDoubleClickCopiesWordTripleClickLine(t *testing.T) {
	sess, vt := realPaneSession(t, 50)
	vt.Write([]byte(`open "/var/log/app-1.log" now`))
	var ms mouseState
	click := func(x int) string {
		sess.mouseAs(&ms, protocol.MousePress, x, 0, 0)
		_, y := sess.mouseAs(&ms, protocol.MouseRelease, x, 0, 0)
		return y
	}
	if got := click(10); got != "" {
		t.Fatalf("single click copied %q", got)
	}
	if got := click(10); got != "/var/log/app-1.log" {
		t.Fatalf("double click copied %q", got)
	}
	if got := click(10); got != `open "/var/log/app-1.log" now` {
		t.Fatalf("triple click copied %q", got)
	}
	click(2)
	ms.clickAt = ms.clickAt.Add(-doubleClickTime * 2)
	if got := click(2); got != "" {
		t.Fatalf("two slow clicks copied %q", got)
	}
}

// Alt+drag selects over an app that takes the mouse, and none of the gesture
// reaches the app.
func TestAltDragSelectsOverMouseApp(t *testing.T) {
	_, ff, sess := setupSession(t)
	id := activePane(sess)
	ff.byID(id).scr.fillCh = 'v'
	ff.byID(id).scr.setInputModes(vterm.InputModes{MouseMotion: true, MouseSGR: true, AltScreen: true})
	r := activeRect(sess)
	var ms mouseState
	sess.mouseAs(&ms, protocol.MousePress, r.X, r.Y, mouseAlt)
	sess.mouseAs(&ms, protocol.MouseDrag, r.X+4, r.Y, mouseAlt)
	_, yank := sess.mouseAs(&ms, protocol.MouseRelease, r.X+4, r.Y, mouseAlt)
	if yank != "vvvvv" {
		t.Fatalf("yank = %q, want vvvvv", yank)
	}
	if got := ff.byID(id).pt.sentToChild(); got != "" {
		t.Fatalf("the app got %q", got)
	}
}

// Moving on to another pane releases a finished selection, so the first pane's
// output does not stay paused.
func TestClickOnAnotherPaneResumesTheSelectedOne(t *testing.T) {
	srv, ff, sess := setupSession(t)
	left, right := splitLeftRight(t, srv, ff, sess)
	lr, rr := rectOfID(sess, left), rectOfID(sess, right)
	var ms mouseState
	sess.mouseAs(&ms, protocol.MousePress, lr.X, lr.Y, 0)
	sess.mouseAs(&ms, protocol.MouseDrag, lr.X+3, lr.Y, 0)
	sess.mouseAs(&ms, protocol.MouseRelease, lr.X+3, lr.Y, 0)
	sess.mouseAs(&ms, protocol.MousePress, rr.X, rr.Y, 0)
	if paneCopyActive(sess, left) {
		t.Fatal("the first pane is still paused")
	}
}

// Copies and failed commands are reported on the status bar, then wiped.
func TestStatusMessageShowsAndExpires(t *testing.T) {
	_, ff, sess := setupSession(t)
	ff.byID(activePane(sess)).scr.fillCh = 'x'
	r := activeRect(sess)
	var ms mouseState
	sess.mouseAs(&ms, protocol.MousePress, r.X, r.Y, 0)
	sess.mouseAs(&ms, protocol.MouseDrag, r.X+3, r.Y, 0)
	sess.mouseAs(&ms, protocol.MouseRelease, r.X+3, r.Y, 0)
	if got := frameText(sess, 24); !strings.Contains(got, "copied 4 characters") {
		t.Fatalf("no copy message on screen:\n%s", got)
	}
	sess.mu.Lock()
	sess.messageUntil = sess.messageUntil.Add(-messageTime)
	sess.mu.Unlock()
	if !sess.dirty() {
		t.Fatal("an expired message should ask for one repaint")
	}
	if got := frameText(sess, 24); strings.Contains(got, "copied") {
		t.Fatal("the message is still on screen after it expired")
	}
	if sess.dirty() {
		t.Fatal("still dirty after the message was wiped")
	}
}

// A finished selection must not eat what is typed next: only Ctrl-C (copy) and
// Esc (dismiss) are for it, everything else reaches the child whole.
func TestTypingAfterMouseCopyReachesTheChild(t *testing.T) {
	for in, want := range map[string]string{
		"yarn install\r": "yarn install\r", "\r": "\r", "\n": "\n", "q": "q", "Q": "Q",
		"\x1b[5~": "\x1b[5~", "\x1b[6~": "\x1b[6~", "\x1b": "", "\x03": "",
	} {
		_, ff, sess := setupSession(t)
		id := activePane(sess)
		ff.byID(id).scr.fillCh = 'x'
		ff.byID(id).scr.setHistoryLen(50)
		r := activeRect(sess)
		var ms mouseState
		sess.mouseAs(&ms, protocol.MousePress, r.X, r.Y, 0)
		sess.mouseAs(&ms, protocol.MouseDrag, r.X+3, r.Y, 0)
		sess.mouseAs(&ms, protocol.MouseRelease, r.X+3, r.Y, 0)
		sess.input([]byte(in))
		if got := ff.byID(id).pt.sentToChild(); got != want {
			t.Errorf("typed %q: child got %q, want %q", in, got, want)
		}
		if paneCopyActive(sess, id) {
			t.Errorf("typed %q: the pane is still paused", in)
		}
	}
}

// Gestures that select nothing (double or triple click on a blank spot, a drag
// over blanks) leave the pane live.
func TestSelectingBlanksDoesNotPauseThePane(t *testing.T) {
	sess, vt := realPaneSession(t, 50)
	vt.Write([]byte("word"))
	id := activePane(sess)
	var ms mouseState
	for i := 1; i <= 3; i++ {
		sess.mouseAs(&ms, protocol.MousePress, 20, 3, 0)
		sess.mouseAs(&ms, protocol.MouseRelease, 20, 3, 0)
		if paneCopyActive(sess, id) {
			t.Fatalf("click %d on a blank spot paused the pane", i)
		}
	}
	sess.mouseAs(&ms, protocol.MousePress, 30, 5, 0)
	sess.mouseAs(&ms, protocol.MouseDrag, 40, 6, 0)
	if _, yank := sess.mouseAs(&ms, protocol.MouseRelease, 40, 5, 0); yank != "" || paneCopyActive(sess, id) {
		t.Fatalf("a drag over blanks copied %q, paused=%v", yank, paneCopyActive(sess, id))
	}
}

// Copied text keeps combining marks and leaves out image cells.
func TestExtractTextMarks(t *testing.T) {
	term := vterm.New(20, 1, nil)
	term.Write([]byte("cafe\u0301 \U0010EEEE\u0305\u0305 ok"))
	if got, want := extractText(term.Freeze(), 0, 0, 19, 0), "cafe\u0301   ok"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}
