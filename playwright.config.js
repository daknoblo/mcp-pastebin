import { defineConfig } from "@playwright/test";

const port = process.env.MCP_PASTEBIN_TEST_PORT || "18764";
const baseURL = `http://127.0.0.1:${port}`;

export default defineConfig({
  testDir: "./tests/browser",
  timeout: 60000,
  workers: 1,
  use: { baseURL, browserName: "chromium", trace: "retain-on-failure" },
  webServer: {
    command: "node scripts/e2e-server.mjs",
    url: `${baseURL}/healthz`,
    env: { MCP_PASTEBIN_TEST_PORT: port },
    reuseExistingServer: false,
    timeout: 30000,
  },
});
