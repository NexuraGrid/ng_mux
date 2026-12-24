package server

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

func agentsOf(t testing.TB, srv *Server) []protocol.AgentInfo {
	t.Helper()
	var out []protocol.AgentInfo
	if err := json.Unmarshal([]byte(exec(t, srv, "agent list --json")), &out); err != nil {
		t.Fatalf("agent list --json: %v", err)
	}
	return out
}

func oneAgent(t testing.TB, srv *Server) protocol.AgentInfo {
	t.Helper()
	as := agentsOf(t, srv)
	if len(as) != 1 {
		t.Fatalf("got %d agents, want 1: %+v", len(as), as)
	}
	return as[0]
}

func execErr(t testing.TB, srv *Server, line, want string) {
	t.Helper()
	_, err := srv.execCommand(nil, line)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("execCommand(%q) error = %v, want it to mention %q", line, err, want)
	}
}

// report runs `agent report` for a pane.
func report(t testing.TB, srv *Server, fp *fakePane, args string) {
	t.Helper()
	exec(t, srv, fmt.Sprintf("agent report --pane %d %s", fp.p.uid, args))
}

func TestAgentRegisterAndList(t *testing.T) {
	srv, ff, _ := setupSession(t)
	uid := ff.last().p.uid
	if got := exec(t, srv, "agent list --json"); got != "[]" {
		t.Fatalf("empty list = %q, want []", got)
	}
	exec(t, srv, fmt.Sprintf("agent register backend --pane %d --kind claude --account personal --role writer", uid))
	a := oneAgent(t, srv)
	if a.Pane != uid || a.Name != "backend" || a.Kind != "claude" || a.Account != "personal" ||
		a.Role != "writer" || a.State != "unknown" || a.Session != "0" || a.Usage != nil {
		t.Fatalf("agent = %+v", a)
	}
	text := exec(t, srv, "agent list")
	for _, want := range []string{"backend", "claude", "personal", "unknown", "0:0.0"} {
		if !strings.Contains(text, want) {
			t.Errorf("agent list %q lacks %q", text, want)
		}
	}
	// Registering the same pane again renames it and keeps its state.
	report(t, srv, ff.last(), "--state working")
	exec(t, srv, fmt.Sprintf("agent register api --pane %d", uid))
	if a := oneAgent(t, srv); a.Name != "api" || a.Kind != "claude" || a.State != "working" {
		t.Fatalf("after re-register: %+v", a)
	}
}

func TestAgentRegisterRejects(t *testing.T) {
	srv, ff, _ := setupSession(t)
	first := ff.last().p.uid
	exec(t, srv, "split-window")
	second := ff.last().p.uid
	exec(t, srv, fmt.Sprintf("agent register api --pane %d", first))
	execErr(t, srv, fmt.Sprintf("agent register api --pane %d", second), "already")
	execErr(t, srv, "agent register web --pane 999999", "no pane")
	execErr(t, srv, "agent register web", "--pane")
	execErr(t, srv, fmt.Sprintf("agent register --pane %d", second), "name")
	execErr(t, srv, fmt.Sprintf(`agent register "a b" --pane %d`, second), "name")
	execErr(t, srv, fmt.Sprintf("agent register web --pane %d --colour red", second), "--colour")
	execErr(t, srv, "agent dance", "dance")
	execErr(t, srv, fmt.Sprintf("agent report --pane %d --state happy", first), "happy")
	execErr(t, srv, fmt.Sprintf("agent report --pane %d --usage lots", first), "usage")
	if n := len(agentsOf(t, srv)); n != 1 {
		t.Fatalf("%d agents after rejected commands, want 1", n)
	}
}

func TestAgentReportRegistersByKind(t *testing.T) {
	srv, ff, _ := setupSession(t)
	report(t, srv, ff.last(), "--kind claude --state idle")
	exec(t, srv, "split-window")
	report(t, srv, ff.last(), "--kind claude --state working")
	as := agentsOf(t, srv)
	if len(as) != 2 || as[0].Name != "claude" || as[1].Name != "claude-2" {
		t.Fatalf("agents = %+v, want claude and claude-2", as)
	}
	// Usage alone never makes an agent out of a pane.
	exec(t, srv, "split-window")
	report(t, srv, ff.last(), "--kind claude --usage 40")
	if n := len(agentsOf(t, srv)); n != 2 {
		t.Fatalf("a usage report registered an agent: %d", n)
	}
}

func TestAgentReportFrom(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --state idle")
	// A tool that finishes after an interrupt must not wake the agent up.
	report(t, srv, fp, "--state working --from blocked")
	if a := oneAgent(t, srv); a.State != "idle" {
		t.Fatalf("state = %s, want idle", a.State)
	}
	report(t, srv, fp, "--state blocked")
	report(t, srv, fp, "--state working --from blocked")
	if a := oneAgent(t, srv); a.State != "working" {
		t.Fatalf("state = %s, want working", a.State)
	}
}

// A subagent keeps running tools while the main agent waits for permission.
func TestAgentReportFor(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --state blocked --for Bash")
	report(t, srv, fp, "--state working --from blocked --for sub1/Read")
	if a := oneAgent(t, srv); a.State != "blocked" {
		t.Fatalf("another tool unblocked the agent: %s", a.State)
	}
	report(t, srv, fp, "--state working --from blocked --for Bash")
	if a := oneAgent(t, srv); a.State != "working" {
		t.Fatalf("state = %s, want working", a.State)
	}
}

// An agent started by the pane's own inherits its NGMUX_PANE. While the owner's
// process lives, whatever it is doing, nobody else speaks for the pane.
func TestAgentReportIgnoresNestedSession(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	owner := fmt.Sprintf("--kind claude --session a --pid %d ", os.Getpid())
	for _, state := range []string{"working", "blocked", "idle"} {
		report(t, srv, fp, owner+"--usage 12 --message hello --state "+state)
		for _, nested := range []string{"idle", "working", "blocked", "idle --usage 90", "working --from blocked", "exited"} {
			report(t, srv, fp, "--kind claude --session b --pid 1 --state "+nested)
		}
		a := oneAgent(t, srv)
		if a.State != state || a.Usage == nil || *a.Usage != 12 {
			t.Fatalf("a nested agent changed its %s owner: %+v", state, a)
		}
	}
	if got := exec(t, srv, "agent read claude --last"); got != "hello" {
		t.Fatalf("last message = %q", got)
	}
}

const deadPID = 1<<31 - 2 // above any pid_max

// An agent that was killed, or closed while starting, never says it ended.
func TestAgentDropsDeadProcess(t *testing.T) {
	srv, ff, sess := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, fmt.Sprintf("--kind claude --session a --pid %d --state working", os.Getpid()))
	if a := oneAgent(t, srv); a.State != "working" {
		t.Fatalf("a running agent was dropped: %+v", a)
	}
	report(t, srv, fp, fmt.Sprintf("--session a --pid %d --state working", deadPID))
	sess.frame()
	if n := len(agentsOf(t, srv)); n != 0 {
		t.Fatalf("%d agents, want none", n)
	}
	if !dirtyNow(sess) {
		t.Fatal("its mark stays on the tab")
	}
	exec(t, srv, fmt.Sprintf("agent register api --pane %d", fp.p.uid))
	report(t, srv, fp, fmt.Sprintf("--session b --pid %d --state blocked", deadPID))
	if a := oneAgent(t, srv); a.Name != "api" || a.State != "exited" {
		t.Fatalf("a named agent = %+v, want it exited", a)
	}
}

func TestAgentTakeover(t *testing.T) {
	for _, tc := range []struct{ name, first, second string }{
		{"killed in the middle of a turn", fmt.Sprintf("--session a --pid %d --state working", deadPID), fmt.Sprintf("--session b --pid %d", os.Getpid())},
		{"killed while blocked", fmt.Sprintf("--session a --pid %d --state blocked", deadPID), fmt.Sprintf("--session b --pid %d", os.Getpid())},
		{"process unknown", "--session a --state working", "--session b"},
		{"same process, /clear", fmt.Sprintf("--session a --pid %d --state idle", os.Getpid()), fmt.Sprintf("--session b --pid %d", os.Getpid())},
	} {
		srv, ff, _ := setupSession(t)
		fp := ff.last()
		report(t, srv, fp, "--kind claude --usage 50 "+tc.first)
		report(t, srv, fp, "--kind codex --state idle "+tc.second)
		a := oneAgent(t, srv)
		if a.Kind != "codex" || a.Name != "codex" || a.State != "idle" || a.Usage != nil {
			t.Fatalf("%s: the new session did not take over: %+v", tc.name, a)
		}
		// Late words of the previous session change nothing.
		for _, late := range []string{"--state exited", "--usage 80", "--state working --from blocked"} {
			report(t, srv, fp, "--kind claude --session a "+late)
		}
		if a := oneAgent(t, srv); a.Kind != "codex" || a.State != "idle" || a.Usage != nil {
			t.Fatalf("%s: the old session changed the new one: %+v", tc.name, a)
		}
	}
}

func TestAgentExit(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --session a --state idle")
	report(t, srv, fp, "--session a --state exited")
	if n := len(agentsOf(t, srv)); n != 0 {
		t.Fatalf("an agent nobody named is still listed after it exited: %d", n)
	}
	exec(t, srv, fmt.Sprintf("agent register api --pane %d", fp.p.uid))
	report(t, srv, fp, "--session b --state idle")
	report(t, srv, fp, "--session b --state exited")
	if a := oneAgent(t, srv); a.Name != "api" || a.State != "exited" {
		t.Fatalf("named agent = %+v, want api exited", a)
	}
}

// A named agent keeps its last answer after it ends, but the next session in
// its pane starts clean.
func TestAgentRestartStartsClean(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	exec(t, srv, fmt.Sprintf("agent register api --pane %d", fp.p.uid))
	report(t, srv, fp, "--kind claude --session a --state idle --usage 80 --resets-at 1766600000 --message old")
	report(t, srv, fp, "--session a --state exited")
	for _, late := range []string{"--usage 90", "--state working --from blocked"} {
		report(t, srv, fp, "--session a "+late)
	}
	if a := oneAgent(t, srv); a.State != "exited" || a.Usage == nil || *a.Usage != 80 {
		t.Fatalf("a late report changed an agent that ended: %+v", a)
	}
	if got := exec(t, srv, "agent read api --last"); got != "old" {
		t.Fatalf("last message = %q, want it kept", got)
	}
	report(t, srv, fp, "--kind codex --session b --state idle")
	if a := oneAgent(t, srv); a.Name != "api" || a.Kind != "codex" || a.State != "idle" || a.Usage != nil || a.ResetsAt != 0 {
		t.Fatalf("the new session has data of the previous one: %+v", a)
	}
	if got := exec(t, srv, "agent read api --last"); got != "" {
		t.Fatalf("last message = %q, want none", got)
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb\nñ 日本 ✓":                   "a\tb\nñ 日本 ✓",
		"\x1b]52;c;cHduZWQ=\x07x\x1b[2J": "]52;c;cHduZWQ=x[2J",
		"a\r\nb\x7f\u009b1m":             "a\nb1m",
		"a\u202eb":                       "ab",
		"\x9b1m":                         "\uFFFD1m",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgentUsageAndMessage(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --state working")
	report(t, srv, fp, "--usage 72.4 --resets-at 1766600000")
	report(t, srv, fp, "--state idle --message 'done: \"two\" files\nall green'")
	a := oneAgent(t, srv)
	if a.Usage == nil || *a.Usage != 72 || a.ResetsAt != 1766600000 || a.State != "idle" {
		t.Fatalf("agent = %+v", a)
	}
	if got := exec(t, srv, "agent read claude --last"); got != "done: \"two\" files\nall green" {
		t.Fatalf("last message = %q", got)
	}
	report(t, srv, fp, "--message 'a\x1b]0;title\x07b'")
	if got := exec(t, srv, "agent read claude --last"); got != "a]0;titleb" {
		t.Fatalf("control characters reach the terminal: %q", got)
	}
}

func TestAgentRead(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	fp.scr.fillCh = 'x'
	report(t, srv, fp, "--kind claude --state idle")
	got := strings.Split(exec(t, srv, "agent read claude --lines 3"), "\n")
	if len(got) != 3 || !strings.HasPrefix(got[0], "xxx") {
		t.Fatalf("read = %q, want 3 lines of x", got)
	}
	execErr(t, srv, "agent read nobody", "nobody")
	execErr(t, srv, "agent read claude --lines -4", "--lines")
}

// The agent is part of its pane: moving the pane changes where it is listed
// and nothing else, and closing it removes the agent.
func TestAgentFollowsItsPane(t *testing.T) {
	srv, ff, sess := setupSession(t)
	exec(t, srv, "split-window")
	fp := ff.last()
	report(t, srv, fp, "--kind claude --state blocked")
	exec(t, srv, "break-pane")
	if a := oneAgent(t, srv); a.Window != 1 || a.Index != 0 || a.State != "blocked" {
		t.Fatalf("after break-pane: %+v", a)
	}
	exec(t, srv, "select-window 0")
	exec(t, srv, "join-pane -s 1 -h")
	if a := oneAgent(t, srv); a.Window != 0 || a.State != "blocked" {
		t.Fatalf("after join-pane: %+v", a)
	}
	sess.reapOne(fp.p)
	if n := len(agentsOf(t, srv)); n != 0 {
		t.Fatalf("agent outlived its pane: %d", n)
	}
}

// Reports arrive all the time: they never move the view, and only ask for a
// frame when what the status bar shows changed.
func TestAgentReportRepaintsOnlyOnChange(t *testing.T) {
	srv, ff, sess := setupSession(t)
	exec(t, srv, "new-window")
	_, col := attachCollect(t, srv, "0")
	fp := ff.last()
	settle(srv)
	before := len(col.snapshot())

	report(t, srv, fp, "--kind claude --state working")
	if !dirtyNow(sess) {
		t.Fatal("a new state did not ask for a repaint")
	}
	settle(srv)
	for _, m := range framesAfter(t, col, before) {
		if isFullRepaint(m) {
			t.Fatal("a report caused a full repaint")
		}
	}
	settle(srv)
	report(t, srv, fp, "--state working")
	report(t, srv, fp, "--usage 50")
	exec(t, srv, "agent list")
	exec(t, srv, "agent read claude")
	if dirtyNow(sess) {
		t.Fatal("commands that change nothing visible asked for a repaint")
	}
	if got := currentIdx(sess); got != 1 {
		t.Fatalf("window %d is shown, want 1", got)
	}
}

func TestAgentFocus(t *testing.T) {
	srv, ff, sess := setupSession(t)
	first := ff.last()
	report(t, srv, first, "--kind claude --state idle")
	exec(t, srv, "split-window")
	exec(t, srv, "resize-pane -Z")
	exec(t, srv, "new-window")
	execErr(t, srv, "agent focus claude", "attached client")

	other, err := srv.getOrCreateSession("other")
	if err != nil {
		t.Fatal(err)
	}
	cl := testClient(other.name)
	srv.addClient(cl)
	if _, err := srv.execCommand(cl, "agent focus claude"); err != nil {
		t.Fatal(err)
	}
	if cl.session() != "0" || currentIdx(sess) != 0 || activePane(sess) != first.id || isZoomed(sess) {
		t.Fatalf("focus landed on session %q window %d pane %d zoomed %v",
			cl.session(), currentIdx(sess), activePane(sess), isZoomed(sess))
	}
	if _, err := srv.execCommand(cl, "agent focus nobody"); err == nil {
		t.Fatal("focusing an unknown agent did not fail")
	}
}

// Answering a permission prompt gives no event until the tool ends, which can
// take minutes. The key that answers it is the best signal there is.
func TestAgentAnswerUnblocks(t *testing.T) {
	srv, ff, sess := setupSession(t)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --state blocked")
	for _, key := range []string{"\x1b[B", "\x1b", "k"} {
		sess.input([]byte(key))
		if a := oneAgent(t, srv); a.State != "blocked" {
			t.Fatalf("key %q changed the state to %s", key, a.State)
		}
	}
	sess.input([]byte("\r"))
	if a := oneAgent(t, srv); a.State != "working" {
		t.Fatalf("after Enter: %s, want working", a.State)
	}
	report(t, srv, fp, "--state idle")
	sess.input([]byte("\r"))
	if a := oneAgent(t, srv); a.State != "idle" {
		t.Fatalf("Enter changed an idle agent to %s", a.State)
	}
}

func TestStatusShowsMostUrgentAgent(t *testing.T) {
	srv, ff, sess := setupSession(t)
	fp := ff.last()
	tab := func() string {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return statusText(sess.buildStatus(80))
	}
	if got := tab(); !strings.HasPrefix(got, " 0   0 fakesh  + ") {
		t.Fatalf("a window without agents changed: %q", got)
	}
	exec(t, srv, "split-window")
	second := ff.last()
	for _, tc := range []struct{ a, b, mark string }{
		{"idle", "idle", "-"},
		{"idle", "working", "*"},
		{"limited", "working", "%"},
		{"working", "blocked", "!"},
		{"unknown", "unknown", "?"},
	} {
		report(t, srv, fp, "--kind claude --state "+tc.a)
		report(t, srv, second, "--kind codex --state "+tc.b)
		if got, want := tab(), " 0 fakesh "+tc.mark+" "; !strings.Contains(got, want) {
			t.Errorf("%s+%s: bar %q lacks %q", tc.a, tc.b, got, want)
		}
	}
}

func TestStatusAlertsOnHiddenBlockedAgent(t *testing.T) {
	srv, ff, sess := setupSession(t)
	report(t, srv, ff.last(), "--kind claude --state blocked")
	exec(t, srv, "new-window")
	sess.mu.Lock()
	defer sess.mu.Unlock()
	seg, ok := tabSegment(sess.buildStatus(80), "0 fakesh !")
	if !ok || seg.BG != sess.opts.palette.Alert.BG || seg.FG != sess.opts.palette.Alert.FG {
		t.Fatalf("hidden window with a blocked agent is not in the alert colour: %+v (found %v)", seg, ok)
	}
}
