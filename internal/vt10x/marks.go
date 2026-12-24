package vt10x

import "unicode"

// Placeholder is the character of a kitty graphics unicode placeholder: a
// text cell that shows one cell of an image. Its combining marks say which.
const Placeholder = '\U0010EEEE'

// Marks are the combining marks drawn over a cell's character, packed 21 bits
// each, first mark lowest. Three fit, which is what a Placeholder needs. Packed
// this way a cell stays comparable, free of pointers and never allocates.
type Marks uint64

const (
	markBits = 21
	maxMarks = 3
)

// add returns m with r appended, or m itself when it is full.
func (m Marks) add(r rune) Marks {
	for i := 0; i < maxMarks; i++ {
		if m>>(i*markBits) == 0 {
			return m | Marks(r)<<(i*markBits)
		}
	}
	return m
}

// Runes appends the marks to dst, in order.
func (m Marks) Runes(dst []rune) []rune {
	for ; m != 0; m >>= markBits {
		dst = append(dst, rune(m&(1<<markBits-1)))
	}
	return dst
}

// isMark reports whether r is drawn over the character before it instead of
// taking a column of its own.
func isMark(r rune) bool {
	return r >= 0x300 && unicode.In(r, unicode.Mn, unicode.Me)
}

// putMark adds the combining mark c to the last character printed before the
// cursor. With none on this row there is nothing to draw it over, so it is
// dropped.
func (t *State) putMark(c rune) {
	x, y := t.cur.X, t.cur.Y
	if t.cur.State&cursorWrapNext == 0 { // else the cursor is still on it
		x--
	}
	if x >= 0 && t.lines[y][x].Mode&AttrWideTail != 0 {
		x--
	}
	if x < 0 {
		return
	}
	g := &t.lines[y][x]
	g.Marks = g.Marks.add(c)
	t.changed |= ChangedScreen
	t.dirty[y] = true
}
