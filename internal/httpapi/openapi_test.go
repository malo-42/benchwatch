package httpapi

import (
	"bytes"
	"encoding/json/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestOpenAPIRoutes checks that openapi.json documents every route, and
// only them.
func TestOpenAPIRoutes(t *testing.T) {
	var doc struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(openapi, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.1.0" {
		t.Errorf("openapi %q", doc.OpenAPI)
	}
	var documented, served []string
	for path, ops := range doc.Paths {
		for method := range ops {
			documented = append(documented, strings.ToUpper(method)+" "+path)
		}
	}
	log, _ := testLogger()
	for _, rt := range New(nil, testConfig(), log).routes() {
		served = append(served, rt.pattern())
	}
	slices.Sort(documented)
	slices.Sort(served)
	if !slices.Equal(documented, served) {
		t.Errorf("documented:\n%s\nserved:\n%s", strings.Join(documented, "\n"), strings.Join(served, "\n"))
	}
}

func TestServeOpenAPI(t *testing.T) {
	log, _ := testLogger()
	w := do(t, New(nil, testConfig(), log).Handler(), "GET", "/api/openapi.json", nil)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), openapi) || w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("%d %s", w.Code, w.Header())
	}
}
