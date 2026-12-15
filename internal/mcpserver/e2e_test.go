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
	"github.com/daknoblo/transfer/internal/web"
)

const (
	cfID     = "cf-id-1234.access"
	cfSecret = "cf-secret-0123456789abcdef"
)

// accessRecorder stands in for Cloudflare Access: it records which requests
// carried the service-token headers.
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
// read, create, then prepare_upload and the upload with transfer-cli and with
// the curl fallback, ending with an entry in the requested group.
func TestAgentFlowEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds transfer-cli and uploads 51 MiB twice")
	}
	for _, tool := range []string{"go", "sh", "curl", "dd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	cli := filepath.Join(t.TempDir(), "transfer-cli")
	if out, err := exec.Command("go", "build", "-o", cli, "github.com/daknoblo/transfer/cmd/transfer-cli").CombinedOutput(); err != nil {
		t.Fatalf("building transfer-cli: %v\n%s", err, out)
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
	webHandler, err := web.New(s, cfg, log, web.WithAgent(svc))
	if err != nil {
		t.Fatal(err)
	}
	access := &accessRecorder{next: webHandler}
	public := httptest.NewServer(access)
	t.Cleanup(public.Close)
	cfg.PublicURL = public.URL

	e := &env{t: t, store: s, agent: svc, cfg: cfg, log: logs, now: time.Now()}
	e.handler = New(Options{Store: s, Agent: svc, Config: cfg, Log: log})
	internal := httptest.NewServer(e.handler)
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
	env := append(os.Environ(), "TRANSFER_CF_CLIENT_ID="+cfID, "TRANSFER_CF_CLIENT_SECRET="+cfSecret)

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
		if msg := callTool(t, session, "prepare_upload", map[string]any{"filename": name, "size": size, "group": "Berichte", "title": "Titel " + name}, &out); msg != "" {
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

	t.Run("transfer-cli", func(t *testing.T) {
		out := run(strings.Replace(prepare("per-cli.bin").Command, "transfer-cli", cli, 1))
		if !strings.Contains(out, "Fertig: "+public.URL+"/entry/") || strings.Contains(out, cfSecret) || strings.Contains(out, "tu_") {
			t.Fatalf("output: %s", out)
		}
		check(t, "per-cli.bin", "Titel per-cli.bin")
	})
	t.Run("curl fallback", func(t *testing.T) {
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
		partial := script[:strings.Index(script, "O=0")] + "O=0\nOFF=0\ndd if=\"$FILE\" bs=1048576 skip=0 count=50 2>/dev/null | up -X PUT -H 'Expect:' -H \"Upload-Offset: 0\" --data-binary @- \"$URL/api/agent/uploads/chunk\" >/dev/null\n"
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
	for _, secret := range []string{cfSecret, cfID, "Titel per-cli", "per-curl.bin", "lokal.bin"} {
		if strings.Contains(all, secret) {
			t.Errorf("server log contains %q", secret)
		}
	}
}
