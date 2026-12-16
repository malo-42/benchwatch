# ADR 0006: The worker drives the Docker of its host

**Status:** accepted

## Context

`docker compose up` must start the whole service, the worker included, in containers. But the worker creates containers itself: one per phase of each measurement ([sandbox.md](../sandbox.md)). A worker in a container needs a Docker to talk to.

The measured code comes from strangers. Whatever the worker gets, the measured code must not get it. The numbers must also stay stable: the measurements need fixed CPUs and as little noise as possible.

## Decision

**The Docker of the host.** The worker mounts `/var/run/docker.sock` and creates the measurement containers next to its own, with the Docker of the host.

**The same paths on both sides.** The Docker of the host resolves the bind mounts of the measurement containers on the host. The data directory of the worker is mounted at the same path in its container, so the paths it computes are valid for Docker too. At startup, the worker runs a container that reads a file it wrote and writes one back, and stops with a clear message when the paths do not match.

**Root in the worker, never in the measurements.** Using the socket takes root or the `docker` group, whose gid differs between machines, so the worker runs as root in its container. Its image is distroless, with no shell and nothing but the binary. The measurement containers run as `BENCHWATCH_SANDBOX_USER`, `65532:65532` in the image, a user that owns nothing on the host. The worker gives it the directories of the jobs and the caches, refuses uid 0, and refuses to start as root without it.

## Alternatives considered

- **Docker in Docker** (`docker:dind`): rejected. It needs a privileged container, which is root on the host too, so it protects nothing more. The nested storage driver slows the builds, and a second daemon on the same CPUs adds noise to the measurements.
- **A rootless Docker or Podman inside the worker**: rejected for now. Pinning CPUs needs the cpuset controller of cgroup v2 delegated to the user, which depends on the host, and the setup is much harder to explain and to debug.
- **The worker as a non-root user in the `docker` group** (`group_add`): rejected as the default. The gid of the group must be given at deploy time, and the socket gives root to whoever uses it anyway. An operator can still do it with an override file.
- **The worker outside Compose**, as a systemd service: possible, and documented as the way out when the paths cannot match (Docker Desktop). Rejected as the default: `docker compose up` would no longer start everything.

## Consequences

- A flaw in the worker that lets the measured code reach the socket gives root on the host. The measured code itself never sees the socket: it is not mounted in the measurement containers, which have no network and no capabilities.
- The data directory must be the same path on the host and in the worker. Its default, `/var/lib/benchwatch`, is created by Docker at the first start.
- Docker Desktop, whose Docker host is a virtual machine, may not see the paths of the worker. The worker says so at startup instead of failing later in a job.
- The measurement containers share the machine with the other services. `BENCHWATCH_SANDBOX_CPUSET` pins them to fixed CPUs, and `cpuset` in an override file can keep the other services off those CPUs.
