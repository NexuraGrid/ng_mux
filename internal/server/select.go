package server

import (
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// Mouse button codes carry the modifier keys held with the button, as in the
// xterm mouse protocol.
const (
	mouseButtonMask = 3
	mouseAlt        = 8
)

// doubleClickTime is the longest gap between two presses on the same cell that
// still counts as a double (or triple) click.
const doubleClickTime = 400 * time.Millisecond

// startSelect handles a left press that may begin a selection in pane p at its
// local cell (lx, ly). A single press shows nothing until the pointer moves; a
// double click selects the word under it and a triple click the whole row. It
// drops the selection a previous gesture left, and reports whether the screen
// changed. Caller holds mu.
func (s *session) startSelect(ms *mouseState, w *window, p *pane, cols, content, lx, ly int) (changed bool) {
	if p.copy != nil && p.copy.hasSel {
		p.copy.hasSel = false
		if p.copy.mouse && p.copy.offset == 0 {
			p.copy = nil // only the selection held the screen: go live again
		}
		changed = true
	}

	now := time.Now()
	if ms.clicks > 0 && ms.clicks < 3 && ms.sel == 0 && ms.clickPane == p.id &&
		ms.selX == lx && ms.selY == ly && now.Sub(ms.clickAt) <= doubleClickTime {
		ms.clicks++
	} else {
		ms.clicks = 1
	}
	ms.clickPane, ms.clickAt = p.id, now
	ms.sel, ms.selX, ms.selY = p.id, lx, ly
	if ms.clicks == 1 {
		return changed
	}

	entered := p.copy == nil
	w.enterCopyPane(p.id, cols, content, true) // no-op if already in copy-mode
	line := p.copy.view.Line(p.copy.lineAt(ly))
	x0, x1 := 0, len(line)-1
	if ms.clicks == 2 {
		x0, x1 = wordAt(line, lx)
	}
	if x1 < x0 {
		if entered {
			p.copy = nil // a blank spot: nothing to select, so do not pause for it
		}
		return true
	}
	p.copy.setAnchor(x0, ly)
	p.copy.cx, p.copy.cy = min(x1, p.copy.cols-1), ly
	ms.selActive = true
	return true
}

// wordAt returns the first and last column of the word at column x of line, or
// an empty range (x1 < x0) when there is none. A word is what someone wants
// from a log line: a path, a URL or an identifier, without its quotes.
func wordAt(line []vterm.Cell, x int) (x0, x1 int) {
	inWord := func(i int) bool {
		if i < 0 || i >= len(line) {
			return false
		}
		c := line[i]
		return (c.Ch == 0 && c.Width == 0) || // second half of a wide character
			(c.Ch > ' ' && !strings.ContainsRune("\"'`()[]{}<>|,;│", c.Ch))
	}
	if !inWord(x) {
		return 0, -1
	}
	x0, x1 = x, x
	for inWord(x0 - 1) {
		x0--
	}
	for inWord(x1 + 1) {
		x1++
	}
	return x0, x1
}

// dragSelect extends a drag selection to (x,y), clamped to the rectangle of
// the pane the press landed on so it never picks up a neighbour's cells. The
// first move off the pressed cell shows the selection by putting that pane in
// copy-mode (if it was not already) anchored at the pressed cell.
func (s *session) dragSelect(ms *mouseState, w *window, rects map[layout.PaneID]layout.Rect, cols, content, x, y int) (*pane, []byte, bool) {
	p := w.panes[ms.sel]
	if p == nil {
		ms.sel, ms.selActive = 0, false
		return nil, nil, false
	}
	lx, ly := localCoords(w.rectOf(rects, cols, content, ms.sel), x, y)
	if !ms.selActive {
		if lx == ms.selX && ly == ms.selY {
			return nil, nil, false
		}
		w.enterCopyPane(ms.sel, cols, content, true) // no-op if already in copy-mode
		p.copy.setAnchor(min(ms.selX, p.copy.cols-1), min(ms.selY, p.copy.rows-1))
		ms.selActive = true
	}
	if p.copy == nil { // left copy-mode some other way (a key) mid-drag
		ms.sel, ms.selActive = 0, false
		return nil, nil, true
	}
	p.copy.cx, p.copy.cy = min(lx, p.copy.cols-1), min(ly, p.copy.rows-1)
	return nil, nil, true
}

// finishSelect ends a selection gesture on release: the selected text goes to
// the paste buffer and to ms.copied (for the client's clipboard). The
// selection stays highlighted until the next key or click, so the user sees
// what was copied and a Ctrl-C right after it, out of habit, copies again
// instead of interrupting the child. A press that never moved was a click and
// copies nothing. Caller holds mu.
func (s *session) finishSelect(ms *mouseState, w *window) bool {
	id, active := ms.sel, ms.selActive
	ms.sel, ms.selActive = 0, false
	if !active {
		return false
	}
	p := w.panes[id]
	if p == nil || p.copy == nil {
		return true
	}
	text := p.copy.selectedText()
	if strings.TrimSpace(text) == "" {
		// Only blanks: keep the clipboard, and nothing is left to highlight.
		p.copy.hasSel = false
		if p.copy.mouse && p.copy.offset == 0 {
			p.copy = nil
		}
		return true
	}
	s.copied(text)
	ms.copied = text
	return true
}
