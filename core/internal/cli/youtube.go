package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
	"github.com/eyadsibai/beam-tv/core/internal/shared/youtube"
)

// beam youtube <url|id> and beam youtube search [--on-tv] <query>. The search (and a
// link) is never put on a command line, in a log or in an error: yt-dlp gets it on
// stdin, and its errors say "the search" and "the link" instead.

// youtube is beam youtube <url|id> | --stdin: the video in the TV's YouTube app. The
// link is checked before the TV is looked for, as lgtv did.
func (c *command) youtube(ctx context.Context, args []string) int {
	var link string
	if v := c.voice(); v.youtubeUsage != "" {
		// The bash beam's function took one argument, and the tool the link (or --stdin)
		if len(args) != 1 {
			return c.bashDie(v.youtubeUsage)
		}
		link = args[0]
		var err error
		if link == "--stdin" {
			link, err = py.StdinLine(os.Stdin, false)
		}
		if err == nil {
			link, err = youtube.ParseID(link)
		}
		if err != nil {
			v.say(c.stderr, err)
			return 2
		}
	} else {
		var code int
		if link, code = c.valueArg(args, c.voice().usage("youtube")); code != 0 {
			return code
		}
	}
	p, ok := c.drv.(device.YouTubePlayer)
	if !ok {
		return c.cantDo("play a YouTube video")
	}
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(c.stderr)
	}
	if err := p.PlayYouTube(ctx, link, func(msg string) { fmt.Fprintln(c.stdout, msg) }); err != nil {
		return c.say(err)
	}
	return 0
}

const searchUsage = "usage: rimokon youtube search [--on-tv] <query> | --stdin"

// youtubeSearch is beam youtube search --on-tv <query> | --stdin on an LG TV: the results on
// the TV's own screen. (Listed here, and for every other kind, it's searchAnywhere's.) It reads
// its arguments as the bash beam did, then the search as lgtv did, so each says what it said.
func (c *command) youtubeSearch(ctx context.Context, args []string) int {
	q, onTV, ok := c.searchArgs(args)
	if !ok {
		return 1
	}
	if !onTV {
		return c.searchHere(ctx, strings.NewReader(q+"\n"))
	}
	// The bash beam handed q on on stdin (<<<"$q"), whose first line was read
	query, err := py.StdinLine(strings.NewReader(q+"\n"), false)
	if err != nil {
		return c.usage(err.Error())
	}
	if youtube.IsLink(query) { // the TV's YouTube app would search for the words of the link
		return c.say(youtube.ErrLink)
	}
	return c.searchOnTV(ctx, query)
}

// searchAnywhere is beam youtube search for any TV, or none, but --on-tv on an LG TV
// (youtubeSearch's): the results listed here, or that another kind's screen can't show them.
func (b *beam) searchAnywhere(ctx context.Context, args []string, kind string) int {
	q, onTV, ok := b.searchArgs(args)
	if !ok {
		return 1
	}
	if onTV {
		fmt.Fprintf(b.stderr, "%s: YouTube search on the TV isn't supported for %s TVs (LG only); "+
			"without --on-tv it lists the results here\n", naming.Command(), kind)
		return 2
	}
	return b.searchHere(ctx, strings.NewReader(q+"\n"))
}

// searchArgs reads beam youtube search's arguments as the bash beam did: the search (from
// stdin with --stdin), and whether it's for the TV's screen. ok is false once it has said the
// usage.
func (b *beam) searchArgs(args []string) (q string, onTV, ok bool) {
	fromStdin := false
	args, literal := splitAtDelimiter(args)
	var words []string
	for _, a := range args {
		switch a {
		case "--on-tv":
			onTV = true
		case "--stdin":
			fromStdin = true
		default:
			words = append(words, a)
		}
	}
	words = append(words, literal...)
	q = strings.Join(words, " ")
	if fromStdin {
		if len(words) > 0 {
			b.bashDie(searchUsage)
			return "", false, false
		}
		q = bashReadLine(os.Stdin)
	}
	if strings.TrimFunc(q, bashSpace()) == "" {
		b.bashDie(searchUsage)
		return "", false, false
	}
	return q, onTV, true
}

// searchHere lists the results of the search on in's first line here, one JSON line a video
// (no TV needed): what tvcommon's ytsearch --stdin did, and beam-core beam --youtube-search
// does for the bash beam.
func (b *beam) searchHere(ctx context.Context, in io.Reader) int {
	query, err := py.StdinLine(in, false)
	if err != nil { // tvcommon: a ValueError, exit 2
		b.logErr = err.Error()
		fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), err)
		return 2
	}
	code, err := b.listSearch(ctx, query)
	if code != 0 {
		return code
	}
	if err != nil {
		fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), err)
		b.logErr = searchFailed
		if errors.Is(err, youtube.ErrNotJSON) { // tvcommon: a ValueError, exit 2
			return 2
		}
		return 1
	}
	return 0
}

// listSearch supervises the downloader until it exits, even after Beam gets a signal.
func (b *beam) listSearch(ctx context.Context, query string) (int, error) {
	ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	err := youtube.Search(ctx, query, 15, b.stdout)
	catching.last()
	if ctx.Err() != nil {
		return b.stopped(ctx), nil
	}
	return 0, err
}

// searchFailed is the log line's reason when a search fails: a fixed one, as yt-dlp's error
// may quote the search.
const searchFailed = "YouTube search failed"

// searchOnTV shows a search's results on the TV, waking it first if it's off. Ctrl-C, a
// SIGTERM or a SIGHUP stops it, and beam ends by it.
func (c *command) searchOnTV(ctx context.Context, query string) int {
	ctx, catching := untilSignal(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	if a, ok := c.drv.(device.AwaitOner); ok {
		if err := a.AwaitOn(ctx, func(msg string) { fmt.Fprintln(c.stdout, msg) }); err != nil {
			catching.last()
			if ctx.Err() != nil {
				return c.stopped(ctx)
			}
			return c.say(err)
		}
	}
	type connected struct {
		s    device.Session
		code int
	}
	got := make(chan connected, 1)
	go func() {
		s, code := c.connect(ctx, c.stderr)
		got <- connected{s, code}
	}()
	var s device.Session
	select {
	case <-ctx.Done():
		return c.stopped(ctx)
	case r := <-got:
		if r.code != 0 {
			catching.last()
			if ctx.Err() != nil {
				return c.stopped(ctx)
			}
			return r.code
		}
		s = r.s
	}
	return c.searchOn(ctx, catching, s, query)
}

// searchOn is searchOnTV once it has connected, unless a signal has come meanwhile: then the TV
// isn't asked at all.
func (c *command) searchOn(ctx context.Context, catching *catching, s device.Session, query string) int {
	defer s.Close()
	if ctx.Err() != nil {
		return c.stopped(ctx)
	}
	y, ok := s.(device.YouTubeSearcher)
	if !ok {
		return c.cantDo("show a YouTube search on its screen")
	}
	// Ctrl-C ends it at once, whatever request it waits on (the session closes behind it)
	type searched struct {
		line string
		err  error
	}
	done := make(chan searched, 1)
	go func() {
		line, err := y.SearchYouTube(ctx, query, func(msg string) { fmt.Fprintln(c.stdout, msg) })
		done <- searched{line, err}
	}()
	var r searched
	select {
	case <-ctx.Done():
		return c.stopped(ctx)
	case r = <-done:
	}
	catching.last()
	if ctx.Err() != nil {
		return c.stopped(ctx)
	}
	if r.err != nil {
		return c.gone("ytsearch", r.err)
	}
	fmt.Fprintln(c.stdout, r.line)
	return 0
}

// bashDie is the bash beam's die: "beam: msg", exit 1.
func (b *beam) bashDie(msg string) int {
	fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), msg)
	return 1
}

// bashSpace is bash's [[:space:]] in this locale (glibc's): ASCII white space, and in a
// UTF-8 locale Unicode's too, except the no-break spaces.
func bashSpace() func(rune) bool {
	ascii := func(r rune) bool { return r == ' ' || r >= '\t' && r <= '\r' }
	locale := ""
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if locale = os.Getenv(k); locale != "" {
			break
		}
	}
	if l := strings.ToLower(locale); !strings.Contains(l, "utf-8") && !strings.Contains(l, "utf8") {
		return ascii
	}
	return func(r rune) bool {
		switch r {
		case 0x85, 0xa0, 0x2007, 0x202f:
			return false
		}
		return ascii(r) || unicode.IsSpace(r)
	}
}

// bashReadLine is `IFS= read -r q`: stdin up to its first newline (or its end), as it
// is, without the NUL bytes bash drops. It stops a little past what tvcommon's
// stdin_line takes, which is then too long whatever follows.
func bashReadLine(r io.Reader) string {
	var buf []byte
	one := make([]byte, 1)
	for len(buf) <= py.StdinLineMax+2 {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			if one[0] != 0 {
				buf = append(buf, one[0])
			}
		}
		if err != nil {
			break
		}
	}
	return string(buf)
}
