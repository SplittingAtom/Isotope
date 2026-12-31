import { accessible, expect, signIn, test } from "./site";

test("a new installation is set up with a browser and nothing else @fresh", async ({ page, browser }) => {
  const other = await (await browser.newContext()).newPage();
  await signIn(page, "admin");
  await expect(page.getByRole("heading", { name: "Set up Isotope" })).toBeVisible();
  await accessible(page);

  // Until then, the create screen names what is missing and links to it.
  await page.goto("/create");
  await expect(page.getByText("No project of yours has an object store for its backups.")).toBeVisible();
  await accessible(page);
  await page.getByRole("link", { name: "Set up an object store" }).click();

  await page.getByLabel("Bucket").fill("backups");
  await page.getByLabel("Access key").fill("good");
  await page.getByLabel("Secret key").fill("good");
  await page.getByRole("button", { name: "Test and register" }).click();
  await page.getByRole("button", { name: "Use main for default" }).click();
  await expect(page.getByRole("heading", { name: "Isotope is ready" })).toBeVisible();
  await expect(page.getByRole("listitem", { name: "Check what databases are made of" })).toContainText("Small (0.5 CPU, 1 GiB)");
  await accessible(page);

  // People get in through a Catalyst group.
  await page.getByRole("link", { name: "default", exact: true }).click();
  await page.getByLabel("Members").fill("Shop");
  await page.getByRole("region", { name: "Access" }).getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Saved").first()).toBeVisible();
  await page.goto("/setup");
  await page.getByRole("link", { name: "Choose namespaces" }).click();
  await page.getByRole("switch", { name: "default" }).click();
  await expect(page.getByText("default can receive credentials")).toBeVisible();

  await signIn(other, "member");
  await other.getByRole("link", { name: "Create database" }).click();
  await other.getByLabel("Name").fill("first");
  await other.getByRole("button", { name: "Create database" }).click();
  await expect(other.getByRole("status").filter({ hasText: "Ready" })).toBeVisible({ timeout: 30_000 });
});

test("setup is for administrators", async ({ page }) => {
  await signIn(page, "member", "/setup");
  await expect(page.getByRole("heading", { name: "This is for platform administrators" })).toBeVisible();
});
