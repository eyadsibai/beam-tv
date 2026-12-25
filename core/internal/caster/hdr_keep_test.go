package caster

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// value is what follows an option in ffmpeg's arguments.
func value(args []string, option string) string {
	if i := slices.Index(args, option); i >= 0 && i < len(args)-1 {
		return args[i+1]
	}
	return ""
}

// A graphics card that encodes HEVC in 10 bits keeps HDR, so a picture that only needs another
// codec isn't turned into SDR. The CPU's H.264 can't, nor can what a Cast device gets.
func TestHDRIsKeptWhereTheEncoderCan(t *testing.T) {
	info := hdrMovie(t, pq)
	info.Streams[0].Codec = "av1"
	link := info // yt-dlp says that a link is HDR, and not its pixels
	link.Streams = slices.Clone(info.Streams)
	link.Streams[0].PixFmt = ""
	for _, e := range []*Encoder{{Kind: "vaapi", Name: "hevc_vaapi", Device: "/dev/dri/renderD128"}, {Kind: "nvenc", Name: "hevc_nvenc"}, {Kind: "videotoolbox", Name: "hevc_videotoolbox"}} {
		encoder := func() *Encoder { return e }
		for name, j := range map[string]Job{"file": {Info: info, Ext: ".mkv"}, "link": {Info: link, Stream: true}} {
			c := Prepare(j, Target{}, encoder).Convert
			kept := c.Args(0, false)
			if graph := value(kept, "-vf"); strings.Contains(graph, "tonemap") || !strings.Contains(graph, "3840") ||
				value(kept, "-profile:v") != "main10" || slices.Contains(kept, "-color_trc") {
				t.Errorf("%s, %s: HDR was lost: %q", e.Name, name, kept)
			}
			if cpu := c.Args(0, true); !strings.Contains(value(cpu, "-vf"), "tonemap") || value(cpu, "-color_trc") != "bt709" {
				t.Errorf("%s, %s: the CPU's 8 bits aren't mapped: %q", e.Name, name, cpu)
			}
			j.Transcode = true // asked for: a picture that every TV shows
			if asked := Prepare(j, Target{}, encoder).Convert.Args(0, false); !strings.Contains(value(asked, "-vf"), "tonemap") {
				t.Errorf("%s, %s: --transcode didn't map it: %q", e.Name, name, asked)
			}
		}
		if cast := Prepare(Job{Info: info, Ext: ".mkv"}, Target{Cast: true}, encoder).Convert.Args(0, false); !strings.Contains(value(cast, "-vf"), "tonemap") {
			t.Errorf("%s: a Cast device's H.264 isn't mapped: %q", e.Name, cast)
		}
	}
}

// Without the filters a film still plays, as it did before: its colours are dull, and it says why.
func TestHDRPlaysWithoutTheFilters(t *testing.T) {
	for name, filters := range map[string]string{"neither": ` .S zscale_extra V->V\n .S tonemap_opencl V->V\n`, "no zscale": ` .S tonemap V->V\n`, "no tonemap": ` .S zscale V->V\n`, "both": ` .S tonemap V->V\n .S zscale V->V\n`} {
		t.Run(name, func(t *testing.T) {
			tools(t, map[string]string{"ffmpeg": "printf '" + filters + "'",
				"ffprobe": `printf '%s\n' '{"format":{"format_name":"matroska"},"streams":[{"codec_type":"video","codec_name":"hevc","color_transfer":"smpte2084"}]}'`})
			file := filepath.Join(t.TempDir(), "movie.mkv")
			if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			p := &preparer{runtime: t.TempDir(), encoders: &Encoders{looked: true}}
			var said []string
			v, err := p.prepareFor(t.Context(), item{Kind: "file", Src: file, Transcode: true}, nil, Target{}, 0, true, func(s string) { said = append(said, s) })
			if err != nil {
				t.Fatal(err)
			}
			args, notes := v.convert.Args(0, false), strings.Join(said, "\n")
			if mapped := name == "both"; mapped != strings.Contains(value(args, "-vf"), "tonemap") || mapped != (value(args, "-color_trc") == "bt709") ||
				!mapped != strings.Contains(notes, "zscale and tonemap") || strings.Contains(value(args, "-vf"), "zscale") != mapped {
				t.Errorf("%q\nsaid %q", args, notes)
			}
		})
	}
}
