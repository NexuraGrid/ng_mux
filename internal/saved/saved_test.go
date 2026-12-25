package saved

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	return &Store{dir: filepath.Join(t.TempDir(), "s")}
}

func oneSession(text string) State {
	return State{Version: Version, Front: "work", Sessions: []Session{{Name: "work", Cols: 80, Rows: 24, Windows: []Window{{
		Name: "api", Active: 1, Zoomed: true,
		Layout: &Node{Split: Stacked, Ratio: 0.25, A: &Node{}, B: &Node{}},
		Panes: []Pane{{Dir: "/src", Text: text},
			{Agent: &Agent{Name: "a", Kind: "claude", Session: "id", TakesTasks: true}}},
	}}}}}
}

func TestSaveAndLoad(t *testing.T) {
	s := newStore(t)
	if st, err := s.Load(); st != nil || err != nil || s.Exists() {
		t.Fatalf("empty store: %v, %v", st, err)
	}
	name, err := s.SaveText("k-1", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := s.SaveText("k-0", []byte("closed"))
	want := oneSession(name)
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if b, at, err := s.Text(name); string(b) != "hello" || at.IsZero() || err != nil {
		t.Fatalf("text %q %v %v", b, at, err)
	}
	if _, _, err := s.Text(old); err == nil {
		t.Error("the text of a closed pane is still there")
	}
	if _, _, err := s.Text("../sessions.json"); err == nil {
		t.Error("read a file outside of the store")
	}
	entries, _ := os.ReadDir(s.dir)
	if len(entries) != 2 {
		t.Errorf("files left behind: %v", entries)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{s.dir, s.path(layoutFile), s.path(name)} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s can be read by others: %v %v", p, fi.Mode(), err)
			}
		}
	}
}

func TestUnreadableIsSetAside(t *testing.T) {
	for name, content := range map[string]string{"damaged": `{"version":1,"sess`, "newer": `{"version":99,"sessions":{}}`, "empty": ""} {
		s := newStore(t)
		_ = os.MkdirAll(s.dir, 0o700)
		_ = os.WriteFile(s.path(layoutFile), []byte(content), 0o600)
		if st, err := s.Load(); st != nil || err == nil {
			t.Fatalf("%s: loaded %v, %v", name, st, err)
		}
		dir, err := s.SetAside()
		if err != nil || s.Exists() {
			t.Fatalf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, layoutFile)); string(b) != content {
			t.Errorf("%s: set aside %q", name, b)
		}
	}
}

func TestCloseReopenForget(t *testing.T) {
	s := newStore(t)
	name, _ := s.SaveText("k-1", []byte("x"))
	if err := s.Save(oneSession(name)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil || s.Exists() {
		t.Fatalf("still there after Close: %v", err)
	}
	if err := s.Reopen(); err != nil || !s.Exists() {
		t.Fatalf("not back after Reopen: %v", err)
	}
	if _, _, err := s.Text(name); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	// Another daemon started meanwhile.
	other := oneSession("")
	other.Front = "other"
	if err := s.Save(other); err != nil {
		t.Fatal(err)
	}
	_ = s.Reopen()
	if st, _ := s.Load(); st == nil || st.Front != "other" {
		t.Fatalf("Reopen overwrote the sessions of another daemon: %+v", st)
	}
	if err := s.Forget(); err != nil || !s.Exists() {
		t.Fatalf("Forget deleted the sessions of another daemon: %v", err)
	}
	_ = s.Close()
	s.DropClosed()
	if err := s.Reopen(); err != nil || s.Exists() {
		t.Errorf("what was dropped came back: %v", err)
	}
	_ = s.Forget()
	if entries, _ := os.ReadDir(s.dir); len(entries) != 0 {
		t.Errorf("left after Forget: %v", entries)
	}
}

func TestBaseDir(t *testing.T) {
	home := func() (string, error) { return "/home/u", nil }
	for _, c := range []struct{ goos, env, value, want string }{
		{"linux", "", "", filepath.Join("/home/u", ".local", "state")},
		{"darwin", "XDG_STATE_HOME", "relative", filepath.Join("/home/u", ".local", "state")},
		{"windows", "LOCALAPPDATA", `C:\L`, `C:\L`},
	} {
		got, err := baseDir(c.goos, func(k string) string {
			if k == c.env {
				return c.value
			}
			return ""
		}, home)
		if err != nil || got != c.want {
			t.Errorf("%+v: %q, %v", c, got, err)
		}
	}
	s, err := Open("../a:b")
	if err == nil && strings.ContainsAny(filepath.Base(s.dir), `:/\`) {
		t.Errorf("unsafe folder %q", s.dir)
	}
}
