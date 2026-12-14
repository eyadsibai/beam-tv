package config

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const usage = `  tvcommon.py env [--tv NAME] [--sonos NAME]   the chosen TV and speaker, as shell lines
  tvcommon.py tvs [--json] | speakers [--json] list them
  tvcommon.py tv-named WORD                    the TV WORD names, by name or unique prefix
  tvcommon.py add-tv NAME KIND HOST [--keep-default] | name-for KIND HOST | tv-set NAME cast ID
  tvcommon.py add-speaker NAME KIND HOST | add-sonos NAME HOST
  tvcommon.py link TV SPEAKER|none | use TV | forget TV
  tvcommon.py set KEY VALUE | unset KEY | get KEY | slug TEXT [DEFAULT] | migrate
  tvcommon.py ytsearch --stdin                 search YouTube (the search on stdin): JSON lines
`

// writes are tvcommon.py's commands that change the settings, not ported yet.
var writes = map[string]bool{"migrate": true, "set": true, "unset": true, "add-tv": true, "name-for": true,
	"add-speaker": true, "add-sonos": true, "link": true, "use": true, "forget": true, "tv-set": true,
	"ytsearch": true} // ytsearch isn't a write, but it isn't ported either

// Main is the `tvcommon` tool: tvcommon.py's read-only commands (env, get, tvs, speakers,
// tv-named, slug), with the same output. It returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	code, err := run(cmd, args, stdout)
	var lookup LookupError
	var notUTF8 NotUTF8
	switch {
	case errors.As(err, &lookup), errors.As(err, &notUTF8): // Python's LookupError and ValueError
		fmt.Fprintf(stderr, "beam: %s\n", strings.Trim(err.Error(), "'"))
		return 2
	case err != nil:
		fmt.Fprintf(stderr, "beam: %v\n", err)
		return 1
	case code == 2:
		fmt.Fprint(stderr, usage)
	case code == 3:
		fmt.Fprintf(stderr, "beam-core: tvcommon %s isn't in beam-core yet; use .local/share/beam/tvcommon.py\n", cmd)
		return 2
	}
	return code
}

func run(cmd string, args []string, out io.Writer) (int, error) {
	switch {
	case cmd == "env":
		return 0, shellEnv(args, out)
	case cmd == "get" && len(args) == 1:
		v, err := Setting(args[0], "")
		if err != nil || v == "" {
			return 1, err
		}
		fmt.Fprintln(out, v)
	case cmd == "tvs" && (len(args) == 0 || len(args) == 1 && args[0] == "--json"):
		return 0, ListTVs(len(args) == 1, out)
	case cmd == "speakers" && (len(args) == 0 || len(args) == 1 && args[0] == "--json"):
		return 0, ListSpeakers(len(args) == 1, out)
	case cmd == "tv-named" && len(args) == 1:
		s, err := Settings()
		if err != nil {
			return 1, err
		}
		name, ok := TVNamed(args[0], s)
		if !ok {
			return 1, nil
		}
		fmt.Fprintln(out, name)
	case cmd == "slug" && (len(args) == 1 || len(args) == 2):
		def := "tv"
		if len(args) == 2 {
			def = args[1]
		}
		fmt.Fprintln(out, Slug(args[0], def))
	case writes[cmd]:
		return 3, nil
	default:
		return 2, nil
	}
	return 0, nil
}

// pad is Python's f"{s:<n}": left-aligned, padded to n characters.
func pad(s string, n int) string {
	if c := len([]rune(s)); c < n {
		return s + strings.Repeat(" ", n-c)
	}
	return s
}

// ListSpeakers prints the speakers set up (beam speakers [--json]), one empty line for none.
func ListSpeakers(asJSON bool, out io.Writer) error {
	s, err := Settings()
	if err != nil {
		return err
	}
	names, spk := Speakers(s)
	if asJSON {
		rows := make([][]py.Item, 0, len(names))
		for _, n := range names {
			var row []py.Item
			for _, k := range spk[n].Keys() {
				row = append(row, py.Item{Key: k, Val: spk[n].Value(k)})
			}
			rows = append(rows, row)
		}
		fmt.Fprintln(out, py.DumpsObjects(rows))
		return nil
	}
	lines := make([]string, 0, len(names))
	for _, n := range names {
		lines = append(lines, fmt.Sprintf("  %s %s %s", pad(n, 14), pad(spk[n].Value("kind"), 10), spk[n].Value("host")))
	}
	fmt.Fprintln(out, strings.Join(lines, "\n"))
	return nil
}

// ListTVs prints the TVs set up (beam tvs [--json]), the current one marked.
func ListTVs(asJSON bool, out io.Writer) error {
	s, err := Settings()
	if err != nil {
		return err
	}
	current, hasCurrent := "", false
	if tv, err := ResolveTV("", s); err == nil && tv != nil {
		current, hasCurrent = tv.Value("name"), true
	}
	names, tvs := TVs(s)
	// A TV's own name= field wins over its key, as in Python's {"name": key} | parse_tv(v)
	isCurrent := func(n string) bool { return hasCurrent && tvs[n].Value("name") == current }
	if asJSON {
		rows := make([][]py.Item, 0, len(names))
		for _, n := range names {
			var row []py.Item
			seen := false
			for _, k := range tvs[n].Keys() {
				var v any = tvs[n].Value(k)
				if k == "current" { // t | {"current": ...} keeps the key where it was
					v, seen = isCurrent(n), true
				}
				row = append(row, py.Item{Key: k, Val: v})
			}
			if !seen {
				row = append(row, py.Item{Key: "current", Val: isCurrent(n)})
			}
			rows = append(rows, row)
		}
		fmt.Fprintln(out, py.DumpsObjects(rows))
		return nil
	}
	for _, n := range names {
		t := tvs[n]
		var extra []string
		for _, k := range []string{"mac", "sonos", "speaker", "cast"} {
			if v := t.Value(k); v != "" {
				extra = append(extra, k+"="+v)
			}
		}
		mark := " "
		if isCurrent(n) {
			mark = "*"
		}
		kind, ok := t.Get("kind")
		if !ok {
			kind = "?"
		}
		line := fmt.Sprintf("%s %s %s %s %s", mark, pad(t.Value("name"), 14), pad(kind, 10), pad(t.Value("host"), 16),
			strings.Join(extra, "  "))
		fmt.Fprintln(out, py.RStrip(line))
	}
	return nil
}

func shellEnv(args []string, out io.Writer) error {
	var wantTV, wantSonos string
	for len(args) > 0 {
		flag, value := args[0], ""
		if len(args) > 1 {
			value = args[1]
		}
		if len(args) > 2 {
			args = args[2:]
		} else {
			args = nil
		}
		switch flag {
		case "--tv":
			wantTV = value
		case "--sonos":
			wantSonos = value
		}
	}
	s, err := Settings()
	if err != nil {
		return err
	}
	tv, err := ResolveTV(wantTV, s)
	if err != nil {
		return err
	}
	spk, err := ResolveSpeaker(wantSonos, tv, s, false)
	if err != nil {
		return err
	}
	if spk == nil {
		spk = NewDict()
	}
	var opts []string
	for _, k := range []string{"zone", "pid", "port"} {
		if v := spk.Value(k); v != "" {
			opts = append(opts, k+"="+v)
		}
	}
	if tv == nil {
		tv = NewDict()
	}
	configured := ""
	if tv.Len() > 0 {
		configured = "1"
	}
	for _, kv := range [][2]string{{"BEAM_TV", tv.Value("name")}, {"BEAM_TV_KIND", tv.Value("kind")},
		{"BEAM_TV_HOST", tv.Value("host")}, {"BEAM_SONOS_NAME", spk.Value("name")}, {"BEAM_SONOS_HOST", spk.Value("host")},
		{"BEAM_SPEAKER_KIND", spk.Value("kind")}, {"BEAM_SPEAKER_OPTS", strings.Join(opts, " ")},
		{"BEAM_CONFIGURED", configured}} {
		fmt.Fprintf(out, "%s=%s\n", kv[0], py.ShellQuote(kv[1]))
	}
	return nil
}
