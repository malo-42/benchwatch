package explain

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/pprof/profile"

	"github.com/malo-42/benchwatch/internal/bench"
)

// Sample types read from pprof profiles.
const (
	SampleCPU    = "cpu"           // CPU time, in nanoseconds
	SampleAllocs = "alloc_objects" // number of allocated objects, like allocs/op
	SampleBytes  = "alloc_space"   // allocated bytes, like B/op
)

var (
	// ErrNoSampleType is returned when a sample type is unknown or missing
	// from the profile. It is wrapped with the type.
	ErrNoSampleType = errors.New("explain: sample type missing from the profile")
	// ErrEmptyProfile is returned when the values of the sample type add up
	// to 0.
	ErrEmptyProfile = errors.New("explain: empty profile")
)

// BenchPattern returns the -test.bench expression that selects exactly the
// benchmark name, as Result.Name writes it (without "Benchmark" or -N
// suffix). Each level separated by "/" is escaped with regexp.QuoteMeta and
// wrapped in ^ and $, and the first one gets the Benchmark prefix:
// "Encode/n=1.5" gives `^BenchmarkEncode$/^n=1\.5$`.
func BenchPattern(name string) string {
	levels := strings.Split(name, "/")
	for i, l := range levels {
		if i == 0 {
			l = "Benchmark" + l
		}
		levels[i] = "^" + regexp.QuoteMeta(l) + "$"
	}
	return strings.Join(levels, "/")
}

// RunProfile runs bin.Path in bin.Dir, with bench.Exec and the arguments,
// in this order: -test.run=^$ -test.bench=<BenchPattern(name)>
// -test.benchtime=<benchtime, "1s" if empty>, then for SampleCPU
// -test.cpuprofile=<out>, and for SampleAllocs or SampleBytes
// -test.memprofile=<out> -test.memprofilerate=1. Any other sampleType
// returns ErrNoSampleType wrapped. out must be an absolute path.
//
// RunProfile is Runner{Exec: bench.Exec}.RunProfile.
func RunProfile(ctx context.Context, bin bench.Binary, name, sampleType, benchtime, out string) error {
	return local.RunProfile(ctx, bin, name, sampleType, benchtime, out)
}

// RunProfile is the function RunProfile, with r.Exec running the binary.
func (r Runner) RunProfile(ctx context.Context, bin bench.Binary, name, sampleType, benchtime, out string) error {
	if !filepath.IsAbs(out) {
		return fmt.Errorf("explain: profile path %q is not absolute", out)
	}
	if benchtime == "" {
		benchtime = "1s"
	}
	args := []string{"-test.run=^$", "-test.bench=" + BenchPattern(name), "-test.benchtime=" + benchtime}
	switch sampleType {
	case SampleCPU:
		args = append(args, "-test.cpuprofile="+out)
	case SampleAllocs, SampleBytes:
		// Rate 1 records every allocation, but slows the CPU profile down:
		// each profile gets its own run.
		args = append(args, "-test.memprofile="+out, "-test.memprofilerate=1")
	default:
		return fmt.Errorf("%w: %s", ErrNoSampleType, sampleType)
	}
	_, err := r.Exec(ctx, bin.Dir, nil, bin.Path, args...)
	return err
}

// Share is the share of one function in a profile.
type Share struct {
	Func string  `json:"func"` // full name: strings.genSplit, testing.(*B).Loop
	Flat float64 `json:"flat"` // own share, between 0 and 1
	Cum  float64 `json:"cum"`  // cumulative share, between 0 and 1
}

// LoadProfile reads the profile path and returns one Share per function
// present, computed on the values of the type sampleType. The flat of a
// sample goes to the function of Line[0] of Location[0]; its cum goes, once
// per sample, to each function of each Line of each Location. Shares are
// divided by the sum of the values. Sort: Flat descending, then Func.
// Missing type: ErrNoSampleType wrapped. Zero sum: ErrEmptyProfile.
func LoadProfile(path, sampleType string) ([]Share, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	p, err := profile.Parse(f)
	if err != nil {
		return nil, fmt.Errorf("explain: %s: %w", filepath.Base(path), err)
	}

	idx := slices.IndexFunc(p.SampleType, func(vt *profile.ValueType) bool { return vt.Type == sampleType })
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoSampleType, sampleType)
	}

	flat := make(map[string]float64)
	cum := make(map[string]float64)
	var total float64
	for _, s := range p.Sample {
		v := float64(s.Value[idx])
		if v == 0 {
			continue
		}
		total += v
		seen := make(map[string]bool)
		for i, loc := range s.Location {
			for j, line := range loc.Line {
				if line.Function == nil {
					continue
				}
				name := line.Function.Name
				if i == 0 && j == 0 {
					flat[name] += v
				}
				if !seen[name] {
					seen[name] = true
					cum[name] += v
				}
			}
		}
	}
	if total == 0 {
		return nil, ErrEmptyProfile
	}

	shares := make([]Share, 0, len(cum))
	for name, c := range cum {
		shares = append(shares, Share{Func: name, Flat: flat[name] / total, Cum: c / total})
	}
	slices.SortFunc(shares, func(a, b Share) int {
		return cmp.Or(cmp.Compare(b.Flat, a.Flat), cmp.Compare(a.Func, b.Func))
	})
	return shares, nil
}

// ShareDelta is one function, on both sides.
type ShareDelta struct {
	Func     string  `json:"func"`      // full name
	BaseFlat float64 `json:"base_flat"` // own share in base
	HeadFlat float64 `json:"head_flat"` // own share in head
	BaseCum  float64 `json:"base_cum"`  // cumulative share in base
	HeadCum  float64 `json:"head_cum"`  // cumulative share in head
}

// Delta returns HeadFlat - BaseFlat.
func (d ShareDelta) Delta() float64 {
	return d.HeadFlat - d.BaseFlat
}

// DiffShares joins base and head by Func and returns the functions whose
// |Delta()| >= min, sorted by |Delta()| descending, then by Func.
func DiffShares(base, head []Share, min float64) []ShareDelta {
	byFunc := make(map[string]*ShareDelta)
	get := func(name string) *ShareDelta {
		d, ok := byFunc[name]
		if !ok {
			d = &ShareDelta{Func: name}
			byFunc[name] = d
		}
		return d
	}
	for _, s := range base {
		d := get(s.Func)
		d.BaseFlat, d.BaseCum = s.Flat, s.Cum
	}
	for _, s := range head {
		d := get(s.Func)
		d.HeadFlat, d.HeadCum = s.Flat, s.Cum
	}
	var out []ShareDelta
	for _, d := range byFunc {
		if math.Abs(d.Delta()) >= min {
			out = append(out, *d)
		}
	}
	slices.SortFunc(out, func(a, b ShareDelta) int {
		return cmp.Or(cmp.Compare(math.Abs(b.Delta()), math.Abs(a.Delta())), cmp.Compare(a.Func, b.Func))
	})
	return out
}
