package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/MauricioJC3/ng_mux/internal/layout"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// agentState is what a coding agent running in a pane is doing, as reported by
// its own hooks through `ngmux agent report`.
type agentState string

const (
	agentUnknown agentState = "unknown" // registered, no signal yet
	agentWorking agentState = "working" // a turn is running
	agentBlocked agentState = "blocked" // waits for a person: a permission or a question
	agentIdle    agentState = "idle"    // the turn is over
	agentLimited agentState = "limited" // out of quota
	agentExited  agentState = "exited"  // the agent ended, its pane did not
)

// agentMarks are the states shown on a window's tab, most urgent first. The
// marks are plain ASCII so every terminal font has them.
var agentMarks = []struct {
	state agentState
	mark  string
}{
	{agentBlocked, "!"},
	{agentLimited, "%"},
	{agentWorking, "*"},
	{agentIdle, "-"},
	{agentUnknown, "?"},
}

func parseAgentState(s string) (agentState, error) {
	switch st := agentState(s); st {
	case agentUnknown, agentWorking, agentBlocked, agentIdle, agentLimited, agentExited:
		return st, nil
	}
	return "", fmt.Errorf("unknown agent state %q (want working, blocked, idle, limited, exited or unknown)", s)
}

// agent is the coding agent running in a pane. It hangs off the pane, so it
// moves with it between windows and is gone once the pane is. Guarded by the
// session's mu.
type agent struct {
	name  string
	named bool // the name was given with register, not made up from the kind

	kind, account, role string

	dir  string // the folder it works in, "" if unknown
	repo string // the repository that is in, "" for none
	// told is what it last heard about the agents next to it.
	told string

	// session is the agent's own session id, "" if it never said. It tells the
	// agent of the pane from another one it started, which inherits NGMUX_PANE.
	session string
	pid     int // the agent's process, 0 if unknown

	state agentState
	since time.Time // when state last changed
	// waitsFor says what a blocked agent asked permission for, "" if unknown.
	waitsFor string

	usage    int // percent of the quota used, -1 if unknown
	resetsAt int64

	lastMessage string // the agent's answer at the end of its last turn

	// draft is whether the input box may hold something the user typed.
	draft bool

	mail
}

func (a *agent) setState(st agentState) {
	if a.state != st {
		a.state, a.since = st, time.Now()
	}
}

// alive reports whether the agent's process is known to be running.
func (a *agent) alive() bool {
	if a.pid <= 0 {
		return false
	}
	p, err := os.FindProcess(a.pid)
	if err != nil {
		return false // Windows looks the process up right here
	}
	defer p.Release()
	if runtime.GOOS == "windows" {
		return true
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}

// answered notes that the user typed data into the agent's pane. No agent says
// that its permission prompt was answered until the tool it allowed ends, which
// can take minutes, so the keys that answer one count as the answer. A refusal
// is followed by a report that corrects this.
func (a *agent) answered(data []byte) bool {
	if a.state != agentBlocked || len(data) != 1 {
		return false
	}
	switch c := data[0]; {
	case c == '\r', c == 'y', c >= '1' && c <= '9':
		a.setState(agentWorking)
		return true
	}
	return false
}

// agentExited notes that the pane's agent ended. One that nobody named is
// forgotten. Caller holds the session's mu.
func (p *pane) agentExited() {
	if !p.agent.named {
		p.agent = nil
		return
	}
	p.agent.setState(agentExited)
	p.agent.session, p.agent.pid = "", 0
}

// agentSweep is how often the broadcaster looks for agents that ended without a
// word.
const agentSweep = 5 * time.Second

func (s *Server) sweepAgents() {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.lastSweep = time.Now()
	s.dropDeadAgents()
}

// dropDeadAgents notes the end of agents that could not report it: killed, or
// closed while they were starting. Caller holds agentMu.
func (s *Server) dropDeadAgents() {
	s.eachPane(func(sess *session, _, _ int, p *pane) bool {
		if p.agent != nil && p.agent.pid != 0 && !p.agent.alive() {
			p.agentExited()
			sess.needsRepaint = true
		}
		return true
	})
	s.pumpMail()
}

// agentMark is the mark of the window's most urgent agent, "" with none
// running. Caller holds the session's mu.
func (w *window) agentMark() string {
	best := len(agentMarks)
	for _, p := range w.panes {
		if p.agent == nil {
			continue
		}
		for i := 0; i < best; i++ {
			if agentMarks[i].state == p.agent.state {
				best = i
			}
		}
	}
	if best == len(agentMarks) {
		return ""
	}
	return agentMarks[best].mark
}

// hasBlockedAgent reports whether an agent in the window waits for a person.
// Caller holds the session's mu.
func (w *window) hasBlockedAgent() bool {
	for _, p := range w.panes {
		if p.agent != nil && p.agent.state == agentBlocked {
			return true
		}
	}
	return false
}

// eachPane calls fn for every pane of the daemon, in session, window and pane
// order, holding that pane's session's mu, until fn returns false.
func (s *Server) eachPane(fn func(sess *session, win, idx int, p *pane) bool) {
	s.mu.Lock()
	sessions := make([]*session, 0, len(s.order))
	for _, name := range s.order {
		sessions = append(sessions, s.sessions[name])
	}
	s.mu.Unlock()

	visit := func(sess *session) bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		for wi, w := range sess.windows {
			for pi, id := range layout.Panes(w.tree) {
				if p := w.panes[id]; p != nil && !fn(sess, wi, pi, p) {
					return false
				}
			}
		}
		return true
	}
	for _, sess := range sessions {
		if !visit(sess) {
			return
		}
	}
}

// withPane runs fn on the pane with that uid, under its session's mu, and
// repaints the session if fn changed what the status bar shows.
func (s *Server) withPane(uid uint64, fn func(p *pane) error) error {
	err := fmt.Errorf("no pane has id %d", uid)
	var changed *session
	s.eachPane(func(sess *session, _, _ int, p *pane) bool {
		if p.uid != uid {
			return true
		}
		before := p.win.agentMark()
		err = fn(p)
		if p.win.agentMark() != before {
			changed = sess
		}
		return false
	})
	s.markDirty(changed)
	return err
}

// withAgent runs fn on the agent with that name, under its session's mu.
func (s *Server) withAgent(name string, fn func(sess *session, win int, p *pane)) error {
	found := false
	s.eachPane(func(sess *session, win, _ int, p *pane) bool {
		if p.agent == nil || p.agent.name != name {
			return true
		}
		found = true
		fn(sess, win, p)
		return false
	})
	if !found {
		return fmt.Errorf("no agent is called %q (see ngmux agent list)", name)
	}
	return nil
}

// agentNames maps the name of every agent to its pane. Names stay as they are
// while the caller holds agentMu.
func (s *Server) agentNames() map[string]uint64 {
	names := make(map[string]uint64)
	s.eachPane(func(_ *session, _, _ int, p *pane) bool {
		if p.agent != nil {
			names[p.agent.name] = p.uid
		}
		return true
	})
	return names
}

// freeAgentName is kind, or kind-2, kind-3... when others have it.
func freeAgentName(names map[string]uint64, uid uint64, kind string) string {
	if checkAgentName(kind) != nil {
		kind = "agent"
	}
	for n := 1; ; n++ {
		name := kind
		if n > 1 {
			name = fmt.Sprintf("%s-%d", kind, n)
		}
		if owner, taken := names[name]; !taken || owner == uid {
			return name
		}
	}
}

const maxAgentName = 32

func checkAgentName(name string) error {
	ok := name != "" && len(name) <= maxAgentName && name[0] != '-'
	for _, r := range name {
		ok = ok && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '-' || r == '_' || r == '.')
	}
	if !ok {
		return fmt.Errorf("agent register needs a name of up to %d letters, digits, '-', '_' or '.'", maxAgentName)
	}
	return nil
}

// cmdAgent is `ngmux agent <subcommand>`. Agents report all the time, so unlike
// other commands these repaint only what they change (see command.quiet).
func cmdAgent(c *cmdCtx) (string, error) {
	if len(c.args) == 0 {
		return "", fmt.Errorf("agent needs a subcommand: list, new, read, focus, register, report, ask, send, tasks, task, wait or cancel")
	}
	args := c.args[1:]
	switch c.args[0] {
	case "register":
		return "", c.srv.agentRegister(args)
	case "report":
		return "", c.srv.agentReport(args)
	case "list":
		return c.srv.agentList(args)
	case "new":
		return c.srv.agentNew(args)
	case "ended":
		return "", c.srv.agentEnded(args)
	case "places":
		return c.srv.agentPlaces()
	case "read":
		return c.srv.agentRead(args)
	case "focus":
		return "", c.srv.agentFocus(c.cl, args)
	case "ask", "send":
		return c.srv.agentAsk(c.cl != nil, args, c.args[0] == "ask")
	case "allow":
		return "", c.srv.agentAllow(c.cl, args)
	case "turn":
		return c.srv.agentTurn(args)
	case "tasks":
		return c.srv.agentTasks(args)
	case "task", "cancel":
		return c.srv.agentTask(args, c.args[0] == "cancel")
	}
	return "", fmt.Errorf("unknown agent subcommand %q", c.args[0])
}

// agentArgs splits args into "--flag value" pairs, the bare flags listed in
// switches, and the rest. Only the flags in allowed are accepted.
func agentArgs(args []string, allowed, switches string) (flags map[string]string, rest []string, err error) {
	has := func(list, name string) bool {
		for _, f := range strings.Fields(list) {
			if f == name {
				return true
			}
		}
		return false
	}
	flags = make(map[string]string)
	for i := 0; i < len(args); i++ {
		name, isFlag := strings.CutPrefix(args[i], "--")
		switch {
		case !isFlag:
			rest = append(rest, args[i])
		case has(switches, name):
			flags[name] = ""
		case !has(allowed, name):
			return nil, nil, fmt.Errorf("unknown option %s", args[i])
		case i+1 >= len(args):
			return nil, nil, fmt.Errorf("%s needs a value", args[i])
		default:
			i++
			flags[name] = args[i]
		}
	}
	return flags, rest, nil
}

func paneFlag(flags map[string]string) (uint64, error) {
	v, ok := flags["pane"]
	if !ok {
		return 0, fmt.Errorf("which pane? run this inside an ngmux pane or give --pane ID")
	}
	uid, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad pane id %q", v)
	}
	return uid, nil
}

func (s *Server) agentRegister(args []string) error {
	flags, rest, err := agentArgs(args, "pane kind account role", "")
	if err != nil {
		return err
	}
	name := strings.Join(rest, " ")
	if err := checkAgentName(name); err != nil {
		return err
	}
	uid, err := paneFlag(flags)
	if err != nil {
		return err
	}

	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	if owner, taken := s.agentNames()[name]; taken && owner != uid {
		return fmt.Errorf("an agent called %q already exists", name)
	}
	return s.withPane(uid, func(p *pane) error {
		a := p.agent
		if a == nil {
			a = &agent{state: agentUnknown, since: time.Now(), usage: -1, mail: mail{accepts: s.opts.agentTasks}}
			p.agent = a
		}
		a.name, a.named = name, true
		for flag, field := range map[string]*string{"kind": &a.kind, "account": &a.account, "role": &a.role} {
			if v, ok := flags[flag]; ok {
				*field = v
			}
		}
		return nil
	})
}

// agentReport applies what an agent's hooks say about it. A pane whose agent
// nobody registered gets one named after its kind. --from makes the change of
// state conditional on the present one. --for says what a blocked agent waits
// for; with --from blocked, only the end of that same thing unblocks it.
//
// A report from a session other than the one the pane has is either from a new
// agent, which takes the pane over, or from one that the pane's agent started.
// It is the second as long as the process of the pane's agent runs.
func (s *Server) agentReport(args []string) error {
	flags, rest, err := agentArgs(args, "pane kind session pid state from for usage resets-at message dir", "")
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("agent report: unexpected %q", rest[0])
	}
	uid, err := paneFlag(flags)
	if err != nil {
		return err
	}
	var state, from agentState
	if v, ok := flags["state"]; ok {
		if state, err = parseAgentState(v); err != nil {
			return err
		}
	}
	if v, ok := flags["from"]; ok {
		if from, err = parseAgentState(v); err != nil {
			return err
		}
	}
	usage, resetsAt := -1, int64(0)
	if v, ok := flags["usage"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || f < 0 {
			return fmt.Errorf("bad usage %q: want a percentage", v)
		}
		usage = int(math.Round(min(f, 100)))
	}
	if v, ok := flags["resets-at"]; ok {
		if resetsAt, err = strconv.ParseInt(v, 10, 64); err != nil {
			return fmt.Errorf("bad --resets-at %q: want Unix seconds", v)
		}
	}
	pid := 0
	if v, ok := flags["pid"]; ok {
		if pid, err = strconv.Atoi(v); err != nil || pid < 1 {
			return fmt.Errorf("bad --pid %q", v)
		}
	}
	kind, sid := flags["kind"], flags["session"]
	dir := printable(flags["dir"])
	repo := repoOf(dir)

	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	defer s.pumpMail()
	names := s.agentNames()
	return s.withPane(uid, func(p *pane) error {
		a := p.agent
		other := a != nil && sid != "" && a.session != "" && sid != a.session
		restarted := a != nil && a.state == agentExited
		if (other || restarted) && (state == "" || state == agentExited || from != "") {
			return nil // nothing a new agent starts with
		}
		if other && pid != a.pid && a.alive() {
			return nil
		}
		if a == nil {
			if state == "" || state == agentExited || from != "" {
				return nil
			}
			a = &agent{name: freeAgentName(names, uid, kind), usage: -1, mail: mail{accepts: s.opts.agentTasks}}
			p.agent = a
		}
		if other || restarted { // what the previous session left is not of this one
			a.usage, a.resetsAt, a.lastMessage, a.pid = -1, 0, "", 0
			a.draft, a.hops, a.nudge = false, 0, 0
			a.dir, a.repo, a.told = "", "", ""
			if kind != "" && kind != a.kind {
				a.accepts = s.opts.agentTasks // the user allowed another program
			}
			if kind != "" && kind != a.kind && !a.named {
				a.name = freeAgentName(names, uid, kind)
			}
		}
		if kind != "" {
			a.kind = kind
		}
		if sid != "" {
			a.session = sid
		}
		if pid != 0 {
			a.pid = pid
		}
		// In a subfolder it still works on the same project.
		if dir != "" && (repo == "" || repo != a.repo || !within(dir, a.dir)) {
			a.dir, a.repo = dir, repo
		}
		if usage >= 0 {
			a.usage, a.resetsAt = usage, resetsAt
		}
		if v, ok := flags["message"]; ok {
			a.lastMessage = printable(v)
		}
		if state == "" || from != "" && a.state != from {
			return nil
		}
		what := flags["for"]
		if from == agentBlocked && what != "" && a.waitsFor != "" && what != a.waitsFor {
			return nil
		}
		a.setState(state)
		a.waitsFor = what
		if state == agentExited {
			p.agentExited()
		}
		return nil
	})
}

// printable is s without the control characters that would act on the terminal
// it is printed to. An agent's answer can hold anything it read.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}

func (s *Server) agentInfos() []protocol.AgentInfo {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.dropDeadAgents()
	waiting := make(map[*agent]int)
	for _, t := range s.tasks {
		if t.state == taskWaiting {
			waiting[t.to]++
		}
	}
	infos := []protocol.AgentInfo{}
	s.eachPane(func(sess *session, win, idx int, p *pane) bool {
		a := p.agent
		if a == nil {
			return true
		}
		info := protocol.AgentInfo{
			Pane: p.uid, Name: a.name, Kind: a.kind, Account: a.account, Role: a.role, Dir: a.dir,
			State: string(a.state), Since: a.since.Unix(), ResetsAt: a.resetsAt,
			Session: sess.name, Window: win, WindowName: p.win.name, Index: idx,
		}
		if a.usage >= 0 {
			usage := a.usage
			info.Usage = &usage
		}
		info.Accepts, info.Waiting = a.accepts, waiting[a]
		if cur := a.current(); cur != nil {
			info.Task = cur.id
		}
		infos = append(infos, info)
		return true
	})
	return infos
}

func (s *Server) agentList(args []string) (string, error) {
	flags, rest, err := agentArgs(args, "", "json")
	if err != nil {
		return "", err
	}
	if len(rest) > 0 {
		return "", fmt.Errorf("agent list: unexpected %q", rest[0])
	}
	infos := s.agentInfos()
	if _, ok := flags["json"]; ok {
		b, err := json.Marshal(infos)
		return string(b), err
	}
	if len(infos) == 0 {
		return "(no agents)", nil
	}
	dash := func(v string) string {
		if v == "" {
			return "-"
		}
		return v
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tFOR\tUSAGE\tKIND\tACCOUNT\tROLE\tPANE\tTASKS\tDIR")
	for _, a := range infos {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s:%d.%d\t%s\t%s\n", a.Name, a.State,
			a.Age(time.Now()), a.UsageText(), dash(a.Kind), dash(a.Account), dash(a.Role),
			a.Session, a.Window, a.Index, dash(a.TasksText()), dash(a.Dir))
	}
	tw.Flush()
	return strings.TrimRight(b.String(), "\n"), nil
}

// defaultReadLines is how many lines `agent read` prints without --lines.
const defaultReadLines = 50

func (s *Server) agentRead(args []string) (string, error) {
	flags, rest, err := agentArgs(args, "lines", "last")
	if err != nil {
		return "", err
	}
	if len(rest) != 1 {
		return "", fmt.Errorf("agent read needs the name of one agent")
	}
	lines := defaultReadLines
	if v, ok := flags["lines"]; ok {
		if lines, err = strconv.Atoi(v); err != nil || lines < 1 {
			return "", fmt.Errorf("bad --lines %q: want a number above 0", v)
		}
	}
	var last string
	var view *vterm.Frozen
	if err := s.withAgent(rest[0], func(_ *session, _ int, p *pane) {
		last = p.agent.lastMessage
		if _, ok := flags["last"]; !ok {
			view = p.vt.Freeze()
		}
	}); err != nil {
		return "", err
	}
	if view == nil {
		return last, nil
	}
	return paneText(view, lines), nil
}

// paneText is the last n lines of a pane's scrollback and screen, without the
// blank ones below the text; all of them if n is 0.
func paneText(view *vterm.Frozen, n int) string {
	text := strings.TrimRight(extractText(view, 0, 0, math.MaxInt, view.Lines()-1), " \n")
	lines := strings.Split(text, "\n")
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// showSession moves cl to sess, under whatever name it has by now. It reports
// false if sess is gone.
func (s *Server) showSession(cl *client, sess *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, other := range s.sessions {
		if other == sess {
			cl.setSession(name)
			return true
		}
	}
	return false
}

// agentFocus shows the agent's pane to cl, whatever session it is in. It is the
// only agent command that moves the view.
func (s *Server) agentFocus(cl *client, args []string) error {
	if cl == nil {
		return fmt.Errorf("agent focus needs an attached client")
	}
	if len(args) != 1 {
		return fmt.Errorf("agent focus needs the name of one agent")
	}
	var target *session
	var name string
	if err := s.withAgent(args[0], func(sess *session, win int, p *pane) {
		target, name = sess, sess.name
		sess.cur = win
		if w := p.win; w.active != p.id {
			w.unzoom(sess.cols, sess.contentRows())
			w.active = p.id
		}
	}); err != nil {
		return err
	}
	if cl.session() != name {
		if !s.showSession(cl, target) {
			return fmt.Errorf("the session of %q just ended", args[0])
		}
		cl.mouse = mouseState{} // a half-finished drag belongs to the old session
		s.fitSessions()
	}
	s.markDirty(target)
	cl.reset()
	return nil
}
