package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/ipc"
)

func TestWithPane(t *testing.T) {
	for _, tc := range []struct{ args, pane, want string }{
		{"report --state idle", "7", "report --state idle --pane 7"},
		{"report --pane 3", "7", "report --pane 3"},
		{"report --state idle", "", "report --state idle"},
	} {
		if got := strings.Join(withPane(strings.Fields(tc.args), tc.pane), " "); got != tc.want {
			t.Errorf("withPane(%q, %q) = %q, want %q", tc.args, tc.pane, got, tc.want)
		}
	}
}

// An agent waits for its hooks: one that gets no input, or finds no daemon,
// must still end on time.
func TestAgentHookNeverHangs(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	start := time.Now()
	agentHook(ipc.Endpoint{Name: "no-such-server"}, "hook", "codex", r, io.Discard, "1")
	agentHook(ipc.Endpoint{Name: "no-such-server"}, "hook", "codex",
		strings.NewReader(`{"hook_event_name":"Interrupt"}`), io.Discard, "1")
	if d := time.Since(start); d > hookBudget+500*time.Millisecond {
		t.Fatalf("took %v", d)
	}
}

func TestAgentInstallNamesTheBackup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sub, want string }{
		{"install", "The file as it was: "},
		{"uninstall", "without what you changed since: "},
	} {
		var out strings.Builder
		if err := agentInstall(tc.sub, []string{"claude", "--yes"}, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s: want %q in %s", tc.sub, tc.want, out.String())
		}
	}
}

func TestAgentInstallAsksFirst(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	var out strings.Builder

	for _, answer := range []string{"", "n\n"} {
		if err := agentInstall("install", []string{"claude"}, strings.NewReader(answer), &out); err == nil {
			t.Errorf("answer %q: no error", answer)
		}
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("answer %q: the file was written", answer)
		}
	}
	if !strings.Contains(out.String(), path) || !strings.Contains(out.String(), "PermissionRequest") {
		t.Errorf("the change was not shown: %s", out.String())
	}
	if err := agentInstall("install", []string{"claude"}, strings.NewReader("y\n"), &out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "agent hook claude") {
		t.Fatalf("hooks not installed (%v): %s", err, b)
	}
	if err := agentInstall("uninstall", []string{"claude", "--yes"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "ngmux") {
		t.Fatalf("uninstall left hooks: %s", b)
	}
	if err := agentInstall("install", nil, strings.NewReader(""), &out); err == nil {
		t.Error("no error without an agent")
	}
}

func TestAgentHint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake agents are shell scripts")
	}
	bin, claude, codex := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", codex)
	hint := func() string {
		var out strings.Builder
		agentHint(&out)
		return out.String()
	}
	if got := hint(); got != "" {
		t.Fatalf("no agents, but: %q", got)
	}
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := hint(); !strings.Contains(got, "ngmux agent install claude\n") || !strings.Contains(got, "ngmux agent install codex ") || !strings.Contains(got, "/hooks") {
		t.Fatalf("both agents: %q", got)
	}
	if err := agentInstall("install", []string{"claude", "--yes"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := hint(); strings.Contains(got, "claude") || !strings.Contains(got, "install codex") {
		t.Fatalf("claude is connected: %q", got)
	}
	// A file ngmux cannot edit: its install would fail.
	if err := os.WriteFile(filepath.Join(codex, "hooks.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := hint(); got != "" {
		t.Fatalf("nothing to connect, but: %q", got)
	}
}
