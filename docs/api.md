# HTTP API and resumable uploads

Every endpoint is private behind your external access boundary. There is no
application authentication or sharing token. JSON/text responses use no-store.
All mutation requests need `X-Mcp-Pastebin-Request: 1` (the former `X-Paster-Request: 1` and `X-Transfer-Request: 1` are still accepted); browser requests must also
be same-origin. JSON bodies need `Content-Type: application/json`.
Errors are JSON `{"error":"German message"}` with an appropriate non-2xx status.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/healthz` | 204 while HTTP is ready |
| GET | `/api/config` | Maximum file/content sizes, chunk size and version |
| GET | `/api/entries?q=…&sort=created&order=desc&group=…` | Summaries plus actual `disk_usage` in bytes; sort `created`, `expires`, `size`, `type`; `asc`/`desc`. `group` is empty (all), `none` (without group) or a group ID; search and sort apply within it. Also returns `groups` (with live `count`), `ungrouped` and `total` for the tabs |
| POST | `/api/entries` | Create `{title,type,content,language,group_id,expires}`; type `code`, `markdown`, `rich`, `text`, `files` or `auto`; optional existing `group_id`; nullable RFC3339 expiry. `auto` detects the format from the content on the server: Markdown, code (with its `language`), otherwise text; blank content becomes `files`. The browser form detects live and sends the resolved type (it alone can tell clipboard HTML, which becomes `rich`) |
| PUT | `/api/entries/<id>` | Replace title, type, content, language, group and expiry (same body and `auto` handling as create); files stay and are managed with the file endpoints; sets `modified` and keeps `created`; returns the entry. Used by the edit form |
| GET | `/api/entries/<id>` | Raw entry (including `group_id` and, once edited, `modified`), sanitized server-rendered `html` (empty for source code above 512 KiB) and all file/offset metadata |
| PATCH | `/api/entries/<id>` | Change the group `{"group_id":"…"}` (empty = without group); returns the entry |
| POST | `/api/entries/move` | Bulk move `{"ids":["…"],"group_id":"…"}`; returns `{"moved":n}`; unknown or expired IDs are skipped |
| GET | `/api/groups` | `{groups:[{id,name,created,count}],ungrouped,total}` sorted by name |
| POST | `/api/groups` | Create `{"name":"…"}` (1–60 characters, unique case-insensitively, at most 100 groups) |
| PATCH | `/api/groups/<id>` | Rename `{"name":"…"}` |
| DELETE | `/api/groups/<id>` | Delete the group; its entries are kept and move to “Ohne Gruppe”. Returns `{"moved":n}` |
| GET | `/api/settings/ai` | `{mode,ready,enabled,provider,endpoint,model,api_version,key_set,foundry?}`; `mode` is `manual` or, with `AZURE_RESOURCE_ID`, `foundry` (then `foundry` holds `{resource_id,endpoint,endpoint_pinned,account,deployment,accounts:[{name,location,endpoint,anchor}],deployments:[{account,name,model,version,usable,reason}],warnings,refreshed_at,error}`; `endpoint` is the one of the selected deployment's account and the manual fields are empty). The API key and the service-principal secret are never returned |
| PUT | `/api/settings/ai` | Manual mode: save `{enabled,provider,endpoint,model,api_version,api_key,remove_key}`. An empty `api_key` keeps the stored key only for an unchanged provider and endpoint; otherwise the request is rejected. Foundry mode: only `{enabled,account,deployment}` count (account + name identify the deployment; without `account` the anchor account wins, else the name must be unique, otherwise 400; the deployment must be a chat-capable one of the resource group's accounts; `usable`/`reason` in the deployment list come from the model profile table, unselectable ones carry a German reason) |
| POST | `/api/settings/ai/test` | Same body as `PUT`, not saved; returns `{ok,message}` (German explanation incl. missing roles) |
| POST | `/api/settings/ai/deployments` | Foundry mode only (404 otherwise): re-read the accounts of the resource group (OpenAI/AIServices) with their endpoints and deployments from ARM; failing accounts or a refused group listing become `warnings`; returns `{ok,message,ai}` with the updated view |
| POST | `/api/title` | `{"content":"…"}` → `{"title":"…","source":"ai"|"local"}`. Never fails because of the AI endpoint; falls back to a local heuristic |
| DELETE | `/api/entries/<id>` | Delete entry and attachments |
| POST | `/api/entries/delete` | Bulk delete `{"ids":["…"]}` |
| GET | `/api/backup` | Consistent tar of the data directory while the app runs (`vault.json`, `transfer.db`, `blobs/`); contents stay encrypted. A failure breaks the connection, so a finished download is complete |
| GET | `/raw/<id>` | Exact saved source, `text/plain; charset=utf-8` |
| GET | `/download/<id>` | Exact saved source as attachment with format/language extension |
| POST | `/api/entries/<id>/files` | Initiate `{name,size,last_modified}`; size and browser lastModified are integer bytes/milliseconds |
| PUT | `/api/entries/<id>/files/<file>` | Append one exact binary chunk at `Upload-Offset` |
| POST | `/api/entries/<id>/files/<file>/complete` | Mark complete only when persisted offset equals declared size |
| DELETE | `/api/entries/<id>/files/<file>` | Remove an attachment, including an incomplete upload |
| GET | `/api/entries/<id>/files/<file>/download` | Stream a completed attachment; always octet-stream + attachment, original name |

IDs are random 32-character lowercase hexadecimal strings. Never construct
filesystem paths from user input. Expired/deleted/missing entries return 404;
an upload with a stale offset or an incomplete completion returns 409, and so
does a file marked `damaged` (committed chunks are missing on disk).
Requests that Cloudflare Access forwards for a service token only reach `GET /`
and `/healthz`; everything else returns 403.
Expiry is absolute; a missing expiry means no automatic deletion.

## Upload sequence

1. Create an entry, then initiate each file. The result includes its random
   `id`, total `size`, persisted `offset` (initially 0), `chunks` and `complete`.
2. Fetch `chunk_size` from `/api/config` (currently 52,428,800 bytes).
3. PUT raw bytes with `Content-Length` and `Upload-Offset: <current offset>`.
   Body length must be exactly `min(chunk_size, size-offset)`; arbitrary tiny
   intermediate chunks and chunked-transfer bodies without a length are rejected.
   The response includes updated file metadata and an `Upload-Offset` header.
4. Only advance after success. On any failure/lost response, GET the parent
   entry, use its authoritative file offset, and resend the uncommitted chunk.
   Never assume that a lost response means the chunk was not committed.
5. POST `complete` after all bytes are acknowledged. This is idempotent.
   Empty files skip PUT and complete at offset 0.
6. Downloads are available only after completion. HTTP range/resumable downloads
   are not supported; upload resumption is independent from downloads.

The browser matches resumed selections by name, size and lastModified from the
original File metadata. This is a convenience check, not a cryptographic proof
that a reselected local file is identical: do not modify an original mid-upload.
There is no temporary-upload expiry separate from the parent entry's expiry.
Unfinished uploads are visible and can be individually removed.

`raw` for rich text returns the **sanitized stored HTML source**, not unsanitized
clipboard HTML. Syntax highlighting and Markdown rendering never mutate source
code/text; rendered HTML is a separate response field.
