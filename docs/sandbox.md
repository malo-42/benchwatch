# Sandbox

The service will run the benchmarks of pull requests written by anyone, and `go test` runs whatever their author wants: an `init` function, a `TestMain`, a benchmark that reads `~/.ssh` or sends a token elsewhere. `internal/sandbox` runs each command in a disposable container: the code runs, but sees almost nothing, writes almost nowhere, talks to nobody and cannot exhaust the machine. A reserved CPU and a fixed amount of memory also make measurements more stable.

`cmd/bw` never imports this package (depguard rule `cli-autonome`): the CLI keeps working without Docker.

## Two phases

A measurement happens in two steps, each in its own container:

| Phase | Network | Commands | Go environment |
| --- | --- | --- | --- |
| 1. Prepare | `bridge` | `go mod download` | `GoEnv(cache, true)` |
| 2. Build and measure | `none` | `go test -c`, then the test binary | `GoEnv(cache, false)` |

The preparation fills a module cache; the build and the measurement only read it (`GOPROXY=off`). `GoEnv` returns, in this order, `GOMODCACHE=<cache>/mod`, `GOCACHE=<cache>/build` and `GOTOOLCHAIN=local`, then `GOPROXY=off` and `GOFLAGS=-mod=mod` when offline. `GOTOOLCHAIN=local` makes Go refuse a module that needs a newer version than the image instead of trying to download one without network.

The host directories a job needs (the versions extracted by `workspace`, the cache) are bind-mounted **at the same path** inside the container, so every path computed by `workspace` and `bench` stays valid as is.

## Hardening

Every container gets this configuration, without exception:

| Setting | Value | What it takes away |
| --- | --- | --- |
| `NetworkMode` | `none` (`bridge` only for the preparation) | Any connection to the outside. |
| `ReadonlyRootfs` | `true` | Writing outside the mounts. |
| `Tmpfs` | `/tmp`: `rw,exec,size=1g` | Nothing: `go build` needs an executable `/tmp`. |
| `CapDrop` | `ALL` | Linux capabilities (changing the clock, mounting…). |
| `SecurityOpt` | `no-new-privileges` | Becoming root through a setuid binary. |
| `Memory`, `MemorySwap` | `Limits.MemoryBytes` for both (2 GiB by default) | Memory beyond the limit, and swap: a benchmark that swaps measures the disk. |
| `PidsLimit` | `Limits.Pids` (512 by default) | Fork bombs. |
| `CpusetCpus` | `Limits.CPUSet` | The other CPUs. |
| `User` | `Spec.User`, `uid:gid` (`BENCHWATCH_SANDBOX_USER` for the worker), or else the uid and gid of the current process | Root inside the container; files created in the mounts belong to this user. |
| `Env` | `HOME=/tmp`, then `Spec.Env`, then the command's env | A `HOME` on the read-only root. |

The image is `golang:1.27.5` by default, the exact Go version of the project. Go does not always read the cpuset of its container, so the worker gives `GOMAXPROCS=<CPUCount(cpuset)>` to benchmarks; `CPUCount` counts the distinct CPUs of a `--cpuset-cpus` list (`0-3,6` gives 5).

## Running a command

`(*Docker).Exec` has the signature of `bench.Exec`, so the worker can use one or the other without changing anything else.

```
ContainerCreate ──> defer remove (WithoutCancel, 30 s) ──> ContainerWait (next-exit) ──> ContainerStart
                                                                  │
                                    select: exit code, or the error of ctx
                                                                  │
                                     ContainerLogs ──> stdcopy.StdCopy ──> stdout, stderr
```

- The wait is requested **before** the start, with the condition `next-exit`: the default condition, `not-running`, is already true for a created container, and would report "exit code 0" at once.
- Without a terminal, Docker multiplexes stdout and stderr in one stream, each chunk preceded by an 8-byte header; `stdcopy.StdCopy` separates them.
- A non-zero exit code gives the stdout and an `*ExitError` (code and whole stderr). `errors.Is(err, sandbox.ErrExit)` is true, and its message ends with the last 5 non-empty lines of stderr.
- If ctx ends, `Exec` returns `ctx.Err()` at once, without waiting for the container.

## Guaranteed cleanup

| Situation | What happens | Result |
| --- | --- | --- |
| Normal end | the deferred removal runs | the container is gone |
| Ctrl+C, timeout | ctx is cancelled, the wait returns, the deferred removal runs with `context.WithoutCancel` and its own 30 s deadline; `Force` kills then removes | the container is gone |
| `kill -9` of the worker | no `defer` runs | an orphan, with the label `dev.benchwatch.sandbox=1` |
| Restart | `Prune` lists every container with the label, stopped ones included, and removes them | orphans are gone |

The removal is scheduled as soon as `ContainerCreate` returns an ID, before anything else can fail. A failed removal is joined to the error of `Exec`, so a leak is never silent.

## Tests

`env_test.go` runs without Docker. The integration tests in `docker_test.go` start with `TestDocker` and run against the real daemon (`DOCKER_HOST` or `/var/run/docker.sock`); they are skipped with `-short` or when Docker cannot be reached, and pull the image if it is missing. `Prune` removes the containers of every test on the machine, so the tests that run containers, here and in `cmd/worker`, take a file lock with `sandboxtest.Lock`: `go test ./...` runs them one package at a time. They check the exit code and outputs, the isolation (no network, read-only root, bounded processes, no capabilities), a timeout that leaves no container behind, `Prune`, and a real benchmark compiled and run offline on one CPU.

```sh
docker pull golang:1.27.5
go test -run Docker -v ./internal/sandbox/
docker ps -a --filter label=dev.benchwatch.sandbox    # nothing left
```

On Fedora, Docker Engine is installed from Docker's repository (see the [installation guide](https://docs.docker.com/engine/install/fedora/)); your user must be in the `docker` group, which is equivalent to root on the machine.
