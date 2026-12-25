package scenes

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// What a scene's lines say may be private: a link with a token in it, a text to type. The rimokon that runs a
// line, and the cast that it runs, have it on no command line, which any program on the computer can read. A
// scene in a scene is no different.
func TestTheWordsOfALineAreOnNoCommandLine(t *testing.T) {
	h := newHome(t)
	const secret = "https://example.com/v?token=" + contract.Private
	// It notes its command line and those of its parents, and what it's given
	h.Stub("cast", `for a; do [ "$a" = --stdin ] && in=$(cat); done
echo "$* <$in>${BEAM_SCENE_WORDS+, and the words in its environment}" >>'`+h.Path("runs")+`'
pid=$$
while [ "$pid" -gt 1 ] && [ -r "/proc/$pid/cmdline" ]; do
    { tr '\0' ' ' <"/proc/$pid/cmdline"; echo; } >>'`+h.Path("lines")+`'
    pid=$(sed 's/.*) . \([0-9]*\) .*/\1/' "/proc/$pid/stat")
done`)
	scene(t, h, "inner", "cast "+secret+"\n-t kitchen cast add film.mkv --no-subs "+secret+" 'other film.mkv' --folder\n")
	scene(t, h, "movie", "inner\ncast --transcode "+secret+"\ncast film.mkv\n")
	r := h.Beam("movie")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, %q", r.Code, r.Err)
	}
	want := []string{"play --stdin <" + secret + ">", "add film.mkv --no-subs --folder --stdin <" + secret, "other film.mkv>",
		"play --transcode --stdin <" + secret + ">", "play film.mkv <>"}
	if got := ran(t, h); !slices.Equal(got, want) {
		t.Errorf("cast was given %q, want %q", got, want)
	}
	scene(t, h, "latin", "cast 'caf\xe9.mkv' --no-subs\n") // a file's name can be any bytes
	h.Beam("latin")
	if got := ran(t, h); !slices.Equal(got, []string{"play caf\xe9.mkv --no-subs <>"}) {
		t.Errorf("cast was given %q", got)
	}
	// An option that nobody knows may take the link: nothing runs
	scene(t, h, "loud", "cast --loud "+secret+"\n")
	if r := h.Beam("loud"); r.Code != 1 || !strings.Contains(r.Err, "unknown option --loud") || strings.Contains(r.Err, contract.Private) {
		t.Errorf("an unknown option: exit %d, %q", r.Code, r.Err)
	}
	if got := ran(t, h); len(got) != 0 {
		t.Errorf("cast ran as %q", got)
	}
	// The line's own links, then those on the scene's stdin
	scene(t, h, "both", "cast --stdin "+secret+"\n")
	h.Input("https://b.example\n").Beam("both")
	if got := ran(t, h); !slices.Equal(got, []string{"play --stdin <" + secret, "https://b.example>"}) {
		t.Errorf("cast was given %q", got)
	}
	// The program itself looks for this word, before beam does
	scene(t, h, "helping", "help demo\n")
	if r := h.Beam("helping"); r.Code != 0 || r.Out != "> beam help demo\n"+h.Beam("help", "demo").Out {
		t.Errorf("help demo in a scene: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	lines, err := os.ReadFile(h.Path("lines"))
	must(t, err)
	if n := strings.Count(string(lines), " play "); n < 3 {
		t.Fatalf("the command lines weren't noted: %q", lines)
	}
	if strings.Contains(string(lines), contract.Private) {
		t.Errorf("a command line has the link's token:\n%s", lines)
	}
}
