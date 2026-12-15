package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/daknoblo/transfer/internal/agent"
	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

// agentRoutes serves the upload API for agents. It is only mounted when MCP is
// enabled, because tickets can only be issued through MCP. Everything lives
// under agent.UploadBasePath so a dedicated host can expose just this prefix.
func (s *Server) agentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+agent.UploadBasePath+"/init", s.agentInit)
	mux.HandleFunc("GET "+agent.UploadBasePath+"/status", s.agentStatus)
	mux.HandleFunc("PUT "+agent.UploadBasePath+"/chunk", s.agentChunk)
	mux.HandleFunc("POST "+agent.UploadBasePath+"/complete", s.agentComplete)
}

// agentLog records the stage and outcome only: never the ticket, file name or title.
func (s *Server) agentLog(stage string, err error, entry string, bytes int64) {
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	s.log.Info("Agenten-Upload", "stage", stage, "outcome", outcome, "entry", entry, "bytes", bytes)
}

func (s *Server) agentError(w http.ResponseWriter, r *http.Request, token string, err error) {
	switch {
	case errors.Is(err, agent.ErrTicket):
		s.fail(w, r, http.StatusUnauthorized, err.Error(), nil)
	case errors.Is(err, agent.ErrThrottled):
		w.Header().Set("Retry-After", "60")
		s.fail(w, r, http.StatusTooManyRequests, err.Error(), nil)
	case errors.Is(err, agent.ErrTooMany):
		s.fail(w, r, http.StatusTooManyRequests, err.Error(), nil)
	case errors.Is(err, store.ErrConflict):
		body := map[string]any{"error": err.Error()}
		if st, serr := s.agent.Status(token); serr == nil {
			body["offset"] = st.Offset
		}
		writeJSON(w, http.StatusConflict, body)
	default:
		s.storeError(w, r, err)
	}
}

func (s *Server) agentInit(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get(agent.TokenHeader)
	var input struct {
		Name         string `json:"name"`
		Size         int64  `json:"size"`
		LastModified int64  `json:"last_modified"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	st, err := s.agent.Init(token, input.Name, input.Size, input.LastModified)
	s.agentLog("init", err, st.EntryID, 0)
	if err != nil {
		s.agentError(w, r, token, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) agentStatus(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get(agent.TokenHeader)
	st, err := s.agent.Status(token)
	if err != nil {
		s.agentError(w, r, token, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) agentChunk(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get(agent.TokenHeader)
	offset, done, ok := s.beginChunk(w, r)
	if !ok {
		return
	}
	defer done()
	st, err := s.agent.Chunk(token, offset, r.ContentLength, r.Body)
	s.agentLog("chunk", err, st.EntryID, r.ContentLength)
	if err != nil {
		s.agentError(w, r, token, err)
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(st.Offset, 10))
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) agentComplete(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get(agent.TokenHeader)
	res, err := s.agent.Complete(token)
	s.agentLog("complete", err, res.EntryID, res.Size)
	if err != nil {
		s.agentError(w, r, token, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type agentSettingsView struct {
	MaxUpload        int64 `json:"max_upload"`
	DefaultMaxUpload int64 `json:"default_max_upload"`
	Limit            int64 `json:"limit"`
	ChunkSize        int64 `json:"chunk_size"`
	MCPEnabled       bool  `json:"mcp_enabled"`
	PublicURLSet     bool  `json:"public_url_set"`
}

func (s *Server) agentSettingsView() (agentSettingsView, error) {
	n, err := s.agent.MaxUpload()
	return agentSettingsView{
		MaxUpload: n, DefaultMaxUpload: s.agent.DefaultMaxUpload(), Limit: s.agent.Limit(), ChunkSize: config.ChunkSize,
		MCPEnabled: s.config.MCPEnabled, PublicURLSet: s.config.PublicURL != "",
	}, err
}

func (s *Server) getAgentSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.agentSettingsView()
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) putAgentSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		MaxUpload int64 `json:"max_upload"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	if err := s.agent.SetMaxUpload(input.MaxUpload); err != nil {
		s.storeError(w, r, err)
		return
	}
	s.log.Info("Agenten-Upload-Limit geändert", "max_upload", input.MaxUpload)
	s.getAgentSettings(w, r)
}
