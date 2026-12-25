package library

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const (
	atOnce     = 8                // requests to a server at a time
	thumbsWait = 15 * time.Second // what a list waits for its pictures, all told
)

// each runs do for 0 to n-1, a few at a time, and returns when all are done.
func each(n int, do func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, atOnce)
	for i := range n {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			do(i)
		}()
	}
	wg.Wait()
}

// Play is all the caster needs to play an item.
func Play(ctx context.Context, src string) (*Playable, error) {
	l, id, err := ParseSrc(src)
	if err != nil {
		return nil, err
	}
	if l.Kind == DLNAKind {
		return l.playDLNA(ctx, id)
	}
	s, err := l.Open()
	if err != nil {
		return nil, err
	}
	it, err := s.lookup(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.api.play(s, id, it)
}

// Titled is an item and how it reads in a queue.
type Titled struct{ Src, Title string }

// Describe is the items' whole names and titles, in order; with folder, an episode brings the
// rest of its season.
func Describe(ctx context.Context, srcs []string, folder bool) ([]Titled, error) {
	found, errs := make([][]Titled, len(srcs)), make([]error, len(srcs))
	each(len(srcs), func(i int) { found[i], errs[i] = describe(ctx, srcs[i], folder) })
	var all []Titled
	for i := range srcs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		all = append(all, found[i]...)
	}
	return all, nil
}

func describe(ctx context.Context, src string, folder bool) ([]Titled, error) {
	l, id, err := ParseSrc(src)
	if err != nil {
		return nil, err
	}
	if l.Kind == DLNAKind {
		return l.describeDLNA(ctx, id, folder)
	}
	s, err := l.Open()
	if err != nil {
		return nil, err
	}
	it, err := s.lookup(ctx, id)
	if err != nil {
		return nil, err
	}
	items := []*py.Object{it}
	if folder {
		rest, err := s.api.season(ctx, s, it)
		if err != nil {
			return nil, err
		}
		if len(rest) > 0 {
			items = rest
		}
	}
	var out []Titled
	for _, it := range items {
		if !isID(s.api.id(it)) {
			continue
		}
		out = append(out, Titled{s.Src(s.api.id(it)), s.api.row(s, it).Label()})
	}
	return out, nil
}

// FetchSubtitles saves a subtitle file in dir, for its path: "" when there's none, or it can't
// be had (a video plays without).
func FetchSubtitles(ctx context.Context, sub *Subtitles, dir string) (path string, err error) {
	if sub == nil {
		return "", nil
	}
	var data []byte
	if sub.Resource != nil {
		data, err = sub.Resource.Text(ctx)
	} else {
		data, err = fetch(ctx, sub.URL, sub.Headers, nil, timeout)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return "", nil
	}
	path = filepath.Join(dir, "library-subs."+sub.Format)
	return path, os.WriteFile(path, data, 0o600)
}

// ---------- pictures ----------

// thumbFile is where a picture is kept: the same name as library.py's was, so one it fetched isn't
// fetched again.
func (s *Server) thumbFile(key string) string {
	sum := sha1.Sum([]byte(s.Kind + "\x00" + s.URL + "\x00" + key))
	return filepath.Join(config.CacheDir(), "thumbs", "lib-"+hex.EncodeToString(sum[:])+".jpg")
}

// Thumbs fills in each row's picture, fetching the ones that aren't here yet. A picture that
// can't be had, or isn't in by thumbsWait, is left out: it mustn't hold the rows up.
func (s *Server) Thumbs(ctx context.Context, rows []Row) {
	ctx, cancel := context.WithTimeout(ctx, thumbsWait)
	defer cancel()
	each(len(rows), func(i int) {
		r := &rows[i]
		if r.picture == "" {
			return
		}
		path := s.thumbFile(r.pictureKey)
		if _, err := os.Stat(path); err == nil {
			r.thumb = path
			return
		}
		data, err := fetch(ctx, s.URL+r.picture, s.api.headers(s), nil, timeout)
		if err == nil && len(data) > 0 && saveThumb(path, data) == nil {
			r.thumb = path
		}
	})
}

// saveThumb moves a whole picture into place, so a reader never sees half of one.
func saveThumb(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
