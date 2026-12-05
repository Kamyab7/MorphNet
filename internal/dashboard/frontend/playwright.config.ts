import { defineConfig } from "@playwright/test";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
process.env.MORPHNET_E2E_STATE ||= mkdtempSync(
  join(tmpdir(), "morphnet-dashboard-e2e-"),
);
export default defineConfig({
  testDir: "./tests",
  workers: 1,
  fullyParallel: false,
  use: {
    baseURL: "https://127.0.0.1:18444",
    ignoreHTTPSErrors: true,
    viewport: { width: 1440, height: 1000 },
    trace: "retain-on-failure",
    launchOptions: {
      executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE,
    },
  },
  webServer: {
    command: "python3 tests/serve.py",
    url: "https://127.0.0.1:18444/healthz",
    ignoreHTTPSErrors: true,
    timeout: 120000,
    reuseExistingServer: false,
  },
});
