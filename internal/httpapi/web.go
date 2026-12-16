package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// webPolicy is the Content-Security-Policy of the dashboard: its code and
// its styles come from this site only, never inline, it talks to this API
// only, and no other site can frame it. Avatars come from GitHub.
const webPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; " +
	"img-src 'self' https://avatars.githubusercontent.com; connect-src 'self'; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// apiPath reports whether p belongs to the API rather than to the
// dashboard: an unknown path there gets a JSON error, not a page.
func apiPath(p string) bool {
	for _, prefix := range []string{"/api", "/auth", "/webhooks"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// serveWeb serves a file of the dashboard. The addresses of its pages
// (/repos/12, /runs/34…) are not files: they get index.html, and the
// dashboard shows the page itself. The files of assets/ have a hash in
// their names, so browsers may keep them forever; the others must be
// checked at each visit, which their ETag makes cheap.
func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	data, err := fs.ReadFile(s.cfg.Web, name)
	if err != nil {
		if strings.HasPrefix(name, "assets/") {
			writeError(w, r, s.log, notFound("no file %s", r.URL.Path))
			return
		}
		name = "index.html"
		if data, err = fs.ReadFile(s.cfg.Web, name); err != nil {
			writeError(w, r, s.log, fmt.Errorf("dashboard: %w", err)) // logged, 500
			return
		}
	}
	cache := "no-cache"
	if strings.HasPrefix(name, "assets/") {
		cache = "public, max-age=31536000, immutable"
	}

	sum := sha256.Sum256(data)
	h := w.Header()
	h.Set("Cache-Control", cache)
	h.Set("ETag", `"`+hex.EncodeToString(sum[:12])+`"`)
	h.Set("Content-Security-Policy", webPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
