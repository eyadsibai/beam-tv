package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// Scenes: ~/.config/beam/scenes/<name>, a beam command a line, run by beam <name>, and listed by
// beam scenes, as the bash beam's (run_scene, scene_words, list_setup scenes), but for #260: a
// # in quotes is part of the word, and a mistake in any line stops the scene before its first.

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
		fmt.Fprintf(b.stderr, "%s: the scene 'youtube' has the name of a rimokon command: 'rimokon youtube' with nothing after it "+
			"still runs it, but rimokon web and the MCP server hide it; %s\n", naming.Command(), mv)
	case isCommand(name):
		fmt.Fprintf(b.stderr, "%s: the scene '%s' has the name of a rimokon command: 'rimokon %s' runs the command instead "+
			"(the bar's and the Mac app's scene buttons too), and rimokon web and the MCP server hide it; %s\n", naming.Command(), name, name, mv)
	}
}

// sceneOrUnknown is beam <word> for a word that isn't a command (or beam youtube alone, with a
// scene of that name): the scene, or the bash beam's word for neither. tv is the TV the scene's
// lines are for, worked out before its first line as the bash beam does.
func (b *beam) sceneOrUnknown(ctx context.Context, name string, tv *config.Dict) int {
	if !isScene(name) {
		return b.die(fmt.Sprintf("unknown command or scene '%s' (rimokon --help, rimokon scenes)", name))
	}
	if i := slices.Index(b.scenes, name); i >= 0 {
		return b.die(goesRound(b.scenes[i:]))
	}
	if len(b.scenes) >= maxSceneDepth {
		return b.die(tooDeep(name).Error())
	}
	if name == "youtube" {
		b.sceneClash(name)
	}
	lines, err := b.readScene(name)
	if err != nil {
		code := b.die(err.Error())
		var mistake sceneError
		if errors.As(err, &mistake) { // the log has no paths: which scene's line, by name
			b.logErr = fmt.Sprintf("line %d of the scene '%s': %v; nothing in the scene ran", mistake.line, mistake.scene, mistake.err)
		}
		return code
	}
	for _, l := range lines {
		fmt.Fprintf(b.stdout, "> %s %s\n", naming.Command(), l.shown) // stdout: a script that runs beam reads what it always did
		if code := b.sceneLine(name, l.words, ownRun(l.words[0]), tv); code != 0 {
			if b.endBy == 0 {
				verb, _ := rimokonlog.Name(pastOptions(l.words), isScene)
				b.logErr = fmt.Sprintf("its line %d (rimokon %s) ended with exit %d", l.n, verb, code)
			}
			return code
		}
	}
	return 0
}

// maxSceneDepth is how many scenes may run one inside the other. Each is a beam that waits for
// its line, so a scene that ran itself would start them until the computer ran out.
const maxSceneDepth = 10

// tooDeep says that the scene would run inside more than maxSceneDepth others.
func tooDeep(scene string) error {
	return fmt.Errorf("scenes run inside scenes more than %d deep, at the scene '%s'", maxSceneDepth, scene)
}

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

// sceneLine is a line of a scene that runs: its number in the file, how it's said, its words.
type sceneLine struct {
	n     int
	shown string
	words []string
}

// sceneError is a mistake in a scene's line, found before anything in the scene ran.
type sceneError struct {
	scene, path string
	line        int
	err         error
}

func (e sceneError) Error() string {
	return fmt.Sprintf("%s:%d: %v; nothing in the scene ran", e.path, e.line, e.err)
}

// readScene reads the scene name, and the scenes it runs, and says the first mistake in them
// (with its file and line), so that a scene with one runs nothing (#260): a scene that runs
// itself, or scenes that run each other, are one. Its lines are name's.
func (b *beam) readScene(name string) ([]sceneLine, error) {
	// how deep each scene was read: one a scene's lines run again is read again only deeper,
	// where its own scenes may go past maxSceneDepth (read each time, ten lines that each run
	// a scene of ten such lines would be read ten to the power of its depth times)
	seen := map[string]int{}
	var in []string // the scenes being read, the outermost first
	var read func(name string) ([]sceneLine, error)
	read = func(name string) ([]sceneLine, error) {
		in = append(in, name)
		seen[name] = len(b.scenes) + len(in)
		defer func() { in = in[:len(in)-1] }()
		path := filepath.Join(scenesDir(), name)
		text, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("can't read the scene '%s': %v", name, errors.Unwrap(err))
		}
		all := strings.Split(string(text), "\n")
		if all[len(all)-1] == "" { // the newline that ends the last line; one without is a line too
			all = all[:len(all)-1]
		}
		var lines []sceneLine
		for i, line := range all {
			shown, words, ok, err := sceneWords(line)
			if !ok {
				continue
			}
			if err == nil {
				err = b.sceneMistake(words)
			}
			inner := ""
			if w := b.sceneCommand(words); err == nil && runsScene(w) {
				inner = w[0]
				chain := append(slices.Clone(b.scenes), in...) // the scenes it runs in, then these
				if at := slices.Index(chain, inner); at >= 0 {
					err = errors.New(goesRound(chain[at:]))
				} else if len(chain) >= maxSceneDepth {
					err = tooDeep(inner)
				}
			}
			if err != nil {
				return nil, sceneError{name, path, i + 1, err}
			}
			lines = append(lines, sceneLine{i + 1, shown, words})
			if deep, ok := seen[inner]; inner != "" && (!ok || deep < len(b.scenes)+len(in)+1) {
				if _, err := read(inner); err != nil {
					return nil, err
				}
			}
		}
		return lines, nil
	}
	return read(name)
}

// runsScene says whether a line's command words (sceneCommand) run a scene: one that isn't a
// command's name, or youtube alone, a scene from before that was a command.
func runsScene(words []string) bool {
	return len(words) > 0 && isScene(words[0]) && (!isCommand(words[0]) || words[0] == "youtube" && len(words) == 1)
}

// sceneCommand is a line's words from its command on: past its -t and -s, and past a TV's name
// before the command on a line of its own run of beam (-t kitchen box inner: inner, for box).
func (b *beam) sceneCommand(words []string) []string {
	own := len(words) > 0 && ownRun(words[0])
	words = pastOptions(words)
	if own && len(words) > 1 && !isCommand(words[0]) && !isScene(words[0]) && b.settings != nil {
		if _, ok := config.TVNamed(words[0], b.settings); ok {
			return words[1:]
		}
	}
	return words
}

// sceneMistake says what's wrong with a scene's line before anything runs: an option with no
// name after it, or with one that isn't there, or a command that's neither a command nor a
// scene. A TV's name before the command is for beam's command line, and for a line's own run
// of beam (-t, -s), not a scene's.
func (b *beam) sceneMistake(words []string) error {
	for opts := words; len(opts) > 0 && ownRun(opts[0]); {
		opt, name := opts[0], ""
		if i := strings.IndexByte(opt, '='); i >= 0 {
			opt, name, opts = opt[:i], opt[i+1:], opts[1:]
		} else if len(opts) < 2 {
			what := "speaker"
			if opt == "-t" || opt == "--tv" {
				what = "TV"
			}
			return fmt.Errorf("%s needs a %s name", opt, what)
		} else {
			name, opts = opts[1], opts[2:]
		}
		if name == "" || b.settings == nil { // the default one
			continue
		}
		var err error
		if opt == "-t" || opt == "--tv" {
			_, err = config.ResolveTV(name, b.settings)
		} else {
			_, err = config.ResolveSpeaker(name, nil, b.settings, false)
		}
		if err != nil {
			return errors.New(strings.Trim(err.Error(), "'"))
		}
	}
	words = b.sceneCommand(words)
	// An unsigned boost must stop the scene before even its first action.
	if op, args := parse(words); op == opVol && len(args) == 1 && strings.HasSuffix(args[0], "dB") {
		_, err := parseDB(args[0])
		return err
	}
	if len(words) == 0 || isCommand(words[0]) || isScene(words[0]) {
		return nil
	}
	return fmt.Errorf("unknown command or scene '%s' (rimokon --help, rimokon scenes)", words[0])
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

// A scene's line may have a link with a token in it, or a text to type. Any program on the computer can read a
// command line, so the rimokon that runs the line has its words from its environment, which only the user's
// own programs can.
const (
	sceneLineArg  = "--scene-line"
	sceneWordsEnv = "BEAM_SCENE_WORDS" // JSON, each word in base64: a file's name can be any bytes
)

// ofScene is whether this program's words are a scene's line (SceneWords).
var ofScene bool

// SceneWords are the words this program runs: args, or those of a scene's line. The variable goes, so that
// nothing that's run from here has it.
func SceneWords(args []string) []string {
	private := os.Getenv(sceneWordsEnv)
	os.Unsetenv(sceneWordsEnv)
	var words [][]byte
	if len(args) != 1 || args[0] != sceneLineArg || json.Unmarshal([]byte(private), &words) != nil {
		return args
	}
	ofScene, args = true, nil
	for _, w := range words {
		args = append(args, string(w))
	}
	return args
}

// webAddress is what cast takes for a link.
var webAddress = regexp.MustCompile(`(?i)^https?://`)

// linksOnStdin is what cast play or add is run with in a scene: from the first link on, what's to play goes on
// its stdin, a line each. What's before it stays, so that the order does.
func linksOnStdin(args []string) (rest []string, input string) {
	var lines strings.Builder
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--stdin" || a == "--library":
			return args, ""
		case a == "--to" && i+1 < len(args):
			i++
			rest = append(rest, a, args[i])
		case strings.HasPrefix(a, "--") || lines.Len() == 0 && !webAddress.MatchString(a):
			rest = append(rest, a)
		default:
			lines.WriteString(a + "\n")
		}
	}
	if lines.Len() == 0 {
		return args, ""
	}
	return append(rest, "--stdin"), lines.String()
}

// sceneLine runs a scene's line, as a run of beam of its own, and returns its exit code. The
// bash beam ran the lines for the scene's TV in itself, and the others as their own runs: here
// each is its own, and those for the scene's TV are told it (BEAM_TV), and which TV the scene
// was told (BEAM_SCENE_TV: none for the current one), as the bash beam's own lines saw them
// (beam devmode renew renews every LG TV's session when none was named).
func (b *beam) sceneLine(scene string, words []string, own bool, tv *config.Dict) int {
	exe := b.beamNow()
	if exe == "" {
		return b.die("can't run rimokon for the scene's line: executable not found")
	}
	var bytes [][]byte
	for _, w := range words {
		bytes = append(bytes, []byte(w))
	}
	private, err := json.Marshal(bytes)
	if err != nil {
		return b.die(fmt.Sprintf("can't run rimokon for the scene's line: %v", err))
	}
	cmd := exec.Command(exe, sceneLineArg)
	drop := []string{"BEAM_SCENE_TV", "BEAM_TV", "BEAM_SCENES", sceneWordsEnv}
	if b.wantSp != "" {
		drop = append(drop, "BEAM_SPEAKER", "BEAM_SONOS")
	}
	for _, kv := range b.env {
		k, _, _ := strings.Cut(kv, "=")
		if !contains(drop, k) {
			cmd.Env = append(cmd.Env, kv)
		}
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
	cmd.Env = append(cmd.Env, sceneWordsEnv+"="+string(private), "BEAM_SCENES="+strings.Join(append(slices.Clone(b.scenes), scene), "\n"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, b.stdout, b.stderr
	if ll, ok := b.stderr.(*rimokonlog.LastLine); ok { // its own stderr, a terminal's, not a pipe
		cmd.Stderr = ll.W
	}
	sig, started, err := runStoppable(cmd)
	if sig != 0 {
		return b.stoppedBy(sig)
	}
	if !started {
		return b.die(fmt.Sprintf("can't run rimokon for the scene's line: %v", err))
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

// sceneWords reads a scene's line: ok is false for a comment or a blank line. A comment is
// a # that starts the line or follows a space, outside quotes: a # inside a word (a URL's) or
// inside quotes is the word's (#260). With a quote in what's left, its words are as a shell
// (and Python's shlex.split) has them; without, split at spaces and tabs, a \ as itself, as the
// bash beam's read -ra did. shown is the line as it's said, its comment cut off.
func sceneWords(full string) (shown string, words []string, ok bool, err error) {
	// Which reading it is, the command says, not its comment (a comment's quote is the
	// comment's): first the line as read -r has it, where an escaped space is a space and a #
	// after it starts a comment. With a quote in what's left, shlex reads it, and the # after
	// an escaped space is the word's, so the comment is found again that way
	line, shlexed := uncommented(full, false), false
	if strings.ContainsAny(line, `'"`) {
		line, shlexed = uncommented(full, true), true
	}
	if strings.TrimFunc(line, func(r rune) bool { return r < 0x80 && isSpace(byte(r)) }) == "" {
		return "", nil, false, nil
	}
	if shlexed {
		words, err = shlexSplit(line)
		return line, words, true, err
	}
	return line, strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }), true, nil
}

// uncommented is the line with its comment cut off: a # that starts it or follows a space,
// outside quotes, and with shlexed, not after a space a \ escapes.
func uncommented(line string, shlexed bool) string {
	quote := byte(0)
	escaped := -1 // where the last character a \ escaped is
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case quote == '"':
			if c == '\\' {
				i++
			} else if c == '"' {
				quote = 0
			}
		case c == '\\':
			i++
			escaped = i
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || isSpace(line[i-1]) && !(shlexed && escaped == i-1)):
			return line[:max(i-1, 0)]
		}
	}
	return line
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
				return nil, errors.New("a \\ at the end of the line")
			}
			i++
			token.WriteByte(s[i])
			inWord = true
		case c == '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, errors.New("a quote that isn't closed")
			}
			token.WriteString(s[i+1 : i+1+end])
			i += end + 1
			quoted = true
		case c == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 >= len(s) {
					return nil, errors.New("a \\ at the end of the line")
				}
				if s[i] == '\\' && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				}
				token.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, errors.New("a quote that isn't closed")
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
