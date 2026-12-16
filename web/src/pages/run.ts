// The page of a run: its verdicts, live while the worker measures it, and
// the "why" panel with the probable causes of a regression.

import { api, type Comparison, type ComparisonDetail, type Progress, type Repo, type RunDetail, unwrap } from "../api";
import { h, replace } from "../dom";
import { delta, duration, finished, phaseLabel, pValue, short, value, verdictLabel } from "../format";
import { follow } from "../live";
import type { Page } from "../page";
import { benchmarkHref } from "./repo";
import { empty, section, statusPill, table, verdictPill, when } from "../view";

export async function runPage(p: Page, idText: string): Promise<void> {
  const id = Number(idText);
  let run = await unwrap(api.GET("/api/runs/{id}", { params: { path: { id } }, signal: p.signal }));
  const repo = await unwrap(api.GET("/api/repos/{id}", { params: { path: { id: run.repository_id } }, signal: p.signal }));
  p.title(`Run #${run.id} · ${repo.full_name}`);
  p.crumbs({ label: repo.full_name, href: `/repos/${repo.id}` }, { label: `Run #${run.id}` });

  const head = h("header", { class: "page-head" });
  const live = h("div", { class: "live" });
  const body = h("div", {});
  const why = h("section", { class: "why", id: "why", hidden: true, "aria-live": "polite" });
  p.app.replaceChildren(head, live, body, why);

  let selected = 0;
  const open = (c: Comparison): void => {
    selected = c.id;
    history.replaceState(null, "", `#c${c.id}`);
    for (const tr of body.querySelectorAll("tr[data-id]")) {
      tr.classList.toggle("selected", tr.getAttribute("data-id") === String(c.id));
    }
    void showWhy(p, repo, run, c.id, why);
  };

  const draw = (): void => {
    drawHead(head, repo, run);
    drawBody(body, repo, run, open);
    if (selected) body.querySelector(`tr[data-id="${selected}"]`)?.classList.add("selected");
  };
  draw();

  // A link to a comparison (#c12) opens its panel, on load or later.
  const openLinked = (hash: string): void => {
    const linked = /^c(\d+)$/.exec(hash);
    const target = linked ? run.comparisons.find((c) => c.id === Number(linked[1])) : undefined;
    if (target && target.id !== selected) open(target);
  };
  openLinked(p.hash);
  window.addEventListener("hashchange", () => openLinked(location.hash.slice(1)), { signal: p.signal });

  if (finished(run.status)) return;

  // The run is not over: follow it live, then reload its verdicts.
  const bar = h("progress", { max: 100 });
  const label = h("span", {}, waitingLabel(run.status));
  replace(live, h("div", { class: "progress" }, label, bar));
  follow(run.id, p.signal, {
    run: (r) => {
      const changed = r.status !== run.status;
      run = { ...run, ...r };
      if (finished(r.status)) {
        live.replaceChildren();
        unwrap(api.GET("/api/runs/{id}", { params: { path: { id } }, signal: p.signal }))
          .then((detail) => {
            run = detail;
            draw();
          })
          .catch(() => draw());
        return;
      }
      if (changed) {
        label.textContent = waitingLabel(r.status);
        bar.removeAttribute("value");
        draw();
      }
    },
    progress: (pr) => {
      label.textContent = phaseLabel(pr.phase, pr.round, pr.rounds);
      bar.value = percent(pr);
    },
    lost: () => {
      replace(live, h("p", { class: "muted" }, "The live view stopped. Reload the page to see where the run is."));
    },
  });
}

function waitingLabel(status: string): string {
  switch (status) {
    case "waiting":
      return "Waiting for a maintainer";
    case "queued":
      return "Queued: waiting for a free worker";
    default:
      return "Running";
  }
}

/** percent places a phase on the progress bar; measuring takes most of the time. */
export function percent(pr: Progress): number {
  switch (pr.phase) {
    case "fetching":
      return 5;
    case "compiling":
      return 15;
    case "measuring":
      return pr.round && pr.rounds ? Math.round(20 + (70 * (pr.round - 1)) / pr.rounds) : 20;
    case "explaining":
      return 92;
    default:
      return 0;
  }
}

function drawHead(head: HTMLElement, repo: Repo, run: RunDetail): void {
  const gh = `https://github.com/${repo.full_name}`;
  replace(
    head,
    h("h1", {}, `Run #${run.id} `, statusPill(run.status)),
    h(
      "p",
      { class: "meta" },
      "Commit ",
      h("a", { href: `${gh}/commit/${run.commit_sha}`, rel: "noopener noreferrer" }, h("code", {}, short(run.commit_sha))),
      run.base_sha && [" against ", h("a", { href: `${gh}/commit/${run.base_sha}`, rel: "noopener noreferrer" }, h("code", {}, short(run.base_sha)))],
      run.pr_number !== null && [" · ", h("a", { href: `${gh}/pull/${run.pr_number}`, rel: "noopener noreferrer" }, `pull request #${run.pr_number}`)],
      run.go_version && [" · ", run.go_version],
      " · created ",
      when(run.created_at),
      run.started_at && [" · ", finished(run.status) ? "took " : "running for ", duration(run.started_at, run.finished_at)],
    ),
    run.status === "waiting" &&
      h(
        "p",
        { class: "note" },
        "This pull request comes from a fork: benchwatch runs its code only after a maintainer adds the label ",
        h("code", {}, "benchwatch:run"),
        ".",
      ),
    run.status === "failed" && run.error && h("pre", { class: "error" }, run.error),
  );
}

function drawBody(body: HTMLElement, repo: Repo, run: RunDetail, open: (c: Comparison) => void): void {
  if (run.comparisons.length === 0) {
    replace(
      body,
      finished(run.status) &&
        empty(
          run.base_sha === null
            ? "A run of the default branch: its measurements feed the history of each benchmark."
            : "No comparison: nothing was measured.",
        ),
    );
    return;
  }
  const counts = Object.entries(run.summary)
    .sort(([a], [b]) => order(a) - order(b))
    .map(([verdict, n]) => h("li", {}, verdictPill(verdict), ` ${n}`));
  replace(
    body,
    h("ul", { class: "summary", "aria-label": "Verdicts" }, counts),
    section(
      "Comparisons",
      table(
        ["Benchmark", "Unit", ["Base", "num"], ["Head", "num"], ["Change", "num"], ["p", "num"], "Verdict", ""],
        run.comparisons.map((c) => row(repo, c, open)),
      ),
      h(
        "p",
        { class: "muted small" },
        "Medians of the alternating rounds. A change is a regression or an improvement only when the Mann-Whitney test finds it significant and it is above the threshold of the repository.",
      ),
    ),
  );
}

const verdictOrder = ["regression", "modified", "improvement", "negligible", "~", "?"];

function order(verdict: string): number {
  const i = verdictOrder.indexOf(verdict);
  return i < 0 ? verdictOrder.length : i;
}

function row(repo: Repo, c: Comparison, open: (c: Comparison) => void): HTMLElement {
  const button =
    c.findings_count > 0 &&
    h("button", { type: "button", class: "link", "aria-controls": "why", onclick: () => open(c) }, `Why? (${c.findings_count})`);
  const tone = c.verdict === "regression" ? "worse" : c.verdict === "improvement" ? "better" : "";
  return h(
    "tr",
    { "data-id": c.id },
    h("td", {}, h("a", { href: benchmarkHref(repo.id, c.benchmark, c.package) }, c.benchmark), h("div", { class: "muted small" }, c.package)),
    h("td", { class: "muted" }, c.unit),
    h("td", { class: "num" }, value(c.unit, c.base_median)),
    h("td", { class: "num" }, value(c.unit, c.head_median)),
    h("td", { class: `num ${tone}` }, delta(c.delta_pct)),
    h("td", { class: "num muted" }, pValue(c.p_value)),
    h("td", {}, verdictPill(c.verdict)),
    h("td", {}, button),
  );
}

async function showWhy(p: Page, repo: Repo, run: RunDetail, id: number, panel: HTMLElement): Promise<void> {
  panel.hidden = false;
  replace(panel, h("p", { class: "loading" }, "Loading the probable causes…"));
  let c: ComparisonDetail;
  try {
    c = await unwrap(api.GET("/api/comparisons/{id}", { params: { path: { id } }, signal: p.signal }));
  } catch (err) {
    if (!p.signal.aborted) replace(panel, h("p", { class: "error" }, err instanceof Error ? err.message : String(err)));
    return;
  }
  const top = Math.max(...c.findings.map((f) => f.score), 0);
  replace(
    panel,
    h("h2", {}, c.verdict === "regression" ? `Why did ${c.benchmark} get worse?` : `What changed in ${c.benchmark}?`),
    h(
      "p",
      { class: "meta" },
      h("strong", {}, `${c.unit}: ${value(c.unit, c.base_median)} → ${value(c.unit, c.head_median)}`),
      ` (${delta(c.delta_pct)}, p=${pValue(c.p_value)}, ${verdictLabel(c.verdict)})`,
    ),
    c.findings.length === 0
      ? empty("No probable cause found.")
      : h(
          "ol",
          { class: "findings" },
          c.findings.map((f) =>
            h(
              "li",
              {},
              h(
                "div",
                { class: "finding-head" },
                h("span", { class: `pill kind-${f.kind}` }, f.kind),
                f.file && h("code", {}, `${f.file}:${f.line}`),
                f.function && h("span", { class: "muted" }, ` in ${f.function}`),
              ),
              h("p", {}, f.detail),
              h(
                "div",
                { class: "score" },
                h("progress", { max: top || 1, value: f.score, "aria-label": "score" }),
                h("span", { class: "muted small" }, `score ${f.score.toFixed(2)}`),
              ),
            ),
          ),
        ),
    h(
      "p",
      { class: "muted small" },
      "Probable causes, the most likely first: benchwatch crosses what the compiler decided with where the time goes in the profiles. ",
      "Check them against the code of commit ",
      h("a", { href: `https://github.com/${repo.full_name}/commit/${run.commit_sha}`, rel: "noopener noreferrer" }, h("code", {}, short(run.commit_sha))),
      ".",
    ),
  );
  panel.scrollIntoView({ behavior: "smooth", block: "nearest" });
}
