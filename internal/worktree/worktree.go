// Package worktree gives a coding agent a copy of a git repository of its own: a
// worktree on a new branch, so that agents on the same repository do not write
// over each other's files.
package worktree

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Tree is a worktree that Create made.
type Tree struct {
	Root   string // its folder
	Dir    string // the folder in it that matches the one it was made from
	Branch string

	repo   string // the main working tree, or the repository if it is bare
	commit string // where the branch started
}

// Root is the top folder of the working tree dir is in, "" if it is in none.
func Root(dir string) string {
	out, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return filepath.FromSlash(out)
}

// home is the main working tree of dir's repository, or the repository itself if
// it has none.
func home(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("git is not installed")
	} else if err != nil {
		return "", fmt.Errorf("%s is not in a git repository", dir)
	}
	if strings.HasPrefix(out, "--") { // it did not know the option
		return "", errors.New("this git is too old: a copy needs 2.31 or later")
	}
	common := filepath.FromSlash(out)
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common), nil
	}
	// The repository of a submodule, or one made so, is not in its folder.
	if own, err := git(dir, "rev-parse", "--absolute-git-dir"); err == nil && own == out {
		if root := Root(dir); root != "" {
			return root, nil
		}
	}
	return common, nil
}

// place is where a worktree called name that is made from dir goes: next to home,
// and for a submodule next to the outermost repository, which would see it as a
// change.
func place(dir, home, name string) string {
	if _, err := os.Lstat(filepath.Join(home, ".git")); err != nil {
		// Only the repository is known, which can be anywhere. From one of the
		// worktrees made here, the new one goes next to it.
		if siblings := filepath.Dir(Root(dir)); strings.HasSuffix(siblings, "-worktrees") {
			return filepath.Join(siblings, name)
		}
	}
	base := strings.TrimSuffix(filepath.Base(home), ".git")
	for {
		super, err := git(home, "rev-parse", "--show-superproject-working-tree")
		if err != nil || super == "" {
			break
		}
		home = filepath.FromSlash(super)
	}
	return filepath.Join(filepath.Dir(home), base+"-worktrees", name)
}

// Taken reports whether a worktree called name could not be made from dir because
// its folder or its branch exists.
func Taken(dir, name string) bool {
	h, err := home(dir)
	if err != nil {
		return false
	}
	if _, err := os.Lstat(place(dir, h, name)); err == nil {
		return true
	}
	// Also a branch below it: with docs/readme there can be no docs.
	found, err := git(dir, "for-each-ref", "--count=1", "refs/heads/"+name)
	return err == nil && found != ""
}

// Create makes a worktree called name on a new branch of that name, from the
// commit dir is on. It goes in <repository>-worktrees, next to the repository.
func Create(dir, name string) (Tree, error) {
	h, err := home(dir)
	if err != nil {
		return Tree{}, err
	}
	if _, err := git(dir, "check-ref-format", "--branch", name); err != nil {
		return Tree{}, fmt.Errorf("%q cannot be the name of a branch", name)
	}
	commit, err := git(dir, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return Tree{}, fmt.Errorf("%s has no commits yet: make one first", h)
	}
	if Taken(dir, name) {
		return Tree{}, fmt.Errorf("there is already a branch or a worktree called %q", name)
	}
	t := Tree{Root: place(dir, h, name), Branch: name, repo: h, commit: commit}
	t.Dir = t.Root
	// The branch first and by itself: if this works it is ours, and can be taken
	// back if the rest fails.
	if _, err := git(dir, "branch", "--no-track", name, commit); err != nil {
		return Tree{}, fmt.Errorf("git branch: %w", err)
	}
	if _, err := git(dir, "worktree", "add", "--quiet", t.Root, name); err != nil {
		err = fmt.Errorf("git worktree: %w", err)
		if undo := t.Remove(); undo != nil {
			err = fmt.Errorf("%w (part of %s stays: %v)", err, t.Root, undo)
		}
		return Tree{}, err
	}
	if sub, err := git(dir, "rev-parse", "--show-prefix"); err == nil && sub != "" {
		in := filepath.Join(t.Root, filepath.FromSlash(sub))
		if fi, err := os.Stat(in); err == nil && fi.IsDir() {
			t.Dir = in
		}
	}
	return t, nil
}

// Remove takes back a worktree nobody worked in. It fails if there are changes in
// it, and keeps the branch if it has commits of its own.
func (t Tree) Remove() error {
	if _, err := os.Stat(t.Root); err == nil { // it may never have been made
		if _, err := git(t.repo, "worktree", "remove", t.Root); err != nil {
			return err
		}
	}
	parent := filepath.Dir(t.Root)
	if fi, err := os.Lstat(parent); err == nil && fi.IsDir() { // not a file of the user's
		_ = os.Remove(parent) // only if it is empty
	}
	if tip, err := git(t.repo, "rev-parse", "refs/heads/"+t.Branch); err != nil || tip != t.commit {
		return fmt.Errorf("the branch %s has commits, so it stays", t.Branch)
	}
	// Not -d: that compares with the branch of the main working tree, which may
	// lack the commit this one started from.
	_, err := git(t.repo, "branch", "--quiet", "-D", t.Branch)
	return err
}

// git runs git in dir and returns what it prints. The error is git's message.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX":
			// Set by git for its hooks, about the repository they run for.
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

const (
	maxSlug      = 24
	maxSlugWords = 4
)

var accents = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u", "ñ", "n", "ç", "c")

// Slug makes a short name for an agent, a branch and a folder out of a text: its
// first words. It is "" if nothing in the text can be used.
func Slug(text string) string {
	words := strings.FieldsFunc(accents.Replace(strings.ToLower(text)), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_')
	})
	s := ""
	for n, w := range words {
		for strings.Contains(w, "..") { // git refuses it
			w = strings.ReplaceAll(w, "..", ".")
		}
		w = strings.Trim(w, "._")
		if n == maxSlugWords {
			break
		}
		if w == "" {
			continue
		}
		if s != "" && len(s)+1+len(w) > maxSlug {
			break
		}
		if s != "" {
			s += "-"
		}
		s += w
	}
	s = strings.TrimRight(s[:min(len(s), maxSlug)], "._-")
	if strings.HasSuffix(s, ".lock") { // git keeps that ending for itself
		s = strings.TrimSuffix(s, ".lock") + "-lock"
	}
	return s
}
