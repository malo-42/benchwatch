# ADR 0002: Regressions are judged with Mann-Whitney and a 5% threshold

**Status:** accepted

## Context

The same benchmark can vary by 5 to 10% between two runs without any code change. Comparing two averages would report noise as regressions, and maintainers would quickly ignore the tool. Benchmark timings are also not normally distributed: they have outliers and long tails.

## Decision

Each benchmark is run at least 10 times per version, alternating base and head. The two series are compared with a two-sided Mann-Whitney U test, as `benchstat` does. A regression is reported only if it is both significant (p < 0.05) and larger than a configurable threshold, 5% by default. Reports always show the median, the spread and the p-value.

## Alternatives considered

- **Comparing means or a single run**: rejected. Too sensitive to noise and outliers.
- **Student's t-test**: rejected. It assumes normally distributed data, which benchmark timings are not.
- **A fixed threshold without a statistical test**: rejected. A +6% change with ±8% noise would be reported as certain.

## Consequences

- Results can be checked against `benchstat`, the official Go tool.
- Fewer false alarms, at the cost of needing at least 10 runs, so comparisons take longer.
- Small real regressions (under 5%) are not flagged by default; the threshold is configurable per repository.
