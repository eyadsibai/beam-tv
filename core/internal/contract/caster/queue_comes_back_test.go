//go:build linux || darwin

package caster

import (
	"strings"
	"testing"
)

// waitsOnBedroom has a queue wait before its second video, on a TV that isn't the default one: the first
// was over as it was paused.
func waitsOnBedroom(t *testing.T) (*fixture, object) {
	t.Helper()
	f := newFixture(t, "living", "bedroom")
	f.With("BEAM_TV=bedroom").Run("cast", "play", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)).Want(0, "", "")
	f.until(object{"state": "playing"})
	f.ok("seek", "595")
	f.ok("pause")
	f.tvs["bedroom"].Ends(0)
	return f, f.until(object{"state": "paused", "waiting": true, "title": "b.mp4", "index": 1})
}

// A queue that waits is as it was once the service has ended: status says so with none, and a new one has
// it, on the TV it was on (#829).
func TestAQueueThatWaitsComesBackWaiting(t *testing.T) {
	f, waited := waitsOnBedroom(t)
	living, bedroom := f.tvs["living"], f.tvs["bedroom"]
	f.ok("quit")
	equal(t, f.status(), waited)
	equal(t, f.pid(), 0) // status started none
	if file := f.read("state/cast/queue.json"); strings.Contains(file, bedroom.Host()) {
		t.Errorf("the file has the address of a TV in the settings: %s", file)
	}

	had := len(f.actions(bedroom))
	f.fails("that video is waiting to start; resume it first", "seek", "10")
	equal(t, f.status(), waited) // a new service's
	f.ok("add", f.video("c.mp4", nil, nil))
	equal(t, f.titles(), []string{"a.mp4", "b.mp4", "c.mp4"})
	equal(t, subset(f.status(), "state", "waiting", "index"), object{"state": "paused", "waiting": true, "index": 1})
	equal(t, len(f.actions(bedroom)), had)

	f.ok("quit")
	f.ok("resume") // the default TV is another
	f.until(object{"state": "playing", "title": "b.mp4", "waiting": false})
	equal(t, []string{bedroom.State().State, living.State().State}, []string{"PLAYING", "NO_MEDIA_PRESENT"})
	equal(t, f.actions(living), []string{})

	// It plays, so it's no longer one that waits
	f.ok("quit")
	equal(t, subset(f.status(), "state", "waiting", "index"), object{"state": "idle", "waiting": false, "index": 1})
	f.fails("nothing is playing", "seek", "10")
}

func TestAQueueThatWaitedForATVThatIsGone(t *testing.T) {
	f, _ := waitsOnBedroom(t)
	living, bedroom := f.tvs["living"], f.tvs["bedroom"]
	f.ok("quit")
	had := len(f.actions(bedroom))
	f.configure(tvConfig{"living", "dlna", living.Host()})
	f.cast("resume").Want(0, "", "cast: the TV bedroom isn't in the settings any more; playing on living instead\n")
	f.until(object{"state": "playing", "title": "b.mp4"})
	equal(t, living.State().State, "PLAYING")
	equal(t, len(f.actions(bedroom)), had)
}

// A stop is for the queue that waits too, when no service has it.
func TestStoppingAQueueThatWaitsWithNoService(t *testing.T) {
	f, _ := waitsOnBedroom(t)
	f.ok("quit")
	f.ok("stop")
	equal(t, subset(f.status(), "state", "waiting", "index"), object{"state": "stopped", "waiting": false, "index": 1})
	f.ok("quit")
	equal(t, subset(f.status(), "state", "waiting", "index"), object{"state": "idle", "waiting": false, "index": 1})
	f.cast("stop").Want(0, "nothing is playing\n", "")
}
