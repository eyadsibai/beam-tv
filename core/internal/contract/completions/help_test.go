//go:build linux || darwin

// Package completions tests the real shell adapters and the skill against Beam's help,
// using the installed standalone command in a sealed scratch home.
package completions

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	bashDir = ".local/share/bash-completion/completions"
	fishDir = ".config/fish/completions"
	zshDir  = ".local/share/zsh/site-functions"
	lg      = "beam -t living_room tv"
	samsung = "beam -t office tv"
	android = "beam -t bedroom tv"
	cec     = "beam -t desk tv"
	roku    = "beam -t roku_room tv"
)

var (
	tools        = []string{"beam", "cast", "tv-screen", "dlna"}
	castInternal = words("watch videos thumbs")
)

type set map[string]bool

func words(s string) set {
	out := set{}
	for _, word := range strings.Fields(s) {
		out[word] = true
	}
	return out
}

func (s set) sorted() []string {
	out := make([]string, 0, len(s))
	for w := range s {
		out = append(out, w)
	}
	slices.Sort(out)
	return out
}

func (s set) without(other set) set {
	out := set{}
	for w := range s {
		if !other[w] {
			out[w] = true
		}
	}
	return out
}

func union(sets ...set) set {
	out := set{}
	for _, s := range sets {
		for w := range s {
			out[w] = true
		}
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	if !utf8.Valid(b) {
		t.Fatalf("%s is not UTF-8 text", path)
	}
	return string(b)
}

// The subcommands on each help line, including alternatives written with |.
func parseHelp(text, tool string) set {
	found := set{}
	n := len(strings.Fields(tool))
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if !strings.HasPrefix(line, "  "+tool+" ") || len(fields) <= n || strings.ContainsAny(fields[n][:1], "[<-") {
			continue
		}
		for _, w := range strings.Split(fields[n], "|") {
			found[w] = true
		}
		for i := n + 1; i+1 < len(fields); i++ {
			if fields[i] == "|" && !strings.ContainsAny(fields[i+1][:1], "[<-") {
				found[fields[i+1]] = true
			}
		}
	}
	return found
}

// The TV-specific help strings are declared as constants; parse the Go syntax so that
// adjacent raw and interpreted literals (including literal backticks) are read as one.
func tvHelp(t *testing.T, file, name string) set {
	t.Helper()
	path := contract.Repo("core/internal/cli", file)
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	must(t, err)
	for _, declaration := range f.Decls {
		d, ok := declaration.(*ast.GenDecl)
		if !ok || d.Tok != token.CONST {
			continue
		}
		for _, spec := range d.Specs {
			v := spec.(*ast.ValueSpec)
			for i, n := range v.Names {
				if n.Name == name && i < len(v.Values) {
					return parseHelp(constText(t, v.Values[i]), "rimokon tv")
				}
			}
		}
	}
	t.Fatalf("no help constant %s in %s", name, file)
	return nil
}

func constText(t *testing.T, expr ast.Expr) string {
	t.Helper()
	switch v := expr.(type) {
	case *ast.BasicLit:
		text, err := strconv.Unquote(v.Value)
		must(t, err)
		return text
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			return constText(t, v.X) + constText(t, v.Y)
		}
	}
	t.Fatalf("help constant has unexpected expression %T", expr)
	return ""
}

func commandHelp(t *testing.T, run func(string, ...string) *contract.Result, tool, goos string) set {
	t.Helper()
	if tool == "tv-screen" && goos != "linux" {
		// There is no executable help on Darwin; the Linux completion still has to
		// name the commands from the actual help text shipped with the Linux program.
		return parseHelp(read(t, contract.Repo("core/internal/screen/help.txt")), tool)
	}
	if tool == "beam" {
		return parseHelp(run(tool, "help", "all").Out, "rimokon")
	}
	r := run(tool, "--help")
	return parseHelp(r.Out+r.Err, tool)
}

func helpSets(t *testing.T, h *contract.Home) map[string]set {
	t.Helper()
	out := map[string]set{}
	for _, tool := range tools {
		out[tool] = commandHelp(t, h.Run, tool, runtime.GOOS)
	}
	out[lg] = tvHelp(t, "tv.go", "tvHelpText")
	out[samsung] = tvHelp(t, "tv.go", "samsungHelp")
	out[android] = tvHelp(t, "voice.go", "androidtvHelp")
	out[cec] = tvHelp(t, "voice.go", "cecHelp")
	out[roku] = tvHelp(t, "roku_help.go", "rokuHelp")
	return out
}

func subset(t *testing.T, where string, got, want set) {
	t.Helper()
	if missing := want.without(got); len(missing) != 0 {
		t.Errorf("%s: missing %q in %q", where, missing.sorted(), got.sorted())
	}
}

func TestLinuxOnlyScreenCompletionHelpOnDarwin(t *testing.T) {
	// The source help is used for this simulated GOOS, without invoking the tool.
	unexpected := func(string, ...string) *contract.Result {
		t.Fatal("the Linux-only tool cannot print help on Darwin")
		return nil
	}
	subset(t, "tv-screen help on Darwin", commandHelp(t, unexpected, "tv-screen", "darwin"), words("extend off status toggle headless"))
}

func TestHelpIsParsed(t *testing.T) {
	h := contract.New(t)
	subs := helpSets(t, h)
	for tool, got := range subs {
		if len(got) < 5 {
			t.Errorf("%s help gave only %q", tool, got.sorted())
		}
	}
	for tool, want := range map[string]set{
		"beam": words("speakers"), lg: words("rew"), samsung: words("pair"),
		cec: words("find host on off prev"), android: words("adb pair playing seek"),
		"cast": union(words("move clear prev jump sub-offset recent"), castInternal),
	} {
		subset(t, tool, subs[tool], want)
	}
}
