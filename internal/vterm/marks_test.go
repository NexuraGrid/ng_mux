package vterm

import (
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/vt10x"
)

const placeholder = "\U0010EEEE"

// A combining mark belongs to the cell before it and takes no column.
func TestCombiningMarksShareTheCell(t *testing.T) {
	tests := []struct {
		name, in string
		x        int
		ch       rune
		marks    string
		curX     int
	}{
		{"accent", "e\u0301x", 0, 'e', "\u0301", 2},
		{"placeholder", placeholder + "\u0305\u030d\u030e" + "x", 0, vt10x.Placeholder, "\u0305\u030d\u030e", 2},
		{"astral mark", placeholder + "\U0001D185", 0, vt10x.Placeholder, "\U0001D185", 1},
		{"after a wide glyph", "世\u0301x", 0, '世', "\u0301", 3},
		{"at the right margin", "abcde\u0301", 4, 'e', "\u0301", 4},
		{"wide at the right margin", "abc世\u0301", 3, '世', "\u0301", 3},
		{"more than fit are dropped", "a\u0301\u0302\u0303\u0304", 0, 'a', "\u0301\u0302\u0303", 1},
		{"nothing before it", "\u0301x", 0, 'x', "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			term := New(5, 2, nil)
			term.Write([]byte(tt.in))
			s := term.Snapshot()
			c := s.At(tt.x, 0)
			if c.Ch != tt.ch || string(c.Marks.Runes(nil)) != tt.marks {
				t.Errorf("cell = %q + %q, want %q + %q", c.Ch, string(c.Marks.Runes(nil)), tt.ch, tt.marks)
			}
			if s.CurX != tt.curX || s.CurY != 0 {
				t.Errorf("cursor = %d,%d, want %d,0", s.CurX, s.CurY, tt.curX)
			}
		})
	}
}

// Overwriting a cell drops its marks, and scrollback keeps each cell's own.
func TestMarksOverwriteAndScrollback(t *testing.T) {
	term := New(5, 2, nil)
	term.Write([]byte("e\u0301\rx"))
	if c := term.Snapshot().Cells[0]; c.Ch != 'x' || c.Marks != 0 {
		t.Fatalf("overwritten cell = %+v", c)
	}
	term = New(5, 2, nil)
	term.Write([]byte("ae\u0301b\r\n\r\n\r\n"))
	row := term.Freeze().Line(0)
	if len(row) != 3 || row[0].Marks != 0 || string(row[1].Marks.Runes(nil)) != "\u0301" || row[2].Marks != 0 {
		t.Fatalf("history row = %+v", row)
	}
}

// SGR 58 (underline color) must not leak its arguments as other attributes.
func TestUnderlineColorArgumentsAreSkipped(t *testing.T) {
	term := New(5, 1, nil)
	term.Write([]byte("\x1b[38;5;42;58;5;7mx\x1b[0;58;2;1;2;3;4my"))
	s := term.Snapshot()
	if c := s.At(0, 0); c.FG != 42 || c.Attr != 0 {
		t.Errorf("indexed: %+v", c)
	}
	if c := s.At(1, 0); c.Attr != AttrUnderline {
		t.Errorf("rgb: %+v", c)
	}
}
