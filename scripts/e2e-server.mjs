import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const dir = mkdtempSync(join(tmpdir(), "mcp-pastebin-e2e-"));
const server = spawn("./bin/mcp-pastebin", [], {
  stdio: "inherit",
  env: {
    ...process.env,
    MCP_PASTEBIN_ADDR: `127.0.0.1:${process.env.MCP_PASTEBIN_TEST_PORT}`,
    MCP_PASTEBIN_DATA_DIR: dir,
    MCP_PASTEBIN_PASSPHRASE: "ephemeral browser test only",
    MCP_PASTEBIN_PASSPHRASE_FILE: "",
    PASTER_PASSPHRASE: "",
    PASTER_PASSPHRASE_FILE: "",
    TRANSFER_PASSPHRASE: "",
    TRANSFER_PASSPHRASE_FILE: "",
  },
});
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => server.kill(signal));
server.on("error", error => {
  console.error(error);
  rmSync(dir, { recursive: true, force: true });
  process.exitCode = 1;
});
server.on("exit", code => {
  rmSync(dir, { recursive: true, force: true });
  process.exitCode = code || 0;
});
