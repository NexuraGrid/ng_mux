package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/termio"
	"github.com/MauricioJC3/ng_mux/internal/theme"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// agentsKey opens the agents panel after the prefix.
const agentsKey = 'a'

const (
	// agentsRefresh is how often the open panel asks for the agents again.
	agentsRefresh = time.Second
	// agentsTimeout bounds each time it asks, during which it takes no keys.
	agentsTimeout = time.Second
)

// agentLister returns the agents of the daemon. The panel asks over a
// connection of its own, so the answer cannot mix with the attached one's frames.
type agentLister func() ([]protocol.AgentInfo, error)

func listAgents(ep ipc.Endpoint) agentLister {
	return func() ([]protocol.AgentInfo, error) {
		out, err := Query(ep, "agent list --json", agentsTimeout)
		if err != nil {
			if strings.HasPrefix(err.Error(), "unknown command") {
				err = errors.New("the running server is an older ngmux, restart it")
			}
			return nil, err
		}
		var agents []protocol.AgentInfo
		err = json.Unmarshal([]byte(out), &agents)
		return agents, err
	}
}

// agentPicker is the state of the agents panel. The selection is kept by name,
// so it stays on the same agent while others come and go.
type agentPicker struct {
	agents []protocol.AgentInfo
	err    error
	sel    string
	// toggled is whether the last key changed if the selected agent takes work
	// from others.
	toggled bool
}

func (a *agentPicker) refresh(list agentLister) {
	a.agents, a.err = list()
	if a.err != nil {
		a.agents = nil
	}
	if a.index() < 0 && len(a.agents) > 0 {
		a.sel = a.agents[0].Name
	}
}

// index is the position of the selected agent, -1 if it is gone.
func (a *agentPicker) index() int {
	for i, ag := range a.agents {
		if ag.Name == a.sel {
			return i
		}
	}
	return -1
}

// key applies one key. done closes the panel; pick is the agent to jump to.
func (a *agentPicker) key(k string) (pick string, done bool) {
	a.toggled = false
	move := func(d int) {
		if n := len(a.agents); n > 0 {
			a.sel = a.agents[(a.index()+d+n)%n].Name
		}
	}
	switch {
	case k == "j" || k == "\t" || k == "\x1b[B":
		move(+1)
	case k == "k" || k == "\x1b[A":
		move(-1)
	case k == "\r" || k == "\n":
		if a.index() < 0 {
			return "", true
		}
		return a.sel, true
	case len(k) == 1 && k[0] >= '1' && k[0] <= '9':
		if i := int(k[0] - '1'); i < len(a.agents) {
			return a.agents[i].Name, true
		}
	case k == "t":
		if i := a.index(); i >= 0 {
			a.agents[i].Accepts = !a.agents[i].Accepts
			a.toggled = true
		}
	case strings.HasPrefix(k, "\x1b[<"): // the mouse moved: not a key
	default:
		return "", true
	}
	return "", false
}

// tasksText is the column on tasks, with the gap to the next one.
func tasksText(ag protocol.AgentInfo) string {
	if s := ag.TasksText(); s != "" {
		return "tasks " + s + "  "
	}
	return ""
}

// popup lays the panel out for a terminal area of maxW x maxH. When not all
// agents fit, the ones around the selected one are shown.
func (a *agentPicker) popup(now time.Time, maxW, maxH int) (popup, bool) {
	p := popup{title: "agents", footer: "Enter go · t take tasks from agents · Esc close"}
	var rows []popupRow
	switch {
	case a.err != nil:
		rows = []popupRow{{kind: rowSpan, text: "cannot list agents: " + a.err.Error()}}
	case len(a.agents) == 0:
		rows = []popupRow{
			{kind: rowSpan, text: "No agents yet. To see them here, run once:"},
			{kind: rowSpan, text: "  ngmux agent install claude"},
			{kind: rowSpan, text: "  ngmux agent install codex"},
		}
	default:
		var w struct{ state, age, usage, tasks int }
		for _, ag := range a.agents {
			w.state = max(w.state, len(ag.State))
			w.age = max(w.age, len(ag.Age(now)))
			w.usage = max(w.usage, len(ag.UsageText()))
			w.tasks = max(w.tasks, len(tasksText(ag)))
		}
		room := maxH - 2
		if len(a.agents) > room {
			room-- // the note
		}
		if room < 1 {
			return popup{}, false
		}
		lo := max(0, min(a.index()-room/2, len(a.agents)-room))
		hi := min(lo+room, len(a.agents))
		for i, ag := range a.agents[lo:hi] {
			cursor := "  "
			if ag.Name == a.sel {
				cursor = "> "
			}
			rows = append(rows, popupRow{
				key: fmt.Sprintf("%s%d %s", cursor, lo+i+1, ag.Name),
				text: fmt.Sprintf("%-*s %*s  %*s  %-*s%s:%d.%d %s", w.state, ag.State, w.age, ag.Age(now),
					w.usage, ag.UsageText(), w.tasks, tasksText(ag), ag.Session, ag.Window, ag.Index, ag.WindowName),
			})
		}
		if hidden := len(a.agents) - (hi - lo); hidden > 0 {
			p.note = fmt.Sprintf("+%d more", hidden)
		}
	}

	col := popupCol{rows: rows}
	for _, r := range rows {
		if r.kind == rowSpan {
			// A span covers key + "  " + text.
			col.textW = max(col.textW, vterm.StringWidth(r.text)-2)
			continue
		}
		col.keyW = max(col.keyW, vterm.StringWidth(r.key))
		col.textW = max(col.textW, vterm.StringWidth(r.text))
	}
	// Room for the footer in the frame.
	col.textW = max(col.textW, vterm.StringWidth(p.footer)-col.keyW)
	col.textW = min(col.textW, maxW-4-col.keyW-2)
	if col.textW < 8 || len(rows)+2 > maxH {
		return popup{}, false
	}
	p.cols = []popupCol{col}
	return p, true
}

// pickAgent shows the agents panel, kept up to date, until a key closes it. It
// returns the agent the user wants to go to, "" for none. The caller holds the
// server's frames back meanwhile and refreshes the screen afterwards. exec runs
// a command as the attached client, which is how the daemon knows the user.
func pickAgent(br *inReader, out *lockedWriter, term *os.File, pal *theme.Palette, list agentLister, exec func(line string)) (string, error) {
	var a agentPicker
	erase := func(*strings.Builder) {}
	draw := func() bool {
		size, err := termio.GetSize(term)
		if err != nil {
			return false
		}
		pop, ok := a.popup(time.Now(), size.Cols-2, size.Rows-1)
		if !ok {
			return false
		}
		row := max((size.Rows-1-pop.height())/2+1, 1)
		col := max((size.Cols-pop.width())/2+1, 1)
		var b strings.Builder
		b.WriteString("\x1b[?25l") // hide the cursor while the panel is up
		erase(&b)
		pop.paint(&b, row, col, pal)
		out.WriteString(b.String())
		erase = func(b *strings.Builder) { pop.erase(b, row, col) }
		return true
	}
	defer func() {
		var b strings.Builder
		erase(&b)
		b.WriteString("\x1b[?25h")
		out.WriteString(b.String())
	}()

	a.refresh(list)
	next := time.Now().Add(agentsRefresh)
	if !draw() {
		return "", nil // no room for it
	}
	for {
		b, ok := br.ReadByteTimeout(max(time.Until(next), time.Millisecond))
		if !ok {
			if br.ended() {
				return "", br.readErr()
			}
			a.refresh(list)
			next = time.Now().Add(agentsRefresh)
			if !draw() {
				return "", nil
			}
			continue
		}
		key := string(rune(b))
		if b == 0x1b {
			key = string(readEscBody(br))
			if key == pasteStartSeq {
				// Consumed whole, so none of it reaches the pane.
				_ = readPaste(br, nil, func([]byte) error { return nil })
			}
		}
		pick, done := a.key(key)
		if done {
			return pick, nil
		}
		if a.toggled {
			ag := a.agents[a.index()]
			exec(fmt.Sprintf("agent allow %s %s", ag.Name, map[bool]string{true: "on", false: "off"}[ag.Accepts]))
			next = time.Now().Add(agentsRefresh)
		}
		if !draw() {
			return "", nil
		}
	}
}
