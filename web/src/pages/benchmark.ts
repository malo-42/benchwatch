// The history of a benchmark on the default branch of a repository.

import { api, type Point, unwrap } from "../api";
import { chart, type Point as ChartPoint } from "../chart";
import { h } from "../dom";
import { short, value, type Unit } from "../format";
import type { Page } from "../page";
import { empty, more, section, table, when } from "../view";

const perPage = 100;

const series: { unit: Unit; title: string; pick: (p: Point) => number | null }[] = [
  { unit: "ns/op", title: "Time per operation", pick: (p) => p.ns_per_op },
  { unit: "B/op", title: "Memory per operation", pick: (p) => p.bytes_per_op },
  { unit: "allocs/op", title: "Allocations per operation", pick: (p) => p.allocs_per_op },
];

export async function benchmarkPage(p: Page, idText: string, nameText: string): Promise<void> {
  const id = Number(idText);
  const name = decodeURIComponent(nameText);
  const pkg = p.query.get("package");
  const query = (cursor?: string) => ({
    limit: perPage,
    ...(pkg ? { package: pkg } : {}),
    ...(cursor ? { cursor } : {}),
  });
  const load = (cursor?: string) =>
    unwrap(api.GET("/api/repos/{id}/benchmarks/{name}/history", { params: { path: { id, name }, query: query(cursor) }, signal: p.signal }));

  const [repo, first] = await Promise.all([unwrap(api.GET("/api/repos/{id}", { params: { path: { id } }, signal: p.signal })), load()]);
  p.title(`${name} · ${repo.full_name}`);
  p.crumbs({ label: repo.full_name, href: `/repos/${repo.id}` }, { label: name });

  const points: Point[] = [...first.items]; // newest first, as the API sends them
  const charts = h("div", { class: "charts" });
  const rows = h("tbody", {});
  const list = table(["Commit", "Committed", "Measured", ["Samples", "num"], ["Time", "num"], ["Memory", "num"], ["Allocations", "num"]], []);
  list.tBodies[0]?.replaceWith(rows);

  const draw = (): void => {
    const oldest = [...points].reverse();
    charts.replaceChildren(
      ...series.map((s) => {
        const pts: ChartPoint[] = oldest.flatMap((pt) => {
          const v = s.pick(pt);
          return v === null ? [] : [{ value: v, label: pt.commit_sha, date: pt.committed_at ?? pt.measured_at, href: `/runs/${pt.run_id}` }];
        });
        return h(
          "figure",
          { class: "figure" },
          h("figcaption", {}, s.title, pts.length > 0 && h("span", { class: "muted" }, ` · latest ${value(s.unit, pts.at(-1)?.value)}`)),
          pts.length > 0 ? chart(s.unit, pts) : empty("Not measured: the benchmark ran without -benchmem."),
        );
      }),
    );
  };
  const add = (items: Point[]): void => {
    points.push(...items);
    rows.append(...items.map(row));
    draw();
  };
  rows.append(...points.map(row));
  draw();

  p.app.replaceChildren(
    h(
      "header",
      { class: "page-head" },
      h("h1", {}, name),
      h("p", { class: "meta" }, "Package ", h("code", {}, first.package), " · on ", h("code", {}, repo.default_branch), " · one point per commit, newest on the right"),
    ),
    points.length === 0 ? empty("No measurement of this benchmark on the default branch yet.") : charts,
    section(
      "Measurements",
      points.length === 0 ? empty("Nothing to show.") : list,
      more(first.next_cursor, (cursor) => load(cursor), add),
      points.length > 0 &&
        h(
          "p",
          { class: "muted small" },
          "One row per commit, newest first: its latest measurement. A commit measured before benchwatch kept the dates of the commits takes the date of its measurement.",
        ),
    ),
  );
}

function row(pt: Point): HTMLElement {
  return h(
    "tr",
    {},
    h("td", {}, h("a", { href: `/runs/${pt.run_id}` }, h("code", {}, short(pt.commit_sha)))),
    h("td", {}, when(pt.committed_at)),
    h("td", {}, when(pt.measured_at)),
    h("td", { class: "num" }, String(pt.samples)),
    h("td", { class: "num" }, value("ns/op", pt.ns_per_op)),
    h("td", { class: "num" }, value("B/op", pt.bytes_per_op)),
    h("td", { class: "num" }, value("allocs/op", pt.allocs_per_op)),
  );
}
