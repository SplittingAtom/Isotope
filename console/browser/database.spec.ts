import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const choose = async (page: Page, field: string, option: string | RegExp) => {
  await page.getByRole("combobox", { name: field, exact: true }).click();
  await page.getByRole("option", { name: option }).click();
};
const read = async (page: Page, database: string) => (await page.request.get(`/api/v1/projects/${database.replace("/", "/databases/")}`)).json();

test("a member creates a Standard and a Vector database in each shape", async ({ page }) => {
  await signIn(page, "member", "/projects/new");
  await page.getByRole("link", { name: "Create database" }).click();
  await accessible(page);
  for (const [name, flavor, shape] of [
    ["one", "Standard", "Single"],
    ["two", "Standard", "Highly available"],
    ["three", "Vector", "Single"],
    ["four", "Vector", "Highly available"],
  ] as const) {
    await page.goto("/create?project=new");
    await page.getByLabel("Name").fill(name);
    await page.getByRole("radio", { name: flavor }).click();
    await page.getByRole("radio", { name: shape }).click();
    await page.getByLabel("Storage in GiB").fill("1");
    await choose(page, "Version", "Postgres 18");
    await page.getByRole("button", { name: "Create database" }).click();
    await expect(page.getByRole("heading", { level: 1, name })).toBeVisible();
    await expect(page.getByRole("status").filter({ hasText: "Ready" })).toBeVisible();
    await expect(page.getByText(`${name}-pooled`).first()).toBeVisible();
    expect(await read(page, `new/${name}`)).toMatchObject({ flavor: flavor.toLowerCase(), shape: shape.toLowerCase().replace(" ", "-"), storage: "1Gi", preset: "small", postgres: { version: "18" } });
  }
  await accessible(page);
});

test("more than the quota is refused with what was requested and what is available", async ({ page }) => {
  await signIn(page, "member", "/projects/tight");
  await page.getByRole("link", { name: "Create database" }).click();
  await page.getByLabel("Name").fill("big");
  await page.getByLabel("Storage in GiB").fill("50");
  await expect(page.getByRole("row", { name: /^Storage/ })).toContainText("50 GiB20 GiB, which is not enough20 GiB");
  await page.getByRole("button", { name: "Create database" }).click();
  await expect(page.getByText(/storage: 50Gi requested, 20Gi available of 20Gi/)).toBeVisible();
  await accessible(page);
  // What was filled in is still there, to put right.
  await page.getByLabel("Storage in GiB").fill("0");
  await page.getByLabel("Name").fill("Not A Name");
  await page.getByRole("button", { name: "Create database" }).click();
  await expect(page.getByLabel("Name")).toHaveAccessibleDescription(/lowercase/);
  await expect(page).toHaveURL(/create/);
});

test("every setting can be changed, and a restart is asked about first", async ({ page }) => {
  test.slow(); // Eight changes, one after the other.
  await signIn(page, "owner", "/projects/tune/databases/tuned");
  await expect(page.getByRole("status").filter({ hasText: "Ready" })).toBeVisible();
  await page.getByRole("link", { name: "Settings" }).click();
  await accessible(page);
  const section = (name: string) => page.getByRole("region", { name, exact: true });
  const save = async (name: string, restarts: boolean) => {
    await expect(section(name).getByRole("button", { name: "Save" })).toBeEnabled();
    await section(name).getByRole("button", { name: "Save" }).click();
    if (restarts) {
      await expect(page.getByRole("alertdialog", { name: "This restarts the database" })).toBeVisible();
      await accessible(page);
      await page.getByRole("button", { name: "Save and restart" }).click();
    }
    await expect(page.getByText("Saved").last()).toBeVisible();
    await expect(section(name).getByRole("button", { name: "Save" })).toBeDisabled();
    await expect(page.getByText("A change is running")).toHaveCount(0);
  };

  await choose(page, "Size", /Medium/);
  await save("Size", true);
  await page.getByLabel("Storage in GiB").fill("2");
  await page.getByRole("switch", { name: "Automatic growth" }).click();
  await page.getByLabel("Grow up to, in GiB").fill("6");
  await save("Storage", false);
  await choose(page, "Shape", "Highly available");
  await choose(page, "Read replicas", "1");
  await save("Shape", false);
  await page.getByLabel("Days to keep backups").fill("400");
  await section("Backups").getByRole("button", { name: "Save" }).click();
  await expect(page.getByLabel("Days to keep backups")).toHaveAccessibleDescription(/at most 35 days/);
  await page.getByLabel("Days to keep backups").fill("14");
  await save("Backups", false);
  await choose(page, "Day", "Saturday");
  await page.getByLabel("Start, in UTC").fill("03:30");
  await save("Maintenance window", false);
  await page.getByRole("switch", { name: "Deletion protection" }).click();
  await expect(page.getByText("Deletion protection is off")).toBeVisible();
  expect(await read(page, "tune/tuned")).toMatchObject({
    preset: "medium",
    storage: "2Gi",
    storageGrowthLimit: "6Gi",
    shape: "highly-available",
    readReplicas: 1,
    backup: { retentionDays: 14 },
    maintenanceWindow: { day: "saturday", startUTC: "03:30" },
    deletionProtection: false,
  });

  await page.getByRole("button", { name: "Stop" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Stopped" })).toBeVisible();
  await page.getByRole("button", { name: "Start" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Ready" })).toBeVisible();
});

test("deleting takes the name, and is refused while deletion protection is on", async ({ page }) => {
  await signIn(page, "member", "/create?project=new");
  await page.getByLabel("Name").fill("mistake");
  await page.getByLabel("Storage in GiB").fill("1");
  await page.getByRole("button", { name: "Create database" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Ready" })).toBeVisible();
  await page.getByRole("link", { name: "Settings" }).click();
  const remove = page.getByRole("region", { name: "Delete", exact: true }).getByRole("button");
  const protection = page.getByRole("switch", { name: "Deletion protection" });
  await protection.click();
  await expect(remove).toBeDisabled();
  await expect(remove).toHaveAccessibleDescription(/Deletion protection is on/);
  const refused = await page.request.delete("/api/v1/projects/new/databases/mistake");
  expect(refused.status()).toBe(409);
  await expect(protection).toBeEnabled();
  await protection.click();

  await expect(remove).toBeEnabled();
  await remove.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("alertdialog", { name: "Delete mistake?" });
  await accessible(page);
  await expect(dialog.getByRole("button", { name: "Delete database" })).toBeDisabled();
  await dialog.getByRole("textbox").fill("mistak");
  await page.keyboard.press("Enter");
  await expect(dialog.getByRole("button", { name: "Delete database" })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(remove).toBeFocused();
  await page.keyboard.press("Enter");
  await dialog.getByRole("textbox").fill("mistake");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("row", { name: /mistake/ })).toContainText("Deleting");
});

test("a viewer can look at a database, and change nothing", async ({ page }) => {
  await signIn(page, "viewer", "/projects/shop/databases/orders");
  await expect(page.getByText("orders-pooled").first()).toBeVisible();
  await expect(page.getByRole("button", { name: /Stop|Start/ })).toHaveCount(0);
  await page.getByRole("link", { name: "Settings" }).click();
  await expect(page.getByText("You can look at these settings.")).toBeVisible();
  await expect(page.getByRole("button", { name: /Save|Delete/ })).toHaveCount(0);
  for (const control of await page.locator("main").locator("input:not([aria-hidden]), [role=combobox], [role=switch]").all()) await expect(control).toBeDisabled();
  await page.goto("/create");
  await expect(page.getByRole("heading", { name: "You cannot create databases yet" })).toBeVisible();
});

test("a database is created from the keyboard", async ({ page }) => {
  await signIn(page, "member", "/create?project=new");
  await page.getByLabel("Name").focus();
  await page.keyboard.type("typed");
  await page.keyboard.press("Tab");
  await expect(page.getByRole("radio", { name: "Standard" })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("radio", { name: "Vector" })).toBeChecked();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Tab");
  await expect(page.getByRole("combobox", { name: "Size" })).toBeFocused();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Control+a");
  await page.keyboard.type("1");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "typed" })).toBeVisible();
});
