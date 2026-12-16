import { expect, test } from "vitest";
import { percent } from "./run";

test("the progress bar only moves forward", () => {
  const steps = [
    percent({ phase: "fetching" }),
    percent({ phase: "compiling" }),
    ...[1, 2, 3, 4].map((round) => percent({ phase: "measuring", round, rounds: 4 })),
    percent({ phase: "explaining" }),
  ];
  expect(steps).toEqual([5, 15, 20, 38, 55, 73, 92]);
  expect(percent({ phase: "measuring" })).toBe(20);
});
