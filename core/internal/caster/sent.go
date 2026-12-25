package caster

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Sent is what a TV, or several, can fetch: a video as it is or converted, and its subtitles.
type Sent struct {
	only    []string    // two doors open during a move: the token belongs to one TV, and this computer
	File    string      // sent as it is
	Convert *Conversion // or this
	Shared  *sharing    // one run of it, for every TV in a broadcast that plays this format
	Subs    string      // a subtitle file, "" for none
	Cast    bool        // for Cast devices: their web player needs to be let in from another site

	delay  subtitleOffset // immutable for this load, including repeated HTTP requests
	server *Server
	token  string
	ended  context.Context // done once it's taken back
	end    context.CancelFunc
	done   atomic.Bool
	failed atomic.Bool

	mu      sync.Mutex
	fetches map[string]*Fetch // of a conversion, by the address of the TV that fetched it
	asked   map[string]bool   // the same, of the TVs that fetched a file, whatever parts of it
}

// Fetch counts all bytes received and tracks the most recent continuous run of reads.
type Fetch struct {
	Bytes       int64
	First, Last time.Time // first and last parts of that run
}

// Fetched counts bytes across the requested addresses (all, when none are given).
// For timing, it takes the newest sustained run from one address.
func (v *Sent) Fetched(ips ...string) (f Fetch) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for ip, one := range v.fetches {
		if len(ips) > 0 && !slices.Contains(ips, ip) {
			continue
		}
		f.Bytes += one.Bytes
		if one.Last.Sub(one.First) >= flowFor && one.Last.After(f.Last) {
			f.First, f.Last = one.First, one.Last
		}
	}
	return f
}

// Reached says whether a TV has got anything of it at all, a file or a conversion, at these addresses
// (all, when none are given).
func (v *Sent) Reached(ips ...string) bool {
	if v.Fetched(ips...).Bytes > 0 {
		return true
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for ip := range v.asked {
		if len(ips) == 0 || slices.Contains(ips, ip) {
			return true
		}
	}
	return false
}

// asks notes that the TV at this address is sent some of the file.
func (v *Sent) asks(from string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.asked == nil {
		v.asked = map[string]bool{}
	}
	v.asked[from] = true
}

// took notes that the TV at this address has taken n more bytes of it.
func (v *Sent) took(from string, n int) {
	if n <= 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.server.clock()
	if v.fetches == nil {
		v.fetches = map[string]*Fetch{}
	}
	f := v.fetches[from]
	if f == nil {
		f = &Fetch{First: now}
		v.fetches[from] = f
	} else if now.Sub(f.Last) > flowGap {
		f.First = now
	}
	f.Bytes, f.Last = f.Bytes+int64(n), now
}

// flowing: a TV that has taken the conversion for a while, and still takes more, plays it, as a
// TV only takes what it has room for. (One that fills its buffer and plays nothing stops taking
// any.) For a TV that never says that it plays (an LG, given a 4K one).
func (f Fetch) flowing(now time.Time) bool {
	return f.Last.Sub(f.First) >= flowFor && now.Sub(f.Last) <= flowGap
}

// How long a TV takes a conversion for before that says it plays it, and the longest it may take
// nothing in between
const (
	flowFor = 15 * time.Second
	flowGap = 3 * time.Second
)

// Send makes something fetchable, at an address of its own.
func (s *Server) Send(v *Sent) {
	v.server, v.token = s, secret(12)
	v.ended, v.end = context.WithCancel(context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		s.sent = map[string]*Sent{}
	}
	s.sent[v.token] = v
}

// Back takes it back: its address means nothing from now on, and its conversions end.
func (v *Sent) Back() {
	v.server.mu.Lock()
	delete(v.server.sent, v.token)
	v.server.mu.Unlock()
	v.end()
	if v.Shared != nil {
		v.Shared.kill()
	}
}

// Done says whether a conversion has been sent to its end.
func (v *Sent) Done() bool { return v.done.Load() }

// Failed says whether ffmpeg gave up on it the last time: for a shared one, the ffmpeg that the
// TV at those addresses read.
func (v *Sent) Failed(tv ...string) bool {
	if v.Shared != nil {
		brokeOff, _ := v.Shared.end(tv)
		return brokeOff
	}
	return v.failed.Load()
}

// FilePath and StreamPath are what follows the base in the video's address. A conversion starts
// `at` seconds in, and n makes its address a new one for a TV that keeps what it has fetched.
func (v *Sent) FilePath() string {
	return "/file/" + v.token + "/" + py.Quote(v.File[strings.LastIndexByte(v.File, '/')+1:])
}

func (v *Sent) StreamPath(at, n int) string {
	if v.Convert.Music {
		return fmt.Sprintf("/stream/%s/audio.mp3?t=%d&n=%d", v.token, at, n)
	}
	ext := "mkv"
	if v.Convert.MP4 {
		ext = "mp4"
	}
	return fmt.Sprintf("/stream/%s/video.%s?t=%d&n=%d", v.token, ext, at, n)
}

// SubsPath is where the subtitles are, as srt or vtt. A conversion's start is in the path, so
// the name still ends in its kind for the TVs that look at it.
func (v *Sent) SubsPath(ext string, at float64) string {
	from := ""
	if at >= 1 {
		from = "/t" + strconv.Itoa(int(at))
	}
	return "/subs/" + v.token + from + "/subtitles." + ext
}

var mediaMIME = map[string]string{".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".mkv": "video/x-matroska",
	".webm": "video/webm", ".ts": "video/mp2t", ".avi": "video/x-msvideo",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4"}

// MIME is a media file's type, by its name.
func MIME(path string) string {
	_, ext := py.Splitext(path)
	if m := mediaMIME[py.Lower(ext)]; m != "" {
		return m
	}
	return "video/mp4"
}
