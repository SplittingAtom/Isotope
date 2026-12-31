import { expect, test } from "vitest";
import { fromInput, lasted, toInput } from "./moment";

test("a time goes into an input and comes out as it was", () => {
  expect(fromInput(toInput("2026-12-31T05:07:09Z"))).toBe("2026-12-31T05:07:09Z");
  expect(toInput("2026-12-31T05:07:09Z")).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:09$/);
  expect(fromInput("")).toBeUndefined();
  expect(fromInput("2026-12")).toBeDefined();
  expect(fromInput("soon")).toBeUndefined();
});

test("a time that something took is in words", () => {
  expect([1, 52, 89, 90, 600].map(lasted)).toEqual(["1 second", "52 seconds", "89 seconds", "2 minutes", "10 minutes"]);
});
