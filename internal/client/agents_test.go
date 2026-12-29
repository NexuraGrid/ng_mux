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
	agents := threeAgents()
	agents[0].Dir, agents[1].Dir, agents[2].Dir = "/src/api", "/src/web", "/src/api"
	a := pickerWith(agents)
	// Grouped by folder, and numbered in the order shown.
	check(a, 78, 23, "/src/api ─", "> 1 backend  ● working 1m", "  2 docs     ● idle 17m", "/src/web ─", "  3 codex    ● blocked 6m",
		"backend · window api (0:0.0) · quota 72%", "s send task", "t allow agent tasks")
	a.key("j")
	check(a, 78, 23, "> 2 docs", "docs · window año (work:0.0) · quota unknown")
	check(a, 40, 23, "…")
	a.key("j")
	check(a, 78, 6, "/src/web", "> 3 codex", "+2 more")
	check(a, 78, 4, "> 3 codex", "+2 more")
	check(pickerWith(threeAgents()), 78, 23, "unknown folder ─", "> 1 backend")
	check(pickerWith(nil), 78, 23, "press n", "ngmux agent install claude")
	long := threeAgents()[:1]
	long[0].Dir = "/a/very/long/path/to/where/all/the/projects/are/kept/api-worktrees/fix-login"
	check(pickerWith(long), 50, 23, "…", "/fix-login")
	failed := &agentPicker{}
	failed.refresh(func() ([]protocol.AgentInfo, error) { return nil, errors.New("older server") })
	check(failed, 78, 23, "older server")
	if _, ok := a.popup(now, 14, 10); ok {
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
	if text := strings.Join(p.lines(), "\n"); !ok || !strings.Contains(text, "takes agent tasks, 2 waiting") || !strings.Contains(text, "task #7") ||
		!strings.Contains(text, "no tasks from agents") || !strings.Contains(text, "t stop agent tasks") {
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

func TestAgentPickerStateColours(t *testing.T) {
	p, _ := pickerWith(threeAgents()).popup(time.Unix(1060, 0), 78, 23)
	got := map[string]segStyle{}
	for _, line := range p.segments() {
		for _, s := range line {
			got[strings.Fields(strings.TrimPrefix(s.s, "● ") + " .")[0]] = s.style
		}
	}
	if got["working"] != segKey || got["blocked"] != segAlert || got["idle"] != segRule {
		t.Fatalf("styles = %v", got)
	}
}

func TestAgentPickerSendsATask(t *testing.T) {
	now := time.Unix(1060, 0)
	text := func(a *agentPicker) string {
		p, _ := a.popup(now, 78, 23)
		return strings.Join(p.lines(), "\n")
	}
	a := pickerWith(threeAgents())
	for _, k := range []string{"j", "s"} {
		a.key(k)
	}
	for _, b := range []byte("añadí tq\x7f") { // as they come from the terminal
		if _, done := a.key(string([]byte{b})); done {
			t.Fatal("typing closed the panel")
		}
	}
	if got := text(a); !strings.Contains(got, "task for codex: añadí t▏") || !strings.Contains(got, "Enter send · Esc back") {
		t.Fatalf("panel:\n%s", got)
	}
	if _, done := a.key("\r"); done || a.send != "añadí t" || a.to != "" || a.sel != "codex" {
		t.Fatalf("send = %q to = %q", a.send, a.to)
	}
	a.key("j")
	if a.send != "" || a.sel != "docs" {
		t.Fatalf("the panel did not go back to the list: %+v", a)
	}
	// Nothing to send, and Esc, leave the list as it was.
	for _, k := range []string{"s", "\r", "s", "x", "\x1b"} {
		if _, done := a.key(k); done || a.send != "" {
			t.Fatalf("key %q: done %v send %q", k, done, a.send)
		}
	}
	// A text longer than the panel shows its end.
	a.key("s")
	a.typed(strings.Repeat("long ", 40) + "the end")
	if got := text(a); !strings.Contains(got, "the end▏") || !strings.Contains(got, "…") {
		t.Fatalf("panel:\n%s", got)
	}
	// While the agent it is for is not listed, gone or not answered for, the keys
	// still being typed stay text: none of them may act on another agent.
	for name, lost := range map[string]agentLister{
		"gone":   func() ([]protocol.AgentInfo, error) { return threeAgents()[:1], nil },
		"failed": func() ([]protocol.AgentInfo, error) { return nil, errors.New("no answer") },
	} {
		a := pickerWith(threeAgents())
		a.key("j")
		a.key("s")
		a.typed("fix")
		a.refresh(lost)
		if got := text(a); !strings.Contains(got, "codex is not listed") || !strings.Contains(got, "Esc back") {
			t.Fatalf("%s: panel:\n%s", name, got)
		}
		for _, k := range []string{"t", "1", "n", "q", "\r"} {
			if pick, done := a.key(k); pick != "" || done || a.toggled || a.send != "" {
				t.Fatalf("%s: key %q acted: %q %v %+v", name, k, pick, done, a)
			}
		}
		// It comes back: the text is still there and goes to it.
		a.refresh(func() ([]protocol.AgentInfo, error) { return threeAgents(), nil })
		a.key("\r")
		if a.send != "fixt1nq" || a.sel != "codex" {
			t.Fatalf("%s: send %q to %q", name, a.send, a.sel)
		}
		a.key("s")
		a.refresh(lost)
		if _, done := a.key("\x1b"); done || a.to != "" {
			t.Fatalf("%s: Esc did not leave the text", name)
		}
	}
}
