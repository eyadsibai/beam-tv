package mpris

import "testing"

// A TV with a remote is shown with what it plays itself, and one without only with what's cast to it.
// (Which kinds have one is cli's to say.)
func TestWhatIsShownWithARemote(t *testing.T) {
	for _, remote := range []bool{true, false} {
		if v := decide(castState{}, tvNetflix, remote, "Playing", false); (v != nil) != remote {
			t.Errorf("%+v, want it shown: %v", v, remote)
		}
		if v := decide(casting("playing"), tvNetflix, remote, "Playing", false); v == nil || v.source != "cast" {
			t.Errorf("a remote: %v, with a cast: %+v", remote, v)
		}
	}
}
