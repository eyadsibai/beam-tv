package tvpages

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const root = "../../../"

func read(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(root + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func made(t *testing.T) map[string]string {
	t.Helper()
	files, err := Pages(read(t, "site/index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// The pages in site/tv are what these facts make, and there's one for each kind.
func TestThePagesAreMadeFromTheFacts(t *testing.T) {
	files := made(t)
	for _, kind := range config.OwnKinds {
		if files[kind+".html"] == "" {
			t.Errorf("no page for %s", kind)
		}
	}
	const how = "; RIMOKON_GOLDEN=write go test ./internal/tvpages writes it"
	for name, page := range files {
		path := root + "site/tv/" + name
		if os.Getenv("RIMOKON_GOLDEN") == "write" {
			if err := os.WriteFile(path, []byte(page), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if is, err := os.ReadFile(path); err != nil || string(is) != page {
			t.Errorf("site/tv/%s isn't what the facts make (%v)%s", name, err, how)
		}
	}
	there, _ := filepath.Glob(root + "site/tv/*")
	if len(there) != len(files) {
		t.Errorf("site/tv has %q", there)
	}
}

// Each page is found by its own name, from the home page and by search engines.
func TestThePagesCanBeFound(t *testing.T) {
	home, sitemap := read(t, "site/index.html"), read(t, "site/sitemap.xml")
	seen := map[string]bool{}
	for _, p := range pages {
		for _, s := range []string{p.Title, p.About} {
			if s == "" || seen[s] {
				t.Errorf("%s: %q isn't its own", p.Kind, s)
			}
			seen[s] = true
		}
		if n := len([]rune(p.About)); n > 165 {
			t.Errorf("%s: %d letters is too long for a search result", p.Kind, n)
		}
		if !strings.Contains(home, `href="tv/`+p.File()+`"`) {
			t.Errorf("the home page has no link to %s", p.File())
		}
		if !strings.Contains(sitemap, "<loc>https://rimokon.dev/tv/"+p.File()+"</loc>") {
			t.Errorf("sitemap.xml lacks %s", p.File())
		}
	}
}

// What the pages say to type is there to be typed, and their links lead somewhere.
func TestCommandsAndLinks(t *testing.T) {
	help := read(t, "core/internal/cli/help-all.txt")
	commandRE := regexp.MustCompile(`<code>rimokon ([a-z-]+)`)
	hrefRE := regexp.MustCompile(`(?:href|src)="([^"]+)"`)
	idRE := regexp.MustCompile(` id="([^"]+)"`)
	for name, page := range made(t) {
		for _, m := range commandRE.FindAllStringSubmatch(page, -1) {
			if !regexp.MustCompile(`(?m)\brimokon (?:tv )?(?:[a-z]+ \| )*` + regexp.QuoteMeta(m[1]) + `\b`).MatchString(help) {
				t.Errorf("%s: rimokon help all has no rimokon %s", name, m[1])
			}
		}
		if at := strings.Index(page, "`"); at >= 0 {
			t.Errorf("%s: a stray mark: %q", name, page[at:min(at+30, len(page))])
		}
		for _, m := range hrefRE.FindAllStringSubmatch(page, -1) {
			link, part, _ := strings.Cut(m[1], "#")
			in, file := page, ""
			switch docs, isDoc := strings.CutPrefix(link, "https://github.com/eyadsibai/rimokon/blob/main/"); {
			case isDoc:
				file = docs
			case strings.HasPrefix(link, "https://"), link == "":
			case link == "../":
				file = "site/index.html"
			case strings.HasPrefix(link, "../assets/"):
				file = strings.TrimPrefix(link, "../")
			default:
				file = filepath.Join("site/tv", link)
			}
			if file != "" {
				in = read(t, file)
			}
			var ids []string
			for _, id := range idRE.FindAllStringSubmatch(in, -1) {
				ids = append(ids, id[1])
			}
			if strings.HasSuffix(file, ".md") {
				for _, h := range regexp.MustCompile(`(?m)^#+ (.+)$`).FindAllStringSubmatch(in, -1) {
					ids = append(ids, strings.ReplaceAll(regexp.MustCompile(`[^a-z0-9 _-]`).ReplaceAllString(strings.ToLower(h[1]), ""), " ", "-"))
				}
			}
			if part != "" && !slices.Contains(ids, part) {
				t.Errorf("%s: %s has no #%s", name, m[1], part)
			}
		}
	}
}

// What to do with the pairing prompt is only for a kind that pairs.
func TestPairingIsForAKindThatPairs(t *testing.T) {
	for _, p := range pages {
		_, pairs := device.Paired(p.Kind, "box")
		if nothing := strings.Contains(p.Paired, "nothing to pair") || strings.Contains(p.Paired, "no pairing"); nothing == pairs {
			t.Errorf("%s pairs: %t, and its page says %q", p.Kind, pairs, p.Paired)
		}
	}
}

// combined is one answer for several features: yes if it has all, no if it has none.
func combined(kind string, ids ...string) Answer {
	all := Answers(kind)
	first := all[ids[0]]
	for _, id := range ids {
		if all[id] != first {
			return Partly
		}
	}
	return first
}

// rows are the features that the website's table and the README's have as well, by a part of the
// row's name.
var rows = []struct {
	name string
	ids  []string
}{
	{"Power, inputs, apps, keys, terminal remote", []string{"power", "keys", "apps"}},
	{"Volume and mute", []string{"volume"}},
	{"Typing into the TV", []string{"type"}},
	{"Remote window on Linux", []string{"window"}},
	{"YouTube playback", []string{"youtube"}},
	{"What’s playing and where", []string{"playing"}},
	{"Cast files and web links", []string{"cast"}},
	{"See the TV’s screen on the laptop", []string{"shot"}},
	{"The TV as a wireless screen", []string{"screen"}},
}

// The website's table, the README's and the pages can't disagree.
func TestTheTablesSayTheSame(t *testing.T) {
	kinds := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec"} // the columns
	compare := func(where, row string, cells []Answer) {
		t.Helper()
		for _, r := range rows {
			if !strings.Contains(row, r.name) {
				continue
			}
			if len(cells) != len(kinds) {
				t.Errorf("%s: %s has %d answers", where, r.name, len(cells))
				return
			}
			for i, kind := range kinds {
				if want := combined(kind, r.ids...); cells[i] != want {
					t.Errorf("%s: %s, on %s: %s, and its page says %s", where, r.name, kind, cells[i], want)
				}
			}
			return
		}
	}
	found := map[string]int{}
	note := func(where, row string) {
		for _, r := range rows {
			if strings.Contains(row, r.name) {
				found[where+r.name]++
			}
		}
	}

	cellRE := regexp.MustCompile(`<td class="(?:lg|ss|atv|rk|cc|dlna|cec) ([ypn])"`)
	for _, row := range regexp.MustCompile(`(?s)<tr><th scope="row">.*?</tr>`).FindAllString(read(t, "site/index.html"), -1) {
		var cells []Answer
		for _, m := range cellRE.FindAllStringSubmatch(row, -1) {
			cells = append(cells, Answer(m[1]))
		}
		compare("the website", row, cells)
		note("site", row)
	}

	inTable := false
	for _, line := range strings.Split(read(t, "README.md"), "\n") {
		inTable = strings.HasPrefix(line, "| Feature |") || inTable && strings.HasPrefix(line, "|")
		if !inTable {
			continue
		}
		cols := strings.Split(strings.ReplaceAll(line, "'", "’"), "|")
		var cells []Answer
		for _, c := range cols[2 : len(cols)-2] {
			switch c = strings.TrimSpace(c); {
			case strings.HasPrefix(c, "✅"):
				cells = append(cells, Yes)
			case strings.HasPrefix(c, "No"):
				cells = append(cells, No)
			default:
				cells = append(cells, Partly)
			}
		}
		compare("the README", cols[1], cells)
		note("readme", cols[1])
	}
	for _, r := range rows {
		if found["site"+r.name] != 1 || found["readme"+r.name] != 1 {
			t.Errorf("%q is in the website's table %d times and in the README's %d", r.name, found["site"+r.name], found["readme"+r.name])
		}
	}
}
