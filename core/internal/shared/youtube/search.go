// Package youtube is what Beam does with YouTube for every kind of TV: searching it (with
// yt-dlp), telling a pasted link from a search and finding its video (links.go), and
// telling a TV's YouTube app what to play through YouTube's lounge (lounge.go). How a
// driver finds the app's screen (LG: DIAL; a Google Cast device: its MDX namespace) is
// the driver's.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// linkRe is tvcommon.LINK_RE, matched whole: what the remotes take for a pasted link.
var linkRe = regexp.MustCompile(`(?i)^https?://\S+$`)

// IsLink says whether s, its whitespace runs made one space (" ".join(s.split())), is a
// pasted link rather than a search: a search for its words would find junk.
func IsLink(s string) bool { return linkRe.MatchString(strings.Join(py.Fields(s), " ")) }

// ErrLink is what a search that's a link says.
var ErrLink = errors.New("that's a link, not a search: play it with rimokon tv youtube (a YouTube " +
	"video) or rimokon cast (any other link)")

// ErrNotJSON is yt-dlp answering with something that isn't JSON: beam says it with exit 2,
// as tvcommon's ValueError (json.loads) did.
var ErrNotJSON = errors.New("yt-dlp's answer isn't JSON")

// anyLinkRe is a web address in yt-dlp's errors, which may quote the link it was given
// (tvcommon.redact_links).
// İ and ı are letters of a scheme as Python's re.IGNORECASE has them (cases of i); Go's \b
// doesn't take them for letters, so one may start a link with none before it.
var (
	anyLinkRe         = regexp.MustCompile(`(?i)(?:\b[a-z]|[İı])[a-z0-9İı+.-]*://\S+`)
	afterSearchLinkRe = regexp.MustCompile(`^\S*?://\S+`)
)

func isLinkTailPunct(s string) bool {
	for _, r := range s {
		if !strings.ContainsRune("'\"’”)]}>.,;", r) {
			return false
		}
	}
	return true
}

// isLinkSpace matches RE2's \s (what anyLinkRe's \S+ stops at).
func isLinkSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func missingSearchTool() error {
	return fmt.Errorf("YouTube search needs yt-dlp (%s)", installhint.YTDLP.Hint())
}

// Search searches YouTube with yt-dlp and writes one JSON line per video (id, title,
// channel, duration, live, views) to out, n at most: tvcommon.print_youtube_search. The
// search goes to yt-dlp on stdin as a quoted word of an options file, never on its
// command line; and an error never says the search or a link (it says "the search" and
// "the link": searchError, tvcommon.search_error).
func Search(ctx context.Context, query string, n int, out io.Writer) error {
	query = strings.Join(py.Fields(query), " ")
	if linkRe.MatchString(query) {
		return ErrLink
	}
	path, err := exec.LookPath("yt-dlp")
	if err != nil {
		return missingSearchTool()
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--flat-playlist", "-J", "--no-warnings", "--config-locations", "-")
	cmd.Args[0] = "yt-dlp"
	// The downloader may run helpers. Cancel its group and bound the wait for its pipes.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdin = strings.NewReader(py.ShellQuote(fmt.Sprintf("ytsearch%d:%s", n, query)) + "\n")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if strings.TrimSpace(stderr.String()) != "" && rimokonlog.Debugging() {
		// yt-dlp's own words, at DEBUG: the lines about the search left out, links redacted
		lines := strings.Split(hideSearch(stderr.String(), query), "\n")
		var keep []string
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				keep = append(keep, l)
			}
		}
		for _, l := range keep[max(0, len(keep)-40):] {
			rimokonlog.Log("yt-dlp", "DEBUG", l)
		}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("Command '%s' timed out after 60 seconds", "yt-dlp")
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return missingSearchTool()
	}
	if err != nil {
		lines := py.SplitLines(py.Strip(py.DecodeIgnore([]byte(stderr.String()))))
		why := "yt-dlp failed"
		if len(lines) > 0 {
			why = lines[len(lines)-1]
		}
		return errors.New(searchError(why, query))
	}
	v, err := py.Load([]byte(stdout.String()))
	if err != nil {
		return ErrNotJSON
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

// hideSearch is yt-dlp's stderr before it's logged (tvcommon.hide_search): every line about
// the search left out whole, one that names it (as given, any case, or URL-encoded) or
// yt-dlp's own search ("ytsearch", "youtube:search"), then the links redacted. In that
// order: a search with a link in it would no longer match once the link is rewritten.
func hideSearch(text, query string) string {
	q := strings.Join(py.Fields(query), " ")
	var forms []string
	for _, f := range append([]string{q}, searchEncodings(q)...) {
		if f != "" {
			forms = append(forms, foldI.Replace(py.Lower(f)))
		}
	}
	lines := py.SplitLines(text)
	for i, line := range lines {
		low := foldI.Replace(strings.Join(py.Fields(py.Lower(line)), " "))
		about := strings.Contains(low, "ytsearch") || strings.Contains(low, "youtube:search")
		for _, f := range forms {
			about = about || strings.Contains(low, f)
		}
		if about {
			line = "(a line about the search, left out)"
		}
		lines[i] = anyLinkRe.ReplaceAllString(line, "the link")
	}
	return strings.Join(lines, "\n")
}

// foldI makes the lower case of İ (i and a dot above) and ı plain i, so a line about the search
// is left out whatever its i's are: Python's lower() didn't, and kept such lines.
var foldI = strings.NewReplacer("i̇", "i", "ı", "i", "İ", "i")

// quoteFoldI is s as a pattern that matches it literally, but for any of i, I, İ and ı, which
// match each other, as they do in Python's re.IGNORECASE and not in Go's (?i).
func quoteFoldI(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case 'i', 'I', 'İ', 'ı':
			b.WriteString("[iIİı]")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}

type span struct {
	start, end int
	link       bool
}

// searchError is yt-dlp's error, to show, with the search and the links in it gone
// (tvcommon.search_error). Spans are matched on the original text and merged: a search that
// covers a whole link (even when followed by a closing quote or bracket) becomes "the search",
// while any link only partly matched by the search (e.g. a search of "https://" or "://") or
// immediately following a search (<search>://...) becomes "the link".
func searchError(text, query string) string {
	searches := searchSpans(text, query)
	var spans []span
	for _, m := range searches {
		spans = append(spans, span{m[0], m[1], false})
		if after := afterSearchLinkRe.FindStringIndex(text[m[1]:]); after != nil {
			spans = append(spans, span{m[0], m[1] + after[1], true})
		}
	}
	for _, m := range anyLinkRe.FindAllStringIndex(text, -1) {
		ls, le := m[0], m[1]
		covered := false
		for _, sm := range searches {
			if sm[0] <= ls && ls < sm[1] && sm[1] <= le && isLinkTailPunct(text[sm[1]:le]) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		spans = append(spans, span{ls, le, true})
	}
	if len(spans) == 0 {
		return text
	}
	slices.SortFunc(spans, func(a, b span) int {
		if a.start != b.start {
			return a.start - b.start
		}
		if a.end != b.end {
			return b.end - a.end // longer span first so a covering search precedes its link
		}
		if a.link != b.link {
			if !a.link {
				return -1
			}
			return 1
		}
		return 0
	})
	var out strings.Builder
	pos := 0
	for i := 0; i < len(spans); {
		s, e, isLink := spans[i].start, spans[i].end, spans[i].link
		origEnd := e
		for i++; i < len(spans) && spans[i].start < e; i++ {
			if spans[i].end > e {
				e = spans[i].end
			}
			if isLink || e > origEnd {
				for e < len(text) && !isLinkSpace(text[e]) {
					e++
				}
			}
		}
		out.WriteString(text[pos:s])
		if !isLink && e == origEnd {
			out.WriteString("the search")
		} else {
			out.WriteString("the link")
		}
		pos = e
	}
	out.WriteString(text[pos:])
	return out.String()
}

// nameNoSearch is yt-dlp's error, to show, with every form of the search in it, as given (its
// words with any spacing, any case) or URL-encoded, written "the search" (tvcommon.name_no_search).
func nameNoSearch(text, query string) string {
	spans := searchSpans(text, query)
	if len(spans) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, m := range spans {
		out.WriteString(text[last:m[0]])
		out.WriteString("the search")
		last = m[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

// searchEncodings is the search as a link would carry it: a space as + or %20 (encoded or
// raw), and / as %2F or kept (tvcommon.search_encodings).
func searchEncodings(q string) []string {
	plus := url.QueryEscape(q)
	forms := []string{plus, strings.ReplaceAll(plus, "+", "%20")}
	for _, f := range forms[:2] {
		forms = append(forms, strings.ReplaceAll(f, "%2F", "/"))
	}
	if strings.Contains(q, " ") {
		forms = append(forms, strings.ReplaceAll(q, " ", "+"), strings.ReplaceAll(q, " ", "%20"))
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// spaceRe is Python's \s between the words: any space, \v, \x1c-\x1f, NBSP and the like too
const spaceRe = `[\s\x0b\x1c-\x1f\p{Z}\x{85}]+`

// searchSpans finds every non-overlapping match of query in text (as given with any spacing,
// any case, or URL-encoded), checking whole-word boundaries only on edges of query that are
// letters or digits (isAlnum) so a search starting or ending with punctuation still matches.
func searchSpans(text, query string) [][2]int {
	words := py.Fields(query)
	if len(words) == 0 {
		return nil
	}
	q := strings.Join(words, " ")
	for i, w := range words {
		words[i] = quoteFoldI(w)
	}
	forms := []string{strings.Join(words, spaceRe)}
	for _, f := range searchEncodings(q) {
		if f != q {
			forms = append(forms, quoteFoldI(f))
		}
	}
	// Go's regexp has no lookaround: each form is tried in turn, as Python's alternation does,
	// checking the neighbouring letter only on edges of q that are letters or digits (isAlnum)
	// (whether an edge is checked goes by the search's own byte there, an ASCII letter or digit,
	// as tvcommon's _search_pattern has it; what's next to it, by isAlnum)
	lead, trail := isASCIIAlnum(q[0]), isASCIIAlnum(q[len(q)-1])
	res := make([]*regexp.Regexp, len(forms))
	for i, f := range forms {
		res[i] = regexp.MustCompile("(?i)^(?:" + f + ")")
	}
	var spans [][2]int
	for i := 0; i < len(text); {
		end := -1
		if before, _ := utf8.DecodeLastRuneInString(text[:i]); !lead || i == 0 || !isAlnum(before) {
			for _, re := range res {
				if m := re.FindStringIndex(text[i:]); m != nil && (!trail || i+m[1] == len(text) || !isAlnum(firstRune(text[i+m[1]:]))) {
					end = i + m[1]
					break
				}
			}
		}
		if end <= i {
			_, size := utf8.DecodeRuneInString(text[i:]) // a match starts at a letter, not inside one
			i += size
			continue
		}
		spans = append(spans, [2]int{i, end})
		i = end
	}
	return spans
}

// isAlnum is Python's [A-Za-z0-9] under re.IGNORECASE: with İ, ı, ſ and K (the Kelvin sign),
// whose other case is an ASCII letter.
func isAlnum(r rune) bool {
	switch r {
	case 'İ', 'ı', 'ſ', '\u212a':
		return true
	}
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}
