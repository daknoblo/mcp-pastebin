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

// CLICommand is the ready-to-run transfer-cli call. The path is a placeholder
// for the agent to replace; the ticket is bound to name, not to the path.
func CLICommand(baseURL, token, name string) string {
	return fmt.Sprintf("transfer-cli upload '<PFAD-ZUR-DATEI>' --name %s --url %s --token %s",
		ShellQuote(name), ShellQuote(baseURL), ShellQuote(token))
}

// CurlScript uploads the file with tools that ship with macOS and Linux:
// sh, curl, dd, wc and sed. The Cloudflare Access service token is only
// referenced through the environment variables TRANSFER_CF_CLIENT_ID and
// TRANSFER_CF_CLIENT_SECRET, never inlined. Chunks that the server already
// holds are skipped, so running the script again resumes an interrupted upload.
func CurlScript(baseURL, token, name string, size int64) string {
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"name": name, "size": size})
	initBody := strings.TrimSpace(body.String())
	return fmt.Sprintf(`FILE='<PFAD-ZUR-DATEI>'
URL=%[1]s
TOKEN=%[2]s
SIZE=%[3]d
CS=%[4]d
[ -f "$FILE" ] && [ "$(wc -c < "$FILE" | tr -d ' ')" = "$SIZE" ] || { echo "FILE fehlt oder hat nicht $SIZE Bytes" >&2; exit 1; }
up() {
  if [ -n "$TRANSFER_CF_CLIENT_ID" ]; then
    curl -fsS -H 'X-Transfer-Request: 1' -H "X-Transfer-Upload-Token: $TOKEN" -H "CF-Access-Client-Id: $TRANSFER_CF_CLIENT_ID" -H "CF-Access-Client-Secret: $TRANSFER_CF_CLIENT_SECRET" "$@"
  else
    curl -fsS -H 'X-Transfer-Request: 1' -H "X-Transfer-Upload-Token: $TOKEN" "$@"
  fi
}
R=$(up -X POST -H 'Content-Type: application/json' -d %[5]s "$URL%[6]s/init") || exit 1
OFF=$(printf %%s "$R" | sed -n 's/.*"offset":\([0-9]*\).*/\1/p')
O=0
while [ "$O" -lt "$SIZE" ]; do
  if [ "$O" -ge "$OFF" ]; then
    dd if="$FILE" bs=1048576 skip=$((O / 1048576)) count=$((CS / 1048576)) 2>/dev/null | up -X PUT -H 'Expect:' -H "Upload-Offset: $O" --data-binary @- "$URL%[6]s/chunk" > /dev/null || exit 1
  fi
  O=$((O + CS))
done
up -X POST "$URL%[6]s/complete"`,
		ShellQuote(baseURL), ShellQuote(token), size, config.ChunkSize, ShellQuote(initBody), UploadBasePath)
}
