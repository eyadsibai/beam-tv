package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

const mqttHelp = `rimokon mqtt review     approve the exports in the private mqtt.json file, offline
rimokon mqtt            share those devices with Home Assistant until Ctrl-C
rimokon mqtt withdraw   delete this installation's retained discovery and state
rimokon mqtt install    write a Linux user unit; enable it separately
rimokon mqtt remove     remove the unchanged unit after disabling it

Nothing is shared until you choose the targets, review and start the bridge.
Use a private mqtt.json beside config.toml. See docs/using-beam.md for
broker setup, access rules and the difference between stop and withdraw.
`

func (b *beam) mqttCommand(ctx context.Context, args []string) int {
	b.logAs = "-"
	bad := func(err error) int { fmt.Fprintln(b.stderr, naming.Command()+" mqtt: "+err.Error()); return 2 }
	mode := "serve"
	if len(args) == 1 {
		mode = args[0]
	}
	if len(args) > 1 {
		return bad(errors.New("see rimokon mqtt --help"))
	}
	switch mode {
	case "help", "--help", "-h":
		fmt.Fprint(b.stdout, mqttHelp)
		return 0
	case "remove", "install":
		exe := b.launcher()
		if exe == "" {
			return bad(errors.New("can't find the installed program"))
		}
		if mode == "remove" {
			if err := mqtt.Remove(filepath.Dir(config.ConfigDir()), exe); err != nil {
				return bad(err)
			}
			return 0
		}
		state := filepath.Join(config.StateDir(), "mqtt", "discovery.json")
		if _, err := os.Stat(state); err != nil {
			return bad(errors.New("use rimokon mqtt review first"))
		}
		if err := mqtt.Install(filepath.Dir(config.ConfigDir()), exe); err != nil {
			return bad(err)
		}
		fmt.Fprintln(b.stdout, "Unit written. To start on login: systemctl --user daemon-reload && systemctl --user enable --now rimokon-mqtt.service")
		return 0
	case "review", "withdraw":
	default:
		if len(args) > 0 {
			return bad(errors.New("see rimokon mqtt --help"))
		}
	}

	p, err := mqtt.Read(filepath.Join(config.ConfigDir(), "mqtt.json"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return bad(errors.New("there's no mqtt.json beside config.toml yet (docs/using-beam.md has an example)"))
		}
		return bad(fmt.Errorf("mqtt.json: %w", err))
	}
	if mode == "review" && p.UnencryptedNetworkLogin() {
		fmt.Fprintln(b.stderr, "Warning: your MQTT login crosses the home network unencrypted.")
	}
	var targets []mqtt.Target
	if mode != "withdraw" {
		// For as long as this runs: commands and reads go on side by side
		for k, v := range map[string]string{"BEAM_NO_DISCOVERY": "1", "BEAM_TV": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "",
			"BEAM_SONOS_PORT": "", "LGTV_DEBUG": "0", "BEAM_DEBUG": "0", "BEAM_LOG_DEBUG": "0"} {
			if err := os.Setenv(k, v); err != nil {
				return bad(errors.New("cannot turn off discovery"))
			}
		}
		targets, err = mqttTargets(p)
		if err != nil {
			return bad(fmt.Errorf("mqtt.json: %w", err))
		}
	}
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	err = mqtt.Run(ctx, mqtt.Paho{}, filepath.Join(config.StateDir(), "mqtt"), p, targets, mode, func(line string) { fmt.Fprintln(b.stderr, naming.Command()+" mqtt: "+line) })
	if err != nil {
		if errors.Is(err, mqtt.ErrReview) {
			return bad(mqtt.ErrReview)
		}
		if ctx.Err() != nil {
			return 0
		}
		return bad(err)
	}
	if mode == "review" {
		for _, d := range targets {
			fmt.Fprintf(b.stdout, "approved %s %s\n", d.Kind, d.Name)
		}
		fmt.Fprintln(b.stdout, "Review saved locally. Start with rimokon mqtt.")
	}
	return 0
}
