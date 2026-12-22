// Package desktop is a stand-in Linux desktop for the wireless screen's contract tests:
// Hyprland (hyprctl), the systemd user session (systemctl, systemd-run), Sunshine, PipeWire
// (pactl), ss and xdg-open, one small pretend machine between them. It was
// tests/stubs/desktop.py.
//
// Each is one of a suite's Programs (contract.Main), run by its name. Its state is
// $SCREEN_DESKTOP/state.json, which a test reads and changes (State says what's in it); each run
// holds a lock on it. $SCREEN_DESKTOP/acts has a JSON line for each run that changed something,
// in order, and runs one for every run: a test pins what was done to the desktop, not how often
// it was asked. It never runs another program or opens a socket. What the real ones say on
// stderr, these do too: beam screen keeps it, or not, on purpose.
//
// Hang: [<the start of a command line>, "before" or "after", seconds] makes the next run that
// matches wait there, before doing its part or after, so a test can kill what's going on then
// ($SCREEN_DESKTOP/hanging appears as it starts to wait). Instead of seconds, "release"
// holds the stand-in until the test removes that marker.
package desktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Unit is the user unit beam screen runs Sunshine in.
const Unit = "tv-sunshine.service"

// What systemd-run says on stderr, when it worked and when it didn't.
const (
	Running   = "Running as unit: " + Unit + "; invocation ID: 3f2a6c1e9b7d4e0fa1c2d3e4f5a6b7c8"
	RunFailed = "Failed to start transient service unit: Unit " + Unit + " was already loaded or has a fragment file."
)

// Names are the programs it stands in for.
var Names = []string{"hyprctl", "systemctl", "systemd-run", "sunshine", "pactl", "ss", "xdg-open"}

// Programs are the stand-ins, for contract.Main.
func Programs() map[string]func(args []string) int {
	p := map[string]func(args []string) int{}
	for _, name := range Names {
		p[name] = func(args []string) int { return Main(name, args) }
	}
	p["python3"] = legacyScreenSettings // installed only by InstallLegacyScreen
	return p
}

// Monitor is one of Hyprland's, as hyprctl -j monitors shows it (and what the stand-in keeps).
type Monitor struct {
	Name        string   `json:"name"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	RefreshRate Float    `json:"refreshRate"`
	X           int      `json:"x"`
	Y           int      `json:"y"`
	Scale       Float    `json:"scale"`
	Focused     bool     `json:"focused"`
	Rule        []string `json:"rule"`               // the last rule given it: mode, position, scale
	Late        int      `json:"late,omitempty"`     // it's shown only after so many looks
	Disabled    bool     `json:"disabled,omitempty"` // shown by `monitors all` alone
}

// Float is a number as Python writes one: 165.0, not 165 (the bash tv-screen of 0.7 reads it
// with jq).
type Float float64

func (f Float) MarshalJSON() ([]byte, error) {
	s := strconv.FormatFloat(float64(f), 'f', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return []byte(s), nil
}

// Run is how Sunshine was last started: systemd-run's options, the conf and its text then.
type Run struct {
	Options []string `json:"options"`
	Conf    string   `json:"conf"`
	Text    string   `json:"text"`
}

// State is the pretend machine.
type State struct {
	// Hyprland
	Instances   []string   `json:"instances"`    // the HYPRLAND_INSTANCE_SIGNATUREs that answer
	Monitors    []*Monitor `json:"monitors"`     //
	Lua         bool       `json:"lua"`          // run from a Lua config: hyprctl keyword does nothing, eval does
	Create      string     `json:"create"`       // what `output create headless TV` makes ("HEADLESS-2": an older Hyprland; "": nothing)
	CreateLate  int        `json:"create_late"`  // it's there only after so many looks
	Instance    *string    `json:"instance"`     // the instance the last hyprctl (but `version`) spoke to
	RefuseRules bool       `json:"refuse_rules"` // a monitor rule is an error
	Profile     Profile    `json:"profile"`      // a monitor daemon sets this size again after the next N rules
	// The systemd user session: name: active. Units not here don't exist
	Units      map[string]bool `json:"units"`
	StartFails []string        `json:"start_fails"` // units that won't start
	Lingers    int             `json:"lingers"`     // tv-sunshine is still loaded for so many looks after it stops
	RunFails   any             `json:"run_fails"`   // systemd-run can't start anything (a number: so many times)
	// What the next runs of it do as they start: "" (nothing), "gone" (it ends, and systemd has
	// given it up) or "restarting" (it ends, and systemd starts it again and again)
	Dies []string `json:"dies"`
	// Sunshine
	Listening bool `json:"listening"` // its port answers once it runs
	Run       *Run `json:"run"`       // how it was last started
	// PipeWire
	Pactl       bool     `json:"pactl"` // the server answers
	Sinks       []string `json:"sinks"`
	DefaultSink string   `json:"default_sink"`
	Streams     Ordered  `json:"streams"` // what plays: id: sink
	Modules     Ordered  `json:"modules"` // null sinks: id: sink name
	Wayland     *string  `json:"wayland"` // the WAYLAND_DISPLAY the browser was opened with
	Hang        []any    `json:"hang"`
}

// Profile is [N, "WxH"]: a monitor daemon sets that size again after the next N rules.
type Profile struct {
	Times int
	Size  string
}

func (p Profile) MarshalJSON() ([]byte, error) { return json.Marshal([]any{p.Times, p.Size}) }

func (p *Profile) UnmarshalJSON(b []byte) error {
	var v []json.RawMessage
	if err := json.Unmarshal(b, &v); err != nil || len(v) != 2 {
		return fmt.Errorf("profile: %s", b)
	}
	if err := json.Unmarshal(v[0], &p.Times); err != nil {
		return err
	}
	return json.Unmarshal(v[1], &p.Size)
}

// Ordered is a JSON object of strings that keeps its order, as pactl lists them in it.
type Ordered []KV

// KV is one of an Ordered's.
type KV struct{ K, V string }

func (o Ordered) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteString("{")
	for i, kv := range o {
		if i > 0 {
			b.WriteString(", ")
		}
		k, _ := json.Marshal(kv.K)
		v, _ := json.Marshal(kv.V)
		fmt.Fprintf(&b, "%s: %s", k, v)
	}
	b.WriteString("}")
	return []byte(b.String()), nil
}

func (o *Ordered) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(strings.NewReader(string(b)))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("not an object: %s", b)
	}
	*o = Ordered{}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return err
		}
		var v string
		if err := d.Decode(&v); err != nil {
			return err
		}
		*o = append(*o, KV{k.(string), v})
	}
	return nil
}

// Get is the value of k, and whether it's there.
func (o Ordered) Get(k string) (string, bool) {
	for _, kv := range o {
		if kv.K == k {
			return kv.V, true
		}
	}
	return "", false
}

// Set gives k the value v, in its place or at the end.
func (o *Ordered) Set(k, v string) {
	for i, kv := range *o {
		if kv.K == k {
			(*o)[i].V = v
			return
		}
	}
	*o = append(*o, KV{k, v})
}

// Delete takes k out.
func (o *Ordered) Delete(k string) {
	*o = slices.DeleteFunc(*o, func(kv KV) bool { return kv.K == k })
}

// NewState is the desktop a test starts with: one monitor, the speakers playing one stream, and no
// Sunshine.
func NewState() *State {
	return &State{
		Instances:   []string{"sim-1"},
		Monitors:    []*Monitor{{Name: "eDP-1", Width: 2560, Height: 1600, RefreshRate: 165, Scale: 1.6, Focused: true}},
		Create:      "TV",
		Profile:     Profile{0, "1920x1080"},
		Units:       map[string]bool{},
		StartFails:  []string{},
		RunFails:    false,
		Dies:        []string{},
		Listening:   true,
		Pactl:       true,
		Sinks:       []string{"alsa_output.speakers"},
		DefaultSink: "alsa_output.speakers",
		Streams:     Ordered{{"41", "alsa_output.speakers"}},
		Modules:     Ordered{},
	}
}

// desktop is one run: the state and whether the run changed it.
type desktop struct {
	dir   string
	st    *State
	acted bool
}

// result is what a stand-in says, and its exit code.
type result struct {
	code     int
	out, err string
}

func ok(out string) result { return result{0, out, ""} }

// ---------- hyprctl ----------

var luaMonitor = regexp.MustCompile(`^hl\.monitor\(\{ output = "(.*?)", mode = "(.*?)", position = "(.*?)", scale = (.*?) \}\)$`)

func (d *desktop) hyprctl(args []string) result {
	instance := os.Getenv("HYPRLAND_INSTANCE_SIGNATURE")
	if !slices.Contains(d.st.Instances, instance) {
		return result{1, "HYPRLAND_INSTANCE_SIGNATURE not set! (is hyprland running?)", ""}
	}
	js := slices.Contains(args, "-j")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "-j" })
	if slices.Equal(args, []string{"version"}) {
		return ok("Hyprland, a stand-in")
	}
	d.st.Instance = &instance
	mons := d.st.Monitors
	switch {
	case slices.Equal(args, []string{"monitors"}) || slices.Equal(args, []string{"monitors", "all"}):
		for _, m := range mons {
			if m.Late > 0 {
				m.Late--
			}
		}
		shown := []*Monitor{}
		for _, m := range mons {
			if m.Late == 0 && (len(args) > 1 || !m.Disabled) {
				shown = append(shown, m)
			}
		}
		if js {
			b, _ := json.Marshal(shown)
			return ok(string(b))
		}
		var b strings.Builder
		for _, m := range shown {
			fmt.Fprintf(&b, "Monitor %s\n", m.Name)
		}
		return ok(b.String())
	case len(args) >= 3 && slices.Equal(args[:3], []string{"output", "create", "headless"}):
		if d.st.Create != "" {
			m := &Monitor{Name: d.st.Create, Width: 1920, Height: 1080, RefreshRate: 60, X: 2560, Scale: 1}
			if d.st.CreateLate > 0 {
				m.Late = d.st.CreateLate + 1
			}
			d.st.Monitors = append(mons, m)
			d.acted = true
		}
		return ok("ok")
	case len(args) >= 3 && args[0] == "output" && args[1] == "remove":
		left := slices.DeleteFunc(slices.Clone(mons), func(m *Monitor) bool { return m.Name == args[2] })
		d.acted = len(left) < len(mons)
		d.st.Monitors = left
		if d.acted {
			return ok("ok")
		}
		return ok("output not found")
	case len(args) >= 3 && args[0] == "keyword" && args[1] == "monitor":
		if d.st.Lua {
			return ok("keyword can't work with non-legacy parsers. Use eval.")
		}
		return ok(d.rule(strings.Split(args[2], ",")))
	case len(args) >= 2 && args[0] == "eval" && d.st.Lua:
		m := luaMonitor.FindStringSubmatch(args[1])
		if m == nil {
			return ok("error: bad lua")
		}
		return ok(d.rule(m[1:]))
	}
	return result{1, "unknown request", ""}
}

var position = regexp.MustCompile(`^-?\d+x-?\d+$`)

func (d *desktop) rule(words []string) string {
	if len(words) != 4 {
		return "invalid monitor rule"
	}
	name, mode, pos, scale := words[0], words[1], words[2], words[3]
	for _, m := range d.st.Monitors {
		if m.Name != name || d.st.RefuseRules {
			continue
		}
		size := d.st.Profile.Size
		if d.st.Profile.Times > 0 {
			d.st.Profile.Times--
		} else {
			size, _, _ = strings.Cut(mode, "@")
		}
		w, h, _ := strings.Cut(size, "x")
		m.Width, _ = strconv.Atoi(w)
		m.Height, _ = strconv.Atoi(h)
		rate := 60.0
		if _, r, found := strings.Cut(mode, "@"); found && r != "" {
			rate, _ = strconv.ParseFloat(r, 64)
		}
		m.RefreshRate = Float(rate)
		if position.MatchString(pos) {
			x, y, _ := strings.Cut(strings.Replace(pos, "x", "\x00", 1), "\x00")
			m.X, _ = strconv.Atoi(x)
			m.Y, _ = strconv.Atoi(y)
		}
		m.Scale = 1
		if scale != "auto" {
			f, _ := strconv.ParseFloat(scale, 64)
			m.Scale = Float(f)
		}
		m.Rule = []string{mode, pos, scale}
		d.acted = true
		return "ok"
	}
	return "invalid monitor rule"
}

// ---------- the systemd user session ----------

func (d *desktop) systemctl(args []string) result {
	if len(args) < 3 || args[0] != "--user" {
		return result{1, "a stand-in: only the user session", ""}
	}
	verb := args[1]
	var names []string
	for _, a := range args[2:] {
		if !strings.HasPrefix(a, "-") && a != "LoadState" {
			names = append(names, a)
		}
	}
	if len(names) == 0 {
		return result{1, "", "Too few arguments."}
	}
	units, name := d.st.Units, names[0]
	active, there := units[name]
	switch verb {
	case "is-active":
		if active {
			return ok("")
		}
		return result{3, "", ""}
	case "show":
		if there || name == Unit && d.st.Lingers != 0 {
			if !there && d.st.Lingers > 0 {
				d.st.Lingers--
			}
			return ok("loaded")
		}
		return ok("not-found")
	case "stop":
		if !there {
			return result{5, "", fmt.Sprintf("Failed to stop %s: Unit %s not loaded.", name, name)}
		}
		d.acted = active
		if name == Unit {
			delete(units, name) // transient: gone once it stops
		} else {
			units[name] = false
		}
		return ok("")
	case "start":
		if !there {
			return result{5, "", fmt.Sprintf("Failed to start %s: Unit %s not found.", name, name)}
		}
		if slices.Contains(d.st.StartFails, name) {
			return result{1, "", fmt.Sprintf("Job for %s failed because the control process exited with error code.\n"+
				`See "systemctl --user status %s" and "journalctl --user -xeu %s" for details.`, name, name, name)}
		}
		d.acted = !active
		units[name] = true
		return ok("")
	case "reset-failed":
		if there {
			return ok("")
		}
		return result{1, "", fmt.Sprintf("Failed to reset failed state of unit %s: Unit %s not loaded.", name, name)}
	}
	return result{1, "", fmt.Sprintf("Unknown command verb '%s'.", verb)}
}

var logPath = regexp.MustCompile(`(?m)^log_path = (.*)$`)

func (d *desktop) systemdRun(args []string) result {
	fails := d.st.RunFails == true
	if n, isNumber := d.st.RunFails.(float64); isNumber && n != 0 {
		d.st.RunFails, fails = n-1, true
	}
	if _, there := d.st.Units[Unit]; fails || there {
		return result{1, "", RunFailed}
	}
	cut := slices.Index(args, "sunshine")
	if cut < 0 || cut+1 >= len(args) {
		return result{1, "", "a stand-in: no sunshine to run"}
	}
	conf := args[cut+1]
	text, err := os.ReadFile(conf)
	if err != nil {
		return result{1, "", err.Error()}
	}
	m := logPath.FindStringSubmatch(string(text))
	if m == nil {
		return result{1, "", "a stand-in: no log_path"}
	}
	log := resolve(m[1])
	if home := resolve(os.Getenv("HOME")); !strings.HasPrefix(log, home+"/") {
		return result{1, fmt.Sprintf("a stand-in: log_path %s is outside HOME", log), ""}
	}
	// A new log each run; one it can't make, and it didn't start
	if err := os.WriteFile(log, []byte("Info: Sunshine, a stand-in\n"), 0o600); err != nil {
		return result{1, "", err.Error()}
	}
	d.st.Run = &Run{Options: slices.Clone(args[:cut]), Conf: conf, Text: string(text)}
	dies := ""
	if len(d.st.Dies) > 0 {
		dies, d.st.Dies = d.st.Dies[0], d.st.Dies[1:]
	}
	if dies != "gone" {
		d.st.Units[Unit] = dies == ""
	}
	d.acted = true
	return result{0, "", Running}
}

// resolve is path made absolute with its links followed, as far as it exists (Python's
// Path.resolve).
func resolve(path string) string {
	path, _ = filepath.Abs(path)
	rest := ""
	for p := path; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		if p == "/" {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

func (d *desktop) ss(args []string) result {
	if d.st.Units[Unit] && d.st.Listening && len(args) > 0 && args[len(args)-1] == "sport = :47989" {
		return ok("LISTEN 0 4096 *:47989 *:*")
	}
	return ok("")
}

// ---------- PipeWire ----------

func (d *desktop) pactl(args []string) result {
	st := d.st
	if !st.Pactl {
		return result{1, "", "Connection failure: Connection refused\npa_context_connect() failed: Connection refused"}
	}
	switch {
	case slices.Equal(args, []string{"info"}):
		return ok("Server Name: a stand-in")
	case slices.Equal(args, []string{"get-default-sink"}):
		return ok(st.DefaultSink)
	case len(args) == 3 && args[0] == "list" && args[1] == "short":
		var rows [][]string
		switch args[2] {
		case "sinks":
			for n, s := range st.Sinks {
				rows = append(rows, []string{strconv.Itoa(50 + n), s, "PipeWire"})
			}
		case "sink-inputs":
			for _, kv := range st.Streams {
				rows = append(rows, []string{kv.K, kv.V, "7"})
			}
		case "modules":
			rows = append(rows, []string{"1", "libpipewire-module-rt", ""})
			for _, kv := range st.Modules {
				rows = append(rows, []string{kv.K, "module-null-sink", "sink_name=" + kv.V + " rate=48000"})
			}
		default:
			return result{1, "", "Failure: No such entity"}
		}
		lines := make([]string, len(rows))
		for i, r := range rows {
			lines[i] = strings.Join(r, "\t")
		}
		return ok(strings.Join(lines, "\n"))
	case len(args) == 2 && args[0] == "set-default-sink" && slices.Contains(st.Sinks, args[1]):
		d.acted = st.DefaultSink != args[1]
		st.DefaultSink = args[1]
		return ok("")
	case len(args) == 3 && args[0] == "move-sink-input" && slices.Contains(st.Sinks, args[2]):
		if was, there := st.Streams.Get(args[1]); there {
			d.acted = was != args[2]
			st.Streams.Set(args[1], args[2])
			return ok("")
		}
	case len(args) == 2 && args[0] == "unload-module":
		if sink, there := st.Modules.Get(args[1]); there {
			st.Modules.Delete(args[1])
			if i := slices.Index(st.Sinks, sink); i >= 0 {
				st.Sinks = slices.Delete(st.Sinks, i, i+1)
			}
			d.acted = true
			return ok("")
		}
	}
	return result{1, "", "Failure: No such entity"}
}

func (d *desktop) xdgOpen([]string) result {
	if w, set := os.LookupEnv("WAYLAND_DISPLAY"); set {
		d.st.Wayland = &w
	} else {
		d.st.Wayland = nil
	}
	d.acted = true
	return ok("")
}

func (d *desktop) sunshine([]string) result {
	d.acted = true // only ever run by systemd-run: a run of its own shows in the acts
	return result{1, "", ""}
}

// ---------- the state ----------

// Load is the state in folder.
func Load(folder string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(folder, "state.json"))
	if err != nil {
		return nil, err
	}
	st := NewState()
	st.Units, st.Streams, st.Modules = nil, nil, nil
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("state.json: %w", err)
	}
	if st.Units == nil {
		st.Units = map[string]bool{}
	}
	return st, nil
}

// Save writes st to folder, whole or not at all.
func (st *State) Save(folder string) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := filepath.Join(folder, "state.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(folder, "state.json"))
}

// Locked runs part with the lock on folder's state held: what a test does to it between runs.
func Locked(folder string, part func() error) error {
	f, err := os.OpenFile(filepath.Join(folder, "lock"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return part()
}

func note(folder, log string, argv []string) {
	f, err := os.OpenFile(filepath.Join(folder, log), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(argv)
	f.Write(append(b, '\n'))
}

// Main is the stand-in called name, run with args.
func Main(name string, args []string) int {
	folder := os.Getenv("SCREEN_DESKTOP")
	if folder == "" {
		fmt.Fprintln(os.Stderr, name+": a stand-in, with no SCREEN_DESKTOP")
		return 2
	}
	argv := append([]string{name}, args...)
	hang := func(when string) {
		// What ran it, before "hanging" says it waits: one killed after that is seen to go
		parent := syscall.Getppid()
		var wait time.Duration
		var untilRelease bool
		marker := filepath.Join(folder, "hanging")
		err := Locked(folder, func() error {
			st, err := Load(folder)
			if err != nil {
				return err
			}
			h := st.Hang
			if len(h) != 3 || h[1] != when || !strings.HasPrefix(strings.Join(argv, " "), fmt.Sprint(h[0])) {
				return nil
			}
			seconds, _ := h[2].(float64)
			wait = time.Duration(seconds * float64(time.Second))
			untilRelease = h[2] == "release"
			st.Hang = nil
			if err := st.Save(folder); err != nil {
				return err
			}
			return os.WriteFile(marker, nil, 0o600)
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, name+":", err)
			os.Exit(2)
		}
		for end := time.Now().Add(wait); untilRelease || time.Now().Before(end); {
			if untilRelease {
				if _, err := os.Stat(marker); os.IsNotExist(err) {
					break
				} else if err != nil {
					fmt.Fprintln(os.Stderr, name+":", err)
					os.Exit(2)
				}
			}
			time.Sleep(20 * time.Millisecond)
			if syscall.Getppid() != parent { // what ran it was killed outright: so is this
				os.Exit(137)
			}
		}
	}
	hang("before")
	var r result
	err := Locked(folder, func() error {
		st, err := Load(folder)
		if err != nil {
			return err
		}
		note(folder, "runs", argv)
		d := &desktop{dir: folder, st: st}
		switch name {
		case "hyprctl":
			r = d.hyprctl(args)
		case "systemctl":
			r = d.systemctl(args)
		case "systemd-run":
			r = d.systemdRun(args)
		case "sunshine":
			r = d.sunshine(args)
		case "pactl":
			r = d.pactl(args)
		case "ss":
			r = d.ss(args)
		case "xdg-open":
			r = d.xdgOpen(args)
		default:
			return fmt.Errorf("no stand-in called %s", name)
		}
		if err := st.Save(folder); err != nil {
			return err
		}
		if d.acted {
			note(folder, "acts", argv)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		return 2
	}
	hang("after")
	if r.out != "" {
		fmt.Println(strings.TrimRight(r.out, "\n"))
	}
	if r.err != "" { // the real ones say why on stderr
		fmt.Fprintln(os.Stderr, r.err)
	}
	return r.code
}
