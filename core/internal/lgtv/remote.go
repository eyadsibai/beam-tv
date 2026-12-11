package lgtv

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · i info · s settings
        + / - volume · m mute · space pause · p play · Tab typing · c mouse · q quit
        Typing: when the TV shows its system keyboard, typing goes to it; Esc or Tab
        returns to remote keys. (Plex/YouTube/Prime/Shahid grids take arrow keys only.)
        Mouse: arrows move the pointer (Shift = faster), Enter/space click,
        PgUp/PgDn scroll, Backspace back, Esc or c returns. Ctrl-C quits.`

var remoteKeys = map[string]string{"\x1b[A": "UP", "\x1b[B": "DOWN", "\x1b[C": "RIGHT", "\x1b[D": "LEFT",
	"\r": "ENTER", "\n": "ENTER", "\x7f": "BACK", "\x08": "BACK", "h": "HOME",
	"i": "INFO", "s": "MENU", "+": "VOLUMEUP", "=": "VOLUMEUP", "-": "VOLUMEDOWN",
	"m": "MUTE", " ": "PAUSE", "p": "PLAY"}

// Mouse mode: escape sequences to (dx, dy). Shift+arrow (\x1b[1;2X) moves further.
const mouseStep, mouseFast = 30, 120

var mouseDirs = map[string][2]int{"A": {0, -1}, "B": {0, 1}, "C": {1, 0}, "D": {-1, 0}}
var mouseTokens = regexp.MustCompile(`(?s)\x1b\[1;2([ABCD])|\x1b\[([ABCD])|\x1b\[([56])~|\x1b|.`)

// isPrintable is str.isprintable.
func isPrintable(s string) bool {
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if !unicode.IsPrint(r) || unicode.Is(unicode.Zs, r) {
			return false
		}
	}
	return true
}

func cmdRemote(tv *TV, args []string) error {
	old, err := getTermios(os.Stdin.Fd())
	if err != nil {
		die("remote needs a terminal")
	}
	fmt.Println(remoteHelp)
	sock, err := tv.buttons()
	if err != nil {
		return err
	}
	defer closeSock(sock)
	var mu sync.Mutex
	typing, tvKeyboard, mouse := false, false, false
	show := func(msg string) { fmt.Printf("\r\x1b[K%s", msg) }
	modeLine := func() {
		switch {
		case mouse:
			show("🖱  mouse  (arrows move, Shift faster, Enter click, PgUp/PgDn scroll, Esc/c: remote keys)")
		case typing && tvKeyboard:
			show("⌨  typing on the TV  (Esc/Tab: remote keys)")
		case typing:
			show("⌨  typing, but no TV system keyboard is open (Plex/YouTube grids: use arrows)")
		default:
			show("🎮 remote keys")
		}
	}
	n := 0
	send := func(uri string, payload any) error {
		n++
		msg := map[string]any{"type": "request", "id": "rk" + strconv.Itoa(n), "uri": uri}
		if payload != nil {
			msg["payload"] = payload
		}
		return tv.send(msg)
	}
	// Follow the TV's keyboard: typing mode switches on when it opens, off when it closes
	if err := tv.subscribe("kbd", "ssap://com.webos.service.ime/registerRemoteKeyboard"); err != nil {
		return errLost{err}
	}
	go func() {
		for {
			select {
			case msg := <-tv.events:
				focus, ok := keyboardFocus(msg, "kbd")
				if !ok {
					continue
				}
				mu.Lock()
				if focus != tvKeyboard {
					tvKeyboard, typing = focus, focus
					if !mouse {
						modeLine()
					}
				}
				mu.Unlock()
			case <-tv.done:
				return
			}
		}
	}()
	mouseInput := func(s string) error {
		dx, dy := 0, 0
		for _, m := range mouseTokens.FindAllStringSubmatch(s, -1) {
			fast, arrow, page, tok := m[1], m[2], m[3], m[0]
			if fast != "" || arrow != "" {
				d := mouseDirs[fast+arrow]
				step := mouseStep
				if fast != "" {
					step = mouseFast
				}
				dx, dy = dx+d[0]*step, dy+d[1]*step
				continue
			}
			if dx != 0 || dy != 0 {
				if err := move(sock, dx, dy); err != nil {
					return err
				}
				dx, dy = 0, 0
			}
			var err error
			switch {
			case page != "":
				amount := 3
				if page == "5" {
					amount = -3
				}
				err = scroll(sock, amount)
			case tok == "\r" || tok == "\n" || tok == " ":
				err = click(sock)
			case tok == "\x7f" || tok == "\x08":
				err = press(sock, "BACK")
			case tok == "\x1b" || tok == "c":
				mouse = false
				modeLine()
				return nil
			case tok == "h":
				err = press(sock, "HOME")
			}
			if err != nil {
				return err
			}
		}
		if dx != 0 || dy != 0 {
			return move(sock, dx, dy)
		}
		return nil
	}
	raw := *old
	makeRaw(&raw)
	if err := setTermios(os.Stdin.Fd(), &raw); err != nil {
		die("remote needs a terminal")
	}
	restore := func() {
		setTermios(os.Stdin.Fd(), old)
		fmt.Println()
	}
	forget := atInterrupt(restore)
	defer func() { forget(); restore() }()
	mu.Lock()
	modeLine()
	mu.Unlock()
	buf := make([]byte, 1024)
	for {
		k, err := os.Stdin.Read(buf)
		s := py.DecodeIgnore(buf[:k])
		if err != nil || s == "" || s == "\x03" || s == "\x04" {
			break
		}
		mu.Lock()
		var serr error
		switch {
		case mouse:
			serr = mouseInput(s)
		case s == "\t":
			typing = !typing
			modeLine()
		case typing:
			switch {
			case s == "\x1b":
				typing = false
				modeLine()
			case strings.HasPrefix(s, "\x1b[") && remoteKeys[s] != "" && len(s) == 3:
				serr = press(sock, remoteKeys[s])
			case s == "\r" || s == "\n":
				serr = send("ssap://com.webos.service.ime/sendEnterKey", nil)
			case s == "\x7f" || s == "\x08":
				serr = send("ssap://com.webos.service.ime/deleteCharacters", map[string]any{"count": 1})
			case isPrintable(s): // one key, or a whole pasted string
				serr = send("ssap://com.webos.service.ime/insertText", map[string]any{"text": s, "replace": 0})
			}
		case s == "q":
			mu.Unlock()
			return nil
		case s == "c":
			mouse = true
			modeLine()
			serr = move(sock, 0, 0) // wakes the pointer so it shows up
		case remoteKeys[s] != "":
			serr = press(sock, remoteKeys[s])
		}
		mu.Unlock()
		if serr != nil {
			return errLost{serr}
		}
	}
	return nil
}
