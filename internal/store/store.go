package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/daknoblo/mcp-pastebin/internal/config"
	"github.com/daknoblo/mcp-pastebin/internal/vault"
	"github.com/gofrs/flock"
	"golang.org/x/net/html"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound = errors.New("Eintrag oder Datei nicht gefunden")
	ErrConflict = errors.New("Upload-Position stimmt nicht überein; Status neu laden")
	ErrInvalid  = errors.New("ungültige Eingabe")
	idPattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type File struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Size         int64     `json:"size"`
	Offset       int64     `json:"offset"`
	Chunks       int       `json:"chunks"`
	Complete     bool      `json:"complete"`
	LastModified int64     `json:"last_modified"`
	Updated      time.Time `json:"updated"`
}

type Entry struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Type     string     `json:"type"`
	Content  string     `json:"content"`
	Language string     `json:"language"`
	GroupID  string     `json:"group_id"`
	Created  time.Time  `json:"created"`
	Modified *time.Time `json:"modified,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
	Files    []File     `json:"files"`
	// Pending marks an upload_file entry that has not been completed yet; it is
	// removed at the next start if the process died.
	Pending bool `json:"pending,omitempty"`
	Deleted bool `json:"-"`
}

// persistedEntry keeps tombstones encrypted too; Deleted is not part of the API.
type persistedEntry struct {
	Entry
	Tombstone bool `json:"tombstone,omitempty"`
}

type Store struct {
	mu      sync.RWMutex
	db      *sql.DB
	vault   *vault.Vault
	dir     string
	lock    *flock.Flock
	entries map[string]Entry
	groups  map[string]Group
	maxFile int64
}

func ValidID(id string) bool { return idPattern.MatchString(id) }

func NewID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func Open(dir, passphrase string, maxFile int64) (*Store, error) {
	if err := checkDataDir(dir); err != nil {
		return nil, fmt.Errorf("Datenverzeichnis %q ist nicht beschreibbar; Mount und Berechtigungen prüfen (bei gesetztem user: muss diese UID Zugriff haben): %w", dir, err)
	}
	lock := flock.New(filepath.Join(dir, ".lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, errors.New("Datenverzeichnis wird bereits von einer anderen mcp-pastebin-Instanz verwendet")
	}
	ok := false
	defer func() {
		if !ok {
			_ = lock.Unlock()
		}
	}()
	v, err := vault.Open(dir, passphrase)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o700); err != nil {
		return nil, err
	}
	// The file name predates the rename to mcp-pastebin; existing data directories depend on it.
	dbPath := filepath.Join(dir, "transfer.db")
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000; PRAGMA temp_store=MEMORY;
		CREATE TABLE IF NOT EXISTS entries (id TEXT PRIMARY KEY, payload BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS groups (id TEXT PRIMARY KEY, payload BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, payload BLOB NOT NULL);
		DELETE FROM settings WHERE name='agent';`); err != nil { // limit of the removed script upload
		return nil, err
	}
	s := &Store{db: db, vault: v, dir: dir, lock: lock, entries: map[string]Entry{}, groups: map[string]Group{}, maxFile: maxFile}
	if err := s.loadGroups(); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT id, payload FROM entries`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			rows.Close()
			return nil, err
		}
		if !ValidID(id) {
			rows.Close()
			return nil, errors.New("ungültige Eintrags-ID in Datenbank")
		}
		b, err := v.Open(payload, "entry:"+id)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("Eintrag %s entschlüsseln: %w", id, err)
		}
		var p persistedEntry
		if err := json.Unmarshal(b, &p); err != nil {
			rows.Close()
			return nil, err
		}
		if p.ID != id {
			rows.Close()
			return nil, errors.New("Eintrags-ID stimmt nicht überein")
		}
		for _, file := range p.Files {
			if !ValidID(file.ID) || file.Chunks < 0 || file.Offset < 0 || file.Offset > file.Size {
				rows.Close()
				return nil, errors.New("ungültige Datei-Metadaten")
			}
		}
		p.Entry.Deleted = p.Tombstone
		// Entries written before groups existed, or whose group was removed
		// while the process stopped, belong to "Ohne Gruppe".
		if _, ok := s.groups[p.GroupID]; !ok {
			p.GroupID = ""
		}
		s.entries[id] = p.Entry
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err := s.recoverBlobs(); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func checkDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-")
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString("transfer")
	return errors.Join(writeErr, f.Close(), os.Remove(f.Name()))
}

func (s *Store) Close() error {
	err := s.db.Close()
	return errors.Join(err, s.lock.Unlock())
}

func clone(e Entry) Entry {
	e.Files = append([]File{}, e.Files...)
	if e.Expires != nil {
		t := *e.Expires
		e.Expires = &t
	}
	if e.Modified != nil {
		t := *e.Modified
		e.Modified = &t
	}
	return e
}

func (e Entry) Size() int64 {
	n := int64(len(e.Content))
	for _, file := range e.Files {
		n += file.Offset
	}
	return n
}

func alive(e Entry, now time.Time) bool {
	return !e.Deleted && (e.Expires == nil || e.Expires.After(now))
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) write(db execer, e Entry) error {
	b, err := json.Marshal(persistedEntry{Entry: e, Tombstone: e.Deleted})
	if err != nil {
		return err
	}
	payload, err := s.vault.Seal(b, "entry:"+e.ID)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO entries(id,payload) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload`, e.ID, payload)
	return err
}

func (s *Store) persist(e Entry) error {
	if err := s.write(s.db, e); err != nil {
		return err
	}
	s.entries[e.ID] = e
	return nil
}

func validateEntry(e Entry, now time.Time) error {
	if !utf8.ValidString(e.Content) || !utf8.ValidString(e.Title) ||
		len(e.Content) > config.MaxContentSize || len(e.Title) > 1024 || len(e.Language) > 80 {
		return fmt.Errorf("%w: Titel oder Inhalt ist zu groß oder kein UTF-8", ErrInvalid)
	}
	switch e.Type {
	case "code", "markdown", "rich", "text", "files":
	default:
		return fmt.Errorf("%w: unbekannter Typ", ErrInvalid)
	}
	if e.Expires != nil && !e.Expires.After(now) {
		return fmt.Errorf("%w: Ablaufdatum muss in der Zukunft liegen", ErrInvalid)
	}
	return nil
}

func (s *Store) Create(e Entry, now time.Time) (Entry, error) {
	if err := validateEntry(e, now); err != nil {
		return Entry{}, err
	}
	id, err := NewID()
	if err != nil {
		return Entry{}, err
	}
	e.ID, e.Created, e.Modified, e.Files, e.Deleted = id, now.UTC(), nil, []File{}, false
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[e.GroupID]; !ok && e.GroupID != "" {
		return Entry{}, fmt.Errorf("%w: Gruppe existiert nicht", ErrInvalid)
	}
	if err := s.persist(e); err != nil {
		return Entry{}, err
	}
	return clone(e), nil
}

// Update replaces title, content, format, language, group and expiry of an
// entry and re-encrypts it. ID, creation time and files stay as they are; the
// search reads the stored entries, so it follows the new content immediately.
func (s *Store) Update(id string, in Entry, now time.Time) (Entry, error) {
	if err := validateEntry(in, now); err != nil {
		return Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ValidID(id) || !ok || !alive(e, now) {
		return Entry{}, ErrNotFound
	}
	if _, ok := s.groups[in.GroupID]; !ok && in.GroupID != "" {
		return Entry{}, fmt.Errorf("%w: Gruppe existiert nicht", ErrInvalid)
	}
	e = clone(e)
	e.Title, e.Type, e.Content, e.Language, e.GroupID, e.Expires = in.Title, in.Type, in.Content, in.Language, in.GroupID, in.Expires
	changed := now.UTC()
	e.Modified = &changed
	if err := s.persist(e); err != nil {
		return Entry{}, err
	}
	return clone(e), nil
}

func (s *Store) Get(id string, now time.Time) (Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[id]
	if !ValidID(id) || !ok || !alive(e, now) {
		return Entry{}, ErrNotFound
	}
	return clone(e), nil
}

func (s *Store) List(query, by string, desc bool, now time.Time) []Entry {
	return s.ListGroup(GroupAll, query, by, desc, now)
}

// ListGroup filters by group (GroupAll, GroupNone or a group ID) before the
// search and sort are applied, so both act within the selected tab.
func (s *Store) ListGroup(group, query, by string, desc bool, now time.Time) []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query = strings.ToLower(query)
	list := []Entry{}
	for _, e := range s.entries {
		if !alive(e, now) || !inGroup(e, group) {
			continue
		}
		content := e.Content
		if e.Type == "rich" {
			var text strings.Builder
			tokens := html.NewTokenizer(strings.NewReader(content))
			for tokens.Next() != html.ErrorToken {
				token := tokens.Token()
				if token.Type == html.TextToken {
					text.WriteString(token.Data)
				}
			}
			content = text.String()
		}
		match := strings.Contains(strings.ToLower(e.Title), query) || strings.Contains(strings.ToLower(content), query)
		for _, f := range e.Files {
			match = match || strings.Contains(strings.ToLower(f.Name), query)
		}
		if match {
			list = append(list, clone(e))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		var cmp int
		switch by {
		case "expires":
			if a.Expires == nil && b.Expires != nil {
				cmp = 1
			} else if a.Expires != nil && b.Expires == nil {
				cmp = -1
			} else if a.Expires != nil && b.Expires != nil {
				cmp = a.Expires.Compare(*b.Expires)
			}
		case "size":
			if a.Size() < b.Size() {
				cmp = -1
			} else if a.Size() > b.Size() {
				cmp = 1
			}
		case "type":
			cmp = strings.Compare(a.Type, b.Type)
		default:
			cmp = a.Created.Compare(b.Created)
		}
		if cmp == 0 {
			cmp = strings.Compare(a.ID, b.ID)
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	return list
}

func (s *Store) Delete(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if !ValidID(id) {
			return fmt.Errorf("%w: ungültige ID", ErrInvalid)
		}
	}
	for _, id := range ids {
		if e, ok := s.entries[id]; ok {
			e = clone(e)
			e.Deleted = true
			if err := s.persist(e); err != nil {
				return err
			}
			if err := s.remove(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) remove(e Entry) error {
	for _, f := range e.Files {
		if err := os.RemoveAll(s.fileDir(f.ID)); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`DELETE FROM entries WHERE id=?`, e.ID); err != nil {
		return err
	}
	delete(s.entries, e.ID)
	return nil
}

func (s *Store) Expire(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.entries {
		e := clone(entry)
		if e.Deleted || (e.Expires != nil && !e.Expires.After(now)) {
			e.Deleted = true
			if err := s.persist(e); err != nil {
				return err
			}
			if err := s.remove(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) Cleanup(ctx context.Context, interval time.Duration, report func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case now := <-t.C:
			if err := s.Expire(now); err != nil {
				report(err)
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *Store) DiskUsage() (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var size int64
	err := filepath.WalkDir(s.dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			size += info.Size()
		}
		return nil
	})
	return size, err
}

func (s *Store) fileDir(id string) string {
	return filepath.Join(s.dir, "blobs", id)
}

func (s *Store) chunkPath(id string, n int) string {
	return filepath.Join(s.fileDir(id), fmt.Sprintf("%08d.enc", n))
}

func chunkContext(fileID string, n int) string {
	return fmt.Sprintf("file:%s:chunk:%d", fileID, n)
}

// ValidFileName reports whether name is a plain file name without a path.
func ValidFileName(name string) bool {
	return len(name) > 0 && len(name) <= 1024 && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\\\x00\r\n") && name != "." && name != ".."
}

func (s *Store) validFile(f File) error {
	if f.Size < 0 || f.Size > s.maxFile || !ValidFileName(f.Name) {
		return fmt.Errorf("%w: Dateiname oder Dateigröße ist ungültig (maximal %d Bytes)", ErrInvalid, s.maxFile)
	}
	return nil
}

func (s *Store) AddFile(entryID string, f File, now time.Time) (File, error) {
	if err := s.validFile(f); err != nil {
		return File{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[entryID]
	if !ok || !alive(e, now) {
		return File{}, ErrNotFound
	}
	if len(e.Files) >= 100 {
		return File{}, fmt.Errorf("%w: maximal 100 Dateien pro Eintrag", ErrInvalid)
	}
	id, err := NewID()
	if err != nil {
		return File{}, err
	}
	f = File{ID: id, Name: f.Name, Size: f.Size, LastModified: f.LastModified, Updated: now.UTC()}
	if err := os.Mkdir(s.fileDir(id), 0o700); err != nil {
		return File{}, err
	}
	e = clone(e)
	e.Files = append(e.Files, f)
	if err := s.persist(e); err != nil {
		return File{}, err
	}
	return f, nil
}

func (s *Store) findFile(entryID, fileID string, now time.Time) (Entry, int, error) {
	e, ok := s.entries[entryID]
	if !ValidID(entryID) || !ValidID(fileID) || !ok || !alive(e, now) {
		return Entry{}, 0, ErrNotFound
	}
	for i := range e.Files {
		if e.Files[i].ID == fileID {
			return clone(e), i, nil
		}
	}
	return Entry{}, 0, ErrNotFound
}

func (s *Store) Upload(entryID, fileID string, offset, length int64, r io.Reader, now time.Time) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return File{}, err
	}
	f := e.Files[i]
	if f.Complete || f.Offset != offset {
		return File{}, ErrConflict
	}
	expected := min(config.ChunkSize, f.Size-f.Offset)
	if length != expected || length <= 0 {
		return File{}, fmt.Errorf("%w: Chunk muss genau %d Bytes enthalten", ErrInvalid, expected)
	}
	path := s.chunkPath(f.ID, f.Chunks)
	if err := vault.AtomicWrite(path, func(w io.Writer) error {
		n, err := s.vault.EncryptStream(w, io.LimitReader(r, length+1), chunkContext(f.ID, f.Chunks))
		if err != nil {
			return err
		}
		if n != length {
			return fmt.Errorf("%w: Chunk unvollständig oder zu groß (%d statt %d Bytes)", ErrInvalid, n, length)
		}
		return nil
	}); err != nil {
		return File{}, err
	}
	f.Offset += length
	f.Chunks++
	f.Updated = now.UTC()
	e.Files[i] = f
	if err := s.persist(e); err != nil {
		return File{}, err
	}
	return f, nil
}

func (s *Store) Complete(entryID, fileID string, now time.Time) (File, error) {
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
	if err := s.persist(e); err != nil {
		return File{}, err
	}
	return f, nil
}

func (s *Store) RemoveFile(entryID, fileID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return err
	}
	e.Files = append(e.Files[:i], e.Files[i+1:]...)
	if err := s.persist(e); err != nil {
		return err
	}
	return os.RemoveAll(s.fileDir(fileID))
}

// StreamFile holds a read lock so deletion cannot race an active download.
func (s *Store) StreamFile(w io.Writer, entryID, fileID string, now time.Time) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return err
	}
	f := e.Files[i]
	if !f.Complete {
		return ErrConflict
	}
	var total int64
	for n := range f.Chunks {
		file, err := os.Open(s.chunkPath(f.ID, n))
		if err != nil {
			return err
		}
		written, decryptErr := s.vault.DecryptStream(w, file, chunkContext(f.ID, n))
		closeErr := file.Close()
		if decryptErr != nil {
			return decryptErr
		}
		if closeErr != nil {
			return closeErr
		}
		total += written
	}
	if total != f.Size {
		return errors.New("entschlüsselte Dateigröße stimmt nicht überein")
	}
	return nil
}

// Uncommitted encrypted chunks are discarded after a crash. A missing committed
// chunk is an error, never a successful but incomplete download.
func (s *Store) recoverBlobs() error {
	files := map[string]File{}
	for _, e := range s.entries {
		if !e.Deleted {
			for _, f := range e.Files {
				files[f.ID] = f
			}
		}
	}
	dirs, err := os.ReadDir(filepath.Join(s.dir, "blobs"))
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		path := filepath.Join(s.dir, "blobs", dir.Name())
		f, ok := files[dir.Name()]
		if !ok {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			continue
		}
		children, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		wanted := map[string]bool{}
		for n := range f.Chunks {
			wanted[filepath.Base(s.chunkPath(f.ID, n))] = true
		}
		for _, child := range children {
			if !wanted[child.Name()] {
				if err := os.Remove(filepath.Join(path, child.Name())); err != nil {
					return err
				}
			} else {
				delete(wanted, child.Name())
			}
		}
		if len(wanted) != 0 {
			return fmt.Errorf("Datei %s hat fehlende verschlüsselte Chunks; Sicherung wiederherstellen", f.ID)
		}
		delete(files, f.ID)
	}
	for _, f := range files {
		if f.Chunks != 0 {
			return fmt.Errorf("verschlüsselte Datei %s fehlt; Sicherung wiederherstellen", f.ID)
		}
		if err := os.MkdirAll(s.fileDir(f.ID), 0o700); err != nil {
			return err
		}
	}
	return nil
}
