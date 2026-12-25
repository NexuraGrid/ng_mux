package ptyx

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestWorkDir asks for the folder of another process, that a shell changed to.
func TestWorkDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "ñ in")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh")
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/q", "/k")
	}
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	same := func(want string) bool {
		a, err1 := os.Stat(WorkDir(cmd.Process.Pid))
		b, err2 := os.Stat(want)
		return err1 == nil && err2 == nil && os.SameFile(a, b)
	}
	if !same(dir) {
		t.Fatalf("started in %q, got %q", dir, WorkDir(cmd.Process.Pid))
	}
	_, _ = in.Write([]byte("cd *in\n"))
	for i := 0; !same(inner); i++ {
		if i > 200 {
			t.Fatalf("changed to %q, got %q", inner, WorkDir(cmd.Process.Pid))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := WorkDir(0); got != "" {
		t.Errorf("no process is in %q", got)
	}
}
