import { defineConfig } from "@playwright/test";

// End-to-end tests: the real binary (make build) in the installed Chrome. Run with `make e2e`.
export default defineConfig({
  testDir: "e2e",
  fullyParallel: true,
  forbidOnly: !!process.env["CI"],
  retries: 0,
  reporter: process.env["CI"] ? "github" : "list",
  use: { channel: "chrome", trace: "retain-on-failure" },
});
