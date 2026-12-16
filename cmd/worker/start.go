package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/malo-42/benchwatch/internal/sandbox"
)

// startSandbox checks the sandbox settings and Docker, removes the
// containers a killed worker left behind, pulls the image if needed, and
// checks that the containers can use the work and cache directories.
func startSandbox(ctx context.Context, spec sandbox.Spec, workDir, cacheDir string, logf func(string, ...any)) (err error) {
	d, err := sandbox.New(ctx, spec)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	n, err := d.Prune(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		logf("orphan containers removed", "count", n)
	}
	logf("checking image", "image", spec.Image)
	if err := d.EnsureImage(ctx); err != nil {
		return err
	}
	return checkMounts(ctx, spec, workDir, cacheDir)
}

// errMounts reports directories that the containers cannot use as the
// worker does.
var errMounts = errors.New("the containers do not see the directories of the worker")

// checkMounts runs a container that reads a file that the worker wrote in
// a new directory of workDir, and writes one there and in cacheDir: the
// containers mount both at the same paths as the worker, which only works
// if Docker sees the same files. A worker that runs in a container must
// have them mounted from the Docker host at the same paths.
func checkMounts(ctx context.Context, spec sandbox.Spec, workDir, cacheDir string) (err error) {
	dir, err := os.MkdirTemp(workDir, "check-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := giveTo(dir, spec.User); err != nil {
		return err
	}
	token := rand.Text()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(token), 0o644); err != nil {
		return err
	}

	spec.Mounts, spec.Network = []string{dir, cacheDir}, false
	d, err := sandbox.New(ctx, spec)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	hint := "when the worker runs in a container, mount BENCHWATCH_WORK_DIR and BENCHWATCH_CACHE_DIR from the Docker host at the same paths, writable by BENCHWATCH_SANDBOX_USER"
	out, err := d.Exec(ctx, dir, nil, "sh", "-c", `cat token && touch written "$1/.benchwatch-check" && rm "$1/.benchwatch-check"`, "sh", cacheDir)
	if err != nil {
		return fmt.Errorf("%w (%s and %s): %w; %s", errMounts, workDir, cacheDir, err, hint)
	}
	if string(out) != token {
		return fmt.Errorf("%w: a container read %q instead of %q in %s; %s", errMounts, out, token, dir, hint)
	}
	if _, err := os.Stat(filepath.Join(dir, "written")); err != nil {
		return fmt.Errorf("%w: a file written by a container is missing: %w; %s", errMounts, err, hint)
	}
	return nil
}

// giveTo makes user, uid:gid, the owner of dir, so that the containers
// can write to it. An empty user, the user of the worker, changes nothing.
// Giving a directory to another user needs root.
func giveTo(dir, user string) error {
	if user == "" {
		return nil
	}
	uid, gid, err := sandbox.ParseUser(user)
	if err != nil {
		return err
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		return fmt.Errorf("give %s to the user %s of the containers: %w", dir, user, err)
	}
	return nil
}
