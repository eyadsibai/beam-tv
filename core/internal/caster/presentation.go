package caster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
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

// PresentPhotos is a foreground local-photo session, separate from a cast
// queue. A caster lock prevents two Rimokon senders from replacing one another.
// Each navigation renders a new private page and checks the receiver's current
// ownership before changing it. EOF, stop or cancellation release all copies.
func PresentPhotos(ctx context.Context, host string, useCast, lg bool, folder string, in io.Reader, out io.Writer) (err error) {
	dir, unlock, err := lockForeground("the presentation")
	if err != nil {
		return err
	}
	defer unlock()
	scratch, err := os.MkdirTemp(dir, "presentation-")
	if err != nil {
		return errors.New("couldn't create a private presentation folder")
	}
	defer func() {
		if removeErr := os.RemoveAll(scratch); removeErr != nil {
			err = errors.Join(err, errors.New("couldn't remove presentation files"))
		}
	}()
	fmt.Fprintln(out, "Checking the photos…") // a large album takes a while
	pages, err := photoAlbum(ctx, folder, scratch)
	if err != nil {
		return err
	}
	// Render the first page before connecting or starting a receiver app.
	clip, err := photoClip(ctx, scratch, pages[0])
	if err != nil {
		return err
	}
	host, err = pinPresentationHost(ctx, host)
	if err != nil {
		return err
	}
	facing, err := dlna.Facing(ctx, host)
	if err != nil {
		return errors.New("couldn't find a local address for the selected TV")
	}
	portNumber, err := port()
	if err != nil {
		return err
	}
	server := &Server{Port: portNumber}
	base, release, err := server.Open(facing, []string{host})
	if err != nil {
		return errors.New("couldn't open the private presentation media server")
	}
	defer release()
	receiver, err := openPresentationReceiver(ctx, host, useCast, server.port())
	if err != nil {
		return err
	}
	defer receiver.close()
	var old, candidate *Sent
	defer func() {
		if old != nil {
			defer old.Back()
		}
		if candidate != nil {
			defer candidate.Back()
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if stopErr := receiver.stop(cleanup); stopErr != nil {
			// A foreign replacement belongs to its sender. Never stop it
			// as a fallback, even when a load or cancellation was ambiguous.
			if !errors.Is(err, stopErr) {
				err = errors.Join(err, stopErr)
			}
		}
	}()
	inputCtx, endInput := context.WithCancel(ctx)
	defer endInput()
	input := screenCheckInput(inputCtx, in)
	fmt.Fprintln(out, "Local photo presentation. Type next (n), prev (p), or stop (q), then Enter. Ctrl-C stops it.")
	index := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		candidate = &Sent{File: clip, Cast: useCast}
		server.Send(candidate)
		title := fmt.Sprintf("Page %d/%d", index+1, len(pages))
		loadCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		loadErr := receiver.load(loadCtx, title, base+candidate.FilePath())
		if loadErr == nil {
			loadErr = holdPresentation(loadCtx, receiver, lg)
		}
		cancel()
		if loadErr != nil {
			// Keep the candidate capability alive through the deferred
			// ownership check. Revocation happens after the stop attempt.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return loadErr
		}
		previous := old
		old, candidate = candidate, nil
		if previous != nil {
			previous.Back()
			if err := os.Remove(previous.File); err != nil {
				return errors.New("couldn't remove the previous presentation page")
			}
		}
		fmt.Fprintln(out, title)
		for {
			var line screenInput
			var ok bool
			select {
			case <-ctx.Done():
				return ctx.Err()
			case line, ok = <-input:
				if !ok {
					return nil
				}
			}
			if line.err != nil {
				return line.err
			}
			switch strings.ToLower(strings.TrimSpace(line.text)) {
			case "stop", "q":
				return nil
			case "next", "n":
				if index+1 == len(pages) {
					fmt.Fprintln(out, "Last page")
					continue
				}
				index++
			case "prev", "p":
				if index == 0 {
					fmt.Fprintln(out, "First page")
					continue
				}
				index--
			default:
				fmt.Fprintln(out, "Type next, prev, or stop.")
				continue
			}
			break
		}
		clip, err = photoClip(ctx, scratch, pages[index])
		if err != nil {
			return err
		}
	}
}
