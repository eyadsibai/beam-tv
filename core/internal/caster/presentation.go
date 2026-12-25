package caster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// pinPresentationHost resolves a configured address once and refuses an
// ambiguous result. Discovery or an environment address cannot pick a target.
func pinPresentationHost(ctx context.Context, host string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := netdial.LookupIPAddr(ctx, host)
	if err != nil {
		return "", errors.New("couldn't resolve the selected TV's configured host")
	}
	var only netip.Addr
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		// The existing private DLNA/Cast HTTP serving path faces IPv4.
		if !addr.Is4() || !addr.IsGlobalUnicast() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() {
			continue
		}
		if only.IsValid() && only != addr {
			return "", errors.New("the selected TV's configured host resolves to several addresses")
		}
		only = addr
	}
	if !only.IsValid() {
		return "", errors.New("the selected TV needs a reachable IPv4 host address")
	}
	return only.String(), nil
}

func openPresentationReceiver(ctx context.Context, host string, useCast bool, port int) (presentationReceiver, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if useCast {
		conn, err := castv2.Dial(ctx, host)
		if err != nil {
			return nil, errors.New("couldn't reach the selected Cast device")
		}
		return &presentationCast{conn: conn}, nil
	}
	p, err := dlna.FindPlayer(ctx, host, port)
	if err != nil {
		return nil, errors.New("couldn't reach the selected TV's media renderer")
	}
	return &presentationDLNA{player: p}, nil
}

func holdPresentation(ctx context.Context, r presentationReceiver, lg bool) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	watch := clockWatch{}
	start := time.Now()
	for {
		st, err := r.observe(ctx)
		if err != nil {
			return err
		}
		now := time.Now()
		if watch.news(looked{state: st.state}, st.position, st.known, lg, now, now.Sub(start).Seconds()) {
			break
		}
		watch.observe(st.position, now)
		if !pause(ctx, 250*time.Millisecond) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return errors.New("the TV didn't start showing the presentation page")
		}
	}
	if err := r.pause(ctx); err != nil {
		return err
	}
	for {
		st, err := r.observe(ctx)
		if err != nil {
			return err
		}
		if st.state == "PAUSED_PLAYBACK" {
			return nil
		}
		if !pause(ctx, 250*time.Millisecond) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return errors.New("the TV couldn't hold the presentation page")
		}
	}
}

// PresentationTV is one TV a presentation is for. Late is for a kind whose player says that it plays
// before it does.
type PresentationTV struct {
	Name, Host string
	Cast, Late bool
}

// presentationScreen is one of them, with the page it was given last and the one it's being given.
type presentationScreen struct {
	PresentationTV
	receiver       presentationReceiver
	base           string // of the links it's sent
	release        func() // of the media server
	old, candidate *Sent
}

func openPresentationScreen(ctx context.Context, server *Server, tv PresentationTV) (*presentationScreen, error) {
	host, err := pinPresentationHost(ctx, tv.Host)
	if err != nil {
		return nil, err
	}
	facing, err := dlna.Facing(ctx, host)
	if err != nil {
		return nil, errors.New("couldn't find a local address for the selected TV")
	}
	base, release, err := server.Open(facing, []string{host})
	if err != nil {
		return nil, errors.New("couldn't open the private presentation media server")
	}
	receiver, err := openPresentationReceiver(ctx, host, tv.Cast, server.port())
	if err != nil {
		release()
		return nil, err
	}
	return &presentationScreen{PresentationTV: tv, receiver: receiver, base: base, release: release}, nil
}

// show puts a page on the TV and holds it there. The page before it can be fetched until then.
func (s *presentationScreen) show(ctx context.Context, server *Server, title, clip string) error {
	s.candidate = &Sent{File: clip, Cast: s.Cast}
	server.Send(s.candidate)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := s.receiver.load(ctx, title, s.base+s.candidate.FilePath()); err != nil {
		return err
	}
	if err := holdPresentation(ctx, s.receiver, s.Late); err != nil {
		return err
	}
	if s.old != nil {
		s.old.Back()
	}
	s.old, s.candidate = s.candidate, nil
	return nil
}

// leave lets go of the TV. What another sender has put on it is that sender's: it's never stopped, even
// when a load or a cancellation was ambiguous. The page's link is there until the TV has been asked.
func (s *presentationScreen) leave(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := s.receiver.stop(ctx)
	for _, sent := range []*Sent{s.candidate, s.old} {
		if sent != nil {
			sent.Back()
		}
	}
	s.receiver.close()
	s.release()
	return err
}

type presentation struct {
	pages   pages
	scratch string
	server  *Server
	screens []*presentationScreen
	several bool   // TVs were asked for: what's said names the one it's about
	clip    string // the page's, on them now
	ahead   *ahead
	control *presentationControl
	out     io.Writer
}

// onEach does something on every TV at once, and gives what each said of it.
func (p *presentation) onEach(do func(*presentationScreen) error) []error {
	errs := make([]error, len(p.screens))
	var all sync.WaitGroup
	for i, s := range p.screens {
		all.Add(1)
		go func() {
			defer all.Done()
			if err := do(s); err != nil {
				if errs[i] = err; p.several {
					errs[i] = fmt.Errorf("%s: %w", s.Name, err)
				}
			}
		}()
	}
	all.Wait()
	return errs
}

// show puts page i, made as clip, on the TVs. With several, one that another sender has taken, or that no
// longer answers, is left out from there on. The first page has to be on all of them.
func (p *presentation) show(ctx context.Context, i int, clip string) error {
	title := fmt.Sprintf("Page %d/%d", i+1, p.pages.count)
	errs := p.onEach(func(s *presentationScreen) error { return s.show(ctx, p.server, title, clip) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	failed := 0
	for _, err := range errs {
		if err != nil {
			failed++
		}
	}
	if failed == len(errs) || failed > 0 && p.clip == "" {
		return errors.Join(errs...)
	}
	var left []*presentationScreen
	var names []string
	for n, s := range p.screens {
		if errs[n] != nil {
			s.leave(ctx)
			fmt.Fprintln(p.out, errs[n])
			continue
		}
		left, names = append(left, s), append(names, s.Name)
	}
	p.screens = left
	if p.clip != "" {
		if err := os.Remove(p.clip); err != nil {
			return errors.New("couldn't remove the previous presentation page")
		}
	}
	p.clip = clip
	p.control.shows(i+1, p.pages.count, names)
	fmt.Fprintln(p.out, title)
	if i+1 < p.pages.count {
		p.prepare(ctx, i+1) // most often the one asked for next, and it takes a few seconds
	}
	return nil
}

// turn waits for a page to be asked for, in the terminal or by another command, shows it, and answers.
// done is the end of the presentation.
func (p *presentation) turn(ctx context.Context, index int, input <-chan screenInput) (to int, done bool, err error) {
	var word string
	answer := func(PresentationState) {}
	select {
	case <-ctx.Done():
		return index, true, ctx.Err()
	case line, ok := <-input:
		if !ok || line.err != nil {
			return index, true, line.err
		}
		word = strings.ToLower(strings.TrimSpace(line.text))
	case turn := <-p.control.turns:
		word, answer = turn.word, func(s PresentationState) { turn.answer <- s }
	}
	if word == "stop" || word == "q" {
		return index, true, nil // who asked is answered when the TVs are free
	}
	to, said := turnTo(word, index, p.pages.count)
	if to != index {
		clip, err := p.take(ctx, to)
		if ctx.Err() != nil {
			return index, true, ctx.Err()
		}
		if err != nil { // the rest of the pages are still good
			to, said = index, err.Error()
		} else if err := p.show(ctx, to, clip); err != nil {
			return index, true, err
		}
	}
	if said != "" {
		fmt.Fprintln(p.out, said)
	}
	state := p.control.now()
	state.Said = said
	answer(state)
	return to, false, nil
}

// Present is a foreground session of local photos or of a document's pages, separate from a cast
// queue. A caster lock prevents two Rimokon senders from replacing one another.
// Each navigation renders a new private page and checks the receiver's current
// ownership before changing it. EOF, stop or cancellation release all copies.
func Present(ctx context.Context, tvs []PresentationTV, source string, in io.Reader, out io.Writer) (err error) {
	dir, unlock, err := lockForeground("the presentation")
	if err != nil {
		return err
	}
	control, err := listenForTurns(dir)
	if err != nil {
		unlock()
		return err
	}
	defer func() {
		control.listener.Close()
		unlock()
		close(control.over)
	}()
	scratch, err := os.MkdirTemp(dir, "presentation-")
	if err != nil {
		return errors.New("couldn't create a private presentation folder")
	}
	defer func() {
		if removeErr := os.RemoveAll(scratch); removeErr != nil {
			err = errors.Join(err, errors.New("couldn't remove presentation files"))
		}
	}()
	pages, err := presentationPages(ctx, source, scratch, out)
	if err != nil {
		return err
	}
	portNumber, err := port()
	if err != nil {
		return err
	}
	p := &presentation{pages: pages, scratch: scratch, server: &Server{Port: portNumber}, several: len(tvs) > 1,
		control: control, out: out}
	// Render the first page before connecting or starting a receiver app.
	p.prepare(ctx, 0)
	defer p.forget()
	first, err := p.take(ctx, 0)
	if err != nil {
		return err
	}
	defer func() {
		for _, stopErr := range p.onEach(func(s *presentationScreen) error { return s.leave(ctx) }) {
			if stopErr != nil && (err == nil || !strings.Contains(err.Error(), stopErr.Error())) { // not said twice
				err = errors.Join(err, stopErr)
			}
		}
	}()
	for _, tv := range tvs {
		s, err := openPresentationScreen(ctx, p.server, tv)
		if err != nil {
			if ctx.Err() == nil && p.several {
				err = fmt.Errorf("%s: %w", tv.Name, err)
			}
			return err
		}
		p.screens = append(p.screens, s)
	}
	inputCtx, endInput := context.WithCancel(ctx)
	defer endInput()
	input := screenCheckInput(inputCtx, in)
	fmt.Fprintln(out, "Presenting. Type next (n), prev (p), a page's number, or stop (q), then Enter. Ctrl-C stops it.")
	if err := p.show(ctx, 0, first); err != nil {
		return err
	}
	for index, done := 0, false; !done; {
		if index, done, err = p.turn(ctx, index, input); err != nil {
			return err
		}
	}
	return nil
}

// ahead is a page that's made while another is shown.
type ahead struct {
	index  int
	clip   string
	err    error
	made   chan struct{}
	cancel context.CancelFunc
}

func (p *presentation) prepare(ctx context.Context, i int) {
	ctx, cancel := context.WithCancel(ctx)
	a := &ahead{index: i, made: make(chan struct{}), cancel: cancel}
	p.ahead = a
	go func() {
		defer close(a.made)
		a.clip, a.err = p.pages.clip(ctx, p.scratch, i)
	}()
}

// forget ends the making of a page that isn't wanted after all, and takes it away.
func (p *presentation) forget() {
	if a := p.ahead; a != nil {
		a.cancel()
		<-a.made
		if a.err == nil {
			os.Remove(a.clip)
		}
		p.ahead = nil
	}
}

// take is page i's clip: the one that was made ahead, or one made now.
func (p *presentation) take(ctx context.Context, i int) (string, error) {
	if p.ahead == nil || p.ahead.index != i {
		p.forget()
		p.prepare(ctx, i)
	}
	a := p.ahead
	<-a.made
	a.cancel()
	p.ahead = nil
	return a.clip, a.err
}
