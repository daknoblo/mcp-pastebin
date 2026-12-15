package web

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func (e *agentEnv) call(method, path, token string, body io.Reader, length int64, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	if body != nil {
		r.ContentLength = length
	}
	r.Header.Set("X-Transfer-Request", "1")
	if token != "" {
		r.Header.Set(agent.TokenHeader, token)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w
}

func (e *agentEnv) init(token, name string, size int64) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]any{"name": name, "size": size})
	return e.call("POST", agent.UploadBasePath+"/init", token, bytes.NewReader(b), int64(len(b)), map[string]string{"Content-Type": "application/json"})
}

func (e *agentEnv) chunk(token string, offset int64, data []byte, declared int64) *httptest.ResponseRecorder {
	return e.call("PUT", agent.UploadBasePath+"/chunk", token, bytes.NewReader(data), declared, map[string]string{"Upload-Offset": strconv.FormatInt(offset, 10)})
}

func decodeState(t *testing.T, w *httptest.ResponseRecorder) agent.State {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
	var st agent.State
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func (e *agentEnv) ticket(t *testing.T, name string, size int64, group string) string {
	t.Helper()
	tk, err := e.agent.Prepare(agent.PrepareInput{Filename: name, Size: size, Group: group})
	if err != nil {
		t.Fatal(err)
	}
	return tk.Token
}

func TestAgentAPIIsOffWithoutMCP(t *testing.T) {
	e := newAgentEnv(t, false)
	for _, path := range []string{"init", "status", "chunk", "complete"} {
		for _, method := range []string{"GET", "POST", "PUT"} {
			if w := e.call(method, agent.UploadBasePath+"/"+path, "tu_x", nil, 0, nil); w.Code != 404 && w.Code != 405 {
				t.Errorf("%s %s answered %d without MCP", method, path, w.Code)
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

func TestAgentUploadRejectsMissingAndWrongTickets(t *testing.T) {
	e := newAgentEnv(t, true)
	for _, token := range []string{"", "tu_falsch"} {
		for name, w := range map[string]*httptest.ResponseRecorder{
			"init":     e.init(token, "a", 1),
			"status":   e.call("GET", agent.UploadBasePath+"/status", token, nil, 0, nil),
			"chunk":    e.chunk(token, 0, []byte("x"), 1),
			"complete": e.call("POST", agent.UploadBasePath+"/complete", token, nil, 0, nil),
		} {
			if w.Code != 401 {
				t.Errorf("%s with token %q: %d", name, token, w.Code)
			}
		}
	}
	if len(e.store.List("", "date", true, time.Now())) != 0 {
		t.Fatal("unauthenticated requests created entries")
	}
}

func TestAgentUploadThrottlesWrongTickets(t *testing.T) {
	e := newAgentEnv(t, true)
	good := e.ticket(t, "a", 1, "")
	var last *httptest.ResponseRecorder
	for i := 0; i < 12; i++ {
		last = e.call("GET", agent.UploadBasePath+"/status", "tu_falsch", nil, 0, nil)
	}
	if last.Code != 429 || last.Header().Get("Retry-After") == "" {
		t.Fatalf("not throttled: %d", last.Code)
	}
	if w := e.init(good, "a", 1); w.Code != 429 {
		t.Fatalf("valid ticket during throttle: %d", w.Code)
	}
}

func TestAgentUploadNeedsSameOriginHeader(t *testing.T) {
	e := newAgentEnv(t, true)
	token := e.ticket(t, "a", 1, "")
	r := httptest.NewRequest("POST", agent.UploadBasePath+"/init", strings.NewReader(`{"name":"a","size":1}`))
	r.Header.Set(agent.TokenHeader, token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("init without X-Transfer-Request: %d", w.Code)
	}
}

func TestAgentUploadValidatesInit(t *testing.T) {
	e := newAgentEnv(t, true)
	g, err := e.store.CreateGroup("Arbeit", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token := e.ticket(t, "a.bin", 10, "Arbeit")
	if w := e.init(token, "b.bin", 10); w.Code != 400 {
		t.Fatalf("other name: %d", w.Code)
	}
	if w := e.init(token, "a.bin", 11); w.Code != 400 {
		t.Fatalf("other size: %d", w.Code)
	}
	if _, err := e.store.DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.init(token, "a.bin", 10); w.Code != 400 {
		t.Fatalf("deleted group: %d", w.Code)
	}
	if n := len(e.store.List("", "date", true, time.Now())); n != 0 {
		t.Fatalf("failed init left %d entries", n)
	}
}

func chunkData(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*31) + seed
	}
	return b
}

func TestAgentUploadResumesAfterAbort(t *testing.T) {
	e := newAgentEnv(t, true)
	g, err := e.store.CreateGroup("Berichte", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	size := config.ChunkSize + 3<<20
	data := append(chunkData(int(config.ChunkSize), 1), chunkData(3<<20, 2)...)
	token := e.ticket(t, "bericht.bin", size, "Berichte")
	st := decodeState(t, e.init(token, "bericht.bin", size))
	if st.Offset != 0 || st.Size != size || st.ChunkSize != config.ChunkSize {
		t.Fatalf("init state: %#v", st)
	}
	if w := e.chunk(token, 0, data[:config.ChunkSize], config.ChunkSize); w.Code != 200 || w.Header().Get("Upload-Offset") != strconv.FormatInt(config.ChunkSize, 10) {
		t.Fatalf("first chunk: %d %s", w.Code, w.Body)
	}
	// The connection breaks during the second chunk: fewer bytes arrive than announced.
	if w := e.chunk(token, config.ChunkSize, data[config.ChunkSize:config.ChunkSize+1<<20], 3<<20); w.Code != 400 {
		t.Fatalf("aborted chunk: %d %s", w.Code, w.Body)
	}
	status := decodeState(t, e.call("GET", agent.UploadBasePath+"/status", token, nil, 0, nil))
	if status.Offset != config.ChunkSize || status.Complete {
		t.Fatalf("status after abort: %#v", status)
	}
	if w := e.chunk(token, 0, data[:config.ChunkSize], config.ChunkSize); w.Code != 409 || !strings.Contains(w.Body.String(), `"offset":`+strconv.FormatInt(config.ChunkSize, 10)) {
		t.Fatalf("stale offset must answer 409 with the current offset: %d %s", w.Code, w.Body)
	}
	if w := e.call("POST", agent.UploadBasePath+"/complete", token, nil, 0, nil); w.Code != 409 {
		t.Fatalf("complete with missing bytes: %d", w.Code)
	}
	// A repeated init resumes from the stored offset.
	if again := decodeState(t, e.init(token, "bericht.bin", size)); again.Offset != config.ChunkSize || again.EntryID != st.EntryID {
		t.Fatalf("resume via init: %#v", again)
	}
	if w := e.chunk(token, config.ChunkSize, data[config.ChunkSize:], 3<<20); w.Code != 200 {
		t.Fatalf("resumed chunk: %d %s", w.Code, w.Body)
	}
	w := e.call("POST", agent.UploadBasePath+"/complete", token, nil, 0, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/entry/"+st.EntryID) {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	if w := e.call("GET", agent.UploadBasePath+"/status", token, nil, 0, nil); w.Code != 401 {
		t.Fatalf("ticket must be consumed: %d", w.Code)
	}
	entry, err := e.store.Get(st.EntryID, time.Now())
	if err != nil || entry.GroupID != g.ID || entry.Title != "bericht.bin" || entry.Pending || len(entry.Files) != 1 || !entry.Files[0].Complete {
		t.Fatalf("entry: %#v %v", entry, err)
	}
	var out bytes.Buffer
	if err := e.store.StreamFile(&out, entry.ID, entry.Files[0].ID, time.Now()); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("stored content differs (%d bytes): %v", out.Len(), err)
	}
}

func TestAgentUploadOf100MiBTakesTwoChunks(t *testing.T) {
	if testing.Short() {
		t.Skip("100 MiB")
	}
	e := newAgentEnv(t, true)
	const size = 100 << 20
	token := e.ticket(t, "gross.bin", size, "")
	st := decodeState(t, e.init(token, "gross.bin", size))
	half := chunkData(int(config.ChunkSize), 7)
	chunks := 0
	for offset := int64(0); offset < size; offset += config.ChunkSize {
		n := min(config.ChunkSize, size-offset)
		if w := e.chunk(token, offset, half[:n], n); w.Code != 200 {
			t.Fatalf("chunk at %d: %d %s", offset, w.Code, w.Body)
		}
		chunks++
	}
	if chunks != 2 {
		t.Fatalf("%d chunks", chunks)
	}
	if w := e.call("POST", agent.UploadBasePath+"/complete", token, nil, 0, nil); w.Code != 200 {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	if entry, err := e.store.Get(st.EntryID, time.Now()); err != nil || entry.Size() != size {
		t.Fatalf("entry: %#v %v", entry, err)
	}
}

func TestAgentUploadLimitFollowsSettings(t *testing.T) {
	e := newAgentEnv(t, true)
	if err := e.agent.SetMaxUpload(1 << 20); err != nil {
		t.Fatal(err)
	}
	if _, err := e.agent.Prepare(agent.PrepareInput{Filename: "a", Size: 1<<20 + 1}); err == nil {
		t.Fatal("size above the setting accepted")
	}
	token := e.ticket(t, "a", 1<<20, "")
	// Lowering the limit after the ticket was issued still blocks the upload.
	if err := e.agent.SetMaxUpload(1 << 10); err != nil {
		t.Fatal(err)
	}
	if w := e.init(token, "a", 1<<20); w.Code != 400 {
		t.Fatalf("lowered limit ignored: %d", w.Code)
	}
	// The browser upload keeps its own, higher limit.
	w := request(t, e.handler, "POST", "/api/entries", `{"type":"files","title":"web"}`)
	var entry store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &entry); err != nil || w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := request(t, e.handler, "POST", "/api/entries/"+entry.ID+"/files", `{"name":"gross.bin","size":2097152}`); w.Code != 201 {
		t.Fatalf("the web limit must stay independent: %d %s", w.Code, w.Body)
	}
}

func TestAgentUploadLogsNeverShowTicketsOrNames(t *testing.T) {
	e := newAgentEnv(t, true)
	if _, err := e.store.CreateGroup("Geheime-Gruppe", time.Now()); err != nil {
		t.Fatal(err)
	}
	token := e.ticket(t, "geheimer-name.pdf", 4, "Geheime-Gruppe")
	st := decodeState(t, e.init(token, "geheimer-name.pdf", 4))
	e.chunk(token, 0, []byte("abcd"), 4)
	e.call("POST", agent.UploadBasePath+"/complete", token, nil, 0, nil)
	e.call("GET", agent.UploadBasePath+"/status", "tu_falsches-ticket", nil, 0, nil)
	logs := e.log.String()
	for _, secret := range []string{token, "tu_falsches-ticket", "geheimer-name", "Geheime-Gruppe"} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains %q:\n%s", secret, logs)
		}
	}
	if !strings.Contains(logs, st.EntryID) || !strings.Contains(logs, `"stage":"complete"`) {
		t.Fatalf("audit lines missing:\n%s", logs)
	}
}
