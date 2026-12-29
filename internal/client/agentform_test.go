package client

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// workspace has the repositories api and web, and a folder that is none.
func workspace(t *testing.T) (dir string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	setHome(t, filepath.Join(dir, "home"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, name := range []string{"api", "web"} {
		for _, args := range [][]string{{"init", "-q", filepath.Join(dir, name)},
			{"-C", filepath.Join(dir, name), "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"}} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git: %v\n%s", err, out)
			}
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(dir, "notes"))
	return dir
}

// setHome moves the home folder, which Windows reads from another variable.
func setHome(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func formIn(dir string, running ...protocol.AgentInfo) *agentForm {
	return newAgentForm(protocol.AgentPlaces{Dirs: []string{dir}}, running)
}

func press(f *agentForm, keys ...string) (start, done bool) {
	for _, k := range keys {
		start, done = f.key(k)
	}
	return
}

func typeIn(f *agentForm, s string) {
	for i := range len(s) { // as they come from the terminal, byte by byte
		f.key(s[i : i+1])
	}
}

const (
	up, down    = "\x1b[A", "\x1b[B"
	left, right = "\x1b[D", "\x1b[C"
)

func TestAgentFormEnterIsEnough(t *testing.T) {
	ws := workspace(t)
	f := formIn(filepath.Join(ws, "api"))
	if start, _ := press(f, "\r"); !start {
		t.Fatal("Enter did not start it")
	}
	if n := f.agent(); n.Dir != filepath.Join(ws, "api") || n.Name != "api" || n.Kind == "" || n.Worktree || n.Text != "" {
		t.Fatalf("agent = %+v", n)
	}
}

// The other half of a project is a neighbour, one key away.
func TestAgentFormOffersNeighbours(t *testing.T) {
	ws := workspace(t)
	f := formIn(filepath.Join(ws, "api"))
	press(f, up, right)
	for i := 0; i < len(f.dirs) && f.dir() != filepath.Join(ws, "web"); i++ {
		press(f, right)
	}
	if n := f.agent(); n.Dir != filepath.Join(ws, "web") || n.Name != "web" {
		t.Fatalf("agent = %+v of %q", n, f.dirs)
	}
	f = formIn(filepath.Join(ws, "api"))
	press(f, up)
	typeIn(f, "WE")
	if f.dir() != filepath.Join(ws, "web") {
		t.Fatalf("typing its name found %q", f.matches)
	}
	press(f, "\x15")
	typeIn(f, filepath.Join(ws, "no"))
	if f.dir() != filepath.Join(ws, "notes") {
		t.Fatalf("typing a path found %q", f.matches)
	}
	typeIn(f, "pe")
	if start, _ := press(f, "\r"); start || f.err == nil {
		t.Fatal("started in a folder that does not exist")
	}
}

func TestAgentFormHomePath(t *testing.T) {
	ws := workspace(t)
	setHome(t, ws)
	f := formIn(filepath.Join(ws, "api"))
	press(f, up)
	typeIn(f, "~/")
	if len(f.matches) != 4 || f.matches[1] != filepath.Join(ws, "api") {
		t.Fatalf("~/ offers %q", f.matches)
	}
}

// A name taken by somebody else while the form is open does not block it.
func TestAgentFormRetries(t *testing.T) {
	ws := workspace(t)
	f := formIn(filepath.Join(ws, "api"))
	f.failed(errors.New("already exists"), []protocol.AgentInfo{{Name: "api", State: "idle"}})
	if n := f.agent(); n.Name != "api-2" || f.err == nil {
		t.Fatalf("agent = %+v, err %v", n, f.err)
	}
}

func TestAgentFormOwnCopy(t *testing.T) {
	ws := workspace(t)
	api := filepath.Join(ws, "api")
	// Somebody works there already, so a copy is the default.
	f := formIn(api, protocol.AgentInfo{Name: "api", State: "idle", Dir: api})
	typeIn(f, "arreglá el login, por favor")
	if n := f.agent(); !n.Worktree || n.Name != "arregla-el-login-por" || n.Text != "arreglá el login, por favor" {
		t.Fatalf("agent = %+v", n)
	}
	press(f, down, " ")
	if n := f.agent(); n.Worktree || n.Name != "api-2" {
		t.Fatalf("without a copy: %+v", n)
	}
	// Without a repository there is nothing to copy.
	press(f, up, up)
	typeIn(f, filepath.Join(ws, "notes"))
	press(f, down, down, " ")
	if n := f.agent(); n.Worktree || n.Dir != filepath.Join(ws, "notes") {
		t.Fatalf("a copy of no repository: %+v", n)
	}
}

func TestAgentFormKeys(t *testing.T) {
	ws := workspace(t)
	f := formIn(filepath.Join(ws, "api"))
	typeIn(f, "año x")
	press(f, "\x7f", "\x7f", "\x7f", "\x7f")
	typeIn(f, "\t") // moves on
	if f.text != "a" || f.row != formCopy {
		t.Fatalf("text %q, row %d", f.text, f.row)
	}
	press(f, down, right)
	if !f.accepts {
		t.Fatal("the arrow did not change the answer")
	}
	f.row = formText
	f.typed("two\nlines\x1b[2J")
	if f.text != "atwo lines [2J" {
		t.Fatalf("pasted: %q", f.text)
	}
	if start, done := press(f, "\x1b[<35;4;4M"); start || done || f.text != "atwo lines [2J" {
		t.Fatal("the mouse counts as a key")
	}
	if _, done := press(f, "\x1b"); !done {
		t.Fatal("Esc does not leave")
	}
}

func TestAgentFormPopup(t *testing.T) {
	ws := workspace(t)
	api := filepath.Join(ws, "api")
	f := formIn(api, protocol.AgentInfo{Name: "api", State: "idle", Dir: api})
	check := func(w, h int, wants ...string) {
		t.Helper()
		p, ok := f.popup(w, h)
		if !ok {
			t.Fatal("it does not fit")
		}
		lines := p.lines()
		if len(lines) > h {
			t.Errorf("%d lines, more than %d", len(lines), h)
		}
		for _, l := range lines {
			if n := vterm.StringWidth(l); n != p.width() || n > w {
				t.Errorf("line %q is %d wide, the popup %d of %d", l, n, p.width(), w)
			}
		}
		text := strings.Join(lines, "\n")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("the form lacks %q:\n%s", want, text)
			}
		}
	}
	check(78, 23, "> What to do", "just open it", "yes  branch api-2", "Takes tasks", "called api-2", "Enter start")
	typeIn(f, strings.Repeat("a long text ñ ", 20))
	check(78, 23, "…")
	check(40, 9)
	f.err = errors.New(strings.Repeat("it went wrong ", 40))
	check(78, 23, "it went wrong")
	press(f, up)
	check(78, 23, "› 1/")
	if _, ok := f.popup(30, 23); ok {
		t.Error("drawn where it does not fit")
	}
}

func TestProjectsLeaveHomeForLast(t *testing.T) {
	ws := workspace(t)
	home := filepath.Join(ws, "home")
	api := filepath.Join(ws, "api")
	root := filepath.VolumeName(ws) + string(filepath.Separator)
	got := projects([]string{home, root, api, api})
	if len(got) != 4 || got[0] != api || got[1] != filepath.Join(ws, "web") || got[2] != home {
		t.Fatalf("projects = %q", got)
	}
}
