package caster

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

var (
	subExts  = []string{".srt", ".ass", ".ssa", ".vtt"}
	textSubs = []string{"subrip", "ass", "ssa", "webvtt", "mov_text", "text"}
)

// FindSubs is a subtitle file for the TV (SRT), or "" for none: a file next to the video, else
// a text track inside it. tmp is where one that has to be converted goes. One that can't be had,
// or takes too long, leaves the video without subtitles.
func FindSubs(ctx context.Context, path string, info Info, tmp string) string {
	out := filepath.Join(tmp, "subs.srt")
	for _, side := range besides(path) {
		if strings.HasSuffix(py.Lower(side), ".srt") {
			return side
		}
		if ToSRT(ctx, side, out) {
			return out
		}
	}
	var pick *Stream
	for i := range info.Streams {
		s := &info.Streams[i]
		if s.Type != "subtitle" || !slices.Contains(textSubs, s.Codec) {
			continue
		}
		if s.Default {
			pick = s
			break
		}
		if pick == nil {
			pick = s
		}
	}
	if pick == nil {
		return ""
	}
	r, err := run(ctx, 120*time.Second, "", "ffmpeg", "-v", "error", "-y", "-i", path,
		"-map", fmt.Sprintf("0:%d", pick.Index), "-f", "srt", out)
	if err != nil || r.code != 0 {
		return ""
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		return ""
	}
	return out
}

// ToSRT converts a subtitle file, and says whether it could.
func ToSRT(ctx context.Context, from, to string) bool {
	r, err := run(ctx, 30*time.Second, "", "ffmpeg", "-v", "error", "-y", "-i", from, to)
	return err == nil && r.code == 0
}

// besides are the subtitle files next to a video: movie.srt, movie.en.srt, movie.ass for
// movie.mkv, the shortest name first.
func besides(path string) []string {
	base, _ := py.Splitext(path)
	slash := strings.LastIndexByte(base, '/') + 1
	dir, stem := base[:slash], base[slash:]
	from := dir
	if from == "" {
		from = "."
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		sub := slices.ContainsFunc(subExts, func(x string) bool { return strings.HasSuffix(py.Lower(e.Name()), x) })
		if sub && strings.HasPrefix(e.Name(), stem+".") {
			out = append(out, pathJoin(from, e.Name()))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return utf8.RuneCountInString(out[i]) < utf8.RuneCountInString(out[j])
	})
	return out
}

// subText is a subtitle file's text, its line ends \n.
func subText(data []byte) string {
	s := strings.TrimPrefix(py.DecodeReplace(data), "\ufeff")
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
}

var (
	timingRe = regexp.MustCompile(`(?m)^.*-->.*$`)
	commaRe  = regexp.MustCompile(`([0-9]{1,2}:[0-9][0-9]:[0-9][0-9]),([0-9]{1,3})`)
)

// ToVTT is SubRip as WebVTT, which Google Cast devices take: a header, and dots for the
// milliseconds' commas. WebVTT stays as it is.
func ToVTT(data []byte) []byte {
	text := subText(data)
	if strings.HasPrefix(strings.TrimLeftFunc(text, py.IsSpace), "WEBVTT") {
		return []byte(text)
	}
	// Only on the timing lines: a comma in the dialogue ("at 10:30:00,5 of them") stays
	text = timingRe.ReplaceAllStringFunc(text, func(l string) string { return commaRe.ReplaceAllString(l, "$1.$2") })
	return []byte("WEBVTT\n\n" + text)
}

var (
	blankRe       = regexp.MustCompile(`\n{2,}`)
	subTimeRe     = regexp.MustCompile(`(?:([0-9]+):)?([0-9]{1,2}):([0-9][0-9])[,.]([0-9]{1,3})`)
	inlineVTTTime = regexp.MustCompile(`<(?:[0-9]{2,}:)?[0-9]{2}:[0-9]{2}\.[0-9]{3}>`)
)

// ShiftSubs are subtitles (SRT or WebVTT) for a stream that starts this many seconds into the
// video: every cue moved back by that much, and the cues that ended before it left out.
func ShiftSubs(data []byte, by float64) []byte {
	if by <= 0 {
		return data
	}
	return shiftSubtitleCues(data, -by)
}

// shiftSubtitleCues moves timestamps by a signed number of seconds. Both
// the existing conversion start and a per-item delay can use the same cue
// parsing, clipping and formatting.
func shiftSubtitleCues(data []byte, delta float64) []byte {
	var out []string
	text := subText(data)
	header, _, _ := strings.Cut(text, "\n")
	vtt := header == "WEBVTT" || strings.HasPrefix(header, "WEBVTT ") || strings.HasPrefix(header, "WEBVTT\t")
	for blockIndex, block := range blankRe.Split(text, -1) {
		lines := strings.Split(block, "\n")
		first := strings.TrimSpace(lines[0])
		if (vtt && blockIndex == 0) || first == "NOTE" ||
			strings.HasPrefix(first, "NOTE ") || strings.HasPrefix(first, "NOTE\t") {
			out = append(out, block)
			continue
		}
		i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "-->") })
		if i < 0 || (first == "STYLE" || first == "REGION") && i != 1 { // metadata, not an identified cue
			out = append(out, block)
			continue
		}
		from, to, _ := strings.Cut(lines[i], "-->")
		a, b := subTimeRe.FindStringSubmatch(from), subTimeRe.FindStringSubmatchIndex(to)
		if a == nil || b == nil {
			out = append(out, block)
			continue
		}
		originalStart, originalEnd := cueSeconds(a), cueSeconds(subTimeRe.FindStringSubmatch(to))
		start, end := originalStart+delta, originalEnd+delta
		if math.IsNaN(start) || math.IsNaN(end) || math.IsInf(start, 0) || math.IsInf(end, 0) ||
			end < start || math.RoundToEven(max(start, end)*1000) >= float64(math.MaxInt64) {
			// Preserve malformed or unrepresentable cues; never turn a
			// timestamp into a negative integer through overflow.
			out = append(out, block)
			continue
		}
		if end <= 0 {
			continue // over before the stream starts
		}
		dot := "."
		if strings.Contains(a[0], ",") {
			dot = ","
		}
		// The rest is a WebVTT cue's settings ("line:90%")
		lines[i] = cueTime(max(start, 0), dot) + " --> " + cueTime(end, dot) + to[b[1]:]
		if vtt {
			for j := i + 1; j < len(lines); j++ {
				lines[j] = shiftInlineVTT(lines[j], originalStart, originalEnd, delta)
			}
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return []byte(strings.Join(out, "\n\n"))
}

// shiftInlineVTT moves valid activation tags with the cue. Tags whose text is
// already active after clipping are removed without removing that text.
func shiftInlineVTT(line string, start, end, delta float64) string {
	from := math.RoundToEven(max(start+delta, 0) * 1000)
	to := math.RoundToEven((end + delta) * 1000)
	return inlineVTTTime.ReplaceAllStringFunc(line, func(tag string) string {
		at := cueSeconds(subTimeRe.FindStringSubmatch(tag))
		if at <= start || at >= end {
			return tag
		} // an invalid source tag
		shifted := at + delta
		ms := math.RoundToEven(shifted * 1000)
		if ms <= from || ms >= to {
			return ""
		}
		return "<" + cueTime(shifted, ".") + ">"
	})
}

func cueSeconds(m []string) float64 {
	n := func(s string) float64 {
		f, _ := strconv.ParseFloat("0"+s, 64)
		return f
	}
	return n(m[1])*3600 + n(m[2])*60 + n(m[3]) + n((m[4] + "00")[:3])/1000
}

func cueTime(t float64, dot string) string {
	ms := int64(math.RoundToEven(t * 1000))
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3600000, ms/60000%60, ms/1000%60, dot, ms%1000)
}
