package foundry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	groupPrefix = "/subscriptions/00000000-1111-2222-3333-444444444444/resourceGroups/rg"
	accountRoot = groupPrefix + "/providers/Microsoft.CognitiveServices/accounts"
)

type mockDeployment struct{ name, model, format string }

type mockAccount struct {
	name, kind, location string
	deployments          []mockDeployment
	accountStatus        int
	deploymentStatus     int
	delay                time.Duration
}

func (a mockAccount) id() string { return accountRoot + "/" + a.name }

// endpoint is distinct per account; chat requests never reach the mock, only ARM does.
func (a mockAccount) endpoint() string { return "http://" + a.name + ".openai.test/openai/v1" }

// groupMock plays login and ARM for a resource group with several accounts.
type groupMock struct {
	*httptest.Server
	mu         sync.Mutex
	accounts   []mockAccount
	listStatus int
	listLink   func(base string) string
	pageLink   func(base string) string
	hits       map[string]int
	running    int
	maxRunning int
}

func newGroupMock(t *testing.T, accounts ...mockAccount) *groupMock {
	t.Helper()
	m := &groupMock{accounts: accounts, hits: map[string]int{}}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.Close)
	return m
}

func (m *groupMock) set(f func(*groupMock)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

func (m *groupMock) count(path string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[path]
}

func (m *groupMock) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	m.mu.Lock()
	m.hits[path]++
	m.running++
	m.maxRunning = max(m.maxRunning, m.running)
	accounts, listStatus := append([]mockAccount(nil), m.accounts...), m.listStatus
	listLink, pageLink := m.listLink, m.pageLink
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running--
		m.mu.Unlock()
	}()
	if strings.HasSuffix(path, "/oauth2/v2.0/token") {
		_ = r.ParseForm()
		fmt.Fprintf(w, `{"access_token":"token-%s","expires_in":3600}`, r.Form.Get("scope"))
		return
	}
	if r.Header.Get("Authorization") != "Bearer token-"+armScope {
		w.WriteHeader(401)
		return
	}
	if path == accountRoot {
		if listStatus != 0 {
			w.WriteHeader(listStatus)
			return
		}
		var items []string
		for _, a := range accounts {
			items = append(items, fmt.Sprintf(`{"id":%q,"name":%q,"kind":%q}`, a.id(), a.name, a.kind))
		}
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items[len(items)/2:], ","))
			return
		}
		if listLink != nil {
			fmt.Fprintf(w, `{"value":[%s],"nextLink":%q}`, strings.Join(items, ","), listLink(m.URL))
			return
		}
		if len(items) > 1 && pageLink != nil {
			fmt.Fprintf(w, `{"value":[%s],"nextLink":%q}`, strings.Join(items[:len(items)/2], ","), pageLink(m.URL))
			return
		}
		fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items, ","))
		return
	}
	for _, a := range accounts {
		switch path {
		case a.id():
			time.Sleep(a.delay)
			if a.accountStatus != 0 {
				w.WriteHeader(a.accountStatus)
				return
			}
			fmt.Fprintf(w, `{"id":%q,"kind":%q,"location":%q,"properties":{"endpoints":{"OpenAI Language Model Instance API":%q}}}`, a.id(), a.kind, a.location, a.endpoint())
			return
		case a.id() + "/deployments":
			time.Sleep(a.delay)
			if a.deploymentStatus != 0 {
				w.WriteHeader(a.deploymentStatus)
				return
			}
			var items []string
			for _, d := range a.deployments {
				items = append(items, fmt.Sprintf(`{"id":%q,"name":%q,"properties":{"model":{"name":%q,"version":"1","format":%q},"provisioningState":"Succeeded"}}`, a.id()+"/deployments/"+d.name, d.name, d.model, d.format))
			}
			fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items, ","))
			return
		}
	}
	w.WriteHeader(404)
}

func chat(name, model string) mockDeployment { return mockDeployment{name, model, "OpenAI"} }

// ownerGroup mirrors the owner's resource group: the anchor holds only embeddings.
func ownerGroup(t *testing.T) *groupMock {
	return newGroupMock(t,
		mockAccount{name: "msfoundry", kind: "AIServices", location: "swedencentral", deployments: []mockDeployment{chat("embed", "text-embedding-3-large")}},
		mockAccount{name: "foundry-pl", kind: "AIServices", location: "polandcentral", deployments: []mockDeployment{
			chat("gpt-6.2-astra", "gpt-6.2-astra"), chat("gpt-6.3-astra", "gpt-6.3-astra"), {"flux", "FLUX.2-pro", "BlackForestLabs"}}},
		mockAccount{name: "images-pl", kind: "OpenAI", location: "polandcentral", deployments: []mockDeployment{chat("gpt-image-2.5-sunburst", "gpt-image-2.5-sunburst")}},
		mockAccount{name: "documents", kind: "FormRecognizer", location: "swedencentral", accountStatus: 500, deploymentStatus: 500},
		mockAccount{name: "images", kind: "AIServices", location: "swedencentral"},
	)
}

func (m *groupMock) client(t *testing.T) *Client {
	t.Helper()
	old, oldDelay := Timeout, RetryDelay
	Timeout, RetryDelay = 2*time.Second, time.Millisecond
	t.Cleanup(func() { Timeout, RetryDelay = old, oldDelay })
	c, err := New(Identity{ResourceID: accountRoot + "/msfoundry", TenantID: "t", ClientID: "c", ClientSecret: "s"}, WithTestEndpoints(m.URL, m.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func accountNames(s Snapshot) string {
	var names []string
	for _, a := range s.Accounts {
		names = append(names, a.Name)
	}
	return strings.Join(names, ",")
}

func TestRefreshFindsDeploymentsInTheWholeResourceGroup(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	snap, err := c.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := accountNames(snap); got != "foundry-pl,images,images-pl,msfoundry" || len(snap.Warnings) != 0 {
		t.Fatalf("accounts %q, warnings %v", got, snap.Warnings)
	}
	if m.count(accountRoot+"/documents") != 0 {
		t.Error("accounts of other kinds must be ignored")
	}
	if !snap.Has("foundry-pl", "gpt-6.3-astra") || snap.Has("msfoundry", "gpt-6.3-astra") || snap.Has("foundry-pl", "flux") || snap.Has("msfoundry", "embed") {
		t.Fatalf("classification per account wrong: %+v", snap.Deployments())
	}
	target, err := c.Resolve(context.Background(), "foundry-pl", "gpt-6.3-astra")
	if err != nil || target.Endpoint != "http://foundry-pl.openai.test/openai/v1" || target.Model != "gpt-6.3-astra" || target.Account != "foundry-pl" {
		t.Fatalf("the request must go to the account of the deployment: %+v %v", target, err)
	}
	if snap.Accounts[0].Location != "polandcentral" || snap.Accounts[3].Location != "swedencentral" {
		t.Errorf("locations: %+v", snap.Accounts)
	}
}

func TestSameDeploymentNameInTwoAccountsStaysDistinct(t *testing.T) {
	m := newGroupMock(t,
		mockAccount{name: "msfoundry", kind: "AIServices", deployments: []mockDeployment{chat("embed", "text-embedding-3-large")}},
		mockAccount{name: "a-one", kind: "AIServices", deployments: []mockDeployment{chat("shared", "gpt-4o")}},
		mockAccount{name: "b-two", kind: "OpenAI", deployments: []mockDeployment{chat("shared", "gpt-6.3-astra")}},
	)
	c := m.client(t)
	snap, err := c.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for account, model := range map[string]string{"a-one": "gpt-4o", "b-two": "gpt-6.3-astra"} {
		target, err := c.Resolve(context.Background(), account, "shared")
		if err != nil || target.Model != model || target.Endpoint != "http://"+account+".openai.test/openai/v1" {
			t.Errorf("%s: %+v %v", account, target, err)
		}
	}
	if _, _, found, ambiguous := snap.Find("", "shared"); found || !ambiguous {
		t.Errorf("a name in two accounts must not be guessed: found=%v ambiguous=%v", found, ambiguous)
	}
	if _, err := c.Resolve(context.Background(), "", "shared"); err == nil || !strings.Contains(err.Error(), "mehreren Konten") {
		t.Errorf("ambiguous legacy selection: %v", err)
	}
	var keys []string
	for _, d := range snap.Deployments() {
		if d.Name == "shared" {
			keys = append(keys, d.Key())
		}
	}
	if got := strings.Join(keys, " "); got != "a-one/shared b-two/shared" {
		t.Errorf("keys: %s", got)
	}
}

func TestLegacySelectionWithoutAccount(t *testing.T) {
	m := newGroupMock(t,
		mockAccount{name: "msfoundry", kind: "AIServices", deployments: []mockDeployment{chat("shared", "gpt-4o")}},
		mockAccount{name: "neighbour", kind: "AIServices", deployments: []mockDeployment{chat("shared", "gpt-5.1"), chat("only-there", "gpt-6.3-astra")}},
	)
	// A fresh client (restart) has no snapshot: the anchor is read first and wins for its own names.
	c := m.client(t)
	target, err := c.Resolve(context.Background(), "", "shared")
	if err != nil || target.Account != "msfoundry" || m.count(accountRoot) != 0 {
		t.Fatalf("anchor first, without listing the group: %+v %v (list hits %d)", target, err, m.count(accountRoot))
	}
	// A name only the neighbour has is found through the group discovery.
	c = m.client(t)
	if target, err = c.Resolve(context.Background(), "", "only-there"); err != nil || target.Account != "neighbour" || target.Model != "gpt-6.3-astra" {
		t.Fatalf("unique name in another account: %+v %v", target, err)
	}
	if _, err = c.Resolve(context.Background(), "", "missing"); err == nil {
		t.Fatal("unknown name must fail")
	}
}

func TestResolveAfterRestartReadsOnlyTheSelectedAccount(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	target, err := c.Resolve(context.Background(), "foundry-pl", "gpt-6.3-astra")
	if err != nil || target.Endpoint != "http://foundry-pl.openai.test/openai/v1" {
		t.Fatalf("%+v %v", target, err)
	}
	if m.count(accountRoot) != 0 || m.count(accountRoot+"/msfoundry") != 0 || m.count(accountRoot+"/foundry-pl") != 1 {
		t.Errorf("only the selected account is read: %v", m.hits)
	}
	if _, err := c.Resolve(context.Background(), "../evil", "x"); err == nil {
		t.Error("an invalid stored account name must be refused")
	}
	if _, err := c.Resolve(context.Background(), "foundry-pl", "flux"); err == nil || !strings.Contains(err.Error(), "Chat-Modell") {
		t.Errorf("unusable deployment: %v", err)
	}
	// A missing deployment is looked up again at most once a minute.
	before := m.count(accountRoot + "/foundry-pl")
	for range 3 {
		if _, err := c.Resolve(context.Background(), "foundry-pl", "gone"); err == nil {
			t.Fatal("missing deployment")
		}
	}
	if got := m.count(accountRoot+"/foundry-pl") - before; got != 1 {
		t.Errorf("lookups of a missing deployment must be throttled, got %d reads", got)
	}
}

func TestMissingReaderOnGroupKeepsAnchorAndLastGoodData(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	if _, err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.set(func(m *groupMock) { m.listStatus = 403 })
	snap, err := c.Refresh(context.Background())
	if err != nil {
		t.Fatalf("a refused group listing must not abort: %v", err)
	}
	if len(snap.Warnings) != 1 || !strings.Contains(snap.Warnings[0], "Reader") || !strings.Contains(snap.Warnings[0], "Ressourcengruppe") || !strings.Contains(snap.Warnings[0], "msfoundry") {
		t.Errorf("warning: %v", snap.Warnings)
	}
	if !snap.Has("foundry-pl", "gpt-6.3-astra") || accountNames(snap) != "foundry-pl,images,images-pl,msfoundry" {
		t.Errorf("last good data stays: %s", accountNames(snap))
	}
	if m.count(accountRoot+"/foundry-pl") != 1 {
		t.Error("cached accounts are not read again while the listing is refused")
	}

	// Without any earlier data only the anchor is available.
	fresh := m.client(t)
	snap, err = fresh.Refresh(context.Background())
	if err != nil || accountNames(snap) != "msfoundry" || len(snap.Warnings) != 1 {
		t.Fatalf("anchor only: %s %v %v", accountNames(snap), snap.Warnings, err)
	}
	// 403 is permanent: no retries.
	if m.count(accountRoot) != 3 {
		t.Errorf("a refused request must not be repeated: %d list requests for 3 refreshes", m.count(accountRoot))
	}
}

func TestFailingAccountKeepsTheOthers(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	if _, err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.set(func(m *groupMock) {
		m.accounts[1].accountStatus = 503
		m.accounts[2].deploymentStatus = 403
	})
	before := m.count(accountRoot + "/foundry-pl")
	snap, err := c.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := m.count(accountRoot+"/foundry-pl") - before; got != maxAttempts {
		t.Errorf("transient errors are repeated %d times, got %d", maxAttempts, got)
	}
	warnings := strings.Join(snap.Warnings, "\n")
	if len(snap.Warnings) != 2 || !strings.Contains(warnings, "foundry-pl") || !strings.Contains(warnings, "images-pl") || !strings.Contains(warnings, "zuletzt bekannten") {
		t.Errorf("warnings: %v", snap.Warnings)
	}
	if !snap.Has("foundry-pl", "gpt-6.3-astra") || accountNames(snap) != "foundry-pl,images,images-pl,msfoundry" {
		t.Errorf("last known data of the failing account and the healthy ones stay: %s", accountNames(snap))
	}

	// Without earlier data a failing neighbour is just reported.
	fresh := m.client(t)
	snap, err = fresh.Refresh(context.Background())
	if err != nil || accountNames(snap) != "images,msfoundry" || len(snap.Warnings) != 2 {
		t.Fatalf("%s %v %v", accountNames(snap), snap.Warnings, err)
	}
}

func TestRetryRecoversFromTransientErrors(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	m.set(func(m *groupMock) { m.accounts[0].accountStatus = 502 })
	go func() {
		time.Sleep(2 * time.Millisecond)
		m.set(func(m *groupMock) { m.accounts[0].accountStatus = 0 })
	}()
	if _, err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshFailsOnlyWhenNothingIsReadable(t *testing.T) {
	m := ownerGroup(t)
	m.set(func(m *groupMock) {
		m.listStatus = 403
		m.accounts[0].accountStatus = 403
	})
	c := m.client(t)
	_, err := c.Refresh(context.Background())
	var fe *Error
	if err == nil || !errors.As(err, &fe) || fe.Kind != KindForbidden {
		t.Fatalf("anchor error expected: %v", err)
	}
	// A broken anchor does not hide the neighbours when the group can be listed.
	m.set(func(m *groupMock) { m.listStatus = 0 })
	snap, err := c.Refresh(context.Background())
	if err != nil || !snap.Has("foundry-pl", "gpt-6.3-astra") || len(snap.Warnings) != 1 || !strings.Contains(snap.Warnings[0], "msfoundry") {
		t.Fatalf("%v %v", snap.Warnings, err)
	}
}

func TestPaginationNeverLeavesTheListing(t *testing.T) {
	evilHits := 0
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits++
		fmt.Fprint(w, `{"value":[]}`)
	}))
	t.Cleanup(evil.Close)

	for name, link := range map[string]func(string) string{
		"other host": func(string) string { return evil.URL + accountRoot + "?api-version=2024-10-01&page=2" },
		"other path": func(base string) string {
			return base + groupPrefix + "/providers/Microsoft.Compute/virtualMachines?page=2"
		},
		"credentials": func(base string) string {
			return strings.Replace(base, "http://", "http://u:p@", 1) + accountRoot + "?page=2"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := ownerGroup(t)
			m.set(func(m *groupMock) { m.listLink = link })
			c := m.client(t)
			snap, err := c.Refresh(context.Background())
			if err != nil || accountNames(snap) != "msfoundry" || len(snap.Warnings) != 1 {
				t.Fatalf("a foreign link must fail the listing only: %s %v %v", accountNames(snap), snap.Warnings, err)
			}
			if evilHits != 0 {
				t.Fatal("the bearer token went to a foreign host")
			}
		})
	}

	t.Run("same listing paginates", func(t *testing.T) {
		m := ownerGroup(t)
		m.set(func(m *groupMock) {
			m.pageLink = func(base string) string { return base + accountRoot + "?api-version=2024-10-01&page=2" }
		})
		snap, err := m.client(t).Refresh(context.Background())
		if err != nil || len(snap.Accounts) != 4 || len(snap.Warnings) != 0 {
			t.Fatalf("%s %v %v", accountNames(snap), snap.Warnings, err)
		}
	})

	t.Run("a repeated page is refused", func(t *testing.T) {
		m := ownerGroup(t)
		m.set(func(m *groupMock) {
			m.listLink = func(base string) string { return base + accountRoot + "?api-version=2024-10-01&page=1" }
		})
		snap, err := m.client(t).Refresh(context.Background())
		if err != nil || accountNames(snap) != "msfoundry" || len(snap.Warnings) != 1 {
			t.Fatalf("%s %v %v", accountNames(snap), snap.Warnings, err)
		}
	})
}

func TestGroupListingRejectsAccountsOutsideTheGroup(t *testing.T) {
	m := ownerGroup(t)
	m.set(func(m *groupMock) {
		m.accounts[2].name = "../../other"
	})
	snap, err := m.client(t).Refresh(context.Background())
	if err != nil || accountNames(snap) != "msfoundry" || len(snap.Warnings) != 1 {
		t.Fatalf("%s %v %v", accountNames(snap), snap.Warnings, err)
	}
}

func TestAuthorizeSignsOnlyEndpointsOfTheGroup(t *testing.T) {
	m := ownerGroup(t)
	c := m.client(t)
	sign := func(target string) (*http.Request, error) {
		req, _ := http.NewRequest("POST", target, nil)
		req.Header.Set("api-key", "must-go")
		return req, c.Authorize(req)
	}
	if _, err := sign("http://foundry-pl.openai.test/openai/v1/responses"); err == nil {
		t.Fatal("nothing is verified before ARM reported the endpoints")
	}
	if _, err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	req, err := sign("http://foundry-pl.openai.test/openai/v1/responses")
	if err != nil || req.Header.Get("Authorization") != "Bearer token-"+InferenceScope || req.Header.Get("api-key") != "" {
		t.Fatalf("discovered account: %v %v", req.Header, err)
	}
	for _, target := range []string{"http://evil.example.com/openai/v1/responses", "https://foundry-pl.openai.test/openai/v1/responses", "http://documents.openai.test/openai/v1/responses"} {
		if req, err = sign(target); err == nil || req.Header.Get("Authorization") != "" {
			t.Errorf("%s must not be signed", target)
		}
	}
}

func TestAccountReadsRunWithBoundedParallelism(t *testing.T) {
	accounts := []mockAccount{{name: "msfoundry", kind: "AIServices", delay: 30 * time.Millisecond}}
	for i := range 11 {
		accounts = append(accounts, mockAccount{name: fmt.Sprintf("acct-%02d", i), kind: "AIServices", delay: 30 * time.Millisecond,
			deployments: []mockDeployment{chat("d", "gpt-4o")}})
	}
	m := newGroupMock(t, accounts...)
	snap, err := m.client(t).Refresh(context.Background())
	if err != nil || len(snap.Accounts) != 12 {
		t.Fatalf("%d %v", len(snap.Accounts), err)
	}
	if m.maxRunning > maxConcurrent || m.maxRunning < 2 {
		t.Errorf("parallelism %d, want 2..%d", m.maxRunning, maxConcurrent)
	}
}

func TestGroupTimeoutKeepsReadAccounts(t *testing.T) {
	m := ownerGroup(t)
	m.set(func(m *groupMock) {
		m.accounts[1].delay = 400 * time.Millisecond
		m.accounts[2].delay = 400 * time.Millisecond
	})
	c := m.client(t)
	oldGroup := GroupTimeout
	GroupTimeout = 150 * time.Millisecond
	t.Cleanup(func() { GroupTimeout = oldGroup })
	snap, err := c.Refresh(context.Background())
	if err != nil || !strings.Contains(strings.Join(snap.Warnings, "\n"), "Zeitlimit") || !strings.Contains(accountNames(snap), "msfoundry") {
		t.Fatalf("%s %v %v", accountNames(snap), snap.Warnings, err)
	}
}
