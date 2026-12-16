// Package agent implements uploads for AI agents: one-time tickets issued
// through MCP and the chunked upload API that redeems them. File contents never
// travel through MCP.
package agent

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

const (
	// SettingName is the encrypted application setting that holds the limit.
	SettingName = "agent"
	// TicketHeader carries the one-time ticket; it is one of the few request headers the gateway forwards.
	TicketHeader = "X-Upload-Ticket"
	TokenPrefix  = "tu_"

	maxTickets     = 50
	maxFailures    = 10
	failureWindow  = time.Minute
	maxTitleBytes  = 1024
	UploadBasePath = "/api/agent/uploads"
)

var (
	ErrTicket    = errors.New("Upload-Ticket ungültig, abgelaufen oder bereits verbraucht; mit prepare_upload ein neues anfordern")
	ErrThrottled = errors.New("zu viele fehlgeschlagene Versuche mit ungültigem Ticket; bitte eine Minute warten")
	ErrTooMany   = errors.New("zu viele offene Upload-Tickets; vorhandene Uploads abschließen oder ablaufen lassen")
)

type settings struct {
	MaxUpload int64 `json:"max_upload"`
}

type ticket struct {
	name     string
	size     int64
	groupID  string
	title    string
	expires  *time.Time
	deadline time.Time
	entryID  string
	fileID   string
}

type Service struct {
	store *store.Store
	cfg   config.Config
	log   *slog.Logger
	now   func() time.Time

	mu       sync.Mutex
	tickets  map[[sha256.Size]byte]*ticket
	done     map[[sha256.Size]byte]finished
	failures []time.Time
}

// finished lets a client repeat "complete" after a lost response without
// reopening the ticket.
type finished struct {
	result Result
	until  time.Time
}

func New(s *store.Store, cfg config.Config, log *slog.Logger) *Service {
	if cfg.UploadTokenTTL <= 0 {
		cfg.UploadTokenTTL = 30 * time.Minute
	}
	return &Service{store: s, cfg: cfg, log: log, now: time.Now, tickets: map[[sha256.Size]byte]*ticket{}, done: map[[sha256.Size]byte]finished{}}
}

// SetClock replaces the time source; for tests.
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Limit is the highest value the upload limit can be set to.
func (s *Service) Limit() int64 { return s.cfg.MaxFileSize }

// DefaultMaxUpload is the limit used until it is changed in the settings.
func (s *Service) DefaultMaxUpload() int64 {
	return min(config.DefaultAgentUploadSize, s.cfg.MaxFileSize)
}

// MaxUpload returns the configured size limit for agent uploads in bytes. It
// never exceeds TRANSFER_MAX_FILE_SIZE, even if that was lowered later.
func (s *Service) MaxUpload() (int64, error) {
	b, ok, err := s.store.Setting(SettingName)
	if err != nil || !ok {
		return s.DefaultMaxUpload(), err
	}
	var cur settings
	if err := json.Unmarshal(b, &cur); err != nil {
		return 0, err
	}
	if cur.MaxUpload <= 0 {
		return s.DefaultMaxUpload(), nil
	}
	return min(cur.MaxUpload, s.cfg.MaxFileSize), nil
}

func (s *Service) SetMaxUpload(n int64) error {
	if n < 1 || n > s.cfg.MaxFileSize {
		return fmt.Errorf("%w: Das Limit muss zwischen 1 Byte und %d Bytes liegen", store.ErrInvalid, s.cfg.MaxFileSize)
	}
	b, err := json.Marshal(settings{MaxUpload: n})
	if err != nil {
		return err
	}
	return s.store.SetSetting(SettingName, b)
}

type PrepareInput struct {
	Filename string
	Size     int64
	// Group is a group name; empty means "Ohne Gruppe".
	Group   string
	Title   string
	Expires *time.Time
}

type Ticket struct {
	Token     string
	Deadline  time.Time
	MaxUpload int64
	GroupName string
}

func hash(token string) [sha256.Size]byte { return sha256.Sum256([]byte(token)) }

// validate checks an upload request and resolves its group; used by Prepare
// and UploadInline so both enforce the same rules.
func (s *Service) validate(in PrepareInput, now time.Time) (groupID, groupName, title string, limit int64, err error) {
	if !store.ValidFileName(in.Filename) {
		return "", "", "", 0, fmt.Errorf("%w: filename muss ein reiner Dateiname ohne Pfad sein (höchstens 1024 Bytes, kein / oder \\)", store.ErrInvalid)
	}
	if len(in.Title) > maxTitleBytes || !utf8.ValidString(in.Title) {
		return "", "", "", 0, fmt.Errorf("%w: title darf höchstens %d Bytes lang sein", store.ErrInvalid, maxTitleBytes)
	}
	if limit, err = s.MaxUpload(); err != nil {
		return "", "", "", 0, err
	}
	if in.Size < 0 || in.Size > limit {
		return "", "", "", 0, fmt.Errorf("%w: size muss zwischen 0 und %d Bytes (%d MiB) liegen; das Limit für Agenten-Uploads steht in den Einstellungen der Weboberfläche", store.ErrInvalid, limit, limit>>20)
	}
	if in.Expires != nil && !in.Expires.After(now) {
		return "", "", "", 0, fmt.Errorf("%w: expires muss in der Zukunft liegen", store.ErrInvalid)
	}
	if name := strings.TrimSpace(in.Group); name != "" {
		g, ok := s.store.GroupByName(name)
		if !ok {
			return "", "", "", 0, fmt.Errorf("%w: Gruppe existiert nicht; mit list_groups die vorhandenen Gruppen ansehen", store.ErrInvalid)
		}
		groupID, groupName = g.ID, g.Name
	}
	title = in.Title
	if title == "" {
		title = in.Filename
	}
	return groupID, groupName, title, limit, nil
}

// Prepare validates the upload request and issues a one-time ticket. Only the
// ticket's hash is kept.
func (s *Service) Prepare(in PrepareInput) (Ticket, error) {
	now := s.now()
	groupID, groupName, title, limit, err := s.validate(in, now)
	if err != nil {
		return Ticket{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Ticket{}, err
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	t := &ticket{name: in.Filename, size: in.Size, groupID: groupID, title: title, expires: in.Expires, deadline: now.Add(s.cfg.UploadTokenTTL)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	if len(s.tickets) >= maxTickets {
		return Ticket{}, ErrTooMany
	}
	s.tickets[hash(token)] = t
	return Ticket{Token: token, Deadline: t.deadline, MaxUpload: limit, GroupName: groupName}, nil
}

// UploadInline stores a small file that arrived in the tool call itself, with
// the same checks and the same limit as the ticket path. The entry only becomes
// visible once the file is complete.
func (s *Service) UploadInline(in PrepareInput, data []byte) (Result, string, error) {
	in.Size = int64(len(data))
	now := s.now()
	groupID, groupName, title, _, err := s.validate(in, now)
	if err != nil {
		return Result{}, "", err
	}
	e, f, err := s.store.CreatePending(store.Entry{Title: title, GroupID: groupID, Expires: in.Expires}, store.File{Name: in.Filename, Size: in.Size}, now)
	if err != nil {
		return Result{}, "", err
	}
	fail := func(err error) (Result, string, error) {
		if derr := s.store.DeletePending(e.ID); derr != nil {
			s.log.Error("Unvollständigen Agenten-Upload löschen", "error", derr)
		}
		return Result{}, "", err
	}
	if len(data) > 0 {
		if _, err := s.store.Upload(e.ID, f.ID, 0, in.Size, bytes.NewReader(data), now); err != nil {
			return fail(err)
		}
	}
	if _, err := s.store.CompleteAgentFile(e.ID, f.ID, now); err != nil {
		return fail(err)
	}
	return Result{EntryID: e.ID, FileID: f.ID, Path: "/entry/" + e.ID, Size: in.Size}, groupName, nil
}

// prune drops expired tickets. Entries of started uploads are removed by Sweep.
func (s *Service) prune(now time.Time) {
	for h, t := range s.tickets {
		if !t.deadline.After(now) {
			delete(s.tickets, h)
		}
	}
	for h, d := range s.done {
		if !d.until.After(now) {
			delete(s.done, h)
		}
	}
}

// lookup finds a live ticket. Unknown tokens count towards the throttle; the
// caller must hold s.mu.
func (s *Service) lookup(token string, now time.Time) (*ticket, error) {
	cutoff := now.Add(-failureWindow)
	for len(s.failures) > 0 && !s.failures[0].After(cutoff) {
		s.failures = s.failures[1:]
	}
	if len(s.failures) >= maxFailures {
		return nil, ErrThrottled
	}
	t, ok := s.tickets[hash(token)]
	if !ok {
		s.failures = append(s.failures, now)
		return nil, ErrTicket
	}
	if !t.deadline.After(now) {
		return nil, ErrTicket
	}
	return t, nil
}

// State describes an upload in progress.
type State struct {
	EntryID   string `json:"entry_id"`
	FileID    string `json:"file_id"`
	Offset    int64  `json:"offset"`
	Size      int64  `json:"size"`
	ChunkSize int64  `json:"chunk_size"`
	Complete  bool   `json:"complete"`
}

func (s *Service) state(t *ticket) (State, error) {
	e, err := s.store.Get(t.entryID, s.now())
	if err != nil {
		return State{}, err
	}
	for _, f := range e.Files {
		if f.ID == t.fileID {
			return State{EntryID: e.ID, FileID: f.ID, Offset: f.Offset, Size: f.Size, ChunkSize: config.ChunkSize, Complete: f.Complete}, nil
		}
	}
	return State{}, store.ErrNotFound
}

// Init creates the entry and file on first use and reports the offset to
// continue from. Repeating it is safe and resumes a started upload. Name and
// size must match the ticket exactly.
func (s *Service) Init(token, name string, size, lastModified int64) (State, error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.lookup(token, now)
	if err != nil {
		return State{}, err
	}
	if name != t.name || size != t.size {
		return State{}, fmt.Errorf("%w: Dateiname oder Größe weichen vom Ticket ab", store.ErrInvalid)
	}
	if t.entryID != "" {
		st, err := s.state(t)
		if errors.Is(err, store.ErrNotFound) {
			delete(s.tickets, hash(token))
			return State{}, ErrTicket
		}
		return st, err
	}
	limit, err := s.MaxUpload()
	if err != nil {
		return State{}, err
	}
	if t.size > limit {
		return State{}, fmt.Errorf("%w: Datei überschreitet das Limit für Agenten-Uploads (%d Bytes)", store.ErrInvalid, limit)
	}
	e, f, err := s.store.CreatePending(
		store.Entry{Title: t.title, GroupID: t.groupID, Expires: t.expires},
		store.File{Name: t.name, Size: t.size, LastModified: lastModified}, now)
	if err != nil {
		return State{}, err
	}
	t.entryID, t.fileID = e.ID, f.ID
	t.deadline = now.Add(s.cfg.UploadTokenTTL)
	return State{EntryID: e.ID, FileID: f.ID, Offset: 0, Size: f.Size, ChunkSize: config.ChunkSize}, nil
}

// started returns a copy of the ticket's upload coordinates.
func (s *Service) started(token string) (ticket, error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.lookup(token, now)
	if err != nil {
		return ticket{}, err
	}
	if t.entryID == "" {
		return ticket{}, fmt.Errorf("%w: Upload wurde noch nicht mit init gestartet", store.ErrConflict)
	}
	return *t, nil
}

func (s *Service) extend(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.tickets[hash(token)]; ok {
		t.deadline = s.now().Add(s.cfg.UploadTokenTTL)
	}
}

func (s *Service) Status(token string) (State, error) {
	t, err := s.started(token)
	if err != nil {
		return State{}, err
	}
	st, err := s.state(&t)
	if errors.Is(err, store.ErrNotFound) {
		return State{}, ErrTicket
	}
	return st, err
}

// Chunk stores one chunk at offset. A rejected offset yields store.ErrConflict;
// call Status to find the position to continue from.
func (s *Service) Chunk(token string, offset, length int64, r io.Reader) (State, error) {
	t, err := s.started(token)
	if err != nil {
		return State{}, err
	}
	if _, err := s.store.Upload(t.entryID, t.fileID, offset, length, r, s.now()); err != nil {
		return State{}, err
	}
	s.extend(token)
	return s.state(&t)
}

// Result is returned once an upload is complete.
type Result struct {
	EntryID string `json:"entry_id"`
	FileID  string `json:"file_id"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
}

// Complete finishes the upload and consumes the ticket. Repeating it with the
// same ticket returns the same result for a while but allows nothing else.
func (s *Service) Complete(token string) (Result, error) {
	s.mu.Lock()
	if d, ok := s.done[hash(token)]; ok && d.until.After(s.now()) {
		s.mu.Unlock()
		return d.result, nil
	}
	s.mu.Unlock()
	t, err := s.started(token)
	if err != nil {
		return Result{}, err
	}
	f, err := s.store.CompleteAgentFile(t.entryID, t.fileID, s.now())
	if err != nil {
		return Result{}, err
	}
	res := Result{EntryID: t.entryID, FileID: f.ID, Path: "/entry/" + t.entryID, Size: f.Size}
	s.mu.Lock()
	delete(s.tickets, hash(token))
	if len(s.done) < maxTickets {
		s.done[hash(token)] = finished{res, s.now().Add(s.cfg.UploadTokenTTL)}
	}
	s.mu.Unlock()
	return res, nil
}

// Sweep drops expired tickets and deletes agent uploads that never completed,
// including leftovers from before a restart (tickets live in memory only). It
// returns the number of removed entries.
func (s *Service) Sweep() (int, error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	keep := map[string]bool{}
	for _, t := range s.tickets {
		if t.entryID != "" {
			keep[t.entryID] = true
		}
	}
	n, err := s.store.SweepPending(keep)
	if n > 0 {
		s.log.Info("Unvollständige Agenten-Uploads gelöscht", "count", n)
	}
	return n, err
}

// Open returns how many tickets are currently valid; for tests and diagnostics.
func (s *Service) Open() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	return len(s.tickets)
}
