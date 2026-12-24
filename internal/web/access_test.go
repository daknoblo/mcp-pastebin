package web

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

func assertion(claims string) string {
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".c2ln"
}

func TestMachineIdentitiesOnlyReachTheHealthPages(t *testing.T) {
	_, handler := testServer(t)
	machine := assertion(`{"type":"app","common_name":"abc.access","sub":""}`)
	person := assertion(`{"type":"app","email":"a@example.org","sub":"7335d417"}`)
	for _, tc := range []struct {
		name, assertion, method, path string
		want                          int
	}{
		{"machine start page", machine, "GET", "/", 200},
		{"machine health", machine, "GET", "/healthz", 204},
		{"machine list", machine, "GET", "/api/entries", 403},
		{"machine backup", machine, "GET", "/api/backup", 403},
		{"machine delete", machine, "POST", "/api/entries/delete", 403},
		{"machine other page", machine, "GET", "/einstellungen", 403},
		{"unreadable", "x.y", "GET", "/api/entries", 403},
		{"no identity", assertion(`{}`), "GET", "/api/entries", 403},
		{"person", person, "GET", "/api/entries", 200},
		{"without Access", "", "GET", "/api/entries", 200},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"ids":["x"]}`))
		r.Header.Set("X-Mcp-Pastebin-Request", "1")
		r.Header.Set("Content-Type", "application/json")
		if tc.assertion != "" {
			r.Header.Set("Cf-Access-Jwt-Assertion", tc.assertion)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: HTTP %d, want %d", tc.name, w.Code, tc.want)
		}
	}
}

func TestRequestLog(t *testing.T) {
	s, err := store.Open(t.TempDir(), "p", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var logs bytes.Buffer
	handler, err := New(s, config.Config{MaxFileSize: 1 << 20, UploadTimeout: time.Minute}, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/healthz", "/static/app.css", "/api/config", "/api/entries/unbekannt", "/static/fehlt.js"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	want := map[string]float64{"/api/config": 200, "/api/entries/unbekannt": 404, "/static/fehlt.js": 404}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != len(want) {
		t.Fatalf("expected %d lines:\n%s", len(want), logs.String())
	}
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["duration_ms"]; !ok || m["status"] != want[m["path"].(string)] {
			t.Errorf("line: %s", line)
		}
	}
}

func TestBackupDownload(t *testing.T) {
	s, handler := testServer(t)
	if _, err := s.Create(store.Entry{Type: "text", Title: "geheim-titel", Content: "x"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := request(t, handler, "GET", "/api/backup", "")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), ".tar") || bytes.Contains(w.Body.Bytes(), []byte("geheim-titel")) {
		t.Fatalf("HTTP %d %v", w.Code, w.Header())
	}
	var names []string
	for r := tar.NewReader(w.Body); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "vault.json,transfer.db" {
		t.Fatalf("archive: %v", names)
	}
}
