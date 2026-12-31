import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const read = async (page: Page, path: string) => (await page.request.get(`/api/v1/projects/mend/${path}`)).json();
const ready = (page: Page) => expect(page.getByRole("status").filter({ hasText: "Ready" }).first()).toBeVisible();
const open = async (page: Page, database: string, tab: string) => {
  await signIn(page, "member", `/projects/mend/databases/${database}`);
  await ready(page);
  await page.getByRole("navigation", { name: "Database" }).getByRole("link", { name: tab }).click();
};

test("a Standard database gains vector, and a parameter @changes", async ({ page }) => {
  await open(page, "garden", "Extensions");
  await expect(page.getByRole("switch", { name: "vector", exact: true })).toHaveAccessibleDescription(/restarts the database/);
  await accessible(page);
  await page.getByRole("switch", { name: "vector", exact: true }).click();
  await page.getByRole("switch", { name: "hstore" }).click();
  await page.getByRole("button", { name: "Save" }).click();
  const dialog = page.getByRole("alertdialog", { name: "This restarts the database" });
  await expect(dialog).toContainText("vector");
  await accessible(page);
  await dialog.getByRole("button", { name: "Save and restart" }).click();
  await expect(page.getByText("Saved").last()).toBeVisible();
  await expect(page.getByText("A change is running")).toHaveCount(0);
  expect((await read(page, "databases/garden")).postgres.extensions.toSorted()).toEqual(["hstore", "vector"]);
  await expect(page.getByRole("switch", { name: "vector", exact: true })).toBeChecked();

  await page.getByRole("link", { name: "Parameters" }).click();
  const timeout = page.getByLabel("statement_timeout", { exact: true });
  await expect(timeout).toHaveAccessibleDescription(/Duration.*Applies at once/);
  await accessible(page);
  await timeout.fill("2d");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("alert")).toContainText('"statement_timeout" cannot be "2d"');
  await timeout.fill("30s");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("A change is running")).toHaveCount(0);
  await expect(timeout).toHaveValue("30s");
  await expect.poll(async () => (await read(page, "databases/garden")).postgres.parameters).toEqual({ statement_timeout: "30s" });
  await page.getByLabel("Find a parameter").fill("nothing");
  await expect(page.getByText("Nothing that can be set has that name.")).toBeVisible();

  // Taking it off returns the default.
  await page.getByLabel("Find a parameter").fill("statement");
  await timeout.fill("");
  await page.getByRole("button", { name: "Save" }).click();
  await expect.poll(async () => (await read(page, "databases/garden")).postgres.parameters ?? {}).toEqual({});
});

test("a database is restored to a point in time, to a named backup, and cloned @changes", async ({ page }) => {
  test.slow(); // Three new databases.
  await open(page, "late", "Backups");
  const window = page.getByRole("region", { name: "Recoverable window" });
  await expect(window).toContainText("Last successful backup");
  await expect(window).toContainText("Last archived log position");
  await accessible(page);

  await page.getByRole("button", { name: "Back up now" }).click();
  await page.getByLabel("Name").fill("before-launch");
  await page.getByRole("button", { name: "Back up", exact: true }).click();
  const backups = page.getByRole("region", { name: "Named backups" });
  await expect(backups.getByRole("row", { name: /before-launch/ })).toContainText("Ready");

  // The time is on the clock of the person, to the second.
  const { recovery } = await read(page, "databases/late");
  await window.getByRole("button", { name: "Restore" }).click();
  const dialog = page.getByRole("dialog", { name: "Restore late" });
  await dialog.getByLabel("Name of the new database").fill("as-it-was");
  await dialog.getByRole("radio", { name: "A point in time" }).click();
  await accessible(page);
  await dialog.getByLabel("Point in time", { exact: true }).fill("2020-01-01T00:00:00");
  await dialog.getByRole("button", { name: "Make the database" }).click();
  await expect(dialog.getByLabel("Point in time", { exact: true })).toHaveAccessibleDescription(/can be restored to/);
  const local = await page.evaluate((when) => {
    const d = new Date(when);
    return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 19);
  }, recovery.earliestPoint);
  await dialog.getByLabel("Point in time", { exact: true }).fill(local);
  await dialog.getByRole("button", { name: "Make the database" }).click();
  await expect(dialog).toHaveCount(0);
  const made = page.getByRole("region", { name: "Databases made from it" });
  await expect(made.getByRole("row", { name: /as-it-was/ })).toContainText("Ready");
  expect((await read(page, "restores")).items.find((r: { name: string }) => r.name === "as-it-was").pointInTime).toBe(recovery.earliestPoint);

  await backups.getByRole("button", { name: "Restore before-launch" }).click();
  await expect(dialog.getByRole("radio", { name: "A named backup" })).toBeChecked();
  await dialog.getByLabel("Name of the new database").fill("at-launch");
  await dialog.getByRole("button", { name: "Make the database" }).click();
  await expect(made.getByRole("row", { name: /at-launch/ })).toContainText("Ready");

  await window.getByRole("button", { name: "Clone" }).click();
  await page.getByLabel("Name of the new database").fill("twin");
  await page.getByRole("button", { name: "Make the database" }).click();
  await expect(made.getByRole("row", { name: /twin/ })).toContainText("Ready");
  await accessible(page);
  await made.getByRole("link", { name: "twin" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "twin" })).toBeVisible();
  await ready(page);

  await page.goto("/projects/mend/databases/late/backups");
  await page.getByRole("button", { name: "Delete before-launch" }).click();
  await page.getByRole("button", { name: "Delete backup" }).click();
  await expect(page.getByRole("button", { name: "Delete before-launch" })).toHaveCount(0);
});

test("a minor upgrade is put off, and applied at once @changes", async ({ page }) => {
  await open(page, "late-too", "Upgrades");
  const minor = page.getByRole("region", { name: "Minor upgrade" });
  await expect(minor).toContainText("Postgres 18.90 is there");
  await accessible(page);
  await minor.getByRole("button", { name: "Put off" }).click();
  await accessible(page);
  await page.getByRole("dialog").getByRole("button", { name: "Put off" }).click();
  await expect(minor).toContainText("It was put off until");
  expect(Date.parse((await read(page, "databases/late-too")).upgradeNotBefore)).toBeGreaterThan(Date.now() + 7 * 86_400_000);
  await minor.getByRole("button", { name: "No longer put off" }).click();
  await expect(minor.getByText("It was put off until")).toHaveCount(0);

  await minor.getByRole("button", { name: "Apply now" }).click();
  await expect(page.getByRole("alertdialog", { name: "Upgrade to Postgres 18.90 now?" })).toContainText("restarts the database");
  await page.getByRole("button", { name: "Upgrade now" }).click();
  await expect(minor).toContainText("Postgres 18.90 is the latest there is");
});

test("a major upgrade is checked, rehearsed and made, and says the way back first @changes", async ({ page }) => {
  test.setTimeout(240_000); // A copy is made and upgraded, and then the database, with a look every five seconds.
  await open(page, "epoch", "Upgrades");
  const major = page.getByRole("region", { name: "Major upgrade" });
  const wayBack = /only way back from Postgres 19 is to restore that backup as a new database\. What was written after the upgrade is lost/;
  await expect(major).toContainText(wayBack);
  await major.getByRole("button", { name: "Check", exact: true }).click();
  await expect(major.getByText("Nothing stands in the way")).toBeVisible();
  await expect(page.getByText("Postgres 18.90").first()).toBeVisible();
  await major.getByRole("button", { name: "Rehearse" }).click();
  await expect(major.getByText("The copy was upgraded")).toBeVisible({ timeout: 100_000 });
  await accessible(page);

  await major.getByRole("button", { name: "Upgrade to Postgres 19" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Upgrade epoch to Postgres 19?" });
  await expect(dialog).toContainText(wayBack);
  await expect(dialog.getByRole("button", { name: "Upgrade" })).toBeDisabled();
  await dialog.getByLabel("Type epoch to confirm").fill("epoch");
  await accessible(page);
  await dialog.getByRole("button", { name: "Upgrade" }).click();

  // It is followed on a screen of its own, which can be left.
  await expect(page).toHaveURL(/\/upgrades\/epoch-/);
  const screen = page.getByRole("region", { name: "Progress of the upgrade" });
  await expect(screen.getByRole("heading", { name: "Upgrading to Postgres 19" })).toBeVisible();
  await expect(screen.getByRole("listitem")).toHaveCount(6);
  await expect(screen.locator("[aria-current=step]")).toContainText("Running");
  await accessible(page);
  await page.getByRole("link", { name: "Back to upgrades" }).click();
  await expect(major).toContainText("An upgrade is running.");
  // The database of this test is away too shortly to see it, so the API's answer is one from the middle.
  const ago = (seconds: number) => new Date(Date.now() - seconds * 1000).toISOString();
  const step = (name: string, seconds: number, phase = "Succeeded") => ({ name, phase, message: "", startedAt: ago(seconds) });
  await page.route("**/operations/epoch-*", async (route) => {
    const real = await (await route.fetch()).json();
    await route.fulfill({ json: { ...real, phase: "Running", finishedAt: undefined, startedAt: ago(75), steps: [step("BackingUp", 75), step("Stopping", 64), step("Upgrading", 59, "Running")] } });
  });
  await major.getByRole("link", { name: "Show its progress" }).click();
  await expect(screen.getByRole("status").first()).toHaveText("The upgrade is running. The database is offline for now.");
  await expect(screen).toContainText(/It has been offline for \d+ seconds/);
  await expect(screen.locator("[aria-current=step]")).toContainText("Upgrade its files");
  await accessible(page);
  await page.unrouteAll();
  await expect(screen.getByText("The upgrade is complete. The database is online.")).toBeVisible({ timeout: 100_000 });
  await expect(screen.getByRole("listitem").filter({ hasText: "Done" })).toHaveCount(6);
  await expect(screen.getByText(/It was upgraded from Postgres 18\.90 to 19/)).toBeVisible();
  await accessible(page);
  const { steps } = await read(page, `operations/${page.url().split("/").at(-1)}`);
  expect(steps.map(({ name }: { name: string }) => name)).toEqual(expect.arrayContaining(["BackingUp", "Stopping", "Upgrading", "FirstBackup"]));

  await page.getByRole("link", { name: "History" }).click();
  await page.getByRole("link", { name: /major/i }).first().click();
  await expect(screen).toContainText("The upgrade is complete.");
  await page.getByRole("link", { name: "Back to upgrades" }).click();
  await ready(page);
  await expect(major).toContainText("There is no later version on offer.");

  await major.getByRole("link", { name: "as it was before" }).click();
  await page.getByRole("button", { name: "Restore from before the upgrade to 19" }).click();
  await page.getByLabel("Name of the new database").fill("epoch-again");
  await accessible(page);
  await page.getByRole("button", { name: "Make the database" }).click();
  await expect(page.getByRole("region", { name: "Databases made from it" }).getByRole("row", { name: /epoch-again/ })).toContainText("Ready");
  expect((await read(page, "databases/epoch-again")).postgres.version).toBe("18");
});

test("a deleted database is restored from the project's page @changes", async ({ page }) => {
  await open(page, "gone", "Settings");
  await page.getByRole("region", { name: "Delete", exact: true }).getByRole("button").click();
  await page.getByLabel("Type gone to confirm").fill("gone");
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete database" }).click();
  await expect(page).toHaveURL(/projects\/mend$/);
  await expect.poll(async () => (await read(page, "deleted-databases")).items.length).toBeGreaterThan(0);
  await page.reload();
  await page.getByRole("button", { name: "Restore gone" }).click();
  await page.getByLabel("Name of the new database").fill("back");
  await accessible(page);
  await page.getByRole("button", { name: "Make the database" }).click();
  await expect(page.getByRole("link", { name: "back", exact: true })).toBeVisible();
  await expect(page.getByRole("row", { name: /^back/ })).toContainText("Ready");
});

test("a viewer sees all of it, and can change nothing @changes", async ({ page }) => {
  await signIn(page, "viewer", "/projects/mend/databases/garden/extensions");
  await expect(page.getByRole("switch").first()).toBeDisabled();
  for (const tab of ["parameters", "backups", "upgrades"]) {
    await page.goto(`/projects/mend/databases/garden/${tab}`);
    await expect(page.getByRole("heading", { level: 2 }).first()).toBeVisible();
    await expect(page.locator("main").getByRole("button", { name: /^(Save|Restore|Clone|Back up now|Delete|Apply now|Put off)/ })).toHaveCount(0);
    for (const button of await page.locator("main").getByRole("button", { name: /^(Check|Rehearse|Upgrade)/ }).all()) await expect(button).toBeDisabled();
    await accessible(page);
  }
});
