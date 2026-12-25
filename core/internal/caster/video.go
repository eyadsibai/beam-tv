// Package caster is the Go beam's own caster, in the making (docs/go-redesign.md, phase 8,
// track C): what `cast` does in Python. Nothing uses it yet.
//
// This part gets a video ready: what's in it, whether the TV plays it as it is, how ffmpeg is
// to convert it when not, its subtitles, what a link stands for, and where it was stopped.
package caster

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Stream is one stream of a video: a picture, a sound track or subtitles.
type Stream struct {
	Index           int
	Type            string // video, audio or subtitle
	Codec           string // as ffprobe names it, "" when unknown
	PixFmt          string
	Transfer        string  // a recognised PQ or HLG transfer, otherwise empty
	Width, Height   int     // 0 when unknown
	FPS             float64 // frames a second, 0 when unknown
	Default         bool    // played unless another is picked
	AttachedPicture bool    // album artwork, not a moving picture
}

// Info is what ffprobe says of a video.
type Info struct {
	Format   string // its container, as ffprobe names it: "mov,mp4,m4a,3gp,3g2,mj2"
	Duration float64
	HDR      bool
	Streams  []Stream
}

// first is the first stream of a type, or nil.
func (i Info) first(kind string) *Stream {
	for n := range i.Streams {
		if i.Streams[n].Type == kind {
			return &i.Streams[n]
		}
	}
	return nil
}

// audioOnly recognizes a music track even if the container has embedded cover artwork.
func (i Info) audioOnly() bool {
	audio := i.first("audio")
	return audio != nil && audio.Codec != "" && !slices.ContainsFunc(i.Streams, func(s Stream) bool {
		return s.Type == "video" && !s.AttachedPicture
	})
}

// directMusic requires the extension, container and codec to agree with the HTTP
// media type. Other audio is converted to a stereo MP3 stream for either receiver.
func (i Info) directMusic(path string) bool {
	_, ext := py.Splitext(path)
	codec := i.first("audio").Codec // only called for verified audio-only files
	switch py.Lower(ext) {
	case ".mp3":
		return i.Format == "mp3" && codec == "mp3"
	case ".m4a":
		return strings.HasPrefix(i.Format, "mov,mp4") && codec == "aac"
	default:
		return false
	}
}

// ParseInfo reads `ffprobe -of json`.
func ParseInfo(data []byte) (Info, error) {
	v, err := py.Load(data)
	if err != nil {
		return Info{}, err
	}
	return infoOf(py.AsObject(v)), nil
}

func infoOf(o *py.Object) Info {
	var i Info
	format := py.AsObject(o.Get("format"))
	i.Format = text(format.Get("format_name"))
	i.Duration = number(format.Get("duration"))
	list, _ := o.Get("streams").([]any)
	for _, x := range list {
		s := py.AsObject(x)
		st := Stream{Index: int(number(s.Get("index"))), Type: text(s.Get("codec_type")), Codec: text(s.Get("codec_name")),
			PixFmt: text(s.Get("pix_fmt")), FPS: frameRate(s), Default: py.Truthy(py.AsObject(s.Get("disposition")).Get("default")),
			AttachedPicture: py.Truthy(py.AsObject(s.Get("disposition")).Get("attached_pic"))}
		st.Width, st.Height = size(s)
		if st.Type == "video" && !st.AttachedPicture {
			// Match the picture mapped as 0:v:0. A later HDR track must
			// never change the brightness of the selected SDR stream.
			switch text(s.Get("color_transfer")) {
			case pq, hlg:
				st.Transfer = text(s.Get("color_transfer"))
				if i.first("video") == nil {
					i.HDR = true
				}
			}
		}
		i.Streams = append(i.Streams, st)
	}
	return i
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// number is a JSON number, or one in a string; 0 for anything else.
func number(v any) float64 {
	switch t := v.(type) {
	case py.Number:
		return t.Float()
	case int:
		return float64(t)
	case float64:
		return t
	case string:
		if f, ok := py.ParseFloat(t); ok {
			return f
		}
	}
	return 0
}

// size is a picture's width and height, 0 for one that isn't said; both are 0 when either
// isn't a number, as nothing is known then.
func size(o *py.Object) (w, h int) {
	for _, d := range []struct {
		key string
		to  *int
	}{{"width", &w}, {"height", &h}} {
		v := o.Get(d.key)
		if s, ok := v.(string); ok && s != "" {
			n, ok := py.Int(s)
			if !ok || !n.IsInt64() {
				return 0, 0
			}
			*d.to = int(n.Int64())
			continue
		}
		*d.to = int(number(v))
	}
	return w, h
}

// frameRate is a picture's frames a second (ffprobe's "60000/1001", or yt-dlp's number), or 0
// when unknown. The average first: a variable-rate file's r_frame_rate can be its time base
// (1000/1).
func frameRate(o *py.Object) float64 {
	for _, key := range []string{"avg_frame_rate", "r_frame_rate", "fps"} {
		v := o.Get(key)
		r := number(v)
		if s, ok := v.(string); ok {
			if n, d, ok := strings.Cut(s, "/"); ok {
				r = 0
				if by := number(d); by != 0 {
					r = number(n) / by
				}
			}
		}
		if r > 0 {
			return r
		}
	}
	return 0
}

// fits says whether the picture fits a 16:9 frame this tall (1920x1080 for 1080). One of an
// unknown size does.
func (s *Stream) fits(height int) bool {
	return s == nil || s.Width <= height*16/9 && s.Height <= height
}

// What an LG webOS TV plays without help. Anything else is converted.
var (
	directContainers = []string{"mov,mp4", "matroska", "mpegts"}
	directVideo      = []string{"h264", "hevc", "vp9"}
	directAudio      = []string{"aac", "ac3", "eac3", "mp3", "opus", "vorbis", "mp2"}
)

// What Google's Default Media Receiver plays as it is (every Chromecast; newer ones play
// more), by the file's extension: ffprobe calls WebM and Matroska both "matroska,webm".
var castDirect = map[string]struct {
	container    string
	video, audio []string
}{
	".mp4":  {"mov,mp4", []string{"h264"}, []string{"aac", "mp3"}},
	".m4v":  {"mov,mp4", []string{"h264"}, []string{"aac", "mp3"}},
	".mov":  {"mov,mp4", []string{"h264"}, []string{"aac", "mp3"}},
	".webm": {"matroska", []string{"vp8", "vp9"}, []string{"opus", "vorbis"}},
}

// castPix are the pixel formats a Cast device decodes: 8-bit 4:2:0 (not High 4:2:2 or 4:4:4,
// nor 10-bit).
var castPix = []string{"", "yuv420p", "yuvj420p", "nv12"}

// playsAsItIs says whether a DLNA TV, or a Cast device, plays a video of this extension
// without converting it.
func playsAsItIs(i Info, ext string, cast bool) bool {
	v, a := i.first("video"), i.first("audio")
	if v == nil {
		return false
	}
	if cast {
		// The container must be the one the extension (and so the MIME type sent) says
		rule, ok := castDirect[py.Lower(ext)]
		return ok && strings.HasPrefix(i.Format, rule.container) && slices.Contains(rule.video, v.Codec) &&
			slices.Contains(castPix, v.PixFmt) && (a == nil || slices.Contains(rule.audio, a.Codec))
	}
	return slices.ContainsFunc(directContainers, func(c string) bool { return strings.HasPrefix(i.Format, c) }) &&
		slices.Contains(directVideo, v.Codec) && !(v.Codec == "h264" && strings.Contains(v.PixFmt, "10")) &&
		(a == nil || slices.Contains(directAudio, a.Codec))
}

// Target is the TV, or the TVs of a broadcast, a video is got ready for.
type Target struct {
	Cast      bool // over Google Cast, not DLNA
	MaxHeight int  // the tallest picture it plays, 0 for no limit known
	MaxFPS    int  // and the most frames a second
}

// What a Cast device plays, by the model it reports. The first Chromecasts and the Chromecast
// with Google TV (4K) both say just "Chromecast", so that one is unknown: sent as it is, and
// converted to 1080p if it can't play it. An Android or Google TV with Chromecast built-in
// plays 4K. Google lists the Nest Hub (once Home Hub) and Nest Hub Max as decoding H.264 up
// to 720p, and the Max only up to 30 frames a second.
var (
	castUHDModels   = []string{"ultra", "4k", "google tv streamer"}
	castHDModels    = []string{"chromecast hd"}
	cast720Models   = []string{"nest hub", "home hub"}
	cast30FPSModels = []string{"nest hub max"}
)

// CastTarget is a Cast device of this model on a TV of this kind (chromecast or androidtv).
func CastTarget(model, kind string) Target {
	m := py.Lower(model)
	is := func(models []string) bool {
		return slices.ContainsFunc(models, func(k string) bool { return strings.Contains(m, k) })
	}
	t := Target{Cast: true}
	switch {
	case device.About(kind).Cast == device.ByCastField || is(castUHDModels): // 4K: no limit a video is converted for
	case is(cast720Models):
		t.MaxHeight = 720
	case is(castHDModels):
		t.MaxHeight = 1080
	}
	if is(cast30FPSModels) {
		t.MaxFPS = 30
	}
	return t
}

// And is a target both t and o play: each limit the lower of theirs.
func (t Target) And(o Target) Target {
	lower := func(a, b int) int {
		if a == 0 || b != 0 && b < a {
			return b
		}
		return a
	}
	return Target{Cast: t.Cast, MaxHeight: lower(t.MaxHeight, o.MaxHeight), MaxFPS: lower(t.MaxFPS, o.MaxFPS)}
}

var videoExts = []string{".mp4", ".mkv", ".webm", ".mov", ".m4v", ".avi", ".ts", ".mpg", ".mpeg", ".wmv", ".flv", ".ogg"}

// IsVideo says whether the file's extension can hold video. Ogg can hold audio or video.
func IsVideo(path string) bool {
	_, ext := py.Splitext(path)
	return slices.Contains(videoExts, py.Lower(ext))
}

var audioExts = []string{".mp3", ".m4a", ".aac", ".flac", ".wav", ".oga", ".opus", ".aif", ".aiff", ".wma"}

func isAudioFile(path string) bool {
	_, ext := py.Splitext(path)
	return slices.Contains(audioExts, py.Lower(ext))
}

// FolderMedia are the videos and music in a folder, in natural track/episode order.
// Hidden files are left out; a folder that can't be read has none.
func FolderMedia(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !IsVideo(n) && !isAudioFile(n) {
			continue
		}
		if st, err := os.Stat(filepath.Join(dir, n)); err == nil && st.Mode().IsRegular() {
			names = append(names, n)
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
	for i, n := range names {
		names[i] = pathJoin(dir, n)
	}
	return names
}

// pathJoin is os.path.join(dir, name): filepath.Join would tidy dir up.
func pathJoin(dir, name string) string {
	if dir == "" || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// naturalLess compares names by their words (in any case) and their numbers in turn.
func naturalLess(a, b string) bool {
	x, y := words(a), words(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		p, q := x[i], y[i]
		if i%2 == 1 { // numbers, however long: the one with more digits is the bigger
			p, q = strings.TrimLeft(py.ASCIIDigits(p), "0"), strings.TrimLeft(py.ASCIIDigits(q), "0")
			if len(p) != len(q) {
				return len(p) < len(q)
			}
		} else {
			p, q = py.Lower(p), py.Lower(q)
		}
		if p != q {
			return p < q
		}
	}
	return len(x) < len(y)
}

// words splits s into what's between its numbers, and the numbers: the odd ones are numbers.
func words(s string) []string {
	out, start, digits := []string{}, 0, false
	for i, r := range s {
		if (py.DigitValue(r) >= 0) != digits {
			out, start, digits = append(out, s[start:i]), i, !digits
		}
	}
	out = append(out, s[start:])
	if digits { // what comes after the last number: nothing
		out = append(out, "")
	}
	return out
}
