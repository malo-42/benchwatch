package httpapi

import (
	"math"
	"time"

	"github.com/malo-42/benchwatch/internal/stats"
	"github.com/malo-42/benchwatch/internal/store"
)

// The JSON types of the API. They are separate from the rows of the store:
// the database can change without changing the API. openapi.json
// describes them; the field names are its contract.

// User is the signed-in user.
type User struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

func userJSON(u store.User) User {
	return User{ID: u.ID, Login: u.Login, Name: u.Name, AvatarURL: u.AvatarURL}
}

// Settings are the measurement settings of a repository, with the defaults
// of benchwatch filled in.
type Settings struct {
	Threshold float64 `json:"threshold"`
	Alpha     float64 `json:"alpha"`
	Count     int     `json:"count"`
	Bench     string  `json:"bench"`
	Packages  string  `json:"packages"`
}

// Repo is a repository and the permission of the user on it.
type Repo struct {
	ID            int64     `json:"id"`
	Owner         string    `json:"owner"`
	Name          string    `json:"name"`
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	Permission    string    `json:"permission"`
	Settings      Settings  `json:"settings"`
	CreatedAt     time.Time `json:"created_at"`
}

func repoJSON(r store.Repository, permission string) Repo {
	s := r.Settings.Resolved()
	return Repo{
		ID: r.ID, Owner: r.Owner, Name: r.Name, FullName: r.Owner + "/" + r.Name,
		DefaultBranch: r.DefaultBranch, Permission: permission, CreatedAt: r.CreatedAt,
		Settings: Settings{Threshold: s.Threshold, Alpha: s.Alpha, Count: s.Count, Bench: s.Bench, Packages: s.Packages},
	}
}

// Medians are the medians of the samples of one measurement. A unit that
// was not measured is null.
type Medians struct {
	Samples     int      `json:"samples"`
	NsPerOp     float64  `json:"ns_per_op"`
	BytesPerOp  *float64 `json:"bytes_per_op"`
	AllocsPerOp *float64 `json:"allocs_per_op"`
}

func mediansJSON(ns, bytes, allocs []float64) Medians {
	return Medians{Samples: len(ns), NsPerOp: zeroIfNaN(stats.Median(ns)), BytesPerOp: median(bytes), AllocsPerOp: median(allocs)}
}

func median(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	return new(stats.Median(values))
}

func zeroIfNaN(f float64) float64 {
	if math.IsNaN(f) {
		return 0
	}
	return f
}

// Benchmark is a benchmark of a repository with its latest measurement.
type Benchmark struct {
	Package     string     `json:"package"`
	Name        string     `json:"name"`
	RunID       int64      `json:"run_id"`
	CommitSHA   string     `json:"commit_sha"`
	CommittedAt *time.Time `json:"committed_at"` // nil when the worker could not read it
	MeasuredAt  time.Time  `json:"measured_at"`
	Medians
}

func benchmarkJSON(b store.ListBenchmarksRow) Benchmark {
	return Benchmark{
		Package: b.Package, Name: b.Benchmark, RunID: b.RunID, CommitSHA: b.CommitSHA, CommittedAt: b.CommittedAt, MeasuredAt: b.MeasuredAt,
		Medians: mediansJSON(b.NsPerOp, b.BytesPerOp, b.AllocsPerOp),
	}
}

// Point is the measurement of one commit in the history of a benchmark.
type Point struct {
	RunID       int64      `json:"run_id"`
	CommitSHA   string     `json:"commit_sha"`
	CommittedAt *time.Time `json:"committed_at"` // nil when the worker could not read it
	MeasuredAt  time.Time  `json:"measured_at"`
	Medians
}

func pointJSON(p store.BenchmarkHistoryRow) Point {
	return Point{
		RunID: p.RunID, CommitSHA: p.CommitSHA, CommittedAt: p.CommittedAt, MeasuredAt: p.MeasuredAt,
		Medians: mediansJSON(p.NsPerOp, p.BytesPerOp, p.AllocsPerOp),
	}
}

// Run is one execution of benchwatch on a commit.
type Run struct {
	ID           int64      `json:"id"`
	RepositoryID int64      `json:"repository_id"`
	CommitSHA    string     `json:"commit_sha"`
	BaseSHA      *string    `json:"base_sha"`
	PRNumber     *int32     `json:"pr_number"`
	Status       string     `json:"status"`
	GoVersion    string     `json:"go_version"`
	Error        string     `json:"error"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

func runJSON(r store.Run) Run {
	return Run{
		ID: r.ID, RepositoryID: r.RepositoryID, CommitSHA: r.CommitSHA, BaseSHA: r.BaseSHA, PRNumber: r.PRNumber,
		Status: r.Status, GoVersion: r.GoVersion, Error: r.Error,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
}

// RunDetail is a run with its verdicts: the comparisons of its head
// against its base, regressions first, and the count of each verdict.
type RunDetail struct {
	Run
	BaseRunID   *int64         `json:"base_run_id"`
	Summary     map[string]int `json:"summary"`
	Comparisons []Comparison   `json:"comparisons"`
}

// Comparison is the verdict of one benchmark and one unit.
type Comparison struct {
	ID            int64    `json:"id"`
	HeadRunID     int64    `json:"head_run_id"`
	BaseRunID     int64    `json:"base_run_id"`
	Package       string   `json:"package"`
	Benchmark     string   `json:"benchmark"`
	Unit          string   `json:"unit"`
	BaseMedian    float64  `json:"base_median"`
	HeadMedian    float64  `json:"head_median"`
	DeltaPct      *float64 `json:"delta_pct"`
	PValue        *float64 `json:"p_value"`
	Verdict       string   `json:"verdict"`
	FindingsCount int      `json:"findings_count"`
}

func comparisonJSON(c store.Comparison, findings int) Comparison {
	return Comparison{
		ID: c.ID, HeadRunID: c.HeadRunID, BaseRunID: c.BaseRunID, Package: c.Package, Benchmark: c.Benchmark,
		Unit: c.Unit, BaseMedian: c.BaseMedian, HeadMedian: c.HeadMedian, DeltaPct: c.DeltaPct, PValue: c.PValue,
		Verdict: c.Verdict, FindingsCount: findings,
	}
}

// ComparisonDetail is a comparison with its probable causes, the most
// likely first.
type ComparisonDetail struct {
	Comparison
	Findings []Finding `json:"findings"`
}

// Finding is a probable cause of a regression.
type Finding struct {
	ID       int64   `json:"id"`
	Kind     string  `json:"kind"`
	File     string  `json:"file"`
	Line     int32   `json:"line"`
	Function string  `json:"function"`
	Detail   string  `json:"detail"`
	Score    float64 `json:"score"`
}

func findingJSON(f store.Finding) Finding {
	return Finding{ID: f.ID, Kind: f.Kind, File: f.File, Line: f.Line, Function: f.Function, Detail: f.Detail, Score: f.Score}
}
