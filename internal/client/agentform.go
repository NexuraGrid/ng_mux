package client

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
	"github.com/MauricioJC3/ng_mux/internal/worktree"
)

// The rows of the form, in order.
const (
	formKind = iota
	formDir
	formText
	formCopy
	formAccepts
	formRows
)

// agentForm is the state of the form that starts an agent. Everything has a
// default, so Enter alone is enough.
type agentForm struct {
	kinds   []string
	dirs    []string // the projects on offer
	running []protocol.AgentInfo

	row     int
	kind    int
	find    string // what was typed in the folder row
	pick    int    // which of matches is chosen
	text    string
	accepts bool
	// ownCopy is what the user chose, once copySet; until then it follows from
	// who works in the folder.
	ownCopy, copySet bool

	matches []string
	repo    string // the top of the chosen folder's repository, "" for none
	// taken remembers what git said about a name, which is asked on every key.
	taken map[[2]string]bool

	err  error
	busy bool
}

// failed notes why the agent did not start. The next try looks again at which
// names are free.
func (f *agentForm) failed(err error, running []protocol.AgentInfo) {
	f.err, f.running = err, running
	clear(f.taken)
}

func newAgentForm(places protocol.AgentPlaces, running []protocol.AgentInfo) *agentForm {
	dirs := places.Dirs
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	f := &agentForm{kinds: installedKinds(), dirs: projects(dirs), running: running, row: formText, accepts: places.Accepts, taken: map[[2]string]bool{}}
	f.search()
	return f
}

// search works out which folders go with what was typed.
func (f *agentForm) search() {
	f.pick, f.matches = 0, nil
	switch q := strings.TrimSpace(f.find); {
	case q == "":
		f.matches = f.dirs
	case isPath(q):
		f.matches = foldersAt(expandHome(q))
	default:
		for _, d := range f.dirs {
			if strings.Contains(strings.ToLower(filepath.Base(d)), strings.ToLower(q)) {
				f.matches = append(f.matches, d)
			}
		}
	}
	f.chosen()
}

func isPath(q string) bool {
	return q[0] == '~' || strings.ContainsAny(q, `/\`)
}

// foldersAt is the folder path and those whose path starts like it.
func foldersAt(path string) []string {
	if !filepath.IsAbs(path) {
		return nil
	}
	var out []string
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		out = append(out, filepath.Clean(path))
	}
	parent, start := filepath.Split(path)
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		dir := filepath.Join(parent, e.Name())
		if !strings.HasPrefix(e.Name(), start) || strings.HasPrefix(e.Name(), ".") && start == "" || slices.Contains(out, dir) {
			continue
		}
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			out = append(out, dir)
		}
	}
	return out
}

// chosen updates what depends on the folder.
func (f *agentForm) chosen() {
	f.repo = ""
	if d := f.dir(); d != "" {
		f.repo = worktree.Root(d)
	}
	if !f.copySet {
		f.ownCopy = f.repo != "" && slices.ContainsFunc(f.running, func(a protocol.AgentInfo) bool {
			return a.State != "exited" && a.Dir != "" && worktree.Root(a.Dir) == f.repo
		})
	}
}

func (f *agentForm) dir() string {
	if len(f.matches) == 0 {
		return ""
	}
	return f.matches[f.pick]
}

// agent is what the form says now.
func (f *agentForm) agent() NewAgent {
	n := NewAgent{Kind: f.kinds[f.kind], Dir: f.dir(), Text: strings.TrimSpace(f.text), Worktree: f.ownCopy && f.repo != ""}
	if n.Dir != "" {
		n.Name = n.pickName(f.running, func(dir, name string) bool {
			at := [2]string{dir, name}
			t, known := f.taken[at]
			if !known {
				t = worktree.Taken(dir, name)
				f.taken[at] = t
			}
			return t
		})
	}
	return n
}

// key applies one key: a byte typed, or a whole escape sequence. start asks to
// start the agent, and done to leave the form.
func (f *agentForm) key(k string) (start, done bool) {
	f.err = nil
	switch k {
	case "\r", "\n":
		if f.dir() == "" {
			f.err, f.row = fmt.Errorf("no folder goes with %q", f.find), formDir
			return false, false
		}
		return true, false
	case "\t", "\x1b[B":
		f.row = (f.row + 1) % formRows
	case "\x1b[A", "\x1b[Z":
		f.row = (f.row + formRows - 1) % formRows
	case "\x1b[C":
		f.change(+1)
	case "\x1b[D":
		f.change(-1)
	case "\x1b", "\x03":
		return false, true
	case "\x7f", "\x08":
		switch f.row {
		case formDir:
			f.find = dropLast(f.find)
			f.search()
		case formText:
			f.text = dropLast(f.text)
		}
	case "\x15": // Ctrl-U
		switch f.row {
		case formDir:
			f.find = ""
			f.search()
		case formText:
			f.text = ""
		}
	default:
		if k[0] < 0x20 {
			break // some other key
		}
		if k == " " && f.row != formDir && f.row != formText {
			f.change(+1)
			break
		}
		f.typed(k)
	}
	return false, false
}

// typed adds text, typed or pasted, to the row that takes it.
func (f *agentForm) typed(s string) {
	b := []byte(s) // not runes: a key gives one byte of a character at a time
	for i, c := range b {
		if c < 0x20 || c == 0x7f {
			b[i] = ' '
		}
	}
	s = string(b)
	switch f.row {
	case formDir:
		f.find += s
		f.search()
	case formText:
		f.text += s
	}
}

func dropLast(s string) string {
	_, n := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-n]
}

// change goes to the next or the previous value of the row.
func (f *agentForm) change(d int) {
	switch f.row {
	case formKind:
		f.kind = (f.kind + d + len(f.kinds)) % len(f.kinds)
	case formDir:
		if n := len(f.matches); n > 0 {
			f.pick = (f.pick + d + n) % n
			f.chosen()
		}
	case formCopy:
		if f.repo != "" {
			f.ownCopy, f.copySet = !f.ownCopy, true
		}
	case formAccepts:
		f.accepts = !f.accepts
	}
}

// shown is s without what a terminal would act on.
func shown(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// tilde is how a path is shown: shorter if it is below the home folder.
func tilde(dir string) string {
	dir = shown(dir)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join("~", rel)
		}
	}
	return dir
}

// lastPart is the end of s that fits in w columns.
func lastPart(s string, w int) string {
	if vterm.StringWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	for len(rs) > 0 && vterm.StringWidth(string(rs)) > w-1 {
		rs = rs[1:]
	}
	return "…" + string(rs)
}

// formKeyW is the width of the labels, with the mark of the present row.
const formKeyW = 15

func (f *agentForm) popup(maxW, maxH int) (popup, bool) {
	textW := min(58, maxW-4-formKeyW-2)
	if textW < 16 || maxH < formRows+4 {
		return popup{}, false
	}
	n := f.agent()
	choice := func(row int, v string) string {
		if row == f.row {
			return "‹ " + v + " ›"
		}
		return v
	}
	yes := map[bool]string{true: "yes", false: "no"}

	folder := "no folder like that"
	if n.Dir != "" {
		folder = lastPart(tilde(n.Dir), textW-14)
		if f.row == formDir && len(f.matches) > 1 {
			folder = fmt.Sprintf("‹ %s › %d/%d", folder, f.pick+1, len(f.matches))
		}
	}
	if f.row == formDir && f.find != "" {
		folder = lastPart(shown(f.find), 20) + "▏ " + folder
	}
	text := lastPart(shown(f.text), textW-1)
	if f.row == formText {
		text += "▏"
	}
	if f.text == "" {
		text += "(nothing: just open it)"
	}
	copyText := choice(formCopy, yes[n.Worktree])
	switch {
	case f.repo == "":
		copyText = "no (not a git repository)"
	case n.Worktree:
		copyText += "  branch " + n.Name
	default:
		copyText += "  it works in the folder itself"
	}

	var rows []popupRow
	for i, r := range [formRows][2]string{
		{"Agent", choice(formKind, n.Kind)},
		{"Project", folder},
		{"What to do", text},
		{"Own copy", copyText},
		{"Takes tasks", choice(formAccepts, yes[f.accepts]) + "  from other agents"},
	} {
		mark := "  "
		if i == f.row {
			mark = "> "
		}
		rows = append(rows, popupRow{key: mark + r[0], text: r[1]})
	}
	status := "It will be called " + n.Name + "."
	switch {
	case f.busy:
		status = "Starting " + n.Name + "…"
	case f.err != nil:
		status = shown(strings.Join(strings.Fields(f.err.Error()), " "))
	case n.Dir == "":
		status = "←/→ or type a name or a path."
	}
	rows = append(rows, popupRow{kind: rowSpan})
	for i, line := range wrap(status, formKeyW+2+textW) {
		if i == 3 || len(rows)+2 == maxH {
			break
		}
		rows = append(rows, popupRow{kind: rowSpan, text: line})
	}
	return popup{title: "new agent", footer: "Enter start · ↑↓ move · ←→ change · Esc back",
		cols: []popupCol{{rows: rows, keyW: formKeyW, textW: textW}}}, true
}

// wrap splits s in lines of at most w columns, at spaces if it can.
func wrap(s string, w int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && vterm.StringWidth(line)+1+vterm.StringWidth(word) > w {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	return append(lines, line)
}
