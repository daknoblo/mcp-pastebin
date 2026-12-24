# Configuration

Application configuration uses environment variables with the `MCP_PASTEBIN_`
prefix. The names of the two predecessors remain supported for existing installations:
`PASTER_X` and `TRANSFER_X` for every `MCP_PASTEBIN_X`. Priority per setting: `MCP_PASTEBIN_X`, then
`PASTER_X`, then `TRANSFER_X` (a lower name is read only when the higher ones are unset).
The two secrets (`PASSPHRASE`, `MCP_TOKEN`, also their `_FILE` variants) are stricter: if two or more
names are set to **different** values, startup is refused with a message naming the
variables, never their values; identical values are accepted. The log names legacy variables
that are in use or shadowed (names only). Invalid values fail startup; there is no fallback to an unencrypted
mode. The Compose example sets only the required passphrase from `.env`, accepting
an old `PASTER_PASSPHRASE` or `TRANSFER_PASSPHRASE` there as well.
**Lost passphrase = lost data**; there is no reset or recovery key.

| Variable | App default | Image default | Description |
| --- | --- | --- | --- |
| `MCP_PASTEBIN_PASSPHRASE` | required unless `_FILE` is set | unset | Nonempty secret used to derive the encryption key. Prefer a long, unique random passphrase. Legacy: `PASTER_PASSPHRASE`, `TRANSFER_PASSPHRASE`. |
| `MCP_PASTEBIN_PASSPHRASE_FILE` | unset | unset | Optionally read the passphrase from a UTF-8 file, e.g. `/run/secrets/mcp_pastebin_passphrase`. One trailing LF or CRLF is removed; other whitespace is significant. Cannot be combined with `MCP_PASTEBIN_PASSPHRASE`. Legacy: `PASTER_PASSPHRASE_FILE`, `TRANSFER_PASSPHRASE_FILE`. |
| `MCP_PASTEBIN_ADDR` | `:8080` | app default | HTTP listen address. Use `127.0.0.1:8080` when running the binary locally. Published Docker ports need separate host-level access protection. |
| `MCP_PASTEBIN_DATA_DIR` | `/appdata` | app default | Persistent writable directory, prepared automatically for UID/GID 65532 by the image's init. Only one process may use it at a time. Its contents (`transfer.db`, `vault.json`, `blobs/`) keep their names across the rename. |
| `MCP_PASTEBIN_MAX_FILE_SIZE` | `5368709120` | app default | Maximum bytes **per file** (5 GiB). Positive integer, maximum 1 TiB. |
| `MCP_PASTEBIN_UPLOAD_TIMEOUT` | `15m` | app default | Maximum read duration of one upload request; minimum `1s`. Align proxy timeouts. |
| `MCP_PASTEBIN_CLEANUP_INTERVAL` | `1m` | app default | Interval for deletion of expired entries; minimum `1s`. Expired entries become inaccessible immediately and are also removed at startup. |
| `MCP_PASTEBIN_MCP_TOKEN` | unset (MCP off) | unset | Bearer token of the MCP endpoint, at least 32 visible ASCII characters (`openssl rand -hex 32`); shorter fails startup. **Without it there is no MCP listener.** Also `MCP_PASTEBIN_MCP_TOKEN_FILE`; not both. Legacy: `PASTER_MCP_TOKEN[_FILE]`, `TRANSFER_MCP_TOKEN[_FILE]`. See [MCP](mcp.md). |
| `MCP_PASTEBIN_MCP_ADDR` | `:8102` | app default | Address of the second, unpublished MCP listener (path `/mcp`). Never publish this port. |
| `MCP_PASTEBIN_MCP_MAX_BYTES` | `4194304` (4 MiB) | app default | Maximum text bytes created, and maximum bytes read per call by `get` and `get_file` (1 to 16777216); longer content is read in parts. 1M tokens of context are roughly 4 MB of text; created entries are additionally capped at 10 MiB. |
| `MCP_PASTEBIN_MCP_MAX_BODY_BYTES` | `8388608` (8 MiB) | app default | Request body limit of the MCP listener, matching the mcp-gateway (1 to 67108864). Must be at least `MCP_PASTEBIN_MCP_MAX_BYTES` plus 64 KiB, otherwise startup fails. `upload_file` accepts raw files up to `(limit − 64 KiB) / 4 × 3` bytes (6242304 at 8 MiB). |
| `MCP_PASTEBIN_MCP_READONLY` | `0` | app default | `1` removes the write tools `create` and `upload_file`. |
| `MCP_PASTEBIN_MCP_RATE_LIMIT` | `120` | app default | MCP requests per minute across all clients. |
| `MCP_PASTEBIN_MCP_HOSTS` | `mcp-pastebin,paster,transfer,localhost,127.0.0.1,::1` | app default | Allowed `Host` (and `Origin`) names without port, comma-separated. `paster` and `transfer` stay allowed so the gateway can keep an earlier service name. |
| `AZURE_RESOURCE_ID` | unset | unset | Optional. Resource ID of an Azure AI Foundry / Azure OpenAI account (`/subscriptions/…/providers/Microsoft.CognitiveServices/accounts/NAME`). **Enables Foundry mode** for AI titles (same variables as ai-ui); then the manual endpoint/API-key fields are unused. The account is the anchor: all OpenAI/AIServices accounts of its resource group are discovered as well (Reader on the group; without it only the anchor is used). |
| `AZURE_TENANT_ID` | unset | unset | Tenant of the service principal; required in Foundry mode. |
| `AZURE_CLIENT_ID` | unset | unset | Application (client) ID of the service principal; required in Foundry mode. |
| `AZURE_CLIENT_SECRET` | unset | unset | **Secret** of the service principal; required in Foundry mode, environment only, never stored, shown or logged. |
| `AZURE_ENDPOINT` | unset | unset | Optional override of the OpenAI-compatible endpoint of the anchor account only (`https://NAME.services.ai.azure.com/openai/v1`); must match the endpoints Azure reports for that account. Other accounts always use their own discovered endpoint. Without it the endpoint is read from the ARM metadata. |
| `TZ` | system timezone | `Europe/Berlin` | Server/log timezone; IANA timezone data is embedded in the binary. Does not change browser-local date display. |
| `TMPDIR`, `SQLITE_TMPDIR` | system defaults | `/appdata` | Keep fallback temporary files inside the writable volume. Override together with a custom `MCP_PASTEBIN_DATA_DIR`; SQLite temporary tables/sorts use memory. |

The `AZURE_*` variables are not validated at startup: a mistake disables AI titles (local
fallback) and is reported on the settings page, it never prevents the app from starting. Roles
and setup: README, section “KI-Titel”. The chosen deployment is stored in the encrypted settings.

`TRANSFER_AGENT_UPLOAD_URL` and `TRANSFER_UPLOAD_TOKEN_TTL` belonged to the removed agent script upload. If they are
still set they are ignored and only logged as a warning; startup is never refused. The former agent upload limit setting
is deleted from the encrypted settings when the data directory is opened.

Fixed protocol limits: 50 MiB per upload chunk, 10 MiB UTF-8 text per entry,
1024 bytes per title/filename (the title form conservatively allows 256
characters), 100 files per entry and 1000 entries per bulk-delete request.
The upload chunk size is advertised by `/api/config`.

Entries without an expiry are never automatically deleted. Incomplete uploads
also remain until explicitly removed or until their parent entry expires.
Changing retention configuration does not silently remove permanent entries.
The expiry picker uses the browser's local timezone and transmits an absolute
UTC timestamp; display follows the browser's locale/timezone.

The image starts `/container-init` as root to prepare `MCP_PASTEBIN_DATA_DIR` (or the legacy `PASTER_DATA_DIR` and `TRANSFER_DATA_DIR`)
automatically, including Docker-created bind mounts and named volumes.
It recursively sets UID/GID 65532, mode 0700 for directories and 0600 for regular
files; symlinks, hard links and special files are rejected without following them.
It clears supplementary groups, sets GID/UID 65532 and replaces itself with the
nonroot app. No manual directory creation or ownership commands are needed.
An explicit nonroot `user:` skips preparation and preserves that UID/GID, so its
mount must already be writable; an unwritable directory still fails startup clearly.
The image writes only
under `/appdata` and works with an optional read-only root filesystem, without
a `/tmp` tmpfs. Uploads do not use multipart parsing: their encrypted atomic
temporary files live beside the destination chunks and are recovered at startup.
SQLite database/WAL files also live under `/appdata`.

The HTTP shutdown deadline is five seconds. At the deadline, connections close;
the app waits for handlers to finish before closing SQLite. Incomplete chunks
do not advance the saved offset and can be resent. No Compose
`stop_grace_period` override is needed: the container smoke test verifies shutdown
and database close in less than eight seconds, within Docker's default ten seconds.

`CF-Connecting-IP` is parsed as an IP address for HTTP logs only, with the direct
remote address as fallback. It is never authentication, authorization, a
trusted proxy decision or a rate-limit bypass. HTTP lines carry status and
`duration_ms`; successful requests for `/`, `/healthz` and assets are not logged. Logs omit request bodies, search
queries, passphrases, titles and filenames.

`mcp-pastebin -version` prints linker-supplied version/commit/date.
`mcp-pastebin -healthcheck` checks the local `/healthz` endpoint without loading the
passphrase or opening the database. Docker invokes it through `/container-init`,
which only drops privileges for probes and leaves the live data directory alone.
