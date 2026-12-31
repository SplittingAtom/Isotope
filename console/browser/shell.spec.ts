import { accessible, expect, signIn, test } from "./site";

test("a person signs in at Catalyst, lands on the page they asked for, and signs out", async ({ page, baseURL }) => {
  await signIn(page, "member", "/projects/shop?q=ord");
  await expect(page.getByRole("heading", { level: 1, name: "shop" })).toBeVisible();
  expect(page.url()).toBe(`${baseURL}/projects/shop?q=ord`);
  await expect(page.getByRole("row", { name: /orders/ })).toBeVisible();
  expect(await page.evaluate(() => document.cookie)).toBe("");

  await page.getByRole("button", { name: "Account: Person member" }).click();
  await page.getByRole("menuitem", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { name: "You are signed out" })).toBeVisible();
  await accessible(page);
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Sign in to Catalyst" })).toBeVisible();
});

test("a sign-in that is cancelled says so, and does not go round in circles", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByText("The sign-in was cancelled at Catalyst.")).toBeVisible();
  await page.getByRole("button", { name: "Sign in with Catalyst" }).click();
  await expect(page.getByRole("heading", { name: "Sign in to Catalyst" })).toBeVisible();
});

test("the list has the status of every database in a person's projects, and no others", async ({ page }) => {
  await signIn(page, "member");
  const row = (name: string) => page.getByRole("row").filter({ has: page.getByRole("rowheader", { name, exact: true }) });
  await expect(row("orders")).toContainText("Ready");
  await expect(row("orders")).toContainText("Highly available");
  await expect(row("slow-search")).toContainText("Creating");
  await expect(row("slow-search")).toContainText("Vector");
  await expect(page.getByText("ledger")).toHaveCount(0);
  await accessible(page);

  await page.goto("/projects/finance");
  await expect(page.getByRole("heading", { name: "There is no project finance" })).toBeVisible();
  await page.goto("/projects/empty");
  await expect(page.getByRole("heading", { name: "No databases yet" })).toBeVisible();
});

test("an administrator sees every project", async ({ page }) => {
  await signIn(page, "admin");
  await expect(page.getByRole("rowheader", { name: "ledger" })).toBeVisible();
});

test("somebody without a project is told how to get into one", async ({ page }) => {
  await signIn(page, "outsider");
  await expect(page.getByRole("heading", { name: "You are not in a project yet" })).toBeVisible();
  await accessible(page);
});

test("a viewer sees nothing that changes anything", async ({ page }) => {
  await signIn(page, "viewer", "/projects/shop");
  await expect(page.getByRole("rowheader", { name: "orders" })).toBeVisible();
  const buttons = await page.getByRole("button").evaluateAll((all) => all.map((b) => b.getAttribute("aria-label") ?? b.textContent));
  await expect(page.getByRole("link", { name: "Create database" })).toHaveCount(0);
  expect(buttons).toEqual(["Go toCtrl K", "Account: Person viewer"]);
  await page.goto("/projects/empty");
  await expect(page.getByText("once a member or an owner of the project has created one")).toBeVisible();
});

test("everything can be done from the keyboard", async ({ page }) => {
  await signIn(page, "member");
  await expect(page.getByRole("rowheader", { name: "orders" })).toBeVisible();
  const focused = page.locator(":focus");

  await page.keyboard.press("Tab");
  await expect(focused).toHaveText("Skip to the page");
  await page.keyboard.press("Enter");
  await expect(page.locator("main")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(focused).toHaveAccessibleName("Create database");
  await page.keyboard.press("Tab");
  await expect(focused).toHaveAccessibleName("Find a database");
  await page.keyboard.type("slow");
  await expect(page.getByRole("rowheader")).toHaveText(["slow-search"]);

  // The project switcher.
  await page.getByRole("combobox", { name: "Project" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("option", { name: "shop" })).toBeVisible();
  await accessible(page);
  await page.keyboard.type("sh");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "shop" })).toBeVisible();

  // The command menu goes to a database, and gives the focus back when it is left.
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Project or database")).toBeFocused();
  await accessible(page);
  await page.keyboard.press("Escape");
  await expect(page.getByPlaceholder("Project or database")).toHaveCount(0);
  await page.keyboard.press("Control+k");
  await expect(page.getByPlaceholder("Project or database")).toBeFocused();
  await page.keyboard.type("orders");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "orders" })).toBeVisible();

  // The account menu, with the themes and the way out.
  await page.getByRole("button", { name: /^Account/ }).focus();
  for (const theme of ["Light", "Dark", "Tokyo Night"]) {
    await page.keyboard.press("Enter");
    const choice = page.getByRole("menuitemradio", { name: theme, exact: true });
    await expect(choice).toBeVisible();
    await choice.focus();
    await page.keyboard.press("Enter");
    await expect(choice).toHaveAttribute("aria-checked", "true");
    await accessible(page);
    await page.keyboard.press("Escape");
    await expect(choice).toHaveCount(0);
    await expect(page.getByRole("button", { name: /^Account/ })).toBeFocused();
    await accessible(page);
  }
  await page.reload();
  await expect(page.locator("html")).toHaveClass(/tokyo-night/);
  await page.getByRole("button", { name: /^Account/ }).focus();
  await page.keyboard.press("Enter");
  await page.keyboard.press("ArrowUp");
  await expect(page.getByRole("menuitem", { name: "Sign out" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("button", { name: "Sign in with Catalyst" })).toBeFocused();
});

test("it fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 740 });
  await signIn(page, "member");
  await expect(page.getByRole("rowheader", { name: "orders" })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(375);
});
