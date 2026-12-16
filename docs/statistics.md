# Statistics

benchwatch never reports a regression from a single run or from averages. This page explains what `internal/stats` computes. The decision itself is recorded in [ADR 0002](adr/0002-mann-whitney.md).

## Summarizing a series

Each series (one benchmark, one version, at most 20 runs) is summarized by:

- its **median**, which an outlier moves by at most one position;
- an exact **confidence interval of the median**, computed from the binomial distribution: each measurement has one chance in two of being below the true median, so the number of measurements below it follows `C(n, k) / 2^n`. The interval grows from the middle ranks, adding the largest neighbouring probability, until it reaches the requested level (95% by default). This is the method used by `benchstat`.

The interval is displayed like `benchstat` does, as its width relative to the median: `± 2%`. An unbounded interval (too few runs) is shown as `∞`.

## Comparing two series

Two series are compared with a two-sided **Mann-Whitney U test**:

1. Both series are merged and ranked; equal values get their average rank.
2. `U` counts, over every pair (one value from each series), how often one side wins, with half a point per tie.
3. The p-value is the exact probability of a `U` at least as extreme if both series came from the same distribution. It is computed by dynamic programming over groups of tied values, so ties (very common for `allocs/op`) are handled exactly.

A difference is **significant** when `p <= alpha` (0.05 by default). The reported change is always the difference of the **medians**.

## Output format

| Situation | Shown as |
| --- | --- |
| Not significant | `~` |
| Significant | `+17.99%` or `-3.10%` |
| Equal medians | `0.00%` |
| Base median is zero | `?` |

followed by `(p=0.446 n=10)`, or `n=10+12` when the series have different sizes.

## Parity with benchstat

`internal/bench/parity_test.go` runs `bench.Parse`, `bench.Samples` and `stats.Compare` on the test files shipped with `benchstat` (`golang.org/x/perf/cmd/benchstat/testdata`) and checks that intervals, deltas and p-values are identical to its output.
