package vt10x

import (
	"fmt"
	"strings"
	"testing"
)

func TestRuneWidth(t *testing.T) {
	cases := []struct {
		r    rune
		want int
	}{
		{'a', 1},
		{'é', 1},
		{'™', 1},     // U+2122, not in a wide block -> conservative 1
		{0xFF71, 1},  // halfwidth katakana ｱ
		{'名', 2},     // CJK unified
		{'가', 2},     // Hangul syllable
		{'！', 2},     // U+FF01 fullwidth exclamation
		{'あ', 2},     // Hiragana
		{0x1F600, 2}, // 😀
		{0x20000, 2}, // CJK Ext B
		// Emoji outside the main emoji blocks.
		{'✅', 2}, {'❌', 2}, {'⭐', 2}, {'⚡', 2}, {'⌚', 2}, {'❓', 2},
		{'🚀', 2}, {'🟢', 2}, {'🀄', 2}, {'🆗', 2}, {'🥇', 2}, {'🪐', 2},
		// Symbols shown as text unless a variation selector follows.
		{'✓', 1}, {'✔', 1}, {'❤', 1}, {'⚠', 1}, {'→', 1}, {'─', 1}, {'█', 1},
		{0x1F5A5, 1}, // desktop computer
		{0x1F336, 1}, // hot pepper
		// Around the ends of a range.
		{0x10FF, 1}, {0x1100, 2}, {0x115F, 2}, {0x1160, 1},
		{0x2704, 1}, {0x2706, 1}, {0x3FFFD, 2}, {0x3FFFE, 1}, {0x10FFFF, 1},
	}
	for _, c := range cases {
		if got := RuneWidth(c.r); got != c.want {
			t.Errorf("RuneWidth(%#U) = %d, want %d", c.r, got, c.want)
		}
	}
}

func gridString(term Terminal, y int) []rune {
	cols, _ := term.Size()
	out := make([]rune, 0, cols)
	for x := 0; x < cols; x++ {
		out = append(out, term.Cell(x, y).Char)
	}
	return out
}

func TestWideGlyphOccupiesTwoCells(t *testing.T) {
	term := New(WithSize(10, 3))
	if _, err := term.Write([]byte("名a")); err != nil {
		t.Fatalf("write: %v", err)
	}

	lead := term.Cell(0, 0)
	if lead.Char != '名' || lead.Mode&AttrWide == 0 {
		t.Fatalf("cell(0,0) = %#U mode=%b, want '名' with AttrWide set", lead.Char, lead.Mode)
	}
	tail := term.Cell(1, 0)
	if tail.Mode&AttrWideTail == 0 {
		t.Fatalf("cell(1,0) mode=%b, want AttrWideTail set", tail.Mode)
	}
	if next := term.Cell(2, 0); next.Char != 'a' {
		t.Fatalf("cell(2,0) = %#U, want 'a' (narrow char after a wide one)", next.Char)
	}
	if x := term.Cursor().X; x != 3 {
		t.Fatalf("cursor X = %d, want 3 (2 for the wide glyph + 1 for 'a')", x)
	}
}

func TestWideGlyphWrapsAtRightMargin(t *testing.T) {
	term := New(WithSize(3, 3))
	if _, err := term.Write([]byte("aa名")); err != nil {
		t.Fatalf("write: %v", err)
	}
	// "aa" fills columns 0 and 1; the wide glyph cannot fit in the last
	// column, so it wraps to row 1.
	if got := gridString(term, 0); got[0] != 'a' || got[1] != 'a' {
		t.Fatalf("row 0 = %q, want it to start \"aa\"", string(got))
	}
	if lead := term.Cell(0, 1); lead.Char != '名' || lead.Mode&AttrWide == 0 {
		t.Fatalf("cell(0,1) = %#U, want the wrapped wide glyph", lead.Char)
	}
	if y := term.Cursor().Y; y != 1 {
		t.Fatalf("cursor Y = %d, want 1 after the wrap", y)
	}
}

func TestNarrowRunesUnaffected(t *testing.T) {
	term := New(WithSize(10, 3))
	if _, err := term.Write([]byte("abc")); err != nil {
		t.Fatalf("write: %v", err)
	}
	for x := 0; x < 3; x++ {
		if term.Cell(x, 0).Mode&(AttrWide|AttrWideTail) != 0 {
			t.Fatalf("cell(%d,0) picked up a wide flag on a narrow run", x)
		}
	}
	if x := term.Cursor().X; x != 3 {
		t.Fatalf("cursor X = %d, want 3", x)
	}
}

func TestWideRangesAreSortedAndDisjoint(t *testing.T) {
	// RuneWidth binary-searches the table.
	last := rune(-1)
	for _, w := range wideRanges {
		if w.lo <= last || w.hi < w.lo {
			t.Fatalf("range %#x-%#x is out of order after %#x", w.lo, w.hi, last)
		}
		last = w.hi
	}
}

// An app scrolls a table row up by drawing it again one line above and blanking
// only the cells that held text, counting two columns for the emoji. Counting
// one here left the first letter of every word behind.
func TestEmojiRowLeavesNoGhostLetters(t *testing.T) {
	const text = "| ✅ Sí  | Cada perfil tiene su modelo |"
	term := New(WithSize(50, 4))
	var out strings.Builder
	out.WriteString("\x1b[3;1H" + text + "\x1b[2;1H" + text)
	col := 1
	for _, r := range text {
		w := 1
		if r == '✅' {
			w = 2
		}
		if r != ' ' {
			fmt.Fprintf(&out, "\x1b[3;%dH%s", col, strings.Repeat(" ", w))
		}
		col += w
	}
	if _, err := term.Write([]byte(out.String())); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := strings.TrimSpace(string(gridString(term, 2))); got != "" {
		t.Errorf("the blanked row still shows %q", got)
	}
	if got := term.Cell(col-2, 1).Char; got != '|' {
		t.Errorf("cell(%d,1) = %#U, want the closing '|'", col-2, got)
	}
}
