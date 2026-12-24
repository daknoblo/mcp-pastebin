import http from "node:http";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test, expect } from "@playwright/test";

const diagnostics = new WeakMap();
test.beforeEach(async ({ page }) => {
  const errors = [];
  diagnostics.set(page, errors);
  page.on("pageerror", error => errors.push(error.message));
  await page.addInitScript(() => document.addEventListener("securitypolicyviolation", e => {
    window.__cspErrors = [...(window.__cspErrors || []), e.violatedDirective];
  }));
});
test.afterEach(async ({ page }) => {
  expect(diagnostics.get(page)).toEqual([]);
  expect(await page.evaluate(() => window.__cspErrors || [])).toEqual([]);
});

test("code import, raw output, clipboard and multi-delete preserve the source", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/");
  await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
  await page.getByLabel("Titel (optional)").fill("Code Byte Test");
  const source = "\ufeffpackage main\r\n\r\nfunc main() {\r\n\tprintln(\"genau so\")  \r\n}\n";
  await page.locator("#source-file").setInputFiles({ name: "original.go", mimeType: "text/plain", buffer: Buffer.from(source) });
  await expect(page.locator("#notice")).toContainText("ohne Änderungen");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Code Byte Test");
  const id = page.url().split("/").pop();
  const raw = await request.get(`/raw/${id}`);
  expect(await raw.body()).toEqual(Buffer.from(source));
  await page.getByRole("button", { name: "Quelltext kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("unverändert kopiert");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(source);
  await expect(page.locator(".chroma .ln").first()).toBeVisible();
  await request.post("/api/entries", {
    headers: { "X-Mcp-Pastebin-Request": "1" },
    data: { type: "text", content: "zweiter Eintrag" },
  });
  await page.locator(".back-link").click();
  await expect(page.locator("#entries .entry-row")).toHaveCount(2);
  await page.getByLabel("Alle auswählen", { exact: true }).check();
  await expect(page.locator("#delete-selected")).toHaveText("2 ausgewählte löschen");
  page.once("dialog", dialog => dialog.accept());
  await page.locator("#delete-selected").click();
  await expect(page.locator("#entries .entry-row")).toHaveCount(0);
});

test("Markdown is rendered server-side and formatted clipboard contains HTML and plain text", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/?neu");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("markdown");
  await page.locator("#source-file").setInputFiles({ name: "note.md", mimeType: "text/plain", buffer: Buffer.from("# Hallo\n\n**Fett** und ~~weg~~\n\n```go\npackage main\n```\n\n<script>alert('unsafe')</script>") });
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#rendered h1")).toHaveText("Hallo");
  await expect(page.locator("#rendered del")).toHaveText("weg");
  await expect(page.locator("#rendered script")).toHaveCount(0);
  await page.getByRole("button", { name: "Darstellung kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Formatierter Inhalt");
  const copied = await page.evaluate(async () => {
    const [item] = await navigator.clipboard.read();
    return { html: await (await item.getType("text/html")).text(), plain: await (await item.getType("text/plain")).text() };
  });
  expect(copied.html).toContain("<h1>Hallo</h1>");
  expect(copied.plain).toContain("Hallo");
  expect(copied.html).not.toContain("<script");
});

test("rich paste is sanitized and both rich/plain copy modes work", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.goto("/?neu");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("rich");
  await page.locator("#rich-editor").click();
  await page.evaluate(() => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/html", '<p>Hallo <strong>Welt</strong></p><script>window.__pasteRan=true</script><img src="https://example.com/image" onerror="window.__pasteRan=true">');
    document.getElementById("rich-editor").dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }));
  });
  await expect(page.locator("#rich-editor strong")).toHaveText("Welt");
  await expect(page.locator("#rich-editor img, #rich-editor script")).toHaveCount(0);
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#rendered strong")).toHaveText("Welt");
  const id = page.url().split("/").pop();
  const entry = await (await request.get(`/api/entries/${id}`)).json();
  expect(entry.content).toContain("<strong>Welt</strong>");
  expect(entry.content).not.toContain("<script");
  expect(entry.content).not.toContain("<img");
  await page.getByRole("button", { name: "Darstellung kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Formatierter Inhalt");
  const html = await page.evaluate(async () => (await (await navigator.clipboard.read())[0].getType("text/html")).text());
  expect(html).toContain("<strong>Welt</strong>");
  await page.getByRole("button", { name: "Nur Text kopieren", exact: true }).click();
  await expect(page.locator("#notice")).toContainText("Nur Text wurde kopiert");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain("Hallo Welt");
  expect(await page.evaluate(() => window.__pasteRan)).toBeUndefined();
  await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
  const plain = "\tReiner Text  \r\n\r\n";
  await page.locator("#source-file").setInputFiles({ name: "plain.txt", mimeType: "text/plain", buffer: Buffer.from(plain) });
  await expect(page.locator("#notice")).toContainText("ohne Änderungen");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-type")).toHaveText("Reiner Text");
  await page.getByRole("button", { name: "Text kopieren", exact: true }).click();
  await expect(page.locator("#notice")).toContainText("unverändert kopiert");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(plain);
});

test("multiple files upload, download and resume an interrupted browser session", async ({ page, request }) => {
  await page.goto("/?neu");
  await page.getByLabel("Titel (optional)").fill("Mehrere Dateien");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("files");
  await page.locator("#new-file-input").setInputFiles([
    { name: "eins.txt", mimeType: "text/plain", buffer: Buffer.from("eins\r\n") },
    { name: "zwei.html", mimeType: "text/html", buffer: Buffer.from("<b>zwei</b>") },
  ]);
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#notice")).toContainText("Alle Dateien", { timeout: 15000 });
  await expect(page.locator("#detail-files .file-row")).toHaveCount(2);
  const id = page.url().split("/").pop();
  const entry = await (await request.get(`/api/entries/${id}`)).json();
  for (const file of entry.files) {
    const response = await request.get(`/api/entries/${id}/files/${file.id}/download`);
    expect(response.headers()["content-disposition"]).toContain("attachment;");
    expect(await response.text()).toBe(file.name === "eins.txt" ? "eins\r\n" : "<b>zwei</b>");
  }
  // Persist the first 50-MiB chunk through the real HTTP protocol, then reload
  // before selecting the same original browser File to send only the tail.
  const original = Buffer.alloc(50 * 1024 * 1024 + 8, 0x61);
  const file = await (await request.post(`/api/entries/${id}/files`, {
    headers: { "X-Mcp-Pastebin-Request": "1" },
    data: { name: "fortsetzen.bin", size: original.length, last_modified: 123 },
  })).json();
  const first = await request.put(`/api/entries/${id}/files/${file.id}`, {
    headers: { "X-Mcp-Pastebin-Request": "1", "Upload-Offset": "0", "Content-Type": "application/octet-stream" },
    data: original.subarray(0, 50 * 1024 * 1024),
  });
  expect(first.status()).toBe(200);
  await page.reload();
  await expect(page.locator("#detail-files")).toContainText("Upload unvollständig");
  const offsets = [];
  page.on("request", r => { if (r.method() === "PUT") offsets.push(r.headers()["upload-offset"]); });
  // Construct the same original File in the browser without transporting
  // another 50 MiB of base64 through Playwright.
  await page.evaluate(size => {
    const input = document.getElementById("detail-file-input");
    const transfer = new DataTransfer();
    const data = new Uint8Array(size);
    data.fill(0x61);
    transfer.items.add(new File([data], "fortsetzen.bin", { lastModified: 123 }));
    input.files = transfer.files;
    input.dispatchEvent(new Event("change"));
  }, original.length);
  await expect(page.locator("#notice")).toContainText("Alle Dateien", { timeout: 15000 });
  expect(offsets).toEqual(["52428800"]);
  const downloaded = await request.get(`/api/entries/${id}/files/${file.id}/download`);
  expect(await downloaded.body()).toEqual(original);
});

const json = { "X-Mcp-Pastebin-Request": "1" };
async function api(request, method, path, data) {
  const response = await request.fetch(path, { method, headers: json, data });
  expect(response.ok(), `${method} ${path}`).toBeTruthy();
  return response.status() === 204 ? null : response.json();
}
async function pasteIntoEditor(page, text) {
  await page.locator(".cm-content").click();
  await page.evaluate(value => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", value);
    document.querySelector(".cm-content").dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }));
  }, text);
}
async function pasteHTML(page, html, text) {
  await page.locator(".cm-content").click();
  await page.evaluate(([h, t]) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/html", h);
    clipboardData.setData("text/plain", t);
    document.querySelector(".cm-content").dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }));
  }, [html, text]);
}
async function clearEditor(page) {
  await page.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.press("Delete");
}
// Minimal OpenAI-compatible endpoint; the app server reaches it on loopback.
async function mockAI(status = 200, answer = "Mock-Titel zur Eingabe") {
  const state = { calls: 0, bodies: [], status };
  const server = http.createServer((req, res) => {
    let body = "";
    req.on("data", chunk => { body += chunk; });
    req.on("end", () => {
      state.calls++;
      state.bodies.push(JSON.parse(body || "{}"));
      res.writeHead(state.status, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ choices: [{ message: { content: answer } }] }));
    });
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  state.url = `http://127.0.0.1:${server.address().port}/v1`;
  state.close = () => new Promise(resolve => server.close(resolve));
  return state;
}
async function configureAI(page, mock) {
  await page.goto("/einstellungen");
  await page.getByLabel("KI-Titelvorschläge aktivieren").check();
  await page.getByLabel("Endpunkt-URL").fill(mock.url);
  await page.getByLabel("Modell / Deployment").fill("mock-modell");
  await page.getByLabel("API-Key", { exact: true }).fill("sk-browser-test-key");
  await page.getByRole("button", { name: "Speichern", exact: true }).click();
  await expect(page.locator("#notice")).toContainText("verschlüsselt gespeichert");
}

test("groups: settings CRUD, tabs filter with search, URL state and deletion without data loss", async ({ page, request }) => {
  await page.goto("/einstellungen");
  await expect(page.getByRole("heading", { name: "Einstellungen" })).toBeVisible();
  for (const name of ["Tab-Arbeit", "Tab-Privat"]) {
    await page.locator("#group-name").fill(name);
    await page.getByRole("button", { name: "Gruppe anlegen", exact: true }).click();
    await expect(page.getByLabel(`Name der Gruppe ${name}`)).toBeVisible();
  }
  await page.getByLabel("Name der Gruppe Tab-Privat").fill("Tab-Familie");
  await page.getByRole("button", { name: "Umbenennen" }).nth(1).click();
  await expect(page.getByLabel("Name der Gruppe Tab-Familie")).toBeVisible();

  const { groups } = await api(request, "GET", "/api/groups");
  const work = groups.find(g => g.name === "Tab-Arbeit").id, family = groups.find(g => g.name === "Tab-Familie").id;
  await api(request, "POST", "/api/entries", { type: "text", title: "Tabtest Alpha", content: "gemeinsames Wort", group_id: work });
  await api(request, "POST", "/api/entries", { type: "text", title: "Tabtest Beta", content: "gemeinsames Wort", group_id: work });
  await api(request, "POST", "/api/entries", { type: "text", title: "Tabtest Gamma", content: "gemeinsames Wort", group_id: family });

  await api(request, "POST", "/api/entries", { type: "text", title: "Tabtest ohne Gruppe", content: "lose" });
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  await expect(tabs.getByRole("link", { name: /^Alle/ })).toHaveAttribute("aria-current", "true");
  await expect(tabs.getByRole("link", { name: /^Ohne Gruppe/ })).toBeVisible();
  await tabs.getByRole("link", { name: /^Tab-Arbeit/ }).click();
  await expect(page).toHaveURL(new RegExp(`gruppe=${work}`));
  await expect(page.locator("#entries .entry-row")).toHaveCount(2);
  await expect(page.locator("#entry-count")).toHaveText("2 Einträge");
  await page.locator("#search").fill("Beta");
  await expect(page.locator("#entries .entry-row")).toHaveCount(1);
  await expect(page.locator("#entry-count")).toHaveText("1 Eintrag");
  await page.locator("#search").fill("Gamma");
  await expect(page.locator("#entries .entry-row")).toHaveCount(0);
  await page.locator("#search").fill("");
  await page.reload();
  await expect(tabs.getByRole("link", { name: /^Tab-Arbeit/ })).toHaveAttribute("aria-current", "true");
  await expect(page.locator("#entries .entry-row")).toHaveCount(2);
  await page.goBack();
  await expect(tabs.getByRole("link", { name: /^Alle/ })).toHaveAttribute("aria-current", "true");

  // A new entry defaults to the active tab; the group can be changed in the detail view.
  await tabs.getByRole("link", { name: /^Tab-Familie/ }).click();
  await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
  await expect(page.locator("#group").getByRole("radio", { name: "Tab-Familie" })).toBeChecked();
  await page.getByLabel("Titel (optional)").fill("Tabtest Delta");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
  await pasteIntoEditor(page, "Delta Inhalt");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Tabtest Delta");
  await expect(page.locator("#detail-group").getByRole("radio", { name: "Tab-Familie" })).toBeChecked();
  await page.locator("#detail-group").getByRole("radio", { name: "Tab-Arbeit" }).check();
  await expect(page.locator("#notice")).toContainText("Gruppe „Tab-Arbeit“ gespeichert");
  expect((await api(request, "GET", `/api/entries/${page.url().split("/").pop()}`)).group_id).toBe(work);

  // Move selected entries from the list.
  await page.goto(`/?gruppe=${work}`);
  await expect(page.locator("#entries .entry-row")).toHaveCount(3);
  await page.locator("#entries .entry-row", { hasText: "Tabtest Delta" }).getByRole("checkbox").check();
  await page.locator("#move-group").selectOption(family);
  await expect(page.locator("#notice")).toContainText("1 Eintrag verschoben");
  await expect(page.locator("#entries .entry-row")).toHaveCount(2);

  // Deleting a group keeps its entries; the dialog names how many are affected.
  await page.goto("/einstellungen");
  let message = "";
  page.once("dialog", dialog => { message = dialog.message(); dialog.accept(); });
  await page.locator(".group-row", { has: page.getByLabel("Name der Gruppe Tab-Familie") }).getByRole("button", { name: "Löschen" }).click();
  await expect(page.locator("#notice")).toContainText("2 Einträge wurden nach „Ohne Gruppe“ verschoben");
  expect(message).toContain("Die 2 Einträge bleiben erhalten");
  await page.goto(`/?gruppe=${family}`);
  await expect(tabs.getByRole("link", { name: /^Alle/ })).toHaveAttribute("aria-current", "true");
  await expect(page).not.toHaveURL(/gruppe=/);
  await page.goto("/?gruppe=ohne");
  await expect(page.locator("#entries .entry-row", { hasText: "Tabtest Gamma" })).toHaveCount(1);
  await expect(page.locator("#entries .entry-row", { hasText: "Tabtest Delta" })).toHaveCount(1);
});

test("new entry form: format, language and groups share one row below the title, language is disabled instead of hidden, import button sits beside the title", async ({ page, request }) => {
  for (const name of ["Layout-Gruppe", "Zweite Layout-Gruppe", "Dritte Layout-Gruppe", "Vierte Layout-Gruppe", "Fünfte Layout-Gruppe", "Sechste Layout-Gruppe", "Siebte Layout-Gruppe", "Achte Layout-Gruppe"]) await api(request, "POST", "/api/groups", { name });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/?neu");
  const formatSelect = page.getByRole("combobox", { name: "Format", exact: true });
  const languageSelect = page.getByRole("combobox", { name: "Sprache", exact: true });
  await expect(formatSelect).toHaveValue("auto");
  await expect(languageSelect).toBeVisible();
  await expect(languageSelect).toBeEnabled();
  await expect(page.locator("#language-hint")).toHaveText("Wird anhand des Inhalts erkannt.");
  const box = async locator => (await locator.boundingBox());
  const title = await box(page.locator("#title"));
  const importButton = await box(page.locator("#import-source"));
  const language = await box(page.locator("#language"));
  const format = await box(page.locator("#type"));
  const group = await box(page.locator("#group"));
  const firstPill = await box(page.locator("#group .pill span").first());
  expect(Math.abs(importButton.y - title.y)).toBeLessThan(12);
  expect(importButton.x).toBeGreaterThan(title.x + title.width);
  expect(format.y).toBeGreaterThan(title.y + title.height);
  expect(Math.abs(language.y - format.y)).toBeLessThan(2);
  expect(Math.abs(group.y - format.y)).toBeLessThan(2);
  expect(format.x + format.width).toBeLessThan(language.x);
  expect(language.x + language.width).toBeLessThan(group.x);
  expect(firstPill.height).toBeCloseTo(format.height, 0);
  expect(Math.abs(firstPill.y - format.y)).toBeLessThan(2);
  const labels = await Promise.all(["#format-field label", "#language-field label", "#group-field .field-label"].map(sel => page.locator(sel).evaluate(n => Math.round(n.getBoundingClientRect().top))));
  expect(new Set(labels).size).toBe(1);
  expect(await page.locator("#group").evaluate(n => n.scrollHeight > 36 * 1.5)).toBe(true);
  expect(group.x + group.width).toBeLessThanOrEqual(1440);

  await formatSelect.selectOption("code");
  await expect(languageSelect).toBeEnabled();
  await formatSelect.selectOption("rich");
  await expect(page.locator("#import-source")).toBeHidden();
  await expect(languageSelect).toBeVisible();
  await expect(languageSelect).toBeDisabled();
  expect(await box(page.locator("#language"))).toEqual(language);

  await page.setViewportSize({ width: 375, height: 800 });
  await formatSelect.selectOption("code");
  const narrow = await Promise.all(["#title", "#type", "#language", "#group", "#import-source"].map(id => box(page.locator(id))));
  for (const b of narrow) expect(b.x + b.width).toBeLessThanOrEqual(375);
  expect(narrow[2].y).toBeGreaterThan(narrow[1].y);
  expect(narrow[3].y).toBeGreaterThan(narrow[2].y);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("page container is wider and header, content and footer share the same edges", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  for (const path of ["/", "/?neu", "/einstellungen"]) {
    await page.goto(path);
    await expect(page.locator("main")).toBeVisible();
    const edges = await page.evaluate(() => {
      const inner = (n, pad) => { const r = n.getBoundingClientRect(); return [Math.round(r.left + pad), Math.round(r.right - pad)]; };
      const nav = document.querySelector(".masthead nav").getBoundingClientRect();
      const brand = document.querySelector(".brand").getBoundingClientRect();
      return { main: inner(document.querySelector("main"), 24), footer: inner(document.querySelector("footer"), 24), header: [Math.round(brand.left), Math.round(nav.right)] };
    });
    expect(edges.main[1] - edges.main[0]).toBe(1280);
    expect(edges.footer).toEqual(edges.main);
    expect(edges.header).toEqual(edges.main);
  }
});

test("mobile tabs scroll horizontally", async ({ page, request }) => {
  for (const name of ["Mobil-Eins", "Mobil-Zwei", "Mobil-Drei", "Mobil-Vier", "Mobil-Fünf", "Mobil-Sechs"]) await api(request, "POST", "/api/groups", { name: `${name} mit langem Namen` });
  await page.setViewportSize({ width: 375, height: 800 });
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  await expect(tabs).toBeVisible();
  expect(await tabs.evaluate(n => n.scrollWidth > n.clientWidth && getComputedStyle(n).overflowX === "auto")).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("inline group: the + tab turns into an input, Enter adds the tab and the overview state stays", async ({ page, request }) => {
  await api(request, "POST", "/api/entries", { type: "text", title: "Inline Zustand", content: "inline-zustand" });
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  const plus = tabs.getByRole("button", { name: "Neue Gruppe" });
  const field = tabs.getByRole("textbox", { name: "Name der neuen Gruppe" });
  await expect(plus).toBeVisible();
  await expect(field).toBeHidden();
  expect((await plus.boundingBox()).x).toBeGreaterThan((await tabs.getByRole("link", { name: /^Alle/ }).boundingBox()).x);

  await page.locator("#search").fill("inline-zustand");
  await page.locator("#sort").selectOption("size");
  await page.locator("#order").selectOption("asc");
  await expect(page.locator("#entries .entry-row")).toHaveCount(1);

  await plus.click();
  await expect(field).toBeFocused();
  await expect(plus).toBeHidden();
  await page.keyboard.type("Inline-Neu");
  await page.keyboard.press("Enter");

  await expect(tabs.getByRole("link", { name: /^Inline-Neu/ })).toBeVisible();
  await expect(page.locator("#notice")).toContainText("Gruppe „Inline-Neu“ wurde angelegt");
  await expect(page).toHaveURL(/\/$/);
  await expect(page.locator("#search")).toHaveValue("inline-zustand");
  await expect(page.locator("#sort")).toHaveValue("size");
  await expect(page.locator("#order")).toHaveValue("asc");
  await expect(page.locator("#entries .entry-row")).toHaveCount(1);
  await expect(tabs.getByRole("link", { name: /^Alle/ })).toHaveAttribute("aria-current", "true");
  await expect(plus).toBeVisible();
  await expect(plus).toBeFocused();
  await expect(field).toBeHidden();
  const { groups } = await api(request, "GET", "/api/groups");
  expect(groups.filter(g => g.name === "Inline-Neu")).toHaveLength(1);

  // The new tab is usable at once, and the active tab survives creating another group.
  await tabs.getByRole("link", { name: /^Inline-Neu/ }).click();
  await expect(page).toHaveURL(/gruppe=/);
  await plus.click();
  await page.keyboard.type("Inline-Zwei");
  await tabs.getByRole("button", { name: "Gruppe anlegen" }).click();
  await expect(tabs.getByRole("link", { name: /^Inline-Zwei/ })).toBeVisible();
  await expect(tabs.getByRole("link", { name: /^Inline-Neu/ })).toHaveAttribute("aria-current", "true");
});

test("inline group: Escape, empty blur, empty and duplicate names create nothing", async ({ page, request }) => {
  await api(request, "POST", "/api/groups", { name: "Inline-Vorhanden" });
  const before = (await api(request, "GET", "/api/groups")).groups.length;
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  const plus = tabs.getByRole("button", { name: "Neue Gruppe" });
  const field = tabs.getByRole("textbox", { name: "Name der neuen Gruppe" });
  const message = page.locator("#group-add-msg");

  await plus.click();
  await page.keyboard.type("Wird verworfen");
  await page.keyboard.press("Escape");
  await expect(field).toBeHidden();
  await expect(plus).toBeFocused();
  await plus.click();
  await expect(field).toHaveValue("");

  await page.keyboard.press("Enter");
  await expect(message).toHaveText("Bitte einen Namen eingeben.");
  await expect(field).toBeVisible();
  await page.keyboard.type("   ");
  await page.keyboard.press("Enter");
  await expect(message).toHaveText("Bitte einen Namen eingeben.");

  await field.fill("inline-VORHANDEN");
  await page.keyboard.press("Enter");
  await expect(message).toContainText("gibt es schon");
  await expect(field).toBeFocused();
  await expect(field).toHaveValue("inline-VORHANDEN");
  await field.fill("Anders");
  await expect(message).toBeHidden();

  // Blur with text keeps the input; blur on an empty input cancels.
  await page.locator("#search").click();
  await expect(field).toHaveValue("Anders");
  await field.fill("");
  await page.locator("#search").click();
  await expect(field).toBeHidden();
  await expect(plus).toBeVisible();

  expect((await api(request, "GET", "/api/groups")).groups).toHaveLength(before);
  await expect(page).toHaveURL(/\/$/);
});

test("inline group: the server rejects what the page cannot know, in the same place", async ({ page, request }) => {
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  await tabs.getByRole("button", { name: "Neue Gruppe" }).click();
  // Another device creates the same group between page load and Enter.
  await api(request, "POST", "/api/groups", { name: "Inline-Rennen" });
  await page.keyboard.type("Inline-Rennen");
  await page.keyboard.press("Enter");
  await expect(page.locator("#group-add-msg")).toHaveText("Eine Gruppe mit diesem Namen existiert bereits");
  await expect(tabs.getByRole("textbox", { name: "Name der neuen Gruppe" })).toBeFocused();
  await expect(page).toHaveURL(/\/$/);
});

test("inline group on mobile: the + tab stays reachable and the page does not scroll sideways", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 800 });
  await page.goto("/");
  const tabs = page.getByRole("navigation", { name: "Gruppen" });
  const plus = tabs.getByRole("button", { name: "Neue Gruppe" });
  await plus.scrollIntoViewIfNeeded();
  await expect(plus).toBeInViewport();
  await plus.click();
  const field = tabs.getByRole("textbox", { name: "Name der neuen Gruppe" });
  await expect(field).toBeInViewport();
  const box = await field.boundingBox();
  expect(box.x + box.width).toBeLessThanOrEqual(375);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await field.fill("Inline-Mobil");
  await tabs.getByRole("button", { name: "Gruppe anlegen" }).click();
  await expect(tabs.getByRole("link", { name: /^Inline-Mobil/ })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test("AI setup is easy to find: settings link with text and section navigation", async ({ page }) => {
  await page.goto("/");
  const link = page.getByRole("link", { name: "Einstellungen" });
  await expect(link).toBeVisible();
  await expect(link).toContainText("Einstellungen");

  await page.goto("/einstellungen");
  const nav = page.getByRole("navigation", { name: "Abschnitte der Einstellungen" });
  await expect(nav.getByRole("link")).toHaveText(["KI", "Gruppen", "Sicherung"]);
  await nav.getByRole("link", { name: "Gruppen" }).click();
  await expect(page.getByRole("heading", { name: "Gruppen", exact: true })).toBeInViewport();
  await expect(page).toHaveURL(/#gruppen$/);
  await expect(page.locator("#ai-manual")).toBeVisible();
  await expect(page.locator("#ai-foundry")).toBeHidden();
});

test("AI title: paste, import and typing propose a title; user titles are never overwritten", async ({ page }) => {
  const mock = await mockAI();
  try {
    await configureAI(page, mock);
    await expect(page.getByLabel("API-Key", { exact: true })).toHaveValue("");
    await expect(page.locator("#ai-key-help")).toContainText("API-Key ist gespeichert");
    await page.getByRole("button", { name: "Verbindung testen" }).click();
    await expect(page.locator("#ai-result")).toHaveText("Verbindung erfolgreich.");
    mock.calls = 0;
    mock.bodies = [];

    await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
    await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
    await pasteIntoEditor(page, "x".repeat(6000));
    await expect(page.locator("#title")).toHaveValue("Mock-Titel zur Eingabe");
    await expect(page.locator("#title-status")).toContainText("per KI vorgeschlagen");
    const user = mock.bodies[0].messages[1].content;
    expect(user.length).toBe(4000);
    expect(mock.bodies[0].model).toBe("mock-modell");

    // A title typed by the user wins over every later automatic proposal.
    await page.locator("#title").fill("Mein eigener Titel");
    await pasteIntoEditor(page, "\nnoch mehr eingefügter Text");
    await page.waitForTimeout(400);
    await expect(page.locator("#title")).toHaveValue("Mein eigener Titel");
    const before = mock.calls;
    await page.locator(".cm-content").click();
    await page.keyboard.type(" und etwas getippter Text, der lang genug ist");
    await page.waitForTimeout(2200);
    await expect(page.locator("#title")).toHaveValue("Mein eigener Titel");
    expect(mock.calls).toBe(before);

    // The regenerate button is the explicit way to replace it.
    await page.getByRole("button", { name: "Neu erzeugen" }).click();
    await expect(page.locator("#title")).toHaveValue("Mock-Titel zur Eingabe");
    expect(mock.calls).toBe(before + 1);

    // Reading a text file proposes a title as well.
    await page.reload();
    await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
    await page.locator("#source-file").setInputFiles({ name: "notiz.txt", mimeType: "text/plain", buffer: Buffer.from("Inhalt der Datei") });
    await expect(page.locator("#title")).toHaveValue("Mock-Titel zur Eingabe");
    await page.getByRole("button", { name: "Speichern" }).click();
    await expect(page.locator("#detail-title")).toHaveText("Mock-Titel zur Eingabe");
  } finally {
    await mock.close();
  }
});

test("AI title falls back silently to the first meaningful line when the endpoint fails", async ({ page }) => {
  const mock = await mockAI(500);
  try {
    await configureAI(page, mock);
    await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
    await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("markdown");
    await pasteIntoEditor(page, "\n# Wochenplanung Backup\n\nMontag: Sicherung prüfen");
    await expect(page.locator("#title")).toHaveValue("Wochenplanung Backup");
    await expect(page.locator("#title-status")).toContainText("aus dem Inhalt abgeleitet");
    await expect(page.locator("#notice")).toBeHidden();
    await page.getByRole("button", { name: "Speichern" }).click();
    await expect(page.locator("#detail-title")).toHaveText("Wochenplanung Backup");
  } finally {
    await mock.close();
  }
});

test("footer shows the build version", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("footer")).toContainText(/mcp-pastebin v\d+\.\d+\.\d+/);
});

test("format detection: prose, Markdown and code are recognised, HTML paste becomes rich text, a manual choice wins", async ({ page, request }) => {
  await page.goto("/?neu");
  const hint = page.locator("#format-hint");
  const format = page.getByRole("combobox", { name: "Format", exact: true });
  await expect(format).toHaveValue("auto");
  await expect(format.locator("option:checked")).toHaveText("Automatisch erkennen");
  const languageSelect = page.getByRole("combobox", { name: "Sprache", exact: true });
  await expect(languageSelect).toBeEnabled();
  await expect(languageSelect.locator("option:checked")).toHaveText("Automatisch erkennen");

  await pasteIntoEditor(page, "Können wir mit Starten, sobald GRS verfügbar ist, sollten wir in Prod aber darauf wechseln.");
  await expect(hint).toHaveText("Erkannt: Text");
  await expect(languageSelect).toBeDisabled();

  await clearEditor(page);
  await pasteIntoEditor(page, "# Sprint-Notizen\n\n- Release verschoben\n- Doku ergänzen\n\nMehr im [Wiki](https://example.org).");
  await expect(hint).toHaveText("Erkannt: Markdown");
  await expect(languageSelect).toBeDisabled();

  // Typing is detected as well (debounced); code shows its language.
  await clearEditor(page);
  await page.keyboard.insertText("package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hallo\")\n}\n");
  await expect(hint).toHaveText("Erkannt: Quellcode (Go)");
  await expect(languageSelect).toBeEnabled();
  await expect(page.locator("#language-hint")).toHaveText("Erkannt: Go");

  await clearEditor(page);
  await pasteIntoEditor(page, "#!/bin/bash\nset -eu\necho \"fertig\"\n");
  await expect(hint).toHaveText("Erkannt: Quellcode (Shell)");
  await clearEditor(page);
  await pasteIntoEditor(page, "import os\n\ndef main():\n    print(os.getcwd())\n\nif __name__ == '__main__':\n    main()\n");
  await expect(hint).toHaveText("Erkannt: Quellcode (Python)");
  await clearEditor(page);
  await pasteIntoEditor(page, "Ein ganz normaler deutscher Satz ohne jede Technik.");
  await expect(hint).toHaveText("Erkannt: Text");
  await expect(languageSelect).toBeDisabled();

  // A manual format is never overwritten; detection resumes when "Automatisch erkennen" is chosen again.
  const source = "package main\r\n\r\nfunc main() {\r\n\tprintln(\"genau so\")  \r\n}\r\n";
  await format.selectOption("text");
  await clearEditor(page);
  await pasteIntoEditor(page, source);
  await expect(hint).toHaveText("");
  await expect(languageSelect).toBeDisabled();
  await expect(page.locator("#language-hint")).toHaveText("");
  await page.waitForTimeout(500);
  await expect(format).toHaveValue("text");
  await format.selectOption("auto");
  await expect(hint).toHaveText("Erkannt: Quellcode (Go)");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-type")).toHaveText("Quellcode");
  const id = page.url().split("/").pop();
  expect(await (await request.get(`/raw/${id}`)).body()).toEqual(Buffer.from(source));
  expect(await api(request, "GET", `/api/entries/${id}`)).toMatchObject({ type: "code", language: "Go" });

  // A manual choice also survives a save.
  await page.goto("/?neu");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
  await pasteIntoEditor(page, "package main\n\nfunc main() {}\n");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-type")).toHaveText("Reiner Text");

  // Formatted clipboard HTML becomes rich text; plain spans from a code editor do not.
  await page.goto("/?neu");
  await pasteHTML(page, "<div><span>package</span> <span>main</span></div>", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(1)\n}\n");
  await expect(page.locator("#format-hint")).toHaveText("Erkannt: Quellcode (Go)");
  await page.reload();
  await pasteHTML(page, "<h2>Titel</h2><p><b>fett</b> und <a href=\"https://example.org\">Link</a></p><script>x()</script>", "Titel\nfett und Link");
  await expect(page.locator("#format-hint")).toHaveText("Erkannt: Text mit Formatierung");
  await expect(page.locator("#rich-editor")).toBeVisible();
  await expect(page.locator("#source-panel")).toBeHidden();
  await expect(page.locator("#rich-editor b")).toHaveText("fett");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-type")).toHaveText("Text mit Formatierung");
  const rich = await api(request, "GET", `/api/entries/${page.url().split("/").pop()}`);
  expect(rich.type).toBe("rich");
  expect(rich.content).toContain("<b>fett</b>");
  expect(rich.content).not.toContain("script");
});

test("group labels are a keyboard-operable radio group and align with the action buttons in the detail view", async ({ page, request }) => {
  // Other tests leave groups behind; start from none so the row is not wrapped.
  for (const g of (await api(request, "GET", "/api/groups")).groups) await api(request, "DELETE", `/api/groups/${g.id}`);
  const names = ["Pill-A", "Pill-B", "Pill-C"];
  for (const name of names) await api(request, "POST", "/api/groups", { name });
  const { groups } = await api(request, "GET", "/api/groups");
  const [a, b] = names.map(n => groups.find(g => g.name === n).id);
  const entry = await api(request, "POST", "/api/entries", { type: "text", title: "Pill-Eintrag", content: "x", group_id: a });
  await page.goto(`/entry/${entry.id}`);
  const pills = page.getByRole("radiogroup", { name: "Gruppe" });
  await expect(pills.getByRole("radio")).toHaveCount((await api(request, "GET", "/api/groups")).groups.length + 1);
  await expect(pills.getByRole("radio", { name: "Pill-A" })).toBeChecked();

  // Pills and both buttons share one row, without a label above them.
  const centre = async locator => { const box = await locator.boundingBox(); return box.y + box.height / 2; };
  const edit = page.getByRole("button", { name: "Bearbeiten" });
  const remove = page.getByRole("button", { name: "Eintrag löschen" });
  const row = await Promise.all([pills.getByText("Pill-A"), pills.getByText("Ohne Gruppe"), edit, remove].map(centre));
  for (const y of row) expect(Math.abs(y - row[0])).toBeLessThan(2);
  const editBox = await edit.boundingBox(), removeBox = await remove.boundingBox();
  expect(editBox.x + editBox.width).toBeLessThanOrEqual(removeBox.x);

  // Arrow keys move the selection and save it at once.
  await pills.getByRole("radio", { name: "Pill-A" }).focus();
  await page.keyboard.press("ArrowRight");
  await expect(pills.getByRole("radio", { name: "Pill-B" })).toBeChecked();
  await expect(page.locator("#notice")).toContainText("Gruppe „Pill-B“ gespeichert");
  expect((await api(request, "GET", `/api/entries/${entry.id}`)).group_id).toBe(b);
  await pills.getByRole("radio", { name: "Ohne Gruppe" }).check();
  await expect(page.locator("#notice")).toContainText("ohne Gruppe");
  expect((await api(request, "GET", `/api/entries/${entry.id}`)).group_id).toBe("");

  // Many groups wrap instead of overflowing; on mobile the row moves below the title.
  for (let i = 1; i <= 12; i++) await api(request, "POST", "/api/groups", { name: `Viele-Gruppen-${i}` });
  await page.reload();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.setViewportSize({ width: 375, height: 800 });
  await page.reload();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  const title = await page.locator("#detail-title").boundingBox();
  expect((await pills.boundingBox()).y).toBeGreaterThan(title.y + title.height);
  expect((await edit.boundingBox()).x + (await edit.boundingBox()).width).toBeLessThanOrEqual(375);
});

async function addFile(request, id, name, data) {
  const file = await api(request, "POST", `/api/entries/${id}/files`, { name, size: data.length });
  const response = await request.fetch(`/api/entries/${id}/files/${file.id}`, {
    method: "PUT", headers: { ...json, "Upload-Offset": "0", "Content-Type": "application/octet-stream" }, data,
  });
  expect(response.ok()).toBeTruthy();
  await api(request, "POST", `/api/entries/${id}/files/${file.id}/complete`);
  return file;
}

test("edit: every field, byte-exact code, files, group, search index and modified date", async ({ page, request }) => {
  for (const name of ["Edit-Alt", "Edit-Neu"]) await api(request, "POST", "/api/groups", { name });
  const { groups } = await api(request, "GET", "/api/groups");
  const [oldGroup, newGroup] = ["Edit-Alt", "Edit-Neu"].map(n => groups.find(g => g.name === n).id);
  const source = "\ufeffpackage main\r\n\r\nfunc main() {\r\n\tprintln(\"alt\")  \r\n}\r\n";
  const expires = new Date(Date.now() + 7 * 864e5).toISOString();
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Edit-Titel", content: source, language: "Go", group_id: oldGroup, expires });
  await addFile(request, entry.id, "behalten.txt", Buffer.from("bleibt"));
  await addFile(request, entry.id, "weg.txt", Buffer.from("weg"));

  await page.goto(`/entry/${entry.id}`);
  await expect(page.locator("#detail-meta")).not.toContainText("Geändert am");
  await page.getByRole("button", { name: "Bearbeiten" }).click();
  await expect(page).toHaveURL(/\/entry\/[a-f0-9]+\?bearbeiten$/);
  await expect(page.getByRole("heading", { name: "Eintrag bearbeiten" })).toBeVisible();
  await expect(page.getByLabel("Titel (optional)")).toHaveValue("Edit-Titel");
  await expect(page.getByRole("combobox", { name: "Format", exact: true })).toHaveValue("code");
  await expect(page.locator("#language")).toHaveValue("Go");
  await expect(page.locator("#group").getByRole("radio", { name: "Edit-Alt" })).toBeChecked();
  await expect(page.locator("#expires")).not.toHaveValue("");
  await expect(page.locator("#edit-files .file-row")).toHaveCount(2);
  await expect(page.getByRole("button", { name: "Abbrechen" })).toBeVisible();

  const editFormat = await page.locator("#type").boundingBox();
  const editLanguage = await page.locator("#language").boundingBox();
  const editGroup = await page.locator("#group").boundingBox();
  await expect(page.locator("#language")).toBeEnabled();
  expect(Math.abs(editLanguage.y - editFormat.y)).toBeLessThan(2);
  expect(Math.abs(editGroup.y - editFormat.y)).toBeLessThan(2);

  await page.getByLabel("Titel (optional)").fill("Edit-Titel neu");
  await page.locator(".cm-content").click();
  await page.keyboard.press("ControlOrMeta+End");
  await page.keyboard.type("// ZZEinzigartig");
  await page.locator("#group").getByRole("radio", { name: "Edit-Neu" }).check();
  await page.locator("#edit-files .file-row", { hasText: "weg.txt" }).getByRole("button", { name: "Entfernen" }).click();
  await expect(page.locator("#edit-files .file-row", { hasText: "weg.txt" })).toContainText("Wird beim Speichern entfernt");
  await page.locator("#new-file-input").setInputFiles({ name: "neu.txt", mimeType: "text/plain", buffer: Buffer.from("neu") });
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Edit-Titel neu");
  await expect(page.locator("#notice")).toContainText("Alle Dateien", { timeout: 15000 });
  await expect(page.locator("#detail-meta")).toContainText("Geändert am");
  await expect(page.locator("#detail-files .file-row")).toHaveCount(2);
  await expect(page.locator("#detail-files")).toContainText("behalten.txt");
  await expect(page.locator("#detail-files")).toContainText("neu.txt");
  await expect(page.locator("#detail-files")).not.toContainText("weg.txt");
  await expect(page.locator("#detail-group").getByRole("radio", { name: "Edit-Neu" })).toBeChecked();

  expect(await (await request.get(`/raw/${entry.id}`)).body()).toEqual(Buffer.from(`${source}// ZZEinzigartig`));
  const saved = await api(request, "GET", `/api/entries/${entry.id}`);
  expect(saved).toMatchObject({ id: entry.id, created: entry.created, expires: entry.expires, type: "code", language: "Go", group_id: newGroup, title: "Edit-Titel neu" });
  expect(saved.modified).toBeTruthy();
  const hits = async q => (await api(request, "GET", `/api/entries?q=${encodeURIComponent(q)}`)).entries.map(e => e.id);
  expect(await hits("ZZEinzigartig")).toContain(entry.id);
  expect(await hits("weg.txt")).not.toContain(entry.id);
  expect(await hits("Edit-Titel neu")).toContain(entry.id);
});

test("edit: untouched rich text stays byte-exact, the title is never replaced automatically, cancel returns to the entry", async ({ page, request }) => {
  const entry = await api(request, "POST", "/api/entries", { type: "rich", title: "Rich-Edit", content: "<p>Hallo <b>Welt</b> &amp; Co</p><ul><li>eins</li></ul>" });
  const stored = (await api(request, "GET", `/api/entries/${entry.id}`)).content;
  await page.goto(`/entry/${entry.id}?bearbeiten`);
  await expect(page.locator("#rich-editor b")).toHaveText("Welt");
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#notice")).toContainText("Änderungen wurden verschlüsselt gespeichert");
  expect((await api(request, "GET", `/api/entries/${entry.id}`)).content).toBe(stored);

  const text = await api(request, "POST", "/api/entries", { type: "text", title: "Fester Titel", content: "alter Text" });
  await page.goto(`/entry/${text.id}`);
  await page.getByRole("button", { name: "Bearbeiten" }).click();
  await clearEditor(page);
  await pasteIntoEditor(page, "Ein völlig anderer Text, aus dem sonst ein neuer Titel abgeleitet würde.");
  await page.waitForTimeout(1500);
  await expect(page.getByLabel("Titel (optional)")).toHaveValue("Fester Titel");
  await page.getByRole("button", { name: "Neu erzeugen" }).click();
  await expect(page.getByLabel("Titel (optional)")).not.toHaveValue("Fester Titel");

  await page.getByLabel("Titel (optional)").fill("Nicht gespeichert");
  await page.getByRole("button", { name: "Abbrechen" }).click();
  await expect(page).toHaveURL(`/entry/${text.id}`);
  await expect(page.locator("#detail-title")).toHaveText("Fester Titel");
  expect((await api(request, "GET", `/api/entries/${text.id}`)).content).toBe("alter Text");
  await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
  await expect(page.getByRole("heading", { name: "Neuer Eintrag" })).toBeVisible();
  await expect(page.getByLabel("Titel (optional)")).toHaveValue("");
  await expect(page.getByRole("button", { name: "Abbrechen" })).toBeHidden();
});

// Reads the PNG from the clipboard; returns its decoded size and how many distinct colours it shows.
async function clipboardImage(page) {
  const result = await page.evaluate(async () => {
    const [item] = await navigator.clipboard.read();
    if (!item.types.includes("image/png")) return { types: item.types };
    const blob = await item.getType("image/png");
    const bitmap = await createImageBitmap(blob);
    const canvas = document.createElement("canvas");
    canvas.width = bitmap.width;
    canvas.height = bitmap.height;
    const ctx = canvas.getContext("2d");
    ctx.drawImage(bitmap, 0, 0);
    const colours = new Set();
    const { data } = ctx.getImageData(0, 0, canvas.width, canvas.height);
    for (let i = 0; i < data.length; i += 4 * 97) colours.add(`${data[i]},${data[i + 1]},${data[i + 2]}`);
    const reader = new FileReader();
    const base64 = await new Promise(resolve => { reader.onload = () => resolve(String(reader.result).split(",")[1]); reader.readAsDataURL(blob); });
    return { types: item.types, width: bitmap.width, height: bitmap.height, colours: colours.size, corner: [...data.slice(0, 3)], base64 };
  });
  expect(result.types).toEqual(["image/png"]);
  return result;
}
function saveImage(image, name) {
  if (process.env.MCP_PASTEBIN_IMAGE_DIR) writeFileSync(join(process.env.MCP_PASTEBIN_IMAGE_DIR, name), Buffer.from(image.base64, "base64"));
}

test("copy as image: code with line numbers becomes a PNG in the clipboard at the displayed size", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const source = Array.from({ length: 60 }, (_, i) => `func f${i}() string { return "Zeile ${i + 1}" } // Kommentar`).join("\n");
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Bild Code", content: source, language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  await expect(page.locator(".chroma .ln").first()).toBeVisible();
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Bild kopiert");
  await expect(page.getByRole("button", { name: "Als Bild kopieren" })).toBeEnabled();
  const box = await page.locator("#rendered").evaluate(node => ({ width: node.scrollWidth, height: node.scrollHeight }));
  const image = await clipboardImage(page);
  expect(image.width).toBeGreaterThanOrEqual(box.width * 2 - 2);
  expect(image.width).toBeLessThanOrEqual(box.width * 2 + 2);
  expect(Math.abs(image.height - box.height * 2)).toBeLessThanOrEqual(2);
  expect(image.corner).toEqual([255, 255, 255]);
  expect(image.colours).toBeGreaterThan(4);
  saveImage(image, "code.png");
});

test("copy as image: rendered Markdown, rich text and plain text; files-only entries have no button", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const markdown = await api(request, "POST", "/api/entries", { type: "markdown", title: "Bild Markdown", content: "# Überschrift\n\nText mit **fett**, `code` und einer Liste:\n\n- eins\n- zwei\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n> Zitat\n\n```go\nfmt.Println(\"hi\")\n```\n" });
  const rich = await api(request, "POST", "/api/entries", { type: "rich", title: "Bild Rich", content: "<h2>Rich</h2><p>Hallo <b>Welt</b></p>" });
  const text = await api(request, "POST", "/api/entries", { type: "text", title: "Bild Text", content: "Reiner Text\n\tmit Tab" });
  for (const [entry, name] of [[markdown, "markdown.png"], [rich, "rich.png"], [text, "text.png"]]) {
    await page.goto(`/entry/${entry.id}`);
    await expect(page.locator("#rendered")).not.toBeEmpty();
    await page.getByRole("button", { name: "Als Bild kopieren" }).click();
    await expect(page.locator("#notice")).toContainText("Bild kopiert");
    const box = await page.locator("#rendered").evaluate(node => ({ width: node.scrollWidth, height: node.scrollHeight }));
    const image = await clipboardImage(page);
    expect(Math.abs(image.width - box.width * 2)).toBeLessThanOrEqual(2);
    expect(Math.abs(image.height - box.height * 2)).toBeLessThanOrEqual(2);
    expect(image.colours).toBeGreaterThan(2);
    saveImage(image, name);
  }
  const files = await api(request, "POST", "/api/entries", { type: "files", title: "Nur Datei" });
  await page.goto(`/entry/${files.id}`);
  await expect(page.locator("#detail-title")).toHaveText("Nur Datei");
  await expect(page.locator("#copy-image")).toBeHidden();
});

// Records the HTML each image part is rendered from (html-to-image serialises it into an SVG).
async function recordImageSources(page) {
  await page.addInitScript(() => {
    const serialize = XMLSerializer.prototype.serializeToString;
    window.__imageSources = [];
    XMLSerializer.prototype.serializeToString = function (node) {
      const text = serialize.call(this, node);
      if (text.includes("foreignObject")) window.__imageSources.push(text);
      return text;
    };
  });
}
const lineNumbers = html => [...html.matchAll(/class="ln"[^>]*>\s*(\d+)\s*</g)].map(match => Number(match[1]));

test("copy as image: short content is one image and shows no part buttons", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Kurz", content: "a := 1\nb := 2", language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toHaveText("Bild kopiert.");
  await expect(page.locator("#image-parts")).toBeHidden();
  await expect(page.getByRole("button", { name: /Bild \d+ von \d+ kopieren/ })).toHaveCount(0);
});

test("copy as image: long code is split at line boundaries into parts of at most 9,600 px", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await recordImageSources(page);
  const source = Array.from({ length: 400 }, (_, i) => `func f${i}() string { return "Zeile ${i + 1}" } // Kommentar`).join("\n");
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Langer Code", content: source, language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  await expect(page.locator(".chroma .ln").first()).toBeVisible();
  const box = await page.locator("#rendered").evaluate(node => ({ width: node.scrollWidth, height: node.scrollHeight }));
  expect(box.height * 2).toBeGreaterThan(9600);
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Bild 1 von");
  const buttons = page.getByRole("button", { name: /Bild \d+ von \d+ kopieren/ });
  const count = await buttons.count();
  expect(count).toBeGreaterThanOrEqual(2);
  await expect(page.getByRole("button", { name: `Bild 2 von ${count} kopieren` })).toHaveText("2");
  await expect(buttons.first()).toHaveClass(/copied/);
  await expect(buttons.nth(1)).not.toHaveClass(/copied/);
  const first = await clipboardImage(page);
  expect(first.height).toBeLessThanOrEqual(9600);
  expect(Math.abs(first.width - box.width * 2)).toBeLessThanOrEqual(2);
  saveImage(first, "code-teil-1.png");

  await page.getByRole("button", { name: `Bild 2 von ${count} kopieren` }).click();
  await expect(page.locator("#notice")).toHaveText(`Bild 2 von ${count} kopiert.`);
  await expect(buttons.nth(1)).toHaveClass(/copied/);
  const second = await clipboardImage(page);
  expect(second.height).toBeLessThanOrEqual(9600);
  expect(second.base64).not.toBe(first.base64);
  saveImage(second, "code-teil-2.png");

  let total = 0;
  for (let index = 1; index <= count; index++) {
    await page.getByRole("button", { name: `Bild ${index} von ${count} kopieren` }).click();
    await expect(page.locator("#notice")).toHaveText(`Bild ${index} von ${count} kopiert.`);
    const image = await clipboardImage(page);
    expect(image.height).toBeLessThanOrEqual(9600);
    total += image.height;
  }
  // Every part repeats the 24 px padding above and below the content.
  expect(total).toBeGreaterThanOrEqual(box.height * 2 - 4);
  expect(total).toBeLessThanOrEqual(box.height * 2 + count * 100);

  const sources = await page.evaluate(() => window.__imageSources);
  const numbers = sources.map(lineNumbers).filter(list => list.length).sort((a, b) => a[0] - b[0]);
  expect(numbers).toHaveLength(count);
  expect(numbers[0][0]).toBe(1);
  for (let i = 1; i < numbers.length; i++) expect(numbers[i][0]).toBe(numbers[i - 1].at(-1) + 1);
  expect(numbers.at(-1).at(-1)).toBe(400);
  for (const list of numbers) expect(list).toEqual(Array.from({ length: list.length }, (_, i) => list[0] + i));

  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Bild 1 von");
  await expect(buttons.nth(1)).not.toHaveClass(/copied/);
  await page.reload();
  await expect(page.locator("#image-parts")).toBeHidden();
});

test("copy as image: Markdown with many paragraphs breaks between blocks, never through a line", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await recordImageSources(page);
  const content = Array.from({ length: 220 }, (_, i) => `Absatz ${i + 1}: ${"Lorem ipsum dolor sit amet, ".repeat(6)}`).join("\n\n");
  const entry = await api(request, "POST", "/api/entries", { type: "markdown", title: "Viele Absätze", content });
  await page.goto(`/entry/${entry.id}`);
  await expect(page.locator("#rendered p")).toHaveCount(220);
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Bild 1 von");
  const count = await page.getByRole("button", { name: /Bild \d+ von \d+ kopieren/ }).count();
  expect(count).toBeGreaterThanOrEqual(2);
  for (let index = 1; index <= count; index++) {
    await page.getByRole("button", { name: `Bild ${index} von ${count} kopieren` }).click();
    await expect(page.locator("#notice")).toHaveText(`Bild ${index} von ${count} kopiert.`);
    const image = await clipboardImage(page);
    expect(image.height).toBeLessThanOrEqual(9600);
    if (index === 2) saveImage(image, "markdown-teil-2.png");
  }
  const sources = await page.evaluate(() => window.__imageSources);
  const paragraphs = sources.map(html => [...html.matchAll(/<p[^>]*>Absatz (\d+):/g)].map(match => Number(match[1]))).sort((a, b) => a[0] - b[0]);
  expect(paragraphs).toHaveLength(count);
  expect(paragraphs.flat()).toEqual(Array.from({ length: 220 }, (_, i) => i + 1));
});

test("copy as image: plain text lines and one oversized paragraph are cut within the content", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await recordImageSources(page);
  const lines = Array.from({ length: 700 }, (_, i) => (i % 7 === 3 ? "" : `Zeile ${i + 1} im Klartext`)).join("\n");
  const plain = await api(request, "POST", "/api/entries", { type: "text", title: "Langer Text", content: lines });
  const paragraph = await api(request, "POST", "/api/entries", { type: "markdown", title: "Ein Absatz", content: "wort ".repeat(12000) });
  for (const [entry, name] of [[plain, "text"], [paragraph, "absatz"]]) {
    await page.goto(`/entry/${entry.id}`);
    await expect(page.locator("#rendered")).not.toBeEmpty();
    const height = await page.locator("#rendered").evaluate(node => node.scrollHeight);
    expect(height * 2).toBeGreaterThan(9600);
    await page.getByRole("button", { name: "Als Bild kopieren" }).click();
    await expect(page.locator("#notice")).toContainText("Bild 1 von");
    const count = await page.getByRole("button", { name: /Bild \d+ von \d+ kopieren/ }).count();
    expect(count).toBeGreaterThanOrEqual(2);
    for (let index = 1; index <= count; index++) {
      await page.getByRole("button", { name: `Bild ${index} von ${count} kopieren` }).click();
      await expect(page.locator("#notice")).toHaveText(`Bild ${index} von ${count} kopiert.`);
      const image = await clipboardImage(page);
      expect(image.height).toBeLessThanOrEqual(9600);
      expect(image.colours).toBeGreaterThan(1);
      if (index === 2) saveImage(image, `${name}-teil-2.png`);
    }
    await page.evaluate(() => { window.__imageSources = []; });
  }
});

test("copy as image: more than 20 parts are cut off with a notice", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const source = Array.from({ length: 5000 }, (_, i) => `x${i} := ${i}`).join("\n");
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Sehr lang", content: source, language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Bild 1 von 20 kopiert", { timeout: 60000 });
  await expect(page.locator("#notice")).toContainText("Quelltext kopieren");
  await expect(page.locator("#image-part-buttons button")).toHaveCount(20);
});

test("copy as image: without image clipboard support the PNG is downloaded under the entry title", async ({ page, request }) => {
  await page.addInitScript(() => { delete window.ClipboardItem; });
  const entry = await api(request, "POST", "/api/entries", { type: "markdown", title: "Mein: Titel/Bild", content: "# Hallo\n\nWelt" });
  await page.goto(`/entry/${entry.id}`);
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toBe("Mein Titel Bild.png");
  const bytes = readFileSync(await file.path());
  expect(bytes.subarray(0, 8)).toEqual(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]));
  expect(bytes.readUInt32BE(16)).toBeGreaterThan(200);
  await expect(page.locator("#notice")).toContainText("heruntergeladen");
  await expect(page.locator("#notice")).toContainText("Mein Titel Bild.png");
  await expect(page.locator("#notice")).not.toHaveClass(/error/);
});

test("copy as image: without image clipboard support every part number downloads that part", async ({ page, request }) => {
  await page.addInitScript(() => { delete window.ClipboardItem; });
  const source = Array.from({ length: 400 }, (_, i) => `func f${i}() string { return "Zeile ${i + 1}" } // Kommentar`).join("\n");
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Lang: Code", content: source, language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  const first = page.waitForEvent("download");
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  const count = await (async () => {
    await expect(page.locator("#image-part-buttons button").first()).toBeVisible();
    return page.locator("#image-part-buttons button").count();
  })();
  expect((await first).suggestedFilename()).toBe(`Lang Code-1von${count}.png`);
  await expect(page.locator("#notice")).toContainText("heruntergeladen");
  const second = page.waitForEvent("download");
  await page.getByRole("button", { name: `Bild 2 von ${count} kopieren` }).click();
  const file = await second;
  expect(file.suggestedFilename()).toBe(`Lang Code-2von${count}.png`);
  const bytes = readFileSync(await file.path());
  expect(bytes.subarray(0, 8)).toEqual(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]));
  expect(bytes.readUInt32BE(20)).toBeLessThanOrEqual(9600);
  await expect(page.locator("#notice")).toContainText(`Lang Code-2von${count}.png`);
  await expect(page.locator("#notice")).not.toHaveClass(/error/);
});

// Records the text of every ClipboardItem part that is written (Chromium would sanitise the HTML on read).
async function recordClipboardWrites(page) {
  await page.addInitScript(() => {
    const write = navigator.clipboard.write.bind(navigator.clipboard);
    window.__writes = [];
    navigator.clipboard.write = async items => {
      const record = {};
      for (const type of items[0].types) record[type] = await (await items[0].getType(type)).text();
      window.__writes.push(record);
      return write(items);
    };
  });
}
const teamsParts = page => page.evaluate(() => window.__writes);

test("copy for Teams: Markdown, rich text, code and plain text put reduced HTML and plain text on the clipboard", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await recordClipboardWrites(page);
  const entries = {
    markdown: await api(request, "POST", "/api/entries", { type: "markdown", title: "Teams Markdown", content: "# Überschrift\n\nText mit **fett**, *kursiv*, ~~weg~~, `code` und [Link](https://example.com/x) [böse](javascript:alert(1)).\n\n- eins\n  - unter\n- zwei\n\n1. a\n2. b\n\n- [x] fertig\n- [ ] offen\n\n> Zitat\n\n---\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```\n" }),
    rich: await api(request, "POST", "/api/entries", { type: "rich", title: "Teams Rich", content: "<h2 style=\"color:red\">Rich</h2><p class=\"x\">Hallo <b style=\"font-size:40px\">Welt</b></p><ul><li>eins</li></ul>" }),
    code: await api(request, "POST", "/api/entries", { type: "code", title: "Teams Code", content: "package main\n\nfunc main() {\n\tprintln(\"x\")\n}\n", language: "Go" }),
    text: await api(request, "POST", "/api/entries", { type: "text", title: "Teams Text", content: "Erste Zeile\nZweite Zeile\n\nSiehe https://example.com/pfad." }),
  };
  const copy = async entry => {
    await page.goto(`/entry/${entry.id}`);
    await expect(page.locator("#rendered")).not.toBeEmpty();
    await page.evaluate(() => { window.__writes = []; });
    await page.getByRole("button", { name: "Für Teams kopieren" }).click();
    await expect(page.locator("#notice")).toContainText("Für Teams kopiert.");
    await expect(page.locator("#image-parts")).toBeHidden();
    const writes = await teamsParts(page);
    expect(writes).toHaveLength(1);
    expect(Object.keys(writes[0]).sort()).toEqual(["text/html", "text/plain"]);
    expect(writes[0]["text/html"]).not.toMatch(/class=|style=|<script|<img|<span|<input|javascript:/i);
    const types = await page.evaluate(async () => (await navigator.clipboard.read())[0].types);
    expect(types).toEqual(expect.arrayContaining(["text/html", "text/plain"]));
    return writes[0];
  };

  const markdown = await copy(entries.markdown);
  expect(markdown["text/html"]).toContain("<h1>Überschrift</h1>");
  expect(markdown["text/html"]).toContain("<b>fett</b>, <i>kursiv</i>, <s>weg</s>, <code>code</code>");
  expect(markdown["text/html"]).toContain("<a href=\"https://example.com/x\">Link</a> böse.");
  expect(markdown["text/html"]).toContain("<ul><li>eins<ul><li>unter</li></ul></li><li>zwei</li></ul>");
  expect(markdown["text/html"]).toContain("<ol><li>a</li><li>b</li></ol>");
  expect(markdown["text/html"]).toContain("<li>☑ fertig</li><li>☐ offen</li>");
  expect(markdown["text/html"]).toContain("<blockquote><p>Zitat</p></blockquote><hr>");
  expect(markdown["text/html"]).toContain("<table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>");
  expect(markdown["text/html"]).toContain("<pre><code>func main() {\n\tprintln(\"hi\")\n}</code></pre>");
  await expect(page.locator("#notice")).toContainText("keine Syntax-Hervorhebung");
  expect(markdown["text/plain"]).toContain("- ☑ fertig");

  const rich = await copy(entries.rich);
  expect(rich["text/html"]).toBe("<h2>Rich</h2><p>Hallo <b>Welt</b></p><ul><li>eins</li></ul>");

  const code = await copy(entries.code);
  expect(code["text/html"]).toBe("<p><b>Teams Code (Go)</b></p><pre><code>package main\n\nfunc main() {\n\tprintln(\"x\")\n}</code></pre>");
  expect(code["text/plain"]).toContain("package main\n\nfunc main() {\n\tprintln(\"x\")\n}");
  await expect(page.locator("#notice")).toContainText("Als Bild kopieren");

  const text = await copy(entries.text);
  expect(text["text/html"]).toBe("<p>Erste Zeile<br>Zweite Zeile</p><p>Siehe <a href=\"https://example.com/pfad\">https://example.com/pfad</a>.</p>");
  expect(text["text/plain"]).toBe("Erste Zeile\nZweite Zeile\n\nSiehe https://example.com/pfad.");

  const files = await api(request, "POST", "/api/entries", { type: "files", title: "Nur Datei Teams" });
  await page.goto(`/entry/${files.id}`);
  await expect(page.locator("#detail-title")).toHaveText("Nur Datei Teams");
  await expect(page.locator("#copy-teams")).toBeHidden();
});

test("copy for Teams: long content is cut into numbered parts that each copy on click", async ({ page, context, request }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await recordClipboardWrites(page);
  const source = Array.from({ length: 1100 }, (_, i) => `\tfunc f${i}() string { return "Zeile ${i + 1}" } // <Kommentar> & mehr`).join("\n");
  const entry = await api(request, "POST", "/api/entries", { type: "code", title: "Langer Teams Code", content: source, language: "Go" });
  await page.goto(`/entry/${entry.id}`);
  await page.getByRole("button", { name: "Für Teams kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("Teil 1 von");
  const buttons = page.getByRole("button", { name: /Teil \d+ von \d+ kopieren/ });
  const count = await buttons.count();
  expect(count).toBeGreaterThanOrEqual(3);
  await expect(page.locator("#image-parts")).toBeVisible();
  await expect(page.getByRole("button", { name: `Teil 2 von ${count} kopieren` })).toHaveText("2");
  await expect(buttons.first()).toHaveClass(/copied/);
  await expect(buttons.nth(1)).not.toHaveClass(/copied/);

  for (let index = 2; index <= count; index++) {
    await page.getByRole("button", { name: `Teil ${index} von ${count} kopieren` }).click();
    await expect(page.locator("#notice")).toHaveText(`Teil ${index} von ${count} kopiert.`);
    await expect(buttons.nth(index - 1)).toHaveClass(/copied/);
  }
  const writes = await teamsParts(page);
  expect(writes).toHaveLength(count);
  const lines = [];
  writes.forEach((write, index) => {
    const html = write["text/html"];
    expect(Buffer.byteLength(html)).toBeLessThan(24 * 1024);
    expect(html.startsWith(`<p><b>(Teil ${index + 1}/${count})</b></p>`)).toBeTruthy();
    expect(html).toMatch(/<pre><code>[\s\S]*<\/code><\/pre>$/);
    expect(html).not.toMatch(/class=|style=|<span/);
    lines.push(...html.replace(/^[\s\S]*?<pre><code>|<\/code><\/pre>$/g, "").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&").split("\n"));
  });
  expect(lines.join("\n")).toBe(source);
  const clipboard = await page.evaluate(async () => (await (await navigator.clipboard.read())[0].getType("text/plain")).text());
  expect(clipboard).toContain(`(Teil ${count}/${count})`);

  await page.getByRole("button", { name: "Für Teams kopieren" }).click();
  await expect(buttons.nth(1)).not.toHaveClass(/copied/);
  await page.getByRole("button", { name: "Als Bild kopieren" }).click();
  await expect(page.getByRole("button", { name: /Teil \d+ von \d+ kopieren/ })).toHaveCount(0);
});

test("copy for Teams: a refused or missing clipboard shows an understandable message", async ({ page, request }) => {
  const entry = await api(request, "POST", "/api/entries", { type: "text", title: "Fehler", content: "Inhalt" });
  await page.addInitScript(() => {
    navigator.clipboard.write = () => Promise.reject(new DOMException("Document is not focused.", "NotAllowedError"));
  });
  await page.goto(`/entry/${entry.id}`);
  await page.getByRole("button", { name: "Für Teams kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("hat den Inhalt für Teams nicht angenommen");
  await expect(page.locator("#notice")).toHaveClass(/error/);

  await page.addInitScript(() => { delete window.ClipboardItem; });
  await page.reload();
  await page.getByRole("button", { name: "Für Teams kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("keine formatierte Zwischenablage");
  await expect(page.locator("#image-parts")).toBeHidden();
});

test("list rows show the creation date above the size on the right and have no delete button", async ({ page, request }) => {
  const expires = new Date(Date.now() + 3 * 864e5).toISOString();
  const entry = await api(request, "POST", "/api/entries", { type: "text", title: "Listenzeile-Layout", content: "Inhalt", expires });
  const created = new Date(entry.created).toLocaleString("de-DE", { dateStyle: "medium", timeStyle: "short" });
  const expiresText = new Date(expires).toLocaleString("de-DE", { dateStyle: "medium", timeStyle: "short" });
  await page.goto("/");
  const row = page.locator("#entries .entry-row", { hasText: "Listenzeile-Layout" });
  await expect(row).toHaveCount(1);
  // The list reloads after a 200 ms search debounce and replaces every row; measure only the final rows.
  const reloaded = async action => {
    const stale = await row.elementHandle();
    await action();
    await page.waitForFunction(node => !node.isConnected, stale);
    await stale.dispose();
  };
  await reloaded(() => page.locator("#search").fill("Listenzeile-Layout"));
  await expect(row).toHaveCount(1);
  await expect(row.getByRole("button")).toHaveCount(0);

  const check = async () => {
    const meta = row.locator(".entry-meta");
    await expect(meta).toContainText(`Läuft ab: ${expiresText}`);
    await expect(meta).not.toContainText(created);
    const date = row.locator(".entry-created");
    const size = row.locator(".entry-size");
    await expect(date).toHaveAttribute("title", created);
    await expect(size).toHaveText(/KiB|B$/);
    const [r, d, s] = await Promise.all([row, date, size].map(l => l.boundingBox()));
    expect(s.y).toBeGreaterThan(d.y + d.height - 1);
    expect(Math.abs((d.x + d.width) - (s.x + s.width))).toBeLessThan(1.5);
    expect(r.x + r.width - (s.x + s.width)).toBeLessThan(r.width / 4);
    expect(Math.abs((d.y + s.y + s.height) / 2 - (r.y + r.height / 2))).toBeLessThan(4);
    expect(r.x + r.width).toBeLessThanOrEqual(page.viewportSize().width);
  };
  await check();
  await reloaded(() => page.locator("#sort").selectOption("expires"));
  await expect(row).toHaveCount(1);
  await check();
  await page.setViewportSize({ width: 375, height: 800 });
  await check();
  await expect(row.locator(".entry-title")).toBeVisible();
  await page.locator("#search").fill("");

  // Single entries are deleted from the open note only.
  await page.goto(`/entry/${entry.id}`);
  page.once("dialog", dialog => dialog.accept());
  await page.getByRole("button", { name: "Eintrag löschen" }).click();
  await expect(page).not.toHaveURL(/\/entry\//);
  await expect(page.locator("#entry-count")).toBeVisible();
  await expect(page.locator("#entries .entry-row", { hasText: "Listenzeile-Layout" })).toHaveCount(0);
  expect((await request.get(`/api/entries/${entry.id}`)).status()).toBe(404);
});

test("list rows show a bold relative creation date with the exact date as tooltip and update while open", async ({ page, request }) => {
  const entry = await api(request, "POST", "/api/entries", { type: "text", title: "Relatives-Datum", content: "Inhalt" });
  const exact = new Date(entry.created).toLocaleString("de-DE", { dateStyle: "medium", timeStyle: "short" });
  await page.clock.install();
  await page.goto("/");
  await page.locator("#search").fill("Relatives-Datum");
  const row = page.locator("#entries .entry-row", { hasText: "Relatives-Datum" });
  await expect(row).toHaveCount(1);
  const created = row.locator("time.entry-created");
  await expect(created).toHaveText(/^(gerade eben|vor 1 Minute)$/);
  await expect(created).toHaveAttribute("datetime", entry.created);
  await expect(created).toHaveAttribute("title", exact);
  await expect(created).toHaveAttribute("aria-label", `Erstellt am ${exact}`);
  await expect(created).toHaveCSS("font-weight", "700");
  await expect(row.locator(".entry-size")).not.toHaveCSS("font-weight", "700");
  await expect(row.locator(".entry-meta")).not.toContainText(exact);

  // Steps that can cross midnight accept the calendar-day wording.
  await page.clock.fastForward("05:00");
  await expect(created).toHaveText("vor 5 Minuten");
  await page.clock.fastForward("01:00:00");
  await expect(created).toHaveText(/^(vor 1 Stunde|Gestern, \d{2}:\d{2})$/);
  await page.clock.fastForward(2 * 864e5);
  await expect(created).toHaveText(/^vor [23] Tagen$/);
  await page.clock.fastForward(8 * 864e5);
  await expect(created).toHaveText(/^\d{2}\.\d{2}\.\d{4}$/);
  await expect(created).toHaveAttribute("title", exact);

  // The detail view keeps the absolute date.
  await page.goto(`/entry/${entry.id}`);
  await expect(page.locator("#detail-meta")).toContainText(`Erstellt am ${exact}`);
  await api(request, "DELETE", `/api/entries/${entry.id}`);
});

test("an interrupted upload continues on its own, also when only the answer was lost", async ({ page, request }) => {
  await page.goto("/?neu");
  await page.getByLabel("Titel (optional)").fill("Wackelige Leitung");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("files");
  await page.locator("#new-file-input").setInputFiles([
    { name: "a.txt", mimeType: "text/plain", buffer: Buffer.from("erster Inhalt") },
    { name: "b.txt", mimeType: "text/plain", buffer: Buffer.from("zweiter Inhalt") },
  ]);
  let puts = 0;
  await page.route(/\/files\/[a-f0-9]{32}$/, async route => {
    if (route.request().method() !== "PUT") return route.continue();
    puts++;
    if (puts === 1) return route.abort("connectionreset");
    if (puts === 3) {
      await route.fetch(); // the server commits the chunk, the browser never learns about it
      return route.abort("connectionreset");
    }
    return route.continue();
  });
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#notice")).toContainText("Alle Dateien", { timeout: 15000 });
  expect(puts).toBe(3);
  const entry = await (await request.get(`/api/entries/${page.url().split("/").pop()}`)).json();
  const contents = await Promise.all(entry.files.map(async file => (await request.get(`/api/entries/${entry.id}/files/${file.id}/download`)).text()));
  expect(contents).toEqual(["erster Inhalt", "zweiter Inhalt"]);
});

test("pausing ends the wait for the next attempt at once", async ({ page }) => {
  await page.goto("/?neu");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("files");
  await page.locator("#new-file-input").setInputFiles({ name: "a.txt", mimeType: "text/plain", buffer: Buffer.from("x") });
  await page.route(/\/files\/[a-f0-9]{32}$/, route => route.request().method() === "PUT" ? route.abort("connectionreset") : route.continue());
  await page.getByRole("button", { name: "Speichern" }).click();
  await expect(page.locator("#upload-status")).toContainText("Neuer Versuch in 10 s", { timeout: 10000 });
  await page.locator("#pause-upload").click();
  await expect(page.locator("#notice")).toContainText("pausiert", { timeout: 2000 });
  await expect(page.locator("#detail-files")).toContainText("Upload unvollständig");
});

test("very large source code opens as plain text with a hint", async ({ page, request }) => {
  const content = "if err != nil { return err }\n".repeat(20000);
  const large = await api(request, "POST", "/api/entries", { type: "code", language: "go", title: "Riesig", content });
  await page.goto(`/entry/${large.id}`);
  await expect(page.locator("#plain-hint")).toBeVisible();
  expect(await page.locator("#rendered").evaluate(node => node.textContent.length)).toBe(content.length);
  const small = await api(request, "POST", "/api/entries", { type: "code", language: "go", title: "Klein", content: "package x\n" });
  await page.goto(`/entry/${small.id}`);
  await expect(page.locator("#rendered .chroma")).toBeVisible();
  await expect(page.locator("#plain-hint")).toBeHidden();
});

test("settings offer the backup as a download", async ({ page }) => {
  await page.goto("/einstellungen#sicherung");
  const download = page.waitForEvent("download");
  await page.getByRole("link", { name: "Sicherung herunterladen" }).click();
  expect((await download).suggestedFilename()).toMatch(/^mcp-pastebin-\d{4}-\d{2}-\d{2}-\d{4}\.tar$/);
});
