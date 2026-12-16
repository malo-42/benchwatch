// A small line chart in SVG, for the history of a benchmark. No library:
// the scales and the ticks are a few lines of arithmetic.

import { s } from "./dom";
import { short, value } from "./format";

/** A point of the history: one measurement of one run. */
export interface Point {
  value: number;
  label: string; // the commit, shown on hover
  date: string;
  href: string; // the page of its run
}

/**
 * niceTicks returns about count round values that cover [min, max], at
 * least minStep apart: 1 for a count, such as allocations.
 */
export function niceTicks(min: number, max: number, count = 4, minStep = 0): number[] {
  if (!Number.isFinite(min) || !Number.isFinite(max)) return [];
  if (min === max) {
    const pad = min === 0 ? 1 : Math.abs(min) * 0.1;
    min -= pad;
    max += pad;
  }
  const raw = (max - min) / Math.max(1, count);
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = Math.max(minStep, [1, 2, 2.5, 5, 10].map((m) => m * mag).find((st) => st >= raw) ?? 10 * mag);
  const ticks: number[] = [];
  for (let t = Math.floor(min / step) * step; t <= max + step * 1e-9; t += step) {
    ticks.push(Number(t.toPrecision(12)));
  }
  if (ticks.length > 0 && (ticks.at(-1) ?? max) < max) ticks.push(Number((ticks.at(-1)! + step).toPrecision(12)));
  return ticks;
}

/** scale maps the interval [d0, d1] onto [r0, r1]. */
export function scale(d0: number, d1: number, r0: number, r1: number): (v: number) => number {
  if (d1 === d0) return () => (r0 + r1) / 2;
  return (v) => r0 + ((v - d0) / (d1 - d0)) * (r1 - r0);
}

// The size of the drawing; it scales to the width of the page, so these
// are close to the pixels of a desktop screen and the text stays small.
const W = 1000;
const H = 240;
const M = { top: 12, right: 16, bottom: 28, left: 80 };

/**
 * axisDates returns the labels of the first and last points: their dates,
 * or their times when they are on the same day.
 */
export function axisDates(first: Date, last: Date): [string, string] {
  const day = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  const time = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  return day(first) === day(last) ? [`${day(first)} ${time(first)}`, time(last)] : [day(first), day(last)];
}

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

/** chart draws points, oldest first, as a line with a dot per run. */
export function chart(unit: string, points: Point[]): SVGElement {
  const values = points.map((p) => p.value);
  const ticks = niceTicks(Math.min(0, ...values), Math.max(...values), 4, unit === "allocs/op" ? 1 : 0);
  const lo = ticks[0] ?? 0;
  const hi = ticks.at(-1) ?? 1;
  const x = scale(0, Math.max(1, points.length - 1), M.left, W - M.right);
  const y = scale(lo, hi, H - M.bottom, M.top);
  const line = points.map((p, i) => `${x(i).toFixed(1)},${y(p.value).toFixed(1)}`).join(" ");
  const first = points[0];
  const last = points.at(-1);
  const [from, to] = first && last ? axisDates(new Date(first.date), new Date(last.date)) : ["", ""];
  return s(
    "svg",
    { viewBox: `0 0 ${W} ${H}`, class: "chart", role: "img", "aria-label": `${unit}, ${points.length} runs` },
    ticks.map((t) => [
      s("line", { class: "grid", x1: M.left, x2: W - M.right, y1: y(t), y2: y(t) }),
      s("text", { class: "tick", x: M.left - 8, y: y(t) + 4, "text-anchor": "end" }, value(unit, t)),
    ]),
    s("polyline", { class: "line", points: line }),
    points.map((p, i) =>
      s(
        "a",
        { href: p.href },
        s("circle", { class: "dot", cx: x(i), cy: y(p.value), r: 3.5 }, s("title", {}, `${short(p.label)} · ${value(unit, p.value)} · ${p.date.slice(0, 10)}`)),
      ),
    ),
    s("text", { class: "tick", x: M.left, y: H - 8 }, from),
    points.length > 1 && s("text", { class: "tick", x: W - M.right, y: H - 8, "text-anchor": "end" }, to),
  );
}
