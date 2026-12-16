package httpapi

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

// listBenchmarks returns the benchmarks of a repository with their latest
// measurement on the history of the repository (see store.ListBenchmarks).
func (s *Server) listBenchmarks(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionRead)
	if err != nil {
		return err
	}
	rows, err := s.store.ListBenchmarks(r.Context(), row.Repository.ID)
	if err != nil {
		return err
	}
	page := Page[Benchmark]{Items: make([]Benchmark, 0, len(rows))}
	for _, b := range rows {
		page.Items = append(page.Items, benchmarkJSON(b))
	}
	return writeJSON(w, http.StatusOK, page)
}

// History is the history of one benchmark, one point per commit, newest
// commit first.
type History struct {
	Package string `json:"package"`
	Name    string `json:"name"`
	Page[Point]
}

// historyCursor is the sort key of a history: the date of the commit, or
// of the measurement when the date of the commit is unknown.
type historyCursor struct {
	At    time.Time `json:"t"`
	RunID int64     `json:"i"`
}

// benchmarkHistory returns the medians of one benchmark commit after
// commit (see store.BenchmarkHistory). The package parameter can be left
// out when only one package has a benchmark of this name.
func (s *Server) benchmarkHistory(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionRead)
	if err != nil {
		return err
	}
	n, err := pageSize(r, 100, 500)
	if err != nil {
		return err
	}
	name, pkg := r.PathValue("name"), r.URL.Query().Get("package")
	pkgs, err := s.store.ListBenchmarkPackages(r.Context(), store.ListBenchmarkPackagesParams{RepositoryID: row.Repository.ID, Benchmark: name})
	if err != nil {
		return err
	}
	switch {
	case pkg == "" && len(pkgs) > 1:
		return badRequest("benchmark %q exists in several packages (%s): pass the package parameter", name, strings.Join(pkgs, ", "))
	case pkg == "" && len(pkgs) == 1:
		pkg = pkgs[0]
	case !slices.Contains(pkgs, pkg):
		return notFound("benchmark %q not found", name)
	}

	p := store.BenchmarkHistoryParams{RepositoryID: row.Repository.ID, Package: pkg, Benchmark: name, MaxRows: int32(n + 1)}
	var c historyCursor
	if ok, err := decodeCursor(r, &c); err != nil {
		return err
	} else if ok {
		p.BeforeAt, p.BeforeID = &c.At, &c.RunID
	}
	points, err := s.store.BenchmarkHistory(r.Context(), p)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, History{
		Package: pkg, Name: name,
		Page: paginate(points, n, pointJSON, func(p store.BenchmarkHistoryRow) any {
			return historyCursor{p.SortedAt, p.RunID}
		}),
	})
}
