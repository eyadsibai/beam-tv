package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// What the page and the extension may have Beam do. Each action takes the request's JSON, checks
// all of it, and runs one command made here: what's private (a link, a search, typed text) goes on
// the command's stdin, never in its line, which any program on this computer can read.

// badRequest is a request that's refused, with the reason to show.
type badRequest string

func (e badRequest) Error() string { return string(e) }

// answer is how an action went: data for the page, or why it failed.
type answer struct {
	ok   bool
	msg  string
	data any
}

var actions = map[string]func(*Beam, object) (answer, error){
	"inputs": (*Beam).inputs,
	"status": func(b *Beam, _ object) (answer, error) { return answer{ok: true, data: b.status()}, nil },
	"power":  (*Beam).power, "sleep": (*Beam).sleep, "key": (*Beam).key, "media": (*Beam).media,
	"volume": (*Beam).volume, "app": (*Beam).app, "show": (*Beam).show, "scene": (*Beam).scene, "use": (*Beam).use,
	"type": (*Beam).typeText, "search": (*Beam).search, "tvsearch": (*Beam).tvSearch,
	"youtube": (*Beam).youtube, "link": (*Beam).link, "cast": (*Beam).cast, "move": (*Beam).move,
	"present": (*Beam).present,
}

// routes are the paths there are, the only ones Beam's log names.
var routes = func() map[string]bool {
	r := map[string]bool{"/": true, "/send": true, "/cast": true, "/tvs": true, "/icon.svg": true,
		"/manifest.webmanifest": true, "/api/log": true,
		"/fonts/latin-500": true, "/fonts/latin-800": true, "/fonts/arabic": true}
	for name := range actions {
		r["/api/"+name] = true
	}
	for _, path := range []string{"/guest", "/guest/owner"} {
		r[path] = true
	}
	for name := range guestCan {
		r["/guest/api/"+name] = true
	}
	return r
}()

var (
	keys = map[string]string{"up": "UP", "down": "DOWN", "left": "LEFT", "right": "RIGHT", "ok": "ENTER",
		"back": "BACK", "home": "HOME", "menu": "MENU", "info": "INFO"}
	mediaCmds = []string{"play", "pause", "stop", "ff", "rew"}
	castCmds  = []string{"pause", "resume", "toggle", "next", "prev", "stop", "resync"}

	nameRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	youtubeLink = regexp.MustCompile(`(?i)^https?://([\w-]+\.)*(youtube\.com|youtu\.be)/`)
)

const (
	linkMax  = 2000
	timesMax = 50        // presses of a volume key at once
	startMax = 24 * 3600 // seconds: a start past a day is a mistake, not a video

	youtubeTimeout = 180 * time.Second // an off TV wakes (60 s), then the app is waited for (90 s)
	castTimeout    = 60 * time.Second
	moveTimeout    = 240 * time.Second // YouTube opens there, then it's waited for until it plays
)

// ran is the answer of a command that has nothing to show when it worked.
func ran(ok bool, msg string) (answer, error) { return answer{ok: ok, msg: msg}, nil }

// word is a text field of the request, or "" when it's anything else.
func word(body object, name string) string {
	s, _ := body[name].(string)
	return s
}

// line is text to type or search for: one line, with no control characters.
func line(v any, limit int) (string, error) {
	s, _ := v.(string)
	if py.Strip(s) == "" || len([]rune(s)) > limit {
		return "", badRequest(fmt.Sprintf("text must be 1 to %d characters", limit))
	}
	if textfmt.HasControls(s) {
		return "", badRequest("text can't contain control characters")
	}
	return s, nil
}

// everywhere says whether a request asks for every TV at once ("all": true, never with "tv").
func (b *Beam) everywhere(body object) (bool, error) {
	v, given := body["all"]
	all, ok := v.(bool)
	switch {
	case given && !ok:
		return false, badRequest("all must be true or false")
	case all && body["tv"] != nil && body["tv"] != "":
		return false, badRequest("all or tv, not both")
	}
	return all, nil
}

// pinned is what's said to a request for another TV than the one beam web is for.
func (b *Beam) pinned() error {
	return badRequest("this rimokon web is pinned to " + b.TV + " (rimokon -t)")
}

func (b *Beam) power(body object) (answer, error) {
	on, ok := body["on"].(bool)
	if !ok {
		return answer{}, badRequest("power needs on: true or false")
	}
	defer b.beginChange()()
	how := "off"
	if on {
		how = "on"
	}
	return ran(b.beam(60*time.Second, "", "tv", how))
}

// sleep cancels the sleep timer, which the page shows.
func (b *Beam) sleep(body object) (answer, error) {
	if body["cancel"] != true {
		return answer{}, badRequest("sleep takes cancel: true")
	}
	b.forgetStatus()
	return ran(b.beam(usual, "", "tv", "off", "--cancel"))
}

func (b *Beam) key(body object) (answer, error) {
	key := keys[word(body, "key")]
	if key == "" {
		return answer{}, badRequest("unknown key")
	}
	return b.inTurn(&b.keys, body, false, func(t turn) answer {
		if key == "HOME" || key == "BACK" || key == "MENU" || key == "ENTER" {
			defer b.beginChange()()
		}
		how, why := b.sendPipe("key "+key, t)
		if how == noPipe {
			return b.pressCommand(t, 1, "tv", "key", key)
		}
		return answer{ok: how == sent, msg: why}
	})
}

func (b *Beam) media(body object) (answer, error) {
	cmd := word(body, "cmd")
	if !slices.Contains(mediaCmds, cmd) {
		return answer{}, badRequest("unknown media command")
	}
	return b.inTurn(&b.keys, body, false, func(t turn) answer {
		if _, stamped := body["source"]; stamped {
			s, err := b.destination(body, remotecontrol.Action(cmd))
			if err != nil || s.Route != "speaker" || cmd != "play" && cmd != "pause" {
				return answer{msg: "the speaker controls changed; try again"}
			}
			defer b.forgetStatus()
			return b.pressCommand(t, 1, "-s", "="+s.Target, "sonos", cmd)
		}
		return b.pressCommand(t, 1, "tv", cmd)
	})
}

func (b *Beam) volume(body object) (answer, error) {
	var args []string
	times := 1
	if mute, given := body["mute"]; given {
		switch mute {
		case true:
			args = []string{"mute"}
		case false:
			args = []string{"unmute"}
		default:
			return answer{}, badRequest("mute must be true or false")
		}
	} else if step := word(body, "step"); step == "up" || step == "down" {
		args = []string{"vol", step}
		if n, given := body["times"]; given { // the page waited with several presses
			n, _ := n.(json.Number)
			var err error
			if times, err = strconv.Atoi(string(n)); err != nil || times < 1 || times > timesMax {
				return answer{}, badRequest(fmt.Sprintf("times must be 1 to %d", timesMax))
			}
		}
	} else {
		return answer{}, badRequest("volume needs step: up|down or mute: true|false")
	}
	return b.inTurn(&b.levels, body, false, func(t turn) answer {
		if _, stamped := body["source"]; stamped {
			action := remotecontrol.Action(args[0])
			if args[0] == "vol" {
				action = remotecontrol.Action("volume_" + args[1])
			}
			selected, err := b.destination(body, action)
			if err != nil || selected.Route != "speaker" {
				return answer{msg: "the speaker controls changed; try again"}
			}
			args = append([]string{"-s", "=" + selected.Target}, args...)
		}
		defer b.forgetStatus()
		return b.pressCommand(t, times, args...)
	})
}

// app opens one of the apps that the page has a button for.
func (b *Beam) app(body object) (answer, error) {
	id := word(body, "app")
	b.mu.Lock()
	known := slices.ContainsFunc(b.apps, func(a button) bool { return a.ID == id })
	b.mu.Unlock()
	if !known || id == "" {
		return answer{}, badRequest("unknown app")
	}
	defer b.beginChange()()
	return ran(b.beam(usual, "", "tv", "app", id))
}

// show accepts only a button the owner sees. Pin its room even if the
// current TV changes between checking status and starting the child.
func (b *Beam) show(body object) (answer, error) {
	name, id := word(body, "name"), word(body, "tv")
	// Use the buttons already sent to the phone. A status request here
	// can wait seconds for a slow TV. The CLI checks current settings again.
	b.mu.Lock()
	known := id == b.id && slices.ContainsFunc(b.shows, func(value any) bool {
		button, _ := value.(object)
		return word(button, "name") == name
	})
	b.mu.Unlock()
	if id == "" || !config.ShowName(name) || !known {
		return answer{}, badRequest("unknown show on this TV")
	}
	defer b.beginChange()()
	ok, msg := b.run(b.argv("="+id, "show", name), youtubeTimeout, "")
	if !ok {
		return ran(false, msg)
	}
	return answer{ok: true, data: msg}, nil
}

// scene runs a scene. One named like one of beam's commands can't: beam would run the command,
// which may be none of those the page may run.
func (b *Beam) scene(body object) (answer, error) {
	name := word(body, "name")
	if nameRe.MatchString(name) && !b.IsCommand(name) {
		if st, err := os.Stat(filepath.Join(b.Scenes, name)); err == nil && st.Mode().IsRegular() {
			defer b.beginChange()()
			return ran(b.beam(120*time.Second, "", name))
		}
	}
	return answer{}, badRequest("unknown scene")
}

func (b *Beam) use(body object) (answer, error) {
	if b.TV != "" {
		return answer{}, badRequest("this page is pinned to " + b.TV + " (rimokon -t)")
	}
	tv := word(body, "tv")
	if !b.isTV(tv) {
		return answer{}, badRequest("unknown TV")
	}
	defer b.beginChange()()
	b.forgetTV()
	return ran(b.beam(usual, "", "use", tv))
}

func (b *Beam) typeText(body object) (answer, error) {
	text, err := line(body["text"], 300)
	if err != nil {
		return answer{}, err
	}
	if youtube.IsLink(text) { // it would end up in the TV's search history: it plays instead
		return answer{}, badRequest("that's a link: play it with Play link")
	}
	enter := body["enter"] == true
	return b.inTurn(&b.keys, body, true, func(t turn) answer {
		// Through the pipe, text also reaches Plex's, Prime Video's and Shahid's letter grids
		how, why := b.sendPipe("text "+text, t)
		switch {
		case how == notSent:
			return answer{msg: why} // and no Enter after half of it
		case how == sent && !enter:
			return answer{ok: true}
		case how == sent:
			// The text is on the TV already: only the Enter is left, never the text again
			if how, _ = b.sendPipe("enter", t); how == noPipe {
				ok, _ := b.beam(usual, "", "tv", "key", "ENTER")
				if ok {
					how = sent
				}
			}
			if how != sent {
				return answer{msg: enterLost}
			}
			return answer{ok: true}
		}
		args := []string{"tv", "type", "--stdin"}
		if enter {
			args = []string{"tv", "type", "--enter", "--stdin"}
		}
		ok, msg := b.beam(usual, text, args...)
		return answer{ok: ok, msg: msg}
	})
}

// searchFor is a search's words; a link isn't words to search for: it plays, as Play link would,
// and played is how that went.
func (b *Beam) searchFor(body object) (q string, played *answer, err error) {
	q, err = line(body["q"], 120)
	if err == nil && youtube.IsLink(q) {
		a, err := b.link(object{"url": q})
		return "", &a, err
	}
	return q, nil, err
}

// search is a YouTube search, its videos shown on the page.
func (b *Beam) search(body object) (answer, error) {
	q, played, err := b.searchFor(body)
	if err != nil {
		return answer{}, err
	}
	if played != nil {
		if played.ok {
			played.data = []object{}
		}
		return *played, nil
	}
	ok, out := b.beam(40*time.Second, q, "tv", "ytsearch", "--stdin")
	if !ok {
		return answer{msg: out}, nil
	}
	results := []object{}
	for _, row := range py.SplitLines(out) {
		v, _ := parse([]byte(row))
		video, _ := v.(object)
		if id, _ := video["id"].(string); youtube.IsID(id) && len(results) < 12 {
			results = append(results, object{"id": id, "title": video["title"], "channel": video["channel"], "duration": video["duration"]})
		}
	}
	return answer{ok: true, data: results}, nil
}

// tvSearch is a search in the TV's own YouTube app, its results on the TV (for an LG: beam says
// so for the others).
func (b *Beam) tvSearch(body object) (answer, error) {
	q, played, err := b.searchFor(body)
	if err != nil {
		return answer{}, err
	}
	if played != nil {
		return *played, nil
	}
	defer b.beginChange()()
	ok, msg := b.beam(youtubeTimeout, q, "youtube", "search", "--on-tv", "--stdin")
	if !ok {
		return answer{msg: msg}, nil
	}
	// Its last line says how it went (the lg driver's ytShown, ytLeft, ytUnsure)
	said, how := msg[strings.LastIndexByte(msg, '\n')+1:], "shown"
	switch {
	case strings.Contains(said, "wasn't sent again"):
		how = "left"
	case strings.Contains(said, "didn't say what's on screen"):
		how = "unsure"
	}
	return answer{ok: true, data: object{"outcome": how}}, nil
}

func (b *Beam) youtube(body object) (answer, error) {
	id := word(body, "id")
	if !youtube.IsID(id) {
		return answer{}, badRequest("not a YouTube video id")
	}
	return ran(b.beam(youtubeTimeout, id, "tv", "youtube", "--stdin"))
}

// link plays a link. A YouTube video plays in the TV's YouTube app, as from the bar's remote; a TV
// that only takes casting (or has no network) gets it cast, as any other link. A YouTube link with
// no video (a playlist, a channel) says so on every TV, never quoting it.
func (b *Beam) link(body object) (answer, error) {
	url := py.Strip(word(body, "url"))
	if len([]rune(url)) > linkMax || !youtube.IsLink(url) {
		return answer{}, badRequest("not a web link")
	}
	video := youtube.LinkRe.MatchString(url)
	if video && youtube.VideoID(url) == "" {
		return answer{msg: youtube.NoVideo(url)}, nil
	}
	all, err := b.everywhere(body)
	if err != nil {
		return answer{}, err
	}
	if all { // on every TV at once: each one's own YouTube app, or a cast
		if b.TV != "" {
			return answer{}, b.pinned()
		}
		return ran(b.beam(youtubeTimeout, url, "cast", "--all", "--stdin"))
	}
	if video {
		if b.About(b.kindNow()).YouTube {
			// The whole link, so its start time (t=) comes along
			defer b.beginChange()()
			return ran(b.beam(youtubeTimeout, url, "tv", "youtube", "--stdin"))
		}
	}
	return ran(b.beam(castTimeout, url, "cast", "--stdin"))
}

func (b *Beam) cast(body object) (answer, error) {
	cmd := word(body, "cmd")
	if !slices.Contains(castCmds, cmd) {
		return answer{}, badRequest("unknown cast command")
	}
	defer b.beginChange()()
	return ran(b.run([]string{"cast", cmd}, usual, ""))
}

// move goes on with what's on one TV on another. The page names both: the current TV may have changed
// since it was shown.
func (b *Beam) move(body object) (answer, error) {
	from, to := word(body, "from"), word(body, "to")
	switch {
	case b.TV != "":
		return answer{}, b.pinned()
	case !b.isTV(from) || !b.isTV(to):
		return answer{}, badRequest("unknown TV")
	case from == to:
		return answer{}, badRequest("move needs two different TVs")
	}
	defer b.beginChange()()
	ok, msg := b.run([]string{b.Path(), "-t", "=" + from, "move", "=" + to}, moveTimeout, "")
	if !ok {
		return answer{msg: msg}, nil
	}
	return answer{ok: true, data: object{"said": msg[strings.LastIndexByte(msg, '\n')+1:]}}, nil
}

// present turns the page of what's presented from this computer, or ends it.
func (b *Beam) present(body object) (answer, error) {
	cmd := word(body, "cmd")
	if cmd != "next" && cmd != "prev" && cmd != "stop" {
		return answer{}, badRequest("unknown presentation command")
	}
	defer b.beginChange()()
	// It answers once the TVs show the page
	return ran(b.run([]string{b.Path(), "present", cmd}, castTimeout, ""))
}

// webLink is a link to send to the TV: http or https, with a host, in one piece.
func webLink(v any) (string, error) {
	url, _ := v.(string)
	if url == "" {
		return "", badRequest("url must be a web link")
	}
	if len([]rune(url)) > linkMax {
		return "", badRequest(fmt.Sprintf("the link is longer than %d characters", linkMax))
	}
	// Not even a Unicode line break: cast splits what comes on stdin into lines
	if strings.ContainsFunc(url, func(c rune) bool { return c == ' ' || !unicode.IsPrint(c) }) {
		return "", badRequest("the link can't contain spaces or control characters")
	}
	u, err := py.SplitURL(url)
	if err == nil {
		err = py.CheckNetloc(u.Netloc) // no look-alike slash in the host (x／y)
	}
	if scheme := strings.ToLower(u.Scheme); err != nil || scheme != "http" && scheme != "https" || u.Hostname() == "" {
		return "", badRequest("only http and https links can be sent to the TV")
	}
	return url, nil
}

// withStart is a YouTube link with t= set to start (seconds), where cast starts it.
func withStart(url string, start any) (string, error) {
	if start == nil {
		return url, nil
	}
	n, isNumber := start.(json.Number)
	secs, err := strconv.Atoi(string(n))
	if !isNumber || err != nil || secs < 0 || secs > startMax {
		return "", badRequest(fmt.Sprintf("start must be whole seconds, 0 to %d", startMax))
	}
	if !youtubeLink.MatchString(url) {
		return "", badRequest("start is only for YouTube links")
	}
	// Only t= and start= go; the rest of the link stays exactly as it came
	url, fragment, hasFragment := strings.Cut(url, "#")
	url, query, _ := strings.Cut(url, "?")
	var keep []string
	for _, part := range strings.Split(query, "&") {
		if name, _, _ := strings.Cut(part, "="); part != "" && name != "t" && name != "start" {
			keep = append(keep, part)
		}
	}
	if secs > 0 {
		keep = append(keep, fmt.Sprintf("t=%d", secs))
	}
	if len(keep) > 0 {
		url += "?" + strings.Join(keep, "&")
	}
	if hasFragment {
		url += "#" + fragment
	}
	return url, nil
}

// send is POST /cast: play a link now, or add it to the queue, on the TV asked for or the current
// one.
func (b *Beam) send(body object) (answer, error) {
	url, err := webLink(body["url"])
	if err == nil {
		url, err = withStart(url, body["start"])
	}
	if err != nil {
		return answer{}, err
	}
	mode, given := body["mode"]
	if !given {
		mode = "now"
	}
	if mode != "now" && mode != "queue" {
		return answer{}, badRequest("mode must be now or queue")
	}
	all, err := b.everywhere(body)
	if err != nil {
		return answer{}, err
	}
	if all {
		if mode != "now" {
			return answer{}, badRequest("a broadcast plays now; it has no queue")
		}
		if b.TV != "" {
			return answer{}, b.pinned()
		}
		defer b.beginChange()()
		ok, msg := b.beam(castTimeout, url, "cast", "play", "--all", "--stdin")
		return answer{ok, msg, object{"tv": nil, "all": true, "mode": mode}}, nil
	}
	tv, isText := body["tv"].(string)
	switch {
	case !isText && body["tv"] != nil:
		return answer{}, badRequest("tv must be the name of a TV")
	case tv != "" && b.TV != "" && tv != b.TV:
		return answer{}, b.pinned()
	case tv != "" && !b.isTV(tv):
		return answer{}, badRequest("unknown TV")
	case tv == "":
		tv = b.TV
	}
	defer b.beginChange()()
	how := "play"
	if mode == "queue" {
		how = "add"
	}
	data := object{"tv": nil, "mode": mode}
	if tv != "" {
		data["tv"] = tv
	}
	ok, msg := b.run(b.argv(tv, "cast", how, "--stdin"), castTimeout, url)
	return answer{ok, msg, data}, nil
}
