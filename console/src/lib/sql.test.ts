import { describe, expect, it } from "vitest";
import { completions, isNumber, placeOf } from "./sql";

describe("placeOf", () => {
  it("counts characters, and not the halves of an emoji", () => {
    expect(placeOf("select x", 1)).toBe(0);
    expect(placeOf("select x", 8)).toBe(7);
    expect("select '🦀' || nothing".slice(placeOf("select '🦀' || nothing", 15))).toBe("nothing");
  });
});

it("completes tables, with their schema unless it is public", () => {
  const columns = [{ name: "id", type: "integer" }];
  expect(
    completions({
      tables: [
        { schema: "public", name: "notes", kind: "table", columns },
        { schema: "bank", name: "accounts", kind: "table", columns },
      ],
    }),
  ).toEqual({ notes: ["id"], "bank.accounts": ["id"] });
});

it("knows numbers", () => {
  expect([isNumber("int8"), isNumber("text"), isNumber(undefined)]).toEqual([true, false, false]);
});
