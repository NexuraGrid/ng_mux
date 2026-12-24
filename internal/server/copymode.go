package server

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/MauricioJC3/ng_mux/internal/render"
	"github.com/MauricioJC3/ng_mux/internal/vt10x"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// copyState is a pane's scrollback/selection mode. While it is non-nil the
// pane shows view, a picture of its scrollback and screen taken on entering:
// the child keeps running and printing, but nothing the user is reading moves.
//
// Entered with the copy-mode command, keys drive the scroller:
//
//	arrows / PageUp / PageDown   move the copy cursor; at an edge, scroll
//	Home / End                   jump to the start / end of the row
//	g / G                        jump to oldest / newest
//	Space                        start (or restart) a selection at the cursor
//	Enter, y or Ctrl-C           copy the selection and exit (exit if none)
//	Esc or q                     exit without copying
//
// Entered with the mouse (see mouse), Esc still exits and Ctrl-C copies while
// there is a selection; scrolled back, so do PageUp / PageDown and q. Any other
// key goes back to the live screen and on to the child, as in a plain terminal.
type copyState struct {
	view   *vterm.Frozen
	offset int // lines between the bottom of the viewport and the bottom of view
	rows   int // viewport size
	cols   int

	// mouse marks a mode the user got into with the wheel or by dragging a
	// selection. They may not even know they are in a mode, so typing must
	// never be swallowed.
	mouse bool

	cx, cy int // copy cursor, in viewport coordinates

	hasSel bool
	ax     int // selection anchor column
	aLine  int // selection anchor line in view, so it stays on its text
}

func newCopyState(view *vterm.Frozen, cols, rows int) *copyState {
	return &copyState{view: view, rows: rows, cols: cols, cx: 0, cy: rows - 1}
}

// copyAction is what a key means for the mode it was typed in.
type copyAction int

const (
	copyStay copyAction = iota // handled; still in copy-mode
	copyExit                   // leave copy-mode
	copyYank                   // copy the selection, then leave (see keepAfterYank)
	copyPass                   // leave copy-mode and give the key to the child
)

// maxOffset is offset with the oldest line at the top of the viewport.
func (c *copyState) maxOffset() int { return max(0, c.view.Lines()-c.rows) }

// scroll moves the viewport by lines (positive is back in time).
func (c *copyState) scroll(lines int) {
	c.offset = max(0, min(c.offset+lines, c.maxOffset()))
}

func (c *copyState) resize(cols, rows int) {
	c.cols, c.rows = cols, rows
	c.cx = min(c.cx, max(0, cols-1))
	c.cy = min(c.cy, max(0, rows-1))
	c.scroll(0)
}

// lineAt converts viewport row y to a line number in view.
func (c *copyState) lineAt(y int) int { return c.view.Lines() - c.offset - c.rows + y }

// rowOf is lineAt's inverse: the viewport row showing line n, which is outside
// [0, rows) when that line is scrolled out of sight.
func (c *copyState) rowOf(n int) int { return n - c.lineAt(0) }

// setAnchor starts a selection at viewport cell (x, y).
func (c *copyState) setAnchor(x, y int) {
	c.hasSel = true
	c.ax, c.aLine = x, c.lineAt(y)
}

// selection returns the render selection for the current viewport, or nil.
func (c *copyState) selection() *render.Selection {
	if !c.hasSel {
		return nil
	}
	ax, ay := c.ax, c.rowOf(c.aLine)
	// An anchor scrolled out of view: the selection runs to the edge of the
	// viewport on that side.
	switch {
	case ay < 0:
		ax, ay = 0, 0
	case ay >= c.rows:
		ax, ay = c.cols-1, c.rows-1
	}
	return &render.Selection{X0: ax, Y0: ay, X1: c.cx, Y1: c.cy}
}

// selectedText is the selection, anchor to cursor, both ends included. The
// anchor may be scrolled out of sight.
func (c *copyState) selectedText() string {
	if !c.hasSel {
		return ""
	}
	return extractText(c.view, c.ax, c.aLine, c.cx, c.lineAt(c.cy))
}

func (c *copyState) cursor() *[2]int { return &[2]int{c.cx, c.cy} }

// label is the badge drawn over the pane's corner.
func (c *copyState) label() string {
	if c.mouse {
		if c.offset == 0 {
			return " PAUSED "
		}
		return fmt.Sprintf(" SCROLL -%d ", c.offset)
	}
	top := c.maxOffset()
	return fmt.Sprintf(" COPY %d/%d ", top-c.offset, top)
}

// keepAfterYank drops the selection that was just copied and reports whether
// the mode goes on: someone reading back with the wheel stays where they were.
func (c *copyState) keepAfterYank() bool {
	c.hasSel = false
	return c.mouse && c.offset > 0
}

// key applies one key (see nextKey) and says what becomes of the mode.
func (c *copyState) key(k []byte) copyAction {
	if c.mouse {
		switch key := string(k); {
		case key == "\x1b", key == "\x03" && c.hasSel:
		case c.offset > 0 && (key == "q" || key == "Q" || key == "\x1b[5~" || key == "\x1b[6~"):
		default:
			return copyPass
		}
	}
	switch string(k) {
	case "\x1b", "q", "Q":
		return copyExit
	case "\r", "\n", "y", "\x03":
		if c.hasSel {
			return copyYank
		}
		return copyExit
	case "\x1b[5~": // PageUp
		c.scroll(c.rows)
		return copyStay
	case "\x1b[6~": // PageDown
		c.scroll(-c.rows)
		if c.mouse && c.offset == 0 && !c.hasSel {
			return copyExit
		}
		return copyStay
	case string(pasteStart):
		return copyPass // a paste is for the child, never copy-mode keys
	case "g":
		c.offset, c.cy = c.maxOffset(), 0
	case "G":
		c.offset, c.cy = 0, c.rows-1
	case " ":
		c.setAnchor(c.cx, c.cy)
	case "\x1b[A":
		c.moveVertical(-1)
	case "\x1b[B":
		c.moveVertical(+1)
	case "\x1b[C":
		c.cx = min(c.cx+1, c.cols-1)
	case "\x1b[D":
		c.cx = max(c.cx-1, 0)
	case "\x1b[H", "\x1b[1~":
		c.cx = 0
	case "\x1b[F", "\x1b[4~":
		c.cx = c.cols - 1
	}
	return copyStay
}

func (c *copyState) moveVertical(dir int) {
	if ny := c.cy + dir; ny >= 0 && ny < c.rows {
		c.cy = ny
		return
	}
	c.scroll(-dir)
}

// nextKey returns the first key in data: a whole CSI sequence, ESC plus one
// character (an Alt key), an SS3 sequence, or a single byte. Clients batch what is typed
// fast, so one input message can hold several.
func nextKey(data []byte) []byte {
	if len(data) < 2 || data[0] != 0x1b {
		return data[:min(1, len(data))]
	}
	if data[1] == 'O' {
		return data[:min(3, len(data))]
	}
	if data[1] != '[' {
		return data[:2]
	}
	for i := 2; i < len(data); i++ {
		if data[i] >= 0x40 && data[i] <= 0x7e {
			return data[:i+1]
		}
	}
	return data
}

// extractText builds the text from cell (ax, al) to cell (bx, bl) of view, both
// included, in either order. Trailing blanks are dropped, and a line the
// terminal wrapped is joined back into one.
func extractText(view *vterm.Frozen, ax, al, bx, bl int) string {
	if al > bl || (al == bl && ax > bx) {
		ax, al, bx, bl = bx, bl, ax, al
	}
	if al < 0 {
		ax, al = 0, 0
	}
	var out strings.Builder
	var line bytes.Buffer
	for n := al; n <= bl; n++ {
		cells := view.Line(n)
		wraps := len(cells) > 0 && cells[len(cells)-1].Wrap
		x0, x1 := 0, len(cells)-1
		if n == al {
			x0 = ax
		}
		if n == bl {
			x1 = min(x1, bx)
		}
		line.Reset()
		for x := x0; x <= x1; x++ {
			switch c := cells[x]; {
			case c.Ch == vt10x.Placeholder:
				line.WriteByte(' ') // a piece of an image, not text
			case c.Ch != 0:
				line.WriteRune(c.Ch)
				for _, m := range c.Marks.Runes(nil) {
					line.WriteRune(m)
				}
			case c.Width != 0:
				line.WriteByte(' ')
			} // else: the spacer after a double-width character
		}
		if n < bl && wraps {
			out.Write(line.Bytes())
			continue
		}
		out.Write(bytes.TrimRight(line.Bytes(), " "))
		if n < bl {
			out.WriteByte('\n')
		}
	}
	return out.String()
}
