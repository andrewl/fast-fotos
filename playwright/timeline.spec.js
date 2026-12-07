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

test("mobile timeline selects a month and keeps it selected", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/timeline");
  const months = page.getByLabel("Timeline", { exact: true });
  await expect(months).toBeVisible();
  await expect(page.locator("main > aside")).toBeHidden();
  await expect(months).toHaveValue("/timeline/2026/09");
  await months.selectOption({ label: "February 2025 (2)" });
  await expect(page).toHaveURL(/\/timeline\/2025\/02$/);
  await expect(page.locator("#gallery h1")).toHaveText("February 2025");
  await expect(months).toHaveValue("/timeline/2025/02");
});

test("desktop timeline retains the sidebar", async ({ page }) => {
  await page.goto("/timeline");
  await expect(page.getByLabel("Timeline", { exact: true })).toBeHidden();
  await expect(page.locator("main > aside")).toBeVisible();
});

test("find similar photos navigates from a photo to its results", async ({ page }) => {
  await page.goto("/timeline/2025/02/photo/4");
  await page.getByRole("link", { name: "Find similar photos" }).click();
  await expect(page).toHaveURL(/\/similar\/4$/);
  await expect(page.locator("#gallery h1")).toHaveText("Similar to");
  await expect(page.locator("#gallery .photo").first()).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(/\/timeline\/2025\/02\/photo\/4$/);
});
