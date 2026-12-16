# GitHub App

As a GitHub App, benchwatch measures every pull request of the repositories it is installed on, without any workflow to add. GitHub sends an event for each new commit. The worker measures the head of the pull request against its merge base, then publishes a check run and a single comment that is updated at each commit. Users sign in to the API with their GitHub account.

`bw` and its [GitHub Action](github-action.md) need none of this. The App is for those who host benchwatch.

## How it works

```mermaid
sequenceDiagram
    participant GH as GitHub
    participant API as cmd/api
    participant PG as PostgreSQL
    participant W as cmd/worker

    GH->>API: 1. pull_request (signed)
    API->>API: 2. check X-Hub-Signature-256
    API->>PG: 3. run + measure job + publish job, one transaction
    API-->>GH: 3. 202 {"result": "run queued", "run_id": 12}
    PG-->>W: 4. NOTIFY: the publish job, then the measure job
    W->>GH: 5. check run "Queued", then "Measuring"
    W->>W: 6. fetch, merge base, measure, compare, explain
    W->>PG: 7. results + publish job, one transaction
    W->>GH: 8. check run success or failure, and the comment
```

The API never waits for GitHub while it answers a webhook. Every call to GitHub that publishes something is a `publish` job of the worker, enqueued in the same transaction as the change it reports ([ADR 0004](adr/0004-github-par-les-jobs.md)). A GitHub outage delays the check runs, but no measurement is lost.

| Event | What benchwatch does |
| --- | --- |
| `pull_request` `opened`, `synchronize`, `reopened` | Creates a run of the head, to be measured against its merge base with the base branch, and cancels the runs of the pull request that did not start. |
| `pull_request` `closed` | Cancels the runs of the pull request that did not start. |
| `pull_request` `labeled` with `benchwatch:run` | Approves the waiting run of a fork (see below). |
| `push` to the default branch | Measures the new commit against the previous one. These runs make the history of the benchmarks. |
| `installation`, `installation_repositories` | Adds or removes the repositories, with their runs. |
| `ping` and any other event | Answered `200`, nothing else. |

A delivery that GitHub sends again finds its run and changes nothing. The answer says what was done, and GitHub shows it under **Advanced > Recent Deliveries** in the settings of the App. That is the first place to look when nothing happens.

## Create the App

On GitHub, open **Settings > Developer settings > GitHub Apps > New GitHub App**. For an organization, use the settings of the organization instead.

| Field | Value |
| --- | --- |
| GitHub App name | anything unique, like `benchwatch-acme` |
| Homepage URL | your `BENCHWATCH_PUBLIC_URL` |
| Callback URL | `BENCHWATCH_PUBLIC_URL` followed by `/auth/callback`, like `https://bench.example.com/auth/callback` |
| Expire user authorization tokens | either. benchwatch uses the token once and does not keep it |
| Request user authorization (OAuth) during installation | unchecked |
| Webhook > Active | checked |
| Webhook URL | `BENCHWATCH_PUBLIC_URL` followed by `/webhooks/github` |
| Webhook secret | a long random string: `openssl rand -hex 32` |
| SSL verification | enabled |
| Where can this GitHub App be installed? | **Only on this account**, unless others will install it |

Repository permissions, the minimum that benchwatch needs:

| Permission | Access | Why |
| --- | --- | --- |
| Checks | Read & write | create and update the check runs |
| Contents | Read-only | fetch the code of private repositories, and receive `push` events |
| Metadata | Read-only | mandatory. It is also needed to read the permission of the user who approves a fork |
| Pull requests | Read & write | receive `pull_request` events and write the comment |

Under **Subscribe to events**, check **Pull request** and **Push**. GitHub sends the `installation` and `installation_repositories` events to every App without a subscription.

After **Create GitHub App**, the page of the App shows its **Client ID** (`Iv23…`). Below it, **Generate a new client secret**, then under **Private keys**, **Generate a private key**: the browser downloads a `.pem` file. Install the App on the repositories to measure with **Install App**.

## Configure benchwatch

The API and the worker both need the client ID. Each one also needs its own secrets, and only those:

| Variable | API | Worker | Value |
| --- | --- | --- | --- |
| `BENCHWATCH_GITHUB_CLIENT_ID` | yes | yes | the Client ID of the App |
| `BENCHWATCH_GITHUB_CLIENT_SECRET` | yes | | a client secret, for sign-in |
| `BENCHWATCH_GITHUB_WEBHOOK_SECRET` | yes | | the webhook secret, 16 characters or more |
| `BENCHWATCH_GITHUB_PRIVATE_KEY_FILE` | | one of the two | the path of the `.pem` file |
| `BENCHWATCH_GITHUB_PRIVATE_KEY` | | one of the two | the PEM itself, for hosts that only take variables. A PEM written on one line with `\n` is accepted |
| `BENCHWATCH_GITHUB_API_URL` | optional | optional | `https://api.github.com` by default |
| `BENCHWATCH_GITHUB_URL` | optional | optional | `https://github.com` by default: where users sign in and code is fetched |

With Docker Compose, these settings go in `.env`, the private key on one line ([deploy.md](deploy.md#settings)); on a public server, the URLs of the App use your domain ([deploy.md](deploy.md#a-public-server-with-https)).

Without a client ID, benchwatch runs without GitHub. The webhook and sign-in routes answer `503`, and the worker publishes nothing. The other settings are then refused, and so is a partial configuration. Every problem is reported at startup, with exit code `2`.

At startup, the API logs the URLs to give to GitHub:

```text
level=INFO msg="GitHub App" client_id=Iv23liAbCdEf webhook=https://bench.example.com/webhooks/github callback=https://bench.example.com/auth/callback
```

The private key signs a JWT valid for 10 minutes. With it, the worker gets an installation token, valid for one hour and kept until 5 minutes before it expires. To fetch the code, it uses a token limited to the repository and to reading its contents. It passes this token to git in an HTTP header through `GIT_CONFIG_*` variables, so the token never shows in a command line or a file, and it only goes to `BENCHWATCH_GITHUB_URL`.

## Pull requests from forks

The code of a pull request runs in a container without network ([sandbox.md](sandbox.md)). It still runs on your machine, so benchwatch does not run the code of strangers without a human decision:

- A pull request from a branch of the repository runs at once.
- A pull request from a fork runs at once if its author is an owner, a member of the organization or a collaborator (`author_association` `OWNER`, `MEMBER` or `COLLABORATOR`).
- Otherwise, its run is `waiting` and its check run says **Waiting for approval**. A maintainer approves it by adding the label `benchwatch:run` to the pull request. The worker checks with GitHub that this user can write to the repository (`write` or `admin`), then queues the run. A label added by someone else changes nothing.

An approval covers one commit. A new commit pushed to the fork waits again, so add the label again after reading the new code. Remove the label first, because GitHub only sends `labeled` when the label is added.

## What gets published

One check run named `benchwatch` per run, on its commit:

| Run | Check run | Title |
| --- | --- | --- |
| `waiting` | queued | Waiting for approval |
| `queued` | queued | Queued |
| `running` | in progress | Measuring |
| `done`, without regression | success | `No regression`, or `No regression, 2 improvements` |
| `done`, with regressions | failure | `2 regressions, 1 improvement` |
| `failed` | neutral | Could not measure, with the compiler or test output |
| `cancelled` | cancelled | Cancelled: superseded by a newer commit, or the pull request was closed |

A failed run is `neutral`, not `failure`: code that does not compile is reported by the CI of the repository, and benchwatch only judges performance. A required check can therefore only fail on a regression.

Once a run of a pull request is `done`, its report also goes to the single benchwatch comment of the pull request, which is created once and then updated. It starts with the hidden marker `<!-- benchwatch -->`. An older run that finishes after a newer one never replaces the newer report. The report puts the verdict first:

```markdown
## benchwatch

**2 regressions, 1 improvement** · `9f8e7d6` against `0a1b2c3`, 10 alternating rounds, go1.27.4.

| Verdict | Package | Benchmark | Unit | Base | Head | Delta | p |
|---|---|---|---|---|---|---|---|
| **regression** | `parser` | `ParseKV-8` | allocs/op | 3 | 4 | +33.3% | <0.001 |
| **regression** | `parser` | `ParseKV-8` | ns/op | 100 | 118 | +18.0% | 0.002 |
| **improvement** | `parser` | `Encode-8` | ns/op | 1235 | 1000 | -19.0% | 0.002 |

_1 comparison without a significant difference is not shown._

**Probable causes · `ParseKV-8` (ns/op)**

- compiler · `kv.go:42` · key escapes to heap
- profile · 61% in strings.genSplit (22% before)
```

A state that was already published is not sent again: the worker keeps the SHA-256 of what it sent in `github_checks`. The publications of a pull request take a lock in PostgreSQL, so two workers never create two check runs or two comments.

## Sign in with GitHub

`GET /auth/login?next=/some/page` sends the browser to GitHub, then back to `/auth/callback`, which opens a session and goes to `next`. benchwatch uses the OAuth web flow of the App with PKCE (`S256`). The state and the verifier live 10 minutes in the `bw_oauth` cookie (`HttpOnly`, path `/auth/`). `next` can only be a path of benchwatch.

The callback reads the user, then the repositories they reach through the installations of the App, with their role on each:

| Role on GitHub | Permission in benchwatch |
| --- | --- |
| admin | `admin`: also change the settings |
| maintain, write | `write`: also request runs |
| triage, read | `read`: see the results |

These permissions replace the previous ones at each sign-in, so a right removed on GitHub disappears at the next one. A session lasts `BENCHWATCH_SESSION_TTL` (30 days by default). The user token is not stored.

## Developing locally

GitHub cannot reach `localhost`. A webhook proxy like [smee.io](https://smee.io) forwards the deliveries with their headers, signature included. Create a channel on smee.io, use its URL as the **Webhook URL** of a test App, then:

```sh
npx smee-client --url https://smee.io/<channel> --target http://localhost:8080/webhooks/github
```

For sign-in, the callback URL can be `http://localhost:8080/auth/callback`: the browser follows it, not GitHub.

```sh
make db
export DATABASE_URL='postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable'
export BENCHWATCH_GITHUB_CLIENT_ID=Iv23...
BENCHWATCH_GITHUB_CLIENT_SECRET=... BENCHWATCH_GITHUB_WEBHOOK_SECRET=... go run ./cmd/api
BENCHWATCH_GITHUB_PRIVATE_KEY_FILE=$HOME/benchwatch-test.pem go run ./cmd/worker   # another terminal
```

Then open `http://localhost:8080/auth/login` and push a commit to a pull request of a repository where the App is installed.

## When something goes wrong

| Symptom | Cause |
| --- | --- |
| Deliveries answer `401 invalid signature` | the webhook secret of the App and `BENCHWATCH_GITHUB_WEBHOOK_SECRET` differ |
| Deliveries answer `503` | no GitHub App configured in the API, or the database is unreachable |
| A delivery answers `ignored: …` | the event is not one benchwatch uses; the result says why |
| The check run stays **Waiting for approval** | a fork: a maintainer adds the label `benchwatch:run` |
| No check run at all | the worker has no App (`no GitHub App` in its logs), or the App lacks the Checks permission |
| `/auth/callback` answers `400` | the sign-in started in another browser, or more than 10 minutes ago: start again at `/auth/login` |
| `/auth/callback` answers `502` | GitHub failed. The API logs `GitHub failed` with the error |
