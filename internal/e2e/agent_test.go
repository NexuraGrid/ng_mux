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
