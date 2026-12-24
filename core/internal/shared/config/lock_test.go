package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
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
	if err != nil || string(data) != "7 mute\n" || first.sequence != 8 || second.sequence != 9 || !first.recorded || !second.recorded || AskedSince(name, 7) {
		t.Fatalf("reservations changed accepted intent: %q %v (%d,%d)", data, err, first.sequence, second.sequence)
	}
	if n, ok, err := AdmitWant(name, "unmute", first, false); err != nil || n != first.sequence || !ok {
		t.Fatalf("admit first: %d %v", n, ok)
	}
	Settled(name, first.sequence)
	if n, ok, err := AdmitWant(name, "toggle", second, false); err != nil || n != second.sequence || !ok {
		t.Fatalf("admit second: %d %v", n, ok)
	}
	Settled(name, second.sequence)
	if !AskedSince(name, first.sequence) || AskedSince(name, second.sequence) {
		t.Fatal("accepted ordering was lost")
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "9 0 toggle\n" {
		t.Fatalf("accepted file format: %q %v", data, err)
	}
	// A process can exit after reserving but before admission. Its stale
	// reservation cannot supersede a newer accepted explicit mute.
	abandoned := ReserveWant(name)
	if abandoned.sequence != 10 || AskedSince(name, second.sequence) {
		t.Fatal("abandoned reservation became accepted")
	}
	newest := Want(name, "mute")
	Settled(name, newest)
	if newest != 11 {
		t.Fatalf("new accepted sequence: %d", newest)
	}
	if n, ok, err := AdmitWant(name, "unmute", abandoned, false); err != nil || n != 0 || ok {
		t.Fatalf("stale admission: %d %v", n, ok)
	}
	if n, ok, err := AdmitWant(name, "toggle", second, false); err != nil || n != 0 || ok {
		t.Fatalf("old admission: %d %v", n, ok)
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
	if pending.sequence != accepted+1 {
		t.Fatalf("pending sequence %d", pending.sequence)
	}
	// Fail the atomic replacement at the same boundary where an interrupted
	// process could leave a temporary file. Accepted state remains intact.
	original := rename
	rename = func(_, _ string) error { return errors.New("interrupted reservation") }
	failed := ReserveWant(name)
	rename = original
	if failed.recorded || failed.sequence != pending.sequence+1 {
		t.Fatalf("failed reservation should be unrecorded: %+v", failed)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) || AskedSince(name, accepted) {
		t.Fatalf("interrupted reservation changed mute: %q %v", after, err)
	}
	seq, err := os.ReadFile(path + ".seq")
	if err != nil || strings.TrimSpace(string(seq)) != strconv.FormatInt(pending.sequence, 10) {
		t.Fatalf("previous reservation lost: %q %v", seq, err)
	}
	if files, err := filepath.Glob(filepath.Join(StateDir(), "."+name+".seq.*")); err != nil || len(files) != 0 {
		t.Fatalf("failed reservation left temp files: %v %v", files, err)
	}
	// A successful request after failure proves the file lock was released.
	newest := Want(name, "mute")
	if newest != pending.sequence+1 {
		t.Fatalf("lock or sequence stranded: %d", newest)
	}
	if n, ok, err := AdmitWant(name, "unmute", pending, false); err != nil || n != 0 || ok {
		t.Fatalf("stale pending action was admitted: %d %v", n, ok)
	}
}

func TestWantReservationRecoversBadSequence(t *testing.T) {
	for _, bad := range []string{"", "broken", "9223372036854775807", "directory", "unreadable"} {
		t.Run(bad, func(t *testing.T) {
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
			switch bad {
			case "directory":
				if err := os.Mkdir(path+".seq", 0700); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if err := os.Symlink("missing", path+".seq"); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(path+".seq", []byte(bad), 0600); err != nil {
					t.Fatal(err)
				}
			}
			pending := ReserveWant(name)
			if pending.sequence != accepted+1 {
				t.Fatalf("reservation after bad sequence: %d, want %d", pending.sequence, accepted+1)
			}
			if AskedSince(name, accepted) {
				t.Fatal("reservation became admitted")
			}
			newest := Want(name, "mute")
			if newest <= pending.sequence {
				t.Fatalf("new mute did not advance sequence: %d <= %d", newest, pending.sequence)
			}
			if n, ok, err := AdmitWant(name, "unmute", pending, false); err != nil || n != 0 || ok {
				t.Fatalf("stale reservation admitted: %d %v", n, ok)
			}
			seq, err := os.ReadFile(path + ".seq")
			if err != nil || strings.TrimSpace(string(seq)) != strconv.FormatInt(pending.sequence, 10) {
				t.Fatalf("bad sequence wasn't replaced: %q %v", seq, err)
			}
		})
	}
}

func TestWantUnrecordedReservationDoesNotOverrideNewMute(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	old := Want(name, "mute")
	if err := os.MkdirAll(path+".seq/keep", 0700); err != nil {
		t.Fatal(err)
	}
	r := ReserveWant(name)
	if r.recorded || r.sequence != old+1 {
		t.Fatalf("fallback reservation: %+v", r)
	}
	newest := Want(name, "mute")
	if newest != r.sequence {
		t.Fatalf("expected newer mute to reuse unrecorded sequence: %d", newest)
	}
	// Even if the number was reused, it belongs to the newer mute now.
	// The pending unmute cannot overwrite it.
	if n, ok, err := AdmitWant(name, "unmute", r, false); err != nil || n != 0 || ok {
		t.Fatalf("unrecorded reservation overwrote new mute: %d %v", n, ok)
	}
	// A newly reserved and authorized unmute is still possible.
	current := ReserveWant(name)
	if n, ok, err := AdmitWant(name, "unmute", current, false); err != nil || n != newest+1 || !ok {
		t.Fatalf("new unmute refused: %d %v", n, ok)
	}
}

func TestWantLostSequenceCannotReorderEarlierReservation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	old := Want(name, "mute")
	_ = ReserveWant(name)
	earlier := ReserveWant(name)
	if earlier.sequence != old+2 {
		t.Fatal("could not reserve two requests")
	}
	if err := os.WriteFile(path+".seq", nil, 0600); err != nil {
		t.Fatal(err)
	}
	newest := Want(name, "mute")
	if newest != old+1 || newest >= earlier.sequence {
		t.Fatalf("newer mute must witness reused lower sequence: %d", newest)
	}
	if n, ok, err := AdmitWant(name, "unmute", earlier, false); err != nil || n != 0 || ok {
		t.Fatalf("lost sequence let old request override new mute: %d %v", n, ok)
	}
}

func TestWantResequenceCannotHideLaterExplicitMute(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	old := Want(name, "mute")
	_ = ReserveWant(name)
	earlier := ReserveWant(name)
	if earlier.sequence != old+2 {
		t.Fatal("could not reserve two requests")
	}
	if err := os.WriteFile(path+".seq", nil, 0600); err != nil {
		t.Fatal(err)
	}
	newest := Want(name, "mute")
	// Another reservation now restores the sidecar to the old pending
	// number. The new explicit mute is nonetheless later than earlier.
	another := ReserveWant(name)
	if newest != old+1 || another.sequence != earlier.sequence {
		t.Fatalf("sequence reuse not witnessed: %d %+v", newest, another)
	}
	if n, ok, err := AdmitWant(name, "unmute", earlier, false); err != nil || n != 0 || ok {
		t.Fatalf("old reservation overwrote later explicit mute: %d %v", n, ok)
	}
}

func TestWantBusyReservationAndAdmission(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	old := Want(name, "mute")
	pending := ReserveWant(name)
	path := filepath.Join(StateDir(), name)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if n, ok, err := AdmitWant(name, "unmute", pending, false); !errors.Is(err, ErrWantBusy) || ok || n != 0 {
		t.Errorf("busy admission: %d %t %v", n, ok, err)
	}
	if newer, err := CheckAskedSince(name, old, false); newer || !errors.Is(err, ErrWantBusy) {
		t.Errorf("busy read: %t %v", newer, err)
	}
	if n := Want(name, "mute"); n != 0 {
		t.Errorf("busy lock recorded a mute: %d", n)
	}
	r := ReserveWant(name)
	if !r.busy {
		t.Errorf("reserve did not identify contention: %+v", r)
	}
	if n, ok, err := AdmitWant(name, "unmute", r, false); !errors.Is(err, ErrWantBusy) || ok || n != 0 {
		t.Errorf("busy reservation admitted: %d %t %v", n, ok, err)
	}
	Settled(name, old)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
		t.Errorf("busy requests modified accepted intent: %q %v", got, err)
	}
	fresh := ReserveWant(name)
	if n, ok, err := AdmitWant(name, "unmute", fresh, false); err != nil || !ok || n != fresh.sequence {
		t.Errorf("released lock didn't recover: %d %t %v", n, ok, err)
	}
}

func TestWantCompletionRecordAndDeadIntent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	const deadPID int64 = 1 << 40
	path := filepath.Join(StateDir(), name)
	old := Want(name, "mute")
	earlier := ReserveWant(name)
	// A killed, uncompleted unmute must not prevent an older mute even
	// with volume limits. An exact completion marker changes that.
	last := earlier.sequence + 1
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d %d unmute\n", last, deadPID)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, protect := range []bool{false, true} {
		if newer, err := CheckAskedSince(name, old, protect); err != nil || newer {
			t.Errorf("dead unmute counted: %t %v", newer, err)
		}
	}
	recordSettled(name, last, deadPID+1)
	if newer, err := CheckAskedSince(name, old, false); err != nil || newer {
		t.Errorf("wrong PID marker counted: %t %v", newer, err)
	}
	// The real completed request leaves a sequence + PID marker.
	recordSettled(name, last, deadPID)
	if newer, err := CheckAskedSince(name, old, false); err != nil || !newer {
		t.Errorf("completed request lost: %t %v", newer, err)
	}
	if n, ok, err := AdmitWant(name, "unmute", earlier, false); err != nil || ok || n != 0 {
		t.Errorf("completed later request overwritten: %d %t %v", n, ok, err)
	}
	if n := Want(name, "mute"); n <= last {
		t.Fatalf("new request: %d", n)
	}
	if hasSettled(name, last, deadPID) {
		t.Fatal("old marker wasn't removed after accepting a newer request")
	}
}

func TestWantUncertainExplicitMuteProtectsOnlyGuardedRaise(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	const deadPID int64 = 1 << 40
	path := filepath.Join(StateDir(), name)
	old := Want(name, "unmute")
	pending := ReserveWant(name)
	last := pending.sequence + 1
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d %d mute\n", last, deadPID)), 0600); err != nil {
		t.Fatal(err)
	}
	marker := settledPath(name, last, deadPID)
	if err := os.MkdirAll(marker, 0700); err != nil {
		t.Fatal(err)
	}
	recordSettled(name, last, deadPID)
	if hasSettled(name, last, deadPID) {
		t.Fatal("nonregular marker counted")
	}
	if newer, err := CheckAskedSince(name, old, false); err != nil || newer {
		t.Errorf("no-policy dead mute behavior changed: %t %v", newer, err)
	}
	if newer, err := CheckAskedSince(name, old, true); err != nil || !newer {
		t.Errorf("uncertain mute not protected: %t %v", newer, err)
	}
	if n, ok, err := AdmitWant(name, "unmute", pending, true); err != nil || ok || n != 0 {
		t.Errorf("guarded stale request accepted: %d %t %v", n, ok, err)
	}
	if info, err := os.Lstat(marker); err != nil || !info.IsDir() {
		t.Errorf("nonregular marker replaced: %v %v", info, err)
	}
	for _, tc := range []struct {
		what      string
		protected bool
	}{{"toggle-mute", true}, {"toggle", true}, {"toggle-unmute", false}} {
		if err := os.WriteFile(path, []byte(fmt.Sprintf("%d %d %s\n", last, deadPID, tc.what)), 0600); err != nil {
			t.Fatal(err)
		}
		if newer, err := CheckAskedSince(name, old, true); err != nil || newer != tc.protected {
			t.Errorf("uncertain %s: newer=%t, want %t (%v)", tc.what, newer, tc.protected, err)
		}
		if newer, err := CheckAskedSince(name, old, false); err != nil || newer {
			t.Errorf("no-policy uncertain %s: %t %v", tc.what, newer, err)
		}
	}
}

func TestWantNonregularRecordAfterAdmission(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	n := Want(name, "mute")
	path := filepath.Join(StateDir(), name)
	if n == 0 {
		t.Fatal("no intent admitted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if newer, err := CheckAskedSince(name, n, true); err == nil || newer {
		t.Errorf("nonregular intent read: %t %v", newer, err)
	}
	Settled(name, n)
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("nonregular intent replaced: %v %v", info, err)
	}
}

func TestWantLargeRecordIsUnavailable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	if n := Want(name, "mute"); n == 0 {
		t.Fatal("no intent admitted")
	}
	bad := strings.Repeat("x", 4096)
	if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if n := Want(name, "mute"); n != 0 {
		t.Errorf("damaged oversized intent accepted: %d", n)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != bad {
		t.Errorf("damaged oversized intent overwritten: len=%d err=%v", len(got), err)
	}
}

func TestWantSymlinkTargetNotTouched(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	path := filepath.Join(StateDir(), name)
	target := filepath.Join(t.TempDir(), "other-state")
	if err := os.MkdirAll(StateDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("7 0 mute\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if n := Want(name, "unmute"); n != 0 {
		t.Errorf("symlink intent accepted: %d", n)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "7 0 mute\n" {
		t.Errorf("symlink target changed: %q %v", got, err)
	}
}

func TestWantLateCompletionMarkerPruned(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	const name = "lg-test.want"
	older := Want(name, "mute")
	newer := Want(name, "unmute")
	if older == 0 || newer <= older {
		t.Fatal("could not establish two intents")
	}
	f, err := os.OpenFile(filepath.Join(StateDir(), name), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	Settled(name, older)
	foreign := filepath.Join(settledDir(name), "notes")
	if err := os.WriteFile(foreign, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	nonregular := settledPath(name, newer, 123)
	if err := os.Mkdir(nonregular, 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if n := Want(name, "mute"); n <= newer {
		t.Fatalf("next intent not admitted: %d", n)
	}
	if hasSettled(name, older, int64(os.Getpid())) {
		t.Error("obsolete completion marker persisted after next admission")
	}
	if data, err := os.ReadFile(foreign); err != nil || string(data) != "keep" {
		t.Errorf("unrelated file changed: %q %v", data, err)
	}
	if info, err := os.Lstat(nonregular); err != nil || !info.IsDir() {
		t.Errorf("unrelated directory changed: %v %v", info, err)
	}
}
