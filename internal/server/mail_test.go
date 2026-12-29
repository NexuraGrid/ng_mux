package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// twoAgents is a server with the agents a and b, idle, in windows of their own.
// b takes work from others.
func twoAgents(t testing.TB) (srv *Server, a, b *fakePane) {
	t.Helper()
	srv, ff, _ := setupSession(t)
	srv.mailTimes = mailTimes{enter: 10 * time.Millisecond, submit: time.Minute}
	a = ff.last()
	exec(t, srv, "new-window")
	b = ff.last()
	for name, fp := range map[string]*fakePane{"a": a, "b": b} {
		exec(t, srv, fmt.Sprintf("agent register %s --pane %d --kind claude", name, fp.p.uid))
		report(t, srv, fp, "--session s-"+name+" --state idle")
	}
	allow(t, srv, "b", "on")
	return srv, a, b
}

func allow(t testing.TB, srv *Server, name, on string) {
	t.Helper()
	if _, err := srv.execCommand(testClient("0"), "agent allow "+name+" "+on); err != nil {
		t.Fatal(err)
	}
}

// turn is what a hook does: it takes what there is and says that it passed it on.
func turn(t testing.TB, srv *Server, fp *fakePane, name, args string) string {
	t.Helper()
	got := lostTurn(t, srv, fp, name, args)
	if got != "" {
		lostTurn(t, srv, fp, name, "--on got")
	}
	return got
}

// lostTurn is a hook that ends before it passes on what it got.
func lostTurn(t testing.TB, srv *Server, fp *fakePane, name, args string) string {
	t.Helper()
	return exec(t, srv, fmt.Sprintf("agent turn --pane %d --session s-%s %s", fp.p.uid, name, args))
}

func ask(t testing.TB, srv *Server, from *fakePane, to, text string) string {
	t.Helper()
	return exec(t, srv, fmt.Sprintf("agent ask %s --pane %d --text '%s'", to, from.p.uid, text))
}

func taskOf(t testing.TB, srv *Server, id int) (info protocol.TaskInfo) {
	t.Helper()
	if err := json.Unmarshal([]byte(exec(t, srv, fmt.Sprintf("agent task %d --json", id))), &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func wantTask(t testing.TB, srv *Server, id int, state, answer string) {
	t.Helper()
	if got := taskOf(t, srv, id); got.State != state || !strings.Contains(got.Answer, answer) {
		t.Fatalf("task = %+v, want it %s with %q", got, state, answer)
	}
}

func wantText(t testing.TB, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Fatalf("got %q, want it to have %q", got, w)
		}
	}
}

func wantTyped(t testing.TB, fp *fakePane, want string) {
	t.Helper()
	waitFor(t, func() bool { return fp.pt.sentToChild() == want }, 2*time.Second)
	if got := fp.pt.sentToChild(); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// wantUntouched checks that nothing gets typed, for long enough to notice.
func wantUntouched(t testing.TB, fp *fakePane, why string) {
	t.Helper()
	time.Sleep(60 * time.Millisecond)
	if got := fp.pt.sentToChild(); got != "" {
		t.Fatalf("%s: typed %q", why, got)
	}
}

// The whole way: a asks b, both idle and in different windows, and is told.
func TestTaskRoundTrip(t *testing.T) {
	srv, a, b := twoAgents(t)
	wantText(t, ask(t, srv, a, "b", "count the files"), "task #1 is for b", "reaches you by itself")
	wantTyped(t, b, "ngmux: work on task #1 from a\r")

	wantText(t, turn(t, srv, b, "b", "--on prompt --id 1"), `task #1 from the agent "a"`, "The user allowed", "count the files")
	report(t, srv, b, "--session s-b --state working")
	wantTask(t, srv, 1, "working", "")
	for _, ag := range agentsOf(t, srv) {
		if ag.Name == "b" && ag.TasksText() != "#1" {
			t.Fatalf("b = %+v, want it on task 1", ag)
		}
	}

	if got := turn(t, srv, b, "b", "--on stop --message 'there are \x1b[2J42'"); got != "" {
		t.Fatalf("b was given %q after its only task", got)
	}
	report(t, srv, b, "--session s-b --state idle")
	wantTask(t, srv, 1, "done", "there are [2J42")

	wantTyped(t, a, "ngmux: read the answer of b to task #1\r")
	wantText(t, turn(t, srv, a, "a", "--on prompt --id 1"), `answer of the agent "b"`, "not the user", "there are [2J42")
	report(t, srv, a, "--session s-a --state working")
	turn(t, srv, a, "a", "--on stop --message thanks")
	report(t, srv, a, "--session s-a --state idle")
	time.Sleep(40 * time.Millisecond)
	wantTyped(t, a, "ngmux: read the answer of b to task #1\r")
}

// A busy agent gets it at the end of its turn, without typing.
func TestTaskAtTheEndOfATurn(t *testing.T) {
	srv, a, b := twoAgents(t)
	report(t, srv, b, "--session s-b --state working")
	wantText(t, ask(t, srv, a, "b", "one"), "b is working")
	exec(t, srv, fmt.Sprintf("agent send b --pane %d --text two", a.p.uid))
	wantText(t, turn(t, srv, b, "b", "--on stop --message mine"), "task #1", "one")
	// The turn goes on, so its end is that of the task.
	if got := turn(t, srv, b, "b", "--on stop --again --message 'did one'"); got != "" {
		t.Fatalf("got %q from a turn a hook already prolonged", got)
	}
	wantTask(t, srv, 1, "done", "did one")
	report(t, srv, b, "--session s-b --state idle")
	wantTyped(t, b, "ngmux: read message #2 from a\r")
	wantText(t, turn(t, srv, b, "b", "--on prompt --id 2"), "message #2", "two", "No answer is sent back")
	wantTask(t, srv, 2, "done", "")
}

func TestTaskIsNeverTyped(t *testing.T) {
	for _, state := range []string{"blocked", "limited", "working"} {
		srv, a, b := twoAgents(t)
		report(t, srv, b, "--session s-b --state "+state)
		ask(t, srv, a, "b", "x")
		wantUntouched(t, b, state)
	}

	// Nor to an agent whose hooks said nothing.
	srv, ff, _ := setupSession(t)
	srv.mailTimes = mailTimes{enter: time.Millisecond, submit: time.Minute}
	exec(t, srv, fmt.Sprintf("agent register c --pane %d", ff.last().p.uid))
	allow(t, srv, "c", "on")
	wantText(t, exec(t, srv, "agent ask c --text x"), "nothing was heard")
	wantUntouched(t, ff.last(), "unknown")

	// Nor over what the user typed, until that is sent.
	srv, a, b := twoAgents(t)
	sess := srv.sessionByName("0")
	sess.input([]byte("dear b"))
	ask(t, srv, a, "b", "x")
	time.Sleep(60 * time.Millisecond)
	if got := b.pt.sentToChild(); got != "dear b" {
		t.Fatalf("typed over the user's text: %q", got)
	}
	turn(t, srv, b, "b", "--on prompt")
	report(t, srv, b, "--session s-b --state working")
	report(t, srv, b, "--session s-b --state idle")
	wantTyped(t, b, "dear bngmux: work on task #1 from a\r")
}

// Enter is not pressed if the user types between the line and it, and an agent
// that takes no notice is not typed to again.
func TestTaskLineIsNotInsisted(t *testing.T) {
	srv, a, b := twoAgents(t)
	srv.mailTimes = mailTimes{enter: 50 * time.Millisecond, submit: 20 * time.Millisecond}
	ask(t, srv, a, "b", "x")
	srv.sessionByName("0").input([]byte("w"))
	time.Sleep(200 * time.Millisecond)
	if got := b.pt.sentToChild(); got != "ngmux: work on task #1 from aw" {
		t.Fatalf("typed %q", got)
	}

	srv, a, b = twoAgents(t)
	srv.mailTimes = mailTimes{enter: time.Millisecond, submit: time.Millisecond}
	ask(t, srv, a, "b", "x")
	time.Sleep(60 * time.Millisecond)
	report(t, srv, b, "--session s-b --state idle")
	wantTyped(t, b, "ngmux: work on task #1 from a\r")
	wantText(t, turn(t, srv, b, "b", "--on stop"), "task #1")
}

// Only the user, with an attached client, lets an agent take work.
func TestTaskNeedsPermission(t *testing.T) {
	srv, a, b := twoAgents(t)
	execErr(t, srv, "agent allow a on", "only the user")
	wantText(t, ask(t, srv, b, "a", "x"), "does not take work", "Ctrl-b a")
	wantUntouched(t, a, "not allowed")
	if got := turn(t, srv, a, "a", "--on stop"); got != "" {
		t.Fatalf("not allowed, and got %q", got)
	}
	wantText(t, turn(t, srv, a, "a", "--on prompt --id 1"), "nothing to do")
	allow(t, srv, "a", "on")
	wantTyped(t, a, "ngmux: work on task #1 from b\r")

	// The answer needs none: a asked for it.
	allow(t, srv, "a", "off")
	ask(t, srv, a, "b", "y")
	turn(t, srv, b, "b", "--on prompt --id 2")
	turn(t, srv, b, "b", "--on stop --message fine")
	wantText(t, turn(t, srv, a, "a", "--on stop"), "fine")
}

func TestTaskFails(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		end       func(srv *Server, b *fakePane)
	}{
		{"interrupted", "interrupted", func(srv *Server, b *fakePane) { turn(t, srv, b, "b", "--on interrupt") }},
		{"quota", "ran out", func(srv *Server, b *fakePane) { turn(t, srv, b, "b", "--on failure --reason 'it ran out of quota'") }},
		{"replaced", "took its place", func(srv *Server, b *fakePane) {
			report(t, srv, b, "--kind codex --session s-c --state idle")
		}},
		{"exited", "ended", func(srv *Server, b *fakePane) { report(t, srv, b, "--session s-b --state exited") }},
		{"cleared", "another session", func(srv *Server, b *fakePane) { report(t, srv, b, "--session s-c --state idle") }},
		{"closed", "ended", func(srv *Server, b *fakePane) {
			// Noticed with nobody attached and nothing else happening.
			exec(t, srv, "kill-window -t 0:1")
			srv.lastSweep = time.Time{}
			srv.tick()
		}},
		{"cancelled", "cancelled", func(srv *Server, b *fakePane) { exec(t, srv, "agent cancel 1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, a, b := twoAgents(t)
			ask(t, srv, a, "b", "x")
			turn(t, srv, b, "b", "--on prompt --id 1")
			report(t, srv, b, "--session s-b --state working")
			tc.end(srv, b)
			if got := taskOf(t, srv, 1); !got.Over || got.State == "done" || !strings.Contains(got.Answer, tc.why) {
				t.Fatalf("task = %+v", got)
			}
			wantText(t, turn(t, srv, a, "a", "--on stop"), "did not finish task #1", tc.why)
		})
	}
}

// Whoever shares its task ends its turn to wait: that is not its answer.
func TestTaskSharedFurther(t *testing.T) {
	srv, a, b := twoAgents(t)
	allow(t, srv, "a", "on")
	exec(t, srv, "agent ask a --text big")
	turn(t, srv, a, "a", "--on prompt --id 1")
	ask(t, srv, a, "b", "half")
	turn(t, srv, a, "a", "--on stop --message 'waiting for b'")
	report(t, srv, a, "--session s-a --state idle")
	wantTask(t, srv, 1, "working", "")
	turn(t, srv, b, "b", "--on prompt --id 2")
	turn(t, srv, b, "b", "--on stop --message 'half done'")
	wantText(t, turn(t, srv, a, "a", "--on prompt --id 2"), "half done")
	turn(t, srv, a, "a", "--on stop --message 'all done'")
	wantTask(t, srv, 1, "done", "all done")
}

func TestTaskLimits(t *testing.T) {
	srv, a, b := twoAgents(t)
	allow(t, srv, "a", "on")
	for _, tc := range []struct{ line, want string }{
		{"agent ask nobody --text x", "no agent"},
		{fmt.Sprintf("agent ask a --pane %d --text x", a.p.uid), "that is you"},
		{"agent ask b --text ' '", "empty"},
		{"agent ask b --text " + strings.Repeat("x", maxTaskText+1), "write it to a file"},
		{"agent ask b", "empty"},
		{"agent task 9", "no task"},
		{"agent cancel x", "number"},
	} {
		execErr(t, srv, tc.line, tc.want)
	}

	// a and b go on giving each other work, until the user speaks.
	panes, names := []*fakePane{a, b}, []string{"a", "b"}
	give := func(i int) error {
		_, err := srv.execCommand(nil, fmt.Sprintf("agent ask %s --pane %d --text x", names[1-i%2], panes[i%2].p.uid))
		return err
	}
	i := 0
	for ; i < 2*maxHops; i++ {
		if err := give(i); err != nil {
			wantText(t, err.Error(), "ask the user")
			break
		}
		to := 1 - i%2
		turn(t, srv, panes[to], names[to], fmt.Sprintf("--on prompt --id %d", i+1))
		turn(t, srv, panes[i%2], names[i%2], "--on interrupt")
	}
	if i != maxHops {
		t.Fatalf("stopped after %d tasks, want %d", i, maxHops)
	}
	turn(t, srv, panes[i%2], names[i%2], "--on prompt")
	if err := give(i); err != nil {
		t.Fatalf("after a prompt of the user: %v", err)
	}
}

func TestTaskQueueIsBounded(t *testing.T) {
	srv, _, b := twoAgents(t)
	report(t, srv, b, "--session s-b --state working")
	for range maxWaiting {
		exec(t, srv, "agent ask b --text x")
	}
	execErr(t, srv, "agent ask b --text x", "tasks waiting")
	for i := range maxWaiting {
		exec(t, srv, fmt.Sprintf("agent cancel %d", i+1))
	}
	for range maxTasks {
		exec(t, srv, "agent send b --text x")
		turn(t, srv, b, "b", "--on stop")
	}
	exec(t, srv, "agent send b --text x")
	if n := strings.Count(exec(t, srv, "agent tasks"), "\n"); n != maxTasks+1 {
		t.Fatalf("%d tasks remembered, want %d and the one waiting", n, maxTasks)
	}
}

// What an agent started by the pane's own says about turns is not of the pane.
func TestTurnOfAnotherSession(t *testing.T) {
	srv, a, b := twoAgents(t)
	ask(t, srv, a, "b", "x")
	for _, on := range []string{"prompt --id 1", "stop --message no", "interrupt", "start"} {
		if got := turn(t, srv, b, "nested", "--on "+on); got != "" {
			t.Fatalf("%s: a nested agent got %q", on, got)
		}
	}
	wantTask(t, srv, 1, "waiting", "")
	wantText(t, turn(t, srv, b, "b", "--on start"), `the agent "b"`, "ngmux agent ask")
}

func TestAgentTasksOption(t *testing.T) {
	srv, ff := newTestServerWith(t, func(o *sessionOpts) { o.agentTasks = true })
	if _, err := srv.getOrCreateSession("0"); err != nil {
		t.Fatal(err)
	}
	report(t, srv, ff.last(), "--kind claude --session s-a --state idle")
	if !oneAgent(t, srv).Accepts {
		t.Fatal("set agent-tasks on does not reach a new agent")
	}
}

// Agents that need each other must not wait for each other forever.
func TestTasksInACircle(t *testing.T) {
	// b asks back whoever gave it the task.
	srv, a, b := twoAgents(t)
	allow(t, srv, "a", "on")
	exec(t, srv, "agent ask a --text big")
	turn(t, srv, a, "a", "--on prompt --id 1")
	ask(t, srv, a, "b", "half")
	turn(t, srv, a, "a", "--on stop --message 'waiting for b'")
	turn(t, srv, b, "b", "--on prompt --id 2")
	ask(t, srv, b, "a", "which half?")
	turn(t, srv, b, "b", "--on stop --message 'waiting for a'")
	wantText(t, turn(t, srv, a, "a", "--on prompt --id 3"), "which half?")
	turn(t, srv, a, "a", "--on stop --message left")
	wantText(t, turn(t, srv, b, "b", "--on prompt --id 3"), "left")
	turn(t, srv, b, "b", "--on stop --message 'left half done'")
	wantText(t, turn(t, srv, a, "a", "--on prompt --id 2"), "left half done")
	turn(t, srv, a, "a", "--on stop --message 'all done'")
	for id, answer := range map[int]string{1: "all done", 2: "left half done", 3: "left"} {
		wantTask(t, srv, id, "done", answer)
	}

	// Two tasks of their own, each in need of the other agent. The answer to the
	// first one comes while a is on b's, and waits for its turn.
	srv, a, b = twoAgents(t)
	allow(t, srv, "a", "on")
	exec(t, srv, "agent ask a --text A")
	exec(t, srv, "agent ask b --text B")
	turn(t, srv, a, "a", "--on prompt --id 1")
	turn(t, srv, b, "b", "--on prompt --id 2")
	ask(t, srv, a, "b", "A2")
	ask(t, srv, b, "a", "B2")
	wantText(t, turn(t, srv, a, "a", "--on stop"), "B2")
	wantText(t, turn(t, srv, b, "b", "--on stop"), "A2")
	wantText(t, turn(t, srv, b, "b", "--on stop --message A2-done"))
	wantText(t, turn(t, srv, a, "a", "--on stop --message B2-done"), "A2-done")
	turn(t, srv, a, "a", "--on stop --message A-done")
	wantText(t, turn(t, srv, b, "b", "--on prompt --id 4"), "B2-done")
	turn(t, srv, b, "b", "--on stop --message B-done")
	for id, answer := range map[int]string{1: "A-done", 2: "B-done", 3: "A2-done", 4: "B2-done"} {
		wantTask(t, srv, id, "done", answer)
	}
}

func TestWaitingTaskOfAnAgentThatEnds(t *testing.T) {
	srv, a, b := twoAgents(t)
	report(t, srv, b, "--session s-b --state working")
	ask(t, srv, a, "b", "x")
	report(t, srv, b, "--session s-b --state exited")
	wantTask(t, srv, 1, "failed", "ended")
	report(t, srv, b, "--kind claude --session s-c --state idle")
	wantUntouched(t, b, "the next session")
	wantText(t, turn(t, srv, a, "a", "--on stop"), "did not finish")
}

// The answer is for the session that asked, not for the next one in its pane.
func TestAnswerToASessionThatIsGone(t *testing.T) {
	srv, a, b := twoAgents(t)
	ask(t, srv, a, "b", "x")
	turn(t, srv, b, "b", "--on prompt --id 1")
	report(t, srv, a, "--kind codex --session s-new --state idle")
	turn(t, srv, b, "b", "--on stop --message fine")
	wantUntouched(t, a, "another session")
	wantTask(t, srv, 1, "done", "fine")
}

// The daemon gave the task to a hook that had no time left to pass it on.
func TestTaskLostOnTheWay(t *testing.T) {
	srv, a, b := twoAgents(t)
	report(t, srv, b, "--session s-b --state working")
	ask(t, srv, a, "b", "x")
	wantText(t, turn(t, srv, b, "b", "--on stop"), "task #1")
	srv.agentMu.Lock()
	srv.mailTimes.submit = time.Millisecond
	srv.agentMu.Unlock()
	report(t, srv, b, "--session s-b --state idle")
	time.Sleep(5 * time.Millisecond)
	srv.sweepAgents()
	wantTyped(t, b, "ngmux: work on task #1 from a\r")
}

func TestTextTypedWhileBlocked(t *testing.T) {
	for keys, want := range map[string]bool{"y": false, "\r": false, "2": false, "\x1b[B": false, "h": true, "half": true, "\x1b[200~half\x1b[201~": true} {
		a := &agent{state: agentBlocked}
		if a.typed([]byte(keys)); a.draft != want {
			t.Errorf("%q: draft = %v", keys, a.draft)
		}
	}
}

// An agent that cancels part of an earlier task, while on a newer one, still
// gets back to the earlier one.
func TestCancelPartOfAnEarlierTask(t *testing.T) {
	srv, a, b := twoAgents(t)
	allow(t, srv, "a", "on")
	report(t, srv, b, "--session s-b --state working")
	exec(t, srv, "agent ask a --text first")
	turn(t, srv, a, "a", "--on prompt --id 1")
	ask(t, srv, a, "b", "part")
	exec(t, srv, "agent ask a --text second")
	wantText(t, turn(t, srv, a, "a", "--on stop"), "second")
	exec(t, srv, fmt.Sprintf("agent cancel 2 --pane %d", a.p.uid))
	wantText(t, turn(t, srv, a, "a", "--on stop --message 'second done'"), "did not finish task #2")
	wantTask(t, srv, 1, "working", "")
	if got := turn(t, srv, a, "a", "--on stop --message 'first done'"); got != "" {
		t.Fatalf("got %q", got)
	}
	wantTask(t, srv, 1, "done", "first done")
	wantTask(t, srv, 3, "done", "second done")
}

func TestAnswerAndMessageLostOnTheWay(t *testing.T) {
	srv, a, b := twoAgents(t)
	ask(t, srv, a, "b", "x")
	report(t, srv, a, "--session s-a --state working")
	turn(t, srv, b, "b", "--on prompt --id 1")
	turn(t, srv, b, "b", "--on stop --message fine")
	exec(t, srv, fmt.Sprintf("agent send b --pane %d --text news", a.p.uid))
	report(t, srv, b, "--session s-b --state working")

	wantText(t, lostTurn(t, srv, a, "a", "--on stop"), "fine")
	wantText(t, lostTurn(t, srv, b, "b", "--on stop"), "news")
	if got := lostTurn(t, srv, a, "a", "--on stop") + lostTurn(t, srv, b, "b", "--on stop"); got != "" {
		t.Fatalf("given again at once: %q", got)
	}
	srv.agentMu.Lock()
	for _, task := range srv.tasks {
		task.handed = task.handed.Add(-time.Hour)
	}
	srv.pumpMail()
	srv.agentMu.Unlock()
	wantText(t, turn(t, srv, a, "a", "--on stop"), "fine")
	wantText(t, turn(t, srv, b, "b", "--on stop"), "news")
	wantTask(t, srv, 2, "done", "")
	if got := turn(t, srv, a, "a", "--on stop") + turn(t, srv, b, "b", "--on stop"); got != "" {
		t.Fatalf("given twice: %q", got)
	}
}

func TestAskSaysWhyItWaits(t *testing.T) {
	srv, a, _ := twoAgents(t)
	sess := srv.sessionByName("0")
	sess.input([]byte("dear b"))
	wantText(t, ask(t, srv, a, "b", "x"), "may hold text", "next prompt")
	sess.mu.Lock()
	defer sess.mu.Unlock()
	wantText(t, sess.message, "after your next prompt")
}

// A task from the panel is the user's own, so it needs no leave to reach an
// agent. The command line is open to agents, so from there it still does.
func TestTaskFromTheUserNeedsNoLeave(t *testing.T) {
	srv, _, b := twoAgents(t)
	exec(t, srv, "agent send b --text 'from a command'")
	if _, err := srv.execCommand(nil, "agent allow b off"); err == nil {
		t.Fatal("allow needs the user")
	}
	srv.agentMu.Lock()
	b.p.agent.accepts = false
	srv.agentMu.Unlock()
	out, err := srv.execCommand(&client{}, "agent ask b --text 'fix the login'")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "allows it") || strings.Contains(out, "agent wait") {
		t.Fatalf("out = %q", out)
	}
	got := turn(t, srv, b, "b", "--on prompt --id 2")
	wantText(t, got, "task #2 from the user", "fix the login")
	if strings.Contains(got, "from a command") || strings.Contains(got, "allowed this agent") {
		t.Fatalf("got %q", got)
	}
	if a := agentNamed(t, srv, "b"); a.Accepts {
		t.Fatal("sending a task changed what the agent accepts")
	}
}
