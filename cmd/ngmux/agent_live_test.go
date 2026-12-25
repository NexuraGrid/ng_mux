//go:build !windows

package main

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/client"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/launch"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/server"
)

// liveServer runs a daemon with one session, where agents take work, and
// returns the id of its pane.
func liveServer(t *testing.T) (ep ipc.Endpoint, ask func(line string) string, pane string) {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "ngmux.conf")
	if err := os.WriteFile(conf, []byte("set agent-tasks on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NGMUX_CONFIG", conf)
	t.Setenv("XDG_STATE_HOME", dir)
	id, shell := filepath.Join(dir, "pane"), filepath.Join(dir, "shell")
	script := "#!/bin/sh\necho $NGMUX_PANE > " + id + ".new && mv " + id + ".new " + id + "\nexec cat\n"
	if err := os.WriteFile(shell, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	for _, k := range []string{"CLAUDECODE", "CLAUDE_PID", "CODEX_THREAD_ID"} {
		t.Setenv(k, "")
	}
	ep = ipc.Endpoint{Name: "cmd-" + t.Name()}
	ipc.Remove(ep)
	ended := make(chan error, 1)
	go func() { ended <- server.Run(ep, 80, 24, log.New(io.Discard, "", 0)) }()
	t.Cleanup(func() {
		if conn, err := ipc.Dial(ep); err == nil {
			_ = protocol.NewConn(conn).Write(protocol.Message{Type: protocol.TypeKillServer})
			defer conn.Close()
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Error("the server did not end")
		}
	})
	ask = func(line string) string {
		t.Helper()
		out, err := client.Query(ep, line, 5*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		return out
	}
	for i := 0; ; i++ {
		if _, err := client.Query(ep, "agent list", time.Second); err == nil {
			break
		} else if i > 200 {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	conn, err := ipc.Dial(ep) // attaching creates the session
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeAttach, Name: "live", Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Read(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := pc.Read(); err != nil {
				return
			}
		}
	}()
	for range 300 {
		if b, err := os.ReadFile(id); err == nil {
			pane = strings.TrimSpace(string(b))
			ask("agent register b --pane " + pane)
			return ep, ask, pane
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the pane did not start")
	return
}

// The hook command between an agent and the daemon: what it asks first, what it
// prints and what it reports.
func TestAgentHookDelivers(t *testing.T) {
	ep, ask, pane := liveServer(t)
	hook := func(kind, input string) string {
		var out strings.Builder
		agentHook(ep, "hook", kind, strings.NewReader(input), &out, pane)
		return out.String()
	}
	state := func() string {
		var as []protocol.AgentInfo
		if err := json.Unmarshal([]byte(ask("agent list --json")), &as); err != nil || len(as) != 1 {
			t.Fatalf("agents: %v %v", as, err)
		}
		return as[0].State
	}
	if got := hook("claude", `{"hook_event_name":"SessionStart","session_id":"s"}`); !strings.Contains(got, `the agent \"b\"`) {
		t.Fatalf("start: %q", got)
	}
	if got := hook("claude", `{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"hi"}`); got != "" || state() != "working" {
		t.Fatalf("prompt: %q, %s", got, state())
	}
	// The text comes from the standard input.
	if err := agentAsk(ep, "ask", []string{"b"}, strings.NewReader("count\nthem\n"), ""); err != nil {
		t.Fatal(err)
	}
	ask("agent send b --text news")

	stop := `{"hook_event_name":"Stop","session_id":"s","last_assistant_message":"`
	var block struct{ Decision, Reason string }
	got := hook("claude", stop+`hi"}`)
	if json.Unmarshal([]byte(got), &block) != nil || block.Decision != "block" || !strings.Contains(block.Reason, "count\nthem") || state() != "working" {
		t.Fatalf("a prolonged turn: %q, %s", got, state())
	}
	if err := agentWait(ep, []string{"1", "--timeout", "1ms"}, io.Discard); err == nil || !strings.Contains(err.Error(), "still working") {
		t.Fatalf("wait with a timeout: %v", err)
	}
	if got := hook("claude", stop+`42"}`); !strings.Contains(got, "news") {
		t.Fatalf("the message: %q", got)
	}
	if got := ask("agent task 2"); !strings.Contains(got, "done") {
		t.Fatalf("the hook did not say that it passed the message on: %s", got)
	}
	if got := hook("claude", stop+`ok"}`); got != "" || state() != "idle" {
		t.Fatalf("the last turn: %q, %s", got, state())
	}
	var out strings.Builder
	if err := agentWait(ep, []string{"1"}, &out); err != nil || out.String() != "42\n" {
		t.Fatalf("wait: %q, %v", out.String(), err)
	}

	hook("claude", `{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"hi"}`)
	ask("agent ask b --text more")
	hook("claude", stop+`hi"}`)
	hook("claude", `{"hook_event_name":"StopFailure","session_id":"s","error":"rate_limit"}`)
	if err := agentWait(ep, []string{"3"}, io.Discard); err == nil || !strings.Contains(err.Error(), "ran out of quota") {
		t.Fatalf("wait for a task that failed: %v", err)
	}
	if state() != "limited" {
		t.Fatalf("state = %s, want limited", state())
	}
}

func TestProcessInfo(t *testing.T) {
	name, parent := processInfo(os.Getpid())
	if name != "" && parent != os.Getppid() {
		t.Fatalf("parent = %d, want %d", parent, os.Getppid())
	}
	if name, parent := processInfo(1<<31 - 2); name != "" || parent != 0 {
		t.Fatalf("no such process: %q %d", name, parent)
	}
}

func TestAgentNewCommand(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexec cat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ep, ask, pane := liveServer(t)
	dir := t.TempDir()
	repo := filepath.Join(dir, "api")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, args := range [][]string{{"init", "-q", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v\n%s", err, out)
		}
	}
	start := func(args ...string) (string, error) {
		var out strings.Builder
		err := agentNew(ep, args, &out, "")
		return out.String(), err
	}
	copyOf := func(name string) string { return filepath.Join(dir, "api-worktrees", name) }

	if out, err := start("--dir", repo, "--kind", "claude", "--role", "backend"); err != nil || !strings.Contains(out, "Started api (claude)") {
		t.Fatalf("by folder: %q, %v", out, err)
	}
	if out, err := start("fix the login", "--dir", repo, "--kind", "codex", "--worktree"); err != nil || !strings.Contains(out, "Started fix-the-login (codex) in "+copyOf("fix-the-login")) {
		t.Fatalf("by text: %q, %v", out, err)
	}
	if out, err := start("two", "do it", "--dir", repo, "--kind", "claude", "--worktree"); err != nil || !strings.Contains(out, copyOf("two")) {
		t.Fatalf("by name and text: %q, %v", out, err)
	}
	for want, args := range map[string][]string{
		"already exists": {"api", "--dir", repo, "--worktree"},
		"cannot start":   {"x", "--dir", repo, "--kind", "vim", "--worktree"},
		"no folder":      {"x", "--dir", "/no/such"},
		"unknown option": {"x", "--wat"},
		"needs a value":  {"x", "--dir"},
		"git repository": {"x", "--dir", dir, "--worktree"},
		"up to 32":       {strings.Repeat("x", 40), "--dir", repo, "--worktree"},
	} {
		if out, err := start(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %q, %v, want %q", args, out, err, want)
		}
	}
	// The daemon refused the last one: nothing of it may stay.
	if _, err := os.Stat(copyOf(strings.Repeat("x", 40))); !os.IsNotExist(err) {
		t.Errorf("a worktree was left behind: %v", err)
	}
	if out, err := exec.Command("git", "-C", repo, "branch", "--list", "x*").Output(); err != nil || len(out) != 0 {
		t.Errorf("a branch was left behind: %q %v", out, err)
	}

	// Run by an agent that ngmux does not know, the text is not the user's.
	t.Setenv("CLAUDECODE", "1")
	if out, err := start("three", "do it", "--dir", repo, "--kind", "claude"); err != nil || !strings.Contains(out, "is for three") {
		t.Errorf("from an unknown agent: %q, %v", out, err)
	}
	t.Setenv("CLAUDECODE", "")

	// The hooks say where the agent of the pane works.
	agentHook(ep, "hook", "claude", strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"s","cwd":"/src/web"}`), io.Discard, pane)
	if got := ask("agent list"); !strings.Contains(got, "/src/web") {
		t.Fatalf("no folder in:\n%s", got)
	}
}

// TestMain makes this test binary do what the daemon starts it for: it opens the
// panes of agents with its own executable, and must not run the tests there.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "agent" && os.Args[2] == "run" {
		if err := launch.Run(os.Args[3], func() {}); err != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}
