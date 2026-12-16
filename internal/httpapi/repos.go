package httpapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

// Permissions of a user on a repository, from the weakest.
const (
	PermissionRead  = "read"  // see the results
	PermissionWrite = "write" // request runs
	PermissionAdmin = "admin" // change the settings
)

var permissionRank = map[string]int{PermissionRead: 1, PermissionWrite: 2, PermissionAdmin: 3}

// pathID reads the {id} wildcard of the route. An ID that is not a
// positive integer cannot exist: it is reported as not found.
func pathID(r *http.Request, what string) (int64, error) {
	v := r.PathValue("id")
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, notFound("%s %q not found", what, v)
	}
	return id, nil
}

// access returns the repository if the user of r can see it with at least
// the permission need. A repository the user cannot see gives
// store.ErrNotFound, so that its existence does not leak; a weaker
// permission gives 403.
func (s *Server) access(r *http.Request, repoID int64, need string) (store.GetUserRepositoryRow, error) {
	row, err := s.store.GetUserRepository(r.Context(), store.GetUserRepositoryParams{UserID: user(r.Context()).ID, RepositoryID: repoID})
	if err != nil {
		return row, err
	}
	if permissionRank[row.Permission] < permissionRank[need] {
		return row, errorf(http.StatusForbidden, CodeForbidden, "this needs the %s permission on %s/%s, you have %s",
			need, row.Repository.Owner, row.Repository.Name, row.Permission)
	}
	return row, nil
}

// repo is access for a route with the repository ID in its path.
func (s *Server) repo(r *http.Request, need string) (store.GetUserRepositoryRow, error) {
	id, err := pathID(r, "repository")
	if err != nil {
		return store.GetUserRepositoryRow{}, err
	}
	row, err := s.access(r, id, need)
	if errors.Is(err, store.ErrNotFound) {
		return row, notFound("repository %d not found", id)
	}
	return row, err
}

// me returns the signed-in user.
func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	return writeJSON(w, http.StatusOK, userJSON(user(r.Context())))
}

// logout ends the session and deletes its cookie.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie(SessionCookie)
	if err == nil {
		if _, err := s.store.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			return err
		}
	}
	http.SetCookie(w, s.cookie("", time.Time{}))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// repoCursor is the sort key of the list of repositories.
type repoCursor struct {
	Owner string `json:"o"`
	Name  string `json:"n"`
	ID    int64  `json:"i"`
}

// listRepos returns the repositories the user can see, by owner and name.
func (s *Server) listRepos(w http.ResponseWriter, r *http.Request) error {
	n, err := pageSize(r, 30, 100)
	if err != nil {
		return err
	}
	p := store.ListUserRepositoriesParams{UserID: user(r.Context()).ID, MaxRows: int32(n + 1)}
	var c repoCursor
	if ok, err := decodeCursor(r, &c); err != nil {
		return err
	} else if ok {
		p.AfterOwner, p.AfterName, p.AfterID = &c.Owner, &c.Name, &c.ID
	}
	rows, err := s.store.ListUserRepositories(r.Context(), p)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, paginate(rows, n,
		func(row store.ListUserRepositoriesRow) Repo { return repoJSON(row.Repository, row.Permission) },
		func(row store.ListUserRepositoriesRow) any {
			return repoCursor{strings.ToLower(row.Repository.Owner), strings.ToLower(row.Repository.Name), row.Repository.ID}
		}))
}

// getRepo returns one repository.
func (s *Server) getRepo(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionRead)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, repoJSON(row.Repository, row.Permission))
}

// settingNames are the JSON names of the fields of store.Settings.
var settingNames = []string{"threshold", "alpha", "count", "bench", "packages"}

// updateSettings applies a JSON merge patch (RFC 7396) to the settings of a
// repository: a field set to a value changes, a field set to null goes back
// to the default, and the other fields stay. The result is validated as a
// whole before it is stored.
func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionAdmin)
	if err != nil {
		return err
	}
	var patch map[string]jsontext.Value
	if err := decodeJSON(w, r, &patch, "application/merge-patch+json", "application/json"); err != nil {
		return err
	}
	current, err := json.Marshal(row.Repository.Settings)
	if err != nil {
		return err
	}
	merged := make(map[string]jsontext.Value)
	if err := json.Unmarshal(current, &merged); err != nil {
		return err
	}
	var details []Detail
	for _, k := range slices.Sorted(maps.Keys(patch)) {
		switch {
		case !slices.Contains(settingNames, k):
			details = append(details, Detail{Field: k, Message: "unknown field; the settings are " + strings.Join(settingNames, ", ")})
		case patch[k].Kind() == 'n':
			delete(merged, k)
		default:
			merged[k] = patch[k]
		}
	}
	if len(details) > 0 {
		return invalid(details...)
	}
	body, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	var next store.Settings
	if err := json.Unmarshal(body, &next); err != nil {
		if se, ok := errors.AsType[*json.SemanticError](err); ok {
			return invalid(Detail{Field: strings.TrimPrefix(string(se.JSONPointer), "/"), Message: "must be a JSON " + jsonKind(se)})
		}
		return badRequest("invalid settings: %v", err)
	}
	if err := next.Validate(); err != nil {
		return invalid(settingsDetails(err)...)
	}
	updated, err := s.store.UpdateRepositorySettings(r.Context(), store.UpdateRepositorySettingsParams{ID: row.Repository.ID, Settings: next})
	if err != nil {
		return err
	}
	s.log.InfoContext(r.Context(), "settings changed", "repository", updated.ID, "user", user(r.Context()).ID, "settings", string(body))
	return writeJSON(w, http.StatusOK, repoJSON(updated, row.Permission))
}

// settingsDetails turns the errors of Settings.Validate, one per field,
// into details.
func settingsDetails(err error) []Detail {
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else {
		errs = []error{err}
	}
	prefix := store.ErrBadSettings.Error() + ": "
	details := make([]Detail, 0, len(errs))
	for _, e := range errs {
		msg := strings.TrimPrefix(e.Error(), prefix)
		field, _, _ := strings.Cut(msg, " ")
		details = append(details, Detail{Field: field, Message: msg})
	}
	return details
}
