import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const connect = "/projects/connect/databases/desk/connect";
const region = (page: Page, name: string) => page.getByRole("region", { name, exact: true });

test("a member gives an application a credential, replaces its password and revokes it", async ({ page }) => {
  await signIn(page, "owner", "/projects/connect/databases/desk");
  await expect(page.getByRole("status").filter({ hasText: "Ready" })).toBeVisible();
  await page.getByRole("link", { name: "Connect", exact: true }).click();
  await expect(region(page, "Addresses inside the cluster")).toContainText("desk-pooled.iso-connect.svc");
  await accessible(page);

  await page.getByRole("button", { name: "Issue a credential" }).click();
  await page.getByLabel("Name", { exact: true }).fill("storefront-app");
  // Only what is admitted is on offer.
  await page.getByRole("combobox", { name: "Namespace of the application" }).click();
  await expect(page.getByRole("option", { name: "storefront" })).toBeVisible();
  await expect(page.getByRole("option", { name: "not-admitted" })).toHaveCount(0);
  await page.getByRole("option", { name: "storefront" }).click();
  await accessible(page);
  await page.getByRole("button", { name: "Issue credential" }).click();
  await expect(page.getByText("The Secret is storefront-app in storefront")).toBeVisible();
  const row = page.getByRole("row", { name: /storefront-app/ });
  await expect(row).toContainText("Secret storefront-app in storefront");
  await expect(row).toContainText("Ready");

  await page.getByRole("button", { name: "Rotate storefront-app" }).click();
  await accessible(page);
  await page.getByRole("button", { name: "Replace password" }).click();
  await expect(page.getByText("storefront-app has a new password")).toBeVisible();
  await page.getByRole("button", { name: "Revoke storefront-app" }).click();
  await page.getByRole("button", { name: "Revoke credential" }).click();
  await expect(row).toHaveCount(0);
});

test("one click opens a database to where the person is, and shows a connection string once", async ({ page, browser }) => {
  test.slow(); // Three changes, one after the other.
  await signIn(page, "member", connect);
  const outside = region(page, "Your own computer");
  // A member who did not create the database looks, and changes nothing.
  await expect(outside).toContainText("An owner of the project, or the member who created the database, can switch it on.");
  await expect(outside.getByRole("button")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Issue a credential" })).toHaveCount(0);

  await page.context().clearCookies();
  await signIn(page, "owner", connect);
  await expect(outside).toContainText("Access from outside is off, so a desktop tool cannot connect.");
  await expect(page.getByText("postgresql://")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Show me a connection string" })).toHaveCount(0);

  await outside.getByRole("button", { name: /^Add my current address/ }).click();
  await expect(outside).toContainText("desk.connect.db.example.com:443");
  await expect(outside.getByRole("list", { name: "Allowed addresses" })).toContainText("where you are now");
  const saved = await (await page.request.get("/api/v1/projects/connect/databases/desk")).json();
  expect(saved.exposure).toEqual({ external: true, allowedAddresses: ["127.0.0.1/32"] });

  await expect(page.getByRole("button", { name: "Show me a connection string" })).toBeEnabled();
  await accessible(page);
  await page.getByRole("button", { name: "Show me a connection string" }).click();
  const line = page.getByTestId("connection-string");
  await expect(line).toContainText(/^postgresql:\/\/.+@desk\.connect\.db\.example\.com:443\/desk\?sslmode=require$/);
  await accessible(page);
  const password = new URL((await line.textContent()) ?? "").password;
  await page.reload();
  await expect(page.getByRole("button", { name: "Show me a connection string" })).toBeVisible();
  expect(await page.content()).not.toContain(password);

  await page.getByLabel("Another address, or a range").fill("somewhere");
  await outside.getByRole("button", { name: "Add", exact: true }).click();
  await expect(outside.getByRole("alert")).toContainText("a range such as 203.0.113.7/32");
  await page.getByLabel("Another address, or a range").fill("203.0.113.9");
  await outside.getByRole("button", { name: "Add", exact: true }).click();
  await expect(outside.getByRole("button", { name: "Remove 203.0.113.9" })).toBeEnabled();

  // An administrator can be a superuser for a while, after typing the database's name.
  await expect(region(page, "Superuser access")).toHaveCount(0);
  const admin = await (await browser.newContext()).newPage();
  await signIn(admin, "admin", connect);
  const emergency = region(admin, "Superuser access");
  await emergency.getByLabel("Ends after, in hours").fill("25");
  await expect(emergency.getByRole("button", { name: "Become a superuser" })).toBeDisabled();
  await emergency.getByLabel("Ends after, in hours").fill("2");
  await accessible(admin);
  await emergency.getByRole("button", { name: "Become a superuser" }).click();
  const asked = admin.getByRole("alertdialog", { name: "Become a superuser of desk?" });
  await expect(asked.getByRole("button", { name: "Become a superuser" })).toBeDisabled();
  await asked.getByLabel("Type desk to confirm").fill("desk");
  await accessible(admin);
  await admin.keyboard.press("Enter");
  await expect(emergency.getByTestId("connection-string")).toContainText(/^postgresql:\/\/cred_superuser-.+@desk\.connect\.db/);
  await emergency.getByRole("button", { name: "Done" }).click();
  await admin.getByRole("button", { name: /^Revoke superuser-/ }).click();
  await admin.getByRole("button", { name: "Revoke credential" }).click();
  await expect(admin.getByRole("alertdialog")).toHaveCount(0); // Nothing behind it is there for a reader until then.
  await expect(admin.getByRole("row", { name: /superuser-/ })).toHaveCount(0);
  await admin.getByRole("link", { name: "History", exact: true }).click();
  await expect(admin.getByRole("row", { name: /^End of superuser access/ })).toContainText("was revoked before its time");
  await expect(admin.getByRole("row", { name: /^Superuser access/ })).toContainText("ends at");
  await accessible(admin);
  await admin.context().close();

  await outside.getByRole("button", { name: "Switch off access from outside" }).click();
  await accessible(page);
  await page.getByRole("button", { name: "Switch off", exact: true }).click();
  await expect(outside).toContainText("Access from outside is off");
  await expect(page.getByText("desk.connect.db.example.com")).toHaveCount(0);
});
