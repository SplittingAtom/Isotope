import { expect, test } from "vitest";
import { amount, bytes, cpus, gib } from "./quantity";

test("amounts are read as Kubernetes writes them", () => {
  expect(amount("500m")).toBe(0.5);
  expect(amount("2")).toBe(2);
  expect(amount("1536Mi")).toBe(1.5 * 2 ** 30);
  expect(gib("1Ti")).toBe(1024);
  expect(amount()).toBe(0);
  expect(amount("lots")).toBeNaN();
});

test("and shown for people", () => {
  expect(bytes(amount("1536Mi"))).toBe("1.5 GiB");
  expect(bytes(amount("2Ti"))).toBe("2 TiB");
  expect(cpus(amount("500m"))).toBe("0.5 CPU");
});
