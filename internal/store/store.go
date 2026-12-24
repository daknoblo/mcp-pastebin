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
	ErrDamaged  = errors.New("Datei ist beschädigt: verschlüsselte Teile fehlen; Sicherung wiederherstellen oder Datei entfernen")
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
	// Damaged is recomputed at every start: committed chunks are missing on disk.
	Damaged bool `json:"damaged,omitempty"`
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
	opened  OpenReport

	// readers counts running downloads and backups per file ID, so that a
	// transfer never holds mu while it waits for the network. Files removed
	// meanwhile (dropped) leave the disk with their last reader.
	readers map[string]int
	dropped map[string]bool
}

// OpenReport tells the operator what Open found in the data directory.
type OpenReport struct {
	New      bool // no database existed yet
	Entries  int
	Files    int
	Orphaned int // blob directories or chunks unknown to the database, set aside
	Damaged  int // files with missing chunks
}

func (s *Store) Opened() OpenReport { return s.opened }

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
	// The file name predates the rename to mcp-pastebin; existing data directories depend on it.
	dbPath := filepath.Join(dir, "transfer.db")
	isNew, err := checkDatabase(dir, dbPath)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// Created after the database file: "blobs exists, database missing" therefore
	// always means lost data and never an interrupted first start.
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o700); err != nil {
		return nil, err
	}
	if err := removeStaleBackups(dir); err != nil {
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
	s := &Store{db: db, vault: v, dir: dir, lock: lock, entries: map[string]Entry{}, groups: map[string]Group{}, maxFile: maxFile,
		readers: map[string]int{}, dropped: map[string]bool{}, opened: OpenReport{New: isNew}}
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

// checkDatabase refuses to start with an empty database over existing data. A
// missing database would otherwise look like a fresh installation.
func checkDatabase(dir, dbPath string) (isNew bool, err error) {
	info, err := os.Stat(dbPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil && info.Size() > 0 {
		return false, nil
	}
	missing := err != nil
	blobs, err := os.ReadDir(filepath.Join(dir, "blobs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if (missing && err == nil) || len(blobs) > 0 {
		return false, errors.New("Datenbank transfer.db fehlt oder ist leer, das Datenverzeichnis enthält aber einen Bestand; vollständige Sicherung wiederherstellen (vault.json, transfer.db und blobs/ gemeinsam)")
	}
	return true, nil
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

// remove deletes an entry already persisted as a tombstone. While one of its
// files is being read the tombstone stays and the next cleanup finishes the job.
func (s *Store) remove(e Entry) error {
	for _, f := range e.Files {
		if s.readers[f.ID] > 0 {
			return nil
		}
	}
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
	return s.purgeOrphans(now)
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
		if errors.Is(err, os.ErrNotExist) {
			return nil // temporary upload files come and go
		}
		if err != nil {
			return err
		}
		if !d.IsDir() {
			info, err := d.Info()
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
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

// uploadTarget checks that the chunk at offset is the one the file needs next.
func (s *Store) uploadTarget(entryID, fileID string, offset, length int64, now time.Time) (Entry, int, error) {
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return Entry{}, 0, err
	}
	f := e.Files[i]
	if f.Damaged {
		return Entry{}, 0, ErrDamaged
	}
	if f.Complete || f.Offset != offset {
		return Entry{}, 0, ErrConflict
	}
	expected := min(config.ChunkSize, f.Size-f.Offset)
	if length != expected || length <= 0 {
		return Entry{}, 0, fmt.Errorf("%w: Chunk muss genau %d Bytes enthalten", ErrInvalid, expected)
	}
	return e, i, nil
}

// Upload receives one chunk. The body arrives at network speed, so it is
// encrypted into a temporary file without holding the lock; only the commit is
// exclusive. If two requests send the same chunk, the first to finish wins.
func (s *Store) Upload(entryID, fileID string, offset, length int64, r io.Reader, now time.Time) (File, error) {
	s.mu.Lock()
	e, i, err := s.uploadTarget(entryID, fileID, offset, length, now)
	if err != nil {
		s.mu.Unlock()
		return File{}, err
	}
	number := e.Files[i].Chunks
	// Created under the lock, so it cannot race the removal of the directory.
	tmp, err := os.CreateTemp(s.fileDir(fileID), ".pending-")
	s.mu.Unlock()
	if err != nil {
		return File{}, err
	}
	defer os.Remove(tmp.Name())
	if err := vault.WriteSynced(tmp, func(w io.Writer) error {
		n, err := s.vault.EncryptStream(w, io.LimitReader(r, length+1), chunkContext(fileID, number))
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, i, err = s.uploadTarget(entryID, fileID, offset, length, now); err != nil {
		return File{}, err
	}
	if err := vault.CommitFile(tmp.Name(), s.chunkPath(fileID, number)); err != nil {
		return File{}, err
	}
	f := e.Files[i]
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
	if s.readers[fileID] > 0 {
		s.dropped[fileID] = true
		return nil
	}
	return os.RemoveAll(s.fileDir(fileID))
}

// acquire marks files as being read; release must follow. Callers hold mu.
func (s *Store) acquire(ids ...string) {
	for _, id := range ids {
		s.readers[id]++
	}
}

func (s *Store) release(ids ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result error
	for _, id := range ids {
		if s.readers[id]--; s.readers[id] > 0 {
			continue
		}
		delete(s.readers, id)
		if s.dropped[id] {
			delete(s.dropped, id)
			result = errors.Join(result, os.RemoveAll(s.fileDir(id)))
		}
	}
	return result
}

// StreamFile writes a complete file. A deletion during the transfer hides the
// entry at once, but its chunks stay until the transfer is over.
func (s *Store) StreamFile(w io.Writer, entryID, fileID string, now time.Time) error {
	f, err := s.openFile(entryID, fileID, now)
	if err != nil {
		return err
	}
	var total int64
	for n := range f.Chunks {
		written, err := s.streamChunk(w, f.ID, n)
		total += written
		if err != nil {
			return errors.Join(err, s.release(f.ID))
		}
	}
	if err := s.release(f.ID); err != nil {
		return err
	}
	if total != f.Size {
		return errors.New("entschlüsselte Dateigröße stimmt nicht überein")
	}
	return nil
}

// openFile checks that a file can be read and acquires it.
func (s *Store) openFile(entryID, fileID string, now time.Time) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, i, err := s.findFile(entryID, fileID, now)
	if err != nil {
		return File{}, err
	}
	f := e.Files[i]
	if f.Damaged {
		return File{}, ErrDamaged
	}
	if !f.Complete {
		return File{}, ErrConflict
	}
	s.acquire(f.ID)
	return f, nil
}

func (s *Store) streamChunk(w io.Writer, fileID string, n int) (int64, error) {
	file, err := os.Open(s.chunkPath(fileID, n))
	if err != nil {
		return 0, err
	}
	written, err := s.vault.DecryptStream(w, file, chunkContext(fileID, n))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return written, err
}

// errRangeDone stops the decryption once a requested range is complete.
var errRangeDone = errors.New("Bereich vollständig")

// rangeWriter keeps limit bytes after skipping the first skip bytes.
type rangeWriter struct {
	skip  int64
	limit int
	buf   []byte
}

func (w *rangeWriter) Write(b []byte) (int, error) {
	n := len(b)
	skipped := min(w.skip, int64(n))
	w.skip -= skipped
	b = b[skipped:]
	w.buf = append(w.buf, b[:min(len(b), w.limit-len(w.buf))]...)
	if len(w.buf) == w.limit {
		return n, errRangeDone
	}
	return n, nil
}

// ReadFileRange returns at most limit bytes of a complete file from offset on.
// Only authenticated frames are returned; decryption starts at the chunk that
// holds offset.
func (s *Store) ReadFileRange(entryID, fileID string, offset int64, limit int, now time.Time) ([]byte, error) {
	f, err := s.openFile(entryID, fileID, now)
	if err != nil {
		return nil, err
	}
	w := &rangeWriter{skip: offset % config.ChunkSize, limit: int(min(int64(limit), max(0, f.Size-offset)))}
	w.buf = make([]byte, 0, w.limit)
	if w.limit > 0 {
		for n := int(offset / config.ChunkSize); n < f.Chunks; n++ {
			if _, err = s.streamChunk(w, f.ID, n); err != nil {
				break
			}
		}
	}
	if errors.Is(err, errRangeDone) {
		err = nil
	}
	if err := errors.Join(err, s.release(f.ID)); err != nil {
		return nil, err
	}
	if len(w.buf) != w.limit {
		return nil, errors.New("entschlüsselte Dateigröße stimmt nicht überein")
	}
	return w.buf, nil
}
