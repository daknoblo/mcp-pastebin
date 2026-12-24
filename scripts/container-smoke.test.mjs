import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { createHash, randomBytes, randomUUID } from "node:crypto";
import { mkdtemp, mkdir, readdir, rm, stat, writeFile } from "node:fs/promises";
import http from "node:http";
import net from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { promisify } from "node:util";
import test from "node:test";

const exec = promisify(execFile);
const image = process.env.MCP_PASTEBIN_TEST_IMAGE || "mcp-pastebin:smoke";
const passphrase = "container-smoke-test-only-passphrase";
const headers = { "X-Mcp-Pastebin-Request": "1" };

async function docker(...args) {
  const { stdout, stderr } = await exec("docker", args, { timeout: 60_000, maxBuffer: 4 << 20 });
  return (args[0] === "logs" ? stdout + stderr : stdout).trim();
}

async function chown(path, owner, recursive = false) {
  const args = [...(recursive ? ["-R"] : []), owner, path];
  await exec(process.getuid() === 0 ? "chown" : "sudo",
    process.getuid() === 0 ? args : ["-n", "chown", ...args], { timeout: 10_000 });
}

async function bindMount() {
  const parent = await mkdtemp(join(tmpdir(), "mcp-pastebin-smoke-"));
  const dir = join(parent, "appdata");
  return {
    dir,
    async cleanup() {
      await chown(parent, `${process.getuid()}:${process.getgid()}`, true);
      await rm(parent, { recursive: true });
    },
  };
}

async function inspect(container) {
  return JSON.parse(await docker("inspect", container))[0];
}

async function assertAppUser(container) {
  const rows = (await docker("top", container, "-eo", "pid,uid,gid,args")).split("\n").slice(1);
  assert.equal(rows.length, 1, `expected the app to replace container-init: ${rows}`);
  const [, uid, gid, ...args] = rows[0].trim().split(/\s+/);
  assert.deepEqual({ uid, gid, args }, { uid: "65532", gid: "65532", args: ["/app/mcp-pastebin"] });
}

async function address(container) {
  const port = container.NetworkSettings.Ports["8080/tcp"]?.[0]?.HostPort;
  if (!port) {
    assert.fail(`container exited before publishing its port: ${await docker("logs", container.Id)}`);
  }
  return `http://127.0.0.1:${port}`;
}

async function request(base, path, method = "GET", body, extraHeaders = {}) {
  const response = await fetch(base + path, {
    method, body, headers: { ...headers, ...extraHeaders }, signal: AbortSignal.timeout(20_000),
  });
  if (!response.ok) {
    assert.fail(`${method} ${path}: HTTP ${response.status} ${await response.text()}`);
  }
  return response;
}

async function json(base, path, body) {
  return (await request(base, path, "POST", JSON.stringify(body), {
    "Content-Type": "application/json",
  })).json();
}

async function ready(container, base) {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    const state = (await inspect(container)).State;
    assert.ok(state.Running, `container exited: ${await docker("logs", container)}`);
    try {
      const response = await fetch(base + "/healthz", { signal: AbortSignal.timeout(1000) });
      if (response.status === 204) {
        await docker("exec", container, "/container-init", "-healthcheck");
        return;
      }
    } catch (error) {
      if (!(error instanceof TypeError) && error.name !== "TimeoutError") throw error;
    }
    await delay(200);
  }
  assert.fail(`container never became healthy: ${await docker("logs", container)}`);
}

test("Compose has one service and requires the environment passphrase", async () => {
  const args = ["compose", "--file", "deploy/docker-compose.example.yml", "config", "--format", "json"];
  const blank = {
    MCP_PASTEBIN_PASSPHRASE: "", PASTER_PASSPHRASE: "", TRANSFER_PASSPHRASE: "",
    MCP_PASTEBIN_MCP_TOKEN: "", PASTER_MCP_TOKEN: "", TRANSFER_MCP_TOKEN: "",
  };
  await assert.rejects(exec("docker", args, {
    env: { ...process.env, ...blank }, timeout: 10_000,
  }), error => error.code === 1 && error.stderr.includes("in .env setzen"));
  const { stdout } = await exec("docker", args, {
    env: { ...process.env, ...blank, MCP_PASTEBIN_PASSPHRASE: passphrase }, timeout: 10_000,
  });
  const compose = JSON.parse(stdout);
  assert.deepEqual(Object.keys(compose.services), ["mcp-pastebin"]);
  assert.equal(compose.services["mcp-pastebin"].image, "ghcr.io/daknoblo/mcp-pastebin:latest");
  assert.equal(compose.services["mcp-pastebin"].container_name, "mcp-pastebin");
  // MCP stays off until the owner puts a token into .env; its port is never published.
  assert.deepEqual(compose.services["mcp-pastebin"].environment, {
    MCP_PASTEBIN_PASSPHRASE: passphrase, MCP_PASTEBIN_MCP_TOKEN: "",
    AZURE_RESOURCE_ID: "", AZURE_TENANT_ID: "", AZURE_CLIENT_ID: "", AZURE_CLIENT_SECRET: "", AZURE_ENDPOINT: "",
  });
  // An existing .env with the names of either predecessor keeps working unchanged; MCP_PASTEBIN_* wins, then PASTER_*.
  for (const prefix of ["PASTER_", "TRANSFER_"]) {
    const legacy = JSON.parse((await exec("docker", args, {
      env: { ...process.env, ...blank, [`${prefix}PASSPHRASE`]: passphrase, [`${prefix}MCP_TOKEN`]: "legacy-token" }, timeout: 10_000,
    })).stdout);
    assert.equal(legacy.services["mcp-pastebin"].environment.MCP_PASTEBIN_PASSPHRASE, passphrase);
    assert.equal(legacy.services["mcp-pastebin"].environment.MCP_PASTEBIN_MCP_TOKEN, "legacy-token");
  }
  const both = JSON.parse((await exec("docker", args, {
    env: { ...process.env, ...blank, PASTER_PASSPHRASE: passphrase, TRANSFER_PASSPHRASE: "old" }, timeout: 10_000,
  })).stdout);
  assert.equal(both.services["mcp-pastebin"].environment.MCP_PASTEBIN_PASSPHRASE, passphrase);
  assert.equal(compose.secrets, undefined);
  assert.equal(compose.services["mcp-pastebin"].labels, undefined);
  assert.equal(compose.services["mcp-pastebin"].stop_grace_period, undefined);
  assert.deepEqual(compose.services["mcp-pastebin"].ports.map(port => ({
    host_ip: port.host_ip, published: port.published, target: port.target,
  })), [{ host_ip: "127.0.0.1", published: "8101", target: 8080 }]);
  assert.deepEqual(compose.services["mcp-pastebin"].volumes.map(volume => ({
    type: volume.type, source: volume.source, target: volume.target,
  })), [{ type: "bind", source: resolve("deploy/appdata"), target: "/appdata" }]);
  // The gateway may keep using the old service name.
  assert.deepEqual(Object.keys(compose.services["mcp-pastebin"].networks), ["docker_global"]);
  assert.deepEqual(compose.services["mcp-pastebin"].networks.docker_global.aliases, ["paster", "transfer"]);
  assert.equal(compose.networks.docker_global.external, true);
  assert.equal(compose.networks.docker_global.name, "docker_global");
});

test("explicit nonroot user skips initialization and reports an unwritable bind mount", { timeout: 30_000 }, async () => {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  const mount = await bindMount();
  try {
    await mkdir(mount.dir, { mode: 0o755 });
    await chown(mount.dir, "0:0");
    await docker("run", "--detach", "--name", name, "--user", "65532:65532",
      "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`,
      "--volume", `${mount.dir}:/appdata`, image);
    assert.equal(await docker("wait", name), "1");
    const logs = await docker("logs", name);
    assert.ok(logs.includes("nicht beschreibbar"), logs);
    assert.ok(logs.includes("Mount und Berechtigungen prüfen"), logs);
    assert.deepEqual(await readdir(mount.dir), []);
    assert.equal((await stat(mount.dir)).uid, 0, "nonroot init changed mount ownership");
  } finally {
    await docker("rm", "--force", name);
    await mount.cleanup();
  }
});

test("explicit nonroot user starts without changing a writable mount", { timeout: 30_000 }, async () => {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  const mount = await bindMount();
  try {
    await mkdir(mount.dir, { mode: 0o755 });
    await chown(mount.dir, "65532:65532");
    await docker("run", "--detach", "--name", name, "--user", "65532:65532", "--read-only",
      "--publish", "127.0.0.1::8080",
      "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`,
      "--volume", `${mount.dir}:/appdata`, image);
    const base = await address(await inspect(name));
    await ready(name, base);
    await assertAppUser(name);
    await json(base, "/api/entries", { type: "text", content: "explicit nonroot user" });
    assert.equal((await stat(mount.dir)).mode & 0o777, 0o755, "nonroot init changed mount mode");
    await docker("stop", name);
    assert.equal((await inspect(name)).State.ExitCode, 0);
  } finally {
    await docker("rm", "--force", name);
    await mount.cleanup();
  }
});

for (const [storage, readOnly] of [["bind", false], ["bind", true], ["named", false], ["named", true]]) {
  test(`fresh ${storage} volume, nonroot, read_only=${readOnly}`, { timeout: 150_000 }, async t => {
    const name = `mcp-pastebin-smoke-${randomUUID()}`;
    const mount = storage === "bind" ? await bindMount() : null;
    const volume = mount?.dir || `${name}-data`;
    let pendingUpload;
    let uploadError;
    try {
      if (mount && readOnly) {
        await mkdir(mount.dir, { mode: 0o755 });
        await writeFile(join(mount.dir, ".lock"), "", { mode: 0o600 });
        await chown(mount.dir, "0:0", true);
      } else if (!mount) {
        await docker("volume", "create", volume);
      }
      await docker("run", "--detach", "--name", name,
        ...(readOnly ? ["--read-only"] : []),
        "--publish", "127.0.0.1::8080",
        "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`,
        "--volume", `${volume}:/appdata`, image);
      const container = await inspect(name);
      const initialDiff = await docker("diff", name);
      assert.equal(container.Config.User, "0:0");
      assert.deepEqual(container.Config.Entrypoint, ["/container-init"]);
      assert.equal(container.HostConfig.ReadonlyRootfs, readOnly);
      assert.ok(!container.HostConfig.Tmpfs || Object.keys(container.HostConfig.Tmpfs).length === 0);
      assert.deepEqual(container.Config.Healthcheck.Test, ["CMD", "/container-init", "-healthcheck"]);
      const dataMount = container.Mounts.find(m => m.Destination === "/appdata");
      assert.equal(dataMount.Type, storage === "bind" ? "bind" : "volume");
      assert.equal(storage === "bind" ? dataMount.Source : dataMount.Name, volume);
      let base = await address(container);
      await ready(name, base);
      await assertAppUser(name);
      if (mount) {
        const info = await stat(mount.dir);
        assert.deepEqual({ uid: info.uid, gid: info.gid, mode: info.mode & 0o777 },
          { uid: 65532, gid: 65532, mode: 0o700 });
      }
      const settings = await (await request(base, "/api/config")).json();
      assert.equal(settings.max_file_size, 5 * 1024 ** 3);
      assert.equal(settings.chunk_size, 50 * 1024 ** 2);

      const source = "\ufeffcontainer paste\r\n\tkeeps exact bytes  \n";
      const entry = await json(base, "/api/entries", { type: "code", content: source, title: "Smoke paste" });
      assert.equal(Buffer.from(await (await request(base, `/raw/${entry.id}`)).arrayBuffer()).toString("utf8"), source);
      const data = Buffer.alloc(settings.chunk_size + 17, 0x71);
      const file = await json(base, `/api/entries/${entry.id}/files`, { name: "smoke.bin", size: data.length });
      const uploadPath = `/api/entries/${entry.id}/files/${file.id}`;
      for (let offset = 0; offset < data.length; offset += settings.chunk_size) {
        const response = await request(base, uploadPath, "PUT", data.subarray(offset, offset + settings.chunk_size), {
          "Upload-Offset": String(offset), "Content-Type": "application/octet-stream",
        });
        assert.equal(Number(response.headers.get("Upload-Offset")), Math.min(offset + settings.chunk_size, data.length));
      }
      assert.equal((await json(base, `${uploadPath}/complete`, {})).complete, true);
      assert.deepEqual(Buffer.from(await (await request(base, `${uploadPath}/download`)).arrayBuffer()), data);

      const backup = Buffer.from(await (await request(base, "/api/backup")).arrayBuffer());
      assert.ok(backup.length > data.length, `backup is incomplete: ${backup.length} bytes`);
      assert.ok(!backup.includes("Smoke paste"), "backup contains plaintext");

      let interrupted;
      if (readOnly) {
        interrupted = await json(base, `/api/entries/${entry.id}/files`, { name: "interrupted.bin", size: 4096 });
        pendingUpload = http.request(base + `/api/entries/${entry.id}/files/${interrupted.id}`, {
          method: "PUT", headers: { ...headers, "Upload-Offset": "0", "Content-Length": "4096" },
        });
        // SIGTERM must leave an in-flight, unacknowledged chunk resumable.
        pendingUpload.on("error", error => { uploadError = error; });
        pendingUpload.write(Buffer.alloc(1));
        let started = false;
        for (let attempt = 0; attempt < 30; attempt++) {
          assert.equal(uploadError, undefined, `stalled upload failed early: ${uploadError}`);
          const { stdout } = await exec("docker", ["cp", `${name}:/appdata/blobs/${interrupted.id}`, "-"], {
            encoding: "buffer", timeout: 10_000, maxBuffer: 1 << 20,
          });
          if (stdout.includes(Buffer.from(".pending-"))) {
            started = true;
            break;
          }
          await delay(100);
        }
        assert.ok(started, "stalled upload never reached encrypted temporary-file write");
      }
      try {
        assert.equal(await docker("diff", name), initialDiff, "application wrote outside its data volume");
        const stopping = Date.now();
        await docker("stop", name);
        const elapsed = Date.now() - stopping;
        t.diagnostic(`docker stop including database close: ${elapsed}ms`);
        assert.ok(elapsed < 8000, `shutdown including database close took ${elapsed}ms (limit 8000ms)`);
      } finally {
        pendingUpload?.destroy();
      }
      const stopped = await inspect(name);
      const logs = await docker("logs", name);
      assert.equal(stopped.State.ExitCode, 0, `unclean shutdown: ${logs}`);
      const records = logs.split("\n").map(line => JSON.parse(line));
      assert.ok(records.some(line => line.msg === "mcp-pastebin beendet"), `database close not confirmed: ${logs}`);
      if (interrupted) {
        assert.ok(records.some(line => line.msg.includes("nach 5s abgebrochen")), `upload did not reach shutdown deadline: ${logs}`);
      }
      const startup = records.find(line => line.msg === "mcp-pastebin gestartet");
      const offset = new Intl.DateTimeFormat("en", {
        timeZone: "Europe/Berlin", timeZoneName: "longOffset",
      }).formatToParts(new Date(startup.time)).find(part => part.type === "timeZoneName").value.replace("GMT", "");
      assert.ok(startup.time.endsWith(offset), `Berlin timezone missing: ${startup.time}`);

      if (mount && readOnly) {
        await chown(mount.dir, "0:0", true);
      }
      await docker("start", name);
      base = await address(await inspect(name));
      await ready(name, base);
      assert.equal(Buffer.from(await (await request(base, `/raw/${entry.id}`)).arrayBuffer()).toString("utf8"), source);
      assert.deepEqual(Buffer.from(await (await request(base, `${uploadPath}/download`)).arrayBuffer()), data);
      if (interrupted) {
        const restored = await (await request(base, `/api/entries/${entry.id}`)).json();
        assert.equal(restored.files.find(f => f.id === interrupted.id).offset, 0);
        const path = `/api/entries/${entry.id}/files/${interrupted.id}`;
        const bytes = Buffer.alloc(4096, 0x73);
        await request(base, path, "PUT", bytes, { "Upload-Offset": "0" });
        await json(base, `${path}/complete`, {});
        assert.deepEqual(Buffer.from(await (await request(base, `${path}/download`)).arrayBuffer()), bytes);
      }
      await docker("stop", name);
      assert.equal((await inspect(name)).State.ExitCode, 0);
    } finally {
      pendingUpload?.destroy();
      await docker("rm", "--force", name);
      if (mount) {
        await mount.cleanup();
      } else {
        await docker("volume", "rm", volume);
      }
    }
  });
}

async function freePort() {
  return new Promise((resolvePort, reject) => {
    const server = net.createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      server.close(() => resolvePort(port));
    });
  });
}

test("MCP does not exist without a token", { timeout: 60_000 }, async () => {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  try {
    await docker("run", "--detach", "--name", name, "--publish", "127.0.0.1::8080", "--publish", "127.0.0.1::8102",
      "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`, "--env", "MCP_PASTEBIN_MCP_TOKEN=", image);
    const container = await inspect(name);
    const base = await address(container);
    await ready(name, base);
    const logs = await docker("logs", name);
    assert.ok(!logs.includes("MCP aktiv"), logs);
    const mcpPort = container.NetworkSettings.Ports["8102/tcp"]?.[0]?.HostPort;
    if (mcpPort) {
      // Published by this test only: nothing may listen behind it.
      await assert.rejects(fetch(`http://127.0.0.1:${mcpPort}/mcp`, { method: "POST", signal: AbortSignal.timeout(3000) }));
    }
    // The removed agent upload settings and API stay gone on both ports.
    assert.equal((await fetch(`${base}/api/settings/agent`, { headers })).status, 404);
    assert.equal((await fetch(`${base}/api/agent/uploads/init`, { method: "POST", headers })).status, 404);
  } finally {
    await docker("rm", "--force", name);
  }
});

test("agent flow: MCP tools and upload_file into a group", { timeout: 180_000 }, async () => {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  const token = randomBytes(32).toString("hex");
  const webPort = await freePort();
  const mcpPort = await freePort();
  try {
    await docker("run", "--detach", "--name", name,
      "--publish", `127.0.0.1:${webPort}:8080`, "--publish", `127.0.0.1:${mcpPort}:8102`,
      "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`, "--env", `TRANSFER_MCP_TOKEN=${token}`,
      "--env", "TRANSFER_AGENT_UPLOAD_URL=https://mcp-gateway.example/upload/transfer", image);
    const base = `http://127.0.0.1:${webPort}`;
    await ready(name, base);
    const mcpUrl = `http://127.0.0.1:${mcpPort}/mcp`;
    const rpc = async (method, params, bearer = token) => {
      const response = await fetch(mcpUrl, {
        method: "POST", signal: AbortSignal.timeout(20_000),
        headers: {
          "Content-Type": "application/json", Accept: "application/json, text/event-stream",
          ...(bearer ? { Authorization: `Bearer ${bearer}` } : {}),
        },
        body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
      });
      return { status: response.status, body: response.status === 200 ? await response.json() : await response.text() };
    };
    const tool = async (toolName, args) => {
      const { status, body } = await rpc("tools/call", { name: toolName, arguments: args });
      assert.equal(status, 200);
      assert.ok(!body.result.isError, JSON.stringify(body.result.content));
      return body.result.structuredContent;
    };

    assert.equal((await rpc("tools/list", {}, "")).status, 401);
    assert.equal((await rpc("tools/list", {}, "x".repeat(64))).status, 401);
    const listed = (await rpc("tools/list", {})).body.result.tools.map(t => t.name).sort();
    assert.deepEqual(listed, ["create", "get", "get_file", "list", "list_groups", "search", "upload_file"]);

    await json(base, "/api/groups", { name: "Berichte" });
    const source = "\ufeffzeile eins\r\n\tzeile zwei  \n";
    const created = await tool("create", { title: "Agent-Notiz", content: source, type: "code", language: "text", group: "Berichte", expires: "7d" });
    assert.equal(Buffer.from(await (await request(base, `/raw/${created.id}`)).arrayBuffer()).toString("utf8"), source);
    assert.equal((await tool("get", { id: created.id })).content, source);
    assert.equal((await tool("search", { query: "agent-notiz", group: "Berichte" })).entries.length, 1);

    const small = Buffer.from([0, 1, 2, 0xff, 0xfe, 0x80]);
    const inline = await tool("upload_file", { filename: "klein.bin", content: small.toString("base64"), encoding: "base64", group: "Berichte" });
    const inlineEntry = await (await request(base, `/api/entries/${inline.id}`)).json();
    assert.deepEqual(Buffer.from(await (await request(base, `/api/entries/${inline.id}/files/${inlineEntry.files[0].id}/download`)).arrayBuffer()), small);

    // Just below the limit of upload_file: 5.95 MiB, base64 and JSON still fit the 8 MiB request limit.
    const big = randomBytes(6_242_304);
    const bigUpload = await tool("upload_file", { filename: "bericht.bin", content: big.toString("base64"), encoding: "base64", group: "Berichte", title: "Bericht" });
    assert.equal(bigUpload.size, big.length);
    const found = await tool("search", { query: "bericht.bin", group: "Berichte", type: "files" });
    assert.equal(found.entries.length, 1);
    assert.equal(found.entries[0].id, bigUpload.id);
    assert.equal(found.entries[0].title, "Bericht");
    const entry = await (await request(base, `/api/entries/${bigUpload.id}`)).json();
    assert.equal(entry.files.length, 1);
    assert.equal(entry.files[0].complete, true);
    const download = Buffer.from(await (await request(base, `/api/entries/${entry.id}/files/${entry.files[0].id}/download`)).arrayBuffer());
    assert.equal(createHash("sha256").update(download).digest("hex"), createHash("sha256").update(big).digest("hex"));

    // One byte more is refused with a pointer to the web interface.
    const tooBig = await rpc("tools/call", { name: "upload_file", arguments: { filename: "zu-gross.bin", content: "x".repeat(6_242_305) } });
    assert.ok(tooBig.body.result.isError && tooBig.body.result.content[0].text.includes("Weboberfläche"), JSON.stringify(tooBig.body));

    // The removed upload API and its ticket header are gone from the MCP port, the web port and the settings.
    const direct = (path, init = {}) => fetch(`http://127.0.0.1:${mcpPort}/api/agent/uploads/${path}`, { signal: AbortSignal.timeout(10_000), ...init });
    assert.equal((await direct("status", { headers: { Authorization: `Bearer ${token}`, "X-Upload-Ticket": "tu_x" } })).status, 404);
    assert.equal((await fetch(`${base}/api/agent/uploads/status`, { headers: { Authorization: `Bearer ${token}` } })).status, 404);

    const logs = await docker("logs", name);
    for (const secret of [token, "bericht.bin", "klein.bin", "Agent-Notiz", "agent-notiz"]) {
      assert.ok(!logs.includes(secret), `log contains ${secret}`);
    }
    assert.ok(logs.includes("MCP-Aufruf"), logs);
    assert.ok(logs.includes("TRANSFER_AGENT_UPLOAD_URL"), logs);
    await docker("stop", name);
    assert.equal((await inspect(name)).State.ExitCode, 0);
  } finally {
    await docker("rm", "--force", name);
  }
});

// Set MCP_PASTEBIN_TEST_TRANSFER_IMAGE / MCP_PASTEBIN_TEST_PASTER_IMAGE to builds of the two
// predecessors to exercise the real upgrade and rollback; otherwise the current image runs
// with the legacy settings of that predecessor.
const predecessors = [
  { name: "transfer", image: process.env.MCP_PASTEBIN_TEST_TRANSFER_IMAGE || image, prefix: "TRANSFER_", header: "X-Transfer-Request" },
  { name: "paster", image: process.env.MCP_PASTEBIN_TEST_PASTER_IMAGE || image, prefix: "PASTER_", header: "X-Paster-Request" },
];

async function runApp(imageName, env, volume, scenario) {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  try {
    await docker("run", "--detach", "--name", name, "--publish", "127.0.0.1::8080",
      ...Object.entries(env).flatMap(([key, value]) => ["--env", `${key}=${value}`]),
      "--volume", `${volume}:/appdata`, imageName);
    const base = await address(await inspect(name));
    await ready(name, base);
    await scenario(base);
    await docker("stop", name);
    const logs = await docker("logs", name);
    assert.equal((await inspect(name)).State.ExitCode, 0, `unclean shutdown: ${logs}`);
    return logs;
  } finally {
    await docker("rm", "--force", name);
  }
}

for (const predecessor of predecessors) test(`upgrade from and rollback to ${predecessor.name} keep data readable, editable and downloadable on the same volume`, { timeout: 180_000 }, async () => {
  const legacyImage = predecessor.image;
  const legacyHeaders = { [predecessor.header]: "1" };
  const volume = `mcp-pastebin-smoke-${randomUUID()}-data`;
  const source = "\ufeffAltbestand\r\n\tbyte-genau  \n";
  const edited = "Bearbeitet nach dem Umstieg\n";
  const data = Buffer.from(randomBytes(4096));
  let id;
  let fileId;
  const send = (base, path, method, body) => request(base, path, method, body && JSON.stringify(body), {
    ...legacyHeaders, ...(body ? { "Content-Type": "application/json" } : {}),
  });
  const raw = async (base, entry) => Buffer.from(await (await send(base, `/raw/${entry}`)).arrayBuffer()).toString("utf8");
  const download = async base => Buffer.from(await (await send(base, `/api/entries/${id}/files/${fileId}/download`)).arrayBuffer());
  await docker("volume", "create", volume);
  try {
    const legacy = { [`${predecessor.prefix}PASSPHRASE`]: passphrase };
    await runApp(legacyImage, legacy, volume, async base => {
      id = (await (await send(base, "/api/entries", "POST", { type: "code", content: source, title: "Altbestand" })).json()).id;
      const file = await (await send(base, `/api/entries/${id}/files`, "POST", { name: "alt.bin", size: data.length })).json();
      fileId = file.id;
      const path = `/api/entries/${id}/files/${fileId}`;
      await request(base, path, "PUT", data, { ...legacyHeaders, "Upload-Offset": "0", "Content-Type": "application/octet-stream" });
      await send(base, `${path}/complete`, "POST", {});
    });
    // Upgrade: MCP_PASTEBIN_* variables, same volume, no renaming of anything inside it.
    const logs = await runApp(image, { MCP_PASTEBIN_PASSPHRASE: passphrase }, volume, async base => {
      assert.equal(await raw(base, id), source);
      assert.deepEqual(await download(base), data);
      await json(base, "/api/entries", { type: "text", content: "neu" });
      await request(base, `/api/entries/${id}`, "PUT", JSON.stringify({ type: "text", content: edited, title: "Bearbeitet" }), {
        "Content-Type": "application/json",
      });
      assert.equal(await raw(base, id), edited);
      assert.deepEqual(await download(base), data);
    });
    assert.ok(!logs.includes(passphrase), "log contains the passphrase");
    // Rollback to the bisherige Konfiguration: edits made after the upgrade must be there.
    await runApp(legacyImage, legacy, volume, async base => {
      assert.equal(await raw(base, id), edited);
      assert.deepEqual(await download(base), data);
      assert.equal((await (await send(base, "/api/entries")).json()).entries.length, 2);
    });
    // The legacy variables keep working on the new image and say so in the log.
    const legacyLogs = await runApp(image, legacy, volume, async base => {
      assert.equal(await raw(base, id), edited);
    });
    assert.ok(legacyLogs.includes(`${predecessor.prefix}PASSPHRASE`), legacyLogs);
    assert.ok(!legacyLogs.includes(passphrase), "log contains the passphrase");
  } finally {
    await docker("volume", "rm", "--force", volume);
  }
});

for (const prefix of ["PASTER_", "TRANSFER_"]) test(`differing MCP_PASTEBIN_ and ${prefix} secrets refuse to start and are never logged`, { timeout: 60_000 }, async () => {
  const name = `mcp-pastebin-smoke-${randomUUID()}`;
  const other = "andere-passphrase-nur-fuer-den-test";
  try {
    await docker("run", "--detach", "--name", name, "--env", `MCP_PASTEBIN_PASSPHRASE=${passphrase}`,
      "--env", `${prefix}PASSPHRASE=${other}`, image);
    assert.equal(await docker("wait", name), "1");
    const logs = await docker("logs", name);
    assert.ok(logs.includes("unterschiedliche Werte"), logs);
    assert.ok(!logs.includes(passphrase) && !logs.includes(other), "log contains a passphrase");
  } finally {
    await docker("rm", "--force", name);
  }
});
