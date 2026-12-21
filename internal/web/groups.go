package web

import (
	"net/http"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/store"
)

func (s *Server) groupList() map[string]any {
	groups, ungrouped, total := s.store.Groups(time.Now())
	return map[string]any{"groups": groups, "ungrouped": ungrouped, "total": total}
}

func (s *Server) listGroups(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.groupList())
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	g, err := s.store.CreateGroup(input.Name, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 201, g)
}

func (s *Server) renameGroup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	g, err := s.store.RenameGroup(r.PathValue("id"), input.Name)
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	moved, err := s.store.DeleteGroup(r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"moved": moved})
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	var input struct {
		GroupID string `json:"group_id"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	n, err := s.store.MoveEntries([]string{r.PathValue("id")}, input.GroupID, time.Now())
	if err == nil && n == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	s.get(w, r)
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs     []string `json:"ids"`
		GroupID string   `json:"group_id"`
	}
	if !s.decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 1000 {
		s.fail(w, r, 400, "Zwischen 1 und 1000 Einträge auswählen", nil)
		return
	}
	n, err := s.store.MoveEntries(input.IDs, input.GroupID, time.Now())
	if err != nil {
		s.storeError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"moved": n})
}
