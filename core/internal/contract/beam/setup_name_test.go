//go:build linux || darwin

package beam

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func runSlug(t *testing.T, h *contract.Home, args ...string) string {
	t.Helper()
	var cmd *exec.Cmd
	if contract.InGo() {
		cmd = exec.Command(h.Path("install/bin/beam-core"), append([]string{"tvcommon", "slug"}, args...)...)
	} else {
		cmd = exec.Command(h.Path("bin/python3"), append([]string{"-B", h.Path("install/share/beam/tvcommon.py"), "slug"}, args...)...)
	}
	cmd.Env = []string{"HOME=" + h.Dir, "PATH=" + h.Path("bin"), "PYTHONDONTWRITEBYTECODE=1"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("slug %q failed: %v", args, err)
	}
	return string(out)
}

func TestSlug(t *testing.T) {
	t.Parallel()
	h := contract.New(t)

	t.Run("Baseline", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"Living Room!"}, "living_room"},
			{[]string{"", "dflt"}, "dflt"},
			{[]string{strings.Repeat("a", 30) + " b"}, strings.Repeat("a", 24)},
			{[]string{"__x__"}, "x"},
			{[]string{strings.Repeat("x", 23) + " y"}, strings.Repeat("x", 23)},
		} {
			if got := runSlug(t, h, c.args...); got != c.want+"\n" {
				t.Errorf("slug(%q) = %q, want %q", c.args, got, c.want+"\n")
			}
		}
	})

	t.Run("Folded", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"ÄÖ"}, "ao"},
			{[]string{"غرفة"}, "tv"},
			{[]string{"Küche"}, "kuche"},
			{[]string{"Salon d'été"}, "salon_d_ete"},
			{[]string{"ﬁlm ＴＶ"}, "film_tv"},
			{[]string{"Ǿ ŀ ŋ ǽ ſ ƒ Ǳ ǉ ǌ"}, "o_l_n_ae_s_f_dz_lj_nj"},
			{[]string{"📺 tv"}, "tv"},
		} {
			if got := runSlug(t, h, c.args...); got != c.want+"\n" {
				t.Errorf("slug(%q) = %q, want %q", c.args, got, c.want+"\n")
			}
		}
	})
}

func TestLookup_OldUnfoldedAndFoldedNames(t *testing.T) {
	t.Parallel()

	// TVs and speakers saved before accent folding (k_che for Küche, salon_d_t for Salon d'été,
	// caf for Café) still resolve by their original accented names, both in Go and in Python.
	t.Run("OldUnfoldedSlugs", func(t *testing.T) {
		t.Parallel()
		h := contract.New(t)
		h.Config(
			`BEAM_TV=salon_d_t`,
			`BEAM_TV_k_che="dlna 127.0.0.9"`,
			`BEAM_TV_salon_d_t="dlna 127.0.0.10"`,
			`BEAM_SPEAKER_caf="sonos 127.0.0.11"`,
		)
		h.Beam("use", "Küche").Want(0, "commands now go to k_che\n", "")
		h.Beam("-t", "Küche", "link", "Café").Want(0, "", "")
		conf, err := os.ReadFile(h.Path("config/beam/config"))
		must(t, err)
		if !strings.Contains(string(conf), `BEAM_TV_k_che='dlna 127.0.0.9 sonos=caf'`) {
			t.Errorf("config after link Café:\n%s", conf)
		}
		h.Beam("-t", "Küche", "link", "none").Want(0, "", "")
		h.Beam("use", "Salon d'été").Want(0, "commands now go to salon_d_t\n", "")
		h.Beam("use", "Küc").Want(0, "commands now go to k_che\n", "")
	})

	t.Run("FoldedSlugsAndPrecedence", func(t *testing.T) {
		t.Parallel()
		h := contract.New(t)
		h.Config(
			`BEAM_TV=salon_d_ete`,
			`BEAM_TV_kuche="dlna 127.0.0.9"`,
			`BEAM_TV_salon_d_ete="dlna 127.0.0.10"`,
			`BEAM_SPEAKER_cafe="sonos 127.0.0.11"`,
		)
		h.Beam("use", "Küche").Want(0, "commands now go to kuche\n", "")
		h.Beam("-t", "Küche", "link", "Café").Want(0, "", "")
		conf, err := os.ReadFile(h.Path("config/beam/config"))
		must(t, err)
		if !strings.Contains(string(conf), `BEAM_TV_kuche='dlna 127.0.0.9 sonos=cafe'`) {
			t.Errorf("config after link Café:\n%s", conf)
		}
		h.Beam("-t", "Küche", "link", "none").Want(0, "", "")
		h.Beam("use", "Salon d'été").Want(0, "commands now go to salon_d_ete\n", "")
		h.Beam("use", "Küc").Want(0, "commands now go to kuche\n", "")

		// When both old and folded names exist, the folded name wins for "Küche",
		// while exact "k_che" still picks the old entry.
		h.Config(
			`BEAM_TV=k_che`,
			`BEAM_TV_k_che="dlna 127.0.0.9"`,
			`BEAM_TV_kuche="dlna 127.0.0.10"`,
		)
		h.Beam("use", "Küche").Want(0, "commands now go to kuche\n", "")
		h.Beam("use", "k_che").Want(0, "commands now go to k_che\n", "")
	})
}

func TestSetup_NonASCIIOnATerminal(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	host := sim.Host()
	prompt := "name for LG webOS TV OLED55C1PVA (" + host + ")? (one word, like living_room) [lg] "

	runSetup := func(t *testing.T, steps [][2]string) (string, string) {
		t.Helper()
		_ = os.Remove(h.Path("config/beam/config"))
		_ = os.RemoveAll(h.Path("config/beam/keys"))
		tm := h.Terminal("setup", host)
		seen := map[string]int{}
		for _, step := range steps {
			want, answer := step[0], step[1]
			seen[want]++
			need := seen[want]
			deadline := time.Now().Add(20 * time.Second)
			for strings.Count(tm.Screen(), want) < need {
				if time.Now().After(deadline) {
					t.Fatalf("waited 20s for prompt %q (#%d); screen:\n%q", want, need, tm.Screen())
				}
				time.Sleep(20 * time.Millisecond)
			}
			tm.Type(answer + "\n")
		}
		r := tm.End()
		if r.Code != 0 {
			t.Fatalf("beam setup %s exited %d:\n%s", host, r.Code, tm.Screen())
		}
		conf, err := os.ReadFile(h.Path("config/beam/config"))
		must(t, err)
		return tm.Screen(), string(conf)
	}

	// Accented letters fold to plain a-z, the resulting name is shown before saving,
	// and typing the accented name afterwards still finds the TV (beam use / -t).
	out, conf := runSetup(t, [][2]string{{prompt, "Küche"}})
	if !strings.Contains(out, "using kuche (names are a-z, 0-9 and _)") {
		t.Errorf("expected folded notice for Küche, got:\n%s", out)
	}
	if !strings.Contains(conf, "BEAM_TV_kuche='lg "+host) || !strings.Contains(conf, "BEAM_TV=kuche\n") {
		t.Errorf("unexpected config for Küche:\n%s", conf)
	}
	h.Beam("use", "Küche").Want(0, "commands now go to kuche\n", "")
	h.Beam("-t", "Küche", "link", "none").Want(0, "", "")

	out, conf = runSetup(t, [][2]string{{prompt, "Salon d'été"}})
	if !strings.Contains(out, "using salon_d_ete (names are a-z, 0-9 and _)") {
		t.Errorf("expected folded notice for Salon d'été, got:\n%s", out)
	}
	if !strings.Contains(conf, "BEAM_TV_salon_d_ete='lg "+host) || !strings.Contains(conf, "BEAM_TV=salon_d_ete\n") {
		t.Errorf("unexpected config for Salon d'été:\n%s", conf)
	}

	// Arabic and Chinese names leave nothing of a-z/0-9: asked again instead of falling back to lg.
	for _, c := range [][2]string{{"غرفة", "den"}, {"客厅", "living"}} {
		out, conf = runSetup(t, [][2]string{
			{prompt, c[0]},
			{"names are a-z, 0-9 and _; pick another name", c[1]},
		})
		if !strings.Contains(conf, "BEAM_TV_"+c[1]+"='lg "+host) || !strings.Contains(conf, "BEAM_TV="+c[1]+"\n") {
			t.Errorf("unexpected config for %q -> %q:\n%s\nscreen:\n%s", c[0], c[1], conf, out)
		}
	}

	// Mixed names and emoji that drop characters ask before saving; saying no lets you pick another.
	out, conf = runSetup(t, [][2]string{
		{prompt, "TV 客厅"},
		{"names are a-z, 0-9 and _; use tv? [y/N] ", "n"},
		{prompt, "📺 tv"},
		{"names are a-z, 0-9 and _; use tv? [y/N] ", "n"},
		{prompt, "غرفة 1"},
		{"names are a-z, 0-9 and _; use 1? [y/N] ", "y"},
	})
	if !strings.Contains(conf, "BEAM_TV_1='lg "+host) || !strings.Contains(conf, "BEAM_TV=1\n") {
		t.Errorf("unexpected config for mixed/emoji:\n%s\nscreen:\n%s", conf, out)
	}
}
