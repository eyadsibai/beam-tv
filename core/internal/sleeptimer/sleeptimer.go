// Package sleeptimer turns a TV off later (beam tv off --in 45m), after the terminal has closed.
//
// Where there's a systemd user manager the timer is a transient systemd timer (systemd-run
// --user), set for a time by the clock, so one whose time came while the computer slept goes
// off when it wakes. Elsewhere (macOS, a container) it's a process of Beam's own that waits,
// holding a lock on its pidfile. Either way there's a record in a private folder under
// $XDG_RUNTIME_DIR, which names the TV the timer is for and has a token of its own: a timer
// that goes off does nothing unless the record still has its token, so one that was cancelled
// or replaced never turns a TV off, whatever became of its unit or its process.
//
// The record also has what tells that TV from another (TV): the program a timer runs to turn it
// off (beam --sleep-timer off) sends nothing when no TV has exactly that name any more, or
// another one has it now.
package sleeptimer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const (
	maxSeconds = 24 * 3600
	// grace is how long past its time a systemd timer is left alone, while it goes off.
	grace = 120
	// The TV is asked to turn off this many times: just after the computer wakes, the
	// network may not be back yet.
	tries = 3
	// tryFor is how long beam tv off may take.
	tryFor = 180 * time.Second
	// systemdFor is how long systemd-run or systemctl may take.
	systemdFor = 15 * time.Second
	// changeFor is how long to wait for another command that's changing a timer, which may
	// have systemd to wait for, and lookFor how long a status does.
	changeFor = 45 * time.Second
	lookFor   = 2 * time.Second
)

// Hidden is the command a timer runs: beam --sleep-timer fire|wait <tv> <token>, and then
// off <tv> <token>, which turns the TV off when it's still the one the timer was set for.
const Hidden = "--sleep-timer"

// Self is this program and what comes before beam's arguments: what waits where there's no
// systemd. Only beam's main sets it, and without it no timer is started, with systemd or
// without: in a test os.Executable() is the test, which would run its whole suite again, timers
// and all.
var Self []string

// Changed by tests: the clock, and the pause before another try.
var (
	now     = time.Now
	between = 30 * time.Second
)

// inTimer is set for whatever a timer runs, and a beam that has it starts no timer: one can't
// lead to another, whatever the program that's run turns out to be.
const inTimer = "BEAM_IN_SLEEP_TIMER"

// maySet says why no timer may be started here, or nil.
func maySet() error {
	if os.Getenv(inTimer) != "" {
		return errors.New("a sleep timer can't set another")
	}
	if len(Self) == 0 {
		return errors.New("a sleep timer needs rimokon itself")
	}
	return nil
}

// passed is what the timer's beam needs of the environment to run as the one that set it:
// systemd's user manager has its own, without ~/.local/bin on PATH or the XDG folders a user
// may have moved.
var passed = []string{"PATH", "HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
	"XDG_RUNTIME_DIR", "BEAM_PYTHON", "UV_PYTHON", "UV_PYTHON_DOWNLOADS", "UV_CACHE_DIR"}

// record is a TV's timer, as <tv>.json in the folder has it.
type record struct {
	TV      string  `json:"tv"`
	Token   string  `json:"token"`
	At      float64 `json:"at"` // when, in seconds since 1970
	Seconds int     `json:"seconds"`
	Via     string  `json:"via"` // "systemd" or "process"
	Unit    string  `json:"unit,omitempty"`
	PID     int     `json:"pid,omitempty"`
	// Beam is the beam that turns the TV off, and Is the TV. A timer set by the Python sleep.py
	// (Beam 0.8.0 and older) has neither.
	Beam string `json:"beam,omitempty"`
	Is   *TV    `json:"is,omitempty"`
	// Profile distinguishes settings profiles sharing one runtime directory.
	// Older records omit it and can still be matched by physical TV identity.
	Profile string `json:"profile,omitempty"`
	// Fired is when it began to turn the TV off; 0 until then.
	Fired float64 `json:"fired,omitempty"`
}

// Left is a timer that's running.
type Left struct {
	TV string
	Is *TV    // which TV that was; nil for a timer of the Python sleep.py's
	At string // ISO 8601, to the second, in local time
	In int    // seconds
}

var duration = regexp.MustCompile(`^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$`)

// Parse is how many seconds "90s", "45m", "1h30m" or "45" (minutes) are.
func Parse(text string) (int, error) {
	notATime := fmt.Errorf("'%s' isn't a time: use 90s, 45m, 1h30m or a number of minutes", text)
	s := py.Strip(py.Lower(text))
	ascii := py.ASCIIDigits(s) // digits of any script, as Python's \d
	parts := duration.FindStringSubmatch(ascii)
	if py.IsDigits(s) {
		parts = []string{"", "", ascii, ""}
	}
	if s == "" || parts == nil {
		return 0, notATime
	}
	secs := 0.0 // which holds any number of digits
	for i, unit := range []float64{3600, 60, 1} {
		n, _ := strconv.ParseFloat("0"+parts[i+1], 64) // +Inf for one out of range
		secs += n * unit
	}
	if secs == 0 {
		return 0, errors.New("the time must be more than zero")
	}
	if secs > maxSeconds {
		return 0, errors.New("the longest sleep timer is 24h")
	}
	return int(secs), nil
}

// Human is 45 min, 1 h 30 min, 1 min 30 s or 40 s.
func Human(secs int) string {
	secs = max(0, secs)
	if secs < 60 {
		return fmt.Sprintf("%d s", secs)
	}
	if secs < 600 && secs%60 != 0 {
		return fmt.Sprintf("%d min %d s", secs/60, secs%60)
	}
	h, m := (secs+30)/60/60, (secs+30)/60%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}

// clock is the time by the clock, which goes on while the computer sleeps and follows it when
// it's set.
func clock() float64 { return float64(now().UnixMicro()) / 1e6 }

func at(secs float64) time.Time { return time.UnixMicro(int64(math.RoundToEven(secs * 1e6))) }

// folder is where the timers' records are, made when create is set, else "" when there's none.
func folder(create bool) (string, error) {
	if !create {
		d := os.Getenv("XDG_RUNTIME_DIR")
		if d == "" && goruntime.GOOS != "darwin" { // a Mac's own temp folder takes working out
			d = fmt.Sprintf("/tmp/beam-sleep-%d", os.Getuid())
		}
		if d != "" {
			if _, err := os.Lstat(filepath.Join(d, "beam-sleep")); errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
		}
	}
	return runtime.Dir("beam-sleep")
}

// held is the folder with its lock held: one change at a time, as set, cancel and a timer going
// off each read a record and then write it.
type held struct{ dir string }

func locked(ctx context.Context, wait time.Duration, do func(held) error) error {
	dir, err := folder(true)
	if err != nil {
		return err
	}
	unlock, err := runtime.LockContext(ctx, filepath.Join(dir, ".lock"), wait)
	if errors.Is(err, runtime.ErrBusy) {
		return errors.New("another rimokon is changing a sleep timer; try again")
	} else if err != nil {
		return err
	}
	defer unlock()
	return do(held{dir})
}

func recordFile(dir, tv string) string { return filepath.Join(dir, tv+".json") }

func pidFile(dir string, r *record) string { return filepath.Join(dir, r.TV+"."+r.Token+".pid") }

// isToken keeps a record's token, which is part of a file's name, from naming one elsewhere.
func isToken(s string) bool { return s != "" && strings.Trim(s, "0123456789abcdef") == "" }

// goesBy says whether r is the timer that has this token: not one that was cancelled (nil) or replaced.
func (r *record) goesBy(token string) bool { return r != nil && r.Token == token }

// read is the TV's timer, or nil.
func read(dir, tv string) *record {
	r, _ := readChecked(dir, tv)
	return r
}

// readChecked distinguishes an absent timer from state that cannot be read.
func readChecked(dir, tv string) (*record, error) {
	if !config.IsTVKey(config.TVPrefix + tv) {
		return nil, errors.New("invalid sleep timer name")
	}
	path := recordFile(dir, tv)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("invalid sleep timer record")
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r record
	if json.Unmarshal(data, &r) != nil || r.TV != tv || !isToken(r.Token) {
		return nil, errors.New("invalid sleep timer record")
	}
	return &r, nil
}

func (h held) write(r *record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return config.WritePrivate(recordFile(h.dir, r.TV), data)
}

func (h held) remove(r *record) {
	os.Remove(recordFile(h.dir, r.TV))
	h.unlinkPID(r)
}

func (h held) unlinkPID(r *record) {
	if r.Via == "process" {
		os.Remove(pidFile(h.dir, r))
	}
}

// alive says whether the process that waits is there. It holds a lock on its pidfile while it
// lives, so another program with its old pid is never taken for it.
func alive(dir string, r *record) bool {
	f, err := os.Open(pidFile(dir, r))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

var unitName = regexp.MustCompile(`^beam-sleep-[a-z0-9_]+-[0-9a-f]+$`)

func systemctl(args ...string) bool {
	return quietly("systemctl", append([]string{"--user"}, args...)...) == nil
}

func quietly(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), systemdFor)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

// stop ends what waits for the timer's time. One that's turning the TV off is left to notice
// that the record isn't its own any more.
func (h held) stop(r *record) {
	switch {
	case r.Fired != 0:
	case r.Via == "systemd" && unitName.MatchString(r.Unit):
		systemctl("stop", r.Unit+".timer")
	case r.Via == "process" && r.PID > 1 && alive(h.dir, r):
		syscall.Kill(r.PID, syscall.SIGTERM)
	}
}

// start starts a timer for when r says, and writes it down.
func (h held) start(r *record) error {
	if err := maySet(); err != nil {
		return err
	}
	var token [6]byte
	rand.Read(token[:])
	r.Token = hex.EncodeToString(token[:])
	if r.Unit, r.PID = h.startSystemd(r), 0; r.Unit != "" {
		r.Via = "systemd"
	} else {
		r.Via = "process"
		if err := h.startProcess(r); err != nil {
			h.unlinkPID(r)
			return err
		}
	}
	err := h.write(r)
	if err != nil { // with no record it would do nothing: don't leave it waiting
		h.stop(r)
		h.unlinkPID(r)
	}
	return err
}

// startSystemd starts a transient timer in the user's systemd: its unit's name, or "" when
// there's no systemd to ask (or it said no).
func (h held) startSystemd(r *record) string {
	unit := "beam-sleep-" + r.TV + "-" + r.Token
	args := []string{"--user", "--quiet", "--collect", "--unit=" + unit,
		"--description=rimokon: turn " + r.TV + " off",
		"--on-calendar=" + at(r.At).UTC().Format("2006-01-02 15:04:05") + " UTC",
		"--timer-property=AccuracySec=1s", "--timer-property=RemainAfterElapse=no",
		"--setenv=" + inTimer + "=1"}
	for _, k := range passed {
		if v, ok := os.LookupEnv(k); ok {
			args = append(args, "--setenv="+k+"="+v)
		}
	}
	if quietly("systemd-run", append(args, "--", r.Beam, Hidden, "fire", r.TV, r.Token)...) != nil {
		return ""
	}
	return unit
}

// startProcess starts a process of Beam's own that waits, in a session of its own. Its pidfile's
// lock is taken here and handed down, so the timer counts as running from the start.
func (h held) startProcess(r *record) error {
	f, err := os.OpenFile(pidFile(h.dir, r), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	cmd := exec.Command(Self[0], append(Self[1:len(Self):len(Self)], Hidden, "wait", r.TV, r.Token)...)
	cmd.Dir = "/"
	for _, kv := range os.Environ() { // but what may not be so by then (the TVs, what beam offers), or is this command's own
		if !strings.HasPrefix(kv, "BEAM_TV") && !strings.HasPrefix(kv, "BEAM_CORE_API_SEEN=") &&
			!strings.HasPrefix(kv, "BEAM_ERRFILE=") && !strings.HasPrefix(kv, "BEAM_NO_CORE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, inTimer+"=1")
	cmd.ExtraFiles = []*os.File{f} // lockFD
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Nor does it keep open what this beam's caller left open to it (a lock, a pipe)
	fds, _ := os.ReadDir("/dev/fd")
	for _, e := range fds {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r.PID = cmd.Process.Pid
	fmt.Fprintf(f, "%d\n", r.PID)
	return cmd.Process.Release()
}

// lockFD is the pidfile in the process that waits (startProcess).
const lockFD = 3

// Set starts the timer of the TV called tv, which is is, replacing any it had: beam, an absolute
// path, turns it off in secs. It's when that is.
func Set(ctx context.Context, tv string, is TV, secs int, beam string) (time.Time, error) {
	if !config.IsTVKey(config.TVPrefix + tv) {
		return time.Time{}, fmt.Errorf("'%s' isn't a TV name", tv)
	}
	if !filepath.IsAbs(beam) {
		return time.Time{}, errors.New("can't tell which rimokon would turn the TV off; run rimokon")
	}
	if err := maySet(); err != nil { // before the one it had is stopped
		return time.Time{}, err
	}
	profile, err := profileID()
	if err != nil {
		return time.Time{}, err
	}
	r := &record{TV: tv, At: clock() + float64(secs), Seconds: secs, Beam: beam, Is: &is, Profile: profile}
	err = locked(ctx, changeFor, func(h held) error {
		if old := read(h.dir, tv); old != nil {
			h.stop(old)
			h.remove(old)
		}
		return h.start(r)
	})
	return at(r.At), err
}

// profileID binds a timer to the logical settings and learned-state
// directories, even if another profile gives the same TV a shared name.
func profileID() (string, error) {
	settings, err := filepath.Abs(config.ConfigDir())
	if err != nil {
		return "", err
	}
	state, err := filepath.Abs(config.StateDir())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(config.ProfilePath(filepath.Dir(settings))+"\x00"+config.ProfilePath(filepath.Dir(state))))), nil
}

// Cancellation identifies a matching timer as it existed before an off
// action. Its zero value means no matching timer was present.
type Cancellation struct{ record *record }

// CaptureCancellation reads the exact matching timer without creating any
// state. A replacement after this read is protected by the token comparison.
func CaptureCancellation(tv string, is TV) (Cancellation, error) {
	dir, err := folder(false)
	if err != nil || dir == "" {
		return Cancellation{}, err
	}
	r, err := readChecked(dir, tv)
	if err != nil || r == nil {
		return Cancellation{}, err
	}
	if r.Is == nil {
		return Cancellation{}, errors.New("sleep timer has no receiver identity")
	}
	if !r.Is.Same(is) {
		return Cancellation{}, nil
	}
	profile, err := profileID()
	if err != nil {
		return Cancellation{}, err
	}
	if r.Profile != "" && r.Profile != profile {
		return Cancellation{}, nil
	}
	return Cancellation{record: r}, nil
}

// Cancel revokes only the captured timer, with its identity and token still
// matching under the change lock. Removing its authoritative record is what
// prevents a pending service/process from turning the TV off, even if stopping
// that process fails. An already in-flight off may still finish.
func (c Cancellation) Cancel(ctx context.Context) error {
	if c.record == nil {
		return nil
	}
	return locked(ctx, changeFor, func(h held) error {
		r, err := readChecked(h.dir, c.record.TV)
		if err != nil || r == nil {
			return err
		}
		if r.Token != c.record.Token || r.Profile != c.record.Profile || r.Is == nil || !r.Is.Same(*c.record.Is) {
			return nil
		}
		return h.revoke(r)
	})
}

func (h held) revoke(r *record) error {
	if err := os.Remove(recordFile(h.dir, r.TV)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Persist the revocation before relying on it across a restart.
	dir, err := os.Open(h.dir)
	if err == nil {
		err = dir.Sync()
		dir.Close()
	}
	h.stop(r)
	h.unlinkPID(r)
	return err
}

// Cancel stops tv's timer; there is false when it had none. One that's turning the TV off
// already doesn't try again.
func Cancel(ctx context.Context, tv string) (there bool, err error) {
	if !config.IsTVKey(config.TVPrefix + tv) {
		return false, nil
	}
	dir, err := folder(false)
	if err != nil || dir == "" {
		return false, err
	}
	r, err := readChecked(dir, tv)
	if err != nil || r == nil {
		return false, err
	}
	err = locked(ctx, changeFor, func(h held) error {
		r, err := readChecked(h.dir, tv)
		if err != nil || r == nil {
			return err
		}
		there = true
		return h.revoke(r)
	})
	return there, err
}

// List is the timers that are running, by the TVs' names. It clears the record of one that has
// gone (its process died, or systemd lost it).
//
// One that the Python sleep.py set is set again, for the same time: what that would run is gone
// with it. beam is what's to turn the TV off, and named the TV that has exactly that name now,
// nil when none has (or it can't be told); such a timer is left as it is when either is missing.
func List(ctx context.Context, beam string, named func(tv string) *TV) []Left {
	dir, err := folder(false)
	if err != nil || dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var list []Left
	for _, f := range files {
		r := read(dir, strings.TrimSuffix(filepath.Base(f), ".json"))
		if r == nil || r.At == 0 {
			continue
		}
		switch {
		case gone(dir, r):
			locked(ctx, lookFor, func(h held) error {
				if same(h, r) {
					h.remove(r)
				}
				return nil
			})
			continue
		case r.Fired != 0:
			continue
		case r.Beam == "" && beam != "" && maySet() == nil && r.At > clock()+2: // not one that's just going off
			is := named(r.TV)
			if is == nil {
				break
			}
			locked(ctx, lookFor, func(h held) error {
				if !same(h, r) { // another command has just done it
					return nil
				}
				again := *r
				again.Beam, again.Is = beam, is
				if err := h.start(&again); err != nil {
					return err
				}
				h.stop(r)
				h.unlinkPID(r)
				return nil
			})
		}
		list = append(list, Left{TV: r.TV, Is: r.Is, At: at(r.At).Format("2006-01-02T15:04:05-07:00"),
			In: int(max(0, math.RoundToEven(r.At-clock())))})
	}
	return list
}

func same(h held, r *record) bool {
	is := read(h.dir, r.TV)
	return is.goesBy(r.Token) && is.Fired == r.Fired
}

// gone says whether nothing waits for r's time any more, nor is turning the TV off.
func gone(dir string, r *record) bool {
	if r.Fired != 0 {
		return clock()-r.Fired > (tries*(tryFor+between)).Seconds()+grace
	}
	if r.Via == "process" {
		return !alive(dir, r)
	}
	return r.At < clock()-grace && !systemctl("is-active", "--quiet", r.Unit+".timer")
}

// Current is the TV that tv's timer with this token was set for; false when that timer was
// cancelled or replaced.
func Current(tv, token string) (TV, bool) {
	dir, err := folder(false)
	if err != nil || dir == "" {
		return TV{}, false
	}
	r := read(dir, tv)
	if !r.goesBy(token) || r.Is == nil {
		return TV{}, false
	}
	return *r.Is, true
}

// Fire is a timer going off: it has Beam turn tv off, unless the timer with this token was
// cancelled or replaced. It's the exit code.
func Fire(ctx context.Context, tv, token string, stderr io.Writer) int {
	var r *record
	err := locked(ctx, changeFor, func(h held) error {
		if r = read(h.dir, tv); !r.goesBy(token) || r.Fired != 0 || r.Beam == "" {
			r = nil
			return nil
		}
		r.Fired = clock()
		h.write(r) // with no room for it the record stays as it was, which will do
		return nil
	})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", naming.Command(), err)
		rimokonlog.LogSafe("sleep", "ERROR", "the sleep timer couldn't turn the TV off", err.Error())
		return 1
	}
	if r == nil {
		return 0
	}
	code := 1
	for try := range tries {
		if try > 0 {
			time.Sleep(between)
			ours := false // not when it was cancelled meanwhile, or another was set: that decides now
			locked(ctx, changeFor, func(h held) error {
				ours = read(h.dir, tv).goesBy(token)
				return nil
			})
			if !ours {
				return code
			}
		}
		code = turnOff(ctx, r, stderr)
		if code == 0 || code == 2 || code == config.LegacyConfigExit { // the TV is gone or migration needs the user
			break
		}
	}
	locked(ctx, changeFor, func(h held) error {
		if is := read(h.dir, tv); is.goesBy(token) {
			h.remove(is)
		}
		return nil
	})
	return code
}

// turnOff runs beam --sleep-timer off <tv> <token>. What went wrong it says on stderr, which is systemd's
// journal or nowhere, and in Beam's log, without a path.
func turnOff(ctx context.Context, r *record, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, tryFor)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Beam, Hidden, "off", r.TV, r.Token)
	cmd.Env = append(os.Environ(), inTimer+"=1")
	cmd.Stdout, cmd.Stderr = stderr, stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	var errno syscall.Errno
	why := ""
	switch {
	case err == nil:
		return 0
	case ctx.Err() != nil:
		why = fmt.Sprintf("rimokon tv off took over %d s", int(tryFor.Seconds()))
	case errors.As(err, &exit):
		return max(1, exit.ExitCode()) // it has said why, there and in the log
	case errors.As(err, &errno):
		why = "couldn't run rimokon to turn the TV off: " + errno.Error()
	default:
		why = "couldn't run rimokon to turn the TV off"
	}
	fmt.Fprintf(stderr, "%s: couldn't turn %s off: %s (%s)\n", naming.Command(), r.TV, why, r.Beam)
	rimokonlog.LogSafe("sleep", "ERROR", why, "")
	return 1
}

// Wait is the process that waits where there's no systemd: until the record's time by the
// clock, so one that came while the computer slept goes off when it wakes, then Fire.
func Wait(ctx context.Context, tv, token string, stderr io.Writer) int {
	syscall.CloseOnExec(lockFD) // held by this process alone, not by the beam it runs
	signal.Ignore(syscall.SIGHUP)
	dir, err := folder(false)
	if err != nil || dir == "" {
		return 1
	}
	var r *record // under the lock: whoever started this writes the record after
	if err := locked(ctx, changeFor, func(h held) error { r = read(h.dir, tv); return nil }); err != nil {
		return 1
	}
	if !r.goesBy(token) {
		return 0
	}
	for {
		left := r.At - clock()
		if left <= 0 {
			return Fire(ctx, tv, token, stderr)
		}
		time.Sleep(time.Duration(min(left, 30) * float64(time.Second)))
	}
}
