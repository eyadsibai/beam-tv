package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// shelfTV lists these apps, and notes what's opened.
type shelfTV struct {
	startupTV
	apps   []device.App
	opened []string
}

func (s *shelfTV) Apps(context.Context) ([]device.App, error) { return s.apps, nil }
func (s *shelfTV) Launch(_ context.Context, a device.App, _ device.Params) error {
	s.opened = append(s.opened, a.ID)
	return nil
}

// videoTV plays YouTube, as every LG, Samsung and Roku does.
type videoTV struct {
	fakeDriver
	tv *shelfTV
	at []int // the volume when each video began
}

func (d *videoTV) Host(context.Context) (string, error) { return "127.0.0.1", nil }

func (d *videoTV) PlayYouTube(_ context.Context, id string, _ func(string)) error {
	d.tv.opened = append(d.tv.opened, id)
	d.at = append(d.at, d.tv.level)
	return nil
}

func savedShowsOn(t *testing.T, toml string, listed ...device.App) (*command, *videoTV, *bytes.Buffer) {
	t.Helper()
	sleepHome(t, toml)
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	tv := &shelfTV{startupTV: startupTV{t: t, level: 40}, apps: listed}
	d, said := &videoTV{fakeDriver: fakeDriver{s: tv}, tv: tv}, &bytes.Buffer{}
	return &command{beam: &beam{stdout: said, stderr: said, settings: settings}, drv: d, kind: "lg"}, d, said
}

// beam app takes an app with the words in its name. A saved show's button opens its own service or nothing.
func TestAShowNeverOpensAnAppWithTheServicesNameInIt(t *testing.T) {
	const film = "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[show.film]\nservice='Plex'\nid='a_film'\n"
	dash, plex := device.App{ID: "com.example.dash", Name: "Plex Dash"}, device.App{ID: "cdp-30", Name: "Plex"}
	c, d, said := savedShowsOn(t, film, dash)
	if code := c.show(t.Context(), []string{"film"}); code == 0 || len(d.tv.opened) != 0 {
		t.Errorf("exit %d, opened %q: %s", code, d.tv.opened, said)
	}
	for _, listed := range [][]device.App{{dash, plex}, {dash, {ID: "cdp-30", Name: "بلكس"}}} {
		c, d, said = savedShowsOn(t, film, listed...)
		if code := c.show(t.Context(), []string{"film"}); code != 0 || len(d.tv.opened) != 1 || d.tv.opened[0] != "cdp-30" {
			t.Errorf("exit %d, opened %q: %s", code, d.tv.opened, said)
		}
	}
}

// A video saved as a show starts at the app's volume, as the app's own button does. Its ID may begin with "-".
func TestAYouTubeShowStartsAtTheAppsVolume(t *testing.T) {
	c, d, said := savedShowsOn(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[show.clip]\nservice='YouTube'\nid='-w4w9WgXcQ1'\n"+
		"[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\napp_startup={\"youtube.leanback.v4\"=20}\n")
	if code := c.show(t.Context(), []string{"clip"}); code != 0 || len(d.at) != 1 || d.at[0] != 20 || d.tv.opened[0] != "-w4w9WgXcQ1" {
		t.Errorf("exit %d, volume %d, opened %q: %s", code, d.at, d.tv.opened, said)
	}
}
