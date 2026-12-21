package caster

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

var (
	urlRe = regexp.MustCompile(`(?i)^https?://`)
	// anyLinkRe is a web address in an error, which may quote the link it was given
	anyLinkRe = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)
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
	Title    string
	Duration py.Number // as yt-dlp wrote it, 0 when it doesn't say
	Live     bool
	Media    []Media // its picture and its sound, or both in one
	Info     Info    // what they are, as Prepare wants it
	dash     bool    // in pieces that a manifest names: ffmpeg would fetch them by itself
}

// Media is an address ffmpeg is to read, and the headers its server wants.
type Media struct {
	URL     string
	Headers *py.Object // in yt-dlp's order; nil for none
}

// ResolveLink asks yt-dlp for the best streams of a link: H.264 up to 1080p where there is one,
// as any TV plays it; else the best, up to 4K when this computer has an HEVC encoder for it.
func ResolveLink(ctx context.Context, url string, encoder *Encoder) (*Link, error) {
	// A line break in it (only from a command line: stdin's lines are split at them) would
	// make two entries of yt-dlp's batch file
	if strings.ContainsAny(url, "\r\n") {
		return nil, errors.New("a link can't have a line break in it")
	}
	if !IsURL(url) {
		return nil, errors.New("a link starts with http:// or https://")
	}
	height := 1080
	if encoder.hevc() {
		height = 2160
	}
	format := fmt.Sprintf("bv*[vcodec^=avc1][height<=1080]+ba[acodec^=mp4a]/b[vcodec^=avc1][height<=1080]"+
		"/bv*[height<=%d]+ba/b", height)
	// The link goes on stdin (a batch file of one), never on yt-dlp's command line
	r, err := run(ctx, 90*time.Second, url+"\n", "yt-dlp", "-j", "--no-playlist", "--no-warnings", "-f", format, "--batch-file", "-")
	if err != nil {
		return nil, err
	}
	fail := func(why string) error { return &Error{why, "the link couldn't be played"} }
	if r.code != 0 {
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
	l := linkOf(o)
	if l == nil {
		return nil, fail("yt-dlp found no video at the link")
	}
	if l.dash {
		return nil, errDASH
	}
	for _, m := range l.Media {
		if !IsURL(m.URL) { // a file on this computer, say: the relay reads the web only
			return nil, fail("the link's video isn't at a web address")
		}
	}
	if l.Title == "" {
		l.Title = LinkTitle(url)
	}
	return l, nil
}

// linkOf reads yt-dlp's answer, or is nil when it has no address to play.
func linkOf(o *py.Object) *Link {
	l := &Link{Duration: "0", Live: py.Truthy(o.Get("is_live"))}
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
		if !py.Truthy(headers) {
			headers = nil
		}
		l.Media = append(l.Media, Media{url, headers})
		l.dash = l.dash || strings.Contains(text(f.Get("protocol")), "http_dash_segments")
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
	if fps, ok := video.Get("fps").(py.Number); ok && fps.Float() > 0 {
		v.FPS = fps.Float()
	}
	l.Info = Info{Duration: l.Duration.Float(), Streams: []Stream{v}}
	if codec := text(audio.Get("acodec")); codec != "" {
		if strings.HasPrefix(codec, "mp4a") {
			codec = "aac"
		}
		l.Info.Streams = append(l.Info.Streams, Stream{Type: "audio", Codec: codec})
	}
	return l
}
