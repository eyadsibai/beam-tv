package caster

import (
	"context"

	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
)

// Library is Beam's media libraries (Jellyfin and Plex) as the caster uses them. A video's
// source is library:<name>:<id>. An error says what's wrong; one whose message names a video
// is an *Error, whose LogMessage doesn't.
type Library interface {
	// Describe is the videos these stand for, in order, with their titles. They may lack the
	// library: prefix, and the name when there's one library. With folder, an episode brings
	// the rest of its season.
	Describe(ctx context.Context, srcs []string, folder bool) ([]Titled, error)
	// Server is what tells the video's server from another that's given its library's name
	// later. It asks no server.
	Server(src string) (string, error)
	// SameServer says whether the video's library is still on the server that Server gave when
	// it was queued; name is the library's. It asks no server.
	SameServer(src, recorded string) (same bool, name string, err error)
	// Playable is all it takes to play a video. Its links and headers hold the library's
	// token: they go to the TV and the relay only.
	Playable(ctx context.Context, src string) (*LibraryVideo, error)
	// FetchSubs keeps the subtitles in a file in dir, in the format the server has; "" when
	// they can't be had.
	FetchSubs(ctx context.Context, subs *LibrarySubs, dir string) string
}

// Titled is a library's video and what it's called.
type Titled struct{ Src, Title string }

// LibraryVideo is a library's video, ready to play.
type LibraryVideo struct {
	Resource *dlna.Resource // only for a media server with an approved origin and pinned address
	Title    string
	Duration float64 // seconds
	Position float64 // where the server says it was stopped
	MIME     string  // of the file as it is
	TVURL    string  // for a TV that fetches the file itself, the token in it
	Media    Media   // for ffmpeg: its link, and the headers with the token
	Info     *Info   // what ffprobe would say; nil when the server doesn't
	Subs     *LibrarySubs
}

// LibrarySubs are a library video's subtitles, on its server.
type LibrarySubs struct {
	Media
	Format string // srt, ass, ...
}
