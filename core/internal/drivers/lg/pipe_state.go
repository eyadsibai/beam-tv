package lg

import (
	"bufio"
	"context"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// pipeState is what the pipe knows of the TV, and its output: the watcher writes it, the
// input loop and the seeks read it and add to it.
type pipeState struct {
	mu          sync.Mutex // all that follows, and each line written to out
	keyboard    bool
	app         string
	appRevision uint64
	gridCancel  context.CancelFunc // cancel typing when the foreground app changes
	power       string
	volume      *device.Volume // the TV's own, as getVolume last said it; nil until it has
	volumeHeard bool           // getVolume's subscription has answered: what it says after is a change
	out         *bufio.Writer
	// YouTube, for a playbar: its reports come at each play, pause and seek; in between,
	// the position is counted on from the last one
	yt struct {
		link                     *youtubeLink
		stopTick                 chan struct{}
		id, title, channel, st   string
		position, duration, rate float64
		at                       time.Time
		reported                 bool // the position is YouTube's word, not where a seek was sent
		confirmedPosition        float64
		confirmedAt              time.Time
		videoRevision            uint64    // changes only when the video or link changes
		seekRevision             uint64    // each seek, TV report or link change invalidates older rollbacks
		queuedSeek               *pipeSeek // at most the latest unsent seek
		seekRunning              bool
	}
	saidPlaying string // the last "playing" line, as sent
	host        string
	lookupTitle func(string) (string, string)
}

func newPipeState(out io.Writer, host string) *pipeState {
	p := &pipeState{out: bufio.NewWriter(out), host: host, lookupTitle: youtubeTitle}
	p.yt.rate = 1
	return p
}

// emit prints one JSON line (json.dumps of the fields, in order).
func (p *pipeState) emit(o *py.Object) {
	p.out.WriteString(py.Dumps(o, true) + "\n")
	p.out.Flush()
}

func obj(kv ...any) *py.Object {
	o := py.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func num(f float64) py.Number { return py.Number(py.FloatRepr(f)) }

func intNum(n int) py.Number { return py.Number(strconv.Itoa(n)) }
