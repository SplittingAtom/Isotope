import type { Page } from "@playwright/test";
import { accessible, expect, signIn, test } from "./site";

const choose = async (page: Page, field: string, option: string) => {
  await page.getByRole("main").getByRole("combobox", { name: field }).click();
  await page.getByRole("option", { name: option, exact: true }).click();
};

/** Uses a tool with nothing but the settings that the page shows. */
async function use(settings: string, tool: string, input: object) {
  const { url, headers } = (JSON.parse(settings) as { mcpServers: { isotope: { url: string; headers: Record<string, string> } } }).mcpServers.isotope;
  const answer = await fetch(url, {
    method: "POST",
    headers: { ...headers, "Content-Type": "application/json", Accept: "application/json, text/event-stream" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: tool, arguments: input } }),
  });
  return { status: answer.status, text: await answer.text() };
}

const create = { project: "shop", name: "by-agent", version: "18", preset: "small", storage: "1Gi" };

test("a person connects an agent with what the page shows, and revokes it", async ({ page }) => {
  await signIn(page, "member");
  await page.getByRole("link", { name: "Agents" }).click();
  await expect(page.getByRole("region", { name: "Address of the MCP server" })).toContainText("/mcp");
  await accessible(page);
  await page.getByLabel("Name").fill("coding agent");
  await choose(page, "Project", "shop");
  await choose(page, "Database", "orders");
  await page.getByRole("button", { name: "Create token" }).click();
  const token = (await page.getByTestId("token").textContent()) ?? "";
  expect(token.length).toBeGreaterThan(20);
  const settings = (await page.getByLabel("Settings", { exact: true }).textContent()) ?? "";
  await accessible(page);
  await choose(page, "Settings for", "VS Code");
  await expect(page.getByLabel("Settings", { exact: true })).toContainText('"servers"');

  // It works, and for that database only.
  expect((await use(settings, "describe_database", { project: "shop", database: "orders" })).text).toContain('"shape":"highly-available"');
  expect((await use(settings, "create_database", create)).text).toContain('"isError":true');

  // It is shown once.
  await page.getByRole("button", { name: "Done" }).click();
  await page.reload();
  await expect(page.getByRole("row", { name: /coding agent/ })).toContainText("shop / orders");
  expect(await page.content()).not.toContain(token);

  await page.getByRole("button", { name: "Revoke coding agent" }).click();
  await page.getByRole("button", { name: "Revoke token" }).click();
  await expect(page.getByRole("row", { name: /coding agent/ })).toHaveCount(0);
  expect((await use(settings, "list_databases", {})).status).toBe(401);
});

test("a token for reading only cannot use a tool that changes something", async ({ page }) => {
  await signIn(page, "member", "/agents");
  await page.getByLabel("Name").fill("watcher");
  await choose(page, "Project", "shop");
  await page.getByRole("switch", { name: "Reading only" }).click();
  await page.getByRole("button", { name: "Create token" }).click();
  const settings = (await page.getByLabel("Settings", { exact: true }).textContent()) ?? "";
  expect((await use(settings, "list_databases", { project: "shop" })).text).toContain('"orders"');
  const refused = await use(settings, "create_database", create);
  expect(refused.text).toContain('"isError":true');
  expect(refused.text).toContain("this access is for reading only");
  await expect(page.getByRole("row", { name: /watcher/ })).toContainText("Read");
});
