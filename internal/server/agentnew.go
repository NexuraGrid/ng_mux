package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/MauricioJC3/ng_mux/internal/launch"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
	"github.com/MauricioJC3/ng_mux/internal/ptyx"
)

// maxAgents is how many agents can run before another agent may not start more.
// The user always may.
const maxAgents = 12

// startable are the agents ngmux can start: those that take what to do as their
// last argument, and whose name is also that of their program.
// internal/client has the same list, agentKinds.
var startable = []string{"claude", "codex"}

// agentNew is `agent new NAME --kind KIND --dir DIR [--role ROLE] [--text TEXT]
// [--pane ID] [--by KIND]`: it opens a window where that agent runs. Worktrees and defaults
// are up to the client.
//
// --pane is where the command was run. From a shell the text is what the user
// tells the new agent. From an agent it becomes a task, so that nobody takes
// another agent's words for the user's. --by says that an agent ran the command,
// for one that ngmux does not know because it has no hooks.
func (s *Server) agentNew(args []string) (string, error) {
	flags, rest, err := agentArgs(args, "pane kind dir role text by", "")
	if err != nil {
		return "", err
	}
	if len(rest) != 1 {
		return "", errors.New("agent new needs one name")
	}
	name, kind, dir := rest[0], flags["kind"], flags["dir"]
	text := strings.TrimSpace(printable(flags["text"]))
	if err := checkAgentName(name); err != nil {
		return "", err
	}
	if !slices.Contains(startable, kind) {
		return "", fmt.Errorf("ngmux cannot start %q, only %s", kind, strings.Join(startable, " or "))
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%q is not a folder", dir)
	}
	if _, err := s.findAgent(kind); err != nil {
		return "", fmt.Errorf("%s is not installed, or not in the PATH that ngmux was started with", kind)
	}
	if len(text) > maxTaskText {
		return "", fmt.Errorf("the text has %d bytes, more than %d: write it to a file and name the file", len(text), maxTaskText)
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}

	s.agentMu.Lock()
	sess, by, err := s.openAgent(self, name, text, flags)
	s.agentMu.Unlock()
	if err != nil {
		return "", err
	}
	s.markDirty(sess)
	s.resetAllClients()

	out := fmt.Sprintf("Started %s (%s) in %s.", name, kind, printable(dir))
	if by == "" {
		return out, nil
	}
	s.notifyAll(fmt.Sprintf("%s started the agent %s: Ctrl-b a goes to it", by, name))
	if text != "" {
		ask := []string{name, "--text", text}
		if pane, ok := flags["pane"]; ok {
			ask = append(ask, "--pane", pane)
		}
		told, err := s.agentAsk(false, ask, true)
		if err != nil {
			return "", fmt.Errorf("%s runs, but did not get the task: %w", name, err)
		}
		out += " " + told
	}
	return out, nil
}

// openAgent opens the window of a new agent and returns its session, and the
// name of the agent that asked for it, "" if that was the user. Caller holds
// agentMu.
func (s *Server) openAgent(self, name, text string, flags map[string]string) (sess *session, by string, err error) {
	names := s.agentNames()
	if _, taken := names[name]; taken {
		return nil, "", fmt.Errorf("an agent called %q already exists", name)
	}
	fromPane := false
	if _, ok := flags["pane"]; ok {
		uid, err := paneFlag(flags)
		if err != nil {
			return nil, "", err
		}
		s.eachPane(func(in *session, _, _ int, p *pane) bool {
			if p.uid != uid {
				return true
			}
			sess, fromPane = in, true
			if p.agent != nil && p.agent.state != agentExited {
				by = p.agent.name
			}
			return false
		})
	}
	if by == "" && flags["by"] != "" {
		by = printable(flags["by"])
	}
	if by != "" && len(names) >= maxAgents {
		return nil, "", fmt.Errorf("%d agents run already: ask the user to start another, with n in the Ctrl-b a panel", len(names))
	}
	if sess == nil {
		if sess = s.frontSession(); sess == nil {
			return nil, "", errors.New("there is no session: run ngmux first")
		}
	}

	kind, dir := flags["kind"], flags["dir"]
	spec := launch.Spec{Dir: dir, Argv: []string{kind}, Shell: sess.shellArgv()}
	if len(spec.Shell) == 0 {
		spec.Shell = ptyx.Shell()
	}
	if text != "" && by == "" {
		spec.Argv = append(spec.Argv, "--", text) // it may start with a dash
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	cur := sess.cur
	w, err := sess.spawnWindowWith(name, append([]string{self}, spec.Args()...), sess.cols, sess.contentRows())
	if err != nil {
		return nil, "", err
	}
	if !fromPane || by != "" {
		sess.cur = cur // the user did not ask for it here
	}
	for _, p := range w.panes {
		p.agent = &agent{name: name, named: true, kind: kind, role: printable(flags["role"]), dir: printable(dir), repo: repoOf(dir),
			state: agentUnknown, since: time.Now(), usage: -1, mail: mail{accepts: s.opts.agentTasks}}
	}
	return sess, by, nil
}

// agentEnded is `agent ended`: the program that `agent new` started in the pane
// is over, and only a shell is left. Unlike the end of a session, which /clear is
// too, this frees the name.
func (s *Server) agentEnded(args []string) error {
	flags, _, err := agentArgs(args, "pane", "")
	if err != nil {
		return err
	}
	uid, err := paneFlag(flags)
	if err != nil {
		return err
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	defer s.pumpMail()
	return s.withPane(uid, func(p *pane) error {
		p.agent = nil
		return nil
	})
}

// frontSession is the attached session the user typed in last, or the first one
// if none is attached.
func (s *Server) frontSession() *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var front *session
	for c := range s.clients {
		if sess := s.sessions[c.session()]; sess != nil && (front == nil || sess.lastInput.Load() > front.lastInput.Load()) {
			front = sess
		}
	}
	if front == nil && len(s.order) > 0 {
		front = s.sessions[s.order[0]]
	}
	return front
}

// agentPlaces is `agent places`: the folders that panes are in.
func (s *Server) agentPlaces() (string, error) {
	front := s.frontSession()
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	places := protocol.AgentPlaces{Dirs: []string{}, Accepts: s.opts.agentTasks}
	s.eachPane(func(sess *session, win, _ int, p *pane) bool {
		dir := p.dir()
		if dir == "" {
			return true
		}
		if sess == front && win == sess.cur && p.win.active == p.id {
			places.Dirs = slices.DeleteFunc(places.Dirs, func(d string) bool { return d == dir })
			places.Dirs = slices.Insert(places.Dirs, 0, dir)
		} else if !slices.Contains(places.Dirs, dir) {
			places.Dirs = append(places.Dirs, dir)
		}
		return true
	})
	b, err := json.Marshal(places)
	return string(b), err
}

// dir is the folder of the pane's agent or else of its shell, "" if unknown.
// Caller holds the session's mu.
func (p *pane) dir() string {
	if p.agent != nil && p.agent.state != agentExited && p.agent.dir != "" {
		return p.agent.dir
	}
	system := ""
	if pt, ok := p.pt.(interface{ Pid() int }); ok {
		system = ptyx.WorkDir(pt.Pid())
	}
	said := p.vt.WorkDir()
	if said == "" {
		said = p.promptDir
	}
	// Windows only knows where a PowerShell was started. Elsewhere what the
	// system says is always right, and the shell's word may be an old one.
	if system == "" || runtime.GOOS == "windows" && said != "" {
		return said
	}
	return system
}

// repoOf is the top of the git repository that dir is in, "" for none.
func repoOf(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	for dir = filepath.Clean(dir); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return ""
		}
	}
}

// within reports whether dir is parent or inside it.
func within(dir, parent string) bool {
	if parent == "" {
		return false
	}
	rel, err := filepath.Rel(parent, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// maxNeighbours bounds how many agents one is told about.
const maxNeighbours = 10

const neighbourly = "When you change something that the work of one of them relies on, such as an API it uses, tell it with \"ngmux agent send NAME 'what changed'\"."

// neighbours describes the agents that run next to a: who they are, not what
// they do now, which changes all the time. Caller holds agentMu.
func (s *Server) neighbours(a *agent) string {
	var all []string
	s.eachPane(func(_ *session, _, _ int, p *pane) bool {
		o := p.agent
		if o == nil || o == a || o.state == agentExited {
			return true
		}
		var about []string
		if o.kind != "" {
			about = append(about, o.kind)
		}
		if o.role != "" {
			about = append(about, fmt.Sprintf("role %q", o.role))
		}
		if o.dir != "" {
			about = append(about, fmt.Sprintf("works in %q", o.dir))
		}
		one := fmt.Sprintf("%q", o.name)
		if len(about) > 0 {
			one += " (" + strings.Join(about, ", ") + ")"
		}
		all = append(all, one)
		return true
	})
	if n := len(all); n > maxNeighbours {
		all = append(all[:maxNeighbours], fmt.Sprintf("%d more", n-maxNeighbours))
	}
	return strings.Join(all, ", ")
}

// news tells a, with a prompt of the user's, that other agents run next to it
// than it last heard. Caller holds agentMu.
func (s *Server) news(a *agent) string {
	now := s.neighbours(a)
	if now == a.told {
		return ""
	}
	a.told = now
	if now == "" {
		return "ngmux: no other agent runs next to you any more. This is only for you to know."
	}
	return "ngmux: the agents next to you are now " + now + ". This is only for you to know. " + neighbourly
}
