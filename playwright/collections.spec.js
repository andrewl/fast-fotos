const { test, expect } = require("./fixtures");

test("galleries page loads with no galleries", async ({ page }) => {
  await page.goto("/galleries");
  await expect(page.locator("aside")).toContainText("No galleries yet.");
});
