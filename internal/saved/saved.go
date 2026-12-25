// Package saved keeps on disk what a daemon needs to build its sessions again
// after a reboot, a crash or a power cut. It knows files, not sessions: the
// daemon fills in State and acts on it.
//
// A server has one folder, with one file for the layout and one for the text of
// each pane, so that a busy pane does not make the others be written again.
// Every file is replaced as a whole and flushed to the disk first: whenever the
// power goes, the previous one or the new one is there.
package saved

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Version is that of the format. A daemon does not read a newer one.
const Version = 1

// State is every session of a server.
type State struct {
	Version  int       `json:"version"`
	Front    string    `json:"front,omitempty"` // the session used last
	Sessions []Session `json:"sessions"`
}

type Session struct {
	Name    string   `json:"name"`
	Cols    int      `json:"cols"`
	Rows    int      `json:"rows"`
	Current int      `json:"current"`
	Windows []Window `json:"windows"`
}

// Window has its panes in the order of the leaves of Layout.
type Window struct {
	Name   string `json:"name"`
	Active int    `json:"active"` // an index in Panes
	Zoomed bool   `json:"zoomed,omitempty"`
	Layout *Node  `json:"layout"`
	Panes  []Pane `json:"panes"`
}

// Node is a split, or a pane when Split is empty.
type Node struct {
	Split string  `json:"split,omitempty"` // SideBySide or Stacked
	Ratio float64 `json:"ratio,omitempty"`
	A     *Node   `json:"a,omitempty"`
	B     *Node   `json:"b,omitempty"`
}

const (
	SideBySide = "side-by-side"
	Stacked    = "stacked"
)

type Pane struct {
	Dir   string `json:"dir,omitempty"`
	Text  string `json:"text,omitempty"` // the name of its text, see SaveText
	Agent *Agent `json:"agent,omitempty"`
}

// Agent is the coding agent that ran in a pane.
type Agent struct {
	Name       string `json:"name"`
	Named      bool   `json:"named,omitempty"`
	Kind       string `json:"kind"`
	Session    string `json:"session"` // the agent's own id for its conversation
	Account    string `json:"account,omitempty"`
	Role       string `json:"role,omitempty"`
	TakesTasks bool   `json:"takesTasks,omitempty"`
}

const (
	layoutFile = "sessions.json"
	closedFile = "closed.json"
	textSuffix = ".txt"
	tmpSuffix  = ".tmp"
)

// Store is the folder of one server.
type Store struct{ dir string }

// Open returns the store of the server with that name. It touches no file.
func Open(server string) (*Store, error) {
	base, err := baseDir(runtime.GOOS, os.Getenv, os.UserHomeDir)
	if err != nil {
		return nil, err
	}
	return &Store{dir: filepath.Join(base, "ngmux", "server-"+url.QueryEscape(server))}, nil
}

// baseDir is where programs keep state that must outlive a reboot. The cache
// folder is not: users and systems empty it.
func baseDir(goos string, getenv func(string) string, home func() (string, error)) (string, error) {
	if goos == "windows" {
		if dir := getenv("LOCALAPPDATA"); dir != "" {
			return dir, nil
		}
		return "", errors.New("%LOCALAPPDATA% is not set")
	}
	if dir := getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return dir, nil
	}
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".local", "state"), nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// Exists reports whether there are sessions to bring back.
func (s *Store) Exists() bool {
	_, err := os.Stat(s.path(layoutFile))
	return err == nil
}

// Load returns what was saved, nil if nothing was.
func (s *Store) Load() (*State, error) {
	b, err := os.ReadFile(s.path(layoutFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", s.path(layoutFile), err)
	}
	if head.Version < 1 || head.Version > Version {
		return nil, fmt.Errorf("%s has version %d, this ngmux reads up to %d", s.path(layoutFile), head.Version, Version)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", s.path(layoutFile), err)
	}
	return &st, nil
}

// Save replaces the layout, and then deletes the texts that it does not name.
func (s *Store) Save(st State) error {
	st.Version = Version
	b, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	if err := s.write(layoutFile, b); err != nil {
		return err
	}
	used := make(map[string]bool)
	for _, sess := range st.Sessions {
		for _, w := range sess.Windows {
			for _, p := range w.Panes {
				used[p.Text] = true
			}
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, textSuffix) && !used[name] || strings.HasSuffix(name, tmpSuffix) {
			_ = os.Remove(s.path(name))
		}
	}
	return nil
}

// SaveText stores the text of a pane under a key of letters, digits and dashes,
// and returns the name to put in Pane.Text.
func (s *Store) SaveText(key string, text []byte) (name string, err error) {
	name = key + textSuffix
	return name, s.write(name, text)
}

// Text returns a pane's text and when it was saved.
func (s *Store) Text(name string) ([]byte, time.Time, error) {
	if name != filepath.Base(name) || !strings.HasSuffix(name, textSuffix) {
		return nil, time.Time{}, fmt.Errorf("bad name %q", name)
	}
	b, err := os.ReadFile(s.path(name))
	if err != nil {
		return nil, time.Time{}, err
	}
	fi, err := os.Stat(s.path(name))
	if err != nil {
		return nil, time.Time{}, err
	}
	return b, fi.ModTime(), nil
}

// write replaces a file so that a power cut leaves the old one or the new one.
func (s *Store) write(name string, data []byte) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, name+".*"+tmpSuffix) // mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), s.path(name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if d, err := os.Open(s.dir); err == nil { // the rename itself; not possible on Windows
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// Close notes that the user closed every session. Until Forget, Reopen undoes it.
func (s *Store) Close() error {
	err := os.Rename(s.path(layoutFile), s.path(closedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Reopen undoes Close, unless another daemon started since: it dropped what was
// closed, or saved its own sessions.
func (s *Store) Reopen() error {
	if s.Exists() {
		return nil
	}
	err := os.Rename(s.path(closedFile), s.path(layoutFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// DropClosed forgets sessions whose daemon ended between Close and Forget. A new
// daemon calls it before it can close any of its own.
func (s *Store) DropClosed() { _ = os.Remove(s.path(closedFile)) }

// Forget ends what Close began. The texts stay if another daemon has the
// folder by now: it deletes those it does not use.
func (s *Store) Forget() error {
	if err := os.Remove(s.path(closedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if s.Exists() {
		return nil
	}
	texts, _ := filepath.Glob(s.path("*" + textSuffix))
	for _, t := range texts {
		_ = os.Remove(t)
	}
	return nil
}

func (s *Store) asideDir() string { return s.dir + ".bad" }

// SetAside moves what could not be read out of the way, in place of what was
// set aside before, and returns where it is.
func (s *Store) SetAside() (string, error) {
	if err := os.RemoveAll(s.asideDir()); err != nil {
		return "", err
	}
	return s.asideDir(), os.Rename(s.dir, s.asideDir())
}

// CopyAside is SetAside for sessions that are partly in use: they also stay.
func (s *Store) CopyAside() (string, error) {
	if err := os.RemoveAll(s.asideDir()); err != nil {
		return "", err
	}
	aside := &Store{dir: s.asideDir()}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		b, err := os.ReadFile(s.path(e.Name()))
		if err == nil {
			err = aside.write(e.Name(), b)
		}
		if err != nil {
			return "", err
		}
	}
	return aside.dir, nil
}

// DropTexts deletes the text of every pane, also of what was set aside.
func (s *Store) DropTexts() {
	for _, dir := range []string{s.dir, s.asideDir()} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if name := e.Name(); strings.HasSuffix(name, textSuffix) || strings.HasSuffix(name, tmpSuffix) {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

// Delete removes everything that was ever saved.
func (s *Store) Delete() error {
	return errors.Join(os.RemoveAll(s.dir), os.RemoveAll(s.asideDir()))
}
