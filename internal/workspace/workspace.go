package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/malo-42/benchwatch/internal/bench"
)

// WorkingTree is the spec of the current files of the repository,
// uncommitted and untracked changes included.
const WorkingTree = "."

var (
	// ErrBadArgs is returned when ParseArgs rejects the arguments.
	ErrBadArgs = errors.New("workspace: invalid arguments")
	// ErrUnknownRev is returned when Git cannot find the requested commit.
	ErrUnknownRev = errors.New("workspace: unknown revision")
	// ErrBadPR is returned when what follows "pr:" is not a strictly
	// positive integer. It is wrapped with the spec.
	ErrBadPR = errors.New("workspace: invalid PR number")
)

// PRPrefix starts the spec of a GitHub pull request: pr:123.
const PRPrefix = "pr:"

// Version is a version of the code extracted on disk.
type Version struct {
	Spec   string `json:"spec"`            // the spec as typed: main...feat, .
	Commit string `json:"commit,omitzero"` // the full hash; empty for WorkingTree
	Dir    string `json:"-"`               // the extracted directory, never written in JSON
}

// ParseArgs turns the arguments of "bw compare" into two specs:
//
//	pr:N          pr:N and pr:N (checked later by ExpandPR)
//	(none)        HEAD and .
//	A             A and .
//	A...B         A...B and B (an empty side means HEAD)
//	A B           A and B
//
// "pr:" with another argument, an empty argument, an argument with ".." but
// not "...", "." on a side of "...", "..." with two arguments and three
// arguments or more are rejected with ErrBadArgs wrapped with the offending
// argument: `workspace: invalid arguments: "a..b"`. ParseArgs runs no
// command.
func ParseArgs(args []string) (base, head string, err error) {
	if len(args) == 1 && strings.HasPrefix(args[0], PRPrefix) {
		return args[0], args[0], nil
	}
	if len(args) == 2 && (strings.HasPrefix(args[0], PRPrefix) || strings.HasPrefix(args[1], PRPrefix)) {
		return "", "", fmt.Errorf("%w: %q is used alone", ErrBadArgs, PRPrefix)
	}
	for _, a := range args {
		if a == "" || (strings.Contains(a, "..") && !strings.Contains(a, "...")) {
			return "", "", fmt.Errorf("%w: %q", ErrBadArgs, a)
		}
	}
	switch len(args) {
	case 0:
		return "HEAD", WorkingTree, nil
	case 1:
		a := args[0]
		left, right, ok := strings.Cut(a, "...")
		if !ok {
			return a, WorkingTree, nil
		}
		if left == WorkingTree || right == WorkingTree {
			return "", "", fmt.Errorf("%w: %q", ErrBadArgs, a)
		}
		if right == "" {
			right = "HEAD"
		}
		return a, right, nil
	case 2:
		for _, a := range args {
			if strings.Contains(a, "...") {
				return "", "", fmt.Errorf("%w: %q", ErrBadArgs, a)
			}
		}
		return args[0], args[1], nil
	default:
		return "", "", fmt.Errorf("%w: %q", ErrBadArgs, strings.Join(args, " "))
	}
}

// ExpandPR returns base and head unchanged if base does not start with
// "pr:". Otherwise, with N the integer that follows (strconv.Atoi, written
// back without leading zeros), it runs in repo "git fetch --no-tags origin
// +refs/pull/N/head:refs/bw/pr/N" and returns
// ("origin/HEAD...refs/bw/pr/N", "refs/bw/pr/N"): the default branch and
// the pull request from their merge base, like the "Files changed" tab.
func ExpandPR(ctx context.Context, repo, base, head string) (string, string, error) {
	rest, ok := strings.CutPrefix(base, PRPrefix)
	if !ok {
		return base, head, nil
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return "", "", fmt.Errorf("%w: %q", ErrBadPR, base)
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "origin/HEAD"); err != nil {
		if ctx.Err() != nil {
			return "", "", err
		}
		return "", "", errors.New("workspace: origin/HEAD is not set, run: git remote set-head origin --auto")
	}
	ref := "refs/bw/pr/" + strconv.Itoa(n)
	if _, err := git(ctx, repo, "fetch", "--no-tags", "origin", fmt.Sprintf("+refs/pull/%d/head:%s", n, ref)); err != nil {
		return "", "", err
	}
	return "origin/HEAD..." + ref, ref, nil
}

// git runs git with args in repo and returns its trimmed output.
func git(ctx context.Context, repo string, args ...string) (string, error) {
	out, err := bench.Exec(ctx, repo, nil, "git", args...)
	return strings.TrimRight(string(out), "\n"), err
}

// Root returns the absolute path of the root of the Git repository that
// contains dir, with no trailing space or newline
// ("git rev-parse --show-toplevel").
func Root(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Resolve returns the full hash of the commit named by spec in the
// repository repo. For "A...B", it is "git merge-base --end-of-options A B",
// an empty side meaning HEAD. Otherwise, it is "git rev-parse --verify
// --quiet --end-of-options <spec>^{commit}". If Git fails while ctx is not
// done, Resolve returns ErrUnknownRev wrapped with the spec:
// `workspace: unknown revision: "nope"`. Otherwise, the error of Exec.
func Resolve(ctx context.Context, repo, spec string) (string, error) {
	var (
		out string
		err error
	)
	if left, right, ok := strings.Cut(spec, "..."); ok {
		out, err = git(ctx, repo, "merge-base", "--end-of-options", orHead(left), orHead(right))
	} else {
		out, err = git(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", spec+"^{commit}")
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) {
			return "", err
		}
		return "", fmt.Errorf("%w: %q", ErrUnknownRev, spec)
	}
	return strings.TrimSpace(out), nil
}

func orHead(rev string) string {
	if rev == "" {
		return "HEAD"
	}
	return rev
}

// CopyWorkingTree copies into dest the files listed by "git ls-files -z
// --cached --others --exclude-standard" run in repo, keeping their relative
// path. A file listed but missing from disk is skipped. A symbolic link is
// recreated as is, a regular file is copied with its permissions (Perm),
// and any other type is skipped. The error of Close on a written file is
// checked.
func CopyWorkingTree(ctx context.Context, repo, dest string) error {
	out, err := bench.Exec(ctx, repo, nil, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, raw := range bytes.Split(out, []byte{0}) {
		rel := string(raw)
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyEntry(filepath.Join(repo, rel), filepath.Join(dest, rel)); err != nil {
			return fmt.Errorf("workspace: copy %s: %w", rel, err)
		}
	}
	return nil
}

// copyEntry copies one file or symbolic link from src to dst.
func copyEntry(src, dst string) error {
	info, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // tracked but deleted
	}
	if err != nil {
		return err
	}
	mode := info.Mode()
	if !mode.IsRegular() && mode&fs.ModeSymlink == 0 {
		return nil // directory (submodule), socket, device…
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if mode&fs.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	return copyFile(src, dst, mode.Perm())
}

func copyFile(src, dst string, perm fs.FileMode) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

// Prepare extracts the version spec of the repository repo into the
// directory dest, which must not exist. For WorkingTree, it calls
// CopyWorkingTree. Otherwise, it resolves spec with Resolve then runs
// "git worktree add --detach <dest> <commit>". The returned Version has its
// Dir set to dest.
func Prepare(ctx context.Context, repo, spec, dest string) (Version, error) {
	if _, err := os.Lstat(dest); err == nil {
		return Version{}, fmt.Errorf("workspace: %s already exists", dest)
	}
	v := Version{Spec: spec, Dir: dest}
	if spec == WorkingTree {
		if err := os.Mkdir(dest, 0o755); err != nil {
			return Version{}, fmt.Errorf("workspace: %w", err)
		}
		if err := CopyWorkingTree(ctx, repo, dest); err != nil {
			return Version{}, errors.Join(err, os.RemoveAll(dest))
		}
		return v, nil
	}
	commit, err := Resolve(ctx, repo, spec)
	if err != nil {
		return Version{}, err
	}
	if _, err := git(ctx, repo, "worktree", "add", "--detach", dest, commit); err != nil {
		return Version{}, err
	}
	v.Commit = commit
	return v, nil
}

// Remove deletes a prepared version. If v.Commit is not empty, it runs
// "git worktree remove --force <v.Dir>"; in every case, it then calls
// os.RemoveAll(v.Dir). It always tries both, and returns their errors
// joined with errors.Join (nil if none).
func Remove(ctx context.Context, repo string, v Version) error {
	var errWorktree error
	if v.Commit != "" {
		_, errWorktree = git(ctx, repo, "worktree", "remove", "--force", v.Dir)
	}
	return errors.Join(errWorktree, os.RemoveAll(v.Dir))
}
