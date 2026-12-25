package caster

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// HasPlanFlag recognizes an intended offline request, even when the flag
// has been put in the wrong place or given an unsupported value.
func HasPlanFlag(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--plan" || strings.HasPrefix(arg, "--plan=")
	})
}

// OfflinePlan describes the same decisions Prepare makes, using settings and
// one bounded local probe. Receiver models, availability and hardware encoder
// selection can only be determined during execution.
func OfflinePlan(ctx context.Context, snapshot config.DispatchSettings, tv *config.Dict, selection string, args []string) (planning.Plan, int) {
	plan := planning.New("cast")
	inputs, flags, to, all, err := playOptions(args)
	if err != nil || len(inputs) != 1 && !flags["--stdin"] {
		plan.Refuse("use rimokon cast --plan with one file or link and valid cast options")
		return plan, 2
	}
	var targets []Target
	if to != nil || all {
		names, known, err := groupNames(snapshot.Values, to)
		if err != nil {
			plan.Refuse("broadcast TV selection is missing or invalid")
			return plan, 1
		}
		for _, name := range names {
			d := known[name]
			kind := d.Value("kind")
			if kind == "" {
				kind = config.DefaultKind
			}
			t := planning.Target{Role: "tv", Name: name, Kind: kind, Selection: "broadcast", AddressSource: "configured", Capability: "supported"}
			if !device.Has(kind) {
				t.Kind, t.Capability = "unknown", "unknown"
				plan.Incomplete("a selected broadcast TV has an unknown kind")
			}
			if why := groupRefusal(kind, d.Value("host"), d.Value("remote") == "1"); why != "" {
				t.Capability, t.Mode, t.Reason = "unsupported", "skipped", why
				plan.Targets = append(plan.Targets, t)
				targets = append(targets, Target{})
				continue
			}
			plan.Targets = append(plan.Targets, t)
			targets = append(targets, offlineTarget(d))
		}
	} else {
		kind := config.DefaultKind
		if tv != nil && tv.Value("kind") != "" {
			kind = tv.Value("kind")
		}
		t := planning.TVTarget(snapshot, tv, selection, kind)
		if device.About(kind).NoNetwork { // casting doesn't go by CECTV_ADAPTER
			t = planning.SavedTVTarget(snapshot, tv, selection, kind)
		}
		// The caster's global host overrides even a saved non-Cast TV.
		if host := planning.ValueAfterExport(snapshot, config.CastAddressVariable); host != "" {
			t.AddressSource = config.CastAddressVariable
			// Ignore any lower-priority host override that TVTarget found.
			t.Name, t.SelectedName = "", ""
			_, known := config.TVs(snapshot.Values)
			if tv != nil {
				selected := tv.Value("name")
				if d := known[selected]; d != nil && d.Value("host") == tv.Value("host") && d.Value("kind") == tv.Value("kind") {
					t.SelectedName = selected
				}
			}
			if tv != nil && host == tv.Value("host") && t.SelectedName != "" {
				t.Name = t.SelectedName
			} else {
				for name, d := range known {
					if d.Value("host") == host && d.Value("kind") == kind {
						if t.Name != "" {
							t.Name = ""
							break
						}
						t.Name = name
					}
				}
			}
			if t.Name == t.SelectedName {
				t.SelectedName = ""
			}
		}
		if about := device.About(kind); about.ControlOnly && (t.AddressSource != config.CastAddressVariable || t.Name != "") {
			t.Capability, t.Mode, t.Reason = "unsupported", "skipped", about.Name+" can't take a video"
			plan.Targets = append(plan.Targets, t)
			plan.Refuse(t.Reason)
			return plan, 1
		}
		if device.About(kind).NoNetwork && t.AddressSource != config.CastAddressVariable {
			t.Capability, t.Mode, t.Reason = "unsupported", "skipped", "HDMI-CEC cannot receive cast media"
			plan.Targets = append(plan.Targets, t)
			plan.Refuse(t.Reason)
			return plan, 1
		}
		t.Capability = "supported"
		if t.AddressSource == "unconfigured" || t.Name == "" {
			plan.Incomplete("the receiver address or identity needs runtime resolution")
		}
		plan.Targets = append(plan.Targets, t)
		targets = append(targets, offlineTarget(tv))
	}
	if !slices.ContainsFunc(plan.Targets, func(t planning.Target) bool { return t.Mode != "skipped" }) {
		plan.Refuse("none of the selected TVs can take a video")
		return plan, 1
	}
	for i, t := range targets {
		if t.Cast && plan.Targets[i].Mode != "skipped" {
			plan.Incomplete("Cast receiver model and playback limits are checked at execution")
			break
		}
	}
	if flags["--stdin"] || flags["--library"] {
		unknownMedia(&plan, "input contents need runtime resolution")
		return plan, 0
	}
	source, audio := inputs[0], flags["--audio"]
	if audio && source == computerSound {
		if runtime.GOOS == "darwin" {
			plan.Refuse(errMacSound.Error())
			return plan, 1
		}
		goesAs(&plan, "convert", asMP3Stream)
		return plan, 0
	}
	// Recognize DASH manifests without opening them, including signed URL queries.
	path, _, _ := strings.Cut(source, "?")
	path, _, _ = strings.Cut(path, "#")
	plan.DASH = strings.EqualFold(filepath.Ext(path), ".mpd")
	if looksLikeURL(source) || isLibrary(source) {
		unknownMedia(&plan, "links, library items and manifests are resolved only at execution")
		return plan, 0
	}
	local := py.ExpandUser(source)
	st, err := os.Stat(local)
	if errors.Is(err, os.ErrNotExist) {
		plan.Refuse("local file is missing")
		return plan, 1
	}
	if err != nil {
		unknownMedia(&plan, "the local media file could not be inspected")
		return plan, 0
	}
	if st.IsDir() || flags["--folder"] {
		unknownMedia(&plan, "the folder's video list needs runtime resolution")
		return plan, 0
	}
	// Do not open a known special file. The probe independently checks the
	// open descriptor in case the file changes after this stat.
	if !st.Mode().IsRegular() {
		unknownMedia(&plan, "the local media source is not a regular file")
		return plan, 0
	}
	if plan.DASH {
		unknownMedia(&plan, "manifests are resolved only at execution")
		return plan, 0
	}
	formats := videoFormats
	if isAudioFile(source) {
		formats = musicFormats
	} else if !IsVideo(source) {
		unknownMedia(&plan, "the local media format needs runtime resolution")
		return plan, 0
	}
	info, err := probeAs(ctx, local, formats)
	if errors.Is(err, os.ErrNotExist) {
		plan.Refuse("local file is missing")
		return plan, 1
	}
	if music := err == nil && info.audioOnly(); music || isAudioFile(source) || audio {
		switch {
		case err != nil || info.Format == "":
			unknownMedia(&plan, "a bounded local media probe could not determine the sound's format")
		case info.first("audio") == nil || !music && !audio:
			plan.Refuse("the local file has no sound, or isn't only sound")
			return plan, 1
		case music && !flags["--transcode"] && info.directMusic(source):
			goesAs(&plan, "direct", "the TV plays this sound as it is")
		default:
			goesAs(&plan, "convert", asMP3Stream)
		}
		return plan, 0
	}
	plan.HDR = info.HDR
	video, sound := info.first("video"), info.first("audio")
	if err != nil || info.Format == "" || video == nil || video.Codec == "" || sound != nil && sound.Codec == "" {
		unknownMedia(&plan, "a bounded local media probe could not determine the video format and streams")
		return plan, 0
	}
	job := Job{Info: info, Ext: filepath.Ext(source), Transcode: flags["--transcode"]}
	for _, cast := range []bool{false, true} {
		combined := Target{Cast: cast}
		for i, t := range targets {
			if t.Cast == cast && plan.Targets[i].Mode != "skipped" {
				combined = combined.And(t)
			}
		}
		mode, reason := mediaDecision(job, combined)
		var forcing []string
		for i, t := range targets {
			if t.Cast != cast || plan.Targets[i].Mode == "skipped" {
				continue
			}
			individual, _ := mediaDecision(job, t)
			if !job.Transcode && mode != "direct" && individual == mode && plan.Targets[i].Name != "" {
				forcing = append(forcing, plan.Targets[i].Name)
			}
		}
		for i, t := range targets {
			if t.Cast != cast || plan.Targets[i].Mode == "skipped" {
				continue
			}
			plan.Targets[i].Mode, plan.Targets[i].Reason, plan.Targets[i].ForcedBy = mode, reason, forcing
		}
	}
	return plan, 0
}

func offlineTarget(tv *config.Dict) Target {
	if usesCast(tv) {
		return CastTarget("", tv.Value("kind"))
	}
	return Target{}
}

const asMP3Stream = "the sound goes out as an MP3 stream"

// goesAs is how sound goes, the same to every TV.
func goesAs(plan *planning.Plan, mode, reason string) {
	for i := range plan.Targets {
		if plan.Targets[i].Mode != "skipped" {
			plan.Targets[i].Mode, plan.Targets[i].Reason = mode, reason
		}
	}
}

func unknownMedia(plan *planning.Plan, reason string) {
	plan.Incomplete(reason)
	goesAs(plan, "unknown", reason)
}

func mediaDecision(job Job, t Target) (mode, reason string) {
	r := Prepare(job, t, func() *Encoder { return nil })
	if r.Convert == nil {
		return "direct", "the container and streams satisfy the configured transport"
	}
	if slices.Contains(r.Convert.Video, "copy") && (job.Info.first("audio") == nil || slices.Contains(r.Convert.Audio, "copy")) {
		return "repackage", "the video and audio can be copied into a supported stream container"
	}
	if r.Convert.mapped() {
		if job.Transcode || t.Cast {
			return "convert", "the HDR picture is mapped to SDR (with an ffmpeg that has zscale and tonemap)"
		}
		return "convert", "the HDR picture needs another encoding: it stays HDR with a graphics card that encodes HEVC, and is mapped to SDR otherwise"
	}
	if job.Transcode {
		return "convert", "conversion was requested"
	}
	if t.MaxHeight != 0 && !job.Info.first("video").fits(t.MaxHeight) || t.MaxFPS != 0 && job.Info.first("video") != nil && job.Info.first("video").FPS > float64(t.MaxFPS) {
		return "convert", "the video exceeds the receiver limits"
	}
	return "convert", "the selected transport needs a different video or audio encoding"
}

// What ffprobe may take a file for, by its name
const (
	videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,mpegts,mpeg,avi,asf,flv"
	musicFormats = "mp3,aac,flac,ogg,wav,w64,aiff,asf,mov,mp4,m4a,3gp,3g2,mj2"
)

// Probe a regular, open file descriptor without handing the child a source
// path, URL, headers, or Beam's settings environment. Limit demuxers to media
// containers (never playlist/concat/DASH/HLS) and permit just the file protocol.
func probeLocal(ctx context.Context, name string) (Info, error) {
	return probeAs(ctx, name, videoFormats)
}

func probeAs(ctx context.Context, name, formats string) (Info, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return Info{}, errors.New("not a regular media file")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-format_whitelist", formats, "-show_entries", "format=duration,format_name:stream=index,codec_type,codec_name,pix_fmt,width,height,avg_frame_rate,r_frame_rate,color_transfer:stream_disposition=attached_pic", "-of", "json", "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C", "HOME=/dev/null", "XDG_CONFIG_HOME=/dev/null"}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var out probeOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return Info{}, err
	}
	return ParseInfo(out.buf.Bytes())
}

type probeOutput struct{ buf bytes.Buffer }

func (p *probeOutput) Write(b []byte) (int, error) {
	if p.buf.Len()+len(b) > 1024*1024 {
		return 0, errors.New("media probe exceeded its output limit")
	}
	return p.buf.Write(b)
}
