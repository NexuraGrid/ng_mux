package client

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

func threeAgents() []protocol.AgentInfo {
	usage := 72
	return []protocol.AgentInfo{
		{Name: "backend", State: "working", Since: 1000, Usage: &usage, Session: "0", WindowName: "api"},
		{Name: "codex", State: "blocked", Since: 700, Session: "0", Window: 1, Index: 1, WindowName: "fish"},
		{Name: "docs", State: "idle", Since: 10, Session: "work", WindowName: "año"},
	}
}

func pickerWith(agents []protocol.AgentInfo) *agentPicker {
	a := &agentPicker{}
	a.refresh(func() ([]protocol.AgentInfo, error) { return agents, nil })
	return a
}

func TestAgentPickerKeys(t *testing.T) {
	for _, tc := range []struct {
		keys, pick string
		done       bool
	}{
		{"\r", "backend", true},
		{"j \r", "codex", true},
		{"\x1b[B \x1b[B \r", "docs", true},
		{"k \r", "docs", true},
		{"j j j \r", "backend", true},
		{"2", "codex", true},
		{"9", "", false},
		{"\x1b[<35;4;4M", "", false},
		{"\x1b", "", true},
		{"q", "", true},
	} {
		a := pickerWith(threeAgents())
		var pick string
		var done bool
		for _, k := range strings.Split(tc.keys, " ") {
			pick, done = a.key(k)
		}
		if pick != tc.pick || done != tc.done {
			t.Errorf("keys %q: pick %q done %v, want %q %v", tc.keys, pick, done, tc.pick, tc.done)
		}
	}
	if pick, done := pickerWith(nil).key("\r"); pick != "" || !done {
		t.Errorf("Enter on an empty list: %q %v", pick, done)
	}
}

func TestAgentPickerKeepsSelection(t *testing.T) {
	a := pickerWith(threeAgents())
	a.key("j")
	a.refresh(func() ([]protocol.AgentInfo, error) { return threeAgents()[1:], nil })
	if a.sel != "codex" {
		t.Fatalf("selection moved to %q when another agent left", a.sel)
	}
	a.refresh(func() ([]protocol.AgentInfo, error) { return threeAgents()[2:], nil })
	if a.sel != "docs" {
		t.Fatalf("selection %q is not on a listed agent", a.sel)
	}
}

func TestAgentPickerPopup(t *testing.T) {
	now := time.Unix(1060, 0)
	check := func(a *agentPicker, w, h int, wants ...string) {
		t.Helper()
		p, ok := a.popup(now, w, h)
		if !ok {
			t.Fatal("the panel does not fit")
		}
		lines := p.lines()
		if len(lines) > h {
			t.Errorf("%d lines, more than %d", len(lines), h)
		}
		for _, l := range lines {
			if n := vterm.StringWidth(l); n != p.width() || n > w {
				t.Errorf("line %q is %d wide, the panel %d of %d", l, n, p.width(), w)
			}
		}
		text := strings.Join(lines, "\n")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("panel lacks %q:\n%s", want, text)
			}
		}
	}
	a := pickerWith(threeAgents())
	check(a, 78, 23, "> 1 backend", "working  1m  72%  0:0.0 api", "  2 codex", "blocked  6m    ?  0:1.1 fish", "Enter go")
	check(a, 40, 23, "…")
	a.sel = "docs"
	check(a, 78, 4, "> 3 docs", "+2 more")
	check(pickerWith(nil), 78, 23, "press n", "ngmux agent install claude")
	a.agents[0].Dir = "/src/api"
	a.sel = "backend"
	check(a, 78, 23, "0:0.0 api  /src/api")
	a.agents[0].Dir = "/a/very/long/path/to/where/all/the/projects/are/kept/api-worktrees/fix-login"
	check(a, 78, 23, "0:0.0 api  …", "/fix-login")
	failed := &agentPicker{}
	failed.refresh(func() ([]protocol.AgentInfo, error) { return nil, errors.New("older server") })
	check(failed, 78, 23, "older server")
	if _, ok := a.popup(now, 20, 10); ok {
		t.Error("the panel was drawn where it does not fit")
	}
}

func TestAgentPickerTasks(t *testing.T) {
	agents := threeAgents()
	agents[0].Waiting, agents[1].Task = 2, 7
	a := pickerWith(agents)
	if _, done := a.key("t"); done || !a.toggled || !a.agents[0].Accepts {
		t.Fatalf("t did not allow tasks: %+v", a)
	}
	p, ok := a.popup(time.Unix(1060, 0), 78, 23)
	if text := strings.Join(p.lines(), "\n"); !ok || !strings.Contains(text, "tasks on, 2 waiting") || !strings.Contains(text, "tasks #7") {
		t.Fatalf("panel:\n%s", text)
	}
	a.key("j")
	if a.toggled {
		t.Fatal("moving counts as t")
	}
	if pick, done := pickerWith(nil).key("t"); pick != "" || done {
		t.Fatal("t on an empty list")
	}
}
