const { test, expect } = require("./fixtures");

// Ticks the checkbox of the 9 Feb 2025 photo on /timeline/2025/02 and waits for the server to record it.
async function select9Feb2025(page) {
  await page.goto("/timeline/2025/02");
  const photo = page.locator("#gallery .photo", { hasText: "9 Feb 2025" });
  await expect(photo).toHaveCount(1);
  const saved = page.waitForResponse((response) =>
    response.url().endsWith("/selection") && response.request().method() === "POST");
  await photo.locator("[data-photo-selection]").check();
  await saved;
}

test("a photo selected on the timeline appears on /selected", async ({ page }) => {
  await select9Feb2025(page);
  await page.goto("/selected");
  const photos = page.locator("#gallery .photo");
  await expect(photos).toHaveCount(1);
  await expect(photos.first()).toContainText("9 Feb 2025");
});

test("selected photos can be added to a new gallery listed on /galleries", async ({ page }) => {
  const name = `gallery-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  await select9Feb2025(page);
  await page.goto("/selected");

  await page.getByRole("button", { name: "Add selected to gallery" }).click();
  const dialog = page.locator("#add-to-gallery-dialog");
  await expect(dialog).toBeVisible();
  await dialog.getByLabel("New gallery name").fill(name);
  const added = page.waitForResponse((response) =>
    response.url().endsWith("/gallery") && response.request().method() === "POST");
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  expect((await added).ok()).toBe(true);
  // The server answers with an HX-Redirect; let that navigation finish first.
  await page.waitForURL(/\/galleries\//);

  await page.goto("/galleries");
  await expect(page.locator("aside").getByRole("link", { name })).toBeVisible();
});
