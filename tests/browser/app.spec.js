import http from "node:http";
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
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Code Byte Test");
  const id = page.url().split("/").pop();
  const raw = await request.get(`/raw/${id}`);
  expect(await raw.body()).toEqual(Buffer.from(source));
  await page.getByRole("button", { name: "Quelltext kopieren" }).click();
  await expect(page.locator("#notice")).toContainText("unverändert kopiert");
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(source);
  await expect(page.locator(".chroma .ln").first()).toBeVisible();
  await request.post("/api/entries", {
    headers: { "X-Transfer-Request": "1" },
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
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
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
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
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
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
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
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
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
    headers: { "X-Transfer-Request": "1" },
    data: { name: "fortsetzen.bin", size: original.length, last_modified: 123 },
  })).json();
  const first = await request.put(`/api/entries/${id}/files/${file.id}`, {
    headers: { "X-Transfer-Request": "1", "Upload-Offset": "0", "Content-Type": "application/octet-stream" },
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

const json = { "X-Transfer-Request": "1" };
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
  await expect(page.locator("#group")).toHaveValue(family);
  await page.getByLabel("Titel (optional)").fill("Tabtest Delta");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("text");
  await pasteIntoEditor(page, "Delta Inhalt");
  await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
  await expect(page.locator("#detail-title")).toHaveText("Tabtest Delta");
  await expect(page.locator("#detail-group")).toHaveValue(family);
  await page.locator("#detail-group").selectOption(work);
  await expect(page.locator("#notice")).toContainText("Gruppe wurde geändert");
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

test("new entry form: language and format share a row below the title, import button sits beside the title", async ({ page }) => {
  await page.goto("/?neu");
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("code");
  const box = async locator => (await locator.boundingBox());
  const title = await box(page.locator("#title"));
  const importButton = await box(page.locator("#import-source"));
  const language = await box(page.locator("#language"));
  const format = await box(page.locator("#type"));
  const group = await box(page.locator("#group"));
  expect(Math.abs(importButton.y - title.y)).toBeLessThan(12);
  expect(importButton.x).toBeGreaterThan(title.x + title.width);
  expect(language.y).toBeGreaterThan(title.y + title.height);
  expect(Math.abs(language.y - format.y)).toBeLessThan(2);
  expect(Math.abs(format.y - group.y)).toBeLessThan(2);
  expect(language.x).toBeLessThan(format.x);
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("rich");
  await expect(page.locator("#import-source")).toBeHidden();
  await expect(page.locator("#language")).toBeHidden();

  await page.setViewportSize({ width: 375, height: 800 });
  await page.getByRole("combobox", { name: "Format", exact: true }).selectOption("code");
  const narrow = await Promise.all(["#title", "#language", "#type", "#group", "#import-source"].map(id => box(page.locator(id))));
  for (const b of narrow) expect(b.x + b.width).toBeLessThanOrEqual(375);
  expect(narrow[2].y).toBeGreaterThan(narrow[1].y);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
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

test("AI setup is easy to find: settings link with text, section navigation and a hint in the new-entry form", async ({ page, request }) => {
  await page.goto("/");
  const link = page.getByRole("link", { name: "Einstellungen" });
  await expect(link).toBeVisible();
  await expect(link).toContainText("Einstellungen");
  await page.getByRole("button", { name: "+ Neuer Eintrag" }).click();
  const hint = page.getByRole("link", { name: "KI einrichten" });
  await expect(hint).toBeVisible();
  await expect(hint).toHaveAttribute("href", "/einstellungen#ki");
  await expect(hint).toHaveAttribute("target", "_blank");
  const popup = page.waitForEvent("popup");
  await hint.click();
  const settings = await popup;
  await expect(settings.getByRole("heading", { name: "KI-Titelvorschläge" })).toBeInViewport();
  await settings.close();

  await api(request, "PUT", "/api/settings/ai", { enabled: true, provider: "openai", endpoint: "http://127.0.0.1:1/v1", model: "m" });
  try {
    await page.goto("/?neu");
    await expect(page.locator("#title")).toBeFocused();
    await expect(hint).toBeHidden();
  } finally {
    await api(request, "PUT", "/api/settings/ai", { enabled: false, provider: "openai", endpoint: "", model: "" });
  }

  await page.goto("/einstellungen");
  const nav = page.getByRole("navigation", { name: "Abschnitte der Einstellungen" });
  await expect(nav.getByRole("link")).toHaveText(["KI", "Gruppen", "Agenten (MCP)"]);
  await nav.getByRole("link", { name: "Agenten (MCP)" }).click();
  await expect(page.getByRole("heading", { name: "Agenten (MCP)" })).toBeInViewport();
  await expect(page).toHaveURL(/#agenten$/);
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
    await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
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
    await page.getByRole("button", { name: "Verschlüsselt speichern" }).click();
    await expect(page.locator("#detail-title")).toHaveText("Wochenplanung Backup");
  } finally {
    await mock.close();
  }
});

test("agent upload limit: default 100 MiB, saved in the settings, capped by the server and resettable", async ({ page, request }) => {
  await page.goto("/einstellungen");
  const field = page.getByLabel("Maximale Dateigröße für Agenten-Uploads (MiB)");
  await expect(page.getByRole("heading", { name: "Agenten (MCP)" })).toBeVisible();
  await expect(field).toHaveValue("100");
  await expect(page.locator("#agent-status")).toContainText("MCP ist ausgeschaltet");
  await expect(page.locator("#agent-max-help")).toContainText("Obergrenze 5.120 MiB");
  await field.fill("250");
  await page.getByRole("button", { name: "Limit speichern" }).click();
  await expect(page.locator("#notice")).toContainText("Limit für Agenten-Uploads: 250 MiB");
  expect((await api(request, "GET", "/api/settings/agent")).max_upload).toBe(250 * 1024 * 1024);
  await page.reload();
  await expect(field).toHaveValue("250");
  // The form refuses values above TRANSFER_MAX_FILE_SIZE; the web upload limit is untouched.
  await field.fill("999999");
  await page.getByRole("button", { name: "Limit speichern" }).click();
  expect(await field.evaluate(input => input.validity.rangeOverflow)).toBe(true);
  expect((await api(request, "GET", "/api/settings/agent")).max_upload).toBe(250 * 1024 * 1024);
  expect((await request.fetch("/api/settings/agent", { method: "PUT", headers: json, data: { max_upload: 6 * 1024 ** 3 } })).status()).toBe(400);
  await field.fill("5120");
  await page.getByRole("button", { name: "Limit speichern" }).click();
  await expect(page.locator("#notice")).toContainText("Limit für Agenten-Uploads: 5.120 MiB");
  expect((await api(request, "GET", "/api/config")).max_file_size).toBe(5 * 1024 ** 3);
  await page.getByRole("button", { name: "Auf Standard zurücksetzen" }).click();
  await expect(field).toHaveValue("100");
  expect((await api(request, "GET", "/api/settings/agent")).max_upload).toBe(100 * 1024 * 1024);
});

test("footer shows the build version", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("footer")).toContainText(/transfer (v\d+\.\d+\.\d+|dev|latest)/);
});
