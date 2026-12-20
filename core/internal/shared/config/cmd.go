package config

import (
	"fmt"
	"io"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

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
	return ListSpeakersFrom(s, asJSON, out)
}

// ListSpeakersFrom prints speakers from the caller's validated snapshot.
func ListSpeakersFrom(s *Dict, asJSON bool, out io.Writer) error {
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
	return ListTVsFrom(s, asJSON, out)
}

// ListTVsFrom prints TVs from the caller's validated snapshot.
func ListTVsFrom(s *Dict, asJSON bool, out io.Writer) error {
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
