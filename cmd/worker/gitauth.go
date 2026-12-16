package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

// appGitEnv returns a Measurer.GitEnv that lets git fetch a repository
// with a token of the App: limited to that repository, read-only, valid
// for one hour. The token goes in an HTTP header that git reads from
// GIT_CONFIG_* variables, so that it appears in no command line, no file
// of the job and no error message. webURL is the site of GitHub: the
// header is only sent there.
func appGitEnv(app *github.App, webURL string) func(context.Context, store.Repository) ([]string, error) {
	return func(ctx context.Context, repo store.Repository) ([]string, error) {
		tok, err := app.InstallationToken(ctx, repo.InstallationID, github.TokenOptions{
			RepositoryIDs: []int64{repo.GitHubID},
			Permissions:   map[string]string{"contents": "read"},
		})
		if apiErr, ok := errors.AsType[*github.APIError](err); ok && apiErr.Status >= 400 && apiErr.Status < 500 {
			// The installation is gone, or the App cannot read the code:
			// asking again will not help.
			return nil, queue.Permanent(fmt.Errorf("no token to fetch the repository: %w", err))
		}
		if err != nil {
			return nil, err
		}
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok.Token))
		return []string{
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http." + webURL + "/.extraheader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic " + basic,
		}, nil
	}
}
