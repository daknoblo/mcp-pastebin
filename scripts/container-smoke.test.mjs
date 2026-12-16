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
const image = process.env.TRANSFER_TEST_IMAGE || "transfer:smoke";
const passphrase = "container-smoke-test-only-passphrase";
const headers = { "X-Transfer-Request": "1" };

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
  const parent = await mkdtemp(join(tmpdir(), "transfer-smoke-"));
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
  assert.deepEqual({ uid, gid, args }, { uid: "65532", gid: "65532", args: ["/app/transfer"] });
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
  await assert.rejects(exec("docker", args, {
    env: { ...process.env, TRANSFER_PASSPHRASE: "" }, timeout: 10_000,
  }), error => error.code === 1 && error.stderr.includes("in .env setzen"));
  const { stdout } = await exec("docker", args, {
    env: { ...process.env, TRANSFER_PASSPHRASE: passphrase }, timeout: 10_000,
  });
  const compose = JSON.parse(stdout);
  assert.deepEqual(Object.keys(compose.services), ["transfer"]);
  // MCP stays off until the owner puts a token into .env; its port is never published.
  assert.deepEqual(compose.services.transfer.environment, {
    TRANSFER_PASSPHRASE: passphrase, TRANSFER_MCP_TOKEN: "", TRANSFER_AGENT_UPLOAD_URL: "",
    AZURE_RESOURCE_ID: "", AZURE_TENANT_ID: "", AZURE_CLIENT_ID: "", AZURE_CLIENT_SECRET: "", AZURE_ENDPOINT: "",
  });
  assert.equal(compose.secrets, undefined);
  assert.equal(compose.services.transfer.labels, undefined);
  assert.equal(compose.services.transfer.stop_grace_period, undefined);
  assert.deepEqual(compose.services.transfer.ports.map(port => ({
    host_ip: port.host_ip, published: port.published, target: port.target,
  })), [{ host_ip: "127.0.0.1", published: "8101", target: 8080 }]);
  assert.deepEqual(compose.services.transfer.volumes.map(volume => ({
    type: volume.type, source: volume.source, target: volume.target,
  })), [{ type: "bind", source: resolve("deploy/appdata"), target: "/appdata" }]);
  assert.deepEqual(Object.keys(compose.services.transfer.networks), ["docker_global"]);
  assert.equal(compose.networks.docker_global.external, true);
  assert.equal(compose.networks.docker_global.name, "docker_global");
});

test("explicit nonroot user skips initialization and reports an unwritable bind mount", { timeout: 30_000 }, async () => {
  const name = `transfer-smoke-${randomUUID()}`;
  const mount = await bindMount();
  try {
    await mkdir(mount.dir, { mode: 0o755 });
    await chown(mount.dir, "0:0");
    await docker("run", "--detach", "--name", name, "--user", "65532:65532",
      "--env", `TRANSFER_PASSPHRASE=${passphrase}`,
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
  const name = `transfer-smoke-${randomUUID()}`;
  const mount = await bindMount();
  try {
    await mkdir(mount.dir, { mode: 0o755 });
    await chown(mount.dir, "65532:65532");
    await docker("run", "--detach", "--name", name, "--user", "65532:65532", "--read-only",
      "--publish", "127.0.0.1::8080",
      "--env", `TRANSFER_PASSPHRASE=${passphrase}`,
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
    const name = `transfer-smoke-${randomUUID()}`;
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
        "--env", `TRANSFER_PASSPHRASE=${passphrase}`,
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
      assert.ok(records.some(line => line.msg === "Transfer beendet"), `database close not confirmed: ${logs}`);
      if (interrupted) {
        assert.ok(records.some(line => line.msg.includes("nach 5s abgebrochen")), `upload did not reach shutdown deadline: ${logs}`);
      }
      const startup = records.find(line => line.msg === "Transfer gestartet");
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

const gatewayId = "smoke-id.access";
const gatewaySecret = "smoke-secret-0123456789abcdef";

// gatewayProxy stands in for Cloudflare Access plus the mcp-gateway route
// /upload/transfer/…: it demands the service-token headers, forwards only the
// method, path, query, body, Content-Type, Content-Length and X-Upload-Ticket,
// sets the internal bearer token, and returns only Content-Type, Content-Length
// and Retry-After.
async function gatewayProxy(backendPort, bearer) {
  const seen = [];
  const server = http.createServer((req, res) => {
    const url = new URL(req.url, "http://gateway");
    seen.push({ method: req.method, path: url.pathname, headers: { ...req.headers } });
    if (req.headers["cf-access-client-id"] !== gatewayId || req.headers["cf-access-client-secret"] !== gatewaySecret) {
      res.writeHead(403).end("forbidden");
      req.resume();
      return;
    }
    const rest = url.pathname.startsWith("/upload/transfer/") ? url.pathname.slice("/upload/transfer/".length) : null;
    if (rest === null) {
      res.writeHead(404).end("not found");
      req.resume();
      return;
    }
    // Like the gateway: relative paths only, no traversal, no empty or encoded segments.
    if (rest === "" || rest.split("/").some(part => part === "" || part === "." || part === "..") || /[%\\]/.test(rest)) {
      res.writeHead(400).end("bad path");
      req.resume();
      return;
    }
    const forward = { authorization: `Bearer ${bearer}` };
    for (const name of ["content-type", "content-length", "x-upload-ticket"]) {
      if (req.headers[name] !== undefined) forward[name] = req.headers[name];
    }
    const upstream = http.request({
      host: "127.0.0.1", port: backendPort, method: req.method, path: `/api/agent/uploads/${rest}${url.search}`, headers: forward,
    }, response => {
      const back = {};
      for (const name of ["content-type", "content-length", "retry-after"]) {
        if (response.headers[name] !== undefined) back[name] = response.headers[name];
      }
      res.writeHead(response.statusCode, back);
      response.pipe(res);
    });
    upstream.on("error", () => res.writeHead(502).end("bad gateway"));
    req.pipe(upstream);
  });
  await new Promise(done => server.listen(0, "127.0.0.1", done));
  return { server, seen, url: `http://127.0.0.1:${server.address().port}/upload/transfer` };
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

test("MCP and the agent upload API do not exist without TRANSFER_MCP_TOKEN", { timeout: 60_000 }, async () => {
  const name = `transfer-smoke-${randomUUID()}`;
  try {
    await docker("run", "--detach", "--name", name, "--publish", "127.0.0.1::8080", "--publish", "127.0.0.1::8102",
      "--env", `TRANSFER_PASSPHRASE=${passphrase}`, "--env", "TRANSFER_MCP_TOKEN=", image);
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
    for (const path of ["init", "complete"]) {
      const response = await fetch(`${base}/api/agent/uploads/${path}`, { method: "POST", headers });
      assert.equal(response.status, 404, `agent API reachable without MCP: ${path}`);
    }
    const settings = await (await request(base, "/api/settings/agent")).json();
    assert.equal(settings.mcp_enabled, false);
    assert.equal(settings.max_upload, 100 * 1024 ** 2);
  } finally {
    await docker("rm", "--force", name);
  }
});

test("agent flow: MCP tools, prepare_upload and the curl fallback upload into a group", { timeout: 180_000 }, async () => {
  const name = `transfer-smoke-${randomUUID()}`;
  const token = randomBytes(32).toString("hex");
  const webPort = await freePort();
  const mcpPort = await freePort();
  const dir = await mkdtemp(join(tmpdir(), "transfer-agent-"));
  const gateway = await gatewayProxy(mcpPort, token);
  try {
    await docker("run", "--detach", "--name", name,
      "--publish", `127.0.0.1:${webPort}:8080`, "--publish", `127.0.0.1:${mcpPort}:8102`,
      "--env", `TRANSFER_PASSPHRASE=${passphrase}`, "--env", `TRANSFER_MCP_TOKEN=${token}`,
      "--env", `TRANSFER_AGENT_UPLOAD_URL=${gateway.url}`, image);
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
    assert.deepEqual(listed, ["create", "get", "get_file", "list", "list_groups", "prepare_upload", "search", "upload_file"]);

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

    const data = randomBytes(50 * 1024 ** 2 + 4097);
    const file = join(dir, "lokal.bin");
    await writeFile(file, data);
    const ticket = await tool("prepare_upload", { filename: "bericht.bin", size: data.length, group: "Berichte", title: "Bericht", path: file });
    assert.ok(ticket.token.startsWith("tu_"));
    assert.ok(ticket.curl_script.includes("$MCP_GATEWAY_CF_CLIENT_ID"));
    assert.ok(ticket.curl_script.includes(`URL='${gateway.url}'`));
    assert.ok(!ticket.curl_script.includes(gatewaySecret));
    // The documented way to use the fallback: save the script and run it with sh.
    const scriptFile = join(dir, "upload.sh");
    await writeFile(scriptFile, ticket.curl_script, { mode: 0o600 });
    const env = { ...process.env, MCP_GATEWAY_CF_CLIENT_ID: gatewayId, MCP_GATEWAY_CF_CLIENT_SECRET: gatewaySecret };
    // Without the gateway token the script stops before it contacts anything.
    const before = gateway.seen.length;
    await assert.rejects(exec("sh", [scriptFile], { env: { ...process.env, MCP_GATEWAY_CF_CLIENT_ID: "", MCP_GATEWAY_CF_CLIENT_SECRET: "" }, timeout: 20_000 }),
      error => error.stderr.includes("MCP_GATEWAY_CF_CLIENT_SECRET"));
    assert.equal(gateway.seen.length, before);
    const { stdout } = await exec("sh", [scriptFile], { env, timeout: 120_000, maxBuffer: 1 << 20 });
    assert.ok(!stdout.includes(gatewaySecret));
    const done = JSON.parse(stdout);
    assert.equal(done.size, data.length);

    const found = await tool("search", { query: "bericht.bin", group: "Berichte", type: "files" });
    assert.equal(found.entries.length, 1);
    assert.equal(found.entries[0].id, done.entry_id);
    assert.equal(found.entries[0].title, "Bericht");
    const entry = await (await request(base, `/api/entries/${done.entry_id}`)).json();
    assert.equal(entry.files.length, 1);
    assert.equal(entry.files[0].complete, true);
    const download = Buffer.from(await (await request(base, `/api/entries/${entry.id}/files/${entry.files[0].id}/download`)).arrayBuffer());
    assert.equal(createHash("sha256").update(download).digest("hex"), createHash("sha256").update(data).digest("hex"));

    // Every upload request came through the proxy with the ticket, none with the internal bearer.
    const uploads = gateway.seen.filter(r => r.path.startsWith("/upload/transfer/"));
    assert.ok(uploads.length >= 4 && uploads.every(r => r.headers["x-upload-ticket"] === ticket.token && !r.headers.authorization));
    assert.deepEqual([...new Set(uploads.map(r => r.path.split("/").pop()))].sort(), ["chunk", "complete", "init"]);

    // The ticket is single-use.
    await assert.rejects(exec("sh", [scriptFile], { env, timeout: 60_000 }));

    // The upload API needs the internal bearer token and a ticket, and is not on the web port.
    const direct = (path, init = {}) => fetch(`http://127.0.0.1:${mcpPort}/api/agent/uploads/${path}`, { signal: AbortSignal.timeout(10_000), ...init });
    assert.equal((await direct("status")).status, 401);
    assert.equal((await direct("status", { headers: { Authorization: `Bearer ${token}` } })).status, 401);
    assert.equal((await direct("status", { headers: { Authorization: `Bearer ${token}`, "X-Upload-Ticket": ticket.token } })).status, 401);
    assert.equal((await fetch(`${gateway.url}/status`, { headers: { "X-Upload-Ticket": ticket.token } })).status, 403);
    assert.equal((await fetch(`${base}/api/agent/uploads/status`, { headers: { "X-Upload-Ticket": ticket.token, Authorization: `Bearer ${token}` } })).status, 404);

    const logs = await docker("logs", name);
    for (const secret of [token, ticket.token, "bericht.bin", "klein.bin", "Agent-Notiz", "agent-notiz"]) {
      assert.ok(!logs.includes(secret), `log contains ${secret}`);
    }
    assert.ok(logs.includes("MCP-Aufruf") && logs.includes("Agenten-Upload"), logs);
    await docker("stop", name);
    assert.equal((await inspect(name)).State.ExitCode, 0);
  } finally {
    gateway.server.close();
    await docker("rm", "--force", name);
    await rm(dir, { recursive: true, force: true });
  }
});

// Runs against the real mcp-gateway image; set TRANSFER_TEST_GATEWAY_IMAGE to
// e.g. ghcr.io/daknoblo/mcp-gateway:sha-dev-fbf0bb1 (the package is private, so CI
// without access to it keeps using the proxy above).
const gatewayImage = process.env.TRANSFER_TEST_GATEWAY_IMAGE;
test("agent upload through the real mcp-gateway", { timeout: 300_000, skip: gatewayImage ? false : "TRANSFER_TEST_GATEWAY_IMAGE not set" }, async () => {
  const suffix = randomUUID();
  const network = `transfer-smoke-net-${suffix}`;
  const transfer = `transfer-smoke-${suffix}`;
  const gatewayName = `gateway-smoke-${suffix}`;
  const token = randomBytes(32).toString("hex");
  const gatewayToken = randomBytes(32).toString("hex");
  const webPort = await freePort();
  const gatewayPort = await freePort();
  const dir = await mkdtemp(join(tmpdir(), "transfer-gateway-"));
  try {
    await docker("network", "create", network);
    // The alias makes the gateway call http://transfer:8102, so the Host header is "transfer".
    await docker("run", "--detach", "--name", transfer, "--network", network, "--network-alias", "transfer",
      "--publish", `127.0.0.1:${webPort}:8080`,
      "--env", `TRANSFER_PASSPHRASE=${passphrase}`, "--env", `TRANSFER_MCP_TOKEN=${token}`,
      "--env", `TRANSFER_AGENT_UPLOAD_URL=http://127.0.0.1:${gatewayPort}/upload/transfer`, image);
    const base = `http://127.0.0.1:${webPort}`;
    await ready(transfer, base);
    await docker("run", "--detach", "--name", gatewayName, "--network", network, "--platform", "linux/amd64",
      "--publish", `127.0.0.1:${gatewayPort}:8000`,
      "--env", `MCP_GATEWAY_TOKEN=${gatewayToken}`,
      "--env", `MCP_GATEWAY_BACKENDS=${JSON.stringify({ transfer: { url: "http://transfer:8102/mcp", token, upload_url: "http://transfer:8102/api/agent/uploads" } })}`,
      gatewayImage);
    const gateway = `http://127.0.0.1:${gatewayPort}`;
    for (let i = 0; ; i++) {
      try {
        if ((await fetch(`${gateway}/healthz`, { signal: AbortSignal.timeout(2000) })).ok) break;
      } catch {}
      assert.ok(i < 100, `gateway never became healthy: ${await docker("logs", gatewayName)}`);
      await delay(300);
    }
    const rpc = async (method, params) => {
      const response = await fetch(`${gateway}/mcp`, {
        method: "POST", signal: AbortSignal.timeout(30_000),
        headers: { "Content-Type": "application/json", Accept: "application/json, text/event-stream", Authorization: `Bearer ${gatewayToken}` },
        body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
      });
      assert.equal(response.status, 200);
      const text = await response.text();
      return JSON.parse(text.startsWith("event:") || text.startsWith("data:") ? text.split("\n").find(l => l.startsWith("data:")).slice(5) : text);
    };
    await json(base, "/api/groups", { name: "Berichte" });
    const data = randomBytes(50 * 1024 ** 2 + 4097);
    const file = join(dir, "lokal.bin");
    await writeFile(file, data);
    const prepared = await rpc("tools/call", { name: "transfer_prepare_upload", arguments: { filename: "gateway.bin", size: data.length, group: "Berichte", path: file } });
    assert.ok(!prepared.result.isError, JSON.stringify(prepared.result.content));
    const ticket = prepared.result.structuredContent;
    assert.ok(ticket.curl_script.includes(`URL='http://127.0.0.1:${gatewayPort}/upload/transfer'`));
    const scriptFile = join(dir, "upload.sh");
    await writeFile(scriptFile, ticket.curl_script, { mode: 0o600 });
    const env = { ...process.env, MCP_GATEWAY_CF_CLIENT_ID: gatewayId, MCP_GATEWAY_CF_CLIENT_SECRET: gatewaySecret };
    const { stdout } = await exec("sh", [scriptFile], { env, timeout: 200_000, maxBuffer: 1 << 20 });
    const done = JSON.parse(stdout);
    assert.equal(done.size, data.length);
    const entry = await (await request(base, `/api/entries/${done.entry_id}`)).json();
    assert.equal(entry.files[0].complete, true);
    const download = Buffer.from(await (await request(base, `/api/entries/${entry.id}/files/${entry.files[0].id}/download`)).arrayBuffer());
    assert.equal(createHash("sha256").update(download).digest("hex"), createHash("sha256").update(data).digest("hex"));

    // The ticket is single-use, and the route does not reach anything but the upload API.
    await assert.rejects(exec("sh", [scriptFile], { env, timeout: 60_000 }));
    const upload = (path, init = {}) => fetch(`${gateway}/upload/transfer/${path}`, { signal: AbortSignal.timeout(10_000), ...init });
    assert.equal((await upload("status")).status, 401);
    assert.equal((await upload("..%2fmcp")).status, 400);
    assert.equal((await fetch(`${gateway}/upload/unbekannt/status`, { signal: AbortSignal.timeout(10_000) })).status, 404);
    const logs = await docker("logs", transfer);
    for (const secret of [token, gatewayToken, ticket.token, "gateway.bin"]) {
      assert.ok(!logs.includes(secret), `transfer log contains ${secret}`);
    }
    assert.ok(!(await docker("logs", gatewayName)).includes(ticket.token), "gateway log contains the ticket");
  } finally {
    await docker("rm", "--force", gatewayName);
    await docker("rm", "--force", transfer);
    await docker("network", "rm", network);
    await rm(dir, { recursive: true, force: true });
  }
});
