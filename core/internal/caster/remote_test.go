package caster

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

func TestRemoteCannotOpenMediaDoor(t *testing.T) {
	t.Setenv(route.Selected, "127.0.0.1")
	s := new(Server)
	if url, release, err := s.Open("127.0.0.1", []string{"127.0.0.1"}); err != route.ErrMedia || url != "" || release != nil {
		if release != nil {
			release()
		}
		t.Fatalf("opened a listener: %s %v", url, err)
	}
}

func roomRoutes(t *testing.T, conf string) {
	t.Helper()
	h := newHome(t)
	t.Setenv("HOME", h.dir)
	t.Setenv("XDG_CONFIG_HOME", h.path("config"))
	t.Setenv("XDG_STATE_HOME", h.path("state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("BEAM_TV", "den")
	t.Setenv("CAST_HOST", "")
	t.Setenv(route.Selected, "")
	t.Setenv(route.Local, "")
	h.write("config/beam/config.toml", conf, 0600)
}

func TestRemoteGroupLeavesCastableMembers(t *testing.T) {
	roomRoutes(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nremote=true\n[tv.hall]\nkind='dlna'\nhost='127.0.0.2'\n")
	for _, names := range []string{"", "den,hall", "den"} {
		var log bytes.Buffer
		c := &command{stderr: &log}
		var to *string
		if names != "" {
			to = &names
		}
		m, skipped, err := c.group(to)
		if !strings.Contains(log.String(), "skipping den: it's reached over a remote route") {
			t.Errorf("no clear reason: %v %s", err, log.String())
		}
		if names == "den" {
			if err == nil {
				t.Fatal("empty broadcast started")
			}
			continue
		}
		if err != nil || len(m) != 1 || len(skipped) != 1 || py.AsObject(m[0]).Get("name") != "hall" || py.AsObject(skipped[0]).Get("name") != "den" {
			t.Errorf("home TV lost: %v %v %v", m, skipped, err)
		}
	}
}

func TestRemoteMemberDoesNotPoisonSharedVideo(t *testing.T) {
	roomRoutes(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nremote=true\n[tv.hall]\nkind='dlna'\nhost='127.0.0.2'\n")
	f := &format{}
	f.once.Do(func() {}) // a home member has already prepared this copy
	g := &broadcast{ctx: t.Context(), formats: map[bool]*format{false: f}}
	a := &member{g: g, name: "den", host: "127.0.0.1"}
	b := &member{g: g, name: "hall", host: "127.0.0.2"}
	g.members = []*member{a, b}
	if _, err := g.ready(false, func(string) {}); err != nil {
		t.Fatal("blocked the ready home copy", err)
	}
	if err := a.begin(); err != route.ErrMedia {
		t.Fatalf("changed route did not stop just its own member: %v", err)
	}
}

func TestRemoteReceiverUsesCurrentSavedChoiceAtTheDoor(t *testing.T) {
	roomRoutes(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nremote=false\n[tv.hall]\nkind='lg'\nhost='127.0.0.2'\nremote=true\n")
	t.Setenv(route.Selected, "127.0.0.1")
	if !remoteReceiver("hall", "127.0.0.2") || remoteReceiver("den", "127.0.0.1") {
		t.Fatal("wrong route for one member")
	}
	s := new(Server)
	if _, done, err := s.openFor("den", "127.0.0.1", "127.0.0.1", []string{"127.0.0.1"}); err == route.ErrMedia {
		t.Fatal("caster kept last selection from the process that started it")
	} else if done != nil {
		done()
	}
}

func TestRemoteYouTubeHandedToCastApp(t *testing.T) {
	roomRoutes(t, "[tv.den]\nkind='chromecast'\nhost='127.0.0.1'\nremote=true\n")
	was := oembed
	oembed = "http://127.0.0.1:9/?"
	defer func() { oembed = was }()
	const link = "https://youtu.be/dQw4w9WgXcQ?t=70"
	c := &command{stderr: io.Discard}
	for _, cmd := range []string{"play", "add"} {
		for _, bad := range [][]string{{link, "--transcode"}, {link, "https://example.invalid/video"}, {"https://youtu.be/"}} {
			if _, _, err := c.parse(cmd, bad); err != route.ErrMedia {
				t.Fatalf("opened local path for %q: %v", bad, err)
			}
		}
		_, opts, err := c.parse(cmd, []string{link})
		if err != nil {
			t.Error(cmd, err)
			continue
		}
		if cmd == "play" {
			k := newTable(t)
			k.tvs["127.0.0.1"] = k.tvs["192.0.2.1"]
			k.prep.visit = nowhere
			k.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
				return nil, errors.New("unexpected stream lookup")
			}
			s := k.plays(opts, link)
			if s.last.app != "dQw4w9WgXcQ" || s.last.url != "" || k.on.mode != "app" || k.pos.at != 70 {
				t.Fatal("did not hand off a YouTube ID to the receiver")
			}
			s.refuse = errors.New("simulated app refusal")
			k.do("play", opts, link)
			k.settle()
			if k.state != "error" || !strings.Contains(k.message, "remote = false") {
				t.Errorf("app failure would start a media relay: %q %s", k.state, k.message)
			}

		}
	}
}

// A TV on a remote route can't fetch from here, so a video isn't moved there: said before either TV is asked.
func TestAMoveToARemoteTVIsRefusedAtOnce(t *testing.T) {
	roomRoutes(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[tv.hall]\nkind='dlna'\nhost='127.0.0.2'\nremote=true\n")
	p := &queuePlayer{tv: tv{name: "den", host: "127.0.0.1", via: "dlna"}}
	if _, err := p.targets("den", "hall"); err != route.ErrMedia {
		t.Errorf("a remote TV: %v", err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte("[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[tv.hall]\nkind='dlna'\nhost='127.0.0.2'\nremote=false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.targets("den", "hall"); err != nil {
		t.Errorf("one at home: %v", err)
	}
}
