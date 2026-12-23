package server

import (
	"testing"
	"time"
)

// Only a sustained run of small reads is slowed down, and it stays gathered
// while it lasts.
func TestReadPacer(t *testing.T) {
	now := time.Unix(100, 0)
	step := func(r *readPacer, n int, d time.Duration) time.Duration {
		now = now.Add(d)
		return r.after(n, now)
	}
	var typing, bulk, flood readPacer
	for i := 0; i < 200; i++ {
		if d := step(&typing, 20, 5*time.Millisecond); d != 0 {
			t.Fatalf("interactive output delayed by %v", d)
		}
	}
	for i := 0; i < 1000; i++ {
		if d := step(&bulk, 4096, 10*time.Microsecond); d != 0 {
			t.Fatalf("big reads delayed by %v", d)
		}
	}
	for i := 0; i < paceAfter; i++ {
		step(&flood, 80, 10*time.Microsecond)
	}
	paused := 0
	for i := 0; i < 200; i++ {
		if step(&flood, 80, time.Millisecond+100*time.Microsecond) > 0 {
			paused++
		}
	}
	if paused < 195 {
		t.Fatalf("only %d of 200 reads of a flood were paced", paused)
	}
	for i := 0; i < 10; i++ {
		step(&flood, 80, 30*time.Millisecond)
	}
	if d := step(&flood, 80, time.Millisecond); d != 0 {
		t.Fatal("still pacing after the flood ended")
	}
}

// Output right after a keystroke asks for a frame at once; output nobody is
// waiting for leaves it to the tick.
func TestEchoWakesTheBroadcaster(t *testing.T) {
	srv, ff, sess := setupSession(t)
	drain := func() bool {
		select {
		case <-srv.wake:
			return true
		default:
			return false
		}
	}
	pt := ff.byID(activePane(sess)).pt
	scr := ff.byID(activePane(sess)).scr
	pt.feed([]byte("log line"))
	waitFor(t, func() bool { return scr.consumedBytes() == "log line" }, time.Second)
	time.Sleep(5 * time.Millisecond)
	if drain() {
		t.Fatal("background output woke the broadcaster")
	}
	sess.input([]byte("a"))
	pt.feed([]byte("a"))
	waitFor(t, drain, time.Second)
}
