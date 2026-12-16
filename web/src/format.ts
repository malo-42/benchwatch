// Formatting of the numbers, dates and verdicts shown by the dashboard.

/** Units of the measurements, as go test prints them. */
export type Unit = "ns/op" | "B/op" | "allocs/op";

/** sig rounds v to 3 significant digits, without a useless exponent. */
function sig(v: number): string {
  if (v === 0) return "0";
  const digits = Math.max(0, 2 - Math.floor(Math.log10(Math.abs(v))));
  return v.toFixed(Math.min(digits, 6)).replace(/\.0+$|(\.\d*?)0+$/, "$1");
}

/** value formats a median in its unit: 1.23 µs, 4.5 KiB, 3 allocs. */
export function value(unit: string, v: number | null | undefined): string {
  if (v === null || v === undefined || Number.isNaN(v)) return "–";
  switch (unit) {
    case "ns/op": {
      const steps: [number, string][] = [[1e9, "s"], [1e6, "ms"], [1e3, "µs"]];
      for (const [div, name] of steps) {
        if (Math.abs(v) >= div) return `${sig(v / div)} ${name}`;
      }
      return `${sig(v)} ns`;
    }
    case "B/op": {
      const steps: [number, string][] = [[1 << 30, "GiB"], [1 << 20, "MiB"], [1 << 10, "KiB"]];
      for (const [div, name] of steps) {
        if (Math.abs(v) >= div) return `${sig(v / div)} ${name}`;
      }
      return `${sig(v)} B`;
    }
    case "allocs/op":
      return `${sig(v)} ${v === 1 ? "alloc" : "allocs"}`;
    default:
      return sig(v);
  }
}

/** delta formats a change of the median: +12.3 %, −4.0 %. */
export function delta(pct: number | null | undefined): string {
  if (pct === null || pct === undefined) return "–";
  const sign = pct > 0 ? "+" : pct < 0 ? "−" : "";
  return `${sign}${Math.abs(pct).toFixed(1)} %`;
}

/** pValue formats a p-value like benchstat: p=0.002, p<0.001. */
export function pValue(p: number | null | undefined): string {
  if (p === null || p === undefined) return "–";
  return p < 0.001 ? "<0.001" : p.toFixed(3);
}

/** short returns the first 7 characters of a commit hash. */
export function short(sha: string | null | undefined): string {
  return sha ? sha.slice(0, 7) : "–";
}

/** ago tells how long ago date was, relative to now. */
export function ago(date: string | Date, now: Date = new Date()): string {
  const t = typeof date === "string" ? new Date(date) : date;
  const s = Math.round((now.getTime() - t.getTime()) / 1000);
  if (s < 45) return "just now";
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min ago`;
  const hours = Math.round(m / 60);
  if (hours < 24) return `${hours} h ago`;
  const d = Math.round(hours / 24);
  if (d < 30) return d === 1 ? "yesterday" : `${d} days ago`;
  return t.toISOString().slice(0, 10);
}

/** duration formats the time between two dates: 42 s, 3 min 05 s, 1 h 02 min. */
export function duration(from: string | null | undefined, to: string | null | undefined, now: Date = new Date()): string {
  if (!from) return "–";
  const end = to ? new Date(to) : now;
  const s = Math.max(0, Math.round((end.getTime() - new Date(from).getTime()) / 1000));
  if (s < 60) return `${s} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ${String(s % 60).padStart(2, "0")} s`;
  return `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, "0")} min`;
}

/** finished reports whether a run is over. */
export function finished(status: string): boolean {
  return status === "done" || status === "failed" || status === "cancelled";
}

/** verdictLabel is the text of a verdict, as bw prints it. */
export function verdictLabel(verdict: string): string {
  switch (verdict) {
    case "~":
      return "no change";
    case "?":
      return "untested";
    default:
      return verdict;
  }
}

/** phaseLabel describes what the worker does. */
export function phaseLabel(phase: string, round?: number, rounds?: number): string {
  switch (phase) {
    case "fetching":
      return "Fetching the code and its modules";
    case "compiling":
      return "Compiling the test binaries";
    case "measuring":
      return round && rounds ? `Measuring · round ${round} of ${rounds}` : "Measuring";
    case "explaining":
      return "Looking for the probable causes";
    default:
      return phase;
  }
}
