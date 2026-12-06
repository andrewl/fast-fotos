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
  await page.waitForURL(/\/galleries\//);
  await expect(page.locator("#gallery .photo")).toHaveCount(1);
  await expect(page.locator("#gallery .photo").first()).toContainText("9 Feb 2025");

  await page.goto("/galleries");
  await expect(page.locator("aside").getByRole("link", { name })).toBeVisible();
});

test("gallery creation errors stay visible and can be corrected", async ({ page }) => {
  await select9Feb2025(page);
  await page.goto("/selected");
  await page.getByRole("button", { name: "Add selected to gallery" }).click();
  const dialog = page.locator("#add-to-gallery-dialog");
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  await expect(dialog).toBeVisible();
  await expect(dialog.locator("#add-to-gallery-error")).toBeVisible();
  await dialog.getByLabel("New gallery name").fill(`retry-${Date.now()}`);
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  await page.waitForURL(/\/galleries\/\d+$/);
  await expect(page.locator("#gallery .photo")).toHaveCount(1);
});

test("gallery creation works when HTMX is unavailable", async ({ page }) => {
  await page.route("https://unpkg.com/htmx.org@4.0.0", (route) => route.abort());
  await select9Feb2025(page);
  await page.goto("/selected");
  await page.getByRole("button", { name: "Add selected to gallery" }).click();
  const dialog = page.locator("#add-to-gallery-dialog");
  await dialog.getByLabel("New gallery name").fill(`offline-${Date.now()}`);
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  await page.waitForURL(/\/galleries\/\d+$/);
  await expect(page.locator("#gallery .photo")).toHaveCount(1);
});

test("selected photos can be added to an existing gallery", async ({ page }) => {
  const name = `existing-${Date.now()}`;
  await select9Feb2025(page);
  await page.goto("/selected");
  await page.getByRole("button", { name: "Add selected to gallery" }).click();
  const dialog = page.locator("#add-to-gallery-dialog");
  await dialog.getByLabel("New gallery name").fill(name);
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  await page.waitForURL(/\/galleries\/\d+$/);
  const galleryURL = page.url();

  await page.goto("/timeline/2025/02");
  const photo = page.locator("#gallery .photo", { hasText: "6 Feb 2025" });
  const saved = page.waitForResponse((response) =>
    response.url().endsWith("/selection") && response.request().method() === "POST");
  await photo.locator("[data-photo-selection]").check();
  expect((await saved).ok()).toBe(true);
  await page.goto("/selected");
  await page.getByRole("button", { name: "Add selected to gallery" }).click();
  await dialog.getByLabel("Existing gallery").selectOption({ label: `${name} (1)` });
  await dialog.getByRole("button", { name: "Add to gallery" }).click();
  await expect(page).toHaveURL(galleryURL);
  await expect(page.locator("#gallery .photo")).toHaveCount(2);
  await expect(page.locator("#gallery .photo", { hasText: "6 Feb 2025" })).toHaveCount(1);
  await expect(page.locator("#gallery .photo", { hasText: "9 Feb 2025" })).toHaveCount(1);
});
