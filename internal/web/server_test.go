package web

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/store"
)

func testServer(t *testing.T) (*store.Store, http.Handler) {
	t.Helper()
	s, err := store.Open(t.TempDir(), "server test passphrase", config.DefaultMaxFileSize)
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
	return s, handler
}

func request(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Mcp-Pastebin-Request", "1")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLegacyRequestHeadersStillAccepted(t *testing.T) {
	_, handler := testServer(t)
	for _, header := range []string{"X-Paster-Request", "X-Transfer-Request"} {
		r := httptest.NewRequest("POST", "/api/entries", strings.NewReader(`{"type":"text","content":"x"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(header, "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code == 403 {
			t.Fatalf("legacy %s header rejected: %d", header, w.Code)
		}
	}
}

func TestExactSourceRawDownloadAndHeaders(t *testing.T) {
	_, handler := testServer(t)
	source := "\ufeffpackage main\r\n\t// trailing  \r\n\r\n"
	b, _ := json.Marshal(map[string]string{"type": "code", "title": "mein-code", "language": "go", "content": source})
	w := request(t, handler, "POST", "/api/entries", string(b))
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var e store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	w = request(t, handler, "GET", "/raw/"+e.ID, "")
	if w.Code != 200 || w.Body.String() != source || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("raw response differs: %d %q", w.Code, w.Body.String())
	}
	w = request(t, handler, "GET", "/download/"+e.ID, "")
	if w.Body.String() != source || !strings.Contains(w.Header().Get("Content-Disposition"), "mein-code.go") {
		t.Fatalf("code download: %s", w.Header())
	}
	w = request(t, handler, "GET", "/", "")
	csp := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "'nonce-") {
		t.Fatalf("invalid CSP: %s", csp)
	}
	for _, header := range []string{"X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options", "Cache-Control"} {
		if w.Header().Get(header) == "" {
			t.Errorf("missing header %s", header)
		}
	}
	if strings.Contains(w.Body.String(), "<script>") || strings.Contains(w.Body.String(), "<style>") {
		t.Fatal("inline script or stylesheet")
	}
}

func TestCSRFAndInvalidInputs(t *testing.T) {
	_, handler := testServer(t)
	for _, test := range []struct {
		origin string
		header bool
	}{{"https://evil.example", true}, {"", false}, {"null", true}} {
		r := httptest.NewRequest("POST", "/api/entries", strings.NewReader(`{"type":"text"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", test.origin)
		if test.header {
			r.Header.Set("X-Mcp-Pastebin-Request", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("accepted cross-origin or unprotected request: %d", w.Code)
		}
	}
	for _, body := range []string{`{"type":"unknown"}`, `{"type":"text","expires":"2000-01-01T00:00:00Z"}`, `{"type":"text","unexpected":true}`, `{} {}`} {
		if w := request(t, handler, "POST", "/api/entries", body); w.Code != 400 {
			t.Fatalf("accepted invalid input %s: %d", body, w.Code)
		}
	}
	if w := request(t, handler, "GET", "/api/entries/invalid-id", ""); w.Code != 404 {
		t.Fatal("accepted invalid ID")
	}
}

func TestRichContentIsSanitizedBeforePersistenceAndSearch(t *testing.T) {
	s, handler := testServer(t)
	w := request(t, handler, "POST", "/api/entries", `{"type":"rich","content":"<p><b>Hello</b> &amp; world</p><script>evil()</script><img src=x onerror=evil()>","title":"Formatierung"}`)
	if w.Code != 201 {
		t.Fatalf("create: %s", w.Body)
	}
	var e store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Get(e.ID, time.Now())
	if err != nil || strings.Contains(saved.Content, "<script") || strings.Contains(saved.Content, "onerror") {
		t.Fatalf("unsafe persisted rich text: %s %v", saved.Content, err)
	}
	if got := s.List("hello & world", "created", false, time.Now()); len(got) != 1 {
		t.Fatal("search does not use rich text's visible content")
	}
	w = request(t, handler, "GET", "/api/entries", "")
	if strings.Contains(w.Body.String(), `"content"`) {
		t.Fatal("listing unnecessarily returned all raw contents")
	}
}

func TestFileUploadHTTPProtocol(t *testing.T) {
	_, handler := testServer(t)
	w := request(t, handler, "POST", "/api/entries", `{"type":"files"}`)
	var e store.Entry
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	w = request(t, handler, "POST", "/api/entries/"+e.ID+"/files", `{"name":"original.html","size":8}`)
	var f store.File
	if err := json.Unmarshal(w.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	path := "/api/entries/" + e.ID + "/files/" + f.ID
	r := httptest.NewRequest("PUT", path, strings.NewReader("<script>"))
	r.Header.Set("Upload-Offset", "0")
	r.Header.Set("X-Transfer-Request", "1")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	w = request(t, handler, "POST", path+"/complete", "")
	if w.Code != 200 {
		t.Fatalf("complete: %s", w.Body)
	}
	w = request(t, handler, "GET", path+"/download", "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), []byte("<script>")) ||
		w.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("file not safely delivered as attachment: %d %s", w.Code, w.Header())
	}
	r = httptest.NewRequest("PUT", path, strings.NewReader("x"))
	r.ContentLength = config.ChunkSize + 1
	r.Header.Set("Upload-Offset", "0")
	r.Header.Set("X-Transfer-Request", "1")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("accepted oversized chunk: %d", w.Code)
	}
}

func TestReplaceEntryKeepsIDCreatedFilesAndUpdatesSearch(t *testing.T) {
	s, h := testServer(t)
	var g store.Group
	asJSON(t, request(t, h, "POST", "/api/groups", `{"name":"Arbeit"}`), 201, &g)
	var e store.Entry
	asJSON(t, request(t, h, "POST", "/api/entries", `{"type":"text","title":"Alt","content":"erster Inhalt"}`), 201, &e)
	var f store.File
	asJSON(t, request(t, h, "POST", "/api/entries/"+e.ID+"/files", `{"name":"a.txt","size":3}`), 201, &f)

	source := "\ufeffpackage main\r\n\t// bleibt  \r\n"
	body, _ := json.Marshal(map[string]any{"type": "code", "title": "Neu", "content": source, "language": "Go", "group_id": g.ID, "expires": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	var got store.Entry
	asJSON(t, request(t, h, "PUT", "/api/entries/"+e.ID, string(body)), 200, &got)
	if got.ID != e.ID || !got.Created.Equal(e.Created) || got.Modified == nil || got.Expires == nil || len(got.Files) != 1 || got.Files[0].ID != f.ID {
		t.Fatalf("replace did not keep identity, files and creation time: %+v", got)
	}
	saved, err := s.Get(e.ID, time.Now())
	if err != nil || saved.Content != source || saved.Language != "Go" || saved.GroupID != g.ID || saved.Title != "Neu" {
		t.Fatalf("persisted entry differs: %+v %v", saved, err)
	}
	if len(s.List("erster Inhalt", "created", false, time.Now())) != 0 || len(s.List("bleibt", "created", false, time.Now())) != 1 {
		t.Fatal("search still uses the old content")
	}

	asJSON(t, request(t, h, "PUT", "/api/entries/"+e.ID, `{"type":"unknown"}`), 400, nil)
	asJSON(t, request(t, h, "PUT", "/api/entries/"+e.ID, `{"type":"text","group_id":"`+strings.Repeat("a", 32)+`"}`), 400, nil)
	asJSON(t, request(t, h, "PUT", "/api/entries/"+strings.Repeat("b", 32), `{"type":"text"}`), 404, nil)
}

func TestAutoFormatFallbackOnCreate(t *testing.T) {
	_, h := testServer(t)
	for _, c := range []struct{ content, format, language string }{
		{"Können wir mit Starten, sobald GRS verfügbar ist, sollten wir in Prod aber darauf wechseln.", "text", ""},
		{"# Notiz\n\n- eins\n- zwei\n\nSiehe [Wiki](https://example.org).", "markdown", ""},
		{"package main\n\nfunc main() {\n\tprintln(\"x\")\n}\n", "code", "Go"},
		{"  ", "files", ""},
	} {
		b, _ := json.Marshal(map[string]string{"type": "auto", "content": c.content})
		var e store.Entry
		asJSON(t, request(t, h, "POST", "/api/entries", string(b)), 201, &e)
		if e.Type != c.format || e.Language != c.language || e.Content != c.content {
			t.Errorf("%q: got %s/%q", c.content, e.Type, e.Language)
		}
	}
}
