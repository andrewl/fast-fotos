const { test, expect } = require("@playwright/test");
const path = require("node:path");

for (const container of ["gallery", "cluster-photos"]) {
  test(`download menu uses the current photos in ${container}`, async ({ page }) => {
    await page.setContent(`
      <div id="${container}">
        <a data-download-page href="http://example.test/download?ids=1,2&amp;raw=true">Download</a>
        <input data-photo-selection value="1" checked>
        <input data-photo-selection value="2">
      </div>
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
