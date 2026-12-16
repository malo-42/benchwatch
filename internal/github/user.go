package github

import (
	"context"
	"fmt"
	"net/http"
)

// User is a GitHub user.
type User struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"` // may be empty
	AvatarURL string `json:"avatar_url"`
}

// User returns the user of the token, with GET /user.
func (c *Client) User(ctx context.Context) (User, error) {
	var u User
	err := c.do(ctx, http.MethodGet, "/user", nil, http.StatusOK, &u)
	return u, err
}

// RepositoryPermissions are the roles of a user on a repository.
type RepositoryPermissions struct {
	Admin    bool `json:"admin"`
	Maintain bool `json:"maintain"`
	Push     bool `json:"push"`
	Triage   bool `json:"triage"`
	Pull     bool `json:"pull"`
}

// Level returns the permission that the roles give in benchwatch:
// PermissionAdmin for admin, PermissionWrite for maintain or push,
// PermissionRead for triage or pull, and PermissionNone otherwise.
func (p RepositoryPermissions) Level() string {
	switch {
	case p.Admin:
		return PermissionAdmin
	case p.Maintain || p.Push:
		return PermissionWrite
	case p.Triage || p.Pull:
		return PermissionRead
	default:
		return PermissionNone
	}
}

// UserRepository is a repository that the user can access through an
// installation of the App.
type UserRepository struct {
	Repository
	Permissions    RepositoryPermissions `json:"permissions"`
	InstallationID int64                 `json:"-"`
}

// UserRepositories returns the repositories that the user of the token
// can access through the installations of the App, with their roles. It
// walks the pages of GET /user/installations, then of GET
// /user/installations/{id}/repositories for each installation. It needs a
// user access token of the App.
func (c *Client) UserRepositories(ctx context.Context) ([]UserRepository, error) {
	var installations []Installation
	for page := 1; ; page++ {
		var out struct {
			Installations []Installation `json:"installations"`
		}
		path := fmt.Sprintf("/user/installations?per_page=%d&page=%d", perPage, page)
		if err := c.do(ctx, http.MethodGet, path, nil, http.StatusOK, &out); err != nil {
			return nil, err
		}
		installations = append(installations, out.Installations...)
		if len(out.Installations) < perPage {
			break
		}
	}
	var repos []UserRepository
	for _, inst := range installations {
		for page := 1; ; page++ {
			var out struct {
				Repositories []UserRepository `json:"repositories"`
			}
			path := fmt.Sprintf("/user/installations/%d/repositories?per_page=%d&page=%d", inst.ID, perPage, page)
			if err := c.do(ctx, http.MethodGet, path, nil, http.StatusOK, &out); err != nil {
				return nil, err
			}
			for _, r := range out.Repositories {
				r.InstallationID = inst.ID
				repos = append(repos, r)
			}
			if len(out.Repositories) < perPage {
				break
			}
		}
	}
	return repos, nil
}
