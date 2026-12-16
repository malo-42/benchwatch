package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

// WebhookResult is the answer to a webhook delivery. GitHub shows it in
// the recent deliveries of the App, which helps to see what benchwatch
// did with an event.
type WebhookResult struct {
	Result string `json:"result"`          // what was done, for humans
	RunID  int64  `json:"run_id,omitzero"` // the run created or concerned, if any
}

// outcome is what a handler of an event did. accepted: jobs were queued,
// the answer is 202; otherwise 200.
type outcome struct {
	WebhookResult
	accepted bool
}

func ignored(format string, args ...any) outcome {
	return outcome{WebhookResult: WebhookResult{Result: "ignored: " + fmt.Sprintf(format, args...)}}
}

// trustedAuthors are the author associations whose pull requests from a
// fork run without approval: the owner, the members of the organization
// and the collaborators of the repository.
var trustedAuthors = []string{"OWNER", "MEMBER", "COLLABORATOR"}

// webhook receives the deliveries of the GitHub App. It checks their
// signature before anything else, writes runs and jobs in the database,
// and answers at once: the worker does the slow work and every call to
// GitHub.
func (s *Server) webhook(w http.ResponseWriter, r *http.Request) error {
	if len(s.cfg.WebhookSecret) == 0 {
		return errorf(http.StatusServiceUnavailable, CodeUnavailable, "webhooks are not configured on this server")
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return errorf(http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "set the content type of the webhook to application/json")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, github.MaxPayload))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return errorf(http.StatusRequestEntityTooLarge, CodeTooLarge, "the payload is larger than %d MiB", github.MaxPayload>>20)
	}
	if err != nil {
		return badRequest("the payload cannot be read")
	}
	if err := github.VerifySignature(s.cfg.WebhookSecret, body, r.Header.Get(github.SignatureHeader)); err != nil {
		return errorf(http.StatusUnauthorized, CodeUnauthorized, "invalid signature: check the webhook secret")
	}

	event := r.Header.Get(github.EventHeader)
	payload, err := github.ParseWebhook(event, body)
	var out outcome
	switch {
	case errors.Is(err, github.ErrUnhandledEvent):
		out = ignored("event %q", event)
	case err != nil:
		return badRequest("the payload of the %s event cannot be decoded", event)
	default:
		if out, err = s.handleEvent(r.Context(), payload); err != nil {
			return err
		}
	}
	s.log.InfoContext(r.Context(), "webhook", "event", event, "delivery", r.Header.Get(github.DeliveryHeader),
		"result", out.Result, "run", out.RunID)
	status := http.StatusOK
	if out.accepted {
		status = http.StatusAccepted
	}
	return writeJSON(w, status, out.WebhookResult)
}

func (s *Server) handleEvent(ctx context.Context, payload any) (outcome, error) {
	switch ev := payload.(type) {
	case *github.PingEvent:
		return outcome{WebhookResult: WebhookResult{Result: "pong"}}, nil
	case *github.PullRequestEvent:
		return s.onPullRequest(ctx, ev)
	case *github.PushEvent:
		return s.onPush(ctx, ev)
	case *github.InstallationEvent:
		return s.onInstallation(ctx, ev)
	case *github.InstallationRepositoriesEvent:
		return s.onInstallationRepositories(ctx, ev)
	default:
		return ignored("payload %T", payload), nil
	}
}

// upsertRepository records the repository of an event, with its name and
// default branch as they are now.
func upsertRepository(ctx context.Context, q *store.Queries, repo github.Repository, installationID int64) (store.Repository, error) {
	owner, name := repo.OwnerName()
	return q.UpsertRepository(ctx, store.UpsertRepositoryParams{
		GitHubID: repo.ID, Owner: owner, Name: name, InstallationID: installationID, DefaultBranch: repo.DefaultBranch,
	})
}

func (s *Server) onPullRequest(ctx context.Context, ev *github.PullRequestEvent) (outcome, error) {
	if ev.Installation == nil {
		return ignored("no installation in the event"), nil
	}
	switch ev.Action {
	case "opened", "synchronize", "reopened":
		return s.pullRequestRun(ctx, ev)
	case "closed":
		return s.closePullRequest(ctx, ev)
	case "labeled":
		if ev.Label != nil && ev.Label.Name == queue.ApprovalLabel {
			return s.approval(ctx, ev)
		}
		return ignored("label %q", labelName(ev.Label)), nil
	default:
		return ignored("pull request %s", ev.Action), nil
	}
}

func labelName(l *github.Label) string {
	if l == nil {
		return ""
	}
	return l.Name
}

// pullRequestRun creates the run of the new head of a pull request, to be
// measured against its merge base with the base branch, and cancels the
// runs of the pull request that have not started: they are useless now. A
// pull request from a fork, by someone who is not a member or a
// collaborator, waits for a maintainer's approval.
func (s *Server) pullRequestRun(ctx context.Context, ev *github.PullRequestEvent) (outcome, error) {
	head, base := strings.ToLower(ev.PullRequest.Head.SHA), strings.ToLower(ev.PullRequest.Base.SHA)
	if !fullSHA.MatchString(head) || !fullSHA.MatchString(base) {
		return outcome{}, badRequest("the pull request has no valid head or base commit")
	}
	pr := int32(ev.Number)
	waiting := ev.FromFork() && !slices.Contains(trustedAuthors, ev.PullRequest.AuthorAssociation)
	return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
		repo, err := upsertRepository(ctx, q, ev.Repository, ev.Installation.ID)
		if err != nil {
			return outcome{}, err
		}
		if run, err := q.FindRun(ctx, store.FindRunParams{RepositoryID: repo.ID, CommitSHA: head, PRNumber: &pr}); err == nil {
			return outcome{WebhookResult: WebhookResult{Result: "already there: run " + run.Status, RunID: run.ID}}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return outcome{}, err
		}
		var run store.Run
		if waiting {
			run, err = q.CreateWaitingRun(ctx, store.CreateWaitingRunParams{RepositoryID: repo.ID, CommitSHA: head, BaseSHA: &base, PRNumber: &pr})
		} else {
			run, err = q.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: head, BaseSHA: &base, PRNumber: &pr})
		}
		if err != nil {
			return outcome{}, err
		}
		cancelled, err := q.CancelRuns(ctx, store.CancelRunsParams{
			RepositoryID: repo.ID, PRNumber: &pr, Keep: run.ID, Reason: "superseded by the newer commit " + head[:7],
		})
		if err != nil {
			return outcome{}, err
		}
		if !waiting {
			if _, err := queue.Enqueue(ctx, q, queue.KindMeasure, queue.MeasurePayload{RunID: run.ID, MergeBase: true}); err != nil {
				return outcome{}, err
			}
		}
		for _, id := range append(cancelled, run.ID) {
			if err := queue.Publish(ctx, q, id); err != nil {
				return outcome{}, err
			}
		}
		result := "run queued"
		if waiting {
			result = "run waiting for a maintainer to add the label " + queue.ApprovalLabel
		}
		if len(cancelled) > 0 {
			result += ", " + plural(len(cancelled), "older run", "older runs") + " cancelled"
		}
		return outcome{WebhookResult: WebhookResult{Result: result, RunID: run.ID}, accepted: true}, nil
	})
}

// closePullRequest cancels the runs of a closed pull request that have
// not started.
func (s *Server) closePullRequest(ctx context.Context, ev *github.PullRequestEvent) (outcome, error) {
	pr := int32(ev.Number)
	return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
		repo, err := q.GetRepositoryByGitHubID(ctx, ev.Repository.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ignored("unknown repository"), nil
		}
		if err != nil {
			return outcome{}, err
		}
		cancelled, err := q.CancelRuns(ctx, store.CancelRunsParams{RepositoryID: repo.ID, PRNumber: &pr, Reason: "the pull request was closed"})
		if err != nil {
			return outcome{}, err
		}
		for _, id := range cancelled {
			if err := queue.Publish(ctx, q, id); err != nil {
				return outcome{}, err
			}
		}
		return outcome{WebhookResult: WebhookResult{Result: plural(len(cancelled), "run", "runs") + " cancelled"}, accepted: len(cancelled) > 0}, nil
	})
}

// approval asks the worker to check that the user who added the approval
// label may approve the waiting run of the head of the pull request.
func (s *Server) approval(ctx context.Context, ev *github.PullRequestEvent) (outcome, error) {
	pr := int32(ev.Number)
	head := strings.ToLower(ev.PullRequest.Head.SHA)
	return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
		repo, err := q.GetRepositoryByGitHubID(ctx, ev.Repository.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ignored("unknown repository"), nil
		}
		if err != nil {
			return outcome{}, err
		}
		run, err := q.FindRun(ctx, store.FindRunParams{RepositoryID: repo.ID, CommitSHA: head, PRNumber: &pr})
		if errors.Is(err, store.ErrNotFound) || (err == nil && run.Status != "waiting") {
			return ignored("no run of %.7s waits for approval", head), nil
		}
		if err != nil {
			return outcome{}, err
		}
		if _, err := queue.Enqueue(ctx, q, queue.KindApprove, queue.ApprovePayload{RunID: run.ID, Login: ev.Sender.Login}); err != nil {
			return outcome{}, err
		}
		return outcome{WebhookResult: WebhookResult{Result: "approval by " + ev.Sender.Login + " to be checked", RunID: run.ID}, accepted: true}, nil
	})
}

// onPush measures a new commit of the default branch against the previous
// one: this builds the history of the benchmarks.
func (s *Server) onPush(ctx context.Context, ev *github.PushEvent) (outcome, error) {
	if ev.Installation == nil {
		return ignored("no installation in the event"), nil
	}
	if branch, ok := strings.CutPrefix(ev.Ref, "refs/heads/"); !ok || branch != ev.Repository.DefaultBranch {
		return ignored("%s is not the default branch", ev.Ref), nil
	}
	if ev.Created || ev.Deleted || zeroSHA(ev.Before) || zeroSHA(ev.After) {
		return ignored("the branch was created or deleted: nothing to compare"), nil
	}
	after, before := strings.ToLower(ev.After), strings.ToLower(ev.Before)
	if !fullSHA.MatchString(after) || !fullSHA.MatchString(before) {
		return outcome{}, badRequest("the push has no valid before or after commit")
	}
	return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
		repo, err := upsertRepository(ctx, q, ev.Repository, ev.Installation.ID)
		if err != nil {
			return outcome{}, err
		}
		if run, err := q.FindRun(ctx, store.FindRunParams{RepositoryID: repo.ID, CommitSHA: after}); err == nil {
			return outcome{WebhookResult: WebhookResult{Result: "already there: run " + run.Status, RunID: run.ID}}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return outcome{}, err
		}
		run, err := q.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: after, BaseSHA: &before})
		if err != nil {
			return outcome{}, err
		}
		if _, err := queue.Enqueue(ctx, q, queue.KindMeasure, queue.MeasurePayload{RunID: run.ID}); err != nil {
			return outcome{}, err
		}
		if err := queue.Publish(ctx, q, run.ID); err != nil {
			return outcome{}, err
		}
		return outcome{WebhookResult: WebhookResult{Result: "run queued", RunID: run.ID}, accepted: true}, nil
	})
}

// zeroSHA reports the hash that GitHub sends for a ref that does not
// exist before or after a push.
func zeroSHA(sha string) bool {
	return strings.Trim(sha, "0") == ""
}

// onInstallation keeps the repositories of an installation: added when the
// App is installed, removed with their runs when it is uninstalled.
func (s *Server) onInstallation(ctx context.Context, ev *github.InstallationEvent) (outcome, error) {
	switch ev.Action {
	case "created":
		return s.addRepositories(ctx, ev.Installation.ID, ev.Repositories)
	case "deleted":
		n, err := s.store.DeleteRepositoriesOfInstallation(ctx, ev.Installation.ID)
		if err != nil {
			return outcome{}, err
		}
		return outcome{WebhookResult: WebhookResult{Result: plural(int(n), "repository", "repositories") + " removed"}}, nil
	default:
		return ignored("installation %s", ev.Action), nil
	}
}

// onInstallationRepositories follows the repositories added to or removed
// from an installation.
func (s *Server) onInstallationRepositories(ctx context.Context, ev *github.InstallationRepositoriesEvent) (outcome, error) {
	switch ev.Action {
	case "added":
		return s.addRepositories(ctx, ev.Installation.ID, ev.RepositoriesAdded)
	case "removed":
		return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
			var n int64
			for _, r := range ev.RepositoriesRemoved {
				removed, err := q.DeleteRepositoryByGitHubID(ctx, r.ID)
				if err != nil {
					return outcome{}, err
				}
				n += removed
			}
			return outcome{WebhookResult: WebhookResult{Result: plural(int(n), "repository", "repositories") + " removed"}}, nil
		})
	default:
		return ignored("installation_repositories %s", ev.Action), nil
	}
}

func (s *Server) addRepositories(ctx context.Context, installationID int64, repos []github.Repository) (outcome, error) {
	return store.InTx(ctx, s.store, func(q *store.Queries) (outcome, error) {
		for _, r := range repos {
			owner, name := r.OwnerName()
			if _, err := q.AddInstalledRepository(ctx, store.AddInstalledRepositoryParams{
				GitHubID: r.ID, Owner: owner, Name: name, InstallationID: installationID,
			}); err != nil {
				return outcome{}, err
			}
		}
		return outcome{WebhookResult: WebhookResult{Result: plural(len(repos), "repository", "repositories") + " added"}}, nil
	})
}

// plural returns n followed by the right form of a noun.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
