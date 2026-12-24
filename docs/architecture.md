# Architecture and encryption

## Structure

`cmd/mcp-pastebin` loads configuration, opens the vault/store, runs expiry cleanup
and serves HTTP. `internal/config`, `vault`, `store`, `render`, `web` and
`version` keep responsibilities separate. The Go runtime is CGO-free, including
`modernc.org/sqlite`; Docker cross-compiles the app and the small `container-init`
binary per architecture. The init prepares data-mount ownership as root, rejects
links and special files, then clears groups, drops to UID/GID 65532 and uses
`exec` to make the nonroot app PID 1. An explicit nonroot container user bypasses
preparation.

The owner repositories' `cmd/` + `internal/`, embedded assets, `docs/`, distroless
runtime with a non-root app, version ldflags and GHCR channels are retained. The small
single-page shell uses standard `html/template` and plain CSS instead of adding
templ/Tailwind generation; the only JavaScript build is the committed
CodeMirror/DOMPurify bundle. All dependencies run locally, without a CDN.

SQLite stores only a random entry ID and an encrypted JSON payload. Every
payload contains title, type, raw content, language, group, timestamps, expiry and
attachment metadata. Metadata is decrypted at startup into a process-local map.
Search examines that map, using visible text for rich HTML. Sort/list responses
project summaries rather than returning all source contents.

Groups are separate encrypted rows (`groups` table; name and creation time,
AAD `group:<id>`); an entry only stores its `group_id`. Application settings such
as the AI endpoint, including its API key, are encrypted rows in a `settings`
table (AAD `setting:<name>`) under the same vault key. Both tables are created
on startup; databases from earlier versions need no data migration: entries
without `group_id` simply belong to “Ohne Gruppe”, and a `group_id` whose group
no longer exists is treated the same way. Deleting a group rewrites its entries
and removes the group in one SQLite transaction, so entries are never lost.

## Format detection and editing

`internal/detect` guesses Markdown, source code (with language) or plain text from
content. Its language rules (`rules.json`) and test cases (`cases.json`) are shared
with the browser (`internal/web/src/detect.js`, bundled by esbuild), and both
implementations run the same cases, so the live detection in the form and the server
fallback for `type: "auto"` agree. Rich text is decided in the browser only, from
formatted clipboard HTML. `PUT /api/entries/<id>` (`Store.Update`) overwrites the
editable fields of an entry, re-encrypts it and sets `modified`; the in-memory search
map reads the stored entries, so it follows the new content at once.

## MCP for agents

`internal/mcpserver` runs a second, unpublished listener (`MCP_PASTEBIN_MCP_ADDR`) in the same
process, because only one process can hold the store lock and the key. It serves the
official Go SDK over stateless Streamable HTTP and is started only when
`MCP_PASTEBIN_MCP_TOKEN` (or the legacy `PASTER_MCP_TOKEN`/`TRANSFER_MCP_TOKEN`) is set. Tools read the same in-memory entry map as the web UI and
write through `store.Create`. Tool names have no namespace; the mcp-gateway prefixes them
(`mcp-pastebin_search` with the gateway backend `mcp-pastebin`).

`upload_file` takes files up to about 5.95 MiB inside the tool call (limit derived from the request body
limit) and stores them as a *pending* entry that is completed only when all bytes are written; a failure removes it
again, and any pending entries left by a crash are swept at startup. Larger files are uploaded by the owner in
the web UI. There is no agent upload ticket or script path (removed 2026-12-16). See [MCP](mcp.md).

## Optional AI titles

Title proposals are made server-side only (CSP keeps the browser on `'self'`).
The settings page stores provider (`openai` = OpenAI-compatible chat
completions with `Authorization: Bearer`, `azure` = Azure OpenAI deployment with
`api-key` and an API version, `foundry` = Azure AI Foundry `/openai/v1` with
`api-key`), endpoint URL, model/deployment and API key. The key is encrypted and
never sent back to the browser; it is reused only if provider and endpoint are
unchanged, and redirects are refused so it cannot be forwarded to another host.
The endpoint is chosen by the owner, so loopback and private networks (local
model servers) are allowed, but link-local, unspecified and multicast targets
(e.g. cloud metadata at 169.254.169.254) are refused at connect time.
With `AZURE_RESOURCE_ID` set (Foundry mode, `internal/foundry`) the connection comes from
the environment instead: a client-credentials token per scope (ARM, Cognitive Services; cached
until shortly before expiry) authorizes the ARM metadata calls and the chat request.
`AZURE_RESOURCE_ID` anchors one account; like ai-ui, discovery also lists all OpenAI/AIServices
accounts of its resource group (ARM “Accounts – List By Resource Group”, needs Reader on the
group; other kinds are skipped) and reads endpoint and paginated deployments of each account
(`internal/foundry/group.go`: at most 4 in parallel, per-request and overall time limits, retries
for transient errors, pagination only within the same listing path on the ARM host). A refused
group listing or a failing account never aborts: the anchor and the last good data stay and a
warning is shown. A deployment is identified by account + name; the selection (on/off, account,
deployment) is stored next to the untouched manual fields, and a legacy selection without account
is bound to the anchor or to the unique account holding the name. The chat request goes to the
endpoint of the account that holds the deployment (`Client.Resolve`). A pinned `AZURE_ENDPOINT`
applies to the anchor account only and must match the endpoints it reports. The inference token
is only issued for endpoints ARM reported for an account of the group (`Client.Authorize`) and
never sent to other hosts; error texts are derived from status codes only, never from remote bodies.
Which deployments are selectable is decided like in ai-ui by an explicit model profile
table (`modelProfiles`, `internal/foundry/catalog.go`; ARM capabilities are only a hint
because new models omit them). New models must be added to that table. GPT-6.x, GPT-5.5
and GPT-5.6 models (`foundry.UsesResponses`) are called via the Responses API
(`/openai/v1/responses`, lowest reasoning effort, no temperature), all others via Chat
Completions; the model behind the saved deployment is looked up in the discovery snapshot (after a restart only its account is read).
A request sends a system prompt plus at most the first 4,000 characters of the
content, has a 10-second timeout and at most two run concurrently. Content is
never logged. When no endpoint is configured, it is busy, times out or fails, a
local heuristic (first meaningful line or Markdown heading, at most 60
characters) is used without an error. Because content leaves the server, the
feature is off until configured and enabled.

Each attachment is a directory named by a random 128-bit hexadecimal ID;
encrypted upload chunks are numbered inside it. Original filenames never
become filesystem paths. Entry IDs are independently random 128-bit values.

## Key derivation and verification

On the first start in an empty data directory:

1. Generate a random 32-byte salt.
2. Derive a 32-byte key using **Argon2id**, version-1 parameters fixed at
   **64 MiB memory, 3 passes and 4 lanes**.
3. Encrypt a known verification value with AES-256-GCM and an independent
   random 96-bit nonce; bind it to the `vault:verification:v1` context.
4. Persist the version, salt and verification ciphertext in `vault.json`,
   atomically and with restrictive permissions.

Every later start verifies the passphrase before opening SQLite or serving
HTTP. A missing passphrase, wrong passphrase, corrupted header or missing header
over an existing store fails closed. A filesystem lock rejects a second process.

Metadata uses AES-256-GCM with a fresh random 96-bit nonce per update and AAD
`entry:<id>`. This prevents undetected modification or swapping of entries.
The key is never written to the data volume.

**There is no passphrase reset or rotation in the MVP. Lost passphrase = lost
data.** Never delete `vault.json` to “reset” an existing installation. Store its
passphrase separately from backups. Choosing a different passphrase requires an
explicit future migration/export, not changing an environment variable.

The project was renamed from *transfer* via *paster* to *mcp-pastebin*, but the format identifiers
stay byte-for-byte as written: the verification value, key-derivation and frame/stream context
strings begin with `transfer:` and the database file is `transfer.db`. They are part of the
on-disk format, so changing them would make existing data unreadable and break rollback to
the previous builds. The `X-Paster-Request` and `X-Transfer-Request` headers are still accepted next to `X-Mcp-Pastebin-Request`.

## Bounded-memory authenticated file streams

The internal stream format is versioned `TRS1`; it is not intended as a public
interchange format. Each uploaded chunk is independently encrypted:

- A fresh random 32-byte stream salt derives a per-stream key using
  HMAC-SHA-256 of the master key and the domain-separated stream context.
- AES-256-GCM encrypts frames of at most 1 MiB. A 96-bit nonce encodes a
  monotonically increasing 64-bit frame counter; unique per-stream keys
  prevent nonce reuse across chunks.
- AAD binds every frame to the file ID, upload chunk index and final/data flag.
  Frame lengths are bounded and authenticated by GCM's ciphertext length.
- A mandatory authenticated empty final frame detects truncation. Reordered,
  duplicated, swapped, modified or trailing frames are rejected.
- Decryption withholds the last plaintext frame until the next frame/final
  marker authenticates. A corrupt final marker therefore cannot produce a
  successful complete-length HTTP download.

Memory use for encryption/decryption is bounded to a few MiB independently of
file size; neither upload nor download buffers a whole file. Plaintext is never
written to application temporary files. Browser chunks are 50 MiB, under
Cloudflare's 100-MB request limit, and each server frame is much smaller.

This deliberately small framing construction has tests for corruption, ordering,
context substitution, truncation and boundaries, but **has not undergone an
independent cryptographic audit**. It is not end-to-end encryption: the server
can decrypt, render Markdown and search.

## Durability, resume and deletion

Upload requests use an exact expected offset and chunk size. A chunk is streamed
to a mode-0600 temporary **encrypted** file, fsynced, atomically renamed, and its
directory fsynced before the new offset is committed in SQLite. SQLite uses
WAL and `synchronous=FULL`, with temporary tables/sorts in memory. All database,
WAL and encrypted atomic temporary files stay under the data directory; no
multipart parser writes plaintext to `/tmp`. Aborted requests do not advance the offset.
Lost responses are resolved by fetching current metadata, not appending again.

A chunk is received without holding the store lock; only its commit is exclusive.
If two requests send the same chunk, the first to finish wins and the other gets 409.

Startup removes temporary files, restores partial-upload offsets and compares the
blobs with the database. A missing or empty `transfer.db` next to existing data
refuses startup. Blobs the database does not know (for example after restoring an
older database) are never deleted at once but set aside in `blobs/.orphaned` for 30
days. Files with missing committed chunks are marked as damaged and cannot be
downloaded; everything else stays usable. The log reports all of this. Completed zero-byte files need no data chunks.
An explicit completion call checks the persisted size; incomplete files cannot
be downloaded. Completed files are immutable. Failed chunks may be resent at
their unchanged offset, without rewriting previously acknowledged chunks.

Deletion first commits an encrypted tombstone, removes attachment directories,
then removes metadata. Failures are reported and retried by cleanup/startup;
deleted entries never reappear in the interface. Expired entries are hidden
on every read and physically removed by cleanup, including after downtime.
Running downloads and backups are counted per file instead of holding a lock, so a
slow client never blocks anything else. Deleting such a file hides it at once; its
chunks leave the disk after the last reader (at the next cleanup).

## Rendering, source fidelity and browser security

Raw code/text is stored as supplied: no trimming, newline normalization,
indentation cleanup or formatting. The browser editor maintains original source
separately from CodeMirror's normalized display model; unchanged and pasted
mixed CRLF/LF/CR sequences, UTF-8 BOM, tabs and trailing spaces survive. On edits,
new keyboard-inserted line breaks follow the source's first newline convention;
untouched sequences remain unchanged. Source import requires valid UTF-8.
Raw downloads/copy use original content, never highlighted HTML or line numbers.

Goldmark renders GFM; Chroma highlights code; bluemonday sanitizes rendered
output and sanitizes rich HTML **before storage**. DOMPurify also sanitizes
pasted rich HTML before insertion into the browser DOM and re-sanitizes rendered
HTML as defense in depth. Scripts, unsafe HTML and inline styling are removed;
pasted media are removed and remote image loading is blocked by CSP.

All JS/CSS comes from Go `embed`. Scripts are external and same-origin; there
are no inline scripts or event handlers. CodeMirror needs a per-response nonce
for its dynamically generated style elements and `style-src-attr 'unsafe-inline'`
for cursor/scroll geometry. This is a narrowly documented **CSS-only**
exception; `script-src` does not permit inline code, eval or remote hosts.
`frame-ancestors 'none'`, `nosniff`, no-referrer, a restrictive permissions policy
and no-store responses are set. Mutation requests require a custom header and
reject foreign origins/cross-site fetches; CORS is not enabled.

## Threat model and backups

Encryption protects copied disks/volumes and offline backups without the
passphrase. Random IDs, file/chunk counts, ciphertext sizes, filesystem
timestamps and access patterns are not concealed. SQLite headers/schema and
WAL structure are visible, but all sensitive payloads are ciphertext.

The running server holds decrypted metadata/keys in RAM. Root access,
process/environment access, swap, core dumps or a compromised app can reveal
them; use host hardening and encrypted disks/swap where needed. Docker Secrets
is a secret-delivery mechanism, not protection from the host administrator.
TLS and **Cloudflare Access for every path** protect transport/access.

Deleting data is not secure erasure on SSDs or snapshots. Old encrypted values
may remain in SQLite free pages/WAL or backups. Back up the entire stopped data
volume, including `vault.json`, database and blobs, or use `/api/backup`; keep the
passphrase separately. Never restore only the database or only the blob directory.
