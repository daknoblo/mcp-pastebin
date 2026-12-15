package web

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/ai"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/detect"
	"github.com/daknoblo/transfer/internal/foundry"
	"github.com/daknoblo/transfer/internal/render"
	"github.com/daknoblo/transfer/internal/store"
	"github.com/daknoblo/transfer/internal/version"
)

//go:embed static
var assets embed.FS

type Server struct {
	store    *store.Store
	config   config.Config
	renderer *render.Renderer
	log      *slog.Logger
	index    *template.Template
	ai       *ai.Client
	agent    *agent.Service

	// foundry is set in Foundry mode (AZURE_RESOURCE_ID); foundryErr explains an unusable setup.
	foundry    *foundry.Client
	foundryErr error
	foundryOpt []foundry.Option
}

// Option customizes New.
type Option func(*Server)

// WithAgent shares the agent upload service with the MCP server, which issues
// the tickets this server redeems.
func WithAgent(a *agent.Service) Option { return func(s *Server) { s.agent = a } }

// WithFoundryOptions passes options (test endpoints) to the Foundry client.
func WithFoundryOptions(opts ...foundry.Option) Option {
	return func(s *Server) { s.foundryOpt = opts }
}

func New(s *store.Store, cfg config.Config, log *slog.Logger, opts ...Option) (http.Handler, error) {
	index, err := template.ParseFS(assets, "static/index.html")
	if err != nil {
		return nil, err
	}
	srv := &Server{store: s, config: cfg, renderer: render.New(), log: log, index: index, ai: ai.NewClient()}
	for _, opt := range opts {
		opt(srv)
	}
	if srv.config.AzureResourceID != "" {
		srv.foundry, srv.foundryErr = foundry.New(foundry.Identity{
			ResourceID: cfg.AzureResourceID, TenantID: cfg.AzureTenantID, ClientID: cfg.AzureClientID,
			ClientSecret: cfg.AzureClientSecret, EndpointOverride: cfg.AzureEndpoint,
		}, srv.foundryOpt...)
		if srv.foundryErr != nil {
			log.Warn("Foundry-Modus nicht nutzbar; KI-Titel fallen auf die lokale Ableitung zurück", "error", srv.foundryErr)
		}
	}
	srv.config.AzureClientSecret = ""
	if srv.agent == nil {
		srv.agent = agent.New(s, cfg, log)
	}
	mux := http.NewServeMux()
	static, err := fs.Sub(assets, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/config", srv.settings)
	mux.HandleFunc("GET /api/entries", srv.list)
	mux.HandleFunc("POST /api/entries", srv.create)
	mux.HandleFunc("POST /api/entries/delete", srv.delete)
	mux.HandleFunc("POST /api/entries/move", srv.move)
	mux.HandleFunc("GET /api/entries/{id}", srv.get)
	mux.HandleFunc("PATCH /api/entries/{id}", srv.update)
	mux.HandleFunc("PUT /api/entries/{id}", srv.replace)
	mux.HandleFunc("DELETE /api/entries/{id}", srv.deleteOne)
	mux.HandleFunc("POST /api/entries/{id}/files", srv.addFile)
	mux.HandleFunc("PUT /api/entries/{id}/files/{file}", srv.upload)
	mux.HandleFunc("POST /api/entries/{id}/files/{file}/complete", srv.complete)
	mux.HandleFunc("DELETE /api/entries/{id}/files/{file}", srv.removeFile)
	mux.HandleFunc("GET /api/entries/{id}/files/{file}/download", srv.downloadFile)
	mux.HandleFunc("GET /api/groups", srv.listGroups)
	mux.HandleFunc("POST /api/groups", srv.createGroup)
	mux.HandleFunc("PATCH /api/groups/{id}", srv.renameGroup)
	mux.HandleFunc("DELETE /api/groups/{id}", srv.deleteGroup)
	mux.HandleFunc("GET /api/settings/ai", srv.getAI)
	mux.HandleFunc("PUT /api/settings/ai", srv.putAI)
	mux.HandleFunc("POST /api/settings/ai/test", srv.testAI)
	mux.HandleFunc("POST /api/settings/ai/deployments", srv.refreshDeployments)
	mux.HandleFunc("GET /api/settings/agent", srv.getAgentSettings)
	mux.HandleFunc("PUT /api/settings/agent", srv.putAgentSettings)
	if cfg.MCPEnabled {
		srv.agentRoutes(mux)
	}
	mux.HandleFunc("POST /api/title", srv.title)
	mux.HandleFunc("GET /raw/{id}", srv.raw)
	mux.HandleFunc("GET /download/{id}", srv.download)
	mux.HandleFunc("GET /{$}", srv.page)
	mux.HandleFunc("GET /entry/{id}", srv.page)
	mux.HandleFunc("GET /einstellungen", srv.page)
	return srv.middleware(mux), nil
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			origin := r.Header.Get("Origin")
			validOrigin := true
			if origin != "" {
				u, err := url.Parse(origin)
				validOrigin = err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == r.Host
			}
			if !validOrigin || r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("X-Transfer-Request") != "1" {
				s.fail(w, r, http.StatusForbidden, "Anfrage wegen fehlendem Same-Origin-Schutz abgelehnt", nil)
				return
			}
		}
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" && !strings.HasPrefix(r.URL.Path, "/static/") {
			// Cloudflare's header is used only for diagnostics, never authorization.
			ip := r.Header.Get("CF-Connecting-IP")
			if net.ParseIP(ip) == nil {
				ip, _, _ = net.SplitHostPort(r.RemoteAddr)
			}
			s.log.Info("HTTP", "method", r.Method, "path", r.URL.Path, "client_ip", ip, "duration", time.Since(start))
		}
	})
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if id := r.PathValue("id"); id != "" && !store.ValidID(id) {
		http.NotFound(w, r)
		return
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		s.fail(w, r, 500, "Oberfläche konnte nicht geladen werden", err)
		return
	}
	nonce := base64.RawStdEncoding.EncodeToString(b)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// CodeMirror adds nonce-bearing style elements and uses style attributes for
	// cursor/scroll geometry. Scripts remain external and same-origin only.
	w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; script-src 'self'; style-src 'self' 'nonce-%s'; style-src-attr 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'", nonce))
	if err := s.index.Execute(w, struct{ Nonce, Version string }{nonce, version.Display()}); err != nil {
		s.log.Error("Oberfläche schreiben", "error", err)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("JSON-Antwort schreiben", "error", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, code int, message string, err error) {
	if err != nil {
		s.log.Error(message, "path", r.URL.Path, "error", err)
	}
	writeJSON(w, code, map[string]string{"error": message})
}

func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.fail(w, r, 404, err.Error(), nil)
	case errors.Is(err, store.ErrConflict):
		s.fail(w, r, 409, err.Error(), nil)
	case errors.Is(err, store.ErrInvalid):
		s.fail(w, r, 400, err.Error(), nil)
	default:
		s.fail(w, r, 500, "Speichervorgang fehlgeschlagen; Serverprotokoll prüfen", err)
	}
}

func (s *Server) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		s.fail(w, r, 415, "Content-Type application/json erforderlich", nil)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6*config.MaxContentSize+8192)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		s.fail(w, r, 400, "Ungültige oder zu große JSON-Eingabe", nil)
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		s.fail(w, r, 400, "Genau ein JSON-Objekt erforderlich", nil)
		return false
	}
	return true
}

func (s *Server) settings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"max_file_size": s.config.MaxFileSize,
		"chunk_size":    config.ChunkSize,
		"max_content":   config.MaxContentSize,
		"version":       version.Version,
		"version_label": version.Display(),
	})
}

type summary struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Type    string       `json:"type"`
	GroupID string       `json:"group_id"`
	Created time.Time    `json:"created"`
	Expires *time.Time   `json:"expires,omitempty"`
	Size    int64        `json:"size"`
	Files   []store.File `json:"files"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q.Get("q")) > 1024 {
		s.fail(w, r, 400, "Suchbegriff ist zu lang", nil)
		return
	}
	group := q.Get("group")
	if group != store.GroupAll && group != store.GroupNone && !store.ValidID(group) {
		s.fail(w, r, 400, "Ungültige Gruppe", nil)
		return
	}
	now := time.Now()
	entries := s.store.ListGroup(group, q.Get("q"), q.Get("sort"), q.Get("order") != "asc", now)
	out := make([]summary, 0, len(entries))
	for _, e := range entries {
		out = append(out, summary{e.ID, e.Title, e.Type, e.GroupID, e.Created, e.Expires, e.Size(), e.Files})
	}
	groups, ungrouped, total := s.store.Groups(now)
	used, err := s.store.DiskUsage()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"entries": out, "disk_usage": used, "groups": groups, "ungrouped": ungrouped, "total": total})
}

type entryInput struct {
	Title    string     `json:"title"`
	Type     string     `json:"type"`
	Content  string     `json:"content"`
	Language string     `json:"language"`
	GroupID  string     `json:"group_id"`
	Expires  *time.Time `json:"expires"`
}

// entry validates the shared create/replace input and resolves the format
// "auto" (only the server fallback: the browser normally sends the format it
// showed as detected). Blank content means an entry that only carries files.
func (s *Server) entry(w http.ResponseWriter, r *http.Request) (store.Entry, bool) {
	var input entryInput
	if !s.decode(w, r, &input) {
		return store.Entry{}, false
	}
	if len(input.Content) > config.MaxContentSize {
		s.fail(w, r, 413, "Textinhalt darf maximal 10 MiB groß sein", nil)
		return store.Entry{}, false
	}
	if input.Type == "auto" {
		input.Type, input.Language = "files", ""
		if strings.TrimSpace(input.Content) != "" {
			found := detect.Detect(input.Content)
			input.Type = found.Format
			if found.Format == detect.Code && (input.Language == "" || input.Language == "auto") {
				input.Language = found.Language
			}
		}
	}
	if input.Type == "rich" {
		input.Content = s.renderer.Sanitize(input.Content)
	}
	return store.Entry{Title: input.Title, Type: input.Type, Content: input.Content, Language: input.Language, GroupID: input.GroupID, Expires: input.Expires}, true
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	in, ok := s.entry(w, r)
	if !ok {
		return
	}
	e, err := s.store.Create(in, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 201, e)
}

// replace overwrites an existing entry (web edit form); files are managed by the file endpoints.
func (s *Server) replace(w http.ResponseWriter, r *http.Request) {
	in, ok := s.entry(w, r)
	if !ok {
		return
	}
	e, err := s.store.Update(r.PathValue("id"), in, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, e)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.Get(r.PathValue("id"), time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	html, err := s.renderer.HTML(e.Type, e.Language, e.Content)
	if err != nil {
		s.fail(w, r, 500, "Darstellung konnte nicht erzeugt werden", err)
		return
	}
	writeJSON(w, 200, struct {
		store.Entry
		HTML string `json:"html"`
	}{e, html})
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs []string `json:"ids"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1000 {
		s.fail(w, r, 400, "Zwischen 1 und 1000 Einträge auswählen", nil)
		return
	}
	if err := s.store.Delete(input.IDs); err != nil {
		s.storeError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) deleteOne(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Delete([]string{r.PathValue("id")}); err != nil {
		s.storeError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) addFile(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name         string `json:"name"`
		Size         int64  `json:"size"`
		LastModified int64  `json:"last_modified"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	f, err := s.store.AddFile(r.PathValue("id"), store.File{Name: input.Name, Size: input.Size, LastModified: input.LastModified}, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 201, f)
}

// beginChunk validates the chunk headers, applies the upload read deadline and
// caps the body. done must be deferred by the caller.
func (s *Server) beginChunk(w http.ResponseWriter, r *http.Request) (offset int64, done func(), ok bool) {
	offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || offset < 0 || r.ContentLength <= 0 || r.ContentLength > config.ChunkSize {
		s.fail(w, r, 400, "Upload-Offset und Content-Length (maximal 50 MiB) erforderlich", nil)
		return 0, nil, false
	}
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Now().Add(s.config.UploadTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.fail(w, r, 500, "Upload-Zeitlimit konnte nicht gesetzt werden", err)
		return 0, nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, config.ChunkSize)
	return offset, func() {
		if err := rc.SetReadDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.log.Error("Upload-Zeitlimit zurücksetzen", "error", err)
		}
	}, true
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	offset, done, ok := s.beginChunk(w, r)
	if !ok {
		return
	}
	defer done()
	f, err := s.store.Upload(r.PathValue("id"), r.PathValue("file"), offset, r.ContentLength, r.Body, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(f.Offset, 10))
	writeJSON(w, 200, f)
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request) {
	f, err := s.store.Complete(r.PathValue("id"), r.PathValue("file"), time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, f)
}

func (s *Server) removeFile(w http.ResponseWriter, r *http.Request) {
	if err := s.store.RemoveFile(r.PathValue("id"), r.PathValue("file"), time.Now()); err != nil {
		s.storeError(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) raw(w http.ResponseWriter, r *http.Request) {
	s.content(w, r, false)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	s.content(w, r, true)
}

func (s *Server) content(w http.ResponseWriter, r *http.Request, attachment bool) {
	e, err := s.store.Get(r.PathValue("id"), time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(e.Content)))
	if attachment {
		ext := render.Extension(e.Type, e.Language, e.Content)
		name := e.Title
		if name == "" {
			name = "eintrag"
		}
		name = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 || r == '/' || r == '\\' {
				return '_'
			}
			return r
		}, name)
		if !strings.HasSuffix(strings.ToLower(name), ext) {
			name += ext
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	if _, err := io.WriteString(w, e.Content); err != nil {
		s.log.Error("Textdownload schreiben", "error", err)
	}
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.Get(r.PathValue("id"), time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	for _, f := range e.Files {
		if f.ID == r.PathValue("file") && f.Complete {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
			w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
			w.Header().Set("Accept-Ranges", "none")
			if err := s.store.StreamFile(w, e.ID, f.ID, time.Now()); err != nil {
				s.log.Error("Dateidownload abgebrochen", "entry", e.ID, "file", f.ID, "error", err)
				// Do not turn a corrupt or truncated stream into a successful response.
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
	s.fail(w, r, 404, "Vollständig hochgeladene Datei nicht gefunden", nil)
}
