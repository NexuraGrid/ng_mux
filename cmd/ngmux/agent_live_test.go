//go:build !windows

package main

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/client"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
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
