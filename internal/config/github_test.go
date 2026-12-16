package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPEM(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func TestGitHubDisabled(t *testing.T) {
	a, err := LoadAPI(env(map[string]string{"DATABASE_URL": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadWorker(env(map[string]string{"DATABASE_URL": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if a.GitHub.Enabled() || w.GitHub.Enabled() || w.GitAuth() {
		t.Errorf("GitHub enabled without a client ID: %+v %+v", a.GitHub, w.GitHub)
	}
	if a.GitHub.APIURL != "https://api.github.com" || a.GitHub.WebURL != "https://github.com" {
		t.Errorf("default URLs = %q, %q", a.GitHub.APIURL, a.GitHub.WebURL)
	}
}

func TestGitHubAPI(t *testing.T) {
	a, err := LoadAPI(env(map[string]string{
		"DATABASE_URL": "x", "BENCHWATCH_GITHUB_CLIENT_ID": "Iv23liTest", "BENCHWATCH_GITHUB_CLIENT_SECRET": "s3cret",
		"BENCHWATCH_GITHUB_WEBHOOK_SECRET": "0123456789abcdef", "BENCHWATCH_GITHUB_API_URL": "https://ghe.example.com/api/v3/",
		"BENCHWATCH_GITHUB_PRIVATE_KEY_FILE": "/does/not/matter/for/the/api",
	}))
	if err != nil {
		t.Fatal(err)
	}
	g := a.GitHub
	if !g.Enabled() || g.ClientSecret != "s3cret" || g.WebhookSecret != "0123456789abcdef" ||
		g.APIURL != "https://ghe.example.com/api/v3" || g.PrivateKey != nil {
		t.Errorf("GitHub = %+v", g)
	}
}

func TestGitHubAPIInvalid(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want []string
	}{
		{"client ID alone", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li"},
			[]string{"BENCHWATCH_GITHUB_CLIENT_SECRET is required", "BENCHWATCH_GITHUB_WEBHOOK_SECRET is required"}},
		{"secret alone", map[string]string{"BENCHWATCH_GITHUB_WEBHOOK_SECRET": "0123456789abcdef"},
			[]string{"BENCHWATCH_GITHUB_CLIENT_ID is required with BENCHWATCH_GITHUB_WEBHOOK_SECRET"}},
		{"short secret", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li", "BENCHWATCH_GITHUB_CLIENT_SECRET": "s",
			"BENCHWATCH_GITHUB_WEBHOOK_SECRET": "short"}, []string{"at least 16 characters"}},
		{"bad URL", map[string]string{"BENCHWATCH_GITHUB_URL": "github.com"}, []string{"BENCHWATCH_GITHUB_URL must be an http(s) URL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.env["DATABASE_URL"] = "x"
			_, err := LoadAPI(env(tc.env))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the error does not say %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestGitHubWorker(t *testing.T) {
	key, pemText := testPEM(t)
	file := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(file, []byte(pemText), 0o600); err != nil {
		t.Fatal(err)
	}
	oneLine := strings.ReplaceAll(strings.TrimSpace(pemText), "\n", `\n`)
	for name, vars := range map[string]map[string]string{
		"from a file":           {"BENCHWATCH_GITHUB_PRIVATE_KEY_FILE": file},
		"inline":                {"BENCHWATCH_GITHUB_PRIVATE_KEY": pemText},
		"inline, on one line":   {"BENCHWATCH_GITHUB_PRIVATE_KEY": oneLine},
		"with the API settings": {"BENCHWATCH_GITHUB_PRIVATE_KEY": pemText, "BENCHWATCH_GITHUB_WEBHOOK_SECRET": "ignored"},
	} {
		t.Run(name, func(t *testing.T) {
			vars["DATABASE_URL"] = "x"
			vars["BENCHWATCH_GITHUB_CLIENT_ID"] = "Iv23liTest"
			w, err := LoadWorker(env(vars))
			if err != nil {
				t.Fatal(err)
			}
			if !w.GitHub.Enabled() || !w.GitHub.PrivateKey.Equal(key) || w.GitHub.WebhookSecret != "" {
				t.Errorf("GitHub = %+v", w.GitHub)
			}
			if !w.GitAuth() {
				t.Error("GitAuth = false with the default git URL")
			}
		})
	}
}

func TestGitAuthOtherHost(t *testing.T) {
	_, pemText := testPEM(t)
	for url, want := range map[string]bool{
		"https://github.com/{owner}/{name}.git":          true,
		"https://github.com.evil.example/{owner}/{name}": false,
		"https://mirror.example/{owner}/{name}.git":      false,
		"/srv/git/{owner}/{name}.git":                    false,
	} {
		w, err := LoadWorker(env(map[string]string{
			"DATABASE_URL": "x", "BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li", "BENCHWATCH_GITHUB_PRIVATE_KEY": pemText,
			"BENCHWATCH_GIT_URL": url,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if w.GitAuth() != want {
			t.Errorf("GitAuth with %s = %v", url, !want)
		}
	}
}

func TestGitHubWorkerInvalid(t *testing.T) {
	_, pemText := testPEM(t)
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no key", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li"}, "BENCHWATCH_GITHUB_PRIVATE_KEY or BENCHWATCH_GITHUB_PRIVATE_KEY_FILE is required"},
		{"key alone", map[string]string{"BENCHWATCH_GITHUB_PRIVATE_KEY": pemText}, "BENCHWATCH_GITHUB_CLIENT_ID is required with the private key"},
		{"both keys", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li", "BENCHWATCH_GITHUB_PRIVATE_KEY": pemText,
			"BENCHWATCH_GITHUB_PRIVATE_KEY_FILE": "/k.pem"}, "cannot be both set"},
		{"missing file", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li", "BENCHWATCH_GITHUB_PRIVATE_KEY_FILE": "/does/not/exist.pem"},
			"BENCHWATCH_GITHUB_PRIVATE_KEY_FILE cannot be read"},
		{"not a key", map[string]string{"BENCHWATCH_GITHUB_CLIENT_ID": "Iv23li", "BENCHWATCH_GITHUB_PRIVATE_KEY": "ghp_notakey"},
			"is not the private key of a GitHub App"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.env["DATABASE_URL"] = "x"
			_, err := LoadWorker(env(tc.env))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
