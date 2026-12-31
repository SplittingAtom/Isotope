import AxeBuilder from "@axe-core/playwright";
import { test as base, expect, type Page } from "@playwright/test";

export { expect };

/** Any error in the browser's console fails a test: a script that breaks, or one that the content security policy stops. */
export const test = base.extend({
  page: async ({ page }, run) => {
    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (message) => {
      // The browser logs every answer that is an error, those that a test is about too.
      if (message.type() === "error" && !message.text().startsWith("Failed to load resource")) errors.push(message.text());
    });
    await run(page);
    expect(errors).toEqual([]);
  },
});

/** Opens a page of the console, signing in at Catalyst on the way. */
export async function signIn(page: Page, account: string, path = "/") {
  await page.goto(path);
  await expect(page.getByRole("heading", { name: "Sign in to Catalyst" })).toBeVisible();
  await page.getByLabel("Account").fill(account);
  await page.getByRole("button", { name: "Sign in" }).click();
}

/** Checks the page against WCAG 2.1 AA, as far as a program can. */
export async function accessible(page: Page) {
  // A message that is about to go would fade while it is looked at. It stays for as long as the
  // pointer is on it, and what is going already goes first.
  const messages = page.locator("[data-sonner-toaster]");
  const point = (event: string) => messages.evaluateAll((all, event) => all.forEach((one) => one.dispatchEvent(new MouseEvent(event, { bubbles: true, relatedTarget: document.body }))), event);
  await point("mousemove");
  await expect(page.locator('[data-sonner-toast][data-removed="true"]')).toHaveCount(0);
  // What is still fading in has less contrast than it will have. It may begin with the next frame.
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getComputedTiming().endTime !== Infinity).map((a) => a.finished)));
  const { violations } = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  await point("mouseout");
  expect(violations.map(({ id, nodes }) => `${id}: ${nodes.map((n) => n.html).join(" | ")}`)).toEqual([]);
}
