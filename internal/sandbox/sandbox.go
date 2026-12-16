package sandbox

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

const (
	// Label is set, with the value "1", on every container of the sandbox,
	// so that Prune can find the ones a killed worker left behind.
	Label = "dev.benchwatch.sandbox"
	// DefaultImage is the image used when Spec.Image is empty: the exact Go
	// version of the project.
	DefaultImage = "golang:1.27.5"
	// CleanupDelay is the time given to each container removal.
	CleanupDelay = 30 * time.Second
	// DefaultMemory is the memory limit, swap included, when
	// Limits.MemoryBytes is 0.
	DefaultMemory = 2 << 30
	// DefaultPids is the maximum number of processes when Limits.Pids is 0.
	DefaultPids = 512
)

var (
	// ErrUnavailable is returned by New when the Docker daemon cannot be
	// reached. It wraps the cause.
	ErrUnavailable = errors.New("sandbox: Docker unreachable")
	// ErrExit reports a command that exited with a non-zero code. It is
	// never returned alone: see ExitError.
	ErrExit = errors.New("sandbox: command failed")
	// ErrBadCPUSet is returned by CPUCount for an invalid CPU list. It wraps
	// the list.
	ErrBadCPUSet = errors.New("sandbox: invalid CPU list")
)

// maxStderrLines is the number of stderr lines shown by ExitError.Error.
const maxStderrLines = 5

// ExitError reports a command that ended with a non-zero exit code.
type ExitError struct {
	Code   int    // the exit code
	Stderr []byte // the whole standard error
}

// Error returns "<ErrExit> (code N)", followed by ": " and the last 5
// non-empty lines of Stderr, without surrounding spaces, if there are any.
func (e *ExitError) Error() string {
	msg := fmt.Sprintf("%v (code %d)", ErrExit, e.Code)
	var lines []string
	for line := range strings.Lines(string(e.Stderr)) {
		if line = strings.TrimRight(line, " \t\r\n"); strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	lines = lines[max(0, len(lines)-maxStderrLines):]
	if tail := strings.TrimSpace(strings.Join(lines, "\n")); tail != "" {
		msg += ": " + tail
	}
	return msg
}

// Unwrap returns ErrExit, so that errors.Is(err, ErrExit) is true.
func (e *ExitError) Unwrap() error {
	return ErrExit
}

// Limits are the resources of a container.
type Limits struct {
	CPUSet      string `json:"cpuset,omitzero"` // allowed CPUs, in the format of --cpuset-cpus; empty: all
	MemoryBytes int64  `json:"memory_bytes"`    // memory, swap included; 0: DefaultMemory
	Pids        int64  `json:"pids"`            // maximum number of processes; 0: DefaultPids
}

// Spec is what all the containers of a Docker have in common.
type Spec struct {
	Image   string   `json:"image"`         // empty: DefaultImage
	Network bool     `json:"network"`       // true: bridge network; false: none
	Mounts  []string `json:"mounts"`        // absolute host directories, mounted read-write at the same path
	Env     []string `json:"env,omitzero"`  // KEY=value variables of every command
	Limits  Limits   `json:"limits"`        // the resources
	User    string   `json:"user,omitzero"` // uid:gid of the commands, numeric; empty: the user of this process
}

// Docker runs commands in disposable, isolated containers. Its Exec method
// has the signature of bench.Exec, so a caller can use either one.
type Docker struct {
	cli  *client.Client
	spec Spec
}

// New creates the client (client.FromEnv), checks that the daemon answers
// with Ping, which also negotiates the API version, and completes spec:
// Image, MemoryBytes and Pids to their default value if they are empty.
// Failure of the client or of Ping: ErrUnavailable, wrapped, and the client
// is closed. A CPU list that CPUCount rejects or a mount that is not an
// absolute path is an error too, before any connection.
func New(ctx context.Context, spec Spec) (*Docker, error) {
	if spec.Limits.CPUSet != "" {
		if _, err := CPUCount(spec.Limits.CPUSet); err != nil {
			return nil, err
		}
	}
	for _, m := range spec.Mounts {
		if !filepath.IsAbs(m) {
			return nil, fmt.Errorf("sandbox: mount %q is not an absolute path", m)
		}
	}
	if spec.User != "" {
		if _, _, err := ParseUser(spec.User); err != nil {
			return nil, err
		}
	}
	if spec.Image == "" {
		spec.Image = DefaultImage
	}
	if spec.Limits.MemoryBytes == 0 {
		spec.Limits.MemoryBytes = DefaultMemory
	}
	if spec.Limits.Pids == 0 {
		spec.Limits.Pids = DefaultPids
	}

	// The client negotiates the API version by default: the option
	// WithAPIVersionNegotiation is deprecated and does nothing.
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if _, err := cli.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true}); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, err), cli.Close())
	}
	return &Docker{cli: cli, spec: spec}, nil
}

// Close closes the client.
func (d *Docker) Close() error {
	return d.cli.Close()
}

// EnsureImage does nothing if ImageInspect finds the image of the Spec.
// Otherwise, it downloads it with ImagePull and reads the response to the
// end (io.Copy to io.Discard) before closing it: the download is only over
// at the end of the stream. The image is then inspected again, because a
// failed download is only reported inside that stream.
func (d *Docker) EnsureImage(ctx context.Context) error {
	_, err := d.cli.ImageInspect(ctx, d.spec.Image)
	if err == nil {
		return nil
	}
	if !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("sandbox: inspect image %s: %w", d.spec.Image, err)
	}

	pull, err := d.cli.ImagePull(ctx, d.spec.Image, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("sandbox: pull image %s: %w", d.spec.Image, err)
	}
	_, err = io.Copy(io.Discard, pull)
	if err = errors.Join(err, pull.Close()); err != nil {
		return fmt.Errorf("sandbox: pull image %s: %w", d.spec.Image, err)
	}
	if _, err := d.cli.ImageInspect(ctx, d.spec.Image); err != nil {
		return fmt.Errorf("sandbox: pull image %s: %w", d.spec.Image, err)
	}
	return nil
}

// Exec runs name args in a new container, waits for its end and returns its
// stdout. As soon as ContainerCreate has returned an ID, the forced removal
// is scheduled with context.WithoutCancel(ctx) and CleanupDelay. Wait
// (condition NextExit) is requested before Start; a select receives the
// result or the error. ctx cancelled: the error of ctx, without waiting for
// the end of the container. Non-zero code: the stdout and an *ExitError.
func (d *Docker) Exec(ctx context.Context, dir string, env []string, name string, args ...string) (out []byte, err error) {
	created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     d.config(dir, env, name, args),
		HostConfig: d.hostConfig(),
	})
	if err != nil {
		return nil, ctxOr(ctx, fmt.Errorf("sandbox: create container: %w", err))
	}
	id := created.ID
	defer func() {
		// The caller's ctx may be over (timeout, Ctrl+C): the removal gets
		// its own deadline, so that the container never outlives Exec.
		if rerr := d.remove(context.WithoutCancel(ctx), id); rerr != nil {
			err = errors.Join(err, fmt.Errorf("sandbox: remove container %.12s: %w", id, rerr))
		}
	}()

	// Stopping the wait when Exec returns ends the goroutine of the client
	// that would otherwise wait forever for a container that never started.
	waitCtx, stopWait := context.WithCancel(ctx)
	defer stopWait()
	wait := d.cli.ContainerWait(waitCtx, id, client.ContainerWaitOptions{
		Condition: container.WaitConditionNextExit,
	})
	if _, err := d.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return nil, ctxOr(ctx, fmt.Errorf("sandbox: start container: %w", err))
	}

	var code int64
	select {
	case res := <-wait.Result:
		if res.Error != nil && res.Error.Message != "" {
			return nil, fmt.Errorf("sandbox: wait for container: %s", res.Error.Message)
		}
		code = res.StatusCode
	case err := <-wait.Error:
		// When ctx ends, the wait reports it here, without waiting for
		// the container.
		return nil, ctxOr(ctx, fmt.Errorf("sandbox: wait for container: %w", err))
	}

	logs, err := d.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
	})
	if err != nil {
		return nil, ctxOr(ctx, fmt.Errorf("sandbox: read output: %w", err))
	}
	defer func() {
		if cerr := logs.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("sandbox: read output: %w", cerr))
		}
	}()
	var stdout, stderr bytes.Buffer
	// Without a terminal, Docker multiplexes stdout and stderr in one
	// stream, each chunk preceded by an 8-byte header.
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		return nil, ctxOr(ctx, fmt.Errorf("sandbox: read output: %w", err))
	}
	if code != 0 {
		return stdout.Bytes(), &ExitError{Code: int(code), Stderr: stderr.Bytes()}
	}
	return stdout.Bytes(), nil
}

// Prune removes by force every container, stopped ones included, that
// carries Label (ContainerList with All and the "label" filter), and returns
// their number. It goes on after a failure; errors are joined with
// errors.Join.
func (d *Docker) Prune(ctx context.Context) (int, error) {
	list, err := d.cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", Label),
	})
	if err != nil {
		return 0, fmt.Errorf("sandbox: list containers: %w", err)
	}
	var errs []error
	removed := 0
	for _, c := range list.Items {
		if err := d.remove(ctx, c.ID); err != nil {
			errs = append(errs, fmt.Errorf("sandbox: remove container %.12s: %w", c.ID, err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

// config is the Config of a container that runs name args in dir.
func (d *Docker) config(dir string, env []string, name string, args []string) *container.Config {
	return &container.Config{
		Image:      d.spec.Image,
		Cmd:        append([]string{name}, args...),
		WorkingDir: dir,
		Env:        append(append([]string{"HOME=/tmp"}, d.spec.Env...), env...),
		// The current user by default, so that files created in the
		// mounts are ours.
		User:   cmp.Or(d.spec.User, strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid())),
		Labels: map[string]string{Label: "1"},
	}
}

// hostConfig is the HostConfig of every container, without exception.
func (d *Docker) hostConfig() *container.HostConfig {
	network := "none"
	if d.spec.Network {
		network = "bridge"
	}
	mounts := make([]mount.Mount, 0, len(d.spec.Mounts))
	for _, dir := range d.spec.Mounts {
		mounts = append(mounts, mount.Mount{Type: mount.TypeBind, Source: dir, Target: dir})
	}
	pids := d.spec.Limits.Pids
	return &container.HostConfig{
		NetworkMode:    container.NetworkMode(network),
		ReadonlyRootfs: true,
		// go build needs a /tmp where it can run what it compiles.
		Tmpfs:       map[string]string{"/tmp": "rw,exec,size=1g"},
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		Mounts:      mounts,
		Resources: container.Resources{
			Memory:     d.spec.Limits.MemoryBytes,
			MemorySwap: d.spec.Limits.MemoryBytes, // the same value: no swap at all
			PidsLimit:  &pids,
			CpusetCpus: d.spec.Limits.CPUSet,
		},
	}
}

// remove removes the container id by force, killing it if it still runs,
// within CleanupDelay.
func (d *Docker) remove(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, CleanupDelay)
	defer cancel()
	_, err := d.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true})
	if cerrdefs.IsNotFound(err) {
		return nil // already gone
	}
	return err
}

// ctxOr returns the error of ctx if it has ended, err otherwise: once the
// caller has given up, the reason is the cancellation, not the call that it
// interrupted.
func ctxOr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

// Ping checks that the Docker daemon answers, with a client of its own
// that it closes: the readiness check of a process that uses the sandbox.
// Failure: ErrUnavailable, wrapped.
func Ping(ctx context.Context) error {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	_, err = cli.Ping(ctx, client.PingOptions{})
	if cerr := cli.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}
