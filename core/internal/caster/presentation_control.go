package caster

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// PresentationState is what a presentation says of itself. One that isn't there has no pages.
type PresentationState struct {
	Page  int      `json:"page,omitempty"`
	Pages int      `json:"pages,omitempty"`
	TVs   []string `json:"tvs,omitempty"`
	Said  string   `json:"message,omitempty"` // to the last who asked: "Last page"
}

// ErrNoPresentation is for a page turned where nothing is presented.
var ErrNoPresentation = errors.New("no presentation is running")

var errPresenting = errors.New("a presentation is running; end it with: rimokon present stop")

func presentationSocket(dir string) string { return filepath.Join(dir, "present.sock") }

// presenting says whether a presentation holds the caster's lock, for who would wait for a service
// that isn't coming.
func presenting(dir string) bool {
	info, err := os.Lstat(presentationSocket(dir))
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// ControlPresentation asks the presentation there is on this computer for a page (next, prev or its
// number), to stop, or how it is (status). Turning a page takes until the TV shows it, and stopping
// until the TV is let go of.
func ControlPresentation(ctx context.Context, word string) (PresentationState, error) {
	var state PresentationState
	dir, err := runtime.Find("cast")
	if err != nil {
		return state, err
	}
	if dir == "" {
		return state, ErrNoPresentation
	}
	dialer := netdial.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "unix", presentationSocket(dir))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return state, ErrNoPresentation
	}
	if err != nil {
		return state, errors.New("couldn't reach the presentation")
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	conn.SetDeadline(time.Now().Add(2 * time.Minute))
	if _, err := io.WriteString(conn, word+"\n"); err != nil {
		return state, ErrNoPresentation
	}
	err = json.NewDecoder(conn).Decode(&state)
	switch {
	case ctx.Err() != nil:
		return state, ctx.Err()
	case errors.Is(err, io.EOF) && word == "stop": // it hangs up once it's over
		return state, nil
	case errors.Is(err, io.EOF):
		return state, ErrNoPresentation
	case err != nil:
		return state, errors.New("the presentation didn't answer")
	}
	return state, nil
}

// presentationTurn is a word from another command, and where its answer goes.
type presentationTurn struct {
	word   string
	answer chan PresentationState
}

// presentationControl is the presentation's end of ControlPresentation, in the caster's private folder.
type presentationControl struct {
	listener net.Listener
	turns    chan presentationTurn
	over     chan struct{} // closed once the TVs are let go of

	mu    sync.Mutex
	state PresentationState
}

func listenForTurns(dir string) (*presentationControl, error) {
	path := presentationSocket(dir)
	if presenting(dir) { // the lock is ours, so it's from one that was killed
		os.Remove(path)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, errors.New("couldn't listen for rimokon present next")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, errors.New("couldn't listen for rimokon present next")
	}
	c := &presentationControl{listener: l, turns: make(chan presentationTurn), over: make(chan struct{})}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
	return c, nil
}

func (c *presentationControl) serve(conn net.Conn) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	word, err := bufio.NewReader(io.LimitReader(conn, 64)).ReadString('\n')
	if err != nil {
		return
	}
	word = word[:len(word)-1]
	if word == "status" {
		c.reply(conn, c.now())
		return
	}
	turn := presentationTurn{word, make(chan PresentationState, 1)}
	select {
	case c.turns <- turn:
	case <-c.over:
		return
	}
	select {
	case state := <-turn.answer:
		c.reply(conn, state)
	case <-c.over:
	}
}

func (*presentationControl) reply(conn net.Conn, state PresentationState) {
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	json.NewEncoder(conn).Encode(state)
}

func (c *presentationControl) now() PresentationState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *presentationControl) shows(page, pages int, tvs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = PresentationState{Page: page, Pages: pages, TVs: tvs}
}

// turnTo is the page a word means, counted from 0, or what to say of it instead.
func turnTo(word string, index, count int) (to int, said string) {
	switch word {
	case "next", "n":
		if index+1 == count {
			return index, "Last page"
		}
		return index + 1, ""
	case "prev", "p":
		if index == 0 {
			return index, "First page"
		}
		return index - 1, ""
	}
	n, err := strconv.Atoi(word)
	switch {
	case err != nil:
		return index, "Type next, prev, a page's number, or stop."
	case n < 1 || n > count:
		return index, "There are " + strconv.Itoa(count) + " pages"
	}
	return n - 1, ""
}
