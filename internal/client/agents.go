package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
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
	// to is the agent a task is being typed for, text what is typed so far.
	to, text string
	// send is the task that the last key sent to the selected agent.
	send string
}

func (a *agentPicker) refresh(list agentLister) {
	a.agents, a.err = list()
	if a.err != nil {
		a.agents = nil
	}
	a.agents = byFolder(a.agents)
	if a.index() < 0 && len(a.agents) > 0 {
		a.sel = a.agents[0].Name
	}
}

// typed adds text, typed or pasted, to the task being written.
func (a *agentPicker) typed(s string) {
	if a.to != "" {
		a.text += s
	}
}

// write applies one key to the task being written.
func (a *agentPicker) write(k string) {
	switch k {
	case "\r", "\n":
		if !hasAgent(a.agents, a.to) {
			return // kept until it is listed again, or Esc
		}
		a.send, a.sel = strings.TrimSpace(shown(a.text)), a.to
		a.to, a.text = "", ""
	case "\x1b", "\x03":
		a.to, a.text = "", ""
	case "\x7f", "\x08":
		if a.text != "" {
			a.text = dropLast(a.text)
		}
	case "\x15": // Ctrl-U
		a.text = ""
	default:
		if k[0] >= 0x20 {
			a.typed(k)
		}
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
	a.toggled, a.send = false, ""
	if a.to != "" {
		a.write(k)
		return "", false
	}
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
	case k == "s":
		if a.index() >= 0 {
			a.to = a.sel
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

// byFolder puts the agents of one folder together, keeping the folders and the
// agents in them in the order they came.
func byFolder(agents []protocol.AgentInfo) []protocol.AgentInfo {
	first := map[string]int{}
	for i, ag := range agents {
		if _, ok := first[ag.Dir]; !ok {
			first[ag.Dir] = i
		}
	}
	out := slices.Clone(agents)
	slices.SortStableFunc(out, func(a, b protocol.AgentInfo) int { return first[a.Dir] - first[b.Dir] })
	return out
}

// tasksText says in words what the agent does with the tasks of other agents.
func tasksText(ag protocol.AgentInfo) string {
	var parts []string
	switch {
	case ag.Task != 0:
		parts = append(parts, fmt.Sprintf("task #%d", ag.Task))
	case ag.Accepts:
		parts = append(parts, "takes agent tasks")
	default:
		parts = append(parts, "no tasks from agents")
	}
	if ag.Waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting", ag.Waiting))
	}
	return strings.Join(parts, ", ")
}

// detail is what only matters for the selected agent: where it is on screen and
// how much of its quota it has used.
func detail(ag protocol.AgentInfo) string {
	quota := "unknown"
	if ag.Usage != nil {
		quota = ag.UsageText()
	}
	return fmt.Sprintf("%s · window %s (%s:%d.%d) · quota %s", ag.Name, ag.WindowName, ag.Session, ag.Window, ag.Index, quota)
}

// stateStyle makes the agents that need the user stand out.
func stateStyle(state string) segStyle {
	switch state {
	case "blocked", "limited":
		return segAlert
	case "working":
		return segKey
	}
	return segRule
}

// list is the agents under the folder each works in, in at most room lines
// around the selected one, with the number of agents left out. textW is the most
// a folder may take.
func (a *agentPicker) list(now time.Time, textW, room int) (rows []popupRow, hidden int) {
	nameW, stateW := 0, 0
	for i, ag := range a.agents {
		nameW = max(nameW, vterm.StringWidth(fmt.Sprintf("> %d %s", i+1, ag.Name)))
		stateW = max(stateW, len(ag.State)+1+len(ag.Age(now)))
	}
	var all []popupRow
	sel, header := 0, 0
	for i, ag := range a.agents {
		if i == 0 || ag.Dir != a.agents[i-1].Dir {
			if i > 0 {
				all = append(all, popupRow{kind: rowSpan})
			}
			folder := "unknown folder"
			if ag.Dir != "" {
				folder = lastPart(tilde(ag.Dir), textW)
			}
			all = append(all, popupRow{kind: rowHeader, text: folder})
		}
		cursor := "  "
		if ag.Name == a.sel {
			cursor, sel = "> ", len(all)
			for header = sel - 1; all[header].kind != rowHeader; header-- {
			}
		}
		all = append(all, popupRow{
			key:       fmt.Sprintf("%s%d %s", cursor, i+1, ag.Name),
			lead:      "● " + ag.State,
			leadStyle: stateStyle(ag.State),
			text:      fmt.Sprintf("%-*s  %s", stateW-len(ag.State), " "+ag.Age(now), tasksText(ag)),
		})
	}
	if len(all) <= room {
		return all, 0
	}
	room-- // the note
	if room < 1 {
		return nil, 0
	}
	lo := max(0, min(sel-room/2, len(all)-room))
	rows = slices.Clone(all[lo : lo+room])
	// The folder of the selected agent stays in sight.
	if header < lo && room > 1 {
		rows[0] = all[header]
	}
	hidden = len(a.agents)
	for _, r := range rows {
		if r.key != "" {
			hidden--
		}
	}
	return rows, hidden
}

// popup lays the panel out for a terminal area of maxW x maxH. When not all
// agents fit, the ones around the selected one are shown.
func (a *agentPicker) popup(now time.Time, maxW, maxH int) (popup, bool) {
	toggle := "t allow agent tasks"
	if i := a.index(); i >= 0 && a.agents[i].Accepts {
		toggle = "t stop agent tasks"
	}
	p := popup{title: "agents", footer: "Enter go · s send task · n new · " + toggle + " · Esc close"}
	// lost is that the agent a task is being typed for is not listed.
	lost := a.to != "" && !hasAgent(a.agents, a.to)
	switch {
	case lost:
		p.footer = "Esc back"
	case a.to != "":
		p.footer = "Enter send · Esc back"
	}
	var rows []popupRow
	switch {
	case lost:
		rows = []popupRow{{kind: rowSpan, text: a.to + " is not listed: your task stays here until it is."}}
	case a.err != nil:
		rows = []popupRow{{kind: rowSpan, text: "cannot list agents: " + a.err.Error()}}
	case len(a.agents) == 0:
		rows = []popupRow{
			{kind: rowSpan, text: "No agents yet: press n to start one."},
			{kind: rowSpan},
			{kind: rowSpan, text: "To see what they do, connect them once:"},
			{kind: rowSpan, text: "  ngmux agent install claude"},
			{kind: rowSpan, text: "  ngmux agent install codex"},
		}
	default:
		room, foot := maxH-2, []popupRow(nil)
		if i := a.index(); i >= 0 && (room >= 5 || a.to != "") {
			line := detail(a.agents[i])
			if a.to != "" {
				// Of a long text the end is what is being typed.
				label := "task for " + a.to + ": "
				line = label + lastPart(shown(a.text), max(min(maxW-7, 70)-vterm.StringWidth(label), 8)) + "▏"
			}
			foot = []popupRow{{kind: rowSpan}, {kind: rowSpan, text: line}}
			if room < 5 {
				foot = foot[1:]
			}
			room -= len(foot)
		}
		list, hidden := a.list(now, maxW-6, room)
		if len(list) == 0 {
			return popup{}, false
		}
		if hidden > 0 {
			p.note = fmt.Sprintf("+%d more", hidden)
		}
		rows = append(list, foot...)
	}

	col := popupCol{rows: rows}
	for _, r := range rows {
		if r.kind != rowEntry {
			// A span or a header covers key + "  " + text.
			col.textW = max(col.textW, vterm.StringWidth(r.text)-2)
			continue
		}
		col.keyW = max(col.keyW, vterm.StringWidth(r.key))
		col.textW = max(col.textW, vterm.StringWidth(r.lead+r.text))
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

// popupArea draws popups in the middle of the terminal, one at a time.
type popupArea struct {
	out  *lockedWriter
	term *os.File
	pal  *theme.Palette
	// clear wipes the popup that is up.
	clear func(*strings.Builder)
	size  termio.Size // of the terminal when it was drawn
}

// resized reports whether the popup up now was laid out for another size.
func (a *popupArea) resized() bool {
	size, err := termio.GetSize(a.term)
	return err == nil && size != a.size
}

// draw replaces the popup with the one lay makes for the terminal's size. It
// reports false if there is no room for it.
func (a *popupArea) draw(lay func(maxW, maxH int) (popup, bool)) bool {
	size, err := termio.GetSize(a.term)
	if err != nil {
		return false
	}
	a.size = size
	pop, ok := lay(size.Cols-2, size.Rows-1)
	if !ok {
		return false
	}
	row := max((size.Rows-1-pop.height())/2+1, 1)
	col := max((size.Cols-pop.width())/2+1, 1)
	var b strings.Builder
	b.WriteString("\x1b[?25l") // hide the cursor while the panel is up
	if a.clear != nil {
		a.clear(&b)
	}
	pop.paint(&b, row, col, a.pal)
	a.out.WriteString(b.String())
	a.clear = func(b *strings.Builder) { pop.erase(b, row, col) }
	return true
}

func (a *popupArea) close() {
	var b strings.Builder
	if a.clear != nil {
		a.clear(&b)
	}
	b.WriteString("\x1b[?25h")
	a.out.WriteString(b.String())
}

// agentDaemon is what the agents panel needs from the daemon.
type agentDaemon struct {
	list   agentLister
	places func() (protocol.AgentPlaces, error)
	start  func(NewAgent) (name string, err error)
}

func daemonAt(ep ipc.Endpoint) agentDaemon {
	return agentDaemon{
		list:   listAgents(ep),
		places: func() (protocol.AgentPlaces, error) { return agentPlaces(ep) },
		start: func(n NewAgent) (string, error) {
			name, _, err := n.Start(ep)
			return name, err
		},
	}
}

// pickAgent shows the agents panel, kept up to date, until a key closes it. It
// returns the agent the user wants to go to, "" for none. The caller holds the
// server's frames back meanwhile and refreshes the screen afterwards. exec runs
// a command as the attached client, which is how the daemon knows the user.
func pickAgent(br *inReader, out *lockedWriter, term *os.File, pal *theme.Palette, d agentDaemon, exec func(line string)) (string, error) {
	var a agentPicker
	area := &popupArea{out: out, term: term, pal: pal}
	draw := func() bool {
		return area.draw(func(w, h int) (popup, bool) { return a.popup(time.Now(), w, h) })
	}
	defer area.close()

	a.refresh(d.list)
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
			a.refresh(d.list)
			next = time.Now().Add(agentsRefresh)
			if !draw() {
				return "", nil
			}
			continue
		}
		key := string([]byte{b}) // a task may be typed in any alphabet
		if b == 0x1b {
			key = string(readEscBody(br))
			if key == pasteStartSeq {
				// Consumed whole, so none of it reaches the pane.
				var text []byte
				_ = readPaste(br, nil, func(p []byte) error {
					text = append(text, p...)
					return nil
				})
				// shown drops the line breaks: a task goes as one line.
				a.typed(strings.Join(strings.Fields(strings.TrimSuffix(string(text), pasteEndSeq)), " "))
				if !draw() {
					return "", nil
				}
				continue
			}
		}
		if key == "n" && a.err == nil && a.to == "" {
			name, err := fillAgentForm(br, area, d, a.agents, exec)
			if name != "" || err != nil {
				return name, err
			}
			a.refresh(d.list)
			next = time.Now().Add(agentsRefresh)
			if !draw() {
				return "", nil
			}
			continue
		}
		pick, done := a.key(key)
		if done {
			return pick, nil
		}
		if a.send != "" {
			// What the daemon answers shows on the status bar.
			exec(JoinArgs([]string{"agent", "ask", a.sel, "--text", a.send}))
			next = time.Now().Add(agentsRefresh)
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

// fillAgentForm shows the form that starts an agent. It returns the name of the
// one it started, "" if the user went back.
func fillAgentForm(br *inReader, area *popupArea, d agentDaemon, running []protocol.AgentInfo, exec func(line string)) (string, error) {
	places, err := d.places()
	f := newAgentForm(places, running)
	f.err = err
	for {
		if !area.draw(f.popup) {
			return "", nil
		}
		b, ok := br.ReadByteTimeout(agentsRefresh)
		for ; !ok; b, ok = br.ReadByteTimeout(agentsRefresh) {
			if br.ended() {
				return "", br.readErr()
			}
			if area.resized() && !area.draw(f.popup) {
				return "", nil
			}
		}
		key := string([]byte{b})
		if b == 0x1b {
			key = string(readEscBody(br))
			if key == pasteStartSeq {
				var text []byte
				_ = readPaste(br, nil, func(p []byte) error {
					text = append(text, p...)
					return nil
				})
				f.typed(strings.TrimSuffix(string(text), pasteEndSeq))
				continue
			}
		}
		start, done := f.key(key)
		if done {
			return "", nil
		}
		if !start {
			continue
		}
		f.busy = true
		area.draw(f.popup)
		name, err := d.start(f.agent())
		f.busy = false
		if err == nil {
			// Always: the form may not know what the daemon does by itself.
			exec(fmt.Sprintf("agent allow %s %s", name, map[bool]string{true: "on", false: "off"}[f.accepts]))
			return name, nil
		}
		if now, lost := d.list(); lost == nil {
			running = now
		}
		f.failed(err, running)
	}
}
