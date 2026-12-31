import { defineConfig } from "@playwright/test";

// Run by "make test-browser", which starts what the console needs and sets CONSOLE_URL.
export default defineConfig({
  testDir: "browser",
  forbidOnly: true,
  workers: 4,
  fullyParallel: true,
  timeout: 45_000,
  expect: { timeout: 15_000 },
  reporter: "list",
  use: { baseURL: process.env.CONSOLE_URL, trace: "retain-on-failure" },
});
