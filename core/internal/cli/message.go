package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

func messageHelp() string {
	return fmt.Sprintf(`usage: %[1]s message [--for 15s] [--over] [options] <text>|--stdin
       %[1]s message --clear
       %[1]s message --save picture.png [options] <text>|--stdin
Show a full-screen message for 5s to 10m (default 15s). Never wake the TV.
TV off or unreachable before sending: exit 3. Delivery uncertain: exit 1.
Ctrl-C or --clear ends this TV's message. A previous app may need Play again.
--over pauses a single Rimokon film and resumes it afterwards. End broadcasts first.
--save makes a local 1920×1080 picture without connecting to a TV.
--size small|medium|large (default large), --font rounded|NAME|FILE,
--color '#RRGGBB' and --background '#RRGGBB' set the picture's appearance.
--stdin keeps the text out of the command line. Long text wraps and shrinks.
Requires FFmpeg with libass and, for playback, libx264. Installed font names
need fc-match (fontconfig). Use .ttf/.otf/.ttc files directly.
`, naming.Command())
}

// Parse before reading settings so help and --save also work offline.
func (b *beam) messagePicture(ctx context.Context, args []string, r *request) int {
	b.logAs = "-"
	var opts message.Options
	var path string
	var stdin, clear, over bool
	var duration time.Duration
	flags := flag.NewFlagSet("message", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&path, "save", "", "")
	flags.StringVar(&opts.Size, "size", "large", "")
	flags.StringVar(&opts.Font, "font", "rounded", "")
	flags.StringVar(&opts.Color, "color", "", "")
	flags.StringVar(&opts.Background, "background", "", "")
	flags.BoolVar(&stdin, "stdin", false, "")
	flags.BoolVar(&clear, "clear", false, "")
	flags.BoolVar(&over, "over", false, "")
	flags.DurationVar(&duration, "for", messageLasts, "")
	bad := func() int {
		fmt.Fprintln(b.stderr, naming.Command()+": invalid message options; see "+naming.Command()+" message --help")
		return 2
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(b.stdout, messageHelp())
			return 0
		}
		return bad()
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["save"] && (path == "" || set["for"] || set["over"] || set["clear"]) || duration < 5*time.Second || duration > 10*time.Minute {
		return bad()
	}
	if clear {
		if len(args) != 1 {
			return bad()
		}
	} else if stdin == (flags.NArg() != 0) {
		return bad()
	}
	if path == "" && r == nil {
		var code int
		r, code = b.settle(ctx, []string{"message"})
		if r == nil {
			return code
		}
	}
	if path == "" && !clear && r != nil && remoteTV(r.tv) {
		return b.failed(route.ErrMedia)
	}
	return b.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		if stdin {
			v, err := readMessage(ctx, os.Stdin)
			if ctx.Err() != nil {
				return 0
			}
			if err != nil || len(v) > message.MaxTextBytes {
				fmt.Fprintln(b.stderr, naming.Command()+": could not read message text or it is too long")
				return 2
			}
			opts.Text = string(v)
		} else {
			opts.Text = strings.Join(flags.Args(), " ")
		}
		if path != "" {
			if err := message.Save(ctx, opts, path); err != nil {
				return b.messageError(ctx, err)
			}
			fmt.Fprintln(b.stdout, "Picture saved.")
			return 0
		}
		if r.tv == nil {
			if clear {
				return 0
			}
			return b.die("choose a TV with rimokon setup before sending a message")
		}
		name := r.tv.Value("name")
		if clear {
			return b.messageError(ctx, caster.ClearMessage(name))
		}
		if k := device.About(r.kind); k.ControlOnly {
			return b.die(k.Name + " can't receive a message video")
		}
		if device.About(r.kind).NoNetwork {
			return b.die("an HDMI-CEC TV can't receive a message video")
		}
		b.exportFor(r)
		conf := tvConfig(name, r.tv)
		drv, err := device.Open(conf)
		if err != nil {
			return b.failed(err)
		}
		c := &command{beam: b, drv: drv, tv: name, kind: r.kind}
		to, err := c.messageTo(ctx, conf, screenUsesCast(r.kind, r.tv))
		if err != nil {
			return c.notShown("message", err)
		}
		if to.Host == "" {
			return b.die("no TV address; run: rimokon setup")
		}
		err = c.sendMessage(ctx, to, over, duration, opts)
		var failure *device.Error
		if errors.As(err, &failure) {
			return c.notShown("message", err)
		}
		return b.messageError(ctx, err)
	})
}

// messageLasts is how long a message is shown unless --for says.
const messageLasts = 15 * time.Second

// messageTarget is where a message goes. conf is the TV for its driver, with no name when an address given
// may be another's.
type messageTarget struct {
	caster.MessageTarget
	conf device.Config
}

func (c *command) messageTo(ctx context.Context, conf device.Config, overCast bool) (messageTarget, error) {
	to := messageTarget{caster.MessageTarget{Name: conf.Name, Host: os.Getenv(config.CastAddressVariable), Cast: overCast,
		LG: device.About(c.kind).LatePlayer, Remember: c.rememberScreen}, conf}
	given := to.Host != ""
	if given {
		to.Remember = func(context.Context) caster.ScreenForeground { return caster.ScreenForeground{} }
	} else {
		to.Host = conf.Host
		if locator, ok := c.drv.(device.Locator); ok {
			host, err := locator.Host(ctx)
			if err != nil {
				return to, err
			}
			to.Host = host
		}
	}
	if to.Host != conf.Host && (given || config.OtherAddress(c.kind) != "") {
		to.conf.Name = ""
	}
	return to, nil
}

func (c *command) sendMessage(ctx context.Context, to messageTarget, over bool, lasts time.Duration, opts message.Options) error {
	err := caster.ShowMessage(ctx, to.MessageTarget, over, lasts, c.stdout, func(ctx context.Context, dir string) (string, error) {
		if err := c.checkMessage(ctx, to.conf, to.Host); err != nil {
			return "", err
		}
		file, err := message.Movie(ctx, dir, opts)
		if err != nil {
			return "", err
		}
		// Someone may have turned the TV off while FFmpeg was busy.
		return file, c.checkMessage(ctx, to.conf, to.Host)
	})
	if errors.Is(err, caster.ErrMessageUnreachable) {
		err = device.MessageUnreachable(c.drv, to.conf.Name, err)
	}
	return err
}

func (c *command) checkMessage(ctx context.Context, conf device.Config, host string) error {
	// Never send a configured TV's key to a different cast receiver.
	if host != conf.Host && os.Getenv(config.CastAddressVariable) != "" {
		return nil
	}
	if checker, ok := c.drv.(device.MessageChecker); ok {
		return checker.CheckMessage(ctx, host)
	}
	// A media-only receiver can't report whether the display is on.
	// For TVs with power control, use the read-only status probe.
	_, controlsPower := c.drv.(device.Waker)
	if reader, ok := c.drv.(device.InventoryReader); ok && controlsPower && host == conf.Host {
		wait, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return device.MessagePower(conf.Name, reader.Inventory(wait, conf).Power)
	}
	return nil
}

func (b *beam) messageError(ctx context.Context, err error) int {
	if err == nil || err == ctx.Err() {
		return 0
	}
	fmt.Fprintln(b.stderr, naming.Command()+":", err)
	return 1
}

// The command owns stdin until it exits. A writer may keep the pipe open
// while the user cancels the command, just as for test-screen.
func readMessage(ctx context.Context, r io.Reader) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	read := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(r, message.MaxTextBytes+1))
		read <- result{data, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case got := <-read:
		return got.data, got.err
	}
}
