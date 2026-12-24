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

func TestFormerNamesRefuseStartWithoutLeakingValues(t *testing.T) {
	for _, name := range []string{"TRANSFER_DATA_DIR", "TRANSFER_MCP_TOKEN", "PASTER_PASSPHRASE", "PASTER_MCP_TOKEN_FILE"} {
		t.Run(name, func(t *testing.T) {
			cleanEnv(t)
			if !strings.HasSuffix(name, "_PASSPHRASE") {
				t.Setenv("MCP_PASTEBIN_PASSPHRASE", "neu")
			}
			t.Setenv(name, "geheimer-wert")
			_, err := Load()
			_, suffix, _ := strings.Cut(name, "_")
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "MCP_PASTEBIN_"+suffix) || strings.Contains(err.Error(), "geheimer-wert") {
				t.Fatalf("former name must be refused by name only: %v", err)
			}
		})
	}
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "neu")
	t.Setenv("TRANSFER_PASSPHRASE", "alt")
	if c, err := Load(); err != nil || c.Passphrase != "neu" {
		t.Fatalf("a leftover next to the current name must not matter: %v", err)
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
	t.Setenv("MCP_PASTEBIN_PASSPHRASE_FILE", path)
	c, err := Load()
	if err != nil || c.Passphrase != "  keep spaces  " || c.MaxFileSize != 5<<30 {
		t.Fatalf("unexpected configuration: %#v, %v", c, err)
	}
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "conflict")
	if _, err := Load(); err == nil {
		t.Fatal("accepted conflicting secret sources")
	}
	t.Setenv("MCP_PASTEBIN_PASSPHRASE_FILE", "")
	for _, value := range []string{"0", "-1", "5GB", "1099511627777"} {
		t.Setenv("MCP_PASTEBIN_MAX_FILE_SIZE", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted invalid limit %q", value)
		}
	}
}

func TestMCPIsOffWithoutToken(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "x")
	c, err := Load()
	if err != nil || c.MCPEnabled || c.MCPToken != "" || c.MCPAddr != ":8102" || c.MCPMaxBytes != 4<<20 || c.MCPMaxBodyBytes != 8<<20 ||
		c.MCPReadOnly {
		t.Fatalf("unexpected defaults: %#v, %v", c, err)
	}
}

func TestMCPTokenValidation(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "x")
	for _, token := range []string{"kurz", strings.Repeat("a", 31), strings.Repeat("a", 31) + " ", strings.Repeat("ä", 20)} {
		t.Setenv("MCP_PASTEBIN_MCP_TOKEN", token)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MCP_PASTEBIN_MCP_TOKEN") {
			t.Fatalf("accepted token %q: %v", token, err)
		}
	}
	good := strings.Repeat("a", 32)
	t.Setenv("MCP_PASTEBIN_MCP_TOKEN", good)
	c, err := Load()
	if err != nil || !c.MCPEnabled || c.MCPToken != good {
		t.Fatalf("rejected valid token: %v", err)
	}
	t.Setenv("MCP_PASTEBIN_MCP_TOKEN", "")
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(good+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_PASTEBIN_MCP_TOKEN_FILE", path)
	if c, err := Load(); err != nil || c.MCPToken != good {
		t.Fatalf("token file: %v", err)
	}
	t.Setenv("MCP_PASTEBIN_MCP_TOKEN", good)
	if _, err := Load(); err == nil {
		t.Fatal("accepted conflicting token sources")
	}
}

func TestMCPSettings(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "x")
	t.Setenv("MCP_PASTEBIN_MCP_READONLY", "1")
	t.Setenv("MCP_PASTEBIN_MCP_MAX_BYTES", "1000")
	t.Setenv("MCP_PASTEBIN_MCP_HOSTS", "Pastebin, [::1]")
	c, err := Load()
	if err != nil || !c.MCPReadOnly || c.MCPMaxBytes != 1000 ||
		strings.Join(c.MCPHosts, ",") != "pastebin,::1" {
		t.Fatalf("unexpected configuration: %#v, %v", c, err)
	}
	for name, values := range map[string][]string{
		"MCP_PASTEBIN_MCP_MAX_BYTES":      {"0", "-1", "abc", "16777217"},
		"MCP_PASTEBIN_MCP_MAX_BODY_BYTES": {"0", "-1", "abc", "67108865"},
		"MCP_PASTEBIN_MCP_READONLY":       {"vielleicht"},
		"MCP_PASTEBIN_MCP_RATE_LIMIT":     {"0", "x"},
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

func TestMCPBodyLimitMustFitTheTextLimit(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "x")
	t.Setenv("MCP_PASTEBIN_MCP_MAX_BYTES", "16777216")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MCP_MAX_BODY_BYTES") {
		t.Fatalf("16 MiB text with the 8 MiB default body limit: %v", err)
	}
	t.Setenv("MCP_PASTEBIN_MCP_MAX_BODY_BYTES", "16777216")
	if _, err := Load(); err == nil {
		t.Fatal("body limit without room for the JSON envelope accepted")
	}
	t.Setenv("MCP_PASTEBIN_MCP_MAX_BODY_BYTES", "33554432")
	if c, err := Load(); err != nil || c.MCPMaxBytes != 16<<20 || c.MCPMaxBodyBytes != 32<<20 {
		t.Fatalf("raised limits: %#v, %v", c, err)
	}
	if got := InlineUploadLimit(8 << 20); got != 6242304 || got/3*4+MCPBodyOverhead > 8<<20 {
		t.Fatalf("inline limit for 8 MiB: %d", got)
	}
}

func TestAzureFoundryVariablesAreOptionalAndTrimmed(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MCP_PASTEBIN_PASSPHRASE", "p")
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
