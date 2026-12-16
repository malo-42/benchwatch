package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

// publishTimeout bounds a publication or an approval, GitHub calls
// included.
const publishTimeout = 30 * time.Second

// Publisher runs the jobs that talk to GitHub: it publishes the state of
// the runs (a check run per run, a comment per pull request) and checks
// the approvals of pull requests from forks.
type Publisher struct {
	Store *store.Store
	// Installation returns a client that acts as the App on one of its
	// installations, like (*github.App).Installation. Nil means that no
	// GitHub App is configured: publications are skipped, approvals fail.
	Installation func(ctx context.Context, installationID int64) (*github.Client, error)
	Logger       *slog.Logger
	// PublicURL is the origin of the dashboard, like https://bench.example.com:
	// check runs and comments link to the page of their run. Empty: no links.
	PublicURL string
}

// runURL returns the page of a run on the dashboard, or "".
func (p *Publisher) runURL(id int64) string {
	if p.PublicURL == "" {
		return ""
	}
	return fmt.Sprintf("%s/runs/%d", p.PublicURL, id)
}

// Handle runs a publish or an approve job.
func (p *Publisher) Handle(ctx context.Context, job store.Job) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	switch job.Kind {
	case queue.KindPublish:
		var pl queue.PublishPayload
		if err := json.Unmarshal(job.Payload, &pl); err != nil {
			return queue.Permanent(fmt.Errorf("payload: %w", err))
		}
		return p.publish(ctx, pl.RunID)
	case queue.KindApprove:
		var pl queue.ApprovePayload
		if err := json.Unmarshal(job.Payload, &pl); err != nil {
			return queue.Permanent(fmt.Errorf("payload: %w", err))
		}
		return p.approve(ctx, pl)
	default:
		return queue.Permanent(fmt.Errorf("unknown job kind %q", job.Kind))
	}
}

// publication is what GitHub shows of a run.
type publication struct {
	Check   github.CheckRun `json:"check"`
	Comment string          `json:"comment,omitempty"` // empty: the comment is left as it is
}

func (pub publication) digest() ([]byte, error) {
	data, err := json.Marshal(pub, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}

// publish sends the current state of a run to GitHub: it creates its
// check run the first time, updates it afterwards, and once the run is
// done, writes its report in the comment of its pull request, unless a
// newer run of the pull request is done too. A state already published is
// not sent again. The publications of a pull request (or of a run outside
// of any) wait for each other, so that the check run and the comment are
// never created twice.
func (p *Publisher) publish(ctx context.Context, runID int64) error {
	log := p.Logger.With("run", runID)
	if p.Installation == nil {
		log.Debug("no GitHub App: nothing published")
		return nil
	}
	run, err := p.Store.GetRun(ctx, runID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // deleted with its repository
	}
	if err != nil {
		return err
	}
	repo, err := p.Store.GetRepository(ctx, run.RepositoryID)
	if err != nil {
		return err
	}
	fullName := repo.Owner + "/" + repo.Name
	key := fmt.Sprintf("run:%d", run.ID)
	if run.PRNumber != nil {
		key = fmt.Sprintf("pr:%d:%d", repo.ID, *run.PRNumber)
	}

	var commentErr error
	err = p.Store.Tx(ctx, func(q *store.Queries) error {
		if err := q.LockPublication(ctx, key); err != nil {
			return err
		}
		run, err := q.GetRun(ctx, runID) // its state once the lock is held
		if err != nil {
			return err
		}
		pub, err := p.build(ctx, q, run, repo.Settings.Resolved().Count)
		if err != nil {
			return err
		}
		digest, err := pub.digest()
		if err != nil {
			return err
		}
		saved, err := q.GetGitHubCheck(ctx, run.ID)
		found := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if found && bytes.Equal(saved.Digest, digest) {
			return nil
		}

		gh, err := p.Installation(ctx, repo.InstallationID)
		if err != nil {
			return err
		}
		checkID := saved.CheckRunID
		if found {
			err = gh.UpdateCheckRun(ctx, fullName, checkID, pub.Check)
		} else {
			checkID, err = gh.CreateCheckRun(ctx, fullName, pub.Check)
		}
		if err != nil {
			return err
		}
		if pub.Comment != "" {
			if _, commentErr = gh.UpsertComment(ctx, fullName, int(*run.PRNumber), pub.Comment); commentErr != nil {
				// The check run is kept; an empty digest makes the next
				// attempt send the comment again.
				digest = make([]byte, sha256.Size)
			}
		}
		log.Info("published", "status", run.Status, "check_run", checkID, "title", pub.Check.Output.Title)
		return q.SaveGitHubCheck(ctx, store.SaveGitHubCheckParams{RunID: run.ID, CheckRunID: checkID, Digest: digest})
	})
	return errors.Join(err, commentErr)
}

// build returns what GitHub must show of the run.
func (p *Publisher) build(ctx context.Context, q *store.Queries, run store.Run, rounds int) (publication, error) {
	details := p.runURL(run.ID)
	if run.Status != "done" {
		c := checkRun(run, rounds, "", "", 0)
		c.DetailsURL = details
		return publication{Check: c}, nil
	}
	cs, err := q.ListComparisons(ctx, run.ID)
	if err != nil {
		return publication{}, err
	}
	fs, err := q.ListRunFindings(ctx, run.ID)
	if err != nil {
		return publication{}, err
	}
	res := results{run: run, rounds: rounds, comparisons: cs, findings: make(map[int64][]store.Finding)}
	for _, f := range fs {
		res.findings[f.ComparisonID] = append(res.findings[f.ComparisonID], f)
	}
	title, body, regressions := report(res)
	pub := publication{Check: checkRun(run, rounds, title, body, regressions)}
	pub.Check.DetailsURL = details
	if run.PRNumber != nil {
		newer, err := q.HasNewerDoneRun(ctx, store.HasNewerDoneRunParams{RepositoryID: run.RepositoryID, PRNumber: run.PRNumber, ID: run.ID})
		if err != nil {
			return publication{}, err
		}
		if !newer {
			pub.Comment = comment(body, details)
		}
	}
	return pub, nil
}

// approve queues a waiting run if the user who added the approval label
// may write to the repository; otherwise the run keeps waiting.
func (p *Publisher) approve(ctx context.Context, pl queue.ApprovePayload) error {
	log := p.Logger.With("run", pl.RunID, "login", pl.Login)
	if p.Installation == nil {
		return queue.Permanent(errors.New("no GitHub App to check the approval"))
	}
	run, err := p.Store.GetRun(ctx, pl.RunID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.Status != "waiting" {
		log.Info("approval ignored: the run does not wait", "status", run.Status)
		return nil
	}
	repo, err := p.Store.GetRepository(ctx, run.RepositoryID)
	if err != nil {
		return err
	}
	gh, err := p.Installation(ctx, repo.InstallationID)
	if err != nil {
		return err
	}
	perm, err := gh.Permission(ctx, repo.Owner+"/"+repo.Name, pl.Login)
	if err != nil {
		return err
	}
	if perm != github.PermissionAdmin && perm != github.PermissionWrite {
		log.Info("approval ignored: the user cannot write to the repository", "permission", perm)
		return nil
	}
	err = p.Store.Tx(ctx, func(q *store.Queries) error {
		if _, err := q.ApproveRun(ctx, run.ID); err != nil {
			return err
		}
		if _, err := queue.Enqueue(ctx, q, queue.KindMeasure, queue.MeasurePayload{RunID: run.ID, MergeBase: true}); err != nil {
			return err
		}
		return queue.Publish(ctx, q, run.ID)
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil // cancelled in the meantime
	}
	if err == nil {
		log.Info("run approved", "permission", perm)
	}
	return err
}
