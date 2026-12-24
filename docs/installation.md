# Installation: Docker + Cloudflare Access

## Prerequisites and access boundary

- Linux VPS, Docker Engine/Compose, amd64 (arm64 also supported).
- An HTTPS reverse proxy or Cloudflare Tunnel forwarding to port 8080.
- Proxied Cloudflare DNS record and **Cloudflare Access self-hosted application**
  covering the **whole hostname and every path**, allowing only your identity.
- Prevent access to the origin except through Cloudflare: firewall the public
  origin to Cloudflare's published proxy ranges (keep those updated), use
  authenticated origin pulls where appropriate, or use a Cloudflare Tunnel.
  Merely hiding a DNS record does not protect the origin.

There is **no app login**, public share mode, authentication cookie or API key.
Raw/API/download endpoints require exactly the same external Access protection
as the UI. Do not exempt `/api`, `/raw`, `/download` or assets from Access.
The example binds the host port only to `127.0.0.1:8101`, suitable for a same-host
proxy/tunnel. A containerized reverse proxy attached to the external
`docker_global` network reaches the app at `mcp-pastebin:8080` (the former names
`paster` and `transfer` stay as network aliases), not its own loopback.
Do not expose that network or port through an unprotected proxy route.

## Compose setup

Copy `deploy/docker-compose.example.yml` to your deployment directory as
`compose.yml`. Create a private `.env` containing the passphrase:

```bash
umask 077
printf 'MCP_PASTEBIN_PASSPHRASE=%s\n' "$(openssl rand -base64 48)" > .env
chmod 0600 .env
```

Alternatively copy `.env.example` to `.env` and fill in `MCP_PASTEBIN_PASSPHRASE`.
Back up the passphrase **separately** and securely: **lost passphrase = lost
data**, with no reset or recovery key. Do not overwrite an existing deployment's
`.env` with a newly generated passphrase. Environment variables are visible to
the Docker/host administrator; keep `.env` private and out of version control.
The required-variable expression makes Compose fail clearly if it is missing
or empty. Avoid sharing the output of `docker compose config` without `--quiet`,
since it includes the resolved passphrase.

Ensure the external proxy network exists, then start Compose.
**No manual creation or ownership changes are needed for `./appdata`.**

```bash
docker network inspect docker_global >/dev/null 2>&1 || docker network create docker_global
docker compose config --quiet
docker compose up -d
docker compose logs -f mcp-pastebin
```

Docker creates a missing bind-mount directory as root. The image therefore starts
the small Go `/container-init` as root: it creates the configured data directory
if needed, recursively assigns UID/GID 65532 and sets directories to 0700 and
regular files to 0600. It uses rooted filesystem operations, refuses symlinks,
hard-linked files and special files, and never follows links while preparing data.
It then clears supplementary groups, sets GID and UID to 65532 and uses `exec`
to replace itself with `/app/mcp-pastebin`. The app is the nonroot PID 1; there is no
root server, shell or long-running init process.

An explicit nonroot `user:` bypasses mount preparation and preserves that
identity; in that optional mode, provide a directory already writable by the
chosen UID. The app still checks writability and reports configuration errors.
Do not delete data to fix an ownership or unsafe-file startup error.
Attach your reverse proxy to `docker_global` separately; the example supplies
no proxy-specific labels and needs no secret mount. Named volumes work with
the same automatic preparation.

The image is distroless: no shell/curl. Its embedded healthcheck invokes
`/container-init -healthcheck`, which drops privileges without walking or changing
the running server's data and executes the app's local HTTP probe.
The health endpoint is `/healthz`. `docker compose ps`
shows readiness. Missing/wrong passphrases prevent startup before any HTTP listener.

All writable state, including encrypted upload temporary files and SQLite/WAL,
stays under `/appdata`; SQLite temporary tables/sorts use memory. The image sets
`TMPDIR`/`SQLITE_TMPDIR` to `/appdata`, with `TZ=Europe/Berlin` and embedded timezone
data. The app already defaults to port 8080, 5 GiB per file, a 15-minute upload
read timeout and one-minute cleanup; see the [defaults table](configuration.md).
No writable root or `/tmp` tmpfs is needed: optional `read_only` and
`no-new-privileges` hardening work with the writable data mount. Do not drop
`CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETUID` or `SETGID` from the default root init; dropping all
capabilities requires an explicit nonroot `user:` and an already writable mount.
No `stop_grace_period` override is needed: the app gives
active HTTP requests up to **five seconds**, then closes remaining connections,
waits for interrupted upload handlers and closes the database. This leaves
headroom within Docker's default **ten-second** stop window; the container smoke
test requires shutdown, including SQLite close, in less than eight seconds.
Interrupted chunks remain resumable from the last acknowledged offset.

### Optional passphrase file

`MCP_PASTEBIN_PASSPHRASE_FILE` remains supported instead of the environment secret.
Remove `MCP_PASTEBIN_PASSPHRASE` from the service environment and mount a secret file
read-only, e.g. at `/run/secrets/mcp_pastebin_passphrase`. With rootful local Compose,
file-backed secrets are bind mounts: `uid`, `gid` and `mode` declarations do not
remap host ownership. The actual file must be readable by UID 65532, for example
host owner 65532:65532 and mode 0400 (map the host UID for rootless/user namespaces).
Never set both passphrase variables. A permission-denied startup is an error to
fix, not a reason to run the application as root.

## Upload limits and timeouts

Cloudflare's 100-MB request limit does **not** prevent a 5-GiB file: the browser
sends exact 50-MiB PUT chunks. Upload sessions/acknowledged offsets survive app
restarts, connection failures and browser reloads.

Every reverse proxy must allow request bodies of at least the **50-MiB chunk
size** advertised by `/api/config`.
Prefer **no body-buffering middleware at all**: buffering to proxy temporary
files could otherwise put plaintext on the proxy's disk. Disable request-body
logging/capture and search-query logging in every proxy. If infrastructure imposes another body limit,
allow at least 60 MiB per request; the app still enforces 50-MiB chunks.

Align proxy/client/backend read timeouts with the application's default
**15-minute per-chunk read limit** when the infrastructure allows it. Review
write/idle/server-forwarding timeouts and other load balancer limits as well.
Preserve the original `Host`/`Origin` relationship for same-origin mutation
checks and support streaming PUT uploads and downloads. Configure TLS, domain
routing and Access in the chosen proxy/Cloudflare, not in the app's Compose.
The app has no global write timeout
so large downloads can stream; upload read deadlines remain bounded.

If Cloudflare or another proxy interrupts a request sooner, completed chunks
remain intact. Re-authenticate if Access has expired, reopen the saved entry
and select the same original file again. Progress resumes from the last
acknowledged chunk, not from the unacknowledged byte within a chunk.

## Cloudflare and browser settings

- Use Full (strict) origin TLS, an Access allow policy for your identity and
  strong identity-provider authentication.
- Bypass Cloudflare caching for the **entire app hostname**, not just HTML.
  The application sends `Cache-Control: no-store`; do not override it.
- Disable Rocket Loader and script/HTML rewriting on this hostname, since they
  can conflict with the strict CSP and module bundle.
- Use HTTPS for Clipboard APIs; `http://localhost` is supported for development.
- Do not add a competing CSP that blocks the response nonce or editor styles.
- Keep the origin inaccessible outside your trusted proxy path even if the
  source IP appears to be Cloudflare. `CF-Connecting-IP` is logging only.

## Backups, restore and updates

**While the app runs:** settings page, “Sicherung herunterladen”, or on the host

```bash
curl -fsS http://127.0.0.1:8101/api/backup -o mcp-pastebin-backup.tar
```

The archive is a consistent snapshot. Its contents stay encrypted and need the same
passphrase. To restore: stop the app, unpack the archive into an **empty** `appdata`
directory (`tar -xf mcp-pastebin-backup.tar -C appdata`), start the app and check
the log line `Datenbestand geöffnet` for the expected number of entries.

**Filesystem copy instead:** stop the app first, then copy/archive the **entire data
volume** as a consistent unit (including `vault.json`, `transfer.db` (the database keeps this file name after the renames), any WAL
sidecars and `blobs/`). Start it again afterward. A live file-by-file copy can
mix database and chunk generations and is not a supported backup strategy.

Store the passphrase separately from the encrypted archive. Test a restore into
an isolated private deployment using the same passphrase and correct ownership.
A missing or empty `transfer.db` next to existing files refuses startup instead of
starting empty. If the log warns about a new, empty data set on an existing
installation, stop at once: the mount or directory is wrong.
Never initialize a new empty volume over an expected existing data path just
because a startup check fails; inspect logs/mounts and restore a valid backup.

The number in `internal/version/VERSION` is the version; every new number on `main`
becomes a GitHub release and an image tag `X.Y.Z`. Footer, log and MCP show `vX.Y.Z`.
Pin a tested release/digest for production. Before updates, back up data and
secret, review release notes, then:

```bash
docker compose pull
docker compose up -d
docker compose ps
docker compose logs --tail=50 mcp-pastebin
```

Do not run two app replicas against the same directory. There is deliberately
no automatic migration to a new passphrase, recovery key or password reset.

## Upgrading from transfer or paster

The project was called **transfer**, then briefly **paster**, and is now **mcp-pastebin**. The renames
change names, not data. `./appdata` (`vault.json`, `transfer.db`, `blobs/`, `.lock`) is used exactly as
it is: no copying, renaming, re-initialization or re-encryption, so entries, files and links stay intact.
The same passphrase unlocks the same data. Only **one** container may use the
directory: stop the old container before starting the new one, and never run both.

### Settings

- `MCP_PASTEBIN_<NAME>` replaces `PASTER_<NAME>` and `TRANSFER_<NAME>` one to one (for example
  `MCP_PASTEBIN_PASSPHRASE`, `MCP_PASTEBIN_MCP_TOKEN`, `MCP_PASTEBIN_DATA_DIR`, with `_FILE` variants where they
  existed). The old names (including `PASTER_PASSPHRASE`, `TRANSFER_PASSPHRASE`, `TRANSFER_MCP_TOKEN`)
  keep working without any change; the log lists the legacy names in use.
- Priority: `MCP_PASTEBIN_*`, then `PASTER_*`, then `TRANSFER_*`. If a **secret** (passphrase, MCP token) is
  set to different values under several names, startup is refused; the error names the
  variables, never the values. Remove the stale ones.
- The image sets no `*_ADDR`/`*_DATA_DIR` defaults (they would override old settings); the app defaults are the
  same `:8080` and `/appdata`.

### Switch (same data, same `.env`)

1. Back up the stopped data directory (see above), keeping the passphrase safe.
2. `docker compose down` in the **old** deployment directory (the old container is
   named `transfer` or `paster`; a renamed service would otherwise leave it running).
3. Replace `compose.yml` with the new `deploy/docker-compose.example.yml` (service and
   container `mcp-pastebin`, image `ghcr.io/daknoblo/mcp-pastebin:latest`; pin a tag or digest for production),
   keeping `./appdata:/appdata`,
   `127.0.0.1:8101:8080`, the network `docker_global` and your `.env`. The example reads
   `MCP_PASTEBIN_PASSPHRASE` and falls back to an old `PASTER_PASSPHRASE` or `TRANSFER_PASSPHRASE` (likewise the MCP token),
   so `.env` needs no edit.
   *Smallest alternative:* keep your old `compose.yml` and only change its `image:` to
   `ghcr.io/daknoblo/mcp-pastebin:latest`; service/container keep their old name.
4. `docker compose config --quiet && docker compose up -d && docker compose logs --tail=20`.
   Expect `mcp-pastebin gestartet`; legacy names appear as warnings.
5. Check the entries list, an existing text entry, an edit, and a file download.

Optional later: rename `.env` keys to `MCP_PASTEBIN_PASSPHRASE`/`MCP_PASTEBIN_MCP_TOKEN` (same values)
and delete the `PASTER_*`/`TRANSFER_*` lines.

### Gateway and MCP

The MCP listener stays `:8102`, unpublished. The example Compose gives the service
the network aliases `paster` and `transfer`, so the gateway keeps working with
`http://transfer:8102/mcp` (backend `transfer`, tools `transfer_search`, …) or `http://paster:8102/mcp`
(backend `paster`, tools `paster_search`, …) and can later
move to `http://mcp-pastebin:8102/mcp` (backend `mcp-pastebin`, tools `mcp-pastebin_search`, …). The
tool prefix is added by the gateway from the backend name; mcp-pastebin never adds one,
so there is no double prefix. Change the gateway only after the new container runs;
use one backend name at a time, as all names point to the same service and would list
duplicate tools. The `Host` names `mcp-pastebin`, `paster` and `transfer` are accepted by default; a custom
`MCP_PASTEBIN_MCP_HOSTS` must list the names the gateway uses.

### Roll back

`docker compose down`, restore the previous `compose.yml` and image
(`ghcr.io/daknoblo/paster:<tag>` or `ghcr.io/daknoblo/transfer:<tag>`/`:latest`; both old packages are kept, but no longer updated),
`docker compose up -d`. Data written
after the switch (new entries, edits, uploads) is readable and editable by the old
builds, because the on-disk format did not change; verified with builds of both predecessors. Keep the old `PASTER_*`/`TRANSFER_*`
values in `.env` while you may still roll back; the old builds ignore `MCP_PASTEBIN_*`.
