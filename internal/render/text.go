package render

import (
	"bytes"
	"unicode"

	"github.com/MauricioJC3/ng_mux/internal/vt10x"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// Text is the last limit lines of a pane's scrollback and screen, without the
// blank ones below the text, as output that shows the same in another terminal.
// It holds only characters, colours and line breaks.
func Text(view *vterm.Frozen, limit int) []byte {
	end := view.Lines()
	for end > 0 && len(trimBlank(view.Line(end-1))) == 0 {
		end--
	}
	var b bytes.Buffer
	plain := Cell{FG: vterm.ColorDefault, BG: vterm.ColorDefault}
	style := plain
	for i := max(0, end-limit); i < end; i++ {
		line := view.Line(i)
		// A line that goes on below keeps its full width, and the terminal
		// breaks it again.
		wraps := len(line) > 0 && line[len(line)-1].Wrap && i+1 < end
		if !wraps {
			line = trimBlank(line)
		}
		for _, c := range line {
			if c.Width == 0 {
				continue // the second half of a wide character
			}
			if c.FG != style.FG || c.BG != style.BG || c.Attr != style.Attr {
				style = Cell{FG: c.FG, BG: c.BG, Attr: c.Attr}
				writeSGR(&b, style)
			}
			if c.Ch == vt10x.Placeholder {
				c.Ch, c.Marks = ' ', 0 // of an image that will be gone
			}
			if unicode.IsControl(c.Ch) {
				c.Ch = ' '
			}
			b.WriteRune(c.Ch)
			for _, m := range c.Marks.Runes(nil) {
				b.WriteRune(m)
			}
		}
		if !wraps {
			if style.BG != vterm.ColorDefault || style.Attr != 0 {
				b.WriteString("\x1b[0m") // or the next line could start coloured
				style = plain
			}
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\x1b[0m")
	return b.Bytes()
}

// trimBlank is line without the plain blanks at its end.
func trimBlank(line []vterm.Cell) []vterm.Cell {
	n := len(line)
	for n > 0 {
		c := line[n-1]
		if c.Ch != ' ' && c.Ch != 0 || c.Width == 0 || c.Marks != 0 || c.BG != vterm.ColorDefault ||
			c.Attr&(vterm.AttrReverse|vterm.AttrUnderline|vterm.AttrStrike) != 0 {
			break
		}
		n--
	}
	return line[:n]
}
