package lg

import (
	"bufio"
	"context"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// pipeLines is in's lines, ends included, until in ends or stop closes.
func pipeLines(in io.Reader, stop <-chan struct{}) <-chan string {
	lines := make(chan string)
	go func() {
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadString('\n')
			if line != "" {
				select {
				case lines <- line:
				case <-stop:
					return
				}
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	return lines
}

// pipeCommand is a line's command and what follows it.
func pipeCommand(line string) (cmd, rest string) {
	cmd, rest, _ = strings.Cut(strings.TrimSuffix(py.DecodeIgnore([]byte(line)), "\n"), " ")
	return cmd, rest
}

// do does one line. Typing goes to the letter grid when an app that has one is in front and
// the TV's own keyboard is closed; that can read on, and returns the line to do next.
func (s *pipeSession) do(ctx context.Context, line string) (next string, err error) {
	cmd, rest := pipeCommand(line)
	p := s.state
	p.mu.Lock()
	app, appRevision := p.app, p.appRevision
	onGrid := !p.keyboard && gridApp(app) != nil
	power := p.power
	p.mu.Unlock()
	switch {
	case onGrid && cmd == "text" && rest != "":
		return s.grid(ctx, op{kind: "text", text: rest}, app, appRevision)
	case onGrid && cmd == "del":
		if k, ok := pipeDeleteCount(rest); ok {
			return s.grid(ctx, op{kind: "del", n: k}, app, appRevision)
		}
		return "", nil
	case onGrid && cmd == "enter":
		return "", nil // these apps search as you type
	}
	return "", s.send(ctx, cmd, rest, power)
}

// send does a command that goes straight to the TV, which is in this power state. One it
// can't read does nothing.
func (s *pipeSession) send(ctx context.Context, cmd, rest, power string) error {
	switch cmd {
	case "key":
		if rest != "" {
			return s.key(ctx, strings.ToUpper(py.Strip(rest)))
		}
	case "move":
		f := py.Fields(rest)
		if len(f) < 2 {
			break
		}
		dx, ok1 := pyIntOfFloat(f[0])
		dy, ok2 := pyIntOfFloat(f[1])
		if ok1 && ok2 {
			return s.order.button(ctx, func(sock *ws.Conn) error { return move(sock, dx, dy) })
		}
	case "click":
		return s.order.button(ctx, click)
	case "scroll":
		v := rest
		if v == "" {
			v = "0"
		}
		if dy, ok := pyIntOfFloat(v); ok {
			return s.order.button(ctx, func(sock *ws.Conn) error { return scroll(sock, dy) })
		}
	case "text":
		if rest != "" {
			return s.order.request(ctx, "ssap://com.webos.service.ime/insertText", map[string]any{"text": rest, "replace": 0})
		}
	case "enter":
		return s.order.request(ctx, "ssap://com.webos.service.ime/sendEnterKey", nil)
	case "del":
		if k, ok := pipeDeleteCount(rest); ok {
			return s.order.request(ctx, "ssap://com.webos.service.ime/deleteCharacters", map[string]any{"count": k})
		}
	case "wake":
		if power == "Screen Off" {
			return s.screenOn(ctx)
		}
	case "seek":
		if work := s.state.seekWork(rest); work != nil {
			go work()
		}
	}
	return nil
}

// key presses a remote key. The volume's go by the volume limits, which may ask the TV its
// volume first (so both sockets' input is flushed) or set it over SSAP instead.
func (s *pipeSession) key(ctx context.Context, name string) error {
	audio := &session{tv: s.tv}
	return audio.policyKey(ctx, name, func() error {
		if err := s.order.flushPointer(ctx); err != nil {
			return err
		}
		return s.order.flushSSAP(ctx)
	}, func() error {
		return s.order.button(ctx, func(sock *ws.Conn) error { return press(sock, name) })
	})
}

// screenOn lights a dark panel, by both of the URIs webOS versions use, as lgtv screen on
// tries (the one a TV doesn't know answers an error, which still acknowledges the request).
func (s *pipeSession) screenOn(ctx context.Context) error {
	for _, uri := range []string{"ssap://com.webos.service.tvpower/power/turnOnScreen",
		"ssap://com.webos.service.tv.power/turnOnScreen"} {
		if err := s.order.request(ctx, uri, map[string]any{"standbyMode": "active"}); err != nil {
			return err
		}
	}
	return nil
}

// pyInt is int(s) for a pipe argument: an optional sign and digits (Unicode ones too),
// spaces around, underscores between digits, within the range of a Go int.
func pyInt(s string) (int, bool) {
	t := py.Strip(s)
	neg := false
	if t != "" && (t[0] == '+' || t[0] == '-') {
		neg, t = t[0] == '-', t[1:]
	}
	if t == "" || strings.HasPrefix(t, "_") || strings.HasSuffix(t, "_") || strings.Contains(t, "__") {
		return 0, false
	}
	limit := uint(math.MaxInt)
	if neg {
		limit++ // the smallest negative int has one more unit of magnitude
	}
	var n uint
	for _, r := range t {
		if r == '_' {
			continue
		}
		d := py.DigitValue(r)
		if d < 0 || n > (limit-uint(d))/10 {
			return 0, false
		}
		n = n*10 + uint(d)
	}
	if neg {
		if n == limit {
			return math.MinInt, true
		}
		return -int(n), true
	}
	return int(n), true
}

// Deleting on a letter grid sends one key press per character. Bound both a
// single deletion and the total in a gathered batch, well above a search box's
// usual text (the grid's clear fallback presses backspace 30 times). Negative
// counts have no deletion meaning; the remote only sends nonnegative lengths.
const maxPipeDeletes = 1024

func pipeDeleteCount(s string) (int, bool) {
	if s == "" {
		return 1, true
	}
	n, ok := pyInt(s)
	return n, ok && n >= 0 && n <= maxPipeDeletes
}

// pyIntOfFloat is int(float(s)).
func pyIntOfFloat(s string) (int, bool) {
	f, ok := pyFloat(s)
	if !ok || math.IsNaN(f) || math.Abs(f) >= math.Ldexp(1, strconv.IntSize-1) {
		return 0, false
	}
	return int(f), true
}
