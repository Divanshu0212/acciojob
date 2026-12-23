import { defineConfig } from "@playwright/test";

// Run through scripts/e2e.sh (make e2e), which starts the server, the fake TMS
// and Postgres and passes their addresses.
export default defineConfig({
  testDir: "./e2e",
  timeout: 45_000,
  expect: { timeout: 10_000 },
  retries: process.env.CI ? 1 : 0,
  reporter: [["list"]],
  outputDir: "./node_modules/.playwright-results",
  use: {
    baseURL: process.env.E2E_BASE_URL,
    viewport: { width: 1366, height: 800 },
    screenshot: "only-on-failure",
    launchOptions: process.env.E2E_CHROMIUM ? { executablePath: process.env.E2E_CHROMIUM } : {},
  },
});
