package caster

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The lines that `cast watch` writes, where somebody should read the message, are kept in a file
// which the Mac app's test reads too (macos/Tests/CastStateTests): the app can't be built here, and
// a field with another name would only leave its text empty (#903). RIMOKON_GOLDEN=write writes it
// anew; then change the names in macos/Sources/Beam/CastState.swift as well.
func TestTheLinesThatTheAppsRead(t *testing.T) {
	var lines []string
	say := func(k *table) {
		lines = append(lines, strings.ReplaceAll(py.Dumps(k.Status().State, true), k.dir, "/videos"))
	}

	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	say(k) // preparing
	k.settle()
	k.do("seek", nil, "200")
	k.tvs["192.0.2.1"].noSeeks = 1000
	k.tvs["192.0.2.1"].say = looked{state: "PLAYING"}
	k.after(graceLoad)
	say(k) // it plays, but from its start
	k.do("play", on("192.0.2.1"), k.film("broken.mp4"))
	k.settle()
	say(k) // it failed

	w, to := newWall(t, "a lg", "b sony")
	w.tvs["b"].refuse = errors.New("The TV refused the video")
	w.do("play", to, w.film("a.mp4"))
	w.states("a playing", "b error")
	say(w.table) // one TV of two
	w.put(func() { w.tvs["a"].say = looked{state: "?", gone: true} })
	w.states("a error")
	say(w.table) // no TV

	k = newTable(t)
	k.prep.sound = func(context.Context, string) (*Link, error) { return &Link{Title: "Radio", Live: true}, nil }
	k.do("play", on("192.0.2.1").Set("audio", true), "https://radio.example/listen")
	k.settle()
	k.tvs["192.0.2.1"].say = looked{state: "PLAYING"}
	k.after(graceLoad)
	say(k) // a radio station

	path := filepath.Join("testdata", "watch-lines.jsonl")
	got := strings.Join(lines, "\n") + "\n"
	if rewrite() {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != got {
		t.Errorf("%s has\n%s\nnow it's\n%s", path, kept, got)
	}
}
