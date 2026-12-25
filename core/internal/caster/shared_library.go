package caster

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/library"
)

// Libraries is the media libraries that beam library sets up, for the caster.
type Libraries struct{}

func (Libraries) Describe(ctx context.Context, srcs []string, folder bool) ([]Titled, error) {
	found, err := library.Describe(ctx, srcs, folder)
	if err != nil {
		return nil, libraryError(err)
	}
	out := make([]Titled, len(found))
	for i, t := range found {
		out[i] = Titled(t)
	}
	return out, nil
}

func (Libraries) Server(src string) (string, error) {
	l, _, err := library.ParseSrc(src)
	if err != nil {
		return "", libraryError(err)
	}
	return l.Identity(), nil
}

func (Libraries) SameServer(src, recorded string) (same bool, name string, err error) {
	l, _, err := library.ParseSrc(src)
	if err != nil {
		return false, "", libraryError(err)
	}
	return l.SameServer(recorded), l.Name, nil
}

func (Libraries) Playable(ctx context.Context, src string) (*LibraryVideo, error) {
	p, err := library.Play(ctx, src)
	if err != nil {
		return nil, libraryError(err)
	}
	return libraryVideo(p), nil
}

func libraryVideo(p *library.Playable) *LibraryVideo {
	v := &LibraryVideo{Resource: p.Resource, Title: p.Title, Duration: float64(p.Duration), Position: float64(p.Position), MIME: p.MIME, TVURL: p.TVURL,
		Media: Media{URL: p.URL, Headers: headersObject(p.Headers)}}
	if p.Info != nil {
		v.Info = &Info{Format: p.Info.Format, Duration: v.Duration}
		for _, s := range p.Info.Streams {
			v.Info.Streams = append(v.Info.Streams, Stream{Index: s.Index, Type: s.Type, Codec: s.Codec, PixFmt: s.PixFmt,
				Width: s.Width, Height: s.Height, FPS: s.FPS})
		}
	}
	if s := p.Subtitles; s != nil {
		v.Subs = &LibrarySubs{Media: Media{Resource: s.Resource, URL: s.URL, Headers: headersObject(s.Headers)}, Format: s.Format}
	}
	return v
}

func (Libraries) FetchSubs(ctx context.Context, subs *LibrarySubs, dir string) string {
	headers := http.Header{}
	if subs.Headers != nil {
		for _, k := range subs.Headers.Keys {
			headers[k] = []string{text(subs.Headers.Get(k))}
		}
	}
	path, err := library.FetchSubtitles(ctx, &library.Subtitles{Resource: subs.Resource, URL: subs.URL, Headers: headers, Format: subs.Format}, dir)
	if err != nil {
		return "" // the video plays without
	}
	return path
}

// headersObject is headers as the relay takes a link's.
func headersObject(h http.Header) *py.Object {
	o := py.NewObject()
	for _, k := range slices.Sorted(maps.Keys(h)) {
		if len(h[k]) > 0 {
			o.Set(k, h[k][0])
		}
	}
	return o
}

// libraryError keeps what a library's error says for the log, when the message names what that
// mustn't.
func libraryError(err error) error {
	var e *library.Error
	if errors.As(err, &e) && e.ForLog != "" {
		return &Error{e.Msg, e.ForLog}
	}
	return err
}
