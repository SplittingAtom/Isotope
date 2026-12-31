import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const till = "/projects/query/databases/till";
const editor = (page: Page) => page.getByRole("textbox", { name: "SQL" });
const result = (page: Page) => page.getByRole("region", { name: "Result" });
const write = async (page: Page, statement: string) => {
  await editor(page).click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText(statement);
  // What it offers to complete would cover what comes next.
  await expect(async () => {
    await page.keyboard.press("Escape");
    await expect(page.getByRole("listbox")).toHaveCount(0, { timeout: 300 });
  }).toPass();
};

test("a member runs a query against a private database, with nothing to set up", async ({ page }) => {
  await signIn(page, "member", `${till}/connect`);
  await page.getByRole("link", { name: "run SQL here" }).click();
  await expect(page.getByText("up to 1,000 rows and 30 seconds")).toBeVisible();
  await write(page, "select id, what, note from sales where id < 3 order by id");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(result(page)).toContainText("2 rows in");
  await expect(result(page).getByRole("columnheader")).toHaveText(["idint4", "whattext", "notetext"]);
  await expect(result(page).getByRole("row").nth(2).getByRole("cell")).toHaveText(["2", "lamp 2", "null"]);
  await accessible(page);

  // It is on record, and what was typed is still there after a look at something else.
  const before = page.getByRole("region", { name: "Statements before" }).first();
  await expect(before.getByRole("row").nth(1)).toContainText("Person member");
  await page.getByRole("link", { name: "Logs", exact: true }).click();
  await page.getByRole("link", { name: "SQL", exact: true }).click();
  await expect(editor(page)).toContainText("where id < 3");
});

test("the page is no wider than a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await signIn(page, "owner", `${till}/sql`);
  await expect(page.getByRole("region", { name: "Statements before" }).first()).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
});

test("a result that the limit cuts short says so", async ({ page }) => {
  await signIn(page, "member", `${till}/sql`);
  await write(page, "select * from sales");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page)).toContainText("There is more. The result was cut short after 1000 rows");
  await expect(result(page).getByRole("row")).toHaveCount(101);
  await result(page).getByRole("button", { name: "Show more rows" }).click();
  await expect(result(page).getByRole("row")).toHaveCount(601);
});

test("a refused change says who can allow it, and then it is allowed", async ({ page, browser }) => {
  await signIn(page, "member", `${till}/sql`);
  await expect(page.getByRole("switch", { name: "Allow changes" })).toHaveCount(0);
  await write(page, "update sales set note = 'sold' where id = 7");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page).getByRole("alert")).toContainText("whoever manages it can let you change data too");
  await accessible(page);

  const other = await browser.newContext();
  const owner = await other.newPage();
  await signIn(owner, "owner", `${till}/settings`);
  const writers = owner.getByRole("region", { name: "Who may change data with SQL" });
  await writers.getByLabel("Their email addresses").fill("member");
  await writers.getByRole("button", { name: "Save" }).click();
  await expect(writers).toContainText("is not an email address");
  await writers.getByLabel("Their email addresses").fill("member@example.com");
  await writers.getByRole("button", { name: "Save" }).click();
  await expect(owner.getByText("Saved", { exact: true })).toBeVisible();
  await other.close();

  await page.reload();
  await write(page, "update sales set note = 'sold' where id = 7");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page).getByRole("alert")).toContainText("run it again with changes allowed");
  await page.getByRole("switch", { name: "Allow changes" }).click();
  await expect(page.getByText("takes effect at once")).toBeVisible();
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page)).toContainText("UPDATE 1 in");
  await write(page, "drop table sales");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page).getByRole("alert")).toContainText("and not its tables");
});

test("a mistake is shown where it is, a selection runs alone, and a long query can be cancelled", async ({ page }) => {
  await signIn(page, "member2", `${till}/sql`);
  await write(page, "select count(*) from sales where whta = 'lamp 1'");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(result(page).getByRole("alert")).toContainText('column "whta" does not exist', { ignoreCase: true });
  await page.getByRole("button", { name: "Go to where it is" }).click();
  await expect(editor(page)).toBeFocused();
  // The cursor is in front of the word, so this repairs it.
  for (let i = 0; i < 4; i++) await page.keyboard.press("Delete");
  await page.keyboard.insertText("what");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(result(page).getByRole("cell")).toHaveText(["1"]);

  await write(page, "select 11 as eleven\nselect 12 as twelve");
  await page.keyboard.press("Shift+Home");
  await page.getByRole("button", { name: "Run the selection" }).click();
  await expect(result(page).getByRole("cell")).toHaveText(["12"]);

  // Tab leaves the editor.
  await editor(page).focus();
  await page.keyboard.press("Tab");
  await expect(page.getByRole("button", { name: /^Run/ })).toBeFocused();

  await write(page, "select pg_sleep(25)");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(result(page)).toContainText("You cancelled it.");
  await page.getByRole("button", { name: "Use again" }).nth(1).click();
  await expect(editor(page)).toContainText("select 12 as twelve");
});

test("a viewer hears that SQL needs another role", async ({ page }) => {
  await signIn(page, "viewer", `${till}/sql`);
  await expect(page.getByRole("heading", { name: "You cannot run SQL here" })).toBeVisible();
  await accessible(page);
});
