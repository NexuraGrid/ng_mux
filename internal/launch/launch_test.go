//go:build unix

package launch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "agent" && os.Args[2] == "run" {
		if err := Run(os.Args[3], func() { os.Stdout.WriteString("ended\n") }); err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func run(t *testing.T, s Spec) string {
	t.Helper()
	out, err := exec.Command(os.Args[0], s.Args()...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func TestRunThenShell(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	text := "it's \"$HOME\"\n`x` ñ -- %d"
	got := run(t, Spec{Dir: dir, Argv: []string{"sh", "-c", `printf '%s|%s|' "$1" "$(pwd -P)"; exit 3`, "sh", text},
		Shell: []string{"sh", "-c", `echo "shell in $PWD"`}})
	if want := text + "|" + dir + "|ended\nshell in " + dir + "\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRunWithoutTheAgentOrTheFolder(t *testing.T) {
	shell := []string{"sh", "-c", "echo shell"}
	if got := run(t, Spec{Dir: t.TempDir(), Argv: []string{"no-such-agent"}, Shell: shell}); !strings.Contains(got, "not installed") || !strings.HasSuffix(got, "ended\nshell\n") {
		t.Fatalf("no agent: %q", got)
	}
	if got := run(t, Spec{Dir: "/no/such/folder", Argv: []string{"echo", "ran"}, Shell: shell}); strings.Contains(got, "ran") || !strings.HasSuffix(got, "ended\nshell\n") {
		t.Fatalf("no folder: %q", got)
	}
}

// An agent that stops itself on Ctrl-Z goes on: no shell could bring it back.
func TestRunContinuesAStoppedAgent(t *testing.T) {
	done := make(chan string, 1)
	go func() {
		done <- run(t, Spec{Dir: "/", Argv: []string{"sh", "-c", "kill -STOP $$; echo back"}, Shell: []string{"true"}})
	}()
	select {
	case got := <-done:
		if got != "back\nended\n" {
			t.Fatalf("got %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it stayed stopped")
	}
}

func TestSafeForBatch(t *testing.T) {
	argv := []string{"claude", "--", "a & b"}
	if got, dropped := safeForBatch("windows", `C:\x\claude.CMD`, argv); len(got) != 1 || dropped != "a & b" {
		t.Errorf("batch file: %q %q", got, dropped)
	}
	for _, c := range [][2]string{{"windows", `C:\x\claude.exe`}, {"linux", "/x/claude.cmd"}} {
		if got, dropped := safeForBatch(c[0], c[1], argv); len(got) != 3 || dropped != "" {
			t.Errorf("%v: %q %q", c, got, dropped)
		}
	}
	if got, _ := safeForBatch("windows", "claude.cmd", []string{"claude", "--", "fix it"}); len(got) != 3 {
		t.Errorf("plain text was left out: %q", got)
	}
	if err := Run("junk", func() {}); err == nil {
		t.Error("junk was run")
	}
}
