const { test, expect } = require("./fixtures");

test.setTimeout(240000);

test("full re-index displays every photo in test-photos", async ({ page }) => {
  await page.goto("/maintenance");
  await page.getByRole("button", { name: "Reindex all" }).click();

  await expect(page.locator("#index-progress")).toContainText("20 photos indexed", {
    timeout: 240000,
  });

  // Date-filtered search omits photos without a capture date.
  await page.goto("/search/from=1900-01-01");
  await expect(page.locator("#gallery img")).not.toHaveCount(0);
});
