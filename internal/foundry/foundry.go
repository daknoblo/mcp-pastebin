// Package foundry lets mcp-pastebin call Azure AI Foundry / Azure OpenAI accounts
// with a service principal, the same way ai-ui and forecast-tool do: a
// client-credentials token (no SDK, no CLI) authorizes both the Azure Resource
// Manager (ARM) metadata calls that discover endpoints and deployments and the
// inference call itself. AZURE_RESOURCE_ID anchors one account; like ai-ui, all
// OpenAI/AIServices accounts of its resource group are discovered as well, so
// deployments in other accounts and regions work without reconfiguration.
// Error values carry German, user-facing text and never contain secrets,
// tokens or remote response bodies.
package foundry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	armScope         = "https://management.azure.com/.default"
	InferenceScope   = "https://cognitiveservices.azure.com/.default"
	apiVersion       = "2024-10-01"
	maxResponseBytes = 4 << 20
	maxPages         = 20
	maxDeployments   = 2000
	maxAccounts      = 256
	maxAttempts      = 3
	maxRetryDelay    = 5 * time.Second
	maxConcurrent    = 4
	endpointTTL      = time.Hour
)

// Timeout bounds one token or ARM request attempt. GroupTimeout bounds a whole
// discovery over all accounts. RetryDelay is the base wait before a repeated
// attempt after a transient error. Tests shorten them.
var (
	Timeout      = 20 * time.Second
	GroupTimeout = 45 * time.Second
	RetryDelay   = 500 * time.Millisecond
)

// Identity is the explicit service principal; it is never read from files or the CLI.
type Identity struct {
	ResourceID       string
	TenantID         string
	ClientID         string
	ClientSecret     string
	EndpointOverride string
}

// Deployment is one ARM deployment with a verdict whether it can answer chat requests.
// A deployment is identified by its account and its name; the same name can exist in several accounts.
type Deployment struct {
	Account string `json:"account"`
	Name    string `json:"name"`
	Model   string `json:"model"`
	Version string `json:"version,omitempty"`
	Usable  bool   `json:"usable"`
	Reason  string `json:"reason,omitempty"`
}

// Key identifies the deployment across accounts; names never contain "/".
func (d Deployment) Key() string { return d.Account + "/" + d.Name }

// Account is one discovered Cognitive Services account with its own endpoint.
type Account struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Location    string       `json:"location,omitempty"`
	Endpoint    string       `json:"endpoint"`
	Deployments []Deployment `json:"deployments"`
	RefreshedAt time.Time    `json:"refreshed_at"`
}

// Snapshot is the last good discovery. Warnings explain accounts or listings
// that could not be read; their last known data stays in the snapshot.
type Snapshot struct {
	AnchorID    string
	Accounts    []Account
	Warnings    []string
	RefreshedAt time.Time
}

// Deployments lists the deployments of all accounts, sorted by name and account.
func (s Snapshot) Deployments() []Deployment {
	out := []Deployment{}
	for _, a := range s.Accounts {
		out = append(out, a.Deployments...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Account < out[j].Account
	})
	return out
}

// Find looks a deployment up by account and name. Without an account (a
// selection saved before accounts existed) the anchor account wins, otherwise
// the name must be unique across accounts; ambiguous reports several matches.
func (s Snapshot) Find(account, name string) (a Account, d Deployment, found, ambiguous bool) {
	var matches []struct {
		a Account
		d Deployment
	}
	for _, candidate := range s.Accounts {
		if account != "" && !strings.EqualFold(candidate.Name, account) {
			continue
		}
		for _, dep := range candidate.Deployments {
			if dep.Name == name {
				matches = append(matches, struct {
					a Account
					d Deployment
				}{candidate, dep})
			}
		}
	}
	for _, m := range matches {
		if account == "" && strings.EqualFold(m.a.ID, s.AnchorID) {
			return m.a, m.d, true, false
		}
	}
	switch len(matches) {
	case 0:
		return Account{}, Deployment{}, false, false
	case 1:
		return matches[0].a, matches[0].d, true, false
	}
	return Account{}, Deployment{}, false, true
}

// Has reports whether the snapshot lists a chat-capable deployment of that account and name.
func (s Snapshot) Has(account, name string) bool {
	_, d, found, _ := s.Find(account, name)
	return found && d.Usable
}

// Target is where a chat request for a selected deployment goes: the endpoint
// of the account that holds the deployment.
type Target struct {
	Account  string
	Endpoint string
	Model    string
}

type Kind int

const (
	KindOther Kind = iota
	KindAuth
	KindForbidden
	KindNotFound
	KindTimeout
	KindUnreachable
	KindEndpoint
)

// Error is a user-facing failure of token or ARM requests.
type Error struct {
	Kind   Kind
	Status int
	msg    string
}

func (e *Error) Error() string { return e.msg }

func fail(kind Kind, status int, msg string) *Error {
	return &Error{Kind: kind, Status: status, msg: msg}
}

const authFailed = "Anmeldung mit dem Service Principal fehlgeschlagen. Tenant-ID, Client-ID und Client-Secret prüfen (läuft das Secret ab?)."

type Client struct {
	identity  Identity
	http      *http.Client
	loginURL  string
	armURL    string
	allowHTTP bool

	mu       sync.Mutex
	tokens   map[string]token
	snapshot Snapshot
	// verified holds the scheme://host of every endpoint that ARM reported for
	// an account of the group; requests are only signed for those.
	verified map[string]bool
	lookupAt map[string]time.Time

	refresh sync.Mutex
}

type token struct {
	value   string
	expires time.Time
}

// Option customizes New; the endpoint options exist for tests only.
type Option func(*Client)

// WithTestEndpoints points token and ARM requests to plain-HTTP test servers.
func WithTestEndpoints(login, arm string) Option {
	return func(c *Client) { c.loginURL, c.armURL, c.allowHTTP = login, arm, true }
}

// New validates the identity. The error text names the environment variables.
func New(id Identity, opts ...Option) (*Client, error) {
	id.ResourceID = strings.TrimSuffix(strings.TrimSpace(id.ResourceID), "/")
	id.TenantID, id.ClientID = strings.TrimSpace(id.TenantID), strings.TrimSpace(id.ClientID)
	id.EndpointOverride = strings.TrimSpace(id.EndpointOverride)
	var missing []string
	for _, v := range []struct{ name, value string }{{"AZURE_TENANT_ID", id.TenantID}, {"AZURE_CLIENT_ID", id.ClientID}, {"AZURE_CLIENT_SECRET", id.ClientSecret}} {
		if v.value == "" {
			missing = append(missing, v.name)
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("Foundry-Modus unvollständig: " + strings.Join(missing, ", ") + " fehlt")
	}
	if err := ValidateResourceID(id.ResourceID); err != nil {
		return nil, err
	}
	if !validName(id.TenantID, ".-") || !validName(id.ClientID, ".-") || strings.ContainsAny(id.ClientSecret, "\r\n\x00") {
		return nil, errors.New("AZURE_TENANT_ID, AZURE_CLIENT_ID oder AZURE_CLIENT_SECRET enthält ungültige Zeichen")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	c := &Client{
		identity: id,
		loginURL: "https://login.microsoftonline.com",
		armURL:   "https://management.azure.com",
		tokens:   map[string]token{},
		verified: map[string]bool{},
		lookupAt: map[string]time.Time{},
		http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	for _, opt := range opts {
		opt(c)
	}
	if id.EndpointOverride != "" {
		if _, err := NormalizeEndpoint(id.EndpointOverride, c.allowHTTP); err != nil {
			return nil, errors.New("AZURE_ENDPOINT ist ungültig: " + err.Error())
		}
	}
	return c, nil
}

func (c *Client) ResourceID() string { return c.identity.ResourceID }

// EndpointPinned reports whether AZURE_ENDPOINT overrides the discovered endpoint.
func (c *Client) EndpointPinned() bool { return c.identity.EndpointOverride != "" }

// Snapshot returns the last successful discovery without any network access.
func (c *Client) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot
}

func (c *Client) token(ctx context.Context, scope string) (string, error) {
	c.mu.Lock()
	t, ok := c.tokens[scope]
	c.mu.Unlock()
	if ok && time.Until(t.expires) > time.Minute {
		return t.value, nil
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	form := url.Values{
		"grant_type": {"client_credentials"}, "client_id": {c.identity.ClientID},
		"client_secret": {c.identity.ClientSecret}, "scope": {scope},
	}
	target := strings.TrimRight(c.loginURL, "/") + "/" + c.identity.TenantID + "/oauth2/v2.0/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fail(KindOther, 0, "Anmeldung bei Azure konnte nicht vorbereitet werden.")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", transportError(ctx, err, "Anmeldung bei Azure")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", transportError(ctx, err, "Anmeldung bei Azure")
	}
	if resp.StatusCode != http.StatusOK {
		// The body may echo details of the request; only the status is reported.
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return "", fail(KindAuth, resp.StatusCode, authFailed)
		}
		return "", fail(KindOther, resp.StatusCode, fmt.Sprintf("Die Anmeldung bei Azure antwortete mit HTTP %d.", resp.StatusCode))
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if json.Unmarshal(raw, &parsed) != nil || parsed.AccessToken == "" {
		return "", fail(KindOther, 0, "Die Anmeldung bei Azure lieferte kein gültiges Zugriffstoken.")
	}
	lifetime := time.Duration(parsed.ExpiresIn) * time.Second
	if lifetime <= 0 || lifetime > 24*time.Hour {
		lifetime = 5 * time.Minute
	}
	c.mu.Lock()
	c.tokens[scope] = token{parsed.AccessToken, time.Now().Add(lifetime)}
	c.mu.Unlock()
	return parsed.AccessToken, nil
}

// Authorize adds the inference token to a chat request and replaces any other
// credentials. It only signs for endpoints that ARM reported for an account of
// the configured resource group.
func (c *Client) Authorize(req *http.Request) error {
	if !c.isVerified(req.URL) {
		return fail(KindEndpoint, 0, "Das Ziel der Anfrage ist kein von Azure für die Konten der Ressourcengruppe gemeldeter Endpunkt; es wird nicht angemeldet.")
	}
	t, err := c.token(req.Context(), InferenceScope)
	if err != nil {
		return err
	}
	req.Header.Del("api-key")
	req.Header.Set("Authorization", "Bearer "+t)
	return nil
}

func transportError(ctx context.Context, err error, what string) error {
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return fail(KindTimeout, 0, "Zeitüberschreitung: "+what+" hat nicht rechtzeitig geantwortet.")
	}
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return fail(KindOther, 0, what+" wurde abgebrochen.")
	}
	return fail(KindUnreachable, 0, what+" ist nicht erreichbar. Netzwerk und Firewall des Servers prüfen.")
}

// armGet reads one ARM document. Transient failures (timeouts, 408, 429, 5xx)
// are repeated a few times with a short pause.
func (c *Client) armGet(ctx context.Context, rawURL string, target any) error {
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var wait time.Duration
		var transient bool
		if wait, transient, err = c.armGetOnce(ctx, rawURL, target); err == nil || !transient || attempt == maxAttempts-1 {
			return err
		}
		if wait <= 0 {
			wait = RetryDelay * time.Duration(attempt+1)
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return err
		}
	}
	return err
}

func (c *Client) armGetOnce(ctx context.Context, rawURL string, target any) (retryAfter time.Duration, transient bool, err error) {
	t, err := c.token(ctx, armScope)
	if err != nil {
		return 0, false, err
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false, fail(KindOther, 0, "Anfrage an Azure konnte nicht vorbereitet werden.")
	}
	req.Header.Set("Authorization", "Bearer "+t)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		err = transportError(ctx, err, "Azure Resource Manager")
		var fe *Error
		return 0, errors.As(err, &fe) && fe.Kind == KindTimeout && parent.Err() == nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return 0, false, fail(KindAuth, resp.StatusCode, authFailed)
	case resp.StatusCode == http.StatusForbidden:
		return 0, false, fail(KindForbidden, resp.StatusCode, "Zugriff auf die Ressource verweigert. Für die Ermittlung von Endpunkt und Deployments braucht der Service Principal auf der Ressource mindestens die Rolle „Reader“ (neue Rollenzuweisungen brauchen einige Minuten).")
	case resp.StatusCode == http.StatusNotFound:
		return 0, false, fail(KindNotFound, resp.StatusCode, "Die Ressource wurde nicht gefunden. AZURE_RESOURCE_ID prüfen.")
	case resp.StatusCode != http.StatusOK:
		err = fail(KindOther, resp.StatusCode, fmt.Sprintf("Azure Resource Manager antwortete mit HTTP %d.", resp.StatusCode))
		switch resp.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			if seconds, convErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); convErr == nil && seconds > 0 {
				if wait := time.Duration(seconds) * time.Second; wait <= maxRetryDelay {
					return wait, true, err
				}
				return 0, false, err
			}
			return 0, true, err
		}
		return 0, false, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		err = transportError(ctx, err, "Azure Resource Manager")
		var fe *Error
		return 0, errors.As(err, &fe) && fe.Kind == KindTimeout && parent.Err() == nil, err
	}
	if len(body) > maxResponseBytes || json.Unmarshal(body, target) != nil {
		return 0, false, fail(KindOther, 0, "Die Antwort von Azure Resource Manager ist ungültig oder zu groß.")
	}
	return 0, false, nil
}

func (c *Client) resourceURL(path string) string {
	return strings.TrimRight(c.armURL, "/") + path + "?" + url.Values{"api-version": {apiVersion}}.Encode()
}

func ValidateResourceID(raw string) error {
	parts := strings.Split(strings.TrimSuffix(raw, "/"), "/")
	if len(parts) != 9 || parts[0] != "" ||
		!strings.EqualFold(parts[1], "subscriptions") || !validSubscriptionID(parts[2]) ||
		!strings.EqualFold(parts[3], "resourceGroups") || !validSegment(parts[4]) ||
		!strings.EqualFold(parts[5], "providers") || !strings.EqualFold(parts[6], "Microsoft.CognitiveServices") ||
		!strings.EqualFold(parts[7], "accounts") || !validName(parts[8], "-") {
		return errors.New("AZURE_RESOURCE_ID muss eine Microsoft.CognitiveServices-Ressource bezeichnen (/subscriptions/…/resourceGroups/…/providers/Microsoft.CognitiveServices/accounts/…)")
	}
	return nil
}

func validSubscriptionID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

func validSegment(value string) bool {
	if value == "" || len(value) > 256 || value == "." || value == ".." {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune("/\\%?#:", r)
	})
}

// validName accepts ASCII letters, digits and the given extra characters.
func validName(value, extra string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && !strings.ContainsRune(extra, r) {
			return false
		}
	}
	return true
}
