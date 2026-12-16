package sandbox

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCPUCount(t *testing.T) {
	tests := []struct {
		cpuset string
		want   int
	}{
		{"0", 1},
		{"2-3", 2},
		{"0-3,6", 5},
		{"1,1", 1},
		{"0-3,2-5", 6},
		{"6,0-3", 5},
		{"0-7,1-2", 8},
		{"3-3", 1},
	}
	for _, tt := range tests {
		got, err := CPUCount(tt.cpuset)
		if err != nil || got != tt.want {
			t.Errorf("CPUCount(%q) = %d, %v; want %d, nil", tt.cpuset, got, err, tt.want)
		}
	}
}

func TestCPUCountInvalid(t *testing.T) {
	for _, cpuset := range []string{"", "a", "3-1", "-1", "1,", ",1", "1-", "0-3-5", "+1", " 1", "1 ", "70000"} {
		_, err := CPUCount(cpuset)
		if !errors.Is(err, ErrBadCPUSet) {
			t.Errorf("CPUCount(%q): err = %v, want ErrBadCPUSet", cpuset, err)
			continue
		}
		if !strings.Contains(err.Error(), `"`+cpuset+`"`) {
			t.Errorf("CPUCount(%q): %q does not quote the list", cpuset, err)
		}
	}
}

func TestGoEnv(t *testing.T) {
	online := []string{"GOMODCACHE=/c/mod", "GOCACHE=/c/build", "GOTOOLCHAIN=local"}
	if got := GoEnv("/c", true); !slices.Equal(got, online) {
		t.Errorf("GoEnv(/c, true) = %q, want %q", got, online)
	}
	offline := append(slices.Clone(online), "GOPROXY=off", "GOFLAGS=-mod=mod")
	if got := GoEnv("/c/", false); !slices.Equal(got, offline) {
		t.Errorf("GoEnv(/c/, false) = %q, want %q", got, offline)
	}
}

func TestExitError(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   string
	}{
		{"no stderr", "", "sandbox: command failed (code 4)"},
		{"blank stderr", " \n\t\n", "sandbox: command failed (code 4)"},
		{"one line", "oops\n", "sandbox: command failed (code 4): oops"},
		{"spaces around", "\n  oops  \r\n\n", "sandbox: command failed (code 4): oops"},
		{"last five lines", "1\n2\n\n3\n4\n5\n\n6\n7\n", "sandbox: command failed (code 4): 3\n4\n5\n6\n7"},
		{"indentation kept", "# pkg\n./a.go:3:2: undefined: x\n\tnote\n", "sandbox: command failed (code 4): # pkg\n./a.go:3:2: undefined: x\n\tnote"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var err error = &ExitError{Code: 4, Stderr: []byte(tt.stderr)}
			if got := err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
			if !errors.Is(err, ErrExit) {
				t.Error("errors.Is(err, ErrExit) = false")
			}
			var exit *ExitError
			if !errors.As(err, &exit) || exit.Code != 4 {
				t.Errorf("errors.As gives %v", exit)
			}
		})
	}
}

func TestNewRejectsSpec(t *testing.T) {
	// Checked before any connection: these tests do not need Docker.
	_, err := New(t.Context(), Spec{Limits: Limits{CPUSet: "3-1"}})
	if !errors.Is(err, ErrBadCPUSet) {
		t.Errorf("New with CPUSet 3-1: err = %v, want ErrBadCPUSet", err)
	}
	_, err = New(t.Context(), Spec{Mounts: []string{"relative/dir"}})
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("New with a relative mount: err = %v, want a path error", err)
	}
	_, err = New(t.Context(), Spec{User: "nobody"})
	if !errors.Is(err, ErrBadUser) {
		t.Errorf("New with the user nobody: err = %v, want ErrBadUser", err)
	}
}

func TestParseUser(t *testing.T) {
	for _, tt := range []struct {
		user     string
		uid, gid int
		ok       bool
	}{
		{"65532:65532", 65532, 65532, true},
		{"1000:0", 1000, 0, true},
		{"0:0", 0, 0, true},
		{"2147483647:1", 2147483647, 1, true},
		{"2147483648:1", 0, 0, false},
		{"1000", 0, 0, false},
		{"1000:", 0, 0, false},
		{":1000", 0, 0, false},
		{"-1:1000", 0, 0, false},
		{"+1:1000", 0, 0, false},
		{"nobody:nogroup", 0, 0, false},
		{"1000:1000:1000", 0, 0, false},
		{"", 0, 0, false},
	} {
		uid, gid, err := ParseUser(tt.user)
		if tt.ok && (err != nil || uid != tt.uid || gid != tt.gid) {
			t.Errorf("ParseUser(%q) = %d, %d, %v; want %d, %d", tt.user, uid, gid, err, tt.uid, tt.gid)
		}
		if !tt.ok && !errors.Is(err, ErrBadUser) {
			t.Errorf("ParseUser(%q) = %d, %d, %v; want ErrBadUser", tt.user, uid, gid, err)
		}
	}
}

func TestPing(t *testing.T) {
	if testing.Short() {
		t.Skip("Docker test skipped with -short")
	}
	err := Ping(t.Context())
	if errors.Is(err, ErrUnavailable) {
		t.Skipf("Docker test skipped: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/docker.sock")
	if err := Ping(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ping without a daemon = %v, want ErrUnavailable", err)
	}
}
