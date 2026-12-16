package agent

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCurlScriptUsesGatewayAndNoSecrets(t *testing.T) {
	script := CurlScript("https://mcp-gateway-cloud.ddf6.de/upload/transfer", "tu_ticket", "it's.bin", 100<<20, "/tmp/a b")
	for _, want := range []string{
		"URL='https://mcp-gateway-cloud.ddf6.de/upload/transfer'",
		"TICKET='tu_ticket'",
		`-H "X-Upload-Ticket: $TICKET"`,
		`"CF-Access-Client-Id: $MCP_GATEWAY_CF_CLIENT_ID"`,
		`"CF-Access-Client-Secret: $MCP_GATEWAY_CF_CLIENT_SECRET"`,
		`"$URL/init"`, `"$URL/chunk?offset=$O"`, `"$URL/complete"`,
		"FILE='/tmp/a b'", `"name":"it'\''s.bin"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	for _, banned := range []string{"TRANSFER_CF", "X-Transfer", "Upload-Offset", "/api/agent"} {
		if strings.Contains(script, banned) {
			t.Errorf("script contains %q", banned)
		}
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("syntax: %v\n%s", err, out)
		}
	}
}

func TestCurlScriptStopsWithoutGatewayToken(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	script := CurlScript("http://127.0.0.1:1", "tu_x", "a", 1, "/nonexistent")
	cmd := exec.Command(sh, "-c", script)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "MCP_GATEWAY_CF_CLIENT_ID=id"}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "MCP_GATEWAY_CF_CLIENT_SECRET") {
		t.Fatalf("script must stop and name the variables: %v\n%s", err, out)
	}
}
