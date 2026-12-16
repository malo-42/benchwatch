// The page of a repository: its benchmarks, its runs and its settings.

import { api, type Benchmark, type Repo, type Run, unwrap } from "../api";
import { h } from "../dom";
import { duration, short, value } from "../format";
import type { Page } from "../page";
import { empty, more, section, statusPill, table, when } from "../view";

const runsPerPage = 20;

export async function repoPage(p: Page, idText: string): Promise<void> {
  const id = Number(idText);
  const path = { id };
  const [repo, benches, runs] = await Promise.all([
    unwrap(api.GET("/api/repos/{id}", { params: { path }, signal: p.signal })),
    unwrap(api.GET("/api/repos/{id}/benchmarks", { params: { path }, signal: p.signal })),
    unwrap(api.GET("/api/repos/{id}/runs", { params: { path, query: { limit: runsPerPage } }, signal: p.signal })),
  ]);
  p.title(repo.full_name);
  p.crumbs({ label: repo.full_name });

  const runRows = h("tbody", {});
  const addRuns = (items: Run[]): void => {
    runRows.append(...items.map((r) => runRow(repo, r)));
  };
  addRuns(runs.items);
  const runTable = table(["Run", "Commit", "Pull request", "Status", "Created", ["Took", "num"]], []);
  runTable.tBodies[0]?.replaceWith(runRows);

  p.app.replaceChildren(
    h(
      "header",
      { class: "page-head" },
      h("h1", {}, h("span", { class: "muted" }, `${repo.owner} / `), repo.name),
      h(
        "p",
        { class: "meta" },
        h("a", { href: `https://github.com/${repo.full_name}`, rel: "noopener noreferrer" }, "github.com/", repo.full_name),
        " · default branch ",
        h("code", {}, repo.default_branch),
        " · your access: ",
        repo.permission,
      ),
    ),
    section(
      "Benchmarks",
      benches.items.length === 0
        ? empty("No measurement yet. benchwatch measures the default branch at each push, and the pull requests as they come.")
        : table(
            ["Benchmark", ["Time", "num"], ["Memory", "num"], ["Allocations", "num"], "Last measured"],
            benches.items.map((b) => benchRow(repo, b)),
          ),
    ),
    section(
      "Runs",
      runs.items.length === 0 ? empty("No run yet.") : runTable,
      more(
        runs.next_cursor,
        (cursor) => unwrap(api.GET("/api/repos/{id}/runs", { params: { path, query: { limit: runsPerPage, cursor } }, signal: p.signal })),
        addRuns,
      ),
    ),
    section(
      "Settings",
      h(
        "dl",
        { class: "settings" },
        h("dt", {}, "Threshold"),
        h("dd", {}, `${repo.settings.threshold} %`, h("span", { class: "muted" }, " smallest change reported as a regression or an improvement")),
        h("dt", {}, "Significance level"),
        h("dd", {}, String(repo.settings.alpha), h("span", { class: "muted" }, " of the Mann-Whitney test")),
        h("dt", {}, "Rounds"),
        h("dd", {}, String(repo.settings.count), h("span", { class: "muted" }, " alternating runs of each version")),
        h("dt", {}, "Benchmarks"),
        h("dd", {}, repo.settings.bench ? h("code", {}, repo.settings.bench) : "all"),
        h("dt", {}, "Packages"),
        h("dd", {}, h("code", {}, repo.settings.packages)),
      ),
      h(
        "p",
        { class: "muted" },
        "Administrators of the repository change them with ",
        h("code", {}, `PATCH /api/repos/${repo.id}/settings`),
        ".",
      ),
    ),
  );
}

/** benchmarkHref is the address of the history of a benchmark. */
export function benchmarkHref(repoID: number, name: string, pkg: string): string {
  return `/repos/${repoID}/benchmarks/${encodeURIComponent(name)}?package=${encodeURIComponent(pkg)}`;
}

function benchRow(repo: Repo, b: Benchmark): HTMLElement {
  return h(
    "tr",
    {},
    h("td", {}, h("a", { href: benchmarkHref(repo.id, b.name, b.package) }, b.name), h("div", { class: "muted small" }, b.package)),
    h("td", { class: "num" }, value("ns/op", b.ns_per_op)),
    h("td", { class: "num" }, value("B/op", b.bytes_per_op)),
    h("td", { class: "num" }, value("allocs/op", b.allocs_per_op)),
    h("td", {}, h("a", { href: `/runs/${b.run_id}` }, when(b.measured_at)), " ", h("code", { class: "muted" }, short(b.commit_sha))),
  );
}

function runRow(repo: Repo, r: Run): HTMLElement {
  return h(
    "tr",
    {},
    h("td", {}, h("a", { href: `/runs/${r.id}` }, `#${r.id}`)),
    h("td", {}, h("code", {}, short(r.commit_sha))),
    h(
      "td",
      {},
      r.pr_number === null
        ? h("span", { class: "muted" }, "push")
        : h("a", { href: `https://github.com/${repo.full_name}/pull/${r.pr_number}`, rel: "noopener noreferrer" }, `#${r.pr_number}`),
    ),
    h("td", {}, statusPill(r.status)),
    h("td", {}, when(r.created_at)),
    h("td", { class: "num" }, r.started_at ? duration(r.started_at, r.finished_at) : "–"),
  );
}
