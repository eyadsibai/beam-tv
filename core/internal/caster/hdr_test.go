package caster

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hdrMovie(t *testing.T, tr string) Info {
	t.Helper()
	input := fmt.Sprintf(`{"format":{"format_name":"matroska"},"streams":[{"codec_type":"video","codec_name":"hevc","width":3840,"height":2160,"pix_fmt":"yuv420p10le","avg_frame_rate":"60/1","color_primaries":"bt2020","color_space":"bt2020nc","color_transfer":%q},{"codec_type":"audio","codec_name":"aac"}]}`, tr)
	info, err := ParseInfo([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestHDROnlyWhenEncodingTheSelectedPicture(t *testing.T) {
	for _, tr := range []string{"smpte2084", "arib-std-b67"} {
		t.Run(tr, func(t *testing.T) {
			j := Job{Info: hdrMovie(t, tr), Ext: ".mkv"}
			idle := func() *Encoder { t.Fatal("looked up an encoder for direct or copied video"); return nil }
			if Prepare(j, Target{}, idle).Convert != nil {
				t.Fatal("a compatible TV lost direct HDR")
			}
			j.Stream = true
			if got := Prepare(j, Target{}, idle).Convert; got == nil || !slices.Equal(got.Video, []string{"-c:v", "copy"}) {
				t.Fatal("an audio or container change lost HDR")
			}
			j.Transcode = true
			for _, e := range []*Encoder{nil, {Kind: "vaapi", Name: "hevc_vaapi"}, {Kind: "nvenc", Name: "hevc_nvenc"}, {Kind: "videotoolbox", Name: "hevc_videotoolbox"}} {
				for _, tv := range []Target{{}, {Cast: true, MaxHeight: 720, MaxFPS: 24}} {
					c := Prepare(j, tv, func() *Encoder { return e }).Convert
					for _, fallback := range []bool{false, true} {
						args := c.Args(11, fallback)
						arg := func(k string) string {
							i := slices.Index(args, k)
							if i < 0 || i >= len(args)-1 {
								return ""
							}
							return args[i+1]
						}
						graph := arg("-vf")
						if strings.Count(graph, ",tonemap=") != 1 || !strings.Contains(graph, "zscale=") || !strings.Contains(graph, "gbrpf32le") || !strings.Contains(graph, "bt709") || !strings.Contains(graph, tr) {
							t.Fatalf("input %s, encoder %v, fallback=%v: no linear HDR conversion in %s", tr, e, fallback, graph)
						}
						if arg("-color_trc") != "bt709" || arg("-colorspace") != "bt709" || arg("-color_primaries") != "bt709" || arg("-color_range") != "tv" || arg("-profile:v") == "main10" {
							t.Fatal("SDR output not labelled", args)
						}
						if !strings.HasPrefix(graph, "scale=") || strings.Contains(graph, "3840") || !strings.Contains(graph, "1920") && !tv.Cast {
							t.Fatal("tone-mapped at full resolution", graph)
						}
						if tv.Cast && (!strings.Contains(graph, "fps=24") || !strings.Contains(graph, "min(720,ih)")) {
							t.Fatal("lost receiver limits", graph)
						}
						if e != nil && e.Kind == "vaapi" && !fallback && !strings.HasSuffix(graph, "format=nv12,hwupload") {
							t.Fatal("mapped after hardware upload", graph)
						}
					}
				}
			}
		})
	}
}

func TestHDRIgnoresBitDepthAndUnselectedStreams(t *testing.T) {
	for _, transfer := range []string{"bt709", "unknown", "", "smpte2084,drawtext=untrusted"} {
		i := hdrMovie(t, transfer)
		i.Streams = append(i.Streams, hdrMovie(t, "smpte2084").Streams[0])
		c := Prepare(Job{Info: i, Transcode: true}, Target{}, func() *Encoder { return nil }).Convert
		if strings.Contains(strings.Join(c.Video, " "), "tonemap") || slices.Contains(c.Video, "-color_trc") {
			t.Fatal("converted unlabelled/SDR source", c.Video)
		}
	}
	for _, kind := range []string{"audio", "video"} {
		raw := fmt.Sprintf(`{"streams":[{"codec_type":"video","color_transfer":"bt709"},{"codec_type":%q,"color_transfer":"smpte2084","disposition":{"attached_pic":1}}]}`, kind)
		i, _ := ParseInfo([]byte(raw))
		if i.HDR {
			t.Fatalf("%s side stream mislabelled the movie as HDR", kind)
		}
	}
}

func TestHDRMissingFiltersStopBeforePlayback(t *testing.T) {
	for _, missing := range []string{"tonemap", "zscale", "both"} {
		t.Run(missing, func(t *testing.T) {
			dir, ran := tools(t, map[string]string{"ffmpeg": `echo " .S zscale_extra V->V"
echo " .S tonemap_opencl V->V"
`, "ffprobe": `printf '%s\n' '{"format":{"format_name":"matroska"},"streams":[{"codec_type":"video","codec_name":"hevc","color_transfer":"smpte2084"}]}'`})
			if missing != "both" {
				other := "zscale"
				if missing == "zscale" {
					other = "tonemap"
				}
				script(t, dir, "ffmpeg", "echo ' .S "+other+" V->V'")
			}
			file := filepath.Join(dir, "movie.mkv")
			if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			p := &preparer{runtime: t.TempDir(), encoders: &Encoders{looked: true}}
			_, err := p.prepareFor(t.Context(), item{Kind: "file", Src: file, Transcode: true}, nil, Target{}, 0, true, func(string) {})
			if err == nil || !strings.Contains(err.Error(), "tonemap") || !strings.Contains(err.Error(), "zscale") {
				t.Fatal("no actionable advice before the TV gets the movie", err, ran())
			}
		})
	}
}

func TestHDRConversionWithFFmpeg(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}
	filters, err := exec.CommandContext(t.Context(), "ffmpeg", "-hide_banner", "-filters").Output()
	if err != nil || !strings.Contains(string(filters), " tonemap ") || !strings.Contains(string(filters), " zscale ") {
		t.Skip("this FFmpeg lacks the HDR filters")
	}
	for _, tr := range []string{"smpte2084", "arib-std-b67"} {
		t.Run(tr, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "hdr.mkv")
			tags := []string{"-vf", "format=yuv420p10le,setparams=range=limited:color_primaries=bt2020:color_trc=" + tr + ":colorspace=bt2020nc"}
			source := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:duration=1:rate=2", "-c:v", "ffv1", "-threads", "1"}
			if data, err := exec.CommandContext(t.Context(), "ffmpeg", append(append(source, tags...), file)...).CombinedOutput(); err != nil {
				t.Skipf("fixture unavailable: %s", data)
			}
			ctx := t.Context()
			info, err := Probe(ctx, file)
			if err != nil || !info.HDR {
				t.Fatalf("probe lost %s: %v", tr, err)
			}
			c := Prepare(Job{Info: info, Transcode: true}, Target{}, func() *Encoder { return nil }).Convert
			c.Inputs = []string{file}
			converted := filepath.Join(t.TempDir(), "sdr.mkv")
			args := c.Args(0, false)
			args[len(args)-1] = converted
			if data, err := exec.CommandContext(t.Context(), "ffmpeg", args...).CombinedOutput(); err != nil {
				t.Fatalf("conversion: %s", data)
			}
			out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=color_transfer,color_space,color_range,color_primaries,pix_fmt", "-of", "csv=p=0", converted).Output()
			// Check both the tags and the actual pixels. Merely changing
			// the tags on a straight 10-to-8-bit conversion looks washed out.
			luma := func(path string) []byte {
				t.Helper()
				raw, e := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-i", path, "-vf", "format=yuv420p", "-frames:v", "1", "-f", "rawvideo", "-").Output()
				if e != nil || len(raw) != 160*90*3/2 {
					t.Fatalf("decode: %d bytes, %v", len(raw), e)
				}
				return raw[:160*90]
			}
			before, after := luma(file), luma(converted)
			delta := 0
			for i, b := range before {
				delta += max(int(b), int(after[i])) - min(int(b), int(after[i]))
			}
			if delta < 5*len(before) {
				t.Errorf("only changed the labels: average luma change %.1f", float64(delta)/float64(len(before)))
			}
			fields := strings.Split(strings.TrimSpace(string(out)), ",")
			slices.Sort(fields)
			if err != nil || !slices.Equal(fields, []string{"bt709", "bt709", "bt709", "tv", "yuv420p"}) {
				t.Fatalf("output isn't limited-range BT.709: %q (%v)", out, err)
			}
		})
	}
}

func TestHDRUsesTheSelectedWebFormat(t *testing.T) {
	for _, label := range []string{"HDR10", "HDR10+", "HLG", "SDR", "DV", "HDR", ""} {
		t.Run(label, func(t *testing.T) {
			_, _ = tools(t, map[string]string{"yt-dlp": `printf '%s\n' '{"url":"https://media.example.test/v.mp4","protocol":"https","vcodec":"hevc","acodec":"aac","dynamic_range":"` + label + `"}'`})
			l, err := ResolveLink(t.Context(), "https://page.example.test/movie", nil)
			if err != nil {
				t.Fatal(err)
			}
			c := Prepare(Job{Info: l.Info, Stream: true, Transcode: true}, Target{}, func() *Encoder { return nil }).Convert
			got := strings.Contains(strings.Join(c.Video, " "), "tonemap=")
			if got != (label == "HLG" || label == "HDR10" || label == "HDR10+") {
				t.Errorf("selected format %q: map=%v", label, got)
			}
		})
	}
}

func TestHDRMappingWhenOnlyTheTransferIsKnown(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	filters, err := exec.CommandContext(t.Context(), ff, "-filters").Output()
	if err != nil || !strings.Contains(string(filters), " tonemap ") || !strings.Contains(string(filters), " zscale ") {
		t.Skip("no zscale/tonemap")
	}
	for _, tr := range []string{"smpte2084", "arib-std-b67"} {
		j := Job{Info: hdrMovie(t, tr), Transcode: true}
		c := Prepare(j, Target{}, func() *Encoder { return nil }).Convert
		at := slices.Index(c.Video, "-vf")
		graph := c.Video[at+1]
		// A selected web rendition may only report the transfer. The input
		// for this check deliberately has no matrix or primaries.
		args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:duration=1:rate=2", "-vf", graph, "-frames:v", "1", "-f", "null", "-"}
		if data, err := exec.CommandContext(t.Context(), ff, args...).CombinedOutput(); err != nil {
			t.Errorf("%s without primaries: %s", tr, data)
		}
	}
}
