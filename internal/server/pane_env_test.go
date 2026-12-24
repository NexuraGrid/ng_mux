//go:build !windows

package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/layout"
)

// TestPaneEnvCarriesUID runs real shells: each pane's child must see its own
// uid in NGMUX_PANE, even when the daemon's environment already holds one (a
// daemon started from inside a pane of another).
func TestPaneEnvCarriesUID(t *testing.T) {
	t.Setenv(paneEnv, "999999")
	t.Setenv("CLAUDECODE", "1")
	sess, err := newSession("work", 80, 24,
		sessionOpts{historyLimit: 100, defaultShell: "/bin/sh"}, func(string) {})
	if err != nil {
		t.Fatalf("newSession: %v", err)
	}
	t.Cleanup(sess.shutdown)
	if err := sess.withWindow(func(w *window, cols, rows int) error {
		return w.split(sess, layout.Vertical, cols, rows)
	}); err != nil {
		t.Fatalf("split: %v", err)
	}

	sess.mu.Lock()
	var panes []*pane
	for _, p := range sess.current().panes {
		panes = append(panes, p)
	}
	sess.mu.Unlock()
	if len(panes) != 2 || panes[0].uid == panes[1].uid {
		t.Fatalf("want two panes with distinct uids, got %d", len(panes))
	}
	for _, p := range panes {
		p.write([]byte("echo \"id=[$NGMUX_PANE] n=$(env | grep -cE '^(NGMUX_PANE|CLAUDECODE)=')\"\r"))
		want := fmt.Sprintf("id=[%d] n=1", p.uid)
		waitFor(t, func() bool {
			return strings.Contains(paneText(p.vt.Freeze(), 0), want)
		}, 5*time.Second)
	}
}
