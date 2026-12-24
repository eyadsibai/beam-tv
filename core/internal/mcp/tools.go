package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/command"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

const maxOutput = 64 << 10 // characters of a command's output in an answer

type tool struct {
	name   string
	schema *py.Object
	limit  time.Duration
}

// limits are how long each tool's command may take.
var limits = map[string]time.Duration{"status": 30, "list_tvs": 15, "list_speakers": 15, "power_on": 60,
	"power_off": 60, "volume": 30, "open_app": 30, "press_key": 30, "type_text": 30, "alert": 60, "run_scene": 180, "cast": 90,
	"cast_control": 30, "youtube_search": 45, "youtube_play": 60}

var tools = func() map[string]*tool {
	list, err := py.Load(words.Tools)
	if err != nil {
		panic(err)
	}
	all := map[string]*tool{}
	for _, v := range list.([]any) {
		name := py.AsObject(v).Get("name").(string)
		all[name] = &tool{name, py.AsObject(py.AsObject(v).Get("inputSchema")), limits[name] * time.Second}
	}
	return all
}()

// ---------- the arguments ----------

// check holds value to a schema, of the few kinds that the tools use.
func check(value any, schema *py.Object, where string) error {
	limit := func(key string, none int) int {
		if n, ok := schema.Get(key).(py.Number); ok {
			return int(n.Float())
		}
		return none
	}
	switch schema.Get("type") {
	case "object":
		given := py.AsObject(value)
		if given == nil {
			return fmt.Errorf("%s must be an object", where)
		}
		props := py.AsObject(schema.Get("properties"))
		required, _ := schema.Get("required").([]any)
		for _, k := range required {
			if !given.Has(k.(string)) {
				return fmt.Errorf("%s is required", k)
			}
		}
		for _, k := range given.Keys {
			if !props.Has(k) {
				return fmt.Errorf("unknown argument %s", py.Repr(k))
			}
			if err := check(given.Get(k), py.AsObject(props.Get(k)), k); err != nil {
				return err
			}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s must be a string", where)
		}
		least, most := limit("minLength", 0), limit("maxLength", 1<<30)
		if n := utf8.RuneCountInString(s); n < least || n > most {
			return fmt.Errorf("%s must be %d to %d characters", where, least, most)
		}
		if p, ok := schema.Get("pattern").(string); ok && !regexp.MustCompile(p).MatchString(s) {
			return fmt.Errorf("%s isn't a valid value", where)
		}
	case "integer":
		n, ok := value.(py.Number)
		if !ok || n.IsFloat() {
			return fmt.Errorf("%s must be a whole number", where)
		}
		least, most := limit("minimum", 0), limit("maximum", 0)
		if f := n.Float(); f < float64(least) || f > float64(most) {
			return fmt.Errorf("%s must be %d to %d", where, least, most)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s must be true or false", where)
		}
	case "array":
		list, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", where)
		}
		least, most := limit("minItems", 0), limit("maxItems", 1<<30)
		if len(list) < least || len(list) > most {
			return fmt.Errorf("%s must have %d to %d items", where, least, most)
		}
		for _, v := range list {
			if err := check(v, py.AsObject(schema.Get("items")), where); err != nil {
				return err
			}
		}
	}
	if enum, ok := schema.Get("enum").([]any); ok && !slices.Contains(enum, value) {
		names := make([]string, len(enum))
		for i, v := range enum {
			names[i] = py.Str(v)
		}
		return fmt.Errorf("%s must be one of: %s", where, strings.Join(names, ", "))
	}
	return nil
}

func hasControls(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// plain is free text for beam: without control characters, and not what beam could take for an option.
func plain(s, what string) (string, error) {
	switch {
	case hasControls(s):
		return "", errors.New(what + " can't contain control characters")
	case strings.HasPrefix(py.Strip(s), "-"):
		return "", errors.New(what + " can't start with '-'")
	case py.Strip(s) == "":
		return "", errors.New(what + " is empty")
	}
	return s, nil
}

// videoExts is what cast plays: it serves the file over HTTP, so nothing else may go to it.
var videoExts = []string{".avi", ".flv", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".ts", ".webm", ".wmv"}

// castSource is what cast is given for source: a link, or the file itself, links and .. followed,
// so that what's checked here is what cast gets.
func castSource(source string) (string, error) {
	if strings.HasPrefix(source, "-") {
		return "", errors.New("source can't start with '-'")
	}
	if hasControls(source) {
		return "", errors.New("source can't contain control characters")
	}
	if isLink(source, "http://") || isLink(source, "https://") {
		return source, nil
	}
	path := py.ExpandUser(source)
	if !filepath.IsAbs(path) {
		return "", errors.New("source must be an absolute path to a file, or an http(s) link")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("no such file: " + source)
	}
	if hasControls(path) { // a link to such a name: cast reads one path a line
		return "", errors.New("source can't lead to a file name with control characters")
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", errors.New("no such file: " + source)
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("not a regular file: " + source)
	}
	if _, ext := py.Splitext(path); !slices.Contains(videoExts, strings.ToLower(ext)) {
		return "", fmt.Errorf("not a video file (%s): %s", strings.Join(videoExts, ", "), source)
	}
	return path, nil
}

// isLink says whether s starts with start, in any case, and goes on without a space.
func isLink(s, start string) bool {
	return len(s) > len(start) && strings.ToLower(s[:len(start)]) == start && !strings.ContainsFunc(s, py.IsSpace)
}

var (
	youtubeID   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	youtubeHost = regexp.MustCompile(`(?i)^https://([a-z]+\.)?(youtube\.com|youtu\.be)/`)
)

func youtubeVideo(v string) (string, error) {
	if youtubeID.MatchString(v) {
		if strings.HasPrefix(v, "-") { // which a TV's tool could take for an option
			return "https://www.youtube.com/watch?v=" + v, nil
		}
		return v, nil
	}
	if start := youtubeHost.FindString(v); start != "" && isLink(v, strings.ToLower(start)) {
		return v, nil
	}
	return "", errors.New("video must be an 11-character YouTube id or a https://youtube.com / youtu.be link")
}

// ---------- running beam ----------

// Beam is the beam that the tools run.
type Beam struct {
	Path        func() string     // the program, as it is now: an update may move it
	TV, Speaker string            // what it's pinned to: beam -t, -s
	Env         []string          // its environment
	IsCommand   func(string) bool // whether beam has a command of this name, which it runs over a scene called so
}

// answer runs beam for one of a call's questions: its exit code, what it printed and what went
// wrong; done is false when it was stopped or ran out of time.
func (b Beam) answer(ctx context.Context, limit time.Duration, args []string, input string) (r command.Result, done bool) {
	timed, stop := context.WithTimeout(ctx, limit)
	defer stop()
	path := b.Path()
	r, err := command.Run(timed, append([]string{path}, args...), b.Env, input)
	switch {
	case err == nil:
		return r, true
	case ctx.Err() != nil:
		return command.Result{Err: "cancelled"}, false
	case timed.Err() != nil:
		return command.Result{Err: fmt.Sprintf("no answer within %g s", limit.Seconds())}, false
	}
	return command.Result{Code: 127, Err: fmt.Sprintf("can't run %s: %s", path, command.Why(err))}, true
}

// do runs one of a tool's commands, on the TV tv or else the one beam mcp is pinned to. input (a
// link, a path, a search, text) goes on its stdin: any program here can read a command line.
func (b Beam) do(ctx context.Context, limit time.Duration, tv, input string, args ...string) outcome {
	what := "rimokon " + strings.Join(args[:min(2, len(args))], " ")
	var pin []string
	if tv == "" {
		tv = b.TV
	}
	if tv != "" {
		pin = append(pin, "-t", tv)
	}
	if b.Speaker != "" {
		pin = append(pin, "-s", b.Speaker)
	}
	r, done := b.answer(ctx, limit, append(pin, args...), input)
	out, errs := py.Strip(r.Out), py.Strip(r.Err)
	switch {
	case !done:
		return outcome{what + ": " + errs, true}
	case r.Code == 0 && out == "":
		return outcome{"done", false}
	case r.Code == 0:
		return outcome{clip(out), false}
	}
	lines := py.SplitLines(errs)
	why := strings.Join(lines[max(0, len(lines)-20):], "\n")
	if why == "" {
		why = tail(out, 2000)
	}
	if why == "" {
		why = fmt.Sprintf("exit status %d", r.Code)
	}
	return outcome{clip(what + " failed: " + why), true}
}

func clip(s string) string {
	if utf8.RuneCountInString(s) <= maxOutput {
		return s
	}
	return py.Head(s, maxOutput) + "\n[cut short]"
}

// tail is the last n characters of s.
func tail(s string, n int) string {
	r := []rune(s)
	return string(r[max(0, len(r)-n):])
}

// The lists that a call's TV and scene are checked against. They're asked for without the TV beam
// mcp is pinned to: should that one be gone, a call that names one that's there still works.

func (b Beam) tvs(ctx context.Context) (names []string, ok bool) {
	r, done := b.answer(ctx, 15*time.Second, []string{"tvs", "--json"}, "")
	if !done || r.Code != 0 {
		return nil, false
	}
	list, err := py.Load([]byte(r.Out))
	rows, isList := list.([]any)
	if err != nil || !isList {
		return nil, false
	}
	for _, v := range rows {
		row := py.AsObject(v)
		if row == nil {
			return nil, false
		}
		names = append(names, py.Str(row.Get("name")))
	}
	return names, true
}

func (b Beam) scenes(ctx context.Context) []string {
	if r, done := b.answer(ctx, 15*time.Second, []string{"scenes"}, ""); done && r.Code == 0 {
		return py.Fields(r.Out)
	}
	return nil
}

// list is names for a message, sorted, or none.
func list(names []string, none string) string {
	if len(names) == 0 {
		return none
	}
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return strings.Join(slices.Sorted(maps.Keys(set)), ", ")
}

// call runs a tool. An error is what's wrong with its arguments.
func (b Beam) call(ctx context.Context, t *tool, args *py.Object) (outcome, error) {
	if err := check(args, t.schema, "arguments"); err != nil {
		return outcome{}, err
	}
	str := func(name string) string { s, _ := args.Get(name).(string); return s }
	tv := str("tv")
	if tv != "" {
		known, ok := b.tvs(ctx)
		if !ok {
			return outcome{"couldn't list the TVs (rimokon tvs --json failed)", true}, nil
		}
		if !slices.Contains(known, tv) {
			return outcome{}, fmt.Errorf("no TV called %s; the TVs are: %s", py.Repr(tv), list(known, "none (run rimokon setup)"))
		}
	}
	run := func(args ...string) (outcome, error) { return b.do(ctx, t.limit, tv, "", args...), nil }
	// give runs a command with something private on its stdin
	give := func(input string, err error, args ...string) (outcome, error) {
		if err != nil {
			return outcome{}, err
		}
		return b.do(ctx, t.limit, tv, input+"\n", args...), nil
	}
	switch t.name {
	case "status":
		return run("status", "--json")
	case "list_tvs":
		return run("tvs", "--json")
	case "list_speakers":
		return run("speakers", "--json")
	case "power_off":
		return run("tv", "off")
	case "power_on":
		on, _ := run("tv", "on")
		if on.failed || args.Get("wait") != true {
			return on, nil
		}
		up := b.do(ctx, 50*time.Second, tv, "", "wait-tv", "40")
		return outcome{on.text + "\n" + up.text, up.failed}, nil
	case "volume":
		action, level := str("action"), args.Get("level")
		if (action == "set") != (level != nil) {
			return outcome{}, errors.New("level goes with action set, and only with it")
		}
		switch action {
		case "set":
			return run("vol", py.Str(level))
		case "up", "down":
			return run("vol", action)
		}
		return run(action)
	case "open_app":
		app, err := plain(str("app"), "app")
		if err != nil {
			return outcome{}, err
		}
		return run("tv", "app", app)
	case "press_key":
		words := []string{"tv", "key"}
		for _, k := range args.Get("keys").([]any) {
			words = append(words, k.(string))
		}
		return run(words...)
	case "type_text":
		text, err := plain(str("text"), "text")
		words := []string{"tv", "type"}
		if args.Get("enter") == true {
			words = append(words, "--enter")
		}
		return give(text, err, append(words, "--stdin")...)
	case "alert":
		msg := str("message")
		if strings.TrimSpace(msg) == "" {
			return outcome{}, errors.New("alert message is empty")
		}
		if !textfmt.IsNotificationLine(msg) {
			return outcome{}, errors.New("alert message can't contain control characters or bidi formatting")
		}
		words := []string{"alert", "--stdin"}
		if args.Has("seconds") {
			words = append(words, "--for", py.Str(args.Get("seconds"))+"s")
		}
		// Check the inventory above, then demand the same exact name
		// at dispatch time. A renamed TV must never match by prefix.
		tv = "=" + tv
		return give(msg, nil, words...)
	case "run_scene":
		// beam runs its own command over a scene of the same name: a scene called off mustn't
		// turn the TV off by a way that the app wouldn't ask about
		scene, scenes := str("name"), b.scenes(ctx)
		if b.IsCommand(scene) || !slices.Contains(scenes, scene) {
			return outcome{}, fmt.Errorf("no scene called %s; the scenes are: %s", py.Repr(scene), list(scenes, "none"))
		}
		return run(scene)
	case "cast":
		source, err := castSource(str("source"))
		return give(source, err, "cast", "--stdin")
	case "cast_control":
		if action := str("action"); action != "status" {
			return run("cast", action)
		}
		return run("cast", "status", "--json")
	case "youtube_search":
		query, err := plain(str("query"), "query")
		o, err := give(query, err, "tv", "ytsearch", "--stdin")
		if err != nil || o.failed {
			return o, err
		}
		most := 10
		if n, ok := args.Get("limit").(py.Number); ok {
			most, _ = strconv.Atoi(n.String())
		}
		return outcome{videos(o.text, most), false}, nil
	case "youtube_play":
		video, err := youtubeVideo(str("video"))
		return give(video, err, "tv", "youtube", "--stdin")
	}
	panic("no such tool")
}

// videos is a search's answer, a JSON line a video, as a JSON list of at most n.
func videos(lines string, n int) string {
	rows := []any{}
	for _, line := range py.SplitLines(lines) {
		v, err := py.Load([]byte(line))
		found := py.AsObject(v)
		if err != nil || found == nil || !youtubeID.MatchString(py.Str(found.Get("id"))) {
			continue
		}
		if len(rows) == n {
			break
		}
		row := py.NewObject()
		for _, k := range []string{"id", "title", "channel", "duration"} {
			row.Set(k, found.Get(k))
		}
		rows = append(rows, row)
	}
	return py.Dumps(rows, false)
}
