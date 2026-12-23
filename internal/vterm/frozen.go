package vterm

import "time"

// Frozen is an immutable picture of a terminal at one instant: its scrollback
// plus its screen. Copy-mode reads one instead of the live terminal, so the
// lines a user is reading never move or vanish while a worker keeps printing,
// even once the history ring has evicted all of them.
//
// Taking one is cheap: it shares the ring's rows instead of copying them, and
// the ring allocates a fresh row rather than overwriting a shared one (see
// Term.sharedRows).
type Frozen struct {
	hist   [][]Cell // oldest first
	screen Snapshot
}

// NewFrozen builds a Frozen from its parts. The caller must not modify them
// afterwards.
func NewFrozen(hist [][]Cell, screen Snapshot) *Frozen {
	return &Frozen{hist: hist, screen: screen}
}

// Freeze captures the scrollback and the screen as they are now. In the middle
// of a synchronized update the screen is the last complete frame, as in
// SnapshotInto.
func (t *Term) Freeze() *Frozen {
	t.mu.Lock()
	defer t.mu.Unlock()
	f := &Frozen{hist: make([][]Cell, t.histLen)}
	for i := range f.hist {
		f.hist[i] = t.historyRow(i)
	}
	t.sharedRows = t.histLen

	if t.frozenOn && time.Since(t.frozenAt) < syncTimeout {
		copySnapshot(&f.screen, &t.frozen)
		return f
	}
	t.t.Lock()
	defer t.t.Unlock()
	t.copyScreen(&f.screen)
	return f
}

// HistoryLen is the number of scrollback lines above the screen.
func (f *Frozen) HistoryLen() int { return len(f.hist) }

// Lines is the number of lines held: scrollback plus screen.
func (f *Frozen) Lines() int { return len(f.hist) + f.screen.Rows }

// ViewInto writes a cols x rows window over history+screen into dst, reusing
// dst.Cells when large enough. The window's bottom row is offset lines above
// the bottom of the screen: offset 0 is the screen itself, and it is limited
// so the window never starts above the oldest line. Lines are padded or trimmed to cols, and
// rows above the oldest line (a window taller than everything) are blank. The cursor is not shown.
func (f *Frozen) ViewInto(dst *Snapshot, offset, cols, rows int) {
	cols, rows = max(cols, 1), max(rows, 1)
	total := f.Lines()
	offset = max(0, min(offset, total-rows))

	cells := dst.Cells
	if cap(cells) < cols*rows {
		cells = make([]Cell, cols*rows)
	}
	cells = cells[:cols*rows]
	*dst = Snapshot{Cols: cols, Rows: rows, Cells: cells, Title: f.screen.Title}

	start := total - offset - rows
	for r := 0; r < rows; r++ {
		line := cells[r*cols : (r+1)*cols]
		n := copy(line, f.Line(start+r))
		for x := n; x < cols; x++ {
			line[x] = blankCell()
		}
	}
}

// Line returns line i of history+screen, oldest first; nil when out of range.
// Trailing blanks may be missing. The result must not be modified.
func (f *Frozen) Line(i int) []Cell {
	switch {
	case i < 0:
		return nil
	case i < len(f.hist):
		return f.hist[i]
	}
	y := i - len(f.hist)
	if y >= f.screen.Rows {
		return nil
	}
	return f.screen.Cells[y*f.screen.Cols : (y+1)*f.screen.Cols]
}
