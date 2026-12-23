package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// pageSection is the part of the embedded page from start up to end; the page's
// shipped JavaScript is the subject of these tests, not a second copy of it.
func pageSection(t *testing.T, text, start, end string) string {
	t.Helper()
	first := strings.Index(text, start)
	if first < 0 {
		t.Fatalf("the page has no %q", start)
	}
	last := strings.Index(text[first+len(start):], end)
	if last < 0 {
		t.Fatalf("the page has no %q after %q", end, start)
	}
	return text[first : first+len(start)+last]
}

func pageText(t *testing.T) string {
	t.Helper()
	if !utf8.Valid(page) {
		t.Fatal("the embedded web page is not UTF-8")
	}
	return string(page)
}

func TestPage_ThePagePlaysALinkFromEitherButton(t *testing.T) {
	text := pageText(t)
	for _, c := range []struct{ source, want string }{
		{pageSection(t, text, "async function search()", "\n}"), "if (isLink(q)) { castLink(); return; }"},
		{text, `const isLink = (t) => linkKind(t) !== "";`},
		{pageSection(t, text, "async function typeText(", "\n}"), "if (isLink(text)) { castLink(); return; }"},
		{text, `$("do-type").hidden = !canType || link;`},
		{text, `$("do-tvsearch").hidden = !canTvSearch || link;`},
		{pageSection(t, text, "async function searchOnTv()", "\n}"), "if (isLink(q)) { castLink(); return; }"},
		{pageSection(t, text, "async function castLink()", "\n}"), `if (linkKind(url) !== "youtubeNoVideo") toast(`},
		{pageSection(t, text, "async function castLink()", "\n}"), "opensApp(url)"},
	} {
		if !strings.Contains(c.source, c.want) {
			t.Errorf("page lacks %q", c.want)
		}
	}
}

func TestPage_ListsAreRebuiltOnlyWhenTheyChange(t *testing.T) {
	text := pageText(t)
	render := pageSection(t, text, "function render", "async function poll")
	if strings.Contains(render, "replaceChildren") {
		t.Error("render replaces children directly, without checking whether the list changed")
	}
	code := pageSection(t, text, "const built = {};", "function render")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the rebuild function")
	}
	const exercise = `
const box = { n: 0, replaceChildren(...k) { this.n++; this.kids = k; } };
const $ = () => box;
const make = (t) => t.id;
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
const same = box.n;
rebuild("tvs", [{id: "a"}, {id: "b", current: true}], (t) => [t.id, !!t.current], make);
console.log(JSON.stringify([same, box.n, box.kids]));
`
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-e", code+exercise)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin",
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run"), "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"),
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"), "BEAM_NO_DISCOVERY=1"}
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("rebuild script: %v: %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	var got []any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := []any{float64(1), float64(2), []any{"a", "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rebuild returned %v, want %v", got, want)
	}
}

// A button that shows only an icon has nothing to read out without a label, and an icon
// whose name is mistyped shows as an empty button.
func TestPage_EveryIconIsDrawnAndEveryIconButtonIsNamed(t *testing.T) {
	text := pageText(t)
	used := regexp.MustCompile(`#i-([a-z]+)`).FindAllStringSubmatch(text, -1)
	if len(used) < 15 {
		t.Fatalf("found only %d icons", len(used))
	}
	for _, m := range used {
		if !strings.Contains(text, `<symbol id="i-`+m[1]+`"`) {
			t.Errorf("no icon is drawn for %q", m[1])
		}
	}
	tags := regexp.MustCompile(`<[^>]+>`)
	buttons := regexp.MustCompile(`(?s)<button([^>]*)>(.*?)</button>`).FindAllStringSubmatch(text, -1)
	if len(buttons) < 20 {
		t.Fatalf("found only %d buttons", len(buttons))
	}
	for _, b := range buttons {
		if strings.TrimSpace(tags.ReplaceAllString(b[2], "")) == "" && !strings.Contains(b[1], "aria-label=") {
			t.Errorf("a button has no name: %s", b[0])
		}
	}
}

// The page asks no other server for anything but YouTube's search pictures.
func TestPage_NamesNoFontHost(t *testing.T) {
	for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(pageText(t), -1) {
		if !strings.HasPrefix(m[1], "/fonts/") {
			t.Errorf("the page loads %s", m[1])
		}
	}
}

// Chrome picks one face of a family by weight before it looks at unicode-range, so an Arabic
// face that shares the Latin ones' family and has other weights is never used.
func TestPage_ArabicHasAFontFamilyOfItsOwn(t *testing.T) {
	face := regexp.MustCompile(`@font-face\{font-family:([^;]+);[^}]*url\(/fonts/([a-z0-9-]+)\)`)
	family := map[string]string{}
	for _, m := range face.FindAllStringSubmatch(pageText(t), -1) {
		family[m[2]] = m[1]
	}
	arabic, latin := family["arabic"], family["latin-500"]
	if arabic == "" || latin == "" || arabic == latin || family["latin-800"] != latin {
		t.Fatalf("the faces' families: %v", family)
	}
	if want := "--font:" + latin + "," + arabic + ","; !strings.Contains(pageText(t), want) {
		t.Errorf("the page's fonts don't start with %q", want)
	}
}

// A name or message in Arabic goes from right to left, its punctuation too.
func TestPage_TextFromOutsideHasItsOwnDirection(t *testing.T) {
	for _, want := range []string{`id="toast" role="status" dir="auto"`, `const t = el("div", { dir: "auto" })`} {
		if !strings.Contains(pageText(t), want) {
			t.Errorf("the page has no %s", want)
		}
	}
}

// The browser tab and a phone's home screen show the same logo as the Mac app: the letter
// ri as two keys, persimmon on aubergine.
func TestIcon_IsTheLogo(t *testing.T) {
	var keys, fills, strokes []string
	for d := xml.NewDecoder(strings.NewReader(icon)); ; {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the icon isn't valid SVG: %v", err)
		}
		tag, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		for _, a := range tag.Attr {
			switch {
			case a.Name.Local == "d":
				keys = append(keys, a.Value)
			case a.Name.Local == "fill" && a.Value != "none":
				fills = append(fills, a.Value)
			case a.Name.Local == "stroke":
				strokes = append(strokes, a.Value)
			}
		}
	}
	if want := []string{"M36 28V62", "M84 28V60C84 82 72 94 52 98"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("keys %q, want %q", keys, want)
	}
	if !reflect.DeepEqual(fills, []string{"#3A1238"}) || !reflect.DeepEqual(strokes, []string{"#FF5A36"}) {
		t.Errorf("fills %q and strokes %q, want persimmon keys on aubergine", fills, strokes)
	}
}

// What a phone shows of the program's name: the tab, the home screen, and the page before a TV
// has answered.
func TestPage_ItsNameIsRimokon(t *testing.T) {
	text := pageText(t)
	for _, want := range []string{
		"<title>Rimokon</title>",
		`<meta name="apple-mobile-web-app-title" content="Rimokon">`,
		`<span id="tv-name" dir="auto">Rimokon</span>`,
		`<p class="muted" id="foot">Rimokon</p>`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if left := regexp.MustCompile(`(?:>|content=")Beam(?:<|")`).FindAllString(text, -1); left != nil {
		t.Errorf("the page still shows the old name: %q", left)
	}
}
