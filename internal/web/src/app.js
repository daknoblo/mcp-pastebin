import DOMPurify from "dompurify";
import { availableLanguages, createEditor } from "./editor.js";
import { MIN_TYPED_LENGTH, significantlyChanged, snippet } from "./title-model.js";

const $ = id => document.getElementById(id);
const typeNames = { code: "Quellcode", markdown: "Markdown", rich: "Text mit Formatierung", text: "Reiner Text", files: "Dateien" };
const typeIcons = { code: "</>", markdown: "M↓", rich: "Aa", text: "Tx", files: "↗" };
const selected = new Set();
let config, currentEntry = null, queued = [], uploading = false, activeXHR = null, paused = false, listGeneration = 0;
let groups = [], titleOwner = "none", titleTimer = 0, titleGeneration = 0, titleAbort = null, lastTitleContent = "";
const editor = createEditor($("editor"), $("language-hint"), {
  onChange: () => scheduleTitle("typing"),
  onPaste: () => scheduleTitle("paste"),
});

function notice(text, error = false) {
  $("notice").textContent = text;
  $("notice").classList.toggle("error", error);
  $("notice").hidden = !text;
}
function handleError(error) {
  notice(error.message || "Ein unerwarteter Fehler ist aufgetreten.", true);
}
function task(fn) {
  const invoke = async event => fn(event);
  return event => invoke(event).catch(handleError);
}
function bytes(n) {
  if (!n) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  const p = Math.min(Math.floor(Math.log(n) / Math.log(1024)), units.length - 1);
  return `${new Intl.NumberFormat("de-DE", { maximumFractionDigits: p ? 1 : 0 }).format(n / 1024 ** p)} ${units[p]}`;
}
function date(value) {
  return new Date(value).toLocaleString("de-DE", { dateStyle: "medium", timeStyle: "short" });
}
function element(tag, className = "", text = "") {
  const node = document.createElement(tag);
  node.className = className;
  node.textContent = text;
  return node;
}
async function api(path, options = {}) {
  const headers = { "X-Transfer-Request": "1", ...options.headers };
  if (options.body && typeof options.body !== "string") {
    options.body = JSON.stringify(options.body);
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch(path, { ...options, headers, cache: "no-store" });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(body?.error || `Anfrage fehlgeschlagen (HTTP ${response.status}).`);
  }
  return response.status === 204 ? null : response.json();
}
function show(view) {
  for (const name of ["list", "new", "detail", "settings"]) $(`${name}-view`).hidden = name !== view;
  if (view === "settings") $("nav-settings").setAttribute("aria-current", "page");
  else $("nav-settings").removeAttribute("aria-current");
}
// The active tab lives in the URL: "?gruppe=<id>" or "?gruppe=ohne".
function currentGroup() {
  return new URLSearchParams(location.search).get("gruppe") || "";
}
function groupURL(group, creating = false) {
  const parts = creating ? ["neu"] : [];
  if (group) parts.push(`gruppe=${encodeURIComponent(group)}`);
  return parts.length ? `/?${parts.join("&")}` : "/";
}
function newEntry() {
  if (uploading) throw new Error("Bitte den laufenden Upload zuerst pausieren.");
  const group = currentGroup();
  history.pushState({}, "", groupURL(group === "ohne" ? "" : group, true));
  notice("");
  return openNew();
}
async function openNew() {
  show("new");
  await refreshGroups();
  fillGroupSelect($("group"), currentGroup(), "Ohne Gruppe");
  $("title").focus();
  // A missing AI setup is pointed out next to "Neu erzeugen"; a failing lookup stays silent.
  api("/api/settings/ai").then(ai => { $("ai-setup").hidden = ai.ready; }).catch(() => {});
}
async function route() {
  const params = new URLSearchParams(location.search);
  if (location.pathname.startsWith("/entry/")) {
    await loadEntry(location.pathname.split("/")[2]);
  } else if (location.pathname === "/einstellungen") {
    await loadSettings();
  } else if (params.has("neu")) {
    await openNew();
  } else {
    show("list");
    await loadList();
  }
}

async function refreshGroups() {
  const data = await api("/api/groups");
  groups = data.groups;
  return data;
}
// Fills a group <select>; a stored group that no longer exists falls back to "Ohne Gruppe".
function fillGroupSelect(select, selectedID, noneLabel, extra = []) {
  select.replaceChildren(...extra);
  const none = element("option", "", noneLabel);
  none.value = "";
  select.append(none);
  for (const group of groups) {
    const option = element("option", "", group.name);
    option.value = group.id;
    select.append(option);
  }
  select.value = groups.some(g => g.id === selectedID) ? selectedID : "";
}

function updateSelected() {
  $("delete-selected").disabled = selected.size === 0;
  $("delete-selected").textContent = selected.size ? `${selected.size} ausgewählte löschen` : "Auswahl löschen";
  fillGroupSelect($("move-group"), "", "Ohne Gruppe", [Object.assign(element("option", "", "In Gruppe verschieben …"), { value: "-" })]);
  $("move-group").value = "-";
  $("move-group").disabled = selected.size === 0 || groups.length === 0;
  const inputs = [...$("entries").querySelectorAll('input[type="checkbox"]')];
  $("select-all").checked = inputs.length > 0 && inputs.every(i => i.checked);
  $("select-all").indeterminate = inputs.some(i => i.checked) && !inputs.every(i => i.checked);
}
async function loadList() {
  const generation = ++listGeneration;
  const group = currentGroup();
  const query = new URLSearchParams({ q: $("search").value, sort: $("sort").value, order: $("order").value, group: group === "ohne" ? "none" : group });
  const data = await api(`/api/entries?${query}`);
  if (generation !== listGeneration) return;
  groups = data.groups;
  const known = group === "" || (group === "ohne" ? groups.length > 0 : groups.some(g => g.id === group));
  if (!known) {
    // Deleted group or stale link: fall back to "Alle".
    history.replaceState({}, "", "/");
    return loadList();
  }
  renderTabs(data, group);
  selected.clear();
  $("entries").replaceChildren();
  $("disk-usage").textContent = bytes(data.disk_usage);
  $("entry-count").textContent = `${data.entries.length} ${data.entries.length === 1 ? "Eintrag" : "Einträge"}`;
  $("empty").hidden = data.entries.length > 0;
  for (const entry of data.entries) {
    const row = element("article", "entry-row card");
    const check = document.createElement("input");
    check.type = "checkbox";
    check.setAttribute("aria-label", `${entry.title || "Ohne Titel"} auswählen`);
    check.addEventListener("change", () => { check.checked ? selected.add(entry.id) : selected.delete(entry.id); updateSelected(); });
    const info = element("div", "entry-info");
    const link = element("a", "entry-title", entry.title || entry.files[0]?.name || "Ohne Titel");
    link.href = `/entry/${entry.id}`;
    const pending = entry.files.filter(f => !f.complete).length;
    const groupName = !group && entry.group_id ? groups.find(g => g.id === entry.group_id)?.name : "";
    info.append(link, element("div", "entry-meta", `${typeNames[entry.type]}${groupName ? ` · Gruppe: ${groupName}` : ""} · ${date(entry.created)} · ${entry.expires ? `Läuft ab: ${date(entry.expires)}` : "Kein Ablaufdatum"}${pending ? ` · ${pending} Upload(s) unvollständig` : ""}`));
    const remove = element("button", "delete secondary danger", "Löschen");
    remove.type = "button";
    remove.addEventListener("click", task(async () => {
      if (!confirm("Diesen Eintrag einschließlich aller Dateien unwiderruflich löschen?")) return;
      await api(`/api/entries/${entry.id}`, { method: "DELETE" });
      await loadList();
    }));
    row.append(check, element("div", "type-icon", typeIcons[entry.type]), info, element("span", "entry-size", bytes(entry.size)), remove);
    $("entries").append(row);
  }
  updateSelected();
}

function renderTabs(data, active) {
  const tabs = $("group-tabs");
  // The "+" control stays in place (and keeps focus while typing); only the links are replaced.
  tabs.querySelectorAll("a.tab").forEach(tab => tab.remove());
  const defs = [{ key: "", label: "Alle", count: data.total }, ...data.groups.map(g => ({ key: g.id, label: g.name, count: g.count }))];
  if (data.ungrouped > 0 || active === "ohne") defs.push({ key: "ohne", label: "Ohne Gruppe", count: data.ungrouped });
  for (const def of defs) {
    const tab = element("a", "tab", def.label);
    tab.href = groupURL(def.key);
    tab.append(element("span", "tab-count", String(def.count)));
    if (def.key === active) tab.setAttribute("aria-current", "true");
    tab.addEventListener("click", event => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.button) return;
      event.preventDefault();
      if (def.key === currentGroup()) return;
      history.pushState({}, "", groupURL(def.key));
      loadList().catch(handleError);
    });
    $("group-add").before(tab);
  }
}

function groupAddMessage(text) {
  $("group-add-msg").textContent = text;
  $("group-add-msg").hidden = !text;
}
function openGroupAdd() {
  groupAddMessage("");
  $("group-add-open").hidden = true;
  $("group-add-form").hidden = false;
  $("group-add-input").focus();
  $("group-add").scrollIntoView({ block: "nearest", inline: "nearest" });
}
function closeGroupAdd(focusButton = false) {
  $("group-add-input").value = "";
  $("group-add-input").readOnly = false;
  $("group-add-form").hidden = true;
  $("group-add-open").hidden = false;
  groupAddMessage("");
  if (focusButton) $("group-add-open").focus();
}
let groupAddBusy = false;
// Creates the group in place: the tab bar is refreshed without leaving the overview,
// so search, sorting and the active tab stay as they are.
async function submitGroupAdd() {
  if (groupAddBusy) return;
  const input = $("group-add-input");
  const name = input.value.trim().replace(/\s+/g, " ");
  if (!name) return groupAddMessage("Bitte einen Namen eingeben.");
  if (groups.some(g => g.name.toLowerCase() === name.toLowerCase())) return groupAddMessage(`Die Gruppe „${name}“ gibt es schon.`);
  groupAddBusy = true;
  input.readOnly = true;
  try {
    const created = await api("/api/groups", { method: "POST", body: { name } });
    closeGroupAdd(true);
    notice(`Gruppe „${created.name}“ wurde angelegt.`);
    await loadList();
  } catch (error) {
    input.readOnly = false;
    groupAddMessage(error.message.replace(/^ungültige Eingabe: /, ""));
    input.focus();
  } finally {
    groupAddBusy = false;
  }
}

function setFormat() {
  const type = $("type").value;
  $("source-panel").hidden = type === "rich" || type === "files";
  $("rich-panel").hidden = type !== "rich";
  $("language-field").hidden = type !== "code";
  $("import-source").hidden = type === "rich" || type === "files";
  return editor.setLanguage(type === "markdown" ? "Markdown" : type === "code" ? $("language").value : "");
}
function validateFiles(files) {
  for (const file of files) {
    if (file.size > config.max_file_size) throw new Error(`„${file.name}“ ist zu groß. Maximal ${bytes(config.max_file_size)} pro Datei.`);
  }
  if (files.length > 100) throw new Error("Maximal 100 Dateien pro Eintrag.");
}
function queueFiles(files) {
  validateFiles([...queued, ...files]);
  queued.push(...files);
  renderQueue();
}
function renderQueue() {
  $("queued-files").replaceChildren();
  queued.forEach((file, i) => {
    const row = element("div", "file-row");
    const info = element("div", "file-info");
    info.append(element("div", "file-name", file.name), element("div", "file-state", bytes(file.size)));
    const remove = element("button", "secondary", "Entfernen");
    remove.type = "button";
    remove.addEventListener("click", () => { queued.splice(i, 1); renderQueue(); });
    row.append(info, remove);
    $("queued-files").append(row);
  });
}
function bindDropzone(id, inputID, receive) {
  const zone = $(id), input = $(inputID);
  input.addEventListener("change", task(async () => {
    const files = [...input.files];
    input.value = "";
    await receive(files);
  }));
  for (const event of ["dragenter", "dragover"]) zone.addEventListener(event, e => { e.preventDefault(); zone.classList.add("drag-over"); });
  for (const event of ["dragleave", "drop"]) zone.addEventListener(event, e => { e.preventDefault(); zone.classList.remove("drag-over"); });
  zone.addEventListener("drop", task(async e => { await receive([...e.dataTransfer.files]); }));
}

async function saveEntry(event) {
  event.preventDefault();
  $("save").disabled = true;
  notice("");
  try {
    validateFiles(queued);
    const kind = $("type").value;
    const content = kind === "rich" ? $("rich-editor").innerHTML : kind === "files" ? "" : editor.getText();
    if (new TextEncoder().encode(content).length > config.max_content) throw new Error("Textinhalt darf maximal 10 MiB groß sein.");
    abortTitle();
    const entry = await api("/api/entries", {
      method: "POST",
      body: { title: $("title").value, type: kind, content, language: kind === "code" ? $("language").value : "", group_id: $("group").value, expires: $("expires").value ? new Date($("expires").value).toISOString() : null },
    });
    history.pushState({}, "", `/entry/${entry.id}`);
    const files = queued;
    queued = [];
    $("create-form").reset();
    resetTitle();
    $("rich-editor").replaceChildren();
    await editor.setText("");
    await setFormat();
    renderQueue();
    await loadEntry(entry.id);
    if (files.length) await uploadFiles(files);
    else notice("Eintrag wurde verschlüsselt gespeichert.");
  } finally {
    $("save").disabled = false;
  }
}

async function loadEntry(id) {
  const [entry] = await Promise.all([api(`/api/entries/${encodeURIComponent(id)}`), refreshGroups()]);
  currentEntry = entry;
  show("detail");
  fillGroupSelect($("detail-group"), entry.group_id, "Ohne Gruppe");
  $("detail-title").textContent = entry.title || "Ohne Titel";
  $("detail-type").textContent = typeNames[entry.type];
  $("detail-meta").textContent = `Erstellt am ${date(entry.created)} · ${entry.expires ? `Läuft ab: ${date(entry.expires)}` : "Wird nie automatisch gelöscht"}`;
  $("detail-content").hidden = entry.type === "files" && !entry.content;
  $("rendered").className = `rendered ${entry.type === "text" ? "plain" : entry.type}`;
  if (entry.type === "text") $("rendered").textContent = entry.content;
  else $("rendered").innerHTML = DOMPurify.sanitize(entry.html);
  $("copy-source").hidden = !["code", "markdown", "text"].includes(entry.type);
  $("copy-source").textContent = entry.type === "text" ? "Text kopieren" : "Quelltext kopieren";
  $("copy-formatted").hidden = !["markdown", "rich"].includes(entry.type);
  $("copy-plain").hidden = entry.type !== "rich";
  $("source-details").hidden = entry.type !== "markdown";
  $("source-preview").textContent = entry.content;
  $("raw-link").href = `/raw/${entry.id}`;
  $("download-link").href = `/download/${entry.id}`;
  $("detail-files").replaceChildren();
  if (!entry.files.length) $("detail-files").append(element("p", "muted", "Noch keine Dateien angehängt."));
  for (const file of entry.files) {
    const row = element("div", "file-row");
    const info = element("div", "file-info");
    info.append(element("div", "file-name", file.name), element("div", "file-state", file.complete ? bytes(file.size) : `${bytes(file.offset)} von ${bytes(file.size)} · Upload unvollständig`));
    if (file.complete) {
      const link = element("a", "button secondary", "Herunterladen");
      link.href = `/api/entries/${entry.id}/files/${file.id}/download`;
      link.download = file.name;
      row.append(info, link);
    } else {
      const resume = element("button", "secondary", "Fortsetzen");
      resume.type = "button";
      resume.addEventListener("click", () => $("detail-file-input").click());
      row.append(info, resume);
    }
    const remove = element("button", "secondary danger", "Entfernen");
    remove.type = "button";
    remove.addEventListener("click", task(async () => {
      if (uploading) throw new Error("Bitte den Upload zuerst pausieren.");
      if (!confirm(`„${file.name}“ unwiderruflich entfernen?`)) return;
      await api(`/api/entries/${entry.id}/files/${file.id}`, { method: "DELETE" });
      await loadEntry(entry.id);
    }));
    row.append(remove);
    $("detail-files").append(row);
  }
}

function sendChunk(entryID, file, blob) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    activeXHR = xhr;
    xhr.open("PUT", `/api/entries/${entryID}/files/${file.id}`);
    xhr.setRequestHeader("X-Transfer-Request", "1");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.setRequestHeader("Upload-Offset", String(file.offset));
    xhr.upload.onprogress = event => {
      const done = file.offset + event.loaded;
      const percent = file.size ? Math.min(100, done / file.size * 100) : 100;
      $("upload-progress").value = percent;
      $("upload-status").textContent = `${bytes(done)} von ${bytes(file.size)} · ${percent.toFixed(1).replace(".", ",")} %`;
    };
    xhr.onerror = () => reject(new Error("Verbindung unterbrochen. Originaldatei erneut auswählen, um den Upload fortzusetzen."));
    xhr.onabort = () => reject(new Error("Upload pausiert. Bereits bestätigte Chunks bleiben gespeichert; Originaldatei zum Fortsetzen erneut auswählen."));
    xhr.onload = () => {
      let data;
      try { data = JSON.parse(xhr.responseText); } catch { reject(new Error(`Ungültige Upload-Antwort (HTTP ${xhr.status}).`)); return; }
      if (xhr.status < 200 || xhr.status >= 300) reject(new Error(data.error || `Upload fehlgeschlagen (HTTP ${xhr.status}).`));
      else resolve(data);
    };
    xhr.send(blob);
  });
}

async function uploadFiles(files) {
  if (uploading) throw new Error("Es läuft bereits ein Upload.");
  if (!files.length) return;
  validateFiles(files);
  const entryID = currentEntry.id;
  uploading = true;
  paused = false;
  $("upload-panel").hidden = false;
  $("delete-entry").disabled = true;
  notice("");
  let uploadError;
  try {
    for (const original of files) {
      if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
      const latest = await api(`/api/entries/${entryID}`);
      let file = latest.files.find(f => !f.complete && f.name === original.name && f.size === original.size && f.last_modified === original.lastModified);
      if (!file) file = await api(`/api/entries/${entryID}/files`, { method: "POST", body: { name: original.name, size: original.size, last_modified: original.lastModified } });
      $("upload-title").textContent = original.name;
      while (file.offset < file.size) {
        if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
        file = await sendChunk(entryID, file, original.slice(file.offset, Math.min(file.size, file.offset + config.chunk_size)));
      }
      if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
      await api(`/api/entries/${entryID}/files/${file.id}/complete`, { method: "POST" });
    }
  } catch (error) {
    uploadError = error;
  } finally {
    activeXHR = null;
    uploading = false;
    $("upload-panel").hidden = true;
    $("delete-entry").disabled = false;
  }
  try { await loadEntry(entryID); } catch (error) {
    if (!uploadError) throw error;
    uploadError.message += ` Status konnte nicht geladen werden: ${error.message}`;
  }
  if (uploadError) throw uploadError;
  notice("Alle Dateien wurden verschlüsselt gespeichert.");
}

async function copySource() {
  if (!navigator.clipboard) throw new Error("Die Zwischenablage benötigt HTTPS oder localhost.");
  await navigator.clipboard.writeText(currentEntry.content);
  notice("Quelltext wurde unverändert kopiert.");
}
async function copyFormatted() {
  if (!navigator.clipboard?.write || !window.ClipboardItem) throw new Error("Dieser Browser unterstützt keine formatierte Zwischenablage. Bitte HTTPS und einen aktuellen Browser verwenden.");
  const html = DOMPurify.sanitize(currentEntry.html);
  const plain = $("rendered").innerText;
  await navigator.clipboard.write([new ClipboardItem({
    "text/html": new Blob([html], { type: "text/html" }),
    "text/plain": new Blob([plain], { type: "text/plain" }),
  })]);
  notice("Formatierter Inhalt und Klartext wurden kopiert.");
}

function titleContent() {
  const kind = $("type").value;
  if (kind === "files") return "";
  return kind === "rich" ? $("rich-editor").innerText : editor.getText();
}
function setTitleStatus(text) {
  $("title-status").textContent = text;
}
function abortTitle() {
  clearTimeout(titleTimer);
  titleGeneration++;
  titleAbort?.abort();
  titleAbort = null;
  setTitleStatus("");
}
function resetTitle() {
  abortTitle();
  titleOwner = "none";
  lastTitleContent = "";
}
// mode: "paste" (immediately), "typing" (debounced, only after a substantial
// change) or "manual" (the regenerate button). A title typed by the user is
// only ever replaced by "manual".
function scheduleTitle(mode) {
  clearTimeout(titleTimer);
  if (titleOwner === "user") return;
  titleTimer = setTimeout(() => requestTitle(mode).catch(() => setTitleStatus("")), mode === "typing" ? 1500 : 0);
}
async function requestTitle(mode) {
  const content = titleContent();
  if (mode === "manual" && !content.trim()) {
    setTitleStatus("Kein Inhalt für einen Titel vorhanden.");
    return;
  }
  if (mode !== "manual") {
    if (titleOwner === "user" || !content.trim()) return;
    if (mode === "typing" && (content.trim().length < MIN_TYPED_LENGTH || (titleOwner === "generated" && !significantlyChanged(lastTitleContent, content)))) return;
  }
  titleAbort?.abort();
  const controller = titleAbort = new AbortController();
  const generation = ++titleGeneration;
  const timeout = setTimeout(() => controller.abort(), 15000);
  setTitleStatus("Titel wird erzeugt …");
  $("title-regenerate").disabled = true;
  try {
    const result = await api("/api/title", { method: "POST", body: { content: snippet(content) }, signal: controller.signal });
    if (generation !== titleGeneration) return;
    if (result.title && (mode === "manual" || titleOwner !== "user")) {
      $("title").value = result.title;
      titleOwner = "generated";
      lastTitleContent = content;
      setTitleStatus(result.source === "ai" ? "Titel per KI vorgeschlagen – du kannst ihn ändern." : "Titel aus dem Inhalt abgeleitet – du kannst ihn ändern.");
    } else setTitleStatus("");
  } catch {
    // An unavailable endpoint must never block writing or saving.
    if (generation === titleGeneration) setTitleStatus("");
  } finally {
    clearTimeout(timeout);
    if (generation === titleGeneration) $("title-regenerate").disabled = false;
  }
}

async function moveEntries(ids, group) {
  const result = await api("/api/entries/move", { method: "POST", body: { ids, group_id: group } });
  notice(`${result.moved} ${result.moved === 1 ? "Eintrag" : "Einträge"} verschoben.`);
}

const providerHints = {
  openai: { endpoint: "https://api.openai.com/v1", help: "Basis-URL einer OpenAI-kompatiblen API (…/v1); Transfer ergänzt /chat/completions.", model: "z. B. gpt-4o-mini" },
  azure: { endpoint: "https://NAME.openai.azure.com", help: "Ressourcen-URL deiner Azure-OpenAI-Ressource.", model: "Name des Deployments" },
  foundry: { endpoint: "https://NAME.services.ai.azure.com/openai/v1", help: "Foundry-Ressource, z. B. …/openai/v1.", model: "Name des Deployments" },
};
function applyProvider() {
  const hint = providerHints[$("ai-provider").value];
  $("ai-endpoint").placeholder = hint.endpoint;
  $("ai-endpoint-help").textContent = hint.help;
  $("ai-model").placeholder = hint.model;
  $("ai-version-label").hidden = $("ai-provider").value !== "azure";
}
let aiMode = "manual";
function renderAI(ai) {
  aiMode = ai.mode;
  $("ai-enabled").checked = ai.enabled;
  $("ai-manual").hidden = ai.mode === "foundry";
  $("ai-foundry").hidden = ai.mode !== "foundry";
  if (ai.mode === "foundry") return renderFoundry(ai.foundry);
  $("ai-test").disabled = false;
  $("ai-provider").value = ai.provider;
  $("ai-endpoint").value = ai.endpoint;
  $("ai-model").value = ai.model;
  $("ai-version").value = ai.api_version;
  $("ai-key").value = "";
  $("ai-key").placeholder = ai.key_set ? "••••••••" : "";
  $("ai-key-help").textContent = ai.key_set ? "Ein API-Key ist gespeichert (verschlüsselt). Leer lassen, um ihn zu behalten, oder einen neuen Key eingeben." : "Kein API-Key gespeichert. Der Key wird verschlüsselt abgelegt und nie wieder angezeigt.";
  $("ai-remove-key").hidden = !ai.key_set;
  applyProvider();
}
function renderFoundry(foundry) {
  $("ai-remove-key").hidden = true;
  $("foundry-resource").value = foundry.resource_id;
  $("foundry-error").textContent = foundry.error || "";
  $("foundry-error").hidden = !foundry.error;
  $("foundry-refresh").disabled = $("ai-test").disabled = Boolean(foundry.error);
  renderFoundryOptions(foundry, foundry.deployment);
}
// Rebuilds endpoint and deployment choice; "keep" is the deployment to select (if it exists).
function renderFoundryOptions(foundry, keep) {
  $("foundry-endpoint").value = foundry.endpoint;
  $("foundry-endpoint").placeholder = "Wird mit „Deployments aktualisieren“ aus Azure ermittelt";
  $("foundry-endpoint-help").textContent = foundry.endpoint_pinned
    ? "Über die Umgebungsvariable AZURE_ENDPOINT festgelegt und hier nicht änderbar."
    : "Aus den Metadaten der Azure-Ressource ermittelt (nur lesend). Mit AZURE_ENDPOINT lässt er sich festlegen.";
  const select = $("foundry-deployment");
  select.replaceChildren(Object.assign(element("option", "", "– Deployment wählen –"), { value: "" }));
  const known = new Set();
  for (const deployment of foundry.deployments) {
    known.add(deployment.name);
    const label = deployment.usable ? deployment.name : `${deployment.name} (nicht geeignet: ${deployment.reason})`;
    const option = Object.assign(element("option", "", label), { value: deployment.name, disabled: !deployment.usable });
    select.append(option);
  }
  if (keep && !known.has(keep)) select.append(Object.assign(element("option", "", `${keep} (gespeichert, noch nicht bestätigt)`), { value: keep }));
  select.value = keep || "";
  $("foundry-deployment-help").textContent = foundry.refreshed_at
    ? `Zuletzt ermittelt: ${date(foundry.refreshed_at)}. Benötigt die Rolle „Reader“ auf der Ressource.`
    : "Noch nicht ermittelt. „Deployments aktualisieren“ lädt die Liste aus Azure (Rolle „Reader“ auf der Ressource).";
}
async function refreshDeployments() {
  const keep = $("foundry-deployment").value;
  $("ai-result").textContent = "Deployments werden ermittelt …";
  $("foundry-refresh").disabled = true;
  try {
    const result = await api("/api/settings/ai/deployments", { method: "POST" });
    $("ai-result").textContent = result.message;
    if (result.ai.foundry) renderFoundryOptions(result.ai.foundry, keep);
  } finally {
    $("foundry-refresh").disabled = false;
  }
}
function aiBody(extra = {}) {
  if (aiMode === "foundry") return { enabled: $("ai-enabled").checked, deployment: $("foundry-deployment").value };
  return {
    enabled: $("ai-enabled").checked, provider: $("ai-provider").value, endpoint: $("ai-endpoint").value,
    model: $("ai-model").value, api_version: $("ai-version").value, api_key: $("ai-key").value, ...extra,
  };
}
function renderGroupList(data) {
  const list = $("group-list");
  list.replaceChildren();
  if (!data.groups.length) list.append(element("p", "muted", "Noch keine Gruppen."));
  for (const group of data.groups) {
    const row = element("form", "group-row");
    const name = document.createElement("input");
    name.value = group.name;
    name.maxLength = 60;
    name.setAttribute("aria-label", `Name der Gruppe ${group.name}`);
    const rename = element("button", "secondary", "Umbenennen");
    rename.type = "submit";
    const remove = element("button", "secondary danger", "Löschen");
    remove.type = "button";
    row.append(name, element("span", "muted", `${group.count} ${group.count === 1 ? "Eintrag" : "Einträge"}`), rename, remove);
    row.addEventListener("submit", task(async event => {
      event.preventDefault();
      if (name.value.trim() === group.name) return;
      await api(`/api/groups/${group.id}`, { method: "PATCH", body: { name: name.value } });
      notice("Gruppe wurde umbenannt.");
      await loadSettings();
    }));
    remove.addEventListener("click", task(async () => {
      const text = group.count
        ? `Gruppe „${group.name}“ löschen? Die ${group.count} ${group.count === 1 ? "Eintrag bleibt" : "Einträge bleiben"} erhalten und landen in „Ohne Gruppe“.`
        : `Leere Gruppe „${group.name}“ löschen?`;
      if (!confirm(text)) return;
      const result = await api(`/api/groups/${group.id}`, { method: "DELETE" });
      notice(`Gruppe „${group.name}“ wurde gelöscht. ${result.moved} ${result.moved === 1 ? "Eintrag wurde" : "Einträge wurden"} nach „Ohne Gruppe“ verschoben.`);
      await loadSettings();
    }));
    list.append(row);
  }
}
const MIB = 1024 * 1024;
const mibText = bytes => (bytes / MIB).toLocaleString("de-DE", { maximumFractionDigits: 2 });
let agentSettings = null;
function renderAgent(agent) {
  agentSettings = agent;
  $("agent-max").value = String(agent.max_upload / MIB);
  $("agent-max").max = String(agent.limit / MIB);
  $("agent-max-help").textContent = `Standard ${mibText(agent.default_max_upload)} MiB, Obergrenze ${mibText(agent.limit)} MiB (TRANSFER_MAX_FILE_SIZE). Uploads laufen in ${mibText(agent.chunk_size)}-MiB-Chunks.`;
  $("agent-status").textContent = agent.mcp_enabled
    ? `MCP ist aktiv.${agent.public_url_set ? "" : " Es fehlt TRANSFER_PUBLIC_URL; ohne sie kann prepare_upload keinen Befehl liefern."}`
    : "MCP ist ausgeschaltet (TRANSFER_MCP_TOKEN nicht gesetzt). Das Limit wird trotzdem gespeichert.";
}
async function saveAgentLimit(bytes) {
  renderAgent(await api("/api/settings/agent", { method: "PUT", body: { max_upload: bytes } }));
  notice(`Limit für Agenten-Uploads: ${mibText(agentSettings.max_upload)} MiB.`);
}
async function loadSettings() {
  show("settings");
  const [data, ai, agent] = await Promise.all([refreshGroups(), api("/api/settings/ai"), api("/api/settings/agent")]);
  renderGroupList(data);
  renderAI(ai);
  renderAgent(agent);
  $("ai-result").textContent = "";
  const section = location.hash.slice(1);
  if (["ki", "gruppen", "agenten"].includes(section)) $(section).scrollIntoView();
  // The first visit in Foundry mode reads the deployments from Azure on its own.
  if (ai.mode === "foundry" && !ai.foundry.error && !ai.foundry.refreshed_at) await refreshDeployments().catch(handleError);
}

async function start() {
  config = await api("/api/config");
  document.querySelectorAll(".file-limit").forEach(n => { n.textContent = `Bis ${bytes(config.max_file_size)} pro Datei · verschlüsselte 50-MiB-Chunks`; });
  for (const desc of [...availableLanguages].sort((a, b) => a.name.localeCompare(b.name, "de"))) {
    const option = element("option", "", desc.name);
    option.value = desc.name;
    $("language").append(option);
  }
  $("nav-new").addEventListener("click", task(newEntry));
  $("empty-new").addEventListener("click", task(newEntry));
  $("create-form").addEventListener("submit", task(saveEntry));
  $("type").addEventListener("change", task(setFormat));
  $("language").addEventListener("change", task(() => editor.setLanguage($("language").value)));
  editor.view.contentDOM.addEventListener("blur", task(() => $("type").value === "code" ? editor.setLanguage($("language").value) : null));
  $("title").addEventListener("input", () => { abortTitle(); titleOwner = "user"; });
  $("title-regenerate").addEventListener("click", () => { clearTimeout(titleTimer); requestTitle("manual").catch(() => setTitleStatus("")); });
  $("import-source").addEventListener("click", () => $("source-file").click());
  $("source-file").addEventListener("change", task(async () => {
    const file = $("source-file").files[0];
    $("source-file").value = "";
    if (!file) return;
    if (file.size > config.max_content) throw new Error("Textdatei darf maximal 10 MiB groß sein.");
    const source = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(await file.arrayBuffer());
    await editor.setText(source, file.name);
    notice("Textdatei wurde ohne Änderungen eingelesen.");
    scheduleTitle("paste");
  }));
  $("rich-toolbar").addEventListener("mousedown", event => {
    const button = event.target.closest("button[data-command]");
    if (!button) return;
    event.preventDefault();
    $("rich-editor").focus();
    document.execCommand(button.dataset.command, false, button.dataset.value || null);
  });
  $("rich-editor").addEventListener("paste", event => {
    event.preventDefault();
    const html = event.clipboardData.getData("text/html");
    if (html) {
      const safe = DOMPurify.sanitize(html, { FORBID_TAGS: ["style", "img", "video", "audio", "iframe", "object", "form", "input", "svg", "math"], FORBID_ATTR: ["style", "class", "id"] });
      document.execCommand("insertHTML", false, safe);
    } else document.execCommand("insertText", false, event.clipboardData.getData("text/plain"));
    scheduleTitle("paste");
  });
  $("rich-editor").addEventListener("input", () => scheduleTitle("typing"));
  $("rich-editor").addEventListener("drop", event => event.preventDefault());
  bindDropzone("new-dropzone", "new-file-input", queueFiles);
  bindDropzone("detail-dropzone", "detail-file-input", uploadFiles);
  let debounce;
  $("search").addEventListener("input", () => { clearTimeout(debounce); debounce = setTimeout(() => loadList().catch(handleError), 200); });
  $("sort").addEventListener("change", task(loadList));
  $("order").addEventListener("change", task(loadList));
  $("select-all").addEventListener("change", () => {
    const checked = $("select-all").checked;
    $("entries").querySelectorAll('input[type="checkbox"]').forEach(input => { input.checked = checked; input.dispatchEvent(new Event("change")); });
    updateSelected();
  });
  $("move-group").addEventListener("change", task(async () => {
    const target = $("move-group").value;
    if (target === "-" || !selected.size) return;
    await moveEntries([...selected], target);
    await loadList();
  }));
  $("detail-group").addEventListener("change", task(async () => {
    const updated = await api(`/api/entries/${currentEntry.id}`, { method: "PATCH", body: { group_id: $("detail-group").value } });
    currentEntry.group_id = updated.group_id;
    notice("Gruppe wurde geändert.");
  }));
  $("group-add-open").addEventListener("click", openGroupAdd);
  $("group-add-form").addEventListener("submit", task(async event => {
    event.preventDefault();
    await submitGroupAdd();
  }));
  $("group-add-input").addEventListener("keydown", event => {
    if (event.key === "Escape") { event.preventDefault(); closeGroupAdd(true); }
  });
  $("group-add-input").addEventListener("input", () => groupAddMessage(""));
  // Leaving the field empty cancels; typed text is kept so a tap elsewhere never loses it.
  $("group-add-input").addEventListener("blur", () => {
    if (!groupAddBusy && !$("group-add-input").value.trim()) closeGroupAdd();
  });
  $("group-form").addEventListener("submit", task(async event => {
    event.preventDefault();
    await api("/api/groups", { method: "POST", body: { name: $("group-name").value } });
    $("group-name").value = "";
    notice("Gruppe wurde angelegt.");
    await loadSettings();
  }));
  $("agent-form").addEventListener("submit", task(async event => {
    event.preventDefault();
    const mib = Number($("agent-max").value);
    if (!Number.isFinite(mib) || mib <= 0) throw new Error("Bitte eine Größe in MiB größer als 0 angeben.");
    await saveAgentLimit(Math.min(Math.floor(mib * MIB), agentSettings.limit));
  }));
  $("agent-reset").addEventListener("click", task(() => saveAgentLimit(agentSettings.default_max_upload)));
  $("ai-provider").addEventListener("change", applyProvider);
  $("foundry-refresh").addEventListener("click", task(refreshDeployments));
  document.querySelectorAll(".section-nav a").forEach(link => link.addEventListener("click", event => {
    // Jump within the settings page without re-rendering it (unsaved input stays).
    event.preventDefault();
    history.replaceState({}, "", `/einstellungen#${link.dataset.section}`);
    $(link.dataset.section).scrollIntoView();
  }));
  $("ai-form").addEventListener("submit", task(async event => {
    event.preventDefault();
    renderAI(await api("/api/settings/ai", { method: "PUT", body: aiBody() }));
    notice(aiMode === "foundry" ? "KI-Einstellungen wurden gespeichert." : "KI-Einstellungen wurden verschlüsselt gespeichert.");
  }));
  $("ai-test").addEventListener("click", task(async () => {
    $("ai-result").textContent = "Verbindung wird geprüft …";
    try {
      const result = await api("/api/settings/ai/test", { method: "POST", body: aiBody() });
      $("ai-result").textContent = result.message;
    } catch (error) {
      $("ai-result").textContent = "";
      throw error;
    }
  }));
  $("ai-remove-key").addEventListener("click", task(async () => {
    if (!confirm("Gespeicherten API-Key unwiderruflich entfernen?")) return;
    renderAI(await api("/api/settings/ai", { method: "PUT", body: aiBody({ api_key: "", remove_key: true }) }));
    notice("API-Key wurde entfernt.");
  }));
  $("delete-selected").addEventListener("click", task(async () => {
    if (!confirm(`${selected.size} Einträge einschließlich Dateien unwiderruflich löschen?`)) return;
    await api("/api/entries/delete", { method: "POST", body: { ids: [...selected] } });
    await loadList();
  }));
  $("delete-entry").addEventListener("click", task(async () => {
    if (!confirm("Diesen Eintrag einschließlich aller Dateien unwiderruflich löschen?")) return;
    await api(`/api/entries/${currentEntry.id}`, { method: "DELETE" });
    location.href = "/";
  }));
  $("copy-source").addEventListener("click", task(copySource));
  $("copy-formatted").addEventListener("click", task(copyFormatted));
  $("copy-plain").addEventListener("click", task(async () => {
    if (!navigator.clipboard) throw new Error("Die Zwischenablage benötigt HTTPS oder localhost.");
    await navigator.clipboard.writeText($("rendered").innerText);
    notice("Nur Text wurde kopiert.");
  }));
  $("pause-upload").addEventListener("click", () => { paused = true; activeXHR?.abort(); });
  window.addEventListener("beforeunload", event => { if (uploading) { event.preventDefault(); event.returnValue = ""; } });
  window.addEventListener("popstate", task(route));
  await route();
}
start().catch(handleError);
