package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitEnv isolates git from the user's configuration.
func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME":     "bw test",
		"GIT_AUTHOR_EMAIL":    "bw@example.com",
		"GIT_COMMITTER_NAME":  "bw test",
		"GIT_COMMITTER_EMAIL": "bw@example.com",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		t.Setenv(k, v)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

// newRepo creates a repository with two commits on main and a branch "br"
// with one more commit, then checks out main.
func newRepo(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "a.txt"), "v1\n", 0o644)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "first")
	write(t, filepath.Join(dir, "a.txt"), "v2\n", 0o644)
	run(t, dir, "commit", "-q", "-am", "second")
	run(t, dir, "switch", "-q", "-c", "br")
	write(t, filepath.Join(dir, "b.txt"), "branch\n", 0o644)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "on branch")
	run(t, dir, "switch", "-q", "main")
	return dir
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		args       []string
		base, head string
		wantErr    bool
	}{
		{nil, "HEAD", ".", false},
		{[]string{"main"}, "main", ".", false},
		{[]string{"main...feat"}, "main...feat", "feat", false},
		{[]string{"...feat"}, "...feat", "feat", false},
		{[]string{"main..."}, "main...", "HEAD", false},
		{[]string{"v1.0.0", "v1.1.0"}, "v1.0.0", "v1.1.0", false},
		{[]string{"."}, ".", ".", false},
		{[]string{""}, "", "", true},
		{[]string{"a..b"}, "", "", true},
		{[]string{"main", "a..b"}, "", "", true},
		{[]string{"main..."}, "main...", "HEAD", false},
		{[]string{"main...."}, "", "", true},
		{[]string{"...."}, "", "", true},
		{[]string{"a...b", "c"}, "", "", true},
		{[]string{"a", "b", "c"}, "", "", true},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			base, head, err := ParseArgs(tt.args)
			if tt.wantErr {
				if !errors.Is(err, ErrBadArgs) {
					t.Fatalf("err = %v, want ErrBadArgs", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if base != tt.base || head != tt.head {
				t.Errorf("got %q, %q, want %q, %q", base, head, tt.base, tt.head)
			}
		})
	}
	_, _, err := ParseArgs([]string{"a..b"})
	if want := `workspace: invalid arguments: "a..b"`; err == nil || err.Error() != want {
		t.Errorf("message = %v, want %q", err, want)
	}
}

func TestRootAndResolve(t *testing.T) {
	repo := newRepo(t)
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := Root(t.Context(), sub)
	if err != nil {
		t.Fatal(err)
	}
	if want := run(t, repo, "rev-parse", "--show-toplevel"); root != want {
		t.Errorf("Root = %q, want %q", root, want)
	}

	for spec, want := range map[string]string{
		"HEAD~1":    run(t, repo, "rev-parse", "HEAD~1"),
		"br":        run(t, repo, "rev-parse", "br"),
		"br...":     run(t, repo, "rev-parse", "main"),
		"...br":     run(t, repo, "rev-parse", "main"),
		"br...HEAD": run(t, repo, "rev-parse", "main"),
	} {
		got, err := Resolve(t.Context(), repo, spec)
		if err != nil {
			t.Errorf("Resolve(%q): %v", spec, err)
			continue
		}
		if got != want {
			t.Errorf("Resolve(%q) = %s, want %s", spec, got, want)
		}
	}

	for _, spec := range []string{"nope", "--all", "nope...HEAD"} {
		_, err := Resolve(t.Context(), repo, spec)
		if !errors.Is(err, ErrUnknownRev) {
			t.Errorf("Resolve(%q): err = %v, want ErrUnknownRev", spec, err)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Resolve(ctx, repo, "HEAD"); errors.Is(err, ErrUnknownRev) || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled Resolve: err = %v, want context.Canceled", err)
	}
}

func TestCopyWorkingTree(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n", 0o644)
	write(t, filepath.Join(repo, "gone.txt"), "x", 0o644)
	write(t, filepath.Join(repo, "run.sh"), "#!/bin/sh\n", 0o755)
	write(t, filepath.Join(repo, "dir", "a b.txt"), "space", 0o644)
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "more")
	if err := os.Symlink("a.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "a.txt"), "modified\n", 0o644)
	write(t, filepath.Join(repo, "new.txt"), "new\n", 0o644)
	write(t, filepath.Join(repo, "debug.log"), "ignored\n", 0o644)
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := CopyWorkingTree(t.Context(), repo, dest); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a.txt": "modified\n", "new.txt": "new\n", "dir/a b.txt": "space"} {
		got, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"debug.log", "gone.txt", ".git"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s should not be copied (err = %v)", name, err)
		}
	}
	info, err := os.Stat(filepath.Join(dest, "run.sh"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode = %v, %v; want 0755", info, err)
	}
	if target, err := os.Readlink(filepath.Join(dest, "link")); err != nil || target != "a.txt" {
		t.Errorf("link = %q, %v; want a.txt", target, err)
	}
}

func TestPrepareRemove(t *testing.T) {
	repo := newRepo(t)
	dest := filepath.Join(t.TempDir(), "old")
	v, err := Prepare(t.Context(), repo, "HEAD~1", dest)
	if err != nil {
		t.Fatal(err)
	}
	if v.Dir != dest || v.Spec != "HEAD~1" || v.Commit != run(t, repo, "rev-parse", "HEAD~1") {
		t.Errorf("Version = %+v", v)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(got) != "v1\n" {
		t.Errorf("a.txt = %q, %v; want the old content", got, err)
	}
	if _, err := Prepare(t.Context(), repo, "HEAD", dest); err == nil {
		t.Error("Prepare into an existing directory should fail")
	}

	if err := Remove(context.WithoutCancel(t.Context()), repo, v); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory still present: %v", err)
	}
	if list := run(t, repo, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Errorf("worktree list =\n%s\nwant one line", list)
	}
}

func TestPrepareWorkingTree(t *testing.T) {
	repo := newRepo(t)
	write(t, filepath.Join(repo, "a.txt"), "dirty\n", 0o644)
	dest := filepath.Join(t.TempDir(), "cur")
	v, err := Prepare(t.Context(), repo, WorkingTree, dest)
	if err != nil {
		t.Fatal(err)
	}
	if v.Commit != "" {
		t.Errorf("Commit = %q, want empty", v.Commit)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(got) != "dirty\n" {
		t.Errorf("a.txt = %q, want dirty", got)
	}
	if err := Remove(t.Context(), repo, v); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory still present: %v", err)
	}
}

func TestPrepareUnknown(t *testing.T) {
	repo := newRepo(t)
	dest := filepath.Join(t.TempDir(), "x")
	if _, err := Prepare(t.Context(), repo, "nope", dest); !errors.Is(err, ErrUnknownRev) {
		t.Errorf("err = %v, want ErrUnknownRev", err)
	}
}

func TestParseArgsPR(t *testing.T) {
	base, head, err := ParseArgs([]string{"pr:7"})
	if err != nil || base != "pr:7" || head != "pr:7" {
		t.Errorf("ParseArgs(pr:7) = %q, %q, %v", base, head, err)
	}
	for _, args := range [][]string{{"pr:7", "main"}, {"main", "pr:7"}} {
		_, _, err := ParseArgs(args)
		if !errors.Is(err, ErrBadArgs) || !strings.Contains(err.Error(), `"pr:" is used alone`) {
			t.Errorf("ParseArgs(%v): err = %v", args, err)
		}
	}
}

func TestExpandPRInvalid(t *testing.T) {
	// No repository: ExpandPR must fail before running git.
	dir := t.TempDir()
	for _, spec := range []string{"pr:abc", "pr:0", "pr:-1", "pr:"} {
		if _, _, err := ExpandPR(t.Context(), dir, spec, spec); !errors.Is(err, ErrBadPR) {
			t.Errorf("ExpandPR(%q): err = %v, want ErrBadPR", spec, err)
		}
	}
	base, head, err := ExpandPR(t.Context(), dir, "main", ".")
	if err != nil || base != "main" || head != "." {
		t.Errorf("ExpandPR(main, .) = %q, %q, %v", base, head, err)
	}
}

func TestExpandPR(t *testing.T) {
	origin := newRepo(t)
	run(t, origin, "update-ref", "refs/pull/7/head", "br")
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", origin, clone)

	base, head, err := ExpandPR(t.Context(), clone, "pr:007", "pr:007")
	if err != nil {
		t.Fatal(err)
	}
	if base != "origin/HEAD...refs/bw/pr/7" || head != "refs/bw/pr/7" {
		t.Errorf("ExpandPR = %q, %q", base, head)
	}
	if got, want := run(t, clone, "rev-parse", "refs/bw/pr/7"), run(t, origin, "rev-parse", "br"); got != want {
		t.Errorf("refs/bw/pr/7 = %s, want %s", got, want)
	}
	if got, err := Resolve(t.Context(), clone, base); err != nil || got != run(t, origin, "rev-parse", "main") {
		t.Errorf("Resolve(%q) = %s, %v; want the merge base", base, got, err)
	}

	if _, _, err := ExpandPR(t.Context(), clone, "pr:8", "pr:8"); err == nil {
		t.Error("a missing pull request should fail")
	}
}
