package github

import "strings"

// Names of the webhook events that benchwatch uses.
const (
	EventPing                     = "ping"
	EventPullRequest              = "pull_request"
	EventPush                     = "push"
	EventInstallation             = "installation"
	EventInstallationRepositories = "installation_repositories"
)

// The payloads below only declare the fields that benchwatch reads: the
// others are ignored when they are decoded.

// Account is a user or an organization.
type Account struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

// Repository is a repository in a payload. Installation events only fill
// ID, Name, FullName and Private.
type Repository struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	FullName      string  `json:"full_name"` // owner/name
	Owner         Account `json:"owner"`
	DefaultBranch string  `json:"default_branch"`
	Private       bool    `json:"private"`
}

// OwnerName returns the owner and the name of the repository, taken from
// FullName, which every payload has.
func (r Repository) OwnerName() (owner, name string) {
	owner, name, ok := strings.Cut(r.FullName, "/")
	if !ok {
		return r.Owner.Login, r.Name
	}
	return owner, name
}

// Installation is an installation of the App on an account.
type Installation struct {
	ID      int64   `json:"id"`
	Account Account `json:"account"`
}

// Label is a label of an issue or a pull request.
type Label struct {
	Name string `json:"name"`
}

// Branch is the head or the base of a pull request.
type Branch struct {
	Ref  string      `json:"ref"`  // the branch name
	SHA  string      `json:"sha"`  // its commit
	Repo *Repository `json:"repo"` // nil when the fork was deleted
}

// PullRequest is a pull request in a payload.
type PullRequest struct {
	Number int    `json:"number"`
	State  string `json:"state"` // open or closed
	Head   Branch `json:"head"`
	Base   Branch `json:"base"`
	// AuthorAssociation is the relation of the author with the repository:
	// OWNER, MEMBER, COLLABORATOR, CONTRIBUTOR, FIRST_TIME_CONTRIBUTOR, NONE…
	AuthorAssociation string  `json:"author_association"`
	User              Account `json:"user"`
	Labels            []Label `json:"labels"`
}

// PingEvent is sent when the webhook is created.
type PingEvent struct {
	Zen    string `json:"zen"`
	HookID int64  `json:"hook_id"`
}

// PullRequestEvent is the payload of a pull_request event.
type PullRequestEvent struct {
	Action       string        `json:"action"` // opened, synchronize, reopened, closed, labeled…
	Number       int           `json:"number"`
	PullRequest  PullRequest   `json:"pull_request"`
	Label        *Label        `json:"label"` // the label added or removed (labeled, unlabeled)
	Repository   Repository    `json:"repository"`
	Installation *Installation `json:"installation"`
	Sender       Account       `json:"sender"` // who did the action
}

// FromFork reports whether the head branch lives in another repository
// than the base: its code may come from anyone.
func (e *PullRequestEvent) FromFork() bool {
	return e.PullRequest.Head.Repo == nil || e.PullRequest.Head.Repo.ID != e.Repository.ID
}

// PushEvent is the payload of a push event.
type PushEvent struct {
	Ref          string        `json:"ref"`    // refs/heads/main
	Before       string        `json:"before"` // previous commit of the ref, zeros if it was created
	After        string        `json:"after"`  // new commit of the ref, zeros if it was deleted
	Created      bool          `json:"created"`
	Deleted      bool          `json:"deleted"`
	Forced       bool          `json:"forced"`
	Repository   Repository    `json:"repository"`
	Installation *Installation `json:"installation"`
	Sender       Account       `json:"sender"`
}

// InstallationEvent is the payload of an installation event, which every
// App receives.
type InstallationEvent struct {
	Action       string       `json:"action"` // created, deleted, suspend, unsuspend, new_permissions_accepted
	Installation Installation `json:"installation"`
	Repositories []Repository `json:"repositories"` // the repositories installed on (created)
	Sender       Account      `json:"sender"`
}

// InstallationRepositoriesEvent is the payload of an
// installation_repositories event: repositories were added to or removed
// from an installation.
type InstallationRepositoriesEvent struct {
	Action              string       `json:"action"` // added or removed
	Installation        Installation `json:"installation"`
	RepositoriesAdded   []Repository `json:"repositories_added"`
	RepositoriesRemoved []Repository `json:"repositories_removed"`
	Sender              Account      `json:"sender"`
}
