package web

import (
	"net/http"

	"github.com/daknoblo/transfer/internal/config"
)

type agentSettingsView struct {
	MaxUpload        int64 `json:"max_upload"`
	DefaultMaxUpload int64 `json:"default_max_upload"`
	Limit            int64 `json:"limit"`
	ChunkSize        int64 `json:"chunk_size"`
	MCPEnabled       bool  `json:"mcp_enabled"`
	UploadURLSet     bool  `json:"upload_url_set"`
}

func (s *Server) agentSettingsView() (agentSettingsView, error) {
	n, err := s.agent.MaxUpload()
	return agentSettingsView{
		MaxUpload: n, DefaultMaxUpload: s.agent.DefaultMaxUpload(), Limit: s.agent.Limit(), ChunkSize: config.ChunkSize,
		MCPEnabled: s.config.MCPEnabled, UploadURLSet: s.config.AgentUploadURL != "",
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
