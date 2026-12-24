package lg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// beam pipe (lgtv pipe before it): one connection driven from stdin, for the bar widget.
// Commands come one per line; what changes on the TV goes to stdout as JSON lines.

// The deadline for acknowledging a batch of SSAP input. Tests shorten it.
var pipeSSAPReplyWait = 10 * time.Second

// runPipe is the pipe on an open connection: commands from in, what changes to out. It
// returns nil when in ends, ctx.Err() when ctx is done, and the error to say when the TV
// goes away (errTVGone) or a request fails.
func runPipe(ctx context.Context, tv *TV, in io.Reader, out io.Writer, wakeOnOpen bool) error {
	tv.audioSettings.WarnOnInvalidConfig(tv.stderr(), "lgtv pipe")
	sock, err := tv.buttonsCtx(ctx)
	if err != nil {
		return err
	}
	pointer := watchPointer(sock)
	defer pointer.close()
	finishWatch := pointer.abortOnLoss(ctx, tv.ws, tv.done)
	defer finishWatch()
	defer tv.clearPipeRequests()
	p := &pipeState{out: bufio.NewWriter(out), host: tv.host, lookupTitle: youtubeTitle}
	p.yt.rate = 1
	n := 0
	var nmu sync.Mutex
	nextID := func(prefix string) string {
		nmu.Lock()
		defer nmu.Unlock()
		n++
		return prefix + strconv.Itoa(n)
	}
	// The two sockets can be read independently by the TV. Before crossing from
	// pointer input to SSAP, acknowledge prior pointer frames with a round trip.
	pointerPending := false
	var pointerErr error
	flushPointer := func() error {
		if pointerPending {
			pointerErr = pointer.flush(ctx, tv.done)
			if pointerErr != nil {
				return pointerErr
			}
			pointerPending = false
		}
		return ctx.Err()
	}
	// On the reverse crossing, all prior asynchronous SSAP input requests must
	// have finished before the TV receives the first pointer command.
	var ssapErr error
	flushSSAP := func() error {
		ssapErr = tv.awaitPipeReplies(ctx, pointer.done, pipeSSAPReplyWait)
		return ssapErr
	}
	send := func(uri string, payload any) error {
		if err := flushPointer(); err != nil {
			return err
		}
		id := nextID("p")
		if err := tv.notePipeRequest(id); err != nil {
			return err
		}
		msg := map[string]any{"type": "request", "id": id, "uri": uri}
		if payload != nil {
			msg["payload"] = payload
		}
		return tv.send(msg)
	}
	lines := make(chan string)
	stop := make(chan struct{})
	in, release := term.Interruptible(in)
	defer func() {
		close(stop)
		release() // ends the reader below, blocked or not
	}()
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
	for _, s := range [][2]string{{"kbd", "ssap://com.webos.service.ime/registerRemoteKeyboard"},
		{"fg", "ssap://com.webos.applicationManager/getForegroundAppInfo"},
		{"pw", "ssap://com.webos.service.tvpower/power/getPowerState"},
		{"vol", "ssap://audio/getVolume"}} {
		if err := tv.subscribe(s[0], s[1]); err != nil {
			return errLost{err}
		}
	}
	p.emit(obj("ready", true, "keyboard", false))
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		for {
			var msg message
			select {
			case msg = <-tv.events:
			case <-tv.done:
				select {
				case msg = <-tv.events:
				default:
					return
				}
			}
			id, _ := msg.Get("id").(string)
			payload := payloadOf(msg)
			wake := false
			p.mu.Lock()
			switch id {
			case "kbd":
				if focus, ok := keyboardFocus(msg, "kbd"); ok && focus != p.keyboard {
					p.keyboard = focus
					p.emit(obj("keyboard", focus))
				}
			case "pw":
				// "Active" when on; with Quick Start+ an "off" TV still answers, as "Active
				// Standby" or "Suspend", and ignores the remote; "Screen Off" is on, the
				// panel dark (#131)
				if st := payload.Get("state"); py.Truthy(st) && py.Str(st) != p.power {
					p.power = py.Str(st)
					p.emit(obj("power", p.power))
					if wakeOnOpen {
						wakeOnOpen = false
						wake = p.power != "Active" && p.power != "Screen Off"
					}
				}
			case "vol":
				p.sayVolume(payload)
			case "fg":
				if payload.Has("appId") && py.Str(payload.Get("appId")) != p.app {
					p.app = py.Str(payload.Get("appId"))
					p.appRevision++
					if p.gridCancel != nil {
						p.gridCancel()
					}
					g := ""
					if ga := gridApp(p.app); ga != nil {
						g = ga.title
					}
					p.emit(obj("app", p.app, "grid", g))
					p.ytFollow(p.app == youtubeApp)
				}
			}
			p.mu.Unlock()
			if wake && ctx.Err() == nil {
				// This uses the same configuration snapshot as the connected
				// session. A refusal to wake doesn't end an otherwise live pipe.
				if _, err := tv.conf.wake(); err != nil {
					fmt.Fprintf(tv.stderr(), "lgtv pipe: wake: %s\n", err)
				}
			}
		}
	}()

	// grid types on the app's letter grid: what follows within a moment is gathered, and
	// the grid walked once. Returns a line read past the end, to handle next.
	grid := func(first op, app string, appRevision uint64) (string, error) {
		if err := flushPointer(); err != nil {
			pointerErr = err
			return "", err
		}
		ops, pushback := []op{first}, ""
		deleted := first.n // the initial op is already validated (0 for text)
	gather:
		for {
			select {
			case nxt, ok := <-lines:
				if !ok {
					break gather
				}
				c, a, _ := strings.Cut(strings.TrimSuffix(py.DecodeIgnore([]byte(nxt)), "\n"), " ")
				if c == "text" && a != "" {
					ops = append(ops, op{kind: "text", text: a})
					continue
				}
				if c == "del" {
					k, ok := pipeDeleteCount(a)
					if !ok || k > maxPipeDeletes-deleted {
						return "", nil // an invalid deletion drops the gathered batch
					}
					deleted += k
					ops = append(ops, op{kind: "del", n: k})
					continue
				}
				pushback = nxt
				break gather
			case <-time.After(pipeGridGatherWait):
				break gather
			case <-ctx.Done():
				break gather
			}
		}
		if err := flushSSAP(); err != nil {
			return "", err
		}
		p.mu.Lock()
		if p.app != app || p.appRevision != appRevision {
			p.mu.Unlock()
			return pushback, nil // the edits belonged to the app at dispatch
		}
		gridCtx, cancel := context.WithCancel(ctx)
		p.gridCancel = cancel
		p.mu.Unlock()
		defer func() {
			cancel()
			p.mu.Lock()
			p.gridCancel = nil
			p.mu.Unlock()
		}()
		// An already-sent screenshot may finish within its existing deadline.
		// Keep SSAP open on a foreground change; gridType checks gridCtx after
		// the request and before every later key.
		call := func(uri string) (*py.Object, error) {
			resp, err := tv.request(nextID("w"), uri, nil, 10*time.Second)
			if err != nil {
				return nil, err
			}
			return payloadOf(resp), nil
		}
		// A busy TV can miss a screenshot or lose the highlight for a moment: try what's
		// left again rather than let the TV fall behind the box without a word
		units := gridUnits(ops)
		var msg string
		// The grid itself sends pointer keys and waits for visual feedback.
		// Its final keys also need a checkpoint before subsequent SSAP input.
		pointerPending = true
		for attempt := 0; attempt < 3 && gridCtx.Err() == nil; attempt++ {
			m, err := gridType(gridCtx, call, sock, app, &units, func(left int) {
				p.mu.Lock()
				if gridCtx.Err() == nil {
					p.emit(obj("grid_left", intNum(left)))
				}
				p.mu.Unlock()
			})
			msg = m
			if err != nil {
				msg = fmt.Sprintf("couldn't read the TV's screen (%s)", pipeErr(err))
			}
			if gridCtx.Err() != nil || msg == "" || len(units) == 0 {
				break
			}
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-gridCtx.Done():
			}
		}
		p.mu.Lock()
		if ctx.Err() != nil {
			p.mu.Unlock()
			return "", nil // Ctrl-C: stop here, saying nothing more, as Python's KeyboardInterrupt
		}
		if gridCtx.Err() != nil {
			p.emit(obj("grid_left", intNum(0))) // the old app's remaining edits were discarded
		} else if msg != "" {
			p.emit(obj("grid_left", intNum(0), "grid_error", fmt.Sprintf("%s (%d typed in the box didn't reach the TV)", msg, len(units))))
		} else {
			p.emit(obj("grid_error", ""))
		}
		p.mu.Unlock()
		return pushback, nil
	}

	pending := ""
	lostTV, sendErr := false, error(nil)
loop:
	for {
		if ctx.Err() != nil {
			break // before a line read past a grid's end, too
		}
		line := pending
		pending = ""
		if line == "" {
			select {
			case l, ok := <-lines:
				if !ok {
					break loop // stdin closed
				}
				line = l
			case <-watcherDone:
				lostTV = true
				break loop
			case <-pointer.done:
				lostTV = true
				break loop
			case <-ctx.Done():
				break loop
			}
		}
		if ctx.Err() != nil {
			break // the sockets being aborted may have made another case ready too
		}
		cmd, rest, _ := strings.Cut(strings.TrimSuffix(py.DecodeIgnore([]byte(line)), "\n"), " ")
		p.mu.Lock()
		app, appRevision := p.app, p.appRevision
		onGrid := !p.keyboard && gridApp(app) != nil
		power := p.power
		p.mu.Unlock()
		var err error
		pointerWrite := false
		sendPointer := func(write func() error) error {
			if err := flushSSAP(); err != nil {
				return err
			}
			pointerWrite = true
			return write()
		}
		switch {
		case onGrid && cmd == "text" && rest != "":
			pending, err = grid(op{kind: "text", text: rest}, app, appRevision)
		case onGrid && cmd == "del":
			if k, ok := pipeDeleteCount(rest); ok {
				pending, err = grid(op{kind: "del", n: k}, app, appRevision)
			}
		case onGrid && cmd == "enter":
			// these apps search as you type
		case cmd == "key" && rest != "":
			name := strings.ToUpper(py.Strip(rest))
			audio := &session{tv: tv}
			err = audio.policyKey(ctx, name, func() error {
				if err := flushPointer(); err != nil {
					return err
				}
				return flushSSAP()
			}, func() error {
				return sendPointer(func() error { return press(sock, name) })
			})
		case cmd == "move":
			f := py.Fields(rest)
			if len(f) < 2 {
				break
			}
			dx, ok1 := pyIntOfFloat(f[0])
			dy, ok2 := pyIntOfFloat(f[1])
			if ok1 && ok2 {
				err = sendPointer(func() error { return move(sock, dx, dy) })
			}
		case cmd == "click":
			err = sendPointer(func() error { return click(sock) })
		case cmd == "scroll":
			v := rest
			if v == "" {
				v = "0"
			}
			if dy, ok := pyIntOfFloat(v); ok {
				err = sendPointer(func() error { return scroll(sock, dy) })
			}
		case cmd == "text" && rest != "":
			err = send("ssap://com.webos.service.ime/insertText", map[string]any{"text": rest, "replace": 0})
		case cmd == "enter":
			err = send("ssap://com.webos.service.ime/sendEnterKey", nil)
		case cmd == "del":
			if k, ok := pipeDeleteCount(rest); ok {
				err = send("ssap://com.webos.service.ime/deleteCharacters", map[string]any{"count": k})
			}
		case cmd == "wake" && power == "Screen Off":
			// both of the URIs webOS versions use, as lgtv screen on tries (the one a TV
			// doesn't know answers an error, which still acknowledges the request).
			for _, uri := range []string{"ssap://com.webos.service.tvpower/power/turnOnScreen",
				"ssap://com.webos.service.tv.power/turnOnScreen"} {
				if err = send(uri, map[string]any{"standbyMode": "active"}); err != nil {
					break
				}
			}
		case cmd == "seek":
			if work := p.seekWork(rest); work != nil {
				go work()
			}
		}
		if errors.Is(err, device.ErrVolumePolicy) {
			fmt.Fprintf(tv.stderr(), "lgtv pipe: key: %v\n", err)
			continue
		}
		if err != nil {
			lostTV, sendErr = true, err
			if pointerErr != nil || ssapErr != nil {
				select {
				case <-tv.done:
					// SSAP can close independently while the checkpoint waits.
					// Keep the SSAP reader's cause and let the pointer close normally.
					sendErr = nil
					break loop
				default:
				}
				select {
				case <-pointer.done:
					break loop // preserve the final SSAP event drain on pointer loss
				default:
				}
			}
			if pointerWrite || pointerErr != nil {
				// The pointer reader will end and the loss watcher gives SSAP its
				// bounded drain interval, just as on a peer Close.
				sock.Abort()
			} else {
				tv.ws.Abort()
			}
			break
		}
		if pointerWrite {
			pointerPending = true
		}
		select {
		case <-watcherDone:
			lostTV = true
			break loop
		case <-pointer.done:
			lostTV = true
			break loop
		default:
		}
	}
	if lostTV && ctx.Err() == nil {
		// Keep the SSAP watcher running until it has delivered the final events,
		// naturally or when abortOnLoss ends the bounded drain.
		<-watcherDone
	}
	p.mu.Lock()
	if p.yt.link != nil {
		p.yt.link.stop()
	}
	p.yt.queuedSeek = nil
	p.yt.videoRevision++
	p.yt.seekRevision++
	p.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if lostTV {
		tv.ws.Abort()
		select {
		case <-pointer.done:
			return pointer.gone()
		default:
		}
		if sendErr != nil {
			return connectionGone(sendErr)
		}
		return connectionGone(tv.readErr)
	}
	return ctx.Err()
}

// errTVGone is the TV gone while the pipe or the remote runs: "lost the connection to
// the TV", with why after it in brackets when there's more to say.
type errTVGone struct{ why string }

func (e errTVGone) Error() string { return "lost the connection to the TV" + e.why }

func connectionGone(err error) errTVGone {
	if err != nil && !errors.Is(err, ws.ErrNormalClose) {
		return errTVGone{" (" + err.Error() + ")"}
	}
	return errTVGone{}
}

// off says whether the TV (LGTV_HOST, or the one set up) is known not to answer: it
// doesn't take a connection on port within 0.7 s. pipe asks first, before it connects: a TV
// that's off doesn't answer at all, and connecting gives up only after 14 s, so pipe
// says {"power": "off"} at once, and the bar shows it's off (and can wake it) rather
// than "connecting".
func (c tvConf) off(port string) bool {
	host := override()
	if host == "" {
		host = c.host
	}
	return host != "" && !discover.Knock(host, port, 700*time.Millisecond)
}
