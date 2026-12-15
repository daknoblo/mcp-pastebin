// Command transfer-cli uploads a file to transfer with the one-time ticket
// that the MCP tool prepare_upload issues. It uses only the standard library
// and can be installed with
//
//	go install github.com/daknoblo/transfer/cmd/transfer-cli@latest
//
// The upload goes through the public host in 50 MiB chunks and resumes after
// interruptions. Cloudflare Access service-token credentials come from the
// environment (TRANSFER_CF_CLIENT_ID, TRANSFER_CF_CLIENT_SECRET) and are never
// printed.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// Exit codes.
const (
	exitOK       = 0
	exitInternal = 1 // unexpected failure
	exitUsage    = 2 // wrong arguments
	exitFile     = 3 // local file missing, unreadable or not a regular file
	exitRejected = 4 // transfer refused: ticket invalid or expired, name or size differ, limit exceeded
	exitNetwork  = 5 // network error, or Cloudflare Access or a proxy refused
)

const (
	apiPath       = "/api/agent/uploads"
	maxAttempts   = 5
	chunkTimeout  = 20 * time.Minute
	smallTimeout  = 2 * time.Minute
	maxErrorBytes = 64 << 10
)

const usage = `Verwendung:
  transfer-cli upload <datei> --url <https://host> --token <ticket> [--name <dateiname>]
  transfer-cli version

Lädt eine Datei mit dem Einmal-Ticket aus dem MCP-Tool prepare_upload hoch
(50-MiB-Chunks, setzt nach Abbruch fort: denselben Befehl erneut ausführen).

Optionen für upload:
  --url      Öffentliche URL von transfer (oder Umgebung TRANSFER_URL)
  --token    Upload-Ticket (oder Umgebung TRANSFER_UPLOAD_TOKEN)
  --name     Dateiname laut Ticket, falls er vom Namen der lokalen Datei abweicht

Umgebung für Cloudflare Access (Service-Token, wird nie ausgegeben):
  TRANSFER_CF_CLIENT_ID, TRANSFER_CF_CLIENT_SECRET

Exit-Codes: 0 ok, 1 unerwarteter Fehler, 2 Aufruf, 3 lokale Datei,
4 vom Server abgelehnt (Ticket, Name, Größe, Limit), 5 Netzwerk oder Zugang.
`

// sleep is replaced in tests.
var sleep = time.Sleep

type exitError struct {
	code    int
	message string
}

func (e *exitError) Error() string { return e.message }

func fail(code int, format string, args ...any) *exitError {
	return &exitError{code, fmt.Sprintf(format, args...)}
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "transfer-cli", buildVersion())
		return exitOK
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "upload":
		err := upload(args[1:], getenv, stdout, stderr)
		var ee *exitError
		switch {
		case err == nil:
			return exitOK
		case errors.As(err, &ee):
			fmt.Fprintln(stderr, "Fehler:", ee.message)
			return ee.code
		default:
			fmt.Fprintln(stderr, "Fehler:", err)
			return exitInternal
		}
	default:
		fmt.Fprintf(stderr, "Unbekannter Befehl %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}

type options struct {
	path, name, base, token string
}

func parseOptions(args []string, getenv func(string) string) (options, error) {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rawURL := fs.String("url", getenv("TRANSFER_URL"), "")
	token := fs.String("token", getenv("TRANSFER_UPLOAD_TOKEN"), "")
	name := fs.String("name", "", "")
	var paths []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return options{}, fail(exitUsage, "%v (transfer-cli help zeigt die Optionen)", strings.TrimPrefix(err.Error(), "flag provided but not defined: "))
		}
		if fs.NArg() == 0 {
			break
		}
		paths = append(paths, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(paths) != 1 {
		return options{}, fail(exitUsage, "genau eine Datei angeben (transfer-cli help zeigt die Verwendung)")
	}
	if *rawURL == "" || *token == "" {
		return options{}, fail(exitUsage, "--url und --token sind erforderlich (oder TRANSFER_URL und TRANSFER_UPLOAD_TOKEN)")
	}
	u, err := url.Parse(*rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return options{}, fail(exitUsage, "--url muss eine absolute http(s)-URL ohne Zugangsdaten sein")
	}
	o := options{path: paths[0], name: *name, base: strings.TrimRight(u.String(), "/"), token: *token}
	if o.name == "" {
		o.name = filepath.Base(o.path)
	}
	return o, nil
}

type uploader struct {
	options
	http     *http.Client
	cfID     string
	cfSecret string
	stderr   io.Writer
}

type state struct {
	EntryID   string `json:"entry_id"`
	Offset    int64  `json:"offset"`
	Size      int64  `json:"size"`
	ChunkSize int64  `json:"chunk_size"`
}

type result struct {
	EntryID string `json:"entry_id"`
	Path    string `json:"path"`
}

func upload(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	o, err := parseOptions(args, getenv)
	if err != nil {
		return err
	}
	f, err := os.Open(o.path)
	if err != nil {
		return fail(exitFile, "Datei nicht lesbar: %v", unwrapPathError(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fail(exitFile, "Datei nicht lesbar: %v", unwrapPathError(err))
	}
	if !info.Mode().IsRegular() {
		return fail(exitFile, "%s ist keine normale Datei", o.path)
	}
	u := &uploader{options: o, cfID: getenv("TRANSFER_CF_CLIENT_ID"), cfSecret: getenv("TRANSFER_CF_CLIENT_SECRET"), stderr: stderr,
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if (u.cfID == "") != (u.cfSecret == "") {
		return fail(exitUsage, "TRANSFER_CF_CLIENT_ID und TRANSFER_CF_CLIENT_SECRET müssen beide oder keine gesetzt sein")
	}
	size := info.Size()
	fmt.Fprintf(stderr, "Starte Upload (%s) …\n", formatBytes(size))
	st, err := u.init(size, info.ModTime().UnixMilli())
	if err != nil {
		return err
	}
	if st.ChunkSize <= 0 {
		return fail(exitInternal, "Server lieferte keine Chunk-Größe")
	}
	for st.Offset < size {
		n := min(st.ChunkSize, size-st.Offset)
		next, err := u.chunk(f, st.Offset, n)
		if err != nil {
			return err
		}
		st.Offset = next
		fmt.Fprintf(stderr, "Hochgeladen %s von %s (%d %%)\n", formatBytes(st.Offset), formatBytes(size), st.Offset*100/max(size, 1))
	}
	res, err := u.complete()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Fertig: %s%s\n", o.base, res.Path)
	return nil
}

func unwrapPathError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func formatBytes(n int64) string {
	const mib = 1 << 20
	if n < 1024 {
		return fmt.Sprintf("%d Bytes", n)
	}
	if n < mib {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/mib)
}

// response is a finished API call. Cloudflare Access and proxies answer with
// redirects or HTML, our API always with JSON.
type response struct {
	status int
	body   []byte
	header http.Header
}

func (r response) isAPI() bool {
	t, _, _ := mime.ParseMediaType(r.header.Get("Content-Type"))
	return t == "application/json"
}

func (r response) message() string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(r.body, &e) == nil && e.Error != "" {
		return e.Error
	}
	return "HTTP " + strconv.Itoa(r.status)
}

func (u *uploader) request(ctx context.Context, method, path string, body io.Reader, length int64, headers map[string]string) (response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.base+apiPath+path, body)
	if err != nil {
		return response{}, err
	}
	if body != nil {
		req.ContentLength = length
	}
	req.Header.Set("X-Transfer-Request", "1")
	req.Header.Set("X-Transfer-Upload-Token", u.token)
	if u.cfID != "" {
		req.Header.Set("CF-Access-Client-Id", u.cfID)
		req.Header.Set("CF-Access-Client-Secret", u.cfSecret)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := u.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return response{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	return response{resp.StatusCode, b, resp.Header}, err
}

// classify turns a response that is not a success into an error; transient
// marks failures worth retrying.
func (u *uploader) classify(r response) (err *exitError, transient bool) {
	switch {
	case r.status >= 200 && r.status < 300:
		return nil, false
	case !r.isAPI() && (r.status == 401 || r.status == 403 || (r.status >= 300 && r.status < 400)):
		return fail(exitNetwork, "Cloudflare Access hat die Anfrage abgelehnt (HTTP %d); TRANSFER_CF_CLIENT_ID und TRANSFER_CF_CLIENT_SECRET und die Access-Richtlinie prüfen", r.status), false
	case r.status == 429 || r.status == 502 || r.status == 503 || r.status == 504:
		return fail(exitNetwork, "Server vorübergehend nicht erreichbar (HTTP %d)", r.status), true
	case r.isAPI() && r.status >= 400 && r.status < 500:
		return fail(exitRejected, "%s", r.message()), false
	}
	return fail(exitInternal, "unerwartete Antwort des Servers (HTTP %d)", r.status), false
}

// retry runs call up to maxAttempts times for network errors and transient
// HTTP failures. onRetry runs before each new attempt, e.g. to re-sync.
func (u *uploader) retry(call func() (response, error), onRetry func() error) (response, error) {
	var last error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			wait := time.Duration(attempt*attempt) * 500 * time.Millisecond
			fmt.Fprintf(u.stderr, "Wiederhole in %s (Versuch %d von %d) …\n", wait, attempt, maxAttempts)
			sleep(wait)
			if onRetry != nil {
				if err := onRetry(); err != nil {
					return response{}, err
				}
			}
		}
		r, err := call()
		if err != nil {
			last = fail(exitNetwork, "Netzwerkfehler: %v", err)
			continue
		}
		cerr, transient := u.classify(r)
		if cerr == nil {
			return r, nil
		}
		if !transient {
			return r, cerr
		}
		last = cerr
	}
	return response{}, last
}

func (u *uploader) call(method, path string, payload any, timeout time.Duration) (response, error) {
	var body []byte
	headers := map[string]string{}
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			return response{}, err
		}
		headers["Content-Type"] = "application/json"
	}
	return u.retry(func() (response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if body == nil {
			return u.request(ctx, method, path, nil, 0, headers)
		}
		return u.request(ctx, method, path, bytes.NewReader(body), int64(len(body)), headers)
	}, nil)
}

func (u *uploader) init(size, modified int64) (state, error) {
	r, err := u.call(http.MethodPost, "/init", map[string]any{"name": u.name, "size": size, "last_modified": modified}, smallTimeout)
	if err != nil {
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(r.body, &st); err != nil {
		return state{}, fail(exitInternal, "ungültige Antwort von init")
	}
	if st.Offset > 0 {
		fmt.Fprintf(u.stderr, "Setze bei %s fort.\n", formatBytes(st.Offset))
	}
	return st, nil
}

func (u *uploader) status() (state, error) {
	r, err := u.call(http.MethodGet, "/status", nil, smallTimeout)
	if err != nil {
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(r.body, &st); err != nil {
		return state{}, fail(exitInternal, "ungültige Antwort von status")
	}
	return st, nil
}

// chunk uploads n bytes at offset and returns the new server offset. After a
// failure it asks the server where to continue, so a request that was
// interrupted but still reached the server is not sent twice.
func (u *uploader) chunk(f *os.File, offset, n int64) (int64, error) {
	var last error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			wait := time.Duration(attempt*attempt) * 500 * time.Millisecond
			fmt.Fprintf(u.stderr, "Wiederhole in %s (Versuch %d von %d) …\n", wait, attempt, maxAttempts)
			sleep(wait)
			st, err := u.status()
			if err != nil {
				return 0, err
			}
			switch st.Offset {
			case offset + n:
				return st.Offset, nil
			case offset:
			default:
				return 0, fail(exitRejected, "Die Position auf dem Server (%d) weicht ab; denselben Befehl erneut ausführen, er setzt fort", st.Offset)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), chunkTimeout)
		r, err := u.request(ctx, http.MethodPut, "/chunk", io.NewSectionReader(f, offset, n), n,
			map[string]string{"Upload-Offset": strconv.FormatInt(offset, 10), "Content-Type": "application/octet-stream"})
		cancel()
		if err != nil {
			last = fail(exitNetwork, "Netzwerkfehler: %v", err)
			continue
		}
		if r.status == http.StatusConflict {
			last = fail(exitRejected, "%s", r.message())
			continue
		}
		cerr, transient := u.classify(r)
		if cerr != nil {
			if !transient {
				return 0, cerr
			}
			last = cerr
			continue
		}
		var st state
		if json.Unmarshal(r.body, &st) != nil || st.Offset != offset+n {
			return 0, fail(exitInternal, "Server bestätigte den Chunk nicht")
		}
		return st.Offset, nil
	}
	return 0, last
}

func (u *uploader) complete() (result, error) {
	r, err := u.call(http.MethodPost, "/complete", nil, smallTimeout)
	if err != nil {
		return result{}, err
	}
	var res result
	if err := json.Unmarshal(r.body, &res); err != nil || res.Path == "" {
		return result{}, fail(exitInternal, "ungültige Antwort von complete")
	}
	return res, nil
}
