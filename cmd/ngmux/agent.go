package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/agenthook"
	"github.com/MauricioJC3/ng_mux/internal/client"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
)

const agentUsage = `ngmux agent - coding agents running in panes

  ngmux agent install claude|codex [--yes]
                             add ngmux's hooks to that agent's configuration;
                             shows the change and asks first, unless --yes
  ngmux agent uninstall claude|codex [--yes]
                             remove them again
  ngmux agent list [--json]  list agents: state, quota used, where they are
  ngmux agent read NAME [--lines N]
                             print the last lines of the agent's pane (50)
  ngmux agent read NAME --last
                             print its answer at the end of its last turn
  ngmux agent focus NAME     go to its pane (from Ctrl-b : or a key binding)
  ngmux agent register NAME [--kind K] [--account A] [--role R] [--pane ID]
                             name the agent of this pane
  ngmux agent report --state S [--usage PERCENT] [--resets-at UNIX] [--pane ID]
                             tell ngmux what the agent of this pane is doing:
                             working, blocked, idle, limited or exited

Window tabs show the most urgent state of their agents: ! blocked, % out of
quota, * working, - idle, ? unknown. Ctrl-b a lists all of them.
`

// paneEnv is set by the daemon in every pane: the pane's id.
const paneEnv = "NGMUX_PANE"

// hookBudget bounds what a hook spends talking to the daemon. Codex gives some
// hooks one second, and an agent must never wait for a stuck ngmux.
const hookBudget = 700 * time.Millisecond

// maxHookInput bounds what is read of a hook's input, which can hold a whole
// file an agent is writing.
const maxHookInput = 64 << 20

// cmdAgent is `ngmux agent ...`: a few subcommands run here, the daemon does
// the rest.
func cmdAgent(ep ipc.Endpoint, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "", "help", "-h", "--help":
		fmt.Print(agentUsage)
		return nil
	case "hook", "statusline":
		// Run by the agents, which take output or a failure as an answer: say
		// nothing, whatever happens.
		if len(args) == 2 {
			agentHook(ep, sub, args[1], os.Stdin, os.Getenv(paneEnv))
		}
		return nil
	case "install", "uninstall":
		return agentInstall(sub, args[1:], os.Stdin, os.Stdout)
	case "register", "report":
		args = withPane(args, os.Getenv(paneEnv))
	}
	return client.Exec(ep, client.JoinArgs(append([]string{"agent"}, args...)))
}

// withPane adds the pane this process runs in, unless args name one.
func withPane(args []string, pane string) []string {
	if pane == "" || hasFlag(args, "--pane") {
		return args
	}
	return append(args[:len(args):len(args)], "--pane", pane)
}

// agentHook passes on to the daemon what a hook of an agent says. Outside an
// ngmux pane there is nobody to tell.
func agentHook(ep ipc.Endpoint, sub, kind string, in io.Reader, pane string) {
	if pane == "" {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		input, err := io.ReadAll(io.LimitReader(in, maxHookInput))
		if err != nil {
			return
		}
		var report []string
		if sub == "statusline" {
			report = agenthook.Statusline(input)
		} else {
			report = agenthook.Report(kind, input, os.Getenv)
		}
		if report != nil {
			args := append([]string{"agent", "report", "--pane", pane}, report...)
			_, _ = client.Query(ep, client.JoinArgs(args), hookBudget)
		}
	}()
	select {
	case <-done:
	case <-time.After(hookBudget):
	}
}

// agentInstall adds ngmux's hooks to an agent's configuration, or removes them,
// after showing the change and asking.
func agentInstall(sub string, args []string, in io.Reader, out io.Writer) error {
	yes := false
	var kinds []string
	for _, a := range args {
		if a == "--yes" || a == "-y" {
			yes = true
		} else {
			kinds = append(kinds, a)
		}
	}
	if len(kinds) != 1 {
		return fmt.Errorf("agent %s needs one agent: claude or codex", sub)
	}
	kind := kinds[0]

	self, err := selfCommand()
	if err != nil {
		return err
	}
	if sub == "install" && strings.ContainsAny(strings.Trim(self, `"`), "$`\"\\") {
		return fmt.Errorf("a shell would not read the path %s as it is: put ngmux in your PATH or move it", self)
	}
	prepare := agenthook.Install
	if sub == "uninstall" {
		prepare = agenthook.Uninstall
	}
	c, err := prepare(kind, self)
	if err != nil {
		return err
	}
	if c.Empty() {
		fmt.Fprintf(out, "Nothing to change in %s\n", c.Path)
		return nil
	}

	if sub == "install" {
		fmt.Fprintf(out, "This adds to %s\n\n  hooks    %s\n  running  %s\n", c.Path, strings.Join(c.Events, ", "), c.Command)
		if c.Statusline {
			fmt.Fprintf(out, "  status line, to read the quota used; it shows nothing\n")
		}
		fmt.Fprintf(out, "\nYour own hooks and settings stay as they are.\n")
	} else {
		fmt.Fprintf(out, "This removes ngmux's hooks from %s\n", c.Path)
	}
	if !yes {
		fmt.Fprint(out, "Go ahead? (y/n) ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return errors.New("nothing was changed")
		}
	}
	if err := c.Write(); err != nil {
		return err
	}
	fmt.Fprintln(out, "Done.")
	if _, err := os.Stat(c.Backup()); err == nil {
		what := "The file as it was"
		if c.OldBackup() {
			what = "The file from before ngmux's hooks, without what you changed since"
		}
		fmt.Fprintf(out, "%s: %s\n", what, c.Backup())
	}
	if sub == "uninstall" {
		return nil
	}
	if c.OtherStatusline {
		fmt.Fprintln(out, "You have a status line of your own, so it was left alone and the quota used will show as unknown.")
	}
	if kind == agenthook.Codex {
		fmt.Fprintln(out, "Codex does not run new hooks until you trust them: open codex and use /hooks.")
	}
	fmt.Fprintf(out, "It applies to %s sessions started from now on, inside ngmux panes.\n", kind)
	return nil
}

// selfCommand is how a shell runs this program: by name if that finds it, so
// the hooks survive a reinstall elsewhere, by its full path otherwise.
func selfCommand() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if found, err := exec.LookPath("ngmux"); err == nil && sameFile(found, self) {
		return "ngmux", nil
	}
	return `"` + filepath.ToSlash(self) + `"`, nil
}

func sameFile(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}
