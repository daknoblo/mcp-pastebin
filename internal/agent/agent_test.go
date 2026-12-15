package agent

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/daknoblo/transfer/internal/config"
	"github.com/daknoblo/transfer/internal/store"
)

var t0 = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

type fixture struct {
	svc   *Service
	store *store.Store
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := config.Config{MaxFileSize: config.DefaultMaxFileSize, UploadTokenTTL: 30 * time.Minute}
	s, err := store.Open(t.TempDir(), "agent test passphrase", cfg.MaxFileSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &fixture{svc: New(s, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))), store: s, now: t0}
	f.svc.SetClock(func() time.Time { return f.now })
	return f
}

func (f *fixture) prepare(t *testing.T, name string, size int64) string {
	t.Helper()
	tk, err := f.svc.Prepare(PrepareInput{Filename: name, Size: size})
	if err != nil {
		t.Fatal(err)
	}
	return tk.Token
}

func isInvalid(err error) bool { return errors.Is(err, store.ErrInvalid) }

func TestPrepareValidatesNameSizeGroupAndExpiry(t *testing.T) {
	f := newFixture(t)
	past := t0.Add(-time.Hour)
	for name, in := range map[string]PrepareInput{
		"path in name":  {Filename: "a/b.txt", Size: 1},
		"backslash":     {Filename: `a\\b.txt`, Size: 1},
		"empty name":    {Filename: "", Size: 1},
		"dot dot":       {Filename: "..", Size: 1},
		"name too long": {Filename: strings.Repeat("a", 1025), Size: 1},
		"negative size": {Filename: "a", Size: -1},
		"over default":  {Filename: "a", Size: 100<<20 + 1},
		"unknown group": {Filename: "a", Size: 1, Group: "Gibt es nicht"},
		"past expiry":   {Filename: "a", Size: 1, Expires: &past},
		"title too big": {Filename: "a", Size: 1, Title: strings.Repeat("t", 1025)},
	} {
		if _, err := f.svc.Prepare(in); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.svc.Open() != 0 {
		t.Fatal("rejected requests left tickets behind")
	}
	if _, err := f.svc.Prepare(PrepareInput{Filename: "ok.bin", Size: 100 << 20}); err != nil {
		t.Fatalf("exactly the default limit must pass: %v", err)
	}
}

func TestLimitComesFromSettings(t *testing.T) {
	f := newFixture(t)
	if n, err := f.svc.MaxUpload(); err != nil || n != 100<<20 {
		t.Fatalf("default limit: %d %v", n, err)
	}
	if err := f.svc.SetMaxUpload(10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Prepare(PrepareInput{Filename: "a", Size: 11}); !isInvalid(err) {
		t.Fatalf("size above the lowered limit accepted: %v", err)
	}
	if err := f.svc.SetMaxUpload(300 << 20); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Prepare(PrepareInput{Filename: "a", Size: 200 << 20}); err != nil {
		t.Fatalf("raised limit not honoured: %v", err)
	}
	for _, bad := range []int64{0, -5, config.DefaultMaxFileSize + 1} {
		if err := f.svc.SetMaxUpload(bad); !isInvalid(err) {
			t.Errorf("limit %d accepted: %v", bad, err)
		}
	}
}

func TestLimitIsCappedByMaxFileSize(t *testing.T) {
	f := newFixture(t)
	f.svc.cfg.MaxFileSize = 50 << 20
	if n, _ := f.svc.MaxUpload(); n != 50<<20 {
		t.Fatalf("default not capped: %d", n)
	}
	if err := f.store.SetSetting(SettingName, []byte(`{"max_upload": 1073741824}`)); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.svc.MaxUpload(); n != 50<<20 {
		t.Fatalf("stored limit not capped: %d", n)
	}
}

func TestTicketIsOneTimeAndBoundToNameAndSize(t *testing.T) {
	f := newFixture(t)
	token := f.prepare(t, "bericht.pdf", 5)
	if _, err := f.svc.Init(token, "anders.pdf", 5, 0); !isInvalid(err) {
		t.Fatalf("different name accepted: %v", err)
	}
	if _, err := f.svc.Init(token, "bericht.pdf", 6, 0); !isInvalid(err) {
		t.Fatalf("different size accepted: %v", err)
	}
	if len(f.store.List("", "date", true, t0)) != 0 {
		t.Fatal("rejected init created an entry")
	}
	st, err := f.svc.Init(token, "bericht.pdf", 5, 0)
	if err != nil || st.Size != 5 || st.Offset != 0 || st.ChunkSize != config.ChunkSize {
		t.Fatalf("init: %#v %v", st, err)
	}
	again, err := f.svc.Init(token, "bericht.pdf", 5, 0)
	if err != nil || again.EntryID != st.EntryID || again.FileID != st.FileID {
		t.Fatalf("repeated init must resume, not duplicate: %#v %v", again, err)
	}
	if _, err := f.svc.Chunk(token, 0, 5, strings.NewReader("hallo")); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Complete(token)
	if err != nil || res.EntryID != st.EntryID {
		t.Fatalf("complete: %#v %v", res, err)
	}
	if _, err := f.svc.Init(token, "bericht.pdf", 5, 0); !errors.Is(err, ErrTicket) {
		t.Fatalf("consumed ticket allowed a second upload: %v", err)
	}
	if _, err := f.svc.Chunk(token, 5, 1, strings.NewReader("x")); !errors.Is(err, ErrTicket) {
		t.Fatalf("consumed ticket accepted a chunk: %v", err)
	}
	if res2, err := f.svc.Complete(token); err != nil || res2 != res {
		t.Fatalf("a repeated complete must return the same result: %#v %v", res2, err)
	}
	if entries := f.store.List("", "date", true, t0); len(entries) != 1 {
		t.Fatalf("expected one entry, got %d", len(entries))
	}
}

func TestEntryTakesGroupTitleAndExpiryFromTicket(t *testing.T) {
	f := newFixture(t)
	g, err := f.store.CreateGroup("Arbeit", t0)
	if err != nil {
		t.Fatal(err)
	}
	expires := t0.Add(7 * 24 * time.Hour)
	tk, err := f.svc.Prepare(PrepareInput{Filename: "log.txt", Size: 3, Group: " arbeit ", Title: "Server-Log", Expires: &expires})
	if err != nil || tk.GroupName != "Arbeit" {
		t.Fatalf("prepare: %#v %v", tk, err)
	}
	st, err := f.svc.Init(tk.Token, "log.txt", 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	e, err := f.store.Get(st.EntryID, t0)
	if err != nil || e.GroupID != g.ID || e.Title != "Server-Log" || e.Expires == nil || !e.Expires.Equal(expires) || e.Type != "files" {
		t.Fatalf("entry: %#v %v", e, err)
	}
}

func TestTicketExpires(t *testing.T) {
	f := newFixture(t)
	token := f.prepare(t, "a.bin", 1)
	f.now = t0.Add(30*time.Minute - time.Second)
	if _, err := f.svc.Init(token, "a.bin", 1, 0); err != nil {
		t.Fatalf("ticket must be valid for 30 minutes: %v", err)
	}
	// Activity keeps a started upload alive; the deadline slides with each chunk.
	f.now = t0.Add(50 * time.Minute)
	if _, err := f.svc.Chunk(token, 0, 1, strings.NewReader("x")); err != nil {
		t.Fatalf("chunk within the extended deadline: %v", err)
	}
	f.now = t0.Add(50*time.Minute + 30*time.Minute)
	if _, err := f.svc.Complete(token); !errors.Is(err, ErrTicket) {
		t.Fatalf("expired ticket accepted: %v", err)
	}
	other := f.prepare(t, "b.bin", 1)
	f.now = f.now.Add(31 * time.Minute)
	if _, err := f.svc.Init(other, "b.bin", 1, 0); !errors.Is(err, ErrTicket) {
		t.Fatalf("expired unused ticket accepted: %v", err)
	}
}

func TestUploadWithoutInitAndOffsetConflicts(t *testing.T) {
	f := newFixture(t)
	token := f.prepare(t, "a.bin", 4)
	if _, err := f.svc.Chunk(token, 0, 4, strings.NewReader("abcd")); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("chunk before init: %v", err)
	}
	if _, err := f.svc.Init(token, "a.bin", 4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Chunk(token, 2, 2, strings.NewReader("cd")); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("wrong offset: %v", err)
	}
	if _, err := f.svc.Complete(token); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("complete with missing bytes: %v", err)
	}
	st, err := f.svc.Status(token)
	if err != nil || st.Offset != 0 {
		t.Fatalf("status: %#v %v", st, err)
	}
}

func TestSizeLimitIsCheckedAgainAtInit(t *testing.T) {
	f := newFixture(t)
	token := f.prepare(t, "a.bin", 50<<20)
	if err := f.svc.SetMaxUpload(10 << 20); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Init(token, "a.bin", 50<<20, 0); !isInvalid(err) {
		t.Fatalf("lowered limit ignored at init: %v", err)
	}
}

func TestDeletedGroupFailsInit(t *testing.T) {
	f := newFixture(t)
	g, _ := f.store.CreateGroup("Weg", t0)
	tk, err := f.svc.Prepare(PrepareInput{Filename: "a", Size: 1, Group: "Weg"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Init(tk.Token, "a", 1, 0); !isInvalid(err) {
		t.Fatalf("init into a deleted group: %v", err)
	}
}

func TestWrongTicketsAreThrottled(t *testing.T) {
	f := newFixture(t)
	good := f.prepare(t, "a.bin", 1)
	for i := 0; i < maxFailures; i++ {
		if _, err := f.svc.Status("tu_falsch"); !errors.Is(err, ErrTicket) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := f.svc.Status("tu_falsch"); !errors.Is(err, ErrThrottled) {
		t.Fatalf("not throttled: %v", err)
	}
	if _, err := f.svc.Init(good, "a.bin", 1, 0); !errors.Is(err, ErrThrottled) {
		t.Fatalf("even valid tickets wait during the block: %v", err)
	}
	f.now = f.now.Add(failureWindow + time.Second)
	if _, err := f.svc.Init(good, "a.bin", 1, 0); err != nil {
		t.Fatalf("throttle did not lift: %v", err)
	}
}

func TestTooManyOpenTickets(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < maxTickets; i++ {
		f.prepare(t, "a.bin", 1)
	}
	if _, err := f.svc.Prepare(PrepareInput{Filename: "a.bin", Size: 1}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("ticket flood accepted: %v", err)
	}
	f.now = f.now.Add(time.Hour)
	if _, err := f.svc.Prepare(PrepareInput{Filename: "a.bin", Size: 1}); err != nil {
		t.Fatalf("expired tickets must make room: %v", err)
	}
}

func TestSweepRemovesAbandonedUploadsAndOrphans(t *testing.T) {
	f := newFixture(t)
	abandoned := f.prepare(t, "a.bin", 1)
	st, err := f.svc.Init(abandoned, "a.bin", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	active := f.prepare(t, "b.bin", 1)
	activeState, _ := f.svc.Init(active, "b.bin", 1, 0)
	if n, err := f.svc.Sweep(); err != nil || n != 0 {
		t.Fatalf("sweep removed live uploads: %d %v", n, err)
	}
	f.now = t0.Add(20 * time.Minute)
	if _, err := f.svc.Chunk(active, 0, 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(31 * time.Minute)
	n, err := f.svc.Sweep()
	if err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if _, err := f.store.Get(st.EntryID, f.now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("abandoned upload survived: %v", err)
	}
	if _, err := f.store.Get(activeState.EntryID, f.now); err != nil {
		t.Fatalf("active upload swept: %v", err)
	}
	// A restart forgets all tickets, so pending entries are orphans.
	restarted := New(f.store, f.svc.cfg, f.svc.log)
	restarted.SetClock(func() time.Time { return f.now })
	if n, err := restarted.Sweep(); err != nil || n != 1 {
		t.Fatalf("orphan sweep: %d %v", n, err)
	}
}

func TestOnlyTheHashIsKept(t *testing.T) {
	f := newFixture(t)
	token := f.prepare(t, "a.bin", 1)
	if !strings.HasPrefix(token, TokenPrefix) || len(token) < len(TokenPrefix)+43 {
		t.Fatalf("token should carry 256 bits: %q", token)
	}
	f.svc.mu.Lock()
	defer f.svc.mu.Unlock()
	for h := range f.svc.tickets {
		if strings.Contains(string(h[:]), token) || h != hash(token) {
			t.Fatal("tickets must be keyed by the hash of the token")
		}
	}
}

func TestUploadInlineUsesTheSameRulesAndCompletesAtOnce(t *testing.T) {
	f := newFixture(t)
	g, _ := f.store.CreateGroup("Arbeit", t0)
	open := f.prepare(t, "offen.bin", 1)
	if _, err := f.svc.Init(open, "offen.bin", 1, 0); err != nil {
		t.Fatal(err)
	}
	res, group, err := f.svc.UploadInline(PrepareInput{Filename: "klein.txt", Group: "arbeit"}, []byte("inhalt"))
	if err != nil || group != "Arbeit" || res.Size != 6 {
		t.Fatalf("inline upload: %#v %q %v", res, group, err)
	}
	e, err := f.store.Get(res.EntryID, t0)
	if err != nil || e.Pending || e.GroupID != g.ID || e.Title != "klein.txt" || !e.Files[0].Complete {
		t.Fatalf("entry: %#v %v", e, err)
	}
	if err := f.svc.SetMaxUpload(5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.UploadInline(PrepareInput{Filename: "klein.txt"}, []byte("sechs!")); !isInvalid(err) {
		t.Fatalf("settings limit ignored: %v", err)
	}
	if _, _, err := f.svc.UploadInline(PrepareInput{Filename: "x/y"}, []byte("a")); !isInvalid(err) {
		t.Fatalf("path in name: %v", err)
	}
	if n, err := f.svc.Sweep(); err != nil || n != 0 {
		t.Fatalf("a running ticket upload must survive: %d %v", n, err)
	}
}
