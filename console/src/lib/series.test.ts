import { expect, test } from "vitest";
import { instances, latest, mark, measure, moments, rows, scale, top } from "./series";

test.each([
  [0, "bytes", "0 B"],
  [1.5 * 2 ** 30, "bytes", "1.5 GiB"],
  [74_387_456, "bytes", "70.9 MiB"],
  [0.0994, "cores", "0.099 CPU"],
  [2, "cores", "2 CPU"],
  [0, "seconds", "0 s"],
  [0.034, "seconds", "34 ms"],
  [90, "seconds", "90 s"],
  [600, "seconds", "10 min"],
  [36 * 3600, "seconds", "36 h"],
  [13.5 * 86_400, "seconds", "13.5 d"],
  [12.55, "per second", "13/s"],
  [3, "connections", "3"],
])("%s %s is %s", (value, unit, said) => expect(measure(value, unit)).toBe(said));

test.each([
  [0, "cores", [0, 1]],
  [0.09, "cores", [0, 0.05, 0.1]],
  [3, "connections", [0, 1, 2, 3]],
  [900, "seconds", [0, 300, 600, 900]],
  [2 ** 30, "bytes", [0, 2 ** 28, 2 ** 29, 3 * 2 ** 28, 2 ** 30]],
])("the scale up to %s %s is round and reaches it", (most, unit, marks) => expect(scale(most, unit)).toEqual(marks));

test("a scale stays in one unit", () => {
  expect([0, 1, 2, 3].map((d) => mark(d * 86_400, "seconds", 3 * 86_400))).toEqual(["0 s", "1 d", "2 d", "3 d"]);
  expect(mark(0.5, "cores", 1)).toBe("0.5");
});

test("moments are round on the person's clock", () => {
  const from = new Date(2026, 11, 31, 10, 7).getTime();
  expect(moments(from, from + 3_600_000).map((m) => new Date(m).getMinutes())).toEqual([15, 30, 45, 0]);
  expect(moments(from, from + 7 * 86_400_000).every((m) => new Date(m).getHours() === 0)).toBe(true);
});

const at = (second: number) => new Date(Date.UTC(2026, 11, 31, 10, 0, second)).toISOString();

test("a hole in a line stays a hole", () => {
  const series = { name: "cpu" as const, unit: "cores", lines: [{ instance: "a-1", points: [{ at: at(0), value: 1 }, { at: at(30), value: 3 }] }, { instance: "a-2", points: [{ at: at(15), value: 0 }] }] };
  expect(rows(series, { from: at(0), to: at(30), stepSeconds: 15 }).map((r) => [r["a-1"], r["a-2"]])).toEqual([[1, null], [null, 0], [3, null]]);
});

test("what was measured a while ago is not the latest", () => {
  const to = at(0);
  const ago = (seconds: number) => [{ at: new Date(Date.parse(to) - seconds * 1000).toISOString(), value: 4 }];
  expect(latest(ago(60), { to, stepSeconds: 30 })).toBe(4);
  expect(latest(ago(600), { to, stepSeconds: 30 })).toBeUndefined();
  expect(latest([], { to, stepSeconds: 30 })).toBeUndefined();
});

test("instances are in the order of their numbers, whichever series knows them", () => {
  const line = (instance?: string) => ({ instance, points: [] });
  expect(instances({ series: [{ name: "cpu", unit: "", lines: [line("a-10"), line("a-2")] }, { name: "storage", unit: "", lines: [line("a-3"), line()] }] })).toEqual(["a-2", "a-3", "a-10"]);
});

test("the limit is on the chart once the values come near it", () => {
  const series = (value: number) => ({ name: "storage" as const, unit: "bytes", limit: 100, lines: [{ points: [{ at: at(0), value }] }] });
  expect(top(series(10))).toBe(10);
  expect(top(series(60))).toBe(100);
});
