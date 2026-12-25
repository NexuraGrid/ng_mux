package vterm

import (
	"net/url"
	"os"
	"strings"
)

// WorkDir is the folder that the shell last said it is in, "" if it never did.
func (t *Term) WorkDir() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.workDir
}

// onWorkDir is vt10x's hook for OSC 7 and OSC 9;9. It runs inside t.t.Write
// with t.mu held.
func (t *Term) onWorkDir(dir string) {
	if dir = localDir(dir, os.Hostname); dir != "" {
		t.workDir = dir
	}
}

// localDir is the path that a shell reported, "" if it is on another machine:
// one the user went to with ssh.
func localDir(dir string, hostname func() (string, error)) string {
	if !strings.Contains(dir, "://") {
		return dir
	}
	u, err := url.Parse(dir)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		if name, err := hostname(); err != nil || !strings.EqualFold(u.Host, name) {
			return ""
		}
	}
	if p := u.Path; len(p) > 2 && p[0] == '/' && p[2] == ':' {
		return p[1:] // Windows: file:///C:/src
	}
	return u.Path
}
