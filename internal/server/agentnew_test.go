package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/launch"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

func specOf(t testing.TB, fp *fakePane) (spec launch.Spec) {
	t.Helper()
	if len(fp.argv) != 4 || fp.argv[1] != "agent" || fp.argv[2] != "run" {
		t.Fatalf("argv = %q", fp.argv)
	}
	b, err := base64.RawURLEncoding.DecodeString(fp.argv[3])
	if err == nil {
		err = json.Unmarshal(b, &spec)
	}
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// rootDir is a folder that is absolute on every system; "/" is not one on Windows.
var rootDir = filepath.VolumeName(os.TempDir()) + string(filepath.Separator)

func agentNamed(t testing.TB, srv *Server, name string) protocol.AgentInfo {
	t.Helper()
	for _, a := range agentsOf(t, srv) {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("there is no agent %s", name)
	return protocol.AgentInfo{}
}

func TestAgentNewFromShell(t *testing.T) {
	srv, ff, sess := setupSession(t)
	dir := t.TempDir()
	out := exec(t, srv, fmt.Sprintf("agent new api --kind claude --dir '%s' --role backend --pane %d --text '-fix \"it\"'", dir, ff.last().p.uid))
	wantText(t, out, "Started api (claude) in "+dir)

	spec := specOf(t, ff.last())
	if spec.Dir != dir || !slices.Equal(spec.Argv, []string{"claude", "--", `-fix "it"`}) || !slices.Equal(spec.Shell, []string{"/bin/fakesh"}) {
		t.Fatalf("spec = %+v", spec)
	}
	a := agentNamed(t, srv, "api")
	if a.Dir != dir || a.Role != "backend" || a.State != "unknown" || a.Accepts || a.WindowName != "api" || a.Window != 1 {
		t.Fatalf("agent = %+v", a)
	}
	wantText(t, exec(t, srv, "agent list"), "DIR", dir)
	if sess.cur != 1 {
		t.Fatal("the shell that asked for it does not show it")
	}
	// Its hooks do not rename it, and splits run the shell.
	report(t, srv, ff.last(), "--kind claude --session x --state idle")
	agentNamed(t, srv, "api")
	exec(t, srv, "split-window")
	if got := ff.last().argv; !slices.Equal(got, []string{"/bin/fakesh"}) {
		t.Fatalf("the split runs %q", got)
	}
}

func TestAgentNewWithoutPane(t *testing.T) {
	srv, _, sess := setupSession(t)
	exec(t, srv, "agent new api --kind codex --dir '"+t.TempDir()+"'")
	if sess.cur != 0 || agentNamed(t, srv, "api").Kind != "codex" {
		t.Fatalf("cur = %d: the view moved by itself", sess.cur)
	}
}

// What an agent wants from the one it starts is a task: it waits until the user
// allows it, and is never passed off as the user's prompt.
func TestAgentNewFromAgent(t *testing.T) {
	srv, a, _ := twoAgents(t)
	srv.sessions["0"].cur = 0
	out := exec(t, srv, fmt.Sprintf("agent new ui --kind claude --dir '%s' --pane %d --text 'draw it'", t.TempDir(), a.p.uid))
	wantText(t, out, "Started ui", "task #1 is for ui", "until the user allows it")
	if srv.sessions["0"].cur != 0 {
		t.Fatal("an agent moved the user's view")
	}
	if got := taskOf(t, srv, 1); got.From != "a" || got.Text != "draw it" || got.State != "waiting" {
		t.Fatalf("task = %+v", got)
	}
	srv.mu.Lock()
	ws := srv.sessions["0"].windows
	srv.mu.Unlock()
	if len(ws) != 3 {
		t.Fatalf("%d windows", len(ws))
	}

	for i := 0; len(agentsOf(t, srv)) < maxAgents; i++ {
		exec(t, srv, fmt.Sprintf("agent new n%d --kind claude --dir '"+rootDir+"' --pane %d", i, a.p.uid))
	}
	execErr(t, srv, fmt.Sprintf("agent new more --kind claude --dir '"+rootDir+"' --pane %d", a.p.uid), "ask the user")
	exec(t, srv, "agent new more --kind claude --dir '"+rootDir+"'")
}

func TestAgentNameIsFreeOnceItEnds(t *testing.T) {
	srv, ff, _ := setupSession(t)
	line := "agent new api --kind claude --dir '" + rootDir + "' --role backend"
	exec(t, srv, line)
	fp := ff.last()
	report(t, srv, fp, "--kind claude --session a --state idle")
	exec(t, srv, "agent ask api --text hi")
	// /clear ends one session and starts another: it is the same agent.
	report(t, srv, fp, "--kind claude --session a --state exited")
	report(t, srv, fp, "--kind claude --session b --state idle")
	if a := agentNamed(t, srv, "api"); a.Role != "backend" {
		t.Fatalf("agent = %+v", a)
	}
	exec(t, srv, fmt.Sprintf("agent ended --pane %d", fp.p.uid))
	if got := agentsOf(t, srv); len(got) != 0 {
		t.Fatalf("agents = %+v", got)
	}
	wantTask(t, srv, 1, "failed", "")
	exec(t, srv, line)
}

func TestAgentNewErrors(t *testing.T) {
	srv, ff, _ := setupSession(t)
	exec(t, srv, "agent new api --kind claude --dir '"+rootDir+"'")
	n := ff.count()
	for line, want := range map[string]string{
		"agent new --kind claude --dir '" + rootDir + "'":                                       "one name",
		"agent new api --kind claude --dir '" + rootDir + "'":                                   "already exists",
		"agent new x --kind vim --dir '" + rootDir + "'":                                        "cannot start",
		"agent new x --kind claude --dir '" + filepath.Join(rootDir, "no", "such") + "'":        "not a folder",
		"agent new x --kind claude --dir .":                                                     "not a folder",
		"agent new 'x y' --kind claude --dir '" + rootDir + "'":                                 "name",
		"agent new x --kind claude --dir '" + rootDir + "' --text " + strings.Repeat("a", 8001): "more than",
	} {
		execErr(t, srv, line, want)
	}
	if ff.count() != n {
		t.Fatal("a window was opened all the same")
	}
	empty, _ := newTestServer(t)
	execErr(t, empty, "agent new x --kind claude --dir '"+rootDir+"'", "run ngmux first")
}

func TestAgentFolderFollowsReports(t *testing.T) {
	srv, ff, _ := setupSession(t)
	fp := ff.last()
	base := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{base}, parts...)...) }
	for _, dir := range []string{at("api", ".git"), at("api", "src"), at("web", ".git"), at("notes", "old")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	report(t, srv, fp, "--kind claude --session s --state idle")
	for _, step := range [][2]string{
		{at("api"), at("api")},
		{at("api", "src"), at("api")}, // still the same project
		{base, base},
		{at("web"), at("web")}, // inside the last one, but a project of its own
		{at("notes"), at("notes")},
		{at("notes", "old"), at("notes", "old")},
		{at("api", "src"), at("api", "src")},
		{at("api"), at("api")},
	} {
		report(t, srv, fp, "--session s --dir '"+step[0]+"'")
		if got := oneAgent(t, srv).Dir; got != step[1] {
			t.Fatalf("after %s: %s, want %s", step[0], got, step[1])
		}
	}
	report(t, srv, fp, "--session other --state idle")
	if got := oneAgent(t, srv).Dir; got != "" {
		t.Fatalf("a new session kept %s", got)
	}
}

// An agent without hooks is unknown to ngmux, but its commands carry its mark.
func TestAgentNewFromUnknownAgent(t *testing.T) {
	srv, ff, sess := setupSession(t)
	out := exec(t, srv, fmt.Sprintf("agent new c --kind claude --dir '"+rootDir+"' --pane %d --by claude --text 'words of an agent'", ff.last().p.uid))
	wantText(t, out, "task #1 is for c", "until the user allows it")
	if spec := specOf(t, ff.last()); !slices.Equal(spec.Argv, []string{"claude"}) || sess.cur != 0 {
		t.Fatalf("spec = %+v, window %d", spec, sess.cur)
	}
}

func TestAgentNewShowsNoControlCharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not allow control characters in file names")
	}
	srv, _, _ := setupSession(t)
	dir := filepath.Join(t.TempDir(), "a\x1b[2Jb")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := exec(t, srv, "agent new x --kind claude --dir '"+dir+"'")
	if out += exec(t, srv, "agent list"); strings.Contains(out, "\x1b") {
		t.Fatalf("got %q", out)
	}
}

func TestAgentNewNotInstalled(t *testing.T) {
	srv, ff, _ := setupSession(t)
	srv.findAgent = func(string) (string, error) { return "", errors.New("no") }
	n := ff.count()
	execErr(t, srv, "agent new x --kind claude --dir '"+rootDir+"'", "not installed")
	if ff.count() != n || len(agentsOf(t, srv)) != 0 {
		t.Fatal("a window was opened all the same")
	}
}

func TestAgentPlaces(t *testing.T) {
	srv, ff, _ := setupSession(t)
	first := ff.last()
	exec(t, srv, "new-window")
	report(t, srv, first, "--session a --state idle")
	report(t, srv, first, "--session a --dir /src/api")
	report(t, srv, ff.last(), "--session b --state idle")
	report(t, srv, ff.last(), "--session b --dir /src/ui")
	var got protocol.AgentPlaces
	if err := json.Unmarshal([]byte(exec(t, srv, "agent places --json")), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Dirs, []string{"/src/ui", "/src/api"}) || got.Accepts {
		t.Fatalf("places = %+v, want the pane on screen first", got)
	}
}

func TestAgentsKnowEachOther(t *testing.T) {
	srv, a, b := twoAgents(t)
	report(t, srv, b, "--session s-b --dir /src/ui")
	exec(t, srv, fmt.Sprintf("agent register b --pane %d --role frontend", b.p.uid))
	wantText(t, turn(t, srv, a, "a", "--on start"), `the agent "a"`, `Running now: "b" (claude, role "frontend", works in "/src/ui")`, "ngmux agent send")
	if got := turn(t, srv, a, "a", "--on prompt"); got != "" {
		t.Fatalf("told again what it knows: %q", got)
	}
	exec(t, srv, "agent new docs --kind codex --dir '"+rootDir+"'")
	got := turn(t, srv, a, "a", "--on prompt")
	wantText(t, got, fmt.Sprintf(`"docs" (codex, works in %q)`, rootDir), `"b"`)
	if strings.Contains(got, `"a"`) {
		t.Fatalf("a hears of itself: %q", got)
	}
	// What the others are doing is no news.
	report(t, srv, b, "--session s-b --state working")
	if got := turn(t, srv, a, "a", "--on prompt"); got != "" {
		t.Fatalf("news without a change: %q", got)
	}
	// A task says where the one who gives it works.
	report(t, srv, a, "--session s-a --dir /src/api")
	report(t, srv, b, "--session s-b --state idle")
	ask(t, srv, a, "b", "hi")
	wantText(t, turn(t, srv, b, "b", "--on prompt --id 1"), `works in "/src/api"`)
}
