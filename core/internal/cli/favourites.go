package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// beam apps [--json] [--refresh]: your favourite apps (apps in config.toml), and which of them the TV can
// open (shared/apps), for the remotes' app buttons. An LG or a Samsung TV is asked for its list
// of apps, which is kept ten minutes; beam apps --all, every app on the TV, is apps.go's.

const (
	appsCacheFor = 10 * time.Minute // how long a TV's list of its apps is trusted
	appsAskFor   = 20 * time.Second // how long a TV may take to list them
)

var appsUsage = "usage: rimokon apps [--json] [--refresh]   (or: rimokon apps --all [--json])"

var appsHelp = fmt.Sprintf(`rimokon apps [--json] [--refresh]

Your favourite apps (apps in ~/.config/rimokon/config.toml, default
"%s") and which of them the current TV can open.
The remotes show a button for each one it can. --refresh asks the TV again
instead of using the list it gave in the last %d minutes.

rimokon apps --all [--json] lists the apps on the TV instead (Android TV: with network debugging).
`, strings.Join(apps.DefaultFavourites, ", "), int(appsCacheFor/time.Minute))

// isFavourites says whether beam apps' arguments ask for the favourites: anything but --all.
func isFavourites(words []string) bool {
	return len(words) > 0 && words[0] == "apps" && !slices.Contains(words[1:], "--all")
}

// favourites is beam apps [--json] [--refresh] for tv (none: no name), its settings in the
// environment.
func (b *beam) favourites(ctx context.Context, tv *config.Dict, args []string) int {
	asJSON, refresh := false, false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--refresh":
			refresh = true
		default:
			if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
				fmt.Fprint(b.stdout, appsHelp)
				return 0
			}
			fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), appsUsage)
			return 2
		}
	}
	var which *apps.TV
	var listed []apps.Listed
	checked := true
	if name := tv.Value("name"); name != "" {
		which = &apps.TV{Name: name, Kind: tv.Value("kind")}
		about := device.About(which.Kind)
		which.MissingList = about.MissingAppList
		if about.ListsApps {
			var source string
			listed, source = b.installed(ctx, tv, refresh)
			checked = source == "cache" || source == "tv"
		}
	}
	favourites := apps.ParseFavourites(os.Getenv("BEAM_APPS"))
	if list, ok := b.settings.List("BEAM_APPS"); ok {
		favourites = apps.NormalizeFavourites(list)
	}
	result := apps.Check(favourites, which, listed, checked)
	if asJSON {
		// Keep the app rows and ids intact for older remotes. The public
		// button data needs neither the opaque title ID nor a launch payload.
		if names := config.ShowNames(b.settings); len(names) > 0 && which != nil {
			result.Set("shows", showButtons(b.settings, names, which, listed, checked))
		}
		fmt.Fprintln(b.stdout, py.Dumps(result, false))
		return 0
	}
	name := strOf(result.Get("tv"))
	if name == "" {
		name = "no TV"
	}
	head := "favourites (apps) on " + name
	if k := strOf(result.Get("kind")); k != "" {
		head += " (" + k + ")"
	}
	if result.Get("checked") != true {
		head += ", not checked with the TV"
	}
	fmt.Fprintln(b.stdout, head)
	for _, r := range result.Get("apps").([]any) {
		row := py.AsObject(r)
		mark, what := "--", strOf(row.Get("reason"))
		if row.Get("available") == true {
			mark, what = "ok", strOf(row.Get("id"))
		}
		fmt.Fprintf(b.stdout, "  %s  %s %s\n", mark, ljust(strOf(row.Get("label")), 16), what)
	}
	return 0
}

// strOf is v when it's a string, else "".
func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// installed is an LG or Samsung TV's list of its apps, and where it came from: "cache" (asked
// within ten minutes), "tv", "stale" (an older list: the TV didn't say), or "" with no list.
func (b *beam) installed(ctx context.Context, tv *config.Dict, refresh bool) ([]apps.Listed, string) {
	saved := cacheForTV(tv)
	if !refresh {
		if list, ok := saved.read(appsCacheFor); ok {
			return list, "cache"
		}
	}
	if list, ok := b.askForApps(ctx, tv); ok {
		saved.write(list) // a list another beam apps saves at the same moment, or a full disk: the next asks again
		return list, "tv"
	}
	if list, ok := saved.read(0); ok {
		return list, "stale"
	}
	return nil, ""
}

// askForApps asks the TV for its list of apps, as beam tv apps --json does, saying nothing of
// what goes wrong: false when it can't say (it's off, or a Samsung that won't list them).
func (b *beam) askForApps(ctx context.Context, tv *config.Dict) ([]apps.Listed, bool) {
	ctx, cancel := context.WithTimeout(ctx, appsAskFor)
	defer cancel()
	cfg := device.Config{Name: tv.Value("name"), Kind: tv.Value("kind"), Host: tv.Value("host"), Fields: map[string]string{}}
	for _, k := range tv.Keys() {
		cfg.Fields[k] = tv.Value(k)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return nil, false
	}
	quiet := *b
	quiet.stdout, quiet.stderr = io.Discard, io.Discard
	c := &command{beam: &quiet, drv: drv, tv: cfg.Name, kind: cfg.Kind}
	s, code := c.connect(ctx, io.Discard)
	if code != 0 {
		return nil, false
	}
	defer s.Close()
	got, err := s.Apps(ctx)
	if err != nil {
		return nil, false
	}
	list := []apps.Listed{}
	for _, a := range got {
		if a.ID != "" {
			list = append(list, apps.Listed{ID: a.ID, Name: a.Name})
		}
	}
	return list, true
}

// appsCache is where a TV's list of its apps is kept: ~/.local/state/beam/apps/<tv>.json, with
// the kind and address it was asked at, and when (as tvapps.py kept it, so an update keeps it).
type appsCache struct{ name, kind, host string }

func cacheForTV(tv *config.Dict) appsCache {
	saved := appsCache{name: tv.Value("name"), kind: tv.Value("kind"), host: tv.Value("host")}
	if h := config.OtherAddress(saved.kind); h != "" {
		saved.host = h // beam tv asks the TV there
	}
	if k := device.About(saved.kind); len(k.PortFields) > 0 && len(k.Ports) > 0 {
		// Different ECP ports on the same host can be different receivers.
		saved.host = net.JoinHostPort(saved.host, cmp.Or(tv.Value(k.PortFields[0]), strconv.Itoa(k.Ports[0])))
	}
	return saved
}

func (a appsCache) file() string {
	name := a.name
	if name == "" {
		name = "tv"
	}
	return filepath.Join(config.StateDir(), "apps", name+".json")
}

// read is the list saved for this TV, at this address, within maxAge (0: any age).
func (a appsCache) read(maxAge time.Duration) ([]apps.Listed, bool) {
	data, err := os.ReadFile(a.file())
	if err != nil {
		return nil, false
	}
	v, err := py.Load(data)
	o := py.AsObject(v)
	if err != nil || o == nil || o.Get("kind") != a.kind {
		return nil, false
	}
	if host := o.Get("host"); host != nil && host != a.host || host == nil && a.host != "" { // null: none
		return nil, false
	}
	at, ok := o.Get("at").(py.Number)
	if !ok {
		return nil, false
	}
	if age := float64(time.Now().UnixNano())/1e9 - at.Float(); maxAge > 0 && !(age >= 0 && age < maxAge.Seconds()) {
		return nil, false
	}
	l, ok := o.Get("apps").([]any)
	if !ok {
		return nil, false
	}
	list := []apps.Listed{}
	for _, x := range l {
		e := py.AsObject(x)
		id, _ := e.Get("id").(string)
		name, _ := e.Get("name").(string)
		if id != "" {
			list = append(list, apps.Listed{ID: id, Name: name})
		}
	}
	return list, true
}

// write saves the list, by a new file put in the old one's place.
func (a appsCache) write(list []apps.Listed) {
	saved := []any{}
	for _, l := range list {
		saved = append(saved, py.NewObject().Set("id", l.ID).Set("name", l.Name))
	}
	var host any
	if a.host != "" {
		host = a.host
	}
	body := py.Dumps(py.NewObject().Set("kind", a.kind).Set("host", host).
		Set("at", py.Number(py.FloatRepr(float64(time.Now().UnixNano())/1e9))).Set("apps", saved), true)
	// Caching is best effort; the private writer publishes a complete file atomically.
	_ = config.WritePrivate(a.file(), []byte(body))
}

// A saved show can be present even when its service isn't a favourite.
// Use the same app availability rules, including an unavailable TV list.
func showButtons(settings *config.Dict, names []string, tv *apps.TV, listed []apps.Listed, checked bool) []any {
	rows := []any{}
	for _, name := range names {
		title, _ := config.Show(settings, name)
		if a := apps.Find(title.Service); a != nil && len(a.IDs(tv.Kind)) == 0 && !slices.ContainsFunc(listed, func(l apps.Listed) bool { return serviceName(a, l.Name) }) {
			continue
		}
		one := apps.Check([]string{title.Service}, tv, listed, checked)
		choices, _ := one.Get("apps").([]any)
		if len(choices) != 1 {
			continue
		}
		app, _ := choices[0].(*py.Object)
		if app == nil || app.Get("available") != true {
			continue
		}
		notice := whyOnlyApp(title, tv.Kind)
		rows = append(rows, py.NewObject().Set("name", name).Set("service", title.Service).Set("app_only", notice != ""))
	}
	return rows
}
