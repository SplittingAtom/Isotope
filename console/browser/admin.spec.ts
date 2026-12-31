import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const open = async (page: Page, name: string) => {
  await page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name, exact: true }).click();
  await expect(page.getByRole("heading", { level: 2 }).first()).toBeVisible();
};
const inDialog = (page: Page, label: string) => page.getByRole("dialog").getByLabel(label, { exact: true });
const answer = async (page: Page, path: string) => (await page.request.get(`/api/v1${path}`)).json();

test("an administrator registers and tests an object store, and creates no Secret by hand", async ({ page }) => {
  await signIn(page, "admin", "/administration");
  await page.getByRole("button", { name: "Register object store" }).click();
  await accessible(page);
  await inDialog(page, "Name").fill("second");
  await inDialog(page, "Address").fill("https://s3.example.com");
  await inDialog(page, "Bucket").fill("backups");
  await inDialog(page, "Access key").fill("good");
  await inDialog(page, "Secret key").fill("wr0ng");
  await page.getByRole("button", { name: "Test and register" }).click();
  await expect(page.getByRole("alert")).toContainText("does not accept these keys");
  await expect(page.getByRole("alert")).not.toContainText("wr0ng");
  await inDialog(page, "Secret key").fill("good");
  await page.getByRole("button", { name: "Test and register" }).click();
  await expect(page.getByText("second works and is registered")).toBeVisible();
  await expect(page.getByRole("row", { name: /second/ })).toContainText("Ready");
  await accessible(page);

  await page.getByRole("button", { name: "Replace keys of second" }).click();
  await inDialog(page, "Access key").fill("good");
  await inDialog(page, "Secret key").fill("wr0ng");
  await page.getByRole("button", { name: "Test and replace" }).click();
  await expect(page.getByRole("alert")).toContainText("does not accept these keys");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toBeHidden();

  await page.getByRole("button", { name: "Forget main" }).click();
  await page.getByRole("button", { name: "Forget object store" }).click();
  await expect(page.getByRole("alert")).toContainText("in use by project");
  await page.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("button", { name: "Forget second" }).click();
  await page.getByRole("button", { name: "Forget object store" }).click();
  await expect(page.getByRole("row", { name: /second/ })).toHaveCount(0);
});

test("a published minor version becomes a pending upgrade", async ({ page }) => {
  await signIn(page, "admin", "/administration/postgres");
  const made = await page.request.post("/api/v1/projects/shop/databases", { data: { name: "ageing", preset: "small", storage: "1Gi", postgres: { version: "19" } } });
  expect(made.status()).toBe(201);
  const db = () => answer(page, "/projects/shop/databases/ageing");
  await expect.poll(async () => (await db()).status.phase, { timeout: 30_000 }).toBe("Ready");
  await page.getByRole("button", { name: "Publish another version of Postgres 19" }).click();
  await accessible(page);
  await inDialog(page, "Version").fill("19.90");
  await expect(inDialog(page, "Image")).toHaveValue(/:19\.90[^@]*$/);
  await page.getByRole("button", { name: "Publish", exact: true }).click();
  await expect(page.getByText("Version 19.90 is published.")).toBeVisible();
  await expect.poll(async () => (await db()).upgrade?.version, { timeout: 30_000 }).toBe("19.90");
  expect((await db()).runningVersion).not.toBe("19.90");
  await expect(page.getByRole("region", { name: "Postgres 19" }).getByText(/another version, until its maintenance window/)).toBeVisible();
  await accessible(page);
});

test("the extensions on offer can be narrowed and widened", async ({ page }) => {
  await signIn(page, "admin", "/administration/postgres");
  const eighteen = page.getByRole("region", { name: "Postgres 18", exact: true });
  await eighteen.getByText(/extensions on offer/).click();
  await eighteen.getByRole("button", { name: "Withdraw xml2" }).click();
  await page.getByRole("button", { name: "Withdraw extension" }).click();
  await expect(eighteen.getByRole("row", { name: /xml2/ })).toHaveCount(0);
  await eighteen.getByRole("button", { name: "Offer another extension" }).click();
  await inDialog(page, "Name").fill("citext");
  await expect(page.getByText("citext is on offer already. Edit it instead.")).toBeVisible();
  await inDialog(page, "Name").fill("xml2");
  await page.getByText("More that it needs").click();
  await inDialog(page, "Postgres settings").fill("a.setting=x=y");
  await page.getByRole("button", { name: "Offer extension" }).click();
  await expect(eighteen.getByRole("row", { name: /xml2/ })).toBeVisible();
  const { versions } = await answer(page, "/catalog");
  const offered = versions.find((v: { major: string }) => v.major === "18").extensions;
  expect(offered.find((e: { name: string }) => e.name === "xml2").settings).toEqual({ "a.setting": "x=y" });
  // What was not touched is as it was.
  expect(offered.find((e: { name: string }) => e.name === "timescaledb").preloadLibrary).toBe("timescaledb");
});

test("a namespace is admitted, and people can choose it", async ({ page, browser }) => {
  await signIn(page, "admin", "/administration/namespaces");
  await page.getByLabel("Find a namespace").fill("default");
  await page.getByRole("switch", { name: "default" }).click();
  await expect(page.getByText("default can receive credentials")).toBeVisible();
  await accessible(page);
  const other = await (await browser.newContext()).newPage();
  await signIn(other, "member");
  await expect(other.getByRole("heading", { name: "Databases" })).toBeVisible();
  expect((await answer(other, "/namespaces")).items).toContainEqual({ name: "default", accepts: true });
  await page.getByRole("switch", { name: "default" }).click();
  await expect(page.getByText("default receives no more credentials")).toBeVisible();
});

test("sizes and parameters", async ({ page }) => {
  await signIn(page, "admin", "/administration/sizes");
  await page.getByRole("button", { name: "Add size" }).click();
  await inDialog(page, "Name").fill("huge");
  await inDialog(page, "CPU").fill("8");
  await inDialog(page, "Memory").fill("32Gi");
  await expect(inDialog(page, "Shared buffers")).toHaveValue("8192Mi");
  await accessible(page);
  await inDialog(page, "Shared buffers").fill("64Gi");
  await page.getByRole("dialog").getByRole("button", { name: "Add size" }).click();
  await expect(page.getByText(/has to be less than the memory/)).toBeVisible();
  await inDialog(page, "Shared buffers").fill("8Gi");
  await page.getByRole("dialog").getByRole("button", { name: "Add size" }).click();
  await expect(page.getByRole("row", { name: /Huge/ })).toContainText("32 GiB");
  await page.getByRole("button", { name: "Remove huge" }).click();
  await page.getByRole("button", { name: "Remove size" }).click();
  await expect(page.getByRole("row", { name: /Huge/ })).toHaveCount(0);

  await open(page, "Parameters");
  await accessible(page);
  await page.getByRole("button", { name: "Allow another parameter" }).click();
  await inDialog(page, "Name").fill("wal_level");
  await page.getByRole("button", { name: "Allow parameter" }).click();
  await expect(page.getByRole("alert")).toContainText("wal_level");
  await inDialog(page, "Name").fill("geqo_pool_size");
  await inDialog(page, "At least, optional").fill("2");
  await inDialog(page, "At most, optional").fill("20");
  await page.getByRole("button", { name: "Allow parameter" }).click();
  await expect(page.getByRole("row", { name: /geqo_pool_size/ })).toContainText("Whole number, 2 to 20");
  await page.getByRole("button", { name: "Withdraw geqo_pool_size" }).click();
  await page.getByRole("button", { name: "Withdraw parameter" }).click();
  await expect(page.getByRole("row", { name: /geqo_pool_size/ })).toHaveCount(0);
});

test("limits are set, and left to the installation again", async ({ page }) => {
  await signIn(page, "admin", "/administration/limits");
  const operations = page.getByLabel("Finished operations are kept, in days");
  await expect(operations).toHaveAttribute("placeholder", "365");
  await accessible(page);
  await page.getByLabel("Usual life, in hours").fill("999");
  await page.getByRole("button", { name: "Save limits" }).click();
  await expect(page.getByText(/lower the first or raise the second/)).toBeVisible();
  await page.getByLabel("Usual life, in hours").fill("");
  await operations.fill("400");
  await page.getByRole("button", { name: "Save limits" }).click();
  await expect.poll(async () => (await answer(page, "/settings")).inForce.keepOperationsDays).toBe(400);
  await page.reload();
  await expect(operations).toHaveValue("400");
  await operations.fill("");
  await page.getByRole("button", { name: "Save limits" }).click();
  await expect.poll(async () => (await answer(page, "/settings")).inForce.keepOperationsDays).toBe(365);
});

test("a project is created, limited and deleted", async ({ page }) => {
  await signIn(page, "admin", "/administration/projects");
  await accessible(page);
  await page.getByRole("button", { name: "Create project" }).click();
  await inDialog(page, "Name").fill("passing");
  await inDialog(page, "Members").fill("Nobody\n\n Nobody Else ");
  await page.getByRole("dialog").getByRole("combobox", { name: "Object store" }).click();
  await page.getByRole("option", { name: "main" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Create project" }).click();
  await expect(page.getByRole("heading", { name: "Settings of passing" })).toBeVisible();
  await accessible(page);
  await expect.poll(async () => (await answer(page, "/projects/passing")).status.phase).toBe("Ready");
  expect(await answer(page, "/projects/passing")).toMatchObject({ objectStore: "main", groups: { members: ["Nobody", "Nobody Else"] } });
  const quota = page.getByRole("region", { name: "Quota" });
  await quota.getByLabel("CPU").fill("3");
  await quota.getByRole("button", { name: "Save" }).click();
  await expect.poll(async () => (await answer(page, "/projects/passing")).quota).toMatchObject({ cpu: "3", databases: 10 });
  await page.getByRole("button", { name: "Delete project" }).click();
  await page.getByLabel(/to confirm/).fill("passing");
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete project" }).click();
  await expect(page.getByText("passing is being deleted")).toBeVisible();
});

test("an owner gives a Catalyst group a role in their project, and nothing that is for administrators", async ({ page, browser }) => {
  await signIn(page, "owner", "/projects/people");
  await page.getByRole("link", { name: "Project settings" }).click();
  await expect(page.getByRole("region", { name: "Access" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Quota" })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Administration" })).toHaveCount(0);
  await accessible(page);
  const other = await (await browser.newContext()).newPage();
  await signIn(other, "viewer", "/projects/people");
  await expect(other.getByRole("heading", { name: "There is no project people" })).toBeVisible();
  await page.getByLabel("Viewers").fill("Support");
  await page.getByRole("region", { name: "Access" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved")).toBeVisible();
  await other.reload();
  await expect(other.getByText("You are a viewer in this project.")).toBeVisible();
  await other.goto("/projects/people/settings");
  await expect(other.getByRole("heading", { name: "These settings are for owners" })).toBeVisible();
  await other.goto("/administration/limits");
  await expect(other.getByRole("heading", { name: "This is for platform administrators" })).toBeVisible();
});

test("the usage page has totals, the peak of each month and the storage of backups, and exports them", async ({ page }) => {
  await signIn(page, "admin", "/administration/usage");
  await expect(page.getByRole("region", { name: "Databases" })).toContainText(/[1-9]/);
  const november = page.getByRole("row", { name: /Nov 2026/ });
  await expect(november).toContainText("60");
  await expect(november).toContainText("31.5 CPU");
  await expect(november).toContainText("3 TiB");
  await accessible(page);
  const waiting = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export the peaks of each month" }).click();
  const file = await waiting;
  expect(file.suggestedFilename()).toMatch(/^isotope-usage-\d{4}-\d\d-\d\d\.csv$/);
  const text = await (await file.createReadStream()).toArray();
  expect(Buffer.concat(text).toString()).toContain("2026-11,60,31.5,67645734912,3298534883328");
});
