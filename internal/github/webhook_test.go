package github

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The example of the GitHub documentation on validating deliveries.
const (
	docSecret    = "It's a Secret to Everybody"
	docPayload   = "Hello, World!"
	docSignature = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
)

func TestSign(t *testing.T) {
	if got := Sign([]byte(docSecret), []byte(docPayload)); got != docSignature {
		t.Errorf("Sign = %s, want %s", got, docSignature)
	}
}

func TestVerifySignature(t *testing.T) {
	for _, tc := range []struct {
		name, secret, body, header string
		ok                         bool
	}{
		{"the documented example", docSecret, docPayload, docSignature, true},
		{"another body", docSecret, docPayload + " ", docSignature, false},
		{"another secret", "it's a secret to everybody", docPayload, docSignature, false},
		{"no header", docSecret, docPayload, "", false},
		{"the SHA-1 header format", docSecret, docPayload, "sha1=0123456789abcdef0123456789abcdef01234567", false},
		{"not hexadecimal", docSecret, docPayload, "sha256=xyz", false},
		{"truncated", docSecret, docPayload, docSignature[:20], false},
		{"upper case prefix", docSecret, docPayload, "SHA256=" + docSignature[7:], false},
		{"no secret configured", "", docPayload, Sign(nil, []byte(docPayload)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifySignature([]byte(tc.secret), []byte(tc.body), tc.header)
			if tc.ok && err != nil {
				t.Errorf("err = %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrSignature) {
				t.Errorf("err = %v, want ErrSignature", err)
			}
		})
	}
}

func readPayload(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "webhooks", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseWebhook(t *testing.T) {
	pr := &PullRequestEvent{
		Action: "synchronize", Number: 42,
		PullRequest: PullRequest{
			Number: 42, State: "open",
			Head: Branch{Ref: "fast-keys", SHA: "2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f", Repo: &Repository{
				ID: 99, Name: "parser", FullName: "octocat/parser", Owner: Account{ID: 583231, Login: "octocat"}, DefaultBranch: "main",
			}},
			Base: Branch{Ref: "main", SHA: "0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d", Repo: &Repository{
				ID: 7, Name: "parser", FullName: "acme/parser", Owner: Account{ID: 1001, Login: "acme"}, DefaultBranch: "main",
			}},
			AuthorAssociation: "CONTRIBUTOR",
			User:              Account{ID: 583231, Login: "octocat"},
			Labels:            []Label{{Name: "performance"}},
		},
		Repository:   Repository{ID: 7, Name: "parser", FullName: "acme/parser", Owner: Account{ID: 1001, Login: "acme"}, DefaultBranch: "main"},
		Installation: &Installation{ID: 5150},
		Sender:       Account{ID: 583231, Login: "octocat"},
	}
	push := &PushEvent{
		Ref: "refs/heads/main", Before: "0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d", After: "9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c",
		Repository:   Repository{ID: 7, Name: "parser", FullName: "acme/parser", Owner: Account{ID: 1001, Login: "acme"}, DefaultBranch: "main", Private: true},
		Installation: &Installation{ID: 5150},
		Sender:       Account{ID: 583231, Login: "octocat"},
	}
	inst := &InstallationEvent{
		Action:       "created",
		Installation: Installation{ID: 5150, Account: Account{ID: 1001, Login: "acme"}},
		Repositories: []Repository{
			{ID: 7, Name: "parser", FullName: "acme/parser"},
			{ID: 8, Name: "router", FullName: "acme/router", Private: true},
		},
		Sender: Account{ID: 583231, Login: "octocat"},
	}
	repos := &InstallationRepositoriesEvent{
		Action:              "removed",
		Installation:        Installation{ID: 5150, Account: Account{ID: 1001, Login: "acme"}},
		RepositoriesAdded:   []Repository{},
		RepositoriesRemoved: []Repository{{ID: 8, Name: "router", FullName: "acme/router", Private: true}},
		Sender:              Account{ID: 583231, Login: "octocat"},
	}
	for _, tc := range []struct {
		event, file string
		want        any
	}{
		{EventPullRequest, "pull_request.json", pr},
		{EventPush, "push.json", push},
		{EventInstallation, "installation.json", inst},
		{EventInstallationRepositories, "installation_repositories.json", repos},
		{EventPing, "ping.json", &PingEvent{Zen: "Keep it logically awesome.", HookID: 109948940}},
	} {
		t.Run(tc.event, func(t *testing.T) {
			got, err := ParseWebhook(tc.event, readPayload(t, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}

	if _, err := ParseWebhook("issues", []byte(`{}`)); !errors.Is(err, ErrUnhandledEvent) {
		t.Errorf("issues: err = %v, want ErrUnhandledEvent", err)
	}
	if _, err := ParseWebhook(EventPush, []byte(`{"ref": 12}`)); err == nil || errors.Is(err, ErrUnhandledEvent) {
		t.Errorf("bad payload: err = %v", err)
	}
}

func TestFromFork(t *testing.T) {
	ev := &PullRequestEvent{Repository: Repository{ID: 7}}
	for _, tc := range []struct {
		name string
		head *Repository
		want bool
	}{
		{"same repository", &Repository{ID: 7}, false},
		{"a fork", &Repository{ID: 99}, true},
		{"a deleted fork", nil, true},
	} {
		ev.PullRequest.Head.Repo = tc.head
		if got := ev.FromFork(); got != tc.want {
			t.Errorf("%s: FromFork = %v", tc.name, got)
		}
	}
}

func TestOwnerName(t *testing.T) {
	for _, tc := range []struct {
		repo        Repository
		owner, name string
	}{
		{Repository{FullName: "acme/parser"}, "acme", "parser"},
		{Repository{Name: "parser", Owner: Account{Login: "acme"}}, "acme", "parser"},
	} {
		if owner, name := tc.repo.OwnerName(); owner != tc.owner || name != tc.name {
			t.Errorf("%+v: %s/%s", tc.repo, owner, name)
		}
	}
}
