//go:build !windows

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestAgentPanelJumps drives the whole path with a real shell: the pane reports
// with the id it finds in its own environment, the tab shows the state, and the
// Ctrl-b a panel jumps to it from another window.
func TestAgentPanelJumps(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("echo pane=$NGMUX_PANE.\r")
	var uid int
	deadline := time.Now().Add(3 * time.Second)
	for uid == 0 && time.Now().Before(deadline) {
		for _, part := range strings.Split(h.screen(), "pane=")[1:] {
			if n, _ := fmt.Sscanf(part, "%d.", &uid); n == 1 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if uid == 0 {
		t.Fatalf("the shell has no NGMUX_PANE; got:\n%q", h.screen())
	}
	execCmd(t, h.ep, fmt.Sprintf("agent report --pane %d --kind claude --state blocked", uid))
	if !h.waitFor("m! ", 2*time.Second) {
		t.Fatalf("the tab does not mark the blocked agent; got:\n%q", h.screen())
	}

	h.send("\x02c")
	time.Sleep(600 * time.Millisecond)
	h.reset()
	h.send("\x02a")
	if !h.waitFor("> 1 claude", 3*time.Second) {
		t.Fatalf("the panel does not list the agent; got:\n%q", h.screen())
	}
	// It stays up to date by itself.
	execCmd(t, h.ep, fmt.Sprintf("agent report --pane %d --state idle", uid))
	if !h.waitFor("idle", 3*time.Second) {
		t.Fatalf("the open panel was not refreshed; got:\n%q", h.screen())
	}
	h.reset()
	h.send("\r")
	if !h.waitFor(fmt.Sprintf("pane=%d.", uid), 3*time.Second) {
		t.Fatalf("Enter did not go to the agent's window; got:\n%q", h.screen())
	}
	if got := execCmd(t, h.ep, "list-windows"); !strings.Contains(strings.Split(got, "\n")[0], "(active)") {
		t.Fatalf("window 0 is not active:\n%s", got)
	}
}

// s in the agents panel sends a task as the user's own: the daemon gets it
// although the agent takes none from other agents.
func TestAgentPanelSendsATask(t *testing.T) {
	h := newHarness(t)
	time.Sleep(300 * time.Millisecond)
	h.send("echo pane=$NGMUX_PANE.\r")
	var uid int
	deadline := time.Now().Add(3 * time.Second)
	for uid == 0 && time.Now().Before(deadline) {
		for _, part := range strings.Split(h.screen(), "pane=")[1:] {
			if n, _ := fmt.Sscanf(part, "%d.", &uid); n == 1 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if uid == 0 {
		t.Fatalf("the shell has no NGMUX_PANE; got:\n%q", h.screen())
	}
	execCmd(t, h.ep, fmt.Sprintf("agent report --pane %d --kind claude --state working --session s", uid))

	h.send("\x02a")
	if !h.waitFor("s send task", 3*time.Second) {
		t.Fatalf("the panel is not up; got:\n%q", h.screen())
	}
	h.send("sarreglá el login")
	if !h.waitFor("task for claude: arreglá el login", 3*time.Second) {
		t.Fatalf("the typed task does not show; got:\n%q", h.screen())
	}
	h.send("\r")
	var got string
	for deadline = time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = execCmd(t, h.ep, "agent tasks"); strings.Contains(got, "arreglá el login") {
			break
		}
	}
	if !strings.Contains(got, "arreglá el login") {
		t.Fatalf("no task was made: %s", got)
	}
}
