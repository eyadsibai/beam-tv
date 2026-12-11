package lgtv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/config"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const mdnsName = "LGwebOSTV.local"

// die prints "lgtv: msg" and exits 1, as the Python one's sys.exit(f"lgtv: {msg}").
func die(msg string) {
	os.Stdout.Sync()
	fmt.Fprintf(os.Stderr, "lgtv: %s\n", msg)
	os.Exit(1)
}

// debug is a timing line on stderr with LGTV_DEBUG=1.
func debug(msg string) {
	if v := os.Getenv("LGTV_DEBUG"); v != "" && v != "0" {
		fmt.Fprintf(os.Stderr, "lgtv debug: %s\n", msg)
	}
}

type tvConf struct{ name, host, mac string }

// loadConf is the current TV when it's an LG (tvcommon.tv_conf("lg")), else empty.
func loadConf() tvConf {
	s, err := config.Settings()
	if err != nil {
		die(err.Error())
	}
	tv, err := config.ResolveTV("", s)
	if err != nil || tv == nil || tv.Value("kind") != "lg" {
		return tvConf{}
	}
	return tvConf{tv.Value("name"), tv.Value("host"), tv.Value("mac")}
}

// secret is tvcommon.tv_secret("lg", name).
func secret(name string) string {
	p, err := config.TVSecret("lg", name)
	if err != nil {
		die(err.Error())
	}
	return p
}

// run runs a command for its output, as subprocess.run(capture_output=True, timeout):
// "" when it can't start or takes too long.
func runOutput(timeout time.Duration, name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Args[0] = name
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", false
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return "", false
	}
	return string(out), true
}

// mdnsHost is LGwebOSTV.local's IPv4 address, or "": avahi-resolve where it's installed,
// else the system resolver (Bonjour answers .local names on macOS).
func mdnsHost() string {
	if _, err := exec.LookPath("avahi-resolve"); err == nil {
		out, ok := runOutput(5*time.Second, "avahi-resolve", "-4", "-n", mdnsName)
		if !ok {
			return ""
		}
		f := py.Fields(out)
		if len(f) > 1 {
			return f[1]
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", mdnsName)
	if err != nil || len(ips) == 0 {
		return ""
	}
	return ips[0].String()
}

// knock connects to the TV's port 3001 and lets go: whether it answered.
func knock(host string) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, "3001"), 700*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var macDigits = regexp.MustCompile(`[^0-9a-f]`)

// sameTV says whether the TV at host has this MAC. Knocking first puts it in the ARP table.
func sameTV(host, mac string) bool {
	knock(host)
	found := macDigits.ReplaceAllString(py.Lower(macFor(host)), "")
	return found != "" && found == macDigits.ReplaceAllString(py.Lower(mac), "")
}

var (
	ipNeigh = regexp.MustCompile(`lladdr ([0-9a-f:]{17})`)
	arpN    = regexp.MustCompile(` at ([0-9a-f]{1,2}(?::[0-9a-f]{1,2}){5})`)
)

// macFor is the MAC of a host just talked to, from the neighbour table: `ip neigh` on
// Linux, `arp -n` on macOS and BSD (which drops leading zeros). "" if unknown.
func macFor(host string) string {
	for _, c := range []struct {
		cmd []string
		pat *regexp.Regexp
	}{{[]string{"ip", "neigh", "show", host}, ipNeigh}, {[]string{"arp", "-n", host}, arpN}} {
		out, ok := runOutput(5*time.Second, c.cmd[0], c.cmd[1:]...)
		if !ok {
			continue
		}
		if m := c.pat.FindStringSubmatch(py.Lower(out)); m != nil {
			parts := strings.Split(m[1], ":")
			for i, p := range parts {
				if len(p) < 2 {
					parts[i] = "0" + p
				}
			}
			return strings.Join(parts, ":")
		}
	}
	return ""
}

func hostOverridden() bool { return os.Getenv("LGTV_HOST") != "" }

var notAddrChars = regexp.MustCompile(`[^A-Za-z0-9.-]`)

// keyFile is the client key to pair with. An LGTV_HOST at another address than the
// configured TV's is another TV, with a key file of its own named from the address.
func keyFile() string {
	keyfile := secret("client-key")
	own := func(addr string) string {
		addr = strings.Trim(notAddrChars.ReplaceAllString(addr, "_"), ".")
		if addr == "" {
			addr = "_"
		}
		return filepath.Join(filepath.Dir(keyfile), "override-"+addr+".lg-client-key")
	}
	override, saved := os.Getenv("LGTV_HOST"), loadConf().host
	if override != "" && override != saved {
		return own(override)
	}
	// A TV paired through LGTV_HOST and set up since keeps that pairing (moved, not copied)
	if saved != "" {
		if _, err := os.Stat(keyfile); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(own(saved)); err == nil {
				if err := config.CopyPrivate(own(saved), keyfile); err != nil {
					die(fmt.Sprintf("can't move the pairing key: %v", err))
				}
				os.Remove(own(saved))
			}
		}
	}
	return keyfile
}

// tvHost is the TV's address: LGTV_HOST, else the saved one while it answers, else
// LGwebOSTV.local when it's this TV (by its MAC), else the saved one (maybe in standby).
func tvHost() string {
	if hostOverridden() {
		return os.Getenv("LGTV_HOST")
	}
	conf := loadConf()
	if conf.host != "" && knock(conf.host) {
		return conf.host
	}
	found := mdnsHost()
	if found != "" && (conf.host == "" || conf.mac != "" && sameTV(found, conf.mac)) {
		return found
	}
	if conf.host == "" {
		die("can't find the TV (" + mdnsName + "); set LGTV_HOST")
	}
	return conf.host
}

// remember stores the TV's address and MAC after a successful connection, unless
// LGTV_HOST is in use.
func remember(host string) {
	if hostOverridden() {
		return
	}
	if err := config.SaveTVConf("lg", host, macFor(host)); err != nil {
		debug(fmt.Sprintf("couldn't save the TV's address: %v", err))
	}
}

// ---------- what was on before: lgtv close goes back to it ----------
// ~/.local/state/beam/lg-previous.json, readable only by you:
// {"<tv>": {"<app opened>": {"prev": "<app or input>", "at": <unix time>}}}

const previousFor = 12 * 3600

func previousFile() string { return filepath.Join(config.StateDir(), "lg-previous.json") }

// previousKey is which TV the records are for: the configured one by name, an
// LGTV_HOST by address.
func previousKey() string {
	override, saved := os.Getenv("LGTV_HOST"), loadConf().host
	if override != "" && override != saved {
		return "@" + override
	}
	name, err := config.CurrentName("lg")
	if err != nil {
		die(err.Error())
	}
	return name
}

// previousLocked holds lg-previous.lock while fn reads, changes and writes the records.
// Without the lock it goes ahead unlocked: the records are only a convenience.
func previousLocked(fn func()) {
	d := filepath.Dir(previousFile())
	var lock *os.File
	err := os.MkdirAll(d, 0o777)
	if err == nil {
		lock, err = os.OpenFile(filepath.Join(d, "lg-previous.lock"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	}
	if err == nil {
		for {
			if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
				break
			}
		}
	}
	if err != nil {
		debug(fmt.Sprintf("couldn't lock %s: %v", previousFile(), err))
	}
	if lock != nil {
		defer lock.Close()
	}
	fn()
}

type record struct {
	prev string
	at   py.Number
}

// records is this TV's records in order, as a dict keeps them.
type records struct {
	keys []string
	recs map[string]record
}

func (r *records) pop(app string) (record, bool) {
	rec, ok := r.recs[app]
	if !ok {
		return rec, false
	}
	delete(r.recs, app)
	for i, k := range r.keys {
		if k == app {
			r.keys = append(r.keys[:i], r.keys[i+1:]...)
			break
		}
	}
	return rec, true
}

func (r *records) set(app string, rec record) {
	if _, ok := r.recs[app]; !ok {
		r.keys = append(r.keys, app)
	}
	r.recs[app] = rec
}

// loadPrevious is (all records, this TV's), tolerating a missing or mangled file.
func loadPrevious() (*py.Object, *records) {
	all := py.NewObject()
	if data, err := os.ReadFile(previousFile()); err == nil {
		if v, err := py.Load(data); err == nil && py.AsObject(v) != nil {
			all = py.AsObject(v)
		}
	}
	mine := &records{recs: map[string]record{}}
	if o := py.AsObject(all.Get(previousKey())); o != nil {
		for _, app := range o.Keys {
			r := py.AsObject(o.Vals[app])
			prev, ok := r.Get("prev").(string)
			at, isNum := r.Get("at").(py.Number)
			if r != nil && ok && isNum {
				mine.set(app, record{prev, at})
			}
		}
	}
	return all, mine
}

func savePrevious(all *py.Object, mine *records) {
	key := previousKey()
	keys := mine.keys
	if len(keys) > 20 { // the newest 20 are plenty
		keys = keys[len(keys)-20:]
	}
	if len(keys) == 0 {
		if all.Has(key) {
			delete(all.Vals, key)
			for i, k := range all.Keys {
				if k == key {
					all.Keys = append(all.Keys[:i], all.Keys[i+1:]...)
					break
				}
			}
		}
	} else {
		o := py.NewObject()
		for _, app := range keys {
			r := mine.recs[app]
			o.Set(app, py.NewObject().Set("prev", r.prev).Set("at", r.at))
		}
		all.Set(key, o)
	}
	if err := config.WritePrivate(previousFile(), []byte(py.Dumps(all, true))); err != nil {
		debug(fmt.Sprintf("couldn't save %s: %v", previousFile(), err))
	}
}

func now() py.Number { return py.Number(fmt.Sprint(time.Now().Unix())) }

// noteLaunch remembers that before was on screen when app was opened. Opening the app
// already on screen keeps its record; with before unknown (""), an older record for app
// is dropped, so a later close goes Home rather than somewhere stale.
func noteLaunch(app, before string) {
	if app == "" || before == app {
		return
	}
	previousLocked(func() {
		all, mine := loadPrevious()
		if _, had := mine.pop(app); !had && before == "" {
			return
		}
		if before != "" {
			mine.set(app, record{before, now()})
		}
		savePrevious(all, mine)
	})
}

// takePrevious forgets what was on before app (it has closed) and returns it, or "" when
// there's no record or it's over 12 hours old. Apps opened over app now go back to that.
func takePrevious(app string) string {
	prev := ""
	previousLocked(func() {
		all, mine := loadPrevious()
		if len(mine.keys) == 0 {
			return
		}
		if rec, ok := mine.pop(app); ok {
			age := float64(time.Now().UnixNano())/1e9 - rec.at.Float()
			if age >= 0 && age < previousFor {
				prev = rec.prev
			}
		}
		for _, other := range append([]string(nil), mine.keys...) {
			r := mine.recs[other]
			if r.prev == app {
				if prev != "" && prev != other {
					r.prev = prev
					mine.recs[other] = r
				} else {
					mine.pop(other)
				}
			}
		}
		savePrevious(all, mine)
	})
	return prev
}
