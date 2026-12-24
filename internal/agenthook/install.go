package agenthook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// events are the hooks each kind of agent needs. Interrupt matters as much as
// Stop: an interrupted turn has no Stop.
var events = map[string][]string{
	Claude: {"SessionStart", "UserPromptSubmit", "PermissionRequest", "PostToolUse",
		"PostToolUseFailure", "Stop", "StopFailure", "Interrupt", "SessionEnd"},
	Codex: {"SessionStart", "UserPromptSubmit", "PermissionRequest", "PostToolUse",
		"Stop", "Interrupt", "SessionEnd"},
}

// hookTimeout is in seconds, and the most Codex allows for some events.
const hookTimeout = 3

// Change is an edit to an agent's configuration file, not yet written.
type Change struct {
	Path   string // the file itself, symbolic links resolved
	Events []string
	// Command is what the hooks run.
	Command string
	// Statusline is whether ngmux is, or was, the status line command too.
	Statusline bool
	// OtherStatusline is whether the user has a status line of their own, which
	// is left alone. Without ngmux there, usage is unknown.
	OtherStatusline bool

	old, new []byte
	hadOurs  bool // old already has hooks of ngmux
	mode     fs.FileMode
}

// Empty reports whether there is nothing to write.
func (c *Change) Empty() bool { return bytes.Equal(c.old, c.new) }

// Backup is where Write keeps the file as it was without ngmux's hooks.
func (c *Change) Backup() string { return c.Path + ".ngmux-backup" }

// OldBackup reports whether Backup is from an earlier Write, so it lacks what
// the user changed in the file since.
func (c *Change) OldBackup() bool { return c.hadOurs }

// Write saves the change, keeping a copy of a file that existed. The file is
// replaced in one step, so an agent reading it never sees half of it.
func (c *Change) Write() error {
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	now, err := os.ReadFile(c.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !bytes.Equal(now, c.old) {
		return fmt.Errorf("%s changed in the meantime, try again", c.Path)
	}
	if err == nil && !c.hadOurs {
		if err := replaceFile(c.Backup(), c.old, c.mode); err != nil {
			return err
		}
	}
	return replaceFile(c.Path, c.new, c.mode)
}

func replaceFile(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ngmux-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// configPath is the file with the user's hooks for kind.
func configPath(kind string, getenv func(string) string, home string) string {
	if kind == Codex {
		if dir := getenv("CODEX_HOME"); dir != "" {
			return filepath.Join(dir, "hooks.json")
		}
		return filepath.Join(home, ".codex", "hooks.json")
	}
	if dir := getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "settings.json")
	}
	return filepath.Join(home, ".claude", "settings.json")
}

// Install prepares adding ngmux's hooks for kind to the user's configuration.
// ngmux is how a shell runs this program. Nothing the user has is touched, and
// hooks from an earlier Install are replaced.
func Install(kind, ngmux string) (*Change, error) { return prepare(kind, ngmux, true) }

// Uninstall prepares removing them.
func Uninstall(kind, ngmux string) (*Change, error) { return prepare(kind, ngmux, false) }

func prepare(kind, ngmux string, install bool) (*Change, error) {
	if err := CheckKind(kind); err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	c := &Change{Path: configPath(kind, os.Getenv, home), Events: events[kind], mode: 0o600}
	if real, err := filepath.EvalSymlinks(c.Path); err == nil {
		c.Path = real
	} else if _, err := os.Lstat(c.Path); err == nil {
		return nil, fmt.Errorf("%s is a link to a file that is not there", c.Path)
	}
	c.old, err = os.ReadFile(c.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !install {
			return c, nil
		}
	case err != nil:
		return nil, err
	default:
		st, err := os.Stat(c.Path)
		if err != nil {
			return nil, err
		}
		c.mode = st.Mode().Perm()
	}
	if err := c.edit(kind, ngmux, install); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Path, err)
	}
	return c, nil
}

// ours returns whether a command is one that Install writes: the whole of it,
// run by this ngmux or by one that was elsewhere (ngmux.exe, ngmux-dev). A
// longer command that also runs ngmux is the user's.
func ours(kind, what, ngmux string) func(command string) bool {
	tail := " agent " + what + " " + kind
	return func(command string) bool {
		prog, ok := strings.CutSuffix(command, tail)
		return ok && (prog == ngmux || ngmuxProgram.MatchString(prog))
	}
}

var ngmuxProgram = regexp.MustCompile("^(\"([^\"]*[/\\\\])?ngmux[^/\\\\\"]*\"|([^\\s\"'|&;<>()$`]*[/\\\\])?ngmux[^/\\\\\\s\"'|&;<>()$`]*)$")

type handler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

// edit computes c.new from c.old: ngmux's entries out, then in again to
// install.
func (c *Change) edit(kind, ngmux string, install bool) error {
	root := object{}
	if len(bytes.TrimSpace(c.old)) > 0 {
		if err := json.Unmarshal(c.old, &root); err != nil {
			return fmt.Errorf("not a JSON object, left as it is: %w", err)
		}
	}
	hooks := object{}
	raw, hadHooks := root.get("hooks")
	if hadHooks {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return fmt.Errorf(`"hooks" is not a JSON object, left as it is: %w`, err)
		}
	}
	removed, err := removeHooks(&hooks, ours(kind, "hook", ngmux))
	if err != nil {
		return err
	}

	hasLine := false
	if kind == Claude {
		var line handler
		if raw, ok := root.get("statusLine"); ok && string(raw) != "null" {
			if json.Unmarshal(raw, &line) == nil && ours(kind, "statusline", ngmux)(line.Command) {
				root.del("statusLine")
				removed, c.Statusline = true, true
			} else {
				hasLine = true
			}
		}
	}

	c.hadOurs = removed
	if !install {
		if !removed {
			c.new = c.old
			return nil
		}
		if len(hooks) == 0 {
			root.del("hooks")
		} else {
			root.set("hooks", hooks)
		}
		c.new, err = root.format(c.old)
		return err
	}

	c.Command = ngmux + " agent hook " + kind
	for _, ev := range c.Events {
		var groups []json.RawMessage
		if raw, ok := hooks.get(ev); ok {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return fmt.Errorf("hooks for %s are not a list, left as they are: %w", ev, err)
			}
		}
		group, err := marshal(map[string][]handler{"hooks": {{"command", c.Command, hookTimeout}}})
		if err != nil {
			return err
		}
		hooks.set(ev, append(groups, group))
	}
	root.set("hooks", hooks)
	c.OtherStatusline = hasLine
	c.Statusline = kind == Claude && !hasLine
	if c.Statusline {
		root.set("statusLine", handler{Type: "command", Command: ngmux + " agent statusline " + kind})
	}
	c.new, err = root.format(c.old)
	return err
}

// removeHooks drops the handlers whose command is ours, and the groups and
// events that leaves empty. Everything else keeps its exact text.
func removeHooks(hooks *object, isOurs func(string) bool) (removed bool, err error) {
	for _, m := range append(object(nil), *hooks...) {
		var groups []json.RawMessage
		if json.Unmarshal(m.val, &groups) != nil {
			continue // not something ngmux wrote
		}
		kept, touched := []json.RawMessage{}, false
		for _, raw := range groups {
			var group object
			var list []json.RawMessage
			if json.Unmarshal(raw, &group) != nil {
				kept = append(kept, raw)
				continue
			}
			if hs, ok := group.get("hooks"); !ok || json.Unmarshal(hs, &list) != nil {
				kept = append(kept, raw)
				continue
			}
			rest := []json.RawMessage{}
			for _, h := range list {
				var hd handler
				if json.Unmarshal(h, &hd) == nil && isOurs(hd.Command) {
					continue
				}
				rest = append(rest, h)
			}
			switch {
			case len(rest) == len(list):
				kept = append(kept, raw)
				continue
			case len(rest) > 0:
				group.set("hooks", rest)
				raw, err = marshal(group)
				if err != nil {
					return false, err
				}
				kept = append(kept, raw)
			}
			touched = true
		}
		if !touched {
			continue
		}
		removed = true
		if len(kept) == 0 {
			hooks.del(m.key)
		} else {
			hooks.set(m.key, kept)
		}
	}
	return removed, nil
}

// object is a JSON object that keeps the order of its members and the exact
// text of their values, so editing a user's file changes only what it must.
type object []member

type member struct {
	key string
	val json.RawMessage
}

func (o object) index(key string) int {
	for i := range o {
		if o[i].key == key {
			return i
		}
	}
	return -1
}

func (o object) get(key string) (json.RawMessage, bool) {
	if i := o.index(key); i >= 0 {
		return o[i].val, true
	}
	return nil, false
}

func (o *object) del(key string) {
	if i := o.index(key); i >= 0 {
		*o = append((*o)[:i:i], (*o)[i+1:]...)
	}
}

// set replaces the value of key, or adds it at the end. v must be encodable.
func (o *object) set(key string, v any) {
	raw, err := marshal(v)
	if err != nil {
		panic("agenthook: " + err.Error()) // only our own types get here
	}
	if i := o.index(key); i >= 0 {
		(*o)[i].val = raw
		return
	}
	*o = append(*o, member{key, raw})
}

func (o *object) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil {
		return err
	} else if t != json.Delim('{') {
		return fmt.Errorf("found %v where an object should be", t)
	}
	*o = object{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		if o.index(key.(string)) >= 0 {
			// Only one of them counts for the agent. Which one to edit is for
			// the user to say.
			return fmt.Errorf("%q is there twice", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return err
		}
		*o = append(*o, member{key.(string), val})
	}
	return nil
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := marshal(m.key)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(m.val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshal is json.Marshal without turning <, > and & into escapes, which are
// common in shell commands.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

var firstIndent = regexp.MustCompile(`^\s*\{\r?\n([ \t]+)"`)

// format lays the object out with the indentation that like uses.
func (o object) format(like []byte) ([]byte, error) {
	indent := "  "
	if m := firstIndent.FindSubmatch(like); m != nil {
		indent = string(m[1])
	}
	raw, err := marshal(o)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", indent); err != nil {
		return nil, err
	}
	if len(like) == 0 || strings.HasSuffix(string(like), "\n") {
		b.WriteByte('\n')
	}
	return b.Bytes(), nil
}
