package caster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
)

var (
	urlRe = regexp.MustCompile(`(?i)^https?://`)
	// anyLinkRe is a web address in an error, which may quote the link it was given
	anyLinkRe      = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)
	cookieHeaderRe = regexp.MustCompile(`(?i)\bcookie(?:s|2)?\s*[:=].*`)
)

// IsURL says whether s is a link rather than a file. One with a line break in it is neither: it
// could be read as two, in a list of links or a request's headers.
func IsURL(s string) bool { return urlRe.MatchString(s) && !strings.ContainsAny(s, "\r\n") }

// withoutLinks is text with each address in it said as "the link": for an error to show.
func withoutLinks(text string) string { return anyLinkRe.ReplaceAllString(text, "the link") }

// LinkTitle is what a link is called until yt-dlp says: its site and path, without the query
// (where tokens usually are).
func LinkTitle(url string) string {
	name := ""
	if u, err := py.SplitURL(url); err == nil { // else a malformed host: yt-dlp will say what's wrong
		name = strings.TrimRight(u.Hostname()+u.Path, "/")
	}
	if name == "" {
		name = "link"
	}
	if len(name) > 80 {
		name = py.RStrip(py.DecodeIgnore([]byte(name[:77]))) + "…"
	}
	return name
}

// TVCanReach says whether a TV can fetch this server address itself. Not over HTTPS (TVs'
// players rarely speak it), and not at an address that means this machine (localhost) rather
// than the server on the LAN.
func TVCanReach(url string) bool {
	u, err := py.SplitURL(url)
	host := u.Hostname()
	if err != nil || u.Scheme != "http" || host == "" {
		return false
	}
	name := strings.TrimRight(host, ".") // localhost. is localhost too
	if name == "localhost" || name == "localhost.localdomain" || strings.HasSuffix(name, ".localhost") {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err != nil || !ip.Unmap().IsLoopback() // a name: the LAN's DNS or mDNS
}

// Link is what yt-dlp finds for a link.
type Link struct {
	Title         string
	Duration      py.Number // as yt-dlp wrote it, 0 when it doesn't say
	Live          bool
	Media         []Media // its picture and its sound, or both in one
	Info          Info    // what they are, as Prepare wants it
	dash          bool    // in pieces that a manifest names: ffmpeg would fetch them by itself
	webFormats    bool    // every selected format is a file or HLS, for a DASH retry
	dynamicRange  string  // HDR, SDR or unknown, as reported for the selected picture
	silent        bool    // it's known to have no sound
	qualityNotice string  // a known reduction in resolution, frame rate or dynamic range
	mediaID       string  // extractor's media identity, kept private
	extractorID   string  // extractor key (or its name when no key is supplied)
	liveStatus    string  // extractor's reported live lifecycle state
	identityValid bool    // identity fields, if present, had their expected types
}

// Media is an address ffmpeg is to read, and the headers its server wants.
type Media struct {
	Resource *dlna.Resource // only for a media server with an approved origin and pinned address
	URL      string
	Headers  *py.Object    // in yt-dlp's order; nil for none
	cookies  []http.Cookie // scoped yt-dlp cookies, never passed to ffmpeg
}

// ResolveLink asks yt-dlp for the best streams of a link: H.264 up to 1080p where there is one,
// as any TV plays it; else the best, up to 4K when this computer has an HEVC encoder for it.
func ResolveLink(ctx context.Context, url string, encoder *Encoder) (*Link, error) {
	height := 1080
	if encoder.hevc() {
		height = 2160
	}
	return resolveBest(ctx, url, func(noDASH bool) string { return linkFormat(height, noDASH) })
}

func resolveBest(ctx context.Context, url string, format func(noDASH bool) string) (*Link, error) {
	// A line break in it (only from a command line: stdin's lines are split at them) would
	// make two entries of yt-dlp's batch file
	if strings.ContainsAny(url, "\r\n") {
		return nil, errors.New("a link can't have a line break in it")
	}
	if !IsURL(url) {
		return nil, errors.New("a link starts with http:// or https://")
	}
	started := time.Now()
	l, err := resolveFormat(ctx, url, format(false), "")
	if err != nil {
		return nil, err
	}
	if l.dash {
		// Avoid changing the choice on links that already work. Retry only
		// when one of the chosen streams is explicitly segmented DASH.
		// Both selections share the original look-up budget.
		retry, cancel := context.WithDeadline(ctx, started.Add(90*time.Second))
		defer cancel()
		other, err := resolveFormat(retry, url, format(true), l.Title)
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if err != nil || !other.webFormats || !keepsStreams(l, other) || !sameMediaIdentity(l, other) {
			return nil, errDASH
		}
		other.qualityNotice = linkQualityNotice(l, other)
		l = other
	}
	return l, nil
}

const notDASH = "[protocol!*=http_dash_segments][protocol~='^(https?|m3u8(_native)?)$']"

func linkFormat(height int, noDASH bool) string {
	filter := ""
	if noDASH {
		filter = notDASH
	}
	// Apply the filter to every selector, including both separate media
	// streams and each fallback, with the original ordering and limits.
	return fmt.Sprintf("bv*[vcodec^=avc1][height<=1080]%s+ba[acodec^=mp4a]%s/b[vcodec^=avc1][height<=1080]%s"+
		"/bv*[height<=%d]%s+ba%s/b%s", filter, filter, filter, height, filter, filter, filter)
}

// A second extraction of a dynamic page can return a different video or live
// state. Require positive, matching video and extractor identities before playing
// the fallback, including agreement on the live state.
func sameMediaIdentity(original, chosen *Link) bool {
	return original.identityValid && chosen.identityValid &&
		strings.TrimSpace(original.mediaID) != "" && strings.TrimSpace(original.extractorID) != "" &&
		original.mediaID == chosen.mediaID && original.extractorID == chosen.extractorID &&
		original.Live == chosen.Live && original.liveStatus == chosen.liveStatus
}

// A fallback must not silently drop the picture or the sound.
func keepsStreams(original, chosen *Link) bool {
	for _, kind := range []string{"video", "audio"} {
		before, after := original.Info.first(kind), chosen.Info.first(kind)
		if before != nil && before.Codec != "" && (after == nil || after.Codec == "") {
			return false
		}
	}
	return true
}

func linkQualityNotice(original, chosen *Link) string {
	before, after := original.Info.first("video"), chosen.Info.first("video")
	if before == nil || after == nil {
		return ""
	}
	var changes []string
	if before.Height > 0 && after.Height > 0 && after.Height < before.Height {
		changes = append(changes, fmt.Sprintf("%dp instead of %dp", after.Height, before.Height))
	}
	if before.FPS > 0 && after.FPS > 0 && after.FPS < before.FPS {
		changes = append(changes, fmt.Sprintf("%g fps instead of %g fps", after.FPS, before.FPS))
	}
	if original.dynamicRange == "HDR" && chosen.dynamicRange == "SDR" {
		changes = append(changes, "SDR instead of HDR")
	}
	if len(changes) == 0 {
		return ""
	}
	return "Using a non-DASH format: " + strings.Join(changes, ", ")
}

func resolveFormat(ctx context.Context, url, format, title string) (*Link, error) {
	// The link goes on stdin (a batch file of one), never on yt-dlp's command line
	r, err := run(ctx, 90*time.Second, url+"\n", "yt-dlp", "-j", "--no-playlist", "--no-warnings", "-f", format, "--batch-file", "-")
	if err != nil {
		return nil, err
	}
	fail := func(why string) error { return &Error{why, "the link couldn't be played"} }
	if r.code != 0 {
		// A failed extractor can have emitted partial private metadata.
		if strings.TrimSpace(r.out) != "" {
			return nil, fail("yt-dlp failed")
		}
		why := ""
		for _, line := range py.SplitLines(r.err) {
			line = py.Strip(line)
			if strings.HasPrefix(line, "ERROR: ") {
				why = strings.TrimPrefix(line, "ERROR: ")
				break
			}
			if why == "" && line != "" && !strings.HasPrefix(line, "WARNING:") {
				why = line
			}
		}
		if why == "" {
			why = "yt-dlp failed"
		}
		// A dump of a Cookie header can contain login data. The
		// --cookies and --cookies-from-browser options are useful advice.
		why = cookieHeaderRe.ReplaceAllString(why, "Cookie: …")
		return nil, fail(py.Head(withoutLinks(why), 200))
	}
	lines := py.SplitLines(r.out)
	if len(lines) == 0 {
		return nil, fail("yt-dlp said nothing about the link")
	}
	v, err := py.Load([]byte(lines[len(lines)-1]))
	o := py.AsObject(v)
	if err != nil || o == nil {
		return nil, fail("yt-dlp's answer isn't JSON")
	}
	if title != "" {
		// A DASH retry selects streams of the same video. Keep its
		// first scrubbed title and scrub it again with the new cookie
		// values, since the two selections may use different logins.
		o.Set("title", title)
	} else if !py.Truthy(o.Get("title")) {
		o.Set("title", LinkTitle(url))
	}
	l := linkOf(o, url)
	if l == nil {
		return nil, fail("yt-dlp found no video at the link")
	}
	// Keep the existing DASH refusal precedence. No DASH media is ever
	// relayed, even if the reported address itself is malformed.
	if !l.dash {
		for _, m := range l.Media {
			if !IsURL(m.URL) { // a file on this computer, say: the relay reads the web only
				return nil, fail("the link's video isn't at a web address")
			}
		}
	}
	return l, nil
}

// linkOf reads yt-dlp's answer, or is nil when it has no address to play.
func linkOf(o *py.Object, page string) *Link {
	l := &Link{Duration: "0", Live: py.Truthy(o.Get("is_live")), webFormats: true,
		mediaID: text(o.Get("id")), extractorID: asciiLower(text(o.Get("extractor_key"))),
		liveStatus: asciiLower(text(o.Get("live_status"))), identityValid: true, silent: true}
	for _, key := range []string{"id", "extractor_key", "extractor", "live_status"} {
		if value := o.Get(key); value != nil {
			if _, ok := value.(string); !ok {
				l.identityValid = false
			}
		}
	}
	if value := o.Get("is_live"); value != nil {
		if _, ok := value.(bool); !ok {
			l.identityValid = false
		}
	}
	if l.extractorID == "" {
		l.extractorID = asciiLower(text(o.Get("extractor")))
	}
	if py.Truthy(o.Get("title")) {
		l.Title = py.Str(o.Get("title"))
	}
	if d, ok := o.Get("duration").(py.Number); ok && py.Truthy(d) {
		l.Duration = d
	}
	formats, _ := o.Get("requested_formats").([]any)
	if len(formats) == 0 {
		formats = []any{o}
	}
	var video, audio *py.Object
	// The title may echo credentials from any offered format or other
	// metadata. Only selected format cookies are ever passed to the relay.
	private := metadataCookieValues(o)
	has := func(f *py.Object, key string) bool { return f.Get(key) != nil && f.Get(key) != "none" }
	for _, x := range formats {
		f := py.AsObject(x)
		url := text(f.Get("url"))
		if url == "" {
			return nil
		}
		headers := py.AsObject(f.Get("http_headers"))
		if !py.Truthy(headers) {
			headers = py.AsObject(o.Get("http_headers"))
		}
		cookies := linkCookies(f.Get("cookies"), url)
		l.Media = append(l.Media, Media{URL: url, Headers: linkHeaders(headers), cookies: cookies.scoped})
		protocol := text(f.Get("protocol"))
		l.dash = l.dash || strings.Contains(protocol, "http_dash_segments")
		switch protocol {
		case "http", "https", "m3u8", "m3u8_native":
		default:
			l.webFormats = false
		}
		l.silent = l.silent && f.Get("acodec") == "none"
		if video == nil && has(f, "vcodec") {
			video = f
		}
		if audio == nil && has(f, "acodec") {
			audio = f
		}
	}
	v := Stream{Type: "video", Codec: text(video.Get("vcodec"))}
	if strings.HasPrefix(v.Codec, "avc1") {
		v.Codec = "h264"
	}
	v.Width, v.Height = size(video)
	switch strings.ToUpper(text(video.Get("dynamic_range"))) {
	case "HLG":
		l.dynamicRange, v.Transfer = "HDR", hlg
	case "HDR10+", "10+", "HDR10", "10":
		l.dynamicRange, v.Transfer = "HDR", pq
	case "DV", "HDR", "HDR12", "12":
		l.dynamicRange = "HDR" // no known transfer on the selected stream
	case "SDR":
		l.dynamicRange = "SDR"
	}
	if fps, ok := video.Get("fps").(py.Number); ok && fps.Float() > 0 {
		v.FPS = fps.Float()
	}
	l.Info = Info{Duration: l.Duration.Float(), HDR: v.Transfer != "", Streams: []Stream{v}}
	if codec := text(audio.Get("acodec")); codec != "" {
		if strings.HasPrefix(codec, "mp4a") {
			codec = "aac"
		}
		l.Info.Streams = append(l.Info.Streams, Stream{Type: "audio", Codec: codec})
	}
	if private.unknownValues {
		// The extractor provided malformed credential data. Its title
		// cannot be safely separated from those values.
		l.Title = LinkTitle(page)
	}
	l.Title = hideCookieValues(l.Title, private.values)
	return l
}
