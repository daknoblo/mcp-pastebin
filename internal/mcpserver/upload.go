package mcpserver

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

// maxInitBody bounds the JSON of init; only chunks may be large.
const maxInitBody = 64 << 10

// uploadRoutes serves the upload API for agents on the internal listener. The
// mcp-gateway forwards /upload/<backend>/… here with the internal bearer token
// and the one-time ticket from the X-Upload-Ticket header. The gateway passes
// back only Content-Type, Content-Length and Retry-After, so progress is part
// of the JSON body and the chunk offset is a query parameter.
func (s *server) uploadRoutes(mux *http.ServeMux) {
	base := agent.UploadBasePath
	mux.Handle("POST "+base+"/init", s.upload(s.uploadInit))
	mux.Handle("GET "+base+"/status", s.upload(s.uploadStatus))
	mux.Handle("PUT "+base+"/chunk", s.upload(s.uploadChunk))
	mux.Handle("POST "+base+"/complete", s.upload(s.uploadComplete))
}

// upload applies the body limit of this path and requires the ticket header.
func (s *server) upload(next func(w http.ResponseWriter, r *http.Request, ticket string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, config.AgentUploadMaxBody)
		ticket := r.Header.Get(agent.TicketHeader)
		if ticket == "" {
			s.uploadFail(w, http.StatusUnauthorized, "Header "+agent.TicketHeader+" fehlt")
			return
		}
		next(w, r, ticket)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) uploadFail(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

// uploadLog records the stage and outcome only: never the ticket, file name or title.
func (s *server) uploadLog(stage string, err error, entry string, bytes int64) {
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	s.log.Info("Agenten-Upload", "stage", stage, "outcome", outcome, "entry", entry, "bytes", bytes)
}

func (s *server) uploadError(w http.ResponseWriter, ticket string, err error) {
	switch {
	case errors.Is(err, agent.ErrTicket):
		s.uploadFail(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, agent.ErrThrottled):
		w.Header().Set("Retry-After", "60")
		s.uploadFail(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, agent.ErrTooMany):
		s.uploadFail(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, store.ErrConflict):
		body := map[string]any{"error": err.Error()}
		if st, serr := s.agent.Status(ticket); serr == nil {
			body["offset"] = st.Offset
		}
		writeJSON(w, http.StatusConflict, body)
	case errors.Is(err, store.ErrNotFound):
		s.uploadFail(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrInvalid):
		s.uploadFail(w, http.StatusBadRequest, err.Error())
	default:
		s.log.Error("Agenten-Upload fehlgeschlagen", "error", err)
		s.uploadFail(w, http.StatusInternalServerError, "Speichervorgang fehlgeschlagen; Serverprotokoll von transfer prüfen")
	}
}

func (s *server) uploadInit(w http.ResponseWriter, r *http.Request, ticket string) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		s.uploadFail(w, http.StatusUnsupportedMediaType, "Content-Type application/json erforderlich")
		return
	}
	var input struct {
		Name         string `json:"name"`
		Size         int64  `json:"size"`
		LastModified int64  `json:"last_modified"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInitBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		s.uploadFail(w, http.StatusBadRequest, "Ungültige oder zu große JSON-Eingabe")
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		s.uploadFail(w, http.StatusBadRequest, "Genau ein JSON-Objekt erforderlich")
		return
	}
	st, err := s.agent.Init(ticket, input.Name, input.Size, input.LastModified)
	s.uploadLog("init", err, st.EntryID, 0)
	if err != nil {
		s.uploadError(w, ticket, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) uploadStatus(w http.ResponseWriter, _ *http.Request, ticket string) {
	st, err := s.agent.Status(ticket)
	if err != nil {
		s.uploadError(w, ticket, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) uploadChunk(w http.ResponseWriter, r *http.Request, ticket string) {
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 || r.ContentLength <= 0 || r.ContentLength > config.ChunkSize {
		s.uploadFail(w, http.StatusBadRequest, "Query offset und Content-Length (maximal 50 MiB) erforderlich")
		return
	}
	// The listener's own read and write timeouts are sized for MCP calls, not for 50 MiB.
	timeout := s.cfg.UploadTimeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Now().Add(timeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.log.Error("Upload-Zeitlimit setzen", "error", err)
		s.uploadFail(w, http.StatusInternalServerError, "Upload-Zeitlimit konnte nicht gesetzt werden")
		return
	}
	if err := rc.SetWriteDeadline(time.Now().Add(timeout + CallTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.log.Error("Upload-Zeitlimit setzen", "error", err)
		s.uploadFail(w, http.StatusInternalServerError, "Upload-Zeitlimit konnte nicht gesetzt werden")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, config.ChunkSize)
	st, err := s.agent.Chunk(ticket, offset, r.ContentLength, r.Body)
	s.uploadLog("chunk", err, st.EntryID, r.ContentLength)
	if err != nil {
		s.uploadError(w, ticket, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) uploadComplete(w http.ResponseWriter, _ *http.Request, ticket string) {
	res, err := s.agent.Complete(ticket)
	s.uploadLog("complete", err, res.EntryID, res.Size)
	if err != nil {
		s.uploadError(w, ticket, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
