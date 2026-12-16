package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

const testIndex = `<!doctype html><script type="module" src="/assets/app-1a2b.js"></script>`

func webFiles() fstest.MapFS {
	return fstest.MapFS{
		"index.html":         {Data: []byte(testIndex)},
		"favicon.svg":        {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"assets/app-1a2b.js": {Data: []byte(`console.log("benchwatch")`)},
	}
}

func webHandler(files fstest.MapFS) (http.Handler, *syncBuffer) {
	cfg := testConfig()
	if files != nil {
		cfg.Web = files
	}
	log, logs := testLogger()
	return New(nil, cfg, log).Handler(), logs
}

func TestWeb(t *testing.T) {
	h, _ := webHandler(webFiles())
	tests := []struct {
		name, target string
		body, typ    string
		cache        string
	}{
		{"home", "/", testIndex, "text/html; charset=utf-8", "no-cache"},
		{"a page of the dashboard", "/runs/12", testIndex, "text/html; charset=utf-8", "no-cache"},
		{"a benchmark with a slash", "/repos/3/benchmarks/Encode%2Fjson-8?package=example.com%2Fcodec", testIndex, "text/html; charset=utf-8", "no-cache"},
		{"an unknown page", "/nope/nothing", testIndex, "text/html; charset=utf-8", "no-cache"},
		{"index.html itself", "/index.html", testIndex, "text/html; charset=utf-8", "no-cache"},
		{"an asset", "/assets/app-1a2b.js", `console.log("benchwatch")`, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"},
		{"the icon", "/favicon.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "image/svg+xml", "no-cache"},
		{"a path to clean", "/assets/../favicon.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "image/svg+xml", "no-cache"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(t, h, "GET", tt.target, nil)
			if w.Code != http.StatusOK || w.Body.String() != tt.body {
				t.Fatalf("status %d, body %q", w.Code, w.Body)
			}
			hdr := w.Header()
			if got := hdr.Get("Content-Type"); got != tt.typ {
				t.Errorf("Content-Type %q, want %q", got, tt.typ)
			}
			if got := hdr.Get("Cache-Control"); got != tt.cache {
				t.Errorf("Cache-Control %q, want %q", got, tt.cache)
			}
			if csp := hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
				t.Errorf("Content-Security-Policy %q", csp)
			}
			if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Referrer-Policy") != "same-origin" {
				t.Errorf("security headers %v", hdr)
			}
			if hdr.Get("X-Request-ID") == "" {
				t.Error("no X-Request-ID: the middlewares were skipped")
			}
		})
	}
}

func TestWebCaching(t *testing.T) {
	h, _ := webHandler(webFiles())
	w := do(t, h, "GET", "/runs/1", nil)
	etag := w.Header().Get("ETag")
	if len(etag) < 10 || etag[0] != '"' {
		t.Fatalf("ETag %q", etag)
	}
	if other := do(t, h, "GET", "/", nil).Header().Get("ETag"); other != etag {
		t.Errorf("index.html has two ETags: %q and %q", etag, other)
	}
	if w := do(t, h, "GET", "/", nil, "If-None-Match", etag); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("revalidation: status %d, %d bytes", w.Code, w.Body.Len())
	}
	if w := do(t, h, "GET", "/", nil, "If-None-Match", `"stale"`); w.Code != http.StatusOK {
		t.Errorf("stale ETag: status %d", w.Code)
	}
	if w := do(t, h, "HEAD", "/repos/1", nil); w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "72" {
		t.Errorf("HEAD: status %d, %d bytes, Content-Length %q", w.Code, w.Body.Len(), w.Header().Get("Content-Length"))
	}
}

// The API keeps its JSON errors: a typo in a URL of the API must not get
// a page of the dashboard with the status 200.
func TestWebLeavesTheAPIAlone(t *testing.T) {
	h, _ := webHandler(webFiles())
	for _, target := range []string{"/api", "/api/nope", "/api/runs/1/nope", "/auth", "/auth/nope", "/webhooks/gitlab"} {
		errorOf(t, do(t, h, "GET", target, nil), http.StatusNotFound, CodeNotFound)
	}
	errorOf(t, do(t, h, "GET", "/assets/missing.js", nil), http.StatusNotFound, CodeNotFound)
	errorOf(t, do(t, h, "POST", "/runs/1", nil), http.StatusNotFound, CodeNotFound)
	errorOf(t, do(t, h, "DELETE", "/", nil), http.StatusNotFound, CodeNotFound)
	if w := do(t, h, "GET", "/healthz", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok"`) {
		t.Errorf("healthz: %d %s", w.Code, w.Body)
	}

	// Without a dashboard, every unknown path is a JSON 404.
	none, _ := webHandler(nil)
	errorOf(t, do(t, none, "GET", "/", nil), http.StatusNotFound, CodeNotFound)
	errorOf(t, do(t, none, "GET", "/runs/1", nil), http.StatusNotFound, CodeNotFound)
}

func TestWebWithoutIndex(t *testing.T) {
	files := webFiles()
	delete(files, "index.html")
	h, logs := webHandler(files)
	errorOf(t, do(t, h, "GET", "/runs/1", nil), http.StatusInternalServerError, CodeInternal)
	if !strings.Contains(logs.String(), "index.html") {
		t.Errorf("the missing index.html is not logged:\n%s", logs)
	}
}
