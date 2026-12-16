import { describe, expect, test } from "vitest";
import { ago, delta, duration, finished, phaseLabel, pValue, short, value } from "./format";

describe("value", () => {
  test.each([
    ["ns/op", 0.25, "0.25 ns"],
    ["ns/op", 251.8, "252 ns"],
    ["ns/op", 1522, "1.52 µs"],
    ["ns/op", 12_345_678, "12.3 ms"],
    ["ns/op", 2.5e9, "2.5 s"],
    ["B/op", 0, "0 B"],
    ["B/op", 8192, "8 KiB"],
    ["B/op", 1536, "1.5 KiB"],
    ["B/op", 3 * 1024 * 1024, "3 MiB"],
    ["allocs/op", 1, "1 alloc"],
    ["allocs/op", 7, "7 allocs"],
    ["allocs/op", 0.5, "0.5 allocs"],
    ["ns/op", null, "–"],
  ] as const)("%s %s", (unit, v, want) => {
    expect(value(unit, v)).toBe(want);
  });
});

test("delta", () => {
  expect(delta(12.345)).toBe("+12.3 %");
  expect(delta(-4)).toBe("−4.0 %");
  expect(delta(0)).toBe("0.0 %");
  expect(delta(null)).toBe("–");
});

test("pValue", () => {
  expect(pValue(0.0001)).toBe("<0.001");
  expect(pValue(0.02857)).toBe("0.029");
  expect(pValue(undefined)).toBe("–");
});

test("short", () => {
  expect(short("622b74dc508ad332f6594a3d65fab6f594ce3be8")).toBe("622b74d");
  expect(short(null)).toBe("–");
});

test("ago", () => {
  const now = new Date("2026-12-16T12:00:00Z");
  expect(ago("2026-12-16T11:59:30Z", now)).toBe("just now");
  expect(ago("2026-12-16T11:55:00Z", now)).toBe("5 min ago");
  expect(ago("2026-12-16T09:00:00Z", now)).toBe("3 h ago");
  expect(ago("2026-12-15T12:00:00Z", now)).toBe("yesterday");
  expect(ago("2026-12-10T12:00:00Z", now)).toBe("6 days ago");
  expect(ago("2026-01-02T12:00:00Z", now)).toBe("2026-01-02");
});

test("duration", () => {
  const now = new Date("2026-12-16T12:00:00Z");
  expect(duration("2026-12-16T11:59:18Z", "2026-12-16T12:00:00Z")).toBe("42 s");
  expect(duration("2026-12-16T11:56:55Z", null, now)).toBe("3 min 05 s");
  expect(duration("2026-12-16T10:58:00Z", "2026-12-16T12:00:00Z")).toBe("1 h 02 min");
  expect(duration(null, null)).toBe("–");
});

test("finished", () => {
  expect(["queued", "waiting", "running", "done", "failed", "cancelled"].filter(finished)).toEqual(["done", "failed", "cancelled"]);
});

test("phaseLabel", () => {
  expect(phaseLabel("measuring", 3, 10)).toBe("Measuring · round 3 of 10");
  expect(phaseLabel("fetching")).toBe("Fetching the code and its modules");
});
