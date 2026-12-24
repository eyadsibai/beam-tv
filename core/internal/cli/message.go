package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

func messageHelp() string {
	return fmt.Sprintf(`usage: %s message --save picture.png [--size small|medium|large]
       [--font rounded|NAME|FILE] [--color '#RRGGBB']
       [--background '#RRGGBB'] <text>|--stdin
Save a 1920×1080 message picture locally. Large and rounded are the defaults.
Text wraps and shrinks to fit. --stdin reads the text without putting it in the command line.
This preview needs FFmpeg with libass and does not connect to a TV.
Installed font names need fc-match (fontconfig); .ttf/.otf/.ttc files can be used directly.
`, naming.Command())
}

// messagePicture is deliberately dispatched before reading device settings.
// The optional TV playback phase needs a separate approval and implementation.
func (b *beam) messagePicture(ctx context.Context, args []string) int {
	b.logAs = "-"
	var opts message.Options
	var path string
	var stdin bool
	flags := flag.NewFlagSet("message", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&path, "save", "", "")
	flags.StringVar(&opts.Size, "size", "large", "")
	flags.StringVar(&opts.Font, "font", "rounded", "")
	flags.StringVar(&opts.Color, "color", "", "")
	flags.StringVar(&opts.Background, "background", "", "")
	flags.BoolVar(&stdin, "stdin", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(b.stdout, messageHelp())
			return 0
		}
		fmt.Fprintln(b.stderr, naming.Command()+": invalid message option; see "+naming.Command()+" message --help")
		return 2
	}
	if path == "" || stdin && flags.NArg() != 0 || !stdin && flags.NArg() == 0 {
		fmt.Fprintln(b.stderr, naming.Command()+": message requires --save picture.png and text (or --stdin)")
		return 2
	}
	if stdin {
		v, err := io.ReadAll(io.LimitReader(os.Stdin, message.MaxTextBytes+1))
		if err != nil || len(v) > message.MaxTextBytes {
			fmt.Fprintln(b.stderr, naming.Command()+": could not read message text or it is too long")
			return 2
		}
		opts.Text = string(v)
	} else {
		opts.Text = strings.Join(flags.Args(), " ")
	}
	return b.stoppably(ctx, func(ctx context.Context) int {
		if err := message.Save(ctx, opts, path); err != nil {
			if ctx.Err() == nil {
				fmt.Fprintln(b.stderr, naming.Command()+":", err)
			}
			return 1
		}
		fmt.Fprintln(b.stdout, "Picture saved.")
		return 0
	})
}
