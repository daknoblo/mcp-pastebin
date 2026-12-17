package foundry

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const accountsPath = "/providers/Microsoft.CognitiveServices/accounts"

// armAccount is the part of an ARM account the discovery needs.
type armAccount struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`
	Location   string            `json:"location"`
	Properties accountProperties `json:"properties"`
}

// SameGroup accepts only Cognitive Services accounts inside the same
// subscription and resource group, never arbitrary IDs from ARM or disk.
func SameGroup(a, b string) bool {
	if ValidateResourceID(a) != nil || ValidateResourceID(b) != nil {
		return false
	}
	return strings.EqualFold(strings.Join(strings.Split(strings.Trim(a, "/"), "/")[:4], "/"),
		strings.Join(strings.Split(strings.Trim(b, "/"), "/")[:4], "/"))
}

func accountName(id string) string {
	return id[strings.LastIndex(id, "/")+1:]
}

func (c *Client) groupPath() string {
	return strings.Join(strings.Split(c.identity.ResourceID, "/")[:5], "/")
}

// AnchorName is the account named by AZURE_RESOURCE_ID.
func (c *Client) AnchorName() string { return accountName(c.identity.ResourceID) }

func (c *Client) accountID(name string) string {
	return c.groupPath() + accountsPath + "/" + name
}

func chatAccountKind(kind string) bool {
	return strings.EqualFold(kind, "OpenAI") || strings.EqualFold(kind, "AIServices")
}

// loadAccount reads one account: its endpoint from the ARM metadata and its deployments.
func (c *Client) loadAccount(ctx context.Context, id string) (Account, error) {
	anchor := strings.EqualFold(id, c.identity.ResourceID)
	var a armAccount
	if err := c.armGet(ctx, c.resourceURL(id), &a); err != nil {
		return Account{}, err
	}
	if !strings.EqualFold(strings.TrimSuffix(a.ID, "/"), id) {
		return Account{}, fail(KindOther, 0, "Die ARM-Antwort passt nicht zur angefragten Ressource.")
	}
	if !anchor && !chatAccountKind(a.Kind) {
		return Account{}, fail(KindOther, 0, "Das Konto ist kein OpenAI- oder AIServices-Konto.")
	}
	override := ""
	if anchor {
		override = c.identity.EndpointOverride
	}
	endpoint, err := selectEndpoint(a.Properties, override, c.allowHTTP)
	if err != nil {
		return Account{}, fail(KindEndpoint, 0, err.Error())
	}
	deployments, err := c.deployments(ctx, id)
	if err != nil {
		return Account{}, err
	}
	c.mu.Lock()
	c.verified[endpointOrigin(endpoint)] = true
	c.mu.Unlock()
	return Account{ID: id, Name: accountName(id), Location: a.Location, Endpoint: endpoint, Deployments: deployments, RefreshedAt: time.Now().UTC()}, nil
}

func endpointOrigin(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func (c *Client) isVerified(u *url.URL) bool {
	if u == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.verified[strings.ToLower(u.Scheme+"://"+u.Host)]
}

func (c *Client) deployments(ctx context.Context, id string) ([]Deployment, error) {
	path := id + "/deployments"
	next := c.resourceURL(path)
	deployments := []Deployment{}
	seen := map[string]bool{}
	name := accountName(id)
	for page := 0; next != ""; page++ {
		if page >= maxPages {
			return nil, fail(KindOther, 0, "Azure lieferte zu viele Deployment-Seiten.")
		}
		var response struct {
			Value    []armDeployment `json:"value"`
			NextLink string          `json:"nextLink"`
		}
		if err := c.armGet(ctx, next, &response); err != nil {
			return nil, err
		}
		for _, raw := range response.Value {
			if !validSegment(raw.Name) || seen[strings.ToLower(raw.Name)] || len(deployments) >= maxDeployments {
				return nil, fail(KindOther, 0, "Die Deployment-Liste von Azure enthält ungültige oder doppelte Namen.")
			}
			seen[strings.ToLower(raw.Name)] = true
			usable, reason := classify(raw)
			deployments = append(deployments, Deployment{Account: name, Name: raw.Name, Model: raw.Properties.Model.Name, Version: raw.Properties.Model.Version, Usable: usable, Reason: reason})
		}
		next = ""
		if response.NextLink != "" {
			var err error
			if next, err = c.nextPage(response.NextLink, path); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(deployments, func(i, j int) bool { return deployments[i].Name < deployments[j].Name })
	return deployments, nil
}

// nextPage accepts only a continuation of the same ARM listing, so the bearer
// token can never be sent to another host or path.
func (c *Client) nextPage(raw, path string) (string, error) {
	invalid := fail(KindOther, 0, "Azure lieferte einen ungültigen Link zur nächsten Seite einer Liste.")
	base, err := url.Parse(c.armURL)
	if err != nil || len(raw) > 16384 {
		return "", invalid
	}
	next, err := url.Parse(raw)
	if err != nil || next.User != nil || next.Fragment != "" || next.Opaque != "" {
		return "", invalid
	}
	next = base.ResolveReference(next)
	if next.Scheme != base.Scheme || !strings.EqualFold(next.Host, base.Host) || !strings.EqualFold(next.Path, path) {
		return "", invalid
	}
	query := next.Query()
	query.Set("api-version", apiVersion)
	next.RawQuery = query.Encode()
	return next.String(), nil
}

// groupAccounts lists the OpenAI/AIServices accounts of the resource group.
// It needs Reader on the group; other kinds (e.g. Document Intelligence) are skipped.
func (c *Client) groupAccounts(ctx context.Context) ([]string, error) {
	path := c.groupPath() + accountsPath
	next := c.resourceURL(path)
	seenPages, seen := map[string]bool{}, map[string]bool{}
	var ids []string
	for page := 0; next != ""; page++ {
		if page >= maxPages || seenPages[next] {
			return nil, fail(KindOther, 0, "Azure lieferte zu viele oder wiederholte Seiten der Kontenliste.")
		}
		seenPages[next] = true
		var response struct {
			Value *[]struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
			} `json:"value"`
			NextLink string `json:"nextLink"`
		}
		if err := c.armGet(ctx, next, &response); err != nil {
			return nil, err
		}
		if response.Value == nil || len(seen)+len(*response.Value) > maxAccounts {
			return nil, fail(KindOther, 0, "Die Kontenliste von Azure fehlt oder enthält mehr als 256 Konten.")
		}
		for _, account := range *response.Value {
			if !SameGroup(c.identity.ResourceID, account.ID) || seen[strings.ToLower(account.ID)] {
				return nil, fail(KindOther, 0, "Die Kontenliste von Azure enthält Konten außerhalb der Ressourcengruppe oder doppelte Einträge.")
			}
			seen[strings.ToLower(account.ID)] = true
			if chatAccountKind(account.Kind) {
				ids = append(ids, account.ID)
			}
		}
		if response.NextLink == "" {
			break
		}
		var err error
		if next, err = c.nextPage(response.NextLink, path); err != nil {
			return nil, err
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func groupWarning(err error, anchor string) string {
	var fe *Error
	if errors.As(err, &fe) && fe.Kind == KindForbidden {
		return fmt.Sprintf("Die Konten der Ressourcengruppe lassen sich nicht auflisten: Dem Service Principal fehlt dafür die Rolle „Reader“ auf der Ressourcengruppe (neue Rollenzuweisungen brauchen einige Minuten). Bis dahin wird nur das Konto „%s“ aus AZURE_RESOURCE_ID genutzt.", anchor)
	}
	return fmt.Sprintf("Die Konten der Ressourcengruppe konnten nicht aufgelistet werden (%v). Bekannte Konten und das Konto „%s“ aus AZURE_RESOURCE_ID bleiben nutzbar.", err, anchor)
}

// Refresh discovers the anchor account and all OpenAI/AIServices accounts of
// its resource group and stores the result as the snapshot. A failing account
// or group listing never aborts the discovery: the anchor and the last known
// data of other accounts stay usable and a warning explains the gap. An error
// is only returned when no account could be read afresh; the snapshot then stays as it was.
func (c *Client) Refresh(ctx context.Context) (Snapshot, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, GroupTimeout)
	defer cancel()

	anchorID := c.identity.ResourceID
	anchorKey := strings.ToLower(anchorID)
	previous := c.Snapshot()
	known := map[string]Account{}
	for _, a := range previous.Accounts {
		if SameGroup(anchorID, a.ID) {
			known[strings.ToLower(a.ID)] = a
		}
	}

	var warnings []string
	targets := []string{anchorID}
	ids, listErr := c.groupAccounts(ctx)
	var cached []Account
	if listErr != nil {
		warnings = append(warnings, groupWarning(listErr, accountName(anchorID)))
		for key, a := range known {
			if key != anchorKey {
				cached = append(cached, a)
			}
		}
	} else {
		for _, id := range ids {
			if !strings.EqualFold(id, anchorID) {
				targets = append(targets, id)
			}
		}
	}

	results := make([]struct {
		account Account
		err     error
	}, len(targets))
	jobs := make(chan int, len(targets))
	for i := range targets {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(maxConcurrent, len(targets)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				if err := ctx.Err(); err != nil {
					results[i].err = err
					continue
				}
				results[i].account, results[i].err = c.loadAccount(ctx, targets[i])
			}
		}()
	}
	workers.Wait()
	if err := caller.Err(); err != nil {
		return Snapshot{}, err
	}

	accounts := cached
	var anchorErr error
	fresh := 0
	for i, r := range results {
		name := accountName(targets[i])
		if r.err == nil {
			accounts = append(accounts, r.account)
			fresh++
			continue
		}
		if i == 0 {
			anchorErr = r.err
		}
		message := fmt.Sprintf("Konto „%s“: %s", name, errorText(r.err))
		if old, ok := known[strings.ToLower(targets[i])]; ok {
			accounts = append(accounts, old)
			message += " Die zuletzt bekannten Deployments bleiben nutzbar."
		}
		warnings = append(warnings, message)
	}
	if ctx.Err() != nil {
		warnings = append(warnings, "Die Ermittlung hat das Zeitlimit erreicht; nicht gelesene Konten fehlen oder zeigen ihren letzten bekannten Stand.")
	}
	// Cached data alone is no discovery: the failure is reported and the snapshot stays as it is.
	if fresh == 0 {
		if anchorErr != nil {
			return Snapshot{}, anchorErr
		}
		return Snapshot{}, fail(KindOther, 0, "Es konnte kein Konto gelesen werden.")
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Name < accounts[j].Name })
	snap := Snapshot{AnchorID: anchorID, Accounts: accounts, Warnings: warnings, RefreshedAt: time.Now().UTC()}
	c.mu.Lock()
	c.snapshot = snap
	c.mu.Unlock()
	return snap, nil
}

func errorText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "Zeitüberschreitung."
	}
	if errors.Is(err, context.Canceled) {
		return "abgebrochen."
	}
	return err.Error()
}

// refreshAccount reads a single account and merges it into the snapshot.
func (c *Client) refreshAccount(ctx context.Context, name string) (Account, error) {
	account, err := c.loadAccount(ctx, c.accountID(name))
	if err != nil {
		return Account{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	accounts := []Account{account}
	for _, a := range c.snapshot.Accounts {
		if !strings.EqualFold(a.ID, account.ID) {
			accounts = append(accounts, a)
		}
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Name < accounts[j].Name })
	c.snapshot.AnchorID, c.snapshot.Accounts = c.identity.ResourceID, accounts
	return account, nil
}

// Resolve returns the endpoint and model for a selected deployment. The
// request must go to the endpoint of the account that holds the deployment,
// not to the anchor's. A deployment that is not in the snapshot yet (e.g. after
// a restart) triggers a targeted read of its account, at most once a minute per
// deployment. An empty account is a selection saved before accounts existed.
func (c *Client) Resolve(ctx context.Context, account, deployment string) (Target, error) {
	if account != "" && !validName(account, "-") {
		return Target{}, fail(KindNotFound, 0, "Der gespeicherte Kontoname ist ungültig. Bitte das Deployment in den Einstellungen neu auswählen.")
	}
	found, d, ok, ambiguous := c.Snapshot().Find(account, deployment)
	if !ok && !ambiguous {
		key := strings.ToLower(account + "/" + deployment)
		c.mu.Lock()
		retry := time.Since(c.lookupAt[key]) > time.Minute
		if retry {
			if len(c.lookupAt) > 256 {
				c.lookupAt = map[string]time.Time{}
			}
			c.lookupAt[key] = time.Now()
		}
		c.mu.Unlock()
		if !retry {
			return Target{}, c.notFound(account, deployment)
		}
		full := false
		if account != "" {
			if _, err := c.refreshAccount(ctx, account); err != nil {
				return Target{}, err
			}
		} else if _, err := c.refreshAccount(ctx, c.AnchorName()); err != nil {
			if _, err = c.Refresh(ctx); err != nil {
				return Target{}, err
			}
			full = true
		}
		found, d, ok, ambiguous = c.Snapshot().Find(account, deployment)
		if !ok && !ambiguous && account == "" && !full {
			if _, err := c.Refresh(ctx); err != nil {
				return Target{}, err
			}
			found, d, ok, ambiguous = c.Snapshot().Find(account, deployment)
		}
	}
	switch {
	case ambiguous:
		return Target{}, fail(KindNotFound, 0, "Das Deployment „"+deployment+"“ gibt es in mehreren Konten. Bitte in den Einstellungen neu auswählen.")
	case !ok:
		return Target{}, c.notFound(account, deployment)
	case !d.Usable:
		return Target{}, fail(KindNotFound, 0, "Das Deployment „"+deployment+"“ ist kein Chat-Modell: "+d.Reason+".")
	}
	if time.Since(found.RefreshedAt) > endpointTTL {
		if fresh, err := c.refreshAccount(ctx, found.Name); err == nil {
			found = fresh
		}
	}
	return Target{Account: found.Name, Endpoint: found.Endpoint, Model: d.Model}, nil
}

func (c *Client) notFound(account, deployment string) error {
	where := "in der Ressourcengruppe"
	if account != "" {
		where = "im Konto „" + account + "“"
	}
	return fail(KindNotFound, 0, "Das Deployment „"+deployment+"“ gibt es "+where+" nicht (mehr). „Deployments aktualisieren“ wählen und neu auswählen.")
}
