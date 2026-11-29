const { test, expect } = require("./fixtures");

test("/timeline displays September 2026", async ({ page }) => {
  await page.goto("/timeline");
  await expect(page.locator("#gallery h1")).toHaveText("September 2026");
});

test("/timeline displays exactly one photo taken on 12 Sep 2026", async ({ page }) => {
  await page.goto("/timeline");
  const photos = page.locator("#gallery .photo");
  await expect(photos).toHaveCount(1);
  await expect(photos.first()).toContainText("12 Sep 2026");
});

test("/timeline/2025/02 displays exactly two photos", async ({ page }) => {
  await page.goto("/timeline/2025/02");
  await expect(page.locator("#gallery h1")).toHaveText("February 2025");
  await expect(page.locator("#gallery .photo")).toHaveCount(2);
});
