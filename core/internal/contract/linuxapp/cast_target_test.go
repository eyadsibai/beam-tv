//go:build linux

package linuxapp

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Real Beam dispatch in front of the fake cast records its actual child
// environment. Plain cast launches in the scratch app record theirs directly.
// No app process is allowed to resolve the real cast executable.
func TestHandoffEveryCastControlUsesAcceptedTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	if err := os.Mkdir(filepath.Join(s.home, "real-beam"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(beam, filepath.Join(s.home, "real-beam", "beam")); err != nil {
		t.Fatal(err)
	}
	s.write("bin/beam-fixture", strings.Replace(fakeBeam, "tv=default", `
if [ "$1" = cast ] || { [ "$1" = -t ] && [ "$3" = cast ]; }; then
  PATH="$HOME/bin" exec "$HOME/real-beam/beam" "$@"
fi
tv=default`, 1), 0755)
	observe := strings.Replace(fakeCast, "case \"$1\" in", `printf '%s|%s\n' "${BEAM_TV-}" "$*" >> "$HOME/cast-targets.log"
case "$1" in`, 1)
	observe = strings.Replace(observe, "play|add)\n    cat >/dev/null", "play|add)\n    cat >> \"$HOME/cast-input.log\"", 1)
	s.write("bin/cast", observe, 0755)
	s.write("bin/cast-fixture", observe, 0755)
	path := filepath.Join(s.app, "shell.qml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	needle := `    function state(): string {`
	if !strings.Contains(string(raw), needle) {
		t.Fatal("missing state IPC")
	}
	text := strings.Replace(string(raw), needle, `    function testCastControl(surface: string, words: string): void {
      let args = words.split(" ")
      if (surface === "caster" && casterLoader.item) casterLoader.item.cast(args)
      else if (surface === "remote") {
        if (args[0] === "toggle") media.toggleCast()
        else if (args[0] === "next") media.nextCast()
        else if (args[0] === "stop") media.stopCast()
        else if (args[0] === "seek") media.seekCast(Number(args[1]))
      }
      else if (surface === "service") media.castCmd(args)
    }
    function testCastInput(surface: string, word: string): void {
      if (surface === "caster" && casterLoader.item) {
        if (word === "play") casterLoader.item.playVideo({ path: "/videos/Fixture.mp4" }, false)
        else casterLoader.item.queueVideo({ path: "/videos/Fixture.mp4" })
      } else if (surface === "caster-link" && casterLoader.item) casterLoader.item.testPasteLink(word === "add")
      else if (surface === "remote" && remoteLoader.item) remoteLoader.item.playLinkText("https://example.invalid/fixture?token=synthetic-private", word === "add")
    }
`+needle, 1)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	casterPath := filepath.Join(s.app, "CastWindow.qml")
	casterData, err := os.ReadFile(casterPath)
	if err != nil {
		t.Fatal(err)
	}
	casterNeedle := "  function playLink(add) {"
	if !strings.Contains(string(casterData), casterNeedle) {
		t.Fatal("missing CastWindow link action")
	}
	casterText := strings.Replace(string(casterData), casterNeedle, `  function testPasteLink(add) { search.text = "https://example.invalid/fixture?token=synthetic-private"; playLink(add) }
`+casterNeedle, 1)
	if err := os.WriteFile(casterPath, []byte(casterText), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(s.home, "config/beam/config.toml")
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	if out, err := s.ipc("testAccept", id); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	s.waitFor("remote on bedroom", func(state appState) bool { return state.Connected && state.Target == "bedroom" })
	s.call("open", "cast")
	s.waitFor("caster on bedroom", func(state appState) bool { return state.Target == "bedroom" && slices.Contains(state.Windows, "cast") })

	// Keep each launch separate, so the check sees the effective target of
	// every button even if an earlier action used those same command words.
	rows := func() []string {
		b, _ := os.ReadFile(filepath.Join(s.home, "cast-targets.log"))
		if len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	check := func(words string, invoke func()) {
		t.Helper()
		s.waitFor("accepted TV ready", func(state appState) bool { return state.Target == "bedroom" && state.CanControlTV })
		mark := len(rows())
		callMark := len(s.calls())
		invoke()
		end := time.Now().Add(10 * time.Second)
		for time.Now().Before(end) {
			for _, row := range rows()[mark:] {
				if strings.Contains(row, "synthetic-private") || strings.Contains(row, "/videos/Fixture.mp4") || strings.Contains(s.calls()[callMark:], "synthetic-private") || strings.Contains(s.calls()[callMark:], "/videos/Fixture.mp4") {
					t.Fatal("cast media appeared in command arguments")
				}
				target, command, ok := strings.Cut(row, "|")
				if ok && command == words {
					if target != "bedroom" {
						t.Errorf("cast %s reached %q, want bedroom", command, target)
					}
					if !strings.Contains(s.calls()[callMark:], "beam -t =bedroom cast "+words+"\n") {
						t.Errorf("cast %s lacked an exact selector", words)
					}
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		state, _ := s.ipc("state")
		t.Fatalf("cast %s never ran: %v\nstate: %s\n%s\n%s", words, rows(), state, s.calls(), s.log())
	}
	for _, surface := range []string{"caster", "service", "remote"} {
		commands := [][]string{{"toggle"}, {"next"}, {"stop"}, {"seek", "42"}}
		if surface != "remote" {
			commands = append(commands, []string{"pause"}, []string{"resume"}, []string{"prev"}, []string{"restart"}, []string{"jump", "2"}, []string{"move", "2", "1"}, []string{"remove", "2"}, []string{"clear"}, []string{"resync"}, []string{"seek", "+10"}, []string{"seek", "-10"})
		}
		for _, args := range commands {
			words := strings.Join(args, " ")
			check(words, func() { s.call("testCastControl", surface, words) })
		}
	}
	for _, surface := range []string{"caster", "caster-link", "remote"} {
		for _, word := range []string{"play", "add"} {
			check(word+" --stdin", func() { s.call("testCastInput", surface, word) })
		}
	}
	// Cast volume and mute use the TV service, not the cast command.
	s.call("testFailure", "volume")
	s.call("testFailure", "mute")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !(strings.Contains(s.calls(), "beam -t =bedroom vol 34\n") && strings.Contains(s.calls(), "beam -t =bedroom mute\n")) {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(s.calls(), "beam -t =bedroom vol 34\n") || !strings.Contains(s.calls(), "beam -t =bedroom mute\n") {
		t.Error("volume or mute missed the exact accepted TV")
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		input, _ := os.ReadFile(filepath.Join(s.home, "cast-input.log"))
		if strings.Count(string(input), "/videos/Fixture.mp4\n") == 2 && strings.Count(string(input), "https://example.invalid/fixture?token=synthetic-private\n") == 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	input, err := os.ReadFile(filepath.Join(s.home, "cast-input.log"))
	if err != nil || strings.Count(string(input), "/videos/Fixture.mp4\n") != 2 || strings.Count(string(input), "https://example.invalid/fixture?token=synthetic-private\n") != 4 {
		t.Error("cast input did not arrive exclusively through stdin")
	}
	if strings.Contains(s.calls(), "synthetic-private") || strings.Contains(strings.Join(rows(), "\n"), "synthetic-private") || strings.Contains(s.calls(), "/videos/Fixture.mp4") {
		t.Error("cast media appeared in command arguments")
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(before) != string(after) {
		t.Error("switch or cast changed the saved default TV")
	}
}
