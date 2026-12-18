package config

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// A settings file that only a shell reads (plain.go) is read by bash, as the bash beam does:
// the learned file, then the config, with set -a and set -euo pipefail. Reading it runs what's
// in it, so a change to one runs it at most twice more than no change would: as it is, and
// with the change made. Taking out a learned setting runs it twice more again (usedUnseen).

// reading is what bash has after it ran the settings: each variable's value.
type reading map[string]string

// patience is how long bash may take to read it for a change. It may ask for something (a password manager's).
var patience = 60 * time.Second

// asIs is the config as bash last read it here, and the text it was read from: a change
// straight after ReadAsBash needn't run it again.
var asIs struct {
	learned, conf string
	was           reading
}

// startEnv is the environment before ReadAsBash added the settings to it: what the bash beam
// runs the config in. Nil when it hasn't.
var startEnv []string

// ReadAsBash has bash read the settings, and puts what they set in the environment, as the
// bash beam has it for the tools it runs. out and errs get what the settings print. False when
// bash can't read them.
func ReadAsBash(out, errs io.Writer) bool {
	var o, e bytes.Buffer
	if !ReadAsBashInteractive(&o, &e) {
		return false
	}
	out.Write(o.Bytes())
	errs.Write(e.Bytes())
	return true
}

// ReadAsBashInteractive sends the settings' output as it is written so prompts reach the
// terminal. The snapshot is recorded only after the shell successfully reads the settings.
func ReadAsBashInteractive(out, errs io.Writer) bool {
	learned, _, err1 := readText(LearnedFile())
	conf, _, err2 := readText(ConfigFile())
	if err1 != nil || err2 != nil {
		return false
	}
	if startEnv == nil {
		startEnv = os.Environ()
	}
	was, _, err := runSettings(context.Background(), []string{LearnedFile(), ConfigFile()}, nil, startEnv, os.Stdin, out, errs)
	if err != nil {
		return false
	}
	asIs.learned, asIs.conf, asIs.was = learned, conf, was
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "" && plainName.MatchString(k) && !shellNames.MatchString(k) {
			if _, ok := was[k]; !ok {
				os.Unsetenv(k)
			}
		}
	}
	for k, v := range was {
		if _, there := os.LookupEnv(k); there || !shellNames.MatchString(k) {
			os.Setenv(k, v)
		}
	}
	return true
}

// dump prints every variable's name and value, each ended by a NUL, to file 3, and then a NUL.
// (compgen -v would list them, but not every bash has it.)
var dump = func() string {
	var names strings.Builder
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_" {
		fmt.Fprintf(&names, ` "${!%c@}"`, c)
	}
	return "set +aeu\nfor REPLY in" + names.String() + "; do\n" +
		`[[ $REPLY != REPLY && $REPLY != "" ]] && builtin printf '%s\0%s\0' "$REPLY" "${!REPLY-}" >&3` + "\ndone\n" +
		`builtin printf '\0' >&3` + "\n"
}()

// runSettings has bash run the files that are there, in order, with the settings in without
// unset before the last one, and reads the variables after. line is where in the last one bash
// stopped, 0 when that isn't known.
func runSettings(ctx context.Context, files, without, env []string, in io.Reader, out, errs io.Writer) (got reading, line int, err error) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		return nil, 0, err
	}
	script := "set -euo pipefail\n"
	for _, v := range [][2]string{{"BEAM_DIR", ConfigDir()}, {"CONF", ConfigFile()}, {"LEARNED", LearnedFile()}, {"LOG_DIR", StateDir()}} {
		script += v[0] + "=" + py.ShellQuote(v[1]) + "\n" // the bash beam's, which a config may use
	}
	script += "set -a\n"
	for i, f := range files {
		if i == len(files)-1 && len(without) > 0 {
			script += "unset -v " + strings.Join(without, " ") + "\n"
		}
		if exists(f) {
			script += "source " + py.ShellQuote(f) + " 3>&-\n"
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	var said bytes.Buffer
	cmd := exec.CommandContext(ctx, bash, "--norc", "--noprofile", "-c", script+dump, "beam")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, io.MultiWriter(errs, &said)
	cmd.ExtraFiles = []*os.File{w}
	cmd.WaitDelay = time.Second // something the config left running may hold its output open
	for _, kv := range env {
		if !strings.HasPrefix(kv, "BASH_ENV=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return nil, 0, err
	}
	data, _ := io.ReadAll(r)
	err = cmd.Wait()
	fields := strings.Split(string(data), "\x00")
	if n := len(fields); n < 2 || n%2 != 0 || fields[n-1] != "" || fields[n-2] != "" { // it didn't get to the end
		at := regexp.MustCompile(regexp.QuoteMeta(files[len(files)-1]) + ": line ([0-9]+): ")
		if m := at.FindAllStringSubmatch(said.String(), -1); m != nil {
			line, _ = strconv.Atoi(m[len(m)-1][1])
		}
		return nil, line, errors.Join(errors.New("bash can't read it"), err)
	}
	got = reading{}
	for i := 0; i+1 < len(fields)-2; i += 2 {
		got[fields[i]] = fields[i+1]
	}
	return got, 0, nil
}

// settingNames are the settings of Beam and its tools, which a change to one mustn't change.
// What else a config sets (a token it asks a password manager for) may differ each time.
var settingNames = regexp.MustCompile(`^(?:(?:BEAM|LGTV|SAMSUNGTV|ANDROIDTV|CECTV|CAST|DLNA|TV_SCREEN|ROKU|SONOS|MEDIA|ADB|XDG)_.*|HOME|PATH)$`)

// check says whether the file may become the one at tmp: nil, or an Unsafe. One that's all
// plain lines may, unless another of them uses a setting that changes, or one that's set again
// after it. For any other, the change must be to whole commands in it, and bash, reading
// the old and the new file, must find the settings changed as asked and the others as they were.
//
// An Unsafe is kept, so a command that tries again (a TV's address, each time it connects)
// doesn't run the settings again.
func (f *changed) check(tmp string) error {
	if f.plain() && !f.usesOneSetAgain() {
		if i, _ := f.user(f.want); i < 0 {
			return nil
		}
	}
	tried := [3]string{f.path, f.old, f.text()}
	if err, ok := refused[tried]; ok {
		return err
	}
	err := f.checkOdd(tmp)
	if errors.As(err, new(Unsafe)) {
		refused[tried] = err
	}
	return err
}

// refused are the Unsafes of this run: by path, and the text before and after. The settings
// lock guards it.
var refused = map[[3]string]error{}

func (f *changed) checkOdd(tmp string) error {
	var touched []int
	lines := textLines(f.old)
	now := map[int]string{}
	for _, l := range f.lines {
		now[l.was] = l.text
	}
	_, added := now[-1]
	for i, l := range lines {
		if text, kept := now[i]; !kept || text != l.text {
			touched = append(touched, i)
			if _, _, ok := plainLine(l.text); !ok {
				return f.unsafeAt(i, "sets this in a way only a shell reads", "")
			}
		}
	}
	if strings.Contains(f.old, "\r\n") { // the change gives it Unix's: nothing it runs may hang on that
		for i, l := range lines {
			if _, _, ok := plainLine(l.text); !ok {
				return f.unsafeAt(i, "is shell code, with line ends that aren't Unix's", "")
			}
		}
	} else if i := f.notACommand(lines, touched, added); i >= 0 {
		return f.unsafeAt(i, "is part of a longer shell command", "")
	}
	if !parses(f.text()) { // nothing's left where there must be something: in a branch, say
		for _, i := range touched {
			if _, kept := now[i]; !kept {
				return f.unsafeAt(i, "can't go from the shell code around it", "")
			}
		}
		return Unsafe{Path: f.path, Why: "bash couldn't read it after the change"}
	}
	at := len(lines) // the line to name: the one changed, or the last that could set it again
	if len(touched) > 0 {
		at = touched[0]
	}
	return f.compare(tmp, at, lines)
}

// withAVariable is the first plain line that sets key with a variable in its value, -1 for none.
func withAVariable(lines []line, key string) int {
	return slices.IndexFunc(lines, func(l line) bool {
		k, uses, ok := plainLine(l.text)
		return ok && k == key && len(uses) > 0
	})
}

// usesOneSetAgain says whether a setting that changes has a variable in it, where one is set again.
func (f *changed) usesOneSetAgain() bool {
	lines := textLines(f.old)
	for k := range f.want {
		if withAVariable(lines, k) >= 0 {
			return setAgain(strings.Split(f.old, "\n"))
		}
	}
	return false
}

// readAsItIs says whether ReadAsBash read the file as it still is.
func (f *changed) readAsItIs() bool {
	learned, _, err := readText(LearnedFile())
	return err == nil && asIs.was != nil && f.path == resolve(ConfigFile()) && learned == asIs.learned && f.old == asIs.conf
}

// bashHas says whether key was value when ReadAsBash read the file.
func (f *changed) bashHas(key, value string) bool {
	v, ok := asIs.was[key]
	return ok && v == value && f.readAsItIs()
}

// compare has bash read the file as it is and the one at tmp.
func (f *changed) compare(tmp string, at int, lines []line) error {
	var without []string
	for k := range f.want {
		without = append(without, k)
	}
	slices.Sort(without)
	first := []string{}
	if f.path == resolve(ConfigFile()) {
		first = append(first, LearnedFile())
	}
	ctx, stop, caught := untilSignal()
	defer stop()
	env := startEnv
	if env == nil {
		env = os.Environ()
	}
	old := asIs.was
	if !f.readAsItIs() {
		var line int
		var err error
		if old, line, err = runSettings(ctx, append(first, f.path), without, env, nil, io.Discard, io.Discard); err != nil {
			if err := caught(true); err != nil {
				return err
			}
			if line > 0 {
				return f.unsafeAt(line-1, "stops bash", "")
			}
			return Unsafe{Path: f.path, Why: "bash can't read it as it is"}
		}
	}
	// A line with a variable in it was read here with the last value that has, and by bash with
	// the one it had there: the new line would hold another value than bash's
	text := ParseSettings(f.old)
	for k, want := range f.want {
		i := withAVariable(lines, k)
		if v, ok := old[k]; i >= 0 && want != nil && ok && !sameSetting(k, v, text.Value(k)) {
			return f.unsafeAt(i, "sets this in a way only a shell reads", "")
		}
	}
	now, line, err := runSettings(ctx, append(first, tmp), without, env, nil, io.Discard, io.Discard)
	if err := caught(err != nil); err != nil {
		return err
	}
	if err != nil {
		if i, k := f.user(f.want); i >= 0 {
			return f.unsafeAt(f.lines[i].was, "uses ", k)
		}
		if line == 0 {
			return Unsafe{Path: f.path, Why: "bash would stop at it after the change"}
		}
		at := min(line-1, len(lines)-1)
		if line <= len(f.lines) && f.lines[line-1].was >= 0 { // bash's line is the new file's
			at = f.lines[line-1].was
		}
		return f.unsafeAt(at, "would stop bash after the change", "")
	}
	for _, k := range without {
		v, ok := now[k]
		if want := f.want[k]; want == nil && ok || want != nil && (!ok || v != *want) {
			names := regexp.MustCompile(`(?:^|[^A-Za-z0-9_])` + k + `(?:[^A-Za-z0-9_]|$)`)
			for i, l := range lines { // what sets it again, or where it isn't run
				if names.MatchString(l.text) {
					at = i
				}
			}
			return f.unsafeAt(min(at, len(lines)-1), "would still decide ", k)
		}
	}
	dos := strings.Contains(f.old, "\r\n")
	for _, names := range []reading{old, now} {
		for k := range names {
			if !settingNames.MatchString(k) || slices.Contains(without, k) {
				continue
			}
			was, ok := old[k]
			is, still := now[k]
			if dos {
				was = strings.TrimSuffix(was, "\r")
			}
			if (ok != still || was != is) && !(f.want["BEAM_TV"] != nil && followsTV(lines, k)) {
				return f.unsafeAt(min(at, len(lines)-1), "also decides ", k)
			}
		}
	}
	return nil
}

// usedUnseen is an Unsafe when a setting goes from the learned file and a config that only a
// shell reads needs it without spelling it ("${!NAME}"; usedBelow finds those that do): bash
// reads the config as it will be, over the learned file as it was and as it will be, at temps.
func (c *change) usedUnseen(todo []*changed, temps []string) error {
	at := slices.IndexFunc(todo, func(f *changed) bool { return f.path == resolve(LearnedFile()) })
	if at < 0 || !slices.Contains(slices.Collect(maps.Values(todo[at].want)), nil) {
		return nil
	}
	conf, err := c.file(ConfigFile())
	if err != nil || conf.plain() {
		return err
	}
	learned, path := todo[at], conf.path
	if i := slices.Index(todo, conf); i >= 0 {
		path = temps[i]
	}
	ctx, stop, caught := untilSignal()
	defer stop()
	env := startEnv
	if env == nil {
		env = os.Environ()
	}
	was := asIs.was
	if path != conf.path || !conf.readAsItIs() {
		if was, _, err = runSettings(ctx, []string{learned.path, path}, nil, env, nil, io.Discard, io.Discard); err != nil {
			return cmp.Or(caught(true), error(Unsafe{Path: conf.path, Why: "bash can't read it as it is"}))
		}
	}
	now, line, err := runSettings(ctx, []string{temps[at], path}, nil, env, nil, io.Discard, io.Discard)
	if err := caught(err != nil); err != nil {
		return err
	}
	if err != nil {
		if line > 0 && line <= len(conf.lines) && conf.lines[line-1].was >= 0 {
			return conf.unsafeAt(conf.lines[line-1].was, "would stop bash after the change", "")
		}
		return Unsafe{Path: conf.path, Why: "bash would stop at it after the change"}
	}
	for _, names := range []reading{was, now} {
		for k := range names {
			_, asked := learned.want[k]
			if v, ok := now[k]; !asked && settingNames.MatchString(k) && (v != was[k] || ok != has(was, k)) &&
				!(has(learned.want, "BEAM_TV") && followsTV(conf.lines, k)) {
				return Unsafe{conf.path, "its " + k + " depends on what would go; edit it there", k}
			}
		}
	}
	return nil
}

func has[V any](m map[string]V, k string) bool { _, ok := m[k]; return ok }

// sameSetting says whether two values of a setting say the same: a TV's whatever the order of
// its fields, or how often one is there.
func sameSetting(key, a, b string) bool {
	if a == b || !IsTVKey(key) {
		return a == b
	}
	return maps.Equal(ParseTV(a).vals, ParseTV(b).vals)
}

// followsTV says whether key changes with the current TV because that's what its lines are for:
// each a plain one, with $BEAM_TV in its value.
func followsTV(lines []line, key string) bool {
	follows := false
	for _, l := range lines {
		k, uses, ok := plainLine(l.text)
		if ok && k == key {
			if !slices.Contains(uses, "BEAM_TV") {
				return false
			}
			follows = true
		} else if !ok && assigns("", key).MatchString(l.text) {
			return false
		}
	}
	return follows
}

// plain says whether every line of the file as it was is a plain one, its lines as Plain reads
// them (a CRLF file's too): bash, then, has nothing to say of it.
func (f *changed) plain() bool {
	return !slices.ContainsFunc(linesAsRead(f.old), func(l string) bool {
		_, _, ok := plainLine(l)
		return !ok
	})
}

// notACommand is the first of the lines touched that isn't a command of its own in the file
// (it's in a quote, a heredoc, or a command that goes on), -1 for none; the last line of the
// file when one is added after it and wouldn't be. Such a line isn't replaced even to try what
// bash makes of it: the rest of the file could then run as something else.
//
// Each is replaced by a command bash prints otherwise than it's written, and bash prints the
// file as a function's body: it runs none of it.
func (f *changed) notACommand(lines []line, touched []int, added bool) int {
	var marked strings.Builder
	for i, l := range lines {
		if slices.Contains(touched, i) {
			marked.WriteString(mark(i))
		} else {
			marked.WriteString(l.text + "\n")
		}
	}
	if added {
		marked.WriteString(mark(len(lines)))
		touched = append(slices.Clone(touched), len(lines))
	}
	text := marked.String()
	printed := ""
	if parses(text) { // so the function's braces hold all of it
		out, _ := bashOnly("f() {\n" + text + "}\ndeclare -f f\n").Output()
		printed = string(out)
	}
	for _, i := range touched {
		if !regexp.MustCompile(fmt.Sprintf(`(?m)^ *: beam-changes-%d;?$`, i)).MatchString(printed) {
			return min(i, len(lines)-1)
		}
	}
	return -1
}

func mark(i int) string { return fmt.Sprintf(":   beam-changes-%d\n", i) }

// parses says whether bash can read text as a script. It runs none of it.
func parses(text string) bool { return bashOnly(text, "-n").Run() == nil }

// bashOnly is bash, told script on its standard input, with nothing of the user's to run.
func bashOnly(script string, opts ...string) *exec.Cmd {
	bash, err := exec.LookPath("bash")
	if err != nil {
		bash = "bash" // so that running it fails
	}
	cmd := exec.Command(bash, append([]string{"--norc", "--noprofile"}, opts...)...)
	cmd.Env = []string{"PATH=/nonexistent"}
	cmd.Stdin = strings.NewReader(script)
	return cmd
}

// interrupted is a signal that would have ended beam while it checked a change.
type interrupted syscall.Signal

func (e interrupted) Error() string { return "interrupted" }

// untilSignal is a context done at a signal that would end beam: what's been written beside the
// config is removed first, and then commit has the signal end it. caught is that signal, nil
// for none; failed says bash did: a Ctrl-C reaches it too, and may be known here a moment later.
func untilSignal() (ctx context.Context, stop func(), caught func(failed bool) error) {
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	ch := make(chan os.Signal, 1)
	var got atomic.Int32
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(s) { // as it is under nohup: Notify would undo that
			signal.Notify(ch, s)
		}
	}
	go func() {
		select {
		case s := <-ch:
			if n, ok := s.(syscall.Signal); ok {
				got.Store(int32(n))
			}
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(ch); cancel() }, func(failed bool) error {
		if failed {
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
		if n := got.Load(); n != 0 {
			return interrupted(n)
		}
		return nil
	}
}
