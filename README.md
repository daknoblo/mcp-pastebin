# mcp-pastebin

[![Release](https://github.com/daknoblo/mcp-pastebin/actions/workflows/release.yml/badge.svg)](https://github.com/daknoblo/mcp-pastebin/actions/workflows/release.yml)
[![CodeQL](https://github.com/daknoblo/mcp-pastebin/actions/workflows/codeql.yml/badge.svg)](https://github.com/daknoblo/mcp-pastebin/actions/workflows/codeql.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/daknoblo/mcp-pastebin)](go.mod)
[![GHCR](https://img.shields.io/badge/ghcr.io-mcp--pastebin-blue?logo=docker)](https://github.com/users/daknoblo/packages/container/package/mcp-pastebin)

**mcp-pastebin** (formerly *transfer*, then *paster*) is a private, self-hosted pastebin and file drop for one person.
It is a pure-Go, single-binary application with an entirely German interface,
designed for Docker behind an **HTTPS reverse proxy and Cloudflare Access**.

> [!WARNING]
> There is deliberately **no application login** and there are no sharing links.
> Protect the **entire hostname** with Cloudflare Access and prevent direct
> access to the origin. Anyone who can reach the app can read and delete
> everything. Never expose it unprotected to the internet.

## Features

- **Code** in CodeMirror 6, with language selection, automatic detection, Tab
  indentation, syntax highlighting and line numbers. Source-file import,
  clipboard, `/raw/<id>` and downloads preserve tabs, CRLF/mixed line endings,
  UTF-8 BOM and trailing whitespace; no formatter runs.
- **Markdown** with server-side GFM rendering, highlighted code blocks and HTML
  sanitizing. Copy either source or rendered HTML plus plain text.
- **Rich text** pasted from Word or websites: headings, emphasis, links, lists
  and tables, sanitized before storage. Copy formatted text or plain text only.
- **Plain text** without formatting or content changes.
- **Copy as image** in the detail view (all formats): renders the displayed
  content (syntax highlighting and line numbers, rendered Markdown, rich text,
  plain text; the whole content, not just the visible part) as a PNG on the
  clipboard, at least 2x resolution. It is built in the browser with the bundled
  `html-to-image`; nothing leaves the page and the CSP is unchanged. Microsoft
  Teams cuts pasted images taller than 10,000 px, so content is split into
  parts of at most 9,600 px (`MAX_PART_PX` in `image-model.js`), at line or
  block boundaries (code lines keep their numbers, Markdown and rich text break
  between paragraphs and blocks; only a single block taller than a part is cut
  inside). One part goes straight to the clipboard; for several parts, numbered
  buttons under the button copy exactly that part (parts are rendered once and
  cached until the next copy, another entry or a reload). At most 20 parts, the
  rest is cut with a notice. If the browser refuses image clipboard data (older
  Firefox, no HTTPS), the number downloads that part as `<title>-2von3.png`.
- **Copy for Teams** in the detail view (code, Markdown, rich text, plain text;
  hidden for files-only entries): puts `text/html` and `text/plain` on the
  clipboard so a note pastes cleanly into Microsoft Teams chats and channels.
  The HTML is reduced to what Teams keeps on paste (`<p>`, `<br>`, `<h1>`-`<h3>`,
  `<b>`, `<i>`, `<s>`, `<a href>` for http/https/mailto, lists including nesting,
  `<blockquote>`, `<hr>`, plain tables, `<code>`, `<pre><code>` with tabs and
  indentation); no classes, colours, styles, scripts or images. Markdown task
  items become ☐/☑, code entries get a bold title line (title and language).
  Teams does **not** keep syntax highlighting on paste; use *Copy as image* for
  highlighted code. Content above about 28 KB of HTML is cut at block, list-item,
  table-row and (for code) line boundaries into parts below 24 KB
  (`TEAMS_PART_LIMIT` in `teams-model.js`), each headed `(Teil n/m)`; part 1 is
  copied at once and numbered buttons under the button copy the others.
- **Multiple files per entry**, drag and drop, progress and resumable 50-MiB
  upload chunks that continue on their own after a short interruption. Files up to **5 GiB each** by default, without exceeding
  Cloudflare's 100-MB request limit. Downloads always use attachment disposition
  and the original filename.
- **Encryption at rest** for contents, titles, filenames and files: Argon2id
  derives the key, AES-256-GCM protects metadata and bounded-memory streams.
  Missing/wrong passphrases stop startup explicitly.
- **No automatic deletion by default**. Optional expiry per entry, enforced on
  reads and by the background deletion job.
- Search over titles, text contents and filenames; sort by creation, expiry,
  size or type; single/bulk deletion and actual on-disk storage usage.
- **Groups**: create a group right in the tab bar with the “+” tab (type the
  name, Enter), rename and delete groups on the settings page (gear icon in the
  header). The overview shows them as tabs next to “Alle” and “Ohne
  Gruppe”; the active tab is part of the URL (`?gruppe=…`), and search, sorting
  and the entry counter work within it. Entries are assigned when created or
  edited and in the detail view by picking a small label (“Ohne Gruppe” plus one
  per group; a keyboard-operable radio group, the change is saved at once), or
  in bulk (“In Gruppe verschieben”). Deleting a group never deletes entries;
  they move to “Ohne Gruppe”. Group names are encrypted.
- **Format detection**: “Format” defaults to “Automatisch erkennen”. While you
  paste or type, the form recognises formatted clipboard HTML (→ text with
  formatting), clear Markdown features such as headings, lists, links, fences
  or tables (→ Markdown), source code with its language (→ code) and otherwise
  plain text, and shows what it found (“Erkannt: Text”). A manual choice always
  wins; the language field only appears for code. The same rules run on the
  server for `POST /api/entries` with `type` `auto`.
- **Editing**: “Bearbeiten” in the detail view reopens the form prefilled
  (title, content byte-exact, format, language, group, expiry; remove existing
  files, add new ones). Saving re-encrypts the entry, keeps the creation date and
  shows “Geändert am”. The title is never replaced automatically while editing.
- **Overview list**: each row shows the creation date above the size on the
  right (also when sorting by expiry); the line under the title holds format,
  group and expiry. Single entries are deleted only from the open note
  (“Eintrag löschen”); the list has just the multi-select “Auswahl löschen”.
  The creation date is **bold and relative** (“gerade eben”, “vor 27 Minuten”,
  “vor 2 Stunden”, “Gestern, 14:17”, “vor 3 Tagen”, from 7 days “08.12.2026”, in the
  browser’s time zone); the exact date (“18.12.2026, 14:17”) is the tooltip
  (`<time datetime title aria-label>`) and the text refreshes every minute without
  reloading. The detail view keeps the absolute date.
- **AI title suggestions** (optional): paste text or read a text file and
  mcp-pastebin proposes a short German title. Either pin an Azure AI Foundry
  resource with a service principal through `AZURE_*` variables (like ai-ui; the
  settings page lists the deployments of all OpenAI/AIServices accounts in the
  resource group of `AZURE_RESOURCE_ID`) or configure an
  OpenAI-compatible, Azure OpenAI or Foundry endpoint with an API key on the
  settings page (stored encrypted, never shown again, with a connection test);
  see [KI-Titel](#ki-titel). Only the server calls
  the endpoint, with the first ~4,000 characters and a 10-second timeout. Without
  AI or on any error a local heuristic (first meaningful line) is used silently.
  A title you typed yourself is never overwritten.
- **MCP for agents** (optional, off by default): AI agents can search, read and create
  entries and upload files up to about 5.95 MiB through the [mcp-gateway](https://github.com/daknoblo/mcp-gateway);
  see [MCP für Agenten](#mcp-für-agenten).
- **Backup while running**: a consistent, encrypted archive from the settings page or
  `GET /api/backup`; see [installation](docs/installation.md#backups-restore-and-updates).
- The footer shows the version (`vX.Y.Z`; builds outside `main` add channel and short commit).
- Embedded, self-hosted JS/CSS, no CDN or external runtime services.
  Strict script CSP, same-origin mutation protection, security headers,
  validated random IDs and a distroless Docker image with a non-root app.

> [!IMPORTANT]
> **Lost passphrase = lost data.** There is no recovery key or reset procedure.
> Keep an encrypted backup of the entire data directory and store its passphrase
> separately. Changing the environment variable does not rotate existing keys.

## Run locally

Go 1.27.5 or newer is sufficient; the compiled browser assets are committed.
Use a private localhost listener, not a public interface:

```bash
go build -o bin/mcp-pastebin ./cmd/mcp-pastebin
read -rs -p "Passphrase: " MCP_PASTEBIN_PASSPHRASE; echo
export MCP_PASTEBIN_PASSPHRASE
MCP_PASTEBIN_ADDR=127.0.0.1:8080 MCP_PASTEBIN_DATA_DIR=./data ./bin/mcp-pastebin
```

Open <http://localhost:8080>. Clipboard APIs work on localhost; elsewhere HTTPS
is required. On shells without `read -p`, set the secret with your shell's
equivalent or use `MCP_PASTEBIN_PASSPHRASE_FILE`. The former `PASTER_*` and `TRANSFER_*` variables
still work (see [Upgrading from transfer or paster](#upgrading-from-transfer-or-paster)).

## Docker

```bash
cp deploy/docker-compose.example.yml compose.yml
umask 077
printf 'MCP_PASTEBIN_PASSPHRASE=%s\n' "$(openssl rand -base64 48)" > .env
chmod 0600 .env
docker network inspect docker_global >/dev/null 2>&1 || docker network create docker_global
```

For a new deployment only: back up the passphrase separately; never replace
an existing passphrase. **Enable Cloudflare Access and protect the origin first.**
The Compose example binds the host port only to `127.0.0.1:8101`; a same-host
proxy/tunnel can use that address. A containerized reverse proxy on the external
`docker_global` network reaches `mcp-pastebin:8080` (the earlier names `paster` and `transfer` stay as network aliases). Use an existing network or create
it once as above, and attach your proxy to it. Then run:

```bash
docker compose up -d
docker compose logs -f mcp-pastebin
```

Only the passphrase is required in `.env`. **No manual directory creation or
ownership changes are needed** for `./appdata`: Docker creates the bind-mount
directory, and the image's small Go `/container-init` starts as root, prepares
the data directory and its contents, then clears supplementary groups, drops
to UID/GID 65532 and replaces itself with the app. Directories use mode 0700,
files 0600; symlinks, hard links and special files are rejected.
The app never serves as root. An explicit nonroot `user:` skips preparation
and requires an already writable mount. The image sets `TZ=Europe/Berlin` with
timezone data and temporary-directory fallbacks under `/appdata`; port 8080 and `/appdata` are app defaults.
The app defaults to 5 GiB per file,
15-minute upload reads and one-minute cleanup. It also works with a read-only
root, without a `/tmp` tmpfs. Shutdown allows active requests five seconds,
then interrupts remaining connections, waits for upload handlers and closes the
database within Docker's default ten-second stop window. Interrupted uploads
remain resumable; no `stop_grace_period` override is needed.
See the [image/app defaults](docs/configuration.md).

Images are published to `ghcr.io/daknoblo/mcp-pastebin`: `latest` from `main`, `dev`
(plus immutable `sha-dev-…` tags) only from `develop`, version tags `X.Y.Z`, `X.Y`
for every new number in `internal/version/VERSION` on `main`, and immutable `sha-…` tags. The former packages
`ghcr.io/daknoblo/transfer` and `ghcr.io/daknoblo/paster` are no longer updated; their existing images stay available
for rollback. Production should pin a release or digest. Linux amd64 and arm64 are supported.

See [installation](docs/installation.md) for Cloudflare/origin protection,
proxy body limits/timeouts, optional passphrase-file permissions, updates and backups.

## Upgrading from transfer or paster

The project was called *transfer*, then briefly *paster*, and is now **mcp-pastebin**.
The renames keep existing installations working; nothing inside `./appdata` is
renamed or migrated (`transfer.db`, `vault.json`, `blobs/` and the encryption
format stay as they are), so encrypted data, links and uploads survive in place.

- Settings: `MCP_PASTEBIN_<NAME>` replaces `PASTER_<NAME>` and `TRANSFER_<NAME>` one to one
  (for example `MCP_PASTEBIN_PASSPHRASE`, `MCP_PASTEBIN_MCP_TOKEN`, `MCP_PASTEBIN_DATA_DIR`, each also with
  `_FILE` where it existed). The old names still work. Priority: `MCP_PASTEBIN_*`, then `PASTER_*`,
  then `TRANSFER_*`. Secrets (passphrase, MCP token) set to **different** values under several
  names refuse startup, without printing them. The log lists legacy names in use.
- An old Compose file (service `transfer` or `paster`, `.env` untouched) works with the new image after changing only
  the image reference; the gateway keeps reaching `http://transfer:8102/mcp` or `http://paster:8102/mcp`. The new example
  Compose uses service/container `mcp-pastebin` plus the network aliases `paster` and `transfer`, so all
  three hostnames work on port 8102, and it reads an old `.env` as is.
- MCP tool names come from the gateway backend name: backend `transfer` gives
  `transfer_search`, backend `mcp-pastebin` gives `mcp-pastebin_search`. mcp-pastebin adds no prefix itself.

Step-by-step switch and rollback: [docs/installation.md](docs/installation.md#upgrading-from-transfer-or-paster).

## KI-Titel

Die KI-Einstellungen stehen oben auf der Einstellungsseite (Zahnrad „Einstellungen“, Abschnitt „KI“).
Es gibt zwei Modi:

**Foundry-Modus (Service Principal, wie ai-ui).** Gesetzt wird `AZURE_RESOURCE_ID` plus
`AZURE_TENANT_ID`, `AZURE_CLIENT_ID` und `AZURE_CLIENT_SECRET` (optional `AZURE_ENDPOINT`, `…/openai/v1`,
als Festlegung statt Ermittlung). mcp-pastebin holt per Client-Credentials ein Token (kein Azure-CLI, kein SDK),
liest Endpunkte und Deployments aus den ARM-Metadaten und ruft den Chat mit dem Token auf.
`AZURE_RESOURCE_ID` ist der **Anker**; zusätzlich findet mcp-pastebin wie ai-ui über die ARM-Liste „Accounts – List By
Resource Group“ alle **OpenAI-/AIServices-Konten derselben Ressourcengruppe** (andere Arten wie Document
Intelligence werden ignoriert). So funktionieren Deployments in anderen Ressourcen oder Regionen ohne
Umkonfiguration; es gibt keine neue Variable. Jedes Konto hat seinen eigenen Endpunkt, gelesen wird mit höchstens
vier parallelen Anfragen, Zeitlimits und Wiederholungen bei vorübergehenden Fehlern (Timeout, 408, 429, 5xx).
Ein Deployment ist über **Konto + Deployment-Name** eindeutig (derselbe Name kann in zwei Konten vorkommen);
die Auswahl speichert beides, die Liste zeigt z. B. „gpt-6.3-astra · ddf6-foundry-pl“. **Der Chat-Aufruf geht an
den Endpunkt des Kontos, in dem das gewählte Deployment liegt**, nicht an den des Ankers; das Token wird nur für
von ARM gemeldete Endpunkte dieser Konten ausgestellt. `AZURE_ENDPOINT` bleibt eine Festlegung nur für das
Anker-Konto. Eine Auswahl aus früheren Versionen ohne Konto wird dem Anker-Konto bzw. dem Konto mit dem
eindeutigen Namen zugeordnet und dabei gespeichert.
Die Einstellungsseite zeigt Ressource und den Endpunkt des gewählten Deployments nur lesend; das Deployment wählst
du dort aus („Deployments aktualisieren“ lädt die Liste neu) und es wird gespeichert. Umgebungswerte haben Vorrang
und sind gesperrt; die manuellen Felder entfallen, bleiben aber unangetastet gespeichert. Das Secret steht
nur in der Umgebung, wird weder gespeichert noch angezeigt noch protokolliert. Ist die Konfiguration
unvollständig, zeigt die Einstellungsseite, welche Variable fehlt; Titel kommen dann lokal.

Welche Deployments wählbar sind, entscheidet wie in ai-ui eine **Profil-Tabelle** (`modelProfiles` in
`internal/foundry/catalog.go`), weil ARM bei neuen Modellen Capability-Metadaten weglässt oder unvollständig
liefert; die ARM-Capabilities sind nur ein Zusatzhinweis (`chatCompletion=false` sperrt, `chatCompletion=true`
macht ein unbekanntes Modell auf einem bekannten Format wählbar). Nicht wählbare Deployments (Embedding, Bild,
Audio/Realtime, Pro/Codex, Anthropic, Batch, unbekannte Modelle) stehen in der Auswahl darunter ausgegraut mit
Grund. Modelle der Familien GPT-6 (Astra), GPT-5.5 und GPT-5.6 spricht mcp-pastebin für Titel und „Verbindung
testen“ über die **Responses-API** an (niedrigste Reasoning-Stufe, kurze Ausgabe), alle anderen über Chat
Completions. **Ein neues Modell muss wie in ai-ui in `modelProfiles` eingetragen werden** (und bei Responses-Pflicht
in `UsesResponses`), sonst erscheint es mit dem Grund „unbekanntes Modell“ ausgegraut.

**Manueller Modus** (ohne `AZURE_RESOURCE_ID`): Provider, Endpunkt, Modell/Deployment und API-Key in den
Einstellungen, wie bisher (Key verschlüsselt gespeichert, nie wieder angezeigt).

Benötigte Azure-Rollen für den Service Principal:

- **Reader auf der Ressourcengruppe** (ARM-Lesezugriff): listet die Konten der Gruppe auf und liest Endpunkte und
  Deployments für „Deployments aktualisieren“. Fehlt Reader auf der Gruppe, nutzt mcp-pastebin nur das Konto aus
  `AZURE_RESOURCE_ID` (dafür reicht Reader auf dem Konto) und zeigt auf der Einstellungsseite einen Hinweis;
  zuletzt gelesene Daten bleiben erhalten. Ohne ARM-Lesezugriff kennt mcp-pastebin weder Deployments noch Endpunkte
  (auch `AZURE_ENDPOINT` wird dagegen geprüft), und es gibt keine KI-Titel.
- **Cognitive Services OpenAI User auf jedem genutzten Konto** (oder auf der Gruppe) für den Titel-Aufruf und
  „Verbindung testen“.
- Fällt ein einzelnes Konto aus (Rolle fehlt, Fehler, Zeitlimit), bleiben die übrigen und die letzten bekannten
  Daten dieses Kontos nutzbar; ein Hinweis nennt das Konto. Rollenzuweisungen brauchen einige Minuten.

Derselbe Service Principal wie für ai-ui kann verwendet werden; die Rollen müssen dann zusätzlich auf der
Ressourcengruppe bzw. den Konten zugewiesen sein, die mcp-pastebin nutzt (nur Lesen und Chat, mcp-pastebin vergibt nie Rollen
und ändert nichts in Azure). Anlegen wie in ai-ui: `az ad sp create-for-rbac --role 'Cognitive Services OpenAI User' --scopes <Gruppen-ID>`,
danach zusätzlich `az role assignment create --role Reader --assignee <appId> --scope <Gruppen-ID>`.
Das Secret läuft ab (bei ai-ui standardmäßig nach einem Jahr); vor Ablauf ein neues Secret in `.env` eintragen.

Zum Titel-Aufruf werden höchstens die ersten ca. 4.000 Zeichen des Inhalts an Azure gesendet; ohne Einrichtung,
bei Zeitüberschreitung (10 s) oder Fehlern wird lokal aus der ersten sinnvollen Zeile abgeleitet.

## MCP für Agenten

Mit `MCP_PASTEBIN_MCP_TOKEN` (mindestens 32 Zeichen; die bisherigen `PASTER_MCP_TOKEN` und `TRANSFER_MCP_TOKEN` gelten weiter) startet mcp-pastebin einen **zweiten, nicht
veröffentlichten Listener** (`:8102`, Pfad `/mcp`, zustandslos, offizielles Go-SDK). Das
[mcp-gateway](https://github.com/daknoblo/mcp-gateway) trägt es als Backend `mcp-pastebin` ein
(`http://mcp-pastebin:8102/mcp`, Token = `MCP_PASTEBIN_MCP_TOKEN`); Clients sehen die Tools als
`mcp-pastebin_search`, `mcp-pastebin_list`, `mcp-pastebin_list_groups`, `mcp-pastebin_get`, `mcp-pastebin_get_file`,
`mcp-pastebin_create` und `mcp-pastebin_upload_file`. Der Präfix kommt allein aus dem Backend-Namen im Gateway: Bis zur
Umstellung bleibt das Backend `transfer` (`http://transfer:8102/mcp`, Tools `transfer_*`) bzw. `paster` (`http://paster:8102/mcp`, Tools `paster_*`) gültig, der Dienst ist
unter allen drei Namen erreichbar. Ohne Token ist MCP aus.

- Agenten dürfen **lesen und anlegen**, nie löschen oder ändern; alle Agenten sehen alle Einträge.
- Text bis 4 MiB (`MCP_PASTEBIN_MCP_MAX_BYTES`, 1 Mio. Token Kontext ≈ 4 MB Text, Maximum 16 MiB); **Inhalte gehen im Klartext in den Modell-Kontext**
  und in die Protokolle des Clients.
- Dateien bis ca. 5,95 MiB (abgeleitet aus `MCP_PASTEBIN_MCP_MAX_BODY_BYTES`, Standard 8 MiB wie im Gateway) lädt `mcp-pastebin_upload_file` direkt hoch (Text oder base64 im Aufruf); das Ausgabelimit des Modells begrenzt zusätzlich.
  Einen Upload per Skript gibt es nicht mehr: Größere Dateien lädt der Owner selbst über die Weboberfläche hoch, der Agent sagt ihm das.
- Compose braucht nur `MCP_PASTEBIN_MCP_TOKEN` in der `.env`; Port 8102 bleibt unveröffentlicht.

Alle Tools, Limits, Sicherheitsmodell, Gateway-Eintrag und Owner-Schritte: [docs/mcp.md](docs/mcp.md).

## Development

```bash
npm ci
npm run build                  # rebuild committed CodeMirror/DOMPurify bundle
make check                     # gofmt check, vet, race tests, JS tests, static build
npx playwright install chromium
npm run test:e2e               # actual browser: clipboard, uploads, resume, CSP
docker build -t mcp-pastebin:smoke .
node --test scripts/container-smoke.test.mjs # bind/named volumes, permissions, stop/resume, read-only root
```

Node is only needed when rebuilding assets or running browser tests, not in the
runtime image. The CI verifies that generated assets match their sources.
Container smoke tests use rootful Docker and passwordless `sudo` (or run as root)
for deliberately misowned fixtures and cleanup; deployment needs no host
permission commands.

## Documentation

- [Configuration](docs/configuration.md)
- [Installation: Docker + Cloudflare Access](docs/installation.md)
- [Architecture and encryption](docs/architecture.md)
- [HTTP and resumable upload protocol](docs/api.md)
- [MCP für Agenten: Tools, Upload, Sicherheit](docs/mcp.md)

## Scope and limitations

This is a personal MVP, not a multi-user file service. There are no users,
public shares, file previews or automatic
passphrase rotation. If you enable AI titles, the first ~4,000 characters of new
text are sent to the endpoint you configured; leave it disabled for content that
must not leave your server. Search decrypts metadata into process memory at startup;
the expected collection is small. Rich text intentionally excludes scripts,
inline styling and embedded media; pasted images are removed and remote image
loading is blocked by CSP. Deletion is not secure
erasure of SSDs, snapshots or backups. Interrupted uploads remain resumable
until their file or entry is deleted or the entry expires.

The server is trusted: encryption protects stored data and backups, **not**
an attacker controlling the running server, its environment or the passphrase.
Do not treat AI-generated code as an independently audited cryptographic product.