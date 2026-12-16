package web

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type agentEnv struct {
	store   *store.Store
	handler http.Handler
	agent   *agent.Service
	log     *lockedBuffer
}

func newAgentEnv(t *testing.T, mcp bool) *agentEnv {
	t.Helper()
	s, err := store.Open(t.TempDir(), "agent api test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	logs := &lockedBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	cfg := config.Config{MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute, UploadTokenTTL: 30 * time.Minute, MCPEnabled: mcp}
	svc := agent.New(s, cfg, log)
	handler, err := New(s, cfg, log, WithAgent(svc))
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{s, handler, svc, logs}
}

func (e *agentEnv) call(method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("X-Transfer-Request", "1")
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w
}

// The agent upload API lives on the internal MCP listener only (behind the
// gateway); the web port must not offer a second way in.
func TestAgentUploadAPIIsNotOnTheWebPort(t *testing.T) {
	for _, mcp := range []bool{false, true} {
		e := newAgentEnv(t, mcp)
		for _, path := range []string{"init", "status", "chunk", "complete"} {
			for _, method := range []string{"GET", "POST", "PUT"} {
				if w := e.call(method, agent.UploadBasePath+"/"+path); w.Code != 404 && w.Code != 405 {
					t.Errorf("%s %s answered %d (mcp=%v)", method, path, w.Code, mcp)
				}
			}
		}
	}
}

func TestAgentSettingsAPI(t *testing.T) {
	e := newAgentEnv(t, true)
	w := request(t, e.handler, "GET", "/api/settings/agent", "")
	var v agentSettingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if v.UploadURLSet {
		t.Fatalf("upload URL reported without TRANSFER_AGENT_UPLOAD_URL: %#v", v)
	}
	if v.MaxUpload != 100<<20 || v.DefaultMaxUpload != 100<<20 || v.Limit != config.DefaultMaxFileSize || v.ChunkSize != config.ChunkSize || !v.MCPEnabled {
		t.Fatalf("unexpected defaults: %#v", v)
	}
	if w := request(t, e.handler, "PUT", "/api/settings/agent", `{"max_upload": 209715200}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"max_upload":209715200`) {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"max_upload": 0}`, `{"max_upload": -1}`, `{"max_upload": 5368709121}`, `{"max_upload": "x"}`, `{"unbekannt": 1}`} {
		if w := request(t, e.handler, "PUT", "/api/settings/agent", body); w.Code != 400 {
			t.Errorf("%s accepted: %d", body, w.Code)
		}
	}
	// The new limit applies to tickets at once.
	if _, err := e.agent.Prepare(agent.PrepareInput{Filename: "a", Size: 150 << 20}); err != nil {
		t.Fatalf("limit from settings not applied: %v", err)
	}
	r := httptest.NewRequest("PUT", "/api/settings/agent", strings.NewReader(`{"max_upload": 1}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("settings change without same-origin header: %d", w.Code)
	}
}

func TestAgentUploadLimitDoesNotLimitBrowserUploads(t *testing.T) {
	e := newAgentEnv(t, true)
	if err := e.agent.SetMaxUpload(1 << 10); err != nil {
		t.Fatal(err)
	}
	w := request(t, e.handler, "POST", "/api/entries", `{"type":"files","title":"web"}`)
	var entry store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &entry); err != nil || w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := request(t, e.handler, "POST", "/api/entries/"+entry.ID+"/files", `{"name":"gross.bin","size":2097152}`); w.Code != 201 {
		t.Fatalf("the web limit must stay independent: %d %s", w.Code, w.Body)
	}
}
