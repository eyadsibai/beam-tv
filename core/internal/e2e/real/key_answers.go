//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// keyAnswersGap is how long after a key the next one is pressed, and has to be over pointerFresh
// (drivers/lg/tv.go), or the TV isn't asked again.
const keyAnswersGap = 500 * time.Millisecond

var keyAnswered = regexp.MustCompile(`(?m)^lgtv debug: answered before a key in (\d+) ms$`)

// keyAnswers presses RIGHT and LEFT in turn, pairs times, on one pipe, and says how long the TV took
// to answer the ping before each: a key whose ping has no answer within a second is dropped (#760),
// so a TV that's only slow must be well under that. It runs only when RIMOKON_E2E_RUN names it.
func keyAnswers(pairs int) func(context.Context, *runner, io.Writer) error {
	return func(ctx context.Context, r *runner, diagnostic io.Writer) (err error) {
		if r.intent.run == nil {
			return skipped{"set RIMOKON_E2E_RUN=key_answers to authorize the check of how soon the TV answers before a key (half a minute)"}
		}
		r.env["LGTV_DEBUG"] = "1"
		defer delete(r.env, "LGTV_DEBUG")
		p, err := r.start(ctx, []string{"tv", "pipe"}, nil, childIO{keepInput: true})
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, p.stop()) }()
		if err = waitFor(ctx, 15*time.Second, "the pipe to be ready", func(context.Context) (bool, error) {
			if p.isEnded() {
				return false, errors.New("beam tv pipe ended before it was ready")
			}
			return strings.Contains(p.output(), `"ready"`), nil
		}); err != nil {
			return err
		}
		for i := range 2 * pairs {
			if err = r.pause(ctx, keyAnswersGap); err != nil {
				return err
			}
			if _, err = io.WriteString(p.input, []string{"key RIGHT\n", "key LEFT\n"}[i%2]); err != nil {
				return err
			}
		}
		if err = r.pause(ctx, 2*time.Second); err != nil { // the last one's second is over
			return err
		}
		said, _ := p.stderr.text()
		took := []int{}
		for _, m := range keyAnswered.FindAllStringSubmatch(said, -1) {
			ms, _ := strconv.Atoi(m[1])
			took = append(took, ms)
		}
		if len(took) > 0 {
			slices.Sort(took)
			fmt.Fprintf(diagnostic, "e2e: the TV answered before %d of %d keys: half within %d ms, the slowest in %d ms\n",
				len(took), 2*pairs, took[len(took)/2], took[len(took)-1])
		}
		return expect(len(took) == 2*pairs, fmt.Sprintf("the TV answered in time before only %d of %d keys", len(took), 2*pairs))
	}
}
