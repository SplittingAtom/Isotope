import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const seen = "/projects/watch/databases/seen";
const choose = async (page: Page, label: string, option: string) => {
  await page.getByRole("combobox", { name: label }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
};

test("a viewer sees the seven series, as charts and as tables", async ({ page }) => {
  await signIn(page, "viewer", `${seen}/metrics`);
  for (const [name, latest] of [
    ["CPU", /CPU ?seen-1.*CPU ?seen-2/],
    ["Memory", /MiB ?seen-1.*MiB ?seen-2/],
    ["Storage", /MiB ?seen-1/],
    ["Connections", /seen-1.*2 ?seen-2/],
    ["Transactions", /\/s ?seen-1/],
    ["Replication lag", /m?s ?seen-2/],
    ["Recoverable window", /3 d/],
  ] as const) {
    const panel = page.getByRole("region", { name, exact: true });
    await expect(panel.getByRole("list", { name: "Latest values" })).toHaveText(latest);
    await expect(panel.locator(".recharts-line-curve").first()).toBeVisible();
  }
  await accessible(page);

  // Pointing at one chart reads the same moment in all of them, and so do the arrow keys.
  const cpu = page.getByRole("region", { name: "CPU", exact: true });
  await cpu.locator(".recharts-surface").first().hover();
  await expect(cpu.locator(".recharts-tooltip-wrapper")).toContainText("seen-2");
  await expect(page.getByRole("region", { name: "Memory", exact: true }).locator(".recharts-tooltip-wrapper")).toContainText("MiB");

  await choose(page, "Time", "Last 7 days");
  await page.getByRole("switch", { name: "As tables" }).click();
  await expect(page.getByRole("region", { name: "Connections, as a table" }).getByRole("columnheader")).toHaveText(["Time", "seen-1", "seen-2"]);
  await accessible(page);
});

test("a viewer sees the statements that took the most", async ({ page }) => {
  await signIn(page, "viewer", `${seen}/queries`);
  const lamps = page.getByRole("row", { name: /select \$1 as lamps/ });
  await expect(lamps).toContainText("cred_shop");
  await expect(lamps.getByRole("cell").first()).toHaveText("2");
  await page.getByRole("button", { name: "Show all of it" }).first().click();
  await expect(page.getByRole("button", { name: "Show less" })).toHaveAttribute("aria-expanded", "true");
  await accessible(page);
  await choose(page, "Most by", "Runs");
  await expect(page.getByRole("row").nth(1)).toContainText("lamps");
});

test("a viewer reads the log, and only its errors", async ({ page }) => {
  await signIn(page, "viewer", `${seen}/logs`);
  const log = page.getByRole("list", { name: "Log, latest first" });
  await expect(log.getByRole("listitem").first()).toContainText('relation "lost" does not exist');
  await expect(log).toContainText("checkpoint complete");
  await expect(log).not.toContainText("Hunter2");
  await accessible(page);
  await choose(page, "Show", "Errors");
  await expect(log).not.toContainText("checkpoint complete");
  await expect(log).toContainText("42P01");
  await choose(page, "Instance", "seen-1");
  await expect(log).toContainText("seen-1");
});

test("a viewer sees who did what, and through which agent", async ({ page }) => {
  await signIn(page, "viewer", `${seen}/history`);
  const rows = page.getByRole("table").getByRole("row");
  await expect(rows.filter({ hasText: "Create" })).toContainText(/Done.*Person admin/);
  await expect(rows.filter({ hasText: "Resize" })).toContainText(/Done.*Person owner.*Through the agent coding agent/);
  await expect(rows.filter({ hasText: "Create" })).not.toContainText("agent");
  await accessible(page);
});

test("the audit trail of a project is for everybody in it, and the whole one for administrators", async ({ page, browser }) => {
  await signIn(page, "viewer", "/projects/watch");
  await page.getByRole("link", { name: "Audit trail" }).click();
  await expect(page.getByRole("heading", { name: "Audit trail of watch" })).toBeVisible();
  const rows = page.getByRole("region", { name: "Audit trail" }).getByRole("row");
  await expect(rows.filter({ hasText: "Create database" })).toContainText(/seen.*Done.*Person admin/);
  await expect(rows.filter({ hasText: "Through the agent coding agent" }).first()).toContainText(/Update database.*seen.*Done.*Person owner/);
  await accessible(page);

  const admin = await (await browser.newContext()).newPage();
  await signIn(admin, "admin", "/administration");
  await admin.getByRole("link", { name: "Audit trail" }).click();
  const whole = admin.getByRole("region", { name: "Audit trail" }).getByRole("row");
  await expect(whole.nth(1)).toBeVisible();
  while (await admin.getByRole("button", { name: "Show earlier ones" }).isVisible()) {
    const before = await whole.count();
    await admin.getByRole("button", { name: "Show earlier ones" }).click();
    await expect.poll(() => whole.count()).toBeGreaterThan(before);
  }
  await expect(whole.filter({ hasText: "Create object store" }).first()).toContainText("Done");
  await expect(whole.filter({ hasText: "Create database" }).filter({ hasText: "watch / seen" })).toHaveCount(1);
  await accessible(admin);
  await admin.context().close();
});
