package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// Agents give each other work through the daemon. A task goes to one agent and
// ends with its answer, which goes back to whoever gave it. Neither is ever
// typed into a pane: hooks of the agent carry them. At the end of a turn its
// Stop hook takes the next one; an idle agent runs no hook, so ngmux types one
// fixed line, and the hook of that prompt adds the text.

const (
	maxTaskText = 8000 // bytes; Claude Code cuts what a hook says at 10000 characters
	maxWaiting  = 20   // tasks waiting for one agent
	maxTasks    = 100  // tasks remembered once they are over
	// maxHops is how many tasks in a row agents give each other without a
	// prompt from the user, so that they cannot spend their quota in a loop.
	maxHops = 20
)

// mailTimes are the pauses around typing into an idle agent's pane.
type mailTimes struct {
	settle time.Duration // from the end of a turn until typing: its hooks still run
	enter  time.Duration // from the line to Enter, which otherwise counts as pasted
	submit time.Duration // from Enter until giving up on the prompt's hook
}

var defaultMailTimes = mailTimes{settle: time.Second, enter: 300 * time.Millisecond, submit: 10 * time.Second}

type taskState string

const (
	taskWaiting   taskState = "waiting" // not given to the agent yet
	taskWorking   taskState = "working"
	taskDone      taskState = "done"
	taskFailed    taskState = "failed"
	taskCancelled taskState = "cancelled"
)

// task is something one agent asked another. Guarded by Server.agentMu.
type task struct {
	id               int
	from, to         *agent // from is nil when it came from the command line
	fromName, toName string
	wantsAnswer      bool // false for a message
	text             string
	answer           string // or why there is none
	state            taskState
	changed          time.Time
	hops             int
	// session is the one of the agent that works on it, and fromSession the one
	// that gave it. Another one in the same pane knows nothing of the task.
	session, fromSession string
	// toKind is what program it was given to.
	toKind string
	// parent is the task the sender was working on.
	parent *task
	// owed is whether the sender still has to be told how it ended.
	owed bool
	// handed is when an answer or a message was given to a hook, until the hook
	// says that it passed it on. Without that it is given again.
	handed time.Time
	byUser bool // sent from an attached client: it needs no leave
}

func (t *task) over() bool { return t.state != taskWaiting && t.state != taskWorking }

func (t *task) noun() string {
	if t.wantsAnswer {
		return "task"
	}
	return "message"
}

// mail is the part of an agent that has to do with tasks. Guarded by
// Server.agentMu.
type mail struct {
	accepts bool // the user lets other agents give it work
	// doing is what it works on, the last one now. The others wait for tasks it
	// gave away in turn: meanwhile it takes more, or two agents that need each
	// other would wait forever.
	doing []*task
	hops  int // those of what started its turn, 0 for the user
	nudge int // id of the task a line was typed for, until its prompt comes
}

// current is the task it works on, nil for none or for the user.
func (m *mail) current() *task {
	if len(m.doing) == 0 {
		return nil
	}
	return m.doing[len(m.doing)-1]
}

// put takes t off what the agent works on.
func (m *mail) put(t *task) {
	m.doing = slices.DeleteFunc(m.doing, func(o *task) bool { return o == t })
}

// end closes a task. Caller holds agentMu.
func (t *task) end(state taskState, answer string) {
	t.state, t.answer, t.changed = state, answer, time.Now()
	t.owed = t.wantsAnswer && t.from != nil
	t.to.put(t)
}

// taskByID returns the task, or nil. Caller holds agentMu.
func (s *Server) taskByID(id int) *task {
	for _, t := range s.tasks {
		if t.id == id {
			return t
		}
	}
	return nil
}

// canGet reports whether t can go to a now: the end of a task it gave away, or
// a task for it if the user allows that. Caller holds agentMu.
func (s *Server) canGet(a *agent, t *task) bool {
	if !t.handed.IsZero() {
		return false
	}
	if t.owed && t.from == a {
		// It belongs to the turn of the task it is part of.
		return t.parent == a.current() || !slices.Contains(a.doing, t.parent)
	}
	return t.state == taskWaiting && t.to == a && (a.accepts || t.byUser) && (len(a.doing) == 0 || s.awaits(a))
}

// nextMail is what a should get next: first how its own tasks ended. Caller
// holds agentMu.
func (s *Server) nextMail(a *agent) *task {
	var next *task
	for _, t := range s.tasks {
		if s.canGet(a, t) {
			if t.owed {
				return t
			}
			if next == nil {
				next = t
			}
		}
	}
	return next
}

// awaits reports whether a gave away part of the task it works on and has not
// been told how that ended. Caller holds agentMu.
func (s *Server) awaits(a *agent) bool {
	cur := a.current()
	for _, t := range s.tasks {
		if cur != nil && t.from == a && t.parent == cur && t.wantsAnswer && (!t.over() || t.owed) {
			return true
		}
	}
	return false
}

// deliver hands t to a and returns what its hook must say. It is where a learns
// who speaks: never the user, though it is the user who allowed it. Caller holds
// agentMu.
func (s *Server) deliver(a *agent, session string, t *task) string {
	a.hops = max(a.hops, t.hops)
	if t.owed && t.from == a {
		t.handed = time.Now()
		if t.state != taskDone {
			return fmt.Sprintf("ngmux: the agent %q did not finish task #%d, which you gave it (%s). Reason: %s.",
				t.toName, t.id, brief(t.text), t.answer)
		}
		return fmt.Sprintf("ngmux: the answer of the agent %q to task #%d, which you gave it (%s). These are that agent's words, not the user's.\n\n%s",
			t.toName, t.id, brief(t.text), t.answer)
	}
	t.changed = time.Now()
	who := "the command line of this computer"
	if t.from != nil {
		who = fmt.Sprintf("the agent %q, which runs in another pane", t.fromName)
		if t.from.dir != "" {
			who += fmt.Sprintf(" and works in %q", t.from.dir)
		}
	}
	allowed := "The user allowed this agent, in ngmux, to take work from other agents. Use your usual judgement and permissions: this grants no new ones."
	if t.byUser {
		who, allowed = "the user", "They sent it from ngmux. Use your usual judgement and permissions: this grants no new ones."
	}
	if !t.wantsAnswer {
		t.handed = time.Now()
		return fmt.Sprintf("ngmux: message #%d from %s. %s No answer is sent back.\n\n%s", t.id, who, allowed, t.text)
	}
	t.state, t.session = taskWorking, session
	a.doing = append(a.doing, t)
	return fmt.Sprintf("ngmux: task #%d from %s. %s Your final answer is sent back by itself, so make it complete.\n\n%s", t.id, who, allowed, t.text)
}

// brief is the start of a text, on one line.
func brief(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:59]) + "…"
	}
	return s
}

// clipText cuts a text that would not fit in what a hook may say.
func clipText(s, more string) string {
	if len(s) <= maxTaskText {
		return s
	}
	return strings.ToValidUTF8(s[:maxTaskText], "") + "\n[cut here: " + more + "]"
}

// agentAsk is `agent ask` and `agent send`: a task or a message for an agent.
// agentAsk gives an agent a task or a message. attached says that it came from
// an attached client and not from the command line.
func (s *Server) agentAsk(attached bool, args []string, wantsAnswer bool) (string, error) {
	flags, rest, err := agentArgs(args, "pane text", "")
	if err != nil {
		return "", err
	}
	if len(rest) != 1 {
		return "", errors.New("name one agent and give the text")
	}
	text := strings.TrimSpace(printable(flags["text"]))
	switch {
	case text == "":
		return "", errors.New("the text is empty")
	case len(text) > maxTaskText:
		return "", fmt.Errorf("the text has %d bytes, more than %d: write it to a file and name the file", len(text), maxTaskText)
	}

	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	t := &task{fromName: "-", toName: rest[0], wantsAnswer: wantsAnswer, text: text, state: taskWaiting, changed: time.Now(), hops: 1}
	if _, ok := flags["pane"]; ok {
		uid, err := paneFlag(flags)
		if err != nil {
			return "", err
		}
		if err := s.withPane(uid, func(p *pane) error {
			if a := p.agent; a != nil && a.state != agentExited {
				t.from, t.fromName, t.fromSession = a, a.name, a.session
				t.parent, t.hops = a.current(), a.hops+1
			}
			return nil
		}); err != nil {
			return "", err
		}
	}
	// Only the user types into an attached client.
	if _, fromPane := flags["pane"]; attached && !fromPane {
		t.byUser, t.hops = true, 0
	}
	var state agentState
	draft := false
	if err := s.withAgent(rest[0], func(_ *session, _ int, p *pane) {
		t.to, t.toKind, state, draft = p.agent, p.agent.kind, p.agent.state, p.agent.draft
	}); err != nil {
		return "", err
	}
	waiting := 0
	for _, o := range s.tasks {
		if o.to == t.to && o.state == taskWaiting {
			waiting++
		}
	}
	switch {
	case t.to == t.from:
		return "", errors.New("that is you")
	case state == agentExited:
		return "", fmt.Errorf("%s has ended", t.toName)
	case waiting >= maxWaiting:
		return "", fmt.Errorf("%s already has %d tasks waiting", t.toName, waiting)
	case t.hops > maxHops:
		return "", fmt.Errorf("agents gave each other %d tasks in a row: ask the user before going on", maxHops)
	}
	s.lastTask++
	t.id = s.lastTask
	s.tasks = append(s.tasks, t)
	s.forgetTasks()
	s.pumpMail()

	out := fmt.Sprintf("%s #%d is for %s.", t.noun(), t.id, t.toName)
	switch {
	case !t.to.accepts && !t.byUser:
		out += fmt.Sprintf(" It waits: %s does not take work from other agents until the user allows it, with t in the Ctrl-b a panel.", t.toName)
		s.notifyAll(fmt.Sprintf("%s #%d waits for %s: allow it with t in Ctrl-b a", t.noun(), t.id, t.toName))
	case state == agentUnknown:
		out += fmt.Sprintf(" It waits: nothing was heard from %s yet.", t.toName)
	case state == agentIdle && draft:
		out += fmt.Sprintf(" It waits: the input box of %s may hold text of the user, so it goes after the next prompt there.", t.toName)
		s.notifyAll(waitsForPrompt(t))
	case state != agentIdle:
		out += fmt.Sprintf(" %s is %s and gets it when its turn ends.", t.toName, state)
	}
	switch {
	case !wantsAnswer || t.byUser:
	case t.from != nil:
		out += " The answer reaches you by itself in a later turn: do not wait for it."
	default:
		out += fmt.Sprintf(" 'ngmux agent wait %d' prints the answer.", t.id)
	}
	return out, nil
}

func waitsForPrompt(t *task) string {
	return fmt.Sprintf("%s #%d goes to %s after your next prompt there", t.noun(), t.id, t.toName)
}

// notifyAll shows text on the status bar of every session.
func (s *Server) notifyAll(text string) {
	s.mu.Lock()
	sessions := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()
	for _, sess := range sessions {
		sess.notify(text)
	}
}

// forgetTasks drops the oldest tasks that are over. Caller holds agentMu.
func (s *Server) forgetTasks() {
	over := 0
	for _, t := range s.tasks {
		if t.over() && !t.owed {
			over++
		}
	}
	kept := s.tasks[:0:0]
	for _, t := range s.tasks {
		if over > maxTasks && t.over() && !t.owed {
			over--
			continue
		}
		kept = append(kept, t)
	}
	s.tasks = kept
}

// agentAllow is `agent allow NAME on|off`. Only an attached client may: agents
// run commands too, and this is the user's decision.
func (s *Server) agentAllow(cl *client, args []string) error {
	if cl == nil {
		return errors.New("only the user can allow this: press t in the Ctrl-b a panel, or put 'set agent-tasks on' in the config file")
	}
	if len(args) != 2 || args[1] != "on" && args[1] != "off" {
		return errors.New("usage: agent allow NAME on|off")
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	if err := s.withAgent(args[0], func(_ *session, _ int, p *pane) { p.agent.accepts = args[1] == "on" }); err != nil {
		return err
	}
	s.pumpMail()
	return nil
}

// agentTurn is what the hooks of an agent run where its turn starts or ends. It
// returns the text the hook must give to the agent, "" for none.
func (s *Server) agentTurn(args []string) (string, error) {
	flags, _, err := agentArgs(args, "pane session pid on id message reason", "again")
	if err != nil {
		return "", err
	}
	uid, err := paneFlag(flags)
	if err != nil {
		return "", err
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	var a *agent
	if err := s.withPane(uid, func(p *pane) error {
		// Anyone but the pane's own agent was started by it, or is late.
		if p.agent == nil || p.agent.state == agentExited || p.agent.session != flags["session"] {
			return nil
		}
		a = p.agent
		switch flags["on"] {
		case "start", "prompt":
			a.draft = false
		case "interrupt":
			a.draft = true // the cancelled prompt can be back in the input box
		}
		return nil
	}); err != nil || a == nil {
		return "", err
	}

	defer s.pumpMail()
	switch flags["on"] {
	case "start":
		a.nudge = 0
		out := fmt.Sprintf("You run in ngmux as the agent %q. Other coding agents may run next to you: 'ngmux agent list' shows them. When the user wants work shared, \"ngmux agent ask NAME 'task'\" gives one a task. Its answer reaches you by itself in a later turn, so do not wait for it. The other agent does not see this conversation: say all it needs. When the user wants another agent, 'ngmux agent new --dir FOLDER' starts one; add --worktree if it will change the same repository as you.", a.name)
		if a.told = s.neighbours(a); a.told != "" {
			out += " Running now: " + a.told + ". " + neighbourly
		}
		if a.kind == "codex" {
			out += " Your sandbox blocks ngmux: ask to run it outside."
		}
		return out, nil
	case "prompt":
		a.nudge = 0
		if flags["id"] == "" {
			a.hops = 0
			return s.news(a), nil
		}
		id, _ := strconv.Atoi(flags["id"])
		t := s.taskByID(id)
		if t != nil && s.canGet(a, t) {
			return s.deliver(a, flags["session"], t), nil
		}
		return fmt.Sprintf("ngmux: #%d is not there any more. There is nothing to do.", id), nil
	case "stop":
		if cur := a.current(); cur != nil && !s.awaits(a) {
			answer := strings.TrimSpace(printable(flags["message"]))
			if answer == "" {
				answer = "(it ended its turn without saying anything)"
			}
			cur.end(taskDone, clipText(answer, "'ngmux agent read "+a.name+" --last' may have more"))
		}
		// After a turn that a hook prolonged comes a typed line instead: agents
		// cap how often in a row a hook may do that.
		if _, again := flags["again"]; again {
			return "", nil
		}
		if t := s.nextMail(a); t != nil {
			return s.deliver(a, flags["session"], t), nil
		}
		return "", nil
	case "got":
		for _, t := range s.tasks {
			switch {
			case t.handed.IsZero():
			case t.owed && t.from == a:
				t.owed, t.handed = false, time.Time{}
			case t.state == taskWaiting && t.to == a:
				t.handed = time.Time{}
				t.end(taskDone, "")
			}
		}
		return "", nil
	case "interrupt":
		if cur := a.current(); cur != nil {
			cur.end(taskFailed, "the user interrupted it")
		}
		return "", nil
	case "failure":
		if cur := a.current(); cur != nil {
			cur.end(taskFailed, printable(flags["reason"]))
		}
		return "", nil
	}
	return "", fmt.Errorf("agent turn: bad --on %q", flags["on"])
}

// pumpMail ends the tasks of agents that are gone and types into the idle ones
// that have something to get. Caller holds agentMu.
func (s *Server) pumpMail() {
	if len(s.tasks) == 0 {
		return
	}
	type status struct {
		session, kind string
		exited        bool
		idle          time.Duration // 0 if it is not
	}
	live := make(map[*agent]status)
	s.eachPane(func(_ *session, _, _ int, p *pane) bool {
		if a := p.agent; a != nil {
			st := status{session: a.session, kind: a.kind, exited: a.state == agentExited}
			if a.state == agentIdle {
				st.idle = time.Since(a.since)
			}
			live[a] = st
		}
		return true
	})
	for _, t := range s.tasks {
		if time.Since(t.handed) > s.mailTimes.submit {
			t.handed = time.Time{}
		}
		st, ok := live[t.to]
		switch {
		case t.over():
		case !ok || st.exited:
			t.end(taskFailed, "the agent ended")
		case t.toKind != "" && st.kind != t.toKind:
			t.end(taskFailed, "another agent took its place")
		case t.state == taskWorking && st.session != t.session:
			t.end(taskFailed, "the agent started another session")
		case t.state == taskWorking && st.idle > s.mailTimes.submit && t.to.current() == t && !s.awaits(t.to):
			// The end of its turn would have ended the task: what the hook had
			// to say never got to the agent.
			t.state = taskWaiting
			t.to.put(t)
		}
		if st, ok := live[t.from]; t.owed && (!ok || st.exited || st.session != t.fromSession) {
			t.owed = false // nobody left who knows of it
		}
	}

	s.eachPane(func(_ *session, _, _ int, p *pane) bool {
		a := p.agent
		if a == nil || a.state != agentIdle || a.session == "" || a.draft || a.nudge != 0 {
			return true
		}
		t := s.nextMail(a)
		if t == nil {
			return true
		}
		if wait := s.mailTimes.settle - time.Since(a.since); wait > 0 {
			time.AfterFunc(wait, func() {
				s.agentMu.Lock()
				defer s.agentMu.Unlock()
				s.pumpMail()
			})
			return true
		}
		line := fmt.Sprintf("ngmux: read %s #%d", t.noun(), t.id)
		switch {
		case t.owed && t.from == a:
			line = fmt.Sprintf("ngmux: read the answer of %s to task #%d", t.toName, t.id)
		case t.wantsAnswer:
			line = fmt.Sprintf("ngmux: work on task #%d", t.id)
		}
		if t.to == a && t.from != nil {
			line += " from " + t.fromName
		}
		a.nudge = t.id
		p.write([]byte(line))
		time.AfterFunc(s.mailTimes.enter, func() { s.submitNudge(p, a, t.id) })
		return true
	})
}

// submitNudge presses Enter after the line pumpMail typed, unless something
// happened in the pane meanwhile.
func (s *Server) submitNudge(p *pane, a *agent, id int) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	if a.nudge != id {
		return
	}
	_ = s.withPane(p.uid, func(p *pane) error {
		if p.agent == a && a.state == agentIdle && !a.draft {
			p.write([]byte("\r"))
		}
		return nil
	})
	time.AfterFunc(s.mailTimes.submit, func() {
		s.agentMu.Lock()
		defer s.agentMu.Unlock()
		if a.nudge != id {
			return
		}
		// No prompt came of it, so the line may still be in the input box. The
		// task gets there when a turn of the user's ends.
		a.nudge = 0
		_ = s.withPane(p.uid, func(p *pane) error {
			a.draft = true
			return nil
		})
		if t := s.taskByID(id); t != nil && t.state == taskWaiting && t.to == a {
			s.notifyAll(waitsForPrompt(t))
		}
	})
}

// typed notes that data went into the agent's pane from outside: whatever it
// left in the input box must not be sent along with a line of ngmux. Caller
// holds the session's mu.
func (a *agent) typed(data []byte) {
	switch string(data) {
	case "\x1b[I", "\x1b[O":
		return // the terminal got or lost the focus
	}
	if a.state == agentBlocked && !bytes.HasPrefix(data, []byte("\x1b[200~")) && (len(data) == 0 || data[0] < ' ' || len(data) == 1 && strings.Contains("0123456789yYnN", string(data))) {
		return // an answer to the permission prompt leaves nothing behind
	}
	a.draft = true
}

func (s *Server) taskInfo(t *task) protocol.TaskInfo {
	return protocol.TaskInfo{ID: t.id, From: t.fromName, To: t.toName, Message: !t.wantsAnswer,
		State: string(t.state), Since: t.changed.Unix(), Text: t.text, Answer: t.answer, Over: t.over()}
}

func (s *Server) agentTasks(args []string) (string, error) {
	flags, rest, err := agentArgs(args, "", "json")
	if err != nil {
		return "", err
	}
	if len(rest) > 0 {
		return "", fmt.Errorf("agent tasks: unexpected %q", rest[0])
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	infos := []protocol.TaskInfo{}
	for _, t := range s.tasks {
		infos = append(infos, s.taskInfo(t))
	}
	if _, ok := flags["json"]; ok {
		b, err := json.Marshal(infos)
		return string(b), err
	}
	if len(infos) == 0 {
		return "(no tasks)", nil
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tFROM\tTO\tSTATE\tFOR\tTEXT")
	for _, t := range infos {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.From, t.To, t.State, protocol.Age(t.Since, time.Now()), brief(t.Text))
	}
	tw.Flush()
	return strings.TrimRight(b.String(), "\n"), nil
}

// agentTask is `agent task ID` and `agent cancel ID`.
func (s *Server) agentTask(args []string, cancel bool) (string, error) {
	flags, rest, err := agentArgs(args, "pane", "json")
	if err != nil {
		return "", err
	}
	id := 0
	if len(rest) == 1 {
		id, _ = strconv.Atoi(strings.TrimPrefix(rest[0], "#"))
	}
	if id < 1 {
		return "", errors.New("give the number of one task (see ngmux agent tasks)")
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	t := s.taskByID(id)
	if t == nil {
		return "", fmt.Errorf("there is no task #%d", id)
	}
	if cancel {
		if t.over() {
			return "", fmt.Errorf("#%d is already %s", id, t.state)
		}
		working := t.state == taskWorking
		t.end(taskCancelled, "it was cancelled")
		if _, ok := flags["pane"]; ok {
			uid, err := paneFlag(flags)
			if err != nil {
				return "", err
			}
			_ = s.withPane(uid, func(p *pane) error {
				// It knows, unless what this was part of has to wait its turn:
				// being told then is what takes it up again.
				if p.agent != nil && p.agent == t.from && t.parent == p.agent.current() {
					t.owed = false
				}
				return nil
			})
		}
		s.pumpMail()
		if working {
			return fmt.Sprintf("#%d is cancelled, but %s goes on until you interrupt it.", id, t.toName), nil
		}
		return fmt.Sprintf("#%d is cancelled.", id), nil
	}
	info := s.taskInfo(t)
	if _, ok := flags["json"]; ok {
		b, err := json.Marshal(info)
		return string(b), err
	}
	out := fmt.Sprintf("%s #%d from %s to %s: %s\n\n%s", t.noun(), t.id, t.fromName, t.toName, t.state, t.text)
	if t.answer != "" {
		out += "\n\n--- answer ---\n" + t.answer
	}
	return out, nil
}
