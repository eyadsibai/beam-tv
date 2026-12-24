package lg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// beam pipe (lgtv pipe before it): one connection driven from stdin, for the bar widget.
// Commands come one per line; what changes on the TV goes to stdout as JSON lines.

// pipeSession is one run of the pipe. Two goroutines share it: the input loop (run), which does
// the commands and decides how the session ends, and the watcher (pipeState.watch), which says
// what the TV tells. What they share is in state, under its lock. order is the input loop's alone.
type pipeSession struct {
	tv      *TV
	pointer *pointerWatch
	state   *pipeState
	order   *pipeOrder
	lines   <-chan keypress.Line // the commands; closed at their end
	typing  bool                 // the line that failed was one that types
	// of the last line: why its letters aren't all on the TV's letter grid, and the lines after it
	// that were typed there with it
	untyped  error
	gathered []keypress.Line
	leave    chan struct{} // closed at the end, for a watcher whose TV is still there
	watched  chan struct{} // closed once the watcher has said the TV's last message
}

// runPipe is the pipe on an open connection: commands from in, what changes to out. It
// returns nil when in closes, ctx.Err() when ctx is done, and the error to say when the TV
// goes away (errTVGone) or a request fails.
//
// It opens and closes what the session needs. The SSAP connection is the caller's, and still
// open when in closes or a wait for the pointer socket was stopped.
func runPipe(ctx context.Context, tv *TV, in <-chan keypress.Line, out io.Writer, wakeOnOpen bool) error {
	tv.audioSettings.WarnOnInvalidConfig(tv.stderr(), "lgtv pipe")
	sock, err := tv.buttonsCtx(ctx)
	if err != nil {
		return err
	}
	// These end in the opposite order: the unanswered requests, the watch on the pointer's loss
	// (SSAP is the caller's again), and the pointer socket.
	pointer := watchPointer(sock)
	defer pointer.close()
	finishWatch := pointer.abortOnLoss(ctx, tv.ws, tv.done)
	defer finishWatch()
	defer tv.clearPipeRequests()

	s := &pipeSession{tv: tv, pointer: pointer, state: newPipeState(out, tv.host),
		order: &pipeOrder{tv: tv, sock: sock, pointer: pointer}, lines: in, leave: make(chan struct{}), watched: make(chan struct{})}
	if err := subscribePipe(tv); err != nil {
		return err
	}
	s.state.emit(obj("ready", true, "keyboard", false))
	go func() {
		defer close(s.watched)
		s.state.watch(ctx, tv, wakeOnOpen, s.leave)
	}()
	lost, err := s.run(ctx)
	err = s.end(ctx, lost, err)
	return keypress.Ended(err, lost && ctx.Err() == nil &&
		(s.typing || tv.link.TextLost() || pointer.link.TextLost() || keypress.TypedLeft(in)))
}

// run is the input loop: it does the commands until they end, ctx is done, or the TV is lost,
// with why a command failed if that's how it showed.
func (s *pipeSession) run(ctx context.Context) (lost bool, err error) {
	var pending *keypress.Line // a line grid typing read past its own
	for ctx.Err() == nil {
		var line keypress.Line
		if pending != nil {
			line = *pending
		} else {
			select {
			case l, ok := <-s.lines:
				if !ok {
					return false, nil // stdin closed
				}
				line = l
			case <-s.watched:
				return true, nil
			case <-s.pointer.done:
				return true, nil
			case <-ctx.Done():
				return false, nil
			}
		}
		if ctx.Err() != nil {
			break // the sockets being aborted may have made another case ready too
		}
		s.order.wrote, s.untyped, s.gathered = false, nil, nil
		s.typing = line.Typed()
		pending, err = s.do(line.In(ctx), line.Text)
		s.typing = s.typing && err != nil
		line.Done()
		if errors.Is(err, keypress.ErrLate) || errors.Is(err, device.ErrVolumePolicy) && line.Late() {
			s.answer(ctx, line, err)
			continue // dropped, and said
		}
		if errors.Is(err, device.ErrVolumePolicy) || errors.Is(err, device.ErrUnreachable) {
			if lost, err := s.order.lost(); lost {
				return true, err
			}
		}
		if errors.Is(err, device.ErrVolumePolicy) {
			s.answer(ctx, line, err)
			fmt.Fprintf(s.tv.stderr(), "lgtv pipe: key: %v\n", err)
			continue
		}
		if err != nil {
			s.answer(ctx, line, keypress.ErrLost)
			return true, s.order.failed(err)
		}
		s.answer(ctx, line, s.untyped)
		if s.order.wrote {
			s.order.unacked = true
		}
		select {
		case <-s.watched:
			return true, nil
		case <-s.pointer.done:
			return true, nil
		default:
		}
	}
	return false, nil
}

// answer says what became of line, and of those typed along with it, where they're numbered.
func (s *pipeSession) answer(ctx context.Context, line keypress.Line, err error) {
	for _, l := range append(s.gathered, line) {
		if ctx.Err() == nil { // (or else the pipe's end says it)
			l.Answer(l.In(ctx), err, s.pointer.link, s.tv.link)
		}
	}
}

// end finishes a session whose input loop ended as run says, and returns the pipe's error.
func (s *pipeSession) end(ctx context.Context, lost bool, sendErr error) error {
	if lost && ctx.Err() == nil {
		// Keep the SSAP watcher running until it has delivered the final events,
		// naturally or when abortOnLoss ends the bounded drain.
		<-s.watched
	}
	close(s.leave)
	<-s.watched // nothing is said, or followed, once the pipe has ended
	s.state.endPlaying()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if lost {
		s.tv.ws.Abort()
		select {
		case <-s.pointer.done:
			return s.pointer.gone()
		default:
		}
		if sendErr != nil {
			return connectionGone(sendErr)
		}
		return connectionGone(s.tv.readErr)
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
