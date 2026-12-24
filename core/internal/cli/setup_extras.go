package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/omarchy"
)

// offerFirewall lets the TVs set up reach this computer, if a firewall is on: not one that's
// controlled over HDMI-CEC, which isn't cast to.
func (b *beam) offerFirewall(ctx context.Context, names []string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	_, all := config.TVs(s)
	var tvs []string
	for _, n := range names {
		if all[n] != nil && all[n].Value("kind") != "cec" {
			tvs = append(tvs, n)
		}
	}
	if len(tvs) == 0 || !ufwIsOn(ctx) {
		return ctx.Err()
	}
	yes := false
	if onTerminal(os.Stdin) {
		if yes, err = b.yes(ctx, "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo)", true); err != nil {
			return err
		}
	}
	if !yes {
		fmt.Fprintln(b.stdout, "your firewall (ufw) may block casting; to let the TV in, run: rimokon firewall")
		return nil
	}
	for _, n := range tvs {
		b.firewall(ctx, n, "add")
	}
	return ctx.Err()
}

// widgetStatus is the installer's silent widget predicate, independent of TV settings.
func (b *beam) widgetStatus(ctx context.Context, showID bool) int {
	b.logAs = "-"
	id, state := omarchy.Read(ctx).Preferred()
	if showID {
		fmt.Fprintln(b.stdout, id)
		return 0
	}
	switch state {
	case omarchy.Enabled:
		return 0
	case omarchy.Missing, omarchy.Disabled:
		return 1
	default:
		return 2
	}
}

// widgetMigrate is an explicit user request to switch from the archived widget.
func (b *beam) widgetMigrate(ctx context.Context) int {
	b.logAs = "-"
	home, err := os.UserHomeDir()
	onBar := false
	if err == nil {
		onBar, err = omarchy.InstallAndMigrate(ctx, home, omarchy.Run)
	}
	if err != nil {
		return b.die(err.Error())
	}
	if !onBar {
		how := "To put it there: "
		if omarchy.Stopped(ctx, omarchy.Run) {
			how = "Start Omarchy's shell, then run: "
		}
		fmt.Fprintln(b.stdout, "Rimokon widget is installed, but it isn't on the bar. "+how+"omarchy plugin enable "+omarchy.ID)
		return 0
	}
	fmt.Fprintln(b.stdout, "Rimokon widget is installed; existing bar settings kept.")
	return 0
}

// offerWidget offers to put Rimokon's widget on Omarchy's bar, where it isn't yet (Rimokon installed
// first, from the AUR say). Only in a terminal (in and out: omarchy plugin add and enable ask
// their own questions there) and only on a yes, so the bar's config is never changed unasked;
// nothing at all when Omarchy's shell can't be asked.
func (b *beam) offerWidget(ctx context.Context) error {
	if !onTerminal(os.Stdin) || !onTerminal(os.Stdout) {
		return nil
	}
	args := []string{"plugin", "add", omarchy.Repo, "--enable"}
	question := "add Rimokon's widget to the Omarchy bar?"
	id, state := omarchy.Read(ctx).Preferred()
	switch state {
	case omarchy.Unknown, omarchy.Enabled:
		return ctx.Err()
	case omarchy.Disabled:
		args, question = []string{"plugin", "enable", id}, "put Rimokon's widget on the Omarchy bar?"
	}
	cmd := "omarchy " + strings.Join(args, " ")
	fmt.Fprintln(b.stdout)
	if yes, err := b.yes(ctx, question+" ("+cmd+")", true); !yes || err != nil {
		return err
	}
	if onTheTerminal(ctx, os.Stdout, "omarchy", args...) != nil && ctx.Err() == nil {
		fmt.Fprintln(b.stderr, naming.Command()+": that didn't work; try: "+cmd)
	}
	return ctx.Err()
}

// onTheTerminal runs a program that may ask the user something, what it prints to out.
func onTheTerminal(ctx context.Context, out *os.File, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}
