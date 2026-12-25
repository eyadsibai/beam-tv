package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// present intentionally takes the full saved TV name in its own arguments.
// No default, prefix, environment address, or locating driver selects a TV.
func (b *beam) present(ctx context.Context, args []string, settings *config.Dict) (code int) {
	defer func() {
		if code != 0 {
			b.logErr = "photo presentation failed"
		}
	}()
	if b.explicitTVSet || len(args) != 2 || args[0] == "" || strings.HasPrefix(args[0], "-") || args[1] == "" {
		fmt.Fprintf(b.stderr, "%s: usage: rimokon present <exact TV name> <local photo folder>\n", naming.Command())
		return 2
	}
	tv, err := config.ResolveTV("="+args[0], settings)
	if err != nil {
		fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), err)
		return 2
	}
	if tv == nil || tv.Value("name") != args[0] {
		return b.die("select a saved TV by its full name")
	}
	host, kind := tv.Value("host"), cmp.Or(tv.Value("kind"), config.DefaultKind)
	if !device.Has(kind) || device.About(kind).NoNetwork {
		fmt.Fprintf(b.stderr, "%s: this TV cannot receive a photo presentation over DLNA or Cast\n", naming.Command())
		return 2
	}
	if host == "" {
		return b.die("the selected TV needs a configured host")
	}
	useCast := device.UsesGoogleCast(kind, tv.Value("cast"))
	return b.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		err := caster.PresentPhotos(ctx, host, useCast, !useCast && device.About(kind).LatePlayer, args[1], os.Stdin, b.stdout)
		if err != nil && ctx.Err() == nil {
			return b.die(err.Error())
		}
		if err != nil && !errors.Is(err, ctx.Err()) {
			return b.die(err.Error())
		}
		return 0
	})
}
