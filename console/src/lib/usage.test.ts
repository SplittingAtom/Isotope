import { expect, test } from "vitest";
import { backupsCsv, months, peaksCsv } from "./usage";

const peak = { month: "2026-12", databases: 3, cpuMillis: 1500, memoryBytes: 1024, storageBytes: 2048 };

test("months go back over the year, with gaps where nothing is known", () => {
  const shown = months([peak], 3, new Date("2027-01-31T23:00:00Z"));
  expect(shown).toEqual([{ month: "2026-11", peak: undefined }, { month: "2026-12", peak }, { month: "2027-01", peak: undefined }]);
});

test("the export has plain numbers", () => {
  expect(peaksCsv([peak])).toBe("month,databases,cpu,memory_bytes,storage_bytes\r\n2026-12,3,1.5,1024,2048\r\n");
  expect(backupsCsv([{ project: "shop", bytes: 5, measuredAt: "2027-01-01T00:00:00Z" }])).toBe("project,backup_bytes,measured_at\r\nshop,5,2027-01-01T00:00:00Z\r\n");
});
