//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"
	"testing"
)

func TestKeyAnswersOnAFakeDevice(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	r := &runner{intent: intent}
	if err := keyAnswers(1)(context.Background(), r, io.Discard); err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_RUN=key_answers") {
		t.Errorf("a run that chose no journey: %v", err)
	}
	intent.run = regexp.MustCompile("^key_answers$")
	var out, diag bytes.Buffer
	if err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"key_answers", keyAnswers(2)}}); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, diag.String(), "e2e: the TV answered before 4 of 4 keys: half within ")
	includes(t, strings.Join(f.tv.State().Keys, " "), "RIGHT LEFT RIGHT LEFT")
	f.verify(t, before)
}
