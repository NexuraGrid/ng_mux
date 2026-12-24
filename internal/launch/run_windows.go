//go:build windows

package launch

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
)

// runChild runs prog on this console until it ends.
func runChild(prog string, argv []string) error {
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, os.Interrupt) // for the agent, not for this process
	defer signal.Stop(sigs)

	cmd := exec.Command(prog, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		return nil
	}
	return err
}

func runShell(argv []string) error { return runChild(argv[0], argv) }
