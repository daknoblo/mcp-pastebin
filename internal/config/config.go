package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const DefaultMaxFileSize int64 = 5 << 30
const ChunkSize int64 = 50 << 20
const MaxContentSize = 10 << 20

// DefaultAgentUploadSize is the initial limit for uploads started through MCP;
// the web settings can change it up to MaxFileSize.
const DefaultAgentUploadSize int64 = 100 << 20

const (
	MinMCPTokenBytes = 32
	// DefaultMCPMaxBytes is 4 MiB: 1M tokens of context are roughly 4 MB of text.
	DefaultMCPMaxBytes = 4 << 20
	maxMCPMaxBytes     = 16 << 20
	// DefaultMCPMaxBodyBytes matches the request limit of the mcp-gateway.
	DefaultMCPMaxBodyBytes = 8 << 20
	maxMCPMaxBodyBytes     = 64 << 20
	// AgentUploadMaxBody caps requests to the agent upload API on the MCP
	// listener: one 50 MiB chunk plus headroom. MCP bodies keep their own limit.
	AgentUploadMaxBody = 64 << 20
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

	// MCPEnabled is true when TRANSFER_MCP_TOKEN is set; without it no MCP
	// listener and no agent upload API exist.
	MCPEnabled       bool
	MCPToken         string
	MCPAddr          string
	MCPMaxBytes      int64
	MCPMaxBodyBytes  int64
	MCPReadOnly      bool
	MCPHosts         []string
	MCPRatePerMinute int
	// AgentUploadURL is the base URL of the upload route on the mcp-gateway; the
	// curl script from prepare_upload appends /init, /status, /chunk and /complete.
	AgentUploadURL string
	UploadTokenTTL time.Duration

	// Azure holds the optional Foundry service principal (same variables as ai-ui).
	// Values are checked where they are used, so a mistake disables AI titles and
	// is reported on the settings page instead of preventing startup.
	AzureResourceID   string
	AzureTenantID     string
	AzureClientID     string
	AzureClientSecret string
	AzureEndpoint     string
}

func Load() (Config, error) {
	c := Config{
		Addr:            env("TRANSFER_ADDR", ":8080"),
		DataDir:         env("TRANSFER_DATA_DIR", "/appdata"),
		MaxFileSize:     DefaultMaxFileSize,
		CleanupInterval: time.Minute,
		UploadTimeout:   15 * time.Minute,

		MCPAddr:          env("TRANSFER_MCP_ADDR", ":8102"),
		MCPMaxBytes:      DefaultMCPMaxBytes,
		MCPMaxBodyBytes:  DefaultMCPMaxBodyBytes,
		MCPHosts:         []string{"transfer", "localhost", "127.0.0.1", "::1"},
		MCPRatePerMinute: 120,
		UploadTokenTTL:   30 * time.Minute,
	}
	c.Passphrase = os.Getenv("TRANSFER_PASSPHRASE")
	if path := os.Getenv("TRANSFER_PASSPHRASE_FILE"); path != "" {
		if c.Passphrase != "" {
			return c, errors.New("TRANSFER_PASSPHRASE und TRANSFER_PASSPHRASE_FILE dürfen nicht gleichzeitig gesetzt sein")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return c, fmt.Errorf("Passphrase-Datei lesen: %w", err)
		}
		c.Passphrase = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	if c.Passphrase == "" {
		return c, errors.New("TRANSFER_PASSPHRASE oder TRANSFER_PASSPHRASE_FILE muss gesetzt sein; ohne Passphrase ist kein Start möglich")
	}
	if value := os.Getenv("TRANSFER_MAX_FILE_SIZE"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 || n > 1<<40 {
			return c, errors.New("TRANSFER_MAX_FILE_SIZE muss eine Byteanzahl zwischen 1 und 1099511627776 sein")
		}
		c.MaxFileSize = n
	}
	for name, target := range map[string]*time.Duration{
		"TRANSFER_CLEANUP_INTERVAL": &c.CleanupInterval,
		"TRANSFER_UPLOAD_TIMEOUT":   &c.UploadTimeout,
		"TRANSFER_UPLOAD_TOKEN_TTL": &c.UploadTokenTTL,
	} {
		if value := os.Getenv(name); value != "" {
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
	token := os.Getenv("TRANSFER_MCP_TOKEN")
	if path := os.Getenv("TRANSFER_MCP_TOKEN_FILE"); path != "" {
		if token != "" {
			return errors.New("TRANSFER_MCP_TOKEN und TRANSFER_MCP_TOKEN_FILE dürfen nicht gleichzeitig gesetzt sein")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("MCP-Token-Datei lesen: %w", err)
		}
		token = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	}
	if token != "" {
		if len(token) < MinMCPTokenBytes || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return fmt.Errorf("TRANSFER_MCP_TOKEN muss mindestens %d Zeichen lang sein und darf nur sichtbare ASCII-Zeichen enthalten (z. B. openssl rand -hex 32)", MinMCPTokenBytes)
		}
		c.MCPToken, c.MCPEnabled = token, true
	}
	if value := os.Getenv("TRANSFER_MCP_MAX_BYTES"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || n > maxMCPMaxBytes {
			return fmt.Errorf("TRANSFER_MCP_MAX_BYTES muss eine Byteanzahl zwischen 1 und %d sein", maxMCPMaxBytes)
		}
		c.MCPMaxBytes = n
	}
	if value := os.Getenv("TRANSFER_MCP_MAX_BODY_BYTES"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || n > maxMCPMaxBodyBytes {
			return fmt.Errorf("TRANSFER_MCP_MAX_BODY_BYTES muss eine Byteanzahl zwischen 1 und %d sein", maxMCPMaxBodyBytes)
		}
		c.MCPMaxBodyBytes = n
	}
	// Refusing to start is safer than silently raising the limit: the gateway
	// in front has its own limit, which only the owner can match.
	if need := c.MCPMaxBytes + MCPBodyOverhead; c.MCPMaxBodyBytes < need {
		return fmt.Errorf("TRANSFER_MCP_MAX_BODY_BYTES (%d) ist zu klein für TRANSFER_MCP_MAX_BYTES (%d): mindestens %d Bytes nötig (Text plus %d Bytes JSON-Umschlag); Wert anheben oder TRANSFER_MCP_MAX_BYTES senken",
			c.MCPMaxBodyBytes, c.MCPMaxBytes, need, MCPBodyOverhead)
	}
	if value := os.Getenv("TRANSFER_MCP_READONLY"); value != "" {
		b, err := strconv.ParseBool(value)
		if err != nil {
			return errors.New("TRANSFER_MCP_READONLY muss 1/0, true/false sein")
		}
		c.MCPReadOnly = b
	}
	if value := os.Getenv("TRANSFER_MCP_RATE_LIMIT"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100000 {
			return errors.New("TRANSFER_MCP_RATE_LIMIT muss eine Anzahl Anfragen pro Minute zwischen 1 und 100000 sein")
		}
		c.MCPRatePerMinute = n
	}
	if value := os.Getenv("TRANSFER_MCP_HOSTS"); value != "" {
		c.MCPHosts = nil
		for _, host := range strings.Split(value, ",") {
			if host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]")); host != "" {
				c.MCPHosts = append(c.MCPHosts, host)
			}
		}
		if len(c.MCPHosts) == 0 {
			return errors.New("TRANSFER_MCP_HOSTS darf nicht leer sein")
		}
	}
	if value := strings.TrimSpace(os.Getenv("TRANSFER_AGENT_UPLOAD_URL")); value != "" {
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(value, "?") || strings.Contains(value, "#") {
			return errors.New("TRANSFER_AGENT_UPLOAD_URL muss eine absolute http(s)-URL ohne Zugangsdaten, Query und Fragment sein, z. B. https://mcp-gateway-cloud.ddf6.de/upload/transfer")
		}
		c.AgentUploadURL = strings.TrimRight(u.String(), "/")
	}
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
