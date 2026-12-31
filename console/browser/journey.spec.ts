import type { Page } from "@playwright/test";
import { expect, signIn, test } from "./site";

const operator = { timeout: 300_000 }; // Real databases start, stop and are copied here.
const tab = (page: Page, name: string) => page.getByRole("navigation", { name: "Database" }).getByRole("link", { name, exact: true }).click();
const ready = (page: Page) => expect(page.getByRole("status").filter({ hasText: "Ready" }).first()).toBeVisible(operator);

async function sql(page: Page, statement: string, changing: boolean) {
  await page.getByRole("textbox", { name: "SQL" }).fill(statement);
  const allow = page.getByRole("switch", { name: "Allow changes" });
  if ((await allow.isChecked()) !== changing) await allow.click();
  await page.getByRole("button", { name: "Run", exact: true }).click();
  const result = page.getByRole("region", { name: "Result" });
  await expect(result).toContainText(" in ");
  return result;
}

// ac-23. test/chart/journeys_test.go runs it, against an installation that nobody has used yet.
test("from a fresh installation to a restored database, with a browser and nothing else @journey", async ({ page, browser }) => {
  test.setTimeout(1_500_000);
  const { STORE_ADDRESS = "", STORE_KEY = "", STORE_SECRET = "" } = process.env;

  await signIn(page, "admin");
  await expect(page.getByRole("heading", { name: "Set up Isotope" })).toBeVisible();
  await page.goto("/create");
  await page.getByRole("link", { name: "Set up an object store" }).click();
  await page.getByLabel("Address").fill(STORE_ADDRESS);
  await page.getByLabel("Bucket").fill("backups");
  await page.getByLabel("Region, optional").fill("us-east-1");
  await page.getByLabel("Access key").fill(STORE_KEY);
  await page.getByLabel("Secret key").fill(STORE_SECRET);
  await page.getByRole("button", { name: "Test and register" }).click();
  await page.getByRole("button", { name: "Use main for default" }).click();
  await expect(page.getByRole("heading", { name: "Isotope is ready" })).toBeVisible();
  await page.getByRole("link", { name: "default", exact: true }).click();
  await page.getByLabel("Members").fill("Shop");
  await page.getByRole("region", { name: "Access" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved").first()).toBeVisible();
  await page.goto("/setup");
  await page.getByRole("link", { name: "Choose namespaces" }).click();
  await page.getByRole("switch", { name: "web" }).click();
  await expect(page.getByText("web can receive credentials")).toBeVisible();

  const member = await (await browser.newContext()).newPage();
  await signIn(member, "member");
  await member.getByRole("link", { name: "Create database" }).click();
  await member.getByLabel("Name").fill("first");
  await member.getByLabel("Storage in GiB").fill("1");
  await member.getByRole("button", { name: "Create database" }).click();
  await ready(member);

  await tab(member, "Connect");
  await member.getByRole("button", { name: "Issue a credential" }).click();
  await member.getByLabel("Name", { exact: true }).fill("first-app");
  await member.getByRole("combobox", { name: "Namespace of the application" }).click();
  await member.getByRole("option", { name: "web" }).click();
  await member.getByRole("button", { name: "Issue credential" }).click();
  await expect(member.getByRole("row", { name: /first-app/ })).toContainText("Ready", { timeout: 60_000 });

  await tab(member, "SQL");
  await sql(member, "create table notes as select n, 'note ' || n as body from generate_series(1, 3) n", true);
  await expect(await sql(member, "select body from notes order by n", false)).toContainText("note 3");

  // A mistake, and the way back from it. Before the first backup is done there is none.
  await tab(member, "Backups");
  const window = member.getByRole("region", { name: "Recoverable window" });
  await expect(window.getByRole("button", { name: "Restore" })).toBeEnabled(operator);
  await tab(member, "SQL");
  await member.waitForTimeout(3_000);
  const before = await member.evaluate(() => {
    const now = new Date();
    return new Date(now.getTime() - now.getTimezoneOffset() * 60_000).toISOString().slice(0, 19);
  });
  await member.waitForTimeout(3_000);
  await expect(await sql(member, "delete from notes", true)).toContainText("DELETE 3");
  await tab(member, "Backups");
  await member.getByRole("button", { name: "Back up now" }).click();
  await member.getByLabel("Name").fill("after-the-mistake");
  await member.getByRole("button", { name: "Back up", exact: true }).click();
  await expect(member.getByRole("region", { name: "Named backups" }).getByRole("row", { name: /after-the-mistake/ })).toContainText("Ready", operator);
  await window.getByRole("button", { name: "Restore" }).click();
  const dialog = member.getByRole("dialog", { name: "Restore first" });
  await dialog.getByLabel("Name of the new database").fill("second");
  await dialog.getByRole("radio", { name: "A point in time" }).click();
  await dialog.getByLabel("Point in time", { exact: true }).fill(before);
  await dialog.getByRole("button", { name: "Make the database" }).click();
  const made = member.getByRole("region", { name: "Databases made from it" });
  await expect(made.getByRole("row", { name: /second/ })).toContainText("Ready", operator);
  await made.getByRole("link", { name: "second" }).click();
  await ready(member);
  await tab(member, "SQL");
  await expect(await sql(member, "select body from notes order by n", false)).toContainText("note 3");

  for (const name of ["first", "second"]) {
    await member.goto(`/projects/default/databases/${name}/settings`);
    await member.getByRole("region", { name: "Delete", exact: true }).getByRole("button").click();
    const remove = member.getByRole("alertdialog", { name: `Delete ${name}?` });
    await remove.getByRole("textbox").fill(name);
    await remove.getByRole("button", { name: "Delete database" }).click();
    await expect(member.getByRole("link", { name, exact: true })).toHaveCount(0, operator);
  }
});
