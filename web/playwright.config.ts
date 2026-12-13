// End-to-end tests against the whole stack in Docker: run `just e2e`, which
// starts it and sets E2E_URL and E2E_LOGIN_COOKIE.

import { defineConfig, devices } from "@playwright/test";

const baseURL = process.env.E2E_URL;
if (!baseURL) throw new Error("E2E_URL is not set: run these tests with `just e2e`");

export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  expect: { timeout: 15_000 },
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL,
    // Caddy's local certificate; the page is still a secure context, so Web
    // Crypto works.
    ignoreHTTPSErrors: true,
    trace: "retain-on-failure",
  },
  projects: [{ name: "mobile", use: { ...devices["Pixel 7"] } }],
});
