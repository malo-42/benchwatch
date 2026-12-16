package web

import (
	"io/fs"
	"regexp"
	"testing"
)

func TestDist(t *testing.T) {
	d := Dist()
	index, err := fs.ReadFile(d, "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}

	// Every file index.html loads must be there: a stale dist/ would serve
	// a blank page.
	refs := regexp.MustCompile(`(?:src|href)="/([^"]+)"`).FindAllSubmatch(index, -1)
	if len(refs) < 3 {
		t.Fatalf("index.html loads %d files, want the script, the style sheet and the icon", len(refs))
	}
	for _, m := range refs {
		if _, err := fs.Stat(d, string(m[1])); err != nil {
			t.Errorf("index.html loads /%s: %v", m[1], err)
		}
	}

	// The Content-Security-Policy of the API forbids inline scripts and styles.
	if loc := regexp.MustCompile(`<script(?:\s[^>]*)?>\s*[^<\s]|<style|\sstyle=`).FindIndex(index); loc != nil {
		t.Errorf("index.html has inline code at %d: %q", loc[0], index[loc[0]:min(loc[1]+40, len(index))])
	}
}
