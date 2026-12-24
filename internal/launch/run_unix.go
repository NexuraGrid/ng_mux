//go:build unix

package launch

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// runChild runs prog on this terminal until it ends.
func runChild(prog string, argv []string) error {
	// What the keyboard sends goes to this process as well, which must outlive
	// the agent. Catching the signals, unlike ignoring them, does not change
	// them for the child.
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	defer signal.Stop(sigs)

	p, err := os.StartProcess(prog, argv, &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return err
	}
	pid := p.Pid
	defer p.Release()
	for {
		var ws syscall.WaitStatus
		_, err := syscall.Wait4(pid, &ws, syscall.WUNTRACED, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
		case err != nil:
			return err
		case ws.Stopped():
			// Ctrl-Z in the agent: there is no shell to bring it back with fg.
			_ = syscall.Kill(pid, syscall.SIGCONT)
		default:
			return nil
		}
	}
}

func runShell(argv []string) error {
	prog, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(prog, argv, os.Environ())
}
