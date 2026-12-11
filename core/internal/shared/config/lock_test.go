package config

import (
	"os"
	"testing"
)

// The want file as the Python lgtv reads it (tests/test_beam.py has the same cases).
func TestWanted(t *testing.T) {
	for text, want := range map[string][2]int64{
		"7 1234 mute\n": {7, 1234}, "7 mute\n": {7, 0}, "": {0, 0}, "² 5 mute": {0, 5}, "٣ mute": {0, 0},
		"-4 9 unmute": {0, 9}, "+5 x mute": {5, 0}, "99999999999999999999 1 mute": {0, 1}, "junk": {0, 0},
	} {
		n, pid := wanted([]byte(text))
		if [2]int64{n, pid} != want {
			t.Errorf("wanted(%q) = %d, %d; want %v", text, n, pid, want)
		}
	}
	if !alive(int64(os.Getpid())) || alive(1<<40) {
		t.Error("alive is wrong about this process or a pid that can't be")
	}
}
