// Package foundry lets transfer call an Azure AI Foundry / Azure OpenAI account
// with a service principal, the same way ai-ui and forecast-tool do: a
// client-credentials token (no SDK, no CLI) authorizes both the Azure Resource
// Manager (ARM) metadata calls that discover the endpoint and the deployments
// and the inference call itself. Error values carry German, user-facing text
// and never contain secrets, tokens or remote response bodies.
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
	endpointTTL      = time.Hour
)

// Timeout bounds one token or ARM request. Tests shorten it.
var Timeout = 20 * time.Second

// Identity is the explicit service principal; it is never read from files or the CLI.
type Identity struct {
	ResourceID       string
	TenantID         string
	ClientID         string
	ClientSecret     string
	EndpointOverride string
}

// Deployment is one ARM deployment with a verdict whether it can answer chat requests.
type Deployment struct {
	Name    string `json:"name"`
	Model   string `json:"model"`
	Version string `json:"version,omitempty"`
	Usable  bool   `json:"usable"`
	Reason  string `json:"reason,omitempty"`
}

// Snapshot is the result of the last successful discovery.
type Snapshot struct {
	Endpoint    string
	Deployments []Deployment
	RefreshedAt time.Time
}

// Has reports whether the snapshot lists a chat-capable deployment of that name.
func (s Snapshot) Has(name string) bool {
	for _, d := range s.Deployments {
		if d.Name == name {
			return d.Usable
		}
	}
	return false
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

	mu         sync.Mutex
	tokens     map[string]token
	endpoint   string
	endpointAt time.Time
	snapshot   Snapshot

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

// KnownEndpoint returns the endpoint known so far (pinned or discovered) without network access.
func (c *Client) KnownEndpoint() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.endpoint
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

// Authorize adds the inference token to a chat request and replaces any other credentials.
func (c *Client) Authorize(req *http.Request) error {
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

func (c *Client) armGet(ctx context.Context, rawURL string, target any) error {
	t, err := c.token(ctx, armScope)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fail(KindOther, 0, "Anfrage an Azure konnte nicht vorbereitet werden.")
	}
	req.Header.Set("Authorization", "Bearer "+t)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(ctx, err, "Azure Resource Manager")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return fail(KindAuth, resp.StatusCode, authFailed)
	case resp.StatusCode == http.StatusForbidden:
		return fail(KindForbidden, resp.StatusCode, "Zugriff auf die Ressource verweigert. Für die Ermittlung von Endpunkt und Deployments braucht der Service Principal auf der Ressource mindestens die Rolle „Reader“ (neue Rollenzuweisungen brauchen einige Minuten).")
	case resp.StatusCode == http.StatusNotFound:
		return fail(KindNotFound, resp.StatusCode, "Die Ressource wurde nicht gefunden. AZURE_RESOURCE_ID prüfen.")
	case resp.StatusCode != http.StatusOK:
		return fail(KindOther, resp.StatusCode, fmt.Sprintf("Azure Resource Manager antwortete mit HTTP %d.", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return transportError(ctx, err, "Azure Resource Manager")
	}
	if len(body) > maxResponseBytes || json.Unmarshal(body, target) != nil {
		return fail(KindOther, 0, "Die Antwort von Azure Resource Manager ist ungültig oder zu groß.")
	}
	return nil
}

func (c *Client) resourceURL(path string) string {
	return strings.TrimRight(c.armURL, "/") + path + "?" + url.Values{"api-version": {apiVersion}}.Encode()
}

type account struct {
	ID         string            `json:"id"`
	Properties accountProperties `json:"properties"`
}

func (c *Client) account(ctx context.Context) (string, error) {
	var a account
	if err := c.armGet(ctx, c.resourceURL(c.identity.ResourceID), &a); err != nil {
		return "", err
	}
	if !strings.EqualFold(strings.TrimSuffix(a.ID, "/"), c.identity.ResourceID) {
		return "", fail(KindOther, 0, "Die ARM-Antwort passt nicht zur konfigurierten Ressource.")
	}
	endpoint, err := selectEndpoint(a.Properties, c.identity.EndpointOverride, c.allowHTTP)
	if err != nil {
		return "", fail(KindEndpoint, 0, err.Error())
	}
	c.mu.Lock()
	c.endpoint, c.endpointAt = endpoint, time.Now()
	c.mu.Unlock()
	return endpoint, nil
}

// Endpoint returns the OpenAI-compatible base URL (…/openai/v1) of the resource.
// It is read from the ARM metadata and cached for an hour.
func (c *Client) Endpoint(ctx context.Context) (string, error) {
	c.mu.Lock()
	endpoint, at := c.endpoint, c.endpointAt
	c.mu.Unlock()
	if endpoint != "" && time.Since(at) < endpointTTL {
		return endpoint, nil
	}
	return c.account(ctx)
}

type armDeployment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	SKU  struct {
		Name string `json:"name"`
	} `json:"sku"`
	Properties struct {
		Model struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Format  string `json:"format"`
		} `json:"model"`
		ProvisioningState string            `json:"provisioningState"`
		Capabilities      map[string]string `json:"capabilities"`
	} `json:"properties"`
}

// Refresh reads endpoint and deployments from ARM and stores them as the snapshot.
func (c *Client) Refresh(ctx context.Context) (Snapshot, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	endpoint, err := c.account(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	next := c.resourceURL(c.identity.ResourceID + "/deployments")
	deployments := []Deployment{}
	seen := map[string]bool{}
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return Snapshot{}, fail(KindOther, 0, "Azure lieferte zu viele Deployment-Seiten.")
		}
		var response struct {
			Value    []armDeployment `json:"value"`
			NextLink string          `json:"nextLink"`
		}
		if err := c.armGet(ctx, next, &response); err != nil {
			return Snapshot{}, err
		}
		for _, raw := range response.Value {
			if !validSegment(raw.Name) || seen[strings.ToLower(raw.Name)] || len(deployments) >= maxDeployments {
				return Snapshot{}, fail(KindOther, 0, "Die Deployment-Liste von Azure enthält ungültige oder doppelte Namen.")
			}
			seen[strings.ToLower(raw.Name)] = true
			usable, reason := chatCapable(raw)
			deployments = append(deployments, Deployment{Name: raw.Name, Model: raw.Properties.Model.Name, Version: raw.Properties.Model.Version, Usable: usable, Reason: reason})
		}
		next = ""
		if response.NextLink != "" {
			if next, err = c.nextPage(response.NextLink); err != nil {
				return Snapshot{}, err
			}
		}
	}
	sort.Slice(deployments, func(i, j int) bool { return deployments[i].Name < deployments[j].Name })
	snap := Snapshot{Endpoint: endpoint, Deployments: deployments, RefreshedAt: time.Now().UTC()}
	c.mu.Lock()
	c.snapshot = snap
	c.mu.Unlock()
	return snap, nil
}

// nextPage accepts only a continuation of the same ARM deployments listing, so
// the bearer token can never be sent to another host or path.
func (c *Client) nextPage(raw string) (string, error) {
	invalid := fail(KindOther, 0, "Azure lieferte einen ungültigen Link zur nächsten Deployment-Seite.")
	base, err := url.Parse(c.armURL)
	if err != nil || len(raw) > 16384 {
		return "", invalid
	}
	next, err := url.Parse(raw)
	if err != nil || next.User != nil || next.Fragment != "" || next.Opaque != "" {
		return "", invalid
	}
	next = base.ResolveReference(next)
	if next.Scheme != base.Scheme || !strings.EqualFold(next.Host, base.Host) || !strings.EqualFold(next.Path, c.identity.ResourceID+"/deployments") {
		return "", invalid
	}
	query := next.Query()
	query.Set("api-version", apiVersion)
	next.RawQuery = query.Encode()
	return next.String(), nil
}

// chatCapable is a conservative filter: models that are known to need another
// API (embeddings, audio, images, Responses-only) are listed but not selectable.
func chatCapable(d armDeployment) (bool, string) {
	model := strings.ToLower(d.Properties.Model.Name)
	format := strings.ToLower(d.Properties.Model.Format)
	if !strings.EqualFold(d.Properties.ProvisioningState, "Succeeded") {
		return false, "Bereitstellung nicht abgeschlossen"
	}
	if strings.Contains(strings.ToLower(d.SKU.Name), "batch") {
		return false, "Batch-Deployment"
	}
	if format == "anthropic" || strings.HasPrefix(model, "claude-") {
		return false, "Anthropic-Modell"
	}
	for _, token := range strings.FieldsFunc(model, func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		switch token {
		case "embedding", "embeddings", "embed", "whisper", "tts", "audio", "realtime", "transcribe", "image", "sora", "dall", "flux", "codex", "instruct":
			return false, "kein Chat-Modell"
		}
	}
	if strings.HasPrefix(model, "text-embedding") || strings.HasPrefix(model, "dall-e") || strings.HasSuffix(model, "-pro") {
		return false, "kein Chat-Modell"
	}
	for key, value := range d.Properties.Capabilities {
		if strings.EqualFold(key, "chatCompletion") && !strings.EqualFold(value, "true") {
			return false, "kein Chat-Modell"
		}
	}
	return true, ""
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
