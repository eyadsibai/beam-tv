package caster

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Encoder is a graphics card's video encoder, as ffmpeg knows it.
type Encoder struct {
	Kind   string // videotoolbox, nvenc or vaapi
	Name   string // hevc_vaapi, h264_nvenc, ...
	Device string // VA-API's render node
}

func (e *Encoder) hevc() bool { return e != nil && strings.HasPrefix(e.Name, "hevc_") }

// Encoders finds this computer's encoder, once: the first that works of VideoToolbox (on a
// Mac), NVENC and VA-API, HEVC before H.264.
type Encoders struct {
	Log func(line string) // told which one was found

	mu     sync.Mutex
	looked bool
	found  *Encoder

	// for the tests: this computer's, when empty
	goos, nvidia, dri string
	works             func(ctx context.Context, args ...string) bool
}

// Get is the encoder to use, or nil for the CPU. CAST_HWENC picks a kind, or turns them off.
func (e *Encoders) Get(ctx context.Context) *Encoder {
	pref, _ := config.Setting("CAST_HWENC", "auto")
	pref = py.Lower(py.Strip(pref))
	if slices.Contains([]string{"off", "none", "cpu", "0", "false"}, pref) {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.looked {
		return e.found
	}
	found := e.look(ctx, pref)
	if ctx.Err() != nil {
		return nil // stopped while looking: nothing is known
	}
	e.looked, e.found = true, found
	if found != nil && e.Log != nil {
		e.Log(strings.TrimSpace("hardware encoder: " + found.Name + " " + found.Device))
	}
	return found
}

func (e *Encoders) look(ctx context.Context, pref string) *Encoder {
	works := e.works
	if works == nil {
		works = encoderWorks
	}
	or := func(s, def string) string {
		if s == "" {
			return def
		}
		return s
	}
	wants := func(kind string) bool { return pref == "auto" || pref == kind }
	// A tenth of a second of black, encoded and thrown away. Big enough for every encoder:
	// AMD's hevc_vaapi takes nothing under 130 wide, and NVENC has its least sizes too
	black := []string{"-f", "lavfi", "-i", "color=c=black:s=640x360:d=0.1", "-frames:v", "1"}
	quiet := []string{"-hide_banner", "-loglevel", "error"}
	try := func(kind string) *Encoder {
		for _, codec := range []string{"hevc_", "h264_"} {
			if works(ctx, slices.Concat(quiet, black, []string{"-c:v", codec + kind, "-f", "null", "-"})...) {
				return &Encoder{Kind: kind, Name: codec + kind}
			}
		}
		return nil
	}
	if wants("videotoolbox") && or(e.goos, runtime.GOOS) == "darwin" {
		if found := try("videotoolbox"); found != nil {
			return found
		}
	}
	if _, err := os.Stat(or(e.nvidia, "/dev/nvidia0")); wants("nvenc") && err == nil {
		if found := try("nvenc"); found != nil {
			return found
		}
	}
	if !wants("vaapi") {
		return nil
	}
	dri := or(e.dri, "/dev/dri")
	entries, _ := os.ReadDir(dri) // sorted by name
	for _, n := range entries {
		if !strings.HasPrefix(n.Name(), "renderD") {
			continue
		}
		dev := filepath.Join(dri, n.Name())
		for _, name := range []string{"hevc_vaapi", "h264_vaapi"} {
			if works(ctx, slices.Concat(quiet, []string{"-vaapi_device", dev}, black,
				[]string{"-vf", "format=nv12,hwupload", "-c:v", name, "-f", "null", "-"})...) {
				return &Encoder{Kind: "vaapi", Name: name, Device: dev}
			}
		}
	}
	return nil
}

// encoderWorks is one try of an encoder; a hung or missing ffmpeg counts as none.
func encoderWorks(ctx context.Context, args ...string) bool {
	r, err := run(ctx, 5*time.Second, "", "ffmpeg", args...)
	return err == nil && r.code == 0
}

// Conversion is how ffmpeg turns media into a stream its TV plays.
type Conversion struct {
	Inputs   []string // a file, or a link's picture and perhaps its sound, at the relay's addresses
	From     []string // what comes before an input that's neither
	Program  string   // the ffmpeg that can read it, "" for the PATH's
	Live     bool     // it can't be started further in
	MP4      bool     // in fragments, for a Cast device; else Matroska
	ToneMap  string   // toneMapFilter's, in Video or Fallback or both, for an HDR picture
	Music    bool     // only the audio track, in an MP3 stream
	Pre      []string // the encoder's device, before the inputs
	Video    []string
	Fallback []string // Video on the CPU, for when the graphics card's encoder fails; nil when there's no other way
	Audio    []string
}

// relayOnly is what ffmpeg may read a link by: HTTP, which only the relay answers (ffmpegEnv), and
// an encrypted playlist's pieces. Nothing on this computer, and nothing that a proxy can't stop.
var relayOnly = []string{"-protocol_whitelist", "http,tcp,crypto,data"}

func (c *Conversion) mime() string {
	if c.Music {
		return "audio/mpeg"
	}
	if c.MP4 {
		return "video/mp4"
	}
	return "video/x-matroska"
}

// Args are ffmpeg's arguments for the stream, on its stdout, from `at` seconds into the video.
func (c *Conversion) Args(at float64, onCPU bool) []string {
	video, pre := c.Video, c.Pre
	if onCPU {
		pre = nil
		if c.Fallback != nil {
			video = c.Fallback
		}
	}
	args := slices.Concat([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, pre)
	for _, in := range c.Inputs {
		if IsURL(in) {
			args = append(args, relayOnly...)
			args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5")
		}
		if at != 0 && !c.Live {
			args = append(args, "-ss", py.FloatRepr(at))
		}
		args = append(append(args, c.From...), "-i", in)
	}
	if c.Music {
		if c.Live { // each bit goes out as it's made
			args = append(args, "-flush_packets", "1")
		}
		return slices.Concat(args, []string{"-map", "0:a:0", "-vn"}, c.Audio, []string{"-f", "mp3", "pipe:1"})
	}
	sound := "0:a:0?"
	if len(c.Inputs) > 1 {
		sound = "1:a:0?"
	}
	args = slices.Concat(args, []string{"-map", "0:v:0", "-map", sound}, video, c.Audio)
	if c.MP4 { // in fragments, playable as they arrive
		return append(args, "-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1")
	}
	// Matroska, not MPEG-TS: LG's DLNA player reads a live TS stream but sits in
	// LG_TRANSITIONING and never plays it, while a live Matroska stream starts at once.
	return append(args, "-f", "matroska", "-live", "1", "pipe:1")
}

// Job is a video to get ready.
type Job struct {
	Info      Info
	Ext       string // of the file, or the one its container's MIME type has
	Stream    bool   // the TV can't fetch it itself (a link): it goes through ffmpeg, as it is if it can
	Transcode bool   // convert it whatever it is
	Live      bool
}

// Ready is how a video is sent: as it is, or converted.
type Ready struct {
	Convert *Conversion // nil: as it is. Its Inputs are the caller's to fill in
	// UHD: a Cast device gets a picture above 1080p as it is. One that can't play it says so
	// only by failing, and it's converted then
	UHD bool
}

// Prepare decides how a video goes to its TV. encoder is asked for only when the picture has
// to be converted.
func Prepare(j Job, t Target, encoder func() *Encoder) Ready {
	v, a := j.Info.first("video"), j.Info.first("audio")
	// Too big or too fast for the device: converted to fit
	fast := t.MaxFPS != 0 && v != nil && v.FPS > float64(t.MaxFPS)
	force := j.Transcode || t.MaxHeight != 0 && !v.fits(t.MaxHeight) || fast
	tall := t.Cast && !v.fits(1080)
	if !force && !j.Stream && playsAsItIs(j.Info, j.Ext, t.Cast) {
		return Ready{UHD: tall}
	}
	c := &Conversion{Live: j.Live, MP4: t.Cast, Audio: audioArgs(a, j.Transcode, t.Cast)}
	if !force && copies(v, t.Cast) {
		c.Video = []string{"-c:v", "copy"}
		return Ready{Convert: c, UHD: tall}
	}
	fps := 0
	if fast {
		fps = t.MaxFPS
	}
	c.encode(v, t, fps, encoder(), j.Transcode)
	return Ready{Convert: c}
}

// copies says whether the picture goes into the stream as it is: H.264, or HEVC but for a
// Cast device, as not every one plays it.
func copies(v *Stream, cast bool) bool {
	if v == nil {
		return false
	}
	if v.Codec == "hevc" {
		return !cast
	}
	return v.Codec == "h264" && !strings.Contains(v.PixFmt, "10") && (!cast || slices.Contains(castPix, v.PixFmt))
}

// encode sets the conversion's picture: on the graphics card with the CPU to fall back on, or
// on the CPU. HEVC up to 4K, in 10 bits when it was; H.264 up to 1080p. A Cast device gets
// 8-bit H.264 that fits its frame, a portrait video too; fps cuts the frame rate to that.
// An HDR picture stays one in 10 bits of HEVC, unless sdr asks for one that every TV shows; in
// 8 bits it's mapped to SDR (toneMapFilter), at 1080p at most, as 4K takes longer than it plays.
func (c *Conversion) encode(v *Stream, t Target, fps int, e *Encoder, sdr bool) {
	scale := ""
	if t.Cast {
		height := 1080
		if t.MaxHeight != 0 {
			height = min(height, t.MaxHeight)
		}
		scale = scaleInto(height)
		if fps != 0 {
			scale += fmt.Sprintf(",fps=%d", fps)
		}
	}
	cpuScale := scale
	if cpuScale == "" {
		cpuScale = "scale='min(1920,iw)':-2"
	}
	hdr := v != nil && v.Transfer != ""
	if hdr {
		if scale == "" {
			cpuScale = scaleInto(1080)
		}
		c.ToneMap = toneMapFilter(v.Transfer)
		cpuScale += c.ToneMap
	}
	cpu := []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-maxrate", "20M", "-bufsize", "40M",
		"-pix_fmt", "yuv420p", "-profile:v", "high", "-vf", cpuScale}
	if hdr {
		cpu = append(cpu, sdrTags...)
	}
	if e == nil {
		c.Video = cpu
		return
	}
	c.Fallback = cpu
	name := e.Name
	if t.Cast {
		name = strings.Replace(name, "hevc_", "h264_", 1)
	}
	hevc := strings.HasPrefix(name, "hevc_")
	sdr = hdr && (sdr || !hevc)
	if sdr {
		scale = cpuScale
	}
	if scale == "" {
		scale = "scale='min(1920,iw)':-2"
		if hevc {
			scale = "scale='min(3840,iw)':-2"
		}
	}
	tenBit := hevc && !sdr && v != nil && (hdr || strings.Contains(v.PixFmt, "10") || strings.Contains(v.PixFmt, "12"))
	pix, vaapiPix, profile := "yuv420p", "nv12", []string(nil)
	if tenBit {
		pix, vaapiPix, profile = "p010le", "p010", []string{"-profile:v", "main10"}
	}
	switch e.Kind {
	case "vaapi":
		if !hevc {
			profile = []string{"-profile:v", "high"}
		}
		c.Pre = []string{"-vaapi_device", e.Device}
		c.Video = slices.Concat([]string{"-vf", scale + ",format=" + vaapiPix + ",hwupload", "-c:v", name}, profile, []string{"-qp", "20"})
	case "videotoolbox":
		c.Video = slices.Concat([]string{"-vf", scale, "-pix_fmt", pix, "-c:v", name}, profile,
			[]string{"-b:v", "25M", "-maxrate", "35M", "-bufsize", "70M", "-allow_sw", "1"})
	default:
		c.Video = slices.Concat([]string{"-vf", scale, "-pix_fmt", pix, "-c:v", name}, profile,
			[]string{"-preset", "p4", "-cq", "21", "-maxrate", "35M", "-bufsize", "70M"})
	}
	if sdr {
		c.Video = append(c.Video, sdrTags...)
	}
}

// scaleInto is ffmpeg's filter into a 16:9 frame this tall: both sides bounded (a portrait
// video too), the aspect ratio kept, even sizes, and never enlarged.
func scaleInto(height int) string {
	return fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		height*16/9, height)
}

// The sound a TV plays when it's copied into the stream, and a Cast device.
var (
	streamAudio = []string{"aac", "ac3", "eac3", "mp3", "mp2"}
	castAudio   = []string{"aac", "mp3"}
)

func audioArgs(a *Stream, transcode, cast bool) []string {
	keep := streamAudio
	if cast {
		keep = castAudio
	}
	if a != nil && !transcode && slices.Contains(keep, a.Codec) {
		return []string{"-c:a", "copy"}
	}
	return []string{"-c:a", "aac", "-b:a", "320k"}
}
