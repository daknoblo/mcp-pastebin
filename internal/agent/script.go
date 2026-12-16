package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/daknoblo/transfer/internal/config"
)

// ShellQuote quotes s for POSIX shells.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// FilePlaceholder stands in for the local path when the caller gave none.
const FilePlaceholder = "<PFAD-ZUR-DATEI>"

// CurlScript uploads the file through the mcp-gateway with tools that ship with
// macOS and Linux: sh, curl and dd (plus wc, tr and sed from the base system).
// baseURL is the gateway route of this backend and already contains the path;
// the script appends /init, /chunk and /complete. path is the local file; empty
// leaves FilePlaceholder. The Cloudflare Access service token of the gateway is
// only referenced through the environment variables MCP_GATEWAY_CF_CLIENT_ID and
// MCP_GATEWAY_CF_CLIENT_SECRET, never inlined. The gateway forwards neither
// custom request headers nor response headers, so the chunk offset travels in
// the query and the server reports progress in the JSON body. curl retries
// transient 408/429/5xx answers (e.g. a gateway pause with Retry-After) up to
// three times. Chunks that the server already holds are skipped, so running
// the script again resumes an interrupted upload.
func CurlScript(baseURL, ticket, name string, size int64, path string) string {
	if path == "" {
		path = FilePlaceholder
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"name": name, "size": size})
	initBody := strings.TrimSpace(body.String())
	return fmt.Sprintf(`FILE=%[5]s
URL=%[1]s
TICKET=%[2]s
SIZE=%[3]d
CS=%[4]d
[ -n "$MCP_GATEWAY_CF_CLIENT_ID" ] && [ -n "$MCP_GATEWAY_CF_CLIENT_SECRET" ] || { echo "MCP_GATEWAY_CF_CLIENT_ID und MCP_GATEWAY_CF_CLIENT_SECRET müssen gesetzt sein (Cloudflare-Service-Token des mcp-gateway, wie in der MCP-Client-Konfiguration)" >&2; exit 1; }
[ -f "$FILE" ] && [ "$(wc -c < "$FILE" | tr -d ' ')" = "$SIZE" ] || { echo "FILE fehlt oder hat nicht $SIZE Bytes" >&2; exit 1; }
up() {
  curl -fsS --retry 3 -H "X-Upload-Ticket: $TICKET" -H "CF-Access-Client-Id: $MCP_GATEWAY_CF_CLIENT_ID" -H "CF-Access-Client-Secret: $MCP_GATEWAY_CF_CLIENT_SECRET" "$@"
}
R=$(up -X POST -H 'Content-Type: application/json' -d %[6]s "$URL/init") || exit 1
OFF=$(printf %%s "$R" | sed -n 's/.*"offset":\([0-9]*\).*/\1/p')
O=0
while [ "$O" -lt "$SIZE" ]; do
  if [ "$O" -ge "$OFF" ]; then
    dd if="$FILE" bs=1048576 skip=$((O / 1048576)) count=$((CS / 1048576)) 2>/dev/null | up -X PUT -H 'Expect:' -H 'Content-Type: application/octet-stream' --data-binary @- "$URL/chunk?offset=$O" > /dev/null || exit 1
  fi
  O=$((O + CS))
done
up -X POST "$URL/complete"`,
		ShellQuote(baseURL), ShellQuote(ticket), size, config.ChunkSize, ShellQuote(path), ShellQuote(initBody))
}
