package httpapi

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

var webhookSecret = []byte("a webhook secret of the tests")

// deliver sends a signed delivery of event to h.
func deliver(t *testing.T, h http.Handler, event string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return do(t, h, "POST", "/webhooks/github", bytes.NewReader(body),
		"Content-Type", "application/json", github.EventHeader, event, github.DeliveryHeader, "d-1",
		github.SignatureHeader, github.Sign(webhookSecret, body))
}

// result checks the status and the schema of the answer to a delivery.
func result(t *testing.T, w *httptest.ResponseRecorder, status int, want string) WebhookResult {
	t.Helper()
	r := ok[WebhookResult](t, w, status, "WebhookResult")
	if !strings.HasPrefix(r.Result, want) {
		t.Errorf("result %q, want %q…", r.Result, want)
	}
	return r
}

func webhookServer(t *testing.T, st *store.Store) http.Handler {
	t.Helper()
	cfg := testConfig()
	cfg.WebhookSecret = webhookSecret
	log, _ := testLogger()
	return New(st, cfg, log).Handler()
}

func TestWebhookChecks(t *testing.T) {
	h := webhookServer(t, nil)
	ping := []byte(`{"zen": "Keep it logically awesome.", "hook_id": 1}`)
	send := func(body []byte, headers ...string) *httptest.ResponseRecorder {
		return do(t, h, "POST", "/webhooks/github", bytes.NewReader(body), headers...)
	}
	signed := func(body []byte) []string {
		return []string{"Content-Type", "application/json", github.EventHeader, "ping", github.SignatureHeader, github.Sign(webhookSecret, body)}
	}

	result(t, send(ping, signed(ping)...), http.StatusOK, "pong")
	errorOf(t, send(ping, "Content-Type", "application/json", github.EventHeader, "ping"), http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, send(ping, "Content-Type", "application/json", github.EventHeader, "ping", github.SignatureHeader, github.Sign([]byte("another secret"), ping)),
		http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, send(append(ping, ' '), signed(ping)...), http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, send(ping, "Content-Type", "application/x-www-form-urlencoded", github.SignatureHeader, github.Sign(webhookSecret, ping)),
		http.StatusUnsupportedMediaType, CodeUnsupportedMedia)
	big := bytes.Repeat([]byte(" "), github.MaxPayload+1)
	errorOf(t, send(big, signed(big)...), http.StatusRequestEntityTooLarge, CodeTooLarge)

	issue := []byte(`{"action": "opened"}`)
	w := send(issue, "Content-Type", "application/json", github.EventHeader, "issues", github.SignatureHeader, github.Sign(webhookSecret, issue))
	result(t, w, http.StatusOK, `ignored: event "issues"`)
	broken := []byte(`{"action": 12}`)
	w = send(broken, "Content-Type", "application/json", github.EventHeader, "pull_request", github.SignatureHeader, github.Sign(webhookSecret, broken))
	errorOf(t, w, http.StatusBadRequest, CodeBadRequest)

	log, _ := testLogger()
	w = do(t, New(nil, testConfig(), log).Handler(), "POST", "/webhooks/github", bytes.NewReader(ping), signed(ping)...)
	errorOf(t, w, http.StatusServiceUnavailable, CodeUnavailable)
}

// The payloads of the tests, with the fields that benchwatch reads.
type (
	hookRepo struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch,omitempty"`
	}
	hookBranch struct {
		SHA  string    `json:"sha"`
		Repo *hookRepo `json:"repo"`
	}
	hookPR struct {
		Number            int        `json:"number"`
		Head              hookBranch `json:"head"`
		Base              hookBranch `json:"base"`
		AuthorAssociation string     `json:"author_association"`
	}
	hookInstallation struct {
		ID int64 `json:"id"`
	}
	hookAccount struct {
		Login string `json:"login"`
	}
	hookLabel struct {
		Name string `json:"name"`
	}
	hookPREvent struct {
		Action       string            `json:"action"`
		Number       int               `json:"number"`
		PullRequest  hookPR            `json:"pull_request"`
		Label        *hookLabel        `json:"label,omitempty"`
		Repository   hookRepo          `json:"repository"`
		Installation *hookInstallation `json:"installation,omitempty"`
		Sender       hookAccount       `json:"sender"`
	}
)

// parserRepo is the repository parser of the fixture as GitHub shows it.
var parserRepo = hookRepo{ID: 101, FullName: "acme/Parser", DefaultBranch: "main"}

func prEvent(action string, number int, head, base string, from *hookRepo, association string) hookPREvent {
	return hookPREvent{
		Action: action, Number: number,
		PullRequest: hookPR{
			Number: number, Head: hookBranch{SHA: head, Repo: from}, Base: hookBranch{SHA: base, Repo: &parserRepo},
			AuthorAssociation: association,
		},
		Repository: parserRepo, Installation: &hookInstallation{ID: 9}, Sender: hookAccount{Login: "carol"},
	}
}

// jobsOf returns the payloads of the queued jobs of a kind, oldest first.
func jobsOf(t *testing.T, st *store.Store, kind string) []string {
	t.Helper()
	rows, err := st.Pool().Query(t.Context(), `SELECT payload::text FROM jobs WHERE kind = $1 AND status = 'queued' ORDER BY id`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func runOf(t *testing.T, st *store.Store, id int64) store.Run {
	t.Helper()
	run, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestWebhookPullRequest(t *testing.T) {
	f := newFixture(t)
	h := webhookServer(t, f.st)
	head1, head2, base := sha('1'), sha('2'), sha('c')

	// A pull request from a branch of the repository runs at once, against
	// the merge base.
	first := result(t, deliver(t, h, "pull_request", prEvent("opened", 8, head1, base, &parserRepo, "CONTRIBUTOR")), http.StatusAccepted, "run queued")
	run := runOf(t, f.st, first.RunID)
	if run.RepositoryID != f.parser.ID || run.CommitSHA != head1 || *run.BaseSHA != base || *run.PRNumber != 8 || run.Status != "queued" {
		t.Errorf("run %+v", run)
	}
	if got := jobsOf(t, f.st, queue.KindMeasure); len(got) != 1 || got[0] != fmt.Sprintf(`{"run_id": %d, "merge_base": true}`, run.ID) {
		t.Errorf("measure jobs %q", got)
	}
	if got := jobsOf(t, f.st, queue.KindPublish); len(got) != 1 {
		t.Errorf("publish jobs %q", got)
	}

	// GitHub delivers again: nothing new.
	again := result(t, deliver(t, h, "pull_request", prEvent("opened", 8, head1, base, &parserRepo, "CONTRIBUTOR")), http.StatusOK, "already there: run queued")
	if again.RunID != first.RunID || len(jobsOf(t, f.st, queue.KindMeasure)) != 1 {
		t.Errorf("redelivery: %+v", again)
	}

	// A new commit cancels the run that did not start.
	second := result(t, deliver(t, h, "pull_request", prEvent("synchronize", 8, head2, base, &parserRepo, "CONTRIBUTOR")),
		http.StatusAccepted, "run queued, 1 older run cancelled")
	if old := runOf(t, f.st, first.RunID); old.Status != "cancelled" || old.Error != "superseded by the newer commit 2222222" || old.FinishedAt == nil {
		t.Errorf("first run %+v", old)
	}
	if got := jobsOf(t, f.st, queue.KindPublish); len(got) != 3 {
		t.Errorf("publish jobs %q", got)
	}

	// Closing the pull request cancels the last one.
	result(t, deliver(t, h, "pull_request", prEvent("closed", 8, head2, base, &parserRepo, "CONTRIBUTOR")), http.StatusAccepted, "1 run cancelled")
	if r := runOf(t, f.st, second.RunID); r.Status != "cancelled" || r.Error != "the pull request was closed" {
		t.Errorf("second run %+v", r)
	}
	result(t, deliver(t, h, "pull_request", prEvent("closed", 8, head2, base, &parserRepo, "CONTRIBUTOR")), http.StatusOK, "0 runs cancelled")
	// Reopened, it runs again.
	reopened := result(t, deliver(t, h, "pull_request", prEvent("reopened", 8, head2, base, &parserRepo, "CONTRIBUTOR")), http.StatusAccepted, "run queued")
	if reopened.RunID == second.RunID {
		t.Error("reopened: the cancelled run was reused")
	}

	result(t, deliver(t, h, "pull_request", prEvent("edited", 8, head2, base, &parserRepo, "CONTRIBUTOR")), http.StatusOK, "ignored: pull request edited")
	noInstallation := prEvent("opened", 8, head2, base, &parserRepo, "CONTRIBUTOR")
	noInstallation.Installation = nil
	result(t, deliver(t, h, "pull_request", noInstallation), http.StatusOK, "ignored: no installation")
	errorOf(t, deliver(t, h, "pull_request", prEvent("opened", 8, "main", base, &parserRepo, "OWNER")), http.StatusBadRequest, CodeBadRequest)
	unknown := prEvent("closed", 3, head2, base, &parserRepo, "OWNER")
	unknown.Repository = hookRepo{ID: 999, FullName: "zed/unknown"}
	result(t, deliver(t, h, "pull_request", unknown), http.StatusOK, "ignored: unknown repository")
}

func TestWebhookFork(t *testing.T) {
	f := newFixture(t)
	h := webhookServer(t, f.st)
	fork := &hookRepo{ID: 555, FullName: "mallory/Parser"}

	// A fork by a member of the organization runs at once.
	member := result(t, deliver(t, h, "pull_request", prEvent("opened", 10, sha('3'), sha('c'), fork, "MEMBER")), http.StatusAccepted, "run queued")
	if r := runOf(t, f.st, member.RunID); r.Status != "queued" {
		t.Errorf("member: %+v", r)
	}

	// Anyone else waits for a maintainer.
	w := deliver(t, h, "pull_request", prEvent("opened", 11, sha('4'), sha('c'), fork, "FIRST_TIME_CONTRIBUTOR"))
	waiting := result(t, w, http.StatusAccepted, "run waiting for a maintainer to add the label benchwatch:run")
	if r := runOf(t, f.st, waiting.RunID); r.Status != "waiting" || r.StartedAt != nil {
		t.Errorf("fork: %+v", r)
	}
	if got := jobsOf(t, f.st, queue.KindMeasure); len(got) != 1 {
		t.Errorf("the waiting run was queued: %q", got)
	}
	// A deleted fork has no head repository: it is a fork too.
	gone := result(t, deliver(t, h, "pull_request", prEvent("opened", 12, sha('5'), sha('c'), nil, "NONE")), http.StatusAccepted, "run waiting")
	if r := runOf(t, f.st, gone.RunID); r.Status != "waiting" {
		t.Errorf("deleted fork: %+v", r)
	}

	// The approval label asks the worker to check the permission of the
	// sender; another label is ignored.
	label := prEvent("labeled", 11, sha('4'), sha('c'), fork, "FIRST_TIME_CONTRIBUTOR")
	label.Label = &hookLabel{Name: "performance"}
	result(t, deliver(t, h, "pull_request", label), http.StatusOK, `ignored: label "performance"`)
	label.Label = &hookLabel{Name: queue.ApprovalLabel}
	approved := result(t, deliver(t, h, "pull_request", label), http.StatusAccepted, "approval by carol to be checked")
	if approved.RunID != waiting.RunID {
		t.Errorf("approval of run %d, want %d", approved.RunID, waiting.RunID)
	}
	if got := jobsOf(t, f.st, queue.KindApprove); len(got) != 1 || got[0] != fmt.Sprintf(`{"login": "carol", "run_id": %d}`, waiting.RunID) {
		t.Errorf("approve jobs %q", got)
	}
	label.Number, label.PullRequest.Head.SHA = 10, sha('3')
	result(t, deliver(t, h, "pull_request", label), http.StatusOK, "ignored: no run of 3333333 waits for approval")
}

func TestWebhookPush(t *testing.T) {
	f := newFixture(t)
	h := webhookServer(t, f.st)
	push := func(ref, before, after string, repo hookRepo) map[string]any {
		return map[string]any{
			"ref": ref, "before": before, "after": after, "created": strings.Trim(before, "0") == "", "deleted": strings.Trim(after, "0") == "",
			"repository": repo, "installation": hookInstallation{ID: 9},
		}
	}
	zero := strings.Repeat("0", 40)

	pushed := result(t, deliver(t, h, "push", push("refs/heads/main", sha('c'), sha('6'), parserRepo)), http.StatusAccepted, "run queued")
	run := runOf(t, f.st, pushed.RunID)
	if run.CommitSHA != sha('6') || *run.BaseSHA != sha('c') || run.PRNumber != nil || run.RepositoryID != f.parser.ID {
		t.Errorf("run %+v", run)
	}
	if got := jobsOf(t, f.st, queue.KindMeasure); len(got) != 1 || got[0] != fmt.Sprintf(`{"run_id": %d}`, run.ID) {
		t.Errorf("measure jobs %q", got)
	}
	result(t, deliver(t, h, "push", push("refs/heads/main", sha('c'), sha('6'), parserRepo)), http.StatusOK, "already there: run queued")
	result(t, deliver(t, h, "push", push("refs/heads/feature", sha('c'), sha('7'), parserRepo)), http.StatusOK, "ignored: refs/heads/feature is not the default branch")
	result(t, deliver(t, h, "push", push("refs/tags/v1.0.0", zero, sha('7'), parserRepo)), http.StatusOK, "ignored: refs/tags/v1.0.0")
	result(t, deliver(t, h, "push", push("refs/heads/main", zero, sha('7'), parserRepo)), http.StatusOK, "ignored: the branch was created")

	// The first push of a repository that benchwatch did not know adds it.
	fresh := hookRepo{ID: 700, FullName: "acme/fresh", DefaultBranch: "trunk"}
	pushed = result(t, deliver(t, h, "push", push("refs/heads/trunk", sha('8'), sha('9'), fresh)), http.StatusAccepted, "run queued")
	repo, err := f.st.GetRepositoryByGitHubID(t.Context(), 700)
	if err != nil || repo.Owner != "acme" || repo.Name != "fresh" || repo.DefaultBranch != "trunk" || repo.InstallationID != 9 {
		t.Errorf("repository %+v, %v", repo, err)
	}
	if run := runOf(t, f.st, pushed.RunID); run.RepositoryID != repo.ID {
		t.Errorf("run %+v", run)
	}
}

func TestWebhookInstallation(t *testing.T) {
	f := newFixture(t)
	h := webhookServer(t, f.st)
	ctx := t.Context()

	event := map[string]any{
		"action": "created", "installation": hookInstallation{ID: 77},
		"repositories": []hookRepo{{ID: 800, FullName: "beta/one"}, {ID: 101, FullName: "acme/Parser"}},
	}
	result(t, deliver(t, h, "installation", event), http.StatusOK, "2 repositories added")
	one, err := f.st.GetRepositoryByGitHubID(ctx, 800)
	if err != nil || one.Owner != "beta" || one.Name != "one" || one.InstallationID != 77 || one.DefaultBranch != "main" {
		t.Errorf("new repository %+v, %v", one, err)
	}
	parser, err := f.st.GetRepositoryByGitHubID(ctx, 101)
	if err != nil || parser.InstallationID != 77 || parser.ID != f.parser.ID {
		t.Errorf("parser %+v, %v", parser, err)
	}

	changes := map[string]any{
		"action": "removed", "installation": hookInstallation{ID: 77},
		"repositories_added": []hookRepo{}, "repositories_removed": []hookRepo{{ID: 800, FullName: "beta/one"}},
	}
	result(t, deliver(t, h, "installation_repositories", changes), http.StatusOK, "1 repository removed")
	if _, err := f.st.GetRepositoryByGitHubID(ctx, 800); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removed repository: %v", err)
	}
	changes["action"], changes["repositories_added"], changes["repositories_removed"] = "added", []hookRepo{{ID: 801, FullName: "beta/two"}}, []hookRepo{}
	result(t, deliver(t, h, "installation_repositories", changes), http.StatusOK, "1 repository added")

	// Uninstalling removes the repositories of the installation and their
	// runs: parser and beta/two.
	event = map[string]any{"action": "deleted", "installation": hookInstallation{ID: 77}}
	result(t, deliver(t, h, "installation", event), http.StatusOK, "2 repositories removed")
	if _, err := f.st.GetRun(ctx, f.pr.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("run of a removed repository: %v", err)
	}
	if _, err := f.st.GetRepositoryByGitHubID(ctx, 102); err != nil {
		t.Errorf("repository of another installation: %v", err)
	}
	event["action"] = "suspend"
	result(t, deliver(t, h, "installation", event), http.StatusOK, "ignored: installation suspend")
}
