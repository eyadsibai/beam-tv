package config

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
)

// A table written by hand says which of its fields is wrong.
func TestShowTableNamesTheFieldThatIsWrong(t *testing.T) {
	tomlHome(t)
	for body, field := range map[string]string{
		"service='netflix'\nid='81411100'":              "service",
		"service='Hulu'\nid='81411100'":                 "service",
		"id='81411100'":                                 "service",
		"service='Netflix'":                             "id",
		"service='Netflix'\nid=81411100":                "id",
		"service='Netflix'\nid='film:81411100'":         "id",
		"service='Netflix'\nid='81411100'\nkind='film'": "kind",
	} {
		_, err := parseTOML("config.toml", "[show.family]\n"+body+"\n")
		if err == nil || !strings.Contains(err.Error(), "show.family."+field) {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// People write tables in every way that TOML has. Each is read, and taking one out leaves the others.
func TestShowTablesInEveryForm(t *testing.T) {
	for name, text := range map[string]string{
		"inline":         "show = { one = { service = 'Netflix', id = '1' }, two = { service = 'Netflix', id = '2' } }\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\n",
		"inline in show": "[show]\none = { service = 'Netflix', id = '1' } # mine\ntwo = { service = 'Netflix', id = '2' }\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\n",
		"dotted":         "show.one.service = 'Netflix'\nshow.one.id = '1'\nshow.two.service = 'Netflix'\nshow.two.id = '2'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\n",
		"quoted":         "[\"show\".'one']\nservice = 'Netflix'\nid = '1'\n[show . two]\nservice = 'Netflix'\nid = '2'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\n",
		"windows":        "[show.one]\r\nservice = 'Netflix'\r\nid = '1'\r\n\r\n[show.two]\r\nservice = 'Netflix'\r\nid = '2'\r\n[tv.den]\r\nkind = 'lg'\r\nhost = '127.0.0.1'\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			tomlHome(t)
			write(t, ConfigFile(), text)
			is := func(want string) {
				t.Helper()
				s, err := Settings()
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Join(ShowNames(s), " "); got != want {
					t.Errorf("shows %q, want %q", got, want)
				}
				if _, tvs := TVs(s); tvs["den"] == nil {
					t.Error("the TV is gone")
				}
			}
			is("one two")
			if err := RemoveShow("one"); err == nil {
				is("two")
			} else if !strings.Contains(err.Error(), "cannot safely edit") || !strings.HasPrefix(name, "inline") {
				t.Error("remove:", err)
			}
			if err := AddShow("three", shows.Title{Service: "YouTube", ID: "dQw4w9WgXcQ"}); err != nil {
				after, _ := os.ReadFile(ConfigFile())
				t.Logf("add: %v\n%s", err, after) // refused is fine, broken isn't
			}
			if _, err := Settings(); err != nil {
				t.Error("left settings that can't be read:", err)
			}
		})
	}
}
