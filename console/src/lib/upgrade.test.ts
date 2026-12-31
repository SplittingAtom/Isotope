import { expect, test } from "vitest";
import { over, progress } from "./upgrade";

const at = (second: number) => `2026-12-31T17:58:${String(second).padStart(2, "0")}Z`;
const step = (name: string, second: number, phase = "Succeeded") => ({ name, phase, message: "", startedAt: at(second) });
const states = (operation?: Parameters<typeof progress>[0]) => progress(operation).parts.map(({ state }) => state);

test("before it is recorded, the first part is about to run", () => {
  expect(states()).toEqual(["running", "waiting", "waiting", "waiting", "waiting", "waiting"]);
  expect(progress().serves).toBe(true);
});

test("a part runs until the next one starts, and the database does not serve from the stop to the start", () => {
  const running = { phase: "Running", steps: [step("BackingUp", 5), step("Stopping", 16), step("Upgrading", 21, "Running")] };
  expect(states(running)).toEqual(["done", "done", "running", "waiting", "waiting", "waiting"]);
  const { parts, serves, stoppedAt } = progress(running);
  expect(serves).toBe(false);
  expect(stoppedAt).toBe(at(16));
  expect(parts[1]).toMatchObject({ startedAt: at(16), finishedAt: at(21) });
  expect(parts[2]?.finishedAt).toBeUndefined();
});

test("a step that belongs to no part does not hide where it is", () => {
  const waits = { phase: "Running", steps: [step("BackingUp", 5), step("Stopping", 16), step("Upgrading", 21), step("Starting", 26), step("NoNode", 39, "Running")] };
  expect(states(waits)).toEqual(["done", "done", "done", "running", "waiting", "waiting"]);
});

test("refreshing the statistics and the first backup are one part", () => {
  const after = { phase: "Running", steps: [step("BackingUp", 5), step("Stopping", 16), step("Upgrading", 21), step("Starting", 26), step("RefreshingStatistics", 40), step("FirstBackup", 45, "Running")] };
  expect(progress(after).parts[4]).toMatchObject({ state: "running", startedAt: at(40) });
  expect(progress(after).serves).toBe(true);
});

test("when it is over, all is done, or the part it stopped at has failed", () => {
  const done = { phase: "Succeeded", finishedAt: at(59), steps: [step("BackingUp", 5), step("Checking", 50)] };
  expect(states(done)).toEqual(Array(6).fill("done"));
  expect(progress(done).parts[5]?.finishedAt).toBe(at(59));
  const failed = { phase: "Failed", finishedAt: at(59), steps: [step("BackingUp", 5), step("Stopping", 16), step("Upgrading", 21, "Failed")] };
  expect(states(failed)).toEqual(["done", "done", "failed", "waiting", "waiting", "waiting"]);
  expect([over(done), over(failed), over({ phase: "Running" })]).toEqual([true, true, false]);
});
