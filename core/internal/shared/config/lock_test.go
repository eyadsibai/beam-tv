package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// How the want file is read: a mangled one counts as no request.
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

func TestWantReservationKeepsAdmittedOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	if err := os.MkdirAll(StateDir(), 0700); err != nil {
		t.Fatal(err)
	}
	// The older two-field format is still accepted. Reserving never
	// rewrites it or makes a pending action count as a newer request.
	if err := os.WriteFile(path, []byte("7 mute\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first := ReserveWant(name)
	second := ReserveWant(name)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "7 mute\n" || first != 8 || second != 9 || AskedSince(name, 7) {
		t.Fatalf("reservations changed accepted intent: %q %v (%d,%d)", data, err, first, second)
	}
	if ok, err := AdmitWant(name, "unmute", first); err != nil || !ok {
		t.Fatalf("admit first: %v %v", ok, err)
	}
	Settled(name, first)
	if ok, err := AdmitWant(name, "toggle", second); err != nil || !ok {
		t.Fatalf("admit second: %v %v", ok, err)
	}
	Settled(name, second)
	if !AskedSince(name, first) || AskedSince(name, second) {
		t.Fatal("accepted ordering was lost")
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "9 0 toggle\n" {
		t.Fatalf("accepted file format: %q %v", data, err)
	}
	// A process can exit after reserving but before admission. Its stale
	// reservation cannot supersede a newer accepted explicit mute.
	abandoned := ReserveWant(name)
	if abandoned != 10 || AskedSince(name, second) {
		t.Fatal("abandoned reservation became accepted")
	}
	newest := Want(name, "mute")
	Settled(name, newest)
	if newest != 11 {
		t.Fatalf("new accepted sequence: %d", newest)
	}
	if ok, err := AdmitWant(name, "unmute", abandoned); err != nil || ok {
		t.Fatalf("stale admission: %v %v", ok, err)
	}
	if ok, err := AdmitWant(name, "toggle", second); err != nil || ok {
		t.Fatalf("old admission: %v %v", ok, err)
	}
	if got, _ := os.ReadFile(path); string(got) != "11 0 mute\n" {
		t.Fatalf("stale reservation replaced mute: %q", got)
	}
}

func TestWantInterruptedReservationPreservesAdmittedRequest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	accepted := Want(name, "mute")
	if accepted == 0 {
		t.Fatal("could not record mute")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pending := ReserveWant(name)
	if pending != accepted+1 {
		t.Fatalf("pending sequence %d", pending)
	}
	// Fail the atomic replacement at the same boundary where an interrupted
	// process could leave a temporary file. Accepted state remains intact.
	original := rename
	rename = func(_, _ string) error { return errors.New("interrupted reservation") }
	failed := ReserveWant(name)
	rename = original
	if failed != 0 {
		t.Fatalf("failed reservation was issued as %d", failed)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) || AskedSince(name, accepted) {
		t.Fatalf("interrupted reservation changed mute: %q %v", after, err)
	}
	seq, err := os.ReadFile(path + ".seq")
	if err != nil || strings.TrimSpace(string(seq)) != strconv.FormatInt(pending, 10) {
		t.Fatalf("previous reservation lost: %q %v", seq, err)
	}
	if files, err := filepath.Glob(filepath.Join(StateDir(), "."+name+".seq.*")); err != nil || len(files) != 0 {
		t.Fatalf("failed reservation left temp files: %v %v", files, err)
	}
	// A successful request after failure proves the file lock was released.
	newest := Want(name, "mute")
	if newest != pending+1 {
		t.Fatalf("lock or sequence stranded: %d", newest)
	}
	if ok, err := AdmitWant(name, "unmute", pending); err != nil || ok {
		t.Fatalf("stale pending action was admitted: %v %v", ok, err)
	}
}
