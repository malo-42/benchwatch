# Profiles

Compiler decisions only cover the code of the module. When the extra work happens in a dependency or the standard library (for example `strings.SplitN` allocating where `strings.Cut` did not), profiles show it. `internal/explain` profiles one benchmark in each version and compares where the time and the allocations go; `bw profile` prints the result.

## Taking a profile

The benchmark is compiled once per version (`bench.Compile`) and run once per profile type:

| Sample type | Flags | Measures |
| --- | --- | --- |
| `cpu` | `-test.cpuprofile=<abs path>` | CPU time |
| `alloc_objects` | `-test.memprofile=<abs path> -test.memprofilerate=1` | allocated objects, like `allocs/op` |
| `alloc_space` | same | allocated bytes, like `B/op` |

- A CPU profile and a memory profile are never taken in the same run: recording every allocation (`memprofilerate=1`) slows the program down and would pollute the CPU profile.
- The benchmark is selected exactly with `explain.BenchPattern`: `Encode/n=1.5` becomes `^BenchmarkEncode$/^n=1\.5$`, so `Parse` does not also match `ParseKV`.
- Output paths are absolute, because the test binary runs in the package directory.

## Flat and cum

A profile is a collection of sampled stacks. For each function, `LoadProfile` computes:

- **flat**: the share of samples where the function itself was running (the leaf of the stack, `Line[0]` of `Location[0]`);
- **cum**: the share of samples where the function was anywhere in the stack, counted once per sample, so recursive functions never exceed 100%. Functions inlined into a location (several `Line`s) all get their cum.

Profiles are read with [`github.com/google/pprof/profile`](https://pkg.go.dev/github.com/google/pprof/profile), the first external dependency of the project.

## Comparing two profiles

Two runs never last the same time nor do the same number of iterations, so raw values are not comparable: `DiffShares` compares **shares**. A function missing on one side has a share of 0. Rows are sorted by the absolute change of flat share; `bw profile` hides changes under one point.

```console
$ bw profile -bench ParseKV
allocated objects · own share of each function
FUNCTION                BASE    HEAD    DELTA
strings.genSplit        33.3 %  71.4 %  +38.1 pts
example.com/kv.ParseKV  66.7 %  28.6 %  -38.1 pts
```

CPU profiles are noisy and mix your code with the runtime: small changes there mean little. The explanation engine crosses them with compiler decisions to keep what matters.
