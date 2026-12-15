package main

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
	"github.com/daknoblo/transfer/internal/web"
)

const (
	cfID     = "cf-id.access"
	cfSecret = "cf-secret-value-0123456789"
)

type fixture struct {
	t      *testing.T
	store  *store.Store
	agent  *agent.Service
	server *httptest.Server
	// wrap lets a test interfere with requests before the real handler runs.
	mu   sync.Mutex
	wrap func(w http.ResponseWriter, r *http.Request, next http.Handler)
	cf   []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	sleep = func(time.Duration) {}
	cfg := config.Config{MaxFileSize: config.DefaultMaxFileSize, UploadTimeout: time.Minute, UploadTokenTTL: 30 * time.Minute, MCPEnabled: true}
	s, err := store.Open(t.TempDir(), "cli test passphrase", cfg.MaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := agent.New(s, cfg, log)
	handler, err := web.New(s, cfg, log, web.WithAgent(svc))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, store: s, agent: svc}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cf = append(f.cf, r.Header.Get("CF-Access-Client-Id")+"|"+r.Header.Get("CF-Access-Client-Secret"))
		wrap := f.wrap
		f.mu.Unlock()
		if wrap != nil {
			wrap(w, r, handler)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fixture) intercept(fn func(http.ResponseWriter, *http.Request, http.Handler)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wrap = fn
}

func (f *fixture) file(name string, size int) string {
	f.t.Helper()
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*13 + 5)
	}
	path := filepath.Join(f.t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *fixture) ticket(name string, size int64, group string) string {
	f.t.Helper()
	tk, err := f.agent.Prepare(agent.PrepareInput{Filename: name, Size: size, Group: group})
	if err != nil {
		f.t.Fatal(err)
	}
	return tk.Token
}

func (f *fixture) run(env map[string]string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, func(k string) string { return env[k] }, &out, &errOut)
	return code, out.String(), errOut.String()
}

func cfEnv() map[string]string {
	return map[string]string{"TRANSFER_CF_CLIENT_ID": cfID, "TRANSFER_CF_CLIENT_SECRET": cfSecret}
}

func TestUploadSucceedsWithCloudflareHeaders(t *testing.T) {
	f := newFixture(t)
	g, _ := f.store.CreateGroup("Berichte", time.Now())
	size := int(config.ChunkSize) + 1<<20
	path := f.file("bericht.bin", size)
	token := f.ticket("bericht.bin", int64(size), "Berichte")
	code, stdout, stderr := f.run(cfEnv(), "upload", path, "--url", f.server.URL+"/", "--token", token)
	if code != exitOK || !strings.HasPrefix(stdout, "Fertig: "+f.server.URL+"/entry/") {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	for _, secret := range []string{cfID, cfSecret, token} {
		if strings.Contains(stdout+stderr, secret) {
			t.Errorf("output leaks %q", secret)
		}
	}
	if !strings.Contains(stderr, "(100 %)") || strings.Count(stderr, "Hochgeladen") != 2 {
		t.Fatalf("progress: %s", stderr)
	}
	for _, header := range f.cf {
		if header != cfID+"|"+cfSecret {
			t.Fatalf("a request lacked the Cloudflare service-token headers: %q", header)
		}
	}
	entries := f.store.List("", "date", true, time.Now())
	if len(entries) != 1 || entries[0].GroupID != g.ID || entries[0].Pending || len(entries[0].Files) != 1 || !entries[0].Files[0].Complete {
		t.Fatalf("entries: %#v", entries)
	}
	var stored bytes.Buffer
	if err := f.store.StreamFile(&stored, entries[0].ID, entries[0].Files[0].ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(path)
	if !bytes.Equal(stored.Bytes(), want) {
		t.Fatal("stored content differs")
	}
}

func TestUploadWithoutCloudflareCredentialsSendsNoHeaders(t *testing.T) {
	f := newFixture(t)
	path := f.file("a.txt", 10)
	code, _, stderr := f.run(map[string]string{"TRANSFER_URL": f.server.URL, "TRANSFER_UPLOAD_TOKEN": f.ticket("a.txt", 10, "")}, "upload", path)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, header := range f.cf {
		if header != "|" {
			t.Fatalf("unexpected header values %q", header)
		}
	}
}

func TestNameOverrideAndEmptyFile(t *testing.T) {
	f := newFixture(t)
	path := f.file("lokal-anders.txt", 0)
	token := f.ticket("ticket-name.txt", 0, "")
	if code, _, stderr := f.run(nil, "upload", path, "--url", f.server.URL, "--token", token); code != exitRejected {
		t.Fatalf("a different name must be refused: exit %d %s", code, stderr)
	}
	if code, _, stderr := f.run(nil, "upload", "--name", "ticket-name.txt", path, "--url", f.server.URL, "--token", token); code != exitOK {
		t.Fatalf("empty file with --name: exit %d %s", code, stderr)
	}
}

func TestExitCodes(t *testing.T) {
	f := newFixture(t)
	path := f.file("a.txt", 10)
	good := f.ticket("a.txt", 10, "")
	url := f.server.URL
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
		want int
	}{
		"no arguments":     {nil, nil, exitUsage},
		"unknown command":  {nil, []string{"hochladen"}, exitUsage},
		"missing url":      {nil, []string{"upload", path, "--token", good}, exitUsage},
		"missing token":    {nil, []string{"upload", path, "--url", url}, exitUsage},
		"missing file arg": {nil, []string{"upload", "--url", url, "--token", good}, exitUsage},
		"two files":        {nil, []string{"upload", path, path, "--url", url, "--token", good}, exitUsage},
		"unknown flag":     {nil, []string{"upload", path, "--url", url, "--token", good, "--force"}, exitUsage},
		"url with secrets": {nil, []string{"upload", path, "--url", "https://user:pw@example.org", "--token", good}, exitUsage},
		"url without http": {nil, []string{"upload", path, "--url", "ftp://example.org", "--token", good}, exitUsage},
		"half cf creds":    {map[string]string{"TRANSFER_CF_CLIENT_ID": "x"}, []string{"upload", path, "--url", url, "--token", good}, exitUsage},
		"missing file":     {nil, []string{"upload", filepath.Join(t.TempDir(), "gibt-es-nicht"), "--url", url, "--token", good}, exitFile},
		"directory":        {nil, []string{"upload", t.TempDir(), "--url", url, "--token", good}, exitFile},
		"wrong ticket":     {nil, []string{"upload", path, "--url", url, "--token", "tu_falsch"}, exitRejected},
	} {
		code, stdout, stderr := f.run(tc.env, tc.args...)
		if code != tc.want {
			t.Errorf("%s: exit %d, want %d\n%s%s", name, code, tc.want, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, good) || strings.Contains(stdout+stderr, "tu_falsch") {
			t.Errorf("%s: output contains a ticket", name)
		}
	}
	if f.agent.Open() != 1 {
		t.Fatal("failed runs consumed the ticket")
	}
	if code, _, stderr := f.run(nil, "upload", path, "--url", url, "--token", good); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if code, _, _ := f.run(nil, "upload", path, "--url", url, "--token", good); code != exitRejected {
		t.Fatalf("ticket reuse: exit %d", code)
	}
}

func TestFileSizeMustMatchTicket(t *testing.T) {
	f := newFixture(t)
	path := f.file("a.txt", 10)
	token := f.ticket("a.txt", 11, "")
	code, _, stderr := f.run(nil, "upload", path, "--url", f.server.URL, "--token", token)
	if code != exitRejected || !strings.Contains(stderr, "weichen") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestCloudflareRefusalIsReportedWithoutSecrets(t *testing.T) {
	f := newFixture(t)
	path := f.file("a.txt", 10)
	token := f.ticket("a.txt", 10, "")
	for name, wrap := range map[string]func(http.ResponseWriter, *http.Request, http.Handler){
		"redirect to login": func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
			http.Redirect(w, r, "https://team.cloudflareaccess.com/login", http.StatusFound)
		},
		"forbidden page": func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<html>Forbidden</html>")
		},
	} {
		f.intercept(wrap)
		code, stdout, stderr := f.run(cfEnv(), "upload", path, "--url", f.server.URL, "--token", token)
		if code != exitNetwork || !strings.Contains(stderr, "Cloudflare Access") {
			t.Errorf("%s: exit %d: %s", name, code, stderr)
		}
		for _, secret := range []string{cfID, cfSecret, token} {
			if strings.Contains(stdout+stderr, secret) {
				t.Errorf("%s: output leaks %q", name, secret)
			}
		}
	}
}

func TestUnreachableServer(t *testing.T) {
	f := newFixture(t)
	path := f.file("a.txt", 10)
	url := f.server.URL
	f.server.Close()
	code, _, stderr := f.run(cfEnv(), "upload", path, "--url", url, "--token", "tu_x")
	if code != exitNetwork || strings.Count(stderr, "Wiederhole") != maxAttempts-1 || strings.Contains(stderr, cfSecret) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestChunkSurvivesLostResponseAndGatewayErrors(t *testing.T) {
	f := newFixture(t)
	size := int(config.ChunkSize) + 1<<20
	path := f.file("a.bin", size)
	token := f.ticket("a.bin", int64(size), "")
	var chunks atomic.Int32
	f.intercept(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method != http.MethodPut {
			next.ServeHTTP(w, r)
			return
		}
		switch chunks.Add(1) {
		case 1:
			http.Error(w, "bad gateway", http.StatusBadGateway)
		case 2:
			// The server stores the chunk but the response never arrives.
			next.ServeHTTP(httptest.NewRecorder(), r)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		default:
			next.ServeHTTP(w, r)
		}
	})
	code, stdout, stderr := f.run(nil, "upload", path, "--url", f.server.URL, "--token", token)
	if code != exitOK {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	if n := chunks.Load(); n != 3 {
		t.Fatalf("the stored chunk must not be sent again; %d PUT requests", n)
	}
	entries := f.store.List("", "date", true, time.Now())
	if len(entries) != 1 || entries[0].Size() != int64(size) || !entries[0].Files[0].Complete {
		t.Fatalf("entries: %#v", entries)
	}
}

func TestRerunResumesAnInterruptedUpload(t *testing.T) {
	f := newFixture(t)
	size := int(config.ChunkSize) + 1<<20
	path := f.file("a.bin", size)
	token := f.ticket("a.bin", int64(size), "")
	var puts atomic.Int32
	f.intercept(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if r.Method == http.MethodPut && puts.Add(1) > 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		next.ServeHTTP(w, r)
	})
	code, _, stderr := f.run(nil, "upload", path, "--url", f.server.URL, "--token", token)
	if code != exitNetwork {
		t.Fatalf("interrupted run: exit %d %s", code, stderr)
	}
	f.intercept(nil)
	code, stdout, stderr := f.run(nil, "upload", path, "--url", f.server.URL, "--token", token)
	if code != exitOK || !strings.Contains(stderr, "Setze bei 50.0 MiB fort") || !strings.HasPrefix(stdout, "Fertig:") {
		t.Fatalf("rerun: exit %d\n%s\n%s", code, stdout, stderr)
	}
	if entries := f.store.List("", "date", true, time.Now()); len(entries) != 1 {
		t.Fatalf("a rerun must not create a second entry: %d", len(entries))
	}
}

func TestVersionAndHelp(t *testing.T) {
	f := newFixture(t)
	if code, out, _ := f.run(nil, "version"); code != exitOK || !strings.HasPrefix(out, "transfer-cli ") {
		t.Fatalf("version: %d %q", code, out)
	}
	if code, out, _ := f.run(nil, "help"); code != exitOK || !strings.Contains(out, "TRANSFER_CF_CLIENT_ID") {
		t.Fatalf("help: %d %q", code, out)
	}
}
