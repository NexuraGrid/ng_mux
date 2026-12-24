//go:build !windows

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/launch"
)

// runAsPane makes this test binary do what the daemon starts it for: it opens the
// panes of agents with its own executable.
func runAsPane() {
	if len(os.Args) == 4 && os.Args[1] == "agent" && os.Args[2] == "run" {
		if err := launch.Run(os.Args[3], func() {}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// TestAgentFormStartsInWorktree fills in the form as a user does, with a script
// in place of the agent: it gets the text and its own copy of the repository, on
// screen, and leaves a shell there when it ends.
func TestAgentFormStartsInWorktree(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, bin := filepath.Join(dir, "api"), filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"told=[$2] on=[$(git branch --show-current)]\"\nread line\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, args := range [][]string{{"init", "-q", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v\n%s", err, out)
		}
	}
	t.Chdir(repo)

	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("\x02a")
	if !h.waitFor("press n to start one", 3*time.Second) {
		t.Fatalf("no panel; got:\n%q", h.screen())
	}
	h.send("n")
	if !h.waitFor("What to do", 3*time.Second) {
		t.Fatalf("no form; got:\n%q", h.screen())
	}
	h.send("arreglá el login\x1b[B")
	time.Sleep(200 * time.Millisecond) // the escape sequence stays apart from what follows
	h.send(" ")
	if !h.waitFor("branch arregla-el-login", 3*time.Second) {
		t.Fatalf("the form does not name the branch; got:\n%q", h.screen())
	}
	h.reset()
	h.send("\r")
	if !h.waitFor("told=[arreglá el login] on=[arregla-el-login]", 5*time.Second) {
		t.Fatalf("the agent did not start, or not on screen; got:\n%q", h.screen())
	}
	h.send("\r")
	time.Sleep(300 * time.Millisecond)
	h.send("echo in=$(basename $PWD).\r")
	if !h.waitFor("in=arregla-el-login.", 3*time.Second) {
		t.Fatalf("no shell in the worktree afterwards; got:\n%q", h.screen())
	}
	if got := execCmd(t, h.ep, "agent list"); !strings.Contains(got, filepath.Join(dir, "api-worktrees", "arregla-el-login")) {
		t.Fatalf("agent list:\n%s", got)
	}
}
