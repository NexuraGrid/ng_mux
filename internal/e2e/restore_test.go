//go:build !windows

package e2e

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/server"
)

const daemonEnv = "NGMUX_E2E_DAEMON"

// runAsDaemon lets the test binary be a daemon that a test can kill.
func runAsDaemon() {
	name := os.Getenv(daemonEnv)
	if name == "" {
		return
	}
	os.Unsetenv(daemonEnv)
	if err := server.Run(ipc.Endpoint{Name: name}, 80, 24, log.New(os.Stderr, "", 0)); err != nil {
		log.Fatal(err)
	}
	os.Exit(0)
}

// startDaemon runs a daemon of its own process and waits until it listens.
func startDaemon(t *testing.T, ep ipc.Endpoint, env ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), daemonEnv+"="+ep.Name), env...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	eventually(t, "the daemon listens", func() bool {
		conn, err := ipc.Dial(ep)
		if err == nil {
			conn.Close()
		}
		return err == nil
	})
	return cmd
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("it never happens that %s", what)
		}
	}
}

// attachTo creates the session, if it is not there, and keeps looking at it.
func attachTo(t *testing.T, ep ipc.Endpoint, session string) {
	t.Helper()
	conn, err := ipc.Dial(ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	pc := protocol.NewConn(conn)
	if err := pc.Write(protocol.Message{Type: protocol.TypeAttach, Name: session, Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := pc.Read(); err != nil {
				return
			}
		}
	}()
}

// TestSessionsSurvive ends a real daemon in every way a machine can, and looks
// for its sessions in the next one.
func TestSessionsSurvive(t *testing.T) {
	for _, c := range []struct {
		name string
		// late is whether it gives the daemon no chance to save.
		late bool
		end  func(ep ipc.Endpoint, cmd *exec.Cmd)
	}{
		{"power cut", true, func(_ ipc.Endpoint, cmd *exec.Cmd) { _ = cmd.Process.Kill() }},
		{"shutdown", false, func(_ ipc.Endpoint, cmd *exec.Cmd) { _ = cmd.Process.Signal(syscall.SIGTERM) }},
		{"shutdown that ends the shells first", true, func(_ ipc.Endpoint, cmd *exec.Cmd) {
			_ = exec.Command("pkill", "-KILL", "-P", strconv.Itoa(cmd.Process.Pid)).Run()
			time.Sleep(200 * time.Millisecond)
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}},
		{"kill-server", false, func(ep ipc.Endpoint, _ *exec.Cmd) { killServer(ep) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testSurvives(t, c.late, c.end)
		})
	}
}

func testSurvives(t *testing.T, late bool, end func(ipc.Endpoint, *exec.Cmd)) {
	dir := t.TempDir()
	src := filepath.Join(dir, "my src")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{src, bin} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A stand-in for the agent, which says how it was started.
	claude := "#!/bin/sh\necho \"claude[$*] in $PWD\"\nexec cat\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claude), 0o700); err != nil {
		t.Fatal(err)
	}
	ep := ipc.Endpoint{Name: "e2e-" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())}
	ipc.Remove(ep)
	start := func() *exec.Cmd {
		return startDaemon(t, ep, "SHELL=/bin/sh", "XDG_STATE_HOME="+dir, "NGMUX_CONFIG="+dir+"/none",
			"PATH="+bin+":"+os.Getenv("PATH"))
	}

	first := start()
	attachTo(t, ep, "work")
	eventually(t, "the session starts", func() bool { return strings.Contains(execCmd(t, ep, "ls"), "work") })
	execCmd(t, ep, "rename-window -t work api")
	execCmd(t, ep, `send-keys -t work "cd '`+src+`'; echo one-$((40+2)); touch ../printed" Enter`)
	execCmd(t, ep, "split-window -t work -h")
	execCmd(t, ep, `send-keys -t work "ngid=$NGMUX_PANE; echo $NGMUX_PANE > '`+dir+`/uid'" Enter`)
	var uid string
	eventually(t, "the second pane runs", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "uid"))
		uid = strings.TrimSpace(string(b))
		return uid != ""
	})
	execCmd(t, ep, `agent report --pane `+uid+` --kind claude --session conv-1 --state idle --dir "`+src+`"`)
	execCmd(t, ep, "agent register api --pane "+uid)
	execCmd(t, ep, "new-window -t work")
	eventually(t, "the first pane prints", func() bool {
		_, err := os.Stat(filepath.Join(dir, "printed"))
		return err == nil
	})
	if late {
		eventually(t, "all of it is saved", func() bool {
			var all strings.Builder
			files, _ := filepath.Glob(filepath.Join(dir, "ngmux", "*", "*"))
			for _, f := range files {
				b, _ := os.ReadFile(f)
				all.Write(b)
			}
			return strings.Contains(all.String(), "one-42") && strings.Contains(all.String(), "conv-1") &&
				strings.Count(all.String(), `"dir"`) == 3
		})
	}

	end(ep, first)
	_ = first.Wait()

	start()
	if ls := execCmd(t, ep, "ls"); !strings.Contains(ls, "work: 2 windows, 3 panes") {
		t.Fatalf("came back: %q", ls)
	}
	if lsw := execCmd(t, ep, "list-windows -t work"); !strings.Contains(lsw, "api") {
		t.Errorf("windows: %q", lsw)
	}
	eventually(t, "the conversation is opened again", func() bool {
		return strings.Contains(execCmd(t, ep, "agent read api"), "claude[--resume conv-1] in "+src)
	})
	// The first pane is where it was, below what it showed.
	execCmd(t, ep, "select-window -t work 0")
	execCmd(t, ep, `send-keys -t work:0.0 "pwd > '`+dir+`/pwd'; echo $NGMUX_PANE > '`+dir+`/uid0'" Enter`)
	eventually(t, "the shell is in its folder", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "pwd"))
		return strings.TrimSpace(string(b)) == src
	})
	var uid0 string
	eventually(t, "the first pane has an id", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "uid0"))
		uid0 = strings.TrimSpace(string(b))
		return uid0 != ""
	})
	execCmd(t, ep, "agent register first --pane "+uid0)
	if text := execCmd(t, ep, "agent read first"); !strings.Contains(text, "one-42") || !strings.Contains(text, "ngmux restored this pane") {
		t.Errorf("the first pane shows\n%s", text)
	}
	killServer(ep)
}
