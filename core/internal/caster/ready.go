package caster

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// item is a video in the queue.
type item struct {
	resolved         *LibraryVideo // never assigned to a stored item
	Src, Kind, Title string        // Kind: file, url, library or computerSound
	Server           string        // which server a library's is from: the library's name may later mean another
	Transcode, Subs  bool
	Audio            bool // only its sound, for one with a picture; or computerSound's
	delay            subtitleOffset
	Duration         int  // seconds, 0 when unknown
	fromStart        bool // asked to play from its start, whatever is remembered; until it has

	hd           bool // a Cast device didn't play it above 1080p
	noApp        bool // nor did its YouTube app take it
	afterMessage bool // only the automatic resume must leave a sleeping TV alone
}

// prepared is a video ready to send.
type prepared struct {
	title   string // "" keeps the one it has
	length  float64
	resume  int
	file    string      // sent as it is
	convert *Conversion // or this, its Inputs filled in for a file
	media   []Media     // or still to be relayed, for a link or a library's
	page    *Page       // the address they're from
	remote  string      // or fetched by the TV from a library's server: the address holds its token
	mime    string      // the remote's
	app     string      // or a YouTube video, for the TV's YouTube app
	subs    string      // a file in dir, or beside the video
	dir     string      // its own files, removed with it
	uhd     bool
	of      places.Media // which video this is, to know it again
	notice  string       // what status says once it plays, of a place that it doesn't go on from
}

// live is for a live stream's conversion: it can't start further in, so it only starts over
// where the stream is now.
func (v *prepared) live() bool { return v != nil && v.convert != nil && v.convert.Live }

// onlyNow is live for sound, which isn't started over for a jump, as a live video is.
func (v *prepared) onlyNow() bool { return v.live() && v.convert.Music }

const noJumpLive = "a live stream can't be jumped in"

// preparer gets one video ready for one TV, away from the player's goroutine.
type preparer struct {
	library   Library // nil for none
	encoders  *Encoders
	positions *Positions
	runtime   string     // the folder for its files
	port      func() int // the relays': the server's, which DLNA_PORT=0 has it take (nil: 0)
	kind      func(tv string) string
	visit     func(ctx context.Context, link string) *Page
	resolve   func(ctx context.Context, link string, encoder *Encoder) (*Link, error)
	sound     func(ctx context.Context, link string) (*Link, error) // of its sound alone
}

// relayPort is the port the server's relays are at, which the look's guard keeps the link
// from: 0 while it has none.
func (p *preparer) relayPort() int {
	if p.port == nil {
		return 0
	}
	return p.port()
}

// found is a link looked up.
type found struct {
	*Link
	page    *Page
	endless bool // its server said no length
}

// lookUp finds what's at a link, and whether it can be fetched at all. No TV is needed for that,
// so none is woken for one that can't be.
func (p *preparer) lookUp(ctx context.Context, link string) (*found, error) {
	return p.lookUpBy(ctx, link, func() (*Link, error) { return p.resolve(ctx, link, p.encoders.Get(ctx)) })
}

// lookUpItem is lookUp for a link of the queue, or for its sound alone. That's live if nobody can tell its length.
func (p *preparer) lookUpItem(ctx context.Context, it item) (*found, error) {
	if !it.Audio {
		return p.lookUp(ctx, it.Src)
	}
	l, err := p.lookUpBy(ctx, it.Src, func() (*Link, error) { return p.sound(ctx, it.Src) })
	if err == nil && l.Duration.Float() == 0 && l.endless {
		l.Live = true
	}
	return l, err
}

func (p *preparer) lookUpBy(ctx context.Context, link string, resolve func() (*Link, error)) (*found, error) {
	if demomode.Active() != nil {
		return nil, demomode.ErrOutside
	}
	page := p.visit(ctx, link)
	l, err := resolve()
	if err != nil {
		return nil, err
	}
	// A server at home that was asleep is up by now. Not for a name that anyone could have: its
	// server has had a say since, and the name may lead home only now
	if u, err := url.Parse(link); err == nil && page.missed && looksAtHome(u.Hostname()) {
		page = p.visit(ctx, link)
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	f := &found{Link: l, page: page}
	for _, m := range l.Media {
		answer, why := newRelay("", m, page, p.relayPort()).glimpse(ctx)
		if why != nil {
			return nil, why
		}
		f.endless = f.endless || endless(answer, m.URL)
	}
	return f, nil
}

// AppOnly lets the CLI pass a receiver link through. Only the caster
// reads stdin, so defer that decision to parse, before it starts a service.
func AppOnly(args []string) bool {
	if len(args) > 0 && (args[0] == "play" || args[0] == "add") {
		args = args[1:]
	}
	items, flags, _, _, err := playOptions(args)
	return err == nil && !flags["--library"] && (flags["--stdin"] || allForApp(items, flags["--transcode"], usesCast(tvLine(""))))
}

func allForApp(links []string, transcode, cast bool) bool {
	return len(links) > 0 && !slices.ContainsFunc(links, func(s string) bool {
		return !IsURL(s) || !forApp(item{Src: s, Kind: "url", Transcode: transcode}, cast)
	})
}

// forApp says whether a video is one for a Cast device's YouTube app.
func forApp(it item, cast bool) bool {
	return cast && it.Kind == "url" && !it.noApp && !it.Transcode && !it.Audio && youtubeVideo(it.Src) != ""
}

// prepare gets it ready for a TV. link is what lookUp found, for a link that isn't for an app.
func (p *preparer) prepare(ctx context.Context, it item, link *found, t *tv, from int, note func(string)) (*prepared, error) {
	if demo := demomode.Active(); demo != nil && (it.Kind != "file" || !demo.AllowsMediaFile(it.Src)) {
		return nil, demomode.ErrOutside
	}
	resume := from
	if from < 0 {
		resume = p.resumeAt(it)
	}
	target := Target{}
	if t.cast() {
		if forApp(it, true) {
			id := youtubeVideo(it.Src)
			return &prepared{app: id, resume: resume, title: youtubeTitle(id)}, ctx.Err()
		}
		target = CastTarget(t.model, p.kind(t.name))
		if it.hd {
			target = target.And(Target{MaxHeight: 1080})
		}
	}
	return p.prepareFor(ctx, it, link, target, resume, from >= 0, note)
}

// resumeAt is where a video starts: where it was stopped, else a YouTube link's own t= (the
// browser extension sends one).
func (p *preparer) resumeAt(it item) int {
	if place, ok := p.remembered(it); ok {
		return place.ResumeAt()
	}
	if it.Kind == "url" {
		return youtube.Start(it.Src)
	}
	return 0
}

// prepareFor gets it ready for what plays it, from `resume` seconds in. A library may know where
// it was stopped when nothing here does, unless the place was asked for.
func (p *preparer) prepareFor(ctx context.Context, it item, link *found, target Target, resume int, asked bool, note func(string)) (v *prepared, err error) {
	if demo := demomode.Active(); demo != nil && (it.Kind != "file" || !demo.AllowsMediaFile(it.Src)) {
		return nil, demomode.ErrOutside
	}
	dir, err := os.MkdirTemp(p.runtime, "item")
	if err != nil {
		return nil, err
	}
	defer func() { // it's the caller's once it's ready, a fault on the way included
		if v == nil {
			os.RemoveAll(dir)
		}
	}()
	encoder := func() *Encoder { return p.encoders.Get(ctx) }
	switch it.Kind {
	case "library":
		v, err = p.fromLibrary(ctx, it, target, asked, resume, dir, encoder, note)
	case "url":
		if link.qualityNotice != "" {
			note(link.qualityNotice)
			rimokonlog.LogSafe("cast", "WARN", link.qualityNotice, "")
		}
		v = p.link(it, link, target, resume, encoder)
	case computerSound:
		v, err = p.computer(ctx)
	default:
		v, err = p.file(ctx, it, target, asked, resume, dir, encoder, note)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if c := v.convert; c != nil && c.ToneMap != "" {
		can, dull := canToneMap(ctx), c.mapped()
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case !can:
			c.dropToneMap()
			if dull {
				note(noToneMap)
				rimokonlog.LogSafe("cast", "WARN", noToneMap, "")
			}
		case c.mapped():
			note("Converting HDR to SDR (BT.709, up to 1080p)")
		}
	}
	v.dir = dir
	return v, nil
}

func (p *preparer) file(ctx context.Context, it item, target Target, asked bool, resume int, dir string, encoder func() *Encoder, note func(string)) (*prepared, error) {
	demo := demomode.Active()
	if demo != nil && !demo.AllowsMediaFile(it.Src) {
		return nil, demomode.ErrOutside
	}
	if st, err := os.Stat(it.Src); err != nil || !st.Mode().IsRegular() {
		return nil, &Error{"file is gone: " + it.Src, "the file is gone"}
	}
	of := places.FileMedia(it.Src) // before it's read: a file that's replaced meanwhile isn't this one
	info, err := Probe(ctx, it.Src)
	if err != nil {
		return nil, err
	}
	v := &prepared{length: info.Duration, resume: resume, of: of}
	if !asked {
		if v.notice = p.placeLost(it, info.Duration); v.notice != "" {
			v.resume = 0
		}
	}
	music := info.audioOnly()
	if it.Audio && info.first("audio") == nil {
		return nil, &Error{"there's no sound in " + filepath.Base(it.Src), "there's no sound in the file"}
	}
	if isAudioFile(it.Src) || music || it.Audio {
		if !music && !it.Audio {
			return nil, &Error{"not an audio-only file", "not an audio-only file"}
		}
		if it.Transcode || !music || !info.directMusic(it.Src) {
			v.convert = asMP3(it.Src)
		} else {
			v.file = it.Src
		}
		return v, nil
	}
	if it.Subs && demo == nil {
		note("Looking for subtitles…")
		v.subs = FindSubs(ctx, it.Src, info, dir)
	}
	_, ext := py.Splitext(it.Src)
	if demo != nil {
		encoder = func() *Encoder { return nil }
	}
	r := Prepare(Job{Info: info, Ext: ext, Transcode: it.Transcode}, target, encoder)
	if demo != nil && r.Convert != nil {
		return nil, &Error{"the demo plays compatible MP4 clips directly", "demo conversion is disabled"}
	}
	v.uhd = r.UHD
	if v.convert = r.Convert; r.Convert == nil {
		v.file = it.Src
	} else {
		r.Convert.Inputs = []string{it.Src}
	}
	return v, nil
}

func (p *preparer) link(it item, l *found, target Target, resume int, encoder func() *Encoder) *prepared {
	if l.Live {
		resume = 0
	}
	if it.Audio {
		c := asMP3()
		c.Live = l.Live
		return &prepared{title: l.Title, length: l.Duration.Float(), resume: resume, convert: c, media: l.Media, page: l.page}
	}
	r := Prepare(Job{Info: l.Info, Stream: true, Transcode: it.Transcode, Live: l.Live}, target, encoder)
	return &prepared{title: l.Title, length: l.Duration.Float(), resume: resume, convert: r.Convert, media: l.Media, page: l.page, uhd: r.UHD}
}

// resolveLibrary checks a saved queue entry against the current server before
// touching a renderer. Its return value belongs only to this playback attempt.
func (p *preparer) resolveLibrary(ctx context.Context, it item, note func(string)) (*LibraryVideo, error) {
	if p.library == nil {
		return nil, errors.New("this cast can't play from a media library")
	}
	note("Asking the library…")
	if it.Server != "" {
		same, name, err := p.library.SameServer(it.Src, it.Server)
		if err != nil {
			return nil, err
		}
		if !same {
			return nil, errors.New("the library " + name + " is another server now; find this video there again")
		}
	}
	return p.library.Playable(ctx, it.Src)
}

// fromLibrary: the TV fetches it from the server itself when it can play the file as it is, and
// can reach the server. Otherwise ffmpeg converts it as for a link, through the relay, which
// adds the token: no other program's command line or environment ever holds it.
func (p *preparer) fromLibrary(ctx context.Context, it item, target Target, asked bool, resume int, dir string, encoder func() *Encoder, note func(string)) (*prepared, error) {
	found := it.resolved
	if found == nil {
		var err error
		found, err = p.resolveLibrary(ctx, it, note)
		if err != nil {
			return nil, err
		}
	}
	if _, ok := p.remembered(it); !asked && !ok {
		resume = int(found.Position) // nothing remembered here: where the server says it was stopped
	}
	server := it.Server
	if server == "" {
		server, _ = p.library.Server(it.Src)
	}
	v := &prepared{title: found.Title, length: found.Duration, resume: resume, of: places.Media{Server: server}}
	if it.Subs && !it.Audio && found.Subs != nil {
		note("Fetching subtitles…")
		v.subs = p.library.FetchSubs(ctx, found.Subs, dir)
		if srt := filepath.Join(dir, "subs.srt"); v.subs != "" && !strings.HasSuffix(v.subs, ".srt") {
			if !ToSRT(ctx, v.subs, srt) {
				srt = ""
			}
			v.subs = srt
		}
	}
	if found.Resource != nil && found.TVURL != "" && !it.Transcode && !it.Audio && resume == 0 && v.subs == "" && TVCanReach(found.TVURL) {
		v.remote, v.mime = found.TVURL, found.MIME
		return v, nil
	}
	// A Cast device goes by the file's extension: the one its container's type has
	j := Job{Ext: extOf(found.MIME), Transcode: it.Transcode, Stream: found.Info == nil || !TVCanReach(found.TVURL)}
	if found.Info != nil {
		j.Info = *found.Info
	}
	r := Ready{Convert: asMP3()}
	if !it.Audio {
		r = Prepare(j, target, encoder)
	}
	if v.uhd = r.UHD; r.Convert == nil {
		v.remote, v.mime = found.TVURL, found.MIME
		return v, nil
	}
	// The user gave Beam the library's address; it's the page of its own video
	v.convert, v.media = r.Convert, []Media{found.Media}
	if found.Resource != nil {
		v.media[0].Resource = found.Resource
	} else {
		v.page = p.visit(theUsersOwn(ctx), found.Media.URL)
	}
	return v, nil
}

// extOf is the extension of a container's type, "" for one Beam has none for.
func extOf(mime string) string {
	for _, ext := range []string{".mp4", ".mov", ".mkv", ".webm", ".ts", ".avi"} {
		if mediaMIME[ext] == mime {
			return ext
		}
	}
	return ""
}

// youtubeVideo is the YouTube video a link is of, "" for any other link.
func youtubeVideo(link string) string {
	if !youtube.LinkRe.MatchString(link) {
		return ""
	}
	id, err := youtube.ParseID(py.Strip(link))
	if err != nil {
		return ""
	}
	return id
}

// oembed says what a YouTube video is called (a var for the tests).
var oembed = "https://www.youtube.com/oembed?format=json&url="

// youtubeTitle is a YouTube video's title, "" when it can't be had: it's only shown.
func youtubeTitle(id string) string {
	answer, err := urlopen.Text(oembed+py.QuoteSafe("https://www.youtube.com/watch?v="+id, ""), nil, nil, 5*time.Second)
	if err != nil {
		return ""
	}
	said, _ := py.LoadText([]byte(answer))
	return py.Head(text(py.AsObject(said).Get("title")), 300)
}
