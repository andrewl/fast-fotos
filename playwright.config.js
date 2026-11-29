const { defineConfig, devices } = require("@playwright/test");

const port = process.env.UI_TEST_PORT || "18091";
const baseURL = `http://127.0.0.1:${port}`;

// All tests run against a locally built server using a fresh copy of
// test-data/fast-fotos-test.db and test-photos (see scripts/ui-test-server.sh).
module.exports = defineConfig({
  testDir: "./playwright",
  // Selections and galleries are shared server state, so tests run serially.
  workers: 1,
  fullyParallel: false,
  reporter: "list",
  outputDir: "./test-results/playwright",
  use: { baseURL, trace: "on-first-retry" },
  webServer: {
    command: "scripts/ui-test-server.sh",
    url: baseURL,
    reuseExistingServer: false,
    timeout: 240000,
  },
  projects: [
    {
      name: "chromium",
      testIgnore: "indexing.spec.js",
      use: { ...devices["Desktop Chrome"] },
    },
    {
      // Reindexing rewrites the fixture data, so it runs after everything else.
      name: "indexing",
      testMatch: "indexing.spec.js",
      dependencies: ["chromium"],
      use: { ...devices["Desktop Chrome"] },
    },
  ],
});
