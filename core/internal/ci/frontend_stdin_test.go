package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Pasted paths, links and search text can contain credentials. Both desktop frontends
// pass them via stdin so another local process cannot read them from argv.
var (
	pastedValues       = regexp.MustCompile(`\b(typed|query|q|video|path|urls)\b`)
	quotedSource       = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
	swiftInterpolation = regexp.MustCompile(`\\\([^)]*\b(typed|query|q|video|path|urls)\b[^)]*\)`)
	swiftMedia         = regexp.MustCompile(`"(ytsearch|youtube)"|"cast", \[[^\]]*"(play|add)"`)
)

var swiftStarts = []string{"Shell.run(", "Shell.fire(", ".start("}
var qmlStarts = []string{"execDetached(", "command: ", ".command = ", "restartProc(ytSearch, ",
	"restartProc(ytPlay, ", "castCmd(", "win.cast(", "run(["}

// sourceArguments finds the balanced arguments after each literal call prefix. For
// QML it scans one argument, stopping at an un-nested comma, newline or closing
// delimiter. For Swift it scans the whole parenthesized argument list. These are
// conservative source checks for the call sites used in the frontends.
func sourceArguments(src string, starts []string, fullCall bool) []string {
	escaped := make([]string, len(starts))
	for i, start := range starts {
		escaped[i] = regexp.QuoteMeta(start)
	}
	matches := regexp.MustCompile(strings.Join(escaped, "|")).FindAllStringIndex(src, -1)
	var result []string
	for _, match := range matches {
		depth := 0
		if fullCall || strings.HasSuffix(src[match[0]:match[1]], "[") {
			depth = 1 // run([ has already consumed the array's opening bracket.
		}
		end := match[1]
		var quote byte
		for ; end < len(src); end++ {
			c := src[end]
			if quote != 0 {
				switch c {
				case '\\':
					if end+1 < len(src) {
						end++
					}
				case quote:
					quote = 0
				}
				continue
			}
			if c == '"' || c == '\'' || c == '`' {
				quote = c
				continue
			}
			switch c {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth--
			}
			if fullCall && depth == 0 ||
				!fullCall && (depth < 0 || depth == 0 && (c == ',' || c == '\n')) {
				break
			}
		}
		result = append(result, src[match[1]:end])
	}
	return result
}

func swiftStdinLeaks(src string) []string {
	var bad []string
	for _, call := range sourceArguments(src, swiftStarts, true) {
		args, _, hasInput := strings.Cut(call, "input:")
		if pastedValues.MatchString(quotedSource.ReplaceAllString(args, "")) || swiftInterpolation.MatchString(args) ||
			swiftMedia.MatchString(call) && (!strings.Contains(args, `"--stdin"`) || !hasInput) {
			bad = append(bad, call)
		}
	}
	return bad
}

func TestSwiftStdinScannerSeesArguments(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{`Shell.fire("cast", ["play", typed])`, []string{`"cast", ["play", typed]`}},
		{`s.start("beam", ["tv", "ytsearch", q])`, []string{`"beam", ["tv", "ytsearch", q]`}},
		{`Shell.fire("cast", ["play", "\(typed)"])`, []string{`"cast", ["play", "\(typed)"]`}},
		{`Shell.run("cast", ["add", "/x.mkv"], timeout: 9)`, []string{`"cast", ["add", "/x.mkv"], timeout: 9`}},
		{`Shell.fire("cast", ["play", "--stdin"], input: typed + "\n")`, nil},
		{`Shell.run("beam", ["tv", "youtube", "--stdin"], timeout: 120, input: id + "\n")`, nil},
	} {
		if got := swiftStdinLeaks(c.src); !slices.Equal(got, c.want) {
			t.Errorf("scanner on %q: got %q, want %q", c.src, got, c.want)
		}
	}
}

// Strip line comments without losing the rest of a command that includes a
// quoted URL. The original QML source check ignored comments, but a literal
// https:// inside an argument is not the start of a comment.
func qmlWithoutLineComments(src string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				out.WriteByte(src[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
		} else if c == '/' && i+1 < len(src) && src[i+1] == '/' && (i == 0 || src[i-1] != '\\') {
			for i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func TestQMLStdinScannerSeesArrayArguments(t *testing.T) {
	for _, c := range []struct {
		src  string
		leak bool
	}{
		{`run(["cast", "play", typed])`, true},
		{`execDetached(["cast", "add", "literal\")", path])`, true},
		{`run(["cast", "play", "--stdin"])`, false},
		{`execDetached(["cast", "add", "https://example.com/v", path]) // a real comment`, true},
	} {
		args := sourceArguments(qmlWithoutLineComments(c.src), qmlStarts, false)
		if len(args) != 1 {
			t.Fatalf("scanner found %d commands in %q", len(args), c.src)
		}
		if pastedValues.MatchString(quotedSource.ReplaceAllString(args[0], "")) != c.leak {
			t.Errorf("unexpected stdin scanner result for %q", c.src)
		}
	}
}

func frontendSource(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func frontendSources(t *testing.T, dir, ext string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"+ext))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no %s files in %s", ext, dir)
	}
	return files
}

func sourceSection(t *testing.T, src, start, end string) string {
	t.Helper()
	_, rest, ok := strings.Cut(src, start)
	if !ok {
		t.Fatalf("source section %q is missing", start)
	}
	body, _, ok := strings.Cut(rest, end)
	if !ok {
		t.Fatalf("source section %q has no ending %q", start, end)
	}
	return body
}

func sourceHas(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("source is missing %q", want)
	}
}

func sourceOrder(t *testing.T, text, first, second string) {
	t.Helper()
	i, j := strings.Index(text, first), strings.Index(text, second)
	if i < 0 || j < 0 || i >= j {
		t.Errorf("source must contain %q before %q", first, second)
	}
}

const (
	qmlFrontend = "../../../.config/omarchy/plugins/eyad.rimokon"
	appFrontend = "../../../apps/linux"
	macFrontend = "../../../macos/Sources/Beam"
)

func TestPluginKeepsPastedValuesOffArgv(t *testing.T) {
	for _, dir := range []string{qmlFrontend, appFrontend, filepath.Join(appFrontend, "Rimokon")} {
		for _, file := range frontendSources(t, dir, ".qml") {
			t.Run(filepath.Base(dir)+"/"+filepath.Base(file), func(t *testing.T) {
				src := qmlWithoutLineComments(frontendSource(t, dir, filepath.Base(file)))
				for _, args := range sourceArguments(src, qmlStarts, false) {
					if pastedValues.MatchString(quotedSource.ReplaceAllString(args, "")) {
						t.Errorf("pasted value in command: %q", args)
					}
				}
				for _, word := range []string{"ytsearch", "youtube"} {
					prefix := regexp.MustCompile(`"tv", "` + word + `"`)
					for _, m := range prefix.FindAllStringIndex(src, -1) {
						if !strings.HasPrefix(src[m[1]:], `, "--stdin"]`) {
							t.Errorf("%s doesn't pass input via stdin", word)
						}
					}
				}
				for _, leak := range []*regexp.Regexp{
					regexp.MustCompile(`\["cast", (add \? )?"(play|add)"`),
					regexp.MustCompile(`(castCmd|cast)\(\[[^\]]*"(play|add)"`),
				} {
					if leak.MatchString(src) {
						t.Errorf("direct media command: %q", leak.FindString(src))
					}
				}
			})
		}
	}
	service := frontendSource(t, appFrontend, "Service.qml")
	// Both play and add use the accepted exact TV and keep the media on
	// stdin. A queue command can start playback, so it cannot inherit the
	// TV the app initially opened on.
	castInput := sourceSection(t, service, "function castInput(args, targets)", "// ---- beam's log")
	sourceOrder(t, castInput, `if (!canControlTV) return`, `command: beam(["cast"].concat(args, ["--stdin"]))`)
	sourceHas(t, castInput, `input: targets.join("\n") + "\n"`)
	sourceHas(t, frontendSource(t, appFrontend, "CastWindow.qml"), `"library", "search", "--json", "--library", source, "--stdin"]`)
	for _, name := range []string{"Service.qml", "RemoteYouTube.qml"} {
		sourceHas(t, frontendSource(t, appFrontend, name), "stdinEnabled = false")
	}
	// The bar still closes its own process stdin, even after the windows moved.
	sourceHas(t, frontendSource(t, qmlFrontend, "Service.qml"), "stdinEnabled = false")
}

func TestMacAppKeepsPastedValuesOffArgv(t *testing.T) {
	for _, file := range frontendSources(t, macFrontend, ".swift") {
		t.Run(filepath.Base(file), func(t *testing.T) {
			if bad := swiftStdinLeaks(frontendSource(t, macFrontend, filepath.Base(file))); len(bad) != 0 {
				t.Errorf("pasted values may reach command arguments: %q", bad)
			}
		})
	}
	caster := frontendSource(t, macFrontend, "Caster.swift")
	sourceHas(t, caster, `command(args + ["--stdin"], input:`)
	sourceHas(t, caster, `["library", "search", "--json", "--library", name, "--stdin"]`)
	// A single pasted path must not become several targets.
	body := sourceSection(t, caster, "func cast(_ args", "func play(")
	sourceOrder(t, body, `$0 == "\n" || $0 == "\r"`, "command(")
	// Why one was refused shows with a video there and without: after both
	playing := sourceSection(t, frontendSource(t, macFrontend, "CastView.swift"), "private var nowPlaying: some View", "if !caster.group.isEmpty {")
	sourceOrder(t, playing, "if caster.title.isEmpty {", "} else {")
	sourceOrder(t, playing, "\n            } else {", "\n            }\n")
	sourceOrder(t, playing, "\n            }\n", "\n            if !caster.error.isEmpty {")
	sourceOrder(t, playing, "\n            if !caster.error.isEmpty {", "Text(caster.error)")
}

// The Mac's cast window offers no jump in a queue that only waits, paused: the caster refuses one (#819).
// (The Linux windows run in the linuxapp contracts.)
func TestMacAppOffersNoJumpInAQueueThatWaits(t *testing.T) {
	caster := frontendSource(t, macFrontend, "Caster.swift")
	sourceHas(t, caster, "var canSeek: Bool { active && !status.waiting && !status.live }") // CastStateTests reads it from a line
	view := frontendSource(t, macFrontend, "CastView.swift")
	slider, _, _ := strings.Cut(view, "Slider(value:")
	if i := strings.LastIndex(slider, "if caster."); i < 0 || !strings.HasPrefix(slider[i:], "if caster.canSeek ") {
		t.Error("the seek bar is there while the queue waits")
	}
	jumps := regexp.MustCompile(`(?m)^.*\["seek", "[-+]10"\].*\n(.*)$`).FindAllStringSubmatch(view, -1)
	if len(jumps) != 2 {
		t.Fatalf("%d jump buttons, want 2", len(jumps))
	}
	for _, j := range jumps {
		if strings.TrimSpace(j[1]) != ".disabled(!caster.canSeek)" {
			t.Errorf("a jump button stays on while the queue waits: %s", j[0])
		}
	}
}

func TestPluginStdinJobRefusesLineBreaksAndCleansUp(t *testing.T) {
	service := frontendSource(t, appFrontend, "Service.qml")
	body := sourceSection(t, service, "function castInput", "function cast(path)")
	sourceOrder(t, body, `/[\r\n]/.test(t)`, "createObject")
	job := sourceSection(t, service, "id: stdinJob", "\n  }")
	if !regexp.MustCompile(`onExited: (function\(code\) \{ .*; )?finish\(\)`).MatchString(job) {
		t.Error("stdin job does not destroy itself on exit")
	}
	sourceHas(t, job, "onRunningChanged: if (!running && !began) finish()")
	finish := sourceSection(t, job, "function finish()", "stdinEnabled:")
	sourceOrder(t, finish, "if (done) return", "done = true")
	sourceOrder(t, finish, "done = true", "root.stdinJobs = Math.max(0, root.stdinJobs - 1)")
	sourceOrder(t, finish, "root.stdinJobs = Math.max(0, root.stdinJobs - 1)", "destroy()")
	sourceHas(t, body, "if (job) { stdinJobs++; job.running = true }")
}
