package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/daknoblo/transfer/internal/ai"
	"github.com/daknoblo/transfer/internal/foundry"
)

const aiSettingName = "ai"

func (s *Server) loadAI() (ai.Settings, error) {
	var cur ai.Settings
	b, ok, err := s.store.Setting(aiSettingName)
	if err != nil || !ok {
		return cur, err
	}
	return cur, json.Unmarshal(b, &cur)
}

// aiView is what the browser sees; it never includes the API key or any secret.
type aiView struct {
	// Mode is "foundry" when AZURE_RESOURCE_ID pins the connection, else "manual".
	Mode       string       `json:"mode"`
	Ready      bool         `json:"ready"`
	Enabled    bool         `json:"enabled"`
	Provider   string       `json:"provider"`
	Endpoint   string       `json:"endpoint"`
	Model      string       `json:"model"`
	APIVersion string       `json:"api_version"`
	KeySet     bool         `json:"key_set"`
	Foundry    *foundryView `json:"foundry,omitempty"`
}

type foundryView struct {
	ResourceID     string               `json:"resource_id"`
	Endpoint       string               `json:"endpoint"`
	EndpointPinned bool                 `json:"endpoint_pinned"`
	Deployment     string               `json:"deployment"`
	Deployments    []foundry.Deployment `json:"deployments"`
	RefreshedAt    *time.Time           `json:"refreshed_at,omitempty"`
	Error          string               `json:"error,omitempty"`
}

func (s *Server) foundryMode() bool { return s.config.AzureResourceID != "" }

func (s *Server) aiReady(c ai.Settings) bool {
	if s.foundryMode() {
		return s.foundryErr == nil && c.Enabled && c.Deployment != ""
	}
	return c.Ready()
}

func (s *Server) viewAI(c ai.Settings) aiView {
	if c.Provider == "" {
		c.Provider = ai.ProviderOpenAI
	}
	if c.APIVersion == "" {
		c.APIVersion = ai.DefaultAPIVersion
	}
	v := aiView{Mode: "manual", Ready: s.aiReady(c), Enabled: c.Enabled, Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model, APIVersion: c.APIVersion, KeySet: c.APIKey != ""}
	if !s.foundryMode() {
		return v
	}
	// In Foundry mode the environment wins; stored manual fields are neither used nor shown.
	v.Mode, v.Provider, v.Endpoint, v.Model, v.KeySet = "foundry", ai.ProviderFoundry, "", "", false
	f := &foundryView{ResourceID: s.config.AzureResourceID, Deployment: c.Deployment, Deployments: []foundry.Deployment{}}
	if s.foundryErr != nil {
		f.Error = s.foundryErr.Error()
	} else {
		snap := s.foundry.Snapshot()
		f.Endpoint, f.EndpointPinned = s.foundry.KnownEndpoint(), s.foundry.EndpointPinned()
		if snap.Deployments != nil {
			f.Deployments = snap.Deployments
		}
		if !snap.RefreshedAt.IsZero() {
			f.RefreshedAt = &snap.RefreshedAt
		}
	}
	v.Foundry = f
	return v
}

func (s *Server) getAI(w http.ResponseWriter, r *http.Request) {
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, s.viewAI(cur))
}

type aiInput struct {
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	APIVersion string `json:"api_version"`
	APIKey     string `json:"api_key"`
	RemoveKey  bool   `json:"remove_key"`
	// Deployment is only used in Foundry mode.
	Deployment string `json:"deployment"`
}

func sameTarget(a, b ai.Settings) bool {
	trim := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }
	return a.Provider == b.Provider && trim(a.Endpoint) == trim(b.Endpoint)
}

// resolveAI builds the settings to save or test. A stored key is only reused
// for the same provider and endpoint, so it can never be redirected elsewhere.
func (s *Server) resolveAI(w http.ResponseWriter, r *http.Request) (ai.Settings, bool) {
	var in aiInput
	if !s.decode(w, r, &in) {
		return ai.Settings{}, false
	}
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return ai.Settings{}, false
	}
	next := ai.Settings{Enabled: in.Enabled, Provider: strings.TrimSpace(in.Provider), Endpoint: in.Endpoint, Model: in.Model, APIVersion: in.APIVersion, APIKey: in.APIKey, Deployment: cur.Deployment}
	switch {
	case in.RemoveKey:
		next.APIKey = ""
	case strings.TrimSpace(in.APIKey) != "":
	case sameTarget(cur, next):
		next.APIKey = cur.APIKey
	case cur.APIKey != "":
		s.fail(w, r, 400, "Provider oder Endpunkt wurden geändert. Bitte den API-Key erneut eingeben oder entfernen.", nil)
		return ai.Settings{}, false
	}
	next, err = next.Normalize()
	if err != nil {
		s.fail(w, r, 400, err.Error(), nil)
		return ai.Settings{}, false
	}
	return next, true
}

func (s *Server) putAI(w http.ResponseWriter, r *http.Request) {
	if s.foundryMode() {
		s.putFoundryAI(w, r)
		return
	}
	next, ok := s.resolveAI(w, r)
	if !ok {
		return
	}
	var payload []byte
	if next.Enabled || next.Endpoint != "" || next.Model != "" || next.Deployment != "" {
		var err error
		if payload, err = json.Marshal(next); err != nil {
			s.fail(w, r, 500, "Einstellungen konnten nicht gespeichert werden", err)
			return
		}
	}
	if err := s.store.SetSetting(aiSettingName, payload); err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, s.viewAI(next))
}

func (s *Server) testAI(w http.ResponseWriter, r *http.Request) {
	if s.foundryMode() {
		s.testFoundryAI(w, r)
		return
	}
	next, ok := s.resolveAI(w, r)
	if !ok {
		return
	}
	if err := s.ai.Ping(r.Context(), next); err != nil {
		var status ai.StatusError
		message := "Der Endpunkt ist nicht erreichbar oder antwortet ungültig. URL und Netzwerk prüfen."
		if errors.As(err, &status) {
			message = "Der Endpunkt antwortete mit HTTP " + strconv.Itoa(status.Code) + ". Zugangsdaten, Modell und Endpunkt prüfen."
		}
		s.log.Warn("KI-Verbindungstest fehlgeschlagen", "error", err)
		writeJSON(w, 200, map[string]any{"ok": false, "message": message})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": "Verbindung erfolgreich."})
}

func (s *Server) title(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Content string `json:"content"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if !s.decode(w, r, &input) {
		return
	}
	cur, err := s.loadAI()
	if err != nil {
		s.log.Warn("KI-Einstellungen lesen", "error", err)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*ai.Timeout)
	defer cancel()
	if s.foundryMode() {
		// Without a usable Foundry setup the local heuristic runs, like for any failing endpoint.
		cur, err = s.foundrySettings(ctx, cur)
		if err != nil {
			s.log.Warn("Foundry-Endpunkt nicht verfügbar", "error", err)
		}
	}
	title, fromAI, err := s.ai.Title(ctx, cur, input.Content)
	if err != nil {
		s.log.Warn("KI-Titel nicht verfügbar; lokale Ableitung genutzt", "error", err)
	}
	source := "local"
	if fromAI {
		source = "ai"
	}
	writeJSON(w, 200, map[string]string{"title": title, "source": source})
}

// foundrySettings turns the stored selection into request settings: the
// endpoint comes from the environment or the ARM metadata and requests are
// authorized with the service principal. A disabled or incomplete selection
// yields settings that are not ready.
func (s *Server) foundrySettings(ctx context.Context, stored ai.Settings) (ai.Settings, error) {
	if s.foundryErr != nil {
		return ai.Settings{}, s.foundryErr
	}
	if !stored.Enabled || stored.Deployment == "" {
		return ai.Settings{}, nil
	}
	endpoint, err := s.foundry.Endpoint(ctx)
	if err != nil {
		return ai.Settings{}, err
	}
	return ai.Settings{
		Enabled: true, Provider: ai.ProviderFoundry, Endpoint: endpoint, Model: stored.Deployment,
		ModelIdentity: s.foundry.ModelIdentity(ctx, stored.Deployment), Authorize: s.foundry.Authorize,
	}, nil
}

func cleanDeployment(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, len(name) <= 200 && !strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f || strings.ContainsRune("/\\?#%", r) })
}

// putFoundryAI saves the switch and the selected deployment. Manual fields stay
// as they are, so removing AZURE_RESOURCE_ID later restores the manual setup.
func (s *Server) putFoundryAI(w http.ResponseWriter, r *http.Request) {
	var in aiInput
	if !s.decode(w, r, &in) {
		return
	}
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	if s.foundryErr != nil {
		s.fail(w, r, 400, s.foundryErr.Error(), nil)
		return
	}
	deployment, valid := cleanDeployment(in.Deployment)
	switch {
	case !valid:
		s.fail(w, r, 400, "Ungültiger Deployment-Name", nil)
		return
	case in.Enabled && deployment == "":
		s.fail(w, r, 400, "Bitte ein Deployment auswählen. Mit „Deployments aktualisieren“ lädt Transfer die Liste aus Azure.", nil)
		return
	case in.Enabled:
		if !s.foundry.Snapshot().Has(deployment) {
			if _, err := s.foundry.Refresh(r.Context()); err != nil {
				s.log.Warn("Foundry-Deployments ermitteln fehlgeschlagen", "error", err)
				s.fail(w, r, 502, err.Error(), nil)
				return
			}
		}
		if !s.foundry.Snapshot().Has(deployment) {
			s.fail(w, r, 400, "Das Deployment „"+deployment+"“ gibt es in der Ressource nicht oder es ist kein Chat-Modell.", nil)
			return
		}
	}
	cur.Enabled, cur.Deployment = in.Enabled, deployment
	var payload []byte
	if cur.Enabled || cur.Endpoint != "" || cur.Model != "" || cur.Deployment != "" {
		if payload, err = json.Marshal(cur); err != nil {
			s.fail(w, r, 500, "Einstellungen konnten nicht gespeichert werden", err)
			return
		}
	}
	if err := s.store.SetSetting(aiSettingName, payload); err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, s.viewAI(cur))
}

// foundryMessage explains a failed Foundry request in German without echoing
// anything the remote side sent.
func foundryMessage(err error, deployment string) string {
	var fe *foundry.Error
	var status ai.StatusError
	switch {
	case errors.As(err, &fe):
		return fe.Error()
	case errors.As(err, &status):
		switch status.Code {
		case http.StatusUnauthorized:
			return "Azure hat das Zugriffstoken abgelehnt (HTTP 401). Service Principal, Tenant und Ressource prüfen."
		case http.StatusForbidden:
			return "Zugriff verweigert (HTTP 403). Der Service Principal braucht auf der Ressource die Rolle „Cognitive Services OpenAI User“ (neue Rollenzuweisungen brauchen einige Minuten)."
		case http.StatusNotFound:
			return "Das Deployment „" + deployment + "“ wurde nicht gefunden (HTTP 404). „Deployments aktualisieren“ wählen und das Deployment neu auswählen."
		case http.StatusTooManyRequests:
			return "Azure begrenzt die Anfragen (HTTP 429). Später erneut versuchen."
		}
		return "Der Endpunkt antwortete mit HTTP " + strconv.Itoa(status.Code) + "."
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("Zeitüberschreitung: Der Endpunkt hat nicht innerhalb von %d Sekunden geantwortet.", int(ai.Timeout/time.Second))
	}
	return "Der Endpunkt ist nicht erreichbar oder antwortet ungültig. Netzwerk und Endpunkt prüfen."
}

func (s *Server) testFoundryAI(w http.ResponseWriter, r *http.Request) {
	var in aiInput
	if !s.decode(w, r, &in) {
		return
	}
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	deployment, valid := cleanDeployment(in.Deployment)
	if !valid {
		s.fail(w, r, 400, "Ungültiger Deployment-Name", nil)
		return
	}
	if deployment == "" {
		deployment = cur.Deployment
	}
	if deployment == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "message": "Bitte zuerst ein Deployment auswählen."})
		return
	}
	test, err := s.foundrySettings(r.Context(), ai.Settings{Enabled: true, Deployment: deployment})
	if err == nil {
		err = s.ai.Ping(r.Context(), test)
	}
	if err != nil {
		s.log.Warn("Foundry-Verbindungstest fehlgeschlagen", "error", err)
		writeJSON(w, 200, map[string]any{"ok": false, "message": foundryMessage(err, deployment)})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": "Verbindung erfolgreich."})
}

// refreshDeployments re-reads the deployments from ARM ("Deployments aktualisieren").
func (s *Server) refreshDeployments(w http.ResponseWriter, r *http.Request) {
	if !s.foundryMode() {
		s.fail(w, r, 404, "Der Foundry-Modus ist nicht aktiv (AZURE_RESOURCE_ID nicht gesetzt).", nil)
		return
	}
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	if s.foundryErr != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "message": s.foundryErr.Error(), "ai": s.viewAI(cur)})
		return
	}
	snap, err := s.foundry.Refresh(r.Context())
	if err != nil {
		s.log.Warn("Foundry-Deployments ermitteln fehlgeschlagen", "error", err)
		writeJSON(w, 200, map[string]any{"ok": false, "message": foundryMessage(err, ""), "ai": s.viewAI(cur)})
		return
	}
	usable := 0
	for _, d := range snap.Deployments {
		if d.Usable {
			usable++
		}
	}
	message := fmt.Sprintf("%d Deployments gefunden, %d davon für Chat geeignet.", len(snap.Deployments), usable)
	if len(snap.Deployments) == 0 {
		message = "In der Ressource gibt es noch keine Deployments."
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": message, "ai": s.viewAI(cur)})
}
