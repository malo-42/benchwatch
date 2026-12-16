package sandbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// CPUCount returns the number of distinct CPUs of a list in the format of
// --cpuset-cpus: numbers >= 0 or ranges "a-b" with a <= b, separated by
// commas. "0-3,6" gives 5, "1,1" gives 1. Any other form, the empty list
// included: ErrBadCPUSet, wrapped. CPU numbers go up to 65535, far above
// what Linux supports.
func CPUCount(cpuset string) (int, error) {
	bad := func() (int, error) {
		return 0, fmt.Errorf("%w: %q", ErrBadCPUSet, cpuset)
	}
	var ranges [][2]int
	for item := range strings.SplitSeq(cpuset, ",") {
		lo, hi, isRange := strings.Cut(item, "-")
		a, err := cpuNumber(lo)
		if err != nil {
			return bad()
		}
		b := a
		if isRange {
			if b, err = cpuNumber(hi); err != nil || b < a {
				return bad()
			}
		}
		ranges = append(ranges, [2]int{a, b})
	}

	// Count the union of the ranges: sorted by start, each range only adds
	// the CPUs after the highest one seen so far.
	slices.SortFunc(ranges, func(x, y [2]int) int { return x[0] - y[0] })
	count, last := 0, -1
	for _, r := range ranges {
		if r[1] <= last {
			continue
		}
		count += r[1] - max(r[0], last+1) + 1
		last = r[1]
	}
	return count, nil
}

// cpuNumber parses one CPU number: decimal digits only, no sign, no spaces.
func cpuNumber(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	return int(n), err
}

// GoEnv returns, in this order, GOMODCACHE=<cache>/mod,
// GOCACHE=<cache>/build and GOTOOLCHAIN=local; if online is false, followed
// by GOPROXY=off and GOFLAGS=-mod=mod. Paths are built with filepath.Join.
func GoEnv(cache string, online bool) []string {
	env := []string{
		"GOMODCACHE=" + filepath.Join(cache, "mod"),
		"GOCACHE=" + filepath.Join(cache, "build"),
		"GOTOOLCHAIN=local",
	}
	if !online {
		env = append(env, "GOPROXY=off", "GOFLAGS=-mod=mod")
	}
	return env
}

// ErrBadUser is returned by ParseUser for a user that is not uid:gid. It
// wraps the user.
var ErrBadUser = errors.New("sandbox: invalid user")

// ParseUser parses the user of Spec.User, "uid:gid" with two numbers
// between 0 and 2^31-1, like "65532:65532". Any other form: ErrBadUser,
// wrapped.
func ParseUser(user string) (uid, gid int, err error) {
	u, g, ok := strings.Cut(user, ":")
	id := func(s string) (int, bool) {
		if s == "" || strings.TrimLeft(s, "0123456789") != "" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 32)
		return int(n), err == nil
	}
	uid, uok := id(u)
	gid, gok := id(g)
	if !ok || !uok || !gok {
		return 0, 0, fmt.Errorf("%w: %q is not uid:gid", ErrBadUser, user)
	}
	return uid, gid, nil
}
