package py

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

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

// ExpandUser is os.path.expanduser for this user: a leading ~ is $HOME. Another user's
// home (~name) is left as it is.
func ExpandUser(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	rest := p[1:]
	if i := strings.IndexByte(rest, '/'); i != 0 && rest != "" {
		name := rest
		if i > 0 {
			name, rest = rest[:i], rest[i:]
		} else {
			rest = ""
		}
		u, err := user.Lookup(name) // ~name: that user's home, as pwd.getpwnam finds it
		if err != nil {
			return p // no such user: kept as is
		}
		if home := strings.TrimRight(u.HomeDir, "/"); home+rest != "" {
			return home + rest
		}
		return "/"
	}
	home := os.Getenv("HOME")
	if home == "" {
		return p
	}
	return strings.TrimRight(home, "/") + rest
}

// PathStr is str(pathlib.Path(p)): repeated slashes and "." parts gone.
func PathStr(p string) string {
	if p == "" {
		return "."
	}
	abs := strings.HasPrefix(p, "/")
	var parts []string
	for _, part := range strings.Split(p, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	out := strings.Join(parts, "/")
	if abs {
		if strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "///") {
			return "//" + out
		}
		return "/" + out
	}
	if out == "" {
		return "."
	}
	return out
}

// Suffix is pathlib's Path.suffix: the last component's extension, "" for ".png" or "a.".
func Suffix(p string) string {
	name := filepath.Base(p)
	if i := strings.LastIndexByte(name, '.'); i > 0 && i < len(name)-1 {
		return name[i:]
	}
	return ""
}
