package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/agenthook"
	"github.com/MauricioJC3/ng_mux/internal/client"
	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/launch"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

const agentUsage = `ngmux agent - coding agents running in panes

  ngmux agent install claude|codex [--yes]
                             add ngmux's hooks to that agent's configuration;
                             shows the change and asks first, unless --yes
  ngmux agent uninstall claude|codex [--yes]
                             remove them again
  ngmux agent hint           say which agents of this machine have no hooks yet
  ngmux agent new [NAME] [TEXT] [--kind claude|codex] [--dir FOLDER]
                  [--worktree] [--role R]
                             start an agent in a window of its own, in this
                             folder or in FOLDER, and tell it TEXT. --worktree
                             gives it a copy of the repository on a new branch,
                             both called NAME. A single word is the name, a
                             phrase is the text. Easier: Ctrl-b a, then n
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

  ngmux agent ask NAME [TEXT]
                             give that agent a task; its answer comes back to
                             the agent that asked. Without TEXT, read it from
                             the standard input
  ngmux agent send NAME [TEXT]
                             the same, but no answer comes back
  ngmux agent tasks [--json] list tasks and messages
  ngmux agent task ID        print one, with its answer
  ngmux agent wait ID [--timeout 10m]
                             wait for its answer and print it
  ngmux agent cancel ID      give up on it

An agent takes work from others only once you allow it: t in the Ctrl-b a panel,
or 'set agent-tasks on' in the config file.

Window tabs show the most urgent state of their agents: ! blocked, % out of
quota, * working, - idle, ? unknown. Ctrl-b a lists all of them.
`

// paneEnv is set by the daemon in every pane: the pane's id.
const paneEnv = "NGMUX_PANE"

// hookBudget bounds what a hook spends talking to the daemon. Codex gives some
// hooks one second, and an agent must never wait for a stuck ngmux.
const hookBudget = 700 * time.Millisecond

// gotBudget is what a hook spends besides, once it gave something to the agent,
// on saying so.
const gotBudget = 250 * time.Millisecond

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
		// only what the daemon has for them, whatever happens.
		if len(args) == 2 {
			agentHook(ep, sub, args[1], os.Stdin, os.Stdout, os.Getenv(paneEnv))
		}
		return nil
	case "install", "uninstall":
		return agentInstall(sub, args[1:], os.Stdin, os.Stdout)
	case "hint":
		agentHint(os.Stdout)
		return nil
	case "new":
		return agentNew(ep, args[1:], os.Stdout, os.Getenv(paneEnv))
	case "run":
		if len(args) != 2 {
			return errors.New("agent run is for ngmux itself: use ngmux agent new")
		}
		return launch.Run(args[1], func() { agentEnded(ep, os.Getenv(paneEnv)) })
	case "ask", "send":
		return agentAsk(ep, sub, args[1:], os.Stdin, os.Getenv(paneEnv))
	case "wait":
		return agentWait(ep, args[1:], os.Stdout)
	case "register", "report", "cancel":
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

// agentHook passes on to the daemon what a hook of an agent says, and to the
// agent, on out, what the daemon has for it. Outside an ngmux pane there is
// nobody to tell.
func agentHook(ep ipc.Endpoint, sub, kind string, in io.Reader, out io.Writer, pane string) {
	if pane == "" {
		return
	}
	query := func(cmd string, args []string, limit time.Duration) string {
		reply, err := client.Query(ep, client.JoinArgs(append([]string{"agent", cmd, "--pane", pane}, args...)), limit)
		if err != nil {
			return "" // also an older server, which knows no turns
		}
		return reply
	}
	type answer struct {
		output []byte
		got    []string // tells the daemon that the agent has it
	}
	answers := make(chan answer, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		input, err := io.ReadAll(io.LimitReader(in, maxHookInput))
		if err != nil {
			return
		}
		if sub == "statusline" {
			if report := agenthook.Statusline(input); report != nil {
				query("report", report, hookBudget)
			}
			return
		}
		report := agenthook.Report(kind, input, os.Getenv)
		if pid := codexPID(kind); pid > 0 && report != nil {
			report = append(report, "--pid", strconv.Itoa(pid))
		}
		turn := agenthook.ReadTurn(kind, input, os.Getenv)
		if turn != nil && turn.Ends {
			i := slices.Index(report, "--state")
			if i >= 0 && report[i+1] == "limited" {
				turn.Fail(agenthook.NoQuota)
			}
			if text := query("turn", turn.Args, hookBudget); text != "" {
				answers <- answer{turn.Output(text), turn.Got()}
				if i >= 0 {
					report = slices.Delete(report, i, i+2) // it goes on working
				}
			}
		}
		if report != nil {
			query("report", report, hookBudget)
		}
		if turn != nil && !turn.Ends {
			if text := query("turn", turn.Args, hookBudget); text != "" {
				answers <- answer{turn.Output(text), turn.Got()}
			}
		}
		if folder := agenthook.Folder(kind, input, os.Getenv); folder != nil {
			query("report", folder, hookBudget)
		}
	}()
	select {
	case <-done:
	case <-time.After(hookBudget):
	}
	select {
	case a := <-answers:
		if _, err := out.Write(a.output); err == nil {
			query("turn", a.got, gotBudget)
		}
	default:
	}
}

// codexPID is the process of the Codex that runs this hook, 0 if not found.
// Unlike Claude Code it does not tell, and without it nobody notices when it is
// killed.
func codexPID(kind string) int {
	if kind != agenthook.Codex {
		return 0
	}
	pid := os.Getppid()
	for range 4 { // a shell or two may stand between
		name, parent := processInfo(pid)
		if strings.HasPrefix(name, "codex") {
			return pid
		}
		if pid = parent; pid <= 1 {
			break
		}
	}
	return 0
}

// agentNew is `ngmux agent new [NAME] [TEXT] [flags]`. A single argument of more
// than one word is the text.
func agentNew(ep ipc.Endpoint, args []string, out io.Writer, pane string) error {
	n := client.NewAgent{Pane: pane}
	switch { // agents mark what they run
	case os.Getenv("CLAUDECODE") != "":
		n.By = agenthook.Claude
	case os.Getenv("CODEX_THREAD_ID") != "":
		n.By = agenthook.Codex
	}
	var rest []string
	for i := 0; i < len(args); i++ {
		value := map[string]*string{"--kind": &n.Kind, "--dir": &n.Dir, "--role": &n.Role}[args[i]]
		switch {
		case args[i] == "--":
			rest = append(rest, args[i+1:]...)
			i = len(args)
		case args[i] == "--worktree":
			n.Worktree = true
		case value != nil:
			if i++; i == len(args) || args[i] == "" {
				return fmt.Errorf("%s needs a value", args[i-1])
			}
			*value = args[i]
		case strings.HasPrefix(args[i], "-"):
			return fmt.Errorf("unknown option %s (see ngmux agent help)", args[i])
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) > 0 && (len(rest) > 1 || !strings.ContainsAny(rest[0], " \t\n")) {
		n.Name, rest = rest[0], rest[1:]
	}
	n.Text = strings.Join(rest, " ")
	_, said, err := n.Start(ep)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, said)
	return nil
}

// agentEnded says that the program of the pane's agent ended.
func agentEnded(ep ipc.Endpoint, pane string) {
	if pane != "" {
		_, _ = client.Query(ep, client.JoinArgs([]string{"agent", "ended", "--pane", pane}), hookBudget)
	}
}

// agentAsk is `ngmux agent ask|send NAME [TEXT]`. Without TEXT it is read from
// in.
func agentAsk(ep ipc.Endpoint, sub string, args []string, in io.Reader, pane string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: ngmux agent %s NAME [TEXT]; without TEXT it is read from the standard input", sub)
	}
	text := strings.Join(args[1:], " ")
	if text == "" || text == "-" {
		b, err := io.ReadAll(io.LimitReader(in, 1<<20))
		if err != nil {
			return err
		}
		text = string(b)
	}
	return client.Exec(ep, client.JoinArgs(withPane([]string{"agent", sub, args[0], "--text", text}, pane)))
}

// agentWait is `ngmux agent wait ID [--timeout D]`: it prints the answer once
// there is one.
func agentWait(ep ipc.Endpoint, args []string, out io.Writer) error {
	var limit time.Duration
	if len(args) == 3 && args[1] == "--timeout" {
		var err error
		if limit, err = time.ParseDuration(args[2]); err != nil || limit <= 0 {
			return fmt.Errorf("bad --timeout %q: want for example 90s or 10m", args[2])
		}
	} else if len(args) != 1 {
		return errors.New("usage: ngmux agent wait ID [--timeout 10m]")
	}
	for start := time.Now(); ; time.Sleep(300 * time.Millisecond) {
		reply, err := client.Query(ep, client.JoinArgs([]string{"agent", "task", args[0], "--json"}), 0)
		if err != nil {
			return err
		}
		var t protocol.TaskInfo
		if err := json.Unmarshal([]byte(reply), &t); err != nil {
			return err
		}
		switch {
		case t.State == "done":
			if t.Answer != "" {
				fmt.Fprintln(out, t.Answer)
			}
			return nil
		case t.Over:
			return fmt.Errorf("task #%d has no answer: %s", t.ID, t.Answer)
		case limit > 0 && time.Since(start) >= limit:
			return fmt.Errorf("task #%d is still %s", t.ID, t.State)
		}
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

// agentHint tells how to connect the agents found on this machine that are not
// connected yet, and nothing if there are none. The installers and the update
// end with it.
func agentHint(out io.Writer) {
	var lines []string
	for _, kind := range []string{agenthook.Claude, agenthook.Codex} {
		if _, err := exec.LookPath(kind); err != nil {
			continue
		}
		if c, err := agenthook.Uninstall(kind, "ngmux"); err != nil || !c.Empty() {
			continue // not a file ngmux can edit, or its hooks are there
		}
		line := "  ngmux agent install " + kind
		if kind == agenthook.Codex {
			line += "    then open codex and trust the hooks with /hooks"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(out, "\nngmux can show what your coding agents are doing and let them share work.")
	fmt.Fprintln(out, "To connect them, once (it shows the change and asks first):")
	fmt.Fprintln(out, strings.Join(lines, "\n"))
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
