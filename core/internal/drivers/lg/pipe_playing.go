package lg

import (
	"math"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
)

type pipeSeek struct {
	link          *youtubeLink
	videoRevision uint64
	revision      uint64
	seconds       int
}

func (p *pipeState) ytPosition() float64 {
	moved := 0.0
	if p.yt.st == "playing" {
		moved = time.Since(p.yt.at).Seconds() * p.yt.rate
	}
	limit := p.yt.duration
	if limit == 0 {
		limit = math.Inf(1)
	}
	return max(0, min(p.yt.position+moved, limit))
}

// sayPlaying says what YouTube plays, when that changed. Called with p.mu held.
func (p *pipeState) sayPlaying() {
	var now any
	if p.yt.link != nil && p.yt.id != "" && p.yt.st != "" {
		now = obj("app", "YouTube", "id", p.yt.id, "title", p.yt.title, "channel", p.yt.channel,
			"state", p.yt.st, "position", intNum(int(p.ytPosition())), "duration", intNum(int(p.yt.duration)))
	}
	line := py.Dumps(obj("playing", now), true)
	if line == p.saidPlaying || p.saidPlaying == "" && now == nil {
		return
	}
	p.saidPlaying = line
	if now == nil {
		p.saidPlaying = ""
	}
	p.out.WriteString(line + "\n")
	p.out.Flush()
}

func (p *pipeState) ytEvent(link *youtubeLink, name string, data any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := py.AsObject(data)
	if link != p.yt.link || (name != "nowPlaying" && name != "onStateChange") || d == nil {
		return // from a link since dropped, or not about playback
	}
	numOf := func(key string) float64 {
		v := d.Get(key)
		if !py.Truthy(v) {
			return 0
		}
		f, ok := pyFloat(py.Str(v))
		if !ok || math.IsInf(f, -1) {
			return 0
		}
		return f
	}
	if name == "nowPlaying" && strOr(d, "videoId", "") != p.yt.id {
		p.yt.id, p.yt.title, p.yt.channel, p.yt.st, p.yt.duration = strOr(d, "videoId", ""), "", "", "", 0
		p.yt.rate, p.yt.reported = 1, false
		p.yt.videoRevision++
		p.yt.queuedSeek = nil // a seek for the previous video must not be sent to this one
		if p.yt.id != "" {
			vid := p.yt.id
			go func() {
				title, channel := p.lookupTitle(vid)
				p.mu.Lock()
				defer p.mu.Unlock()
				if link == p.yt.link && vid == p.yt.id {
					p.yt.title, p.yt.channel = title, channel
					p.sayPlaying()
				}
			}()
		}
	}
	stateNow := ""
	if s, ok := d.Get("state").(string); ok {
		stateNow = ytStates[s]
	}
	position, at := numOf("currentTime"), time.Now()
	// Two reports from one stretch of playing tell the speed it's playing at
	if p.yt.reported && stateNow == "playing" && p.yt.st == "playing" && at.Sub(p.yt.at).Seconds() > 15 && position > p.yt.position {
		rate := math.Round((position-p.yt.position)/at.Sub(p.yt.at).Seconds()*20) / 20
		if rate >= 0.25 && rate <= 3 {
			p.yt.rate = rate
		}
	}
	p.yt.st, p.yt.position, p.yt.at, p.yt.reported = stateNow, position, at, true
	p.yt.confirmedPosition, p.yt.confirmedAt = position, at
	p.yt.seekRevision++
	if dur := numOf("duration"); dur != 0 {
		p.yt.duration = dur
	}
	p.sayPlaying()
}

// seekWork updates the playbar immediately. One sender drains the queued seek;
// until it starts the next command, a more recent seek replaces that command.
func (p *pipeState) seekWork(rest string) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	link, dur := p.yt.link, p.yt.duration
	if link == nil || link.isGone() || dur == 0 || p.yt.id == "" || p.yt.confirmedAt.IsZero() {
		return nil
	}
	f, ok := pyFloat(rest)
	if !ok || math.IsInf(f, -1) {
		return nil
	}
	secs := max(0, min(f, dur))
	p.yt.seekRevision++
	p.yt.queuedSeek = &pipeSeek{link: link, videoRevision: p.yt.videoRevision, revision: p.yt.seekRevision, seconds: int(secs)}
	// Count on from there at once; the TV's own report follows in a second or two.
	p.yt.position, p.yt.at, p.yt.reported = secs, time.Now(), false
	p.sayPlaying()
	if p.yt.seekRunning {
		return nil
	}
	p.yt.seekRunning = true
	return p.sendSeeks
}

// seekCurrent checks an unsent seek's video and whether something newer is
// queued. Called with p.mu held.
func (p *pipeState) seekCurrent(seek *pipeSeek) bool {
	return seek.link == p.yt.link && seek.videoRevision == p.yt.videoRevision &&
		p.yt.queuedSeek == nil && !seek.link.isGone()
}

// sendSeeks is the only seek sender. Never hold the pipe lock through a Lounge
// request, so fresh reports and stdin commands can update the bar meanwhile.
func (p *pipeState) sendSeeks() {
	for {
		p.mu.Lock()
		seek := p.yt.queuedSeek
		p.yt.queuedSeek = nil
		if seek == nil {
			p.yt.seekRunning = false
			p.mu.Unlock()
			return
		}
		current := p.seekCurrent(seek)
		p.mu.Unlock()
		// The Lounge mutex can be held by a previous command. Check again
		// after acquiring it, before the HTTP request starts, so an unsent
		// seek cannot outlive its video or overtake the latest queued target.
		if !current || seek.link.sendIf("seekTo", urlopen.Form{"newTime", strconv.Itoa(seek.seconds)}, func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return p.seekCurrent(seek)
		}) {
			continue
		}
		p.mu.Lock()
		// A failed send may restore only its own optimistic update. A newer
		// seek or a TV report is authoritative, even if an older send failed.
		if seek.revision == p.yt.seekRevision && !seek.link.isGone() {
			p.yt.position, p.yt.at, p.yt.reported = p.yt.confirmedPosition, p.yt.confirmedAt, true
			p.sayPlaying()
		}
		p.mu.Unlock()
	}
}

// ytFollow keeps a link to the YouTube app while it's the app on screen. Called with p.mu held.
func (p *pipeState) ytFollow(on bool) {
	if on == (p.yt.link != nil) {
		return
	}
	if p.yt.link != nil {
		p.yt.link.stop()
		close(p.yt.stopTick)
	}
	p.yt.link, p.yt.stopTick, p.yt.id, p.yt.st = nil, nil, "", ""
	p.yt.queuedSeek = nil
	p.yt.videoRevision++
	p.yt.seekRevision++
	p.yt.confirmedPosition, p.yt.confirmedAt = 0, time.Time{}
	if on {
		link := newYoutubeLink(p.host, p.ytEvent)
		stop := make(chan struct{})
		p.yt.link, p.yt.stopTick = link, stop
		go link.run()
		go func() { // say where the video is each second; every half minute ask YouTube
			n := 0
			for {
				select {
				case <-stop:
					return
				case <-time.After(time.Second):
				}
				p.mu.Lock()
				p.sayPlaying()
				playing := p.yt.st == "playing"
				p.mu.Unlock()
				n++
				if n%30 == 0 && playing {
					go link.send("getNowPlaying", nil)
				}
			}
		}()
	}
	p.sayPlaying()
}

// endPlaying drops the link to YouTube, the clock that counts its playbar on, and any seek
// not sent yet, as the pipe ends.
func (p *pipeState) endPlaying() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.yt.link != nil {
		p.yt.link.stop()
		close(p.yt.stopTick)
		p.yt.link, p.yt.stopTick = nil, nil
	}
	p.yt.queuedSeek = nil
	p.yt.videoRevision++
	p.yt.seekRevision++
}
