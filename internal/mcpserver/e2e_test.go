package mcpserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

const (
	cfID     = "cf-id-1234.access"
	cfSecret = "cf-secret-0123456789abcdef"
)

// accessRecorder stands in for Cloudflare Access in front of the gateway: it
// records which requests carried the service-token headers.
type accessRecorder struct {
	next http.Handler
	mu   sync.Mutex
	seen int
	bad  int
}

func (a *accessRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.seen++
	if r.Header.Get("CF-Access-Client-Id") != cfID || r.Header.Get("CF-Access-Client-Secret") != cfSecret {
		a.bad++
	}
	a.mu.Unlock()
	a.next.ServeHTTP(w, r)
}

// TestAgentFlowEndToEnd runs what an agent does through the gateway: search,
// read, create, upload a small file directly, then prepare_upload and run the
// curl script, ending with an entry in the requested group.
func TestAgentFlowEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("uploads 51 MiB twice")
	}
	for _, tool := range []string{"sh", "curl", "dd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	cfg := baseConfig()
	cfg.UploadTimeout = time.Minute
	s, err := store.Open(t.TempDir(), "e2e passphrase", cfg.MaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	logs := &lockedBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	svc := agent.New(s, cfg, log)
	internal := httptest.NewUnstartedServer(nil)
	access := &accessRecorder{next: gatewayProxy("http://"+internal.Listener.Addr().String(), cfg.MCPToken)}
	public := httptest.NewServer(access)
	t.Cleanup(public.Close)
	cfg.AgentUploadURL = public.URL + "/upload/transfer"

	e := &env{t: t, store: s, agent: svc, cfg: cfg, log: logs, now: time.Now()}
	e.handler = New(Options{Store: s, Agent: svc, Config: cfg, Log: log})
	internal.Config.Handler = e.handler
	internal.Start()
	t.Cleanup(internal.Close)
	e.url = internal.URL + "/mcp"
	session := e.session()

	if _, err := s.CreateGroup("Berichte", time.Now()); err != nil {
		t.Fatal(err)
	}
	var created CreateOutput
	if msg := callTool(t, session, "create", map[string]any{"title": "Übergabe", "content": "Schritt 1\r\n\tSchritt 2", "group": "Berichte"}, &created); msg != "" {
		t.Fatal(msg)
	}
	var found listOut
	callTool(t, session, "search", map[string]any{"query": "übergabe", "group": "Berichte"}, &found)
	if len(found.Entries) != 1 || found.Entries[0].ID != created.ID {
		t.Fatalf("search after create: %#v", found)
	}

	var small UploadFileOutput
	if msg := callTool(t, session, "upload_file", map[string]any{"filename": "klein.txt", "content": "klein", "group": "Berichte"}, &small); msg != "" {
		t.Fatal(msg)
	}
	callTool(t, session, "search", map[string]any{"query": "klein.txt", "group": "Berichte"}, &found)
	if len(found.Entries) != 1 || found.Entries[0].ID != small.ID {
		t.Fatalf("small upload not found in the group: %#v", found)
	}

	size := int(config.ChunkSize) + 1<<20
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "lokal.bin")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "MCP_GATEWAY_CF_CLIENT_ID="+cfID, "MCP_GATEWAY_CF_CLIENT_SECRET="+cfSecret)

	check := func(t *testing.T, name, title string) {
		t.Helper()
		var list listOut
		callTool(t, session, "search", map[string]any{"query": name, "group": "Berichte", "type": "files"}, &list)
		if len(list.Entries) != 1 || list.Entries[0].Title != title || list.Entries[0].FileCount != 1 || list.Entries[0].Size != int64(size) {
			t.Fatalf("entry in the group after upload: %#v", list)
		}
		var got GetOutput
		callTool(t, session, "get", map[string]any{"id": list.Entries[0].ID}, &got)
		if len(got.Files) != 1 || !got.Files[0].Complete || got.Files[0].Name != name {
			t.Fatalf("file list: %#v", got.Files)
		}
		var stored bytes.Buffer
		if err := s.StreamFile(&stored, got.Entry.ID, got.Files[0].ID, time.Now()); err != nil || !bytes.Equal(stored.Bytes(), data) {
			t.Fatalf("stored file differs: %v", err)
		}
	}
	prepare := func(name string) PrepareOutput {
		var out PrepareOutput
		if msg := callTool(t, session, "prepare_upload", map[string]any{"filename": name, "size": size, "group": "Berichte", "title": "Titel " + name, "path": file}, &out); msg != "" {
			t.Fatal(msg)
		}
		return out
	}
	run := func(script string) string {
		cmd := exec.Command("sh", "-c", strings.ReplaceAll(script, "<PFAD-ZUR-DATEI>", file))
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}

	t.Run("curl script with path", func(t *testing.T) {
		out := run(prepare("per-curl.bin").CurlScript)
		if !strings.Contains(out, `"path":"/entry/`) || strings.Contains(out, cfSecret) {
			t.Fatalf("output: %s", out)
		}
		check(t, "per-curl.bin", "Titel per-curl.bin")
	})
	t.Run("curl fallback resumes", func(t *testing.T) {
		out := prepare("fortgesetzt.bin")
		script := strings.ReplaceAll(out.CurlScript, "<PFAD-ZUR-DATEI>", file)
		// First half of the work: the init call and the first chunk only.
		partial := script[:strings.Index(script, "O=0")] + "O=0\nOFF=0\ndd if=\"$FILE\" bs=1048576 skip=0 count=50 2>/dev/null | up -X PUT -H 'Expect:' --data-binary @- \"$URL/chunk?offset=0\" >/dev/null\n"
		cmd := exec.Command("sh", "-c", partial)
		cmd.Env = env
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		st, err := svc.Status(out.Token)
		if err != nil || st.Offset != config.ChunkSize {
			t.Fatalf("after the interrupted run: %#v %v", st, err)
		}
		cmd = exec.Command("sh", "-c", script)
		cmd.Env = env
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		check(t, "fortgesetzt.bin", "Titel fortgesetzt.bin")
	})

	access.mu.Lock()
	defer access.mu.Unlock()
	if access.seen == 0 || access.bad != 0 {
		t.Fatalf("%d of %d upload requests lacked the Cloudflare service-token headers", access.bad, access.seen)
	}
	all := logs.String()
	for _, secret := range []string{cfSecret, cfID, "per-curl.bin", "lokal.bin"} {
		if strings.Contains(all, secret) {
			t.Errorf("server log contains %q", secret)
		}
	}
}
