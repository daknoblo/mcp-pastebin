package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testToken = "0123456789abcdef0123456789abcdef0123"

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

type env struct {
	t       *testing.T
	store   *store.Store
	agent   *agent.Service
	cfg     config.Config
	log     *lockedBuffer
	now     time.Time
	handler http.Handler
	url     string
}

func baseConfig() config.Config {
	return config.Config{
		MaxFileSize: config.DefaultMaxFileSize, MCPEnabled: true, MCPToken: testToken, MCPMaxBytes: config.DefaultMCPMaxBytes,
		MCPMaxBodyBytes: config.DefaultMCPMaxBodyBytes,
		MCPHosts:        []string{"transfer", "localhost", "127.0.0.1", "::1"}, MCPRatePerMinute: 1000, UploadTokenTTL: 30 * time.Minute,
		AgentUploadURL: "https://mcp-gateway.example/upload/transfer",
	}
}

func newEnv(t *testing.T, mutate func(*config.Config)) *env {
	t.Helper()
	cfg := baseConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := store.Open(t.TempDir(), "mcp test passphrase", cfg.MaxFileSize)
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
	e := &env{t: t, store: s, cfg: cfg, log: logs, now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	e.agent = agent.New(s, cfg, log)
	e.agent.SetClock(func() time.Time { return e.now })
	e.handler = New(Options{Store: s, Agent: e.agent, Config: cfg, Log: log, Now: func() time.Time { return e.now }})
	srv := httptest.NewServer(e.handler)
	t.Cleanup(srv.Close)
	e.url = srv.URL + "/mcp"
	return e
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) session() *mcp.ClientSession {
	e.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-gateway", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.url, HTTPClient: &http.Client{Transport: bearer{testToken}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = session.Close() })
	return session
}

// result of a tool call: text of an error, or the structured output decoded into out.
func callTool(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any, out any) (errText string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		var text strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text.WriteString(tc.Text)
			}
		}
		return text.String()
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s: %v\n%s", tool, err, b)
		}
	}
	return ""
}

func (e *env) text(title, content, group string) store.Entry {
	e.t.Helper()
	entry, err := e.store.Create(store.Entry{Title: title, Type: "text", Content: content, GroupID: group}, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	return entry
}

func rawPost(t *testing.T, url string, header map[string]string, body string) *http.Response {
	t.Helper()
	r, err := http.NewRequest("POST", url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		r.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

const listRequest = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func TestBearerAuthentication(t *testing.T) {
	e := newEnv(t, nil)
	for name, header := range map[string]map[string]string{
		"missing":      {},
		"wrong":        {"Authorization": "Bearer " + strings.Repeat("x", len(testToken))},
		"prefix":       {"Authorization": "Bearer " + testToken[:10]},
		"longer":       {"Authorization": "Bearer " + testToken + "x"},
		"wrong scheme": {"Authorization": "Basic " + testToken},
		"raw token":    {"Authorization": testToken},
	} {
		if resp := rawPost(t, e.url, header, listRequest); resp.StatusCode != 401 {
			t.Errorf("%s: HTTP %d", name, resp.StatusCode)
		}
	}
	resp := rawPost(t, e.url, map[string]string{"Authorization": "Bearer " + testToken, "MCP-Protocol-Version": "2025-06-18"}, listRequest)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"tools"`) {
		t.Fatalf("valid token: HTTP %d %s", resp.StatusCode, body)
	}
	logs := e.log.String()
	if strings.Contains(logs, testToken) || strings.Contains(logs, "Bearer") || !strings.Contains(logs, `"reason":"token"`) {
		t.Fatalf("rejections must be logged without the token:\n%s", logs)
	}
}

func TestOnlyMCPPathAndPostAreServed(t *testing.T) {
	e := newEnv(t, nil)
	auth := map[string]string{"Authorization": "Bearer " + testToken}
	if resp := rawPost(t, strings.TrimSuffix(e.url, "/mcp")+"/", auth, listRequest); resp.StatusCode != 404 {
		t.Fatalf("root: HTTP %d", resp.StatusCode)
	}
	for _, method := range []string{"GET", "DELETE"} {
		r, _ := http.NewRequest(method, e.url, nil)
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set("Accept", "text/event-stream")
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Errorf("%s must not open a session in stateless mode: HTTP %d", method, resp.StatusCode)
		}
	}
	for _, header := range []map[string]string{{"Mcp-Session-Id": "x"}} {
		header["Authorization"] = "Bearer " + testToken
		resp := rawPost(t, e.url, header, listRequest)
		if resp.Header.Get("Mcp-Session-Id") != "" {
			t.Error("stateless server set a session ID")
		}
	}
}

func TestHostAndOriginChecks(t *testing.T) {
	e := newEnv(t, nil)
	auth := "Bearer " + testToken
	for name, tc := range map[string]struct {
		host, origin string
		want         int
	}{
		"allowed host with port": {"transfer:8102", "", 200},
		"localhost":              {"localhost:8102", "", 200},
		"other host":             {"evil.example", "", 403},
		"other host with port":   {"evil.example:8102", "", 403},
		"browser origin":         {"transfer:8102", "https://evil.example", 403},
		"allowed origin":         {"transfer:8102", "http://localhost:3000", 200},
	} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(listRequest))
		r.Host = tc.host
		r.Header.Set("Authorization", auth)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: HTTP %d, want %d (%s)", name, w.Code, tc.want, w.Body)
		}
	}
}

func TestRequestBodyLimit(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBodyBytes = 1 << 20 })
	big := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"` + strings.Repeat("a", 1<<20) + `"}}}`
	if resp := rawPost(t, e.url, map[string]string{"Authorization": "Bearer " + testToken}, big); resp.StatusCode != 413 {
		t.Fatalf("body above the configured limit: HTTP %d", resp.StatusCode)
	}
	e = newEnv(t, nil)
	big = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"` + strings.Repeat("a", config.DefaultMCPMaxBodyBytes) + `"}}}`
	if resp := rawPost(t, e.url, map[string]string{"Authorization": "Bearer " + testToken}, big); resp.StatusCode != 413 {
		t.Fatalf("body above 8 MiB: HTTP %d", resp.StatusCode)
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPRatePerMinute = 5 })
	auth := map[string]string{"Authorization": "Bearer " + testToken}
	codes := []int{}
	for i := 0; i < 7; i++ {
		codes = append(codes, rawPost(t, e.url, auth, listRequest).StatusCode)
	}
	if codes[4] != 200 || codes[5] != 429 || codes[6] != 429 {
		t.Fatalf("status codes: %v", codes)
	}
	e.now = e.now.Add(time.Minute)
	if resp := rawPost(t, e.url, auth, listRequest); resp.StatusCode != 200 {
		t.Fatalf("budget did not refill: HTTP %d", resp.StatusCode)
	}
}

func toolNames(t *testing.T, s *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		names[tool.Name] = tool
	}
	return names
}

func TestToolsAndAnnotations(t *testing.T) {
	e := newEnv(t, nil)
	tools := toolNames(t, e.session())
	for _, name := range []string{"search", "list", "list_groups", "get", "get_file", "create", "upload_file", "prepare_upload"} {
		tool, ok := tools[name]
		if !ok {
			t.Errorf("tool %q missing (the gateway adds the transfer_ prefix)", name)
			continue
		}
		if strings.HasPrefix(name, "transfer_") || tool.Description == "" {
			t.Errorf("tool %q: bad name or no description", name)
		}
		if reads := name != "create" && name != "upload_file" && name != "prepare_upload"; tool.Annotations == nil || tool.Annotations.ReadOnlyHint != reads {
			t.Errorf("tool %q: readOnlyHint wrong: %#v", name, tool.Annotations)
		}
	}
	if len(tools) != 8 {
		t.Errorf("unexpected tools: %d", len(tools))
	}
	for _, name := range []string{"delete", "update", "delete_entry", "update_entry"} {
		if _, ok := tools[name]; ok {
			t.Errorf("tool %q must not exist: no delete or update over MCP", name)
		}
	}
	for _, name := range []string{"get", "get_file", "create", "upload_file"} {
		if !strings.Contains(tools[name].Description, "Klartext") {
			t.Errorf("tool %q: description lacks the plaintext warning", name)
		}
	}
}

func TestReadOnlyHidesWriteTools(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPReadOnly = true })
	s := e.session()
	tools := toolNames(t, s)
	if _, ok := tools["create"]; ok {
		t.Error("create is registered in read-only mode")
	}
	for _, name := range []string{"prepare_upload", "upload_file"} {
		if _, ok := tools[name]; ok {
			t.Errorf("%s is registered in read-only mode", name)
		}
	}
	if len(tools) != 5 {
		t.Errorf("read-only tools: %d", len(tools))
	}
	if _, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "create", Arguments: map[string]any{"content": "x"}}); err == nil {
		t.Error("create is callable in read-only mode")
	}
}

type listOut struct {
	Entries []struct {
		ID, Title, Type, Language, Group, Path string
		Size                                   int64
		FileCount                              int `json:"file_count"`
		Expires                                *time.Time
	}
	TotalMatches int `json:"total_matches"`
	Note         string
}

func TestSearchAndListReturnSummariesOnly(t *testing.T) {
	e := newEnv(t, nil)
	g, _ := e.store.CreateGroup("Arbeit", e.now)
	e.text("Deploy-Notiz", "geheimer-inhalt-xyz", g.ID)
	e.text("Einkauf", "Milch", "")
	if _, err := e.store.Create(store.Entry{Title: "Code", Type: "code", Language: "go", Content: "package x"}, e.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	s := e.session()
	var out listOut
	if msg := callTool(t, s, "search", map[string]any{"query": "geheimer-inhalt"}, &out); msg != "" {
		t.Fatal(msg)
	}
	if len(out.Entries) != 1 || out.Entries[0].Title != "Deploy-Notiz" || out.Entries[0].Group != "Arbeit" || out.Entries[0].Path != "/entry/"+out.Entries[0].ID {
		t.Fatalf("search: %#v", out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "geheimer-inhalt-xyz") {
		t.Fatal("search results must not contain contents")
	}
	callTool(t, s, "search", map[string]any{"group": "arbeit"}, &out)
	if len(out.Entries) != 1 {
		t.Fatalf("group filter: %#v", out)
	}
	callTool(t, s, "search", map[string]any{"group": "Ohne Gruppe"}, &out)
	if len(out.Entries) != 2 {
		t.Fatalf("ungrouped filter: %#v", out)
	}
	callTool(t, s, "search", map[string]any{"type": "code"}, &out)
	if len(out.Entries) != 1 || out.Entries[0].Language != "go" {
		t.Fatalf("type filter: %#v", out)
	}
	callTool(t, s, "list", nil, &out)
	if len(out.Entries) != 3 || out.Entries[0].Title != "Code" {
		t.Fatalf("list must start with the newest: %#v", out)
	}
	callTool(t, s, "list", map[string]any{"order": "asc", "limit": 2}, &out)
	if len(out.Entries) != 2 || out.TotalMatches != 3 || out.Note == "" || out.Entries[0].Title == "Code" {
		t.Fatalf("limit and order: %#v", out)
	}
	for name, args := range map[string]map[string]any{
		"unknown group": {"group": "Gibt es nicht"},
		"bad type":      {"type": "pdf"},
		"bad limit":     {"limit": 101},
		"bad sort":      {"sort": "name"},
		"long query":    {"query": strings.Repeat("a", 1025)},
	} {
		if msg := callTool(t, s, "search", args, nil); msg == "" {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestExpiredEntriesAreInvisible(t *testing.T) {
	e := newEnv(t, nil)
	soon := e.now.Add(time.Hour)
	entry, err := e.store.Create(store.Entry{Title: "Kurzlebig", Type: "text", Content: "x", Expires: &soon}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	s := e.session()
	var out listOut
	callTool(t, s, "search", map[string]any{"query": "Kurz"}, &out)
	if len(out.Entries) != 1 || out.Entries[0].Expires == nil {
		t.Fatalf("live entry: %#v", out)
	}
	e.now = e.now.Add(2 * time.Hour)
	callTool(t, s, "search", map[string]any{"query": "Kurz"}, &out)
	callTool(t, s, "list", nil, &out)
	if len(out.Entries) != 0 {
		t.Fatalf("expired entry listed: %#v", out)
	}
	if msg := callTool(t, s, "get", map[string]any{"id": entry.ID}, nil); !strings.Contains(msg, "nicht gefunden") {
		t.Fatalf("get of an expired entry: %q", msg)
	}
	var groups GroupsOutput
	callTool(t, s, "list_groups", nil, &groups)
	if groups.Total != 0 {
		t.Fatalf("expired entries counted: %#v", groups)
	}
}

func TestListGroups(t *testing.T) {
	e := newEnv(t, nil)
	a, _ := e.store.CreateGroup("Alpha", e.now)
	e.store.CreateGroup("Beta", e.now)
	e.text("a1", "x", a.ID)
	e.text("a2", "x", a.ID)
	e.text("n", "x", "")
	var out GroupsOutput
	callTool(t, e.session(), "list_groups", nil, &out)
	if len(out.Groups) != 2 || out.Groups[0] != (GroupSummary{"Alpha", 2}) || out.Groups[1] != (GroupSummary{"Beta", 0}) || out.Ungrouped != 1 || out.Total != 3 {
		t.Fatalf("%#v", out)
	}
}

func TestGetIsByteExact(t *testing.T) {
	e := newEnv(t, nil)
	source := "\ufeff\tzeile eins  \r\n\r\n\tümlaut – ✓\r\nende"
	entry := e.text("Exakt", source, "")
	var out GetOutput
	if msg := callTool(t, e.session(), "get", map[string]any{"id": entry.ID}, &out); msg != "" {
		t.Fatal(msg)
	}
	if out.Content != source || out.Truncated || out.TotalBytes != len(source) || out.Entry.ID != entry.ID || out.Notice == "" {
		t.Fatalf("get: %#v", out)
	}
}

func TestGetTruncatesVisiblyAtRuneBoundaries(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBytes = 100 })
	content := strings.Repeat("äö", 100)
	entry := e.text("Lang", content, "")
	s := e.session()
	var out GetOutput
	callTool(t, s, "get", map[string]any{"id": entry.ID}, &out)
	if !out.Truncated || out.TotalBytes != len(content) || len(out.Content) != 100 || !strings.HasPrefix(content, out.Content) || out.Note == "" {
		t.Fatalf("truncation: truncated=%v total=%d len=%d note=%q", out.Truncated, out.TotalBytes, len(out.Content), out.Note)
	}
	callTool(t, s, "get", map[string]any{"id": entry.ID, "max_bytes": 11}, &out)
	if len(out.Content) != 10 || !strings.HasPrefix(content, out.Content) {
		t.Fatalf("max_bytes must not split a character: %d bytes %q", len(out.Content), out.Content)
	}
	callTool(t, s, "get", map[string]any{"id": entry.ID, "max_bytes": 100000}, &out)
	if len(out.Content) != 100 {
		t.Fatalf("max_bytes above the configured limit: %d", len(out.Content))
	}
}

func TestGetRejectsBadIDs(t *testing.T) {
	e := newEnv(t, nil)
	s := e.session()
	for _, id := range []string{"", "../etc/passwd", strings.Repeat("0", 32), "nicht-hex"} {
		if msg := callTool(t, s, "get", map[string]any{"id": id}, nil); msg == "" {
			t.Errorf("id %q accepted", id)
		}
	}
}

func TestGetListsFilesAndGetFileReadsSmallOnes(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBytes = 64 })
	entry, err := e.store.Create(store.Entry{Title: "Dateien", Type: "files"}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(name string, data []byte, complete bool) store.File {
		f, err := e.store.AddFile(entry.ID, store.File{Name: name, Size: int64(len(data))}, e.now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.Upload(entry.ID, f.ID, 0, int64(len(data)), bytes.NewReader(data), e.now); err != nil {
			t.Fatal(err)
		}
		if complete {
			if f, err = e.store.Complete(entry.ID, f.ID, e.now); err != nil {
				t.Fatal(err)
			}
		}
		return f
	}
	text := upload("log.txt", []byte("zeile\r\nzwei\t"), true)
	binary := upload("bild.bin", []byte{0, 1, 2, 0xff, 0xfe}, true)
	big := upload("gross.txt", bytes.Repeat([]byte("x"), 65), true)
	partial := upload("halb.txt", []byte("abc"), false)
	s := e.session()

	var got GetOutput
	callTool(t, s, "get", map[string]any{"id": entry.ID}, &got)
	if len(got.Files) != 4 || got.Files[0].Name != "log.txt" || !got.Files[0].Complete || got.Files[3].Complete || got.Entry.FileCount != 4 {
		t.Fatalf("files: %#v", got.Files)
	}
	var f GetFileOutput
	callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": text.ID}, &f)
	if f.Encoding != "utf-8" || f.Content != "zeile\r\nzwei\t" || f.File.Name != "log.txt" {
		t.Fatalf("text file: %#v", f)
	}
	f = GetFileOutput{}
	callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": binary.ID}, &f)
	raw, err := base64.StdEncoding.DecodeString(f.Content)
	if err != nil || f.Encoding != "base64" || !bytes.Equal(raw, []byte{0, 1, 2, 0xff, 0xfe}) {
		t.Fatalf("binary file: %#v", f)
	}
	f = GetFileOutput{}
	callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": big.ID}, &f)
	if f.Content != "" || f.File.Size != 65 || f.Note == "" {
		t.Fatalf("file above the limit must give metadata and a note only: %#v", f)
	}
	f = GetFileOutput{}
	callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": text.ID, "max_bytes": 3}, &f)
	if f.Content != "" || f.Note == "" {
		t.Fatalf("max_bytes: %#v", f)
	}
	if msg := callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": partial.ID}, nil); !strings.Contains(msg, "noch nicht vollständig") {
		t.Fatalf("incomplete file: %q", msg)
	}
	if msg := callTool(t, s, "get_file", map[string]any{"id": entry.ID, "file_id": strings.Repeat("a", 32)}, nil); !strings.Contains(msg, "nicht gefunden") {
		t.Fatalf("unknown file: %q", msg)
	}
}

func TestCreateRoundTripIsByteExact(t *testing.T) {
	e := newEnv(t, nil)
	g, _ := e.store.CreateGroup("Arbeit", e.now)
	s := e.session()
	source := "\ufeff# Titel\r\n\tEinrückung  \r\n"
	var created CreateOutput
	msg := callTool(t, s, "create", map[string]any{"title": "Notiz", "content": source, "type": "markdown", "group": "arbeit", "expires": "7d"}, &created)
	if msg != "" {
		t.Fatal(msg)
	}
	if created.Path != "/entry/"+created.ID || created.Group != "Arbeit" || created.Type != "markdown" || created.Expires == nil ||
		!created.Expires.Equal(e.now.Add(7*24*time.Hour)) {
		t.Fatalf("create: %#v", created)
	}
	var got GetOutput
	callTool(t, s, "get", map[string]any{"id": created.ID}, &got)
	if got.Content != source || got.Entry.Group != "Arbeit" || got.Entry.Type != "markdown" {
		t.Fatalf("round trip: %#v", got)
	}
	stored, _ := e.store.Get(created.ID, e.now)
	if stored.GroupID != g.ID || stored.Content != source {
		t.Fatalf("stored: %#v", stored)
	}
	var second CreateOutput
	callTool(t, s, "create", map[string]any{"title": "Notiz", "content": source, "type": "markdown"}, &second)
	if second.ID == created.ID {
		t.Fatal("create must never overwrite")
	}
}

func TestCreateAndGetAtTheFourMiBDefault(t *testing.T) {
	e := newEnv(t, nil)
	s := e.session()
	content := strings.Repeat("zeile \"mit\" Anführung\n", config.DefaultMCPMaxBytes/20)[:config.DefaultMCPMaxBytes]
	var created CreateOutput
	if msg := callTool(t, s, "create", map[string]any{"content": content}, &created); msg != "" {
		t.Fatalf("4 MiB create: %s", msg)
	}
	var out GetOutput
	if msg := callTool(t, s, "get", map[string]any{"id": created.ID}, &out); msg != "" || out.Truncated || out.Content != content {
		t.Fatalf("4 MiB get: %q truncated=%v len=%d", msg, out.Truncated, len(out.Content))
	}
	if msg := callTool(t, s, "create", map[string]any{"content": content + "x"}, nil); !strings.Contains(msg, strconv.Itoa(config.DefaultMCPMaxBytes)) {
		t.Fatalf("4 MiB + 1: %q", msg)
	}
}

func TestCreateNeverExceedsWhatTheStoreKeeps(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBytes, c.MCPMaxBodyBytes = 16<<20, 17<<20 })
	if msg := callTool(t, e.session(), "create", map[string]any{"content": strings.Repeat("x", config.MaxContentSize+1)}, nil); !strings.Contains(msg, strconv.Itoa(config.MaxContentSize)) {
		t.Fatalf("content above the store limit: %q", msg)
	}
}

func TestCreateDefaultsAndValidation(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBytes = 50 })
	s := e.session()
	var out CreateOutput
	if msg := callTool(t, s, "create", map[string]any{"content": "# Überschrift\nText"}, &out); msg != "" {
		t.Fatal(msg)
	}
	if out.Type != "text" || out.Title != "Überschrift" || out.Expires != nil || out.Group != "" {
		t.Fatalf("defaults: %#v", out)
	}
	if msg := callTool(t, s, "create", map[string]any{"content": strings.Repeat("x", 50), "type": "code", "language": "go"}, &out); msg != "" {
		t.Fatalf("content exactly at the limit: %s", msg)
	}
	before := len(e.store.List("", "date", true, e.now))
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"too large":        {map[string]any{"content": strings.Repeat("x", 51)}, "größer als 50 Bytes"},
		"empty":            {map[string]any{"content": ""}, "leer"},
		"unknown group":    {map[string]any{"content": "x", "group": "Gibt es nicht"}, "Gruppe existiert nicht"},
		"bad expiry":       {map[string]any{"content": "x", "expires": "bald"}, "expires"},
		"past expiry":      {map[string]any{"content": "x", "expires": "2020-01-01T00:00:00Z"}, "Zukunft"},
		"rich type":        {map[string]any{"content": "x", "type": "rich"}, "type muss"},
		"files type":       {map[string]any{"content": "x", "type": "files"}, "type muss"},
		"language on text": {map[string]any{"content": "x", "language": "go"}, "language"},
		"long title":       {map[string]any{"content": "x", "title": strings.Repeat("t", 1025)}, "1024"},
	} {
		if msg := callTool(t, s, "create", tc.args, nil); !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if after := len(e.store.List("", "date", true, e.now)); after != before {
		t.Fatalf("rejected input created %d entries", after-before)
	}
}

func TestParseExpires(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Time{
		"30m":                       now.Add(30 * time.Minute),
		"12h":                       now.Add(12 * time.Hour),
		"7d":                        now.Add(7 * 24 * time.Hour),
		"2w":                        now.Add(14 * 24 * time.Hour),
		"2026-12-31T18:00:00+01:00": time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC),
	} {
		got, err := ParseExpires(value, now)
		if err != nil || got == nil || !got.Equal(want) {
			t.Errorf("%q: %v %v", value, got, err)
		}
	}
	if got, err := ParseExpires("", now); got != nil || err != nil {
		t.Errorf("empty means never: %v %v", got, err)
	}
	for _, value := range []string{"0d", "-1d", "7", "d", "1y", "7 d", "2026-12-14T12:00:00Z", "morgen", "99999d", "1.5h"} {
		if got, err := ParseExpires(value, now); err == nil {
			t.Errorf("%q accepted: %v", value, got)
		}
	}
}

func TestPrepareUpload(t *testing.T) {
	e := newEnv(t, nil)
	e.store.CreateGroup("Berichte", e.now)
	s := e.session()
	var out PrepareOutput
	if msg := callTool(t, s, "prepare_upload", map[string]any{"filename": "bericht.pdf", "size": 100 << 20, "group": "berichte", "title": "Q4", "expires": "30d"}, &out); msg != "" {
		t.Fatal(msg)
	}
	if !strings.HasPrefix(out.Token, "tu_") || out.Group != "Berichte" || out.MaxUploadBytes != 100<<20 || out.ChunkBytes != config.ChunkSize ||
		!out.TokenExpires.Equal(e.now.Add(30*time.Minute)) {
		t.Fatalf("ticket: %#v", out)
	}
	for _, part := range []string{"URL='https://mcp-gateway.example/upload/transfer'", "TICKET='" + out.Token + "'", "X-Upload-Ticket: $TICKET", "CF-Access-Client-Id: $MCP_GATEWAY_CF_CLIENT_ID", "CF-Access-Client-Secret: $MCP_GATEWAY_CF_CLIENT_SECRET", "$URL/init", "$URL/chunk?offset=$O", "$URL/complete", "SIZE=104857600", "CS=52428800"} {
		if !strings.Contains(out.CurlScript, part) {
			t.Errorf("curl script lacks %q:\n%s", part, out.CurlScript)
		}
	}
	if !strings.Contains(out.Instructions, "MCP_GATEWAY_CF_CLIENT_ID") || !strings.Contains(out.CurlScript, "FILE='<PFAD-ZUR-DATEI>'") || !strings.Contains(out.Instructions, "<PFAD-ZUR-DATEI>") {
		t.Fatalf("instructions: %q", out.Instructions)
	}
	if strings.Contains(out.CurlScript+out.Instructions, "transfer-cli") {
		t.Fatal("nothing but curl may be required on the device")
	}
	var withPath PrepareOutput
	callTool(t, s, "prepare_upload", map[string]any{"filename": "a.txt", "size": 3, "path": "/Users/me/it's here.txt"}, &withPath)
	if !strings.Contains(withPath.CurlScript, `FILE='/Users/me/it'\''s here.txt'`) || strings.Contains(withPath.Instructions, "ersetzen") {
		t.Fatalf("path not set in the script:\n%s", withPath.CurlScript)
	}
	if e.agent.Open() != 2 {
		t.Fatalf("expected two open tickets, got %d", e.agent.Open())
	}
	if n := len(e.store.List("", "date", true, e.now)); n != 0 {
		t.Fatalf("prepare_upload must not create entries: %d", n)
	}
}

func TestPrepareUploadErrors(t *testing.T) {
	e := newEnv(t, nil)
	s := e.session()
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"over the limit":  {map[string]any{"filename": "a", "size": 100<<20 + 1}, "Einstellungen"},
		"negative size":   {map[string]any{"filename": "a", "size": -1}, "size"},
		"path in name":    {map[string]any{"filename": "../a", "size": 1}, "filename"},
		"empty name":      {map[string]any{"filename": "", "size": 1}, "filename"},
		"unknown group":   {map[string]any{"filename": "a", "size": 1, "group": "Gibt es nicht"}, "Gruppe existiert nicht"},
		"bad expiry":      {map[string]any{"filename": "a", "size": 1, "expires": "bald"}, "expires"},
		"fractional size": {map[string]any{"filename": "a", "size": 1.5}, ""},
	} {
		msg := call2(s, "prepare_upload", tc.args)
		if msg == "" || !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if e.agent.Open() != 0 {
		t.Fatal("failed requests left tickets behind")
	}
	if err := e.agent.SetMaxUpload(1 << 20); err != nil {
		t.Fatal(err)
	}
	if msg := callTool(t, s, "prepare_upload", map[string]any{"filename": "a", "size": 2 << 20}, nil); !strings.Contains(msg, "1048576") {
		t.Fatalf("limit from settings not applied: %q", msg)
	}
	if msg := callTool(t, s, "prepare_upload", map[string]any{"filename": "a", "size": 1 << 20}, nil); msg != "" {
		t.Fatalf("size at the new limit: %s", msg)
	}
}

// call2 returns an error text for protocol errors as well as tool errors.
func call2(s *mcp.ClientSession, tool string, args map[string]any) string {
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return err.Error()
	}
	if res.IsError {
		return res.Content[0].(*mcp.TextContent).Text
	}
	return ""
}

func TestPrepareUploadNeedsGatewayUploadURL(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.AgentUploadURL = "" })
	msg := callTool(t, e.session(), "prepare_upload", map[string]any{"filename": "a", "size": 1}, nil)
	if !strings.Contains(msg, "Upload über das Gateway nicht eingerichtet") || !strings.Contains(msg, "TRANSFER_AGENT_UPLOAD_URL") {
		t.Fatalf("message: %q", msg)
	}
	if e.agent.Open() != 0 {
		t.Fatal("a ticket was issued without an upload URL")
	}
}

func TestAuditLogHasNoContents(t *testing.T) {
	e := newEnv(t, nil)
	e.store.CreateGroup("Geheime-Gruppe", e.now)
	s := e.session()
	var created CreateOutput
	callTool(t, s, "create", map[string]any{"title": "Geheimer Titel", "content": "geheimer-inhalt", "group": "Geheime-Gruppe"}, &created)
	callTool(t, s, "search", map[string]any{"query": "geheimer-suchbegriff"}, nil)
	callTool(t, s, "get", map[string]any{"id": created.ID}, nil)
	var ticket PrepareOutput
	callTool(t, s, "prepare_upload", map[string]any{"filename": "geheimer-dateiname.pdf", "size": 10}, &ticket)
	callTool(t, s, "create", map[string]any{"content": "x", "group": "Gruppe-die-es-nicht-gibt"}, nil)

	logs := e.log.String()
	for _, secret := range []string{"Geheimer Titel", "geheimer-inhalt", "geheimer-suchbegriff", "geheimer-dateiname", "Geheime-Gruppe", ticket.Token, testToken, "Gruppe-die-es-nicht-gibt"} {
		if strings.Contains(logs, secret) {
			t.Errorf("audit log contains %q", secret)
		}
	}
	var calls []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if m["msg"] == "MCP-Aufruf" {
			calls = append(calls, m)
		}
	}
	if len(calls) != 5 {
		t.Fatalf("expected 5 audit lines, got %d:\n%s", len(calls), logs)
	}
	first := calls[0]
	if first["tool"] != "create" || first["outcome"] != "ok" || first["entry"] != created.ID || first["bytes"] != float64(len("geheimer-inhalt")) {
		t.Fatalf("audit line: %v", first)
	}
	if _, ok := first["duration_ms"]; !ok {
		t.Fatalf("audit line without duration: %v", first)
	}
	if last := calls[4]; last["outcome"] != "error" || last["error_kind"] != "invalid" {
		t.Fatalf("failed call: %v", last)
	}
}

func TestUploadFile(t *testing.T) {
	e := newEnv(t, nil)
	e.store.CreateGroup("Berichte", e.now)
	s := e.session()
	text := "\ufeffzeile\r\n\tzwei  \n"
	var out UploadFileOutput
	if msg := callTool(t, s, "upload_file", map[string]any{"filename": "log.txt", "content": text, "group": "berichte", "title": "Mein Log", "expires": "2d"}, &out); msg != "" {
		t.Fatal(msg)
	}
	if out.Path != "/entry/"+out.ID || out.Group != "Berichte" || out.Size != int64(len(text)) || out.Expires == nil {
		t.Fatalf("output: %#v", out)
	}
	var got GetOutput
	callTool(t, s, "get", map[string]any{"id": out.ID}, &got)
	if got.Entry.Title != "Mein Log" || got.Entry.Type != "files" || got.Entry.Group != "Berichte" || len(got.Files) != 1 || !got.Files[0].Complete || got.Files[0].Name != "log.txt" {
		t.Fatalf("entry: %#v", got)
	}
	var file GetFileOutput
	callTool(t, s, "get_file", map[string]any{"id": out.ID, "file_id": out.FileID}, &file)
	if file.Encoding != "utf-8" || file.Content != text {
		t.Fatalf("round trip: %#v", file)
	}

	binary := []byte{0, 1, 2, 0xff, 0xfe, 0x80}
	callTool(t, s, "upload_file", map[string]any{"filename": "b.bin", "content": base64.StdEncoding.EncodeToString(binary), "encoding": "base64"}, &out)
	var bin GetFileOutput
	callTool(t, s, "get_file", map[string]any{"id": out.ID, "file_id": out.FileID}, &bin)
	if raw, _ := base64.StdEncoding.DecodeString(bin.Content); !bytes.Equal(raw, binary) || out.Group != "" {
		t.Fatalf("binary round trip: %#v", bin)
	}
	if msg := callTool(t, s, "upload_file", map[string]any{"filename": "leer.txt", "content": ""}, &out); msg != "" || out.Size != 0 {
		t.Fatalf("empty file: %q %#v", msg, out)
	}
	var found listOut
	callTool(t, s, "search", map[string]any{"type": "files", "limit": 100}, &found)
	if found.TotalMatches != 3 {
		t.Fatalf("expected 3 entries, got %d", found.TotalMatches)
	}
}

func TestUploadFileLimitsAndValidation(t *testing.T) {
	e := newEnv(t, nil)
	s := e.session()
	inline := int(config.InlineUploadLimit(config.DefaultMCPMaxBodyBytes))
	if inline < 5.5*(1<<20) || inline > 6*(1<<20) {
		t.Fatalf("inline limit for 8 MiB is %d", inline)
	}
	exact := strings.Repeat("x", inline)
	if msg := callTool(t, s, "upload_file", map[string]any{"filename": "max.txt", "content": exact}, nil); msg != "" {
		t.Fatalf("file at the inline limit: %s", msg)
	}
	// The biggest accepted base64 request must still fit the body limit (8 MiB, like the gateway).
	b64 := base64.StdEncoding.EncodeToString([]byte(exact))
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"upload_file","arguments":{"filename":"max.bin","encoding":"base64","content":"` + b64 + `"}}}`
	if len(request) >= config.DefaultMCPMaxBodyBytes {
		t.Fatalf("a maximal upload_file request is %d bytes, over the gateway limit", len(request))
	}
	if resp := rawPost(t, e.url, map[string]string{"Authorization": "Bearer " + testToken}, request); resp.StatusCode != 200 {
		t.Fatalf("maximal base64 request: HTTP %d", resp.StatusCode)
	}
	before := len(e.store.List("", "date", true, e.now))
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"text too large":   {map[string]any{"filename": "a", "content": exact + "x"}, strconv.Itoa(inline)},
		"base64 too large": {map[string]any{"filename": "a", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(exact + "xyz"))}, "größer"},
		"bad base64":       {map[string]any{"filename": "a", "encoding": "base64", "content": "***"}, "base64"},
		"bad encoding":     {map[string]any{"filename": "a", "encoding": "hex", "content": "00"}, "encoding"},
		"path in name":     {map[string]any{"filename": "../a", "content": "x"}, "filename"},
		"unknown group":    {map[string]any{"filename": "a", "content": "x", "group": "Gibt es nicht"}, "Gruppe existiert nicht"},
		"bad expiry":       {map[string]any{"filename": "a", "content": "x", "expires": "bald"}, "expires"},
	} {
		if msg := callTool(t, s, "upload_file", tc.args, nil); !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	// The limit from the web settings applies here too.
	if err := e.agent.SetMaxUpload(10); err != nil {
		t.Fatal(err)
	}
	if msg := callTool(t, s, "upload_file", map[string]any{"filename": "a", "content": "01234567890"}, nil); !strings.Contains(msg, "Einstellungen") {
		t.Fatalf("settings limit: %q", msg)
	}
	if msg := callTool(t, s, "upload_file", map[string]any{"filename": "a", "content": "0123456789"}, nil); msg != "" {
		t.Fatalf("size at the settings limit: %s", msg)
	}
	if after := len(e.store.List("", "date", true, e.now)); after != before+1 {
		t.Fatalf("rejected uploads left %d entries behind", after-before-1)
	}
}

func TestUploadFileAuditLogHasNoContentOrName(t *testing.T) {
	e := newEnv(t, nil)
	var out UploadFileOutput
	callTool(t, e.session(), "upload_file", map[string]any{"filename": "geheim-dateiname.txt", "content": "geheimer-dateiinhalt", "title": "Geheimer Dateititel"}, &out)
	logs := e.log.String()
	for _, secret := range []string{"geheim-dateiname", "geheimer-dateiinhalt", "Geheimer Dateititel", testToken} {
		if strings.Contains(logs, secret) {
			t.Errorf("audit log contains %q", secret)
		}
	}
	if !strings.Contains(logs, `"tool":"upload_file"`) || !strings.Contains(logs, out.ID) {
		t.Fatalf("audit line missing:\n%s", logs)
	}
}
