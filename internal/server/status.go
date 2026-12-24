package server

import (
	"fmt"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/render"
	"github.com/MauricioJC3/ng_mux/internal/theme"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// statusHit is a clickable region of the status bar: [x0,x1] (inclusive)
// maps to an action. The tab-strip overflow arrows are select-window hits for
// the nearest hidden window on their side.
type statusHit struct {
	x0, x1 int
	action string // "select-window" (win in n) or "new-window"
	n      int
}

// statusHint is the right-aligned reminder for a new user: the prefix alone
// opens the key cheat-sheet, and ^b d leaves the session running.
const statusHint = "^b menu · ^b d detach "

// Hints for the situations where users otherwise get stuck, shown in place of
// statusHint.
const (
	scrollHint = "keep typing or Esc: back to live "
	copyHint   = "Space select · Enter copy · q quit "
	mouseHint  = "Alt+drag selects text · ^b menu "
)

// hint is the reminder that fits what the focused pane is doing. Caller holds
// mu.
func (s *session) hint() string {
	w := s.current()
	if w == nil {
		return statusHint
	}
	p := w.panes[w.active]
	switch {
	case p == nil:
		return statusHint
	case p.copy != nil && p.copy.mouse:
		return scrollHint
	case p.copy != nil:
		return copyHint
	case wantsMouseTracking(p.vt.InputModes()):
		return mouseHint
	}
	return statusHint
}

// maxTabName caps a window name's width on its tab so one long name cannot
// push every other tab off the bar.
const maxTabName = 20

// Tab-strip overflow arrows, shown when windows are scrolled out of view on
// that side. Both are in CP437.
const (
	arrowLeft  = "«"
	arrowRight = "»"
)

// truncateWidth shortens s to at most max display columns, ending in "…"
// when it had to cut.
func truncateWidth(s string, max int) string {
	if vterm.StringWidth(s) <= max {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := vterm.RuneWidth(r)
		if w+rw > max-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteString("…")
	return b.String()
}

// visibleTabs picks the contiguous run of tabs [lo,hi] to show in room
// columns, given each tab's width. It always contains cur, then grows one tab
// at a time alternating right and left while the next one fits, so the
// current tab sits near the middle of what is shown. If cur alone is wider
// than room it is still the whole run (the frame edge clips it).
func visibleTabs(widths []int, cur, room int) (lo, hi int) {
	lo, hi = cur, cur
	used := widths[cur]
	for grew := true; grew; {
		grew = false
		if hi+1 < len(widths) && used+widths[hi+1] <= room {
			hi++
			used += widths[hi]
			grew = true
		}
		if lo > 0 && used+widths[lo-1] <= room {
			lo--
			used += widths[lo]
			grew = true
		}
	}
	return lo, hi
}

// buildStatus lays out the bar as
//
//	session  0 shell  1 vim  +  ZOOM          ^b menu · ^b d detach  15:04
//
// The session name and the active tab are solid colour pills, a hidden window
// with unseen output is in the alert colour, and the right side holds a hint
// and a clock, padded to the full width. When the tabs do not fit, the hint
// goes first; then the tab strip scrolls to keep the current window in view,
// with « / » marking windows hidden on either side (in the alert colour if
// one of them has unseen output). It also records clickable regions in
// s.statusHits. Caller holds mu.
func (s *session) buildStatus(cols int) []render.StatusSegment {
	s.statusHits = s.statusHits[:0]
	pal := &s.opts.palette

	var segs []render.StatusSegment
	col := 0 // running display column, for click regions and padding
	add := func(text string, st theme.Style) {
		if text == "" {
			return
		}
		segs = append(segs, render.StatusSegment{Text: text, FG: st.FG, BG: st.BG, Attr: st.Attr})
		col += vterm.StringWidth(text)
	}
	plain := func(text string, attr uint16) {
		add(text, theme.Style{FG: theme.Inherit, BG: theme.Inherit, Attr: attr})
	}

	add(" "+truncateWidth(s.name, maxTabName)+" ", pal.Session)
	plain(" ", 0)

	// Settle each window's activity mark first: the tabs and the overflow
	// arrows both read it, and session.dirty compares against it.
	tabs := s.tabScratch[:0]
	widths := s.tabWidths[:0]
	total := 0
	for i, w := range s.windows {
		if i == s.cur {
			// Being looked at: whatever it printed has been seen.
			w.clearOutput()
			w.activityShown = false
		} else {
			w.activityShown = w.hasOutput()
		}
		entry := fmt.Sprintf(" %d %s ", i, truncateWidth(w.name, maxTabName))
		if mark := w.agentMark(); mark != "" {
			entry += mark + " "
		}
		tabs = append(tabs, entry)
		widths = append(widths, vterm.StringWidth(entry))
		total += widths[i]
	}
	s.tabScratch, s.tabWidths = tabs, widths

	var modes []string
	if w := s.current(); w != nil {
		if w.zoom != 0 {
			modes = append(modes, " ZOOM ")
		}
		if p := w.panes[w.active]; p != nil && p.copy != nil {
			modes = append(modes, " COPY ")
		}
	}
	modesW := 0
	for _, m := range modes {
		modesW += 1 + vterm.StringWidth(m)
	}

	const plusText = " + "
	clock := " " + time.Now().Format("15:04") + " "
	if s.message != "" {
		// A message takes the clock's place: it is brief, and must be seen
		// however little room is left.
		clock = " " + truncateWidth(s.message, max(1, cols/2)) + " "
	}
	clockW := vterm.StringWidth(clock)
	// Columns left for the tab strip once everything else (and at least one
	// column of padding before the clock) has its place.
	room := cols - col - len(plusText) - modesW - 1 - clockW

	lo, hi := 0, len(tabs)-1
	overflow := total > room && len(tabs) > 0
	showClock := true
	if overflow {
		room -= 2 // one column for each arrow
		if s.message == "" && s.cur >= 0 && s.cur < len(widths) && widths[s.cur] > room {
			// Even the current tab alone does not fit: give it the clock's room.
			showClock = false
			room += 1 + clockW
		}
		lo, hi = visibleTabs(widths, s.cur, room)
	}

	// arrow draws one overflow arrow selecting window target, alerting when
	// any window in [from,to) has unseen output.
	arrow := func(text string, target, from, to int) {
		st := theme.Style{FG: theme.Inherit, BG: theme.Inherit}
		for i := from; i < to; i++ {
			if s.windows[i].activityShown || s.windows[i].hasBlockedAgent() {
				st = pal.Alert
				break
			}
		}
		s.statusHits = append(s.statusHits, statusHit{x0: col, x1: col, action: "select-window", n: target})
		add(text, st)
	}
	if overflow {
		if lo > 0 {
			arrow(arrowLeft, lo-1, 0, lo)
		} else {
			plain(" ", 0)
		}
	}
	for i := lo; i <= hi; i++ {
		x0 := col
		switch w := s.windows[i]; {
		case i == s.cur:
			add(tabs[i], pal.Active)
		case w.activityShown || w.hasBlockedAgent():
			add(tabs[i], pal.Alert)
		default:
			add(tabs[i], pal.Tab)
		}
		s.statusHits = append(s.statusHits, statusHit{
			x0: x0, x1: col - 1, action: "select-window", n: i,
		})
	}
	if overflow {
		if hi < len(tabs)-1 {
			arrow(arrowRight, hi+1, hi+1, len(tabs))
		} else {
			plain(" ", 0)
		}
	}

	plusX0 := col
	plain(plusText, vterm.AttrBold)
	s.statusHits = append(s.statusHits, statusHit{x0: plusX0, x1: col - 1, action: "new-window"})

	for _, m := range modes {
		plain(" ", 0)
		add(m, pal.Mode)
	}

	if !showClock {
		if pad := cols - col; pad > 0 {
			plain(strings.Repeat(" ", pad), 0)
		}
		return segs
	}
	// Prefer "<hint> <clock>"; if that will not fit, drop the hint; if even the
	// clock will not fit, leave the row to be clipped at the frame edge.
	hint := s.hint()
	if overflow || col+1+vterm.StringWidth(hint+clock) > cols {
		hint = ""
	}
	if pad := cols - col - vterm.StringWidth(hint+clock); pad >= 1 {
		plain(strings.Repeat(" ", pad), 0)
		plain(hint, 0)
		if s.message != "" {
			add(clock, pal.Mode)
		} else {
			plain(clock, vterm.AttrBold)
		}
	}
	return segs
}

// statusClick runs the action for a click at column x on the status row, if any
// clickable region covers it. Caller holds mu. It returns true if it acted.
func (s *session) statusClick(x int) bool {
	for _, h := range s.statusHits {
		if x < h.x0 || x > h.x1 {
			continue
		}
		switch h.action {
		case "select-window":
			if h.n >= 0 && h.n < len(s.windows) {
				s.cur = h.n
			}
		case "new-window":
			if _, err := s.spawnWindow(s.cols, s.contentRows()); err != nil {
				return false
			}
		}
		return true
	}
	return false
}
