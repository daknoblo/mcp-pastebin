package mcpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
)

// gatewayProxy mimics the mcp-gateway route /upload/transfer/…: it forwards
// only the method, path, query, body, Content-Type, Content-Length and the
// ticket, adds the internal bearer token, and passes back only Content-Type,
// Content-Length and Retry-After.
func gatewayProxy(backend, bearerToken string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/upload/transfer/")
		if !ok || strings.Contains(rest, "..") {
			http.NotFound(w, r)
			return
		}
		target := backend + agent.UploadBasePath + "/" + rest
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		req.ContentLength = r.ContentLength
		for _, h := range []string{"Content-Type", agent.TicketHeader} {
			if v := r.Header.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		for _, h := range []string{"Content-Type", "Content-Length", "Retry-After"} {
			if v := res.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	})
}

type uploadReq struct {
	method, path string
	bearer       string
	ticket       string
	host         string
	body         []byte
	declared     int64
	json         bool
}

func (e *env) upload(u uploadReq) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(u.method, agent.UploadBasePath+u.path, bytes.NewReader(u.body))
	r.ContentLength = int64(len(u.body))
	if u.declared != 0 {
		r.ContentLength = u.declared
	}
	r.Host = "transfer:8102"
	if u.host != "" {
		r.Host = u.host
	}
	if u.bearer != "" {
		r.Header.Set("Authorization", "Bearer "+u.bearer)
	}
	if u.ticket != "" {
		r.Header.Set(agent.TicketHeader, u.ticket)
	}
	if u.json {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w
}

func (e *env) uploadInit(ticket, name string, size int64) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]any{"name": name, "size": size})
	return e.upload(uploadReq{method: "POST", path: "/init", bearer: testToken, ticket: ticket, body: b, json: true})
}

func (e *env) uploadChunk(ticket string, offset int64, data []byte, declared int64) *httptest.ResponseRecorder {
	return e.upload(uploadReq{method: "PUT", path: "/chunk?offset=" + strconv.FormatInt(offset, 10), bearer: testToken, ticket: ticket, body: data, declared: declared})
}

func (e *env) uploadGet(path, ticket string) *httptest.ResponseRecorder {
	return e.upload(uploadReq{method: map[bool]string{true: "POST", false: "GET"}[path == "/complete"], path: path, bearer: testToken, ticket: ticket})
}

func (e *env) newTicket(name string, size int64, group string) string {
	e.t.Helper()
	tk, err := e.agent.Prepare(agent.PrepareInput{Filename: name, Size: size, Group: group})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk.Token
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

func chunkData(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*31) + seed
	}
	return b
}

func TestUploadAPIRequiresBearerAndTicket(t *testing.T) {
	e := newEnv(t, nil)
	good := e.newTicket("a", 1, "")
	paths := map[string]string{"/init": "POST", "/status": "GET", "/chunk?offset=0": "PUT", "/complete": "POST"}
	for path, method := range paths {
		for name, u := range map[string]uploadReq{
			"no bearer":        {ticket: good},
			"wrong bearer":     {bearer: testToken + "x", ticket: good},
			"no ticket":        {bearer: testToken},
			"wrong ticket":     {bearer: testToken, ticket: "tu_falsch"},
			"ticket as bearer": {bearer: good, ticket: good},
		} {
			u.method, u.path, u.body, u.json = method, path, []byte(`{"name":"a","size":1}`), true
			if w := e.upload(u); w.Code != 401 {
				t.Errorf("%s %s (%s): %d", method, path, name, w.Code)
			}
		}
	}
	if len(e.store.List("", "date", true, e.now)) != 0 {
		t.Fatal("rejected requests created entries")
	}
}

func TestUploadAPIChecksTheHost(t *testing.T) {
	e := newEnv(t, nil)
	good := e.newTicket("a", 1, "")
	b := []byte(`{"name":"a","size":1}`)
	if w := e.upload(uploadReq{method: "POST", path: "/init", bearer: testToken, ticket: good, body: b, json: true, host: "evil.example"}); w.Code != 403 {
		t.Fatalf("unexpected host: %d", w.Code)
	}
	if w := e.upload(uploadReq{method: "POST", path: "/init", bearer: testToken, ticket: good, body: b, json: true}); w.Code != 200 {
		t.Fatalf("gateway host: %d %s", w.Code, w.Body)
	}
}

func TestUploadAPIThrottlesWrongTickets(t *testing.T) {
	e := newEnv(t, nil)
	good := e.newTicket("a", 1, "")
	var last *httptest.ResponseRecorder
	for i := 0; i < 12; i++ {
		last = e.uploadGet("/status", "tu_falsch")
	}
	if last.Code != 429 || last.Header().Get("Retry-After") == "" {
		t.Fatalf("not throttled: %d", last.Code)
	}
	if w := e.uploadInit(good, "a", 1); w.Code != 429 {
		t.Fatalf("valid ticket during throttle: %d", w.Code)
	}
}

func TestUploadAPIValidatesInitAndChunkHeaders(t *testing.T) {
	e := newEnv(t, nil)
	ticket := e.newTicket("a.bin", 10, "")
	if w := e.uploadInit(ticket, "b.bin", 10); w.Code != 400 {
		t.Fatalf("other name: %d", w.Code)
	}
	if w := e.uploadInit(ticket, "a.bin", 11); w.Code != 400 {
		t.Fatalf("other size: %d", w.Code)
	}
	if w := e.upload(uploadReq{method: "POST", path: "/init", bearer: testToken, ticket: ticket, body: []byte(`{"name":"a.bin","size":10}`)}); w.Code != 415 {
		t.Fatalf("init without JSON content type: %d", w.Code)
	}
	decodeState(t, e.uploadInit(ticket, "a.bin", 10))
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no offset": e.upload(uploadReq{method: "PUT", path: "/chunk", bearer: testToken, ticket: ticket, body: []byte("x")}),
		"offset in header": func() *httptest.ResponseRecorder {
			r := httptest.NewRequest("PUT", agent.UploadBasePath+"/chunk", strings.NewReader("x"))
			r.Host = "transfer:8102"
			r.Header.Set("Authorization", "Bearer "+testToken)
			r.Header.Set(agent.TicketHeader, ticket)
			r.Header.Set("Upload-Offset", "0")
			w := httptest.NewRecorder()
			e.handler.ServeHTTP(w, r)
			return w
		}(),
		"negative offset": e.uploadChunk(ticket, -1, []byte("x"), 0),
		"empty":           e.uploadChunk(ticket, 0, nil, 0),
		"above 50 MiB":    e.uploadChunk(ticket, 0, []byte("x"), config.ChunkSize+1),
	} {
		if w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestUploadAPIResumesAfterAbort(t *testing.T) {
	e := newEnv(t, nil)
	g, err := e.store.CreateGroup("Berichte", e.now)
	if err != nil {
		t.Fatal(err)
	}
	size := config.ChunkSize + 3<<20
	data := append(chunkData(int(config.ChunkSize), 1), chunkData(3<<20, 2)...)
	ticket := e.newTicket("bericht.bin", size, "Berichte")
	st := decodeState(t, e.uploadInit(ticket, "bericht.bin", size))
	if st.Offset != 0 || st.Size != size || st.ChunkSize != config.ChunkSize {
		t.Fatalf("init state: %#v", st)
	}
	// Progress is in the body: the gateway drops response headers other than Content-Type.
	w := e.uploadChunk(ticket, 0, data[:config.ChunkSize], 0)
	if next := decodeState(t, w); next.Offset != config.ChunkSize || w.Header().Get("Upload-Offset") != "" {
		t.Fatalf("first chunk: %#v headers %v", next, w.Header())
	}
	// The connection breaks during the second chunk: fewer bytes arrive than announced.
	if w := e.uploadChunk(ticket, config.ChunkSize, data[config.ChunkSize:config.ChunkSize+1<<20], 3<<20); w.Code != 400 {
		t.Fatalf("aborted chunk: %d %s", w.Code, w.Body)
	}
	status := decodeState(t, e.uploadGet("/status", ticket))
	if status.Offset != config.ChunkSize || status.Complete {
		t.Fatalf("status after abort: %#v", status)
	}
	if w := e.uploadChunk(ticket, 0, data[:config.ChunkSize], 0); w.Code != 409 || !strings.Contains(w.Body.String(), `"offset":`+strconv.FormatInt(config.ChunkSize, 10)) {
		t.Fatalf("stale offset must answer 409 with the current offset: %d %s", w.Code, w.Body)
	}
	if w := e.uploadGet("/complete", ticket); w.Code != 409 {
		t.Fatalf("complete with missing bytes: %d", w.Code)
	}
	if again := decodeState(t, e.uploadInit(ticket, "bericht.bin", size)); again.Offset != config.ChunkSize || again.EntryID != st.EntryID {
		t.Fatalf("resume via init: %#v", again)
	}
	if w := e.uploadChunk(ticket, config.ChunkSize, data[config.ChunkSize:], 0); w.Code != 200 {
		t.Fatalf("resumed chunk: %d %s", w.Code, w.Body)
	}
	w = e.uploadGet("/complete", ticket)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/entry/"+st.EntryID) {
		t.Fatalf("complete: %d %s", w.Code, w.Body)
	}
	if w := e.uploadGet("/status", ticket); w.Code != 401 {
		t.Fatalf("ticket must be consumed: %d", w.Code)
	}
	if w := e.uploadChunk(ticket, 0, []byte("x"), 0); w.Code != 401 {
		t.Fatalf("chunk with a consumed ticket: %d", w.Code)
	}
	entry, err := e.store.Get(st.EntryID, e.now)
	if err != nil || entry.GroupID != g.ID || entry.Title != "bericht.bin" || entry.Pending || len(entry.Files) != 1 || !entry.Files[0].Complete {
		t.Fatalf("entry: %#v %v", entry, err)
	}
	var out bytes.Buffer
	if err := e.store.StreamFile(&out, entry.ID, entry.Files[0].ID, e.now); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("stored content differs (%d bytes): %v", out.Len(), err)
	}
}

func TestUploadAPILeavesMCPBodyLimitAlone(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.MCPMaxBodyBytes = 1 << 20 })
	ticket := e.newTicket("a.bin", 2<<20, "")
	decodeState(t, e.uploadInit(ticket, "a.bin", 2<<20))
	if w := e.uploadChunk(ticket, 0, chunkData(2<<20, 3), 0); w.Code != 200 {
		t.Fatalf("2 MiB chunk with a 1 MiB MCP limit: %d %s", w.Code, w.Body)
	}
}

func TestUploadAPILogsNeverShowTicketsOrNames(t *testing.T) {
	e := newEnv(t, nil)
	if _, err := e.store.CreateGroup("Geheime-Gruppe", e.now); err != nil {
		t.Fatal(err)
	}
	ticket := e.newTicket("geheimer-name.pdf", 4, "Geheime-Gruppe")
	st := decodeState(t, e.uploadInit(ticket, "geheimer-name.pdf", 4))
	e.uploadChunk(ticket, 0, []byte("abcd"), 0)
	e.uploadGet("/complete", ticket)
	e.uploadGet("/status", "tu_falsches-ticket")
	logs := e.log.String()
	for _, secret := range []string{ticket, "tu_falsches-ticket", "geheimer-name", "Geheime-Gruppe", testToken} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains %q:\n%s", secret, logs)
		}
	}
	if !strings.Contains(logs, st.EntryID) || !strings.Contains(logs, `"stage":"complete"`) {
		t.Fatalf("audit lines missing:\n%s", logs)
	}
}

func TestUploadAPILimitFollowsSettings(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.agent.SetMaxUpload(1 << 20); err != nil {
		t.Fatal(err)
	}
	ticket := e.newTicket("a", 1<<20, "")
	if err := e.agent.SetMaxUpload(1 << 10); err != nil {
		t.Fatal(err)
	}
	if w := e.uploadInit(ticket, "a", 1<<20); w.Code != 400 {
		t.Fatalf("lowered limit ignored: %d", w.Code)
	}
}

func TestGatewayProxyKeepsOnlyAllowedHeaders(t *testing.T) {
	e := newEnv(t, nil)
	srv := httptest.NewServer(e.handler)
	t.Cleanup(srv.Close)
	proxy := httptest.NewServer(gatewayProxy(srv.URL, testToken))
	t.Cleanup(proxy.Close)
	ticket := e.newTicket("a.txt", 3, "")
	do := func(method, path, body string, headers map[string]string) *http.Response {
		req, err := http.NewRequest(method, proxy.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	res := do("POST", "/upload/transfer/init", `{"name":"a.txt","size":3}`, map[string]string{"Content-Type": "application/json", agent.TicketHeader: ticket, "Authorization": "Bearer falsch"})
	if res.StatusCode != 200 || res.Header.Get("Content-Type") == "" {
		t.Fatalf("init through the proxy: %d", res.StatusCode)
	}
	res = do("PUT", "/upload/transfer/chunk?offset=0", "abc", map[string]string{agent.TicketHeader: ticket, "Upload-Offset": "0"})
	var st agent.State
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil || res.StatusCode != 200 || st.Offset != 3 {
		t.Fatalf("chunk through the proxy: %d %#v %v", res.StatusCode, st, err)
	}
	if res = do("POST", "/upload/transfer/complete", "", map[string]string{agent.TicketHeader: ticket}); res.StatusCode != 200 {
		t.Fatalf("complete through the proxy: %d", res.StatusCode)
	}
}
