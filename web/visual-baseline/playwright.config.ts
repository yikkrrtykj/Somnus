import { defineConfig, devices } from "@playwright/test";

// RC.3 visual baseline (Issue #191): not part of the product E2E (web/e2e).
// Real Go binary + SQLite + embedded build, scenario Prometheus and the
// simulated Cisco switch; screenshots go to VB_OUT (default
// /tmp/monitor-visual-baseline), never into the repository.
export default defineConfig({
  testDir: ".",
  testMatch: /.*\.spec\.ts$/,
  timeout: 1_800_000,
  fullyParallel: false,
  workers: 1,
  reporter: [["list"]],
  globalSetup: "./global-setup.ts",
  globalTeardown: "./global-teardown.ts",
  use: { baseURL: "http://127.0.0.1:18291", trace: "off", ...devices["Desktop Chrome"], viewport: { width: 1920, height: 1080 } },
  projects: [{ name: "chromium" }],
});
