package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One phone starts a scene. Keep the command in flight until the other
// phone has finished reading the status or sending its link.
func duringScene(t *testing.T, b *Beam) {
	t.Helper()
	b.Scenes = t.TempDir()
	if err := os.WriteFile(filepath.Join(b.Scenes, "movie"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	started, finish := make(chan struct{}), make(chan struct{})
	run := b.run1
	b.run1 = func(args []string, d time.Duration, in string) (bool, string) {
		if args[1] == "movie" {
			close(started)
			<-finish
			return true, ""
		}
		return run(args, d, in)
	}
	done := make(chan error, 1)
	go func() { _, err := b.scene(object{"name": "movie"}); done <- err }()
	select {
	case <-started:
		t.Cleanup(func() {
			close(finish)
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	case err := <-done:
		t.Fatalf("scene didn't start: %v", err)
	}
}

const hdmiStatus = `{"tv":{"id":"den","backend":"lg","app":"com.webos.app.hdmi1","volume":27},"contextual":{"mode":"hdmi","route":"tv","target":"den","controls":[{"action":"inputs","enabled":true}]}}`

func TestPhoneStripNewPageDuringScene(t *testing.T) {
	_, b := newFake(t)
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[0] == "cast" {
			return true, `{"state":"playing","title":"Movie"}`
		}
		return true, hdmiStatus
	}
	duringScene(t, b)
	s := b.status()
	tv, _ := s["tv"].(object)
	cast, _ := s["cast"].(object)
	if word(tv, "id") != "den" || text(tv["volume"]) != "27" || word(cast, "title") != "Movie" {
		t.Errorf("new phone lost its TV, level or cast: %v", s)
	}
	if s["contextual"] != nil || s["keep_source"] != nil || b.last != nil || b.strip.Source != "" {
		t.Errorf("scene bound a possibly outdated control: %v", s)
	}
}

func TestPhoneStripLinkDuringAnotherPhonesScene(t *testing.T) {
	f, b := newFake(t)
	// The room was a different kind on the last poll.
	b.kind = "lg"
	f.status = `{"tv":{"id":"den","backend":"dlna"}}`
	duringScene(t, b)
	a, err := b.link(object{"url": "https://youtu.be/dQw4w9WgXcQ"})
	if err != nil || !a.ok {
		t.Fatal(a, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := f.ran[len(f.ran)-1]; got != "beam cast --stdin" {
		t.Fatalf("DLNA link ran %q", got)
	}
}

func TestPhoneStripVolumeDuringRepeatedPresses(t *testing.T) {
	_, b := newFake(t)
	var asked, release chan struct{}
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[1] == "status" && args[0] != "cast" {
			if asked != nil {
				close(asked)
				<-release
			}
			return true, hdmiStatus
		}
		if args[0] == "beam" && args[1] == "vol" {
			return true, ""
		}
		return false, ""
	}
	b.status()
	stamp := b.strip.Source
	if stamp == "" {
		t.Fatal("missing initial controls")
	}
	press := func() {
		t.Helper()
		if a, err := b.volume(object{"step": "up"}); err != nil || !a.ok {
			t.Fatal(a, err)
		}
	}
	press()
	for range 3 {
		asked, release = make(chan struct{}), make(chan struct{})
		answer := make(chan object, 1)
		go func() { answer <- b.status() }()
		<-asked
		press()
		close(release)
		s := <-answer
		tv, _ := s["tv"].(object)
		if text(tv["volume"]) != "27" || s["contextual"] != nil || b.last != nil || b.strip.Source != stamp || s["keep_source"] != stamp {
			t.Fatalf("volume read during a press: %+v, source %q", s, b.strip.Source)
		}
	}
}

func TestPhoneStripAnotherPhoneCanReadWhilePolling(t *testing.T) {
	_, b := newFake(t)
	asked, finish := make(chan struct{}), make(chan struct{})
	app := "com.webos.app.hdmi1"
	b.run1 = func(args []string, _ time.Duration, _ string) (bool, string) {
		if args[0] == "cast" || args[1] != "status" {
			return false, ""
		}
		if app == "pending" {
			close(asked)
			<-finish
			return true, hdmiStatus
		}
		return true, strings.Replace(hdmiStatus, "com.webos.app.hdmi1", app, 1)
	}
	b.status()
	source := b.strip.Source
	b.forgetStatus()
	app = "pending"
	late := make(chan object, 1)
	go func() { late <- b.status() }()
	<-asked
	app = "com.webos.app.hdmi2"
	second := b.status()
	close(finish)
	first := <-late
	if word(first["tv"].(object), "app") != "com.webos.app.hdmi1" || first["contextual"] != nil || first["keep_source"] != nil || b.strip.Source == source || b.last["tv"].(object)["app"] != second["tv"].(object)["app"] || first["superseded"] != true {
		t.Fatalf("earlier overlapping poll rebound the controls or hid its reading: %v", first)
	}
}
