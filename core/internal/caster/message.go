package caster

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// ErrMessageUnreachable means the connection failed before the receiver
// could have seen a load. Never return it for a lost reply to the load.
var ErrMessageUnreachable = errors.New("couldn't connect to the TV's media player")

// MessageTarget is one selected receiver. The previous app can only be
// restored if Remember can verify the foreground again before returning.
type MessageTarget struct {
	Name, Host string
	Cast, LG   bool
	Remember   func(context.Context) ScreenForeground
}

func messageSocket(dir, name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dir, fmt.Sprintf("m-%x", sum[:8]))
}

// ClearMessage never connects to a receiver or addresses a process by PID.
// Only a foreground message on this TV listens on this private socket.
func ClearMessage(name string) error {
	dir, err := runtime.Find("cast")
	if err != nil || dir == "" {
		return err
	}
	conn, err := net.DialTimeout("unix", messageSocket(dir, name), time.Second)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	if err != nil {
		return errors.New("couldn't reach the local message")
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(12 * time.Second))
	// The caster may need the same port for the next film. Wait for
	// the old server to close before letting that load go ahead.
	if _, err := io.Copy(io.Discard, conn); err != nil {
		return errors.New("couldn't confirm that the message ended; try again in a few seconds")
	}
	return nil
}

func listenForClear(ctx context.Context, dir, name string) (context.Context, func(), error) {
	unlock, err := runtime.Lock(filepath.Join(dir, "show.lock"), 0)
	if err != nil {
		return nil, nil, errors.New("a message is already being shown")
	}
	path := messageSocket(dir, name)
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		unlock()
		return nil, nil, errors.New("couldn't listen for rimokon message --clear")
	}
	ctx, cancel := context.WithCancel(ctx)
	released := make(chan struct{})
	go func() {
		if c, err := l.Accept(); err == nil {
			cancel()
			<-released
			c.Close()
		}
	}()
	return ctx, sync.OnceFunc(func() { l.Close(); cancel(); close(released); unlock() }), nil
}

// ShowMessage borrows the pattern receiver and the caster's restricted file
// server. Rendering finishes before a playing movie is paused. The temporary
// URL and listener both go away before the film can reclaim its port.
func ShowMessage(ctx context.Context, t MessageTarget, over bool, duration time.Duration, out io.Writer, render func(context.Context, string) (string, error)) (err error) {
	dir, err := runtime.Dir("cast")
	if err != nil {
		return err
	}
	show, end, err := listenForClear(ctx, dir, t.Name)
	if err != nil {
		return err
	}
	defer end()
	defer func() {
		if ctx.Err() == nil && errors.Is(err, context.Canceled) {
			err = nil
		}
	}()
	hold, unlock, err := reserveMessage(dir, t, over)
	if err != nil {
		return err
	}
	defer unlock()
	scratch, err := os.MkdirTemp(dir, "message-")
	if err != nil {
		return errors.New("couldn't prepare a private message directory")
	}
	defer func() {
		if os.RemoveAll(scratch) != nil {
			err = errors.Join(err, errors.New("couldn't remove the temporary message"))
		}
	}()
	file, err := render(show, scratch)
	if err != nil {
		return err
	}
	port, err := port()
	if err != nil {
		return err
	}
	facing, err := dlna.Facing(show, t.Host)
	if err != nil {
		if show.Err() != nil {
			return show.Err()
		}
		return ErrMessageUnreachable
	}
	addrs := dlna.Addresses(show, t.Host)
	// The app to bring back is the one on screen just before the load.
	// It may have changed while FFmpeg was rendering.
	foreground := t.Remember(show)
	if show.Err() != nil {
		return show.Err()
	}
	if err := hold.begin(); err != nil {
		return err
	}
	resume := true
	defer func() {
		end()
		if e := hold.finish(resume); e != nil {
			err = e
		}
	}()
	server := &Server{Port: port}
	base, release, err := server.Open(facing, addrs)
	if err != nil {
		return err
	}
	defer release()
	connect, stop := context.WithTimeout(show, 10*time.Second)
	r, err := checkReceiver(connect, t.Host, t.Cast, server.port())
	stop()
	if err != nil {
		if show.Err() != nil {
			return show.Err()
		}
		return ErrMessageUnreachable
	}
	defer r.close()
	sent := &Sent{File: file, Cast: t.Cast}
	server.Send(sent)
	defer sent.Back()
	if show.Err() != nil {
		return show.Err()
	}
	apps := patternApps{loading: true, ids: []string{foreground.App}}
	if hold.film {
		foreground.Restore = nil
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(show), 20*time.Second)
		defer cancel()
		own, restore, check := confirmScreen(cleanup, r, foreground, apps)
		if !own || check != nil {
			resume = false
			if check != nil && !errors.Is(check, errScreenFinished) {
				err = check
			}
		}
		if !own {
			return
		}
		if stop := r.stop(cleanup); stop != nil {
			resume = false
			if !errors.Is(stop, errScreenSuperseded) && !errors.Is(stop, errScreenFinished) {
				err = errors.New("couldn't stop the message on the TV")
			}
			return
		}
		if restore && foreground.Restore(cleanup) != nil {
			err = errors.New("couldn't restore the previous app or input")
		}
	}()
	load, cancel := context.WithTimeout(show, loadWait)
	defer cancel()
	if err := r.load(load, "Rimokon", base+sent.FilePath()); err != nil {
		if show.Err() != nil {
			return show.Err()
		}
		return errors.New("the TV didn't accept the message")
	}
	if err := waitPattern(show, r, t.LG); err != nil {
		if show.Err() != nil {
			return show.Err()
		}
		return errors.New("the TV didn't start showing the message")
	}
	if foreground.Current != nil {
		app, err := foreground.Current(show)
		if err != nil || app == "" {
			if show.Err() != nil {
				return show.Err()
			}
			return errors.New("couldn't confirm which app is showing the message")
		}
		// A change during loading can be the TV player, or someone
		// switching to a different app. Never reclaim the latter.
		if app != foreground.App && !messagePlayer(app) {
			resume = false
			return errors.New("another app opened before the message appeared")
		}
		apps = patternApps{ids: []string{app}}
	}
	if err := r.pause(show); err != nil {
		if show.Err() != nil {
			return show.Err()
		}
		return errors.New("couldn't hold the message on the screen")
	}
	fmt.Fprintf(out, "Showing message for %s. Press Ctrl-C to clear it.\n", duration)
	wait := time.NewTimer(duration)
	defer wait.Stop()
	select {
	case <-show.Done():
		return show.Err()
	case <-wait.C:
		return nil
	}
}

func messagePlayer(app string) bool {
	switch app {
	case "com.webos.app.mediaplayer", "com.webos.app.mediadiscovery", "com.webos.app.photovideo", "com.google.android.apps.mediashell":
		return true
	}
	return false
}
