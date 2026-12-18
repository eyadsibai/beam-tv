//go:build linux || darwin

package settings

// These cases were in tests/contract/test_beam_settings_go.py. The ordinary
// settings contract's loopback hosts stand in for its original TEST-NET hosts.

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestInTheLog_ACurrentTVThatsGone(t *testing.T) {
	h := newHome(t)
	h.write("BEAM_LOG_DEBUG=1\nBEAM_TV=a\nBEAM_TV_b='lg 127.0.0.21'\n", nil)
	r := h.Beam("link", "den")
	if r.Code == 0 {
		t.Fatal("a missing TV was accepted")
	}
	log := h.read(logFile)
	if strings.Contains(log, "known") || !strings.Contains(log, "(tv a, ") {
		t.Errorf("log = %q", log)
	}
}

func TestAFirstWordThatsACommandOrAScene(t *testing.T) {
	h := newHome(t)
	h.write("BEAM_TV_scenes='lg 127.0.0.20'\nBEAM_TV_film='lg 127.0.0.21'\nBEAM_TV_b='lg 127.0.0.22'\n", nil)
	h.mkdir("config/beam/scenes", 0o700)
	h.File("config/beam/scenes/film", "use b\n", 0o600)
	for _, first := range []string{"scenes", "film"} {
		r := h.Beam(first, "tvs")
		if r.Code != 0 || strings.Contains(r.Out, "127.0.0.") {
			t.Errorf("%s tvs: exit %d, %q, %q", first, r.Code, r.Out, r.Err)
		}
	}
	if !slices.Contains(h.lines(configFile), "BEAM_TV=b") {
		t.Errorf("config = %q", h.conf())
	}
}

func TestLink_ASpeakerPickedThatsGone(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.Beam("-s", "nowhere", "link", "none").Want(2, "", "beam: no speaker called 'nowhere' (known: arc, den)\n")
	h.wantConf(usual)
}

func TestPublicSettingsCommandsAtOnce(t *testing.T) {
	const n = 24
	for _, where := range []string{configFile, learnedFile} {
		t.Run(where, func(t *testing.T) {
			h := newHome(t)
			var text strings.Builder
			for i := range n {
				fmt.Fprintf(&text, "BEAM_TV_t%d=\"lg 127.0.0.%d\"\n", i, i+20)
			}
			text.WriteString("BEAM_SONOS_arc=127.0.0.60\n")
			mode := os.FileMode(0o640)
			if where == configFile {
				h.File(configFile, text.String(), mode)
			} else {
				h.readOnly(text.String(), nil)
				mode = 0o644
			}
			ps := make([]*contract.Process, n)
			for i := range n {
				ps[i] = h.Start("-t", fmt.Sprintf("t%d", i), "link", "arc")
				ps[i].CloseInput()
			}
			h.Within(60*time.Second, "all settings changes", func() bool {
				if h.exists(where) {
					seen := h.read(where)
					if !strings.HasSuffix(seen, "\n") || where == configFile && strings.Count(seen, "BEAM_TV_t") != n {
						t.Fatalf("reader saw a partial file: %q", seen)
					}
				}
				return !slices.ContainsFunc(ps, func(p *contract.Process) bool { return !p.Ended() })
			})
			for _, p := range ps {
				p.Wait().Want(0, "", "")
			}
			lines := h.lines(where)
			for i := range n {
				want := fmt.Sprintf("BEAM_TV_t%d='lg 127.0.0.%d sonos=arc'", i, i+20)
				if !slices.Contains(lines, want) {
					t.Errorf("missing %q in %q", want, lines)
				}
			}
			if got := h.mode(where); got != mode {
				t.Errorf("mode = %o, want %o", got, mode)
			}
			for _, dir := range []string{"config/beam", "state/beam"} {
				files, err := os.ReadDir(h.Path(dir))
				must(t, err)
				for _, file := range files {
					if strings.HasPrefix(file.Name(), ".") {
						t.Errorf("left a half-written file: %s/%s", dir, file.Name())
					}
				}
			}
		})
	}
}

func TestSettingsListsExactUsage(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.Beam("tvs", "--yaml").Want(2, "", "beam: usage: beam tvs [--json]\n")
	h.Beam("speakers", "arc").Want(2, "", "beam: usage: beam speakers [--json]\n")
}

func TestSettingsCommandsNameAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	h := newHome(t)
	h.write(usual, ptr(""))
	for _, file := range []string{configFile, learnedFile} {
		must(t, os.Chmod(h.Path(file), 0o200))
		for _, args := range [][]string{{"tvs", "--json"}, {"use", "bed2"}, {"forget", "bed2"}, {"link", "den"}} {
			h.Beam(args...).Want(1, "", "beam: can't read "+h.Path(file)+": permission denied\n")
		}
		must(t, os.Chmod(h.Path(file), 0o600))
	}
	h.wantConf(usual)
}

func TestSettingsCommandsLocateInvalidUTF8(t *testing.T) {
	h := newHome(t)
	h.File(configFile, "# one\nBEAM_TV=a\nX=\xe9t\xe9\n", 0o600)
	h.Beam("use", "a").Want(2, "", "beam: can't read "+h.Path(configFile)+": it isn't UTF-8 text (byte 0xe9 on line 3)\n")
	h.write("", ptr("\xff"))
	h.Beam("tvs").Want(2, "", "beam: can't read "+h.Path(learnedFile)+": it isn't UTF-8 text (byte 0xff on line 1)\n")
}

func TestForget_ALearnedTVGoesFromBothFiles(t *testing.T) {
	h := newHome(t)
	const learned = "BEAM_TV_den=\"lg 127.0.0.50\"\nBEAM_TV=den\nX=1\n"
	h.write("DLNA_PORT=1\n", ptr(learned))
	h.Beam("forget", "den").Want(0, "forgot den\n", "")
	h.wantConf("DLNA_PORT=1\n")
	if got := h.read(learnedFile); got != "X=1\n" {
		t.Errorf("learned = %q", got)
	}
	h.write("BEAM_TV_a=\"lg 127.0.0.20\"\nBEAM_TV_den=\"lg 127.0.0.51\"\n", ptr(learned))
	h.Beam("forget", "den").Want(0, "forgot den\n", "")
	h.wantConf("BEAM_TV_a=\"lg 127.0.0.20\"\nBEAM_TV=a\n")
	if got := h.read(learnedFile); got != "BEAM_TV=den\nX=1\n" {
		t.Errorf("learned = %q", got)
	}
}

func TestLink_ALearnedLinkGoes(t *testing.T) {
	h := newHome(t)
	const learned = "BEAM_TV_den=\"lg 127.0.0.50 speaker=arc mac=aa:bb:cc:dd:ee:ff\"\n"
	h.write("BEAM_TV_den=\"lg 127.0.0.50\"\nBEAM_SONOS_arc=127.0.0.60\n", ptr(learned))
	h.Beam("link", "arc").Want(0, "", "")
	if got := h.read(learnedFile); got != learned {
		t.Errorf("learned = %q", got)
	}
	h.Beam("link", "none").Want(0, "", "")
	if r := h.Beam("tvs"); r.Code != 0 || strings.Contains(r.Out, "arc") {
		t.Errorf("tvs: exit %d, %q", r.Code, r.Out)
	}
	if got := h.read(learnedFile); got != "BEAM_TV_den='lg 127.0.0.50 mac=aa:bb:cc:dd:ee:ff'\n" {
		t.Errorf("learned = %q", got)
	}
}

func TestForget_ATVOfAnUnknownKind(t *testing.T) {
	h := newHome(t)
	h.write("BEAM_TV_a=\"betamax 127.0.0.20\"\nBEAM_TV_b=\"lg 127.0.0.21\"\nBEAM_SONOS_arc=127.0.0.60\n", nil)
	h.Beam("link", "arc").Want(0, "", "")
	h.Beam("use", "b").Want(0, "commands now go to b\n", "")
	h.Beam("forget", "a").Want(0, "forgot a\n", "")
	h.wantConf("BEAM_TV_b=\"lg 127.0.0.21\"\nBEAM_SONOS_arc=127.0.0.60\nBEAM_TV=b\n")
}

func TestOldLayout_ASavedTVThatIsntAnObject(t *testing.T) {
	for _, text := range []string{"[]", "{bad", "null"} {
		t.Run(text, func(t *testing.T) {
			h := newHome(t)
			h.old("media/config", "MEDIA_SONOS=127.0.0.40\n")
			h.old("lgtv/config.json", text)
			h.Beam("speakers").Want(0, "  sonos          sonos      127.0.0.40\n", h.movedSaid())
		})
	}
}

func TestOldLayout_ScenesAndExistingKeyKeepMetadata(t *testing.T) {
	h := fresh(t)
	film := h.old("media/scenes/film", "tv on\n")
	h.old("lgtv/config.json", `{"host": "127.0.0.20"}`)
	h.old("lgtv/client-key", "OLD")
	h.old("beam/keys/lg.lg-client-key", "PAIRED SINCE")
	when := time.Unix(1_700_000_000, 0)
	must(t, os.Chmod(h.Path(film), 0o640))
	must(t, os.Chtimes(h.Path(film), when, when))
	h.Beam("tvs").Want(0, "* lg             lg         127.0.0.20\n", h.movedSaid())
	copied := "config/beam/scenes/film"
	fi, err := os.Stat(h.Path(copied))
	must(t, err)
	if h.read(copied) != "tv on\n" || fi.Mode().Perm() != 0o640 || fi.ModTime().Unix() != when.Unix() || h.read(keys+"/lg.lg-client-key") != "PAIRED SINCE" {
		t.Errorf("copied scene or existing key changed: mode %o, mtime %v", fi.Mode(), fi.ModTime())
	}
}

func oldLG(t *testing.T) *home {
	t.Helper()
	h := fresh(t)
	h.old("lgtv/config.json", `{"host": "127.0.0.20"}`)
	return h
}

func requireUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
}

func TestOldLayout_AnUnreadableConfigIsTriedAgain(t *testing.T) {
	requireUnprivileged(t)
	h := oldLG(t)
	old := h.old("media/config", "MEDIA_SONOS=127.0.0.60\n")
	h.old("media/scenes/film", "tv on\n")
	h.write("BEAM_TV_a=\"lg 127.0.0.21\"\nBEAM_TV_b=\"lg 127.0.0.22\"\n", nil)
	must(t, os.Chmod(h.Path(old), 0))
	said := "beam: can't read " + h.Path(old) + ", so your settings from before Beam aren't moved yet. Before anything else, make it readable (chmod u+r) or, if you don't need them, remove it\n"
	h.Beam("tvs").Want(0, "* a              lg         127.0.0.21\n  b              lg         127.0.0.22\n", said)
	h.Beam("use", "b").Want(0, "commands now go to b\n", said)
	if h.exists("state/beam/migrated") || h.exists("config/beam/scenes") {
		t.Error("migration was marked complete or copied scenes before config was readable")
	}
	must(t, os.Chmod(h.Path(old), 0o600))
	h.Beam("speakers").Want(0, "  sonos          sonos      127.0.0.60\n", h.movedSaid())
	if got := h.read("config/beam/scenes/film"); got != "tv on\n" {
		t.Errorf("scene = %q", got)
	}
}

func TestOldLayout_AnUnreadableConfigWithNothingElse(t *testing.T) {
	requireUnprivileged(t)
	h := oldLG(t)
	old := h.old("media/config", "MEDIA_SONOS=127.0.0.60\n")
	must(t, os.Chmod(h.Path(old), 0))
	h.Beam("tvs").Want(1, "", "beam: open "+h.Path(old)+": permission denied\n")
	if h.exists(configFile) || h.exists("state/beam/migrated") {
		t.Error("migration copied config or was marked complete")
	}
}

const migratedTV = "* lg             lg         127.0.0.20\n"

func TestOldLayout_AnUnreadableScenesFolder(t *testing.T) {
	requireUnprivileged(t)
	h := oldLG(t)
	h.old("media/scenes/film", "tv on\n")
	dir := h.Path("config/media/scenes")
	must(t, os.Chmod(dir, 0))
	t.Cleanup(func() { must(t, os.Chmod(dir, 0o700)) })
	h.Beam("tvs").WantMatch(0, regexp.QuoteMeta(migratedTV), `(?s)`+regexp.QuoteMeta("beam: can't read "+dir+", so it isn't copied; ")+`.*`)
	h.Beam("tvs").Want(0, migratedTV, "")
}

func TestOldLayout_UnreadableScenesAreLeftOut(t *testing.T) {
	requireUnprivileged(t)
	h := oldLG(t)
	for _, name := range []string{"a", "b", "c", "more/d", "more/e"} {
		h.old("media/scenes/"+name, "tv on\n")
	}
	old := h.Path("config/media/scenes")
	for _, name := range []string{"b", "more/d"} {
		must(t, os.Chmod(h.Path("config/media/scenes", name), 0))
	}
	scenes := h.Path("config/beam/scenes")
	said := "beam: can't read " + old + "/b, " + old + "/more/d, so it isn't copied; to keep it, copy it into " + scenes + " yourself\n"
	h.Beam("tvs").Want(0, migratedTV, said+h.movedSaid())
	for dir, want := range map[string][]string{
		"config/beam/scenes": {"a", "c", "more"}, "config/beam/scenes/more": {"e"}, "config/beam": {"config", "scenes"},
	} {
		entries, err := os.ReadDir(h.Path(dir))
		must(t, err)
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: %v, want %v", dir, names, want)
		}
	}
	h.Beam("tvs").Want(0, migratedTV, "")
}

func TestLogs_AnInputLineThatNeverEnds(t *testing.T) {
	h := newHome(t)
	for _, text := range []string{"word ", "0", "a/"} {
		h.remove(logFile)
		p := h.Start("log", "plugin", "WARN", "--stdin")
		p.Write(strings.Repeat(text, 4096)[:4096])
		// Deliberately no EOF or newline. The child must finish after 4096 characters.
		h.Within(10*time.Second, "log to stop reading", p.Ended)
		p.Wait().Want(0, "", "")
		if lines := h.lines(logFile); len(lines) != 1 {
			t.Errorf("log contains %d lines for %q", len(lines), text)
		}
	}
}

func TestLogs_WithNonplainSettings(t *testing.T) {
	h := newHome(t)
	const line = "2026-12-11T10:00:00.000+0000 cast INFO [7] hello\n"
	h.write("X=$(exit 3)\n", ptr(""))
	h.File(logFile, line, 0o600)
	h.Beam("logs").Want(0, line, "")
}
