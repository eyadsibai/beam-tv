package library

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
)

// CheckDLNAURL validates a description address without reading it.
func CheckDLNAURL(address string) (string, error) { return dlna.DescriptionURL(address) }

// VerifyDLNA reads the device's current description and pins its identity before
// an explicit registration. Never fetch it with another library's token.
func (l *Library) VerifyDLNA(ctx context.Context) (string, error) {
	client, err := dlna.Open(ctx, l.URL, l.Server)
	if err != nil {
		return "", err
	}
	defer client.Close()
	l.Server = client.UDN
	return discover.Clean(client.Name), nil
}

// SaveDLNAHeld commits the verified no-auth record before dropping any previous
// credentials. A failure to save settings leaves the former library untouched;
// cleanup failures after the commit are separately reported. Caller holds LockMutation.
func (l Library) SaveDLNAHeld() (where string, previous *Server, cleanupErr, err error) {
	if l.Kind != DLNAKind || l.Server == "" {
		return "", nil, nil, fail("verify the DLNA server before saving it")
	}
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return "", nil, nil, err
	}
	var old *Library
	for _, entry := range fromSettings(snapshot.Values) {
		if entry.Name == l.Name {
			old = &entry
			break
		}
	}
	if old != nil {
		previous, err = old.PasswordSession()
		if err != nil {
			return "", nil, nil, err
		}
	}
	where, err = config.SaveLibrary(l.Name, l.Setting())
	if err != nil {
		return "", nil, nil, unsaved("couldn't save the library: ", err)
	}
	if old != nil && (old.Kind != l.Kind || old.Server != l.Server || old.URL != l.URL) {
		l.ForgetPositions()
	}
	if err := os.Remove(TokenFile(l.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return where, nil, fail("library saved, but couldn't remove its previous token"), nil
	}
	return where, previous, nil, nil
}

// DLNAPage is a read-only ContentDirectory page. Its rows never contain resource URLs.
type DLNAPage struct {
	Container  string
	Rows       []Row
	NextOffset *int
}

func (l Library) DLNABrowse(ctx context.Context, container string, offset, limit int) (DLNAPage, error) {
	if l.Kind != DLNAKind {
		return DLNAPage{}, fail("library browse is available for DLNA libraries")
	}
	id, err := l.containerID(container)
	if err != nil {
		return DLNAPage{}, err
	}
	client, err := dlna.Open(ctx, l.URL, l.Server)
	if err != nil {
		return DLNAPage{}, err
	}
	defer client.Close()
	page, err := client.Browse(ctx, id, offset, limit)
	if err != nil {
		return DLNAPage{}, err
	}
	encoded, _ := dlna.EncodeID(id)
	return DLNAPage{Container: l.Name + ":" + encoded, Rows: l.dlnaRows(page.Items), NextOffset: page.NextOffset}, nil
}

func (l Library) containerID(container string) (string, error) {
	if container == "" || container == "0" {
		return "0", nil
	}
	if name, id, ok := strings.Cut(container, ":"); ok {
		if name != l.Name {
			return "", fail("container belongs to a different library")
		}
		container = id
	}
	return dlna.DecodeID(container)
}

func (s Library) SearchDLNA(ctx context.Context, query string, limit int) ([]Row, error) {
	if s.Kind != DLNAKind {
		return nil, fail("not a DLNA library")
	}
	client, err := dlna.Open(ctx, s.URL, s.Server)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	items, err := client.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	return s.dlnaRows(items), nil
}

func (l Library) dlnaRows(items []dlna.Item) []Row {
	rows := make([]Row, 0, len(items))
	for _, item := range items {
		id, err := dlna.EncodeID(item.ID)
		if err != nil {
			continue
		}
		kind := "movie"
		if item.Container {
			kind = "container"
		}
		r := Row{id: id, library: l.Name, server: l.Kind, kind: kind, title: discover.Clean(item.Title), subtitles: item.Caption != ""}
		if !item.Container && l.Server != "" {
			r.src = l.Src(id)
		}
		rows = append(rows, r)
	}
	return rows
}

// Browsing may use a managed description URL. Playing needs the saved UDN as well.
func (l Library) resolveDLNA(ctx context.Context, id string) (*dlna.Client, dlna.Item, error) {
	if l.Server == "" {
		return nil, dlna.Item{}, fail("save the DLNA server identity with rimokon library add dlna before playing")
	}
	raw, err := dlna.DecodeID(id)
	if err != nil {
		return nil, dlna.Item{}, err
	}
	c, err := dlna.Open(ctx, l.URL, l.Server)
	if err != nil {
		return nil, dlna.Item{}, err
	}
	it, err := c.Lookup(ctx, raw)
	if err != nil {
		c.Close()
		return nil, dlna.Item{}, err
	}
	return c, it, nil
}

func (l Library) describeDLNA(ctx context.Context, id string, folder bool) ([]Titled, error) {
	c, it, err := l.resolveDLNA(ctx, id)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if !folder && it.Container {
		return nil, fail("choose a video or use --folder to play a DLNA folder")
	}
	items := []dlna.Item{it}
	if folder {
		parent := it.Parent
		if it.Container {
			parent = it.ID
		}
		items, err = c.Children(ctx, parent)
		if err != nil {
			return nil, err
		}
		if !it.Container {
			at := slices.IndexFunc(items, func(m dlna.Item) bool { return m.ID == it.ID })
			if at < 0 {
				return nil, fail("the DLNA folder changed; browse it again")
			}
			items = items[at:]
		}
		if len(items) == 0 {
			return nil, fail("this DLNA folder has no playable videos on the configured origin")
		}
	}
	rows := l.dlnaRows(items)
	videos := make([]Titled, 0, len(rows))
	for _, r := range rows {
		videos = append(videos, Titled{Src: r.Src(), Title: r.Label()})
	}
	return videos, nil
}

func (l Library) playDLNA(ctx context.Context, id string) (*Playable, error) {
	c, it, err := l.resolveDLNA(ctx, id)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if it.Container {
		return nil, fail("select a video in this DLNA folder")
	}
	source := c.Resource(it.Media)
	if err := source.Check(ctx); err != nil {
		return nil, err
	}
	v := &Playable{Title: discover.Clean(it.Title), MIME: it.MIME, Resource: source, URL: it.Media, TVURL: source.Direct(it.MIME)}
	if it.Caption != "" {
		v.Subtitles = &Subtitles{Resource: c.Resource(it.Caption), Format: it.Format}
	}
	return v, nil
}
