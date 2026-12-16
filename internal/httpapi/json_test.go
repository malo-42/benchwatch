package httpapi

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

func TestDecodeJSON(t *testing.T) {
	type body struct {
		N int    `json:"n"`
		S string `json:"s"`
	}
	decode := func(contentType, payload string) error {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(payload))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		var b body
		return decodeJSON(httptest.NewRecorder(), r, &b)
	}
	if err := decode("application/json; charset=utf-8", `{"n": 1, "s": "x"}`); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		contentType, payload string
		status               int
		field, message       string
	}{
		{"", `{}`, http.StatusUnsupportedMediaType, "", ""},
		{"text/plain", `{}`, http.StatusUnsupportedMediaType, "", ""},
		{"application/json", `{"n": 1`, http.StatusBadRequest, "", ""},
		{"application/json", `{} {}`, http.StatusBadRequest, "", ""},
		{"application/json", `[1]`, http.StatusBadRequest, "", "must be a JSON object"},
		{"application/json", `{"x": 1}`, http.StatusUnprocessableEntity, "x", "unknown field"},
		{"application/json", `{"n": "1"}`, http.StatusUnprocessableEntity, "n", "must be a JSON number"},
		{"application/json", `{"s": 2}`, http.StatusUnprocessableEntity, "s", "must be a JSON string"},
		{"application/json", `{"s": "` + strings.Repeat("a", maxBody) + `"}`, http.StatusRequestEntityTooLarge, "", ""},
	}
	for _, tt := range tests {
		err := decode(tt.contentType, tt.payload)
		e, _ := apiError(err)
		if e.Status != tt.status {
			t.Errorf("%s %.40q: status %d, want %d (%v)", tt.contentType, tt.payload, e.Status, tt.status, err)
			continue
		}
		if tt.field != "" && (len(e.Details) != 1 || e.Details[0].Field != tt.field || e.Details[0].Message != tt.message) {
			t.Errorf("%.40q: details %+v", tt.payload, e.Details)
		}
		if tt.field == "" && tt.message != "" && !strings.Contains(e.Message, tt.message) {
			t.Errorf("%.40q: message %q", tt.payload, e.Message)
		}
	}
}

func TestCursor(t *testing.T) {
	want := historyCursor{FinishedAt: time.Date(2026, 12, 16, 9, 30, 0, 123456000, time.UTC), RunID: 42}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/?cursor="+encodeCursor(want), nil)
	var got historyCursor
	if ok, err := decodeCursor(r, &got); !ok || err != nil || !got.FinishedAt.Equal(want.FinishedAt) || got.RunID != 42 {
		t.Errorf("round trip: %+v %v %v", got, ok, err)
	}
	if ok, err := decodeCursor(httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), &got); ok || err != nil {
		t.Errorf("no cursor: %v %v", ok, err)
	}
	for _, bad := range []string{"@@@", "bm90IGpzb24", encodeCursor(map[string]int{"z": 1})} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.URL.RawQuery = "cursor=" + bad
		if _, err := decodeCursor(r, &got); err == nil {
			t.Errorf("cursor %q accepted", bad)
		} else if e, _ := apiError(err); e.Status != http.StatusBadRequest {
			t.Errorf("cursor %q: %v", bad, err)
		}
	}
}

func TestPageSize(t *testing.T) {
	for q, want := range map[string]int{"": 30, "limit=1": 1, "limit=100": 100} {
		if n, err := pageSize(httptest.NewRequestWithContext(t.Context(), "GET", "/?"+q, nil), 30, 100); n != want || err != nil {
			t.Errorf("%q: %d %v", q, n, err)
		}
	}
	for _, q := range []string{"limit=0", "limit=101", "limit=x", "limit=-1"} {
		if _, err := pageSize(httptest.NewRequestWithContext(t.Context(), "GET", "/?"+q, nil), 30, 100); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
}

func TestPaginate(t *testing.T) {
	id := func(i int) int { return i }
	key := func(i int) any { return i }
	if p := paginate([]int{1, 2, 3}, 2, id, key); !slices.Equal(p.Items, []int{1, 2}) || p.NextCursor == nil || *p.NextCursor != encodeCursor(2) {
		t.Errorf("full page: %+v", p)
	}
	if p := paginate([]int{1, 2}, 2, id, key); len(p.Items) != 2 || p.NextCursor != nil {
		t.Errorf("last page: %+v", p)
	}
	b, _ := json.Marshal(paginate([]int(nil), 2, id, key))
	if string(b) != `{"items":[],"next_cursor":null}` {
		t.Errorf("empty page: %s", b)
	}
}

// settingNames must follow the JSON names of store.Settings.
func TestSettingNames(t *testing.T) {
	b, _ := json.Marshal(store.Settings{Threshold: 1, Alpha: 0.1, Count: 4, Bench: "x", Packages: "./..."})
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range m {
		names = append(names, k)
	}
	slices.Sort(names)
	if want := slices.Sorted(slices.Values(settingNames)); !slices.Equal(names, want) {
		t.Errorf("store.Settings has %v, settingNames %v", names, want)
	}
}
