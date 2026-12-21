package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/mcp-pastebin/internal/config"
)

func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.db != nil {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	return s, dir
}

func TestUnwritableDataDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if f, err := os.CreateTemp(dir, ".permission-probe-"); err == nil {
		f.Close()
		os.Remove(f.Name())
		t.Skip("user can write despite directory permissions")
	}
	_, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "nicht beschreibbar") ||
		!strings.Contains(err.Error(), "Mount und Berechtigungen prüfen") {
		t.Fatalf("expected actionable permissions error, got %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("initialized an unwritable directory: %v, %v", files, err)
	}
}

func TestExactCodeEncryptedPersistenceSearchAndExpiry(t *testing.T) {
	s, dir := testStore(t)
	now := time.Now().UTC()
	source := "\ufeffpackage main\r\n\r\nfunc main() {\r\n\tprintln(\"content-secret-394832\")  \r\n}\n"
	e, err := s.Create(Entry{Type: "code", Title: "title-secret-697286", Content: source, Language: "go"}, now)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.AddFile(e.ID, File{Name: "filename-secret-638248.txt", Size: 0}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"TITLE-SECRET", "content-secret", "filename-secret"} {
		if got := s.List(query, "created", true, now); len(got) != 1 {
			t.Fatalf("search %q: %d results", query, len(got))
		}
	}
	if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, secret := range []string{e.Title, "content-secret-394832", f.Name} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("plaintext found in %s", path)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.db = nil
	reopened, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Get(e.ID, now)
	if err != nil || got.Content != source || got.Title != e.Title || got.Files[0].Name != f.Name {
		t.Fatalf("roundtrip differs: %#v, %v", got, err)
	}
	if len(reopened.List("content-secret", "created", false, now)) != 1 {
		t.Fatal("search index not restored")
	}
	expiry := now.Add(time.Second)
	expiring, err := reopened.Create(Entry{Type: "text", Content: "expires", Expires: &expiry}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Expire(expiry); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Get(expiring.ID, expiry); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired entry still accessible")
	}
	if _, ok := reopened.entries[expiring.ID]; ok {
		t.Fatal("expired entry not physically deleted")
	}
	if _, err := reopened.Get(e.ID, now.AddDate(100, 0, 0)); err != nil {
		t.Fatal("entry without expiry was removed")
	}
	if err := reopened.Delete([]string{e.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(reopened.fileDir(f.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file directory survived deletion")
	}
}

type repeated struct {
	left int64
	b    byte
}

func (r *repeated) Read(b []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(b)), r.left)
	for i := range b[:n] {
		b[i] = r.b
	}
	r.left -= n
	return int(n), nil
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestResumableUploadAbortRestartAndDownload(t *testing.T) {
	s, dir := testStore(t)
	now := time.Now()
	e, err := s.Create(Entry{Type: "files"}, now)
	if err != nil {
		t.Fatal(err)
	}
	const tail = 123
	f, err := s.AddFile(e.ID, File{Name: "original.bin", Size: 2*config.ChunkSize + tail}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(e.ID, f.ID, 0, config.ChunkSize, brokenReader{}, now); err == nil {
		t.Fatal("accepted aborted upload")
	}
	saved, _ := s.Get(e.ID, now)
	if saved.Files[0].Offset != 0 {
		t.Fatal("aborted chunk advanced offset")
	}
	sourceHash := sha256.New()
	f, err = s.Upload(e.ID, f.ID, 0, config.ChunkSize, io.TeeReader(&repeated{config.ChunkSize, 0x71}, sourceHash), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(e.ID, f.ID, 0, config.ChunkSize, strings.NewReader(""), now); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted stale/replayed chunk")
	}
	if err := s.StreamFile(io.Discard, e.ID, f.ID, now); !errors.Is(err, ErrConflict) {
		t.Fatal("downloaded incomplete file")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.db = nil
	resumed, err := Open(dir, "test passphrase", config.DefaultMaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	saved, _ = resumed.Get(e.ID, now)
	if saved.Files[0].Offset != config.ChunkSize {
		t.Fatal("restart lost upload offset")
	}
	if _, err := resumed.Complete(e.ID, f.ID, now); !errors.Is(err, ErrConflict) {
		t.Fatal("completed truncated file")
	}
	_, err = resumed.Upload(e.ID, f.ID, config.ChunkSize, config.ChunkSize, io.TeeReader(&repeated{config.ChunkSize, 0x73}, sourceHash), now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = resumed.Upload(e.ID, f.ID, 2*config.ChunkSize, tail, io.TeeReader(&repeated{tail, 0x72}, sourceHash), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	result := sha256.New()
	if err := resumed.StreamFile(result, e.ID, f.ID, now); err != nil || !bytes.Equal(result.Sum(nil), sourceHash.Sum(nil)) {
		t.Fatalf("download mismatch: %v", err)
	}
	// Committed chunks must not silently disappear across restarts.
	if err := os.Remove(resumed.chunkPath(f.ID, 0)); err != nil {
		t.Fatal(err)
	}
	if err := resumed.StreamFile(io.Discard, e.ID, f.ID, now); err == nil {
		t.Fatal("missing chunk was not reported")
	}
}

func TestFileLimitsValidationAndEmptyFiles(t *testing.T) {
	s, _ := testStore(t)
	now := time.Now()
	e, err := s.Create(Entry{Type: "files"}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []File{{Name: "../bad", Size: 1}, {Name: "bad\\path", Size: 1}, {Name: "bad", Size: -1}, {Name: "too-big", Size: config.DefaultMaxFileSize + 1}} {
		if _, err := s.AddFile(e.ID, f, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid file %#v: %v", f, err)
		}
	}
	if _, err := s.AddFile(e.ID, File{Name: "five-gib", Size: 5 << 30}, now); err != nil {
		t.Fatalf("5 GiB must be accepted: %v", err)
	}
	f, err := s.AddFile(e.ID, File{Name: "empty", Size: 0}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(e.ID, f.ID, now); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := s.StreamFile(&b, e.ID, f.ID, now); err != nil || b.Len() != 0 {
		t.Fatalf("empty file: %v", err)
	}
	if err := s.Delete([]string{"../../"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted invalid entry ID")
	}
}

func TestCleanupJobAndSort(t *testing.T) {
	s, _ := testStore(t)
	now := time.Now()
	expiry := now.Add(30 * time.Millisecond)
	expiring, err := s.Create(Entry{Type: "text", Expires: &expiry}, now)
	if err != nil {
		t.Fatal(err)
	}
	permanent, err := s.Create(Entry{Type: "code", Content: "larger"}, now.Add(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.List("", "expires", false, now); got[0].ID != expiring.ID || got[1].ID != permanent.ID {
		t.Fatal("expiry order incorrect")
	}
	if got := s.List("", "size", true, now); got[0].ID != permanent.ID {
		t.Fatal("size order incorrect")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Cleanup(ctx, 10*time.Millisecond, func(err error) { t.Error(err) }) }()
	defer func() { cancel(); <-done }()
	deadline := time.After(2 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			t.Fatal("background cleanup did not remove expired entry")
		case <-ticker.C:
			s.mu.RLock()
			_, ok := s.entries[expiring.ID]
			s.mu.RUnlock()
			if !ok {
				return
			}
		}
	}
}
