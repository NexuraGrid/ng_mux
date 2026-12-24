package agenthook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// config points both agents at a temporary directory and returns the path of
// kind's file, holding content unless it is "".
func config(t *testing.T, kind, content string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CODEX_HOME", dir)
	path := configPath(kind, os.Getenv, "")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func apply(t *testing.T, c *Change, err error) *Change {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if !c.Empty() {
		if err := c.Write(); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const userSettings = `{
    "zeta": 1.50,
    "hooks": {
        "Stop": [
            {
                "hooks": [
                    {
                        "type": "command",
                        "command": "notify <done> && true"
                    }
                ]
            }
        ],
        "PreToolUse": []
    },
    "alpha": "é"
}
`

func TestInstallKeepsUserSettings(t *testing.T) {
	for _, kind := range []string{Claude, Codex} {
		path := config(t, kind, userSettings)
		c, err := Install(kind, "ngmux")
		apply(t, c, err)

		got := read(t, path)
		for _, want := range []string{`"zeta": 1.50`, `notify <done> && true`, `"PreToolUse": []`, `"alpha": "é"`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: lost %s in\n%s", kind, want, got)
			}
		}
		if n := strings.Count(got, `"ngmux agent hook `+kind+`"`); n != len(events[kind]) {
			t.Errorf("%s: %d hooks, want %d", kind, n, len(events[kind]))
		}
		if !json.Valid([]byte(got)) {
			t.Errorf("%s: not valid JSON", kind)
		}
		if read(t, c.Backup()) != userSettings {
			t.Errorf("%s: the backup is not the file as it was", kind)
		}
		if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
			t.Errorf("%s: mode is now %v", kind, st.Mode())
		}

		c, err = Install(kind, "ngmux")
		if err != nil || !c.Empty() {
			t.Errorf("%s: installing twice changes the file again (%v)", kind, err)
		}
		// From another place: replaced, not added.
		c, err = Install(kind, `"/opt/my apps/ngmux-dev"`)
		apply(t, c, err)
		if n := strings.Count(read(t, path), " agent hook "+kind); n != len(events[kind]) {
			t.Errorf("%s: %d hooks after moving ngmux, want %d", kind, n, len(events[kind]))
		}

		c, err = Uninstall(kind)
		apply(t, c, err)
		if got := read(t, path); got != userSettings {
			t.Errorf("%s: uninstall left\n%s\nwant\n%s", kind, got, userSettings)
		}
		c, err = Uninstall(kind)
		if err != nil || !c.Empty() {
			t.Errorf("%s: uninstalling twice changes the file (%v)", kind, err)
		}
	}
}

func TestInstallStatusline(t *testing.T) {
	path := config(t, Claude, "")
	c, err := Install(Claude, "ngmux")
	apply(t, c, err)
	if !c.Statusline || !strings.Contains(read(t, path), "ngmux agent statusline claude") {
		t.Errorf("no status line in a new file: %+v", c)
	}
	c, err = Uninstall(Claude)
	apply(t, c, err)
	if got := read(t, path); got != "{}\n" {
		t.Errorf("uninstall left %q", got)
	}

	path = config(t, Claude, `{"statusLine": {"type": "command", "command": "mine"}}`)
	c, err = Install(Claude, "ngmux")
	apply(t, c, err)
	if got := read(t, path); c.Statusline || !c.OtherStatusline || !strings.Contains(got, `"mine"`) || strings.Contains(got, "agent statusline") {
		t.Errorf("the user's status line was touched: %+v\n%s", c, got)
	}
}

func TestInstallLeavesWhatItCannotRead(t *testing.T) {
	for _, content := range []string{"// comment\n{}", `[]`, `{"hooks": []}`, `{"hooks": {"Stop": 3}}`, `{} trailing`} {
		path := config(t, Claude, content)
		if _, err := Install(Claude, "ngmux"); err == nil {
			t.Errorf("%s: no error", content)
		}
		if got := read(t, path); got != content {
			t.Errorf("%s: became %s", content, got)
		}
	}
}

func TestWriteRefusesAChangedFile(t *testing.T) {
	path := config(t, Claude, `{}`)
	c, err := Install(Claude, "ngmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"new": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(); err == nil {
		t.Fatal("overwrote a file that changed after it was read")
	}
}

func TestInstallFollowsSymlink(t *testing.T) {
	path := config(t, Claude, "")
	real := filepath.Join(t.TempDir(), "dotfile.json")
	if err := os.WriteFile(real, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Skip("no symbolic links here")
	}
	c, err := Install(Claude, "ngmux")
	apply(t, c, err)
	if st, err := os.Lstat(path); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if !strings.Contains(read(t, real), "agent hook") {
		t.Error("the file behind the link was not changed")
	}
}

func TestInstallUnknownKind(t *testing.T) {
	if _, err := Install("hal", "ngmux"); err == nil {
		t.Fatal("no error for an agent without an adapter")
	}
}
