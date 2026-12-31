import { expect, test } from "vitest";
import { range, spoken } from "./range";

test("an address without a size is a range of one", () => {
  expect(range(" 203.0.113.7 ")).toBe("203.0.113.7/32");
  expect(range("2001:db8::7")).toBe("2001:db8::7/128");
  expect(range("203.0.113.0/24")).toBe("203.0.113.0/24");
  expect(range(" ")).toBe("");
});

test("a range of one is said without its size", () => {
  expect(spoken("203.0.113.7/32")).toBe("203.0.113.7");
  expect(spoken("2001:db8::7/128")).toBe("2001:db8::7");
  expect(spoken("2001:db8::/32")).toBe("2001:db8::/32");
  expect(spoken("203.0.113.0/24")).toBe("203.0.113.0/24");
});
