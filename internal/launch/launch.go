// Package launch runs a coding agent as the first program of a pane and leaves a
// shell there when the agent ends. The daemon starts the pane with
// `ngmux agent run SPEC`, so no shell has to read, and quote, what the user wrote.
package launch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/term"
)

// Spec is what to run in a pane.
type Spec struct {
	Dir   string   `json:"dir"`
	Argv  []string `json:"argv"`  // the agent
	Shell []string `json:"shell"` // what follows it
}

// Args are the arguments that make ngmux run s. They hold no character that a
// shell or Windows would change.
func (s Spec) Args() []string {
	b, _ := json.Marshal(s)
	return []string{"agent", "run", base64.RawURLEncoding.EncodeToString(b)}
}

func parse(arg string) (Spec, error) {
	var s Spec
	b, err := base64.RawURLEncoding.DecodeString(arg)
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err == nil && (len(s.Argv) == 0 || len(s.Shell) == 0) {
		err = errors.New("nothing to run")
	}
	if err != nil {
		return s, fmt.Errorf("agent run is for ngmux itself: %w", err)
	}
	return s, nil
}

// Run runs the agent of arg, the last of Spec.Args, then ended, and then the
// shell. On Unix it does not return unless something fails.
func Run(arg string, ended func()) error {
	s, err := parse(arg)
	if err != nil {
		return err
	}
	if err := os.Chdir(s.Dir); err != nil {
		fmt.Fprintf(os.Stderr, "ngmux: %v\r\n", err)
	} else {
		os.Setenv("PWD", s.Dir)
		runAgent(s.Argv)
	}
	ended()
	return runShell(s.Shell)
}

func runAgent(argv []string) {
	prog, err := exec.LookPath(argv[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "ngmux: %s is not installed, or not in the PATH that ngmux was started with\n", argv[0])
		return
	}
	argv, dropped := safeForBatch(runtime.GOOS, prog, argv)
	if dropped != "" {
		fmt.Fprintf(os.Stderr, "ngmux: Windows cannot pass this text on to %s, so paste it there:\n\n%s\n\n", argv[0], dropped)
	}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		if state, err := term.GetState(fd); err == nil {
			defer term.Restore(fd, state) // an agent that is killed leaves it raw
		}
	}
	if err := runChild(prog, argv); err != nil {
		fmt.Fprintf(os.Stderr, "ngmux: %s: %v\n", argv[0], err)
	}
}

// safeForBatch leaves the text for the agent out when Windows would run a batch
// file with it: cmd.exe would read parts of it as commands.
func safeForBatch(goos, prog string, argv []string) (safe []string, dropped string) {
	ext := strings.ToLower(filepath.Ext(prog))
	if goos != "windows" || ext != ".cmd" && ext != ".bat" || len(argv) < 2 {
		return argv, ""
	}
	if last := argv[len(argv)-1]; strings.ContainsAny(last, "\"%!&|<>^()\r\n") {
		return argv[:1], last
	}
	return argv, ""
}
