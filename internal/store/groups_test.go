package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
)

var gnow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func mustCreate(t *testing.T, s *Store, title, content, group string, at time.Time) Entry {
	t.Helper()
	e, err := s.Create(Entry{Title: title, Type: "text", Content: content, GroupID: group}, at)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func mustGroup(t *testing.T, s *Store, name string) Group {
	t.Helper()
	g, err := s.CreateGroup(name, gnow)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGroupCRUDAndValidation(t *testing.T) {
	s, _ := testStore(t)
	work := mustGroup(t, s, "  Arbeit   Projekte ")
	if work.Name != "Arbeit Projekte" {
		t.Fatalf("name not normalized: %q", work.Name)
	}
	mustGroup(t, s, "Privat")
	for _, name := range []string{"", "   ", "arbeit projekte", "a\x00b", string(bytes.Repeat([]byte("x"), MaxGroupName+1))} {
		if _, err := s.CreateGroup(name, gnow); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateGroup(%q) = %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.RenameGroup(work.ID, "privat"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("rename onto existing name: %v", err)
	}
	renamed, err := s.RenameGroup(work.ID, "Büro")
	if err != nil || renamed.Name != "Büro" {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	if _, err := s.RenameGroup(newTestID(t), "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename unknown: %v", err)
	}
	groups, ungrouped, total := s.Groups(gnow)
	if len(groups) != 2 || groups[0].Name != "Büro" || groups[1].Name != "Privat" || ungrouped != 0 || total != 0 {
		t.Fatalf("groups: %+v %d %d", groups, ungrouped, total)
	}
	if _, err := s.Create(Entry{Type: "text", GroupID: newTestID(t)}, gnow); !errors.Is(err, ErrInvalid) {
		t.Fatalf("entry in unknown group: %v", err)
	}
}

func newTestID(t *testing.T) string {
	t.Helper()
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDeleteGroupKeepsEntriesAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	keep := mustGroup(t, s, "Behalten")
	gone := mustGroup(t, s, "Weg")
	a := mustCreate(t, s, "a", "1", gone.ID, gnow)
	b := mustCreate(t, s, "b", "2", gone.ID, gnow)
	c := mustCreate(t, s, "c", "3", keep.ID, gnow)
	moved, err := s.DeleteGroup(gone.ID)
	if err != nil || moved != 2 {
		t.Fatalf("DeleteGroup = %d, %v", moved, err)
	}
	if _, err := s.DeleteGroup(gone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	check := func(s *Store) {
		t.Helper()
		for _, id := range []string{a.ID, b.ID} {
			e, err := s.Get(id, gnow)
			if err != nil || e.GroupID != "" || e.Content == "" {
				t.Fatalf("entry %s after group delete: %+v %v", id, e, err)
			}
		}
		if e, _ := s.Get(c.ID, gnow); e.GroupID != keep.ID {
			t.Fatalf("other group's entry changed: %+v", e)
		}
		if got := len(s.ListGroup(GroupNone, "", "created", true, gnow)); got != 2 {
			t.Fatalf("%d entries without group", got)
		}
		if groups, ungrouped, total := s.Groups(gnow); len(groups) != 1 || ungrouped != 2 || total != 3 {
			t.Fatalf("%+v %d %d", groups, ungrouped, total)
		}
	}
	check(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check(s)
}

func TestListGroupFiltersBeforeSearchAndSort(t *testing.T) {
	s, _ := testStore(t)
	g := mustGroup(t, s, "Notizen")
	h := mustGroup(t, s, "Andere")
	old := mustCreate(t, s, "alt", "Server Backup", g.ID, gnow)
	recent := mustCreate(t, s, "neu", "Server Update", g.ID, gnow.Add(time.Hour))
	mustCreate(t, s, "fremd", "Server fremd", h.ID, gnow.Add(2*time.Hour))
	loose := mustCreate(t, s, "lose", "Server lose", "", gnow.Add(3*time.Hour))
	ids := func(list []Entry) []string {
		out := []string{}
		for _, e := range list {
			out = append(out, e.ID)
		}
		return out
	}
	eq := func(got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}
	later := gnow.Add(24 * time.Hour)
	eq(ids(s.ListGroup(g.ID, "server", "created", true, later)), []string{recent.ID, old.ID})
	eq(ids(s.ListGroup(g.ID, "server", "created", false, later)), []string{old.ID, recent.ID})
	eq(ids(s.ListGroup(g.ID, "update", "created", true, later)), []string{recent.ID})
	eq(ids(s.ListGroup(GroupNone, "", "created", true, later)), []string{loose.ID})
	eq(ids(s.ListGroup(g.ID, "fremd", "created", true, later)), []string{})
	if len(s.ListGroup(GroupAll, "server", "created", true, later)) != 4 || len(s.List("server", "created", true, later)) != 4 {
		t.Fatal("unfiltered list must contain every entry")
	}
	if n, err := s.MoveEntries([]string{old.ID, recent.ID, loose.ID, old.ID, newTestID(t)}, h.ID, later); err != nil || n != 3 {
		t.Fatalf("MoveEntries = %d, %v", n, err)
	}
	if _, err := s.MoveEntries([]string{old.ID}, newTestID(t), later); !errors.Is(err, ErrInvalid) {
		t.Fatalf("move to unknown group: %v", err)
	}
	if len(s.ListGroup(h.ID, "", "created", true, later)) != 4 {
		t.Fatal("moved entries not found in target group")
	}
	groups, _, _ := s.Groups(later)
	if groups[0].Name != "Andere" || groups[0].Count != 4 || groups[1].Count != 0 {
		t.Fatalf("counts: %+v", groups)
	}
}

func rawDatabase(t *testing.T, dir string) []byte {
	t.Helper()
	var all []byte
	for _, name := range []string{"transfer.db", "transfer.db-wal"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			all = append(all, b...)
		}
	}
	return all
}

func TestGroupNamesAndSettingsAreEncryptedAtRest(t *testing.T) {
	s, dir := testStore(t)
	mustGroup(t, s, "Geheime Gruppe Streng Vertraulich")
	secret := []byte(`{"api_key":"sk-super-geheim-12345"}`)
	if err := s.SetSetting("ai", secret); err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{"Geheime Gruppe Streng Vertraulich", "sk-super-geheim-12345"} {
		if bytes.Contains(rawDatabase(t, dir), []byte(plain)) {
			t.Fatalf("%q is stored in plaintext", plain)
		}
	}
	got, ok, err := s.Setting("ai")
	if err != nil || !ok || !bytes.Equal(got, secret) {
		t.Fatalf("Setting = %q %v %v", got, ok, err)
	}
	if _, ok, err := s.Setting("fehlt"); ok || err != nil {
		t.Fatalf("unset setting: %v %v", ok, err)
	}
	if err := s.SetSetting("ai", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Setting("ai"); ok {
		t.Fatal("setting not deleted")
	}
}

// Databases created before groups existed have neither group tables nor a
// group_id in the entry payloads; everything must land in "Ohne Gruppe".
func TestMigrationOfLegacyData(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	id := newTestID(t)
	legacy, _ := json.Marshal(map[string]any{
		"id": id, "title": "Altbestand", "type": "text", "content": "von früher", "language": "",
		"created": gnow, "files": []any{},
	})
	payload, err := s.vault.Seal(legacy, "entry:"+id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO entries(id,payload) VALUES(?,?)`, id, payload); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE groups; DROP TABLE settings`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e, err := s.Get(id, gnow)
	if err != nil || e.Title != "Altbestand" || e.GroupID != "" {
		t.Fatalf("legacy entry: %+v %v", e, err)
	}
	if groups, ungrouped, total := s.Groups(gnow); len(groups) != 0 || ungrouped != 1 || total != 1 {
		t.Fatalf("%+v %d %d", groups, ungrouped, total)
	}
	g := mustGroup(t, s, "Neu")
	if n, err := s.MoveEntries([]string{id}, g.ID, gnow); err != nil || n != 1 {
		t.Fatalf("move legacy entry: %d %v", n, err)
	}
}

func TestDanglingGroupReferenceBecomesUngrouped(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	g := mustGroup(t, s, "Temporär")
	e := mustCreate(t, s, "x", "y", g.ID, gnow)
	// Simulate a crash after the group row was removed but before entries moved.
	if _, err := s.db.Exec(`DELETE FROM groups WHERE id=?`, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, "pw", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Get(e.ID, gnow); err != nil || got.GroupID != "" {
		t.Fatalf("%+v %v", got, err)
	}
}
