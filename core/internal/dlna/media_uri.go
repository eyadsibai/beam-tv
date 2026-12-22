package dlna

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"time"
)

// MediaURI is the URI the renderer currently owns. An unavailable or empty
// identity is an error, not evidence that a previously loaded video is still
// there. Some renderers implement only GetPositionInfo, so ask that when
// GetMediaInfo has no usable response.
func (p *Player) MediaURI(ctx context.Context) (string, error) {
	for _, query := range []struct{ action, field string }{
		{"GetMediaInfo", "CurrentURI"},
		{"GetPositionInfo", "TrackURI"},
	} {
		reply, err := soap(ctx, p.ctrl, AVT, query.action, []arg{{"InstanceID", "0"}}, 5*time.Second)
		if err != nil {
			continue
		}
		uri, found, valid := mediaURI(reply, query.field)
		if !valid {
			break
		}
		if found {
			if uri != "" && uri != "NOT_IMPLEMENTED" {
				return uri, nil
			}
			// An explicitly empty current URI must not be overridden by
			// an older track URI that the renderer may still remember.
			if uri == "" {
				break
			}
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", errors.New("couldn't confirm the TV's current video")
}

func mediaURI(reply, field string) (uri string, found, valid bool) {
	d := xml.NewDecoder(strings.NewReader(reply))
	for {
		token, err := d.Token()
		if err == io.EOF {
			return uri, found, true
		}
		if err != nil {
			return "", false, false
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != field {
			continue
		}
		if found || d.DecodeElement(&uri, &start) != nil {
			return "", false, false
		}
		uri = strings.TrimSpace(uri)
		found = true
	}
}
