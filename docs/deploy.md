# Deploying benchwatch

`docker compose up` starts the whole service on one Linux machine with Docker: PostgreSQL, the API with its dashboard, and the worker. Two optional profiles add HTTPS with Caddy and monitoring with Prometheus. This page covers a first start on your machine, a public server, upgrades and backups. What to watch once it runs is in [operations.md](operations.md).

## What you need

- Linux with Docker Engine and its Compose plugin, on x86-64 or arm64. On Fedora, natively or under WSL 2, `make install` installs them.
- At least 2 CPUs and 4 GiB of memory: a measurement takes one container of 2 GiB by default. For stable numbers, keep some CPUs for the measurements only ([worker.md](worker.md#configuration), `BENCHWATCH_SANDBOX_CPUSET`).
- About 3 GB of disk for the images, then the Go caches of the measured repositories.
- A clone of this repository: Compose builds the images from the sources.
- For a public server: a domain name that points at the machine, and the ports 80 and 443 open.

## Try it on your machine

```sh
git clone https://github.com/malo-42/benchwatch
cd benchwatch
cp .env.example .env   # set POSTGRES_PASSWORD before the first start
make up                # docker compose up -d --build --wait
```

`make up` builds the images, starts the services and waits until they are healthy. The first start takes a few minutes: the worker pulls `golang:1.27.5`, the image of the measurements. Then open <http://localhost:8080>.

```console
$ docker compose ps --format '{{.Service}}: {{.Status}}'
api: Up 2 minutes (healthy)
db: Up 2 minutes (healthy)
worker: Up 2 minutes (healthy)
```

Without a GitHub App, nobody can sign in to the dashboard (`/auth/login` answers `503`) and nothing is published, but the worker measures the jobs you queue by hand ([worker.md](worker.md#try-it)). To create the App, see [github-app.md](github-app.md), then fill in the four `BENCHWATCH_GITHUB_*` lines of `.env` and run `make up` again. `make down` stops everything; the data stays in the volumes.

## What runs

```mermaid
flowchart LR
    GH[Users and GitHub] -- "HTTPS, :443" --> C[caddy]
    C -- ":8080" --> A[api]
    A --> DB[(db)]
    W[worker] --> DB
    W -- "/var/run/docker.sock" --> D[Docker of the host]
    D -- "creates, mounts the data directory" --> M[measurement containers]
    P[prometheus] -. ":6060" .-> A
    P -. ":6061" .-> W
```

| Service | Image | Published on the host | Role |
| --- | --- | --- | --- |
| `db` | `postgres:18` | `127.0.0.1:5432` | the database, in the volume `db` |
| `api` | built, target `api` | `BENCHWATCH_LISTEN` (`127.0.0.1:8080`), and `127.0.0.1:6060` for the admin address | the REST API, the webhooks, the dashboard |
| `worker` | built, target `worker` | `127.0.0.1:6061`, the admin address | the measurements, in containers of the Docker of the host |
| `caddy` | `caddy:2.11` | `80`, `443` | profile `https`: HTTPS in front of the API |
| `prometheus` | `prom/prometheus:v3.17.0` | `127.0.0.1:9090` | profile `monitoring`: metrics and alerts |

By default, every port but those of Caddy listens on `127.0.0.1` only. The images are small and have no shell: the binaries run on [distroless](https://github.com/GoogleContainerTools/distroless) images, the API as an unprivileged user. Their health checks call the binary itself (`api -healthcheck`, `worker -healthcheck`), and their logs are JSON lines.

## Settings

Compose reads `.env`, next to `docker-compose.yml`. [.env.example](../.env.example) lists every setting with a comment; an empty value keeps the default of benchwatch.

| Variable | Default | Meaning |
| --- | --- | --- |
| `POSTGRES_PASSWORD` | `benchwatch` | the password of the database, set before the first start: letters and digits, like the output of `openssl rand -hex 24` |
| `BENCHWATCH_PUBLIC_URL` | `http://localhost:8080` | the address users open; with HTTPS, `https://` and your domain |
| `BENCHWATCH_LISTEN` | `127.0.0.1:8080` | where the host publishes the API without HTTPS; `0.0.0.0:8080` opens it to the network |
| `COMPOSE_PROFILES` | none | `https`, `monitoring`, or both: `https,monitoring` |
| `BENCHWATCH_DOMAIN`, `BENCHWATCH_TRUST_PROXY` | none | with `https`: the domain, and `true` so that the API reads the client address from Caddy |
| `BENCHWATCH_GITHUB_*` | none | the GitHub App, all four or none ([github-app.md](github-app.md#configure-benchwatch)); the private key on one line, as `.env.example` shows |
| `BENCHWATCH_DATA_DIR` | `/var/lib/benchwatch` | the jobs and the Go caches of the worker, on the host |
| `BENCHWATCH_WORKERS`, `BENCHWATCH_SANDBOX_CPUSET`, `BENCHWATCH_SANDBOX_MEMORY_MB`, `BENCHWATCH_JOB_TIMEOUT` | see [worker.md](worker.md#configuration) | the measurements |
| `BENCHWATCH_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

The other variables of the binaries ([api.md](api.md#running-it), [worker.md](worker.md#configuration)) go in a `docker-compose.override.yml`, which Compose reads by itself:

```yaml
services:
  api:
    environment:
      BENCHWATCH_RATE_LIMIT: "50"
```

## The worker and the Docker of the host

The worker does not run Docker inside its container: it drives the Docker of the host through `/var/run/docker.sock`, and the measurement containers are its siblings ([ADR 0006](adr/0006-docker-de-l-hote.md)). Two consequences:

- **The data directory has the same path on both sides.** The worker mounts the directories of a job into its containers, and the Docker of the host resolves those paths on the host. So `BENCHWATCH_DATA_DIR` is mounted at the same path in the worker. At startup, the worker runs a container that reads a file it wrote there and writes one back. If the paths do not match, it stops with `the containers do not see the directories of the worker` and the hint to fix it.
- **The socket gives root on the host.** The worker runs as root in its container, because only root and the `docker` group can use the socket, and the gid of that group differs between machines. That is why the measured code never runs as root: its containers run as `BENCHWATCH_SANDBOX_USER`, `65532:65532` in the image, a user that owns nothing on the host. The worker gives it the directories of the jobs and of the caches, and refuses to start as root without it, or with uid 0.

This works with Docker Engine on Linux, WSL 2 included. With Docker Desktop, the Docker host is a virtual machine of its own, whose paths may not be those of your machine: if the worker stops with the message above, run it outside Compose (`go run ./cmd/worker`, [worker.md](worker.md#try-it)).

## A public server with HTTPS

The profile `https` puts [Caddy](https://caddyserver.com/docs/automatic-https) in front of the API. Caddy gets a certificate from Let's Encrypt for your domain and renews it, redirects HTTP to HTTPS, and passes the event streams of the dashboard on at once.

1. Point a domain or a subdomain, like `bench.example.com`, at the machine (DNS records `A` and `AAAA`), and open the ports 80 and 443. On Fedora:

   ```sh
   sudo firewall-cmd --permanent --add-service=http --add-service=https
   sudo firewall-cmd --reload
   ```

2. Set these lines of `.env`, and leave `BENCHWATCH_LISTEN` on `127.0.0.1`: everything goes through Caddy.

   ```sh
   COMPOSE_PROFILES=https
   BENCHWATCH_DOMAIN=bench.example.com
   BENCHWATCH_PUBLIC_URL=https://bench.example.com
   BENCHWATCH_TRUST_PROXY=true
   ```

3. Run `make up`, then check:

   ```console
   $ curl -s https://bench.example.com/readyz
   {"database":"ok","status":"ok"}
   ```

4. In the settings of the GitHub App, use `https://bench.example.com` as the **Homepage URL**, `https://bench.example.com/auth/callback` as the **Callback URL** and `https://bench.example.com/webhooks/github` as the **Webhook URL** ([github-app.md](github-app.md#create-the-app)). The API logs them at startup.

With `BENCHWATCH_DOMAIN=localhost`, Caddy uses a certificate of its own authority instead: enough to try HTTPS on one machine, with a warning in the browser. A machine under WSL is not reachable from the internet without forwarding ports from Windows: use it to try, and a server to host.

## Monitoring

The profile `monitoring` adds Prometheus on <http://localhost:9090>. It scrapes the admin addresses of the API and the worker every 15 seconds, keeps 30 days of metrics in the volume `prometheus`, and evaluates the alerts of [deploy/alerts.yml](../deploy/alerts.yml): see them under **Alerts**. Nothing sends them anywhere: to be notified, add an [Alertmanager](https://prometheus.io/docs/alerting/latest/alertmanager/). The metrics, the alerts and the profiles are described in [operations.md](operations.md).

## Upgrading

```sh
git pull          # or: git checkout v1.1.0
make up
```

Compose rebuilds the images and recreates the containers that changed. The API and the worker apply the new migrations at startup, one at a time thanks to an advisory lock. Each gets 40 seconds to stop: the running requests finish, and a running measurement either finishes within `BENCHWATCH_SHUTDOWN_GRACE` or goes back to the queue, to be measured again from the start.

A binary refuses a database migrated by a newer version. To go back to an older version, restore the backup taken before the upgrade.

## Backups

Everything that matters is in PostgreSQL. The data directory only holds caches and the checkouts of the running jobs, and Caddy gets its certificates again if they are lost.

```sh
docker compose exec -T db pg_dump -U benchwatch -Fc benchwatch > benchwatch-$(date +%F).dump
```

To restore one, stop the API and the worker first:

```sh
docker compose stop api worker
docker compose exec -T db pg_restore -U benchwatch -d benchwatch --clean --if-exists --single-transaction < benchwatch-2026-12-16.dump
docker compose start api worker
```

## Troubleshooting

`docker compose ps` shows the state of each service and `docker compose logs -f worker` its logs; [operations.md](operations.md#logs) shows how to filter them.

| Symptom | Cause and fix |
| --- | --- |
| `make up` waits for the worker for minutes | the first start pulls `golang:1.27.5`; the log says `checking image`. Up to 10 minutes are allowed |
| the worker stops with `the containers do not see the directories of the worker` | the data directory does not have the same path on the host and in the worker, or Docker runs in another machine: see [above](#the-worker-and-the-docker-of-the-host) |
| the worker stops with `BENCHWATCH_SANDBOX_USER must not be root`, or `is required when the worker runs as root` | set an unprivileged `uid:gid`, like `65532:65532`, the value of the image |
| a service stops with exit code `2` | a setting is invalid: its log lists every problem |
| `port is already allocated` for 5432 or 8080 | another PostgreSQL or server uses the port: stop it, or change the port in `docker-compose.override.yml` |
| `/auth/login` answers `503` | no GitHub App: fill in the `BENCHWATCH_GITHUB_*` lines of `.env` |
| Caddy logs certificate errors | the domain does not point at this machine yet, or the port 80 or 443 is closed |
