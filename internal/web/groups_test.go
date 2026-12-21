package web

import (
	"bytes"
	"encoding/json"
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
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

func testServerAt(t *testing.T, dir string) http.Handler {
	t.Helper()
	s, err := store.Open(dir, "server test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	handler, err := New(s, config.Config{MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func asJSON(t *testing.T, w *httptest.ResponseRecorder, status int, into any) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
}

func createEntry(t *testing.T, h http.Handler, title, content, group string) store.Entry {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"type": "text", "title": title, "content": content, "group_id": group})
	var e store.Entry
	asJSON(t, request(t, h, "POST", "/api/entries", string(b)), 201, &e)
	return e
}

type listResponse struct {
	Entries []struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		GroupID string `json:"group_id"`
	} `json:"entries"`
	Groups    []store.GroupInfo `json:"groups"`
	Ungrouped int               `json:"ungrouped"`
	Total     int               `json:"total"`
}

func list(t *testing.T, h http.Handler, query string) listResponse {
	t.Helper()
	var l listResponse
	asJSON(t, request(t, h, "GET", "/api/entries?"+query, ""), 200, &l)
	return l
}

func TestGroupLifecycleKeepsEntries(t *testing.T) {
	_, h := testServer(t)
	var g store.Group
	asJSON(t, request(t, h, "POST", "/api/groups", `{"name":"Arbeit"}`), 201, &g)
	asJSON(t, request(t, h, "POST", "/api/groups", `{"name":"arbeit"}`), 400, nil)
	var other store.Group
	asJSON(t, request(t, h, "POST", "/api/groups", `{"name":"Privat"}`), 201, &other)
	a := createEntry(t, h, "Alpha", "gemeinsam eins", g.ID)
	createEntry(t, h, "Beta", "gemeinsam zwei", g.ID)
	loose := createEntry(t, h, "Gamma", "gemeinsam drei", "")
	b, _ := json.Marshal(map[string]string{"type": "text", "group_id": strings.Repeat("a", 32)})
	asJSON(t, request(t, h, "POST", "/api/entries", string(b)), 400, nil)

	l := list(t, h, "group="+g.ID+"&q=gemeinsam&sort=created&order=asc")
	if len(l.Entries) != 2 || l.Entries[0].Title != "Alpha" || l.Entries[0].GroupID != g.ID || l.Total != 3 || l.Ungrouped != 1 {
		t.Fatalf("tab list: %+v", l)
	}
	if l = list(t, h, "group=none"); len(l.Entries) != 1 || l.Entries[0].ID != loose.ID {
		t.Fatalf("ungrouped list: %+v", l)
	}
	if l = list(t, h, "group="+g.ID+"&q=drei"); len(l.Entries) != 0 {
		t.Fatalf("search must stay within the tab: %+v", l)
	}
	asJSON(t, request(t, h, "GET", "/api/entries?group=bogus", ""), 400, nil)

	asJSON(t, request(t, h, "PATCH", "/api/entries/"+loose.ID, `{"group_id":"`+g.ID+`"}`), 200, nil)
	var moved struct{ Moved int }
	asJSON(t, request(t, h, "POST", "/api/entries/move", `{"ids":["`+loose.ID+`","`+a.ID+`"],"group_id":"`+other.ID+`"}`), 200, &moved)
	if moved.Moved != 2 {
		t.Fatalf("moved %d", moved.Moved)
	}
	asJSON(t, request(t, h, "PATCH", "/api/entries/"+strings.Repeat("b", 32), `{"group_id":""}`), 404, nil)

	var del map[string]int
	asJSON(t, request(t, h, "DELETE", "/api/groups/"+other.ID, ""), 200, &del)
	if del["moved"] != 2 {
		t.Fatalf("delete reported %v", del)
	}
	l = list(t, h, "")
	if len(l.Entries) != 3 || len(l.Groups) != 1 || l.Ungrouped != 2 || l.Total != 3 {
		t.Fatalf("after group delete: %+v", l)
	}
	asJSON(t, request(t, h, "DELETE", "/api/groups/"+other.ID, ""), 404, nil)
	asJSON(t, request(t, h, "PATCH", "/api/groups/"+g.ID, `{"name":"Büro"}`), 200, &g)
	if l = list(t, h, ""); l.Groups[0].Name != "Büro" || l.Groups[0].Count != 1 {
		t.Fatalf("rename: %+v", l.Groups)
	}
}

func chat(t *testing.T, handler func(r *http.Request, body map[string]any) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		status, content := handler(r, body)
		if status != 200 {
			http.Error(w, "fehler", status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func putAI(t *testing.T, h http.Handler, body map[string]any, status int) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	var out map[string]any
	asJSON(t, request(t, h, "PUT", "/api/settings/ai", string(b)), status, &out)
	return out
}

func TestAISettingsNeverExposeOrLeakTheKey(t *testing.T) {
	dir := t.TempDir()
	h := testServerAt(t, dir)
	var mu sync.Mutex
	var auths []string
	mock := chat(t, func(r *http.Request, _ map[string]any) (int, string) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		return 200, "Mock-Titel"
	})
	const key = "sk-sehr-geheim-98765"
	out := putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": mock.URL + "/v1", "model": "m", "api_key": key}, 200)
	if out["key_set"] != true || strings.Contains(out["endpoint"].(string), key) {
		t.Fatalf("view: %v", out)
	}
	for _, path := range []string{"/api/settings/ai", "/api/config", "/"} {
		if w := request(t, h, "GET", path, ""); strings.Contains(w.Body.String(), key) {
			t.Fatalf("%s returned the API key", path)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "transfer.db")); bytes.Contains(raw, []byte(key)) {
		t.Fatal("API key stored in plaintext")
	}
	if wal, _ := os.ReadFile(filepath.Join(dir, "transfer.db-wal")); bytes.Contains(wal, []byte(key)) {
		t.Fatal("API key stored in plaintext in the WAL")
	}

	// Saving again without a key keeps the stored one for the same endpoint.
	putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": mock.URL + "/v1/", "model": "m2"}, 200)
	var title map[string]string
	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"Irgendein Inhalt"}`), 200, &title)
	if title["title"] != "Mock-Titel" || title["source"] != "ai" {
		t.Fatalf("title: %v", title)
	}
	if len(auths) != 1 || auths[0] != "Bearer "+key {
		t.Fatalf("stored key not used: %v", auths)
	}
	var test map[string]any
	asJSON(t, request(t, h, "POST", "/api/settings/ai/test", `{"enabled":true,"provider":"openai","endpoint":"`+mock.URL+`/v1","model":"m"}`), 200, &test)
	if test["ok"] != true {
		t.Fatalf("connection test: %v", test)
	}

	// The key must not follow a changed endpoint.
	putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": "https://anderer.example.com/v1", "model": "m"}, 400)
	asJSON(t, request(t, h, "POST", "/api/settings/ai/test", `{"enabled":true,"provider":"openai","endpoint":"http://127.0.0.1:1/v1","model":"m"}`), 400, nil)

	out = putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": mock.URL + "/v1", "model": "m", "remove_key": true}, 200)
	if out["key_set"] != false {
		t.Fatalf("key not removed: %v", out)
	}
	putAI(t, h, map[string]any{"enabled": true, "provider": "azure", "endpoint": "https://x.openai.azure.com", "model": "dep"}, 400)
	putAI(t, h, map[string]any{"enabled": false, "provider": "openai", "endpoint": "", "model": ""}, 200)
}

func TestTitleEndpointFallbacks(t *testing.T) {
	_, h := testServer(t)
	var title map[string]string
	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"\n# Server migrieren\nDetails"}`), 200, &title)
	if title["title"] != "Server migrieren" || title["source"] != "local" {
		t.Fatalf("not configured: %v", title)
	}

	broken := chat(t, func(*http.Request, map[string]any) (int, string) { return 503, "" })
	putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": broken.URL, "model": "m"}, 200)
	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"Notiz zum Umzug"}`), 200, &title)
	if title["title"] != "Notiz zum Umzug" || title["source"] != "local" {
		t.Fatalf("HTTP error: %v", title)
	}

	slow := chat(t, func(*http.Request, map[string]any) (int, string) { time.Sleep(2 * time.Second); return 200, "zu spät" })
	old := ai.Timeout
	ai.Timeout = 100 * time.Millisecond
	t.Cleanup(func() { ai.Timeout = old })
	putAI(t, h, map[string]any{"enabled": true, "provider": "openai", "endpoint": slow.URL, "model": "m"}, 200)
	start := time.Now()
	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"Notiz zum Umzug"}`), 200, &title)
	if title["source"] != "local" || title["title"] != "Notiz zum Umzug" || time.Since(start) > time.Second {
		t.Fatalf("timeout: %v after %v", title, time.Since(start))
	}

	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"x","unbekannt":1}`), 400, nil)
	asJSON(t, request(t, h, "POST", "/api/title", `{"content":"`+strings.Repeat("a", 300<<10)+`"}`), 400, nil)
}
