package store

import (
	"errors"
	"strings"
	"testing"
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
	valid := []Settings{{}, {Threshold: 100, Alpha: 0.5, Count: 4, Bench: "^Parse"}, {Count: 100}}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}

	err := Settings{Threshold: -1, Alpha: 0.6, Count: 3, Bench: "("}.Validate()
	if !errors.Is(err, ErrBadSettings) {
		t.Fatalf("err = %v, want ErrBadSettings", err)
	}
	for _, field := range []string{"threshold -1", "alpha 0.6", "count 3", `bench "("`} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("%q does not report %s", err, field)
		}
	}
	if err := (Settings{Count: 101}).Validate(); !errors.Is(err, ErrBadSettings) {
		t.Errorf("count 101: err = %v, want ErrBadSettings", err)
	}
}
