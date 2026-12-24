package cli

// Checks the Python lgtv's unit tests made (tests/test_beam.py), kept for the Go beam.

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func TestPicturesDir(t *testing.T) {
	home := sandbox(t, "")
	t.Setenv("XDG_PICTURES_DIR", "/srv/pics")
	if got := picturesDir(); got != "/srv/pics" {
		t.Errorf("XDG_PICTURES_DIR=/srv/pics: %q", got)
	}
	// The home folder itself (xdg-user-dir's answer when nothing is set up) means ~/Pictures
	for _, d := range []string{home, home + "/", home + "/."} {
		t.Setenv("XDG_PICTURES_DIR", d)
		if got, want := picturesDir(), filepath.Join(home, "Pictures"); got != want {
			t.Errorf("XDG_PICTURES_DIR=%q: %q, want %q", d, got, want)
		}
	}
}

// recordingTV notes every request it gets; a close it answers with refuse.
type recordingTV struct {
	bareTV
	asked  []string
	refuse error
}

func (t *recordingTV) Apps(ctx context.Context) ([]device.App, error) {
	t.asked = append(t.asked, "apps")
	return []device.App{{ID: "netflix", Name: "Netflix"}, {ID: "amazon", Name: "Prime Video"}}, nil
}
func (t *recordingTV) Foreground(ctx context.Context) (device.App, error) {
	t.asked = append(t.asked, "foreground")
	return device.App{ID: "netflix"}, nil
}
func (t *recordingTV) Launch(ctx context.Context, a device.App, p device.Params) error {
	t.asked = append(t.asked, "launch "+a.ID)
	return nil
}
func (t *recordingTV) Quit(ctx context.Context, a device.App) error {
	t.asked = append(t.asked, "quit "+a.ID)
	return t.refuse
}

func TestAppWithOnlyParamsNamesNoAppAndSendsNothing(t *testing.T) {
	for _, args := range [][]string{{"--params", "{}"}, {"--params", `{"a": 1}`}} {
		tv := &recordingTV{}
		code, out, errOut := runOn(t, tv, func(c *command) int { return c.app(context.Background(), args) })
		if code != 1 || out != "" || errOut != "lgtv: usage: rimokon tv app <name|id> [--params JSON]\n" {
			t.Errorf("%q: exit %d, %q, %q", args, code, out, errOut)
		}
		if len(tv.asked) != 0 { // nothing launched, not even the app list asked for
			t.Errorf("%q: the TV was asked %q", args, tv.asked)
		}
	}
}

func TestCloseReportsTheTVRefusing(t *testing.T) {
	tv := &recordingTV{refuse: device.Wrap(device.ErrRefused, "app is not running", nil)}
	code, out, errOut := runOn(t, tv, func(c *command) int { return c.closeApp(context.Background(), []string{"netflix"}) })
	if code != 1 || strings.Contains(out, "closed") || !strings.Contains(errOut, "not running") {
		t.Errorf("refused: exit %d, %q, %q", code, out, errOut)
	}
	tv = &recordingTV{}
	code, out, errOut = runOn(t, tv, func(c *command) int { return c.closeApp(context.Background(), []string{"netflix"}) })
	if code != 0 || out != "closed Netflix\n" || errOut != "" {
		t.Errorf("closed: exit %d, %q, %q", code, out, errOut)
	}
	if tv.asked[len(tv.asked)-1] != "quit netflix" {
		t.Errorf("asked %q", tv.asked)
	}
}
