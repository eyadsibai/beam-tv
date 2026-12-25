//go:build linux || darwin

package demo

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

const maxPrompt = 8192

var errDemoMedia = errors.New("The demo can cast only sample.mp4. To cast your own files, run rimokon setup.")

var errCommand = errors.New("command is unavailable in the demo. Type help to see what works.")

// parseLine accepts literal words with quotes and escapes. There is no shell
// evaluation, expansion, environment assignment, or redirection.
func parseLine(line string) ([]string, error) {
	if len(line) > maxPrompt {
		return nil, errCommand
	}
	var words []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	flush := func() {
		if started {
			words = append(words, word.String())
			word.Reset()
			started = false
		}
	}
	for _, r := range line {
		if unicode.IsControl(r) && r != '\t' {
			return nil, errCommand
		}
		if escaped {
			word.WriteRune(r)
			escaped = false
			continue
		}
		if quote != 0 {
			switch {
			case r == quote:
				quote = 0
			case r == '\\' && quote == '"':
				escaped = true
			default:
				word.WriteRune(r)
			}
			continue
		}
		switch r {
		case ' ', '\t':
			flush()
		case '\'', '"':
			started, quote = true, r
		case '\\':
			started, escaped = true, true
		case '|', ';', '<', '>', '&', '$', '`', '=':
			// A pasted link often has an unquoted query. Reject it here
			// with the same guidance as a quoted link, before dispatch.
			if len(words) > 0 && (words[0] == "cast" || words[0] == "rimokon" && len(words) > 1 && words[1] == "cast") {
				return nil, errDemoMedia
			}
			return nil, errCommand
		default:
			started = true
			word.WriteRune(r)
		}
	}
	if escaped || quote != 0 {
		return nil, errCommand
	}
	flush()
	return words, nil
}

// action is an authorized request. The executor must resolve the bundled sample in the
// private media input before running Args. The terminal is handled by
// the supervisor; neither is sent to an ordinary desktop launcher.
type action struct {
	Tool     string
	Args     []string
	Input    string
	Sample   bool
	Terminal bool
}

func cleanText(s string, max int) bool {
	return s != "" && len([]rune(s)) <= max && !strings.ContainsFunc(s, unicode.IsControl)
}

func number(s string, lo, hi int) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= lo && n <= hi
}

func jsonOption(args []string) bool { return len(args) == 0 || slices.Equal(args, []string{"--json"}) }

func volumeArgs(args []string) bool {
	return len(args) == 0 || len(args) == 1 && (args[0] == "up" || args[0] == "down" || number(args[0], 0, 100))
}

func namedArg(args []string) bool {
	return len(args) == 1 && cleanText(args[0], 128) && !strings.HasPrefix(args[0], "-")
}

func keys(args []string) bool {
	if len(args) == 0 || len(args) > 12 {
		return false
	}
	for _, key := range args {
		if !slices.Contains([]string{"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "OK", "BACK", "HOME", "MENU", "INFO", "VOLUMEUP", "VOLUMEDOWN", "MUTE", "PLAY", "PAUSE", "STOP", "FASTFORWARD", "REWIND"}, strings.ToUpper(key)) {
			return false
		}
	}
	return true
}

// authorize is the shared executor boundary. A caller cannot introduce a TV
// selector, external tool, network address, or additional option by bypassing
// the terminal prompt: web clients submit the same argument vectors.
func authorize(words []string, input string) (action, error) {
	if len(words) < 2 || len(words) > 32 {
		return action{}, errCommand
	}
	tool, args := words[0], words[1:]
	if tool == "cast" {
		return authorizeCast(tool, args, input)
	}
	if tool != "rimokon" {
		return action{}, errCommand
	}
	// Clients may pin an exact demo device by name. The TV is already the
	// only default; an explicit speaker selector must retain speaker mode.
	speakerSelected := false
	for len(args) >= 2 && (args[0] == "-t" || args[0] == "-s") {
		name := strings.TrimPrefix(args[1], "=")
		if args[0] == "-t" && name != "demo_tv" || args[0] == "-s" && name != "demo_speaker" {
			return action{}, errCommand
		}
		if args[0] == "-s" {
			speakerSelected = true
		}
		args = args[2:]
	}
	if len(args) == 0 {
		return action{}, errCommand
	}
	switch args[0] {
	case "cast":
		if speakerSelected {
			return action{}, errCommand
		}
		return authorizeCast(tool, args[1:], input)
	case "remote":
		if speakerSelected {
			return action{}, errCommand
		}
		if input == "" && len(args) == 1 {
			return action{Tool: tool, Args: []string{"remote"}, Terminal: true}, nil
		}
	}
	prefix := []string{}
	if speakerSelected {
		prefix = append(prefix, "-s", "=demo_speaker")
	}
	tvPrefix := args[0] == "tv"
	if tvPrefix {
		prefix = append(prefix, "tv")
		args = args[1:]
	}
	if len(args) == 0 {
		return action{}, errCommand
	}
	cmd, rest := args[0], args[1:]
	if cmd == "type" {
		return authorizeType(prefix, rest, input)
	}
	// Only a local SSAP command to the simulated LG can receive a query.
	// A search without --on-tv would ask an online service for results.
	if !speakerSelected && !tvPrefix && slices.Equal(args, []string{"youtube", "search", "--on-tv", "--stdin"}) &&
		cleanText(input, 120) && !youtube.IsLink(input) {
		return action{Tool: tool, Args: args, Input: input}, nil
	}
	if input != "" {
		return action{}, errCommand
	}
	allowed := false
	switch cmd {
	case "status":
		allowed = jsonOption(rest) || slices.Equal(rest, []string{"--json", "--remote-controls"})
	case "apps":
		allowed = jsonOption(rest)
	case "input":
		allowed = len(rest) == 0 || namedArg(rest) || slices.Equal(rest, []string{"--json"}) ||
			len(rest) == 2 && rest[0] == "--exact" && slices.Contains([]string{"HDMI_1", "HDMI_2", "HDMI_3", "HDMI_4"}, rest[1])
	case "tvs", "speakers", "videos":
		allowed = !tvPrefix && jsonOption(rest)
	case "vol", "volume":
		allowed = volumeArgs(rest)
	case "mute", "unmute", "play", "pause", "stop", "ff", "rew", "playing":
		allowed = len(rest) == 0
	case "key":
		allowed = keys(rest)
	case "app", "close":
		allowed = len(rest) == 0 || namedArg(rest)
	case "sonos":
		allowed = !tvPrefix && speakerArgs(rest)
	}
	if !allowed {
		return action{}, errCommand
	}
	return action{Tool: tool, Args: append(prefix, args...)}, nil
}

func speakerArgs(args []string) bool {
	if len(args) == 0 {
		return false
	}
	rest := args[1:]
	switch args[0] {
	case "volume":
		return len(rest) == 0 || len(rest) == 1 && number(rest[0], 0, 100)
	case "relative_volume":
		return len(rest) == 1 && number(rest[0], -100, 100)
	case "mute":
		return len(rest) == 0 || len(rest) == 1 && (rest[0] == "on" || rest[0] == "off")
	case "state", "playback", "play", "pause", "stop", "track":
		return len(rest) == 0
	default:
		return false
	}
}

func authorizeType(prefix, args []string, input string) (action, error) {
	result := action{Tool: "rimokon", Args: append(prefix, "type")}
	if input == "" && namedArg(args) {
		input = args[0]
		args = []string{"--stdin"}
	}
	if !cleanText(input, 300) || !slices.Equal(args, []string{"--stdin"}) && !slices.Equal(args, []string{"--enter", "--stdin"}) {
		return action{}, errCommand
	}
	result.Args = append(result.Args, args...)
	result.Input = input
	return result, nil
}

var seekPattern = regexp.MustCompile(`^[+-]?[0-9]{1,6}(:[0-9]{1,2}){0,2}$`)

func authorizeCast(tool string, args []string, input string) (action, error) {
	if len(args) == 0 {
		return action{}, errCommand
	}
	result := action{Tool: tool}
	if tool == "rimokon" {
		result.Args = []string{"cast"}
	}
	cmd, rest := args[0], args[1:]
	allowed := false
	switch cmd {
	case "status", "videos":
		allowed = jsonOption(rest)
	case "pause", "resume", "toggle", "next", "prev", "restart", "stop", "clear", "watch":
		allowed = len(rest) == 0
	case "jump", "remove":
		allowed = len(rest) == 1 && number(rest[0], 0, 1000)
	case "move":
		allowed = len(rest) == 2 && number(rest[0], 0, 1000) && number(rest[1], 0, 1000)
	case "seek":
		allowed = len(rest) == 1 && seekPattern.MatchString(rest[0])
	default:
		// A bare file name is play, but no other unrecognized verb or flag
		// can be interpreted as a URL, selector, program or library request.
		if cmd != "play" && cmd != "add" {
			cmd, rest = "play", args
		}
		if len(rest) != 1 || rest[0] != "sample.mp4" || input != "" {
			return action{}, errDemoMedia
		}
		result.Args = append(result.Args, cmd, "--stdin")
		result.Sample = true
		return result, nil
	}
	if !allowed || input != "" {
		return action{}, errCommand
	}
	result.Args = append(result.Args, args...)
	return result, nil
}
