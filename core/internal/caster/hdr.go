package caster

import (
	"context"
	"slices"
	"strings"
	"time"
)

// The transfers of an HDR picture, as ffprobe names them: HDR10's and HLG's.
const (
	pq  = "smpte2084"
	hlg = "arib-std-b67"
)

// sdrTags end the arguments of a picture that toneMapFilter mapped.
var sdrTags = []string{"-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709", "-color_range", "tv"}

// noToneMap is said of a film that plays without its colours mapped.
const noToneMap = "This HDR video's colours will look dull: mapping them to SDR needs an ffmpeg with zscale and tonemap"

// toneMapFilter maps an HDR picture to SDR's brightness and colours: in linear light, its bright
// areas rolled off, and rounded once, to 8 bits. The transfer is one of the two above.
func toneMapFilter(transfer string) string {
	// A link often says only its transfer, and some ffmpegs look at a frame's tags before zscale's
	return ",setparams=color_primaries=bt2020:color_trc=" + transfer + ":colorspace=bt2020nc" +
		",zscale=t=linear:npl=100,format=gbrpf32le" +
		",tonemap=tonemap=mobius:peak=10:desat=2" +
		",zscale=p=bt709:t=bt709:m=bt709:r=limited,format=yuv420p" +
		",sidedata=mode=delete:type=MASTERING_DISPLAY_METADATA,sidedata=mode=delete:type=CONTENT_LIGHT_LEVEL"
}

// mapped says whether the picture goes out mapped to SDR, but for the CPU's when the graphics
// card's encoder fails.
func (c *Conversion) mapped() bool {
	return c.ToneMap != "" && slices.ContainsFunc(c.Video, func(arg string) bool { return strings.Contains(arg, c.ToneMap) })
}

// dropToneMap is for an ffmpeg that can't map colours: the film plays, and looks dull.
func (c *Conversion) dropToneMap() {
	for _, args := range []*[]string{&c.Video, &c.Fallback} {
		i := slices.IndexFunc(*args, func(arg string) bool { return strings.Contains(arg, c.ToneMap) })
		if i < 0 {
			continue
		}
		plain := slices.Clone((*args)[:len(*args)-len(sdrTags)])
		plain[i] = strings.Replace(plain[i], c.ToneMap, "", 1)
		*args = plain
	}
	c.ToneMap = ""
}

// canToneMap says whether ffmpeg has both filters; tonemap_opencl and the like don't do.
func canToneMap(ctx context.Context) bool {
	r, err := run(ctx, 5*time.Second, "", "ffmpeg", "-hide_banner", "-filters")
	if err != nil || r.code != 0 {
		return false
	}
	has := map[string]bool{}
	for line := range strings.SplitSeq(r.out, "\n") {
		if f := strings.Fields(line); len(f) > 2 && f[2] == "V->V" {
			has[f[1]] = true
		}
	}
	return has["zscale"] && has["tonemap"]
}
