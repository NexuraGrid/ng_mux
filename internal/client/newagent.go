package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/ipc"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/worktree"
)

// startTimeout bounds each question to the daemon while an agent is started.
const startTimeout = 5 * time.Second

// agentKinds are the agents ngmux can start.
var agentKinds = []string{"claude", "codex"}

// NewAgent is an agent to start. Whatever is left empty gets a default.
type NewAgent struct {
	Name     string
	Kind     string
	Dir      string
	Role     string
	Text     string // what it is told first
	Worktree bool   // give it a copy of the repository on a branch of its own
	Pane     string // the pane the command was run in, "" for none
	By       string // what kind of agent ran the command, "" for the user
}

// installedKinds are the agents found on this machine, or all of them if none
// is: the PATH of the daemon may be another.
func installedKinds() []string {
	var found []string
	for _, k := range agentKinds {
		if _, err := exec.LookPath(k); err == nil {
			found = append(found, k)
		}
	}
	if len(found) == 0 {
		return agentKinds
	}
	return found
}

// pickName is the name of the agent: the one given or else one made up from what
// it is for, that no other agent has. taken is worktree.Taken.
func (n NewAgent) pickName(running []protocol.AgentInfo, taken func(dir, name string) bool) string {
	if n.Name != "" {
		return n.Name
	}
	base := ""
	if n.Worktree {
		base = worktree.Slug(n.Text)
	}
	if base == "" {
		base = worktree.Slug(filepath.Base(n.Dir))
	}
	if base == "" {
		base = n.Kind
	}
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if !hasAgent(running, name) && !(n.Worktree && taken(n.Dir, name)) {
			return name
		}
	}
}

func hasAgent(running []protocol.AgentInfo, name string) bool {
	return slices.ContainsFunc(running, func(a protocol.AgentInfo) bool { return a.Name == name })
}

// expandHome turns a leading ~ into the user's home folder.
func expandHome(dir string) string {
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return home + dir[1:] // with the separator it may end in
		}
	}
	return dir
}

// agentPlaces asks the daemon what a new agent can be offered. It is also how to
// find out that the daemon is too old to start one.
func agentPlaces(ep ipc.Endpoint) (p protocol.AgentPlaces, err error) {
	out, err := Query(ep, "agent places --json", startTimeout)
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = errors.New("the ngmux server does not answer")
		}
		if strings.HasPrefix(err.Error(), "unknown ") {
			err = errors.New("the running server is an older ngmux: restart it with 'ngmux kill-server', which ends its sessions")
		}
		return p, err
	}
	return p, json.Unmarshal([]byte(out), &p)
}

// Start starts the agent. It returns its name and what the daemon said.
func (n NewAgent) Start(ep ipc.Endpoint) (name, said string, err error) {
	if n.Dir, err = filepath.Abs(expandHome(n.Dir)); err != nil {
		return "", "", err
	}
	if fi, err := os.Stat(n.Dir); err != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("there is no folder %s", n.Dir)
	}
	if n.Kind == "" {
		n.Kind = installedKinds()[0]
	}
	if !slices.Contains(agentKinds, n.Kind) {
		return "", "", fmt.Errorf("ngmux cannot start %q, only %s", n.Kind, strings.Join(agentKinds, " or "))
	}
	if _, err := agentPlaces(ep); err != nil {
		return "", "", err
	}
	running, err := listAgents(ep)()
	if err != nil {
		return "", "", err
	}
	if n.Name != "" && hasAgent(running, n.Name) {
		return "", "", fmt.Errorf("an agent called %q already exists", n.Name)
	}
	name = n.pickName(running, worktree.Taken)

	var tree worktree.Tree
	if n.Worktree {
		if tree, err = worktree.Create(n.Dir, name); err != nil {
			return "", "", err
		}
		n.Dir = tree.Dir
	}
	args := []string{"agent", "new", name, "--kind", n.Kind, "--dir", n.Dir}
	for flag, v := range map[string]string{"--role": n.Role, "--text": n.Text, "--pane": n.Pane, "--by": n.By} {
		if v != "" {
			args = append(args, flag, v)
		}
	}
	said, err = Query(ep, JoinArgs(args), startTimeout)
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = fmt.Errorf("the ngmux server does not answer; if %s does not start, its folder is %s", name, n.Dir)
		}
		if n.Worktree && !agentStarted(ep, name) {
			if undo := tree.Remove(); undo != nil {
				err = fmt.Errorf("%w (%s stays: %v)", err, tree.Root, undo)
			}
		}
		return "", "", err
	}
	return name, said, nil
}

// agentStarted reports whether the agent may run after all, although the daemon
// said that something went wrong or nothing at all.
func agentStarted(ep ipc.Endpoint, name string) bool {
	running, err := listAgents(ep)()
	return err != nil || hasAgent(running, name)
}

// projects are the folders to offer for a new agent, best first: where the user
// is, where other panes are, and the repositories next to those.
func projects(dirs []string) []string {
	home, _ := os.UserHomeDir()
	var out, last []string
	add := func(dir string) {
		if dir == "" || slices.Contains(out, dir) || slices.Contains(last, dir) {
			return
		}
		if dir == home || dir == filepath.Dir(dir) {
			last = append(last, dir) // hardly a project
			return
		}
		out = append(out, dir)
	}
	var roots []string
	for _, dir := range dirs {
		add(dir)
		if root := worktree.Root(dir); root != "" {
			add(root)
			if !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
	}
	for _, root := range roots {
		parent := filepath.Dir(root)
		entries, _ := os.ReadDir(parent)
		for _, e := range entries {
			dir := filepath.Join(parent, e.Name())
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				add(dir)
			}
		}
	}
	return append(out, last...)
}
