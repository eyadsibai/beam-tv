//go:build linux || darwin

package settings

// These cases were in tests/contract/test_beam_settings_go.py. The ordinary
// settings contract's loopback hosts stand in for its original TEST-NET hosts.

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/pelletier/go-toml/v2"
)

func TestInTheLog_ACurrentTVThatsGone(t *testing.T) {
	h := newHome(t)
	h.write("default = 'a'\nlog.debug = true\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n", nil)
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
	h.write("[tv.scenes]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.film]\nkind = 'lg'\nhost = '127.0.0.21'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.22'\n", nil)
	h.mkdir("config/beam/scenes", 0o700)
	h.File("config/beam/scenes/film", "use b\n", 0o600)
	for _, first := range []string{"scenes", "film"} {
		r := h.Beam(first, "tvs")
		if r.Code != 0 || strings.Contains(r.Out, "127.0.0.") {
			t.Errorf("%s tvs: exit %d, %q, %q", first, r.Code, r.Out, r.Err)
		}
	}
	if !slices.Contains(h.lines(configFile), "default = 'b'") {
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
				fmt.Fprintf(&text, "[tv.t%d]\nkind = 'lg'\nhost = '127.0.0.%d'\n", i, i+20)
			}
			text.WriteString("[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n")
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
					if !strings.HasSuffix(seen, "\n") {
						t.Fatalf("reader saw a partial file: %q", seen)
					}
					if where == configFile {
						// Validate the captured bytes themselves so a second read cannot
						// hide a partial document containing all the table headers.
						type tv struct {
							Kind    string `toml:"kind"`
							Host    string `toml:"host"`
							Speaker string `toml:"speaker"`
						}
						var doc struct {
							TVs      map[string]tv `toml:"tv"`
							Speakers map[string]tv `toml:"speaker"`
						}
						if err := toml.Unmarshal([]byte(seen), &doc); err != nil || len(doc.TVs) != n || doc.Speakers["arc"].Host != "127.0.0.60" {
							t.Fatalf("reader saw a partial config: %q (%v)", seen, err)
						}
						for i := range n {
							entry := doc.TVs[fmt.Sprintf("t%d", i)]
							if entry.Kind != "lg" || entry.Host != fmt.Sprintf("127.0.0.%d", i+20) || entry.Speaker != "" && entry.Speaker != "arc" {
								t.Fatalf("reader saw a partial TV: %q", seen)
							}
						}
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
				if where == configFile {
					want = fmt.Sprintf("[tv.t%d]\nkind = 'lg'\nhost = '127.0.0.%d'\nspeaker = 'arc'\n", i, i+20)
				}
				if where == configFile && !strings.Contains(strings.Join(lines, "\n")+"\n", want) || where == learnedFile && !slices.Contains(lines, want) {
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
	h.Beam("tvs", "--yaml").Want(2, "", "beam: usage: rimokon tvs [--json]\n")
	h.Beam("speakers", "arc").Want(2, "", "beam: usage: rimokon speakers [--json]\n")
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
	h.File(configFile, "# one\ndefault = 'a'\nenvironment.X = \xe9t\xe9\n", 0o600)
	h.Beam("use", "a").Want(2, "", "beam: can't read "+h.Path(configFile)+": it isn't UTF-8 text (byte 0xe9 on line 3)\n")
	h.write("", ptr("\xff"))
	h.Beam("tvs").Want(2, "", "beam: can't read "+h.Path(learnedFile)+": it isn't UTF-8 text (byte 0xff on line 1)\n")
}

func TestForget_ALearnedTVGoesFromBothFiles(t *testing.T) {
	h := newHome(t)
	const learned = "BEAM_TV_den=\"lg 127.0.0.50\"\nBEAM_TV=den\nX=1\n"
	h.write("cast.dlna_port = 1\n", ptr(learned))
	h.Beam("forget", "den").Want(0, "forgot den\n", "")
	h.wantConf("cast.dlna_port = 1\n")
	if got := h.read(learnedFile); got != "X=1\n" {
		t.Errorf("learned = %q", got)
	}
	h.write("[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.51'\n", ptr(learned))
	h.Beam("forget", "den").Want(0, "forgot den\n", "")
	h.wantConf("default = 'a'\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n")
	if got := h.read(learnedFile); got != "BEAM_TV=den\nX=1\n" {
		t.Errorf("learned = %q", got)
	}
}

func TestLink_ALearnedLinkGoes(t *testing.T) {
	h := newHome(t)
	const learned = "BEAM_TV_den=\"lg 127.0.0.50 speaker=arc mac=aa:bb:cc:dd:ee:ff\"\n"
	h.write("[tv.den]\nkind = 'lg'\nhost = '127.0.0.50'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n", ptr(learned))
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
	h.write("[tv.a]\nkind = 'betamax'\nhost = '127.0.0.20'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n", nil)
	h.Beam("link", "arc").Want(0, "", "")
	h.Beam("use", "b").Want(0, "commands now go to b\n", "")
	h.Beam("forget", "a").Want(0, "forgot a\n", "")
	h.wantConf("default = 'b'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n")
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
	h.write("environment.X = $(exit 3)\n", ptr(""))
	h.File(logFile, line, 0o600)
	h.Beam("logs").Want(0, line, "")
}
