package caster

import (
	"context"
	"strings"
	"time"
)

const (
	pq  = "smpte2084"
	hlg = "arib-std-b67"
)

// Input transfer names come only from the two constants above. HDR10 and
// HLG use the BT.2020 colour space. Convert to linear-light float before
// rolling off highlights, then quantize once to limited-range SDR. Remove
// the source's mastering and light-level side data from the new picture.
func toneMapFilter(transfer string) string {
	// Web selections often name just the transfer. Set defaults on
	// frames too: some FFmpeg builds consult frame tags before zscale.
	return ",setparams=color_primaries=bt2020:color_trc=" + transfer + ":colorspace=bt2020nc" +
		",zscale=t=linear:npl=100,format=gbrpf32le" +
		",tonemap=tonemap=mobius:peak=10:desat=2" +
		",zscale=p=bt709:t=bt709:m=bt709:r=limited,format=yuv420p" +
		",sidedata=mode=delete:type=MASTERING_DISPLAY_METADATA,sidedata=mode=delete:type=CONTENT_LIGHT_LEVEL"
}

// This runs before handing a converted film to the receiver, never during
// --plan or for stream copy. A filter such as tonemap_opencl is not a
// replacement for the CPU filter in this graph.
func checkToneMapping(ctx context.Context) error {
	result, err := run(ctx, 5*time.Second, "", "ffmpeg", "-hide_banner", "-filters")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && result.code == 0 {
		var scale, tone bool
		for line := range strings.SplitSeq(result.out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 || fields[2] != "V->V" {
				continue
			}
			switch fields[1] {
			case "zscale":
				scale = true
			case "tonemap":
				tone = true
			}
		}
		if scale && tone {
			return nil
		}
	}
	const why = "HDR conversion needs ffmpeg with zscale and tonemap"
	return &Error{why + ". Install a build with both filters or cast an SDR copy.", why}
}
