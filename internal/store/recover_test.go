package store

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
)

func addComplete(t *testing.T, s *Store, content string) (entryID, fileID string) {
	t.Helper()
	now := time.Now()
	e, err := s.Create(Entry{Type: "files", Title: "Datei"}, now)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.AddFile(e.ID, File{Name: "a.bin", Size: int64(len(content))}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(e.ID, f.ID, 0, int64(len(content)), strings.NewReader(content), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	return e.ID, f.ID
}

func reopen(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.db != nil {
			_ = s.Close()
		}
	})
	return s
}

func closeStore(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.db = nil
}

// stalled blocks at the first read or write until released, like a client that
// stopped in the middle of a transfer.
type stalled struct {
	r                io.Reader
	w                io.Writer
	reached, release chan struct{}
	blocked          bool
}

func newStalled() *stalled {
	return &stalled{reached: make(chan struct{}), release: make(chan struct{})}
}

func (b *stalled) wait() {
	if !b.blocked {
		b.blocked = true
		close(b.reached)
		<-b.release
	}
}
func (b *stalled) Read(p []byte) (int, error)  { b.wait(); return b.r.Read(p) }
func (b *stalled) Write(p []byte) (int, error) { b.wait(); return b.w.Write(p) }

func quickly(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s is blocked by a stalled transfer", what)
	}
}

func TestStalledDownloadBlocksNothingAndSurvivesDeletion(t *testing.T) {
	for name, remove := range map[string]func(*Store, string, string) error{
		"entry": func(s *Store, e, _ string) error { return s.Delete([]string{e}) },
		"file":  func(s *Store, e, f string) error { return s.RemoveFile(e, f, time.Now()) },
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := testStore(t)
			content := strings.Repeat("x", 3<<20)
			entry, file := addComplete(t, s, content)
			var got bytes.Buffer
			client := newStalled()
			client.w = &got
			result := make(chan error, 1)
			go func() { result <- s.StreamFile(client, entry, file, time.Now()) }()
			<-client.reached
			quickly(t, "cleanup, create and search", func() {
				if err := s.Expire(time.Now()); err != nil {
					t.Error(err)
				}
				if _, err := s.Create(Entry{Type: "text", Content: "neu"}, time.Now()); err != nil {
					t.Error(err)
				}
				s.List("neu", "", true, time.Now())
			})
			quickly(t, "deletion", func() {
				if err := remove(s, entry, file); err != nil {
					t.Error(err)
				}
			})
			if err := s.StreamFile(io.Discard, entry, file, time.Now()); !errors.Is(err, ErrNotFound) {
				t.Errorf("deleted file still served: %v", err)
			}
			close(client.release)
			if err := <-result; err != nil || got.String() != content {
				t.Fatalf("running download broke: %v, %d bytes", err, got.Len())
			}
			if err := s.Expire(time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(s.fileDir(file)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("deleted file stayed on disk after the last download")
			}
		})
	}
}

func TestStalledUploadBlocksNothingAndCannotCommitTwice(t *testing.T) {
	s, _ := testStore(t)
	now := time.Now()
	e, err := s.Create(Entry{Type: "files"}, now)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.AddFile(e.ID, File{Name: "a", Size: 5}, now)
	if err != nil {
		t.Fatal(err)
	}
	body := newStalled()
	body.r = strings.NewReader("alt!!")
	result := make(chan error, 1)
	go func() { _, err := s.Upload(e.ID, f.ID, 0, 5, body, now); result <- err }()
	<-body.reached
	quickly(t, "a retry of the same chunk", func() {
		if _, err := s.Upload(e.ID, f.ID, 0, 5, strings.NewReader("neu!!"), now); err != nil {
			t.Error(err)
		}
	})
	close(body.release)
	if err := <-result; !errors.Is(err, ErrConflict) {
		t.Fatalf("late chunk overwrote a committed one: %v", err)
	}
	if _, err := s.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := s.StreamFile(&got, e.ID, f.ID, now); err != nil || got.String() != "neu!!" {
		t.Fatalf("%q, %v", got.String(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.fileDir(f.ID), ".pending-*")); len(left) != 0 {
		t.Fatalf("temporary chunks left behind: %v", left)
	}
}

func TestMissingDatabaseRefusesStartAndKeepsFiles(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"missing": os.Remove,
		"empty":   func(path string) error { return os.Truncate(path, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			s, dir := testStore(t)
			if !s.Opened().New {
				t.Fatal("first start not reported as new")
			}
			_, file := addComplete(t, s, "inhalt")
			closeStore(t, s)
			if err := damage(filepath.Join(dir, "transfer.db")); err != nil {
				t.Fatal(err)
			}
			if s, err := Open(dir, "test passphrase", config.DefaultMaxFileSize); err == nil {
				s.Close()
				t.Fatal("started with an empty database over existing files")
			} else if !strings.Contains(err.Error(), "Sicherung") {
				t.Fatalf("error does not tell what to do: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "blobs", file, "00000000.enc")); err != nil {
				t.Fatal("file was removed")
			}
		})
	}
}

func TestOlderDatabaseSetsUnknownFilesAside(t *testing.T) {
	s, dir := testStore(t)
	addComplete(t, s, "alt")
	closeStore(t, s)
	db := filepath.Join(dir, "transfer.db")
	old, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	s = reopen(t, dir)
	_, newer := addComplete(t, s, "neu")
	closeStore(t, s)
	if err := os.WriteFile(db, old, 0o600); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, dir)
	if got := s.Opened(); got.New || got.Entries != 1 || got.Orphaned != 1 || got.Damaged != 0 {
		t.Fatalf("report: %+v", got)
	}
	kept := filepath.Join(dir, "blobs", orphanDir, newer, "00000000.enc")
	if err := s.Expire(time.Now().Add(OrphanRetention - time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal("unknown file was not kept")
	}
	if err := s.Expire(time.Now().Add(OrphanRetention + time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unknown file was kept forever")
	}
}

func TestMissingChunkMarksOnlyThatFile(t *testing.T) {
	s, dir := testStore(t)
	badEntry, bad := addComplete(t, s, "kaputt")
	goodEntry, good := addComplete(t, s, "heil")
	closeStore(t, s)
	if err := os.RemoveAll(filepath.Join(dir, "blobs", bad)); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, dir)
	if s.Opened().Damaged != 1 {
		t.Fatalf("report: %+v", s.Opened())
	}
	if err := s.StreamFile(io.Discard, badEntry, bad, time.Now()); !errors.Is(err, ErrDamaged) {
		t.Fatalf("damaged file: %v", err)
	}
	if err := s.StreamFile(io.Discard, goodEntry, good, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFile(badEntry, bad, time.Now()); err != nil {
		t.Fatalf("a damaged file must stay removable: %v", err)
	}
}

func TestBackupIsConsistentWhileEntriesAreDeleted(t *testing.T) {
	s, _ := testStore(t)
	entry, file := addComplete(t, s, "gesichert")
	if _, err := s.Create(Entry{Type: "text", Content: "text"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	client := newStalled()
	client.w = &archive
	result := make(chan error, 1)
	go func() { result <- s.Backup(client) }()
	<-client.reached
	quickly(t, "deletion", func() {
		if err := s.Delete([]string{entry}); err != nil {
			t.Error(err)
		}
	})
	close(client.release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dir, backupPrefix+"*")); len(left) != 0 {
		t.Fatalf("snapshot left behind: %v", left)
	}

	dir := t.TempDir()
	for r := tar.NewReader(&archive); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	restored := reopen(t, dir)
	if got := restored.Opened(); got.Entries != 2 || got.Orphaned != 0 || got.Damaged != 0 {
		t.Fatalf("restored: %+v", got)
	}
	var content bytes.Buffer
	if err := restored.StreamFile(&content, entry, file, time.Now()); err != nil || content.String() != "gesichert" {
		t.Fatalf("restored file: %q, %v", content.String(), err)
	}
}

func TestReadFileRangeAcrossChunks(t *testing.T) {
	s, _ := testStore(t)
	now := time.Now()
	e, err := s.Create(Entry{Type: "files"}, now)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.AddFile(e.ID, File{Name: "a", Size: config.ChunkSize + 4}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(e.ID, f.ID, 0, config.ChunkSize, &repeated{config.ChunkSize, 'a'}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(e.ID, f.ID, config.ChunkSize, 4, strings.NewReader("bcde"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset int64
		limit  int
		want   string
	}{
		{0, 3, "aaa"}, {config.ChunkSize - 2, 4, "aabc"}, {config.ChunkSize + 1, 100, "cde"}, {config.ChunkSize + 4, 10, ""}, {config.ChunkSize + 9, 10, ""},
	} {
		if got, err := s.ReadFileRange(e.ID, f.ID, tc.offset, tc.limit, now); err != nil || string(got) != tc.want {
			t.Errorf("offset %d limit %d: %q, %v", tc.offset, tc.limit, got, err)
		}
	}
}
