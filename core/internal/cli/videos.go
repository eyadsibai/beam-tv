package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// beam videos: the videos in BEAM_VIDEO_DIRS (~/Videos, ~/Downloads and ~/Movies by default),
// newest first, as JSON, for the caster's list. Its arguments, if any, are ignored, as they
// always were.

const videosMax = 500

var videoEndings = []string{".mp4", ".mkv", ".webm", ".mov", ".m4v", ".avi", ".ts"}

type videoFile struct {
	mtime float64
	size  int64
	path  string
}

// videos is beam videos, its settings in the environment.
func (b *beam) videos() int {
	home := os.Getenv("HOME")
	want := os.Getenv("BEAM_VIDEO_DIRS")
	if want == "" {
		want = home + "/Videos:" + home + "/Downloads:" + home + "/Movies"
	}
	// As bash's IFS=: read -ra: the first line, split at each colon, the last field if empty left out
	want, _, _ = strings.Cut(want, "\n")
	fields := strings.Split(want, ":")
	if fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	if list, ok := b.settings.List("BEAM_VIDEO_DIRS"); ok {
		fields = list
	}
	var found []videoFile
	for _, d := range fields {
		if st, err := os.Stat(d); d != "" && err == nil && st.IsDir() {
			found = walkVideos(found, d, 0)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].mtime > found[j].mtime })
	found = found[:min(len(found), videosMax)]
	var out strings.Builder
	if len(found) == 0 {
		out.WriteString("[]")
	} else {
		out.WriteString("[\n")
		subs := subtitleFinder{}
		for i, f := range found {
			folder, name := pySplit(f.path)
			field := func(k, v string, last bool) {
				fmt.Fprintf(&out, "    %s: %s", py.DumpsUnicode(k), v)
				if !last {
					out.WriteByte(',')
				}
				out.WriteByte('\n')
			}
			out.WriteString("  {\n")
			field("mtime", fmt.Sprint(int64(f.mtime)), false)
			field("size", fmt.Sprint(f.size), false)
			field("subtitles", fmt.Sprint(subs.has(f.path)), false)
			field("path", py.DumpsUnicode(f.path), false)
			field("name", py.DumpsUnicode(name), false)
			field("folder", py.DumpsUnicode(tilde(folder, home)), true)
			out.WriteString("  }")
			if i < len(found)-1 {
				out.WriteByte(',')
			}
			out.WriteByte('\n')
		}
		out.WriteString("]")
	}
	fmt.Fprintln(b.stdout, out.String())
	return 0
}

// walkVideos adds the videos in d to found, as find -maxdepth 4 would find them: not in
// folders or files whose name starts with a dot, nor through a link, nor in a folder it
// can't read. A name that isn't UTF-8 is left out: JSON can't carry it, nor the caster play it.
func walkVideos(found []videoFile, d string, depth int) []videoFile {
	f, err := os.Open(d)
	if err != nil {
		return found
	}
	entries, err := f.ReadDir(-1) // in the folder's own order, as os.scandir
	f.Close()
	if err != nil {
		return found
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
			continue
		}
		path := joinPath(d, name)
		switch t := e.Type(); {
		case t.IsDir():
			if depth < 3 {
				found = walkVideos(found, path, depth+1)
			}
		case t.IsRegular() && isVideo(name):
			if st, err := e.Info(); err == nil {
				found = append(found, videoFile{mtime: videoTimestamp(st.ModTime()), size: st.Size(), path: path})
			}
		}
	}
	return found
}

func videoTimestamp(mtime time.Time) float64 {
	return float64(mtime.Unix()) + float64(mtime.Nanosecond())/1e9
}

func isVideo(name string) bool {
	low := py.Lower(name)
	for _, end := range videoEndings {
		if strings.HasSuffix(low, end) {
			return true
		}
	}
	return false
}

// joinPath is os.path.join(d, name): a slash between them unless d ends with one.
func joinPath(d, name string) string {
	if strings.HasSuffix(d, "/") {
		return d + name
	}
	return d + "/" + name
}

// pySplit is os.path.split: the folder (without the slashes at its end, unless it's only
// slashes) and the name.
func pySplit(p string) (folder, name string) {
	i := strings.LastIndexByte(p, '/') + 1
	folder, name = p[:i], p[i:]
	if strings.Trim(folder, "/") != "" {
		folder = strings.TrimRight(folder, "/")
	}
	return folder, name
}

// tilde is the folder with the home folder written ~.
func tilde(folder, home string) string {
	h := strings.TrimRight(home, "/")
	if folder == home || strings.HasPrefix(folder, h+"/") {
		return "~" + folder[len(h):]
	}
	return folder
}

// subtitleFinder says whether a video has subtitles beside it: <name>.srt, or <name>.<any>.srt,
// a file (or a link to one). Each folder is read once.
type subtitleFinder map[string][]string

func (s subtitleFinder) has(video string) bool {
	base, _ := py.Splitext(video)
	if st, err := os.Stat(base + ".srt"); err == nil && st.Mode().IsRegular() {
		return true
	}
	dir, stem := pySplit(base)
	if dir == "" {
		dir = "."
	}
	names, ok := s[dir]
	if !ok {
		if f, err := os.Open(dir); err == nil {
			names, _ = f.Readdirnames(-1)
			f.Close()
		}
		s[dir] = names
	}
	for _, n := range names {
		if len(n) >= len(stem)+len("..srt") && strings.HasPrefix(n, stem+".") && strings.HasSuffix(n, ".srt") {
			if st, err := os.Stat(filepath.Join(dir, n)); err == nil && st.Mode().IsRegular() {
				return true
			}
		}
	}
	return false
}
