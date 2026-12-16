import { expect, test } from "vitest";
import { axisDates, niceTicks, scale } from "./chart";

test.each([
  [0, 1522, [0, 500, 1000, 1500, 2000]],
  [0, 100, [0, 25, 50, 75, 100]],
  [0, 3, [0, 1, 2, 3]],
  [0, 0.8, [0, 0.2, 0.4, 0.6, 0.8]],
  [5, 5, [4.5, 4.75, 5, 5.25, 5.5]],
  [0, 0, [-1, -0.5, 0, 0.5, 1]],
])("niceTicks(%s, %s)", (min, max, want) => {
  expect(niceTicks(min, max)).toEqual(want);
});

test("the ticks cover the values", () => {
  for (const [min, max] of [[0, 7], [0, 336.4], [12, 13], [0, 8192]] as const) {
    const t = niceTicks(min, max);
    expect(t[0]).toBeLessThanOrEqual(min);
    expect(t.at(-1)).toBeGreaterThanOrEqual(max);
    expect(t.length).toBeLessThanOrEqual(7);
  }
});

test("scale", () => {
  const y = scale(0, 100, 200, 0);
  expect(y(0)).toBe(200);
  expect(y(50)).toBe(100);
  expect(y(100)).toBe(0);
  expect(scale(5, 5, 0, 10)(5)).toBe(5);
});

test("niceTicks counts by whole units", () => {
  expect(niceTicks(0, 1, 4, 1)).toEqual([0, 1]);
  expect(niceTicks(0, 5, 4, 1)).toEqual([0, 2, 4, 6]);
  expect(niceTicks(0, 400, 4, 1)).toEqual([0, 100, 200, 300, 400]);
});

test("axisDates", () => {
  const at = (s: string) => new Date(s);
  expect(axisDates(at("2026-12-10T09:05:00"), at("2026-12-16T18:00:00"))).toEqual(["2026-12-10", "2026-12-16"]);
  expect(axisDates(at("2026-12-16T09:05:00"), at("2026-12-16T18:30:00"))).toEqual(["2026-12-16 09:05", "18:30"]);
});
