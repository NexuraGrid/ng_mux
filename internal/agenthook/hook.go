// Package agenthook is what ngmux knows about each kind of coding agent: how to
// read the hooks it runs, and how to add ngmux's own to its configuration. The
// daemon knows none of it, only the reports this package produces.
package agenthook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxMessage bounds the last answer sent to the daemon.
const maxMessage = 16 << 10

// event is the part ngmux reads of what an agent gives its hooks. Claude Code
// and Codex use the same names.
type event struct {
	Name        string `json:"hook_event_name"`
	Session     string `json:"session_id"`
	Subagent    string `json:"agent_id"`
	Source      string `json:"source"`
	Tool        string `json:"tool_name"`
	Error       string `json:"error"`
	LastMessage string `json:"last_assistant_message"`
	Transcript  string `json:"transcript_path"`
	Prompt      string `json:"prompt"`
	StopActive  bool   `json:"stop_hook_active"`
	Cwd         string `json:"cwd"`
}

// Report turns the input of a hook into the arguments of `ngmux agent report`.
// It returns nil when the event says nothing about the state of the pane's agent:
// also when this one was started by another, which is the one the user sees.
func Report(kind string, input []byte, getenv func(string) string) []string {
	var ev event
	if json.Unmarshal(input, &ev) != nil {
		return nil
	}
	// What a subagent does matters only where it stops everything: its
	// permission prompts.
	onTool := ev.Name == "PermissionRequest" || ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure"
	if ev.Subagent != "" && !onTool {
		return nil
	}
	tool := ev.Tool
	if ev.Subagent != "" {
		tool = ev.Subagent + "/" + tool
	}

	args := identity(kind, ev, getenv)
	if args == nil {
		return nil
	}
	add := func(more ...string) { args = append(args, more...) }

	switch ev.Name {
	case "SessionStart":
		if ev.Source == "compact" {
			return nil // it can happen in the middle of a turn
		}
		add("--state", "idle")
	case "UserPromptSubmit":
		add("--state", "working")
	case "PermissionRequest":
		add("--state", "blocked", "--for", tool)
	case "PostToolUse", "PostToolUseFailure":
		// The first sign that a permission was given. It can also arrive after
		// an interrupt, so it only ever ends a wait.
		add("--state", "working", "--from", "blocked", "--for", tool)
	case "Stop":
		state := "idle"
		if kind == Codex {
			u := codexUsage(ev.Transcript)
			add(u.args()...)
			if u.limited {
				state = "limited"
			}
		}
		add("--state", state)
		if ev.LastMessage != "" {
			add("--message", clip(ev.LastMessage, maxMessage))
		}
	case "StopFailure":
		// Its message is the text of the error, not an answer: leave it out.
		if ev.Error == "rate_limit" {
			add("--state", "limited")
		} else {
			add("--state", "idle")
		}
	case "Interrupt":
		add("--state", "idle")
	case "SessionEnd":
		add("--state", "exited")
	default:
		return nil
	}
	return args
}

// Folder is the arguments of the `ngmux agent report` that says where the agent
// works, nil if this hook does not tell. It goes apart from Report's: a daemon
// from before it refuses all of a report that has it.
func Folder(kind string, input []byte, getenv func(string) string) []string {
	var ev event
	if json.Unmarshal(input, &ev) != nil || ev.Subagent != "" || ev.Session == "" || ev.Cwd == "" ||
		ev.Name != "SessionStart" && ev.Name != "UserPromptSubmit" || identity(kind, ev, getenv) == nil {
		return nil
	}
	return []string{"--session", ev.Session, "--dir", ev.Cwd}
}

// identity is the arguments that say which agent speaks, nil if it is one that
// another agent started.
func identity(kind string, ev event, getenv func(string) string) []string {
	// Agents mark the environment of what they run. Codex adds nothing to that
	// of its hooks, so there any mark is another agent's.
	if t := getenv("CODEX_THREAD_ID"); t != "" && t != ev.Session {
		return nil
	}
	if kind == Codex && getenv("CLAUDECODE") != "" {
		return nil
	}
	args := []string{"--kind", kind}
	if ev.Session != "" {
		args = append(args, "--session", ev.Session)
	}
	if kind == Claude {
		// Claude Code marks its own hooks as well, so one started by another
		// looks the same. The daemon tells them apart by their process.
		if pid, err := strconv.Atoi(getenv("CLAUDE_PID")); err == nil && pid > 0 {
			args = append(args, "--pid", strconv.Itoa(pid))
		}
	}
	return args
}

// Turn is a hook where a turn starts or ends: the daemon may have something
// for the agent then, which the hook's output gives it.
type Turn struct {
	// Args are those of `ngmux agent turn`.
	Args []string
	// Ends is whether the turn is over. The daemon must hear of that before the
	// report that the agent is idle.
	Ends bool

	event string
}

// typedLine is what the daemon types into an idle agent, and nothing else: the
// user may well write "ngmux: fix issue #4".
var typedLine = regexp.MustCompile(`^\s*ngmux: (?:work on task|read message|read the answer of \S+ to task) #(\d+)(?: from \S+)?\s*$`)

// Fail makes the end of a turn one that left the work undone.
func (t *Turn) Fail(reason string) {
	t.Args = []string{t.Args[0], t.Args[1], "--on", "failure", "--reason", reason}
}

// NoQuota is why an agent out of quota stops.
const NoQuota = "it ran out of quota"

// ReadTurn returns the turn a hook's input tells of, nil for none.
func ReadTurn(kind string, input []byte, getenv func(string) string) *Turn {
	var ev event
	if json.Unmarshal(input, &ev) != nil || ev.Subagent != "" || ev.Session == "" ||
		identity(kind, ev, getenv) == nil {
		return nil
	}
	t := &Turn{event: ev.Name, Args: []string{"--session", ev.Session}}
	add := func(more ...string) { t.Args = append(t.Args, more...) }
	switch ev.Name {
	case "SessionStart":
		if ev.Source == "compact" {
			return nil
		}
		add("--on", "start")
	case "UserPromptSubmit":
		add("--on", "prompt")
		if m := typedLine.FindStringSubmatch(ev.Prompt); m != nil {
			add("--id", m[1])
		}
	case "Stop":
		t.Ends = true
		add("--on", "stop", "--message", clip(ev.LastMessage, maxMessage))
		if ev.StopActive {
			add("--again")
		}
	case "StopFailure":
		t.Ends = true
		reason := "it stopped with an error"
		if ev.Error == "rate_limit" {
			reason = NoQuota
		}
		add("--on", "failure", "--reason", reason)
	case "Interrupt":
		t.Ends = true
		add("--on", "interrupt")
	default:
		return nil
	}
	return t
}

// Got is the arguments of `ngmux agent turn` that say the agent has what the
// daemon gave for it.
func (t *Turn) Got() []string { return []string{t.Args[0], t.Args[1], "--on", "got"} }

// Output is what the hook prints so that the agent gets text.
func (t *Turn) Output(text string) []byte {
	var v any
	if t.Ends {
		v = map[string]any{"decision": "block", "reason": text}
	} else {
		v = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": t.event, "additionalContext": text}}
	}
	b, _ := json.Marshal(v)
	return b
}

// clip cuts s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// usage is how much of its quota an agent has spent: that of the window
// closest to running out.
type usage struct {
	known    bool
	percent  float64
	resetsAt int64
	limited  bool // the agent said it ran out
}

func (u *usage) add(percent *float64, resetsAt int64) {
	if percent != nil && (!u.known || *percent > u.percent) {
		u.known, u.percent, u.resetsAt = true, *percent, resetsAt
	}
}

func (u usage) args() []string {
	if !u.known {
		return nil
	}
	return []string{
		"--usage", strconv.FormatFloat(u.percent, 'f', -1, 64),
		"--resets-at", strconv.FormatInt(u.resetsAt, 10),
	}
}

// Statusline turns the input Claude Code gives its status line command into the
// arguments of `ngmux agent report`, or nil if it holds no usage: that needs a
// subscription and a first answer in the session.
func Statusline(input []byte) []string {
	type window struct {
		Used     *float64 `json:"used_percentage"`
		ResetsAt float64  `json:"resets_at"`
	}
	var in struct {
		Session string            `json:"session_id"`
		Limits  map[string]window `json:"rate_limits"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	var u usage
	for _, name := range []string{"five_hour", "seven_day", "spend_limit"} {
		if w, ok := in.Limits[name]; ok {
			u.add(w.Used, int64(w.ResetsAt))
		}
	}
	if !u.known {
		return nil
	}
	args := []string{"--kind", Claude}
	if in.Session != "" {
		args = append(args, "--session", in.Session)
	}
	return append(args, u.args()...)
}

// transcriptTail is how much of the end of a Codex session file is searched for
// its usage, which it writes after every model response.
const transcriptTail = 256 << 10

// codexUsage reads the last usage in a Codex session file. The file is internal
// to Codex, not a documented format: anything unexpected is unknown usage.
func codexUsage(path string) usage {
	if path == "" {
		return usage{}
	}
	f, err := os.Open(path)
	if err != nil {
		return usage{}
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return usage{}
	} else if st.Size() > transcriptTail {
		if _, err := f.Seek(-transcriptTail, io.SeekEnd); err != nil {
			return usage{}
		}
	}
	tail, err := io.ReadAll(io.LimitReader(f, transcriptTail))
	if err != nil {
		return usage{}
	}
	type window struct {
		Used     *float64 `json:"used_percent"`
		ResetsAt int64    `json:"resets_at"`
	}
	for len(tail) > 0 {
		tail = bytes.TrimRight(tail, "\n")
		i := bytes.LastIndexByte(tail, '\n')
		line := tail[i+1:]
		tail = tail[:i+1]
		if !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var rec struct {
			Payload struct {
				Type   string `json:"type"`
				Limits *struct {
					Primary   *window `json:"primary"`
					Secondary *window `json:"secondary"`
					Reached   *string `json:"rate_limit_reached_type"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Payload.Type != "token_count" || rec.Payload.Limits == nil {
			continue
		}
		l := rec.Payload.Limits
		u := usage{limited: l.Reached != nil && *l.Reached != ""}
		for _, w := range []*window{l.Primary, l.Secondary} {
			if w != nil {
				u.add(w.Used, w.ResetsAt)
			}
		}
		return u
	}
	return usage{}
}

// Kinds of agent there is an adapter for.
const (
	Claude = "claude"
	Codex  = "codex"
)

// CheckKind returns an error unless kind has an adapter.
func CheckKind(kind string) error {
	if kind != Claude && kind != Codex {
		return fmt.Errorf("no adapter for %q (there is one for %s)", kind, strings.Join([]string{Claude, Codex}, " and "))
	}
	return nil
}
