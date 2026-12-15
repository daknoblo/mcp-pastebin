package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// GroupAll selects every entry; GroupNone selects entries without a group.
	GroupAll  = ""
	GroupNone = "none"

	MaxGroups    = 100
	MaxGroupName = 60
)

type Group struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

type GroupInfo struct {
	Group
	Count int `json:"count"`
}

func inGroup(e Entry, group string) bool {
	switch group {
	case GroupAll:
		return true
	case GroupNone:
		return e.GroupID == ""
	default:
		return e.GroupID == group
	}
}

func groupContext(id string) string { return "group:" + id }

func (s *Store) loadGroups() error {
	rows, err := s.db.Query(`SELECT id, payload FROM groups`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return err
		}
		if !ValidID(id) {
			return errors.New("ungültige Gruppen-ID in Datenbank")
		}
		b, err := s.vault.Open(payload, groupContext(id))
		if err != nil {
			return fmt.Errorf("Gruppe %s entschlüsseln: %w", id, err)
		}
		var g Group
		if err := json.Unmarshal(b, &g); err != nil || g.ID != id {
			return errors.New("Gruppen-Metadaten stimmen nicht überein")
		}
		s.groups[id] = g
	}
	return rows.Err()
}

func cleanGroupName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxGroupName || !utf8.ValidString(name) ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("%w: Gruppenname muss 1 bis %d Zeichen lang sein", ErrInvalid, MaxGroupName)
	}
	return name, nil
}

func (s *Store) groupNameTaken(name, except string) bool {
	for id, g := range s.groups {
		if id != except && strings.EqualFold(g.Name, name) {
			return true
		}
	}
	return false
}

func (s *Store) saveGroup(g Group) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	payload, err := s.vault.Seal(b, groupContext(g.ID))
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO groups(id,payload) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload`, g.ID, payload); err != nil {
		return err
	}
	s.groups[g.ID] = g
	return nil
}

func (s *Store) CreateGroup(name string, now time.Time) (Group, error) {
	name, err := cleanGroupName(name)
	if err != nil {
		return Group{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.groups) >= MaxGroups {
		return Group{}, fmt.Errorf("%w: maximal %d Gruppen", ErrInvalid, MaxGroups)
	}
	if s.groupNameTaken(name, "") {
		return Group{}, fmt.Errorf("%w: Eine Gruppe mit diesem Namen existiert bereits", ErrInvalid)
	}
	id, err := NewID()
	if err != nil {
		return Group{}, err
	}
	g := Group{ID: id, Name: name, Created: now.UTC()}
	if err := s.saveGroup(g); err != nil {
		return Group{}, err
	}
	return g, nil
}

func (s *Store) RenameGroup(id, name string) (Group, error) {
	name, err := cleanGroupName(name)
	if err != nil {
		return Group{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[id]
	if !ok {
		return Group{}, ErrNotFound
	}
	if s.groupNameTaken(name, id) {
		return Group{}, fmt.Errorf("%w: Eine Gruppe mit diesem Namen existiert bereits", ErrInvalid)
	}
	g.Name = name
	if err := s.saveGroup(g); err != nil {
		return Group{}, err
	}
	return g, nil
}

// DeleteGroup never deletes entries: members move to "Ohne Gruppe" in the same
// transaction that removes the group. It returns how many entries moved.
func (s *Store) DeleteGroup(id string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[id]; !ok {
		return 0, ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var moved []Entry
	for _, e := range s.entries {
		if e.GroupID == id && !e.Deleted {
			e = clone(e)
			e.GroupID = ""
			if err := s.write(tx, e); err != nil {
				return 0, err
			}
			moved = append(moved, e)
		}
	}
	if _, err := tx.Exec(`DELETE FROM groups WHERE id=?`, id); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, e := range moved {
		s.entries[e.ID] = e
	}
	delete(s.groups, id)
	return len(moved), nil
}

// MoveEntries assigns live entries to a group ("" = Ohne Gruppe) atomically
// and returns how many were changed. Unknown or expired IDs are skipped.
func (s *Store) MoveEntries(ids []string, group string, now time.Time) (int, error) {
	for _, id := range ids {
		if !ValidID(id) {
			return 0, fmt.Errorf("%w: ungültige ID", ErrInvalid)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[group]; !ok && group != "" {
		return 0, fmt.Errorf("%w: Gruppe existiert nicht", ErrInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var changed []Entry
	seen := map[string]bool{}
	for _, id := range ids {
		e, ok := s.entries[id]
		if !ok || !alive(e, now) || seen[id] {
			continue
		}
		seen[id] = true
		e = clone(e)
		e.GroupID = group
		if err := s.write(tx, e); err != nil {
			return 0, err
		}
		changed = append(changed, e)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, e := range changed {
		s.entries[e.ID] = e
	}
	return len(changed), nil
}

// Groups lists groups sorted by name with live entry counts, plus the number of
// live entries without a group and the live total.
func (s *Store) Groups(now time.Time) (groups []GroupInfo, ungrouped, total int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]int{}
	for _, e := range s.entries {
		if !alive(e, now) {
			continue
		}
		total++
		if e.GroupID == "" {
			ungrouped++
		} else {
			counts[e.GroupID]++
		}
	}
	groups = make([]GroupInfo, 0, len(s.groups))
	for id, g := range s.groups {
		groups = append(groups, GroupInfo{g, counts[id]})
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := strings.ToLower(groups[i].Name), strings.ToLower(groups[j].Name)
		if a != b {
			return a < b
		}
		return groups[i].ID < groups[j].ID
	})
	return groups, ungrouped, total
}

// Setting returns a decrypted application setting; ok is false if unset.
func (s *Store) Setting(name string) (value []byte, ok bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var payload []byte
	err = s.db.QueryRow(`SELECT payload FROM settings WHERE name=?`, name).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	value, err = s.vault.Open(payload, "setting:"+name)
	return value, err == nil, err
}

// SetSetting stores a value encrypted with the vault key; nil deletes it.
func (s *Store) SetSetting(name string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value == nil {
		_, err := s.db.Exec(`DELETE FROM settings WHERE name=?`, name)
		return err
	}
	payload, err := s.vault.Seal(value, "setting:"+name)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(name,payload) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET payload=excluded.payload`, name, payload)
	return err
}
