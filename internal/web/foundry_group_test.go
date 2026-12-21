package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/foundry"
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

const groupRoot = "/subscriptions/00000000-1111-2222-3333-444444444444/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts"

type groupDeployment struct{ name, model, format string }

// groupAccount is one account with its own inference server, so a request that
// goes to the wrong endpoint is visible.
type groupAccount struct {
	name, kind, location string
	deployments          []groupDeployment
	status               int
	inference            *httptest.Server
	mu                   sync.Mutex
	requests             []string
}

func (a *groupAccount) id() string { return groupRoot + "/" + a.name }

func (a *groupAccount) requestLog() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.requests...)
}

// groupMock plays login and ARM for a resource group with several accounts.
type groupMock struct {
	*httptest.Server
	mu         sync.Mutex
	accounts   []*groupAccount
	listStatus int
}

func newGroupMock(t *testing.T, accounts ...*groupAccount) *groupMock {
	t.Helper()
	m := &groupMock{accounts: accounts}
	for _, a := range accounts {
		a := a
		a.inference = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			a.mu.Lock()
			a.requests = append(a.requests, r.URL.Path+" "+body.Model+" "+r.Header.Get("Authorization"))
			a.mu.Unlock()
			if strings.HasSuffix(r.URL.Path, "/responses") {
				fmt.Fprintf(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Titel aus %s"}]}]}`, a.name)
				return
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"content":"Titel aus %s"}}]}`, a.name)
		}))
		t.Cleanup(a.inference.Close)
	}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.Close)
	return m
}

func (m *groupMock) set(f func(*groupMock)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

func (m *groupMock) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	accounts, listStatus := m.accounts, m.listStatus
	m.mu.Unlock()
	path := r.URL.Path
	if strings.HasSuffix(path, "/oauth2/v2.0/token") {
		_ = r.ParseForm()
		token := armToken
		if r.Form.Get("scope") == foundry.InferenceScope {
			token = inferenceToken
		}
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600}`, token)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+armToken {
		w.WriteHeader(401)
		return
	}
	if path == groupRoot {
		if listStatus != 0 {
			w.WriteHeader(listStatus)
			return
		}
		var items []string
		for _, a := range accounts {
			items = append(items, fmt.Sprintf(`{"id":%q,"kind":%q}`, a.id(), a.kind))
		}
		fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items, ","))
		return
	}
	for _, a := range accounts {
		m.mu.Lock()
		status, deployments := a.status, a.deployments
		m.mu.Unlock()
		switch path {
		case a.id():
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			fmt.Fprintf(w, `{"id":%q,"kind":%q,"location":%q,"properties":{"endpoints":{"OpenAI Language Model Instance API":%q}}}`, a.id(), a.kind, a.location, a.inference.URL+"/openai/v1")
			return
		case a.id() + "/deployments":
			if status != 0 {
				w.WriteHeader(status)
				return
			}
			var items []string
			for _, d := range deployments {
				items = append(items, fmt.Sprintf(`{"id":%q,"name":%q,"properties":{"model":{"name":%q,"version":"1","format":%q},"provisioningState":"Succeeded"}}`, a.id()+"/deployments/"+d.name, d.name, d.model, d.format))
			}
			fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items, ","))
			return
		}
	}
	w.WriteHeader(404)
}

func openAI(name, model string) groupDeployment { return groupDeployment{name, model, "OpenAI"} }

// ownerAccounts is the owner's resource group: the anchor only holds embeddings,
// the chat deployments live in a neighbour account in another region.
func ownerAccounts() []*groupAccount {
	return []*groupAccount{
		{name: "ddf6-msfoundry", kind: "AIServices", location: "swedencentral", deployments: []groupDeployment{openAI("embed", "text-embedding-3-large")}},
		{name: "ddf6-foundry-pl", kind: "AIServices", location: "polandcentral", deployments: []groupDeployment{
			openAI("gpt-6.2-astra", "gpt-6.2-astra"), openAI("gpt-6.3-astra", "gpt-6.3-astra"), {"flux", "FLUX.2-pro", "BlackForestLabs"}}},
		{name: "ddf6-images-pl", kind: "OpenAI", location: "polandcentral", deployments: []groupDeployment{openAI("gpt-image-2.5-sunburst", "gpt-image-2.5-sunburst")}},
		{name: "ddf6-documents", kind: "FormRecognizer", location: "swedencentral", status: 500},
	}
}

type groupRig struct {
	h    http.Handler
	mock *groupMock
	st   *store.Store
	logs *bytes.Buffer
}

func newGroupRig(t *testing.T, accounts ...*groupAccount) *groupRig {
	t.Helper()
	oldRetry := foundry.RetryDelay
	foundry.RetryDelay = time.Millisecond
	t.Cleanup(func() { foundry.RetryDelay = oldRetry })
	st, err := store.Open(t.TempDir(), "server test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := &groupRig{mock: newGroupMock(t, accounts...), st: st, logs: &bytes.Buffer{}}
	rig.restart(t)
	return rig
}

// restart builds a new server over the same store: the discovery snapshot is gone.
func (r *groupRig) restart(t *testing.T) {
	t.Helper()
	cfg := config.Config{
		MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute,
		AzureResourceID: groupRoot + "/ddf6-msfoundry", AzureTenantID: "tenant-1", AzureClientID: "client-1", AzureClientSecret: testSecret,
	}
	h, err := New(r.st, cfg, slog.New(slog.NewTextHandler(r.logs, nil)), WithFoundryOptions(foundry.WithTestEndpoints(r.mock.URL, r.mock.URL)))
	if err != nil {
		t.Fatal(err)
	}
	r.h = h
}

func (r *groupRig) call(t *testing.T, method, path, body string, status int) map[string]any {
	t.Helper()
	var out map[string]any
	asJSON(t, request(t, r.h, method, path, body), status, &out)
	return out
}

func (r *groupRig) foundryView(t *testing.T, view map[string]any) map[string]any {
	t.Helper()
	if ai, ok := view["ai"].(map[string]any); ok {
		view = ai
	}
	return view["foundry"].(map[string]any)
}

func deploymentKeys(f map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, d := range f["deployments"].([]any) {
		d := d.(map[string]any)
		out[d["account"].(string)+"/"+d["name"].(string)] = d["usable"].(bool)
	}
	return out
}

func TestFoundryGroupFindsChatDeploymentInNeighbourAccount(t *testing.T) {
	accounts := ownerAccounts()
	rig := newGroupRig(t, accounts...)
	anchor, neighbour := accounts[0], accounts[1]

	refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	f := rig.foundryView(t, refreshed)
	keys := deploymentKeys(f)
	if refreshed["ok"] != true || len(f["accounts"].([]any)) != 3 || len(f["warnings"].([]any)) != 0 {
		t.Fatalf("refresh: %v", refreshed)
	}
	if !keys["ddf6-foundry-pl/gpt-6.3-astra"] || keys["ddf6-foundry-pl/flux"] || keys["ddf6-msfoundry/embed"] || len(keys) != 5 {
		t.Fatalf("deployments of all accounts, classified: %v", keys)
	}
	if !strings.Contains(refreshed["message"].(string), "5 Deployments in 3 Konten") {
		t.Errorf("message: %v", refreshed["message"])
	}

	// The owner's case: the anchor has no chat model, the neighbour in another region does.
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"embed","account":"ddf6-msfoundry"}`, 400)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-6.3-astra","account":"ddf6-msfoundry"}`, 400)
	saved := rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-6.3-astra","account":"ddf6-foundry-pl"}`, 200)
	sf := rig.foundryView(t, saved)
	if saved["ready"] != true || sf["account"] != "ddf6-foundry-pl" || sf["deployment"] != "gpt-6.3-astra" || sf["endpoint"] != neighbour.inference.URL+"/openai/v1" {
		t.Fatalf("saved: %v", saved)
	}
	if test := rig.call(t, "POST", "/api/settings/ai/test", `{}`, 200); test["ok"] != true {
		t.Fatalf("connection test: %v", test)
	}
	if title := rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200); title["title"] != "Titel aus ddf6-foundry-pl" || title["source"] != "ai" {
		t.Fatalf("title: %v", title)
	}
	if len(anchor.requestLog()) != 0 {
		t.Errorf("nothing may go to the anchor's endpoint: %v", anchor.requestLog())
	}
	for _, line := range neighbour.requestLog() {
		if line != "/openai/v1/responses gpt-6.3-astra Bearer "+inferenceToken {
			t.Errorf("request to the neighbour: %q", line)
		}
	}
	if len(neighbour.requestLog()) != 2 {
		t.Errorf("test and title: %v", neighbour.requestLog())
	}

	// After a restart the stored selection finds its account again without a refresh.
	rig.restart(t)
	if title := rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200); title["source"] != "ai" {
		t.Fatalf("title after restart: %v", title)
	}
}

func TestFoundrySameDeploymentNameInTwoAccounts(t *testing.T) {
	accounts := ownerAccounts()
	accounts[2].deployments = append(accounts[2].deployments, openAI("gpt-6.3-astra", "gpt-6.3-astra"))
	rig := newGroupRig(t, accounts...)
	rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)

	if resp := rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-6.3-astra"}`, 400); !strings.Contains(resp["error"].(string), "mehreren Konten") {
		t.Fatalf("ambiguous name without account: %v", resp)
	}
	for _, account := range []string{"ddf6-images-pl", "ddf6-foundry-pl"} {
		saved := rig.call(t, "PUT", "/api/settings/ai", fmt.Sprintf(`{"enabled":true,"deployment":"gpt-6.3-astra","account":%q}`, account), 200)
		if rig.foundryView(t, saved)["account"] != account {
			t.Fatalf("saved: %v", saved)
		}
		rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200)
	}
	if len(accounts[2].requestLog()) != 1 || len(accounts[1].requestLog()) != 1 {
		t.Errorf("each selection goes to its own account: images-pl=%v foundry-pl=%v", accounts[2].requestLog(), accounts[1].requestLog())
	}
}

func TestFoundryLegacySelectionWithoutAccountKeepsWorking(t *testing.T) {
	accounts := ownerAccounts()
	rig := newGroupRig(t, accounts...)
	// A selection saved before accounts existed: only the deployment name.
	payload, _ := json.Marshal(map[string]any{"enabled": true, "deployment": "gpt-6.3-astra"})
	if err := rig.st.SetSetting(aiSettingName, payload); err != nil {
		t.Fatal(err)
	}
	view := rig.call(t, "GET", "/api/settings/ai", "", 200)
	if view["ready"] != true || rig.foundryView(t, view)["deployment"] != "gpt-6.3-astra" {
		t.Fatalf("legacy selection stays valid: %v", view)
	}
	if title := rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200); title["title"] != "Titel aus ddf6-foundry-pl" {
		t.Fatalf("the unique name is found in the neighbour account: %v", title)
	}
	raw, _, _ := rig.st.Setting(aiSettingName)
	if !strings.Contains(string(raw), `"account":"ddf6-foundry-pl"`) {
		t.Errorf("the account is stored with the selection: %s", raw)
	}
	if got := rig.foundryView(t, rig.call(t, "GET", "/api/settings/ai", "", 200))["account"]; got != "ddf6-foundry-pl" {
		t.Errorf("view account: %v", got)
	}
}

func TestFoundryGroupListingRefusedKeepsAnchor(t *testing.T) {
	accounts := ownerAccounts()
	accounts[0].deployments = append(accounts[0].deployments, openAI("anchor-chat", "gpt-4o"))
	rig := newGroupRig(t, accounts...)
	rig.mock.set(func(m *groupMock) { m.listStatus = 403 })

	refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	f := rig.foundryView(t, refreshed)
	warnings := fmt.Sprint(f["warnings"])
	if refreshed["ok"] != true || !strings.Contains(warnings, "Reader") || !strings.Contains(warnings, "Ressourcengruppe") {
		t.Fatalf("a refused listing is a warning: %v", refreshed)
	}
	if keys := deploymentKeys(f); len(keys) != 2 || !keys["ddf6-msfoundry/anchor-chat"] {
		t.Fatalf("anchor stays usable: %v", keys)
	}
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"anchor-chat"}`, 200)
	if title := rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200); title["title"] != "Titel aus ddf6-msfoundry" {
		t.Fatalf("title: %v", title)
	}
}

func TestFoundryFailingAccountKeepsOthersAndLastData(t *testing.T) {
	accounts := ownerAccounts()
	rig := newGroupRig(t, accounts...)
	rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	rig.call(t, "PUT", "/api/settings/ai", `{"enabled":true,"deployment":"gpt-6.3-astra","account":"ddf6-foundry-pl"}`, 200)

	rig.mock.set(func(m *groupMock) { accounts[1].status = 503 })
	refreshed := rig.call(t, "POST", "/api/settings/ai/deployments", "", 200)
	f := rig.foundryView(t, refreshed)
	if refreshed["ok"] != true || !strings.Contains(fmt.Sprint(f["warnings"]), "ddf6-foundry-pl") || !deploymentKeys(f)["ddf6-foundry-pl/gpt-6.3-astra"] || len(f["accounts"].([]any)) != 3 {
		t.Fatalf("last data of the failing account stays: %v", refreshed)
	}
	if title := rig.call(t, "POST", "/api/title", `{"content":"Notiz"}`, 200); title["source"] != "ai" {
		t.Fatalf("the saved selection keeps working from the last good data: %v", title)
	}
}
