package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
)

// Every kind of TV with every variable that gives a TV another address for one command: which
// kind goes by which, in the commands, in what explain says of them, and in what cast --plan says.
func TestWhichAddressVariableEachKindGoesBy(t *testing.T) {
	const saved, other = "127.7.7.1", "127.7.7.2"
	variables := []string{"LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CAST_HOST", "CECTV_ADAPTER"}
	for _, c := range []struct{ kind, commands, casting string }{
		{"lg", "LGTV_HOST", "LGTV_HOST"},
		{"samsung", "SAMSUNGTV_HOST", "SAMSUNGTV_HOST"},
		{"androidtv", "ANDROIDTV_HOST", "ANDROIDTV_HOST"},
		{"chromecast", "CAST_HOST", "CAST_HOST"},
		{"dlna", "CAST_HOST", "CAST_HOST"},
		{"cec", "CECTV_ADAPTER", ""}, // casting goes by no adapter
	} {
		for _, variable := range variables {
			t.Run(c.kind+" "+variable, func(t *testing.T) {
				sandbox(t, "tv.den.kind = \""+c.kind+"\"\ntv.den.host = \""+saved+"\"\ndefault = \"den\"\n")
				for _, v := range variables {
					t.Setenv(v, "")
				}
				t.Setenv(variable, other)

				host, source, casting := saved, "configured", "configured"
				if variable == c.commands {
					host, source = other, variable
				}
				// CAST_HOST is the address to cast to, whatever the TV
				if variable == c.casting || variable == "CAST_HOST" {
					casting = variable
				}
				tv := config.NewDict()
				tv.Set("name", "den")
				tv.Set("kind", c.kind)
				tv.Set("host", saved)
				// what a firewall has to let in goes by the variable too, but for Samsung and Android TV
				from := saved
				if variable == c.commands && c.kind != "samsung" && c.kind != "androidtv" && c.kind != "cec" {
					from = other
				}
				if got := letIn(tv); !strings.HasPrefix(got, "there, let "+from+" reach ") {
					t.Errorf("a firewall: %q, want %s", got, from)
				}
				// and a scheduled command goes to the saved address, whatever the variables say
				restore, err := onlyScheduledEnv(tv, "tv")
				if err != nil {
					t.Fatal(err)
				}
				for _, v := range variables {
					want := ""
					if v == c.commands {
						want = saved
					}
					if got := os.Getenv(v); got != want {
						t.Errorf("a scheduled command: %s=%q, want %q", v, got, want)
					}
				}
				restore()
				// (off Linux, an HDMI-CEC TV has no commands)
				if c.kind != "cec" || runtime.GOOS == "linux" {
					if code, out, errs, _ := runBeam(t, "tv", "host"); code != 0 || strings.TrimSpace(out) != host || errs != "" {
						t.Errorf("tv host: exit %d, %q %q, want %s", code, out, errs, host)
					}
				}
				for _, e := range []struct {
					words []string
					want  string
				}{{[]string{"explain", "--json", "vol", "20"}, source}, {[]string{"cast", "--plan", "--json", "http://127.0.0.1/a.mp4"}, casting}} {
					_, out, errs, _ := runBeam(t, e.words...)
					var plan planning.Plan
					if err := json.Unmarshal([]byte(out), &plan); err != nil || len(plan.Targets) != 1 {
						t.Fatalf("%q: %q %q", e.words, out, errs)
					}
					if got := plan.Targets[0].AddressSource; got != e.want {
						t.Errorf("%q: the address is from %q, want %q", e.words, got, e.want)
					}
				}
				// and casting goes by CAST_HOST first, when both are set
				if variable == "CAST_HOST" {
					return
				}
				t.Setenv("CAST_HOST", "127.7.7.3")
				_, out, errs, _ := runBeam(t, "cast", "--plan", "--json", "http://127.0.0.1/a.mp4")
				if !strings.Contains(out, `"address_source":"CAST_HOST"`) {
					t.Errorf("with CAST_HOST too: %q %q", out, errs)
				}
			})
		}
	}
}

// The places that ask about the variable themselves, rather than have the TV's driver do it:
// each goes by its own and by none of the others.
func TestWhoAsksForWhichAddressVariable(t *testing.T) {
	const saved, other = "127.7.7.1", "127.7.7.2"
	tv, err := dlnasim.Start(dlnasim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	for _, c := range []struct {
		who, variable, address, conf string
		goesByIt                     func(t *testing.T) bool
	}{
		{"setup, before it pairs a Samsung TV", "SAMSUNGTV_HOST", other, "tv.den.kind = \"samsung\"\ntv.den.host = \"" + saved + "\"\n", func(t *testing.T) bool {
			var said bytes.Buffer
			b := &beam{stdout: io.Discard, stderr: &said}
			if err := b.pairNew(t.Context(), discover.Device{IP: saved, Kind: "samsung", Name: "Den"}, "den"); err == nil {
				t.Error("it paired")
			}
			return said.String() == "rimokon: SAMSUNGTV_HOST points at a different TV; unset it, then run rimokon setup again\n"
		}},
		{"setup, when it checks a DLNA TV", "CAST_HOST", tv.Host(), "tv.den.kind = \"dlna\"\ntv.den.host = \"" + saved + "\"\n", func(t *testing.T) bool {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			return (&beam{stdout: io.Discard, stderr: io.Discard}).answers(ctx, "den", io.Discard)
		}},
		{"a cast with an HDMI-CEC TV picked", "CAST_HOST", other, "", func(t *testing.T) bool {
			t.Setenv("BEAM_TV", "den")
			t.Setenv("BEAM_TV_KIND", "cec")
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "cast"), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			return (&beam{stdout: io.Discard, stderr: io.Discard}).casterWords(t.Context(), []string{"cast", "http://127.0.0.1/a.mp4"}) == 0
		}},
		{"the wireless screen's closing of Moonlight", "ANDROIDTV_HOST", other, "", func(t *testing.T) bool {
			tv, _ := androidScreen{drivenTV: drivenTV{cfg: device.Config{Kind: "androidtv", Name: "den", Host: saved}}}.BackgroundCloseTarget()
			return tv == ""
		}},
		{"a home with a speaker and no TV", "LGTV_HOST", other, "speaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"" + saved + "\"\n", func(t *testing.T) bool {
			_, out, _, _ := runBeam(t, "explain", "--json", "vol", "20")
			return !strings.Contains(out, `"role":"speaker"`)
		}},
	} {
		for _, variable := range []string{"", "LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CAST_HOST", "CECTV_ADAPTER"} {
			t.Run(c.who+"/"+variable, func(t *testing.T) {
				sandbox(t, c.conf)
				t.Setenv("CECTV_ADAPTER", "")
				t.Setenv("DLNA_PORT", "0")
				if variable != "" {
					t.Setenv(variable, c.address)
				}
				if got, want := c.goesByIt(t), variable == c.variable; got != want {
					t.Errorf("goes by it: %v, want %v", got, want)
				}
			})
		}
	}
}
