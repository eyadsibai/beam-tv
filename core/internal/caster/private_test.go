package caster

import (
	"slices"
	"strings"
	"testing"
)

func TestLinksOnStdin(t *testing.T) {
	const a, b = "https://a.example/?token=s3cret", "HTTP://b.example/s3cret"
	for _, c := range []struct{ args, rest, input string }{
		{"film.mkv --folder", "film.mkv --folder", ""},
		{"--loud film.mkv", "--loud film.mkv", ""}, // cast says what's wrong
		{"--to", "--to", ""},
		{a, "--stdin", a},
		{"film.mkv --no-subs " + a + " b.mkv " + b, "film.mkv --no-subs --stdin", a + " b.mkv " + b},
		{"--to kitchen " + a + " --transcode", "--to kitchen --transcode --stdin", a},
		{a + " --to=kitchen", "--to=kitchen --stdin", a},
		{"--all --from-start " + a, "--all --from-start --stdin", a},
		{"--audio " + a, "--audio --stdin", a},
		{"--library jf:1 " + a, "--library jf:1 --stdin", a},
		{"--stdin " + a, "--stdin", a},
	} {
		rest, input, err := LinksOnStdin(strings.Fields(c.args))
		if err != nil || !slices.Equal(rest, strings.Fields(c.rest)) || !slices.Equal(strings.Fields(input), strings.Fields(c.input)) {
			t.Errorf("%s: %q, %q, %v", c.args, rest, input, err)
		}
	}
	for args, why := range map[string]string{
		"--loud " + a:          "unknown option --loud",
		a + " --loud":          "unknown option --loud",
		"film.mkv --loud=" + a: "unknown option --loud",
		"--to " + a + " x.mkv": "--to can't have a link",
		"--to=" + a + " x.mkv": "--to can't have a link",
		a + " --to":            "--to has no value",
		"--to --all " + a:      "--to has no value",
		"--folder=" + a:        "unknown option --folder=",
	} {
		rest, input, err := LinksOnStdin(strings.Fields(args))
		if err == nil || !strings.HasPrefix(err.Error(), strings.TrimSuffix(why, "=")) || strings.Contains(err.Error(), "s3cret") || rest != nil || input != "" {
			t.Errorf("%s: %q, %q, %v", args, rest, input, err)
		}
	}
}
