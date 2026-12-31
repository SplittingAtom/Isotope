import { expect, test } from "vitest";
import { suggested } from "./presets";

test("settings follow the memory, as in the sizes that Isotope comes with", () => {
  expect(suggested("2Gi")).toEqual({ sharedBuffers: "512Mi", effectiveCacheSize: "1536Mi", workMem: "4Mi", maintenanceWorkMem: "128Mi", maxConnections: 200 });
  expect(suggested("64Gi")).toMatchObject({ workMem: "64Mi", maintenanceWorkMem: "2048Mi", maxConnections: 500 });
  for (const memory of ["", "8", "a lot"]) expect(suggested(memory).maxConnections).toBe(0);
});
