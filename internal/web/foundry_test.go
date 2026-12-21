package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/ai"
	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/foundry"
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

const (
	testSecret     = "client-secret-DO-NOT-LEAK"
	testResourceID = "/subscriptions/00000000-1111-2222-3333-444444444444/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts/res1"
	armToken       = "arm-token-DO-NOT-LEAK"
	inferenceToken = "inference-token-DO-NOT-LEAK"
)

// azureMock plays login, ARM and the chat endpoint of one resource.
type azureMock struct {
	*httptest.Server
	mu           sync.Mutex
	tokenScopes  []string
	chatModels   []string
	chatAuth     []string
	chatAPIKeys  []string
	respModels   []string
	respEfforts  []string
	armStatus    int
	chatStatus   int
	chatDelay    time.Duration
	armDelay     time.Duration
	wrongSecret  bool
	metadataBase string
}

func newAzureMock(t *testing.T) *azureMock {
	t.Helper()
	m := &azureMock{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tenant-1/oauth2/v2.0/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		m.mu.Lock()
		m.tokenScopes = append(m.tokenScopes, r.Form.Get("scope"))
		wrong := m.wrongSecret
		m.mu.Unlock()
		if wrong || r.Form.Get("client_secret") != testSecret || r.Form.Get("client_id") != "client-1" || r.Form.Get("grant_type") != "client_credentials" {
			w.WriteHeader(401)
			// A real login error echoes request details; transfer must not pass them on.
			fmt.Fprintf(w, `{"error":"invalid_client","error_description":"secret %s rejected"}`, testSecret)
			return
		}
		token := armToken
		if r.Form.Get("scope") == foundry.InferenceScope {
			token = inferenceToken
		}
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"token_type":"Bearer"}`, token)
	})
	mux.HandleFunc("GET "+testResourceID, func(w http.ResponseWriter, r *http.Request) {
		if status := m.arm(r); status != 200 {
			w.WriteHeader(status)
			return
		}
		base := m.metadataBase
		if base == "" {
			base = m.URL
		}
		fmt.Fprintf(w, `{"id":%q,"properties":{"endpoints":{"OpenAI Language Model Instance API":%q}}}`, testResourceID, base+"/openai/v1")
	})
	mux.HandleFunc("GET "+testResourceID+"/deployments", func(w http.ResponseWriter, r *http.Request) {
		if status := m.arm(r); status != 200 {
			w.WriteHeader(status)
			return
		}
		item := func(name, model, state string) string {
			format := "OpenAI"
			if strings.HasPrefix(model, "phi") {
				format = "Microsoft"
			}
			return fmt.Sprintf(`{"id":%q,"name":%q,"properties":{"model":{"name":%q,"version":"1","format":%q},"provisioningState":%q}}`, testResourceID+"/deployments/"+name, name, model, format, state)
		}
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprintf(w, `{"value":[%s,%s,%s,%s]}`, item("embed", "text-embedding-3-large", "Succeeded"), item("astra", "gpt-6.3-astra", "Succeeded"),
				item("phi", "phi-4-mini-instruct", "Succeeded"), item("mystery", "mystery-model-9", "Succeeded"))
			return
		}
		fmt.Fprintf(w, `{"value":[%s,%s],"nextLink":%q}`, item("gpt-4o-mini", "gpt-4o-mini", "Succeeded"), item("gpt-busy", "gpt-4o", "Creating"),
			m.URL+testResourceID+"/deployments?api-version=2024-10-01&page=2")
	})
	mux.HandleFunc("POST /openai/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.chatModels = append(m.chatModels, fmt.Sprint(body["model"]))
		m.chatAuth = append(m.chatAuth, r.Header.Get("Authorization"))
		m.chatAPIKeys = append(m.chatAPIKeys, r.Header.Get("api-key"))
		status, delay := m.chatStatus, m.chatDelay
		m.mu.Unlock()
		time.Sleep(delay)
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Foundry-Titel"}}}})
	})
	mux.HandleFunc("POST /openai/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string `json:"model"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.respModels = append(m.respModels, body.Model)
		m.respEfforts = append(m.respEfforts, body.Reasoning.Effort)
		m.chatAuth = append(m.chatAuth, r.Header.Get("Authorization"))
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{
			map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "Responses-Titel"}}},
		}})
	})
	m.Server = httptest.NewServer(mux)
	t.Cleanup(m.Close)
	return m
}

func (m *azureMock) arm(r *http.Request) int {
	m.mu.Lock()
	status, delay := m.armStatus, m.armDelay
	m.mu.Unlock()
	time.Sleep(delay)
	if r.Header.Get("Authorization") != "Bearer "+armToken {
		return 401
	}
	return max(status, 200)
}

func (m *azureMock) set(f func(*azureMock)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

type foundryRig struct {
	h    http.Handler
	mock *azureMock
	logs *bytes.Buffer
	st   *store.Store
	dir  string
	// seen collects every response body for the secret scan.
	seen []string
}

func foundryConfig(override func(*config.Config)) config.Config {
	cfg := config.Config{
		MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute,
		AzureResourceID: testResourceID, AzureTenantID: "tenant-1", AzureClientID: "client-1", AzureClientSecret: testSecret,
	}
	if override != nil {
		override(&cfg)
	}
	return cfg
}

func newFoundryRig(t *testing.T, override func(*config.Config)) *foundryRig {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, "server test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := &foundryRig{mock: newAzureMock(t), logs: &bytes.Buffer{}, st: st, dir: dir}
	rig.h = rig.server(t, foundryConfig(override))
	return rig
}

func (r *foundryRig) server(t *testing.T, cfg config.Config) http.Handler {
	t.Helper()
	log := slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h, err := New(r.st, cfg, log, WithFoundryOptions(foundry.WithTestEndpoints(r.mock.URL, r.mock.URL)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (r *foundryRig) call(t *testing.T, method, path, body string, status int) map[string]any {
	t.Helper()
	w := request(t, r.h, method, path, body)
	r.seen = append(r.seen, w.Body.String())
	var out map[string]any
	asJSON(t, w, status, &out)
	return out
}

func (r *foundryRig) assertNoSecrets(t *testing.T) {
	t.Helper()
	haystacks := map[string]string{"logs": r.logs.String(), "responses": strings.Join(r.seen, "\n")}
	for _, name := range []string{"transfer.db", "transfer.db-wal"} {
		raw, _ := os.ReadFile(filepath.Join(r.dir, name))
		haystacks[name] = string(raw)
	}
	for where, text := range haystacks {
		for _, secret := range []string{testSecret, armToken, inferenceToken} {
			if strings.Contains(text, secret) {
				t.Fatalf("%s contain a secret: %q", where, secret)
			}
		}
	}
}

func deploymentNames(view map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, d := range view["deployments"].([]any) {
		d := d.(map[string]any)
		out[d["name"].(string)] = d["usable"].(bool)
	}
	return out
}

func TestFoundryModeDiscoversDeploymentsAndWritesTitles(t *testing.T) {
	rig := newFoundryRig(t, nil)
	view := rig.call(t, "GET", "/api/settings/ai", "", 200)
	f := view["foundry"].(map[string]any)
	if view["mode"] != "foundry" || view["ready"] != false || f["resource_id"] != testResourceID || f["endpoint_pinned"] != false {
		t.Fatalf("initial view: %v", view)
	}
	if len(f["deployments"].([]any)) != 0 {
		t.Fatalf("nothing is discovered before the first refresh: %v", f)
	}

	refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	f = refreshed["ai"].(map[string]any)["foundry"].(map[string]any)
	if refreshed["ok"] != true || f["endpoint"] != rig.mock.URL+"/openai/v1" {
		t.Fatalf("refresh: %v", refreshed)
	}
	names := deploymentNames(f)
	if len(names) != 6 || !names["gpt-4o-mini"] || names["gpt-busy"] || names["embed"] || !names["astra"] || !names["phi"] || names["mystery"] {
		t.Fatalf("pagination or classification wrong: %v", names)
	}

	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"embed"}`, 400)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gibt-es-nicht"}`, 400)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true}`, 400)
	saved := rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-4o-mini"}`, 200)
	if saved["ready"] != true || saved["foundry"].(map[string]any)["deployment"] != "gpt-4o-mini" {
		t.Fatalf("saved: %v", saved)
	}
	if got := rig.call(t, "GET", "/api/settings/ai", "", 200); got["ready"] != true {
		t.Fatalf("selection not persisted: %v", got)
	}

	test := rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200)
	if test["ok"] != true {
		t.Fatalf("connection test: %v", test)
	}
	title := rig.call(t, "POST", "/api/title", `{"content":"Irgendein Inhalt"}`, 200)
	if title["title"] != "Foundry-Titel" || title["source"] != "ai" {
		t.Fatalf("title: %v", title)
	}
	rig.mock.set(func(m *azureMock) {
		if len(m.chatModels) != 2 || m.chatModels[1] != "gpt-4o-mini" {
			t.Errorf("deployment is sent as model: %v", m.chatModels)
		}
		for i := range m.chatAuth {
			if m.chatAuth[i] != "Bearer "+inferenceToken || m.chatAPIKeys[i] != "" {
				t.Errorf("chat must carry the inference token only: %q %q", m.chatAuth[i], m.chatAPIKeys[i])
			}
		}
		scopes := map[string]int{}
		for _, s := range m.tokenScopes {
			scopes[s]++
		}
		if scopes[foundry.InferenceScope] != 1 || len(scopes) != 2 {
			t.Errorf("tokens must be requested per scope and cached: %v", scopes)
		}
	})
	rig.assertNoSecrets(t)
}

func TestFoundryModeUsesResponsesForGPT6AndExplainsUnselectableDeployments(t *testing.T) {
	rig := newFoundryRig(t, nil)
	refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	reasons := map[string]string{}
	for _, d := range refreshed["ai"].(map[string]any)["foundry"].(map[string]any)["deployments"].([]any) {
		d := d.(map[string]any)
		reasons[d["name"].(string)], _ = d["reason"].(string)
	}
	if reasons["astra"] != "" || reasons["phi"] != "" || !strings.Contains(reasons["mystery"], "Profil-Tabelle") || !strings.Contains(reasons["embed"], "Embedding") {
		t.Fatalf("reasons: %v", reasons)
	}
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"astra"}`, 200)
	if test := rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200); test["ok"] != true {
		t.Fatalf("connection test: %v", test)
	}

	// A restart loses the snapshot; the saved selection keeps working without saving again.
	rig.h = rig.server(t, foundryConfig(nil))
	title := rig.call(t, "POST", "/api/title", `{"content":"Irgendein Inhalt"}`, 200)
	if title["title"] != "Responses-Titel" || title["source"] != "ai" {
		t.Fatalf("title: %v", title)
	}
	rig.mock.set(func(m *azureMock) {
		if len(m.chatModels) != 0 || len(m.respModels) != 2 || m.respModels[0] != "astra" || m.respEfforts[1] != "low" {
			t.Errorf("Responses API with deployment name and lowest effort: chat=%v responses=%v %v", m.chatModels, m.respModels, m.respEfforts)
		}
		for _, auth := range m.chatAuth {
			if auth != "Bearer "+inferenceToken {
				t.Errorf("inference token expected: %q", auth)
			}
		}
	})
	rig.assertNoSecrets(t)
}

func TestFoundryModeExplainsMissingRoles(t *testing.T) {
	rig := newFoundryRig(t, nil)
	rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-4o-mini"}`, 200)

	rig.mock.set(func(m *azureMock) { m.armStatus = 403 })
	refresh := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	if refresh["ok"] != false || !strings.Contains(refresh["message"].(string), "Reader") {
		t.Fatalf("refresh without Reader: %v", refresh)
	}
	rig.mock.set(func(m *azureMock) { m.armStatus = 404 })
	if refresh = rig.call(t, "POST", "/api/settings/ai/deployments", "", 200); !strings.Contains(refresh["message"].(string), "AZURE_RESOURCE_ID") {
		t.Fatalf("unknown resource: %v", refresh)
	}

	rig.mock.set(func(m *azureMock) { m.chatStatus = 403 })
	test := rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200)
	if test["ok"] != false || !strings.Contains(test["message"].(string), "Cognitive Services OpenAI User") {
		t.Fatalf("test without inference role: %v", test)
	}
	title := rig.call(t, "POST", "/api/title", `{"content":"# Lokaler Titel\nText"}`, 200)
	if title["source"] != "local" || title["title"] != "Lokaler Titel" {
		t.Fatalf("a failing endpoint falls back to the local title: %v", title)
	}

	rig.mock.set(func(m *azureMock) { m.chatStatus = 404 })
	if test = rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200); !strings.Contains(test["message"].(string), "gpt-4o-mini") {
		t.Fatalf("missing deployment: %v", test)
	}

	rig.mock.set(func(m *azureMock) { m.wrongSecret = true })
	rig2 := &foundryRig{mock: rig.mock, logs: rig.logs, st: rig.st, dir: rig.dir, seen: rig.seen}
	rig2.h = rig2.server(t, foundryConfig(nil))
	test = rig2.call(t, "POST", "/api/settings/ai/test", `{}`, 200)
	if test["ok"] != false || !strings.Contains(test["message"].(string), "Client-Secret") {
		t.Fatalf("rejected secret: %v", test)
	}
	rig2.assertNoSecrets(t)
}

func TestFoundryModeTimeout(t *testing.T) {
	rig := newFoundryRig(t, nil)
	rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-4o-mini"}`, 200)
	old, oldRetry := ai.Timeout, foundry.RetryDelay
	ai.Timeout, foundry.RetryDelay = 150*time.Millisecond, time.Millisecond
	t.Cleanup(func() { ai.Timeout, foundry.RetryDelay = old, oldRetry })
	rig.mock.set(func(m *azureMock) { m.chatDelay = time.Second })

	test := rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200)
	if test["ok"] != false || !strings.Contains(test["message"].(string), "Zeitüberschreitung") {
		t.Fatalf("test timeout: %v", test)
	}
	start := time.Now()
	title := rig.call(t, "POST", "/api/title", `{"content":"Notiz zum Umzug"}`, 200)
	if title["source"] != "local" || title["title"] != "Notiz zum Umzug" || time.Since(start) > 800*time.Millisecond {
		t.Fatalf("title timeout: %v after %v", title, time.Since(start))
	}

	oldARM := foundry.Timeout
	foundry.Timeout = 150 * time.Millisecond
	t.Cleanup(func() { foundry.Timeout = oldARM })
	rig.mock.set(func(m *azureMock) { m.armDelay = time.Second })
	slow := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	if slow["ok"] != false || !strings.Contains(slow["message"].(string), "Zeitüberschreitung") {
		t.Fatalf("ARM timeout: %v", slow)
	}
}

func TestFoundryEnvironmentWinsOverManualSettings(t *testing.T) {
	rig := newFoundryRig(t, nil)
	manual, err := New(rig.st, config.Config{MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	putAI(t, manual, map[string]any{"enabled": true, "provider": "openai", "endpoint": "https://manuell.example.com/v1", "model": "manual-model", "api_key": "sk-manual-key"}, 200)

	view := rig.call(t, "GET", "/api/settings/ai", "", 200)
	if view["mode"] != "foundry" || view["endpoint"] != "" || view["model"] != "" || view["key_set"] != false || view["ready"] != false {
		t.Fatalf("manual fields must not apply in Foundry mode: %v", view)
	}
	// Manual input in the request body is ignored; only the switch and the deployment count.
	rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-4o-mini","endpoint":"https://evil.example.com","api_key":"x"}`, 200)
	title := rig.call(t, "POST", "/api/title", `{"content":"Text"}`, 200)
	if title["source"] != "ai" {
		t.Fatalf("Foundry settings must be used: %v", title)
	}

	// Without the environment the untouched manual setup applies again.
	back := map[string]any{}
	asJSON(t, request(t, manual, "GET", "/api/settings/ai", ""), 200, &back)
	if back["mode"] != "manual" || back["endpoint"] != "https://manuell.example.com/v1" || back["model"] != "manual-model" || back["key_set"] != true {
		t.Fatalf("manual configuration was changed: %v", back)
	}
}

func TestFoundryEndpointOverrideIsPinnedAndVerified(t *testing.T) {
	rig := newFoundryRig(t, nil)
	rig.h = rig.server(t, foundryConfig(func(c *config.Config) { c.AzureEndpoint = rig.mock.URL + "/openai/v1" }))
	view := rig.call(t, "GET", "/api/settings/ai", "", 200)["foundry"].(map[string]any)
	if view["endpoint_pinned"] != true {
		t.Fatalf("override not reported: %v", view)
	}
	if refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200); refreshed["ok"] != true {
		t.Fatalf("matching override: %v", refreshed)
	}

	// The bearer token may only go to a host the resource advertises itself.
	rig.h = rig.server(t, foundryConfig(func(c *config.Config) { c.AzureEndpoint = "https://angreifer.example.com/openai/v1" }))
	refused := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	if refused["ok"] != false || !strings.Contains(refused["message"].(string), "AZURE_ENDPOINT") {
		t.Fatalf("foreign override: %v", refused)
	}
	rig.mock.set(func(m *azureMock) {
		if len(m.chatAuth) != 0 {
			t.Error("token sent to a chat endpoint despite a failed check")
		}
	})
}

func TestFoundryIncompleteConfigurationIsReportedAndFallsBack(t *testing.T) {
	for name, override := range map[string]func(*config.Config){
		"Tenant fehlt":    func(c *config.Config) { c.AzureTenantID = "" },
		"Secret fehlt":    func(c *config.Config) { c.AzureClientSecret = "" },
		"Resource kaputt": func(c *config.Config) { c.AzureResourceID = "/subscriptions/x" },
	} {
		t.Run(name, func(t *testing.T) {
			rig := newFoundryRig(t, override)
			view := rig.call(t, "GET", "/api/settings/ai", "", 200)
			f := view["foundry"].(map[string]any)
			if view["mode"] != "foundry" || view["ready"] != false || f["error"] == "" || f["error"] == nil {
				t.Fatalf("view: %v", view)
			}
			rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-4o-mini"}`, 400)
			if refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200); refreshed["ok"] != false {
				t.Fatalf("refresh: %v", refreshed)
			}
			title := rig.call(t, "POST", "/api/title", `{"content":"# Lokal\nx"}`, 200)
			if title["source"] != "local" {
				t.Fatalf("title: %v", title)
			}
		})
	}
	rig := newFoundryRig(t, func(c *config.Config) { c.AzureTenantID = "" })
	if got := rig.call(t, "GET", "/api/settings/ai", "", 200)["foundry"].(map[string]any)["error"].(string); !strings.Contains(got, "AZURE_TENANT_ID") {
		t.Fatalf("the message must name the variable: %q", got)
	}
}

func TestRefreshDeploymentsRequiresFoundryMode(t *testing.T) {
	_, h := testServer(t)
	asJSON(t, request(t, h, "POST", "/api/settings/ai/deployments", ""), 404, nil)
	var view map[string]any
	asJSON(t, request(t, h, "GET", "/api/settings/ai", ""), 200, &view)
	if view["mode"] != "manual" || view["foundry"] != nil {
		t.Fatalf("manual mode view: %v", view)
	}
}
