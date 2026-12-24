package recent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

var (
	den  = Target{Name: "den", Identity: "fixture-den"}
	hall = Target{Name: "hall", Identity: "fixture-hall"}
)

func fixture(t *testing.T) *Store {
	t.Helper()
	return New(t.TempDir())
}
func media() Source {
	return Source{Kind: "file", Ref: "/media/private/Some film.mp4"}
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func start(t *testing.T, s *Store, src Source) *Session {
	t.Helper()
	p, err := s.Session(src)
	must(t, err)
	return p
}
func snapshot(t *testing.T, s *Store) Snapshot {
	t.Helper()
	v, err := s.List(t.Context())
	must(t, err)
	return v
}
func confirm(t *testing.T, p *Session, target Target) {
	t.Helper()
	must(t, p.Confirm(t.Context(), target))
}
func enable(t *testing.T, s *Store) { t.Helper(); must(t, s.SetEnabled(t.Context(), true, false)) }

func TestRecentOptInAndConfirmedSessions(t *testing.T) {
	s := fixture(t)
	p := start(t, s, media())
	confirm(t, p, den)
	if got := snapshot(t, s); got.Enabled || len(got.Items) != 0 {
		t.Fatal("disabled history recorded a session")
	}
	if _, err := os.Stat(s.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled history created state on disk")
	}
	enable(t, s)
	confirm(t, p, den) // the confirmed play was while disabled
	if got := snapshot(t, s); !got.Enabled || len(got.Items) != 0 {
		t.Fatal("enabling recorded a previous play")
	}
	broadcast := start(t, s, media())
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("session preparation recorded a play")
	}
	confirm(t, broadcast, den)
	confirm(t, broadcast, den)
	confirm(t, broadcast, hall)
	confirm(t, broadcast, hall)
	rows := snapshot(t, s).Items
	if len(rows) != 2 || rows[0].Device != hall.Name || rows[1].Device != den.Name {
		t.Fatal("expected exactly one entry per confirmed broadcast member")
	}
	confirm(t, start(t, s, media()), den)
	rows = snapshot(t, s).Items
	if len(rows) != 3 || rows[0].ID == rows[2].ID || rows[0].Title != "Some film.mp4" {
		t.Fatal("repeat plays must be separate sessions with display titles")
	}
	if rows[0].ID == media().Ref || rows[0].ID == "" {
		t.Fatal("entry ID must be opaque")
	}
}

func TestRecentPrivateDisplayAndExactReplay(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	link := Source{Kind: "url", Ref: "https://viewer:secret@media.example.invalid/opaque?token=private-key#private-fragment",
		Title: "Watch https://viewer:secret@media.example.invalid/opaque?token=private-key"}
	first := start(t, s, link)
	confirm(t, first, den)
	confirm(t, start(t, s, Source{Kind: "url", Ref: link.Ref, Title: "The film private-key"}), hall)
	confirm(t, start(t, s, Source{Kind: "library", Ref: "library:cinema:internal-id", LibraryServer: "private-server", Title: "Episode\n\x1b[31m"}), den)
	rows := snapshot(t, s).Items
	if len(rows) != 3 || rows[0].Title != "Episode [31m" || rows[1].Title != "Online video" || rows[2].Title != "Online video" {
		t.Fatal("unsafe or missing display title")
	}
	raw, err := json.Marshal(rows)
	must(t, err)
	for _, private := range []string{"secret", "private-key", "media.example.invalid", "opaque", "private-fragment", "internal-id", "private-server", den.Identity} {
		if strings.Contains(string(raw), private) {
			t.Fatal("display leaked a private value")
		}
	}
	calls := 0
	play := func(_ context.Context, target Target, src Source) error {
		calls++
		if target != den || src.Ref != link.Ref || src.Kind != link.Kind {
			t.Fatal("replay did not preserve source and exact device")
		}
		return nil
	}
	for _, targets := range [][]Target{{{Name: "den2", Identity: den.Identity}}, {{Name: "den", Identity: "different-device"}}, {hall}, {den, den}} {
		if err := s.Replay(t.Context(), rows[2].ID, targets, play); !errors.Is(err, ErrTargetMissing) {
			t.Fatal("missing, renamed, changed or ambiguous device must require a choice")
		}
	}
	if calls != 0 {
		t.Fatal("missing target replayed to another device")
	}
	must(t, s.Replay(t.Context(), rows[2].ID, []Target{den, hall}, play))
	if calls != 1 {
		t.Fatal("replay did not call the confirmed exact target once")
	}
	if err := s.Replay(t.Context(), rows[2].ID, []Target{den}, func(context.Context, Target, Source) error {
		return errors.New(link.Ref)
	}); err == nil || strings.Contains(err.Error(), link.Ref) {
		t.Fatal("replay leaked a source in an error")
	}
	for path, mode := range map[string]os.FileMode{s.dir: 0o700, s.path(): 0o600, s.lockPath(): 0o600} {
		info, e := os.Stat(path)
		must(t, e)
		if info.Mode().Perm() != mode {
			t.Fatalf("state permissions %o, want %o", info.Mode().Perm(), mode)
		}
	}
}

func TestRecentDeleteDisableAndRetention(t *testing.T) {
	s := fixture(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	enable(t, s)
	first := start(t, s, media())
	confirm(t, first, den)
	old := snapshot(t, s).Items[0]
	now = now.Add(29 * 24 * time.Hour)
	second := start(t, s, media())
	confirm(t, second, hall)
	now = now.Add(24 * time.Hour)
	rows := snapshot(t, s).Items
	if len(rows) != 1 || rows[0].ID == old.ID {
		t.Fatal("30-day expiry did not prune an old entry")
	}
	contents, err := os.ReadFile(s.path())
	must(t, err)
	if strings.Contains(string(contents), old.ID) {
		t.Fatal("expired ID still on disk")
	}
	must(t, s.Remove(t.Context(), rows[0].ID))
	confirm(t, second, hall) // retries cannot re-create a deleted entry
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("retry recreated removed item")
	}
	confirm(t, start(t, s, media()), den)
	must(t, s.SetEnabled(t.Context(), false, false))
	confirm(t, start(t, s, media()), hall)
	if got := snapshot(t, s); got.Enabled || len(got.Items) != 1 {
		t.Fatal("disable should retain previous records and stop recording")
	}
	must(t, s.SetEnabled(t.Context(), false, true))
	if got := snapshot(t, s); got.Enabled || len(got.Items) != 0 {
		t.Fatal("disable with purge must remove saved records")
	}
	enable(t, s)
	confirm(t, start(t, s, media()), den)
	// An interrupted private write can leave a temp with stale records.
	temp := filepath.Join(s.dir, ".records.json.interrupted")
	must(t, os.WriteFile(temp, []byte("old private source"), 0o600))
	positions := filepath.Join(filepath.Dir(s.dir), "positions.json")
	must(t, os.WriteFile(positions, []byte("resume positions"), 0o600))
	must(t, s.Clear(t.Context()))
	if got := snapshot(t, s); !got.Enabled || len(got.Items) != 0 {
		t.Fatal("clear should keep recording enabled")
	}
	if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("clear left stale temp data")
	}
	if got, err := os.ReadFile(positions); err != nil || string(got) != "resume positions" {
		t.Fatal("recent clear changed independent resume positions")
	}
}

func TestRecentBounded(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	now := time.Now()
	s.now = func() time.Time { return now }
	for i := 0; i < maxEntries+4; i++ {
		confirm(t, start(t, s, Source{Kind: "file", Ref: fmt.Sprintf("/media/film-%03d.mp4", i)}), den)
		now = now.Add(time.Second)
	}
	rows := snapshot(t, s).Items
	if len(rows) != maxEntries || rows[len(rows)-1].Title != "film-004.mp4" {
		t.Fatal("history did not keep exactly the newest bounded entries")
	}
}

func TestRecentConcurrentWriters(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other := New(filepath.Dir(s.dir))
			p, err := other.Session(Source{Kind: "file", Ref: fmt.Sprintf("/media/film-%d.mp4", i)})
			if err == nil {
				err = p.Confirm(t.Context(), den)
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRecentProcess$")
			c.Env = append(os.Environ(), "RIMOKON_TEST_RECENT_CHILD="+filepath.Dir(s.dir))
			if err := c.Run(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	rows := snapshot(t, s).Items
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	slices.Sort(ids)
	if len(rows) != 16 || len(slices.Compact(ids)) != 16 {
		t.Fatalf("lost or duplicate concurrent writes: %d records", len(rows))
	}
}

func TestRecentProcess(t *testing.T) {
	dir := os.Getenv("RIMOKON_TEST_RECENT_CHILD")
	if dir == "" {
		return
	}
	s := New(dir)
	confirm(t, start(t, s, media()), den)
}

func TestRecentRefusesUnsafeState(t *testing.T) {
	for _, name := range []string{"directory link", "record link", "lock link", "corrupt record", "nonprivate record"} {
		t.Run(name, func(t *testing.T) {
			s := fixture(t)
			outside := filepath.Join(t.TempDir(), "unrelated")
			if name == "directory link" {
				must(t, os.Mkdir(outside, 0o700))
				must(t, os.Symlink(outside, s.dir))
				if err := s.SetEnabled(t.Context(), true, false); err == nil {
					t.Fatal("followed linked directory")
				}
				return
			}
			enable(t, s)
			must(t, os.WriteFile(outside, []byte("unrelated private data"), 0o600))
			switch name {
			case "record link":
				must(t, os.Remove(s.path()))
				must(t, os.Symlink(outside, s.path()))
			case "lock link":
				must(t, os.Remove(s.lockPath()))
				must(t, os.Symlink(outside, s.lockPath()))
			case "corrupt record":
				must(t, os.WriteFile(s.path(), []byte("private malformed data"), 0o600))
			case "nonprivate record":
				must(t, os.Chmod(s.path(), 0o644))
			}
			err := s.Clear(t.Context())
			if err == nil || strings.Contains(err.Error(), "private malformed data") {
				t.Fatal("unsafe state was accepted or exposed")
			}
			data, err := os.ReadFile(outside)
			must(t, err)
			if string(data) != "unrelated private data" {
				t.Fatal("history touched unrelated file")
			}
		})
	}
}

func TestRecentTitleDoesNotEchoPrivateURLParts(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	for _, tt := range []struct{ ref, title string }{
		{"https://media.example.invalid/watch?token=private;opaque", "private"},
		{"https://media.example.invalid/watch#access_token=private-fragment", "private-fragment"},
		{"https://media.example.invalid/p%61thsecret", "p%61thsecret"},
		{"https://media.example.invalid/watch?token=space%20secret", "Space\nsecret"},
		{"https://viewer:privatepass@media.example.invalid/watch", "Privatepass"},
	} {
		p := start(t, s, Source{Kind: "url", Ref: tt.ref, Title: tt.title})
		confirm(t, p, den)
		if got := snapshot(t, s).Items[0].Title; got != "Online video" {
			t.Fatal("private URL component reached display title")
		}
	}
	confirm(t, start(t, s, Source{Kind: "url", Ref: "https://media.example.invalid/watch", Title: "A moonlit scene"}), den)
	if got := snapshot(t, s).Items[0].Title; got != "A moonlit scene" {
		t.Fatal("ordinary metadata title was discarded")
	}
}

func TestRecentRejectsIncompleteNamedSources(t *testing.T) {
	s := fixture(t)
	for _, src := range []Source{
		{Kind: "file", Ref: "relative.mp4"},
		{Kind: "library", Ref: "library:", LibraryServer: "server"},
		{Kind: "library", Ref: "library:den:", LibraryServer: "server"},
		{Kind: "library", Ref: "library::film", LibraryServer: "server"},
		{Kind: "url", Ref: "https://"},
	} {
		if _, err := s.Session(src); !errors.Is(err, ErrInvalidSource) {
			t.Fatal("accepted source without sufficient replay identity")
		}
	}
	enable(t, s)
	p := start(t, s, media())
	if err := p.Confirm(t.Context(), Target{Name: "den", Identity: ""}); !errors.Is(err, ErrInvalidTarget) {
		t.Fatal("accepted target without identity")
	}
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("refusal created history")
	}
}

func TestRecentSessionConcurrentConfirmations(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	p := start(t, s, media())
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			target := den
			if i%2 != 0 {
				target = hall
			}
			if err := p.Confirm(t.Context(), target); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	rows := snapshot(t, s).Items
	if len(rows) != 2 || rows[0].Device == rows[1].Device {
		t.Fatal("concurrent member confirmations duplicated or lost a record")
	}
}

func TestRecentInvalidStoredEntryIDRefused(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	confirm(t, start(t, s, media()), den)
	id := snapshot(t, s).Items[0].ID
	data, err := os.ReadFile(s.path())
	must(t, err)
	// Old or edited data should not turn a source into a displayable ID.
	private := "https://media.example.invalid/link?token=private-key"
	must(t, os.WriteFile(s.path(), []byte(strings.Replace(string(data), id, private, 1)), 0o600))
	got, err := s.List(t.Context())
	if !errors.Is(err, ErrStorage) || len(got.Items) != 0 || strings.Contains(err.Error(), private) {
		t.Fatal("nonopaque ID was exposed")
	}
}

func TestRecentRetryAfterFailedWriteDoesNotRecordRetroactively(t *testing.T) {
	s := fixture(t)
	enable(t, s)
	// A failed read at confirmation makes the opt-in state unknown. A later
	// retry must not treat this earlier play as a fresh opt-in confirmation.
	valid, err := os.ReadFile(s.path())
	must(t, err)
	must(t, os.WriteFile(s.path(), []byte("corrupt"), 0o600))
	p := start(t, s, media())
	if err := p.Confirm(t.Context(), den); !errors.Is(err, ErrStorage) {
		t.Fatal("failed store access should be reported")
	}
	must(t, os.WriteFile(s.path(), valid, 0o600))
	confirm(t, p, den)
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("a late retry recorded a previously unrecordable confirmation")
	}
}

func TestRecentConfirmationPrecedingOptInIsIgnored(t *testing.T) {
	s := fixture(t)
	before := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return before }
	p := start(t, s, media())
	// Another process turns recording on after this confirmation's timestamp
	// but before its state mutation. It must not capture the earlier play.
	other := New(filepath.Dir(s.dir))
	other.now = func() time.Time { return before.Add(time.Second) }
	enable(t, other)
	confirm(t, p, den)
	if len(snapshot(t, s).Items) != 0 {
		t.Fatal("later opt-in recorded an earlier confirmation")
	}

	now := before.Add(2 * time.Second)
	s.now = func() time.Time { return now }
	confirm(t, start(t, s, media()), den)
	if len(snapshot(t, s).Items) != 1 {
		t.Fatal("a confirmation after opt-in was not recorded")
	}
}

func TestRecentOrderUsesConfirmationTime(t *testing.T) {
	s := fixture(t)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	enable(t, s)
	now = base.Add(2 * time.Second)
	confirm(t, start(t, s, media()), hall)
	// A prior event's write can complete after the newer event's write.
	now = base.Add(time.Second)
	confirm(t, start(t, s, media()), den)
	now = base.Add(3 * time.Second)
	rows := snapshot(t, s).Items
	if len(rows) != 2 || rows[0].Device != hall.Name || rows[0].PlayedAt.Before(rows[1].PlayedAt) {
		t.Fatal("recent order followed write order instead of confirmation time")
	}
}
