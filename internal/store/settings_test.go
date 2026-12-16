package store

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSettingsResolved(t *testing.T) {
	got := Settings{}.Resolved()
	want := Settings{Threshold: 5, Alpha: 0.05, Count: 10, Packages: "./..."}
	if got != want {
		t.Errorf("Settings{}.Resolved() = %+v, want %+v", got, want)
	}
	custom := Settings{Threshold: 2, Alpha: 0.01, Count: 20, Bench: "Parse", Packages: "./internal/..."}
	if got := custom.Resolved(); got != custom {
		t.Errorf("Resolved() changed set fields: %+v", got)
	}
}

func TestSettingsValidate(t *testing.T) {
	valid := []Settings{{}, {Threshold: 100, Alpha: 0.5, Count: 4, Bench: "^Parse"}, {Count: 100}, {Packages: "./internal/..."}}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}

	err := Settings{Threshold: -1, Alpha: 0.6, Count: 3, Bench: "(", Packages: "-toolexec=sh"}.Validate()
	if !errors.Is(err, ErrBadSettings) {
		t.Fatalf("err = %v, want ErrBadSettings", err)
	}
	for _, field := range []string{"threshold -1", "alpha 0.6", "count 3", `bench "("`, `packages "-toolexec=sh"`} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("%q does not report %s", err, field)
		}
	}
	if err := (Settings{Count: 101}).Validate(); !errors.Is(err, ErrBadSettings) {
		t.Errorf("count 101: err = %v, want ErrBadSettings", err)
	}
	if err := (Settings{Packages: "./a ./b"}).Validate(); !errors.Is(err, ErrBadSettings) {
		t.Errorf("packages with a space: err = %v, want ErrBadSettings", err)
	}
}

func TestUnreachable(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	tests := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("syntax error"), false},
		{&pgconn.PgError{Code: "23505"}, false},
		{fmt.Errorf("query: %w", &pgconn.PgError{Code: "42P01"}), false},
		{fmt.Errorf("%w: down", ErrUnavailable), true},
		{fmt.Errorf("acquire: %w", refused), true},
		{io.ErrUnexpectedEOF, true},
	}
	for _, tt := range tests {
		if got := Unreachable(tt.err); got != tt.want {
			t.Errorf("Unreachable(%v) = %v", tt.err, got)
		}
	}
}
