const base = require("@playwright/test");

// Restores the server to the fixture state: nothing selected and no galleries.
async function resetState(request) {
  await request.post("/selection/clear");
  const html = await (await request.get("/galleries")).text();
  const ids = [...html.matchAll(/hx-delete="\/galleries\/(\d+)"/g)].map((match) => match[1]);
  for (const id of ids) {
    await request.delete(`/galleries/${id}`);
  }
}

exports.test = base.test.extend({
  page: async ({ page }, use) => {
    await resetState(page.request);
    await use(page);
  },
});
exports.expect = base.expect;
