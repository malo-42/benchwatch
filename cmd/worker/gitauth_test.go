package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

func TestAppGitEnv(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations/5150/access_tokens":
			data, _ := io.ReadAll(r.Body)
			body = string(data)
			w.WriteHeader(http.StatusCreated)
			_ = json.MarshalWrite(w, github.Token{Token: "ghs_repo", ExpiresAt: time.Now().Add(time.Hour)})
		case "/app/installations/404/access_tokens":
			http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
		default:
			http.Error(w, `{"message": "boom"}`, http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	app := &github.App{ClientID: "Iv23li", Key: key, BaseURL: srv.URL, HTTP: srv.Client()}
	gitEnv := appGitEnv(app, "https://github.com")

	env, err := gitEnv(t.Context(), store.Repository{GitHubID: 7, InstallationID: 5150})
	if err != nil {
		t.Fatal(err)
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs_repo"))
	want := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader", "GIT_CONFIG_VALUE_0=Authorization: Basic " + basic}
	if strings.Join(env, "\n") != strings.Join(want, "\n") {
		t.Errorf("env =\n%s", strings.Join(env, "\n"))
	}
	if body != `{"repository_ids":[7],"permissions":{"contents":"read"}}` {
		t.Errorf("token request = %s", body)
	}

	if _, err := gitEnv(t.Context(), store.Repository{GitHubID: 7, InstallationID: 404}); !errors.Is(err, queue.ErrPermanent) {
		t.Errorf("unknown installation: err = %v, want a permanent failure", err)
	}
	if _, err := gitEnv(t.Context(), store.Repository{GitHubID: 7, InstallationID: 1}); err == nil || errors.Is(err, queue.ErrPermanent) {
		t.Errorf("GitHub down: err = %v, want a temporary failure", err)
	}
}
