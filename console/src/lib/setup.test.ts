import { expect, test } from "vitest";
import { missing } from "./setup";

test("everything that is missing is named, with where to put it right", () => {
  expect(missing({ versions: 0, presets: 0, projects: [{}] }).map(({ to }) => to)).toEqual(["/administration/postgres", "/administration/sizes", "/setup"]);
  expect(missing({ versions: 2, presets: 3, projects: [{}, { objectStore: "main" }] })).toEqual([]);
});
