package dlna

import (
	"context"
	"errors"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/webserve"
)

// ErrPresentationChanged means two consecutive observations did not agree.
var ErrPresentationChanged = errors.New("the renderer changed during its media identity check")

// PresentationState gives a fresh transport state and media URI, including an
// explicitly empty URI. Missing or malformed identity is never treated as idle.
func (p *Player) PresentationState(ctx context.Context) (string, string, error) {
	state, uri, err := p.presentationObservation(ctx)
	if err != nil {
		return "", "", err
	}
	againState, againURI, err := p.presentationObservation(ctx)
	if err != nil {
		return "", "", err
	}
	if state != againState || uri != againURI {
		return "", "", ErrPresentationChanged
	}
	return state, uri, nil
}

func (p *Player) presentationObservation(ctx context.Context) (string, string, error) {
	id := []arg{{"InstanceID", "0"}}
	reply, err := soap(ctx, p.ctrl, AVT, "GetTransportInfo", id, 5*time.Second)
	if err != nil {
		return "", "", err
	}
	state, found, valid := mediaURI(reply, "CurrentTransportState")
	if !valid || !found || state == "" {
		return "", "", errors.New("couldn't confirm the renderer's state")
	}
	for _, query := range []struct{ action, field string }{{"GetMediaInfo", "CurrentURI"}, {"GetPositionInfo", "TrackURI"}} {
		reply, err := soap(ctx, p.ctrl, AVT, query.action, id, 5*time.Second)
		if err != nil {
			continue
		}
		uri, found, valid := mediaURI(reply, query.field)
		if !valid {
			break
		}
		if found && uri != "NOT_IMPLEMENTED" {
			return state, uri, nil
		}
	}
	return "", "", errors.New("couldn't confirm the renderer's media identity")
}

// SetPresentationPage sets the URI without a preceding unconditional Stop.
// The independent presentation owner must verify that the renderer is idle
// immediately before calling this operation.
func (p *Player) SetPresentationPage(ctx context.Context, title, url string) error {
	didl := didlVideo(title, url, "http-get:*:video/mp4:DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS="+webserve.DLNAFlags, "")
	return p.do(ctx, "SetAVTransportURI", 10*time.Second, arg{"CurrentURI", escape(url)}, arg{"CurrentURIMetaData", escape(didl)})
}
