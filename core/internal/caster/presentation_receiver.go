package caster

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

var (
	errPhotoOccupied  = errors.New("the selected TV's media receiver is occupied. Stop its playback first")
	errPhotoReplaced  = errors.New("another video or app replaced the presentation")
	errPhotoUncertain = errors.New("couldn't confirm the selected TV's media identity")
)

type photoState struct {
	state    string
	position float64
	known    bool
}

type presentationReceiver interface {
	load(context.Context, string, string) error
	observe(context.Context) (photoState, error)
	pause(context.Context) error
	stop(context.Context) error
	close()
}

type presentationDLNA struct {
	player   *dlna.Player
	expected string
}

func idleDLNA(state string) bool { return state == "STOPPED" || state == "NO_MEDIA_PRESENT" }

func (r *presentationDLNA) status(ctx context.Context) (string, string, error) {
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		state, uri, err := r.player.PresentationState(wait)
		if err == nil {
			return state, uri, nil
		}
		// A real transition can change state between the two reads. Wait
		// for consistent observations before sending any mutation.
		if errors.Is(err, dlna.ErrPresentationChanged) && pause(wait, 100*time.Millisecond) {
			continue
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", errPhotoUncertain
	}
}
func (r *presentationDLNA) owned(ctx context.Context) (string, error) {
	state, uri, err := r.status(ctx)
	if err != nil {
		return "", err
	}
	if r.expected == "" || uri != r.expected {
		return "", errPhotoReplaced
	}
	return state, nil
}
func (r *presentationDLNA) load(ctx context.Context, title, url string) error {
	state, uri, err := r.status(ctx)
	if err != nil {
		return err
	}
	if r.expected == "" {
		if !idleDLNA(state) {
			return errPhotoOccupied
		}
	} else {
		if uri != r.expected || state != "PAUSED_PLAYBACK" {
			return errPhotoReplaced
		}
		// Stop only our held page; check again before replacing its URI.
		if err := r.player.Stop(ctx); err != nil {
			return errors.New("couldn't stop the previous presentation page")
		}
		state, uri, err = r.status(ctx)
		if err != nil {
			return err
		}
		if !idleDLNA(state) || uri != "" && uri != r.expected {
			return errPhotoReplaced
		}
	}
	r.expected = url
	if err := r.player.SetPresentationPage(ctx, title, url); err != nil {
		return errors.New("the TV refused the presentation page")
	}
	if _, err := r.owned(ctx); err != nil {
		return err
	}
	// Some LGs report an error while Play really starts. The subsequent
	// identity/state observation decides whether this page can be held.
	r.player.Play(ctx, 60*time.Second)
	return ctx.Err()
}
func (r *presentationDLNA) observe(ctx context.Context) (photoState, error) {
	state, err := r.owned(ctx)
	if err != nil {
		return photoState{}, err
	}
	at, known, _ := r.player.Position(ctx)
	return photoState{state, float64(at), known}, nil
}
func (r *presentationDLNA) pause(ctx context.Context) error {
	if _, err := r.owned(ctx); err != nil {
		return err
	}
	if err := r.player.Pause(ctx); err != nil {
		return errors.New("the TV couldn't hold the presentation page")
	}
	return nil
}
func (r *presentationDLNA) stop(ctx context.Context) error {
	if r.expected == "" {
		return nil
	}
	state, err := r.owned(ctx)
	if err != nil {
		return err
	}
	if idleDLNA(state) {
		return nil
	}
	if err := r.player.Stop(ctx); err != nil {
		return errors.New("couldn't stop the presentation page")
	}
	return nil
}
func (*presentationDLNA) close() {}

type castPhotoApp struct{ id, transport, session string }
type castPhotoMedia struct {
	id    int64
	url   string
	state photoState
}

type castPhotoOwner struct {
	app   castPhotoApp
	url   string
	media int64
}

type presentationCast struct {
	conn     *castv2.Conn
	app      castPhotoApp
	expected string
	media    int64
	prior    *castPhotoOwner // previous owned page if a replacement LOAD failed
}

func castPhotoAppFrom(reply castv2.Payload) (castPhotoApp, error) {
	if castv2.Type(reply) != "RECEIVER_STATUS" {
		return castPhotoApp{}, errPhotoUncertain
	}
	status, ok := reply["status"].(map[string]any)
	if !ok {
		return castPhotoApp{}, errPhotoUncertain
	}
	if _, ok := status["volume"].(map[string]any); !ok {
		return castPhotoApp{}, errPhotoUncertain
	}
	active, activeKnown := status["isActiveInput"].(bool)
	standby, standbyKnown := status["isStandBy"].(bool)
	if !activeKnown || !standbyKnown {
		return castPhotoApp{}, errPhotoUncertain
	}
	if !active || standby {
		return castPhotoApp{}, errors.New("the selected Cast input is not awake and active. Turn it on first")
	}
	raw, there := status["applications"]
	if !there {
		return castPhotoApp{}, nil
	}
	apps, ok := raw.([]any)
	if !ok || len(apps) > 1 {
		return castPhotoApp{}, errPhotoUncertain
	}
	if len(apps) == 0 {
		return castPhotoApp{}, nil
	}
	app, ok := apps[0].(map[string]any)
	if !ok {
		return castPhotoApp{}, errPhotoUncertain
	}
	id, _ := app["appId"].(string)
	transport, _ := app["transportId"].(string)
	session, _ := app["sessionId"].(string)
	if id == "" || transport == "" || session == "" {
		return castPhotoApp{}, errPhotoUncertain
	}
	return castPhotoApp{id, transport, session}, nil
}
func castPhotoMediaFrom(reply castv2.Payload) (castPhotoMedia, error) {
	if castv2.Type(reply) != "MEDIA_STATUS" {
		return castPhotoMedia{}, errPhotoUncertain
	}
	status, ok := reply["status"].([]any)
	if !ok || len(status) > 1 {
		return castPhotoMedia{}, errPhotoUncertain
	}
	if len(status) == 0 {
		return castPhotoMedia{}, nil
	}
	row, ok := status[0].(map[string]any)
	if !ok {
		return castPhotoMedia{}, errPhotoUncertain
	}
	raw, ok := row["mediaSessionId"].(json.Number)
	if !ok {
		return castPhotoMedia{}, errPhotoUncertain
	}
	id, err := raw.Int64()
	if err != nil || id <= 0 {
		return castPhotoMedia{}, errPhotoUncertain
	}
	state, _ := row["playerState"].(string)
	if state == "" {
		return castPhotoMedia{}, errPhotoUncertain
	}
	media, _ := row["media"].(map[string]any)
	url, _ := media["contentId"].(string)
	at, known := 0.0, false
	if raw, ok := row["currentTime"].(json.Number); ok {
		if parsed, err := raw.Float64(); err == nil && parsed >= 0 {
			at, known = parsed, true
		}
	}
	return castPhotoMedia{id, url, photoState{state, at, known}}, nil
}
func (r *presentationCast) currentApp(ctx context.Context) (castPhotoApp, error) {
	reply, err := r.conn.Request(ctx, castv2.Platform, castv2.NSReceiver, castv2.Payload{"type": "GET_STATUS"})
	if err != nil {
		if ctx.Err() != nil {
			return castPhotoApp{}, ctx.Err()
		}
		return castPhotoApp{}, errPhotoUncertain
	}
	return castPhotoAppFrom(reply)
}
func (r *presentationCast) currentMedia(ctx context.Context, app castPhotoApp) (castPhotoMedia, error) {
	reply, err := r.conn.Request(ctx, app.transport, castv2.NSMedia, castv2.Payload{"type": "GET_STATUS", "sessionId": app.session})
	if err != nil {
		if ctx.Err() != nil {
			return castPhotoMedia{}, ctx.Err()
		}
		return castPhotoMedia{}, errPhotoUncertain
	}
	// Parse this response, not Conn.Media's previous cached identity. An
	// explicit empty status list means the old media session is gone.
	return castPhotoMediaFrom(reply)
}
func (r *presentationCast) owned(ctx context.Context) (castPhotoMedia, error) {
	return r.ownedAs(ctx, castPhotoOwner{r.app, r.expected, r.media})
}

func (r *presentationCast) ownedAs(ctx context.Context, owner castPhotoOwner) (castPhotoMedia, error) {
	app, err := r.currentApp(ctx)
	if err != nil {
		return castPhotoMedia{}, err
	}
	if owner.url == "" || app != owner.app {
		return castPhotoMedia{}, errPhotoReplaced
	}
	media, err := r.currentMedia(ctx, app)
	if err != nil {
		return castPhotoMedia{}, err
	}
	if media.url != owner.url || media.id == 0 || owner.media != 0 && media.id != owner.media {
		return castPhotoMedia{}, errPhotoReplaced
	}
	fresh, err := r.currentApp(ctx)
	if err != nil {
		return castPhotoMedia{}, err
	}
	if fresh != app {
		return castPhotoMedia{}, errPhotoReplaced
	}
	return media, nil
}

func (r *presentationCast) load(ctx context.Context, title, url string) error {
	var app castPhotoApp
	if r.expected != "" {
		media, err := r.owned(ctx)
		if err != nil {
			return err
		}
		if media.state.state != "PAUSED" {
			return errPhotoReplaced
		}
		app = r.app
		r.prior = &castPhotoOwner{r.app, r.expected, media.id}
	} else {
		var err error
		app, err = r.currentApp(ctx)
		if err != nil {
			return err
		}
		switch app.id {
		case "", castv2.Backdrop:
			// Launch only from a freshly verified idle app. Do not use
			// Launch's automatic retry when another app has just closed.
			reply, err := r.conn.Request(ctx, castv2.Platform, castv2.NSReceiver, castv2.Payload{"type": "LAUNCH", "appId": castv2.MediaReceiver})
			if err != nil {
				return errors.New("the Cast device couldn't open its media player")
			}
			app, err = castPhotoAppFrom(reply)
			if err != nil || app.id != castv2.MediaReceiver {
				return errPhotoUncertain
			}
		case castv2.MediaReceiver:
		default:
			return errPhotoOccupied
		}
		fresh, err := r.currentApp(ctx)
		if err != nil {
			return err
		}
		if fresh != app {
			return errPhotoReplaced
		}
		media, err := r.currentMedia(ctx, app)
		if err != nil {
			return err
		}
		if media.id != 0 && media.state.state != "IDLE" {
			return errPhotoOccupied
		}
		fresh, err = r.currentApp(ctx)
		if err != nil {
			return err
		}
		if fresh != app {
			return errPhotoReplaced
		}
	}
	// The expected URL is a new private per-play capability. Even if LOAD's
	// reply is lost, cleanup only stops a freshly confirmed matching URI/app.
	r.app, r.expected, r.media = app, url, 0
	reply, err := r.conn.Request(ctx, app.transport, castv2.NSMedia, castv2.Payload{
		"type": "LOAD", "sessionId": app.session, "autoplay": true, "customData": castv2.Payload{},
		"media": castv2.Payload{"contentId": url, "contentType": "video/mp4", "streamType": "BUFFERED",
			"metadata": castv2.Payload{"title": title, "metadataType": 0}},
	})
	if err != nil || castv2.Type(reply) != "MEDIA_STATUS" {
		return errors.New("the Cast device refused the presentation page")
	}
	media, err := castPhotoMediaFrom(reply)
	if err != nil {
		return err
	}
	if media.id == 0 || media.url != url {
		return errPhotoUncertain
	}
	r.media = media.id
	r.prior = nil
	return nil
}
func (r *presentationCast) observe(ctx context.Context) (photoState, error) {
	media, err := r.owned(ctx)
	if err != nil {
		return photoState{}, err
	}
	state := media.state
	switch state.state {
	case "PAUSED":
		state.state = "PAUSED_PLAYBACK"
	case "IDLE":
		state.state = "STOPPED"
	case "BUFFERING":
		state.state = "TRANSITIONING"
	}
	return state, nil
}
func (r *presentationCast) control(ctx context.Context, word string) error {
	media, err := r.owned(ctx)
	if err != nil {
		return err
	}
	return r.sendControl(ctx, r.app, media.id, word)
}

func (r *presentationCast) sendControl(ctx context.Context, app castPhotoApp, mediaID int64, word string) error {
	// Send the exact observed application and media session, never a newer
	// session that arrived in Conn's asynchronous status cache.
	reply, err := r.conn.Request(ctx, app.transport, castv2.NSMedia, castv2.Payload{"type": word, "sessionId": app.session, "mediaSessionId": mediaID})
	if err != nil || castv2.Type(reply) != "MEDIA_STATUS" {
		return errors.New("the Cast device refused the presentation control")
	}
	return nil
}
func (r *presentationCast) pause(ctx context.Context) error { return r.control(ctx, "PAUSE") }
func (r *presentationCast) stop(ctx context.Context) error {
	if r.expected == "" {
		return nil
	}
	err := r.control(ctx, "STOP")
	if errors.Is(err, errPhotoReplaced) && r.prior != nil {
		// A refused replacement can leave our old page paused. Only stop
		// it after its exact application, media session and URL are still
		// confirmed. A foreign replacement fails both ownership checks.
		media, err := r.ownedAs(ctx, *r.prior)
		if err != nil {
			return err
		}
		return r.sendControl(ctx, r.prior.app, media.id, "STOP")
	}
	return err
}
func (r *presentationCast) close() { r.conn.Close() }
