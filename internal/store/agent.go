package store

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// GroupByName finds a group by its name, ignoring case.
func (s *Store) GroupByName(name string) (Group, bool) {
	name = strings.Join(strings.Fields(name), " ")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.groups {
		if strings.EqualFold(g.Name, name) {
			return g, true
		}
	}
	return Group{}, false
}

// GroupExists reports whether id names an existing group.
func (s *Store) GroupExists(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.groups[id]
	return ok
}

// CreatePending creates a "files" entry with one empty file in a single
// persisted step. The entry stays Pending until CompleteAgentFile.
func (s *Store) CreatePending(e Entry, f File, now time.Time) (Entry, File, error) {
	if err := s.validFile(f); err != nil {
		return Entry{}, File{}, err
	}
	if len(e.Title) > 1024 || !utf8.ValidString(e.Title) {
		return Entry{}, File{}, fmt.Errorf("%w: Titel ist zu lang oder kein UTF-8", ErrInvalid)
	}
	if e.Expires != nil && !e.Expires.After(now) {
		return Entry{}, File{}, fmt.Errorf("%w: Ablaufdatum muss in der Zukunft liegen", ErrInvalid)
	}
	entryID, err := NewID()
	if err != nil {
		return Entry{}, File{}, err
	}
	fileID, err := NewID()
	if err != nil {
		return Entry{}, File{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[e.GroupID]; !ok && e.GroupID != "" {
		return Entry{}, File{}, fmt.Errorf("%w: Gruppe existiert nicht", ErrInvalid)
	}
	f = File{ID: fileID, Name: f.Name, Size: f.Size, LastModified: f.LastModified, Updated: now.UTC()}
	e.ID, e.Type, e.Created, e.Files, e.Pending, e.Deleted = entryID, "files", now.UTC(), []File{f}, true, false
	if err := os.Mkdir(s.fileDir(fileID), 0o700); err != nil {
		return Entry{}, File{}, err
	}
	if err := s.persist(e); err != nil {
		_ = os.RemoveAll(s.fileDir(fileID))
		return Entry{}, File{}, err
	}
	return clone(e), f, nil
}

// CompleteAgentFile completes the file and clears the entry's Pending mark.
func (s *Store) CompleteAgentFile(entryID, fileID string, now time.Time) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return File{}, err
	}
	f := e.Files[i]
	if f.Offset != f.Size {
		return File{}, fmt.Errorf("%w: Datei ist noch nicht vollständig hochgeladen", ErrConflict)
	}
	f.Complete, f.Updated = true, now.UTC()
	e.Files[i] = f
	e.Pending = false
	if err := s.persist(e); err != nil {
		return File{}, err
	}
	return f, nil
}

// SweepPending deletes Pending entries whose ID is not in keep and reports
// how many were removed.
func (s *Store) SweepPending(keep map[string]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, entry := range s.entries {
		if !entry.Pending || entry.Deleted || keep[entry.ID] {
			continue
		}
		e := clone(entry)
		e.Deleted = true
		if err := s.persist(e); err != nil {
			return n, err
		}
		if err := s.remove(e); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// DeletePending removes one entry that is still Pending, e.g. after a failed
// upload. Completed entries are never touched.
func (s *Store) DeletePending(entryID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[entryID]
	if !ok || !entry.Pending {
		return nil
	}
	e := clone(entry)
	e.Deleted = true
	if err := s.persist(e); err != nil {
		return err
	}
	return s.remove(e)
}
