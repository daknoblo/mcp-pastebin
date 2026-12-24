import DOMPurify from "dompurify";
import { availableLanguages, createEditor, languageForFile } from "./editor.js";
import { detect } from "./detect.js";
import { relativeDate } from "./date-model.js";
import { MAX_PART_PX, MAX_PARTS, imageFileName } from "./image-model.js";
import { createImageSession } from "./image-render.js";
import { buildTeamsParts, TEAMS_PART_LIMIT } from "./teams-model.js";
import { MIN_TYPED_LENGTH, significantlyChanged, snippet } from "./title-model.js";

const $ = id => document.getElementById(id);
const typeNames = { code: "Quellcode", markdown: "Markdown", rich: "Text mit Formatierung", text: "Reiner Text", files: "Dateien" };
const detectedNames = { code: "Quellcode", markdown: "Markdown", rich: "Text mit Formatierung", text: "Text", files: "Dateien" };
const typeIcons = { code: "</>", markdown: "M↓", rich: "Aa", text: "Tx", files: "↗" };
const pasteSanitize = { FORBID_TAGS: ["style", "img", "video", "audio", "iframe", "object", "form", "input", "svg", "math"], FORBID_ATTR: ["style", "class", "id"] };
const selected = new Set();
let config, currentEntry = null, queued = [], uploading = false, activeXHR = null, paused = false, listGeneration = 0;
let groups = [], titleOwner = "none", titleTimer = 0, titleGeneration = 0, titleAbort = null, lastTitleContent = "";
// Format detection ("Automatisch erkennen") and edit mode of the entry form.
let detected = { format: "text", language: "" }, detectTimer = 0, autoRich = false, importName = "";
let editing = null, editFiles = [], editExpires = "", richDirty = false;
const removedFiles = new Set();
const editor = createEditor($("editor"), $("language-hint"), {
  onChange: () => { scheduleTitle("typing"); scheduleDetect(); },
  onPaste: () => { importName = ""; scheduleTitle("paste"); scheduleDetect(0); },
  beforePaste: richPaste,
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
function refreshRelativeDates() {
  for (const node of document.querySelectorAll("time.entry-created")) node.textContent = relativeDate(node.dateTime);
}
function element(tag, className = "", text = "") {
  const node = document.createElement(tag);
  node.className = className;
  node.textContent = text;
  return node;
}
async function api(path, options = {}) {
  const headers = { "X-Mcp-Pastebin-Request": "1", ...options.headers };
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
  resetParts();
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
  if (editing) await resetForm();
  await refreshGroups();
  renderPills($("group"), "entry-group", currentGroup());
  $("title").focus();
}
async function route() {
  const params = new URLSearchParams(location.search);
  const edit = location.pathname.startsWith("/entry/") && params.has("bearbeiten");
  if (editing && !edit) await resetForm();
  if (edit) {
    await openEdit(location.pathname.split("/")[2]);
  } else if (location.pathname.startsWith("/entry/")) {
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
// Group choice as small labels: a radio group with visible labels ("Ohne Gruppe" plus one per
// group). Without any group there is nothing to choose, so the container is hidden.
function renderPills(container, name, selectedID, onChange) {
  container.replaceChildren();
  container.setAttribute("role", "radiogroup");
  container.setAttribute("aria-label", "Gruppe");
  const current = groups.some(g => g.id === selectedID) ? selectedID : "";
  for (const choice of [{ id: "", name: "Ohne Gruppe" }, ...groups]) {
    const label = element("label", "pill");
    const input = document.createElement("input");
    input.type = "radio";
    input.name = name;
    input.value = choice.id;
    input.checked = choice.id === current;
    if (onChange) input.addEventListener("change", () => onChange(choice.id));
    label.append(input, element("span", "", choice.name));
    container.append(label);
  }
  const empty = groups.length === 0;
  (container.closest(".group-field") || container).hidden = empty;
}
function pillValue(container) {
  return container.querySelector("input:checked")?.value ?? "";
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
    info.append(link, element("div", "entry-meta", `${typeNames[entry.type]}${groupName ? ` · Gruppe: ${groupName}` : ""} · ${entry.expires ? `Läuft ab: ${date(entry.expires)}` : "Kein Ablaufdatum"}${pending ? ` · ${pending} Upload(s) unvollständig` : ""}`));
    const side = element("div", "entry-side");
    const created = element("time", "entry-created");
    created.dateTime = entry.created;
    created.title = date(entry.created);
    created.setAttribute("aria-label", `Erstellt am ${created.title}`);
    created.textContent = relativeDate(entry.created);
    side.append(created, element("span", "entry-size", bytes(entry.size)));
    row.append(check, element("div", "type-icon", typeIcons[entry.type]), info, side);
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

function effectiveFormat() {
  const choice = $("type").value;
  return choice === "auto" ? detected.format : choice;
}
// A file name given at import (original.go, note.md) is a stronger hint than the content.
function detectContent() {
  if (importName) {
    if (/\.(md|markdown)$/i.test(importName)) return { format: "markdown", language: "" };
    if (/\.(txt|log)$/i.test(importName)) return { format: "text", language: "" };
    const language = languageForFile(importName);
    if (language) return { format: "code", language };
  }
  return detect(editor.getText());
}
const formatKey = () => `${detected.format}/${detected.language}`;
// Re-runs the detection while the format is "Automatisch erkennen"; a manual choice is never touched.
async function detectNow(force = false) {
  if ($("type").value !== "auto") return;
  const before = formatKey();
  if (autoRich && $("rich-editor").innerText.trim()) detected = { format: "rich", language: "" };
  else {
    autoRich = false;
    detected = detectContent();
  }
  if (force || formatKey() !== before) await setFormat();
  else updateFormatHint();
}
function scheduleDetect(delay = 300) {
  clearTimeout(detectTimer);
  if ($("type").value !== "auto") return;
  detectTimer = setTimeout(() => detectNow().catch(handleError), delay);
}
function updateFormatHint() {
  const kind = effectiveFormat();
  const empty = kind === "rich" ? !$("rich-editor").innerText.trim() : !editor.getText().trim();
  $("format-hint").textContent = $("type").value !== "auto" ? ""
    : empty ? "Wird anhand des Inhalts erkannt."
      : `Erkannt: ${detectedNames[kind]}${kind === "code" && detected.language ? ` (${detected.language})` : ""}`;
  // The language stays visible; it is only disabled once the format is certainly not source code.
  const undecided = $("type").value === "auto" && kind === "text" && empty;
  $("language").disabled = kind !== "code" && !undecided;
  if (kind !== "code") $("language-hint").textContent = undecided ? "Wird anhand des Inhalts erkannt." : "";
}
function setFormat() {
  const kind = effectiveFormat();
  $("source-panel").hidden = kind === "rich" || kind === "files";
  $("rich-panel").hidden = kind !== "rich";
  $("import-source").hidden = kind === "rich" || kind === "files";
  const loading = editor.setLanguage(kind === "markdown" ? "Markdown" : kind === "code" ? $("language").value : "");
  updateFormatHint();
  return loading;
}
// Clipboard HTML with real formatting (not just spans from a code editor) becomes "Text mit
// Formatierung" - only into an empty editor, so no typed text is ever converted or lost.
function richPaste(data) {
  if ($("type").value !== "auto" || editor.getText().trim() || data.types.includes("vscode-editor-data")) return false;
  const html = data.getData("text/html");
  if (!html) return false;
  const safe = DOMPurify.sanitize(html, pasteSanitize);
  const body = new DOMParser().parseFromString(safe, "text/html").body;
  if (body.querySelector("pre") || !body.querySelector("h1,h2,h3,h4,h5,h6,b,strong,em,i,u,ul,ol,table,blockquote,a[href]")) return false;
  autoRich = true;
  richDirty = true;
  detected = { format: "rich", language: "" };
  $("rich-editor").innerHTML = safe;
  setFormat().catch(handleError);
  $("rich-editor").focus();
  getSelection().selectAllChildren($("rich-editor"));
  getSelection().collapseToEnd();
  scheduleTitle("paste");
  return true;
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

function setFormMode() {
  const edit = Boolean(editing);
  $("form-eyebrow").textContent = edit ? "ÄNDERN" : "ETWAS ABLEGEN";
  $("form-heading").textContent = edit ? "Eintrag bearbeiten" : "Neuer Eintrag";
  $("form-intro").textContent = edit
    ? "Beim Speichern wird der Eintrag neu verschlüsselt. Erstelldatum und Dateien bleiben erhalten."
    : "Ohne Ablaufdatum bleibt dein Eintrag dauerhaft erhalten.";
  $("cancel-edit").hidden = !edit;
  $("edit-files").hidden = !edit;
}
async function resetForm() {
  clearTimeout(detectTimer);
  editing = null;
  editFiles = [];
  removedFiles.clear();
  queued = [];
  richDirty = autoRich = false;
  importName = "";
  detected = { format: "text", language: "" };
  $("create-form").reset();
  $("language").querySelectorAll("option[data-extra]").forEach(option => option.remove());
  resetTitle();
  $("rich-editor").replaceChildren();
  await editor.setText("");
  setFormMode();
  renderQueue();
  renderEditFiles();
  await setFormat();
}
function renderEditFiles() {
  $("edit-files").replaceChildren();
  for (const file of editFiles) {
    const removed = removedFiles.has(file.id);
    const row = element("div", `file-row${removed ? " removed" : ""}`);
    const info = element("div", "file-info");
    const state = removed ? "Wird beim Speichern entfernt" : file.complete ? bytes(file.size) : `${bytes(file.offset)} von ${bytes(file.size)} · Upload unvollständig`;
    info.append(element("div", "file-name", file.name), element("div", "file-state", state));
    const toggle = element("button", removed ? "secondary" : "secondary danger", removed ? "Behalten" : "Entfernen");
    toggle.type = "button";
    toggle.addEventListener("click", () => { removed ? removedFiles.delete(file.id) : removedFiles.add(file.id); renderEditFiles(); });
    row.append(info, toggle);
    $("edit-files").append(row);
  }
}
const pad = n => String(n).padStart(2, "0");
function localInput(iso) {
  const d = new Date(iso);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
function selectLanguage(value) {
  const select = $("language");
  const match = [...select.options].find(option => option.value.toLowerCase() === (value || "auto").toLowerCase());
  if (match) return void (select.value = match.value);
  const extra = Object.assign(element("option", "", value), { value });
  extra.dataset.extra = "1";
  select.append(extra);
  select.value = value;
}
// Opens the entry form prefilled with an existing entry. Content is taken over exactly
// (CodeMirror tracks the raw text; untouched rich text is sent back unchanged).
async function openEdit(id) {
  const [entry] = await Promise.all([api(`/api/entries/${encodeURIComponent(id)}`), refreshGroups()]);
  if (uploading) throw new Error("Bitte den laufenden Upload zuerst pausieren.");
  show("new");
  await resetForm();
  editing = currentEntry = entry;
  editFiles = entry.files;
  setFormMode();
  renderEditFiles();
  $("title").value = entry.title;
  titleOwner = "user";
  $("type").value = entry.type;
  selectLanguage(entry.language);
  if (entry.type === "rich") $("rich-editor").innerHTML = DOMPurify.sanitize(entry.content, pasteSanitize);
  else if (entry.type !== "files") await editor.setText(entry.content);
  renderPills($("group"), "entry-group", entry.group_id);
  editExpires = entry.expires ? localInput(entry.expires) : "";
  $("expires").value = editExpires;
  await setFormat();
  $("title").focus();
}
function expiresValue() {
  const value = $("expires").value;
  if (!value) return null;
  // An untouched expiry keeps its exact stored time (the field only shows minutes).
  return editing?.expires && value === editExpires ? editing.expires : new Date(value).toISOString();
}

async function saveEntry(event) {
  event.preventDefault();
  $("save").disabled = true;
  notice("");
  try {
    validateFiles(queued);
    await detectNow(true);
    let kind = effectiveFormat();
    const hasFiles = queued.length > 0 || editFiles.some(file => !removedFiles.has(file.id));
    if (kind === "text" && $("type").value === "auto" && hasFiles && !editor.getText().trim()) kind = "files";
    const content = kind === "files" ? "" : kind === "rich" ? richContent() : editor.getText();
    if (new TextEncoder().encode(content).length > config.max_content) throw new Error("Textinhalt darf maximal 10 MiB groß sein.");
    let language = "";
    if (kind === "code") language = $("language").value === "auto" ? detectContent().language || "auto" : $("language").value;
    abortTitle();
    const body = { title: $("title").value, type: kind, content, language, group_id: pillValue($("group")), expires: expiresValue() };
    const wasEditing = editing;
    const entry = wasEditing ? await api(`/api/entries/${wasEditing.id}`, { method: "PUT", body }) : await api("/api/entries", { method: "POST", body });
    for (const fileID of removedFiles) await api(`/api/entries/${entry.id}/files/${fileID}`, { method: "DELETE" });
    history.pushState({}, "", `/entry/${entry.id}`);
    const files = queued;
    await resetForm();
    await loadEntry(entry.id);
    if (files.length) await uploadFiles(files);
    else notice(wasEditing ? "Änderungen wurden verschlüsselt gespeichert." : "Eintrag wurde verschlüsselt gespeichert.");
  } finally {
    $("save").disabled = false;
  }
}
function richContent() {
  return editing?.type === "rich" && !richDirty ? editing.content : $("rich-editor").innerHTML;
}
async function cancelEdit() {
  const id = editing.id;
  history.pushState({}, "", `/entry/${id}`);
  await resetForm();
  await loadEntry(id);
}
async function changeGroup(value) {
  try {
    const updated = await api(`/api/entries/${currentEntry.id}`, { method: "PATCH", body: { group_id: value } });
    currentEntry.group_id = updated.group_id;
    const name = groups.find(g => g.id === value)?.name;
    notice(name ? `Gruppe „${name}“ gespeichert.` : "Eintrag ist jetzt ohne Gruppe.");
  } catch (error) {
    renderPills($("detail-group"), "detail-group", currentEntry.group_id, task(changeGroup));
    throw error;
  }
}

async function loadEntry(id) {
  const [entry] = await Promise.all([api(`/api/entries/${encodeURIComponent(id)}`), refreshGroups()]);
  currentEntry = entry;
  show("detail");
  renderPills($("detail-group"), "detail-group", entry.group_id, task(changeGroup));
  $("detail-title").textContent = entry.title || "Ohne Titel";
  $("detail-type").textContent = typeNames[entry.type];
  $("detail-meta").textContent = `Erstellt am ${date(entry.created)}${entry.modified ? ` · Geändert am ${date(entry.modified)}` : ""} · ${entry.expires ? `Läuft ab: ${date(entry.expires)}` : "Wird nie automatisch gelöscht"}`;
  $("detail-content").hidden = entry.type === "files" && !entry.content;
  // The server sends no HTML for very large source code: highlighted it would grow about 25-fold.
  const plain = entry.type === "text" || (entry.type === "code" && !entry.html);
  $("rendered").className = `rendered ${plain ? "plain" : entry.type}`;
  $("plain-hint").hidden = !(entry.type === "code" && plain && entry.content);
  if (plain) $("rendered").textContent = entry.content;
  else $("rendered").innerHTML = DOMPurify.sanitize(entry.html);
  $("copy-source").hidden = !["code", "markdown", "text"].includes(entry.type);
  $("copy-source").textContent = entry.type === "text" ? "Text kopieren" : "Quelltext kopieren";
  $("copy-formatted").hidden = !["markdown", "rich"].includes(entry.type);
  $("copy-plain").hidden = entry.type !== "rich";
  $("copy-image").hidden = entry.type === "files" || !entry.content;
  $("copy-teams").hidden = entry.type === "files" || !entry.content;
  $("source-details").hidden = entry.type !== "markdown";
  $("source-preview").textContent = entry.content;
  $("raw-link").href = `/raw/${entry.id}`;
  $("download-link").href = `/download/${entry.id}`;
  $("detail-files").replaceChildren();
  if (!entry.files.length) $("detail-files").append(element("p", "muted", "Noch keine Dateien angehängt."));
  for (const file of entry.files) {
    const row = element("div", "file-row");
    const info = element("div", "file-info");
    info.append(element("div", "file-name", file.name), element("div", "file-state", file.damaged ? "Beschädigt: Teile fehlen auf dem Server. Sicherung wiederherstellen oder Datei entfernen." : file.complete ? bytes(file.size) : `${bytes(file.offset)} von ${bytes(file.size)} · Upload unvollständig`));
    if (file.damaged) row.append(info);
    else if (file.complete) {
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
    xhr.setRequestHeader("X-Mcp-Pastebin-Request", "1");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.setRequestHeader("Upload-Offset", String(file.offset));
    xhr.upload.onprogress = event => {
      const done = file.offset + event.loaded;
      const percent = file.size ? Math.min(100, done / file.size * 100) : 100;
      $("upload-progress").value = percent;
      $("upload-status").textContent = `${bytes(done)} von ${bytes(file.size)} · ${percent.toFixed(1).replace(".", ",")} %`;
    };
    xhr.onerror = () => reject(retryable("Verbindung unterbrochen. Originaldatei erneut auswählen, um den Upload fortzusetzen."));
    xhr.onabort = () => reject(new Error("Upload pausiert. Bereits bestätigte Chunks bleiben gespeichert; Originaldatei zum Fortsetzen erneut auswählen."));
    xhr.onload = () => {
      let data;
      const temporary = xhr.status === 409 || xhr.status === 429 || xhr.status >= 500;
      const fail = text => reject(temporary ? retryable(text) : new Error(text));
      try { data = JSON.parse(xhr.responseText); } catch { fail(`Ungültige Upload-Antwort (HTTP ${xhr.status}).`); return; }
      if (xhr.status < 200 || xhr.status >= 300) fail(data.error || `Upload fehlgeschlagen (HTTP ${xhr.status}).`);
      else resolve(data);
    };
    xhr.send(blob);
  });
}

const retryable = text => Object.assign(new Error(text), { retryable: true });
const RETRY_DELAYS = [1000, 3000, 10000, 30000, 60000];
let wakeUpload = () => {};
function pauseBeforeRetry(delay) {
  return new Promise(resolve => {
    const timer = setTimeout(resolve, delay);
    wakeUpload = () => { clearTimeout(timer); resolve(); };
  });
}
// Sends the rest of a file. After an interruption the server's offset decides where to go on: the
// last chunk may have arrived although its answer was lost. Progress resets the attempts.
async function sendFile(entryID, file, original) {
  for (let attempt = 0; file.offset < file.size;) {
    if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
    try {
      file = await sendChunk(entryID, file, original.slice(file.offset, Math.min(file.size, file.offset + config.chunk_size)));
      attempt = 0;
    } catch (error) {
      if (!error.retryable || paused || attempt >= RETRY_DELAYS.length) throw error;
      const delay = RETRY_DELAYS[attempt++];
      $("upload-status").textContent = `Verbindung unterbrochen. Neuer Versuch in ${delay / 1000} s (${attempt} von ${RETRY_DELAYS.length}) …`;
      await pauseBeforeRetry(delay);
      const latest = await api(`/api/entries/${entryID}`).catch(() => null);
      const current = latest?.files.find(f => f.id === file.id);
      if (latest && !current) throw new Error("Die Datei wurde inzwischen entfernt.");
      if (current && current.offset > file.offset) attempt = 0;
      file = current || file;
    }
  }
  return file;
}

async function uploadFiles(files) {
  if (uploading) throw new Error("Es läuft bereits ein Upload.");
  if (!files.length) return;
  validateFiles(files);
  const entryID = currentEntry.id;
  uploading = true;
  paused = false;
  $("upload-panel").hidden = false;
  $("delete-entry").disabled = $("edit-entry").disabled = true;
  notice("");
  let uploadError;
  try {
    for (const original of files) {
      if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
      const latest = await api(`/api/entries/${entryID}`);
      let file = latest.files.find(f => !f.complete && !f.damaged && f.name === original.name && f.size === original.size && f.last_modified === original.lastModified);
      if (!file) file = await api(`/api/entries/${entryID}/files`, { method: "POST", body: { name: original.name, size: original.size, last_modified: original.lastModified } });
      $("upload-title").textContent = original.name;
      file = await sendFile(entryID, file, original);
      if (paused) throw new Error("Upload pausiert. Dateien zum Fortsetzen erneut auswählen.");
      await api(`/api/entries/${entryID}/files/${file.id}/complete`, { method: "POST" });
    }
  } catch (error) {
    uploadError = error;
  } finally {
    activeXHR = null;
    uploading = false;
    $("upload-panel").hidden = true;
    $("delete-entry").disabled = $("edit-entry").disabled = false;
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

// Numbered buttons below the copy bar: one per part of an image or Teams copy that was split. Only one
// kind of parts is shown at a time; they stay until the next copy, another entry or a reload.
function resetParts() {
  imageState?.session.cancel();
  imageState = null;
  teamsState = null;
  $("image-parts").hidden = true;
  $("image-part-buttons").replaceChildren();
}
function showParts(label, count, ariaLabel) {
  $("image-parts-label").textContent = label;
  $("image-part-buttons").replaceChildren(...Array.from({ length: count }, (_, index) => {
    const button = element("button", "part-pill", String(index + 1));
    button.type = "button";
    button.dataset.index = String(index);
    button.setAttribute("aria-label", ariaLabel(index + 1));
    return button;
  }));
  $("image-parts").hidden = false;
}
function markPart(index) {
  const button = $("image-part-buttons").children[index];
  button?.classList.add("copied");
  button?.setAttribute("title", "Bereits kopiert");
}

// "Als Bild kopieren": the content is rendered once into PNG parts of at most MAX_PART_PX px (Teams
// cuts taller images). Several parts get numbered buttons; the parts stay cached until the next copy,
// another entry or a reload.
let imageState = null;
let teamsState = null;
function downloadImage(blob, title, index, count) {
  const link = element("a");
  link.href = URL.createObjectURL(blob);
  link.download = imageFileName(title, index, count);
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(link.href), 10000);
  return link.download;
}
// Starts the clipboard write synchronously (Safari needs it inside the click handler) with the PNG
// still being rendered; resolves to the error if the browser refuses images.
async function writeImage(blob) {
  if (!navigator.clipboard?.write || !window.ClipboardItem) return new Error("unsupported");
  try {
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
    return null;
  } catch (error) {
    return error;
  }
}
function showImageParts(state) {
  showParts(`In ${state.count} Bilder aufgeteilt (je höchstens ${MAX_PART_PX.toLocaleString("de-DE")} px hoch). Nummer anklicken, um den Teil zu kopieren:`, state.count, number => `Bild ${number} von ${state.count} kopieren`);
}
async function warmImageParts(state) {
  for (let index = 1; index < state.count && !state.session.cancelled; index++) {
    try {
      await state.session.blob(index);
    } catch {
      return;
    }
  }
}
async function copyImage() {
  const button = $("copy-image");
  const entry = currentEntry;
  resetParts();
  const session = createImageSession($("rendered"), getComputedStyle($("detail-content")).backgroundColor);
  button.disabled = true;
  try {
    notice("Bild wird erstellt …");
    const first = session.blob(0);
    first.catch(() => {});
    const copyError = await writeImage(first);
    const blob = await first;
    const { count, truncated } = await session.plan();
    if (session.cancelled) return;
    const cut = truncated ? ` Der Inhalt ist selbst für ${MAX_PARTS} Bilder zu lang und wurde danach abgeschnitten. Den vollständigen Text liefert „Quelltext kopieren“.` : "";
    const state = imageState = { session, entry, count };
    if (count > 1) showImageParts(state);
    if (!copyError) {
      markPart(0);
      notice(count > 1
        ? `Bild 1 von ${count} kopiert. Der Inhalt ist für ein einzelnes Bild zu hoch (Teams schneidet Bilder über 10.000 px ab) und wurde in ${count} Bilder aufgeteilt; die Nummern unter dem Knopf kopieren die weiteren Teile.${cut}`
        : "Bild kopiert.");
    } else {
      const name = downloadImage(blob, entry.title, 1, count);
      markPart(0);
      notice(`Die Zwischenablage nimmt hier keine Bilder an. ${count > 1 ? `Bild 1 von ${count} wurde als „${name}“ heruntergeladen; die weiteren Teile laden die Nummern herunter.` : `Das Bild wurde als „${name}“ heruntergeladen.`}${cut}`);
    }
    warmImageParts(state);
  } finally {
    button.disabled = false;
  }
}
async function copyPart(event) {
  const button = event.target.closest("button[data-index]");
  if (!button) return;
  if (teamsState) return copyTeamsPart(teamsState, Number(button.dataset.index));
  const state = imageState;
  if (!state) return;
  const index = Number(button.dataset.index);
  const label = `Bild ${index + 1} von ${state.count}`;
  try {
    if (!state.session.ready(index)) notice(`${label} wird erstellt …`);
    const blob = state.session.blob(index);
    blob.catch(() => {});
    const copyError = await writeImage(blob);
    const data = await blob;
    if (state !== imageState) return;
    markPart(index);
    if (!copyError) notice(`${label} kopiert.`);
    else notice(`Die Zwischenablage nimmt hier keine Bilder an. ${label} wurde als „${downloadImage(data, state.entry.title, index + 1, state.count)}“ heruntergeladen.`);
  } catch (error) {
    if (state === imageState) throw error;
  }
}

// "Für Teams kopieren": the entry becomes the small HTML subset Teams keeps when pasting (text/html)
// plus plain text. Entries above one Teams message are cut into parts with numbered buttons. The
// clipboard write starts synchronously inside the click handler (Safari).
function writeTeams(part) {
  if (!navigator.clipboard?.write || !window.ClipboardItem) {
    return Promise.reject(new Error("Dieser Browser unterstützt keine formatierte Zwischenablage. Bitte HTTPS und einen aktuellen Browser verwenden."));
  }
  return navigator.clipboard.write([new ClipboardItem({
    "text/html": new Blob([part.html], { type: "text/html" }),
    "text/plain": new Blob([part.plain], { type: "text/plain" }),
  })]).catch(error => {
    throw new Error(`Die Zwischenablage hat den Inhalt für Teams nicht angenommen${error?.message ? ` (${error.message})` : ""}. Bitte noch einmal klicken; die Seite muss dafür im Vordergrund sein.`);
  });
}
const NO_HIGHLIGHT = "Teams übernimmt beim Einfügen keine Syntax-Hervorhebung; dafür gibt es „Als Bild kopieren“.";
async function copyTeams() {
  const entry = currentEntry;
  resetParts();
  const { parts, hasCode } = buildTeamsParts(entry);
  const written = writeTeams(parts[0]);
  const hint = hasCode ? ` ${NO_HIGHLIGHT}` : "";
  await written;
  if (entry !== currentEntry) return;
  if (parts.length === 1) {
    notice(`Für Teams kopiert.${hint}`);
    return;
  }
  teamsState = { parts };
  showParts(`In ${parts.length} Teile aufgeteilt (je höchstens ${Math.round(TEAMS_PART_LIMIT / 1024)} KB, so viel passt in eine Teams-Nachricht). Nummer anklicken, um den Teil zu kopieren:`, parts.length, number => `Teil ${number} von ${parts.length} kopieren`);
  markPart(0);
  notice(`Teil 1 von ${parts.length} für Teams kopiert. Der Inhalt passt nicht in eine Teams-Nachricht und wurde in ${parts.length} Teile aufgeteilt; die Nummern unter dem Knopf kopieren die weiteren Teile, jeden Teil bitte als eigene Nachricht senden.${hint}`);
}
async function copyTeamsPart(state, index) {
  await writeTeams(state.parts[index]);
  if (state !== teamsState) return;
  markPart(index);
  notice(`Teil ${index + 1} von ${state.parts.length} kopiert.`);
}

function titleContent() {
  const kind = effectiveFormat();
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
  openai: { endpoint: "https://api.openai.com/v1", help: "Basis-URL einer OpenAI-kompatiblen API (…/v1); mcp-pastebin ergänzt /chat/completions.", model: "z. B. gpt-4o-mini" },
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
  renderFoundryOptions(foundry, foundry.deployment ? deploymentKey(foundry.account, foundry.deployment) : "");
}
// Deployments are identified by account and name; the same name can exist in several accounts.
const deploymentKey = (account, name) => `${account}/${name}`;
let foundryEndpoints = new Map();
function showFoundryEndpoint() {
  $("foundry-endpoint").value = foundryEndpoints.get($("foundry-deployment").value) || "";
}
// Rebuilds endpoint and deployment choice; "keep" is the key of the deployment to select (if it exists).
function renderFoundryOptions(foundry, keep) {
  $("foundry-endpoint").placeholder = "Wird mit „Deployments aktualisieren“ aus Azure ermittelt";
  $("foundry-endpoint-help").textContent = foundry.endpoint_pinned
    ? "Endpunkt des Kontos, in dem das gewählte Deployment liegt. Für das Konto aus AZURE_RESOURCE_ID über AZURE_ENDPOINT festgelegt."
    : "Endpunkt des Kontos, in dem das gewählte Deployment liegt (aus den Azure-Metadaten, nur lesend). Mit AZURE_ENDPOINT lässt er sich für das Konto aus AZURE_RESOURCE_ID festlegen.";
  const accounts = new Map(foundry.accounts.map(account => [account.name, account]));
  foundryEndpoints = new Map();
  const warnings = $("foundry-warnings");
  warnings.replaceChildren(...foundry.warnings.map(text => element("p", "", text)));
  warnings.hidden = !foundry.warnings.length;
  const select = $("foundry-deployment");
  select.replaceChildren(Object.assign(element("option", "", "– Deployment wählen –"), { value: "" }));
  const known = new Set();
  // Selectable deployments come first; the others follow greyed out with the reason why.
  const unavailable = element("optgroup");
  unavailable.label = "Nicht wählbar";
  for (const deployment of foundry.deployments) {
    const key = deploymentKey(deployment.account, deployment.name);
    known.add(key);
    foundryEndpoints.set(key, accounts.get(deployment.account)?.endpoint || "");
    if (deployment.usable) {
      select.append(Object.assign(element("option", "", `${deployment.name} · ${deployment.account}`), { value: key }));
    } else {
      const label = `${deployment.name} · ${deployment.account} (${deployment.model || "unbekanntes Modell"}): ${deployment.reason}`;
      unavailable.append(Object.assign(element("option", "", label), { value: key, disabled: true }));
    }
  }
  if (unavailable.children.length) select.append(unavailable);
  if (keep && !known.has(keep)) {
    const name = keep.slice(keep.indexOf("/") + 1);
    foundryEndpoints.set(keep, foundry.endpoint);
    select.append(Object.assign(element("option", "", `${name} (gespeichert, noch nicht bestätigt)`), { value: keep }));
  }
  select.value = keep || "";
  showFoundryEndpoint();
  if (!select.value) $("foundry-endpoint").value = foundry.endpoint;
  $("foundry-deployment-help").textContent = foundry.refreshed_at
    ? `Zuletzt ermittelt: ${date(foundry.refreshed_at)} in ${foundry.accounts.length} Konten. Benötigt die Rolle „Reader“ auf der Ressourcengruppe.`
    : "Noch nicht ermittelt. „Deployments aktualisieren“ lädt die Liste aus allen Konten der Ressourcengruppe (Rolle „Reader“ auf der Ressourcengruppe).";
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
  if (aiMode === "foundry") {
    const key = $("foundry-deployment").value;
    const split = key.indexOf("/");
    return { enabled: $("ai-enabled").checked, account: key.slice(0, Math.max(split, 0)), deployment: key.slice(split + 1) };
  }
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
async function loadSettings() {
  show("settings");
  const [data, ai] = await Promise.all([refreshGroups(), api("/api/settings/ai")]);
  renderGroupList(data);
  renderAI(ai);
  $("ai-result").textContent = "";
  const section = location.hash.slice(1);
  if (["ki", "gruppen", "sicherung"].includes(section)) $(section).scrollIntoView();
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
  await setFormat();
  $("nav-new").addEventListener("click", task(newEntry));
  $("empty-new").addEventListener("click", task(newEntry));
  $("create-form").addEventListener("submit", task(saveEntry));
  $("type").addEventListener("change", task(async () => {
    autoRich = $("type").value === "auto" && !editor.getText().trim() && Boolean($("rich-editor").innerText.trim());
    if ($("type").value === "auto") await detectNow(true);
    else await setFormat();
  }));
  $("language").addEventListener("change", task(() => editor.setLanguage($("language").value)));
  editor.view.contentDOM.addEventListener("blur", task(() => effectiveFormat() === "code" ? editor.setLanguage($("language").value) : null));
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
    importName = file.name;
    await detectNow(true);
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
      document.execCommand("insertHTML", false, DOMPurify.sanitize(html, pasteSanitize));
    } else document.execCommand("insertText", false, event.clipboardData.getData("text/plain"));
    scheduleTitle("paste");
  });
  $("rich-editor").addEventListener("input", () => { richDirty = true; scheduleTitle("typing"); scheduleDetect(); });
  $("rich-editor").addEventListener("drop", event => event.preventDefault());
  bindDropzone("new-dropzone", "new-file-input", queueFiles);
  bindDropzone("detail-dropzone", "detail-file-input", uploadFiles);
  setInterval(refreshRelativeDates, 60e3);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refreshRelativeDates(); });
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
  $("ai-provider").addEventListener("change", applyProvider);
  $("foundry-refresh").addEventListener("click", task(refreshDeployments));
  $("foundry-deployment").addEventListener("change", showFoundryEndpoint);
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
  $("edit-entry").addEventListener("click", task(async () => {
    if (uploading) throw new Error("Bitte den laufenden Upload zuerst pausieren.");
    history.pushState({}, "", `/entry/${currentEntry.id}?bearbeiten`);
    notice("");
    await openEdit(currentEntry.id);
  }));
  $("cancel-edit").addEventListener("click", task(cancelEdit));
  $("delete-entry").addEventListener("click", task(async () => {
    if (!confirm("Diesen Eintrag einschließlich aller Dateien unwiderruflich löschen?")) return;
    await api(`/api/entries/${currentEntry.id}`, { method: "DELETE" });
    location.href = "/";
  }));
  $("copy-source").addEventListener("click", task(copySource));
  $("copy-formatted").addEventListener("click", task(copyFormatted));
  $("copy-image").addEventListener("click", task(copyImage));
  $("copy-teams").addEventListener("click", task(copyTeams));
  $("image-part-buttons").addEventListener("click", task(copyPart));
  $("copy-plain").addEventListener("click", task(async () => {
    if (!navigator.clipboard) throw new Error("Die Zwischenablage benötigt HTTPS oder localhost.");
    await navigator.clipboard.writeText($("rendered").innerText);
    notice("Nur Text wurde kopiert.");
  }));
  $("pause-upload").addEventListener("click", () => { paused = true; activeXHR?.abort(); wakeUpload(); });
  window.addEventListener("beforeunload", event => { if (uploading) { event.preventDefault(); event.returnValue = ""; } });
  window.addEventListener("popstate", task(route));
  await route();
}
start().catch(handleError);
