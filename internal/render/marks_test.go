package render

import (
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

func frameOf(text string) *Frame {
	term := vterm.New(10, 1, nil)
	term.Write([]byte(text))
	s := term.Snapshot()
	f := NewFrame(10, 1)
	for i, c := range s.Cells {
		f.Cells[i] = Cell{Ch: c.Ch, FG: c.FG, BG: c.BG, Attr: c.Attr, Width: c.Width, Marks: c.Marks}
	}
	return f
}

// Marks are painted right after their character, and a cell where only they
// changed is painted again.
func TestPaintMarks(t *testing.T) {
	const ph = "\U0010EEEE"
	got := string(Paint(frameOf(""), frameOf(ph+"\u0305\u0305"+ph+"\u0305\u030d")))
	if !strings.Contains(got, ph+"\u0305\u0305"+ph+"\u0305\u030d") {
		t.Errorf("placeholders painted as %q", got)
	}
	got = string(Paint(frameOf("aeb"), frameOf("ae\u0301b")))
	if !strings.Contains(got, "\x1b[1;2H") || !strings.Contains(got, "e\u0301") {
		t.Errorf("changed mark painted as %q", got)
	}
	// Terminals may give the character before U+FE0F two columns: the next one
	// is placed explicitly.
	got = string(Paint(frameOf(""), frameOf("❤\ufe0fx")))
	if !strings.Contains(got, "❤\ufe0f\x1b[1;2Hx") {
		t.Errorf("variation selector painted as %q", got)
	}
}
