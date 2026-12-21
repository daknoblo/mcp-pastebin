package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
)

func TestPendingEntryLifecycle(t *testing.T) {
	s, _ := testStore(t)
	work := mustGroup(t, s, "Arbeit")
	if g, ok := s.GroupByName("  arbeit "); !ok || g.ID != work.ID {
		t.Fatalf("group lookup ignores case and spacing: %v %v", g, ok)
	}
	if _, ok := s.GroupByName("fehlt"); ok {
		t.Fatal("found a missing group")
	}
	e, f, err := s.CreatePending(Entry{Title: "bericht.txt", GroupID: work.ID}, File{Name: "bericht.txt", Size: 5}, gnow)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Pending || e.Type != "files" || e.GroupID != work.ID || len(e.Files) != 1 || f.Complete {
		t.Fatalf("unexpected pending entry: %#v", e)
	}
	if _, err := s.Upload(e.ID, f.ID, 0, 5, strings.NewReader("hallo"), gnow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompletePending(e.ID, f.ID, gnow); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(e.ID, gnow)
	if err != nil || got.Pending || !got.Files[0].Complete {
		t.Fatalf("complete must clear pending: %#v %v", got, err)
	}
	var out bytes.Buffer
	if err := s.StreamFile(&out, e.ID, f.ID, gnow); err != nil || out.String() != "hallo" {
		t.Fatalf("file content: %q %v", out.String(), err)
	}
}

func TestCompletePendingRequiresAllBytes(t *testing.T) {
	s, _ := testStore(t)
	e, f, err := s.CreatePending(Entry{Title: "x"}, File{Name: "x.bin", Size: 5}, gnow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompletePending(e.ID, f.ID, gnow); !errors.Is(err, ErrConflict) {
		t.Fatalf("incomplete upload accepted: %v", err)
	}
}

func TestCreatePendingValidates(t *testing.T) {
	s, _ := testStore(t)
	for name, tc := range map[string]struct {
		e Entry
		f File
	}{
		"unknown group":  {Entry{GroupID: strings.Repeat("a", 32)}, File{Name: "a", Size: 1}},
		"path in name":   {Entry{}, File{Name: "a/b", Size: 1}},
		"too large":      {Entry{}, File{Name: "a", Size: 6 << 30}},
		"past expiry":    {Entry{Expires: &time.Time{}}, File{Name: "a", Size: 1}},
		"invalid UTF-8":  {Entry{Title: "\xff"}, File{Name: "a", Size: 1}},
		"title too long": {Entry{Title: strings.Repeat("a", 1025)}, File{Name: "a", Size: 1}},
	} {
		if _, _, err := s.CreatePending(tc.e, tc.f, gnow); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(s.entries) != 0 {
		t.Fatal("rejected input left entries behind")
	}
}

func TestSweepPendingRemovesOnlyUnfinishedEntries(t *testing.T) {
	s, dir := testStore(t)
	orphan, orphanFile, err := s.CreatePending(Entry{Title: "verwaist"}, File{Name: "b", Size: 1}, gnow)
	if err != nil {
		t.Fatal(err)
	}
	normal := mustCreate(t, s, "normal", "text", "", gnow)
	n, err := s.SweepPending()
	if err != nil || n != 1 {
		t.Fatalf("swept %d: %v", n, err)
	}
	if _, err := s.Get(orphan.ID, gnow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("orphan survived: %v", err)
	}
	if _, err := s.Get(normal.ID, gnow); err != nil {
		t.Fatalf("regular entry swept: %v", err)
	}
	if exists(t, dir, "blobs/"+orphanFile.ID) {
		t.Fatal("orphan blob directory survived")
	}
}

func TestOpenDropsTheRemovedAgentUploadLimitOnly(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	e := mustCreate(t, s, "bleibt", "text", "", gnow)
	if err := s.SetSetting("agent", []byte(`{"max_upload":1048576}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("ai", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok, err := s.Setting("agent"); ok || err != nil {
		t.Fatalf("agent setting survived: %v %v", ok, err)
	}
	if _, ok, err := s.Setting("ai"); !ok || err != nil {
		t.Fatalf("other settings must stay: %v %v", ok, err)
	}
	if _, err := s.Get(e.ID, gnow); err != nil {
		t.Fatalf("entry lost: %v", err)
	}
}

func exists(t *testing.T, dir, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, rel))
	return err == nil
}

func TestDeletePendingOnlyRemovesPendingEntries(t *testing.T) {
	s, _ := testStore(t)
	pending, _, err := s.CreatePending(Entry{Title: "p"}, File{Name: "a", Size: 1}, gnow)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := s.CreatePending(Entry{Title: "o"}, File{Name: "b", Size: 1}, gnow)
	regular := mustCreate(t, s, "r", "text", "", gnow)
	if err := s.DeletePending(pending.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePending(regular.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(pending.ID, gnow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pending entry survived: %v", err)
	}
	for _, id := range []string{other.ID, regular.ID} {
		if _, err := s.Get(id, gnow); err != nil {
			t.Fatalf("unrelated entry %s removed: %v", id, err)
		}
	}
}
