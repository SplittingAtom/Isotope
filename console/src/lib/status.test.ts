import { expect, test } from "vitest";
import { databaseStatus } from "./status";

const operation = (type: string, phase: string) => ({ name: "x", type, phase });

test.each([
  ["Ready", undefined, "Ready", "success"],
  ["Pending", undefined, "Creating", "info"],
  ["Changing", operation("resize", "Running"), "Resizing", "info"],
  ["Changing", operation("resize", "Succeeded"), "Changing", "info"],
  ["Changing", operation("something-new", "Running"), "Changing", "info"],
  ["Stopped", undefined, "Stopped", "neutral"],
  ["Failed", operation("resize", "Failed"), "Failed", "error"],
  ["SomethingNew", undefined, "SomethingNew", "neutral"],
])("%s is shown as %s", (phase, op, word, tone) => {
  expect(databaseStatus({ status: { phase }, operation: op })).toMatchObject({ word, tone });
});

test("backups that fail are not hidden behind Ready, nor by full storage", () => {
  const shown = databaseStatus({ status: { phase: "Ready" }, backupWarning: "The last backup failed.", storageWarning: "The storage is 91% full." });
  expect(shown).toMatchObject({ word: "Backups failing", tone: "warning", why: "The last backup failed. The storage is 91% full." });
});

test("nearly full storage is not hidden behind Ready", () => {
  const shown = databaseStatus({ status: { phase: "Ready" }, storageWarning: "The storage is 91% full." });
  expect(shown).toMatchObject({ tone: "warning", why: "The storage is 91% full." });
});
