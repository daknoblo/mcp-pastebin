# Configuration

Application configuration uses environment variables with the `TRANSFER_`
prefix. Invalid values fail startup; there is no fallback to an unencrypted
mode. The Compose example sets only the required passphrase from `.env`.
**Lost passphrase = lost data**; there is no reset or recovery key.

| Variable | App default | Image default | Description |
| --- | --- | --- | --- |
| `TRANSFER_PASSPHRASE` | required unless `_FILE` is set | unset | Nonempty secret used to derive the encryption key. Prefer a long, unique random passphrase. |
| `TRANSFER_PASSPHRASE_FILE` | unset | unset | Optionally read the passphrase from a UTF-8 file, e.g. `/run/secrets/transfer_passphrase`. One trailing LF or CRLF is removed; other whitespace is significant. Cannot be combined with `TRANSFER_PASSPHRASE`. |
| `TRANSFER_ADDR` | `:8080` | `:8080` | HTTP listen address. Use `127.0.0.1:8080` when running the binary locally. Published Docker ports need separate host-level access protection. |
| `TRANSFER_DATA_DIR` | `/appdata` | `/appdata` | Persistent writable directory, prepared automatically for UID/GID 65532 by the image's init. Only one process may use it at a time. |
| `TRANSFER_MAX_FILE_SIZE` | `5368709120` | app default | Maximum bytes **per file** (5 GiB). Positive integer, maximum 1 TiB. |
| `TRANSFER_UPLOAD_TIMEOUT` | `15m` | app default | Maximum read duration of one upload request; minimum `1s`. Align proxy timeouts. |
| `TRANSFER_CLEANUP_INTERVAL` | `1m` | app default | Interval for deletion of expired entries; minimum `1s`. Expired entries become inaccessible immediately and are also removed at startup. |
| `TRANSFER_MCP_TOKEN` | unset (MCP off) | unset | Bearer token of the MCP endpoint, at least 32 visible ASCII characters (`openssl rand -hex 32`); shorter fails startup. **Without it there is no MCP listener and no agent upload API.** Also `TRANSFER_MCP_TOKEN_FILE`; not both. See [MCP](mcp.md). |
| `TRANSFER_MCP_ADDR` | `:8102` | app default | Address of the second, unpublished MCP listener (path `/mcp`). Never publish this port. |
| `TRANSFER_MCP_MAX_BYTES` | `4194304` (4 MiB) | app default | Maximum text bytes read or created through MCP and read by `get_file` (1 to 16777216). 1M tokens of context are roughly 4 MB of text; created entries are additionally capped at 10 MiB. |
| `TRANSFER_MCP_MAX_BODY_BYTES` | `8388608` (8 MiB) | app default | Request body limit of the MCP listener, matching the mcp-gateway (1 to 67108864). Must be at least `TRANSFER_MCP_MAX_BYTES` plus 64 KiB, otherwise startup fails. `upload_file` accepts raw files up to `(limit − 64 KiB) / 4 × 3` bytes (6242304 at 8 MiB). |
| `TRANSFER_MCP_READONLY` | `0` | app default | `1` removes the write tools `create`, `upload_file` and `prepare_upload`. |
| `TRANSFER_MCP_RATE_LIMIT` | `120` | app default | MCP requests per minute across all clients. |
| `TRANSFER_MCP_HOSTS` | `transfer,localhost,127.0.0.1,::1` | app default | Allowed `Host` (and `Origin`) names without port, comma-separated. |
| `TRANSFER_AGENT_UPLOAD_URL` | unset | unset | Base URL of the mcp-gateway upload route for this backend (e.g. `https://mcp-gateway-cloud.ddf6.de/upload/transfer`), used to build the curl script of `prepare_upload`; absolute `http(s)` URL without credentials, query or fragment. Without it `prepare_upload` reports that gateway upload is not set up. |
| `TRANSFER_UPLOAD_TOKEN_TTL` | `30m` | app default | Lifetime of an agent upload ticket; each accepted chunk extends it by this time. Minimum `1s`. |
| `AZURE_RESOURCE_ID` | unset | unset | Optional. Resource ID of an Azure AI Foundry / Azure OpenAI account (`/subscriptions/…/providers/Microsoft.CognitiveServices/accounts/NAME`). **Enables Foundry mode** for AI titles (same variables as ai-ui); then the manual endpoint/API-key fields are unused. |
| `AZURE_TENANT_ID` | unset | unset | Tenant of the service principal; required in Foundry mode. |
| `AZURE_CLIENT_ID` | unset | unset | Application (client) ID of the service principal; required in Foundry mode. |
| `AZURE_CLIENT_SECRET` | unset | unset | **Secret** of the service principal; required in Foundry mode, environment only, never stored, shown or logged. |
| `AZURE_ENDPOINT` | unset | unset | Optional override of the OpenAI-compatible endpoint (`https://NAME.services.ai.azure.com/openai/v1`); must match the endpoints Azure reports for the resource, locked in the UI. Without it the endpoint is read from the ARM metadata. |
| `TZ` | system timezone | `Europe/Berlin` | Server/log timezone; IANA timezone data is embedded in the binary. Does not change browser-local date display. |
| `TMPDIR`, `SQLITE_TMPDIR` | system defaults | `/appdata` | Keep fallback temporary files inside the writable volume. Override together with a custom `TRANSFER_DATA_DIR`; SQLite temporary tables/sorts use memory. |

The `AZURE_*` variables are not validated at startup: a mistake disables AI titles (local
fallback) and is reported on the settings page, it never prevents the app from starting. Roles
and setup: README, section “KI-Titel”. The chosen deployment is stored in the encrypted settings.

The size limit for agent uploads (default 100 MiB, at most `TRANSFER_MAX_FILE_SIZE`) is
not an environment variable: it lives in the encrypted settings and is changed on the
settings page. It applies only to uploads started through MCP.

Fixed protocol limits: 50 MiB per upload chunk, 10 MiB UTF-8 text per entry,
1024 bytes per title/filename (the title form conservatively allows 256
characters), 100 files per entry and 1000 entries per bulk-delete request.
The upload chunk size is advertised by `/api/config`.

Entries without an expiry are never automatically deleted. Incomplete uploads
also remain until explicitly removed or until their parent entry expires.
Changing retention configuration does not silently remove permanent entries.
The expiry picker uses the browser's local timezone and transmits an absolute
UTC timestamp; display follows the browser's locale/timezone.

The image starts `/container-init` as root to prepare `TRANSFER_DATA_DIR`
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
trusted proxy decision or a rate-limit bypass. Logs omit request bodies, search
queries, passphrases, titles and filenames.

`transfer -version` prints linker-supplied version/commit/date.
`transfer -healthcheck` checks the local `/healthz` endpoint without loading the
passphrase or opening the database. Docker invokes it through `/container-init`,
which only drops privileges for probes and leaves the live data directory alone.
