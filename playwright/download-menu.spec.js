const { test, expect } = require("@playwright/test");
const path = require("node:path");

for (const container of ["gallery", "cluster-photos"]) {
  test(`download menu uses the current photos in ${container}`, async ({ page }) => {
    await page.setContent(`
      <header><a data-download-page href="http://example.test/download?ids=1,2&amp;raw=true">Download</a></header>
      <div id="${container}">
        <input data-photo-selection value="1" checked>
        <input data-photo-selection value="2">
      </div>
      <div hidden><input data-photo-selection value="3"></div>
    `);
    await page.evaluate(() => { window.htmx = { on() {} }; });
    await page.addScriptTag({ path: path.join(__dirname, "../internal/app/static/app.js") });
    const result = await page.evaluate(() => {
      const link = document.querySelector("[data-download-page]");
      document.addEventListener("click", (event) => event.preventDefault());
      link.click();
      const all = new URL(link.href).searchParams.get("ids");
      document.querySelector('[data-photo-selection][value="1"]').remove();
      link.click();
      const remaining = new URL(link.href).searchParams.get("ids");
      return { all, remaining };
    });
    expect(result).toEqual({ all: "1,2", remaining: "2" });
  });
}

test("photo actions are right-aligned in the header on desktop and mobile", async ({ page }) => {
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/timeline/2025/02");
    const header = page.locator("header");
    const selected = header.getByLabel("Open selected menu");
    const download = header.getByLabel("Open download menu");
    await expect(selected).toBeVisible();
    await expect(download).toBeVisible();
    await expect(selected).toHaveAttribute("aria-disabled", "false");
    const headerBox = await header.boundingBox();
    const downloadBox = await download.boundingBox();
    expect(headerBox.x + headerBox.width - (downloadBox.x + downloadBox.width)).toBeLessThan(35);
    await selected.click();
    await page.getByRole("button", { name: "Select all on page", exact: true }).click();
    await expect(page.locator("#gallery [data-photo-selection]:checked")).toHaveCount(2);
    await download.click();
    await expect(header.getByRole("link", { name: "Download without raw files" })).toBeVisible();
  }
});

test("empty views show inactive header actions and image views act on the photo", async ({ page }) => {
  await page.goto("/maintenance");
  await expect(page.locator('header [aria-label="Open selected menu"]')).toHaveAttribute("aria-disabled", "true");
  await expect(page.locator('header [aria-label="Open download menu"]')).toHaveAttribute("aria-disabled", "true");
  await page.goto("/timeline/2025/02/photo/4");
  await expect(page.locator('header [aria-label="Open selected menu"]')).toHaveAttribute("aria-disabled", "false");
  await page.locator('header [aria-label="Open download menu"]').click();
  await expect(page.locator("header [data-download-page]").first()).toHaveAttribute("href", /ids=4/);
});

test("map cluster actions follow the visible cluster", async ({ page }) => {
  await page.setContent(`
    <header>
      <details data-photo-action-menu><summary>Selected</summary></details>
      <details data-photo-action-menu><summary>Download</summary></details>
    </header>
    <div id="cluster-photos" hidden><input type="checkbox" data-photo-selection value="1"></div>
  `);
  await page.evaluate(() => { window.htmx = { on() {} }; });
  await page.addScriptTag({ path: path.join(__dirname, "../internal/app/static/app.js") });
  await page.evaluate(() => updateActionMenu());
  const summaries = page.locator("header summary");
  await expect(summaries.first()).toHaveAttribute("aria-disabled", "true");
  await page.evaluate(() => {
    document.querySelector("#cluster-photos").hidden = false;
    updateActionMenu();
  });
  await expect(summaries.first()).toHaveAttribute("aria-disabled", "false");
  await page.evaluate(() => {
    document.querySelector("#cluster-photos").hidden = true;
    selectAll();
  });
  await expect(page.locator("[data-photo-selection]")).not.toBeChecked();
  await expect(summaries.last()).toHaveAttribute("aria-disabled", "true");
});
