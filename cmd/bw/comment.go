package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
)

// commentTimeout bounds all the API calls of bw comment.
const commentTimeout = 30 * time.Second

// runComment reads the -file option (required), the file and the GitHub
// Actions variables GITHUB_TOKEN, GITHUB_REPOSITORY, GITHUB_EVENT_PATH
// (required) and GITHUB_API_URL (optional), then calls UpsertComment and
// writes the HTMLURL obtained on stdout: code 0. Any error is written
// "bw: <error>" on stderr, code 2: "-file is required", "variable
// GITHUB_TOKEN is not set", "the event is not a pull request" (number
// missing or zero).
func runComment(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("comment", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: bw comment -file <report.md>")
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "Publishes a report as a comment on the current pull request, from GitHub Actions.")
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "Options:")
		fs.PrintDefaults()
	}
	file := fs.String("file", "", "Markdown file to publish (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	url, err := comment(ctx, *file)
	if code, failed := failure(ctx, err, stderr); failed {
		return code
	}
	_, _ = fmt.Fprintln(stdout, url)
	return 0
}

func comment(ctx context.Context, file string) (string, error) {
	if file == "" {
		return "", errors.New("-file is required")
	}
	env := make(map[string]string)
	for _, name := range []string{"GITHUB_TOKEN", "GITHUB_REPOSITORY", "GITHUB_EVENT_PATH"} {
		env[name] = os.Getenv(name)
		if env[name] == "" {
			return "", fmt.Errorf("variable %s is not set", name)
		}
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	event, err := os.ReadFile(env["GITHUB_EVENT_PATH"])
	if err != nil {
		return "", err
	}
	var ev struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(event, &ev); err != nil {
		return "", fmt.Errorf("event: %w", err)
	}
	if ev.Number <= 0 {
		return "", errors.New("the event is not a pull request")
	}

	ctx, cancel := context.WithTimeout(ctx, commentTimeout)
	defer cancel()
	c := &github.Client{BaseURL: os.Getenv("GITHUB_API_URL"), Token: env["GITHUB_TOKEN"]}
	posted, err := c.UpsertComment(ctx, env["GITHUB_REPOSITORY"], ev.Number, string(body))
	if err != nil {
		return "", err
	}
	return posted.HTMLURL, nil
}
