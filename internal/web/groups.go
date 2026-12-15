package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/daknoblo/transfer/internal/ai"
	"github.com/daknoblo/transfer/internal/store"
)

func (s *Server) groupList() map[string]any {
	groups, ungrouped, total := s.store.Groups(time.Now())
	return map[string]any{"groups": groups, "ungrouped": ungrouped, "total": total}
}

func (s *Server) listGroups(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.groupList())
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	g, err := s.store.CreateGroup(input.Name, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 201, g)
}

func (s *Server) renameGroup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	g, err := s.store.RenameGroup(r.PathValue("id"), input.Name)
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	moved, err := s.store.DeleteGroup(r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"moved": moved})
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	var input struct {
		GroupID string `json:"group_id"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	n, err := s.store.MoveEntries([]string{r.PathValue("id")}, input.GroupID, time.Now())
	if err == nil && n == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	s.get(w, r)
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs     []string `json:"ids"`
		GroupID string   `json:"group_id"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1000 {
		s.fail(w, r, 400, "Zwischen 1 und 1000 Einträge auswählen", nil)
		return
	}
	n, err := s.store.MoveEntries(input.IDs, input.GroupID, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"moved": n})
}

const aiSettingName = "ai"

func (s *Server) loadAI() (ai.Settings, error) {
	var cur ai.Settings
	b, ok, err := s.store.Setting(aiSettingName)
	if err != nil || !ok {
		return cur, err
	}
	return cur, json.Unmarshal(b, &cur)
}

type aiView struct {
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	APIVersion string `json:"api_version"`
	KeySet     bool   `json:"key_set"`
}

// view never includes the API key; only whether one is stored.
func viewAI(c ai.Settings) aiView {
	if c.Provider == "" {
		c.Provider = ai.ProviderOpenAI
	}
	if c.APIVersion == "" {
		c.APIVersion = ai.DefaultAPIVersion
	}
	return aiView{c.Enabled, c.Provider, c.Endpoint, c.Model, c.APIVersion, c.APIKey != ""}
}

func (s *Server) getAI(w http.ResponseWriter, r *http.Request) {
	cur, err := s.loadAI()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, viewAI(cur))
}

type aiInput struct {
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	APIVersion string `json:"api_version"`
	APIKey     string `json:"api_key"`
	RemoveKey  bool   `json:"remove_key"`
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
	next := ai.Settings{Enabled: in.Enabled, Provider: strings.TrimSpace(in.Provider), Endpoint: in.Endpoint, Model: in.Model, APIVersion: in.APIVersion, APIKey: in.APIKey}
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
	next, ok := s.resolveAI(w, r)
	if !ok {
		return
	}
	var payload []byte
	if next.Enabled || next.Endpoint != "" || next.Model != "" {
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
	writeJSON(w, 200, viewAI(next))
}

func (s *Server) testAI(w http.ResponseWriter, r *http.Request) {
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
	title, fromAI, err := s.ai.Title(r.Context(), cur, input.Content)
	if err != nil {
		s.log.Warn("KI-Titel nicht verfügbar; lokale Ableitung genutzt", "error", err)
	}
	source := "local"
	if fromAI {
		source = "ai"
	}
	writeJSON(w, 200, map[string]string{"title": title, "source": source})
}
