package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cleanEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"ADDR", "DATA_DIR", "PASSPHRASE", "PASSPHRASE_FILE", "MAX_FILE_SIZE", "CLEANUP_INTERVAL", "UPLOAD_TIMEOUT", "MCP_TOKEN", "MCP_TOKEN_FILE", "MCP_ADDR", "MCP_MAX_BYTES", "MCP_MAX_BODY_BYTES", "MCP_READONLY", "MCP_RATE_LIMIT", "MCP_HOSTS"} {
		t.Setenv("TRANSFER_"+k, "")
		t.Setenv("PASTER_"+k, "")
		t.Setenv("MCP_PASTEBIN_"+k, "")
	}
}

// The older tests below use the legacy TRANSFER_ names on purpose: existing
// installations must keep working without any reconfiguration.
func TestPrefixPriorityAndLegacyFallback(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "neu")
	t.Setenv("MCP_PASTEBIN_ADDR", "127.0.0.1:9000")
	t.Setenv("PASTER_ADDR", "127.0.0.1:9500")
	t.Setenv("TRANSFER_ADDR", "127.0.0.1:9999")
	t.Setenv("PASTER_MAX_FILE_SIZE", "2048")
	t.Setenv("TRANSFER_MAX_FILE_SIZE", "4096")
	t.Setenv("TRANSFER_DATA_DIR", "/legacy")
	t.Setenv("MCP_PASTEBIN_MCP_READONLY", "bogus")
	c, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MCP_PASTEBIN_MCP_READONLY") {
		t.Fatalf("error must name the variable in use: %v", err)
	}
	t.Setenv("MCP_PASTEBIN_MCP_READONLY", "1")
	c, err = Load()
	if err != nil || c.Passphrase != "neu" || c.Addr != "127.0.0.1:9000" || c.DataDir != "/legacy" || c.MaxFileSize != 2048 || !c.MCPReadOnly {
		t.Fatalf("MCP_PASTEBIN_ must win, then PASTER_, then TRANSFER_: %#v, %v", c, err)
	}
	used, shadowed := LegacyEnv()
	if strings.Join(used, ",") != "TRANSFER_DATA_DIR,PASTER_MAX_FILE_SIZE" || strings.Join(shadowed, ",") != "PASTER_ADDR,TRANSFER_ADDR,TRANSFER_MAX_FILE_SIZE" {
		t.Fatalf("legacy report: used %v, shadowed %v", used, shadowed)
	}
	if strings.Join(c.MCPHosts, ",") != "mcp-pastebin,paster,transfer,localhost,127.0.0.1,::1" {
		t.Fatalf("all service names must stay allowed: %v", c.MCPHosts)
	}
}

func TestConflictingSecretsRefuseStartWithoutLeakingThem(t *testing.T) {
	cleanEnv(t)
	token := strings.Repeat("a", 32)
	for _, prefix := range []string{"MCP_PASTEBIN_", "PASTER_", "TRANSFER_"} {
		t.Setenv(prefix+"PASSPHRASE", "same-pass-123")
		t.Setenv(prefix+"MCP_TOKEN", token)
	}
	if c, err := Load(); err != nil || c.Passphrase != "same-pass-123" || c.MCPToken != token {
		t.Fatalf("identical values must be accepted: %v", err)
	}
	other := strings.Repeat("b", 32)
	for _, prefix := range []string{"PASTER_", "TRANSFER_"} {
		for name, value := range map[string]string{prefix + "PASSPHRASE": "anders-geheim", prefix + "MCP_TOKEN": other} {
			good := map[string]string{prefix + "PASSPHRASE": "same-pass-123", prefix + "MCP_TOKEN": token}[name]
			t.Setenv(name, value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "unterschiedliche Werte") || strings.Contains(err.Error(), value) ||
				strings.Contains(err.Error(), "same-pass-123") || strings.Contains(err.Error(), token) {
				t.Fatalf("%s: conflict must refuse start without printing secrets: %v", name, err)
			}
			t.Setenv(name, good)
		}
	}
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("datei-geheimnis\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "")
	t.Setenv("MCP_PASTEBIN_PASSPHRASE_FILE", path)
	if _, err := Load(); err == nil {
		t.Fatal("file value differing from the legacy variables accepted")
	}
	t.Setenv("PASTER_PASSPHRASE", "datei-geheimnis")
	t.Setenv("TRANSFER_PASSPHRASE", "datei-geheimnis")
	if c, err := Load(); err != nil || c.Passphrase != "datei-geheimnis" {
		t.Fatalf("equal file and legacy values: %v", err)
	}
}

func TestMissingPassphrase(t *testing.T) {
	cleanEnv(t)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PASSPHRASE") {
		t.Fatalf("expected clear missing passphrase error, got %v", err)
	}
}

func TestSecretFileAndLimits(t *testing.T) {
	cleanEnv(t)
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("  keep spaces  \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRANSFER_PASSPHRASE_FILE", path)
	c, err := Load()
	if err != nil || c.Passphrase != "  keep spaces  " || c.MaxFileSize != 5<<30 {
		t.Fatalf("unexpected configuration: %#v, %v", c, err)
	}
	t.Setenv("TRANSFER_PASSPHRASE", "conflict")
	if _, err := Load(); err == nil {
		t.Fatal("accepted conflicting secret sources")
	}
	t.Setenv("TRANSFER_PASSPHRASE_FILE", "")
	for _, value := range []string{"0", "-1", "5GB", "1099511627777"} {
		t.Setenv("TRANSFER_MAX_FILE_SIZE", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted invalid limit %q", value)
		}
	}
}

func TestMCPIsOffWithoutToken(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "x")
	c, err := Load()
	if err != nil || c.MCPEnabled || c.MCPToken != "" || c.MCPAddr != ":8102" || c.MCPMaxBytes != 4<<20 || c.MCPMaxBodyBytes != 8<<20 ||
		c.MCPReadOnly {
		t.Fatalf("unexpected defaults: %#v, %v", c, err)
	}
}

func TestMCPTokenValidation(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "x")
	for _, token := range []string{"kurz", strings.Repeat("a", 31), strings.Repeat("a", 31) + " ", strings.Repeat("ä", 20)} {
		t.Setenv("TRANSFER_MCP_TOKEN", token)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TRANSFER_MCP_TOKEN") {
			t.Fatalf("accepted token %q: %v", token, err)
		}
	}
	good := strings.Repeat("a", 32)
	t.Setenv("TRANSFER_MCP_TOKEN", good)
	c, err := Load()
	if err != nil || !c.MCPEnabled || c.MCPToken != good {
		t.Fatalf("rejected valid token: %v", err)
	}
	t.Setenv("TRANSFER_MCP_TOKEN", "")
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(good+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRANSFER_MCP_TOKEN_FILE", path)
	if c, err := Load(); err != nil || c.MCPToken != good {
		t.Fatalf("token file: %v", err)
	}
	t.Setenv("TRANSFER_MCP_TOKEN", good)
	if _, err := Load(); err == nil {
		t.Fatal("accepted conflicting token sources")
	}
}

func TestMCPSettings(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "x")
	t.Setenv("TRANSFER_MCP_READONLY", "1")
	t.Setenv("TRANSFER_MCP_MAX_BYTES", "1000")
	t.Setenv("TRANSFER_MCP_HOSTS", "Transfer, [::1]")
	c, err := Load()
	if err != nil || !c.MCPReadOnly || c.MCPMaxBytes != 1000 ||
		strings.Join(c.MCPHosts, ",") != "transfer,::1" {
		t.Fatalf("unexpected configuration: %#v, %v", c, err)
	}
	for name, values := range map[string][]string{
		"TRANSFER_MCP_MAX_BYTES":      {"0", "-1", "abc", "16777217"},
		"TRANSFER_MCP_MAX_BODY_BYTES": {"0", "-1", "abc", "67108865"},
		"TRANSFER_MCP_READONLY":       {"vielleicht"},
		"TRANSFER_MCP_RATE_LIMIT":     {"0", "x"},
	} {
		for _, value := range values {
			t.Setenv(name, value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%q accepted: %v", name, value, err)
			}
		}
		t.Setenv(name, "")
	}
}

func TestRemovedAgentUploadSettingsAreIgnored(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "x")
	t.Setenv("TRANSFER_MCP_TOKEN", strings.Repeat("a", 32))
	t.Setenv("TRANSFER_AGENT_UPLOAD_URL", "https://mcp-gateway-cloud.ddf6.de/upload/transfer")
	t.Setenv("TRANSFER_UPLOAD_TOKEN_TTL", "keine-dauer")
	c, err := Load()
	if err != nil || !c.MCPEnabled {
		t.Fatalf("start must not depend on removed settings: %#v, %v", c, err)
	}
	if got := strings.Join(ObsoleteEnv(), ","); got != "TRANSFER_AGENT_UPLOAD_URL,TRANSFER_UPLOAD_TOKEN_TTL" {
		t.Fatalf("obsolete settings: %q", got)
	}
}

func TestMCPBodyLimitMustFitTheTextLimit(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "x")
	t.Setenv("TRANSFER_MCP_MAX_BYTES", "16777216")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MCP_MAX_BODY_BYTES") {
		t.Fatalf("16 MiB text with the 8 MiB default body limit: %v", err)
	}
	t.Setenv("TRANSFER_MCP_MAX_BODY_BYTES", "16777216")
	if _, err := Load(); err == nil {
		t.Fatal("body limit without room for the JSON envelope accepted")
	}
	t.Setenv("TRANSFER_MCP_MAX_BODY_BYTES", "33554432")
	if c, err := Load(); err != nil || c.MCPMaxBytes != 16<<20 || c.MCPMaxBodyBytes != 32<<20 {
		t.Fatalf("raised limits: %#v, %v", c, err)
	}
	if got := InlineUploadLimit(8 << 20); got != 6242304 || got/3*4+MCPBodyOverhead > 8<<20 {
		t.Fatalf("inline limit for 8 MiB: %d", got)
	}
}

func TestAzureFoundryVariablesAreOptionalAndTrimmed(t *testing.T) {
	cleanEnv(t)
	t.Setenv("TRANSFER_PASSPHRASE", "p")
	for _, k := range []string{"AZURE_RESOURCE_ID", "AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_ENDPOINT"} {
		t.Setenv(k, "")
	}
	if c, err := Load(); err != nil || c.AzureResourceID != "" || c.AzureClientSecret != "" {
		t.Fatalf("Foundry must be off by default: %#v, %v", c, err)
	}
	t.Setenv("AZURE_RESOURCE_ID", " /subscriptions/s/resourceGroups/r/providers/Microsoft.CognitiveServices/accounts/a \n")
	t.Setenv("AZURE_TENANT_ID", "tenant")
	t.Setenv("AZURE_CLIENT_ID", "client")
	t.Setenv("AZURE_CLIENT_SECRET", "secret\n")
	t.Setenv("AZURE_ENDPOINT", "https://a.openai.azure.com/openai/v1")
	c, err := Load()
	if err != nil || c.AzureResourceID != "/subscriptions/s/resourceGroups/r/providers/Microsoft.CognitiveServices/accounts/a" ||
		c.AzureTenantID != "tenant" || c.AzureClientID != "client" || c.AzureClientSecret != "secret" || c.AzureEndpoint != "https://a.openai.azure.com/openai/v1" {
		t.Fatalf("unexpected configuration: %#v, %v", c, err)
	}
}
