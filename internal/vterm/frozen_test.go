package vterm

import (
	"fmt"
	"strings"
	"testing"
)

func frozenRow(f *Frozen, offset, cols, rows, y int) string {
	var s Snapshot
	f.ViewInto(&s, offset, cols, rows)
	var b strings.Builder
	for x := 0; x < s.Cols; x++ {
		b.WriteRune(s.At(x, y).Ch)
	}
	return strings.TrimRight(b.String(), " ")
}

// A frozen view keeps showing the lines it was taken from even after the ring
// has evicted and overwritten every one of them.
func TestFrozenSurvivesRingEviction(t *testing.T) {
	term := New(20, 4, nil)
	term.SetHistoryLimit(10)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(term, "old%02d\r\n", i)
	}
	f := term.Freeze()
	if f.HistoryLen() != 10 {
		t.Fatalf("frozen history = %d, want 10", f.HistoryLen())
	}
	var before []string
	for y := 0; y < 14; y++ {
		before = append(before, frozenRow(f, 0, 20, 14, y))
	}
	if before[0] != "old17" {
		t.Fatalf("oldest frozen line = %q, want old17", before[0])
	}
	for i := 0; i < 100; i++ {
		fmt.Fprintf(term, "NEW%02d\r\n", i)
	}
	for y, want := range before {
		if got := frozenRow(f, 0, 20, 14, y); got != want {
			t.Fatalf("row %d changed from %q to %q after more output", y, want, got)
		}
	}
}

// Freezing must not make the live ring allocate for good: once every shared row
// has been evicted, scrolling is allocation-free again.
func TestRingReusesRowsAgainAfterFreeze(t *testing.T) {
	term := New(20, 4, nil)
	term.SetHistoryLimit(10)
	line := []byte("a log line\r\n")
	for i := 0; i < 30; i++ {
		term.Write(line)
	}
	_ = term.Freeze()
	for i := 0; i < 12; i++ {
		term.Write(line)
	}
	if n := testing.AllocsPerRun(50, func() { term.Write(line) }); n > 0 {
		t.Fatalf("%v allocs per scrolled line after the frozen rows were evicted, want 0", n)
	}
}

// Shrinking the history keeps the rows a frozen view still uses untouched.
func TestFrozenSurvivesHistoryLimitChange(t *testing.T) {
	term := New(20, 4, nil)
	term.SetHistoryLimit(10)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(term, "old%02d\r\n", i)
	}
	f := term.Freeze()
	term.SetHistoryLimit(5)
	for i := 0; i < 20; i++ {
		fmt.Fprintf(term, "NEW%02d\r\n", i)
	}
	if got := frozenRow(f, 10, 20, 4, 0); got != "old17" {
		t.Fatalf("oldest frozen line = %q, want old17", got)
	}
	if got := frozenRow(f, 0, 20, 5, 0); got != "old26" {
		t.Fatalf("newest frozen history line = %q, want old26", got)
	}
}
