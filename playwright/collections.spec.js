const { test, expect } = require("./fixtures");

test("galleries page loads with no galleries", async ({ page }) => {
  await page.goto("/galleries");
  await expect(page.locator("aside")).toContainText("No galleries yet.");
});

test("mobile galleries select navigates and preserves the delete menu", async ({ page }) => {
  for (const name of ["First gallery", "Second gallery"]) {
    const response = await page.request.post("/gallery", { form: { ids: "4", name } });
    expect(response.ok()).toBe(true);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/galleries");
  const galleries = page.getByLabel("Galleries", { exact: true });
  await expect(galleries).toBeVisible();
  await expect(galleries).toHaveValue("");
  await galleries.selectOption({ label: "Second gallery (1)" });
  await expect(page.locator("#gallery h1")).toHaveText("Second gallery");
  const selected = await galleries.inputValue();
  await expect(page).toHaveURL(new RegExp(`${selected}$`));
  await expect(galleries).toHaveValue(selected);
  await page.getByRole("button", { name: "Menu" }).click();
  await expect(page.locator("main > aside button").first()).toBeVisible();
});

test("empty galleries show a message on mobile", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/galleries");
  await expect(page.locator(".mobile-navigation")).toHaveText("No galleries yet.");
});
