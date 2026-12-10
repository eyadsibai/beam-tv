package dlna

import (
	"bufio"
	"os"
	"strings"
	"sync"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The files Python's mimetypes reads over its own table, later ones winning.
var knownFiles = []string{"/etc/mime.types", "/etc/httpd/mime.types", "/etc/httpd/conf/mime.types",
	"/etc/apache/mime.types", "/etc/apache2/mime.types", "/usr/local/etc/httpd/conf/mime.types",
	"/usr/local/lib/netscape/mime.types", "/usr/local/etc/httpd/conf/mime.types", "/usr/local/etc/mime.types"}

var suffixMap = map[string]string{".svgz": ".svg.gz", ".tgz": ".tar.gz", ".taz": ".tar.gz", ".tz": ".tar.gz",
	".tbz2": ".tar.bz2", ".txz": ".tar.xz"}
var encodingsMap = map[string]bool{".gz": true, ".Z": true, ".bz2": true, ".xz": true, ".br": true}

var (
	typesOnce sync.Once
	types     map[string]string
)

func loadTypes() {
	types = make(map[string]string, len(pyTypes))
	for k, v := range pyTypes {
		types[k] = v
	}
	for _, name := range knownFiles {
		if st, err := os.Stat(name); err != nil || !st.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			words := py.Fields(sc.Text())
			for i, w := range words {
				if strings.HasPrefix(w, "#") {
					words = words[:i]
					break
				}
			}
			if len(words) < 2 {
				continue
			}
			for _, suff := range words[1:] {
				types["."+suff] = words[0]
			}
		}
		f.Close()
	}
}

// guessType is mimetypes.guess_type(path)[0], "" for None.
func guessType(path string) string {
	typesOnce.Do(loadTypes)
	base, ext := py.Splitext(path)
	for {
		s, ok := suffixMap[py.Lower(ext)]
		if !ok {
			break
		}
		base, ext = py.Splitext(base + s)
	}
	if encodingsMap[ext] {
		base, ext = py.Splitext(base)
	}
	_ = base
	return types[py.Lower(ext)]
}
