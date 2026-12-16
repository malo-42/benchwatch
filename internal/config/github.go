package config

import (
	"crypto/rsa"
	"net/url"
	"os"
	"strings"

	"github.com/malo-42/benchwatch/internal/github"
)

// minSecretLen is the shortest webhook secret accepted.
const minSecretLen = 16

// GitHub configures the GitHub App. Without a client ID, benchwatch runs
// without GitHub: no webhooks, no sign-in, nothing published.
type GitHub struct {
	APIURL        string          // BENCHWATCH_GITHUB_API_URL: the REST API; default https://api.github.com
	WebURL        string          // BENCHWATCH_GITHUB_URL: the site where users sign in; default https://github.com
	ClientID      string          // BENCHWATCH_GITHUB_CLIENT_ID: the client ID of the App (Iv23…)
	ClientSecret  string          // BENCHWATCH_GITHUB_CLIENT_SECRET: a client secret of the App; API only
	WebhookSecret string          // BENCHWATCH_GITHUB_WEBHOOK_SECRET: the secret of the webhook, 16 characters or more; API only
	PrivateKey    *rsa.PrivateKey // BENCHWATCH_GITHUB_PRIVATE_KEY (the PEM) or BENCHWATCH_GITHUB_PRIVATE_KEY_FILE (its path); worker only
}

// Enabled reports whether a GitHub App is configured.
func (g GitHub) Enabled() bool {
	return g.ClientID != ""
}

// github reads the settings that the API (api true) or the worker needs:
// none of them, or all of them.
func (r *reader) github(api bool) GitHub {
	g := GitHub{
		APIURL:   strings.TrimSuffix(r.str("BENCHWATCH_GITHUB_API_URL", github.DefaultBaseURL), "/"),
		WebURL:   strings.TrimSuffix(r.str("BENCHWATCH_GITHUB_URL", github.DefaultWebURL), "/"),
		ClientID: r.str("BENCHWATCH_GITHUB_CLIENT_ID", ""),
	}
	for name, v := range map[string]string{"BENCHWATCH_GITHUB_API_URL": g.APIURL, "BENCHWATCH_GITHUB_URL": g.WebURL} {
		if u, err := url.Parse(v); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			r.bad(name, "must be an http(s) URL, not %q", v)
		}
	}
	if api {
		g.ClientSecret = r.str("BENCHWATCH_GITHUB_CLIENT_SECRET", "")
		g.WebhookSecret = r.str("BENCHWATCH_GITHUB_WEBHOOK_SECRET", "")
		for _, v := range []struct{ name, value string }{
			{"BENCHWATCH_GITHUB_CLIENT_SECRET", g.ClientSecret},
			{"BENCHWATCH_GITHUB_WEBHOOK_SECRET", g.WebhookSecret},
		} {
			switch {
			case g.ClientID != "" && v.value == "":
				r.bad(v.name, "is required with BENCHWATCH_GITHUB_CLIENT_ID")
			case g.ClientID == "" && v.value != "":
				r.bad("BENCHWATCH_GITHUB_CLIENT_ID", "is required with %s", v.name)
			}
		}
		if g.WebhookSecret != "" && len(g.WebhookSecret) < minSecretLen {
			r.bad("BENCHWATCH_GITHUB_WEBHOOK_SECRET", "must have at least %d characters, like the output of openssl rand -hex 32", minSecretLen)
		}
	} else {
		key, set := r.privateKey()
		g.PrivateKey = key
		switch {
		case g.ClientID != "" && !set:
			r.bad("BENCHWATCH_GITHUB_PRIVATE_KEY", "or BENCHWATCH_GITHUB_PRIVATE_KEY_FILE is required with BENCHWATCH_GITHUB_CLIENT_ID")
		case g.ClientID == "" && set:
			r.bad("BENCHWATCH_GITHUB_CLIENT_ID", "is required with the private key")
		}
	}
	return g
}

// privateKey reads the private key of the App, from the PEM in
// BENCHWATCH_GITHUB_PRIVATE_KEY or from the file named by
// BENCHWATCH_GITHUB_PRIVATE_KEY_FILE. A PEM written on one line with \n
// between its lines, as some hosting services store it, is accepted. set
// reports whether one of the two variables is set.
func (r *reader) privateKey() (key *rsa.PrivateKey, set bool) {
	inline, file := r.getenv("BENCHWATCH_GITHUB_PRIVATE_KEY"), r.str("BENCHWATCH_GITHUB_PRIVATE_KEY_FILE", "")
	var data []byte
	name := "BENCHWATCH_GITHUB_PRIVATE_KEY"
	switch {
	case inline != "" && file != "":
		r.bad(name, "and BENCHWATCH_GITHUB_PRIVATE_KEY_FILE cannot be both set")
		return nil, true
	case inline != "":
		if !strings.Contains(inline, "\n") {
			inline = strings.ReplaceAll(inline, `\n`, "\n")
		}
		data = []byte(inline)
	case file != "":
		name = "BENCHWATCH_GITHUB_PRIVATE_KEY_FILE"
		var err error
		if data, err = os.ReadFile(file); err != nil {
			r.bad(name, "cannot be read: %v", err)
			return nil, true
		}
	default:
		return nil, false
	}
	key, err := github.ParsePrivateKey(data)
	if err != nil {
		r.bad(name, "is not the private key of a GitHub App (a PEM file): %v", err)
	}
	return key, true
}

// GitAuth reports whether the worker fetches repositories with a token of
// the App: the App is configured and BENCHWATCH_GIT_URL points at its
// GitHub. A token is never sent to another host.
func (w Worker) GitAuth() bool {
	return w.GitHub.Enabled() && strings.HasPrefix(w.GitURL, w.GitHub.WebURL+"/")
}
