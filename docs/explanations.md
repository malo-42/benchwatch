# Explanations and guards

A table that says `+45%` leaves the developer alone with the diff. `bw compare` adds, for each regression, a few probable causes with their evidence, and refuses to compare what is not comparable.

## Probable causes

For each row with the verdict `regression`, and unless `-why=false` is given:

1. the compiler decisions of the package are collected in both versions (`CompilerLog` in a fresh directory per call, then `ReadDecisions`) and compared with `DiffDecisions`, once per package;
2. the benchmark is profiled twice per version, once per benchmark function: CPU time, then allocated objects (`RunProfile`, `LoadProfile`), and the shares are compared with `DiffShares`. When `-benchtime` is not set, profiled runs last `1s`, so that a CPU profile holds enough samples;
3. `explain.Explain` crosses both signals for the unit of the row. The CPU profile is used for `ns/op`, the allocation profile for `B/op` and `allocs/op`.

| Cause | Kept when | Detail | Score |
| --- | --- | --- | --- |
| `compiler` | a decision was added: an escape (any unit) or a `noinline` (only for `ns/op`), in a function that weighs at least 5% of the head profile | `Total: l.Qte escapes to heap`, `Total is no longer inlined (…)` | the weight |
| `profile` | the cumulative share of a function rose by at least 5 points, and it is not machinery (`runtime.`, `internal/`, `testing.`, `Benchmark…`) | `36% in strings.genSplit (20% before)` | the rise |

The weight of a decision is the largest cumulative share, in the head profile, of its function or of one of its closures (`Total.func1`). Profile names are matched with `ProfileKey`, which removes pointer receivers and type arguments: `example.com/p.(*Soldes).Appliquer` becomes `example.com/p.Soldes.Appliquer`.

Causes are sorted by score, then kind, then function, and at most three are shown. A new allocation in a function that weighs a lot in the profile is a probable cause; the report always says "probable" and shows the line or the shares it relies on.

## Guards

Before compiling anything, `bw compare` compares the sources of each common package in the module directory of both versions:

| Rule | Condition | Consequence |
| --- | --- | --- |
| 1 | a `Benchmark…` function changed (`ChangedFuncs` on the test files), or the `testdata` directory differs (`SameTree`) | the rows of that benchmark, or of every benchmark of the package for `testdata`, get the verdict `modified`; something to measure |
| 2 | a changed function (outside tests) is reached by a benchmark of head (`Reach`), or a `type`, `var` or `const` block changed (`decl:` names) | something to measure |
| 3 | a changed function is reached by no benchmark | listed as uncovered: `panier.Export` |
| 4 | the rest of the module differs (`SameOutside`: `go.mod`, `go.sum` and non-test `.go` files outside the compared packages, `testdata` and `.`/`_` directories ignored) | something to measure, because a change elsewhere can influence everything |

Without rule 1, 2 or 4, the report is "Nothing to measure": nothing is compiled, no benchmark runs, and the exit code is `0`.

### The call graph

`explain.Reach` loads the package and its tests with [`golang.org/x/tools/go/packages`](https://pkg.go.dev/golang.org/x/tools/go/packages) (`LoadSyntax`, `Tests: true`), builds its SSA form with `ssautil.Packages`, then the call graph with [Class Hierarchy Analysis](https://pkg.go.dev/golang.org/x/tools/go/callgraph/cha). From each `Benchmark…` function of the package or of its external test package, a breadth-first walk follows calls but does not expand functions of other packages, so `testing` does not lead everywhere.

Closures are named after the function that contains them, generic instances after their generic function, and methods are prefixed by their receiver type: the names match `explain.Funcs`.

CHA is conservative: for a call through an interface, it links every method with the same name and signature. It may see too many calls, rarely too few, and it does not see calls made through reflection. The uncovered list is therefore an approximation, and the report says so. If the call graph cannot be built, `bw` logs why and measures anyway.

## Pull requests

`bw compare pr:123` fetches the pull request from `origin`:

```sh
git fetch --no-tags origin +refs/pull/123/head:refs/bw/pr/123
```

then compares `origin/HEAD...refs/bw/pr/123`: the merge base of the default branch and the pull request, with its latest commit, like the "Files changed" tab of GitHub. `origin/HEAD` is created by `git clone`; if it is missing, run `git remote set-head origin --auto`.
