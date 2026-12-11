package py

import "strings"

// Splitext is os.path.splitext on POSIX: the extension starts at the last dot of the
// last component, unless that component is all dots before it (".bashrc" has none).
func Splitext(p string) (root, ext string) {
	sep := strings.LastIndexByte(p, '/')
	dot := strings.LastIndexByte(p, '.')
	if dot > sep {
		for i := sep + 1; i < dot; i++ {
			if p[i] != '.' {
				return p[:dot], p[dot:]
			}
		}
	}
	return p, ""
}
