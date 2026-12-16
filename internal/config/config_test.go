package config

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadWorkerDefaults(t *testing.T) {
	w, err := LoadWorker(env(map[string]string{"DATABASE_URL": "postgres://db/bw"}))
	if err != nil {
		t.Fatal(err)
	}
	if w.Workers != 1 || w.Image != "golang:1.27.4" || w.MemoryMB != 2048 || w.Pids != 512 ||
		w.Timeout != 30*time.Minute || w.Grace != 30*time.Second || w.LogLevel != slog.LevelInfo || w.LogFormat != "text" {
		t.Errorf("defaults = %+v", w)
	}
	if got := w.RepoURL("malo-42", "benchwatch"); got != "https://github.com/malo-42/benchwatch.git" {
		t.Errorf("RepoURL = %q", got)
	}
	if w.ID == "" || !strings.HasSuffix(w.WorkDir, "benchwatch-work") || !strings.HasSuffix(w.CacheDir, "benchwatch") {
		t.Errorf("ID %q, WorkDir %q, CacheDir %q", w.ID, w.WorkDir, w.CacheDir)
	}
}

func TestLoadWorkerValues(t *testing.T) {
	w, err := LoadWorker(env(map[string]string{
		"DATABASE_URL": "postgres://db/bw", "BENCHWATCH_WORKER_ID": "bench-1", "BENCHWATCH_WORKERS": "2",
		"BENCHWATCH_WORK_DIR": "/srv/work/", "BENCHWATCH_SANDBOX_CPUSET": "2-3", "BENCHWATCH_JOB_TIMEOUT": "1h",
		"BENCHWATCH_LOG_LEVEL": "debug", "BENCHWATCH_LOG_FORMAT": "json",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != "bench-1" || w.Workers != 2 || w.WorkDir != "/srv/work" || w.CPUSet != "2-3" ||
		w.Timeout != time.Hour || w.LogLevel != slog.LevelDebug || w.LogFormat != "json" {
		t.Errorf("values = %+v", w)
	}
}

func TestLoadWorkerInvalid(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"BENCHWATCH_WORKERS": "0", "BENCHWATCH_WORK_DIR": "work", "BENCHWATCH_JOB_TIMEOUT": "soon",
		"BENCHWATCH_SANDBOX_MEMORY_MB": "lots", "BENCHWATCH_LOG_LEVEL": "loud", "BENCHWATCH_LOG_FORMAT": "xml",
		"BENCHWATCH_GIT_URL": "https://example.com/repo.git",
	}))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	for _, name := range []string{"DATABASE_URL", "BENCHWATCH_WORKERS", "BENCHWATCH_WORK_DIR", "BENCHWATCH_JOB_TIMEOUT",
		"BENCHWATCH_SANDBOX_MEMORY_MB", "BENCHWATCH_LOG_LEVEL", "BENCHWATCH_LOG_FORMAT", "BENCHWATCH_GIT_URL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not report %s:\n%v", name, err)
		}
	}
}
