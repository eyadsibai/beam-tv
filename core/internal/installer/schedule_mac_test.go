package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
)

// macTools has only a launchctl, which has the agent at path loaded.
type macTools struct {
	path  string
	calls []string
	fails bool
}

func (m *macTools) LookPath(name string) (string, error) {
	if name != "launchctl" {
		return "", errors.New("tool is absent")
	}
	return "/bin/launchctl", nil
}

func (m *macTools) Run(_ context.Context, c Command) error {
	m.calls = append(m.calls, c.Args[0])
	switch {
	case m.fails:
		return fakeExit(1)
	case c.Args[0] == "print" && m.path == "":
		return fakeExit(113)
	case c.Args[0] == "print":
		fmt.Fprintf(c.Stdout, "\tpath = %s\n", m.path)
	case c.Args[0] == "bootout":
		m.path = ""
	case c.Args[0] == "bootstrap":
		m.path = c.Args[2]
	}
	return nil
}

func TestUninstallStopsSchedulesOnAMac(t *testing.T) {
	for _, name := range []string{"none", "one", "another store's", "launchctl fails"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("XDG_STATE_HOME", "")
			launcher := filepath.Join(home, "rimokon")
			writeFile(t, launcher, "", 0o700)
			tools := &macTools{}
			var said strings.Builder
			s := &session{Environment: Environment{Home: home, Commands: tools, Out: io.Discard, Err: &said}}
			run := func(ctx context.Context, args ...string) ([]byte, error) {
				var out strings.Builder
				err := tools.Run(ctx, Command{Args: args, Stdout: &out})
				return []byte(out.String()), err
			}
			store := schedule.Store{Dir: filepath.Join(home, ".local/state/rimokon/schedule")}
			agent := filepath.Join(home, "Library/LaunchAgents", schedule.LaunchdLabel+".plist")
			if name != "none" {
				rule, _ := schedule.ParseRule("daily", "23:00", "UTC")
				plan := schedule.Plan{Actions: []schedule.Action{{Target: schedule.Target{Type: "tv", Name: "living", Revision: strings.Repeat("a", 64)}, Command: "off"}}}
				if _, err := store.Add(t.Context(), rule, plan, time.Now(), func() error {
					return schedule.Launchd{Dir: store.Dir, Launcher: launcher, Run: run}.Install(t.Context())
				}); err != nil {
					t.Fatal(err)
				}
			}
			tools.fails, tools.calls = name == "launchctl fails", nil
			if name == "another store's" {
				s.StateHome = filepath.Join(home, "other")
			}
			err := s.stopSchedulesOn(t.Context(), "darwin")
			rows, listErr := store.List(t.Context())
			if listErr != nil {
				t.Fatal(listErr)
			}
			_, gone := os.Lstat(agent)
			stopped := errors.Is(gone, os.ErrNotExist)
			switch name {
			case "none":
				if err != nil || said.Len() != 0 || len(tools.calls) != 0 {
					t.Errorf("%v, said %q, asked for %v", err, said.String(), tools.calls)
				}
			case "one":
				if err != nil || said.Len() != 0 || !stopped || rows[0].Enabled || tools.path != "" || !slices.Contains(tools.calls, "bootout") {
					t.Errorf("%v, said %q, %+v, %v", err, said.String(), rows, tools)
				}
			case "another store's":
				if !errors.Is(err, schedule.ErrForeignTimer) || stopped || !rows[0].Enabled || tools.path == "" {
					t.Errorf("%v, %+v, %v", err, rows, tools)
				}
			case "launchctl fails":
				if err != nil || !stopped || rows[0].Enabled || !strings.Contains(said.String(), "launchctl bootout gui/$(id -u)/"+schedule.LaunchdLabel) {
					t.Errorf("%v, said %q, %+v", err, said.String(), rows)
				}
			}
		})
	}
}
