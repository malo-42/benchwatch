package store

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Settings are the measurement settings of a repository, stored as JSON in
// repositories.settings. A zero field means "the default of benchwatch"
// (see Resolved), so the defaults can change without a migration.
type Settings struct {
	Threshold float64 `json:"threshold,omitzero"` // regression threshold in percent; 0: DefaultThreshold
	Alpha     float64 `json:"alpha,omitzero"`     // significance level; 0: DefaultAlpha
	Count     int     `json:"count,omitzero"`     // measurements per version and benchmark; 0: DefaultCount
	Bench     string  `json:"bench,omitzero"`     // regexp of the benchmarks to run; empty: all
	Packages  string  `json:"packages,omitzero"`  // package pattern; empty: ./...
}

// Default measurement settings, the same as those of bw compare.
const (
	DefaultThreshold = 5.0
	DefaultAlpha     = 0.05
	DefaultCount     = 10
	DefaultPackages  = "./..."
)

// ErrBadSettings reports settings that Validate refuses. It is wrapped with
// the reasons.
var ErrBadSettings = errors.New("store: invalid settings")

// Resolved returns s with every zero field replaced by its default.
func (s Settings) Resolved() Settings {
	if s.Threshold == 0 {
		s.Threshold = DefaultThreshold
	}
	if s.Alpha == 0 {
		s.Alpha = DefaultAlpha
	}
	if s.Count == 0 {
		s.Count = DefaultCount
	}
	if s.Packages == "" {
		s.Packages = DefaultPackages
	}
	return s
}

// Validate checks the settings: Threshold between 0 and 100, Alpha between
// 0 and 0.5, Count 0 or between 4 (the minimum of the Mann-Whitney test)
// and 100, Bench a valid regexp. Every problem is reported, joined, each
// one wrapping ErrBadSettings.
func (s Settings) Validate() error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrBadSettings}, args...)...))
	}
	if !(s.Threshold >= 0 && s.Threshold <= 100) {
		bad("threshold %v is not between 0 and 100", s.Threshold)
	}
	if !(s.Alpha >= 0 && s.Alpha <= 0.5) {
		bad("alpha %v is not between 0 and 0.5", s.Alpha)
	}
	if s.Count != 0 && (s.Count < 4 || s.Count > 100) {
		bad("count %d is not between 4 and 100", s.Count)
	}
	if _, err := regexp.Compile(s.Bench); err != nil {
		bad("bench %q is not a valid regexp", s.Bench)
	}
	// The pattern is an argument of go list: it must not be read as a flag.
	if strings.HasPrefix(s.Packages, "-") || strings.ContainsFunc(s.Packages, unicode.IsSpace) {
		bad("packages %q is not a package pattern", s.Packages)
	}
	return errors.Join(errs...)
}
