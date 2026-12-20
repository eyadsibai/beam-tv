package web

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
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
