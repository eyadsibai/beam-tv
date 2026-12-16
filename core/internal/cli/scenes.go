package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// Scenes: ~/.config/beam/scenes/<name>, a beam command a line, run by beam <name>, and listed by
// beam scenes. As the bash beam's (run_scene, scene_words, list_setup scenes), faults and all:
// #260 is what puts its reading of quotes and comments right.

// scenesDir is where they are.
func scenesDir() string { return filepath.Join(config.ConfigDir(), "scenes") }

// listScenes is beam scenes: what's in the folder (not its hidden files), a line each, as ls
// lists it, then a word on stderr for each scene that has a command's name. It needs no TV.
func (b *beam) listScenes() int {
	entries, err := os.ReadDir(scenesDir())
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	var names []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintln(b.stdout, n)
	}
	if err != nil {
		return b.die(fmt.Sprintf("can't list %s: %v", scenesDir(), errors.Unwrap(err)))
	}
	for _, n := range names {
		if isScene(n) {
			b.sceneClash(n)
		}
	}
	return 0
}

// sceneClash says, on stderr, how to rename a scene that has a command's name.
func (b *beam) sceneClash(name string) {
	path := filepath.Join(scenesDir(), name)
	mv := fmt.Sprintf("rename it: mv %s %s", bashQuote(path), bashQuote(path+"-scene"))
	switch {
	case name == "youtube": // beam youtube alone still runs it
		fmt.Fprintf(b.stderr, "beam: the scene 'youtube' has the name of a beam command: 'beam youtube' with nothing after it "+
			"still runs it, but beam web and the MCP server hide it; %s\n", mv)
	case isBashCommand(name):
		fmt.Fprintf(b.stderr, "beam: the scene '%s' has the name of a beam command: 'beam %s' runs the command instead "+
			"(the bar's and the Mac app's scene buttons too), and beam web and the MCP server hide it; %s\n", name, name, mv)
	}
}

// sceneOrUnknown is beam <word> for a word that isn't a command (or beam youtube alone, with a
// scene of that name): the scene, or the bash beam's word for neither. tv is the TV the scene's
// lines are for, worked out before its first line as the bash beam does.
func (b *beam) sceneOrUnknown(ctx context.Context, name string, tv *config.Dict) int {
	if !isScene(name) {
		return b.die(fmt.Sprintf("unknown command or scene '%s' (beam --help, beam scenes)", name))
	}
	if i := slices.Index(b.scenes, name); i >= 0 {
		return b.die(goesRound(b.scenes[i:]))
	}
	if len(b.scenes) >= maxSceneDepth {
		return b.die(fmt.Sprintf("scenes run inside scenes more than %d deep, at the scene '%s'", maxSceneDepth, name))
	}
	if name == "youtube" {
		b.sceneClash(name)
	}
	text, err := os.ReadFile(filepath.Join(scenesDir(), name))
	if err != nil {
		return b.die(fmt.Sprintf("can't read the scene '%s': %v", name, errors.Unwrap(err)))
	}
	lines := strings.Split(string(text), "\n")
	if lines[len(lines)-1] == "" { // the newline that ends the last line; one without is a line too
		lines = lines[:len(lines)-1]
	}
	n := 0
	for _, line := range lines {
		shown, words, ok, err := sceneWords(line)
		if !ok {
			continue
		}
		n++
		fmt.Fprintf(b.stdout, "> beam %s\n", shown)
		if err != nil {
			return b.die(fmt.Sprintf("%v, in the scene '%s'", err, name))
		}
		own := ownRun(words[0])
		// What isn't a command or a scene, the bash beam's main said, as here; a TV's name first
		// is for beam's command line, not a scene's
		if !own && !isBashCommand(words[0]) && !isScene(words[0]) {
			return b.die(fmt.Sprintf("unknown command or scene '%s' (beam --help, beam scenes)", words[0]))
		}
		if code := b.sceneLine(name, words, own, tv); code != 0 {
			if b.endBy == 0 {
				verb, _ := beamlog.Name(pastOptions(words), isScene)
				b.logErr = fmt.Sprintf("its line %d (beam %s) ended with exit %d", n, verb, code)
			}
			return code
		}
	}
	return 0
}

// maxSceneDepth is how many scenes may run one inside the other. Each is a beam that waits for
// its line, so a scene that ran itself would start them until the computer ran out.
const maxSceneDepth = 10

// goesRound says that these scenes, the first run again by the last, run each other.
func goesRound(scenes []string) string {
	if len(scenes) == 1 {
		return fmt.Sprintf("the scene '%s' runs itself", scenes[0])
	}
	quoted := make([]string, len(scenes))
	for i, s := range scenes {
		quoted[i] = "'" + s + "'"
	}
	return fmt.Sprintf("the scenes %s and %s run each other", strings.Join(quoted[:len(quoted)-1], ", "), quoted[len(quoted)-1])
}

// ownRun says whether a scene's line, by its first word, is for another TV or speaker: its
// own run of beam, with its options. The other lines are the scene's TV's and speaker's.
func ownRun(word string) bool {
	switch word {
	case "-t", "--tv", "-s", "--speaker", "--sonos":
		return true
	}
	return strings.HasPrefix(word, "--tv=") || strings.HasPrefix(word, "--speaker=") || strings.HasPrefix(word, "--sonos=")
}

// pastOptions is a line's words past its -t and -s.
func pastOptions(words []string) []string {
	for len(words) > 0 && ownRun(words[0]) {
		if strings.Contains(words[0], "=") || len(words) < 2 {
			words = words[1:]
		} else {
			words = words[2:]
		}
	}
	return words
}

// sceneLine runs a scene's line, as a run of beam of its own, and returns its exit code. The
// bash beam ran the lines for the scene's TV in itself, and the others as their own runs: here
// each is its own, and those for the scene's TV are told it (BEAM_TV), and which TV the scene
// was told (BEAM_SCENE_TV: none for the current one), as the bash beam's own lines saw them
// (beam devmode renew renews every LG TV's session when none was named).
func (b *beam) sceneLine(scene string, words []string, own bool, tv *config.Dict) int {
	exe, err := os.Executable()
	if err != nil {
		return b.die(fmt.Sprintf("can't run beam for the scene's line: %v", err))
	}
	cmd := exec.Command(exe, append([]string{"beam"}, words...)...)
	drop := []string{"BEAM_SCRIPT", "BEAM_STARTED_AS", "BEAM_CORE_DECLINED", "BEAM_LOG_START", "BEAM_LOG_CMD",
		"BEAM_LOG_QUIET", "BEAM_SCENE_TV", "BEAM_TV", "BEAM_SCENES"}
	if b.wantSp != "" {
		drop = append(drop, "BEAM_SPEAKER", "BEAM_SONOS")
	}
	for _, kv := range b.env {
		k, _, _ := strings.Cut(kv, "=")
		if !contains(drop, k) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if script := b.bashBeam(); script != "" {
		cmd.Env = append(cmd.Env, "BEAM_SCRIPT="+script)
	}
	if b.startedAs != "" {
		cmd.Env = append(cmd.Env, "BEAM_STARTED_AS="+b.startedAs)
	}
	if tv != nil {
		cmd.Env = append(cmd.Env, "BEAM_TV="+tv.Value("name"))
	}
	if b.wantSp != "" {
		cmd.Env = append(cmd.Env, "BEAM_SPEAKER="+b.wantSp, "BEAM_SONOS="+b.wantSp)
	}
	if !own {
		cmd.Env = append(cmd.Env, "BEAM_SCENE_TV="+b.wantTV)
	}
	cmd.Env = append(cmd.Env, "BEAM_SCENES="+strings.Join(append(slices.Clone(b.scenes), scene), "\n"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, b.stdout, b.stderr
	if ll, ok := b.stderr.(*beamlog.LastLine); ok { // its own stderr, a terminal's, not a pipe
		cmd.Stderr = ll.W
	}
	sig, started, err := runStoppable(cmd)
	if sig != 0 {
		return b.stoppedBy(sig)
	}
	if !started {
		return b.die(fmt.Sprintf("can't run beam for the scene's line: %v", err))
	}
	return codeOf(err)
}

// codeOf is the exit code of a program that ran, as a shell has it: 128 and the signal's
// number for one a signal ended.
func codeOf(err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		if st, ok := exit.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal())
		}
		return exit.ExitCode()
	}
	return 1 // beam's own output went away
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// sceneWords reads a scene's line as the bash beam's scene_words: ok is false for a comment
// or a blank line. A comment starts the line or follows a space (a # inside a word, a URL's,
// stays), even inside quotes (#260). With a quote in what's left, its words are as Python's
// shlex.split has them; without, split at spaces and tabs (read -ra). shown is the line as
// it's said, its comment cut off.
func sceneWords(line string) (shown string, words []string, ok bool, err error) {
	if strings.HasPrefix(line, "#") {
		return "", nil, false, nil
	}
	for i := 0; i+1 < len(line); i++ {
		if isSpace(line[i]) && line[i+1] == '#' {
			line = line[:i]
			break
		}
	}
	if strings.TrimFunc(line, func(r rune) bool { return r < 0x80 && isSpace(byte(r)) }) == "" {
		return "", nil, false, nil
	}
	if strings.ContainsAny(line, `'"`) {
		words, err = shlexSplit(line)
		return line, words, true, err
	}
	return line, strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }), true, nil
}

// isSpace is [[:space:]] in the C locale.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// shlexSplit is Python's shlex.split(s): POSIX rules, split at whitespace only, no comments.
func shlexSplit(s string) ([]string, error) {
	const whitespace = " \t\r\n"
	var words []string
	var token strings.Builder
	inWord, quoted := false, false // a word has begun (quotes alone make an empty one)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case strings.IndexByte(whitespace, c) >= 0:
			if inWord || quoted {
				words = append(words, token.String())
				token.Reset()
				inWord, quoted = false, false
			}
		case c == '\\':
			if i+1 >= len(s) {
				return nil, errors.New("No escaped character")
			}
			i++
			token.WriteByte(s[i])
			inWord = true
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, errors.New("No closing quotation")
			}
			token.WriteString(s[i+1 : i+1+end])
			i += end + 1
			quoted = true
		case c == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 >= len(s) {
					return nil, errors.New("No escaped character")
				}
				if s[i] == '\\' && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				}
				token.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, errors.New("No closing quotation")
			}
			quoted = true
		default:
			token.WriteByte(c)
			inWord = true
		}
	}
	if inWord || quoted {
		words = append(words, token.String())
	}
	return words, nil
}

// bashQuote is bash's printf %q, for a path to paste into a shell.
func bashQuote(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return ansiQuote(s)
		}
	}
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if strings.IndexByte(" '\"\\|&;()<>!{}*[?]^$`,", c) >= 0 || i == 0 && (c == '~' || c == '#') {
			out.WriteByte('\\')
		}
		out.WriteByte(c)
	}
	return out.String()
}

// ansiQuote is $'...', for a string with control characters.
func ansiQuote(s string) string {
	var out strings.Builder
	out.WriteString("$'")
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\t':
			out.WriteString(`\t`)
		case c == '\n':
			out.WriteString(`\n`)
		case c == '\r':
			out.WriteString(`\r`)
		case c == '\'' || c == '\\':
			out.WriteByte('\\')
			out.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&out, `\%03o`, c)
		default:
			out.WriteByte(c)
		}
	}
	out.WriteByte('\'')
	return out.String()
}
