# Running benchmarks

`internal/bench` drives the Go toolchain and the test binaries. Measurements are only trustworthy if every run is identical, and a benchmark from an unknown pull request must never be able to block benchwatch.

## Compile once, run many times

```
go list   ->  import path, directory, test files of the package
go test -c -o <abs path>/pkg.test <pkg>
<abs path>/pkg.test -test.run=^$ -test.bench=<regexp> -test.benchmem -test.count=<n> [-test.benchtime=…] [-test.cpu=<p>]
```

- `Compile` asks `go list` for the package first, so that a package without tests fails fast with `ErrNoTests` instead of an obscure compiler message.
- The output path is made absolute before calling `go`, because `go` resolves relative paths from the module directory, not from the caller's.
- `Run` starts the binary in the package directory, so benchmarks can read their `testdata/` files.
- With `Procs` set, both `-test.cpu` and `GOMAXPROCS` are fixed, so the runtime does not adapt to the machine load.

## Guaranteed timeouts

Every command follows the same rules:

| Rule | Why |
| --- | --- |
| Created with `exec.CommandContext` | Cancelling the context stops the command. |
| Own process group (`Setpgid`), killed with `SIGKILL` on cancellation | A test binary may start children; killing only the parent would leave them running and keep the output pipes open. |
| `WaitDelay` of `KillDelay` (2 s) | Waiting for the output is bounded even if a grandchild keeps a pipe open. |
| Errors are `*CmdError` | The command line, the last 4 KiB of output and the cause. If the context ended, the cause is `ctx.Err()`, so `errors.Is(err, context.DeadlineExceeded)` works. |

A whole run is limited to `RunOptions.Timeout` (10 minutes by default), on top of any deadline of the caller's context.

## Tests

`internal/bench/testdata/fixture` is a separate module (`example.com/fixture`) with a fast benchmark, one that hangs forever and one that fails. The integration tests compile it into `t.TempDir()` and check results, timeouts, cancellation and failures. They are skipped with `-short` or when `go` is not installed.
