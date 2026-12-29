package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo is a repository called api with one commit that has a subfolder.
func repo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "api")
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "a.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", "first")
	return dir
}

func TestCreateAndRemove(t *testing.T) {
	dir := repo(t)
	w, err := Create(dir, "fix-login")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(dir), "api-worktrees", "fix-login")
	if w.Root != want || w.Dir != want || w.Branch != "fix-login" {
		t.Fatalf("worktree = %+v, want it in %s", w, want)
	}
	if got := runGit(t, w.Dir, "branch", "--show-current"); got != "fix-login" {
		t.Fatalf("branch = %q", got)
	}
	if _, err := Create(dir, "fix-login"); err == nil {
		t.Fatal("a name in use was taken again")
	}
	runGit(t, dir, "branch", "docs/readme") // git cannot have docs as well
	if !Taken(dir, "fix-login") || !Taken(dir, "docs") || Taken(dir, "doc") || Taken(dir, "other") {
		t.Fatal("Taken is wrong")
	}
	if err := w.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if got := runGit(t, dir, "branch", "--list", "fix-login"); got != "" {
		t.Fatalf("the branch is still there: %q", got)
	}
}

// Started from a subfolder the agent works in the same one of its copy, and from
// a worktree the new one goes next to it and not inside.
func TestCreateFromSubfolderAndWorktree(t *testing.T) {
	dir := repo(t)
	w, err := Create(filepath.Join(dir, "web"), "one")
	if err != nil {
		t.Fatal(err)
	}
	if w.Dir != filepath.Join(w.Root, "web") {
		t.Fatalf("Dir = %s, want web in %s", w.Dir, w.Root)
	}
	runGit(t, w.Root, "commit", "-q", "--allow-empty", "-m", "ahead of main")
	second, err := Create(w.Dir, "two")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(second.Root) != filepath.Dir(w.Root) {
		t.Fatalf("%s is not next to %s", second.Root, w.Root)
	}
	if err := second.Remove(); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(); err == nil || runGit(t, dir, "branch", "--list", "one") == "" {
		t.Fatalf("a branch with commits was deleted (%v)", err)
	}
}

// A hook of git gives what it runs variables that point to another repository.
func TestCreateIgnoresGitEnvironment(t *testing.T) {
	dir := repo(t)
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "nowhere"))
	w, err := Create(dir, "one")
	if err != nil || !strings.HasPrefix(w.Root, filepath.Dir(dir)) {
		t.Fatalf("%+v, %v", w, err)
	}
}

func TestCreateErrors(t *testing.T) {
	dir := repo(t)
	if _, err := Create(t.TempDir(), "x"); err == nil || !strings.Contains(err.Error(), "not in a git repository") {
		t.Errorf("outside a repository: %v", err)
	}
	if _, err := Create(dir, "a..b"); err == nil {
		t.Error("a bad branch name was accepted")
	}
	empty := t.TempDir()
	runGit(t, empty, "init", "-q")
	if _, err := Create(empty, "x"); err == nil || !strings.Contains(err.Error(), "no commits") {
		t.Errorf("without commits: %v", err)
	}
	if _, err := os.Stat(empty + "-worktrees"); !os.IsNotExist(err) {
		t.Errorf("a folder was left behind: %v", err)
	}
}

// Git can fail with part of the work done: nothing of it may stay.
func TestCreateCleansUpAfterGit(t *testing.T) {
	left := func(t *testing.T, dir string) {
		t.Helper()
		if _, err := Create(dir, "one"); err == nil {
			t.Fatal("no error")
		}
		if got := runGit(t, dir, "branch", "--list", "one"); got != "" {
			t.Errorf("the branch stayed: %q", got)
		}
		if _, err := os.Stat(filepath.Join(dir+"-worktrees", "one")); !os.IsNotExist(err) {
			t.Errorf("the folder stayed: %v", err)
		}
	}
	t.Run("a hook fails", func(t *testing.T) {
		dir := repo(t)
		if err := os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "hooks", "post-checkout"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		left(t, dir)
	})
	t.Run("no room for the folder", func(t *testing.T) {
		dir := repo(t)
		if err := os.WriteFile(dir+"-worktrees", []byte("mine"), 0o644); err != nil { // a file is in its place
			t.Fatal(err)
		}
		if _, err := Create(dir, "one"); err == nil {
			t.Fatal("no error")
		}
		if got := runGit(t, dir, "branch", "--list", "one"); got != "" {
			t.Errorf("the branch stayed: %q", got)
		}
		if b, err := os.ReadFile(dir + "-worktrees"); err != nil || string(b) != "mine" {
			t.Errorf("a file of the user is gone: %q, %v", b, err)
		}
	})
}

// A copy of a submodule inside the outer repository would show up there as a
// change, and one next to a git folder kept elsewhere would not be found.
func TestCreateOutsideOfOtherRepositories(t *testing.T) {
	lib := repo(t)
	base := filepath.Dir(lib)
	super := filepath.Join(base, "super")
	runGit(t, base, "init", "-q", super)
	runGit(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "vendor/lib")
	w, err := Create(filepath.Join(super, "vendor", "lib"), "job")
	if err != nil || w.Root != filepath.Join(base, "lib-worktrees", "job") {
		t.Fatalf("submodule: %+v, %v", w, err)
	}
	nextTo(t, w)
	if err := w.Remove(); err != nil {
		t.Fatal(err)
	}

	store := t.TempDir()
	runGit(t, base, "init", "-q", "--separate-git-dir", filepath.Join(store, "x.git"), filepath.Join(base, "work"))
	runGit(t, filepath.Join(base, "work"), "commit", "-q", "--allow-empty", "-m", "x")
	if w, err = Create(filepath.Join(base, "work"), "job"); err != nil || w.Root != filepath.Join(base, "work-worktrees", "job") {
		t.Fatalf("git folder elsewhere: %+v, %v", w, err)
	}
	nextTo(t, w)
	if err := w.Remove(); err != nil {
		t.Fatal(err)
	}
}

// nextTo checks that a copy made from w goes next to it, and can be taken back.
func nextTo(t *testing.T, w Tree) {
	t.Helper()
	second, err := Create(w.Dir, "second")
	if err != nil || filepath.Dir(second.Root) != filepath.Dir(w.Root) {
		t.Fatalf("from a copy: %+v, %v, want it next to %s", second, err, w.Root)
	}
	if err := second.Remove(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateWithoutGit(t *testing.T) {
	dir := repo(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := Create(dir, "x"); err == nil || !strings.Contains(err.Error(), "git is not installed") {
		t.Fatalf("err = %v", err)
	}
}

// Git before 2.31 repeats an option it does not know instead of failing.
func TestCreateWithOldGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for an old git is a shell script")
	}
	dir := repo(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in *--path-format=absolute*) echo --path-format=absolute; echo .git; exit 0;; esac\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := Create(dir, "one"); err == nil || !strings.Contains(err.Error(), "2.31") {
		t.Fatalf("err = %v", err)
	}
	if got := runGit(t, dir, "branch", "--list", "one"); got != "" {
		t.Fatalf("a branch was left behind: %q", got)
	}
}

// Remove must never lose work.
func TestRemoveKeepsWork(t *testing.T) {
	dir := repo(t)
	w, err := Create(dir, "one")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(w.Root, "new.txt")
	if err := os.WriteFile(file, []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(); err == nil {
		t.Error("no error for a worktree with changes")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"fix...the bug.....now":                   "fix.the-bug.now",
		"arreglá el login":                        "arregla-el-login",
		"Fix the login page, it breaks on mobile": "fix-the-login-page",
		"  ¿Qué   pasó? ":                         "que-paso",
		"my.api_v2":                               "my.api_v2",
		"..":                                      "",
		"日本":                                      "",
		"-x.lock":                                 "x-lock",
		strings.Repeat("a", 50):                   strings.Repeat("a", 24),
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}
