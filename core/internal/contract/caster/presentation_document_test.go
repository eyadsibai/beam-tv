//go:build linux || darwin

package caster

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// documentTools are stand-ins for poppler and LibreOffice: a document of so many pages, red ones and blue
// ones by turns. LibreOffice makes a PDF of what it's given, and each says how it was run.
func (f *fixture) documentTools(pages int) {
	f.t.Helper()
	for i, c := range []color.RGBA{{B: 255, A: 255}, {R: 255, A: 255}} {
		img := image.NewRGBA(image.Rect(0, 0, 160, 120))
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
		out, err := os.Create(f.Path("page" + strconv.Itoa(i) + ".png"))
		must(f.t, err)
		must(f.t, png.Encode(out, img))
		must(f.t, out.Close())
	}
	notes := `echo "${0##*/} $*" >>` + py.ShellQuote(f.Path("tools.ran")) + "\n"
	f.Stub("pdfinfo", notes+`for a; do last=$a; done
case $(head -c 5 "$last") in
%PDF-) echo "Title: private"; echo "Pages:          `+strconv.Itoa(pages)+`" ;;
LOCK*) echo "Command Line Error: Incorrect password" >&2; exit 1 ;;
*) echo "Syntax Error: not a PDF" >&2; exit 1 ;;
esac`)
	f.Stub("pdftoppm", notes+`while [ $# -gt 2 ]; do [ "$1" = -f ] && n=$2; shift; done
cp `+py.ShellQuote(f.Path("page"))+`$((n % 2)).png "$2.png"`)
	f.Stub("soffice", notes+`while [ $# -gt 1 ]; do [ "$1" = --outdir ] && out=$2; shift; done
f=${1##*/}; printf '%%PDF-1.7 of slides' >"$out/${f%.*}.pdf"`)
}

func (f *fixture) toolsRan() []string {
	b, _ := os.ReadFile(f.Path("tools.ran"))
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

// A PDF, and slides, are shown as photos are, a page at a time. Each page is drawn when it's its turn, so a
// long document doesn't keep anybody waiting. The document itself never goes to the TV.
func TestPresentCLIDocuments(t *testing.T) {
	for _, name := range []string{"talk.pdf", "talk.pptx"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.realMediaTools("ffmpeg", "ffprobe")
			f.documentTools(300)
			doc := f.document(name, "%PDF-1.7")
			p := f.Start("present", "living", doc)
			presentPage(t, f, p, "Page 1/300")
			mediaEqual(t, f.tv.State().State, "PAUSED_PLAYBACK")
			assertPhotoColor(t, f, shownClip(t, f), true)
			p.Write("next\n")
			presentPage(t, f, p, "Page 2/300")
			assertPhotoColor(t, f, shownClip(t, f), false)
			p.Write("300\n")
			presentPage(t, f, p, "Page 300/300")
			for _, there := range []string{"0\n", "301\n"} {
				p.Write(there)
			}
			presentPage(t, f, p, "There are 300 pages")
			p.Write("stop\n")
			if r := p.Wait(); r.Code != 0 || r.Err != "" {
				t.Fatalf("%s: exit %d, %q", name, r.Code, r.Err)
			}
			ran := f.toolsRan()
			if n := len(slices.DeleteFunc(slices.Clone(ran), func(s string) bool { return !strings.HasPrefix(s, "pdftoppm") })); n < 3 || n > 5 { // the ones shown, and the ones after them
				t.Errorf("%s: drew %d pages for the three shown: %q", name, n, ran)
			}
			if converted := strings.HasPrefix(ran[0], "soffice "); converted != (name == "talk.pptx") {
				t.Errorf("%s: %q", name, ran)
			}
			if text := f.beamText(); strings.Contains(text, "talk") || strings.Contains(text, filepath.Dir(doc)) {
				t.Errorf("%s: the document's name reached the log", name)
			}
			presentGone(t, f)
		})
	}
}

// What's wrong with a document, or missing on the computer, is said before the TV is touched.
func TestPresentCLIDocumentsThatCannotBeShown(t *testing.T) {
	for _, tc := range []struct {
		name, content, without, says string
		pages                        int
	}{
		{"a.pdf", "LOCKED", "", "needs a password", 3},
		{"a.pdf", "garbage", "", "can't read that PDF", 3},
		{"a.pdf", "%PDF-1.7", "", "has no pages", 0},
		{"a.pdf", "%PDF-1.7", "pdfinfo", "install poppler", 3},
		{"a.odp", "slides", "soffice", "install LibreOffice", 3},
		{"a.txt", "words", "", "a folder of photos, a PDF or slides", 3},
	} {
		t.Run(tc.says, func(t *testing.T) {
			f := newFixture(t)
			f.documentTools(tc.pages)
			if tc.without != "" {
				must(t, os.Remove(f.Path("bin/"+tc.without)))
			}
			doc := f.document(tc.name, tc.content)
			r := f.Beam("present", "living", doc)
			if r.Code != 1 || !strings.Contains(r.Err, tc.says) {
				t.Errorf("%s of %s without %q: exit %d, %q", tc.name, tc.content, tc.without, r.Code, r.Err)
			}
			mediaEqual(t, len(f.actions()), 0)
			presentGone(t, f)
		})
	}
}

// Ctrl-C while LibreOffice works ends it too, with what it started.
func TestPresentCLIInterruptWhileSlidesConvert(t *testing.T) {
	f := newFixture(t)
	f.documentTools(1)
	sleep, err := exec.LookPath("sleep")
	must(t, err)
	f.Stub("soffice", py.ShellQuote(sleep)+` 60 & echo $! >`+py.ShellQuote(f.Path("child"))+`; wait`)
	p := f.Start("present", "living", f.document("a.pptx", "slides"))
	child := ""
	f.Home.Within(10*time.Second, "the conversion", func() bool {
		b, _ := os.ReadFile(f.Path("child"))
		child = strings.TrimSpace(string(b))
		return child != ""
	})
	p.Signal(syscall.SIGINT)
	p.Wait()
	f.Home.Within(5*time.Second, "its child's end", func() bool { return exec.Command("kill", "-0", child).Run() != nil })
	mediaEqual(t, len(f.actions()), 0)
	presentGone(t, f)
}

// The real tools, where they are.
func TestPresentCLIARealPDF(t *testing.T) {
	info, err := exec.LookPath("pdfinfo")
	draws, err2 := exec.LookPath("pdftoppm")
	if err != nil || err2 != nil {
		t.Skip("no poppler here")
	}
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	f.Stub("pdfinfo", "exec "+py.ShellQuote(info)+` "$@"`)
	f.Stub("pdftoppm", "exec "+py.ShellQuote(draws)+` "$@"`)
	p := f.Start("present", "living", f.document("a.pdf", twoPagePDF()))
	presentPage(t, f, p, "Page 1/2")
	assertPhotoColor(t, f, shownClip(t, f), true)
	p.Write("n\n")
	presentPage(t, f, p, "Page 2/2")
	assertPhotoColor(t, f, shownClip(t, f), false)
	p.Write("q\n")
	if r := p.Wait(); r.Code != 0 {
		t.Fatal(r.Err)
	}
}

// twoPagePDF is a red page and a blue one.
func twoPagePDF() string {
	var b strings.Builder
	var at []int
	b.WriteString("%PDF-1.4\n")
	object := func(s string) {
		at = append(at, b.Len())
		b.WriteString(strconv.Itoa(len(at)) + " 0 obj\n" + s + "\nendobj\n")
	}
	object("<</Type/Catalog/Pages 2 0 R>>")
	object("<</Type/Pages/Count 2/Kids[3 0 R 5 0 R]>>")
	for i, fill := range []string{"1 0 0 rg 0 0 320 180 re f", "0 0 1 rg 0 0 320 180 re f"} {
		object("<</Type/Page/Parent 2 0 R/MediaBox[0 0 320 180]/Contents " + strconv.Itoa(4+2*i) + " 0 R>>")
		object("<</Length " + strconv.Itoa(len(fill)) + ">>stream\n" + fill + "\nendstream")
	}
	start := b.Len()
	b.WriteString("xref\n0 7\n0000000000 65535 f \n")
	for _, n := range at {
		s := strconv.Itoa(n)
		b.WriteString(strings.Repeat("0", 10-len(s)) + s + " 00000 n \n")
	}
	b.WriteString("trailer<</Size 7/Root 1 0 R>>\nstartxref\n" + strconv.Itoa(start) + "\n%%EOF\n")
	return b.String()
}

func (f *fixture) document(name, content string) string {
	f.t.Helper()
	must(f.t, os.MkdirAll(f.Path("docs"), 0o700))
	f.File("docs/"+name, content, 0o600)
	return f.Path("docs/" + name)
}

// shownClip is what the TV was given for the page it holds.
func shownClip(t *testing.T, f *fixture) []byte {
	t.Helper()
	code, _, b, err := photoFetch(t, f.tv.Host(), f.tv.State().URI)
	must(t, err)
	mediaEqual(t, code, 200)
	return b
}
