package caster

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// install is which installed Beam a program is: the file it runs from, and what tells that
// file from the one an upgrade puts in its place. A service from another install (an upgrade,
// a moved checkout, a new Nix store path) is replaced by the client's own.
type install struct{ Script, Build string }

// thisInstall is the running program's. The service asks once, as it starts: later its file
// may be another's.
func thisInstall() install {
	path, err := os.Executable()
	if err != nil {
		path = os.Args[0]
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return install{path, buildOf(path)}
}

// buildOf is the program file's path, size and time, without reading it. A Nix store's files
// all have the same time, but there the path has the build in it.
func buildOf(path string) string {
	text := path + "\x00gone\n"
	if st, err := os.Stat(path); err == nil {
		text = fmt.Sprintf("%s\x00%d\x00%d\n", path, st.Size(), st.ModTime().UnixNano())
	}
	sum := sha1.Sum([]byte(text))
	return hex.EncodeToString(sum[:])[:16]
}

// outdated says whether the install is gone, or another build now.
func (i install) outdated() bool { return buildOf(i.Script) != i.Build }
