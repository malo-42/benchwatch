// Package config reads the configuration of the API and the worker from
// environment variables, and checks it once at startup: a binary with a bad
// configuration stops at once with every problem listed, instead of failing
// later in the middle of a job.
package config
