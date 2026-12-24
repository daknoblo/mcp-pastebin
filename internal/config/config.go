package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const DefaultMaxFileSize int64 = 5 << 30
const ChunkSize int64 = 50 << 20
const MaxContentSize = 10 << 20

const (
	MinMCPTokenBytes = 32
	// DefaultMCPMaxBytes is 4 MiB: 1M tokens of context are roughly 4 MB of text.
	DefaultMCPMaxBytes = 4 << 20
	maxMCPMaxBytes     = 16 << 20
	// DefaultMCPMaxBodyBytes matches the request limit of the mcp-gateway.
	DefaultMCPMaxBodyBytes = 8 << 20
	maxMCPMaxBodyBytes     = 64 << 20
	// MCPBodyOverhead is what a request keeps free for the JSON-RPC envelope
	// and the other tool arguments.
	MCPBodyOverhead = 64 << 10
)

// InlineUploadLimit is the largest raw file upload_file accepts for a request
// body limit: its base64 form plus the JSON envelope always stays below it.
func InlineUploadLimit(maxBody int64) int64 {
	return (maxBody - MCPBodyOverhead) / 4 * 3
}

type Config struct {
	Addr            string
	DataDir         string
	Passphrase      string
	MaxFileSize     int64
	CleanupInterval time.Duration
	UploadTimeout   time.Duration

	// MCPEnabled is true when MCP_PASTEBIN_MCP_TOKEN is set; without it no MCP listener exists.
	MCPEnabled       bool
	MCPToken         string
	MCPAddr          string
	MCPMaxBytes      int64
	MCPMaxBodyBytes  int64
	MCPReadOnly      bool
	MCPHosts         []string
	MCPRatePerMinute int

	// Azure holds the optional Foundry service principal (same variables as ai-ui).
	// Values are checked where they are used, so a mistake disables AI titles and
	// is reported on the settings page instead of preventing startup.
	AzureResourceID   string
	AzureTenantID     string
	AzureClientID     string
	AzureClientSecret string
	AzureEndpoint     string
}

const envPrefix = "MCP_PASTEBIN_"

// lookup reads MCP_PASTEBIN_<name>; the second result is that full name for errors.
func lookup(name string) (value, source string) { return os.Getenv(envPrefix + name), envPrefix + name }

func env(name, fallback string) string {
	if v, _ := lookup(name); v != "" {
		return v
	}
	return fallback
}

// ListenAddr is the HTTP listen address; the healthcheck uses it without
// loading the secrets.
func ListenAddr() string { return env("ADDR", ":8080") }

// secret reads MCP_PASTEBIN_<name> or the file named by MCP_PASTEBIN_<name>_FILE, never both.
func secret(name, label string) (string, error) {
	name = envPrefix + name
	value := os.Getenv(name)
	if path := os.Getenv(name + "_FILE"); path != "" {
		if value != "" {
			return "", fmt.Errorf("%s und %s_FILE dürfen nicht gleichzeitig gesetzt sein", name, name)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("%s-Datei lesen: %w", label, err)
		}
		value = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	return value, nil
}

// rejectFormerNames stops the start while a setting is only given under a name
// from before 2.0. Ignoring it could silently turn MCP off or open an empty data
// directory. Only names are printed, never values.
func rejectFormerNames() error {
	for _, name := range []string{"ADDR", "DATA_DIR", "PASSPHRASE", "PASSPHRASE_FILE", "MAX_FILE_SIZE", "CLEANUP_INTERVAL", "UPLOAD_TIMEOUT", "MCP_TOKEN", "MCP_TOKEN_FILE", "MCP_ADDR", "MCP_MAX_BYTES", "MCP_MAX_BODY_BYTES", "MCP_READONLY", "MCP_RATE_LIMIT", "MCP_HOSTS"} {
		for _, prefix := range []string{"PASTER_", "TRANSFER_"} {
			if os.Getenv(prefix+name) != "" && os.Getenv(envPrefix+name) == "" {
				return fmt.Errorf("%s%s wird seit Version 2.0 nicht mehr gelesen; in .env und Compose in %s%s umbenennen (gleicher Wert)", prefix, name, envPrefix, name)
			}
		}
	}
	return nil
}

func Load() (Config, error) {
	c := Config{
		Addr:            env("ADDR", ":8080"),
		DataDir:         env("DATA_DIR", "/appdata"),
		MaxFileSize:     DefaultMaxFileSize,
		CleanupInterval: time.Minute,
		UploadTimeout:   15 * time.Minute,

		MCPAddr:          env("MCP_ADDR", ":8102"),
		MCPMaxBytes:      DefaultMCPMaxBytes,
		MCPMaxBodyBytes:  DefaultMCPMaxBodyBytes,
		MCPHosts:         []string{"mcp-pastebin", "localhost", "127.0.0.1", "::1"},
		MCPRatePerMinute: 120,
	}
	if err := rejectFormerNames(); err != nil {
		return c, err
	}
	var err error
	if c.Passphrase, err = secret("PASSPHRASE", "Passphrase"); err != nil {
		return c, err
	}
	if c.Passphrase == "" {
		return c, errors.New("MCP_PASTEBIN_PASSPHRASE oder MCP_PASTEBIN_PASSPHRASE_FILE muss gesetzt sein; ohne Passphrase ist kein Start möglich")
	}
	if value, name := lookup("MAX_FILE_SIZE"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 || n > 1<<40 {
			return c, fmt.Errorf("%s muss eine Byteanzahl zwischen 1 und 1099511627776 sein", name)
		}
		c.MaxFileSize = n
	}
	for suffix, target := range map[string]*time.Duration{
		"CLEANUP_INTERVAL": &c.CleanupInterval,
		"UPLOAD_TIMEOUT":   &c.UploadTimeout,
	} {
		if value, name := lookup(suffix); value != "" {
			d, err := time.ParseDuration(value)
			if err != nil || d < time.Second {
				return c, fmt.Errorf("%s muss eine Dauer von mindestens 1s sein", name)
			}
			*target = d
		}
	}
	if err := c.loadMCP(); err != nil {
		return c, err
	}
	c.AzureResourceID = strings.TrimSpace(os.Getenv("AZURE_RESOURCE_ID"))
	c.AzureTenantID = strings.TrimSpace(os.Getenv("AZURE_TENANT_ID"))
	c.AzureClientID = strings.TrimSpace(os.Getenv("AZURE_CLIENT_ID"))
	c.AzureClientSecret = strings.TrimSpace(os.Getenv("AZURE_CLIENT_SECRET"))
	c.AzureEndpoint = strings.TrimSpace(os.Getenv("AZURE_ENDPOINT"))
	return c, nil
}

func (c *Config) loadMCP() error {
	token, err := secret("MCP_TOKEN", "MCP-Token")
	if err != nil {
		return err
	}
	if token != "" {
		if len(token) < MinMCPTokenBytes || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return fmt.Errorf("MCP_PASTEBIN_MCP_TOKEN muss mindestens %d Zeichen lang sein und darf nur sichtbare ASCII-Zeichen enthalten (z. B. openssl rand -hex 32)", MinMCPTokenBytes)
		}
		c.MCPToken, c.MCPEnabled = token, true
	}
	if value, name := lookup("MCP_MAX_BYTES"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || n > maxMCPMaxBytes {
			return fmt.Errorf("%s muss eine Byteanzahl zwischen 1 und %d sein", name, maxMCPMaxBytes)
		}
		c.MCPMaxBytes = n
	}
	if value, name := lookup("MCP_MAX_BODY_BYTES"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || n > maxMCPMaxBodyBytes {
			return fmt.Errorf("%s muss eine Byteanzahl zwischen 1 und %d sein", name, maxMCPMaxBodyBytes)
		}
		c.MCPMaxBodyBytes = n
	}
	// Refusing to start is safer than silently raising the limit: the gateway
	// in front has its own limit, which only the owner can match.
	if need := c.MCPMaxBytes + MCPBodyOverhead; c.MCPMaxBodyBytes < need {
		return fmt.Errorf("MCP_MAX_BODY_BYTES (%d) ist zu klein für MCP_MAX_BYTES (%d): mindestens %d Bytes nötig (Text plus %d Bytes JSON-Umschlag); MCP_PASTEBIN_MCP_MAX_BODY_BYTES anheben oder MCP_PASTEBIN_MCP_MAX_BYTES senken",
			c.MCPMaxBodyBytes, c.MCPMaxBytes, need, MCPBodyOverhead)
	}
	if value, name := lookup("MCP_READONLY"); value != "" {
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s muss 1/0, true/false sein", name)
		}
		c.MCPReadOnly = b
	}
	if value, name := lookup("MCP_RATE_LIMIT"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100000 {
			return fmt.Errorf("%s muss eine Anzahl Anfragen pro Minute zwischen 1 und 100000 sein", name)
		}
		c.MCPRatePerMinute = n
	}
	if value, name := lookup("MCP_HOSTS"); value != "" {
		c.MCPHosts = nil
		for _, host := range strings.Split(value, ",") {
			if host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]")); host != "" {
				c.MCPHosts = append(c.MCPHosts, host)
			}
		}
		if len(c.MCPHosts) == 0 {
			return fmt.Errorf("%s darf nicht leer sein", name)
		}
	}
	return nil
}
