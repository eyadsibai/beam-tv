// Package youtube is what Beam does with YouTube that needs no TV: searching it (with
// yt-dlp), and telling a pasted link from a search. Driving a TV's YouTube app (DIAL and
// YouTube's lounge) is the driver's.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// linkRe is tvcommon.LINK_RE, matched whole: what the remotes take for a pasted link.
var linkRe = regexp.MustCompile(`(?i)^https?://\S+$`)

// IsLink says whether s, its whitespace runs made one space (" ".join(s.split())), is a
// pasted link rather than a search: a search for its words would find junk.
func IsLink(s string) bool { return linkRe.MatchString(strings.Join(py.Fields(s), " ")) }

// ErrLink is what a search that's a link says.
var ErrLink = errors.New("that's a link, not a search: play it with beam tv youtube (a YouTube " +
	"video) or beam cast (any other link)")

// anyLinkRe is a web address in yt-dlp's errors, which may quote the link it was given
// (tvcommon.redact_links).
var anyLinkRe = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)

// Search searches YouTube with yt-dlp and writes one JSON line per video (id, title,
// channel, duration, live, views) to out, n at most: tvcommon.print_youtube_search. The
// search goes to yt-dlp on stdin as a quoted word of an options file, never on its
// command line; and an error never says the search or a link (it says "the search" and
// "the link").
func Search(query string, n int, out io.Writer) error {
	query = strings.Join(py.Fields(query), " ")
	if linkRe.MatchString(query) {
		return ErrLink
	}
	path, err := exec.LookPath("yt-dlp")
	if err != nil {
		return errors.New("YouTube search needs yt-dlp")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--flat-playlist", "-J", "--no-warnings", "--config-locations", "-")
	cmd.Args[0] = "yt-dlp"
	cmd.Stdin = strings.NewReader(py.ShellQuote(fmt.Sprintf("ytsearch%d:%s", n, query)) + "\n")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("Command '%s' timed out after 60 seconds", "yt-dlp")
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return errors.New("YouTube search needs yt-dlp")
	}
	if err != nil {
		lines := py.SplitLines(py.Strip(py.DecodeIgnore([]byte(stderr.String()))))
		why := "yt-dlp failed"
		if len(lines) > 0 {
			why = lines[len(lines)-1]
		}
		why = anyLinkRe.ReplaceAllString(why, "the link")
		if query != "" {
			why = strings.ReplaceAll(why, query, "the search")
		}
		return errors.New(why)
	}
	v, err := py.Load([]byte(stdout.String()))
	if err != nil {
		return errors.New("yt-dlp's answer isn't JSON")
	}
	entries, _ := py.AsObject(v).Get("entries").([]any)
	var b strings.Builder
	for _, e := range entries {
		d := py.AsObject(e)
		if d == nil || !py.Truthy(d.Get("id")) {
			continue
		}
		orEmpty := func(k string) any {
			if py.Truthy(d.Get(k)) {
				return d.Get(k)
			}
			return ""
		}
		row := py.NewObject().Set("id", d.Get("id")).Set("title", orEmpty("title")).Set("channel", orEmpty("channel")).
			Set("duration", d.Get("duration")).Set("live", d.Get("live_status") == "is_live").Set("views", d.Get("view_count"))
		b.WriteString(py.Dumps(row, false) + "\n")
	}
	_, err = io.WriteString(out, b.String())
	return err
}
